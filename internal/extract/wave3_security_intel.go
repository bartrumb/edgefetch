package extract

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"io"
	"math"
	"net/url"
	"strconv"
	"strings"
)

const (
	wave3SecMaxHTMLBytes   = 2 * 1024 * 1024
	wave3SecBGPHEMaxBytes  = 1 * 1024 * 1024
	wave3SecMaxJSONBytes   = 4 * 1024 * 1024
	wave3SecMaxTextBytes   = 4 * 1024 * 1024
	wave3SecMaxRecords     = 25
	wave3SecMaxSnippetByte = 2400
)

var (
	wave3SecRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|406|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|403\s+forbidden|forbidden|403\s+error|bad\s+gateway|502\s+bad\s+gateway)(?:\b|$)`)
	wave3SecRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3SecRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:400|401|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:400|401|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:400|401|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3SecRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|crt\.sh|bgp\.he\.net|cve\s+record)$`)
	wave3SecRxHTMLTag       = newLazyRegexp(`<[^>]+>`)
	wave3SecRxSpaceCollapse = newLazyRegexp(`[ \t\r\n]+`)
	wave3SecRxCVE           = newLazyRegexp(`(?i)\bCVE-\d{4}-\d{4,7}\b`)
	wave3SecRxEDBID         = newLazyRegexp(`(?i)(?:/exploits/|EDB-ID\s*:?\s*)(\d{1,8})`)
	wave3SecRxASN           = newLazyRegexp(`(?i)\bAS\d{1,10}\b`)
	wave3SecRxISODate       = newLazyRegexp(`\b(\d{4}-\d{2}-\d{2}(?:T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2}))?)\b`)
	wave3SecRxCSAFURL       = newLazyRegexp(`https://(?:github\.com|raw\.githubusercontent\.com)/cisagov/CSAF/[^\s"'<>]+?\.json`)
	wave3SecRxPreCode       = newLazyRegexp(`(?is)<pre\b[^>]*>(.*?)</pre>|<code\b[^>]*>(.*?)</code>`)
)

// registerBuiltinHTMLModesWave3SecurityIntel registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3SecurityIntel() {
	registerWave3SecurityIntelHTMLModes()
}

// RegisterWave3SecurityIntelHTMLModes registers all Category M HTML modes via RegisterExternalHTMLModeLazy.
func RegisterWave3SecurityIntelHTMLModes() {
	registerWave3SecurityIntelHTMLModes()
}

func registerWave3SecurityIntelHTMLModes() {
	for _, mode := range []string{
		"cisa_kev_html",
		"mitre_attack_html",
		"mitre_cwe_capec_html",
		"cve_org_html",
		"cisa_advisories_html",
		"exploit_db_html",
		"cert_transparency_html",
		"bgp_he_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3SecurityIntelRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3SecurityIntelHTMLMode reports whether mode is one of the Category M HTML extractors.
func IsWave3SecurityIntelHTMLMode(mode string) bool {
	switch mode {
	case "cisa_kev_html",
		"mitre_attack_html",
		"mitre_cwe_capec_html",
		"cve_org_html",
		"cisa_advisories_html",
		"exploit_db_html",
		"cert_transparency_html",
		"bgp_he_html":
		return true
	default:
		return false
	}
}

func isWave3SecurityIntelJSONMode(mode string) bool {
	return IsWave3SecurityIntelJSONMode(mode)
}

// IsWave3SecurityIntelJSONMode reports whether mode is one of the Category M JSON formatters (#315-#326).
func IsWave3SecurityIntelJSONMode(mode string) bool {
	switch mode {
	case "cisa_kev_json",
		"first_epss_json",
		"mitre_attack_index_json",
		"mitre_cwe_json",
		"cve_org_json",
		"vendor_csaf_json",
		"cert_transparency_json",
		"rdap_bootstrap_json",
		"rdap_json",
		"bgp_asn_ripe_json":
		return true
	default:
		return false
	}
}

func isWave3SecurityIntelTextMode(mode string) bool {
	return IsWave3SecurityIntelTextMode(mode)
}

// IsWave3SecurityIntelTextMode reports whether mode is one of the Category M text/CSV/STIX/RSS formatters.
func IsWave3SecurityIntelTextMode(mode string) bool {
	switch mode {
	case "cisa_kev_csv",
		"mitre_attack_stix_bundle",
		"cisa_advisories_rss",
		"security_txt_text",
		"exploit_db_csv",
		"exploit_db_rss":
		return true
	default:
		return false
	}
}

func wave3SecDefaultExtractorID(mode string) string {
	switch mode {
	case "cisa_kev_html", "cisa_kev_json", "cisa_kev_csv":
		return "cisa-kev"
	case "first_epss_json":
		return "first-epss"
	case "mitre_attack_html", "mitre_attack_index_json", "mitre_attack_stix_bundle":
		return "mitre-attack"
	case "mitre_cwe_capec_html", "mitre_cwe_json":
		return "mitre-cwe-capec"
	case "cve_org_html", "cve_org_json":
		return "cve-org"
	case "cisa_advisories_html", "cisa_advisories_rss":
		return "cisa-advisories-ics"
	case "vendor_csaf_json":
		return "vendor-csaf"
	case "security_txt_text":
		return "security-txt"
	case "exploit_db_html", "exploit_db_csv", "exploit_db_rss":
		return "exploit-db"
	case "cert_transparency_html", "cert_transparency_json":
		return "certificate-transparency"
	case "rdap_bootstrap_json", "rdap_json":
		return "rdap"
	case "bgp_he_html", "bgp_asn_ripe_json":
		return "bgp-asn"
	default:
		return ""
	}
}

// Wave3SecurityIntelRunHTML executes a Category M HTML extractor and returns DeclarativePostFetchResult.
func Wave3SecurityIntelRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3SecurityIntelHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if mode == "bgp_he_html" {
		if len(rawHTML) > wave3SecBGPHEMaxBytes {
			rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3SecBGPHEMaxBytes)
		}
	} else if len(rawHTML) > wave3SecMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3SecMaxHTMLBytes)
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
	if !wave3SecMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if wave3SecHasCommonNegativeShell(rawHTML, probeLower, urlLower) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3SecDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "cisa_kev_html":
		res = wave3SecExtractCISAKEVHTML(rawHTML, baseURL, extractorID)
	case "mitre_attack_html":
		res = wave3SecExtractMitreAttackHTML(rawHTML, baseURL, extractorID)
	case "mitre_cwe_capec_html":
		res = wave3SecExtractMitreCWECAPECHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	case "cve_org_html":
		res = wave3SecExtractCVEOrgHTML(rawHTML, probeLower, baseURL, extractorID)
	case "cisa_advisories_html":
		res = wave3SecExtractCISAAdvisoriesHTML(rawHTML, baseURL, extractorID)
	case "exploit_db_html":
		res = wave3SecExtractExploitDBHTML(rawHTML, probeLower, baseURL, extractorID)
	case "cert_transparency_html":
		res = wave3SecExtractCertTransparencyHTML(rawHTML, baseURL, extractorID)
	case "bgp_he_html":
		res = wave3SecExtractBGPHEHTML(rawHTML, probeLower, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3SecFinalizePostFetch(res)
}

// RunWave3SecurityIntelHTMLMode executes a Category M HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3SecurityIntelHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3SecurityIntelRunHTML(mode, rawHTML, baseURL, wave3SecDefaultExtractorID(mode))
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

func formatWave3SecurityIntelJSON(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return FormatWave3SecurityIntelJSONDoc(mode, raw, params, origURL)
}

// FormatWave3SecurityIntelJSONDoc formats a Category M JSON payload into DeclarativeFormattedDoc.
func FormatWave3SecurityIntelJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3SecurityIntelJSONMode(mode) || len(raw) == 0 || len(raw) > wave3SecMaxJSONBytes {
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
	case "cisa_kev_json":
		doc, handled = wave3SecFormatCISAKEVJSON(parsed, origURL)
	case "first_epss_json":
		doc, handled = wave3SecFormatFirstEPSSJSON(parsed, origURL)
	case "mitre_attack_index_json":
		doc, handled = wave3SecFormatMitreAttackIndexJSON(parsed, origURL)
	case "mitre_cwe_json":
		doc, handled = wave3SecFormatMitreCWEJSON(parsed, origURL)
	case "cve_org_json":
		doc, handled = wave3SecFormatCVEOrgJSON(parsed, origURL)
	case "vendor_csaf_json":
		doc, handled = wave3SecFormatVendorCSAFJSON(parsed, origURL)
	case "cert_transparency_json":
		doc, handled = wave3SecFormatCertTransparencyJSON(parsed, origURL)
	case "rdap_bootstrap_json":
		doc, handled = wave3SecFormatRDAPBootstrapJSON(parsed, origURL)
	case "rdap_json":
		doc, handled = wave3SecFormatRDAPJSON(parsed, origURL)
	case "bgp_asn_ripe_json":
		doc, handled = wave3SecFormatBGPASNRipeJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3SecFinalizeDoc(doc), true
}

// FormatWave3SecurityIntelJSONMode formats a Category M JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3SecurityIntelJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3SecurityIntelJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func formatWave3SecurityIntelText(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return FormatWave3SecurityIntelTextDoc(mode, rawBody, params, origURL)
}

// FormatWave3SecurityIntelTextDoc formats a Category M text/CSV/STIX/RSS payload into DeclarativeFormattedDoc.
func FormatWave3SecurityIntelTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3SecurityIntelTextMode(mode) || len(rawBody) == 0 {
		return nil, false
	}
	if len(rawBody) > wave3SecMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, wave3SecMaxTextBytes)
	}
	rawBody = strings.TrimPrefix(rawBody, "\xEF\xBB\xBF")

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "cisa_kev_csv":
		doc, handled = wave3SecFormatCISAKEVCSV(rawBody, origURL)
	case "mitre_attack_stix_bundle":
		doc, handled = wave3SecFormatMitreAttackSTIXBundle(rawBody, origURL)
	case "cisa_advisories_rss":
		doc, handled = wave3SecFormatRSS(rawBody, origURL, "CISA Cybersecurity Advisories", true)
	case "security_txt_text":
		doc, handled = wave3SecFormatSecurityTxt(rawBody, origURL)
	case "exploit_db_csv":
		doc, handled = wave3SecFormatExploitDBCSV(rawBody, origURL)
	case "exploit_db_rss":
		doc, handled = wave3SecFormatRSS(rawBody, origURL, "Exploit-DB Recent Exploits", false)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3SecFinalizeDoc(doc), true
}

// FormatWave3SecurityIntelTextMode formats a Category M text payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3SecurityIntelTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3SecurityIntelTextDoc(mode, rawBody, params, origURL)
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

func wave3SecMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "cisa_kev_html":
		return strings.Contains(urlLower, "known-exploited-vulnerabilities-catalog") ||
			strings.Contains(probeLower, "known exploited vulnerabilities") ||
			strings.Contains(probeLower, "known_exploited_vulnerabilities")
	case "mitre_attack_html":
		return strings.Contains(urlLower, "attack.mitre.org") ||
			strings.Contains(probeLower, "attack.mitre.org") ||
			strings.Contains(probeLower, "card-data") ||
			strings.Contains(probeLower, "description-body") ||
			strings.Contains(probeLower, "mitre att&ck")
	case "mitre_cwe_capec_html":
		return strings.Contains(urlLower, "cwe.mitre.org") ||
			strings.Contains(urlLower, "capec.mitre.org") ||
			strings.Contains(probeLower, "cwe-") ||
			strings.Contains(probeLower, "capec-")
	case "cve_org_html":
		return strings.Contains(urlLower, "cve.org") ||
			strings.Contains(probeLower, "cve-") ||
			strings.Contains(probeLower, "common vulnerabilities and exposures")
	case "cisa_advisories_html":
		return strings.Contains(urlLower, "cisa.gov") ||
			strings.Contains(probeLower, "cisa.gov") ||
			strings.Contains(probeLower, "l-page__main") ||
			strings.Contains(probeLower, "icsa-") ||
			strings.Contains(probeLower, "icsma-")
	case "exploit_db_html":
		return strings.Contains(urlLower, "exploit-db.com") ||
			strings.Contains(probeLower, "exploit-db") ||
			strings.Contains(probeLower, "exploit database") ||
			strings.Contains(probeLower, "edb-id")
	case "cert_transparency_html":
		return strings.Contains(urlLower, "crt.sh") ||
			strings.Contains(probeLower, "crt.sh") ||
			strings.Contains(probeLower, "certificate search") ||
			strings.Contains(probeLower, "logged at")
	case "bgp_he_html":
		return strings.Contains(urlLower, "bgp.he.net") ||
			strings.Contains(probeLower, "bgp.he.net") ||
			strings.Contains(probeLower, "asinfo") ||
			strings.Contains(probeLower, "hurricane electric")
	default:
		return false
	}
}

func wave3SecIsNegativeURL(urlLower string) bool {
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

func wave3SecIsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave3SecRxNotFoundTitle.MatchString(t) ||
		wave3SecRxMaintTitle.MatchString(t) ||
		wave3SecRxErrorTitle.MatchString(t)
}

func wave3SecIsGenericTitle(title string) bool {
	return wave3SecRxGenericTitle.MatchString(strings.TrimSpace(title))
}

func wave3SecHasCommonNegativeShell(rawHTML, probeLower, urlLower string) bool {
	if wave3SecIsNegativeURL(urlLower) {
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
		"vercel security checkpoint",
		"anubis_version",
		"anubis_challenge",
		"cae-xauth-err",
		"scheduled maintenance",
		"down for maintenance",
		"temporarily unavailable",
		"502 bad gateway",
	} {
		if strings.Contains(probeLower, marker) {
			return true
		}
	}
	title := extractTitleLinearQuick(rawHTML)
	if wave3SecIsNegativeTitle(title) {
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
	if (strings.Contains(rawLower, "<app-root></app-root>") || strings.Contains(rawLower, "<app-root>")) &&
		!hasRealBodyMarkers {
		return true
	}
	if wave3HasEmptyRootDivShell(rawHTML, probeLower, true) && !hasRealBodyMarkers {
		return true
	}
	return false
}

func wave3SecIsGenericJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	for _, k := range []string{"error", "errors", "error_message", "errorMessage", "error_description", "fault"} {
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
	for _, k := range []string{"errorCode", "error_code", "statusCode", "status_code", "status-code"} {
		if f, ok := wave3SecFloatVal(obj[k]); ok && f >= 400 {
			return true
		}
	}
	if st := strings.ToUpper(wave3SecPlain(obj["status"], 48)); st == "ERROR" || st == "NOT_FOUND" || st == "PERMISSION_DENIED" || st == "UNAUTHENTICATED" || st == "UNAUTHORIZED" {
		return true
	}
	if typ := strings.ToLower(wave3SecPlain(obj["type"], 32)); typ == "error" {
		return true
	}
	if msg := wave3SecPlain(obj["message"], 240); msg != "" && len(obj) <= 4 {
		lm := strings.ToLower(msg)
		if strings.Contains(lm, "not found") ||
			strings.Contains(lm, "invalid") ||
			strings.Contains(lm, "unauthorized") ||
			strings.Contains(lm, "forbidden") ||
			strings.Contains(lm, "rate limit") {
			return true
		}
	}
	return false
}

func wave3SecIntPtr(n int) *int    { return &n }
func wave3SecBoolPtr(b bool) *bool { return &b }

func wave3SecFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave3SecMaxRecords {
		if doc.Total == nil {
			doc.Total = wave3SecIntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave3SecMaxRecords]
		doc.Returned = wave3SecIntPtr(len(doc.Records))
		doc.Truncated = wave3SecBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return nil
}

func wave3SecFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3SecMaxRecords {
		if res.Total == nil {
			res.Total = wave3SecIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3SecMaxRecords]
		res.Returned = wave3SecIntPtr(len(res.Records))
		res.Truncated = wave3SecBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3SecCleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = wave3SecRxHTMLTag.ReplaceAllString(s, " ")
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
		if strings.IndexByte(s, '<') >= 0 {
			s = wave3SecRxHTMLTag.ReplaceAllString(s, " ")
		}
	}
	if !strings.ContainsAny(s, "\t\r\n") && !strings.Contains(s, "  ") {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(wave3SecRxSpaceCollapse.ReplaceAllString(s, " "))
}

func wave3SecStringVal(v any) string {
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

func wave3SecFloatVal(v any) (float64, bool) {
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

func wave3SecPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3SecStringVal(v), maxLen)
}

func wave3SecFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3SecNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 48)
	if s == "" {
		return ""
	}
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' {
		return s[:10]
	}
	if m := wave3SecRxISODate.FindStringSubmatch(s); len(m) >= 2 {
		return m[1][:10]
	}
	return s
}

func wave3SecAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3SecExtractTitle(doc *HTMLDoc, rawHTML string) string {
	if doc != nil {
		if h1 := SanitizeSchemaPlainField(wave3SecCleanText(doc.Text("h1")), 240); h1 != "" && !wave3SecIsGenericTitle(h1) {
			return h1
		}
	}
	if og := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 240); og != "" && !wave3SecIsGenericTitle(og) {
		return og
	}
	if t := SanitizeSchemaPlainField(extractTitleLinearQuick(rawHTML), 240); t != "" && !wave3SecIsGenericTitle(t) {
		return t
	}
	return ""
}

func wave3SecExtractMetaDesc(rawHTML string) string {
	return wave3SecFirstNonEmpty(
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:description"), 600),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 600),
	)
}

func wave3SecFragToMD(frag, baseURL string) string {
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

func wave3SecExtractCVEs(text string, max int) []string {
	if text == "" {
		return nil
	}
	matches := wave3SecRxCVE.FindAllString(text, max*3)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		up := strings.ToUpper(m)
		if !seen[up] {
			seen[up] = true
			out = append(out, up)
			if len(out) >= max {
				break
			}
		}
	}
	return out
}

func wave3SecExtractTableBlock(doc *HTMLDoc, selector string, maxRows int) (string, [][]string) {
	if doc == nil {
		return "", nil
	}
	rows := doc.TableRows(selector)
	if len(rows) < 2 || len(rows[0]) == 0 {
		return "", nil
	}
	cols := len(rows[0])
	if cols > 6 {
		cols = 6
	}
	hdr := make([]string, cols)
	for i := 0; i < cols; i++ {
		hdr[i] = SanitizeSchemaPlainField(rows[0][i], 80)
		if hdr[i] == "" {
			hdr[i] = fmt.Sprintf("Col %d", i+1)
		}
	}
	var dataRows [][]string
	for _, r := range rows[1:] {
		if len(dataRows) >= maxRows {
			break
		}
		out := make([]string, cols)
		nonEmpty := false
		for c := 0; c < cols; c++ {
			if c < len(r) {
				out[c] = SanitizeSchemaPlainField(r[c], 140)
			}
			if out[c] == "" {
				out[c] = "-"
			} else {
				nonEmpty = true
			}
		}
		if nonEmpty {
			dataRows = append(dataRows, out)
		}
	}
	if len(dataRows) == 0 {
		return "", nil
	}
	return formatDeclarativeGFMTable(hdr, dataRows), dataRows
}

// ── #315 CISA KEV (JSON / CSV / HTML) ────────────────────────────────────────────────────────────

func wave3SecCVEFilterParam(origURL string) string {
	u, err := url.Parse(origURL)
	if err != nil {
		return ""
	}
	for k, vals := range u.Query() {
		if strings.EqualFold(k, "cve") && len(vals) > 0 {
			cand := strings.ToUpper(strings.TrimSpace(vals[0]))
			if isValidCVEIDGo(cand) {
				return cand
			}
		}
	}
	return ""
}

func wave3SecFormatCISAKEVJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3SecIsGenericJSONError(obj) {
		return nil, false
	}
	vulns, okV := obj["vulnerabilities"].([]any)
	if !okV || len(vulns) == 0 {
		return nil, false
	}
	title := wave3SecFirstNonEmpty(wave3SecPlain(obj["title"], 180), "CISA Known Exploited Vulnerabilities (KEV) Catalog")
	ver := wave3SecPlain(obj["catalogVersion"], 48)
	released := wave3SecNormalizeDate(wave3SecStringVal(obj["dateReleased"]))
	filterCVE := wave3SecCVEFilterParam(origURL)

	totalCount := len(vulns)
	if c, okC := wave3SecFloatVal(obj["count"]); okC && int(c) > totalCount {
		totalCount = int(c)
	}

	var records []map[string]any
	var rows [][]string
	matchedTotal := 0
	for _, rawV := range vulns {
		vm, okM := rawV.(map[string]any)
		if !okM {
			continue
		}
		cveID := strings.ToUpper(wave3SecPlain(vm["cveID"], 32))
		if cveID == "" {
			continue
		}
		if filterCVE != "" && !strings.EqualFold(cveID, filterCVE) {
			continue
		}
		matchedTotal++
		if len(records) >= wave3SecMaxRecords {
			continue
		}
		vendor := wave3SecPlain(vm["vendorProject"], 80)
		product := wave3SecPlain(vm["product"], 80)
		vulnName := wave3SecPlain(vm["vulnerabilityName"], 160)
		dateAdded := wave3SecNormalizeDate(wave3SecStringVal(vm["dateAdded"]))
		dueDate := wave3SecNormalizeDate(wave3SecStringVal(vm["dueDate"]))
		ransomware := wave3SecPlain(vm["knownRansomwareCampaignUse"], 24)
		shortDesc := wave3SecPlain(vm["shortDescription"], 400)
		reqAction := wave3SecPlain(vm["requiredAction"], 300)

		rec := map[string]any{
			"cveID":         cveID,
			"vendorProject": vendor,
			"product":       product,
			"name":          vulnName,
			"dateAdded":     dateAdded,
			"dueDate":       dueDate,
		}
		if ransomware != "" {
			rec["knownRansomwareCampaignUse"] = ransomware
		}
		if shortDesc != "" {
			rec["shortDescription"] = shortDesc
		}
		if reqAction != "" {
			rec["requiredAction"] = reqAction
		}
		records = append(records, rec)
		rows = append(rows, []string{
			"`" + cveID + "`",
			wave3SecFirstNonEmpty(vendor, "-"),
			wave3SecFirstNonEmpty(product, "-"),
			wave3SecFirstNonEmpty(dateAdded, "-"),
			wave3SecFirstNonEmpty(dueDate, "-"),
			wave3SecFirstNonEmpty(ransomware, "-"),
		})
	}
	if len(records) == 0 {
		if filterCVE != "" {
			missTitle := fmt.Sprintf("CISA KEV — %s", filterCVE)
			var missMD strings.Builder
			missMD.WriteString("# " + escapeDeclMarkdownBrackets(missTitle) + "\n\n")
			if ver != "" {
				missMD.WriteString("- **Catalog Version**: `" + ver + "`\n")
			}
			if released != "" {
				missMD.WriteString("- **Date Released**: " + released + "\n")
			}
			missMD.WriteString(fmt.Sprintf("- **Total Catalog Entries**: %d\n", totalCount))
			missMD.WriteString("- **Returned**: 0\n\n")
			missMD.WriteString("No matching KEV entry found for " + filterCVE + ".")
			return &DeclarativeFormattedDoc{
				Title:         missTitle,
				PublishedTime: released,
				Markdown:      missMD.String(),
				Records:       []map[string]any{},
				Total:         wave3SecIntPtr(0),
				Returned:      wave3SecIntPtr(0),
				Truncated:     wave3SecBoolPtr(false),
			}, true
		}
		return nil, false
	}

	effectiveTotal := totalCount
	if filterCVE != "" {
		effectiveTotal = matchedTotal
		title = fmt.Sprintf("CISA KEV — %s", filterCVE)
	}

	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if ver != "" {
		md.WriteString("- **Catalog Version**: `" + ver + "`\n")
	}
	if released != "" {
		md.WriteString("- **Date Released**: " + released + "\n")
	}
	md.WriteString(fmt.Sprintf("- **Total Catalog Entries**: %d\n", effectiveTotal))
	md.WriteString(fmt.Sprintf("- **Returned**: %d\n\n", len(records)))
	md.WriteString("## Known Exploited Vulnerabilities\n\n")
	md.WriteString(formatDeclarativeGFMTable([]string{"CVE", "Vendor", "Product", "Date Added", "Due Date", "Ransomware"}, rows))

	trunc := effectiveTotal > len(records)
	nextCur := ""
	if trunc {
		nextCur = strconv.Itoa(len(records))
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: released,
		Markdown:      md.String(),
		Records:       records,
		Total:         wave3SecIntPtr(effectiveTotal),
		Returned:      wave3SecIntPtr(len(records)),
		Truncated:     wave3SecBoolPtr(trunc),
		NextCursor:    nextCur,
	}, true
}

func wave3SecFormatCISAKEVCSV(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	lines := strings.Split(rawBody, "\n")
	if len(lines) < 2 {
		return nil, false
	}
	hdrLine := strings.TrimSpace(lines[0])
	if !strings.Contains(strings.ToLower(hdrLine), "cveid") || !strings.Contains(strings.ToLower(hdrLine), "vendorproject") {
		return nil, false
	}
	r := csv.NewReader(strings.NewReader(rawBody))
	r.ReuseRecord = true
	headers, err := r.Read()
	if err != nil || len(headers) < 4 {
		return nil, false
	}
	colIdx := make(map[string]int, len(headers))
	for i, h := range headers {
		colIdx[strings.ToLower(strings.TrimSpace(h))] = i
	}
	getCol := func(rec []string, name string) string {
		idx, ok := colIdx[name]
		if !ok || idx >= len(rec) {
			return ""
		}
		return SanitizeSchemaPlainField(rec[idx], 240)
	}

	filterCVE := wave3SecCVEFilterParam(origURL)
	var records []map[string]any
	var rows [][]string
	totalMatched := 0
	catalogTotal := 0
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		cveID := strings.ToUpper(getCol(rec, "cveid"))
		if !isValidCVEIDGo(cveID) {
			continue
		}
		catalogTotal++
		if filterCVE != "" && !strings.EqualFold(cveID, filterCVE) {
			continue
		}
		totalMatched++
		if len(records) >= wave3SecMaxRecords {
			continue
		}
		vendor := getCol(rec, "vendorproject")
		product := getCol(rec, "product")
		dateAdded := wave3SecNormalizeDate(getCol(rec, "dateadded"))
		dueDate := wave3SecNormalizeDate(getCol(rec, "duedate"))
		ransomware := getCol(rec, "knownransomwarecampaignuse")
		records = append(records, map[string]any{
			"cveID":         cveID,
			"vendorProject": vendor,
			"product":       product,
			"name":          getCol(rec, "vulnerabilityname"),
			"dateAdded":     dateAdded,
			"dueDate":       dueDate,
		})
		rows = append(rows, []string{
			"`" + cveID + "`",
			wave3SecFirstNonEmpty(vendor, "-"),
			wave3SecFirstNonEmpty(product, "-"),
			wave3SecFirstNonEmpty(dateAdded, "-"),
			wave3SecFirstNonEmpty(dueDate, "-"),
			wave3SecFirstNonEmpty(ransomware, "-"),
		})
	}
	if len(records) == 0 {
		if filterCVE != "" && catalogTotal > 0 {
			missTitle := fmt.Sprintf("CISA KEV — %s", filterCVE)
			missMD := fmt.Sprintf("# %s\n\n- **Total Catalog Entries**: %d\n- **Returned**: 0\n\nNo matching KEV entry found for %s.",
				escapeDeclMarkdownBrackets(missTitle), catalogTotal, filterCVE)
			return &DeclarativeFormattedDoc{
				Title:     missTitle,
				Markdown:  missMD,
				Records:   []map[string]any{},
				Total:     wave3SecIntPtr(0),
				Returned:  wave3SecIntPtr(0),
				Truncated: wave3SecBoolPtr(false),
			}, true
		}
		return nil, false
	}
	title := "CISA Known Exploited Vulnerabilities (KEV) Catalog (CSV)"
	if filterCVE != "" {
		title = fmt.Sprintf("CISA KEV — %s", filterCVE)
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	md.WriteString(fmt.Sprintf("- **Total Matching Entries**: %d\n- **Returned**: %d\n\n", totalMatched, len(records)))
	md.WriteString(formatDeclarativeGFMTable([]string{"CVE", "Vendor", "Product", "Date Added", "Due Date", "Ransomware"}, rows))
	trunc := totalMatched > len(records)
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  md.String(),
		Records:   records,
		Total:     wave3SecIntPtr(totalMatched),
		Returned:  wave3SecIntPtr(len(records)),
		Truncated: wave3SecBoolPtr(trunc),
	}, true
}

func wave3SecExtractCISAKEVHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	headProbe := rawHTML
	if len(headProbe) > 131_072 {
		headProbe = truncateUTF8SafeFullDocGo(headProbe, 131_072)
	}
	slimHTML := stripScriptsAndStylesDeclHTML(rawHTML)
	if len(slimHTML) > wave3SecMaxHTMLBytes {
		slimHTML = truncateUTF8SafeFullDocGo(slimHTML, wave3SecMaxHTMLBytes)
	}

	h1 := ""
	if h1Inner, okH1 := findElementInnerLinearDeclHTML(slimHTML, "h1", nil, 0); okH1 {
		h1 = SanitizeSchemaPlainField(wave3SecCleanText(h1Inner), 240)
		if wave3SecIsGenericTitle(h1) {
			h1 = ""
		}
	}
	ogTitle := SanitizeSchemaPlainField(extractMetaContentDeclHTML(headProbe, "og:title"), 240)
	if wave3SecIsGenericTitle(ogTitle) {
		ogTitle = ""
	}
	desc := wave3SecExtractMetaDesc(headProbe)
	mainDoc := ExtractHTMLDocumentFull(slimHTML, FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           false,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	mainTitle := SanitizeSchemaPlainField(mainDoc.Title, 240)
	if wave3SecIsGenericTitle(mainTitle) {
		mainTitle = ""
	}
	rawTitle := SanitizeSchemaPlainField(extractTitleLinearQuick(headProbe), 240)
	if wave3SecIsGenericTitle(rawTitle) {
		rawTitle = ""
	}
	title := wave3SecFirstNonEmpty(h1, ogTitle, mainTitle, rawTitle, "Known Exploited Vulnerabilities Catalog")

	bodyMD := strings.TrimSpace(mainDoc.Markdown)
	if bodyMD == "" && desc == "" {
		return nil
	}
	var links []string
	seen := make(map[string]bool)
	for _, l := range mainDoc.Links {
		if strings.Contains(l, "known_exploited_vulnerabilities") || strings.Contains(l, "cisa.gov") {
			wave3SecAddLink(&links, seen, l, baseURL)
		}
	}
	for _, l := range mainDoc.Links {
		wave3SecAddLink(&links, seen, l, baseURL)
		if len(links) >= 20 {
			break
		}
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if desc != "" {
		md.WriteString("> " + desc + "\n\n")
	}
	if bodyMD != "" {
		md.WriteString(bodyMD)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md.String(),
		Links:       links,
	}
}

// ── #316 FIRST EPSS (JSON) ───────────────────────────────────────────────────────────────────────

func wave3SecFormatFirstEPSSJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3SecIsGenericJSONError(obj) {
		return nil, false
	}
	if st := wave3SecPlain(obj["status"], 32); st != "" && !strings.EqualFold(st, "OK") {
		return nil, false
	}
	dataArr, okD := obj["data"].([]any)
	if !okD || len(dataArr) == 0 {
		return nil, false
	}

	total := len(dataArr)
	if t, okT := wave3SecFloatVal(obj["total"]); okT && int(t) > total {
		total = int(t)
	}

	var records []map[string]any
	var rows [][]string
	firstDate := ""
	firstCVE := ""
	for _, rawItem := range dataArr {
		if len(records) >= wave3SecMaxRecords {
			break
		}
		im, okM := rawItem.(map[string]any)
		if !okM {
			continue
		}
		cve := strings.ToUpper(wave3SecPlain(im["cve"], 32))
		if cve == "" {
			continue
		}
		epssVal, okE := wave3SecFloatVal(im["epss"])
		pctVal, okP := wave3SecFloatVal(im["percentile"])
		dateStr := wave3SecNormalizeDate(wave3SecStringVal(im["date"]))
		if firstDate == "" {
			firstDate = dateStr
		}
		if firstCVE == "" {
			firstCVE = cve
		}
		epssDisp := "-"
		if okE {
			epssDisp = fmt.Sprintf("%.5f (%.2f%%)", epssVal, epssVal*100)
		}
		pctDisp := "-"
		if okP {
			pctDisp = fmt.Sprintf("%.2f%%", pctVal*100)
		}
		rec := map[string]any{
			"cve":  cve,
			"date": dateStr,
		}
		if okE {
			rec["epss"] = epssVal
		}
		if okP {
			rec["percentile"] = pctVal
		}
		records = append(records, rec)
		rows = append(rows, []string{
			"`" + cve + "`",
			epssDisp,
			pctDisp,
			wave3SecFirstNonEmpty(dateStr, "-"),
		})
	}
	if len(records) == 0 {
		return nil, false
	}

	title := "FIRST EPSS Exploit Prediction Scores"
	if len(records) == 1 && firstCVE != "" {
		title = fmt.Sprintf("FIRST EPSS — %s", firstCVE)
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if modelVer := wave3SecPlain(obj["model_version"], 48); modelVer != "" {
		md.WriteString("- **Model Version**: `" + modelVer + "`\n")
	}
	if firstDate != "" {
		md.WriteString("- **Score Date**: " + firstDate + "\n")
	}
	md.WriteString("\n")
	md.WriteString(formatDeclarativeGFMTable([]string{"CVE", "EPSS Score", "Percentile", "Date"}, rows))

	trunc := total > len(records)
	return &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: firstDate,
		Markdown:      md.String(),
		Records:       records,
		Total:         wave3SecIntPtr(total),
		Returned:      wave3SecIntPtr(len(records)),
		Truncated:     wave3SecBoolPtr(trunc),
	}, true
}

// ── #317 MITRE ATT&CK (STIX Index JSON / Linear Prefix STIX Scanner / HTML) ──────────────────────

func wave3SecFormatMitreAttackIndexJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3SecIsGenericJSONError(obj) {
		return nil, false
	}
	cols, okC := obj["collections"].([]any)
	if !okC || len(cols) == 0 {
		return nil, false
	}
	title := wave3SecFirstNonEmpty(wave3SecPlain(obj["name"], 180), "MITRE ATT&CK STIX Collections Index")
	var records []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, rawCol := range cols {
		if len(records) >= wave3SecMaxRecords {
			break
		}
		cm, okM := rawCol.(map[string]any)
		if !okM {
			continue
		}
		name := wave3SecPlain(cm["name"], 120)
		id := wave3SecPlain(cm["id"], 80)
		if name == "" && id == "" {
			continue
		}
		latestVer := ""
		latestURL := ""
		latestMod := ""
		if vers, okV := cm["versions"].([]any); okV && len(vers) > 0 {
			if vm, okVM := vers[0].(map[string]any); okVM {
				latestVer = wave3SecPlain(vm["version"], 32)
				latestURL = SanitizeSchemaHTTPSURL(wave3SecStringVal(vm["url"]), origURL)
				latestMod = wave3SecNormalizeDate(wave3SecStringVal(vm["modified"]))
				wave3SecAddLink(&links, seen, latestURL, origURL)
			}
		}
		records = append(records, map[string]any{
			"id":            id,
			"name":          name,
			"latestVersion": latestVer,
			"modified":      latestMod,
			"url":           latestURL,
		})
		rows = append(rows, []string{
			wave3SecFirstNonEmpty(name, id),
			wave3SecFirstNonEmpty(latestVer, "-"),
			wave3SecFirstNonEmpty(latestMod, "-"),
			wave3SecFirstNonEmpty(latestURL, "-"),
		})
	}
	if len(records) == 0 {
		return nil, false
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	md.WriteString(formatDeclarativeGFMTable([]string{"Collection", "Latest Version", "Modified", "STIX URL"}, rows))
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md.String(),
		Links:    links,
		Records:  records,
		Total:    wave3SecIntPtr(len(cols)),
		Returned: wave3SecIntPtr(len(records)),
	}, true
}

// wave3SecFormatMitreAttackSTIXBundle linearly scans a bounded (possibly Range-truncated) STIX 2.1
// bundle prefix without failing on truncated EOF, extracting collection metadata + up to 25 complete objects.
func wave3SecSkipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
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
	_ = delim
	return nil
}

func wave3SecStreamTruncatedMitreCollection(rawObjPrefix string) (colName, colVersion, colModified, colDesc string, records []map[string]any, rows [][]string, ok bool) {
	dec := json.NewDecoder(strings.NewReader(rawObjPrefix))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return "", "", "", "", nil, nil, false
	}
	if delim, isDelim := tok.(json.Delim); !isDelim || delim != '{' {
		return "", "", "", "", nil, nil, false
	}
	stixType := ""
	for dec.More() {
		kt, kErr := dec.Token()
		if kErr != nil {
			break
		}
		key, isKey := kt.(string)
		if !isKey {
			break
		}
		switch key {
		case "type":
			var s string
			if dec.Decode(&s) != nil {
				goto done
			}
			stixType = strings.TrimSpace(s)
		case "name":
			var s string
			if dec.Decode(&s) != nil {
				goto done
			}
			colName = wave3SecFirstNonEmpty(colName, wave3SecPlain(s, 160))
		case "x_mitre_version":
			var v any
			if dec.Decode(&v) != nil {
				goto done
			}
			colVersion = wave3SecFirstNonEmpty(colVersion, wave3SecPlain(v, 32))
		case "modified":
			var s string
			if dec.Decode(&s) != nil {
				goto done
			}
			colModified = wave3SecFirstNonEmpty(colModified, wave3SecNormalizeDate(s))
		case "description":
			var s string
			if dec.Decode(&s) != nil {
				goto done
			}
			colDesc = wave3SecFirstNonEmpty(colDesc, wave3SecPlain(s, 500))
		case "x_mitre_contents":
			arrTok, arrErr := dec.Token()
			if arrErr != nil {
				goto done
			}
			if ad, isAD := arrTok.(json.Delim); !isAD || ad != '[' {
				goto done
			}
			for dec.More() && len(records) < wave3SecMaxRecords {
				var entry map[string]any
				if errE := dec.Decode(&entry); errE != nil {
					break
				}
				objRef := wave3SecPlain(entry["object_ref"], 96)
				objMod := wave3SecNormalizeDate(wave3SecStringVal(entry["object_modified"]))
				if objRef == "" {
					continue
				}
				refType := objRef
				if dash := strings.Index(objRef, "--"); dash > 0 {
					refType = objRef[:dash]
				}
				rec := map[string]any{
					"id":       objRef,
					"type":     "x-mitre-content-ref",
					"refType":  refType,
					"modified": objMod,
				}
				records = append(records, rec)
				rows = append(rows, []string{
					wave3SecFirstNonEmpty(refType, "-"),
					"x-mitre-content-ref",
					objRef,
					wave3SecFirstNonEmpty(objMod, "-"),
				})
			}
			goto done
		default:
			if wave3SecSkipJSONValue(dec) != nil {
				goto done
			}
		}
	}
done:
	if stixType != "x-mitre-collection" && len(records) == 0 {
		return "", "", "", "", nil, nil, false
	}
	return colName, colVersion, colModified, colDesc, records, rows, len(records) > 0 || colName != ""
}

func wave3SecFormatMitreAttackSTIXBundle(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(rawBody)
	if len(trimmed) < 20 || trimmed[0] != '{' {
		return nil, false
	}
	if !strings.Contains(trimmed, `"objects"`) {
		return nil, false
	}
	hasSTIXSignal := strings.Contains(trimmed, `"bundle"`) ||
		strings.Contains(trimmed, `"attack-pattern"`) ||
		strings.Contains(trimmed, `"x-mitre-"`) ||
		strings.Contains(trimmed, `"intrusion-set"`) ||
		strings.Contains(trimmed, `"malware"`) ||
		strings.Contains(trimmed, `"tool"`) ||
		strings.Contains(trimmed, `"course-of-action"`)
	if !hasSTIXSignal {
		return nil, false
	}

	objKeyIdx := strings.Index(trimmed, `"objects"`)
	if objKeyIdx < 0 {
		return nil, false
	}
	arrStart := -1
	for i := objKeyIdx + len(`"objects"`); i < len(trimmed); i++ {
		b := trimmed[i]
		if b == '[' {
			arrStart = i
			break
		}
		if b != ':' && b != ' ' && b != '\t' && b != '\r' && b != '\n' {
			return nil, false
		}
	}
	if arrStart < 0 {
		return nil, false
	}

	colName := ""
	colVersion := ""
	colModified := ""
	colDesc := ""
	var records []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)
	completeObjects := 0
	sawTruncated := false
	reachedArrayEnd := false

	i := arrStart + 1
	n := len(trimmed)
	firstObjStart := -1
	for i < n {
		// Skip whitespace and commas between STIX objects
		for i < n && (trimmed[i] == ' ' || trimmed[i] == '\t' || trimmed[i] == '\r' || trimmed[i] == '\n' || trimmed[i] == ',') {
			i++
		}
		if i >= n {
			sawTruncated = true
			break
		}
		if trimmed[i] == ']' {
			reachedArrayEnd = true
			break
		}
		if trimmed[i] != '{' {
			sawTruncated = true
			break
		}
		if len(records) >= wave3SecMaxRecords {
			sawTruncated = true
			break
		}

		objStart := i
		if firstObjStart < 0 {
			firstObjStart = objStart
		}
		depth := 0
		inStr := false
		escaped := false
		objEnd := -1
		for i < n {
			c := trimmed[i]
			if inStr {
				if escaped {
					escaped = false
				} else if c == '\\' {
					escaped = true
				} else if c == '"' {
					inStr = false
				}
			} else {
				switch c {
				case '"':
					inStr = true
				case '{':
					depth++
				case '}':
					depth--
					if depth == 0 {
						objEnd = i + 1
					}
				}
			}
			i++
			if objEnd > 0 {
				break
			}
		}
		if objEnd < 0 {
			sawTruncated = true
			break
		}

		var stixObj map[string]any
		if err := json.Unmarshal([]byte(trimmed[objStart:objEnd]), &stixObj); err != nil || stixObj == nil {
			continue
		}
		completeObjects++
		stixType := wave3SecPlain(stixObj["type"], 64)
		if stixType == "x-mitre-collection" {
			colName = wave3SecFirstNonEmpty(colName, wave3SecPlain(stixObj["name"], 160))
			colVersion = wave3SecFirstNonEmpty(colVersion, wave3SecPlain(stixObj["x_mitre_version"], 32))
			colModified = wave3SecFirstNonEmpty(colModified, wave3SecNormalizeDate(wave3SecStringVal(stixObj["modified"])))
			colDesc = wave3SecFirstNonEmpty(colDesc, wave3SecPlain(stixObj["description"], 500))
			continue
		}
		switch stixType {
		case "attack-pattern", "intrusion-set", "malware", "tool", "course-of-action", "x-mitre-tactic", "campaign", "x-mitre-data-source":
		default:
			continue
		}

		attackID := ""
		if refs, okR := stixObj["external_references"].([]any); okR {
			for _, rr := range refs {
				rm, okRM := rr.(map[string]any)
				if !okRM {
					continue
				}
				src := wave3SecPlain(rm["source_name"], 48)
				extID := wave3SecPlain(rm["external_id"], 48)
				extURL := SanitizeSchemaHTTPSURL(wave3SecStringVal(rm["url"]), origURL)
				if extURL != "" && len(links) < 20 {
					wave3SecAddLink(&links, seenLinks, extURL, origURL)
				}
				if attackID == "" && extID != "" && (strings.Contains(strings.ToLower(src), "mitre") || src == "") {
					attackID = extID
				}
			}
		}

		name := wave3SecPlain(stixObj["name"], 160)
		stixID := wave3SecPlain(stixObj["id"], 80)
		desc := wave3SecPlain(stixObj["description"], 260)
		var platforms []string
		if pArr, okP := stixObj["x_mitre_platforms"].([]any); okP {
			for _, p := range pArr {
				if ps := wave3SecPlain(p, 48); ps != "" {
					platforms = append(platforms, ps)
				}
			}
		}
		rec := map[string]any{
			"id":      stixID,
			"type":    stixType,
			"name":    name,
			"mitreId": attackID,
		}
		if len(platforms) > 0 {
			rec["platforms"] = platforms
		}
		if desc != "" {
			rec["description"] = desc
		}
		records = append(records, rec)
		rows = append(rows, []string{
			wave3SecFirstNonEmpty(attackID, "-"),
			stixType,
			wave3SecFirstNonEmpty(name, stixID),
			wave3SecFirstNonEmpty(strings.Join(platforms, ", "), "-"),
		})
	}

	if completeObjects == 0 && firstObjStart >= 0 && firstObjStart < len(trimmed) {
		if sName, sVer, sMod, sDesc, sRecs, sRows, sOK := wave3SecStreamTruncatedMitreCollection(trimmed[firstObjStart:]); sOK {
			colName = wave3SecFirstNonEmpty(colName, sName)
			colVersion = wave3SecFirstNonEmpty(colVersion, sVer)
			colModified = wave3SecFirstNonEmpty(colModified, sMod)
			colDesc = wave3SecFirstNonEmpty(colDesc, sDesc)
			records = append(records, sRecs...)
			rows = append(rows, sRows...)
			completeObjects = 1
			sawTruncated = true
		}
	}

	if completeObjects == 0 {
		return nil, false
	}
	if len(records) == 0 && colName != "" {
		records = append(records, map[string]any{
			"type":    "x-mitre-collection",
			"name":    colName,
			"version": colVersion,
		})
	}
	if len(records) == 0 {
		return nil, false
	}

	title := wave3SecFirstNonEmpty(colName, "MITRE ATT&CK STIX 2.1 Bundle")
	if colVersion != "" {
		title = fmt.Sprintf("%s (v%s)", title, colVersion)
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if colDesc != "" {
		md.WriteString("> " + colDesc + "\n\n")
	}
	if colVersion != "" {
		md.WriteString("- **ATT&CK Version**: `" + colVersion + "`\n")
	}
	if colModified != "" {
		md.WriteString("- **Modified**: " + colModified + "\n")
	}
	md.WriteString(fmt.Sprintf("- **Returned Objects**: %d", len(records)))
	if sawTruncated || !reachedArrayEnd {
		md.WriteString(" (bounded STIX prefix scan)")
	}
	md.WriteString("\n\n")
	if len(rows) > 0 {
		md.WriteString(formatDeclarativeGFMTable([]string{"ATT&CK ID", "Type", "Name", "Platforms"}, rows))
	}

	trunc := sawTruncated || !reachedArrayEnd
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   colDesc,
		PublishedTime: colModified,
		Markdown:      md.String(),
		Links:         links,
		Records:       records,
		Total:         wave3SecIntPtr(len(records)),
		Returned:      wave3SecIntPtr(len(records)),
		Truncated:     wave3SecBoolPtr(trunc),
	}, true
}

func wave3SecExtractMitreAttackHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3SecMaxHTMLBytes)
	title := wave3SecExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3SecExtractMetaDesc(rawHTML)
	var bullets []string
	if doc != nil {
		for _, cardNode := range doc.Select(".card-data", 12) {
			if c := SanitizeSchemaPlainField(wave3SecCleanText(cardNode.Text()), 180); c != "" {
				bullets = append(bullets, "- "+c)
			}
		}
	}
	mainDoc := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           false,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	bodyMD := strings.TrimSpace(mainDoc.Markdown)
	if bodyMD == "" && len(bullets) == 0 {
		return nil
	}
	var links []string
	seen := make(map[string]bool)
	for _, l := range mainDoc.Links {
		wave3SecAddLink(&links, seen, l, baseURL)
		if len(links) >= 20 {
			break
		}
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if desc != "" {
		md.WriteString("> " + desc + "\n\n")
	}
	if len(bullets) > 0 {
		md.WriteString(strings.Join(bullets, "\n") + "\n\n")
	}
	if bodyMD != "" {
		md.WriteString(bodyMD)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md.String(),
		Links:       links,
	}
}

// ── #318 MITRE CWE & CAPEC (JSON + XHTML) ────────────────────────────────────────────────────────

func wave3SecFormatMitreCWEJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if arr, isArr := parsed.([]any); isArr {
		if len(arr) == 0 {
			return nil, false
		}
		var records []map[string]any
		var rows [][]string
		for _, it := range arr {
			if len(records) >= wave3SecMaxRecords {
				break
			}
			m, ok := it.(map[string]any)
			if !ok {
				continue
			}
			id := wave3SecPlain(m["ID"], 32)
			typ := wave3SecPlain(m["Type"], 64)
			name := wave3SecPlain(m["Name"], 160)
			if id == "" {
				continue
			}
			records = append(records, map[string]any{
				"id":   "CWE-" + id,
				"type": typ,
				"name": name,
			})
			rows = append(rows, []string{"`CWE-" + id + "`", wave3SecFirstNonEmpty(typ, "-"), wave3SecFirstNonEmpty(name, "-")})
		}
		if len(records) == 0 {
			return nil, false
		}
		title := fmt.Sprintf("MITRE %s", wave3SecStringVal(records[0]["id"]))
		var md strings.Builder
		md.WriteString("# " + title + "\n\n")
		md.WriteString(formatDeclarativeGFMTable([]string{"ID", "Type", "Name"}, rows))
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md.String(),
			Records:  records,
			Total:    wave3SecIntPtr(len(arr)),
			Returned: wave3SecIntPtr(len(records)),
		}, true
	}

	obj, ok := parsed.(map[string]any)
	if !ok || wave3SecIsGenericJSONError(obj) {
		return nil, false
	}
	var items []any
	kindLabel := "CWE Weakness"
	for _, key := range []string{"Weaknesses", "Categories", "Views"} {
		if arr, okA := obj[key].([]any); okA && len(arr) > 0 {
			items = arr
			if key == "Categories" {
				kindLabel = "CWE Category"
			} else if key == "Views" {
				kindLabel = "CWE View"
			}
			break
		}
	}
	if len(items) == 0 {
		return nil, false
	}
	first, okF := items[0].(map[string]any)
	if !okF {
		return nil, false
	}
	cweID := wave3SecPlain(first["ID"], 32)
	name := wave3SecFirstNonEmpty(wave3SecPlain(first["Name"], 200), "Unknown Weakness")
	if cweID == "" {
		return nil, false
	}
	cweCode := "CWE-" + cweID
	title := fmt.Sprintf("%s: %s", cweCode, name)
	desc := wave3SecPlain(first["Description"], 1600)
	extDesc := wave3SecPlain(first["ExtendedDescription"], 1600)
	abstraction := wave3SecPlain(first["Abstraction"], 48)
	status := wave3SecPlain(first["Status"], 48)
	likelihood := wave3SecPlain(first["LikelihoodOfExploit"], 48)

	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	md.WriteString("- **Type**: " + kindLabel + "\n")
	if abstraction != "" {
		md.WriteString("- **Abstraction**: " + abstraction + "\n")
	}
	if status != "" {
		md.WriteString("- **Status**: " + status + "\n")
	}
	if likelihood != "" {
		md.WriteString("- **Likelihood of Exploit**: " + likelihood + "\n")
	}
	if desc != "" {
		md.WriteString("\n## Description\n\n" + desc + "\n")
	}
	if extDesc != "" {
		md.WriteString("\n## Extended Description\n\n" + extDesc + "\n")
	}
	if mitArr, okM := first["PotentialMitigations"].([]any); okM && len(mitArr) > 0 {
		var mRows [][]string
		for _, rm := range mitArr {
			if len(mRows) >= 12 {
				break
			}
			mm, okMM := rm.(map[string]any)
			if !okMM {
				continue
			}
			phase := "-"
			if ps, okPS := mm["Phase"].([]any); okPS && len(ps) > 0 {
				var pList []string
				for _, p := range ps {
					if s := wave3SecPlain(p, 48); s != "" {
						pList = append(pList, s)
					}
				}
				if len(pList) > 0 {
					phase = strings.Join(pList, ", ")
				}
			}
			mDesc := wave3SecPlain(mm["Description"], 240)
			if mDesc != "" {
				mRows = append(mRows, []string{phase, mDesc})
			}
		}
		if len(mRows) > 0 {
			md.WriteString("\n## Potential Mitigations\n\n" + formatDeclarativeGFMTable([]string{"Phase", "Mitigation"}, mRows))
		}
	}

	rec := map[string]any{
		"id":          cweCode,
		"name":        name,
		"abstraction": abstraction,
		"status":      status,
	}
	if likelihood != "" {
		rec["likelihoodOfExploit"] = likelihood
	}
	cweURL := fmt.Sprintf("https://cwe.mitre.org/data/definitions/%s.html", cweID)
	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: SanitizeSchemaPlainField(desc, 300),
		Markdown:    md.String(),
		Links:       []string{cweURL},
		Records:     []map[string]any{rec},
		Total:       wave3SecIntPtr(1),
		Returned:    wave3SecIntPtr(1),
	}, true
}

func wave3SecExtractMitreCWECAPECHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3SecMaxHTMLBytes)
	title := wave3SecExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := ""
	var sectionBlocks []string
	if doc != nil {
		for _, sid := range []string{"Description", "Extended_Description", "Execution_Flow", "Common_Consequences", "Potential_Mitigations", "Mitigations", "Related_Weaknesses", "Observed_Examples"} {
			node := doc.First("#" + sid)
			if node == nil {
				continue
			}
			frag := node.HTML()
			secMD := wave3SecFragToMD(frag, baseURL)
			if secMD != "" {
				heading := strings.ReplaceAll(sid, "_", " ")
				sectionBlocks = append(sectionBlocks, "## "+heading+"\n\n"+secMD)
				if sid == "Description" && desc == "" {
					desc = SanitizeSchemaPlainField(wave3SecCleanText(node.Text()), 320)
				}
			}
		}
	}
	if len(sectionBlocks) == 0 {
		mainDoc := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
			BaseURL:                 baseURL,
			OnlyMainContent:         true,
			IncludeImages:           false,
			SkipUniversalExtractors: true,
			SkipPlainText:           true,
		})
		if strings.TrimSpace(mainDoc.Markdown) == "" {
			return nil
		}
		sectionBlocks = append(sectionBlocks, strings.TrimSpace(mainDoc.Markdown))
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	md.WriteString(strings.Join(sectionBlocks, "\n\n"))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md.String(),
	}
}

// ── #319 CVE.org (CVE JSON 5.x + Vue CSR Shell Guard) ────────────────────────────────────────────

func wave3SecFormatCVEOrgJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3SecIsGenericJSONError(obj) {
		return nil, false
	}
	meta, okM := obj["cveMetadata"].(map[string]any)
	if !okM {
		return nil, false
	}
	cveID := strings.ToUpper(wave3SecPlain(meta["cveId"], 32))
	if !isValidCVEIDGo(cveID) {
		return nil, false
	}
	state := wave3SecPlain(meta["state"], 32)
	assigner := wave3SecPlain(meta["assignerShortName"], 64)
	datePub := wave3SecNormalizeDate(wave3SecStringVal(meta["datePublished"]))
	dateUpd := wave3SecNormalizeDate(wave3SecStringVal(meta["dateUpdated"]))

	containers, _ := obj["containers"].(map[string]any)
	cna, _ := containers["cna"].(map[string]any)
	cnaTitle := wave3SecPlain(cna["title"], 220)

	desc := ""
	if descs, okD := cna["descriptions"].([]any); okD {
		for _, rd := range descs {
			dm, okDM := rd.(map[string]any)
			if !okDM {
				continue
			}
			val := wave3SecPlain(dm["value"], 2000)
			if val == "" {
				continue
			}
			lang := strings.ToLower(wave3SecPlain(dm["lang"], 16))
			if desc == "" || strings.HasPrefix(lang, "en") {
				desc = val
				if strings.HasPrefix(lang, "en") {
					break
				}
			}
		}
	}

	var cvssScore, cvssSev, cvssVec string
	extractMetrics := func(metricsAny any) {
		mArr, okMA := metricsAny.([]any)
		if !okMA {
			return
		}
		for _, rm := range mArr {
			mm, okMM := rm.(map[string]any)
			if !okMM {
				continue
			}
			for _, key := range []string{"cvssV4_0", "cvssV3_1", "cvssV3_0"} {
				if cm, okCM := mm[key].(map[string]any); okCM && cvssScore == "" {
					cvssScore = wave3SecPlain(cm["baseScore"], 16)
					cvssSev = wave3SecPlain(cm["baseSeverity"], 24)
					cvssVec = wave3SecPlain(cm["vectorString"], 128)
				}
			}
		}
	}
	extractMetrics(cna["metrics"])
	if adpArr, okADP := containers["adp"].([]any); okADP && cvssScore == "" {
		for _, ra := range adpArr {
			if am, okAM := ra.(map[string]any); okAM {
				extractMetrics(am["metrics"])
			}
		}
	}

	var cwes []string
	if ptArr, okPT := cna["problemTypes"].([]any); okPT {
		for _, rpt := range ptArr {
			pm, okPM := rpt.(map[string]any)
			if !okPM {
				continue
			}
			if descs, okPD := pm["descriptions"].([]any); okPD {
				for _, rd := range descs {
					if dm, okDM := rd.(map[string]any); okDM {
						cwe := wave3SecFirstNonEmpty(wave3SecPlain(dm["cweId"], 32), wave3SecPlain(dm["description"], 120))
						if cwe != "" && len(cwes) < 8 {
							cwes = append(cwes, cwe)
						}
					}
				}
			}
		}
	}

	var affRows [][]string
	if affArr, okAF := cna["affected"].([]any); okAF {
		for _, raf := range affArr {
			if len(affRows) >= 20 {
				break
			}
			am, okAM := raf.(map[string]any)
			if !okAM {
				continue
			}
			vendor := wave3SecFirstNonEmpty(wave3SecPlain(am["vendor"], 80), "-")
			product := wave3SecFirstNonEmpty(wave3SecPlain(am["product"], 80), "-")
			var vers []string
			if vArr, okVA := am["versions"].([]any); okVA {
				for _, rv := range vArr {
					if vm, okVM := rv.(map[string]any); okVM && len(vers) < 5 {
						v := wave3SecPlain(vm["version"], 48)
						st := wave3SecPlain(vm["status"], 24)
						if v != "" {
							if st != "" {
								vers = append(vers, v+" ("+st+")")
							} else {
								vers = append(vers, v)
							}
						}
					}
				}
			}
			affRows = append(affRows, []string{vendor, product, wave3SecFirstNonEmpty(strings.Join(vers, ", "), "-")})
		}
	}

	var links []string
	seen := make(map[string]bool)
	if refArr, okRF := cna["references"].([]any); okRF {
		for _, rrf := range refArr {
			if rm, okRM := rrf.(map[string]any); okRM && len(links) < 20 {
				wave3SecAddLink(&links, seen, wave3SecStringVal(rm["url"]), origURL)
			}
		}
	}

	title := cveID
	if cnaTitle != "" {
		title = fmt.Sprintf("%s — %s", cveID, cnaTitle)
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if state != "" {
		md.WriteString("- **State**: `" + state + "`\n")
	}
	if assigner != "" {
		md.WriteString("- **CNA**: " + assigner + "\n")
	}
	if datePub != "" {
		md.WriteString("- **Published**: " + datePub + "\n")
	}
	if dateUpd != "" {
		md.WriteString("- **Updated**: " + dateUpd + "\n")
	}
	if cvssScore != "" {
		md.WriteString("- **CVSS**: **" + cvssScore + "**")
		if cvssSev != "" {
			md.WriteString(" (" + cvssSev + ")")
		}
		if cvssVec != "" {
			md.WriteString(" — `" + cvssVec + "`")
		}
		md.WriteString("\n")
	}
	if len(cwes) > 0 {
		md.WriteString("- **CWEs**: " + strings.Join(cwes, ", ") + "\n")
	}
	if desc != "" {
		md.WriteString("\n## Description\n\n" + desc + "\n")
	}
	if len(affRows) > 0 {
		md.WriteString("\n## Affected Products\n\n" + formatDeclarativeGFMTable([]string{"Vendor", "Product", "Versions"}, affRows))
	}

	rec := map[string]any{
		"cveId":    cveID,
		"state":    state,
		"assigner": assigner,
	}
	if cvssScore != "" {
		rec["cvssScore"] = cvssScore
		rec["cvssSeverity"] = cvssSev
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   SanitizeSchemaPlainField(desc, 300),
		PublishedTime: datePub,
		Markdown:      md.String(),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3SecIntPtr(1),
		Returned:      wave3SecIntPtr(1),
	}, true
}

func wave3SecExtractCVEOrgHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	// Strictly reject Vue CSR SPA shell (<div id="app"></div> + <h1 hidden>)
	if strings.Contains(probeLower, "<div id=\"app\"></div>") || strings.Contains(probeLower, "<div id='app'></div>") {
		return nil
	}
	if strings.Contains(probeLower, "<h1 hidden") && !strings.Contains(probeLower, "description") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave3SecMaxHTMLBytes)
	title := wave3SecExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	mainDoc := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           false,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	bodyMD := strings.TrimSpace(mainDoc.Markdown)
	if len(bodyMD) < 40 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3SecExtractMetaDesc(rawHTML),
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + bodyMD,
	}
}

// ── #320 CISA Advisories & ICS (RSS + Drupal 11 HTML) ────────────────────────────────────────────

func wave3SecExtractXMLTagLinear(chunk, tagLower string) string {
	openNeedle := "<" + tagLower
	closeNeedle := "</" + tagLower
	pos := 0
	n := len(chunk)
	for pos < n {
		idx := indexFoldASCIIExtract(chunk[pos:], openNeedle)
		if idx < 0 {
			return ""
		}
		start := pos + idx
		afterIdx := start + len(openNeedle)
		if afterIdx >= n {
			return ""
		}
		c := chunk[afterIdx]
		if c != '>' && c != ' ' && c != '\t' && c != '\r' && c != '\n' && c != '/' {
			pos = afterIdx
			continue
		}
		gtRel := strings.IndexByte(chunk[afterIdx:], '>')
		if gtRel < 0 {
			return ""
		}
		openTagEnd := afterIdx + gtRel + 1
		if chunk[openTagEnd-2] == '/' {
			pos = openTagEnd
			continue
		}
		closeIdx := indexFoldASCIIExtract(chunk[openTagEnd:], closeNeedle)
		if closeIdx < 0 {
			return ""
		}
		inner := chunk[openTagEnd : openTagEnd+closeIdx]
		trimmed := strings.TrimSpace(inner)
		if strings.HasPrefix(trimmed, "<![CDATA[") {
			if endCD := strings.LastIndex(trimmed, "]]>"); endCD >= len("<![CDATA[") {
				inner = trimmed[len("<![CDATA["):endCD]
			}
		}
		return inner
	}
	return ""
}

func wave3SecFormatRSS(rawBody, origURL, defaultTitle string, extractCSAF bool) (*DeclarativeFormattedDoc, bool) {
	firstItemIdx := indexFoldASCIIExtract(rawBody, "<item")
	if firstItemIdx < 0 {
		return nil, false
	}
	channelHead := rawBody[:firstItemIdx]
	chanTitle := defaultTitle
	if rawChanTitle := wave3SecExtractXMLTagLinear(channelHead, "title"); rawChanTitle != "" {
		if ct := SanitizeSchemaPlainField(wave3SecCleanText(rawChanTitle), 160); ct != "" {
			chanTitle = ct
		}
	}

	var records []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	pos := firstItemIdx
	n := len(rawBody)
	for pos < n && len(records) < wave3SecMaxRecords {
		rel := indexFoldASCIIExtract(rawBody[pos:], "<item")
		if rel < 0 {
			break
		}
		start := pos + rel
		afterIdx := start + 5
		if afterIdx >= n {
			break
		}
		c := rawBody[afterIdx]
		if c != '>' && c != ' ' && c != '\t' && c != '\r' && c != '\n' {
			pos = afterIdx
			continue
		}
		gtRel := strings.IndexByte(rawBody[afterIdx:], '>')
		if gtRel < 0 {
			break
		}
		itemStart := afterIdx + gtRel + 1
		closeRel := indexFoldASCIIExtract(rawBody[itemStart:], "</item")
		if closeRel < 0 {
			break
		}
		body := rawBody[itemStart : itemStart+closeRel]
		cgt := strings.IndexByte(rawBody[itemStart+closeRel:], '>')
		if cgt < 0 {
			pos = itemStart + closeRel + 7
		} else {
			pos = itemStart + closeRel + cgt + 1
		}

		title := SanitizeSchemaPlainField(wave3SecCleanText(wave3SecExtractXMLTagLinear(body, "title")), 200)
		link := ""
		if rawLink := wave3SecExtractXMLTagLinear(body, "link"); rawLink != "" {
			link = SanitizeSchemaHTTPSURL(strings.TrimSpace(rawLink), origURL)
			wave3SecAddLink(&links, seen, link, origURL)
		}
		pubDate := SanitizeSchemaPlainField(wave3SecCleanText(wave3SecExtractXMLTagLinear(body, "pubdate")), 48)
		descRaw := wave3SecExtractXMLTagLinear(body, "description")
		if title == "" && link == "" {
			continue
		}
		cveSrc := title
		if len(descRaw) > 0 {
			dProbe := descRaw
			if len(dProbe) > 16384 {
				dProbe = dProbe[:16384]
			}
			cveSrc = title + " " + dProbe
		}
		cves := wave3SecExtractCVEs(cveSrc, 10)
		csafURL := ""
		if extractCSAF && strings.Contains(descRaw, "cisagov/CSAF") {
			csafProbe := descRaw
			if len(csafProbe) > 32768 {
				csafProbe = csafProbe[:32768]
			}
			if strings.IndexByte(csafProbe, '&') >= 0 {
				csafProbe = stdhtml.UnescapeString(csafProbe)
			}
			if cm := wave3SecRxCSAFURL.FindString(csafProbe); cm != "" {
				csafURL = SanitizeSchemaHTTPSURL(cm, origURL)
				wave3SecAddLink(&links, seen, csafURL, origURL)
			}
		}
		rec := map[string]any{
			"title":   title,
			"url":     link,
			"pubDate": pubDate,
		}
		if len(cves) > 0 {
			rec["cves"] = cves
		}
		if csafURL != "" {
			rec["csafUrl"] = csafURL
		}
		records = append(records, rec)
		cvesCell := "-"
		if len(cves) > 0 {
			cvesCell = strings.Join(cves, ", ")
		}
		rows = append(rows, []string{
			wave3SecFirstNonEmpty(title, "-"),
			wave3SecFirstNonEmpty(pubDate, "-"),
			cvesCell,
			wave3SecFirstNonEmpty(link, "-"),
		})
	}
	if len(records) == 0 {
		return nil, false
	}
	hasMoreItems := pos < n && indexFoldASCIIExtract(rawBody[pos:], "<item") >= 0
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(chanTitle) + "\n\n")
	md.WriteString(formatDeclarativeGFMTable([]string{"Title", "Published", "CVEs", "URL"}, rows))
	doc := &DeclarativeFormattedDoc{
		Title:     chanTitle,
		Markdown:  md.String(),
		Links:     links,
		Records:   records,
		Returned:  wave3SecIntPtr(len(records)),
		Truncated: wave3SecBoolPtr(hasMoreItems),
	}
	if !hasMoreItems {
		doc.Total = wave3SecIntPtr(len(records))
	} else {
		doc.NextCursor = strconv.Itoa(len(records))
	}
	return doc, true
}

func wave3SecExtractCISAAdvisoriesHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3SecMaxHTMLBytes)
	title := wave3SecExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3SecExtractMetaDesc(rawHTML)
	mainDoc := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           false,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	bodyMD := strings.TrimSpace(mainDoc.Markdown)
	if bodyMD == "" {
		return nil
	}
	cves := wave3SecExtractCVEs(rawHTML, 15)
	var links []string
	seen := make(map[string]bool)
	for _, l := range mainDoc.Links {
		wave3SecAddLink(&links, seen, l, baseURL)
		if len(links) >= 20 {
			break
		}
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if desc != "" {
		md.WriteString("> " + desc + "\n\n")
	}
	if len(cves) > 0 {
		md.WriteString("- **CVEs Referenced**: `" + strings.Join(cves, "`, `") + "`\n\n")
	}
	md.WriteString(bodyMD)

	var records []map[string]any
	if len(cves) > 0 {
		records = []map[string]any{{"title": title, "url": baseURL, "cves": cves}}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md.String(),
		Links:       links,
		Records:     records,
	}
}

// ── #321 Vendor CSAF 2.0 & Provider Metadata (JSON) ──────────────────────────────────────────────

func wave3SecFormatVendorCSAFJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3SecIsGenericJSONError(obj) {
		return nil, false
	}

	// Case A: CSAF 2.0 provider-metadata.json
	if _, hasCanon := obj["canonical_url"]; hasCanon || obj["distributions"] != nil || obj["metadata_version"] != nil {
		canon := SanitizeSchemaHTTPSURL(wave3SecStringVal(obj["canonical_url"]), origURL)
		metaVer := wave3SecPlain(obj["metadata_version"], 24)
		role := wave3SecPlain(obj["role"], 48)
		lastUpd := wave3SecNormalizeDate(wave3SecStringVal(obj["last_updated"]))
		pubMap, _ := obj["publisher"].(map[string]any)
		pubName := wave3SecPlain(pubMap["name"], 120)
		pubNS := SanitizeSchemaHTTPSURL(wave3SecStringVal(pubMap["namespace"]), origURL)
		contact := wave3SecPlain(pubMap["contact_details"], 200)

		var links []string
		seen := make(map[string]bool)
		wave3SecAddLink(&links, seen, canon, origURL)
		wave3SecAddLink(&links, seen, pubNS, origURL)

		var records []map[string]any
		var distRows [][]string
		if distArr, okD := obj["distributions"].([]any); okD {
			for _, rd := range distArr {
				if len(records) >= wave3SecMaxRecords {
					break
				}
				dm, okDM := rd.(map[string]any)
				if !okDM {
					continue
				}
				dirURL := SanitizeSchemaHTTPSURL(wave3SecStringVal(dm["directory_url"]), origURL)
				wave3SecAddLink(&links, seen, dirURL, origURL)
				rolieFeeds := 0
				if rolie, okR := dm["rolie"].(map[string]any); okR {
					if feeds, okF := rolie["feeds"].([]any); okF {
						rolieFeeds = len(feeds)
						for _, rf := range feeds {
							if fm, okFM := rf.(map[string]any); okFM {
								wave3SecAddLink(&links, seen, wave3SecStringVal(fm["url"]), origURL)
							}
						}
					}
				}
				records = append(records, map[string]any{
					"directoryUrl": dirURL,
					"rolieFeeds":   rolieFeeds,
				})
				distRows = append(distRows, []string{
					wave3SecFirstNonEmpty(dirURL, "-"),
					strconv.Itoa(rolieFeeds),
				})
			}
		}
		if canon == "" && pubName == "" && len(records) == 0 {
			return nil, false
		}
		title := "CSAF Provider Metadata"
		if pubName != "" {
			title = fmt.Sprintf("CSAF Provider Metadata — %s", pubName)
		}
		var md strings.Builder
		md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
		if metaVer != "" {
			md.WriteString("- **Metadata Version**: `" + metaVer + "`\n")
		}
		if role != "" {
			md.WriteString("- **Role**: " + role + "\n")
		}
		if lastUpd != "" {
			md.WriteString("- **Last Updated**: " + lastUpd + "\n")
		}
		if contact != "" {
			md.WriteString("- **Contact**: " + contact + "\n")
		}
		if canon != "" {
			md.WriteString("- **Canonical URL**: " + canon + "\n")
		}
		if len(distRows) > 0 {
			md.WriteString("\n## Distributions\n\n" + formatDeclarativeGFMTable([]string{"Directory URL", "ROLIE Feeds"}, distRows))
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: lastUpd,
			Markdown:      md.String(),
			Links:         links,
			Records:       records,
			Total:         wave3SecIntPtr(len(records)),
			Returned:      wave3SecIntPtr(len(records)),
		}, true
	}

	// Case B: CSAF 2.0 Advisory Document
	docMap, okDoc := obj["document"].(map[string]any)
	if !okDoc {
		return nil, false
	}
	csafVer := wave3SecPlain(docMap["csaf_version"], 24)
	tracking, _ := docMap["tracking"].(map[string]any)
	trackID := wave3SecPlain(tracking["id"], 80)
	docTitle := wave3SecPlain(docMap["title"], 220)
	if csafVer == "" && trackID == "" && docTitle == "" {
		return nil, false
	}
	category := wave3SecPlain(docMap["category"], 64)
	status := wave3SecPlain(tracking["status"], 32)
	relDate := wave3SecNormalizeDate(wave3SecStringVal(tracking["current_release_date"]))
	pubMap, _ := docMap["publisher"].(map[string]any)
	pubName := wave3SecPlain(pubMap["name"], 120)
	aggSevMap, _ := docMap["aggregate_severity"].(map[string]any)
	aggSev := wave3SecPlain(aggSevMap["text"], 48)

	summaryText := ""
	if notes, okN := docMap["notes"].([]any); okN {
		for _, rn := range notes {
			nm, okNM := rn.(map[string]any)
			if !okNM {
				continue
			}
			txt := wave3SecPlain(nm["text"], 1400)
			if txt != "" {
				summaryText = txt
				break
			}
		}
	}

	var links []string
	seen := make(map[string]bool)
	if refs, okR := docMap["references"].([]any); okR {
		for _, rr := range refs {
			if rm, okRM := rr.(map[string]any); okRM && len(links) < 20 {
				wave3SecAddLink(&links, seen, wave3SecStringVal(rm["url"]), origURL)
			}
		}
	}

	vulns, _ := obj["vulnerabilities"].([]any)
	var records []map[string]any
	var rows [][]string
	for _, rv := range vulns {
		if len(records) >= wave3SecMaxRecords {
			break
		}
		vm, okVM := rv.(map[string]any)
		if !okVM {
			continue
		}
		cve := strings.ToUpper(wave3SecPlain(vm["cve"], 32))
		vTitle := wave3SecPlain(vm["title"], 160)
		cweID := ""
		if cm, okC := vm["cwe"].(map[string]any); okC {
			cweID = wave3SecPlain(cm["id"], 32)
		}
		cvssScore := ""
		if scores, okS := vm["scores"].([]any); okS {
			for _, rs := range scores {
				sm, okSM := rs.(map[string]any)
				if !okSM {
					continue
				}
				if v3, okV3 := sm["cvss_v3"].(map[string]any); okV3 && cvssScore == "" {
					cvssScore = wave3SecPlain(v3["baseScore"], 16)
				}
				if v2, okV2 := sm["cvss_v2"].(map[string]any); okV2 && cvssScore == "" {
					cvssScore = wave3SecPlain(v2["baseScore"], 16)
				}
			}
		}
		records = append(records, map[string]any{
			"cve":       cve,
			"title":     vTitle,
			"cwe":       cweID,
			"cvssScore": cvssScore,
		})
		rows = append(rows, []string{
			wave3SecFirstNonEmpty(cve, "-"),
			wave3SecFirstNonEmpty(cvssScore, "-"),
			wave3SecFirstNonEmpty(cweID, "-"),
			wave3SecFirstNonEmpty(vTitle, "-"),
		})
	}
	if len(records) == 0 && trackID != "" {
		records = append(records, map[string]any{
			"trackingId": trackID,
			"title":      docTitle,
			"publisher":  pubName,
		})
	}

	title := wave3SecFirstNonEmpty(docTitle, trackID, "CSAF 2.0 Security Advisory")
	if trackID != "" && docTitle != "" && !strings.Contains(docTitle, trackID) {
		title = fmt.Sprintf("%s — %s", trackID, docTitle)
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if pubName != "" {
		md.WriteString("- **Publisher**: " + pubName + "\n")
	}
	if trackID != "" {
		md.WriteString("- **Tracking ID**: `" + trackID + "`\n")
	}
	if csafVer != "" {
		md.WriteString("- **CSAF Version**: `" + csafVer + "`\n")
	}
	if category != "" {
		md.WriteString("- **Category**: `" + category + "`\n")
	}
	if status != "" {
		md.WriteString("- **Status**: `" + status + "`\n")
	}
	if aggSev != "" {
		md.WriteString("- **Aggregate Severity**: " + aggSev + "\n")
	}
	if relDate != "" {
		md.WriteString("- **Release Date**: " + relDate + "\n")
	}
	if summaryText != "" {
		md.WriteString("\n## Summary\n\n" + summaryText + "\n")
	}
	if len(rows) > 0 {
		md.WriteString("\n## Vulnerabilities\n\n" + formatDeclarativeGFMTable([]string{"CVE", "CVSS", "CWE", "Title"}, rows))
	}

	totalVulns := len(vulns)
	if totalVulns == 0 {
		totalVulns = len(records)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   SanitizeSchemaPlainField(summaryText, 300),
		PublishedTime: relDate,
		Markdown:      md.String(),
		Links:         links,
		Records:       records,
		Total:         wave3SecIntPtr(totalVulns),
		Returned:      wave3SecIntPtr(len(records)),
		Truncated:     wave3SecBoolPtr(totalVulns > len(records)),
	}, true
}

// ── #322 RFC 9116 security.txt (Text) ────────────────────────────────────────────────────────────

func wave3SecFormatSecurityTxt(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	probe := rawBody
	if len(probe) > 8192 {
		probe = probe[:8192]
	}
	probeLower := asciiLowerExtractString(probe)
	if strings.Contains(probeLower, "<!doctype") ||
		strings.Contains(probeLower, "<html") ||
		strings.Contains(probeLower, "<head") ||
		strings.Contains(probeLower, "<title") ||
		strings.Contains(probeLower, "<body") {
		return nil, false
	}

	lines := strings.Split(strings.ReplaceAll(rawBody, "\r\n", "\n"), "\n")
	inPGPHeader := false
	inPGPSig := false

	fields := make(map[string][]string)
	var orderedKeys []string
	var links []string
	seenLinks := make(map[string]bool)

	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			if inPGPHeader {
				inPGPHeader = false
			}
			continue
		}
		if strings.HasPrefix(line, "-----BEGIN PGP SIGNED MESSAGE-----") {
			inPGPHeader = true
			continue
		}
		if inPGPHeader {
			continue
		}
		if strings.HasPrefix(line, "-----BEGIN PGP SIGNATURE-----") {
			inPGPSig = true
			continue
		}
		if strings.HasPrefix(line, "-----END PGP SIGNATURE-----") {
			inPGPSig = false
			continue
		}
		if inPGPSig {
			continue
		}
		if strings.HasPrefix(line, "- ") {
			line = strings.TrimSpace(line[2:])
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:colon])
		val := strings.TrimSpace(line[colon+1:])
		if key == "" || val == "" {
			continue
		}
		lk := strings.ToLower(key)
		switch lk {
		case "contact", "expires", "encryption", "acknowledgments", "preferred-languages", "canonical", "policy", "hiring", "csaf":
		default:
			continue
		}
		if _, exists := fields[lk]; !exists {
			orderedKeys = append(orderedKeys, lk)
		}
		cleanVal := SanitizeSchemaPlainField(val, 300)
		fields[lk] = append(fields[lk], cleanVal)
		if strings.HasPrefix(strings.ToLower(val), "https://") {
			wave3SecAddLink(&links, seenLinks, val, origURL)
		}
	}

	contacts := fields["contact"]
	validContact := false
	for _, c := range contacts {
		lc := strings.ToLower(c)
		if strings.HasPrefix(lc, "mailto:") || strings.HasPrefix(lc, "https://") || strings.HasPrefix(lc, "http://") || strings.HasPrefix(lc, "tel:") {
			validContact = true
			break
		}
	}
	if !validContact {
		return nil, false
	}

	host := ""
	if u, err := url.Parse(origURL); err == nil {
		host = u.Hostname()
	}
	title := "security.txt"
	if host != "" {
		title = fmt.Sprintf("security.txt — %s", host)
	}
	expires := ""
	if len(fields["expires"]) > 0 {
		expires = wave3SecNormalizeDate(fields["expires"][0])
	}

	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	for _, k := range orderedKeys {
		label := strings.ToUpper(k[:1]) + k[1:]
		for _, v := range fields[k] {
			md.WriteString("- **" + label + "**: " + v + "\n")
		}
	}

	rec := map[string]any{
		"host":     host,
		"contacts": contacts,
	}
	if expires != "" {
		rec["expires"] = expires
	}
	if len(fields["canonical"]) > 0 {
		rec["canonical"] = fields["canonical"]
	}
	if len(fields["policy"]) > 0 {
		rec["policy"] = fields["policy"]
	}
	if len(fields["encryption"]) > 0 {
		rec["encryption"] = fields["encryption"]
	}
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md.String(),
		Links:    links,
		Records:  []map[string]any{rec},
		Total:    wave3SecIntPtr(1),
		Returned: wave3SecIntPtr(1),
	}, true
}

// ── #323 Exploit-DB (Bounded CSV / RSS / HTML) ───────────────────────────────────────────────────

func wave3SecFormatExploitDBCSV(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	firstNL := strings.IndexByte(rawBody, '\n')
	if firstNL < 0 {
		return nil, false
	}
	hdrLower := strings.ToLower(strings.TrimSpace(rawBody[:firstNL]))
	if !strings.HasPrefix(hdrLower, "id,file,description,date_published") {
		return nil, false
	}

	// Drop trailing partial line from Range cut (or any unterminated last line)
	safeBody := rawBody
	if !strings.HasSuffix(safeBody, "\n") || len(safeBody) >= 2000000 {
		if lastNL := strings.LastIndexByte(safeBody, '\n'); lastNL > firstNL {
			safeBody = safeBody[:lastNL+1]
		}
	}

	r := csv.NewReader(strings.NewReader(safeBody))
	r.ReuseRecord = true
	headers, err := r.Read()
	if err != nil || len(headers) < 8 {
		return nil, false
	}
	colIdx := make(map[string]int, len(headers))
	for i, h := range headers {
		colIdx[strings.ToLower(strings.TrimSpace(h))] = i
	}
	getCol := func(rec []string, name string) string {
		idx, ok := colIdx[name]
		if !ok || idx >= len(rec) {
			return ""
		}
		return SanitizeSchemaPlainField(rec[idx], 200)
	}

	var records []map[string]any
	var rows [][]string
	totalParsed := 0
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		if len(rec) < 8 {
			continue
		}
		edbID := getCol(rec, "id")
		desc := getCol(rec, "description")
		if edbID == "" || desc == "" {
			continue
		}
		totalParsed++
		if len(records) >= wave3SecMaxRecords {
			continue
		}
		pubDate := wave3SecNormalizeDate(getCol(rec, "date_published"))
		author := getCol(rec, "author")
		exType := getCol(rec, "type")
		platform := getCol(rec, "platform")
		codes := getCol(rec, "codes")
		records = append(records, map[string]any{
			"id":            edbID,
			"description":   desc,
			"datePublished": pubDate,
			"author":        author,
			"type":          exType,
			"platform":      platform,
			"codes":         codes,
		})
		rows = append(rows, []string{
			"`EDB-" + edbID + "`",
			wave3SecFirstNonEmpty(pubDate, "-"),
			wave3SecFirstNonEmpty(platform, "-"),
			wave3SecFirstNonEmpty(exType, "-"),
			wave3SecFirstNonEmpty(codes, "-"),
			desc,
		})
	}
	if len(records) == 0 {
		return nil, false
	}
	title := "Exploit-DB Exploits CSV Index"
	trunc := totalParsed > len(records) || len(rawBody) >= 2000000 || !strings.HasSuffix(rawBody, "\n")
	var md strings.Builder
	md.WriteString("# " + title + "\n\n")
	md.WriteString(fmt.Sprintf("- **Returned Exploits**: %d\n\n", len(records)))
	md.WriteString(formatDeclarativeGFMTable([]string{"EDB-ID", "Published", "Platform", "Type", "Codes/CVEs", "Title"}, rows))
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  md.String(),
		Records:   records,
		Total:     wave3SecIntPtr(totalParsed),
		Returned:  wave3SecIntPtr(len(records)),
		Truncated: wave3SecBoolPtr(trunc),
	}, true
}

func wave3SecExtractExploitDBHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	rawTitle := extractTitleLinearQuick(rawHTML)
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawTitle)), "exploit database - exploits") &&
		!strings.Contains(probeLower, "edb-id") && !strings.Contains(probeLower, "<code") && !strings.Contains(probeLower, "<pre") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave3SecMaxHTMLBytes)
	title := wave3SecExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	edbID := ""
	if m := wave3SecRxEDBID.FindStringSubmatch(baseURL + " " + rawHTML); len(m) >= 2 {
		edbID = m[1]
	}
	cves := wave3SecExtractCVEs(rawHTML, 10)
	mainDoc := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           false,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	snippet := ""
	if pm := wave3SecRxPreCode.FindStringSubmatch(rawHTML); len(pm) >= 2 {
		rawCode := wave3SecFirstNonEmpty(pm[1], pm[2])
		cleanCode := strings.TrimSpace(stdhtml.UnescapeString(wave3SecRxHTMLTag.ReplaceAllString(rawCode, "")))
		if len(cleanCode) > wave3SecMaxSnippetByte {
			cleanCode = truncateUTF8SafeFullDocGo(cleanCode, wave3SecMaxSnippetByte) + "\n..."
		}
		snippet = cleanCode
	}
	bodyMD := strings.TrimSpace(mainDoc.Markdown)
	if bodyMD == "" && snippet == "" {
		return nil
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if edbID != "" {
		md.WriteString("- **EDB-ID**: `" + edbID + "`\n")
	}
	if len(cves) > 0 {
		md.WriteString("- **CVEs**: `" + strings.Join(cves, "`, `") + "`\n")
	}
	md.WriteString("\n")
	if bodyMD != "" {
		md.WriteString(bodyMD + "\n\n")
	}
	if snippet != "" && !strings.Contains(bodyMD, snippet[:wave3SecMinInt(len(snippet), 64)]) {
		md.WriteString("## Exploit Snippet\n\n```\n" + snippet + "\n```\n")
	}
	rec := map[string]any{"title": title, "url": baseURL}
	if edbID != "" {
		rec["edbId"] = edbID
	}
	if len(cves) > 0 {
		rec["cves"] = cves
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3SecExtractMetaDesc(rawHTML),
		Markdown:    md.String(),
		Records:     []map[string]any{rec},
	}
}

func wave3SecMinInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ── #324 Certificate Transparency (Cert Spotter + crt.sh JSON/HTML) ──────────────────────────────

func wave3SecFormatCertTransparencyJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if obj, isObj := parsed.(map[string]any); isObj {
		if wave3SecIsGenericJSONError(obj) {
			return nil, false
		}
		return nil, false
	}
	arr, ok := parsed.([]any)
	if !ok || len(arr) == 0 {
		return nil, false
	}

	var records []map[string]any
	var rows [][]string
	for _, rawIt := range arr {
		if len(records) >= wave3SecMaxRecords {
			break
		}
		im, okM := rawIt.(map[string]any)
		if !okM {
			continue
		}
		id := wave3SecPlain(im["id"], 48)
		notBefore := wave3SecNormalizeDate(wave3SecStringVal(im["not_before"]))
		notAfter := wave3SecNormalizeDate(wave3SecStringVal(im["not_after"]))

		// Cert Spotter format vs crt.sh format
		var dnsNames []string
		if dArr, okD := im["dns_names"].([]any); okD {
			for _, rd := range dArr {
				if ds := wave3SecPlain(rd, 120); ds != "" && len(dnsNames) < 8 {
					dnsNames = append(dnsNames, ds)
				}
			}
		}
		commonName := wave3SecPlain(im["common_name"], 120)
		nameVal := wave3SecPlain(im["name_value"], 200)
		if len(dnsNames) == 0 && nameVal != "" {
			for _, part := range strings.Split(nameVal, "\n") {
				if p := strings.TrimSpace(part); p != "" && len(dnsNames) < 8 {
					dnsNames = append(dnsNames, p)
				}
			}
		}
		if len(dnsNames) == 0 && commonName != "" {
			dnsNames = append(dnsNames, commonName)
		}
		if id == "" && len(dnsNames) == 0 {
			continue
		}
		issuer := wave3SecPlain(im["issuer_name"], 140)
		if issuer == "" {
			if issMap, okIM := im["issuer"].(map[string]any); okIM {
				issuer = wave3SecPlain(issMap["name"], 140)
			}
		}
		certSHA := wave3SecPlain(im["cert_sha256"], 80)
		serial := wave3SecPlain(im["serial_number"], 80)
		revoked := ""
		if rBool, okRB := im["revoked"].(bool); okRB {
			if rBool {
				revoked = "true"
			} else {
				revoked = "false"
			}
		}
		rec := map[string]any{
			"id":        id,
			"dnsNames":  dnsNames,
			"notBefore": notBefore,
			"notAfter":  notAfter,
		}
		if issuer != "" {
			rec["issuer"] = issuer
		}
		if certSHA != "" {
			rec["certSha256"] = certSHA
		}
		if serial != "" {
			rec["serialNumber"] = serial
		}
		if revoked != "" {
			rec["revoked"] = revoked == "true"
		}
		records = append(records, rec)
		rows = append(rows, []string{
			wave3SecFirstNonEmpty(id, "-"),
			wave3SecFirstNonEmpty(strings.Join(dnsNames, ", "), "-"),
			wave3SecFirstNonEmpty(notBefore, "-"),
			wave3SecFirstNonEmpty(notAfter, "-"),
			wave3SecFirstNonEmpty(issuer, "-"),
		})
	}
	if len(records) == 0 {
		return nil, false
	}

	title := "Certificate Transparency Log Issuances"
	if u, err := url.Parse(origURL); err == nil {
		if dom := wave3SecFirstNonEmpty(u.Query().Get("domain"), u.Query().Get("q")); dom != "" {
			title = fmt.Sprintf("Certificate Transparency — %s", SanitizeSchemaPlainField(dom, 120))
		}
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	md.WriteString(fmt.Sprintf("- **Total Issuances**: %d\n- **Returned**: %d\n\n", len(arr), len(records)))
	md.WriteString(formatDeclarativeGFMTable([]string{"ID", "DNS Names", "Not Before", "Not After", "Issuer"}, rows))
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  md.String(),
		Records:   records,
		Total:     wave3SecIntPtr(len(arr)),
		Returned:  wave3SecIntPtr(len(records)),
		Truncated: wave3SecBoolPtr(len(arr) > len(records)),
	}, true
}

func wave3SecExtractCertTransparencyHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := asciiLowerExtractString(rawHTML)
	if strings.Contains(lower, "none found") || strings.Contains(lower, "no certificates found") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave3SecMaxHTMLBytes)
	tblMD, rows := wave3SecExtractTableBlock(doc, "table", wave3SecMaxRecords)
	if tblMD == "" || len(rows) == 0 {
		return nil
	}
	title := wave3SecFirstNonEmpty(wave3SecExtractTitle(doc, rawHTML), "crt.sh Certificate Search")
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + tblMD,
		Total:       wave3SecIntPtr(len(rows)),
		Returned:    wave3SecIntPtr(len(rows)),
	}
}

// ── #325 RDAP (RFC 9083 + IANA Bootstrap JSON) ───────────────────────────────────────────────────

func wave3SecFormatRDAPBootstrapJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3SecIsGenericJSONError(obj) {
		return nil, false
	}
	services, okS := obj["services"].([]any)
	if !okS || len(services) == 0 {
		return nil, false
	}
	title := wave3SecFirstNonEmpty(wave3SecPlain(obj["description"], 180), "IANA RDAP Bootstrap Registry")
	pub := wave3SecNormalizeDate(wave3SecStringVal(obj["publication"]))
	ver := wave3SecPlain(obj["version"], 24)

	var records []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, rs := range services {
		if len(records) >= wave3SecMaxRecords {
			break
		}
		pair, okP := rs.([]any)
		if !okP || len(pair) < 2 {
			continue
		}
		keysAny, _ := pair[0].([]any)
		urlsAny, _ := pair[1].([]any)
		var keys, urls []string
		for _, k := range keysAny {
			if ks := wave3SecPlain(k, 64); ks != "" && len(keys) < 10 {
				keys = append(keys, ks)
			}
		}
		for _, u := range urlsAny {
			if us := SanitizeSchemaHTTPSURL(wave3SecStringVal(u), origURL); us != "" {
				urls = append(urls, us)
				if len(links) < 25 {
					wave3SecAddLink(&links, seen, us, origURL)
				}
			}
		}
		if len(keys) == 0 || len(urls) == 0 {
			continue
		}
		records = append(records, map[string]any{
			"prefixes": keys,
			"rdapUrls": urls,
		})
		rows = append(rows, []string{
			strings.Join(keys, ", "),
			strings.Join(urls, ", "),
		})
	}
	if len(records) == 0 {
		return nil, false
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if ver != "" {
		md.WriteString("- **Bootstrap Version**: `" + ver + "`\n")
	}
	if pub != "" {
		md.WriteString("- **Publication**: " + pub + "\n")
	}
	md.WriteString(fmt.Sprintf("- **Total Service Entries**: %d\n\n", len(services)))
	md.WriteString(formatDeclarativeGFMTable([]string{"Keys / Prefixes", "RDAP Base URLs"}, rows))
	return &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: pub,
		Markdown:      md.String(),
		Links:         links,
		Records:       records,
		Total:         wave3SecIntPtr(len(services)),
		Returned:      wave3SecIntPtr(len(records)),
		Truncated:     wave3SecBoolPtr(len(services) > len(records)),
	}, true
}

func wave3SecExtractVCardField(vcardAny any) (org, email string) {
	outer, ok := vcardAny.([]any)
	if !ok || len(outer) < 2 {
		return "", ""
	}
	props, okP := outer[1].([]any)
	if !okP {
		return "", ""
	}
	for _, rp := range props {
		prop, okPr := rp.([]any)
		if !okPr || len(prop) < 4 {
			continue
		}
		pname := strings.ToLower(wave3SecPlain(prop[0], 24))
		pval := wave3SecPlain(prop[3], 120)
		if (pname == "fn" || pname == "org") && org == "" && pval != "" {
			org = pval
		}
		if pname == "email" && email == "" && pval != "" {
			email = pval
		}
	}
	return org, email
}

func wave3SecFormatRDAPJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3SecIsGenericJSONError(obj) {
		return nil, false
	}
	if errCode, okEC := wave3SecFloatVal(obj["errorCode"]); okEC && errCode >= 400 {
		return nil, false
	}
	objClass := strings.ToLower(wave3SecPlain(obj["objectClassName"], 48))
	switch objClass {
	case "domain", "ip network", "autnum", "entity", "nameserver":
	default:
		if obj["rdapConformance"] == nil {
			return nil, false
		}
	}

	handle := wave3SecPlain(obj["handle"], 80)
	ldhName := wave3SecPlain(obj["ldhName"], 160)
	name := wave3SecPlain(obj["name"], 160)
	country := wave3SecPlain(obj["country"], 16)
	startAddr := wave3SecPlain(obj["startAddress"], 64)
	endAddr := wave3SecPlain(obj["endAddress"], 64)
	startAut := wave3SecPlain(obj["startAutnum"], 24)
	endAut := wave3SecPlain(obj["endAutnum"], 24)
	port43 := wave3SecPlain(obj["port43"], 120)

	var statuses []string
	if stArr, okS := obj["status"].([]any); okS {
		for _, rs := range stArr {
			if ss := wave3SecPlain(rs, 48); ss != "" {
				statuses = append(statuses, ss)
			}
		}
	}

	var events [][]string
	if evArr, okE := obj["events"].([]any); okE {
		for _, re := range evArr {
			em, okEM := re.(map[string]any)
			if !okEM {
				continue
			}
			act := wave3SecPlain(em["eventAction"], 48)
			dt := wave3SecNormalizeDate(wave3SecStringVal(em["eventDate"]))
			if act != "" && dt != "" {
				events = append(events, []string{act, dt})
			}
		}
	}

	var nameservers []string
	if nsArr, okNS := obj["nameservers"].([]any); okNS {
		for _, rns := range nsArr {
			if nsm, okNSM := rns.(map[string]any); okNSM {
				if n := wave3SecPlain(nsm["ldhName"], 120); n != "" {
					nameservers = append(nameservers, n)
				}
			}
		}
	}

	var entityRows [][]string
	if entArr, okEN := obj["entities"].([]any); okEN {
		for _, ren := range entArr {
			if len(entityRows) >= 15 {
				break
			}
			enm, okENM := ren.(map[string]any)
			if !okENM {
				continue
			}
			eh := wave3SecPlain(enm["handle"], 64)
			var roles []string
			if rArr, okR := enm["roles"].([]any); okR {
				for _, rr := range rArr {
					if rs := wave3SecPlain(rr, 32); rs != "" {
						roles = append(roles, rs)
					}
				}
			}
			org, email := wave3SecExtractVCardField(enm["vcardArray"])
			entityRows = append(entityRows, []string{
				wave3SecFirstNonEmpty(eh, "-"),
				wave3SecFirstNonEmpty(strings.Join(roles, ", "), "-"),
				wave3SecFirstNonEmpty(org, "-"),
				wave3SecFirstNonEmpty(email, "-"),
			})
		}
	}

	subject := wave3SecFirstNonEmpty(ldhName, name, handle)
	if startAut != "" {
		subject = "AS" + startAut
		if endAut != "" && endAut != startAut {
			subject = fmt.Sprintf("AS%s–AS%s", startAut, endAut)
		}
	}
	if subject == "" && startAddr != "" {
		subject = startAddr
	}
	if subject == "" {
		return nil, false
	}

	title := fmt.Sprintf("RDAP (%s) — %s", wave3SecFirstNonEmpty(objClass, "object"), subject)
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if handle != "" {
		md.WriteString("- **Handle**: `" + handle + "`\n")
	}
	if objClass != "" {
		md.WriteString("- **Object Class**: `" + objClass + "`\n")
	}
	if startAddr != "" && endAddr != "" {
		md.WriteString("- **IP Range**: `" + startAddr + " - " + endAddr + "`\n")
	}
	if name != "" && name != subject {
		md.WriteString("- **Network / Name**: " + name + "\n")
	}
	if country != "" {
		md.WriteString("- **Country**: `" + country + "`\n")
	}
	if len(statuses) > 0 {
		md.WriteString("- **Status**: `" + strings.Join(statuses, "`, `") + "`\n")
	}
	if len(nameservers) > 0 {
		md.WriteString("- **Nameservers**: `" + strings.Join(nameservers, "`, `") + "`\n")
	}
	if port43 != "" {
		md.WriteString("- **WHOIS Server**: `" + port43 + "`\n")
	}
	if len(events) > 0 {
		md.WriteString("\n## Events\n\n" + formatDeclarativeGFMTable([]string{"Event", "Date"}, events))
	}
	if len(entityRows) > 0 {
		md.WriteString("\n## Entities\n\n" + formatDeclarativeGFMTable([]string{"Handle", "Roles", "Organization", "Email"}, entityRows))
	}

	rec := map[string]any{
		"objectClassName": objClass,
		"handle":          handle,
		"subject":         subject,
		"status":          statuses,
	}
	if len(nameservers) > 0 {
		rec["nameservers"] = nameservers
	}
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md.String(),
		Records:  []map[string]any{rec},
		Total:    wave3SecIntPtr(1),
		Returned: wave3SecIntPtr(1),
	}, true
}

// ── #326 BGP & ASN (RIPEstat JSON + bgp.he.net <= 1 MiB HTML) ────────────────────────────────────

func wave3SecFormatBGPASNRipeJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave3SecIsGenericJSONError(obj) {
		return nil, false
	}
	if st := strings.ToLower(wave3SecPlain(obj["status"], 24)); st != "" && st != "ok" {
		return nil, false
	}
	data, okD := obj["data"].(map[string]any)
	if !okD || len(data) == 0 {
		return nil, false
	}

	resource := wave3SecPlain(data["resource"], 64)
	holder := wave3SecPlain(data["holder"], 180)
	asType := wave3SecPlain(data["type"], 32)
	announced := wave3SecPlain(data["announced"], 16)
	blockMap, _ := data["block"].(map[string]any)
	blockRes := wave3SecPlain(blockMap["resource"], 64)
	blockName := wave3SecPlain(blockMap["name"], 120)
	blockDesc := wave3SecPlain(blockMap["desc"], 160)

	var records []map[string]any
	var prefixRows [][]string
	if prefixes, okP := data["prefixes"].([]any); okP && len(prefixes) > 0 {
		for _, rp := range prefixes {
			if len(records) >= wave3SecMaxRecords {
				break
			}
			pm, okPM := rp.(map[string]any)
			if !okPM {
				continue
			}
			pfx := wave3SecPlain(pm["prefix"], 64)
			if pfx == "" {
				continue
			}
			records = append(records, map[string]any{
				"resource": resource,
				"prefix":   pfx,
			})
			prefixRows = append(prefixRows, []string{"`" + pfx + "`"})
		}
	}

	if len(records) == 0 && (resource != "" || holder != "") {
		rec := map[string]any{
			"resource": resource,
			"holder":   holder,
		}
		if announced != "" {
			rec["announced"] = announced == "true"
		}
		if blockName != "" {
			rec["rir"] = blockName
		}
		records = append(records, rec)
	}
	if len(records) == 0 {
		return nil, false
	}

	asnLabel := resource
	if asnLabel != "" && !strings.HasPrefix(strings.ToUpper(asnLabel), "AS") && asType == "as" {
		asnLabel = "AS" + asnLabel
	}
	title := wave3SecFirstNonEmpty(asnLabel, "RIPEstat BGP ASN")
	if holder != "" {
		title = fmt.Sprintf("%s — %s", title, holder)
	}

	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if resource != "" {
		md.WriteString("- **Resource**: `" + asnLabel + "`\n")
	}
	if holder != "" {
		md.WriteString("- **Holder**: " + holder + "\n")
	}
	if announced != "" {
		md.WriteString("- **Announced**: `" + announced + "`\n")
	}
	if blockName != "" || blockRes != "" {
		md.WriteString("- **Allocation Block**: " + wave3SecFirstNonEmpty(blockName, blockRes))
		if blockDesc != "" {
			md.WriteString(" (" + blockDesc + ")")
		}
		md.WriteString("\n")
	}
	if len(prefixRows) > 0 {
		md.WriteString("\n## Announced Prefixes\n\n" + formatDeclarativeGFMTable([]string{"Prefix"}, prefixRows))
	}

	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md.String(),
		Records:  records,
		Total:    wave3SecIntPtr(len(records)),
		Returned: wave3SecIntPtr(len(records)),
	}, true
}

func wave3SecIsASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func wave3SecContainsWordPhraseASCII(s, lowerNeedle string) bool {
	nLen := len(lowerNeedle)
	if nLen == 0 || len(s) < nLen {
		return false
	}
	pos := 0
	for pos <= len(s)-nLen {
		rel := indexFoldASCIIExtract(s[pos:], lowerNeedle)
		if rel < 0 {
			return false
		}
		idx := pos + rel
		end := idx + nLen
		leftOK := idx == 0 || !wave3SecIsASCIIAlphaNum(s[idx-1])
		rightOK := end == len(s) || !wave3SecIsASCIIAlphaNum(s[end])
		if leftOK && rightOK {
			return true
		}
		pos = idx + 1
	}
	return false
}

func wave3SecExtractBGPHEHTML(rawHTML, _ /* probeLower */, baseURL, extractorID string) *DeclarativePostFetchResult {
	if wave3SecContainsWordPhraseASCII(rawHTML, "invalid as") ||
		wave3SecContainsWordPhraseASCII(rawHTML, "not a valid asn") ||
		indexFoldASCIIExtract(rawHTML, "could not find") >= 0 {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave3SecBGPHEMaxBytes)
	title := wave3SecExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	asn := ""
	if m := wave3SecRxASN.FindString(title + " " + baseURL); m != "" {
		asn = strings.ToUpper(m)
	}
	asInfoMD := ""
	if doc != nil {
		if asInfoNode := doc.First("#asinfo"); asInfoNode != nil {
			asInfoMD = wave3SecFragToMD(asInfoNode.HTML(), baseURL)
		}
	}
	tblMD, rows := wave3SecExtractTableBlock(doc, "table", wave3SecMaxRecords)
	if asInfoMD == "" && tblMD == "" {
		mainDoc := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
			BaseURL:                 baseURL,
			OnlyMainContent:         true,
			IncludeImages:           false,
			SkipUniversalExtractors: true,
			SkipPlainText:           true,
		})
		if strings.TrimSpace(mainDoc.Markdown) == "" {
			return nil
		}
		asInfoMD = strings.TrimSpace(mainDoc.Markdown)
	}

	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if asn != "" {
		md.WriteString("- **ASN**: `" + asn + "`\n\n")
	}
	if asInfoMD != "" {
		md.WriteString("## AS Information\n\n" + asInfoMD + "\n\n")
	}
	if tblMD != "" {
		md.WriteString("## Prefixes & Peers\n\n" + tblMD)
	}
	rec := map[string]any{"title": title, "url": baseURL}
	if asn != "" {
		rec["asn"] = asn
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3SecExtractMetaDesc(rawHTML),
		Markdown:    md.String(),
		Records:     []map[string]any{rec},
		Total:       wave3SecIntPtr(wave3SecMaxInt(1, len(rows))),
		Returned:    wave3SecIntPtr(wave3SecMaxInt(1, len(rows))),
	}
}

func wave3SecMaxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
