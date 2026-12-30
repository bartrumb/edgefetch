package extract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadAdapterManifestForTest(t *testing.T, relPath string) *DeclarativeAdapterManifest {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("adapters", relPath, "adapter.yaml"))
	if err != nil {
		t.Fatalf("read %s/adapter.yaml: %v", relPath, err)
	}
	m, err := ParseDeclarativeYAMLManifest(raw)
	if err != nil {
		t.Fatalf("parse %s/adapter.yaml: %v", relPath, err)
	}
	reg := &declarativeRegistry{byHost: make(map[string][]*DeclarativeAdapterManifest)}
	if err := registerManifestInRegistry(reg, m, map[string]bool{}, map[string]string{}); err != nil {
		t.Fatalf("register %s/adapter.yaml: %v", relPath, err)
	}
	m.ensureRoutes()
	return m
}

func TestWebCompatDataCanIUseSelectsLowestNumericVersion(t *testing.T) {
	m := loadAdapterManifestForTest(t, "developer/web-compat-data")
	match, ok := ResolveTwinOnValidatedManifestWithOptions(m, "https://raw.githubusercontent.com/Fyrd/caniuse/main/features-json/css-grid.json", DeclarativeResolveOptions{})
	if !ok {
		t.Fatalf("expected caniuse twin match")
	}
	payload := `{
		"title": "CSS Grid Layout",
		"description": "Two-dimensional grid layout system.",
		"status": "cr",
		"usage_perc_y": 97.5,
		"stats": {
			"chrome": {"56": "n", "57": "y", "100": "y", "130": "y"},
			"firefox": {"52": "y", "100": "y"},
			"safari": {"10.1": "y", "18": "y"}
		}
	}`
	doc, ok := match.Format(payload)
	if !ok || doc == nil {
		t.Fatalf("expected caniuse payload to format")
	}
	if !strings.Contains(doc.Markdown, "Supported (57+)") {
		t.Fatalf("expected Chrome support starting at 57+, got:\n%s", doc.Markdown)
	}
	if strings.Contains(doc.Markdown, "Supported (100+)") {
		t.Fatalf("lexicographic sort bug: emitted Supported (100+) instead of 57+:\n%s", doc.Markdown)
	}
}

func TestSBADSBSLoansDoesNotEmitMedicaidNADAC(t *testing.T) {
	m := loadAdapterManifestForTest(t, "finance/sba-dsbs-loans")
	match, ok := ResolveTwinOnValidatedManifestWithOptions(m, "https://data.sba.gov/api/1/datastore/query/abc-123/0", DeclarativeResolveOptions{})
	if !ok {
		t.Fatalf("expected data.sba.gov datastore query match")
	}
	payload := `{"count":1,"results":[{"ndc_description":"SAMPLE","nadac_per_unit":"1.00","loan_program":"7(a)"}]}`
	doc, ok := match.Format(payload)
	if !ok || doc == nil {
		t.Fatalf("expected SBA datastore query to format")
	}
	if strings.Contains(doc.Markdown, "Medicaid NADAC") {
		t.Fatalf("sba-dsbs-loans must not emit Medicaid NADAC variant:\n%s", doc.Markdown)
	}
	if !strings.Contains(doc.Markdown, "SBA Open Data") {
		t.Fatalf("expected SBA Open Data heading, got:\n%s", doc.Markdown)
	}
}

func TestUniversalAdaptersDoNotHijackUnrelatedDomains(t *testing.T) {
	saleor := loadAdapterManifestForTest(t, "commerce-social/saleor")
	cms := loadAdapterManifestForTest(t, "research-health/cms-price-transparency")

	if m, ok := ResolveTwinOnValidatedManifestWithOptions(saleor, "https://unrelated.example/graphql", DeclarativeResolveOptions{}); ok {
		t.Fatalf("saleor must not hijack unrelated /graphql endpoint, matched %+v", m)
	}
	if m, ok := ResolveTwinOnValidatedManifestWithOptions(saleor, "https://storefront1.saleor.cloud/graphql/", DeclarativeResolveOptions{}); !ok || m.ID != "saleor" {
		t.Fatalf("saleor should match storefront1.saleor.cloud/graphql/, got ok=%v m=%+v", ok, m)
	}

	if m, ok := ResolveTwinOnValidatedManifestWithOptions(cms, "https://docs.example/search-index.json", DeclarativeResolveOptions{}); ok {
		t.Fatalf("cms-price-transparency must not hijack generic search-index.json, matched %+v", m)
	}
	if m, ok := ResolveTwinOnValidatedManifestWithOptions(cms, "https://docs.example/table-of-contents.json", DeclarativeResolveOptions{}); ok {
		t.Fatalf("cms-price-transparency must not hijack generic table-of-contents.json, matched %+v", m)
	}
	if m, ok := ResolveTwinOnValidatedManifestWithOptions(cms, "https://payer.example/transparency-in-coverage/2026_index.json", DeclarativeResolveOptions{}); !ok || m.ID != "cms-price-transparency" {
		t.Fatalf("cms-price-transparency should match transparency-in-coverage index, got ok=%v m=%+v", ok, m)
	}
}

func TestGooglePlacesCapturesTextQueryOutsideAnyOf(t *testing.T) {
	m := loadAdapterManifestForTest(t, "commerce-social/google-places")
	match, ok := ResolveTwinOnValidatedManifestWithOptions(m, "https://places.googleapis.com/v1/places:searchText?textQuery=coffee+shop", DeclarativeResolveOptions{})
	if !ok {
		t.Fatalf("expected google-places searchText route match")
	}
	if !strings.Contains(match.RequestBody, `"textQuery":"coffee shop"`) {
		t.Fatalf("expected RequestBody to carry captured textQuery, got %q", match.RequestBody)
	}
}

func TestDocsRsSafePathAndReverbUPCConditions(t *testing.T) {
	docsRs := loadAdapterManifestForTest(t, "developer/docs-rs")
	html := `<!doctype html><html><head><title>serde - Rust</title></head><body><main><h1>Crate serde</h1><p>A generic serialization and deserialization framework for Rust data structures with zero-copy support.</p></main></body></html>`
	if res, ok := ExtractHTMLOnValidatedManifest(docsRs, html, "https://docs.rs/crate/serde/~/source", "", nil); ok || res != nil {
		t.Fatalf("docs-rs must reject /~ path via safePath guard, got %+v", res)
	}
	if res, ok := ExtractHTMLOnValidatedManifest(docsRs, html, "https://docs.rs/serde/latest/serde/", "", nil); !ok || res == nil {
		t.Fatalf("docs-rs must accept normal crate docs path")
	}

	reverb := loadAdapterManifestForTest(t, "commerce-social/reverb")
	match, ok := ResolveTwinOnValidatedManifestWithOptions(reverb, "https://reverb.com/item/123456-demo-guitar", DeclarativeResolveOptions{})
	if !ok {
		t.Fatalf("expected reverb twin match")
	}
	badUPC := `{"id":123456,"title":"Demo Guitar","make":"Fender","model":"Strat","upc":"12345.6789","price":{"display":"$999.00"},"condition":{"display_name":"Mint"}}`
	docBad, ok := match.Format(badUPC)
	if !ok || docBad == nil {
		t.Fatalf("expected reverb listing with invalid UPC to still format")
	}
	if strings.Contains(docBad.Markdown, "12345.6789") {
		t.Fatalf("reverb must reject dotted invalid UPC, got:\n%s", docBad.Markdown)
	}
	goodUPC := `{"id":123456,"title":"Demo Guitar","make":"Fender","model":"Strat","upc":"012345678901","price":{"display":"$999.00"},"condition":{"display_name":"Mint"}}`
	docGood, ok := match.Format(goodUPC)
	if !ok || docGood == nil || !strings.Contains(docGood.Markdown, "012345678901") {
		t.Fatalf("reverb must keep valid 12-digit UPC, got ok=%v doc=%+v", ok, docGood)
	}
}
