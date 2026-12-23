package jobs

import (
	"strings"
	"testing"
)

func TestSanitizeATSMarkdownTextKeepsParenthesesUnescaped(t *testing.T) {
	got := sanitizeATSMarkdownText("Solutions Engineer (SASE/SSE)", 120)
	if got != "Solutions Engineer (SASE/SSE)" {
		t.Fatalf("got %q, want unescaped parentheses", got)
	}
	link := sanitizeATSMarkdownText("[click](https://evil.example)", 120)
	if !strings.Contains(link, `\[click\]`) || strings.Contains(link, "](https://evil.example)") {
		t.Fatalf("expected brackets and link opener to stay escaped, got %q", link)
	}
	inj := sanitizeATSMarkdownText("Eng](https://evil.com/phish)", 120)
	if strings.Contains(inj, "](https://evil.com/phish)") {
		t.Fatalf("expected link injection to stay escaped, got %q", inj)
	}
}

func TestTrimSnippetUTF16WordBoundaryAndUnescapeParens(t *testing.T) {
	raw := "Build distributed systems for enterprise customers (SASE/SSE) across global edge points of presence with strict latency goals and high reliability throughout production rollouts."
	got := trimSnippetUTF16(raw, 80)
	if len(got) > 80 {
		t.Fatalf("snippet exceeded maxUnits: len=%d got=%q", len(got), got)
	}
	if strings.HasSuffix(got, "poi") || strings.HasSuffix(got, "poin") || strings.HasSuffix(got, "point") || strings.HasSuffix(got, "pre") {
		t.Fatalf("snippet clipped mid-word: %q", got)
	}
	if !strings.HasPrefix(raw, got+" ") {
		t.Fatalf("snippet %q does not end at a word boundary of %q", got, raw)
	}

	esc := trimSnippetUTF16(`USA - TX \(Remote\) · Security \(SASE/SSE\)`, 240)
	if esc != "USA - TX (Remote) · Security (SASE/SSE)" {
		t.Fatalf("escaped parens remained: %q", esc)
	}

	keepInj := trimSnippetUTF16(`Eng\]\(https://evil.com/phish)`, 240)
	if strings.Contains(keepInj, "](https://evil.com/phish)") {
		t.Fatalf("unescapeStandaloneParens broke link-injection escape: %q", keepInj)
	}
	keepDoubleBS := trimSnippetUTF16(`\\(literal\\)`, 240)
	if keepDoubleBS != `\\(literal\\)` {
		t.Fatalf("expected double-backslash pair preserved, got %q", keepDoubleBS)
	}

	dangling := "# Role\n\n- **Company**: Acme\n- **Posted**: 2026-12-16\n- **Apply URL**: https://acme.example/very-long-url"
	if d := trimSnippetUTF16(dangling, 68); d != "# Role\n\n- **Company**: Acme\n- **Posted**: 2026-12-16" {
		t.Fatalf("expected dangling bullet label dropped, got %q", d)
	}

	longTok := strings.Repeat("a", 300)
	hard := trimSnippetUTF16(longTok, 240)
	if len(hard) != 240 {
		t.Fatalf("expected hard UTF-16 slice of 240 for spaceless token, got len=%d", len(hard))
	}
}
