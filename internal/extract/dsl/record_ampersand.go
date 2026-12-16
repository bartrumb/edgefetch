package dsl

import "strings"

// DecodeRecordAmpersand turns the `&amp;` of Markdown-escaped text back into `&` for a record value. Records are data,
// not Markdown: a product named "Brake & Rotor" keeps its name. Text with a tag keeps its entities, because it is HTML,
// and so does an `&amp;` in front of another entity (`&amp;lt;`), so decoding never creates one. The exception is
// `&amp;amp;`, an ampersand that the site itself had already escaped: it can only become `&`.
func DecodeRecordAmpersand(s string) string {
	const ent = "&amp;"
	if !strings.Contains(s, ent) || strings.IndexByte(s, '<') >= 0 {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for {
		i := strings.Index(s, ent)
		if i < 0 {
			break
		}
		rest := s[i+len(ent):]
		if strings.HasPrefix(rest, "amp;") && !startsEntityBody(rest[len("amp;"):]) {
			rest = rest[len("amp;"):]
		}
		sb.WriteString(s[:i])
		if startsEntityBody(rest) {
			sb.WriteString(ent)
		} else {
			sb.WriteByte('&')
		}
		s = rest
	}
	sb.WriteString(s)
	return sb.String()
}

// startsEntityBody reports whether s starts like the rest of an HTML entity: `lt;`, `#60;`, `#x3C;`.
func startsEntityBody(s string) bool {
	for i := 0; i < len(s) && i <= 32; i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '#' && i == 0:
		default:
			return c == ';' && i > 0
		}
	}
	return false
}
