package extract

import (
	"strings"
	"testing"
)

func extractPage(html string) ExtractedDocumentFull {
	return ExtractHTMLDocumentFull(html, FullExtractOptions{BaseURL: "https://example.com/a", OnlyMainContent: true})
}

func TestPageTextHoldsCodeNotPlaceholders(t *testing.T) {
	doc := extractPage(`<html><body><main><h1>Title</h1><p>Words before the code.</p>
<div class="highlight"><pre>x = 1</pre></div>
<ul><li><input type="checkbox" checked> done</li><li><input type="checkbox"> open</li></ul>
<div class="markdown-alert markdown-alert-note"><p>Note</p><p>Call <code>run()</code> first.</p></div>
</main></body></html>`)
	for name, got := range map[string]string{"markdown": doc.Markdown, "text": doc.Text} {
		if strings.Contains(got, "@@") {
			t.Errorf("%s holds a placeholder:\n%s", name, got)
		}
		for _, want := range []string{"x = 1", "[x] done", "[ ] open", "run()"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s lacks %q:\n%s", name, want, got)
			}
		}
	}
}

func TestPageCannotWriteItsOwnPlaceholder(t *testing.T) {
	for _, forged := range []string{"@@EFCODE_0@@", "@@@@EFEFFENCE_0@@", "@@@@EFEFCODE_0@@"} {
		doc := extractPage("<main><p>before " + forged + " after</p><pre>secret = 1</pre></main>")
		if before, _, _ := strings.Cut(doc.Markdown, "after"); strings.Contains(before, "secret") {
			t.Errorf("%s put the code block into the paragraph:\n%s", forged, doc.Markdown)
		}
	}
}

// A placeholder in character references is decoded after the page was searched for placeholders.
func TestRepeatedPlaceholdersDoNotMultiplyCode(t *testing.T) {
	code := strings.Repeat("long line of code\n", 2000)
	html := "<main><pre>" + code + "</pre><ul>" + strings.Repeat("<li>&#64;&#64;EFFENCE_0&#64;&#64; item</li>", 1000) + "</ul></main>"
	if got := len(extractPage(html).RawSanitizedMarkdown); got > 2*len(html) {
		t.Errorf("a page of %d bytes became %d bytes of Markdown", len(html), got)
	}
}

func TestRFCCodeStartsOnItsOwnLine(t *testing.T) {
	doc := ExtractHTMLDocumentFull(`<html><head><title>RFC 9999: Example</title></head><body><section id="section-1">
<h2 id="name-intro">1. Introduction</h2><p>The message looks like this</p>end<pre>code</pre></section></body></html>`,
		FullExtractOptions{BaseURL: "https://www.rfc-editor.org/rfc/rfc9999.html", OnlyMainContent: true})
	if !strings.Contains(doc.Markdown, "end\n\n```\ncode\n```") {
		t.Errorf("markdown:\n%s", doc.Markdown)
	}
}

func TestJSONLDVariantTakesTheLowestPrice(t *testing.T) {
	page := `<script type="application/ld+json">{"@type":"Product","name":"Kettle","offers":[
{"@type":"AggregateOffer","name":"Small","lowPrice":"19.50","priceCurrency":"EUR"},
{"@type":"AggregateOffer","name":"Large","lowPrice":"29.50","priceCurrency":"EUR"}]}</script>`
	product := ExtractStructuredProduct(page, "https://example.com/kettle", "", "")
	variants, _ := product["variants"].([]map[string]any)
	if len(variants) != 2 || variants[0]["price"] != 19.5 || variants[1]["price"] != 29.5 {
		t.Errorf("variants = %v", product["variants"])
	}
}
