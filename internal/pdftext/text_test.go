package pdftext

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

const helvetica = "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>"

func deflate(s string) string {
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	return buf.String()
}

// build makes a PDF whose objects 1 and 2 are the catalog and the page tree, with one page per content stream and extra
// objects from number 100.
func build(font string, pages []string, extra ...string) []byte {
	var b bytes.Buffer
	var kids []string
	b.WriteString("%PDF-1.7\n1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n")
	for i, content := range pages {
		n := 10 + 2*i
		kids = append(kids, fmt.Sprintf("%d 0 R", n))
		z := deflate(content)
		fmt.Fprintf(&b, "%d 0 obj << /Type /Page /Parent 2 0 R /Contents %d 0 R >> endobj\n", n, n+1)
		fmt.Fprintf(&b, "%d 0 obj << /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream endobj\n", n+1, len(z), z)
	}
	fmt.Fprintf(&b, "2 0 obj << /Type /Pages /Kids [%s] /Resources << /Font << /F1 3 0 R >> /XObject << /X1 100 0 R >> >> >> endobj\n", strings.Join(kids, " "))
	fmt.Fprintf(&b, "3 0 obj %s endobj\n", font)
	for i, e := range extra {
		fmt.Fprintf(&b, "%d 0 obj %s endobj\n", 100+i, e)
	}
	b.WriteString("trailer << /Root 1 0 R >>\n%%EOF")
	return b.Bytes()
}

func TestText(t *testing.T) {
	stream := func(dict, s string) string {
		return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(s), s)
	}
	for _, tc := range []struct {
		name, font string
		pages      []string
		extra      []string
		want       string
	}{
		{"lines and paragraphs", helvetica, []string{"BT /F1 10 Tf 72 700 Td (First line) Tj 0 -12 Td (second line) Tj 0 -30 Td (New paragraph) Tj ET"}, nil,
			"First line\nsecond line\n\nNew paragraph"},
		{"gap becomes a space", helvetica, []string{"BT /F1 10 Tf 72 700 Td [(Attention) -250 (is) -250 (all) 20 (ow)] TJ ET"}, nil, "Attention is allow"},
		{"words placed one by one", helvetica, []string{"BT /F1 10 Tf 1 0 0 1 72 700 Tm (ab) Tj 1 0 0 1 85 700 Tm (cd) Tj ET"}, nil, "ab cd"},
		{"columns far apart", helvetica, []string{"BT /F1 10 Tf 72 700 Td (Name) Tj 200 0 Td (Price) Tj ET"}, nil, "Name  Price"},
		{"raised text stays in its line", helvetica, []string{"BT /F1 10 Tf 72 700 Td (x) Tj 3 Ts (2) Tj ET"}, nil, "x2"},
		{"pages", helvetica, []string{"BT /F1 10 Tf (one) Tj ET", "BT /F1 10 Tf (two) Tj ET"}, nil, "one\n\ntwo"},
		{"string escapes", helvetica, []string{`BT /F1 10 Tf (\(a\\b\) \351 (c)) Tj ET`}, nil, `(a\b) é (c)`},
		{"ligatures by name", "<< /Type /Font /Subtype /Type1 /Encoding << /Differences [1 /fi /f_f 65 /uni00E9 /alpha /a.sc] >> >>",
			[]string{"BT /F1 10 Tf (\x01\x02ABC) Tj ET"}, nil, "fiffé\u03b1a"},
		{"two-byte font with a character map", "<< /Type /Font /Subtype /Type0 /Encoding /Identity-H /ToUnicode 100 0 R /DescendantFonts [<< /DW 500 /W [1 [400 600] 3 5 700] >>] >>",
			[]string{"BT /F1 10 Tf <00010002000300040005> Tj ET"},
			[]string{stream("", "1 beginbfchar <0001> <0048> endbfchar 2 beginbfrange <0002> <0003> <0065> <0004> <0005> [<006C006C> <D83DDE00>] endbfrange")}, "Hefll😀"},
		{"form inside a page", helvetica, []string{"q 1 0 0 1 72 700 cm /X1 Do Q"}, []string{stream("/Subtype /Form /Matrix [1 0 0 1 0 0]", "BT /F1 10 Tf (inside) Tj ET")}, "inside"},
		{"picture between texts", helvetica, []string{"BT /F1 10 Tf (a) Tj ET BI /W 1 ID \x00(EIx)\x01 EI BT /F1 10 Tf (b) Tj ET"}, nil, "ab"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := Text(context.Background(), build(tc.font, tc.pages, tc.extra...), 10)
			if tc.name == "picture between texts" {
				got = strings.ReplaceAll(got, "\n", "") // both texts are drawn in the same place
			}
			if err != nil || got != tc.want {
				t.Errorf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestPackedObjects(t *testing.T) {
	objs := "<< /Type /Catalog /Pages 2 0 R >> << /Type /Pages /Kids [4 0 R] /Resources << /Font << /F1 3 0 R >> >> >> " + helvetica + " << /Type /Page /Contents 5 0 R >>"
	var head strings.Builder
	for i, mark := range []string{"<< /Type /Catalog", "<< /Type /Pages", "<< /Type /Font", "<< /Type /Page /C"} {
		fmt.Fprintf(&head, "%d %d ", i+1, strings.Index(objs, mark))
	}
	z, text := deflate(head.String()+objs), "BT /F1 10 Tf (packed) Tj ET"
	pdf := fmt.Sprintf("%%PDF-1.5\n9 0 obj << /Type /ObjStm /N 4 /First %d /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream endobj\n"+
		"5 0 obj << /Length 999 >>\nstream\n%s\nendstream endobj\n8 0 obj << /Type /XRef /Root 1 0 R /Length 0 >>\nstream\n\nendstream endobj", head.Len(), len(z), z, text)
	if got, _, err := Text(context.Background(), []byte(pdf), 5); err != nil || got != "packed" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestLimitsAndErrors(t *testing.T) {
	pages := []string{"BT /F1 10 Tf (one) Tj ET", "BT /F1 10 Tf (two) Tj ET"}
	if got, more, err := Text(context.Background(), build(helvetica, pages), 1); err != nil || got != "one" || !more {
		t.Errorf("one page: %q, more %v, %v", got, more, err)
	}
	if got, more, err := Text(context.Background(), build(helvetica, pages), 2); err != nil || got != "one\n\ntwo" || more {
		t.Errorf("both pages: %q, more %v, %v", got, more, err)
	}
	if _, _, err := Text(context.Background(), build(helvetica, []string{"q Q"}), 1); !errors.Is(err, ErrNoText) {
		t.Errorf("page without text: %v", err)
	}
	locked := bytes.Replace(build(helvetica, pages), []byte("trailer <<"), []byte("trailer << /Encrypt 9 0 R"), 1)
	if _, _, err := Text(context.Background(), locked, 1); !errors.Is(err, ErrEncrypted) {
		t.Errorf("encrypted file: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := Text(ctx, build(helvetica, pages), 1); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	// A page tree and a form that contain themselves must end.
	loop := build(helvetica, []string{"/X1 Do"}, "<< /Subtype /Form /Length 24 >>\nstream\n/X1 Do /X1 Do /X1 Do   \nendstream")
	loop = bytes.Replace(loop, []byte("/Kids ["), []byte("/Kids [2 0 R "), 1)
	if _, _, err := Text(context.Background(), loop, 5); !errors.Is(err, ErrNoText) {
		t.Errorf("loop: %v", err)
	}
}

func FuzzText(f *testing.F) {
	f.Add(build(helvetica, []string{"BT /F1 10 Tf 72 700 Td [(Attention) -250 (is)] TJ ET"}))
	f.Add([]byte("%PDF-1.4\n1 0 obj [[[[<</A(\\"))
	f.Add([]byte("1 0 obj << /Type /Page /Contents 2 0 R /Resources << /Font << /F << /Subtype /Type0 /DescendantFonts [<< /W [0 99999999 1] >>] >> >> >> >> endobj 2 0 obj <<>> stream\nBT /F 1 Tf (ab) Tj\nendstream"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 64<<10 {
			return
		}
		if text, _, _ := Text(context.Background(), b, 5); len(text) > maxTextSize+1<<20 {
			t.Fatalf("%d bytes of text", len(text))
		}
	})
}
