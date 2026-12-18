package extract

import (
	"strings"
)

const (
	healthTransportMaxJSONBytes = maxSiteJSONBytes
)

// IsHealthTransportJSONMode reports whether mode is handled by Group A Health & Transport JSON formatters.
func IsHealthTransportJSONMode(mode string) bool {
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

// IsHealthTransportTextMode reports whether mode is handled by Group A Health & Transport text/XML formatters.
func IsHealthTransportTextMode(mode string) bool {
	switch mode {
	case "dailymed_spl_xml",
		"medlineplus_xml":
		return true
	default:
		return false
	}
}

// healthTransportDSLV2HTMLModes maps every Group A HTML mode migrated to its adapter's `mode: dsl_v2` htmlRoute
// (DSL v2 batches 9 & 41). The names stay valid so packs and older manifests that still say `uses: legacy/<mode>`
// keep loading and produce the adapter route's output.
var healthTransportDSLV2HTMLModes = map[string]string{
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

// IsHealthTransportHTMLMode reports whether mode is handled by Group A Health & Transport HTML extractors.
func IsHealthTransportHTMLMode(mode string) bool {
	_, ok := healthTransportDSLV2HTMLModes[mode]
	return ok
}

// FormatHealthTransportJSONDoc formats a Group A Health & Transport JSON payload into a DeclarativeFormattedDoc.
func FormatHealthTransportJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsHealthTransportJSONMode(mode) || len(raw) == 0 || len(raw) > healthTransportMaxJSONBytes {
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

// FormatHealthTransportTextDoc formats a Group A Health & Transport XML/text twin payload into a DeclarativeFormattedDoc.
func FormatHealthTransportTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsHealthTransportTextMode(mode) || len(rawBody) == 0 || len(rawBody) > healthTransportMaxJSONBytes {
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

func healthTransportRunHTMLResult(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := healthTransportDSLV2HTMLModes[mode]
	if !ok || rawHTML == "" || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	return dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, baseURL, nil, extractorID)
}
