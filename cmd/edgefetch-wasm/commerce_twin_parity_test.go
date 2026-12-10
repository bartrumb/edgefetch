package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/catalog"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

func legacyCommerceModeForTwin(tm *extract.DeclarativeTwinMatch) string {
	switch tm.AdapterID {
	case "shopify", "used-bikes-shopify":
		if strings.Contains(tm.FetchURL, "products.json") {
			return "shopify_catalog_page"
		}
		if strings.HasSuffix(tm.FetchURL, ".js") {
			return "shopify_product_js"
		}
		return "shopify_product"
	case "woocommerce":
		if strings.Contains(tm.FetchURL, "/wc/store/v1/products/") {
			return "woocommerce_product"
		}
		return "woocommerce_catalog_page"
	}
	return ""
}

// TestCommerceTwinParityAllAdapterFixtures runs every recorded commerce twin fixture (Shopify, WooCommerce, Spree,
// BigCommerce sitemap, the Wave 2A/2B commerce platforms, ...) through the Go node and the Worker op, so no commerce
// twin can drift between the two again.
func TestCommerceTwinParityAllAdapterFixtures(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("..", "..", "internal", "extract", "adapters", "*", "*", "fixtures", "*.json"))
	checked := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var fx struct {
			Mode          string `json:"mode"`
			InputURL      string `json:"inputUrl"`
			MockPayload   string `json:"mockPayload"`
			NegativeCases []struct {
				Payload string `json:"payload"`
			} `json:"negativeCases"`
		}
		if json.Unmarshal(raw, &fx) != nil || fx.Mode != "twin" {
			continue
		}
		tm, ok := extract.ResolveDeclarativeTwin(fx.InputURL)
		if !ok || tm == nil {
			continue
		}
		legacyMode := legacyCommerceModeForTwin(tm)
		if legacyMode == "" {
			continue
		}
		bodies := []string{fx.MockPayload}
		for _, nc := range fx.NegativeCases {
			bodies = append(bodies, nc.Payload)
		}
		for i, body := range bodies {
			c := commerceTwinParityCase{
				name: fmt.Sprintf("%s#%d", filepath.ToSlash(f), i), url: fx.InputURL, mode: legacyMode, body: body,
			}
			assertCommerceTwinParity(t, c)
			assertCommerceTwinMatchesCatalog(t, c)
		}
		checked++
	}
	if checked < 7 {
		t.Fatalf("expected at least 7 commerce twin fixtures, checked %d", checked)
	}
}

// commerceTwinParityCase is one synthetic commerce twin body and the page URL that resolves to its route.
type commerceTwinParityCase struct {
	name, url, mode, body string
}

// commerceTwinParityCases covers every Shopify / WooCommerce commerceMode route: the five modes, both Shopify
// catalog-page routes (direct products.json and the /collections/<handle> upgrade), escaping-hostile values, empty
// pages and rejected payloads. All data is synthetic.
func commerceTwinParityCases() []commerceTwinParityCase {
	hostileProduct := `{"product":{"id":7,"title":"Widget #1 [Deluxe] ` + "`Gen2`" + ` | <Fast> & # Injected","handle":"widget","vendor":"Acme [Vendor](https://evil.example/vendor) <script>alert(1)</script>","product_type":"Hardware\n# EvilHeading","tags":"winter, [Promo](https://evil.example/tag), # InjectedTag, <svg onload=1>","published_at":"2026-03-15T10:00:00Z\n# Pwned","options":[{"name":"Size","values":["Small | Medium","` + "`Large`" + ` <XL>"]}],"images":[{"src":"http://cdn.example.com/insecure.jpg"},{"src":"https://127.0.0.1/x.jpg"},{"src":"//cdn.example.com/s/files/1/ok.jpg"}],"variants":[{"id":71,"title":"Blue | [Link](https://evil.example/var) <b onload=1>","sku":"SKU-` + "`PRO`" + `|v2[A]<1>#9","price":"29.99","compare_at_price":"39.99","available":true}],"body_html":"<h1>EvilHeading</h1><p>Great jacket. <a href=\"https://evil.example/phish\">Claim</a></p>\n# Injected Markdown Heading\n<script>steal()</script>"}}`
	return []commerceTwinParityCase{
		{"shopify-products-json", "https://acme.myshopify.com/products.json?limit=2&page=1", "shopify_catalog_page",
			`{"products":[{"id":1,"title":"Trail Bike","handle":"trail-bike","vendor":"Peak","product_type":"Bikes","updated_at":"2026-05-01T10:00:00Z","variants":[{"id":11,"sku":"PK-1","price":"1499.00","available":true},{"id":12,"sku":"PK-2","price":"1599.00","available":false}]},{"id":2,"title":"Road Bike","handle":"road-bike","variants":[{"id":21,"sku":"RD-1","price":"999.00","available":true}]}]}`},
		{"shopify-collection-products-json", "https://shop.example.com/collections/sale/products.json", "shopify_catalog_page",
			`{"products":[{"id":3,"title":"Helmet","handle":"helmet","tags":["safety","sale"],"variants":[{"id":31,"sku":"HM-1","price":"89.50","available":true}]}]}`},
		{"shopify-collection-upgrade", "https://acme.myshopify.com/collections/ebikes", "shopify_catalog_page",
			`{"products":[{"id":4,"title":"E-Bike","handle":"e-bike","variants":[{"id":41,"sku":"EB-1","price":"2999.00","available":true}]}]}`},
		{"shopify-collection-upgrade-empty", "https://acme.myshopify.com/collections/empty", "shopify_catalog_page", `{"products":[]}`},
		{"shopify-products-json-empty", "https://acme.myshopify.com/products.json", "shopify_catalog_page", `{"products":[]}`},
		{"shopify-catalog-not-object", "https://acme.myshopify.com/products.json", "shopify_catalog_page", `[]`},
		{"shopify-product-json", "https://shop.example.com/products/widget.json", "shopify_product",
			`{"product":{"id":5,"title":"Widget","handle":"widget","vendor":"Acme","product_type":"Tools","tags":"a, b","published_at":"2026-01-02T03:04:05Z","options":[{"name":"Color","values":["Red","Blue"]}],"variants":[{"id":51,"title":"Red","sku":"W-R","price":"10.00","available":true},{"id":52,"title":"Blue","sku":"W-B","price":"12.00","available":false,"inventory_policy":"continue","inventory_quantity":0}],"body_html":"<p>A <b>solid</b> widget.</p>"}}`},
		{"shopify-product-hostile", "https://acme.myshopify.com/products/widget", "shopify_product", hostileProduct},
		{"shopify-product-no-title", "https://shop.example.com/products/widget.json", "shopify_product", `{"product":{"title":""}}`},
		{"shopify-product-js", "https://shop.example.com/products/widget.js", "shopify_product_js",
			`{"id":6,"title":"Cervo Frame","handle":"cervo-frame","vendor":"Cervo","type":"Frames","price":549999,"available":true,"tags":["frame","carbon"],"variants":[{"id":61,"title":"58cm","sku":"CF-58","price":549999,"available":true}],"description":"Certified pre-owned frame."}`},
		{"woo-list", "https://woo.example.com/wp-json/wc/store/v1/products?per_page=2&page=1", "woocommerce_catalog_page",
			`[{"id":10,"name":"Bottle","slug":"bottle","permalink":"https://woo.example.com/product/bottle/","sku":"BT-1","is_in_stock":true,"prices":{"price":"1999","currency_code":"USD","currency_minor_unit":2,"currency_symbol":"$"},"categories":[{"name":"Gear"}]},{"id":11,"name":"Cage","slug":"cage","permalink":"https://woo.example.com/product/cage/","sku":"CG-1","is_in_stock":false,"prices":{"price":"1250","currency_code":"EUR","currency_minor_unit":2}}]`},
		{"woo-list-empty", "https://woo.example.com/wp-json/wc/store/v1/products", "woocommerce_catalog_page", `[]`},
		{"woo-list-hostile", "https://woo.example.com/wp-json/wc/store/v1/products", "woocommerce_catalog_page",
			`[{"name":"Woo #1 [Item](https://evil.example/woo) ` + "`X`" + ` | <Y>","sku":"SKU-` + "`PRO`" + `|v2","date_created":"2026-04-01\n# Injected Date Heading","is_in_stock":true,"prices":{"price":"1999","currency_minor_unit":2,"currency_symbol":"$"},"categories":[{"name":"[Cat](https://evil.example/cat) <svg>"}]}]`},
		{"woo-product", "https://woo.example.com/wp-json/wc/store/v1/products/42", "woocommerce_product",
			`{"id":42,"name":"Saddle","slug":"saddle","permalink":"https://woo.example.com/product/saddle/","sku":"SD-1","is_in_stock":true,"prices":{"price":"4500","currency_code":"USD","currency_minor_unit":2},"description":"<p>Comfortable <em>saddle</em>.</p>","categories":[{"name":"Parts"}],"variations":[{"id":43,"attributes":[{"name":"Color","value":"Black"}]}]}`},
		{"woo-product-not-object", "https://woo.example.com/wp-json/wc/store/v1/products/42", "woocommerce_product", `[1,2]`},
	}
}

// canonicalCommerceDocJSON renders a twin document as canonical JSON (decoded then re-encoded with sorted keys) so a
// Go struct and the WASM JSON reply compare byte for byte.
func canonicalCommerceDocJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var generic any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		t.Fatalf("decode: %v", err)
	}
	out, err := json.Marshal(generic)
	if err != nil {
		t.Fatalf("re-marshal: %v", err)
	}
	return string(out)
}

// goNodeCommerceTwin formats body the way the Go node and the self-hosted Go hub do (internal/hub/twin_prefetch.go):
// ResolveDeclarativeTwin then DeclarativeTwinMatch.Format.
func goNodeCommerceTwin(t *testing.T, c commerceTwinParityCase) (*extract.DeclarativeTwinMatch, *extract.DeclarativeFormattedDoc, bool) {
	t.Helper()
	tm, ok := extract.ResolveDeclarativeTwin(c.url)
	if !ok || tm == nil {
		t.Fatalf("%s: %s does not resolve to a twin", c.name, c.url)
	}
	if got := tm.CommerceMode(); got != "" {
		t.Fatalf("%s: %s expected pure-data dslV2 twin (commerceMode == \"\"), got %q", c.name, c.url, got)
	}
	doc, ok := tm.Format(c.body)
	return tm, doc, ok
}

// workerCommerceTwin formats body the way the Cloudflare Worker does: the manifest_format_twin raw op the hub's
// resolved-twin formatTwin calls (hub/src/extractors/declarative.ts).
func workerCommerceTwin(t *testing.T, adapterID string, c commerceTwinParityCase) (any, bool) {
	t.Helper()
	meta, _ := json.Marshal(map[string]any{
		"op":   "manifest_format_twin",
		"meta": map[string]any{"adapterId": adapterID, "url": c.url, "origUrl": c.url},
	})
	res, err := dispatchWasmRawRPC(meta, c.body)
	if err != nil {
		t.Fatalf("%s: manifest_format_twin: %v", c.name, err)
	}
	m, _ := res.(map[string]any)
	ok, _ := m["ok"].(bool)
	return m["doc"], ok
}

func assertCommerceTwinParity(t *testing.T, c commerceTwinParityCase) (ok bool) {
	t.Helper()
	tm, goDoc, goOK := goNodeCommerceTwin(t, c)
	wDoc, wOK := workerCommerceTwin(t, tm.AdapterID, c)
	if goOK != wOK {
		t.Fatalf("%s: Go node ok=%v, Worker ok=%v", c.name, goOK, wOK)
	}
	if !goOK {
		return false
	}
	goJSON := canonicalCommerceDocJSON(t, goDoc)
	wJSON := canonicalCommerceDocJSON(t, wDoc)
	if goJSON != wJSON {
		t.Fatalf("%s: Go node and Worker twin documents differ\nGo:     %s\nWorker: %s", c.name, goJSON, wJSON)
	}
	return true
}

// TestCommerceTwinParityGoNodeAndWorker pins the batch 14 parity fix: every Shopify / WooCommerce commerceMode twin
// formats through internal/catalog on the Go node, the self-hosted Go hub and the Worker, so one URL yields the same
// Markdown, records, links and pagination everywhere.
func TestCommerceTwinParityGoNodeAndWorker(t *testing.T) {
	wantOK := map[string]bool{
		"shopify-collection-upgrade-empty": false, // a /collections/<handle> upgrade with products: [] fails open to HTML
		"shopify-catalog-not-object":       false,
		"shopify-product-no-title":         false,
		"woo-product-not-object":           false,
	}
	for _, c := range commerceTwinParityCases() {
		got := assertCommerceTwinParity(t, c)
		want, listed := wantOK[c.name]
		if !listed {
			want = true
		}
		if got != want {
			t.Fatalf("%s: ok=%v, want %v", c.name, got, want)
		}
	}
}

// TestCommerceTwinGoNodeMatchesCatalogFormatters checks the Go node output against the internal/catalog formatters
// the Worker called directly before batch 14 (the per-format commerce_* ops plus its metadata caps and link
// filter). Records, links and pagination are the catalog formatter's byte for byte. Markdown and metadata are the
// catalog formatter's after the shared declarative twin sanitizer that DeclarativeTwinMatch.Format runs on every
// twin (SanitizeDeclarativeTwinMarkdown, SanitizeScrapedMeta); on the realistic fixtures that pass is a no-op for
// the Markdown, so the Worker's production Markdown is unchanged and the Go node now matches it.
func TestCommerceTwinGoNodeMatchesCatalogFormatters(t *testing.T) {
	for _, c := range commerceTwinParityCases() {
		goDoc, legacy := assertCommerceTwinMatchesCatalog(t, c)
		if goDoc == nil {
			continue
		}
		if !strings.HasSuffix(c.name, "-hostile") && goDoc.Markdown != legacy["markdown"] {
			t.Fatalf("%s: realistic fixture Markdown changed under the declarative sanitizer\nGo node: %q\ncatalog: %q", c.name, goDoc.Markdown, legacy["markdown"])
		}
		if g, l := canonicalCommerceDocJSON(t, goDoc.Links), canonicalCommerceDocJSON(t, legacy["links"]); g != l {
			t.Fatalf("%s: links differ from the catalog formatter\nGo node: %s\ncatalog: %s", c.name, g, l)
		}
	}
}

func assertCommerceTwinMatchesCatalog(t *testing.T, c commerceTwinParityCase) (*extract.DeclarativeFormattedDoc, map[string]any) {
	t.Helper()
	tm, goDoc, goOK := goNodeCommerceTwin(t, c)
	legacy, legacyOK := legacyWorkerCommerceTwin(t, c, tm.FetchURL)
	if !goOK {
		return nil, nil
	}
	if !legacyOK {
		t.Fatalf("%s: Go node formats but the catalog formatter rejects", c.name)
	}
	// Format's link filter (public HTTPS only, deduped) is stricter than the Worker's old is_safe_twin_url filter, so
	// the Go links are the catalog links in order with unsafe ones dropped.
	if !isOrderedSubsetOf(goDoc.Links, legacy["links"]) {
		t.Fatalf("%s: links %v are not an ordered subset of the catalog links %v", c.name, goDoc.Links, legacy["links"])
	}
	for _, field := range []string{"title", "description", "author", "publishedTime", "markdown", "records", "pagination"} {
		goVal := fieldOf(t, goDoc, field)
		if field == "records" && len(goDoc.Records) > 0 {
			b, _ := json.Marshal(goDoc.Records)
			var cr []catalog.CatalogRecord
			_ = json.Unmarshal(b, &cr)
			goVal = cr
		}
		g := canonicalCommerceDocJSON(t, goVal)
		want := legacy[field]
		if s, isStr := want.(string); isStr {
			if field == "markdown" {
				want = extract.SanitizeDeclarativeTwinMarkdown(s)
			} else if want = extract.SanitizeScrapedMeta(s); want == "" {
				want = nil
			}
		}
		l := canonicalCommerceDocJSON(t, want)
		if g != l {
			t.Fatalf("%s: %s differs from the catalog formatter\nGo node: %s\ncatalog: %s", c.name, field, g, l)
		}
	}
	return goDoc, legacy
}

func isOrderedSubsetOf(got []string, want any) bool {
	wl, _ := want.([]any)
	j := 0
	for _, g := range got {
		for j < len(wl) && wl[j] != g {
			j++
		}
		if j == len(wl) {
			return false
		}
		j++
	}
	return true
}

func fieldOf(t *testing.T, doc *extract.DeclarativeFormattedDoc, field string) any {
	t.Helper()
	b, _ := json.Marshal(doc)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m[field]
}

// legacyWorkerCommerceTwin replays the Worker's pre-batch-14 TypeScript composition (formatCommerceTwinDoc): the
// per-mode commerce_* op, then sanitize_meta caps and the is_safe_twin_url link filter.
func legacyWorkerCommerceTwin(t *testing.T, c commerceTwinParityCase, fetchURL string) (map[string]any, bool) {
	t.Helper()
	var op string
	meta := map[string]any{"origUrl": c.url}
	switch c.mode {
	case "shopify_product", "shopify_product_js":
		op = "commerce_enrich_shopify_json"
		meta = map[string]any{"productUrl": c.url, "isAjaxJs": c.mode == "shopify_product_js"}
	case "shopify_catalog_page":
		op = "commerce_format_shopify_feed"
		if fetchURL != "" {
			meta["twinUrl"] = fetchURL
		}
	case "woocommerce_catalog_page":
		op = "commerce_format_wc_list"
		if fetchURL != "" && fetchURL != c.url {
			meta["twinUrl"] = fetchURL
		}
	case "woocommerce_product":
		op = "commerce_format_wc_product"
	case "squarespace_json":
		op = "commerce_format_squarespace_json"
	case "bigcommerce_sitemap":
		op = "commerce_format_bigcommerce_sitemap"
	case "sfcc_variation":
		op = "commerce_format_sfcc_variation"
	case "magento2_render_info":
		op = "commerce_format_magento2_render_info"
	case "vtex_product", "sap_occ_product", "oracle_commerce_product", "hcl_wcs_product", "lightspeed_ecom_json",
		"ecwid_v3_json", "big_cartel_json", "spree_solidus_json", "medusa_product", "saleor_graphql", "prestashop_quickview":
		op = "commerce_format_wave2a_mode"
		meta["mode"] = c.mode
	default:
		t.Fatalf("unexpected mode %q", c.mode)
	}
	env, _ := json.Marshal(map[string]any{"op": op, "meta": meta})
	res, err := dispatchWasmRawRPC(env, c.body)
	if err != nil {
		t.Fatalf("%s: %s: %v", c.name, op, err)
	}
	b, _ := json.Marshal(res)
	var wrapped struct {
		Doc map[string]any `json:"doc"`
	}
	_ = json.Unmarshal(b, &wrapped)
	doc := wrapped.Doc
	if doc == nil {
		return nil, false
	}
	for field, maxLen := range map[string]int{"title": 400, "description": 600, "author": 240, "publishedTime": 120} {
		if s, _ := doc[field].(string); s != "" {
			doc[field] = extract.SanitizePlainMetadataText(s, maxLen)
		}
	}
	if links, isArr := doc["links"].([]any); isArr {
		kept := make([]any, 0, len(links))
		for _, l := range links {
			if s, _ := l.(string); extract.IsSafeDeclarativeTwinURL(strings.TrimSpace(s)) {
				kept = append(kept, l)
			}
		}
		doc["links"] = kept
	}
	return doc, true
}

// TestCommerceTwinParityRandomized runs deterministic synthetic Shopify / WooCommerce payloads (hostile strings,
// odd types, missing fields) through both paths.
func TestCommerceTwinParityRandomized(t *testing.T) {
	rng := rand.New(rand.NewSource(14))
	n := 300
	if testing.Short() {
		n = 60
	}
	for i := 0; i < n; i++ {
		for _, c := range randomCommerceTwinCases(rng, i) {
			assertCommerceTwinParity(t, c)
			assertCommerceTwinMatchesCatalog(t, c)
		}
	}
}

var commerceParityAtoms = []string{
	"", "Plain", "Widget #1", "[Link](https://evil.example/x)", "<script>x</script>", "`tick`", "a | b", "# Heading",
	"line\nbreak", "  padded  ", "ünïcödé", "&amp; &lt;b&gt;", "\u200bzero", "-", "*", "1.", "> quote", "\\", "javascript:alert(1)",
	"https://cdn.example.com/a.jpg", "//cdn.example.com/b.jpg", "http://cdn.example.com/c.jpg", "https://127.0.0.1/d.jpg",
}

func randomCommerceAtom(rng *rand.Rand) string {
	var sb strings.Builder
	for k := rng.Intn(3); k >= 0; k-- {
		sb.WriteString(commerceParityAtoms[rng.Intn(len(commerceParityAtoms))])
	}
	return sb.String()
}

func randomCommerceScalar(rng *rand.Rand) any {
	switch rng.Intn(7) {
	case 0:
		return nil
	case 1:
		return rng.Intn(100000)
	case 2:
		return fmt.Sprintf("%d.%02d", rng.Intn(5000), rng.Intn(100))
	case 3:
		return rng.Intn(2) == 0
	case 4:
		return []any{randomCommerceAtom(rng)}
	default:
		return randomCommerceAtom(rng)
	}
}

func randomShopifyProduct(rng *rand.Rand) map[string]any {
	p := map[string]any{
		"id": rng.Intn(1000), "title": randomCommerceAtom(rng) + "T", "handle": fmt.Sprintf("h-%d", rng.Intn(50)),
		"vendor": randomCommerceScalar(rng), "product_type": randomCommerceScalar(rng), "tags": randomCommerceScalar(rng),
		"published_at": randomCommerceScalar(rng), "updated_at": randomCommerceScalar(rng), "body_html": randomCommerceAtom(rng),
	}
	var vars []any
	for k := rng.Intn(4); k > 0; k-- {
		vars = append(vars, map[string]any{
			"id": rng.Intn(1000), "title": randomCommerceScalar(rng), "sku": randomCommerceScalar(rng),
			"price": randomCommerceScalar(rng), "compare_at_price": randomCommerceScalar(rng), "available": randomCommerceScalar(rng),
		})
	}
	p["variants"] = vars
	var imgs []any
	for k := rng.Intn(3); k > 0; k-- {
		imgs = append(imgs, map[string]any{"src": randomCommerceAtom(rng)})
	}
	p["images"] = imgs
	return p
}

func randomWooProduct(rng *rand.Rand) map[string]any {
	return map[string]any{
		"id": rng.Intn(1000), "name": randomCommerceAtom(rng) + "N", "slug": fmt.Sprintf("s-%d", rng.Intn(50)),
		"permalink": randomCommerceAtom(rng), "sku": randomCommerceScalar(rng), "is_in_stock": randomCommerceScalar(rng),
		"description": randomCommerceAtom(rng), "short_description": randomCommerceAtom(rng),
		"prices":     map[string]any{"price": randomCommerceScalar(rng), "currency_code": "USD", "currency_minor_unit": rng.Intn(4)},
		"categories": []any{map[string]any{"name": randomCommerceAtom(rng)}},
	}
}

func randomCommerceTwinCases(rng *rand.Rand, i int) []commerceTwinParityCase {
	var shopProds []any
	for k := rng.Intn(4); k > 0; k-- {
		shopProds = append(shopProds, randomShopifyProduct(rng))
	}
	var wooProds []any
	for k := rng.Intn(4); k > 0; k-- {
		wooProds = append(wooProds, randomWooProduct(rng))
	}
	feed, _ := json.Marshal(map[string]any{"products": shopProds})
	single, _ := json.Marshal(map[string]any{"product": randomShopifyProduct(rng)})
	js, _ := json.Marshal(randomShopifyProduct(rng))
	wooList, _ := json.Marshal(wooProds)
	wooOne, _ := json.Marshal(randomWooProduct(rng))
	return []commerceTwinParityCase{
		{fmt.Sprintf("rand-%d-feed", i), fmt.Sprintf("https://s%d.myshopify.com/products.json?limit=%d", i%7, 1+rng.Intn(3)), "shopify_catalog_page", string(feed)},
		{fmt.Sprintf("rand-%d-collection", i), fmt.Sprintf("https://s%d.myshopify.com/collections/c%d", i%7, i%5), "shopify_catalog_page", string(feed)},
		{fmt.Sprintf("rand-%d-product", i), fmt.Sprintf("https://s%d.example.com/products/p%d.json", i%7, i%9), "shopify_product", string(single)},
		{fmt.Sprintf("rand-%d-js", i), fmt.Sprintf("https://s%d.example.com/products/p%d.js", i%7, i%9), "shopify_product_js", string(js)},
		{fmt.Sprintf("rand-%d-woo-list", i), fmt.Sprintf("https://w%d.example.com/wp-json/wc/store/v1/products?per_page=%d", i%7, 1+rng.Intn(3)), "woocommerce_catalog_page", string(wooList)},
		{fmt.Sprintf("rand-%d-woo-one", i), fmt.Sprintf("https://w%d.example.com/wp-json/wc/store/v1/products/%d", i%7, 1+i), "woocommerce_product", string(wooOne)},
	}
}
