package pdftext

import (
	"bytes"
	"context"
	"errors"
	"math"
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
