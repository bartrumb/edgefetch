package pdftext

import (
	"bytes"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

const (
	maxFontSteps         = 1 << 17 // total width or CMap entries processed per font
	maxCMapValueBytes    = 64      // maximum UTF-16BE bytes mapped per character code (32 UTF-16 code units)
	maxFontCodeID        = 1 << 24 // maximum character code accepted in width tables
	maxFontProgramHead   = 64 << 10
	maxFontProgramTokens = 4096
	maxGlyphNameBytes    = 128
)

// font turns the codes of a string into text and widths.
type font struct {
	wide     bool            // two bytes per code
	unicode  map[int]string  // from the ToUnicode map
	encoding [256]string     // for fonts with one byte per code
	widths   map[int]float64 // in thousandths of the font size
	missing  float64         // width of codes that are not in widths
	scale    float64         // of widths
}

// glyph is one code of a string.
type glyph struct {
	text  string
	width float64 // for font size 1
	space bool    // the single-byte code 32, which word spacing applies to
}

func (f *file) font(v any) *font {
	d := f.dict(v)
	ft := &font{widths: map[int]float64{}, scale: 0.001, missing: 500}
	if s, ok := f.get(d["ToUnicode"]).(stream); ok {
		ft.unicode = parseCMap(f.data(s), f.budget)
	}
	if d["Subtype"] == name("Type0") {
		ft.wide = true
		ft.missing = 1000
		if kids := f.arr(d["DescendantFonts"]); len(kids) > 0 {
			kid := f.dict(kids[0])
			if w, ok := f.get(kid["DW"]).(float64); ok {
				ft.missing = w
			}
			f.wideWidths(ft, f.arr(kid["W"]))
		}
		return ft
	}
	desc := f.dict(d["FontDescriptor"])
	if w := f.num(desc["MissingWidth"]); w > 0 {
		ft.missing = w
	}
	if d["Subtype"] == name("Type3") {
		if m := f.arr(d["FontMatrix"]); len(m) == 6 && f.num(m[0]) > 0 {
			ft.scale = f.num(m[0])
		}
	}
	if first, ok := finiteInt(f.num(d["FirstChar"]), 0, maxFontCodeID); ok {
		for i, w := range f.arr(d["Widths"]) {
			if i > 255 {
				break
			}
			ft.widths[first+i] = f.num(w)
		}
	}
	ft.encoding = f.encoding(d, desc)
	return ft
}

// wideWidths reads the two forms of a width list: "first [w w w]" and "first last w".
func (f *file) wideWidths(ft *font, w []any) {
	steps := 0
	for i := 0; i+1 < len(w) && steps < maxFontSteps && f.budget.ok(); {
		first, okFirst := finiteInt(f.num(w[i]), 0, maxFontCodeID)
		if list, ok := f.get(w[i+1]).([]any); ok {
			if okFirst {
				for j, v := range list {
					if steps++; steps > maxFontSteps || !f.budget.ok() {
						return
					}
					ft.widths[first+j] = f.num(v)
				}
			}
			i += 2
			continue
		}
		if i+2 >= len(w) {
			return
		}
		last, okLast := finiteInt(f.num(w[i+1]), 0, maxFontCodeID)
		if !okFirst || !okLast || first > last {
			i += 3
			continue
		}
		if last-first > 1<<16 {
			last = first + 1<<16
		}
		val := f.num(w[i+2])
		for c := first; c <= last; c++ {
			if steps++; steps > maxFontSteps || !f.budget.ok() {
				return
			}
			ft.widths[c] = val
		}
		i += 3
	}
}

func (f *file) encoding(d, desc dict) [256]string {
	var enc [256]string
	base := f.get(d["Encoding"])
	e, _ := base.(dict)
	if e != nil {
		base = f.get(e["BaseEncoding"])
	}
	switch base {
	case name("WinAnsiEncoding"):
		enc = winAnsi
	case name("MacRomanEncoding"):
		enc = macRoman
	default:
		enc = standard
		if s, ok := f.get(desc["FontFile"]).(stream); ok {
			fontProgramEncoding(f.data(s), &enc)
		}
	}
	code := 0
	diffs := f.arr(e["Differences"])
	if len(diffs) > 512 {
		diffs = diffs[:512]
	}
	for _, v := range diffs {
		if !f.budget.ok() {
			break
		}
		switch v := f.get(v).(type) {
		case float64:
			if n, ok := finiteInt(v, 0, 255); ok {
				code = n
			} else {
				code = 256
			}
		case name:
			if code >= 0 && code < 256 {
				enc[code] = glyphText(string(v))
			}
			code++
		}
	}
	return enc
}

// fontProgramEncoding reads lines like "dup 65 /A put" from the readable start of a Type 1 font.
func fontProgramEncoding(b []byte, enc *[256]string) {
	if len(b) > maxFontProgramHead {
		b = b[:maxFontProgramHead]
	}
	if end := bytes.Index(b, []byte("eexec")); end >= 0 {
		b = b[:end]
	}
	start := bytes.Index(b, []byte("/Encoding"))
	if start < 0 || bytes.HasPrefix(bytes.TrimSpace(b[start+9:]), []byte("StandardEncoding")) {
		return
	}
	*enc = [256]string{}
	src := b[start+9:]
	pos := 0
	braceDepth := 0
	var t0, t1, t2 []byte
	for range maxFontProgramTokens {
		var tok []byte
		tok, pos = nextType1Token(src, pos)
		if len(tok) == 0 {
			break
		}
		if len(tok) == 1 {
			switch tok[0] {
			case '{':
				braceDepth++
			case '}':
				if braceDepth > 0 {
					braceDepth--
				}
			}
		}
		if braceDepth == 0 && bytes.Equal(tok, []byte("def")) {
			break
		}
		t0, t1, t2 = t1, t2, tok
		if bytes.Equal(t0, []byte("dup")) && len(t2) > 1 && len(t2) <= 1+maxGlyphNameBytes && t2[0] == '/' {
			if code, ok := parseByteCode(t1); ok {
				enc[code] = glyphText(string(t2[1:]))
				t0, t1, t2 = nil, nil, nil
			}
		}
	}
}

func isType1Delim(c byte) bool {
	switch c {
	case '/', '%', '(', ')', '<', '>', '[', ']', '{', '}':
		return true
	}
	return false
}

func nextType1Token(src []byte, pos int) ([]byte, int) {
	n := len(src)
	for pos < n {
		c := src[pos]
		if isSpace(c) || c == '\v' {
			pos++
			continue
		}
		if c == '%' {
			for pos < n && src[pos] != '\n' && src[pos] != '\r' {
				pos++
			}
			continue
		}
		break
	}
	if pos >= n {
		return nil, pos
	}
	start := pos
	if src[pos] == '/' {
		pos++
		for pos < n && !isSpace(src[pos]) && src[pos] != '\v' && !isType1Delim(src[pos]) {
			pos++
		}
		return src[start:pos], pos
	}
	if isType1Delim(src[pos]) {
		return src[start : pos+1], pos + 1
	}
	for pos < n && !isSpace(src[pos]) && src[pos] != '\v' && !isType1Delim(src[pos]) {
		pos++
	}
	return src[start:pos], pos
}

func parseByteCode(b []byte) (int, bool) {
	if len(b) == 0 || len(b) > 3 {
		return 0, false
	}
	val := 0
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		val = val*10 + int(c-'0')
	}
	if val < 0 || val > 255 {
		return 0, false
	}
	return val, true
}

// forEachGlyph yields each code in s as a glyph until fn returns false.
func (ft *font) forEachGlyph(s []byte, fn func(glyph) bool) {
	if ft.wide {
		for ; len(s) >= 2; s = s[2:] {
			c := int(s[0])<<8 | int(s[1])
			if !fn(glyph{text: ft.unicode[c], width: ft.width(c)}) {
				return
			}
		}
		return
	}
	for _, c := range s {
		text, ok := ft.unicode[int(c)]
		if !ok {
			text = ft.encoding[c]
		}
		if !fn(glyph{text: text, width: ft.width(int(c)), space: c == ' '}) {
			return
		}
	}
}

func (ft *font) width(c int) float64 {
	if w, ok := ft.widths[c]; ok {
		return w * ft.scale
	}
	return ft.missing * ft.scale
}

// parseCMap reads the code-to-text pairs of a ToUnicode map.
func parseCMap(b []byte, budget *parseBudget) map[int]string {
	m := map[int]string{}
	code := func(b []byte) uint32 {
		var n uint32
		for _, c := range b[:min(len(b), 4)] {
			n = n<<8 | uint32(c)
		}
		return n
	}
	l := &lexer{b: b, budget: budget}
	var args []any
	steps := 0
	for steps < maxFontSteps && budget.ok() {
		v, err := l.next(0)
		if err != nil {
			return m
		}
		o, ok := v.(op)
		if !ok {
			if len(args) < 1<<16 {
				args = append(args, v)
			}
			continue
		}
		switch o {
		case "endbfchar":
			for i := 0; i+1 < len(args); i += 2 {
				if steps++; steps > maxFontSteps || !budget.ok() {
					return m
				}
				from, ok1 := args[i].([]byte)
				to, ok2 := args[i+1].([]byte)
				if ok1 && ok2 {
					if c := code(from); c <= math.MaxInt32 {
						m[int(c)] = utf16Text(to, 0)
					}
				}
			}
		case "endbfrange":
			for i := 0; i+2 < len(args); i += 3 {
				lo, ok1 := args[i].([]byte)
				hi, ok2 := args[i+1].([]byte)
				if !ok1 || !ok2 {
					continue
				}
				first := int64(code(lo))
				last := int64(code(hi))
				if first > last {
					continue
				}
				if last-first > 1<<16 {
					last = first + 1<<16
				}
				switch to := args[i+2].(type) {
				case []byte:
					for c := first; c <= last; c++ {
						if steps++; steps > maxFontSteps || !budget.ok() {
							return m
						}
						if c <= math.MaxInt32 {
							m[int(c)] = utf16Text(to, int(c-first))
						}
					}
				case []any:
					for j, v := range to {
						if steps++; steps > maxFontSteps || !budget.ok() {
							return m
						}
						c := first + int64(j)
						if t, ok := v.([]byte); ok && c <= last && c <= math.MaxInt32 {
							m[int(c)] = utf16Text(t, 0)
						}
					}
				}
			}
		}
		args = args[:0]
	}
	return m
}

// utf16Text decodes big-endian UTF-16 and adds n to the last unit.
func utf16Text(b []byte, n int) string {
	if len(b) > maxCMapValueBytes {
		b = b[:maxCMapValueBytes]
	}
	if len(b) == 1 {
		return string(rune(int(b[0]) + n))
	}
	u := make([]uint16, 0, len(b)/2)
	for ; len(b) >= 2; b = b[2:] {
		u = append(u, uint16(b[0])<<8|uint16(b[1]))
	}
	if len(u) == 0 {
		return ""
	}
	u[len(u)-1] += uint16(n)
	return string(utf16.Decode(u))
}

// glyphText gives the text of a glyph name such as "A", "eacute", "f_i", "uni00E9" or "u1F600".
func glyphText(s string) string {
	if len(s) > maxGlyphNameBytes {
		return ""
	}
	if t, ok := glyphNames[s]; ok {
		return t
	}
	if len(s) == 1 {
		return s
	}
	if base, _, ok := strings.Cut(s, "."); ok && base != "" {
		return glyphText(base) // a variant, such as "a.sc"
	}
	if strings.Contains(s, "_") {
		var sb strings.Builder
		parts := strings.SplitN(s, "_", 9)
		if len(parts) > 8 {
			parts = parts[:8]
		}
		for _, part := range parts {
			if part != "" {
				sb.WriteString(glyphText(part))
			}
		}
		return sb.String()
	}
	for _, prefix := range []string{"uni", "u"} {
		if hex, ok := strings.CutPrefix(s, prefix); ok && len(hex) >= 4 && len(hex) <= 6 {
			if n, err := strconv.ParseUint(hex, 16, 32); err == nil && n < 0x110000 {
				return string(rune(n))
			}
		}
	}
	return ""
}
