package dsl

import (
	"encoding/json"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ── Stage 2.1: Prefilter Probes, Negative-Shell Guards & JSON Error Guards ───────────────

// CheckRequireAnyProbe runs a 64 KiB ASCII-lowercase substring prefilter in O(n) time.
func CheckRequireAnyProbe(rawBody string, needles []string) bool {
	if len(needles) == 0 {
		return true
	}
	probe := rawBody
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	low := asciiLowerString(probe)
	for _, nd := range needles {
		if nd != "" && strings.Contains(low, asciiLowerString(nd)) {
			return true
		}
	}
	return false
}

var (
	negativeURLSegments = map[string]bool{
		"404":            true,
		"403":            true,
		"410":            true,
		"500":            true,
		"error":          true,
		"errors":         true,
		"not-found":      true,
		"not_found":      true,
		"notfound":       true,
		"page-not-found": true,
		"pagenotfound":   true,
		"maintenance":    true,
		"unavailable":    true,
		"login":          true,
		"signin":         true,
		"sign-in":        true,
		"sso":            true,
		"auth":           true,
	}

	universalGenericShellTitles = map[string]bool{
		"loading":                    true,
		"loading...":                 true,
		"loading..":                  true,
		"loading.":                   true,
		"please wait":                true,
		"please wait...":             true,
		"redirecting":                true,
		"redirecting...":             true,
		"just a moment":              true,
		"just a moment...":           true,
		"attention required":         true,
		"security checkpoint":        true,
		"vercel security checkpoint": true,
		"home":                       true,
		"welcome":                    true,
		"search":                     true,
		"index":                      true,
		"untitled":                   true,
		"sign in":                    true,
		"log in":                     true,
		"login":                      true,
		"authentication required":    true,
		"error":                      true,
		"error page":                 true,
		"server error":               true,
		"internal server error":      true,
		"application error":          true,
		"system error":               true,
		"unexpected error":           true,
		"access denied":              true,
		"forbidden":                  true,
		"unauthorized":               true,
	}

	navigationHeadings = map[string]bool{"home": true, "index": true, "menu": true, "navigation": true, "search": true, "welcome": true}

	universalNegativeTitlePhrases = []string{
		"page not found",
		"404 not found",
		"error 404",
		"404 error",
		"403 forbidden",
		"403 error",
		"410 gone",
		"429 too many requests",
		"500 internal server error",
		"502 bad gateway",
		"503 service",
		"service unavailable",
		"temporarily unavailable",
		"scheduled maintenance",
		"site maintenance",
		"under maintenance",
		"down for maintenance",
		"we couldn't find that page",
		"we could not find that page",
		"could not be satisfied",
		"request rejected",
		"request blocked",
		"access denied",
		"just a moment",
		"attention required",
		"security checkpoint",
	}
)

func checkNegativeHTMLShell(rawHTML, rawURL string, genericTitles, extraNotFound, pathExemptions []string, allowMountShell bool) bool {
	trimmed := strings.TrimSpace(rawHTML)
	if trimmed == "" {
		return true
	}

	if rawURL != "" && isNegativeSoftErrorURL(rawURL, pathExemptions) {
		return true
	}

	head := rawHTML
	if len(head) > 128*1024 {
		head = head[:128*1024]
	}

	rawTitle, _ := findElementInnerLinear(head, "title", nil, 0)
	title := asciiLowerString(strings.TrimSpace(stripTagsInlineLinear(rawTitle)))
	rawH1, _ := findElementInnerLinear(head, "h1", nil, 0)
	h1 := asciiLowerString(strings.TrimSpace(stripTagsInlineLinear(rawH1)))

	// A real page can open with a "Search" overlay heading or a plain "Menu" heading, so these words in the first <h1>
	// count only when the page has no usable title.
	if title != "" && navigationHeadings[h1] && !isNegativeTitleOrHeading(title, genericTitles, extraNotFound) {
		h1 = ""
	}

	// Server-rendered apps such as Jira Data Center sometimes keep a placeholder <title>Loading...</title> in <head>
	// even when the issue body and a substantive <h1> (or <h2>, as on Jira Data Center's #summary-val) are already
	// present in the HTML. Treat a loading placeholder title as negative only when the page lacks a real non-negative
	// heading.
	isLoadingPlaceholderTitle := title == "loading" || title == "loading." || title == "loading.." || title == "loading..."
	hasSubstantiveHeading := h1 != "" && !navigationHeadings[h1] && !isNegativeTitleOrHeading(h1, genericTitles, extraNotFound)
	if isLoadingPlaceholderTitle && !hasSubstantiveHeading {
		rawH2, _ := findElementInnerLinear(head, "h2", nil, 0)
		h2 := asciiLowerString(strings.TrimSpace(stripTagsInlineLinear(rawH2)))
		hasSubstantiveHeading = h2 != "" && !navigationHeadings[h2] && !isNegativeTitleOrHeading(h2, genericTitles, extraNotFound)
	}
	if title != "" && !(isLoadingPlaceholderTitle && hasSubstantiveHeading) && isNegativeTitleOrHeading(title, genericTitles, extraNotFound) {
		return true
	}
	// An adapter's generic titles are often its site's own name, which is also the first <h1> of good pages. They count
	// in the heading only when there is no title to go by.
	headingGenericTitles := genericTitles
	if title != "" {
		headingGenericTitles = nil
	}
	if h1 != "" && isNegativeTitleOrHeading(h1, headingGenericTitles, extraNotFound) {
		return true
	}

	// Check unhydrated empty CSR mount shell (`<div id="root"></div>` / `<div id="app"></div>` with no body text or hydration JSON).
	if !allowMountShell && len(trimmed) < 16384 && indexFoldASCII(head, "__next_data__") < 0 && indexFoldASCII(head, "application/ld+json") < 0 {
		if hasEmptyCSRMountShell(head) {
			return true
		}
	}

	return false
}

// ValidateAllowMountShell holds the compile-time rule of `guard.allowMountShell`. It returns "" when the guard is valid.
func ValidateAllowMountShell(g *GuardSpec) string {
	if g != nil && g.AllowMountShell && (!g.RejectNegativeShell || len(g.RequireVars) == 0) {
		return "guard.allowMountShell needs rejectNegativeShell and requireVars"
	}
	return ""
}

// ValidateReplaceLinks holds the compile-time rule of `emit.replaceLinks`. It returns "" when the spec is valid.
func ValidateReplaceLinks(spec Spec) string {
	if spec.Emit.ReplaceLinks && spec.Source.Kind != "" && spec.Source.Kind != "html" && spec.Source.Kind != "hydration" {
		return "emit.replaceLinks needs source.kind html or hydration"
	}
	return ""
}

func isNegativeSoftErrorURL(rawURL string, exemptions []string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	lowPath := asciiLowerString(u.Path)
	for _, ex := range exemptions {
		if ex != "" && strings.HasPrefix(lowPath, asciiLowerString(ex)) {
			return false
		}
	}
	for _, seg := range strings.Split(strings.Trim(lowPath, "/"), "/") {
		if negativeURLSegments[seg] {
			return true
		}
	}
	rawQuery := asciiLowerString(u.RawQuery)
	if strings.Contains(rawQuery, "returnurl=") || strings.Contains(rawQuery, "redirect_to=%2flogin") {
		return true
	}
	return false
}

func isNegativeTitleOrHeading(lowTitle string, genericTitles, extraNotFound []string) bool {
	if universalGenericShellTitles[lowTitle] {
		return true
	}
	if lowTitle == "404" || lowTitle == "403" || lowTitle == "410" || lowTitle == "429" ||
		lowTitle == "500" || lowTitle == "502" || lowTitle == "503" || lowTitle == "not found" {
		return true
	}
	for _, gt := range genericTitles {
		cleanGT := asciiLowerString(strings.TrimSpace(gt))
		if cleanGT != "" && lowTitle == cleanGT {
			return true
		}
	}
	for _, phrase := range universalNegativeTitlePhrases {
		if strings.Contains(lowTitle, phrase) {
			return true
		}
	}
	for _, nf := range extraNotFound {
		cleanNF := asciiLowerString(strings.TrimSpace(nf))
		if containsWholeWords(lowTitle, cleanNF) {
			return true
		}
	}
	// Prefix/suffix status separators like `404 | Brand`, `Not Found - Brand`, `Brand | Error`.
	for _, sep := range []string{" | ", " - ", " – ", " — ", ": "} {
		if idx := strings.Index(lowTitle, sep); idx > 0 {
			left := strings.TrimSpace(lowTitle[:idx])
			if left == "404" || left == "403" || left == "410" || left == "429" || left == "500" ||
				left == "not found" || left == "error" || left == "access denied" || left == "forbidden" {
				return true
			}
		}
		if idx := strings.LastIndex(lowTitle, sep); idx >= 0 {
			right := strings.TrimSpace(lowTitle[idx+len(sep):])
			if right == "404" || right == "not found" || right == "error" || right == "access denied" {
				return true
			}
		}
	}
	return false
}

// containsWholeWords reports whether phrase occurs in s without a letter, digit or underscore directly beside it, so
// the status "406" does not match the part number "4065". Both arguments must be lowercase.
func containsWholeWords(s, phrase string) bool {
	if phrase == "" {
		return false
	}
	isWord := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
	}
	for start := 0; ; {
		idx := strings.Index(s[start:], phrase)
		if idx < 0 {
			return false
		}
		from := start + idx
		to := from + len(phrase)
		leftOK := from == 0 || !isWord(phrase[0]) || !isWord(s[from-1])
		rightOK := to == len(s) || !isWord(phrase[len(phrase)-1]) || !isWord(s[to])
		if leftOK && rightOK {
			return true
		}
		start = from + 1
	}
}

func hasEmptyCSRMountShell(head string) bool {
	_, bodyInner, _, _, ok := findLinearXMLElement(head, "body", 0)
	if !ok {
		return false
	}
	cleanBody := stripScriptsStylesNoscriptLinear(bodyInner)
	if strings.TrimSpace(stripTagsInlineLinear(cleanBody)) != "" {
		return false
	}
	lowBody := asciiLowerString(cleanBody)
	return strings.Contains(lowBody, `id="root"`) ||
		strings.Contains(lowBody, `id='root'`) ||
		strings.Contains(lowBody, `id="app"`) ||
		strings.Contains(lowBody, `id='app'`) ||
		strings.Contains(lowBody, `id="__next"`) ||
		strings.Contains(lowBody, `id="__nuxt"`) ||
		strings.Contains(lowBody, `<app-root`)
}

// CheckNegativeJSONError detects standard REST/GraphQL JSON error envelopes (`status >= 400`,
// `success == false`, `ok == false`, or non-empty `error`/`errors`/`fault`/`exception` without payload data).
func CheckNegativeJSONError(rootObj map[string]any) bool {
	if len(rootObj) == 0 {
		return true
	}
	for _, statusKey := range []string{"status", "statusCode", "status_code", "httpStatus", "code", "error_code"} {
		if v, exists := rootObj[statusKey]; exists {
			if num, ok := ValueToFloat(v); ok && num >= 400 && num < 600 {
				return true
			}
		}
	}
	if b, isB := rootObj["success"].(bool); isB && !b {
		return true
	}
	if b, isB := rootObj["ok"].(bool); isB && !b {
		return true
	}

	hasErrorField := false
	for _, errKey := range []string{"error", "errors", "fault", "exception", "error_message", "errorMessage", "Error Message"} {
		v, exists := rootObj[errKey]
		if !exists || v == nil {
			continue
		}
		switch tv := v.(type) {
		case bool:
			if tv {
				hasErrorField = true
			}
		case string:
			if strings.TrimSpace(tv) != "" {
				hasErrorField = true
			}
		case []any:
			if len(tv) > 0 {
				hasErrorField = true
			}
		case map[string]any:
			if len(tv) > 0 {
				hasErrorField = true
			}
		default:
			if IsTruthy(tv) {
				hasErrorField = true
			}
		}
	}
	if !hasErrorField {
		return false
	}

	// If primary payload data is also present (e.g. partial GraphQL `data` object), do not reject solely on `errors`.
	for _, dataKey := range []string{"data", "result", "results", "items", "rows", "records", "title", "name", "article", "product"} {
		v, exists := rootObj[dataKey]
		if !exists || v == nil {
			continue
		}
		switch tv := v.(type) {
		case map[string]any:
			if len(tv) > 0 {
				return false
			}
		case []any:
			if len(tv) > 0 {
				return false
			}
		default:
			if IsTruthy(tv) {
				return false
			}
		}
	}
	return true
}

func evalPreParseGuard(input Input, g *GuardSpec, sourceKind string, vc *variantEvalCache) bool {
	if g == nil {
		return true
	}
	if len(g.RequireAnyProbe) > 0 {
		if vc != nil {
			low := vc.getLowerProbe64K()
			matched := false
			for _, nd := range g.RequireAnyProbe {
				if nd != "" && strings.Contains(low, asciiLowerString(nd)) {
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
		} else if !CheckRequireAnyProbe(input.Body, g.RequireAnyProbe) {
			return false
		}
	}
	if g.RejectWAFProbe {
		var low string
		if vc != nil {
			low = vc.getLowerProbe64K()
		} else {
			probe := input.Body
			if len(probe) > 65536 {
				probe = probe[:65536]
			}
			low = asciiLowerString(probe)
		}
		if CheckWAFProbeOpts(low, g.GateChallengePlatform) {
			return false
		}
	}
	if len(g.RejectAnyProbe) > 0 {
		var low string
		if vc != nil {
			low = vc.getLowerProbe64K()
		} else {
			probe := input.Body
			if len(probe) > 65536 {
				probe = probe[:65536]
			}
			low = asciiLowerString(probe)
		}
		for _, nd := range g.RejectAnyProbe {
			if nd != "" && strings.Contains(low, asciiLowerString(nd)) {
				return false
			}
		}
	}
	if len(g.RejectShellProbe) > 0 {
		var low string
		if vc != nil {
			low = vc.getLowerProbe64K()
		} else {
			probe := input.Body
			if len(probe) > 65536 {
				probe = probe[:65536]
			}
			low = asciiLowerString(probe)
		}
		if CheckRejectShellProbe(low, g.RejectShellProbe) {
			return false
		}
	}
	if len(g.RejectSmallPage) > 0 && len(input.Body) < MaxSmallPageBytes {
		var low string
		if vc != nil {
			low = vc.getLowerProbe64K()
		} else {
			low = asciiLowerString(input.Body)
		}
		if CheckRejectSmallPage(low, len(input.Body), g.RejectSmallPage) {
			return false
		}
	}
	if g.RejectNegativeShell && (sourceKind == "html" || sourceKind == "hydration" || isLikelyHTMLSoft404(input.Body)) {
		if checkNegativeHTMLShell(input.Body, input.URL, g.GenericTitles, g.ExtraNotFoundSubstrings, g.PathExemptions, g.AllowMountShell) {
			return false
		}
	}
	return true
}

func evalPostParseGuard(rootObj map[string]any, g *GuardSpec) bool {
	if g == nil {
		return true
	}
	if g.RejectJSONError && CheckNegativeJSONError(rootObj) {
		return false
	}
	if g.RejectStrictJSONError && CheckStrictJSONError(rootObj) {
		return false
	}
	if g.RejectIfFieldTruthy != "" && IsTruthy(GetByDotPath(rootObj, g.RejectIfFieldTruthy)) {
		return false
	}
	for _, rf := range g.RejectIfAnyFieldTruthy {
		if rf != "" && IsTruthy(GetByDotPath(rootObj, rf)) {
			return false
		}
	}
	if g.RequireFieldEquals != nil {
		if ScalarToString(GetByDotPath(rootObj, g.RequireFieldEquals.Path)) != g.RequireFieldEquals.Value {
			return false
		}
	}
	if g.RequireArrayItemField != nil {
		arr, isArr := GetByDotPath(rootObj, g.RequireArrayItemField.ArrayPath).([]any)
		if !isArr {
			return false
		}
		if len(arr) > 0 {
			firstObj, okO := arr[0].(map[string]any)
			if !okO || !IsTruthy(GetByDotPath(firstObj, g.RequireArrayItemField.Field)) {
				return false
			}
		}
	}
	for _, reqField := range g.RequireFields {
		v := GetByDotPath(rootObj, reqField)
		switch tv := v.(type) {
		case string:
			if tv == "" {
				return false
			}
		case json.Number, float64, int, int64:
		default:
			return false
		}
	}
	if len(g.RequireAnyFields) > 0 {
		anyOK := false
		for _, f := range g.RequireAnyFields {
			v := GetByDotPath(rootObj, f)
			if arr, isA := v.([]any); isA {
				if len(arr) > 0 {
					anyOK = true
					break
				}
			} else if IsTruthy(v) {
				anyOK = true
				break
			}
		}
		if !anyOK {
			return false
		}
	}
	var root any
	if rootObj != nil {
		root = rootObj
	}
	for _, c := range g.RejectWhen {
		if evalConditionAny(c, root, root, nil, 0) {
			return false
		}
	}
	for _, c := range g.RequireWhen {
		if !evalConditionAny(c, root, root, nil, 0) {
			return false
		}
	}
	return true
}

// ── Stage 2.2: Embedded JSON in String (`parseJson`, <= 256 KiB, depth <= 16, keys <= 4,096) ────

// ParseEmbeddedJSON decodes JSON stored inside a scalar string with strict byte, depth, and key caps.
// Malformed or over-budget JSON returns `nil` cleanly without error panics.
func ParseEmbeddedJSON(raw string, maxBytes, maxDepth int) any {
	if maxBytes <= 0 || maxBytes > MaxParseJSONBytes {
		maxBytes = MaxParseJSONBytes
	}
	if maxDepth <= 0 || maxDepth > MaxParseJSONDepth {
		maxDepth = MaxParseJSONDepth
	}
	// Fast O(1) length reject before string scanning or []byte conversion on oversized blobs.
	if len(raw) == 0 || len(raw) > maxBytes+64 {
		if len(raw) == 0 {
			return nil
		}
		trimmed := strings.TrimSpace(raw)
		if len(trimmed) == 0 || len(trimmed) > maxBytes {
			return nil
		}
		raw = trimmed
	} else {
		raw = strings.TrimSpace(raw)
		if raw == "" || len(raw) > maxBytes {
			return nil
		}
	}
	val, ok := decodeBoundedJSONWithArrayCap([]byte(raw), maxBytes, maxDepth, MaxParseJSONKeys, 0)
	if !ok {
		return nil
	}
	return val
}

// ── Stage 2.3: Zero-Regex Scalar Text Ops (`maxOutputBytes <= 64 KiB`, max 16 steps) ────────────

func trimIncompleteTrailingUTF8(s string) string {
	n := len(s)
	if n == 0 || s[n-1] < 0x80 {
		return s
	}
	if utf8.ValidString(s) {
		return s
	}
	start := n - 1
	for start > 0 && n-start < 4 && (s[start]&0xC0) == 0x80 {
		start--
	}
	if !utf8.ValidString(s[start:]) {
		return s[:start]
	}
	return s
}

func capScalarOutput(s string) string {
	if len(s) <= MaxScalarOutputBytes {
		return trimIncompleteTrailingUTF8(s)
	}
	cut := MaxScalarOutputBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return trimIncompleteTrailingUTF8(s[:cut])
}

// SplitLinear splits `s` by `sep` in O(n) with zero regular expressions, capped at `limit` parts (`<= 2000`).
func SplitLinear(s, sep string, limit int) []any {
	if s == "" {
		return []any{}
	}
	maxParts := limit
	if maxParts <= 0 || maxParts > MaxCollectionItems {
		maxParts = MaxCollectionItems
	}
	var parts []string
	if sep == "" {
		parts = strings.Fields(s)
		if len(parts) > maxParts {
			parts = parts[:maxParts]
		}
	} else if limit > 0 {
		parts = strings.SplitN(s, sep, maxParts)
	} else {
		parts = strings.SplitN(s, sep, maxParts+1)
		if len(parts) > maxParts {
			parts = parts[:maxParts]
		}
	}
	out := make([]any, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" || sep != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// ReplaceLiteralBounded performs a zero-regex literal replacement while capping output at `MaxScalarOutputBytes` (`64 KiB`)
// so pathological expansion (`From: "a"`, `To: 1000*"b"`) cannot blow up memory.
func ReplaceLiteralBounded(s, from, to string) string {
	if s == "" || from == "" || !strings.Contains(s, from) {
		return capScalarOutput(s)
	}
	var sb strings.Builder
	sb.Grow(minInt(len(s), MaxScalarOutputBytes))
	fromLen := len(from)
	pos := 0
	for pos <= len(s)-fromLen {
		rel := strings.Index(s[pos:], from)
		if rel < 0 {
			break
		}
		chunk := s[pos : pos+rel]
		if sb.Len()+len(chunk) >= MaxScalarOutputBytes {
			sb.WriteString(chunk[:MaxScalarOutputBytes-sb.Len()])
			return capScalarOutput(sb.String())
		}
		sb.WriteString(chunk)
		if sb.Len()+len(to) >= MaxScalarOutputBytes {
			sb.WriteString(to[:MaxScalarOutputBytes-sb.Len()])
			return capScalarOutput(sb.String())
		}
		sb.WriteString(to)
		pos += rel + fromLen
	}
	if pos < len(s) && sb.Len() < MaxScalarOutputBytes {
		rem := s[pos:]
		if sb.Len()+len(rem) > MaxScalarOutputBytes {
			rem = rem[:MaxScalarOutputBytes-sb.Len()]
		}
		sb.WriteString(rem)
	}
	return capScalarOutput(sb.String())
}

// TrimPrefixOp strips `prefix` (optionally case-insensitively) on UTF-8 rune boundaries.
func TrimPrefixOp(s, prefix string, ignoreCase bool) string {
	if prefix == "" {
		return s
	}
	if !ignoreCase {
		return strings.TrimPrefix(s, prefix)
	}
	if !utf8.ValidString(s) || !utf8.ValidString(prefix) {
		return s
	}
	pos := 0
	for _, pr := range prefix {
		if pos >= len(s) {
			return s
		}
		sr, w := utf8.DecodeRuneInString(s[pos:])
		if !strings.EqualFold(string(sr), string(pr)) {
			return s
		}
		pos += w
	}
	return s[pos:]
}

// TrimSuffixOp strips `suffix` (optionally case-insensitively) on UTF-8 rune boundaries.
func TrimSuffixOp(s, suffix string, ignoreCase bool) string {
	if suffix == "" {
		return s
	}
	if !ignoreCase {
		return strings.TrimSuffix(s, suffix)
	}
	if !utf8.ValidString(s) || !utf8.ValidString(suffix) {
		return s
	}
	sPos := len(s)
	suPos := len(suffix)
	for suPos > 0 {
		if sPos <= 0 {
			return s
		}
		pr, pw := utf8.DecodeLastRuneInString(suffix[:suPos])
		sr, sw := utf8.DecodeLastRuneInString(s[:sPos])
		if !strings.EqualFold(string(sr), string(pr)) {
			return s
		}
		suPos -= pw
		sPos -= sw
	}
	return s[:sPos]
}

// trimTruncatedToWordBoundary trims a truncated prefix back to the last ASCII word boundary within the backtrack
// window so prose cuts do not end mid-word.
func trimTruncatedToWordBoundary(prefix string, maxChars int) string {
	trimmed := strings.TrimRight(prefix, " \t\n")
	if maxChars < 24 || trimmed == "" {
		return trimmed
	}
	backtrack := min(16, maxChars/5)
	minIdx := max(1, len(trimmed)-backtrack)
	for i := len(trimmed) - 1; i >= minIdx; i-- {
		if trimmed[i] == ' ' || trimmed[i] == '\t' || trimmed[i] == '\n' {
			return strings.TrimRight(trimmed[:i], " \t\n")
		}
	}
	return trimmed
}

// TruncateProseUTF16WordEllipsis caps `s` at `maxUnits` UTF-16 code units, snapping back to a word boundary when
// `maxUnits >= 24` and appending "…" whenever characters were dropped.
func TruncateProseUTF16WordEllipsis(s string, maxUnits int) string {
	if maxUnits <= 0 || s == "" {
		return s
	}
	sliced := sliceUTF16UnitsMax(s, maxUnits)
	if len(sliced) == len(s) {
		return s
	}
	if maxUnits < 2 {
		return strings.TrimSpace(sliced)
	}
	cut := sliceUTF16UnitsMax(s, maxUnits-1)
	if maxUnits >= 24 && len(cut) > 0 && len(cut) < len(s) &&
		cut[len(cut)-1] != ' ' && cut[len(cut)-1] != '\t' && cut[len(cut)-1] != '\n' &&
		s[len(cut)] != ' ' && s[len(cut)] != '\t' && s[len(cut)] != '\n' {
		btMax := maxUnits - 1
		if maxUnits == 24 {
			btMax = 24
		}
		cut = trimTruncatedToWordBoundary(cut, btMax)
	}
	cut = strings.TrimSpace(cut)
	if cut == "" {
		return strings.TrimSpace(sliced)
	}
	return cut + "…"
}

// TruncateRunesUTF8 truncates `s` to at most `maxChars` UTF-8 runes, appending `ellipsis` when truncated.
func TruncateRunesUTF8(s string, maxChars int, ellipsis string) string {
	if maxChars <= 0 || s == "" {
		return s
	}
	count := 0
	for byteIdx := range s {
		if count == maxChars {
			cut := s[:byteIdx]
			if ellipsis != "" && len(cut) > 0 && byteIdx < len(s) &&
				cut[len(cut)-1] != ' ' && cut[len(cut)-1] != '\t' && cut[len(cut)-1] != '\n' &&
				s[byteIdx] != ' ' && s[byteIdx] != '\t' && s[byteIdx] != '\n' {
				cut = trimTruncatedToWordBoundary(cut, maxChars)
			} else {
				cut = strings.TrimRight(cut, " \t\n")
			}
			return cut + ellipsis
		}
		count++
	}
	return s
}

// sliceUTF16UnitsMax matches `sliceRunesMax` in `declarative.go` (UTF-16 code unit count for exact JS/v1 parity).
func sliceUTF16UnitsMax(s string, maxUnits int) string {
	if maxUnits <= 0 || len(s) <= maxUnits {
		return s
	}
	units := 0
	for byteIdx := 0; byteIdx < len(s); {
		r, width := utf8.DecodeRuneInString(s[byteIdx:])
		uLen := 1
		if r > 0xFFFF {
			uLen = 2
		}
		if units+uLen > maxUnits {
			return s[:byteIdx]
		}
		units += uLen
		byteIdx += width
	}
	return s
}

// FormatCase transforms `s` to `"lower"`, `"upper"`, or `"title"` without regular expressions.
func FormatCase(s, mode string) string {
	switch mode {
	case "lower":
		return capScalarOutput(strings.ToLower(s))
	case "upper":
		return capScalarOutput(strings.ToUpper(s))
	case "title":
		return capScalarOutput(titleCaseWordsLinear(s))
	default:
		return capScalarOutput(s)
	}
}

func titleCaseWordsLinear(s string) string {
	if s == "" {
		return ""
	}
	var sb strings.Builder
	sb.Grow(len(s))
	startOfWord := true
	for _, r := range s {
		if unicode.IsSpace(r) || r == '-' || r == '/' || r == '(' || r == '[' {
			sb.WriteRune(r)
			startOfWord = true
			continue
		}
		if startOfWord {
			sb.WriteRune(unicode.ToTitle(r))
			startOfWord = false
		} else {
			sb.WriteRune(unicode.ToLower(r))
		}
	}
	return sb.String()
}

// SlugToTitle converts URL/identifier slugs (`"e-bike-battery-guide_v2"` -> `"E Bike Battery Guide V2"`)
// in a single linear pass with zero regular expressions.
func SlugToTitle(s string) string {
	if s == "" {
		return ""
	}
	var sb strings.Builder
	sb.Grow(len(s))
	inSep := true
	hasContent := false
	for _, r := range s {
		if r == '-' || r == '_' || r == '+' || unicode.IsSpace(r) {
			inSep = true
			continue
		}
		if inSep {
			if hasContent {
				sb.WriteByte(' ')
			}
			sb.WriteRune(unicode.ToTitle(r))
			inSep = false
			hasContent = true
		} else {
			sb.WriteRune(unicode.ToLower(r))
		}
	}
	return capScalarOutput(sb.String())
}

func stripLeadingYAMLFrontmatter(s string) string {
	norm := strings.ReplaceAll(s, "\r\n", "\n")
	if !strings.HasPrefix(norm, "---") {
		return s
	}
	searchCap := len(norm)
	if searchCap > 1510 {
		searchCap = 1510
	}
	window := norm[:searchCap]
	closeIdx := strings.Index(window[3:], "\n---")
	if closeIdx < 0 {
		return s
	}
	afterDash := 3 + closeIdx + 4
	if afterDash >= len(norm) || norm[afterDash] != '\n' {
		return s
	}
	for afterDash < len(norm) && norm[afterDash] == '\n' {
		afterDash++
	}
	return norm[afterDash:]
}

func stripLeadingMarkdownH1(md string) string {
	norm := strings.ReplaceAll(md, "\r\n", "\n")
	if !strings.HasPrefix(norm, "# ") {
		return md
	}
	nl := strings.IndexByte(norm, '\n')
	if nl < 0 {
		return md
	}
	trimmed := strings.TrimSpace(norm[nl+1:])
	if trimmed == "" {
		return md
	}
	return trimmed
}

func demoteLeadingMarkdownH1(md string) string {
	norm := strings.TrimSpace(strings.ReplaceAll(md, "\r\n", "\n"))
	if strings.HasPrefix(norm, "# ") {
		return "## " + norm[2:]
	}
	return md
}

func parseFenceMarker(line string) (char byte, count int) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return 0, 0
	}
	ch := line[i]
	n := 0
	for i < len(line) && line[i] == ch {
		n++
		i++
	}
	if n < 3 {
		return 0, 0
	}
	return ch, n
}

func isFenceCloseLine(line string, openChar byte, openLen int) bool {
	ch, n := parseFenceMarker(line)
	if ch != openChar || n < openLen {
		return false
	}
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	i += n
	for i < len(line) {
		if line[i] != ' ' && line[i] != '\t' && line[i] != '\r' {
			return false
		}
		i++
	}
	return true
}

func parseATXHeadingLevel(line string) int {
	if len(line) == 0 || line[0] != '#' {
		return 0
	}
	lvl := 0
	for lvl < len(line) && lvl < 6 && line[lvl] == '#' {
		lvl++
	}
	if lvl < len(line) && line[lvl] != ' ' && line[lvl] != '\t' && line[lvl] != '\r' {
		return 0
	}
	return lvl
}

// demoteMarkdownHeadingsToH3 shifts ATX headings outside fenced code blocks down so the highest heading becomes H3
// (capped at H6), keeping README sections properly nested beneath a generated "## README" section heading.
func demoteMarkdownHeadingsToH3(md string) string {
	norm := strings.ReplaceAll(md, "\r\n", "\n")
	lines := strings.Split(norm, "\n")

	var fenceChar byte
	fenceLen := 0
	minLevel := 0
	for _, line := range lines {
		if fenceChar != 0 {
			if isFenceCloseLine(line, fenceChar, fenceLen) {
				fenceChar, fenceLen = 0, 0
			}
			continue
		}
		if ch, n := parseFenceMarker(line); ch != 0 {
			fenceChar, fenceLen = ch, n
			continue
		}
		if lvl := parseATXHeadingLevel(line); lvl > 0 && (minLevel == 0 || lvl < minLevel) {
			minLevel = lvl
		}
	}
	if minLevel == 0 || minLevel >= 3 {
		return md
	}

	shift := 3 - minLevel
	fenceChar, fenceLen = 0, 0
	for i, line := range lines {
		if fenceChar != 0 {
			if isFenceCloseLine(line, fenceChar, fenceLen) {
				fenceChar, fenceLen = 0, 0
			}
			continue
		}
		if ch, n := parseFenceMarker(line); ch != 0 {
			fenceChar, fenceLen = ch, n
			continue
		}
		if lvl := parseATXHeadingLevel(line); lvl > 0 {
			newLvl := min(6, lvl+shift)
			lines[i] = strings.Repeat("#", newLvl) + line[lvl:]
		}
	}
	return strings.Join(lines, "\n")
}

// ── Stage 2.4: Logic, Lookup & Condition Evaluation ─────────────────────────────────────

// EvalCondition evaluates a typed comparison predicate on `target` (or `activeObj[cond.Field]` / `varLookup(cond.Var)`),
// including `all` / `any` groups and `not`.
func EvalCondition(cond ConditionSpec, currentVal any, activeObj map[string]any, varLookup func(string) string) bool {
	var obj any
	if activeObj != nil {
		obj = activeObj
	}
	return evalConditionAny(cond, currentVal, obj, varLookup, 0)
}

// evalConditionLeaf evaluates one comparison. `obj` may be any parsed JSON value (object or array root).
func evalConditionLeaf(cond ConditionSpec, currentVal any, obj any, varLookup func(string) string) bool {
	target := currentVal
	if cond.Var != "" && varLookup != nil {
		target = varLookup(cond.Var)
	} else if cond.Field != "" && obj != nil {
		target = GetByDotPath(obj, cond.Field)
		if target == nil && cond.CaseInsensitive {
			// The exact path missed; retry with case-insensitive object keys.
			target = GetByDotPathFold(obj, cond.Field)
		}
	}
	if len(cond.FieldTypes) > 0 && (cond.Field == "" || cond.Var != "" || !jsonTypeListed(target, cond.FieldTypes)) {
		// `fieldTypes`: a value of an unlisted JSON type fails the leaf.
		return false
	}

	strVal := ScalarToString(target)
	cmpStr := strVal
	wantStr := cond.Value
	if cond.ValueVar != "" {
		// Without a var scope there is no right-hand side, so the leaf never matches (main's contract).
		if varLookup == nil {
			return false
		}
		wantStr = varLookup(cond.ValueVar)
	}
	if cond.Op == "matches" {
		return conditionRegexMatch(cond.Value, cond.IgnoreCase, strVal)
	}
	if cond.Op == "prerelease" {
		// A parseable version with a pre-release tag; values that do not parse are false.
		return IsPrereleaseVersion(strVal)
	}
	if cond.Op == "lenEq" || cond.Op == "lenGte" || cond.Op == "lenLte" {
		rhs, ok := conditionNumRHS(cond, wantStr)
		if !ok {
			return false
		}
		n := float64(conditionLen(target))
		switch cond.Op {
		case "lenEq":
			return n == rhs
		case "lenGte":
			return n >= rhs
		default:
			return n <= rhs
		}
	}
	if cond.IgnoreCase {
		cmpStr = strings.ToLower(cmpStr)
		wantStr = strings.ToLower(wantStr)
	}

	switch cond.Op {
	case "exists":
		if target == nil {
			return false
		}
		if s, isS := target.(string); isS {
			return strings.TrimSpace(s) != ""
		}
		if arr, isA := target.([]any); isA {
			return len(arr) > 0
		}
		if m, isM := target.(map[string]any); isM {
			return len(m) > 0
		}
		return true

	case "truthy":
		if s, isS := target.(string); isS {
			return strings.TrimSpace(s) != ""
		}
		return IsTruthy(target)

	case "equals", "eq", "":
		return cmpStr == wantStr

	case "notEquals", "neq":
		return cmpStr != wantStr

	case "in":
		for _, candidate := range cond.Values {
			c := candidate
			if cond.IgnoreCase {
				c = strings.ToLower(c)
			}
			if cmpStr == c {
				return true
			}
		}
		return false

	case "notIn":
		for _, candidate := range cond.Values {
			c := candidate
			if cond.IgnoreCase {
				c = strings.ToLower(c)
			}
			if cmpStr == c {
				return false
			}
		}
		return true

	case "contains":
		if arr, isA := target.([]any); isA {
			for _, el := range arr {
				es := ScalarToString(el)
				if cond.IgnoreCase {
					es = strings.ToLower(es)
				}
				if strings.Contains(es, wantStr) {
					return true
				}
			}
			return false
		}
		return wantStr != "" && strings.Contains(cmpStr, wantStr)

	case "prefix":
		return wantStr != "" && strings.HasPrefix(cmpStr, wantStr)

	case "notPrefix":
		return wantStr == "" || !strings.HasPrefix(cmpStr, wantStr)

	case "suffix":
		return wantStr != "" && strings.HasSuffix(cmpStr, wantStr)

	case "notSuffix":
		return wantStr == "" || !strings.HasSuffix(cmpStr, wantStr)

	case "gt", "gte", "lt", "lte":
		lhs, okL := ValueToFloat(target)
		if !okL {
			return false
		}
		rhs, okR := conditionNumRHS(cond, cond.Value)
		if cond.ValueVar != "" && varLookup != nil {
			rhs, okR = conditionNumRHS(ConditionSpec{}, varLookup(cond.ValueVar))
		}
		if !okR {
			return false
		}
		switch cond.Op {
		case "gt":
			return lhs > rhs
		case "gte":
			return lhs >= rhs
		case "lt":
			return lhs < rhs
		case "lte":
			return lhs <= rhs
		}
	}
	return false
}

// EvalLookup maps `rawKey` through a bounded lookup table (`<= MaxLookupEntries = 256` entries).
func EvalLookup(rawKey string, table map[string]string, fallback string, ignoreCase bool) string {
	if len(table) == 0 {
		return fallback
	}
	key := strings.TrimSpace(rawKey)
	if !ignoreCase && len(table) <= MaxLookupEntries {
		if mapped, ok := table[key]; ok {
			return capScalarOutput(mapped)
		}
		return capScalarOutput(fallback)
	}
	// Bounded deterministic scan when table exceeds cap or ignoreCase is enabled.
	keys := sortedMapKeys(table)
	if len(keys) > MaxLookupEntries {
		keys = keys[:MaxLookupEntries]
	}
	for _, k := range keys {
		if (!ignoreCase && k == key) || (ignoreCase && strings.EqualFold(k, key)) {
			return capScalarOutput(table[k])
		}
	}
	return capScalarOutput(fallback)
}
