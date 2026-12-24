package hub

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubstore"
)

func TestV2914MapReportsTruncationAndUnexpandedSitemaps(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	rte.mu.Lock()
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		switch {
		case strings.HasSuffix(rq.URL, "/llms.txt"):
			return crawl.Result{
				ID: rq.ID, URL: rq.URL, Status: 200, Outcome: classify.OutcomeOK,
				Body: "# Docs\n- [A](https://example.com/a)\n- [B](https://example.com/b)\n- [C](https://example.com/c)\n- [D](https://example.com/d)\n",
			}
		case strings.HasSuffix(rq.URL, "/sitemap-index.xml"):
			return crawl.Result{
				ID: rq.ID, URL: rq.URL, Status: 200, Outcome: classify.OutcomeOK,
				Body: `<?xml version="1.0"?><sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><sitemap><loc>https://example.com/sitemap-0.xml</loc></sitemap></sitemapindex>`,
			}
		case rq.URL == "https://example.com/":
			return crawl.Result{ID: rq.ID, URL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, Body: `<html><body><a href="/a">A</a></body></html>`}
		default:
			return crawl.Result{ID: rq.ID, URL: rq.URL, Status: 404, Outcome: classify.OutcomeSkip}
		}
	}
	rte.mu.Unlock()

	rec, body := doJSONReq(t, rte.handler, "POST", "/v1/map", map[string]any{
		"url":   "https://example.com/",
		"limit": 2,
	}, nil, nil)
	if rec.Code != http.StatusOK || body["ok"] != true {
		t.Fatalf("map failed: code=%d body=%+v", rec.Code, body)
	}
	if body["total"] != float64(2) || body["truncated"] != true || body["hasMore"] != true {
		t.Fatalf("expected truncated=true hasMore=true total=2, got %+v", body)
	}
	if dt, _ := body["discoveredTotal"].(float64); dt < 4 {
		t.Fatalf("expected discoveredTotal >= 4, got %v", body["discoveredTotal"])
	}
	if unexp, _ := body["unexpandedSitemaps"].(float64); unexp != 1 {
		t.Fatalf("expected unexpandedSitemaps=1, got %v", body["unexpandedSitemaps"])
	}
}

func TestV2914MarkdownSyntheticFencesAndRawFormatOnMdArtifact(t *testing.T) {
	codeBlock := "```go\n" + strings.Repeat("fmt.Println(\"hello\")\n", 40) + "```\n"
	htmlDoc := "<html><body><main><h1>Code</h1><pre><code>" + strings.Repeat("fmt.Println(\"hello\")\n", 40) + "</code></pre></main></body></html>"

	diskStore, err := hubstore.NewStore(t.TempDir(), 0)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	artID, _, _, err := diskStore.PersistMarkdownArtifact("owner", "https://example.com/code", "Code", codeBlock, false)
	if err != nil {
		t.Fatalf("PersistArtifact: %v", err)
	}

	// 1. Default/markdown format mid-fence sets syntheticFences:true.
	pgMd, st, code := diskStore.ReadArtifactPageWithFormat("owner", true, artID, "markdown", 0, 80)
	if st != 200 || code != "" || pgMd["format"] != "markdown" || pgMd["syntheticFences"] != true {
		t.Fatalf("expected syntheticFences=true on mid-fence markdown page, got st=%d code=%q pg=%+v", st, code, pgMd)
	}
	// 2. Explicit format="raw" on md: artifact returns verbatim slice with format="raw" and no syntheticFences.
	pgRaw, stRaw, codeRaw := diskStore.ReadArtifactPageWithFormat("owner", true, artID, "raw", 0, 80)
	if stRaw != 200 || codeRaw != "" || pgRaw["format"] != "raw" || pgRaw["syntheticFences"] != nil {
		t.Fatalf("expected verbatim format=raw without syntheticFences, got st=%d code=%q pg=%+v", stRaw, codeRaw, pgRaw)
	}
	if pgRaw["content"] != codeBlock[:80] {
		t.Fatalf("raw slice mismatch:\n got: %q\nwant: %q", pgRaw["content"], codeBlock[:80])
	}

	// 3. Scrape cutMarkdown mid-fence also sets syntheticFences:true.
	h := NewRouteHandler(RouteDeps{
		DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			return crawl.FetchReply{Results: []crawl.Result{{
				ID: "scrape-1", URL: call.Requests[0].URL, FinalURL: call.Requests[0].URL,
				Status: 200, Outcome: classify.OutcomeOK, ContentType: "text/html", Body: htmlDoc,
			}}}, "agent:node-1", http.StatusOK, nil
		},
	})
	out, _, scSt := h.ExecuteScrape(context.Background(), ScrapeRequest{
		URL: "https://example.com/code", MaxChars: 80,
	}, http.Header{}, "owner")
	if scSt != 200 || out["truncated"] != true || out["syntheticFences"] != true {
		t.Fatalf("expected scrape mid-fence truncation to set syntheticFences=true, got st=%d out=%+v", scSt, out)
	}
}

func TestV2914InteractClickNavigationOmitsFalseRedirect(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	rte.mu.Lock()
	rte.hasBrowser = true
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		return crawl.Result{
			URL:      rq.URL,
			FinalURL: "https://example.com/js/page/2/",
			Status:   http.StatusOK,
			Outcome:  classify.OutcomeOK,
			Rendered: true,
			Body:     `<html><body><main><h1>Page 2</h1><p>Quotes on page two.</p></main></body></html>`,
			ActionResults: []browser.ActionResult{
				{Index: 0, Type: "click", Status: "ok", URLChanged: true, DOMChanged: true},
			},
		}
	}
	rte.mu.Unlock()

	rec, body := doJSONReq(t, rte.handler, "POST", "/v1/interact", map[string]any{
		"url":     "https://example.com/js/",
		"actions": []any{map[string]any{"type": "click", "ref": 1}},
	}, nil, nil)
	if rec.Code != http.StatusOK || body["ok"] != true {
		t.Fatalf("interact failed: code=%d body=%+v", rec.Code, body)
	}
	if body["redirected"] != nil || body["redirectNote"] != nil {
		t.Fatalf("click navigation must not emit redirected/redirectNote, got redirected=%v note=%v", body["redirected"], body["redirectNote"])
	}
}
