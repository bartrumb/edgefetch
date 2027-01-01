package extract

import (
	"context"
	"strings"
	"testing"
)

func pdfWithInfoTitle(title string) []byte {
	return []byte("%PDF-1.4\n1 0 obj << /Title " + title + " >> endobj\ntrailer << /Root 2 0 R /Info 1 0 R >>\n%%EOF")
}

// TestPDFInfoTitleIsCleanedLikeAScrapedTitle reads titles that hold markup, link syntax and terminal escapes. The
// title of a PDF is written by the file's author, so it must meet the same rules as the title of an HTML page.
func TestPDFInfoTitleIsCleanedLikeAScrapedTitle(t *testing.T) {
	for name, raw := range map[string]string{
		"markup":           `(Annual Report <script>alert\(1\)</script> <img src=x onerror=y>)`,
		"link syntax":      `(Annual Report [x]\(javascript:alert\(1\)\) ![i]\(http://tracker.example/p.png\))`,
		"terminal escape":  `(Annual \033[31mReport\007 \000 2026)`,
		"line breaks":      `(Annual Report\n\n# Heading\n\nmore)`,
		"direction marks":  "<FEFF202E0041006E006E00750061006C0020005200650070006F00720074>",
		"UTF-16LE":         "<FFFE41006E006E00750061006C0020005200650070006F0072007400>",
		"UTF-8 with mark":  "<EFBBBF416E6E75616C205265706F7274>",
		"PDFDocEncoding":   "<80416E6E75616C205265706F7274>",
		"very long string": "(" + strings.Repeat("Annual Report ", 400) + ")",
	} {
		got := PDFInfoTitle(context.Background(), pdfWithInfoTitle(raw))
		if !strings.Contains(got, "Annual") {
			t.Errorf("%s: title lost, got %q", name, got)
			continue
		}
		if want := SanitizeScrapedMetadataField(got, 240); got != want {
			t.Errorf("%s: title is not in its cleaned form: got %q, cleaned %q", name, got, want)
		}
		for _, bad := range []string{"<", "javascript:", "\x1b", "\x00", "\x07", "\n", "\u202e", "\ufeff", "\u0080"} {
			if strings.Contains(got, bad) {
				t.Errorf("%s: title holds %q: %q", name, bad, got)
			}
		}
		if n := len([]rune(got)); n > 240 {
			t.Errorf("%s: title has %d characters", name, n)
		}
	}
	if got := PDFInfoTitle(context.Background(), pdfWithInfoTitle("<FFFE41006E006E00750061006C0020005200650070006F0072007400>")); got != "Annual Report" {
		t.Errorf("UTF-16LE title: got %q", got)
	}
	if got := PDFInfoTitle(context.Background(), pdfWithInfoTitle("<80416E6E75616C205265706F7274>")); got != "\u2022Annual Report" {
		t.Errorf("PDFDocEncoding title: got %q", got)
	}
}
