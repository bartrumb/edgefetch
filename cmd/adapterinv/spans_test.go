package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// assertSpansJSONMatchesAST checks that `--spans-json` resolves every entry point in the committed INVENTORY.json to
// the same span as the AST analysis in rep (the spans INVENTORY.full.json records).
func assertSpansJSONMatchesAST(t *testing.T, repoRoot string, rep *InventoryReport) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	if code := runCLI([]string{"--repo-root", repoRoot, "--spans-json"}, &outBuf, &errBuf); code != 0 {
		t.Fatalf("--spans-json exit %d: %s", code, errBuf.String())
	}
	if errBuf.Len() != 0 {
		t.Fatalf("--spans-json warned on the committed inventory: %s", errBuf.String())
	}
	var got spansJSON
	if err := json.Unmarshal(outBuf.Bytes(), &got); err != nil {
		t.Fatalf("--spans-json output is not JSON: %v", err)
	}
	if len(rep.EntryPoints) < 100 || len(got.EntryPoints) != len(rep.EntryPoints) {
		t.Fatalf("--spans-json resolved %d entry points, AST analysis has %d", len(got.EntryPoints), len(rep.EntryPoints))
	}
	for _, ep := range rep.EntryPoints {
		s, ok := got.EntryPoints[ep.ID]
		if !ok {
			t.Errorf("%s: missing from --spans-json", ep.ID)
			continue
		}
		if s.File != ep.File || s.StartLine != ep.StartLine || s.EndLine != ep.EndLine {
			t.Errorf("%s: --spans-json %s:%d-%d, AST %s:%d-%d", ep.ID, s.File, s.StartLine, s.EndLine, ep.File, ep.StartLine, ep.EndLine)
		}
	}
}

func TestSpansJSONReportsUnresolvedEntryPoints(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "internal", "extract"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package extract\n\nfunc formatSyntheticGo(raw string) string {\n\tswitch raw {\n\tcase \"a_json\":\n\t\treturn \"a\"\n\t}\n\treturn \"\"\n}\n"
	if err := os.WriteFile(filepath.Join(root, "internal", "extract", "synthetic.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	inv := `{"entryPoints":[` +
		`{"id":"fn","file":"internal/extract/synthetic.go","function":"formatSyntheticGo"},` +
		`{"id":"case","file":"internal/extract/synthetic.go","function":"formatSyntheticGo[case:a_json]"},` +
		`{"id":"gone","file":"internal/extract/synthetic.go","function":"renamedAway"}]}`
	invPath := filepath.Join(root, "INVENTORY.json")
	if err := os.WriteFile(invPath, []byte(inv), 0o644); err != nil {
		t.Fatal(err)
	}
	var outBuf, errBuf bytes.Buffer
	if err := writeEntrySpansJSON(root, invPath, &outBuf, &errBuf); err != nil {
		t.Fatal(err)
	}
	want := `{"entryPoints":{"case":{"file":"internal/extract/synthetic.go","startLine":5,"endLine":6},"fn":{"file":"internal/extract/synthetic.go","startLine":3,"endLine":9}}}` + "\n"
	if outBuf.String() != want {
		t.Fatalf("got  %s\nwant %s", outBuf.String(), want)
	}
	if !strings.Contains(errBuf.String(), "gone") {
		t.Fatalf("expected a warning naming the unresolved entry point, got %q", errBuf.String())
	}
}
