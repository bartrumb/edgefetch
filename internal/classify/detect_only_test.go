package classify

import (
	"strings"
	"testing"
)

func TestClassifyDetectOnlyAllTargets(t *testing.T) {
	refusedCases := []struct {
		url         string
		wantID      string
		wantHandoff string
	}{
		{"https://www.amazon.com/dp/B09V3KXJPB", "amazon", ""},
		{"https://amzn.to/3abc123", "amazon", ""},
		{"https://www.linkedin.com/jobs/view/123456789", "linkedin", ""},
		{"https://www.indeed.com/viewjob?jk=abcd1234", "indeed", ""},
		{"https://www.glassdoor.com/Job/software-engineer-jobs-SRCH_KO0,17.htm", "glassdoor", ""},
		{"https://www.zillow.com/homedetails/123-main-st/12345_zpid/", "zillow", ""},
		{"https://www.facebook.com/meta", "facebook", ""},
		{"https://www.instagram.com/openai/", "instagram", ""},
		{"https://x.com/golang", "x-twitter", ""},
		{"https://twitter.com/golang", "x-twitter", ""},
		{"https://www.tiktok.com/@golang", "tiktok", ""},
		{"https://www.yelp.com/biz/tartine-bakery-san-francisco", "yelp-html", ""},
		{"https://pcl.uscourts.gov/pcl/index.jsf", "pacer-case-locator", "courtlistener"},
		{"https://research.txcourts.gov/CourtRecordsSearch/", "state-court-portals", ""},
		{"https://portal-tx.tylerhost.net/Portal/", "state-court-portals", ""},
		{"https://brokercheck.finra.org/individual/summary/123456", "finra-brokercheck", ""},
		{"https://redsky.target.com/redsky_aggregations/v1/web/pdp_client_v1?key=abc", "target", ""},
		{"https://www.target.com/redsky_aggregations/v1/web/pdp_client_v1", "target", ""},
		{"https://www.costco.com/widget.product.123.html", "costco-sams-club", ""},
		{"https://www.samsclub.com/p/widget/prod123", "costco-sams-club", ""},
		{"https://www.opentable.com/r/french-laundry-yountville", "dining-reservations", ""},
		{"https://resy.com/cities/sf/tartine", "dining-reservations", ""},
		{"https://www.toasttab.com/local/order/my-cafe", "dining-reservations", ""},
		{"https://site.api.espn.com/apis/site/v2/sports/football/nfl/scoreboard", "ncaa-espn", ""},
		{"https://sports.core.api.espn.com/v2/sports/basketball/leagues/nba", "ncaa-espn", ""},
		{"https://data.ncaa.com/cas/ncaa/stats", "ncaa-espn", ""},
		{"https://www.walmart.com/", "walmart", ""},
		{"https://www.walmart.com/search?q=coffee", "walmart", ""},
		{"https://walmart.com/browse/electronics/3944", "walmart", ""},
		{"https://www.walmart.com/ip/not-an-item-id", "walmart", ""},
	}

	for _, tc := range refusedCases {
		res := ClassifyDetectOnly(tc.url, "")
		if !res.Matched {
			t.Fatalf("expected %q to match detect-only", tc.url)
		}
		if res.ID != tc.wantID {
			t.Fatalf("%q: expected id %q, got %q", tc.url, tc.wantID, res.ID)
		}
		if res.Status != "detect_only" {
			t.Fatalf("%q: expected status detect_only, got %q", tc.url, res.Status)
		}
		if !strings.Contains(strings.ToLower(res.Guidance), "use the official api or user-authorized mcp") {
			t.Fatalf("%q: guidance missing required phrase: %q", tc.url, res.Guidance)
		}
		if res.OfficialAPI == "" || res.RecommendedMCP == "" {
			t.Fatalf("%q: expected officialApi and recommendedMcp, got %+v", tc.url, res)
		}
		if res.HandoffAdapter != tc.wantHandoff {
			t.Fatalf("%q: expected handoffAdapter %q, got %q", tc.url, tc.wantHandoff, res.HandoffAdapter)
		}
		if res.AllowJSONLDFallback {
			t.Fatalf("%q: expected allowJsonLdFallback=false on hard refusal", tc.url)
		}
	}

	jsonLdFallbackCases := []struct {
		url    string
		wantID string
	}{
		{"https://www.target.com/p/widget/-/A-12345678", "target"},
		{"https://www.espn.com/nfl/story/_/id/12345", "ncaa-espn"},
		{"https://www.ncaa.com/news/basketball-men/article", "ncaa-espn"},
	}
	for _, tc := range jsonLdFallbackCases {
		res := ClassifyDetectOnly(tc.url, "")
		if !res.Matched || res.ID != tc.wantID || !res.AllowJSONLDFallback {
			t.Fatalf("%q: expected matched=%q with allowJsonLdFallback=true, got %+v", tc.url, tc.wantID, res)
		}
	}

	// Explicitly allowed / non-detect-only URLs:
	allowedURLs := []string{
		"https://api.yelp.com/v3/businesses/search",
		"https://www.dice.com/jobs/detail/software-engineer",
		"https://www.courtlistener.com/docket/12345/",
		"https://example.com/products/widget",
		"https://www.walmart.com/ip/132000132",
		"https://www.walmart.com/ip/stainless-steel-french-press/132000132",
		"https://developer.api.walmart.com/api-proxy/service/affil/product/v2/items/132000132",
	}
	for _, u := range allowedURLs {
		if res := ClassifyDetectOnly(u, ""); res.Matched {
			t.Fatalf("expected %q NOT to match detect-only, got %+v", u, res)
		}
	}

	// Adapter-ID lookup without URL:
	if res := ClassifyDetectOnly("", "pacer-case-locator"); !res.Matched || res.HandoffAdapter != "courtlistener" {
		t.Fatalf("expected adapterId pacer-case-locator match, got %+v", res)
	}
}

func TestClassifyContentStateRedirectToError(t *testing.T) {
	// Even when the error page includes >=120 words of site chrome/navigation,
	// redirecting to /error, /404, /not-found, or ?error=true must classify as soft_404.
	longChrome := strings.Repeat("Navigation Footer Privacy Terms Support Help Contact Catalog Categories ", 20)
	cases := []struct {
		url      string
		finalUrl string
	}{
		{"https://shop.example.com/products/widget", "https://shop.example.com/error"},
		{"https://seattle.legistar.com/Legislation.aspx", "https://seattle.legistar.com/Error.aspx"},
		{"https://shop.example.com/products/widget", "https://shop.example.com/404.html"},
		{"https://shop.example.com/products/widget", "https://shop.example.com/not-found/"},
		{"https://shop.example.com/products/widget", "https://shop.example.com/search?error=true"},
	}
	for _, tc := range cases {
		res := ClassifyContentStateFull(ContentStateInput{
			Status:   200,
			URL:      tc.url,
			FinalURL: tc.finalUrl,
			Markdown: longChrome,
			RawHTML:  "<html><body><p>" + longChrome + "</p></body></html>",
		})
		if res.State != "soft_404" {
			t.Fatalf("%q -> %q: expected soft_404, got %+v", tc.url, tc.finalUrl, res)
		}
	}
	// Non-redirect targeting /products/error-correction remains active if content is rich.
	okRes := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://docs.example.com/error-handling",
		FinalURL: "https://docs.example.com/error-handling",
		Markdown: longChrome,
		RawHTML:  "<html><body><main><p>" + longChrome + "</p></main></body></html>",
	})
	if okRes.State != "active" {
		t.Fatalf("expected active on non-error target, got %+v", okRes)
	}
}
