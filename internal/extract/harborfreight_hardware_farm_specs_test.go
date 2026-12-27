package extract

import (
	"os"
	"strings"
	"testing"
)

const (
	hfKitRedirectURL = "https://www.harborfreight.com/20v-brushless-cordless-12-in-drilldriver-kit-with-20-ah-battery-and-charger-59420.html"
)

func readHFFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// Regression: the manifest example URL now answers HTTP 200 with a site shell whose real redirect (301 to the "tool
// only" URL) is only in `__APOLLO_STATE__`. Neither the host adapter nor the universal schema.org pass may present
// that shell's header navigation ItemList (Store Locator, New Deals, Generator Finder, Coupons) as the page.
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
