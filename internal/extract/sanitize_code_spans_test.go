package extract

import (
	"strings"
	"testing"
)

// The inputs below put markup after backticks that a Markdown reader does not pair the way a plain left-to-right scan
// of the paragraph does. The sanitizer may keep a `<` raw only inside a code span that every reader sees.
func TestLtIsEscapedWhereReadersPairBackticksDifferently(t *testing.T) {
	const tag = "<input autofocus onfocus=alert(1)>"
	cases := map[string]string{
		"list items":                  "- a `\n- b ` c ` " + tag + " ` d",
		"ordered list items":          "1. a `\n2. b ` c ` " + tag + " ` d",
		"paragraph then list":         "a `\n- b ` c ` " + tag + " ` d",
		"atx heading":                 "# Title `\nb ` c ` " + tag + " ` d",
		"setext heading":              "Title `\n=====\nb ` c ` " + tag + " ` d",
		"thematic break":              "a `\n***\nb ` c ` " + tag + " ` d",
		"link reference definition":   "[x]: /u \"`\"\na ` b ` " + tag + " ` c",
		"definition label":            "[x`y]: /u\na ` b ` " + tag + " ` c",
		"definition on three lines":   "[x]:\n/u\n\"t`\"\na ` b ` " + tag + " ` c",
		"indented code":               "p\n\n    code `\nb ` c ` " + tag + " ` d",
		"link title, double quotes":   "[a](/u \"t`\") d ` e ` " + tag + " ` f",
		"link title, single quotes":   "[a](/u 't`') d ` e ` " + tag + " ` f",
		"link title, parentheses":     "[a](/u (t`)) d ` e ` " + tag + " ` f",
		"link title on next line":     "[a](/u \"t\n`\") d ` e ` " + tag + " ` f",
		"link destination in angles":  "[a](</u`>) d ` e ` " + tag + " ` f",
		"image title":                 "![a](https://example.com/i.png \"t`\") d ` e ` " + tag + " ` f",
		"reference link label":        "[a][x`y] d ` e ` " + tag + " ` f\n\n[x`y]: /u",
		"shortcut reference label":    "[a`b] ` `" + tag + "`\n\n[a`b]: /u",
		"collapsed reference label":   "[a`b][] ` `" + tag + "`\n\n[a`b]: /u",
		"image reference label":       "![a`b] ` `" + tag + "`\n\n[a`b]: /u",
		"label over two lines":        "[a\n`b] ` `" + tag + "`\n\n[a\n`b]: /u",
		"label in a list item":        "- [a`b] ` `" + tag + "`\n\n[a`b]: /u",
		"label in a table cell":       "| h |\n| --- |\n| [a`b] ` `" + tag + "` |\n\n[a`b]: /u",
		"footnote label":              "[^a`b] ` `" + tag + "`\n\n[^a`b]: note",
		"footnote in a list item":     "- [^a`]: x ` `" + tag + "`",
		"table cells":                 "| h1 | h2 |\n| --- | --- |\n| ` | ` c ` " + tag + " ` |",
		"table without outer pipes":   "h1 | h2\n--- | ---\n`a | " + tag + "` b",
		"table header without pipes":  "`h | " + tag + "` | Value\n--- | ---\na | b",
		"backslash before two ticks":  "\\`` a ` " + tag + " ` b",
		"backslash before the close":  "` a \\` " + tag + " ` b `",
		"bare CR line ending":         "a `\rb ` c ` " + tag + " ` d",
		"span over two lines":         "a ` b\nc ` " + tag + " ` d `",
		"runs of unequal length":      "`` a ` " + tag + " ` b",
		"label that starts in a span": "_y `a[` b] `x_ " + tag + "`\n\n[` b]: /u",
		"label after an escaped ]":    "[a \\] `b] ` c `" + tag + "`\n\n[a \\] `b]: /u",
		"blockquote":                  "> a `\nb ` c ` " + tag + " ` d",
	}
	for name, md := range cases {
		t.Run(name, func(t *testing.T) {
			for entry, got := range map[string]string{
				"document": SanitizeScrapedMarkdown(md),
				"page":     SanitizeMarkdownPageSlice(md, 0, md, false, nil),
				"escaper":  escapeResidualLtPreservingCodeSpansLinear(md, false),
			} {
				if strings.Contains(got, "<") {
					t.Errorf("%s keeps a raw `<`:\n in: %q\nout: %q", entry, md, got)
				}
			}
		})
	}
}

// Readers that link bare addresses take the characters up to the next space, a backtick included. The document
// sanitizer puts a space between the two; a page is not rewritten, so the escaper has to see it.
func TestLtIsEscapedWhereABareAddressRunsIntoABacktick(t *testing.T) {
	const tag = "<input autofocus onfocus=alert(1)>"
	for _, md := range []string{
		"https://example.com/a` b ` c ` " + tag + " ` d",
		"www.example.com/a` b ` c ` " + tag + " ` d",
		"WWW.example.com/a` b ` c ` " + tag + " ` d",
	} {
		if got := SanitizeMarkdownPageSlice(md, 0, md, false, nil); strings.Contains(got, "<") {
			t.Errorf("page keeps a raw `<`:\n in: %q\nout: %q", md, got)
		}
		doc := SanitizeScrapedMarkdown(md)
		if !strings.Contains(doc, "/a ` b `") {
			t.Errorf("the document sanitizer should part the address from the backtick: %q", doc)
		}
	}
}

func TestLtIsEscapedAfterBackticksInExtractedPages(t *testing.T) {
	const code = "<code>&lt;input autofocus onfocus=alert(1)&gt;</code>"
	page := func(body string) string {
		return "<!doctype html><html><head><title>T</title></head><body><main><article><h1>Doc title</h1>" +
			"<p>Some introduction text for the article that is long enough to count as content.</p>" + body +
			"<p>More closing text for the article so that it is read as the main content.</p></article></main></body></html>"
	}
	cases := map[string]string{
		"list items":     "<ul><li>a `</li><li>b ` c " + code + " d</li></ul>",
		"table cells":    "<table><thead><tr><th>h1</th><th>h2</th></tr></thead><tbody><tr><td>key `</td><td>press ` then " + code + " ok</td></tr></tbody></table>",
		"backslash tick": "<p>\\`` a " + code + " b</p>",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			doc := ExtractHTMLDocumentFull(page(body), FullExtractOptions{BaseURL: "https://example.com/p"})
			got := SanitizeScrapedMarkdown(doc.Markdown)
			if !strings.Contains(got, "input autofocus") {
				t.Fatalf("the code text is gone: %q", got)
			}
			if strings.Contains(got, "<input") {
				t.Errorf("raw `<input` after extraction: %q", got)
			}
		})
	}
}

func TestLtStaysRawInCodeSpansThatEveryReaderPairs(t *testing.T) {
	cases := map[string]struct{ md, want string }{
		"generic type":           {"A `Vec<T>` holds values.", "A `Vec<T>` holds values."},
		"promise":                {"Returns `Promise<void>` over HTTP/2.", "Returns `Promise<void>` over HTTP/2."},
		"component":              {"Wrap it in `<SomeContext>` first.", "Wrap it in `<SomeContext>` first."},
		"two spans on a line":    {"Use `Vec<T>` or `Option<T>`.", "Use `Vec<T>` or `Option<T>`."},
		"double backticks":       {"Write `` `a` < b `` here.", "Write `` `a` < b `` here."},
		"spans on several lines": {"Use `Vec<T>` here\nand `Map<K, V>` there.", "Use `Vec<T>` here\nand `Map<K, V>` there."},
		"list items":             {"- `Vec<T>` one\n- `Option<T>` two", "- `Vec<T>` one\n- `Option<T>` two"},
		"heading then text":      {"# The `Vec<T>` type\nSee `Box<T>` too.", "# The `Vec<T>` type\nSee `Box<T>` too."},
		"table cells":            {"| Type | Use |\n| --- | --- |\n| `Vec<T>` | a list |", "| Type | Use |\n| --- | --- |\n| `Vec<T>` | a list |"},
		"link before a span":     {"See [the docs](https://example.com/docs) for `Vec<T>`.", "See [the docs](https://example.com/docs) for `Vec<T>`."},
		"span as link text":      {"[`Vec<T>`](https://example.com/vec) is a list.", "[`Vec<T>`](https://example.com/vec) is a list."},
		"brackets inside a span": {"Use `Map<K, V[]>` or `a[0] < b`.", "Use `Map<K, V[]>` or `a[0] < b`."},
		"span after a checkbox":  {"[x] done with `Vec<T>`", "[x] done with `Vec<T>`"},
		"address inside a span":  {"Call `GET https://example.com/v1/items` and read `List<Item>`.", "Call `GET https://example.com/v1/items` and read `List<Item>`."},
		"escaped tick then span": {"A \\` mark and `Vec<T>`.", "A \\` mark and `Vec<T>`."},
		"prose beside a span":    {"a < b and `c < d`", "a &lt; b and `c < d`"},
		"other chunk is unsafe":  {"odd ` tick <b>\n\nA `Vec<T>` here.", "odd ` tick &lt;b>\n\nA `Vec<T>` here."},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := SanitizeScrapedMarkdown(c.md); got != c.want {
				t.Errorf("document:\n got: %q\nwant: %q", got, c.want)
			}
			if got := SanitizeMarkdownPageSlice(c.md, 0, c.md, false, nil); got != c.want {
				t.Errorf("page:\n got: %q\nwant: %q", got, c.want)
			}
		})
	}
}

func TestScanChunkCodeSpansPairsPerLineAndCell(t *testing.T) {
	cases := map[string]struct {
		chunk string
		spans []string
		same  bool
	}{
		"one span":                      {"a `b` c", []string{"b"}, true},
		"inner shorter run":             {"`` a ` b ``", []string{" a ` b "}, true},
		"bracket left open in a span":   {"`a[` b] `c`", nil, false},
		"escaped bracket before a span": {"[a \\] `b] ` c `d`", nil, false},
		"open run":                      {"a `b` c `", []string{"b"}, false},
		"run open at line end":          {"a `\nb ` c", nil, false},
		"run open at cell end":          {"a ` | ` b", nil, false},
		"span in each cell":             {"`a` | `b`", []string{"a", "b"}, true},
		"tick in a link title":          {"[a](/u \"`\") `b`", nil, false},
		"tick after plain link":         {"[a](/u) `b`", []string{"b"}, true},
		"span ends a label":             {"[a`b] ` `c`", nil, false},
		"span inside a label":           {"[a `b` c] `d`", []string{"b", "d"}, true},
		"brackets in a span":            {"[a] `b[0]` c", []string{"b[0]"}, true},
		"bracket closed in a span, label opened before it": {"[a `b[0]]` c", nil, false},
		"no backticks": {"a < b", nil, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			found := scanChunkCodeSpans(c.chunk)
			if found.sameForEveryReader() != c.same {
				t.Fatalf("sameForEveryReader = %v, want %v (%+v)", found.sameForEveryReader(), c.same, found)
			}
			if !c.same {
				return
			}
			var got []string
			for _, sp := range found.spans {
				got = append(got, c.chunk[sp.openEnd:sp.closeStart])
			}
			if strings.Join(got, "\x00") != strings.Join(c.spans, "\x00") {
				t.Errorf("spans = %q, want %q", got, c.spans)
			}
		})
	}
}

// One long line of spans that each hold a pipe used to cost a scan of the line per span.
func BenchmarkSanitizeManyPipeSpansOnOneLine(b *testing.B) {
	for _, shape := range []struct{ name, unit, lead, tail string }{
		{"lt in every span", "`a|<` ", "|", ""},
		{"one lt at the end", "`a|b` ", "|", "<"},
		{"table row", "`a|<` ", "| h |\n|---|\n|", ""},
		{"spans without pipes", "`a<b` ", "", ""},
	} {
		md := shape.lead + strings.Repeat(shape.unit, (512<<10)/len(shape.unit)) + shape.tail
		b.Run(shape.name, func(b *testing.B) {
			b.SetBytes(int64(len(md)))
			for b.Loop() {
				_ = SanitizeScrapedMarkdown(md)
			}
		})
	}
}
