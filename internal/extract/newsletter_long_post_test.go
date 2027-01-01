package extract

import (
	"fmt"
	"strings"
	"testing"
)

// ghostPost is a Ghost post of the given number of paragraphs, then a code block of the given number of lines, then a
// last section. filler is repeated in every paragraph.
func ghostPost(paragraphs, codeLines int, filler string) string {
	var page strings.Builder
	page.WriteString(`<!doctype html><html lang="en"><head><title>A very long essay</title><meta name="generator" content="Ghost 5.80">` +
		`<script type="application/ld+json">{"@context":"https://schema.org","@type":"Article","headline":"A very long essay",` +
		`"author":{"@type":"Person","name":"Long Writer"},"datePublished":"2026-01-02T00:00:00Z"}</script></head>` +
		`<body><main><article class="gh-article"><h1>A very long essay</h1><section class="gh-content">`)
	for i := range paragraphs {
		fmt.Fprintf(&page, `<p>Paragraph %d of the essay: %s</p>`, i, filler)
	}
	page.WriteString("<pre><code>")
	for i := range codeLines {
		fmt.Fprintf(&page, "code line %d: let value_%d = compute(%d) + offset;\n", i, i, i)
	}
	page.WriteString(`</code></pre><p>Text after the code block with <a href="https://example.org/after">a link</a>.</p>` +
		`<h2>Final section</h2><p>The closing paragraph of the essay.</p></section></article></main></body></html>`)
	return page.String()
}

const (
	plainFiller = "it has a reasonable amount of prose in it so that the whole article grows to the length this case needs."
	kanaFiller  = "これはとても長いエッセイの段落で、記事全体がこのテストに必要な長さになるように書かれています。"
)

// TestNewsletterPostIsReadWholeOrLeftToTheGenericReader: a post is never returned cut off without a sign. The adapter
// reads a post whole; one too long for it is not claimed, so the generic reader, which pages a long document, reads it.
func TestNewsletterPostIsReadWholeOrLeftToTheGenericReader(t *testing.T) {
	const pageURL = "https://longessay.example/essay/"
	for _, c := range []struct {
		name                  string
		paragraphs, codeLines int
		filler                string
		claimed               bool
	}{
		{"short post", 3, 4, plainFiller, true},
		{"post of 16,000 characters", 60, 80, plainFiller, true},
		{"post of 50,000 characters", 330, 80, plainFiller, true},
		{"post that ends in a long code block", 300, 900, plainFiller, false},
		{"post of 200,000 characters", 1500, 80, plainFiller, false},
		{"post of 6,000 kana", 100, 4, kanaFiller, true},
		{"post of 30,000 kana", 560, 4, kanaFiller, false},
	} {
		page := ghostPost(c.paragraphs, c.codeLines, c.filler)
		res := readPage("newsletter-archives", page, pageURL, "")
		if (res != nil) != c.claimed {
			t.Errorf("%s: claimed by the adapter = %v, want %v", c.name, res != nil, c.claimed)
			continue
		}
		md := ExtractHTMLDocumentFull(page, FullExtractOptions{BaseURL: pageURL}).Markdown
		if res != nil {
			md = res.Markdown
			if !strings.Contains(md, "**Author**: Long Writer") {
				t.Errorf("%s: the adapter's document has no author line", c.name)
			}
		}
		for _, want := range []string{
			fmt.Sprintf("Paragraph %d of the essay", c.paragraphs-1),
			fmt.Sprintf("code line %d: let value_%d", c.codeLines-1, c.codeLines-1),
			"[a link](https://example.org/after)",
			"## Final section\n\nThe closing paragraph of the essay.",
		} {
			if !strings.Contains(md, want) {
				t.Errorf("%s: the document lacks %q; it ends with %q", c.name, want, md[max(0, len(md)-120):])
			}
		}
		if n := strings.Count(md, "```"); n != 2 {
			t.Errorf("%s: %d code fence marks, want 2", c.name, n)
		}
	}
}
