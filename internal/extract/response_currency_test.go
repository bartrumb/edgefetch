package extract

import (
	"strings"
	"testing"
)

const shopifyProductJSON = `{"product":{"id":1,"title":"Board","handle":"board","vendor":"V","product_type":"T","variants":[{"id":11,"title":"Default Title","price":"1764.00","compare_at_price":"2047.00","available":true}]}}`

func TestResponseCurrency(t *testing.T) {
	for _, tc := range []struct {
		headers map[string]string
		want    string
	}{
		{map[string]string{"x-edgefetch-cart-currency": "CAD"}, "CAD"},
		{map[string]string{"X-EdgeFetch-Cart-Currency": " eur "}, "EUR"},
		{map[string]string{"x-edgefetch-cart-currency": "dollars"}, ""},
		{map[string]string{"x-edgefetch-cart-currency": "U$D"}, ""},
		{map[string]string{"content-language": "en-CA"}, ""},
		{nil, ""},
	} {
		if got := ResponseCurrency(tc.headers); got != tc.want {
			t.Errorf("ResponseCurrency(%v) = %q, want %q", tc.headers, got, tc.want)
		}
	}
}

func shopifyVariantCurrency(t *testing.T, doc *DeclarativeFormattedDoc) any {
	t.Helper()
	if len(doc.Records) != 1 {
		t.Fatalf("records = %v", doc.Records)
	}
	vars, _ := doc.Records[0]["variants"].([]any)
	if len(vars) != 1 {
		t.Fatalf("variants = %v", doc.Records[0]["variants"])
	}
	v, _ := vars[0].(map[string]any)
	return v["currency"]
}

// A single-product Shopify twin prices its document in the currency the node saw on that response, not in dollars.
func TestShopifyProductTwinUsesResponseCurrency(t *testing.T) {
	m, ok := ResolveDeclarativeTwin("https://shop.example.com/products/board.json")
	if !ok || m == nil || m.AdapterID != "shopify" {
		t.Fatalf("no shopify twin: %+v", m)
	}

	doc, ok := m.WithResponseHeaders(map[string]string{"x-edgefetch-cart-currency": "CAD"}).Format(shopifyProductJSON)
	if !ok || doc == nil {
		t.Fatal("format failed")
	}
	if !strings.Contains(doc.Markdown, "CAD 1764.00") || !strings.Contains(doc.Markdown, "CAD 2047.00") || strings.Contains(doc.Markdown, "$1764.00") {
		t.Fatalf("CAD prices missing:\n%s", doc.Markdown)
	}
	if !strings.Contains(doc.Markdown, "**Currency**: CAD") {
		t.Fatalf("currency bullet missing:\n%s", doc.Markdown)
	}
	if got := shopifyVariantCurrency(t, doc); got != "CAD" {
		t.Fatalf("variant currency = %v", got)
	}

	// The receiver is unchanged, and a response the node did not price leaves the currency unknown.
	doc, ok = m.Format(shopifyProductJSON)
	if !ok || doc == nil {
		t.Fatal("format failed")
	}
	if !strings.Contains(doc.Markdown, "$1764.00") || strings.Contains(doc.Markdown, "CAD") {
		t.Fatalf("unpriced response:\n%s", doc.Markdown)
	}
	if got := shopifyVariantCurrency(t, doc); got != nil && got != "" {
		t.Fatalf("variant currency guessed: %v", got)
	}

	// USD keeps the dollar sign.
	doc, _ = m.WithResponseHeaders(map[string]string{"x-edgefetch-cart-currency": "USD"}).Format(shopifyProductJSON)
	if doc == nil || !strings.Contains(doc.Markdown, "$1764.00") || shopifyVariantCurrency(t, doc) != "USD" {
		t.Fatalf("USD response: %+v", doc)
	}
}

// The `.js` (AJAX, prices in cents) twin reads the same header.
func TestShopifyProductJSTwinUsesResponseCurrency(t *testing.T) {
	m, ok := ResolveDeclarativeTwin("https://shop.example.com/products/board.js")
	if !ok || m == nil {
		t.Fatal("no shopify .js twin")
	}
	body := `{"id":1,"title":"Board","handle":"board","vendor":"V","type":"T","variants":[{"id":11,"title":"Default Title","price":176400,"compare_at_price":204700,"available":true}]}`
	doc, ok := m.WithResponseHeaders(map[string]string{"x-edgefetch-cart-currency": "GBP"}).Format(body)
	if !ok || doc == nil || !strings.Contains(doc.Markdown, "GBP 1764.00") || shopifyVariantCurrency(t, doc) != "GBP" {
		t.Fatalf("GBP .js: %+v", doc)
	}
}

// `?country=XX` on the page URL pins the Shopify market on the twin fetch; an invalid value is left out.
func TestShopifyTwinForwardsCountry(t *testing.T) {
	for _, tc := range []struct{ page, want, notWant string }{
		{"https://shop.example.com/products/board.json?country=ca", "https://shop.example.com/products/board.json?country=CA", ""},
		{"https://shop.example.com/products/board.js?country=GB&variant=1", "https://shop.example.com/products/board.js?country=GB", ""},
		{"https://shop.example.com/products/board.json?country=USA", "https://shop.example.com/products/board.json", "country="},
		{"https://shop.example.com/products/board.json?country=US&country=CA", "https://shop.example.com/products/board.json", "country="},
		{"https://shop.example.com/products/board.json", "https://shop.example.com/products/board.json", "country="},
		{"https://shop.myshopify.com/collections/boards?country=de", "https://shop.myshopify.com/collections/boards/products.json?country=DE&limit=50", ""},
	} {
		m, ok := ResolveDeclarativeTwin(tc.page)
		if !ok || m == nil {
			t.Errorf("%s: no twin", tc.page)
			continue
		}
		if m.FetchURL != tc.want {
			t.Errorf("%s: fetch URL %q, want %q", tc.page, m.FetchURL, tc.want)
		}
		if tc.notWant != "" && strings.Contains(m.FetchURL, tc.notWant) {
			t.Errorf("%s: fetch URL %q has %q", tc.page, m.FetchURL, tc.notWant)
		}
	}
}

func TestWithResponseHeadersKeepsRouteCurrency(t *testing.T) {
	m := &DeclarativeTwinMatch{params: map[string]string{"currency": "EUR"}}
	if got := m.WithResponseHeaders(map[string]string{"x-edgefetch-cart-currency": "CAD"}); got != m {
		t.Fatal("a route's own currency was replaced")
	}
	m = &DeclarativeTwinMatch{params: map[string]string{"host": "shop.example.com"}}
	got := m.WithResponseHeaders(map[string]string{"x-edgefetch-cart-currency": "CAD"})
	if got.params["currency"] != "CAD" || m.params["currency"] != "" {
		t.Fatalf("params: got %v, receiver %v", got.params, m.params)
	}
	var nilMatch *DeclarativeTwinMatch
	if nilMatch.WithResponseHeaders(nil) != nil {
		t.Fatal("nil match")
	}
}
