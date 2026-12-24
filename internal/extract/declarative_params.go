// Declarative route parameter charset and query validators, URL component encoding,
// and safe Markdown template expansion.
package extract

import (
	"net/url"
	"strings"
)

func applyParamTransform(val, transform string) string {
	switch transform {
	case "lower":
		return strings.ToLower(val)
	case "upper":
		return strings.ToUpper(val)
	case "pad10_zero":
		trimmed := strings.TrimSpace(val)
		if len(trimmed) < 10 {
			return strings.Repeat("0", 10-len(trimmed)) + trimmed
		}
		return trimmed
	case "strip_leading_zeros":
		stripped := strings.TrimLeft(strings.TrimSpace(val), "0")
		if stripped == "" {
			return "0"
		}
		return stripped
	case "leading_digits":
		i := 0
		for i < len(val) && val[i] >= '0' && val[i] <= '9' {
			i++
		}
		return val[:i]
	case "strip_dashes":
		return strings.ReplaceAll(val, "-", "")
	case "after_first_dot":
		// "1910.37" -> "37": the text after the first '.', or "" when there is none (a CFR section number's
		// part and section are read separately with leading_digits and after_first_dot).
		if i := strings.IndexByte(val, '.'); i >= 0 {
			return val[i+1:]
		}
		return ""
	case "notion_uuid":
		hex32, ok := extractNotionPageUUID32(val)
		if !ok {
			return ""
		}
		return hex32[0:8] + "-" + hex32[8:12] + "-" + hex32[12:16] + "-" + hex32[16:20] + "-" + hex32[20:32]
	default:
		return val
	}
}

func isASCIIHexString(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')) {
			return false
		}
	}
	return true
}

func parseHyphenatedUUID32(s string) (string, bool) {
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return "", false
	}
	joined := s[0:8] + s[9:13] + s[14:18] + s[19:23] + s[24:36]
	if !isASCIIHexString(joined) {
		return "", false
	}
	return strings.ToLower(joined), true
}

func extractNotionPageUUID32(seg string) (string, bool) {
	if len(seg) < 32 || seg == "." || seg == ".." || strings.ContainsAny(seg, "/\\?# \t\r\n") {
		return "", false
	}
	if len(seg) == 32 && isASCIIHexString(seg) {
		return strings.ToLower(seg), true
	}
	if len(seg) == 36 {
		if hex32, ok := parseHyphenatedUUID32(seg); ok {
			return hex32, true
		}
	}
	if len(seg) > 33 && seg[len(seg)-33] == '-' {
		tail := seg[len(seg)-32:]
		if isASCIIHexString(tail) {
			return strings.ToLower(tail), true
		}
	}
	if len(seg) > 37 && seg[len(seg)-37] == '-' {
		if hex32, ok := parseHyphenatedUUID32(seg[len(seg)-36:]); ok {
			return hex32, true
		}
	}
	return "", false
}

func validateDeclarativeParam(val, charset string, allowValues, reserved []string, minLen, maxLen int) bool {
	if minLen <= 0 {
		minLen = 1
	}
	if maxLen <= 0 {
		maxLen = 160
	}
	if len(val) < minLen || len(val) > maxLen {
		return false
	}
	if len(allowValues) > 0 {
		matched := false
		for _, av := range allowValues {
			if val == av {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if len(reserved) > 0 {
		lower := strings.ToLower(val)
		for _, r := range reserved {
			if lower == strings.ToLower(r) {
				return false
			}
		}
	}
	cs := charset
	if cs == "" {
		cs = "pkg"
	}
	switch cs {
	case "alnum":
		for i := 0; i < len(val); i++ {
			if !isASCIIAlnum(val[i]) {
				return false
			}
		}
		return true
	case "digits":
		for i := 0; i < len(val); i++ {
			if val[i] < '0' || val[i] > '9' {
				return false
			}
		}
		return true
	case "alnum_dash", "slug":
		for i := 0; i < len(val); i++ {
			b := val[i]
			if !isASCIIAlnum(b) && b != '_' && b != '-' {
				return false
			}
		}
		return true
	case "hex":
		for i := 0; i < len(val); i++ {
			b := val[i]
			if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')) {
				return false
			}
		}
		return true
	case "cpsc_recall_num":
		for i := 0; i < len(val); i++ {
			b := val[i]
			if !isASCIIAlnum(b) && b != '-' {
				return false
			}
		}
		return true
	case "cpsc_query_term":
		trimmed := strings.TrimSpace(val)
		if len(trimmed) < minLen || len(trimmed) > maxLen || strings.Contains(trimmed, "..") {
			return false
		}
		for i := 0; i < len(trimmed); i++ {
			b := trimmed[i]
			if !isASCIIAlnum(b) && b != '.' && b != '_' && b != '~' && b != '-' && b != ' ' {
				return false
			}
		}
		return true
	case "pkg":
		for i := 0; i < len(val); i++ {
			b := val[i]
			if !isASCIIAlnum(b) && b != '_' && b != '-' && b != '.' {
				return false
			}
		}
		return val != "." && val != ".."
	case "model_slug", "url_seg":
		for i := 0; i < len(val); i++ {
			b := val[i]
			if !isASCIIAlnum(b) && b != '_' && b != '-' && b != '.' && b != ':' && b != '~' {
				return false
			}
		}
		return val != "." && val != ".."
	case "npm_scope":
		if len(val) < 2 || val[0] != '@' {
			return false
		}
		return isValidNpmToken(val[1:])
	case "npm_pkg":
		return isValidNpmToken(val)
	case "at_handle":
		return len(val) >= 2 && val[0] == '@' && !strings.ContainsAny(val, "/ ")
	case "socrata_4x4":
		return isValidSocrata4x4(val)
	case "cve_id":
		return isValidCVEID(val)
	case "openalex_work":
		if len(val) < 6 || len(val) > 16 || (val[0] != 'W' && val[0] != 'w') {
			return false
		}
		return validateDeclarativeParam(val[1:], "digits", nil, nil, 5, 15)
	case "pmc_id":
		if len(val) < 4 || !strings.EqualFold(val[:3], "pmc") {
			return false
		}
		return validateDeclarativeParam(val[3:], "digits", nil, nil, 1, 15)
	case "nct_id":
		if len(val) != 11 || !strings.EqualFold(val[:3], "nct") {
			return false
		}
		return validateDeclarativeParam(val[3:], "digits", nil, nil, 8, 8)
	case "arxiv_id":
		if len(val) < 4 || len(val) > 64 || strings.Contains(val, "..") {
			return false
		}
		for i := 0; i < len(val); i++ {
			b := val[i]
			if !isASCIIAlnum(b) && b != '.' && b != '_' && b != '-' && b != '/' {
				return false
			}
		}
		return true
	case "doi_rest":
		return isValidDOIRest(val)
	case "safe_subpath":
		return isValidSafeSubpath(val)
	case "leading_digits_slug":
		digitEnd := 0
		for digitEnd < len(val) && val[digitEnd] >= '0' && val[digitEnd] <= '9' {
			digitEnd++
		}
		if digitEnd == 0 || digitEnd > 20 {
			return false
		}
		if digitEnd == len(val) {
			return true
		}
		if val[digitEnd] != '-' || digitEnd+1 >= len(val) {
			return false
		}
		return validateDeclarativeParam(val[digitEnd+1:], "url_seg", nil, nil, 1, 200)
	case "brew_id":
		for i := 0; i < len(val); i++ {
			b := val[i]
			if !isASCIIAlnum(b) && b != '_' && b != '+' && b != '@' && b != '.' && b != '-' {
				return false
			}
		}
		return val != "." && val != ".."
	case "notion_page_id":
		_, ok := extractNotionPageUUID32(val)
		return ok
	case "sanity_single_doc_query":
		return isSanitySingleDocGROQ(val)
	case "prismic_single_doc_query":
		return isPrismicSingleDocQuery(val, false)
	case "strapi_content_type":
		return isValidStrapiContentType(val)
	case "strapi_doc_id":
		return isValidStrapiDocID(val)
	default:
		return false
	}
}

var (
	rePrismicSingleDocPred = newLazyRegexp(`(?i)(?:^|[^a-z0-9_])at\s*\(\s*(?:document\.(?:id|uid)|my\.[a-z0-9_-]+\.uid)\s*,`)
	rePrismicAnyAtPred     = newLazyRegexp(`(?i)(?:^|[^a-z0-9_])at\s*\(`)
)

func isPrintableASCIIParam(val string) bool {
	if val == "" {
		return false
	}
	for i := 0; i < len(val); i++ {
		if val[i] < 0x20 || val[i] > 0x7e {
			return false
		}
	}
	return true
}

func isSanitySingleDocGROQ(val string) bool {
	if !isPrintableASCIIParam(val) {
		return false
	}
	trimmed := strings.TrimSpace(val)
	if len(trimmed) < 5 || trimmed[0] != '*' {
		return false
	}
	i := 1
	for i < len(trimmed) && (trimmed[i] == ' ' || trimmed[i] == '\t' || trimmed[i] == '\n' || trimmed[i] == '\r') {
		i++
	}
	if i >= len(trimmed) || trimmed[i] != '[' {
		return false
	}
	depth := 0
	var quote byte
	escaped := false
	closeFilterIdx := -1
	for ; i < len(trimmed); i++ {
		c := trimmed[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '[' {
			depth++
		} else if c == ']' {
			depth--
			if depth == 0 {
				closeFilterIdx = i
				break
			}
		}
	}
	if closeFilterIdx < 0 || depth != 0 {
		return false
	}
	rest := strings.TrimSpace(trimmed[closeFilterIdx+1:])
	if !strings.HasPrefix(rest, "[0]") {
		return false
	}
	afterSelector := strings.TrimSpace(rest[3:])
	if afterSelector == "" {
		return true
	}
	if afterSelector[0] != '{' {
		return false
	}
	// Verify balanced projection `{...}` running to end of query (reject trailing slices/arrays).
	braceDepth := 0
	quote = 0
	escaped = false
	for j := 0; j < len(afterSelector); j++ {
		c := afterSelector[j]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '{' {
			braceDepth++
		} else if c == '}' {
			braceDepth--
			if braceDepth == 0 {
				return strings.TrimSpace(afterSelector[j+1:]) == ""
			}
		}
	}
	return false
}

func hasExactPageSize1(q url.Values) bool {
	if len(q) == 0 {
		return false
	}
	var matched []string
	for k, vals := range q {
		if strings.EqualFold(k, "pageSize") {
			matched = append(matched, vals...)
		}
	}
	return len(matched) == 1 && strings.TrimSpace(matched[0]) == "1"
}

func isPrismicSingleDocQuery(val string, hasPageSize1 bool) bool {
	if !isPrintableASCIIParam(val) {
		return false
	}
	if rePrismicSingleDocPred.MatchString(val) {
		return true
	}
	if hasPageSize1 && rePrismicAnyAtPred.MatchString(val) {
		return true
	}
	return false
}

func validatePrismicSingleDocQueryParam(val string, allowValues []string, minLen, maxLen int, hasPageSize1 bool) bool {
	if minLen <= 0 {
		minLen = 1
	}
	if maxLen <= 0 {
		maxLen = 160
	}
	if len(val) < minLen || len(val) > maxLen {
		return false
	}
	if len(allowValues) > 0 {
		matched := false
		for _, av := range allowValues {
			if val == av {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return isPrismicSingleDocQuery(val, hasPageSize1)
}

func isValidStrapiContentType(val string) bool {
	if val == "" || len(val) > 80 {
		return false
	}
	c0 := val[0]
	if !((c0 >= 'a' && c0 <= 'z') || (c0 >= 'A' && c0 <= 'Z')) {
		return false
	}
	for i := 0; i < len(val); i++ {
		b := val[i]
		if !isASCIIAlnum(b) && b != '_' && b != '-' {
			return false
		}
	}
	low := strings.ToLower(val)
	// Reject API version tokens (v0..v9, v10, v2024, etc.)
	if low[0] == 'v' && len(low) >= 2 {
		allDigits := true
		for i := 1; i < len(low); i++ {
			if low[i] < '0' || low[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return false
		}
	}
	switch low {
	case "auth", "users", "upload", "graphql", "all", "list", "search", "export", "status", "health", "metrics", "admin", "oauth", "webhook", "webhooks":
		return false
	}
	return true
}

func isValidStrapiDocID(val string) bool {
	if val == "" || len(val) > 128 || val == "." || val == ".." {
		return false
	}
	for i := 0; i < len(val); i++ {
		b := val[i]
		if !isASCIIAlnum(b) && b != '_' && b != '-' && b != '.' && b != ':' && b != '~' {
			return false
		}
	}
	low := strings.ToLower(val)
	if strings.HasSuffix(low, ".json") || strings.HasSuffix(low, ".xml") || strings.HasSuffix(low, ".csv") {
		return false
	}
	switch low {
	case "all", "list", "search", "export", "graphql", "users":
		return false
	}
	return true
}

func isValidNpmToken(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if i == 0 && !isASCIIAlnum(b) && b != '-' && b != '~' {
			return false
		}
		if !isASCIIAlnum(b) && b != '-' && b != '.' && b != '_' && b != '~' {
			return false
		}
	}
	return true
}

func isValidSocrata4x4(val string) bool {
	if len(val) != 9 || val[4] != '-' {
		return false
	}
	hasDigit := false
	for i := 0; i < 9; i++ {
		if i == 4 {
			continue
		}
		c := val[i]
		if c >= '0' && c <= '9' {
			hasDigit = true
		} else if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return hasDigit
}

func isValidCVEID(val string) bool {
	if len(val) < 13 || !strings.EqualFold(val[:4], "cve-") || val[8] != '-' {
		return false
	}
	return validateDeclarativeParam(val[4:8], "digits", nil, nil, 4, 4) &&
		validateDeclarativeParam(val[9:], "digits", nil, nil, 4, 16)
}

func isASCIIAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func isValidDOIRest(val string) bool {
	if !strings.HasPrefix(val, "10.") {
		return false
	}
	slashIdx := strings.IndexByte(val, '/')
	if slashIdx < 7 || slashIdx > 12 {
		return false
	}
	for i := 3; i < slashIdx; i++ {
		if val[i] < '0' || val[i] > '9' {
			return false
		}
	}
	suffix := val[slashIdx+1:]
	if len(suffix) == 0 {
		return false
	}
	for i := 0; i < len(suffix); i++ {
		b := suffix[i]
		if b <= 0x20 || b == 0x7f {
			return false
		}
	}
	return true
}

func isValidSafeSubpath(val string) bool {
	parts := strings.Split(val, "/")
	if len(parts) == 0 {
		return false
	}
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		for i := 0; i < len(seg); i++ {
			b := seg[i]
			if b <= 0x20 || b >= 0x7f || b == '?' || b == '#' || b == '\\' {
				return false
			}
		}
	}
	return true
}

func encodeURIComponent(s string) string {
	const hexUpper = "0123456789ABCDEF"
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		b := s[i]
		if isASCIIAlnum(b) || b == '-' || b == '_' || b == '.' || b == '!' || b == '~' || b == '*' || b == '\'' || b == '(' || b == ')' {
			sb.WriteByte(b)
		} else {
			sb.WriteByte('%')
			sb.WriteByte(hexUpper[b>>4])
			sb.WriteByte(hexUpper[b&0x0f])
		}
	}
	return sb.String()
}

func encodePathPcharSegment(s string) string {
	const hexUpper = "0123456789ABCDEF"
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		b := s[i]
		if isASCIIAlnum(b) || b == '-' || b == '_' || b == '.' || b == '!' || b == '~' || b == '*' || b == '\'' || b == '(' || b == ')' || b == '@' || b == '+' {
			sb.WriteByte(b)
		} else {
			sb.WriteByte('%')
			sb.WriteByte(hexUpper[b>>4])
			sb.WriteByte(hexUpper[b&0x0f])
		}
	}
	return sb.String()
}

func encodeSafeSubpath(val string) string {
	parts := strings.Split(val, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			continue
		}
		out = append(out, encodePathPcharSegment(p))
	}
	return strings.Join(out, "/")
}

func isIdentChar(b byte) bool {
	return isASCIIAlnum(b) || b == '_'
}

func sanitizeDeclInlineCodeVal(val string) string {
	return strings.NewReplacer(
		"`", "'",
		"\r", " ",
		"\n", " ",
		"|", "&#124;",
	).Replace(val)
}

func isDeclarativeVarMarkdownFormatted(topVars, itemVars map[string]DeclarativeVarSpec, varName string, depth int) bool {
	if varName == "" || depth > 4 {
		return false
	}
	spec, ok := itemVars[varName]
	if !ok {
		spec, ok = topVars[varName]
	}
	if !ok {
		return false
	}
	if spec.Format == "html_to_md" || spec.Format == "se_markdown" {
		return true
	}
	if spec.FallbackVar != "" && isDeclarativeVarMarkdownFormatted(topVars, itemVars, spec.FallbackVar, depth+1) {
		return true
	}
	if strings.HasPrefix(spec.Template, "{") && strings.HasSuffix(spec.Template, "}") && strings.Count(spec.Template, "{") == 1 {
		inner := spec.Template[1 : len(spec.Template)-1]
		if isDeclarativeVarMarkdownFormatted(topVars, itemVars, inner, depth+1) {
			return true
		}
	}
	return false
}

func escapeDeclMarkdownBrackets(val string) string {
	clean := neutralizeAllUnsafeMarkdownLinksLinear(val)
	return strings.NewReplacer(
		"\r", " ",
		"\n", " ",
		"](", `\]\(`,
		"[", `\[`,
		"]", `\]`,
	).Replace(clean)
}

func escapeUnescapedMarkdownBrackets(val string) string {
	clean := val
	if strings.Contains(clean, "](") || strings.Contains(clean, "]:") || strings.Contains(clean, "//") {
		clean = neutralizeAllUnsafeMarkdownLinksLinear(clean)
	}
	if !strings.ContainsAny(clean, "\r\n[]") {
		return clean
	}
	var sb strings.Builder
	sb.Grow(len(clean) + 8)
	n := len(clean)
	for i := 0; i < n; i++ {
		c := clean[i]
		if c == '\r' || c == '\n' {
			sb.WriteByte(' ')
			continue
		}
		if c == '[' || c == ']' {
			if !isBackslashEscapedAt(clean, i) {
				sb.WriteByte('\\')
			}
			sb.WriteByte(c)
			if c == ']' && i+1 < n && clean[i+1] == '(' {
				sb.WriteString(`\(`)
				i++
			}
			continue
		}
		sb.WriteByte(c)
	}
	return sb.String()
}

func escapeDeclMarkdownBlock(val string) string {
	out := strings.TrimSpace(escapeDeclMarkdownBrackets(val))
	if strings.HasPrefix(out, "#") {
		out = `\` + out
	}
	return out
}

func escapeDeclPlainTextPreservingNewlines(val string) string {
	norm := strings.ReplaceAll(strings.ReplaceAll(val, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(norm, "\n")
	for i, line := range lines {
		escaped := neutralizeAllUnsafeMarkdownLinksLinear(line)
		escaped = strings.NewReplacer(
			"](", `\]\(`,
			"[", `\[`,
			"]", `\]`,
		).Replace(escaped)
		escaped = strings.ReplaceAll(escaped, "<", "&lt;")
		trimmedLeft := strings.TrimLeft(escaped, " \t")
		if strings.HasPrefix(trimmedLeft, "#") {
			leadingLen := len(escaped) - len(trimmedLeft)
			escaped = escaped[:leadingLen] + `\` + trimmedLeft
		}
		lines[i] = escaped
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func sanitizeDeclLinkURLVal(val string) string {
	cleaned := strings.NewReplacer("\r", "", "\n", "", "\t", "", " ", "%20").Replace(strings.TrimSpace(val))
	return PercentEncodeUnsafeRecordURLChars(cleaned)
}

func expandSafeMarkdownTemplate(tmpl string, lookup func(string) string, isComposedVar func(string) bool) string {
	var sb strings.Builder
	sb.Grow(len(tmpl) + 16)
	n := len(tmpl)
	i := 0
	for i < n {
		if tmpl[i] == '`' {
			end := strings.IndexByte(tmpl[i+1:], '`')
			if end >= 0 {
				inner := tmpl[i+1 : i+1+end]
				expanded := expandTemplate(inner, func(k string) string {
					v := lookup(k)
					if isComposedVar != nil && isComposedVar(k) {
						return v
					}
					return sanitizeDeclInlineCodeVal(v)
				})
				sb.WriteByte('`')
				sb.WriteString(expanded)
				sb.WriteByte('`')
				i += end + 2
				continue
			}
		}
		if tmpl[i] == '[' {
			mid := -1
			for j := i + 1; j < n; j++ {
				if tmpl[j] == '\n' || tmpl[j] == '[' {
					break
				}
				if tmpl[j] == ']' {
					if j+1 < n && tmpl[j+1] == '(' {
						mid = j
					}
					break
				}
			}
			if mid > i {
				closeIdx := -1
				for j := mid + 2; j < n; j++ {
					if tmpl[j] == '\n' || tmpl[j] == '(' || tmpl[j] == '`' {
						break
					}
					if tmpl[j] == ')' {
						closeIdx = j
						break
					}
				}
				if closeIdx > mid+2 {
					labelTpl := tmpl[i+1 : mid]
					urlTpl := tmpl[mid+2 : closeIdx]
					labelVal := strings.TrimSpace(expandSafeMarkdownTemplate(labelTpl, lookup, isComposedVar))
					urlVal := strings.TrimSpace(expandTemplate(urlTpl, func(k string) string {
						return sanitizeDeclLinkURLVal(lookup(k))
					}))
					if (strings.HasPrefix(urlVal, "https://") || strings.HasPrefix(urlVal, "http://")) &&
						!strings.ContainsAny(urlVal, "<>\"' \t\r\n") {
						sb.WriteByte('[')
						sb.WriteString(labelVal)
						sb.WriteString("](")
						sb.WriteString(urlVal)
						sb.WriteByte(')')
					} else {
						sb.WriteString(labelVal)
					}
					i = closeIdx + 1
					continue
				}
			}
		}
		if tmpl[i] == '{' {
			j := i + 1
			for j < n && isIdentChar(tmpl[j]) {
				j++
			}
			if j > i+1 && j < n && tmpl[j] == '}' {
				k := tmpl[i+1 : j]
				val := lookup(k)
				if isComposedVar != nil && isComposedVar(k) {
					sb.WriteString(val)
				} else {
					sb.WriteString(escapeDeclMarkdownBrackets(val))
				}
				i = j + 1
				continue
			}
		}
		sb.WriteByte(tmpl[i])
		i++
	}
	return sb.String()
}

func expandTemplate(tmpl string, lookup func(string) string) string {
	if strings.IndexByte(tmpl, '{') < 0 {
		return tmpl
	}
	var sb strings.Builder
	sb.Grow(len(tmpl) + 16)
	n := len(tmpl)
	i := 0
	for i < n {
		if tmpl[i] != '{' {
			sb.WriteByte(tmpl[i])
			i++
			continue
		}
		j := i + 1
		for j < n && isIdentChar(tmpl[j]) {
			j++
		}
		if j > i+1 && j < n && tmpl[j] == '}' {
			sb.WriteString(lookup(tmpl[i+1 : j]))
			i = j + 1
		} else {
			sb.WriteByte('{')
			i++
		}
	}
	return sb.String()
}
