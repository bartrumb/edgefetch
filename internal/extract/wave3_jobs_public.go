package extract

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	wave3JobsMaxRecords   = 25
	wave3JobsMaxJSONBytes = 4 * 1024 * 1024
	wave3JobsMaxHTMLBytes = 512 * 1024
)

var (
	wave3JobsRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|request\s+unsuccessful|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|job\s+not\s+found|position\s+not\s+found|requisition\s+not\s+found|vacancy\s+not\s+found|organization\s+portal\s+disabled)(?:\b|$)`)
	wave3JobsRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3JobsRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|403|404|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|403|404|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|403|404|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$`)
	wave3JobsRxGenericHead   = newLazyRegexp(`(?i)^\s*(?:job\s+details?|job\s+description|job\s+info(?:rmation)?|job\s+posting|careers?(?:\s+(?:home|portal|site|page|center|opportunities))?|career\s+opportunities|review\s+vacancy|search\s+(?:jobs|results|openings|positions|careers)|job\s+search(?:\s*[-|]\s*basic\s+search|\s+results)?|jobs?|job\s+listings?|job\s+openings|job\s+opportunities|current\s+openings|open\s+positions|positions?|roles?|search|home|welcome|apply(?:\s+now)?|join\s+our\s+team|log\s*in|sign\s+in|loading|application\s+error|organization\s+portal\s+disabled)\s*[:.!]?\s*$`)
	wave3JobsRxTitleSep      = newLazyRegexp(`\s*\|\s*|\s+[-\x{2013}\x{2014}]\s+`)
	wave3JobsRxISODate       = newLazyRegexp(`^(\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01]))(?:$|T\d{2}:\d{2}| \d{2}:\d{2})`)
	wave3JobsRxSlashDate     = newLazyRegexp(`^(\d{1,2})/(\d{1,2})/(\d{4})$`)
	wave3JobsRxJobPostingTok = newLazyRegexp(`(?i)JobPosting`)
	wave3JobsRxHTMLTagProbe  = newLazyRegexp(`<[a-zA-Z!/]`)
)

// registerBuiltinHTMLModesWave3JobsPublic registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3JobsPublic() {
	for _, mode := range []string{
		"neogov_html",
		"bullhorn_portal_html",
		"taleo_full_html",
		"paradox_olivia_html",
		"staffing_ats_pack_html",
		"smb_ats_full_html",
		"edu_job_boards_html",
		"healthcare_careers_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3JobsPublicRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3JobsPublicJSONMode reports whether mode is handled by Category C Public-Sector & Staffing Jobs JSON formatters (#226-#233).
func IsWave3JobsPublicJSONMode(mode string) bool {
	switch mode {
	case "neogov_json",
		"bullhorn_joborder_json",
		"staffing_ats_json",
		"manatal_jobs_json",
		"smb_ats_json":
		return true
	default:
		return false
	}
}

// FormatWave3JobsPublicJSONDoc formats a Category C JSON payload into a DeclarativeFormattedDoc.
func FormatWave3JobsPublicJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3JobsPublicJSONMode(mode) {
		return nil, false
	}
	if len(raw) == 0 || len(raw) > wave3JobsMaxJSONBytes {
		return nil, false
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(raw), "\xEF\xBB\xBF"))
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers([]byte(trimmed))
	if !ok || parsed == nil {
		return nil, false
	}
	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "neogov_json":
		doc, handled = wave3JobsFormatNeoGovJSON(parsed, origURL)
	case "bullhorn_joborder_json":
		doc, handled = wave3JobsFormatBullhornJSON(parsed, params, origURL)
	case "staffing_ats_json":
		doc, handled = wave3JobsFormatStaffingJSON(parsed, origURL)
	case "manatal_jobs_json":
		doc, handled = wave3JobsFormatManatalJSON(parsed, params, origURL)
	case "smb_ats_json":
		doc, handled = wave3JobsFormatSMBAtsJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3JobsFinalizeDoc(doc), true
}

// FormatWave3JobsPublicJSONMode formats a Category C JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3JobsPublicJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3JobsPublicJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave3JobsPublicHTMLMode reports whether mode is handled by Category C Public-Sector & Staffing Jobs HTML extractors (#226-#233).
func IsWave3JobsPublicHTMLMode(mode string) bool {
	switch mode {
	case "neogov_html",
		"bullhorn_portal_html",
		"taleo_full_html",
		"paradox_olivia_html",
		"staffing_ats_pack_html",
		"smb_ats_full_html",
		"edu_job_boards_html",
		"healthcare_careers_html":
		return true
	default:
		return false
	}
}

func wave3JobsMatchesModePrefilter(mode, rawHTML, baseURL string) bool {
	probe128K := rawHTML
	if len(probe128K) > 131_072 {
		probe128K = probe128K[:131_072]
	}
	switch mode {
	case "neogov_html":
		return containsAnyFoldASCIIExtract(rawHTML, "governmentjobs", "schooljobs", "neogov", "jobposting", "job-listing")
	case "bullhorn_portal_html":
		return containsAnyFoldASCIIExtract(baseURL, "bullhornstaffing.com") ||
			containsAnyFoldASCIIExtract(rawHTML, "bullhorn", "bh-career", "oscp")
	case "taleo_full_html":
		return containsAnyFoldASCIIExtract(baseURL, "taleo.net", "/careersection/") ||
			containsAnyFoldASCIIExtract(rawHTML, "taleo", "careersection", "requisitionlist", "jobposting", "ftllist")
	case "paradox_olivia_html":
		return containsAnyFoldASCIIExtract(baseURL, "paradox.ai", "mchire.com") ||
			containsAnyFoldASCIIExtract(probe128K, "paradox", "mchire", "olivia")
	case "staffing_ats_pack_html":
		return containsAnyFoldASCIIExtract(baseURL, "crelate.com", "jobdiva.com", "ceipal.com") ||
			containsAnyFoldASCIIExtract(rawHTML, "crelate", "jobdiva", "ceipal")
	case "healthcare_careers_html":
		return containsAnyFoldASCIIExtract(baseURL, "healthcaresource.com", "symplr.com") ||
			containsAnyFoldASCIIExtract(rawHTML, "healthcaresource", "symplr")
	default:
		return true
	}
}

// Wave3JobsPublicRunHTML executes a Category C HTML extractor and returns a DeclarativePostFetchResult.
func Wave3JobsPublicRunHTML(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3JobsPublicHTMLMode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > wave3JobsMaxHTMLBytes*4 {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3JobsMaxHTMLBytes*4)
	}
	if !wave3JobsMatchesModePrefilter(mode, rawHTML, baseURL) {
		return nil
	}
	if wave3JobsHasNegativeShell(rawHTML, baseURL) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3JobsDefaultExtractorID(mode)
	}
	var res *DeclarativePostFetchResult
	switch mode {
	case "neogov_html":
		res = wave3JobsExtractNeoGovHTML(rawHTML, baseURL, extractorID)
	case "bullhorn_portal_html":
		res = wave3JobsExtractBullhornHTML(rawHTML, baseURL, extractorID)
	case "taleo_full_html":
		res = wave3JobsExtractTaleoHTML(rawHTML, baseURL, extractorID)
	case "paradox_olivia_html":
		res = wave3JobsExtractParadoxHTML(rawHTML, baseURL, extractorID)
	case "staffing_ats_pack_html":
		res = wave3JobsExtractStaffingATSPackHTML(rawHTML, baseURL, extractorID)
	case "smb_ats_full_html":
		res = wave3JobsExtractSMBAtsFullHTML(rawHTML, baseURL, extractorID)
	case "edu_job_boards_html":
		res = wave3JobsExtractEduJobBoardsHTML(rawHTML, baseURL, extractorID)
	case "healthcare_careers_html":
		res = wave3JobsExtractHealthcareCareersHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if res.Title != "" && wave3JobsIsGenericHeading(res.Title) {
		res.Title = ""
	}
	return res
}

// RunWave3JobsPublicHTMLMode executes a Category C HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3JobsPublicHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := Wave3JobsPublicRunHTML(mode, rawHTML, baseURL, wave3JobsDefaultExtractorID(mode))
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	res = sanitizePostFetchResultDeclHTML(res)
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave3JobsDefaultExtractorID(mode string) string {
	switch mode {
	case "neogov_html":
		return "neogov"
	case "bullhorn_portal_html":
		return "bullhorn-career-portal"
	case "taleo_full_html":
		return "taleo-full"
	case "paradox_olivia_html":
		return "paradox-olivia"
	case "staffing_ats_pack_html":
		return "staffing-ats-pack"
	case "smb_ats_full_html":
		return "smb-ats-full"
	case "edu_job_boards_html":
		return "edu-job-boards"
	case "healthcare_careers_html":
		return "healthcare-careers"
	default:
		return ""
	}
}

// ── Shared Helpers ──────────────────────────────────────────────────────────────────────────────

func wave3JobsAttr(n *HTMLNode, name string) string {
	if n == nil {
		return ""
	}
	v, _ := n.Attr(name)
	return v
}

func wave3JobsContainsASCIIFold(haystack, needle string) bool {
	return indexFoldASCIIExtract(haystack, needle) >= 0
}

func wave3JobsHostLower(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

func wave3JobsIsGenericHeading(raw string) bool {
	clean := strings.TrimSpace(stripTagsInlineLinear(raw))
	if clean == "" {
		return true
	}
	return wave3JobsRxGenericHead.MatchString(clean)
}

func wave3JobsCleanJobTitle(raw string) string {
	clean := strings.TrimSpace(SanitizeSchemaPlainField(stripTagsInlineLinear(raw), 240))
	if clean == "" || wave3JobsIsGenericHeading(clean) {
		return ""
	}
	return clean
}

func wave3JobsCleanPageTitle(rawTitle string) string {
	clean := strings.TrimSpace(SanitizeSchemaPlainField(stripTagsInlineLinear(rawTitle), 260))
	if clean == "" || wave3JobsIsGenericHeading(clean) {
		return ""
	}
	parts := wave3JobsRxTitleSep.Split(clean, 6)
	for _, p := range parts {
		cand := strings.TrimSpace(p)
		if cand == "" || wave3JobsIsGenericHeading(cand) {
			continue
		}
		return cand
	}
	return ""
}

func wave3JobsPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave3JobsFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3JobsIntPtr(n int) *int {
	v := n
	return &v
}

func wave3JobsBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave3JobsMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func wave3JobsSlice(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return nil
}

func wave3JobsIntFromAny(v any) (int, bool) {
	switch tv := v.(type) {
	case json.Number:
		if i, err := tv.Int64(); err == nil {
			return int(i), true
		}
		if f, err := tv.Float64(); err == nil {
			return int(f), true
		}
	case float64:
		return int(tv), true
	case int:
		return tv, true
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(tv)); err == nil {
			return i, true
		}
	}
	return 0, false
}

func wave3JobsNormalizeDate(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if m := wave3JobsRxISODate.FindStringSubmatch(s); len(m) == 2 {
		return m[1]
	}
	if m := wave3JobsRxSlashDate.FindStringSubmatch(s); len(m) == 4 {
		mo, _ := strconv.Atoi(m[1])
		dy, _ := strconv.Atoi(m[2])
		yr, _ := strconv.Atoi(m[3])
		if yr >= 1900 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			return fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
		}
	}
	if len(s) <= 40 {
		for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02 15:04:05", "Jan 2, 2006", "January 2, 2006", "Jan 2, 2006, 3:04:05 PM", "January 2, 2006, 3:04:05 PM"} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.Format("2006-01-02")
			}
		}
	}
	return ""
}

func wave3JobsInt64FromAny(v any) (int64, bool) {
	switch tv := v.(type) {
	case json.Number:
		if i, err := tv.Int64(); err == nil {
			return i, true
		}
		if f, err := tv.Float64(); err == nil {
			return int64(f), true
		}
	case float64:
		return int64(tv), true
	case int64:
		return tv, true
	case int:
		return int64(tv), true
	case string:
		if i, err := strconv.ParseInt(strings.TrimSpace(tv), 10, 64); err == nil {
			return i, true
		}
	}
	return 0, false
}

func wave3JobsNormalizeTimestampUnix(v any) string {
	sec, ok := wave3JobsInt64FromAny(v)
	if !ok || sec <= 0 {
		return ""
	}
	if sec > 10_000_000_000 {
		sec = sec / 1000
	}
	if sec < 946_684_800 || sec > 4_102_444_800 {
		return ""
	}
	return time.Unix(sec, 0).UTC().Format("2006-01-02")
}

func wave3JobsEscapeMDCell(s string) string {
	clean := SanitizeSchemaPlainField(s, 180)
	clean = strings.ReplaceAll(clean, "|", "\\|")
	clean = strings.ReplaceAll(clean, "\n", " ")
	clean = strings.ReplaceAll(clean, "\r", " ")
	return strings.TrimSpace(clean)
}

func wave3JobsSafeURL(raw, baseURL string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "https://") {
		if isSafePublicHTTPSFeedURL(s) {
			return s
		}
		return ""
	}
	if strings.HasPrefix(s, "/") && baseURL != "" {
		if bu, err := url.Parse(baseURL); err == nil && bu.Scheme == "https" && bu.Host != "" {
			if rel, rErr := url.Parse(s); rErr == nil {
				resolved := bu.ResolveReference(rel).String()
				if isSafePublicHTTPSFeedURL(resolved) {
					return resolved
				}
			}
		}
	}
	return ""
}

func wave3JobsLinearHTMLToText(rawHTMLOrText string, maxChars int) string {
	trimmed := strings.TrimSpace(rawHTMLOrText)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) > 131_072 {
		trimmed = truncateUTF8SafeFullDocGo(trimmed, 131_072)
	}
	if strings.IndexByte(trimmed, '&') >= 0 {
		trimmed = stdhtml.UnescapeString(trimmed)
	}
	if strings.IndexByte(trimmed, '<') < 0 {
		return SanitizeSchemaPlainField(trimmed, maxChars)
	}

	var sb strings.Builder
	sb.Grow(len(trimmed))
	n := len(trimmed)
	pos := 0
	for pos < n {
		rel := strings.IndexByte(trimmed[pos:], '<')
		if rel < 0 {
			sb.WriteString(trimmed[pos:])
			break
		}
		sb.WriteString(trimmed[pos : pos+rel])
		lt := pos + rel
		if lt+1 >= n {
			break
		}
		// Find end of tag (quote-aware)
		cur := lt + 1
		var quote byte
		tagEnd := -1
		for cur < n {
			ch := trimmed[cur]
			if quote != 0 {
				if ch == quote {
					quote = 0
				}
			} else if ch == '"' || ch == '\'' {
				quote = ch
			} else if ch == '>' {
				tagEnd = cur + 1
				break
			}
			cur++
		}
		if tagEnd < 0 {
			break
		}
		tagBody := strings.TrimSpace(trimmed[lt+1 : tagEnd-1])
		closing := false
		if strings.HasPrefix(tagBody, "/") {
			closing = true
			tagBody = strings.TrimSpace(tagBody[1:])
		}
		nameEnd := 0
		for nameEnd < len(tagBody) {
			c := tagBody[nameEnd]
			if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '/' {
				break
			}
			nameEnd++
		}
		tagLower := asciiLowerExtractString(tagBody[:nameEnd])
		pos = tagEnd
		if !closing && (tagLower == "script" || tagLower == "style" || tagLower == "noscript" || tagLower == "svg") {
			if closeIdx := indexFoldASCIIExtract(trimmed[pos:], "</"+tagLower); closeIdx >= 0 {
				if cgt := strings.IndexByte(trimmed[pos+closeIdx:], '>'); cgt >= 0 {
					pos += closeIdx + cgt + 1
					continue
				}
			}
			continue
		}
		switch tagLower {
		case "br":
			sb.WriteByte('\n')
		case "li":
			if closing {
				sb.WriteByte('\n')
			} else {
				sb.WriteString("\n- ")
			}
		case "p", "div", "section", "article", "h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "tr":
			sb.WriteString("\n\n")
		default:
			sb.WriteByte(' ')
		}
	}

	rawText := sb.String()
	if strings.IndexByte(rawText, '&') >= 0 {
		rawText = stdhtml.UnescapeString(rawText)
	}
	lines := strings.Split(rawText, "\n")
	cleaned := make([]string, 0, len(lines))
	blankRun := 0
	for _, ln := range lines {
		fields := strings.Fields(ln)
		if len(fields) == 0 {
			blankRun++
			if blankRun <= 1 && len(cleaned) > 0 {
				cleaned = append(cleaned, "")
			}
			continue
		}
		blankRun = 0
		cleaned = append(cleaned, strings.Join(fields, " "))
	}
	joined := strings.TrimSpace(strings.Join(cleaned, "\n"))
	md := strings.TrimSpace(SanitizeScrapedMarkdown(joined))
	if md != "" {
		return sliceRunesMax(md, maxChars)
	}
	return SanitizeSchemaPlainField(joined, maxChars)
}

func wave3JobsRichText(rawHTMLOrText string, baseURL string, maxChars int) string {
	trimmed := strings.TrimSpace(rawHTMLOrText)
	if trimmed == "" {
		return ""
	}
	if wave3JobsRxHTMLTagProbe.MatchString(trimmed) {
		ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+trimmed+"</body></html>", FullExtractOptions{
			BaseURL:                 baseURL,
			OnlyMainContent:         false,
			IncludeImages:           false,
			IsFragment:              true,
			SkipUniversalExtractors: true,
			SkipPlainText:           true,
		})
		md := strings.TrimSpace(SanitizeScrapedMarkdown(ext.Markdown))
		if md != "" {
			return sliceRunesMax(md, maxChars)
		}
	}
	return SanitizeSchemaPlainField(stripTagsInlineLinear(trimmed), maxChars)
}

func wave3JobsFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave3JobsMaxRecords {
		if doc.Total == nil {
			doc.Total = wave3JobsIntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave3JobsMaxRecords]
		doc.Returned = wave3JobsIntPtr(len(doc.Records))
		doc.Truncated = wave3JobsBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return doc
}

func wave3JobsDedupLinks(links []string, limit int) []string {
	if limit <= 0 {
		limit = 30
	}
	seen := make(map[string]bool, len(links))
	out := make([]string, 0, len(links))
	for _, l := range links {
		if isSafePublicHTTPSFeedURL(l) && !seen[l] {
			seen[l] = true
			out = append(out, l)
			if len(out) >= limit {
				break
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func wave3JobsHasJSONError(m map[string]any) bool {
	if m == nil {
		return false
	}
	if emk := strings.TrimSpace(wave3JobsPlain(caseInsensitiveFieldM4(m, "errorMessageKey"), 120)); emk != "" {
		return true
	}
	if em := strings.TrimSpace(wave3JobsPlain(caseInsensitiveFieldM4(m, "errorMessage"), 120)); em != "" {
		return true
	}
	if errVal := caseInsensitiveFieldM4(m, "error"); errVal != nil {
		switch tv := errVal.(type) {
		case bool:
			if tv {
				return true
			}
		case string:
			if strings.TrimSpace(tv) != "" {
				return true
			}
		case map[string]any:
			if len(tv) > 0 {
				return true
			}
		}
	}
	if errs := wave3JobsSlice(caseInsensitiveFieldM4(m, "errors")); len(errs) > 0 {
		return true
	}
	if ec, ok := wave3JobsIntFromAny(caseInsensitiveFieldM4(m, "errorCode")); ok && ec != 0 {
		return true
	}
	if st, ok := wave3JobsIntFromAny(caseInsensitiveFieldM4(m, "status")); ok && st >= 400 {
		return true
	}
	if det := strings.ToLower(strings.TrimSpace(wave3JobsPlain(caseInsensitiveFieldM4(m, "detail"), 120))); det == "not found." || det == "not found" {
		return true
	}
	return false
}

func wave3JobsHasNegativeShell(rawHTML, baseURL string) bool {
	uLow := strings.ToLower(strings.TrimSpace(baseURL))
	if uLow != "" {
		if strings.Contains(uLow, "/404") ||
			strings.Contains(uLow, "/not-found") ||
			strings.Contains(uLow, "/notfound") ||
			strings.Contains(uLow, "/error") ||
			strings.Contains(uLow, "/maintenance") ||
			strings.Contains(uLow, "/public/disabledportal") ||
			strings.Contains(uLow, "404.homerun.co") ||
			strings.Contains(uLow, "disabled=1") ||
			strings.Contains(uLow, "/users/sign_in") ||
			strings.Contains(uLow, "/cdn-cgi/") ||
			strings.Contains(uLow, "_incapsula_resource") {
			return true
		}
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	low := asciiLowerExtractString(probe)
	// Reject WAF / Cloudflare Turnstile / Imperva Incapsula challenges immediately.
	if strings.Contains(low, "_incapsula_resource") ||
		strings.Contains(low, "incapsula incident id") ||
		strings.Contains(low, "request unsuccessful. incapsula") ||
		strings.Contains(low, "turnstileload") ||
		strings.Contains(low, "cf-turnstile") ||
		strings.Contains(low, "challenges.cloudflare.com/turnstile") ||
		strings.Contains(low, "cf-browser-verification") ||
		strings.Contains(low, "_cf_chl_opt") ||
		strings.Contains(low, "enable javascript and cookies to continue") ||
		strings.Contains(low, "checking your browser before accessing") {
		return true
	}
	// Reject ATS soft-404 / disabled portal / application error markers.
	if strings.Contains(low, "organization portal disabled") ||
		strings.Contains(low, "portal is currently disabled") ||
		strings.Contains(low, "errors.badcorptoken") ||
		strings.Contains(low, "404.homerun.co") ||
		strings.Contains(low, "job board does not exist") ||
		strings.Contains(low, "job board is unavailable") ||
		strings.Contains(low, "job board is currently disabled") ||
		strings.Contains(low, "you have encountered a system error") ||
		strings.Contains(low, "please verify that you have entered the correct url") ||
		strings.Contains(low, "vacancy not found") ||
		strings.Contains(low, "this job posting is no longer available") {
		return true
	}

	doc := ParseHTMLDoc(probe, 65536)
	if doc != nil {
		for _, t := range doc.Select("title", 4) {
			txt := strings.TrimSpace(SanitizeSchemaPlainField(t.Text(), 220))
			if txt != "" && (wave3JobsRxNotFoundTitle.MatchString(txt) || wave3JobsRxMaintTitle.MatchString(txt) || wave3JobsRxErrorTitle.MatchString(txt)) {
				return true
			}
		}
		for _, h := range doc.Select("h1", 4) {
			txt := strings.TrimSpace(SanitizeSchemaPlainField(h.Text(), 220))
			if txt != "" && (wave3JobsRxNotFoundTitle.MatchString(txt) || wave3JobsRxMaintTitle.MatchString(txt) || wave3JobsRxErrorTitle.MatchString(txt)) {
				return true
			}
		}
	}
	return false
}

func wave3JobsIsEmptySPAShell(rawHTML string, doc *HTMLDoc) bool {
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	if wave3JobsContainsASCIIFold(probe, "jobposting") {
		return false
	}
	hasSPAContainer := wave3JobsContainsASCIIFold(probe, `id="root"`) ||
		wave3JobsContainsASCIIFold(probe, `id="app"`) ||
		wave3JobsContainsASCIIFold(probe, `id="__next"`) ||
		wave3JobsContainsASCIIFold(probe, `<app-root`)
	if !hasSPAContainer || doc == nil {
		return false
	}
	if len(rawHTML) > len(probe) && wave3JobsRxJobPostingTok.MatchString(rawHTML) {
		return false
	}
	bodyTxt := ""
	if b := doc.First("body"); b != nil {
		bodyTxt = strings.TrimSpace(SanitizeSchemaPlainField(b.Text(), 400))
	}
	if len(bodyTxt) < 60 {
		return true
	}
	lowBody := strings.ToLower(bodyTxt)
	if strings.Contains(lowBody, "please enable javascript") && len(bodyTxt) < 160 {
		return true
	}
	return false
}

// ── Entity-Aware JSON-LD Scanner ────────────────────────────────────────────────────────────────

func wave3JobsIsJSONLDScriptAttr(attrStr string) bool {
	if attrStr == "" {
		return false
	}
	if IsJSONLDScriptAttr(attrStr) {
		return true
	}
	if strings.IndexByte(attrStr, '&') < 0 {
		return false
	}
	decoded := stdhtml.UnescapeString(attrStr)
	return decoded != attrStr && IsJSONLDScriptAttr(decoded)
}

func wave3JobsExtractJSONLDObjects(rawHTML string, maxEntities int) []map[string]any {
	if rawHTML == "" {
		return nil
	}
	if indexFoldASCIIExtract(rawHTML, "ld+json") < 0 &&
		indexFoldASCIIExtract(rawHTML, "ld&#x2b;json") < 0 &&
		indexFoldASCIIExtract(rawHTML, "ld&#43;json") < 0 {
		return nil
	}
	capCount := maxEntities
	if capCount <= 0 || capCount > 100 {
		capCount = 60
	}
	src := rawHTML
	if len(src) > 2*1024*1024 {
		src = src[:2*1024*1024]
	}
	var results []map[string]any
	var pushItem func(item any, depth int)
	pushItem = func(item any, depth int) {
		if item == nil || depth > 16 || len(results) >= capCount {
			return
		}
		switch tv := item.(type) {
		case []any:
			for _, el := range tv {
				if len(results) >= capCount {
					break
				}
				pushItem(el, depth+1)
			}
		case map[string]any:
			results = append(results, tv)
			if graph, isArr := tv["@graph"].([]any); isArr {
				for _, g := range graph {
					if len(results) >= capCount {
						break
					}
					pushItem(g, depth+1)
				}
			}
			if items, isArr := tv["itemListElement"].([]any); isArr {
				for _, el := range items {
					if len(results) >= capCount {
						break
					}
					if elMap, ok := el.(map[string]any); ok {
						if inner, hasInner := elMap["item"]; hasInner {
							pushItem(inner, depth+1)
							continue
						}
					}
					pushItem(el, depth+1)
				}
			}
		}
	}

	pos := 0
	for pos < len(src) && len(results) < capCount {
		open, ok := findOpenTagLinearDeclHTML(src, "script", wave3JobsIsJSONLDScriptAttr, pos)
		if !ok {
			break
		}
		if open.selfClosing {
			pos = open.openEnd
			continue
		}
		closeStart, closeEnd, okClose := findCloseTagLinearDeclHTML(src, "script", open.openEnd)
		if !okClose {
			break
		}
		raw := strings.TrimSpace(src[open.openEnd:closeStart])
		pos = closeEnd
		if raw == "" || len(raw) > 2*1024*1024 || !wave3JobsRxJobPostingTok.MatchString(raw) {
			continue
		}
		parsed, okP := decodeJSONWithNumbers([]byte(raw))
		if !okP && strings.IndexByte(raw, '&') >= 0 {
			parsed, okP = decodeJSONWithNumbers([]byte(stdhtml.UnescapeString(raw)))
		}
		if okP {
			pushItem(parsed, 0)
		}
	}
	return results
}

func wave3JobsExtractJobPostingLDs(rawHTML string) []map[string]any {
	all := wave3JobsExtractJSONLDObjects(rawHTML, 60)
	var postings []map[string]any
	for _, obj := range all {
		if strings.Contains(strings.ToLower(jsonLDTypeStringDeclHTML(obj)), "jobposting") {
			postings = append(postings, obj)
		}
	}
	return postings
}

type wave3JobPostingNorm struct {
	Title          string
	Company        string
	Locations      []string
	Remote         bool
	Salary         string
	EmploymentType string
	DatePosted     string
	ValidThrough   string
	URL            string
	Description    string
}

func wave3JobsNormalizeJobPostingLD(obj map[string]any, baseURL string) (wave3JobPostingNorm, bool) {
	var out wave3JobPostingNorm
	if obj == nil {
		return out, false
	}
	out.Title = wave3JobsCleanJobTitle(wave3JobsPlain(caseInsensitiveFieldM4(obj, "title"), 220))
	if out.Title == "" {
		out.Title = wave3JobsCleanJobTitle(wave3JobsPlain(caseInsensitiveFieldM4(obj, "name"), 220))
	}
	if out.Title == "" {
		return out, false
	}
	switch org := caseInsensitiveFieldM4(obj, "hiringOrganization").(type) {
	case string:
		cand := wave3JobsPlain(org, 140)
		if !wave3JobsIsGenericHeading(cand) {
			out.Company = cand
		}
	case map[string]any:
		cand := wave3JobsPlain(caseInsensitiveFieldM4(org, "name"), 140)
		if !wave3JobsIsGenericHeading(cand) {
			out.Company = cand
		}
	}
	if strings.EqualFold(wave3JobsPlain(caseInsensitiveFieldM4(obj, "jobLocationType"), 40), "TELECOMMUTE") {
		out.Remote = true
	}
	rawLocVal := caseInsensitiveFieldM4(obj, "jobLocation")
	var rawLocs []any
	if arr := wave3JobsSlice(rawLocVal); len(arr) > 0 {
		rawLocs = arr
	} else if rawLocVal != nil {
		rawLocs = []any{rawLocVal}
	}
	seenLoc := make(map[string]bool)
	for _, rl := range rawLocs {
		switch lv := rl.(type) {
		case string:
			c := wave3JobsPlain(lv, 120)
			if c != "" && !seenLoc[c] {
				seenLoc[c] = true
				out.Locations = append(out.Locations, c)
			}
		case map[string]any:
			addr := lv
			if sub := wave3JobsMap(caseInsensitiveFieldM4(lv, "address")); sub != nil {
				addr = sub
			}
			var parts []string
			for _, k := range []string{"addressLocality", "addressRegion", "addressCountry"} {
				if p := wave3JobsPlain(caseInsensitiveFieldM4(addr, k), 60); p != "" {
					parts = append(parts, p)
				}
			}
			locStr := strings.Join(parts, ", ")
			if locStr == "" {
				locStr = wave3JobsPlain(caseInsensitiveFieldM4(lv, "name"), 120)
			}
			if locStr != "" && !seenLoc[locStr] {
				seenLoc[locStr] = true
				out.Locations = append(out.Locations, locStr)
			}
		}
	}
	if sal := wave3JobsFormatBaseSalary(caseInsensitiveFieldM4(obj, "baseSalary")); sal != "" {
		out.Salary = sal
	}
	switch et := caseInsensitiveFieldM4(obj, "employmentType").(type) {
	case string:
		out.EmploymentType = wave3JobsPlain(et, 80)
	case []any:
		var ets []string
		for _, item := range et {
			if s := wave3JobsPlain(item, 40); s != "" {
				ets = append(ets, s)
			}
		}
		out.EmploymentType = strings.Join(ets, ", ")
	}
	out.DatePosted = wave3JobsNormalizeDate(wave3JobsPlain(caseInsensitiveFieldM4(obj, "datePosted"), 40))
	out.ValidThrough = wave3JobsNormalizeDate(wave3JobsPlain(caseInsensitiveFieldM4(obj, "validThrough"), 40))
	out.URL = wave3JobsSafeURL(wave3JobsPlain(caseInsensitiveFieldM4(obj, "url"), 500), baseURL)
	if descRaw := jsonScalarToString(caseInsensitiveFieldM4(obj, "description")); descRaw != "" {
		out.Description = wave3JobsLinearHTMLToText(descRaw, 16000)
	}
	return out, true
}

func wave3JobsFormatBaseSalary(v any) string {
	m := wave3JobsMap(v)
	if m == nil {
		return ""
	}
	cur := wave3JobsPlain(caseInsensitiveFieldM4(m, "currency"), 8)
	val := wave3JobsMap(caseInsensitiveFieldM4(m, "value"))
	if val == nil {
		val = m
	}
	minV := wave3JobsPlain(caseInsensitiveFieldM4(val, "minValue"), 24)
	maxV := wave3JobsPlain(caseInsensitiveFieldM4(val, "maxValue"), 24)
	exactV := wave3JobsPlain(caseInsensitiveFieldM4(val, "value"), 24)
	unit := wave3JobsPlain(caseInsensitiveFieldM4(val, "unitText"), 20)
	var amt string
	if minV != "" && maxV != "" {
		amt = minV + " - " + maxV
	} else if exactV != "" {
		amt = exactV
	} else if minV != "" {
		amt = minV
	} else if maxV != "" {
		amt = maxV
	}
	if amt == "" {
		return ""
	}
	if cur != "" {
		amt = cur + " " + amt
	}
	if unit != "" {
		amt += " / " + strings.ToLower(unit)
	}
	return amt
}

func wave3JobsBuildPostingResult(jp wave3JobPostingNorm, baseURL, extractorID string) *DeclarativePostFetchResult {
	heading := jp.Title
	if jp.Company != "" {
		heading = jp.Title + " — " + jp.Company
	}
	var lines []string
	lines = append(lines, "# "+heading, "")
	if jp.Company != "" {
		lines = append(lines, "- **Company**: "+jp.Company)
	}
	if len(jp.Locations) > 0 {
		locText := strings.Join(jp.Locations, "; ")
		if jp.Remote && !strings.Contains(strings.ToLower(locText), "remote") {
			locText += " (Remote)"
		}
		lines = append(lines, "- **Location**: "+locText)
	} else if jp.Remote {
		lines = append(lines, "- **Location**: Remote")
	}
	if jp.EmploymentType != "" {
		lines = append(lines, "- **Employment Type**: "+jp.EmploymentType)
	}
	if jp.Salary != "" {
		lines = append(lines, "- **Compensation**: "+jp.Salary)
	}
	if jp.DatePosted != "" {
		lines = append(lines, "- **Posted**: "+jp.DatePosted)
	}
	if jp.ValidThrough != "" {
		lines = append(lines, "- **Closes**: "+jp.ValidThrough)
	}
	applyLink := wave3JobsFirstNonEmpty(jp.URL, wave3JobsSafeURL(baseURL, baseURL))
	if applyLink != "" {
		lines = append(lines, "- **URL**: "+applyLink)
	}
	if jp.Description != "" {
		lines = append(lines, "", "## Description", "", jp.Description)
	}
	rec := map[string]any{
		"title": jp.Title,
	}
	if jp.Company != "" {
		rec["company"] = jp.Company
	}
	if len(jp.Locations) > 0 {
		rec["location"] = strings.Join(jp.Locations, "; ")
	} else if jp.Remote {
		rec["location"] = "Remote"
	}
	if jp.Salary != "" {
		rec["salary"] = jp.Salary
	}
	if jp.EmploymentType != "" {
		rec["employmentType"] = jp.EmploymentType
	}
	if jp.DatePosted != "" {
		rec["datePosted"] = jp.DatePosted
	}
	if applyLink != "" {
		rec["url"] = applyLink
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         heading,
		Author:        jp.Company,
		PublishedTime: jp.DatePosted,
		Markdown:      strings.Join(lines, "\n"),
		Links:         wave3JobsDedupLinks([]string{applyLink}, 10),
		Records:       []map[string]any{rec},
		Total:         wave3JobsIntPtr(1),
		Returned:      wave3JobsIntPtr(1),
		Truncated:     wave3JobsBoolPtr(false),
	}
}

func wave3JobsBuildListingsResult(title, baseURL, extractorID string, recs []map[string]any, total int, links []string) *DeclarativePostFetchResult {
	if len(recs) == 0 {
		return nil
	}
	if total < len(recs) {
		total = len(recs)
	}
	truncated := len(recs) > wave3JobsMaxRecords || total > wave3JobsMaxRecords
	if len(recs) > wave3JobsMaxRecords {
		recs = recs[:wave3JobsMaxRecords]
	}
	cleanTitle := wave3JobsCleanJobTitle(title)
	if cleanTitle == "" {
		cleanTitle = "Open Positions"
	}
	var lines []string
	lines = append(lines, "# "+cleanTitle, "")
	lines = append(lines, fmt.Sprintf("Showing %d of %d open roles.", len(recs), total), "")
	lines = append(lines, "| Role | Company / Org | Location | Type | Posted |", "| --- | --- | --- | --- | --- |")
	var collectedLinks []string
	collectedLinks = append(collectedLinks, links...)
	for _, r := range recs {
		rTitle := wave3JobsEscapeMDCell(wave3JobsPlain(r["title"], 140))
		if rTitle == "" {
			rTitle = "Open Role"
		}
		rURL := wave3JobsSafeURL(wave3JobsPlain(r["url"], 500), baseURL)
		roleCell := rTitle
		if rURL != "" {
			roleCell = "[" + rTitle + "](" + rURL + ")"
			collectedLinks = append(collectedLinks, rURL)
		}
		org := wave3JobsEscapeMDCell(wave3JobsFirstNonEmpty(wave3JobsPlain(r["company"], 100), wave3JobsPlain(r["department"], 100), "-"))
		loc := wave3JobsEscapeMDCell(wave3JobsFirstNonEmpty(wave3JobsPlain(r["location"], 100), "-"))
		emp := wave3JobsEscapeMDCell(wave3JobsFirstNonEmpty(wave3JobsPlain(r["employmentType"], 60), "-"))
		posted := wave3JobsEscapeMDCell(wave3JobsFirstNonEmpty(wave3JobsPlain(r["datePosted"], 32), "-"))
		lines = append(lines, fmt.Sprintf("| %s | %s | %s | %s | %s |", roleCell, org, loc, emp, posted))
	}
	res := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       cleanTitle,
		Markdown:    strings.Join(lines, "\n"),
		Links:       wave3JobsDedupLinks(collectedLinks, 30),
		Records:     recs,
		Total:       wave3JobsIntPtr(total),
		Returned:    wave3JobsIntPtr(len(recs)),
		Truncated:   wave3JobsBoolPtr(truncated),
	}
	if truncated {
		res.NextCursor = strconv.Itoa(len(recs))
	}
	return res
}

func wave3JobsBuildListingsDoc(title, origURL string, recs []map[string]any, total int, links []string) *DeclarativeFormattedDoc {
	if len(recs) == 0 {
		return nil
	}
	if total < len(recs) {
		total = len(recs)
	}
	truncated := len(recs) > wave3JobsMaxRecords || total > wave3JobsMaxRecords
	if len(recs) > wave3JobsMaxRecords {
		recs = recs[:wave3JobsMaxRecords]
	}
	cleanTitle := wave3JobsCleanJobTitle(title)
	if cleanTitle == "" {
		cleanTitle = "Open Positions"
	}
	var lines []string
	lines = append(lines, "# "+cleanTitle, "")
	lines = append(lines, fmt.Sprintf("Showing %d of %d open roles.", len(recs), total), "")
	lines = append(lines, "| Role | Company / Org | Location | Type | Posted |", "| --- | --- | --- | --- | --- |")
	var collectedLinks []string
	collectedLinks = append(collectedLinks, links...)
	for _, r := range recs {
		rTitle := wave3JobsEscapeMDCell(wave3JobsPlain(r["title"], 140))
		if rTitle == "" {
			rTitle = "Open Role"
		}
		rURL := wave3JobsSafeURL(wave3JobsPlain(r["url"], 500), origURL)
		roleCell := rTitle
		if rURL != "" {
			roleCell = "[" + rTitle + "](" + rURL + ")"
			collectedLinks = append(collectedLinks, rURL)
		}
		org := wave3JobsEscapeMDCell(wave3JobsFirstNonEmpty(wave3JobsPlain(r["company"], 100), wave3JobsPlain(r["department"], 100), "-"))
		loc := wave3JobsEscapeMDCell(wave3JobsFirstNonEmpty(wave3JobsPlain(r["location"], 100), "-"))
		emp := wave3JobsEscapeMDCell(wave3JobsFirstNonEmpty(wave3JobsPlain(r["employmentType"], 60), "-"))
		posted := wave3JobsEscapeMDCell(wave3JobsFirstNonEmpty(wave3JobsPlain(r["datePosted"], 32), "-"))
		lines = append(lines, fmt.Sprintf("| %s | %s | %s | %s | %s |", roleCell, org, loc, emp, posted))
	}
	doc := &DeclarativeFormattedDoc{
		Title:     cleanTitle,
		Markdown:  strings.Join(lines, "\n"),
		Links:     wave3JobsDedupLinks(collectedLinks, 30),
		Records:   recs,
		Total:     wave3JobsIntPtr(total),
		Returned:  wave3JobsIntPtr(len(recs)),
		Truncated: wave3JobsBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc
}

func wave3JobsIsNextDataScriptAttr(attrStr string) bool {
	if !wave3JobsContainsASCIIFold(attrStr, "__next_data__") {
		return false
	}
	idVal, hasID := getAttrValueLinearDeclHTML(attrStr, "id")
	return hasID && strings.TrimSpace(idVal) == "__NEXT_DATA__"
}

func wave3JobsExtractNextData(rawHTML string) map[string]any {
	if !wave3JobsContainsASCIIFold(rawHTML, "__next_data__") {
		return nil
	}
	pos := 0
	for pos < len(rawHTML) {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "script", wave3JobsIsNextDataScriptAttr, pos)
		if !ok {
			break
		}
		if open.selfClosing {
			pos = open.openEnd
			continue
		}
		closeStart, closeEnd, okClose := findCloseTagLinearDeclHTML(rawHTML, "script", open.openEnd)
		if !okClose {
			break
		}
		txt := strings.TrimSpace(rawHTML[open.openEnd:closeStart])
		pos = closeEnd
		if txt == "" || len(txt) > 2*1024*1024 {
			continue
		}
		parsed, okP := decodeJSONWithNumbers([]byte(txt))
		if okP {
			if m := wave3JobsMap(parsed); m != nil {
				return m
			}
		}
	}
	return nil
}

func wave3JobsCollectJobArrayFromAny(v any, baseURL string, depth int) []map[string]any {
	if v == nil || depth > 8 {
		return nil
	}
	var out []map[string]any
	switch tv := v.(type) {
	case []any:
		for _, el := range tv {
			m := wave3JobsMap(el)
			if m == nil {
				continue
			}
			t := wave3JobsCleanJobTitle(wave3JobsFirstNonEmpty(
				wave3JobsPlain(caseInsensitiveFieldM4(m, "title"), 180),
				wave3JobsPlain(caseInsensitiveFieldM4(m, "position_name"), 180),
				wave3JobsPlain(caseInsensitiveFieldM4(m, "job_title"), 180),
				wave3JobsPlain(caseInsensitiveFieldM4(m, "name"), 180),
			))
			if t == "" {
				continue
			}
			rec := map[string]any{"title": t}
			if org := wave3JobsFirstNonEmpty(
				wave3JobsPlain(caseInsensitiveFieldM4(m, "company"), 100),
				wave3JobsPlain(caseInsensitiveFieldM4(m, "organization_name"), 100),
				wave3JobsPlain(caseInsensitiveFieldM4(m, "department"), 100),
			); org != "" {
				rec["company"] = org
			}
			if loc := wave3JobsFirstNonEmpty(
				wave3JobsPlain(caseInsensitiveFieldM4(m, "location"), 120),
				wave3JobsPlain(caseInsensitiveFieldM4(m, "location_name"), 120),
				wave3JobsPlain(caseInsensitiveFieldM4(m, "city"), 80),
			); loc != "" {
				rec["location"] = loc
			}
			if emp := wave3JobsFirstNonEmpty(
				wave3JobsPlain(caseInsensitiveFieldM4(m, "employmentType"), 60),
				wave3JobsPlain(caseInsensitiveFieldM4(m, "employment_type"), 60),
				wave3JobsPlain(caseInsensitiveFieldM4(m, "contract_details"), 60),
			); emp != "" {
				rec["employmentType"] = emp
			}
			if dp := wave3JobsNormalizeDate(wave3JobsFirstNonEmpty(
				wave3JobsPlain(caseInsensitiveFieldM4(m, "datePosted"), 40),
				wave3JobsPlain(caseInsensitiveFieldM4(m, "posted_at"), 40),
				wave3JobsPlain(caseInsensitiveFieldM4(m, "created_at"), 40),
			)); dp != "" {
				rec["datePosted"] = dp
			}
			if u := wave3JobsSafeURL(wave3JobsFirstNonEmpty(
				wave3JobsPlain(caseInsensitiveFieldM4(m, "url"), 500),
				wave3JobsPlain(caseInsensitiveFieldM4(m, "apply_url"), 500),
				wave3JobsPlain(caseInsensitiveFieldM4(m, "job_url"), 500),
			), baseURL); u != "" {
				rec["url"] = u
			}
			out = append(out, rec)
			if len(out) >= 100 {
				break
			}
		}
		if len(out) > 0 {
			return out
		}
	case map[string]any:
		for _, k := range []string{"jobs", "jobListings", "results", "data", "postings", "openings", "positions", "requisitionList", "items"} {
			if sub, ok := tv[k]; ok {
				if found := wave3JobsCollectJobArrayFromAny(sub, baseURL, depth+1); len(found) > 0 {
					return found
				}
			}
		}
		for _, k := range []string{"props", "pageProps", "initialState", "jobBoard", "careerPage", "data"} {
			if sub := wave3JobsMap(tv[k]); sub != nil {
				if found := wave3JobsCollectJobArrayFromAny(sub, baseURL, depth+1); len(found) > 0 {
					return found
				}
			}
		}
	}
	return nil
}

// ── #226 NeoGov (`neogov_json` + `neogov_html`) ────────────────────────────────────────────────

func wave3JobsFormatNeoGovJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var arr []any
	total := 0
	title := "NeoGov Public Sector Jobs"
	if sliceVal := wave3JobsSlice(parsed); sliceVal != nil {
		arr = sliceVal
		total = len(arr)
	} else if m := wave3JobsMap(parsed); m != nil {
		if wave3JobsHasJSONError(m) {
			return nil, false
		}
		if ag := wave3JobsPlain(caseInsensitiveFieldM4(m, "agencyName"), 120); ag != "" {
			title = ag + " — NeoGov Jobs"
		}
		for _, k := range []string{"jobs", "results", "data", "items", "jobPostings"} {
			if s := wave3JobsSlice(caseInsensitiveFieldM4(m, k)); s != nil {
				arr = s
				break
			}
		}
		if t, ok := wave3JobsIntFromAny(caseInsensitiveFieldM4(m, "totalCount")); ok && t > 0 {
			total = t
		} else if t, ok := wave3JobsIntFromAny(caseInsensitiveFieldM4(m, "total")); ok && t > 0 {
			total = t
		}
	}
	if len(arr) == 0 {
		return nil, false
	}
	var recs []map[string]any
	for _, el := range arr {
		jm := wave3JobsMap(el)
		if jm == nil {
			continue
		}
		jt := wave3JobsCleanJobTitle(wave3JobsFirstNonEmpty(
			wave3JobsPlain(caseInsensitiveFieldM4(jm, "title"), 180),
			wave3JobsPlain(caseInsensitiveFieldM4(jm, "jobTitle"), 180),
			wave3JobsPlain(caseInsensitiveFieldM4(jm, "Title"), 180),
		))
		if jt == "" {
			continue
		}
		rec := map[string]any{"title": jt}
		if dept := wave3JobsFirstNonEmpty(
			wave3JobsPlain(caseInsensitiveFieldM4(jm, "department"), 120),
			wave3JobsPlain(caseInsensitiveFieldM4(jm, "agency"), 120),
		); dept != "" {
			rec["company"] = dept
		}
		if loc := wave3JobsFirstNonEmpty(
			wave3JobsPlain(caseInsensitiveFieldM4(jm, "location"), 120),
			wave3JobsPlain(caseInsensitiveFieldM4(jm, "city"), 80),
		); loc != "" {
			rec["location"] = loc
		}
		if emp := wave3JobsPlain(caseInsensitiveFieldM4(jm, "jobType"), 60); emp != "" {
			rec["employmentType"] = emp
		}
		if dp := wave3JobsNormalizeDate(wave3JobsFirstNonEmpty(
			wave3JobsPlain(caseInsensitiveFieldM4(jm, "postedDate"), 40),
			wave3JobsPlain(caseInsensitiveFieldM4(jm, "openingDate"), 40),
		)); dp != "" {
			rec["datePosted"] = dp
		}
		if u := wave3JobsSafeURL(wave3JobsFirstNonEmpty(
			wave3JobsPlain(caseInsensitiveFieldM4(jm, "url"), 500),
			wave3JobsPlain(caseInsensitiveFieldM4(jm, "jobUrl"), 500),
		), origURL); u != "" {
			rec["url"] = u
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}
	if total < len(recs) {
		total = len(recs)
	}
	return wave3JobsBuildListingsDoc(title, origURL, recs, total, nil), true
}

func wave3JobsExtractNeoGovHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !wave3JobsContainsASCIIFold(rawHTML, "governmentjobs") &&
		!wave3JobsContainsASCIIFold(rawHTML, "schooljobs") &&
		!wave3JobsContainsASCIIFold(rawHTML, "neogov") &&
		!wave3JobsContainsASCIIFold(rawHTML, "jobposting") &&
		!wave3JobsContainsASCIIFold(rawHTML, "job-listing") {
		return nil
	}
	if postings := wave3JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if len(postings) == 1 {
			if jp, ok := wave3JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
				return wave3JobsBuildPostingResult(jp, baseURL, extractorID)
			}
		}
		var recs []map[string]any
		for _, p := range postings {
			if jp, ok := wave3JobsNormalizeJobPostingLD(p, baseURL); ok {
				rec := map[string]any{"title": jp.Title}
				if jp.Company != "" {
					rec["company"] = jp.Company
				}
				if len(jp.Locations) > 0 {
					rec["location"] = strings.Join(jp.Locations, "; ")
				}
				if jp.EmploymentType != "" {
					rec["employmentType"] = jp.EmploymentType
				}
				if jp.DatePosted != "" {
					rec["datePosted"] = jp.DatePosted
				}
				if jp.URL != "" {
					rec["url"] = jp.URL
				}
				recs = append(recs, rec)
			}
		}
		if len(recs) > 0 {
			return wave3JobsBuildListingsResult("NeoGov Public Sector Jobs", baseURL, extractorID, recs, len(recs), nil)
		}
	}

	doc := ParseHTMLDoc(rawHTML, wave3JobsMaxHTMLBytes*2)
	if doc == nil || wave3JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}

	// Single job posting DOM fallback
	var h1Title string
	if h1 := doc.First("h1"); h1 != nil {
		h1Title = wave3JobsCleanJobTitle(h1.Text())
	}
	var descMD string
	for _, sel := range []string{`#job-description`, `.job-description`, `[itemprop="description"]`, `main`} {
		if el := doc.First(sel); el != nil {
			cand := wave3JobsRichText(el.OuterHTML(), baseURL, 14000)
			if len(cand) >= 40 {
				descMD = cand
				break
			}
		}
	}
	if h1Title != "" && descMD != "" && !wave3JobsContainsASCIIFold(baseURL, "/careers/") {
		return wave3JobsBuildPostingResult(wave3JobPostingNorm{
			Title:       h1Title,
			Description: descMD,
			URL:         wave3JobsSafeURL(baseURL, baseURL),
		}, baseURL, extractorID)
	}

	// Board list DOM fallback (`.job-listing`, `li.list-item`, `a.item-details-link`, `[data-job-id]`)
	var recs []map[string]any
	for _, sel := range []string{`li.list-item`, `.job-listing`, `tr.job-item`, `[data-job-id]`} {
		for _, item := range doc.Select(sel, 50) {
			var jt, ju string
			if a := item.First(`a`); a != nil {
				jt = wave3JobsCleanJobTitle(a.Text())
				ju = wave3JobsSafeURL(wave3JobsAttr(a, "href"), baseURL)
			}
			if jt == "" {
				if h := item.First(`h2, h3, .job-title`); h != nil {
					jt = wave3JobsCleanJobTitle(h.Text())
				}
			}
			if jt == "" {
				continue
			}
			rec := map[string]any{"title": jt}
			if ju != "" {
				rec["url"] = ju
			}
			if loc := item.First(`.job-location, .location`); loc != nil {
				if lt := SanitizeSchemaPlainField(loc.Text(), 100); lt != "" {
					rec["location"] = lt
				}
			}
			if dept := item.First(`.department, .agency`); dept != nil {
				if dt := SanitizeSchemaPlainField(dept.Text(), 100); dt != "" {
					rec["company"] = dt
				}
			}
			recs = append(recs, rec)
		}
		if len(recs) > 0 {
			break
		}
	}
	if len(recs) > 0 {
		pageTitle := ""
		if tEl := doc.First("title"); tEl != nil {
			pageTitle = wave3JobsCleanPageTitle(tEl.Text())
		}
		if pageTitle == "" {
			pageTitle = wave3JobsFirstNonEmpty(h1Title, "NeoGov Public Sector Jobs")
		}
		return wave3JobsBuildListingsResult(pageTitle, baseURL, extractorID, recs, len(recs), nil)
	}
	if h1Title != "" && descMD != "" {
		return wave3JobsBuildPostingResult(wave3JobPostingNorm{
			Title:       h1Title,
			Description: descMD,
			URL:         wave3JobsSafeURL(baseURL, baseURL),
		}, baseURL, extractorID)
	}
	return nil
}

// ── #227 Bullhorn Career Portal (`bullhorn_joborder_json` + `bullhorn_portal_html`) ───────────────

func wave3JobsFormatBullhornJSON(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	m := wave3JobsMap(parsed)
	if m == nil || wave3JobsHasJSONError(m) {
		return nil, false
	}
	dataVal := caseInsensitiveFieldM4(m, "data")
	// Single JobOrder entity (`{"data": {"id": ..., "title": ...}}`)
	if single := wave3JobsMap(dataVal); single != nil {
		jt := wave3JobsCleanJobTitle(wave3JobsPlain(caseInsensitiveFieldM4(single, "title"), 200))
		if jt == "" {
			return nil, false
		}
		loc := wave3JobsFormatBullhornAddress(caseInsensitiveFieldM4(single, "address"))
		cat := ""
		if pc := wave3JobsMap(caseInsensitiveFieldM4(single, "publishedCategory")); pc != nil {
			cat = wave3JobsPlain(caseInsensitiveFieldM4(pc, "name"), 100)
		}
		emp := wave3JobsPlain(caseInsensitiveFieldM4(single, "employmentType"), 60)
		posted := wave3JobsNormalizeTimestampUnix(caseInsensitiveFieldM4(single, "dateLastPublished"))
		desc := wave3JobsRichText(jsonScalarToString(caseInsensitiveFieldM4(single, "publicDescription")), origURL, 14000)
		var lines []string
		lines = append(lines, "# "+jt, "")
		if cat != "" {
			lines = append(lines, "- **Category**: "+cat)
		}
		if loc != "" {
			lines = append(lines, "- **Location**: "+loc)
		}
		if emp != "" {
			lines = append(lines, "- **Employment Type**: "+emp)
		}
		if posted != "" {
			lines = append(lines, "- **Published**: "+posted)
		}
		if desc != "" {
			lines = append(lines, "", "## Description", "", desc)
		}
		rec := map[string]any{"title": jt}
		if idStr := wave3JobsPlain(caseInsensitiveFieldM4(single, "id"), 40); idStr != "" {
			rec["id"] = idStr
		}
		if loc != "" {
			rec["location"] = loc
		}
		if emp != "" {
			rec["employmentType"] = emp
		}
		if posted != "" {
			rec["datePosted"] = posted
		}
		return &DeclarativeFormattedDoc{
			Title:         jt,
			PublishedTime: posted,
			Markdown:      strings.Join(lines, "\n"),
			Records:       []map[string]any{rec},
			Total:         wave3JobsIntPtr(1),
			Returned:      wave3JobsIntPtr(1),
			Truncated:     wave3JobsBoolPtr(false),
		}, true
	}

	// Search/Query JobOrder list (`{"total": N, "data": [...]}`)
	arr := wave3JobsSlice(dataVal)
	if len(arr) == 0 {
		return nil, false
	}
	total, okTot := wave3JobsIntFromAny(caseInsensitiveFieldM4(m, "total"))
	if !okTot || total < len(arr) {
		total = len(arr)
	}
	var recs []map[string]any
	for _, el := range arr {
		jm := wave3JobsMap(el)
		if jm == nil {
			continue
		}
		jt := wave3JobsCleanJobTitle(wave3JobsPlain(caseInsensitiveFieldM4(jm, "title"), 200))
		if jt == "" {
			continue
		}
		rec := map[string]any{"title": jt}
		if idStr := wave3JobsPlain(caseInsensitiveFieldM4(jm, "id"), 40); idStr != "" {
			rec["id"] = idStr
		}
		if pc := wave3JobsMap(caseInsensitiveFieldM4(jm, "publishedCategory")); pc != nil {
			if cn := wave3JobsPlain(caseInsensitiveFieldM4(pc, "name"), 100); cn != "" {
				rec["department"] = cn
			}
		}
		if loc := wave3JobsFormatBullhornAddress(caseInsensitiveFieldM4(jm, "address")); loc != "" {
			rec["location"] = loc
		}
		if emp := wave3JobsPlain(caseInsensitiveFieldM4(jm, "employmentType"), 60); emp != "" {
			rec["employmentType"] = emp
		}
		if dp := wave3JobsNormalizeTimestampUnix(caseInsensitiveFieldM4(jm, "dateLastPublished")); dp != "" {
			rec["datePosted"] = dp
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}
	heading := "Bullhorn Career Portal — Open Jobs"
	if cl := strings.TrimSpace(params["cluster"]); cl != "" {
		heading = fmt.Sprintf("Bullhorn Career Portal (%s) — Open Jobs", cl)
	}
	return wave3JobsBuildListingsDoc(heading, origURL, recs, total, nil), true
}

func wave3JobsFormatBullhornAddress(v any) string {
	addr := wave3JobsMap(v)
	if addr == nil {
		return ""
	}
	var parts []string
	for _, k := range []string{"city", "state", "countryName", "countryCode"} {
		if p := wave3JobsPlain(caseInsensitiveFieldM4(addr, k), 60); p != "" {
			if k == "countryCode" && len(parts) >= 2 {
				continue
			}
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ", ")
}

func wave3JobsExtractBullhornHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	host := wave3JobsHostLower(baseURL)
	if !strings.Contains(host, "bullhornstaffing.com") &&
		!wave3JobsContainsASCIIFold(rawHTML, "bullhorn") &&
		!wave3JobsContainsASCIIFold(rawHTML, "bh-career") &&
		!wave3JobsContainsASCIIFold(rawHTML, "oscp") {
		return nil
	}
	if postings := wave3JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if jp, ok := wave3JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
			return wave3JobsBuildPostingResult(jp, baseURL, extractorID)
		}
	}
	doc := ParseHTMLDoc(rawHTML, wave3JobsMaxHTMLBytes*2)
	if doc == nil || wave3JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}
	var recs []map[string]any
	for _, card := range doc.Select(`.job-board-card, .job-card, .bhi-job, li.job-item, [data-job-id]`, 40) {
		var jt, ju string
		if a := card.First(`a`); a != nil {
			jt = wave3JobsCleanJobTitle(a.Text())
			ju = wave3JobsSafeURL(wave3JobsAttr(a, "href"), baseURL)
		}
		if jt == "" {
			if h := card.First(`h2, h3, h4, .job-title`); h != nil {
				jt = wave3JobsCleanJobTitle(h.Text())
			}
		}
		if jt == "" {
			continue
		}
		rec := map[string]any{"title": jt}
		if ju != "" {
			rec["url"] = ju
		}
		if loc := card.First(`.location, .job-location`); loc != nil {
			if lt := SanitizeSchemaPlainField(loc.Text(), 100); lt != "" {
				rec["location"] = lt
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		return wave3JobsBuildListingsResult("Bullhorn Career Portal Jobs", baseURL, extractorID, recs, len(recs), nil)
	}
	if h1 := doc.First("h1"); h1 != nil {
		if jt := wave3JobsCleanJobTitle(h1.Text()); jt != "" {
			if descEl := doc.First(`.job-description, [itemprop="description"], main`); descEl != nil {
				if desc := wave3JobsRichText(descEl.OuterHTML(), baseURL, 14000); len(desc) >= 40 {
					return wave3JobsBuildPostingResult(wave3JobPostingNorm{
						Title:       jt,
						Description: desc,
						URL:         wave3JobsSafeURL(baseURL, baseURL),
					}, baseURL, extractorID)
				}
			}
		}
	}
	return nil
}

// ── #228 Oracle Taleo (`taleo_full_html` SSR FreeMarker fallback) ──────────────────────────────

func wave3JobsExtractTaleoHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	host := wave3JobsHostLower(baseURL)
	if !strings.Contains(host, "taleo.net") &&
		!wave3JobsContainsASCIIFold(baseURL, "/careersection/") &&
		!wave3JobsContainsASCIIFold(rawHTML, "taleo") &&
		!wave3JobsContainsASCIIFold(rawHTML, "careersection") &&
		!wave3JobsContainsASCIIFold(rawHTML, "requisitionlist") &&
		!wave3JobsContainsASCIIFold(rawHTML, "jobposting") &&
		!wave3JobsContainsASCIIFold(rawHTML, "ftllist") {
		return nil
	}
	if postings := wave3JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if jp, ok := wave3JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
			return wave3JobsBuildPostingResult(jp, baseURL, extractorID)
		}
	}
	if fillRes := wave3JobsExtractTaleoFillList(rawHTML, baseURL, extractorID); fillRes != nil {
		return fillRes
	}
	doc := ParseHTMLDoc(rawHTML, wave3JobsMaxHTMLBytes*2)
	if doc == nil || wave3JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}

	// Taleo FreeMarker job listing table / list (`.ftllist`, `#requisitionListInterface`, `span.titlelink a`)
	var recs []map[string]any
	for _, row := range doc.Select(`#requisitionListInterface tr.ftlrow, .ftllist tr, li.job-item, div.requisition`, 50) {
		var jt, ju string
		if a := row.First(`span.titlelink a, a.titlelink, h2 a, h3 a, a`); a != nil {
			jt = wave3JobsCleanJobTitle(a.Text())
			ju = wave3JobsSafeURL(wave3JobsAttr(a, "href"), baseURL)
		}
		if jt == "" {
			continue
		}
		rec := map[string]any{"title": jt}
		if ju != "" {
			rec["url"] = ju
		}
		if loc := row.First(`.location, span[id*="location"]`); loc != nil {
			if lt := SanitizeSchemaPlainField(loc.Text(), 100); lt != "" {
				rec["location"] = lt
			}
		}
		if pd := row.First(`.postingdate, span[id*="postingDate"]`); pd != nil {
			if pt := wave3JobsNormalizeDate(SanitizeSchemaPlainField(pd.Text(), 40)); pt != "" {
				rec["datePosted"] = pt
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		host := wave3JobsHostLower(baseURL)
		boardTitle := "Oracle Taleo Career Section"
		if host != "" {
			boardTitle = "Oracle Taleo Career Section — " + host
		}
		return wave3JobsBuildListingsResult(boardTitle, baseURL, extractorID, recs, len(recs), nil)
	}

	// Taleo jobdetail.ftl page
	var reqTitle string
	for _, sel := range []string{`span#requisitionDescriptionInterface\.reqTitleLinkAction\.row1`, `h1.titlepage`, `.editablesection h1`, `h1`} {
		if el := doc.First(sel); el != nil {
			if cand := wave3JobsCleanJobTitle(el.Text()); cand != "" {
				reqTitle = cand
				break
			}
		}
	}
	if reqTitle != "" {
		var descMD string
		for _, sel := range []string{`#requisitionDescriptionInterface\.ID1458\.row1`, `.mastercontentpanel3`, `.contentlinepanel`, `main`} {
			if el := doc.First(sel); el != nil {
				cand := wave3JobsRichText(el.OuterHTML(), baseURL, 14000)
				if len(cand) >= 40 {
					descMD = cand
					break
				}
			}
		}
		if descMD != "" {
			return wave3JobsBuildPostingResult(wave3JobPostingNorm{
				Title:       reqTitle,
				Description: descMD,
				URL:         wave3JobsSafeURL(baseURL, baseURL),
			}, baseURL, extractorID)
		}
	}
	return nil
}

func wave3JobsIsASCIIDigits(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func wave3JobsExtractFillListArgs(rawHTML, ifaceMarker, listMarker string) []string {
	idx := strings.Index(rawHTML, ifaceMarker)
	if idx < 0 {
		return nil
	}
	sub := rawHTML[idx+len(ifaceMarker):]
	if len(sub) > 256*1024 {
		sub = sub[:256*1024]
	}
	arrStart := strings.IndexByte(sub, '[')
	if arrStart < 0 || arrStart > 160 {
		return nil
	}
	if listMarker != "" && !strings.Contains(sub[:arrStart], listMarker) {
		return nil
	}
	s := sub[arrStart+1:]
	var args []string
	i := 0
	for i < len(s) && len(args) < 4096 {
		for i < len(s) && (s[i] == ' ' || s[i] == ',' || s[i] == '\n' || s[i] == '\r' || s[i] == '\t') {
			i++
		}
		if i >= len(s) || s[i] == ']' {
			break
		}
		q := s[i]
		if q != '\'' && q != '"' {
			end := strings.IndexAny(s[i:], ",]")
			if end < 0 {
				break
			}
			args = append(args, strings.TrimSpace(s[i:i+end]))
			i += end
			continue
		}
		i++
		var buf strings.Builder
		for i < len(s) {
			ch := s[i]
			if ch == '\\' && i+1 < len(s) {
				next := s[i+1]
				switch next {
				case 'n':
					buf.WriteByte('\n')
				case 'r':
					buf.WriteByte('\r')
				case 't':
					buf.WriteByte('\t')
				default:
					buf.WriteByte(next)
				}
				i += 2
				continue
			}
			if ch == q {
				i++
				break
			}
			buf.WriteByte(ch)
			i++
		}
		rawVal := buf.String()
		if unesc, err := url.PathUnescape(rawVal); err == nil {
			args = append(args, unesc)
		} else {
			args = append(args, rawVal)
		}
	}
	return args
}

func wave3JobsTaleoCareerSectionPrefix(baseURL string) string {
	bu, err := url.Parse(baseURL)
	if err != nil {
		return "/careersection/"
	}
	lowPath := strings.ToLower(bu.Path)
	idx := strings.Index(lowPath, "/careersection/")
	if idx < 0 {
		return "/careersection/"
	}
	rest := bu.Path[idx+len("/careersection/"):]
	parts := strings.Split(strings.TrimLeft(rest, "/"), "/")
	if len(parts) >= 2 && parts[0] != "" && !strings.HasSuffix(strings.ToLower(parts[0]), ".ftl") && !strings.EqualFold(parts[0], "rest") {
		return "/careersection/" + parts[0] + "/"
	}
	return "/careersection/"
}

func wave3JobsExtractTaleoFillList(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !strings.Contains(rawHTML, "fillList(") {
		return nil
	}
	if args := wave3JobsExtractFillListArgs(rawHTML, "fillList('requisitionDescriptionInterface'", "'descRequisition'"); len(args) >= 12 {
		var title string
		if len(args) > 9 {
			title = wave3JobsCleanJobTitle(args[9])
		}
		if title == "" {
			for _, a := range args {
				if strings.HasPrefix(a, "Submission for the position: ") {
					cand := strings.TrimPrefix(a, "Submission for the position: ")
					if cut := strings.Index(cand, " - (Job Number:"); cut > 0 {
						cand = cand[:cut]
					}
					if t := wave3JobsCleanJobTitle(cand); t != "" {
						title = t
						break
					}
				}
			}
		}
		var blocks []string
		seenBlocks := make(map[string]bool)
		for _, a := range args {
			if !strings.HasPrefix(a, "!*!") {
				continue
			}
			frag := strings.TrimSpace(strings.TrimPrefix(a, "!*!"))
			if frag == "" || seenBlocks[frag] {
				continue
			}
			seenBlocks[frag] = true
			if txt := wave3JobsLinearHTMLToText(frag, 12000); txt != "" {
				blocks = append(blocks, txt)
			}
			if len(blocks) >= 3 {
				break
			}
		}
		if title != "" && len(blocks) > 0 {
			var datePosted, validThrough, salary, payBasis string
			for k := 12; k < len(args); k++ {
				a := strings.TrimSpace(args[k])
				if a == "" {
					continue
				}
				if d := wave3JobsNormalizeDate(a); d != "" {
					if datePosted == "" {
						datePosted = d
					} else if validThrough == "" && d != datePosted {
						validThrough = d
					}
					continue
				}
				if salary == "" && strings.Contains(a, "$") && len(a) <= 60 {
					salary = SanitizeSchemaPlainField(a, 60)
					continue
				}
				if salary != "" && payBasis == "" && (a == "Yearly" || a == "Hourly" || a == "Monthly" || a == "Biweekly") {
					payBasis = a
				}
			}
			if salary != "" && payBasis != "" && !strings.Contains(strings.ToLower(salary), strings.ToLower(payBasis)) {
				salary = salary + " (" + payBasis + ")"
			}
			return wave3JobsBuildPostingResult(wave3JobPostingNorm{
				Title:        title,
				Salary:       salary,
				DatePosted:   datePosted,
				ValidThrough: validThrough,
				URL:          wave3JobsSafeURL(baseURL, baseURL),
				Description:  strings.Join(blocks, "\n\n"),
			}, baseURL, extractorID)
		}
	}

	if args := wave3JobsExtractFillListArgs(rawHTML, "fillList('requisitionListInterface'", "'listRequisition'"); len(args) >= 12 {
		csPrefix := wave3JobsTaleoCareerSectionPrefix(baseURL)
		bu, _ := url.Parse(baseURL)
		var recs []map[string]any
		seenJob := make(map[string]bool)
		for i := 0; i+11 < len(args); i++ {
			jobID := strings.TrimSpace(args[i])
			if len(jobID) < 3 || len(jobID) > 16 || !wave3JobsIsASCIIDigits(jobID) {
				continue
			}
			if strings.TrimSpace(args[i+2]) != jobID || strings.TrimSpace(args[i+1]) == "" || args[i+1] != args[i+3] {
				continue
			}
			if seenJob[jobID] {
				continue
			}
			jt := wave3JobsCleanJobTitle(args[i+1])
			if jt == "" {
				continue
			}
			seenJob[jobID] = true
			rec := map[string]any{"title": jt, "id": jobID}
			if bu != nil && bu.Host != "" {
				rec["url"] = fmt.Sprintf("https://%s%sjobdetail.ftl?job=%s", bu.Host, csPrefix, url.QueryEscape(jobID))
			}
			for k := i + 4; k < len(args) && k <= i+18; k++ {
				if rec["datePosted"] == nil {
					if d := wave3JobsNormalizeDate(args[k]); d != "" {
						rec["datePosted"] = d
						continue
					}
				}
				if rec["salary"] == nil && strings.Contains(args[k], "$") && len(args[k]) <= 60 {
					rec["salary"] = SanitizeSchemaPlainField(args[k], 60)
				}
			}
			recs = append(recs, rec)
			if len(recs) >= wave3JobsMaxRecords {
				break
			}
		}
		if len(recs) > 0 {
			host := wave3JobsHostLower(baseURL)
			boardTitle := "Oracle Taleo Career Section"
			if host != "" {
				boardTitle = "Oracle Taleo Career Section — " + host
			}
			return wave3JobsBuildListingsResult(boardTitle, baseURL, extractorID, recs, len(recs), nil)
		}
	}
	return nil
}

// ── #229 Paradox Olivia (`paradox_olivia_html`) ────────────────────────────────────────────────

func wave3JobsExtractParadoxHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	host := wave3JobsHostLower(baseURL)
	isParadoxHost := strings.Contains(host, "paradox.ai") || strings.Contains(host, "mchire.com")
	probe := rawHTML
	if len(probe) > 131_072 {
		probe = probe[:131_072]
	}
	probeLower := asciiLowerExtractString(probe)
	hasParadoxSig := strings.Contains(probeLower, "paradox.ai") ||
		strings.Contains(probeLower, "mchire") ||
		(strings.Contains(probeLower, "olivia") && (strings.Contains(probeLower, "paradox") || strings.Contains(probeLower, "jobposting") || strings.Contains(probeLower, "__next_data__"))) ||
		(strings.Contains(probeLower, "paradox") && (strings.Contains(probeLower, "jobposting") || strings.Contains(probeLower, "careers")))
	if !isParadoxHost && !hasParadoxSig {
		return nil
	}

	if postings := wave3JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if len(postings) == 1 {
			if jp, ok := wave3JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
				return wave3JobsBuildPostingResult(jp, baseURL, extractorID)
			}
		}
		var recs []map[string]any
		for _, p := range postings {
			if jp, ok := wave3JobsNormalizeJobPostingLD(p, baseURL); ok {
				rec := map[string]any{"title": jp.Title}
				if jp.Company != "" {
					rec["company"] = jp.Company
				}
				if len(jp.Locations) > 0 {
					rec["location"] = strings.Join(jp.Locations, "; ")
				}
				if jp.EmploymentType != "" {
					rec["employmentType"] = jp.EmploymentType
				}
				if jp.DatePosted != "" {
					rec["datePosted"] = jp.DatePosted
				}
				if jp.URL != "" {
					rec["url"] = jp.URL
				}
				recs = append(recs, rec)
			}
		}
		if len(recs) > 0 {
			return wave3JobsBuildListingsResult("Paradox Olivia Career Portal", baseURL, extractorID, recs, len(recs), nil)
		}
	}

	if nextData := wave3JobsExtractNextData(rawHTML); nextData != nil {
		if recs := wave3JobsCollectJobArrayFromAny(nextData, baseURL, 0); len(recs) > 0 {
			return wave3JobsBuildListingsResult("Paradox Olivia Career Portal", baseURL, extractorID, recs, len(recs), nil)
		}
	}

	doc := ParseHTMLDoc(rawHTML, wave3JobsMaxHTMLBytes*2)
	if doc == nil || wave3JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}
	var recs []map[string]any
	for _, card := range doc.Select(`[data-testid*="job"], .job-card, .job-item, li.job-listing`, 40) {
		var jt, ju string
		if a := card.First(`a`); a != nil {
			jt = wave3JobsCleanJobTitle(a.Text())
			ju = wave3JobsSafeURL(wave3JobsAttr(a, "href"), baseURL)
		}
		if jt == "" {
			if h := card.First(`h2, h3, .job-title`); h != nil {
				jt = wave3JobsCleanJobTitle(h.Text())
			}
		}
		if jt == "" {
			continue
		}
		rec := map[string]any{"title": jt}
		if ju != "" {
			rec["url"] = ju
		}
		if loc := card.First(`.location, [data-testid*="location"]`); loc != nil {
			if lt := SanitizeSchemaPlainField(loc.Text(), 100); lt != "" {
				rec["location"] = lt
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		pageTitle := ""
		if tEl := doc.First("title"); tEl != nil {
			pageTitle = wave3JobsCleanPageTitle(tEl.Text())
		}
		if pageTitle == "" {
			pageTitle = "Paradox Olivia Career Portal"
		}
		return wave3JobsBuildListingsResult(pageTitle, baseURL, extractorID, recs, len(recs), nil)
	}
	return nil
}

// ── #230 Staffing ATS Pack (`staffing_ats_json` + `staffing_ats_pack_html`) ────────────────────

func wave3JobsFormatStaffingJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if m := wave3JobsMap(parsed); m != nil && wave3JobsHasJSONError(m) {
		return nil, false
	}
	recs := wave3JobsCollectJobArrayFromAny(parsed, origURL, 0)
	if len(recs) == 0 {
		return nil, false
	}
	total := len(recs)
	if m := wave3JobsMap(parsed); m != nil {
		for _, k := range []string{"total", "totalCount", "count"} {
			if t, ok := wave3JobsIntFromAny(caseInsensitiveFieldM4(m, k)); ok && t > total {
				total = t
				break
			}
		}
	}
	return wave3JobsBuildListingsDoc("Staffing ATS Open Roles", origURL, recs, total, nil), true
}

func wave3JobsExtractStaffingATSPackHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	host := wave3JobsHostLower(baseURL)
	isKnownHost := strings.Contains(host, "crelate.com") || strings.Contains(host, "jobdiva.com") || strings.Contains(host, "ceipal.com")
	if !isKnownHost &&
		!wave3JobsContainsASCIIFold(rawHTML, "crelate") &&
		!wave3JobsContainsASCIIFold(rawHTML, "jobdiva") &&
		!wave3JobsContainsASCIIFold(rawHTML, "ceipal") {
		return nil
	}
	if postings := wave3JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if len(postings) == 1 {
			if jp, ok := wave3JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
				return wave3JobsBuildPostingResult(jp, baseURL, extractorID)
			}
		}
		var recs []map[string]any
		for _, p := range postings {
			if jp, ok := wave3JobsNormalizeJobPostingLD(p, baseURL); ok {
				rec := map[string]any{"title": jp.Title}
				if jp.Company != "" {
					rec["company"] = jp.Company
				}
				if len(jp.Locations) > 0 {
					rec["location"] = strings.Join(jp.Locations, "; ")
				}
				if jp.EmploymentType != "" {
					rec["employmentType"] = jp.EmploymentType
				}
				if jp.URL != "" {
					rec["url"] = jp.URL
				}
				recs = append(recs, rec)
			}
		}
		if len(recs) > 0 {
			return wave3JobsBuildListingsResult("Staffing ATS Open Roles", baseURL, extractorID, recs, len(recs), nil)
		}
	}

	if nextData := wave3JobsExtractNextData(rawHTML); nextData != nil {
		if recs := wave3JobsCollectJobArrayFromAny(nextData, baseURL, 0); len(recs) > 0 {
			return wave3JobsBuildListingsResult("Staffing ATS Open Roles", baseURL, extractorID, recs, len(recs), nil)
		}
	}

	doc := ParseHTMLDoc(rawHTML, wave3JobsMaxHTMLBytes*2)
	if doc == nil || wave3JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}
	var recs []map[string]any
	for _, card := range doc.Select(`.portal-job, .job-listing, .job-item, .job-card, tr.job-row, #openjobs tr`, 50) {
		var jt, ju string
		if a := card.First(`a`); a != nil {
			jt = wave3JobsCleanJobTitle(a.Text())
			ju = wave3JobsSafeURL(wave3JobsAttr(a, "href"), baseURL)
		}
		if jt == "" {
			if h := card.First(`h2, h3, .job-title`); h != nil {
				jt = wave3JobsCleanJobTitle(h.Text())
			}
		}
		if jt == "" {
			continue
		}
		rec := map[string]any{"title": jt}
		if ju != "" {
			rec["url"] = ju
		}
		if loc := card.First(`.location, .job-location`); loc != nil {
			if lt := SanitizeSchemaPlainField(loc.Text(), 100); lt != "" {
				rec["location"] = lt
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		return wave3JobsBuildListingsResult("Staffing ATS Open Roles", baseURL, extractorID, recs, len(recs), nil)
	}
	if h1 := doc.First("h1"); h1 != nil {
		if jt := wave3JobsCleanJobTitle(h1.Text()); jt != "" {
			if descEl := doc.First(`.job-description, [itemprop="description"], main`); descEl != nil {
				if desc := wave3JobsRichText(descEl.OuterHTML(), baseURL, 14000); len(desc) >= 40 {
					return wave3JobsBuildPostingResult(wave3JobPostingNorm{
						Title:       jt,
						Description: desc,
						URL:         wave3JobsSafeURL(baseURL, baseURL),
					}, baseURL, extractorID)
				}
			}
		}
	}
	return nil
}

// ── #231 SMB ATS Full (`manatal_jobs_json`, `smb_ats_json`, `smb_ats_full_html`) ──────────────

func wave3JobsFormatManatalJSON(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	m := wave3JobsMap(parsed)
	if m == nil || wave3JobsHasJSONError(m) {
		return nil, false
	}
	// Single Manatal job object
	if posName := wave3JobsCleanJobTitle(wave3JobsPlain(caseInsensitiveFieldM4(m, "position_name"), 200)); posName != "" {
		org := wave3JobsPlain(caseInsensitiveFieldM4(m, "organization_name"), 120)
		loc := wave3JobsFormatManatalLocation(m)
		emp := wave3JobsPlain(caseInsensitiveFieldM4(m, "contract_details"), 60)
		posted := wave3JobsNormalizeDate(wave3JobsPlain(caseInsensitiveFieldM4(m, "created_at"), 40))
		desc := wave3JobsRichText(jsonScalarToString(caseInsensitiveFieldM4(m, "description")), origURL, 14000)
		heading := posName
		if org != "" {
			heading = posName + " — " + org
		}
		var lines []string
		lines = append(lines, "# "+heading, "")
		if org != "" {
			lines = append(lines, "- **Company**: "+org)
		}
		if loc != "" {
			lines = append(lines, "- **Location**: "+loc)
		}
		if emp != "" {
			lines = append(lines, "- **Contract**: "+emp)
		}
		if posted != "" {
			lines = append(lines, "- **Posted**: "+posted)
		}
		if desc != "" {
			lines = append(lines, "", "## Description", "", desc)
		}
		rec := map[string]any{"title": posName}
		if org != "" {
			rec["company"] = org
		}
		if loc != "" {
			rec["location"] = loc
		}
		if emp != "" {
			rec["employmentType"] = emp
		}
		if posted != "" {
			rec["datePosted"] = posted
		}
		return &DeclarativeFormattedDoc{
			Title:         heading,
			Author:        org,
			PublishedTime: posted,
			Markdown:      strings.Join(lines, "\n"),
			Records:       []map[string]any{rec},
			Total:         wave3JobsIntPtr(1),
			Returned:      wave3JobsIntPtr(1),
			Truncated:     wave3JobsBoolPtr(false),
		}, true
	}

	arr := wave3JobsSlice(caseInsensitiveFieldM4(m, "results"))
	if len(arr) == 0 {
		return nil, false
	}
	total, okTot := wave3JobsIntFromAny(caseInsensitiveFieldM4(m, "count"))
	if !okTot || total < len(arr) {
		total = len(arr)
	}
	var recs []map[string]any
	firstOrg := ""
	for _, el := range arr {
		jm := wave3JobsMap(el)
		if jm == nil {
			continue
		}
		jt := wave3JobsCleanJobTitle(wave3JobsFirstNonEmpty(
			wave3JobsPlain(caseInsensitiveFieldM4(jm, "position_name"), 200),
			wave3JobsPlain(caseInsensitiveFieldM4(jm, "title"), 200),
		))
		if jt == "" {
			continue
		}
		rec := map[string]any{"title": jt}
		if idStr := wave3JobsPlain(caseInsensitiveFieldM4(jm, "id"), 40); idStr != "" {
			rec["id"] = idStr
		}
		if org := wave3JobsPlain(caseInsensitiveFieldM4(jm, "organization_name"), 120); org != "" {
			rec["company"] = org
			if firstOrg == "" {
				firstOrg = org
			}
		}
		if loc := wave3JobsFormatManatalLocation(jm); loc != "" {
			rec["location"] = loc
		}
		if emp := wave3JobsPlain(caseInsensitiveFieldM4(jm, "contract_details"), 60); emp != "" {
			rec["employmentType"] = emp
		}
		if dp := wave3JobsNormalizeDate(wave3JobsPlain(caseInsensitiveFieldM4(jm, "created_at"), 40)); dp != "" {
			rec["datePosted"] = dp
		}
		if hash := wave3JobsPlain(caseInsensitiveFieldM4(jm, "hash"), 40); hash != "" {
			slug := strings.TrimSpace(params["slug"])
			if slug != "" {
				rec["url"] = fmt.Sprintf("https://jobs.manatal.com/%s/jobs/%s", url.PathEscape(slug), url.PathEscape(hash))
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}
	heading := "Manatal Career Page"
	if firstOrg != "" {
		heading = firstOrg + " — Open Roles"
	} else if slug := strings.TrimSpace(params["slug"]); slug != "" {
		heading = slug + " — Open Roles"
	}
	doc := wave3JobsBuildListingsDoc(heading, origURL, recs, total, nil)
	if doc != nil {
		if nextURL := wave3JobsSafeURL(wave3JobsPlain(caseInsensitiveFieldM4(m, "next"), 500), origURL); nextURL != "" {
			doc.NextCursor = nextURL
			doc.Truncated = wave3JobsBoolPtr(true)
		}
	}
	return doc, true
}

func wave3JobsFormatManatalLocation(jm map[string]any) string {
	var parts []string
	for _, k := range []string{"city", "state", "country"} {
		if p := wave3JobsPlain(caseInsensitiveFieldM4(jm, k), 60); p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		if ld := wave3JobsPlain(caseInsensitiveFieldM4(jm, "location_display"), 120); ld != "" {
			parts = append(parts, ld)
		}
	}
	if rem, ok := caseInsensitiveFieldM4(jm, "is_remote").(bool); ok && rem {
		if len(parts) > 0 {
			return strings.Join(parts, ", ") + " (Remote)"
		}
		return "Remote"
	}
	return strings.Join(parts, ", ")
}

func wave3JobsFormatSMBAtsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if m := wave3JobsMap(parsed); m != nil && wave3JobsHasJSONError(m) {
		return nil, false
	}
	recs := wave3JobsCollectJobArrayFromAny(parsed, origURL, 0)
	if len(recs) == 0 {
		return nil, false
	}
	return wave3JobsBuildListingsDoc("SMB ATS Open Roles", origURL, recs, len(recs), nil), true
}

func wave3JobsExtractSMBAtsFullHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if postings := wave3JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if len(postings) == 1 {
			if jp, ok := wave3JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
				return wave3JobsBuildPostingResult(jp, baseURL, extractorID)
			}
		}
		var recs []map[string]any
		for _, p := range postings {
			if jp, ok := wave3JobsNormalizeJobPostingLD(p, baseURL); ok {
				rec := map[string]any{"title": jp.Title}
				if jp.Company != "" {
					rec["company"] = jp.Company
				}
				if len(jp.Locations) > 0 {
					rec["location"] = strings.Join(jp.Locations, "; ")
				}
				if jp.EmploymentType != "" {
					rec["employmentType"] = jp.EmploymentType
				}
				if jp.URL != "" {
					rec["url"] = jp.URL
				}
				recs = append(recs, rec)
			}
		}
		if len(recs) > 0 {
			return wave3JobsBuildListingsResult("Open Positions", baseURL, extractorID, recs, len(recs), nil)
		}
	}
	doc := ParseHTMLDoc(rawHTML, wave3JobsMaxHTMLBytes*2)
	if doc == nil || wave3JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}
	var recs []map[string]any
	for _, card := range doc.Select(`.job-list-item, .vacancy-item, .job-opening, li.job, tr.jobRow`, 50) {
		var jt, ju string
		if a := card.First(`a`); a != nil {
			jt = wave3JobsCleanJobTitle(a.Text())
			ju = wave3JobsSafeURL(wave3JobsAttr(a, "href"), baseURL)
		}
		if jt == "" {
			continue
		}
		rec := map[string]any{"title": jt}
		if ju != "" {
			rec["url"] = ju
		}
		if loc := card.First(`.location, .job-location`); loc != nil {
			if lt := SanitizeSchemaPlainField(loc.Text(), 100); lt != "" {
				rec["location"] = lt
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		return wave3JobsBuildListingsResult("Open Positions", baseURL, extractorID, recs, len(recs), nil)
	}
	if h1 := doc.First("h1"); h1 != nil {
		if jt := wave3JobsCleanJobTitle(h1.Text()); jt != "" {
			if descEl := doc.First(`.job-description, [itemprop="description"], main`); descEl != nil {
				if desc := wave3JobsRichText(descEl.OuterHTML(), baseURL, 14000); len(desc) >= 40 {
					return wave3JobsBuildPostingResult(wave3JobPostingNorm{
						Title:       jt,
						Description: desc,
						URL:         wave3JobsSafeURL(baseURL, baseURL),
					}, baseURL, extractorID)
				}
			}
		}
	}
	return nil
}

// ── #232 Education Job Boards (`edu_job_boards_html`) ──────────────────────────────────────────

func wave3JobsExtractEduJobBoardsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if postings := wave3JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if len(postings) == 1 {
			if jp, ok := wave3JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
				return wave3JobsBuildPostingResult(jp, baseURL, extractorID)
			}
		}
		var recs []map[string]any
		for _, p := range postings {
			if jp, ok := wave3JobsNormalizeJobPostingLD(p, baseURL); ok {
				rec := map[string]any{"title": jp.Title}
				if jp.Company != "" {
					rec["company"] = jp.Company
				}
				if len(jp.Locations) > 0 {
					rec["location"] = strings.Join(jp.Locations, "; ")
				}
				if jp.EmploymentType != "" {
					rec["employmentType"] = jp.EmploymentType
				}
				if jp.DatePosted != "" {
					rec["datePosted"] = jp.DatePosted
				}
				if jp.URL != "" {
					rec["url"] = jp.URL
				}
				recs = append(recs, rec)
			}
		}
		if len(recs) > 0 {
			return wave3JobsBuildListingsResult("Education Job Board", baseURL, extractorID, recs, len(recs), nil)
		}
	}

	doc := ParseHTMLDoc(rawHTML, wave3JobsMaxHTMLBytes*2)
	if doc == nil || wave3JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}

	// Reject unhydrated EdJoin / K12JobSpot CSR Underscore templates (`<%- item.postingID %>` with no real jobs)
	var recs []map[string]any
	for _, card := range doc.Select(`.lister__item, .job-listing, .job-card, .posting-card, .job-row, table.jobs tr`, 50) {
		txt := card.Text()
		if strings.Contains(txt, "<%-") || strings.Contains(txt, "<%=") {
			continue
		}
		var jt, ju string
		if a := card.First(`a.lister__view-details, h3 a, h2 a, a.job-title, a`); a != nil {
			jt = wave3JobsCleanJobTitle(a.Text())
			ju = wave3JobsSafeURL(wave3JobsAttr(a, "href"), baseURL)
		}
		if jt == "" {
			if h := card.First(`h2, h3, .job-title`); h != nil {
				jt = wave3JobsCleanJobTitle(h.Text())
			}
		}
		if jt == "" || strings.Contains(jt, "<%") {
			continue
		}
		rec := map[string]any{"title": jt}
		if ju != "" {
			rec["url"] = ju
		}
		if org := card.First(`.lister__meta-item--recruiter, .employer, .district-name, .company`); org != nil {
			if ot := SanitizeSchemaPlainField(org.Text(), 100); ot != "" && !strings.Contains(ot, "<%") {
				rec["company"] = ot
			}
		}
		if loc := card.First(`.lister__meta-item--location, .location, .job-location`); loc != nil {
			if lt := SanitizeSchemaPlainField(loc.Text(), 100); lt != "" && !strings.Contains(lt, "<%") {
				rec["location"] = lt
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		pageTitle := ""
		if tEl := doc.First("title"); tEl != nil {
			pageTitle = wave3JobsCleanPageTitle(tEl.Text())
		}
		if pageTitle == "" {
			pageTitle = "Education Job Board"
		}
		return wave3JobsBuildListingsResult(pageTitle, baseURL, extractorID, recs, len(recs), nil)
	}

	// Single posting DOM fallback (Chronicle / HigherEdJobs / K12JobSpot / EdJoin detail page)
	if h1 := doc.First("h1"); h1 != nil {
		if jt := wave3JobsCleanJobTitle(h1.Text()); jt != "" && !strings.Contains(jt, "<%") {
			for _, sel := range []string{`.mds-prose`, `#jobDesc`, `.job-description`, `[itemprop="description"]`, `main`} {
				if el := doc.First(sel); el != nil {
					desc := wave3JobsRichText(el.OuterHTML(), baseURL, 14000)
					if len(desc) >= 40 && !strings.Contains(desc, "<%- item.") {
						return wave3JobsBuildPostingResult(wave3JobPostingNorm{
							Title:       jt,
							Description: desc,
							URL:         wave3JobsSafeURL(baseURL, baseURL),
						}, baseURL, extractorID)
					}
				}
			}
		}
	}
	return nil
}

// ── #233 Healthcare Careers (`healthcare_careers_html`) ────────────────────────────────────────

func wave3JobsExtractHealthcareCareersHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	host := wave3JobsHostLower(baseURL)
	if host == "careers.symplr.com" {
		return nil
	}
	isKnownHost := strings.Contains(host, "healthcaresource.com") || host == "www.symplr.com" || host == "symplr.com"
	if !isKnownHost {
		// Never hijack Paradox Olivia career portals or arbitrary hosts with a stray symplr/healthcaresource mention.
		if strings.Contains(host, "paradox.ai") ||
			strings.Contains(host, "mchire.com") ||
			wave3JobsContainsASCIIFold(rawHTML, "paradox.ai") ||
			wave3JobsContainsASCIIFold(rawHTML, "olivia.js") ||
			wave3JobsContainsASCIIFold(rawHTML, "mchire") ||
			(wave3JobsContainsASCIIFold(rawHTML, "olivia") && (wave3JobsContainsASCIIFold(rawHTML, "paradox") || wave3JobsContainsASCIIFold(rawHTML, "__next_data__"))) {
			return nil
		}
		hasPortalDomainRef := wave3JobsContainsASCIIFold(rawHTML, "healthcaresource.com") ||
			wave3JobsContainsASCIIFold(rawHTML, "symplr.com/")
		hasVendorWord := wave3JobsContainsASCIIFold(rawHTML, "healthcaresource") ||
			wave3JobsContainsASCIIFold(rawHTML, "symplr")
		hasPortalDOMSig := wave3JobsContainsASCIIFold(rawHTML, `id="jobtitle"`) ||
			wave3JobsContainsASCIIFold(rawHTML, `id='jobtitle'`) ||
			wave3JobsContainsASCIIFold(rawHTML, `id="jobdescription"`) ||
			wave3JobsContainsASCIIFold(rawHTML, `id='jobdescription'`) ||
			wave3JobsContainsASCIIFold(rawHTML, "jobrow") ||
			wave3JobsContainsASCIIFold(rawHTML, "hc-careers") ||
			wave3JobsContainsASCIIFold(rawHTML, "symplr-careers") ||
			wave3JobsContainsASCIIFold(rawHTML, "symplr talent")
		if !hasPortalDomainRef && !(hasVendorWord && hasPortalDOMSig) {
			return nil
		}
	}
	if postings := wave3JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if len(postings) == 1 {
			if jp, ok := wave3JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
				return wave3JobsBuildPostingResult(jp, baseURL, extractorID)
			}
		}
		var recs []map[string]any
		for _, p := range postings {
			if jp, ok := wave3JobsNormalizeJobPostingLD(p, baseURL); ok {
				rec := map[string]any{"title": jp.Title}
				if jp.Company != "" {
					rec["company"] = jp.Company
				}
				if len(jp.Locations) > 0 {
					rec["location"] = strings.Join(jp.Locations, "; ")
				}
				if jp.EmploymentType != "" {
					rec["employmentType"] = jp.EmploymentType
				}
				if jp.URL != "" {
					rec["url"] = jp.URL
				}
				recs = append(recs, rec)
			}
		}
		if len(recs) > 0 {
			return wave3JobsBuildListingsResult("Healthcare Career Portal", baseURL, extractorID, recs, len(recs), nil)
		}
	}

	doc := ParseHTMLDoc(rawHTML, wave3JobsMaxHTMLBytes*2)
	if doc == nil || wave3JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}
	var recs []map[string]any
	for _, card := range doc.Select(`.job-posting, .job-listing, .job-card, tr.jobRow, li.job-item`, 50) {
		var jt, ju string
		if a := card.First(`a`); a != nil {
			jt = wave3JobsCleanJobTitle(a.Text())
			ju = wave3JobsSafeURL(wave3JobsAttr(a, "href"), baseURL)
		}
		if jt == "" {
			if h := card.First(`h2, h3, .job-title, #jobTitle`); h != nil {
				jt = wave3JobsCleanJobTitle(h.Text())
			}
		}
		if jt == "" {
			continue
		}
		rec := map[string]any{"title": jt}
		if ju != "" {
			rec["url"] = ju
		}
		if loc := card.First(`.location, .job-location`); loc != nil {
			if lt := SanitizeSchemaPlainField(loc.Text(), 100); lt != "" {
				rec["location"] = lt
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		return wave3JobsBuildListingsResult("Healthcare Career Portal", baseURL, extractorID, recs, len(recs), nil)
	}

	var h1Title string
	for _, sel := range []string{`#jobTitle`, `.job-title`, `h1`} {
		if el := doc.First(sel); el != nil {
			if cand := wave3JobsCleanJobTitle(el.Text()); cand != "" {
				h1Title = cand
				break
			}
		}
	}
	if h1Title != "" {
		for _, sel := range []string{`#jobDescription`, `.job-description`, `[itemprop="description"]`, `main`} {
			if el := doc.First(sel); el != nil {
				if desc := wave3JobsRichText(el.OuterHTML(), baseURL, 14000); len(desc) >= 40 {
					return wave3JobsBuildPostingResult(wave3JobPostingNorm{
						Title:       h1Title,
						Description: desc,
						URL:         wave3JobsSafeURL(baseURL, baseURL),
					}, baseURL, extractorID)
				}
			}
		}
	}
	return nil
}
