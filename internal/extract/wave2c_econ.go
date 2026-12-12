package extract

import (
	"encoding/json"
	"strings"
)

const wave2cEconMaxJSONBytes = maxSiteJSONBytes

var wave2cEconDSLV2HTMLModes = map[string]string{
	"fred_html":              "fred",
	"bls_html":               "bls",
	"bea_html":               "bea",
	"census_html":            "census",
	"eia_html":               "eia",
	"usda_fdc_html":          "usda-nass-fdc",
	"college_scorecard_html": "college-scorecard",
	"nces_ipeds_html":        "nces-ipeds",
}

// IsWave2cEconJSONMode reports whether mode is handled by the Category K Economy & Statistics JSON formatter.
func IsWave2cEconJSONMode(mode string) bool {
	switch mode {
	case "bls_json", "census_json", "eia_json", "usda_fdc_json", "usda_nass_json":
		return true
	default:
		return false
	}
}

// FormatWave2cEconJSONMode formats a Category K Economy & Statistics JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2cEconJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := wave2cEconFormatJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2cEconHTMLMode reports whether mode is handled by the Category K Economy & Statistics HTML extractor.
func IsWave2cEconHTMLMode(mode string) bool {
	_, ok := wave2cEconDSLV2HTMLModes[mode]
	return ok
}

// RunWave2cEconHTMLMode executes a Category K HTML fallback extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2cEconHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	adapterID := wave2cEconDSLV2HTMLModes[mode]
	res := wave2cEconRunHTMLResult(mode, rawHTML, baseURL, adapterID)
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

func wave2cEconFormatJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2cEconJSONMode(mode) || len(raw) == 0 || len(raw) > wave2cEconMaxJSONBytes {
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

func wave2cEconRunHTMLResult(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave2cEconDSLV2HTMLModes[mode]
	if !ok || rawHTML == "" || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	return dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, baseURL, nil, extractorID)
}
