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
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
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

func TestRobotsMidStreamTruncationAppliesCompleteLines(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Errorf("ResponseWriter does not implement http.Hijacker")
			return
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		// Trailing incomplete line ("Disallow: /trunc") must be dropped; complete lines already received apply for 60s.
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: 160\r\n\r\nUser-agent: *\nDisallow: /secret/\nDisallow: /trunc")
		_ = buf.Flush()
		_ = conn.Close()
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	allowLocal := func(*url.URL) error { return nil }
	c := NewCrawler(srv.Client().Transport, allowLocal, DefaultUserAgent, slog.New(slog.NewJSONHandler(io.Discard, nil)))

	ent, _ := c.fetchRobots(context.Background(), u)
	if ent == nil || ent.Distressed {
		t.Fatalf("expected non-distressed entry using complete lines on truncated TCP stream, got %+v", ent)
	}
	if ent.Allowed("/secret/page") {
		t.Fatalf("expected /secret/page disallowed from complete line received before cutoff")
	}
	if !ent.Allowed("/trunc") {
		t.Fatalf("expected incomplete trailing line /trunc to be dropped")
	}
	if !ent.Allowed("/public") {
		t.Fatalf("expected /public allowed when no disallow rule matched")
	}
	if ttl := time.Until(ent.ExpiresAt); ttl <= 0 || ttl > politeness.RobotsDistressTTL+5*time.Second {
		t.Fatalf("expected short re-check TTL (~60s), got %v", ttl)
	}
}
