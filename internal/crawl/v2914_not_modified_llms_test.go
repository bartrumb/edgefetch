package crawl

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

func TestV2914NotModifiedScrapeSkipsAuxiliaryLlmsFetch(t *testing.T) {
	var llmsHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.WriteHeader(http.StatusNotFound)
		case "/llms.txt":
			llmsHits.Add(1)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("# Site\n"))
		case "/page":
			if r.Header.Get("If-None-Match") == `"v1"` {
				w.Header().Set("ETag", `"v1"`)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("ETag", `"v1"`)
			_, _ = w.Write([]byte("<html><body><p>Hello</p></body></html>"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewCrawler(srv.Client().Transport, func(*url.URL) error { return nil }, "EdgeFetchTest/1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	res := c.Run(context.Background(), []Request{{
		ID:           "reval-1",
		URL:          srv.URL + "/page",
		Kind:         classify.KindScrape,
		IfNoneMatch:  `"v1"`,
		DiscoverLlms: Bool(true),
	}}, Options{PauseMs: 1, PauseJitterMs: 0, DiscoverLlms: Bool(true)})
	if len(res) != 1 || res[0].Status != http.StatusNotModified || res[0].Outcome != classify.OutcomeOK {
		t.Fatalf("expected 304 OutcomeOK, got %+v", res)
	}
	if llmsHits.Load() != 0 {
		t.Fatalf("304 Not Modified must not trigger /llms.txt fetch; got %d hits", llmsHits.Load())
	}
}

func TestV2915ColdCompanionMarkdownUsesLinkAlternateWithoutGuessed404OrSelfPause(t *testing.T) {
	var guessedMdHits, indexMdHits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
		case "/llms.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("# Site\n\n- Platform: https://" + r.Host + "/platform/\n"))
		case "/platform/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Platform</title><link rel="alternate" type="text/markdown" href="/platform/index.md"></head><body><main><h1>Platform</h1><p>HTML body</p></main></body></html>`))
		case "/platform.md":
			guessedMdHits.Add(1)
			w.WriteHeader(http.StatusNotFound)
		case "/platform/index.md":
			indexMdHits.Add(1)
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			_, _ = w.Write([]byte("# Platform\n\nCompanion markdown directly from link rel=alternate index.md."))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var totalSleepMs atomic.Int64
	c := NewCrawler(srv.Client().Transport, func(*url.URL) error { return nil }, "EdgeFetchTest/1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.Sleep = func(_ context.Context, d time.Duration) error {
		totalSleepMs.Add(d.Milliseconds())
		return nil
	}
	res := c.Run(context.Background(), []Request{{
		ID:           "cold-comp-1",
		URL:          srv.URL + "/platform/",
		Kind:         classify.KindScrape,
		DiscoverLlms: Bool(true),
	}}, Options{PauseMs: 1500, PauseJitterMs: 500, DiscoverLlms: Bool(true)})
	if len(res) != 1 || res[0].Outcome != classify.OutcomeOK {
		t.Fatalf("expected OutcomeOK, got %+v", res)
	}
	if guessedMdHits.Load() != 0 {
		t.Fatalf("must not waste a 404 request on guessed /platform.md when HTML declares link rel=alternate; got %d", guessedMdHits.Load())
	}
	if indexMdHits.Load() != 1 {
		t.Fatalf("expected 1 fetch of /platform/index.md, got %d", indexMdHits.Load())
	}
	if res[0].Llms == nil || !res[0].Llms.UsedCompanionMd || res[0].Llms.CompanionMdURL != srv.URL+"/platform/index.md" {
		t.Fatalf("expected UsedCompanionMd from /platform/index.md, got %+v", res[0].Llms)
	}
	if totalSleepMs.Load() != 0 {
		t.Fatalf("cold companion markdown probe must not sleep PauseMs self-pause; slept %dms", totalSleepMs.Load())
	}

	// Verify robots.txt Crawl-delay is STILL honoured on companion probes.
	srvDelay := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nCrawl-delay: 1\nAllow: /\n"))
		case "/llms.txt":
			w.WriteHeader(http.StatusNotFound)
		case "/page/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><head><link rel="alternate" type="text/markdown" href="/page/index.md"></head><body><p>Body</p></body></html>`))
		case "/page/index.md":
			w.Header().Set("Content-Type", "text/markdown")
			_, _ = w.Write([]byte("# Page\n\nCompanion markdown body with Crawl-delay enforced."))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srvDelay.Close()

	var delaySleepMs atomic.Int64
	cDelay := NewCrawler(srvDelay.Client().Transport, func(*url.URL) error { return nil }, "EdgeFetchTest/1.0", slog.New(slog.NewTextHandler(io.Discard, nil)))
	cDelay.Sleep = func(_ context.Context, d time.Duration) error {
		delaySleepMs.Add(d.Milliseconds())
		return nil
	}
	resDelay := cDelay.Run(context.Background(), []Request{{
		ID:           "cold-delay-1",
		URL:          srvDelay.URL + "/page/",
		Kind:         classify.KindScrape,
		DiscoverLlms: Bool(true),
	}}, Options{PauseMs: 100, PauseJitterMs: 0, DiscoverLlms: Bool(true)})
	if len(resDelay) != 1 || resDelay[0].Outcome != classify.OutcomeOK || resDelay[0].Llms == nil || !resDelay[0].Llms.UsedCompanionMd {
		t.Fatalf("expected UsedCompanionMd on Crawl-delay site, got %+v", resDelay)
	}
	if delaySleepMs.Load() < 1000 {
		t.Fatalf("expected robots.txt Crawl-delay: 1 to be honoured (>=1000ms), got %dms", delaySleepMs.Load())
	}
}
