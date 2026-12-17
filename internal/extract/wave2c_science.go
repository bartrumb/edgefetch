package extract

import (
	"encoding/json"
	"strings"
)

const (
	wave2cScienceMaxJSONBytes = maxSiteJSONBytes
)

// IsWave2cScienceJSONMode reports whether mode is handled by the Group B Science, Weather & Places JSON formatter.
func IsWave2cScienceJSONMode(mode string) bool {
	switch mode {
	case "weather_gov_json",
		"noaa_ncei_cdo_json",
		"noaa_tides_json",
		"usgs_water_json",
		"nasa_apis_json",
		"epa_envirofacts_json",
		"airnow_json",
		"fema_openfema_json",
		"nps_json",
		"ridb_json",
		"usfs_blm_trails_json",
		"openstreetmap_json":
		return true
	default:
		return false
	}
}

// FormatWave2cScienceJSONDoc formats a Group B JSON/GeoJSON payload into a DeclarativeFormattedDoc.
func FormatWave2cScienceJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2cScienceJSONMode(mode) || len(raw) == 0 || len(raw) > wave2cScienceMaxJSONBytes {
		return nil, false
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	switch mode {
	case "noaa_ncei_cdo_json":
		return formatAdapterDSLV2CompanionJSON("noaa-ncei-cdo", []byte(trimmed), origURL)
	case "airnow_json":
		return formatAdapterDSLV2CompanionJSON("airnow", []byte(trimmed), origURL)
	case "usgs_water_json":
		if doc, ok := formatAdapterDSLV2HostRouteJSON("usgs-water", "api.waterdata.usgs.gov", []byte(trimmed), origURL); ok {
			return doc, true
		}
		return formatAdapterDSLV2HostRouteJSON("usgs-water", "waterservices.usgs.gov", []byte(trimmed), origURL)
	case "noaa_tides_json":
		return formatAdapterDSLV2CompanionJSON("noaa-tides-currents", []byte(trimmed), origURL)
	case "nps_json":
		return formatAdapterDSLV2CompanionJSON("nps", []byte(trimmed), origURL)
	case "nasa_apis_json":
		return formatAdapterDSLV2CompanionJSON("nasa-apis", []byte(trimmed), origURL)
	case "epa_envirofacts_json":
		return formatAdapterDSLV2CompanionJSON("epa-envirofacts-echo", []byte(trimmed), origURL)
	case "fema_openfema_json":
		return formatAdapterDSLV2CompanionJSON("fema-openfema", []byte(trimmed), origURL)
	case "ridb_json":
		return formatAdapterDSLV2CompanionJSON("recreation-gov-ridb", []byte(trimmed), origURL)
	case "usfs_blm_trails_json":
		return formatAdapterDSLV2CompanionJSON("usfs-blm-trails", []byte(trimmed), origURL)
	case "weather_gov_json":
		return formatAdapterDSLV2CompanionJSON("weather-gov", []byte(trimmed), origURL)
	case "openstreetmap_json":
		return formatAdapterDSLV2CompanionJSON("openstreetmap", []byte(trimmed), origURL)
	default:
		return nil, false
	}
}

// FormatWave2cScienceJSONMode formats a Group B JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2cScienceJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2cScienceJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2cScienceTextMode reports whether mode is handled by the Group B text formatter (e.g. usgs_water_rdb).
func IsWave2cScienceTextMode(mode string) bool {
	return mode == "usgs_water_rdb"
}

// FormatWave2cScienceTextDoc formats a Group B text payload (usgs_water_rdb) into a DeclarativeFormattedDoc.
func FormatWave2cScienceTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if mode != "usgs_water_rdb" || len(rawBody) == 0 || len(rawBody) > wave2cScienceMaxJSONBytes {
		return nil, false
	}
	return formatAdapterDSLV2DelimitedRouteParams("usgs-water", rawBody, origURL, params)
}

// wave2cScienceDSLV2HTMLModes maps every Group B HTML mode migrated to its adapter's `mode: dsl_v2`
// htmlRoute (DSL v2 batches 9 & 41). The names stay valid so packs and older manifests that still say
// `uses: legacy/<mode>` keep loading and produce the adapter route's output.
var wave2cScienceDSLV2HTMLModes = map[string]string{
	"weather_gov_html":    "weather-gov",
	"noaa_ncei_html":      "noaa-ncei-cdo",
	"noaa_tides_html":     "noaa-tides-currents",
	"epa_echo_html":       "epa-envirofacts-echo",
	"airnow_html":         "airnow",
	"nps_html":            "nps",
	"recreation_gov_html": "recreation-gov-ridb",
	"openstreetmap_html":  "openstreetmap",
}

// IsWave2cScienceHTMLMode reports whether mode is handled by the Group B HTML fallback extractor.
func IsWave2cScienceHTMLMode(mode string) bool {
	_, ok := wave2cScienceDSLV2HTMLModes[mode]
	return ok
}

// RunWave2cScienceHTMLMode executes a Group B HTML fallback extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2cScienceHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := wave2cScienceRunHTMLResult(mode, rawHTML, baseURL, wave2cScienceDSLV2HTMLModes[mode])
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

func wave2cScienceRunHTMLResult(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave2cScienceDSLV2HTMLModes[mode]
	if !ok || rawHTML == "" || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	return dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, baseURL, nil, extractorID)
}
