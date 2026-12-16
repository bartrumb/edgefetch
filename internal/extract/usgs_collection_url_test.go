package extract

import "testing"

// TestUSGSCollectionRecordURL: each OGC collection record links to the collection itself, not the API root that the
// live service lists first.
func TestUSGSCollectionRecordURL(t *testing.T) {
	twin, ok := ResolveDeclarativeTwin("https://api.waterdata.usgs.gov/ogcapi/v0/collections?f=json")
	if !ok {
		t.Fatal("usgs-water twin did not resolve")
	}
	body := `{"collections":[{"id":"latest-continuous","title":"Latest continuous","itemType":"feature","links":[` +
		`{"rel":"root","href":"https://api.waterdata.usgs.gov/ogcapi/v1?f=json"},` +
		`{"rel":"root","href":"https://api.waterdata.usgs.gov/ogcapi/v1?f=html"},` +
		`{"rel":"self","href":"https://api.waterdata.usgs.gov/ogcapi/v1/collections/latest-continuous?f=json"},` +
		`{"rel":"items","href":"https://api.waterdata.usgs.gov/ogcapi/v1/collections/latest-continuous/items?f=json"}]},` +
		`{"id":"daily","title":"Daily","itemType":"feature","links":[{"rel":"root","href":"https://api.waterdata.usgs.gov/ogcapi/v1?f=json"}]}]}`
	doc, ok := twin.Format(body)
	if !ok || len(doc.Records) != 2 {
		t.Fatalf("expected 2 records, got ok=%v doc=%+v", ok, doc)
	}
	if got := doc.Records[0]["url"]; got != "https://api.waterdata.usgs.gov/ogcapi/v1/collections/latest-continuous?f=json" {
		t.Fatalf("record url = %v, want the collection's self link", got)
	}
	if got := doc.Records[1]["url"]; got != "https://api.waterdata.usgs.gov/ogcapi/v1?f=json" {
		t.Fatalf("without a self link the first link stays: %v", got)
	}
}
