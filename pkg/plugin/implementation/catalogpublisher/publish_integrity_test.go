package catalogpublisher

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/beckn-one/beckn-onix/pkg/plugin/definition"

	"github.com/beckn/catalog-core/pkg/catalog"
	"github.com/beckn/catalog-core/pkg/catalog/store"
)

// fetchLatest re-fetches catalogID's index entry and its "latest" file the
// way a crawler would -- reachability, digest and signature -- and returns
// the entry.
func fetchLatest(t *testing.T, p *Publisher, catalogID string) catalog.CatalogEntry {
	t.Helper()
	idxRes, err := p.fetcher.FetchIndex(context.Background(), p.IndexURL(), catalog.IndexConditions{})
	if err != nil {
		t.Fatalf("FetchIndex: %v", err)
	}
	entry, ok := catalog.FindCatalog(idxRes.Index, catalogID)
	if !ok {
		t.Fatalf("%s is not in the published index", catalogID)
	}
	if entry.Latest == nil {
		t.Fatalf("%s has no latest pointer", catalogID)
	}
	if _, err := p.fetcher.FetchFile(context.Background(), "example.test", catalogID, *entry.Latest); err != nil {
		t.Fatalf("latest file of %s does not verify against its index entry: %v", catalogID, err)
	}
	return entry
}

// TestPublish_UnchangedRepublishKeepsLatestConsistent covers publishing
// content that has not changed, and then a metadata-only change, with
// Gzip and PublishLatest on (the plugin defaults). Neither produces a
// baseline or change file, but both refresh "latest": it must be written
// to the file the index points at, not to the uncompressed file name.
func TestPublish_UnchangedRepublishKeepsLatestConsistent(t *testing.T) {
	for _, gzip := range []bool{true, false} {
		t.Run(fmt.Sprintf("gzip=%v", gzip), func(t *testing.T) {
			km := newFakeKeyManager(t, "k1")
			km.domain = "example.test"
			bs := newFakeBlobStore()
			p := newVerifiablePublisher(t, km, bs, nil, &Config{SubscriberID: "k1", PublishLatest: true, Gzip: gzip})
			const id = "example.test/CAT-1"
			submit := func(networks ...string) definition.PublishResult {
				t.Helper()
				result, err := p.Publish(context.Background(), definition.PublishRequest{
					Catalogs: []definition.CatalogSubmission{{CatalogID: id, Catalog: validCatalogJSON("CAT-1"), NetworkIds: networks}},
				})
				if err != nil || len(result.Errors) != 0 {
					t.Fatalf("Publish: err=%v errors=%+v", err, result.Errors)
				}
				return result
			}

			submit("net-a")
			fetchLatest(t, p, id)

			unchanged := submit("net-a")
			if unchanged.Catalogs[0].Changed {
				t.Fatalf("expected the identical republish to be unchanged, got mode %q", unchanged.Catalogs[0].Mode)
			}
			fetchLatest(t, p, id)

			metadataOnly := submit("net-a", "net-b")
			if metadataOnly.Catalogs[0].Mode != "metadata" {
				t.Fatalf("expected a metadata-only change, got mode %q", metadataOnly.Catalogs[0].Mode)
			}
			fetchLatest(t, p, id)

			// The other "latest" file name must never appear.
			if _, err := bs.Get(context.Background(), store.LatestFilePath(id, !gzip)); err == nil {
				t.Errorf("a stray %s was written", store.LatestFilePath(id, !gzip))
			}
		})
	}
}

// TestPublish_UpdateModeDecidesWhatHappensToUnsubmittedItems covers
// beckn/catalog-core#1: a second publish carrying only new items must keep
// the earlier ones, in "latest" and in the change file, unless updateMode
// is FULL. It starts from the request body, so it also covers updateMode
// being carried from publishDirectives through to catalog-core.
func TestPublish_UpdateModeDecidesWhatHappensToUnsubmittedItems(t *testing.T) {
	for _, merge := range []struct{ name, directive string }{
		{"omitted", ``},
		{"MERGE", `,"updateMode":"MERGE"`},
	} {
		t.Run(merge.name, func(t *testing.T) {
			km := newFakeKeyManager(t, "k1")
			km.domain = "example.test"
			bs := newFakeBlobStore()
			p := newVerifiablePublisher(t, km, bs, nil, &Config{SubscriberID: "k1", PublishLatest: true})
			const id = "example.test/CAT-1"

			// publish submits resource r-<n> and offer o-<n> only.
			publish := func(n, directive string) definition.CatalogPublishOutcome {
				t.Helper()
				body := fmt.Sprintf(`{"context":{"action":"catalog/publish"},"message":{
					"catalogs":[{"id":%q,"descriptor":{"name":"Test"},"provider":{},"resources":[{"id":"r-%s"}],"offers":[{"id":"o-%s"}]}],
					"publishDirectives":[{"catalogId":%q,"catalogType":"REGULAR"%s}]
				}}`, id, n, n, id, directive)
				req, err := p.DecodeRequest(context.Background(), httptest.NewRequest(http.MethodPost, "/catalog/publish", strings.NewReader(body)))
				if err != nil {
					t.Fatalf("DecodeRequest: %v", err)
				}
				result, err := p.Publish(context.Background(), req)
				if err != nil || len(result.Errors) != 0 || len(result.Catalogs) != 1 {
					t.Fatalf("Publish: err=%v result=%+v", err, result)
				}
				return result.Catalogs[0]
			}
			expectLatest := func(resources, offers []string) {
				t.Helper()
				fetchLatest(t, p, id)
				raw, err := bs.Get(context.Background(), store.LatestFilePath(id, false))
				if err != nil {
					t.Fatalf("reading latest: %v", err)
				}
				type item struct {
					ID string `json:"id"`
				}
				var doc struct {
					Catalog struct {
						Resources []item `json:"resources"`
						Offers    []item `json:"offers"`
					} `json:"catalog"`
				}
				if err := json.Unmarshal(raw, &doc); err != nil {
					t.Fatalf("parsing latest: %v", err)
				}
				ids := func(items []item) []string {
					out := make([]string, len(items))
					for i, it := range items {
						out[i] = it.ID
					}
					return out
				}
				if got := ids(doc.Catalog.Resources); !slices.Equal(got, resources) {
					t.Errorf("latest resources = %v, want %v", got, resources)
				}
				if got := ids(doc.Catalog.Offers); !slices.Equal(got, offers) {
					t.Errorf("latest offers = %v, want %v", got, offers)
				}
			}
			expectRemovals := func(oc definition.CatalogPublishOutcome, resources, offers []string) {
				t.Helper()
				if oc.Mode != "change" {
					t.Fatalf("mode = %q, want a change file", oc.Mode)
				}
				var change catalog.ChangeFileDoc
				if err := json.Unmarshal(oc.Content, &change); err != nil {
					t.Fatalf("parsing change file: %v", err)
				}
				if !slices.Equal(change.Resources.Removals, resources) || !slices.Equal(change.Offers.Removals, offers) {
					t.Errorf("removals = %v / %v, want %v / %v", change.Resources.Removals, change.Offers.Removals, resources, offers)
				}
			}

			publish("001", ``)
			expectLatest([]string{"r-001"}, []string{"o-001"})

			merged := publish("002", merge.directive)
			expectLatest([]string{"r-001", "r-002"}, []string{"o-001", "o-002"})
			expectRemovals(merged, nil, nil)

			full := publish("002", `,"updateMode":"FULL"`)
			expectLatest([]string{"r-002"}, []string{"o-002"})
			expectRemovals(full, []string{"r-001"}, []string{"o-001"})
		})
	}
}

// TestPublish_ConcurrentCallsKeepEveryCatalog publishes many different
// catalogs at once. Every call reads, merges and rewrites the one index,
// so without mutual exclusion later writers drop earlier writers' entries.
func TestPublish_ConcurrentCallsKeepEveryCatalog(t *testing.T) {
	km := newFakeKeyManager(t, "k1")
	km.domain = "example.test"
	p := newVerifiablePublisher(t, km, newFakeBlobStore(), nil, &Config{SubscriberID: "k1", PublishLatest: true, Gzip: true})

	const n = 12
	results := make([]definition.PublishResult, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			name := fmt.Sprintf("CAT-%d", i)
			results[i], errs[i] = p.Publish(context.Background(), definition.PublishRequest{
				Catalogs: []definition.CatalogSubmission{{CatalogID: "example.test/" + name, Catalog: validCatalogJSON(name)}},
			})
		}()
	}
	wg.Wait()

	for i := range n {
		if errs[i] != nil || len(results[i].Errors) != 0 {
			t.Errorf("publish %d: err=%v errors=%+v", i, errs[i], results[i].Errors)
		}
	}
	idxRes, err := p.fetcher.FetchIndex(context.Background(), p.IndexURL(), catalog.IndexConditions{})
	if err != nil {
		t.Fatalf("FetchIndex: %v", err)
	}
	if got := len(idxRes.Index.Catalogs); got != n {
		t.Fatalf("index has %d of %d catalogs after concurrent publishes", got, n)
	}
	for i := range n {
		fetchLatest(t, p, fmt.Sprintf("example.test/CAT-%d", i))
	}
}

// TestPublish_WaitingCallStopsWhenItsContextEnds: a call queued behind
// another publish gives up when its own context is cancelled, instead of
// holding the caller indefinitely.
func TestPublish_WaitingCallStopsWhenItsContextEnds(t *testing.T) {
	km := newFakeKeyManager(t, "k1")
	km.domain = "example.test"
	p := newVerifiablePublisher(t, km, newFakeBlobStore(), nil, &Config{SubscriberID: "k1"})

	p.publishLock <- struct{}{} // another publish is in progress
	defer func() { <-p.publishLock }()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := p.Publish(ctx, definitionPublishRequestOneCatalog("example.test/CAT-1"))
	if err == nil {
		t.Fatal("expected Publish to return an error when its context ends while waiting")
	}
}
