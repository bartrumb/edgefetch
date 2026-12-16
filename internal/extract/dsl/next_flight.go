package dsl

import (
	"strconv"
	"strings"
)

// MaxNextFlightTextRefs caps the text rows put back into one `nextFlight` object.
const MaxNextFlightTextRefs = 200

// nextFlightText joins the strings a Next.js App Router page passes to `self.__next_f.push([1,"..."])`. Together they
// are one stream of rows (`5:{...}` or `d6:T2809,text`), and one JSON value can be cut across two pushes, so the rows
// are only readable after the join. The scan passes over the page once.
func nextFlightText(src string) string {
	const marker = "__next_f.push("
	var sb strings.Builder
	for pos := 0; sb.Len() < MaxHTMLBytes; {
		rel := strings.Index(src[pos:], marker)
		if rel < 0 {
			break
		}
		pos += rel + len(marker)
		p := skipJSObjectSpace(src, pos)
		if p >= len(src) || src[p] != '[' {
			continue
		}
		p = skipJSObjectSpace(src, p+1)
		if p >= len(src) || src[p] != '1' {
			continue // 0 starts the stream and 2 and 3 carry form state and binary data
		}
		p = skipJSObjectSpace(src, p+1)
		if p >= len(src) || src[p] != ',' {
			continue
		}
		p = skipJSObjectSpace(src, p+1)
		if p >= len(src) || src[p] != '"' {
			continue
		}
		end := p + 1
		for end < len(src) && src[end] != '"' {
			if src[end] == '\\' {
				end++
			}
			end++
		}
		if end >= len(src) {
			break
		}
		pos = end + 1
		var chunk string
		if unmarshalJSONString(src[p:pos], &chunk) == nil {
			sb.WriteString(chunk)
		}
	}
	return sb.String()
}

// nextFlightRefs looks up the text rows of one stream. The index is built at the first reference, in one pass.
type nextFlightRefs struct {
	stream string
	rows   map[string]string
	used   int
}

// text returns the text of the row `<id>:T<byte length in hex>,<text>`. The next row starts right after the text, without
// a line break.
func (r *nextFlightRefs) text(id string) (string, bool) {
	if r.used++; r.used > MaxNextFlightTextRefs {
		return "", false
	}
	if r.rows == nil {
		r.rows = map[string]string{}
		for pos := 0; ; {
			rel := strings.Index(r.stream[pos:], ":T")
			if rel < 0 {
				break
			}
			start := pos + rel
			pos = start + 2
			comma := strings.IndexByte(r.stream[pos:min(pos+9, len(r.stream))], ',')
			first := start
			for first > 0 && start-first < 16 && isHexDigitByte(r.stream[first-1]) {
				first--
			}
			if comma < 1 || first == start {
				continue
			}
			n, err := strconv.ParseUint(r.stream[pos:pos+comma], 16, 31)
			if from := pos + comma + 1; err == nil && n > 0 && int(n) <= len(r.stream)-from {
				if _, seen := r.rows[r.stream[first:start]]; !seen {
					r.rows[r.stream[first:start]] = r.stream[from : from+int(n)]
				}
				pos = from + int(n)
			}
		}
	}
	text, ok := r.rows[id]
	return text, ok
}

func isHexDigitByte(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
}

// resolve replaces the `$` strings of a decoded Flight value: `$d6` becomes the text row d6, `$$5` is the escaped text
// "$5", and every other reference ($undefined, components, paths into other rows) becomes nil.
func (r *nextFlightRefs) resolve(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, el := range t {
			t[k] = r.resolve(el)
		}
	case []any:
		for i, el := range t {
			t[i] = r.resolve(el)
		}
	case string:
		if len(t) < 2 || t[0] != '$' {
			return v
		}
		if t[1] == '$' {
			return t[1:]
		}
		for i := 1; i < len(t); i++ {
			if !isHexDigitByte(t[i]) {
				return nil
			}
		}
		if text, ok := r.text(t[1:]); ok {
			return text
		}
		return nil
	}
	return v
}
