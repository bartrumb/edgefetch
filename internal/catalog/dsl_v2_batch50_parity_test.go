package catalog

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// b50Shops are the storefronts of batch 50 that read the Schema.org product in the way of batch 48.
var b50Shops = []b48Shop{
	{"square-online", `<!--square-online-featureflags-->`, "https://shop.example.com/product/desk-lamp/92"},
	{"wix-stores", `<script type="application/json" id="wix-viewer-model">{"app":"wixstores"}</script>`, "https://shop.example.com/product-page/desk-lamp"},
	{"medusa", `<meta name="generator" content="medusajs">`, "https://shop.example.com/products/desk-lamp"},
	{"prestashop", `<meta name="generator" content="PrestaShop">`, "https://shop.example.com/lamps/12-desk-lamp.html"},
}

func TestDSLV2Batch50CommerceSweep(t *testing.T)  { b48Sweep(t, b50Shops) }
func TestDSLV2Batch50CommerceParity(t *testing.T) { b48Parity(t, b50Shops) }
func TestDSLV2Batch50CommerceShells(t *testing.T) { b48Shells(t, b50Shops) }

// b50Sweep is b48SweepJSON plus booleans, lists of 1 and 70 items, and error keys.
func b50Sweep(v any, fn func()) {
	visit := func(get func() any, set func(any), remove func()) {
		old := get()
		b50Sweep(old, fn)
		for _, s := range append(slices.Clone(b48Texts), "javascript:alert(1)", "<p>A <b>bold</b> word</p>", "https://example.com") {
			set(s)
			fn()
		}
		for _, x := range []any{nil, 7.0, 0.0, 1234.5, -3.0, true, false, []any{}, map[string]any{}} {
			set(x)
			fn()
		}
		if list, ok := old.([]any); ok && len(list) > 0 {
			set(list[:1])
			fn()
			many := make([]any, 0, 70)
			for range 70 {
				many = append(many, list[len(many)%len(list)])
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
		for k, x := range map[string]any{"error": "synthetic error", "status": 404.0} {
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

// b50Case is one page shape: page puts the JSON seed into the page. allow tells whether a lost fact was a defect.
type b50Case struct {
	name, adapter, url, seed string
	page                     func(json string) string
	allow                    func(lost, seed string) bool
}

func b50Legacy(adapter, page, pageURL string) *extract.DeclarativePostFetchResult {
	switch adapter {
	case "headless-commerce", "legacy-cart", "sfcc-demandware":
		return postFetchResultToExtract(b52Legacy(adapter, page, pageURL))
	case "squarespace-commerce":
		return postFetchResultToExtract(b50ExtractSquarespaceCommerceHTML(pageURL, page, "", adapter))
	}
	return postFetchResultToExtract(b50ExtractWave2bCommerceHTML(pageURL, page, "", adapter))
}

var b50MoreNames = regexp.MustCompile(`"name":(?:\[|-?[0-9])`)

func b50Run(t *testing.T, c b50Case, label string, data any) bool {
	t.Helper()
	raw, _ := json.Marshal(data)
	page := c.page(string(raw))
	legacy := b50Legacy(c.adapter, page, c.url)
	spec := extract.ApplyAdapterDSLV2HTML(c.adapter, page, c.url)
	allow := func(lost string) bool {
		return b50TrueAsText.MatchString(lost) || strings.HasPrefix(lost, `link: Go "https://example.com"`) || b50Odd(lost, string(raw)) || c.allow != nil && c.allow(lost, string(raw))
	}
	if legacy == nil {
		if spec != nil && !b50MoreNames.Match(raw) && !allow("only the spec accepts") {
			t.Errorf("%s %s: only the spec accepts\n%s\n--- data\n%s", c.name, label, spec.Markdown, raw)
		}
		return false
	}
	if legacy.Title == "true" || legacy.Title == "false" {
		return true // no name
	}
	if lost := slices.DeleteFunc(b50Lost(legacy, spec), allow); len(lost) > 0 {
		got := ""
		if spec != nil {
			got = spec.Markdown
		}
		t.Errorf("%s %s\n%s\n--- Go\n%s\n--- spec\n%s\n--- data\n%s", c.name, label, strings.Join(lost, "\n"), legacy.Markdown, got, raw)
	}
	return true
}

func b50RunAll(t *testing.T, cases []b50Case, trials int) {
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var data any
			if err := json.Unmarshal([]byte(c.seed), &data); err != nil {
				t.Fatal(err)
			}
			if !b50Run(t, c, "seed", data) {
				t.Error("the seed must give a card")
			}
			n := 0
			b50Sweep(data, func() {
				if n++; !t.Failed() {
					b50Run(t, c, fmt.Sprintf("sweep %d", n), data)
				}
			})
			rng := rand.New(rand.NewSource(int64(5000 + i)))
			cards := 0
			for trial := range trials {
				mutated := data
				for range 1 + rng.Intn(3) {
					total, k := 0, 0
					b50Sweep(mutated, func() { total++ })
					if total == 0 {
						break
					}
					at := rng.Intn(total)
					var raw []byte
					b50Sweep(mutated, func() {
						if k == at {
							raw, _ = json.Marshal(mutated)
						}
						k++
					})
					mutated = nil
					_ = json.Unmarshal(raw, &mutated)
				}
				if b50Run(t, c, fmt.Sprintf("trial %d", trial), mutated) {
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

const (
	b50WixSeed    = `{"id":"w101","name":"Linen Napkin & Co","sku":"VM_LN_01","price":24,"discountedPrice":12,"currency":"USD","isInStock":false,"description":"<p>Stonewashed <b>linen</b>.</p>","media":[{"fullUrl":"https://static.wixstatic.com/media/a.jpg"},{"url":"https://static.wixstatic.com/media/b.jpg"}],"options":[{"name":"Colour","choices":[{"description":"Blue","value":"blue"},{"value":"red"}]}],"productItems":[{"id":"i1","sku":"VM_1","price":11.5,"comparePrice":23,"inventory":{"inStock":true,"quantity":4},"optionsSelections":["Blue","L"]},{"id":"i2","optionsSelections":[3]}]}`
	b50SquareSeed = `{"storeInfo":{"merchant_id":"ML1","currency":"usd","store_mode":"pickup","accepting_orders":true},"commerceLinks":{"categories":{"1":{"name":"Gelato & more","site_link":"https://shop.example.com/shop/gelato/2"}}}}`
	b50PrestaSeed = `{"id_product":3364,"name":"Kettle Grill","reference":"WEB_01","manufacturer_name":"Weber","category_name":"Grills","price_amount":339.15,"regular_price_amount":399,"currency":"EUR","quantity":8,"ean13":"0077924129551","availability":"available","description_short":"<p>A <b>round</b> grill</p>","images":[{"url":"https://cdn.example.com/a.jpg"}],"features":[{"name":"Surface","value":"57 cm"},{"name":"Weight","value":20}]}`
	b50MedusaSeed = `{"title":"Zip Hoodie","handle":"hoodie","sku":"H_14","barcode":"7867694356973","currency_code":"eur","amount":6230,"thumbnail":"https://cdn.example.com/h.png"}`
	b50SpaceSeed  = `{"name":"Pink Leggings | Flares - Trice","description":"Flare leggings in <b>pink</b>.","brand":"Trice","sku":"SQ_1","offers":{"lowPrice":65.00,"priceCurrency":"USD","availability":"InStock","@type":"AggregateOffer"},"@type":"Product"}`
	b50GridSeed   = `{"a":"Pink Leggings","ua":"/shop/p/pink","pa":"$65.00","b":"Blue Top","ub":"https://shop.example.com/shop/p/blue","pb":"1.299,00 EUR"}`
)

func b50Attr(s string) string {
	return strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;").Replace(s)
}

func b50StateCases() []b50Case {
	inScript := func(s string) string { return strings.ReplaceAll(s, "</", `<\/`) }
	return []b50Case{
		{"wix state", "wix-stores", "https://shop.example.com/product-page/linen-napkin", b50WixSeed, func(j string) string {
			return `<html><head><title>Linen Napkin</title><script type="application/ld+json">{"@type":"Product","name":"Linen Napkin","brand":"Vivi","gtin13":"4006381333931"}</script></head><body><script type="application/json" id="wix-warmup-data">{"appsWarmupData":{"1380b703-ce81-ff05-f115-39571d94dfcd":{"productPage_USD_linen":{"catalog":{"product":` + inScript(j) + `}}}}}</script></body></html>`
		}, b50WixAllow},
		{"square shop", "square-online", "https://shop.example.com/shop/ice-cream/92", b50SquareSeed, func(j string) string {
			return `<html><head><title>Ice Cream | Shop</title><meta property="og:title" content="Ice Cream &amp; Gelato"><meta property="og:site_name" content="Ices Ltd"><meta property="og:image" content="https://cdn.example.com/i.jpg"><meta property="og:description" content="Fresh ices."></head><body><script>window.__BOOTSTRAP_STATE__ = ` + inScript(j) + `;</script></body></html>`
		}, nil},
		{"presta attribute", "prestashop", "https://shop.example.com/grills/3364-kettle-grill.html", b50PrestaSeed, func(j string) string {
			return `<html><head><title>Kettle Grill</title></head><body><div id="product-details" data-product="` + b50Attr(j) + `"><i>id_product</i></div></body></html>`
		}, b50PrestaAllow},
		{"presta both", "prestashop", "https://shop.example.com/grills/3364-kettle-grill.html", b50PrestaSeed, func(j string) string {
			return `<html><head><title>Kettle Grill</title><script type="application/ld+json">{"@type":"Product","name":"Kettle Grill","offers":{"price":"300","priceCurrency":"EUR"}}</script></head><body><script>var prestashop = {};</script><div data-product="` + b50Attr(j) + `"></div></body></html>`
		}, b50PrestaAllow},
		{"medusa state", "medusa", "https://shop.example.com/products/hoodie", b50MedusaSeed, func(j string) string {
			return `<html><head><title>Hoodie | Shop</title></head><body><h1>Zip Hoodie</h1><p data-testid="product-description">Heavy cotton.</p><script>self.__next_f.push([1,"` + strings.ReplaceAll(strings.ReplaceAll(inScript(j), `\`, `\\`), `"`, `\"`) + `\"variant_01\"prod_01"])</script></body></html>`
		}, nil},
		{"squarespace product", "squarespace-commerce", "https://shop.example.com/shop/p/pink-leggings", b50SpaceSeed, func(j string) string {
			return `<html><head><title>Pink Leggings</title><script>Static.SQUARESPACE_CONTEXT = {"productType":1};</script><script type="application/ld+json">` + inScript(j) + `</script></head><body><h1 class="product-title">Pink Leggings</h1></body></html>`
		}, b50SpaceAllow},
		{"squarespace grid", "squarespace-commerce", "https://shop.example.com/shop", b50GridSeed, func(j string) string {
			var m map[string]any
			_ = json.Unmarshal([]byte(j), &m)
			f := func(k string) string { s, _ := m[k].(string); return b50Attr(s) }
			return `<html><head><script>Static.SQUARESPACE_CONTEXT = {};</script></head><body><h1>Shop all</h1><div class="ProductList-item" data-item-id="i1"><a href="` + f("ua") + `"><h2 class="ProductList-title">` + f("a") + `</h2></a><div class="product-price">` + f("pa") + `</div></div><div class="grid-item"><a href="` + f("ub") + `"><h3>` + f("b") + `</h3></a><span class="sqs-money-native">` + f("pb") + `</span></div></body></html>`
		}, b50GridAllow},
	}
}

// The rules below are the intended changes; the changelog lists them.

var (
	b50WixText    = regexp.MustCompile(`rice":"[0-9]`)
	b50WixFirst   = regexp.MustCompile(`^text: Go "- (?:SKU|Price|Compare At|Availability): `)
	b50RowNumber  = regexp.MustCompile(`(?:handle|productId|variantId): Go "[0-9]+"`)
	b50TrueAsText = regexp.MustCompile(`^(?:text|title|table row|records\[0\]\.(?:title|vendor|productType|handle|productId|descriptionText).*|author|description|.*\.(?:sku|title|variantId|name|values.*)): Go "(?:.*[\[ ])?(?:true|false)\b|(?:name:|\x60)(?:true|false)`)
)

// b50OddPairs names the values no shop sends, each with the losses it may cause and no others.
var b50OddPairs = [][2]*regexp.Regexp{
	// a number or boolean where a link belongs
	{regexp.MustCompile(`(?i)"(?:site_link|fullUrl|url)":(?:-?[0-9.]+|true|false)`), regexp.MustCompile(`shop\.example\.com/(?:[a-z-]+/)*(?:-?[0-9.]+|true|false)["\]) ]`)},
	// text that is no link
	{regexp.MustCompile(`lt;3|line one|long words`), regexp.MustCompile(`Jerry|line%20one|long%20wor|long wor|/shop"|/shop\)|^text: Go "- [^:]*", spec`)},
	{regexp.MustCompile(`"site_link":"javascript:`), regexp.MustCompile(`^text: Go "- [^:]*", spec`)},
	// a boolean or a bare number as a text section
	{regexp.MustCompile(`:(?:true|false)[,}]`), regexp.MustCompile(`^text: Go "## `)},
	{regexp.MustCompile(`"value":(?:true|false|" *")`), regexp.MustCompile(`^table row: Go "\| (?:Feature|---) \|`)},
	// an option of 70 choices
	{regexp.MustCompile(`"L","Blue","L"|3,3,3`), regexp.MustCompile(`L / Blue / L|3 / 3 / 3`)},
}

func b50Odd(lost, seed string) bool {
	return slices.ContainsFunc(b50OddPairs, func(p [2]*regexp.Regexp) bool { return p[0].MatchString(seed) && p[1].MatchString(lost) })
}

// b50WixAllow: the Go called the stock, price and SKU of the first option those of the product.
func b50WixAllow(lost, seed string) bool {
	if b50WixText.MatchString(seed) && (strings.HasPrefix(lost, "table row") || strings.Contains(lost, "USD") || strings.Contains(lost, "rice: ") || strings.Contains(lost, "compareAt: ")) {
		return true // a price written as text
	}
	return strings.Contains(seed, `"productItems":[{`) && b50WixFirst.MatchString(lost)
}

// b50PrestaAllow: the shop's reference is the product id when the structured product has none.
func b50PrestaAllow(lost, _ string) bool {
	return strings.HasPrefix(lost, `records[0].productId: Go "Kettle Grill"`)
}

// b50SpaceAllow: the card replaces the table of one row, and the description keeps its Markdown.
func b50SpaceAllow(lost, seed string) bool {
	return strings.HasPrefix(lost, "table row: ") || strings.Contains(seed, `\u003c`) && (strings.Contains(lost, "escription") || strings.HasPrefix(lost, "text: "))
}

// b50GridAllow: a card without an id is numbered after the cards without a name are dropped.
// A lone `.grid-item` without a price is no product.
func b50GridAllow(lost, seed string) bool {
	var m map[string]string
	_ = json.Unmarshal([]byte(seed), &m)
	return b50RowNumber.MatchString(lost) || strings.Contains(lost, "refuses") && strings.TrimSpace(m["a"]) == "" && !strings.ContainsAny(m["pb"], "123456789")
}

func TestDSLV2Batch50PageStateParity(t *testing.T) { b50RunAll(t, b50StateCases(), 1500) }
