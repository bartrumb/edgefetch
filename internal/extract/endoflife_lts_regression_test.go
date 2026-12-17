package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestEndOfLifeLegacyLTSColumnLabels guards the legacy /api/<product>.json formatter: `lts` is a boolean or the
// date a cycle became LTS. A false `lts` must read "No" (not the EOL-column wording "Supported (false)"), true must
// read "Yes", and a date must stay a date. Records stay 1:1 with table rows.
func TestEndOfLifeLegacyLTSColumnLabels(t *testing.T) {
	yp := resolveManifestPath("endoflife-date")
	rawYAML, err := os.ReadFile(yp)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	man, err := ParseDeclarativeYAMLManifest(rawYAML)
	if err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	rawFx, err := os.ReadFile(filepath.Join(filepath.Dir(yp), "fixtures", "api-product-json.json"))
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
		t.Fatal("expected endoflife-date legacy JSON twin to format")
	}
	if strings.Contains(doc.Markdown, "| Supported (false) |\n") || strings.HasSuffix(doc.Markdown, "| Supported (false) |") {
		t.Fatalf("LTS column still renders false as \"Supported (false)\":\n%s", doc.Markdown)
	}
	if !strings.Contains(doc.Markdown, "| 3.15 | 2026-10-09 | 2031-10-31 | 3.15.2 | No |") {
		t.Fatalf("expected lts=false to render as No:\n%s", doc.Markdown)
	}
	rows := 0
	for _, l := range strings.Split(doc.Markdown, "\n") {
		if strings.HasPrefix(l, "| ") && !strings.HasPrefix(l, "| Cycle ") && !strings.HasPrefix(l, "| --- ") {
			rows++
		}
	}
	if rows != len(doc.Records) {
		t.Fatalf("table rows %d != records %d", rows, len(doc.Records))
	}

	// Boolean true and LTS-start dates (nodejs-style cycles).
	lts := `[{"cycle":"24","releaseDate":"2025-05-06","eol":"2028-04-30","latest":"24.23.0","lts":"2025-10-28"},` +
		`{"cycle":"23","releaseDate":"2024-10-16","eol":"2025-06-01","latest":"23.11.1","lts":false},` +
		`{"cycle":"9","releaseDate":"2019-01-01","eol":true,"latest":"9.0.1","lts":true}]`
	u := "https://endoflife.date/api/examplejs.json"
	d2, ok := FormatTwinOnManifest(man, u, lts, u)
	if !ok || d2 == nil {
		t.Fatal("expected synthetic legacy payload to format")
	}
	for _, want := range []string{
		"| 24 | 2025-05-06 | 2028-04-30 | 24.23.0 | 2025-10-28 |",
		"| 23 | 2024-10-16 | 2025-06-01 | 23.11.1 | No |",
		"| 9 | 2019-01-01 | EOL (true) | 9.0.1 | Yes |",
	} {
		if !strings.Contains(d2.Markdown, want) {
			t.Fatalf("missing %q:\n%s", want, d2.Markdown)
		}
	}
}
