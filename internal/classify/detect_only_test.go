package classify

import (
	"strings"
	"testing"
)

func TestClassifyDetectOnlyAllTargets(t *testing.T) {
	// Round 2 (M0): pre-fetch detect-only blocking is retired across the scraper/extractor;
	// ClassifyDetectOnly must return Matched=false for all URLs and adapter IDs.
	urls := []string{
		"https://www.amazon.com/dp/B09V3KXJPB",
		"https://amzn.to/3abc123",
		"https://www.linkedin.com/jobs/view/123456789",
		"https://www.indeed.com/viewjob?jk=abcd1234",
		"https://www.glassdoor.com/Job/software-engineer-jobs-SRCH_KO0,17.htm",
		"https://www.zillow.com/homedetails/123-main-st/12345_zpid/",
		"https://www.facebook.com/meta",
		"https://www.instagram.com/openai/",
		"https://x.com/golang",
		"https://twitter.com/golang",
		"https://www.tiktok.com/@golang",
		"https://www.yelp.com/biz/tartine-bakery-san-francisco",
		"https://pcl.uscourts.gov/pcl/index.jsf",
		"https://research.txcourts.gov/CourtRecordsSearch/",
		"https://portal-tx.tylerhost.net/Portal/",
		"https://brokercheck.finra.org/individual/summary/123456",
		"https://redsky.target.com/redsky_aggregations/v1/web/pdp_client_v1?key=abc",
		"https://www.target.com/redsky_aggregations/v1/web/pdp_client_v1",
		"https://www.target.com/p/widget/-/A-12345678",
		"https://www.costco.com/widget.product.123.html",
		"https://www.samsclub.com/p/widget/prod123",
		"https://www.opentable.com/r/french-laundry-yountville",
		"https://resy.com/cities/sf/tartine",
		"https://www.toasttab.com/local/order/my-cafe",
		"https://site.api.espn.com/apis/site/v2/sports/football/nfl/scoreboard",
		"https://sports.core.api.espn.com/v2/sports/basketball/leagues/nba",
		"https://data.ncaa.com/cas/ncaa/stats",
		"https://www.espn.com/nfl/story/_/id/12345",
		"https://www.ncaa.com/news/basketball-men/article",
		"https://www.walmart.com/",
		"https://www.walmart.com/search?q=coffee",
		"https://walmart.com/browse/electronics/3944",
		"https://www.walmart.com/ip/not-an-item-id",
		"https://api.yelp.com/v3/businesses/search",
		"https://www.dice.com/jobs/detail/software-engineer",
		"https://www.courtlistener.com/docket/12345/",
		"https://example.com/products/widget",
		"https://www.walmart.com/ip/132000132",
		"https://developer.api.walmart.com/api-proxy/service/affil/product/v2/items/132000132",
	}

	for _, u := range urls {
		if res := ClassifyDetectOnly(u, ""); res.Matched {
			t.Fatalf("expected %q NOT to match detect-only after M0 retirement, got %+v", u, res)
		}
	}

	for _, id := range []string{"amazon", "linkedin", "pacer-case-locator", "target", "costco-sams-club", "dining-reservations", "ncaa-espn", "finra-brokercheck", "state-court-portals"} {
		if res := ClassifyDetectOnly("", id); res.Matched {
			t.Fatalf("expected adapterId %q NOT to match detect-only after M0 retirement, got %+v", id, res)
		}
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
