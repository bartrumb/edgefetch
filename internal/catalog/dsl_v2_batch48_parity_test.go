package catalog

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"maps"
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

type b48Shop struct {
	id, head, url string
}

// b48Shops holds one platform marker per storefront; every marker is followed by the same product seeds.
var b48Shops = []b48Shop{
	{"vtex", `<link rel="preconnect" href="https://shop.vtexassets.com">`, "https://shop.example.com/desk-lamp/p"},
	{"sap-commerce-occ", `<meta name="occ-backend-base-url" content="https://api.example.com">`, "https://shop.example.com/desk-lamp/p/8812"},
	{"oracle-commerce", `<script src="/ccstoreui/v1/app.js"></script>`, "https://shop.example.com/desk-lamp/8812"},
	{"hcl-websphere-commerce", `<link rel="stylesheet" href="/wcsstore/site.css">`, "https://shop.example.com/desk-lamp-8812"},
	{"lightspeed-ecom", `<link rel="stylesheet" href="https://cdn.shoplightspeed.com/site.css">`, "https://shop.example.com/desk-lamp.html"},
	{"smartetailing", `<link rel="stylesheet" href="https://www.sefiles.net/site.css">`, "https://shop.example.com/product/desk-lamp-8812.htm"},
	{"big-cartel", `<meta name="generator" content="Big Cartel">`, "https://shop.example.com/product/desk-lamp"},
	{"spree-solidus", `<script>window.spree_ready = 1</script>`, "https://shop.example.com/products/desk-lamp"},
	{"saleor", `<link rel="preconnect" href="https://shop.saleor.cloud">`, "https://shop.example.com/products/desk-lamp"},
	{"ecwid", `<script src="https://app.ecwid.com/script.js?1"></script>`, "https://shop.example.com/Desk-Lamp-p8812"},
}

var b48LDSeeds = []string{
	`{"@context":"https://schema.org","@type":"Product","name":"Desk Lamp","sku":"L-8812","gtin13":"4006381333931","brand":{"@type":"Brand","name":"Lumo"},"description":"A warm desk lamp.","image":"https://cdn.example.com/lamp.png","offers":{"@type":"Offer","price":"49.50","priceCurrency":"EUR","availability":"https://schema.org/InStock"}}`,
	`[{"@type":"WebPage","name":"x"},{"@type":["Thing","Product"],"name":"Desk Lamp","brand":"Lumo","description":"<p>A <b>warm</b> lamp.</p><ul><li>one</li><li>two</li></ul>","offers":[{"@type":"Offer","sku":"a","price":0,"availability":"OutOfStock"},{"@type":"Offer","sku":"b","price":39.9,"priceCurrency":"usd","gtin12":"601479130405","availability":"http://schema.org/InStock"}]}]`,
	`{"@graph":[{"@type":"ProductGroup","name":"Desk Lamp","hasVariant":[{"@type":"Product","sku":"v1","offers":{"price":"12,50 €","availability":"SoldOut"}},{"@type":"Product","sku":"v2","offers":[{"price":"1.299,00","priceCurrency":"EUR"}]}]}]}`,
	`{"@type":"Product","name":"Desk Lamp","offers":{"@type":"AggregateOffer","lowPrice":"10","highPrice":"20","priceCurrency":"GBP","offers":[{"price":"US$ 1,299.95","availability":"PreOrder"}]}}`,
	`{"@type":"Product","name":"Desk Lamp","offers":{"@type":"AggregateOffer","lowPrice":10.5,"priceCurrency":"GBP"}}`,
}

const b48Microdata = `<div itemscope itemtype="http://schema.org/Product"><h1 itemprop="name">§Desk Lamp§</h1><meta itemprop="sku" content="§L-8812§"><meta itemprop="gtin13" content="§4006381333931§"><div itemprop="description">§A warm desk lamp.§</div>
<span itemprop="brand" itemscope itemtype="http://schema.org/Brand"><b itemprop="name">§Lumo§</b></span><img itemprop="image" src="§https://cdn.example.com/lamp.png§">
<div itemprop="offers" itemscope itemtype="http://schema.org/Offer"><meta itemprop="priceCurrency" content="§EUR§"><span itemprop="price" content="§49.50§">x</span><link itemprop="availability" href="http://schema.org/InStock"></div></div>`

var b48Texts = []string{
	"", "  ", "Plain text", "a | b", "[label](https://example.org/x)", "# not a heading", "*star* _under_ `tick`", "Tom &amp; Jerry &lt;3", "line one\nline two", strings.Repeat("long words here ", 30),
	"{name}", "0", "12", "4.50", "1,234.50", "1.234,50", "12,5", "1,234", "$ 19.99", "19.99 USD", "£5", "free", "true", "12345678", "400638133393", "40063813339311", "InStock", "http://schema.org/Discontinued",
	"http://insecure.example.com/a.png", "//cdn.example.com/b.png",
}

func b48Page(shop b48Shop, ld, body string) string {
	script := ""
	if ld != "" {
		script = `<script type="application/ld+json">` + ld + `</script>`
	}
	return `<!doctype html><html><head><title>Desk Lamp | Shop</title><meta property="og:title" content="Desk Lamp"><meta name="description" content="Shop page text.">` + shop.head + script + `</head><body>` + body + `</body></html>`
}

func b48LegacyRun(id, page, pageURL string) *PostFetchSiteResult {
	if slices.ContainsFunc(b50Shops, func(s b48Shop) bool { return s.id == id }) {
		return b50ExtractWave2bCommerceHTML(pageURL, page, "", id)
	}
	if slices.ContainsFunc(b52Shops, func(s b48Shop) bool { return s.id == id }) {
		return b52Legacy(id, page, pageURL)
	}
	switch id {
	case "big-cartel", "spree-solidus", "saleor", "ecwid":
		if hasPrimaryShopifyOrWooMarkersWave2b(page) {
			return nil
		}
	}
	switch id {
	case "smartetailing":
		return b48LegacyExtractSmartEtailingHTML(pageURL, page, "", id)
	case "big-cartel":
		return b48LegacyExtractBigCartelHTML(pageURL, page, page)
	case "spree-solidus":
		return b48LegacyExtractSpreeSolidusHTML(pageURL, page, page)
	case "saleor":
		return b48LegacyExtractSaleorHTML(pageURL, page, page)
	case "ecwid":
		return b48LegacyExtractEcwidHTML(pageURL, page, page)
	}
	return b48LegacyExtractWave2aCommerceHTML(pageURL, page, "", id)
}

// b48AddedBullets are the facts the Go never printed.
var b48AddedBullets = []string{"Availability", "Category", "MPN", "Color", "Material", "Rating"}

// b48Text renders a result for comparison. Data that only the spec has is removed from its side: the added bullets and
// tables, every image after the first, and each field the Go left empty although the page has it.
func b48Text(res, legacy *extract.DeclarativePostFetchResult) string {
	if res == nil {
		return ""
	}
	md := res.Markdown
	for _, h := range []string{"Variants", "Specifications", "Part Numbers"} {
		if at := strings.Index(md, "\n\n## "+h+"\n\n"); at >= 0 && !strings.Contains(legacy.Markdown, "## "+h) {
			rest := md[at+4:]
			if next := strings.Index(rest, "\n\n## "); next >= 0 {
				md = md[:at] + rest[next:]
			} else {
				md = md[:at]
			}
		}
	}
	lines := strings.Split(md, "\n")
	lines = slices.DeleteFunc(lines, func(l string) bool {
		for _, b := range b48AddedBullets {
			if strings.HasPrefix(l, "- **"+b+"**: ") {
				return true
			}
		}
		for _, b := range []string{"- **SKU**: ", "- **Price**: "} {
			if strings.HasPrefix(l, b) && !strings.Contains(legacy.Markdown, b) {
				return true
			}
		}
		return l == ""
	})
	links := res.Links
	recs := make([]map[string]any, 0, len(res.Records))
	for i, r := range res.Records {
		rec := maps.Clone(r)
		rec["productType"] = nil
		if imgs, ok := rec["images"].([]any); ok && len(imgs) > 1 {
			rec["images"] = imgs[:1]
		}
		if i < len(legacy.Records) {
			if legacy.Records[i]["images"] == nil {
				rec["images"] = nil
			}
			if vs, ok := rec["variants"].([]any); ok && len(vs) == 1 {
				v := maps.Clone(vs[0].(map[string]any))
				lv := legacy.Records[i]["variants"].([]any)[0].(map[string]any)
				for _, k := range []string{"available", "sku", "price", "currency"} {
					// Stock the Go left unknown may only be filled in from what the page says, which the Markdown then shows.
					if lv[k] == nil && (k != "available" || strings.Contains(res.Markdown, "- **Availability**: ")) {
						v[k] = nil
					}
				}
				if v["price"] == nil {
					v["currency"] = nil // a currency without a price says nothing
				}
				if lv["sku"] == nil { // the Go did not read the SKU of a product's only offer
					v["variantId"], rec["handle"], rec["productId"] = lv["variantId"], legacy.Records[i]["handle"], legacy.Records[i]["productId"]
				}
				rec["variants"] = []any{v}
			}
		}
		recs = append(recs, rec)
	}
	if len(links) > len(legacy.Links) {
		links = links[:len(legacy.Links)]
	}
	raw, err := json.MarshalIndent(recs, "", " ")
	if err != nil {
		return err.Error()
	}
	return b48Plain(fmt.Sprintf("title %s\ndescription %s\nauthor %s\nlinks %q\n%s\n%s", res.Title, res.Description, res.Author, links, strings.Join(lines, "\n"), raw))
}

// b48Plain undoes escaping. The Go escaped some fields once and others twice; the shared emitter escapes each once.
func b48Plain(s string) string {
	s = strings.ReplaceAll(s, `\u0026`, "&")
	for range 4 {
		s = stdhtml.UnescapeString(s)
	}
	s = strings.NewReplacer(`\`, "", "\u00a0", " ", "`", "").Replace(s)
	return strings.ReplaceAll(s, "] (", "](")
}

func b48Compare(t *testing.T, shop b48Shop, label, page string) bool {
	t.Helper()
	page = strings.ReplaceAll(page, "§", "")
	legacy := postFetchResultToExtract(b48LegacyRun(shop.id, page, shop.url))
	if legacy == nil {
		legacy = &extract.DeclarativePostFetchResult{}
		if res := extract.ApplyAdapterDSLV2HTML(shop.id, page, shop.url); res != nil && !strings.Contains(label, "= nameless") {
			t.Errorf("%s %s: only the spec accepts the page\n%s", shop.id, label, page)
		}
		return false
	}
	spec := extract.ApplyAdapterDSLV2HTML(shop.id, page, shop.url)
	if spec != nil && strings.Contains(legacy.Markdown, "**GTIN**") && !strings.Contains(spec.Markdown, "**GTIN**") &&
		(strings.Contains(spec.Markdown, "## Variants") || !strings.Contains(legacy.Markdown, "**Price**") || strings.Contains(spec.Markdown, "**SKU**: `12345678`")) {
		// The Go could print the GTIN of one offer with the price of another, and an article number repeated as GTIN-8.
		legacy.Markdown = regexp.MustCompile(`(?m)^- \*\*GTIN.*\n?`).ReplaceAllString(legacy.Markdown, "")
		delete(legacy.Records[0]["variants"].([]any)[0].(map[string]any), "barcode")
	}
	want, got := b48Text(legacy, legacy), b48Text(spec, legacy)
	if want != got {
		t.Errorf("%s %s: output differs\n--- Go\n%s\n--- spec\n%s\n--- page\n%s", shop.id, label, want, got, page)
	}
	return true
}

// b48SweepJSON calls fn once for every value of v replaced by each stress value, and once with the value removed.
func b48SweepJSON(v any, fn func()) {
	visit := func(get func() any, set func(any), remove func()) {
		old := get()
		b48SweepJSON(old, fn)
		for _, s := range b48Texts {
			set(s)
			fn()
		}
		for _, x := range []any{nil, 7.0, 0.0, 1234.5, -3.0, []any{}, map[string]any{}} {
			set(x)
			fn()
		}
		if remove != nil {
			remove()
			fn()
		}
		set(old)
	}
	switch t := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(t)) {
			visit(func() any { return t[k] }, func(x any) { t[k] = x }, func() { delete(t, k) })
		}
	case []any:
		for i := range t {
			visit(func() any { return t[i] }, func(x any) { t[i] = x }, nil)
		}
	}
}

// b48SlotLabel marks the Microdata products without a name: the Go refused them, the spec takes the page heading.
func b48SlotLabel(slot, x string) string {
	if slot == "Desk Lamp" && strings.TrimSpace(x) == "" {
		return "nameless"
	}
	return fmt.Sprintf("%.30q", x)
}

func TestDSLV2Batch48CommerceSweep(t *testing.T) { b48Sweep(t, b48Shops) }

func b48Sweep(t *testing.T, shops []b48Shop) {
	t.Helper()
	for i, shop := range shops {
		t.Run(shop.id, func(t *testing.T) {
			n := 0
			for j, seed := range b48LDSeeds {
				if !b48Compare(t, shop, fmt.Sprintf("seed %d", j), b48Page(shop, seed, "")) {
					t.Errorf("seed %d must be a product", j)
				}
				var ld any
				if err := json.Unmarshal([]byte(seed), &ld); err != nil {
					t.Fatal(err)
				}
				// The specs share one template, so each shop takes its part of the sweep.
				b48SweepJSON(ld, func() {
					if n++; n%len(shops) != i || t.Failed() {
						return
					}
					raw, _ := json.Marshal(ld)
					b48Compare(t, shop, fmt.Sprintf("seed %d sweep %d", j, n), b48Page(shop, string(raw), ""))
				})
			}
			pieces := strings.Split(b48Microdata, "§")
			for k := 1; k < len(pieces); k += 2 {
				for _, x := range b48Texts {
					if pieces[k] == "49.50" && x == "0" {
						continue // the Go printed a price of 0 from JSON-LD but not from Microdata
					}
					p := slices.Clone(pieces)
					p[k] = strings.ReplaceAll(x, `"`, "&quot;")
					b48Compare(t, shop, fmt.Sprintf("microdata slot %q = %s", pieces[k], b48SlotLabel(pieces[k], x)), b48Page(shop, "", strings.Join(p, "")))
				}
			}
		})
	}
}

func TestDSLV2Batch48CommerceParity(t *testing.T) { b48Parity(t, b48Shops) }

func b48Parity(t *testing.T, shops []b48Shop) {
	t.Helper()
	for i, shop := range shops {
		t.Run(shop.id, func(t *testing.T) {
			rng := rand.New(rand.NewSource(int64(4800 + i)))
			cards, trials := 0, 1500
			for n := range trials {
				var ld any
				_ = json.Unmarshal([]byte(b48LDSeeds[n%len(b48LDSeeds)]), &ld)
				var pages []string
				for range 1 + rng.Intn(4) {
					total := 0
					b48SweepJSON(ld, func() { total++ })
					if total == 0 {
						break
					}
					at, k := rng.Intn(total), 0
					b48SweepJSON(ld, func() {
						if k == at {
							raw, _ := json.Marshal(ld)
							pages = append(pages, string(raw))
						}
						k++
					})
					_ = json.Unmarshal([]byte(pages[len(pages)-1]), &ld)
				}
				if b48Compare(t, shop, fmt.Sprintf("trial %d", n), b48Page(shop, pages[len(pages)-1], "")) {
					cards++
				}
				if t.Failed() {
					return
				}
			}
			if cards < trials/4 {
				t.Errorf("only %d of %d pages produced a product", cards, trials)
			}
		})
	}
}

// Pages that are no product page of the shop: other platforms, listings, refusals and soft errors.
func TestDSLV2Batch48CommerceShells(t *testing.T) { b48Shells(t, b48Shops) }

func b48Shells(t *testing.T, shops []b48Shop) {
	t.Helper()
	other := []b48Shop{
		{"shopify", `<script src="https://cdn.shopify.com/s/a.js"></script>`, ""},
		{"woo", `<link rel="stylesheet" href="/wp-content/plugins/woocommerce/a.css">`, ""},
		{"none", "", ""},
	}
	for _, shop := range shops {
		for _, o := range append(slices.Clone(b48Shops), other...) {
			both := shop
			both.head = o.head
			b48Compare(t, both, "marker of "+o.id, b48Page(both, b48LDSeeds[0], ""))
			both.head = shop.head + o.head
			b48Compare(t, both, "marker also of "+o.id, b48Page(both, b48LDSeeds[0], ""))
		}
		for name, page := range map[string]string{
			"no product":   b48Page(shop, "", "<h1>Our story</h1><p>We make lamps.</p>"),
			"listing":      b48Page(shop, `{"@type":"ItemList","itemListElement":[{"@type":"ListItem","url":"/a"}]}`, "<h1>Lamps</h1>"),
			"broken state": b48Page(shop, `{"@type":"Product","name":`, ""),
			"empty":        "",
			"empty mount":  `<html><head><title>Loading</title>` + shop.head + `</head><body><div id="root"></div></body></html>`,
		} {
			b48Compare(t, shop, name, page)
			if res := extract.ApplyAdapterDSLV2HTML(shop.id, page, shop.url); res != nil {
				t.Errorf("%s %s: accepted\n%s", shop.id, name, res.Markdown)
			}
		}
		for name, page := range map[string]string{
			"not found": `<html><head><title>404 Not Found</title>` + shop.head + `</head><body><h1>Not Found</h1></body></html>`,
			"challenge": `<html><head><title>Just a moment...</title>` + shop.head + `</head><body><div class="challenge-platform">Enable JavaScript</div></body></html>`,
		} {
			if res := extract.ApplyAdapterDSLV2HTML(shop.id, page, shop.url); res != nil {
				t.Errorf("%s %s: accepted\n%s", shop.id, name, res.Markdown)
			}
		}
	}
}
