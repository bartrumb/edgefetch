package catalog

import "testing"

func TestLeanSKUQueryFieldsRankingAndEmptyReason(t *testing.T) {
	skuA, skuB := "SKU-BOOT-01", "SKU-SOCK-99"
	vendor, ptype := "TrailCo", "Footwear"
	avail := true
	price := 120.0
	recTagOnly := CatalogRecord{
		Platform: "shopify", Origin: "https://shop.example", ProductID: "1", Handle: "merino-socks",
		URL: "https://shop.example/products/merino-socks", Title: "Merino Wool Socks",
		Vendor: &vendor, ProductType: &ptype, Tags: []string{"pairs-with-boot"},
		Variants: []CatalogVariantRecord{{VariantID: "v1", SKU: &skuB, Price: &price, Available: &avail}},
	}
	recTitleMatch := CatalogRecord{
		Platform: "shopify", Origin: "https://shop.example", ProductID: "2", Handle: "trail-boot",
		URL: "https://shop.example/products/trail-boot", Title: "All-Weather Trail Boot",
		Vendor: &vendor, ProductType: &ptype, Tags: []string{"outdoor"},
		Variants: []CatalogVariantRecord{{VariantID: "v2", SKU: &skuA, Price: &price, Available: &avail}},
	}

	lean := ProjectLeanCatalogRecord(recTitleMatch)
	if lean.SKU == nil || *lean.SKU != skuA {
		t.Fatalf("expected lean.SKU=%q, got %v", skuA, lean.SKU)
	}

	// Primary visible title/handle/SKU match ranks ahead of tag-only match and reports matchedIn.
	run := CatalogStatusSummary{Platform: "shopify", Fields: "lean"}
	page := (CatalogRecordFilter{Query: "boot", Fields: "lean"}).PageOf([]CatalogRecord{recTagOnly, recTitleMatch}, run, nil)
	if page.MatchedProducts != 2 || len(page.Records) != 2 {
		t.Fatalf("expected 2 matches, got %+v", page)
	}
	first := page.Records[0].(LeanCatalogRecord)
	second := page.Records[1].(LeanCatalogRecord)
	if first.ProductID != "2" || second.ProductID != "1" {
		t.Fatalf("expected title/SKU match first and tag-only second, got %q then %q", first.ProductID, second.ProductID)
	}
	if len(first.MatchedIn) == 0 || first.MatchedIn[0] != "title" || len(second.MatchedIn) != 1 || second.MatchedIn[0] != "tags" {
		t.Fatalf("unexpected matchedIn: first=%v second=%v", first.MatchedIn, second.MatchedIn)
	}

	// queryFields restricts search to specified fields only, including comma-separated entries.
	skuOnly := (CatalogRecordFilter{Query: "boot", QueryFields: []string{"sku"}, Fields: "lean"}).PageOf([]CatalogRecord{recTagOnly, recTitleMatch}, run, nil)
	if skuOnly.MatchedProducts != 1 || skuOnly.Records[0].(LeanCatalogRecord).ProductID != "2" {
		t.Fatalf("expected queryFields:[sku] to match only product 2, got %+v", skuOnly)
	}
	commaFields := (CatalogRecordFilter{Query: "boot", QueryFields: []string{"title, sku"}, Fields: "lean"}).PageOf([]CatalogRecord{recTagOnly, recTitleMatch}, run, nil)
	if commaFields.MatchedProducts != 1 || commaFields.Records[0].(LeanCatalogRecord).ProductID != "2" {
		t.Fatalf("expected comma-separated queryFields to match only product 2, got %+v", commaFields)
	}

	// FinishRun populates emptyReason + note on empty 200 catalog.
	out, err := FinishRun(FinishRunInput{
		UserID:       "owner",
		RunSummary:   map[string]any{"catalogId": "cat_empty", "origin": "https://empty.example", "createdAt": "2026-12-24T00:00:00Z"},
		AnswerStatus: 200,
		HasCatalog:   true,
		AnswerBody:   map[string]any{"ok": true, "status": "complete", "platform": "shopify", "products": float64(0)},
		Now:          "2026-12-24T00:00:01Z",
	})
	if err != nil {
		t.Fatalf("FinishRun: %v", err)
	}
	if out.Summary["emptyReason"] != "endpoint_returned_empty_array" || out.Summary["note"] == nil {
		t.Fatalf("expected emptyReason + note on 0-product complete run, got %+v", out.Summary)
	}
}
