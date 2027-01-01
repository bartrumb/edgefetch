package pdftext

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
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

func TestWorkAndOutputBounds(t *testing.T) {
	t.Run("long CMap value is capped and single text operator respects maxTextSize", func(t *testing.T) {
		longHex := strings.Repeat("0041", 128)
		cmap := "1 beginbfchar\n<41> <" + longHex + ">\nendbfchar\n"
		mapped := parseCMap([]byte(cmap), newParseBudget(context.Background(), len(cmap)))
		if got := len(mapped[0x41]); got != maxCMapValueBytes/2 {
			t.Fatalf("expected CMap value capped at %d bytes, got %d", maxCMapValueBytes/2, got)
		}

		// Repeat enough glyphs in one Tj operator to exceed maxTextSize if unchecked inside show().
		font := "<< /Type /Font /Subtype /Type1 /ToUnicode 100 0 R >>"
		streamObj := fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(cmap), cmap)
		glyphCount := (maxTextSize / (maxCMapValueBytes / 2)) + 2000
		pdf := build(font, []string{"BT /F1 10 Tf (" + strings.Repeat("A", glyphCount) + ") Tj ET"}, streamObj)
		text, _, err := Text(context.Background(), pdf, 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(text) > maxTextSize {
			t.Fatalf("text length %d exceeded maxTextSize %d", len(text), maxTextSize)
		}
	})

	t.Run("repeated font width and CMap ranges bound total work steps", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		b := newParseBudget(ctx, 4096)
		repeatedCMap := strings.Repeat("1 beginbfrange\n<0000> <00FF> <0041>\nendbfrange\n", 100)
		_ = parseCMap([]byte(repeatedCMap), b)
		if b.steps > 8192 {
			t.Fatalf("expected cancelled CMap parse to stop in bounded steps, ran %d", b.steps)
		}

		f := &file{objs: map[int]any{}, budget: newParseBudget(context.Background(), 4096)}
		ft := &font{widths: map[int]float64{}, scale: 0.001, missing: 1000}
		w := make([]any, 0, 300)
		for range 100 {
			w = append(w, float64(0), float64(4095), float64(500))
		}
		f.wideWidths(ft, w)
		if f.budget.steps > maxFontSteps+1024 {
			t.Fatalf("wideWidths exceeded bounded step count: %d", f.budget.steps)
		}
	})

	t.Run("trailer tokens without dict and duplicate object stream offsets stay bounded", func(t *testing.T) {
		raw := []byte("%PDF-1.4\n" + strings.Repeat("trailer(", 2048))
		f := parse(context.Background(), raw)
		if f.budget.scannedBytes > len(raw)*2 {
			t.Fatalf("non-dict trailer tokens scanned %d bytes for %d-byte input", f.budget.scannedBytes, len(raw))
		}

		head := strings.Repeat("7 0 ", 256)
		body := head + "(" + strings.Repeat("x", 4096) + ")"
		z := deflate(body)
		pdf := fmt.Sprintf("%%PDF-1.5\n9 0 obj << /Type /ObjStm /N 256 /First %d /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream endobj\ntrailer << /Root 1 0 R >>\n", len(head), len(z), z)
		f2 := parse(context.Background(), []byte(pdf))
		if f2.budget.scannedBytes > len(body)*2 {
			t.Fatalf("duplicate ObjStm offsets scanned %d bytes for %d-byte stream", f2.budget.scannedBytes, len(body))
		}
	})

	t.Run("cancelled context stops during parsing", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		raw := []byte("%PDF-1.4\n" + strings.Repeat("1 0 obj << /A (hello) >> endobj\n", 1000))
		if _, _, err := Text(ctx, raw, 5); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})

	t.Run("crafted PNG predictor and repeated unfiltered contents stay bounded", func(t *testing.T) {
		f := &file{objs: map[int]any{}, budget: newParseBudget(context.Background(), 1024)}
		tiny := []byte{0, 1, 2, 3}
		out := f.unpredict(tiny, dict{
			"Predictor":        float64(12),
			"Columns":          float64(65535),
			"Colors":           float64(65535),
			"BitsPerComponent": float64(65535),
		})
		if !bytes.Equal(out, tiny) {
			t.Fatalf("expected huge predictor to return input unchanged, got len=%d", len(out))
		}

		// Repeat a 1 MiB unfiltered stream 20 times in /Contents; total must stay <= maxStreamSize.
		chunk := bytes.Repeat([]byte("A"), 1<<20)
		f2 := &file{
			objs: map[int]any{
				1: stream{dict: dict{}, raw: chunk},
			},
			budget: newParseBudget(context.Background(), len(chunk)),
		}
		refs := make([]any, 20)
		for i := range refs {
			refs[i] = ref(1)
		}
		combined := f2.content(refs)
		if len(combined) > maxStreamSize {
			t.Fatalf("combined /Contents exceeded maxStreamSize: got %d > %d", len(combined), maxStreamSize)
		}
	})

	t.Run("infinite and huge float lengths and ObjStm offsets do not panic", func(t *testing.T) {
		buf := []byte("hello endstream")
		if got := streamEnd(buf, 0, dict{"Length": float64(1e30)}); got != 6 {
			t.Fatalf("expected fallback to endstream at 6, got %d", got)
		}
		f := &file{objs: map[int]any{}, budget: newParseBudget(context.Background(), 1024)}
		f.unpack(stream{
			dict: dict{"First": float64(1e30), "N": float64(1e30)},
			raw:  []byte("1 0 <<>>"),
		})
		f.unpack(stream{
			dict: dict{"First": float64(4), "N": float64(1)},
			raw:  []byte("1 1e30 <<>>"),
		})
	})

	t.Run("inline image ID without EI stops and inline font dicts are cached", func(t *testing.T) {
		raw := []byte("BT /F1 10 Tf BI /W 1 ID " + strings.Repeat("x", 256))
		f := &file{objs: map[int]any{}, budget: newParseBudget(context.Background(), len(raw))}
		r := &reader{file: f, ctx: context.Background(), fonts: map[any]*font{}}
		r.run(raw, nil, state{ctm: identity, scale: 1}, 0)
		if f.budget.scannedBytes < 256 {
			t.Fatalf("expected inline image scan to charge budget, got %d", f.budget.scannedBytes)
		}

		inline := dict{"Type": name("Font"), "Subtype": name("Type1"), "BaseFont": name("Helvetica")}
		ft1 := r.font(inline)
		ft2 := r.font(inline)
		if ft1 == nil || ft1 != ft2 {
			t.Fatalf("expected inline font dict to be cached: %p vs %p", ft1, ft2)
		}

		longGlyph := strings.Repeat("A_", 40) + "B"
		if got := glyphText(longGlyph); len(got) > 8 {
			t.Fatalf("expected glyphText underscore split capped at 8 segments, got %q", got)
		}
	})
}

func TestInfoTitle(t *testing.T) {
	asciiPDF := []byte("%PDF-1.4\n1 0 obj << /Title (Form W-9 (Rev. March 2024)) >> endobj\ntrailer << /Root 2 0 R /Info 1 0 R >>\n%%EOF")
	if got := InfoTitle(context.Background(), asciiPDF); got != "Form W-9 (Rev. March 2024)" {
		t.Fatalf("ascii title: got %q", got)
	}
	utf16PDF := []byte("%PDF-1.4\n1 0 obj << /Title <FEFF0046006F0072006D00200057002D0039> >> endobj\ntrailer << /Root 2 0 R /Info 1 0 R >>\n%%EOF")
	if got := InfoTitle(context.Background(), utf16PDF); got != "Form W-9" {
		t.Fatalf("utf16 title: got %q", got)
	}
}

func infoTitlePDF(title string) []byte {
	return []byte("%PDF-1.4\n1 0 obj << /Title " + title + " >> endobj\n3 0 obj (Form W-9 by reference) endobj\ntrailer << /Root 2 0 R /Info 1 0 R >>\n%%EOF")
}

func TestInfoTitleDecodesEveryTextStringEncoding(t *testing.T) {
	for name, tc := range map[string]struct{ raw, want string }{
		"UTF-16BE":                     {"<FEFF0046006F0072006D00200057002D0039>", "Form W-9"},
		"UTF-16LE":                     {"<FFFE46006F0072006D00200057002D003900>", "Form W-9"},
		"UTF-16BE surrogate pair":      {"<FEFFD83DDE000020004100200042>", "\U0001F600 A B"},
		"UTF-16LE surrogate pair":      {"<FFFE3DD800DE2000410020004200>", "\U0001F600 A B"},
		"UTF-16 unpaired high":         {"<FEFFD83D00410020004200>", "A B"},
		"UTF-16 unpaired low":          {"<FEFFDC000041002000420020>", "A B"},
		"UTF-16 odd length":            {"<FEFF00410020004200>", "A B"},
		"UTF-8 with mark":              {"<EFBBBF466F726D20572D39>", "Form W-9"},
		"UTF-8 without mark":           {"<436166C3A9204D656E75>", "Caf\u00e9 Menu"},
		"PDFDocEncoding punctuation":   {"<8041208542208D438E>", "\u2022A \u2013B \u201cC\u201d"},
		"PDFDocEncoding Latin-1 range": {"(Caf\\351 \\101\\102 x)", "Caf\u00e9 AB x"},
		"PDFDocEncoding euro":          {"<A0203130>", "\u20ac 10"},
		"PDFDocEncoding unassigned":    {"<419F42AD43E9>", "ABC\u00e9"},
		"control characters":           {"(A\\000B \\033[31mred\\007 x)", "AB [31mred x"},
		"C1 control in UTF-16":         {"<FEFF0041009B00420020004300>", "AB C"},
		"line breaks and tabs":         {"(Line one\\n\\nLine\\ttwo)", "Line one Line two"},
		"mark inside the text":         {"<FEFF0041FEFF00420020004300>", "AB C"},
		"indirect string":              {"3 0 R", "Form W-9 by reference"},
	} {
		if got := InfoTitle(context.Background(), infoTitlePDF(tc.raw)); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestInfoTitleCutsLongTitlesOnARuneBoundary(t *testing.T) {
	// An odd number of leading bytes puts both the raw cut and the output cut inside a two-byte rune.
	got := InfoTitle(context.Background(), infoTitlePDF("(a"+strings.Repeat("\u00e9", 3000)+" tail)"))
	if !utf8.ValidString(got) || len(got) > maxInfoTitleBytes || len(got) < maxInfoTitleBytes-utf8.UTFMax {
		t.Fatalf("got %d bytes, valid=%v", len(got), utf8.ValidString(got))
	}
	if got != "a"+strings.Repeat("\u00e9", (maxInfoTitleBytes-1)/2) {
		t.Fatalf("a long UTF-8 title must stay UTF-8, got %q...", got[:24])
	}
}

func FuzzInfoTitle(f *testing.F) {
	f.Add([]byte("Form W-9"))
	f.Add([]byte{0xfe, 0xff, 0xd8, 0x3d})
	f.Add([]byte{0xff, 0xfe, 0x41})
	f.Add([]byte{0xef, 0xbb, 0xbf, 0xc3})
	f.Fuzz(func(t *testing.T, raw []byte) {
		got := decodeTextString(raw)
		if !utf8.ValidString(got) {
			t.Fatalf("decoded title is not UTF-8: %q", got)
		}
		for _, r := range got {
			if r < 0x20 || (r >= 0x7f && r < 0xa0) {
				t.Fatalf("decoded title holds control character %U", r)
			}
		}
	})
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
