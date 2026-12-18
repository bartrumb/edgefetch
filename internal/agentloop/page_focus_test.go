package agentloop

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

const goNotesRequest = "What new packages does Go 1.27 add? Answer in two sentences with a source."

// paragraphs is a section of n numbered paragraphs; format takes the number.
func paragraphs(heading string, n int, format string) string {
	parts := make([]string, 0, n+1)
	if heading != "" {
		parts = append(parts, heading)
	}
	for i := range n {
		parts = append(parts, fmt.Sprintf(format, i))
	}
	return strings.Join(parts, "\n\n")
}

func focusedView(t *testing.T, page, focus string) string {
	t.Helper()
	if len(page) <= 15_000 {
		t.Fatalf("the page is too short for this test: %d", len(page))
	}
	p := pageFocus{markdown: page, focus: focus}
	view, focused := p.view(pageViewChars)
	if !focused {
		t.Fatal("the view is not focused")
	}
	if n := utf8.RuneCountInString(view); n > pageViewChars {
		t.Fatalf("the view has %d characters, over the budget", n)
	}
	return view
}

func TestLongPageShowsItsOpeningAndWhatMatters(t *testing.T) {
	short := pageFocus{markdown: "# Short\n\nAll of it fits.", focus: "anything"}
	if view, focused := short.view(pageViewChars); view != short.markdown || focused {
		t.Fatalf("short page: focused=%v %q", focused, view)
	}

	filler := paragraphs("", 40, "## Section %d\n\n"+strings.Repeat("Routine compiler and runtime notes. ", 8))
	page := strings.Join([]string{
		"# Go 1.27 Release Notes\n\nIntroduction to Go 1.27.", filler,
		"## New uuid package\n\nThe new uuid package generates and parses UUIDs.", filler,
	}, "\n\n")
	view := focusedView(t, page, focusQuery("", "What new packages does Go 1.27 add, such as uuid?"))
	if !strings.HasPrefix(view, "# Go 1.27 Release Notes") || !strings.HasSuffix(view, longPageNote) {
		t.Fatalf("the opening or the note is missing:\n%s", view)
	}
	if !strings.Contains(view, "The new uuid package generates and parses UUIDs.") {
		t.Fatal("the section in the middle of the page is missing")
	}

	unrelated := pageFocus{markdown: page, focus: "zzzz qqqq"}
	if _, focused := unrelated.view(pageViewChars); focused {
		t.Fatal("a request the page says nothing about must show the start of the page")
	}
}

func TestFocusQuery(t *testing.T) {
	for _, tc := range []struct{ model, want string }{
		{"", "new packages package go 27"},
		// The model's words come first, without duplicates; -ies becomes -y.
		{"Go 1.27 libraries", "go 27 libraries library new packages package"},
	} {
		if got := focusQuery(tc.model, goNotesRequest); got != tc.want {
			t.Errorf("focusQuery(%q) = %q, want %q", tc.model, got, tc.want)
		}
	}
}

func TestLongPageShowsEverySectionTheRequestNames(t *testing.T) {
	link := func(pkg, sym string) string { return fmt.Sprintf("[`%s`](https://go.dev/pkg/%s#%s)", sym, pkg, sym) }
	// Mostly links, and neither "go" nor "27": the ranker takes this section for navigation.
	mldsa := "### New crypto/mldsa package\n\nThe new [`crypto/mldsa`](https://go.dev/pkg/crypto/mldsa) package implements the ML-DSA signature scheme.\n\n" +
		"[`crypto/x509`](https://go.dev/pkg/crypto/x509) supports " + link("crypto/x509", "ParsePKCS8PrivateKey") + ", " + link("crypto/x509", "MarshalPKIXPublicKey") + ".\n\n" +
		"[`crypto/tls`](https://go.dev/pkg/crypto/tls) adds " + link("crypto/tls", "MLDSA44") + ", " + link("crypto/tls", "MLDSA65") + ", " + link("crypto/tls", "MLDSA87") + "."
	page := strings.Join([]string{
		"# Go 1.27 Release Notes\n\n## Introduction to Go 1.27\n\nThe latest Go release, version 1.27, arrives six months after Go 1.26.",
		paragraphs("## Tools", 60, "Go 1.27 tools note %d: the new behaviour applies to package builds."),
		paragraphs("## Runtime", 50, "Go 1.27 runtime note %d: the new behaviour applies to package builds."),
		"## Standard library",
		"### New encoding/json/v2 and encoding/json/jsontext packages\n\nTwo new packages are now available in Go 1.27.",
		paragraphs("", 30, "Go 1.27 json v2 package detail %d: new options and new defaults for the package."),
		mldsa,
		"### New uuid package\n\nThe new uuid package generates and parses UUIDs.",
		"### New experimental simd package\n\nGo 1.27 introduces a new experimental simd package for portable SIMD.",
		"### Minor changes to the library",
		paragraphs("", 20, "#### `pkg%d`\n\nThe new Thing function in Go 1.27 simplifies common uses of the package API."),
		paragraphs("## Ports", 40, "Go 1.27 ports note %d: the new behaviour applies to package builds."),
	}, "\n\n")

	for _, modelQuery := range []string{"", "Go 1.27 new packages", "new packages standard library"} {
		view := focusedView(t, page, focusQuery(modelQuery, goNotesRequest))
		for _, pkg := range []string{"encoding/json/v2", "crypto/mldsa", "New uuid package", "New experimental simd package"} {
			if !strings.Contains(view, pkg) {
				t.Errorf("query %q: %s is missing", modelQuery, pkg)
			}
		}
		if strings.Count(view, "json v2 package detail") == 30 {
			t.Errorf("query %q: one long section was not clipped", modelQuery)
		}
	}
}
