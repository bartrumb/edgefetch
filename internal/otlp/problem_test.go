package otlp

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestProblem(t *testing.T) {
	if got := Problem(""); got != "" {
		t.Fatalf("empty problem: got %q", got)
	}
	if got := Problem("  HTTP 403  "); got != "HTTP 403" {
		t.Fatalf("plain problem: got %q", got)
	}

	robots := "robots_unreachable: Get \"https://shop.example.com/robots.txt?sig=SECRET_SIG&x=1#frag\": context deadline exceeded"
	got := Problem(robots)
	if strings.Contains(got, "SECRET_SIG") || strings.Contains(got, "?") || strings.Contains(got, "#frag") {
		t.Fatalf("query/fragment not stripped: %q", got)
	}
	if !strings.HasPrefix(got, "robots_unreachable: ") || !strings.Contains(got, "shop.example.com/robots.txt") || !strings.Contains(got, "context deadline exceeded") {
		t.Fatalf("diagnostic content lost: %q", got)
	}

	if got := Problem("line one\nline two\ttab"); got != "line one line two tab" {
		t.Fatalf("control characters not collapsed: %q", got)
	}

	long := strings.Repeat("é", 300) // 600 bytes of 2-byte runes
	got = Problem(long)
	if len(got) > MaxProblemBytes || !utf8.ValidString(got) || len(got) < MaxProblemBytes-1 {
		t.Fatalf("truncation: len=%d valid=%v", len(got), utf8.ValidString(got))
	}

	huge := strings.Repeat("x", 1<<20)
	if got := Problem(huge); len(got) != MaxProblemBytes {
		t.Fatalf("huge input: len=%d", len(got))
	}

	longCreds := `robots_unreachable: Get "https://user:` + strings.Repeat("S", 900) + `@shop.example.com/robots.txt": timeout`
	gotLongCreds := Problem(longCreds)
	if strings.Contains(gotLongCreds, "SSSS") || !strings.Contains(gotLongCreds, "https://shop.example.com/robots.txt") {
		t.Fatalf(">800B userinfo in Problem leaked or lost host: %q", gotLongCreds)
	}
}
