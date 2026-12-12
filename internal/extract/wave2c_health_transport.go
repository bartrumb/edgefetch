package extract

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

const (
	wave2cHTMaxJSONBytes = maxSiteJSONBytes
)

var (
	wave2cHTRxVIN = newLazyRegexp(`^[A-HJ-NPR-Z0-9]{17}$`)
)

// IsWave2cHealthTransportJSONMode reports whether mode is handled by Group A Health & Transport JSON formatters.
func IsWave2cHealthTransportJSONMode(mode string) bool {
	switch mode {
	case "nppes_npi_json",
		"cms_data_json",
		"dailymed_list_json",
		"rxnorm_json",
		"medlineplus_connect_json",
		"cdc_healthdata_json",
		"fmcsa_safer_json",
		"bts_transtats_json",
		"transitland_json",
		"fueleconomy_json":
		return true
	default:
		return false
	}
}

// IsWave2cHealthTransportTextMode reports whether mode is handled by Group A Health & Transport text/XML formatters.
func IsWave2cHealthTransportTextMode(mode string) bool {
	switch mode {
	case "dailymed_spl_xml",
		"medlineplus_xml":
		return true
	default:
		return false
	}
}

// wave2cHTDSLV2HTMLModes maps every Group A HTML mode migrated to its adapter's `mode: dsl_v2` htmlRoute
// (DSL v2 batches 9 & 41). The names stay valid so packs and older manifests that still say `uses: legacy/<mode>`
// keep loading and produce the adapter route's output.
var wave2cHTDSLV2HTMLModes = map[string]string{
	"nppes_npi_html":     "nppes-npi",
	"cms_data_html":      "cms-data",
	"dailymed_html":      "dailymed",
	"medlineplus_html":   "medlineplus",
	"cdc_wonder_html":    "cdc-wonder-healthdata",
	"hrsa_samhsa_html":   "hrsa-samhsa-locator",
	"fmcsa_safer_html":   "fmcsa-safer",
	"bts_transtats_html": "bts-transtats",
	"transitland_html":   "transitland-gtfs",
	"auto_dealer_html":   "auto-dealer-inventory",
}

// IsWave2cHealthTransportHTMLMode reports whether mode is handled by Group A Health & Transport HTML extractors.
func IsWave2cHealthTransportHTMLMode(mode string) bool {
	_, ok := wave2cHTDSLV2HTMLModes[mode]
	return ok
}

// FormatWave2cHealthTransportJSONDoc formats a Group A Health & Transport JSON payload into a DeclarativeFormattedDoc.
func FormatWave2cHealthTransportJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2cHealthTransportJSONMode(mode) || len(raw) == 0 || len(raw) > wave2cHTMaxJSONBytes {
		return nil, false
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	switch mode {
	case "dailymed_list_json":
		return formatAdapterDSLV2CompanionJSON("dailymed", []byte(trimmed), origURL)
	case "medlineplus_connect_json":
		return formatAdapterDSLV2HostRouteJSON("medlineplus", "connect.medlineplus.gov", []byte(trimmed), origURL)
	case "cms_data_json":
		return formatAdapterDSLV2CompanionJSON("cms-data", []byte(trimmed), origURL)
	case "transitland_json":
		return formatAdapterDSLV2CompanionJSON("transitland-gtfs", []byte(trimmed), origURL)
	case "fmcsa_safer_json":
		return formatAdapterDSLV2CompanionJSON("fmcsa-safer", []byte(trimmed), origURL)
	case "nppes_npi_json":
		return formatAdapterDSLV2CompanionJSON("nppes-npi", []byte(trimmed), origURL)
	case "rxnorm_json":
		return formatAdapterDSLV2CompanionJSON("rxnorm-rxnav", []byte(trimmed), origURL)
	case "fueleconomy_json":
		return formatAdapterDSLV2CompanionJSON("epa-fueleconomy", []byte(trimmed), origURL)
	case "cdc_healthdata_json":
		return formatAdapterDSLV2CompanionJSON("cdc-wonder-healthdata", []byte(trimmed), origURL)
	case "bts_transtats_json":
		return formatAdapterDSLV2CompanionJSON("bts-transtats", []byte(trimmed), origURL)
	default:
		return nil, false
	}
}

// FormatWave2cHealthTransportJSONMode formats a Group A JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2cHealthTransportJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2cHealthTransportJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave2cHealthTransportTextDoc formats a Group A Health & Transport XML/text twin payload into a DeclarativeFormattedDoc.
func FormatWave2cHealthTransportTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2cHealthTransportTextMode(mode) || len(rawBody) == 0 || len(rawBody) > wave2cHTMaxJSONBytes {
		return nil, false
	}
	if mode == "medlineplus_xml" {
		return formatAdapterDSLV2XMLRoute("medlineplus", []byte(rawBody), origURL)
	}
	if mode == "dailymed_spl_xml" {
		return formatAdapterDSLV2XMLRouteParams("dailymed", []byte(rawBody), origURL, params)
	}
	return nil, false
}

// RunWave2cHealthTransportHTMLMode executes a Group A HTML fallback extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2cHealthTransportHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := wave2cHealthTransportRunHTMLResult(mode, rawHTML, baseURL, wave2cHTDSLV2HTMLModes[mode])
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

func wave2cHealthTransportRunHTMLResult(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave2cHTDSLV2HTMLModes[mode]
	if !ok || rawHTML == "" || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	return dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, baseURL, nil, extractorID)
}

func wave2cHTParseFloat(v any) (float64, bool) {
	if f, ok := jsonValueToFloat(v); ok {
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, true
		}
		return 0, false
	}
	s := strings.TrimSpace(jsonScalarToString(v))
	if s == "" {
		return 0, false
	}
	s = strings.ReplaceAll(s, ",", "")
	s = strings.TrimPrefix(s, "$")
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func wave2cHTValidateVIN(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if wave2cHTRxVIN.MatchString(s) {
		return s
	}
	return ""
}

func wave2cHTValidateYear(v any) (int, bool) {
	f, ok := wave2cHTParseFloat(v)
	if !ok {
		return 0, false
	}
	yr := int(math.Round(f))
	if yr < 1950 || yr > 2030 {
		return 0, false
	}
	return yr, true
}
