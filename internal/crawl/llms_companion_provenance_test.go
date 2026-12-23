package crawl

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

func TestCompanionMarkdownProvenanceAndStaleGuard(t *testing.T) {
	t.Parallel()
	var htmlLastMod, mdLastMod string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
		case "/llms.txt":
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			_, _ = w.Write([]byte("# Docs\n\n- [Guide](/guide/index.md): Architecture guide\n"))
		case "/guide/index.md", "/guide.md":
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			w.Header().Set("ETag", `W/"md-1"`)
			if mdLastMod != "" {
				w.Header().Set("Last-Modified", mdLastMod)
			}
			_, _ = w.Write([]byte("# Guide\n\nCompanion markdown body with sufficient length for acceptance.\n"))
		case "/guide/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("ETag", `W/"html-2"`)
			if htmlLastMod != "" {
				w.Header().Set("Last-Modified", htmlLastMod)
			}
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Guide</title></head><body><main><h1>Guide</h1><p>Fresh live HTML body with new April update sentence.</p></main></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Case A: fresh companion .md (same/newer Last-Modified) is used and carries companion metadata + hash.
	htmlLastMod = "Mon, 01 Jan 2026 00:00:00 GMT"
	mdLastMod = "Wed, 22 Apr 2026 12:00:00 GMT"
	discardLog := slog.New(slog.NewTextHandler(io.Discard, nil))
	allowLocal := func(*url.URL) error { return nil }
	cFresh := NewCrawler(srv.Client().Transport, allowLocal, "EdgeFetch-Test/1.0", discardLog)
	resFresh := cFresh.Run(context.Background(), []Request{{
		ID: "1", URL: srv.URL + "/guide/", Kind: classify.KindScrape,
		DiscoverLlms: Bool(true), PreferLlmsMarkdown: Bool(true),
	}}, Options{IncludeBody: true, PauseMs: 1, RespectRobots: Bool(false)})
	if len(resFresh) != 1 || resFresh[0].Llms == nil {
		t.Fatalf("fresh case missing Llms discovery: %+v", resFresh)
	}
	lFresh := resFresh[0].Llms
	if !lFresh.UsedCompanionMd || lFresh.CompanionStale {
		t.Fatalf("fresh case expected UsedCompanionMd=true CompanionStale=false, got %+v", lFresh)
	}
	if !strings.Contains(lFresh.CompanionContentType, "text/markdown") || lFresh.CompanionSHA256 == "" || lFresh.CompanionETag != `W/"md-1"` || lFresh.CompanionLastModified != mdLastMod {
		t.Fatalf("fresh case missing companion provenance fields: %+v", lFresh)
	}

	// Case B: stale companion .md (HTML Last-Modified strictly newer) must NOT overwrite live HTML.
	htmlLastMod = "Wed, 22 Apr 2026 12:00:00 GMT"
	mdLastMod = "Mon, 01 Jan 2026 00:00:00 GMT"
	cStale := NewCrawler(srv.Client().Transport, allowLocal, "EdgeFetch-Test/1.0", discardLog)
	resStale := cStale.Run(context.Background(), []Request{{
		ID: "1", URL: srv.URL + "/guide/", Kind: classify.KindScrape,
		DiscoverLlms: Bool(true), PreferLlmsMarkdown: Bool(true),
	}}, Options{IncludeBody: true, PauseMs: 1, RespectRobots: Bool(false)})
	if len(resStale) != 1 || resStale[0].Llms == nil {
		t.Fatalf("stale case missing Llms discovery: %+v", resStale)
	}
	lStale := resStale[0].Llms
	if lStale.UsedCompanionMd || !lStale.CompanionStale {
		t.Fatalf("stale case expected UsedCompanionMd=false CompanionStale=true, got %+v", lStale)
	}
	if !strings.Contains(resStale[0].Markdown, "new April update sentence") {
		t.Fatalf("stale case must keep live HTML markdown, got:\n%s", resStale[0].Markdown)
	}
}
