package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestFREDSeriesHTMLNoChromeAndNamedObservationColumns guards the keyless fred.stlouisfed.org/series/<id> HTML
// fallback on a recorded live page: the "Explore Our Apps" waffle-menu blurbs (rendered twice, desktop + mobile)
// must not leak into the body, and the header-less #recent-obs table must render as "Period | Value" instead of
// promoting the first observation to a header row with a synthetic "Col 3" column.
func TestFREDSeriesHTMLNoChromeAndNamedObservationColumns(t *testing.T) {
	yp := resolveManifestPath("fred")
	rawYAML, err := os.ReadFile(yp)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	man, err := ParseDeclarativeYAMLManifest(rawYAML)
	if err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	rawFx, err := os.ReadFile(filepath.Join(filepath.Dir(yp), "fixtures", "series-html.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fx struct {
		InputURL    string `json:"inputUrl"`
		MockPayload string `json:"mockPayload"`
	}
	if err := json.Unmarshal(rawFx, &fx); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}

	res, ok := ExtractHTMLOnManifest(man, fx.MockPayload, fx.InputURL, "", nil)
	if !ok || res == nil {
		t.Fatal("expected fred HTML route to extract the recorded series page")
	}
	md := res.Markdown
	for _, chrome := range []string{
		"Tools and resources to find and use economic data worldwide",
		"U.S. financial, economic, and banking history",
		"Vintages of economic data from specific dates in history",
		"View banking market concentrations and perform HHI analysis",
	} {
		if strings.Contains(md, chrome) {
			t.Fatalf("site chrome %q leaked into body:\n%s", chrome, md)
		}
	}
	if strings.Contains(md, "Col 3") || strings.Contains(md, "| Q3 2026: | 33,056.203 |") {
		t.Fatalf("observation table still uses first data row / synthetic header:\n%s", md)
	}
	for _, want := range []string{"| Period | Value |", "| Q3 2026 | 33,056.203 |", "| Q3 2025 | 31,180.493 |", "Billions of Dollars, Seasonally Adjusted Annual Rate"} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "View All") {
		t.Fatalf("navigation row leaked into observation table:\n%s", md)
	}
}
