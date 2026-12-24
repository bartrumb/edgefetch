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
