package extract

import (
	"strings"
	"testing"
)

// definitionTermLine returns the bold term line the generic reader writes for one <dt>.
func definitionTermLine(t *testing.T, dt string) string {
	t.Helper()
	page := `<!doctype html><html><head><title>Glossary of terms page</title></head><body><main><h1>Glossary</h1>` +
		`<p>Some introduction paragraph that is long enough to be kept as real content for this page.</p><dl>` + dt +
		`<dd>The definition text of the term goes here and is long enough.</dd></dl>` +
		`<p>Closing paragraph with more words to keep the extraction stable.</p></main></body></html>`
	doc := ExtractHTMLDocumentFull(page, FullExtractOptions{BaseURL: "https://example.com/glossary"})
	for _, line := range strings.Split(doc.Markdown, "\n") {
		if strings.HasPrefix(line, "**") {
			return line
		}
	}
	t.Fatalf("no term line for %s in:\n%s", dt, doc.Markdown)
	return ""
}

func TestDefinitionTermKeepsLiteralStarsAndLinkAddresses(t *testing.T) {
	for dt, want := range map[string]string{
		`<dt>2 * 3 * 4</dt>`:                                                 `**2 \* 3 \* 4**`,
		`<dt>*.txt and *.md</dt>`:                                            `**\*.txt and \*.md**`,
		`<dt>char **argv</dt>`:                                               `**char \*\*argv**`,
		`<dt>*literal*</dt>`:                                                 `**\*literal\***`,
		`<dt><em>em</em> plain*star</dt>`:                                    `**em plain\*star**`,
		`<dt><strong>Term</strong></dt>`:                                     `**Term**`,
		`<dt><b>bold</b> and <i>it</i></dt>`:                                 `**bold and it**`,
		`<dt><b>*</b></dt>`:                                                  `**\***`,
		`<dt><a href="https://example.com/src/**/*.js">all js</a></dt>`:      `**[all js](https://example.com/src/**/*.js)**`,
		`<dt><a href="https://example.com/search?q=*&amp;r=*">wild</a></dt>`: `**[wild](https://example.com/search?q=*&r=*)**`,
		`<dt><a href="https://example.com/a*b">glob</a> and <a href="https://example.com/c*d">glob2</a></dt>`: `**[glob](https://example.com/a*b) and [glob2](https://example.com/c*d)**`,
		`<dt><a href="https://example.com/a*b">glob *</a></dt>`:                                               `**[glob \*](https://example.com/a*b)**`,
		`<dt><a href="https://example.com/x"><em>linked</em> term</a></dt>`:                                   `**[linked term](https://example.com/x)**`,
		`<dt><code>*args</code>, <code>**kwargs</code></dt>`:                                                  "**`*args`, `**kwargs`**",
		`<dt>C:\</dt>`: `**C:\\**`,
	} {
		if got := definitionTermLine(t, dt); got != want {
			t.Errorf("%s\n got  %s\n want %s", dt, got, want)
		}
	}
}

func TestEscapeStarsForBoldTermLeavesCodeAndLinkDestinationsAlone(t *testing.T) {
	for term, want := range map[string]string{
		"plain":                       "plain",
		"a*b":                         `a\*b`,
		`already \* escaped`:          `already \* escaped`,
		"`a*b` and c*d":               "`a*b` and c\\*d",
		"`unclosed a*b":               "`unclosed a\\*b",
		"[t*](https://e.com/a*b) c*":  `[t\*](https://e.com/a*b) c\*`,
		"[t](https://e.com/a_(b*)) *": `[t](https://e.com/a_(b*)) \*`,
		"x](y *z*":                    `x](y \*z\*`,
		"x](y *z* and [l](u*v) *":     `x](y \*z\* and [l](u*v) \*`,
		"f(*args)":                    `f(\*args)`,
		`C:\`:                         `C:\\`,
		`a*b\`:                        `a\*b\\`,
		`even \\`:                     `even \\`,
	} {
		if got := escapeUnescapedStarsForBoldTerm(term); got != want {
			t.Errorf("%q: got %q, want %q", term, got, want)
		}
	}
}

func BenchmarkEscapeStarsForBoldTermUnclosedLinks(b *testing.B) {
	term := strings.Repeat("x](y *z* ", 20_000)
	b.ReportAllocs()
	for b.Loop() {
		_ = escapeUnescapedStarsForBoldTerm(term)
	}
}
