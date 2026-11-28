package extract

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	wave2dJobsMaxRecords   = 25
	wave2dJobsMaxJSONBytes = 4 * 1024 * 1024
	wave2dJobsMaxHTMLBytes = 512 * 1024
)

var (
	wave2dJobsRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|job\s+not\s+found|position\s+not\s+found|requisition\s+not\s+found|vacancy\s+not\s+found)(?:\b|$)`)
	wave2dJobsRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service)`)
	wave2dJobsRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|403|404|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|403|404|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|403|404|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$`)
	wave2dJobsRxGenericHead   = newLazyRegexp(`(?i)^\s*(?:job\s+details?|job\s+description|job\s+info(?:rmation)?|job\s+posting|careers?(?:\s+(?:home|portal|site|page|center|opportunities))?|career\s+opportunities|review\s+vacancy|search\s+(?:jobs|results|openings|positions|careers)|job\s+search(?:\s+results)?|jobs?|job\s+listings?|job\s+openings|job\s+opportunities|current\s+openings|open\s+positions|positions?|roles?|search|home|welcome|apply(?:\s+now)?|join\s+our\s+team|log\s*in|sign\s+in|loading|usajobs|statejobsny(?:\s*-\s*public\s+information(?:\s*:\s*review\s+vacancy)?)?|calcareers|builtin|wellfound|dice)\s*[:.!]?\s*$`)
	wave2dJobsRxTitleSep      = newLazyRegexp(`\s*\|\s*|\s+[-\x{2013}\x{2014}]\s+`)
	wave2dJobsRxJobDetailsSfx = newLazyRegexp(`(?i)\s+job\s+details?(?:\s*[|\-\x{2013}\x{2014}].*)?$`)
	wave2dJobsRxISODate       = newLazyRegexp(`^(\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01]))(?:$|T\d{2}:\d{2}| \d{2}:\d{2})`)
	wave2dJobsRxSlashDate     = newLazyRegexp(`^(\d{1,2})/(\d{1,2})/(\d{4})$`)
	wave2dJobsRxJobPostingTok = newLazyRegexp(`(?i)JobPosting`)
	wave2dJobsRxHTMLTagProbe  = newLazyRegexp(`<[a-zA-Z!/]`)
)

// IsWave2dJobsJSONMode reports whether mode is handled by Category S US Jobs JSON formatters (#163-#166).
func IsWave2dJobsJSONMode(mode string) bool {
	switch mode {
	case "usajobs_json",
		"paycom_json",
		"adp_wfn_json",
		"eightfold_job_json",
		"eightfold_board_json":
		return true
	default:
		return false
	}
}

// FormatWave2dJobsJSONDoc formats a Category S US Jobs JSON payload into a DeclarativeFormattedDoc.
func FormatWave2dJobsJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dJobsJSONMode(mode) {
		return nil, false
	}
	if len(raw) == 0 || len(raw) > wave2dJobsMaxJSONBytes {
		return nil, false
	}
	trimmed := strings.TrimSpace(string(raw))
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
	case "usajobs_json":
		doc, handled = wave2dJobsFormatUSAJOBSJSON(parsed, origURL)
	case "paycom_json":
		doc, handled = wave2dJobsFormatPaycomJSON(parsed, origURL)
	case "adp_wfn_json":
		doc, handled = wave2dJobsFormatADPWfnJSON(parsed, origURL)
	case "eightfold_job_json":
		doc, handled = wave2dJobsFormatEightfoldJobJSON(parsed, params, origURL)
	case "eightfold_board_json":
		doc, handled = wave2dJobsFormatEightfoldBoardJSON(parsed, params, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave2dJobsFinalizeDoc(doc), true
}

// FormatWave2dJobsJSONMode formats a Category S JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dJobsJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dJobsJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2dJobsHTMLMode reports whether mode is handled by Category S US Jobs HTML extractors (#163-#168).
func IsWave2dJobsHTMLMode(mode string) bool {
	switch mode {
	case "usajobs_html",
		"midmarket_career_html",
		"hourly_smb_ats_html",
		"enterprise_ats_full_html",
		"tech_job_boards_jsonld_html",
		"state_workforce_boards_html":
		return true
	default:
		return false
	}
}

// Wave2dJobsRunHTML executes a Category S HTML extractor and returns a DeclarativePostFetchResult.
func Wave2dJobsRunHTML(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2dJobsHTMLMode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > wave2dJobsMaxHTMLBytes*4 {
		rawHTML = rawHTML[:wave2dJobsMaxHTMLBytes*4]
	}
	if wave2dJobsHasNegativeShell(rawHTML, baseURL) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2dJobsDefaultExtractorID(mode)
	}
	var res *DeclarativePostFetchResult
	switch mode {
	case "usajobs_html":
		res = wave2dJobsExtractUSAJOBSHTML(rawHTML, baseURL, extractorID)
	case "midmarket_career_html":
		res = wave2dJobsExtractMidmarketHTML(rawHTML, baseURL, extractorID)
	case "hourly_smb_ats_html":
		res = wave2dJobsExtractHourlySMBHTML(rawHTML, baseURL, extractorID)
	case "enterprise_ats_full_html":
		res = wave2dJobsExtractEnterpriseATSHTML(rawHTML, baseURL, extractorID)
	case "tech_job_boards_jsonld_html":
		res = wave2dJobsExtractTechBoardsJSONLDHTML(rawHTML, baseURL, extractorID)
	case "state_workforce_boards_html":
		res = wave2dJobsExtractStateWorkforceHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if res.Title != "" && wave2dJobsIsGenericHeading(res.Title) {
		res.Title = ""
	}
	return res
}

// RunWave2dJobsHTMLMode executes a Category S HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2dJobsHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := Wave2dJobsRunHTML(mode, rawHTML, baseURL, wave2dJobsDefaultExtractorID(mode))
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

func wave2dJobsDefaultExtractorID(mode string) string {
	switch mode {
	case "usajobs_html":
		return "usajobs"
	case "midmarket_career_html":
		return "midmarket-career-portals"
	case "hourly_smb_ats_html":
		return "hourly-smb-ats"
	case "enterprise_ats_full_html":
		return "enterprise-ats-full"
	case "tech_job_boards_jsonld_html":
		return "tech-job-boards-jsonld"
	case "state_workforce_boards_html":
		return "state-workforce-boards"
	default:
		return ""
	}
}

// ── Shared Helpers (Rules 4, 5, 6, 8) ───────────────────────────────────────────────────────────

func wave2dJobsIsGenericHeading(raw string) bool {
	clean := strings.TrimSpace(stripTagsInlineLinear(raw))
	if clean == "" {
		return true
	}
	return wave2dJobsRxGenericHead.MatchString(clean)
}

func wave2dJobsCleanJobTitle(raw string) string {
	clean := strings.TrimSpace(SanitizeSchemaPlainField(stripTagsInlineLinear(raw), 240))
	if clean == "" {
		return ""
	}
	if stripped := strings.TrimSpace(wave2dJobsRxJobDetailsSfx.ReplaceAllString(clean, "")); stripped != "" && stripped != clean {
		clean = stripped
	}
	if wave2dJobsIsGenericHeading(clean) {
		return ""
	}
	return clean
}

func wave2dJobsCleanPageTitle(rawTitle string) string {
	clean := strings.TrimSpace(SanitizeSchemaPlainField(stripTagsInlineLinear(rawTitle), 260))
	if clean == "" || wave2dJobsIsGenericHeading(clean) {
		return ""
	}
	if stripped := strings.TrimSpace(wave2dJobsRxJobDetailsSfx.ReplaceAllString(clean, "")); stripped != "" && stripped != clean {
		if !wave2dJobsIsGenericHeading(stripped) {
			return stripped
		}
		return ""
	}
	parts := wave2dJobsRxTitleSep.Split(clean, 6)
	for _, p := range parts {
		cand := strings.TrimSpace(p)
		if cand == "" || wave2dJobsIsGenericHeading(cand) {
			continue
		}
		if strings.EqualFold(cand, "State of Florida") || strings.EqualFold(cand, "State of New York") ||
			strings.EqualFold(cand, "Built In") || strings.EqualFold(cand, "Wellfound") || strings.EqualFold(cand, "Dice") {
			continue
		}
		return cand
	}
	return ""
}

func wave2dJobsPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2dJobsFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave2dJobsTitleCaseASCII(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		if len(w) > 0 && w[0] >= 'a' && w[0] <= 'z' {
			words[i] = string(w[0]-'a'+'A') + w[1:]
		}
	}
	return strings.Join(words, " ")
}

func wave2dJobsIntPtr(n int) *int {
	v := n
	return &v
}

func wave2dJobsBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2dJobsMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func wave2dJobsFirstMap(maps ...map[string]any) map[string]any {
	for _, m := range maps {
		if m != nil {
			return m
		}
	}
	return nil
}

func wave2dJobsExtractBalancedJSObjectAfterMarker(src, marker string) map[string]any {
	idx := strings.Index(src, marker)
	if idx < 0 {
		return nil
	}
	pos := idx + len(marker)
	for pos < len(src) && (src[pos] == ' ' || src[pos] == '\t' || src[pos] == '\r' || src[pos] == '\n') {
		pos++
	}
	if pos >= len(src) || (src[pos] != '=' && src[pos] != ':') {
		return nil
	}
	pos++
	for pos < len(src) && (src[pos] == ' ' || src[pos] == '\t' || src[pos] == '\r' || src[pos] == '\n') {
		pos++
	}
	if pos >= len(src) || src[pos] != '{' {
		return nil
	}
	depth := 0
	inStr := false
	esc := false
	endCap := pos + 250_000
	if endCap > len(src) {
		endCap = len(src)
	}
	for i := pos; i < endCap; i++ {
		ch := src[i]
		if inStr {
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				parsed, ok := decodeJSONWithNumbers([]byte(src[pos : i+1]))
				if ok {
					return wave2dJobsMap(parsed)
				}
				return nil
			}
		}
	}
	return nil
}

func wave2dJobsSlice(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return nil
}

func wave2dJobsIntFromAny(v any) (int, bool) {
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

func wave2dJobsNormalizeDate(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if m := wave2dJobsRxISODate.FindStringSubmatch(s); len(m) == 2 {
		return m[1]
	}
	if m := wave2dJobsRxSlashDate.FindStringSubmatch(s); len(m) == 4 {
		mo, _ := strconv.Atoi(m[1])
		dy, _ := strconv.Atoi(m[2])
		yr, _ := strconv.Atoi(m[3])
		if yr >= 1900 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			return fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
		}
	}
	if len(s) <= 40 {
		for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "Jan 2, 2006", "January 2, 2006"} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.Format("2006-01-02")
			}
		}
	}
	return ""
}

// wave2dJobsInt64FromAny is wave2dJobsIntFromAny for values that may exceed 32 bits (Unix seconds past 2038, and
// millisecond timestamps), so they neither overflow constants nor wrap on the 32-bit arm and mipsle release builds.
func wave2dJobsInt64FromAny(v any) (int64, bool) {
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
	case int:
		return int64(tv), true
	case int64:
		return tv, true
	case string:
		if i, err := strconv.ParseInt(strings.TrimSpace(tv), 10, 64); err == nil {
			return i, true
		}
	}
	return 0, false
}

func wave2dJobsNormalizeTimestampUnix(v any) string {
	sec, ok := wave2dJobsInt64FromAny(v)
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

func wave2dJobsEscapeMDCell(s string) string {
	clean := SanitizeSchemaPlainField(s, 180)
	clean = strings.ReplaceAll(clean, "|", "\\|")
	clean = strings.ReplaceAll(clean, "\n", " ")
	clean = strings.ReplaceAll(clean, "\r", " ")
	return strings.TrimSpace(clean)
}

func wave2dJobsSafeURL(raw, baseURL string) string {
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

func wave2dJobsRichText(rawHTMLOrText string, baseURL string, maxChars int) string {
	trimmed := strings.TrimSpace(rawHTMLOrText)
	if trimmed == "" {
		return ""
	}
	if wave2dJobsRxHTMLTagProbe.MatchString(trimmed) {
		ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+trimmed+"</body></html>", FullExtractOptions{
			BaseURL:         baseURL,
			OnlyMainContent: false,
			IncludeImages:   false,
			IsFragment:      true,
		})
		md := strings.TrimSpace(SanitizeScrapedMarkdown(ext.Markdown))
		if md != "" {
			return sliceRunesMax(md, maxChars)
		}
	}
	return SanitizeSchemaPlainField(stripTagsInlineLinear(trimmed), maxChars)
}

func wave2dJobsFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave2dJobsMaxRecords {
		if doc.Total == nil {
			doc.Total = wave2dJobsIntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave2dJobsMaxRecords]
		doc.Returned = wave2dJobsIntPtr(len(doc.Records))
		doc.Truncated = wave2dJobsBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return doc
}

func wave2dJobsDedupLinks(links []string, limit int) []string {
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

func wave2dJobsHasNegativeShell(rawHTML, baseURL string) bool {
	uLow := strings.ToLower(strings.TrimSpace(baseURL))
	if uLow != "" {
		if strings.Contains(uLow, "/404") ||
			strings.Contains(uLow, "/not-found") ||
			strings.Contains(uLow, "/notfound") ||
			strings.Contains(uLow, "/error") ||
			strings.Contains(uLow, "/maintenance") ||
			strings.Contains(uLow, "/notset.php") ||
			strings.Contains(uLow, "disabled=1") ||
			strings.Contains(uLow, "/v4/ats/web.php/jobs") ||
			strings.Contains(uLow, "recruitingbypaycor.com") ||
			strings.Contains(uLow, "app.clearcompany.com") ||
			strings.Contains(uLow, "governmentjobs.com") ||
			strings.Contains(uLow, "workintexas.com") ||
			strings.Contains(uLow, "/users/sign_in") ||
			strings.Contains(uLow, "/cdn-cgi/") {
			return true
		}
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	low := asciiLowerExtractString(probe)
	// Reject WAF / Cloudflare Turnstile / challenge pages immediately.
	if strings.Contains(low, "turnstileload") ||
		strings.Contains(low, "cf-turnstile") ||
		strings.Contains(low, "challenges.cloudflare.com/turnstile") ||
		strings.Contains(low, "cf-browser-verification") ||
		strings.Contains(low, "_cf_chl_opt") ||
		strings.Contains(low, "enable javascript and cookies to continue") ||
		strings.Contains(low, "checking your browser before accessing") {
		return true
	}
	// Reject Paycom / ApplicantPro / state board soft-404 messages.
	if strings.Contains(low, "job board does not exist") ||
		strings.Contains(low, "job board is unavailable") ||
		strings.Contains(low, "job board is currently disabled") ||
		strings.Contains(low, "vacancy not found") ||
		strings.Contains(low, "invalid vacancy id") ||
		strings.Contains(low, "this vacancy is no longer available") ||
		strings.Contains(low, "the requested vacancy could not be found") {
		return true
	}

	doc := ParseHTMLDoc(probe, 65536)
	if doc != nil {
		for _, t := range doc.Select("title", 4) {
			txt := strings.TrimSpace(SanitizeSchemaPlainField(t.Text(), 220))
			if txt != "" && (wave2dJobsRxNotFoundTitle.MatchString(txt) || wave2dJobsRxMaintTitle.MatchString(txt) || wave2dJobsRxErrorTitle.MatchString(txt)) {
				return true
			}
		}
		for _, h := range doc.Select("h1", 4) {
			txt := strings.TrimSpace(SanitizeSchemaPlainField(h.Text(), 220))
			if txt != "" && (wave2dJobsRxNotFoundTitle.MatchString(txt) || wave2dJobsRxMaintTitle.MatchString(txt) || wave2dJobsRxErrorTitle.MatchString(txt)) {
				return true
			}
		}
	}
	return false
}

func wave2dJobsIsEmptySPAShell(rawHTML string, doc *HTMLDoc) bool {
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	if wave2dContainsASCIIFold(probe, "jobposting") {
		return false
	}
	hasSPAContainer := wave2dContainsASCIIFold(probe, `id="root"`) ||
		wave2dContainsASCIIFold(probe, `id="app"`) ||
		wave2dContainsASCIIFold(probe, `id="__next"`) ||
		wave2dContainsASCIIFold(probe, `portal-sprawl-loader`)
	if !hasSPAContainer || doc == nil {
		return false
	}
	if len(rawHTML) > len(probe) && wave2dJobsRxJobPostingTok.MatchString(rawHTML) {
		return false
	}
	bodyTxt := ""
	if b := doc.First("body"); b != nil {
		bodyTxt = strings.TrimSpace(SanitizeSchemaPlainField(b.Text(), 400))
	}
	// Empty SPA shell has negligible visible body text (or only "loading" / "enable javascript").
	if len(bodyTxt) < 60 {
		return true
	}
	lowBody := strings.ToLower(bodyTxt)
	if strings.Contains(lowBody, "please enable javascript") && len(bodyTxt) < 160 {
		return true
	}
	return false
}

// ── Entity-Aware JSON-LD Scanner (`application/ld+json` and `application/ld&#x2B;json`) ────────

func wave2dJobsIsJSONLDScriptAttr(attrStr string) bool {
	if attrStr == "" {
		return false
	}
	if IsJSONLDScriptAttr(attrStr) {
		return true
	}
	// Support HTML entity-encoded `+` such as `application/ld&#x2B;json` and `application/ld&#43;json`
	// (observed live on builtin.com/job/...).
	if strings.IndexByte(attrStr, '&') < 0 {
		return false
	}
	decoded := stdhtml.UnescapeString(attrStr)
	return decoded != attrStr && IsJSONLDScriptAttr(decoded)
}

func wave2dJobsExtractJSONLDObjects(rawHTML string, maxEntities int) []map[string]any {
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
		open, ok := findOpenTagLinearDeclHTML(src, "script", wave2dJobsIsJSONLDScriptAttr, pos)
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
		if raw == "" || len(raw) > 2*1024*1024 || !wave2dJobsRxJobPostingTok.MatchString(raw) {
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

func wave2dJobsExtractJobPostingLDs(rawHTML string) []map[string]any {
	all := wave2dJobsExtractJSONLDObjects(rawHTML, 60)
	var postings []map[string]any
	for _, obj := range all {
		if strings.Contains(strings.ToLower(jsonLDTypeStringDeclHTML(obj)), "jobposting") {
			postings = append(postings, obj)
		}
	}
	return postings
}

type wave2dJobPostingNorm struct {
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

func wave2dJobsNormalizeJobPostingLD(obj map[string]any, baseURL string) (wave2dJobPostingNorm, bool) {
	var out wave2dJobPostingNorm
	if obj == nil {
		return out, false
	}
	out.Title = wave2dJobsCleanJobTitle(wave2dJobsPlain(caseInsensitiveFieldM4(obj, "title"), 220))
	if out.Title == "" {
		out.Title = wave2dJobsCleanJobTitle(wave2dJobsPlain(caseInsensitiveFieldM4(obj, "name"), 220))
	}
	if out.Title == "" {
		return out, false
	}
	switch org := caseInsensitiveFieldM4(obj, "hiringOrganization").(type) {
	case string:
		cand := wave2dJobsPlain(org, 140)
		if !wave2dJobsIsGenericHeading(cand) {
			out.Company = cand
		}
	case map[string]any:
		cand := wave2dJobsPlain(caseInsensitiveFieldM4(org, "name"), 140)
		if !wave2dJobsIsGenericHeading(cand) {
			out.Company = cand
		}
	}
	if strings.EqualFold(wave2dJobsPlain(caseInsensitiveFieldM4(obj, "jobLocationType"), 40), "TELECOMMUTE") {
		out.Remote = true
	}
	rawLocVal := caseInsensitiveFieldM4(obj, "jobLocation")
	var rawLocs []any
	if arr := wave2dJobsSlice(rawLocVal); len(arr) > 0 {
		rawLocs = arr
	} else if rawLocVal != nil {
		rawLocs = []any{rawLocVal}
	}
	seenLoc := make(map[string]bool)
	for _, rl := range rawLocs {
		switch lv := rl.(type) {
		case string:
			c := wave2dJobsPlain(lv, 120)
			if c != "" && !seenLoc[c] {
				seenLoc[c] = true
				out.Locations = append(out.Locations, c)
			}
		case map[string]any:
			addr := lv
			if sub := wave2dJobsMap(caseInsensitiveFieldM4(lv, "address")); sub != nil {
				addr = sub
			}
			var parts []string
			for _, k := range []string{"addressLocality", "addressRegion", "addressCountry"} {
				if p := wave2dJobsPlain(caseInsensitiveFieldM4(addr, k), 60); p != "" {
					parts = append(parts, p)
				}
			}
			locStr := strings.Join(parts, ", ")
			if locStr == "" {
				locStr = wave2dJobsPlain(caseInsensitiveFieldM4(lv, "name"), 120)
			}
			if locStr != "" && !seenLoc[locStr] {
				seenLoc[locStr] = true
				out.Locations = append(out.Locations, locStr)
			}
		}
	}
	if sal := wave2dJobsFormatBaseSalary(caseInsensitiveFieldM4(obj, "baseSalary")); sal != "" {
		out.Salary = sal
	}
	switch et := caseInsensitiveFieldM4(obj, "employmentType").(type) {
	case string:
		out.EmploymentType = wave2dJobsPlain(et, 80)
	case []any:
		var ets []string
		for _, item := range et {
			if s := wave2dJobsPlain(item, 40); s != "" {
				ets = append(ets, s)
			}
		}
		out.EmploymentType = strings.Join(ets, ", ")
	}
	out.DatePosted = wave2dJobsNormalizeDate(wave2dJobsPlain(caseInsensitiveFieldM4(obj, "datePosted"), 40))
	out.ValidThrough = wave2dJobsNormalizeDate(wave2dJobsPlain(caseInsensitiveFieldM4(obj, "validThrough"), 40))
	out.URL = wave2dJobsSafeURL(wave2dJobsPlain(caseInsensitiveFieldM4(obj, "url"), 500), baseURL)
	if descRaw := jsonScalarToString(caseInsensitiveFieldM4(obj, "description")); descRaw != "" {
		out.Description = wave2dJobsRichText(descRaw, baseURL, 16000)
	}
	return out, true
}

func wave2dJobsFormatBaseSalary(v any) string {
	m := wave2dJobsMap(v)
	if m == nil {
		return ""
	}
	cur := wave2dJobsPlain(caseInsensitiveFieldM4(m, "currency"), 8)
	val := wave2dJobsMap(caseInsensitiveFieldM4(m, "value"))
	if val == nil {
		val = m
	}
	minV := wave2dJobsPlain(caseInsensitiveFieldM4(val, "minValue"), 24)
	maxV := wave2dJobsPlain(caseInsensitiveFieldM4(val, "maxValue"), 24)
	exactV := wave2dJobsPlain(caseInsensitiveFieldM4(val, "value"), 24)
	unit := wave2dJobsPlain(caseInsensitiveFieldM4(val, "unitText"), 20)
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

func wave2dJobsBuildPostingResult(jp wave2dJobPostingNorm, baseURL, extractorID string) *DeclarativePostFetchResult {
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
	applyLink := wave2dJobsFirstNonEmpty(jp.URL, wave2dJobsSafeURL(baseURL, baseURL))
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
		Links:         wave2dJobsDedupLinks([]string{applyLink}, 10),
		Records:       []map[string]any{rec},
		Total:         wave2dJobsIntPtr(1),
		Returned:      wave2dJobsIntPtr(1),
		Truncated:     wave2dJobsBoolPtr(false),
	}
}

func wave2dJobsBuildListingsResult(title, baseURL, extractorID string, recs []map[string]any, total int, links []string) *DeclarativePostFetchResult {
	if len(recs) == 0 {
		return nil
	}
	if total < len(recs) {
		total = len(recs)
	}
	truncated := len(recs) > wave2dJobsMaxRecords || total > wave2dJobsMaxRecords
	if len(recs) > wave2dJobsMaxRecords {
		recs = recs[:wave2dJobsMaxRecords]
	}
	cleanTitle := wave2dJobsCleanJobTitle(title)
	if cleanTitle == "" {
		cleanTitle = "Open Positions"
	}
	var lines []string
	lines = append(lines, "# "+cleanTitle, "")
	lines = append(lines, fmt.Sprintf("Showing %d of %d open roles.", len(recs), total), "")
	lines = append(lines, "| Title | Organization | Location | Posted |", "| --- | --- | --- | --- |")
	for _, r := range recs {
		t := wave2dJobsEscapeMDCell(wave2dJobsPlain(r["title"], 140))
		u := wave2dJobsSafeURL(wave2dJobsPlain(r["url"], 500), baseURL)
		titleCell := t
		if u != "" {
			titleCell = "[" + t + "](" + u + ")"
			links = append(links, u)
		}
		org := wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(wave2dJobsPlain(r["company"], 100)), "-")
		loc := wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(wave2dJobsPlain(r["location"], 100)), "-")
		posted := wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(wave2dJobsPlain(r["datePosted"], 32)), "-")
		lines = append(lines, fmt.Sprintf("| %s | %s | %s | %s |", titleCell, org, loc, posted))
	}
	res := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       cleanTitle,
		Markdown:    strings.Join(lines, "\n"),
		Links:       wave2dJobsDedupLinks(links, 30),
		Records:     recs,
		Total:       wave2dJobsIntPtr(total),
		Returned:    wave2dJobsIntPtr(len(recs)),
		Truncated:   wave2dJobsBoolPtr(truncated),
	}
	if truncated {
		res.NextCursor = strconv.Itoa(len(recs))
	}
	return res
}

// ── #163 USAJOBS JSON & HTML ────────────────────────────────────────────────────────────────────

func wave2dJobsFormatUSAJOBSJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	root := wave2dJobsMap(parsed)
	if root == nil {
		return nil, false
	}
	// Reject RFC 9110 application/problem+json or error envelopes.
	if _, hasErr := root["error"]; hasErr {
		return nil, false
	}
	if _, hasErrs := root["Errors"]; hasErrs {
		return nil, false
	}
	if statusCode, hasSt := wave2dJobsIntFromAny(root["status"]); hasSt && statusCode >= 400 {
		return nil, false
	}

	// Support /api/codelist/* responses.
	if clArr := wave2dJobsSlice(root["CodeList"]); len(clArr) > 0 {
		cl0 := wave2dJobsMap(clArr[0])
		if cl0 == nil {
			return nil, false
		}
		vals := wave2dJobsSlice(cl0["ValidValue"])
		if len(vals) == 0 {
			return nil, false
		}
		total := len(vals)
		limit := total
		if limit > wave2dJobsMaxRecords {
			limit = wave2dJobsMaxRecords
		}
		recs := make([]map[string]any, 0, limit)
		var lines []string
		lines = append(lines, "# USAJOBS Codelist", "", fmt.Sprintf("Showing %d of %d codelist entries.", limit, total), "")
		lines = append(lines, "| Code | Value |", "| --- | --- |")
		for i := 0; i < limit; i++ {
			vm := wave2dJobsMap(vals[i])
			if vm == nil {
				continue
			}
			code := wave2dJobsPlain(vm["Code"], 40)
			val := wave2dJobsPlain(vm["Value"], 160)
			if code == "" && val == "" {
				continue
			}
			recs = append(recs, map[string]any{"code": code, "value": val})
			lines = append(lines, fmt.Sprintf("| `%s` | %s |", wave2dJobsEscapeMDCell(code), wave2dJobsEscapeMDCell(val)))
		}
		if len(recs) == 0 {
			return nil, false
		}
		truncated := total > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     "USAJOBS Codelist",
			Markdown:  strings.Join(lines, "\n"),
			Records:   recs,
			Total:     wave2dJobsIntPtr(total),
			Returned:  wave2dJobsIntPtr(len(recs)),
			Truncated: wave2dJobsBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	sr := wave2dJobsMap(root["SearchResult"])
	if sr == nil {
		return nil, false
	}
	items := wave2dJobsSlice(sr["SearchResultItems"])
	if len(items) == 0 {
		return nil, false
	}
	total, okTotal := wave2dJobsIntFromAny(sr["SearchResultCountAll"])
	if !okTotal || total < len(items) {
		total = len(items)
	}
	limit := len(items)
	if limit > wave2dJobsMaxRecords {
		limit = wave2dJobsMaxRecords
	}

	recs := make([]map[string]any, 0, limit)
	var links []string
	var lines []string
	lines = append(lines, fmt.Sprintf("# USAJOBS Search Results (%d total)", total), "")
	lines = append(lines, "| Position | Agency | Location | Pay | Closes |", "| --- | --- | --- | --- | --- |")

	for i := 0; i < limit; i++ {
		item := wave2dJobsMap(items[i])
		if item == nil {
			continue
		}
		desc := wave2dJobsMap(item["MatchedObjectDescriptor"])
		if desc == nil {
			continue
		}
		title := wave2dJobsCleanJobTitle(wave2dJobsPlain(desc["PositionTitle"], 180))
		if title == "" {
			continue
		}
		id := wave2dJobsPlain(item["MatchedObjectId"], 40)
		org := wave2dJobsFirstNonEmpty(wave2dJobsPlain(desc["OrganizationName"], 120), wave2dJobsPlain(desc["DepartmentName"], 120))
		loc := wave2dJobsPlain(desc["PositionLocationDisplay"], 120)
		posURL := wave2dJobsSafeURL(wave2dJobsPlain(desc["PositionURI"], 400), origURL)
		if posURL != "" {
			links = append(links, posURL)
		}
		pay := ""
		if remArr := wave2dJobsSlice(desc["PositionRemuneration"]); len(remArr) > 0 {
			if rm := wave2dJobsMap(remArr[0]); rm != nil {
				minR := wave2dJobsPlain(rm["MinimumRange"], 24)
				maxR := wave2dJobsPlain(rm["MaximumRange"], 24)
				rate := wave2dJobsPlain(rm["RateIntervalCode"], 24)
				if minR != "" && maxR != "" {
					pay = "$" + minR + " - $" + maxR
				} else if minR != "" {
					pay = "$" + minR
				}
				if pay != "" && rate != "" {
					pay += " (" + rate + ")"
				}
			}
		}
		posted := wave2dJobsNormalizeDate(wave2dJobsPlain(desc["PublicationStartDate"], 40))
		closes := wave2dJobsNormalizeDate(wave2dJobsPlain(desc["ApplicationCloseDate"], 40))
		summary := ""
		if ua := wave2dJobsMap(desc["UserArea"]); ua != nil {
			if det := wave2dJobsMap(ua["Details"]); det != nil {
				summary = wave2dJobsPlain(det["JobSummary"], 280)
			}
		}

		rec := map[string]any{
			"title": title,
		}
		if id != "" {
			rec["id"] = id
		}
		if org != "" {
			rec["organization"] = org
		}
		if loc != "" {
			rec["location"] = loc
		}
		if pay != "" {
			rec["salary"] = pay
		}
		if posted != "" {
			rec["datePosted"] = posted
		}
		if closes != "" {
			rec["validThrough"] = closes
		}
		if posURL != "" {
			rec["url"] = posURL
		}
		if summary != "" {
			rec["summary"] = summary
		}
		recs = append(recs, rec)

		titleCell := wave2dJobsEscapeMDCell(title)
		if posURL != "" {
			titleCell = "[" + titleCell + "](" + posURL + ")"
		}
		lines = append(lines, fmt.Sprintf("| %s | %s | %s | %s | %s |",
			titleCell,
			wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(org), "-"),
			wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(loc), "-"),
			wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(pay), "-"),
			wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(closes), "-"),
		))
	}
	if len(recs) == 0 {
		return nil, false
	}
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     fmt.Sprintf("USAJOBS Search Results (%d total)", total),
		Markdown:  strings.Join(lines, "\n"),
		Links:     wave2dJobsDedupLinks(links, 30),
		Records:   recs,
		Total:     wave2dJobsIntPtr(total),
		Returned:  wave2dJobsIntPtr(len(recs)),
		Truncated: wave2dJobsBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2dJobsExtractUSAJOBSHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if postings := wave2dJobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if jp, ok := wave2dJobsNormalizeJobPostingLD(postings[0], baseURL); ok {
			return wave2dJobsBuildPostingResult(jp, baseURL, extractorID)
		}
	}
	doc := ParseHTMLDoc(rawHTML, wave2dJobsMaxHTMLBytes)
	if doc == nil || wave2dJobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}
	// Structured USAJOBS HTML job view (#job-title / .usajobs-joa-banner__title) or search cards.
	var recs []map[string]any
	var links []string
	for _, card := range doc.Select(".usajobs-search-result--core", 30) {
		if len(recs) >= wave2dJobsMaxRecords {
			break
		}
		tNode := card.First("a.usajobs-search-result--core__title")
		if tNode == nil {
			tNode = card.First("a")
		}
		if tNode == nil {
			continue
		}
		title := wave2dJobsCleanJobTitle(tNode.Text())
		if title == "" {
			continue
		}
		href := wave2dJobsSafeURL(tNode.AttrOrEmpty("href"), baseURL)
		agency := wave2dJobsPlain(card.Text(".usajobs-search-result--core__agency"), 120)
		loc := wave2dJobsPlain(card.Text(".usajobs-search-result--core__location"), 120)
		rec := map[string]any{"title": title}
		if agency != "" {
			rec["company"] = agency
		}
		if loc != "" {
			rec["location"] = loc
		}
		if href != "" {
			rec["url"] = href
			links = append(links, href)
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		return wave2dJobsBuildListingsResult("USAJOBS Search Results", baseURL, extractorID, recs, len(recs), links)
	}

	title := ""
	for _, sel := range []string{"h1#job-title", "h1.usajobs-joa-banner__title", "h1"} {
		for _, h := range doc.Select(sel, 5) {
			if cand := wave2dJobsCleanJobTitle(h.Text()); cand != "" {
				title = cand
				break
			}
		}
		if title != "" {
			break
		}
	}
	if title == "" {
		return nil
	}
	bodyNode := doc.First("#duties")
	if bodyNode == nil {
		bodyNode = doc.First("main")
	}
	if bodyNode == nil {
		return nil
	}
	bodyMD := wave2dJobsRichText(bodyNode.HTML(), baseURL, 16000)
	if len(bodyMD) < 40 {
		return nil
	}
	agency := wave2dJobsPlain(doc.Text(".usajobs-joa-banner__agency"), 120)
	if wave2dJobsIsGenericHeading(agency) {
		agency = ""
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Author:      agency,
		Markdown:    "# " + title + "\n\n" + bodyMD,
		Links:       wave2dJobsDedupLinks([]string{wave2dJobsSafeURL(baseURL, baseURL)}, 5),
	}
}

// ── #164 Mid-Market Career Portals (Paycom, Paycor, ADP WFN) ────────────────────────────────────

func wave2dJobsFormatPaycomJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var items []any
	total := 0
	switch tv := parsed.(type) {
	case []any:
		items = tv
		total = len(tv)
	case map[string]any:
		if _, hasErr := tv["error"]; hasErr {
			return nil, false
		}
		if msg := strings.ToLower(wave2dJobsPlain(tv["message"], 200)); strings.Contains(msg, "does not exist") || strings.Contains(msg, "unavailable") {
			return nil, false
		}
		for _, key := range []string{"jobs", "data", "results", "postings", "items"} {
			if arr := wave2dJobsSlice(tv[key]); len(arr) > 0 {
				items = arr
				break
			}
		}
		if t, ok := wave2dJobsIntFromAny(tv["total"]); ok && t >= len(items) {
			total = t
		} else {
			total = len(items)
		}
	}
	if len(items) == 0 {
		return nil, false
	}
	limit := len(items)
	if limit > wave2dJobsMaxRecords {
		limit = wave2dJobsMaxRecords
	}
	recs := make([]map[string]any, 0, limit)
	var links []string
	var lines []string
	lines = append(lines, fmt.Sprintf("# Paycom Open Positions (%d total)", total), "")
	lines = append(lines, "| Title | Department | Location | URL |", "| --- | --- | --- | --- |")
	for i := 0; i < limit; i++ {
		jm := wave2dJobsMap(items[i])
		if jm == nil {
			continue
		}
		title := wave2dJobsCleanJobTitle(wave2dJobsFirstNonEmpty(
			wave2dJobsPlain(jm["title"], 180),
			wave2dJobsPlain(jm["jobTitle"], 180),
			wave2dJobsPlain(jm["name"], 180),
		))
		if title == "" {
			continue
		}
		dept := wave2dJobsFirstNonEmpty(wave2dJobsPlain(jm["department"], 100), wave2dJobsPlain(jm["category"], 100))
		loc := wave2dJobsFirstNonEmpty(wave2dJobsPlain(jm["location"], 120), wave2dJobsPlain(jm["city"], 80))
		jURL := wave2dJobsSafeURL(wave2dJobsFirstNonEmpty(wave2dJobsPlain(jm["url"], 400), wave2dJobsPlain(jm["applyUrl"], 400)), origURL)
		if jURL != "" {
			links = append(links, jURL)
		}
		rec := map[string]any{"title": title}
		if dept != "" {
			rec["department"] = dept
		}
		if loc != "" {
			rec["location"] = loc
		}
		if jURL != "" {
			rec["url"] = jURL
		}
		recs = append(recs, rec)
		lines = append(lines, fmt.Sprintf("| %s | %s | %s | %s |",
			wave2dJobsEscapeMDCell(title),
			wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(dept), "-"),
			wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(loc), "-"),
			wave2dJobsFirstNonEmpty(jURL, "-"),
		))
	}
	if len(recs) == 0 {
		return nil, false
	}
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     fmt.Sprintf("Paycom Open Positions (%d total)", total),
		Markdown:  strings.Join(lines, "\n"),
		Links:     wave2dJobsDedupLinks(links, 30),
		Records:   recs,
		Total:     wave2dJobsIntPtr(total),
		Returned:  wave2dJobsIntPtr(len(recs)),
		Truncated: wave2dJobsBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2dJobsFormatADPWfnJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	root := wave2dJobsMap(parsed)
	if root == nil {
		return nil, false
	}
	if _, hasErr := root["error"]; hasErr {
		return nil, false
	}
	if confirm := wave2dJobsMap(root["confirmMessage"]); confirm != nil {
		if wave2dJobsPlain(confirm["messageTypeCode"], 20) == "ERROR" {
			return nil, false
		}
	}
	items := wave2dJobsSlice(root["jobRequisitions"])
	if len(items) == 0 {
		return nil, false
	}
	total := len(items)
	if meta := wave2dJobsMap(root["meta"]); meta != nil {
		if t, ok := wave2dJobsIntFromAny(meta["totalNumber"]); ok && t >= len(items) {
			total = t
		}
	}
	limit := len(items)
	if limit > wave2dJobsMaxRecords {
		limit = wave2dJobsMaxRecords
	}
	recs := make([]map[string]any, 0, limit)
	var links []string
	var lines []string
	lines = append(lines, fmt.Sprintf("# ADP Workforce Now Requisitions (%d total)", total), "")
	lines = append(lines, "| Requisition | ID | Location | Type | Posted |", "| --- | --- | --- | --- | --- |")
	for i := 0; i < limit; i++ {
		jm := wave2dJobsMap(items[i])
		if jm == nil {
			continue
		}
		title := wave2dJobsCleanJobTitle(wave2dJobsPlain(jm["requisitionTitle"], 180))
		if title == "" {
			continue
		}
		reqID := wave2dJobsFirstNonEmpty(wave2dJobsPlain(jm["clientRequisitionID"], 60), wave2dJobsPlain(jm["itemID"], 60))
		posted := wave2dJobsNormalizeDate(wave2dJobsPlain(jm["postDate"], 40))
		workType := ""
		if wtc := wave2dJobsMap(jm["workLevelCode"]); wtc != nil {
			workType = wave2dJobsPlain(wtc["shortName"], 60)
		}
		loc := ""
		if locs := wave2dJobsSlice(jm["requisitionLocations"]); len(locs) > 0 {
			if l0 := wave2dJobsMap(locs[0]); l0 != nil {
				if addr := wave2dJobsMap(l0["address"]); addr != nil {
					var lp []string
					if c := wave2dJobsPlain(addr["cityName"], 60); c != "" {
						lp = append(lp, c)
					}
					if s := wave2dJobsMap(addr["countrySubdivisionLevel1"]); s != nil {
						if sc := wave2dJobsPlain(s["codeValue"], 20); sc != "" {
							lp = append(lp, sc)
						}
					}
					loc = strings.Join(lp, ", ")
				}
				if loc == "" {
					if nameCode := wave2dJobsMap(l0["nameCode"]); nameCode != nil {
						loc = wave2dJobsPlain(nameCode["shortName"], 100)
					}
				}
			}
		}
		rec := map[string]any{"title": title}
		if reqID != "" {
			rec["id"] = reqID
		}
		if loc != "" {
			rec["location"] = loc
		}
		if workType != "" {
			rec["employmentType"] = workType
		}
		if posted != "" {
			rec["datePosted"] = posted
		}
		if u := wave2dJobsSafeURL(origURL, origURL); u != "" {
			links = append(links, u)
		}
		recs = append(recs, rec)
		lines = append(lines, fmt.Sprintf("| %s | %s | %s | %s | %s |",
			wave2dJobsEscapeMDCell(title),
			wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(reqID), "-"),
			wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(loc), "-"),
			wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(workType), "-"),
			wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(posted), "-"),
		))
	}
	if len(recs) == 0 {
		return nil, false
	}
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     fmt.Sprintf("ADP Workforce Now Requisitions (%d total)", total),
		Markdown:  strings.Join(lines, "\n"),
		Links:     wave2dJobsDedupLinks(links, 30),
		Records:   recs,
		Total:     wave2dJobsIntPtr(total),
		Returned:  wave2dJobsIntPtr(len(recs)),
		Truncated: wave2dJobsBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2dJobsExtractMidmarketHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dJobsMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	if postings := wave2dJobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if len(postings) == 1 {
			if jp, ok := wave2dJobsNormalizeJobPostingLD(postings[0], baseURL); ok {
				return wave2dJobsBuildPostingResult(jp, baseURL, extractorID)
			}
		}
		var recs []map[string]any
		var links []string
		for _, p := range postings {
			if len(recs) >= wave2dJobsMaxRecords {
				break
			}
			if jp, ok := wave2dJobsNormalizeJobPostingLD(p, baseURL); ok {
				rec := map[string]any{"title": jp.Title}
				if jp.Company != "" {
					rec["company"] = jp.Company
				}
				if len(jp.Locations) > 0 {
					rec["location"] = strings.Join(jp.Locations, "; ")
				}
				if jp.DatePosted != "" {
					rec["datePosted"] = jp.DatePosted
				}
				if jp.URL != "" {
					rec["url"] = jp.URL
					links = append(links, jp.URL)
				}
				recs = append(recs, rec)
			}
		}
		if len(recs) > 0 {
			return wave2dJobsBuildListingsResult(wave2dJobsCleanPageTitle(doc.Text("title")), baseURL, extractorID, recs, len(postings), links)
		}
	}

	// Paycom embedded `configsFromHost` / Sprawl SSR cards.
	if cfg := wave2dJobsFirstMap(
		extractBalancedJSONAfterKeyLinearDeclHTML(rawHTML, "configsFromHost"),
		wave2dJobsExtractBalancedJSObjectAfterMarker(rawHTML, "configsFromHost"),
	); cfg != nil {
		if jobs := wave2dJobsSlice(cfg["jobs"]); len(jobs) > 0 {
			if d, ok := wave2dJobsFormatPaycomJSON(map[string]any{"jobs": jobs}, baseURL); ok {
				return &DeclarativePostFetchResult{
					ExtractorID: extractorID,
					Title:       d.Title,
					Markdown:    d.Markdown,
					Links:       d.Links,
					Records:     d.Records,
					Total:       d.Total,
					Returned:    d.Returned,
					Truncated:   d.Truncated,
					NextCursor:  d.NextCursor,
				}
			}
		}
	}

	if wave2dJobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}

	// Generic structured job cards (Paycom / ADP / Paycor HTML).
	var recs []map[string]any
	var links []string
	for _, a := range doc.Select("a[href]", 120) {
		if len(recs) >= wave2dJobsMaxRecords {
			break
		}
		href := strings.TrimSpace(a.AttrOrEmpty("href"))
		lowHref := strings.ToLower(href)
		if !strings.Contains(lowHref, "job") && !strings.Contains(lowHref, "requisition") && !strings.Contains(lowHref, "career") && !strings.Contains(lowHref, "position") {
			continue
		}
		t := wave2dJobsCleanJobTitle(a.Text())
		if t == "" {
			continue
		}
		absURL := wave2dJobsSafeURL(href, baseURL)
		rec := map[string]any{"title": t}
		if absURL != "" {
			rec["url"] = absURL
			links = append(links, absURL)
		}
		recs = append(recs, rec)
	}
	if len(recs) >= 2 {
		pageTitle := wave2dJobsFirstNonEmpty(
			wave2dJobsCleanPageTitle(doc.AttrOf(`meta[property="og:title"]`, "content")),
			wave2dJobsCleanPageTitle(doc.Text("title")),
			wave2dJobsCleanJobTitle(doc.AttrOf(`meta[property="og:site_name"]`, "content")),
		)
		return wave2dJobsBuildListingsResult(pageTitle, baseURL, extractorID, recs, len(recs), links)
	}

	// Single-job HTML fallback (only when an explicit non-generic job heading + substantive description exist).
	title := ""
	for _, sel := range []string{"h1.job-title", "h1[itemprop=title]", "h1", "h2.job-title"} {
		for _, h := range doc.Select(sel, 5) {
			if cand := wave2dJobsCleanJobTitle(h.Text()); cand != "" {
				title = cand
				break
			}
		}
		if title != "" {
			break
		}
	}
	if title == "" {
		return nil
	}
	bodyNode := doc.First("[itemprop=description]")
	if bodyNode == nil {
		bodyNode = doc.First(".job-description")
	}
	if bodyNode == nil {
		bodyNode = doc.First("main")
	}
	if bodyNode == nil {
		return nil
	}
	bodyMD := wave2dJobsRichText(bodyNode.HTML(), baseURL, 16000)
	if len(bodyMD) < 50 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + title + "\n\n" + bodyMD,
		Links:       wave2dJobsDedupLinks([]string{wave2dJobsSafeURL(baseURL, baseURL)}, 5),
	}
}

// ── #165 Hourly & SMB ATS (Hireology, ApplicantPro, Harri, Fountain, ClearCompany, Workstream) ─

func wave2dJobsExtractHourlySMBHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if postings := wave2dJobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if len(postings) == 1 {
			if jp, ok := wave2dJobsNormalizeJobPostingLD(postings[0], baseURL); ok {
				return wave2dJobsBuildPostingResult(jp, baseURL, extractorID)
			}
		}
		var recs []map[string]any
		var links []string
		for _, p := range postings {
			if len(recs) >= wave2dJobsMaxRecords {
				break
			}
			if jp, ok := wave2dJobsNormalizeJobPostingLD(p, baseURL); ok {
				rec := map[string]any{"title": jp.Title}
				if jp.Company != "" {
					rec["company"] = jp.Company
				}
				if len(jp.Locations) > 0 {
					rec["location"] = strings.Join(jp.Locations, "; ")
				}
				if jp.URL != "" {
					rec["url"] = jp.URL
					links = append(links, jp.URL)
				}
				recs = append(recs, rec)
			}
		}
		if len(recs) > 0 {
			headDoc := ParseHTMLDoc(rawHTML, 65536)
			pageTitle := ""
			if headDoc != nil {
				pageTitle = wave2dJobsCleanPageTitle(headDoc.Text("title"))
			}
			return wave2dJobsBuildListingsResult(pageTitle, baseURL, extractorID, recs, len(postings), links)
		}
	}

	doc := ParseHTMLDoc(rawHTML, wave2dJobsMaxHTMLBytes)
	if doc == nil {
		return nil
	}

	// Hireology / Workstream Next.js __NEXT_DATA__ job lists or single job.
	if nextNode := doc.First("script#__NEXT_DATA__"); nextNode != nil {
		if parsed, ok := decodeJSONWithNumbers([]byte(strings.TrimSpace(nextNode.Text()))); ok {
			if m := wave2dJobsMap(parsed); m != nil {
				if props := wave2dJobsMap(m["props"]); props != nil {
					if pp := wave2dJobsMap(props["pageProps"]); pp != nil {
						if job := wave2dJobsMap(pp["job"]); job != nil {
							if title := wave2dJobsCleanJobTitle(wave2dJobsFirstNonEmpty(wave2dJobsPlain(job["title"], 180), wave2dJobsPlain(job["name"], 180))); title != "" {
								jp := wave2dJobPostingNorm{
									Title:       title,
									Company:     wave2dJobsPlain(job["companyName"], 120),
									Description: wave2dJobsRichText(jsonScalarToString(job["description"]), baseURL, 16000),
								}
								if loc := wave2dJobsPlain(job["location"], 120); loc != "" {
									jp.Locations = []string{loc}
								}
								return wave2dJobsBuildPostingResult(jp, baseURL, extractorID)
							}
						}
						if jobs := wave2dJobsSlice(pp["jobs"]); len(jobs) > 0 {
							var recs []map[string]any
							var links []string
							for i := 0; i < len(jobs) && len(recs) < wave2dJobsMaxRecords; i++ {
								jm := wave2dJobsMap(jobs[i])
								if jm == nil {
									continue
								}
								t := wave2dJobsCleanJobTitle(wave2dJobsFirstNonEmpty(wave2dJobsPlain(jm["title"], 180), wave2dJobsPlain(jm["name"], 180)))
								if t == "" {
									continue
								}
								rec := map[string]any{"title": t}
								if loc := wave2dJobsPlain(jm["location"], 120); loc != "" {
									rec["location"] = loc
								}
								if u := wave2dJobsSafeURL(wave2dJobsPlain(jm["url"], 400), baseURL); u != "" {
									rec["url"] = u
									links = append(links, u)
								}
								recs = append(recs, rec)
							}
							if len(recs) > 0 {
								return wave2dJobsBuildListingsResult(wave2dJobsCleanPageTitle(doc.Text("title")), baseURL, extractorID, recs, len(jobs), links)
							}
						}
					}
				}
			}
		}
	}

	if wave2dJobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}

	// Structured HTML fallback (Harri, Fountain /apply/, ApplicantPro, ClearCompany, Workstream).
	title := ""
	for _, sel := range []string{"h1.job-title", "h1[itemprop=title]", ".job-header h1", "h1", "h2.job-title"} {
		for _, h := range doc.Select(sel, 5) {
			if cand := wave2dJobsCleanJobTitle(h.Text()); cand != "" {
				title = cand
				break
			}
		}
		if title != "" {
			break
		}
	}
	if title == "" {
		title = wave2dJobsCleanPageTitle(doc.AttrOf(`meta[property="og:title"]`, "content"))
	}
	if title == "" {
		title = wave2dJobsCleanPageTitle(doc.Text("title"))
	}
	if title == "" {
		return nil
	}
	var bodyMD string
	for _, sel := range []string{"[itemprop=description]", ".job-description", ".description", "main", "article", "section"} {
		if n := doc.First(sel); n != nil {
			cand := wave2dJobsRichText(n.HTML(), baseURL, 16000)
			if len(cand) >= 40 {
				bodyMD = cand
				break
			}
		}
	}
	if bodyMD == "" {
		if desc := wave2dJobsPlain(doc.AttrOf(`meta[name="description"]`, "content"), 600); len(desc) >= 25 {
			bodyMD = desc
		}
	}
	if bodyMD == "" {
		return nil
	}
	company := wave2dJobsCleanJobTitle(doc.AttrOf(`meta[property="og:site_name"]`, "content"))
	md := "# " + title
	if company != "" {
		md += "\n\n- **Company**: " + company
	}
	md += "\n\n" + bodyMD
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Author:      company,
		Markdown:    md,
		Links:       wave2dJobsDedupLinks([]string{wave2dJobsSafeURL(baseURL, baseURL)}, 5),
	}
}

// ── #166 Enterprise ATS Full (Eightfold, Phenom, Avature, Cornerstone) ──────────────────────────

func wave2dJobsFormatEightfoldJobJSON(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	root := wave2dJobsMap(parsed)
	if root == nil {
		return nil, false
	}
	if statusCode, ok := wave2dJobsIntFromAny(root["status"]); ok && statusCode >= 400 {
		return nil, false
	}
	if _, hasErr := root["error"]; hasErr {
		return nil, false
	}
	data := wave2dJobsMap(root["data"])
	if data == nil {
		data = root
	}
	title := wave2dJobsCleanJobTitle(wave2dJobsFirstNonEmpty(
		wave2dJobsPlain(data["name"], 220),
		wave2dJobsPlain(data["title"], 220),
	))
	if title == "" {
		return nil, false
	}
	posID := wave2dJobsFirstNonEmpty(
		wave2dJobsPlain(data["id"], 64),
		wave2dJobsPlain(data["displayJobId"], 64),
		wave2dJobsPlain(data["atsJobId"], 64),
		params["jobId"],
	)
	dept := wave2dJobsPlain(data["department"], 120)
	workOpt := wave2dJobsFirstNonEmpty(wave2dJobsPlain(data["workLocationOption"], 60), wave2dJobsPlain(data["work_location_option"], 60))
	loc := wave2dJobsPlain(data["location"], 140)
	if loc == "" {
		var locs []string
		for _, el := range wave2dJobsSlice(data["locations"]) {
			if s := wave2dJobsPlain(el, 80); s != "" {
				locs = append(locs, s)
			}
		}
		loc = strings.Join(locs, "; ")
	}
	posted := wave2dJobsNormalizeTimestampUnix(data["postedTs"])
	if posted == "" {
		posted = wave2dJobsNormalizeTimestampUnix(data["t_create"])
	}
	descRaw := wave2dJobsFirstNonEmpty(
		jsonScalarToString(data["jobDescription"]),
		jsonScalarToString(data["job_description"]),
		jsonScalarToString(data["description"]),
	)
	descMD := wave2dJobsRichText(descRaw, origURL, 16000)
	posURL := wave2dJobsSafeURL(wave2dJobsFirstNonEmpty(
		wave2dJobsPlain(data["canonicalPositionUrl"], 500),
		wave2dJobsPlain(data["positionUrl"], 500),
		origURL,
	), origURL)

	var lines []string
	lines = append(lines, "# "+title, "")
	if posID != "" {
		lines = append(lines, "- **Position ID**: `"+posID+"`")
	}
	if dept != "" {
		lines = append(lines, "- **Department**: "+dept)
	}
	if loc != "" {
		lines = append(lines, "- **Location**: "+loc)
	}
	if workOpt != "" {
		lines = append(lines, "- **Workplace**: "+workOpt)
	}
	if posted != "" {
		lines = append(lines, "- **Posted**: "+posted)
	}
	if posURL != "" {
		lines = append(lines, "- **URL**: "+posURL)
	}
	if descMD != "" {
		lines = append(lines, "", "## Description", "", descMD)
	}

	rec := map[string]any{"title": title}
	if posID != "" {
		rec["id"] = posID
	}
	if dept != "" {
		rec["department"] = dept
	}
	if loc != "" {
		rec["location"] = loc
	}
	if posted != "" {
		rec["datePosted"] = posted
	}
	if posURL != "" {
		rec["url"] = posURL
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: posted,
		Markdown:      strings.Join(lines, "\n"),
		Links:         wave2dJobsDedupLinks([]string{posURL}, 10),
		Records:       []map[string]any{rec},
		Total:         wave2dJobsIntPtr(1),
		Returned:      wave2dJobsIntPtr(1),
		Truncated:     wave2dJobsBoolPtr(false),
	}, true
}

func wave2dJobsFormatEightfoldBoardJSON(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	root := wave2dJobsMap(parsed)
	if root == nil {
		return nil, false
	}
	if statusCode, ok := wave2dJobsIntFromAny(root["status"]); ok && statusCode >= 400 {
		return nil, false
	}
	if _, hasErr := root["error"]; hasErr {
		return nil, false
	}
	data := wave2dJobsMap(root["data"])
	if data == nil {
		data = root
	}
	positions := wave2dJobsSlice(data["positions"])
	if len(positions) == 0 {
		return nil, false
	}
	total, okTotal := wave2dJobsIntFromAny(data["count"])
	if !okTotal || total < len(positions) {
		total = len(positions)
	}
	limit := len(positions)
	if limit > wave2dJobsMaxRecords {
		limit = wave2dJobsMaxRecords
	}

	boardHost := params["host"]
	if boardHost == "" {
		if u, err := url.Parse(origURL); err == nil {
			boardHost = u.Hostname()
		}
	}
	recs := make([]map[string]any, 0, limit)
	var links []string
	var lines []string
	boardTitle := "Eightfold Careers"
	if boardHost != "" {
		boardTitle = boardHost + " — Open Positions"
	}
	lines = append(lines, fmt.Sprintf("# %s (%d total)", boardTitle, total), "")
	lines = append(lines, "| Role | Department | Location | Workplace | Posted |", "| --- | --- | --- | --- | --- |")

	for i := 0; i < limit; i++ {
		pm := wave2dJobsMap(positions[i])
		if pm == nil {
			continue
		}
		title := wave2dJobsCleanJobTitle(wave2dJobsPlain(pm["name"], 180))
		if title == "" {
			continue
		}
		id := wave2dJobsPlain(pm["id"], 64)
		dept := wave2dJobsPlain(pm["department"], 100)
		workOpt := wave2dJobsPlain(pm["workLocationOption"], 40)
		posted := wave2dJobsNormalizeTimestampUnix(pm["postedTs"])
		var locs []string
		for _, el := range wave2dJobsSlice(pm["locations"]) {
			if s := wave2dJobsPlain(el, 80); s != "" {
				locs = append(locs, s)
			}
		}
		loc := strings.Join(locs, "; ")
		posURL := wave2dJobsSafeURL(wave2dJobsPlain(pm["positionUrl"], 400), origURL)
		if posURL == "" && id != "" && boardHost != "" {
			posURL = wave2dJobsSafeURL("https://"+boardHost+"/careers/job/"+url.PathEscape(id), origURL)
		}
		if posURL != "" {
			links = append(links, posURL)
		}
		rec := map[string]any{"title": title}
		if id != "" {
			rec["id"] = id
		}
		if dept != "" {
			rec["department"] = dept
		}
		if loc != "" {
			rec["location"] = loc
		}
		if posted != "" {
			rec["datePosted"] = posted
		}
		if posURL != "" {
			rec["url"] = posURL
		}
		recs = append(recs, rec)
		titleCell := wave2dJobsEscapeMDCell(title)
		if posURL != "" {
			titleCell = "[" + titleCell + "](" + posURL + ")"
		}
		lines = append(lines, fmt.Sprintf("| %s | %s | %s | %s | %s |",
			titleCell,
			wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(dept), "-"),
			wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(loc), "-"),
			wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(workOpt), "-"),
			wave2dJobsFirstNonEmpty(wave2dJobsEscapeMDCell(posted), "-"),
		))
	}
	if len(recs) == 0 {
		return nil, false
	}
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     fmt.Sprintf("%s (%d total)", boardTitle, total),
		Markdown:  strings.Join(lines, "\n"),
		Links:     wave2dJobsDedupLinks(links, 30),
		Records:   recs,
		Total:     wave2dJobsIntPtr(total),
		Returned:  wave2dJobsIntPtr(len(recs)),
		Truncated: wave2dJobsBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2dJobsExtractEnterpriseATSHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dJobsMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	// 1. JobPosting JSON-LD (Phenom job detail, Cornerstone, Eightfold HTML fallback).
	if postings := wave2dJobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if jp, ok := wave2dJobsNormalizeJobPostingLD(postings[0], baseURL); ok {
			return wave2dJobsBuildPostingResult(jp, baseURL, extractorID)
		}
	}

	// 2. Phenom `phApp.ddo` embedded state (both single `jobDetail` and board `eagerLoadRefineSearch.data.jobs`).
	if ddo := wave2dJobsFirstMap(
		wave2dJobsExtractBalancedJSObjectAfterMarker(rawHTML, "phApp.ddo"),
		extractBalancedJSONAfterKeyLinearDeclHTML(rawHTML, "ddo"),
	); ddo != nil {
		if jd := wave2dJobsMap(ddo["jobDetail"]); jd != nil {
			if data := wave2dJobsMap(jd["data"]); data != nil {
				if job := wave2dJobsMap(data["job"]); job != nil {
					if title := wave2dJobsCleanJobTitle(wave2dJobsPlain(job["title"], 220)); title != "" {
						jp := wave2dJobPostingNorm{
							Title:          title,
							Company:        wave2dJobsPlain(job["companyName"], 120),
							EmploymentType: wave2dJobsPlain(job["type"], 80),
							DatePosted:     wave2dJobsNormalizeDate(wave2dJobsPlain(job["postedDate"], 40)),
							Description:    wave2dJobsRichText(jsonScalarToString(job["description"]), baseURL, 16000),
						}
						if loc := wave2dJobsFirstNonEmpty(wave2dJobsPlain(job["location"], 120), wave2dJobsPlain(job["cityStateCountry"], 120)); loc != "" {
							jp.Locations = []string{loc}
						}
						return wave2dJobsBuildPostingResult(jp, baseURL, extractorID)
					}
				}
			}
		}
		if elrs := wave2dJobsMap(ddo["eagerLoadRefineSearch"]); elrs != nil {
			if data := wave2dJobsMap(elrs["data"]); data != nil {
				if jobs := wave2dJobsSlice(data["jobs"]); len(jobs) > 0 {
					total, okT := wave2dJobsIntFromAny(elrs["totalHits"])
					if !okT || total < len(jobs) {
						total = len(jobs)
					}
					var recs []map[string]any
					var links []string
					for i := 0; i < len(jobs) && len(recs) < wave2dJobsMaxRecords; i++ {
						jm := wave2dJobsMap(jobs[i])
						if jm == nil {
							continue
						}
						t := wave2dJobsCleanJobTitle(wave2dJobsPlain(jm["title"], 180))
						if t == "" {
							continue
						}
						loc := wave2dJobsFirstNonEmpty(wave2dJobsPlain(jm["location"], 120), wave2dJobsPlain(jm["cityState"], 120))
						posted := wave2dJobsNormalizeDate(wave2dJobsPlain(jm["postedDate"], 40))
						u := wave2dJobsSafeURL(wave2dJobsFirstNonEmpty(wave2dJobsPlain(jm["applyUrl"], 400), wave2dJobsPlain(jm["url"], 400)), baseURL)
						rec := map[string]any{"title": t}
						if cat := wave2dJobsPlain(jm["category"], 80); cat != "" {
							rec["department"] = cat
						}
						if loc != "" {
							rec["location"] = loc
						}
						if posted != "" {
							rec["datePosted"] = posted
						}
						if u != "" {
							rec["url"] = u
							links = append(links, u)
						}
						recs = append(recs, rec)
					}
					if len(recs) > 0 {
						return wave2dJobsBuildListingsResult(wave2dJobsCleanPageTitle(doc.Text("title")), baseURL, extractorID, recs, total, links)
					}
				}
			}
		}
	}

	if wave2dJobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}

	// 3. Avature (`*.avature.net`) `<article>` JobDetail or board listings, and Cornerstone / Eightfold HTML fallback.
	uLow := strings.ToLower(baseURL)
	if strings.Contains(uLow, ".avature.net") || strings.Contains(uLow, "avature") {
		if strings.Contains(uLow, "/jobdetail/") {
			title := ""
			for _, sel := range []string{"h1", "h2.banner__text__title", ".article__header__text__title"} {
				for _, h := range doc.Select(sel, 5) {
					if cand := wave2dJobsCleanJobTitle(h.Text()); cand != "" {
						title = cand
						break
					}
				}
				if title != "" {
					break
				}
			}
			if title != "" {
				var fields []string
				for _, fNode := range doc.Select(".article__content__view__field", 30) {
					lbl := wave2dJobsPlain(fNode.Text(".article__content__view__field__label"), 80)
					val := wave2dJobsPlain(fNode.Text(".article__content__view__field__value"), 400)
					if lbl != "" && val != "" {
						fields = append(fields, fmt.Sprintf("- **%s**: %s", strings.TrimSuffix(lbl, ":"), val))
					}
				}
				var bodyMD string
				for _, art := range doc.Select("article.article--details, main, article", 4) {
					cand := wave2dJobsRichText(art.HTML(), baseURL, 16000)
					if len(cand) >= 50 {
						bodyMD = cand
						break
					}
				}
				if len(fields) > 0 || bodyMD != "" {
					var parts []string
					parts = append(parts, "# "+title)
					if len(fields) > 0 {
						parts = append(parts, strings.Join(fields, "\n"))
					}
					if bodyMD != "" {
						parts = append(parts, bodyMD)
					}
					return &DeclarativePostFetchResult{
						ExtractorID: extractorID,
						Title:       title,
						Markdown:    strings.Join(parts, "\n\n"),
						Links:       wave2dJobsDedupLinks([]string{wave2dJobsSafeURL(baseURL, baseURL)}, 5),
					}
				}
			}
		}
		var recs []map[string]any
		var links []string
		for _, a := range doc.Select("a[href]", 120) {
			if len(recs) >= wave2dJobsMaxRecords {
				break
			}
			href := a.AttrOrEmpty("href")
			if !strings.Contains(strings.ToLower(href), "jobdetail") {
				continue
			}
			t := wave2dJobsCleanJobTitle(a.Text())
			if t == "" {
				continue
			}
			absURL := wave2dJobsSafeURL(href, baseURL)
			rec := map[string]any{"title": t}
			if absURL != "" {
				rec["url"] = absURL
				links = append(links, absURL)
			}
			recs = append(recs, rec)
		}
		if len(recs) > 0 {
			return wave2dJobsBuildListingsResult(wave2dJobsCleanPageTitle(doc.Text("title")), baseURL, extractorID, recs, len(recs), links)
		}
	}

	// Cornerstone / generic HTML fallback.
	title := ""
	for _, sel := range []string{"h1[data-automation-id]", "h1.job-title", "h1", "h2.job-title"} {
		for _, h := range doc.Select(sel, 5) {
			if cand := wave2dJobsCleanJobTitle(h.Text()); cand != "" {
				title = cand
				break
			}
		}
		if title != "" {
			break
		}
	}
	if title == "" {
		return nil
	}
	bodyNode := doc.First("main")
	if bodyNode == nil {
		bodyNode = doc.First("article")
	}
	if bodyNode == nil {
		return nil
	}
	bodyMD := wave2dJobsRichText(bodyNode.HTML(), baseURL, 16000)
	if len(bodyMD) < 50 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + title + "\n\n" + bodyMD,
		Links:       wave2dJobsDedupLinks([]string{wave2dJobsSafeURL(baseURL, baseURL)}, 5),
	}
}

// ── #167 Tech Job Boards JSON-LD (BuiltIn, Wellfound, Dice) ─────────────────────────────────────

func wave2dJobsExtractTechBoardsJSONLDHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	postings := wave2dJobsExtractJobPostingLDs(rawHTML)
	if len(postings) == 0 {
		return nil
	}
	if len(postings) == 1 {
		if jp, ok := wave2dJobsNormalizeJobPostingLD(postings[0], baseURL); ok {
			return wave2dJobsBuildPostingResult(jp, baseURL, extractorID)
		}
		return nil
	}
	var recs []map[string]any
	var links []string
	for _, p := range postings {
		if len(recs) >= wave2dJobsMaxRecords {
			break
		}
		if jp, ok := wave2dJobsNormalizeJobPostingLD(p, baseURL); ok {
			rec := map[string]any{"title": jp.Title}
			if jp.Company != "" {
				rec["company"] = jp.Company
			}
			if len(jp.Locations) > 0 {
				rec["location"] = strings.Join(jp.Locations, "; ")
			}
			if jp.Salary != "" {
				rec["salary"] = jp.Salary
			}
			if jp.DatePosted != "" {
				rec["datePosted"] = jp.DatePosted
			}
			if jp.URL != "" {
				rec["url"] = jp.URL
				links = append(links, jp.URL)
			}
			recs = append(recs, rec)
		}
	}
	if len(recs) == 0 {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave2dJobsMaxHTMLBytes)
	pageTitle := ""
	if doc != nil {
		pageTitle = wave2dJobsCleanPageTitle(doc.Text("title"))
	}
	return wave2dJobsBuildListingsResult(pageTitle, baseURL, extractorID, recs, len(postings), links)
}

// ── #168 State Workforce Boards (Florida, NY, CalCareers, USNLX) ────────────────────────────────

func wave2dJobsExtractStateWorkforceHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if postings := wave2dJobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if jp, ok := wave2dJobsNormalizeJobPostingLD(postings[0], baseURL); ok {
			return wave2dJobsBuildPostingResult(jp, baseURL, extractorID)
		}
	}
	doc := ParseHTMLDoc(rawHTML, wave2dJobsMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	if wave2dJobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}

	uLow := strings.ToLower(baseURL)

	// 1. NY StateJobs (`statejobs.ny.gov/public/vacancyDetailsView.cfm?id=...`).
	if strings.Contains(uLow, "statejobs.ny.gov") {
		kv := make(map[string]string)
		for _, row := range doc.Select("p.row", 80) {
			k := strings.TrimSuffix(strings.TrimSpace(SanitizeSchemaPlainField(row.Text(".leftCol"), 80)), ":")
			v := strings.TrimSpace(SanitizeSchemaPlainField(row.Text(".rightCol"), 4000))
			if k != "" && v != "" {
				kv[strings.ToLower(k)] = v
			}
		}
		for _, row := range doc.TableRows() {
			if len(row) >= 2 {
				k := strings.TrimSuffix(strings.TrimSpace(SanitizeSchemaPlainField(row[0], 80)), ":")
				v := strings.TrimSpace(SanitizeSchemaPlainField(row[1], 4000))
				if k != "" && v != "" {
					kv[strings.ToLower(k)] = v
				}
			}
		}
		for k, v := range doc.DLMap() {
			kl := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(k), ":"))
			if kl != "" && strings.TrimSpace(v) != "" {
				kv[kl] = strings.TrimSpace(SanitizeSchemaPlainField(v, 1200))
			}
		}
		title := wave2dJobsCleanJobTitle(wave2dJobsFirstNonEmpty(kv["title"], kv["job title"], kv["position title"]))
		if title == "" {
			for _, h := range doc.Select("h1, h2", 6) {
				if cand := wave2dJobsCleanJobTitle(h.Text()); cand != "" {
					title = cand
					break
				}
			}
		}
		if title == "" {
			return nil
		}
		agency := wave2dJobsFirstNonEmpty(kv["agency"], kv["department"])
		if wave2dJobsIsGenericHeading(agency) {
			agency = ""
		}
		vacID := kv["vacancy id"]
		loc := wave2dJobsFirstNonEmpty(kv["location"], kv["county"], kv["street address"])
		grade := kv["salary grade"]
		salary := kv["salary range"]
		posted := wave2dJobsNormalizeDate(kv["date posted"])
		closes := wave2dJobsNormalizeDate(kv["applications due"])

		var lines []string
		lines = append(lines, "# "+title, "")
		if vacID != "" {
			lines = append(lines, "- **Vacancy ID**: `"+vacID+"`")
		}
		if agency != "" {
			lines = append(lines, "- **Agency**: "+agency)
		}
		if loc != "" {
			lines = append(lines, "- **Location**: "+loc)
		}
		if grade != "" {
			lines = append(lines, "- **Salary Grade**: "+grade)
		}
		if salary != "" {
			lines = append(lines, "- **Salary Range**: "+salary)
		}
		if posted != "" {
			lines = append(lines, "- **Posted**: "+posted)
		}
		if closes != "" {
			lines = append(lines, "- **Closes**: "+closes)
		}
		var detailKeys []string
		for k := range kv {
			if strings.Contains(k, "duties") || strings.Contains(k, "qualification") || strings.Contains(k, "description") {
				detailKeys = append(detailKeys, k)
			}
		}
		sort.Strings(detailKeys)
		for _, k := range detailKeys {
			lines = append(lines, "", "## "+wave2dJobsTitleCaseASCII(k), "", kv[k])
		}
		rec := map[string]any{"title": title}
		if vacID != "" {
			rec["id"] = vacID
		}
		if agency != "" {
			rec["company"] = agency
		}
		if loc != "" {
			rec["location"] = loc
		}
		if posted != "" {
			rec["datePosted"] = posted
		}
		if u := wave2dJobsSafeURL(baseURL, baseURL); u != "" {
			rec["url"] = u
		}
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         title,
			Author:        agency,
			PublishedTime: posted,
			Markdown:      strings.Join(lines, "\n"),
			Links:         wave2dJobsDedupLinks([]string{wave2dJobsSafeURL(baseURL, baseURL)}, 5),
			Records:       []map[string]any{rec},
			Total:         wave2dJobsIntPtr(1),
			Returned:      wave2dJobsIntPtr(1),
			Truncated:     wave2dJobsBoolPtr(false),
		}
	}

	// 2. Microdata (`itemprop="title"`, `itemprop="jobLocation"`, PeopleFirst / `jobs.myflorida.com` `.jobDisplayShell`).
	title := ""
	for _, sel := range []string{`[itemprop="title"]`, "h1.jobTitle", "h1#job-title", "h1"} {
		for _, n := range doc.Select(sel, 5) {
			if cand := wave2dJobsCleanJobTitle(n.Text()); cand != "" {
				title = cand
				break
			}
		}
		if title != "" {
			break
		}
	}
	if title == "" {
		title = wave2dJobsCleanPageTitle(doc.Text("title"))
	}

	// CalCareers / USNLX search results tables or job cards.
	var recs []map[string]any
	var links []string
	for _, a := range doc.Select("a[href]", 120) {
		if len(recs) >= wave2dJobsMaxRecords {
			break
		}
		href := strings.TrimSpace(a.AttrOrEmpty("href"))
		lowHref := strings.ToLower(href)
		if !strings.Contains(lowHref, "jobposting") &&
			!strings.Contains(lowHref, "vacancydetails") &&
			!strings.Contains(lowHref, "/job/") &&
			!strings.Contains(lowHref, "jcid=") {
			continue
		}
		cand := wave2dJobsCleanJobTitle(a.Text())
		if cand == "" {
			continue
		}
		absURL := wave2dJobsSafeURL(href, baseURL)
		rec := map[string]any{"title": cand}
		if absURL != "" {
			rec["url"] = absURL
			links = append(links, absURL)
		}
		recs = append(recs, rec)
	}
	if title == "" && len(recs) > 0 {
		return wave2dJobsBuildListingsResult(wave2dJobsCleanPageTitle(doc.Text("title")), baseURL, extractorID, recs, len(recs), links)
	}
	if title == "" {
		return nil
	}

	loc := wave2dJobsPlain(doc.Text(`[itemprop="jobLocation"]`), 140)
	org := wave2dJobsPlain(doc.Text(`[itemprop="hiringOrganization"]`), 120)
	if wave2dJobsIsGenericHeading(org) {
		org = ""
	}
	if org == "" {
		if site := wave2dJobsCleanJobTitle(doc.AttrOf(`meta[property="og:site_name"]`, "content")); site != "" {
			org = site
		}
	}
	posted := wave2dJobsNormalizeDate(wave2dJobsPlain(doc.Text(`[itemprop="datePosted"]`), 40))

	var bodyMD string
	for _, sel := range []string{`[itemprop="description"]`, ".jobdescription", ".jobDisplayShell", "#cphMainContent", ".jobPosting", "main", "article"} {
		if n := doc.First(sel); n != nil {
			cand := wave2dJobsRichText(n.HTML(), baseURL, 16000)
			if len(cand) >= 40 {
				bodyMD = cand
				break
			}
		}
	}
	if bodyMD == "" && len(recs) > 0 {
		return wave2dJobsBuildListingsResult(title, baseURL, extractorID, recs, len(recs), links)
	}
	if bodyMD == "" {
		return nil
	}

	var lines []string
	lines = append(lines, "# "+title, "")
	if org != "" {
		lines = append(lines, "- **Employer**: "+org)
	}
	if loc != "" {
		lines = append(lines, "- **Location**: "+loc)
	}
	if posted != "" {
		lines = append(lines, "- **Posted**: "+posted)
	}
	if u := wave2dJobsSafeURL(baseURL, baseURL); u != "" {
		lines = append(lines, "- **URL**: "+u)
	}
	lines = append(lines, "", "## Description", "", bodyMD)

	rec := map[string]any{"title": title}
	if org != "" {
		rec["company"] = org
	}
	if loc != "" {
		rec["location"] = loc
	}
	if posted != "" {
		rec["datePosted"] = posted
	}
	if u := wave2dJobsSafeURL(baseURL, baseURL); u != "" {
		rec["url"] = u
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Author:        org,
		PublishedTime: posted,
		Markdown:      strings.Join(lines, "\n"),
		Links:         wave2dJobsDedupLinks([]string{wave2dJobsSafeURL(baseURL, baseURL)}, 5),
		Records:       []map[string]any{rec},
		Total:         wave2dJobsIntPtr(1),
		Returned:      wave2dJobsIntPtr(1),
		Truncated:     wave2dJobsBoolPtr(false),
	}
}
