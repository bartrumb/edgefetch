package dsl

import (
	"strings"
	"testing"
)

// b53ToMD stands in for the page converter: it keeps the text of each paragraph and list item as a line.
func b53ToMD(frag, base string) (string, []string) {
	var links []string
	if strings.Contains(frag, `href="/guide"`) {
		links = append(links, base+"#guide")
	}
	frag = strings.NewReplacer("</p>", "\n\n", "<li>", "- ", "</li>", "\n").Replace(frag)
	var sb strings.Builder
	for frag != "" {
		before, after, _ := strings.Cut(frag, "<")
		sb.WriteString(before)
		_, frag, _ = strings.Cut(after, ">")
	}
	return strings.TrimSpace(sb.String()), links
}

func b53Posts(t *testing.T, field, page string) *Document {
	t.Helper()
	return b52Execute(t, `{"source":{"kind":"html","html":{"selectAll":{"posts":{"css":"article","fields":{"md":`+field+`}}}}},
		"emit":{"titleTemplate":"T","preserveBodyLinksFromVar":"posts","sections":[{"arrayPath":"posts","itemVars":{"md":{"paths":["md"],"markdownFormatted":true}},"itemBlockTemplate":"## Post\\n\\n{md}"}]}}`, page, ExecuteOptions{HTMLToMarkdown: b53ToMD})
}

// TestSelectAllHTMLToMdExclude: a field drops parts of its container, and a selectAll can give its links to the result.
func TestSelectAllHTMLToMdExclude(t *testing.T) {
	const page = `<!doctype html><html><body><article><div class="b"><p>Read the <a href="/guide">guide</a>.</p><p class="sig">Old bikes only</p></div></article></body></html>`
	doc := b53Posts(t, `{"cssHtmlToMd":[".b"],"cssHtmlToMdExclude":[".sig"]}`, page)
	if !strings.Contains(doc.Markdown, "Read the guide.") || strings.Contains(doc.Markdown, "Old bikes") {
		t.Errorf("excluded text stays:\n%s", doc.Markdown)
	}
	if len(doc.Links) != 1 || !strings.HasSuffix(doc.Links[0], "#guide") {
		t.Errorf("links = %q", doc.Links)
	}
}

// TestSelectAllHTMLToMdQuotes: each quote stays in its place, with its own paragraphs and the quotes inside it.
func TestSelectAllHTMLToMdQuotes(t *testing.T) {
	const page = `<!doctype html><html><body><article><div class="b"><p>Before.</p><blockquote><p>One.</p><blockquote><p>Inner.</p></blockquote><p>Two.</p></blockquote><p>After.</p></div></article></body></html>`
	doc := b53Posts(t, `{"cssHtmlToMd":[".b"],"cssHtmlToMdQuotes":true}`, page)
	if want := "Before.\n\n> One.\n>\n> > Inner.\n>\n> Two.\n\nAfter."; !strings.Contains(doc.Markdown, want) {
		t.Errorf("got:\n%s\nwant:\n%s", doc.Markdown, want)
	}
	// Text that looks like the place holder of a quote turns the option off for that container; nothing is replaced.
	doc = b53Posts(t, `{"cssHtmlToMd":[".b"],"cssHtmlToMdQuotes":true}`, strings.Replace(page, "Before.", "efquoteblock0x", 1))
	if !strings.Contains(doc.Markdown, "efquoteblock0x") || strings.Contains(doc.Markdown, "> ") {
		t.Errorf("place holder text:\n%s", doc.Markdown)
	}
}

// TestQuotedCodeBecomesSpans: code in a quote keeps its lines and indentation without a fence, whatever backticks it has.
func TestQuotedCodeBecomesSpans(t *testing.T) {
	for in, want := range map[string]string{
		"Al:\n\n```go\nif a {\n\tb()\n\n}\n```\n\nend": "Al:\n\n`if a {`\n`\tb()`\n\n`}`\n\nend",
		"````\na\n```\nx `y`\n````":                    "`a`\n```` ``` ````\n`` x `y` ``",
		"~~~\na\n```\n~~~":                             "`a`\n```` ``` ````",
		"inline ```a``` stays":                         "inline ```a``` stays",
	} {
		if got := fencesToCodeSpans(in); got != want {
			t.Errorf("%q\n got %q\nwant %q", in, got, want)
		}
	}
}

// TestSelectAllQuotesKeepTypedLinksAsText: link syntax typed into a post or a quote title is text, with or without a quote.
func TestSelectAllQuotesKeepTypedLinksAsText(t *testing.T) {
	for _, body := range []string{"<p>[a](/b) (c)</p>", "<blockquote><div>[a](/b) said:</div></blockquote>"} {
		var seen string
		b52Execute(t, `{"source":{"kind":"html","html":{"selectAll":{"posts":{"css":"article","fields":{"md":{"cssHtmlToMd":[":scope"],"cssHtmlToMdQuotes":true}}}}}},"emit":{"titleTemplate":"T","sections":[{"arrayPath":"posts","itemVars":{"md":{"paths":["md"],"markdownFormatted":true}},"itemBlockTemplate":"{md}"}]}}`,
			"<!doctype html><html><body><article>"+body+"</article></body></html>", ExecuteOptions{HTMLToMarkdown: func(frag, _ string) (string, []string) {
				seen += frag
				return frag, nil
			}})
		if !strings.Contains(seen, "&#91;a&#93;(/b)") {
			t.Errorf("%s reaches the converter as %q", body, seen)
		}
	}
}

// TestSelectAllCodeFile: the lines of a code file keep their indentation and empty lines, in a fence that their text
// cannot close.
func TestSelectAllCodeFile(t *testing.T) {
	const page = "<!doctype html><html><body><article><strong>a.py</strong><table><tr><td class=\"l\">if a:</td></tr><tr><td class=\"l\">\n</td></tr><tr><td class=\"l\">    print(&quot;```&quot;)</td></tr></table></article></body></html>"
	doc := b53Posts(t, `{"cssAllText":{"selector":"td.l","limit":50,"codeFile":"strong"}}`, page)
	if want := "````python\nif a:\n\n    print(\"```\")\n````"; !strings.Contains(doc.Markdown, want) {
		t.Errorf("got:\n%s\nwant:\n%s", doc.Markdown, want)
	}
}
