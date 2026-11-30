package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"net/url"
	"strconv"
	"strings"
)

const (
	wave3EduMaxHTMLBytes = 2 * 1024 * 1024
	wave3EduMaxJSONBytes = 4 * 1024 * 1024
	wave3EduMaxRecords   = 30
)

var (
	wave3EduRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|page\s+not\s+found|page\s+cannot\s+be\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|403\s+forbidden|forbidden|course\s+not\s+found|catalog\s+not\s+found)(?:\b|$)`)
	wave3EduRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3EduRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|403|404|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|403|404|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|403|404|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3EduRxLoginTitle    = newLazyRegexp(`(?i)^(?:log\s*in|sign\s+in|login|authentication\s+required|sso\s+login|single\s+sign[- ]on|web\s+login|central\s+authentication)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$`)
	wave3EduRxGenericHead   = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|calendar|news|courses|catalog|menu|navigation)$`)
	wave3EduRxISODate       = newLazyRegexp(`^(\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01]))(?:$|T\d{2}:\d{2}| \d{2}:\d{2})`)
	wave3EduRxCurrency3     = newLazyRegexp(`^[A-Z]{3}$`)
	wave3EduRxCourseCode    = newLazyRegexp(`\b([A-Z]{2,6}[ -]?\d{2,4}[A-Z]{0,2})\b`)
	wave3EduRxSpace         = newLazyRegexp(`[ \t\r\n]+`)
	wave3EduRxTitleSep      = newLazyRegexp(`\s*\|\s*|\s+[-\x{2013}\x{2014}]\s+`)
	wave3EduRxAcalogCredits = newLazyRegexp(`(?i)\b(?:credits?|units?|hours?)\s*[:\-]\s*([0-9]+(?:\.[0-9]+)?(?:\s*-\s*[0-9]+(?:\.[0-9]+)?)?)`)
	wave3EduRxCourseCredits = newLazyRegexp(`\(\s*([0-9]+(?:\.[0-9]+)?(?:\s*[-\x{2013}]\s*[0-9]+(?:\.[0-9]+)?)?)\s*(?:credits?|credit\s+hours?|units?|hrs?\.?)?\s*\)`)
)

// registerBuiltinHTMLModesWave3Edu registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Edu() {
	for _, mode := range []string{
		"finalsite_html",
		"blackboard_wcm_html",
		"edlio_thrillshare_html",
		"acalog_html",
		"coursedog_html",
		"canvas_public_html",
		"edx_coursera_html",
		"schema_course_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3EduRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3EduHTMLMode reports whether mode is handled by Category B Education HTML extractors (#217-#225).
func IsWave3EduHTMLMode(mode string) bool {
	switch mode {
	case "finalsite_html",
		"blackboard_wcm_html",
		"edlio_thrillshare_html",
		"acalog_html",
		"coursedog_html",
		"canvas_public_html",
		"edx_coursera_html",
		"schema_course_html":
		return true
	default:
		return false
	}
}

// IsWave3EduJSONMode reports whether mode is handled by Category B Education JSON formatters (#222-#224).
func IsWave3EduJSONMode(mode string) bool {
	switch mode {
	case "coursedog_json", "canvas_course_json", "edx_course_json":
		return true
	default:
		return false
	}
}

func wave3EduDefaultExtractorID(mode string) string {
	switch mode {
	case "finalsite_html":
		return "finalsite"
	case "blackboard_wcm_html":
		return "blackboard-wcm"
	case "edlio_thrillshare_html":
		return "edlio-thrillshare"
	case "acalog_html":
		return "acalog"
	case "coursedog_html", "coursedog_json":
		return "coursedog"
	case "canvas_public_html", "canvas_course_json":
		return "canvas-public-courses"
	case "edx_coursera_html", "edx_course_json":
		return "edx-coursera"
	case "schema_course_html":
		return "schema-course"
	default:
		return ""
	}
}

func wave3EduMatchesModePrefilter(mode, rawHTML, baseURL string) bool {
	probe180K := rawHTML
	if len(probe180K) > 180_000 {
		probe180K = probe180K[:180_000]
	}
	probe256K := rawHTML
	if len(probe256K) > 256*1024 {
		probe256K = probe256K[:256*1024]
	}
	switch mode {
	case "finalsite_html":
		return containsAnyFoldASCIIExtract(rawHTML, "finalsite", "/fs/", "fselement", "fscalendar", "fsresource", "fsnews", "resources.finalsite.net", "fspage")
	case "blackboard_wcm_html":
		return containsAnyFoldASCIIExtract(probe180K, "sw-content-layout", "schoolwires", "cs-calendar", "schoolmessenger", "sw-calendar", "sw-module", "ui-article", "/media/filter/news", "blackboard")
	case "edlio_thrillshare_html":
		return containsAnyFoldASCIIExtract(probe180K, "edlio", "edliocdn", "/apps/news/", "/apps/events/", "school_news_app", "apptegy", "thrillshare")
	case "acalog_html":
		return containsAnyFoldASCIIExtract(probe180K, "acalog", "preview_course", "preview_program", "block_content", "catoid=")
	case "courseleaf_html":
		return containsAnyFoldASCIIExtract(probe180K, "courseleaf", "courseblock", "/ribbit/", "data-coursecode")
	case "coursedog_html":
		return containsAnyFoldASCIIExtract(probe256K, "coursedog")
	case "canvas_public_html":
		return containsAnyFoldASCIIExtract(probe180K, "instructure", "ic-app", "course_syllabus", "env.course", "canvas commons")
	case "edx_coursera_html":
		return containsAnyFoldASCIIExtract(baseURL, "coursera.org", "edx.org") ||
			containsAnyFoldASCIIExtract(probe180K, "coursera", "edx")
	case "schema_course_html":
		return hasJSONLDScriptToken(rawHTML) &&
			containsAnyFoldASCIIExtract(probe256K, "course", "courseinstance", "educationaloccupationalprogram")
	default:
		return true
	}
}

// Wave3EduRunHTML executes a Category B Education HTML extractor and returns DeclarativePostFetchResult.
func Wave3EduRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3EduHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3EduMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3EduMaxHTMLBytes)
	}
	trimmed := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3EduDefaultExtractorID(mode)
	}
	if !wave3EduMatchesModePrefilter(mode, rawHTML, baseURL) {
		return nil
	}
	if wave3EduHasCommonNegativeShell(rawHTML, baseURL) {
		return nil
	}
	var res *DeclarativePostFetchResult
	switch mode {
	case "finalsite_html":
		res = wave3EduExtractFinalsiteHTML(rawHTML, baseURL, extractorID)
	case "blackboard_wcm_html":
		res = wave3EduExtractBlackboardWCMHTML(rawHTML, baseURL, extractorID)
	case "edlio_thrillshare_html":
		res = wave3EduExtractEdlioThrillshareHTML(rawHTML, baseURL, extractorID)
	case "acalog_html":
		res = wave3EduExtractAcalogHTML(rawHTML, baseURL, extractorID)
	case "coursedog_html":
		res = wave3EduExtractCoursedogHTML(rawHTML, baseURL, extractorID)
	case "canvas_public_html":
		res = wave3EduExtractCanvasPublicHTML(rawHTML, baseURL, extractorID)
	case "edx_coursera_html":
		res = wave3EduExtractEdxCourseraHTML(rawHTML, baseURL, extractorID)
	case "schema_course_html":
		res = wave3EduExtractSchemaCourseHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return res
}

// FormatWave3EduJSONDoc formats a Category B Education JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3EduJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3EduJSONMode(mode) || len(raw) == 0 || len(raw) > wave3EduMaxJSONBytes {
		return nil, false
	}
	payload := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(payload)
	if !ok || parsed == nil {
		return nil, false
	}
	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "coursedog_json":
		doc, handled = wave3EduFormatCoursedogJSON(parsed, origURL)
	case "canvas_course_json":
		doc, handled = wave3EduFormatCanvasCourseJSON(parsed, params, origURL)
	case "edx_course_json":
		doc, handled = wave3EduFormatEdxCourseJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3EduFinalizeDoc(doc), true
}

// FormatWave3EduJSONMode formats a Category B Education JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3EduJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3EduJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// ── Shared Hygiene & Parsing Helpers ──────────────────────────────────────────────────────────────

func wave3EduIntPtr(v int) *int    { return &v }
func wave3EduBoolPtr(v bool) *bool { return &v }

func wave3EduFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave3EduMaxRecords {
		if doc.Total == nil {
			doc.Total = wave3EduIntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave3EduMaxRecords]
		doc.Returned = wave3EduIntPtr(len(doc.Records))
		doc.Truncated = wave3EduBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return nil
}

func wave3EduIsNegativeURL(baseURL string) bool {
	uLower := strings.ToLower(strings.TrimSpace(baseURL))
	if uLower == "" {
		return false
	}
	if strings.Contains(uLower, "/404") ||
		strings.Contains(uLower, "/not-found") ||
		strings.Contains(uLower, "/maintenance") ||
		strings.Contains(uLower, "error=true") ||
		strings.Contains(uLower, "error=1") ||
		strings.Contains(uLower, "404.") {
		return true
	}
	pathOnly := uLower
	if idx := strings.Index(pathOnly, "://"); idx >= 0 {
		rest := pathOnly[idx+3:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			pathOnly = rest[slash:]
		} else {
			pathOnly = "/"
		}
	}
	if cut := strings.IndexAny(pathOnly, "?#"); cut >= 0 {
		pathOnly = pathOnly[:cut]
	}
	return strings.HasSuffix(pathOnly, "/error") ||
		strings.Contains(pathOnly, "/error/") ||
		strings.HasSuffix(pathOnly, "/error.html") ||
		strings.HasSuffix(pathOnly, "/error.htm") ||
		strings.HasSuffix(pathOnly, "/error.aspx")
}

func wave3EduLowerProbe(rawHTML string, maxBytes int) string {
	if len(rawHTML) > maxBytes {
		rawHTML = rawHTML[:maxBytes]
	}
	return asciiLowerExtractString(rawHTML)
}

func wave3EduContainsAny(lower string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(lower, n) {
			return true
		}
	}
	return false
}

func wave3EduHasCommonNegativeShell(rawHTML, baseURL string) bool {
	if wave3EduIsNegativeURL(baseURL) {
		return true
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	lower := asciiLowerExtractString(probe)
	// WAF / challenge / 503 maintenance markers
	if wave3EduContainsAny(lower,
		"cf-browser-verification",
		"challenge-platform",
		"_cf_chl_opt",
		"cf_chl_opt",
		"attention required! | cloudflare",
		"errors.edgesuite.net",
		"you don't have permission to access",
		"<title>access denied</title>",
		"<title>403 forbidden</title>",
		"window.kpsdk",
		"kp_uidz",
		"_incapsula_resource",
		"incapsula incident",
	) {
		return true
	}
	if strings.Contains(lower, "free-for-teacher platform") &&
		(strings.Contains(lower, "unavailable") || strings.Contains(lower, "maintenance")) {
		return true
	}
	if !hasJSONLDScriptToken(probe) &&
		wave3EduContainsAny(lower, "scheduled maintenance", "down for maintenance", "under maintenance", "temporarily unavailable", "503 service unavailable") &&
		len(rawHTML) < 48*1024 {
		return true
	}
	title := extractTitleLinearQuick(probe)
	if title != "" && (wave3EduRxNotFoundTitle.MatchString(title) || wave3EduRxMaintTitle.MatchString(title) || wave3EduRxErrorTitle.MatchString(title)) {
		return true
	}
	// SAML / SSO / Login gates without rich content
	if title != "" && wave3EduRxLoginTitle.MatchString(title) && !hasJSONLDScriptToken(probe) && len(rawHTML) < 48*1024 {
		return true
	}
	if len(rawHTML) < 32*1024 && !hasJSONLDScriptToken(probe) &&
		wave3EduContainsAny(lower, `name="samlrequest"`, `name="samlresponse"`, `<input type="password"`, `type='password'`) &&
		!strings.Contains(lower, "courseblock") && !strings.Contains(lower, "fscalendar") {
		return true
	}
	// Empty unhydrated SPA shell
	if len(rawHTML) < 16384 &&
		wave3EduContainsAny(lower,
			`<div id="root"></div>`,
			`<div id="app"></div>`,
			`<div id="__next"></div>`,
			`<div id="__nuxt"></div>`,
			`<app-root></app-root>`,
			`<ui-view></ui-view>`,
		) &&
		!hasJSONLDScriptToken(probe) &&
		!strings.Contains(lower, "__nuxt_data__") &&
		!strings.Contains(lower, "<h1") &&
		!strings.Contains(lower, "<article") &&
		!strings.Contains(lower, "<table") {
		return true
	}
	return false
}

func wave3EduCleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = stripTagsInlineLinear(s)
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	return strings.TrimSpace(wave3EduRxSpace.ReplaceAllString(s, " "))
}

func wave3EduFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3EduPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave3EduValidateISODate(raw string) string {
	s := strings.TrimSpace(raw)
	if m := wave3EduRxISODate.FindStringSubmatch(s); len(m) == 2 {
		return m[1]
	}
	return ""
}

func wave3EduValidateCurrency(raw string) string {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if wave3EduRxCurrency3.MatchString(c) {
		return c
	}
	return ""
}

func wave3EduValidatePrice(raw any) (string, bool) {
	switch v := raw.(type) {
	case json.Number:
		if f, err := v.Float64(); err == nil && f >= 0 {
			if f == 0 {
				return "0", true
			}
			return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", f), "0"), "."), true
		}
	case float64:
		if v >= 0 {
			if v == 0 {
				return "0", true
			}
			return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), "."), true
		}
	case int:
		if v >= 0 {
			return strconv.Itoa(v), true
		}
	case string:
		s := strings.TrimSpace(strings.TrimPrefix(v, "$"))
		s = strings.ReplaceAll(s, ",", "")
		if s == "" {
			return "", false
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && f >= 0 {
			if f == 0 {
				return "0", true
			}
			return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", f), "0"), "."), true
		}
	}
	return "", false
}

func wave3EduResolveURL(rawRef, baseURL string) string {
	ref := strings.TrimSpace(stdhtml.UnescapeString(rawRef))
	if ref == "" || strings.HasPrefix(ref, "#") || strings.HasPrefix(strings.ToLower(ref), "javascript:") || strings.HasPrefix(strings.ToLower(ref), "mailto:") {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if u.IsAbs() {
		if u.Scheme == "https" || u.Scheme == "http" {
			return u.String()
		}
		return ""
	}
	if baseURL == "" {
		return ""
	}
	b, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	res := b.ResolveReference(u)
	if res.Scheme == "https" || res.Scheme == "http" {
		return res.String()
	}
	return ""
}

func wave3EduExtractMeta(rawHTML, key string) string {
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	target := strings.ToLower(key)
	pos := 0
	for pos < len(probe) {
		idx := indexFoldASCIIExtract(probe[pos:], "<meta")
		if idx < 0 {
			break
		}
		start := pos + idx
		end := strings.IndexByte(probe[start:], '>')
		if end < 0 {
			break
		}
		tag := probe[start : start+end+1]
		pos = start + end + 1
		lowTag := asciiLowerExtractString(tag)
		if !strings.Contains(lowTag, target) {
			continue
		}
		nameVal := wave3EduExtractAttr(tag, "property")
		if nameVal == "" {
			nameVal = wave3EduExtractAttr(tag, "name")
		}
		if strings.EqualFold(nameVal, key) {
			if content := wave3EduCleanText(wave3EduExtractAttr(tag, "content")); content != "" {
				return content
			}
		}
	}
	return ""
}

func wave3EduExtractAttr(tag, attrName string) string {
	lowTag := asciiLowerExtractString(tag)
	needle := strings.ToLower(attrName) + "="
	idx := strings.Index(lowTag, needle)
	for idx > 0 {
		prev := lowTag[idx-1]
		if prev == ' ' || prev == '\t' || prev == '\n' || prev == '\r' {
			break
		}
		nextIdx := strings.Index(lowTag[idx+len(needle):], needle)
		if nextIdx < 0 {
			idx = -1
			break
		}
		idx = idx + len(needle) + nextIdx
	}
	if idx < 0 {
		return ""
	}
	rest := strings.TrimLeft(tag[idx+len(needle):], " \t\r\n")
	if rest == "" {
		return ""
	}
	quote := rest[0]
	if quote == '"' || quote == '\'' {
		rest = rest[1:]
		if end := strings.IndexByte(rest, quote); end >= 0 {
			return rest[:end]
		}
		return ""
	}
	end := strings.IndexAny(rest, " \t\r\n>")
	if end >= 0 {
		return rest[:end]
	}
	return rest
}

func wave3EduExtractScriptByID(rawHTML, scriptID string) string {
	pos := 0
	needle := strings.ToLower(scriptID)
	for pos < len(rawHTML) {
		idx := indexFoldASCIIExtract(rawHTML[pos:], "<script")
		if idx < 0 {
			return ""
		}
		start := pos + idx
		gt := strings.IndexByte(rawHTML[start:], '>')
		if gt < 0 {
			return ""
		}
		openTag := rawHTML[start : start+gt+1]
		pos = start + gt + 1
		if !strings.Contains(asciiLowerExtractString(openTag), needle) {
			continue
		}
		if strings.EqualFold(wave3EduExtractAttr(openTag, "id"), scriptID) {
			closeIdx := indexFoldASCIIExtract(rawHTML[pos:], "</script")
			if closeIdx < 0 {
				return ""
			}
			return strings.TrimSpace(rawHTML[pos : pos+closeIdx])
		}
	}
	return ""
}

func wave3EduExtractBalancedDivsByClass(rawHTML, classNeedle string, limit int) []string {
	var out []string
	needleLower := strings.ToLower(classNeedle)
	pos := 0
	for pos < len(rawHTML) && len(out) < limit {
		idx := indexFoldASCIIExtract(rawHTML[pos:], needleLower)
		if idx < 0 {
			break
		}
		hit := pos + idx
		openStart := strings.LastIndex(rawHTML[:hit], "<div")
		if openStart < 0 || hit-openStart > 400 {
			pos = hit + len(needleLower)
			continue
		}
		gt := strings.IndexByte(rawHTML[openStart:], '>')
		if gt < 0 || openStart+gt < hit {
			pos = hit + len(needleLower)
			continue
		}
		depth := 1
		cur := openStart + gt + 1
		endPos := -1
		for cur < len(rawHTML) && cur-openStart < 32768 {
			nextOpen := indexFoldASCIIExtract(rawHTML[cur:], "<div")
			nextClose := indexFoldASCIIExtract(rawHTML[cur:], "</div")
			if nextClose < 0 {
				break
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				depth++
				cur += nextOpen + 4
			} else {
				depth--
				cur += nextClose + 6
				if depth == 0 {
					endPos = cur
					break
				}
			}
		}
		if endPos > openStart {
			out = append(out, rawHTML[openStart:endPos])
			pos = endPos
		} else {
			pos = hit + len(needleLower)
		}
	}
	return out
}

type wave3EduTagMatch struct {
	Tag     string
	OpenTag string
	Inner   string
}

func wave3EduScanTags(htmlStr string, limit int) []wave3EduTagMatch {
	var out []wave3EduTagMatch
	pos := 0
	for pos < len(htmlStr) && len(out) < limit {
		lt := strings.IndexByte(htmlStr[pos:], '<')
		if lt < 0 {
			break
		}
		start := pos + lt
		if start+2 >= len(htmlStr) {
			break
		}
		if htmlStr[start+1] == '/' || htmlStr[start+1] == '!' || htmlStr[start+1] == '?' {
			gt := strings.IndexByte(htmlStr[start:], '>')
			if gt < 0 {
				break
			}
			pos = start + gt + 1
			continue
		}
		gt := strings.IndexByte(htmlStr[start:], '>')
		if gt < 0 {
			break
		}
		openTag := htmlStr[start : start+gt+1]
		nameEnd := 1
		for nameEnd < len(openTag)-1 {
			c := openTag[nameEnd]
			if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '/' || c == '>' {
				break
			}
			nameEnd++
		}
		tag := asciiLowerExtractString(openTag[1:nameEnd])
		pos = start + gt + 1
		if tag == "script" || tag == "style" || tag == "noscript" || tag == "svg" {
			if closeIdx := indexFoldASCIIExtract(htmlStr[pos:], "</"+tag); closeIdx >= 0 {
				if cgt := strings.IndexByte(htmlStr[pos+closeIdx:], '>'); cgt >= 0 {
					pos = pos + closeIdx + cgt + 1
					continue
				}
			}
			continue
		}
		switch tag {
		case "h1", "h2", "h3", "p", "li", "tr", "td", "th", "article", "time":
			closeTok := "</" + tag
			closeIdx := indexFoldASCIIExtract(htmlStr[pos:], closeTok)
			if closeIdx >= 0 && closeIdx <= 16384 {
				out = append(out, wave3EduTagMatch{
					Tag:     tag,
					OpenTag: openTag,
					Inner:   htmlStr[pos : pos+closeIdx],
				})
				if tag != "article" && tag != "tr" {
					if cgt := strings.IndexByte(htmlStr[pos+closeIdx:], '>'); cgt >= 0 {
						pos = pos + closeIdx + cgt + 1
					}
				}
			}
		}
	}
	return out
}

func wave3EduExtractBestHeadingAndPageTitle(rawHTML string) (string, string) {
	probe := rawHTML
	if len(probe) > 128*1024 {
		probe = probe[:128*1024]
	}
	pageTitle := wave3EduCleanText(extractTitleLinearQuick(probe))
	ogTitle := wave3EduExtractMeta(probe, "og:title")
	siteName := wave3EduExtractMeta(probe, "og:site_name")

	h1 := ""
	matches := wave3EduScanTags(probe, 60)
	for _, m := range matches {
		if m.Tag == "h1" {
			cand := wave3EduCleanText(m.Inner)
			if cand != "" && !wave3EduRxGenericHead.MatchString(cand) && len(cand) <= 220 {
				h1 = cand
				break
			}
		}
	}

	cleanedPage := pageTitle
	if cleanedPage != "" {
		parts := wave3EduRxTitleSep.Split(cleanedPage, 4)
		for _, p := range parts {
			cand := strings.TrimSpace(p)
			if cand != "" && !wave3EduRxGenericHead.MatchString(cand) {
				cleanedPage = cand
				break
			}
		}
	}
	best := wave3EduFirstNonEmpty(h1, ogTitle, cleanedPage, pageTitle)
	if wave3EduRxGenericHead.MatchString(best) && siteName != "" {
		best = siteName + " — " + best
	}
	return best, siteName
}

func wave3EduExtractDOMSnippets(rawHTML string, maxSnippets int) (headings []string, paragraphs []string, listItems []string) {
	scan := rawHTML
	if len(scan) > 256*1024 {
		scan = scan[:256*1024]
	}
	lower := asciiLowerExtractString(scan)
	if idx := strings.Index(lower, "<main"); idx >= 0 {
		if end := strings.Index(lower[idx:], "</main>"); end > 0 {
			scan = scan[idx : idx+end+7]
		}
	}
	seen := make(map[string]bool)
	matches := wave3EduScanTags(scan, 250)
	for _, m := range matches {
		txt := wave3EduCleanText(m.Inner)
		if len(txt) < 4 || len(txt) > 800 || seen[txt] {
			continue
		}
		seen[txt] = true
		switch m.Tag {
		case "h1", "h2", "h3":
			if !wave3EduRxGenericHead.MatchString(txt) && len(headings) < maxSnippets {
				headings = append(headings, txt)
			}
		case "p", "article":
			if len(txt) >= 24 && len(paragraphs) < maxSnippets {
				paragraphs = append(paragraphs, txt)
			}
		case "li":
			if len(txt) >= 12 && len(listItems) < maxSnippets {
				listItems = append(listItems, txt)
			}
		}
	}
	return headings, paragraphs, listItems
}

func wave3EduExtractAnchorLinks(rawHTML, baseURL string, pathNeedles []string, limit int) []struct{ Text, URL string } {
	var out []struct{ Text, URL string }
	seen := make(map[string]bool)
	scan := rawHTML
	if len(scan) > 512*1024 {
		scan = scan[:512*1024]
	}
	pos := 0
	for pos < len(scan) && len(out) < limit {
		idx := indexFoldASCIIExtract(scan[pos:], "<a ")
		if idx < 0 {
			break
		}
		start := pos + idx
		gt := strings.IndexByte(scan[start:], '>')
		if gt < 0 {
			break
		}
		openTag := scan[start : start+gt+1]
		closeIdx := indexFoldASCIIExtract(scan[start+gt+1:], "</a>")
		pos = start + gt + 1
		if closeIdx < 0 || closeIdx > 2048 {
			continue
		}
		inner := wave3EduCleanText(scan[pos : pos+closeIdx])
		pos += closeIdx + 4
		href := wave3EduExtractAttr(openTag, "href")
		resolved := wave3EduResolveURL(href, baseURL)
		if resolved == "" || seen[resolved] {
			continue
		}
		if len(pathNeedles) > 0 {
			lowURL := strings.ToLower(resolved)
			matched := false
			for _, pn := range pathNeedles {
				if strings.Contains(lowURL, pn) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		seen[resolved] = true
		if inner == "" {
			inner = resolved
		}
		out = append(out, struct{ Text, URL string }{Text: inner, URL: resolved})
	}
	return out
}

func wave3EduRenderBulletsAndSections(title string, bullets []string, sections []string) string {
	var sb strings.Builder
	if title != "" {
		sb.WriteString("# ")
		sb.WriteString(escapeDeclMarkdownBrackets(title))
		sb.WriteString("\n\n")
	}
	for _, b := range bullets {
		if strings.TrimSpace(b) != "" {
			sb.WriteString(b)
			sb.WriteByte('\n')
		}
	}
	if len(bullets) > 0 && len(sections) > 0 {
		sb.WriteByte('\n')
	}
	for _, sec := range sections {
		if strings.TrimSpace(sec) != "" {
			sb.WriteString(sec)
			sb.WriteString("\n\n")
		}
	}
	return strings.TrimSpace(sb.String())
}

// ── #217 Finalsite HTML Extractor ─────────────────────────────────────────────────────────────────

func wave3EduExtractFinalsiteHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if len(rawHTML) > wave3EduMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3EduMaxHTMLBytes)
	}
	if !containsAnyFoldASCIIExtract(rawHTML, "finalsite", "/fs/", "fselement", "fscalendar", "fsresource", "fsnews", "resources.finalsite.net", "fspage") {
		return nil
	}

	title, siteName := wave3EduExtractBestHeadingAndPageTitle(rawHTML)
	if rawPageTitle := wave3EduCleanText(extractTitleLinearQuick(rawHTML)); rawPageTitle != "" && len(rawPageTitle) <= 220 &&
		!wave3EduRxGenericHead.MatchString(rawPageTitle) && strings.Contains(rawPageTitle, title) && rawPageTitle != title {
		title = rawPageTitle
	}
	desc := wave3EduExtractMeta(rawHTML, "description")
	if desc == "" {
		desc = wave3EduExtractMeta(rawHTML, "og:description")
	}

	var records []map[string]any
	var links []string
	var eventLines []string
	var newsLines []string
	var resourceLines []string

	// 1. JSON-LD events / news / school metadata
	if hasJSONLDScriptToken(rawHTML) {
		for _, ent := range flattenJsonLdEntitiesFullDocGo(rawHTML) {
			t := strings.ToLower(wave3EduPlain(ent["@type"], 80))
			switch {
			case strings.Contains(t, "school") || strings.Contains(t, "educationalorganization") || strings.Contains(t, "organization"):
				if siteName == "" {
					siteName = wave3EduPlain(ent["name"], 160)
				}
			case strings.Contains(t, "event"):
				evName := wave3EduPlain(ent["name"], 180)
				evDate := wave3EduFirstNonEmpty(wave3EduValidateISODate(wave3EduPlain(ent["startDate"], 64)), wave3EduPlain(ent["startDate"], 64))
				evURL := SanitizeSchemaHTTPSURL(ent["url"], baseURL)
				if evName != "" && len(records) < wave3EduMaxRecords {
					rec := map[string]any{"kind": "event", "title": evName}
					if evDate != "" {
						rec["date"] = evDate
					}
					if evURL != "" {
						rec["url"] = evURL
						links = append(links, evURL)
					}
					records = append(records, rec)
					eventLines = append(eventLines, fmt.Sprintf("- **%s**%s", escapeDeclMarkdownBrackets(evName), func() string {
						if evDate != "" {
							return " (" + evDate + ")"
						}
						return ""
					}()))
				}
			case strings.Contains(t, "article"):
				nTitle := wave3EduPlain(ent["headline"], 180)
				if nTitle == "" {
					nTitle = wave3EduPlain(ent["name"], 180)
				}
				nDate := wave3EduValidateISODate(wave3EduPlain(ent["datePublished"], 64))
				if nTitle != "" && len(records) < wave3EduMaxRecords {
					rec := map[string]any{"kind": "news", "title": nTitle}
					if nDate != "" {
						rec["date"] = nDate
					}
					records = append(records, rec)
					newsLines = append(newsLines, "- "+escapeDeclMarkdownBrackets(nTitle))
				}
			}
		}
	}

	// 2. Finalsite Calendar blocks (fsCalendarEvent / fsEvent)
	for _, blk := range wave3EduExtractBalancedDivsByClass(rawHTML, "fsCalendarEvent", 20) {
		evTitle := ""
		for _, m := range wave3EduScanTags(blk, 12) {
			txt := wave3EduCleanText(m.Inner)
			if txt != "" && len(txt) <= 200 {
				evTitle = txt
				break
			}
		}
		if evTitle == "" {
			evTitle = wave3EduCleanText(blk)
		}
		if len(evTitle) > 180 {
			evTitle = evTitle[:180]
		}
		evLinks := wave3EduExtractAnchorLinks(blk, baseURL, nil, 1)
		evURL := ""
		if len(evLinks) > 0 {
			evURL = evLinks[0].URL
			if evLinks[0].Text != "" && len(evLinks[0].Text) <= 180 {
				evTitle = evLinks[0].Text
			}
			links = append(links, evURL)
		}
		if evTitle != "" && len(records) < wave3EduMaxRecords {
			rec := map[string]any{"kind": "event", "title": evTitle}
			if evURL != "" {
				rec["url"] = evURL
			}
			records = append(records, rec)
			eventLines = append(eventLines, "- "+escapeDeclMarkdownBrackets(evTitle))
		}
	}

	// 3. Finalsite News / Post blocks
	for _, blk := range wave3EduExtractBalancedDivsByClass(rawHTML, "fsPost", 15) {
		nLinks := wave3EduExtractAnchorLinks(blk, baseURL, nil, 1)
		nTitle := ""
		nURL := ""
		if len(nLinks) > 0 {
			nTitle = nLinks[0].Text
			nURL = nLinks[0].URL
			links = append(links, nURL)
		}
		if nTitle == "" {
			nTitle = wave3EduCleanText(blk)
		}
		if len(nTitle) > 180 {
			nTitle = nTitle[:180]
		}
		if nTitle != "" && len(records) < wave3EduMaxRecords {
			rec := map[string]any{"kind": "news", "title": nTitle}
			if nURL != "" {
				rec["url"] = nURL
			}
			records = append(records, rec)
			newsLines = append(newsLines, "- "+escapeDeclMarkdownBrackets(nTitle))
		}
	}

	// 4. Calendar event & resource links
	for _, l := range wave3EduExtractAnchorLinks(rawHTML, baseURL, []string{"/calendar/event-details/", "/fs/resource-manager/view/", "/fs/pages/"}, 25) {
		links = append(links, l.URL)
		if strings.Contains(strings.ToLower(l.URL), "/resource-manager/") {
			resourceLines = append(resourceLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(l.Text), l.URL))
			if len(records) < wave3EduMaxRecords {
				records = append(records, map[string]any{"kind": "resource", "title": l.Text, "url": l.URL})
			}
		} else if strings.Contains(strings.ToLower(l.URL), "/event-details/") && len(eventLines) < 15 {
			eventLines = append(eventLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(l.Text), l.URL))
			if len(records) < wave3EduMaxRecords {
				records = append(records, map[string]any{"kind": "event", "title": l.Text, "url": l.URL})
			}
		}
	}

	headings, paras, items := wave3EduExtractDOMSnippets(rawHTML, 15)
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	if title == "" && desc == "" && len(records) == 0 && len(paras) == 0 {
		return nil
	}

	var bullets []string
	if siteName != "" {
		bullets = append(bullets, "- **Organization**: "+escapeDeclMarkdownBrackets(siteName))
	}
	bullets = append(bullets, "- **Platform**: Finalsite")
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}

	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(eventLines) > 0 {
		sections = append(sections, "## Calendar Events\n\n"+strings.Join(eventLines, "\n"))
	}
	if len(newsLines) > 0 {
		sections = append(sections, "## News & Announcements\n\n"+strings.Join(newsLines, "\n"))
	}
	if len(resourceLines) > 0 {
		sections = append(sections, "## Resources\n\n"+strings.Join(resourceLines, "\n"))
	}
	if len(eventLines) == 0 && len(newsLines) == 0 && len(paras) > 0 {
		sections = append(sections, "## Page Content\n\n"+strings.Join(paras, "\n\n"))
	} else if len(eventLines) == 0 && len(newsLines) == 0 && len(items) > 0 {
		var itemLines []string
		for _, it := range items {
			itemLines = append(itemLines, "- "+escapeDeclMarkdownBrackets(it))
		}
		sections = append(sections, "## Highlights\n\n"+strings.Join(itemLines, "\n"))
	}

	md := wave3EduRenderBulletsAndSections(title, bullets, sections)
	if md == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

// ── #218 Blackboard WCM / SchoolMessenger Presence HTML Extractor ─────────────────────────────────

func wave3EduExtractBlackboardWCMHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if len(rawHTML) > wave3EduMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3EduMaxHTMLBytes)
	}
	// Strictly exclude Finalsite /fs/ migrated districts across the full bounded HTML to avoid cross-platform collision.
	if containsAnyFoldASCIIExtract(rawHTML, "/fs/", "fselement", "fscalendar", "resources.finalsite.net", "finalsite") {
		return nil
	}
	lowerProbe := wave3EduLowerProbe(rawHTML, 180_000)
	hasMarker := wave3EduContainsAny(lowerProbe,
		"sw-content-layout",
		"schoolwires",
		"cs-calendar",
		"schoolmessenger",
		"sw-calendar",
		"sw-module",
		"ui-article",
		"/media/filter/news",
	) || (strings.Contains(lowerProbe, "blackboard") && wave3EduContainsAny(lowerProbe, "wcm", "school", "district", "calendar", "staff"))
	if !hasMarker {
		return nil
	}

	title, siteName := wave3EduExtractBestHeadingAndPageTitle(rawHTML)
	if rawPageTitle := wave3EduCleanText(extractTitleLinearQuick(rawHTML)); rawPageTitle != "" && len(rawPageTitle) <= 220 &&
		!wave3EduRxGenericHead.MatchString(rawPageTitle) && strings.Contains(rawPageTitle, title) && rawPageTitle != title {
		title = rawPageTitle
	}
	desc := wave3EduExtractMeta(rawHTML, "description")
	platformLabel := "Blackboard WCM"
	if wave3EduContainsAny(lowerProbe, "schoolmessenger", "cs-calendar", "/media/filter/news") {
		platformLabel = "SchoolMessenger Presence"
	}

	var records []map[string]any
	var links []string
	var itemLines []string

	if hasJSONLDScriptToken(rawHTML) {
		for _, ent := range flattenJsonLdEntitiesFullDocGo(rawHTML) {
			t := strings.ToLower(wave3EduPlain(ent["@type"], 80))
			if strings.Contains(t, "educationalorganization") || strings.Contains(t, "school") {
				if siteName == "" {
					siteName = wave3EduPlain(ent["name"], 160)
				}
			} else if strings.Contains(t, "event") || strings.Contains(t, "article") {
				n := wave3EduFirstNonEmpty(wave3EduPlain(ent["name"], 180), wave3EduPlain(ent["headline"], 180))
				if n != "" && len(records) < wave3EduMaxRecords {
					rec := map[string]any{"title": n}
					if dt := wave3EduValidateISODate(wave3EduPlain(ent["startDate"], 64)); dt != "" {
						rec["date"] = dt
					}
					records = append(records, rec)
					itemLines = append(itemLines, "- "+escapeDeclMarkdownBrackets(n))
				}
			}
		}
	}

	for _, className := range []string{"ui-article", "sw-calendar-block", "cs-calendar", "news-item", "staff-member"} {
		for _, blk := range wave3EduExtractBalancedDivsByClass(rawHTML, className, 12) {
			txt := wave3EduCleanText(blk)
			if len(txt) < 8 {
				continue
			}
			if len(txt) > 220 {
				txt = txt[:220]
			}
			bLinks := wave3EduExtractAnchorLinks(blk, baseURL, nil, 1)
			rec := map[string]any{"kind": className, "title": txt}
			if len(bLinks) > 0 {
				rec["url"] = bLinks[0].URL
				links = append(links, bLinks[0].URL)
			}
			if len(records) < wave3EduMaxRecords {
				records = append(records, rec)
			}
			itemLines = append(itemLines, "- "+escapeDeclMarkdownBrackets(txt))
		}
	}

	headings, paras, domItems := wave3EduExtractDOMSnippets(rawHTML, 15)
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	if title == "" && len(records) == 0 && len(paras) == 0 {
		return nil
	}

	var bullets []string
	if siteName != "" {
		bullets = append(bullets, "- **District / School**: "+escapeDeclMarkdownBrackets(siteName))
	}
	bullets = append(bullets, "- **Platform**: "+platformLabel)
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}

	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(itemLines) > 0 {
		sections = append(sections, "## Announcements & Events\n\n"+strings.Join(itemLines, "\n"))
	} else if len(paras) > 0 {
		sections = append(sections, "## Page Content\n\n"+strings.Join(paras, "\n\n"))
	} else if len(domItems) > 0 {
		var dLines []string
		for _, di := range domItems {
			dLines = append(dLines, "- "+escapeDeclMarkdownBrackets(di))
		}
		sections = append(sections, "## Highlights\n\n"+strings.Join(dLines, "\n"))
	}

	md := wave3EduRenderBulletsAndSections(title, bullets, sections)
	if md == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

// ── #219 Edlio & Apptegy Thrillshare HTML Extractor ───────────────────────────────────────────────

func wave3EduExtractEdlioThrillshareHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := wave3EduLowerProbe(rawHTML, 180_000)
	isEdlio := wave3EduContainsAny(lowerProbe, "edlio", "edliocdn", "/apps/news/", "/apps/events/", "school_news_app")
	isApptegy := wave3EduContainsAny(lowerProbe, "apptegy", "thrillshare", "cmsv2-static-cdn-prod.apptegy.net")
	if !isEdlio && !isApptegy {
		return nil
	}

	headProbe := rawHTML
	if len(headProbe) > 131_072 {
		headProbe = truncateUTF8SafeFullDocGo(headProbe, 131_072)
	}
	slimHTML := stripScriptsAndStylesDeclHTML(rawHTML)
	if len(slimHTML) > 393_216 {
		slimHTML = truncateUTF8SafeFullDocGo(slimHTML, 393_216)
	}
	slimLower := asciiLowerExtractString(slimHTML)

	title, siteName := wave3EduExtractBestHeadingAndPageTitle(headProbe)
	if rawPageTitle := wave3EduCleanText(extractTitleLinearQuick(headProbe)); rawPageTitle != "" && len(rawPageTitle) <= 220 &&
		!wave3EduRxGenericHead.MatchString(rawPageTitle) && strings.Contains(rawPageTitle, title) && rawPageTitle != title {
		title = rawPageTitle
	}
	desc := wave3EduExtractMeta(headProbe, "description")
	platformLabel := "Edlio"
	if isApptegy && !isEdlio {
		platformLabel = "Apptegy Thrillshare"
	} else if isApptegy && isEdlio {
		platformLabel = "Edlio / Apptegy Thrillshare"
	}

	var records []map[string]any
	var links []string
	var feedLines []string

	for _, className := range []string{"news-article", "article-card", "live-feed", "event-item", "news-item"} {
		if !strings.Contains(slimLower, className) {
			continue
		}
		for _, blk := range wave3EduExtractBalancedDivsByClass(slimHTML, className, 15) {
			txt := wave3EduCleanText(blk)
			if len(txt) < 8 {
				continue
			}
			if len(txt) > 220 {
				txt = txt[:220]
			}
			bLinks := wave3EduExtractAnchorLinks(blk, baseURL, nil, 1)
			rec := map[string]any{"kind": className, "title": txt}
			if len(bLinks) > 0 {
				rec["url"] = bLinks[0].URL
				links = append(links, bLinks[0].URL)
				if bLinks[0].Text != "" && len(bLinks[0].Text) <= 180 {
					rec["title"] = bLinks[0].Text
				}
			}
			if len(records) < wave3EduMaxRecords {
				records = append(records, rec)
			}
			feedLines = append(feedLines, "- "+escapeDeclMarkdownBrackets(txt))
		}
	}

	for _, l := range wave3EduExtractAnchorLinks(slimHTML, baseURL, []string{"/apps/news/", "/apps/events/", "/o/", "/article/", "/events"}, 20) {
		links = append(links, l.URL)
		if len(feedLines) < 20 && len(l.Text) >= 6 {
			feedLines = append(feedLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(l.Text), l.URL))
			if len(records) < wave3EduMaxRecords {
				records = append(records, map[string]any{"kind": "link", "title": l.Text, "url": l.URL})
			}
		}
	}

	headings, paras, domItems := wave3EduExtractDOMSnippets(slimHTML, 15)
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	if title == "" && len(records) == 0 && len(paras) == 0 && len(domItems) == 0 {
		return nil
	}

	var bullets []string
	if siteName != "" {
		bullets = append(bullets, "- **District / School**: "+escapeDeclMarkdownBrackets(siteName))
	}
	bullets = append(bullets, "- **Platform**: "+platformLabel)
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}

	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(feedLines) > 0 {
		sections = append(sections, "## News & Feed Items\n\n"+strings.Join(feedLines, "\n"))
	}
	if len(paras) > 0 {
		sections = append(sections, "## Content\n\n"+strings.Join(paras, "\n\n"))
	} else if len(feedLines) == 0 && len(domItems) > 0 {
		var dLines []string
		for _, di := range domItems {
			dLines = append(dLines, "- "+escapeDeclMarkdownBrackets(di))
		}
		sections = append(sections, "## Items\n\n"+strings.Join(dLines, "\n"))
	}

	md := wave3EduRenderBulletsAndSections(title, bullets, sections)
	if md == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

// ── #220 Acalog HTML Extractor ────────────────────────────────────────────────────────────────────

func wave3EduExtractAcalogHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowURL := strings.ToLower(baseURL)
	// Avoid Acalog /ajax/, /portfolio.php, /search_advanced.php routes disallowed by robots.txt
	if strings.Contains(lowURL, "/ajax/") || strings.Contains(lowURL, "/portfolio.php") || strings.Contains(lowURL, "/search_advanced.php") {
		return nil
	}
	lowerProbe := wave3EduLowerProbe(rawHTML, 180_000)
	if wave3EduContainsAny(lowerProbe, "coursedog", "courseleaf") {
		return nil
	}
	hasMarker := wave3EduContainsAny(lowerProbe, "acalog", "acalog-clients", "preview_course_nopop", "preview_course.php", "preview_program.php", "block_content") ||
		(strings.Contains(lowerProbe, "catoid=") && wave3EduContainsAny(lowerProbe, "coid=", "navoid=", "poid="))
	if !hasMarker {
		return nil
	}
	if wave3EduContainsAny(lowerProbe, "invalid catoid", "invalid coid", "course could not be found", "catalog could not be found") {
		return nil
	}

	title, siteName := wave3EduExtractBestHeadingAndPageTitle(rawHTML)
	if courseH1 := wave3EduExtractBalancedByIDOrTag(rawHTML, "course_preview_title"); courseH1 != "" {
		title = courseH1
	}

	var records []map[string]any
	var links []string
	var courseLinks []string
	for _, l := range wave3EduExtractAnchorLinks(rawHTML, baseURL, []string{"preview_course", "preview_program", "content.php"}, 25) {
		links = append(links, l.URL)
		if strings.Contains(strings.ToLower(l.URL), "preview_course") && len(l.Text) >= 3 {
			courseLinks = append(courseLinks, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(l.Text), l.URL))
			if len(records) < wave3EduMaxRecords {
				rec := map[string]any{"kind": "course", "title": l.Text, "url": l.URL}
				if cm := wave3EduRxCourseCode.FindStringSubmatch(l.Text); len(cm) == 2 {
					rec["courseCode"] = cm[1]
				}
				records = append(records, rec)
			}
		}
	}

	headings, paras, items := wave3EduExtractDOMSnippets(rawHTML, 20)
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	if title == "" && len(paras) == 0 && len(courseLinks) == 0 {
		return nil
	}

	var bullets []string
	if siteName != "" {
		bullets = append(bullets, "- **Catalog**: "+escapeDeclMarkdownBrackets(siteName))
	}
	if cm := wave3EduRxCourseCode.FindStringSubmatch(title); len(cm) == 2 {
		bullets = append(bullets, "- **Course Code**: `"+cm[1]+"`")
	}
	joinedProse := strings.Join(paras, " ")
	if cr := wave3EduRxAcalogCredits.FindStringSubmatch(joinedProse); len(cr) == 2 {
		bullets = append(bullets, "- **Credits**: "+cr[1])
	} else if cr := wave3EduRxCourseCredits.FindStringSubmatch(title); len(cr) == 2 {
		bullets = append(bullets, "- **Credits**: "+cr[1])
	}
	bullets = append(bullets, "- **Platform**: Acalog")

	var sections []string
	if len(paras) > 0 {
		sections = append(sections, "## Description\n\n"+strings.Join(paras, "\n\n"))
	}
	if len(courseLinks) > 0 {
		sections = append(sections, "## Catalog Courses\n\n"+strings.Join(courseLinks, "\n"))
	} else if len(items) > 0 {
		var iLines []string
		for _, it := range items {
			iLines = append(iLines, "- "+escapeDeclMarkdownBrackets(it))
		}
		sections = append(sections, "## Requirements & Navigation\n\n"+strings.Join(iLines, "\n"))
	}

	md := wave3EduRenderBulletsAndSections(title, bullets, sections)
	if md == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

func wave3EduExtractBalancedByIDOrTag(rawHTML, idAttr string) string {
	needle := strings.ToLower(idAttr)
	pos := 0
	for pos < len(rawHTML) {
		idx := indexFoldASCIIExtract(rawHTML[pos:], needle)
		if idx < 0 {
			return ""
		}
		hit := pos + idx
		openStart := strings.LastIndexByte(rawHTML[:hit], '<')
		if openStart < 0 || hit-openStart > 300 {
			pos = hit + len(needle)
			continue
		}
		gt := strings.IndexByte(rawHTML[openStart:], '>')
		if gt < 0 || openStart+gt < hit {
			pos = hit + len(needle)
			continue
		}
		openTag := rawHTML[openStart : openStart+gt+1]
		if !strings.EqualFold(wave3EduExtractAttr(openTag, "id"), idAttr) {
			pos = hit + len(needle)
			continue
		}
		// Determine tag name
		tagFields := strings.Fields(openTag[1 : len(openTag)-1])
		if len(tagFields) == 0 {
			return ""
		}
		tagName := strings.ToLower(tagFields[0])
		openTok := "<" + tagName
		closeTok := "</" + tagName
		depth := 1
		cur := openStart + gt + 1
		endPos := -1
		for cur < len(rawHTML) && cur-openStart < 32768 {
			nextOpen := indexFoldASCIIExtract(rawHTML[cur:], openTok)
			nextClose := indexFoldASCIIExtract(rawHTML[cur:], closeTok)
			if nextClose < 0 {
				break
			}
			if nextOpen >= 0 && nextOpen < nextClose {
				// Ensure tag boundary
				afterIdx := cur + nextOpen + len(openTok)
				if afterIdx < len(rawHTML) && (rawHTML[afterIdx] == ' ' || rawHTML[afterIdx] == '>' || rawHTML[afterIdx] == '\t' || rawHTML[afterIdx] == '\n') {
					depth++
				}
				cur = afterIdx
			} else {
				depth--
				if depth == 0 {
					endPos = cur + nextClose
					break
				}
				cur += nextClose + len(closeTok)
			}
		}
		if endPos > openStart+gt+1 {
			return wave3EduCleanText(rawHTML[openStart+gt+1 : endPos])
		}
		return ""
	}
	return ""
}

// ── #222 Coursedog JSON & Nuxt SSR HTML Extractor ─────────────────────────────────────────────────

func wave3EduFormatCoursedogJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var items []map[string]any
	title := "Coursedog Catalog"
	switch v := parsed.(type) {
	case map[string]any:
		if errMsg := wave3EduPlain(v["error"], 120); errMsg != "" {
			return nil, false
		}
		if statusNum, ok := v["statusCode"].(json.Number); ok {
			if code, err := statusNum.Int64(); err == nil && code >= 400 {
				return nil, false
			}
		}
		for _, arrKey := range []string{"data", "courses", "results", "items"} {
			if arr, ok := v[arrKey].([]any); ok {
				for _, el := range arr {
					if m, ok := el.(map[string]any); ok {
						items = append(items, m)
					}
				}
				break
			}
		}
		if len(items) == 0 && (v["code"] != nil || v["name"] != nil || v["courseNumber"] != nil) {
			items = append(items, v)
		}
	case []any:
		for _, el := range v {
			if m, ok := el.(map[string]any); ok {
				items = append(items, m)
			}
		}
	}
	if len(items) == 0 {
		return nil, false
	}
	var records []map[string]any
	var rows []string
	for _, it := range items {
		code := wave3EduFirstNonEmpty(wave3EduPlain(it["code"], 40), strings.TrimSpace(wave3EduPlain(it["subjectCode"], 20)+" "+wave3EduPlain(it["courseNumber"], 20)))
		name := wave3EduFirstNonEmpty(wave3EduPlain(it["longName"], 180), wave3EduPlain(it["name"], 180), wave3EduPlain(it["title"], 180))
		if name == "" && code == "" {
			continue
		}
		credits := ""
		if cMap, ok := it["credits"].(map[string]any); ok {
			if numMap, ok := cMap["creditHours"].(map[string]any); ok {
				credits = wave3EduFirstNonEmpty(wave3EduPlain(numMap["min"], 20), wave3EduPlain(numMap["value"], 20))
			} else {
				credits = wave3EduFirstNonEmpty(wave3EduPlain(cMap["min"], 20), wave3EduPlain(cMap["value"], 20))
			}
		} else {
			credits = wave3EduPlain(it["credits"], 20)
		}
		desc := wave3EduPlain(it["description"], 500)
		rec := map[string]any{"code": code, "name": name}
		if credits != "" {
			rec["credits"] = credits
		}
		if desc != "" {
			rec["description"] = desc
		}
		if len(records) < wave3EduMaxRecords {
			records = append(records, rec)
		}
		rows = append(rows, fmt.Sprintf("| `%s` | %s | %s |", wave3EduFirstNonEmpty(code, "-"), escapeDeclMarkdownBrackets(wave3EduFirstNonEmpty(name, code)), wave3EduFirstNonEmpty(credits, "-")))
	}
	if len(records) == 0 {
		return nil, false
	}
	if len(records) == 1 {
		title = wave3EduFirstNonEmpty(wave3EduPlain(records[0]["code"], 40)+" — "+wave3EduPlain(records[0]["name"], 180), wave3EduPlain(records[0]["name"], 180))
	} else {
		title = fmt.Sprintf("Coursedog Catalog (%d courses)", len(records))
	}
	bullets := []string{"- **Platform**: Coursedog"}
	if origURL != "" {
		bullets = append(bullets, "- **Source**: "+origURL)
	}
	table := "## Courses\n\n| Code | Name | Credits |\n|---|---|---|\n" + strings.Join(rows, "\n")
	md := wave3EduRenderBulletsAndSections(title, bullets, []string{table})
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Records:  records,
	}, true
}

func wave3EduExtractCoursedogHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := wave3EduLowerProbe(rawHTML, 256*1024)
	if !wave3EduContainsAny(lowerProbe, "coursedog", "static.catalog.prod.coursedog.com", "app.coursedog.com") {
		return nil
	}

	title, siteName := wave3EduExtractBestHeadingAndPageTitle(rawHTML)
	if rawPageTitle := wave3EduCleanText(extractTitleLinearQuick(rawHTML)); rawPageTitle != "" && len(rawPageTitle) <= 220 &&
		!wave3EduRxGenericHead.MatchString(rawPageTitle) && strings.Contains(rawPageTitle, title) && rawPageTitle != title {
		title = rawPageTitle
	}
	desc := wave3EduExtractMeta(rawHTML, "description")

	var records []map[string]any
	var links []string
	var courseLines []string

	// 1. Inspect SSR __NUXT_DATA__ payload if present
	if nuxtRaw := wave3EduExtractScriptByID(rawHTML, "__NUXT_DATA__"); nuxtRaw != "" && len(nuxtRaw) <= 1024*1024 {
		if parsed, ok := decodeJSONWithNumbers([]byte(nuxtRaw)); ok {
			if arr, isArr := parsed.([]any); isArr {
				wave3EduScanNuxtDataForCoursedog(arr, &records, &courseLines)
			}
		}
	}

	// 2. Rendered catalog DOM (course cards/rows, headings, links)
	for _, l := range wave3EduExtractAnchorLinks(rawHTML, baseURL, []string{"/courses/", "/programs/", "/departments/", "/course/"}, 25) {
		links = append(links, l.URL)
		if len(l.Text) >= 4 && len(records) < wave3EduMaxRecords {
			rec := map[string]any{"kind": "catalog_item", "title": l.Text, "url": l.URL}
			if cm := wave3EduRxCourseCode.FindStringSubmatch(l.Text); len(cm) == 2 {
				rec["courseCode"] = cm[1]
			}
			records = append(records, rec)
			courseLines = append(courseLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(l.Text), l.URL))
		}
	}

	headings, paras, domItems := wave3EduExtractDOMSnippets(rawHTML, 20)
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	if len(records) == 0 && len(paras) == 0 && len(domItems) == 0 {
		return nil
	}
	if title == "" {
		title = wave3EduFirstNonEmpty(siteName, "Coursedog Catalog")
	}

	var bullets []string
	if siteName != "" {
		bullets = append(bullets, "- **Institution**: "+escapeDeclMarkdownBrackets(siteName))
	}
	bullets = append(bullets, "- **Platform**: Coursedog")
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}

	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(courseLines) > 0 {
		sections = append(sections, "## Catalog Entries\n\n"+strings.Join(courseLines, "\n"))
	}
	if len(paras) > 0 {
		sections = append(sections, "## Overview\n\n"+strings.Join(paras, "\n\n"))
	} else if len(courseLines) == 0 && len(domItems) > 0 {
		var dLines []string
		for _, di := range domItems {
			dLines = append(dLines, "- "+escapeDeclMarkdownBrackets(di))
		}
		sections = append(sections, "## Catalog Items\n\n"+strings.Join(dLines, "\n"))
	}

	md := wave3EduRenderBulletsAndSections(title, bullets, sections)
	if md == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

func wave3EduScanNuxtDataForCoursedog(arr []any, records *[]map[string]any, lines *[]string) {
	resolveStr := func(v any) string {
		switch idx := v.(type) {
		case json.Number:
			if i, err := idx.Int64(); err == nil && i >= 0 && int(i) < len(arr) {
				if s, ok := arr[int(i)].(string); ok {
					return strings.TrimSpace(s)
				}
			}
		case string:
			return strings.TrimSpace(idx)
		}
		return ""
	}
	seen := make(map[string]bool)
	for _, item := range arr {
		if len(*records) >= wave3EduMaxRecords {
			break
		}
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		code := wave3EduFirstNonEmpty(resolveStr(m["code"]), resolveStr(m["courseNumber"]))
		name := wave3EduFirstNonEmpty(resolveStr(m["longName"]), resolveStr(m["name"]), resolveStr(m["title"]))
		if code == "" || name == "" || len(code) > 32 || len(name) > 200 {
			continue
		}
		// Ensure code looks like a course code (contains a digit)
		hasDigit := false
		for i := 0; i < len(code); i++ {
			if code[i] >= '0' && code[i] <= '9' {
				hasDigit = true
				break
			}
		}
		if !hasDigit || seen[code+"|"+name] {
			continue
		}
		seen[code+"|"+name] = true
		rec := map[string]any{"kind": "course", "courseCode": code, "title": name}
		if desc := resolveStr(m["description"]); desc != "" && len(desc) <= 600 {
			rec["description"] = desc
		}
		*records = append(*records, rec)
		*lines = append(*lines, fmt.Sprintf("- **%s** — %s", escapeDeclMarkdownBrackets(code), escapeDeclMarkdownBrackets(name)))
	}
}

// ── #223 Canvas LMS Public Courses JSON & HTML Extractor ──────────────────────────────────────────

func wave3EduFormatCanvasCourseJSON(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	_ = params
	var courses []map[string]any
	switch v := parsed.(type) {
	case map[string]any:
		if v["errors"] != nil || strings.EqualFold(wave3EduPlain(v["status"], 40), "unauthorized") {
			return nil, false
		}
		if v["name"] != nil || v["course_code"] != nil {
			courses = append(courses, v)
		}
	case []any:
		for _, el := range v {
			if m, ok := el.(map[string]any); ok && (m["name"] != nil || m["course_code"] != nil) {
				courses = append(courses, m)
			}
		}
	}
	if len(courses) == 0 {
		return nil, false
	}

	var records []map[string]any
	var sections []string
	for _, c := range courses {
		name := wave3EduPlain(c["name"], 200)
		code := wave3EduPlain(c["course_code"], 60)
		if name == "" && code == "" {
			continue
		}
		rec := map[string]any{"name": name}
		if code != "" {
			rec["courseCode"] = code
		}
		if id := wave3EduPlain(c["id"], 40); id != "" {
			rec["courseId"] = id
		}
		if startAt := wave3EduValidateISODate(wave3EduPlain(c["start_at"], 64)); startAt != "" {
			rec["startAt"] = startAt
		}
		if endAt := wave3EduValidateISODate(wave3EduPlain(c["end_at"], 64)); endAt != "" {
			rec["endAt"] = endAt
		}
		if wf := wave3EduPlain(c["workflow_state"], 40); wf != "" {
			rec["workflowState"] = wf
		}
		if len(records) < wave3EduMaxRecords {
			records = append(records, rec)
		}

		var sb strings.Builder
		if len(courses) > 1 {
			sb.WriteString("### " + escapeDeclMarkdownBrackets(wave3EduFirstNonEmpty(name, code)) + "\n\n")
		}
		if code != "" {
			sb.WriteString("- **Course Code**: `" + code + "`\n")
		}
		if term, ok := c["term"].(map[string]any); ok {
			if tName := wave3EduPlain(term["name"], 120); tName != "" {
				sb.WriteString("- **Term**: " + escapeDeclMarkdownBrackets(tName) + "\n")
			}
		}
		if wf := wave3EduPlain(c["workflow_state"], 40); wf != "" {
			sb.WriteString("- **State**: " + wf + "\n")
		}
		if sylHTML, ok := c["syllabus_body"].(string); ok && strings.TrimSpace(sylHTML) != "" {
			if sylClean := wave3EduCleanText(sylHTML); sylClean != "" {
				if len(sylClean) > 4000 {
					sylClean = sylClean[:4000]
				}
				sb.WriteString("\n## Syllabus\n\n" + sylClean + "\n")
			}
		}
		sections = append(sections, strings.TrimSpace(sb.String()))
	}
	if len(records) == 0 {
		return nil, false
	}
	title := wave3EduPlain(courses[0]["name"], 200)
	if len(courses) > 1 {
		title = fmt.Sprintf("Canvas Public Courses (%d)", len(courses))
	}
	bullets := []string{"- **Platform**: Canvas LMS"}
	if origURL != "" {
		bullets = append(bullets, "- **Source**: "+origURL)
	}
	md := wave3EduRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Records:  records,
	}, true
}

func wave3EduExtractCanvasPublicHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowURL := strings.ToLower(baseURL)
	if wave3EduContainsAny(lowURL, "/login/saml", "/login/canvas", "/login/ldap", "/idp/", "/shibboleth", "/adfs/", "/saml2/") {
		return nil
	}
	lowerProbe := wave3EduLowerProbe(rawHTML, 180_000)
	if !wave3EduContainsAny(lowerProbe, "instructure", "ic-app-main", `class="ic-app`, `class='ic-app`, "course_syllabus", "env.course", "canvas commons", "lor.instructure.com") {
		return nil
	}
	if wave3EduContainsAny(lowerProbe, "samlrequest", "samlresponse", "log in to canvas", "free-for-teacher platform") {
		return nil
	}

	title, siteName := wave3EduExtractBestHeadingAndPageTitle(rawHTML)
	if rawPageTitle := wave3EduCleanText(extractTitleLinearQuick(rawHTML)); rawPageTitle != "" && len(rawPageTitle) <= 220 &&
		!wave3EduRxGenericHead.MatchString(rawPageTitle) && strings.Contains(rawPageTitle, title) && rawPageTitle != title {
		title = rawPageTitle
	}
	desc := wave3EduExtractMeta(rawHTML, "description")
	syllabus := wave3EduExtractBalancedByIDOrTag(rawHTML, "course_syllabus")
	if syllabus == "" {
		if divs := wave3EduExtractBalancedDivsByClass(rawHTML, "show-content", 1); len(divs) > 0 {
			syllabus = wave3EduCleanText(divs[0])
		}
	}
	headings, paras, items := wave3EduExtractDOMSnippets(rawHTML, 15)
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	if title == "" && syllabus == "" && len(paras) == 0 {
		return nil
	}

	var bullets []string
	if siteName != "" {
		bullets = append(bullets, "- **Institution / Portal**: "+escapeDeclMarkdownBrackets(siteName))
	}
	bullets = append(bullets, "- **Platform**: Canvas LMS")
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}

	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if syllabus != "" {
		sections = append(sections, "## Syllabus\n\n"+syllabus)
	} else if len(paras) > 0 {
		sections = append(sections, "## Course Overview\n\n"+strings.Join(paras, "\n\n"))
	} else if len(items) > 0 {
		var iLines []string
		for _, it := range items {
			iLines = append(iLines, "- "+escapeDeclMarkdownBrackets(it))
		}
		sections = append(sections, "## Modules & Resources\n\n"+strings.Join(iLines, "\n"))
	}

	md := wave3EduRenderBulletsAndSections(title, bullets, sections)
	if md == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
	}
}

// ── #224 edX & Coursera JSON & HTML Extractor ─────────────────────────────────────────────────────

func wave3EduFormatEdxCourseJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	if m["detail"] != nil || m["error_code"] != nil {
		return nil, false
	}
	var items []map[string]any
	if arr, ok := m["results"].([]any); ok {
		for _, el := range arr {
			if cm, ok := el.(map[string]any); ok {
				items = append(items, cm)
			}
		}
	} else if m["name"] != nil || m["id"] != nil {
		items = append(items, m)
	}
	if len(items) == 0 {
		return nil, false
	}

	var records []map[string]any
	var sections []string
	for _, c := range items {
		name := wave3EduPlain(c["name"], 200)
		if name == "" {
			continue
		}
		cid := wave3EduPlain(c["id"], 120)
		org := wave3EduPlain(c["org"], 80)
		num := wave3EduPlain(c["number"], 60)
		effort := wave3EduPlain(c["effort"], 80)
		pacing := wave3EduPlain(c["pacing"], 40)
		start := wave3EduValidateISODate(wave3EduPlain(c["start"], 64))
		end := wave3EduValidateISODate(wave3EduPlain(c["end"], 64))
		shortDesc := wave3EduPlain(c["short_description"], 800)

		rec := map[string]any{"name": name}
		if cid != "" {
			rec["courseId"] = cid
		}
		if org != "" {
			rec["org"] = org
		}
		if num != "" {
			rec["courseNumber"] = num
		}
		if start != "" {
			rec["start"] = start
		}
		if end != "" {
			rec["end"] = end
		}
		if len(records) < wave3EduMaxRecords {
			records = append(records, rec)
		}

		var sb strings.Builder
		if len(items) > 1 {
			sb.WriteString("### " + escapeDeclMarkdownBrackets(name) + "\n\n")
		}
		if cid != "" {
			sb.WriteString("- **Course ID**: `" + cid + "`\n")
		}
		if org != "" {
			sb.WriteString("- **Organization**: " + escapeDeclMarkdownBrackets(org) + "\n")
		}
		if num != "" {
			sb.WriteString("- **Number**: `" + num + "`\n")
		}
		if pacing != "" {
			sb.WriteString("- **Pacing**: " + pacing + "\n")
		}
		if effort != "" {
			sb.WriteString("- **Effort**: " + effort + "\n")
		}
		if start != "" {
			sb.WriteString("- **Start**: " + start + "\n")
		}
		if shortDesc != "" {
			sb.WriteString("\n" + shortDesc + "\n")
		}
		sections = append(sections, strings.TrimSpace(sb.String()))
	}
	if len(records) == 0 {
		return nil, false
	}
	title := wave3EduPlain(items[0]["name"], 200)
	if len(items) > 1 {
		title = fmt.Sprintf("edX Courses (%d)", len(items))
	}
	bullets := []string{"- **Platform**: edX"}
	if origURL != "" {
		bullets = append(bullets, "- **Source**: "+origURL)
	}
	md := wave3EduRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: wave3EduPlain(items[0]["short_description"], 300),
		Markdown:    md,
		Records:     records,
	}, true
}

func wave3EduExtractEdxCourseraHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowerProbe := wave3EduLowerProbe(rawHTML, 180_000)
	isCoursera := strings.Contains(strings.ToLower(baseURL), "coursera.org") || strings.Contains(lowerProbe, "coursera")
	isEdx := strings.Contains(strings.ToLower(baseURL), "edx.org") || strings.Contains(lowerProbe, "edx")
	if !isCoursera && !isEdx {
		return nil
	}

	// Prefer rich Course JSON-LD if present (Coursera & edX)
	if hasJSONLDScriptToken(rawHTML) {
		if courseRes := wave3EduExtractCourseJSONLDCore(rawHTML, baseURL, extractorID); courseRes != nil {
			return courseRes
		}
	}

	title, siteName := wave3EduExtractBestHeadingAndPageTitle(rawHTML)
	if rawPageTitle := wave3EduCleanText(extractTitleLinearQuick(rawHTML)); rawPageTitle != "" && len(rawPageTitle) <= 220 &&
		!wave3EduRxGenericHead.MatchString(rawPageTitle) && strings.Contains(rawPageTitle, title) && rawPageTitle != title {
		title = rawPageTitle
	}
	desc := wave3EduExtractMeta(rawHTML, "description")
	headings, paras, items := wave3EduExtractDOMSnippets(rawHTML, 15)
	if title == "" && len(headings) > 0 {
		title = headings[0]
	}
	if title == "" && len(paras) == 0 && len(items) == 0 {
		return nil
	}
	plat := "edX"
	if isCoursera && !isEdx {
		plat = "Coursera"
	}
	var bullets []string
	if siteName != "" {
		bullets = append(bullets, "- **Platform**: "+escapeDeclMarkdownBrackets(siteName))
	} else {
		bullets = append(bullets, "- **Platform**: "+plat)
	}
	if baseURL != "" {
		bullets = append(bullets, "- **Source**: "+baseURL)
	}
	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}
	if len(paras) > 0 {
		sections = append(sections, "## Overview\n\n"+strings.Join(paras, "\n\n"))
	} else if len(items) > 0 {
		var iLines []string
		for _, it := range items {
			iLines = append(iLines, "- "+escapeDeclMarkdownBrackets(it))
		}
		sections = append(sections, "## Highlights\n\n"+strings.Join(iLines, "\n"))
	}
	md := wave3EduRenderBulletsAndSections(title, bullets, sections)
	if md == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md,
	}
}

// ── #225 Universal Schema.org Course / CourseInstance / EducationalOccupationalProgram ────────────

func wave3EduExtractSchemaCourseHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !hasJSONLDScriptToken(rawHTML) {
		return nil
	}
	lowerProbe := wave3EduLowerProbe(rawHTML, 256*1024)
	if !wave3EduContainsAny(lowerProbe, "course", "courseinstance", "educationaloccupationalprogram") {
		return nil
	}
	return wave3EduExtractCourseJSONLDCore(rawHTML, baseURL, extractorID)
}

func wave3EduNormalizeSchemaTypes(raw any) []string {
	var out []string
	push := func(s string) {
		s = strings.TrimSpace(s)
		if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
			s = s[idx+1:]
		}
		if s != "" {
			out = append(out, strings.ToLower(s))
		}
	}
	switch v := raw.(type) {
	case string:
		push(v)
	case []any:
		for _, el := range v {
			if s, ok := el.(string); ok {
				push(s)
			}
		}
	}
	return out
}

func wave3EduExtractCourseJSONLDCore(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	entities := flattenJsonLdEntitiesFullDocGo(rawHTML)
	if len(entities) == 0 {
		return nil
	}

	var primary map[string]any
	var primaryKind string
	var instances []map[string]any
	var programCourses []map[string]any

	for _, ent := range entities {
		for _, t := range wave3EduNormalizeSchemaTypes(ent["@type"]) {
			switch t {
			case "educationaloccupationalprogram":
				if primary == nil || primaryKind != "educationaloccupationalprogram" {
					primary = ent
					primaryKind = "educationaloccupationalprogram"
				}
			case "course":
				if primary == nil {
					primary = ent
					primaryKind = "course"
				}
			case "courseinstance":
				instances = append(instances, ent)
				if primary == nil {
					primary = ent
					primaryKind = "courseinstance"
				}
			}
		}
	}
	if primary == nil {
		return nil
	}

	name := wave3EduPlain(primary["name"], 220)
	if name == "" && primaryKind == "courseinstance" {
		if cm := wave3EduPlain(primary["courseMode"], 80); cm != "" {
			hTitle, _ := wave3EduExtractBestHeadingAndPageTitle(rawHTML)
			name = wave3EduFirstNonEmpty(hTitle, "Course Instance ("+cm+")")
		}
	}
	if name == "" {
		return nil
	}
	desc := wave3EduPlain(primary["description"], 1200)
	provider := extractPublisherNameSchemaGo(firstNonNilSchemaGo(primary["provider"], primary["publisher"], primary["creator"]))
	courseCode := wave3EduPlain(primary["courseCode"], 60)
	eduLevel := wave3EduPlain(primary["educationalLevel"], 120)
	inLang := wave3EduPlain(primary["inLanguage"], 40)
	credential := wave3EduPlain(firstNonNilSchemaGo(primary["educationalCredentialAwarded"], primary["occupationalCredentialAwarded"]), 160)
	workload := wave3EduPlain(firstNonNilSchemaGo(primary["courseWorkload"], primary["timeRequired"], primary["timeToComplete"]), 80)
	credits := wave3EduPlain(primary["numberOfCredits"], 40)
	programType := wave3EduPlain(primary["programType"], 80)
	occCategory := wave3EduPlain(primary["occupationalCategory"], 120)
	finAid := wave3EduPlain(primary["financialAidEligible"], 40)

	var bullets []string
	bullets = append(bullets, "- **Schema Type**: "+primaryKind)
	if provider != "" {
		bullets = append(bullets, "- **Provider**: "+escapeDeclMarkdownBrackets(provider))
	}
	if courseCode != "" {
		bullets = append(bullets, "- **Course Code**: `"+courseCode+"`")
	}
	if eduLevel != "" {
		bullets = append(bullets, "- **Level**: "+escapeDeclMarkdownBrackets(eduLevel))
	}
	if credential != "" {
		bullets = append(bullets, "- **Credential**: "+escapeDeclMarkdownBrackets(credential))
	}
	if programType != "" {
		bullets = append(bullets, "- **Program Type**: "+escapeDeclMarkdownBrackets(programType))
	}
	if occCategory != "" {
		bullets = append(bullets, "- **Occupational Category**: "+escapeDeclMarkdownBrackets(occCategory))
	}
	if credits != "" {
		bullets = append(bullets, "- **Credits**: "+credits)
	}
	if workload != "" {
		bullets = append(bullets, "- **Workload / Duration**: "+escapeDeclMarkdownBrackets(workload))
	}
	if inLang != "" {
		bullets = append(bullets, "- **Language**: "+inLang)
	}
	if finAid != "" {
		bullets = append(bullets, "- **Financial Aid Eligible**: "+finAid)
	}

	// Offers (price + currency validation per Rule 4)
	offerObj := wave3EduFirstMap(primary["offers"])
	if offerObj != nil {
		if price, ok := wave3EduValidatePrice(offerObj["price"]); ok {
			curr := wave3EduValidateCurrency(wave3EduPlain(offerObj["priceCurrency"], 10))
			if curr != "" {
				bullets = append(bullets, fmt.Sprintf("- **Price**: %s %s", price, curr))
			} else {
				bullets = append(bullets, "- **Price**: "+price)
			}
		}
	}

	// Collect nested hasCourseInstance
	if rawInst := primary["hasCourseInstance"]; rawInst != nil {
		instances = append(instances, wave3EduAsMapSlice(rawInst)...)
	}
	// Collect nested hasCourse (EducationalOccupationalProgram)
	if rawCourses := primary["hasCourse"]; rawCourses != nil {
		programCourses = append(programCourses, wave3EduAsMapSlice(rawCourses)...)
	}

	var records []map[string]any
	var sections []string
	if desc != "" {
		sections = append(sections, desc)
	}

	if len(instances) > 0 {
		var instRows []string
		seenInst := make(map[string]bool)
		for _, inst := range instances {
			mode := wave3EduPlain(inst["courseMode"], 80)
			start := wave3EduValidateISODate(wave3EduPlain(inst["startDate"], 64))
			end := wave3EduValidateISODate(wave3EduPlain(inst["endDate"], 64))
			instructor := extractAuthorNameSchemaGo(inst["instructor"])
			if mode == "" && start == "" && end == "" && instructor == "" {
				continue
			}
			key := mode + "|" + start + "|" + end + "|" + instructor
			if seenInst[key] {
				continue
			}
			seenInst[key] = true
			rec := map[string]any{"kind": "CourseInstance"}
			if mode != "" {
				rec["courseMode"] = mode
			}
			if start != "" {
				rec["startDate"] = start
			}
			if end != "" {
				rec["endDate"] = end
			}
			if instructor != "" {
				rec["instructor"] = instructor
			}
			if len(records) < wave3EduMaxRecords {
				records = append(records, rec)
			}
			instRows = append(instRows, fmt.Sprintf("| %s | %s | %s | %s |",
				wave3EduFirstNonEmpty(mode, "-"),
				wave3EduFirstNonEmpty(start, "-"),
				wave3EduFirstNonEmpty(end, "-"),
				escapeDeclMarkdownBrackets(wave3EduFirstNonEmpty(instructor, "-")),
			))
		}
		if len(instRows) > 0 {
			sections = append(sections, "## Course Instances\n\n| Mode | Start | End | Instructor |\n|---|---|---|---|\n"+strings.Join(instRows, "\n"))
		}
	}

	if len(programCourses) > 0 {
		var pcRows []string
		for _, pc := range programCourses {
			cName := wave3EduPlain(pc["name"], 180)
			cCode := wave3EduPlain(pc["courseCode"], 40)
			if cName == "" {
				continue
			}
			rec := map[string]any{"kind": "Course", "name": cName}
			if cCode != "" {
				rec["courseCode"] = cCode
			}
			if len(records) < wave3EduMaxRecords {
				records = append(records, rec)
			}
			pcRows = append(pcRows, fmt.Sprintf("| `%s` | %s |", wave3EduFirstNonEmpty(cCode, "-"), escapeDeclMarkdownBrackets(cName)))
		}
		if len(pcRows) > 0 {
			sections = append(sections, "## Program Courses\n\n| Code | Course |\n|---|---|\n"+strings.Join(pcRows, "\n"))
		}
	}

	// Standalone CourseInstance top-level bullets when primary is CourseInstance
	if primaryKind == "courseinstance" {
		if cm := wave3EduPlain(primary["courseMode"], 80); cm != "" {
			bullets = append(bullets, "- **Course Mode**: "+cm)
		}
		if sd := wave3EduValidateISODate(wave3EduPlain(primary["startDate"], 64)); sd != "" {
			bullets = append(bullets, "- **Start Date**: "+sd)
		}
	}

	var links []string
	if u := SanitizeSchemaHTTPSURL(primary["url"], baseURL); u != "" {
		links = append(links, u)
	}
	md := wave3EduRenderBulletsAndSections(name, bullets, sections)
	if md == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       name,
		Description: desc,
		Markdown:    md,
		Links:       links,
		Records:     records,
	}
}

func wave3EduFirstMap(v any) map[string]any {
	switch x := v.(type) {
	case map[string]any:
		return x
	case []any:
		for _, el := range x {
			if m, ok := el.(map[string]any); ok {
				return m
			}
		}
	}
	return nil
}

func wave3EduAsMapSlice(v any) []map[string]any {
	switch x := v.(type) {
	case map[string]any:
		return []map[string]any{x}
	case []any:
		var out []map[string]any
		for _, el := range x {
			if m, ok := el.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}
