// Package pdftext reads the text of PDF files without any other program. It handles the fonts, character maps and
// compression that ordinary documents use. It does not read scanned pages, encrypted files or forms.
package pdftext

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/ascii85"
	"errors"
	"io"
	"math"
	"strconv"
)

const (
	maxObjects       = 400_000
	maxStreamSize    = 16 << 20
	maxInflated      = 256 << 20 // for all streams of one file
	maxRetainedBytes = 64 << 20  // approximate heap bytes kept in parsed objects per file
	maxDepth         = 32
	maxParseSteps    = 2_000_000
	maxStringBytes   = maxStreamSize
	maxWordBytes     = 1024
)

// parseBudget bounds token steps, scanned bytes, retained object bytes, and cancellation checks across one file.
type parseBudget struct {
	ctx           context.Context
	steps         int
	scannedBytes  int
	retainedBytes int
	maxBytes      int
	stopped       bool
}

func newParseBudget(ctx context.Context, fileLen int) *parseBudget {
	maxB := max(32<<20, 16*fileLen)
	if maxB > maxInflated {
		maxB = maxInflated
	}
	return &parseBudget{ctx: ctx, maxBytes: maxB}
}

func (p *parseBudget) ok() bool {
	if p == nil {
		return true
	}
	if p.stopped {
		return false
	}
	p.steps++
	if p.steps > maxParseSteps || p.scannedBytes > p.maxBytes || p.retainedBytes > maxRetainedBytes {
		p.stopped = true
		return false
	}
	if p.steps&4095 == 0 && p.ctx != nil && p.ctx.Err() != nil {
		p.stopped = true
		return false
	}
	return true
}

// chargeSteps spends n steps at once, for work that is not one token.
func (p *parseBudget) chargeSteps(n int) bool {
	if p == nil || n <= 0 {
		return true
	}
	if p.stopped {
		return false
	}
	p.steps += n
	if p.steps > maxParseSteps {
		p.stopped = true
		return false
	}
	return true
}

func (p *parseBudget) chargeRetained(n int) bool {
	if p == nil || n <= 0 {
		return true
	}
	if p.stopped {
		return false
	}
	p.retainedBytes += n
	if p.retainedBytes > maxRetainedBytes {
		p.stopped = true
		return false
	}
	return true
}

func approxValueBytes(v any) int {
	switch x := v.(type) {
	case nil:
		return 0
	case []byte:
		return 24 + cap(x)
	case name:
		return 16 + len(x)
	case op:
		return 16 + len(x)
	case []any:
		n := 24 + 16*len(x)
		for _, elem := range x {
			n += approxValueBytes(elem)
		}
		return n
	case dict:
		n := 48
		for k, val := range x {
			n += 32 + len(k) + approxValueBytes(val)
		}
		return n
	case stream:
		// stream.raw aliases the input slice b, so only the dictionary is newly allocated.
		return 32 + approxValueBytes(x.dict)
	default:
		return 16
	}
}

func (p *parseBudget) chargeBytes(n int) bool {
	if p == nil || n <= 0 {
		return true
	}
	if p.stopped {
		return false
	}
	prev := p.scannedBytes
	p.scannedBytes += n
	if p.scannedBytes > p.maxBytes {
		p.stopped = true
		return false
	}
	if (prev>>12) != (p.scannedBytes>>12) && p.ctx != nil && p.ctx.Err() != nil {
		p.stopped = true
		return false
	}
	return true
}

type (
	name   string
	dict   map[string]any
	ref    int
	op     string
	stream struct {
		dict dict
		raw  []byte
	}
)

// lexer reads PDF objects. Strings become []byte, numbers float64, names name and operators op.
type lexer struct {
	b      []byte
	i      int
	budget *parseBudget
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f' || c == 0
}

func isDelim(c byte) bool {
	switch c {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

func (l *lexer) skip() {
	for l.i < len(l.b) {
		switch c := l.b[l.i]; {
		case isSpace(c):
			start := l.i
			charged := 0
			for l.i < len(l.b) && isSpace(l.b[l.i]) {
				l.i++
				if n := l.i - start; n-charged >= 4096 {
					if !l.budget.chargeBytes(4096) {
						l.i = len(l.b)
						return
					}
					charged += 4096
				}
			}
			if n := l.i - start; n > 8 && n > charged {
				if !l.budget.chargeBytes(n - charged) {
					l.i = len(l.b)
					return
				}
			}
		case c == '%':
			start := l.i
			charged := 0
			for l.i < len(l.b) && l.b[l.i] != '\n' && l.b[l.i] != '\r' {
				l.i++
				if n := l.i - start; n-charged >= 4096 {
					if !l.budget.chargeBytes(4096) {
						l.i = len(l.b)
						return
					}
					charged += 4096
				}
			}
			if n := l.i - start; n > charged {
				if !l.budget.chargeBytes(n - charged) {
					l.i = len(l.b)
					return
				}
			}
		default:
			return
		}
	}
}

func (l *lexer) word() ([]byte, bool) {
	start := l.i
	charged := 0
	for l.i < len(l.b) && !isSpace(l.b[l.i]) && !isDelim(l.b[l.i]) {
		l.i++
		if n := l.i - start; n-charged >= 4096 {
			if !l.budget.chargeBytes(4096) {
				l.i = len(l.b)
				return nil, false
			}
			charged += 4096
		}
	}
	n := l.i - start
	if n > 8 && n > charged {
		if !l.budget.chargeBytes(n - charged) {
			l.i = len(l.b)
			return nil, false
		}
	}
	if n > maxWordBytes {
		return nil, false
	}
	return l.b[start:l.i], true
}

var (
	errEnd          = errors.New("end of data")
	errTokenTooLong = errors.New("token exceeds limit")
)

// next reads one object. A closing bracket comes back as an op.
func (l *lexer) next(depth int) (any, error) {
	if !l.budget.ok() {
		return nil, errEnd
	}
	l.skip()
	if l.i >= len(l.b) || depth > maxDepth || (l.budget != nil && l.budget.stopped) {
		return nil, errEnd
	}
	switch c := l.b[l.i]; c {
	case '/':
		l.i++
		w, ok := l.word()
		if !ok {
			return nil, errTokenTooLong
		}
		return name(unescapeName(w)), nil
	case '(':
		return l.literal(), nil
	case '[':
		l.i++
		arr := []any{}
		for {
			v, err := l.next(depth + 1)
			if err != nil || v == op("]") {
				return arr, err
			}
			arr = reduceRef(append(arr, v))
		}
	case '<':
		if l.i+1 < len(l.b) && l.b[l.i+1] == '<' {
			l.i += 2
			return l.dict(depth)
		}
		return l.hex(), nil
	case '>':
		l.i++
		if l.i < len(l.b) && l.b[l.i] == '>' {
			l.i++
			return op(">>"), nil
		}
		return op(">"), nil
	case ']', '{', '}', ')':
		l.i++
		return op(string(c)), nil
	}
	w, ok := l.word()
	if !ok || len(w) == 0 {
		return nil, errTokenTooLong
	}
	if c := w[0]; c == '+' || c == '-' || c == '.' || c >= '0' && c <= '9' {
		if f, err := strconv.ParseFloat(string(w), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, nil
		}
		return 0.0, nil
	}
	switch string(w) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "null":
		return nil, nil
	}
	return op(w), nil
}

// reduceRef turns the last three values "12 0 R" into a reference.
func reduceRef(vals []any) []any {
	if n := len(vals); n >= 3 && vals[n-1] == op("R") {
		if num, ok := vals[n-3].(float64); ok {
			if id, valid := finiteInt(num, 0, 1<<30); valid {
				return append(vals[:n-3], ref(id))
			}
		}
	}
	return vals
}

func (l *lexer) dict(depth int) (any, error) {
	var vals []any
	var err error
	for {
		var v any
		if v, err = l.next(depth + 1); err != nil || v == op(">>") {
			break
		}
		vals = reduceRef(append(vals, v))
	}
	d := dict{}
	for i := 0; i+1 < len(vals); i += 2 {
		k, ok := vals[i].(name)
		if !ok {
			i--
			continue
		}
		d[string(k)] = vals[i+1]
	}
	return d, err
}

func (l *lexer) literal() []byte {
	var out []byte
	depth := 0
	start := l.i
	scanned := 0
	for ; l.i < len(l.b); l.i++ {
		scanned++
		if scanned&255 == 0 {
			if !l.budget.chargeBytes(256) {
				l.i = len(l.b)
				return out
			}
		}
		c := l.b[l.i]
		switch c {
		case '(':
			if depth++; depth == 1 {
				continue
			}
		case ')':
			if depth--; depth == 0 {
				l.i++
				l.budget.chargeBytes(scanned & 255)
				return out
			}
		case '\\':
			if l.i++; l.i >= len(l.b) {
				l.budget.chargeBytes(scanned & 255)
				return out
			}
			scanned++
			switch c = l.b[l.i]; c {
			case 'n':
				c = '\n'
			case 'r':
				c = '\r'
			case 't':
				c = '\t'
			case 'b':
				c = '\b'
			case 'f':
				c = '\f'
			case '\r':
				if l.i+1 < len(l.b) && l.b[l.i+1] == '\n' {
					l.i++
				}
				continue
			case '\n':
				continue
			default:
				if c >= '0' && c <= '7' {
					v := 0
					for n := 0; n < 3 && l.i < len(l.b) && l.b[l.i] >= '0' && l.b[l.i] <= '7'; n++ {
						v = v*8 + int(l.b[l.i]-'0')
						l.i++
					}
					l.i--
					c = byte(v)
				}
			}
		}
		if len(out) < maxStringBytes {
			out = append(out, c)
		} else {
			l.budget.chargeBytes(l.i - start)
			l.i = len(l.b)
			return out
		}
	}
	l.budget.chargeBytes(scanned & 255)
	return out
}

func unhex(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

func (l *lexer) hex() []byte {
	rem := l.b[l.i:]
	end := bytes.IndexByte(rem, '>')
	if end < 0 {
		end = len(rem)
	}
	if !l.budget.chargeBytes(min(end+1, len(rem))) {
		l.i = len(l.b)
		return nil
	}
	lim := min(end, maxStringBytes*2)
	out := decodeHex(l.b[l.i+1 : max(l.i+lim, l.i+1)])
	l.i = min(len(l.b), l.i+end+1)
	return out
}

func decodeHex(b []byte) []byte {
	return decodeHexLimited(b, maxStringBytes)
}

func decodeHexLimited(b []byte, limit int) []byte {
	if limit <= 0 {
		return nil
	}
	capHint := min(len(b)/2+1, limit)
	out, high := make([]byte, 0, capHint), -1
	for _, c := range b {
		v := unhex(c)
		switch {
		case v < 0:
		case high < 0:
			high = v
		default:
			out, high = append(out, byte(high<<4|v)), -1
			if len(out) >= limit {
				return out
			}
		}
	}
	if high >= 0 && len(out) < limit {
		out = append(out, byte(high<<4))
	}
	return out
}

func unescapeName(b []byte) string {
	if bytes.IndexByte(b, '#') < 0 {
		return string(b)
	}
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		if b[i] == '#' && i+2 < len(b) && unhex(b[i+1]) >= 0 && unhex(b[i+2]) >= 0 {
			out = append(out, byte(unhex(b[i+1])<<4|unhex(b[i+2])))
			i += 2
			continue
		}
		out = append(out, b[i])
	}
	return string(out)
}

// file holds the objects of a PDF by number.
type file struct {
	objs     map[int]any
	root     any
	info     any
	locked   bool
	inflated int
	budget   *parseBudget
}

// parse finds the objects by their "12 0 obj" marks. It does not use the cross-reference table, which is often wrong in
// files that were cut or edited. When an object occurs twice, the later one counts, as in an updated file.
func parse(ctx context.Context, b []byte) *file {
	f := &file{objs: map[int]any{}, budget: newParseBudget(ctx, len(b))}
	var packed []stream
	for i := 0; i < len(b) && len(f.objs) < maxObjects && f.budget.ok(); {
		j := bytes.Index(b[i:], []byte("obj"))
		if j < 0 {
			break
		}
		at := i + j
		i = at + 3
		num, ok := objectNumber(b[:at])
		if !ok {
			continue
		}
		l := &lexer{b: b, i: i, budget: f.budget}
		v, err := l.next(0)
		i = max(i, l.i)
		if err != nil {
			continue
		}
		if _, isOp := v.(op); isOp {
			continue
		}
		d, ok := v.(dict)
		if ok {
			l.skip()
			i = max(i, l.i)
			if bytes.HasPrefix(b[l.i:], []byte("stream")) {
				start := l.i + 6
				if start < len(b) && b[start] == '\r' {
					start++
				}
				if start < len(b) && b[start] == '\n' {
					start++
				}
				end := streamEnd(b, start, d)
				s := stream{d, b[start:end]}
				v, i = s, end
				switch d["Type"] {
				case name("ObjStm"):
					packed = append(packed, s)
				case name("XRef"):
					f.trailer(d)
				}
			}
		}
		if !f.budget.chargeRetained(32 + approxValueBytes(v)) {
			break
		}
		f.objs[num] = v
	}
	for i := 0; i < len(b) && f.budget.ok(); {
		j := bytes.Index(b[i:], []byte("trailer"))
		if j < 0 {
			break
		}
		at := i + j
		i = at + 7
		if at > 0 && !isSpace(b[at-1]) && !isDelim(b[at-1]) {
			continue
		}
		l := &lexer{b: b, i: i, budget: f.budget}
		l.skip()
		if !bytes.HasPrefix(b[l.i:], []byte("<<")) {
			i = max(i, l.i)
			continue
		}
		if d, _ := l.next(0); d != nil {
			if d, ok := d.(dict); ok {
				f.trailer(d)
			}
		}
		i = max(i, l.i)
	}
	for _, s := range packed {
		if !f.budget.ok() {
			break
		}
		f.unpack(s)
	}
	return f
}

func (f *file) trailer(d dict) {
	if d["Root"] != nil {
		f.root = d["Root"]
	}
	if d["Info"] != nil {
		f.info = d["Info"]
	}
	f.locked = f.locked || d["Encrypt"] != nil
}

// objectNumber reads the number before " 0 obj" at the end of b.
func objectNumber(b []byte) (int, bool) {
	i := len(b)
	back := func(ok func(byte) bool) int {
		end := i
		for i > 0 && end-i < 12 && ok(b[i-1]) {
			i--
		}
		return end - i
	}
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	back(isSpace)
	if back(digit) == 0 || back(isSpace) == 0 {
		return 0, false
	}
	end := i
	if back(digit) == 0 {
		return 0, false
	}
	n, err := strconv.Atoi(string(b[i:end]))
	return n, err == nil
}

func finiteInt(v float64, minV, maxV int) (int, bool) {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < float64(minV) || v > float64(maxV) {
		return 0, false
	}
	return int(v), true
}

// streamEnd uses the stated length if the stream really ends there, and looks for "endstream" if not.
func streamEnd(b []byte, start int, d dict) int {
	if start < 0 || start >= len(b) {
		return len(b)
	}
	if n, ok := d["Length"].(float64); ok {
		maxLen := len(b) - start
		if length, valid := finiteInt(n, 0, maxLen); valid {
			end := start + length
			peek := end + min(20, len(b)-end)
			if bytes.HasPrefix(bytes.TrimLeft(b[end:peek], "\r\n \t"), []byte("endstream")) {
				return end
			}
		}
	}
	if j := bytes.Index(b[start:], []byte("endstream")); j >= 0 {
		return start + j
	}
	return len(b)
}

// unpack adds the objects that are stored together in one compressed stream.
func (f *file) unpack(s stream) {
	if !f.budget.ok() {
		return
	}
	data := f.data(s)
	first, okFirst := finiteInt(f.num(s.dict["First"]), 1, len(data))
	if !okFirst {
		return
	}
	n, okN := finiteInt(f.num(s.dict["N"]), 0, maxObjects)
	if !okN {
		if fv := f.num(s.dict["N"]); !math.IsNaN(fv) && !math.IsInf(fv, 0) && fv > maxObjects {
			n = maxObjects
		} else {
			return
		}
	}
	head := &lexer{b: data[:first], budget: f.budget}
	byOff := map[int]any{}
	for ; n > 0 && len(f.objs) < maxObjects && f.budget.ok(); n-- {
		num, err1 := head.next(0)
		at, err2 := head.next(0)
		idF, ok1 := num.(float64)
		offF, ok2 := at.(float64)
		if err1 != nil || err2 != nil || !ok1 || !ok2 {
			return
		}
		id, okID := finiteInt(idF, 0, 1<<30)
		off, okOff := finiteInt(offF, 0, len(data)-first-1)
		if !okID || !okOff {
			return
		}
		pos := first + off
		if v, seen := byOff[pos]; seen {
			if v != nil {
				if !f.budget.chargeRetained(32) {
					return
				}
				f.objs[id] = v
			}
			continue
		}
		v, err := (&lexer{b: data, i: pos, budget: f.budget}).next(0)
		if err != nil {
			v = nil
		}
		if _, isOp := v.(op); isOp {
			v = nil
		}
		if !f.budget.chargeRetained(32 + approxValueBytes(v)) {
			return
		}
		byOff[pos] = v
		if v != nil {
			if !f.budget.chargeRetained(32) {
				return
			}
			f.objs[id] = v
		}
	}
}

// get follows references.
func (f *file) get(v any) any {
	for range maxDepth {
		r, ok := v.(ref)
		if !ok {
			return v
		}
		v = f.objs[int(r)]
	}
	return nil
}

func (f *file) dict(v any) dict {
	switch v := f.get(v).(type) {
	case dict:
		return v
	case stream:
		return v.dict
	}
	return nil
}

func (f *file) arr(v any) []any { a, _ := f.get(v).([]any); return a }

func (f *file) num(v any) float64 { n, _ := f.get(v).(float64); return n }

// data undoes the compression of a stream. It returns nil for pictures and for kinds it does not know.
func (f *file) data(s stream) []byte {
	if !f.budget.ok() {
		return nil
	}
	filters, params := f.arr(s.dict["Filter"]), f.arr(s.dict["DecodeParms"])
	if n, ok := f.get(s.dict["Filter"]).(name); ok {
		filters, params = []any{n}, []any{s.dict["DecodeParms"]}
	}
	if len(filters) > 8 {
		return nil
	}
	b := s.raw
	if len(filters) == 0 {
		limit := min(maxStreamSize, maxInflated-f.inflated)
		if limit <= 0 {
			return nil
		}
		if len(b) > limit {
			b = b[:limit]
		}
		f.inflated += len(b)
		if !f.budget.chargeBytes(len(b)) {
			return nil
		}
		return b
	}
	for i, flt := range filters {
		if !f.budget.ok() {
			return nil
		}
		limit := min(maxStreamSize, maxInflated-f.inflated)
		if limit <= 0 {
			return nil
		}
		var (
			r  io.Reader
			zr io.ReadCloser
		)
		switch f.get(flt) {
		case name("FlateDecode"), name("Fl"):
			z, err := zlib.NewReader(bytes.NewReader(b))
			if err != nil {
				return nil
			}
			zr, r = z, z
		case name("ASCII85Decode"), name("A85"):
			b = bytes.TrimPrefix(bytes.TrimSpace(b), []byte("<~"))
			if end := bytes.IndexByte(b, '~'); end >= 0 {
				b = b[:end]
			}
			r = ascii85.NewDecoder(bytes.NewReader(b))
		case name("ASCIIHexDecode"), name("AHx"):
			b = decodeHexLimited(b, limit)
			f.inflated += len(b)
			if !f.budget.chargeBytes(len(b)) {
				return nil
			}
			continue
		default:
			return nil
		}
		b, _ = io.ReadAll(io.LimitReader(r, int64(limit))) // a stream that was cut still has a readable start
		if zr != nil {
			_ = zr.Close()
		}
		f.inflated += len(b)
		if !f.budget.chargeBytes(len(b)) {
			return nil
		}
		if i < len(params) {
			b = f.unpredict(b, f.dict(params[i]))
		}
	}
	return b
}

// unpredict undoes the PNG row filters that object streams often use.
func (f *file) unpredict(b []byte, p dict) []byte {
	if f.num(p["Predictor"]) < 10 || len(b) == 0 {
		return b
	}
	cols := 1
	if n, ok := finiteInt(f.num(p["Columns"]), 1, (1<<16)-1); ok {
		cols = n
	}
	colors := 1
	if n, ok := finiteInt(f.num(p["Colors"]), 1, 4); ok {
		colors = n
	}
	bpc := 8
	if n, ok := finiteInt(f.num(p["BitsPerComponent"]), 1, 16); ok && (n == 1 || n == 2 || n == 4 || n == 8 || n == 16) {
		bpc = n
	}
	bpp := max(1, colors*bpc/8)
	width64 := (int64(cols)*int64(colors)*int64(bpc) + 7) / 8
	if width64 <= 0 || width64 >= int64(len(b)) || width64 > maxStreamSize {
		return b
	}
	width := int(width64)
	out, prev := make([]byte, 0, len(b)), make([]byte, width)
	for ; len(b) > width; b = b[width+1:] {
		row := bytes.Clone(b[1 : width+1])
		for i := range row {
			var left, upLeft int
			if i >= bpp {
				left, upLeft = int(row[i-bpp]), int(prev[i-bpp])
			}
			up := int(prev[i])
			switch b[0] {
			case 1:
				row[i] += byte(left)
			case 2:
				row[i] += byte(up)
			case 3:
				row[i] += byte((left + up) / 2)
			case 4:
				p := left + up - upLeft
				pa, pb, pc := abs(p-left), abs(p-up), abs(p-upLeft)
				switch {
				case pa <= pb && pa <= pc:
					row[i] += byte(left)
				case pb <= pc:
					row[i] += byte(up)
				default:
					row[i] += byte(upLeft)
				}
			}
		}
		out, prev = append(out, row...), row
	}
	return out
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
