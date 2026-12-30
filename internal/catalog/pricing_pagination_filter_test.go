package catalog

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestShopifyVariantAjaxPriceFallbackUsesCents(t *testing.T) {
	isAjaxFalse := false
	rawProduct := map[string]any{
		"id":     float64(101),
		"handle": "trail-jacket",
		"title":  "Trail Jacket",
		"variants": []any{
			// Own has dollar string price, nil compare_at_price; Ajax has cents for both.
			map[string]any{
				"id":               float64(1001),
				"title":            "Small",
				"price":            "19.99",
				"compare_at_price": nil,
			},
			// Own omits price completely; Ajax supplies price and compare_at_price in cents.
			map[string]any{
				"id":    float64(1002),
				"title": "Medium",
			},
			// Own explicitly sets compare_at_price to "0.00"; must not fall back to Ajax compare_at_price.
			map[string]any{
				"id":               float64(1003),
				"title":            "Large",
				"price":            "24.50",
				"compare_at_price": "0.00",
			},
		},
	}

	rec := NormalizeShopifyProductRecord(rawProduct, "https://shop.example.com", &ShopifyNormalizeOptions{
		IsAjaxJS: &isAjaxFalse,
		AjaxVariantsByID: map[string]map[string]any{
			"1001": {"id": float64(1001), "price": float64(1999), "compare_at_price": float64(2999), "available": true},
			"1002": {"id": float64(1002), "price": float64(2150), "compare_at_price": float64(3500), "available": true},
			"1003": {"id": float64(1003), "price": float64(2450), "compare_at_price": float64(4000), "available": false},
		},
	})
	if rec == nil || len(rec.Variants) != 3 {
		t.Fatalf("expected 3 normalized variants, got %+v", rec)
	}

	v0 := rec.Variants[0]
	if v0.Price == nil || *v0.Price != 19.99 {
		t.Errorf("variant 0 price = %v, want 19.99", v0.Price)
	}
	if v0.CompareAt == nil || *v0.CompareAt != 29.99 {
		t.Errorf("variant 0 compare_at_price = %v, want 29.99 (must not inflate 100x)", v0.CompareAt)
	}

	v1 := rec.Variants[1]
	if v1.Price == nil || *v1.Price != 21.50 {
		t.Errorf("variant 1 price = %v, want 21.50 (must parse Ajax fallback in cents)", v1.Price)
	}
	if v1.CompareAt == nil || *v1.CompareAt != 35.00 {
		t.Errorf("variant 1 compare_at_price = %v, want 35.00", v1.CompareAt)
	}

	v2 := rec.Variants[2]
	if v2.Price == nil || *v2.Price != 24.50 {
		t.Errorf("variant 2 price = %v, want 24.50", v2.Price)
	}
	if v2.CompareAt != nil {
		t.Errorf("variant 2 compare_at_price = %v, want nil when own is 0.00", *v2.CompareAt)
	}
}

func TestWooCommercePaginationUsesTotalPagesHeader(t *testing.T) {
	makeWooItems := func(n int) string {
		items := make([]map[string]any, 0, n)
		for i := range n {
			items = append(items, map[string]any{
				"id":   float64(i + 1),
				"name": fmt.Sprintf("Item %d", i+1),
				"slug": fmt.Sprintf("item-%d", i+1),
			})
		}
		b, _ := json.Marshal(items)
		return string(b)
	}

	cfg := DeclarativeCatalogConfig{Platform: "woocommerce", PerPage: 100}
	pageBody := makeWooItems(20) // server caps per_page at 20 even though caller asked for 100

	// 1. With X-WP-TotalPages: 3 on page 1, must NOT stop early despite 20 < 100.
	headersMulti := map[string]string{"X-WP-TotalPages": "3"}
	recs, done, err := CatalogSpecParsePage(cfg, pageBody, "https://store.example.com", "full", headersMulti)
	if err != nil || len(recs) != 20 || done {
		t.Fatalf("page 1 with X-WP-TotalPages=3: len=%d done=%v err=%v, want done=false", len(recs), done, err)
	}
	next1, err := CatalogSpecNextPage(cfg, "https://store.example.com/wp-json/wc/store/v1/products?per_page=100&page=1", pageBody, 0, headersMulti)
	if err != nil || !strings.Contains(next1, "page=2") {
		t.Fatalf("next page from page 1 with X-WP-TotalPages=3 = %q (err=%v), want page=2", next1, err)
	}

	// 2. On page 3 with X-WP-TotalPages: 3, pagination is finished.
	next3, err := CatalogSpecNextPage(cfg, "https://store.example.com/wp-json/wc/store/v1/products?per_page=100&page=3", pageBody, 2, headersMulti)
	if err != nil || next3 != "" {
		t.Fatalf("next page on final page 3/3 = %q (err=%v), want empty", next3, err)
	}

	// 3. With X-WP-TotalPages: 1, done is true on page 1.
	headersOne := map[string]string{"X-WP-TotalPages": "1"}
	_, doneOne, err := CatalogSpecParsePage(cfg, pageBody, "https://store.example.com", "full", headersOne)
	if err != nil || !doneOne {
		t.Fatalf("page 1 with X-WP-TotalPages=1: done=%v err=%v, want done=true", doneOne, err)
	}

	// 4. Without X-WP-TotalPages header, fall back to len(items) < perPage.
	_, doneNoHdr, err := CatalogSpecParsePage(cfg, pageBody, "https://store.example.com", "full", nil)
	if err != nil || !doneNoHdr {
		t.Fatalf("short page without X-WP-TotalPages: done=%v err=%v, want done=true", doneNoHdr, err)
	}
	nextNoHdr, err := CatalogSpecNextPage(cfg, "https://store.example.com/wp-json/wc/store/v1/products?per_page=100&page=1", pageBody, 0, nil)
	if err != nil || nextNoHdr != "" {
		t.Fatalf("short page without X-WP-TotalPages nextURL = %q (err=%v), want empty", nextNoHdr, err)
	}
}

func TestIsBaselineForRequiresMatchingCountry(t *testing.T) {
	baseUS := CatalogStatusSummary{
		CatalogID: "cat_1", Origin: "https://shop.test", Collection: "all", Country: "US", Status: StatusComplete,
	}
	laterUS := CatalogStatusSummary{
		CatalogID: "cat_2", Origin: "https://shop.test", Collection: "all", Country: "US", Status: StatusRunning,
	}
	laterGB := laterUS
	laterGB.Country = "GB"
	laterEmpty := laterUS
	laterEmpty.Country = ""

	if !baseUS.IsBaselineFor(laterUS) {
		t.Fatal("expected matching country run to be baseline")
	}
	if baseUS.IsBaselineFor(laterGB) {
		t.Fatal("different country (US vs GB) must not be a baseline")
	}
	if baseUS.IsBaselineFor(laterEmpty) {
		t.Fatal("different country (US vs empty) must not be a baseline")
	}
}

func TestClampCatalogRecordTruncatesImagesWithoutManyVariants(t *testing.T) {
	imgs := make([]string, 64)
	pad := strings.Repeat("a", 1200)
	for i := range imgs {
		imgs[i] = fmt.Sprintf("https://cdn.example.com/img/%02d/%s.jpg", i, pad)
	}
	rec := CatalogRecord{
		Platform:  "shopify",
		Origin:    "https://shop.example.com",
		ProductID: "p-imgs",
		Title:     "Gallery Product",
		Images:    &imgs,
		Variants:  []CatalogVariantRecord{{VariantID: "v1"}},
	}

	clamped, size := ClampCatalogRecord(rec)
	if clamped.Images == nil || len(*clamped.Images) != 32 {
		t.Fatalf("expected images truncated to 32 even with 1 variant, got %v (size=%d)", clamped.Images, size)
	}
	if len(clamped.Variants) != 1 {
		t.Fatalf("expected single variant preserved, got %d", len(clamped.Variants))
	}
}

func TestQueryFieldsOmittedVsAllInvalid(t *testing.T) {
	sku := "BOOT-42"
	rec := CatalogRecord{
		ProductID: "p1",
		Title:     "Winter Boot",
		Handle:    "winter-boot",
		Variants:  []CatalogVariantRecord{{SKU: &sku}},
	}
	run := CatalogStatusSummary{Platform: "shopify"}

	// Omitted queryFields searches all fields.
	omitted := (CatalogRecordFilter{Query: "boot"}).PageOf([]CatalogRecord{rec}, run, nil)
	if omitted.MatchedProducts != 1 {
		t.Fatalf("omitted queryFields matched %d, want 1", omitted.MatchedProducts)
	}

	// All-invalid queryFields must match nothing (both single-pass and chunked paths).
	for _, bad := range [][]string{{"nonexistent"}, {"foo,bar"}} {
		f := CatalogRecordFilter{Query: "boot", QueryFields: bad}
		page := f.PageOf([]CatalogRecord{rec}, run, nil)
		if page.MatchedProducts != 0 || len(page.Records) != 0 {
			t.Errorf("invalid queryFields=%v (before=nil) matched %d, want 0", bad, page.MatchedProducts)
		}
		chunked := f.PageOf([]CatalogRecord{rec}, run, &RecordsPage{Limit: 50})
		if chunked.MatchedProducts != 0 || len(chunked.Records) != 0 {
			t.Errorf("invalid queryFields=%v (chunked) matched %d, want 0", bad, chunked.MatchedProducts)
		}
	}

	// Mixed invalid + valid queryFields searches only the valid field.
	mixed := (CatalogRecordFilter{Query: "boot-42", QueryFields: []string{"bogus,sku"}}).PageOf([]CatalogRecord{rec}, run, nil)
	if mixed.MatchedProducts != 1 {
		t.Fatalf("mixed queryFields matched %d, want 1", mixed.MatchedProducts)
	}
}
