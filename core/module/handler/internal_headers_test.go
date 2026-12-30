package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/beckn-one/beckn-onix/pkg/model"
)

func TestProxy_InternalHeadersDoNotReachUpstream(t *testing.T) {
	var got http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Write([]byte(`{}`))
	}))
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)

	ctx := &model.StepContext{
		Context: context.Background(),
		Route:   &model.Route{TargetType: "url", URL: target},
	}
	req := httptest.NewRequest(http.MethodPost, "/bpp/receiver/", strings.NewReader(`{}`))
	req.Header.Set("X-Module-Name", "bppReceiver")
	req.Header.Set("X-Role", "bpp")
	var body []byte

	proxy(ctx, req, httptest.NewRecorder(), http.DefaultClient, nil, &body)

	for _, h := range []string{"X-Module-Name", "X-Role"} {
		if v := got.Get(h); v != "" {
			t.Errorf("%s reached the upstream: %q", h, v)
		}
	}
}
