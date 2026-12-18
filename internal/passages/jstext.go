package passages

import (
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// jsSpaceClass is JavaScript's \s. Go's \s is ASCII only, and unicode.IsSpace adds U+0085 and leaves out U+FEFF.
const jsSpaceClass = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`

func isSpace(r rune) bool {
	return r == '\ufeff' || (r != '\u0085' && unicode.IsSpace(r))
}

func trimSpace(s string) string {
	// Most lines need no Unicode check.
	s = strings.Trim(s, " \t\n\r")
	if s == "" || (s[0] < utf8.RuneSelf && s[0] > ' ' && s[len(s)-1] < utf8.RuneSelf && s[len(s)-1] > ' ') {
		return s
	}
	return strings.TrimFunc(s, isSpace)
}

func utf16Len(s string) int {
	n := len(s)
	for i := 0; i < len(s); i++ {
		// A 2-byte sequence is one unit, a 3-byte one is one, a 4-byte one is two: drop the continuation bytes, and
		// count the lead byte of a 4-byte sequence twice.
		if c := s[i]; c >= 0x80 {
			if c < 0xC0 {
				n--
			} else if c >= 0xF0 {
				n++
			}
		}
	}
	return n
}

// firstUnits cuts s to at most n UTF-16 units without splitting a character.
func firstUnits(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for i, r := range s {
		if n -= utf16.RuneLen(r); n < 0 {
			return s[:i]
		}
	}
	return s
}

func decodeUnits(u []uint16) string { return string(utf16.Decode(u)) }

func isDigit(u uint16) bool { return u >= '0' && u <= '9' }

// opensSentence reports whether a sentence can start with r: an uppercase letter, a digit or Markdown markup.
func opensSentence(r rune) bool {
	return unicode.IsUpper(r) || (r < utf8.RuneSelf && strings.ContainsRune("0123456789#*`[>-", r))
}

func fenceOpen(t string) []string {
	if t == "" || (t[0] != '`' && t[0] != '~') {
		return nil
	}
	return reFenceOpen.FindStringSubmatch(t)
}

func isHeading(t string) bool { return t != "" && t[0] == '#' && reHeadingPrefix.MatchString(t) }

func isListItem(t string) bool {
	if t == "" || !(t[0] == '-' || t[0] == '*' || t[0] == '+' || (t[0] >= '0' && t[0] <= '9')) {
		return false
	}
	return reListItem.MatchString(t)
}

func breaksList(t string) bool {
	return t[0] == '|' || strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") || isHeading(t)
}

func startsWithTwoSpaces(line string) bool {
	first, n := utf8.DecodeRuneInString(line)
	second, _ := utf8.DecodeRuneInString(line[n:])
	return n > 0 && len(line) > n && isSpace(first) && isSpace(second)
}

func asciiLower(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			b := []byte(s)
			for ; i < len(b); i++ {
				if b[i] >= 'A' && b[i] <= 'Z' {
					b[i] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

// lower is JavaScript's toLowerCase. It differs from strings.ToLower for two letters: a capital sigma that ends a word
// becomes a final sigma, and a dotted capital I keeps its dot as a separate mark.
func lower(s string) string {
	if !strings.ContainsAny(s, "Σİ") {
		return strings.ToLower(s)
	}
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(s))
	for i, r := range runes {
		switch {
		case r == 'İ':
			b.WriteString("i\u0307")
		case r == 'Σ' && nextToCased(runes, i, -1) && !nextToCased(runes, i, 1):
			b.WriteRune('ς')
		default:
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// nextToCased looks past marks and apostrophes, in the direction of step, for a letter that has case.
func nextToCased(runes []rune, i, step int) bool {
	for j := i + step; j >= 0 && j < len(runes); j += step {
		r := runes[j]
		if unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf, unicode.Lm, unicode.Sk) || strings.ContainsRune("'.:·’‘", r) {
			continue
		}
		return unicode.IsUpper(r) || unicode.IsLower(r) || unicode.IsTitle(r)
	}
	return false
}

// terms are the lowercase runs of letters, numbers and underscores.
func terms(s string) []string {
	return strings.FieldsFunc(lower(s), func(r rune) bool {
		if r < utf8.RuneSelf {
			return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_')
		}
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}

// proseLen is the length of s with every run of markup characters and whitespace counted as one space.
func proseLen(s string) int {
	n, gap := 0, false
	for _, r := range s {
		if isSpace(r) || strings.ContainsRune("#>*_`-|", r) {
			gap = n > 0
			continue
		}
		if gap {
			n++
			gap = false
		}
		n += utf16.RuneLen(r)
	}
	return n
}
