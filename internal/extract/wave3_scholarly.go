package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	wave3ScholarlyRxDOI   = newLazyRegexp(`^10\.\d{4,9}/\S+$`)
	wave3ScholarlyRxORCID = newLazyRegexp(`^0000-\d{4}-\d{4}-\d{3}[\dX]$`)
	wave3ScholarlyRxROR   = newLazyRegexp(`^0[a-z0-9]{6}\d{2}$`)
)

var wave3ScholarlyTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"406", "401", "403", "429", "forbidden", "under heavy load",
	},
	ExtraGenericTitles: []string{
		"search", "orcid", "report > reporter", "report \u203a reporter",
		"award details - nsf award search", "nsf award search",
		"semantic scholar", "datacite commons", "core", "ror", "ssrn",
	},
}

var wave3ScholarlyNegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectPageNotFound: true,
		RejectError1:       true,
		RejectErrorAspx:    true,
		RejectLoginPaths:   true,
	},
	Title:                 wave3ScholarlyTitleOpts,
	CheckOGURL404:         true,
	SPAShellMaxBytes:      0,
	UseRootDivRegex:       true,
	IncludeMainContentDiv: true,
	CheckAppRootPrefix:    true,
	FullScanRichBodyMaxB:  -1,
	ExtraRichBodyMarkers:  []string{`name="citation_title"`, `name='citation_title'`},
	HardBodyMarkers: []string{
		"just a moment...", "anubis_version", "anubis_challenge",
		"making sure you're not a bot!", "vercel security checkpoint",
		"we're verifying your browser", "error from cloudfront",
		"the request could not be satisfied", "the requested url was rejected",
		"your support id is", "var dd=", "var dd =", "dd={'rt'",
		"geo.captcha-delivery.com", "captcha-delivery.com",
		"please enable js and disable any ad blocker",
		"this website is under heavy load (queue full)",
		"scheduled maintenance", "down for maintenance", "temporarily unavailable",
	},
	CustomCheck: func(_, rawHTML, probeLower, _, _ string, hasRealBody bool) bool {
		if len(rawHTML) < 16384 && !hasRealBody &&
			(strings.Contains(probeLower, "x-amzn-waf") || strings.Contains(probeLower, "awswaf")) {
			return true
		}
		return false
	},
}

var wave3ScholarlyJSONErrOpts = waveJSONErrorOpts{
	CheckStatusFailWords: true,
	CheckMessageMaxKeys:  4,
	CustomCheck: func(obj map[string]any) bool {
		for _, k := range []string{"error", "errors", "error_message", "errorMessage", "errorCode", "error-code", "error_description", "developer-message", "fault"} {
			if v, ok := obj[k]; ok && v != nil {
				if f, okF := jsonValueToFloat(v); okF && f != 0 {
					return true
				}
			}
		}
		return false
	},
}

var wave3ScholarlyFinalizeOpts = waveFinalizeOpts{MaxRecords: wave3ScholarlyMaxRecords}

func wave3ScholarlyExtractGrantAwardHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	titleSel := "h1.project-title, h1"
	descSel := ".abstract-text, #abstract, main p"
	source := "nih-reporter"
	if mode == "nsf_awards_html" {
		titleSel = "h1.award-title, h1"
		descSel = ".award-abstract, #abstract, main p"
		source = "nsf-awards"
	}
	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	title := ""
	if doc != nil {
		title = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(titleSel)), 260)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave3ScholarlyTitleOpts) || waveCommonIsGenericTitle(title, &wave3ScholarlyTitleOpts) {
		return nil
	}
	desc := ""
	if doc != nil {
		desc = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(descSel)), 2000)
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
		Records:     []map[string]any{{"source": source, "title": title, "url": baseURL}},
		Total:       wave3ScholarlyIntPtr(1),
		Returned:    wave3ScholarlyIntPtr(1),
	}
}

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
		"datacite_html":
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
		"orcid_json", // runs the orcid adapter's dslV2 route (DSL v2 batch 17)
		"ror_json",
		"nasa_ads_json",
		"nih_reporter_json",
		"nsf_awards_json", // runs the nsf-awards adapter's dslV2 route (PRIMITIVES-RFC P3)
		"doe_osti_json",
		"research_repo_pack_json": // runs the research-repo-pack adapter's shared dslV2 spec (DSL v2 batch 20)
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
	case "dblp_html", "dblp_xml":
		return "dblp"
	case "biorxiv_medrxiv_html":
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
	case "datacite_html":
		return "datacite"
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
	if waveCommonHasNegativeShell(mode, rawHTML, probeLower, urlLower, &wave3ScholarlyNegShellOpts) {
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
	case "nih_reporter_html", "nsf_awards_html":
		res = wave3ScholarlyExtractGrantAwardHTML(mode, rawHTML, baseURL, extractorID)
	case "doe_osti_html":
		res = wave3ScholarlyExtractAcademicMetaHTML(rawHTML, baseURL, extractorID, "doe-osti")
	case "research_repo_pack_html":
		res = wave3ScholarlyExtractRepoPackHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	case "datacite_html":
		res = wave3ScholarlyExtractDataCiteHTML(rawHTML, baseURL, extractorID)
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
	if mode == "nsf_awards_json" {
		// Migrated to the nsf-awards adapter's dslV2 spec (PRIMITIVES-RFC P3). The mode name stays so packs and
		// manifests that still say `uses: legacy/nsf_awards_json` (the frozen pack baseline) validate.
		return formatAdapterDSLV2CompanionJSON("nsf-awards", trimmed, origURL)
	}
	if mode == "orcid_json" {
		// Migrated to the orcid adapter's dslV2 spec (DSL v2 batch 17); the mode name stays for packs and manifests
		// that still say `uses: legacy/orcid_json`.
		return formatAdapterDSLV2CompanionJSON("orcid", trimmed, origURL)
	}
	if mode == "research_repo_pack_json" {
		// Migrated to the research-repo-pack adapter's shared dslV2 spec (DSL v2 batch 20); the mode name stays for
		// packs and manifests that still say `uses: legacy/research_repo_pack_json`.
		return formatAdapterDSLV2CompanionJSON("research-repo-pack", trimmed, origURL)
	}
	// DSL v2 batch 33: these four scholarly twin modes run their adapters' shared pure-data dslV2 specs; keep the
	// legacy mode names compiled in so signed packs and older manifests keep validating.
	switch mode {
	case "semantic_scholar_json":
		return formatAdapterDSLV2CompanionJSON("semantic-scholar", trimmed, origURL)
	case "unpaywall_json":
		return formatAdapterDSLV2CompanionJSON("unpaywall", trimmed, origURL)
	case "core_ac_json":
		return formatAdapterDSLV2CompanionJSON("core-ac", trimmed, origURL)
	case "nasa_ads_json":
		return formatAdapterDSLV2CompanionJSON("nasa-ads", trimmed, origURL)
	}
	parsed, ok := decodeJSONWithNumbers(trimmed)
	if !ok || parsed == nil {
		return nil, false
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "ror_json":
		doc, handled = wave3ScholarlyFormatRORJSON(parsed, origURL)
	case "nih_reporter_json":
		doc, handled = wave3ScholarlyFormatNIHReporterJSON(parsed, origURL)
	case "doe_osti_json":
		doc, handled = wave3ScholarlyFormatDOEOSTIJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, wave3ScholarlyFinalizeOpts), true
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
	if mode == "dblp_xml" {
		// Migrated to the dblp adapter's record-XML dslV2 route (PRIMITIVES-RFC P12 XML tree). The mode name stays so
		// packs and manifests that still say `uses: legacy/dblp_xml` validate.
		return formatAdapterDSLV2XMLRoute("dblp", []byte(rawBody), origURL)
	}
	return nil, false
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
	default:
		return false
	}
}

func wave3ScholarlyIntPtr(n int) *int    { return &n }
func wave3ScholarlyBoolPtr(b bool) *bool { return &b }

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
	if yyyy, mm, dd, ok := waveCommonParseYMDSlashDate(s, 0, false); ok {
		mo, _ := strconv.Atoi(mm)
		da, _ := strconv.Atoi(dd)
		if mo >= 1 && mo <= 12 && da >= 1 && da <= 31 {
			return fmt.Sprintf("%s-%02d-%02d", yyyy, mo, da)
		}
	}
	if mm, dd, yyyy, _, ok := waveCommonParseUSSlashDate(s, false); ok {
		mo, _ := strconv.Atoi(mm)
		da, _ := strconv.Atoi(dd)
		if mo >= 1 && mo <= 12 && da >= 1 && da <= 31 {
			return fmt.Sprintf("%s-%02d-%02d", yyyy, mo, da)
		}
	}
	isDig := func(b byte) bool { return b >= '0' && b <= '9' }
	if len(s) >= 4 && isDig(s[0]) && isDig(s[1]) && isDig(s[2]) && isDig(s[3]) {
		if len(s) >= 10 && s[4] == '-' && isDig(s[5]) && isDig(s[6]) && s[7] == '-' && isDig(s[8]) && isDig(s[9]) {
			return s[:10]
		}
		if len(s) >= 7 && s[4] == '-' && isDig(s[5]) && isDig(s[6]) {
			return s[:7]
		}
		return s[:4]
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
	if !ok || waveCommonIsJSONError(m, &wave3ScholarlyJSONErrOpts) {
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

// ── #309 NIH RePORTER JSON ──────────────────────────────────────────────────────────────────────

func wave3ScholarlyFormatNIHReporterJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(m, &wave3ScholarlyJSONErrOpts) {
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

// ── #311 DOE OSTI JSON ──────────────────────────────────────────────────────────────────────────

func wave3ScholarlyFormatDOEOSTIJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var items []any
	switch pv := parsed.(type) {
	case []any:
		items = pv
	case map[string]any:
		if waveCommonIsJSONError(pv, &wave3ScholarlyJSONErrOpts) {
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

// ── HTML Extractors (#301-#313) ─────────────────────────────────────────────────────────────────

func wave3ScholarlyExtractAcademicMetaHTML(rawHTML, baseURL, extractorID, sourceName string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3ScholarlyMaxHTMLBytes)
	title := wave3ScholarlyFirstNonEmpty(
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "citation_title"), 280),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 280),
	)
	if title == "" && doc != nil {
		title = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h1")), 280)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(extractTitleLinearQuick(rawHTML), 280)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave3ScholarlyTitleOpts) || waveCommonIsGenericTitle(title, &wave3ScholarlyTitleOpts) {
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
			if txt := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(sel)), 3500); len(txt) >= 30 {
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
		SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h1")), 240),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 240),
		SanitizeSchemaPlainField(extractTitleLinearQuick(rawHTML), 240),
	)
	if title == "" || waveCommonIsNegativeTitle(title, &wave3ScholarlyTitleOpts) {
		return nil
	}
	desc := SanitizeSchemaPlainField(wave3ScholarlyFirstNonEmpty(
		extractMetaContentDeclHTML(rawHTML, "og:description"),
		extractMetaContentDeclHTML(rawHTML, "description"),
	), 600)
	var paras []string
	for _, p := range doc.Select("main p, article p, p", 8) {
		txt := SanitizeSchemaPlainField(waveCommonCleanText(p.Text()), 600)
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
		title = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h1")), 180)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 180)
	}
	if title == "" || strings.EqualFold(title, "ORCID") || waveCommonIsNegativeTitle(title, &wave3ScholarlyTitleOpts) || waveCommonIsGenericTitle(title, &wave3ScholarlyTitleOpts) {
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
		if bio := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(".biography, #biography")), 1500); bio != "" {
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
		title = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h1")), 220)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 220)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave3ScholarlyTitleOpts) || waveCommonIsGenericTitle(title, &wave3ScholarlyTitleOpts) {
		return nil
	}
	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 600)
	if desc == "" && doc != nil {
		desc = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("main p, p")), 600)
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
		SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("#headline h1, h1")), 260),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 260),
	)
	if title == "" || waveCommonIsNegativeTitle(title, &wave3ScholarlyTitleOpts) || waveCommonIsGenericTitle(title, &wave3ScholarlyTitleOpts) {
		return nil
	}

	var recs []map[string]any
	var itemBullets []string
	var links []string
	seen := make(map[string]bool)
	wave3ScholarlyAddLink(&links, seen, baseURL, baseURL)

	for _, el := range doc.Select("li.entry cite.data, cite.data", 25) {
		txt := SanitizeSchemaPlainField(waveCommonCleanText(el.Text()), 400)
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
		title = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("h1")), 280)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave3ScholarlyTitleOpts) || waveCommonIsGenericTitle(title, &wave3ScholarlyTitleOpts) {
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
						if s := waveCommonCleanText(wave3ScholarlyStringVal(item)); s != "" {
							parts = append(parts, s)
						}
					}
					rawDesc = strings.Join(parts, "\n\n")
				}
			}
			if rawDesc != "" {
				desc = wave3ScholarlyPlain(waveCommonCleanText(rawDesc), 3500)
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
			if txt := SanitizeSchemaPlainField(waveCommonCleanText(doc.Text(sel)), 3500); len(txt) >= 25 {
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
	if pm := waveCommonExtractNextDataObj(rawHTML); pm != nil {
		{
			{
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
