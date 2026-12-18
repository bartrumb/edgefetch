// Package saferegex checks regular expressions that callers send (crawl path patterns, JSON filters). They are written
// in JavaScript's dialect. The result is RE2 source, which runs in linear time; the checks here also refuse patterns
// that would need a very large automaton or that mean something else in RE2.
package saferegex

import (
	"regexp"
	"strings"
	"unicode/utf16"
)

const (
	maxPatternUnits = 256
	maxFlags        = 8
	maxDepth        = 16
	maxAlternations = 10
	maxQuantifiers  = 10
	maxRepeat       = 32
	maxPaths        = 64 // ways one stretch of text can be split between the variable parts of a pattern
)

type flags struct{ ignoreCase, multiline, dotAll, unicode bool }

var reBackReferenceOrLookbehind = regexp.MustCompile(`\\[1-9]|\\[kK]<|\(\?<[=!]`)

// Compile translates a JavaScript pattern and its flags to RE2. ok is false when the pattern is invalid or unsafe. hint
// is text that every match contains, or "". A leading "(?i)" ignores case.
func Compile(pattern, flagList string) (re2, hint string, ok bool) {
	s := source(utf16.Encode([]rune(pattern)))
	if len(s) == 0 || len(s) > maxPatternUnits || len(flagList) > maxFlags {
		return "", "", false
	}
	if body, found := strings.CutPrefix(pattern, "(?i)"); found {
		if body == "" {
			return "", "", false
		}
		pattern, s = body, s[4:]
		if !strings.Contains(flagList, "i") {
			flagList += "i"
		}
	}
	for i, c := range flagList {
		// "v" changes the class syntax and "y" needs a position to match at.
		if !strings.ContainsRune("dgimsu", c) || strings.ContainsRune(flagList[:i], c) {
			return "", "", false
		}
	}
	f := flags{
		ignoreCase: strings.Contains(flagList, "i"), multiline: strings.Contains(flagList, "m"),
		dotAll: strings.Contains(flagList, "s"), unicode: strings.Contains(flagList, "u"),
	}
	if reBackReferenceOrLookbehind.MatchString(pattern) {
		return "", "", false
	}
	p := parser{s: s, f: f}
	branches, ok := p.parseBranches(0)
	if !ok || !isBounded(branches, f) {
		return "", "", false
	}
	if re2, ok = toRE2(s, f); !ok {
		return "", "", false
	}
	prefix := ""
	for _, set := range []struct {
		on   bool
		flag string
	}{{f.ignoreCase, "i"}, {f.multiline, "m"}, {f.dotAll, "s"}} {
		if set.on {
			prefix += set.flag
		}
	}
	if prefix != "" {
		re2 = "(?" + prefix + ")" + re2
	}
	if _, err := regexp.Compile(re2); err != nil {
		return "", "", false
	}
	return re2, literalHint(s, f.ignoreCase), true
}
