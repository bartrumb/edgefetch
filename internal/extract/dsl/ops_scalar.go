package dsl

import (
	"errors"
	"fmt"
	stdhtml "html"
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
	MaxTreeTextDepth      = 12
	DefaultTreeTextDepth  = 8
	MaxTreeTextNodes      = 512
	MaxTreeTextKeyBytes   = 64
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

// ValidateScalarStep checks the compile-time bounds of a P2 / P8 step. Other ops return nil.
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
		case "capture", "findAll":
			if st.Group < 0 || st.Group > re.NumSubexp() {
				return fmt.Errorf("regex.group %d out of range 0..%d", st.Group, re.NumSubexp())
			}
		default:
			return fmt.Errorf("regex.mode %q must be match, capture, replace or findAll", st.Mode)
		}
		if len(st.To) > MaxRegexToBytes {
			return fmt.Errorf("regex.to must be <= %d bytes", MaxRegexToBytes)
		}
		if st.Mode == "findAll" {
			if st.Limit < 0 || st.Limit > MaxRegexReplacements {
				return fmt.Errorf("regex.limit %s", RegexFindAllErrLimit)
			}
			if st.MaxMatches < 0 || st.MaxMatches > MaxRegexReplacements {
				return fmt.Errorf("regex.maxMatches %s", RegexFindAllErrMaxMatches)
			}
			switch st.CaseMode {
			case "", "lower", "upper":
			default:
				return fmt.Errorf("regex.case %s", RegexFindAllErrCase)
			}
		} else if st.Dedupe || st.MaxMatches != 0 || st.CaseMode != "" {
			return fmt.Errorf("regex: %s", RegexFindAllErrOnly)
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
		case "", "query", "path", "component":
		default:
			return fmt.Errorf("%s.mode %q must be query, path or component", st.Op, st.Mode)
		}
	case "checkDigit":
		if !ValidCheckDigitScheme(st.Scheme) {
			return fmt.Errorf("checkDigit.scheme %q must be one of gtin, isbn10, isbn13, issn, luhn", st.Scheme)
		}
		switch st.Normalize {
		case "":
		case "gtin14":
			if st.Scheme != "gtin" {
				return errors.New("checkDigit.normalize gtin14 requires scheme gtin")
			}
		default:
			return fmt.Errorf("checkDigit.normalize %q must be gtin14", st.Normalize)
		}
	case "treeText":
		if st.Mode != "" && st.Mode != "editorjs" {
			return fmt.Errorf("treeText.mode %q must be editorjs", st.Mode)
		}
		if len(st.TextKey) > MaxTreeTextKeyBytes || (st.TextKey != "" && strings.TrimSpace(st.TextKey) == "") {
			return fmt.Errorf("treeText.textKey must be 1..%d bytes when set", MaxTreeTextKeyBytes)
		}
		if len(st.ChildrenKey) > MaxTreeTextKeyBytes || (st.ChildrenKey != "" && strings.TrimSpace(st.ChildrenKey) == "") {
			return fmt.Errorf("treeText.childrenKey must be 1..%d bytes when set", MaxTreeTextKeyBytes)
		}
		if len(st.Sep) > MaxScalarSepBytes {
			return fmt.Errorf("treeText.sep must be <= %d bytes", MaxScalarSepBytes)
		}
		if st.MaxDepth < 0 || st.MaxDepth > MaxTreeTextDepth {
			return fmt.Errorf("treeText.maxDepth must be 0..%d", MaxTreeTextDepth)
		}
	}
	if st.Op != "treeText" && (st.TextKey != "" || st.ChildrenKey != "") {
		return fmt.Errorf("%s: textKey and childrenKey are only valid on treeText", st.Op)
	}
	if st.Op != "checkDigit" && (st.Scheme != "" || st.Normalize != "") {
		return fmt.Errorf("%s: scheme and normalize are only valid on checkDigit", st.Op)
	}
	if st.Op != "regex" && (st.Dedupe || st.MaxMatches != 0) {
		return fmt.Errorf("%s: %s", st.Op, RegexFindAllErrOnly)
	}
	return nil
}

// PRIMITIVES-RFC P14 validation messages, shared with hub/scripts/adapter-schema-and-docs.mjs through
// testdata/small_primitives_validation_cases.json.
const (
	RegexFindAllErrLimit      = "must be 0..4096"
	RegexFindAllErrMaxMatches = "must be 0..4096"
	RegexFindAllErrCase       = "must be lower or upper"
	RegexFindAllErrOnly       = "dedupe, maxMatches and case are only valid on regex mode findAll"
)

var reTreeTextHTMLTagStrip = regexp.MustCompile(`<[^>]{1,400}>`)

func cleanEditorJSFragment(raw string) string {
	unesc := stdhtml.UnescapeString(raw)
	unesc = strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(unesc, "<br>", " "), "<br/>", " "), "<br />", " ")
	return strings.TrimSpace(reTreeTextHTMLTagStrip.ReplaceAllString(unesc, ""))
}

func evalEditorJSTreeText(in any, origURL string, opts ExecuteOptions) string {
	if in == nil {
		return ""
	}
	var rootObj map[string]any
	switch tv := in.(type) {
	case map[string]any:
		rootObj = tv
	case string:
		trimmed := strings.TrimSpace(tv)
		if trimmed == "" {
			return ""
		}
		if strings.HasPrefix(trimmed, "{") {
			if parsed, ok := ParseEmbeddedJSON(trimmed, MaxParseJSONBytes, MaxParseJSONDepth).(map[string]any); ok {
				rootObj = parsed
			}
		}
	}
	if rootObj != nil {
		if blocks, ok := rootObj["blocks"].([]any); ok && len(blocks) > 0 {
			var parts []string
			visited := 0
			for _, b := range blocks {
				if visited >= MaxTreeTextNodes {
					break
				}
				visited++
				bm, okB := b.(map[string]any)
				if !okB {
					continue
				}
				data, _ := bm["data"].(map[string]any)
				if data == nil {
					continue
				}
				if txt := ScalarToString(data["text"]); txt != "" {
					if clean := cleanEditorJSFragment(txt); clean != "" {
						parts = append(parts, evalEscapeMarkdownPlainField(clean, 1000))
					}
				}
				if items, okI := data["items"].([]any); okI {
					for _, it := range items {
						if visited >= MaxTreeTextNodes {
							break
						}
						visited++
						itStr := ScalarToString(it)
						if itStr == "" {
							if itMap, okM := it.(map[string]any); okM {
								itStr = ScalarToString(itMap["content"])
							}
						}
						if itStr != "" {
							if clean := cleanEditorJSFragment(itStr); clean != "" {
								parts = append(parts, "- "+evalEscapeMarkdownPlainField(clean, 400))
							}
						}
					}
				}
			}
			if len(parts) > 0 {
				return capScalarOutput(strings.Join(parts, "\n"))
			}
		}
	}
	trimmed := strings.TrimSpace(ScalarToString(in))
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "<") {
		return capScalarOutput(convertHTMLScalarToMarkdown(trimmed, origURL, opts))
	}
	return capScalarOutput(evalEscapeMarkdownPlainField(trimmed, 2000))
}

// evalTreeText flattens a bounded rich-text AST (Atlassian ADF, ProseMirror, Lexical, EditorJS) or pass-through
// string into plain text, visiting at most MaxTreeTextNodes nodes up to MaxDepth (default 8, max 12).
func evalTreeText(in any, st StepSpec, origURL string, opts ExecuteOptions) string {
	if in == nil {
		return ""
	}
	if st.Mode == "editorjs" {
		return evalEditorJSTreeText(in, origURL, opts)
	}
	textKey := st.TextKey
	if textKey == "" {
		textKey = "text"
	}
	childrenKey := st.ChildrenKey
	if childrenKey == "" {
		childrenKey = "content"
	}
	sep := st.Sep
	if sep == "" {
		sep = " "
	}
	maxDepth := st.MaxDepth
	if maxDepth <= 0 {
		maxDepth = DefaultTreeTextDepth
	} else if maxDepth > MaxTreeTextDepth {
		maxDepth = MaxTreeTextDepth
	}
	visited := 0
	var walk func(v any, depth int) string
	walk = func(v any, depth int) string {
		if v == nil || depth > maxDepth || visited >= MaxTreeTextNodes {
			return ""
		}
		visited++
		switch tv := v.(type) {
		case string:
			return strings.TrimSpace(tv)
		case map[string]any:
			if rawTxt, ok := tv[textKey]; ok && rawTxt != nil {
				if txt := strings.TrimSpace(ScalarToString(rawTxt)); txt != "" {
					return txt
				}
			}
			if arr, ok := tv[childrenKey].([]any); ok {
				var parts []string
				for _, child := range arr {
					if visited >= MaxTreeTextNodes {
						break
					}
					if ct := walk(child, depth+1); ct != "" {
						parts = append(parts, ct)
					}
				}
				return strings.Join(parts, sep)
			}
		case []any:
			var parts []string
			for _, child := range tv {
				if visited >= MaxTreeTextNodes {
					break
				}
				if ct := walk(child, depth+1); ct != "" {
					parts = append(parts, ct)
				}
			}
			return strings.Join(parts, sep)
		}
		return ""
	}
	out := walk(in, 0)
	if len(out) > MaxScalarOutputBytes {
		out = truncateUTF8BytesSafe(out, MaxScalarOutputBytes)
	}
	return out
}

// evalRegexFindAll applies a P14 `regex` step with `mode: findAll`: it scans at most MaxMatches (default and
// max MaxRegexReplacements) leftmost non-overlapping matches, takes capture `group`, applies `case`
// (upper|lower), drops empty and (with `dedupe`) repeated strings, and keeps the first `limit` (0 = all).
// The result is a list ([]any of string) that `join`, `count`, records and `each` consume. Inputs over
// MaxRegexInputBytes and invalid patterns yield nil. Total output stays below MaxScalarOutputBytes.
func evalRegexFindAll(in string, st StepSpec) []any {
	if in == "" || len(in) > MaxRegexInputBytes {
		return nil
	}
	re, err := compileStepRegex(st.Pattern, st.IgnoreCase)
	if err != nil || st.Group < 0 || st.Group > re.NumSubexp() {
		return nil
	}
	scan := st.MaxMatches
	if scan <= 0 || scan > MaxRegexReplacements {
		scan = MaxRegexReplacements
	}
	keep := st.Limit
	if keep <= 0 || keep > MaxRegexReplacements {
		keep = MaxRegexReplacements
	}
	matches := re.FindAllStringSubmatchIndex(in, scan)
	if len(matches) == 0 {
		return nil
	}
	var seen map[string]struct{}
	if st.Dedupe {
		seen = make(map[string]struct{}, len(matches))
	}
	out := make([]any, 0, minInt(len(matches), keep))
	total := 0
	for _, m := range matches {
		lo, hi := m[2*st.Group], m[2*st.Group+1]
		if lo < 0 {
			continue
		}
		v := in[lo:hi]
		switch st.CaseMode {
		case "upper":
			v = strings.ToUpper(v)
		case "lower":
			v = strings.ToLower(v)
		}
		if v == "" {
			continue
		}
		if seen != nil {
			if _, dup := seen[v]; dup {
				continue
			}
			seen[v] = struct{}{}
		}
		if total+len(v) > MaxScalarOutputBytes {
			break
		}
		total += len(v)
		out = append(out, v)
		if len(out) >= keep {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// untrustedSchemeRx matches the script-capable URL schemes the P17 `sanitizeUntrusted` step neutralizes.
var untrustedSchemeRx = regexp.MustCompile(`(?i)(?:javascript|vbscript|data|file|blob):`)

// evalSanitizeUntrustedStep applies the PRIMITIVES-RFC P17 `sanitizeUntrusted` step to free text written by
// third parties (social posts, newsletter bodies): strip invisible / smuggling characters, strip inline tags
// when the text has `<`, unescape HTML entities when it has `&`, rewrite javascript:/vbscript:/data:/file:/blob:
// to "blocked:", run the scraped-Markdown sanitizer (SanitizerHooks.SanitizeUntrustedMarkdown; without the
// hook, raw HTML outside code fences is escaped) and trim. Every stage is linear in the input. Truncate with
// the var's `sliceMax` (UTF-16 units) or a `truncate` step afterwards.
func evalSanitizeUntrustedStep(in string, hooks *SanitizerHooks) string {
	if in == "" {
		return ""
	}
	s := stripInvisibleSmugglingChars(in)
	if strings.IndexByte(s, '<') >= 0 {
		s = stripTagsInlineLinear(s)
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	s = untrustedSchemeRx.ReplaceAllString(s, "blocked:")
	if hooks != nil && hooks.SanitizeUntrustedMarkdown != nil {
		s = hooks.SanitizeUntrustedMarkdown(s)
	} else {
		s = escapeDangerousRawHTMLOutsideFences(s)
	}
	return capScalarOutput(strings.TrimSpace(s))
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

// encodeURIComponentDSL implements ECMA-262 encodeURIComponent (RFC 2396 unescaped set).
func encodeURIComponentDSL(s string) string {
	const hexUpper = "0123456789ABCDEF"
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		b := s[i]
		if (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') ||
			b == '-' || b == '_' || b == '.' || b == '!' || b == '~' || b == '*' || b == '\'' || b == '(' || b == ')' {
			sb.WriteByte(b)
		} else {
			sb.WriteByte('%')
			sb.WriteByte(hexUpper[b>>4])
			sb.WriteByte(hexUpper[b&0x0f])
		}
	}
	return sb.String()
}

// evalURLEscapeStep applies urlEncode / urlDecode (`mode: query` (default), `path`, or `component`). Invalid escapes, and
// escapes that decode to invalid UTF-8, decode to "".
func evalURLEscapeStep(in string, st StepSpec) string {
	if st.Op == "urlEncode" {
		switch st.Mode {
		case "path":
			return capScalarOutput(url.PathEscape(in))
		case "component":
			return capScalarOutput(encodeURIComponentDSL(in))
		default:
			return capScalarOutput(url.QueryEscape(in))
		}
	}
	var out string
	var err error
	if st.Mode == "path" || st.Mode == "component" {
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

// PRIMITIVES-RFC P8: `checkDigit` validates a published identifier checksum. Spaces and hyphens are stripped;
// any other character that is not a digit (or the ISBN-10 / ISSN trailing `X`) rejects the value. A valid
// value is returned compact (digits, upper-case `X`); `normalize: gtin14` left-pads a valid GTIN to 14
// digits. An invalid or over-long value yields "".
const MaxCheckDigitChars = 18

// ValidCheckDigitScheme reports whether s is a supported `checkDigit` scheme.
func ValidCheckDigitScheme(s string) bool {
	switch s {
	case "gtin", "isbn10", "isbn13", "issn", "luhn":
		return true
	}
	return false
}

func evalCheckDigitStep(in string, st StepSpec) string {
	if len(in) > 4*MaxCheckDigitChars { // raw cap before any scanning
		return ""
	}
	s := strings.TrimSpace(in)
	if s == "" {
		return ""
	}
	var buf [MaxCheckDigitChars]byte
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == ' ' || c == '-':
			continue
		case (c >= '0' && c <= '9') || c == 'X' || c == 'x':
			if n == MaxCheckDigitChars {
				return ""
			}
			if c == 'x' {
				c = 'X'
			}
			buf[n] = c
			n++
		default:
			return ""
		}
	}
	if n == 0 {
		return ""
	}
	d := buf[:n]
	// `X` is only legal as the final check character of isbn10 / issn.
	for i, c := range d {
		if c == 'X' && (i != n-1 || (st.Scheme != "isbn10" && st.Scheme != "issn")) {
			return ""
		}
	}
	var ok bool
	switch st.Scheme {
	case "gtin":
		ok = (n == 8 || n == 12 || n == 13 || n == 14) && gs1Mod10Valid(d)
	case "isbn13":
		ok = n == 13 && (string(d[:3]) == "978" || string(d[:3]) == "979") && gs1Mod10Valid(d)
	case "isbn10":
		ok = n == 10 && mod11Valid(d)
	case "issn":
		ok = n == 8 && mod11Valid(d)
	case "luhn":
		ok = n >= 2 && luhnValid(d)
	}
	if !ok {
		return ""
	}
	if st.Normalize == "gtin14" && n < 14 {
		return strings.Repeat("0", 14-n) + string(d)
	}
	return string(d)
}

// gs1Mod10Valid checks a GS1 mod-10 check digit: weights 3,1,3,... starting left of the check digit.
func gs1Mod10Valid(d []byte) bool {
	sum := 0
	for i := len(d) - 2; i >= 0; i-- {
		w := 1
		if (len(d)-2-i)%2 == 0 {
			w = 3
		}
		sum += int(d[i]-'0') * w
	}
	return (10-sum%10)%10 == int(d[len(d)-1]-'0')
}

// mod11Valid checks ISBN-10 (weights 10..1) and ISSN (weights 8..1) check characters, `X` = 10.
func mod11Valid(d []byte) bool {
	sum := 0
	for i, c := range d {
		v := int(c - '0')
		if c == 'X' {
			v = 10
		}
		sum += v * (len(d) - i)
	}
	return sum%11 == 0
}

// luhnValid checks the Luhn checksum (double every second digit from the right).
func luhnValid(d []byte) bool {
	sum := 0
	for i := len(d) - 1; i >= 0; i-- {
		v := int(d[i] - '0')
		if (len(d)-1-i)%2 == 1 {
			v *= 2
			if v > 9 {
				v -= 9
			}
		}
		sum += v
	}
	return sum%10 == 0
}
