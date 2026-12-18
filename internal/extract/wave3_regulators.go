package extract

import (
	"bytes"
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
