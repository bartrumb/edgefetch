package crawl

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

func TestExplicitRobotsRequestServedFromRobotsCheckCache(t *testing.T) {
	var robotsHits, sitemapHits atomic.Int32
	c, sleeps := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			robotsHits.Add(1)
			w.Header().Set("content-type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\nSitemap: http://docs.test/sitemap.xml\n"))
		case "/sitemap.xml":
			sitemapHits.Add(1)
			w.Header().Set("content-type", "application/xml")
			_, _ = w.Write([]byte(`<urlset><url><loc>http://docs.test/a</loc></url></urlset>`))
		default:
			w.Header().Set("content-type", "text/html")
			_, _ = w.Write([]byte("<html><body>home</body></html>"))
		}
	}))

	res := c.Run(context.Background(), []Request{
		{ID: "home", URL: "http://docs.test/", Kind: classify.KindPage},
		{ID: "robots", URL: "http://docs.test/robots.txt", Kind: classify.KindText, Accept: "text/plain"},
		{ID: "sitemap", URL: "http://docs.test/sitemap.xml", Kind: classify.KindText, Accept: "application/xml"},
	}, Options{PauseMs: 1000, IncludeBody: true, RespectRobots: Bool(true)})

	if got := robotsHits.Load(); got != 1 {
		t.Fatalf("origin /robots.txt fetched %d times, want 1 (robots check only)", got)
	}
	rob := res[1]
	if rob.Outcome != classify.OutcomeOK || rob.Status != http.StatusOK || rob.ContentSource != "robots-cache" ||
		rob.Body == "" || rob.BodyEncoding != "utf-8" {
		t.Fatalf("robots result = %+v", rob)
	}
	if res[2].Outcome != classify.OutcomeOK || sitemapHits.Load() != 1 {
		t.Fatalf("sitemap result = %+v hits=%d", res[2], sitemapHits.Load())
	}
	// Only the sitemap fetch waits: the cached robots answer spends no pacing slot (home is the first request).
	if len(sleeps.all) != 1 {
		t.Fatalf("expected exactly one pacing sleep (before sitemap), got %v", sleeps.all)
	}

	// Conditional / custom-header requests always go to the origin.
	cond := c.Run(context.Background(), []Request{
		{ID: "cond", URL: "http://docs.test/robots.txt", Kind: classify.KindText, Accept: "text/plain", IfNoneMatch: `"x"`},
	}, Options{PauseMs: 1000, IncludeBody: true, RespectRobots: Bool(true)})
	if got := robotsHits.Load(); got != 2 || cond[0].ContentSource == "robots-cache" {
		t.Fatalf("conditional robots request must reach origin, hits=%d res=%+v", got, cond[0])
	}
}

func TestExplicitRobotsRequestCached404(t *testing.T) {
	var robotsHits atomic.Int32
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			robotsHits.Add(1)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("content-type", "text/html")
		_, _ = w.Write([]byte("<html>ok</html>"))
	}))
	res := c.Run(context.Background(), []Request{
		{ID: "home", URL: "http://nobots.test/", Kind: classify.KindPage},
		{ID: "robots", URL: "http://nobots.test/robots.txt", Kind: classify.KindText, Accept: "text/plain"},
	}, Options{PauseMs: 1000, IncludeBody: true, RespectRobots: Bool(true)})
	if robotsHits.Load() != 1 || res[1].Status != http.StatusNotFound || res[1].ContentSource != "robots-cache" || res[1].Outcome == classify.OutcomeOK {
		t.Fatalf("hits=%d robots=%+v", robotsHits.Load(), res[1])
	}
}
