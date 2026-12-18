package extract

import (
	"strings"
)

const econMaxJSONBytes = maxSiteJSONBytes

var econDSLV2HTMLModes = map[string]string{
	"fred_html":              "fred",
	"bls_html":               "bls",
	"bea_html":               "bea",
	"census_html":            "census",
	"eia_html":               "eia",
	"usda_fdc_html":          "usda-nass-fdc",
	"college_scorecard_html": "college-scorecard",
	"nces_ipeds_html":        "nces-ipeds",
}

// IsEconJSONMode reports whether mode is handled by the Category K Economy & Statistics JSON formatter.
func IsEconJSONMode(mode string) bool {
	switch mode {
	case "bls_json", "census_json", "eia_json", "usda_fdc_json", "usda_nass_json":
		return true
	default:
		return false
	}
}

// IsEconHTMLMode reports whether mode is handled by the Category K Economy & Statistics HTML extractor.
func IsEconHTMLMode(mode string) bool {
	_, ok := econDSLV2HTMLModes[mode]
	return ok
}

func econFormatJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsEconJSONMode(mode) || len(raw) == 0 || len(raw) > econMaxJSONBytes {
		return nil, false
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	switch mode {
	case "usda_nass_json":
		return formatAdapterDSLV2HostRouteJSON("usda-nass-fdc", "quickstats.nass.usda.gov", []byte(trimmed), origURL)
	case "bls_json":
		return formatAdapterDSLV2CompanionJSON("bls", []byte(trimmed), origURL)
	case "usda_fdc_json":
		return formatAdapterDSLV2HostRouteJSON("usda-nass-fdc", "api.nal.usda.gov", []byte(trimmed), origURL)
	case "eia_json":
		return formatAdapterDSLV2CompanionJSON("eia", []byte(trimmed), origURL)
	case "census_json":
		return formatAdapterDSLV2CompanionJSONParams("census", []byte(trimmed), origURL, params)
	}
	return nil, false
}

func econRunHTMLResult(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := econDSLV2HTMLModes[mode]
	if !ok || rawHTML == "" || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	return dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, baseURL, nil, extractorID)
}
