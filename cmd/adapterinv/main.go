package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

func runCLI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("adapterinv", flag.ContinueOnError)
	fs.SetOutput(stderr)

	checkOnly := fs.Bool("check", false, "verify docs/adapters/INVENTORY.{json,md} match generated output byte-for-byte")
	minPureDataPct := fs.Float64("min-pure-data-pct", 0, "fail when summary.combinedRoutes.pureDataPct is below this threshold")
	repoRootFlag := fs.String("repo-root", "", "repository root path (auto-detected when empty)")
	jsonOutFlag := fs.String("json-out", "", "custom path for INVENTORY.json (defaults to <repo-root>/docs/adapters/INVENTORY.json)")
	mdOutFlag := fs.String("md-out", "", "custom path for INVENTORY.md (defaults to <repo-root>/docs/adapters/INVENTORY.md)")
	spansJSONFlag := fs.Bool("spans-json", false, "print Go entry-point line spans for the committed INVENTORY.json as JSON on stdout and exit (no inventory build)")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if math.IsNaN(*minPureDataPct) || math.IsInf(*minPureDataPct, 0) || *minPureDataPct < 0 || *minPureDataPct > 100 {
		fmt.Fprintf(stderr, "adapterinv: --min-pure-data-pct must be between 0 and 100, got %v\n", *minPureDataPct)
		return 2
	}

	repoRoot := strings.TrimSpace(*repoRootFlag)
	if repoRoot == "" {
		detected, err := detectRepoRoot(".")
		if err != nil {
			fmt.Fprintf(stderr, "adapterinv: %v\n", err)
			return 1
		}
		repoRoot = detected
	}

	jsonPath := *jsonOutFlag
	if jsonPath == "" {
		jsonPath = filepath.Join(repoRoot, "docs", "adapters", "INVENTORY.json")
	}
	mdPath := *mdOutFlag
	if mdPath == "" {
		mdPath = filepath.Join(repoRoot, "docs", "adapters", "INVENTORY.md")
	}

	if *spansJSONFlag {
		if err := writeEntrySpansJSON(repoRoot, jsonPath, stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "adapterinv: --spans-json: %v\n", err)
			return 1
		}
		return 0
	}

	rep, err := BuildInventoryReport(repoRoot)
	if err != nil {
		fmt.Fprintf(stderr, "adapterinv: build inventory failed: %v\n", err)
		return 1
	}

	// The committed files hold the stable view; line spans and code-size metrics go to the git-ignored *.full.* files.
	wantJSON, err := marshalDeterministicJSON(stableInventoryView(rep))
	if err != nil {
		fmt.Fprintf(stderr, "adapterinv: marshal json failed: %v\n", err)
		return 1
	}
	wantMD := RenderInventoryMarkdown(rep)

	if *checkOnly {
		if code := checkInventoryFiles(jsonPath, mdPath, wantJSON, wantMD, stdout, stderr, rep, *minPureDataPct); code != 0 {
			return code
		}
		return 0
	}

	if *minPureDataPct > 0 && rep.Summary.CombinedRoutes.PureDataPct < *minPureDataPct {
		fmt.Fprintf(stderr, "adapterinv: pure-data route share %.2f%% (%d/%d) is below --min-pure-data-pct=%.2f%%\n",
			rep.Summary.CombinedRoutes.PureDataPct,
			rep.Summary.CombinedRoutes.PureData,
			rep.Summary.CombinedRoutes.Total,
			*minPureDataPct,
		)
		return 1
	}

	if err := os.MkdirAll(filepath.Dir(jsonPath), 0o755); err != nil {
		fmt.Fprintf(stderr, "adapterinv: mkdir %s: %v\n", filepath.Dir(jsonPath), err)
		return 1
	}
	if err := os.MkdirAll(filepath.Dir(mdPath), 0o755); err != nil {
		fmt.Fprintf(stderr, "adapterinv: mkdir %s: %v\n", filepath.Dir(mdPath), err)
		return 1
	}
	if err := os.WriteFile(jsonPath, wantJSON, 0o644); err != nil {
		fmt.Fprintf(stderr, "adapterinv: write %s: %v\n", jsonPath, err)
		return 1
	}
	if err := os.WriteFile(mdPath, wantMD, 0o644); err != nil {
		fmt.Fprintf(stderr, "adapterinv: write %s: %v\n", mdPath, err)
		return 1
	}
	fullJSON, err := marshalDeterministicJSON(rep)
	if err != nil {
		fmt.Fprintf(stderr, "adapterinv: marshal full json failed: %v\n", err)
		return 1
	}
	fullJSONPath, fullMDPath := fullInventoryPath(jsonPath), fullInventoryPath(mdPath)
	if err := os.WriteFile(fullJSONPath, fullJSON, 0o644); err != nil {
		fmt.Fprintf(stderr, "adapterinv: write %s: %v\n", fullJSONPath, err)
		return 1
	}
	if err := os.WriteFile(fullMDPath, RenderFullInventoryMarkdown(rep), 0o644); err != nil {
		fmt.Fprintf(stderr, "adapterinv: write %s: %v\n", fullMDPath, err)
		return 1
	}

	fmt.Fprintf(stdout, "Generated %s (%d bytes) and %s (%d bytes) — %d adapters, %d routes (%d pure-data / %d Go-backed), %d Go entry points.\n",
		filepath.ToSlash(relOrBase(repoRoot, jsonPath)), len(wantJSON),
		filepath.ToSlash(relOrBase(repoRoot, mdPath)), len(wantMD),
		rep.Summary.TotalAdapters,
		rep.Summary.CombinedRoutes.Total,
		rep.Summary.CombinedRoutes.PureData,
		rep.Summary.CombinedRoutes.GoBacked,
		rep.Summary.DistinctEntryPoints.Total,
	)
	return 0
}

func checkInventoryFiles(jsonPath, mdPath string, wantJSON, wantMD []byte, stdout, stderr io.Writer, rep *InventoryReport, minPureDataPct float64) int {
	stale := false
	if err := verifyFileBytes(jsonPath, wantJSON, "docs/adapters/INVENTORY.json", stderr); err != nil {
		stale = true
	}
	if err := verifyFileBytes(mdPath, wantMD, "docs/adapters/INVENTORY.md", stderr); err != nil {
		stale = true
	}
	if stale {
		fmt.Fprintln(stderr, "adapterinv --check FAILED: run `go run ./cmd/adapterinv` to regenerate inventory artifacts.")
		return 1
	}
	if minPureDataPct > 0 && rep.Summary.CombinedRoutes.PureDataPct < minPureDataPct {
		fmt.Fprintf(stderr, "adapterinv --check FAILED: pure-data route share %.2f%% (%d/%d) is below --min-pure-data-pct=%.2f%%\n",
			rep.Summary.CombinedRoutes.PureDataPct,
			rep.Summary.CombinedRoutes.PureData,
			rep.Summary.CombinedRoutes.Total,
			minPureDataPct,
		)
		return 1
	}
	fmt.Fprintf(stdout, "OK: adapter inventory is fresh (%d adapters, %d routes, %d Go entry points).\n",
		rep.Summary.TotalAdapters, rep.Summary.CombinedRoutes.Total, rep.Summary.DistinctEntryPoints.Total)
	return 0
}

func marshalDeterministicJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.ReplaceAll(buf.Bytes(), []byte("\r\n"), []byte("\n")), nil
}

func verifyFileBytes(path string, want []byte, label string, stderr io.Writer) error {
	got, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(stderr, "STALE: %s cannot be read: %v\n", label, err)
		return err
	}
	if bytes.Equal(got, want) {
		return nil
	}
	line, detail := firstDiffLine(got, want)
	fmt.Fprintf(stderr, "STALE: %s differs from generated output at line %d (%s; got %d bytes, want %d bytes)\n",
		label, line, detail, len(got), len(want))
	return fmt.Errorf("%s is stale", label)
}

func firstDiffLine(a, b []byte) (int, string) {
	if bytes.Contains(a, []byte("\r\n")) && !bytes.Contains(b, []byte("\r\n")) {
		return 1, "contains CRLF (\\r\\n) instead of LF (\\n)"
	}
	aLines := bytes.Split(a, []byte("\n"))
	bLines := bytes.Split(b, []byte("\n"))
	n := len(aLines)
	if len(bLines) < n {
		n = len(bLines)
	}
	for i := 0; i < n; i++ {
		if !bytes.Equal(aLines[i], bLines[i]) {
			return i + 1, "content mismatch"
		}
	}
	return n + 1, "line count mismatch"
}

func detectRepoRoot(start string) (string, error) {
	abs, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	cur := abs
	for i := 0; i < 6; i++ {
		cand := filepath.Join(cur, "internal", "extract", "manifests", "compiled.json")
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cur, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return "", fmt.Errorf("could not locate internal/extract/manifests/compiled.json from %s", abs)
}

// fullInventoryPath maps INVENTORY.json -> INVENTORY.full.json (and .md likewise) next to the committed file.
func fullInventoryPath(p string) string {
	ext := filepath.Ext(p)
	return strings.TrimSuffix(p, ext) + ".full" + ext
}

func relOrBase(root, target string) string {
	if rel, err := filepath.Rel(root, target); err == nil {
		return rel
	}
	return filepath.Base(target)
}
