package crawl

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

func TestRobotsTxtSelfFetchAlwaysAllowed(t *testing.T) {
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n"))
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html><body>Secret</body></html>"))
		}
	}))

	results := c.Run(context.Background(), []Request{
		{ID: "r1", URL: "http://store.test/robots.txt", Kind: classify.KindScrape},
		{ID: "r2", URL: "http://store.test/private", Kind: classify.KindScrape},
	}, Options{IncludeBody: true, RespectRobots: Bool(true)})
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}

	robotsRes := results[0]
	if robotsRes.Outcome != classify.OutcomeOK || robotsRes.Status != http.StatusOK {
		t.Fatalf("expected /robots.txt to be allowed even under Disallow: /, got outcome=%s status=%d problem=%q", robotsRes.Outcome, robotsRes.Status, robotsRes.Problem)
	}
	if !strings.Contains(robotsRes.Body, "Disallow: /") {
		t.Fatalf("expected /robots.txt body, got body=%q", robotsRes.Body)
	}

	blockedRes := results[1]
	if blockedRes.Outcome != classify.OutcomeError || !strings.Contains(strings.ToLower(blockedRes.Problem), "robots") {
		t.Fatalf("expected /private to remain disallowed by robots.txt, got outcome=%s problem=%q", blockedRes.Outcome, blockedRes.Problem)
	}
}
