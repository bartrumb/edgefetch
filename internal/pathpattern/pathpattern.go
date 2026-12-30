// Package pathpattern checks and matches the includePaths and excludePaths of a crawl or map request. A pattern is a
// path prefix such as /docs or a regular expression. Go's regexp runs in linear time, so no pattern can stall the hub.
package pathpattern

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	maxPatterns     = 20
	maxPatternUnits = 160  // UTF-16 units, as the API describes it
	maxSubjectBytes = 2048 // how much of an address is matched
)

// Set is a list of patterns, ready to match. The zero value is empty.
type Set struct {
	prefixes []string
	regexps  []*regexp.Regexp
}

func utf16LenExceeds(s string, maxUnits int) bool {
	units := 0
	for _, r := range s {
		units += utf16.RuneLen(r)
		if units > maxUnits {
			return true
		}
	}
	return false
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// Validate returns the patterns in raw, the value of the request field called field, without surrounding spaces. When
// ok is false, msg says what is wrong.
func Validate(raw any, field string) (patterns []string, msg string, ok bool) {
	if raw == nil {
		return []string{}, "", true
	}
	list, isList := raw.([]any)
	if !isList {
		return nil, field + " must be an array of pattern strings", false
	}
	if len(list) > maxPatterns {
		return nil, fmt.Sprintf("%s exceeds maximum of %d patterns", field, maxPatterns), false
	}
	patterns = make([]string, 0, len(list))
	for i, item := range list {
		s, _ := item.(string)
		p := strings.TrimSpace(s)
		if p == "" || utf16LenExceeds(s, maxPatternUnits) {
			return nil, fmt.Sprintf("%s[%d] must be a non-empty pattern string up to %d characters", field, i, maxPatternUnits), false
		}
		if !isPrefix(p) {
			if _, err := regexp.Compile(p); err != nil {
				return nil, fmt.Sprintf("%s[%d] is an invalid or unsafe regular expression: %.80s", field, i, p), false
			}
		}
		patterns = append(patterns, p)
	}
	return patterns, "", true
}

// Compile prepares patterns that Validate returned. Invalid regex patterns are safely skipped instead of panicking.
func Compile(patterns []string) Set {
	var s Set
	for _, p := range patterns {
		if isPrefix(p) {
			s.prefixes = append(s.prefixes, p)
		} else if re, err := regexp.Compile(p); err == nil {
			s.regexps = append(s.regexps, re)
		}
	}
	return s
}

// Empty reports whether the set has no patterns.
func (s Set) Empty() bool { return len(s.prefixes) == 0 && len(s.regexps) == 0 }

// Match reports whether any pattern matches subject.
func (s Set) Match(subject string) bool {
	subject = truncateUTF8Bytes(subject, maxSubjectBytes)
	for _, p := range s.prefixes {
		if strings.HasPrefix(subject, p) {
			return true
		}
	}
	for _, re := range s.regexps {
		if re.MatchString(subject) {
			return true
		}
	}
	return false
}

func isPrefix(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.ContainsAny(p, `\^$*+?()[]{}|`)
}
