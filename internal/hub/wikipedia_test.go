package hub

import (
	"strings"
	"testing"
	"time"
)

// Wikipedia shows an article under a redirect's name without redirecting. The answer names the article itself.
func TestWikipediaRedirectGetsTheNameOfItsArticle(t *testing.T) {
	const asked = "https://en.wikipedia.org/wiki/HTTP2"
	page := func(canonical string) string {
		return `<html><head><title>HTTP/2 - Wikipedia</title><link rel="canonical" href="` + canonical + `"></head><body><main><h1>HTTP/2</h1><p>` +
			strings.Repeat("HTTP/2 is a major revision of the HTTP network protocol. ", 20) + `</p></main></body></html>`
	}
	for canonical, want := range map[string]string{
		"https://en.wikipedia.org/wiki/HTTP/2": "https://en.wikipedia.org/wiki/HTTP/2",
		"https://evil.example.com/wiki/HTTP/2": asked,
		"https://de.wikipedia.org/wiki/HTTP/2": asked,
	} {
		h, _ := pageSite(t, mapTestSite{asked: {Body: page(canonical), ContentType: "text/html"}}, nil)
		out, status := scrapeSite(t, h, asked, ScrapeRequest{})
		if status != 200 || out["finalUrl"] != want {
			t.Errorf("canonical %s: status %d, finalUrl %v", canonical, status, out["finalUrl"])
		}
	}
}

func TestWikipediaSitemapIsKeptForADay(t *testing.T) {
	now := time.Now()
	setCachedWikipediaSitemapURLs("Test-Cache.wikipedia.org", []string{"https://test-cache.wikipedia.org/wiki/A"}, now)
	if got := getCachedWikipediaSitemapURLs("test-cache.wikipedia.org", now.Add(23*time.Hour)); len(got) != 1 {
		t.Errorf("after 23 hours: %v", got)
	}
	if got := getCachedWikipediaSitemapURLs("test-cache.wikipedia.org", now.Add(25*time.Hour)); got != nil {
		t.Errorf("after 25 hours: %v", got)
	}
}
