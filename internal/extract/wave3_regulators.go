package extract

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"
)

const (
	wave3K1MaxHTMLBytes = 4 * 1024 * 1024
	wave3K1MaxJSONBytes = maxSiteJSONBytes
)

// wave3RegulatorsDSLV2HTMLModes maps every Category K Part 1 Federal Regulatory Enforcement & Dockets HTML mode
// migrated to its adapter's `mode: dsl_v2` htmlRoute (DSL v2 batch 44). Keeping the mode names registered allows
// signed packs and older manifests using `uses: legacy/<mode>` to validate and run identically.
var wave3RegulatorsDSLV2HTMLModes = map[string]string{
	"dol_enforcement_html":      "dol-enforcement",
	"osha_establishment_html":   "osha-establishment",
	"nlrb_cases_html":           "nlrb-cases",
	"eeoc_litigation_html":      "eeoc-litigation",
	"ftc_cases_html":            "ftc-cases",
	"fcc_ecfs_html":             "fcc-ecfs",
	"fcc_uls_html":              "fcc-uls",
	"ferc_nrc_dockets_html":     "ferc-nrc-dockets",
	"financial_regulators_html": "financial-regulators-enforcement",
	"oversight_gov_html":        "oversight-gov",
}

func registerBuiltinHTMLModesWave3Regulators() {
	registerDSLV2DispatchHTMLModes(wave3RegulatorsDSLV2HTMLModes)
}

// IsWave3RegulatorsHTMLMode reports whether mode is one of the 10 Category K Part 1 HTML extractors (#279-#288).
func IsWave3RegulatorsHTMLMode(mode string) bool {
	_, ok := wave3RegulatorsDSLV2HTMLModes[mode]
	return ok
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
	// DSL v2 batches 33-34: both Category K Part 1 JSON modes run pure-data dslV2 specs; keep the legacy mode
	// names compiled in for signed packs and older manifests.
	switch mode {
	case "dol_enforcement_json":
		return formatAdapterDSLV2CompanionJSON("dol-enforcement", trimmed, origURL)
	case "fcc_uls_json":
		return formatAdapterDSLV2CompanionJSON("fcc-uls", trimmed, origURL)
	}
	return nil, false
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
	adapterID, ok := wave3RegulatorsDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3K1MaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3K1MaxHTMLBytes)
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
