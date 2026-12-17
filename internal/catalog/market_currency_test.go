package catalog

import (
	"strings"
	"testing"
)

const marketPageJSON = `{"products":[{"id":1,"title":"Board","handle":"board","vendor":"V","product_type":"T","variants":[{"id":11,"title":"Default","price":"1764.00","compare_at_price":"2047.00","available":true}]}]}`

func marketEvalInput(headers map[string]string, expected string) CatalogPageEvalInput {
	return CatalogPageEvalInput{
		CurrentURL: "https://store.example.com/products.json?limit=250&page=1&country=US", OriginWithCollection: "https://store.example.com",
		Platform: "shopify", Fields: "full", CatalogCfg: DeclarativeCatalogConfig{Platform: "shopify", PauseMs: 1000, PageCap: 10},
		WooCatalogCfg: DeclarativeCatalogConfig{Platform: "woocommerce", PauseMs: 1000, PageCap: 10},
		Status:        200, Headers: headers, ExpectedCurrency: expected,
	}
}

func TestInitCatalogPullPlanPinsShopifyCountry(t *testing.T) {
	plan, verr := InitCatalogPullPlan(CatalogInitRequest{URL: "https://store.example.com/", Platform: "shopify", Country: "us"})
	if verr != nil {
		t.Fatal(verr.Message)
	}
	if plan.Country != "US" || !strings.Contains(plan.FirstPageURL, "country=US") || !strings.Contains(plan.FirstPageURL, "limit=") {
		t.Fatalf("plan = %+v", plan)
	}
	next := shopifyCatalogNextPage(DeclarativeCatalogConfig{Platform: "shopify"}, plan.FirstPageURL, marketPageJSON, 0)
	if !strings.Contains(next, "country=US") || !strings.Contains(next, "page=2") {
		t.Fatalf("next page lost the market: %q", next)
	}
	for _, bad := range []string{"USA", "1A", "u"} {
		if _, verr := InitCatalogPullPlan(CatalogInitRequest{URL: "https://store.example.com/", Country: bad}); verr == nil || verr.ErrorCode != "invalid_country" {
			t.Errorf("country %q accepted", bad)
		}
	}
	if plan, _ := InitCatalogPullPlan(CatalogInitRequest{URL: "https://store.example.com/"}); strings.Contains(plan.FirstPageURL, "country=") {
		t.Fatalf("country added without being asked: %q", plan.FirstPageURL)
	}
}

func TestWithShopifyCountryKeepsQuery(t *testing.T) {
	got := WithShopifyCountry("https://store.example.com/collections/a/products.json?limit=50&page=1", "ca")
	if got != "https://store.example.com/collections/a/products.json?limit=50&page=1&country=CA" {
		t.Fatalf("got %q", got)
	}
	if got := WithShopifyCountry("https://store.example.com/products.json?country=CA&limit=5", "US"); !strings.Contains(got, "country=US") || strings.Contains(got, "country=CA") {
		t.Fatalf("existing country not replaced: %q", got)
	}
}

func TestEvaluateCatalogPageRecordsNodeCurrency(t *testing.T) {
	out := EvaluateCatalogPageResponse(marketEvalInput(map[string]string{"x-edgefetch-cart-currency": "USD", "content-language": "en-US"}, ""), marketPageJSON)
	if out.Action != "parsed" || out.Currency != "USD" || len(out.Items) != 1 {
		t.Fatalf("out = %+v", out)
	}
	if c := out.Items[0].Record.Variants[0].Currency; c == nil || *c != "USD" {
		t.Fatalf("variant currency = %v", c)
	}

	// No report from the node (an older node): nothing is guessed, and the query-time probe still applies.
	out = EvaluateCatalogPageResponse(marketEvalInput(nil, ""), marketPageJSON)
	if out.Action != "parsed" || out.Currency != "" || out.Items[0].Record.Variants[0].Currency != nil {
		t.Fatalf("unreported page = %+v", out)
	}

	// A later page in another currency stops the run instead of mixing currencies.
	out = EvaluateCatalogPageResponse(marketEvalInput(map[string]string{"X-EdgeFetch-Cart-Currency": "CAD"}, "USD"), marketPageJSON)
	if out.Action != "halt" || out.StopReason != "currency_changed" || len(out.Items) != 0 {
		t.Fatalf("currency change = %+v", out)
	}
	out = EvaluateCatalogPageResponse(marketEvalInput(map[string]string{"x-edgefetch-cart-currency": "usd"}, "USD"), marketPageJSON)
	if out.Action != "parsed" {
		t.Fatalf("same currency = %+v", out)
	}
	if ShopifyResponseCurrency(map[string]string{"x-edgefetch-cart-currency": "dollars"}) != "" {
		t.Fatal("non-ISO value accepted")
	}
}
