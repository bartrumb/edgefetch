package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdapterInventoryDeterminismAndCheck(t *testing.T) {
	repoRoot, err := detectRepoRoot(".")
	if err != nil {
		t.Fatalf("detectRepoRoot failed: %v", err)
	}

	// 1. End-to-end --check against committed docs/adapters/INVENTORY.{json,md} must succeed (exit 0).
	var outBuf, errBuf bytes.Buffer
	if code := runCLI([]string{"--repo-root", repoRoot, "--check"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("expected --check exit code 0 on committed inventory, got %d:\nstderr: %s", code, errBuf.String())
	}
	if !strings.Contains(outBuf.String(), "OK: adapter inventory is fresh") {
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
	if rep1.Summary.DistinctEntryPoints.Total < 700 {
		t.Fatalf("expected >= 700 distinct Go entry points, got %d", rep1.Summary.DistinctEntryPoints.Total)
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

	// 4. Verify --check fails with non-zero exit code when stale, CRLF-drifted, or missing!
	tmpDir := t.TempDir()
	tmpJSON := filepath.Join(tmpDir, "INVENTORY.json")
	tmpMD := filepath.Join(tmpDir, "INVENTORY.md")

	if err := os.WriteFile(tmpJSON, json1, 0o644); err != nil {
		t.Fatalf("write tmpJSON: %v", err)
	}
	if err := os.WriteFile(tmpMD, md1, 0o644); err != nil {
		t.Fatalf("write tmpMD: %v", err)
	}

	// Fresh temp copies -> exit 0
	outBuf.Reset()
	errBuf.Reset()
	if code := checkInventoryFiles(tmpJSON, tmpMD, json1, md1, &outBuf, &errBuf, rep1); code != 0 {
		t.Fatalf("expected exit 0 on fresh temp files, got %d: %s", code, errBuf.String())
	}

	// Case A: Mutated INVENTORY.json -> exit 1 via full runCLI(--check)
	staleJSON := append([]byte(nil), json1...)
	staleJSON[len(staleJSON)/2] ^= 0x01
	if err := os.WriteFile(tmpJSON, staleJSON, 0o644); err != nil {
		t.Fatalf("write staleJSON: %v", err)
	}
	outBuf.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"--repo-root", repoRoot, "--json-out", tmpJSON, "--md-out", tmpMD, "--check"}, &outBuf, &errBuf); code == 0 {
		t.Fatal("expected non-zero exit code from runCLI --check when INVENTORY.json is stale, got 0")
	}
	if !strings.Contains(errBuf.String(), "STALE: docs/adapters/INVENTORY.json") {
		t.Fatalf("expected STALE error message for INVENTORY.json, got: %s", errBuf.String())
	}

	// Restore JSON, mutate Markdown -> exit 1
	if err := os.WriteFile(tmpJSON, json1, 0o644); err != nil {
		t.Fatalf("restore tmpJSON: %v", err)
	}
	staleMD := append([]byte(nil), md1...)
	staleMD = append(staleMD, []byte("\n<!-- drift -->\n")...)
	if err := os.WriteFile(tmpMD, staleMD, 0o644); err != nil {
		t.Fatalf("write staleMD: %v", err)
	}
	outBuf.Reset()
	errBuf.Reset()
	if code := checkInventoryFiles(tmpJSON, tmpMD, json1, md1, &outBuf, &errBuf, rep1); code == 0 {
		t.Fatal("expected non-zero exit code when INVENTORY.md is stale, got 0")
	}

	// Case C: CRLF line-ending drift -> exit 1
	crlfMD := bytes.ReplaceAll(md1, []byte("\n"), []byte("\r\n"))
	if err := os.WriteFile(tmpMD, crlfMD, 0o644); err != nil {
		t.Fatalf("write crlfMD: %v", err)
	}
	outBuf.Reset()
	errBuf.Reset()
	if code := checkInventoryFiles(tmpJSON, tmpMD, json1, md1, &outBuf, &errBuf, rep1); code == 0 {
		t.Fatal("expected non-zero exit code when INVENTORY.md has CRLF line endings, got 0")
	}

	// Case D: Missing file -> exit 1
	if err := os.Remove(tmpJSON); err != nil {
		t.Fatalf("remove tmpJSON: %v", err)
	}
	outBuf.Reset()
	errBuf.Reset()
	if code := checkInventoryFiles(tmpJSON, tmpMD, json1, md1, &outBuf, &errBuf, rep1); code == 0 {
		t.Fatal("expected non-zero exit code when INVENTORY.json is missing, got 0")
	}
}
