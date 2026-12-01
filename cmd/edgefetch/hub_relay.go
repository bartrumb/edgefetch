package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/url"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/hub"
)

// newLocalHubRelay answers requests relayed by the hub with a full Go hub running in-process on this node, using the node's
// own crawler and URL policy. The in-process hub is created on the first relayed request and authenticates with a
// random per-process token that never leaves this process, so the hub's normal auth checks still run.
func newLocalHubRelay(crawler *crawl.Crawler, allow func(*url.URL) error, log *slog.Logger) agent.HubRelayFunc {
	var (
		once  sync.Once
		srv   *hub.Server
		token string
	)
	return func(ctx context.Context, req agent.RelayRequest) agent.RelayResponse {
		once.Do(func() {
			b := make([]byte, 32)
			_, _ = rand.Read(b)
			token = hex.EncodeToString(b)
			srv = hub.NewServer(hub.Config{
				CallerToken:     token,
				FallbackCrawler: crawler,
				Allow:           allow,
				Logger:          log,
				// Collections live on the Cloudflare hub that forwards the request, never on the node.
				NoLocalCollections: true,
			})
		})
		body, err := base64.StdEncoding.DecodeString(req.BodyB64)
		if err != nil {
			return relayJSONError(http.StatusBadRequest, "relay_body_not_base64")
		}
		target := "http://relay.invalid" + req.Path
		if req.RawQuery != "" {
			target += "?" + req.RawQuery
		}
		hr, err := http.NewRequestWithContext(ctx, req.Method, target, bytes.NewReader(body))
		if err != nil {
			return relayJSONError(http.StatusBadRequest, "relay_bad_request")
		}
		for k, v := range req.Headers {
			hr.Header.Set(k, v)
		}
		hr.Header.Set("Authorization", "Bearer "+token)
		hr.RemoteAddr = "127.0.0.1:0"

		rec := newCappedRecorder(agent.MaxRelayResponseBytes)
		srv.ServeHTTP(rec, hr)
		if rec.overflow {
			return relayJSONError(http.StatusBadGateway, "relay_response_too_large")
		}
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		return agent.RelayResponse{
			Status:  status,
			Headers: agent.FilterRelayResponseHeaders(rec.header),
			BodyB64: base64.StdEncoding.EncodeToString(rec.buf.Bytes()),
		}
	}
}

func relayJSONError(status int, code string) agent.RelayResponse {
	return agent.RelayResponse{
		Status:  status,
		Headers: map[string]string{"content-type": "application/json"},
		BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"ok":false,"error":"` + code + `"}`)),
	}
}

// cappedRecorder is a minimal http.ResponseWriter that buffers up to max bytes and flags anything larger.
type cappedRecorder struct {
	header   http.Header
	buf      bytes.Buffer
	status   int
	max      int
	overflow bool
}

func newCappedRecorder(max int) *cappedRecorder {
	return &cappedRecorder{header: http.Header{}, max: max}
}

func (r *cappedRecorder) Header() http.Header { return r.header }

func (r *cappedRecorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}

func (r *cappedRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	if r.buf.Len()+len(p) > r.max {
		r.overflow = true
		return len(p), nil
	}
	return r.buf.Write(p)
}

// Flush satisfies http.Flusher for streaming handlers; the whole response is returned at once.
func (r *cappedRecorder) Flush() {}
