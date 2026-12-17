package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestFDICBankFindWebsiteAndAssetsUnits guards two DSL v2 regressions on the recorded live institution payload:
// a bare-host WEBADDR ("www.example.com") must become https://<host> instead of being resolved against the
// api.fdic.gov request URL, and ASSET/DEP (reported in $000s) must render as plain thousands, not "$...00".
func TestFDICBankFindWebsiteAndAssetsUnits(t *testing.T) {
	yp := resolveManifestPath("fdic-bankfind")
	rawYAML, err := os.ReadFile(yp)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	man, err := ParseDeclarativeYAMLManifest(rawYAML)
	if err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	rawFx, err := os.ReadFile(filepath.Join(filepath.Dir(yp), "fixtures", "institution-website.json"))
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

	doc, ok := FormatTwinOnManifest(man, fx.InputURL, fx.MockPayload, fx.InputURL)
	if !ok || doc == nil {
		t.Fatal("expected fdic-bankfind twin to format the recorded institution payload")
	}
	if len(doc.Records) != 1 {
		t.Fatalf("records = %d, want 1", len(doc.Records))
	}
	rec := doc.Records[0]
	if got := rec["website"]; got != "https://www.wellsfargo.com" {
		t.Fatalf("website = %q, want https://www.wellsfargo.com", got)
	}
	for _, l := range doc.Links {
		if strings.Contains(l, "api.fdic.gov/banks/www.") {
			t.Fatalf("link joined bare host onto API URL: %q", l)
		}
	}
	if got := rec["assetsThousands"]; got != "1,914,653,000" {
		t.Fatalf("assetsThousands = %q, want 1,914,653,000", got)
	}
	if got := rec["depositsThousands"]; got != "1,570,107,000" {
		t.Fatalf("depositsThousands = %q, want 1,570,107,000", got)
	}
	if !strings.Contains(doc.Markdown, "| N | 1,914,653,000 |") {
		t.Fatalf("Assets ($000s) cell not plain thousands:\n%s", doc.Markdown)
	}
	if strings.Contains(doc.Markdown, "$1,914") || strings.Contains(doc.Markdown, ".00 |") {
		t.Fatalf("Assets ($000s) still currency-formatted:\n%s", doc.Markdown)
	}
}
