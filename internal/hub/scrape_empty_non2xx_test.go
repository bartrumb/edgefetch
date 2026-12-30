package hub

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestScrapeReturnsOKFalseOnNon2xxAndEmptyMarkdown(t *testing.T) {
	t.Run("unfollowed 302 redirect returns ok false", func(t *testing.T) {
		h := newTestScrapeRouteHandler(func(_ context.Context, _ crawl.FetchCall) (crawl.FetchReply, string, error) {
			return crawl.FetchReply{
				Results: []crawl.Result{{
					ID:          "scrape-1",
					URL:         "https://example.com/rest/api/2/issue/MDEV-30000",
					FinalURL:    "https://example.com/rest/api/2/issue/MDEV-30000",
					Status:      http.StatusFound,
					Outcome:     classify.OutcomeOK,
					ContentType: "text/html; charset=utf-8",
					Body:        "",
				}},
			}, "node-1", nil
		})
		body, _, status := h.ExecuteScrape(context.Background(), ScrapeRequest{URL: "https://example.com/rest/api/2/issue/MDEV-30000", NoCache: true}, http.Header{}, "owner-1")
		if body["ok"] != false {
			t.Fatalf("expected ok=false for HTTP 302 scrape, got status=%d body=%+v", status, body)
		}
		if status == http.StatusOK {
			t.Fatalf("expected non-200 HTTP status for 302 scrape refusal, got %d", status)
		}
	})

	t.Run("200 response with empty markdown returns ok false", func(t *testing.T) {
		h := newTestScrapeRouteHandler(func(_ context.Context, _ crawl.FetchCall) (crawl.FetchReply, string, error) {
			return crawl.FetchReply{
				Results: []crawl.Result{{
					ID:          "scrape-1",
					URL:         "https://example.com/empty-page",
					FinalURL:    "https://example.com/empty-page",
					Status:      http.StatusOK,
					Outcome:     classify.OutcomeOK,
					ContentType: "text/html; charset=utf-8",
					Body:        "<!doctype html><html><head><title></title></head><body>   </body></html>",
				}},
			}, "node-1", nil
		})
		body, _, status := h.ExecuteScrape(context.Background(), ScrapeRequest{URL: "https://example.com/empty-page", NoCache: true}, http.Header{}, "owner-1")
		if body["ok"] != false {
			t.Fatalf("expected ok=false for empty markdown scrape, got status=%d body=%+v", status, body)
		}
		if body["error"] != "empty_content" {
			t.Fatalf("expected error=empty_content, got %+v", body)
		}
	})

	t.Run("2nd scrape without noCache never returns poisoned ok=true cache for 302 or empty 200", func(t *testing.T) {
		cache := map[string]ScrapeCacheEntry{}
		h := NewRouteHandler(RouteDeps{
			LookupScrapeCache: func(_ context.Context, rawURL, _ string, _ int64, _ string) (ScrapeCacheLookup, error) {
				if v, ok := cache[rawURL]; ok {
					return ScrapeCacheLookup{Hit: true, ETag: v.ETag, Payload: v.Payload}, nil
				}
				return ScrapeCacheLookup{}, nil
			},
			StoreScrapeCache: func(_ context.Context, entry ScrapeCacheEntry) error {
				cache[entry.URL] = entry
				return nil
			},
			DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
				u := call.Requests[0].URL
				if strings.Contains(u, "/302") {
					return crawl.FetchReply{Results: []crawl.Result{{ID: "s1", URL: u, FinalURL: u, Status: http.StatusFound, Outcome: classify.OutcomeOK}}}, "node-1", http.StatusOK, nil
				}
				return crawl.FetchReply{Results: []crawl.Result{{ID: "s1", URL: u, FinalURL: u, Status: http.StatusOK, Outcome: classify.OutcomeOK, ContentType: "text/html", Body: "<html><body></body></html>"}}}, "node-1", http.StatusOK, nil
			},
		})
		for _, target := range []string{"https://example.com/302", "https://example.com/empty"} {
			b1, _, st1 := h.ExecuteScrape(context.Background(), ScrapeRequest{URL: target}, http.Header{}, "owner-1")
			b2, _, st2 := h.ExecuteScrape(context.Background(), ScrapeRequest{URL: target}, http.Header{}, "owner-1")
			if b1["ok"] != false || st1 == http.StatusOK || b2["ok"] != false || st2 == http.StatusOK {
				t.Fatalf("cache poisoned for %s: 1st=(%d, %v) 2nd=(%d, %v) cacheKeys=%d", target, st1, b1["ok"], st2, b2["ok"], len(cache))
			}
		}
		if len(cache) != 0 {
			t.Fatalf("expected 0 cached entries after refused scrapes, got %d", len(cache))
		}
	})

	t.Run("empty 200 HTML with formats markdown+links returns empty_content", func(t *testing.T) {
		h := newTestScrapeRouteHandler(func(_ context.Context, _ crawl.FetchCall) (crawl.FetchReply, string, error) {
			return crawl.FetchReply{
				Results: []crawl.Result{{
					ID:          "scrape-1",
					URL:         "https://example.com/empty-links",
					FinalURL:    "https://example.com/empty-links",
					Status:      http.StatusOK,
					Outcome:     classify.OutcomeOK,
					ContentType: "text/html; charset=utf-8",
					Body:        "<!doctype html><html><body>   </body></html>",
				}},
			}, "node-1", nil
		})
		body, _, status := h.ExecuteScrape(context.Background(), ScrapeRequest{URL: "https://example.com/empty-links", Formats: []any{"markdown", "links"}, NoCache: true}, http.Header{}, "owner-1")
		if body["ok"] != false || status != http.StatusUnprocessableEntity || body["error"] != "empty_content" {
			t.Fatalf("expected 422 empty_content on empty HTML with markdown+links, got status=%d body=%+v", status, body)
		}
	})

	t.Run("raw markdown served as text/plain containing body/main tags stays markdown", func(t *testing.T) {
		rawMD := "# Guide\nIntro line\n```html\n<body><main><script src=\"app.js\"></script></main></body>\n```\n"
		h := newTestScrapeRouteHandler(func(_ context.Context, _ crawl.FetchCall) (crawl.FetchReply, string, error) {
			return crawl.FetchReply{
				Results: []crawl.Result{{
					ID:          "scrape-1",
					URL:         "https://raw.githubusercontent.com/org/repo/main/README.md",
					FinalURL:    "https://raw.githubusercontent.com/org/repo/main/README.md",
					Status:      http.StatusOK,
					Outcome:     classify.OutcomeOK,
					ContentType: "text/plain; charset=utf-8",
					Body:        rawMD,
					Markdown:    rawMD,
					Text:        rawMD,
				}},
			}, "node-1", nil
		})
		body, _, status := h.ExecuteScrape(context.Background(), ScrapeRequest{URL: "https://raw.githubusercontent.com/org/repo/main/README.md", Formats: []any{"markdown", "text"}, NoCache: true}, http.Header{}, "owner-1")
		if status != http.StatusOK || body["ok"] != true {
			t.Fatalf("expected 200 ok=true, got status=%d body=%+v", status, body)
		}
		md, _ := body["markdown"].(string)
		txt, _ := body["text"].(string)
		if !strings.Contains(md, "<script src=\"app.js\"></script>") || !strings.Contains(md, "Intro line\n\n```html") || strings.Contains(md, "\\```") {
			t.Fatalf("raw markdown corrupted:\n%s", md)
		}
		if strings.TrimSpace(txt) == "" || !strings.Contains(txt, "Intro line") || strings.Contains(txt, "\\```") {
			t.Fatalf("raw markdown text corrupted:\n%s", txt)
		}
	})
}

func newTestScrapeRouteHandler(dispatch func(context.Context, crawl.FetchCall) (crawl.FetchReply, string, error)) *RouteHandler {
	return NewRouteHandler(RouteDeps{
		DispatchFetch: func(ctx context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			rep, via, err := dispatch(ctx, call)
			return rep, via, http.StatusOK, err
		},
	})
}
