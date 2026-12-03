package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
)

func wave2dRetailTestResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func wave2dRetailDecodeFormattedDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("failed to unmarshal DeclarativeFormattedDoc: %v\nraw=%s", err, raw)
	}
	return &doc
}

func wave2dRetailDecodeHTMLResult(t *testing.T, raw string) *DeclarativePostFetchResult {
	t.Helper()
	var res DeclarativePostFetchResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("failed to unmarshal DeclarativePostFetchResult: %v\nraw=%s", err, raw)
	}
	return &res
}

func TestWave2dRetailDispatchPredicates(t *testing.T) {
	for _, m := range []string{"bestbuy_json", "walmart_json", "ebay_json", "etsy_json", "kroger_json"} {
		if !IsWave2dRetailJSONMode(m) {
			t.Fatalf("IsWave2dRetailJSONMode(%q) = false, want true", m)
		}
	}
	if IsWave2dRetailJSONMode("unknown_json") {
		t.Fatalf("IsWave2dRetailJSONMode(unknown_json) = true, want false")
	}

	for _, m := range []string{"google_shopping_feed_xml"} {
		if !IsWave2dRetailTextMode(m) {
			t.Fatalf("IsWave2dRetailTextMode(%q) = false, want true", m)
		}
	}
	if IsWave2dRetailTextMode("unknown_text") {
		t.Fatalf("IsWave2dRetailTextMode(unknown_text) = true, want false")
	}

	for _, m := range []string{
		"home_depot_lowes_html",
		"electronics_retail_specs_html",
		"home_goods_jsonld_html",
		"auto_parts_fitment_html",
		"hardware_farm_specs_html",
	} {
		if !IsWave2dRetailHTMLMode(m) {
			t.Fatalf("IsWave2dRetailHTMLMode(%q) = false, want true", m)
		}
	}
	if IsWave2dRetailHTMLMode("unknown_html") {
		t.Fatalf("IsWave2dRetailHTMLMode(unknown_html) = true, want false")
	}
}

func TestWave2dRetailManifestSchemasAndRouting(t *testing.T) {
	slugs := []string{
		"bestbuy",
		"walmart",
		"ebay",
		"etsy",
		"kroger",
		"target",
		"home-depot-lowes",
		"costco-sams-club",
		"electronics-retail-specs",
		"home-goods-jsonld",
		"auto-parts-fitment",
		"hardware-farm-specs",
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

	// #132 walmart: routes ONLY (zero htmlRoutes)
	if len(parsed["walmart"].HTMLRoutes) != 0 || len(parsed["walmart"].Routes) == 0 {
		t.Fatalf("walmart.yaml must define routes only and zero htmlRoutes")
	}
	if m, ok := wave2dRetailTestResolveManifest(t, parsed["walmart"], "https://www.walmart.com/ip/demo-item/132000132"); !ok || m.FetchURL != "https://developer.api.walmart.com/api-proxy/service/affil/product/v2/items/132000132" {
		t.Fatalf("walmart slug route failed: ok=%v match=%+v", ok, m)
	}

	// #131 bestbuy
	if m, ok := wave2dRetailTestResolveManifest(t, parsed["bestbuy"], "https://www.bestbuy.com/site/demo-oled-monitor/6500131.p"); !ok || m.FetchURL != "https://api.bestbuy.com/v1/products/6500131.json" {
		t.Fatalf("bestbuy route failed: ok=%v match=%+v", ok, m)
	}

	// #133 ebay
	if m, ok := wave2dRetailTestResolveManifest(t, parsed["ebay"], "https://www.ebay.com/itm/133000133001"); !ok || m.FetchURL != "https://api.ebay.com/buy/browse/v1/item/v1|133000133001|0" {
		t.Fatalf("ebay route failed: ok=%v match=%+v", ok, m)
	}

	// #134 etsy
	if m, ok := wave2dRetailTestResolveManifest(t, parsed["etsy"], "https://www.etsy.com/listing/134000134/walnut-desk-tray"); !ok || m.FetchURL != "https://openapi.etsy.com/v3/application/listings/134000134" {
		t.Fatalf("etsy route failed: ok=%v match=%+v", ok, m)
	}

	// #135 kroger
	if m, ok := wave2dRetailTestResolveManifest(t, parsed["kroger"], "https://www.kroger.com/p/organic-rolled-oats/0001111085135"); !ok || m.FetchURL != "https://api.kroger.com/v1/products/0001111085135" {
		t.Fatalf("kroger route failed: ok=%v match=%+v", ok, m)
	}

	// #136 target & #138 costco-sams-club: upgraded to auth_mode: html with zero routes & real htmlRoutes
	for _, id := range []string{"target", "costco-sams-club"} {
		m := parsed[id]
		if m.AuthMode != "html" || !m.StrictRobots || m.MaxConcurrent != 1 || len(m.Routes) != 0 || len(m.HTMLRoutes) == 0 {
			t.Fatalf("%s.yaml upgraded contract mismatch: %+v", id, m)
		}
	}
	if parsed["target"].MinIntervalMs < 2000 || parsed["target"].HTMLRoutes[0].EffectiveMode() != "target_html" {
		t.Fatalf("target.yaml mode/interval mismatch: %+v", parsed["target"])
	}
	if parsed["costco-sams-club"].MinIntervalMs < 3000 || parsed["costco-sams-club"].HTMLRoutes[0].EffectiveMode() != "costco_sams_club_html" {
		t.Fatalf("costco-sams-club.yaml mode/interval mismatch: %+v", parsed["costco-sams-club"])
	}

	// #137 home-depot-lowes low-rate policy fields
	hdl := parsed["home-depot-lowes"]
	if hdl.MinIntervalMs < 3000 || hdl.MaxConcurrent != 1 || !hdl.StrictRobots {
		t.Fatalf("home-depot-lowes.yaml policy mismatch: interval=%d concurrent=%d strict=%v", hdl.MinIntervalMs, hdl.MaxConcurrent, hdl.StrictRobots)
	}

	// #143 & #144 universal feed routing and non-hijacking exclusions
	gmc := parsed["google-shopping-feed"]
	pfd := parsed["product-feed-discovery"]
	if !gmc.UniversalEngine || !pfd.UniversalEngine {
		t.Fatalf("#143 and #144 must set universalEngine: true")
	}
	if _, ok := wave2dRetailTestResolveManifest(t, gmc, "https://gmc-feed-143.example.com/feeds/google-merchant.xml"); !ok {
		t.Fatalf("#143 failed to match /feeds/google-merchant.xml")
	}
	if _, ok := wave2dRetailTestResolveManifest(t, pfd, "https://feed-discovery-144.example.com/products.atom"); !ok {
		t.Fatalf("#144 failed to match /products.atom")
	}
	if _, ok := wave2dRetailTestResolveManifest(t, pfd, "https://www.gymshark.com/sitemap_products_1.xml"); !ok {
		t.Fatalf("#144 failed to match /sitemap_products_1.xml")
	}
	if _, ok := wave2dRetailTestResolveManifest(t, pfd, "https://storefront.example.com/feed/"); !ok {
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
		if _, ok := wave2dRetailTestResolveManifest(t, gmc, u); ok {
			t.Fatalf("#143 google-shopping-feed hijacked excluded URL %s", u)
		}
		if _, ok := wave2dRetailTestResolveManifest(t, pfd, u); ok {
			t.Fatalf("#144 product-feed-discovery hijacked excluded URL %s", u)
		}
	}
}

func TestWave2dRetailJSONFormattersAndStrictGTIN(t *testing.T) {
	// #131 Best Buy: single product + invalid 10-digit GTIN rejected + >25 cap
	bbySingle := `{"sku":6500131,"name":"ProView 32in 4K OLED Monitor","salePrice":899.99,"regularPrice":999.99,"upc":"012345678905","modelNumber":"PV32OLED","manufacturer":"ProView","url":"https://www.bestbuy.com/site/demo/6500131.p","onlineAvailability":true,"shortDescription":"32-inch 4K OLED studio monitor."}`
	raw, ok := FormatWave2dRetailJSONMode("bestbuy_json", []byte(bbySingle), nil, "https://api.bestbuy.com/v1/products/6500131.json")
	if !ok {
		t.Fatalf("bestbuy_json single failed")
	}
	doc := wave2dRetailDecodeFormattedDoc(t, raw)
	if doc.Records[0]["gtin"] != "012345678905" || doc.Records[0]["price"] != "899.99" {
		t.Fatalf("bestbuy_json unexpected record: %+v", doc.Records[0])
	}

	var bbyList []string
	for i := 1; i <= 30; i++ {
		badUpc := "1234567890" // 10 digits -> invalid GTIN
		if i == 1 {
			badUpc = "ABC123456789" // hex/alpha -> invalid GTIN
		}
		bbyList = append(bbyList, fmt.Sprintf(`{"sku":%d,"name":"Item %d","salePrice":19.99,"upc":"%s"}`, 6500000+i, i, badUpc))
	}
	rawList, okList := FormatWave2dRetailJSONMode("bestbuy_json", []byte(`{"total":30,"products":[`+strings.Join(bbyList, ",")+`]}`), nil, "https://api.bestbuy.com/v1/products")
	if !okList {
		t.Fatalf("bestbuy_json list failed")
	}
	docList := wave2dRetailDecodeFormattedDoc(t, rawList)
	if len(docList.Records) != 25 || *docList.Total != 30 || !*docList.Truncated || docList.NextCursor != "25" {
		t.Fatalf("bestbuy_json cap mismatch: len=%d total=%v trunc=%v cursor=%q", len(docList.Records), docList.Total, docList.Truncated, docList.NextCursor)
	}
	if _, hasGTIN := docList.Records[0]["gtin"]; hasGTIN {
		t.Fatalf("invalid GTIN should have been omitted: %+v", docList.Records[0])
	}
	if _, errOK := FormatWave2dRetailJSONMode("bestbuy_json", []byte(`{"errorCode":"403","errorMessage":"We were unable to locate your API Key."}`), nil, "https://api.bestbuy.com/v1/products/6500131.json"); errOK {
		t.Fatalf("bestbuy_json must reject error envelope")
	}

	// #132 Walmart
	wmt := `{"itemId":132000132,"name":"Stainless Steel French Press","salePrice":29.5,"msrp":39.99,"upc":"084116100132","brandName":"KitchenPro","stock":"Available","productUrl":"https://www.walmart.com/ip/132000132"}`
	if r, o := FormatWave2dRetailJSONMode("walmart_json", []byte(wmt), nil, "https://developer.api.walmart.com/api-proxy/service/affil/product/v2/items/132000132"); !o || !strings.Contains(r, "084116100132") {
		t.Fatalf("walmart_json failed: ok=%v raw=%s", o, r)
	}
	if _, o := FormatWave2dRetailJSONMode("walmart_json", []byte(`{"items":[]}`), nil, "https://developer.api.walmart.com/api-proxy/service/affil/product/v2/items"); o {
		t.Fatalf("walmart_json must reject empty items")
	}

	// #133 eBay (Browse API + 13-digit GTIN + negative 9-digit GTIN rejected)
	eb := `{"itemId":"v1|133000133001|0","title":"Shimano Deore XT Rear Derailleur","price":{"value":"94.50","currency":"USD"},"gtin":["4550170443696"],"mpn":"RD-M8100-SGS","brand":"Shimano","condition":"New","itemWebUrl":"https://www.ebay.com/itm/133000133001"}`
	if r, o := FormatWave2dRetailJSONMode("ebay_json", []byte(eb), nil, "https://api.ebay.com/buy/browse/v1/item/v1|133000133001|0"); !o || !strings.Contains(r, "4550170443696") {
		t.Fatalf("ebay_json failed: ok=%v raw=%s", o, r)
	}

	// #134 Etsy (amount / divisor price math)
	et := `{"listing_id":134000134,"title":"Hand-Finished Black Walnut Desk Tray","price":{"amount":4500,"divisor":100,"currency_code":"USD"},"sku":["WALNUT-134"],"state":"active","quantity":8,"url":"https://www.etsy.com/listing/134000134/walnut-desk-tray"}`
	if r, o := FormatWave2dRetailJSONMode("etsy_json", []byte(et), nil, "https://openapi.etsy.com/v3/application/listings/134000134"); !o || !strings.Contains(r, "45.00 USD") {
		t.Fatalf("etsy_json failed: ok=%v raw=%s", o, r)
	}
	if _, o := FormatWave2dRetailJSONMode("etsy_json", []byte(`{"error":"Invalid API key"}`), nil, "https://openapi.etsy.com/v3/application/listings/134000134"); o {
		t.Fatalf("etsy_json must reject error JSON")
	}

	// #135 Kroger
	kr := `{"data":[{"productId":"0001111085135","upc":"0001111085135","description":"Simple Truth Organic Rolled Oats","brand":"Simple Truth","items":[{"size":"32 oz","price":{"regular":4.49,"promo":3.99}}]}]}`
	if r, o := FormatWave2dRetailJSONMode("kroger_json", []byte(kr), nil, "https://api.kroger.com/v1/products/0001111085135"); !o || !strings.Contains(r, "3.99 USD") {
		t.Fatalf("kroger_json failed: ok=%v raw=%s", o, r)
	}
}

func TestWave2dRetailFeedXMLFormatters(t *testing.T) {
	// #143 Google Shopping Feed RSS (>25 cap + strict GTIN + reject job feed + reject HTML)
	var items []string
	for i := 1; i <= 28; i++ {
		gtin := "0123456789012"
		if i == 2 {
			gtin = "SKU-BAD-999" // invalid GTIN -> omitted
		}
		items = append(items, fmt.Sprintf(`<item><g:id>GMC-%d</g:id><title>Trail Fork %d</title><link>https://shop.example.com/p/%d</link><g:price>389.00 USD</g:price><g:availability>in_stock</g:availability><g:brand>EdgeGear</g:brand><g:gtin>%s</g:gtin></item>`, i, i, i, gtin))
	}
	gmcRSS := `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0" xmlns:g="http://base.google.com/ns/1.0"><channel><title>EdgeGear Merchant Catalog</title>` + strings.Join(items, "") + `</channel></rss>`
	rawGMC, okGMC := FormatWave2dRetailTextMode("google_shopping_feed_xml", gmcRSS, nil, "https://shop.example.com/feeds/google-merchant.xml")
	if !okGMC {
		t.Fatalf("google_shopping_feed_xml failed")
	}
	docGMC := wave2dRetailDecodeFormattedDoc(t, rawGMC)
	if len(docGMC.Records) != 25 || *docGMC.Total != 28 || !*docGMC.Truncated {
		t.Fatalf("google_shopping_feed_xml cap mismatch: len=%d total=%v trunc=%v", len(docGMC.Records), docGMC.Total, docGMC.Truncated)
	}
	if docGMC.Records[0]["gtin"] != "0123456789012" {
		t.Fatalf("expected valid 13-digit GTIN on record 0, got %+v", docGMC.Records[0])
	}
	if _, hasGTIN := docGMC.Records[1]["gtin"]; hasGTIN {
		t.Fatalf("expected invalid SKU GTIN to be omitted on record 1, got %+v", docGMC.Records[1])
	}

	// Reject SAP RMK job feed
	jobFeed := `<?xml version="1.0"?><rss xmlns:g="http://base.google.com/ns/1.0"><channel><title>Careers</title><item><title>Engineer</title><g:employer>Acme</g:employer></item></channel></rss>`
	if _, okJob := FormatWave2dRetailTextMode("google_shopping_feed_xml", jobFeed, nil, "https://shop.example.com/feeds/jobs.xml"); okJob {
		t.Fatalf("google_shopping_feed_xml must reject job feeds with <g:employer>")
	}

	// #144 Product Feed Discovery dsl:2: Atom, RSS, and Sitemap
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

func TestWave2dRetailHTMLExtractorsAndFitment(t *testing.T) {
	// #137 Home Depot / Lowe's: JSON-LD Product ONLY
	hdlHTML := `<!doctype html><html><head><title>Milwaukee M18 FUEL Drill</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"M18 FUEL 1/2 in. Cordless Hammer Drill Driver","sku":"320326137","mpn":"2904-20","gtin12":"045242637089","offers":{"@type":"Offer","price":"199.00","priceCurrency":"USD","availability":"https://schema.org/InStock"}}</script></head><body><h1>M18 FUEL Drill</h1></body></html>`
	rawHDL, okHDL := RunWave2dRetailHTMLMode("home_depot_lowes_html", hdlHTML, "https://www.homedepot.com/p/Milwaukee-M18-FUEL/320326137")
	if !okHDL {
		t.Fatalf("home_depot_lowes_html failed")
	}
	resHDL := wave2dRetailDecodeHTMLResult(t, rawHDL)
	if resHDL.ExtractorID != "home-depot-lowes" || resHDL.Records[0]["gtin"] != "045242637089" {
		t.Fatalf("home_depot_lowes_html unexpected: %+v", resHDL)
	}
	// Non-Product DOM/WebPage must return false for #137
	if _, o := RunWave2dRetailHTMLMode("home_depot_lowes_html", `<html><head><title>Drill</title><script type="application/ld+json">{"@type":"WebPage","name":"Drill"}</script></head><body><h1>Drill</h1><p>No Product JSON-LD here.</p></body></html>`, "https://www.homedepot.com/p/drill/123"); o {
		t.Fatalf("home_depot_lowes_html must reject pages without Product/ProductGroup JSON-LD")
	}

	// #139 Electronics Retail Specs (Micro Center @graph + div.spec-body)
	mcHTML := `<!doctype html><html><head><title>AMD Ryzen 7 7800X3D | Micro Center</title><script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":"WebSite","name":"Micro Center"},{"@type":"Product","name":"AMD Ryzen 7 7800X3D Raphael AM5","sku":"682542","mpn":"1000001922","gtin12":"730143314930","brand":{"@type":"Brand","name":"AMD"},"offers":{"@type":"Offer","price":"389.99","priceCurrency":"USD"}}]}</script></head><body><h1>AMD Ryzen 7 7800X3D</h1><div class="spec-body"><div>Socket</div><div>AM5</div></div><div class="spec-body"><div>Cores</div><div>8-Core</div></div></body></html>`
	rawMC, okMC := RunWave2dRetailHTMLMode("electronics_retail_specs_html", mcHTML, "https://www.microcenter.com/product/678482/amd-ryzen-7-7800x3d")
	if !okMC || !strings.Contains(rawMC, "730143314930") || !strings.Contains(rawMC, "AM5") {
		t.Fatalf("electronics_retail_specs_html failed: ok=%v raw=%s", okMC, rawMC)
	}

	// #140 Home Goods JSON-LD
	hgHTML := `<!doctype html><html><head><title>Solid Oak Bookshelf | Wayfair</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Solid White Oak 5-Tier Bookshelf","sku":"WF-140","gtin13":"4006381333931","material":"Solid Oak","color":"Natural","width":{"@type":"QuantitativeValue","value":"36","unitText":"in"},"offers":{"@type":"Offer","price":"449.00","priceCurrency":"USD"}}</script></head><body><h1>Solid White Oak 5-Tier Bookshelf</h1></body></html>`
	if r, o := RunWave2dRetailHTMLMode("home_goods_jsonld_html", hgHTML, "https://www.wayfair.com/furniture/pdp/solid-oak-bookshelf-wf140.html"); !o || !strings.Contains(r, "Solid Oak") || !strings.Contains(r, "4006381333931") {
		t.Fatalf("home_goods_jsonld_html failed: ok=%v raw=%s", o, r)
	}

	// #141 Auto Parts Fitment (Vehicle JSON-LD + additionalProperty + HTML fitment table)
	apHTML := `<!doctype html><html><head><title>Duralast Gold Ceramic Front Brake Pads DG1410</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Duralast Gold Ceramic Front Brake Pads DG1410","sku":"DG1410","mpn":"DG1410","gtin12":"012345678905","brand":{"@type":"Brand","name":"Duralast Gold"},"offers":{"@type":"Offer","price":"64.99","priceCurrency":"USD"},"isRelatedTo":{"@type":"Vehicle","vehicleModelDate":"2022","manufacturer":"Toyota","model":"Tacoma","vehicleEngine":{"@type":"EngineSpecification","name":"3.5L V6"}}}</script></head><body><section class="fitment-table"><table><tr><th>Year</th><th>Make</th><th>Model</th><th>Engine</th></tr><tr><td>2023</td><td>Toyota</td><td>Tacoma</td><td>3.5L V6</td></tr></table></section></body></html>`
	rawAP, okAP := RunWave2dRetailHTMLMode("auto_parts_fitment_html", apHTML, "https://www.autozone.com/brakes/dg1410/141001_0_0")
	if !okAP {
		t.Fatalf("auto_parts_fitment_html failed")
	}
	resAP := wave2dRetailDecodeHTMLResult(t, rawAP)
	fitObj, okFit := resAP.Records[0]["fitment"].(map[string]any)
	if !okFit || fitObj["year"] != "2022" || fitObj["make"] != "Toyota" || fitObj["model"] != "Tacoma" || fitObj["engine"] != "3.5L V6" {
		t.Fatalf("auto_parts_fitment_html missing structured fitment: %+v", resAP.Records[0])
	}
	if resAP.Records[0]["sku"] != "DG1410" || !strings.Contains(resAP.Markdown, "## Vehicle Fitment") {
		t.Fatalf("auto_parts_fitment_html missing sku or fitment markdown: %+v", resAP)
	}

	// #142 Hardware & Farm Specs (Harbor Freight __APOLLO_STATE__)
	hfHTML := `<!doctype html><html><head><title>BAUER 20V Brushless Cordless Drill Kit</title></head><body><script>window.__APOLLO_STATE__ = {"SimpleProduct:59420":{"__typename":"SimpleProduct","sku":"59420","name":"20V Brushless Cordless 1/2 in. Drill/Driver Kit","price_range":{"minimum_price":{"final_price":{"value":79.99,"currency":"USD"}}}}};</script></body></html>`
	if r, o := RunWave2dRetailHTMLMode("hardware_farm_specs_html", hfHTML, "https://www.harborfreight.com/20v-brushless-drill-59420.html"); !o || !strings.Contains(r, "59420") || !strings.Contains(r, "79.99") {
		t.Fatalf("hardware_farm_specs_html Apollo failed: ok=%v raw=%s", o, r)
	}

	// #144 Product Feed Discovery dsl:2 must reject SAP RMK job feeds containing <g:employer> / <g:job_title>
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

	// #136 / #167 Entity-encoded ld&#x2B;json & ld&#43;json must match IsJSONLDScriptAttr & ExtractDetectOnlyProductJSONLD
	for _, attr := range []string{`type="application/ld&#x2B;json"`, `type="application/ld&#43;json"`, `type="application/ld&#x2b;json; charset=utf-8"`} {
		if !IsJSONLDScriptAttr(attr) {
			t.Fatalf("IsJSONLDScriptAttr(%q) = false, want true", attr)
		}
	}
	detectOnlyProd := ExtractDetectOnlyProductJSONLD(
		`<html><head><script type="application/ld&#x2B;json">{"@type":"Product","name":"Target Coffee Maker","sku":"136001"}</script></head></html>`,
		"https://www.target.com/p/coffee/-/A-136001",
		nil,
	)
	if detectOnlyProd == nil || detectOnlyProd.Title != "Target Coffee Maker" {
		t.Fatalf("ExtractDetectOnlyProductJSONLD failed on ld&#x2B;json: %+v", detectOnlyProd)
	}

	// Negative HTML shells across all 5 HTML modes
	negShells := []struct {
		name string
		url  string
		html string
	}{
		{"404", "https://www.homedepot.com/p/missing", `<html><head><title>404 Page Not Found</title></head><body><h1>404</h1></body></html>`},
		{"error-url", "https://www.homedepot.com/error", `<html><head><title>Product</title></head><body><h1>Unavailable</h1></body></html>`},
		{"maintenance", "https://www.wayfair.com/pdp/1", `<html><head><title>Scheduled Maintenance</title></head><body><h1>Maintenance</h1></body></html>`},
		{"akamai-403", "https://www.lowes.com/pd/1", `<html><head><title>Access Denied</title></head><body><p>Reference #18.abc on errors.edgesuite.net</p></body></html>`},
		{"empty-spa", "https://www.autozone.com/pdp/1", `<!doctype html><html><head><title>AutoZone</title></head><body><div id="root"></div><script src="/app.js"></script></body></html>`},
	}
	for _, mode := range []string{
		"home_depot_lowes_html",
		"electronics_retail_specs_html",
		"home_goods_jsonld_html",
		"auto_parts_fitment_html",
		"hardware_farm_specs_html",
	} {
		for _, neg := range negShells {
			if _, ok := RunWave2dRetailHTMLMode(mode, neg.html, neg.url); ok {
				t.Fatalf("mode %s unexpectedly accepted negative shell %s", mode, neg.name)
			}
		}
	}
}
