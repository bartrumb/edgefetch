package extract

import (
	"encoding/json"
	"strconv"
	"strings"
)

// normalizeJSObjectLiteralToJSONM4 rewrites a JavaScript object or array literal as JSON. Names get quotes, strings get
// double quotes, and whatever is not plain data, such as a function, a variable or a sum, becomes null. Spread elements
// are left out. It returns "" when the nesting of templates makes the source too costly to read; the result of a source
// that is not a literal need not be valid JSON.
func normalizeJSObjectLiteralToJSONM4(raw string) string {
	w := &jsonLiteralWriter{
		raw:    raw,
		pos:    skipJSSpace(raw, 0, len(raw)),
		out:    make([]byte, 0, len(raw)+32),
		budget: newJSScanBudget(len(raw)),
	}
	w.expectsValue = w.pos < len(raw) && raw[w.pos] != '{' && raw[w.pos] != '['
	for w.pos < len(raw) {
		w.writeNext()
	}
	if w.budget.spent() {
		return ""
	}
	return string(w.out)
}

type jsonLiteralWriter struct {
	raw    string
	pos    int
	out    []byte
	budget *jsScanBudget

	brackets     []openJSBracket
	last         byte // the last punctuation written, or jsWord
	expectsValue bool
	computedKeys int // how many names like [x] were replaced
}

// jsWord stands for a name, a string or another value in jsonLiteralWriter.last.
const jsWord = 'w'

type openJSBracket struct {
	kind     byte // '{' or '['
	isValue  bool // it stands where a value belongs
	outStart int  // where it starts in the output
}

func isJSSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\r' || b == '\n' }

func isJSQuote(b byte) bool { return b == '"' || b == '\'' || b == '`' }

// jsCommentEnd returns the end of the comment that starts at pos, or pos when there is none.
func jsCommentEnd(src string, pos, limit int) int {
	if pos+1 >= limit || src[pos] != '/' {
		return pos
	}
	end := -1
	switch src[pos+1] {
	case '/':
		end = strings.IndexByte(src[pos+2:limit], '\n')
	case '*':
		end = strings.Index(src[pos+2:limit], "*/")
		if end >= 0 {
			end += len("*/")
		}
	default:
		return pos
	}
	if end < 0 {
		return limit
	}
	return pos + 2 + end
}

func skipJSSpace(src string, pos, limit int) int {
	for pos < limit {
		if isJSSpace(src[pos]) {
			pos++
			continue
		}
		if src[pos] != '/' {
			break
		}
		end := jsCommentEnd(src, pos, limit)
		if end == pos {
			break
		}
		pos = end
	}
	return pos
}

func (w *jsonLiteralWriter) writeNext() {
	c := w.raw[w.pos]
	if isJSSpace(c) {
		w.out = append(w.out, c)
		w.pos++
		return
	}
	if c == '/' {
		if end := jsCommentEnd(w.raw, w.pos, len(w.raw)); end > w.pos {
			w.out = append(w.out, ' ')
			w.pos = end
			return
		}
	}
	switch {
	case c == '}' || c == ']':
		w.closeBracket(c)
	case w.expectsValue:
		w.writeValue(c)
	case w.isAtKey() && w.writeProperty(c):
	default:
		w.writeToken(c)
	}
}

func (w *jsonLiteralWriter) openBracket(c byte, isValue bool) {
	w.brackets = append(w.brackets, openJSBracket{kind: c, isValue: isValue, outStart: len(w.out)})
	w.writePunctuation(c)
	w.expectsValue = c == '['
}

func (w *jsonLiteralWriter) isInside(kind byte) bool {
	return len(w.brackets) > 0 && w.brackets[len(w.brackets)-1].kind == kind
}

func (w *jsonLiteralWriter) closeBracket(c byte) {
	depth := len(w.brackets)
	if depth >= 2 {
		top := w.brackets[depth-1]
		isMatch := (top.kind == '{') == (c == '}')
		if top.isValue && isMatch && !w.isValueEnd(w.pos+1) {
			// The literal is only the start of an expression, such as [1, 2].map(f).
			w.brackets = w.brackets[:depth-1]
			w.out = w.out[:top.outStart]
			w.pos++
			w.skipValue()
			return
		}
	}
	if depth > 0 {
		w.brackets = w.brackets[:depth-1]
	}
	end := len(w.out)
	for end > 0 && isJSSpace(w.out[end-1]) {
		end--
	}
	if end > 0 && w.out[end-1] == ',' {
		w.out = w.out[:end-1]
	}
	w.writePunctuation(c)
	w.expectsValue = false
}

func (w *jsonLiteralWriter) writePunctuation(c byte) {
	w.out = append(w.out, c)
	w.last = c
	w.pos++
}

// finishWord records that a name or a value was written, and goes on at pos.
func (w *jsonLiteralWriter) finishWord(pos int) {
	w.last = jsWord
	w.pos = pos
	w.expectsValue = false
}

// skipValue writes null for the expression at pos.
func (w *jsonLiteralWriter) skipValue() {
	w.out = append(w.out, "null"...)
	w.finishWord(skipJSValueExpr(w.budget, w.raw, w.pos, len(w.raw)))
}

// isValueEnd reports whether nothing more belongs to a value that ends at pos.
func (w *jsonLiteralWriter) isValueEnd(pos int) bool {
	next := skipJSSpace(w.raw, pos, len(w.raw))
	return next >= len(w.raw) || w.raw[next] == ',' || w.raw[next] == '}' || w.raw[next] == ']'
}

func (w *jsonLiteralWriter) isNext(pos int, c byte) bool {
	next := skipJSSpace(w.raw, pos, len(w.raw))
	return next < len(w.raw) && w.raw[next] == c
}

func (w *jsonLiteralWriter) writeValue(c byte) {
	if c == '{' || c == '[' {
		w.openBracket(c, len(w.brackets) > 0)
		return
	}
	end, ok := w.literalEnd(c)
	if !ok || !w.isValueEnd(end) {
		w.skipValue()
		return
	}
	literal := w.raw[w.pos:end]
	switch {
	case isJSQuote(c):
		w.out = appendNormalizedJSString(w.out, w.raw, w.pos, end)
	case c == '/':
		pattern, _ := json.Marshal(literal)
		w.out = append(w.out, pattern...)
	case literal == "undefined":
		w.out = append(w.out, "null"...)
	default:
		w.out = append(w.out, literal...)
	}
	w.finishWord(end)
}

// literalEnd returns the end of the string, pattern, number or constant at pos.
func (w *jsonLiteralWriter) literalEnd(c byte) (end int, ok bool) {
	switch {
	case isJSQuote(c):
		return w.stringEnd(w.pos), true
	case c == '/':
		return scanJSRegexLiteral(w.budget, w.raw, w.pos, len(w.raw))
	case isJSIdentStart(c):
		end = w.identEnd(w.pos)
		switch w.raw[w.pos:end] {
		case "true", "false", "null", "undefined":
			return end, true
		}
		return 0, false
	}
	return scanValidJSONNumber(w.raw, w.pos, len(w.raw))
}

func (w *jsonLiteralWriter) stringEnd(pos int) int {
	if w.raw[pos] == '`' {
		return scanJSBacktickLiteral(w.budget, w.raw, pos, len(w.raw))
	}
	return scanJSQuotedString(w.raw, pos, len(w.raw))
}

func (w *jsonLiteralWriter) identEnd(pos int) int {
	for pos++; pos < len(w.raw) && isJSIdentChar(w.raw[pos]); pos++ {
	}
	return pos
}

func (w *jsonLiteralWriter) isAtKey() bool {
	return (w.last == '{' || w.last == ',') && w.isInside('{')
}

// writeProperty writes the name of a property, and null too when it is a method or has no value of its own. It returns
// false when there is no name at pos.
func (w *jsonLiteralWriter) writeProperty(c byte) bool {
	switch {
	case c == '.' && strings.HasPrefix(w.raw[w.pos:], "..."):
		end := skipJSValueExpr(w.budget, w.raw, w.pos+3, len(w.raw))
		w.pos = skipJSSpace(w.raw, end, len(w.raw))
		if w.pos < len(w.raw) && w.raw[w.pos] == ',' {
			w.pos++
		}
		return true
	case c == '*':
		return w.writeMethod(skipJSSpace(w.raw, w.pos+1, len(w.raw)))
	case isASCIIDigit(c):
		return w.writeNumberKey()
	}
	end, ok := w.nameEnd(w.pos)
	if !ok {
		return false
	}
	if w.writeMethodNamed(w.pos, end) {
		return true
	}
	if isJSIdentStart(c) && !w.isNext(end, ':') {
		return w.writeModifiedMethod(end) || w.writeShorthand(end)
	}
	w.writeName(w.pos, end)
	w.finishWord(end)
	return true
}

func (w *jsonLiteralWriter) writeNumberKey() bool {
	end := w.pos + 1
	for end < len(w.raw) {
		b := w.raw[end]
		isExponentSign := (b == '+' || b == '-') && (w.raw[end-1] == 'e' || w.raw[end-1] == 'E')
		if !isHexByte(b) && strings.IndexByte("xXoO._", b) < 0 && !isExponentSign {
			break
		}
		end++
	}
	if !w.isNext(end, ':') {
		return false
	}
	w.writeQuoted(w.raw[w.pos:end])
	w.finishWord(end)
	return true
}

// writeModifiedMethod handles `get x() {}`, `set x(v) {}`, `async x() {}` and `async *x() {}`.
func (w *jsonLiteralWriter) writeModifiedMethod(modifierEnd int) bool {
	name := skipJSSpace(w.raw, modifierEnd, len(w.raw))
	switch w.raw[w.pos:modifierEnd] {
	case "get", "set":
	case "async":
		if name < len(w.raw) && w.raw[name] == '*' {
			name = skipJSSpace(w.raw, name+1, len(w.raw))
		}
	default:
		return false
	}
	return w.writeMethod(name)
}

// writeShorthand handles `{name}`, which takes its value from a variable.
func (w *jsonLiteralWriter) writeShorthand(end int) bool {
	if !w.isValueEnd(end) || w.isNext(end, ']') {
		return false
	}
	w.writeQuoted(w.raw[w.pos:end])
	w.out = append(w.out, ":null"...)
	w.finishWord(end)
	return true
}

func (w *jsonLiteralWriter) writeMethod(namePos int) bool {
	end, ok := w.nameEnd(namePos)
	return ok && w.writeMethodNamed(namePos, end)
}

func (w *jsonLiteralWriter) writeMethodNamed(namePos, nameEnd int) bool {
	params := skipJSSpace(w.raw, nameEnd, len(w.raw))
	end, ok := skipBalancedJSParensAndBlock(w.budget, w.raw, params, len(w.raw))
	if !ok {
		return false
	}
	w.writeName(namePos, nameEnd)
	w.out = append(w.out, ":null"...)
	w.finishWord(end)
	return true
}

// nameEnd returns the end of a property name: a word, a string, or an expression in square brackets.
func (w *jsonLiteralWriter) nameEnd(pos int) (end int, ok bool) {
	switch {
	case pos >= len(w.raw):
		return 0, false
	case isJSQuote(w.raw[pos]):
		return w.stringEnd(pos), true
	case w.raw[pos] == '[':
		return scanBalancedJSDelimited(w.budget, w.raw, pos, '[', ']', len(w.raw))
	case isJSIdentStart(w.raw[pos]):
		return w.identEnd(pos), true
	}
	return 0, false
}

func (w *jsonLiteralWriter) writeName(pos, end int) {
	switch {
	case isJSQuote(w.raw[pos]):
		w.out = appendNormalizedJSString(w.out, w.raw, pos, end)
	case w.raw[pos] == '[':
		w.writeQuoted("__computed_" + strconv.Itoa(w.computedKeys))
		w.computedKeys++
	default:
		w.writeQuoted(w.raw[pos:end])
	}
}

// writeQuoted writes a text that needs no escapes.
func (w *jsonLiteralWriter) writeQuoted(text string) {
	w.out = append(w.out, '"')
	w.out = append(w.out, text...)
	w.out = append(w.out, '"')
}

// writeToken writes what is neither a value nor the name of a property.
func (w *jsonLiteralWriter) writeToken(c byte) {
	switch {
	case isJSQuote(c):
		end := w.stringEnd(w.pos)
		w.out = appendNormalizedJSString(w.out, w.raw, w.pos, end)
		w.finishWord(end)
	case c == '{' || c == '[':
		w.openBracket(c, false)
	case c == ':':
		w.writePunctuation(c)
		w.expectsValue = w.isInside('{')
	case c == ',':
		w.writePunctuation(c)
		w.expectsValue = w.isInside('[')
	case isJSIdentStart(c):
		end := w.identEnd(w.pos)
		word := w.raw[w.pos:end]
		if word == "undefined" && (w.last == ':' || w.last == '[' || w.last == ',') && !w.isNext(end, ':') {
			word = "null"
		}
		w.out = append(w.out, word...)
		w.finishWord(end)
	default:
		w.writePunctuation(c)
	}
}
