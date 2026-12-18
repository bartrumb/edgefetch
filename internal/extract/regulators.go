package extract

import (
	"bytes"
)

const (
	regulatorsMaxHTMLBytes = 4 * 1024 * 1024
	regulatorsMaxJSONBytes = maxSiteJSONBytes
)

// regulatorsDSLV2HTMLModes maps every Federal Regulatory Enforcement & Dockets HTML mode migrated to its adapter's
// `mode: dsl_v2` htmlRoute. Keeping the mode names registered allows signed packs and older manifests using `uses:
// legacy/<mode>` to validate and run identically.
var regulatorsDSLV2HTMLModes = map[string]string{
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

func registerBuiltinHTMLModesRegulators() {
	registerDSLV2DispatchHTMLModes(regulatorsDSLV2HTMLModes)
}

// IsRegulatorsJSONMode reports whether mode is one of the federal regulator JSON formatters.
func IsRegulatorsJSONMode(mode string) bool {
	switch mode {
	case "dol_enforcement_json",
		"fcc_uls_json":
		return true
	default:
		return false
	}
}

// FormatRegulatorsJSONDoc formats a federal regulator JSON payload into DeclarativeFormattedDoc.
func FormatRegulatorsJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsRegulatorsJSONMode(mode) || len(raw) == 0 || len(raw) > regulatorsMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	// Both federal regulator JSON modes run pure-data dslV2 specs; keep the legacy mode names compiled in for signed
	// packs and older manifests.
	switch mode {
	case "dol_enforcement_json":
		return formatAdapterDSLV2CompanionJSON("dol-enforcement", trimmed, origURL)
	case "fcc_uls_json":
		return formatAdapterDSLV2CompanionJSON("fcc-uls", trimmed, origURL)
	}
	return nil, false
}
