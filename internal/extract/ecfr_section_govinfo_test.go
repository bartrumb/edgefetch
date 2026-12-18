package extract

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// eCFR's robots.txt closes both full-text APIs, so before this route a /current/ section URL returned only the
// search API's one-row heading listing with none of the regulation's text. Production traces then showed the caller
// retrying the closed /api/renderer and /api/versioner paths and getting robots refusals.
func TestECFRSectionReadsGovInfoAnnualText(t *testing.T) {
	const pageURL = "https://www.ecfr.gov/current/title-29/subtitle-B/chapter-XVII/part-1910/subpart-E/section-1910.37"
	tw, ok := ResolveDeclarativeTwin(pageURL)
	if !ok || tw.AdapterID != "ecfr" {
		t.Fatalf("section URL not claimed by ecfr: ok=%v twin=%+v", ok, tw)
	}
	if want := "https://www.govinfo.gov/link/cfr/29/1910?sectionnum=37&year=mostrecent&link-type=xml"; tw.FetchURL != want {
		t.Fatalf("fetch URL = %q, want %q", tw.FetchURL, want)
	}

	for _, tc := range []struct{ url, want string }{
		{"https://www.ecfr.gov/current/title-29/section-1910.1200", "https://www.govinfo.gov/link/cfr/29/1910?sectionnum=1200&year=mostrecent&link-type=xml"},
		{"https://www.ecfr.gov/current/title-40/chapter-I/subchapter-I/part-273/subpart-B/section-273.15", "https://www.govinfo.gov/link/cfr/40/273?sectionnum=15&year=mostrecent&link-type=xml"},
	} {
		got, ok := ResolveDeclarativeTwin(tc.url)
		if !ok || got.FetchURL != tc.want {
			t.Fatalf("%s -> %q (ok=%v), want %q", tc.url, got.FetchURL, ok, tc.want)
		}
	}

	// A section number with no part (no dot) cannot be looked up on GovInfo; it keeps the part search route.
	if got, ok := ResolveDeclarativeTwin("https://www.ecfr.gov/current/title-29/part-1910/section-Appendix"); !ok ||
		!strings.Contains(got.FetchURL, "/api/search/v1/results?") || !strings.Contains(got.FetchURL, "hierarchy%5Bpart%5D=1910") {
		t.Fatalf("dot-less section should fall through to the part search route, got %+v ok=%v", got, ok)
	}

	raw, err := os.ReadFile("adapters/public-records/ecfr/fixtures/current-section.json")
	if err != nil {
		t.Fatal(err)
	}
	fx := mustDecodeECFRFixture(t, raw)
	doc, ok := FormatDeclarativeTwinByURL(pageURL, fx, pageURL)
	if !ok || doc == nil {
		t.Fatalf("GovInfo section XML did not format")
	}
	if !strings.HasPrefix(doc.Title, "29 CFR 1910.37 Maintenance, safeguards") {
		t.Fatalf("title = %q", doc.Title)
	}
	for _, want := range []string{
		"(a) The danger to employees must be minimized. (1) Exit routes must be kept free",
		"marked by a sign reading “Exit.”",
		"Annual edition revised as of 2025-07-01",
		"Title 29 > PART 1910 > Subpart E",
		"**Table G-16—Permissible Noise Exposures 1**",
		"| Duration per day, hours | Sound level dBA slow response |\n|---|---|\n| 8 | 90 |\n| 1 1/2 | 102 |\n| 1/4 or less | 115 |",
	} {
		if !strings.Contains(doc.Markdown, want) {
			t.Fatalf("markdown lacks %q:\n%s", want, doc.Markdown)
		}
	}
	if strings.Contains(doc.Markdown, "<E") || strings.Contains(doc.Markdown, "PRTPAGE") {
		t.Fatalf("markup leaked into markdown:\n%s", doc.Markdown)
	}
	if len(doc.Records) != 1 || doc.Records[0]["citation"] != "29 CFR 1910.37" || doc.Records[0]["editionDate"] != "2025-07-01" {
		t.Fatalf("records = %+v", doc.Records)
	}

	// A GovInfo error page (HTML, no <CFRGRANULE>) must not be presented as the section.
	if doc, ok := FormatDeclarativeTwinByURL(pageURL, "<html><body>Page not found</body></html>", pageURL); ok && doc != nil && strings.Contains(doc.Title, "CFR") {
		t.Fatalf("error page formatted as a section: %+v", doc)
	}
}

func TestAfterFirstDotParamTransform(t *testing.T) {
	for in, want := range map[string]string{"1910.37": "37", "1.6012-2": "6012-2", "273": "", "": ""} {
		if got := applyParamTransformGo(in, "after_first_dot"); got != want {
			t.Fatalf("after_first_dot(%q) = %q, want %q", in, got, want)
		}
	}
}

func mustDecodeECFRFixture(t *testing.T, raw []byte) string {
	t.Helper()
	var fx struct {
		MockPayload string `json:"mockPayload"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil || fx.MockPayload == "" {
		t.Fatalf("fixture: %v", err)
	}
	return fx.MockPayload
}
