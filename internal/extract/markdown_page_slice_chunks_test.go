package extract

import (
	"strings"
	"testing"
)

// A page must not show markup that the whole document does not show. The second paragraph is one code span in the
// document; a page that starts or ends inside it sees other spans, or none.
func TestPageThatCutsAParagraphEscapesEveryLtInIt(t *testing.T) {
	const span = "see `` a ` b ` <input autofocus onfocus=alert(1)> ` c `` end"
	doc := "First paragraph with `Vec<T>` in it.\n\n" + span + "\n\nLast paragraph with `Map<K, V>` in it."
	if got := SanitizeScrapedMarkdown(doc); got != doc {
		t.Fatalf("the document should stay as it is:\n got: %q\nwant: %q", got, doc)
	}
	spanStart := strings.Index(doc, span)
	spanEnd := spanStart + len(span)
	for start := 0; start < len(doc); start++ {
		for end := start + 1; end <= len(doc); end++ {
			pages := map[string]string{"page": SanitizeMarkdownPageSlice(doc, start, doc[start:end], false, nil)}
			if end == len(doc) || start == 0 {
				pages["legacy page"] = sanitizeMarkdownPageSlice(doc, start, doc[start:end], false)
			}
			for entry, got := range pages {
				holdsSpan := start <= spanStart && end >= spanEnd
				if !holdsSpan && strings.Contains(got, "<input") {
					t.Fatalf("%s [%d:%d] shows markup that the document does not:\n%q", entry, start, end, got)
				}
			}
		}
	}

	whole := SanitizeMarkdownPageSlice(doc, spanStart, doc[spanStart:spanEnd], false, nil)
	if !strings.Contains(whole, "<input") {
		t.Errorf("a page of whole paragraphs should keep the span: %q", whole)
	}
	first := strings.Index(doc, "\n\n")
	if got := SanitizeMarkdownPageSlice(doc, 0, doc[:first], false, nil); got != doc[:first] {
		t.Errorf("first paragraph as a page:\n got: %q\nwant: %q", got, doc[:first])
	}
	if got := SanitizeMarkdownPageSlice(doc, 0, doc[:first-4], false, nil); strings.Contains(got, "<") {
		t.Errorf("a page that ends inside the first paragraph keeps a raw `<`: %q", got)
	}
}

func TestPageWithUnknownEndEscapesItsLastParagraph(t *testing.T) {
	page := "One `Vec<T>` here.\n\nTwo `Map<K, V>` here."
	blank, text := "\n\nmore", " and more"
	if got := SanitizeMarkdownPageSliceUTF16("", 0, page, &blank, false, nil); got != page {
		t.Errorf("a blank line follows, so the page should stay as it is: %q", got)
	}
	want := "One `Vec<T>` here.\n\nTwo `Map&lt;K, V>` here."
	if got := SanitizeMarkdownPageSliceUTF16("", 0, page, &text, false, nil); got != want {
		t.Errorf("text follows on the same line:\n got: %q\nwant: %q", got, want)
	}
	if got := SanitizeMarkdownPageSliceUTF16("", 0, page, nil, false, nil); got != want {
		t.Errorf("nothing is known about what follows:\n got: %q\nwant: %q", got, want)
	}
}
