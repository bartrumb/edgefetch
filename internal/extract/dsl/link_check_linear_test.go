package dsl

import (
	"strings"
	"testing"
	"time"
)

// TestNeutralizeLinksIsLinear: a page can hold one long line of link reference markers. The limit is far above the normal
// time (milliseconds); the quadratic version needed about a minute for this size.
func TestNeutralizeLinksIsLinear(t *testing.T) {
	const size = 1_000_000
	for _, unit := range []string{"]: ", "]:", "[a]:x ", "[a]: https://example.com/ ", "]:\t"} {
		in := strings.Repeat(unit, size/len(unit))
		start := time.Now()
		neutralizeUnsafeMarkdownLinksLinear(in)
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("%q repeated to %d bytes took %s", unit, size, d)
		}
	}
}

func TestNeutralizeReferenceDestinations(t *testing.T) {
	for in, want := range map[string]string{
		"[a]: javascript:alert(1) \"t\"\nnext":     "[a]: #\nnext",
		"[a]: javascript:alert(1)":                 "[a]: #",
		"[a]:\n  data:text/html,x rest\n[b]: /ok":  "[a]: #\n[b]: /ok",
		"[a]: https://example.com/ \"t\"\nnext":    "[a]: https://example.com/ \"t\"\nnext",
		"x [a]: /p then [b]: vbscript:x tail\nend": "x [a]: /p then [b]: #\nend",
		"[a]:": "[a]:",
	} {
		if got := neutralizeUnsafeMarkdownLinksLinear(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
