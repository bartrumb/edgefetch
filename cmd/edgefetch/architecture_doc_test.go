package main

import (
	"encoding/xml"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestArchitectureDocCoversAllPackages(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	docPath := filepath.Join(repoRoot, "docs", "ARCHITECTURE.md")
	raw, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("read %s: %v", docPath, err)
	}
	doc := strings.ReplaceAll(string(raw), "\r\n", "\n")

	// 1. Every top-level Go package directory under cmd/ and internal/ must be documented in docs/ARCHITECTURE.md.
	for _, parent := range []string{"cmd", "internal"} {
		entries, err := os.ReadDir(filepath.Join(repoRoot, parent))
		if err != nil {
			t.Fatalf("readdir %s: %v", parent, err)
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			dir := filepath.Join(repoRoot, parent, e.Name())
			goFiles, err := filepath.Glob(filepath.Join(dir, "*.go"))
			if err != nil {
				t.Fatalf("glob %s: %v", dir, err)
			}
			if len(goFiles) == 0 {
				continue
			}
			rel := parent + "/" + e.Name()
			if !strings.Contains(doc, "`"+rel+"`") {
				t.Errorf("docs/ARCHITECTURE.md is missing package %q; update the architecture map when adding or renaming packages", rel)
			}
		}
	}

	// 2. Every backticked repo path (cmd/..., internal/..., hub/src/..., deploy/..., scripts/..., extensions/...)
	//    referenced in docs/ARCHITECTURE.md must exist on disk so the map never drifts to dead paths.
	pathRe := regexp.MustCompile("`((?:cmd|internal|hub/src|hub/scripts|deploy|scripts|extensions)/[A-Za-z0-9_./-]+)`")
	seen := map[string]bool{}
	for _, m := range pathRe.FindAllStringSubmatch(doc, -1) {
		rel := strings.TrimSuffix(m[1], "/")
		if seen[rel] || strings.Contains(rel, "*") || strings.Contains(rel, "<") {
			continue
		}
		seen[rel] = true
		full := filepath.Join(repoRoot, filepath.FromSlash(rel))
		if _, err := os.Stat(full); err != nil {
			t.Errorf("docs/ARCHITECTURE.md references non-existent path %q: %v", rel, err)
		}
	}
	if len(seen) < 60 {
		t.Fatalf("expected >= 60 verified repository paths in docs/ARCHITECTURE.md, got %d", len(seen))
	}

	// 3. Validate embedded animated architecture SVGs: well-formed XML, accessible, animated, and GitHub-safe (zero <script>).
	svgRe := regexp.MustCompile(`!\[[^\]]*\]\((assets/arch/[A-Za-z0-9_.-]+\.svg)\)`)
	matches := svgRe.FindAllStringSubmatch(doc, -1)
	if len(matches) < 7 {
		t.Fatalf("expected >= 7 embedded architecture SVGs in docs/ARCHITECTURE.md, got %d", len(matches))
	}
	checkedSVGs := map[string]bool{}
	for _, m := range matches {
		relSVG := m[1]
		if checkedSVGs[relSVG] {
			continue
		}
		checkedSVGs[relSVG] = true
		svgPath := filepath.Join(repoRoot, "docs", filepath.FromSlash(relSVG))
		b, err := os.ReadFile(svgPath)
		if err != nil {
			t.Errorf("missing SVG %q: %v", relSVG, err)
			continue
		}
		svgStr := string(b)
		lower := strings.ToLower(svgStr)
		if strings.Contains(lower, "<script") {
			t.Errorf("%s must not contain <script> tags", relSVG)
		}
		if strings.Contains(lower, "<filter") || strings.Contains(lower, "fedropshadow") {
			t.Errorf("%s must not use SVG <filter> / <feDropShadow> (rasterizes text into blurry bitmaps in browsers)", relSVG)
		}
		for _, req := range []string{"<title", "<desc", "prefers-reduced-motion", "<marker", "<animateMotion"} {
			if !strings.Contains(svgStr, req) {
				t.Errorf("%s missing required element/attribute %q", relSVG, req)
			}
		}
		dec := xml.NewDecoder(strings.NewReader(svgStr))
		for {
			if _, err := dec.Token(); err != nil {
				if err == io.EOF {
					break
				}
				t.Errorf("%s is not valid XML: %v", relSVG, err)
				break
			}
		}
	}
}

func TestArchitectureImportBoundaries(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	listDeps := func(env []string, pkg string) []string {
		t.Helper()
		cmd := exec.Command("go", "list", "-deps", pkg)
		cmd.Dir = repoRoot
		if len(env) > 0 {
			cmd.Env = append(os.Environ(), env...)
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list -deps %s: %v", pkg, err)
		}
		var deps []string
		for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if ln = strings.TrimSpace(ln); ln != "" {
				deps = append(deps, ln)
			}
		}
		return deps
	}

	const modPrefix = "github.com/bartrumb/edgefetch/v2/"
	corePkgs := []string{
		"./internal/crawl",
		"./internal/politeness",
		"./internal/publichost",
		"./internal/browser",
		"./internal/classify",
		"./internal/extract",
		"./internal/pdftext",
		"./internal/docformat",
	}
	forbiddenCorePrefixes := []string{
		modPrefix + "cmd/",
		modPrefix + "internal/hub/",
		modPrefix + "internal/agent/",
	}
	for _, pkg := range corePkgs {
		for _, dep := range listDeps(nil, pkg) {
			for _, bad := range forbiddenCorePrefixes {
				if dep == strings.TrimSuffix(bad, "/") || strings.HasPrefix(dep, bad) {
					t.Errorf("core package %s must not import %s", pkg, dep)
				}
			}
		}
	}

	forbiddenWasm := map[string]bool{
		"net/http":                     true,
		"crypto/tls":                   true,
		"crypto/x509":                  true,
		modPrefix + "internal/browser": true,
		modPrefix + "internal/priv":    true,
	}
	for _, dep := range listDeps([]string{"GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0"}, "./cmd/edgefetch-wasm") {
		if forbiddenWasm[dep] {
			t.Errorf("cmd/edgefetch-wasm must not import %s", dep)
		}
	}
}
