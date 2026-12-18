package hub

import (
	"context"
	"net/http"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

// Yelp's terms allow its data to be kept for a day, whatever age the caller accepts.
func TestCacheAgeFollowsTheSitesTerms(t *testing.T) {
	var asked int64
	h := NewRouteHandler(RouteDeps{
		LookupScrapeCache: func(_ context.Context, _, _ string, maxAgeMs int64, _ string) (ScrapeCacheLookup, error) {
			asked = maxAgeMs
			return ScrapeCacheLookup{}, nil
		},
	})
	const day, week = int64(86_400_000), int64(7 * 86_400_000)
	for site, want := range map[string]int64{
		"https://api.yelp.com/v3/businesses/search?location=Austin": day,
		"https://docs.example.com/guide":                            week,
	} {
		maxAge := week
		h.ExecuteScrape(context.Background(), ScrapeRequest{URL: site, MaxAgeMs: &maxAge}, http.Header{}, "owner")
		if asked != want {
			t.Errorf("%s: looked for an answer up to %d ms old, want %d", site, asked, want)
		}
	}
}

// The Cloudflare hub asks for a kept answer first, so that one costs no request to an API with a key.
func TestOnlyCachedNeverAsksTheSite(t *testing.T) {
	kept := map[string]any(nil)
	h := NewRouteHandler(RouteDeps{
		LookupScrapeCache: func(context.Context, string, string, int64, string) (ScrapeCacheLookup, error) {
			return ScrapeCacheLookup{Hit: kept != nil, Payload: kept}, nil
		},
		DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			t.Errorf("asked for %s", call.Requests[0].URL)
			return crawl.FetchReply{}, "", http.StatusOK, nil
		},
	})
	maxAge := int64(60_000)
	ctx := WithRelayCaller(t.Context(), RelayCaller{UserID: "owner", OnlyCached: true})
	scrape := func() (map[string]any, int) {
		out, _, status := h.ExecuteScrape(ctx, ScrapeRequest{URL: "https://docs.example.com/guide", MaxAgeMs: &maxAge}, http.Header{}, "owner")
		return out, status
	}
	if out, status := scrape(); status != http.StatusNotFound || out["error"] != "not_cached" {
		t.Errorf("nothing kept: %d %v", status, out)
	}
	kept = map[string]any{"ok": true, "url": "https://docs.example.com/guide", "markdown": "# Guide"}
	if out, status := scrape(); status != http.StatusOK || out["cached"] != true || out["markdown"] != "# Guide" {
		t.Errorf("a kept answer: %d %v", status, out)
	}
}
