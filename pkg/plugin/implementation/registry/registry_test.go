package registry

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/beckn-one/beckn-onix/pkg/model"
	"github.com/beckn-one/beckn-onix/pkg/plugin/implementation/signvalidator"
)

// mockCache is a test double for definition.Cache.
type mockCache struct {
	getFunc func(ctx context.Context, key string) (string, error)
	setKey  string
	setVal  string
	setTTL  time.Duration
	setErr  error
}

func (m *mockCache) Get(ctx context.Context, key string) (string, error) {
	if m.getFunc != nil {
		return m.getFunc(ctx, key)
	}
	return "", errors.New("cache miss")
}
func (m *mockCache) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	m.setKey = key
	m.setVal = value
	m.setTTL = ttl
	return m.setErr
}
func (m *mockCache) Delete(ctx context.Context, key string) error { return nil }
func (m *mockCache) Clear(ctx context.Context) error              { return nil }

// TestValidate ensures the config validation logic works correctly.
func TestValidate(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name        string
		config      *Config
		expectedErr string
	}{
		{
			name:        "should return error for nil config",
			config:      nil,
			expectedErr: "registry config cannot be nil",
		},
		{
			name:        "should return error for empty URL",
			config:      &Config{URL: ""},
			expectedErr: "registry URL cannot be empty",
		},
		{
			name:        "should succeed for valid config",
			config:      &Config{URL: "http://localhost:8080"},
			expectedErr: "",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := validate(tc.config)
			if tc.expectedErr != "" {
				if err == nil {
					t.Fatalf("expected an error but got none")
				}
				if err.Error() != tc.expectedErr {
					t.Errorf("expected error message '%s', but got '%s'", tc.expectedErr, err.Error())
				}
			} else {
				if err != nil {
					t.Fatalf("expected no error, but got: %v", err)
				}
			}
		})
	}
}

// TestNew tests the constructor for the RegistryClient.
func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("should fail with invalid config", func(t *testing.T) {
		_, _, err := New(context.Background(), nil, &Config{URL: ""})
		if err == nil {
			t.Fatal("expected an error for invalid config but got none")
		}
	})

	t.Run("should succeed with valid config and set defaults", func(t *testing.T) {
		cfg := &Config{URL: "http://test.com"}
		client, closer, err := New(context.Background(), nil, cfg)
		if err != nil {
			t.Fatalf("expected no error, but got: %v", err)
		}
		if client == nil {
			t.Fatal("expected client to be non-nil")
		}
		if closer == nil {
			t.Fatal("expected closer to be non-nil")
		}
		// Check if default retry settings are applied (go-retryablehttp defaults)
		if client.client.RetryMax != 4 {
			t.Errorf("expected default RetryMax of 4, but got %d", client.client.RetryMax)
		}
	})

	t.Run("should apply custom retry settings", func(t *testing.T) {
		cfg := &Config{
			URL:          "http://test.com",
			RetryMax:     10,
			RetryWaitMin: 100 * time.Millisecond,
			RetryWaitMax: 1 * time.Second,
		}
		client, _, err := New(context.Background(), nil, cfg)
		if err != nil {
			t.Fatalf("expected no error, but got: %v", err)
		}

		if client.client.RetryMax != cfg.RetryMax {
			t.Errorf("expected RetryMax to be %d, but got %d", cfg.RetryMax, client.client.RetryMax)
		}
		if client.client.RetryWaitMin != cfg.RetryWaitMin {
			t.Errorf("expected RetryWaitMin to be %v, but got %v", cfg.RetryWaitMin, client.client.RetryWaitMin)
		}
		if client.client.RetryWaitMax != cfg.RetryWaitMax {
			t.Errorf("expected RetryWaitMax to be %v, but got %v", cfg.RetryWaitMax, client.client.RetryWaitMax)
		}
	})
}

// TestRegistryClient_Lookup tests the Lookup method.
func TestRegistryClient_Lookup(t *testing.T) {
	t.Parallel()

	t.Run("should succeed and unmarshal response", func(t *testing.T) {
		expectedSubs := []model.Subscription{
			{
				KeyID:            "test-key",
				SigningPublicKey: "test-signing-key",
				EncrPublicKey:    "test-encryption-key",
				ValidFrom:        time.Now(),
				ValidUntil:       time.Now().Add(24 * time.Hour),
				Status:           "SUBSCRIBED",
			},
			{
				KeyID:            "test-key-2",
				SigningPublicKey: "test-signing-key-2",
				EncrPublicKey:    "test-encryption-key-2",
				ValidFrom:        time.Now(),
				ValidUntil:       time.Now().Add(48 * time.Hour),
				Status:           "SUBSCRIBED",
			},
		}

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/lookup" {
				t.Errorf("expected path '/lookup', got '%s'", r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			if err := json.NewEncoder(w).Encode(expectedSubs); err != nil {
				t.Fatalf("failed to write response: %v", err)
			}
		}))
		defer server.Close()

		client, closer, err := New(context.Background(), nil, &Config{URL: server.URL})
		if err != nil {
			t.Fatalf("failed to create client: %v", err)
		}
		defer closer()

		results, err := client.Lookup(context.Background(), &model.Subscription{})
		if err != nil {
			t.Fatalf("lookup failed: %v", err)
		}

		if len(results) != len(expectedSubs) {
			t.Fatalf("expected %d results, but got %d", len(expectedSubs), len(results))
		}

		if results[0].SubscriberID != expectedSubs[0].SubscriberID {
			t.Errorf("expected subscriber ID '%s', got '%s'", expectedSubs[0].SubscriberID, results[0].SubscriberID)
		}
	})

	t.Run("should fail on non-200 status", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
		}))
		defer server.Close()

		client, closer, err := New(context.Background(), nil, &Config{URL: server.URL})
		if err != nil {
			t.Fatalf("failed to create client: %v", err)
		}
		defer closer()

		_, err = client.Lookup(context.Background(), &model.Subscription{})
		if err == nil {
			t.Fatal("expected an error but got none")
		}
	})

	t.Run("should fail on bad JSON response", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, `[{"subscriber_id": "bad-json"`) // Malformed JSON
		}))
		defer server.Close()

		client, closer, err := New(context.Background(), nil, &Config{URL: server.URL, RetryMax: 1})
		if err != nil {
			t.Fatalf("failed to create client: %v", err)
		}
		defer closer()

		_, err = client.Lookup(context.Background(), &model.Subscription{})
		if err == nil {
			t.Fatal("expected an unmarshaling error but got none")
		}
	})
}

// TestRegistryClient_Lookup_Cache tests the caching behaviour of the Lookup method.
func TestRegistryClient_Lookup_Cache(t *testing.T) {
	t.Parallel()

	sub := &model.Subscription{
		Subscriber: model.Subscriber{SubscriberID: "test-np"},
		KeyID:      "key-1",
	}
	expectedCacheKey := "lookup_v3/test-np/key-1"

	t.Run("cache hit skips HTTP call", func(t *testing.T) {
		cached := []model.Subscription{{Subscriber: model.Subscriber{SubscriberID: "test-np"}, SigningPublicKey: "cached-key"}}
		cachedJSON, _ := json.Marshal(cached)

		httpCalled := false
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpCalled = true
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		cache := &mockCache{
			getFunc: func(ctx context.Context, key string) (string, error) {
				return string(cachedJSON), nil
			},
		}
		client, closer, err := New(context.Background(), cache, &Config{URL: server.URL})
		if err != nil {
			t.Fatalf("failed to create client: %v", err)
		}
		defer closer()

		results, err := client.Lookup(context.Background(), sub)
		if err != nil {
			t.Fatalf("Lookup() unexpected error: %v", err)
		}
		if httpCalled {
			t.Error("expected HTTP call to be skipped on cache hit")
		}
		if len(results) != 1 || results[0].SigningPublicKey != "cached-key" {
			t.Errorf("expected cached result, got %+v", results)
		}
	})

	t.Run("cache miss calls HTTP and writes to cache", func(t *testing.T) {
		validUntil := time.Now().Add(10 * time.Minute)
		resp := []model.Subscription{{
			Subscriber:       model.Subscriber{SubscriberID: "test-np"},
			KeyID:            "key-1",
			SigningPublicKey: "registry-key",
			ValidUntil:       validUntil,
		}}

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			json.NewEncoder(w).Encode(resp)
		}))
		defer server.Close()

		cache := &mockCache{}
		client, closer, err := New(context.Background(), cache, &Config{URL: server.URL})
		if err != nil {
			t.Fatalf("failed to create client: %v", err)
		}
		defer closer()

		results, err := client.Lookup(context.Background(), sub)
		if err != nil {
			t.Fatalf("Lookup() unexpected error: %v", err)
		}
		if len(results) != 1 || results[0].SigningPublicKey != "registry-key" {
			t.Errorf("unexpected result: %+v", results)
		}
		if cache.setKey != expectedCacheKey {
			t.Errorf("expected cache key %q, got %q", expectedCacheKey, cache.setKey)
		}
		if cache.setVal == "" {
			t.Error("expected non-empty value written to cache")
		}
		if cache.setTTL <= 0 {
			t.Errorf("expected positive TTL, got %v", cache.setTTL)
		}
	})

	t.Run("corrupt cache value falls through to HTTP", func(t *testing.T) {
		resp := []model.Subscription{{Subscriber: model.Subscriber{SubscriberID: "test-np"}, SigningPublicKey: "fresh-key"}}

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			json.NewEncoder(w).Encode(resp)
		}))
		defer server.Close()

		cache := &mockCache{
			getFunc: func(ctx context.Context, key string) (string, error) {
				return "this is not valid json{{{{", nil
			},
		}
		client, closer, err := New(context.Background(), cache, &Config{URL: server.URL})
		if err != nil {
			t.Fatalf("failed to create client: %v", err)
		}
		defer closer()

		results, err := client.Lookup(context.Background(), sub)
		if err != nil {
			t.Fatalf("Lookup() unexpected error: %v", err)
		}
		if len(results) != 1 || results[0].SigningPublicKey != "fresh-key" {
			t.Errorf("expected HTTP result after corrupt cache, got %+v", results)
		}
	})

	t.Run("cache set error does not fail lookup", func(t *testing.T) {
		resp := []model.Subscription{{Subscriber: model.Subscriber{SubscriberID: "test-np"}, SigningPublicKey: "registry-key"}}

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			json.NewEncoder(w).Encode(resp)
		}))
		defer server.Close()

		cache := &mockCache{setErr: errors.New("redis down")}
		client, closer, err := New(context.Background(), cache, &Config{URL: server.URL})
		if err != nil {
			t.Fatalf("failed to create client: %v", err)
		}
		defer closer()

		results, err := client.Lookup(context.Background(), sub)
		if err != nil {
			t.Fatalf("Lookup() must not fail when cache.Set errors, got: %v", err)
		}
		if len(results) != 1 || results[0].SigningPublicKey != "registry-key" {
			t.Errorf("unexpected result: %+v", results)
		}
	})

	t.Run("zero ValidUntil uses default cache TTL", func(t *testing.T) {
		resp := []model.Subscription{{
			Subscriber:       model.Subscriber{SubscriberID: "test-np"},
			SigningPublicKey: "registry-key",
			// ValidUntil is zero — no expiry in the response
		}}

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			json.NewEncoder(w).Encode(resp)
		}))
		defer server.Close()

		cache := &mockCache{}
		client, closer, err := New(context.Background(), cache, &Config{URL: server.URL})
		if err != nil {
			t.Fatalf("failed to create client: %v", err)
		}
		defer closer()

		_, err = client.Lookup(context.Background(), sub)
		if err != nil {
			t.Fatalf("Lookup() unexpected error: %v", err)
		}
		if cache.setTTL != defaultCacheTTL {
			t.Errorf("expected default TTL %v, got %v", defaultCacheTTL, cache.setTTL)
		}
	})

	t.Run("nil cache behaves as before — no cache operations", func(t *testing.T) {
		resp := []model.Subscription{{Subscriber: model.Subscriber{SubscriberID: "test-np"}, SigningPublicKey: "direct-key"}}

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			json.NewEncoder(w).Encode(resp)
		}))
		defer server.Close()

		client, closer, err := New(context.Background(), nil, &Config{URL: server.URL})
		if err != nil {
			t.Fatalf("failed to create client: %v", err)
		}
		defer closer()

		results, err := client.Lookup(context.Background(), sub)
		if err != nil {
			t.Fatalf("Lookup() unexpected error: %v", err)
		}
		if len(results) != 1 || results[0].SigningPublicKey != "direct-key" {
			t.Errorf("unexpected result: %+v", results)
		}
	})
}

// GHSA-xvr2-rwvm-4g6v: a registry that answers a lookup for one subscriber
// with another subscriber's record must not have that record returned, fresh
// or from the cache.
func TestRegistryClient_Lookup_DropsOtherSubscribersRecord(t *testing.T) {
	answer := []model.Subscription{{
		Subscriber:       model.Subscriber{SubscriberID: "attacker.example.com"},
		KeyID:            "key-1",
		SigningPublicKey: "attacker-key",
		Status:           "SUBSCRIBED",
	}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(answer)
	}))
	defer server.Close()

	cache := &mockCache{}
	client, closer, err := New(context.Background(), cache, &Config{URL: server.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer closer()

	req := &model.Subscription{Subscriber: model.Subscriber{SubscriberID: "victim.example.com"}, KeyID: "key-1"}
	got, err := client.Lookup(context.Background(), req)
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("lookup for victim returned %d record(s), first for %q", len(got), got[0].SubscriberID)
	}
	if cache.setKey != "" {
		t.Fatal("another subscriber's record was cached under the victim's key")
	}

	// A poisoned cache entry is not served either.
	poisoned, _ := json.Marshal(answer)
	cache2 := &mockCache{getFunc: func(context.Context, string) (string, error) { return string(poisoned), nil }}
	client2, closer2, _ := New(context.Background(), cache2, &Config{URL: server.URL})
	defer closer2()
	got, err = client2.Lookup(context.Background(), req)
	if err != nil || len(got) != 0 {
		t.Fatalf("cached record for another subscriber was served: %v, err=%v", got, err)
	}
}

// A long valid_until must not stretch the cache beyond cacheTTL, or a revoked
// key keeps verifying until its original expiry (GHSA-8h5h-6653-979h).
func TestRegistryClient_Lookup_CacheTTLIsCapped(t *testing.T) {
	answer := []model.Subscription{{
		Subscriber: model.Subscriber{SubscriberID: "test-np"}, KeyID: "key-1", SigningPublicKey: "k",
		ValidUntil: time.Now().Add(90 * 24 * time.Hour),
	}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(answer)
	}))
	defer server.Close()
	cache := &mockCache{}
	client, closer, _ := New(context.Background(), cache, &Config{URL: server.URL})
	defer closer()
	if _, err := client.Lookup(context.Background(), &model.Subscription{Subscriber: model.Subscriber{SubscriberID: "test-np"}, KeyID: "key-1"}); err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if cache.setTTL != defaultCacheTTL {
		t.Fatalf("cached for %s, want the %s cap", cache.setTTL, defaultCacheTTL)
	}
}

func TestValidateRegistryURL(t *testing.T) {
	// Malformed URLs only warn in the 1.9 line; an empty one is still an error.
	for _, odd := range []string{"registry.example.com", "ftp://registry.example.com", "http://", "/lookup"} {
		if err := validate(&Config{URL: odd}); err != nil {
			t.Errorf("registry URL %q stops start-up: %v", odd, err)
		}
	}
	if err := validate(&Config{URL: ""}); err == nil {
		t.Error("accepted an empty registry URL")
	}
	for _, good := range []string{"https://registry.example.com", "http://localhost:8080"} {
		if err := validate(&Config{URL: good}); err != nil {
			t.Errorf("rejected registry URL %q: %v", good, err)
		}
	}
}

// Two different {subscriber, key} pairs must not share a cache key, and an
// entry with nothing for this subscriber must not be served as an answer.
func TestRegistryClient_Lookup_CacheKeysDoNotCollide(t *testing.T) {
	var keys []string
	asked := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		_ = json.NewEncoder(w).Encode([]model.Subscription{{Subscriber: model.Subscriber{SubscriberID: "bap.example.com"}, KeyID: "k_1", SigningPublicKey: "k"}})
	}))
	defer server.Close()
	other, _ := json.Marshal([]model.Subscription{{Subscriber: model.Subscriber{SubscriberID: "bap.example.com_k"}, KeyID: "1", SigningPublicKey: "other"}})
	cache := &mockCache{getFunc: func(_ context.Context, key string) (string, error) {
		keys = append(keys, key)
		return string(other), nil // every key "hits" with the other subscriber's entry
	}}
	client, closer, _ := New(context.Background(), cache, &Config{URL: server.URL})
	defer closer()

	a := &model.Subscription{Subscriber: model.Subscriber{SubscriberID: "bap.example.com_k"}, KeyID: "1"}
	b := &model.Subscription{Subscriber: model.Subscriber{SubscriberID: "bap.example.com"}, KeyID: "k_1"}
	if _, err := client.Lookup(context.Background(), a); err != nil {
		t.Fatalf("Lookup a: %v", err)
	}
	got, err := client.Lookup(context.Background(), b)
	if err != nil {
		t.Fatalf("Lookup b: %v", err)
	}
	if len(keys) != 2 || keys[0] == keys[1] {
		t.Fatalf("cache keys collide: %v", keys)
	}
	if asked != 1 || len(got) != 1 || got[0].SigningPublicKey != "k" {
		t.Fatalf("lookup b was answered from the other subscriber's entry: asked=%d got=%v", asked, got)
	}
}

// testSigningKey returns a base64 ed25519 seed and its base64 public key.
func testSigningKey(t *testing.T) (string, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("failed to generate key: %v", err)
	}
	return base64.StdEncoding.EncodeToString(priv.Seed()), base64.StdEncoding.EncodeToString(pub)
}

// lookupCapture starts a registry that records the last lookup it received.
func lookupCapture(t *testing.T) (*httptest.Server, *http.Header, *[]byte) {
	t.Helper()
	var header http.Header
	var body []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header = r.Header.Clone()
		body, _ = io.ReadAll(r.Body)
		_, _ = fmt.Fprint(w, `[{"subscriber_id": "bpp.example.com", "signing_public_key": "k", "status": "SUBSCRIBED"}]`)
	}))
	t.Cleanup(server.Close)
	return server, &header, &body
}

func TestRegistryClient_Lookup_Signed(t *testing.T) {
	t.Parallel()
	seed, pub := testSigningKey(t)
	server, header, body := lookupCapture(t)

	client, _, err := New(context.Background(), nil, &Config{
		URL:               server.URL,
		SubscriberID:      "bap.example.com",
		KeyID:             "bap-key",
		SigningPrivateKey: seed,
	})
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}
	if _, err := client.Lookup(context.Background(), &model.Subscription{
		Subscriber: model.Subscriber{SubscriberID: "bpp.example.com"},
		KeyID:      "bpp-key",
	}); err != nil {
		t.Fatalf("lookup failed: %v", err)
	}

	if got, want := string(*body), `{"subscriber_id":"bpp.example.com","ukId":"bpp-key"}`; got != want {
		t.Errorf("lookup body = %s, want %s", got, want)
	}
	auth := header.Get("Authorization")
	if !strings.HasPrefix(auth, `Signature keyId="bap.example.com|bap-key|ed25519",`) {
		t.Fatalf("Authorization header = %q, want it signed by bap.example.com|bap-key", auth)
	}
	v, _, err := signvalidator.New(context.Background(), &signvalidator.Config{})
	if err != nil {
		t.Fatalf("failed to create validator: %v", err)
	}
	if err := v.Validate(&model.StepContext{Context: context.Background(), Body: *body}, auth, pub, false); err != nil {
		t.Errorf("lookup signature does not verify: %v", err)
	}
}

func TestRegistryClient_Lookup_SignedReadsUkID(t *testing.T) {
	t.Parallel()
	seed, _ := testSigningKey(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `[
			{"subscriber_id": "bpp.example.com", "ukId": "old-key", "signing_public_key": "old", "status": "SUBSCRIBED"},
			{"subscriber_id": "bpp.example.com", "ukId": "new-key", "signing_public_key": "new", "status": "SUBSCRIBED"},
			{"subscriber_id": "bpp.example.com", "key_id": "other-key", "signing_public_key": "other", "status": "SUBSCRIBED"}
		]`)
	}))
	defer server.Close()

	client, _, err := New(context.Background(), nil, &Config{
		URL: server.URL, SubscriberID: "bap.example.com", KeyID: "bap-key", SigningPrivateKey: seed,
	})
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}
	for keyID, want := range map[string]string{"old-key": "old", "new-key": "new", "other-key": "other"} {
		subs, err := client.Lookup(context.Background(), &model.Subscription{
			Subscriber: model.Subscriber{SubscriberID: "bpp.example.com"},
			KeyID:      keyID,
		})
		if err != nil {
			t.Fatalf("lookup failed: %v", err)
		}
		got, err := model.SelectKeyRecord(subs, "bpp.example.com", keyID, time.Now())
		if err != nil {
			t.Fatalf("no record selected for %s: %v", keyID, err)
		}
		if got.SigningPublicKey != want {
			t.Errorf("key for %s = %q, want %q", keyID, got.SigningPublicKey, want)
		}
	}
}

// A registry may answer 200 with a NACK for a key it does not know. That is a
// 401 for the sender. Any other answer that is not a list stays a plain error.
func TestRegistryClient_Lookup_NACK(t *testing.T) {
	t.Parallel()
	seed, _ := testSigningKey(t)
	signed := Config{SubscriberID: "bap.example.com", KeyID: "bap-key", SigningPrivateKey: seed}
	tests := []struct {
		name     string
		cfg      Config
		body     string
		wantCode string
	}{
		{"pre-v2 NACK", signed, `{"message":{"ack":{"status":"NACK"}},"error":{"code":"1001","message":"no record"}}`, "AUT_SUBSCRIBER_NOT_FOUND"},
		{"v2 NACK", signed, `{"message":{"status":"NACK","error":{"code":"X","message":"no record"}}}`, "AUT_SUBSCRIBER_NOT_FOUND"},
		{"NACK of an unsigned lookup", Config{}, `{"message":{"ack":{"status":"NACK"}}}`, "AUT_SUBSCRIBER_NOT_FOUND"},
		{"ACK without records", signed, `{"message":{"ack":{"status":"ACK"}}}`, ""},
		{"other object", signed, `{"error":"unavailable"}`, ""},
		{"not JSON", signed, `<html>Bad gateway</html>`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = fmt.Fprint(w, tt.body)
			}))
			defer server.Close()
			cfg := tt.cfg
			cfg.URL = server.URL
			client, _, err := New(context.Background(), nil, &cfg)
			if err != nil {
				t.Fatalf("failed to create client: %v", err)
			}
			_, err = client.Lookup(context.Background(), &model.Subscription{
				Subscriber: model.Subscriber{SubscriberID: "bpp.example.com"},
				KeyID:      "bpp-key",
			})
			if err == nil {
				t.Fatal("expected an error, got none")
			}
			var coded *model.CodedErr
			if !errors.As(err, &coded) {
				if tt.wantCode != "" {
					t.Fatalf("error = %v, want code %s", err, tt.wantCode)
				}
				return
			}
			if coded.Code != tt.wantCode || coded.HTTPStatus() != http.StatusUnauthorized {
				t.Errorf("got code %q with status %d, want code %q (401 if set)", coded.Code, coded.HTTPStatus(), tt.wantCode)
			}
		})
	}
}

func TestRegistryClient_Lookup_UnsignedByDefault(t *testing.T) {
	t.Parallel()
	server, header, body := lookupCapture(t)

	client, _, err := New(context.Background(), nil, &Config{URL: server.URL})
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}
	sub := &model.Subscription{Subscriber: model.Subscriber{SubscriberID: "bpp.example.com"}, KeyID: "bpp-key"}
	if _, err := client.Lookup(context.Background(), sub); err != nil {
		t.Fatalf("lookup failed: %v", err)
	}

	if auth := header.Get("Authorization"); auth != "" {
		t.Errorf("Authorization header = %q, want none", auth)
	}
	want, _ := json.Marshal(sub)
	if string(*body) != string(want) {
		t.Errorf("lookup body = %s, want %s", *body, want)
	}
}

func TestValidate_SigningConfig(t *testing.T) {
	t.Parallel()
	seed, _ := testSigningKey(t)
	tests := []struct {
		name    string
		cfg     Config
		wantErr string
	}{
		{"all three set", Config{SubscriberID: "a", KeyID: "k", SigningPrivateKey: seed}, ""},
		{"key missing", Config{SubscriberID: "a", KeyID: "k"}, "must be set together"},
		{"subscriber missing", Config{KeyID: "k", SigningPrivateKey: seed}, "must be set together"},
		{"key not base64", Config{SubscriberID: "a", KeyID: "k", SigningPrivateKey: "not base64!"}, "not valid base64"},
		{"key wrong length", Config{SubscriberID: "a", KeyID: "k", SigningPrivateKey: base64.StdEncoding.EncodeToString([]byte("short"))}, "want a 32-byte ed25519 seed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.cfg.URL = "https://registry.example.com"
			err := validate(&tt.cfg)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("validate() = %v, want error containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestConfig_StringRedactsSigningKey(t *testing.T) {
	t.Parallel()
	seed, _ := testSigningKey(t)
	cfg := &Config{URL: "https://registry.example.com", SubscriberID: "a", KeyID: "k", SigningPrivateKey: seed}
	for _, s := range []string{fmt.Sprintf("%+v", cfg), fmt.Sprintf("%v", *cfg)} {
		if strings.Contains(s, seed) {
			t.Errorf("formatted config contains the signing key: %s", s)
		}
	}
	if cfg.SigningPrivateKey != seed {
		t.Error("String() changed the config")
	}
}
