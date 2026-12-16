package extract

import (
	"net/url"
	"testing"
)

// TestSearchspringProductURLs: Searchspring returns store paths. They resolve against the store from the `domain`
// request parameter, never against the API host.
func TestSearchspringProductURLs(t *testing.T) {
	body := `{"pagination":{"totalResults":2},"results":[` +
		`{"uid":"1","sku":"A1","name":"Router Lift","brand":"Rockler","price":"399.99","url":"/rockler-pro-lift-router-lift"},` +
		`{"uid":"2","sku":"B2","name":"Plunge Router","brand":"Bosch","price":"249.00","url":"https://www.rockler.com/bosch-plunge-router"}]}`
	format := func(u string) []map[string]any {
		t.Helper()
		twin, ok := ResolveDeclarativeTwin(u)
		if !ok {
			t.Fatalf("searchspring twin did not resolve for %s", u)
		}
		doc, ok := twin.Format(body)
		if !ok || len(doc.Records) != 2 {
			t.Fatalf("expected 2 records, got ok=%v doc=%+v", ok, doc)
		}
		for _, l := range doc.Links {
			if pu, err := url.Parse(l); err == nil && pu.Hostname() == "api.searchspring.net" {
				t.Fatalf("a product link points at the API host: %s", l)
			}
		}
		return doc.Records
	}

	base := "https://api.searchspring.net/api/search/search.json?siteId=rn129l&q=router&resultsFormat=native"
	recs := format(base + "&domain=" + url.QueryEscape("https://www.rockler.com/search?q=router"))
	if recs[0]["url"] != "https://www.rockler.com/rockler-pro-lift-router-lift" {
		t.Fatalf("path not resolved against the store: %v", recs[0]["url"])
	}
	if recs[1]["url"] != "https://www.rockler.com/bosch-plunge-router" {
		t.Fatalf("absolute URL changed: %v", recs[1]["url"])
	}

	recs = format(base)
	if u, ok := recs[0]["url"]; ok && u != "" {
		t.Fatalf("without a store domain a path must not become a link: %v", u)
	}
	if recs[1]["url"] != "https://www.rockler.com/bosch-plunge-router" {
		t.Fatalf("absolute URL must survive without a domain: %v", recs[1]["url"])
	}
}
