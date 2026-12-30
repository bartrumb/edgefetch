package catalog

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestSnapshotHashingDiffShrinkLeanAndUCP(t *testing.T) {
	p10 := 10.0
	p20 := 20.0
	p25 := 25.0
	usd := "USD"
	tr := true
	fl := false
	t1 := "2026-01-01T00:00:00Z"
	t2 := "2026-11-25T99:99:99Z"
	imgs := []string{"https://cdn.example.com/p1.jpg"}

	rec1 := CatalogRecord{
		Platform:  "shopify",
		Origin:    "https://shop.example.com",
		ProductID: "1",
		Handle:    "item-1",
		URL:       "https://shop.example.com/products/item-1",
		Title:     "Item 1",
		Tags:      []string{"gear", "outdoor"},
		UpdatedAt: &t1,
		Images:    &imgs,
		Options:   []CatalogOption{},
		Variants: []CatalogVariantRecord{
			{VariantID: "10", Price: &p10, Currency: &usd, Available: &tr, Options: []string{}},
			{VariantID: "11", Price: &p20, Currency: &usd, Available: &fl, Options: []string{}},
		},
	}

	lean := ProjectLeanCatalogRecord(rec1)
	if !lean.Available || lean.PriceMin == nil || *lean.PriceMin != 10.0 || lean.PriceMax == nil || *lean.PriceMax != 20.0 || lean.VariantCount != 2 {
		t.Fatalf("unexpected lean projection: %+v", lean)
	}

	// Bumping UpdatedAt & reordering Tags MUST produce identical product hash!
	rec1Bumped := rec1
	rec1Bumped.UpdatedAt = &t2
	rec1Bumped.Tags = []string{"outdoor", "gear"}
	if ComputeCatalogProductHash(rec1) != ComputeCatalogProductHash(rec1Bumped) {
		t.Fatal("product hash must ignore updatedAt bumps and tag order")
	}

	rec2 := CatalogRecord{
		Platform:  "shopify",
		Origin:    "https://shop.example.com",
		ProductID: "2",
		Handle:    "item-2",
		Title:     "Item 2",
		Variants:  []CatalogVariantRecord{{VariantID: "20", Price: &p20, Currency: &usd, Available: &tr}},
	}
	rec3 := CatalogRecord{
		Platform:  "shopify",
		Origin:    "https://shop.example.com",
		ProductID: "3",
		Handle:    "item-3",
		Title:     "Item 3",
		Variants:  []CatalogVariantRecord{{VariantID: "30", Price: &p10, Currency: &usd, Available: &tr}},
	}
	rec4 := CatalogRecord{
		Platform:  "shopify",
		Origin:    "https://shop.example.com",
		ProductID: "4",
		Handle:    "item-4",
		Title:     "Item 4",
		Variants:  []CatalogVariantRecord{{VariantID: "40", Price: &p10, Currency: &usd, Available: &tr}},
	}

	prevSnap := []CatalogRecord{rec1, rec2, rec3, rec4}
	rec2PriceChanged := rec2
	rec2PriceChanged.Variants = []CatalogVariantRecord{{VariantID: "20", Price: &p25, Currency: &usd, Available: &fl}}
	rec5Added := CatalogRecord{
		Platform:  "shopify",
		Origin:    "https://shop.example.com",
		ProductID: "5",
		Handle:    "item-5",
		Title:     "Item 5",
		Variants:  []CatalogVariantRecord{{VariantID: "50", Price: &p10, Currency: &usd, Available: &tr}},
	}
	currSnap := []CatalogRecord{rec1Bumped, rec2PriceChanged, rec3, rec5Added} // 4 removed, 5 added, 2 changed, 1 & 3 unchanged

	prevBundle := BuildSnapshotHashBundle(prevSnap)
	diff := ComputeCatalogSnapshotDiff(prevBundle, BuildSnapshotHashBundle(currSnap))
	if diff.Added != 1 || diff.Removed != 1 || diff.Changed != 1 {
		t.Fatalf("unexpected snapshot diff: %+v", diff)
	}
	if _, prevCount, shrunk := EvaluateShrinkGuard(len(prevSnap), 1); !shrunk || prevCount != 4 {
		t.Fatalf("expected >50%% shrink guard to trip on 4 -> 1 drop, got previous=%d shrunk=%v", prevCount, shrunk)
	}

	ucp := DiscoverUCPEndpointFromRobots("https://shop.example.com", "User-agent: *\nAllow: /\n# /.well-known/ucp\n")
	if ucp == nil || !ucp.Advertised || ucp.Endpoint != "https://shop.example.com/.well-known/ucp" {
		t.Fatalf("unexpected UCP discovery: %+v", ucp)
	}
	if DiscoverUCPEndpointFromRobots("not-a-valid-origin", "/.well-known/ucp") != nil {
		t.Fatal("expected invalid origin rejected in DiscoverUCPEndpointFromRobots")
	}

	if _, ok := IsSafeHTTPSStoreURL("https://shop.example.com.", ""); ok {
		t.Fatal("expected trailing-dot store hostname rejected")
	}
	if _, ok := IsSafeHTTPSStoreURL("https://hub.example.com/", "hub.example.com"); ok {
		t.Fatal("expected selfHost store URL rejected")
	}
	if u, ok := IsSafeHTTPSStoreURL("https://shop.example.com/collections/shoes", "hub.example.com"); !ok || u == nil {
		t.Fatal("expected valid store URL accepted")
	}
}

func TestPageEvaluationNonStorefrontWAFAndFiltering(t *testing.T) {
	// 1. Non-storefront SPA HTML on `auto`: Probe 1 (Shopify 404) -> fallback_wc; Probe 2 (Woo 200 SPA HTML) -> unsupported_storefront!
	step1 := EvaluateCatalogPageResponse(CatalogPageEvalInput{
		CurrentURL:           "https://shop-spa.example.com/products.json?limit=250&page=1",
		OriginWithCollection: "https://shop-spa.example.com",
		Platform:             "shopify",
		Fields:               "lean",
		PagesRead:            0,
		Status:               404,
		Outcome:              "ok",
		Headers:              map[string]string{"content-type": "text/html"},
	}, "<!doctype html><html><body>Not Found</body></html>")
	if step1.Action != "fallback_wc" || !strings.Contains(step1.NextURL, "/wp-json/wc/store/v1/products") {
		t.Fatalf("expected fallback_wc on Shopify 404, got %+v", step1)
	}

	step2 := EvaluateCatalogPageResponse(CatalogPageEvalInput{
		CurrentURL:              step1.NextURL,
		OriginWithCollection:    "https://shop-spa.example.com",
		Platform:                "woocommerce",
		Fields:                  "lean",
		PagesRead:               0,
		TriedAutoFallbackToWC:   true,
		AutoFallbackFromShopify: true,
		Status:                  200,
		Outcome:                 "ok",
		Headers:                 map[string]string{"content-type": "text/html; charset=utf-8"},
	}, "<!doctype html><html><head><title>SHOP</title></head><body><shop-app unresolved>SHOP</shop-app></body></html>")
	if step2.Action != "halt" || !step2.UnsupportedStore || step2.StopReason != "unsupported_storefront" || step2.Challenged {
		t.Fatalf("expected non-storefront SPA to halt cleanly as unsupported_storefront, got %+v", step2)
	}

	// 2. WAF interstitial HTML (`/_Incapsula_Resource`) MUST immediately halt as `challenged` without falling back to WooCommerce!
	wafStep := EvaluateCatalogPageResponse(CatalogPageEvalInput{
		CurrentURL:           "https://protected.example.com/products.json?limit=250&page=1",
		OriginWithCollection: "https://protected.example.com",
		Platform:             "shopify",
		Fields:               "full",
		PagesRead:            0,
		Status:               200,
		Outcome:              "ok",
		Headers:              map[string]string{"content-type": "text/html"},
	}, `<!doctype html><html><body><iframe src="/_Incapsula_Resource?SWJIYLWA=1"></iframe></body></html>`)
	if wafStep.Action != "halt" || !wafStep.Challenged {
		t.Fatalf("expected WAF HTML interstitial to halt as challenged, got %+v", wafStep)
	}

	// 3. Valid JSON containing word "Turnstile" MUST NOT false-positive as challenge!
	okHardware := EvaluateCatalogPageResponse(CatalogPageEvalInput{
		CurrentURL:           "https://hardware.example.com/products.json?limit=250&page=1",
		OriginWithCollection: "https://hardware.example.com",
		Platform:             "shopify",
		Fields:               "full",
		PagesRead:            0,
		CatalogCfg:           DeclarativeCatalogConfig{Platform: "shopify", PauseMs: 2000, PageCap: 10},
		Status:               200,
		Outcome:              "ok",
		Headers:              map[string]string{"content-type": "application/json"},
	}, `{"products":[{"id":1,"handle":"gate","title":"Turnstile gate hardware","tags":["challenge-platform"],"variants":[]}]}`)
	if okHardware.Action != "parsed" || len(okHardware.Items) != 1 {
		t.Fatalf("expected valid Turnstile JSON product to parse cleanly, got %+v", okHardware)
	}

	vA := "Alpine"
	vB := "Beta"
	tBag := "Bags"
	p50 := 50.0
	p120 := 120.0
	tr := true
	fl := false
	sku1 := "ALP-100"
	recs := []CatalogRecord{
		{
			Platform:    "shopify",
			Origin:      "https://shop.example.com",
			ProductID:   "1",
			Handle:      "alpine-pack",
			Title:       "Alpine Summit Pack",
			Vendor:      &vA,
			ProductType: &tBag,
			Tags:        []string{"ultralight", "waterproof"},
			Variants:    []CatalogVariantRecord{{VariantID: "10", SKU: &sku1, Price: &p120, Available: &tr}},
		},
		{
			Platform:    "shopify",
			Origin:      "https://shop.example.com",
			ProductID:   "2",
			Handle:      "beta-pouch",
			Title:       "Beta Day Pouch",
			Vendor:      &vB,
			ProductType: &tBag,
			Tags:        []string{"casual"},
			Variants:    []CatalogVariantRecord{{VariantID: "20", Price: &p50, Available: &fl}},
		},
	}
	minP := 100.0
	maxP := 150.0
	filter := CatalogRecordFilter{
		Vendors: []string{"alpine"}, ProductTypes: []string{"bags"}, Tags: []string{"waterproof"}, AvailableOnly: true,
		MinPrice: &minP, MaxPrice: &maxP, Query: "alp-100", Fields: "lean",
	}
	page := filter.PageOf(recs, CatalogStatusSummary{Platform: "shopify", Currency: "EUR"}, nil)
	if page.MatchedProducts != 1 || len(page.Records) != 1 {
		t.Fatalf("%+v", page)
	}
	if lean := page.Records[0].(LeanCatalogRecord); lean.Currency == nil || *lean.Currency != "EUR" {
		t.Errorf("currency %v", lean.Currency)
	}
	if recs[0].Variants[0].Currency != nil {
		t.Error("the stored run changed")
	}
}

func numberedProducts(n int) []CatalogRecord {
	records := make([]CatalogRecord, n)
	for i := range records {
		vendor := []string{"Even", "Odd"}[i%2]
		records[i] = CatalogRecord{ProductID: strconv.Itoa(i), Vendor: &vendor}
	}
	return records
}

// A run read in pieces gives the same page as the whole run, wherever it is cut.
func TestAPageIsTheSameHoweverARunIsCut(t *testing.T) {
	records, run := numberedProducts(40), CatalogStatusSummary{}
	for _, filter := range []CatalogRecordFilter{{}, {Offset: 7, Limit: 5}, {Vendors: []string{"odd"}, Cursor: "3", Limit: 9}, {Offset: 99}, {Limit: 40}} {
		whole := filter.PageOf(records, run, nil)
		for cut := range records {
			first := filter.PageOf(records[:cut], run, nil)
			both := filter.PageOf(records[cut:], run, &first)
			both.Records = append(first.Records, both.Records...)
			if !reflect.DeepEqual(both, whole) {
				t.Fatalf("%+v cut at %d: %+v, want %+v", filter, cut, both, whole)
			}
		}
	}
	got := CatalogRecordFilter{Vendors: []string{"odd"}, Cursor: "3", Limit: 9}.PageOf(records, run, nil)
	if got.TotalProducts != 40 || got.MatchedProducts != 20 || got.Returned != 9 || !got.HasMore || got.Records[0].(CatalogRecord).ProductID != "7" {
		t.Errorf("%+v", got)
	}
}

func TestReadCall(t *testing.T) {
	start := ReadCall(map[string]any{"url": " https://shop.example.com ", "catalogId": "cat_1", "maxPages": 2.0, "scope": map[string]any{"collection": "shoes"}})
	if start.CatalogID != "" || start.Start.URL != "https://shop.example.com" || *start.Start.MaxPages != 2 || start.Start.ScopeCollection != "shoes" {
		t.Errorf("a call with a URL starts a run: %+v", start)
	}
	if status := ReadCall(map[string]any{"catalogJobId": "cat_1"}); status.CatalogID != "cat_1" || status.WantsRecords {
		t.Errorf("%+v", status)
	}
	page := ReadCall(map[string]any{"catalogId": "cat_1", "offset": "10", "limit": -4.0, "vendor": "Acme", "tag": []any{"a", 1.0}, "inStockOnly": true, "maxPrice": "x"})
	want := CatalogRecordFilter{Offset: 10, Limit: 1, Vendors: []string{"Acme"}, Tags: []string{"a"}, AvailableOnly: true}
	if !page.WantsRecords || !reflect.DeepEqual(page.Filter, want) {
		t.Errorf("%+v", page)
	}
}

func TestCustomDomainTwinResolversRejectUnsafeHostnames(t *testing.T) {
	unsafeHosts := []string{
		"127.0.0.1",
		"localhost",
		"localhost.localdomain",
		"[::1]",
		"169.254.169.254",
		"10.0.0.1",
		"192.168.1.10",
		"shop.example.com:8443",
		"shop.example.com.",
		"intranet",
	}
	for _, host := range unsafeHosts {
		if got := ResolveCustomDomainShopifyProductTwinURL("https://" + host + "/products/summit-hat"); got != nil {
			t.Fatalf("expected Shopify product twin to reject %q, got %+v", host, got)
		}
		if got := ResolveCustomDomainShopifyCollectionTwinURL("https://" + host + "/collections/bikes"); got != nil {
			t.Fatalf("expected Shopify collection twin to reject %q, got %+v", host, got)
		}
		if got := ResolveCustomDomainWooCommerceProductTwinURL("https://" + host + "/product/frame"); got != nil {
			t.Fatalf("expected WooCommerce product twin to reject %q, got %+v", host, got)
		}
		if got := ResolveCustomDomainWooCommerceCatalogTwinURL("https://" + host + "/product-category/helmets"); got != nil {
			t.Fatalf("expected WooCommerce catalog twin to reject %q, got %+v", host, got)
		}
		// Malformed percent escape fallback branch must also reject unsafe hostnames.
		if got := ResolveCustomDomainShopifyProductTwinURL("https://" + host + "/products/%ZZbad"); got != nil {
			t.Fatalf("expected Shopify fallback branch to reject %q, got %+v", host, got)
		}
		if got := ResolveCustomDomainWooCommerceProductTwinURL("https://" + host + "/product/%ZZbad"); got != nil {
			t.Fatalf("expected WooCommerce fallback branch to reject %q, got %+v", host, got)
		}
	}

	if got := ResolveCustomDomainShopifyProductTwinURL("https://customshop.example.com/products/summit-hat"); got == nil || got.JSONURL != "https://customshop.example.com/products/summit-hat.json" {
		t.Fatalf("expected valid public Shopify custom-domain product twin, got %+v", got)
	}
	if got := ResolveCustomDomainShopifyCollectionTwinURL("https://customshop.example.com/collections/bikes"); got == nil || got.JSONURL == "" {
		t.Fatalf("expected valid public Shopify custom-domain collection twin, got %+v", got)
	}
	if got := ResolveCustomDomainWooCommerceProductTwinURL("https://customshop.example.com/product/frame"); got == nil || got.StoreAPIURL == "" {
		t.Fatalf("expected valid public WooCommerce custom-domain product twin, got %+v", got)
	}
	if got := ResolveCustomDomainWooCommerceCatalogTwinURL("https://customshop.example.com/product-category/helmets"); got == nil || got.StoreAPIURL == "" {
		t.Fatalf("expected valid public WooCommerce custom-domain catalog twin, got %+v", got)
	}
}

func TestShopifyCatalogPauseFloorIsOneSecond(t *testing.T) {
	half := 500
	two := 2000
	if got := computeEffectiveCatalogPauseMs("shopify", 1000, nil); got != 1000 {
		t.Fatalf("default shopify pause = %d, want 1000", got)
	}
	if got := computeEffectiveCatalogPauseMs("shopify", 0, &half); got != 1000 {
		t.Fatalf("shopify floor = %d, want 1000", got)
	}
	if got := computeEffectiveCatalogPauseMs("shopify", 1000, &two); got != 2000 {
		t.Fatalf("a larger requested pause must be kept, got %d", got)
	}
}

func TestFallbackWCDefaultsPauseToStoreConfig(t *testing.T) {
	step := EvaluateCatalogPageResponse(CatalogPageEvalInput{
		CurrentURL:           "https://woo-fallback.example.com/products.json?limit=250&page=1",
		OriginWithCollection: "https://woo-fallback.example.com",
		Platform:             "shopify",
		Fields:               "lean",
		PagesRead:            0,
		Status:               404,
		Outcome:              "ok",
		Headers:              map[string]string{"content-type": "text/html"},
	}, "<!doctype html><html><body>Not Found</body></html>")
	want := StoreConfig("woocommerce").PauseMs
	if step.Action != "fallback_wc" || step.NewPauseMs != want {
		t.Fatalf("fallback_wc = %+v, want Action=fallback_wc NewPauseMs=%d", step, want)
	}
}

func TestMalformedJSONWithExplicitShopifyIsNotChallenged(t *testing.T) {
	step := EvaluateCatalogPageResponse(CatalogPageEvalInput{
		CurrentURL:            "https://shop.example.com/products.json?limit=250&page=1",
		OriginWithCollection:  "https://shop.example.com",
		Platform:              "shopify",
		Fields:                "lean",
		PagesRead:             0,
		Status:                200,
		Outcome:               "ok",
		TriedAutoFallbackToWC: true,
		Headers:               map[string]string{"content-type": "application/json"},
	}, `{"unexpected":true}`)
	if step.Action != "halt" || step.StopReason != "non_json_body" || step.Challenged {
		t.Fatalf("unexpected step for unexpected JSON: %+v, want Action=halt StopReason=non_json_body Challenged=false", step)
	}
}
