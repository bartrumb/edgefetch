package dsl

import (
	"strings"
	"testing"
)

// TestStripInvisibleKeepsBMPVariationSelectorsLikeV1 pins `dsl: 2` to the v1 sanitizer for emoji presentation
// selectors: `⚠️` (U+26A0 U+FE0F) must survive, as it does under `dsl: 1`, while the supplementary selectors
// (U+E0100..U+E01EF), Tag runes and zero-width characters are still removed.
func TestStripInvisibleKeepsBMPVariationSelectorsLikeV1(t *testing.T) {
	in := "\u26a0\ufe0f Warning \u2764\ufe0e ok\u200b" + "\U000E0100" + "\U000E0041" + "!"
	want := "\u26a0\ufe0f Warning \u2764\ufe0e ok!"
	if got := stripInvisibleSmugglingChars(in); got != want {
		t.Fatalf("stripInvisibleSmugglingChars(%q) = %q, want %q", in, got, want)
	}

	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars:   map[string]VarSpec{"note": {Paths: []string{"note"}}},
		Emit: EmitSpec{
			TitleTemplate: "{note}",
			Bullets:       []BulletSpec{{Label: "Note", Template: "{note}"}},
		},
	}
	doc, ok := Execute(spec, Input{Body: `{"note":"\u26a0\ufe0f Check label"}`, URL: "https://example.com/p/1"}, ExecuteOptions{})
	if !ok || doc == nil {
		t.Fatal("expected Execute to produce a document")
	}
	if !strings.Contains(doc.Markdown, "\u26a0\ufe0f Check label") {
		t.Fatalf("expected emoji presentation selector to survive in Markdown, got %q", doc.Markdown)
	}
}
