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
}

// b50Reading is one spelling of a product and the lines it must give.
type b50Reading struct{ product, want string }

// b50Readings spells the product's own price, currency, stock, code, GTIN, rating and texts in every supported way.
func b50Readings() (out []b50Reading) {
	add := func(product string, want ...string) { out = append(out, b50Reading{product, strings.Join(want, "\n")}) }
	for _, shape := range []string{`"offers":{%s}`, `"offers":[{%s}]`} {
		for _, how := range []string{`"price":"%s","priceCurrency":"%s"`, `"priceSpecification":{"price":"%s","priceCurrency":"%s"}`, `"priceSpecification":[{"price":"%s","priceCurrency":"%s"}]`, `"lowPrice":"%s","priceCurrency":"%s"`} {
			for _, p := range [][3]string{{"1.299,50", " eur ", "EUR 1299.50"}, {" 12,5", "GBP", "GBP 12.50"}} {
				add(fmt.Sprintf(shape, fmt.Sprintf(how, p[0], p[1])), "- **PRICE**: "+p[2])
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
	add(`"sku":"A_1","category":["Lamps & more"]`, "- **Category**: Lamps & more")
	for text, want := range map[string]string{"$5": "USD 5.00", "A$5": "AUD 5.00", "AU$5": "AUD 5.00", "C$5": "CAD 5.00", "CA$5": "CAD 5.00", "NZ$5": "NZD 5.00", "R$5": "BRL 5.00", "EUR 5": "EUR 5.00"} {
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
			for _, want := range strings.Split(strings.ReplaceAll(strings.TrimSpace(r.want), "PRICE", s.price), "\n") {
				if !strings.Contains(got.Markdown+"\n", want) {
					t.Errorf("%s %s\nwant %q in\n%s", s.adapter, r.product, want, got.Markdown)
				}
			}
		}
		// A shop's own number is not a GTIN.
		if got := ApplyAdapterDSLV2HTML(s.adapter, b50ShopPage(s, `"sku":"A_1","gtin":"12345"`), s.url); got == nil || b50GTINLine.MatchString(got.Markdown) {
			t.Errorf("%s must not show 12345 as a GTIN: %+v", s.adapter, got)
		}
	}
}

func b50ShopPage(s b50Shop, product string) string {
	return `<!doctype html><html><head><title>Lumo Lamp</title>` + s.marker + `<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Lumo Lamp",` + product + `}</script></head><body><p>Read more about this lamp.</p></body></html>`
}
