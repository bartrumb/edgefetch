package extract

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	wave2cScienceMaxRecords   = 25
	wave2cScienceMaxJSONBytes = 4 * 1024 * 1024
	wave2cScienceMaxHTMLBytes = 512 * 1024
)

var (
	wave2cScienceNegShellOpts = waveNegativeShellOpts{
		Title: waveNegativeTitleOpts{
			DisallowTrailingErrorSep: true,
			ExtraNotFoundWordTokens:  []string{"missing key", "invalid key", "invalid api key"},
			ExtraMaintSubstrings:     []string{"all query workers are busy"},
		},
		HardBodyMarkers:  []string{"the request could not be satisfied", "all query workers are busy", "invalid api key"},
		SPAShellMaxBytes: 8192,
		CustomCheck: func(_, rawHTML, probeLower, _, _ string, hasRealBody bool) bool {
			return len(rawHTML) < 8192 && !hasRealBody && strings.Contains(probeLower, `id="recapp"`) && !strings.Contains(probeLower, `id="rec-sr-content"`)
		},
	}
	wave2cScienceFinalizeOpts = waveFinalizeOpts{SanitizeScrapedMD: true, PublishedMeta: true}
	wave2cScienceRxRDBSpec    = newLazyRegexp(`^[0-9]+[sdnf](?:\s+[0-9]+[sdnf])*$`)
	wave2cScienceRxLatLonPair = newLazyRegexp(`lat\s*:\s*(-?\d+(?:\.\d+)?)\s*,\s*long?\s*:\s*(-?\d+(?:\.\d+)?)`)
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
	if !IsWave2cScienceJSONMode(mode) {
		return nil, false
	}
	if len(raw) == 0 || len(raw) > wave2cScienceMaxJSONBytes {
		return nil, false
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	// Migrated to the adapters' dslV2 routes (DSL v2 batch 2). The mode names stay so packs and manifests that still
	// say `uses: legacy/<mode>` (the frozen pack baseline) keep validating.
	switch mode {
	case "noaa_ncei_cdo_json":
		return formatAdapterDSLV2CompanionJSON("noaa-ncei-cdo", []byte(trimmed), origURL)
	case "airnow_json":
		return formatAdapterDSLV2CompanionJSON("airnow", []byte(trimmed), origURL)
	case "usgs_water_json":
		// DSL v2 batch 25: both NWIS WaterML JSON and OGC API GeoJSON/collections run on usgs-water's dslV2 routes.
		if doc, ok := formatAdapterDSLV2HostRouteJSON("usgs-water", "api.waterdata.usgs.gov", []byte(trimmed), origURL); ok {
			return doc, true
		}
		return formatAdapterDSLV2HostRouteJSON("usgs-water", "waterservices.usgs.gov", []byte(trimmed), origURL)
	case "noaa_tides_json":
		// DSL v2 batch 30: research-health/noaa-tides-currents is 100% pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSON("noaa-tides-currents", []byte(trimmed), origURL)
	case "nps_json":
		// DSL v2 batch 30: public-records/nps is 100% pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSON("nps", []byte(trimmed), origURL)
	case "nasa_apis_json":
		// DSL v2 batch 31: research-health/nasa-apis is 100% pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSON("nasa-apis", []byte(trimmed), origURL)
	case "epa_envirofacts_json":
		// DSL v2 batch 31: research-health/epa-envirofacts-echo is 100% pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSON("epa-envirofacts-echo", []byte(trimmed), origURL)
	case "fema_openfema_json":
		// DSL v2 batch 31: public-records/fema-openfema is 100% pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSON("fema-openfema", []byte(trimmed), origURL)
	case "ridb_json":
		// DSL v2 batch 31: public-records/recreation-gov-ridb twin routes are pure-data dslV2; the kept legacy mode name dispatches to them.
		return formatAdapterDSLV2CompanionJSON("recreation-gov-ridb", []byte(trimmed), origURL)
	case "usfs_blm_trails_json":
		// DSL v2 batch 31: public-records/usfs-blm-trails is 100% pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSON("usfs-blm-trails", []byte(trimmed), origURL)
	}
	parsed, ok := decodeJSONWithNumbers([]byte(trimmed))
	if !ok || parsed == nil {
		return nil, false
	}
	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "weather_gov_json":
		doc, handled = wave2cScienceFormatWeatherGovJSON(parsed, origURL)
	case "openstreetmap_json":
		doc, handled = wave2cScienceFormatOpenStreetMapJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, wave2cScienceFinalizeOpts), true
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
	if mode != "usgs_water_rdb" {
		return nil, false
	}
	if len(rawBody) == 0 || len(rawBody) > wave2cScienceMaxJSONBytes {
		return nil, false
	}
	doc, ok := wave2cScienceFormatUsgsWaterRDB(rawBody, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, wave2cScienceFinalizeOpts), true
}

// wave2cScienceDSLV2HTMLModes maps the generic portal HTML modes migrated to their adapter's `mode: dsl_v2`
// htmlRoute (DSL v2 batch 9). The names stay valid so packs and older manifests that still say
// `uses: legacy/<mode>` keep loading and produce the adapter route's output.
var wave2cScienceDSLV2HTMLModes = map[string]string{
	"noaa_ncei_html":     "noaa-ncei-cdo",
	"noaa_tides_html":    "noaa-tides-currents",
	"epa_echo_html":      "epa-envirofacts-echo",
	"airnow_html":        "airnow",
	"nps_html":           "nps",
	"openstreetmap_html": "openstreetmap",
}

// IsWave2cScienceHTMLMode reports whether mode is handled by the Group B HTML fallback extractor.
func IsWave2cScienceHTMLMode(mode string) bool {
	switch mode {
	case "weather_gov_html",
		"noaa_ncei_html",
		"noaa_tides_html",
		"epa_echo_html",
		"airnow_html",
		"nps_html",
		"recreation_gov_html",
		"openstreetmap_html":
		return true
	default:
		return false
	}
}

// RunWave2cScienceHTMLMode executes a Group B HTML fallback extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2cScienceHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := wave2cScienceRunHTMLResult(mode, rawHTML, baseURL, wave2cScienceDefaultExtractorIDForHTMLMode(mode))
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

func wave2cScienceDefaultExtractorIDForHTMLMode(mode string) string {
	switch mode {
	case "weather_gov_html":
		return "weather-gov"
	case "noaa_ncei_html":
		return "noaa-ncei-cdo"
	case "noaa_tides_html":
		return "noaa-tides-currents"
	case "epa_echo_html":
		return "epa-envirofacts-echo"
	case "airnow_html":
		return "airnow"
	case "nps_html":
		return "nps"
	case "recreation_gov_html":
		return "recreation-gov-ridb"
	case "openstreetmap_html":
		return "openstreetmap"
	default:
		return ""
	}
}

func wave2cScienceRunHTMLResult(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2cScienceHTMLMode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if adapterID, ok := wave2cScienceDSLV2HTMLModes[mode]; ok {
		return dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, baseURL, nil, extractorID)
	}
	if waveCommonHasNegativeShell("", rawHTML, "", baseURL, &wave2cScienceNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2cScienceDefaultExtractorIDForHTMLMode(mode)
	}
	switch mode {
	case "weather_gov_html":
		return wave2cScienceExtractWeatherGovHTML(rawHTML, baseURL, extractorID)
	case "recreation_gov_html":
		return wave2cScienceExtractRecreationGovHTML(rawHTML, baseURL, extractorID)
	default:
		return nil
	}
}

// ── Shared Helpers ────────────────────────────────────────────────────────────────────────────────

func wave2cScienceIntPtr(n int) *int {
	v := n
	return &v
}

func wave2cScienceBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2cSciencePlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2cScienceFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func wave2cScienceParseFloat(v any) (float64, bool) {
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
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func wave2cScienceValidateCoords(latV, lonV any) (float64, float64, bool) {
	lat, okLat := wave2cScienceParseFloat(latV)
	lon, okLon := wave2cScienceParseFloat(lonV)
	if !okLat || !okLon {
		return 0, 0, false
	}
	if lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return 0, 0, false
	}
	return lat, lon, true
}

func wave2cScienceFormatCoord(v float64) string {
	return strconv.FormatFloat(v, 'f', 4, 64)
}

func wave2cScienceNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if _, ok := waveCommonMatchISODatePrefix(s, true); ok {
		if _, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return s
		}
		return ""
	}
	if mm, dd, yyyy, _, ok := waveCommonParseUSSlashDate(s, false); ok {
		mo, _ := strconv.Atoi(mm)
		dy, _ := strconv.Atoi(dd)
		yr, _ := strconv.Atoi(yyyy)
		if yr >= 1700 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
	}
	return ""
}

func wave2cScienceIsGenericError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	for _, k := range []string{"error", "errors", "error_message", "errorMessage", "errorCode", "WebServiceError"} {
		if v, exists := obj[k]; exists && v != nil {
			switch tv := v.(type) {
			case string:
				if strings.TrimSpace(tv) != "" {
					return true
				}
			case []any:
				if len(tv) > 0 {
					return true
				}
			case map[string]any:
				if len(tv) > 0 {
					return true
				}
			case bool:
				if tv {
					return true
				}
			}
		}
	}
	for _, k := range []string{"error_code", "statusCode", "code"} {
		if ec, ok := wave2cScienceParseFloat(obj[k]); ok && ec >= 400 {
			return true
		}
	}
	if st, ok := wave2cScienceParseFloat(obj["status"]); ok && st >= 400 {
		return true
	}
	return false
}

func wave2cScienceAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

// ── #102 weather.gov JSON Formatter ───────────────────────────────────────────────────────────────

func wave2cScienceFormatWeatherGovJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}
	// NWS ProblemDetail guard (e.g. type: https://api.weather.gov/problems/..., status >= 400)
	if t := strings.ToLower(wave2cSciencePlain(obj["type"], 200)); strings.Contains(t, "/problems/") {
		return nil, false
	}
	if _, hasCorr := obj["correlationId"]; hasCorr {
		if _, hasProps := obj["properties"]; !hasProps {
			return nil, false
		}
	}

	// 1. GeoJSON FeatureCollection (/alerts/active, /alerts)
	if features, hasFeat := obj["features"].([]any); hasFeat {
		featTitle := wave2cSciencePlain(obj["title"], 200)
		updated := wave2cScienceNormalizeDate(jsonScalarToString(obj["updated"]))
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, item := range features {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			fm, okFM := item.(map[string]any)
			if !okFM {
				continue
			}
			props, okP := fm["properties"].(map[string]any)
			if !okP {
				continue
			}
			event := wave2cSciencePlain(props["event"], 120)
			severity := wave2cSciencePlain(props["severity"], 48)
			urgency := wave2cSciencePlain(props["urgency"], 48)
			certainty := wave2cSciencePlain(props["certainty"], 48)
			areaDesc := wave2cSciencePlain(props["areaDesc"], 160)
			headline := wave2cSciencePlain(props["headline"], 240)
			effective := wave2cScienceNormalizeDate(jsonScalarToString(props["effective"]))
			expires := wave2cScienceNormalizeDate(jsonScalarToString(props["expires"]))
			alertID := wave2cSciencePlain(props["id"], 120)
			if event == "" && headline == "" {
				continue
			}
			rec := map[string]any{
				"source": "weather-gov",
				"kind":   "alert",
			}
			if alertID != "" {
				rec["id"] = alertID
			}
			if event != "" {
				rec["event"] = event
			}
			if severity != "" {
				rec["severity"] = severity
			}
			if urgency != "" {
				rec["urgency"] = urgency
			}
			if certainty != "" {
				rec["certainty"] = certainty
			}
			if areaDesc != "" {
				rec["areaDesc"] = areaDesc
			}
			if headline != "" {
				rec["headline"] = headline
			}
			if effective != "" {
				rec["effective"] = effective
			}
			if expires != "" {
				rec["expires"] = expires
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(event, "-"),
				wave2cScienceFirstNonEmpty(severity, "-"),
				wave2cScienceFirstNonEmpty(areaDesc, "-"),
				wave2cScienceFirstNonEmpty(expires, effective, "-"),
			})
			if idURL := wave2cSciencePlain(fm["id"], 300); idURL != "" {
				wave2cScienceAddLink(&links, seen, idURL, origURL)
			}
		}
		if len(recs) == 0 && featTitle == "" {
			return nil, false
		}
		title := wave2cScienceFirstNonEmpty(featTitle, "NWS Active Weather Alerts")
		var blocks []string
		blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
		var bullets []string
		if updated != "" {
			bullets = append(bullets, "- **Updated**: "+updated)
		}
		bullets = append(bullets, fmt.Sprintf("- **Alerts Returned**: %d of %d", len(recs), len(features)))
		blocks = append(blocks, strings.Join(bullets, "\n"))
		if len(rows) > 0 {
			blocks = append(blocks, "## Active Alerts\n\n"+formatDeclarativeGFMTable([]string{"Event", "Severity", "Area", "Expires"}, rows))
		} else {
			blocks = append(blocks, "No active weather alerts reported for this query.")
		}
		truncated := len(features) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: updated,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         wave2cScienceIntPtr(len(features)),
			Returned:      wave2cScienceIntPtr(len(recs)),
			Truncated:     wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	props, okProps := obj["properties"].(map[string]any)
	if !okProps || props == nil {
		return nil, false
	}

	// 2. Forecast (/gridpoints/{cwa}/{x},{y}/forecast)
	if periods, hasPeriods := props["periods"].([]any); hasPeriods && len(periods) > 0 {
		updated := wave2cScienceNormalizeDate(jsonScalarToString(props["updated"]))
		units := wave2cSciencePlain(props["units"], 24)
		var recs []map[string]any
		var rows [][]string
		for _, item := range periods {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			pm, okPM := item.(map[string]any)
			if !okPM {
				continue
			}
			pName := wave2cSciencePlain(pm["name"], 64)
			shortFc := wave2cSciencePlain(pm["shortForecast"], 180)
			detailFc := wave2cSciencePlain(pm["detailedForecast"], 320)
			startT := wave2cScienceNormalizeDate(jsonScalarToString(pm["startTime"]))
			windSpd := wave2cSciencePlain(pm["windSpeed"], 32)
			windDir := wave2cSciencePlain(pm["windDirection"], 16)
			tempUnit := wave2cSciencePlain(pm["temperatureUnit"], 8)
			tempStr := ""
			if tVal, okT := wave2cScienceParseFloat(pm["temperature"]); okT {
				tempStr = fmt.Sprintf("%.0f %s", tVal, wave2cScienceFirstNonEmpty(tempUnit, "F"))
			}
			if pName == "" && shortFc == "" {
				continue
			}
			rec := map[string]any{
				"source": "weather-gov",
				"kind":   "forecast",
			}
			if pName != "" {
				rec["name"] = pName
			}
			if startT != "" {
				rec["startTime"] = startT
			}
			if tVal, okT := wave2cScienceParseFloat(pm["temperature"]); okT {
				rec["temperature"] = tVal
			}
			if tempUnit != "" {
				rec["temperatureUnit"] = tempUnit
			}
			if windSpd != "" {
				rec["windSpeed"] = windSpd
			}
			if windDir != "" {
				rec["windDirection"] = windDir
			}
			if shortFc != "" {
				rec["shortForecast"] = shortFc
			}
			if detailFc != "" && len(recs) < 6 {
				rec["detailedForecast"] = detailFc
			}
			recs = append(recs, rec)
			windCombined := strings.TrimSpace(windDir + " " + windSpd)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(pName, "-"),
				wave2cScienceFirstNonEmpty(tempStr, "-"),
				wave2cScienceFirstNonEmpty(windCombined, "-"),
				wave2cScienceFirstNonEmpty(shortFc, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "NWS Gridpoint Forecast"
		var bullets []string
		if updated != "" {
			bullets = append(bullets, "- **Updated**: "+updated)
		}
		if units != "" {
			bullets = append(bullets, "- **Units**: `"+units+"`")
		}
		bullets = append(bullets, fmt.Sprintf("- **Periods**: %d of %d", len(recs), len(periods)))
		blocks := []string{
			"# " + title,
			strings.Join(bullets, "\n"),
			"## Forecast Periods\n\n" + formatDeclarativeGFMTable([]string{"Period", "Temp", "Wind", "Forecast"}, rows),
		}
		truncated := len(periods) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: updated,
			Markdown:      strings.Join(blocks, "\n\n"),
			Records:       recs,
			Total:         wave2cScienceIntPtr(len(periods)),
			Returned:      wave2cScienceIntPtr(len(recs)),
			Truncated:     wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 3. Point metadata (/points/{lat},{lon})
	if gridID := wave2cSciencePlain(props["gridId"], 32); gridID != "" {
		cwa := wave2cSciencePlain(props["cwa"], 32)
		gx := wave2cSciencePlain(props["gridX"], 16)
		gy := wave2cSciencePlain(props["gridY"], 16)
		fcURL := SanitizeSchemaHTTPSURL(jsonScalarToString(props["forecast"]), origURL)
		fcHourly := SanitizeSchemaHTTPSURL(jsonScalarToString(props["forecastHourly"]), origURL)
		fcZone := SanitizeSchemaHTTPSURL(jsonScalarToString(props["forecastZone"]), origURL)
		tz := wave2cSciencePlain(props["timeZone"], 64)
		city := ""
		state := ""
		if rel, okRel := props["relativeLocation"].(map[string]any); okRel {
			if rProps, okRP := rel["properties"].(map[string]any); okRP {
				city = wave2cSciencePlain(rProps["city"], 80)
				state = wave2cSciencePlain(rProps["state"], 32)
			}
		}
		locLabel := strings.TrimSpace(strings.Trim(city+", "+state, ", "))
		title := fmt.Sprintf("NWS Point Forecast Metadata (%s %s,%s)", gridID, gx, gy)
		if locLabel != "" {
			title = fmt.Sprintf("NWS Point Metadata — %s (%s %s,%s)", locLabel, gridID, gx, gy)
		}
		var bullets []string
		bullets = append(bullets, fmt.Sprintf("- **Grid**: `%s` (`%s,%s`)", gridID, gx, gy))
		if cwa != "" {
			bullets = append(bullets, "- **Forecast Office (CWA)**: `"+cwa+"`")
		}
		if locLabel != "" {
			bullets = append(bullets, "- **Nearest Location**: "+locLabel)
		}
		if tz != "" {
			bullets = append(bullets, "- **Time Zone**: `"+tz+"`")
		}
		if fcURL != "" {
			bullets = append(bullets, "- **Forecast Endpoint**: "+fcURL)
		}
		if fcHourly != "" {
			bullets = append(bullets, "- **Hourly Endpoint**: "+fcHourly)
		}
		rec := map[string]any{
			"source": "weather-gov",
			"kind":   "point",
			"gridId": gridID,
			"gridX":  gx,
			"gridY":  gy,
		}
		if cwa != "" {
			rec["cwa"] = cwa
		}
		if locLabel != "" {
			rec["location"] = locLabel
		}
		if fcURL != "" {
			rec["forecastUrl"] = fcURL
		}
		var links []string
		seen := make(map[string]bool)
		wave2cScienceAddLink(&links, seen, fcURL, origURL)
		wave2cScienceAddLink(&links, seen, fcHourly, origURL)
		wave2cScienceAddLink(&links, seen, fcZone, origURL)
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
			Links:     links,
			Records:   []map[string]any{rec},
			Total:     wave2cScienceIntPtr(1),
			Returned:  wave2cScienceIntPtr(1),
			Truncated: wave2cScienceBoolPtr(false),
		}, true
	}

	// 4. Station observation (/stations/{id}/observations/latest)
	if textDesc := wave2cSciencePlain(props["textDescription"], 160); textDesc != "" || props["timestamp"] != nil {
		ts := wave2cScienceNormalizeDate(jsonScalarToString(props["timestamp"]))
		station := wave2cSciencePlain(props["station"], 160)
		var tempC string
		if tm, okTM := props["temperature"].(map[string]any); okTM {
			if tv, okTV := wave2cScienceParseFloat(tm["value"]); okTV {
				tempC = fmt.Sprintf("%.1f C", tv)
			}
		}
		if textDesc == "" && tempC == "" {
			return nil, false
		}
		title := "NWS Station Observation"
		var bullets []string
		if station != "" {
			bullets = append(bullets, "- **Station**: "+station)
		}
		if ts != "" {
			bullets = append(bullets, "- **Observed**: "+ts)
		}
		if textDesc != "" {
			bullets = append(bullets, "- **Conditions**: "+textDesc)
		}
		if tempC != "" {
			bullets = append(bullets, "- **Temperature**: "+tempC)
		}
		rec := map[string]any{
			"source": "weather-gov",
			"kind":   "observation",
		}
		if ts != "" {
			rec["timestamp"] = ts
		}
		if textDesc != "" {
			rec["conditions"] = textDesc
		}
		if tempC != "" {
			rec["temperature"] = tempC
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: ts,
			Markdown:      "# " + title + "\n\n" + strings.Join(bullets, "\n"),
			Records:       []map[string]any{rec},
			Total:         wave2cScienceIntPtr(1),
			Returned:      wave2cScienceIntPtr(1),
			Truncated:     wave2cScienceBoolPtr(false),
		}, true
	}

	return nil, false
}

// ── #103 NOAA NCEI CDO v2 JSON Formatter ──────────────────────────────────────────────────────────

// ── #105 USGS Water RDB Formatter ─────────────────────────────────────────────────────────────────

func wave2cScienceFormatUsgsWaterRDB(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(rawBody)
	if trimmed == "" {
		return nil, false
	}
	lowerHead := asciiLowerExtractString(trimmed)
	if len(lowerHead) > 512 {
		lowerHead = lowerHead[:512]
	}
	if strings.HasPrefix(trimmed, "<") || strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") ||
		strings.Contains(lowerHead, "<!doctype") || strings.Contains(lowerHead, "<html") ||
		strings.Contains(lowerHead, "the request could not be satisfied") {
		return nil, false
	}

	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	var dataLines []string
	for _, ln := range lines {
		if strings.HasPrefix(ln, "#") || strings.TrimSpace(ln) == "" {
			continue
		}
		dataLines = append(dataLines, ln)
	}
	if len(dataLines) < 3 {
		return nil, false
	}
	headers := strings.Split(dataLines[0], "\t")
	if len(headers) < 2 {
		return nil, false
	}
	if !wave2cScienceRxRDBSpec.MatchString(strings.TrimSpace(dataLines[1])) {
		return nil, false
	}
	cleanHeaders := make([]string, len(headers))
	for i, h := range headers {
		cleanHeaders[i] = SanitizeSchemaPlainField(h, 64)
		if cleanHeaders[i] == "" {
			cleanHeaders[i] = fmt.Sprintf("col_%d", i+1)
		}
	}

	totalRows := len(dataLines) - 2
	maxCols := len(cleanHeaders)
	if maxCols > 6 {
		maxCols = 6
	}
	var recs []map[string]any
	var tableRows [][]string
	for i := 2; i < len(dataLines) && len(recs) < wave2cScienceMaxRecords; i++ {
		cols := strings.Split(dataLines[i], "\t")
		rec := map[string]any{
			"source": "usgs-water-rdb",
		}
		row := make([]string, maxCols)
		nonEmpty := false
		for c := 0; c < len(cleanHeaders) && c < len(cols); c++ {
			v := SanitizeSchemaPlainField(cols[c], 160)
			if v != "" {
				rec[cleanHeaders[c]] = v
				nonEmpty = true
			}
			if c < maxCols {
				row[c] = wave2cScienceFirstNonEmpty(v, "-")
			}
		}
		for c := len(cols); c < maxCols; c++ {
			row[c] = "-"
		}
		if nonEmpty {
			recs = append(recs, rec)
			tableRows = append(tableRows, row)
		}
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "USGS Water RDB Table"
	if len(recs) == 1 {
		if sn, _ := recs[0]["station_nm"].(string); sn != "" {
			if sc, _ := recs[0]["site_no"].(string); sc != "" {
				title = fmt.Sprintf("%s (USGS %s)", sn, sc)
			} else {
				title = sn
			}
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Rows**: %d of %d", len(recs), totalRows),
		"## RDB Records\n\n" + formatDeclarativeGFMTable(cleanHeaders[:maxCols], tableRows),
	}
	truncated := totalRows > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2cScienceIntPtr(totalRows),
		Returned:  wave2cScienceIntPtr(len(recs)),
		Truncated: wave2cScienceBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #114 OpenStreetMap (Nominatim & Overpass) JSON Formatter ──────────────────────────────────────

func wave2cScienceFormatOpenStreetMapJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	// 1. Nominatim search array
	if arr, isArr := parsed.([]any); isArr {
		if len(arr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, item := range arr {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM || wave2cScienceIsGenericError(m) {
				continue
			}
			rec, row, okR := wave2cScienceExtractNominatimItem(m)
			if okR {
				recs = append(recs, rec)
				rows = append(rows, row)
			}
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "OpenStreetMap Nominatim Search"
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Returned**: %d of %d places", len(recs), len(arr)),
			"## Places\n\n" + formatDeclarativeGFMTable([]string{"OSM ID", "Name / Display", "Category / Type", "Coordinates"}, rows),
		}
		truncated := len(arr) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   recs,
			Total:     wave2cScienceIntPtr(len(arr)),
			Returned:  wave2cScienceIntPtr(len(recs)),
			Truncated: wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}

	// 2. Overpass / OSM API v0.6 elements[]
	if elems, hasElems := obj["elements"].([]any); hasElems {
		if len(elems) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, item := range elems {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			em, okEM := item.(map[string]any)
			if !okEM {
				continue
			}
			osmType := wave2cSciencePlain(em["type"], 16)
			osmID := wave2cSciencePlain(em["id"], 32)
			if osmType == "" || osmID == "" {
				continue
			}
			rec := map[string]any{
				"source":  "openstreetmap",
				"osmType": osmType,
				"osmId":   osmID,
			}
			coordStr := "-"
			if lat, lon, okC := wave2cScienceValidateCoords(em["lat"], em["lon"]); okC {
				rec["lat"] = lat
				rec["lon"] = lon
				coordStr = fmt.Sprintf("%s, %s", wave2cScienceFormatCoord(lat), wave2cScienceFormatCoord(lon))
			} else if ctr, okCtr := em["center"].(map[string]any); okCtr {
				if lat, lon, okC2 := wave2cScienceValidateCoords(ctr["lat"], ctr["lon"]); okC2 {
					rec["lat"] = lat
					rec["lon"] = lon
					coordStr = fmt.Sprintf("%s, %s", wave2cScienceFormatCoord(lat), wave2cScienceFormatCoord(lon))
				}
			}
			name := ""
			tagSummary := ""
			if tags, okT := em["tags"].(map[string]any); okT && len(tags) > 0 {
				name = wave2cSciencePlain(tags["name"], 180)
				tKeys := make([]string, 0, len(tags))
				for tk := range tags {
					tKeys = append(tKeys, tk)
				}
				sort.Strings(tKeys)
				var pairs []string
				for _, tk := range tKeys {
					if len(pairs) >= 5 {
						break
					}
					if tv := wave2cSciencePlain(tags[tk], 64); tv != "" {
						pairs = append(pairs, tk+"="+tv)
					}
				}
				tagSummary = strings.Join(pairs, "; ")
			}
			if name != "" {
				rec["name"] = name
			}
			if tagSummary != "" {
				rec["tags"] = tagSummary
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				osmType + "/" + osmID,
				wave2cScienceFirstNonEmpty(name, "-"),
				coordStr,
				wave2cScienceFirstNonEmpty(tagSummary, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "OpenStreetMap Overpass Elements"
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Returned**: %d of %d elements", len(recs), len(elems)),
			"## Elements\n\n" + formatDeclarativeGFMTable([]string{"OSM", "Name", "Coordinates", "Tags"}, rows),
		}
		truncated := len(elems) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   recs,
			Total:     wave2cScienceIntPtr(len(elems)),
			Returned:  wave2cScienceIntPtr(len(recs)),
			Truncated: wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 3. Nominatim reverse / single object
	if obj["place_id"] != nil || obj["osm_id"] != nil {
		rec, row, okR := wave2cScienceExtractNominatimItem(obj)
		if !okR {
			return nil, false
		}
		title := wave2cScienceFirstNonEmpty(wave2cSciencePlain(obj["name"], 160), wave2cSciencePlain(obj["display_name"], 160), "OpenStreetMap Place")
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(title),
			"## Place Details\n\n" + formatDeclarativeGFMTable([]string{"OSM ID", "Name / Display", "Category / Type", "Coordinates"}, [][]string{row}),
		}
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   []map[string]any{rec},
			Total:     wave2cScienceIntPtr(1),
			Returned:  wave2cScienceIntPtr(1),
			Truncated: wave2cScienceBoolPtr(false),
		}, true
	}

	return nil, false
}

func wave2cScienceExtractNominatimItem(m map[string]any) (map[string]any, []string, bool) {
	osmType := wave2cSciencePlain(m["osm_type"], 16)
	osmID := wave2cSciencePlain(m["osm_id"], 32)
	placeID := wave2cSciencePlain(m["place_id"], 32)
	name := wave2cSciencePlain(m["name"], 160)
	disp := wave2cSciencePlain(m["display_name"], 240)
	cat := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["category"], 48), wave2cSciencePlain(m["class"], 48))
	typ := wave2cSciencePlain(m["type"], 48)
	if disp == "" && name == "" && osmID == "" {
		return nil, nil, false
	}
	rec := map[string]any{
		"source": "openstreetmap",
	}
	if placeID != "" {
		rec["placeId"] = placeID
	}
	if osmType != "" {
		rec["osmType"] = osmType
	}
	if osmID != "" {
		rec["osmId"] = osmID
	}
	if name != "" {
		rec["name"] = name
	}
	if disp != "" {
		rec["displayName"] = disp
	}
	if cat != "" {
		rec["category"] = cat
	}
	if typ != "" {
		rec["type"] = typ
	}
	coordStr := "-"
	if lat, lon, okC := wave2cScienceValidateCoords(m["lat"], m["lon"]); okC {
		rec["lat"] = lat
		rec["lon"] = lon
		coordStr = fmt.Sprintf("%s, %s", wave2cScienceFormatCoord(lat), wave2cScienceFormatCoord(lon))
	}
	idLabel := strings.Trim(osmType+"/"+osmID, "/")
	if idLabel == "" {
		idLabel = placeID
	}
	catType := strings.Trim(cat+"/"+typ, "/")
	row := []string{
		wave2cScienceFirstNonEmpty(idLabel, "-"),
		wave2cScienceFirstNonEmpty(disp, name, "-"),
		wave2cScienceFirstNonEmpty(catType, "-"),
		coordStr,
	}
	return rec, row, true
}

// ── Group B HTML Fallback Extractors & Negative Guards ────────────────────────────────────────────

func wave2cScienceExtractWeatherGovHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2cScienceMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("#current-conditions .panel-title"), 200)
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("h1"), 200)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 200)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 200)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave2cScienceNegShellOpts.Title) {
		return nil
	}

	curCond := SanitizeSchemaPlainField(doc.Text(".myforecast-current"), 120)
	curTempF := SanitizeSchemaPlainField(doc.Text(".myforecast-current-lrg"), 48)
	curTempC := SanitizeSchemaPlainField(doc.Text(".myforecast-current-sm"), 48)
	var bullets []string
	if curCond != "" {
		bullets = append(bullets, "- **Current Conditions**: "+curCond)
	}
	if curTempF != "" {
		tempLine := curTempF
		if curTempC != "" {
			tempLine += " (" + curTempC + ")"
		}
		bullets = append(bullets, "- **Temperature**: "+tempLine)
	}

	var forecastRows [][]string
	for _, tomb := range doc.Select("#seven-day-forecast-list .tombstone-container", 14) {
		pName := SanitizeSchemaPlainField(tomb.Text(".period-name"), 64)
		shortDesc := SanitizeSchemaPlainField(tomb.Text(".short-desc"), 160)
		tempTxt := SanitizeSchemaPlainField(tomb.Text(".temp"), 48)
		if pName != "" || shortDesc != "" {
			forecastRows = append(forecastRows, []string{
				wave2cScienceFirstNonEmpty(pName, "-"),
				wave2cScienceFirstNonEmpty(tempTxt, "-"),
				wave2cScienceFirstNonEmpty(shortDesc, "-"),
			})
		}
	}

	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 800)
	var paras []string
	if len(bullets) == 0 && len(forecastRows) == 0 {
		for _, p := range doc.Select("main p, article p, p", 12) {
			if txt := SanitizeSchemaPlainField(p.Text(), 800); len(txt) >= 20 {
				paras = append(paras, txt)
			}
		}
	}
	tableMD, _ := waveCommonExtractTableBlock(doc, "table", wave2cScienceMaxRecords, false)
	if len(bullets) == 0 && len(forecastRows) == 0 && desc == "" && len(paras) == 0 && tableMD == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(forecastRows) > 0 {
		blocks = append(blocks, "## 7-Day Forecast\n\n"+formatDeclarativeGFMTable([]string{"Period", "Temp", "Forecast"}, forecastRows))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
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
		Records: []map[string]any{{
			"source": "weather-gov",
			"title":  title,
			"url":    baseURL,
		}},
		Total:     wave2cScienceIntPtr(1),
		Returned:  wave2cScienceIntPtr(1),
		Truncated: wave2cScienceBoolPtr(false),
	}
}

func wave2cScienceExtractRecreationGovHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := asciiLowerExtractString(rawHTML)
	hasSSRContent := strings.Contains(lower, `id="rec-sr-content"`)
	hasJSONLD := strings.Contains(lower, "application/ld+json")
	if strings.Contains(lower, `id="recapp"`) && !hasSSRContent && !hasJSONLD {
		return nil
	}

	var ldName, ldDesc, ldPrice, ldRating string
	var ldLat, ldLon float64
	hasLDCoords := false
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 16) {
		if ldName == "" {
			ldName = wave2cScienceFirstNonEmpty(wave2cSciencePlain(ld["name"], 240), wave2cSciencePlain(ld["headline"], 240))
		}
		if ldDesc == "" {
			ldDesc = wave2cSciencePlain(ld["description"], 1200)
		}
		if ldPrice == "" {
			if offers, okO := ld["makesOffer"].(map[string]any); okO {
				if pr := wave2cSciencePlain(offers["price"], 32); pr != "" {
					cur := wave2cScienceFirstNonEmpty(wave2cSciencePlain(offers["priceCurrency"], 8), "USD")
					ldPrice = pr + " " + cur
				}
			}
		}
		if ldRating == "" {
			if ar, okAR := ld["aggregateRating"].(map[string]any); okAR {
				if rv := wave2cSciencePlain(ar["ratingValue"], 16); rv != "" {
					rc := wave2cSciencePlain(ar["ratingCount"], 16)
					if rc != "" {
						ldRating = fmt.Sprintf("%s (%s reviews)", rv, rc)
					} else {
						ldRating = rv
					}
				}
			}
		}
		if !hasLDCoords {
			if geo, okG := ld["geo"].(map[string]any); okG {
				ldLat, ldLon, hasLDCoords = wave2cScienceValidateCoords(geo["latitude"], geo["longitude"])
			}
		}
	}

	doc := ParseHTMLDoc(rawHTML, wave2cScienceMaxHTMLBytes)
	title := wave2cScienceFirstNonEmpty(
		ldName,
		SanitizeSchemaPlainField(doc.Text("#rec-sr-content h1"), 240),
		SanitizeSchemaPlainField(doc.Text("h1"), 240),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 240),
	)
	if title == "" || waveCommonIsNegativeTitle(title, &wave2cScienceNegShellOpts.Title) {
		return nil
	}
	desc := wave2cScienceFirstNonEmpty(
		ldDesc,
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 1000),
	)
	var bullets []string
	if ldPrice != "" {
		bullets = append(bullets, "- **Fee / Price**: "+ldPrice)
	}
	if ldRating != "" {
		bullets = append(bullets, "- **Rating**: "+ldRating)
	}
	if hasLDCoords {
		bullets = append(bullets, fmt.Sprintf("- **Coordinates**: %s, %s", wave2cScienceFormatCoord(ldLat), wave2cScienceFormatCoord(ldLon)))
	}
	var paras []string
	for _, p := range doc.Select("#rec-sr-content p, main p, p", 12) {
		if txt := SanitizeSchemaPlainField(p.Text(), 800); len(txt) >= 20 {
			paras = append(paras, txt)
		}
	}
	if desc == "" && len(bullets) == 0 && len(paras) == 0 {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	rec := map[string]any{
		"source": "recreation-gov-ridb",
		"title":  title,
		"url":    baseURL,
	}
	if hasLDCoords {
		rec["lat"] = ldLat
		rec["lon"] = ldLon
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2cScienceIntPtr(1),
		Returned:    wave2cScienceIntPtr(1),
		Truncated:   wave2cScienceBoolPtr(false),
	}
}
