package extract

import (
	"strings"
	"testing"
)

// A reader that looks for tables before code fences takes a fence line with a `|` in it, followed by a delimiter row,
// for a table header, and then reads the code below as Markdown.
func TestFenceLineHoldsNoPipe(t *testing.T) {
	const tag = "<input autofocus onfocus=alert(1)>"
	for name, md := range map[string]string{
		"backtick fence":  "``` a | b\n--- | ---\n" + tag + "\n```",
		"tilde fence":     "~~~ a | b\n--- | ---\n" + tag + "\n~~~",
		"escaped pipe":    "```js \\| x\n---\n" + tag + "\n```",
		"after a heading": "# T\n\n```a|b\n|-|-|\n" + tag + "\n```\n\nmore",
	} {
		t.Run(name, func(t *testing.T) {
			for entry, got := range map[string]string{
				"document": SanitizeScrapedMarkdown(md),
				"page":     SanitizeMarkdownPageSlice(md, 0, md, false, nil),
			} {
				if !strings.Contains(got, tag) {
					t.Fatalf("%s: the code is gone: %q", entry, got)
				}
				for line := range strings.SplitSeq(got, "\n") {
					if (strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~")) && strings.Contains(line, "|") {
						t.Errorf("%s keeps a `|` on a fence line: %q", entry, got)
					}
				}
			}
		})
	}
	const plain = "```js title=app.js\nlet a = 1 | 2;\n```"
	if got := SanitizeScrapedMarkdown(plain); got != plain {
		t.Errorf("a fence without a pipe on its first line changed:\n got: %q\nwant: %q", got, plain)
	}
}
