package artifactsearch

import (
	"fmt"
	"math"
	"testing"
)

func TestCursorRejectsInt32OverflowOffsets(t *testing.T) {
	q, err := ParseQuery(map[string]any{"text": "needle"}, "doc|raw")
	if err != nil {
		t.Fatalf("ParseQuery failed: %v", err)
	}
	hugeOff := int64(math.MaxInt32) + 1
	badOffsetCursor := fmt.Sprintf("s1.%s.%d.0", q.Key, hugeOff)
	if _, qErr := ParseQuery(map[string]any{"text": "needle", "cursor": badOffsetCursor}, "doc|raw"); qErr == nil || qErr.Code != "invalid_cursor" {
		t.Fatalf("expected invalid_cursor for >MaxInt32 offset, got %+v", qErr)
	}
	badBeforeCursor := fmt.Sprintf("s1.%s.0.%d", q.Key, hugeOff)
	if _, qErr := ParseQuery(map[string]any{"text": "needle", "cursor": badBeforeCursor}, "doc|raw"); qErr == nil || qErr.Code != "invalid_cursor" {
		t.Fatalf("expected invalid_cursor for >MaxInt32 before count, got %+v", qErr)
	}

	okCursor := fmt.Sprintf("s1.%s.%d.%d", q.Key, math.MaxInt32, math.MaxInt32)
	parsed, qErr := ParseQuery(map[string]any{"text": "needle", "cursor": okCursor}, "doc|raw")
	if qErr != nil || parsed.Resume != math.MaxInt32 || parsed.Before != math.MaxInt32 {
		t.Fatalf("expected MaxInt32 cursor accepted, got parsed=%+v err=%+v", parsed, qErr)
	}
}

func TestIntArgClampsExtremeFloatValues(t *testing.T) {
	if got := intArg(math.Inf(1), 10, 1, 100); got != 100 {
		t.Fatalf("intArg(+Inf) = %d, want 100", got)
	}
	if got := intArg(math.Inf(-1), 10, 1, 100); got != 1 {
		t.Fatalf("intArg(-Inf) = %d, want 1", got)
	}
	if got := intArg(float64(1<<50), 10, 1, 100); got != 100 {
		t.Fatalf("intArg(2^50) = %d, want 100", got)
	}
	if got := intArg(math.NaN(), 10, 1, 100); got != 10 {
		t.Fatalf("intArg(NaN) = %d, want 10", got)
	}
}
