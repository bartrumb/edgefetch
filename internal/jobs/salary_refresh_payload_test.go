package jobs

import (
	"reflect"
	"testing"
)

func TestSalaryRequestRefreshJobsPayload(t *testing.T) {
	req := SalaryRequest{
		Title:    "Senior Software Engineer",
		Location: "Austin, TX",
		Company:  "Cloudflare",
	}
	got := req.RefreshJobsPayload()
	want := map[string]any{
		"query":          "Senior Software Engineer",
		"limit":          50,
		"includeBuiltIn": false,
		"locations":      []any{"Austin, TX"},
		"company":        "Cloudflare",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("RefreshJobsPayload() = %#v, want %#v", got, want)
	}

	minimal := (&SalaryRequest{Title: "Staff Engineer"}).RefreshJobsPayload()
	if _, hasLoc := minimal["locations"]; hasLoc {
		t.Fatalf("unexpected locations key for empty Location: %#v", minimal)
	}
	if _, hasCompany := minimal["company"]; hasCompany {
		t.Fatalf("unexpected company key for empty Company: %#v", minimal)
	}
}
