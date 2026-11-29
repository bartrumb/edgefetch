package extract

import (
	"os"
	"strings"
	"testing"
)

const (
	hfKitRedirectURL = "https://www.harborfreight.com/20v-brushless-cordless-12-in-drilldriver-kit-with-20-ah-battery-and-charger-59420.html"
	hfToolOnlyURL    = "https://www.harborfreight.com/20v-brushless-cordless-12-in-drilldriver-tool-only-59420.html"
)

func readHFFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// Regression (production, v2.8.30): the current Harbor Freight product page carries Product JSON-LD plus a
// `#productSpecificationsWrap` <dl>, and also a "tale of the tape" HERCULES-vs-MILWAUKEE comparison <table>.
// The adapter's generic `table` fallback picked the competitor comparison as "Technical Specifications"
// (value/label columns swapped, competitor data mixed in) instead of the product's own spec list.
func TestHardwareFarmSpecsHarborFreightCurrentProductPage(t *testing.T) {
	raw := readHFFixture(t, "harborfreight_59420_tool_only.html")
	res, ok := ApplyDeclarativeHTMLExtractor(raw, hfToolOnlyURL, "", nil)
	if !ok || res == nil {
		t.Fatalf("expected hardware-farm-specs to match the live product page")
	}
	if res.ExtractorID != "hardware-farm-specs" {
		t.Fatalf("extractorId = %q, want hardware-farm-specs", res.ExtractorID)
	}
	if res.Title != "20V Brushless Cordless, 1/2 in. Drill/Driver - Tool Only" {
		t.Fatalf("title = %q", res.Title)
	}
	for _, want := range []string{
		"**SKU**: `59420`",
		"**Brand**: HERCULES",
		"**Price**: 69.99 USD",
		"## Technical Specifications",
		"| Chuck Size | 1/2 in. |",
		"| Maximum Torque | 1200 in-lbs |",
		"| Model | HCB91B |",
		"| Shipping Weight | 5.06 lb. |",
	} {
		if !strings.Contains(res.Markdown, want) {
			t.Fatalf("markdown missing %q:\n%s", want, res.Markdown)
		}
	}
	for _, bad := range []string{"MILWAUKEE", "2803-20", "| 2000 RPM | Max Speed |", "Store Locator", "Prop 65"} {
		if strings.Contains(res.Markdown, bad) {
			t.Fatalf("markdown leaked %q (competitor comparison / nav chrome):\n%s", bad, res.Markdown)
		}
	}
	if len(res.Records) == 0 || res.Records[0]["sku"] != "59420" || res.Records[0]["price"] != "69.99" {
		t.Fatalf("unexpected product record: %+v", res.Records)
	}
}

// Without the spec <dl>, the Product JSON-LD `additionalProperty` list is the product's own spec source and still
// outranks the competitor comparison table.
func TestHardwareFarmSpecsHarborFreightAdditionalPropertyFallback(t *testing.T) {
	raw := readHFFixture(t, "harborfreight_59420_tool_only.html")
	start := strings.Index(raw, `<div id="productSpecificationsWrap"`)
	end := strings.Index(raw, `</section></div>`)
	if start < 0 || end < start {
		t.Fatalf("fixture missing productSpecificationsWrap")
	}
	raw = raw[:start] + raw[end+len(`</section></div>`):]
	res, ok := ApplyDeclarativeHTMLExtractor(raw, hfToolOnlyURL, "", nil)
	if !ok || res == nil || res.ExtractorID != "hardware-farm-specs" {
		t.Fatalf("expected hardware-farm-specs match, got %+v", res)
	}
	for _, want := range []string{"| Chuck Size | 1/2 in. |", "| Maximum Torque | 1200 in-lbs |", "| Battery Included | No |"} {
		if !strings.Contains(res.Markdown, want) {
			t.Fatalf("markdown missing %q:\n%s", want, res.Markdown)
		}
	}
	if strings.Contains(res.Markdown, "MILWAUKEE") || strings.Contains(res.Markdown, "Max Speed") {
		t.Fatalf("competitor comparison leaked:\n%s", res.Markdown)
	}
}

// Regression (production, v2.8.30): the manifest example URL now answers HTTP 200 with a site shell whose real
// redirect (301 to the "tool only" URL) is only in `__APOLLO_STATE__`. Neither the host adapter nor the universal
// schema.org pass may present that shell's header navigation ItemList (Store Locator, New Deals, Generator Finder,
// Coupons) as the page.
func TestHardwareFarmSpecsHarborFreightRedirectShellIsNotAProduct(t *testing.T) {
	raw := readHFFixture(t, "harborfreight_59420_kit_redirect_shell.html")
	if res, ok := ApplyDeclarativeHTMLExtractor(raw, hfKitRedirectURL, "", nil); ok && res != nil && res.ExtractorID == "hardware-farm-specs" {
		t.Fatalf("hardware-farm-specs must not match the redirect shell: %+v", res)
	}
	if so := ExtractUniversalSchemaOrg(raw, hfKitRedirectURL, nil); so != nil {
		if so.SchemaType == "ItemList" || strings.Contains(so.Markdown, "Store Locator") || strings.Contains(so.Markdown, "Generator Finder") {
			t.Fatalf("universal schema.org presented the site-navigation ItemList as content: type=%q\n%s", so.SchemaType, so.Markdown)
		}
	}
}

// A site-chrome ItemList made only of SiteNavigationElement entries is never page content, while a real ItemList
// (products, articles) on the same page is still extracted.
func TestUniversalSchemaOrgSkipsSiteNavigationItemList(t *testing.T) {
	nav := `<script type="application/ld+json">{"@context":"http://schema.org","@type":"ItemList","itemListElement":[` +
		`{"@type":"SiteNavigationElement","position":1,"name":"Store Locator","URL":"https://shop.example.com/storelocator"},` +
		`{"@type":"SiteNavigationElement","position":2,"name":"Coupons","URL":"https://shop.example.com/coupons"}]}</script>`
	navOnly := `<html><head>` + nav + `</head><body></body></html>`
	if so := ExtractUniversalSchemaOrg(navOnly, "https://shop.example.com/", nil); so != nil && so.SchemaType == "ItemList" {
		t.Fatalf("navigation-only ItemList must be skipped, got %+v", so)
	}
	list := `<script type="application/ld+json">{"@context":"http://schema.org","@type":"ItemList","itemListElement":[` +
		`{"@type":"ListItem","position":1,"name":"Cordless Drill","url":"https://shop.example.com/p/drill"},` +
		`{"@type":"ListItem","position":2,"name":"Impact Driver","url":"https://shop.example.com/p/impact"}]}</script>`
	withList := `<html><head>` + nav + list + `</head><body></body></html>`
	so := ExtractUniversalSchemaOrg(withList, "https://shop.example.com/c/drills", nil)
	if so == nil || so.SchemaType != "ItemList" || !strings.Contains(so.Markdown, "Cordless Drill") || strings.Contains(so.Markdown, "Store Locator") {
		t.Fatalf("real ItemList must still win over the navigation list, got %+v", so)
	}
}
