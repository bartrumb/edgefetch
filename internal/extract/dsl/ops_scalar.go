package dsl

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

// PRIMITIVES-RFC P2 scalar step family: `regex`, `math`, `joinNonEmpty`, `urlEncode` / `urlDecode`.
//
// All four are pure strings / strconv / net/url / RE2 (linear time, no backtracking). None loops over its
// own output, and the 16-step pipeline cap and the 64 KiB scalar output cap still apply.
const (
	MaxRegexPatternBytes  = 512
	MaxRegexInputBytes    = 64 << 10
	MaxRegexReplacements  = 4096 // replace mode rewrites at most this many matches
	MaxRegexToBytes       = 256
	MaxMathArgs           = 8
	MaxMathDecimals       = 6
	MaxJoinNonEmptyValues = 16
	MaxScalarArgBytes     = 256 // per `args` / `values` template
	MaxScalarSepBytes     = 16
	maxRegexCacheEntries  = 1024
)

var (
	stepRegexCache  sync.Map // "(?i)"-prefixed pattern -> *regexp.Regexp
	stepRegexCacheN atomic.Int32
)

// compileStepRegex compiles an RE2 pattern once and caches it (bounded; later patterns compile per call).
func compileStepRegex(pattern string, ignoreCase bool) (*regexp.Regexp, error) {
	if pattern == "" || len(pattern) > MaxRegexPatternBytes {
		return nil, fmt.Errorf("regex pattern must be 1..%d bytes", MaxRegexPatternBytes)
	}
	key := pattern
	if ignoreCase {
		key = "(?i)" + pattern
	}
	if v, ok := stepRegexCache.Load(key); ok {
		return v.(*regexp.Regexp), nil
	}
	re, err := regexp.Compile(key)
	if err != nil {
		return nil, err
	}
	if stepRegexCacheN.Load() < maxRegexCacheEntries {
		if _, loaded := stepRegexCache.LoadOrStore(key, re); !loaded {
			stepRegexCacheN.Add(1)
		}
	}
	return re, nil
}

// ValidateScalarStep checks the compile-time bounds of a P2 step. Other ops return nil.
// It is shared by the Go manifest validator; hub/scripts/adapter-schema-and-docs.mjs mirrors it.
func ValidateScalarStep(st StepSpec) error {
	switch st.Op {
	case "regex":
		re, err := compileStepRegex(st.Pattern, st.IgnoreCase)
		if err != nil {
			return fmt.Errorf("regex.pattern: %w", err)
		}
		switch st.Mode {
		case "", "match", "replace":
		case "capture":
			if st.Group < 0 || st.Group > re.NumSubexp() {
				return fmt.Errorf("regex.group %d out of range 0..%d", st.Group, re.NumSubexp())
			}
		default:
			return fmt.Errorf("regex.mode %q must be match, capture or replace", st.Mode)
		}
		if len(st.To) > MaxRegexToBytes {
			return fmt.Errorf("regex.to must be <= %d bytes", MaxRegexToBytes)
		}
	case "math":
		switch st.Fn {
		case "max", "min", "add", "sub", "mul", "div", "round", "abs":
		default:
			return fmt.Errorf("math.fn %q must be one of max, min, add, sub, mul, div, round, abs", st.Fn)
		}
		if len(st.Args) > MaxMathArgs {
			return fmt.Errorf("math.args must have at most %d entries", MaxMathArgs)
		}
		for _, a := range st.Args {
			if len(a) > MaxScalarArgBytes {
				return fmt.Errorf("math.args entries must be <= %d bytes", MaxScalarArgBytes)
			}
		}
		if st.Decimals != nil && (*st.Decimals < 0 || *st.Decimals > MaxMathDecimals) {
			return fmt.Errorf("math.decimals must be 0..%d", MaxMathDecimals)
		}
	case "joinNonEmpty":
		if len(st.Values) == 0 || len(st.Values) > MaxJoinNonEmptyValues {
			return fmt.Errorf("joinNonEmpty.values must have 1..%d entries", MaxJoinNonEmptyValues)
		}
		for _, v := range st.Values {
			if len(v) > MaxScalarArgBytes {
				return fmt.Errorf("joinNonEmpty.values entries must be <= %d bytes", MaxScalarArgBytes)
			}
		}
		if len(st.Sep) > MaxScalarSepBytes {
			return fmt.Errorf("joinNonEmpty.sep must be <= %d bytes", MaxScalarSepBytes)
		}
	case "urlEncode", "urlDecode":
		switch st.Mode {
		case "", "query", "path":
		default:
			return fmt.Errorf("%s.mode %q must be query or path", st.Op, st.Mode)
		}
	}
	return nil
}

// evalRegexStep applies a `regex` step. Invalid patterns (only reachable by unvalidated specs) yield "".
func evalRegexStep(in string, st StepSpec) string {
	if len(in) > MaxRegexInputBytes {
		return ""
	}
	re, err := compileStepRegex(st.Pattern, st.IgnoreCase)
	if err != nil {
		return ""
	}
	switch st.Mode {
	case "", "match":
		if re.MatchString(in) {
			return in
		}
		return ""
	case "capture":
		m := re.FindStringSubmatch(in)
		if m == nil || st.Group < 0 || st.Group >= len(m) {
			return ""
		}
		return m[st.Group]
	case "replace":
		to := st.To
		if len(to) > MaxRegexToBytes {
			to = to[:MaxRegexToBytes]
		}
		matches := re.FindAllStringSubmatchIndex(in, MaxRegexReplacements)
		if matches == nil {
			return in
		}
		var b strings.Builder
		last := 0
		var dst []byte
		for _, m := range matches {
			b.WriteString(in[last:m[0]])
			dst = re.ExpandString(dst[:0], to, in, m)
			b.Write(dst)
			last = m[1]
			if b.Len() > MaxScalarOutputBytes {
				return capScalarOutput(b.String())
			}
		}
		b.WriteString(in[last:])
		return capScalarOutput(b.String())
	}
	return ""
}

var errNoMathOperand = errors.New("no numeric operand")

func parseMathOperand(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 64 {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// evalMathStep applies a `math` step. Operands are the expanded `args`, or the current value when `args` is
// empty. The current value ("." in `args`) is the step's subject: when it is not numeric the result is "", so
// `mul(".", 100)` never turns a missing field into 100. Other empty and non-numeric operands are skipped.
// NaN/Inf are never accepted or emitted, and division by zero yields "".
func evalMathStep(cur string, st StepSpec, varLookup func(string) string) string {
	var ops []float64
	if len(st.Args) == 0 {
		f, ok := parseMathOperand(cur)
		if !ok {
			return ""
		}
		ops = append(ops, f)
	}
	for i, a := range st.Args {
		if i >= MaxMathArgs {
			break
		}
		if strings.TrimSpace(a) == "." {
			f, ok := parseMathOperand(cur)
			if !ok {
				return ""
			}
			ops = append(ops, f)
			continue
		}
		if f, ok := parseMathOperand(expandPlainTemplate(a, varLookup)); ok {
			ops = append(ops, f)
		}
	}
	res, err := foldMath(st.Fn, ops, st.Decimals)
	if err != nil || math.IsNaN(res) || math.IsInf(res, 0) {
		return ""
	}
	if res == 0 {
		res = 0 // normalize -0
	}
	if st.Decimals != nil {
		d := *st.Decimals
		if d < 0 || d > MaxMathDecimals {
			d = 0
		}
		return strconv.FormatFloat(res, 'f', d, 64)
	}
	return strconv.FormatFloat(res, 'f', -1, 64)
}

func foldMath(fn string, ops []float64, decimals *int) (float64, error) {
	if len(ops) == 0 {
		return 0, errNoMathOperand
	}
	acc := ops[0]
	switch fn {
	case "max":
		for _, v := range ops[1:] {
			acc = math.Max(acc, v)
		}
	case "min":
		for _, v := range ops[1:] {
			acc = math.Min(acc, v)
		}
	case "add":
		for _, v := range ops[1:] {
			acc += v
		}
	case "sub":
		for _, v := range ops[1:] {
			acc -= v
		}
	case "mul":
		for _, v := range ops[1:] {
			acc *= v
		}
	case "div":
		for _, v := range ops[1:] {
			if v == 0 {
				return 0, errors.New("division by zero")
			}
			acc /= v
		}
	case "round":
		d := 0
		if decimals != nil && *decimals > 0 && *decimals <= MaxMathDecimals {
			d = *decimals
		}
		p := math.Pow(10, float64(d))
		acc = math.Round(acc*p) / p
	case "abs":
		acc = math.Abs(acc)
	default:
		return 0, fmt.Errorf("unknown math fn %q", fn)
	}
	return acc, nil
}

// evalJoinNonEmptyStep joins the expanded, trimmed `values` that are non-empty with `sep` (default " ").
func evalJoinNonEmptyStep(st StepSpec, varLookup func(string) string) string {
	sep := st.Sep
	if sep == "" {
		sep = " "
	}
	parts := make([]string, 0, len(st.Values))
	for i, v := range st.Values {
		if i >= MaxJoinNonEmptyValues {
			break
		}
		if s := strings.TrimSpace(expandPlainTemplate(v, varLookup)); s != "" {
			parts = append(parts, s)
		}
	}
	return capScalarOutput(strings.Join(parts, sep))
}

// evalURLEscapeStep applies urlEncode / urlDecode (`mode: query` (default) or `path`). Invalid escapes, and
// escapes that decode to invalid UTF-8, decode to "".
func evalURLEscapeStep(in string, st StepSpec) string {
	if st.Op == "urlEncode" {
		if st.Mode == "path" {
			return capScalarOutput(url.PathEscape(in))
		}
		return capScalarOutput(url.QueryEscape(in))
	}
	var out string
	var err error
	if st.Mode == "path" {
		out, err = url.PathUnescape(in)
	} else {
		out, err = url.QueryUnescape(in)
	}
	if err != nil || !utf8.ValidString(out) {
		return ""
	}
	return capScalarOutput(out)
}

// lenOfValue returns the element count of an array or the key count of an object; anything else is "".
func lenOfValue(v any) string {
	switch tv := v.(type) {
	case []any:
		return strconv.Itoa(len(tv))
	case map[string]any:
		return strconv.Itoa(len(tv))
	}
	return ""
}
