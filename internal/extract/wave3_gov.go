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
	wave3GovMaxHTMLBytes = 2 * 1024 * 1024
	wave3GovMaxJSONBytes = 4 * 1024 * 1024
	wave3GovMaxTextBytes = 4 * 1024 * 1024
	wave3GovMaxRecords   = 25
)

var (
	wave3GovRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|406|page\s+not\s+found|not\s+found|not\s+acceptable|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|403\s+forbidden|forbidden|403\s+error)(?:\b|$)`)
	wave3GovRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3GovRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|403|404|406|410|429|500|502|503)|error|str_error_page_title|opengov\s*[\-\x{2013}\x{2014}]\s*page\s+not\s+found)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3GovRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|welcome\s+to\s+portal\s+home|search|message\s+bar|accela\s+citizen\s+access|selfservice\s+public\s+site|arcgis\s+hub|public\s+portal(?:\s*[\|\-\x{2022}]\s*civicclerk)?)$`)
	wave3GovRxHTMLTag       = newLazyRegexp(`<[^>]+>`)
	wave3GovRxSpaceCollapse = newLazyRegexp(`[ \t\r\n]+`)
	wave3GovRxHref          = newLazyRegexp(`(?i)<a\b[^>]*\bhref\s*=\s*["']([^"'#][^"']*)["'][^>]*>(.*?)</a>`)
	wave3GovRxTRow          = newLazyRegexp(`(?is)<tr\b[^>]*>(.*?)</tr>`)
	wave3GovRxTCell         = newLazyRegexp(`(?is)<t[dh]\b[^>]*>(.*?)</t[dh]>`)
	wave3GovRxDateLike      = newLazyRegexp(`\b(?:\d{4}-\d{2}-\d{2}|\d{1,2}/\d{1,2}/\d{2,4}|(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]*\s+\d{1,2},\s+\d{4})\b`)
)

// registerBuiltinHTMLModesWave3Gov registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Gov() {
	for _, mode := range []string{
		"govdelivery_html",
		"municipal_cms_html",
		"boarddocs_html",
		"civicclerk_html",
		"primegov_html",
		"agenda_portal_html",
		"accela_html",
		"tyler_energov_html",
		"opengov_html",
		"public_bid_html",
		"arcgis_hub_html",
		"junar_tyler_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return wave3GovRunHTMLModeCore(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3GovHTMLMode reports whether mode is one of the Category A Local Government HTML extractors (#202-#216).
func IsWave3GovHTMLMode(mode string) bool {
	switch mode {
	case "govdelivery_html",
		"municipal_cms_html",
		"boarddocs_html",
		"civicclerk_html",
		"primegov_html",
		"agenda_portal_html",
		"accela_html",
		"tyler_energov_html",
		"opengov_html",
		"public_bid_html",
		"arcgis_hub_html",
		"junar_tyler_html":
		return true
	default:
		return false
	}
}

// RunWave3GovHTMLMode executes a Category A HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3GovHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	if !IsWave3GovHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	res := wave3GovRunHTMLModeCore(mode, rawHTML, baseURL, wave3GovDefaultExtractorID(mode))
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

// IsWave3GovJSONMode reports whether mode is one of the Category A Local Government JSON formatters.
func IsWave3GovJSONMode(mode string) bool {
	switch mode {
	case "civicclerk_json",
		"primegov_json",
		"tyler_energov_json",
		"opengov_json",
		"arcgis_hub_json",
		"junar_tyler_json":
		return true
	default:
		return false
	}
}

// FormatWave3GovJSONDoc formats a Category A JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3GovJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3GovJSONMode(mode) || len(raw) == 0 || len(raw) > wave3GovMaxJSONBytes {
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
	case "civicclerk_json":
		doc, handled = wave3GovFormatCivicClerkJSON(parsed, origURL)
	case "primegov_json":
		doc, handled = wave3GovFormatPrimeGovJSON(parsed, origURL)
	case "tyler_energov_json":
		doc, handled = wave3GovFormatEnerGovJSON(parsed, origURL)
	case "opengov_json":
		doc, handled = wave3GovFormatOpenGovJSON(parsed, origURL)
	case "arcgis_hub_json":
		doc, handled = wave3GovFormatArcGISHubJSON(parsed, origURL)
	case "junar_tyler_json":
		doc, handled = wave3GovFormatJunarTylerJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3GovFinalizeDoc(doc), true
}

// FormatWave3GovJSONMode formats a Category A JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3GovJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3GovJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave3GovTextMode reports whether mode is handled by Category A text/XML/mixed formatters (`boarddocs_text`).
func IsWave3GovTextMode(mode string) bool {
	return mode == "boarddocs_text"
}

// FormatWave3GovTextDoc formats a Category A text/XML/JSON payload (BoardDocs Domino responses).
func FormatWave3GovTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3GovTextMode(mode) || len(rawBody) == 0 || len(rawBody) > wave3GovMaxTextBytes {
		return nil, false
	}
	doc, ok := wave3GovFormatBoardDocsText(rawBody, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3GovFinalizeDoc(doc), true
}

// FormatWave3GovTextMode formats a Category A text payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3GovTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3GovTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave3GovDefaultExtractorID(mode string) string {
	switch mode {
	case "govdelivery_html":
		return "granicus-govdelivery"
	case "municipal_cms_html":
		return "municipal-cms-pack"
	case "boarddocs_html":
		return "boarddocs"
	case "civicclerk_html":
		return "civicclerk"
	case "primegov_html":
		return "primegov"
	case "agenda_portal_html":
		return "agenda-portal-pack"
	case "accela_html":
		return "accela-citizen-access"
	case "tyler_energov_html":
		return "tyler-energov"
	case "opengov_html":
		return "opengov-portals"
	case "public_bid_html":
		return "public-bid-portals"
	case "arcgis_hub_html":
		return "arcgis-hub"
	case "junar_tyler_html":
		return "junar-tyler-data"
	default:
		return ""
	}
}

func wave3GovRunHTMLModeCore(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3GovMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3GovMaxHTMLBytes)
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

	// Cheap byte prefilter BEFORE common negative-shell checks or DOM extraction.
	if !wave3GovMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if wave3GovHasCommonNegativeShell(rawHTML, probeLower, baseURL, urlLower) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3GovDefaultExtractorID(mode)
	}

	switch mode {
	case "govdelivery_html":
		return wave3GovExtractGovDeliveryHTML(rawHTML, probeLower, baseURL, extractorID)
	case "municipal_cms_html":
		return wave3GovExtractMunicipalCMSHTML(rawHTML, probeLower, baseURL, extractorID)
	case "boarddocs_html":
		return wave3GovExtractBoardDocsHTML(rawHTML, probeLower, baseURL, extractorID)
	case "civicclerk_html":
		return wave3GovExtractCivicClerkHTML(rawHTML, probeLower, baseURL, extractorID)
	case "primegov_html":
		return wave3GovExtractPrimeGovHTML(rawHTML, probeLower, baseURL, extractorID)
	case "agenda_portal_html":
		return wave3GovExtractAgendaPortalHTML(rawHTML, probeLower, baseURL, extractorID)
	case "accela_html":
		return wave3GovExtractAccelaHTML(rawHTML, probeLower, baseURL, extractorID)
	case "tyler_energov_html":
		return wave3GovExtractEnerGovHTML(rawHTML, probeLower, baseURL, extractorID)
	case "opengov_html":
		return wave3GovExtractOpenGovHTML(rawHTML, probeLower, baseURL, extractorID)
	case "public_bid_html":
		return wave3GovExtractPublicBidHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	case "arcgis_hub_html":
		return wave3GovExtractArcGISHubHTML(rawHTML, probeLower, baseURL, extractorID)
	case "junar_tyler_html":
		return wave3GovExtractJunarTylerHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	default:
		return nil
	}
}

func wave3GovMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "govdelivery_html":
		return strings.Contains(probeLower, "shared_bulletin") ||
			strings.Contains(probeLower, "bulletin_display") ||
			strings.Contains(probeLower, "bulletin_content") ||
			strings.Contains(probeLower, "bulletin_subject") ||
			strings.Contains(probeLower, "bulletin_body") ||
			strings.Contains(urlLower, "govdelivery.com")
	case "municipal_cms_html":
		return strings.Contains(probeLower, "revize") ||
			strings.Contains(probeLower, "opencities") ||
			strings.Contains(probeLower, "visioninternet") ||
			strings.Contains(probeLower, "revizebaseurl")
	case "boarddocs_html":
		return strings.Contains(probeLower, "boarddocs") ||
			strings.Contains(probeLower, "board.nsf") ||
			strings.Contains(probeLower, "bd-get") ||
			strings.Contains(urlLower, "boarddocs.com")
	case "civicclerk_html":
		return strings.Contains(probeLower, "civicclerk") ||
			strings.Contains(urlLower, "civicclerk.com")
	case "primegov_html":
		return strings.Contains(probeLower, "primegov") ||
			strings.Contains(probeLower, "publicportal") ||
			strings.Contains(urlLower, "primegov.com")
	case "agenda_portal_html":
		return strings.Contains(probeLower, "escribemeetings") ||
			strings.Contains(probeLower, "novusagenda") ||
			strings.Contains(probeLower, "civicweb") ||
			strings.Contains(probeLower, "agendasearch-") ||
			strings.Contains(probeLower, "meetingtypelistbox") ||
			strings.Contains(probeLower, "icompass") ||
			strings.Contains(urlLower, "escribemeetings.com") ||
			strings.Contains(urlLower, "novusagenda.com") ||
			strings.Contains(urlLower, "civicweb.net")
	case "accela_html":
		return strings.Contains(probeLower, "accela") ||
			strings.Contains(probeLower, "ctl00_placeholdermain_lblpermitnumber") ||
			strings.Contains(probeLower, "ctl00_placeholdermain_lblpermittype") ||
			strings.Contains(urlLower, "capdetail.aspx") ||
			strings.Contains(urlLower, "/citizenaccess/")
	case "tyler_energov_html":
		return strings.Contains(probeLower, "energov") &&
			(strings.Contains(probeLower, "selfservice") ||
				strings.Contains(probeLower, `ng-app="app.main"`) ||
				strings.Contains(probeLower, "energovprod") ||
				strings.Contains(urlLower, "selfservice"))
	case "opengov_html":
		return strings.Contains(probeLower, "opengov") ||
			strings.Contains(probeLower, "window.__og_zeus") ||
			strings.Contains(probeLower, "rapp_standalone") ||
			strings.Contains(urlLower, "opengov.com")
	case "public_bid_html":
		return strings.Contains(probeLower, "bidnet") ||
			strings.Contains(probeLower, "bonfirehub") ||
			strings.Contains(probeLower, "bidsync") ||
			strings.Contains(probeLower, "periscope") ||
			strings.Contains(probeLower, "mets-field") ||
			strings.Contains(urlLower, "bidnetdirect.com") ||
			strings.Contains(urlLower, "bonfirehub.com") ||
			strings.Contains(urlLower, "bidsync.com")
	case "arcgis_hub_html":
		return strings.Contains(probeLower, "arcgis hub") ||
			strings.Contains(probeLower, "hub.arcgis.com") ||
			strings.Contains(probeLower, "opendata.arcgis.com") ||
			strings.Contains(probeLower, "arcgis-hub") ||
			strings.Contains(urlLower, "hub.arcgis.com") ||
			strings.Contains(urlLower, "opendata.arcgis.com") ||
			strings.Contains(urlLower, "opendata.dc.gov")
	case "junar_tyler_html":
		return strings.Contains(probeLower, "junar") ||
			strings.Contains(probeLower, "datastreambox") ||
			strings.Contains(probeLower, "datastream/datatable") ||
			strings.Contains(probeLower, "dataviews/") ||
			strings.Contains(urlLower, "junar.com") ||
			strings.Contains(urlLower, "data.paloalto.gov") ||
			strings.Contains(urlLower, "data.tylertech.com")
	default:
		return false
	}
}

// ── Shared Negative-Shell, Sanitizing & DOM Helpers ──────────────────────────────────────────────

func wave3GovIsNegativeURL(urlLower string) bool {
	if urlLower == "" {
		return false
	}
	if strings.Contains(urlLower, "/404") ||
		strings.Contains(urlLower, "/not-found") ||
		strings.Contains(urlLower, "/maintenance") ||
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

func wave3GovIsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave3GovRxNotFoundTitle.MatchString(t) ||
		wave3GovRxMaintTitle.MatchString(t) ||
		wave3GovRxErrorTitle.MatchString(t)
}

func wave3GovIsGenericTitle(title string) bool {
	return wave3GovRxGenericTitle.MatchString(strings.TrimSpace(title))
}

func wave3GovHasCommonNegativeShell(rawHTML, probeLower, baseURL, urlLower string) bool {
	if wave3GovIsNegativeURL(urlLower) {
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
		"<title>access denied</title>",
		"<title>403 forbidden</title>",
		"<title>not acceptable</title>",
		"window.kpsdk",
		"kp_uidz",
		"_incapsula_resource",
		"incapsula incident",
		"x-amzn-waf-action",
	} {
		if strings.Contains(probeLower, marker) {
			return true
		}
	}
	title := extractTitleLinearQuick(rawHTML)
	if wave3GovIsNegativeTitle(title) {
		return true
	}
	if len(rawHTML) < 8192 &&
		(strings.Contains(probeLower, `<div id="root"></div>`) ||
			strings.Contains(probeLower, `<div id="app"></div>`) ||
			strings.Contains(probeLower, `<div id="__next"></div>`) ||
			strings.Contains(probeLower, `<app-root></app-root>`)) &&
		!strings.Contains(probeLower, "__og_zeus_global_vars") &&
		!strings.Contains(probeLower, "reporting-classic-app") &&
		!strings.Contains(probeLower, "window.gon") &&
		!hasJSONLDScriptToken(rawHTML) &&
		!strings.Contains(probeLower, "<h1") &&
		!strings.Contains(probeLower, "<article") &&
		!strings.Contains(probeLower, "<table") {
		return true
	}
	return false
}

func wave3GovIsGenericJSONError(obj map[string]any) bool {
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
		if f, ok := wave3GovFloatVal(obj[k]); ok && f >= 400 {
			return true
		}
	}
	if st := strings.ToUpper(wave3GovPlain(obj["status"], 48)); st == "ERROR" || st == "NOT_FOUND" || st == "PERMISSION_DENIED" || st == "UNAUTHENTICATED" || st == "NOTAUTHENTICATED" {
		return true
	}
	if msg := wave3GovPlain(obj["message"], 200); msg != "" && len(obj) <= 3 {
		lm := strings.ToLower(msg)
		if strings.Contains(lm, "unauthorized") || strings.Contains(lm, "not found") ||
			strings.Contains(lm, "invalid") || strings.Contains(lm, "forbidden") ||
			strings.Contains(lm, "notauthenticated") || strings.Contains(lm, "no http resource") {
			return true
		}
	}
	return false
}

func wave3GovCleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = wave3GovRxHTMLTag.ReplaceAllString(s, " ")
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	return strings.TrimSpace(wave3GovRxSpaceCollapse.ReplaceAllString(s, " "))
}

func wave3GovPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3GovStringVal(v), maxLen)
}

func wave3GovFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3GovStringVal(v any) string {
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

func wave3GovFloatVal(v any) (float64, bool) {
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

func wave3GovMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func wave3GovSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func wave3GovIntPtr(n int) *int {
	v := n
	return &v
}

func wave3GovBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave3GovAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3GovExtractH1(rawHTML string) string {
	inner, ok := findElementInnerLinearDeclHTML(rawHTML, "h1", nil, 0)
	if !ok {
		return ""
	}
	return wave3GovCleanText(inner)
}

func wave3GovExtractMeta(rawHTML, key string) string {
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
				return wave3GovCleanText(content)
			}
		}
	}
	return ""
}

func wave3GovExtractByID(rawHTML, tagName, id string) string {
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

func wave3GovExtractByClassSub(rawHTML, tagName, classNeedle string) string {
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

func wave3GovFragToMD(frag, baseURL string) string {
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

func wave3GovExtractLinks(frag, baseURL string, maxLinks int) []struct{ Text, URL string } {
	matches := wave3GovRxHref.FindAllStringSubmatch(frag, maxLinks*3)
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
		txt := wave3GovCleanText(m[2])
		if txt == "" {
			continue
		}
		seen[u] = true
		out = append(out, struct{ Text, URL string }{Text: txt, URL: u})
	}
	return out
}

func wave3GovExtractBalancedJSONAfterNeedle(src, needle string, maxScan int) map[string]any {
	var emptyFallback map[string]any
	offset := 0
	for attempt := 0; attempt < 6 && offset < len(src); attempt++ {
		rel := strings.Index(src[offset:], needle)
		if rel < 0 {
			break
		}
		after := offset + rel + len(needle)
		openRel := strings.IndexByte(src[after:], '{')
		if openRel < 0 {
			break
		}
		openIdx := after + openRel
		depth := 0
		inStr := false
		esc := false
		endCap := openIdx + maxScan
		if endCap > len(src) {
			endCap = len(src)
		}
		matchedEnd := -1
		for i := openIdx; i < endCap; i++ {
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
					matchedEnd = i
					if parsed, ok := decodeJSONWithNumbers([]byte(src[openIdx : i+1])); ok {
						if obj, _ := parsed.(map[string]any); obj != nil {
							if len(obj) > 0 {
								return obj
							}
							if emptyFallback == nil {
								emptyFallback = obj
							}
						}
					}
				}
			}
			if matchedEnd >= 0 {
				break
			}
		}
		offset = after
	}
	return emptyFallback
}

func wave3GovHasType(obj map[string]any, wanted ...string) bool {
	ts := strings.ToLower(jsonLDTypeStringDeclHTML(obj))
	if ts == "" {
		return false
	}
	for _, part := range strings.Split(ts, ",") {
		p := strings.TrimSpace(part)
		if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
			p = p[idx+1:]
		}
		if idx := strings.LastIndexByte(p, ':'); idx >= 0 {
			p = p[idx+1:]
		}
		for _, w := range wanted {
			if p == strings.ToLower(w) {
				return true
			}
		}
	}
	return false
}

func wave3GovNameField(v any) string {
	switch tv := v.(type) {
	case string:
		return wave3GovCleanText(tv)
	case map[string]any:
		if n := wave3GovCleanText(wave3GovStringVal(tv["name"])); n != "" {
			return n
		}
		if d := wave3GovMap(tv["data"]); d != nil {
			return wave3GovCleanText(wave3GovStringVal(d["name"]))
		}
		return ""
	case []any:
		var parts []string
		for _, el := range tv {
			if n := wave3GovNameField(el); n != "" {
				parts = append(parts, n)
			}
		}
		return strings.Join(parts, ", ")
	default:
		return ""
	}
}

func wave3GovStripHeaderChrome(rawHTML string) string {
	out := rawHTML
	for _, tag := range []string{"header", "nav"} {
		for i := 0; i < 6; i++ {
			open, ok := findOpenTagLinearDeclHTML(out, tag, nil, 0)
			if !ok {
				break
			}
			_, closeEnd, okClose := findCloseTagLinearDeclHTML(out, tag, open.openEnd)
			if !okClose {
				break
			}
			out = out[:open.index] + " " + out[closeEnd:]
		}
	}
	return out
}

func wave3GovFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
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
	if len(doc.Records) > wave3GovMaxRecords {
		total := len(doc.Records)
		if doc.Total != nil && *doc.Total > total {
			total = *doc.Total
		}
		doc.Records = doc.Records[:wave3GovMaxRecords]
		doc.Total = wave3GovIntPtr(total)
		doc.Returned = wave3GovIntPtr(len(doc.Records))
		doc.Truncated = wave3GovBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	} else if len(doc.Records) > 0 {
		if doc.Returned == nil {
			doc.Returned = wave3GovIntPtr(len(doc.Records))
		}
		if doc.Total == nil {
			doc.Total = wave3GovIntPtr(len(doc.Records))
		}
	}
	return doc
}

func wave3GovCapRecords(recs []map[string]any, total int) ([]map[string]any, *int, *int, *bool) {
	if len(recs) == 0 {
		return nil, nil, nil, nil
	}
	if total < len(recs) {
		total = len(recs)
	}
	if len(recs) > wave3GovMaxRecords {
		recs = recs[:wave3GovMaxRecords]
		return recs, wave3GovIntPtr(total), wave3GovIntPtr(len(recs)), wave3GovBoolPtr(true)
	}
	trunc := total > len(recs)
	if trunc {
		return recs, wave3GovIntPtr(total), wave3GovIntPtr(len(recs)), wave3GovBoolPtr(true)
	}
	return recs, wave3GovIntPtr(total), wave3GovIntPtr(len(recs)), nil
}

func wave3GovHostFromURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

func wave3GovMDCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

// ── #202 Granicus GovDelivery (`govdelivery_html`) ───────────────────────────────────────────────

func wave3GovExtractGovDeliveryBodyFrag(slimHTML string) string {
	for _, id := range []string{"bulletin_body", "bulletin_content", "shared_bulletin"} {
		if frag := wave3GovExtractByID(slimHTML, "div", id); frag != "" {
			return frag
		}
	}
	for _, cls := range []string{"bulletin_body", "bulletin_content"} {
		if frag := wave3GovExtractByClassSub(slimHTML, "div", cls); frag != "" {
			return frag
		}
	}
	// Email HTML inside #bulletin_body / #bulletin_content frequently contains unclosed <div> tags
	// that cause balanced-div depth matching to reach EOF. Slice boundedly up to bulletin_footer / </body>.
	for _, id := range []string{"bulletin_body", "bulletin_content", "shared_bulletin"} {
		open, ok := findOpenTagLinearDeclHTML(slimHTML, "div", func(attrStr string) bool {
			v, okID := getAttrValueLinearDeclHTML(attrStr, "id")
			return okID && strings.EqualFold(strings.TrimSpace(v), id)
		}, 0)
		if !ok || open.selfClosing || open.openEnd >= len(slimHTML) {
			continue
		}
		tail := slimHTML[open.openEnd:]
		if len(tail) > 262_144 {
			tail = truncateUTF8SafeFullDocGo(tail, 262_144)
		}
		endIdx := len(tail)
		for _, stopNeedle := range []string{`id="bulletin_footer"`, `id='bulletin_footer'`, `class="bulletin_footer"`, `class='bulletin_footer'`, "</body", "</html"} {
			if idx := indexFoldASCIIExtract(tail, stopNeedle); idx >= 0 && idx < endIdx {
				if lt := strings.LastIndexByte(tail[:idx], '<'); lt >= 0 {
					endIdx = lt
				} else {
					endIdx = idx
				}
			}
		}
		if endIdx > 0 {
			return tail[:endIdx]
		}
	}
	if mFrag, okM := findElementInnerLinearDeclHTML(slimHTML, "main", nil, 0); okM && strings.TrimSpace(mFrag) != "" {
		return mFrag
	}
	if aFrag, okA := findElementInnerLinearDeclHTML(slimHTML, "article", nil, 0); okA && strings.TrimSpace(aFrag) != "" {
		return aFrag
	}
	// Email-style GovDelivery templates wrap the entire bulletin inside a layout <table>.
	bestTable := ""
	pos := 0
	for i := 0; i < 8 && pos < len(slimHTML); i++ {
		openT, okT := findOpenTagLinearDeclHTML(slimHTML, "table", nil, pos)
		if !okT {
			break
		}
		if openT.selfClosing {
			pos = openT.openEnd
			continue
		}
		innerT, okInner := findElementInnerLinearDeclHTML(slimHTML, "table", nil, openT.index)
		if okInner && len(innerT) > len(bestTable) {
			bestTable = innerT
		}
		pos = openT.openEnd
		if okInner {
			pos = openT.openEnd + len(innerT)
		}
	}
	if len(strings.Fields(wave3GovCleanText(bestTable))) >= 5 {
		return bestTable
	}
	if bFrag, okB := findElementInnerLinearDeclHTML(slimHTML, "body", nil, 0); okB {
		return bFrag
	}
	return ""
}

func wave3GovExtractGovDeliveryHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	headProbe := rawHTML
	if len(headProbe) > 131_072 {
		headProbe = truncateUTF8SafeFullDocGo(headProbe, 131_072)
	}
	slimHTML := stripScriptsAndStylesDeclHTML(rawHTML)
	if len(slimHTML) > 393_216 {
		slimHTML = truncateUTF8SafeFullDocGo(slimHTML, 393_216)
	}

	subjFrag := wave3GovFirstNonEmpty(
		wave3GovExtractByClassSub(slimHTML, "h1", "bulletin_subject"),
		wave3GovExtractByClassSub(slimHTML, "div", "bulletin_subject"),
	)
	h1 := wave3GovFirstNonEmpty(wave3GovCleanText(subjFrag), wave3GovExtractH1(slimHTML))
	if h1 != "" && wave3GovIsGenericTitle(h1) {
		h1 = ""
	}
	title := wave3GovFirstNonEmpty(h1, wave3GovExtractMeta(headProbe, "og:title"), wave3GovCleanText(extractTitleLinearQuick(headProbe)))
	if title == "" || wave3GovIsNegativeTitle(title) || wave3GovIsGenericTitle(title) {
		return nil
	}

	bodyFrag := wave3GovExtractGovDeliveryBodyFrag(slimHTML)
	var bodyMD string
	if strings.TrimSpace(bodyFrag) != "" {
		doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+bodyFrag+"</body></html>", FullExtractOptions{
			BaseURL:                 baseURL,
			OnlyMainContent:         false,
			IncludeImages:           false,
			IsFragment:              false,
			SkipUniversalExtractors: true,
			SkipPlainText:           true,
		})
		bodyMD = strings.TrimSpace(doc.Markdown)
	}
	if len(strings.Fields(bodyMD)) < 5 {
		return nil
	}

	headerFrag := wave3GovExtractByID(slimHTML, "div", "bulletin_header")
	headerTxt := wave3GovCleanText(headerFrag)
	pubDate := wave3GovRxDateLike.FindString(headerTxt + " " + wave3GovCleanText(wave3GovExtractByID(slimHTML, "div", "bulletin_footer")))

	var links []string
	seen := make(map[string]bool)
	for _, lk := range wave3GovExtractLinks(bodyFrag, baseURL, 25) {
		wave3GovAddLink(&links, seen, lk.URL, baseURL)
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Platform**: Granicus GovDelivery\n")
	if pubDate != "" {
		md.WriteString("- **Date**: ")
		md.WriteString(pubDate)
		md.WriteByte('\n')
	}
	if headerTxt != "" && len(headerTxt) <= 180 {
		md.WriteString("- **Sender**: ")
		md.WriteString(headerTxt)
		md.WriteByte('\n')
	}
	md.WriteString("\n## Bulletin\n\n")
	md.WriteString(bodyMD)
	md.WriteByte('\n')

	rec := map[string]any{
		"source": "granicus-govdelivery",
		"title":  title,
		"url":    baseURL,
	}
	if pubDate != "" {
		rec["date"] = pubDate
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   wave3GovExtractMeta(headProbe, "description"),
		PublishedTime: pubDate,
		Markdown:      md.String(),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3GovIntPtr(1),
		Returned:      wave3GovIntPtr(1),
	}
}

// ── #203 Municipal CMS Pack (`municipal_cms_html`) ───────────────────────────────────────────────

func wave3GovExtractMunicipalCMSHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	platform := "revize"
	if strings.Contains(probeLower, "opencities") || strings.Contains(probeLower, "visioninternet") {
		platform = "opencities"
	}
	headProbe := rawHTML
	if len(headProbe) > 131_072 {
		headProbe = truncateUTF8SafeFullDocGo(headProbe, 131_072)
	}
	slimHTML := stripScriptsAndStylesDeclHTML(rawHTML)
	if len(slimHTML) > 786_432 {
		slimHTML = truncateUTF8SafeFullDocGo(slimHTML, 786_432)
	}

	ogTitle := wave3GovExtractMeta(headProbe, "og:title")
	pageTitle := wave3GovCleanText(extractTitleLinearQuick(headProbe))
	h1 := wave3GovExtractH1(slimHTML)
	if h1 != "" {
		if wave3GovIsNegativeTitle(h1) {
			return nil
		}
		if wave3GovIsGenericTitle(h1) {
			h1 = ""
		}
	}
	title := wave3GovFirstNonEmpty(h1, ogTitle, pageTitle)
	if title == "" || wave3GovIsNegativeTitle(title) || wave3GovIsGenericTitle(title) {
		return nil
	}

	var bodyFrag string
	if bodyFrag = wave3GovExtractByID(slimHTML, "div", "main-content"); bodyFrag == "" {
		if bodyFrag = wave3GovExtractByID(slimHTML, "div", "main"); bodyFrag == "" {
			if bodyFrag = wave3GovExtractByID(slimHTML, "div", "post"); bodyFrag == "" {
				if bodyFrag = wave3GovExtractByID(slimHTML, "main", "main"); bodyFrag == "" {
					if bodyFrag = wave3GovExtractByClassSub(slimHTML, "div", "document-center"); bodyFrag == "" {
						bodyFrag = wave3GovExtractByClassSub(slimHTML, "div", "main-content")
					}
				}
			}
		}
	}
	if bodyFrag == "" {
		if mFrag, okM := findElementInnerLinearDeclHTML(slimHTML, "main", nil, 0); okM {
			bodyFrag = mFrag
		} else if aFrag, okA := findElementInnerLinearDeclHTML(slimHTML, "article", nil, 0); okA {
			bodyFrag = aFrag
		}
	}
	if len(bodyFrag) > 80*1024 {
		bodyFrag = truncateUTF8SafeFullDocGo(bodyFrag, 80*1024)
	}
	bodyMD := wave3GovFragToMD(bodyFrag, baseURL)

	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)
	linkSource := bodyFrag
	if linkSource == "" {
		linkSource = slimHTML
	}
	for _, lk := range wave3GovExtractLinks(linkSource, baseURL, 40) {
		lowU := strings.ToLower(lk.URL)
		if strings.HasSuffix(lowU, ".pdf") || strings.Contains(lowU, "document_center") ||
			strings.Contains(lowU, "agenda") || strings.Contains(lowU, "minutes") ||
			strings.Contains(lowU, "revize") {
			if !seen[lk.URL] {
				wave3GovAddLink(&links, seen, lk.URL, baseURL)
				recs = append(recs, map[string]any{
					"source":   "municipal-cms-pack",
					"platform": platform,
					"title":    lk.Text,
					"url":      lk.URL,
				})
			}
		}
	}
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 12 {
		return nil
	}

	desc := wave3GovExtractMeta(headProbe, "description")
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **CMS Platform**: ")
	md.WriteString(platform)
	md.WriteByte('\n')
	if desc != "" {
		md.WriteString("- **Summary**: ")
		md.WriteString(desc)
		md.WriteByte('\n')
	}
	if len(recs) > 0 {
		md.WriteString("\n## Documents & Resources\n\n| Title | URL |\n|---|---|\n")
		capN := len(recs)
		if capN > wave3GovMaxRecords {
			capN = wave3GovMaxRecords
		}
		for _, r := range recs[:capN] {
			md.WriteString("| ")
			md.WriteString(wave3GovMDCell(wave3GovStringVal(r["title"])))
			md.WriteString(" | ")
			md.WriteString(wave3GovMDCell(wave3GovStringVal(r["url"])))
			md.WriteString(" |\n")
		}
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}

	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       total,
		Returned:    ret,
		Truncated:   trunc,
	}
}

// ── #204 BoardDocs (`boarddocs_text` & `boarddocs_html`) ─────────────────────────────────────────

func wave3GovFormatBoardDocsText(rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawBody, "\ufeff"))
	if trimmed == "" {
		return nil, false
	}
	low := asciiLowerExtractString(trimmed)
	if strings.Contains(low, "error from cloudfront") ||
		strings.Contains(low, "the request could not be satisfied") ||
		strings.Contains(low, "<title>404") ||
		strings.Contains(low, "<h1>403") {
		return nil, false
	}

	orgLabel := wave3GovFirstNonEmpty(params["org"], params["state"], "BoardDocs")
	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)

	if trimmed[0] == '{' || trimmed[0] == '[' {
		parsed, ok := decodeJSONWithNumbers([]byte(trimmed))
		if !ok || parsed == nil {
			return nil, false
		}
		var arr []any
		if m := wave3GovMap(parsed); m != nil {
			if wave3GovIsGenericJSONError(m) {
				return nil, false
			}
			arr = wave3GovSlice(m["meetings"])
			if arr == nil {
				arr = wave3GovSlice(m["items"])
			}
			if arr == nil {
				arr = wave3GovSlice(m["data"])
			}
		} else {
			arr = wave3GovSlice(parsed)
		}
		for _, el := range arr {
			m := wave3GovMap(el)
			if m == nil {
				continue
			}
			name := wave3GovFirstNonEmpty(wave3GovPlain(m["name"], 200), wave3GovPlain(m["title"], 200), wave3GovPlain(m["description"], 200))
			if name == "" {
				continue
			}
			dt := wave3GovFirstNonEmpty(wave3GovPlain(m["date"], 48), wave3GovPlain(m["startDate"], 48))
			u := SanitizeSchemaHTTPSURL(wave3GovStringVal(m["url"]), origURL)
			if u != "" {
				wave3GovAddLink(&links, seen, u, origURL)
			}
			rec := map[string]any{"source": "boarddocs", "title": name}
			if dt != "" {
				rec["date"] = dt
			}
			if u != "" {
				rec["url"] = u
			}
			recs = append(recs, rec)
		}
	} else {
		// Domino XML (<meetings><meeting>...) or HTML fragment
		for _, tag := range []string{"meeting", "agendaitem", "item"} {
			blocks := findAllLinearElementInnersGo(trimmed, tag, 60)
			if len(blocks) == 0 {
				continue
			}
			for _, b := range blocks {
				name := wave3GovFirstNonEmpty(
					wave3GovCleanText(extractXMLTagTextGo(b, "name")),
					wave3GovCleanText(extractXMLTagTextGo(b, "title")),
					wave3GovCleanText(extractXMLTagTextGo(b, "subject")),
				)
				if name == "" {
					continue
				}
				dt := wave3GovFirstNonEmpty(
					wave3GovCleanText(extractXMLTagTextGo(b, "date")),
					wave3GovCleanText(extractXMLTagTextGo(b, "start")),
				)
				id := wave3GovCleanText(extractXMLTagTextGo(b, "id"))
				rec := map[string]any{"source": "boarddocs", "title": name}
				if dt != "" {
					rec["date"] = dt
				}
				if id != "" {
					rec["id"] = id
				}
				recs = append(recs, rec)
			}
			if len(recs) > 0 {
				break
			}
		}
		if len(recs) == 0 {
			for _, lk := range wave3GovExtractLinks(trimmed, origURL, 30) {
				wave3GovAddLink(&links, seen, lk.URL, origURL)
				recs = append(recs, map[string]any{
					"source": "boarddocs",
					"title":  lk.Text,
					"url":    lk.URL,
				})
			}
		}
	}

	if len(recs) == 0 {
		return nil, false
	}

	title := "BoardDocs Meetings: " + strings.ToUpper(orgLabel)
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n| Item | Date | ID / Link |\n|---|---|---|\n")
	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	for _, r := range capped {
		md.WriteString("| ")
		md.WriteString(wave3GovMDCell(wave3GovStringVal(r["title"])))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["date"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["url"]), wave3GovStringVal(r["id"]), "-")))
		md.WriteString(" |\n")
	}

	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  md.String(),
		Links:     links,
		Records:   capped,
		Total:     total,
		Returned:  ret,
		Truncated: trunc,
	}, true
}

func wave3GovExtractBoardDocsHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	title := wave3GovFirstNonEmpty(wave3GovExtractH1(rawHTML), wave3GovCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || wave3GovIsNegativeTitle(title) || wave3GovIsGenericTitle(title) {
		return nil
	}
	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)
	for _, lk := range wave3GovExtractLinks(rawHTML, baseURL, 35) {
		lowU := strings.ToLower(lk.URL)
		if strings.Contains(lowU, "board.nsf") || strings.Contains(lowU, "bd-get") || strings.Contains(lowU, "agenda") {
			wave3GovAddLink(&links, seen, lk.URL, baseURL)
			recs = append(recs, map[string]any{
				"source": "boarddocs",
				"title":  lk.Text,
				"url":    lk.URL,
			})
		}
	}
	bodyFrag := wave3GovFirstNonEmpty(
		wave3GovExtractByID(rawHTML, "div", "meeting-list"),
		wave3GovExtractByID(rawHTML, "div", "agenda-content"),
		wave3GovExtractByID(rawHTML, "main", "main"),
	)
	bodyMD := wave3GovFragToMD(bodyFrag, baseURL)
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 15 {
		return nil
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Platform**: BoardDocs\n")
	if bodyMD != "" {
		md.WriteByte('\n')
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       total,
		Returned:    ret,
		Truncated:   trunc,
	}
}

// ── #205 CivicClerk (`civicclerk_json` & `civicclerk_html`) ──────────────────────────────────────

func wave3GovFormatCivicClerkJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave3GovMap(parsed)
	if obj == nil || wave3GovIsGenericJSONError(obj) {
		return nil, false
	}

	host := wave3GovHostFromURL(origURL)
	var items []any
	if valArr := wave3GovSlice(obj["value"]); valArr != nil {
		items = valArr
	} else if obj["eventName"] != nil || obj["id"] != nil {
		items = []any{obj}
	}
	if len(items) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)

	for _, el := range items {
		m := wave3GovMap(el)
		if m == nil {
			continue
		}
		if pub, hasPub := m["isPublished"].(bool); hasPub && !pub {
			continue
		}
		name := wave3GovPlain(m["eventName"], 220)
		if name == "" {
			continue
		}
		id := wave3GovPlain(m["id"], 32)
		start := wave3GovFirstNonEmpty(wave3GovPlain(m["startDateTime"], 40), wave3GovPlain(m["eventDate"], 40))
		cat := wave3GovPlain(m["categoryName"], 120)
		desc := wave3GovPlain(m["eventDescription"], 300)
		agendaName := wave3GovPlain(m["agendaName"], 160)
		mediaURL := SanitizeSchemaHTTPSURL(wave3GovStringVal(m["mediaSourcePath"]), origURL)
		if mediaURL != "" {
			wave3GovAddLink(&links, seen, mediaURL, origURL)
		}
		rec := map[string]any{
			"source": "civicclerk",
			"title":  name,
		}
		if id != "" {
			rec["id"] = id
		}
		if start != "" {
			rec["startDateTime"] = start
		}
		if cat != "" {
			rec["category"] = cat
		}
		if agendaName != "" {
			rec["agendaName"] = agendaName
		}
		if desc != "" {
			rec["description"] = desc
		}
		if mediaURL != "" {
			rec["url"] = mediaURL
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "CivicClerk Events"
	if host != "" {
		title = "CivicClerk Events (" + host + ")"
	}
	if len(recs) == 1 && wave3GovStringVal(recs[0]["title"]) != "" {
		title = wave3GovStringVal(recs[0]["title"])
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n| Event | Date / Time | Category | Agenda |\n|---|---|---|---|\n")
	capped, total, ret, trunc := wave3GovCapRecords(recs, len(items))
	for _, r := range capped {
		md.WriteString("| ")
		md.WriteString(wave3GovMDCell(wave3GovStringVal(r["title"])))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["startDateTime"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["category"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["agendaName"]), "-")))
		md.WriteString(" |\n")
	}

	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  md.String(),
		Links:     links,
		Records:   capped,
		Total:     total,
		Returned:  ret,
		Truncated: trunc,
	}, true
}

func wave3GovExtractCivicClerkHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	// Reject unhydrated Vite SPA shell (<div id="root"></div> without event data)
	if !strings.Contains(probeLower, "<article") && !strings.Contains(probeLower, "<table") && !hasJSONLDScriptToken(rawHTML) {
		return nil
	}
	h1 := wave3GovExtractH1(rawHTML)
	if h1 == "" || wave3GovIsNegativeTitle(h1) || wave3GovIsGenericTitle(h1) {
		return nil
	}
	bodyMD := wave3GovFragToMD(rawHTML, baseURL)
	if len(strings.Fields(bodyMD)) < 15 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       h1,
		Markdown:    "# " + h1 + "\n\n" + bodyMD,
	}
}

// ── #206 PrimeGov (`primegov_json` & `primegov_html`) ────────────────────────────────────────────

func wave3GovFormatPrimeGovJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var arr []any
	if a := wave3GovSlice(parsed); a != nil {
		arr = a
	} else if obj := wave3GovMap(parsed); obj != nil {
		if wave3GovIsGenericJSONError(obj) {
			return nil, false
		}
		for _, k := range []string{"value", "data", "meetings", "items"} {
			if sub := wave3GovSlice(obj[k]); sub != nil {
				arr = sub
				break
			}
		}
	}
	if len(arr) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)
	for _, el := range arr {
		m := wave3GovMap(el)
		if m == nil {
			continue
		}
		title := wave3GovFirstNonEmpty(
			wave3GovPlain(m["title"], 220),
			wave3GovPlain(m["meetingName"], 220),
			wave3GovPlain(m["committeeName"], 220),
		)
		if title == "" {
			continue
		}
		dt := wave3GovFirstNonEmpty(wave3GovPlain(m["dateTime"], 48), wave3GovPlain(m["meetingDate"], 48), wave3GovPlain(m["date"], 48))
		committee := wave3GovPlain(m["committeeName"], 160)
		agendaURL := SanitizeSchemaHTTPSURL(wave3GovStringVal(m["agendaUrl"]), origURL)
		if agendaURL != "" {
			wave3GovAddLink(&links, seen, agendaURL, origURL)
		}
		rec := map[string]any{
			"source": "primegov",
			"title":  title,
		}
		if id := wave3GovPlain(m["id"], 32); id != "" {
			rec["id"] = id
		}
		if dt != "" {
			rec["date"] = dt
		}
		if committee != "" {
			rec["committee"] = committee
		}
		if agendaURL != "" {
			rec["url"] = agendaURL
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}

	host := wave3GovHostFromURL(origURL)
	docTitle := "PrimeGov Upcoming Meetings"
	if host != "" {
		docTitle = "PrimeGov Meetings (" + host + ")"
	}
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(docTitle)
	md.WriteString("\n\n| Meeting | Date | Committee |\n|---|---|---|\n")
	capped, total, ret, trunc := wave3GovCapRecords(recs, len(arr))
	for _, r := range capped {
		md.WriteString("| ")
		md.WriteString(wave3GovMDCell(wave3GovStringVal(r["title"])))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["date"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["committee"]), "-")))
		md.WriteString(" |\n")
	}

	return &DeclarativeFormattedDoc{
		Title:     docTitle,
		Markdown:  md.String(),
		Links:     links,
		Records:   capped,
		Total:     total,
		Returned:  ret,
		Truncated: trunc,
	}, true
}

func wave3GovExtractPrimeGovHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := wave3GovExtractH1(rawHTML)
	title := wave3GovFirstNonEmpty(h1, wave3GovCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || wave3GovIsNegativeTitle(title) || wave3GovIsGenericTitle(title) {
		return nil
	}
	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)
	for _, lk := range wave3GovExtractLinks(rawHTML, baseURL, 35) {
		lowU := strings.ToLower(lk.URL)
		if strings.Contains(lowU, "/portal/meeting") || strings.Contains(lowU, "compileoutput") || strings.Contains(lowU, ".pdf") {
			wave3GovAddLink(&links, seen, lk.URL, baseURL)
			recs = append(recs, map[string]any{
				"source": "primegov",
				"title":  lk.Text,
				"url":    lk.URL,
			})
		}
	}
	if len(recs) == 0 && !strings.Contains(probeLower, "<table") {
		return nil
	}
	bodyMD := wave3GovFragToMD(wave3GovFirstNonEmpty(wave3GovExtractByClassSub(rawHTML, "div", "meeting"), rawHTML), baseURL)
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 15 {
		return nil
	}
	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + title + "\n\n" + bodyMD,
		Links:       links,
		Records:     capped,
		Total:       total,
		Returned:    ret,
		Truncated:   trunc,
	}
}

// ── #207 Agenda Portal Pack (`agenda_portal_html`) ───────────────────────────────────────────────

func wave3GovExtractAgendaPortalHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	platform := "civicweb"
	if strings.Contains(probeLower, "escribemeetings") || strings.Contains(probeLower, "meetingtypelistbox") {
		platform = "escribe"
	} else if strings.Contains(probeLower, "novusagenda") || strings.Contains(probeLower, "agendasearch-") {
		platform = "novusagenda"
	}

	title := wave3GovFirstNonEmpty(wave3GovExtractH1(rawHTML), wave3GovExtractMeta(rawHTML, "og:title"), wave3GovCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || wave3GovIsNegativeTitle(title) || wave3GovIsGenericTitle(title) {
		return nil
	}

	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)

	for _, lk := range wave3GovExtractLinks(rawHTML, baseURL, 60) {
		lowU := strings.ToLower(lk.URL)
		if strings.Contains(lowU, "meeting.aspx") ||
			strings.Contains(lowU, "meetinginformation.aspx") ||
			strings.Contains(lowU, "agendapublic/meetings") ||
			strings.Contains(lowU, "document.aspx") ||
			strings.Contains(lowU, "fileopen.aspx") ||
			strings.HasSuffix(lowU, ".pdf") {
			if !seen[lk.URL] {
				wave3GovAddLink(&links, seen, lk.URL, baseURL)
				rec := map[string]any{
					"source":   "agenda-portal-pack",
					"platform": platform,
					"title":    lk.Text,
					"url":      lk.URL,
				}
				if dm := wave3GovRxDateLike.FindString(lk.Text); dm != "" {
					rec["date"] = dm
				}
				recs = append(recs, rec)
			}
		}
	}

	// Fallback: check table rows for meeting rows if link paths differ
	if len(recs) == 0 {
		for _, tr := range wave3GovRxTRow.FindAllStringSubmatch(rawHTML, 40) {
			cells := wave3GovRxTCell.FindAllStringSubmatch(tr[1], 8)
			if len(cells) < 2 {
				continue
			}
			rowTxt := wave3GovCleanText(cells[0][1])
			if rowTxt == "" || len(rowTxt) < 4 {
				continue
			}
			if dm := wave3GovRxDateLike.FindString(wave3GovCleanText(tr[1])); dm != "" {
				recs = append(recs, map[string]any{
					"source":   "agenda-portal-pack",
					"platform": platform,
					"title":    rowTxt,
					"date":     dm,
					"url":      baseURL,
				})
			}
		}
	}

	// Reject WebForms empty search views without meeting rows/agenda links
	if len(recs) == 0 {
		return nil
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Agenda Platform**: ")
	md.WriteString(platform)
	md.WriteString("\n\n## Meetings & Agendas\n\n| Meeting / Document | URL |\n|---|---|\n")
	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	for _, r := range capped {
		md.WriteString("| ")
		md.WriteString(wave3GovMDCell(wave3GovStringVal(r["title"])))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovStringVal(r["url"])))
		md.WriteString(" |\n")
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       total,
		Returned:    ret,
		Truncated:   trunc,
	}
}

// ── #209 Accela Citizen Access (`accela_html`, strictly read-only GET) ───────────────────────────

func wave3GovExtractAccelaHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	// Extract Accela ASP.NET permit record spans directly; NEVER submit forms.
	permitNum := wave3GovCleanText(wave3GovExtractByID(rawHTML, "span", "ctl00_PlaceHolderMain_lblPermitNumber"))
	permitType := wave3GovCleanText(wave3GovExtractByID(rawHTML, "span", "ctl00_PlaceHolderMain_lblPermitType"))
	status := wave3GovCleanText(wave3GovExtractByID(rawHTML, "span", "ctl00_PlaceHolderMain_lblRecordStatus"))
	expDate := wave3GovFirstNonEmpty(
		wave3GovCleanText(wave3GovExtractByID(rawHTML, "span", "ctl00_PlaceHolderMain_lblExpirtionDate")),
		wave3GovCleanText(wave3GovExtractByID(rawHTML, "span", "ctl00_PlaceHolderMain_lblExpirationDate")),
	)
	workLoc := wave3GovCleanText(wave3GovExtractByID(rawHTML, "div", "ctl00_PlaceHolderMain_divWorkLocation"))
	projDesc := wave3GovCleanText(wave3GovExtractByID(rawHTML, "div", "ctl00_PlaceHolderMain_divProjectDescription"))

	// Require at least permitNum or permitType (reject generic Default.aspx / "Message Bar" shells)
	if permitNum == "" && permitType == "" {
		return nil
	}

	title := wave3GovFirstNonEmpty(
		strings.TrimSpace(permitNum+" - "+permitType),
		permitNum,
		permitType,
	)
	if permitNum == "" || permitType == "" {
		title = wave3GovFirstNonEmpty(permitNum, permitType)
	}

	var links []string
	seen := make(map[string]bool)
	if docList := wave3GovExtractByID(rawHTML, "div", "ctl00_PlaceHolderMain_divDocumentlist"); docList != "" {
		for _, lk := range wave3GovExtractLinks(docList, baseURL, 20) {
			wave3GovAddLink(&links, seen, lk.URL, baseURL)
		}
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Platform**: Accela Citizen Access (Read-Only)\n")
	if permitNum != "" {
		md.WriteString("- **Permit Number**: `")
		md.WriteString(permitNum)
		md.WriteString("`\n")
	}
	if permitType != "" {
		md.WriteString("- **Record Type**: ")
		md.WriteString(permitType)
		md.WriteByte('\n')
	}
	if status != "" {
		md.WriteString("- **Record Status**: ")
		md.WriteString(status)
		md.WriteByte('\n')
	}
	if expDate != "" {
		md.WriteString("- **Expiration Date**: ")
		md.WriteString(expDate)
		md.WriteByte('\n')
	}
	if workLoc != "" {
		md.WriteString("- **Work Location**: ")
		md.WriteString(workLoc)
		md.WriteByte('\n')
	}
	if projDesc != "" {
		md.WriteString("\n## Project Description\n\n")
		md.WriteString(projDesc)
		md.WriteByte('\n')
	}

	rec := map[string]any{
		"source": "accela-citizen-access",
		"title":  title,
		"url":    baseURL,
	}
	if permitNum != "" {
		rec["permitNumber"] = permitNum
	}
	if permitType != "" {
		rec["permitType"] = permitType
	}
	if status != "" {
		rec["status"] = status
	}
	if expDate != "" {
		rec["expirationDate"] = expDate
	}
	if workLoc != "" {
		rec["workLocation"] = workLoc
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: projDesc,
		Markdown:    md.String(),
		Links:       links,
		Records:     []map[string]any{rec},
		Total:       wave3GovIntPtr(1),
		Returned:    wave3GovIntPtr(1),
	}
}

// ── #210 Tyler EnerGov (`tyler_energov_json` & `tyler_energov_html`) ────────────────────────────

func wave3GovFormatEnerGovJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave3GovMap(parsed)
	if obj == nil || wave3GovIsGenericJSONError(obj) {
		return nil, false
	}
	var items []any
	if res := wave3GovMap(obj["Result"]); res != nil {
		if arr := wave3GovSlice(res["Entities"]); arr != nil {
			items = arr
		} else {
			items = []any{res}
		}
	} else if arr := wave3GovSlice(obj["Entities"]); arr != nil {
		items = arr
	} else if arr := wave3GovSlice(obj["results"]); arr != nil {
		items = arr
	} else if obj["CaseNumber"] != nil || obj["PermitNumber"] != nil || obj["PlanNumber"] != nil {
		items = []any{obj}
	}
	if len(items) == 0 {
		return nil, false
	}

	var recs []map[string]any
	for _, el := range items {
		m := wave3GovMap(el)
		if m == nil {
			continue
		}
		num := wave3GovFirstNonEmpty(
			wave3GovPlain(m["CaseNumber"], 80),
			wave3GovPlain(m["PermitNumber"], 80),
			wave3GovPlain(m["PlanNumber"], 80),
			wave3GovPlain(m["LicenseNumber"], 80),
		)
		typ := wave3GovFirstNonEmpty(wave3GovPlain(m["CaseType"], 120), wave3GovPlain(m["PermitType"], 120), wave3GovPlain(m["Type"], 120))
		status := wave3GovFirstNonEmpty(wave3GovPlain(m["CaseStatus"], 80), wave3GovPlain(m["Status"], 80))
		addr := wave3GovFirstNonEmpty(wave3GovPlain(m["AddressDisplay"], 180), wave3GovPlain(m["MainAddress"], 180))
		if num == "" && typ == "" {
			continue
		}
		rec := map[string]any{
			"source": "tyler-energov",
			"title":  wave3GovFirstNonEmpty(num, typ),
		}
		if num != "" {
			rec["recordNumber"] = num
		}
		if typ != "" {
			rec["recordType"] = typ
		}
		if status != "" {
			rec["status"] = status
		}
		if addr != "" {
			rec["address"] = addr
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "Tyler EnerGov Records"
	if len(recs) == 1 {
		title = "EnerGov: " + wave3GovStringVal(recs[0]["title"])
	}
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n| Record | Type | Status | Address |\n|---|---|---|---|\n")
	capped, total, ret, trunc := wave3GovCapRecords(recs, len(items))
	for _, r := range capped {
		md.WriteString("| ")
		md.WriteString(wave3GovMDCell(wave3GovStringVal(r["title"])))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["recordType"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["status"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["address"]), "-")))
		md.WriteString(" |\n")
	}

	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  md.String(),
		Records:   capped,
		Total:     total,
		Returned:  ret,
		Truncated: trunc,
	}, true
}

func wave3GovExtractEnerGovHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	// Reject unhydrated AngularJS SelfService SPA shell ("Welcome to portal home")
	if strings.Contains(probeLower, "welcome to portal home") &&
		!strings.Contains(probeLower, "permitnumber") &&
		!strings.Contains(probeLower, "casenumber") &&
		!strings.Contains(probeLower, "<table") {
		return nil
	}
	h1 := wave3GovExtractH1(rawHTML)
	title := wave3GovFirstNonEmpty(h1, wave3GovCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || wave3GovIsNegativeTitle(title) || wave3GovIsGenericTitle(title) {
		return nil
	}
	detailFrag := wave3GovFirstNonEmpty(
		wave3GovExtractByClassSub(rawHTML, "div", "permit-detail"),
		wave3GovExtractByClassSub(rawHTML, "div", "case-detail"),
		wave3GovExtractByID(rawHTML, "main", "main"),
	)
	bodyMD := wave3GovFragToMD(detailFrag, baseURL)
	if len(strings.Fields(bodyMD)) < 12 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + title + "\n\n- **Platform**: Tyler EnerGov\n\n" + bodyMD,
		Records: []map[string]any{{
			"source": "tyler-energov",
			"title":  title,
			"url":    baseURL,
		}},
		Total:    wave3GovIntPtr(1),
		Returned: wave3GovIntPtr(1),
	}
}

// ── #211 OpenGov Portals (`opengov_json` & `opengov_html`) ───────────────────────────────────────

func wave3GovFormatOpenGovJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave3GovMap(parsed)
	if obj == nil || wave3GovIsGenericJSONError(obj) {
		return nil, false
	}
	var arr []any
	for _, k := range []string{"data", "results", "items", "reports", "datasets"} {
		if sub := wave3GovSlice(obj[k]); sub != nil {
			arr = sub
			break
		}
	}
	if arr == nil && (obj["title"] != nil || obj["name"] != nil) {
		arr = []any{obj}
	}
	if len(arr) == 0 {
		return nil, false
	}
	var recs []map[string]any
	for _, el := range arr {
		m := wave3GovMap(el)
		if m == nil {
			continue
		}
		name := wave3GovFirstNonEmpty(wave3GovPlain(m["title"], 200), wave3GovPlain(m["name"], 200))
		if name == "" {
			continue
		}
		rec := map[string]any{
			"source": "opengov-portals",
			"title":  name,
		}
		if id := wave3GovPlain(m["id"], 64); id != "" {
			rec["id"] = id
		}
		if desc := wave3GovPlain(m["description"], 260); desc != "" {
			rec["description"] = desc
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := "OpenGov Transparency (" + wave3GovFirstNonEmpty(wave3GovHostFromURL(origURL), "portal") + ")"
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n| Title | ID |\n|---|---|\n")
	capped, total, ret, trunc := wave3GovCapRecords(recs, len(arr))
	for _, r := range capped {
		md.WriteString("| ")
		md.WriteString(wave3GovMDCell(wave3GovStringVal(r["title"])))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["id"]), "-")))
		md.WriteString(" |\n")
	}
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  md.String(),
		Records:   capped,
		Total:     total,
		Returned:  ret,
		Truncated: trunc,
	}, true
}

func wave3GovExtractOpenGovHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	rawTitle := wave3GovCleanText(extractTitleLinearQuick(rawHTML))
	if wave3GovIsNegativeTitle(rawTitle) {
		return nil
	}

	var entityName, fiscalYear, desc string
	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)

	hasGonAssign := strings.Contains(rawHTML, "window.gon =") || strings.Contains(rawHTML, "window.gon=")
	hasOpenGovMarkers := hasGonAssign ||
		strings.Contains(rawHTML, "window.__data") ||
		strings.Contains(rawHTML, "__OG_ZEUS_GLOBAL_VARS") ||
		strings.Contains(rawHTML, "reporting-classic-app")
	if hasOpenGovMarkers {
		var gon map[string]any
		if strings.Contains(rawHTML, "window.gon =") {
			gon = wave3GovExtractBalancedJSONAfterNeedle(rawHTML, "window.gon =", 262144)
		}
		if gon == nil && strings.Contains(rawHTML, "window.gon=") {
			gon = wave3GovExtractBalancedJSONAfterNeedle(rawHTML, "window.gon=", 262144)
		}
		if gon == nil && strings.Contains(rawHTML, "window.__data =") {
			gon = wave3GovExtractBalancedJSONAfterNeedle(rawHTML, "window.__data =", 262144)
		}
		if gon == nil && strings.Contains(rawHTML, "window.__data=") {
			gon = wave3GovExtractBalancedJSONAfterNeedle(rawHTML, "window.__data=", 262144)
		}
		if gon != nil {
			entityName = wave3GovFirstNonEmpty(
				wave3GovPlain(getByDotPath(gon, "entity.name"), 180),
				wave3GovPlain(getByDotPath(gon, "site.name"), 180),
				wave3GovPlain(gon["entityName"], 180),
			)
			fiscalYear = wave3GovPlain(gon["currentFiscalYear"], 24)
			if views := wave3GovSlice(gon["views"]); len(views) > 0 {
				for _, v := range views {
					vm := wave3GovMap(v)
					if vm == nil {
						continue
					}
					vt := wave3GovFirstNonEmpty(wave3GovPlain(vm["title"], 180), wave3GovPlain(vm["name"], 180))
					if vt != "" {
						recs = append(recs, map[string]any{
							"source": "opengov-portals",
							"title":  vt,
							"id":     wave3GovPlain(vm["id"], 64),
						})
					}
				}
			}
		}
		if zeus := wave3GovExtractBalancedJSONAfterNeedle(rawHTML, "window.__OG_ZEUS_GLOBAL_VARS", 131072); zeus != nil {
			entityName = wave3GovFirstNonEmpty(entityName, wave3GovPlain(zeus["entityName"], 180), wave3GovPlain(zeus["title"], 180))
		}
	}

	h1 := wave3GovExtractH1(rawHTML)
	if h1 != "" && wave3GovIsNegativeTitle(h1) {
		return nil
	}
	ogTitle := wave3GovExtractMeta(rawHTML, "og:title")
	desc = wave3GovExtractMeta(rawHTML, "description")
	if wave3GovIsNegativeTitle(ogTitle) || wave3GovIsNegativeTitle(desc) {
		return nil
	}
	title := wave3GovFirstNonEmpty(entityName, h1, ogTitle, rawTitle)
	if title == "" && (hasOpenGovMarkers || strings.Contains(strings.ToLower(baseURL), "opengov.com")) {
		if descTitle := wave3GovPlain(desc, 140); descTitle != "" && !wave3GovIsGenericTitle(descTitle) {
			title = descTitle
		} else if host := wave3GovHostFromURL(baseURL); host != "" {
			title = "OpenGov Transparency — " + host
		}
	}
	if title == "" || wave3GovIsNegativeTitle(title) || wave3GovIsGenericTitle(title) {
		return nil
	}

	for _, lk := range wave3GovExtractLinks(rawHTML, baseURL, 25) {
		if strings.Contains(strings.ToLower(lk.URL), "opengov.com") {
			wave3GovAddLink(&links, seen, lk.URL, baseURL)
		}
	}

	bodyMD := wave3GovFragToMD(wave3GovFirstNonEmpty(wave3GovExtractByID(rawHTML, "main", "main"), wave3GovExtractByID(rawHTML, "div", "App")), baseURL)
	hasTransparencySignal := hasOpenGovMarkers && (desc != "" || len(links) > 0 || strings.Contains(strings.ToLower(baseURL), "/transparency"))
	if len(recs) == 0 && entityName == "" && len(strings.Fields(bodyMD)) < 15 && !hasTransparencySignal {
		return nil
	}
	if len(recs) == 0 {
		rec := map[string]any{
			"source": "opengov-portals",
			"title":  title,
			"url":    baseURL,
		}
		if desc != "" {
			rec["description"] = desc
		}
		recs = append(recs, rec)
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Platform**: OpenGov Portal\n")
	if fiscalYear != "" {
		md.WriteString("- **Fiscal Year**: ")
		md.WriteString(fiscalYear)
		md.WriteByte('\n')
	}
	if desc != "" {
		md.WriteString("- **Description**: ")
		md.WriteString(desc)
		md.WriteByte('\n')
	}
	if bodyMD != "" {
		md.WriteByte('\n')
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       total,
		Returned:    ret,
		Truncated:   trunc,
	}
}

// ── #212 Public Bid Portals (`public_bid_html`) ──────────────────────────────────────────────────

func wave3GovExtractPublicBidHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	platform := "bidnet"
	if strings.Contains(probeLower, "bonfirehub") || strings.Contains(urlLower, "bonfirehub.com") {
		platform = "bonfire"
	} else if strings.Contains(probeLower, "bidsync") || strings.Contains(probeLower, "periscope") || strings.Contains(urlLower, "bidsync.com") {
		platform = "periscope"
	}

	// Strip header/nav (including BidNet's header .loginWindow password dropdown!) before checking bid content.
	mainSource := wave3GovStripHeaderChrome(rawHTML)
	mainLower := asciiLowerExtractString(mainSource)

	// Extract BidNet .mets-field pairs (using balanced div scanner because mets-field contains nested label/body divs)
	type kvPair struct{ K, V string }
	var fields []kvPair
	pos := 0
	for i := 0; i < 60 && pos < len(mainSource); i++ {
		open, ok := findOpenTagLinearDeclHTML(mainSource, "div", func(attrStr string) bool {
			c, okC := getAttrValueLinearDeclHTML(attrStr, "class")
			if !okC {
				return false
			}
			lc := strings.ToLower(c)
			return strings.Contains(lc, "mets-field") && !strings.Contains(lc, "mets-field-body") && !strings.Contains(lc, "mets-field-label")
		}, pos)
		if !ok {
			break
		}
		chunk, okDiv := extractBalancedDivAtDeclHTML(mainSource, open.index)
		if !okDiv {
			pos = open.openEnd
			continue
		}
		pos = open.openEnd + len(chunk)
		lbl := wave3GovCleanText(wave3GovExtractByClassSub(chunk, "div", "mets-field-label"))
		if lbl == "" {
			lbl = wave3GovCleanText(wave3GovExtractByClassSub(chunk, "span", "mets-field-label"))
		}
		val := wave3GovCleanText(wave3GovExtractByClassSub(chunk, "div", "mets-field-body"))
		if val == "" {
			val = wave3GovCleanText(wave3GovExtractByClassSub(chunk, "span", "mets-field-body"))
		}
		if lbl != "" && val != "" {
			fields = append(fields, kvPair{K: strings.TrimSuffix(lbl, ":"), V: val})
		}
	}

	var orgName string
	for _, obj := range extractJSONLDObjectsDeclHTML(rawHTML, 20) {
		if wave3GovHasType(obj, "Organization", "GovernmentOrganization") {
			orgName = wave3GovNameField(obj["name"])
			break
		}
	}

	h1 := wave3GovExtractH1(mainSource)
	if h1 == "" {
		h1 = wave3GovExtractH1(rawHTML)
	}
	title := wave3GovFirstNonEmpty(h1, wave3GovExtractMeta(rawHTML, "og:title"), wave3GovCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || wave3GovIsNegativeTitle(title) || wave3GovIsGenericTitle(title) {
		return nil
	}

	// Collect solicitation links
	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)
	for _, lk := range wave3GovExtractLinks(mainSource, baseURL, 40) {
		lowU := strings.ToLower(lk.URL)
		if strings.Contains(lowU, "/solicitations/") ||
			strings.Contains(lowU, "/portal/opportunities/") ||
			strings.Contains(lowU, "biddetail") {
			wave3GovAddLink(&links, seen, lk.URL, baseURL)
			recs = append(recs, map[string]any{
				"source":   "public-bid-portals",
				"platform": platform,
				"title":    lk.Text,
				"url":      lk.URL,
			})
		}
	}

	hasBidData := len(fields) > 0 || len(recs) > 0
	if !hasBidData {
		// Genuinely login-gated detail/download pages without bid metadata -> return nil so ClassifyContentState emits login_wall!
		if strings.Contains(mainLower, `type="password"`) ||
			strings.Contains(mainLower, `type='password'`) ||
			strings.Contains(mainLower, "register to download") ||
			strings.Contains(mainLower, "must be logged in") ||
			strings.Contains(mainLower, "sign in to view") ||
			strings.Contains(mainLower, "log in to view") {
			return nil
		}
		bodyMD := wave3GovFragToMD(mainSource, baseURL)
		if len(strings.Fields(bodyMD)) < 25 {
			return nil
		}
	}

	if len(recs) == 0 {
		rec := map[string]any{
			"source":   "public-bid-portals",
			"platform": platform,
			"title":    title,
			"url":      baseURL,
		}
		if orgName != "" {
			rec["agency"] = orgName
		}
		for _, f := range fields {
			lk := strings.ToLower(f.K)
			switch {
			case strings.Contains(lk, "closing") || strings.Contains(lk, "due"):
				rec["closingDate"] = f.V
			case strings.Contains(lk, "reference") || strings.Contains(lk, "solicitation") || strings.Contains(lk, "bid number"):
				rec["solicitationId"] = f.V
			case strings.Contains(lk, "location") || strings.Contains(lk, "state"):
				rec["location"] = f.V
			}
		}
		recs = append(recs, rec)
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Platform**: ")
	md.WriteString(platform)
	md.WriteByte('\n')
	if orgName != "" {
		md.WriteString("- **Agency**: ")
		md.WriteString(orgName)
		md.WriteByte('\n')
	}
	for _, f := range fields {
		md.WriteString("- **")
		md.WriteString(f.K)
		md.WriteString("**: ")
		md.WriteString(f.V)
		md.WriteByte('\n')
	}
	if desc := wave3GovExtractMeta(rawHTML, "description"); desc != "" {
		md.WriteString("\n## Solicitation Summary\n\n")
		md.WriteString(desc)
		md.WriteByte('\n')
	}
	if mainFrag, okM := findElementInnerLinearDeclHTML(mainSource, "main", nil, 0); okM {
		if mainMD := wave3GovFragToMD(mainFrag, baseURL); mainMD != "" && len(strings.Fields(mainMD)) >= 10 {
			md.WriteString("\n## Details\n\n")
			md.WriteString(mainMD)
			md.WriteByte('\n')
		}
	}
	if len(recs) > 1 {
		md.WriteString("\n## Open Solicitations\n\n| Solicitation | URL |\n|---|---|\n")
		cappedTmp, _, _, _ := wave3GovCapRecords(recs, len(recs))
		for _, r := range cappedTmp {
			md.WriteString("| ")
			md.WriteString(wave3GovMDCell(wave3GovStringVal(r["title"])))
			md.WriteString(" | ")
			md.WriteString(wave3GovMDCell(wave3GovStringVal(r["url"])))
			md.WriteString(" |\n")
		}
	}

	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3GovExtractMeta(rawHTML, "description"),
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       total,
		Returned:    ret,
		Truncated:   trunc,
	}
}

// ── #213 ArcGIS Hub (`arcgis_hub_json` & `arcgis_hub_html`) ────────────────────────────────────

func wave3GovFormatArcGISHubJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave3GovMap(parsed)
	if obj == nil || wave3GovIsGenericJSONError(obj) {
		return nil, false
	}

	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)
	totalCount := 0

	// 1. OGC Search GeoJSON FeatureCollection (/api/search/v1/collections/all/items)
	if features := wave3GovSlice(obj["features"]); features != nil {
		if len(features) == 0 {
			return nil, false
		}
		if nm, okN := wave3GovFloatVal(obj["numberMatched"]); okN && int(nm) > len(features) {
			totalCount = int(nm)
		} else {
			totalCount = len(features)
		}
		for _, el := range features {
			fm := wave3GovMap(el)
			if fm == nil {
				continue
			}
			props := wave3GovMap(fm["properties"])
			if props == nil {
				continue
			}
			title := wave3GovPlain(props["title"], 220)
			if title == "" {
				continue
			}
			id := wave3GovFirstNonEmpty(wave3GovPlain(fm["id"], 96), wave3GovPlain(props["id"], 96))
			owner := wave3GovFirstNonEmpty(wave3GovPlain(props["owner"], 120), wave3GovPlain(props["orgName"], 120))
			mod := wave3GovPlain(props["modified"], 48)
			desc := wave3GovPlain(props["description"], 260)
			itemURL := SanitizeSchemaHTTPSURL(wave3GovStringVal(props["url"]), origURL)
			if itemURL == "" {
				if lks := wave3GovSlice(fm["links"]); lks != nil {
					for _, lkEl := range lks {
						if lm := wave3GovMap(lkEl); lm != nil && wave3GovStringVal(lm["rel"]) == "self" {
							itemURL = SanitizeSchemaHTTPSURL(wave3GovStringVal(lm["href"]), origURL)
							break
						}
					}
				}
			}
			if itemURL != "" {
				wave3GovAddLink(&links, seen, itemURL, origURL)
			}
			rec := map[string]any{
				"source": "arcgis-hub",
				"title":  title,
			}
			if id != "" {
				rec["id"] = id
			}
			if owner != "" {
				rec["owner"] = owner
			}
			if mod != "" {
				rec["modified"] = mod
			}
			if desc != "" {
				rec["description"] = desc
			}
			if itemURL != "" {
				rec["url"] = itemURL
			}
			recs = append(recs, rec)
		}
	} else if dataRaw, exists := obj["data"]; exists {
		// 2. JSON:API /api/v3/datasets
		var items []any
		if arr := wave3GovSlice(dataRaw); arr != nil {
			items = arr
		} else if single := wave3GovMap(dataRaw); single != nil {
			items = []any{single}
		}
		if len(items) == 0 {
			return nil, false
		}
		totalCount = len(items)
		if meta := wave3GovMap(obj["meta"]); meta != nil {
			if st := wave3GovMap(meta["stats"]); st != nil {
				if tc, okT := wave3GovFloatVal(st["totalCount"]); okT && int(tc) > totalCount {
					totalCount = int(tc)
				}
			}
		}
		for _, el := range items {
			dm := wave3GovMap(el)
			if dm == nil {
				continue
			}
			attrs := wave3GovMap(dm["attributes"])
			if attrs == nil {
				attrs = dm
			}
			title := wave3GovFirstNonEmpty(wave3GovPlain(attrs["name"], 220), wave3GovPlain(attrs["title"], 220))
			if title == "" {
				continue
			}
			id := wave3GovPlain(dm["id"], 96)
			owner := wave3GovFirstNonEmpty(wave3GovPlain(attrs["owner"], 120), wave3GovPlain(attrs["orgName"], 120))
			mod := wave3GovPlain(attrs["modified"], 48)
			desc := wave3GovPlain(attrs["description"], 260)
			u := SanitizeSchemaHTTPSURL(wave3GovStringVal(attrs["url"]), origURL)
			if u != "" {
				wave3GovAddLink(&links, seen, u, origURL)
			}
			rec := map[string]any{
				"source": "arcgis-hub",
				"title":  title,
			}
			if id != "" {
				rec["id"] = id
			}
			if owner != "" {
				rec["owner"] = owner
			}
			if mod != "" {
				rec["modified"] = mod
			}
			if desc != "" {
				rec["description"] = desc
			}
			if u != "" {
				rec["url"] = u
			}
			recs = append(recs, rec)
		}
	}

	if len(recs) == 0 {
		return nil, false
	}

	host := wave3GovHostFromURL(origURL)
	docTitle := "ArcGIS Hub Datasets"
	if host != "" {
		docTitle = "ArcGIS Hub Datasets (" + host + ")"
	}
	if len(recs) == 1 {
		docTitle = wave3GovStringVal(recs[0]["title"])
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(docTitle)
	md.WriteString("\n\n| Dataset | Owner | Modified |\n|---|---|---|\n")
	capped, total, ret, trunc := wave3GovCapRecords(recs, totalCount)
	for _, r := range capped {
		md.WriteString("| ")
		md.WriteString(wave3GovMDCell(wave3GovStringVal(r["title"])))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["owner"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["modified"]), "-")))
		md.WriteString(" |\n")
	}

	return &DeclarativeFormattedDoc{
		Title:     docTitle,
		Markdown:  md.String(),
		Links:     links,
		Records:   capped,
		Total:     total,
		Returned:  ret,
		Truncated: trunc,
	}, true
}

func wave3GovExtractArcGISHubHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	// Reject thin custom-domain ArcGIS Hub SPA roots (<title>ArcGIS Hub</title> without dataset JSON-LD or content)
	var dsObj map[string]any
	for _, obj := range extractJSONLDObjectsDeclHTML(rawHTML, 20) {
		if wave3GovHasType(obj, "Dataset", "DataCatalog") {
			dsObj = obj
			break
		}
	}
	h1 := wave3GovExtractH1(rawHTML)
	title := wave3GovFirstNonEmpty(
		wave3GovPlain(dsObj["name"], 220),
		h1,
		wave3GovExtractMeta(rawHTML, "og:title"),
		wave3GovCleanText(extractTitleLinearQuick(rawHTML)),
	)
	if title == "" || wave3GovIsNegativeTitle(title) || wave3GovIsGenericTitle(title) {
		return nil
	}
	desc := wave3GovFirstNonEmpty(wave3GovPlain(dsObj["description"], 300), wave3GovExtractMeta(rawHTML, "description"))
	bodyMD := wave3GovFragToMD(wave3GovExtractByID(rawHTML, "main", "main"), baseURL)
	if dsObj == nil && len(strings.Fields(bodyMD)) < 15 {
		return nil
	}
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Platform**: ArcGIS Hub\n")
	if desc != "" {
		md.WriteString("\n## Description\n\n")
		md.WriteString(desc)
		md.WriteByte('\n')
	}
	if bodyMD != "" {
		md.WriteByte('\n')
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md.String(),
		Records: []map[string]any{{
			"source": "arcgis-hub",
			"title":  title,
			"url":    baseURL,
		}},
		Total:    wave3GovIntPtr(1),
		Returned: wave3GovIntPtr(1),
	}
}

// ── #216 Junar & Tyler Data & Insights (`junar_tyler_json` & `junar_tyler_html`) ─────────────────

func wave3GovFormatJunarTylerJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave3GovMap(parsed)
	if obj == nil || wave3GovIsGenericJSONError(obj) {
		return nil, false
	}

	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)
	totalCount := 0

	// 1. Tyler Data & Insights /api/catalog/v1
	if results := wave3GovSlice(obj["results"]); results != nil {
		if len(results) == 0 {
			return nil, false
		}
		totalCount = len(results)
		if rs, okR := wave3GovFloatVal(obj["resultSetSize"]); okR && int(rs) > totalCount {
			totalCount = int(rs)
		}
		for _, el := range results {
			rm := wave3GovMap(el)
			if rm == nil {
				continue
			}
			res := wave3GovMap(rm["resource"])
			if res == nil {
				res = rm
			}
			name := wave3GovPlain(res["name"], 220)
			if name == "" {
				continue
			}
			id := wave3GovPlain(res["id"], 64)
			typ := wave3GovPlain(res["type"], 48)
			perm := SanitizeSchemaHTTPSURL(wave3GovStringVal(rm["permalink"]), origURL)
			if perm != "" {
				wave3GovAddLink(&links, seen, perm, origURL)
			}
			rec := map[string]any{
				"source": "junar-tyler-data",
				"title":  name,
			}
			if id != "" {
				rec["id"] = id
			}
			if typ != "" {
				rec["type"] = typ
			}
			if perm != "" {
				rec["url"] = perm
			}
			recs = append(recs, rec)
		}
	} else if obj["guid"] != nil || obj["title"] != nil {
		// 2. Junar /api/v2/datastreams/<guid>
		title := wave3GovFirstNonEmpty(wave3GovPlain(obj["title"], 220), wave3GovPlain(obj["guid"], 80))
		if title == "" {
			return nil, false
		}
		rec := map[string]any{
			"source": "junar-tyler-data",
			"title":  title,
			"id":     wave3GovPlain(obj["guid"], 80),
			"url":    origURL,
		}
		if desc := wave3GovPlain(obj["description"], 300); desc != "" {
			rec["description"] = desc
		}
		recs = append(recs, rec)
		totalCount = 1
	}

	if len(recs) == 0 {
		return nil, false
	}

	docTitle := "Open Data Catalog (" + wave3GovFirstNonEmpty(wave3GovHostFromURL(origURL), "portal") + ")"
	if len(recs) == 1 {
		docTitle = wave3GovStringVal(recs[0]["title"])
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(docTitle)
	md.WriteString("\n\n| Dataset | ID | Type |\n|---|---|---|\n")
	capped, total, ret, trunc := wave3GovCapRecords(recs, totalCount)
	for _, r := range capped {
		md.WriteString("| ")
		md.WriteString(wave3GovMDCell(wave3GovStringVal(r["title"])))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["id"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["type"]), "datastream")))
		md.WriteString(" |\n")
	}

	return &DeclarativeFormattedDoc{
		Title:     docTitle,
		Markdown:  md.String(),
		Links:     links,
		Records:   capped,
		Total:     total,
		Returned:  ret,
		Truncated: trunc,
	}, true
}

func wave3GovExtractJunarTylerHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	h1 := wave3GovExtractH1(rawHTML)
	title := wave3GovFirstNonEmpty(h1, wave3GovExtractMeta(rawHTML, "og:title"), wave3GovCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || wave3GovIsNegativeTitle(title) || wave3GovIsGenericTitle(title) {
		return nil
	}

	dsFrag := wave3GovFirstNonEmpty(
		wave3GovExtractByClassSub(rawHTML, "div", "dataStreamBox"),
		wave3GovExtractByClassSub(rawHTML, "div", "datastream"),
		wave3GovExtractByID(rawHTML, "main", "main"),
	)
	bodyMD := wave3GovFragToMD(dsFrag, baseURL)

	var links []string
	seen := make(map[string]bool)
	var recs []map[string]any
	for _, lk := range wave3GovExtractLinks(wave3GovFirstNonEmpty(dsFrag, rawHTML), baseURL, 35) {
		lowU := strings.ToLower(lk.URL)
		if strings.Contains(lowU, "/dataviews/") || strings.Contains(lowU, "/datastreams/") || strings.HasSuffix(lowU, ".csv") {
			wave3GovAddLink(&links, seen, lk.URL, baseURL)
			recs = append(recs, map[string]any{
				"source": "junar-tyler-data",
				"title":  lk.Text,
				"url":    lk.URL,
			})
		}
	}
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 10 && !strings.Contains(probeLower, "datatable") {
		return nil
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{
			"source": "junar-tyler-data",
			"title":  title,
			"url":    baseURL,
		})
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Platform**: Junar / Tyler Open Data\n")
	if bodyMD != "" {
		md.WriteByte('\n')
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3GovExtractMeta(rawHTML, "description"),
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       total,
		Returned:    ret,
		Truncated:   trunc,
	}
}
