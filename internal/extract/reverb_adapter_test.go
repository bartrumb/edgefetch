package extract

import (
	"strings"
	"testing"
)

// v2.8.44 live-bench finding #8: Reverb listings whose `model` already starts with the `make` rendered
// "Make / Model: Fender Fender Stratocaster".
func TestReverbMakeModelNotDoublePrefixed(t *testing.T) {
	const listingURL = "https://reverb.com/item/1234567-synthetic-guitar"
	cases := []struct {
		name, make, model, want, notWant string
	}{
		{"model repeats make", "Fender", "Fender Player Stratocaster", "- **Make / Model**: Fender Player Stratocaster\n", "Fender Fender"},
		{"model repeats make case-insensitively", "Gibson", "gibson Les Paul Studio", "- **Make / Model**: gibson Les Paul Studio\n", "Gibson gibson"},
		{"model without make", "Fender", "Stratocaster Knob Set", "- **Make / Model**: Fender Stratocaster Knob Set\n", ""},
		{"make only", "Ibanez", "", "- **Make / Model**: Ibanez\n", ""},
		{"model only", "", "Telecaster Deluxe", "- **Make / Model**: Telecaster Deluxe\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tm, ok := ResolveDeclarativeTwinWithOptions(listingURL, DeclarativeResolveOptions{})
			if !ok || tm == nil || tm.AdapterID != "reverb" {
				t.Fatalf("expected reverb twin for %s, got %+v", listingURL, tm)
			}
			payload := `{"id":1234567,"title":"Synthetic Listing","make":"` + tc.make + `","model":"` + tc.model + `"}`
			doc, ok := tm.Format(payload)
			if !ok || doc == nil {
				t.Fatalf("reverb twin did not format payload %s", payload)
			}
			if !strings.Contains(doc.Markdown+"\n", tc.want) {
				t.Fatalf("missing %q in:\n%s", tc.want, doc.Markdown)
			}
			if tc.notWant != "" && strings.Contains(doc.Markdown, tc.notWant) {
				t.Fatalf("make doubled (%q) in:\n%s", tc.notWant, doc.Markdown)
			}
		})
	}
}

// reverb.com/marketplace?query= resolves to the public listings search API (api.reverb.com/robots.txt allows
// /api/listings?query=; only /api/my/ and per-listing upsell/retargeting/related_articles are disallowed).
func TestReverbMarketplaceSearchTwin(t *testing.T) {
	for _, in := range []string{
		"https://reverb.com/marketplace?query=fender+stratocaster",
		"https://www.reverb.com/marketplace?query=fender%20stratocaster",
	} {
		tm, ok := ResolveDeclarativeTwinWithOptions(in, DeclarativeResolveOptions{})
		if !ok || tm == nil || tm.AdapterID != "reverb" {
			t.Fatalf("expected reverb twin for %s, got %+v", in, tm)
		}
		if want := "https://api.reverb.com/api/listings?query=fender%20stratocaster"; tm.FetchURL != want {
			t.Fatalf("%s: fetchUrl = %q, want %q", in, tm.FetchURL, want)
		}
		doc, ok := tm.Format(`{"total":2,"current_page":1,"total_pages":1,"humanized_params":{"query":"fender stratocaster"},"listings":[{"id":11,"title":"Synthetic Strat A","price":{"amount":"500.00","currency":"USD"},"_links":{"web":{"href":"https://reverb.com/item/11-synthetic-strat-a"}}},{"id":12,"title":"Synthetic Strat B","price":{"amount":"650.00","currency":"USD"},"_links":{"web":{"href":"https://reverb.com/item/12-synthetic-strat-b"}}}]}`)
		if !ok || doc == nil || !strings.Contains(doc.Markdown, "Synthetic Strat B") || !strings.Contains(doc.Title, "fender stratocaster") {
			t.Fatalf("%s: search twin did not format listings: %+v", in, doc)
		}
	}
	for _, in := range []string{
		"https://reverb.com/marketplace",
		"https://reverb.com/marketplace?query=",
		"https://reverb.com/marketplace?query=a&query=b",
	} {
		if tm, ok := ResolveDeclarativeTwinWithOptions(in, DeclarativeResolveOptions{}); ok && tm != nil && tm.AdapterID == "reverb" {
			t.Fatalf("%s must not resolve to the reverb search twin, got %q", in, tm.FetchURL)
		}
	}
}
