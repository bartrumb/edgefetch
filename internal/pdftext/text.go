package pdftext

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	// ErrEncrypted means that the file is protected, even if it opens without a password.
	ErrEncrypted = errors.New("the PDF is encrypted")
	// ErrNoText means that the pages hold no text, as in a scan.
	ErrNoText = errors.New("the PDF has no text, it may be a scan")
)

const maxTextSize = 8 << 20

// Text returns the text of the first maxPages pages, and whether the file has more. Lines end where they do on the page, and an empty line separates
// paragraphs. Columns come out one after the other, in the order the file draws them.
func Text(ctx context.Context, b []byte, maxPages int) (text string, more bool, err error) {
	return readText(ctx, b, maxPages, "\n\n")
}

// PagedText is Text with a form feed before each page after the first.
func PagedText(ctx context.Context, b []byte, maxPages int) (text string, more bool, err error) {
	return readText(ctx, b, maxPages, "\n\n\f")
}

const (
	maxInfoTitleRawBytes = 4096 // of the stored string that are decoded
	maxInfoTitleBytes    = 1024 // of the decoded title that are returned
)

// InfoTitle returns the PDF trailer /Info dictionary's /Title string when present and readable: decoded to UTF-8,
// on one line, without control characters.
func InfoTitle(ctx context.Context, b []byte) string {
	f := parse(ctx, b)
	if ctx.Err() != nil || f.locked || f.info == nil {
		return ""
	}
	raw, ok := f.get(f.dict(f.info)["Title"]).([]byte)
	if !ok || len(raw) == 0 {
		return ""
	}
	title := strings.Join(strings.Fields(decodeTextString(raw)), " ")
	if len(title) > maxInfoTitleBytes {
		title = title[:maxInfoTitleBytes]
		// Drop the bytes of a rune that the cut split.
		for len(title) > 0 {
			if r, size := utf8.DecodeLastRuneInString(title); r != utf8.RuneError || size != 1 {
				break
			}
			title = title[:len(title)-1]
		}
		title = strings.TrimSpace(title)
	}
	return title
}

// decodeTextString decodes a PDF text string: UTF-16 or UTF-8 when it starts with that encoding's byte order mark,
// otherwise UTF-8 when the bytes are valid UTF-8 (what many writers store without a mark), otherwise
// PDFDocEncoding. Control characters and unpaired surrogates are left out; line breaks and tabs become spaces.
func decodeTextString(raw []byte) string {
	cut := len(raw) > maxInfoTitleRawBytes
	if cut {
		raw = raw[:maxInfoTitleRawBytes]
	}
	var sb strings.Builder
	sb.Grow(len(raw))
	write := func(r rune) {
		switch {
		case r == '\t' || r == '\n' || r == '\r' || r == '\f':
			sb.WriteByte(' ')
		case r < 0x20 || (r >= 0x7f && r < 0xa0) || r == 0xfeff || r == utf8.RuneError || (r >= 0xd800 && r <= 0xdfff):
		default:
			sb.WriteRune(r)
		}
	}
	bigEndian := len(raw) >= 2 && raw[0] == 0xfe && raw[1] == 0xff
	switch {
	case bigEndian || (len(raw) >= 2 && raw[0] == 0xff && raw[1] == 0xfe):
		unit := func(i int) rune {
			if bigEndian {
				return rune(raw[i])<<8 | rune(raw[i+1])
			}
			return rune(raw[i+1])<<8 | rune(raw[i])
		}
		for i := 2; i+1 < len(raw); i += 2 {
			r := unit(i)
			if r >= 0xd800 && r <= 0xdbff && i+3 < len(raw) {
				if lo := unit(i + 2); lo >= 0xdc00 && lo <= 0xdfff {
					r = 0x10000 + (r-0xd800)<<10 + (lo - 0xdc00)
					i += 2
				}
			}
			write(r)
		}
	case len(raw) >= 3 && raw[0] == 0xef && raw[1] == 0xbb && raw[2] == 0xbf:
		for _, r := range string(raw[3:]) {
			write(r)
		}
	default:
		text := raw
		if cut {
			// The cut may have split a rune; that alone must not make the string read as PDFDocEncoding.
			for n := 0; n < utf8.UTFMax-1 && len(text) > 0; n++ {
				if r, size := utf8.DecodeLastRune(text); r != utf8.RuneError || size != 1 {
					break
				}
				text = text[:len(text)-1]
			}
		}
		if utf8.Valid(text) {
			for _, r := range string(text) {
				write(r)
			}
			break
		}
		for _, c := range raw {
			write(pdfDocRune(c))
		}
	}
	return sb.String()
}

// pdfDocHigh holds the PDFDocEncoding characters for the bytes 0x80 to 0xA0; 0x9F is not assigned.
var pdfDocHigh = [...]rune{
	0x2022, 0x2020, 0x2021, 0x2026, 0x2014, 0x2013, 0x0192, 0x2044, 0x2039, 0x203a, 0x2212, 0x2030, 0x201e, 0x201c, 0x201d, 0x2018,
	0x2019, 0x201a, 0x2122, 0xfb01, 0xfb02, 0x0141, 0x0152, 0x0160, 0x0178, 0x017d, 0x0131, 0x0142, 0x0153, 0x0161, 0x017e, utf8.RuneError,
	0x20ac,
}

// pdfDocLow holds the PDFDocEncoding accents for the bytes 0x18 to 0x1F.
var pdfDocLow = [...]rune{0x02d8, 0x02c7, 0x02c6, 0x02d9, 0x02dd, 0x02db, 0x02da, 0x02dc}

// pdfDocRune maps one PDFDocEncoding byte to its character. Other bytes are the same as in Latin-1.
func pdfDocRune(c byte) rune {
	switch {
	case c >= 0x18 && c <= 0x1f:
		return pdfDocLow[c-0x18]
	case c >= 0x80 && c <= 0xa0:
		return pdfDocHigh[c-0x80]
	case c == 0xad:
		return utf8.RuneError
	}
	return rune(c)
}

func readText(ctx context.Context, b []byte, maxPages int, pageBreak string) (text string, more bool, err error) {
	f := parse(ctx, b)
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	if f.locked {
		return "", false, ErrEncrypted
	}
	if maxPages <= 0 {
		return "", false, ErrNoText
	}
	limit := maxPages + 1
	if limit <= 0 {
		limit = maxPages
	}
	r := &reader{file: f, ctx: ctx, fonts: map[any]*font{}}
	pages := f.pages(limit)
	if more = len(pages) > maxPages; more {
		pages = pages[:maxPages]
	}
	for i, p := range pages {
		if r.out.Len() >= maxTextSize {
			break
		}
		if i > 0 {
			r.writeLimited(pageBreak)
		}
		r.line = line{}
		r.run(f.content(p.dict["Contents"]), p.resources, state{ctm: identity, scale: 1}, 0)
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
	}
	if strings.TrimSpace(r.out.String()) == "" {
		return "", false, ErrNoText
	}
	return r.out.String(), more, nil
}

type page struct {
	dict      dict
	resources dict
}

func (f *file) pages(limit int) []page {
	var out []page
	seen := map[ref]bool{}
	var walk func(v any, res dict, depth int)
	walk = func(v any, res dict, depth int) {
		if r, ok := v.(ref); ok {
			if seen[r] {
				return
			}
			seen[r] = true
		}
		d := f.dict(v)
		if d == nil || depth > maxDepth || len(out) >= limit {
			return
		}
		if own := f.dict(d["Resources"]); own != nil {
			res = own
		}
		if kids := f.arr(d["Kids"]); kids != nil {
			for _, k := range kids {
				walk(k, res, depth+1)
			}
			return
		}
		out = append(out, page{d, res})
	}
	if pages := f.dict(f.root)["Pages"]; pages != nil {
		walk(pages, nil, 0)
	}
	if len(out) > 0 {
		return out
	}
	// The page tree is damaged: take the pages in the order of their numbers.
	var nums []int
	for n, v := range f.objs {
		if d, ok := v.(dict); ok && d["Type"] == name("Page") {
			nums = append(nums, n)
		}
	}
	slices.Sort(nums)
	for _, n := range nums {
		walk(ref(n), nil, 0)
	}
	return out
}

func (f *file) content(v any) []byte {
	switch v := f.get(v).(type) {
	case stream:
		return f.data(v)
	case []any:
		var buf bytes.Buffer
		for _, part := range v {
			if buf.Len() >= maxStreamSize || f.inflated >= maxInflated || !f.budget.ok() {
				break
			}
			if s, ok := f.get(part).(stream); ok {
				data := f.data(s)
				rem := maxStreamSize - buf.Len()
				if len(data) > rem {
					data = data[:rem]
				}
				buf.Write(data)
				if buf.Len() < maxStreamSize {
					buf.WriteByte('\n')
				}
			}
		}
		return buf.Bytes()
	}
	return nil
}

// matrix is [a b c d e f] as PDF writes it.
type matrix [6]float64

var identity = matrix{1, 0, 0, 1, 0, 0}

// mul applies m before n.
func (m matrix) mul(n matrix) matrix {
	return matrix{
		m[0]*n[0] + m[1]*n[2], m[0]*n[1] + m[1]*n[3],
		m[2]*n[0] + m[3]*n[2], m[2]*n[1] + m[3]*n[3],
		m[4]*n[0] + m[5]*n[2] + n[4], m[4]*n[1] + m[5]*n[3] + n[5],
	}
}

type state struct {
	ctm                        matrix
	font                       *font
	size, charSpace, wordSpace float64
	scale, leading, rise       float64
}

// line is the place where the last glyph ended.
type line struct {
	started bool
	x, y    float64 // end of the last glyph
	cos     float64 // direction of the text
	sin     float64
	size    float64
	space   bool // the text ends with a space
}

type reader struct {
	file  *file
	ctx   context.Context
	fonts map[any]*font
	// fontOrder holds the keys of fonts in the order they were cached; fontOldest is the next one to leave.
	fontOrder  []any
	fontOldest int
	out        strings.Builder
	line       line
	ops        int
}

const maxOps = 20_000_000

func (r *reader) run(content []byte, res dict, st state, depth int) {
	if depth > 8 {
		return
	}
	var (
		l       = &lexer{b: content, budget: r.file.budget}
		args    []any
		stack   []state
		tm, tlm = identity, identity
	)
	num := func(i int) float64 {
		if i < len(args) {
			n, _ := args[i].(float64)
			return n
		}
		return 0
	}
	mat := func() matrix { return matrix{num(0), num(1), num(2), num(3), num(4), num(5)} }
	str := func(i int) []byte {
		if i >= 0 && i < len(args) {
			s, _ := args[i].([]byte)
			return s
		}
		return nil
	}
	move := func(x, y float64) { tlm = matrix{1, 0, 0, 1, x, y}.mul(tlm); tm = tlm }
	for r.out.Len() < maxTextSize {
		v, err := l.next(0)
		if err != nil {
			return
		}
		o, ok := v.(op)
		if !ok {
			if len(args) < 64 {
				args = append(args, v)
			}
			continue
		}
		if r.ops++; r.ops > maxOps || r.ops%4096 == 0 && r.ctx.Err() != nil {
			return
		}
		switch o {
		case "q":
			if len(stack) < 256 {
				stack = append(stack, st)
			}
		case "Q":
			if n := len(stack); n > 0 {
				st, stack = stack[n-1], stack[:n-1]
			}
		case "cm":
			st.ctm = mat().mul(st.ctm)
		case "BT":
			tm, tlm = identity, identity
		case "Tf":
			if len(args) >= 2 {
				if n, ok := args[0].(name); ok {
					st.font, st.size = r.font(r.file.dict(res["Font"])[string(n)]), num(1)
				}
			}
		case "Tc":
			st.charSpace = num(0)
		case "Tw":
			st.wordSpace = num(0)
		case "Tz":
			st.scale = num(0) / 100
		case "TL":
			st.leading = num(0)
		case "Ts":
			st.rise = num(0)
		case "Td":
			move(num(0), num(1))
		case "TD":
			st.leading = -num(1)
			move(num(0), num(1))
		case "Tm":
			tlm = mat()
			tm = tlm
		case "T*":
			move(0, -st.leading)
		case "Tj":
			tm = r.show(st, tm, str(0))
		case "'":
			move(0, -st.leading)
			tm = r.show(st, tm, str(0))
		case "\"":
			st.wordSpace, st.charSpace = num(0), num(1)
			move(0, -st.leading)
			tm = r.show(st, tm, str(2))
		case "TJ":
			if len(args) > 0 {
				arr, _ := args[0].([]any)
				for _, v := range arr {
					if r.stopped() {
						return
					}
					switch v := v.(type) {
					case []byte:
						tm = r.show(st, tm, v)
					case float64:
						tm = matrix{1, 0, 0, 1, -v / 1000 * st.size * st.scale, 0}.mul(tm)
					}
				}
			}
		case "Do":
			if len(args) > 0 {
				n, _ := args[0].(name)
				x, ok := r.file.get(r.file.dict(res["XObject"])[string(n)]).(stream)
				if ok && x.dict["Subtype"] == name("Form") {
					inner := st
					if m := r.file.arr(x.dict["Matrix"]); len(m) == 6 {
						var fm matrix
						for i := range fm {
							fm[i] = r.file.num(m[i])
						}
						inner.ctm = fm.mul(st.ctm)
					}
					formRes := r.file.dict(x.dict["Resources"])
					if formRes == nil {
						formRes = res
					}
					r.run(r.file.data(x), formRes, inner, depth+1)
				}
			}
		case "ID": // the bytes of an inline picture follow
			if j := bytes.Index(l.b[l.i:], []byte("EI")); j >= 0 {
				if !r.file.budget.chargeBytes(j + 2) {
					l.i = len(l.b)
					return
				}
				l.i += j + 2
				for l.i < len(l.b) && (!isSpace(l.b[l.i]) || l.i < 3 || !isSpace(l.b[l.i-3])) {
					j = bytes.Index(l.b[l.i:], []byte("EI"))
					if j < 0 || !r.file.budget.chargeBytes(j+2) {
						l.i = len(l.b)
						return
					}
					l.i += j + 2
				}
			} else {
				_ = r.file.budget.chargeBytes(len(l.b) - l.i)
				l.i = len(l.b)
				return
			}
		}
		args = args[:0]
	}
}

const (
	maxCachedFonts = 256
	// fontBuildSteps is what building one font costs the parse budget. A font is rebuilt when it has left the cache,
	// so a page that keeps selecting more fonts than the cache holds runs out of budget instead of out of time.
	fontBuildSteps = 128
)

// noFontDict is the cache key of every font reference that is neither an object reference nor a dictionary.
type noFontDict struct{}

func (r *reader) font(v any) *font {
	var key any
	switch t := v.(type) {
	case ref:
		key = t
	case dict:
		if t == nil {
			return nil
		}
		key = reflect.ValueOf(t).Pointer()
	default:
		key = noFontDict{}
	}
	if ft, ok := r.fonts[key]; ok {
		return ft
	}
	if !r.file.budget.chargeSteps(fontBuildSteps) {
		return nil
	}
	ft := r.file.font(v)
	if len(r.fontOrder) < maxCachedFonts {
		r.fontOrder = append(r.fontOrder, key)
	} else {
		// Full: the font cached longest makes room.
		delete(r.fonts, r.fontOrder[r.fontOldest])
		r.fontOrder[r.fontOldest] = key
		r.fontOldest = (r.fontOldest + 1) % maxCachedFonts
	}
	r.fonts[key] = ft
	return ft
}

func (r *reader) stopped() bool {
	if r.out.Len() >= maxTextSize {
		return true
	}
	r.ops++
	if r.ops > maxOps {
		return true
	}
	if r.ops&2047 == 0 && r.ctx != nil && r.ctx.Err() != nil {
		return true
	}
	return false
}

func (r *reader) writeLimited(s string) {
	rem := maxTextSize - r.out.Len()
	if rem <= 0 || s == "" {
		return
	}
	if len(s) > rem {
		cut := rem
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	r.out.WriteString(s)
}

// show writes a string and returns the text matrix after it.
func (r *reader) show(st state, tm matrix, s []byte) matrix {
	if st.font == nil {
		return tm
	}
	st.font.forEachGlyph(s, func(g glyph) bool {
		if r.stopped() {
			return false
		}
		m := matrix{st.size * st.scale, 0, 0, st.size, 0, st.rise}.mul(tm).mul(st.ctm)
		advance := g.width*st.size + st.charSpace
		if g.space {
			advance += st.wordSpace
		}
		if g.text != "" {
			r.glyph(g, m)
		}
		tm = matrix{1, 0, 0, 1, advance * st.scale, 0}.mul(tm)
		return r.out.Len() < maxTextSize
	})
	return tm
}

// glyph writes one glyph, after the space or line break that its place on the page calls for. The horizontal axis of m
// has the length of the font size.
func (r *reader) glyph(g glyph, m matrix) {
	along := math.Hypot(m[0], m[1])
	size := math.Hypot(m[2], m[3])
	if along == 0 || size == 0 || math.IsNaN(along+size+m[4]+m[5]) || math.IsInf(along+size+m[4]+m[5], 0) {
		return
	}
	cos, sin := m[0]/along, m[1]/along
	ln := &r.line
	blank := strings.TrimSpace(g.text) == ""
	switch {
	case !ln.started:
		if blank {
			return
		}
	case cos*ln.cos+sin*ln.sin < 0.9: // the text turns
		r.newline(2)
	default:
		dx, dy := m[4]-ln.x, m[5]-ln.y
		gap, drop := dx*cos+dy*sin, dx*sin-dy*cos
		big, small := max(size, ln.size), min(size, ln.size)
		switch {
		case math.Abs(drop) > 0.5*big || math.Abs(drop) > 0.7*small && gap < -big || gap < -3*big:
			if blank {
				return
			}
			if drop > 1.7*big || drop < -0.5*big {
				r.newline(2)
			} else {
				r.newline(1)
			}
		case gap > 2.5*big && !blank:
			r.pad("  ")
		case gap > 0.16*small && !blank:
			r.pad(" ")
		}
	}
	if blank {
		r.pad(" ")
	} else {
		r.writeLimited(g.text)
		ln.space = false
	}
	ln.started = true
	ln.x, ln.y = m[4]+g.width*m[0], m[5]+g.width*m[1]
	ln.cos, ln.sin, ln.size = cos, sin, cmp.Or(size, 1)
}

func (r *reader) pad(s string) {
	if !r.line.space {
		r.writeLimited(s)
		r.line.space = true
	}
}

func (r *reader) newline(n int) {
	r.writeLimited("\n\n"[:n])
	r.line.space = true
}
