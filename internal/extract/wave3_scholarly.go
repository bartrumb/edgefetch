package extract

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"
)

const (
	wave3ScholarlyMaxHTMLBytes = 2 * 1024 * 1024
	wave3ScholarlyMaxJSONBytes = maxSiteJSONBytes
)

// wave3ScholarlyDSLV2HTMLModes maps every Category L Research & Scholarly HTML mode migrated to its adapter's
// `mode: dsl_v2` htmlRoute (DSL v2 batch 43). Keeping the mode names registered allows signed packs and older
// manifests using `uses: legacy/<mode>` to validate and run identically.
var wave3ScholarlyDSLV2HTMLModes = map[string]string{
	"semantic_scholar_html":   "semantic-scholar",
	"unpaywall_html":          "unpaywall",
	"core_ac_html":            "core-ac",
	"orcid_html":              "orcid",
	"ror_html":                "ror",
	"dblp_html":               "dblp",
	"biorxiv_medrxiv_html":    "biorxiv-medrxiv",
	"nasa_ads_html":           "nasa-ads",
	"nih_reporter_html":       "nih-reporter",
	"nsf_awards_html":         "nsf-awards",
	"doe_osti_html":           "doe-osti",
	"research_repo_pack_html": "research-repo-pack",
	"datacite_html":           "datacite",
}

func registerBuiltinHTMLModesWave3Scholarly() {
	RegisterWave3ScholarlyHTMLModes()
}

// RegisterWave3ScholarlyHTMLModes registers all Category L Research & Scholarly legacy HTML mode dispatchers.
func RegisterWave3ScholarlyHTMLModes() {
	registerDSLV2DispatchHTMLModes(wave3ScholarlyDSLV2HTMLModes)
}

// IsWave3ScholarlyHTMLMode reports whether mode is one of the Category L HTML extractors.
func IsWave3ScholarlyHTMLMode(mode string) bool {
	_, ok := wave3ScholarlyDSLV2HTMLModes[mode]
	return ok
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

// Wave3ScholarlyRunHTML executes a Category L HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3ScholarlyRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3ScholarlyDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3ScholarlyMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3ScholarlyMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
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
