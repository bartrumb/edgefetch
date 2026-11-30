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
	"sort"
	"strconv"
	"strings"
)

const (
	wave3K2MaxHTMLBytes    = 2 * 1024 * 1024
	wave3K2MaxJSONBytes    = 4 * 1024 * 1024
	wave3K2MaxTextBytes    = 4 * 1024 * 1024
	wave3K2MaxRecords      = 25
	wave3K2MaxHPTLocations = 50
)

var (
	wave3K2RxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|406|page\s+not\s+found|not\s+found|not\s+acceptable|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|403\s+forbidden|forbidden|403\s+error|error\s+403)(?:\b|$)`)
	wave3K2RxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|system\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3K2RxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3K2RxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|cms\s+medicaid\s+data|medicaid\.gov|sba\s+small\s+business\s+search|usps\s+developer\s+portal|va\.gov|healthcare\.gov)$`)
	wave3K2RxHTMLTag       = newLazyRegexp(`<[^>]+>`)
	wave3K2RxSpaceCollapse = newLazyRegexp(`[ \t\r\n]+`)
	wave3K2RxHref          = newLazyRegexp(`(?i)<a\b[^>]*\bhref\s*=\s*["']([^"'#][^"']*)["'][^>]*>(.*?)</a>`)
	wave3K2RxGAOID         = newLazyRegexp(`(?i)\bGAO-\d{2}-\d{4,7}[A-Z]?\b`)
	wave3K2RxPubID         = newLazyRegexp(`(?i)/publication/(\d+)`)
	wave3K2RxCRSID         = newLazyRegexp(`(?i)\b([A-Z]{1,3}\d{4,6})\b`)
	wave3K2RxISODate       = newLazyRegexp(`\b(\d{4}-\d{2}-\d{2})\b`)
)

// registerBuiltinHTMLModesWave3RegulatorsHealth registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3RegulatorsHealth() {
	for _, mode := range []string{
		"gao_reports_html",
		"cbo_html",
		"everycrs_html",
		"gov_wp_newsroom_html",
		"gsa_site_scanning_html",
		"va_facilities_html",
		"healthcare_gov_html",
		"cms_price_transparency_html",
		"medicaid_nadac_html",
		"usps_docs_html",
		"sba_dsbs_loans_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3RegulatorsHealthRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3RegulatorsHealthHTMLMode reports whether mode is one of the Category K Part 2 HTML extractors (#289-#300).
func IsWave3RegulatorsHealthHTMLMode(mode string) bool {
	switch mode {
	case "gao_reports_html",
		"cbo_html",
		"everycrs_html",
		"gov_wp_newsroom_html",
		"gsa_site_scanning_html",
		"va_facilities_html",
		"healthcare_gov_html",
		"cms_price_transparency_html",
		"medicaid_nadac_html",
		"usps_docs_html",
		"sba_dsbs_loans_html":
		return true
	default:
		return false
	}
}

// IsWave3RegulatorsHealthJSONMode reports whether mode is one of the Category K Part 2 JSON formatters (#291-#300).
func IsWave3RegulatorsHealthJSONMode(mode string) bool {
	switch mode {
	case "everycrs_json",
		"gov_wp_posts_json",
		"gsa_site_scanning_json",
		"va_facilities_json",
		"healthcare_marketplace_json",
		"cms_mrf_json",
		"medicaid_nadac_json",
		"usps_addresses_json",
		"carrier_tracking_json",
		"sba_dkan_json":
		return true
	default:
		return false
	}
}

// IsWave3RegulatorsHealthTextMode reports whether mode is one of the Category K Part 2 text/RSS/CSV formatters (#289-#291, #296).
func IsWave3RegulatorsHealthTextMode(mode string) bool {
	switch mode {
	case "gao_rss_xml",
		"cbo_rss_xml",
		"everycrs_csv",
		"cms_hpt_txt",
		"cms_mrf_csv":
		return true
	default:
		return false
	}
}

func wave3K2DefaultExtractorID(mode string) string {
	switch mode {
	case "gao_reports_html", "gao_rss_xml":
		return "gao-reports"
	case "cbo_html", "cbo_rss_xml":
		return "cbo"
	case "everycrs_html", "everycrs_json", "everycrs_csv":
		return "everycrsreport"
	case "gov_wp_newsroom_html", "gov_wp_posts_json":
		return "gov-wordpress-newsrooms"
	case "gsa_site_scanning_html", "gsa_site_scanning_json":
		return "gsa-site-scanning"
	case "va_facilities_html", "va_facilities_json":
		return "va-lighthouse-facilities"
	case "healthcare_gov_html", "healthcare_marketplace_json":
		return "healthcare-gov-marketplace"
	case "cms_price_transparency_html", "cms_hpt_txt", "cms_mrf_json", "cms_mrf_csv":
		return "cms-price-transparency"
	case "medicaid_nadac_html", "medicaid_nadac_json":
		return "medicaid-nadac"
	case "usps_docs_html", "usps_addresses_json":
		return "usps-addresses"
	case "carrier_tracking_json":
		return "carrier-tracking-official"
	case "sba_dsbs_loans_html", "sba_dkan_json":
		return "sba-dsbs-loans"
	default:
		return ""
	}
}

// Wave3RegulatorsHealthRunHTML executes a Category K Part 2 HTML extractor (#289-#300).
func Wave3RegulatorsHealthRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3RegulatorsHealthHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3K2MaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3K2MaxHTMLBytes)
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
	if !wave3K2MatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if wave3K2HasCommonNegativeShell(rawHTML, probeLower, urlLower) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3K2DefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "gao_reports_html":
		res = wave3K2ExtractGAOHTML(rawHTML, probeLower, baseURL, extractorID)
	case "cbo_html":
		res = wave3K2ExtractCBOHTML(rawHTML, probeLower, baseURL, extractorID)
	case "everycrs_html":
		res = wave3K2ExtractEveryCRSHTML(rawHTML, probeLower, baseURL, extractorID)
	case "gov_wp_newsroom_html":
		res = wave3K2ExtractGovWPHTML(rawHTML, probeLower, baseURL, extractorID)
	case "gsa_site_scanning_html":
		res = wave3K2ExtractGSAHTML(rawHTML, probeLower, baseURL, extractorID)
	case "va_facilities_html":
		res = wave3K2ExtractVAFacilitiesHTML(rawHTML, probeLower, baseURL, extractorID)
	case "healthcare_gov_html":
		res = wave3K2ExtractHealthcareGovHTML(rawHTML, probeLower, baseURL, extractorID)
	case "cms_price_transparency_html":
		res = wave3K2ExtractCMSPriceHTML(rawHTML, probeLower, baseURL, extractorID)
	case "medicaid_nadac_html":
		res = wave3K2ExtractMedicaidHTML(rawHTML, probeLower, baseURL, extractorID)
	case "usps_docs_html":
		res = wave3K2ExtractUSPSDocsHTML(rawHTML, probeLower, baseURL, extractorID)
	case "sba_dsbs_loans_html":
		res = wave3K2ExtractSBADSBSHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return res
}

// RunWave3RegulatorsHealthHTMLMode executes a Category K Part 2 HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3RegulatorsHealthHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3RegulatorsHealthRunHTML(mode, rawHTML, baseURL, wave3K2DefaultExtractorID(mode))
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

// FormatWave3RegulatorsHealthJSONDoc formats a Category K Part 2 JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3RegulatorsHealthJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3RegulatorsHealthJSONMode(mode) || len(raw) == 0 || len(raw) > wave3K2MaxJSONBytes {
		return nil, false
	}

	// #296 cms_mrf_json must detect ZIP (PK\x03\x04) and gzip (\x1f\x8b) magic bytes before JSON parsing.
	if mode == "cms_mrf_json" {
		if archFmt := wave3K2DetectArchiveFormat(raw); archFmt != "" {
			doc := wave3K2FormatCMSArchiveDoc(archFmt, len(raw), origURL)
			return wave3K2FinalizeDoc(doc), true
		}
		doc, handled := wave3K2FormatCMSMRFJSON(raw, origURL)
		if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
			return nil, false
		}
		return wave3K2FinalizeDoc(doc), true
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
	case "everycrs_json":
		doc, handled = wave3K2FormatEveryCRSJSON(parsed, origURL)
	case "gov_wp_posts_json":
		doc, handled = wave3K2FormatGovWPPostsJSON(parsed, origURL)
	case "gsa_site_scanning_json":
		doc, handled = wave3K2FormatGSASiteScanningJSON(parsed, origURL)
	case "va_facilities_json":
		doc, handled = wave3K2FormatVAFacilitiesJSON(parsed, origURL)
	case "healthcare_marketplace_json":
		doc, handled = wave3K2FormatHealthcareMarketplaceJSON(parsed, origURL)
	case "medicaid_nadac_json":
		doc, handled = wave3K2FormatMedicaidDKANJSON(parsed, origURL, "Medicaid NADAC Data")
	case "usps_addresses_json":
		doc, handled = wave3K2FormatUSPSAddressesJSON(parsed, origURL)
	case "carrier_tracking_json":
		doc, handled = wave3K2FormatCarrierTrackingJSON(parsed, origURL)
	case "sba_dkan_json":
		doc, handled = wave3K2FormatMedicaidDKANJSON(parsed, origURL, "SBA Open Data (DKAN)")
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3K2FinalizeDoc(doc), true
}

// FormatWave3RegulatorsHealthJSONMode formats a Category K Part 2 JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3RegulatorsHealthJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3RegulatorsHealthJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3RegulatorsHealthTextDoc formats a Category K Part 2 text/RSS/CSV payload into DeclarativeFormattedDoc.
func FormatWave3RegulatorsHealthTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3RegulatorsHealthTextMode(mode) || len(rawBody) == 0 || len(rawBody) > wave3K2MaxTextBytes {
		return nil, false
	}

	if mode == "cms_mrf_csv" {
		if archFmt := wave3K2DetectArchiveFormat([]byte(rawBody)); archFmt != "" {
			doc := wave3K2FormatCMSArchiveDoc(archFmt, len(rawBody), origURL)
			return wave3K2FinalizeDoc(doc), true
		}
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "gao_rss_xml":
		doc, handled = wave3K2FormatRSSXML(rawBody, origURL, "GAO Reports & Testimonies")
	case "cbo_rss_xml":
		doc, handled = wave3K2FormatRSSXML(rawBody, origURL, "Congressional Budget Office (CBO)")
	case "everycrs_csv":
		doc, handled = wave3K2FormatEveryCRSCSV(rawBody, origURL)
	case "cms_hpt_txt":
		doc, handled = wave3K2FormatCMSHPTTxt(rawBody, origURL)
	case "cms_mrf_csv":
		doc, handled = wave3K2FormatCMSMRFCSV(rawBody, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3K2FinalizeDoc(doc), true
}

// FormatWave3RegulatorsHealthTextMode formats a Category K Part 2 text payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3RegulatorsHealthTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3RegulatorsHealthTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// ── Prefilters & Common Negative Shell Guards ───────────────────────────────────────────────────

func wave3K2MatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "gao_reports_html":
		return strings.Contains(urlLower, "gao.gov") ||
			strings.Contains(probeLower, "page-node-type-product") ||
			strings.Contains(probeLower, "gao-uswds") ||
			strings.Contains(probeLower, "what gao found") ||
			strings.Contains(probeLower, "u.s. government accountability office")
	case "cbo_html":
		return strings.Contains(urlLower, "cbo.gov") ||
			strings.Contains(probeLower, "congressional budget office") ||
			strings.Contains(probeLower, "cbo-")
	case "everycrs_html":
		return strings.Contains(urlLower, "everycrsreport.com") ||
			strings.Contains(probeLower, "everycrsreport") ||
			strings.Contains(probeLower, "every crs report") ||
			strings.Contains(probeLower, "crsreports.congress.gov")
	case "gov_wp_newsroom_html":
		if strings.Contains(probeLower, "woocommerce") || strings.Contains(probeLower, "wc-block") || strings.Contains(probeLower, "wc-ajax") {
			return false
		}
		return strings.Contains(probeLower, "wp-content") ||
			strings.Contains(probeLower, "wp-block-") ||
			strings.Contains(probeLower, "wp-json") ||
			strings.Contains(probeLower, "yoast") ||
			strings.Contains(urlLower, "whitehouse.gov") ||
			strings.Contains(urlLower, "news.va.gov") ||
			strings.Contains(urlLower, "nasa.gov")
	case "gsa_site_scanning_html":
		return strings.Contains(probeLower, "site-scanning") ||
			strings.Contains(probeLower, "site scanning") ||
			strings.Contains(probeLower, "api.gsa.gov") ||
			strings.Contains(urlLower, "open.gsa.gov")
	case "va_facilities_html":
		return strings.Contains(urlLower, "va.gov") ||
			strings.Contains(probeLower, "va facilities") ||
			strings.Contains(probeLower, "veterans affairs") ||
			strings.Contains(probeLower, "lighthouse")
	case "healthcare_gov_html":
		return strings.Contains(urlLower, "healthcare.gov") ||
			strings.Contains(probeLower, "healthcare.gov") ||
			strings.Contains(probeLower, "health insurance marketplace")
	case "cms_price_transparency_html":
		return strings.Contains(probeLower, "cms-hpt.txt") ||
			strings.Contains(probeLower, "standardcharges") ||
			strings.Contains(probeLower, "45 cfr 180") ||
			strings.Contains(probeLower, "transparency in coverage") ||
			(strings.Contains(probeLower, "price transparency") &&
				(strings.Contains(probeLower, "machine-readable") || strings.Contains(probeLower, "machine readable") || strings.Contains(probeLower, "mrf")))
	case "medicaid_nadac_html":
		return strings.Contains(urlLower, "data.medicaid.gov") ||
			strings.Contains(probeLower, "nadac") ||
			strings.Contains(probeLower, "medicaid")
	case "usps_docs_html":
		return strings.Contains(urlLower, "developers.usps.com") ||
			strings.Contains(probeLower, "usps") ||
			strings.Contains(probeLower, "addresses/v3")
	case "sba_dsbs_loans_html":
		return strings.Contains(urlLower, "sba.gov") ||
			strings.Contains(probeLower, "sba open data") ||
			strings.Contains(probeLower, "small business administration") ||
			strings.Contains(probeLower, "dkan")
	default:
		return false
	}
}

func wave3K2IsNegativeURL(urlLower string) bool {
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

func wave3K2IsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave3K2RxNotFoundTitle.MatchString(t) ||
		wave3K2RxMaintTitle.MatchString(t) ||
		wave3K2RxErrorTitle.MatchString(t)
}

func wave3K2IsGenericTitle(title string) bool {
	return wave3K2RxGenericTitle.MatchString(strings.TrimSpace(title))
}

func wave3K2HasWAFOrChallengeMarkers(lower string) bool {
	for _, marker := range []string{
		"var dd=",
		"var dd =",
		"dd={'rt'",
		"geo.captcha-delivery.com",
		"captcha-delivery.com",
		"please enable js and disable any ad blocker",
		"cf-browser-verification",
		"cf-turnstile",
		"cf-mitigated",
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
		"<title>error 403</title>",
		"<title>not acceptable</title>",
		"window.kpsdk",
		"kp_uidz",
		"_incapsula_resource",
		"incapsula incident",
		"x-amzn-waf-action",
		"the requested url was rejected",
		"your support id is",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func wave3K2HasCommonNegativeShell(rawHTML, probeLower, urlLower string) bool {
	if wave3K2IsNegativeURL(urlLower) {
		return true
	}
	if wave3K2HasWAFOrChallengeMarkers(probeLower) {
		return true
	}
	title := extractTitleLinearQuick(rawHTML)
	if wave3K2IsNegativeTitle(title) {
		return true
	}
	hasSPAShell := wave3HasEmptyRootDivShell(rawHTML, probeLower, false) ||
		strings.Contains(probeLower, `<app-root></app-root>`)
	if !hasSPAShell && len(rawHTML) > 65536 && len(rawHTML) <= 262144 {
		tail := rawHTML[65400:]
		hasSPAShell = indexFoldASCIIExtract(tail, `<app-root></app-root>`) >= 0
	}
	hasTailRealMarkers := len(rawHTML) > 65536 &&
		(indexFoldASCIIExtract(rawHTML[65536:], "<h1") >= 0 ||
			indexFoldASCIIExtract(rawHTML[65536:], "<article") >= 0 ||
			indexFoldASCIIExtract(rawHTML[65536:], "<table") >= 0)
	if hasSPAShell &&
		!hasJSONLDScriptToken(rawHTML) &&
		!strings.Contains(probeLower, "<h1") &&
		!strings.Contains(probeLower, "<article") &&
		!strings.Contains(probeLower, "<table") &&
		!hasTailRealMarkers {
		return true
	}
	if len(rawHTML) < 4096 &&
		(strings.Contains(probeLower, "scheduled maintenance") ||
			strings.Contains(probeLower, "under maintenance") ||
			strings.Contains(probeLower, "system maintenance") ||
			strings.Contains(probeLower, "temporarily unavailable") ||
			strings.Contains(probeLower, "service unavailable")) {
		return true
	}
	return false
}

func wave3K2IsGenericJSONError(obj map[string]any) bool {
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
		if f, ok := wave3K2FloatVal(obj[k]); ok && f >= 400 {
			return true
		}
	}
	if code := wave3K2Plain(obj["code"], 80); strings.HasPrefix(code, "rest_") {
		return true
	}
	if msg := wave3K2Plain(obj["message"], 200); msg != "" && len(obj) <= 3 {
		lm := strings.ToLower(msg)
		if strings.Contains(lm, "unauthorized") || strings.Contains(lm, "not found") ||
			strings.Contains(lm, "no api key") || strings.Contains(lm, "invalid api key") ||
			strings.Contains(lm, "invalid_token") || strings.Contains(lm, "access token") ||
			strings.Contains(lm, "forbidden") || strings.Contains(lm, "api_key_missing") {
			return true
		}
	}
	return false
}

// ── Shared Formatting & DOM Helpers ─────────────────────────────────────────────────────────────

func wave3K2IntPtr(n int) *int    { return &n }
func wave3K2BoolPtr(b bool) *bool { return &b }

func wave3K2FinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave3K2MaxRecords {
		if doc.Total == nil {
			doc.Total = wave3K2IntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave3K2MaxRecords]
		doc.Returned = wave3K2IntPtr(len(doc.Records))
		doc.Truncated = wave3K2BoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return nil
}

func wave3K2CleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = wave3K2RxHTMLTag.ReplaceAllString(s, " ")
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
	}
	return strings.TrimSpace(wave3K2RxSpaceCollapse.ReplaceAllString(s, " "))
}

func wave3K2Plain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3K2StringVal(v), maxLen)
}

func wave3K2FirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3K2StringVal(v any) string {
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

func wave3K2FloatVal(v any) (float64, bool) {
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

func wave3K2Map(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func wave3K2Slice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func wave3K2AddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3K2ExtractH1(rawHTML string) string {
	inner, ok := findElementInnerLinearDeclHTML(rawHTML, "h1", nil, 0)
	if !ok {
		return ""
	}
	return wave3K2CleanText(inner)
}

func wave3K2ExtractMeta(rawHTML, key string) string {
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
				return wave3K2CleanText(content)
			}
		}
	}
	return ""
}

func wave3K2ExtractMainHTML(rawHTML, baseURL string) string {
	frag := ""
	for _, tag := range []string{"main", "article"} {
		if inner, ok := findElementInnerLinearDeclHTML(rawHTML, tag, nil, 0); ok && len(strings.TrimSpace(inner)) > 40 {
			frag = inner
			break
		}
	}
	if frag == "" {
		if body, ok := findElementInnerLinearDeclHTML(rawHTML, "body", nil, 0); ok {
			frag = body
		} else {
			frag = rawHTML
		}
	}
	doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           false,
		IsFragment:              true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return strings.TrimSpace(doc.Markdown)
}

func wave3K2FragToMD(frag, baseURL string) string {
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

func wave3K2ExtractLinks(frag, baseURL string, maxLinks int) []struct{ Text, URL string } {
	matches := wave3K2RxHref.FindAllStringSubmatch(frag, maxLinks*3)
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
		txt := wave3K2CleanText(m[2])
		if txt == "" {
			continue
		}
		seen[u] = true
		out = append(out, struct{ Text, URL string }{Text: txt, URL: u})
	}
	return out
}

func wave3K2JoinBullets(bullets []string) string {
	if len(bullets) == 0 {
		return ""
	}
	return strings.Join(bullets, "\n")
}

// ── #289 GAO Reports & #290 CBO RSS/HTML ────────────────────────────────────────────────────────

func wave3K2FormatRSSXML(rawBody, origURL, fallbackTitle string) (*DeclarativeFormattedDoc, bool) {
	lowerProbe := asciiLowerExtractString(rawBody)
	if len(lowerProbe) > 65536 {
		lowerProbe = lowerProbe[:65536]
	}
	if isLikelyHTMLSoft404(rawBody) || wave3K2HasWAFOrChallengeMarkers(lowerProbe) {
		return nil, false
	}
	if !strings.Contains(lowerProbe, "<rss") && !strings.Contains(lowerProbe, "<feed") && !strings.Contains(lowerProbe, "<channel") {
		return nil, false
	}

	itemTag := "item"
	if !strings.Contains(lowerProbe, "<item") && strings.Contains(lowerProbe, "<entry") {
		itemTag = "entry"
	}
	blocks := findAllLinearElementInnersGo(rawBody, itemTag, 200)
	if len(blocks) == 0 {
		return nil, false
	}

	head := rawBody
	if idx := indexFoldASCIIExtract(head, "<"+itemTag); idx > 0 {
		head = head[:idx]
	}
	feedTitle := SanitizeScrapedMeta(extractXMLTagTextGo(head, "title"))
	if feedTitle == "" {
		feedTitle = fallbackTitle
	}

	var rows [][]string
	var records []map[string]any
	var links []string
	seenLink := make(map[string]bool)

	for _, blk := range blocks {
		itemTitle := wave3K2CleanText(extractXMLTagTextGo(blk, "title"))
		itemLink := strings.TrimSpace(extractXMLTagTextGo(blk, "link"))
		if itemLink == "" {
			if open, ok := findOpenTagLinearDeclHTML(blk, "link", nil, 0); ok {
				if href, okH := getAttrValueLinearDeclHTML(open.attrStr, "href"); okH {
					itemLink = strings.TrimSpace(href)
				}
			}
		}
		if itemLink == "" {
			itemLink = strings.TrimSpace(extractXMLTagTextGo(blk, "guid"))
		}
		pubDate := wave3K2CleanText(wave3K2FirstNonEmpty(
			extractXMLTagTextGo(blk, "pubDate"),
			extractXMLTagTextGo(blk, "published"),
			extractXMLTagTextGo(blk, "updated"),
			extractXMLTagTextGo(blk, "dc:date"),
		))
		desc := wave3K2CleanText(wave3K2FirstNonEmpty(
			extractXMLTagTextGo(blk, "description"),
			extractXMLTagTextGo(blk, "summary"),
		))
		if itemTitle == "" && itemLink == "" {
			continue
		}
		safeLink := SanitizeSchemaHTTPSURL(itemLink, origURL)
		if safeLink != "" {
			wave3K2AddLink(&links, seenLink, safeLink, origURL)
		}

		if len(records) < wave3K2MaxRecords {
			rec := map[string]any{
				"title": itemTitle,
			}
			if pubDate != "" {
				rec["published"] = pubDate
			}
			if safeLink != "" {
				rec["url"] = safeLink
			}
			if desc != "" {
				rec["summary"] = sliceRunesMax(desc, 240)
			}
			if gaoID := wave3K2RxGAOID.FindString(itemTitle + " " + safeLink); gaoID != "" {
				rec["reportId"] = strings.ToUpper(gaoID)
			} else if pm := wave3K2RxPubID.FindStringSubmatch(safeLink); len(pm) > 1 {
				rec["publicationId"] = pm[1]
			}
			records = append(records, rec)

			titleCell := escapeDeclMarkdownBrackets(itemTitle)
			if safeLink != "" {
				titleCell = "[" + escapeDeclMarkdownBrackets(itemTitle) + "](" + safeLink + ")"
			}
			rows = append(rows, []string{titleCell, pubDate, sliceRunesMax(desc, 140)})
		}
	}

	if len(rows) == 0 {
		return nil, false
	}

	var md []string
	md = append(md, "# "+escapeDeclMarkdownBrackets(feedTitle))
	md = append(md, fmt.Sprintf("- **Feed Items**: %d", len(blocks)))
	md = append(md, formatDeclarativeGFMTable([]string{"Title", "Published", "Summary"}, rows))

	total := len(blocks)
	ret := len(records)
	trunc := total > ret
	return &DeclarativeFormattedDoc{
		Title:     feedTitle,
		Markdown:  strings.Join(md, "\n\n"),
		Links:     links,
		Records:   records,
		Total:     wave3K2IntPtr(total),
		Returned:  wave3K2IntPtr(ret),
		Truncated: wave3K2BoolPtr(trunc),
	}, true
}

func wave3K2ExtractGAOHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := wave3K2ExtractH1(rawHTML)
	ogTitle := wave3K2ExtractMeta(rawHTML, "og:title")
	rawTitle := extractTitleLinearQuick(rawHTML)
	title := wave3K2FirstNonEmpty(h1, ogTitle, rawTitle)
	title = strings.TrimSpace(strings.TrimSuffix(title, "| U.S. GAO"))
	title = strings.TrimSpace(strings.TrimSuffix(title, "- U.S. GAO"))
	if title == "" || wave3K2IsNegativeTitle(title) || wave3K2IsGenericTitle(title) {
		return nil
	}

	reportID := wave3K2RxGAOID.FindString(baseURL + " " + title + " " + probeLower)
	reportID = strings.ToUpper(reportID)
	pubDate := wave3K2FirstNonEmpty(
		wave3K2ExtractMeta(rawHTML, "article:published_time"),
		wave3K2ExtractMeta(rawHTML, "dc.date"),
		wave3K2RxISODate.FindString(probeLower),
	)
	desc := wave3K2ExtractMeta(rawHTML, "description")
	bodyMD := wave3K2ExtractMainHTML(rawHTML, baseURL)
	if bodyMD == "" && desc == "" {
		return nil
	}

	var links []string
	seen := make(map[string]bool)
	for _, lnk := range wave3K2ExtractLinks(rawHTML, baseURL, 20) {
		if strings.Contains(strings.ToLower(lnk.URL), ".pdf") || strings.Contains(strings.ToLower(lnk.URL), "/products/") {
			wave3K2AddLink(&links, seen, lnk.URL, baseURL)
		}
	}

	var bullets []string
	bullets = append(bullets, "- **Source**: U.S. Government Accountability Office (GAO)")
	if reportID != "" {
		bullets = append(bullets, "- **Report Number**: `"+sanitizeDeclInlineCodeVal(reportID)+"`")
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+escapeDeclMarkdownBrackets(pubDate))
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	blocks = append(blocks, wave3K2JoinBullets(bullets))
	if bodyMD != "" {
		blocks = append(blocks, bodyMD)
	} else if desc != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(desc))
	}

	rec := map[string]any{"title": title}
	if reportID != "" {
		rec["reportId"] = reportID
	}
	if pubDate != "" {
		rec["published"] = pubDate
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}
}

func wave3K2ExtractCBOHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := wave3K2ExtractH1(rawHTML)
	ogTitle := wave3K2ExtractMeta(rawHTML, "og:title")
	rawTitle := extractTitleLinearQuick(rawHTML)
	title := wave3K2FirstNonEmpty(h1, ogTitle, rawTitle)
	title = strings.TrimSpace(strings.TrimSuffix(title, "| Congressional Budget Office"))
	if title == "" || wave3K2IsNegativeTitle(title) || wave3K2IsGenericTitle(title) {
		return nil
	}

	pubID := ""
	if pm := wave3K2RxPubID.FindStringSubmatch(baseURL); len(pm) > 1 {
		pubID = pm[1]
	}
	pubDate := wave3K2FirstNonEmpty(
		wave3K2ExtractMeta(rawHTML, "article:published_time"),
		wave3K2ExtractMeta(rawHTML, "dc.date"),
		wave3K2RxISODate.FindString(probeLower),
	)
	desc := wave3K2ExtractMeta(rawHTML, "description")
	bodyMD := wave3K2ExtractMainHTML(rawHTML, baseURL)
	if bodyMD == "" && desc == "" {
		return nil
	}

	var links []string
	seen := make(map[string]bool)
	for _, lnk := range wave3K2ExtractLinks(rawHTML, baseURL, 20) {
		if strings.Contains(strings.ToLower(lnk.URL), ".pdf") || strings.Contains(strings.ToLower(lnk.URL), "/publication/") {
			wave3K2AddLink(&links, seen, lnk.URL, baseURL)
		}
	}

	var bullets []string
	bullets = append(bullets, "- **Source**: Congressional Budget Office (CBO)")
	if pubID != "" {
		bullets = append(bullets, "- **Publication ID**: `"+sanitizeDeclInlineCodeVal(pubID)+"`")
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+escapeDeclMarkdownBrackets(pubDate))
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	blocks = append(blocks, wave3K2JoinBullets(bullets))
	if bodyMD != "" {
		blocks = append(blocks, bodyMD)
	} else if desc != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(desc))
	}

	rec := map[string]any{"title": title}
	if pubID != "" {
		rec["publicationId"] = pubID
	}
	if pubDate != "" {
		rec["published"] = pubDate
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}
}

// ── #291 EveryCRSReport (JSON, CSV, HTML) ───────────────────────────────────────────────────────

func wave3K2FormatEveryCRSJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave3K2Map(parsed)
	if obj == nil || wave3K2IsGenericJSONError(obj) {
		return nil, false
	}
	number := wave3K2Plain(obj["number"], 64)
	versions := wave3K2Slice(obj["versions"])
	if number == "" && len(versions) == 0 {
		return nil, false
	}

	reportType := wave3K2Plain(obj["type"], 120)
	source := wave3K2Plain(obj["source"], 180)
	activeStr := wave3K2Plain(obj["active"], 16)

	var latestTitle, latestDate, latestSummary, latestSourceLink string
	var rows [][]string
	var records []map[string]any
	var links []string
	seen := make(map[string]bool)

	for idx, v := range versions {
		vm := wave3K2Map(v)
		if vm == nil {
			continue
		}
		vTitle := wave3K2Plain(vm["title"], 280)
		vDate := wave3K2Plain(vm["date"], 48)
		vSummary := wave3K2Plain(vm["summary"], 1600)
		vSource := SanitizeSchemaHTTPSURL(vm["sourceLink"], origURL)
		if idx == 0 {
			latestTitle = vTitle
			latestDate = vDate
			latestSummary = vSummary
			latestSourceLink = vSource
		}
		var fmtNames []string
		for _, f := range wave3K2Slice(vm["formats"]) {
			fm := wave3K2Map(f)
			if fm == nil {
				continue
			}
			fn := wave3K2Plain(fm["format"], 32)
			fu := SanitizeSchemaHTTPSURL(fm["url"], origURL)
			if fn != "" {
				fmtNames = append(fmtNames, fn)
			}
			if fu != "" {
				wave3K2AddLink(&links, seen, fu, origURL)
			}
		}
		if vSource != "" {
			wave3K2AddLink(&links, seen, vSource, origURL)
		}
		if len(records) < wave3K2MaxRecords {
			records = append(records, map[string]any{
				"number":  number,
				"date":    vDate,
				"title":   vTitle,
				"formats": strings.Join(fmtNames, ", "),
			})
			rows = append(rows, []string{vDate, escapeDeclMarkdownBrackets(vTitle), strings.Join(fmtNames, ", ")})
		}
	}

	title := wave3K2FirstNonEmpty(latestTitle, "CRS Report "+number)
	var bullets []string
	if number != "" {
		bullets = append(bullets, "- **Report Number**: `"+sanitizeDeclInlineCodeVal(number)+"`")
	}
	if reportType != "" {
		bullets = append(bullets, "- **Type**: "+escapeDeclMarkdownBrackets(reportType))
	}
	if latestDate != "" {
		bullets = append(bullets, "- **Latest Version**: "+escapeDeclMarkdownBrackets(latestDate))
	}
	if activeStr != "" {
		bullets = append(bullets, "- **Active**: "+escapeDeclMarkdownBrackets(activeStr))
	}
	if source != "" {
		bullets = append(bullets, "- **Source**: "+escapeDeclMarkdownBrackets(source))
	}
	if latestSourceLink != "" {
		bullets = append(bullets, "- **Official Link**: ["+latestSourceLink+"]("+latestSourceLink+")")
	}

	var md []string
	md = append(md, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		md = append(md, wave3K2JoinBullets(bullets))
	}
	if latestSummary != "" {
		md = append(md, "## Summary\n\n"+escapeDeclMarkdownBlock(latestSummary))
	}
	if len(rows) > 0 {
		md = append(md, "## Versions\n\n"+formatDeclarativeGFMTable([]string{"Date", "Title", "Formats"}, rows))
	}

	total := len(versions)
	ret := len(records)
	trunc := total > ret
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(latestSummary, 500),
		PublishedTime: latestDate,
		Markdown:      strings.Join(md, "\n\n"),
		Links:         links,
		Records:       records,
		Total:         wave3K2IntPtr(total),
		Returned:      wave3K2IntPtr(ret),
		Truncated:     wave3K2BoolPtr(trunc),
	}, true
}

func wave3K2FormatEveryCRSCSV(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	if isLikelyHTMLSoft404(rawBody) {
		return nil, false
	}
	clean := strings.TrimPrefix(rawBody, "\ufeff")
	r := csv.NewReader(strings.NewReader(clean))
	r.FieldsPerRecord = -1

	header, err := r.Read()
	if err != nil || len(header) < 2 {
		return nil, false
	}
	colIdx := make(map[string]int, len(header))
	for i, h := range header {
		colIdx[strings.ToLower(strings.TrimSpace(h))] = i
	}
	if _, hasNum := colIdx["number"]; !hasNum {
		if _, hasTitle := colIdx["title"]; !hasTitle {
			return nil, false
		}
	}

	getCol := func(row []string, name string) string {
		if idx, ok := colIdx[name]; ok && idx < len(row) {
			return strings.TrimSpace(row[idx])
		}
		return ""
	}

	var rows [][]string
	var records []map[string]any
	var links []string
	seen := make(map[string]bool)

	for len(records) < wave3K2MaxRecords {
		recRow, rErr := r.Read()
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			// Tolerate truncated final row at maxBytes boundary.
			break
		}
		num := getCol(recRow, "number")
		title := getCol(recRow, "title")
		pubDate := getCol(recRow, "latestpubdate")
		relURL := getCol(recRow, "url")
		pdfURL := getCol(recRow, "latestpdf")
		htmlURL := getCol(recRow, "latesthtml")
		if num == "" && title == "" {
			continue
		}
		fullHTML := SanitizeSchemaHTTPSURL(wave3K2FirstNonEmpty(htmlURL, relURL), origURL)
		fullPDF := SanitizeSchemaHTTPSURL(pdfURL, origURL)
		if fullHTML != "" {
			wave3K2AddLink(&links, seen, fullHTML, origURL)
		}
		if fullPDF != "" {
			wave3K2AddLink(&links, seen, fullPDF, origURL)
		}
		records = append(records, map[string]any{
			"number":        num,
			"title":         title,
			"latestPubDate": pubDate,
			"url":           fullHTML,
		})
		titleCell := escapeDeclMarkdownBrackets(title)
		if fullHTML != "" {
			titleCell = "[" + titleCell + "](" + fullHTML + ")"
		}
		rows = append(rows, []string{"`" + sanitizeDeclInlineCodeVal(num) + "`", titleCell, pubDate})
	}

	if len(records) == 0 {
		return nil, false
	}
	title := "EveryCRSReport Index"
	md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Report", "Title", "Latest Date"}, rows)
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  md,
		Links:     links,
		Records:   records,
		Returned:  wave3K2IntPtr(len(records)),
		Truncated: wave3K2BoolPtr(true),
	}, true
}

func wave3K2ExtractEveryCRSHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := wave3K2ExtractH1(rawHTML)
	rawTitle := extractTitleLinearQuick(rawHTML)
	title := wave3K2FirstNonEmpty(h1, wave3K2ExtractMeta(rawHTML, "og:title"), rawTitle)
	title = strings.TrimSpace(strings.TrimSuffix(title, "- EveryCRSReport.com"))
	if title == "" || wave3K2IsNegativeTitle(title) || wave3K2IsGenericTitle(title) {
		return nil
	}
	reportID := wave3K2RxCRSID.FindString(baseURL + " " + title)
	bodyMD := wave3K2ExtractMainHTML(rawHTML, baseURL)
	if bodyMD == "" {
		return nil
	}
	var bullets []string
	bullets = append(bullets, "- **Source**: EveryCRSReport")
	if reportID != "" {
		bullets = append(bullets, "- **Report Number**: `"+sanitizeDeclInlineCodeVal(strings.ToUpper(reportID))+"`")
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + wave3K2JoinBullets(bullets) + "\n\n" + bodyMD,
	}
}

// ── #292 Federal .gov WordPress Newsrooms ───────────────────────────────────────────────────────

func wave3K2GovAgencyName(origURL string) string {
	u, err := url.Parse(origURL)
	if err != nil {
		return "Federal .gov Newsroom"
	}
	h := strings.ToLower(u.Hostname())
	switch {
	case strings.HasSuffix(h, "whitehouse.gov"):
		return "The White House"
	case h == "news.va.gov" || strings.HasSuffix(h, ".va.gov"):
		return "U.S. Department of Veterans Affairs (VA News)"
	case strings.HasSuffix(h, "nasa.gov"):
		return "NASA"
	default:
		return "Federal .gov Newsroom"
	}
}

func wave3K2FormatGovWPPostsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	agency := wave3K2GovAgencyName(origURL)
	var posts []map[string]any
	switch tv := parsed.(type) {
	case map[string]any:
		if wave3K2IsGenericJSONError(tv) {
			return nil, false
		}
		if _, hasTitle := tv["title"]; !hasTitle {
			if _, hasSlug := tv["slug"]; !hasSlug {
				return nil, false
			}
		}
		posts = []map[string]any{tv}
	case []any:
		if len(tv) == 0 {
			return nil, false
		}
		for _, el := range tv {
			if m := wave3K2Map(el); m != nil {
				posts = append(posts, m)
			}
		}
	default:
		return nil, false
	}
	if len(posts) == 0 {
		return nil, false
	}

	if len(posts) == 1 {
		p := posts[0]
		titleObj := wave3K2Map(p["title"])
		titleRaw := ""
		if titleObj != nil {
			titleRaw = wave3K2CleanText(wave3K2StringVal(titleObj["rendered"]))
		} else {
			titleRaw = wave3K2CleanText(wave3K2StringVal(p["title"]))
		}
		if titleRaw == "" {
			return nil, false
		}
		link := SanitizeSchemaHTTPSURL(p["link"], origURL)
		date := wave3K2Plain(wave3K2FirstNonEmpty(wave3K2StringVal(p["date_gmt"]), wave3K2StringVal(p["date"])), 48)
		contentObj := wave3K2Map(p["content"])
		excerptObj := wave3K2Map(p["excerpt"])
		contentHTML := ""
		if contentObj != nil {
			contentHTML = wave3K2StringVal(contentObj["rendered"])
		}
		excerptHTML := ""
		if excerptObj != nil {
			excerptHTML = wave3K2StringVal(excerptObj["rendered"])
		}
		bodyMD := wave3K2FragToMD(contentHTML, origURL)
		if bodyMD == "" {
			bodyMD = wave3K2FragToMD(excerptHTML, origURL)
		}
		if bodyMD == "" {
			return nil, false
		}
		var bullets []string
		bullets = append(bullets, "- **Agency**: "+escapeDeclMarkdownBrackets(agency))
		if date != "" {
			bullets = append(bullets, "- **Published**: "+escapeDeclMarkdownBrackets(date))
		}
		if idStr := wave3K2Plain(p["id"], 32); idStr != "" {
			bullets = append(bullets, "- **Post ID**: `"+sanitizeDeclInlineCodeVal(idStr)+"`")
		}
		if link != "" {
			bullets = append(bullets, "- **Canonical URL**: ["+link+"]("+link+")")
		}
		var links []string
		if link != "" {
			links = append(links, link)
		}
		return &DeclarativeFormattedDoc{
			Title:         titleRaw,
			Author:        agency,
			PublishedTime: date,
			Markdown:      "# " + escapeDeclMarkdownBrackets(titleRaw) + "\n\n" + wave3K2JoinBullets(bullets) + "\n\n" + bodyMD,
			Links:         links,
			Records: []map[string]any{{
				"id":        wave3K2Plain(p["id"], 32),
				"title":     titleRaw,
				"date":      date,
				"url":       link,
				"publisher": agency,
			}},
		}, true
	}

	var rows [][]string
	var records []map[string]any
	var links []string
	seen := make(map[string]bool)
	for _, p := range posts {
		if len(records) >= wave3K2MaxRecords {
			break
		}
		titleObj := wave3K2Map(p["title"])
		titleRaw := ""
		if titleObj != nil {
			titleRaw = wave3K2CleanText(wave3K2StringVal(titleObj["rendered"]))
		} else {
			titleRaw = wave3K2CleanText(wave3K2StringVal(p["title"]))
		}
		if titleRaw == "" {
			continue
		}
		link := SanitizeSchemaHTTPSURL(p["link"], origURL)
		date := wave3K2Plain(wave3K2FirstNonEmpty(wave3K2StringVal(p["date_gmt"]), wave3K2StringVal(p["date"])), 48)
		if link != "" {
			wave3K2AddLink(&links, seen, link, origURL)
		}
		records = append(records, map[string]any{
			"id":        wave3K2Plain(p["id"], 32),
			"title":     titleRaw,
			"date":      date,
			"url":       link,
			"publisher": agency,
		})
		cell := escapeDeclMarkdownBrackets(titleRaw)
		if link != "" {
			cell = "[" + cell + "](" + link + ")"
		}
		rows = append(rows, []string{cell, date})
	}
	if len(records) == 0 {
		return nil, false
	}
	title := agency + " — Newsroom Posts"
	return &DeclarativeFormattedDoc{
		Title:     title,
		Author:    agency,
		Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Title", "Published"}, rows),
		Links:     links,
		Records:   records,
		Total:     wave3K2IntPtr(len(posts)),
		Returned:  wave3K2IntPtr(len(records)),
		Truncated: wave3K2BoolPtr(len(posts) > len(records)),
	}, true
}

func wave3K2ExtractGovWPHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := wave3K2ExtractH1(rawHTML)
	ogTitle := wave3K2ExtractMeta(rawHTML, "og:title")
	rawTitle := extractTitleLinearQuick(rawHTML)
	title := wave3K2FirstNonEmpty(h1, ogTitle, rawTitle)
	if title == "" || wave3K2IsNegativeTitle(title) || wave3K2IsGenericTitle(title) {
		return nil
	}
	if strings.Contains(probeLower, "nothing found") && len(rawHTML) < 16384 {
		return nil
	}
	agency := wave3K2GovAgencyName(baseURL)
	pubDate := wave3K2FirstNonEmpty(
		wave3K2ExtractMeta(rawHTML, "article:published_time"),
		wave3K2ExtractMeta(rawHTML, "article:modified_time"),
	)
	desc := wave3K2ExtractMeta(rawHTML, "description")
	bodyMD := wave3K2ExtractMainHTML(rawHTML, baseURL)
	if bodyMD == "" && desc == "" {
		return nil
	}

	var bullets []string
	bullets = append(bullets, "- **Agency**: "+escapeDeclMarkdownBrackets(agency))
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+escapeDeclMarkdownBrackets(pubDate))
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	blocks = append(blocks, wave3K2JoinBullets(bullets))
	if bodyMD != "" {
		blocks = append(blocks, bodyMD)
	} else {
		blocks = append(blocks, escapeDeclMarkdownBlock(desc))
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		Author:        agency,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
	}
}

// ── #293 GSA Site Scanning ──────────────────────────────────────────────────────────────────────

func wave3K2FormatGSASiteScanningJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave3K2Map(parsed)
	if obj == nil || wave3K2IsGenericJSONError(obj) {
		return nil, false
	}

	var items []map[string]any
	if rawItems := wave3K2Slice(obj["items"]); rawItems != nil {
		for _, el := range rawItems {
			if m := wave3K2Map(el); m != nil {
				items = append(items, m)
			}
		}
	} else if _, hasDom := obj["initial_base_domain"]; hasDom {
		items = []map[string]any{obj}
	} else if _, hasDom2 := obj["target_url_domain"]; hasDom2 {
		items = []map[string]any{obj}
	}
	if len(items) == 0 {
		return nil, false
	}

	var rows [][]string
	var records []map[string]any
	var links []string
	seen := make(map[string]bool)

	for _, it := range items {
		if len(records) >= wave3K2MaxRecords {
			break
		}
		dom := wave3K2Plain(firstNonNilSchemaGo(it["initial_base_domain"], it["target_url_domain"], it["final_url_domain"]), 120)
		finalU := SanitizeSchemaHTTPSURL(it["final_url"], origURL)
		agency := wave3K2Plain(it["agency"], 120)
		bureau := wave3K2Plain(it["bureau"], 120)
		scanDate := wave3K2Plain(it["scan_date"], 48)
		status := wave3K2Plain(firstNonNilSchemaGo(it["final_url_status_code"], it["primary_scan_status"]), 32)
		uswds := wave3K2Plain(it["uswds_semantic_version"], 32)
		dap := wave3K2Plain(it["dap_detected"], 16)
		if dom == "" && finalU == "" {
			continue
		}
		if finalU != "" {
			wave3K2AddLink(&links, seen, finalU, origURL)
		}
		rec := map[string]any{
			"domain":   dom,
			"finalUrl": finalU,
			"agency":   agency,
			"bureau":   bureau,
			"scanDate": scanDate,
			"status":   status,
			"uswds":    uswds,
			"dap":      dap,
		}
		records = append(records, rec)
		rows = append(rows, []string{
			"`" + sanitizeDeclInlineCodeVal(dom) + "`",
			escapeDeclMarkdownBrackets(wave3K2FirstNonEmpty(agency, bureau, "-")),
			status,
			uswds,
			dap,
		})
	}
	if len(records) == 0 {
		return nil, false
	}

	title := "GSA Site Scanning Websites"
	if len(records) == 1 {
		if dom, ok := records[0]["domain"].(string); ok && dom != "" {
			title = "GSA Site Scan: " + dom
		}
	}
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Domain", "Agency", "Status", "USWDS", "DAP"}, rows),
		Links:     links,
		Records:   records,
		Total:     wave3K2IntPtr(len(items)),
		Returned:  wave3K2IntPtr(len(records)),
		Truncated: wave3K2BoolPtr(len(items) > len(records)),
	}, true
}

func wave3K2ExtractGSAHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := wave3K2ExtractH1(rawHTML)
	title := wave3K2FirstNonEmpty(h1, wave3K2ExtractMeta(rawHTML, "og:title"), extractTitleLinearQuick(rawHTML))
	if title == "" || wave3K2IsNegativeTitle(title) || wave3K2IsGenericTitle(title) {
		return nil
	}
	bodyMD := wave3K2ExtractMainHTML(rawHTML, baseURL)
	if bodyMD == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n- **Source**: GSA Site Scanning\n\n" + bodyMD,
	}
}

// ── #294 VA Lighthouse Facilities ───────────────────────────────────────────────────────────────

func wave3K2FormatVAFacilitiesJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave3K2Map(parsed)
	if obj == nil || wave3K2IsGenericJSONError(obj) {
		return nil, false
	}

	var rawFacilities []map[string]any
	switch d := obj["data"].(type) {
	case []any:
		for _, el := range d {
			if m := wave3K2Map(el); m != nil {
				rawFacilities = append(rawFacilities, m)
			}
		}
	case map[string]any:
		rawFacilities = []map[string]any{d}
	}
	if len(rawFacilities) == 0 {
		return nil, false
	}

	var rows [][]string
	var records []map[string]any
	var links []string
	seen := make(map[string]bool)

	for _, fac := range rawFacilities {
		if len(records) >= wave3K2MaxRecords {
			break
		}
		facID := wave3K2Plain(fac["id"], 64)
		attrs := wave3K2Map(fac["attributes"])
		if attrs == nil {
			attrs = fac
		}
		name := wave3K2Plain(attrs["name"], 200)
		if name == "" && facID == "" {
			continue
		}
		facType := wave3K2Plain(attrs["facilityType"], 80)
		classification := wave3K2Plain(attrs["classification"], 120)
		website := SanitizeSchemaHTTPSURL(attrs["website"], origURL)
		if website != "" {
			wave3K2AddLink(&links, seen, website, origURL)
		}
		phone := ""
		if ph := wave3K2Map(attrs["phone"]); ph != nil {
			phone = wave3K2Plain(ph["main"], 48)
		}
		addrStr := ""
		if addr := wave3K2Map(attrs["address"]); addr != nil {
			if phys := wave3K2Map(addr["physical"]); phys != nil {
				addrStr = strings.TrimSpace(strings.Join([]string{
					wave3K2Plain(phys["address1"], 120),
					wave3K2Plain(phys["city"], 64),
					wave3K2Plain(phys["state"], 16),
					wave3K2Plain(phys["zip"], 20),
				}, ", "))
				addrStr = strings.Trim(addrStr, ", ")
			}
		}
		opStatus := ""
		if osMap := wave3K2Map(attrs["operatingStatus"]); osMap != nil {
			opStatus = wave3K2Plain(osMap["code"], 40)
		}

		records = append(records, map[string]any{
			"id":             facID,
			"name":           name,
			"facilityType":   facType,
			"classification": classification,
			"address":        addrStr,
			"phone":          phone,
			"status":         opStatus,
			"website":        website,
		})
		nameCell := escapeDeclMarkdownBrackets(name)
		if website != "" {
			nameCell = "[" + nameCell + "](" + website + ")"
		}
		rows = append(rows, []string{"`" + sanitizeDeclInlineCodeVal(facID) + "`", nameCell, wave3K2FirstNonEmpty(classification, facType), addrStr, phone, opStatus})
	}

	if len(records) == 0 {
		return nil, false
	}

	title := "VA Facilities Directory"
	if len(records) == 1 {
		if n, ok := records[0]["name"].(string); ok && n != "" {
			title = n
		}
	}
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"ID", "Facility", "Type", "Address", "Phone", "Status"}, rows),
		Links:     links,
		Records:   records,
		Total:     wave3K2IntPtr(len(rawFacilities)),
		Returned:  wave3K2IntPtr(len(records)),
		Truncated: wave3K2BoolPtr(len(rawFacilities) > len(records)),
	}, true
}

func wave3K2ExtractVAFacilitiesHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	// Reject unhydrated VA React locator shells when there is no rendered heading/content.
	if strings.Contains(probeLower, `id="react-root"`) && !strings.Contains(probeLower, "<h1") && !strings.Contains(probeLower, "<article") {
		return nil
	}
	h1 := wave3K2ExtractH1(rawHTML)
	title := wave3K2FirstNonEmpty(h1, wave3K2ExtractMeta(rawHTML, "og:title"), extractTitleLinearQuick(rawHTML))
	title = strings.TrimSpace(strings.TrimSuffix(title, "| Veterans Affairs"))
	if title == "" || wave3K2IsNegativeTitle(title) || wave3K2IsGenericTitle(title) {
		return nil
	}
	if strings.Contains(probeLower, "page-react.html") && h1 == "" {
		return nil
	}
	bodyMD := wave3K2ExtractMainHTML(rawHTML, baseURL)
	if bodyMD == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n- **Source**: U.S. Department of Veterans Affairs\n\n" + bodyMD,
	}
}

// ── #295 HealthCare.gov Marketplace ─────────────────────────────────────────────────────────────

func wave3K2FormatHealthcareMarketplaceJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave3K2Map(parsed)
	if obj == nil || wave3K2IsGenericJSONError(obj) {
		return nil, false
	}

	if rawPlans := wave3K2Slice(obj["plans"]); len(rawPlans) > 0 {
		var rows [][]string
		var records []map[string]any
		var links []string
		seen := make(map[string]bool)
		for _, el := range rawPlans {
			if len(records) >= wave3K2MaxRecords {
				break
			}
			pm := wave3K2Map(el)
			if pm == nil {
				continue
			}
			id := wave3K2Plain(pm["id"], 64)
			name := wave3K2Plain(pm["name"], 200)
			metal := wave3K2Plain(pm["metal_level"], 32)
			ptype := wave3K2Plain(pm["type"], 32)
			issuerName := ""
			if iss := wave3K2Map(pm["issuer"]); iss != nil {
				issuerName = wave3K2Plain(iss["name"], 120)
			}
			prem := wave3K2Plain(pm["premium"], 24)
			premCredit := wave3K2Plain(pm["premium_w_credit"], 24)
			if urlVal := SanitizeSchemaHTTPSURL(firstNonNilSchemaGo(pm["benefits_url"], pm["brochure_url"]), origURL); urlVal != "" {
				wave3K2AddLink(&links, seen, urlVal, origURL)
			}
			if id == "" && name == "" {
				continue
			}
			records = append(records, map[string]any{
				"id":                id,
				"name":              name,
				"issuer":            issuerName,
				"metalLevel":        metal,
				"planType":          ptype,
				"premium":           prem,
				"premiumWithCredit": premCredit,
			})
			rows = append(rows, []string{
				"`" + sanitizeDeclInlineCodeVal(id) + "`",
				escapeDeclMarkdownBrackets(name),
				escapeDeclMarkdownBrackets(issuerName),
				metal,
				ptype,
				wave3K2FirstNonEmpty(premCredit, prem),
			})
		}
		if len(records) == 0 {
			return nil, false
		}
		title := "HealthCare.gov Marketplace Plans"
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Plan ID", "Plan Name", "Issuer", "Metal", "Type", "Premium"}, rows),
			Links:     links,
			Records:   records,
			Total:     wave3K2IntPtr(len(rawPlans)),
			Returned:  wave3K2IntPtr(len(records)),
			Truncated: wave3K2BoolPtr(len(rawPlans) > len(records)),
		}, true
	}

	if singlePlan := wave3K2Map(obj["plan"]); singlePlan != nil {
		id := wave3K2Plain(singlePlan["id"], 64)
		name := wave3K2Plain(singlePlan["name"], 200)
		if id == "" && name == "" {
			return nil, false
		}
		metal := wave3K2Plain(singlePlan["metal_level"], 32)
		ptype := wave3K2Plain(singlePlan["type"], 32)
		prem := wave3K2Plain(singlePlan["premium"], 24)
		title := wave3K2FirstNonEmpty(name, id)
		var bullets []string
		if id != "" {
			bullets = append(bullets, "- **Plan ID**: `"+sanitizeDeclInlineCodeVal(id)+"`")
		}
		if metal != "" {
			bullets = append(bullets, "- **Metal Level**: "+metal)
		}
		if ptype != "" {
			bullets = append(bullets, "- **Plan Type**: "+ptype)
		}
		if prem != "" {
			bullets = append(bullets, "- **Premium**: $"+prem)
		}
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + wave3K2JoinBullets(bullets),
			Records: []map[string]any{{
				"id":         id,
				"name":       name,
				"metalLevel": metal,
				"planType":   ptype,
				"premium":    prem,
			}},
		}, true
	}

	if rawStates := wave3K2Slice(obj["states"]); len(rawStates) > 0 {
		var rows [][]string
		var records []map[string]any
		for _, el := range rawStates {
			if len(records) >= wave3K2MaxRecords {
				break
			}
			sm := wave3K2Map(el)
			if sm == nil {
				continue
			}
			abbr := wave3K2Plain(sm["abbrev"], 16)
			name := wave3K2Plain(sm["name"], 120)
			model := wave3K2Plain(sm["marketplace_model"], 64)
			if abbr == "" && name == "" {
				continue
			}
			records = append(records, map[string]any{"abbrev": abbr, "name": name, "marketplaceModel": model})
			rows = append(rows, []string{abbr, escapeDeclMarkdownBrackets(name), model})
		}
		if len(records) == 0 {
			return nil, false
		}
		title := "HealthCare.gov Marketplace States"
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"State", "Name", "Model"}, rows),
			Records:   records,
			Total:     wave3K2IntPtr(len(rawStates)),
			Returned:  wave3K2IntPtr(len(records)),
			Truncated: wave3K2BoolPtr(len(rawStates) > len(records)),
		}, true
	}

	if rawCounties := wave3K2Slice(obj["counties"]); len(rawCounties) > 0 {
		var rows [][]string
		var records []map[string]any
		for _, el := range rawCounties {
			if len(records) >= wave3K2MaxRecords {
				break
			}
			cm := wave3K2Map(el)
			if cm == nil {
				continue
			}
			fips := wave3K2Plain(cm["fips"], 16)
			name := wave3K2Plain(cm["name"], 120)
			state := wave3K2Plain(cm["state"], 16)
			zip := wave3K2Plain(cm["zipcode"], 16)
			if fips == "" && name == "" {
				continue
			}
			records = append(records, map[string]any{"fips": fips, "name": name, "state": state, "zipcode": zip})
			rows = append(rows, []string{"`" + sanitizeDeclInlineCodeVal(fips) + "`", escapeDeclMarkdownBrackets(name), state, zip})
		}
		if len(records) == 0 {
			return nil, false
		}
		title := "HealthCare.gov Marketplace Counties"
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"FIPS", "County", "State", "ZIP"}, rows),
			Records:   records,
			Total:     wave3K2IntPtr(len(rawCounties)),
			Returned:  wave3K2IntPtr(len(records)),
			Truncated: wave3K2BoolPtr(len(rawCounties) > len(records)),
		}, true
	}

	return nil, false
}

func wave3K2ExtractHealthcareGovHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := wave3K2ExtractH1(rawHTML)
	title := wave3K2FirstNonEmpty(h1, wave3K2ExtractMeta(rawHTML, "og:title"), extractTitleLinearQuick(rawHTML))
	title = strings.TrimSpace(strings.TrimSuffix(title, "| HealthCare.gov"))
	if title == "" || wave3K2IsNegativeTitle(title) || wave3K2IsGenericTitle(title) {
		return nil
	}
	bodyMD := wave3K2ExtractMainHTML(rawHTML, baseURL)
	if bodyMD == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3K2ExtractMeta(rawHTML, "description"),
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n- **Source**: HealthCare.gov\n\n" + bodyMD,
	}
}

// ── #296 CMS Price Transparency (HPT, MRF JSON, MRF CSV, Archive Magic, HTML) ───────────────────

func wave3K2DetectArchiveFormat(raw []byte) string {
	if len(raw) >= 4 && raw[0] == 'P' && raw[1] == 'K' && raw[2] == 0x03 && raw[3] == 0x04 {
		return "zip"
	}
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		return "gzip"
	}
	// Handle UTF-8 encoded 0x1f 0x8b when passed as a JS string across the WASM boundary.
	if len(raw) >= 3 && raw[0] == 0x1f && raw[1] == 0xc2 && raw[2] == 0x8b {
		return "gzip"
	}
	return ""
}

func wave3K2FormatCMSArchiveDoc(formatName string, sampleBytes int, origURL string) *DeclarativeFormattedDoc {
	upper := strings.ToUpper(formatName)
	title := "CMS Machine-Readable Archive (" + upper + ")"
	bullets := []string{
		"- **Format**: `" + upper + "`",
		fmt.Sprintf("- **Sample Bytes Read**: %d", sampleBytes),
		"- **Status**: Compressed archive detected via magic bytes; download and decompress offline for full charge tables.",
	}
	if safeU := SanitizeSchemaHTTPSURL(origURL, origURL); safeU != "" {
		bullets = append(bullets, "- **Source URL**: ["+safeU+"]("+safeU+")")
	}
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: "# " + title + "\n\n" + wave3K2JoinBullets(bullets),
		Records: []map[string]any{{
			"format":      formatName,
			"archive":     true,
			"sampleBytes": sampleBytes,
			"url":         SanitizeSchemaHTTPSURL(origURL, origURL),
		}},
	}
}

func wave3K2FormatCMSHPTTxt(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	lowerHead := asciiLowerExtractString(rawBody)
	if len(lowerHead) > 4096 {
		lowerHead = lowerHead[:4096]
	}
	if isLikelyHTMLSoft404(rawBody) || wave3K2HasWAFOrChallengeMarkers(lowerHead) {
		return nil, false
	}

	type hptStanza struct {
		locationName  string
		sourcePageURL string
		mrfURL        string
		contactName   string
		contactEmail  string
		lastUpdated   string
		hospitalName  string
	}

	var stanzas []hptStanza
	var cur hptStanza
	hasFields := false
	flush := func() {
		if !hasFields {
			return
		}
		if cur.locationName != "" || cur.mrfURL != "" || cur.sourcePageURL != "" || cur.hospitalName != "" {
			stanzas = append(stanzas, cur)
		}
		cur = hptStanza{}
		hasFields = false
	}

	norm := strings.ReplaceAll(strings.TrimPrefix(rawBody, "\ufeff"), "\r\n", "\n")
	for _, rawLine := range strings.Split(norm, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:colon]))
		val := strings.TrimSpace(line[colon+1:])
		if val == "" {
			continue
		}
		// Start a new stanza automatically if location-name repeats without blank line
		if key == "location-name" && hasFields && cur.locationName != "" {
			flush()
		}
		switch key {
		case "location-name":
			cur.locationName = val
			hasFields = true
		case "hospital-name":
			cur.hospitalName = val
			hasFields = true
		case "source-page-url":
			cur.sourcePageURL = val
			hasFields = true
		case "mrf-url":
			cur.mrfURL = val
			hasFields = true
		case "contact-name":
			cur.contactName = val
			hasFields = true
		case "contact-email":
			cur.contactEmail = val
			hasFields = true
		case "last-updated":
			cur.lastUpdated = val
			hasFields = true
		}
	}
	flush()

	if len(stanzas) == 0 {
		return nil, false
	}

	var rows [][]string
	var records []map[string]any
	var links []string
	seen := make(map[string]bool)

	for i, st := range stanzas {
		if i >= wave3K2MaxHPTLocations {
			break
		}
		mrfSafe := SanitizeSchemaHTTPSURL(st.mrfURL, origURL)
		srcSafe := SanitizeSchemaHTTPSURL(st.sourcePageURL, origURL)
		if mrfSafe != "" {
			wave3K2AddLink(&links, seen, mrfSafe, origURL)
		}
		if srcSafe != "" {
			wave3K2AddLink(&links, seen, srcSafe, origURL)
		}
		loc := wave3K2FirstNonEmpty(st.locationName, st.hospitalName, "-")
		mrfCell := "-"
		if mrfSafe != "" {
			mrfCell = "[MRF](" + mrfSafe + ")"
		}
		srcCell := "-"
		if srcSafe != "" {
			srcCell = "[Source](" + srcSafe + ")"
		}
		rows = append(rows, []string{escapeDeclMarkdownBrackets(loc), mrfCell, srcCell, escapeDeclMarkdownBrackets(st.contactEmail)})
		if len(records) < wave3K2MaxRecords {
			records = append(records, map[string]any{
				"locationName":  loc,
				"mrfUrl":        mrfSafe,
				"sourcePageUrl": srcSafe,
				"contactName":   st.contactName,
				"contactEmail":  st.contactEmail,
				"lastUpdated":   st.lastUpdated,
			})
		}
	}

	title := "CMS Hospital Price Transparency (cms-hpt.txt)"
	if len(stanzas) > 0 {
		if firstLoc := wave3K2FirstNonEmpty(stanzas[0].hospitalName, stanzas[0].locationName); firstLoc != "" {
			title = firstLoc + " — CMS HPT Index"
		}
	}
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + fmt.Sprintf("- **Locations Listed**: %d\n\n", len(stanzas)) + formatDeclarativeGFMTable([]string{"Location", "MRF URL", "Source Page", "Contact"}, rows),
		Links:     links,
		Records:   records,
		Total:     wave3K2IntPtr(len(stanzas)),
		Returned:  wave3K2IntPtr(len(records)),
		Truncated: wave3K2BoolPtr(len(stanzas) > len(records)),
	}, true
}

func wave3K2FormatCMSMRFJSON(raw []byte, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil {
		return nil, false
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, false
	}

	var hospitalName, lastUpdated, version, entityName, entityType string
	var locationNames, addresses, npis []string
	var chargeRows [][]string
	var chargeRecords []map[string]any
	var ticRows [][]string
	var ticRecords []map[string]any
	var blobRows [][]string
	var blobRecords []map[string]any
	var links []string
	seenLinks := make(map[string]bool)
	hasMRFSignal := false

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
		case "hospital_name":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			hospitalName = wave3K2Plain(v, 200)
			if hospitalName != "" {
				hasMRFSignal = true
			}
		case "reporting_entity_name":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			entityName = wave3K2Plain(v, 200)
			if entityName != "" {
				hasMRFSignal = true
			}
		case "reporting_entity_type":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			entityType = wave3K2Plain(v, 120)
		case "last_updated_on":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			lastUpdated = wave3K2Plain(v, 64)
		case "version":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			version = wave3K2Plain(v, 32)
		case "location_name":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			switch tv := v.(type) {
			case string:
				if s := wave3K2Plain(tv, 160); s != "" {
					locationNames = append(locationNames, s)
				}
			case []any:
				for _, el := range tv {
					if len(locationNames) >= 10 {
						break
					}
					if s := wave3K2Plain(el, 160); s != "" {
						locationNames = append(locationNames, s)
					}
				}
			}
		case "hospital_address":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			switch tv := v.(type) {
			case string:
				if s := wave3K2Plain(tv, 200); s != "" {
					addresses = append(addresses, s)
				}
			case []any:
				for _, el := range tv {
					if len(addresses) >= 10 {
						break
					}
					if s := wave3K2Plain(el, 200); s != "" {
						addresses = append(addresses, s)
					}
				}
			}
		case "type_2_npi":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			switch tv := v.(type) {
			case string, json.Number:
				if s := wave3K2Plain(tv, 32); s != "" {
					npis = append(npis, s)
				}
			case []any:
				for _, el := range tv {
					if len(npis) >= 10 {
						break
					}
					if s := wave3K2Plain(el, 32); s != "" {
						npis = append(npis, s)
					}
				}
			}
		case "standard_charge_information":
			hasMRFSignal = true
			arrTok, aErr := dec.Token()
			if aErr != nil {
				goto doneStream
			}
			if arrDelim, isArr := arrTok.(json.Delim); isArr && arrDelim == '[' {
				for dec.More() && len(chargeRecords) < wave3K2MaxRecords {
					var item map[string]any
					if iErr := dec.Decode(&item); iErr != nil {
						goto doneStream
					}
					desc := wave3K2Plain(item["description"], 200)
					codeStr, codeType := "", ""
					for _, ci := range wave3K2Slice(item["code_information"]) {
						cm := wave3K2Map(ci)
						if cm == nil {
							continue
						}
						codeStr = wave3K2Plain(cm["code"], 40)
						codeType = wave3K2Plain(cm["type"], 32)
						if codeStr != "" {
							break
						}
					}
					gross, cash, minChg, maxChg := "", "", "", ""
					for _, sc := range wave3K2Slice(item["standard_charges"]) {
						sm := wave3K2Map(sc)
						if sm == nil {
							continue
						}
						gross = wave3K2FirstNonEmpty(gross, wave3K2Plain(sm["gross_charge"], 24))
						cash = wave3K2FirstNonEmpty(cash, wave3K2Plain(sm["discounted_cash"], 24))
						minChg = wave3K2FirstNonEmpty(minChg, wave3K2Plain(sm["minimum"], 24))
						maxChg = wave3K2FirstNonEmpty(maxChg, wave3K2Plain(sm["maximum"], 24))
					}
					chargeRecords = append(chargeRecords, map[string]any{
						"description":    desc,
						"code":           codeStr,
						"codeType":       codeType,
						"grossCharge":    gross,
						"discountedCash": cash,
						"minimumCharge":  minChg,
						"maximumCharge":  maxChg,
					})
					chargeRows = append(chargeRows, []string{
						escapeDeclMarkdownBrackets(desc),
						wave3K2FirstNonEmpty(codeType+" "+codeStr, "-"),
						gross,
						cash,
					})
				}
				// Stop scanning once bounded sample is collected to keep bounded 2 MiB parsing fast.
				if len(chargeRecords) >= wave3K2MaxRecords {
					goto doneStream
				}
			}
		case "reporting_structure":
			hasMRFSignal = true
			arrTok, aErr := dec.Token()
			if aErr != nil {
				goto doneStream
			}
			if arrDelim, isArr := arrTok.(json.Delim); isArr && arrDelim == '[' {
				for dec.More() && len(ticRecords) < wave3K2MaxRecords {
					var entry map[string]any
					if iErr := dec.Decode(&entry); iErr != nil {
						goto doneStream
					}
					var planNames []string
					for _, rp := range wave3K2Slice(entry["reporting_plans"]) {
						pm := wave3K2Map(rp)
						if pm == nil {
							continue
						}
						if pn := wave3K2Plain(pm["plan_name"], 120); pn != "" && len(planNames) < 3 {
							planNames = append(planNames, pn)
						}
					}
					var fileURLs []string
					for _, inf := range wave3K2Slice(entry["in_network_files"]) {
						fm := wave3K2Map(inf)
						if fm == nil {
							continue
						}
						if loc := SanitizeSchemaHTTPSURL(fm["location"], origURL); loc != "" {
							wave3K2AddLink(&links, seenLinks, loc, origURL)
							if len(fileURLs) < 2 {
								fileURLs = append(fileURLs, loc)
							}
						}
					}
					if aa := wave3K2Map(entry["allowed_amount_file"]); aa != nil {
						if loc := SanitizeSchemaHTTPSURL(aa["location"], origURL); loc != "" {
							wave3K2AddLink(&links, seenLinks, loc, origURL)
						}
					}
					plansJoined := strings.Join(planNames, "; ")
					fileCell := "-"
					if len(fileURLs) > 0 {
						fileCell = "[MRF](" + fileURLs[0] + ")"
					}
					ticRecords = append(ticRecords, map[string]any{
						"plans":          plansJoined,
						"inNetworkFiles": len(wave3K2Slice(entry["in_network_files"])),
						"sampleFileUrl":  wave3K2FirstNonEmpty(append(fileURLs, "")[0]),
					})
					ticRows = append(ticRows, []string{
						escapeDeclMarkdownBrackets(wave3K2FirstNonEmpty(plansJoined, "Plan Group")),
						strconv.Itoa(len(wave3K2Slice(entry["in_network_files"]))),
						fileCell,
					})
				}
				if len(ticRecords) >= wave3K2MaxRecords {
					goto doneStream
				}
			}
		case "blobs":
			hasMRFSignal = true
			arrTok, aErr := dec.Token()
			if aErr != nil {
				goto doneStream
			}
			if arrDelim, isArr := arrTok.(json.Delim); isArr && arrDelim == '[' {
				for dec.More() && len(blobRecords) < wave3K2MaxRecords {
					var b map[string]any
					if iErr := dec.Decode(&b); iErr != nil {
						goto doneStream
					}
					bName := wave3K2Plain(b["name"], 180)
					dl := SanitizeSchemaHTTPSURL(b["downloadUrl"], origURL)
					sz := wave3K2Plain(b["size"], 32)
					if dl != "" {
						wave3K2AddLink(&links, seenLinks, dl, origURL)
					}
					if bName == "" && dl == "" {
						continue
					}
					blobRecords = append(blobRecords, map[string]any{
						"name":        bName,
						"downloadUrl": dl,
						"size":        sz,
					})
					nameCell := escapeDeclMarkdownBrackets(bName)
					if dl != "" {
						nameCell = "[" + nameCell + "](" + dl + ")"
					}
					blobRows = append(blobRows, []string{nameCell, sz})
				}
				if len(blobRecords) >= wave3K2MaxRecords {
					goto doneStream
				}
			}
		default:
			if skipJSONValue(dec) != nil {
				goto doneStream
			}
		}
	}

doneStream:
	if !hasMRFSignal {
		return nil, false
	}

	if len(blobRecords) > 0 {
		title := "UHC Transparency in Coverage Index"
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"File", "Size (Bytes)"}, blobRows),
			Links:     links,
			Records:   blobRecords,
			Returned:  wave3K2IntPtr(len(blobRecords)),
			Truncated: wave3K2BoolPtr(len(blobRecords) >= wave3K2MaxRecords),
		}, true
	}

	if entityName != "" || len(ticRecords) > 0 {
		title := wave3K2FirstNonEmpty(entityName, "CMS Transparency in Coverage Table of Contents")
		var bullets []string
		if entityType != "" {
			bullets = append(bullets, "- **Reporting Entity Type**: "+escapeDeclMarkdownBrackets(entityType))
		}
		if lastUpdated != "" {
			bullets = append(bullets, "- **Last Updated**: "+escapeDeclMarkdownBrackets(lastUpdated))
		}
		if version != "" {
			bullets = append(bullets, "- **Schema Version**: `"+sanitizeDeclInlineCodeVal(version)+"`")
		}
		var md []string
		md = append(md, "# "+escapeDeclMarkdownBrackets(title))
		if len(bullets) > 0 {
			md = append(md, wave3K2JoinBullets(bullets))
		}
		if len(ticRows) > 0 {
			md = append(md, formatDeclarativeGFMTable([]string{"Reporting Plans", "In-Network Files", "Sample File"}, ticRows))
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: lastUpdated,
			Markdown:      strings.Join(md, "\n\n"),
			Links:         links,
			Records:       ticRecords,
			Returned:      wave3K2IntPtr(len(ticRecords)),
			Truncated:     wave3K2BoolPtr(len(ticRecords) >= wave3K2MaxRecords),
		}, true
	}

	title := wave3K2FirstNonEmpty(hospitalName, "Hospital Standard Charges MRF")
	var bullets []string
	if lastUpdated != "" {
		bullets = append(bullets, "- **Last Updated**: "+escapeDeclMarkdownBrackets(lastUpdated))
	}
	if version != "" {
		bullets = append(bullets, "- **CMS Version**: `"+sanitizeDeclInlineCodeVal(version)+"`")
	}
	if len(locationNames) > 0 {
		bullets = append(bullets, "- **Locations**: "+escapeDeclMarkdownBrackets(strings.Join(locationNames, ", ")))
	}
	if len(addresses) > 0 {
		bullets = append(bullets, "- **Address**: "+escapeDeclMarkdownBrackets(strings.Join(addresses, "; ")))
	}
	if len(npis) > 0 {
		bullets = append(bullets, "- **Type 2 NPI**: `"+sanitizeDeclInlineCodeVal(strings.Join(npis, ", "))+"`")
	}

	var md []string
	md = append(md, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		md = append(md, wave3K2JoinBullets(bullets))
	}
	if len(chargeRows) > 0 {
		md = append(md, "## Sample Standard Charges\n\n"+formatDeclarativeGFMTable([]string{"Description", "Code", "Gross Charge", "Discounted Cash"}, chargeRows))
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: lastUpdated,
		Markdown:      strings.Join(md, "\n\n"),
		Records:       chargeRecords,
		Returned:      wave3K2IntPtr(len(chargeRecords)),
		Truncated:     wave3K2BoolPtr(len(chargeRecords) >= wave3K2MaxRecords),
	}, true
}

func wave3K2FormatCMSMRFCSV(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	if isLikelyHTMLSoft404(rawBody) {
		return nil, false
	}
	clean := strings.TrimPrefix(rawBody, "\ufeff")
	r := csv.NewReader(strings.NewReader(clean))
	r.FieldsPerRecord = -1

	row0, err0 := r.Read()
	if err0 != nil || len(row0) < 2 {
		return nil, false
	}

	// CMS MRF v2/v3 CSV puts metadata headers in Row 0, metadata values in Row 1, charge headers in Row 2, and charge rows in Row 3+.
	metaHeaders := make(map[string]int, len(row0))
	for i, h := range row0 {
		metaHeaders[strings.ToLower(strings.TrimSpace(h))] = i
	}
	_, hasHospName := metaHeaders["hospital_name"]
	_, hasVersion := metaHeaders["version"]
	_, hasLastUpd := metaHeaders["last_updated_on"]

	if hasHospName || hasVersion || hasLastUpd {
		row1, err1 := r.Read()
		if err1 != nil {
			return nil, false
		}
		getMeta := func(keys ...string) string {
			for _, k := range keys {
				for hName, idx := range metaHeaders {
					if (hName == k || strings.HasPrefix(hName, k+"|")) && idx < len(row1) {
						if v := strings.TrimSpace(row1[idx]); v != "" {
							return v
						}
					}
				}
			}
			return ""
		}

		hospName := getMeta("hospital_name")
		lastUpd := getMeta("last_updated_on")
		version := getMeta("version")
		locName := getMeta("location_name")
		hospAddr := getMeta("hospital_address")
		npi := getMeta("type_2_npi")
		licenseNum := getMeta("license_number")

		var chargeHeaders []string
		if row2, err2 := r.Read(); err2 == nil {
			chargeHeaders = row2
		}

		var chargeRows [][]string
		var records []map[string]any
		if len(chargeHeaders) > 0 {
			chIdx := make(map[string]int, len(chargeHeaders))
			for i, h := range chargeHeaders {
				chIdx[strings.ToLower(strings.TrimSpace(h))] = i
			}
			getCell := func(row []string, candidates ...string) string {
				for _, c := range candidates {
					if idx, ok := chIdx[c]; ok && idx < len(row) {
						if v := strings.TrimSpace(row[idx]); v != "" {
							return v
						}
					}
				}
				return ""
			}
			for len(records) < wave3K2MaxRecords {
				crow, cErr := r.Read()
				if cErr != nil {
					// Tolerate io.EOF or truncated quote at the 2 MiB boundary.
					break
				}
				desc := getCell(crow, "description")
				code := getCell(crow, "code|1", "code")
				codeType := getCell(crow, "code|1|type", "code_type")
				gross := getCell(crow, "standard_charge|gross", "gross_charge")
				cash := getCell(crow, "standard_charge|discounted_cash", "discounted_cash")
				if desc == "" && code == "" {
					continue
				}
				records = append(records, map[string]any{
					"description":    desc,
					"code":           code,
					"codeType":       codeType,
					"grossCharge":    gross,
					"discountedCash": cash,
				})
				chargeRows = append(chargeRows, []string{
					escapeDeclMarkdownBrackets(desc),
					wave3K2FirstNonEmpty(codeType+" "+code, "-"),
					gross,
					cash,
				})
			}
		}

		title := wave3K2FirstNonEmpty(hospName, "Hospital Standard Charges CSV")
		var bullets []string
		if lastUpd != "" {
			bullets = append(bullets, "- **Last Updated**: "+escapeDeclMarkdownBrackets(lastUpd))
		}
		if version != "" {
			bullets = append(bullets, "- **CMS Version**: `"+sanitizeDeclInlineCodeVal(version)+"`")
		}
		if locName != "" {
			bullets = append(bullets, "- **Location**: "+escapeDeclMarkdownBrackets(locName))
		}
		if hospAddr != "" {
			bullets = append(bullets, "- **Address**: "+escapeDeclMarkdownBrackets(hospAddr))
		}
		if licenseNum != "" {
			bullets = append(bullets, "- **License**: `"+sanitizeDeclInlineCodeVal(licenseNum)+"`")
		}
		if npi != "" {
			bullets = append(bullets, "- **Type 2 NPI**: `"+sanitizeDeclInlineCodeVal(npi)+"`")
		}

		var md []string
		md = append(md, "# "+escapeDeclMarkdownBrackets(title))
		if len(bullets) > 0 {
			md = append(md, wave3K2JoinBullets(bullets))
		}
		if len(chargeRows) > 0 {
			md = append(md, "## Sample Standard Charges\n\n"+formatDeclarativeGFMTable([]string{"Description", "Code", "Gross Charge", "Discounted Cash"}, chargeRows))
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: lastUpd,
			Markdown:      strings.Join(md, "\n\n"),
			Records:       records,
			Returned:      wave3K2IntPtr(len(records)),
			Truncated:     wave3K2BoolPtr(len(records) >= wave3K2MaxRecords),
		}, true
	}

	return nil, false
}

func wave3K2ExtractCMSPriceHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := wave3K2ExtractH1(rawHTML)
	title := wave3K2FirstNonEmpty(h1, wave3K2ExtractMeta(rawHTML, "og:title"), extractTitleLinearQuick(rawHTML))
	if title == "" || wave3K2IsNegativeTitle(title) || wave3K2IsGenericTitle(title) {
		return nil
	}
	var links []string
	seen := make(map[string]bool)
	for _, lnk := range wave3K2ExtractLinks(rawHTML, baseURL, 25) {
		lowU := strings.ToLower(lnk.URL)
		if strings.Contains(lowU, "cms-hpt.txt") || strings.Contains(lowU, "standardcharges") || strings.Contains(lowU, "transparency") {
			wave3K2AddLink(&links, seen, lnk.URL, baseURL)
		}
	}
	bodyMD := wave3K2ExtractMainHTML(rawHTML, baseURL)
	if bodyMD == "" && len(links) == 0 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3K2ExtractMeta(rawHTML, "description"),
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n- **Category**: CMS Price Transparency\n\n" + bodyMD,
		Links:       links,
	}
}

// ── #297 Medicaid NADAC & #300 SBA DKAN ─────────────────────────────────────────────────────────

func wave3K2FormatMedicaidDKANJSON(parsed any, origURL, fallbackTitle string) (*DeclarativeFormattedDoc, bool) {
	switch tv := parsed.(type) {
	case map[string]any:
		if wave3K2IsGenericJSONError(tv) {
			return nil, false
		}
		// DKAN Datastore query response (`{"results":[...], "count":..., "schema":...}`)
		if rawResults := wave3K2Slice(tv["results"]); rawResults != nil {
			if len(rawResults) == 0 {
				return nil, false
			}
			firstRow := wave3K2Map(rawResults[0])
			if firstRow == nil {
				return nil, false
			}
			isNADAC := firstRow["ndc_description"] != nil || firstRow["nadac_per_unit"] != nil
			var headers []string
			var keys []string
			if isNADAC {
				headers = []string{"NDC Description", "NDC", "NADAC / Unit", "Unit", "Effective Date"}
				keys = []string{"ndc_description", "ndc", "nadac_per_unit", "pricing_unit", "effective_date"}
			} else {
				for k := range firstRow {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				if len(keys) > 5 {
					keys = keys[:5]
				}
				headers = append(headers, keys...)
			}
			var rows [][]string
			var records []map[string]any
			for _, el := range rawResults {
				if len(records) >= wave3K2MaxRecords {
					break
				}
				rm := wave3K2Map(el)
				if rm == nil {
					continue
				}
				records = append(records, rm)
				rowCells := make([]string, len(keys))
				for i, k := range keys {
					rowCells[i] = escapeDeclMarkdownBrackets(wave3K2Plain(rm[k], 120))
				}
				rows = append(rows, rowCells)
			}
			if len(records) == 0 {
				return nil, false
			}
			title := fallbackTitle + " — Datastore Query"
			if isNADAC {
				title = "Medicaid NADAC Drug Pricing Query"
			}
			total := len(rawResults)
			if cnt, okC := wave3K2FloatVal(tv["count"]); okC && int(cnt) > total {
				total = int(cnt)
			}
			return &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + fmt.Sprintf("- **Total Matching Rows**: %d\n\n", total) + formatDeclarativeGFMTable(headers, rows),
				Records:   records,
				Total:     wave3K2IntPtr(total),
				Returned:  wave3K2IntPtr(len(records)),
				Truncated: wave3K2BoolPtr(total > len(records)),
			}, true
		}

		// DKAN Metastore single dataset
		title := wave3K2Plain(tv["title"], 280)
		ident := wave3K2Plain(tv["identifier"], 80)
		if title == "" && ident == "" {
			return nil, false
		}
		desc := wave3K2Plain(tv["description"], 1600)
		modified := wave3K2Plain(tv["modified"], 64)
		pubName := ""
		if pub := wave3K2Map(tv["publisher"]); pub != nil {
			if pd := wave3K2Map(pub["data"]); pd != nil {
				pubName = wave3K2Plain(pd["name"], 120)
			} else {
				pubName = wave3K2Plain(pub["name"], 120)
			}
		}
		var links []string
		seen := make(map[string]bool)
		var distRows [][]string
		for _, d := range wave3K2Slice(tv["distribution"]) {
			dm := wave3K2Map(d)
			if dm == nil {
				continue
			}
			inner := dm
			if dd := wave3K2Map(dm["data"]); dd != nil {
				inner = dd
			}
			dl := SanitizeSchemaHTTPSURL(firstNonNilSchemaGo(inner["downloadURL"], inner["accessURL"]), origURL)
			fm := wave3K2Plain(firstNonNilSchemaGo(inner["format"], inner["mediaType"]), 40)
			if dl != "" {
				wave3K2AddLink(&links, seen, dl, origURL)
				distRows = append(distRows, []string{wave3K2FirstNonEmpty(fm, "Data"), "[Download](" + dl + ")"})
			}
		}
		var bullets []string
		if ident != "" {
			bullets = append(bullets, "- **Identifier**: `"+sanitizeDeclInlineCodeVal(ident)+"`")
		}
		if pubName != "" {
			bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(pubName))
		}
		if modified != "" {
			bullets = append(bullets, "- **Modified**: "+escapeDeclMarkdownBrackets(modified))
		}
		var md []string
		md = append(md, "# "+escapeDeclMarkdownBrackets(wave3K2FirstNonEmpty(title, ident)))
		if len(bullets) > 0 {
			md = append(md, wave3K2JoinBullets(bullets))
		}
		if desc != "" {
			md = append(md, escapeDeclMarkdownBlock(desc))
		}
		if len(distRows) > 0 {
			md = append(md, "## Distributions\n\n"+formatDeclarativeGFMTable([]string{"Format", "URL"}, distRows))
		}
		return &DeclarativeFormattedDoc{
			Title:         wave3K2FirstNonEmpty(title, ident),
			Description:   sliceRunesMax(desc, 500),
			PublishedTime: modified,
			Markdown:      strings.Join(md, "\n\n"),
			Links:         links,
			Records:       []map[string]any{{"identifier": ident, "title": title, "modified": modified, "publisher": pubName}},
		}, true

	case []any:
		if len(tv) == 0 {
			return nil, false
		}
		var rows [][]string
		var records []map[string]any
		for _, el := range tv {
			if len(records) >= wave3K2MaxRecords {
				break
			}
			dm := wave3K2Map(el)
			if dm == nil {
				continue
			}
			title := wave3K2Plain(dm["title"], 240)
			ident := wave3K2Plain(dm["identifier"], 80)
			mod := wave3K2Plain(dm["modified"], 48)
			if title == "" && ident == "" {
				continue
			}
			records = append(records, map[string]any{"identifier": ident, "title": title, "modified": mod})
			rows = append(rows, []string{"`" + sanitizeDeclInlineCodeVal(ident) + "`", escapeDeclMarkdownBrackets(title), mod})
		}
		if len(records) == 0 {
			return nil, false
		}
		return &DeclarativeFormattedDoc{
			Title:     fallbackTitle + " Catalog",
			Markdown:  "# " + escapeDeclMarkdownBrackets(fallbackTitle+" Catalog") + "\n\n" + formatDeclarativeGFMTable([]string{"Identifier", "Title", "Modified"}, rows),
			Records:   records,
			Total:     wave3K2IntPtr(len(tv)),
			Returned:  wave3K2IntPtr(len(records)),
			Truncated: wave3K2BoolPtr(len(tv) > len(records)),
		}, true
	}
	return nil, false
}

func wave3K2ExtractMedicaidHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := wave3K2ExtractH1(rawHTML)
	ogTitle := wave3K2ExtractMeta(rawHTML, "og:title")
	rawTitle := extractTitleLinearQuick(rawHTML)
	title := wave3K2FirstNonEmpty(h1, ogTitle, rawTitle)
	if title == "" || wave3K2IsNegativeTitle(title) || wave3K2IsGenericTitle(title) {
		return nil
	}
	// Reject unhydrated DKAN React shell when title is generic "CMS Medicaid Data" and there is no real dataset content.
	if strings.EqualFold(strings.TrimSpace(ogTitle), "cms medicaid data") && h1 == "" && !hasJSONLDScriptToken(rawHTML) {
		return nil
	}
	bodyMD := wave3K2ExtractMainHTML(rawHTML, baseURL)
	if bodyMD == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3K2ExtractMeta(rawHTML, "description"),
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n- **Source**: data.medicaid.gov\n\n" + bodyMD,
	}
}

func wave3K2ExtractSBADSBSHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	// Reject empty React SPA shell on search.certifications.sba.gov / dsbs.sba.gov.
	if (strings.Contains(urlLower, "search.certifications.sba.gov") || strings.Contains(urlLower, "dsbs.sba.gov") || strings.Contains(probeLower, `sba small business search`)) &&
		strings.Contains(probeLower, `<div id="root">`) && !strings.Contains(probeLower, "<h1") && !strings.Contains(probeLower, "<table") {
		return nil
	}
	h1 := wave3K2ExtractH1(rawHTML)
	title := wave3K2FirstNonEmpty(h1, wave3K2ExtractMeta(rawHTML, "og:title"), extractTitleLinearQuick(rawHTML))
	title = strings.TrimSpace(strings.TrimSuffix(title, "| SBA open data"))
	if title == "" || wave3K2IsNegativeTitle(title) || wave3K2IsGenericTitle(title) {
		return nil
	}
	bodyMD := wave3K2ExtractMainHTML(rawHTML, baseURL)
	if bodyMD == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3K2ExtractMeta(rawHTML, "description"),
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n- **Source**: U.S. Small Business Administration (SBA)\n\n" + bodyMD,
	}
}

// ── #298 USPS Addresses v3 & #299 Official Carrier Tracking ─────────────────────────────────────

func wave3K2FormatUSPSAddressesJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave3K2Map(parsed)
	if obj == nil || wave3K2IsGenericJSONError(obj) {
		return nil, false
	}

	if addr := wave3K2Map(obj["address"]); addr != nil {
		street := wave3K2Plain(addr["streetAddress"], 140)
		sec := wave3K2Plain(addr["secondaryAddress"], 80)
		city := wave3K2Plain(addr["city"], 80)
		state := wave3K2Plain(addr["state"], 16)
		zip := wave3K2Plain(addr["ZIPCode"], 16)
		zip4 := wave3K2Plain(addr["ZIPPlus4"], 16)
		if street == "" && city == "" && zip == "" {
			return nil, false
		}
		fullZip := zip
		if zip4 != "" {
			fullZip = zip + "-" + zip4
		}
		fullLine := strings.TrimSpace(strings.Join([]string{street, sec, city, state, fullZip}, " "))
		var bullets []string
		bullets = append(bullets, "- **Street**: "+escapeDeclMarkdownBrackets(wave3K2FirstNonEmpty(strings.TrimSpace(street+" "+sec), "-")))
		bullets = append(bullets, "- **City / State**: "+escapeDeclMarkdownBrackets(strings.Trim(city+", "+state, ", ")))
		if fullZip != "" {
			bullets = append(bullets, "- **ZIP**: `"+sanitizeDeclInlineCodeVal(fullZip)+"`")
		}
		if add := wave3K2Map(obj["additionalInfo"]); add != nil {
			if dpv := wave3K2Plain(add["DPVConfirmation"], 16); dpv != "" {
				bullets = append(bullets, "- **DPV Confirmation**: `"+sanitizeDeclInlineCodeVal(dpv)+"`")
			}
			if cr := wave3K2Plain(add["carrierRoute"], 16); cr != "" {
				bullets = append(bullets, "- **Carrier Route**: `"+sanitizeDeclInlineCodeVal(cr)+"`")
			}
			if biz := wave3K2Plain(add["business"], 16); biz != "" {
				bullets = append(bullets, "- **Business**: "+biz)
			}
		}
		title := "USPS Standardized Address: " + fullLine
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + wave3K2JoinBullets(bullets),
			Records: []map[string]any{{
				"streetAddress":    street,
				"secondaryAddress": sec,
				"city":             city,
				"state":            state,
				"zipCode":          zip,
				"zipPlus4":         zip4,
			}},
		}, true
	}

	// /addresses/v3/city-state
	city := wave3K2Plain(obj["city"], 80)
	state := wave3K2Plain(obj["state"], 16)
	zip := wave3K2Plain(obj["ZIPCode"], 16)
	if city == "" && state == "" && zip == "" {
		return nil, false
	}
	title := fmt.Sprintf("USPS City/State Lookup: %s, %s %s", city, state, zip)
	bullets := []string{
		"- **City**: " + escapeDeclMarkdownBrackets(city),
		"- **State**: " + escapeDeclMarkdownBrackets(state),
		"- **ZIP Code**: `" + sanitizeDeclInlineCodeVal(zip) + "`",
	}
	return &DeclarativeFormattedDoc{
		Title:    strings.TrimSpace(title),
		Markdown: "# " + escapeDeclMarkdownBrackets(strings.TrimSpace(title)) + "\n\n" + wave3K2JoinBullets(bullets),
		Records:  []map[string]any{{"city": city, "state": state, "zipCode": zip}},
	}, true
}

func wave3K2ExtractUSPSDocsHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := wave3K2ExtractH1(rawHTML)
	title := wave3K2FirstNonEmpty(h1, wave3K2ExtractMeta(rawHTML, "og:title"), extractTitleLinearQuick(rawHTML))
	if title == "" || wave3K2IsNegativeTitle(title) || wave3K2IsGenericTitle(title) {
		return nil
	}
	bodyMD := wave3K2ExtractMainHTML(rawHTML, baseURL)
	if bodyMD == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n- **Source**: USPS Developer Portal\n\n" + bodyMD,
	}
}

func wave3K2FormatCarrierTrackingJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave3K2Map(parsed)
	if obj == nil || wave3K2IsGenericJSONError(obj) {
		return nil, false
	}

	// 1. USPS Tracking v3
	if tn := wave3K2Plain(obj["trackingNumber"], 64); tn != "" || obj["trackingEvents"] != nil {
		status := wave3K2Plain(wave3K2FirstNonEmpty(wave3K2StringVal(obj["status"]), wave3K2StringVal(obj["statusCategory"])), 120)
		summary := wave3K2Plain(obj["statusSummary"], 300)
		expected := wave3K2Plain(obj["expectedDeliveryDate"], 64)
		mailClass := wave3K2Plain(obj["mailClass"], 80)

		var rows [][]string
		var records []map[string]any
		for _, ev := range wave3K2Slice(obj["trackingEvents"]) {
			if len(records) >= wave3K2MaxRecords {
				break
			}
			em := wave3K2Map(ev)
			if em == nil {
				continue
			}
			ts := wave3K2Plain(em["eventTimestamp"], 64)
			evType := wave3K2Plain(em["eventType"], 160)
			loc := strings.Trim(strings.Join([]string{
				wave3K2Plain(em["eventCity"], 64),
				wave3K2Plain(em["eventState"], 16),
				wave3K2Plain(em["eventZIP"], 16),
			}, ", "), ", ")
			records = append(records, map[string]any{
				"carrier":        "USPS",
				"trackingNumber": tn,
				"timestamp":      ts,
				"event":          evType,
				"location":       loc,
			})
			rows = append(rows, []string{ts, escapeDeclMarkdownBrackets(evType), escapeDeclMarkdownBrackets(loc)})
		}
		if tn == "" && len(records) == 0 {
			return nil, false
		}
		if len(records) == 0 {
			records = []map[string]any{{"carrier": "USPS", "trackingNumber": tn, "status": status}}
		}
		title := "USPS Tracking: " + wave3K2FirstNonEmpty(tn, status)
		var bullets []string
		bullets = append(bullets, "- **Carrier**: USPS")
		if tn != "" {
			bullets = append(bullets, "- **Tracking Number**: `"+sanitizeDeclInlineCodeVal(tn)+"`")
		}
		if status != "" {
			bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(status))
		}
		if mailClass != "" {
			bullets = append(bullets, "- **Service**: "+escapeDeclMarkdownBrackets(mailClass))
		}
		if expected != "" {
			bullets = append(bullets, "- **Expected Delivery**: "+escapeDeclMarkdownBrackets(expected))
		}
		var md []string
		md = append(md, "# "+escapeDeclMarkdownBrackets(title), wave3K2JoinBullets(bullets))
		if summary != "" {
			md = append(md, escapeDeclMarkdownBlock(summary))
		}
		if len(rows) > 0 {
			md = append(md, "## Checkpoints\n\n"+formatDeclarativeGFMTable([]string{"Timestamp", "Event", "Location"}, rows))
		}
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: strings.Join(md, "\n\n"),
			Records:  records,
		}, true
	}

	// 2. UPS Track v1 (`trackResponse.shipment[0].package[0]`)
	if tr := wave3K2Map(obj["trackResponse"]); tr != nil {
		ships := wave3K2Slice(tr["shipment"])
		if len(ships) == 0 {
			return nil, false
		}
		ship := wave3K2Map(ships[0])
		if ship == nil {
			return nil, false
		}
		pkgs := wave3K2Slice(ship["package"])
		if len(pkgs) == 0 {
			return nil, false
		}
		pkg := wave3K2Map(pkgs[0])
		if pkg == nil {
			return nil, false
		}
		tn := wave3K2Plain(pkg["trackingNumber"], 64)
		curStatus := ""
		if cs := wave3K2Map(pkg["currentStatus"]); cs != nil {
			curStatus = wave3K2Plain(cs["description"], 120)
		}
		delivDate := ""
		if dd := wave3K2Slice(pkg["deliveryDate"]); len(dd) > 0 {
			if dm := wave3K2Map(dd[0]); dm != nil {
				delivDate = wave3K2Plain(dm["date"], 32)
			}
		}

		var rows [][]string
		var records []map[string]any
		for _, act := range wave3K2Slice(pkg["activity"]) {
			if len(records) >= wave3K2MaxRecords {
				break
			}
			am := wave3K2Map(act)
			if am == nil {
				continue
			}
			dt := strings.TrimSpace(wave3K2Plain(am["date"], 16) + " " + wave3K2Plain(am["time"], 16))
			stDesc := ""
			if sm := wave3K2Map(am["status"]); sm != nil {
				stDesc = wave3K2Plain(sm["description"], 160)
			}
			if curStatus == "" {
				curStatus = stDesc
			}
			locStr := ""
			if lm := wave3K2Map(am["location"]); lm != nil {
				if addr := wave3K2Map(lm["address"]); addr != nil {
					locStr = strings.Trim(strings.Join([]string{
						wave3K2Plain(addr["city"], 64),
						wave3K2Plain(addr["stateProvince"], 16),
						wave3K2Plain(addr["countryCode"], 16),
					}, ", "), ", ")
				}
			}
			records = append(records, map[string]any{
				"carrier":        "UPS",
				"trackingNumber": tn,
				"timestamp":      dt,
				"event":          stDesc,
				"location":       locStr,
			})
			rows = append(rows, []string{dt, escapeDeclMarkdownBrackets(stDesc), escapeDeclMarkdownBrackets(locStr)})
		}
		if tn == "" && len(records) == 0 {
			return nil, false
		}
		if len(records) == 0 {
			records = []map[string]any{{"carrier": "UPS", "trackingNumber": tn, "status": curStatus}}
		}
		title := "UPS Tracking: " + wave3K2FirstNonEmpty(tn, curStatus)
		var bullets []string
		bullets = append(bullets, "- **Carrier**: UPS")
		if tn != "" {
			bullets = append(bullets, "- **Tracking Number**: `"+sanitizeDeclInlineCodeVal(tn)+"`")
		}
		if curStatus != "" {
			bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(curStatus))
		}
		if delivDate != "" {
			bullets = append(bullets, "- **Delivery Date**: "+escapeDeclMarkdownBrackets(delivDate))
		}
		var md []string
		md = append(md, "# "+escapeDeclMarkdownBrackets(title), wave3K2JoinBullets(bullets))
		if len(rows) > 0 {
			md = append(md, "## Checkpoints\n\n"+formatDeclarativeGFMTable([]string{"Timestamp", "Event", "Location"}, rows))
		}
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: strings.Join(md, "\n\n"),
			Records:  records,
		}, true
	}

	// 3. FedEx Track v1 (`output.completeTrackResults[0].trackResults[0]`)
	if outMap := wave3K2Map(obj["output"]); outMap != nil {
		complete := wave3K2Slice(outMap["completeTrackResults"])
		if len(complete) == 0 {
			return nil, false
		}
		c0 := wave3K2Map(complete[0])
		if c0 == nil {
			return nil, false
		}
		trs := wave3K2Slice(c0["trackResults"])
		if len(trs) == 0 {
			return nil, false
		}
		tr0 := wave3K2Map(trs[0])
		if tr0 == nil || wave3K2Map(tr0["error"]) != nil {
			return nil, false
		}
		tn := ""
		if tni := wave3K2Map(tr0["trackingNumberInfo"]); tni != nil {
			tn = wave3K2Plain(tni["trackingNumber"], 64)
		}
		status := ""
		if lsd := wave3K2Map(tr0["latestStatusDetail"]); lsd != nil {
			status = wave3K2Plain(firstNonNilSchemaGo(lsd["statusByLocale"], lsd["description"]), 120)
		}
		var rows [][]string
		var records []map[string]any
		for _, se := range wave3K2Slice(tr0["scanEvents"]) {
			if len(records) >= wave3K2MaxRecords {
				break
			}
			sem := wave3K2Map(se)
			if sem == nil {
				continue
			}
			dt := wave3K2Plain(sem["date"], 48)
			desc := wave3K2Plain(sem["eventDescription"], 160)
			locStr := ""
			if sl := wave3K2Map(sem["scanLocation"]); sl != nil {
				locStr = strings.Trim(strings.Join([]string{
					wave3K2Plain(sl["city"], 64),
					wave3K2Plain(sl["stateOrProvinceCode"], 16),
					wave3K2Plain(sl["countryCode"], 16),
				}, ", "), ", ")
			}
			records = append(records, map[string]any{
				"carrier":        "FedEx",
				"trackingNumber": tn,
				"timestamp":      dt,
				"event":          desc,
				"location":       locStr,
			})
			rows = append(rows, []string{dt, escapeDeclMarkdownBrackets(desc), escapeDeclMarkdownBrackets(locStr)})
		}
		if tn == "" && len(records) == 0 {
			return nil, false
		}
		if len(records) == 0 {
			records = []map[string]any{{"carrier": "FedEx", "trackingNumber": tn, "status": status}}
		}
		title := "FedEx Tracking: " + wave3K2FirstNonEmpty(tn, status)
		var bullets []string
		bullets = append(bullets, "- **Carrier**: FedEx")
		if tn != "" {
			bullets = append(bullets, "- **Tracking Number**: `"+sanitizeDeclInlineCodeVal(tn)+"`")
		}
		if status != "" {
			bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(status))
		}
		var md []string
		md = append(md, "# "+escapeDeclMarkdownBrackets(title), wave3K2JoinBullets(bullets))
		if len(rows) > 0 {
			md = append(md, "## Checkpoints\n\n"+formatDeclarativeGFMTable([]string{"Timestamp", "Event", "Location"}, rows))
		}
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: strings.Join(md, "\n\n"),
			Records:  records,
		}, true
	}

	return nil, false
}
