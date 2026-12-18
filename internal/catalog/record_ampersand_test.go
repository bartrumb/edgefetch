package catalog

import "testing"

// Records are data: a brand called "Salt & Stone" is shown, and filtered, by its name.
func TestCatalogRecordsDecodeAmpersand(t *testing.T) {
	vendor := "Salt &amp; Stone"
	sku := "S&amp;S-1"
	stored := []CatalogRecord{{Title: "Wash &amp; Balm", Vendor: &vendor, Tags: []string{"skin", "bath &amp; body"},
		Options: []CatalogOption{{Name: "Size &amp; Scent", Values: []string{"M &amp; Fig"}}}, Variants: []CatalogVariantRecord{{SKU: &sku}}}}
	got := CatalogRecordFilter{Vendors: []string{"salt & stone"}}.PageOf(stored, CatalogStatusSummary{}, nil).Records
	if len(got) != 1 {
		t.Fatalf("got %d records", len(got))
	}
	r := got[0].(CatalogRecord)
	if r.Title != "Wash & Balm" || *r.Vendor != "Salt & Stone" || r.Tags[1] != "bath & body" || r.Options[0].Name != "Size & Scent" || r.Options[0].Values[0] != "M & Fig" || *r.Variants[0].SKU != "S&S-1" {
		t.Errorf("not decoded: %+v", r)
	}
	if stored[0].Title != "Wash &amp; Balm" || vendor != "Salt &amp; Stone" || stored[0].Tags[1] != "bath &amp; body" {
		t.Errorf("the stored record changed: %+v", stored[0])
	}
}
