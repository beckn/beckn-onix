package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/beckn-one/beckn-onix/core/module"
	"github.com/beckn-one/beckn-onix/core/module/handler"
	"github.com/beckn-one/beckn-onix/pkg/log"
	"github.com/beckn-one/beckn-onix/pkg/plugin/definition"
	"github.com/beckn-one/beckn-onix/pkg/plugin/implementation/catalogcrawler"
	"github.com/beckn-one/beckn-onix/pkg/plugin/implementation/reqpreprocessor"
)

// chunked hides the length of r so the request carries no Content-Length,
// as a chunked upload does.
type chunked struct{ io.Reader }

func TestLimitRequestBody(t *testing.T) {
	const limit = 16

	t.Run("declared length over the limit is refused unread", func(t *testing.T) {
		called := false
		h := limitRequestBody(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }), limit)
		req := httptest.NewRequest(http.MethodPost, "/bpp/receiver/discover", strings.NewReader(strings.Repeat("a", limit+1)))
		rr := httptest.NewRecorder()

		h.ServeHTTP(rr, req)

		if rr.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("status = %d, want 413", rr.Code)
		}
		if called {
			t.Error("the handler ran for a request over the limit")
		}
		if ct := rr.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", ct)
		}
		if !strings.Contains(rr.Body.String(), `"ack":{"status":"NACK"}`) {
			t.Errorf("body = %s, want a NACK envelope", rr.Body.String())
		}
	})

	t.Run("undeclared length over the limit fails the read", func(t *testing.T) {
		var readErr error
		h := limitRequestBody(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			_, readErr = io.ReadAll(r.Body)
		}), limit)
		req := httptest.NewRequest(http.MethodPost, "/bpp/receiver/discover", chunked{strings.NewReader(strings.Repeat("a", limit+1))})
		if req.ContentLength > 0 {
			t.Fatalf("test setup: ContentLength = %d, want it unknown", req.ContentLength)
		}

		h.ServeHTTP(httptest.NewRecorder(), req)

		var tooLarge *http.MaxBytesError
		if !errors.As(readErr, &tooLarge) {
			t.Errorf("read error = %v, want *http.MaxBytesError", readErr)
		}
	})

	t.Run("body at the limit passes through intact", func(t *testing.T) {
		want := strings.Repeat("a", limit)
		var got []byte
		h := limitRequestBody(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			got, _ = io.ReadAll(r.Body)
		}), limit)
		rr := httptest.NewRecorder()

		h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/bpp/receiver/discover", strings.NewReader(want)))

		if rr.Code != http.StatusOK || string(got) != want {
			t.Errorf("status = %d, body = %q; want 200 and the body unchanged", rr.Code, got)
		}
	})
}

func TestMaxBodyBytesDefault(t *testing.T) {
	for _, configured := range []int64{0, -1} {
		if got := (httpConfig{MaxBodyBytes: configured}).maxBodyBytes(); got != defaultMaxBodyBytes {
			t.Errorf("maxBodyBytes() with %d configured = %d, want the default %d", configured, got, defaultMaxBodyBytes)
		}
	}
	if got := (httpConfig{MaxBodyBytes: 2048}).maxBodyBytes(); got != 2048 {
		t.Errorf("maxBodyBytes() = %d, want 2048", got)
	}
}

// The limit must sit in front of every route the server exposes, so it is
// asserted on the handler newServer returns and not on a single module.
func TestNewServerLimitsRequestBody(t *testing.T) {
	cfg := &Config{Modules: []module.Config{}, HTTP: httpConfig{Port: "8080", MaxBodyBytes: 16}}
	srv, err := newServer(context.Background(), new(MockPluginManager), cfg)
	if err != nil {
		t.Fatalf("newServer() error = %v", err)
	}
	rr := httptest.NewRecorder()

	srv.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/any/route", strings.NewReader(strings.Repeat("a", 17))))

	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", rr.Code)
	}
}

// adapterLog receives the adapter log while this package's tests run. The
// logger can be configured only once per process, so it is set here, before
// any test can configure it through run.
var adapterLog = func() *os.File {
	f, err := os.CreateTemp("", "adapter-log")
	if err != nil {
		panic(err)
	}
	os.Remove(f.Name())
	stdout := os.Stdout
	os.Stdout = f
	defer func() { os.Stdout = stdout }()
	if err := log.InitStdout("warn"); err != nil {
		panic(err)
	}
	return f
}()

// Every rejection for size writes one warn line that says who sent the
// request, whichever layer notices the limit (#957).
func TestSizeRejectionIsLoggedOnce(t *testing.T) {
	const limit = 16
	ctx := context.Background()
	std, err := handler.NewStdHandler(ctx, new(MockPluginManager), &handler.Config{}, "test")
	if err != nil {
		t.Fatalf("NewStdHandler() error = %v", err)
	}
	preprocess, err := reqpreprocessor.NewPreProcessor(&reqpreprocessor.Config{Role: "bpp"})
	if err != nil {
		t.Fatalf("NewPreProcessor() error = %v", err)
	}
	crawl, err := catalogcrawler.NewHandler(ctx, struct{ definition.Crawler }{}, &handler.Config{BasePath: "/crawl/"}, "test")
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}

	tests := []struct {
		name     string
		next     http.Handler
		path     string
		declared bool
		want     string
	}{
		{"declared length", preprocess(std), "/bpp/receiver/select", true, "contentLength=66"},
		{"chunked, reqpreprocessor", preprocess(std), "/bpp/receiver/select", false, "contentLength=-1"},
		{"chunked, standard handler", std, "/bap/caller/select", false, "contentLength=-1"},
		{"chunked, crawl trigger", crawl, "/crawl/trigger", false, "contentLength=-1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start, _ := adapterLog.Seek(0, io.SeekEnd)
			var remoteAddr string
			limited := limitRequestBody(tt.next, limit)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				remoteAddr = r.RemoteAddr
				limited.ServeHTTP(w, r)
			}))
			defer srv.Close()
			var body io.Reader = strings.NewReader(`"` + strings.Repeat("a", 64) + `"`)
			if !tt.declared {
				body = chunked{body}
			}

			resp, err := http.Post(srv.URL+tt.path, "application/json", body)
			if err != nil {
				t.Fatalf("Post() error = %v", err)
			}
			resp.Body.Close()

			if resp.StatusCode != http.StatusRequestEntityTooLarge {
				t.Errorf("status = %d, want 413", resp.StatusCode)
			}
			logged, _ := io.ReadAll(io.NewSectionReader(adapterLog, start, 1<<20))
			lines := strings.Split(strings.TrimSpace(string(logged)), "\n")
			if len(lines) != 1 || lines[0] == "" {
				t.Fatalf("logged %q, want exactly one line", logged)
			}
			var entry struct{ Level, Message string }
			if err := json.Unmarshal([]byte(lines[0]), &entry); err != nil {
				t.Fatalf("log line is not JSON: %v: %s", err, lines[0])
			}
			if entry.Level != "warn" {
				t.Errorf("level = %q, want warn", entry.Level)
			}
			want := "over the 16 byte limit: method=POST path=" + tt.path + " remoteAddr=" + remoteAddr + " " + tt.want
			if !strings.HasSuffix(entry.Message, want) {
				t.Errorf("message = %q, want it to end with %q", entry.Message, want)
			}
		})
	}
}
