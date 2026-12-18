package saferegex

import (
	"fmt"
	"strings"
	"unicode/utf16"
)

// The white space of JavaScript's `\s`, which is wider than RE2's, and its complement.
const (
	spaceRanges    = `\t\n\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`
	notSpaceRanges = `\x00-\x08\x0e-\x1f\x21-\x{009f}\x{00a1}-\x{167f}\x{1681}-\x{1fff}\x{200b}-\x{2027}\x{202a}-\x{202e}\x{2030}-\x{205e}\x{2060}-\x{2fff}\x{3001}-\x{fefe}\x{ff00}-\x{10ffff}`
)

// source is a pattern in UTF-16 units, so positions and lengths are the ones JavaScript sees.
type source []uint16

// at returns the unit at i, or 0 past the end.
func (s source) at(i int) uint16 {
	if i < 0 || i >= len(s) {
		return 0
	}
	return s[i]
}

// is reports whether the unit at i is one of set.
func (s source) is(i int, set string) bool {
	return i >= 0 && i < len(s) && s[i] < 0x80 && strings.IndexByte(set, byte(s[i])) >= 0
}

func (s source) index(c uint16, from int) int {
	for i := from; i < len(s); i++ {
		if s[i] == c {
			return i
		}
	}
	return -1
}

func (s source) text(from, to int) string { return string(utf16.Decode(s[from:to])) }

// hexRun returns the end of the hex digits that start at i.
func (s source) hexRun(i int) int {
	for s.is(i, "0123456789abcdefABCDEF") {
		i++
	}
	return i
}

// width is the number of units of the character at i.
func (s source) width(i int) int {
	if i+1 < len(s) && s[i]&0xFC00 == 0xD800 && s[i+1]&0xFC00 == 0xDC00 {
		return 2
	}
	return 1
}

func isAlpha(c uint16) bool { return (c|32) >= 'a' && (c|32) <= 'z' }
func isDigit(c uint16) bool { return c >= '0' && c <= '9' }

// toRE2 rewrites a JavaScript pattern as RE2. ok is false for what RE2 cannot express.
func toRE2(s source, f flags) (re2 string, ok bool) {
	for k := 0; k+2 < len(s); k++ {
		if s[k] == '\\' {
			k++
		} else if s[k] == '(' && s[k+1] == '?' && s.is(k+2, "=!") {
			return "", false
		}
	}
	base := source(utf16.Encode([]rune(nulEscapes(escapesToRE2(s)))))
	var out strings.Builder
	class := -1 // start of the open character class
	for i := 0; i < len(base); {
		c := base[i]
		if c == '\\' {
			if i+1 >= len(base) {
				return "", false
			}
			switch next := base[i+1]; {
			case next == 's' && class >= 0:
				out.WriteString(spaceRanges)
			case next == 's':
				out.WriteString("[" + spaceRanges + "]")
			case next == 'S' && class >= 0:
				out.WriteString(notSpaceRanges)
			case next == 'S':
				out.WriteString("[^" + spaceRanges + "]")
			case base.is(i+1, "AzQE"): // anchors and quoting in RE2, plain letters in JavaScript
				if f.unicode {
					return "", false
				}
				out.WriteByte(byte(next))
			case base.is(i+1, "pP") && base.at(i+2) == '{' && !f.unicode:
				out.WriteByte(byte(next))
			case base.is(i+1, "pPx") && base.at(i+2) == '{' && base.index('}', i+3) > 0:
				end := base.index('}', i+3) + 1
				out.WriteString(base.text(i, end))
				i = end
				continue
			default:
				end := i + 1 + base.width(i+1)
				out.WriteString(base.text(i, end))
				i = end
				continue
			}
			i += 2
			continue
		}
		switch {
		case class < 0 && c == '[':
			class = i
			out.WriteByte('[')
		case class < 0 && c == '.' && !f.dotAll:
			out.WriteString(`[^\r\n\x{2028}\x{2029}]`)
		case class >= 0 && c == ']' && i != class+1 && (i != class+2 || base[class+1] != '^'):
			class = -1
			out.WriteByte(']')
		case class >= 0 && c == '[' && base.at(i+1) == ':':
			out.WriteString(`[\:`)
			i++
		default:
			end := i + base.width(i)
			out.WriteString(base.text(i, end))
			i = end
			continue
		}
		i++
	}
	return out.String(), class < 0
}

// nulEscapes writes `\0` as `\x00`, because RE2 reads `\0` as the start of an octal number.
func nulEscapes(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && s[i+1] == '0' && (i+2 >= len(s) || s[i+2] < '0' || s[i+2] > '7') {
			out.WriteString(`\x00`)
			i++
		} else if s[i] == '\\' && i+1 < len(s) {
			out.WriteString(s[i : i+2])
			i++
		} else {
			out.WriteByte(s[i])
		}
	}
	return out.String()
}

// escapesToRE2 rewrites the escapes, empty classes and named groups that RE2 spells differently.
func escapesToRE2(s source) string {
	var out strings.Builder
	inClass := false
	for i := 0; i < len(s); {
		if s[i] == '\\' {
			if i+1 >= len(s) {
				out.WriteByte('\\')
				break
			}
			i = escapeToRE2(s, i, &out)
			continue
		}
		switch {
		case s[i] == '[' && !inClass && s.at(i+1) == ']': // matches nothing
			out.WriteString(`[^\x00-\x{10FFFF}]`)
			i += 2
			continue
		case s[i] == '[' && !inClass && s.at(i+1) == '^' && s.at(i+2) == ']': // matches anything
			out.WriteString(`[\x00-\x{10FFFF}]`)
			i += 3
			continue
		case s[i] == '[':
			inClass = true
		case s[i] == ']':
			inClass = false
		case s[i] == '(' && !inClass && s.at(i+1) == '?' && s.at(i+2) == '<' && i+3 < len(s) && !s.is(i+3, "=!)>"):
			out.WriteString("(?P<")
			i += 3
			continue
		}
		n := s.width(i)
		out.WriteString(s.text(i, i+n))
		i += n
	}
	return out.String()
}

// escapeToRE2 writes the escape at i and returns the position after it.
func escapeToRE2(s source, i int, out *strings.Builder) int {
	switch esc := s[i+1]; {
	case esc == '\\':
		out.WriteString(`\\`)
	case esc == 'c':
		if c := s.at(i + 2); isAlpha(c) {
			fmt.Fprintf(out, `\x%02X`, c%32)
			return i + 3
		}
		out.WriteByte('c')
	case esc == 'u' || esc == 'x':
		if end := s.hexRun(i + 3); s.at(i+2) == '{' {
			if end > i+3 && s.at(end) == '}' {
				out.WriteString(`\x`)
				return i + 2
			}
		} else if end := s.hexRun(i + 2); esc == 'u' && end >= i+6 {
			out.WriteString(`\x{` + s.text(i+2, i+6) + `}`)
			return i + 6
		} else if esc == 'x' && end >= i+4 {
			out.WriteString(`\x`)
			return i + 2
		}
		out.WriteByte(byte(esc))
	case s.is(i+1, "nrtfvadDsSwWbBpPAzQE01234567"):
		out.WriteString(s.text(i, i+2))
	default:
		n := s.width(i + 1)
		if !isDigit(esc) && !isAlpha(esc) {
			out.WriteByte('\\')
		}
		out.WriteString(s.text(i+1, i+1+n))
		return i + 1 + n
	}
	return i + 2
}

// literalHint returns the longest text that every match contains, or "" when there is none the caller can search for.
func literalHint(s source, ignoreCase bool) string {
	best, run := "", []byte{}
	commit := func() {
		if len(run) >= 2 && len(run) > len(best) {
			best = string(run)
		}
		run = run[:0]
	}
	depth, class := 0, -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case class >= 0:
			if c == '\\' {
				i++
			} else if c == ']' && i != class+1 && (i != class+2 || s[class+1] != '^') {
				class = -1
			}
		case c == '[':
			commit()
			class = i
		case c == '(':
			commit()
			depth++
		case c == ')':
			commit()
			depth = max(0, depth-1)
		case depth > 0:
		case c == '|':
			return ""
		case c == '\\':
			i++
			if s.is(i, "uxcpP01234567") { // what follows can belong to the escape, so it is not literal text
				return ""
			}
			if s.is(i, "/.:=-_~@#%") && !s.quantifierAt(i+1) {
				run = append(run, byte(s[i]))
			} else {
				commit()
			}
		case s.is(i, "^$.*+?{}") || c < 32 || c >= 127 || s.quantifierAt(i+1) || ignoreCase && isAlpha(c) || c == ']':
			commit()
		default:
			run = append(run, byte(c))
		}
	}
	commit()
	return best
}

func (s source) quantifierAt(i int) bool {
	if s.is(i, "*?+") {
		return true
	}
	_, _, end := s.repeatAt(i)
	return end > 0
}

// repeatAt reads `{n}`, `{n,}` or `{n,m}` at i. end is the position after it, or 0 when there is none.
func (s source) repeatAt(i int) (minRep, maxRep, end int) {
	if s.at(i) != '{' || !isDigit(s.at(i+1)) {
		return 0, 0, 0
	}
	number := func() (n int) {
		for i++; isDigit(s.at(i)); i++ {
			n = min(n*10+int(s[i]-'0'), 1000)
		}
		return n
	}
	minRep = number()
	maxRep = minRep
	if s.at(i) == ',' {
		maxRep = unbounded
		if isDigit(s.at(i + 1)) {
			maxRep = number()
		} else {
			i++
		}
	}
	if s.at(i) != '}' {
		return 0, 0, 0
	}
	return minRep, maxRep, i + 1
}
