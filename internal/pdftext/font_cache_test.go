package pdftext

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
)

// fontCyclePDF selects fonts F0..F(fonts-1) in turn, rounds times over, then writes "done".
func fontCyclePDF(fonts, rounds int) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n")
	var names, content strings.Builder
	for i := 0; i < fonts; i++ {
		fmt.Fprintf(&names, "/F%d %d 0 R ", i, 1000+i)
		fmt.Fprintf(&b, "%d 0 obj << /Type /Font /Subtype /Type1 /FirstChar 0 /Widths [%s] >> endobj\n", 1000+i, strings.Repeat("9 ", 16))
		fmt.Fprintf(&content, "/F%d 1 Tf ", i)
	}
	z := deflate(strings.Repeat(content.String(), rounds) + "BT /F0 10 Tf 72 700 Td (done) Tj ET")
	fmt.Fprintf(&b, "10 0 obj << /Type /Page /Parent 2 0 R /Contents 11 0 R >> endobj\n")
	fmt.Fprintf(&b, "11 0 obj << /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream endobj\n", len(z), z)
	fmt.Fprintf(&b, "2 0 obj << /Type /Pages /Kids [10 0 R] /Resources << /Font << %s >> >> >> endobj\n", names.String())
	b.WriteString("trailer << /Root 1 0 R >>\n%%EOF")
	return b.Bytes()
}

func TestFontBuildsAreChargedToTheParseBudget(t *testing.T) {
	read := func(fonts, rounds int) (*reader, string) {
		f := parse(context.Background(), fontCyclePDF(fonts, rounds))
		r := &reader{file: f, ctx: context.Background(), fonts: map[any]*font{}}
		pages := f.pages(1)
		if len(pages) != 1 {
			t.Fatalf("want 1 page, got %d", len(pages))
		}
		r.run(f.content(pages[0].dict["Contents"]), pages[0].resources, state{ctm: identity, scale: 1}, 0)
		return r, r.out.String()
	}
	// As many fonts as the cache holds: each is built once however often it is selected.
	r, text := read(maxCachedFonts, 100)
	if !strings.Contains(text, "done") || r.file.budget.stopped {
		t.Fatalf("a page that reuses cached fonts must be read to its end, got %q stopped=%v", text, r.file.budget.stopped)
	}
	if len(r.fonts) != maxCachedFonts {
		t.Fatalf("cache holds %d fonts, want %d", len(r.fonts), maxCachedFonts)
	}
	start := r.file.budget.steps
	for range 100 {
		for i := range maxCachedFonts {
			r.font(ref(1000 + i))
		}
	}
	if got := r.file.budget.steps - start; got != 0 {
		t.Fatalf("selecting cached fonts cost %d steps", got)
	}
	r.font(ref(5000))
	r.font(ref(1000))
	if got := r.file.budget.steps - start; got != 2*fontBuildSteps {
		t.Fatalf("a new font and the one it displaced cost %d steps, want %d", got, 2*fontBuildSteps)
	}
	// One font more than the cache holds, selected in turn: every selection rebuilds, until the budget ends the page.
	r, text = read(maxCachedFonts+1, 100)
	if !r.file.budget.stopped || strings.Contains(text, "done") {
		t.Fatalf("rebuilding fonts without end must exhaust the parse budget, got %q stopped=%v", text, r.file.budget.stopped)
	}
	if len(r.fonts) > maxCachedFonts {
		t.Fatalf("cache grew to %d fonts", len(r.fonts))
	}
	// A page with a few more fonts than the cache holds, each used once, is still read whole.
	if _, text = read(maxCachedFonts+40, 1); !strings.Contains(text, "done") {
		t.Fatalf("more fonts than the cache holds must still be read, got %q", text)
	}
	// A font reference that is no dictionary is built once too.
	r = &reader{file: parse(context.Background(), fontCyclePDF(1, 1)), ctx: context.Background(), fonts: map[any]*font{}}
	start = r.file.budget.steps
	for range 1000 {
		r.font(nil)
		r.font(name("junk"))
	}
	if got := r.file.budget.steps - start; got != fontBuildSteps {
		t.Fatalf("1000 selections of a missing font cost %d steps, want %d", got, fontBuildSteps)
	}
}

func BenchmarkTextFontsBeyondTheCache(b *testing.B) {
	pdf := fontCyclePDF(maxCachedFonts+1, 2000)
	b.ReportAllocs()
	for b.Loop() {
		_, _, _ = Text(context.Background(), pdf, 5)
	}
}
