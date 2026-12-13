package extract

import (
	"strings"
	"testing"
	"time"
)

// EUR-Lex pages carry `<svg ... role="img" ">`. The stray quote opened a "value" that ran to the next quote in the
// page, and a 1.4 MB regulation came back as about 100 words.
func TestStrayQuoteInTagDoesNotSwallowThePage(t *testing.T) {
	law := strings.Repeat("<p>Article text that the reader needs to see in full.</p>", 20)
	for _, tag := range []string{
		`<svg role="img" "><use href="#q"/></svg>`,
		`<svg role='img' '><use href='#q'/></svg>`,
		`<i class="x"" id="y"></i>`,
		`<span title=a"b>note</span>`,
	} {
		html := `<!doctype html><html><head><title>Regulation</title></head><body><main><h1>Regulation</h1>` + tag +
			`<p class="first">First recital.</p>` + law + `<p title="end">Last article.</p></main></body></html>`
		for _, onlyMain := range []bool{true, false} {
			md := ExtractHTMLDocumentFull(html, FullExtractOptions{BaseURL: "https://example.org/x", OnlyMainContent: onlyMain}).Markdown
			if !strings.Contains(md, "First recital.") || !strings.Contains(md, "Last article.") || strings.Count(md, "Article text") != 20 {
				t.Errorf("%s onlyMain=%v: text lost: %.200q", tag, onlyMain, md)
			}
		}
	}
	// A ">" inside a quoted value still does not end the tag.
	md := ExtractHTMLDocumentFull(`<html><body><main><p title = "a > b" data-x='c > d'>Kept words here.</p></main></body></html>`, FullExtractOptions{BaseURL: "https://example.org/x"}).Markdown
	if strings.TrimSpace(md) != "Kept words here." {
		t.Errorf("quoted >: %q", md)
	}
}

func TestStrayQuoteScanIsLinear(t *testing.T) {
	for _, unit := range []string{`<a " `, `<a '" `, `" `, `="`, "<a \t\"", `<a b=" `} {
		html := "<html><body><p>x</p>" + strings.Repeat(unit, 1_000_000/len(unit)) + "</body></html>"
		start := time.Now()
		ExtractHTMLDocumentFull(html, FullExtractOptions{BaseURL: "https://example.org/x"})
		if d := time.Since(start); d > 15*time.Second {
			t.Errorf("%q took %s", unit, d)
		}
	}
}
