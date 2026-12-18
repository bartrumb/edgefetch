package saferegex

import (
	"regexp"
	"strings"
	"testing"
)

func TestCompileRefusesCostlyOrInvalidPatterns(t *testing.T) {
	for _, pattern := range []string{
		"", "(?i)", "*a", "{1,2}a", `\`, `a\`, "[", "[unclosed", "[z-a]", `[\]`, "[a-", ")", "unmatched)", "(unclosed",
		"(?#comment)", "(?<1bad>a)", "(?<unclosed", `\A` + strings.Repeat("a", 255), "a**", "a{1,2}{1,2}", "a{0}", "a{33}",
		"a{5,2}", "a{1,33}", "a{1000}", `(a+)\1$`, "(?<=a)b", "(?:a)(?=c)(?!d)", "(?=a)+", "(^)+", "(a^?)+",
		strings.Repeat("(", 18) + "a" + strings.Repeat(")", 18), "a|b|c|d|e|f|g|h|i|j|k|l", "a?b?c?d?e?f?g?h?i?j?k?",
		// Repeats inside repeats, and neighbours that can match the same text.
		"(a+)+$", "((a+))+$", "(a|aa)+$", "(a|b){2}", "(a+|b){2}", "((a{100}){100}){100}", "a{0,32}{5}$", "a*a?{8}$",
		"(a{0,32})(a{0,32})", "a*(b)?aa*(b)?aa*$", "(a*aaa*)?$", ".*a.*", "a.*b.*c", ".*.*.*", `\d+\d+\d+$`,
		"(?:a|b)?(?:c|d)?(?:e|f)?(?:g|h)?(?:i|j)?(?:k|l)?(?:m|n)?",
	} {
		if re2, _, ok := Compile(pattern, ""); ok {
			t.Errorf("Compile(%q) = %q, want a refusal", pattern, re2)
		}
	}
	for _, flags := range []string{"v", "y", "ii", "x", "123456789"} {
		if _, _, ok := Compile("a", flags); ok {
			t.Errorf("flags %q were accepted", flags)
		}
	}
}

func TestCompileMatchesLikeJavaScript(t *testing.T) {
	for _, c := range []struct {
		pattern, flags, subject string
		want                    bool
	}{
		{"^/[^/]+/[^/]+$", "", "/a/b", true},
		{"^/[^/]+/[^/]+$", "", "/a/b/c", false},
		{".*/blog/.*", "", "/x/blog/y", true},
		{"^/blog/.*/comments/.*$", "", "/blog/a/comments/b", true},
		{`^/items/\d+(\?.*)?$`, "", "/items/42?x=1", true},
		{`(?i)^/docs/(?<page>[a-z]+)$`, "", "/DOCS/Intro", true},
		{"{literal}", "", "{literal}", true},
		{`^\s$`, "", "\u00a0", true}, // RE2's own \s is ASCII only
		{`^[\s]$`, "", "\ufeff", true},
		{`^\S$`, "", "\u2028", false},
		{`^.$`, "", "\u2028", false},
		{`^.$`, "s", "\u2028", true},
		{`^\p{L}$`, "", "p{L}", true}, // without the u flag this is plain text
		{`^\p{L}$`, "u", "é", true},
		{`^\Aa\z$`, "", "Aaz", true},
		{`^\x41\u0042\cA\0$`, "", "AB\x01\x00", true},
		{`^\\01$`, "", `\01`, true}, // a backslash, then digits
		{`^\u{1F600}$`, "u", "\U0001F600", true},
		{"[]", "", "a", false},
		{"^[^]$", "", "\n", true},
		{"^b$", "m", "a\nb", true},
	} {
		re2, hint, ok := Compile(c.pattern, c.flags)
		if !ok {
			t.Errorf("Compile(%q, %q) was refused", c.pattern, c.flags)
			continue
		}
		got := strings.Contains(c.subject, hint) && regexp.MustCompile(re2).MatchString(c.subject)
		if got != c.want {
			t.Errorf("%q with %q on %q = %v, RE2 %q, hint %q", c.pattern, c.flags, c.subject, got, re2, hint)
		}
	}
}

func TestLiteralHintIsInEveryMatch(t *testing.T) {
	for pattern, want := range map[string]string{
		`^/docs/v\d+\.html$`: "/docs/v", "ab|cd": "", "(abc)?/x": "/x", "abc*": "ab", "a[bc]d": "", "(?i)/Docs-1": "-1",
	} {
		if _, hint, ok := Compile(pattern, ""); !ok || hint != want {
			t.Errorf("hint of %q = %q (ok %v), want %q", pattern, hint, ok, want)
		}
	}
}
