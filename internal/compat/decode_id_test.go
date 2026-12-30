package compat

import "testing"

func TestDecodeIDRejectsTraversalAndControlChars(t *testing.T) {
	for _, bad := range []string{".", "..", "a%2Fb", "a%5Cb", "%2e%2e", "abc%00def", "abc%0ddef"} {
		if got, ok := decodeID(bad); ok {
			t.Errorf("decodeID(%q) = %q, ok=true; want rejected", bad, got)
		}
	}
	if got, ok := decodeID("crawl_123-abc"); !ok || got != "crawl_123-abc" {
		t.Fatalf("decodeID(valid) = %q, %v", got, ok)
	}
}
