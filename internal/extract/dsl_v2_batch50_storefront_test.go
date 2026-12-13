package extract

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// b50Shop is one storefront whose spec reads the Schema.org product in the shared way.
type b50Shop struct {
	adapter, url, marker string
	price                string // label of the price bullet
}

var b50Shops = []b50Shop{
	{"woocommerce", "https://woo.example.com/product/lumo-lamp/", `<script src="https://woo.example.com/wp-content/plugins/woocommerce/a.js"></script>`, "Price"},
	{"recharge-bold-subscriptions", "https://shop.example.com/products/lumo-lamp", `<script src="https://static.rechargecdn.com/widget.js"></script><div selling_plans_size="2"></div>`, "Price"},
	{"medusa", "https://shop.example.com/products/lumo-lamp", `<meta name="generator" content="medusajs">`, "Price"},
	{"square-online", "https://shop.example.com/product/lumo-lamp/92", `<!--square-online-featureflags-->`, "Price"},
	{"squarespace-commerce", "https://shop.example.com/shop/p/lumo-lamp", `<script>Static.SQUARESPACE_CONTEXT = {"productType":1};</script>`, "Price"},
	{"wix-stores", "https://shop.example.com/product-page/lumo-lamp", `<meta name="wix-viewer-model" content="wixstores">`, "Price"},
	{"prestashop", "https://shop.example.com/lamps/12-lumo-lamp.html", `<meta name="generator" content="PrestaShop">`, "Price"},
}

// b50Reading is one spelling of a product and the lines it must give.
type b50Reading struct {
	product string
	want    []string
}

// b50Readings spells the product's own price, currency, stock, code, GTIN, rating and texts in every supported way.
func b50Readings() (out []b50Reading) {
	add := func(product string, want ...string) { out = append(out, b50Reading{product, want}) }
	for _, shape := range []string{`"offers":{%s}`, `"offers":[{%s}]`} {
		for _, how := range []string{`"price":"%s","priceCurrency":"%s"`, `"priceSpecification":{"price":"%s","priceCurrency":"%s"}`, `"priceSpecification":[{"price":"%s","priceCurrency":"%s"}]`, `"lowPrice":"%s","priceCurrency":"%s"`} {
			for _, p := range [][3]string{{"1.299,50", " eur ", "EUR 1299.50"}, {" 12,5", "GBP", "GBP 12.50"}} {
				add(fmt.Sprintf(shape, fmt.Sprintf(how, p[0], p[1])), "- **PRICE**: "+p[2])
				for _, variant := range []string{`%s`, `"offers":{%s}`, `"offers":[{%s}]`} {
					add(`"hasVariant":[{"name":"Big",`+fmt.Sprintf(variant, fmt.Sprintf(how, p[0], p[1]))+`},{"name":"Set"}]`, "- **PRICE**: "+p[2], "| Big | - | "+p[2]+" | - |")
				}
			}
		}
	}
	for text, want := range map[string]string{
		"$5": "USD 5.00", "US$ 5": "USD 5.00", "usd 5": "USD 5.00", "A$5": "AUD 5.00", "AU$5": "AUD 5.00", "C$5": "CAD 5.00", "CA$5": "CAD 5.00", "NZ$5": "NZD 5.00", "HK$5": "HKD 5.00", "R$5": "BRL 5.00",
		"5 EUR": "EUR 5.00", "\u00a35": "GBP 5.00", "\u20ac5": "EUR 5.00", "1,234.5": "1234.50",
	} {
		add(fmt.Sprintf(`"offers":{"price":%q}`, text), "- **PRICE**: "+want+"\n")
	}
	for state, want := range map[string]string{
		"OutOfStock": "Out of Stock", "sold out": "Sold Out", "http://schema.org/Discontinued": "Discontinued", "https://schema.org/InStock": "In Stock", "PreOrder": "Pre-order", "PreSale": "Pre-sale",
		"BackOrder": "Backorder", "OnlineOnly": "Online Only", "InStoreOnly": "In Store Only", "LimitedAvailability": "Limited Availability",
	} {
		add(fmt.Sprintf(`"offers":{"price":"1","priceCurrency":"EUR","availability":%q}`, state), "- **Availability**: "+want)
		add(fmt.Sprintf(`"offers":[{"price":"1","priceCurrency":"EUR","availability":%q}]`, state), "- **Availability**: "+want)
	}
	for _, key := range []string{"gtin13", "gtin14", "gtin12", "gtin8", "gtin"} {
		add(fmt.Sprintf(`"sku":"A_1","%s":" 4006381333931 "`, key), "- **SKU**: `A_1`", "- **GTIN**: `4006381333931`")
	}
	for _, key := range []string{"gtin13", "gtin"} {
		add(fmt.Sprintf(`"sku":"A_1","offers":{"price":"1","%s":"4006381333931"}`, key), "- **GTIN**: `4006381333931`")
		add(fmt.Sprintf(`"sku":"A_1","offers":[{"price":"1","%s":"4006381333931"}]`, key), "- **GTIN**: `4006381333931`")
	}
	add(`"sku":" <b>A`+"`"+`_1</b> "`, "- **SKU**: `A_1`")
	add(`"offers":{"price":"1","sku":" A`+"`"+`_2 "}`, "- **SKU**: `A_2`")
	add(`"offers":[{"price":"1","sku":"A_2"}]`, "- **SKU**: `A_2`")
	add(`"productID":" A`+"`"+`_3 ","offers":{"price":"1"}`, "- **SKU**: `A_3`")
	add(`"offers":{"price":"1","itemOffered":{"sku":" A`+"`"+`_4 "}}`, "- **SKU**: `A_4`")
	add(`"sku":"A_1","mpn":" M`+"`"+`_1 "`, "- **MPN**: `M_1`")
	add(`"sku":"A_1","color":"Red # x","material":"Steel [x]"`, `- **Color**: Red \# x`, `- **Material**: Steel \[x\]`)
	add(`"sku":"A_1","aggregateRating":{"ratingValue":" 4.5 ","bestRating":"5","reviewCount":"12"}`, "- **Rating**: 4.5/5 (12 reviews)")
	add(`"sku":"A_1","aggregateRating":{"ratingValue":4,"ratingCount":7}`, "- **Rating**: 4 (7 ")
	add(`"sku":"A_1","brand":{"name":"Lumo # Co"}`, `- **Brand**: Lumo \# Co`)
	add(`"sku":"A_1","brand":"Lumo # Co"`, `- **Brand**: Lumo \# Co`)
	add(`"sku":"A_1","category":["Lamps & more"]`, "- **Category**: Lamps & more")
	for state, want := range map[string]string{"OutOfStock": "Out of Stock", "sold out": "Sold Out", "Discontinued": "Discontinued", "https://schema.org/InStock": "In Stock", "PreOrder": "Pre-order", "PreSale": "Pre-sale", "BackOrder": "Backorder", "OnlineOnly": "Online Only", "InStoreOnly": "In Store Only", "LimitedAvailability": "Limited Availability"} {
		add(fmt.Sprintf(`"sku":"A_1","hasVariant":[{"name":"Small","sku":"B_1","price":"6","priceCurrency":"EUR","availability":%q},{"name":"Large","offers":[{"sku":"B_2","price":"7","priceCurrency":"EUR","availability":%q}]}]`, state, state),
			"| Small | `B_1` | EUR 6.00 | "+want+" |", "| Large | `B_2` | EUR 7.00 | "+want+" |")
	}
	// the first option that can be bought gives the price
	add(`"hasVariant":[{"name":"Small","offers":{"price":"6","priceCurrency":"EUR","availability":"SoldOut"}},{"name":"Large","offers":{"price":"7","priceCurrency":"EUR","availability":"InStock"}}]`, "- **PRICE**: EUR 7.00", "- **Availability**: In Stock")
	add(`"hasVariant":[{"name":"Small","offers":{"price":"0","priceCurrency":"EUR"}},{"name":"Large","offers":{"price":"7","priceCurrency":"EUR"}}]`, "- **PRICE**: EUR 7.00")
	add(`"offers":[{"price":"6","priceCurrency":"EUR","availability":"SoldOut"},{"availability":"Discontinued"}]`, "- **PRICE**: EUR 6.00", "- **Availability**: Sold Out")
	add(`"sku":"A_1","additionalProperty":[{"name":"Power # max","value":["5 W",6]},{"name":7,"value":"x | y"},{"name":"Empty"},{"value":"orphan"}]`, "## Specifications", "| Attribute | Value |\n| --- | --- |\n| Power \\# max | 5 W, 6 |\n| 7 | x \\| y |\n\n")
	add(`"sku":"A_1"}</script><script type="application/ld+json">{"@type":"BreadcrumbList","itemListElement":[{"name":"Home"},{"item":{"name":"Desk # lamps"}},{"name":"Small"},{"name":"Lumo Lamp"}]`, "- **Category**: Desk \\# lamps / Small\n")
	add(`"sku":"A_1","description":["Plain # text"]`, `Plain \# text`)
	add(`"sku":"A_1","description":"A <b>warm</b> lamp"`, "A **warm** lamp")
	for text, want := range map[string]string{"$5": "USD 5.00", "A$5": "AUD 5.00", "AU$5": "AUD 5.00", "C$5": "CAD 5.00", "CA$5": "CAD 5.00", "NZ$5": "NZD 5.00", "R$5": "BRL 5.00", "EUR 5": "EUR 5.00", "HK$5": "HKD 5.00", "us$5": "USD 5.00", "USD$5": "USD 5.00", "5 eur": "EUR 5.00", "\u00a3.50": "GBP 0.50", "\u20ac5": "EUR 5.00"} {
		add(fmt.Sprintf(`"sku":"A_1","hasVariant":[{"color":" Red ","size":"L","offers":{"price":%q}},{"size":"XL","sku":" B`+"`"+`_2 ","offers":{"price":"7","priceCurrency":"EUR"}}]`, text),
			"| Red / L | - | "+want+" | - |", "| XL | `B_2` | EUR 7.00 | - |")
	}
	return out
}

var b50GTINLine = regexp.MustCompile(`(?m)^- \*\*GTIN\*\*`)

// TestDSLV2Batch50StorefrontReadings runs every storefront over the same readings, so that a clause lost from one
// spec shows although its own pages never use it.
func TestDSLV2Batch50StorefrontReadings(t *testing.T) {
	for _, s := range b50Shops {
		for _, r := range b50Readings() {
			got := ApplyAdapterDSLV2HTML(s.adapter, b50ShopPage(s, r.product), s.url)
			if got == nil {
				t.Errorf("%s refuses %s", s.adapter, r.product)
				continue
			}
			for _, want := range r.want {
				if s.adapter == "prestashop" {
					want = strings.Replace(want, "| Attribute | Value |", "| Feature | Value |", 1)
				}
				if want = strings.ReplaceAll(want, "PRICE", s.price); !strings.Contains(got.Markdown+"\n\n", want) {
					t.Errorf("%s %s\nwant %q in\n%s", s.adapter, r.product, want, got.Markdown)
				}
			}
		}
		b50CheckPictures(t, s)
		// A shop's own number is not a GTIN.
		if got := ApplyAdapterDSLV2HTML(s.adapter, b50ShopPage(s, `"sku":"A_1","gtin":"12345"`), s.url); got == nil || b50GTINLine.MatchString(got.Markdown) {
			t.Errorf("%s must not show 12345 as a GTIN: %+v", s.adapter, got)
		}
	}
}

func b50ShopPage(s b50Shop, product string) string {
	return `<!doctype html><html><head><title>Lumo Lamp</title>` + s.marker + `<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Lumo Lamp",` + product + `}</script></head><body><p>Read more about this lamp.</p></body></html>`
}

// b50CheckPictures checks the picture links, the texts of the page itself and the Microdata reading.
func b50CheckPictures(t *testing.T, s b50Shop) {
	t.Helper()
	for product, want := range map[string]string{
		`"sku":"A_1","image":[{"contentUrl":" https://cdn.example.com/a b.jpg "},{"url":"//cdn.example.com/c.jpg"},"https://cdn.example.com/c.jpg","http://cdn.example.com/d.jpg","e.jpg"]`: "https://cdn.example.com/a%20b.jpg https://cdn.example.com/c.jpg https://" + strings.Split(s.url, "/")[2],
		`"sku":"A_1"}</script><meta property="og:image" content=" https://cdn.example.com/meta.jpg "><script>{`:                                                                             "https://cdn.example.com/meta.jpg",
	} {
		got := ApplyAdapterDSLV2HTML(s.adapter, b50ShopPage(s, product), s.url)
		if got == nil || len(got.Records) == 0 {
			t.Errorf("%s refuses %s", s.adapter, product)
			continue
		}
		seen := fmt.Sprint(got.Records[0]["images"], got.Records[0]["image"], got.Links)
		if !strings.Contains(seen, want) || strings.Contains(seen, "http://") {
			t.Errorf("%s: want pictures %q in %s", s.adapter, want, seen)
		}
	}
	page := strings.Replace(b50ShopPage(s, `"sku":"A_1"`), "<title>", `<meta name="description" content="Warm # light."><title>`, 1)
	if got := ApplyAdapterDSLV2HTML(s.adapter, page, s.url); got == nil || !strings.Contains(got.Markdown, `Warm \# light.`) {
		t.Errorf("%s: want the page's own description in %+v", s.adapter, got)
	}
	page = `<html><head><title>x</title>` + s.marker + `</head><body><div itemscope itemtype="http://schema.org/Product"><b itemprop="name">Lumo Lamp</b><i itemprop="sku">A_1</i><div itemprop="offers" itemscope itemtype="http://schema.org/Offer"><meta itemprop="price" content="19.95"><meta itemprop="priceCurrency" content="GBP"></div></div></body></html>`
	if got := ApplyAdapterDSLV2HTML(s.adapter, page, s.url); got == nil || !strings.Contains(got.Markdown, "- **"+s.price+"**: GBP 19.95") {
		t.Errorf("%s: want the Microdata price in %+v", s.adapter, got)
	}
}
