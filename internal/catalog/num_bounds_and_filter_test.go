package catalog

import (
	"math"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFiniteBoundsAndNumericConversions(t *testing.T) {
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 0x1p63, -0x1p63 - 2048} {
		if got := convertNumber(bad, math.Trunc); got != nil {
			t.Errorf("convertNumber(%v) = %v, want nil", bad, *got)
		}
		if got := sanitizeSquarespaceTimestamp(bad); got != nil {
			t.Errorf("sanitizeSquarespaceTimestamp(%v) = %v, want nil", bad, *got)
		}
	}
	if got := sanitizeSquarespaceTimestamp(1e18); got != nil {
		t.Errorf("sanitizeSquarespaceTimestamp(1e18) = %v, want nil", *got)
	}
	if got := sanitizeSquarespaceTimestamp(float64(1700000000000)); got == nil || *got != "2023-11-14T22:13:20Z" {
		t.Errorf("sanitizeSquarespaceTimestamp(1700000000000) = %v", got)
	}
	if got := convertNumber(float64(42.9), math.Trunc); got == nil || *got != 42 {
		t.Errorf("convertNumber(42.9) = %v, want 42", got)
	}
	if p, _ := parseSquarespaceMoney(nil, math.Inf(1)); p != nil {
		t.Errorf("parseSquarespaceMoney(nil, +Inf) = %v, want nil", *p)
	}
	if p, _ := parseSquarespaceMoney(map[string]any{"value": math.Inf(1)}, nil); p != nil {
		t.Errorf("parseSquarespaceMoney(value=+Inf) = %v, want nil", *p)
	}
	before := 10
	out, err := FinishRun(FinishRunInput{
		UserID: "owner", RunSummary: map[string]any{"catalogId": "cat_1"},
		AnswerStatus: 200, HasCatalog: true,
		AnswerBody:     map[string]any{"ok": true, "status": "complete", "products": float64(1e30)},
		BeforeProducts: &before, Now: "2026-01-01T00:00:00Z",
	})
	if err != nil || out.Failed {
		t.Fatalf("FinishRun(1e30) failed: %+v err=%v", out, err)
	}
}

func TestCatalogFilterRequiresSingleMatchingVariant(t *testing.T) {
	tr, fl := true, false
	p500, p40, p20 := 500.0, 40.0, 20.0
	recs := []CatalogRecord{
		{
			ProductID: "split",
			Title:     "Split Variants",
			Variants: []CatalogVariantRecord{
				{VariantID: "a", Available: &tr, Price: &p500},
				{VariantID: "b", Available: &fl, Price: &p20},
			},
		},
		{
			ProductID: "match",
			Title:     "Matching Variant",
			Variants: []CatalogVariantRecord{
				{VariantID: "c", Available: &tr, Price: &p40},
				{VariantID: "d", Available: &fl, Price: &p500},
			},
		},
	}
	maxP := 50.0
	page := (CatalogRecordFilter{AvailableOnly: true, MaxPrice: &maxP}).PageOf(recs, CatalogStatusSummary{}, nil)
	if page.MatchedProducts != 1 || len(page.Records) != 1 || page.Records[0].(CatalogRecord).ProductID != "match" {
		t.Fatalf("AvailableOnly+MaxPrice matched %+v, want only product 'match'", page)
	}
	availPage := (CatalogRecordFilter{AvailableOnly: true}).PageOf(recs, CatalogStatusSummary{}, nil)
	if availPage.MatchedProducts != 2 {
		t.Fatalf("AvailableOnly matched %d, want 2", availPage.MatchedProducts)
	}
	pricePage := (CatalogRecordFilter{MaxPrice: &maxP}).PageOf(recs, CatalogStatusSummary{}, nil)
	if pricePage.MatchedProducts != 2 {
		t.Fatalf("MaxPrice matched %d, want 2", pricePage.MatchedProducts)
	}
}

func TestSnapshotNoMutationAndShrinkGuardOverflow(t *testing.T) {
	opts := []CatalogOption{{Name: "Size", Values: nil}}
	rec := CatalogRecord{ProductID: "p1", Title: "Hat", Options: opts}
	_ = ComputeCatalogProductHash(rec)
	if opts[0].Values != nil {
		t.Fatal("ComputeCatalogProductHash mutated caller's Options[0].Values in place")
	}

	if _, _, shrunk := EvaluateShrinkGuard(math.MaxInt, math.MaxInt/2+1); shrunk {
		t.Fatal("EvaluateShrinkGuard(MaxInt, MaxInt/2+1) unexpectedly reported shrink")
	}
	if _, _, shrunk := EvaluateShrinkGuard(math.MaxInt, math.MaxInt/2); !shrunk {
		t.Fatal("EvaluateShrinkGuard(MaxInt, MaxInt/2) failed to report shrink")
	}

	longCJK := strings.Repeat("あ", 30_000) // 90,000 bytes, 30,000 UTF-16 units
	clamped, size := ClampCatalogRecord(CatalogRecord{ProductID: "p2", Title: "CJK", DescriptionText: &longCJK})
	if clamped.DescriptionText == nil || len(*clamped.DescriptionText) > 60_000 || !utf8.ValidString(*clamped.DescriptionText) {
		t.Fatalf("clamped description invalid: len=%d valid=%v", len(*clamped.DescriptionText), utf8.ValidString(*clamped.DescriptionText))
	}
	if size > MaxRecordSerializedBytes {
		t.Fatalf("clamped serialized size %d exceeds %d", size, MaxRecordSerializedBytes)
	}
}
