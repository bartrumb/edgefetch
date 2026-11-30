package extract

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	stdhtml "html"
	"io"
	"math"
	"net/url"
	"strconv"
	"strings"
)

const (
	wave3ScholarlyMaxHTMLBytes = 2 * 1024 * 1024
	wave3ScholarlyMaxJSONBytes = 4 * 1024 * 1024
	wave3ScholarlyMaxTextBytes = 2 * 1024 * 1024
	wave3ScholarlyMaxRecords   = 25
)

func wave3ScholarlyTruncateDesc(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= 260 {
		return s
	}
	cut := sliceRunesMax(s, 260)
	if len(cut) < len(s) {
		return strings.TrimSpace(cut) + "..."
	}
	return s
}

var (
	wave3ScholarlyRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|406|401|403|429|page\s+not\s+found|page\s+cannot\s+be\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|making\s+sure\s+you'?re\s+not\s+a\s+bot|vercel\s+security\s+checkpoint|forbidden|under\s+heavy\s+load)(?:\b|$)`)
	wave3ScholarlyRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3ScholarlyRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3ScholarlyRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|orcid|report\s*[\x{203a}>]\s*reporter|award\s+details\s*-\s*nsf\s+award\s+search|nsf\s+award\s+search|semantic\s+scholar|datacite\s+commons|core|ror|ssrn)$`)
	wave3ScholarlyRxHTMLTag       = newLazyRegexp(`<[^>]+>`)
	wave3ScholarlyRxSpaceCollapse = newLazyRegexp(`[ \t\r\n]+`)
	wave3ScholarlyRxSlashDate     = newLazyRegexp(`^(\d{1,2})/(\d{1,2})/(\d{4})$`)
	wave3ScholarlyRxYYYYSlashDate = newLazyRegexp(`^(\d{4})/(\d{1,2})/(\d{1,2})$`)
	wave3ScholarlyRxISODate       = newLazyRegexp(`^(\d{4})(?:-(\d{2})(?:-(\d{2}))?)?`)
	wave3ScholarlyRxDOI           = newLazyRegexp(`^10\.\d{4,9}/\S+$`)
	wave3ScholarlyRxORCID         = newLazyRegexp(`^0000-\d{4}-\d{4}-\d{3}[\dX]$`)
	wave3ScholarlyRxROR           = newLazyRegexp(`^0[a-z0-9]{6}\d{2}$`)
	wave3ScholarlyRxNextData      = newLazyRegexp(`(?is)<script\b[^>]*\bid\s*=\s*["']__NEXT_DATA__["'][^>]*>(.*?)</script>`)
)

// registerBuiltinHTMLModesWave3Scholarly registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Scholarly() {
	RegisterWave3ScholarlyHTMLModes()
}

// RegisterWave3ScholarlyHTMLModes registers all 14 Category L Research & Scholarly HTML modes (#301-#314).
func RegisterWave3ScholarlyHTMLModes() {
	for _, mode := range []string{
		"semantic_scholar_html",
		"unpaywall_html",
		"core_ac_html",
		"orcid_html",
		"ror_html",
		"dblp_html",
		"biorxiv_medrxiv_html",
		"nasa_ads_html",
		"nih_reporter_html",
		"nsf_awards_html",
		"doe_osti_html",
		"research_repo_pack_html",
		"datacite_html",
		"ssrn_nber_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3ScholarlyRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3ScholarlyHTMLMode reports whether mode is one of the 14 Category L HTML extractors (#301-#314).
func IsWave3ScholarlyHTMLMode(mode string) bool {
	switch mode {
	case "semantic_scholar_html",
		"unpaywall_html",
		"core_ac_html",
		"orcid_html",
		"ror_html",
		"dblp_html",
		"biorxiv_medrxiv_html",
		"nasa_ads_html",
		"nih_reporter_html",
		"nsf_awards_html",
		"doe_osti_html",
		"research_repo_pack_html",
		"datacite_html",
		"ssrn_nber_html":
		return true
	default:
		return false
	}
}

// IsWave3ScholarlyJSONMode reports whether mode is one of the Category L JSON formatters (#301-#313).
func IsWave3ScholarlyJSONMode(mode string) bool {
	switch mode {
	case "semantic_scholar_json",
		"unpaywall_json",
		"core_ac_json",
		"orcid_json",
		"ror_json",
		"dblp_json",
		"biorxiv_medrxiv_json",
		"nasa_ads_json",
		"nih_reporter_json",
		"nsf_awards_json",
		"doe_osti_json",
		"research_repo_pack_json",
		"datacite_json":
		return true
	default:
		return false
	}
}

// IsWave3ScholarlyTextMode reports whether mode is a Category L text/XML formatter (`dblp_xml`).
func IsWave3ScholarlyTextMode(mode string) bool {
	return mode == "dblp_xml"
}

func wave3ScholarlyDefaultExtractorID(mode string) string {
	switch mode {
	case "semantic_scholar_html", "semantic_scholar_json":
		return "semantic-scholar"
	case "unpaywall_html", "unpaywall_json":
		return "unpaywall"
	case "core_ac_html", "core_ac_json":
		return "core-ac"
	case "orcid_html", "orcid_json":
		return "orcid"
	case "ror_html", "ror_json":
		return "ror"
	case "dblp_html", "dblp_json", "dblp_xml":
		return "dblp"
	case "biorxiv_medrxiv_html", "biorxiv_medrxiv_json":
		return "biorxiv-medrxiv"
	case "nasa_ads_html", "nasa_ads_json":
		return "nasa-ads"
	case "nih_reporter_html", "nih_reporter_json":
		return "nih-reporter"
	case "nsf_awards_html", "nsf_awards_json":
		return "nsf-awards"
	case "doe_osti_html", "doe_osti_json":
		return "doe-osti"
	case "research_repo_pack_html", "research_repo_pack_json":
		return "research-repo-pack"
	case "datacite_html", "datacite_json":
		return "datacite"
	case "ssrn_nber_html":
		return "ssrn-nber"
	default:
		return ""
	}
}

// Wave3ScholarlyRunHTML executes a Category L HTML extractor and returns DeclarativePostFetchResult.
func Wave3ScholarlyRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3ScholarlyHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3ScholarlyMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3ScholarlyMaxHTMLBytes)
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

	if !wave3ScholarlyMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if wave3ScholarlyHasCommonNegativeShell(rawHTML, probeLower, urlLower) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3ScholarlyDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "semantic_scholar_html":
		res = wave3ScholarlyExtractAcademicMetaHTML(rawHTML, baseURL, extractorID, "semantic-scholar")
	case "unpaywall_html":
		res = wave3ScholarlyExtractInfoPageHTML(rawHTML, baseURL, extractorID, "unpaywall")
	case "core_ac_html":
		res = wave3ScholarlyExtractAcademicMetaHTML(rawHTML, baseURL, extractorID, "core-ac")
	case "orcid_html":
		res = wave3ScholarlyExtractORCIDHTML(rawHTML, probeLower, baseURL, extractorID)
	case "ror_html":
		res = wave3ScholarlyExtractRORHTML(rawHTML, baseURL, extractorID)
	case "dblp_html":
		res = wave3ScholarlyExtractDBLPHTML(rawHTML, probeLower, baseURL, extractorID)
	case "biorxiv_medrxiv_html":
		res = wave3ScholarlyExtractAcademicMetaHTML(rawHTML, baseURL, extractorID, "biorxiv-medrxiv")
	case "nasa_ads_html":
		res = wave3ScholarlyExtractAcademicMetaHTML(rawHTML, baseURL, extractorID, "nasa-ads")
	case "nih_reporter_html":
		res = wave3ScholarlyExtractNIHReporterHTML(rawHTML, probeLower, baseURL, extractorID)
	case "nsf_awards_html":
		res = wave3ScholarlyExtractNSFAwardsHTML(rawHTML, probeLower, baseURL, extractorID)
	case "doe_osti_html":
		res = wave3ScholarlyExtractAcademicMetaHTML(rawHTML, baseURL, extractorID, "doe-osti")
	case "research_repo_pack_html":
		res = wave3ScholarlyExtractRepoPackHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	case "datacite_html":
		res = wave3ScholarlyExtractDataCiteHTML(rawHTML, baseURL, extractorID)
	case "ssrn_nber_html":
		res = wave3ScholarlyExtractSSRNNBERHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3ScholarlyFinalizePostFetch(res)
}

// RunWave3ScholarlyHTMLMode executes a Category L HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3ScholarlyHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3ScholarlyRunHTML(mode, rawHTML, baseURL, wave3ScholarlyDefaultExtractorID(mode))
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

// FormatWave3ScholarlyJSONDoc formats a Category L JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3ScholarlyJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3ScholarlyJSONMode(mode) || len(raw) == 0 || len(raw) > wave3ScholarlyMaxJSONBytes {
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
	case "semantic_scholar_json":
		doc, handled = wave3ScholarlyFormatSemanticScholarJSON(parsed, origURL)
	case "unpaywall_json":
		doc, handled = wave3ScholarlyFormatUnpaywallJSON(parsed, origURL)
	case "core_ac_json":
		doc, handled = wave3ScholarlyFormatCoreACJSON(parsed, origURL)
	case "orcid_json":
		doc, handled = wave3ScholarlyFormatORCIDJSON(parsed, origURL)
	case "ror_json":
		doc, handled = wave3ScholarlyFormatRORJSON(parsed, origURL)
	case "dblp_json":
		doc, handled = wave3ScholarlyFormatDBLPJSON(parsed, origURL)
	case "biorxiv_medrxiv_json":
		doc, handled = wave3ScholarlyFormatBioRxivJSON(parsed, origURL)
	case "nasa_ads_json":
		doc, handled = wave3ScholarlyFormatNASAADSJSON(parsed, origURL)
	case "nih_reporter_json":
		doc, handled = wave3ScholarlyFormatNIHReporterJSON(parsed, origURL)
	case "nsf_awards_json":
		doc, handled = wave3ScholarlyFormatNSFAwardsJSON(parsed, origURL)
	case "doe_osti_json":
		doc, handled = wave3ScholarlyFormatDOEOSTIJSON(parsed, origURL)
	case "research_repo_pack_json":
		doc, handled = wave3ScholarlyFormatRepoPackJSON(parsed, origURL)
	case "datacite_json":
		doc, handled = wave3ScholarlyFormatDataCiteJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3ScholarlyFinalizeDoc(doc), true
}

// FormatWave3ScholarlyJSONMode formats a Category L JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3ScholarlyJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3ScholarlyJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3ScholarlyTextDoc formats a Category L text/XML twin payload (`dblp_xml`).
func FormatWave3ScholarlyTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3ScholarlyTextMode(mode) || len(rawBody) == 0 {
		return nil, false
	}
	if len(rawBody) > wave3ScholarlyMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, wave3ScholarlyMaxTextBytes)
	}
	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "dblp_xml":
		doc, handled = wave3ScholarlyFormatDBLPXML(rawBody, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3ScholarlyFinalizeDoc(doc), true
}

// FormatWave3ScholarlyTextMode formats a Category L text/XML payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3ScholarlyTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3ScholarlyTextDoc(mode, rawBody, params, origURL)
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

func wave3ScholarlyMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "semantic_scholar_html":
		return strings.Contains(probeLower, "citation_title") ||
			strings.Contains(probeLower, "paper-detail-title") ||
			strings.Contains(probeLower, "scholarlyarticle") ||
			(strings.Contains(urlLower, "semanticscholar.org") && strings.Contains(probeLower, "<h1"))
	case "unpaywall_html":
		return strings.Contains(urlLower, "unpaywall.org") || strings.Contains(probeLower, "unpaywall")
	case "core_ac_html":
		return strings.Contains(probeLower, "citation_title") ||
			strings.Contains(probeLower, "scholarlyarticle") ||
			(strings.Contains(urlLower, "core.ac.uk") && strings.Contains(probeLower, "<h1"))
	case "orcid_html":
		return strings.Contains(urlLower, "orcid.org") ||
			strings.Contains(probeLower, "orcid.org") ||
			strings.Contains(probeLower, "given-names")
	case "ror_html":
		return strings.Contains(urlLower, "ror.org") ||
			strings.Contains(probeLower, "ror.org") ||
			strings.Contains(probeLower, "research organization registry")
	case "dblp_html":
		return strings.Contains(probeLower, "publ-list") ||
			strings.Contains(probeLower, `class="data"`) ||
			strings.Contains(probeLower, `id="headline"`) ||
			strings.Contains(probeLower, "dblp.org")
	case "biorxiv_medrxiv_html":
		return strings.Contains(probeLower, "citation_title") ||
			strings.Contains(probeLower, "highwire-cite-title") ||
			strings.Contains(probeLower, "biorxiv") ||
			strings.Contains(probeLower, "medrxiv")
	case "nasa_ads_html":
		return strings.Contains(probeLower, "citation_title") ||
			strings.Contains(probeLower, "s-abstract-content") ||
			strings.Contains(probeLower, "adsabs")
	case "nih_reporter_html":
		return strings.Contains(urlLower, "reporter.nih.gov") ||
			strings.Contains(probeLower, "reporter.nih.gov") ||
			strings.Contains(probeLower, "project_title")
	case "nsf_awards_html":
		return strings.Contains(urlLower, "nsf.gov") ||
			strings.Contains(probeLower, "awardsearch") ||
			strings.Contains(probeLower, "nsf award")
	case "doe_osti_html":
		return strings.Contains(probeLower, "citation_title") ||
			strings.Contains(probeLower, "biblio-title") ||
			strings.Contains(urlLower, "osti.gov")
	case "research_repo_pack_html":
		return strings.Contains(probeLower, "citation_title") ||
			strings.Contains(probeLower, "application/ld+json") ||
			strings.Contains(urlLower, "zenodo.org") ||
			strings.Contains(urlLower, "datadryad.org") ||
			strings.Contains(urlLower, "osf.io") ||
			strings.Contains(urlLower, "figshare.com")
	case "datacite_html":
		return strings.Contains(urlLower, "commons.datacite.org") ||
			strings.Contains(probeLower, "datacite commons") ||
			strings.Contains(probeLower, "application/ld+json")
	case "ssrn_nber_html":
		return strings.Contains(probeLower, "citation_title") ||
			strings.Contains(probeLower, "citation_doi") ||
			strings.Contains(probeLower, "abstract-text") ||
			strings.Contains(urlLower, "nber.org") ||
			strings.Contains(urlLower, "ssrn.com")
	default:
		return false
	}
}

func wave3ScholarlyIsNegativeURL(urlLower string) bool {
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

func wave3ScholarlyIsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave3ScholarlyRxNotFoundTitle.MatchString(t) ||
		wave3ScholarlyRxMaintTitle.MatchString(t) ||
		wave3ScholarlyRxErrorTitle.MatchString(t)
}

func wave3ScholarlyIsGenericTitle(title string) bool {
	return wave3ScholarlyRxGenericTitle.MatchString(strings.TrimSpace(title))
}

func wave3ScholarlyHasCommonNegativeShell(rawHTML, probeLower, urlLower string) bool {
	if wave3ScholarlyIsNegativeURL(urlLower) {
		return true
	}
	rawLower := asciiLowerExtractString(rawHTML)
	hasRealBodyMarkers := hasJSONLDScriptToken(rawHTML) ||
		strings.Contains(rawLower, "<h1") ||
		strings.Contains(rawLower, "<article") ||
		strings.Contains(rawLower, "<table") ||
		strings.Contains(rawLower, `name="citation_title"`) ||
		strings.Contains(rawLower, `name='citation_title'`)
	for _, marker := range []string{
		"cf-browser-verification",
		"cf-turnstile",
		"challenge-platform",
		"_cf_chl_opt",
		"cf_chl_opt",
		"attention required! | cloudflare",
		"just a moment...",
		"anubis_version",
		"anubis_challenge",
		"making sure you're not a bot!",
		"vercel security checkpoint",
		"we're verifying your browser",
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
		"this website is under heavy load (queue full)",
		"scheduled maintenance",
		"down for maintenance",
		"temporarily unavailable",
	} {
		if strings.Contains(probeLower, marker) {
			return true
		}
	}
	if len(rawHTML) < 16384 && !hasRealBodyMarkers &&
		(strings.Contains(probeLower, "x-amzn-waf") || strings.Contains(probeLower, "awswaf")) {
		return true
	}
	title := extractTitleLinearQuick(rawHTML)
	if wave3ScholarlyIsNegativeTitle(title) {
		return true
	}
	if canon := strings.ToLower(extractMetaContentDeclHTML(rawHTML, "og:url")); strings.HasSuffix(canon, "/404") || strings.Contains(canon, "/404?") {
		return true
	}
	if (strings.Contains(rawLower, "<app-root></app-root>") || strings.Contains(rawLower, "<app-root ")) &&
		!hasRealBodyMarkers {
		return true
	}
	if wave3HasEmptyRootDivShell(rawHTML, probeLower, true) && !hasRealBodyMarkers {
		return true
	}
	return false
}

func wave3ScholarlyIsGenericJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	for _, k := range []string{"error", "errors", "error_message", "errorMessage", "errorCode", "error-code", "error_description", "developer-message", "fault"} {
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
			case float64, int, int64, json.Number:
				if f, fOK := wave3ScholarlyFloatVal(tv); fOK && f != 0 {
					return true
				}
			}
		}
	}
	for _, k := range []string{"error_code", "statusCode", "status_code", "HTTP_status_code", "status-code"} {
		if f, ok := wave3ScholarlyFloatVal(obj[k]); ok && f >= 400 {
			return true
		}
	}
	if st := strings.ToUpper(wave3ScholarlyPlain(obj["status"], 48)); st == "ERROR" || st == "NOT_FOUND" || st == "PERMISSION_DENIED" || st == "UNAUTHENTICATED" || st == "UNAUTHORIZED" {
		return true
	}
	if msg := wave3ScholarlyPlain(obj["message"], 240); msg != "" && len(obj) <= 4 {
		lm := strings.ToLower(msg)
		if strings.Contains(lm, "unauthorized") ||
			strings.Contains(lm, "not found") ||
			strings.Contains(lm, "invalid") ||
			strings.Contains(lm, "forbidden") ||
			strings.Contains(lm, "missing") ||
			strings.Contains(lm, "authentication") {
			return true
		}
	}
	return false
}

func wave3ScholarlyIntPtr(n int) *int    { return &n }
func wave3ScholarlyBoolPtr(b bool) *bool { return &b }

func wave3ScholarlyFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave3ScholarlyMaxRecords {
		if doc.Total == nil {
			doc.Total = wave3ScholarlyIntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave3ScholarlyMaxRecords]
		doc.Returned = wave3ScholarlyIntPtr(len(doc.Records))
		doc.Truncated = wave3ScholarlyBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return nil
}

func wave3ScholarlyFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3ScholarlyMaxRecords {
		if res.Total == nil {
			res.Total = wave3ScholarlyIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3ScholarlyMaxRecords]
		res.Returned = wave3ScholarlyIntPtr(len(res.Records))
		res.Truncated = wave3ScholarlyBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3ScholarlyCleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = wave3ScholarlyRxHTMLTag.ReplaceAllString(s, " ")
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
		if strings.IndexByte(s, '<') >= 0 {
			s = wave3ScholarlyRxHTMLTag.ReplaceAllString(s, " ")
		}
	}
	if !strings.ContainsAny(s, "\t\r\n") && !strings.Contains(s, "  ") {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(wave3ScholarlyRxSpaceCollapse.ReplaceAllString(s, " "))
}

func wave3ScholarlyStringVal(v any) string {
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

func wave3ScholarlyFloatVal(v any) (float64, bool) {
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

func wave3ScholarlyPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3ScholarlyStringVal(v), maxLen)
}

func wave3ScholarlyFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3ScholarlyAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3ScholarlyNormalizeDOI(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	for _, pref := range []string{
		"https://doi.org/",
		"http://doi.org/",
		"https://dx.doi.org/",
		"http://dx.doi.org/",
		"doi:",
	} {
		if strings.HasPrefix(low, pref) {
			s = strings.TrimSpace(s[len(pref):])
			break
		}
	}
	if !wave3ScholarlyRxDOI.MatchString(s) {
		return ""
	}
	return s
}

func wave3ScholarlyNormalizeORCID(raw string) string {
	s := strings.TrimSpace(raw)
	low := strings.ToLower(s)
	for _, pref := range []string{"https://orcid.org/", "http://orcid.org/"} {
		if strings.HasPrefix(low, pref) {
			s = strings.TrimSpace(s[len(pref):])
			break
		}
	}
	s = strings.ToUpper(strings.Trim(s, "/"))
	if !wave3ScholarlyRxORCID.MatchString(s) {
		return ""
	}
	return s
}

func wave3ScholarlyNormalizeRORID(raw string) string {
	s := strings.TrimSpace(raw)
	low := strings.ToLower(s)
	for _, pref := range []string{"https://ror.org/", "http://ror.org/"} {
		if strings.HasPrefix(low, pref) {
			s = strings.TrimSpace(s[len(pref):])
			break
		}
	}
	s = strings.ToLower(strings.Trim(s, "/"))
	if !wave3ScholarlyRxROR.MatchString(s) {
		return ""
	}
	return s
}

func wave3ScholarlyNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 48)
	if s == "" {
		return ""
	}
	if m := wave3ScholarlyRxYYYYSlashDate.FindStringSubmatch(s); len(m) == 4 {
		mo, _ := strconv.Atoi(m[2])
		da, _ := strconv.Atoi(m[3])
		if mo >= 1 && mo <= 12 && da >= 1 && da <= 31 {
			return fmt.Sprintf("%s-%02d-%02d", m[1], mo, da)
		}
	}
	if m := wave3ScholarlyRxSlashDate.FindStringSubmatch(s); len(m) == 4 {
		mo, _ := strconv.Atoi(m[1])
		da, _ := strconv.Atoi(m[2])
		if mo >= 1 && mo <= 12 && da >= 1 && da <= 31 {
			return fmt.Sprintf("%s-%02d-%02d", m[3], mo, da)
		}
	}
	if m := wave3ScholarlyRxISODate.FindStringSubmatch(s); len(m) >= 2 && m[1] != "" {
		if m[2] != "" && m[3] != "" {
			return m[1] + "-" + m[2] + "-" + m[3]
		}
		if m[2] != "" {
			return m[1] + "-" + m[2]
		}
		return m[1]
	}
	return s
}

func wave3ScholarlyMapAt(m map[string]any, keys ...string) map[string]any {
	cur := m
	for _, k := range keys {
		if cur == nil {
			return nil
		}
		nxt, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = nxt
	}
	return cur
}

func wave3ScholarlyValAt(m map[string]any, keys ...string) any {
	if len(keys) == 0 || m == nil {
		return nil
	}
	cur := m
	for i := 0; i < len(keys)-1; i++ {
		nxt, ok := cur[keys[i]].(map[string]any)
		if !ok {
			return nil
		}
		cur = nxt
	}
	return cur[keys[len(keys)-1]]
}

func wave3ScholarlyJoinStrings(arr any, limit int) []string {
	list, ok := arr.([]any)
	if !ok || len(list) == 0 {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if limit > 0 && len(out) >= limit {
			break
		}
		if s := wave3ScholarlyPlain(item, 180); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func wave3ScholarlyFormatAmount(v any) string {
	f, ok := wave3ScholarlyFloatVal(v)
	if !ok {
		return ""
	}
	n := int64(math.Round(f))
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var out strings.Builder
	if neg {
		out.WriteByte('-')
	}
	rem := len(s) % 3
	if rem > 0 {
		out.WriteString(s[:rem])
		out.WriteByte(',')
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			out.WriteByte(',')
		}
		out.WriteString(s[i : i+3])
	}
	return out.String()
}

// ── #301 Semantic Scholar JSON ──────────────────────────────────────────────────────────────────

func wave3ScholarlyFormatSemanticScholarJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || wave3ScholarlyIsGenericJSONError(m) {
		return nil, false
	}

	// Search/batch list (`data: [...]`)
	if dataArr, okD := m["data"].([]any); okD {
		if len(dataArr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, it := range dataArr {
			if len(recs) >= wave3ScholarlyMaxRecords {
				break
			}
			pm, okPM := it.(map[string]any)
			if !okPM {
				continue
			}
			title := wave3ScholarlyPlain(pm["title"], 260)
			if title == "" {
				continue
			}
			pid := wave3ScholarlyPlain(pm["paperId"], 64)
			year := wave3ScholarlyPlain(pm["year"], 8)
			venue := wave3ScholarlyPlain(pm["venue"], 120)
			citCount := wave3ScholarlyPlain(pm["citationCount"], 16)
			paperURL := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(pm["url"]), origURL)
			if paperURL == "" && pid != "" {
				paperURL = "https://www.semanticscholar.org/paper/" + pid
			}
			wave3ScholarlyAddLink(&links, seen, paperURL, origURL)
			doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(wave3ScholarlyValAt(pm, "externalIds", "DOI")))
			rec := map[string]any{
				"source": "semantic-scholar",
				"title":  title,
			}
			if pid != "" {
				rec["paperId"] = pid
			}
			if year != "" {
				rec["year"] = year
			}
			if venue != "" {
				rec["venue"] = venue
			}
			if doi != "" {
				rec["doi"] = doi
				wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
			}
			if citCount != "" {
				rec["citationCount"] = citCount
			}
			if paperURL != "" {
				rec["url"] = paperURL
			}
			recs = append(recs, rec)
			rows = append(rows, []string{title, year, venue, citCount, doi})
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(recs)
		if t, okT := wave3ScholarlyFloatVal(m["total"]); okT && int(t) > total {
			total = int(t)
		}
		md := "# Semantic Scholar Papers\n\n" + formatDeclarativeGFMTable([]string{"Title", "Year", "Venue", "Citations", "DOI"}, rows)
		return &DeclarativeFormattedDoc{
			Title:     "Semantic Scholar Papers",
			Markdown:  md,
			Links:     links,
			Records:   recs,
			Total:     wave3ScholarlyIntPtr(total),
			Returned:  wave3ScholarlyIntPtr(len(recs)),
			Truncated: wave3ScholarlyBoolPtr(total > len(recs)),
		}, true
	}

	// Author object (`authorId` + `name`)
	if authorName := wave3ScholarlyPlain(m["name"], 200); authorName != "" && wave3ScholarlyPlain(m["authorId"], 48) != "" {
		aid := wave3ScholarlyPlain(m["authorId"], 48)
		affils := wave3ScholarlyJoinStrings(m["affiliations"], 6)
		paperCount := wave3ScholarlyPlain(m["paperCount"], 16)
		citCount := wave3ScholarlyPlain(m["citationCount"], 16)
		hIndex := wave3ScholarlyPlain(m["hIndex"], 16)
		homepage := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(m["homepage"]), origURL)
		authorURL := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(m["url"]), origURL)
		if authorURL == "" {
			authorURL = "https://www.semanticscholar.org/author/" + aid
		}
		var bullets []string
		bullets = append(bullets, "- **Author ID**: `"+aid+"`")
		if len(affils) > 0 {
			bullets = append(bullets, "- **Affiliations**: "+strings.Join(affils, ", "))
		}
		if paperCount != "" {
			bullets = append(bullets, "- **Papers**: "+paperCount)
		}
		if citCount != "" {
			bullets = append(bullets, "- **Citations**: "+citCount)
		}
		if hIndex != "" {
			bullets = append(bullets, "- **h-index**: "+hIndex)
		}
		if homepage != "" {
			bullets = append(bullets, "- **Homepage**: "+homepage)
		}
		var links []string
		seen := make(map[string]bool)
		wave3ScholarlyAddLink(&links, seen, authorURL, origURL)
		wave3ScholarlyAddLink(&links, seen, homepage, origURL)
		rec := map[string]any{
			"source":   "semantic-scholar",
			"authorId": aid,
			"name":     authorName,
			"url":      authorURL,
		}
		if len(affils) > 0 {
			rec["affiliations"] = affils
		}
		if paperCount != "" {
			rec["paperCount"] = paperCount
		}
		if citCount != "" {
			rec["citationCount"] = citCount
		}
		if hIndex != "" {
			rec["hIndex"] = hIndex
		}
		return &DeclarativeFormattedDoc{
			Title:    authorName,
			Author:   authorName,
			Markdown: "# " + escapeDeclMarkdownBrackets(authorName) + "\n\n" + strings.Join(bullets, "\n"),
			Links:    links,
			Records:  []map[string]any{rec},
			Total:    wave3ScholarlyIntPtr(1),
			Returned: wave3ScholarlyIntPtr(1),
		}, true
	}

	// Single paper object
	title := wave3ScholarlyPlain(m["title"], 300)
	if title == "" {
		return nil, false
	}
	pid := wave3ScholarlyPlain(m["paperId"], 64)
	year := wave3ScholarlyPlain(m["year"], 8)
	pubDate := wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(m["publicationDate"]))
	if pubDate == "" {
		pubDate = year
	}
	venue := wave3ScholarlyFirstNonEmpty(
		wave3ScholarlyPlain(wave3ScholarlyValAt(m, "publicationVenue", "name"), 140),
		wave3ScholarlyPlain(m["venue"], 140),
	)
	abstract := wave3ScholarlyPlain(m["abstract"], 4000)
	citCount := wave3ScholarlyPlain(m["citationCount"], 16)
	refCount := wave3ScholarlyPlain(m["referenceCount"], 16)
	infCit := wave3ScholarlyPlain(m["influentialCitationCount"], 16)
	oaPdf := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(wave3ScholarlyValAt(m, "openAccessPdf", "url")), origURL)
	paperURL := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(m["url"]), origURL)
	if paperURL == "" && pid != "" {
		paperURL = "https://www.semanticscholar.org/paper/" + pid
	}

	var authors []string
	if aArr, okA := m["authors"].([]any); okA {
		for _, av := range aArr {
			if len(authors) >= 16 {
				break
			}
			if am, okAM := av.(map[string]any); okAM {
				if name := wave3ScholarlyPlain(am["name"], 100); name != "" {
					authors = append(authors, name)
				}
			}
		}
	}
	authorsStr := strings.Join(authors, ", ")
	authorsShort := authorsStr
	if len(authors) > 4 {
		authorsShort = strings.Join(authors[:4], ", ")
	}

	doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(wave3ScholarlyValAt(m, "externalIds", "DOI")))
	arxivID := wave3ScholarlyPlain(wave3ScholarlyValAt(m, "externalIds", "ArXiv"), 48)
	pmid := wave3ScholarlyPlain(wave3ScholarlyValAt(m, "externalIds", "PubMed"), 32)

	var bullets []string
	if pid != "" {
		bullets = append(bullets, "- **Paper ID**: `"+pid+"`")
	}
	if authorsStr != "" {
		bullets = append(bullets, "- **Authors**: "+authorsStr)
	}
	if venue != "" {
		bullets = append(bullets, "- **Venue**: "+venue)
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if doi != "" {
		bullets = append(bullets, "- **DOI**: `"+doi+"`")
	}
	if arxivID != "" {
		bullets = append(bullets, "- **arXiv**: `"+arxivID+"`")
	}
	if pmid != "" {
		bullets = append(bullets, "- **PubMed ID**: `"+pmid+"`")
	}
	if citCount != "" {
		bullets = append(bullets, "- **Citations**: "+citCount)
	}
	if infCit != "" {
		bullets = append(bullets, "- **Influential Citations**: "+infCit)
	}
	if refCount != "" {
		bullets = append(bullets, "- **References**: "+refCount)
	}
	if oaPdf != "" {
		bullets = append(bullets, "- **Open Access PDF**: "+oaPdf)
	}
	if paperURL != "" {
		bullets = append(bullets, "- **Semantic Scholar URL**: "+paperURL)
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if abstract != "" {
		blocks = append(blocks, "## Abstract\n\n"+abstract)
	}

	var links []string
	seen := make(map[string]bool)
	wave3ScholarlyAddLink(&links, seen, paperURL, origURL)
	wave3ScholarlyAddLink(&links, seen, oaPdf, origURL)
	if doi != "" {
		wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
	}

	rec := map[string]any{
		"source": "semantic-scholar",
		"title":  title,
	}
	if pid != "" {
		rec["paperId"] = pid
	}
	if len(authors) > 0 {
		rec["authors"] = authors
	}
	if venue != "" {
		rec["venue"] = venue
	}
	if pubDate != "" {
		rec["publishedDate"] = pubDate
	}
	if doi != "" {
		rec["doi"] = doi
	}
	if arxivID != "" {
		rec["arxivId"] = arxivID
	}
	if oaPdf != "" {
		rec["openAccessPdf"] = oaPdf
	}
	if citCount != "" {
		rec["citationCount"] = citCount
	}

	desc := abstract
	desc = wave3ScholarlyTruncateDesc(desc)
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   desc,
		Author:        authorsShort,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3ScholarlyIntPtr(1),
		Returned:      wave3ScholarlyIntPtr(1),
	}, true
}

// ── #302 Unpaywall JSON ─────────────────────────────────────────────────────────────────────────

func wave3ScholarlyFormatUnpaywallJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || wave3ScholarlyIsGenericJSONError(m) {
		return nil, false
	}
	// Search response (`results: [{response: {...}}]`)
	if resArr, okR := m["results"].([]any); okR {
		if len(resArr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, item := range resArr {
			if len(recs) >= wave3ScholarlyMaxRecords {
				break
			}
			im, okIM := item.(map[string]any)
			if !okIM {
				continue
			}
			if inner, okIn := im["response"].(map[string]any); okIn {
				im = inner
			}
			doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(im["doi"]))
			title := wave3ScholarlyPlain(im["title"], 260)
			if doi == "" && title == "" {
				continue
			}
			if title == "" {
				title = doi
			}
			oaStatus := wave3ScholarlyPlain(im["oa_status"], 32)
			journal := wave3ScholarlyPlain(im["journal_name"], 120)
			bestURL := SanitizeSchemaHTTPSURL(wave3ScholarlyFirstNonEmpty(
				wave3ScholarlyStringVal(wave3ScholarlyValAt(im, "best_oa_location", "url_for_pdf")),
				wave3ScholarlyStringVal(wave3ScholarlyValAt(im, "best_oa_location", "url")),
			), origURL)
			wave3ScholarlyAddLink(&links, seen, bestURL, origURL)
			if doi != "" {
				wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
			}
			rec := map[string]any{
				"source":   "unpaywall",
				"title":    title,
				"doi":      doi,
				"oaStatus": oaStatus,
			}
			if journal != "" {
				rec["journal"] = journal
			}
			if bestURL != "" {
				rec["bestOaUrl"] = bestURL
			}
			recs = append(recs, rec)
			rows = append(rows, []string{title, doi, oaStatus, journal})
		}
		if len(recs) == 0 {
			return nil, false
		}
		md := "# Unpaywall Search Results\n\n" + formatDeclarativeGFMTable([]string{"Title", "DOI", "OA Status", "Journal"}, rows)
		return &DeclarativeFormattedDoc{
			Title:    "Unpaywall Search Results",
			Markdown: md,
			Links:    links,
			Records:  recs,
			Total:    wave3ScholarlyIntPtr(len(recs)),
			Returned: wave3ScholarlyIntPtr(len(recs)),
		}, true
	}

	doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(m["doi"]))
	title := wave3ScholarlyPlain(m["title"], 300)
	if doi == "" || title == "" {
		return nil, false
	}
	isOA := "false"
	if b, okB := m["is_oa"].(bool); okB && b {
		isOA = "true"
	}
	oaStatus := wave3ScholarlyPlain(m["oa_status"], 32)
	journal := wave3ScholarlyPlain(m["journal_name"], 160)
	publisher := wave3ScholarlyPlain(m["publisher"], 140)
	pubDate := wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(m["published_date"]))
	if pubDate == "" {
		pubDate = wave3ScholarlyPlain(m["year"], 8)
	}
	genre := wave3ScholarlyPlain(m["genre"], 48)

	var authors []string
	if zArr, okZ := m["z_authors"].([]any); okZ {
		for _, av := range zArr {
			if len(authors) >= 16 {
				break
			}
			am, okAM := av.(map[string]any)
			if !okAM {
				continue
			}
			given := wave3ScholarlyPlain(am["given"], 60)
			family := wave3ScholarlyPlain(am["family"], 60)
			full := strings.TrimSpace(given + " " + family)
			if full == "" {
				full = wave3ScholarlyPlain(am["raw_author_name"], 100)
			}
			if full != "" {
				authors = append(authors, full)
			}
		}
	}
	authorsStr := strings.Join(authors, ", ")
	authorsShort := authorsStr
	if len(authors) > 4 {
		authorsShort = strings.Join(authors[:4], ", ")
	}

	bestLoc := wave3ScholarlyMapAt(m, "best_oa_location")
	bestURL := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(bestLoc["url"]), origURL)
	bestPDF := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(bestLoc["url_for_pdf"]), origURL)
	bestLicense := wave3ScholarlyPlain(bestLoc["license"], 64)
	bestHostType := wave3ScholarlyPlain(bestLoc["host_type"], 48)
	bestVersion := wave3ScholarlyPlain(bestLoc["version"], 48)

	var bullets []string
	bullets = append(bullets, "- **DOI**: `"+doi+"`")
	bullets = append(bullets, "- **Open Access**: "+isOA)
	if oaStatus != "" {
		bullets = append(bullets, "- **OA Status**: "+oaStatus)
	}
	if authorsStr != "" {
		bullets = append(bullets, "- **Authors**: "+authorsStr)
	}
	if journal != "" {
		bullets = append(bullets, "- **Journal**: "+journal)
	}
	if publisher != "" {
		bullets = append(bullets, "- **Publisher**: "+publisher)
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if genre != "" {
		bullets = append(bullets, "- **Type**: "+genre)
	}
	if bestPDF != "" {
		bullets = append(bullets, "- **Best OA PDF**: "+bestPDF)
	}
	if bestURL != "" {
		bullets = append(bullets, "- **Best OA Landing URL**: "+bestURL)
	}
	if bestLicense != "" {
		bullets = append(bullets, "- **License**: "+bestLicense)
	}
	if bestHostType != "" {
		bullets = append(bullets, "- **Host Type**: "+bestHostType)
	}
	if bestVersion != "" {
		bullets = append(bullets, "- **Version**: "+bestVersion)
	}

	var oaRows [][]string
	if locs, okL := m["oa_locations"].([]any); okL {
		for _, lv := range locs {
			if len(oaRows) >= 12 {
				break
			}
			lm, okLM := lv.(map[string]any)
			if !okLM {
				continue
			}
			lu := SanitizeSchemaHTTPSURL(wave3ScholarlyFirstNonEmpty(wave3ScholarlyStringVal(lm["url_for_pdf"]), wave3ScholarlyStringVal(lm["url"])), origURL)
			if lu == "" {
				continue
			}
			oaRows = append(oaRows, []string{
				wave3ScholarlyPlain(lm["host_type"], 40),
				wave3ScholarlyPlain(lm["version"], 40),
				wave3ScholarlyPlain(lm["license"], 40),
				lu,
			})
		}
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if len(oaRows) > 0 {
		blocks = append(blocks, "## Open Access Locations\n\n"+formatDeclarativeGFMTable([]string{"Host Type", "Version", "License", "URL"}, oaRows))
	}

	var links []string
	seen := make(map[string]bool)
	wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
	wave3ScholarlyAddLink(&links, seen, bestPDF, origURL)
	wave3ScholarlyAddLink(&links, seen, bestURL, origURL)

	rec := map[string]any{
		"source":   "unpaywall",
		"doi":      doi,
		"title":    title,
		"isOa":     isOA == "true",
		"oaStatus": oaStatus,
	}
	if journal != "" {
		rec["journalName"] = journal
	}
	if pubDate != "" {
		rec["publishedDate"] = pubDate
	}
	if bestPDF != "" {
		rec["bestOaPdf"] = bestPDF
	}
	if bestURL != "" {
		rec["bestOaUrl"] = bestURL
	}
	if bestLicense != "" {
		rec["license"] = bestLicense
	}
	if len(authors) > 0 {
		rec["authors"] = authors
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Author:        authorsShort,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3ScholarlyIntPtr(1),
		Returned:      wave3ScholarlyIntPtr(1),
	}, true
}

// ── #303 CORE.ac.uk JSON ────────────────────────────────────────────────────────────────────────

func wave3ScholarlyFormatCoreACJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || wave3ScholarlyIsGenericJSONError(m) {
		return nil, false
	}

	// Search endpoint (`results: [...]`)
	if resArr, okR := m["results"].([]any); okR {
		if len(resArr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, it := range resArr {
			if len(recs) >= wave3ScholarlyMaxRecords {
				break
			}
			wm, okWM := it.(map[string]any)
			if !okWM {
				continue
			}
			title := wave3ScholarlyPlain(wm["title"], 260)
			if title == "" {
				continue
			}
			id := wave3ScholarlyPlain(wm["id"], 32)
			year := wave3ScholarlyPlain(wm["yearPublished"], 8)
			doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(wm["doi"]))
			dl := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(wm["downloadUrl"]), origURL)
			wave3ScholarlyAddLink(&links, seen, dl, origURL)
			if id != "" {
				wave3ScholarlyAddLink(&links, seen, "https://core.ac.uk/works/"+id, origURL)
			}
			rec := map[string]any{
				"source": "core-ac",
				"title":  title,
			}
			if id != "" {
				rec["id"] = id
			}
			if year != "" {
				rec["yearPublished"] = year
			}
			if doi != "" {
				rec["doi"] = doi
			}
			if dl != "" {
				rec["downloadUrl"] = dl
			}
			recs = append(recs, rec)
			rows = append(rows, []string{id, title, year, doi})
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(recs)
		if t, okT := wave3ScholarlyFloatVal(m["totalHits"]); okT && int(t) > total {
			total = int(t)
		}
		return &DeclarativeFormattedDoc{
			Title:     "CORE Scholarly Works Search",
			Markdown:  "# CORE Scholarly Works Search\n\n" + formatDeclarativeGFMTable([]string{"CORE ID", "Title", "Year", "DOI"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave3ScholarlyIntPtr(total),
			Returned:  wave3ScholarlyIntPtr(len(recs)),
			Truncated: wave3ScholarlyBoolPtr(total > len(recs)),
		}, true
	}

	// Single work object
	title := wave3ScholarlyPlain(m["title"], 300)
	if title == "" {
		return nil, false
	}
	id := wave3ScholarlyPlain(m["id"], 32)
	doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(m["doi"]))
	pubDate := wave3ScholarlyNormalizeDate(wave3ScholarlyFirstNonEmpty(wave3ScholarlyStringVal(m["publishedDate"]), wave3ScholarlyStringVal(m["yearPublished"])))
	publisher := wave3ScholarlyPlain(m["publisher"], 140)
	abstract := wave3ScholarlyPlain(m["abstract"], 4000)
	dl := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(m["downloadUrl"]), origURL)

	var authors []string
	if aArr, okA := m["authors"].([]any); okA {
		for _, av := range aArr {
			if len(authors) >= 16 {
				break
			}
			switch tv := av.(type) {
			case string:
				if name := wave3ScholarlyPlain(tv, 100); name != "" {
					authors = append(authors, name)
				}
			case map[string]any:
				if name := wave3ScholarlyPlain(tv["name"], 100); name != "" {
					authors = append(authors, name)
				}
			}
		}
	}
	authorsStr := strings.Join(authors, ", ")
	authorsShort := authorsStr
	if len(authors) > 4 {
		authorsShort = strings.Join(authors[:4], ", ")
	}

	var links []string
	seen := make(map[string]bool)
	if id != "" {
		wave3ScholarlyAddLink(&links, seen, "https://core.ac.uk/works/"+id, origURL)
	}
	wave3ScholarlyAddLink(&links, seen, dl, origURL)
	if sft, okS := m["sourceFulltextUrls"].([]any); okS {
		for _, su := range sft {
			wave3ScholarlyAddLink(&links, seen, wave3ScholarlyStringVal(su), origURL)
		}
	}
	if doi != "" {
		wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
	}

	var bullets []string
	if id != "" {
		bullets = append(bullets, "- **CORE ID**: `"+id+"`")
	}
	if authorsStr != "" {
		bullets = append(bullets, "- **Authors**: "+authorsStr)
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if publisher != "" {
		bullets = append(bullets, "- **Publisher**: "+publisher)
	}
	if doi != "" {
		bullets = append(bullets, "- **DOI**: `"+doi+"`")
	}
	if dl != "" {
		bullets = append(bullets, "- **Full Text PDF**: "+dl)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if abstract != "" {
		blocks = append(blocks, "## Abstract\n\n"+abstract)
	}

	rec := map[string]any{
		"source": "core-ac",
		"title":  title,
	}
	if id != "" {
		rec["id"] = id
	}
	if doi != "" {
		rec["doi"] = doi
	}
	if pubDate != "" {
		rec["publishedDate"] = pubDate
	}
	if dl != "" {
		rec["downloadUrl"] = dl
	}
	if len(authors) > 0 {
		rec["authors"] = authors
	}

	desc := abstract
	desc = wave3ScholarlyTruncateDesc(desc)
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   desc,
		Author:        authorsShort,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3ScholarlyIntPtr(1),
		Returned:      wave3ScholarlyIntPtr(1),
	}, true
}

// ── #304 ORCID JSON ─────────────────────────────────────────────────────────────────────────────

func wave3ScholarlyFormatORCIDJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || wave3ScholarlyIsGenericJSONError(m) {
		return nil, false
	}

	orcidID := wave3ScholarlyNormalizeORCID(wave3ScholarlyFirstNonEmpty(
		wave3ScholarlyStringVal(wave3ScholarlyValAt(m, "orcid-identifier", "path")),
		wave3ScholarlyStringVal(wave3ScholarlyValAt(m, "orcid-identifier", "uri")),
	))
	person := wave3ScholarlyMapAt(m, "person")
	if person == nil && m["name"] != nil {
		person = m
	}
	if orcidID == "" && person == nil {
		return nil, false
	}

	creditName := wave3ScholarlyPlain(wave3ScholarlyValAt(person, "name", "credit-name", "value"), 140)
	given := wave3ScholarlyPlain(wave3ScholarlyValAt(person, "name", "given-names", "value"), 100)
	family := wave3ScholarlyPlain(wave3ScholarlyValAt(person, "name", "family-name", "value"), 100)
	fullName := creditName
	if fullName == "" {
		fullName = strings.TrimSpace(given + " " + family)
	}
	if fullName == "" && orcidID == "" {
		return nil, false
	}
	if fullName == "" {
		fullName = "ORCID " + orcidID
	}

	bio := wave3ScholarlyPlain(wave3ScholarlyValAt(person, "biography", "content"), 2000)

	var links []string
	seen := make(map[string]bool)
	profileURL := ""
	if orcidID != "" {
		profileURL = "https://orcid.org/" + orcidID
		wave3ScholarlyAddLink(&links, seen, profileURL, origURL)
	}
	if ruArr, okRU := wave3ScholarlyValAt(person, "researcher-urls", "researcher-url").([]any); okRU {
		for _, rv := range ruArr {
			if rm, okRM := rv.(map[string]any); okRM {
				wave3ScholarlyAddLink(&links, seen, wave3ScholarlyStringVal(wave3ScholarlyValAt(rm, "url", "value")), origURL)
			}
		}
	}

	var empRows [][]string
	if affGroups, okEG := wave3ScholarlyValAt(m, "activities-summary", "employments", "affiliation-group").([]any); okEG {
		for _, ag := range affGroups {
			if len(empRows) >= 10 {
				break
			}
			agMap, okAG := ag.(map[string]any)
			if !okAG {
				continue
			}
			sums, _ := agMap["summaries"].([]any)
			for _, sv := range sums {
				sm, okSM := sv.(map[string]any)
				if !okSM {
					continue
				}
				es := wave3ScholarlyMapAt(sm, "employment-summary")
				if es == nil {
					continue
				}
				org := wave3ScholarlyPlain(wave3ScholarlyValAt(es, "organization", "name"), 140)
				role := wave3ScholarlyPlain(es["role-title"], 120)
				startY := wave3ScholarlyPlain(wave3ScholarlyValAt(es, "start-date", "year", "value"), 8)
				endY := wave3ScholarlyPlain(wave3ScholarlyValAt(es, "end-date", "year", "value"), 8)
				if org != "" {
					empRows = append(empRows, []string{org, role, startY, endY})
				}
			}
		}
	}

	var workRows [][]string
	if wGroups, okWG := wave3ScholarlyValAt(m, "activities-summary", "works", "group").([]any); okWG {
		for _, wg := range wGroups {
			if len(workRows) >= 15 {
				break
			}
			wgMap, okWGM := wg.(map[string]any)
			if !okWGM {
				continue
			}
			wSums, _ := wgMap["work-summary"].([]any)
			if len(wSums) == 0 {
				continue
			}
			ws, okWS := wSums[0].(map[string]any)
			if !okWS {
				continue
			}
			wt := wave3ScholarlyPlain(wave3ScholarlyValAt(ws, "title", "title", "value"), 200)
			if wt == "" {
				continue
			}
			wType := wave3ScholarlyPlain(ws["type"], 40)
			wYear := wave3ScholarlyPlain(wave3ScholarlyValAt(ws, "publication-date", "year", "value"), 8)
			workRows = append(workRows, []string{wt, wType, wYear})
		}
	}

	var bullets []string
	if orcidID != "" {
		bullets = append(bullets, "- **ORCID**: `"+orcidID+"`")
	}
	if profileURL != "" {
		bullets = append(bullets, "- **Profile**: "+profileURL)
	}
	if len(empRows) > 0 {
		bullets = append(bullets, "- **Employments**: "+strconv.Itoa(len(empRows)))
	}
	if len(workRows) > 0 {
		bullets = append(bullets, "- **Works Listed**: "+strconv.Itoa(len(workRows)))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(fullName)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if bio != "" {
		blocks = append(blocks, "## Biography\n\n"+bio)
	}
	if len(empRows) > 0 {
		blocks = append(blocks, "## Employments\n\n"+formatDeclarativeGFMTable([]string{"Organization", "Role", "Start", "End"}, empRows))
	}
	if len(workRows) > 0 {
		blocks = append(blocks, "## Works\n\n"+formatDeclarativeGFMTable([]string{"Title", "Type", "Year"}, workRows))
	}

	rec := map[string]any{
		"source": "orcid",
		"name":   fullName,
	}
	if orcidID != "" {
		rec["orcid"] = orcidID
	}
	if profileURL != "" {
		rec["url"] = profileURL
	}
	if bio != "" {
		rec["biography"] = bio
	}

	desc := bio
	desc = wave3ScholarlyTruncateDesc(desc)
	return &DeclarativeFormattedDoc{
		Title:       fullName,
		Description: desc,
		Author:      fullName,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
		Total:       wave3ScholarlyIntPtr(1),
		Returned:    wave3ScholarlyIntPtr(1),
	}, true
}

// ── #305 ROR v2 JSON ────────────────────────────────────────────────────────────────────────────

func wave3ScholarlyExtractRORDisplayName(org map[string]any) (string, []string) {
	var display string
	var aliases []string
	if namesArr, okN := org["names"].([]any); okN {
		for _, nv := range namesArr {
			nm, okNM := nv.(map[string]any)
			if !okNM {
				continue
			}
			val := wave3ScholarlyPlain(nm["value"], 180)
			if val == "" {
				continue
			}
			isDisplay := false
			if typesArr, okT := nm["types"].([]any); okT {
				for _, tv := range typesArr {
					if wave3ScholarlyStringVal(tv) == "ror_display" {
						isDisplay = true
						break
					}
				}
			}
			if isDisplay && display == "" {
				display = val
			} else if len(aliases) < 8 {
				aliases = append(aliases, val)
			}
		}
	}
	if display == "" && len(aliases) > 0 {
		display = aliases[0]
		aliases = aliases[1:]
	}
	if display == "" {
		display = wave3ScholarlyPlain(org["name"], 180)
	}
	return display, aliases
}

func wave3ScholarlyFormatRORJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || wave3ScholarlyIsGenericJSONError(m) {
		return nil, false
	}

	// Search list (`items: [...]`)
	if items, okI := m["items"].([]any); okI {
		if len(items) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, it := range items {
			if len(recs) >= wave3ScholarlyMaxRecords {
				break
			}
			om, okOM := it.(map[string]any)
			if !okOM {
				continue
			}
			rorID := wave3ScholarlyNormalizeRORID(wave3ScholarlyStringVal(om["id"]))
			name, _ := wave3ScholarlyExtractRORDisplayName(om)
			if name == "" || rorID == "" {
				continue
			}
			status := wave3ScholarlyPlain(om["status"], 24)
			types := strings.Join(wave3ScholarlyJoinStrings(om["types"], 4), ", ")
			country := ""
			if locs, okL := om["locations"].([]any); okL && len(locs) > 0 {
				if lm, okLM := locs[0].(map[string]any); okLM {
					country = wave3ScholarlyPlain(wave3ScholarlyValAt(lm, "geonames_details", "country_name"), 64)
				}
			}
			rorURL := "https://ror.org/" + rorID
			wave3ScholarlyAddLink(&links, seen, rorURL, origURL)
			recs = append(recs, map[string]any{
				"source":  "ror",
				"rorId":   rorID,
				"name":    name,
				"status":  status,
				"country": country,
				"url":     rorURL,
			})
			rows = append(rows, []string{rorID, name, types, country, status})
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(recs)
		if t, okT := wave3ScholarlyFloatVal(m["number_of_results"]); okT && int(t) > total {
			total = int(t)
		}
		return &DeclarativeFormattedDoc{
			Title:     "ROR Organization Search",
			Markdown:  "# ROR Organization Search\n\n" + formatDeclarativeGFMTable([]string{"ROR ID", "Name", "Types", "Country", "Status"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave3ScholarlyIntPtr(total),
			Returned:  wave3ScholarlyIntPtr(len(recs)),
			Truncated: wave3ScholarlyBoolPtr(total > len(recs)),
		}, true
	}

	rorID := wave3ScholarlyNormalizeRORID(wave3ScholarlyStringVal(m["id"]))
	name, aliases := wave3ScholarlyExtractRORDisplayName(m)
	if rorID == "" || name == "" {
		return nil, false
	}
	rorURL := "https://ror.org/" + rorID
	status := wave3ScholarlyPlain(m["status"], 24)
	established := wave3ScholarlyPlain(m["established"], 8)
	types := wave3ScholarlyJoinStrings(m["types"], 6)
	domains := wave3ScholarlyJoinStrings(m["domains"], 8)

	var links []string
	seen := make(map[string]bool)
	wave3ScholarlyAddLink(&links, seen, rorURL, origURL)
	if linksArr, okL := m["links"].([]any); okL {
		for _, lv := range linksArr {
			if lm, okLM := lv.(map[string]any); okLM {
				wave3ScholarlyAddLink(&links, seen, wave3ScholarlyStringVal(lm["value"]), origURL)
			}
		}
	}

	var locNames []string
	if locs, okL := m["locations"].([]any); okL {
		for _, lv := range locs {
			lm, okLM := lv.(map[string]any)
			if !okLM {
				continue
			}
			gd := wave3ScholarlyMapAt(lm, "geonames_details")
			if gd == nil {
				continue
			}
			city := wave3ScholarlyPlain(gd["name"], 64)
			subdiv := wave3ScholarlyPlain(gd["country_subdivision_name"], 64)
			country := wave3ScholarlyPlain(gd["country_name"], 64)
			parts := make([]string, 0, 3)
			for _, p := range []string{city, subdiv, country} {
				if p != "" {
					parts = append(parts, p)
				}
			}
			if len(parts) > 0 {
				locNames = append(locNames, strings.Join(parts, ", "))
			}
		}
	}

	var extIDs []string
	if extArr, okE := m["external_ids"].([]any); okE {
		for _, ev := range extArr {
			em, okEM := ev.(map[string]any)
			if !okEM {
				continue
			}
			et := wave3ScholarlyPlain(em["type"], 32)
			pref := wave3ScholarlyPlain(em["preferred"], 64)
			if pref == "" {
				allVals := wave3ScholarlyJoinStrings(em["all"], 2)
				if len(allVals) > 0 {
					pref = allVals[0]
				}
			}
			if et != "" && pref != "" {
				extIDs = append(extIDs, et+": "+pref)
			}
		}
	}

	var bullets []string
	bullets = append(bullets, "- **ROR ID**: `"+rorID+"`")
	bullets = append(bullets, "- **ROR URL**: "+rorURL)
	if status != "" {
		bullets = append(bullets, "- **Status**: "+status)
	}
	if len(types) > 0 {
		bullets = append(bullets, "- **Types**: "+strings.Join(types, ", "))
	}
	if established != "" {
		bullets = append(bullets, "- **Established**: "+established)
	}
	if len(locNames) > 0 {
		bullets = append(bullets, "- **Location**: "+strings.Join(locNames, "; "))
	}
	if len(domains) > 0 {
		bullets = append(bullets, "- **Domains**: "+strings.Join(domains, ", "))
	}
	if len(aliases) > 0 {
		bullets = append(bullets, "- **Other Names**: "+strings.Join(aliases, ", "))
	}
	if len(extIDs) > 0 {
		bullets = append(bullets, "- **External IDs**: "+strings.Join(extIDs, "; "))
	}

	rec := map[string]any{
		"source": "ror",
		"rorId":  rorID,
		"name":   name,
		"url":    rorURL,
	}
	if status != "" {
		rec["status"] = status
	}
	if established != "" {
		rec["established"] = established
	}
	if len(types) > 0 {
		rec["types"] = types
	}
	if len(domains) > 0 {
		rec["domains"] = domains
	}
	if len(locNames) > 0 {
		rec["locations"] = locNames
	}

	return &DeclarativeFormattedDoc{
		Title:    name,
		Markdown: "# " + escapeDeclMarkdownBrackets(name) + "\n\n" + strings.Join(bullets, "\n"),
		Links:    links,
		Records:  []map[string]any{rec},
		Total:    wave3ScholarlyIntPtr(1),
		Returned: wave3ScholarlyIntPtr(1),
	}, true
}

// ── #306 DBLP JSON & XML ────────────────────────────────────────────────────────────────────────

func wave3ScholarlyFormatDBLPJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || wave3ScholarlyIsGenericJSONError(m) {
		return nil, false
	}
	hitsMap := wave3ScholarlyMapAt(m, "result", "hits")
	if hitsMap == nil {
		return nil, false
	}
	hitArr, okH := hitsMap["hit"].([]any)
	if !okH || len(hitArr) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, hv := range hitArr {
		if len(recs) >= wave3ScholarlyMaxRecords {
			break
		}
		hm, okHM := hv.(map[string]any)
		if !okHM {
			continue
		}
		info := wave3ScholarlyMapAt(hm, "info")
		if info == nil {
			continue
		}
		title := wave3ScholarlyPlain(wave3ScholarlyFirstNonEmpty(wave3ScholarlyStringVal(info["title"]), wave3ScholarlyStringVal(info["author"])), 260)
		if title == "" {
			continue
		}
		venue := wave3ScholarlyPlain(info["venue"], 100)
		year := wave3ScholarlyPlain(info["year"], 8)
		doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(info["doi"]))
		key := wave3ScholarlyPlain(info["key"], 120)
		ee := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(info["ee"]), origURL)
		dblpURL := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(info["url"]), origURL)
		wave3ScholarlyAddLink(&links, seen, dblpURL, origURL)
		wave3ScholarlyAddLink(&links, seen, ee, origURL)

		var authors []string
		if rawAuth := wave3ScholarlyValAt(info, "authors", "author"); rawAuth != nil {
			switch ta := rawAuth.(type) {
			case []any:
				for _, av := range ta {
					if len(authors) >= 12 {
						break
					}
					switch tv := av.(type) {
					case string:
						if s := wave3ScholarlyPlain(tv, 80); s != "" {
							authors = append(authors, s)
						}
					case map[string]any:
						if s := wave3ScholarlyPlain(tv["text"], 80); s != "" {
							authors = append(authors, s)
						}
					}
				}
			case map[string]any:
				if s := wave3ScholarlyPlain(ta["text"], 80); s != "" {
					authors = append(authors, s)
				}
			}
		}

		rec := map[string]any{
			"source": "dblp",
			"title":  title,
		}
		if key != "" {
			rec["key"] = key
		}
		if len(authors) > 0 {
			rec["authors"] = authors
		}
		if venue != "" {
			rec["venue"] = venue
		}
		if year != "" {
			rec["year"] = year
		}
		if doi != "" {
			rec["doi"] = doi
		}
		if dblpURL != "" {
			rec["url"] = dblpURL
		}
		recs = append(recs, rec)
		rows = append(rows, []string{title, strings.Join(authors, ", "), venue, year, doi})
	}
	if len(recs) == 0 {
		return nil, false
	}

	total := len(recs)
	if f, okF := wave3ScholarlyFloatVal(hitsMap["@total"]); okF && int(f) > total {
		total = int(f)
	}
	return &DeclarativeFormattedDoc{
		Title:     "DBLP Search Results",
		Markdown:  "# DBLP Search Results\n\n" + formatDeclarativeGFMTable([]string{"Title", "Authors", "Venue", "Year", "DOI"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave3ScholarlyIntPtr(total),
		Returned:  wave3ScholarlyIntPtr(len(recs)),
		Truncated: wave3ScholarlyBoolPtr(total > len(recs)),
	}, true
}

func wave3ScholarlyFormatDBLPXML(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	low := asciiLowerExtractString(rawBody)
	if strings.Contains(low, "anubis_version") || strings.Contains(low, "anubis_challenge") || strings.Contains(low, "making sure you're not a bot") || strings.Contains(low, "<html") {
		return nil, false
	}
	dec := xml.NewDecoder(strings.NewReader(rawBody))
	type dblpRec struct {
		Kind    string
		Key     string
		Title   string
		Authors []string
		Venue   string
		Year    string
		EE      string
		URL     string
	}
	var records []dblpRec
	var cur *dblpRec
	var curTag string
	var curText strings.Builder
	isRecordTag := func(name string) bool {
		switch name {
		case "article", "inproceedings", "proceedings", "book", "incollection", "phdthesis", "mastersthesis", "www", "data":
			return true
		default:
			return false
		}
	}

	for len(records) < wave3ScholarlyMaxRecords {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			break
		}
		switch tv := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(tv.Name.Local)
			if cur == nil && isRecordTag(name) {
				key := ""
				for _, attr := range tv.Attr {
					if strings.EqualFold(attr.Name.Local, "key") {
						key = SanitizeSchemaPlainField(attr.Value, 120)
						break
					}
				}
				cur = &dblpRec{Kind: name, Key: key}
			} else if cur != nil {
				curTag = name
				curText.Reset()
			}
		case xml.CharData:
			if cur != nil && curTag != "" {
				curText.Write(tv)
			}
		case xml.EndElement:
			name := strings.ToLower(tv.Name.Local)
			if cur != nil && isRecordTag(name) {
				if cur.Title != "" {
					records = append(records, *cur)
				}
				cur = nil
				curTag = ""
			} else if cur != nil && name == curTag {
				val := SanitizeSchemaPlainField(curText.String(), 300)
				switch curTag {
				case "title":
					cur.Title = strings.TrimSuffix(val, ".")
				case "author", "editor":
					if val != "" && len(cur.Authors) < 16 {
						cur.Authors = append(cur.Authors, val)
					}
				case "booktitle", "journal", "school", "publisher":
					if cur.Venue == "" {
						cur.Venue = val
					}
				case "year":
					cur.Year = val
				case "ee":
					if cur.EE == "" {
						cur.EE = SanitizeSchemaHTTPSURL(val, origURL)
					}
				case "url":
					if cur.URL == "" {
						if strings.HasPrefix(val, "db/") || strings.HasPrefix(val, "rec/") {
							cur.URL = "https://dblp.org/" + strings.TrimPrefix(val, "/")
						} else {
							cur.URL = SanitizeSchemaHTTPSURL(val, origURL)
						}
					}
				}
				curTag = ""
			}
		}
	}
	if len(records) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)
	for _, r := range records {
		wave3ScholarlyAddLink(&links, seen, r.EE, origURL)
		wave3ScholarlyAddLink(&links, seen, r.URL, origURL)
		rec := map[string]any{
			"source": "dblp",
			"kind":   r.Kind,
			"title":  r.Title,
		}
		if r.Key != "" {
			rec["key"] = r.Key
		}
		if len(r.Authors) > 0 {
			rec["authors"] = r.Authors
		}
		if r.Venue != "" {
			rec["venue"] = r.Venue
		}
		if r.Year != "" {
			rec["year"] = r.Year
		}
		if r.EE != "" {
			rec["ee"] = r.EE
		}
		recs = append(recs, rec)
		rows = append(rows, []string{r.Title, strings.Join(r.Authors, ", "), r.Venue, r.Year})
	}

	title := records[0].Title
	if len(records) > 1 {
		title = "DBLP XML Records"
	}
	md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Title", "Authors", "Venue", "Year"}, rows)
	return &DeclarativeFormattedDoc{
		Title:         title,
		Author:        strings.Join(records[0].Authors, ", "),
		PublishedTime: records[0].Year,
		Markdown:      md,
		Links:         links,
		Records:       recs,
		Total:         wave3ScholarlyIntPtr(len(recs)),
		Returned:      wave3ScholarlyIntPtr(len(recs)),
	}, true
}

// ── #307 bioRxiv / medRxiv JSON ─────────────────────────────────────────────────────────────────

func wave3ScholarlyFormatBioRxivJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || wave3ScholarlyIsGenericJSONError(m) {
		return nil, false
	}
	coll, okC := m["collection"].([]any)
	if !okC || len(coll) == 0 {
		return nil, false
	}

	// Pick latest version in collection
	latest, _ := coll[len(coll)-1].(map[string]any)
	if latest == nil {
		return nil, false
	}
	title := wave3ScholarlyPlain(latest["title"], 300)
	doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(latest["doi"]))
	if title == "" || doi == "" {
		return nil, false
	}
	authors := wave3ScholarlyPlain(latest["authors"], 600)
	date := wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(latest["date"]))
	version := wave3ScholarlyPlain(latest["version"], 16)
	category := wave3ScholarlyPlain(latest["category"], 80)
	server := wave3ScholarlyPlain(latest["server"], 32)
	license := wave3ScholarlyPlain(latest["license"], 64)
	published := wave3ScholarlyPlain(latest["published"], 120)
	abstract := wave3ScholarlyPlain(latest["abstract"], 4000)
	jatsxml := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(latest["jatsxml"]), origURL)

	host := "www.biorxiv.org"
	if strings.EqualFold(server, "medrxiv") || strings.Contains(strings.ToLower(origURL), "/medrxiv/") {
		host = "www.medrxiv.org"
	}
	pageURL := "https://" + host + "/content/" + doi
	if version != "" {
		pageURL += "v" + version
	}

	var bullets []string
	bullets = append(bullets, "- **DOI**: `"+doi+"`")
	if server != "" {
		bullets = append(bullets, "- **Server**: "+server)
	}
	if version != "" {
		bullets = append(bullets, "- **Version**: v"+version)
	}
	if authors != "" {
		bullets = append(bullets, "- **Authors**: "+authors)
	}
	if date != "" {
		bullets = append(bullets, "- **Posted**: "+date)
	}
	if category != "" {
		bullets = append(bullets, "- **Category**: "+category)
	}
	if license != "" {
		bullets = append(bullets, "- **License**: "+license)
	}
	if published != "" && published != "NA" {
		bullets = append(bullets, "- **Published DOI**: "+published)
	}
	if jatsxml != "" {
		bullets = append(bullets, "- **JATS XML**: "+jatsxml)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if abstract != "" {
		blocks = append(blocks, "## Abstract\n\n"+abstract)
	}

	var links []string
	seen := make(map[string]bool)
	wave3ScholarlyAddLink(&links, seen, pageURL, origURL)
	wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
	wave3ScholarlyAddLink(&links, seen, jatsxml, origURL)

	rec := map[string]any{
		"source":   "biorxiv-medrxiv",
		"doi":      doi,
		"title":    title,
		"server":   server,
		"version":  version,
		"date":     date,
		"category": category,
	}
	if authors != "" {
		rec["authors"] = authors
	}
	if license != "" {
		rec["license"] = license
	}

	desc := abstract
	desc = wave3ScholarlyTruncateDesc(desc)
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   desc,
		Author:        authors,
		PublishedTime: date,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3ScholarlyIntPtr(len(coll)),
		Returned:      wave3ScholarlyIntPtr(1),
	}, true
}

// ── #308 NASA ADS JSON ──────────────────────────────────────────────────────────────────────────

func wave3ScholarlyFormatNASAADSJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || wave3ScholarlyIsGenericJSONError(m) {
		return nil, false
	}
	resp := wave3ScholarlyMapAt(m, "response")
	if resp == nil {
		return nil, false
	}
	docs, okD := resp["docs"].([]any)
	if !okD || len(docs) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, dv := range docs {
		if len(recs) >= wave3ScholarlyMaxRecords {
			break
		}
		dm, okDM := dv.(map[string]any)
		if !okDM {
			continue
		}
		bibcode := wave3ScholarlyPlain(dm["bibcode"], 48)
		titles := wave3ScholarlyJoinStrings(dm["title"], 2)
		title := ""
		if len(titles) > 0 {
			title = titles[0]
		} else {
			title = wave3ScholarlyPlain(dm["title"], 260)
		}
		if title == "" && bibcode == "" {
			continue
		}
		if title == "" {
			title = bibcode
		}
		authors := wave3ScholarlyJoinStrings(dm["author"], 12)
		pub := wave3ScholarlyPlain(dm["pub"], 120)
		pubDate := wave3ScholarlyNormalizeDate(wave3ScholarlyFirstNonEmpty(wave3ScholarlyStringVal(dm["pubdate"]), wave3ScholarlyStringVal(dm["year"])))
		citCount := wave3ScholarlyPlain(dm["citation_count"], 16)
		abstract := wave3ScholarlyPlain(dm["abstract"], 3000)
		dois := wave3ScholarlyJoinStrings(dm["doi"], 2)
		doi := ""
		if len(dois) > 0 {
			doi = wave3ScholarlyNormalizeDOI(dois[0])
		}
		absURL := ""
		if bibcode != "" {
			absURL = "https://ui.adsabs.harvard.edu/abs/" + url.PathEscape(bibcode) + "/abstract"
			wave3ScholarlyAddLink(&links, seen, absURL, origURL)
		}
		if doi != "" {
			wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
		}

		rec := map[string]any{
			"source":  "nasa-ads",
			"bibcode": bibcode,
			"title":   title,
		}
		if len(authors) > 0 {
			rec["authors"] = authors
		}
		if pub != "" {
			rec["publication"] = pub
		}
		if pubDate != "" {
			rec["publishedDate"] = pubDate
		}
		if citCount != "" {
			rec["citationCount"] = citCount
		}
		if doi != "" {
			rec["doi"] = doi
		}
		if abstract != "" {
			rec["abstract"] = abstract
		}
		if absURL != "" {
			rec["url"] = absURL
		}
		recs = append(recs, rec)
		rows = append(rows, []string{bibcode, title, pubDate, citCount, doi})
	}
	if len(recs) == 0 {
		return nil, false
	}

	total := len(recs)
	if f, okF := wave3ScholarlyFloatVal(resp["numFound"]); okF && int(f) > total {
		total = int(f)
	}

	if len(recs) == 1 {
		r := recs[0]
		title := wave3ScholarlyStringVal(r["title"])
		var bullets []string
		if b := wave3ScholarlyStringVal(r["bibcode"]); b != "" {
			bullets = append(bullets, "- **Bibcode**: `"+b+"`")
		}
		if a, okA := r["authors"].([]string); okA && len(a) > 0 {
			bullets = append(bullets, "- **Authors**: "+strings.Join(a, ", "))
		}
		if p := wave3ScholarlyStringVal(r["publication"]); p != "" {
			bullets = append(bullets, "- **Publication**: "+p)
		}
		if pd := wave3ScholarlyStringVal(r["publishedDate"]); pd != "" {
			bullets = append(bullets, "- **Published**: "+pd)
		}
		if d := wave3ScholarlyStringVal(r["doi"]); d != "" {
			bullets = append(bullets, "- **DOI**: `"+d+"`")
		}
		if cc := wave3ScholarlyStringVal(r["citationCount"]); cc != "" {
			bullets = append(bullets, "- **Citations**: "+cc)
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		abs := wave3ScholarlyStringVal(r["abstract"])
		if abs != "" {
			blocks = append(blocks, "## Abstract\n\n"+abs)
		}
		desc := abs
		desc = wave3ScholarlyTruncateDesc(desc)
		authShort := ""
		if a, okA := r["authors"].([]string); okA && len(a) > 0 {
			if len(a) > 4 {
				authShort = strings.Join(a[:4], ", ")
			} else {
				authShort = strings.Join(a, ", ")
			}
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			Description:   desc,
			Author:        authShort,
			PublishedTime: wave3ScholarlyStringVal(r["publishedDate"]),
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         wave3ScholarlyIntPtr(total),
			Returned:      wave3ScholarlyIntPtr(1),
		}, true
	}

	return &DeclarativeFormattedDoc{
		Title:     "NASA ADS Search Results",
		Markdown:  "# NASA ADS Search Results\n\n" + formatDeclarativeGFMTable([]string{"Bibcode", "Title", "Date", "Citations", "DOI"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave3ScholarlyIntPtr(total),
		Returned:  wave3ScholarlyIntPtr(len(recs)),
		Truncated: wave3ScholarlyBoolPtr(total > len(recs)),
	}, true
}

// ── #309 NIH RePORTER JSON ──────────────────────────────────────────────────────────────────────

func wave3ScholarlyFormatNIHReporterJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || wave3ScholarlyIsGenericJSONError(m) {
		return nil, false
	}
	resArr, okR := m["results"].([]any)
	if !okR || len(resArr) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, rv := range resArr {
		if len(recs) >= wave3ScholarlyMaxRecords {
			break
		}
		pm, okPM := rv.(map[string]any)
		if !okPM {
			continue
		}
		title := wave3ScholarlyPlain(pm["project_title"], 280)
		projNum := wave3ScholarlyPlain(pm["project_num"], 48)
		applID := wave3ScholarlyPlain(pm["appl_id"], 24)
		if title == "" && projNum == "" {
			continue
		}
		if title == "" {
			title = projNum
		}
		orgName := wave3ScholarlyPlain(wave3ScholarlyValAt(pm, "organization", "org_name"), 140)
		orgCity := wave3ScholarlyPlain(wave3ScholarlyValAt(pm, "organization", "org_city"), 64)
		orgState := wave3ScholarlyPlain(wave3ScholarlyValAt(pm, "organization", "org_state"), 16)
		awardAmt := wave3ScholarlyFormatAmount(pm["award_amount"])
		fy := wave3ScholarlyPlain(pm["fiscal_year"], 8)
		startDate := wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(pm["project_start_date"]))
		endDate := wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(pm["project_end_date"]))
		icName := wave3ScholarlyPlain(wave3ScholarlyValAt(pm, "agency_ic_admin", "name"), 120)
		abstract := wave3ScholarlyPlain(pm["abstract_text"], 3500)
		detailURL := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(pm["project_detail_url"]), origURL)
		if detailURL == "" && applID != "" {
			detailURL = "https://reporter.nih.gov/project-details/" + applID
		}
		wave3ScholarlyAddLink(&links, seen, detailURL, origURL)

		var pis []string
		if piArr, okPI := pm["principal_investigators"].([]any); okPI {
			for _, piv := range piArr {
				if len(pis) >= 8 {
					break
				}
				if pim, okPIM := piv.(map[string]any); okPIM {
					if fn := wave3ScholarlyPlain(pim["full_name"], 100); fn != "" {
						pis = append(pis, fn)
					} else {
						comb := strings.TrimSpace(wave3ScholarlyPlain(pim["first_name"], 50) + " " + wave3ScholarlyPlain(pim["last_name"], 50))
						if comb != "" {
							pis = append(pis, comb)
						}
					}
				}
			}
		}

		rec := map[string]any{
			"source":     "nih-reporter",
			"title":      title,
			"projectNum": projNum,
		}
		if applID != "" {
			rec["applId"] = applID
		}
		if orgName != "" {
			rec["organization"] = orgName
		}
		if orgCity != "" && orgState != "" {
			rec["location"] = orgCity + ", " + orgState
		}
		if len(pis) > 0 {
			rec["principalInvestigators"] = pis
		}
		if awardAmt != "" {
			rec["awardAmount"] = "$" + awardAmt
		}
		if fy != "" {
			rec["fiscalYear"] = fy
		}
		if startDate != "" {
			rec["startDate"] = startDate
		}
		if endDate != "" {
			rec["endDate"] = endDate
		}
		if icName != "" {
			rec["agencyIC"] = icName
		}
		if abstract != "" {
			rec["abstract"] = abstract
		}
		if detailURL != "" {
			rec["url"] = detailURL
		}
		recs = append(recs, rec)
		amtDisp := ""
		if awardAmt != "" {
			amtDisp = "$" + awardAmt
		}
		rows = append(rows, []string{projNum, title, orgName, fy, amtDisp})
	}
	if len(recs) == 0 {
		return nil, false
	}

	total := len(recs)
	if f, okF := wave3ScholarlyFloatVal(wave3ScholarlyValAt(m, "meta", "total")); okF && int(f) > total {
		total = int(f)
	}

	if len(recs) == 1 {
		r := recs[0]
		title := wave3ScholarlyStringVal(r["title"])
		var bullets []string
		if pn := wave3ScholarlyStringVal(r["projectNum"]); pn != "" {
			bullets = append(bullets, "- **Project Number**: `"+pn+"`")
		}
		if aid := wave3ScholarlyStringVal(r["applId"]); aid != "" {
			bullets = append(bullets, "- **Application ID**: `"+aid+"`")
		}
		if pis, okPI := r["principalInvestigators"].([]string); okPI && len(pis) > 0 {
			bullets = append(bullets, "- **Principal Investigators**: "+strings.Join(pis, ", "))
		}
		if org := wave3ScholarlyStringVal(r["organization"]); org != "" {
			bullets = append(bullets, "- **Organization**: "+org)
		}
		if ic := wave3ScholarlyStringVal(r["agencyIC"]); ic != "" {
			bullets = append(bullets, "- **Administering IC**: "+ic)
		}
		if fy := wave3ScholarlyStringVal(r["fiscalYear"]); fy != "" {
			bullets = append(bullets, "- **Fiscal Year**: "+fy)
		}
		if amt := wave3ScholarlyStringVal(r["awardAmount"]); amt != "" {
			bullets = append(bullets, "- **Award Amount**: "+amt)
		}
		if sd := wave3ScholarlyStringVal(r["startDate"]); sd != "" {
			ed := wave3ScholarlyStringVal(r["endDate"])
			if ed != "" {
				bullets = append(bullets, "- **Project Dates**: "+sd+" to "+ed)
			} else {
				bullets = append(bullets, "- **Start Date**: "+sd)
			}
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
		abs := wave3ScholarlyStringVal(r["abstract"])
		if abs != "" {
			blocks = append(blocks, "## Abstract\n\n"+abs)
		}
		desc := abs
		desc = wave3ScholarlyTruncateDesc(desc)
		authStr := ""
		if pis, okPI := r["principalInvestigators"].([]string); okPI {
			authStr = strings.Join(pis, ", ")
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			Description:   desc,
			Author:        authStr,
			PublishedTime: wave3ScholarlyStringVal(r["startDate"]),
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         wave3ScholarlyIntPtr(total),
			Returned:      wave3ScholarlyIntPtr(1),
		}, true
	}

	return &DeclarativeFormattedDoc{
		Title:     "NIH RePORTER Projects",
		Markdown:  "# NIH RePORTER Projects\n\n" + formatDeclarativeGFMTable([]string{"Project #", "Title", "Organization", "FY", "Award"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave3ScholarlyIntPtr(total),
		Returned:  wave3ScholarlyIntPtr(len(recs)),
		Truncated: wave3ScholarlyBoolPtr(total > len(recs)),
	}, true
}

// ── #310 NSF Awards JSON ────────────────────────────────────────────────────────────────────────

func wave3ScholarlyFormatNSFAwardsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || wave3ScholarlyIsGenericJSONError(m) {
		return nil, false
	}
	resp := wave3ScholarlyMapAt(m, "response")
	if resp == nil {
		return nil, false
	}
	if sn, exists := resp["serviceNotification"]; exists && sn != nil {
		if arr, okSN := sn.([]any); okSN && len(arr) > 0 {
			return nil, false
		}
	}
	awards, okA := resp["award"].([]any)
	if !okA || len(awards) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, av := range awards {
		if len(recs) >= wave3ScholarlyMaxRecords {
			break
		}
		am, okAM := av.(map[string]any)
		if !okAM {
			continue
		}
		id := wave3ScholarlyPlain(am["id"], 24)
		title := wave3ScholarlyPlain(am["title"], 280)
		if id == "" || title == "" {
			continue
		}
		agency := wave3ScholarlyPlain(am["agency"], 32)
		awardee := wave3ScholarlyFirstNonEmpty(wave3ScholarlyPlain(am["awardeeName"], 140), wave3ScholarlyPlain(am["awardee"], 140))
		city := wave3ScholarlyPlain(am["awardeeCity"], 64)
		state := wave3ScholarlyPlain(am["awardeeStateCode"], 16)
		pi := wave3ScholarlyPlain(am["pdPIName"], 100)
		if pi == "" {
			pi = strings.TrimSpace(wave3ScholarlyPlain(am["piFirstName"], 50) + " " + wave3ScholarlyPlain(am["piLastName"], 50))
		}
		amt := wave3ScholarlyFormatAmount(wave3ScholarlyFirstNonEmpty(wave3ScholarlyStringVal(am["fundsObligatedAmt"]), wave3ScholarlyStringVal(am["estimatedTotalAmt"])))
		date := wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(am["date"]))
		startDate := wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(am["startDate"]))
		expDate := wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(am["expDate"]))
		prog := wave3ScholarlyPlain(am["fundProgramName"], 140)
		abstract := wave3ScholarlyPlain(am["abstractText"], 3500)
		awardURL := "https://www.nsf.gov/awardsearch/show-award?AWD_ID=" + url.QueryEscape(id)
		wave3ScholarlyAddLink(&links, seen, awardURL, origURL)

		rec := map[string]any{
			"source":  "nsf-awards",
			"awardId": id,
			"title":   title,
		}
		if agency != "" {
			rec["agency"] = agency
		}
		if awardee != "" {
			rec["awardeeName"] = awardee
		}
		if pi != "" {
			rec["principalInvestigator"] = pi
		}
		if amt != "" {
			rec["fundsObligatedAmt"] = "$" + amt
		}
		if date != "" {
			rec["date"] = date
		}
		if startDate != "" {
			rec["startDate"] = startDate
		}
		if expDate != "" {
			rec["expDate"] = expDate
		}
		if prog != "" {
			rec["program"] = prog
		}
		if city != "" && state != "" {
			rec["location"] = city + ", " + state
		}
		if abstract != "" {
			rec["abstract"] = abstract
		}
		rec["url"] = awardURL
		recs = append(recs, rec)
		amtDisp := ""
		if amt != "" {
			amtDisp = "$" + amt
		}
		rows = append(rows, []string{id, title, awardee, pi, amtDisp})
	}
	if len(recs) == 0 {
		return nil, false
	}

	if len(recs) == 1 {
		r := recs[0]
		title := wave3ScholarlyStringVal(r["title"])
		var bullets []string
		bullets = append(bullets, "- **NSF Award ID**: `"+wave3ScholarlyStringVal(r["awardId"])+"`")
		if pi := wave3ScholarlyStringVal(r["principalInvestigator"]); pi != "" {
			bullets = append(bullets, "- **Principal Investigator**: "+pi)
		}
		if aw := wave3ScholarlyStringVal(r["awardeeName"]); aw != "" {
			bullets = append(bullets, "- **Awardee**: "+aw)
		}
		if loc := wave3ScholarlyStringVal(r["location"]); loc != "" {
			bullets = append(bullets, "- **Location**: "+loc)
		}
		if prog := wave3ScholarlyStringVal(r["program"]); prog != "" {
			bullets = append(bullets, "- **Program**: "+prog)
		}
		if amt := wave3ScholarlyStringVal(r["fundsObligatedAmt"]); amt != "" {
			bullets = append(bullets, "- **Obligated Amount**: "+amt)
		}
		if d := wave3ScholarlyStringVal(r["date"]); d != "" {
			bullets = append(bullets, "- **Award Date**: "+d)
		}
		if sd := wave3ScholarlyStringVal(r["startDate"]); sd != "" {
			ed := wave3ScholarlyStringVal(r["expDate"])
			if ed != "" {
				bullets = append(bullets, "- **Term**: "+sd+" to "+ed)
			} else {
				bullets = append(bullets, "- **Start Date**: "+sd)
			}
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
		abs := wave3ScholarlyStringVal(r["abstract"])
		if abs != "" {
			blocks = append(blocks, "## Abstract\n\n"+abs)
		}
		desc := abs
		desc = wave3ScholarlyTruncateDesc(desc)
		return &DeclarativeFormattedDoc{
			Title:         title,
			Description:   desc,
			Author:        wave3ScholarlyStringVal(r["principalInvestigator"]),
			PublishedTime: wave3ScholarlyStringVal(r["date"]),
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         wave3ScholarlyIntPtr(1),
			Returned:      wave3ScholarlyIntPtr(1),
		}, true
	}

	return &DeclarativeFormattedDoc{
		Title:    "NSF Awards Search",
		Markdown: "# NSF Awards Search\n\n" + formatDeclarativeGFMTable([]string{"Award ID", "Title", "Awardee", "PI", "Amount"}, rows),
		Links:    links,
		Records:  recs,
		Total:    wave3ScholarlyIntPtr(len(recs)),
		Returned: wave3ScholarlyIntPtr(len(recs)),
	}, true
}

// ── #311 DOE OSTI JSON ──────────────────────────────────────────────────────────────────────────

func wave3ScholarlyFormatDOEOSTIJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var items []any
	switch pv := parsed.(type) {
	case []any:
		items = pv
	case map[string]any:
		if wave3ScholarlyIsGenericJSONError(pv) {
			return nil, false
		}
		if arr, okR := pv["records"].([]any); okR {
			items = arr
		} else {
			items = []any{pv}
		}
	}
	if len(items) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, it := range items {
		if len(recs) >= wave3ScholarlyMaxRecords {
			break
		}
		rm, okRM := it.(map[string]any)
		if !okRM {
			continue
		}
		title := wave3ScholarlyPlain(rm["title"], 280)
		ostiID := wave3ScholarlyPlain(rm["osti_id"], 24)
		if title == "" {
			continue
		}
		doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(rm["doi"]))
		pubDate := wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(rm["publication_date"]))
		prodType := wave3ScholarlyPlain(rm["product_type"], 64)
		journal := wave3ScholarlyPlain(rm["journal_name"], 140)
		publisher := wave3ScholarlyPlain(rm["publisher"], 140)
		desc := wave3ScholarlyPlain(rm["description"], 3500)
		authors := wave3ScholarlyJoinStrings(rm["authors"], 12)
		researchOrgs := wave3ScholarlyJoinStrings(rm["research_orgs"], 6)
		sponsorOrgs := wave3ScholarlyJoinStrings(rm["sponsor_orgs"], 6)
		subjects := wave3ScholarlyJoinStrings(rm["subjects"], 6)

		biblioURL := ""
		if ostiID != "" {
			biblioURL = "https://www.osti.gov/biblio/" + ostiID
			wave3ScholarlyAddLink(&links, seen, biblioURL, origURL)
		}
		if linkArr, okL := rm["links"].([]any); okL {
			for _, lv := range linkArr {
				if lm, okLM := lv.(map[string]any); okLM {
					wave3ScholarlyAddLink(&links, seen, wave3ScholarlyStringVal(lm["href"]), origURL)
				}
			}
		}
		if doi != "" {
			wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
		}

		rec := map[string]any{
			"source": "doe-osti",
			"title":  title,
		}
		if ostiID != "" {
			rec["ostiId"] = ostiID
		}
		if doi != "" {
			rec["doi"] = doi
		}
		if pubDate != "" {
			rec["publicationDate"] = pubDate
		}
		if prodType != "" {
			rec["productType"] = prodType
		}
		if journal != "" {
			rec["journalName"] = journal
		}
		if publisher != "" {
			rec["publisher"] = publisher
		}
		if len(authors) > 0 {
			rec["authors"] = authors
		}
		if len(researchOrgs) > 0 {
			rec["researchOrgs"] = researchOrgs
		}
		if len(sponsorOrgs) > 0 {
			rec["sponsorOrgs"] = sponsorOrgs
		}
		if len(subjects) > 0 {
			rec["subjects"] = subjects
		}
		if desc != "" {
			rec["description"] = desc
		}
		if biblioURL != "" {
			rec["url"] = biblioURL
		}
		recs = append(recs, rec)
		rows = append(rows, []string{ostiID, title, prodType, pubDate, doi})
	}
	if len(recs) == 0 {
		return nil, false
	}

	if len(recs) == 1 {
		r := recs[0]
		title := wave3ScholarlyStringVal(r["title"])
		var bullets []string
		if oid := wave3ScholarlyStringVal(r["ostiId"]); oid != "" {
			bullets = append(bullets, "- **OSTI ID**: `"+oid+"`")
		}
		if a, okA := r["authors"].([]string); okA && len(a) > 0 {
			bullets = append(bullets, "- **Authors**: "+strings.Join(a, "; "))
		}
		if pt := wave3ScholarlyStringVal(r["productType"]); pt != "" {
			bullets = append(bullets, "- **Product Type**: "+pt)
		}
		if j := wave3ScholarlyStringVal(r["journalName"]); j != "" {
			bullets = append(bullets, "- **Journal**: "+j)
		}
		if pub := wave3ScholarlyStringVal(r["publisher"]); pub != "" {
			bullets = append(bullets, "- **Publisher**: "+pub)
		}
		if pd := wave3ScholarlyStringVal(r["publicationDate"]); pd != "" {
			bullets = append(bullets, "- **Published**: "+pd)
		}
		if d := wave3ScholarlyStringVal(r["doi"]); d != "" {
			bullets = append(bullets, "- **DOI**: `"+d+"`")
		}
		if ro, okRO := r["researchOrgs"].([]string); okRO && len(ro) > 0 {
			bullets = append(bullets, "- **Research Organizations**: "+strings.Join(ro, "; "))
		}
		if so, okSO := r["sponsorOrgs"].([]string); okSO && len(so) > 0 {
			bullets = append(bullets, "- **Sponsoring Organizations**: "+strings.Join(so, "; "))
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
		desc := wave3ScholarlyStringVal(r["description"])
		if desc != "" {
			blocks = append(blocks, "## Abstract\n\n"+desc)
		}
		shortDesc := desc
		shortDesc = wave3ScholarlyTruncateDesc(shortDesc)
		authShort := ""
		if a, okA := r["authors"].([]string); okA && len(a) > 0 {
			if len(a) > 4 {
				authShort = strings.Join(a[:4], "; ")
			} else {
				authShort = strings.Join(a, "; ")
			}
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			Description:   shortDesc,
			Author:        authShort,
			PublishedTime: wave3ScholarlyStringVal(r["publicationDate"]),
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         wave3ScholarlyIntPtr(1),
			Returned:      wave3ScholarlyIntPtr(1),
		}, true
	}

	return &DeclarativeFormattedDoc{
		Title:    "DOE OSTI Records",
		Markdown: "# DOE OSTI Records\n\n" + formatDeclarativeGFMTable([]string{"OSTI ID", "Title", "Type", "Published", "DOI"}, rows),
		Links:    links,
		Records:  recs,
		Total:    wave3ScholarlyIntPtr(len(recs)),
		Returned: wave3ScholarlyIntPtr(len(recs)),
	}, true
}

// ── #312 Research Repository Pack JSON (Zenodo, Figshare, Dryad, OSF) ───────────────────────────

func wave3ScholarlyFormatRepoPackJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || wave3ScholarlyIsGenericJSONError(m) {
		return nil, false
	}

	var repoName, recID, title, desc, doi, pubDate, license, itemURL string
	var authors, keywords []string
	var fileCount int

	lowURL := strings.ToLower(origURL)

	// 1. OSF JSON:API (`data.type == "nodes"`)
	if dataObj := wave3ScholarlyMapAt(m, "data"); dataObj != nil && wave3ScholarlyPlain(dataObj["type"], 24) == "nodes" {
		repoName = "OSF"
		recID = wave3ScholarlyPlain(dataObj["id"], 32)
		attrs := wave3ScholarlyMapAt(dataObj, "attributes")
		if attrs == nil {
			return nil, false
		}
		title = wave3ScholarlyPlain(attrs["title"], 280)
		desc = wave3ScholarlyPlain(attrs["description"], 3500)
		pubDate = wave3ScholarlyNormalizeDate(wave3ScholarlyFirstNonEmpty(wave3ScholarlyStringVal(attrs["date_modified"]), wave3ScholarlyStringVal(attrs["date_created"])))
		keywords = wave3ScholarlyJoinStrings(attrs["tags"], 10)
		itemURL = SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(wave3ScholarlyValAt(dataObj, "links", "html")), origURL)
		if itemURL == "" && recID != "" {
			itemURL = "https://osf.io/" + recID + "/"
		}
	} else if m["metadata"] != nil && (strings.Contains(lowURL, "zenodo.org") || m["conceptrecid"] != nil || m["recid"] != nil) {
		// 2. Zenodo record JSON
		repoName = "Zenodo"
		recID = wave3ScholarlyPlain(m["id"], 32)
		meta := wave3ScholarlyMapAt(m, "metadata")
		if meta == nil {
			return nil, false
		}
		title = wave3ScholarlyPlain(meta["title"], 280)
		desc = wave3ScholarlyPlain(wave3ScholarlyCleanText(wave3ScholarlyStringVal(meta["description"])), 3500)
		doi = wave3ScholarlyNormalizeDOI(wave3ScholarlyFirstNonEmpty(wave3ScholarlyStringVal(m["doi"]), wave3ScholarlyStringVal(meta["doi"])))
		pubDate = wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(meta["publication_date"]))
		license = wave3ScholarlyPlain(wave3ScholarlyValAt(meta, "license", "id"), 64)
		keywords = wave3ScholarlyJoinStrings(meta["keywords"], 10)
		if creators, okC := meta["creators"].([]any); okC {
			for _, cv := range creators {
				if len(authors) >= 16 {
					break
				}
				if cm, okCM := cv.(map[string]any); okCM {
					if n := wave3ScholarlyPlain(cm["name"], 100); n != "" {
						authors = append(authors, n)
					}
				}
			}
		}
		if files, okF := m["files"].([]any); okF {
			fileCount = len(files)
		}
		itemURL = SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(wave3ScholarlyValAt(m, "links", "self_html")), origURL)
		if itemURL == "" && recID != "" {
			itemURL = "https://zenodo.org/records/" + recID
		}
	} else if strings.Contains(lowURL, "datadryad.org") || m["identifier"] != nil && (m["storageSize"] != nil || m["versionNumber"] != nil) {
		// 3. Dryad API v2 dataset JSON
		repoName = "Dryad"
		recID = wave3ScholarlyPlain(m["id"], 32)
		title = wave3ScholarlyPlain(m["title"], 280)
		desc = wave3ScholarlyPlain(wave3ScholarlyCleanText(wave3ScholarlyStringVal(m["abstract"])), 3500)
		doi = wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(m["identifier"]))
		pubDate = wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(m["publicationDate"]))
		license = wave3ScholarlyPlain(m["license"], 120)
		keywords = wave3ScholarlyJoinStrings(m["keywords"], 10)
		if aArr, okA := m["authors"].([]any); okA {
			for _, av := range aArr {
				if len(authors) >= 16 {
					break
				}
				if am, okAM := av.(map[string]any); okAM {
					full := strings.TrimSpace(wave3ScholarlyPlain(am["firstName"], 50) + " " + wave3ScholarlyPlain(am["lastName"], 50))
					if full != "" {
						authors = append(authors, full)
					}
				}
			}
		}
		if doi != "" {
			itemURL = "https://datadryad.org/dataset/doi:" + doi
		}
	} else {
		// 4. Figshare API v2 article JSON
		repoName = "Figshare"
		recID = wave3ScholarlyPlain(m["id"], 32)
		title = wave3ScholarlyPlain(m["title"], 280)
		desc = wave3ScholarlyPlain(wave3ScholarlyCleanText(wave3ScholarlyStringVal(m["description"])), 3500)
		doi = wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(m["doi"]))
		pubDate = wave3ScholarlyNormalizeDate(wave3ScholarlyFirstNonEmpty(wave3ScholarlyStringVal(m["published_date"]), wave3ScholarlyStringVal(m["posted_date"]), wave3ScholarlyStringVal(m["created_date"])))
		license = wave3ScholarlyPlain(wave3ScholarlyValAt(m, "license", "name"), 80)
		keywords = wave3ScholarlyJoinStrings(m["tags"], 10)
		if aArr, okA := m["authors"].([]any); okA {
			for _, av := range aArr {
				if len(authors) >= 16 {
					break
				}
				if am, okAM := av.(map[string]any); okAM {
					if fn := wave3ScholarlyPlain(am["full_name"], 100); fn != "" {
						authors = append(authors, fn)
					}
				}
			}
		}
		if files, okF := m["files"].([]any); okF {
			fileCount = len(files)
		}
		itemURL = SanitizeSchemaHTTPSURL(wave3ScholarlyFirstNonEmpty(wave3ScholarlyStringVal(m["url_public_html"]), wave3ScholarlyStringVal(m["figshare_url"])), origURL)
	}

	if title == "" {
		return nil, false
	}

	var bullets []string
	bullets = append(bullets, "- **Repository**: "+repoName)
	if recID != "" {
		bullets = append(bullets, "- **Record ID**: `"+recID+"`")
	}
	if doi != "" {
		bullets = append(bullets, "- **DOI**: `"+doi+"`")
	}
	if len(authors) > 0 {
		bullets = append(bullets, "- **Authors**: "+strings.Join(authors, ", "))
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if license != "" {
		bullets = append(bullets, "- **License**: "+license)
	}
	if fileCount > 0 {
		bullets = append(bullets, "- **Files**: "+strconv.Itoa(fileCount))
	}
	if len(keywords) > 0 {
		bullets = append(bullets, "- **Keywords**: "+strings.Join(keywords, ", "))
	}
	if itemURL != "" {
		bullets = append(bullets, "- **URL**: "+itemURL)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+desc)
	}

	var links []string
	seen := make(map[string]bool)
	wave3ScholarlyAddLink(&links, seen, itemURL, origURL)
	if doi != "" {
		wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
	}

	rec := map[string]any{
		"source":     "research-repo-pack",
		"repository": repoName,
		"title":      title,
	}
	if recID != "" {
		rec["id"] = recID
	}
	if doi != "" {
		rec["doi"] = doi
	}
	if pubDate != "" {
		rec["publishedDate"] = pubDate
	}
	if license != "" {
		rec["license"] = license
	}
	if len(authors) > 0 {
		rec["authors"] = authors
	}
	if itemURL != "" {
		rec["url"] = itemURL
	}

	shortDesc := desc
	shortDesc = wave3ScholarlyTruncateDesc(shortDesc)
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   shortDesc,
		Author:        strings.Join(authors, ", "),
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3ScholarlyIntPtr(1),
		Returned:      wave3ScholarlyIntPtr(1),
	}, true
}

// ── #313 DataCite JSON:API ──────────────────────────────────────────────────────────────────────

func wave3ScholarlyFormatDataCiteJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || wave3ScholarlyIsGenericJSONError(m) {
		return nil, false
	}

	var items []map[string]any
	switch dv := m["data"].(type) {
	case map[string]any:
		items = []map[string]any{dv}
	case []any:
		for _, el := range dv {
			if len(items) >= wave3ScholarlyMaxRecords {
				break
			}
			if em, okEM := el.(map[string]any); okEM {
				items = append(items, em)
			}
		}
	}
	if len(items) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, item := range items {
		attrs := wave3ScholarlyMapAt(item, "attributes")
		if attrs == nil {
			continue
		}
		doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyFirstNonEmpty(wave3ScholarlyStringVal(attrs["doi"]), wave3ScholarlyStringVal(item["id"])))
		title := ""
		if titles, okT := attrs["titles"].([]any); okT && len(titles) > 0 {
			if tm, okTM := titles[0].(map[string]any); okTM {
				title = wave3ScholarlyPlain(tm["title"], 280)
			}
		}
		if title == "" && doi == "" {
			continue
		}
		if title == "" {
			title = doi
		}
		publisher := wave3ScholarlyPlain(attrs["publisher"], 140)
		pubYear := wave3ScholarlyPlain(attrs["publicationYear"], 8)
		resType := wave3ScholarlyPlain(wave3ScholarlyValAt(attrs, "types", "resourceTypeGeneral"), 64)
		targetURL := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(attrs["url"]), origURL)
		wave3ScholarlyAddLink(&links, seen, targetURL, origURL)
		if doi != "" {
			wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
			wave3ScholarlyAddLink(&links, seen, "https://commons.datacite.org/doi.org/"+doi, origURL)
		}

		var creators []string
		if crArr, okCR := attrs["creators"].([]any); okCR {
			for _, cv := range crArr {
				if len(creators) >= 16 {
					break
				}
				if cm, okCM := cv.(map[string]any); okCM {
					n := wave3ScholarlyPlain(cm["name"], 100)
					if n == "" {
						n = strings.TrimSpace(wave3ScholarlyPlain(cm["givenName"], 50) + " " + wave3ScholarlyPlain(cm["familyName"], 50))
					}
					if n != "" {
						creators = append(creators, n)
					}
				}
			}
		}

		desc := ""
		if descArr, okD := attrs["descriptions"].([]any); okD && len(descArr) > 0 {
			if dm, okDM := descArr[0].(map[string]any); okDM {
				desc = wave3ScholarlyPlain(wave3ScholarlyCleanText(wave3ScholarlyStringVal(dm["description"])), 3500)
			}
		}

		rec := map[string]any{
			"source": "datacite",
			"doi":    doi,
			"title":  title,
		}
		if len(creators) > 0 {
			rec["creators"] = creators
		}
		if publisher != "" {
			rec["publisher"] = publisher
		}
		if pubYear != "" {
			rec["publicationYear"] = pubYear
		}
		if resType != "" {
			rec["resourceType"] = resType
		}
		if targetURL != "" {
			rec["url"] = targetURL
		}
		if desc != "" {
			rec["description"] = desc
		}
		recs = append(recs, rec)
		rows = append(rows, []string{doi, title, publisher, pubYear, resType})
	}
	if len(recs) == 0 {
		return nil, false
	}

	total := len(recs)
	if f, okF := wave3ScholarlyFloatVal(wave3ScholarlyValAt(m, "meta", "total")); okF && int(f) > total {
		total = int(f)
	}

	if len(recs) == 1 {
		r := recs[0]
		title := wave3ScholarlyStringVal(r["title"])
		var bullets []string
		if d := wave3ScholarlyStringVal(r["doi"]); d != "" {
			bullets = append(bullets, "- **DOI**: `"+d+"`")
		}
		if cr, okCR := r["creators"].([]string); okCR && len(cr) > 0 {
			bullets = append(bullets, "- **Creators**: "+strings.Join(cr, ", "))
		}
		if pub := wave3ScholarlyStringVal(r["publisher"]); pub != "" {
			bullets = append(bullets, "- **Publisher**: "+pub)
		}
		if py := wave3ScholarlyStringVal(r["publicationYear"]); py != "" {
			bullets = append(bullets, "- **Publication Year**: "+py)
		}
		if rt := wave3ScholarlyStringVal(r["resourceType"]); rt != "" {
			bullets = append(bullets, "- **Resource Type**: "+rt)
		}
		if u := wave3ScholarlyStringVal(r["url"]); u != "" {
			bullets = append(bullets, "- **Landing URL**: "+u)
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
		desc := wave3ScholarlyStringVal(r["description"])
		if desc != "" {
			blocks = append(blocks, "## Description\n\n"+desc)
		}
		shortDesc := desc
		shortDesc = wave3ScholarlyTruncateDesc(shortDesc)
		authShort := ""
		if cr, okCR := r["creators"].([]string); okCR && len(cr) > 0 {
			if len(cr) > 4 {
				authShort = strings.Join(cr[:4], ", ")
			} else {
				authShort = strings.Join(cr, ", ")
			}
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			Description:   shortDesc,
			Author:        authShort,
			PublishedTime: wave3ScholarlyStringVal(r["publicationYear"]),
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         wave3ScholarlyIntPtr(total),
			Returned:      wave3ScholarlyIntPtr(1),
		}, true
	}

	return &DeclarativeFormattedDoc{
		Title:     "DataCite DOIs",
		Markdown:  "# DataCite DOIs\n\n" + formatDeclarativeGFMTable([]string{"DOI", "Title", "Publisher", "Year", "Type"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave3ScholarlyIntPtr(total),
		Returned:  wave3ScholarlyIntPtr(len(recs)),
		Truncated: wave3ScholarlyBoolPtr(total > len(recs)),
	}, true
}

// ── HTML Extractors (#301-#314) ─────────────────────────────────────────────────────────────────

func wave3ScholarlyExtractAcademicMetaHTML(rawHTML, baseURL, extractorID, sourceName string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	title := wave3ScholarlyFirstNonEmpty(
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "citation_title"), 280),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 280),
	)
	if title == "" && doc != nil {
		title = SanitizeSchemaPlainField(wave3ScholarlyCleanText(doc.Text("h1")), 280)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(extractTitleLinearQuick(rawHTML), 280)
	}
	if title == "" || wave3ScholarlyIsNegativeTitle(title) || wave3ScholarlyIsGenericTitle(title) {
		return nil
	}

	var authors []string
	for _, a := range extractAllMetaContentsDeclHTML(rawHTML, "citation_author") {
		if len(authors) >= 20 {
			break
		}
		if clean := SanitizeSchemaPlainField(a, 100); clean != "" {
			authors = append(authors, clean)
		}
	}
	pubDate := wave3ScholarlyNormalizeDate(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "citation_publication_date"),
		extractMetaContentDeclHTML(rawHTML, "citation_date"),
		extractMetaContentDeclHTML(rawHTML, "citation_online_date"),
	))
	doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "citation_doi"),
		extractMetaContentDeclHTML(rawHTML, "dc.identifier"),
	))
	journal := SanitizeSchemaPlainField(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "citation_journal_title"),
		extractMetaContentDeclHTML(rawHTML, "citation_conference_title"),
		extractMetaContentDeclHTML(rawHTML, "citation_preprint_server"),
	), 140)
	pdfURL := SanitizeSchemaHTTPSURL(extractMetaContentDeclHTML(rawHTML, "citation_pdf_url"), baseURL)
	abstract := SanitizeSchemaPlainField(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "citation_abstract"),
		extractMetaContentDeclHTML(rawHTML, "description"),
		extractMetaContentDeclHTML(rawHTML, "og:description"),
	), 3500)

	// Try JSON-LD ScholarlyArticle / Dataset enrichment if meta tags were sparse
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 8) {
		if pubDate == "" {
			pubDate = wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(ld["datePublished"]))
		}
		if abstract == "" {
			abstract = wave3ScholarlyPlain(ld["description"], 3500)
		}
		if doi == "" {
			doi = wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(ld["sameAs"]))
		}
	}

	if abstract == "" && doc != nil {
		for _, sel := range []string{"#abstract", ".abstract", ".pane-biorxiv-abstract", ".abstract-content", ".s-abstract-content", "article p", "main p"} {
			if txt := SanitizeSchemaPlainField(wave3ScholarlyCleanText(doc.Text(sel)), 3500); len(txt) >= 30 {
				abstract = strings.TrimPrefix(txt, "Abstract")
				abstract = strings.TrimSpace(strings.TrimPrefix(abstract, ":"))
				break
			}
		}
	}

	if len(authors) == 0 && doi == "" && abstract == "" && pdfURL == "" {
		return nil
	}

	var bullets []string
	if len(authors) > 0 {
		bullets = append(bullets, "- **Authors**: "+strings.Join(authors, ", "))
	}
	if journal != "" {
		bullets = append(bullets, "- **Venue / Journal**: "+journal)
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if doi != "" {
		bullets = append(bullets, "- **DOI**: `"+doi+"`")
	}
	if pdfURL != "" {
		bullets = append(bullets, "- **PDF**: "+pdfURL)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if abstract != "" {
		blocks = append(blocks, "## Abstract\n\n"+abstract)
	}

	var links []string
	seen := make(map[string]bool)
	wave3ScholarlyAddLink(&links, seen, baseURL, baseURL)
	wave3ScholarlyAddLink(&links, seen, pdfURL, baseURL)
	if doi != "" {
		wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, baseURL)
	}

	rec := map[string]any{
		"source": sourceName,
		"title":  title,
		"url":    baseURL,
	}
	if len(authors) > 0 {
		rec["authors"] = authors
	}
	if journal != "" {
		rec["venue"] = journal
	}
	if pubDate != "" {
		rec["publishedDate"] = pubDate
	}
	if doi != "" {
		rec["doi"] = doi
	}
	if pdfURL != "" {
		rec["pdfUrl"] = pdfURL
	}

	shortDesc := abstract
	shortDesc = wave3ScholarlyTruncateDesc(shortDesc)
	authShort := strings.Join(authors, ", ")
	if len(authors) > 4 {
		authShort = strings.Join(authors[:4], ", ")
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   shortDesc,
		Author:        authShort,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3ScholarlyIntPtr(1),
		Returned:      wave3ScholarlyIntPtr(1),
	}
}

func wave3ScholarlyExtractInfoPageHTML(rawHTML, baseURL, extractorID, sourceName string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := wave3ScholarlyFirstNonEmpty(
		SanitizeSchemaPlainField(wave3ScholarlyCleanText(doc.Text("h1")), 240),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 240),
		SanitizeSchemaPlainField(extractTitleLinearQuick(rawHTML), 240),
	)
	if title == "" || wave3ScholarlyIsNegativeTitle(title) {
		return nil
	}
	desc := SanitizeSchemaPlainField(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "og:description"),
		extractMetaContentDeclHTML(rawHTML, "description"),
	), 600)
	var paras []string
	for _, p := range doc.Select("main p, article p, p", 8) {
		txt := SanitizeSchemaPlainField(wave3ScholarlyCleanText(p.Text()), 600)
		if len(txt) >= 25 {
			paras = append(paras, txt)
		}
	}
	if desc == "" && len(paras) == 0 {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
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
		Records:     []map[string]any{{"source": sourceName, "title": title, "url": baseURL}},
		Total:       wave3ScholarlyIntPtr(1),
		Returned:    wave3ScholarlyIntPtr(1),
	}
}

func wave3ScholarlyExtractORCIDHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	// Strict Angular CSR SPA rejection: <title>ORCID</title> + [ROBOTS_PARAMETERS] / no researcher name
	if strings.Contains(probeLower, "[robots_parameters]") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	title := ""
	if doc != nil {
		title = SanitizeSchemaPlainField(wave3ScholarlyCleanText(doc.Text("h1")), 180)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 180)
	}
	if title == "" || strings.EqualFold(title, "ORCID") || wave3ScholarlyIsNegativeTitle(title) || wave3ScholarlyIsGenericTitle(title) {
		return nil
	}
	orcidID := ""
	if u, err := url.Parse(baseURL); err == nil {
		orcidID = wave3ScholarlyNormalizeORCID(strings.Trim(u.Path, "/"))
	}
	var bullets []string
	if orcidID != "" {
		bullets = append(bullets, "- **ORCID**: `"+orcidID+"`")
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if doc != nil {
		if bio := SanitizeSchemaPlainField(wave3ScholarlyCleanText(doc.Text(".biography, #biography")), 1500); bio != "" {
			blocks = append(blocks, "## Biography\n\n"+bio)
		}
	}
	if len(blocks) < 2 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Author:      title,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{{"source": "orcid", "orcid": orcidID, "name": title, "url": baseURL}},
		Total:       wave3ScholarlyIntPtr(1),
		Returned:    wave3ScholarlyIntPtr(1),
	}
}

func wave3ScholarlyExtractRORHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	title := ""
	if doc != nil {
		title = SanitizeSchemaPlainField(wave3ScholarlyCleanText(doc.Text("h1")), 220)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 220)
	}
	if title == "" || wave3ScholarlyIsNegativeTitle(title) || wave3ScholarlyIsGenericTitle(title) {
		return nil
	}
	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 600)
	if desc == "" && doc != nil {
		desc = SanitizeSchemaPlainField(wave3ScholarlyCleanText(doc.Text("main p, p")), 600)
	}
	if desc == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + desc,
		Links:       []string{baseURL},
		Records:     []map[string]any{{"source": "ror", "name": title, "url": baseURL}},
		Total:       wave3ScholarlyIntPtr(1),
		Returned:    wave3ScholarlyIntPtr(1),
	}
}

func wave3ScholarlyExtractDBLPHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	if strings.Contains(probeLower, "anubis_version") || strings.Contains(probeLower, "anubis_challenge") || strings.Contains(probeLower, "making sure you're not a bot") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := wave3ScholarlyFirstNonEmpty(
		SanitizeSchemaPlainField(wave3ScholarlyCleanText(doc.Text("#headline h1, h1")), 260),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 260),
	)
	if title == "" || wave3ScholarlyIsNegativeTitle(title) || wave3ScholarlyIsGenericTitle(title) {
		return nil
	}

	var recs []map[string]any
	var itemBullets []string
	var links []string
	seen := make(map[string]bool)
	wave3ScholarlyAddLink(&links, seen, baseURL, baseURL)

	for _, el := range doc.Select("li.entry cite.data, cite.data", 25) {
		txt := SanitizeSchemaPlainField(wave3ScholarlyCleanText(el.Text()), 400)
		if txt == "" {
			continue
		}
		itemBullets = append(itemBullets, "- "+txt)
		recs = append(recs, map[string]any{
			"source":   "dblp",
			"citation": txt,
		})
	}
	if len(recs) == 0 {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(itemBullets, "\n")}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave3ScholarlyIntPtr(len(recs)),
		Returned:    wave3ScholarlyIntPtr(len(recs)),
	}
}

func wave3ScholarlyExtractNIHReporterHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	title := ""
	if doc != nil {
		title = SanitizeSchemaPlainField(wave3ScholarlyCleanText(doc.Text("h1.project-title, h1")), 260)
	}
	if title == "" || wave3ScholarlyIsNegativeTitle(title) || wave3ScholarlyIsGenericTitle(title) {
		return nil
	}
	desc := ""
	if doc != nil {
		desc = SanitizeSchemaPlainField(wave3ScholarlyCleanText(doc.Text(".abstract-text, #abstract, main p")), 2000)
	}
	if desc == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + desc,
		Links:       []string{baseURL},
		Records:     []map[string]any{{"source": "nih-reporter", "title": title, "url": baseURL}},
		Total:       wave3ScholarlyIntPtr(1),
		Returned:    wave3ScholarlyIntPtr(1),
	}
}

func wave3ScholarlyExtractNSFAwardsHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	title := ""
	if doc != nil {
		title = SanitizeSchemaPlainField(wave3ScholarlyCleanText(doc.Text("h1.award-title, h1")), 260)
	}
	if title == "" || wave3ScholarlyIsNegativeTitle(title) || wave3ScholarlyIsGenericTitle(title) {
		return nil
	}
	desc := ""
	if doc != nil {
		desc = SanitizeSchemaPlainField(wave3ScholarlyCleanText(doc.Text(".award-abstract, #abstract, main p")), 2000)
	}
	if desc == "" {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + desc,
		Links:       []string{baseURL},
		Records:     []map[string]any{{"source": "nsf-awards", "title": title, "url": baseURL}},
		Total:       wave3ScholarlyIntPtr(1),
		Returned:    wave3ScholarlyIntPtr(1),
	}
}

func wave3ScholarlyExtractRepoPackHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	repoName := "Research Repository"
	switch {
	case strings.Contains(urlLower, "zenodo.org"):
		repoName = "Zenodo"
	case strings.Contains(urlLower, "datadryad.org"):
		repoName = "Dryad"
	case strings.Contains(urlLower, "osf.io"):
		repoName = "OSF"
	case strings.Contains(urlLower, "figshare.com"):
		repoName = "Figshare"
	}

	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	title := wave3ScholarlyFirstNonEmpty(
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "citation_title"), 280),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 280),
	)
	if title == "" && doc != nil {
		title = SanitizeSchemaPlainField(wave3ScholarlyCleanText(doc.Text("h1")), 280)
	}
	if title == "" || wave3ScholarlyIsNegativeTitle(title) || wave3ScholarlyIsGenericTitle(title) {
		return nil
	}

	var authors []string
	for _, a := range extractAllMetaContentsDeclHTML(rawHTML, "citation_author") {
		if len(authors) >= 16 {
			break
		}
		if clean := SanitizeSchemaPlainField(a, 100); clean != "" {
			authors = append(authors, clean)
		}
	}
	pubDate := wave3ScholarlyNormalizeDate(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "citation_publication_date"),
		extractMetaContentDeclHTML(rawHTML, "citation_date"),
	))
	doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "citation_doi"),
		extractMetaContentDeclHTML(rawHTML, "dc.identifier"),
	))
	desc := SanitizeSchemaPlainField(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "og:description"),
		extractMetaContentDeclHTML(rawHTML, "description"),
	), 3500)

	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 8) {
		if pubDate == "" {
			pubDate = wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(ld["datePublished"]))
		}
		if desc == "" {
			rawDesc := wave3ScholarlyStringVal(ld["description"])
			if rawDesc == "" {
				if dArr, okArr := ld["description"].([]any); okArr {
					var parts []string
					for _, item := range dArr {
						if s := wave3ScholarlyCleanText(wave3ScholarlyStringVal(item)); s != "" {
							parts = append(parts, s)
						}
					}
					rawDesc = strings.Join(parts, "\n\n")
				}
			}
			if rawDesc != "" {
				desc = wave3ScholarlyPlain(wave3ScholarlyCleanText(rawDesc), 3500)
			}
		}
		if doi == "" {
			doi = wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(ld["identifier"]))
			if doi == "" {
				if idObj, okID := ld["identifier"].(map[string]any); okID {
					doi = wave3ScholarlyNormalizeDOI(wave3ScholarlyFirstNonEmpty(
						wave3ScholarlyStringVal(idObj["value"]),
						wave3ScholarlyStringVal(idObj["url"]),
					))
				}
			}
			if doi == "" {
				doi = wave3ScholarlyNormalizeDOI(wave3ScholarlyFirstNonEmpty(
					wave3ScholarlyStringVal(ld["@id"]),
					wave3ScholarlyStringVal(ld["url"]),
				))
			}
		}
		if len(authors) == 0 {
			addAuthor := func(rawName string) {
				if len(authors) >= 16 {
					return
				}
				if clean := SanitizeSchemaPlainField(rawName, 100); clean != "" {
					for _, existing := range authors {
						if strings.EqualFold(existing, clean) {
							return
						}
					}
					authors = append(authors, clean)
				}
			}
			extractCreatorVal := func(val any) {
				switch cv := val.(type) {
				case string:
					addAuthor(cv)
				case map[string]any:
					name := wave3ScholarlyStringVal(cv["name"])
					if name == "" {
						given := wave3ScholarlyStringVal(cv["givenName"])
						family := wave3ScholarlyStringVal(cv["familyName"])
						name = strings.TrimSpace(given + " " + family)
					}
					addAuthor(name)
				case []any:
					for _, item := range cv {
						switch iv := item.(type) {
						case string:
							addAuthor(iv)
						case map[string]any:
							name := wave3ScholarlyStringVal(iv["name"])
							if name == "" {
								given := wave3ScholarlyStringVal(iv["givenName"])
								family := wave3ScholarlyStringVal(iv["familyName"])
								name = strings.TrimSpace(given + " " + family)
							}
							addAuthor(name)
						}
					}
				}
			}
			if ld["creator"] != nil {
				extractCreatorVal(ld["creator"])
			} else if ld["author"] != nil {
				extractCreatorVal(ld["author"])
			}
		}
	}

	if desc == "" && doc != nil {
		for _, sel := range []string{"#description", ".abstract", "section p", "main p"} {
			if txt := SanitizeSchemaPlainField(wave3ScholarlyCleanText(doc.Text(sel)), 3500); len(txt) >= 25 {
				desc = txt
				break
			}
		}
	}
	if len(authors) == 0 && doi == "" && desc == "" {
		return nil
	}

	var bullets []string
	bullets = append(bullets, "- **Repository**: "+repoName)
	if len(authors) > 0 {
		bullets = append(bullets, "- **Authors**: "+strings.Join(authors, ", "))
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if doi != "" {
		bullets = append(bullets, "- **DOI**: `"+doi+"`")
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+desc)
	}

	var links []string
	seen := make(map[string]bool)
	wave3ScholarlyAddLink(&links, seen, baseURL, baseURL)
	if doi != "" {
		wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, baseURL)
	}

	rec := map[string]any{
		"source":     "research-repo-pack",
		"repository": repoName,
		"title":      title,
		"url":        baseURL,
	}
	if doi != "" {
		rec["doi"] = doi
	}
	if pubDate != "" {
		rec["publishedDate"] = pubDate
	}
	if len(authors) > 0 {
		rec["authors"] = authors
	}

	shortDesc := desc
	shortDesc = wave3ScholarlyTruncateDesc(shortDesc)
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   shortDesc,
		Author:        strings.Join(authors, ", "),
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3ScholarlyIntPtr(1),
		Returned:      wave3ScholarlyIntPtr(1),
	}
}

func wave3ScholarlyExtractDataCiteHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if m := wave3ScholarlyRxNextData.FindStringSubmatch(rawHTML); len(m) >= 2 {
		if parsed, ok := decodeJSONWithNumbers([]byte(m[1])); ok {
			if pm, okPM := parsed.(map[string]any); okPM {
				if work := wave3ScholarlyMapAt(pm, "props", "pageProps", "work"); work != nil {
					if title := wave3ScholarlyPlain(wave3ScholarlyFirstNonEmpty(wave3ScholarlyStringVal(work["title"]), wave3ScholarlyStringVal(wave3ScholarlyValAt(work, "titles", "0", "title"))), 280); title != "" {
						doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(work["doi"]))
						desc := wave3ScholarlyPlain(work["description"], 3000)
						var links []string
						seen := make(map[string]bool)
						wave3ScholarlyAddLink(&links, seen, baseURL, baseURL)
						if doi != "" {
							wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, baseURL)
						}
						blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
						if doi != "" {
							blocks = append(blocks, "- **DOI**: `"+doi+"`")
						}
						if desc != "" {
							blocks = append(blocks, desc)
						}
						return &DeclarativePostFetchResult{
							ExtractorID: extractorID,
							Title:       title,
							Description: desc,
							Markdown:    strings.Join(blocks, "\n\n"),
							Links:       links,
							Records:     []map[string]any{{"source": "datacite", "doi": doi, "title": title, "url": baseURL}},
							Total:       wave3ScholarlyIntPtr(1),
							Returned:    wave3ScholarlyIntPtr(1),
						}
					}
				}
			}
		}
	}
	return wave3ScholarlyExtractAcademicMetaHTML(rawHTML, baseURL, extractorID, "datacite")
}

func wave3ScholarlyExtractSSRNNBERHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	title := wave3ScholarlyFirstNonEmpty(
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "citation_title"), 280),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 280),
	)
	if title == "" && doc != nil {
		title = SanitizeSchemaPlainField(wave3ScholarlyCleanText(doc.Text("h1")), 280)
	}
	if title == "" || wave3ScholarlyIsNegativeTitle(title) || wave3ScholarlyIsGenericTitle(title) {
		return nil
	}

	var authors []string
	for _, a := range extractAllMetaContentsDeclHTML(rawHTML, "citation_author") {
		if len(authors) >= 20 {
			break
		}
		if clean := SanitizeSchemaPlainField(a, 100); clean != "" {
			authors = append(authors, clean)
		}
	}
	pubDate := wave3ScholarlyNormalizeDate(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "citation_publication_date"),
		extractMetaContentDeclHTML(rawHTML, "citation_date"),
		extractMetaContentDeclHTML(rawHTML, "dcterms.issued"),
	))
	doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "citation_doi"),
		extractMetaContentDeclHTML(rawHTML, "dcterms.identifier"),
	))
	reportNum := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "citation_technical_report_number"), 48)
	pdfURL := SanitizeSchemaHTTPSURL(extractMetaContentDeclHTML(rawHTML, "citation_pdf_url"), baseURL)
	abstract := SanitizeSchemaPlainField(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "citation_abstract"),
		extractMetaContentDeclHTML(rawHTML, "dcterms.abstract"),
		extractMetaContentDeclHTML(rawHTML, "description"),
		extractMetaContentDeclHTML(rawHTML, "og:description"),
	), 3500)

	if doc != nil && (abstract == "" || len(abstract) < 60) {
		for _, sel := range []string{".page-header__intro", ".abstract-text", "#abstract", ".field--name-body", "article p", "main p"} {
			if txt := SanitizeSchemaPlainField(wave3ScholarlyCleanText(doc.Text(sel)), 3500); len(txt) >= 40 {
				txt = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(txt, "Abstract"), ":"))
				if len(txt) > len(abstract) {
					abstract = txt
				}
				break
			}
		}
	}
	if len(authors) == 0 && doi == "" && abstract == "" && reportNum == "" {
		return nil
	}

	venue := "NBER Working Paper"
	if strings.Contains(urlLower, "ssrn.com") {
		venue = "SSRN"
	}

	var bullets []string
	bullets = append(bullets, "- **Source**: "+venue)
	if reportNum != "" {
		bullets = append(bullets, "- **Working Paper #**: `"+reportNum+"`")
	}
	if len(authors) > 0 {
		bullets = append(bullets, "- **Authors**: "+strings.Join(authors, ", "))
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if doi != "" {
		bullets = append(bullets, "- **DOI**: `"+doi+"`")
	}
	if pdfURL != "" {
		bullets = append(bullets, "- **PDF**: "+pdfURL)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if abstract != "" {
		blocks = append(blocks, "## Abstract\n\n"+abstract)
	}

	var links []string
	seen := make(map[string]bool)
	wave3ScholarlyAddLink(&links, seen, baseURL, baseURL)
	wave3ScholarlyAddLink(&links, seen, pdfURL, baseURL)
	if doi != "" {
		wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, baseURL)
	}

	rec := map[string]any{
		"source": "ssrn-nber",
		"venue":  venue,
		"title":  title,
		"url":    baseURL,
	}
	if reportNum != "" {
		rec["workingPaperNumber"] = reportNum
	}
	if len(authors) > 0 {
		rec["authors"] = authors
	}
	if pubDate != "" {
		rec["publishedDate"] = pubDate
	}
	if doi != "" {
		rec["doi"] = doi
	}
	if pdfURL != "" {
		rec["pdfUrl"] = pdfURL
	}

	shortDesc := abstract
	shortDesc = wave3ScholarlyTruncateDesc(shortDesc)
	authShort := strings.Join(authors, ", ")
	if len(authors) > 4 {
		authShort = strings.Join(authors[:4], ", ")
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   shortDesc,
		Author:        authShort,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3ScholarlyIntPtr(1),
		Returned:      wave3ScholarlyIntPtr(1),
	}
}
