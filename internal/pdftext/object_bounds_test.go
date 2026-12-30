package pdftext

import (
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
