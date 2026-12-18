package extract

import (
	"strings"
	"testing"
	"time"
)

func TestStripTagsNeverLeavesActiveMarkup(t *testing.T) {
	for _, c := range []struct {
		html string
		tags []string
		want string
	}{
		{strings.Repeat("İstanbul", 20) + `<script>alert(1)</script><p>clean</p>`, []string{"script"}, strings.Repeat("İstanbul", 20) + `<p>clean</p>`},
		{"<script\fsrc=x>evil()</script><p>ok</p>", []string{"script"}, "<p>ok</p>"},
		{"ok<script href=\"x", []string{"script"}, "ok<script href=\"x"},
		{"<scriptx>a</scriptx>", []string{"script"}, "<scriptx>a</scriptx>"},
	} {
		if got := stripHTMLTagsLinearFullDocGo(c.html, c.tags, "", 0); got != c.want {
			t.Errorf("strip %v from %q = %q, want %q", c.tags, c.html, got, c.want)
		}
	}
	split := `<main><p>Hello <im<form></form>g src=x onerror=alert(1)> world <<script></script>img src=x onerror=alert(2)></p></main>`
	if got := stripHTMLTagsLinearFullDocGo(split, []string{"form", "script"}, "", 0); strings.Contains(got, "<img") {
		t.Errorf("strip built an <img: %q", got)
	}
	if got := stripHTMLTagsQuoteAwareLinearFullDocGo(split, "", 0); strings.Contains(got, "<img") {
		t.Errorf("quote-aware strip built an <img: %q", got)
	}
}

func TestStripCommentsFollowsHTML(t *testing.T) {
	for in, want := range map[string]string{
		"a<!-->b<!--->c<!-- x --!>d<!-- bad<!-->e": "abcde",
		"a<!-- c -->b<!-- unclosed":                "ab<!-- unclosed",
		"<!-- unclosed <!-->tail":                  "tail",
		"<!-- a <!-- b":                            "<!-- a <!-- b",
	} {
		if got := stripHTMLCommentsLinearFullDocGo(in, 0); got != want {
			t.Errorf("comments of %q = %q, want %q", in, got, want)
		}
	}
	start := time.Now()
	out := stripHTMLCommentsLinearFullDocGo(strings.Repeat("<!--", 70_000)+"<p>Safe tail</p>", 0)
	if took := time.Since(start); took > 250*time.Millisecond || !strings.Contains(out, "Safe tail") {
		t.Errorf("70,000 unclosed comments took %v", took)
	}
}
