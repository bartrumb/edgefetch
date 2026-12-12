package dsl

import "testing"

func TestNegativeShellTitleAndHeading(t *testing.T) {
	page := func(title, h1 string) string {
		return "<html><head><title>" + title + "</title></head><body><h1>" + h1 + "</h1><p>Body text.</p></body></html>"
	}
	generic := []string{"usa trade online", "brake docs"}
	notFound := []string{"406", "429", "forbidden", "ruling not found", "uh oh!"}
	for _, tc := range []struct {
		title, h1 string
		rejected  bool
	}{
		{"U.S. Census Bureau - USA Trade Online", "USA Trade Online", false},
		{"USA Trade Online", "Import data", true},
		{"", "USA Trade Online", true},
		{"Shimano BR-R4290 caliper", "BR-R4290", false},
		{"Docket 14065", "Docket 14065", false},
		{"Unforbidden City", "Travel", false},
		{"HTTP 406", "", true},
		{"Error (429)", "", true},
		{"Customs rulings", "Ruling not found", true},
		{"Shop", "Uh oh!", true},
		{"Shop", "Page not found", true},
	} {
		if got := CheckNegativeHTMLShell(page(tc.title, tc.h1), "https://example.com/p", generic, notFound, nil); got != tc.rejected {
			t.Errorf("title %q, heading %q: rejected = %v, want %v", tc.title, tc.h1, got, tc.rejected)
		}
	}
}
