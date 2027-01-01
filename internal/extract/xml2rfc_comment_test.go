package extract

import (
	"strings"
	"testing"
)

// wrapperlessRFCPage is an xml2rfc page without the <div class="xml2rfc"> wrapper, with extra markup in section 1.
func wrapperlessRFCPage(inSectionOne string) string {
	return `<!DOCTYPE html><html lang="en"><head><title>RFC 9999: Test Protocol</title></head><body>
<h1 id="rfcnum">RFC 9999</h1><h1 id="title">Test Protocol</h1>
<section id="section-1"><h2 id="name-intro"><a href="#section-1">1. </a>Introduction</h2>
<p id="section-1-1">This document specifies a test protocol that is long enough to pass the minimum length check of the reader for sure.</p>
` + inSectionOne + `
</section>
<section id="section-2"><h2 id="name-sec"><a href="#section-2">2. </a>Security Considerations</h2>
<p id="section-2-1">The second section must stay in the output of the reader.</p></section>
</body>
text after the body</html>`
}

func TestXML2RFCWithoutWrapperSkipsComments(t *testing.T) {
	for name, comment := range map[string]string{
		"plain comment":           `<!-- just a note -->`,
		"closing body":            `<!-- </body> -->`,
		"closing html":            `<!-- saved from url </html> -->`,
		"element":                 `<!-- <p>hidden paragraph</p> -->`,
		"opening skipped element": `<!-- <script> -->`,
		"several lines":           "<!--\n<section id=\"section-9\"><h2>9. Hidden</h2>\n</body></html>\n-->",
	} {
		page := wrapperlessRFCPage(comment + `<p>The paragraph after the comment.</p>`)
		_, md, _, ok := extractXML2RFCMarkdown(page, "https://www.rfc-editor.org/rfc/rfc9999.html", "")
		if !ok {
			t.Errorf("%s: page not read", name)
			continue
		}
		for _, want := range []string{"The paragraph after the comment.", "## 2. Security Considerations", "The second section must stay"} {
			if !strings.Contains(md, want) {
				t.Errorf("%s: missing %q in:\n%s", name, want, md)
			}
		}
		for _, bad := range []string{"<!--", "-->", "hidden", "Hidden", "just a note", "saved from", "text after the body"} {
			if strings.Contains(md, bad) {
				t.Errorf("%s: output holds %q:\n%s", name, bad, md)
			}
		}
	}
}

func TestXML2RFCWithoutWrapperReadsPastClosingTagsThatAreContent(t *testing.T) {
	for name, mid := range map[string]string{
		"in pre":           `<pre class="sourcecode">line1 </body> line2</pre>`,
		"in a skipped svg": `<svg><foreignObject><html xmlns="http://www.w3.org/1999/xhtml"><p>in svg</p></html></foreignObject></svg>`,
		"in a script":      `<script>var s = "</body>";</script>`,
	} {
		_, md, _, ok := extractXML2RFCMarkdown(wrapperlessRFCPage(mid+`<p>The paragraph after it.</p>`), "https://www.rfc-editor.org/rfc/rfc9999.html", "")
		if !ok || !strings.Contains(md, "The paragraph after it.") || !strings.Contains(md, "The second section must stay") {
			t.Errorf("%s: the document was cut short (ok=%v):\n%s", name, ok, md)
		}
		if strings.Contains(md, "text after the body") {
			t.Errorf("%s: text after the real end of the body leaked:\n%s", name, md)
		}
	}
}

func TestXML2RFCWithoutWrapperStopsAtACommentThatIsNeverClosed(t *testing.T) {
	page := wrapperlessRFCPage(`<p>The paragraph before the comment.</p><!-- hidden note <p>hidden paragraph</p>`)
	_, md, _, ok := extractXML2RFCMarkdown(page, "https://www.rfc-editor.org/rfc/rfc9999.html", "")
	if !ok || !strings.Contains(md, "The paragraph before the comment.") {
		t.Fatalf("the text before the comment was not read (ok=%v):\n%s", ok, md)
	}
	for _, bad := range []string{"<!--", "hidden", "Security Considerations", "text after the body"} {
		if strings.Contains(md, bad) {
			t.Errorf("output holds %q, which the open comment hides:\n%s", bad, md)
		}
	}
	// "<!-->" is a whole comment, so the page goes on after it.
	_, md, _, ok = extractXML2RFCMarkdown(wrapperlessRFCPage(`<!--><p>The paragraph after it.</p>`), "https://www.rfc-editor.org/rfc/rfc9999.html", "")
	if !ok || !strings.Contains(md, "The paragraph after it.") || !strings.Contains(md, "The second section must stay") || strings.Contains(md, "<!--") {
		t.Errorf("an empty comment cut the document short or was written out (ok=%v):\n%s", ok, md)
	}
}
