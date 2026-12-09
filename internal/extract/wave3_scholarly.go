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
	// DSL v2 batches 33-34: all remaining scholarly JSON twin modes run their adapters' shared pure-data dslV2
	// specs; keep the legacy mode names compiled in so signed packs and older manifests keep validating.
	switch mode {
	case "semantic_scholar_json":
		return formatAdapterDSLV2CompanionJSON("semantic-scholar", trimmed, origURL)
	case "unpaywall_json":
		return formatAdapterDSLV2CompanionJSON("unpaywall", trimmed, origURL)
	case "core_ac_json":
		return formatAdapterDSLV2CompanionJSON("core-ac", trimmed, origURL)
	case "nasa_ads_json":
		return formatAdapterDSLV2CompanionJSON("nasa-ads", trimmed, origURL)
	case "ror_json":
		return formatAdapterDSLV2CompanionJSON("ror", trimmed, origURL)
	case "nih_reporter_json":
		return formatAdapterDSLV2CompanionJSON("nih-reporter", trimmed, origURL)
	case "doe_osti_json":
		return formatAdapterDSLV2CompanionJSON("doe-osti", trimmed, origURL)
	}
	return nil, false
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
