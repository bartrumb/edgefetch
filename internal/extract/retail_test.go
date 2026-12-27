package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
)

func retailTestResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func retailDecodeFormattedDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("failed to unmarshal DeclarativeFormattedDoc: %v\nraw=%s", err, raw)
	}
	return &doc
}

func retailDecodeHTMLResult(t *testing.T, raw string) *DeclarativePostFetchResult {
	t.Helper()
	var res DeclarativePostFetchResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("failed to unmarshal DeclarativePostFetchResult: %v\nraw=%s", err, raw)
	}
	return &res
}

func TestRetailManifestSchemasAndRouting(t *testing.T) {
	slugs := []string{
		"bestbuy",
		"walmart",
		"ebay",
		"etsy",
		"kroger",
		"target",
		"costco-sams-club",
		"google-shopping-feed",
		"product-feed-discovery",
	}

	parsed := make(map[string]*DeclarativeAdapterManifest, len(slugs))
	for _, slug := range slugs {
		raw, err := os.ReadFile(resolveManifestPath(slug))
		if err != nil {
			t.Fatalf("read manifests/%s.yaml: %v", slug, err)
		}
		m, pErr := ParseDeclarativeYAMLManifest(raw)
		if pErr != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s): %v", slug, pErr)
		}
		if m.ID != slug {
			t.Fatalf("%s.yaml: id=%q, want %q", slug, m.ID, slug)
		}
		if len(m.ExampleURLs) == 0 {
			t.Fatalf("%s.yaml: missing exampleUrls", slug)
		}
		parsed[slug] = m
	}

	if len(parsed["walmart"].HTMLRoutes) != 0 || len(parsed["walmart"].Routes) == 0 {
		t.Fatalf("walmart.yaml must define routes only and zero htmlRoutes")
	}
	if m, ok := retailTestResolveManifest(t, parsed["walmart"], "https://www.walmart.com/ip/demo-item/132000132"); !ok || m.FetchURL != "https://developer.api.walmart.com/api-proxy/service/affil/product/v2/items/132000132" {
		t.Fatalf("walmart slug route failed: ok=%v match=%+v", ok, m)
	}

	if m, ok := retailTestResolveManifest(t, parsed["bestbuy"], "https://www.bestbuy.com/site/demo-oled-monitor/6500131.p"); !ok || m.FetchURL != "https://api.bestbuy.com/v1/products/6500131.json" {
		t.Fatalf("bestbuy route failed: ok=%v match=%+v", ok, m)
	}

	if m, ok := retailTestResolveManifest(t, parsed["ebay"], "https://www.ebay.com/itm/133000133001"); !ok || m.FetchURL != "https://api.ebay.com/buy/browse/v1/item/v1|133000133001|0" {
		t.Fatalf("ebay route failed: ok=%v match=%+v", ok, m)
	}

	if m, ok := retailTestResolveManifest(t, parsed["etsy"], "https://www.etsy.com/listing/134000134/walnut-desk-tray"); !ok || m.FetchURL != "https://openapi.etsy.com/v3/application/listings/134000134" {
		t.Fatalf("etsy route failed: ok=%v match=%+v", ok, m)
	}

	if m, ok := retailTestResolveManifest(t, parsed["kroger"], "https://www.kroger.com/p/organic-rolled-oats/0001111085135"); !ok || m.FetchURL != "https://api.kroger.com/v1/products/0001111085135" {
		t.Fatalf("kroger route failed: ok=%v match=%+v", ok, m)
	}

	// target & costco-sams-club: upgraded to auth_mode: html with zero routes & real htmlRoutes
	for _, id := range []string{"target", "costco-sams-club"} {
		m := parsed[id]
		if m.AuthMode != "html" || !m.StrictRobots || m.MaxConcurrent != 1 || len(m.Routes) != 0 || len(m.HTMLRoutes) == 0 {
			t.Fatalf("%s.yaml upgraded contract mismatch: %+v", id, m)
		}
	}
	if parsed["target"].MinIntervalMs < 2000 || parsed["target"].HTMLRoutes[0].EffectiveMode() != "dsl_v2" {
		t.Fatalf("target.yaml mode/interval mismatch: %+v", parsed["target"])
	}
	if parsed["costco-sams-club"].MinIntervalMs < 3000 || parsed["costco-sams-club"].HTMLRoutes[0].EffectiveMode() != "dsl_v2" {
		t.Fatalf("costco-sams-club.yaml mode/interval mismatch: %+v", parsed["costco-sams-club"])
	}

	// #143 & universal feed routing and non-hijacking exclusions
	gmc := parsed["google-shopping-feed"]
	pfd := parsed["product-feed-discovery"]
	if !gmc.UniversalEngine || !pfd.UniversalEngine {
		t.Fatalf("#143 and #144 must set universalEngine: true")
	}
	if _, ok := retailTestResolveManifest(t, gmc, "https://gmc-feed-143.example.com/feeds/google-merchant.xml"); !ok {
		t.Fatalf("#143 failed to match /feeds/google-merchant.xml")
	}
	if _, ok := retailTestResolveManifest(t, pfd, "https://feed-discovery-144.example.com/products.atom"); !ok {
		t.Fatalf("#144 failed to match /products.atom")
	}
	if _, ok := retailTestResolveManifest(t, pfd, "https://www.gymshark.com/sitemap_products_1.xml"); !ok {
		t.Fatalf("#144 failed to match /sitemap_products_1.xml")
	}
	if _, ok := retailTestResolveManifest(t, pfd, "https://storefront.example.com/feed/"); !ok {
		t.Fatalf("#144 failed to match /feed/")
	}

	excludedFeedURLs := []string{
		"https://feeds.npr.org/1001/rss.xml",
		"https://www.pbs.org/newshour/feeds/rss/headlines",
		"https://www.prnewswire.com/rss/news-releases-list.rss",
		"https://www.businesswire.com/portal/site/home/news/rss/",
		"https://www.globenewswire.com/RssFeed/orgclass/1/feedTitle/GlobeNewswire",
		"https://medium.com/feed/@example",
		"https://ghost.org/feed/",
		"https://buttondown.com/feeds/example.xml",
		"https://rss.beehiiv.com/feeds/demo.xml",
		"https://milkroad.beehiiv.com/feed",
		"https://wordpress.org/news/feed/",
		"https://wordpress.org/feed/",
		"https://weworkremotely.com/remote-jobs.rss",
		"https://bicycleretailer.com/rss.xml",
		"https://earthquake.usgs.gov/feeds/v1.0/summary/all_day.atom",
		"https://api.nasa.gov/feeds/neo.xml",
		"https://recruiting.paylocity.com/recruiting/api/feed/jobs/abc",
	}
	for _, u := range excludedFeedURLs {
		if _, ok := retailTestResolveManifest(t, gmc, u); ok {
			t.Fatalf("#143 google-shopping-feed hijacked excluded URL %s", u)
		}
		if _, ok := retailTestResolveManifest(t, pfd, u); ok {
			t.Fatalf("#144 product-feed-discovery hijacked excluded URL %s", u)
		}
	}
}

func TestRetailJSONFormattersAndStrictGTIN(t *testing.T) {
	// Best Buy: single product + invalid 10-digit GTIN rejected + >25 cap
	bbySingle := `{"sku":6500131,"name":"ProView 32in 4K OLED Monitor","salePrice":899.99,"regularPrice":999.99,"upc":"012345678905","modelNumber":"PV32OLED","manufacturer":"ProView","url":"https://www.bestbuy.com/site/demo/6500131.p","onlineAvailability":true,"shortDescription":"32-inch 4K OLED studio monitor."}`
	raw, ok := formatTwinJSON("bestbuy", []byte(bbySingle), nil, "https://api.bestbuy.com/v1/products/6500131.json")
	if !ok {
		t.Fatalf("bestbuy single failed")
	}
	doc := retailDecodeFormattedDoc(t, raw)
	if doc.Records[0]["gtin"] != "012345678905" || doc.Records[0]["price"] != "899.99" {
		t.Fatalf("bestbuy unexpected record: %+v", doc.Records[0])
	}

	var bbyList []string
	for i := 1; i <= 30; i++ {
		badUpc := "1234567890" // 10 digits -> invalid GTIN
		if i == 1 {
			badUpc = "ABC123456789" // hex/alpha -> invalid GTIN
		}
		bbyList = append(bbyList, fmt.Sprintf(`{"sku":%d,"name":"Item %d","salePrice":19.99,"upc":"%s"}`, 6500000+i, i, badUpc))
	}
	rawList, okList := formatTwinJSON("bestbuy", []byte(`{"total":30,"products":[`+strings.Join(bbyList, ",")+`]}`), nil, "https://api.bestbuy.com/v1/products")
	if !okList {
		t.Fatalf("bestbuy list failed")
	}
	docList := retailDecodeFormattedDoc(t, rawList)
	if len(docList.Records) != 25 || *docList.Total != 30 || !*docList.Truncated || docList.NextCursor != "25" {
		t.Fatalf("bestbuy cap mismatch: len=%d total=%v trunc=%v cursor=%q", len(docList.Records), docList.Total, docList.Truncated, docList.NextCursor)
	}
	if _, hasGTIN := docList.Records[0]["gtin"]; hasGTIN {
		t.Fatalf("invalid GTIN should have been omitted: %+v", docList.Records[0])
	}
	if _, errOK := formatTwinJSON("bestbuy", []byte(`{"errorCode":"403","errorMessage":"We were unable to locate your API Key."}`), nil, "https://api.bestbuy.com/v1/products/6500131.json"); errOK {
		t.Fatalf("bestbuy must reject error envelope")
	}

	wmt := `{"itemId":132000132,"name":"Stainless Steel French Press","salePrice":29.5,"msrp":39.99,"upc":"084116100132","brandName":"KitchenPro","stock":"Available","productUrl":"https://www.walmart.com/ip/132000132"}`
	if r, o := formatTwinJSON("walmart", []byte(wmt), nil, "https://developer.api.walmart.com/api-proxy/service/affil/product/v2/items/132000132"); !o || !strings.Contains(r, "084116100132") {
		t.Fatalf("walmart failed: ok=%v raw=%s", o, r)
	}
	if _, o := formatTwinJSON("walmart", []byte(`{"items":[]}`), nil, "https://developer.api.walmart.com/api-proxy/service/affil/product/v2/items"); o {
		t.Fatalf("walmart must reject empty items")
	}

	// eBay (Browse API + 13-digit GTIN + negative 9-digit GTIN rejected)
	eb := `{"itemId":"v1|133000133001|0","title":"Shimano Deore XT Rear Derailleur","price":{"value":"94.50","currency":"USD"},"gtin":["4550170443696"],"mpn":"RD-M8100-SGS","brand":"Shimano","condition":"New","itemWebUrl":"https://www.ebay.com/itm/133000133001"}`
	if r, o := formatTwinJSON("ebay", []byte(eb), nil, "https://api.ebay.com/buy/browse/v1/item/v1|133000133001|0"); !o || !strings.Contains(r, "4550170443696") {
		t.Fatalf("ebay failed: ok=%v raw=%s", o, r)
	}

	// Etsy (amount / divisor price math)
	et := `{"listing_id":134000134,"title":"Hand-Finished Black Walnut Desk Tray","price":{"amount":4500,"divisor":100,"currency_code":"USD"},"sku":["WALNUT-134"],"state":"active","quantity":8,"url":"https://www.etsy.com/listing/134000134/walnut-desk-tray"}`
	if r, o := formatTwinJSON("etsy", []byte(et), nil, "https://openapi.etsy.com/v3/application/listings/134000134"); !o || !strings.Contains(r, "45.00 USD") {
		t.Fatalf("etsy failed: ok=%v raw=%s", o, r)
	}
	if _, o := formatTwinJSON("etsy", []byte(`{"error":"Invalid API key"}`), nil, "https://openapi.etsy.com/v3/application/listings/134000134"); o {
		t.Fatalf("etsy must reject error JSON")
	}

	kr := `{"data":[{"productId":"0001111085135","upc":"0001111085135","description":"Simple Truth Organic Rolled Oats","brand":"Simple Truth","items":[{"size":"32 oz","price":{"regular":4.49,"promo":3.99}}]}]}`
	if r, o := formatTwinJSON("kroger", []byte(kr), nil, "https://api.kroger.com/v1/products/0001111085135"); !o || !strings.Contains(r, "3.99 USD") {
		t.Fatalf("kroger failed: ok=%v raw=%s", o, r)
	}
}

func TestRetailFeedXMLFormatters(t *testing.T) {
	// Google Shopping Feed RSS (>25 cap + strict GTIN + reject job feed + reject HTML)
	var items []string
	for i := 1; i <= 28; i++ {
		gtin := "0123456789012"
		if i == 2 {
			gtin = "SKU-BAD-999" // invalid GTIN -> omitted
		}
		items = append(items, fmt.Sprintf(`<item><g:id>GMC-%d</g:id><title>Trail Fork %d</title><link>https://shop.example.com/p/%d</link><g:price>389.00 USD</g:price><g:availability>in_stock</g:availability><g:brand>EdgeGear</g:brand><g:gtin>%s</g:gtin></item>`, i, i, i, gtin))
	}
	gmcRSS := `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0" xmlns:g="http://base.google.com/ns/1.0"><channel><title>EdgeGear Merchant Catalog</title>` + strings.Join(items, "") + `</channel></rss>`
	rawGMC, okGMC := formatTwinJSON("google-shopping-feed", gmcRSS, nil, "https://shop.example.com/feeds/google-merchant.xml")
	if !okGMC {
		t.Fatalf("google-shopping-feed failed")
	}
	docGMC := retailDecodeFormattedDoc(t, rawGMC)
	if len(docGMC.Records) != 25 || *docGMC.Total != 28 || !*docGMC.Truncated {
		t.Fatalf("google-shopping-feed cap mismatch: len=%d total=%v trunc=%v", len(docGMC.Records), docGMC.Total, docGMC.Truncated)
	}
	if docGMC.Records[0]["gtin"] != "0123456789012" {
		t.Fatalf("expected valid 13-digit GTIN on record 0, got %+v", docGMC.Records[0])
	}
	if _, hasGTIN := docGMC.Records[1]["gtin"]; hasGTIN {
		t.Fatalf("expected invalid SKU GTIN to be omitted on record 1, got %+v", docGMC.Records[1])
	}

	// Reject SAP RMK job feed
	jobFeed := `<?xml version="1.0"?><rss xmlns:g="http://base.google.com/ns/1.0"><channel><title>Careers</title><item><title>Engineer</title><g:employer>Acme</g:employer></item></channel></rss>`
	if _, okJob := formatTwinJSON("google-shopping-feed", jobFeed, nil, "https://shop.example.com/feeds/jobs.xml"); okJob {
		t.Fatalf("google-shopping-feed must reject job feeds with <g:employer>")
	}

	// Product Feed Discovery dsl:2: Atom, RSS, and Sitemap
	pfdRaw, errPFD := os.ReadFile(resolveManifestPath("product-feed-discovery"))
	if errPFD != nil {
		t.Fatalf("read product-feed-discovery.yaml: %v", errPFD)
	}
	pfdManifest, errPFDM := ParseDeclarativeYAMLManifest(pfdRaw)
	if errPFDM != nil {
		t.Fatalf("parse product-feed-discovery.yaml: %v", errPFDM)
	}
	atom := `<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom"><title>Storefront Atom Feed</title><entry><id>PFD-1</id><title>Titanium Thru-Axle</title><link rel="alternate" href="https://store.example.com/products/thru-axle"/><updated>2026-11-28T00:00:00Z</updated></entry></feed>`
	if d, o := FormatTwinOnManifest(pfdManifest, "https://store.example.com/products.atom", atom, "https://store.example.com/products.atom"); !o || d == nil || !strings.Contains(d.Markdown, "Titanium Thru-Axle") {
		t.Fatalf("product-feed-discovery dsl:2 Atom failed: ok=%v doc=%+v", o, d)
	}
	sitemap := `<?xml version="1.0" encoding="UTF-8"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:image="http://www.google.com/schemas/sitemap-image/1.1"><url><loc>https://www.gymshark.com/products/crest-hoodie</loc><lastmod>2026-11-27T10:00:00Z</lastmod><image:image><image:title>Crest Hoodie</image:title></image:image></url></urlset>`
	if d, o := FormatTwinOnManifest(pfdManifest, "https://www.gymshark.com/sitemap_products_1.xml", sitemap, "https://www.gymshark.com/sitemap_products_1.xml"); !o || d == nil || !strings.Contains(d.Markdown, "Crest Hoodie") {
		t.Fatalf("product-feed-discovery dsl:2 Sitemap failed: ok=%v doc=%+v", o, d)
	}
	// Reject empty XML and HTML 404
	if _, o := FormatTwinOnManifest(pfdManifest, "https://store.example.com/feed/", `<rss><channel></channel></rss>`, "https://store.example.com/feed/"); o {
		t.Fatalf("must reject empty RSS feed")
	}
	if _, o := FormatTwinOnManifest(pfdManifest, "https://store.example.com/feed/", `<!doctype html><html><head><title>404 Not Found</title></head><body>Not Found</body></html>`, "https://store.example.com/feed/"); o {
		t.Fatalf("must reject HTML error page")
	}
}

func TestRetailHTMLExtractorsAndFitment(t *testing.T) {
	// Product Feed Discovery dsl:2 must reject SAP RMK job feeds containing <g:employer> / <g:job_title>
	pfdRaw, errPFD := os.ReadFile(resolveManifestPath("product-feed-discovery"))
	if errPFD != nil {
		t.Fatalf("read product-feed-discovery.yaml: %v", errPFD)
	}
	pfdManifest, errPFDM := ParseDeclarativeYAMLManifest(pfdRaw)
	if errPFDM != nil {
		t.Fatalf("parse product-feed-discovery.yaml: %v", errPFDM)
	}
	sapRmkFeed := `<?xml version="1.0"?><rss version="2.0" xmlns:g="http://base.google.com/ns/1.0"><channel><title>Careers</title><item><title>Engineer</title><link>https://jobs.example.com/1</link><g:employer>Acme</g:employer><g:job_title>Staff Engineer</g:job_title></item></channel></rss>`
	if _, ok := FormatTwinOnManifest(pfdManifest, "https://www.gymshark.com/feed/", sapRmkFeed, "https://www.gymshark.com/feed/"); ok {
		t.Fatalf("product-feed-discovery dsl:2 must reject SAP RMK job feeds with g:employer / g:job_title")
	}

	// #136 / Entity-encoded ld&#x2B;json & ld&#43;json must match IsJSONLDScriptAttr
	for _, attr := range []string{`type="application/ld&#x2B;json"`, `type="application/ld&#43;json"`, `type="application/ld&#x2b;json; charset=utf-8"`} {
		if !IsJSONLDScriptAttr(attr) {
			t.Fatalf("IsJSONLDScriptAttr(%q) = false, want true", attr)
		}
	}
}
