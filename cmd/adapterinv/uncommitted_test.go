package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The inventory is generated, never committed: every adapter migration changed its per-entry content, so a
// committed copy conflicted on nearly every main merge. --check therefore enforces the gates on a freshly built
// report and must neither need nor write any inventory file.
func TestCheckNeedsNoInventoryFiles(t *testing.T) {
	repoRoot, err := detectRepoRoot(".")
	if err != nil {
		t.Fatalf("detectRepoRoot failed: %v", err)
	}
	tmpDir := t.TempDir()
	jsonPath := filepath.Join(tmpDir, "INVENTORY.json")
	mdPath := filepath.Join(tmpDir, "INVENTORY.md")

	var outBuf, errBuf bytes.Buffer
	if code := runCLI([]string{"--repo-root", repoRoot, "--json-out", jsonPath, "--md-out", mdPath, "--check"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("--check with no inventory files: exit %d\nstderr: %s", code, errBuf.String())
	}
	if !strings.Contains(outBuf.String(), "OK: adapter inventory gates pass") {
		t.Fatalf("unexpected --check stdout: %q", outBuf.String())
	}
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("--check wrote %d file(s); it must not write the inventory", len(entries))
	}

	// The ratchet still fails --check without any file on disk.
	outBuf.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"--repo-root", repoRoot, "--check", "--min-pure-data-pct=99.5"}, &outBuf, &errBuf); code == 0 {
		t.Fatal("expected --check to fail when --min-pure-data-pct is above the current share")
	}
	if !strings.Contains(errBuf.String(), "below --min-pure-data-pct") {
		t.Fatalf("unexpected ratchet stderr: %s", errBuf.String())
	}
}

// --print-json is how tooling (README #L links, adapter:where, tests) gets the inventory without a committed file:
// the full report, line spans included, on stdout, and nothing written to disk.
func TestPrintJSONEmitsFullInventoryWithoutWriting(t *testing.T) {
	repoRoot, err := detectRepoRoot(".")
	if err != nil {
		t.Fatalf("detectRepoRoot failed: %v", err)
	}
	tmpDir := t.TempDir()
	var outBuf, errBuf bytes.Buffer
	args := []string{"--repo-root", repoRoot, "--json-out", filepath.Join(tmpDir, "INVENTORY.json"), "--md-out", filepath.Join(tmpDir, "INVENTORY.md"), "--print-json"}
	if code := runCLI(args, &outBuf, &errBuf); code != 0 {
		t.Fatalf("--print-json: exit %d\nstderr: %s", code, errBuf.String())
	}
	if entries, _ := os.ReadDir(tmpDir); len(entries) != 0 {
		t.Fatalf("--print-json wrote %d file(s); it must only print", len(entries))
	}
	var inv struct {
		Summary struct {
			CombinedRoutes struct {
				PureData *int `json:"pureData"`
			} `json:"combinedRoutes"`
		} `json:"summary"`
		EntryPoints []struct {
			ID        string `json:"id"`
			StartLine int    `json:"startLine"`
			EndLine   int    `json:"endLine"`
		} `json:"entryPoints"`
	}
	if err := json.Unmarshal(outBuf.Bytes(), &inv); err != nil {
		t.Fatalf("--print-json output is not JSON: %v", err)
	}
	if inv.Summary.CombinedRoutes.PureData == nil || *inv.Summary.CombinedRoutes.PureData <= 0 {
		t.Fatal("--print-json output has no summary.combinedRoutes.pureData")
	}
	if len(inv.EntryPoints) < 600 {
		t.Fatalf("--print-json output has %d entry points, want >= 600", len(inv.EntryPoints))
	}
	for _, ep := range inv.EntryPoints {
		if ep.StartLine <= 0 || ep.EndLine < ep.StartLine {
			t.Fatalf("entry point %s has no line span (%d-%d) in --print-json output", ep.ID, ep.StartLine, ep.EndLine)
		}
	}
}

// Nothing under docs/adapters/INVENTORY* may be tracked again; the files are local, generated output.
func TestInventoryFilesAreGitIgnored(t *testing.T) {
	repoRoot, err := detectRepoRoot(".")
	if err != nil {
		t.Fatalf("detectRepoRoot failed: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(repoRoot, ".gitignore"))
	if err != nil {
		t.Fatalf("read .gitignore: %v", err)
	}
	lines := map[string]bool{}
	for _, l := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		lines[strings.TrimSpace(l)] = true
	}
	for _, want := range []string{"docs/adapters/INVENTORY.json", "docs/adapters/INVENTORY.md", "docs/adapters/INVENTORY.full.json", "docs/adapters/INVENTORY.full.md"} {
		if !lines[want] {
			t.Errorf(".gitignore does not ignore %s", want)
		}
	}
}
