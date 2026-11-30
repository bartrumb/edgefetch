package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"net/url"
	"strconv"
	"strings"
)

const (
	wave3TradeMaxHTMLBytes   = 2 * 1024 * 1024
	wave3TradeMaxJSONBytes   = 4 * 1024 * 1024
	wave3TradeMaxTextBytes   = 4 * 1024 * 1024
	wave3TradeMaxRecords     = 25
	wave3TradeMaxOFACRecords = 25
)

var (
	wave3TradeRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|406|page\s+not\s+found|page\s+cannot\s+be\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|403\s+forbidden|forbidden|403\s+error|ruling\s+not\s+found)(?:\b|$)`)
	wave3TradeRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3TradeRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|403|404|406|410|429|500|502|503)|error|invalid\s+key)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3TradeRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|menu|navigation|harmonized\s+tariff\s+schedule|customs\s+rulings\s+online\s+search\s+system\s*\(cross\)|usa\s+trade\s+online)$`)
	wave3TradeRxHTMLTag       = newLazyRegexp(`<[^>]+>`)
	wave3TradeRxSpaceCollapse = newLazyRegexp(`[ \t\r\n]+`)
	wave3TradeRxHref          = newLazyRegexp(`(?is)<a\b[^>]*\bhref\s*=\s*["']([^"'#][^"']*)["'][^>]*>(.*?)</a>`)
	wave3TradeRxSlashDate     = newLazyRegexp(`^(\d{1,2})/(\d{1,2})/(\d{4})$`)
	wave3TradeRxNextData      = newLazyRegexp(`(?is)<script\b[^>]*\bid\s*=\s*["']__NEXT_DATA__["'][^>]*>(.*?)</script>`)
	wave3TradeRxFDAField      = newLazyRegexp(`(?i)(Import\s+Alert\s*#\s*:?|(?:Published\s+Date|Type|Import\s+Alert\s+Name|Reason\s+for\s+Alert)\s*:)\s*`)
)

// registerBuiltinHTMLModesWave3Trade registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Trade() {
	for _, mode := range []string{
		"usitc_hts_html",
		"cbp_cross_html",
		"census_foreign_trade_html",
		"ustr_301_html",
		"trade_gov_csl_html",
		"ofac_html",
		"bis_entity_list_html",
		"import_alerts_fda_aphis_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3TradeRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3TradeHTMLMode reports whether mode is one of the 8 Category J Trade, Tariffs & Sanctions HTML extractors (#271-#278).
func IsWave3TradeHTMLMode(mode string) bool {
	switch mode {
	case "usitc_hts_html",
		"cbp_cross_html",
		"census_foreign_trade_html",
		"ustr_301_html",
		"trade_gov_csl_html",
		"ofac_html",
		"bis_entity_list_html",
		"import_alerts_fda_aphis_html":
		return true
	default:
		return false
	}
}

// IsWave3TradeJSONMode reports whether mode is handled by Category J JSON formatters (#271, #272, #275).
func IsWave3TradeJSONMode(mode string) bool {
	switch mode {
	case "usitc_hts_json",
		"cbp_cross_json",
		"trade_gov_csl_json":
		return true
	default:
		return false
	}
}

// IsWave3TradeTextMode reports whether mode is handled by Category J XML/text formatters (#274, #276).
func IsWave3TradeTextMode(mode string) bool {
	switch mode {
	case "ofac_sdn_xml",
		"ustr_301_rss_xml":
		return true
	default:
		return false
	}
}

func wave3TradeDefaultExtractorID(mode string) string {
	switch mode {
	case "usitc_hts_html", "usitc_hts_json":
		return "usitc-hts"
	case "cbp_cross_html", "cbp_cross_json":
		return "cbp-cross-rulings"
	case "census_foreign_trade_html":
		return "census-foreign-trade"
	case "ustr_301_html", "ustr_301_rss_xml":
		return "ustr-301"
	case "trade_gov_csl_html", "trade_gov_csl_json":
		return "trade-gov-csl"
	case "ofac_html", "ofac_sdn_xml":
		return "ofac-sdn"
	case "bis_entity_list_html":
		return "bis-entity-list"
	case "import_alerts_fda_aphis_html":
		return "import-alerts-aphis-fda"
	default:
		return ""
	}
}

// Wave3TradeRunHTML executes a Category J HTML extractor and returns DeclarativePostFetchResult.
func Wave3TradeRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3TradeHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3TradeMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3TradeMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	probeLower := asciiLowerExtractString(probe)
	urlLower := asciiLowerExtractString(baseURL)

	// Cheap byte prefilter BEFORE common negative-shell checks or DOM parsing.
	if !wave3TradeMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if wave3TradeHasCommonNegativeShell(rawHTML, probeLower, baseURL, urlLower) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3TradeDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "usitc_hts_html":
		res = wave3TradeExtractUSITCHTSHTML(rawHTML, probeLower, baseURL, extractorID)
	case "cbp_cross_html":
		res = wave3TradeExtractCBPCrossHTML(rawHTML, probeLower, baseURL, extractorID)
	case "census_foreign_trade_html":
		res = wave3TradeExtractCensusForeignTradeHTML(rawHTML, baseURL, extractorID)
	case "ustr_301_html":
		res = wave3TradeExtractUSTR301HTML(rawHTML, baseURL, extractorID)
	case "trade_gov_csl_html":
		res = wave3TradeExtractTradeGovCSLHTML(rawHTML, baseURL, extractorID)
	case "ofac_html":
		res = wave3TradeExtractOFACHTML(rawHTML, baseURL, extractorID)
	case "bis_entity_list_html":
		res = wave3TradeExtractBISEntityListHTML(rawHTML, probeLower, baseURL, extractorID)
	case "import_alerts_fda_aphis_html":
		res = wave3TradeExtractImportAlertsHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3TradeFinalizePostFetch(res)
}

// RunWave3TradeHTMLMode executes a Category J HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3TradeHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3TradeRunHTML(mode, rawHTML, baseURL, wave3TradeDefaultExtractorID(mode))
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

// FormatWave3TradeJSONDoc formats a Category J JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3TradeJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3TradeJSONMode(mode) || len(raw) == 0 || len(raw) > wave3TradeMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(trimmed)
	if !ok || parsed == nil {
		return nil, false
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "usitc_hts_json":
		doc, handled = wave3TradeFormatUSITCHTSJSON(parsed, origURL)
	case "cbp_cross_json":
		doc, handled = wave3TradeFormatCBPCrossJSON(parsed, origURL)
	case "trade_gov_csl_json":
		doc, handled = wave3TradeFormatTradeGovCSLJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3TradeFinalizeDoc(doc), true
}

// FormatWave3TradeJSONMode formats a Category J JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3TradeJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3TradeJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3TradeTextDoc formats a Category J XML/text twin payload (`ofac_sdn_xml`, `ustr_301_rss_xml`).
func FormatWave3TradeTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3TradeTextMode(mode) || len(rawBody) == 0 {
		return nil, false
	}
	if len(rawBody) > wave3TradeMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, wave3TradeMaxTextBytes)
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "ofac_sdn_xml":
		doc, handled = wave3TradeFormatOFACSDNXML(rawBody, origURL)
	case "ustr_301_rss_xml":
		doc, handled = wave3TradeFormatUSTR301RSS(rawBody, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3TradeFinalizeDoc(doc), true
}

// FormatWave3TradeTextMode formats a Category J XML/text payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3TradeTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3TradeTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// ── Prefilters & Shared Hygiene Helpers ──────────────────────────────────────────────────────────

func wave3TradeMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "usitc_hts_html":
		return strings.Contains(urlLower, "hts.usitc.gov") ||
			strings.Contains(probeLower, "hts.usitc.gov") ||
			strings.Contains(probeLower, "harmonized tariff schedule") ||
			strings.Contains(probeLower, "hts-root")
	case "cbp_cross_html":
		return strings.Contains(urlLower, "rulings.cbp.gov") ||
			strings.Contains(probeLower, "rulings.cbp.gov") ||
			strings.Contains(probeLower, "customs rulings online search system") ||
			strings.Contains(probeLower, "rulingnumber")
	case "census_foreign_trade_html":
		return strings.Contains(urlLower, "usatradeonline.census.gov") ||
			strings.Contains(urlLower, "usatrade.census.gov") ||
			strings.Contains(probeLower, "usa trade online") ||
			strings.Contains(probeLower, "usatradeonline")
	case "ustr_301_html":
		return strings.Contains(urlLower, "ustr.gov") ||
			strings.Contains(probeLower, "ustr.gov") ||
			strings.Contains(probeLower, "united states trade representative") ||
			strings.Contains(probeLower, "section 301")
	case "trade_gov_csl_html":
		return strings.Contains(urlLower, "trade.gov") ||
			strings.Contains(probeLower, "trade.gov") ||
			strings.Contains(probeLower, "consolidated screening list") ||
			strings.Contains(probeLower, "international trade administration")
	case "ofac_html":
		return strings.Contains(urlLower, "ofac.treasury.gov") ||
			strings.Contains(probeLower, "ofac.treasury.gov") ||
			strings.Contains(probeLower, "office of foreign assets control") ||
			strings.Contains(probeLower, "sanctions-programs")
	case "bis_entity_list_html":
		return strings.Contains(urlLower, "bis.gov") ||
			strings.Contains(probeLower, "bis.gov") ||
			strings.Contains(probeLower, "bureau of industry and security") ||
			strings.Contains(probeLower, "export administration regulations")
	case "import_alerts_fda_aphis_html":
		return strings.Contains(urlLower, "accessdata.fda.gov") ||
			strings.Contains(urlLower, "aphis.usda.gov") ||
			strings.Contains(probeLower, "import alert") ||
			strings.Contains(probeLower, "cms_ia") ||
			strings.Contains(probeLower, "aphis.usda.gov") ||
			strings.Contains(probeLower, "animal and plant health inspection service")
	default:
		return false
	}
}

func wave3TradeIsNegativeURL(urlLower string) bool {
	if urlLower == "" {
		return false
	}
	if strings.Contains(urlLower, "/404") ||
		strings.Contains(urlLower, "/not-found") ||
		strings.Contains(urlLower, "/page-not-found") ||
		strings.Contains(urlLower, "/maintenance") ||
		strings.Contains(urlLower, "missing_key.html") ||
		strings.Contains(urlLower, "error=true") ||
		strings.Contains(urlLower, "error=1") {
		return true
	}
	pathOnly := urlLower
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
		strings.HasSuffix(pathOnly, "/error.aspx") ||
		strings.HasSuffix(pathOnly, "/login") ||
		strings.Contains(pathOnly, "/login/")
}

func wave3TradeIsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave3TradeRxNotFoundTitle.MatchString(t) ||
		wave3TradeRxMaintTitle.MatchString(t) ||
		wave3TradeRxErrorTitle.MatchString(t)
}

func wave3TradeIsGenericTitle(title string) bool {
	return wave3TradeRxGenericTitle.MatchString(strings.TrimSpace(title))
}

func wave3TradeHasCommonNegativeShell(rawHTML, probeLower, baseURL, urlLower string) bool {
	if wave3TradeIsNegativeURL(urlLower) {
		return true
	}
	for _, marker := range []string{
		"cf-browser-verification",
		"cf-turnstile",
		"challenge-platform",
		"_cf_chl_opt",
		"cf_chl_opt",
		"attention required! | cloudflare",
		"just a moment...",
		"errors.edgesuite.net",
		"error from cloudfront",
		"the request could not be satisfied",
		"you don't have permission to access",
		"the requested url was rejected",
		"your support id is",
		"var dd=",
		"var dd =",
		"dd={'rt'",
		"geo.captcha-delivery.com",
		"captcha-delivery.com",
		"please enable js and disable any ad blocker",
		"missing_key.html",
		"security parameters are missing",
		"missing subscription key",
		"invalid subscription key",
		"scheduled maintenance",
		"down for maintenance",
		"temporarily unavailable",
	} {
		if strings.Contains(probeLower, marker) {
			return true
		}
	}
	title := extractTitleLinearQuick(rawHTML)
	if wave3TradeIsNegativeTitle(title) {
		return true
	}
	if canon := strings.ToLower(extractMetaContentDeclHTML(rawHTML, "og:url")); strings.HasSuffix(canon, "/404") || strings.Contains(canon, "/404?") {
		return true
	}
	rawLower := asciiLowerExtractString(rawHTML)
	hasRealBodyMarkers := hasJSONLDScriptToken(rawHTML) ||
		strings.Contains(rawLower, "<h1") ||
		strings.Contains(rawLower, "<article") ||
		strings.Contains(rawLower, "<table")
	// Angular SPA roots (<hts-root></hts-root>, <app-root></app-root>) can ship with >60KB inline CSS;
	// reject them regardless of byte length when no SSR heading, article, table, or JSON-LD exists.
	if (strings.Contains(rawLower, "<hts-root></hts-root>") || strings.Contains(rawLower, "<app-root></app-root>")) &&
		!hasRealBodyMarkers {
		return true
	}
	if wave3HasEmptyRootDivShell(rawHTML, probeLower, true) &&
		!hasRealBodyMarkers {
		return true
	}
	return false
}

func wave3TradeIsGenericJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	for _, k := range []string{"error", "errors", "error_message", "errorMessage", "errorCode", "error_description", "fault"} {
		if v, exists := obj[k]; exists && v != nil {
			switch tv := v.(type) {
			case string:
				if strings.TrimSpace(tv) != "" {
					return true
				}
			case []any:
				if len(tv) > 0 {
					return true
				}
			case map[string]any:
				if len(tv) > 0 {
					return true
				}
			case bool:
				if tv {
					return true
				}
			}
		}
	}
	for _, k := range []string{"error_code", "statusCode", "status_code", "status"} {
		if f, ok := wave3TradeFloatVal(obj[k]); ok && f >= 400 {
			return true
		}
	}
	if st := strings.ToUpper(wave3TradePlain(obj["status"], 48)); st == "ERROR" || st == "NOT_FOUND" || st == "PERMISSION_DENIED" || st == "UNAUTHENTICATED" || st == "UNAUTHORIZED" {
		return true
	}
	if msg := wave3TradePlain(obj["message"], 240); msg != "" && len(obj) <= 4 {
		lm := strings.ToLower(msg)
		if strings.Contains(lm, "unauthorized") ||
			strings.Contains(lm, "not found") ||
			strings.Contains(lm, "invalid") ||
			strings.Contains(lm, "forbidden") ||
			strings.Contains(lm, "security parameters") ||
			strings.Contains(lm, "subscription key") ||
			strings.Contains(lm, "missing") {
			return true
		}
	}
	return false
}

func wave3TradeIntPtr(n int) *int    { return &n }
func wave3TradeBoolPtr(b bool) *bool { return &b }

func wave3TradeFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave3TradeMaxRecords {
		if doc.Total == nil {
			doc.Total = wave3TradeIntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave3TradeMaxRecords]
		doc.Returned = wave3TradeIntPtr(len(doc.Records))
		doc.Truncated = wave3TradeBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return nil
}

func wave3TradeFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3TradeMaxRecords {
		if res.Total == nil {
			res.Total = wave3TradeIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3TradeMaxRecords]
		res.Returned = wave3TradeIntPtr(len(res.Records))
		res.Truncated = wave3TradeBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3TradeCleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = wave3TradeRxHTMLTag.ReplaceAllString(s, " ")
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
		if strings.IndexByte(s, '<') >= 0 {
			s = wave3TradeRxHTMLTag.ReplaceAllString(s, " ")
		}
	}
	if !strings.ContainsAny(s, "\t\r\n") && !strings.Contains(s, "  ") {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(wave3TradeRxSpaceCollapse.ReplaceAllString(s, " "))
}

func wave3TradeStringVal(v any) string {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case json.Number:
		return tv.String()
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		if tv == math.Trunc(tv) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		if tv {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func wave3TradeFloatVal(v any) (float64, bool) {
	switch tv := v.(type) {
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return 0, false
		}
		return tv, true
	case int:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case json.Number:
		f, err := tv.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case string:
		s := strings.TrimSpace(strings.ReplaceAll(tv, ",", ""))
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func wave3TradePlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3TradeStringVal(v), maxLen)
}

func wave3TradeFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3TradeNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 48)
	if s == "" {
		return ""
	}
	if m := wave3TradeRxSlashDate.FindStringSubmatch(s); len(m) == 4 {
		mo, _ := strconv.Atoi(m[1])
		da, _ := strconv.Atoi(m[2])
		if mo >= 1 && mo <= 12 && da >= 1 && da <= 31 {
			return fmt.Sprintf("%s-%02d-%02d", m[3], mo, da)
		}
	}
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' {
		return s[:10]
	}
	return s
}

func wave3TradeAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3TradeExtractTitle(doc *HTMLDoc, rawHTML string) string {
	if doc != nil {
		if h1 := SanitizeSchemaPlainField(wave3TradeCleanText(doc.Text("h1")), 240); h1 != "" && !wave3TradeIsGenericTitle(h1) {
			return h1
		}
	}
	if og := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 240); og != "" && !wave3TradeIsGenericTitle(og) {
		return og
	}
	if t := SanitizeSchemaPlainField(extractTitleLinearQuick(rawHTML), 240); t != "" && !wave3TradeIsGenericTitle(t) {
		return t
	}
	return ""
}

func wave3TradeExtractMetaDesc(rawHTML string) string {
	return wave3TradeFirstNonEmpty(
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:description"), 600),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 600),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "dc.description"), 600),
	)
}

func wave3TradeFragToMD(frag, baseURL string) string {
	if strings.TrimSpace(frag) == "" {
		return ""
	}
	doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         false,
		IncludeImages:           false,
		IsFragment:              true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return strings.TrimSpace(doc.Markdown)
}

func wave3TradeExtractTableBlock(doc *HTMLDoc) (string, [][]string) {
	if doc == nil {
		return "", nil
	}
	rows := doc.TableRows("table")
	if len(rows) < 2 {
		return "", nil
	}
	headers := rows[0]
	if len(headers) == 0 {
		return "", nil
	}
	cols := len(headers)
	if cols > 6 {
		cols = 6
	}
	cleanHdr := make([]string, cols)
	for i := 0; i < cols; i++ {
		cleanHdr[i] = SanitizeSchemaPlainField(headers[i], 80)
		if cleanHdr[i] == "" {
			cleanHdr[i] = fmt.Sprintf("Col %d", i+1)
		}
	}
	var dataRows [][]string
	for rIdx := 1; rIdx < len(rows) && len(dataRows) < wave3TradeMaxRecords; rIdx++ {
		r := rows[rIdx]
		if len(r) == 0 {
			continue
		}
		dr := make([]string, cols)
		nonEmpty := false
		for c := 0; c < cols; c++ {
			if c < len(r) {
				dr[c] = SanitizeSchemaPlainField(r[c], 140)
				if dr[c] != "" {
					nonEmpty = true
				}
			}
		}
		if nonEmpty {
			dataRows = append(dataRows, dr)
		}
	}
	if len(dataRows) == 0 {
		return "", nil
	}
	return formatDeclarativeGFMTable(cleanHdr, dataRows), dataRows
}

func wave3TradeExtractParagraphs(doc *HTMLDoc, maxParas int) []string {
	if doc == nil {
		return nil
	}
	var paras []string
	seen := make(map[string]bool)
	for _, sel := range []string{"main p, article p, .field--name-body p", "p"} {
		for _, p := range doc.Select(sel, maxParas*2) {
			txt := SanitizeSchemaPlainField(wave3TradeCleanText(p.Text()), 800)
			if len(txt) < 20 || seen[txt] {
				continue
			}
			seen[txt] = true
			paras = append(paras, txt)
			if len(paras) >= maxParas {
				return paras
			}
		}
		if len(paras) > 0 {
			break
		}
	}
	return paras
}

func wave3TradeExtractLinksFromHTML(rawHTML, baseURL string, maxLinks int) []struct{ Text, URL string } {
	matches := wave3TradeRxHref.FindAllStringSubmatch(rawHTML, maxLinks*4)
	out := make([]struct{ Text, URL string }, 0, maxLinks)
	seen := make(map[string]bool)
	for _, m := range matches {
		if len(out) >= maxLinks {
			break
		}
		if len(m) < 3 {
			continue
		}
		href := stdhtml.UnescapeString(strings.TrimSpace(m[1]))
		if href == "" || strings.HasPrefix(strings.ToLower(href), "javascript:") {
			continue
		}
		u := SanitizeSchemaHTTPSURL(href, baseURL)
		if u == "" || seen[u] {
			continue
		}
		txt := SanitizeSchemaPlainField(wave3TradeCleanText(m[2]), 140)
		if txt == "" {
			continue
		}
		seen[u] = true
		out = append(out, struct{ Text, URL string }{Text: txt, URL: u})
	}
	return out
}

// ── #271 USITC HTS JSON & HTML ──────────────────────────────────────────────────────────────────

func wave3TradeFormatUSITCHTSJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var items []any
	switch pv := parsed.(type) {
	case []any:
		items = pv
	case map[string]any:
		if wave3TradeIsGenericJSONError(pv) {
			return nil, false
		}
		for _, k := range []string{"results", "items", "hts", "data"} {
			if arr, ok := pv[k].([]any); ok && len(arr) > 0 {
				items = arr
				break
			}
		}
	}
	if len(items) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	for _, it := range items {
		if len(recs) >= wave3TradeMaxRecords {
			break
		}
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		htsno := wave3TradePlain(m["htsno"], 32)
		desc := wave3TradePlain(m["description"], 240)
		if htsno == "" && desc == "" {
			continue
		}
		indent := wave3TradePlain(m["indent"], 8)
		general := wave3TradePlain(m["general"], 80)
		special := wave3TradePlain(m["special"], 140)
		other := wave3TradePlain(m["other"], 80)
		addDuties := wave3TradeFirstNonEmpty(
			wave3TradePlain(m["additionalDuties"], 120),
			wave3TradePlain(m["addiitionalDuties"], 120),
		)

		var units []string
		if uArr, okU := m["units"].([]any); okU {
			for _, uv := range uArr {
				if us := wave3TradePlain(uv, 24); us != "" {
					units = append(units, us)
				}
			}
		}

		var footnoteStrs []string
		if fnArr, okF := m["footnotes"].([]any); okF {
			for _, fv := range fnArr {
				fm, okFM := fv.(map[string]any)
				if !okFM {
					continue
				}
				val := wave3TradePlain(fm["value"], 160)
				if val == "" {
					continue
				}
				var cols []string
				if cArr, okC := fm["columns"].([]any); okC {
					for _, cv := range cArr {
						if cs := wave3TradePlain(cv, 24); cs != "" {
							cols = append(cols, cs)
						}
					}
				}
				if len(cols) > 0 {
					footnoteStrs = append(footnoteStrs, strings.Join(cols, "/")+": "+val)
				} else {
					footnoteStrs = append(footnoteStrs, val)
				}
				if len(footnoteStrs) >= 4 {
					break
				}
			}
		}
		footnotesJoined := strings.Join(footnoteStrs, "; ")
		if addDuties != "" {
			if footnotesJoined != "" {
				footnotesJoined += "; Additional: " + addDuties
			} else {
				footnotesJoined = "Additional: " + addDuties
			}
		}

		rec := map[string]any{
			"source":      "usitc-hts",
			"htsno":       htsno,
			"description": desc,
		}
		if indent != "" {
			rec["indent"] = indent
		}
		if len(units) > 0 {
			rec["units"] = units
		}
		if general != "" {
			rec["general"] = general
		}
		if special != "" {
			rec["special"] = special
		}
		if other != "" {
			rec["other"] = other
		}
		if footnotesJoined != "" {
			rec["footnotes"] = footnotesJoined
		}
		if addDuties != "" {
			rec["additionalDuties"] = addDuties
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave3TradeFirstNonEmpty(htsno, "-"),
			wave3TradeFirstNonEmpty(desc, "-"),
			wave3TradeFirstNonEmpty(general, "-"),
			wave3TradeFirstNonEmpty(special, "-"),
			wave3TradeFirstNonEmpty(other, "-"),
			wave3TradeFirstNonEmpty(footnotesJoined, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "USITC Harmonized Tariff Schedule"
	if u, err := url.Parse(origURL); err == nil {
		if kw := SanitizeSchemaPlainField(u.Query().Get("keyword"), 80); kw != "" {
			title = fmt.Sprintf("USITC HTS Search: %s", kw)
		} else if from := SanitizeSchemaPlainField(u.Query().Get("from"), 32); from != "" {
			to := SanitizeSchemaPlainField(u.Query().Get("to"), 32)
			if to != "" && to != from {
				title = fmt.Sprintf("USITC HTS Range: %s to %s", from, to)
			} else {
				title = fmt.Sprintf("USITC HTS Heading: %s", from)
			}
		}
	}

	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d tariff lines", len(recs), len(items)),
		"## Tariff Lines\n\n" + formatDeclarativeGFMTable(
			[]string{"HTS No.", "Description", "General", "Special", "Other", "Footnotes / Sec. 301"},
			rows,
		),
	}
	truncated := len(items) > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave3TradeIntPtr(len(items)),
		Returned:  wave3TradeIntPtr(len(recs)),
		Truncated: wave3TradeBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave3TradeExtractUSITCHTSHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3TradeMaxHTMLBytes)
	tableMD, tableRows := wave3TradeExtractTableBlock(doc)
	paras := wave3TradeExtractParagraphs(doc, 8)
	if tableMD == "" && len(paras) == 0 {
		return nil
	}
	title := wave3TradeFirstNonEmpty(wave3TradeExtractTitle(doc, rawHTML), "USITC Harmonized Tariff Schedule")
	if wave3TradeIsNegativeTitle(title) {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if tableMD != "" {
		blocks = append(blocks, "## Tariff Schedule\n\n"+tableMD)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	rec := map[string]any{
		"source": "usitc-hts",
		"title":  title,
		"url":    baseURL,
	}
	if len(tableRows) > 0 {
		rec["rowCount"] = len(tableRows)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3TradeExtractMetaDesc(rawHTML),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
		Total:       wave3TradeIntPtr(1),
		Returned:    wave3TradeIntPtr(1),
		Truncated:   wave3TradeBoolPtr(false),
	}
}

// ── #272 CBP CROSS Rulings JSON & HTML ───────────────────────────────────────────────────────────

func wave3TradeFormatCBPCrossJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	switch pv := parsed.(type) {
	case map[string]any:
		if wave3TradeIsGenericJSONError(pv) {
			return nil, false
		}
		// 1. Search response: {"rulings": [...]} or {"results": [...]} or {"items": [...]}
		for _, k := range []string{"rulings", "results", "items"} {
			if arr, ok := pv[k].([]any); ok && len(arr) > 0 {
				totalCount := len(arr)
				for _, tk := range []string{"total", "totalCount", "totalHits", "count"} {
					if tf, okT := wave3TradeFloatVal(pv[tk]); okT && int(tf) > totalCount {
						totalCount = int(tf)
						break
					}
				}
				return wave3TradeFormatCBPCrossList(arr, totalCount, origURL)
			}
		}
		// 2. Single ruling detail: {"rulingNumber": "...", "subject": "...", ...}
		rulingNo := wave3TradeFirstNonEmpty(
			wave3TradePlain(pv["rulingNumber"], 48),
			wave3TradePlain(pv["ruling_number"], 48),
			wave3TradePlain(pv["number"], 48),
		)
		subject := wave3TradeFirstNonEmpty(
			wave3TradePlain(pv["subject"], 300),
			wave3TradePlain(pv["title"], 300),
		)
		if rulingNo == "" && subject == "" {
			return nil, false
		}
		rDate := wave3TradeNormalizeDate(wave3TradeFirstNonEmpty(
			wave3TradeStringVal(pv["rulingDate"]),
			wave3TradeStringVal(pv["date"]),
			wave3TradeStringVal(pv["issuedDate"]),
		))
		cat := wave3TradeFirstNonEmpty(
			wave3TradePlain(pv["category"], 120),
			wave3TradePlain(pv["collection"], 120),
		)
		var tariffs []string
		if tArr, okT := pv["tariffs"].([]any); okT {
			for _, tv := range tArr {
				if ts := wave3TradePlain(tv, 32); ts != "" {
					tariffs = append(tariffs, ts)
				}
			}
		}
		fullText := wave3TradeFirstNonEmpty(
			wave3TradePlain(pv["fullText"], 4000),
			wave3TradePlain(pv["text"], 4000),
			wave3TradePlain(pv["summary"], 2000),
		)
		if fullText == "" && subject == "" {
			return nil, false
		}
		title := rulingNo
		if subject != "" && rulingNo != "" {
			title = rulingNo + " — " + subject
		} else if subject != "" {
			title = subject
		}
		var bullets []string
		if rulingNo != "" {
			bullets = append(bullets, "- **Ruling Number**: `"+rulingNo+"`")
		}
		if rDate != "" {
			bullets = append(bullets, "- **Ruling Date**: "+rDate)
		}
		if cat != "" {
			bullets = append(bullets, "- **Category**: "+cat)
		}
		if len(tariffs) > 0 {
			bullets = append(bullets, "- **Tariff Numbers**: "+strings.Join(tariffs, ", "))
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if fullText != "" {
			blocks = append(blocks, "## Ruling Text\n\n"+escapeDeclMarkdownBlock(fullText))
		}
		rec := map[string]any{
			"source": "cbp-cross-rulings",
			"title":  title,
			"url":    origURL,
		}
		if rulingNo != "" {
			rec["rulingNumber"] = rulingNo
		}
		if rDate != "" {
			rec["rulingDate"] = rDate
		}
		if len(tariffs) > 0 {
			rec["tariffs"] = tariffs
		}
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     []string{origURL},
			Records:   []map[string]any{rec},
			Total:     wave3TradeIntPtr(1),
			Returned:  wave3TradeIntPtr(1),
			Truncated: wave3TradeBoolPtr(false),
		}, true
	case []any:
		return wave3TradeFormatCBPCrossList(pv, len(pv), origURL)
	default:
		return nil, false
	}
}

func wave3TradeFormatCBPCrossList(arr []any, totalCount int, origURL string) (*DeclarativeFormattedDoc, bool) {
	if len(arr) == 0 {
		return nil, false
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)
	for _, it := range arr {
		if len(recs) >= wave3TradeMaxRecords {
			break
		}
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		rNum := wave3TradeFirstNonEmpty(
			wave3TradePlain(m["rulingNumber"], 48),
			wave3TradePlain(m["ruling_number"], 48),
			wave3TradePlain(m["number"], 48),
		)
		subj := wave3TradeFirstNonEmpty(
			wave3TradePlain(m["subject"], 240),
			wave3TradePlain(m["title"], 240),
		)
		if rNum == "" && subj == "" {
			continue
		}
		rDate := wave3TradeNormalizeDate(wave3TradeFirstNonEmpty(
			wave3TradeStringVal(m["rulingDate"]),
			wave3TradeStringVal(m["date"]),
		))
		var tariffs []string
		if tArr, okT := m["tariffs"].([]any); okT {
			for _, tv := range tArr {
				if ts := wave3TradePlain(tv, 32); ts != "" {
					tariffs = append(tariffs, ts)
				}
				if len(tariffs) >= 4 {
					break
				}
			}
		}
		rURL := ""
		if rNum != "" {
			rURL = "https://rulings.cbp.gov/ruling/" + url.PathEscape(rNum)
			if !seen[rURL] {
				seen[rURL] = true
				links = append(links, rURL)
			}
		}
		rec := map[string]any{
			"source": "cbp-cross-rulings",
		}
		if rNum != "" {
			rec["rulingNumber"] = rNum
		}
		if subj != "" {
			rec["subject"] = subj
		}
		if rDate != "" {
			rec["rulingDate"] = rDate
		}
		if len(tariffs) > 0 {
			rec["tariffs"] = tariffs
		}
		if rURL != "" {
			rec["url"] = rURL
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave3TradeFirstNonEmpty(rNum, "-"),
			wave3TradeFirstNonEmpty(rDate, "-"),
			wave3TradeFirstNonEmpty(strings.Join(tariffs, ", "), "-"),
			wave3TradeFirstNonEmpty(subj, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := "CBP CROSS Customs Rulings"
	if u, err := url.Parse(origURL); err == nil {
		if term := SanitizeSchemaPlainField(u.Query().Get("term"), 80); term != "" {
			title = fmt.Sprintf("CBP CROSS Rulings: %s", term)
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d rulings", len(recs), totalCount),
		"## Rulings\n\n" + formatDeclarativeGFMTable([]string{"Ruling", "Date", "Tariff", "Subject"}, rows),
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave3TradeIntPtr(totalCount),
		Returned:  wave3TradeIntPtr(len(recs)),
		Truncated: wave3TradeBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave3TradeExtractCBPCrossHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3TradeMaxHTMLBytes)
	tableMD, _ := wave3TradeExtractTableBlock(doc)
	paras := wave3TradeExtractParagraphs(doc, 8)
	if tableMD == "" && len(paras) == 0 {
		return nil
	}
	title := wave3TradeExtractTitle(doc, rawHTML)
	if title == "" || wave3TradeIsNegativeTitle(title) {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3TradeExtractMetaDesc(rawHTML),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records: []map[string]any{{
			"source": "cbp-cross-rulings",
			"title":  title,
			"url":    baseURL,
		}},
		Total:     wave3TradeIntPtr(1),
		Returned:  wave3TradeIntPtr(1),
		Truncated: wave3TradeBoolPtr(false),
	}
}

// ── #273 Census Foreign Trade (USA Trade Online) HTML ────────────────────────────────────────────

func wave3TradeExtractCensusForeignTradeHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3TradeMaxHTMLBytes)
	title := wave3TradeExtractTitle(doc, rawHTML)
	if title == "" || wave3TradeIsNegativeTitle(title) {
		return nil
	}
	desc := wave3TradeExtractMetaDesc(rawHTML)
	tableMD, _ := wave3TradeExtractTableBlock(doc)
	paras := wave3TradeExtractParagraphs(doc, 8)
	if desc == "" && tableMD == "" && len(paras) == 0 {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records: []map[string]any{{
			"source": "census-foreign-trade",
			"title":  title,
			"url":    baseURL,
		}},
		Total:     wave3TradeIntPtr(1),
		Returned:  wave3TradeIntPtr(1),
		Truncated: wave3TradeBoolPtr(false),
	}
}

// ── #274 USTR Section 301 HTML & RSS ─────────────────────────────────────────────────────────────

func wave3TradeExtractUSTR301HTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3TradeMaxHTMLBytes)
	title := wave3TradeExtractTitle(doc, rawHTML)
	if title == "" {
		// USTR Drupal sometimes puts the page title in <span id="pageTitle">
		if spanInner, ok := findElementInnerLinearDeclHTML(rawHTML, "span", func(attrStr string) bool {
			idVal, okID := getAttrValueLinearDeclHTML(attrStr, "id")
			return okID && strings.EqualFold(strings.TrimSpace(idVal), "pageTitle")
		}, 0); ok {
			title = SanitizeSchemaPlainField(wave3TradeCleanText(spanInner), 240)
		}
	}
	if title == "" || wave3TradeIsNegativeTitle(title) {
		return nil
	}
	desc := wave3TradeExtractMetaDesc(rawHTML)
	tableMD, _ := wave3TradeExtractTableBlock(doc)

	bodyFrag := ""
	if inner, ok := findElementInnerLinearDeclHTML(rawHTML, "div", func(attrStr string) bool {
		cls, okC := getAttrValueLinearDeclHTML(attrStr, "class")
		return okC && strings.Contains(strings.ToLower(cls), "field--name-body")
	}, 0); ok {
		bodyFrag = inner
	} else if mainInner, okM := findElementInnerLinearDeclHTML(rawHTML, "main", nil, 0); okM {
		bodyFrag = mainInner
	}
	bodyMD := wave3TradeFragToMD(bodyFrag, baseURL)
	paras := wave3TradeExtractParagraphs(doc, 10)
	if desc == "" && tableMD == "" && bodyMD == "" && len(paras) == 0 {
		return nil
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3TradeAddLink(&links, seenLinks, baseURL, baseURL)
	for _, lk := range wave3TradeExtractLinksFromHTML(rawHTML, baseURL, 20) {
		if strings.Contains(strings.ToLower(lk.URL), "section-301") ||
			strings.Contains(strings.ToLower(lk.URL), "tariff") ||
			strings.Contains(strings.ToLower(lk.URL), ".pdf") {
			wave3TradeAddLink(&links, seenLinks, lk.URL, baseURL)
		}
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if tableMD != "" {
		blocks = append(blocks, "## Section 301 Actions\n\n"+tableMD)
	}
	if bodyMD != "" {
		blocks = append(blocks, bodyMD)
	} else if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records: []map[string]any{{
			"source": "ustr-301",
			"title":  title,
			"url":    baseURL,
		}},
		Total:     wave3TradeIntPtr(1),
		Returned:  wave3TradeIntPtr(1),
		Truncated: wave3TradeBoolPtr(false),
	}
}

func wave3TradeFormatUSTR301RSS(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	lower := asciiLowerExtractString(rawBody)
	if strings.Contains(lower, "<html") && !strings.Contains(lower, "<rss") && !strings.Contains(lower, "<feed") {
		return nil, false
	}
	itemTag := "item"
	if !strings.Contains(lower, "<item") && strings.Contains(lower, "<entry") {
		itemTag = "entry"
	}
	items := findAllLinearElementInnersGo(rawBody, itemTag, 60)
	if len(items) == 0 {
		return nil, false
	}

	channelTitle := "United States Trade Representative"
	if idx := indexFoldASCIIExtract(rawBody, "<"+itemTag); idx > 0 {
		head := rawBody[:idx]
		if ct := SanitizeSchemaPlainField(wave3TradeCleanText(extractXMLTagTextGo(head, "title")), 200); ct != "" {
			channelTitle = ct
		}
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)
	for _, it := range items {
		if len(recs) >= wave3TradeMaxRecords {
			break
		}
		iTitle := SanitizeSchemaPlainField(wave3TradeCleanText(extractXMLTagTextGo(it, "title")), 240)
		iLink := SanitizeSchemaHTTPSURL(wave3TradeCleanText(extractXMLTagTextGo(it, "link")), origURL)
		iDate := wave3TradeNormalizeDate(wave3TradeCleanText(wave3TradeFirstNonEmpty(
			extractXMLTagTextGo(it, "pubDate"),
			extractXMLTagTextGo(it, "updated"),
			extractXMLTagTextGo(it, "dc:date"),
		)))
		iDesc := SanitizeSchemaPlainField(wave3TradeCleanText(wave3TradeFirstNonEmpty(
			extractXMLTagTextGo(it, "description"),
			extractXMLTagTextGo(it, "summary"),
		)), 240)
		if iTitle == "" {
			continue
		}
		rec := map[string]any{
			"source": "ustr-301",
			"title":  iTitle,
		}
		if iLink != "" {
			rec["url"] = iLink
			if !seen[iLink] {
				seen[iLink] = true
				links = append(links, iLink)
			}
		}
		if iDate != "" {
			rec["publishedAt"] = iDate
		}
		if iDesc != "" {
			rec["description"] = iDesc
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave3TradeFirstNonEmpty(iDate, "-"),
			iTitle,
			wave3TradeFirstNonEmpty(iDesc, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := fmt.Sprintf("%s (%d items)", channelTitle, len(items))
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		"## Feed Items\n\n" + formatDeclarativeGFMTable([]string{"Date", "Title", "Summary"}, rows),
	}
	truncated := len(items) > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave3TradeIntPtr(len(items)),
		Returned:  wave3TradeIntPtr(len(recs)),
		Truncated: wave3TradeBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #275 Trade.gov Consolidated Screening List JSON & HTML ───────────────────────────────────────

func wave3TradeFormatTradeGovCSLJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3TradeIsGenericJSONError(obj) {
		return nil, false
	}
	results, okRes := obj["results"].([]any)
	if !okRes || len(results) == 0 {
		return nil, false
	}
	totalCount := len(results)
	if tf, okT := wave3TradeFloatVal(obj["total"]); okT && int(tf) > totalCount {
		totalCount = int(tf)
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, it := range results {
		if len(recs) >= wave3TradeMaxRecords {
			break
		}
		m, okM := it.(map[string]any)
		if !okM {
			continue
		}
		name := wave3TradePlain(m["name"], 200)
		src := wave3TradePlain(m["source"], 160)
		entType := wave3TradePlain(m["type"], 64)
		entNum := wave3TradeFirstNonEmpty(
			wave3TradePlain(m["entity_number"], 64),
			wave3TradePlain(m["id"], 64),
		)
		if name == "" && entNum == "" {
			continue
		}

		var programs []string
		if pArr, okP := m["programs"].([]any); okP {
			for _, pv := range pArr {
				if ps := wave3TradePlain(pv, 48); ps != "" {
					programs = append(programs, ps)
				}
				if len(programs) >= 4 {
					break
				}
			}
		}

		var altNames []string
		if aArr, okA := m["alt_names"].([]any); okA {
			for _, av := range aArr {
				if as := wave3TradePlain(av, 120); as != "" {
					altNames = append(altNames, as)
				}
				if len(altNames) >= 4 {
					break
				}
			}
		}

		var countries []string
		seenCountry := make(map[string]bool)
		if addrArr, okAddr := m["addresses"].([]any); okAddr {
			for _, adv := range addrArr {
				am, okAM := adv.(map[string]any)
				if !okAM {
					continue
				}
				if c := wave3TradePlain(am["country"], 16); c != "" && !seenCountry[c] {
					seenCountry[c] = true
					countries = append(countries, c)
				}
			}
		}

		srcURL := SanitizeSchemaHTTPSURL(m["source_information_url"], origURL)
		if srcURL == "" {
			srcURL = SanitizeSchemaHTTPSURL(m["source_list_url"], origURL)
		}
		if srcURL != "" && !seen[srcURL] {
			seen[srcURL] = true
			links = append(links, srcURL)
		}

		rec := map[string]any{
			"source": "trade-gov-csl",
			"name":   name,
		}
		if src != "" {
			rec["listSource"] = src
		}
		if entType != "" {
			rec["type"] = entType
		}
		if entNum != "" {
			rec["id"] = entNum
		}
		if len(programs) > 0 {
			rec["programs"] = programs
		}
		if len(altNames) > 0 {
			rec["altNames"] = altNames
		}
		if len(countries) > 0 {
			rec["countries"] = countries
		}
		if srcURL != "" {
			rec["url"] = srcURL
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave3TradeFirstNonEmpty(name, "-"),
			wave3TradeFirstNonEmpty(src, "-"),
			wave3TradeFirstNonEmpty(entType, "-"),
			wave3TradeFirstNonEmpty(strings.Join(programs, ", "), "-"),
			wave3TradeFirstNonEmpty(strings.Join(countries, ", "), "-"),
			wave3TradeFirstNonEmpty(entNum, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "Trade.gov Consolidated Screening List"
	if u, err := url.Parse(origURL); err == nil {
		if q := SanitizeSchemaPlainField(u.Query().Get("q"), 80); q != "" {
			title = fmt.Sprintf("Trade.gov CSL Search: %s", q)
		} else if nm := SanitizeSchemaPlainField(u.Query().Get("name"), 80); nm != "" {
			title = fmt.Sprintf("Trade.gov CSL Search: %s", nm)
		}
	}

	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d matching entities", len(recs), totalCount),
		"## Screening Matches\n\n" + formatDeclarativeGFMTable(
			[]string{"Name", "List Source", "Type", "Programs", "Country", "ID"},
			rows,
		),
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave3TradeIntPtr(totalCount),
		Returned:  wave3TradeIntPtr(len(recs)),
		Truncated: wave3TradeBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave3TradeExtractTradeGovCSLHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3TradeMaxHTMLBytes)
	title := wave3TradeExtractTitle(doc, rawHTML)
	if title == "" || wave3TradeIsNegativeTitle(title) {
		return nil
	}
	desc := wave3TradeExtractMetaDesc(rawHTML)
	paras := wave3TradeExtractParagraphs(doc, 10)
	tableMD, _ := wave3TradeExtractTableBlock(doc)

	var links []string
	seenLinks := make(map[string]bool)
	wave3TradeAddLink(&links, seenLinks, baseURL, baseURL)
	var downloadBullets []string
	for _, lk := range wave3TradeExtractLinksFromHTML(rawHTML, baseURL, 24) {
		lu := strings.ToLower(lk.URL)
		if strings.Contains(lu, "consolidated") || strings.Contains(lu, "csl") ||
			strings.HasSuffix(lu, ".csv") || strings.HasSuffix(lu, ".tsv") || strings.HasSuffix(lu, ".json") {
			wave3TradeAddLink(&links, seenLinks, lk.URL, baseURL)
			if len(downloadBullets) < 8 {
				downloadBullets = append(downloadBullets, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(lk.Text), lk.URL))
			}
		}
	}

	if desc == "" && tableMD == "" && len(paras) == 0 && len(downloadBullets) == 0 {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(downloadBullets) > 0 {
		blocks = append(blocks, "## Screening Resources\n\n"+strings.Join(downloadBullets, "\n"))
	}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records: []map[string]any{{
			"source": "trade-gov-csl",
			"title":  title,
			"url":    baseURL,
		}},
		Total:     wave3TradeIntPtr(1),
		Returned:  wave3TradeIntPtr(1),
		Truncated: wave3TradeBoolPtr(false),
	}
}

// ── #276 OFAC SDN Bounded Streaming XML & HTML ───────────────────────────────────────────────────

func indexOFACSDNOpenGo(s string) int {
	const needle = "<sdnentry"
	n := len(s)
	limit := n - len(needle)
	pos := 0
	for pos <= limit {
		rel := strings.IndexByte(s[pos:limit+1], '<')
		if rel < 0 {
			return -1
		}
		cand := pos + rel
		c1 := s[cand+1]
		if c1 == 's' || c1 == 'S' {
			if asciiLowerExtractByte(s[cand+2]) == 'd' &&
				asciiLowerExtractByte(s[cand+3]) == 'n' &&
				asciiLowerExtractByte(s[cand+4]) == 'e' &&
				asciiLowerExtractByte(s[cand+5]) == 'n' &&
				asciiLowerExtractByte(s[cand+6]) == 't' &&
				asciiLowerExtractByte(s[cand+7]) == 'r' &&
				asciiLowerExtractByte(s[cand+8]) == 'y' {
				return cand
			}
		}
		pos = cand + 1
	}
	return -1
}

func indexOFACSDNCloseGo(s string) int {
	const needle = "</sdnentry>"
	n := len(s)
	limit := n - len(needle)
	pos := 0
	for pos <= limit {
		rel := strings.Index(s[pos:], "</")
		if rel < 0 {
			return -1
		}
		cand := pos + rel
		if cand > limit {
			return -1
		}
		c2 := s[cand+2]
		if c2 == 's' || c2 == 'S' {
			if asciiLowerExtractByte(s[cand+3]) == 'd' &&
				asciiLowerExtractByte(s[cand+4]) == 'n' &&
				asciiLowerExtractByte(s[cand+5]) == 'e' &&
				asciiLowerExtractByte(s[cand+6]) == 'n' &&
				asciiLowerExtractByte(s[cand+7]) == 't' &&
				asciiLowerExtractByte(s[cand+8]) == 'r' &&
				asciiLowerExtractByte(s[cand+9]) == 'y' &&
				s[cand+10] == '>' {
				return cand
			}
		}
		pos = cand + 2
	}
	return -1
}

func wave3TradeFormatOFACSDNXML(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	probe := rawBody
	if len(probe) > 8192 {
		probe = probe[:8192]
	}
	probeLower := asciiLowerExtractString(probe)
	if strings.Contains(probeLower, "<html") ||
		strings.Contains(probeLower, "<!doctype html") ||
		strings.Contains(probeLower, "access denied") ||
		strings.Contains(probeLower, "page not found") {
		return nil, false
	}
	if !strings.Contains(probeLower, "<sdnlist") && !strings.Contains(probeLower, "<sdnentry") {
		return nil, false
	}

	pubInfo := ""
	pos := 0
	if inner, endPos, ok := findLinearElementInnerGo(probe, "publshinformation", 0); ok {
		pubInfo = inner
		pos = endPos
	} else if inner, endPos, ok := findLinearElementInnerGo(probe, "publishinformation", 0); ok {
		pubInfo = inner
		pos = endPos
	}
	pubDate := ""
	declaredTotal := 0
	if pubInfo != "" {
		pubDate = wave3TradeNormalizeDate(wave3TradeCleanText(extractXMLTagTextGo(pubInfo, "Publish_Date")))
		if rcStr := wave3TradeCleanText(extractXMLTagTextGo(pubInfo, "Record_Count")); rcStr != "" {
			if rc, err := strconv.Atoi(rcStr); err == nil && rc > 0 {
				declaredTotal = rc
			}
		}
	}

	// Bounded linear scan of complete <sdnEntry>...</sdnEntry> elements.
	// Stops cleanly before any partial/truncated trailing <sdnEntry> at the Range boundary.
	var recs []map[string]any
	var rows [][]string
	truncatedTail := false
	for len(recs) < wave3TradeMaxOFACRecords && pos < len(rawBody) {
		relOpen := indexOFACSDNOpenGo(rawBody[pos:])
		if relOpen < 0 {
			break
		}
		openStart := pos + relOpen
		afterName := openStart + len("<sdnEntry")
		if afterName >= len(rawBody) {
			truncatedTail = true
			break
		}
		ch := rawBody[afterName]
		if ch != '>' && ch != ' ' && ch != '\t' && ch != '\r' && ch != '\n' {
			pos = afterName
			continue
		}
		gtRel := strings.IndexByte(rawBody[afterName:], '>')
		if gtRel < 0 {
			truncatedTail = true
			break
		}
		bodyStart := afterName + gtRel + 1
		closeRel := indexOFACSDNCloseGo(rawBody[bodyStart:])
		if closeRel < 0 {
			// Truncated trailing entry at 2 MiB byte boundary — stop cleanly.
			truncatedTail = true
			break
		}
		entryXML := rawBody[bodyStart : bodyStart+closeRel]
		pos = bodyStart + closeRel + len("</sdnEntry>")

		uid := SanitizeSchemaPlainField(wave3TradeCleanText(extractXMLTagTextGo(entryXML, "uid")), 32)
		firstName := SanitizeSchemaPlainField(wave3TradeCleanText(extractXMLTagTextGo(entryXML, "firstName")), 120)
		lastName := SanitizeSchemaPlainField(wave3TradeCleanText(extractXMLTagTextGo(entryXML, "lastName")), 160)
		fullName := strings.TrimSpace(strings.TrimSpace(firstName + " " + lastName))
		sdnType := SanitizeSchemaPlainField(wave3TradeCleanText(extractXMLTagTextGo(entryXML, "sdnType")), 48)
		if fullName == "" && uid == "" {
			continue
		}

		var programs []string
		seenProg := make(map[string]bool)
		if progList, _, okP := findLinearElementInnerGo(entryXML, "programlist", 0); okP {
			for _, pInner := range findAllLinearElementInnersGo(progList, "program", 8) {
				p := SanitizeSchemaPlainField(wave3TradeCleanText(pInner), 48)
				if p != "" && !seenProg[p] {
					seenProg[p] = true
					programs = append(programs, p)
				}
			}
		}

		var akas []string
		if akaList, _, okA := findLinearElementInnerGo(entryXML, "akalist", 0); okA {
			for _, aInner := range findAllLinearElementInnersGo(akaList, "aka", 4) {
				af := SanitizeSchemaPlainField(wave3TradeCleanText(extractXMLTagTextGo(aInner, "firstName")), 80)
				al := SanitizeSchemaPlainField(wave3TradeCleanText(extractXMLTagTextGo(aInner, "lastName")), 100)
				aName := strings.TrimSpace(strings.TrimSpace(af + " " + al))
				if aName != "" {
					akas = append(akas, aName)
				}
			}
		}

		var countries []string
		seenCountry := make(map[string]bool)
		if addrList, _, okAddr := findLinearElementInnerGo(entryXML, "addresslist", 0); okAddr {
			for _, addrInner := range findAllLinearElementInnersGo(addrList, "address", 4) {
				country := SanitizeSchemaPlainField(wave3TradeCleanText(extractXMLTagTextGo(addrInner, "country")), 64)
				if country != "" && !seenCountry[country] {
					seenCountry[country] = true
					countries = append(countries, country)
				}
			}
		}

		rec := map[string]any{
			"source": "ofac-sdn",
			"uid":    uid,
			"name":   fullName,
		}
		if sdnType != "" {
			rec["sdnType"] = sdnType
		}
		if len(programs) > 0 {
			rec["programs"] = programs
		}
		if len(akas) > 0 {
			rec["aliases"] = akas
		}
		if len(countries) > 0 {
			rec["countries"] = countries
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave3TradeFirstNonEmpty(uid, "-"),
			wave3TradeFirstNonEmpty(fullName, "-"),
			wave3TradeFirstNonEmpty(sdnType, "-"),
			wave3TradeFirstNonEmpty(strings.Join(programs, ", "), "-"),
			wave3TradeFirstNonEmpty(strings.Join(countries, ", "), "-"),
		})
	}

	if len(recs) == 0 {
		return nil, false
	}

	totalCount := len(recs)
	if declaredTotal > totalCount {
		totalCount = declaredTotal
	} else if pos < len(rawBody) && indexOFACSDNOpenGo(rawBody[pos:]) >= 0 {
		totalCount = len(recs) + 1
	}

	title := "OFAC Specially Designated Nationals (SDN) List"
	var bullets []string
	if pubDate != "" {
		bullets = append(bullets, "- **Published Date**: "+pubDate)
	}
	if declaredTotal > 0 {
		bullets = append(bullets, fmt.Sprintf("- **Declared Record Count**: %d", declaredTotal))
	}
	bullets = append(bullets, fmt.Sprintf("- **Returned Sample**: %d complete entries", len(recs)))
	if truncatedTail {
		bullets = append(bullets, "- **Bounded Scan**: Stopped cleanly before truncated trailing `<sdnEntry>`")
	}

	blocks := []string{
		"# " + title,
		strings.Join(bullets, "\n"),
		"## SDN Entries\n\n" + formatDeclarativeGFMTable(
			[]string{"UID", "Name", "Type", "Programs", "Countries"},
			rows,
		),
	}
	truncated := totalCount > len(recs) || truncatedTail
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     []string{origURL},
		Records:   recs,
		Total:     wave3TradeIntPtr(totalCount),
		Returned:  wave3TradeIntPtr(len(recs)),
		Truncated: wave3TradeBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave3TradeExtractOFACHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3TradeMaxHTMLBytes)
	title := wave3TradeExtractTitle(doc, rawHTML)
	if title == "" || wave3TradeIsNegativeTitle(title) {
		return nil
	}
	desc := wave3TradeExtractMetaDesc(rawHTML)
	tableMD, _ := wave3TradeExtractTableBlock(doc)
	paras := wave3TradeExtractParagraphs(doc, 10)

	var links []string
	seen := make(map[string]bool)
	wave3TradeAddLink(&links, seen, baseURL, baseURL)
	var actionBullets []string
	for _, lk := range wave3TradeExtractLinksFromHTML(rawHTML, baseURL, 25) {
		lu := strings.ToLower(lk.URL)
		if strings.Contains(lu, "/recent-actions/") || strings.Contains(lu, "/sanctions-programs") {
			wave3TradeAddLink(&links, seen, lk.URL, baseURL)
			if len(actionBullets) < 12 {
				actionBullets = append(actionBullets, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(lk.Text), lk.URL))
			}
		}
	}

	if desc == "" && tableMD == "" && len(paras) == 0 && len(actionBullets) == 0 {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(actionBullets) > 0 {
		blocks = append(blocks, "## Sanctions Actions & Programs\n\n"+strings.Join(actionBullets, "\n"))
	}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records: []map[string]any{{
			"source": "ofac-sdn",
			"title":  title,
			"url":    baseURL,
		}},
		Total:     wave3TradeIntPtr(1),
		Returned:  wave3TradeIntPtr(1),
		Truncated: wave3TradeBoolPtr(false),
	}
}

// ── #277 BIS Entity List / EAR HTML ──────────────────────────────────────────────────────────────

func wave3TradeExtractBISEntityListHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3TradeMaxHTMLBytes)
	title := wave3TradeExtractTitle(doc, rawHTML)
	if title == "" || wave3TradeIsNegativeTitle(title) {
		return nil
	}
	desc := wave3TradeExtractMetaDesc(rawHTML)
	tableMD, _ := wave3TradeExtractTableBlock(doc)

	mainFrag := ""
	if inner, ok := findElementInnerLinearDeclHTML(rawHTML, "main", nil, 0); ok {
		mainFrag = inner
	} else if inner, ok := findElementInnerLinearDeclHTML(rawHTML, "article", nil, 0); ok {
		mainFrag = inner
	}
	mainMD := wave3TradeFragToMD(mainFrag, baseURL)
	paras := wave3TradeExtractParagraphs(doc, 10)

	// Next.js __NEXT_DATA__ supplemental metadata if DOM paragraphs are light
	nextSummary := ""
	if m := wave3TradeRxNextData.FindStringSubmatch(rawHTML); len(m) >= 2 {
		if parsed, ok := decodeJSONWithNumbers([]byte(strings.TrimSpace(m[1]))); ok {
			if root := mapFieldMap(parsed, "props", "pageProps"); root != nil {
				for _, k := range []string{"summary", "description", "body", "subtitle"} {
					if v := wave3TradePlain(root[k], 600); v != "" {
						nextSummary = v
						break
					}
				}
			}
		}
	}

	if desc == "" && tableMD == "" && mainMD == "" && len(paras) == 0 && nextSummary == "" {
		return nil
	}

	var links []string
	seen := make(map[string]bool)
	wave3TradeAddLink(&links, seen, baseURL, baseURL)
	for _, lk := range wave3TradeExtractLinksFromHTML(rawHTML, baseURL, 24) {
		lu := strings.ToLower(lk.URL)
		if strings.Contains(lu, "/regulations/") || strings.Contains(lu, "744") || strings.Contains(lu, "csl-search") {
			wave3TradeAddLink(&links, seen, lk.URL, baseURL)
		}
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if nextSummary != "" && nextSummary != desc {
		blocks = append(blocks, nextSummary)
	}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	}
	if mainMD != "" {
		blocks = append(blocks, mainMD)
	} else if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records: []map[string]any{{
			"source": "bis-entity-list",
			"title":  title,
			"url":    baseURL,
		}},
		Total:     wave3TradeIntPtr(1),
		Returned:  wave3TradeIntPtr(1),
		Truncated: wave3TradeBoolPtr(false),
	}
}

func mapFieldMap(v any, keys ...string) map[string]any {
	cur := v
	for _, k := range keys {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[k]
	}
	m, _ := cur.(map[string]any)
	return m
}

// ── #278 FDA Import Alerts & USDA APHIS HTML ─────────────────────────────────────────────────────

func wave3TradeExtractImportAlertsHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3TradeMaxHTMLBytes)
	title := wave3TradeExtractTitle(doc, rawHTML)
	if title == "" || wave3TradeIsNegativeTitle(title) {
		return nil
	}
	desc := wave3TradeExtractMetaDesc(rawHTML)
	tableMD, tableRows := wave3TradeExtractTableBlock(doc)
	paras := wave3TradeExtractParagraphs(doc, 10)

	isFDA := strings.Contains(urlLower, "accessdata.fda.gov") || strings.Contains(probeLower, "cms_ia") || strings.Contains(probeLower, "import alert #")
	var bullets []string
	var pubDate string
	var alertNum, alertType, alertName string

	if isFDA {
		// Parse FDA structured labels ("Import Alert #", "Published Date:", "Type:", "Import Alert Name:", "Reason for Alert:")
		fullText := wave3TradeCleanText(doc.Text("body"))
		if fullText == "" {
			fullText = wave3TradeCleanText(rawHTML)
		}
		locs := wave3TradeRxFDAField.FindAllStringSubmatchIndex(fullText, 10)
		for i, loc := range locs {
			if len(loc) < 4 {
				continue
			}
			label := strings.TrimSpace(fullText[loc[2]:loc[3]])
			valStart := loc[1]
			valEnd := len(fullText)
			if i+1 < len(locs) {
				valEnd = locs[i+1][0]
			}
			if valEnd-valStart > 500 {
				valEnd = valStart + 500
			}
			val := SanitizeSchemaPlainField(fullText[valStart:valEnd], 400)
			if val == "" {
				continue
			}
			lowLabel := strings.ToLower(label)
			switch {
			case strings.Contains(lowLabel, "import alert #"):
				alertNum = val
				bullets = append(bullets, "- **Import Alert #**: `"+val+"`")
			case strings.Contains(lowLabel, "published date"):
				pubDate = wave3TradeNormalizeDate(val)
				bullets = append(bullets, "- **Published Date**: "+pubDate)
			case lowLabel == "type":
				alertType = val
				bullets = append(bullets, "- **Type**: "+val)
			case strings.Contains(lowLabel, "import alert name"):
				alertName = val
				bullets = append(bullets, "- **Import Alert Name**: "+val)
			case strings.Contains(lowLabel, "reason for alert"):
				bullets = append(bullets, "- **Reason for Alert**: "+val)
			}
		}
	} else {
		// APHIS Article JSON-LD metadata
		for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 12) {
			if pubDate == "" {
				pubDate = wave3TradeNormalizeDate(wave3TradePlain(ld["datePublished"], 48))
			}
			if desc == "" {
				desc = wave3TradePlain(ld["description"], 600)
			}
		}
		if pubDate != "" {
			bullets = append(bullets, "- **Published Date**: "+pubDate)
		}
	}

	var links []string
	seen := make(map[string]bool)
	wave3TradeAddLink(&links, seen, baseURL, baseURL)
	var itemBullets []string
	for _, lk := range wave3TradeExtractLinksFromHTML(rawHTML, baseURL, 25) {
		lu := strings.ToLower(lk.URL)
		if strings.Contains(lu, "importalert_") || strings.Contains(lu, "import") || strings.Contains(lu, "manual") {
			wave3TradeAddLink(&links, seen, lk.URL, baseURL)
			if len(itemBullets) < 12 && tableMD == "" {
				itemBullets = append(itemBullets, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(lk.Text), lk.URL))
			}
		}
	}

	if desc == "" && tableMD == "" && len(paras) == 0 && len(bullets) == 0 && len(itemBullets) == 0 {
		return nil
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	} else if len(itemBullets) > 0 {
		blocks = append(blocks, "## Import Resources\n\n"+strings.Join(itemBullets, "\n"))
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}

	rec := map[string]any{
		"source": "import-alerts-aphis-fda",
		"title":  title,
		"url":    baseURL,
	}
	if alertNum != "" {
		rec["alertNumber"] = alertNum
	}
	if alertType != "" {
		rec["alertType"] = alertType
	}
	if alertName != "" {
		rec["alertName"] = alertName
	}
	if pubDate != "" {
		rec["publishedDate"] = pubDate
	}
	if len(tableRows) > 0 {
		rec["rowCount"] = len(tableRows)
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3TradeIntPtr(1),
		Returned:      wave3TradeIntPtr(1),
		Truncated:     wave3TradeBoolPtr(false),
	}
}
