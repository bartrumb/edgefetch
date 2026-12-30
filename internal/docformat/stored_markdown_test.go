package docformat

import (
	"strings"
	"testing"
)

func TestRenderStoredMarkdownNormalizesFencesAndEmbeddedHTML(t *testing.T) {
	raw := "Intro line\n```html\n<script src=\"lodash.js\"></script>\n```\n<details><summary>More</summary><p>Inside details</p></details>\n"
	doc := RenderStored(StoredInput{
		Body:        raw,
		ContentType: "text/markdown; charset=utf-8",
		URL:         "https://example.com/README.md",
	})
	if doc == nil {
		t.Fatal("expected non-nil StoredDoc")
	}
	if !strings.Contains(doc.Markdown, "Intro line\n\n```html\n<script src=\"lodash.js\"></script>\n```") {
		t.Fatalf("expected paragraph-preceded code fence normalized with script tag intact, got:\n%s", doc.Markdown)
	}
	if strings.Contains(doc.Markdown, "\\```") {
		t.Fatalf("unexpected escaped code fence in stored Markdown:\n%s", doc.Markdown)
	}
	if !strings.Contains(doc.Markdown, "Inside details") || strings.Contains(doc.Markdown, "<details") {
		t.Fatalf("expected embedded <details> converted cleanly, got:\n%s", doc.Markdown)
	}
}
