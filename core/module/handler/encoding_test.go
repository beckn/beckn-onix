package handler

import (
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/beckn-one/beckn-onix/pkg/model"
	"github.com/beckn-one/beckn-onix/pkg/plugin/definition"
)

// bodyRecordingStep records the body the response steps are given, which is the
// body that gets audited and signed.
type bodyRecordingStep struct{ body []byte }

func (s *bodyRecordingStep) RunOnResponse(_ *model.StepContext, rctx *model.ResponseStepContext) error {
	s.body = append([]byte(nil), rctx.Body...)
	return nil
}

// TestProxy_CallerAcceptEncodingDoesNotReachUpstream covers #973: a caller that
// asks for compression must not make the response steps (audit, ack signing)
// see a compressed body.
func TestProxy_CallerAcceptEncodingDoesNotReachUpstream(t *testing.T) {
	const ack = `{"message":{"ack":{"status":"ACK"}}}`
	var upstreamSaw string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamSaw = r.Header.Get("Accept-Encoding")
		w.Header().Set("Content-Type", "application/json")
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Write([]byte(ack))
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		gz.Write([]byte(ack))
		gz.Close()
	}))
	defer upstream.Close()
	upstreamURL, _ := url.Parse(upstream.URL)

	clients := map[string]*http.Client{
		"default client": http.DefaultClient,
		"adapter client": newHTTPClient(&HttpClientConfig{}, nil, nil),
	}
	for name, client := range clients {
		t.Run(name, func(t *testing.T) {
			upstreamSaw = ""
			stepCtx := &model.StepContext{
				Context: context.Background(),
				Route:   &model.Route{TargetType: "url", URL: upstreamURL},
			}
			req := httptest.NewRequest(http.MethodPost, "/bpp/receiver/", strings.NewReader(`{}`))
			req.Header.Set("Accept-Encoding", "gzip, deflate, br")
			rr := httptest.NewRecorder()
			step := &bodyRecordingStep{}
			var responseBody []byte

			proxy(stepCtx, req, rr, client, []definition.ResponseStep{step}, &responseBody)

			if upstreamSaw == "gzip, deflate, br" {
				t.Errorf("the caller's Accept-Encoding reached the upstream")
			}
			if string(step.body) != ack {
				t.Errorf("response steps saw %q, want the decoded body %q", step.body, ack)
			}
			if string(responseBody) != ack {
				t.Errorf("responseBody = %q, want %q", responseBody, ack)
			}
			if got := rr.Header().Get("Content-Encoding"); got != "" {
				t.Errorf("caller got Content-Encoding %q for a decoded body", got)
			}
			if rr.Body.String() != ack {
				t.Errorf("caller got %q, want %q", rr.Body.String(), ack)
			}
		})
	}
}
