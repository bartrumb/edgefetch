package artifactsearch

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

const (
	// MaxQueryChars bounds `text`, `pattern` and `filter` (runes).
	MaxQueryChars = 512
	// DefaultLimit and MaxLimit bound the matches returned by one call.
	DefaultLimit = 20
	MaxLimit     = 100
	// DefaultContextChars and MaxContextChars bound the characters returned on each side of a match.
	DefaultContextChars = 200
	MaxContextChars     = 2000
	// maxPatternInsts bounds the compiled RE2 program, so `(x{900}){...}` style patterns cannot multiply the work.
	maxPatternInsts = 1000
	maxCursorLen    = 256

	// HTTP statuses. The WASM build must not link net/http or crypto.
	statusBadRequest    = 400
	statusUnprocessable = 422
)

// Error is a caller mistake (or an artifact this search cannot read) with the HTTP status to answer with.
type Error struct {
	Status  int    `json:"status"`
	Code    string `json:"error"`
	Message string `json:"message"`
}

// NotTextError is returned when search_artifact is called on a binary artifact.
var NotTextError = &Error{
	Status:  statusUnprocessable,
	Code:    "artifact_not_text",
	Message: "This artifact is binary; search works on text, Markdown and JSON artifacts.",
}

// Scope builds the cursor scope string for an artifact ID and optional format. A set has only one form so its cursors
// ignore format.
func Scope(rawID, format string) (id string, isSet bool, scope string) {
	id = strings.ToLower(strings.TrimSpace(rawID))
	isSet = strings.HasPrefix(id, "set:")
	if isSet {
		return id, true, id
	}
	return id, false, id + "|" + format
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func badRequest(code, format string, a ...any) *Error {
	return &Error{Status: statusBadRequest, Code: code, Message: fmt.Sprintf(format, a...)}
}

// Query is one validated search_artifact request. Exactly one of Text, Pattern and Filter is set.
type Query struct {
	Text          string `json:"text,omitempty"`
	Pattern       string `json:"pattern,omitempty"`
	Filter        string `json:"filter,omitempty"`
	CaseSensitive bool   `json:"caseSensitive,omitempty"`
	Context       int    `json:"context"`
	Limit         int    `json:"limit"`
	// Resume is the artifact offset the cursor continues from; Before counts the matches earlier pages reported.
	Resume int `json:"resume,omitempty"`
	Before int `json:"before,omitempty"`
	// Skip is a match-index offset used when a caller passes offset without cursor.
	Skip int `json:"skip,omitempty"`
	// Tok is the JSON tokenizer position at Resume (filter cursors only, see jsonState.token). It lets a search that
	// does not start at the beginning of the document go on from there; a whole-document search ignores it.
	Tok string `json:"tok,omitempty"`
	// Key ties a cursor to the artifact, format and query it was issued for.
	Key string `json:"key"`
}

// ParseQuery validates the tool / query-string arguments. Numbers and booleans may arrive as strings (GET). scope
// names the artifact and format, so a cursor cannot be replayed against another document.
func ParseQuery(args map[string]any, scope string) (*Query, *Error) {
	q := &Query{}
	set := 0
	for _, f := range []struct {
		name string
		dst  *string
	}{{"text", &q.Text}, {"pattern", &q.Pattern}, {"filter", &q.Filter}} {
		v, present := args[f.name]
		if !present || v == nil {
			continue
		}
		s, ok := v.(string)
		if !ok {
			return nil, badRequest("invalid_query", "%s must be a string.", f.name)
		}
		if s == "" {
			continue
		}
		if utf8.RuneCountInString(s) > MaxQueryChars {
			return nil, badRequest("query_too_long", "%s is limited to %d characters.", f.name, MaxQueryChars)
		}
		*f.dst = s
		set++
	}
	if v, present := args["query"]; present && v != nil {
		s, ok := v.(string)
		if !ok {
			return nil, badRequest("invalid_query", "query must be a string.")
		}
		if s != "" {
			if utf8.RuneCountInString(s) > MaxQueryChars {
				return nil, badRequest("query_too_long", "query is limited to %d characters.", MaxQueryChars)
			}
			if q.Text == "" {
				q.Text = s
				set++
			} else if q.Text != s {
				return nil, badRequest("invalid_query", "Pass only one of text or query.")
			}
		}
	}
	if set != 1 {
		return nil, badRequest("invalid_query", "Pass exactly one of text, pattern or filter.")
	}

	// Plain text ignores case unless asked; RE2 patterns keep their own rules ((?i) or caseSensitive:false).
	q.CaseSensitive = q.Pattern != ""
	switch v := args["caseSensitive"].(type) {
	case bool:
		q.CaseSensitive = v
	case string:
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			q.CaseSensitive = b
		}
	}
	q.Context = intArg(args["context"], DefaultContextChars, 0, MaxContextChars)
	q.Limit = intArg(args["limit"], DefaultLimit, 1, MaxLimit)

	if _, _, err := q.compile(); err != nil {
		return nil, err
	}
	// The key only catches cursors reused by mistake (a forged one just skips the caller's own matches), so a plain
	// hash does.
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.Join([]string{scope, q.Text, q.Pattern, q.Filter, strconv.FormatBool(q.CaseSensitive)}, "\x00")))
	q.Key = strconv.FormatUint(h.Sum64(), 36)

	if c, _ := args["cursor"].(string); strings.TrimSpace(c) != "" {
		if !q.applyCursor(strings.TrimSpace(c)) {
			return nil, badRequest("invalid_cursor", "cursor must be a nextCursor from the same artifact and query.")
		}
	} else if args["offset"] != nil {
		q.Skip = intArg(args["offset"], 0, 0, 100_000)
	}
	return q, nil
}

func intArg(v any, def, lo, hi int) int {
	var f float64
	switch n := v.(type) {
	case float64:
		f = n
	case int:
		f = float64(n)
	case json.Number:
		x, err := n.Float64()
		if err != nil {
			return def
		}
		f = x
	case string:
		x, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		if err != nil {
			return def
		}
		f = x
	default:
		return def
	}
	if math.IsNaN(f) {
		return def
	}
	loC := max(lo, math.MinInt32)
	hiC := min(hi, math.MaxInt32)
	if math.IsInf(f, 1) {
		return hiC
	}
	if math.IsInf(f, -1) {
		return loC
	}
	clamped := math.Max(float64(loC), math.Min(float64(hiC), math.Floor(f)))
	return int(clamped)
}

// cursorAt formats the cursor that continues at offset after `before` matches, with optional remaining match skip.
// tok is empty for text and pattern.
func (q *Query) cursorAt(offset, before, skip int, tok string) string {
	c := fmt.Sprintf("s1.%s.%d.%d", q.Key, offset, before)
	if skip > 0 {
		c = fmt.Sprintf("s1.%s.%d.%d+%d", q.Key, offset, before, skip)
	}
	if tok != "" {
		c += "." + tok
	}
	return c
}

func (q *Query) applyCursor(c string) bool {
	parts := strings.Split(c, ".")
	if len(c) > maxCursorLen || len(parts) < 4 || len(parts) > 5 || parts[0] != "s1" || parts[1] != q.Key {
		return false
	}
	if len(parts) == 5 {
		if _, ok := parseToken(parts[4]); !ok || q.Filter == "" {
			return false
		}
		q.Tok = parts[4]
	}
	off, err1 := strconv.ParseInt(parts[2], 10, 53)
	beforeStr, skipStr, hasSkip := strings.Cut(parts[3], "+")
	before, err2 := strconv.ParseInt(beforeStr, 10, 53)
	if err1 != nil || err2 != nil || off < 0 || before < 0 || off > math.MaxInt32 || before > math.MaxInt32 {
		return false
	}
	skip := int64(0)
	if hasSkip {
		var err3 error
		skip, err3 = strconv.ParseInt(skipStr, 10, 53)
		if err3 != nil || skip <= 0 || skip > 100_000 {
			return false
		}
	}
	q.Resume, q.Before, q.Skip = int(off), int(before), int(skip)
	return true
}

func (q *Query) compile() (*compiledPattern, *jobs.RecordFilter, *Error) {
	if q.Filter != "" {
		f, err := jobs.ParseRecordFilter(q.Filter)
		if err != nil {
			return nil, nil, badRequest("invalid_filter", "%s", err.Error())
		}
		return nil, f, nil
	}
	if q.Pattern == "" {
		return nil, nil, nil
	}
	flags := ""
	if !q.CaseSensitive {
		flags = "(?i)"
	}
	src := flags + q.Pattern
	re, err := regexp.Compile(src)
	if err != nil {
		return nil, nil, badRequest("invalid_pattern", "pattern is not a valid RE2 regular expression: %s", strings.TrimPrefix(err.Error(), "error parsing regexp: "))
	}
	p, err := analyzePattern(src)
	if err != nil {
		return nil, nil, badRequest("invalid_pattern", "pattern is not a valid RE2 regular expression.")
	}
	if p.insts > maxPatternInsts {
		return nil, nil, badRequest("pattern_too_complex", "pattern compiles to a program that is too large; use smaller repeat counts.")
	}
	p.re = re
	return p, nil, nil
}
