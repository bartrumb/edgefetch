package extract

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var b50Texts = []string{
	"", "  ", "Plain text", "a | b", "[label](https://example.org/x)", "# not a heading", "*star* _under_ `tick`", "Tom &amp; Jerry &lt;3", "line one\nline two", strings.Repeat("long words here ", 30),
	"{title}", "0", "12", "4.50", "1,234.50", "-5", "true", "default title", "Default", "12345678", "4006381333931", "InStock", "http://schema.org/Discontinued", "continue",
	"<p>A <b>bold</b> word</p>", "http://insecure.example.com/a.png", "//cdn.example.com/b.png", "https://example.com", "javascript:alert(1)", "2024-05-06T07:08:09Z",
}

// b50Sweep calls fn once for every value of v replaced by each stress value, once with the value removed, and for every
// list also with 0, 1 and 30 items.
func b50Sweep(v any, fn func()) {
	visit := func(get func() any, set func(any), remove func()) {
		old := get()
		b50Sweep(old, fn)
		for _, s := range b50Texts {
			set(s)
			fn()
		}
		for _, x := range []any{nil, 7.0, 0.0, 1234.5, -3.0, true, false, []any{}, map[string]any{}, []any{old}} {
			set(x)
			fn()
		}
		if list, ok := old.([]any); ok && len(list) > 0 {
			set(list[:1])
			fn()
			many := make([]any, 0, 70)
			for range 70 {
				many = append(many, cloneJSONValue(list[len(many)%len(list)]))
			}
			set(many)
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
		for k, x := range map[string]any{"error": "synthetic error", "status": 404.0, "success": false} {
			if _, has := t[k]; !has {
				t[k] = x
				fn()
				delete(t, k)
			}
		}
	case []any:
		for i := range t {
			visit(func() any { return t[i] }, func(x any) { t[i] = x }, nil)
		}
	}
}

func b50Product(data any) map[string]any {
	root, _ := data.(map[string]any)
	prod, _ := root["product"].(map[string]any)
	return prod
}

// b50Defect tells whether a lost fact was wrong in the Go of every shop: text that is no date, a negative price, and
// dollars on a page that names no currency.
func b50Defect(lost string, legacy *DeclarativePostFetchResult) bool {
	v := b50LostValue.FindStringSubmatch(lost)
	if v == nil {
		return false
	}
	what, _, _ := strings.Cut(lost, ": Go ")
	switch {
	case what == "published" || strings.HasSuffix(what, ".publishedAt") || strings.HasSuffix(what, ".updatedAt"):
		return !b50Date.MatchString(v[1])
	case strings.HasSuffix(what, ".price"):
		return strings.HasPrefix(v[1], "-")
	case what == "text" && strings.HasPrefix(v[1], "- Price: "):
		variants, _ := json.Marshal(legacy.Records[0]["variants"])
		return strings.Contains(v[1], " -") && strings.Contains(string(variants), `"price":-`) || strings.Contains(v[1], "USD") && strings.Contains(string(variants), `"currency":null`)
	}
	return false
}

// b50Case is one page shape of one legacy mode: wrap puts the JSON seed into the page.
type b50Case struct {
	name, mode, adapter, url string
	seed                     string
	wrap                     func(json string) string
	fix                      func(legacy *DeclarativePostFetchResult) // takes a known defect out of the Go result
	allow                    func(lost string, data any, legacy *DeclarativePostFetchResult) bool
	unordered                bool // the Go printed the records in random map order
}

func b50SortRecords(r *DeclarativePostFetchResult) {
	r.Records = slices.Clone(r.Records)
	key := func(m map[string]any) string { return b50Plain(fmt.Sprint(m["type"], m["title"], m["price"])) }
	slices.SortStableFunc(r.Records, func(a, b map[string]any) int { return strings.Compare(key(a), key(b)) })
}

func b50Run(t *testing.T, c b50Case, label string, data any) bool {
	t.Helper()
	raw, _ := json.Marshal(data)
	page := c.wrap(string(raw))
	legacy := b50Frozen(c.mode, page, c.url)
	spec := ApplyAdapterDSLV2HTML(c.adapter, page, c.url)
	if legacy == nil {
		// The specs also read a name that is a number or a list.
		if spec != nil && !b50OddName.MatchString(spec.Title) && (c.allow == nil || !c.allow("only the spec accepts: ", data, nil)) && !strings.Contains(string(raw), `":["Desk Lamp"]`) {
			t.Errorf("%s %s: only the spec accepts: Go \"\", spec %q\n%s\n--- data\n%s", c.name, label, spec.Title, spec.Markdown, raw)
		}
		return false
	}
	if spec != nil && b50Odd(spec, raw) {
		return true
	}
	if c.fix != nil {
		c.fix(legacy)
	}
	if c.unordered && spec != nil {
		b50SortRecords(legacy)
		b50SortRecords(spec)
	}
	lost := b50Lost(legacy, spec)
	lost = slices.DeleteFunc(lost, func(l string) bool { return b50Defect(l, legacy) || c.allow != nil && c.allow(l, data, legacy) })
	if len(lost) > 0 {
		got := ""
		if spec != nil {
			got = spec.Markdown
		}
		t.Errorf("%s %s\n%s\n--- Go\n%s\n--- spec\n%s\n--- data\n%s", c.name, label, strings.Join(lost, "\n"), legacy.Markdown, got, raw)
	}
	return true
}

func b50RunAll(t *testing.T, cases []b50Case, trials int) {
	for seed, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var data any
			if err := json.Unmarshal([]byte(c.seed), &data); err != nil {
				t.Fatal(err)
			}
			if !b50Run(t, c, "seed", data) {
				t.Error("the seed must give a card")
			}
			n, failed := 0, 0
			b50Sweep(data, func() {
				if n++; failed < b50MaxFailures {
					before := t.Failed()
					b50Run(t, c, fmt.Sprintf("sweep %d", n), data)
					if t.Failed() && !before || t.Failed() {
						failed++
					}
				}
			})
			if t.Failed() {
				return
			}
			rng := rand.New(rand.NewSource(int64(5050 + seed)))
			cards := 0
			for i := range trials {
				mutated := cloneJSONValue(data)
				for range 1 + rng.Intn(3) {
					mutated = diffFuzzMutateJSON(rng, mutated, 0)
				}
				if b50Run(t, c, fmt.Sprintf("trial %d", i), mutated) {
					cards++
				}
				if t.Failed() {
					return
				}
			}
			if cards < trials/5 {
				t.Errorf("only %d of %d pages gave a card", cards, trials)
			}
		})
	}
}

var (
	b50OddName    = regexp.MustCompile(`^-?[0-9.]+$`)
	b50ListedName = regexp.MustCompile(`"(?:name|sku)":\["`)
)

// b50Odd finds pages where only the spec reads a name that is a number, or a name or SKU in a list.
func b50Odd(spec *DeclarativePostFetchResult, raw []byte) bool {
	return b50OddName.MatchString(spec.Title) || b50ListedName.Match(raw)
}

const b50MaxFailures = 6

const (
	b50ShopifyURL  = "https://shop.example.com/products/desk-lamp?variant=1"
	b50ShopifyHead = `<!doctype html><html><head><title>Desk Lamp</title><link rel="preconnect" href="https://cdn.shopify.com">`
	b50ShopifyCur  = `<script>Shopify.currency = {"active":"EUR","rate":"1.0"};</script>`
	b50ShopifyJSON = `{"id":777,"title":"Desk Lamp & Co","handle":"desk-lamp","description":"<p>A <b>warm</b> lamp</p><ul><li>one</li></ul>","published_at":"2024-01-02T03:04:05-05:00","vendor":"Lumo","type":"Lamps","tags":["a_b","new"],"price":4950,"images":["//cdn.shopify.com/s/files/1/a.jpg?v=1"],"options":["Size"],"variants":[{"id":1,"title":"S","sku":"AB_12|x","price":4950,"compare_at_price":6000,"available":true,"options":["S"],"barcode":"12345678","inventory_policy":"continue","inventory_quantity":-2},{"id":2,"title":"Default Title","option1":"M","sku":"","price":1250,"available":false,"grams":12.6,"featured_image":{"src":"https://cdn.shopify.com/s/files/1/b.jpg"}}]}`
	b50ShopifyFeed = `{"product":{"id":777,"title":"Desk Lamp","body_html":"<p>Warm</p>","handle":"desk-lamp","vendor":"Lumo","product_type":"Lamps","tags":"a_b, new, x","updated_at":"2024-01-02T03:04:05-05:00","options":[{"name":"Size","values":["S","M"]},{"name":"Title","values":["Default Title"]}],"images":[{"id":5,"src":"https://cdn.shopify.com/s/files/1/a.jpg","variant_ids":[2]},{"id":6,"src":"https://cdn.shopify.com/s/files/1/c.jpg","variant_ids":[]}],"variants":[{"id":1,"title":"S","sku":"A1","price":"49.50","compare_at_price":"","image_id":6,"option1":"S"},{"id":2,"title":"M","sku":"A2","price":"1,250.00","compare_at_price":"1300.00","option1":"M","inventory_quantity":3}]}}`
	b50ShopifyMeta = `{"product":{"id":9,"vendor":"Lumo","type":"Lamps","variants":[{"id":1,"price":1200,"name":"Desk Lamp - S","public_title":"S","sku":"v1"},{"id":2,"price":1300,"name":"Desk Lamp - M","public_title":"M","sku":"v2"}]},"page":{"pageType":"product"}}`
	b50ShopifyLD   = `[{"@type":"WebPage","name":"x"},{"@type":"Product","name":"Desk Lamp","sku":"L_1","productID":"88","category":"Lamps","image":["https://cdn.shopify.com/z.jpg"],"brand":{"name":"Lumo"},"description":"A <i>lamp</i>","releaseDate":"2024-01-02","offers":[{"@type":"Offer","sku":"v1","name":"S","price":"12.00","priceCurrency":"EUR","availability":"http://schema.org/InStock"},{"sku":"v2","gtin13":"4006381333931","price":13,"availability":"http://schema.org/PreOrder"}]}]`
	b50ShopifyGrp  = `{"@type":"ProductGroup","name":"Desk Lamp","brand":"Lumo","hasVariant":[{"@type":"Product","@id":"#v1","name":"Desk Lamp - S","sku":"v1","image":"https://cdn.shopify.com/z.jpg","offers":{"price":"1,200.00","priceCurrency":"usd","availability":"SoldOut"}},{"sku":"v2","name":"Desk Lamp","offers":[{"lowPrice":13,"availability":"OnlineOnly"}]}]}`
)

var b50Date = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}`)

// b50OddCell matches table rows with an availability that is no text, a negative price, or a name that is a number.
var b50OddCell = regexp.MustCompile(`^"\| long words|\| (?:-?[0-9.]+|true|false|long words[^|]*) \|"|\| [A-Z]{3} -[0-9.]+ \||(?:EUR |\$)(?:12\.35|0\.43) \|`)

var b50EmptyOffer = regexp.MustCompile(`\| Status \|\n(?:.*\n)+?\| [^|]+ \| - \| - \| - \|`)

var b50LostValue = regexp.MustCompile(`: Go "(.*?)", spec "(.*)"$`)

func b50ShopifyCases() []b50Case {
	script := func(head, open, tail string) func(string) string {
		return func(j string) string {
			return b50ShopifyHead + head + `</head><body><div data-product-id="4">x</div>` + open + strings.ReplaceAll(j, "</", `<\/`) + tail + `</script></body></html>`
		}
	}
	// The Go printed the product title in place of the option, and cut a title at its first " - ".
	unnamed := func(legacy *DeclarativePostFetchResult) {
		legacy.Markdown = strings.ReplaceAll(legacy.Markdown, "\n| "+strings.ReplaceAll(sliceRunesMax(legacy.Records[0]["title"].(string), 240), "|", `\|`)+" |", "\n| - |")
	}
	// Each rule is a defect of the Go that the changelog lists.
	allow := func(lost string, data any, legacy *DeclarativePostFetchResult) bool {
		what, rest, _ := strings.Cut(lost, ": Go ")
		v := b50LostValue.FindStringSubmatch(lost)
		switch {
		case legacy == nil:
			return b50Product(data)["variants"] != nil && b50Product(data)["id"] == nil // analytics data without a product id
		case b50EmptyOffer.MatchString(legacy.Markdown) && (strings.HasSuffix(what, ".variants") || what == "text" || what == "table row"):
			return true // an offer that says nothing
		case strings.Contains(rest, "link"), strings.Contains(rest, "8203"), strings.HasSuffix(what, "productId") && strings.HasPrefix(v[1], "long words"):
			return true // script URLs in link text, and an id of 480 characters
		case what == "link" || what == "records[0].url":
			return v[1] == "https://shop.example.com" && strings.Contains(v[2], "/products/desk-lamp") // no handle: the page's own address
		case strings.HasSuffix(what, "Id"):
			return v[1] == "true" || v[1] == "false" || strings.HasSuffix(what, "variantId") && len(v[1]) <= 2 // the Go invented an id from the row number
		case what == "table row" && b50OddCell.MatchString(rest):
			return true
		case what == "table row" && (strings.Contains(rest, "| USD ") || strings.Contains(rest, "| $")):
			return legacy.Records[0]["variants"].([]map[string]any)[0]["currency"] == nil || strings.Contains(rest, "| USD -") // a price without a currency is no dollar price
		case strings.HasSuffix(what, ".price") || strings.HasSuffix(what, ".compareAt"):
			return v[1] == "12.35" || v[1] == "0.43" // a decimal amount divided by 100
		case what == "title" || what == "records[0].title":
			return strings.HasPrefix(v[2], v[1]+" - ")
		case strings.HasSuffix(what, ".tags[0]"):
			return strings.HasPrefix(v[2], v[1]) // cut at 120 characters
		}
		return false
	}
	return []b50Case{
		{"theme product", "shopify_html", "shopify", b50ShopifyURL, b50ShopifyJSON, script(b50ShopifyCur, `<script type="application/json" data-product-json>`, ""), nil, allow, false},
		{"feed product", "shopify_html", "shopify", b50ShopifyURL, b50ShopifyFeed, script(`<meta property="og:price:currency" content="usd">`, `<script type="application/json" id="ProductJson-template">`, ""), nil, allow, false},
		{"analytics product", "shopify_html", "shopify", b50ShopifyURL, b50ShopifyMeta, script(b50ShopifyCur, `<script>var meta = `, ";\nfor (var attr in meta) {}"), unnamed, allow, false},
		{"schema offers", "shopify_html", "shopify", b50ShopifyURL, b50ShopifyLD, script(b50ShopifyCur, `<script type="application/ld+json">`, ""), nil, allow, false},
		{"schema variants", "shopify_html", "batavus", b50ShopifyURL, b50ShopifyGrp, script("", `<script type="application/ld+json">`, ""), nil, allow, false},
	}
}

func TestDSLV2Batch50ShopifyParity(t *testing.T) { b50RunAll(t, b50ShopifyCases(), 1500) }

const (
	b50WooURL = "https://woo.example.com/product/desk-lamp/?ref=1"
	b50WooLD  = `{"@graph":[{"@type":"BreadcrumbList","itemListElement":[]},{"@type":"Product","name":"Desk Lamp","sku":"WC_1","description":"<p>A <b>warm</b> lamp</p>","image":["https://woo.example.com/a.jpg"],"releaseDate":"2024-01-02","dateModified":"2024-02-02T01:02:03Z","offers":[{"@type":"Offer","price":"12.50","priceCurrency":"EUR","availability":"http://schema.org/InStock"}]}]}`
)

func b50WooCases() []b50Case {
	page := func(body string) func(string) string {
		return func(j string) string {
			return `<html><head><title>Desk Lamp - Shop</title><meta name="description" content="x"><link href="/wp-content/plugins/woocommerce/a.css"><script type="application/ld+json">` + strings.ReplaceAll(j, "</", `<\/`) + `</script></head><body class="product single-product woocommerce">` + body + `</body></html>`
		}
	}
	return []b50Case{
		{"schema only", "woocommerce_html", "woocommerce", b50WooURL, b50WooLD, page(""), nil, nil, false},
		{"schema and page", "woocommerce_html", "woocommerce", "https://woo.example.com/lamps/desk-lamp", b50WooLD, page(`<h1 class="product_title entry-title">Page <i>Lamp</i></h1><span class="sku">P-1</span>`), nil, nil, false},
	}
}

func TestDSLV2Batch50WooCommerceParity(t *testing.T) { b50RunAll(t, b50WooCases(), 1500) }
