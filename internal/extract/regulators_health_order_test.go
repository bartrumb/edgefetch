package extract

import (
	"strings"
	"testing"
)

func TestPriceFileReadsKeysAfterItsPriceList(t *testing.T) {
	raw := `{"standard_charge_information":[{"description":"Office visit","standard_charges":[{"gross_charge":120}]}],
		"hospital_name":"Example General Hospital","last_updated_on":"2026-01-02"}`
	doc, ok := regulatorsHealthFormatCMSMRFJSON([]byte(raw), "https://example.test/standardcharges.json")
	if !ok {
		t.Fatal("not read as a price file")
	}
	if !strings.Contains(doc.Title, "Example General Hospital") {
		t.Errorf("title = %q", doc.Title)
	}
	if !strings.Contains(doc.Markdown, "Office visit") || !strings.Contains(doc.Markdown, "2026-01-02") {
		t.Errorf("markdown = %s", doc.Markdown)
	}
}
