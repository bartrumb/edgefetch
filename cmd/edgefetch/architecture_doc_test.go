package main

import (
	"os"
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

	// 3. Validate Mermaid fenced blocks: balanced fences and supported diagram headers.
	validHeaders := []string{"flowchart ", "graph ", "sequenceDiagram", "stateDiagram", "classDiagram", "erDiagram"}
	lines := strings.Split(doc, "\n")
	inMermaid := false
	expectHeader := false
	mermaidCount := 0
	for idx, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inMermaid {
			if trimmed == "```mermaid" {
				inMermaid = true
				expectHeader = true
				mermaidCount++
			}
			continue
		}
		if trimmed == "```" {
			if expectHeader {
				t.Errorf("docs/ARCHITECTURE.md:%d: empty mermaid block", idx+1)
			}
			inMermaid = false
			expectHeader = false
			continue
		}
		if expectHeader && trimmed != "" {
			ok := false
			for _, h := range validHeaders {
				if strings.HasPrefix(trimmed, h) {
					ok = true
					break
				}
			}
			if !ok {
				t.Errorf("docs/ARCHITECTURE.md:%d: unexpected mermaid diagram header %q", idx+1, trimmed)
			}
			expectHeader = false
		}
		if strings.Contains(trimmed, "<br") {
			t.Errorf("docs/ARCHITECTURE.md:%d: avoid HTML <br> tags in mermaid diagrams: %s", idx+1, trimmed)
		}
	}
	if inMermaid {
		t.Errorf("docs/ARCHITECTURE.md: unclosed mermaid code fence")
	}
	if mermaidCount < 5 {
		t.Errorf("expected at least 5 mermaid diagrams in docs/ARCHITECTURE.md, got %d", mermaidCount)
	}
}
