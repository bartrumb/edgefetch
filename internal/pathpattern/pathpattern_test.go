package pathpattern

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestValidate(t *testing.T) {
	for _, tc := range []struct {
		raw  any
		msg  string
		want []string
	}{
		{nil, "", []string{}},
		{[]any{"/docs", " ^/blog/.*$ ", "(?i)/API/"}, "", []string{"/docs", "^/blog/.*$", "(?i)/API/"}},
		{"/docs", "includePaths must be an array of pattern strings", nil},
		{[]any{"/ok", 3}, "includePaths[1] must be a non-empty pattern string up to 160 characters", nil},
		{[]any{"  "}, "includePaths[0] must be a non-empty pattern string up to 160 characters", nil},
		{[]any{"/" + strings.Repeat("a", 160)}, "includePaths[0] must be a non-empty pattern string up to 160 characters", nil},
		{[]any{"(unclosed"}, "includePaths[0] is an invalid or unsafe regular expression: (unclosed", nil},
		{[]any{`(a)\1`}, `includePaths[0] is an invalid or unsafe regular expression: (a)\1`, nil},
		{[]any{"/x(?=y)"}, "includePaths[0] is an invalid or unsafe regular expression: /x(?=y)", nil},
		{[]any{"((a{100}){100}){100}"}, "includePaths[0] is an invalid or unsafe regular expression: ((a{100}){100}){100}", nil},
	} {
		got, msg, ok := Validate(tc.raw, "includePaths")
		if msg != tc.msg || ok != (tc.msg == "") || (ok && !reflect.DeepEqual(got, tc.want)) {
			t.Errorf("validate(%v) = %q, %q, %v", tc.raw, got, msg, ok)
		}
	}
	tooMany := make([]any, 21)
	for i := range tooMany {
		tooMany[i] = "/a"
	}
	if _, msg, ok := Validate(tooMany, "excludePaths"); ok || msg != "excludePaths exceeds maximum of 20 patterns" {
		t.Fatalf("21 patterns: %q %v", msg, ok)
	}
}

// Patterns that would take exponential time in a backtracking engine are fine here.
func TestHostilePatternsMatchInLinearTime(t *testing.T) {
	set := Compile([]string{"(a+)+$", "(a|aa)+$", "a*(b)?aa*(b)?aa*$", "^(([a-z])+.)+[A-Z]([a-z])+$"})
	started := time.Now()
	if set.Match("/" + strings.Repeat("a", maxSubjectBytes-2) + "!") {
		t.Error("matched")
	}
	if took := time.Since(started); took > time.Second {
		t.Errorf("took %v", took)
	}
}

func TestCompileNeverPanicsAndUTF8SafeSubjectTruncation(t *testing.T) {
	if _, _, ok := Validate([]any{"(unclosed"}, "includePaths"); ok {
		t.Fatal("Validate must reject invalid regex instead of panicking")
	}
	// Compile must not panic on invalid regex patterns.
	set := Compile([]string{"(unclosed", "/docs"})
	if !set.Match("/docs/intro") {
		t.Fatal("valid prefix should still match")
	}
	// UTF-8 multibyte rune straddling maxSubjectBytes must not produce invalid UTF-8 slice.
	multi := "/" + strings.Repeat("a", maxSubjectBytes-2) + "😀/tail"
	reSet := Compile([]string{"^/a+"})
	if !reSet.Match(multi) {
		t.Fatal("expected UTF-8 safe match")
	}
}

func TestCompiledInstructionCapAndUTF8ErrorTruncation(t *testing.T) {
	// Valid Perl syntax that expands past the compiled instruction cap.
	complexPattern := "a{600}b{600}"
	if _, msg, ok := Validate([]any{complexPattern}, "includePaths"); ok || !strings.Contains(msg, "invalid or unsafe regular expression") {
		t.Fatalf("Validate(%q) = ok=%v msg=%q; want rejection", complexPattern, ok, msg)
	}
	if set := Compile([]string{complexPattern}); !set.Empty() || set.Match(strings.Repeat("a", 600)+strings.Repeat("b", 600)) {
		t.Fatalf("Compile(%q) must skip over-complex pattern", complexPattern)
	}

	// Invalid regex whose multibyte UTF-8 rune straddles byte 80 must truncate on a rune boundary.
	invalidMulti := "(" + strings.Repeat("a", 77) + "😀tail"
	_, msg, ok := Validate([]any{invalidMulti}, "excludePaths")
	if ok {
		t.Fatal("expected invalid regex to be rejected")
	}
	if !utf8.ValidString(msg) {
		t.Fatalf("Validate error message contains invalid UTF-8: %q", msg)
	}
	if strings.Contains(msg, "tail") {
		t.Fatalf("Validate error message was not truncated: %q", msg)
	}
}
