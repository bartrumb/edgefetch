package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

func TestAdapterInventoryDeterminismAndCheck(t *testing.T) {
	repoRoot, err := detectRepoRoot(".")
	if err != nil {
		t.Fatalf("detectRepoRoot failed: %v", err)
	}

	// 1. End-to-end --check (gates only; there is no committed inventory) must succeed (exit 0).
	var outBuf, errBuf bytes.Buffer
	if code := runCLI([]string{"--repo-root", repoRoot, "--check"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("expected --check exit code 0, got %d:\nstderr: %s", code, errBuf.String())
	}
	if !strings.Contains(outBuf.String(), "OK: adapter inventory gates pass") {
		t.Fatalf("unexpected --check stdout: %q", outBuf.String())
	}

	// 2. Two independent BuildInventoryReport + render passes must be 100% byte-for-byte deterministic.
	rep1, err := BuildInventoryReport(repoRoot)
	if err != nil {
		t.Fatalf("BuildInventoryReport #1 failed: %v", err)
	}
	json1, err := marshalDeterministicJSON(rep1)
	if err != nil {
		t.Fatalf("marshalDeterministicJSON #1 failed: %v", err)
	}
	md1 := RenderInventoryMarkdown(rep1)

	rep2, err := BuildInventoryReport(repoRoot)
	if err != nil {
		t.Fatalf("BuildInventoryReport #2 failed: %v", err)
	}
	json2, err := marshalDeterministicJSON(rep2)
	if err != nil {
		t.Fatalf("marshalDeterministicJSON #2 failed: %v", err)
	}
	md2 := RenderInventoryMarkdown(rep2)

	// 2b. extract.GoEntrySpanResolver (adapter-where's fallback for span-free inventory input) must resolve every
	// entry point to the exact span the AST analysis computed.
	assertResolverMatchesAST(t, repoRoot, rep1)

	if !bytes.Equal(json1, json2) {
		line, detail := firstDiffLine(json1, json2)
		t.Fatalf("INVENTORY.json generation is non-deterministic across runs (diff at line %d: %s)", line, detail)
	}
	if !bytes.Equal(md1, md2) {
		line, detail := firstDiffLine(md1, md2)
		t.Fatalf("INVENTORY.md generation is non-deterministic across runs (diff at line %d: %s)", line, detail)
	}

	// 3. Enforce LF-only line endings, zero machine paths, and structural invariants.
	if bytes.Contains(json1, []byte("\r\n")) {
		t.Fatal("INVENTORY.json contains CRLF (\\r\\n) bytes")
	}
	if bytes.Contains(md1, []byte("\r\n")) {
		t.Fatal("INVENTORY.md contains CRLF (\\r\\n) bytes")
	}
	for _, needle := range []string{"/mnt/c/", "C:\\", "C:/Users", "BrettBartrum"} {
		if bytes.Contains(json1, []byte(needle)) || bytes.Contains(md1, []byte(needle)) {
			t.Fatalf("inventory output leaked host path %q", needle)
		}
	}
	if rep1.Summary.TotalAdapters < 491 {
		t.Fatalf("expected >= 491 adapters, got %d", rep1.Summary.TotalAdapters)
	}
	if rep1.Summary.DistinctEntryPoints.Total < 600 {
		t.Fatalf("expected >= 600 distinct Go entry points, got %d", rep1.Summary.DistinctEntryPoints.Total)
	}
	if len(rep1.WaveGuardRegexDiffs) == 0 || rep1.Summary.WaveGuardHelperTotalCopies < 10 || rep1.Summary.WaveGuardHelperTotalCopies > 25 {
		t.Fatalf("expected consolidated wave* guard/regex diff audit (10..25 copies), got %d roles / %d copies", len(rep1.WaveGuardRegexDiffs), rep1.Summary.WaveGuardHelperTotalCopies)
	}
	if rep1.ClassifierManualAudit.SampleSize != 20 || len(rep1.ClassifierManualAudit.Samples) != 20 {
		t.Fatalf("expected 20 manual audit samples, got %d", rep1.ClassifierManualAudit.SampleSize)
	}

	for _, ep := range rep1.EntryPoints {
		if strings.Contains(ep.File, "\\") {
			t.Fatalf("entry point %s has non-slash file path %q", ep.ID, ep.File)
		}
		if ep.Expressibility == "" {
			t.Fatalf("entry point %s missing expressibility classification", ep.ID)
		}
	}

}

// assertResolverMatchesAST checks that extract.GoEntrySpanResolver resolves every entry point in rep to the same
// span as the AST analysis (the spans --print-json and INVENTORY.full.json record).
func assertResolverMatchesAST(t *testing.T, repoRoot string, rep *InventoryReport) {
	t.Helper()
	if len(rep.EntryPoints) < 100 {
		t.Fatalf("AST analysis has only %d entry points", len(rep.EntryPoints))
	}
	r := extract.NewGoEntrySpanResolver(repoRoot)
	for _, ep := range rep.EntryPoints {
		start, end := r.Resolve(ep.File, ep.Function)
		if start != ep.StartLine || end != ep.EndLine {
			t.Errorf("%s: resolver %s:%d-%d, AST %s:%d-%d", ep.ID, ep.File, start, end, ep.File, ep.StartLine, ep.EndLine)
		}
	}
}

func TestMinPureDataPctRatchetGate(t *testing.T) {
	repoRoot, err := detectRepoRoot(".")
	if err != nil {
		t.Fatalf("detectRepoRoot failed: %v", err)
	}
	rep, err := BuildInventoryReport(repoRoot)
	if err != nil {
		t.Fatalf("BuildInventoryReport failed: %v", err)
	}
	actualPct := rep.Summary.CombinedRoutes.PureDataPct
	if actualPct <= 0 {
		t.Fatalf("expected positive pureDataPct, got %.2f", actualPct)
	}

	// 1. Threshold <= actualPct succeeds under --check.
	var outBuf, errBuf bytes.Buffer
	if code := runCLI([]string{"--repo-root", repoRoot, "--check", "--min-pure-data-pct=23.0"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("expected --min-pure-data-pct=23.0 to pass (actual %.2f%%), got %d:\nstderr: %s", actualPct, code, errBuf.String())
	}

	// 2. Threshold > actualPct fails with clear error message and exit code 1.
	outBuf.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"--repo-root", repoRoot, "--check", "--min-pure-data-pct=99.9"}, &outBuf, &errBuf); code != 1 {
		t.Fatalf("expected --min-pure-data-pct=99.9 to fail with exit code 1 (actual %.2f%%), got %d:\nstderr: %s", actualPct, code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "is below --min-pure-data-pct=99.90%") {
		t.Fatalf("expected ratchet error message in stderr, got: %q", errBuf.String())
	}

	// 3. Out-of-range flag value returns exit code 2.
	outBuf.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"--repo-root", repoRoot, "--check", "--min-pure-data-pct=-1"}, &outBuf, &errBuf); code != 2 {
		t.Fatalf("expected invalid negative --min-pure-data-pct to return exit code 2, got %d", code)
	}
}

func TestAdapterInventoryCountsDSLV2AsPureDataAndFindsDualLayoutFixtures(t *testing.T) {
	tmpRoot := t.TempDir()
	manifestsDir := filepath.Join(tmpRoot, "internal", "extract", "manifests")
	if err := os.MkdirAll(manifestsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	compiledJSON := `{
  "version": 2,
  "manifests": [
    {
      "id": "pure-v2-demo",
      "name": "Pure V2 Demo",
      "category": "developer",
      "dsl": 2,
      "domains": ["v2demo.example.com"],
      "exampleUrls": ["https://v2demo.example.com/item/1"],
      "routes": [
        {
          "match": {"exactSegments": true, "pathSegments": ["item", "1"]},
          "twin": {"id": "pure-v2-twin", "fetchUrl": "https://v2demo.example.com/api/1.json", "kind": "json", "accept": "application/json"},
          "dslV2": {"source": {"kind": "json"}, "emit": {"titleTemplate": "Demo"}}
        }
      ],
      "htmlRoutes": [
        {
          "id": "pure-v2-html",
          "match": {"exactSegments": true, "pathSegments": ["page", "1"]},
          "mode": "dsl_v2",
          "dslV2": {"source": {"kind": "html"}, "emit": {"titleTemplate": "Demo"}}
        }
      ]
    }
  ]
}`
	if err := os.WriteFile(filepath.Join(manifestsDir, "compiled.json"), []byte(compiledJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	idx := &CodebaseIndex{
		RepoRoot: tmpRoot,
		Funcs:    map[string]*FuncInfo{},
		Packages: map[string]*ParsedPackage{},
	}
	// Stub builtin universal engines so ResolveAllEntryPoints succeeds on minimal index.
	for _, ue := range builtinGoUniversalEngines {
		idx.Funcs[ue.FuncKey] = &FuncInfo{Key: ue.FuncKey, DisplayName: ue.FuncKey, File: "internal/extract/stub.go", StartLine: 1, EndLine: 2, LOC: 2}
	}

	res, err := ResolveAllEntryPoints(idx)
	if err != nil {
		t.Fatalf("ResolveAllEntryPoints: %v", err)
	}
	if res.TwinRoutes.PureData != 1 || res.TwinRoutes.GoBacked != 0 {
		t.Fatalf("expected 1 pureData twin route and 0 Go-backed, got %+v", res.TwinRoutes)
	}
	if res.HTMLRoutes.PureData != 1 || res.HTMLRoutes.GoBacked != 0 {
		t.Fatalf("expected 1 pureData HTML route and 0 Go-backed, got %+v", res.HTMLRoutes)
	}
	if len(res.PureDataAdapters) != 1 || res.AdaptersWithGoCode != 0 {
		t.Fatalf("expected 1 pureDataOnly adapter and 0 Go-backed adapters, got pure=%d go=%d", len(res.PureDataAdapters), res.AdaptersWithGoCode)
	}

	// Verify dual-layout fixture discovery finds both co-located and legacy fixtures.
	colocDir := filepath.Join(tmpRoot, "internal", "extract", "adapters", "developer", "pure-v2-demo", "fixtures")
	legacyDir := filepath.Join(tmpRoot, "hub", "test", "fixtures", "adapters")
	if err := os.MkdirAll(colocDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(colocDir, "default.json"), []byte(`{"adapterId":"pure-v2-demo","mode":"twin","inputUrl":"https://v2demo.example.com/item/1","mockPayload":"{}"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "legacy.json"), []byte(`{"adapterId":"legacy","mode":"twin","inputUrl":"https://legacy.example.com/1","mockPayload":"{}"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	found, err := discoverAdapterFixtures(tmpRoot)
	if err != nil {
		t.Fatalf("discoverAdapterFixtures: %v", err)
	}
	if len(found) != 2 || found[0].relFile != "internal/extract/adapters/developer/pure-v2-demo/fixtures/default.json" || found[1].relFile != "hub/test/fixtures/adapters/legacy.json" {
		t.Fatalf("unexpected discovered fixtures: %#v", found)
	}
}
