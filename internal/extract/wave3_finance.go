package extract

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	wave3FinanceMaxHTMLBytes = 2 * 1024 * 1024
	wave3FinanceMaxJSONBytes = 4 * 1024 * 1024
	wave3FinanceMaxTextBytes = 2 * 1024 * 1024
	wave3FinanceMaxRecords   = 25
)

var (
	wave3FinRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|403\s+forbidden|forbidden|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|blocked)(?:\b|$)`)
	wave3FinRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3FinRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:400|401|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|runtime\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:400|401|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:400|401|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3FinRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|log\s*in|sign\s*in|emma|msrb\s+emma|ffiec\s+cdr|federal\s+reserve)$`)
	wave3FinRxHTMLTag       = newLazyRegexp(`<[^>]+>`)
	wave3FinRxSpace         = newLazyRegexp(`[ \t\r\n]+`)
	wave3FinRxTitleTag      = newLazyRegexp(`(?is)<title\b[^>]*>(.*?)</title>`)
	wave3FinRxMetaTag       = newLazyRegexp(`(?is)<meta\b[^>]*>`)
	wave3FinRxISODate       = newLazyRegexp(`^\d{4}(?:-\d{2}(?:-\d{2})?)?$`)
	wave3FinRxSlashDate     = newLazyRegexp(`^\d{1,2}/\d{1,2}/\d{4}$`)
	wave3FinRxCUSIP         = newLazyRegexp(`\b([0-9A-Z]{6}[0-9A-Z*@#]{2}[0-9])\b`)
	wave3FinRxCUSIPLabeled  = newLazyRegexp(`(?i)\bCUSIP\s*(?:No\.?|Number|#|:)?\s*([0-9A-Za-z]{9})\b`)
	wave3FinRxCoupon        = newLazyRegexp(`(?i)\b(?:coupon(?:\s+rate)?|interest\s+rate)\s*:?\s*([0-9]+(?:\.[0-9]+)?\s*%)`)
	wave3FinRxMaturity      = newLazyRegexp(`(?i)\bmaturity\s+date\s*:?\s*([A-Za-z0-9,/\- ]{4,32})`)
	wave3FinRxDatedDate     = newLazyRegexp(`(?i)\bdated\s+date\s*:?\s*([A-Za-z0-9,/\- ]{4,32})`)
	wave3FinRxAmount        = newLazyRegexp(`(?i)\b(?:par\s+amount|offering\s+amount|principal\s+amount|issue\s+amount)\s*:?\s*(\$[0-9][0-9,]*(?:\.[0-9]{1,2})?)`)
)

// registerBuiltinHTMLModesWave3Finance registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Finance() {
	registerWave3FinanceHTMLModes()
}

// RegisterWave3FinanceHTMLModes registers all Category S Finance & Market Data HTML modes lazily.
func RegisterWave3FinanceHTMLModes() {
	registerWave3FinanceHTMLModes()
}

func registerWave3FinanceHTMLModes() {
	for _, mode := range []string{
		"fed_h15_html",
		"msrb_emma_html",
		"ffiec_cdr_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3FinanceRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3FinanceHTMLMode reports whether mode is one of the Category S HTML modes (#387, #391, #392).
func IsWave3FinanceHTMLMode(mode string) bool {
	switch mode {
	case "fed_h15_html",
		"msrb_emma_html",
		"ffiec_cdr_html":
		return true
	default:
		return false
	}
}

// IsWave3FinanceJSONMode reports whether mode is one of the Category S JSON formatters (#388, #389, #390, #392).
func IsWave3FinanceJSONMode(mode string) bool {
	switch mode {
	case "nasdaq_data_link_json",
		"market_quotes_json",
		"sec_xbrl_frames_json",
		"ffiec_cdr_json":
		return true
	default:
		return false
	}
}

// IsWave3FinanceTextMode reports whether mode is one of the Category S text/CSV formatters (#387).
func IsWave3FinanceTextMode(mode string) bool {
	return mode == "fed_h15_csv"
}

func wave3FinDefaultExtractorID(mode string) string {
	switch mode {
	case "fed_h15_csv", "fed_h15_html":
		return "fed-h15-datadownload"
	case "nasdaq_data_link_json":
		return "nasdaq-data-link"
	case "market_quotes_json":
		return "market-quotes-pack"
	case "sec_xbrl_frames_json":
		return "sec-xbrl-frames"
	case "msrb_emma_html":
		return "msrb-emma"
	case "ffiec_cdr_html", "ffiec_cdr_json":
		return "ffiec-cdr"
	default:
		return ""
	}
}

// Wave3FinanceRunHTML executes a Category S HTML extractor and returns DeclarativePostFetchResult.
func Wave3FinanceRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3FinanceHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3FinanceMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3FinanceMaxHTMLBytes)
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

	if !wave3FinMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if wave3FinHasCommonNegativeShell(rawHTML, probeLower, urlLower) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3FinDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "fed_h15_html":
		res = wave3FinExtractFedH15HTML(rawHTML, baseURL, extractorID)
	case "msrb_emma_html":
		res = wave3FinExtractMSRBEmmaHTML(rawHTML, baseURL, extractorID)
	case "ffiec_cdr_html":
		res = wave3FinExtractFFIECCDRHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3FinFinalizePostFetch(res)
}

// RunWave3FinanceHTMLMode executes a Category S HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3FinanceHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3FinanceRunHTML(mode, rawHTML, baseURL, wave3FinDefaultExtractorID(mode))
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

// FormatWave3FinanceJSONDoc formats a Category S JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3FinanceJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3FinanceJSONMode(mode) || len(raw) == 0 || len(raw) > wave3FinanceMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	if mode == "sec_xbrl_frames_json" && trimmed[0] == '{' && len(trimmed) > 65_536 {
		headProbe := trimmed
		if len(headProbe) > 16_384 {
			headProbe = headProbe[:16_384]
		}
		if bytes.Contains(headProbe, []byte(`"facts"`)) && !bytes.Contains(headProbe, []byte(`"data"`)) {
			if doc, handled := wave3FinFormatSECCompanyFactsStream(trimmed, origURL); handled && doc != nil && strings.TrimSpace(doc.Markdown) != "" {
				return wave3FinFinalizeDoc(doc), true
			}
		}
	}
	parsed, ok := decodeJSONWithNumbers(trimmed)
	if !ok || parsed == nil {
		return nil, false
	}
	if obj, isObj := parsed.(map[string]any); isObj {
		if wave3FinIsGenericJSONError(obj) {
			return nil, false
		}
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "nasdaq_data_link_json":
		doc, handled = wave3FinFormatNasdaqDataLinkJSON(parsed, origURL)
	case "market_quotes_json":
		doc, handled = wave3FinFormatMarketQuotesJSON(parsed, origURL)
	case "sec_xbrl_frames_json":
		doc, handled = wave3FinFormatSECXBRLFramesJSON(parsed, origURL)
	case "ffiec_cdr_json":
		doc, handled = wave3FinFormatFFIECCDRJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3FinFinalizeDoc(doc), true
}

// FormatWave3FinanceJSONMode formats a Category S JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3FinanceJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3FinanceJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3FinanceTextDoc formats a Category S text/CSV twin payload (`fed_h15_csv`).
func FormatWave3FinanceTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3FinanceTextMode(mode) || len(rawBody) == 0 {
		return nil, false
	}
	if len(rawBody) > wave3FinanceMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, wave3FinanceMaxTextBytes)
	}
	doc, handled := wave3FinFormatFedH15CSV(rawBody, origURL)
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3FinFinalizeDoc(doc), true
}

// FormatWave3FinanceTextMode formats a Category S text/CSV payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3FinanceTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3FinanceTextDoc(mode, rawBody, params, origURL)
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

func wave3FinMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "fed_h15_html":
		return strings.Contains(urlLower, "federalreserve.gov") ||
			strings.Contains(probeLower, "h15table") ||
			strings.Contains(probeLower, "selected interest rates") ||
			strings.Contains(probeLower, "federal reserve") ||
			strings.Contains(probeLower, "datadownload")
	case "msrb_emma_html":
		return strings.Contains(urlLower, "msrb.org") ||
			strings.Contains(probeLower, "emma.msrb.org") ||
			strings.Contains(probeLower, "municipal securities rulemaking board") ||
			strings.Contains(probeLower, "cusip") ||
			strings.Contains(probeLower, "official statement")
	case "ffiec_cdr_html":
		return strings.Contains(urlLower, "cdr.ffiec.gov") ||
			strings.Contains(probeLower, "central data repository") ||
			strings.Contains(probeLower, "ffiec") ||
			strings.Contains(probeLower, "managefacsimiles") ||
			strings.Contains(probeLower, "downloadbulkdata") ||
			strings.Contains(probeLower, "ubpr")
	default:
		return false
	}
}

func wave3FinIsNegativeURL(urlLower string) bool {
	if urlLower == "" {
		return false
	}
	if strings.Contains(urlLower, "/404") ||
		strings.Contains(urlLower, "/not-found") ||
		strings.Contains(urlLower, "/page-not-found") ||
		strings.Contains(urlLower, "/maintenance") ||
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

func wave3FinIsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave3FinRxNotFoundTitle.MatchString(t) ||
		wave3FinRxMaintTitle.MatchString(t) ||
		wave3FinRxErrorTitle.MatchString(t)
}

func wave3FinExtractTitleBounded(rawHTML string) string {
	head := rawHTML
	if len(head) > 65536 {
		head = head[:65536]
	}
	if indexFoldASCIIExtract(head, "<title") < 0 {
		return ""
	}
	if m := wave3FinRxTitleTag.FindStringSubmatch(head); len(m) >= 2 {
		return wave3FinCleanText(m[1])
	}
	return ""
}

func wave3FinExtractMetaBounded(rawHTML, targetKey string) string {
	head := rawHTML
	if len(head) > 65536 {
		head = head[:65536]
	}
	if indexFoldASCIIExtract(head, "<meta") < 0 || indexFoldASCIIExtract(head, strings.ToLower(targetKey)) < 0 {
		return ""
	}
	for _, tag := range wave3FinRxMetaTag.FindAllString(head, 80) {
		attrs := parseHTMLTagAttrsGo(tag)
		k := strings.ToLower(wave3FinFirstNonEmpty(attrs["property"], attrs["name"]))
		if strings.EqualFold(k, targetKey) {
			if c := strings.TrimSpace(attrs["content"]); c != "" {
				return stdhtml.UnescapeString(c)
			}
		}
	}
	return ""
}

func wave3FinHasCommonNegativeShell(rawHTML, probeLower, urlLower string) bool {
	if wave3FinIsNegativeURL(urlLower) {
		return true
	}
	for _, marker := range []string{
		"awselb/2.0",
		"403 forbidden",
		"cf-browser-verification",
		"cf-mitigated",
		"_cf_chl_opt",
		"cf_chl_opt",
		"attention required! | cloudflare",
		"just a moment...",
		"checking your browser",
		"errors.edgesuite.net",
		"error from cloudfront",
		"the request could not be satisfied",
		"you don't have permission to access",
		"the requested url was rejected",
		"your support id is",
		"_incapsula_resource",
		"incapsula incident",
		"scheduled maintenance",
		"down for maintenance",
		"temporarily unavailable",
		"site maintenance",
		"server error in '/' application",
		"runtime error",
		"you must log in to continue",
		`id="login_form"`,
	} {
		if strings.Contains(probeLower, marker) {
			return true
		}
	}

	title := wave3FinExtractTitleBounded(rawHTML)
	if wave3FinIsNegativeTitle(title) {
		return true
	}
	if canon := strings.ToLower(wave3FinExtractMetaBounded(rawHTML, "og:url")); strings.HasSuffix(canon, "/404") || strings.Contains(canon, "/404?") {
		return true
	}

	rawLower := probeLower
	if len(rawHTML) > len(probeLower) && len(rawHTML) <= 256*1024 {
		rawLower = asciiLowerExtractString(rawHTML)
	}
	if (strings.Contains(rawLower, `type="password"`) || strings.Contains(rawLower, `type='password'`)) &&
		!strings.Contains(rawLower, "h15table") && !strings.Contains(rawLower, "cusip") {
		return true
	}

	hasRichMarkers := hasJSONLDScriptToken(rawLower) ||
		strings.Contains(rawLower, "<h1") ||
		strings.Contains(rawLower, "<article") ||
		strings.Contains(rawLower, "<table") ||
		strings.Contains(rawLower, "<select") ||
		strings.Contains(rawLower, "__next_data__")
	if !hasRichMarkers && len(rawHTML) > 65536 {
		tail := rawHTML[65536:]
		hasRichMarkers = indexFoldASCIIExtract(tail, "<h1") >= 0 ||
			indexFoldASCIIExtract(tail, "<table") >= 0 ||
			indexFoldASCIIExtract(tail, "application/ld+json") >= 0
	}
	if (strings.Contains(probeLower, "challenge-platform") || strings.Contains(probeLower, "cf-turnstile")) &&
		len(rawHTML) < 16384 && !hasRichMarkers {
		return true
	}
	if wave3HasEmptyRootDivShell(rawHTML, probeLower, true) && !hasRichMarkers {
		return true
	}
	return false
}

func wave3FinIsGenericJSONError(obj map[string]any) bool {
	if len(obj) == 0 {
		return true
	}
	if _, hasQuandlErr := obj["quandl_error"]; hasQuandlErr {
		return true
	}
	if _, hasErrMsg := obj["Error Message"]; hasErrMsg {
		return true
	}
	// Alpha Vantage rate-limit / notice payloads when no data keys exist
	if _, hasQuote := obj["Global Quote"]; !hasQuote {
		if info := wave3FinPlain(obj["Information"], 240); info != "" && len(obj) <= 2 {
			return true
		}
		if note := wave3FinPlain(obj["Note"], 240); note != "" && len(obj) <= 2 {
			return true
		}
	}
	if st := strings.ToUpper(wave3FinPlain(obj["status"], 40)); st == "ERROR" || st == "NOT_AUTHORIZED" || st == "NOT_FOUND" {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	for _, k := range []string{"error", "errors", "errorMessages", "error_message", "errorMessage", "errorCode", "error_description", "fault"} {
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
	for _, k := range []string{"error_code", "statusCode", "status_code"} {
		if f, ok := wave3FinFloatVal(obj[k]); ok && f >= 400 {
			return true
		}
	}
	for _, mk := range []string{"message", "detail", "Message"} {
		if msg := wave3FinPlain(obj[mk], 240); msg != "" && len(obj) <= 4 {
			lm := strings.ToLower(msg)
			if strings.Contains(lm, "not found") ||
				strings.Contains(lm, "unauthorized") ||
				strings.Contains(lm, "invalid") ||
				strings.Contains(lm, "forbidden") ||
				strings.Contains(lm, "supply a token") ||
				strings.Contains(lm, "not provided") ||
				strings.Contains(lm, "does not exist") ||
				strings.Contains(lm, "api key") ||
				strings.Contains(lm, "subscription") {
				return true
			}
		}
	}
	return false
}

func wave3FinIntPtr(n int) *int    { return &n }
func wave3FinBoolPtr(b bool) *bool { return &b }

func wave3FinFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave3FinanceMaxRecords {
		if doc.Total == nil {
			doc.Total = wave3FinIntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave3FinanceMaxRecords]
		doc.Returned = wave3FinIntPtr(len(doc.Records))
		doc.Truncated = wave3FinBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return nil
}

func wave3FinFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3FinanceMaxRecords {
		if res.Total == nil {
			res.Total = wave3FinIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3FinanceMaxRecords]
		res.Returned = wave3FinIntPtr(len(res.Records))
		res.Truncated = wave3FinBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3FinCleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = wave3FinRxHTMLTag.ReplaceAllString(s, " ")
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	s = wave3FinRxSpace.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func wave3FinPlain(v any, maxLen int) string {
	switch tv := v.(type) {
	case string:
		return SanitizeSchemaPlainField(wave3FinCleanText(tv), maxLen)
	case json.Number:
		return SanitizeSchemaPlainField(tv.String(), maxLen)
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		return SanitizeSchemaPlainField(strconv.FormatFloat(tv, 'f', -1, 64), maxLen)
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

func wave3FinFloatVal(v any) (float64, bool) {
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

func wave3FinFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3FinSafeHTTPSLink(raw, baseURL string) string {
	t := strings.TrimSpace(raw)
	if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(strings.ToLower(t), "javascript:") {
		return ""
	}
	if strings.HasPrefix(t, "https://") {
		if isSafePublicTwinURL(t) {
			return t
		}
		return ""
	}
	if baseURL != "" {
		bu, err := url.Parse(baseURL)
		if err == nil {
			ru, err2 := url.Parse(t)
			if err2 == nil {
				abs := bu.ResolveReference(ru).String()
				if isSafePublicTwinURL(abs) {
					return abs
				}
			}
		}
	}
	return ""
}

func wave3FinEscapeCell(s string) string {
	s = escapeDeclMarkdownBrackets(s)
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.TrimSpace(s)
}

func wave3FinBuildTable(headers []string, rows [][]string) string {
	if len(headers) == 0 || len(rows) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteByte('|')
	for _, h := range headers {
		sb.WriteByte(' ')
		sb.WriteString(wave3FinEscapeCell(h))
		sb.WriteString(" |")
	}
	sb.WriteByte('\n')
	sb.WriteByte('|')
	for range headers {
		sb.WriteString(" --- |")
	}
	sb.WriteByte('\n')
	for _, row := range rows {
		sb.WriteByte('|')
		for i := range headers {
			val := ""
			if i < len(row) {
				val = wave3FinEscapeCell(row[i])
			}
			sb.WriteByte(' ')
			sb.WriteString(val)
			sb.WriteString(" |")
		}
		sb.WriteByte('\n')
	}
	return strings.TrimRight(sb.String(), "\n")
}

func wave3FinSortedStringKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func wave3FinEpochMillisToISO(v any) string {
	f, ok := wave3FinFloatVal(v)
	if !ok || f <= 0 {
		return ""
	}
	sec := int64(f)
	if f > 1e11 {
		sec = int64(f / 1000)
	}
	t := time.Unix(sec, 0).UTC()
	if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
		return t.Format("2006-01-02")
	}
	return t.Format("2006-01-02T15:04:05Z")
}

func wave3FinIsValidDateToken(s string) bool {
	t := strings.TrimSpace(s)
	return wave3FinRxISODate.MatchString(t) || wave3FinRxSlashDate.MatchString(t)
}

// ── #387 Federal Reserve H.15 DataDownload (CSV + HTML) ──────────────────────────────────────────

func wave3FinFormatFedH15CSV(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawBody, "\xEF\xBB\xBF"))
	if trimmed == "" || trimmed[0] == '<' || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil, false
	}
	lowHead := trimmed
	if len(lowHead) > 1024 {
		lowHead = lowHead[:1024]
	}
	lowHeadLower := asciiLowerExtractString(lowHead)
	if strings.Contains(lowHeadLower, "<html") || strings.Contains(lowHeadLower, "<!doctype") {
		return nil, false
	}

	r := csv.NewReader(strings.NewReader(trimmed))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	records, err := r.ReadAll()
	if err != nil || len(records) < 2 {
		return nil, false
	}

	var seriesDescs []string
	var units []string
	var multipliers []string
	var currencies []string
	var uniqueIDs []string
	var timeHeaders []string
	dataStartIdx := -1
	hasH15Meta := false

	for idx, row := range records {
		if len(row) == 0 {
			continue
		}
		k := strings.TrimSpace(strings.TrimSuffix(row[0], ":"))
		kl := strings.ToLower(k)
		switch kl {
		case "series description":
			hasH15Meta = true
			for _, v := range row[1:] {
				seriesDescs = append(seriesDescs, SanitizeSchemaPlainField(v, 180))
			}
		case "unit":
			hasH15Meta = true
			for _, v := range row[1:] {
				units = append(units, SanitizeSchemaPlainField(v, 60))
			}
		case "multiplier":
			hasH15Meta = true
			for _, v := range row[1:] {
				multipliers = append(multipliers, SanitizeSchemaPlainField(v, 30))
			}
		case "currency":
			hasH15Meta = true
			for _, v := range row[1:] {
				currencies = append(currencies, SanitizeSchemaPlainField(v, 30))
			}
		case "unique identifier":
			hasH15Meta = true
			for _, v := range row[1:] {
				uniqueIDs = append(uniqueIDs, SanitizeSchemaPlainField(v, 80))
			}
		case "time period", "date":
			if kl == "time period" {
				hasH15Meta = true
			}
			for _, v := range row[1:] {
				timeHeaders = append(timeHeaders, SanitizeSchemaPlainField(v, 80))
			}
			dataStartIdx = idx + 1
		}
		if dataStartIdx >= 0 {
			break
		}
	}

	if !hasH15Meta || dataStartIdx < 0 || dataStartIdx >= len(records) {
		return nil, false
	}

	colNames := timeHeaders
	if len(colNames) == 0 {
		colNames = uniqueIDs
	}
	if len(colNames) == 0 {
		colNames = seriesDescs
	}
	if len(colNames) == 0 {
		return nil, false
	}
	if len(colNames) > 6 {
		colNames = colNames[:6]
	}

	type obsRow struct {
		date string
		vals []string
	}
	var allObs []obsRow
	for _, row := range records[dataStartIdx:] {
		if len(row) < 2 {
			continue
		}
		dt := strings.TrimSpace(row[0])
		if !wave3FinIsValidDateToken(dt) {
			continue
		}
		vals := make([]string, len(colNames))
		hasVal := false
		for ci := range colNames {
			if ci+1 < len(row) {
				v := SanitizeSchemaPlainField(row[ci+1], 40)
				if v != "" {
					vals[ci] = v
					hasVal = true
				}
			}
		}
		if hasVal {
			allObs = append(allObs, obsRow{date: dt, vals: vals})
		}
	}
	if len(allObs) == 0 {
		return nil, false
	}

	totalObs := len(allObs)
	truncated := false
	shownObs := allObs
	if len(shownObs) > wave3FinanceMaxRecords {
		// Keep the most recent 25 chronological observations.
		shownObs = shownObs[len(shownObs)-wave3FinanceMaxRecords:]
		truncated = true
	}

	title := "Federal Reserve H.15 Selected Interest Rates"
	if len(seriesDescs) == 1 && seriesDescs[0] != "" {
		title = "Federal Reserve H.15: " + seriesDescs[0]
	} else if len(uniqueIDs) == 1 && uniqueIDs[0] != "" {
		title = "Federal Reserve H.15: " + uniqueIDs[0]
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(escapeDeclMarkdownBrackets(title))
	md.WriteString("\n\n")
	if len(seriesDescs) > 0 {
		var nonEmpty []string
		for _, sd := range seriesDescs {
			if sd != "" {
				nonEmpty = append(nonEmpty, sd)
			}
		}
		if len(nonEmpty) > 0 {
			md.WriteString("- **Series:** ")
			md.WriteString(escapeDeclMarkdownBrackets(strings.Join(nonEmpty, "; ")))
			md.WriteByte('\n')
		}
	}
	if len(uniqueIDs) > 0 {
		md.WriteString("- **Unique Identifier:** ")
		md.WriteString(escapeDeclMarkdownBrackets(strings.Join(uniqueIDs, ", ")))
		md.WriteByte('\n')
	}
	if len(units) > 0 && units[0] != "" {
		md.WriteString("- **Unit:** ")
		md.WriteString(escapeDeclMarkdownBrackets(units[0]))
		if len(multipliers) > 0 && multipliers[0] != "" && multipliers[0] != "1" {
			md.WriteString(" (x")
			md.WriteString(escapeDeclMarkdownBrackets(multipliers[0]))
			md.WriteByte(')')
		}
		md.WriteByte('\n')
	}
	if len(currencies) > 0 && currencies[0] != "" && !strings.EqualFold(currencies[0], "NA") {
		md.WriteString("- **Currency:** ")
		md.WriteString(escapeDeclMarkdownBrackets(currencies[0]))
		md.WriteByte('\n')
	}
	md.WriteString(fmt.Sprintf("- **Observations:** %d (showing %d)\n\n", totalObs, len(shownObs)))

	headers := append([]string{"Time Period"}, colNames...)
	tblRows := make([][]string, 0, len(shownObs))
	outRecords := make([]map[string]any, 0, len(shownObs))

	for _, o := range shownObs {
		rowCells := make([]string, 0, 1+len(colNames))
		rowCells = append(rowCells, o.date)
		rec := map[string]any{
			"date": o.date,
		}
		for ci, cname := range colNames {
			val := o.vals[ci]
			rowCells = append(rowCells, val)
			if len(colNames) == 1 {
				rec["value"] = val
				rec["series"] = cname
			} else {
				rec[cname] = val
			}
		}
		if len(uniqueIDs) == 1 && uniqueIDs[0] != "" {
			rec["uniqueId"] = uniqueIDs[0]
		}
		if len(units) == 1 && units[0] != "" {
			rec["unit"] = units[0]
		}
		tblRows = append(tblRows, rowCells)
		outRecords = append(outRecords, rec)
	}

	md.WriteString("## Observations\n\n")
	md.WriteString(wave3FinBuildTable(headers, tblRows))

	doc := &DeclarativeFormattedDoc{
		Title:       title,
		Description: fmt.Sprintf("Federal Reserve H.15 interest rate observations (%d records).", totalObs),
		Markdown:    md.String(),
		Records:     outRecords,
		Total:       wave3FinIntPtr(totalObs),
		Returned:    wave3FinIntPtr(len(outRecords)),
	}
	if origURL != "" {
		if safe := wave3FinSafeHTTPSLink(origURL, ""); safe != "" {
			doc.Links = []string{safe}
		}
	}
	if truncated {
		doc.Truncated = wave3FinBoolPtr(true)
		doc.NextCursor = strconv.Itoa(len(outRecords))
	}
	return doc, true
}

func wave3FinExtractFedH15HTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3FinanceMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := wave3FinFirstNonEmpty(
		SanitizeSchemaPlainField(doc.Text("h1"), 200),
		wave3FinExtractTitleBounded(rawHTML),
	)
	if wave3FinIsNegativeTitle(title) {
		return nil
	}

	var links []string
	seenLinks := make(map[string]bool)
	addLink := func(href string) {
		if safe := wave3FinSafeHTTPSLink(href, baseURL); safe != "" && !seenLinks[safe] && len(links) < 15 {
			seenLinks[safe] = true
			links = append(links, safe)
		}
	}
	for _, a := range doc.Select("a", 60) {
		href := a.AttrOrEmpty("href")
		hl := strings.ToLower(href)
		if strings.Contains(hl, "/datadownload/") || strings.Contains(hl, "/releases/h15") {
			addLink(href)
		}
	}

	// Primary path: #h15table on /releases/h15/
	rows := doc.TableRows("#h15table")
	if len(rows) < 2 {
		rows = doc.TableRows("table")
	}
	var records []map[string]any
	var md strings.Builder
	if title == "" {
		title = "Federal Reserve H.15 Selected Interest Rates"
	}
	md.WriteString("# ")
	md.WriteString(escapeDeclMarkdownBrackets(title))
	md.WriteString("\n\n")

	totalRows := 0
	if len(rows) >= 2 && len(rows[0]) >= 2 {
		hdr := rows[0]
		cols := len(hdr)
		if cols > 8 {
			cols = 8
		}
		cleanHdr := make([]string, cols)
		for i := 0; i < cols; i++ {
			cleanHdr[i] = SanitizeSchemaPlainField(hdr[i], 60)
			if cleanHdr[i] == "" {
				cleanHdr[i] = fmt.Sprintf("Col %d", i+1)
			}
		}
		var tblRows [][]string
		for _, r := range rows[1:] {
			if len(r) == 0 {
				continue
			}
			dr := make([]string, cols)
			nonEmpty := false
			for c := 0; c < cols; c++ {
				if c < len(r) {
					dr[c] = SanitizeSchemaPlainField(r[c], 120)
					if dr[c] != "" {
						nonEmpty = true
					}
				}
			}
			if !nonEmpty {
				continue
			}
			totalRows++
			if len(tblRows) < wave3FinanceMaxRecords {
				tblRows = append(tblRows, dr)
				rec := map[string]any{}
				for c, hName := range cleanHdr {
					key := hName
					if c == 0 {
						key = "instrument"
					}
					if dr[c] != "" {
						rec[key] = dr[c]
					}
				}
				records = append(records, rec)
			}
		}
		if len(tblRows) > 0 {
			md.WriteString("## Selected Interest Rates\n\n")
			md.WriteString(wave3FinBuildTable(cleanHdr, tblRows))
			md.WriteString("\n\n")
		}
	}

	// Secondary path: Choose.aspx selection options
	if len(records) == 0 {
		var options []string
		for _, opt := range doc.Select("select option", 40) {
			txt := SanitizeSchemaPlainField(opt.Text(), 140)
			val := SanitizeSchemaPlainField(opt.AttrOrEmpty("value"), 80)
			if txt != "" {
				options = append(options, txt)
				if len(records) < wave3FinanceMaxRecords {
					rec := map[string]any{"label": txt}
					if val != "" {
						rec["value"] = val
					}
					records = append(records, rec)
				}
			}
		}
		if len(options) > 0 {
			totalRows = len(options)
			md.WriteString("## Available Data Download Options\n\n")
			for i, o := range options {
				if i >= wave3FinanceMaxRecords {
					break
				}
				md.WriteString("- ")
				md.WriteString(escapeDeclMarkdownBrackets(o))
				md.WriteByte('\n')
			}
			md.WriteByte('\n')
		}
	}

	if len(records) == 0 {
		// Require at least meaningful content from H.15 release page if no table/options matched
		if !strings.Contains(asciiLowerExtractString(rawHTML), "h15") && !strings.Contains(asciiLowerExtractString(rawHTML), "interest rate") {
			return nil
		}
		ext := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
			BaseURL:                 baseURL,
			OnlyMainContent:         true,
			IncludeImages:           false,
			SkipUniversalExtractors: true,
			SkipPlainText:           true,
		})
		body := strings.TrimSpace(ext.Markdown)
		if len(body) < 80 {
			return nil
		}
		md.WriteString(body)
	}

	if len(links) > 0 {
		md.WriteString("## Data Download Links\n\n")
		for _, l := range links {
			md.WriteString("- ")
			md.WriteString(l)
			md.WriteByte('\n')
		}
	}

	res := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.TrimSpace(md.String()),
		Links:       links,
		Records:     records,
	}
	if totalRows > 0 {
		res.Total = wave3FinIntPtr(totalRows)
		res.Returned = wave3FinIntPtr(len(records))
		if totalRows > len(records) {
			res.Truncated = wave3FinBoolPtr(true)
			res.NextCursor = strconv.Itoa(len(records))
		}
	}
	return res
}

// ── #388 Nasdaq Data Link JSON ───────────────────────────────────────────────────────────────────

func wave3FinFormatNasdaqDataLinkJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}

	// Case 1: /api/v3/datasets/{db}/{code}.json -> {"dataset": {...}}
	// or /api/v3/datasets/{db}/{code}/data.json -> {"dataset_data": {...}}
	var ds map[string]any
	if m, isMap := obj["dataset"].(map[string]any); isMap {
		ds = m
	} else if m, isMap := obj["dataset_data"].(map[string]any); isMap {
		ds = m
	}
	if ds != nil {
		dbCode := wave3FinPlain(ds["database_code"], 60)
		dsCode := wave3FinPlain(ds["dataset_code"], 80)
		name := wave3FinPlain(ds["name"], 220)
		desc := wave3FinPlain(ds["description"], 400)
		freq := wave3FinPlain(ds["frequency"], 40)
		newest := wave3FinPlain(ds["newest_available_date"], 30)
		oldest := wave3FinPlain(ds["oldest_available_date"], 30)

		rawCols, _ := ds["column_names"].([]any)
		rawRows, _ := ds["data"].([]any)
		if len(rawCols) == 0 && len(rawRows) == 0 {
			return nil, false
		}
		cols := make([]string, 0, len(rawCols))
		for _, c := range rawCols {
			cols = append(cols, wave3FinFirstNonEmpty(wave3FinPlain(c, 60), "Value"))
		}
		if len(cols) == 0 && len(rawRows) > 0 {
			if firstArr, ok := rawRows[0].([]any); ok {
				for i := range firstArr {
					if i == 0 {
						cols = append(cols, "Date")
					} else {
						cols = append(cols, fmt.Sprintf("Col %d", i))
					}
				}
			}
		}
		if len(cols) == 0 {
			return nil, false
		}

		title := name
		if title == "" && dbCode != "" && dsCode != "" {
			title = dbCode + "/" + dsCode
		} else if title == "" {
			title = "Nasdaq Data Link Dataset"
		}
		if dbCode != "" && dsCode != "" && !strings.Contains(title, dbCode+"/"+dsCode) {
			title = fmt.Sprintf("%s (%s/%s)", title, dbCode, dsCode)
		}

		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(escapeDeclMarkdownBrackets(title))
		md.WriteString("\n\n")
		if dbCode != "" || dsCode != "" {
			md.WriteString("- **Dataset:** `")
			md.WriteString(sanitizeDeclInlineCodeVal(wave3FinFirstNonEmpty(dbCode+"/"+dsCode, dsCode)))
			md.WriteString("`\n")
		}
		if freq != "" {
			md.WriteString("- **Frequency:** ")
			md.WriteString(escapeDeclMarkdownBrackets(freq))
			md.WriteByte('\n')
		}
		if oldest != "" || newest != "" {
			md.WriteString("- **Date Range:** ")
			md.WriteString(escapeDeclMarkdownBrackets(wave3FinFirstNonEmpty(oldest, "?")))
			md.WriteString(" to ")
			md.WriteString(escapeDeclMarkdownBrackets(wave3FinFirstNonEmpty(newest, "?")))
			md.WriteByte('\n')
		}
		if desc != "" {
			md.WriteString("- **Description:** ")
			md.WriteString(escapeDeclMarkdownBrackets(desc))
			md.WriteByte('\n')
		}

		maxCols := len(cols)
		if maxCols > 8 {
			maxCols = 8
		}
		hdr := cols[:maxCols]
		total := len(rawRows)
		var tblRows [][]string
		var records []map[string]any
		for i, rr := range rawRows {
			if i >= wave3FinanceMaxRecords {
				break
			}
			arr, ok := rr.([]any)
			if !ok {
				continue
			}
			rowCells := make([]string, maxCols)
			rec := map[string]any{}
			for c := 0; c < maxCols && c < len(arr); c++ {
				val := wave3FinPlain(arr[c], 120)
				rowCells[c] = val
				rec[hdr[c]] = val
			}
			tblRows = append(tblRows, rowCells)
			records = append(records, rec)
		}
		if len(tblRows) > 0 {
			md.WriteString("\n## Observations\n\n")
			md.WriteString(wave3FinBuildTable(hdr, tblRows))
		}
		doc := &DeclarativeFormattedDoc{
			Title:       title,
			Description: desc,
			Markdown:    md.String(),
			Records:     records,
			Total:       wave3FinIntPtr(total),
			Returned:    wave3FinIntPtr(len(records)),
		}
		if total > len(records) {
			doc.Truncated = wave3FinBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
		if safe := wave3FinSafeHTTPSLink(origURL, ""); safe != "" {
			doc.Links = []string{safe}
		}
		return doc, true
	}

	// Case 2: /api/v3/datatables/{vendor}/{table}.json -> {"datatable": {"data": [...], "columns": [...]}}
	if dt, isDT := obj["datatable"].(map[string]any); isDT {
		rawCols, _ := dt["columns"].([]any)
		rawRows, _ := dt["data"].([]any)
		if len(rawCols) == 0 && len(rawRows) == 0 {
			return nil, false
		}
		cols := make([]string, 0, len(rawCols))
		for _, c := range rawCols {
			if cm, ok := c.(map[string]any); ok {
				cols = append(cols, wave3FinFirstNonEmpty(wave3FinPlain(cm["name"], 60), "col"))
			}
		}
		if len(cols) == 0 {
			return nil, false
		}
		maxCols := len(cols)
		if maxCols > 8 {
			maxCols = 8
		}
		hdr := cols[:maxCols]
		total := len(rawRows)
		var tblRows [][]string
		var records []map[string]any
		for i, rr := range rawRows {
			if i >= wave3FinanceMaxRecords {
				break
			}
			arr, ok := rr.([]any)
			if !ok {
				continue
			}
			rowCells := make([]string, maxCols)
			rec := map[string]any{}
			for c := 0; c < maxCols && c < len(arr); c++ {
				val := wave3FinPlain(arr[c], 120)
				rowCells[c] = val
				rec[hdr[c]] = val
			}
			tblRows = append(tblRows, rowCells)
			records = append(records, rec)
		}
		if len(tblRows) == 0 {
			return nil, false
		}
		title := "Nasdaq Data Link Datatable"
		if u, err := url.Parse(origURL); err == nil {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) >= 5 {
				tName := strings.TrimSuffix(parts[4], ".json")
				title = fmt.Sprintf("Nasdaq Data Link Datatable: %s/%s", parts[3], tName)
			}
		}
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(escapeDeclMarkdownBrackets(title))
		md.WriteString("\n\n")
		md.WriteString(fmt.Sprintf("- **Columns:** %s\n", escapeDeclMarkdownBrackets(strings.Join(cols, ", "))))
		md.WriteString(fmt.Sprintf("- **Rows Returned:** %d\n\n", len(records)))
		md.WriteString("## Table Rows\n\n")
		md.WriteString(wave3FinBuildTable(hdr, tblRows))

		nextCursor := ""
		if meta, ok := obj["meta"].(map[string]any); ok {
			nextCursor = wave3FinPlain(meta["next_cursor_id"], 120)
		}
		doc := &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md.String(),
			Records:  records,
			Total:    wave3FinIntPtr(total),
			Returned: wave3FinIntPtr(len(records)),
		}
		if total > len(records) || nextCursor != "" {
			doc.Truncated = wave3FinBoolPtr(true)
			doc.NextCursor = wave3FinFirstNonEmpty(nextCursor, strconv.Itoa(len(records)))
		}
		if safe := wave3FinSafeHTTPSLink(origURL, ""); safe != "" {
			doc.Links = []string{safe}
		}
		return doc, true
	}

	return nil, false
}

// ── #389 Market Quotes Pack JSON (Alpha Vantage, Polygon/Massive, Tiingo) ────────────────────────

func wave3FinFormatMarketQuotesJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	urlLower := asciiLowerExtractString(origURL)

	// Tiingo daily prices / IEX root array
	if arr, isArr := parsed.([]any); isArr {
		return wave3FinFormatTiingoArrayJSON(arr, origURL)
	}

	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}

	// 1. Alpha Vantage Global Quote
	if gq, ok := obj["Global Quote"].(map[string]any); ok && len(gq) > 0 {
		sym := wave3FinPlain(gq["01. symbol"], 32)
		open := wave3FinPlain(gq["02. open"], 32)
		high := wave3FinPlain(gq["03. high"], 32)
		low := wave3FinPlain(gq["04. low"], 32)
		price := wave3FinPlain(gq["05. price"], 32)
		vol := wave3FinPlain(gq["06. volume"], 32)
		day := wave3FinPlain(gq["07. latest trading day"], 32)
		prev := wave3FinPlain(gq["08. previous close"], 32)
		chg := wave3FinPlain(gq["09. change"], 32)
		chgPct := wave3FinPlain(gq["10. change percent"], 32)
		if sym == "" || price == "" {
			return nil, false
		}
		title := fmt.Sprintf("%s Global Quote — Alpha Vantage", sym)
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(escapeDeclMarkdownBrackets(title))
		md.WriteString("\n\n")
		md.WriteString(fmt.Sprintf("- **Symbol:** `%s`\n", sanitizeDeclInlineCodeVal(sym)))
		md.WriteString(fmt.Sprintf("- **Price:** %s\n", escapeDeclMarkdownBrackets(price)))
		if day != "" {
			md.WriteString(fmt.Sprintf("- **Latest Trading Day:** %s\n", escapeDeclMarkdownBrackets(day)))
		}
		if chg != "" || chgPct != "" {
			md.WriteString(fmt.Sprintf("- **Change:** %s (%s)\n", escapeDeclMarkdownBrackets(chg), escapeDeclMarkdownBrackets(chgPct)))
		}
		md.WriteString("\n")
		md.WriteString(wave3FinBuildTable(
			[]string{"Symbol", "Open", "High", "Low", "Price", "Prev Close", "Volume", "Date"},
			[][]string{{sym, open, high, low, price, prev, vol, day}},
		))
		rec := map[string]any{
			"provider":         "alphavantage",
			"symbol":           sym,
			"price":            price,
			"open":             open,
			"high":             high,
			"low":              low,
			"previousClose":    prev,
			"volume":           vol,
			"latestTradingDay": day,
			"change":           chg,
			"changePercent":    chgPct,
		}
		return &DeclarativeFormattedDoc{
			Title:       title,
			Description: fmt.Sprintf("Alpha Vantage global quote for %s: %s", sym, price),
			Markdown:    md.String(),
			Records:     []map[string]any{rec},
			Total:       wave3FinIntPtr(1),
			Returned:    wave3FinIntPtr(1),
		}, true
	}

	// 2. Alpha Vantage Time Series
	var tsKey string
	var tsMap map[string]any
	for k, v := range obj {
		if strings.HasPrefix(k, "Time Series") || strings.HasPrefix(k, "Weekly ") || strings.HasPrefix(k, "Monthly ") {
			if m, ok := v.(map[string]any); ok && len(m) > 0 {
				tsKey = k
				tsMap = m
				break
			}
		}
	}
	if tsMap != nil {
		sym := ""
		info := ""
		lastRef := ""
		if meta, ok := obj["Meta Data"].(map[string]any); ok {
			sym = wave3FinPlain(meta["2. Symbol"], 32)
			info = wave3FinPlain(meta["1. Information"], 120)
			lastRef = wave3FinPlain(meta["3. Last Refreshed"], 40)
		}
		dates := wave3FinSortedStringKeys(tsMap)
		// Sort descending so newest bars come first.
		sort.Sort(sort.Reverse(sort.StringSlice(dates)))
		total := len(dates)
		if len(dates) > wave3FinanceMaxRecords {
			dates = dates[:wave3FinanceMaxRecords]
		}
		title := fmt.Sprintf("%s %s — Alpha Vantage", wave3FinFirstNonEmpty(sym, "Market"), tsKey)
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(escapeDeclMarkdownBrackets(title))
		md.WriteString("\n\n")
		if info != "" {
			md.WriteString("- **Series:** ")
			md.WriteString(escapeDeclMarkdownBrackets(info))
			md.WriteByte('\n')
		}
		if lastRef != "" {
			md.WriteString("- **Last Refreshed:** ")
			md.WriteString(escapeDeclMarkdownBrackets(lastRef))
			md.WriteByte('\n')
		}
		md.WriteByte('\n')
		var tblRows [][]string
		var records []map[string]any
		for _, dt := range dates {
			bar, ok := tsMap[dt].(map[string]any)
			if !ok {
				continue
			}
			o := wave3FinPlain(bar["1. open"], 24)
			h := wave3FinPlain(bar["2. high"], 24)
			l := wave3FinPlain(bar["3. low"], 24)
			c := wave3FinPlain(bar["4. close"], 24)
			v := wave3FinPlain(bar["5. volume"], 32)
			tblRows = append(tblRows, []string{dt, o, h, l, c, v})
			records = append(records, map[string]any{
				"provider": "alphavantage",
				"symbol":   sym,
				"date":     dt,
				"open":     o,
				"high":     h,
				"low":      l,
				"close":    c,
				"volume":   v,
			})
		}
		if len(records) == 0 {
			return nil, false
		}
		md.WriteString(wave3FinBuildTable([]string{"Date", "Open", "High", "Low", "Close", "Volume"}, tblRows))
		doc := &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md.String(),
			Records:  records,
			Total:    wave3FinIntPtr(total),
			Returned: wave3FinIntPtr(len(records)),
		}
		if total > len(records) {
			doc.Truncated = wave3FinBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
		return doc, true
	}

	// 3. Polygon / Massive ("results" array or object)
	if resRaw, hasRes := obj["results"]; hasRes && resRaw != nil {
		provider := "polygon"
		if strings.Contains(urlLower, "api.massive.com") {
			provider = "massive"
		}
		providerLabel := "Polygon.io"
		if provider == "massive" {
			providerLabel = "Massive"
		}

		// 3a. Single reference ticker object
		if resObj, isResObj := resRaw.(map[string]any); isResObj && len(resObj) > 0 {
			tkr := wave3FinPlain(resObj["ticker"], 32)
			name := wave3FinPlain(resObj["name"], 200)
			if tkr == "" && name == "" {
				return nil, false
			}
			title := fmt.Sprintf("%s (%s) — %s", wave3FinFirstNonEmpty(name, tkr), tkr, providerLabel)
			var md strings.Builder
			md.WriteString("# ")
			md.WriteString(escapeDeclMarkdownBrackets(title))
			md.WriteString("\n\n")
			for _, pair := range [][2]string{
				{"Ticker", tkr},
				{"Market", wave3FinPlain(resObj["market"], 40)},
				{"Primary Exchange", wave3FinPlain(resObj["primary_exchange"], 40)},
				{"Currency", strings.ToUpper(wave3FinPlain(resObj["currency_name"], 20))},
				{"Market Cap", wave3FinPlain(resObj["market_cap"], 40)},
				{"SIC Description", wave3FinPlain(resObj["sic_description"], 120)},
			} {
				if pair[1] != "" {
					md.WriteString("- **")
					md.WriteString(pair[0])
					md.WriteString(":** ")
					md.WriteString(escapeDeclMarkdownBrackets(pair[1]))
					md.WriteByte('\n')
				}
			}
			if desc := wave3FinPlain(resObj["description"], 400); desc != "" {
				md.WriteString("\n")
				md.WriteString(escapeDeclMarkdownBlock(desc))
				md.WriteByte('\n')
			}
			rec := map[string]any{
				"provider":        provider,
				"ticker":          tkr,
				"name":            name,
				"market":          wave3FinPlain(resObj["market"], 40),
				"primaryExchange": wave3FinPlain(resObj["primary_exchange"], 40),
				"currency":        strings.ToUpper(wave3FinPlain(resObj["currency_name"], 20)),
			}
			return &DeclarativeFormattedDoc{
				Title:       title,
				Description: wave3FinPlain(resObj["description"], 300),
				Markdown:    strings.TrimSpace(md.String()),
				Records:     []map[string]any{rec},
				Total:       wave3FinIntPtr(1),
				Returned:    wave3FinIntPtr(1),
			}, true
		}

		// 3b. Aggregate bars or ticker search array
		if resArr, isArr := resRaw.([]any); isArr && len(resArr) > 0 {
			topTicker := wave3FinPlain(obj["ticker"], 32)
			total := len(resArr)
			if cnt, ok := wave3FinFloatVal(obj["resultsCount"]); ok && int(cnt) > total {
				total = int(cnt)
			}
			var tblRows [][]string
			var records []map[string]any
			isAggs := false
			for i, item := range resArr {
				if i >= wave3FinanceMaxRecords {
					break
				}
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if _, hasClose := m["c"]; hasClose {
					isAggs = true
					dt := wave3FinEpochMillisToISO(m["t"])
					tkr := wave3FinFirstNonEmpty(wave3FinPlain(m["T"], 32), topTicker)
					o := wave3FinPlain(m["o"], 24)
					h := wave3FinPlain(m["h"], 24)
					l := wave3FinPlain(m["l"], 24)
					c := wave3FinPlain(m["c"], 24)
					v := wave3FinPlain(m["v"], 32)
					vw := wave3FinPlain(m["vw"], 24)
					tblRows = append(tblRows, []string{dt, o, h, l, c, v, vw})
					records = append(records, map[string]any{
						"provider": provider,
						"ticker":   tkr,
						"date":     dt,
						"open":     o,
						"high":     h,
						"low":      l,
						"close":    c,
						"volume":   v,
						"vwap":     vw,
					})
				} else if tkr := wave3FinPlain(m["ticker"], 32); tkr != "" {
					name := wave3FinPlain(m["name"], 140)
					mkt := wave3FinPlain(m["market"], 40)
					ex := wave3FinPlain(m["primary_exchange"], 40)
					tblRows = append(tblRows, []string{tkr, name, mkt, ex})
					records = append(records, map[string]any{
						"provider":        provider,
						"ticker":          tkr,
						"name":            name,
						"market":          mkt,
						"primaryExchange": ex,
					})
				}
			}
			if len(records) == 0 {
				return nil, false
			}
			title := fmt.Sprintf("%s Market Results — %s", wave3FinFirstNonEmpty(topTicker, "Reference"), providerLabel)
			var md strings.Builder
			md.WriteString("# ")
			md.WriteString(escapeDeclMarkdownBrackets(title))
			md.WriteString("\n\n")
			if topTicker != "" {
				md.WriteString(fmt.Sprintf("- **Ticker:** `%s`\n", sanitizeDeclInlineCodeVal(topTicker)))
			}
			md.WriteString(fmt.Sprintf("- **Results:** %d\n\n", total))
			if isAggs {
				md.WriteString(wave3FinBuildTable([]string{"Date", "Open", "High", "Low", "Close", "Volume", "VWAP"}, tblRows))
			} else {
				md.WriteString(wave3FinBuildTable([]string{"Ticker", "Name", "Market", "Exchange"}, tblRows))
			}
			doc := &DeclarativeFormattedDoc{
				Title:    title,
				Markdown: md.String(),
				Records:  records,
				Total:    wave3FinIntPtr(total),
				Returned: wave3FinIntPtr(len(records)),
			}
			if total > len(records) {
				doc.Truncated = wave3FinBoolPtr(true)
				doc.NextCursor = strconv.Itoa(len(records))
			}
			return doc, true
		}
	}

	// 4. Tiingo ticker metadata object
	if tkr := wave3FinPlain(obj["ticker"], 32); tkr != "" {
		name := wave3FinPlain(obj["name"], 200)
		ex := wave3FinPlain(obj["exchangeCode"], 40)
		start := wave3FinPlain(obj["startDate"], 30)
		end := wave3FinPlain(obj["endDate"], 30)
		desc := wave3FinPlain(obj["description"], 400)
		title := fmt.Sprintf("%s (%s) — Tiingo", wave3FinFirstNonEmpty(name, tkr), strings.ToUpper(tkr))
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(escapeDeclMarkdownBrackets(title))
		md.WriteString("\n\n")
		for _, pair := range [][2]string{
			{"Ticker", strings.ToUpper(tkr)},
			{"Exchange", ex},
			{"Start Date", start},
			{"End Date", end},
		} {
			if pair[1] != "" {
				md.WriteString("- **")
				md.WriteString(pair[0])
				md.WriteString(":** ")
				md.WriteString(escapeDeclMarkdownBrackets(pair[1]))
				md.WriteByte('\n')
			}
		}
		if desc != "" {
			md.WriteString("\n")
			md.WriteString(escapeDeclMarkdownBlock(desc))
		}
		return &DeclarativeFormattedDoc{
			Title:       title,
			Description: desc,
			Markdown:    strings.TrimSpace(md.String()),
			Records: []map[string]any{{
				"provider":     "tiingo",
				"ticker":       strings.ToUpper(tkr),
				"name":         name,
				"exchangeCode": ex,
				"startDate":    start,
				"endDate":      end,
			}},
			Total:    wave3FinIntPtr(1),
			Returned: wave3FinIntPtr(1),
		}, true
	}

	return nil, false
}

func wave3FinFormatTiingoArrayJSON(arr []any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if len(arr) == 0 {
		return nil, false
	}
	inferredTicker := ""
	if u, err := url.Parse(origURL); err == nil {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 3 && strings.EqualFold(parts[0], "tiingo") {
			inferredTicker = strings.ToUpper(parts[2])
		}
	}

	total := len(arr)
	var tblRows [][]string
	var records []map[string]any
	for i, item := range arr {
		if i >= wave3FinanceMaxRecords {
			break
		}
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		dt := wave3FinFirstNonEmpty(wave3FinPlain(m["date"], 32), wave3FinPlain(m["timestamp"], 32))
		if len(dt) > 10 && strings.HasSuffix(dt, "T00:00:00.000Z") {
			dt = dt[:10]
		}
		tkr := wave3FinFirstNonEmpty(strings.ToUpper(wave3FinPlain(m["ticker"], 32)), inferredTicker)
		o := wave3FinPlain(m["open"], 24)
		h := wave3FinPlain(m["high"], 24)
		l := wave3FinPlain(m["low"], 24)
		c := wave3FinFirstNonEmpty(wave3FinPlain(m["close"], 24), wave3FinPlain(m["tngoLast"], 24), wave3FinPlain(m["last"], 24))
		adj := wave3FinPlain(m["adjClose"], 24)
		v := wave3FinPlain(m["volume"], 32)
		if dt == "" && c == "" {
			continue
		}
		tblRows = append(tblRows, []string{dt, o, h, l, c, adj, v})
		rec := map[string]any{
			"provider": "tiingo",
			"date":     dt,
			"open":     o,
			"high":     h,
			"low":      l,
			"close":    c,
			"volume":   v,
		}
		if tkr != "" {
			rec["ticker"] = tkr
		}
		if adj != "" {
			rec["adjClose"] = adj
		}
		records = append(records, rec)
	}
	if len(records) == 0 {
		return nil, false
	}

	title := fmt.Sprintf("%s Market Prices — Tiingo", wave3FinFirstNonEmpty(inferredTicker, "Tiingo"))
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(escapeDeclMarkdownBrackets(title))
	md.WriteString("\n\n")
	if inferredTicker != "" {
		md.WriteString(fmt.Sprintf("- **Ticker:** `%s`\n", sanitizeDeclInlineCodeVal(inferredTicker)))
	}
	md.WriteString(fmt.Sprintf("- **Observations:** %d\n\n", total))
	md.WriteString(wave3FinBuildTable([]string{"Date", "Open", "High", "Low", "Close", "Adj Close", "Volume"}, tblRows))

	doc := &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md.String(),
		Records:  records,
		Total:    wave3FinIntPtr(total),
		Returned: wave3FinIntPtr(len(records)),
	}
	if total > len(records) {
		doc.Truncated = wave3FinBoolPtr(true)
		doc.NextCursor = strconv.Itoa(len(records))
	}
	return doc, true
}

// ── #390 SEC EDGAR XBRL Frames / CompanyConcept / CompanyFacts JSON ─────────────────────────────

func wave3FinFormatSECXBRLFramesJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}

	// 1. /api/xbrl/frames/{taxonomy}/{tag}/{unit}/{period}.json
	if dataArr, hasData := obj["data"].([]any); hasData {
		taxonomy := wave3FinPlain(obj["taxonomy"], 40)
		tag := wave3FinPlain(obj["tag"], 120)
		label := wave3FinPlain(obj["label"], 200)
		desc := wave3FinPlain(obj["description"], 400)
		ccp := wave3FinPlain(obj["ccp"], 40)
		uom := wave3FinPlain(obj["uom"], 40)
		if tag == "" && len(dataArr) == 0 {
			return nil, false
		}
		totalPts := len(dataArr)
		if pts, ok := wave3FinFloatVal(obj["pts"]); ok && int(pts) > totalPts {
			totalPts = int(pts)
		}
		title := fmt.Sprintf("%s (%s) — SEC XBRL Frame %s", wave3FinFirstNonEmpty(label, tag, "XBRL Frame"), tag, ccp)
		title = strings.TrimSpace(title)

		var tblRows [][]string
		var records []map[string]any
		for i, item := range dataArr {
			if i >= wave3FinanceMaxRecords {
				break
			}
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			entity := wave3FinPlain(m["entityName"], 160)
			cik := wave3FinPlain(m["cik"], 20)
			loc := wave3FinPlain(m["loc"], 20)
			end := wave3FinPlain(m["end"], 24)
			val := wave3FinPlain(m["val"], 40)
			accn := wave3FinPlain(m["accn"], 40)
			tblRows = append(tblRows, []string{entity, cik, loc, end, val, accn})
			records = append(records, map[string]any{
				"entityName": entity,
				"cik":        cik,
				"loc":        loc,
				"end":        end,
				"val":        val,
				"accn":       accn,
				"uom":        uom,
				"tag":        tag,
			})
		}
		if len(records) == 0 {
			return nil, false
		}
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(escapeDeclMarkdownBrackets(title))
		md.WriteString("\n\n")
		for _, pair := range [][2]string{
			{"Taxonomy", taxonomy},
			{"Tag", tag},
			{"Period", ccp},
			{"Unit", uom},
			{"Data Points", strconv.Itoa(totalPts)},
		} {
			if pair[1] != "" {
				md.WriteString("- **")
				md.WriteString(pair[0])
				md.WriteString(":** ")
				md.WriteString(escapeDeclMarkdownBrackets(pair[1]))
				md.WriteByte('\n')
			}
		}
		if desc != "" {
			md.WriteString("- **Description:** ")
			md.WriteString(escapeDeclMarkdownBrackets(desc))
			md.WriteByte('\n')
		}
		md.WriteString("\n## Filers (Bounded Sample)\n\n")
		md.WriteString(wave3FinBuildTable([]string{"Entity", "CIK", "Location", "Period End", "Value", "Accession"}, tblRows))

		doc := &DeclarativeFormattedDoc{
			Title:       title,
			Description: desc,
			Markdown:    md.String(),
			Records:     records,
			Total:       wave3FinIntPtr(totalPts),
			Returned:    wave3FinIntPtr(len(records)),
		}
		if totalPts > len(records) {
			doc.Truncated = wave3FinBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
		return doc, true
	}

	// 2. /api/xbrl/companyconcept/CIK{cik}/{taxonomy}/{tag}.json
	if unitsMap, hasUnits := obj["units"].(map[string]any); hasUnits && len(unitsMap) > 0 {
		entity := wave3FinPlain(obj["entityName"], 160)
		cik := wave3FinPlain(obj["cik"], 20)
		taxonomy := wave3FinPlain(obj["taxonomy"], 40)
		tag := wave3FinPlain(obj["tag"], 120)
		label := wave3FinPlain(obj["label"], 200)
		desc := wave3FinPlain(obj["description"], 400)

		unitKeys := wave3FinOrderSECUnits(unitsMap)
		var totalObs int
		var tblRows [][]string
		var records []map[string]any
		for _, uk := range unitKeys {
			obsArr, ok := unitsMap[uk].([]any)
			if !ok {
				continue
			}
			totalObs += len(obsArr)
			for i := len(obsArr) - 1; i >= 0 && len(records) < wave3FinanceMaxRecords; i-- {
				m, ok := obsArr[i].(map[string]any)
				if !ok {
					continue
				}
				end := wave3FinPlain(m["end"], 24)
				val := wave3FinPlain(m["val"], 40)
				fy := wave3FinPlain(m["fy"], 12)
				fp := wave3FinPlain(m["fp"], 12)
				form := wave3FinPlain(m["form"], 20)
				filed := wave3FinPlain(m["filed"], 24)
				accn := wave3FinPlain(m["accn"], 40)
				tblRows = append(tblRows, []string{uk, end, val, form, fy + " " + fp, filed})
				records = append(records, map[string]any{
					"unit":  uk,
					"end":   end,
					"val":   val,
					"form":  form,
					"fy":    fy,
					"fp":    fp,
					"filed": filed,
					"accn":  accn,
					"tag":   tag,
				})
			}
		}
		if len(records) == 0 {
			return nil, false
		}
		title := fmt.Sprintf("%s — %s (%s)", wave3FinFirstNonEmpty(entity, "CIK "+cik), wave3FinFirstNonEmpty(label, tag), tag)
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(escapeDeclMarkdownBrackets(title))
		md.WriteString("\n\n")
		for _, pair := range [][2]string{
			{"Entity", entity},
			{"CIK", cik},
			{"Taxonomy", taxonomy},
			{"Tag", tag},
			{"Total Observations", strconv.Itoa(totalObs)},
		} {
			if pair[1] != "" {
				md.WriteString("- **")
				md.WriteString(pair[0])
				md.WriteString(":** ")
				md.WriteString(escapeDeclMarkdownBrackets(pair[1]))
				md.WriteByte('\n')
			}
		}
		if desc != "" {
			md.WriteString("- **Description:** ")
			md.WriteString(escapeDeclMarkdownBrackets(desc))
			md.WriteByte('\n')
		}
		md.WriteString("\n## Concept Observations\n\n")
		md.WriteString(wave3FinBuildTable([]string{"Unit", "Period End", "Value", "Form", "Fiscal", "Filed"}, tblRows))

		doc := &DeclarativeFormattedDoc{
			Title:       title,
			Description: desc,
			Markdown:    md.String(),
			Records:     records,
			Total:       wave3FinIntPtr(totalObs),
			Returned:    wave3FinIntPtr(len(records)),
		}
		if totalObs > len(records) {
			doc.Truncated = wave3FinBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
		return doc, true
	}

	// 3. /api/xbrl/companyfacts/CIK{cik}.json
	if factsMap, hasFacts := obj["facts"].(map[string]any); hasFacts && len(factsMap) > 0 {
		entity := wave3FinPlain(obj["entityName"], 160)
		cik := wave3FinPlain(obj["cik"], 20)
		taxKeys := wave3FinSortedStringKeys(factsMap)
		totalConcepts := 0
		var tblRows [][]string
		var records []map[string]any
		for _, tax := range taxKeys {
			conceptsMap, ok := factsMap[tax].(map[string]any)
			if !ok {
				continue
			}
			conceptKeys := wave3FinSortedStringKeys(conceptsMap)
			totalConcepts += len(conceptKeys)
			for _, tag := range conceptKeys {
				if len(records) >= wave3FinanceMaxRecords {
					continue
				}
				cObj, ok := conceptsMap[tag].(map[string]any)
				if !ok {
					continue
				}
				label := wave3FinPlain(cObj["label"], 160)
				unitsMap, _ := cObj["units"].(map[string]any)
				unitKeys := wave3FinOrderSECUnits(unitsMap)
				unitName, end, val, form := "", "", "", ""
				for _, uk := range unitKeys {
					obsArr, ok := unitsMap[uk].([]any)
					if ok && len(obsArr) > 0 {
						if last, ok := obsArr[len(obsArr)-1].(map[string]any); ok {
							unitName = uk
							end = wave3FinPlain(last["end"], 24)
							val = wave3FinPlain(last["val"], 40)
							form = wave3FinPlain(last["form"], 20)
							break
						}
					}
				}
				if unitName == "" {
					continue
				}
				tblRows = append(tblRows, []string{tax, tag, unitName, end, val, form})
				records = append(records, map[string]any{
					"taxonomy": tax,
					"tag":      tag,
					"label":    label,
					"unit":     unitName,
					"end":      end,
					"val":      val,
					"form":     form,
				})
			}
		}
		if len(records) == 0 {
			return nil, false
		}
		title := fmt.Sprintf("%s (CIK %s) — SEC XBRL Company Facts", wave3FinFirstNonEmpty(entity, "Company Facts"), cik)
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(escapeDeclMarkdownBrackets(title))
		md.WriteString("\n\n")
		md.WriteString(fmt.Sprintf("- **Entity:** %s\n", escapeDeclMarkdownBrackets(wave3FinFirstNonEmpty(entity, cik))))
		if cik != "" {
			md.WriteString(fmt.Sprintf("- **CIK:** `%s`\n", sanitizeDeclInlineCodeVal(cik)))
		}
		md.WriteString(fmt.Sprintf("- **Total Concepts:** %d (showing %d)\n\n", totalConcepts, len(records)))
		md.WriteString("## Company Facts (Bounded Sample)\n\n")
		md.WriteString(wave3FinBuildTable([]string{"Taxonomy", "Tag", "Unit", "Period End", "Latest Value", "Form"}, tblRows))

		doc := &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md.String(),
			Records:  records,
			Total:    wave3FinIntPtr(totalConcepts),
			Returned: wave3FinIntPtr(len(records)),
		}
		if totalConcepts > len(records) {
			doc.Truncated = wave3FinBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
		return doc, true
	}

	return nil, false
}

func wave3FinSkipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, ok := tok.(json.Delim); !ok || (delim != '{' && delim != '[') {
		return nil
	}
	depth := 1
	for depth > 0 {
		t, errT := dec.Token()
		if errT != nil {
			return errT
		}
		if d, isDelim := t.(json.Delim); isDelim {
			switch d {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
	}
	return nil
}

func wave3FinFormatSECCompanyFactsStream(trimmed []byte, origURL string) (*DeclarativeFormattedDoc, bool) {
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil {
		return nil, false
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, false
	}

	var entity, cik string
	var tblRows [][]string
	var records []map[string]any
	totalConcepts := 0
	sawMoreConcepts := false

	for dec.More() {
		kt, kErr := dec.Token()
		if kErr != nil {
			break
		}
		key, okK := kt.(string)
		if !okK {
			break
		}
		switch key {
		case "error", "errors", "errorMessage":
			var v any
			if dec.Decode(&v) != nil {
				return nil, false
			}
			if wave3FinPlain(v, 128) != "" {
				return nil, false
			}
		case "data", "units":
			return nil, false
		case "cik":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			cik = wave3FinPlain(v, 20)
		case "entityName":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			entity = wave3FinPlain(v, 160)
		case "facts":
			fTok, fErr := dec.Token()
			if fErr != nil {
				goto doneStream
			}
			if fd, okFD := fTok.(json.Delim); !okFD || fd != '{' {
				goto doneStream
			}
			for dec.More() {
				tt, tErr := dec.Token()
				if tErr != nil {
					goto doneStream
				}
				tax, okT := tt.(string)
				if !okT {
					goto doneStream
				}
				cTok, cErr := dec.Token()
				if cErr != nil {
					goto doneStream
				}
				if cd, okCD := cTok.(json.Delim); !okCD || cd != '{' {
					if wave3FinSkipJSONValue(dec) != nil {
						goto doneStream
					}
					continue
				}
				for dec.More() {
					if len(records) >= wave3FinanceMaxRecords {
						sawMoreConcepts = true
						goto doneStream
					}
					ct, cTErr := dec.Token()
					if cTErr != nil {
						goto doneStream
					}
					tag, okTag := ct.(string)
					if !okTag {
						goto doneStream
					}
					totalConcepts++
					var cObj map[string]any
					if dec.Decode(&cObj) != nil {
						goto doneStream
					}
					if cObj == nil {
						continue
					}
					label := wave3FinPlain(cObj["label"], 160)
					unitsMap, _ := cObj["units"].(map[string]any)
					unitKeys := wave3FinOrderSECUnits(unitsMap)
					unitName, end, val, form := "", "", "", ""
					for _, uk := range unitKeys {
						obsArr, okObs := unitsMap[uk].([]any)
						if okObs && len(obsArr) > 0 {
							if last, okL := obsArr[len(obsArr)-1].(map[string]any); okL {
								unitName = uk
								end = wave3FinPlain(last["end"], 24)
								val = wave3FinPlain(last["val"], 40)
								form = wave3FinPlain(last["form"], 20)
								break
							}
						}
					}
					if unitName == "" {
						continue
					}
					tblRows = append(tblRows, []string{tax, tag, unitName, end, val, form})
					records = append(records, map[string]any{
						"taxonomy": tax,
						"tag":      tag,
						"label":    label,
						"unit":     unitName,
						"end":      end,
						"val":      val,
						"form":     form,
					})
				}
				// Closing '}' of this taxonomy's concept map
				if _, errEnd := dec.Token(); errEnd != nil {
					goto doneStream
				}
			}
			goto doneStream
		default:
			if wave3FinSkipJSONValue(dec) != nil {
				goto doneStream
			}
		}
	}

doneStream:
	if len(records) == 0 {
		return nil, false
	}
	title := fmt.Sprintf("%s (CIK %s) — SEC XBRL Company Facts", wave3FinFirstNonEmpty(entity, "Company Facts"), cik)
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(escapeDeclMarkdownBrackets(title))
	md.WriteString("\n\n")
	md.WriteString(fmt.Sprintf("- **Entity:** %s\n", escapeDeclMarkdownBrackets(wave3FinFirstNonEmpty(entity, cik))))
	if cik != "" {
		md.WriteString(fmt.Sprintf("- **CIK:** `%s`\n", sanitizeDeclInlineCodeVal(cik)))
	}
	if sawMoreConcepts {
		md.WriteString(fmt.Sprintf("- **Returned Concepts:** %d (bounded streaming prefix)\n\n", len(records)))
	} else {
		md.WriteString(fmt.Sprintf("- **Total Concepts:** %d (showing %d)\n\n", totalConcepts, len(records)))
	}
	md.WriteString("## Company Facts (Bounded Sample)\n\n")
	md.WriteString(wave3FinBuildTable([]string{"Taxonomy", "Tag", "Unit", "Period End", "Latest Value", "Form"}, tblRows))

	doc := &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md.String(),
		Records:  records,
		Returned: wave3FinIntPtr(len(records)),
	}
	if sawMoreConcepts {
		doc.Truncated = wave3FinBoolPtr(true)
		doc.NextCursor = strconv.Itoa(len(records))
	} else {
		doc.Total = wave3FinIntPtr(totalConcepts)
		if totalConcepts > len(records) {
			doc.Truncated = wave3FinBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
	}
	return doc, true
}

func wave3FinOrderSECUnits(unitsMap map[string]any) []string {
	keys := wave3FinSortedStringKeys(unitsMap)
	if len(keys) <= 1 {
		return keys
	}
	ordered := make([]string, 0, len(keys))
	for _, pref := range []string{"USD", "shares", "pure"} {
		for _, k := range keys {
			if k == pref {
				ordered = append(ordered, k)
			}
		}
	}
	for _, k := range keys {
		if k != "USD" && k != "shares" && k != "pure" {
			ordered = append(ordered, k)
		}
	}
	return ordered
}

// ── #391 MSRB EMMA Municipal Bond Disclosures HTML ──────────────────────────────────────────────

func wave3FinExtractMSRBEmmaHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3FinanceMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	h1 := SanitizeSchemaPlainField(doc.Text("h1"), 220)
	metaTitle := wave3FinExtractTitleBounded(rawHTML)
	title := wave3FinFirstNonEmpty(h1, metaTitle)
	if wave3FinIsNegativeTitle(title) || wave3FinRxGenericTitle.MatchString(strings.TrimSpace(title)) {
		if doc.First("table") == nil && doc.First("dl") == nil {
			return nil
		}
	}

	bodyText := SanitizeSchemaPlainField(doc.Text("main"), 8000)
	if bodyText == "" {
		bodyText = SanitizeSchemaPlainField(doc.Text("body"), 8000)
	}
	cusip := ""
	if m := wave3FinRxCUSIPLabeled.FindStringSubmatch(bodyText); len(m) >= 2 {
		cusip = strings.ToUpper(m[1])
	} else if m := wave3FinRxCUSIP.FindStringSubmatch(strings.ToUpper(baseURL + " " + title + " " + bodyText)); len(m) >= 2 {
		cusip = m[1]
	}

	dl := doc.DLMap("dl")
	rows := doc.TableRows("table")

	var links []string
	seenLinks := make(map[string]bool)
	for _, a := range doc.Select("a", 60) {
		href := a.AttrOrEmpty("href")
		hl := strings.ToLower(href)
		if strings.Contains(hl, "official") || strings.Contains(hl, "/er/") || strings.Contains(hl, "/security/") || strings.Contains(hl, "/issueview/") || strings.HasSuffix(hl, ".pdf") {
			if safe := wave3FinSafeHTTPSLink(href, baseURL); safe != "" && !seenLinks[safe] && len(links) < 15 {
				seenLinks[safe] = true
				links = append(links, safe)
			}
		}
	}

	coupon := ""
	if m := wave3FinRxCoupon.FindStringSubmatch(bodyText); len(m) >= 2 {
		coupon = SanitizeSchemaPlainField(m[1], 32)
	}
	maturity := ""
	if m := wave3FinRxMaturity.FindStringSubmatch(bodyText); len(m) >= 2 {
		maturity = SanitizeSchemaPlainField(m[1], 40)
	}
	dated := ""
	if m := wave3FinRxDatedDate.FindStringSubmatch(bodyText); len(m) >= 2 {
		dated = SanitizeSchemaPlainField(m[1], 40)
	}
	amount := ""
	if m := wave3FinRxAmount.FindStringSubmatch(bodyText); len(m) >= 2 {
		amount = SanitizeSchemaPlainField(m[1], 40)
	}

	// Require genuine EMMA municipal security / disclosure content
	if cusip == "" && len(dl) == 0 && len(rows) < 2 && len(links) == 0 {
		return nil
	}

	if title == "" {
		if cusip != "" {
			title = "MSRB EMMA Security " + cusip
		} else {
			title = "MSRB EMMA Municipal Bond Disclosure"
		}
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(escapeDeclMarkdownBrackets(title))
	md.WriteString("\n\n")
	if cusip != "" {
		md.WriteString("- **CUSIP:** `")
		md.WriteString(sanitizeDeclInlineCodeVal(cusip))
		md.WriteString("`\n")
	}
	for _, pair := range [][2]string{
		{"Coupon Rate", coupon},
		{"Maturity Date", maturity},
		{"Dated Date", dated},
		{"Amount", amount},
	} {
		if pair[1] != "" {
			md.WriteString("- **")
			md.WriteString(pair[0])
			md.WriteString(":** ")
			md.WriteString(escapeDeclMarkdownBrackets(pair[1]))
			md.WriteByte('\n')
		}
	}
	if len(dl) > 0 {
		dlKeys := make([]string, 0, len(dl))
		for k := range dl {
			dlKeys = append(dlKeys, k)
		}
		sort.Strings(dlKeys)
		for _, k := range dlKeys {
			ck := SanitizeSchemaPlainField(k, 80)
			cv := SanitizeSchemaPlainField(dl[k], 200)
			if ck != "" && cv != "" {
				md.WriteString("- **")
				md.WriteString(escapeDeclMarkdownBrackets(ck))
				md.WriteString(":** ")
				md.WriteString(escapeDeclMarkdownBrackets(cv))
				md.WriteByte('\n')
			}
		}
	}

	var records []map[string]any
	totalRows := 0
	if len(rows) >= 2 && len(rows[0]) >= 2 {
		hdr := rows[0]
		cols := len(hdr)
		if cols > 6 {
			cols = 6
		}
		cleanHdr := make([]string, cols)
		for i := 0; i < cols; i++ {
			cleanHdr[i] = wave3FinFirstNonEmpty(SanitizeSchemaPlainField(hdr[i], 60), fmt.Sprintf("Col %d", i+1))
		}
		var tblRows [][]string
		for _, r := range rows[1:] {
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
			if !nonEmpty {
				continue
			}
			totalRows++
			if len(tblRows) < wave3FinanceMaxRecords {
				tblRows = append(tblRows, dr)
				rec := map[string]any{}
				if cusip != "" {
					rec["cusip"] = cusip
				}
				for c, hName := range cleanHdr {
					if dr[c] != "" {
						rec[hName] = dr[c]
					}
				}
				records = append(records, rec)
			}
		}
		if len(tblRows) > 0 {
			md.WriteString("\n## Securities & Disclosures\n\n")
			md.WriteString(wave3FinBuildTable(cleanHdr, tblRows))
			md.WriteByte('\n')
		}
	}

	if len(records) == 0 && (cusip != "" || len(dl) > 0) {
		rec := map[string]any{"title": title}
		if cusip != "" {
			rec["cusip"] = cusip
		}
		if coupon != "" {
			rec["coupon"] = coupon
		}
		if maturity != "" {
			rec["maturityDate"] = maturity
		}
		if amount != "" {
			rec["amount"] = amount
		}
		records = append(records, rec)
		totalRows = 1
	}

	if len(links) > 0 {
		md.WriteString("\n## Disclosure Links\n\n")
		for _, l := range links {
			md.WriteString("- ")
			md.WriteString(l)
			md.WriteByte('\n')
		}
	}

	res := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3FinExtractMetaBounded(rawHTML, "description"),
		Markdown:    strings.TrimSpace(md.String()),
		Links:       links,
		Records:     records,
	}
	if totalRows > 0 {
		res.Total = wave3FinIntPtr(totalRows)
		res.Returned = wave3FinIntPtr(len(records))
		if totalRows > len(records) {
			res.Truncated = wave3FinBoolPtr(true)
			res.NextCursor = strconv.Itoa(len(records))
		}
	}
	return res
}

// ── #392 FFIEC Central Data Repository (HTML + JSON) ────────────────────────────────────────────

func wave3FinExtractFFIECCDRHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3FinanceMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := wave3FinFirstNonEmpty(
		SanitizeSchemaPlainField(doc.Text("h1"), 200),
		SanitizeSchemaPlainField(doc.Text("h2"), 200),
		wave3FinExtractTitleBounded(rawHTML),
	)
	if wave3FinIsNegativeTitle(title) || wave3FinRxGenericTitle.MatchString(strings.TrimSpace(title)) {
		if doc.First("table") == nil && doc.First("select") == nil {
			return nil
		}
	}

	var links []string
	seenLinks := make(map[string]bool)
	for _, a := range doc.Select("a", 80) {
		href := a.AttrOrEmpty("href")
		hl := strings.ToLower(href)
		if strings.Contains(hl, "/public/") || strings.Contains(hl, "download") || strings.Contains(hl, "facsimile") || strings.Contains(hl, "xbrl") || strings.Contains(hl, "ubpr") {
			if safe := wave3FinSafeHTTPSLink(href, baseURL); safe != "" && !seenLinks[safe] && len(links) < 15 {
				seenLinks[safe] = true
				links = append(links, safe)
			}
		}
	}

	var periods []string
	var products []string
	for _, sel := range doc.Select("select", 10) {
		selName := strings.ToLower(sel.AttrOrEmpty("name") + " " + sel.AttrOrEmpty("id"))
		isPeriod := strings.Contains(selName, "period") || strings.Contains(selName, "date") || strings.Contains(selName, "quarter")
		for _, opt := range sel.Select("option", 30) {
			txt := SanitizeSchemaPlainField(opt.Text(), 140)
			if txt == "" || strings.HasPrefix(strings.ToLower(txt), "--") || strings.EqualFold(txt, "select") {
				continue
			}
			if isPeriod || wave3FinIsValidDateToken(txt) {
				periods = append(periods, txt)
			} else {
				products = append(products, txt)
			}
		}
	}

	rows := doc.TableRows("table")
	var records []map[string]any
	totalRows := 0
	var md strings.Builder
	if title == "" {
		title = "FFIEC Central Data Repository"
	}
	md.WriteString("# ")
	md.WriteString(escapeDeclMarkdownBrackets(title))
	md.WriteString("\n\n")

	if len(products) > 0 {
		md.WriteString("## Data Products & Report Types\n\n")
		for i, p := range products {
			if i >= wave3FinanceMaxRecords {
				break
			}
			md.WriteString("- ")
			md.WriteString(escapeDeclMarkdownBrackets(p))
			md.WriteByte('\n')
		}
		md.WriteByte('\n')
	}

	if len(periods) > 0 {
		md.WriteString("## Reporting Periods\n\n")
		limit := len(periods)
		if limit > 12 {
			limit = 12
		}
		md.WriteString("- **Available Periods:** ")
		md.WriteString(escapeDeclMarkdownBrackets(strings.Join(periods[:limit], ", ")))
		md.WriteString("\n\n")
	}

	if len(rows) >= 2 && len(rows[0]) >= 2 {
		hdr := rows[0]
		cols := len(hdr)
		if cols > 6 {
			cols = 6
		}
		cleanHdr := make([]string, cols)
		for i := 0; i < cols; i++ {
			cleanHdr[i] = wave3FinFirstNonEmpty(SanitizeSchemaPlainField(hdr[i], 60), fmt.Sprintf("Col %d", i+1))
		}
		var tblRows [][]string
		for _, r := range rows[1:] {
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
			if !nonEmpty {
				continue
			}
			totalRows++
			if len(tblRows) < wave3FinanceMaxRecords {
				tblRows = append(tblRows, dr)
				rec := map[string]any{}
				for c, hName := range cleanHdr {
					if dr[c] != "" {
						rec[hName] = dr[c]
					}
				}
				records = append(records, rec)
			}
		}
		if len(tblRows) > 0 {
			md.WriteString("## CDR Records\n\n")
			md.WriteString(wave3FinBuildTable(cleanHdr, tblRows))
			md.WriteByte('\n')
		}
	}

	if len(records) == 0 && (len(products) > 0 || len(periods) > 0) {
		for _, p := range products {
			if len(records) >= wave3FinanceMaxRecords {
				break
			}
			records = append(records, map[string]any{"product": p})
			totalRows++
		}
		if len(records) == 0 {
			for _, per := range periods {
				if len(records) >= wave3FinanceMaxRecords {
					break
				}
				records = append(records, map[string]any{"reportingPeriod": per})
				totalRows++
			}
		}
	}

	if len(records) == 0 && len(links) == 0 {
		return nil
	}

	if len(links) > 0 {
		md.WriteString("\n## Public CDR Links\n\n")
		for _, l := range links {
			md.WriteString("- ")
			md.WriteString(l)
			md.WriteByte('\n')
		}
	}

	res := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.TrimSpace(md.String()),
		Links:       links,
		Records:     records,
	}
	if totalRows > 0 {
		res.Total = wave3FinIntPtr(totalRows)
		res.Returned = wave3FinIntPtr(len(records))
		if totalRows > len(records) {
			res.Truncated = wave3FinBoolPtr(true)
			res.NextCursor = strconv.Itoa(len(records))
		}
	}
	return res
}

func wave3FinFormatFFIECCDRJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if arr, isArr := parsed.([]any); isArr {
		if len(arr) == 0 {
			return nil, false
		}
		total := len(arr)
		var records []map[string]any
		var periodStrs []string
		var tblRows [][]string
		var tblHeaders []string

		for i, item := range arr {
			if i >= wave3FinanceMaxRecords {
				break
			}
			switch tv := item.(type) {
			case string:
				p := SanitizeSchemaPlainField(tv, 40)
				if p != "" {
					periodStrs = append(periodStrs, p)
					records = append(records, map[string]any{"reportingPeriod": p})
				}
			case map[string]any:
				if len(tblHeaders) == 0 {
					for _, k := range wave3FinSortedStringKeys(tv) {
						if len(tblHeaders) < 6 {
							tblHeaders = append(tblHeaders, k)
						}
					}
				}
				row := make([]string, len(tblHeaders))
				rec := map[string]any{}
				for ci, k := range tblHeaders {
					v := wave3FinPlain(tv[k], 120)
					row[ci] = v
					if v != "" {
						rec[k] = v
					}
				}
				if len(rec) > 0 {
					tblRows = append(tblRows, row)
					records = append(records, rec)
				}
			}
		}
		if len(records) == 0 {
			return nil, false
		}
		title := "FFIEC CDR Public Web Service"
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(escapeDeclMarkdownBrackets(title))
		md.WriteString("\n\n")
		md.WriteString(fmt.Sprintf("- **Total Items:** %d\n\n", total))
		if len(periodStrs) > 0 {
			md.WriteString("## Reporting Periods\n\n")
			for _, p := range periodStrs {
				md.WriteString("- ")
				md.WriteString(escapeDeclMarkdownBrackets(p))
				md.WriteByte('\n')
			}
		} else if len(tblRows) > 0 {
			md.WriteString(wave3FinBuildTable(tblHeaders, tblRows))
		}
		doc := &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: strings.TrimSpace(md.String()),
			Records:  records,
			Total:    wave3FinIntPtr(total),
			Returned: wave3FinIntPtr(len(records)),
		}
		if total > len(records) {
			doc.Truncated = wave3FinBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
		return doc, true
	}

	if obj, isObj := parsed.(map[string]any); isObj {
		keys := wave3FinSortedStringKeys(obj)
		if len(keys) == 0 {
			return nil, false
		}
		title := "FFIEC CDR Public Web Service Record"
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(title)
		md.WriteString("\n\n")
		rec := map[string]any{}
		for _, k := range keys {
			if val := wave3FinPlain(obj[k], 160); val != "" {
				md.WriteString("- **")
				md.WriteString(escapeDeclMarkdownBrackets(SanitizeSchemaPlainField(k, 60)))
				md.WriteString(":** ")
				md.WriteString(escapeDeclMarkdownBrackets(val))
				md.WriteByte('\n')
				rec[k] = val
			}
		}
		if len(rec) == 0 {
			return nil, false
		}
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: strings.TrimSpace(md.String()),
			Records:  []map[string]any{rec},
			Total:    wave3FinIntPtr(1),
			Returned: wave3FinIntPtr(1),
		}, true
	}
	return nil, false
}
