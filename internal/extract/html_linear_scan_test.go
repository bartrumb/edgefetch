package extract

import (
	"strings"
	"testing"
)

func TestReplaceMdnLangHeadersLinearBoundedFenceScan(t *testing.T) {
	// Valid language label within 64 bytes of newline still normalizes the fence.
	input := "js\n```\nconsole.log(1)\n```\n"
	got := replaceMdnLangHeadersLinear(input)
	want := "```js\nconsole.log(1)\n```\n"
	if got != want {
		t.Fatalf("replaceMdnLangHeadersLinear valid header = %q, want %q", got, want)
	}

	// Fence info string longer than 64 bytes before newline is left untouched.
	longInfo := "js\n```" + strings.Repeat("x", 65) + "\nconsole.log(1)\n```\n"
	if gotLong := replaceMdnLangHeadersLinear(longInfo); gotLong != longInfo {
		t.Fatalf("expected fence with >64-byte info line to remain unchanged, got %q", gotLong)
	}

	// Many fences without newlines leave the text intact.
	noNewline := strings.Repeat("```", 200)
	if gotNoNL := replaceMdnLangHeadersLinear(noNewline); gotNoNL != noNewline {
		t.Fatalf("expected newline-free backtick sequence unchanged, got len=%d want=%d", len(gotNoNL), len(noNewline))
	}
}

func TestStripHTMLTagsLinearAdjacentRemovedTagsAndSplitTagGuard(t *testing.T) {
	// Entirely removed adjacent elements return empty string, not the original HTML.
	onlyRemoved := strings.Repeat("<svg></svg>", 8)
	if got := stripHTMLTagsLinear(onlyRemoved, []string{"svg"}, "", 0); got != "" {
		t.Fatalf("stripHTMLTagsLinear(%q) = %q, want empty string", onlyRemoved, got)
	}

	// Split-tag reassembly across single and consecutive removed tags still neutralizes "<".
	cases := []struct {
		name string
		in   string
	}{
		{"single_removed_tag", "<scr<svg></svg>ipt>alert(1)</script>"},
		{"multiple_removed_tags", "<scr<svg></svg><svg></svg><svg></svg>ipt>alert(1)</script>"},
		{"stray_closing_tags", "<svg></svg><scr</svg></svg>ipt>alert(1)</script>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := stripHTMLTagsLinear(tc.in, []string{"svg"}, "", 0)
			if strings.Contains(strings.ToLower(got), "<script") {
				t.Fatalf("split tag was reassembled: %q", got)
			}
			if !strings.Contains(got, "&lt;scr") {
				t.Fatalf("expected neutralized opening angle bracket, got %q", got)
			}
		})
	}

	// Surrounding prose is preserved when consecutive removed elements sit between paragraphs.
	doc := "<html><body><p>Alpha</p>" + strings.Repeat("<svg></svg>", 16) + "<p>Beta</p></body></html>"
	res := ExtractHTMLDocumentFull(doc, FullExtractOptions{BaseURL: "https://example.com/page", OnlyMainContent: true})
	if !strings.Contains(res.Markdown, "Alpha") || !strings.Contains(res.Markdown, "Beta") {
		t.Fatalf("expected surrounding paragraphs preserved, got %q", res.Markdown)
	}

	// Numeric backtick entities decode cleanly alongside normal content.
	entDoc := "<html><body><p>Start " + strings.Repeat("&#96;", 24) + " End</p></body></html>"
	entRes := ExtractHTMLDocumentFull(entDoc, FullExtractOptions{BaseURL: "https://example.com/entities", OnlyMainContent: true})
	if !strings.Contains(entRes.Markdown, "Start") || !strings.Contains(entRes.Markdown, "End") {
		t.Fatalf("expected text around numeric backtick entities preserved, got %q", entRes.Markdown)
	}
}
