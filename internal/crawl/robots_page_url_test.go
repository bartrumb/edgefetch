package crawl

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

func TestFetchChecksRobotsOnRobotsPageURLFirst(t *testing.T) {
	var apiHits atomic.Int32
	apiSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
			return
		}
		apiHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer apiSrv.Close()

	pageSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /blocked-repo\nAllow: /\n"))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer pageSrv.Close()

	allowAll := func(*url.URL) error { return nil }
	// Use a RoundTripper that routes each test server URL to its own TLS client.
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == strings.TrimPrefix(pageSrv.URL, "https://") {
			return pageSrv.Client().Transport.RoundTrip(req)
		}
		return apiSrv.Client().Transport.RoundTrip(req)
	})

	c := NewCrawler(rt, allowAll, DefaultUserAgent, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	call := FetchCall{
		MaxSeconds: 15,
		Options:    Options{Concurrency: 1, IncludeBody: true, RespectRobots: Bool(true)},
		Requests: []Request{{
			ID:            "twin-1",
			URL:           apiSrv.URL + "/repos/ekansa/Open-Context-Data",
			RobotsPageURL: pageSrv.URL + "/blocked-repo",
			Kind:          classify.KindJSON,
		}},
	}
	reply := ExecuteCallWithTrace(context.Background(), c, call, nil, slog.New(slog.NewJSONHandler(io.Discard, nil)), nil)
	if len(reply.Results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(reply.Results))
	}
	res := reply.Results[0]
	if res.Outcome == classify.OutcomeOK {
		t.Fatalf("expected robots refusal for disallowed RobotsPageURL, got ok: %+v", res)
	}
	if res.BlockedPhase != "robots_page" {
		t.Fatalf("expected BlockedPhase=robots_page, got %q (problem=%q)", res.BlockedPhase, res.Problem)
	}
	if got := apiHits.Load(); got != 0 {
		t.Fatalf("expected zero API twin requests when RobotsPageURL is disallowed, got %d", got)
	}

	// Allowed RobotsPageURL proceeds to fetch the API twin.
	call.Requests[0].RobotsPageURL = pageSrv.URL + "/allowed-repo"
	reply = ExecuteCallWithTrace(context.Background(), c, call, nil, slog.New(slog.NewJSONHandler(io.Discard, nil)), nil)
	if len(reply.Results) != 1 || reply.Results[0].Outcome != classify.OutcomeOK {
		t.Fatalf("expected allowed RobotsPageURL to fetch twin, got %+v", reply.Results)
	}
	if got := apiHits.Load(); got != 1 {
		t.Fatalf("expected 1 API twin request when RobotsPageURL is allowed, got %d", got)
	}
}
