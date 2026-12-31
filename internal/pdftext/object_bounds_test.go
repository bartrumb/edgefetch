package pdftext

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
)

func TestStreamEndAndNumberOverflowGuards(t *testing.T) {
	b := []byte("hello\nendstream")
	if end := streamEnd(b, 0, dict{"Length": math.Inf(1)}); end != 6 {
		t.Fatalf("streamEnd(+Inf) = %d, want 6", end)
	}
	if end := streamEnd(b, 0, dict{"Length": float64(math.MaxInt64)}); end != 6 {
		t.Fatalf("streamEnd(MaxInt64) = %d, want 6", end)
	}
	if end := streamEnd(b, len(b)+5, dict{"Length": 1.0}); end != len(b) {
		t.Fatalf("streamEnd(out-of-bounds start) = %d, want %d", end, len(b))
	}
	// +Inf token in lexer must not return +Inf float.
	lex := &lexer{b: []byte("+Inf"), budget: newParseBudget(t.Context(), 100)}
	v, err := lex.next(0)
	if err != nil {
		t.Fatalf("lexer.next(+Inf): %v", err)
	}
	if f, ok := v.(float64); !ok || math.IsInf(f, 0) || math.IsNaN(f) {
		t.Fatalf("expected finite fallback for +Inf token, got %#v", v)
	}
	// Out-of-range ref number must not coerce to negative/overflowed ref.
	reduced := reduceRef([]any{float64(1 << 40), 0.0, op("R")})
	if len(reduced) != 3 {
		t.Fatalf("expected oversized ref not reduced, got %#v", reduced)
	}
}

func TestUnclosedHexStringKeepsLastDigit(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want []byte
	}{
		{"<4142>", []byte("AB")},
		{"<4142", []byte("AB")},
		{"<4", []byte{0x40}},
		{"<", []byte{}},
		{"<>", []byte{}},
	} {
		b := newParseBudget(context.Background(), 1024)
		lex := &lexer{b: []byte(tc.raw), budget: b}
		got := lex.hex()
		if !bytes.Equal(got, tc.want) {
			t.Errorf("hex(%q) = %x, want %x", tc.raw, got, tc.want)
		}
		if lex.i != len(tc.raw) {
			t.Errorf("hex(%q) advanced cursor to %d, want %d", tc.raw, lex.i, len(tc.raw))
		}
		if b.scannedBytes != len(tc.raw) {
			t.Errorf("hex(%q) charged %d bytes, want %d", tc.raw, b.scannedBytes, len(tc.raw))
		}
	}
}

func TestWideWidthsAndCMapBoundsSafety(t *testing.T) {
	f := &file{objs: map[int]any{}, budget: newParseBudget(context.Background(), 4096)}
	ft := &font{widths: map[int]float64{}, scale: 0.001, missing: 1000}
	f.wideWidths(ft, []any{
		math.NaN(), float64(5), float64(500),
		math.Inf(1), float64(5), float64(500),
		float64(-1), float64(5), float64(500),
		float64(10), float64(5), float64(500),
		float64(0), float64(maxFontCodeID + 1), float64(500),
		math.Inf(-1), []any{float64(400)},
		float64(65), float64(66), float64(600),
		float64(70), []any{float64(750)},
	})
	if len(ft.widths) != 3 || ft.widths[65] != 600 || ft.widths[66] != 600 || ft.widths[70] != 750 {
		t.Fatalf("unexpected wideWidths result: %+v", ft.widths)
	}

	// High 32-bit CMap ranges must not overflow on 32-bit targets and inverted ranges must be skipped.
	cmap := "3 beginbfrange\n" +
		"<0005> <0002> <0041>\n" +
		"<7FFFFFFE> <7FFFFFFF> <0041>\n" +
		"<FFFFFFFE> <FFFFFFFF> <0041>\n" +
		"endbfrange\n"
	mapped := parseCMap([]byte(cmap), newParseBudget(context.Background(), len(cmap)))
	if mapped[0x7FFFFFFE] != "A" || mapped[0x7FFFFFFF] != "B" {
		t.Fatalf("expected high valid int32 CMap entries mapped, got %+v", mapped)
	}
	if _, hasInverted := mapped[5]; hasInverted {
		t.Fatalf("inverted CMap range should not be mapped: %+v", mapped)
	}
}

func TestNonPositiveMaxPagesDoesNotPanic(t *testing.T) {
	pdf := build(helvetica, []string{"BT /F1 10 Tf (hello) Tj ET"})
	for _, maxPages := range []int{0, -1, -100, math.MinInt} {
		if text, more, err := Text(context.Background(), pdf, maxPages); text != "" || more || !errors.Is(err, ErrNoText) {
			t.Errorf("Text(maxPages=%d) = %q, %v, %v; want '', false, ErrNoText", maxPages, text, more, err)
		}
		if text, more, err := PagedText(context.Background(), pdf, maxPages); text != "" || more || !errors.Is(err, ErrNoText) {
			t.Errorf("PagedText(maxPages=%d) = %q, %v, %v; want '', false, ErrNoText", maxPages, text, more, err)
		}
	}
}

func TestObjectStreamTokenAndRetentionBounds(t *testing.T) {
	longWord := strings.Repeat("a", maxWordBytes+1024)
	for _, raw := range []string{"/" + longWord, longWord} {
		b := newParseBudget(context.Background(), len(raw)*4)
		lex := &lexer{b: []byte(raw), budget: b}
		if v, err := lex.next(0); err == nil || v != nil {
			t.Fatalf("expected oversized token %d bytes to fail, got v=%#v err=%v", len(raw), v, err)
		}
		if b.scannedBytes < len(longWord) {
			t.Fatalf("expected scannedBytes >= %d for skipped long token, got %d", len(longWord), b.scannedBytes)
		}
	}

	var head strings.Builder
	const entries = 40
	for i := range entries {
		fmt.Fprintf(&head, "%d %d ", 100+i, i)
	}
	payload := append([]byte(head.String()), bytes.Repeat([]byte("a"), 32<<10)...)
	z := deflate(string(payload))
	pdf := fmt.Sprintf("%%PDF-1.5\n1 0 obj << /Type /ObjStm /N %d /First %d /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream endobj\ntrailer << /Root 2 0 R >>\n", entries, head.Len(), len(z), z)
	f := parse(context.Background(), []byte(pdf))
	for id, obj := range f.objs {
		if id >= 100 {
			t.Fatalf("unexpected bare object %d retained: %#v", id, obj)
		}
	}
	if f.budget.scannedBytes < len(payload) {
		t.Fatalf("expected ObjStm word scans to charge scannedBytes, got %d", f.budget.scannedBytes)
	}
}

func TestObjectScanSkipsTrailingCommentOnce(t *testing.T) {
	raw := []byte("%PDF-1.4\n" + strings.Repeat("%1 0 obj<<>>", 4000))
	f := parse(context.Background(), raw)
	if f.budget.steps >= 32 {
		t.Fatalf("expected single-pass scan of trailing comment line, got %d steps", f.budget.steps)
	}
	if f.budget.scannedBytes < len(raw)/2 || f.budget.scannedBytes > len(raw)*2 {
		t.Fatalf("expected scannedBytes near %d, got %d", len(raw), f.budget.scannedBytes)
	}
}

func TestFontProgramEncodingStreamBounds(t *testing.T) {
	var enc [256]string
	prog := "/Encoding 256 array\n0 1 255 {1 index exch /.notdef put} for\ndup 65 /A put\ndup 66/B put\n% dup 65 /Z put\nreadonly def\neexec\ndup 65 /C put"
	fontProgramEncoding([]byte(prog), &enc)
	if enc[65] != "A" || enc[66] != "B" {
		t.Fatalf("unexpected Type 1 encoding parse: 65=%q 66=%q", enc[65], enc[66])
	}

	std := [256]string{65: "keep"}
	fontProgramEncoding([]byte("/Encoding StandardEncoding def"), &std)
	if std[65] != "keep" {
		t.Fatalf("StandardEncoding should leave existing table unchanged, got %q", std[65])
	}

	slashes := append([]byte("/Encoding "), bytes.Repeat([]byte("/"), 256<<10)...)
	allocs := testing.AllocsPerRun(5, func() {
		var tmp [256]string
		fontProgramEncoding(slashes, &tmp)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocations scanning slash-heavy encoding header, got %v", allocs)
	}
}
