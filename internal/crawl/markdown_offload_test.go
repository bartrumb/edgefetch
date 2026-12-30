package crawl

import (
	"strings"
	"testing"
)

func TestOffloadOverBudgetRawMarkdownNormalizesFencesAndHTML(t *testing.T) {
	c := &Crawler{}
	raw := "---\ntitle: Demo\n---\nIntro line\n```html\n<script src=\"lodash.js\"></script>\n```\n<details><summary>More</summary><p>Inside details</p></details>\n"
	res := &Result{
		URL:         "https://raw.githubusercontent.com/org/repo/main/README.md",
		ContentType: "text/plain; charset=utf-8",
	}
	r := Request{
		URL:     res.URL,
		Formats: []string{"markdown"},
	}
	c.offloadOverBudgetDocumentOnNode(r, Options{MaxInlineBodyBytes: 1 << 20}, []byte(raw), true, true, false, false, false, false, false, false, res)
	if res.Title != "Demo" {
		t.Fatalf("Title = %q, want %q", res.Title, "Demo")
	}
	if !strings.Contains(res.Markdown, "Intro line\n\n```html\n<script src=\"lodash.js\"></script>\n```") {
		t.Fatalf("expected normalized code fence keeping script tag, got:\n%s", res.Markdown)
	}
	if !strings.Contains(res.Markdown, "Inside details") {
		t.Fatalf("expected embedded <details> text converted cleanly, got:\n%s", res.Markdown)
	}
}
