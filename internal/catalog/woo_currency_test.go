package catalog

import (
	"fmt"
	"strings"
	"testing"
)

func wooProductJSON(id int, price, currency string, minorUnit int) string {
	return fmt.Sprintf(`{"id":%d,"name":"Board %d","slug":"board-%d","permalink":"https://wc.example.com/product/board-%d/",`+
		`"prices":{"price":%q,"regular_price":%q,"sale_price":%q,"currency_code":%q,"currency_minor_unit":%d},"is_in_stock":true}`,
		id, id, id, id, price, price, price, currency, minorUnit)
}

func wooEvalInput(expected string) CatalogPageEvalInput {
	return CatalogPageEvalInput{
		CurrentURL: "https://wc.example.com/wp-json/wc/store/v1/products?per_page=100&page=1", OriginWithCollection: "https://wc.example.com",
		Platform: "woocommerce", Fields: "full", CatalogCfg: DeclarativeCatalogConfig{Platform: "woocommerce", PauseMs: 1000, PageCap: 10},
		WooCatalogCfg: DeclarativeCatalogConfig{Platform: "woocommerce", PauseMs: 1000, PageCap: 10},
		Status:        200, ExpectedCurrency: expected,
	}
}

func TestEvaluateWooPageRecordsCurrency(t *testing.T) {
	page := "[" + wooProductJSON(1, "176400", "EUR", 2) + "," + wooProductJSON(2, "1764", "EUR", 0) + "]"
	out := EvaluateCatalogPageResponse(wooEvalInput(""), page)
	if out.Action != "parsed" || out.Currency != "EUR" || len(out.Items) != 2 {
		t.Fatalf("out = %+v", out)
	}
	for _, it := range out.Items {
		v := it.Record.Variants[0]
		if v.Currency == nil || *v.Currency != "EUR" || v.Price == nil || *v.Price != 1764 {
			t.Fatalf("%s: currency %v price %v (minor units not applied?)", it.Key, v.Currency, v.Price)
		}
	}

	// A later page in another currency (a currency switcher, another geo) stops the run.
	out = EvaluateCatalogPageResponse(wooEvalInput("EUR"), "["+wooProductJSON(3, "1999", "USD", 2)+"]")
	if out.Action != "halt" || out.StopReason != "currency_changed" || out.Currency != "USD" || len(out.Items) != 0 {
		t.Fatalf("currency change = %+v", out)
	}
	out = EvaluateCatalogPageResponse(wooEvalInput("eur"), "["+wooProductJSON(3, "1999", "EUR", 2)+"]")
	if out.Action != "parsed" {
		t.Fatalf("same currency = %+v", out)
	}

	// One page naming two currencies is not a catalog in one currency either.
	out = EvaluateCatalogPageResponse(wooEvalInput(""), "["+wooProductJSON(4, "100", "EUR", 2)+","+wooProductJSON(5, "100", "GBP", 2)+"]")
	if out.Action != "halt" || out.StopReason != "currency_changed" {
		t.Fatalf("mixed page = %+v", out)
	}

	// Products without prices name no currency: nothing is guessed and nothing halts.
	out = EvaluateCatalogPageResponse(wooEvalInput("EUR"), `[{"id":6,"name":"Gift","slug":"gift"}]`)
	if out.Action != "parsed" || out.Currency != "" {
		t.Fatalf("unpriced page = %+v", out)
	}

	// The node's Shopify header means nothing on a WooCommerce page.
	in := wooEvalInput("")
	in.Headers = map[string]string{"x-edgefetch-cart-currency": "CAD"}
	if out = EvaluateCatalogPageResponse(in, "["+wooProductJSON(7, "100", "EUR", 2)+"]"); out.Currency != "EUR" {
		t.Fatalf("woo page took the Shopify header: %+v", out)
	}
}

func TestCustomDomainShopifyTwinsForwardCountry(t *testing.T) {
	tw := ResolveCustomDomainShopifyProductTwinURL("https://store.example.com/products/board?country=ca&variant=11")
	if tw == nil || tw.JSONURL != "https://store.example.com/products/board.json?country=CA" || tw.JSURL != "https://store.example.com/products/board.js?country=CA" {
		t.Fatalf("product twin = %+v", tw)
	}
	for _, page := range []string{
		"https://store.example.com/products/board",
		"https://store.example.com/products/board?country=CAN",
		"https://store.example.com/products/board?country=US&country=CA",
	} {
		if tw := ResolveCustomDomainShopifyProductTwinURL(page); tw == nil || strings.Contains(tw.JSONURL, "country") {
			t.Errorf("%s: twin = %+v", page, tw)
		}
	}
	col := ResolveCustomDomainShopifyCollectionTwinURL("https://store.example.com/collections/boards?country=GB")
	if col == nil || col.JSONURL != "https://store.example.com/collections/boards/products.json?limit=50&country=GB" {
		t.Fatalf("collection twin = %+v", col)
	}
}
