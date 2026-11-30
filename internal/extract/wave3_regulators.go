package extract

import (
	"bytes"
	"encoding/json"
	stdhtml "html"
	"math"
	"net/url"
	"strconv"
	"strings"
)

const (
	wave3K1MaxHTMLBytes = 4 * 1024 * 1024
	wave3K1MaxJSONBytes = 4 * 1024 * 1024
	wave3K1MaxRecords   = 25
)

var (
	wave3K1RxNotFoundTitle  = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|406|page\s+not\s+found|case\s+not\s+found|not\s+found|not\s+acceptable|bad\s+request|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|403\s+forbidden|forbidden|403\s+error)(?:\b|$)`)
	wave3K1RxMaintTitle     = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3K1RxErrorTitle     = newLazyRegexp(`(?i)^(?:(?:(?:400|401|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:400|401|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:400|401|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3K1RxGenericTitle   = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|cases|legal\s+library|ecfs|uls|adams)$`)
	wave3K1RxHTMLTag        = newLazyRegexp(`<[^>]+>`)
	wave3K1RxSpaceCollapse  = newLazyRegexp(`[ \t\r\n]+`)
	wave3K1RxHref           = newLazyRegexp(`(?i)<a\b[^>]*\bhref\s*=\s*["']([^"'#][^"']*)["'][^>]*>(.*?)</a>`)
	wave3K1RxTRow           = newLazyRegexp(`(?is)<tr\b[^>]*>(.*?)</tr>`)
	wave3K1RxTCell          = newLazyRegexp(`(?is)<t[dh]\b[^>]*>(.*?)</t[dh]>`)
	wave3K1RxDateLike       = newLazyRegexp(`\b(?:\d{4}-\d{2}-\d{2}|\d{1,2}[-/]\d{1,2}[-/]\d{2,4}|(?:January|February|March|April|May|June|July|August|September|October|November|December|Jan|Feb|Mar|Apr|Jun|Jul|Aug|Sep|Oct|Nov|Dec)\.?\s+\d{1,2},\s+\d{4})\b`)
	wave3K1RxISODate        = newLazyRegexp(`^\d{4}-\d{2}-\d{2}`)
	wave3K1RxMoney          = newLazyRegexp(`\$[0-9]{1,3}(?:,[0-9]{3})*(?:\.[0-9]{2})?(?:\s*(?:million|billion))?`)
	wave3K1RxNLRBCaseNo     = newLazyRegexp(`(?i)\b\d{2}-[A-Z]{2}-\d{5,7}\b`)
	wave3K1RxNLRBField      = newLazyRegexp(`(?is)<b[^>]*>\s*(Case Number|Date Filed|Status|Location|Region Assigned)\s*:?\s*</b>\s*([^<\r\n]+)`)
	wave3K1RxFTCMatter      = newLazyRegexp(`(?is)(?:Matter(?:/File)?\s*Number|File\s*Number|Civil\s*Action\s*Number|Docket\s*Number)\s*:?\s*</(?:dt|th|strong|b|span|div|label)>\s*(?:<[^>]+>\s*)*([A-Z0-9][A-Z0-9\-\.\s/:]{2,48})`)
	wave3K1RxCallSign       = newLazyRegexp(`\b[KW][A-Z0-9]{2,6}\b`)
	wave3K1RxAccession      = newLazyRegexp(`\bML\d{8,11}\b`)
	wave3K1RxReleaseNum     = newLazyRegexp(`(?i)\b(?:Release\s+(?:Number|No\.?)\s*[:#]?\s*|OCC\s+(?:Bulletin|News\s+Release)\s+)([A-Z0-9\-]{4,24})`)
	wave3K1RxTitleTag       = newLazyRegexp(`(?is)<title\b[^>]*>(.*?)</title>`)
	wave3RxEmptyRootDiv     = newLazyRegexp(`(?i)<div\b[^>]*\bid=["'](?:root|app|__next|react-root)["'][^>]*>\s*</div>`)
	wave3RxEmptyRootDivMain = newLazyRegexp(`(?i)<div\b[^>]*\bid=["'](?:root|app|__next|react-root|main-content)["'][^>]*>\s*</div>`)
)

func wave3HasEmptyRootDivShell(rawHTML, probeLower string, includeMainContent bool) bool {
	rx := wave3RxEmptyRootDiv
	if includeMainContent {
		rx = wave3RxEmptyRootDivMain
	}
	if strings.Contains(probeLower, "<div") && wave3HasRootDivIDLiteral(probeLower, includeMainContent) && rx.MatchString(probeLower) {
		return true
	}
	if len(rawHTML) > 65536 && len(rawHTML) <= 262144 {
		tail := rawHTML[65400:]
		if indexFoldASCIIExtract(tail, "<div") >= 0 && wave3HasRootDivIDLiteral(tail, includeMainContent) && rx.MatchString(tail) {
			return true
		}
	}
	return false
}

// wave3RootDivIDLiterals are the only `id=` values the empty-root-div regexes accept, quoted either way.
var wave3RootDivIDLiterals = []string{
	`id="root"`, `id='root'`, `id="app"`, `id='app'`, `id="__next"`, `id='__next'`, `id="react-root"`, `id='react-root'`,
}

var wave3MainContentIDLiterals = []string{`id="main-content"`, `id='main-content'`}

// wave3HasRootDivIDLiteral is a literal pre-check for wave3RxEmptyRootDiv[Main]: those regexes can only match text
// containing one of these `id=` literals, so skipping the regex without one never changes the result. It keeps the
// regex off pages full of `<div` starts with no such id (a long unterminated tag made it the slowest step).
func wave3HasRootDivIDLiteral(s string, includeMainContent bool) bool {
	// Case-insensitive like the regexes ((?i)), whatever case the caller's text is in.
	has := func(lit string) bool { return indexFoldASCIIExtract(s, lit) >= 0 }
	for _, lit := range wave3RootDivIDLiterals {
		if has(lit) {
			return true
		}
	}
	if includeMainContent {
		for _, lit := range wave3MainContentIDLiterals {
			if has(lit) {
				return true
			}
		}
	}
	return false
}

// registerBuiltinHTMLModesWave3Regulators registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Regulators() {
	for _, mode := range []string{
		"dol_enforcement_html",
		"osha_establishment_html",
		"nlrb_cases_html",
		"eeoc_litigation_html",
		"ftc_cases_html",
		"fcc_ecfs_html",
		"fcc_uls_html",
		"ferc_nrc_dockets_html",
		"financial_regulators_html",
		"oversight_gov_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return wave3K1RunHTMLModeCore(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3RegulatorsHTMLMode reports whether mode is one of the 10 Category K Part 1 HTML extractors (#279-#288).
func IsWave3RegulatorsHTMLMode(mode string) bool {
	switch mode {
	case "dol_enforcement_html",
		"osha_establishment_html",
		"nlrb_cases_html",
		"eeoc_litigation_html",
		"ftc_cases_html",
		"fcc_ecfs_html",
		"fcc_uls_html",
		"ferc_nrc_dockets_html",
		"financial_regulators_html",
		"oversight_gov_html":
		return true
	default:
		return false
	}
}

// RunWave3RegulatorsHTMLMode executes a Category K Part 1 HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3RegulatorsHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	if !IsWave3RegulatorsHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	res := wave3K1RunHTMLModeCore(mode, rawHTML, baseURL, wave3K1DefaultExtractorID(mode))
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

// IsWave3RegulatorsJSONMode reports whether mode is one of the Category K Part 1 JSON formatters.
func IsWave3RegulatorsJSONMode(mode string) bool {
	switch mode {
	case "dol_enforcement_json",
		"fcc_ecfs_json",
		"fcc_uls_json":
		return true
	default:
		return false
	}
}

// FormatWave3RegulatorsJSONDoc formats a Category K Part 1 JSON payload into DeclarativeFormattedDoc.
func FormatWave3RegulatorsJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3RegulatorsJSONMode(mode) || len(raw) == 0 || len(raw) > wave3K1MaxJSONBytes {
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
	case "dol_enforcement_json":
		doc, handled = wave3K1FormatDOLJSON(parsed, origURL)
	case "fcc_ecfs_json":
		doc, handled = wave3K1FormatFCCECFSJSON(parsed, origURL)
	case "fcc_uls_json":
		doc, handled = wave3K1FormatFCCULSJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3K1FinalizeDoc(doc), true
}

// FormatWave3RegulatorsJSONMode formats a Category K Part 1 JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3RegulatorsJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3RegulatorsJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave3K1DefaultExtractorID(mode string) string {
	switch mode {
	case "dol_enforcement_html":
		return "dol-enforcement"
	case "osha_establishment_html":
		return "osha-establishment"
	case "nlrb_cases_html":
		return "nlrb-cases"
	case "eeoc_litigation_html":
		return "eeoc-litigation"
	case "ftc_cases_html":
		return "ftc-cases"
	case "fcc_ecfs_html":
		return "fcc-ecfs"
	case "fcc_uls_html":
		return "fcc-uls"
	case "ferc_nrc_dockets_html":
		return "ferc-nrc-dockets"
	case "financial_regulators_html":
		return "financial-regulators-enforcement"
	case "oversight_gov_html":
		return "oversight-gov"
	default:
		return ""
	}
}

func wave3K1RunHTMLModeCore(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3K1MaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3K1MaxHTMLBytes)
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

	// Cheap byte prefilter BEFORE negative-shell checks or DOM extraction.
	if !wave3K1MatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if wave3K1HasCommonNegativeShell(rawHTML, probeLower, urlLower) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3K1DefaultExtractorID(mode)
	}

	switch mode {
	case "dol_enforcement_html":
		return wave3K1ExtractDOLHTML(rawHTML, probeLower, baseURL, extractorID)
	case "osha_establishment_html":
		return wave3K1ExtractOSHAHTML(rawHTML, baseURL, extractorID)
	case "nlrb_cases_html":
		return wave3K1ExtractNLRBHTML(rawHTML, baseURL, urlLower, extractorID)
	case "eeoc_litigation_html":
		return wave3K1ExtractEEOCHTML(rawHTML, baseURL, extractorID)
	case "ftc_cases_html":
		return wave3K1ExtractFTCHTML(rawHTML, baseURL, extractorID)
	case "fcc_ecfs_html":
		return wave3K1ExtractFCCECFSHTML(rawHTML, baseURL, extractorID)
	case "fcc_uls_html":
		return wave3K1ExtractFCCULSHTML(rawHTML, baseURL, extractorID)
	case "ferc_nrc_dockets_html":
		return wave3K1ExtractFERCNRCHTML(rawHTML, baseURL, urlLower, extractorID)
	case "financial_regulators_html":
		return wave3K1ExtractFinRegHTML(rawHTML, baseURL, urlLower, extractorID)
	case "oversight_gov_html":
		return wave3K1ExtractOversightHTML(rawHTML, baseURL, extractorID)
	default:
		return nil
	}
}

func wave3K1MatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "dol_enforcement_html":
		return strings.Contains(urlLower, "dol.gov") ||
			strings.Contains(probeLower, "dol.gov") ||
			strings.Contains(probeLower, "department of labor") ||
			strings.Contains(probeLower, "wage and hour division") ||
			strings.Contains(probeLower, "whd_enforcement")
	case "osha_establishment_html":
		return strings.Contains(urlLower, "osha.gov") ||
			strings.Contains(probeLower, "osha.gov") ||
			strings.Contains(probeLower, "occupational safety and health") ||
			strings.Contains(probeLower, "/pls/imis/") ||
			strings.Contains(probeLower, "establishment")
	case "nlrb_cases_html":
		return strings.Contains(urlLower, "nlrb.gov") ||
			strings.Contains(probeLower, "nlrb.gov") ||
			strings.Contains(probeLower, "national labor relations board") ||
			strings.Contains(probeLower, "case_docket_activity")
	case "eeoc_litigation_html":
		return strings.Contains(urlLower, "eeoc.gov") ||
			strings.Contains(probeLower, "eeoc.gov") ||
			strings.Contains(probeLower, "equal employment opportunity commission")
	case "ftc_cases_html":
		return strings.Contains(urlLower, "ftc.gov") ||
			strings.Contains(probeLower, "ftc.gov") ||
			strings.Contains(probeLower, "federal trade commission")
	case "fcc_ecfs_html":
		return strings.Contains(urlLower, "fcc.gov/ecfs") ||
			strings.Contains(probeLower, "electronic comment filing") ||
			strings.Contains(probeLower, "ecfs")
	case "fcc_uls_html":
		return strings.Contains(urlLower, "wireless2.fcc.gov") ||
			strings.Contains(urlLower, "opendata.fcc.gov") ||
			strings.Contains(urlLower, "data.fcc.gov") ||
			strings.Contains(probeLower, "universal licensing system") ||
			strings.Contains(probeLower, "ulsapp")
	case "ferc_nrc_dockets_html":
		return strings.Contains(urlLower, "ferc.gov") ||
			strings.Contains(urlLower, "nrc.gov") ||
			strings.Contains(probeLower, "ferc") ||
			strings.Contains(probeLower, "nrc.gov") ||
			strings.Contains(probeLower, "elibrary") ||
			strings.Contains(probeLower, "adams")
	case "financial_regulators_html":
		return strings.Contains(urlLower, "cftc.gov") ||
			strings.Contains(urlLower, "occ.gov") ||
			strings.Contains(urlLower, "fincen.gov") ||
			strings.Contains(probeLower, "cftc.gov") ||
			strings.Contains(probeLower, "occ.gov") ||
			strings.Contains(probeLower, "fincen.gov") ||
			strings.Contains(probeLower, "commodity futures trading commission") ||
			strings.Contains(probeLower, "office of the comptroller of the currency") ||
			strings.Contains(probeLower, "financial crimes enforcement network")
	case "oversight_gov_html":
		return strings.Contains(urlLower, "oversight.gov") ||
			strings.Contains(probeLower, "oversight.gov") ||
			strings.Contains(probeLower, "inspector general")
	default:
		return false
	}
}

// ── Shared Negative-Shell, Sanitizing & DOM Helpers ──────────────────────────────────────────────

func wave3K1IsNegativeURL(urlLower string) bool {
	if urlLower == "" {
		return false
	}
	if strings.Contains(urlLower, "/404") ||
		strings.Contains(urlLower, "/not-found") ||
		strings.Contains(urlLower, "/maintenance") ||
		strings.Contains(urlLower, "missing_key.html") ||
		strings.Contains(urlLower, "error=true") {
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

func wave3K1IsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave3K1RxNotFoundTitle.MatchString(t) ||
		wave3K1RxMaintTitle.MatchString(t) ||
		wave3K1RxErrorTitle.MatchString(t)
}

func wave3K1IsGenericTitle(title string) bool {
	return wave3K1RxGenericTitle.MatchString(strings.TrimSpace(title))
}

func wave3K1HasEmptyTitleTag(probeLower string) bool {
	m := wave3K1RxTitleTag.FindStringSubmatch(probeLower)
	if len(m) < 2 {
		return false
	}
	return strings.TrimSpace(wave3K1RxHTMLTag.ReplaceAllString(m[1], "")) == ""
}

func wave3K1HasCommonNegativeShell(rawHTML, probeLower, urlLower string) bool {
	if wave3K1IsNegativeURL(urlLower) {
		return true
	}
	hasRealBodyMarkers := hasJSONLDScriptToken(probeLower) ||
		strings.Contains(probeLower, "<h1") ||
		strings.Contains(probeLower, "<article") ||
		strings.Contains(probeLower, "<table") ||
		strings.Contains(probeLower, "<main") ||
		strings.Contains(probeLower, "__next_data__") ||
		strings.Contains(probeLower, "__nuxt__")
	if !hasRealBodyMarkers && len(rawHTML) > 65536 {
		tail := rawHTML[65536:]
		hasRealBodyMarkers = indexFoldASCIIExtract(tail, "<h1") >= 0 ||
			indexFoldASCIIExtract(tail, "<article") >= 0 ||
			indexFoldASCIIExtract(tail, "<table") >= 0 ||
			indexFoldASCIIExtract(tail, "application/ld+json") >= 0
	}
	if (strings.Contains(probeLower, "challenge-platform") || strings.Contains(probeLower, "/cdn-cgi/challenge-platform")) &&
		len(rawHTML) < 16384 && !hasRealBodyMarkers {
		return true
	}
	for _, marker := range []string{
		"cf-browser-verification",
		"cf-turnstile",
		"_cf_chl_opt",
		"cf_chl_opt",
		"attention required! | cloudflare",
		"just a moment...",
		"errors.edgesuite.net",
		"error from cloudfront",
		"generated by cloudfront",
		"the request could not be satisfied",
		"you don't have permission to access",
		"<title>access denied</title>",
		"<title>403 forbidden</title>",
		"<title>403 error</title>",
		"<title>not acceptable</title>",
		"<title>406 not acceptable</title>",
		"bad request. reference:",
		"missing authentication token",
		"api key is either incorrect or missing",
		"api_key_missing",
		"no api_key was supplied",
		`rx-contentitemname" content="404"`,
		"page not found | fincen.gov",
		"404 page not found",
		"window.kpsdk",
		"kp_uidz",
		"_incapsula_resource",
		"incapsula incident",
		"x-amzn-waf-action",
		"the requested url was rejected",
		"your support id is",
		"var dd=",
		"var dd =",
		"dd={'rt'",
		"geo.captcha-delivery.com",
		"captcha-delivery.com",
		"please enable js and disable any ad blocker",
	} {
		if strings.Contains(probeLower, marker) {
			return true
		}
	}
	title := extractTitleLinearQuick(rawHTML)
	if wave3K1IsNegativeTitle(title) {
		return true
	}
	if wave3K1HasEmptyTitleTag(probeLower) &&
		!strings.Contains(probeLower, "<article") &&
		!strings.Contains(probeLower, "<table") &&
		wave3K1ExtractH1(rawHTML) == "" {
		return true
	}
	hasAppRoot := strings.Contains(probeLower, "<app-root></app-root>")
	if !hasAppRoot && len(rawHTML) > 65536 && len(rawHTML) <= 262144 {
		hasAppRoot = indexFoldASCIIExtract(rawHTML[65536:], "<app-root></app-root>") >= 0
	}
	hasTailRealMarkers := len(rawHTML) > 65536 &&
		(indexFoldASCIIExtract(rawHTML[65536:], "<h1") >= 0 ||
			indexFoldASCIIExtract(rawHTML[65536:], "<article") >= 0 ||
			indexFoldASCIIExtract(rawHTML[65536:], "<table") >= 0)
	if hasAppRoot &&
		!hasJSONLDScriptToken(rawHTML) &&
		!strings.Contains(probeLower, "<h1") &&
		!strings.Contains(probeLower, "<article") &&
		!strings.Contains(probeLower, "<table") &&
		!hasTailRealMarkers &&
		wave3K1ExtractH1(rawHTML) == "" {
		return true
	}
	hasDivRoot := wave3HasEmptyRootDivShell(rawHTML, probeLower, false)
	if hasDivRoot &&
		!hasJSONLDScriptToken(rawHTML) &&
		!strings.Contains(probeLower, "<h1") &&
		!strings.Contains(probeLower, "<article") &&
		!strings.Contains(probeLower, "<table") &&
		!hasTailRealMarkers &&
		wave3K1ExtractH1(rawHTML) == "" {
		return true
	}
	return false
}

func wave3K1IsGenericJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	for _, k := range []string{"error", "errors", "Errors", "error_message", "errorMessage", "errorCode", "error_description", "fault"} {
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
					if k == "Errors" {
						if errVal, okE := tv["Err"]; okE && errVal != nil {
							if s, okS := errVal.(string); !okS || strings.TrimSpace(s) != "" {
								return true
							}
						}
						continue
					}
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
		if f, ok := wave3K1FloatVal(obj[k]); ok && f >= 400 {
			return true
		}
	}
	if st := strings.ToUpper(wave3K1Plain(obj["status"], 48)); st == "ERROR" || st == "ERR" || st == "NOT_FOUND" || st == "PERMISSION_DENIED" || st == "UNAUTHENTICATED" || st == "NOTAUTHENTICATED" {
		return true
	}
	if msg := wave3K1Plain(obj["message"], 200); msg != "" && len(obj) <= 3 {
		lm := strings.ToLower(msg)
		if strings.Contains(lm, "unauthorized") || strings.Contains(lm, "not found") ||
			strings.Contains(lm, "invalid") || strings.Contains(lm, "forbidden") ||
			strings.Contains(lm, "missing authentication") || strings.Contains(lm, "api key") ||
			strings.Contains(lm, "no http resource") {
			return true
		}
	}
	return false
}

func wave3K1CleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = wave3K1RxHTMLTag.ReplaceAllString(s, " ")
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	return strings.TrimSpace(wave3K1RxSpaceCollapse.ReplaceAllString(s, " "))
}

func wave3K1Plain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3K1StringVal(v), maxLen)
}

func wave3K1FirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3K1StringVal(v any) string {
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

func wave3K1FloatVal(v any) (float64, bool) {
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

func wave3K1Map(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func wave3K1Slice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func wave3K1IntPtr(n int) *int {
	v := n
	return &v
}

func wave3K1BoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave3K1AddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3K1ExtractH1(rawHTML string) string {
	inner, ok := findElementInnerLinearDeclHTML(rawHTML, "h1", nil, 0)
	if !ok {
		return ""
	}
	return wave3K1CleanText(inner)
}

func wave3K1ExtractMeta(rawHTML, key string) string {
	target := strings.ToLower(strings.TrimSpace(key))
	pos := 0
	for i := 0; i < 64 && pos < len(rawHTML); i++ {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "meta", nil, pos)
		if !ok {
			break
		}
		pos = open.openEnd
		nameVal, _ := getAttrValueLinearDeclHTML(open.attrStr, "name")
		propVal, _ := getAttrValueLinearDeclHTML(open.attrStr, "property")
		if strings.EqualFold(strings.TrimSpace(nameVal), target) || strings.EqualFold(strings.TrimSpace(propVal), target) {
			if content, okC := getAttrValueLinearDeclHTML(open.attrStr, "content"); okC {
				return wave3K1CleanText(content)
			}
		}
	}
	return ""
}

func wave3K1ExtractByID(rawHTML, tagName, id string) string {
	if strings.EqualFold(tagName, "div") {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "div", func(attrStr string) bool {
			v, okID := getAttrValueLinearDeclHTML(attrStr, "id")
			return okID && strings.EqualFold(strings.TrimSpace(v), id)
		}, 0)
		if !ok {
			return ""
		}
		if inner, okB := extractBalancedDivAtDeclHTML(rawHTML, open.index); okB {
			return inner
		}
		return ""
	}
	inner, ok := findElementInnerLinearDeclHTML(rawHTML, tagName, func(attrStr string) bool {
		v, okID := getAttrValueLinearDeclHTML(attrStr, "id")
		return okID && strings.EqualFold(strings.TrimSpace(v), id)
	}, 0)
	if !ok {
		return ""
	}
	return inner
}

func wave3K1ExtractByClassSub(rawHTML, tagName, classNeedle string) string {
	needle := strings.ToLower(classNeedle)
	if strings.EqualFold(tagName, "div") {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "div", func(attrStr string) bool {
			v, okC := getAttrValueLinearDeclHTML(attrStr, "class")
			return okC && strings.Contains(strings.ToLower(v), needle)
		}, 0)
		if !ok {
			return ""
		}
		if inner, okB := extractBalancedDivAtDeclHTML(rawHTML, open.index); okB {
			return inner
		}
		return ""
	}
	inner, ok := findElementInnerLinearDeclHTML(rawHTML, tagName, func(attrStr string) bool {
		v, okC := getAttrValueLinearDeclHTML(attrStr, "class")
		return okC && strings.Contains(strings.ToLower(v), needle)
	}, 0)
	if !ok {
		return ""
	}
	return inner
}

// wave3K1MainRegion slices the primary <main> or content container so large Drupal/Gov
// headers and megamenus (e.g., nlrb.gov, ftc.gov, fincen.gov) are bypassed quickly.
func wave3K1MainRegion(rawHTML string) string {
	if open, ok := findOpenTagLinearDeclHTML(rawHTML, "main", nil, 0); ok {
		if _, closeEnd, okC := findCloseTagLinearDeclHTML(rawHTML, "main", open.openEnd); okC && closeEnd > open.openEnd {
			return rawHTML[open.openEnd:closeEnd]
		}
		if open.openEnd < len(rawHTML) {
			return rawHTML[open.openEnd:]
		}
	}
	for _, id := range []string{"main-content", "main_content", "block-mainpagecontent", "content"} {
		if frag := wave3K1ExtractByID(rawHTML, "div", id); frag != "" {
			return frag
		}
	}
	if art, okA := findElementInnerLinearDeclHTML(rawHTML, "article", nil, 0); okA && art != "" {
		return art
	}
	return rawHTML
}

func wave3K1FragToMD(frag, baseURL string) string {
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

func wave3K1ExtractLinks(frag, baseURL string, maxLinks int) []struct{ Text, URL string } {
	matches := wave3K1RxHref.FindAllStringSubmatch(frag, maxLinks*3)
	out := make([]struct{ Text, URL string }, 0, maxLinks)
	seen := make(map[string]bool)
	for _, m := range matches {
		if len(out) >= maxLinks {
			break
		}
		if len(m) < 3 {
			continue
		}
		u := SanitizeSchemaHTTPSURL(stdhtml.UnescapeString(strings.TrimSpace(m[1])), baseURL)
		if u == "" || seen[u] {
			continue
		}
		txt := wave3K1CleanText(m[2])
		if txt == "" {
			continue
		}
		seen[u] = true
		out = append(out, struct{ Text, URL string }{Text: txt, URL: u})
	}
	return out
}

func wave3K1FinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	doc.Title = SanitizeScrapedMeta(doc.Title)
	doc.Description = SanitizeScrapedMeta(doc.Description)
	doc.Author = SanitizeScrapedMeta(doc.Author)
	doc.PublishedTime = SanitizeSchemaPlainField(doc.PublishedTime, 64)
	doc.Markdown = SanitizeScrapedMarkdown(escapeDangerousRawHTMLOutsideFencesDeclGo(doc.Markdown))
	if len(doc.Links) > 0 {
		clean := make([]string, 0, len(doc.Links))
		seen := make(map[string]bool, len(doc.Links))
		for _, l := range doc.Links {
			if u := SanitizeSchemaHTTPSURL(l, ""); u != "" && !seen[u] {
				seen[u] = true
				clean = append(clean, u)
			}
		}
		doc.Links = clean
	}
	if len(doc.Records) > wave3K1MaxRecords {
		total := len(doc.Records)
		if doc.Total != nil && *doc.Total > total {
			total = *doc.Total
		}
		doc.Records = doc.Records[:wave3K1MaxRecords]
		doc.Total = wave3K1IntPtr(total)
		doc.Returned = wave3K1IntPtr(len(doc.Records))
		doc.Truncated = wave3K1BoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	} else if len(doc.Records) > 0 {
		if doc.Returned == nil {
			doc.Returned = wave3K1IntPtr(len(doc.Records))
		}
		if doc.Total == nil {
			doc.Total = wave3K1IntPtr(len(doc.Records))
		}
	}
	return doc
}

func wave3K1CapRecords(recs []map[string]any, total int) ([]map[string]any, *int, *int, *bool) {
	if len(recs) == 0 {
		return nil, nil, nil, nil
	}
	if total < len(recs) {
		total = len(recs)
	}
	if len(recs) > wave3K1MaxRecords {
		recs = recs[:wave3K1MaxRecords]
		return recs, wave3K1IntPtr(total), wave3K1IntPtr(len(recs)), wave3K1BoolPtr(true)
	}
	if total > len(recs) {
		return recs, wave3K1IntPtr(total), wave3K1IntPtr(len(recs)), wave3K1BoolPtr(true)
	}
	return recs, wave3K1IntPtr(total), wave3K1IntPtr(len(recs)), nil
}

func wave3K1HostFromURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

func wave3K1MDCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func wave3K1PickISODate(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 10 && wave3K1RxISODate.MatchString(raw[:10]) {
		return raw[:10]
	}
	return ""
}

func wave3K1ExtractTables(frag, baseURL, source string, maxRows int) ([]map[string]any, [][]string, []string, []string) {
	var headers []string
	var rowsMD [][]string
	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)

	for _, tr := range wave3K1RxTRow.FindAllStringSubmatch(frag, maxRows+10) {
		cells := wave3K1RxTCell.FindAllStringSubmatch(tr[1], 12)
		if len(cells) < 2 {
			continue
		}
		if len(headers) == 0 && strings.Contains(strings.ToLower(tr[1]), "<th") {
			for _, c := range cells {
				h := wave3K1CleanText(c[1])
				if h == "" {
					h = "Column"
				}
				headers = append(headers, h)
			}
			continue
		}
		rowVals := make([]string, 0, len(cells))
		for _, c := range cells {
			rowVals = append(rowVals, wave3K1CleanText(c[1]))
		}
		nonEmpty := false
		for _, rv := range rowVals {
			if rv != "" {
				nonEmpty = true
				break
			}
		}
		if !nonEmpty {
			continue
		}
		if len(recs) < maxRows {
			rec := map[string]any{"source": source}
			for i, val := range rowVals {
				if val == "" {
					continue
				}
				key := "col" + strconv.Itoa(i+1)
				if i < len(headers) && headers[i] != "" {
					key = strings.ToLower(strings.ReplaceAll(headers[i], " ", "_"))
				}
				rec[key] = val
			}
			for _, lk := range wave3K1ExtractLinks(tr[1], baseURL, 2) {
				if _, has := rec["url"]; !has {
					rec["url"] = lk.URL
				}
				wave3K1AddLink(&links, seen, lk.URL, baseURL)
			}
			recs = append(recs, rec)
			rowsMD = append(rowsMD, rowVals)
		}
	}
	return recs, rowsMD, headers, links
}

// ── #279 DOL Enforcement JSON & HTML ─────────────────────────────────────────────────────────────

func wave3K1FormatDOLJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var rawItems []any
	totalCount := 0
	if obj := wave3K1Map(parsed); obj != nil {
		if wave3K1IsGenericJSONError(obj) {
			return nil, false
		}
		if d := wave3K1Slice(obj["data"]); d != nil {
			rawItems = d
		} else if r := wave3K1Slice(obj["results"]); r != nil {
			rawItems = r
		} else if len(obj) > 0 {
			rawItems = []any{obj}
		}
		if t, ok := wave3K1FloatVal(obj["count"]); ok && t > 0 {
			totalCount = int(t)
		} else if t, ok := wave3K1FloatVal(obj["total"]); ok && t > 0 {
			totalCount = int(t)
		}
	} else if arr := wave3K1Slice(parsed); arr != nil {
		rawItems = arr
	}
	if len(rawItems) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var latestDate string
	isOSHA := strings.Contains(strings.ToLower(origURL), "/osha/")

	for _, el := range rawItems {
		m := wave3K1Map(el)
		if m == nil {
			continue
		}
		caseID := wave3K1Plain(wave3K1FirstNonEmpty(
			wave3K1StringVal(m["case_id"]),
			wave3K1StringVal(m["activity_nr"]),
			wave3K1StringVal(m["inspection_nr"]),
			wave3K1StringVal(m["id"]),
		), 48)
		entity := wave3K1Plain(wave3K1FirstNonEmpty(
			wave3K1StringVal(m["trade_nm"]),
			wave3K1StringVal(m["legal_name"]),
			wave3K1StringVal(m["estab_name"]),
			wave3K1StringVal(m["establishment_name"]),
			wave3K1StringVal(m["name"]),
		), 140)
		city := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["city_nm"]), wave3K1StringVal(m["site_city"]), wave3K1StringVal(m["city"])), 64)
		state := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["st_cd"]), wave3K1StringVal(m["site_state"]), wave3K1StringVal(m["state"])), 16)
		naics := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["naics_code_description"]), wave3K1StringVal(m["naics_cd"]), wave3K1StringVal(m["naics_code"])), 120)
		dateStr := wave3K1PickISODate(wave3K1FirstNonEmpty(
			wave3K1StringVal(m["findings_end_date"]),
			wave3K1StringVal(m["findings_start_date"]),
			wave3K1StringVal(m["close_case_date"]),
			wave3K1StringVal(m["open_date"]),
			wave3K1StringVal(m["load_dt"]),
		))
		if dateStr != "" && dateStr > latestDate {
			latestDate = dateStr
		}
		if caseID == "" && entity == "" {
			continue
		}
		rec := map[string]any{
			"source": "dol-enforcement",
		}
		if caseID != "" {
			rec["caseId"] = caseID
		}
		if entity != "" {
			rec["entity"] = entity
		}
		if city != "" || state != "" {
			rec["location"] = strings.Trim(city+", "+state, ", ")
		}
		if naics != "" {
			rec["industry"] = naics
		}
		if dateStr != "" {
			rec["date"] = dateStr
		}
		if amt, ok := wave3K1FloatVal(m["bw_atp_amt"]); ok {
			rec["backWagesUsd"] = amt
		}
		if cmp, ok := wave3K1FloatVal(m["cmp_assd_cnt"]); ok {
			rec["civilPenaltyUsd"] = cmp
		}
		if pen, ok := wave3K1FloatVal(m["total_current_penalty"]); ok {
			rec["currentPenaltyUsd"] = pen
		}
		if vcnt, ok := wave3K1FloatVal(m["flsa_violtn_cnt"]); ok {
			rec["flsaViolations"] = int(vcnt)
		}
		if inst, ok := wave3K1FloatVal(m["nr_instances"]); ok {
			rec["instances"] = int(inst)
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}
	if totalCount < len(recs) {
		totalCount = len(recs)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, totalCount)

	title := "DOL WHD Enforcement Records"
	if isOSHA {
		title = "DOL OSHA Inspection Records"
	}
	if len(capped) == 1 {
		if ent := wave3K1StringVal(capped[0]["entity"]); ent != "" {
			title += ": " + ent
		}
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Source**: U.S. Department of Labor Open Data API (`apiprod.dol.gov`)\n")
	if latestDate != "" {
		md.WriteString("- **Latest Record Date**: ")
		md.WriteString(latestDate)
		md.WriteByte('\n')
	}
	md.WriteString("\n| Case / Activity | Entity | Location | Date | Penalty / Back Wages |\n|---|---|---|---|---|\n")
	for _, r := range capped {
		amt := "-"
		if bw, ok := wave3K1FloatVal(r["backWagesUsd"]); ok {
			amt = "$" + strconv.FormatFloat(bw, 'f', 2, 64) + " back wages"
		} else if pen, ok := wave3K1FloatVal(r["currentPenaltyUsd"]); ok {
			amt = "$" + strconv.FormatFloat(pen, 'f', 2, 64) + " penalty"
		} else if cmp, ok := wave3K1FloatVal(r["civilPenaltyUsd"]); ok {
			amt = "$" + strconv.FormatFloat(cmp, 'f', 2, 64) + " CMP"
		}
		md.WriteString("| `")
		md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["caseId"]), "-")))
		md.WriteString("` | ")
		md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["entity"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["location"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["date"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3K1MDCell(amt))
		md.WriteString(" |\n")
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   "U.S. Department of Labor enforcement records (" + strconv.Itoa(len(capped)) + " shown).",
		PublishedTime: latestDate,
		Markdown:      md.String(),
		Records:       capped,
		Total:         totalPtr,
		Returned:      retPtr,
		Truncated:     truncPtr,
	}, true
}

func wave3K1ExtractDOLHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	// Reject empty React shell on data.dol.gov
	if strings.Contains(probeLower, "data.dol.gov") &&
		(wave3K1HasEmptyTitleTag(probeLower) || strings.Contains(probeLower, `<div id="root"></div>`)) &&
		!strings.Contains(probeLower, "<article") && !strings.Contains(probeLower, "<table") {
		return nil
	}
	h1 := wave3K1ExtractH1(rawHTML)
	title := wave3K1FirstNonEmpty(h1, wave3K1ExtractMeta(rawHTML, "og:title"), wave3K1CleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || wave3K1IsNegativeTitle(title) || wave3K1IsGenericTitle(title) {
		return nil
	}
	mainFrag := wave3K1MainRegion(rawHTML)
	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if len(strings.Fields(bodyMD)) < 12 {
		return nil
	}
	var links []string
	seen := make(map[string]bool)
	var recs []map[string]any
	for _, lk := range wave3K1ExtractLinks(mainFrag, baseURL, 25) {
		wave3K1AddLink(&links, seen, lk.URL, baseURL)
		low := strings.ToLower(lk.URL)
		if strings.Contains(low, "apiprod.dol.gov") || strings.Contains(low, "/agencies/") || strings.Contains(low, "data") || strings.Contains(low, ".csv") {
			recs = append(recs, map[string]any{"source": "dol-enforcement", "title": lk.Text, "url": lk.URL})
		}
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{"source": "dol-enforcement", "title": title, "url": baseURL})
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Agency**: U.S. Department of Labor (`dol.gov`)\n\n")
	md.WriteString(bodyMD)
	md.WriteByte('\n')
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3K1ExtractMeta(rawHTML, "description"),
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       totalPtr,
		Returned:    retPtr,
		Truncated:   truncPtr,
	}
}

// ── #280 OSHA Establishment HTML ─────────────────────────────────────────────────────────────────

func wave3K1ExtractOSHAHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := wave3K1ExtractH1(rawHTML)
	title := wave3K1FirstNonEmpty(h1, wave3K1ExtractMeta(rawHTML, "og:title"), wave3K1CleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || wave3K1IsNegativeTitle(title) || wave3K1IsGenericTitle(title) {
		return nil
	}
	mainFrag := wave3K1MainRegion(rawHTML)
	recs, rowsMD, headers, links := wave3K1ExtractTables(mainFrag, baseURL, "osha-establishment", wave3K1MaxRecords)
	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 12 {
		return nil
	}
	seen := make(map[string]bool, len(links))
	for _, l := range links {
		seen[l] = true
	}
	for _, lk := range wave3K1ExtractLinks(mainFrag, baseURL, 20) {
		wave3K1AddLink(&links, seen, lk.URL, baseURL)
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{"source": "osha-establishment", "title": title, "url": baseURL})
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Agency**: Occupational Safety and Health Administration (OSHA)\n")
	if len(rowsMD) > 0 && len(headers) >= 2 {
		md.WriteString("\n## Inspection & Establishment Records\n\n| ")
		for _, h := range headers {
			md.WriteString(wave3K1MDCell(h))
			md.WriteString(" | ")
		}
		md.WriteString("\n|")
		for range headers {
			md.WriteString("---|")
		}
		md.WriteByte('\n')
		for _, row := range rowsMD {
			md.WriteString("| ")
			for i := range headers {
				val := "-"
				if i < len(row) && row[i] != "" {
					val = row[i]
				}
				md.WriteString(wave3K1MDCell(val))
				md.WriteString(" | ")
			}
			md.WriteByte('\n')
		}
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3K1ExtractMeta(rawHTML, "description"),
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       totalPtr,
		Returned:    retPtr,
		Truncated:   truncPtr,
	}
}

// ── #281 NLRB Cases HTML ─────────────────────────────────────────────────────────────────────────

func wave3K1ExtractNLRBHTML(rawHTML, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	mainFrag := wave3K1MainRegion(rawHTML)
	if block := wave3K1ExtractByID(mainFrag, "div", "block-mainpagecontent"); block != "" {
		mainFrag = block
	}
	h1 := wave3K1FirstNonEmpty(wave3K1ExtractH1(mainFrag), wave3K1ExtractH1(rawHTML))
	title := wave3K1FirstNonEmpty(h1, wave3K1ExtractMeta(rawHTML, "og:title"), wave3K1CleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || wave3K1IsNegativeTitle(title) || wave3K1IsGenericTitle(title) {
		return nil
	}

	fields := make(map[string]string)
	for _, m := range wave3K1RxNLRBField.FindAllStringSubmatch(mainFrag, 10) {
		if len(m) >= 3 {
			k := strings.TrimSpace(m[1])
			v := wave3K1CleanText(m[2])
			if k != "" && v != "" {
				fields[k] = v
			}
		}
	}
	if fields["Case Number"] == "" {
		if cm := wave3K1RxNLRBCaseNo.FindString(baseURL + " " + mainFrag); cm != "" {
			fields["Case Number"] = cm
		}
	}

	recs, rowsMD, headers, links := wave3K1ExtractTables(mainFrag, baseURL, "nlrb-cases", wave3K1MaxRecords)
	seen := make(map[string]bool, len(links))
	for _, l := range links {
		seen[l] = true
	}
	for _, lk := range wave3K1ExtractLinks(mainFrag, baseURL, 25) {
		low := strings.ToLower(lk.URL)
		if strings.Contains(low, "/case/") || strings.Contains(low, ".pdf") || strings.Contains(low, "/sites/default/files/") {
			wave3K1AddLink(&links, seen, lk.URL, baseURL)
			if len(rowsMD) == 0 && strings.Contains(low, "/case/") {
				recs = append(recs, map[string]any{"source": "nlrb-cases", "title": lk.Text, "url": lk.URL})
			}
		}
	}

	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if fields["Case Number"] == "" && len(recs) == 0 && len(strings.Fields(bodyMD)) < 15 {
		return nil
	}
	// Reject generic "Cases" landing page without docket/case rows or case number
	if strings.Contains(urlLower, "/cases-decisions/") && fields["Case Number"] == "" && len(recs) == 0 {
		return nil
	}

	if len(recs) == 0 {
		rec := map[string]any{
			"source": "nlrb-cases",
			"title":  title,
			"url":    baseURL,
		}
		if cn := fields["Case Number"]; cn != "" {
			rec["caseNumber"] = cn
		}
		if df := fields["Date Filed"]; df != "" {
			rec["dateFiled"] = df
		}
		if st := fields["Status"]; st != "" {
			rec["status"] = st
		}
		if loc := fields["Location"]; loc != "" {
			rec["location"] = loc
		}
		if reg := fields["Region Assigned"]; reg != "" {
			rec["region"] = reg
		}
		recs = append(recs, rec)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Agency**: National Labor Relations Board (NLRB)\n")
	for _, k := range []string{"Case Number", "Date Filed", "Status", "Location", "Region Assigned"} {
		if v := fields[k]; v != "" {
			md.WriteString("- **")
			md.WriteString(k)
			md.WriteString("**: ")
			if k == "Case Number" {
				md.WriteByte('`')
				md.WriteString(v)
				md.WriteByte('`')
			} else {
				md.WriteString(v)
			}
			md.WriteByte('\n')
		}
	}
	if len(rowsMD) > 0 && len(headers) >= 2 {
		md.WriteString("\n## Docket & Case Table\n\n| ")
		for _, h := range headers {
			md.WriteString(wave3K1MDCell(h))
			md.WriteString(" | ")
		}
		md.WriteString("\n|")
		for range headers {
			md.WriteString("---|")
		}
		md.WriteByte('\n')
		for _, row := range rowsMD {
			md.WriteString("| ")
			for i := range headers {
				val := "-"
				if i < len(row) && row[i] != "" {
					val = row[i]
				}
				md.WriteString(wave3K1MDCell(val))
				md.WriteString(" | ")
			}
			md.WriteByte('\n')
		}
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   wave3K1ExtractMeta(rawHTML, "description"),
		PublishedTime: fields["Date Filed"],
		Markdown:      md.String(),
		Links:         links,
		Records:       capped,
		Total:         totalPtr,
		Returned:      retPtr,
		Truncated:     truncPtr,
	}
}

// ── #282 EEOC Litigation HTML ────────────────────────────────────────────────────────────────────

func wave3K1ExtractEEOCHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	mainFrag := wave3K1MainRegion(rawHTML)
	if art, okA := findElementInnerLinearDeclHTML(mainFrag, "article", nil, 0); okA && art != "" {
		mainFrag = art
	}
	h1 := wave3K1FirstNonEmpty(wave3K1ExtractH1(mainFrag), wave3K1ExtractH1(rawHTML))
	title := wave3K1FirstNonEmpty(h1, wave3K1ExtractMeta(rawHTML, "og:title"), wave3K1CleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || wave3K1IsNegativeTitle(title) || wave3K1IsGenericTitle(title) {
		return nil
	}

	subHead := wave3K1CleanText(wave3K1ExtractByClassSub(mainFrag, "div", "press-release__site-subheading"))
	pubDate := wave3K1RxDateLike.FindString(subHead)
	if pubDate == "" {
		pubDate = wave3K1RxDateLike.FindString(wave3K1CleanText(mainFrag))
	}
	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if len(strings.Fields(bodyMD)) < 12 {
		return nil
	}
	settlement := wave3K1RxMoney.FindString(title + " " + bodyMD)

	var links []string
	seen := make(map[string]bool)
	var recs []map[string]any
	for _, lk := range wave3K1ExtractLinks(mainFrag, baseURL, 25) {
		wave3K1AddLink(&links, seen, lk.URL, baseURL)
		low := strings.ToLower(lk.URL)
		if strings.Contains(low, "/newsroom/") && len(lk.Text) >= 12 {
			recs = append(recs, map[string]any{"source": "eeoc-litigation", "title": lk.Text, "url": lk.URL})
		}
	}
	if len(recs) == 0 {
		rec := map[string]any{
			"source": "eeoc-litigation",
			"title":  title,
			"url":    baseURL,
		}
		if pubDate != "" {
			rec["date"] = pubDate
		}
		if settlement != "" {
			rec["monetaryRelief"] = settlement
		}
		recs = append(recs, rec)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Agency**: U.S. Equal Employment Opportunity Commission (EEOC)\n")
	if pubDate != "" {
		md.WriteString("- **Date**: ")
		md.WriteString(pubDate)
		md.WriteByte('\n')
	}
	if settlement != "" {
		md.WriteString("- **Monetary Relief / Amount**: ")
		md.WriteString(settlement)
		md.WriteByte('\n')
	}
	md.WriteString("\n")
	md.WriteString(bodyMD)
	md.WriteByte('\n')

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   wave3K1ExtractMeta(rawHTML, "description"),
		PublishedTime: pubDate,
		Markdown:      md.String(),
		Links:         links,
		Records:       capped,
		Total:         totalPtr,
		Returned:      retPtr,
		Truncated:     truncPtr,
	}
}

// ── #283 FTC Cases & Proceedings HTML ────────────────────────────────────────────────────────────

func wave3K1ExtractFTCHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	mainFrag := wave3K1MainRegion(rawHTML)
	h1 := wave3K1FirstNonEmpty(wave3K1ExtractH1(mainFrag), wave3K1ExtractH1(rawHTML))
	title := wave3K1FirstNonEmpty(h1, wave3K1ExtractMeta(rawHTML, "og:title"), wave3K1CleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || wave3K1IsNegativeTitle(title) || wave3K1IsGenericTitle(title) {
		return nil
	}

	matterNum := ""
	if mm := wave3K1RxFTCMatter.FindStringSubmatch(mainFrag); len(mm) >= 2 {
		matterNum = wave3K1CleanText(mm[1])
	}
	pubDate := wave3K1RxDateLike.FindString(wave3K1CleanText(wave3K1FirstNonEmpty(
		wave3K1ExtractByClassSub(mainFrag, "div", "field--name-field-date"),
		wave3K1ExtractByClassSub(mainFrag, "div", "field--name-field-last-updated"),
		mainFrag,
	)))

	var links []string
	seen := make(map[string]bool)
	var recs []map[string]any
	for _, lk := range wave3K1ExtractLinks(mainFrag, baseURL, 30) {
		wave3K1AddLink(&links, seen, lk.URL, baseURL)
		low := strings.ToLower(lk.URL)
		if (strings.Contains(low, "/legal-library/browse/") || strings.Contains(low, ".pdf")) && len(lk.Text) >= 8 {
			recs = append(recs, map[string]any{
				"source": "ftc-cases",
				"title":  lk.Text,
				"url":    lk.URL,
			})
		}
	}

	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 12 {
		return nil
	}
	if len(recs) == 0 {
		rec := map[string]any{"source": "ftc-cases", "title": title, "url": baseURL}
		if matterNum != "" {
			rec["matterNumber"] = matterNum
		}
		if pubDate != "" {
			rec["date"] = pubDate
		}
		recs = append(recs, rec)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Agency**: Federal Trade Commission (FTC)\n")
	if matterNum != "" {
		md.WriteString("- **Matter / Docket Number**: `")
		md.WriteString(matterNum)
		md.WriteString("`\n")
	}
	if pubDate != "" {
		md.WriteString("- **Date**: ")
		md.WriteString(pubDate)
		md.WriteByte('\n')
	}
	md.WriteString("\n")
	md.WriteString(bodyMD)
	md.WriteByte('\n')

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   wave3K1ExtractMeta(rawHTML, "description"),
		PublishedTime: pubDate,
		Markdown:      md.String(),
		Links:         links,
		Records:       capped,
		Total:         totalPtr,
		Returned:      retPtr,
		Truncated:     truncPtr,
	}
}

// ── #284 FCC ECFS JSON & HTML ────────────────────────────────────────────────────────────────────

func wave3K1FormatFCCECFSJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var rawFilings []any
	totalCount := 0
	if obj := wave3K1Map(parsed); obj != nil {
		if wave3K1IsGenericJSONError(obj) {
			return nil, false
		}
		if f := wave3K1Slice(obj["filing"]); f != nil {
			rawFilings = f
		} else if f := wave3K1Slice(obj["filings"]); f != nil {
			rawFilings = f
		} else if obj["id_submission"] != nil {
			rawFilings = []any{obj}
		}
		if agg := wave3K1Map(obj["aggregations"]); agg != nil {
			if t, ok := wave3K1FloatVal(agg["total"]); ok && t > 0 {
				totalCount = int(t)
			}
		}
		if totalCount == 0 {
			if t, ok := wave3K1FloatVal(obj["total"]); ok && t > 0 {
				totalCount = int(t)
			}
		}
	} else if arr := wave3K1Slice(parsed); arr != nil {
		rawFilings = arr
	}
	if len(rawFilings) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)
	var latestDate string

	for _, el := range rawFilings {
		m := wave3K1Map(el)
		if m == nil {
			continue
		}
		subID := wave3K1Plain(m["id_submission"], 48)
		if subID == "" {
			continue
		}
		subType := ""
		if st := wave3K1Map(m["submissiontype"]); st != nil {
			subType = wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(st["description"]), wave3K1StringVal(st["short"])), 64)
		}
		status := ""
		if fs := wave3K1Map(m["filingstatus"]); fs != nil {
			status = wave3K1Plain(fs["description"], 48)
		}
		var filerNames []string
		for _, fl := range wave3K1Slice(m["filers"]) {
			if fm := wave3K1Map(fl); fm != nil {
				if n := wave3K1Plain(fm["name"], 100); n != "" {
					filerNames = append(filerNames, n)
				}
			}
		}
		var procNames []string
		var procDesc string
		var bureau string
		for _, pr := range wave3K1Slice(m["proceedings"]) {
			if pm := wave3K1Map(pr); pm != nil {
				if pn := wave3K1Plain(pm["name"], 32); pn != "" {
					procNames = append(procNames, pn)
				}
				if procDesc == "" {
					procDesc = wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(pm["description_display"]), wave3K1StringVal(pm["description"])), 200)
				}
				if bureau == "" {
					bureau = wave3K1Plain(pm["bureau_name"], 80)
				}
			}
		}
		dateStr := wave3K1PickISODate(wave3K1FirstNonEmpty(
			wave3K1StringVal(m["date_disseminated"]),
			wave3K1StringVal(m["date_submission"]),
			wave3K1StringVal(m["date_received"]),
		))
		if dateStr != "" && dateStr > latestDate {
			latestDate = dateStr
		}
		textExcerpt := wave3K1Plain(m["text_data"], 220)
		for _, dm := range wave3K1Slice(m["documents"]) {
			if docObj := wave3K1Map(dm); docObj != nil {
				wave3K1AddLink(&links, seen, wave3K1StringVal(docObj["src"]), "https://www.fcc.gov")
			}
		}
		filingURL := "https://www.fcc.gov/ecfs/filing/" + url.PathEscape(subID)
		wave3K1AddLink(&links, seen, filingURL, "")

		rec := map[string]any{
			"source":       "fcc-ecfs",
			"submissionId": subID,
			"url":          filingURL,
		}
		if subType != "" {
			rec["submissionType"] = subType
		}
		if status != "" {
			rec["status"] = status
		}
		if len(filerNames) > 0 {
			rec["filers"] = strings.Join(filerNames, "; ")
		}
		if len(procNames) > 0 {
			rec["proceedings"] = strings.Join(procNames, ", ")
		}
		if bureau != "" {
			rec["bureau"] = bureau
		}
		if dateStr != "" {
			rec["date"] = dateStr
		}
		if textExcerpt != "" {
			rec["excerpt"] = textExcerpt
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}
	if totalCount < len(recs) {
		totalCount = len(recs)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, totalCount)

	title := "FCC ECFS Filings"
	if p := wave3K1StringVal(capped[0]["proceedings"]); p != "" {
		title += " — Docket " + p
	}
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Source**: FCC Electronic Comment Filing System (`publicapi.fcc.gov`)\n")
	if latestDate != "" {
		md.WriteString("- **Latest Disseminated Date**: ")
		md.WriteString(latestDate)
		md.WriteByte('\n')
	}
	md.WriteString("\n| Submission ID | Type | Proceeding(s) | Filer(s) | Date | Excerpt |\n|---|---|---|---|---|---|\n")
	for _, r := range capped {
		md.WriteString("| `")
		md.WriteString(wave3K1MDCell(wave3K1StringVal(r["submissionId"])))
		md.WriteString("` | ")
		md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["submissionType"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["proceedings"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["filers"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["date"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["excerpt"]), "-")))
		md.WriteString(" |\n")
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   "FCC ECFS public filings (" + strconv.Itoa(len(capped)) + " shown).",
		PublishedTime: latestDate,
		Markdown:      md.String(),
		Links:         links,
		Records:       capped,
		Total:         totalPtr,
		Returned:      retPtr,
		Truncated:     truncPtr,
	}, true
}

func wave3K1ExtractFCCECFSHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := wave3K1ExtractH1(rawHTML)
	title := wave3K1FirstNonEmpty(h1, wave3K1ExtractMeta(rawHTML, "og:title"), wave3K1CleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || wave3K1IsNegativeTitle(title) || wave3K1IsGenericTitle(title) {
		return nil
	}
	mainFrag := wave3K1MainRegion(rawHTML)
	recs, rowsMD, headers, links := wave3K1ExtractTables(mainFrag, baseURL, "fcc-ecfs", wave3K1MaxRecords)
	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 15 {
		return nil
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{"source": "fcc-ecfs", "title": title, "url": baseURL})
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **System**: FCC Electronic Comment Filing System (ECFS)\n")
	if len(rowsMD) > 0 && len(headers) >= 2 {
		md.WriteString("\n| ")
		for _, h := range headers {
			md.WriteString(wave3K1MDCell(h))
			md.WriteString(" | ")
		}
		md.WriteString("\n|")
		for range headers {
			md.WriteString("---|")
		}
		md.WriteByte('\n')
		for _, row := range rowsMD {
			md.WriteString("| ")
			for i := range headers {
				val := "-"
				if i < len(row) && row[i] != "" {
					val = row[i]
				}
				md.WriteString(wave3K1MDCell(val))
				md.WriteString(" | ")
			}
			md.WriteByte('\n')
		}
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3K1ExtractMeta(rawHTML, "description"),
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       totalPtr,
		Returned:    retPtr,
		Truncated:   truncPtr,
	}
}

// ── #285 FCC ULS JSON & HTML ─────────────────────────────────────────────────────────────────────

func wave3K1FormatFCCULSJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)
	totalCount := 0
	var latestDate string
	title := "FCC ULS Licensing Records"

	// Format 1: Socrata ULS row array (`opendata.fcc.gov/resource/*.json`)
	if arr := wave3K1Slice(parsed); arr != nil {
		if len(arr) == 0 {
			return nil, false
		}
		for _, el := range arr {
			m := wave3K1Map(el)
			if m == nil {
				continue
			}
			callSign := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["u_call_sign"]), wave3K1StringVal(m["call_sign"]), wave3K1StringVal(m["callsign"])), 32)
			licName := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["u_license_name"]), wave3K1StringVal(m["license_name"]), wave3K1StringVal(m["lic_name"]), wave3K1StringVal(m["entity_name"])), 140)
			frn := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["u_frns"]), wave3K1StringVal(m["frn"])), 32)
			status := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["u_application_status"]), wave3K1StringVal(m["status_desc"]), wave3K1StringVal(m["license_status"])), 48)
			city := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["u_location_city"]), wave3K1StringVal(m["city"])), 64)
			state := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["u_location_state"]), wave3K1StringVal(m["state"])), 16)
			dateStr := wave3K1PickISODate(wave3K1FirstNonEmpty(wave3K1StringVal(m["u_status_date"]), wave3K1StringVal(m["grant_date"]), wave3K1StringVal(m["expired_date"])))
			if dateStr != "" && dateStr > latestDate {
				latestDate = dateStr
			}
			if callSign == "" && licName == "" && frn == "" {
				continue
			}
			rec := map[string]any{"source": "fcc-uls"}
			if callSign != "" {
				rec["callSign"] = callSign
			}
			if licName != "" {
				rec["licensee"] = licName
			}
			if frn != "" {
				rec["frn"] = frn
			}
			if status != "" {
				rec["status"] = status
			}
			if city != "" || state != "" {
				rec["location"] = strings.Trim(city+", "+state, ", ")
			}
			if dateStr != "" {
				rec["date"] = dateStr
			}
			recs = append(recs, rec)
		}
	} else if obj := wave3K1Map(parsed); obj != nil {
		if wave3K1IsGenericJSONError(obj) {
			return nil, false
		}
		// Format 2a: Legacy data.fcc.gov License View (`Licenses.License[]`)
		if licsObj := wave3K1Map(obj["Licenses"]); licsObj != nil {
			if t, ok := wave3K1FloatVal(licsObj["totalRows"]); ok && t > 0 {
				totalCount = int(t)
			}
			licArr := wave3K1Slice(licsObj["License"])
			if len(licArr) == 0 {
				if single := wave3K1Map(licsObj["License"]); single != nil {
					licArr = []any{single}
				}
			}
			for _, el := range licArr {
				m := wave3K1Map(el)
				if m == nil {
					continue
				}
				callSign := wave3K1Plain(m["callsign"], 32)
				licName := wave3K1Plain(m["licName"], 140)
				frn := wave3K1Plain(m["frn"], 32)
				service := wave3K1Plain(m["serviceDesc"], 80)
				status := wave3K1Plain(m["statusDesc"], 48)
				expDate := wave3K1Plain(m["expiredDate"], 32)
				detailURL := SanitizeSchemaHTTPSURL(wave3K1StringVal(m["licDetailURL"]), "https://wireless2.fcc.gov")
				if detailURL != "" {
					wave3K1AddLink(&links, seen, detailURL, "")
				}
				if callSign == "" && licName == "" {
					continue
				}
				rec := map[string]any{
					"source":   "fcc-uls",
					"callSign": callSign,
					"licensee": licName,
				}
				if frn != "" {
					rec["frn"] = frn
				}
				if service != "" {
					rec["service"] = service
				}
				if status != "" {
					rec["status"] = status
				}
				if expDate != "" {
					rec["expiredDate"] = expDate
				}
				if detailURL != "" {
					rec["url"] = detailURL
				}
				recs = append(recs, rec)
			}
		} else if results := wave3K1Slice(obj["results"]); results != nil {
			// Format 2b: Socrata Catalog API (`/api/catalog/v1`)
			title = "FCC Open Data Catalog (ULS)"
			if rs, ok := wave3K1FloatVal(obj["resultSetSize"]); ok && rs > 0 {
				totalCount = int(rs)
			}
			for _, el := range results {
				m := wave3K1Map(el)
				if m == nil {
					continue
				}
				resObj := wave3K1Map(m["resource"])
				if resObj == nil {
					continue
				}
				id := wave3K1Plain(resObj["id"], 24)
				name := wave3K1Plain(resObj["name"], 160)
				desc := wave3K1Plain(resObj["description"], 200)
				upd := wave3K1PickISODate(wave3K1StringVal(resObj["updatedAt"]))
				if upd != "" && upd > latestDate {
					latestDate = upd
				}
				dsURL := SanitizeSchemaHTTPSURL(wave3K1StringVal(m["link"]), "https://opendata.fcc.gov")
				if dsURL == "" && id != "" {
					dsURL = "https://opendata.fcc.gov/resource/" + id + ".json"
				}
				if dsURL != "" {
					wave3K1AddLink(&links, seen, dsURL, "")
				}
				if id == "" && name == "" {
					continue
				}
				recs = append(recs, map[string]any{
					"source":      "fcc-uls",
					"datasetId":   id,
					"name":        name,
					"description": desc,
					"updatedAt":   upd,
					"url":         dsURL,
				})
			}
		} else if viewID := wave3K1Plain(obj["id"], 24); viewID != "" && wave3K1Plain(obj["name"], 160) != "" {
			// Format 2c: Socrata View Metadata (`/api/views/<id>.json`)
			name := wave3K1Plain(obj["name"], 160)
			title = name + " (FCC Open Data)"
			desc := wave3K1Plain(obj["description"], 300)
			for _, col := range wave3K1Slice(obj["columns"]) {
				if cm := wave3K1Map(col); cm != nil {
					fn := wave3K1Plain(cm["fieldName"], 64)
					if fn == "" || strings.HasPrefix(fn, ":@") {
						continue
					}
					recs = append(recs, map[string]any{
						"source":    "fcc-uls",
						"datasetId": viewID,
						"fieldName": fn,
						"dataType":  wave3K1Plain(cm["dataTypeName"], 32),
					})
				}
			}
			if len(recs) == 0 {
				recs = append(recs, map[string]any{"source": "fcc-uls", "datasetId": viewID, "name": name, "description": desc})
			}
		}
	}

	if len(recs) == 0 {
		return nil, false
	}
	if totalCount < len(recs) {
		totalCount = len(recs)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, totalCount)

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Source**: FCC Universal Licensing System / Open Data (`")
	md.WriteString(wave3K1FirstNonEmpty(wave3K1HostFromURL(origURL), "opendata.fcc.gov"))
	md.WriteString("`)\n")
	if latestDate != "" {
		md.WriteString("- **Latest Date**: ")
		md.WriteString(latestDate)
		md.WriteByte('\n')
	}
	md.WriteByte('\n')
	if _, isCatalog := capped[0]["datasetId"]; isCatalog {
		md.WriteString("| ID | Name / Field | Detail | URL |\n|---|---|---|---|\n")
		for _, r := range capped {
			md.WriteString("| `")
			md.WriteString(wave3K1MDCell(wave3K1StringVal(r["datasetId"])))
			md.WriteString("` | ")
			md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["name"]), wave3K1StringVal(r["fieldName"]), "-")))
			md.WriteString(" | ")
			md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["dataType"]), wave3K1StringVal(r["description"]), "-")))
			md.WriteString(" | ")
			md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["url"]), "-")))
			md.WriteString(" |\n")
		}
	} else {
		md.WriteString("| Call Sign | Licensee | FRN | Status | Service / Location |\n|---|---|---|---|---|\n")
		for _, r := range capped {
			md.WriteString("| `")
			md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["callSign"]), "-")))
			md.WriteString("` | ")
			md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["licensee"]), "-")))
			md.WriteString(" | ")
			md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["frn"]), "-")))
			md.WriteString(" | ")
			md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["status"]), "-")))
			md.WriteString(" | ")
			md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["service"]), wave3K1StringVal(r["location"]), "-")))
			md.WriteString(" |\n")
		}
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   "FCC ULS licensing & dataset records (" + strconv.Itoa(len(capped)) + " shown).",
		PublishedTime: latestDate,
		Markdown:      md.String(),
		Links:         links,
		Records:       capped,
		Total:         totalPtr,
		Returned:      retPtr,
		Truncated:     truncPtr,
	}, true
}

func wave3K1ExtractFCCULSHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := wave3K1ExtractH1(rawHTML)
	title := wave3K1FirstNonEmpty(h1, wave3K1ExtractMeta(rawHTML, "og:title"), wave3K1CleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || wave3K1IsNegativeTitle(title) || wave3K1IsGenericTitle(title) {
		return nil
	}
	mainFrag := wave3K1MainRegion(rawHTML)
	recs, rowsMD, headers, links := wave3K1ExtractTables(mainFrag, baseURL, "fcc-uls", wave3K1MaxRecords)
	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	callSign := wave3K1RxCallSign.FindString(title + " " + bodyMD)
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 12 {
		return nil
	}
	if len(recs) == 0 {
		rec := map[string]any{"source": "fcc-uls", "title": title, "url": baseURL}
		if callSign != "" {
			rec["callSign"] = callSign
		}
		recs = append(recs, rec)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **System**: FCC Universal Licensing System (ULS)\n")
	if callSign != "" {
		md.WriteString("- **Call Sign**: `")
		md.WriteString(callSign)
		md.WriteString("`\n")
	}
	if len(rowsMD) > 0 && len(headers) >= 2 {
		md.WriteString("\n| ")
		for _, h := range headers {
			md.WriteString(wave3K1MDCell(h))
			md.WriteString(" | ")
		}
		md.WriteString("\n|")
		for range headers {
			md.WriteString("---|")
		}
		md.WriteByte('\n')
		for _, row := range rowsMD {
			md.WriteString("| ")
			for i := range headers {
				val := "-"
				if i < len(row) && row[i] != "" {
					val = row[i]
				}
				md.WriteString(wave3K1MDCell(val))
				md.WriteString(" | ")
			}
			md.WriteByte('\n')
		}
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3K1ExtractMeta(rawHTML, "description"),
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       totalPtr,
		Returned:    retPtr,
		Truncated:   truncPtr,
	}
}

// ── #286 FERC eLibrary & NRC ADAMS Dockets HTML ──────────────────────────────────────────────────

func wave3K1ExtractFERCNRCHTML(rawHTML, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	h1 := wave3K1ExtractH1(rawHTML)
	title := wave3K1FirstNonEmpty(h1, wave3K1ExtractMeta(rawHTML, "og:title"), wave3K1CleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || wave3K1IsNegativeTitle(title) || wave3K1IsGenericTitle(title) {
		return nil
	}
	agency := "NRC ADAMS"
	if strings.Contains(urlLower, "ferc.gov") || strings.Contains(strings.ToLower(title), "ferc") || strings.Contains(strings.ToLower(title), "elibrary") {
		agency = "FERC eLibrary"
	}
	mainFrag := wave3K1MainRegion(rawHTML)
	recs, rowsMD, headers, links := wave3K1ExtractTables(mainFrag, baseURL, "ferc-nrc-dockets", wave3K1MaxRecords)
	seen := make(map[string]bool, len(links))
	for _, l := range links {
		seen[l] = true
	}
	for _, lk := range wave3K1ExtractLinks(mainFrag, baseURL, 25) {
		wave3K1AddLink(&links, seen, lk.URL, baseURL)
	}
	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 12 {
		return nil
	}
	accNo := wave3K1RxAccession.FindString(title + " " + bodyMD)
	if len(recs) == 0 {
		rec := map[string]any{
			"source": "ferc-nrc-dockets",
			"agency": agency,
			"title":  title,
			"url":    baseURL,
		}
		if accNo != "" {
			rec["accessionNumber"] = accNo
		}
		recs = append(recs, rec)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Agency / System**: ")
	md.WriteString(agency)
	md.WriteByte('\n')
	if accNo != "" {
		md.WriteString("- **Accession Number**: `")
		md.WriteString(accNo)
		md.WriteString("`\n")
	}
	if len(rowsMD) > 0 && len(headers) >= 2 {
		md.WriteString("\n## Docket & Document Table\n\n| ")
		for _, h := range headers {
			md.WriteString(wave3K1MDCell(h))
			md.WriteString(" | ")
		}
		md.WriteString("\n|")
		for range headers {
			md.WriteString("---|")
		}
		md.WriteByte('\n')
		for _, row := range rowsMD {
			md.WriteString("| ")
			for i := range headers {
				val := "-"
				if i < len(row) && row[i] != "" {
					val = row[i]
				}
				md.WriteString(wave3K1MDCell(val))
				md.WriteString(" | ")
			}
			md.WriteByte('\n')
		}
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3K1ExtractMeta(rawHTML, "description"),
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       totalPtr,
		Returned:    retPtr,
		Truncated:   truncPtr,
	}
}

// ── #287 CFTC, OCC & FinCEN Enforcement HTML ─────────────────────────────────────────────────────

func wave3K1ExtractFinRegHTML(rawHTML, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	mainFrag := wave3K1MainRegion(rawHTML)
	agency := "Financial Regulator"
	switch {
	case strings.Contains(urlLower, "cftc.gov"):
		agency = "Commodity Futures Trading Commission (CFTC)"
	case strings.Contains(urlLower, "occ.gov"):
		agency = "Office of the Comptroller of the Currency (OCC)"
	case strings.Contains(urlLower, "fincen.gov"):
		agency = "Financial Crimes Enforcement Network (FinCEN)"
	}

	h1 := wave3K1FirstNonEmpty(wave3K1ExtractH1(mainFrag), wave3K1ExtractH1(rawHTML))
	ogTitle := wave3K1ExtractMeta(rawHTML, "og:title")
	rawTitle := wave3K1CleanText(extractTitleLinearQuick(rawHTML))
	// On CFTC, the first <h1> is "Release Number 9331-26" and the headline is in <h1><span>...</span></h1> or <title>.
	releaseNum := ""
	if rm := wave3K1RxReleaseNum.FindStringSubmatch(h1 + " " + wave3K1CleanText(mainFrag[:minIntReg(len(mainFrag), 2048)])); len(rm) >= 2 {
		releaseNum = strings.TrimSpace(rm[1])
	}
	title := wave3K1FirstNonEmpty(ogTitle, rawTitle, h1)
	if strings.HasPrefix(strings.ToLower(h1), "release number") && rawTitle != "" {
		title = rawTitle
	} else if h1 != "" && !strings.HasPrefix(strings.ToLower(h1), "release number") {
		title = h1
	}
	if title == "" || wave3K1IsNegativeTitle(title) || wave3K1IsGenericTitle(title) {
		return nil
	}

	pubDate := wave3K1RxDateLike.FindString(wave3K1CleanText(mainFrag[:minIntReg(len(mainFrag), 4096)]))
	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if len(strings.Fields(bodyMD)) < 10 {
		return nil
	}

	var links []string
	seen := make(map[string]bool)
	var recs []map[string]any
	for _, lk := range wave3K1ExtractLinks(mainFrag, baseURL, 25) {
		wave3K1AddLink(&links, seen, lk.URL, baseURL)
		low := strings.ToLower(lk.URL)
		if (strings.Contains(low, "/pressroom/") || strings.Contains(low, "/news-issuances/") || strings.Contains(low, "/news/") || strings.Contains(low, ".pdf")) && len(lk.Text) >= 10 {
			recs = append(recs, map[string]any{
				"source": "financial-regulators-enforcement",
				"agency": agency,
				"title":  lk.Text,
				"url":    lk.URL,
			})
		}
	}
	if len(recs) == 0 {
		rec := map[string]any{
			"source": "financial-regulators-enforcement",
			"agency": agency,
			"title":  title,
			"url":    baseURL,
		}
		if releaseNum != "" {
			rec["releaseNumber"] = releaseNum
		}
		if pubDate != "" {
			rec["date"] = pubDate
		}
		recs = append(recs, rec)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Agency**: ")
	md.WriteString(agency)
	md.WriteByte('\n')
	if releaseNum != "" {
		md.WriteString("- **Release / Bulletin**: `")
		md.WriteString(releaseNum)
		md.WriteString("`\n")
	}
	if pubDate != "" {
		md.WriteString("- **Date**: ")
		md.WriteString(pubDate)
		md.WriteByte('\n')
	}
	md.WriteString("\n")
	md.WriteString(bodyMD)
	md.WriteByte('\n')

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   wave3K1ExtractMeta(rawHTML, "description"),
		PublishedTime: pubDate,
		Markdown:      md.String(),
		Links:         links,
		Records:       capped,
		Total:         totalPtr,
		Returned:      retPtr,
		Truncated:     truncPtr,
	}
}

func minIntReg(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ── #288 Oversight.gov IG Reports HTML ───────────────────────────────────────────────────────────

func wave3K1ExtractOversightHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := wave3K1ExtractH1(rawHTML)
	title := wave3K1FirstNonEmpty(h1, wave3K1ExtractMeta(rawHTML, "og:title"), wave3K1CleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || wave3K1IsNegativeTitle(title) || wave3K1IsGenericTitle(title) {
		return nil
	}
	mainFrag := wave3K1MainRegion(rawHTML)
	recs, rowsMD, headers, links := wave3K1ExtractTables(mainFrag, baseURL, "oversight-gov", wave3K1MaxRecords)
	seen := make(map[string]bool, len(links))
	for _, l := range links {
		seen[l] = true
	}
	for _, lk := range wave3K1ExtractLinks(mainFrag, baseURL, 25) {
		wave3K1AddLink(&links, seen, lk.URL, baseURL)
		low := strings.ToLower(lk.URL)
		if len(rowsMD) == 0 && (strings.Contains(low, "/report") || strings.Contains(low, ".pdf")) && len(lk.Text) >= 10 {
			recs = append(recs, map[string]any{
				"source": "oversight-gov",
				"title":  lk.Text,
				"url":    lk.URL,
			})
		}
	}
	bodyMD := wave3K1FragToMD(mainFrag, baseURL)
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 12 {
		return nil
	}
	pubDate := wave3K1RxDateLike.FindString(wave3K1CleanText(mainFrag[:minIntReg(len(mainFrag), 4096)]))
	if len(recs) == 0 {
		rec := map[string]any{"source": "oversight-gov", "title": title, "url": baseURL}
		if pubDate != "" {
			rec["date"] = pubDate
		}
		recs = append(recs, rec)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, len(recs))

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Source**: Oversight.gov (CIGIE Inspector General Reports)\n")
	if pubDate != "" {
		md.WriteString("- **Date**: ")
		md.WriteString(pubDate)
		md.WriteByte('\n')
	}
	if len(rowsMD) > 0 && len(headers) >= 2 {
		md.WriteString("\n## Reports\n\n| ")
		for _, h := range headers {
			md.WriteString(wave3K1MDCell(h))
			md.WriteString(" | ")
		}
		md.WriteString("\n|")
		for range headers {
			md.WriteString("---|")
		}
		md.WriteByte('\n')
		for _, row := range rowsMD {
			md.WriteString("| ")
			for i := range headers {
				val := "-"
				if i < len(row) && row[i] != "" {
					val = row[i]
				}
				md.WriteString(wave3K1MDCell(val))
				md.WriteString(" | ")
			}
			md.WriteByte('\n')
		}
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   wave3K1ExtractMeta(rawHTML, "description"),
		PublishedTime: pubDate,
		Markdown:      md.String(),
		Links:         links,
		Records:       capped,
		Total:         totalPtr,
		Returned:      retPtr,
		Truncated:     truncPtr,
	}
}
