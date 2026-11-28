package extract

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"net/url"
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
	wave2cScienceRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|missing\s+key|invalid\s+(?:api\s+)?key|unauthorized|attention\s+required|just\s+a\s+moment)(?:\b|$)`)
	wave2cScienceRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|all\s+query\s+workers\s+are\s+busy)`)
	wave2cScienceRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:401|403|404|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|403|404|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|403|404|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$`)
	wave2cScienceRxISODatePrefix = newLazyRegexp(`^\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01])(?:$|T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?$| \d{2}:\d{2}(?::\d{2})?$)`)
	wave2cScienceRxSlashDate     = newLazyRegexp(`^(\d{1,2})/(\d{1,2})/(\d{4})$`)
	wave2cScienceRxRDBSpec       = newLazyRegexp(`^[0-9]+[sdnf](?:\s+[0-9]+[sdnf])*$`)
	wave2cScienceRxLatLonPair    = newLazyRegexp(`lat\s*:\s*(-?\d+(?:\.\d+)?)\s*,\s*long?\s*:\s*(-?\d+(?:\.\d+)?)`)
)

// IsWave2cScienceJSONMode reports whether mode is handled by the Group B Science, Weather & Places JSON formatter.
func IsWave2cScienceJSONMode(mode string) bool {
	switch mode {
	case "weather_gov_json",
		"noaa_ncei_cdo_json",
		"noaa_tides_json",
		"usgs_water_json",
		"usgs_earthquakes_json",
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
	parsed, ok := decodeJSONWithNumbers([]byte(trimmed))
	if !ok || parsed == nil {
		return nil, false
	}
	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "weather_gov_json":
		doc, handled = wave2cScienceFormatWeatherGovJSON(parsed, origURL)
	case "noaa_ncei_cdo_json":
		doc, handled = wave2cScienceFormatNoaaNceiCdoJSON(parsed, origURL)
	case "noaa_tides_json":
		doc, handled = wave2cScienceFormatNoaaTidesJSON(parsed, origURL)
	case "usgs_water_json":
		doc, handled = wave2cScienceFormatUsgsWaterJSON(parsed, origURL)
	case "usgs_earthquakes_json":
		doc, handled = wave2cScienceFormatUsgsEarthquakesJSON(parsed, origURL)
	case "nasa_apis_json":
		doc, handled = wave2cScienceFormatNasaApisJSON(parsed, origURL)
	case "epa_envirofacts_json":
		doc, handled = wave2cScienceFormatEpaEnvirofactsJSON(parsed, origURL)
	case "airnow_json":
		doc, handled = wave2cScienceFormatAirNowJSON(parsed, origURL)
	case "fema_openfema_json":
		doc, handled = wave2cScienceFormatFemaOpenFemaJSON(parsed, origURL)
	case "nps_json":
		doc, handled = wave2cScienceFormatNpsJSON(parsed, origURL)
	case "ridb_json":
		doc, handled = wave2cScienceFormatRidbJSON(parsed, origURL)
	case "usfs_blm_trails_json":
		doc, handled = wave2cScienceFormatUsfsBlmTrailsJSON(parsed, origURL)
	case "openstreetmap_json":
		doc, handled = wave2cScienceFormatOpenStreetMapJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave2cScienceFinalizeDoc(doc), true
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
	return wave2cScienceFinalizeDoc(doc), true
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
	if wave2cScienceHasNegativeShell(rawHTML, baseURL) {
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
	case "noaa_ncei_html":
		return wave2cScienceExtractGenericGovHTML(rawHTML, baseURL, extractorID, "noaa-ncei-cdo")
	case "noaa_tides_html":
		return wave2cScienceExtractGenericGovHTML(rawHTML, baseURL, extractorID, "noaa-tides-currents")
	case "epa_echo_html":
		return wave2cScienceExtractGenericGovHTML(rawHTML, baseURL, extractorID, "epa-envirofacts-echo")
	case "airnow_html":
		return wave2cScienceExtractGenericGovHTML(rawHTML, baseURL, extractorID, "airnow")
	case "nps_html":
		return wave2cScienceExtractGenericGovHTML(rawHTML, baseURL, extractorID, "nps")
	case "openstreetmap_html":
		return wave2cScienceExtractGenericGovHTML(rawHTML, baseURL, extractorID, "openstreetmap")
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
	if wave2cScienceRxISODatePrefix.MatchString(s) {
		if _, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return s
		}
		return ""
	}
	if m := wave2cScienceRxSlashDate.FindStringSubmatch(s); len(m) == 4 {
		mo, _ := strconv.Atoi(m[1])
		dy, _ := strconv.Atoi(m[2])
		yr, _ := strconv.Atoi(m[3])
		if yr >= 1700 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
	}
	return ""
}

func wave2cScienceEpochMsToISO(v any) string {
	f, ok := wave2cScienceParseFloat(v)
	if !ok || f <= 0 {
		return ""
	}
	ms := int64(math.Round(f))
	// Sanity range: 1970-01-02 through 2100-01-01
	if ms < 86_400_000 || ms > 4_102_444_800_000 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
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

func wave2cScienceFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	doc.Title = SanitizeScrapedMeta(doc.Title)
	doc.Description = SanitizeScrapedMeta(doc.Description)
	doc.Author = SanitizeScrapedMeta(doc.Author)
	doc.PublishedTime = SanitizeSchemaPlainField(doc.PublishedTime, 64)
	doc.Markdown = SanitizeScrapedMarkdown(doc.Markdown)
	if len(doc.Links) > 0 {
		var cleanLinks []string
		seen := make(map[string]bool, len(doc.Links))
		for _, lk := range doc.Links {
			if u := SanitizeSchemaHTTPSURL(lk, ""); u != "" && !seen[u] {
				seen[u] = true
				cleanLinks = append(cleanLinks, u)
			}
		}
		doc.Links = cleanLinks
	}
	return doc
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

func wave2cScienceFormatNoaaNceiCdoJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}

	// Single entity response (e.g. /datasets/GHCND)
	if _, hasResults := obj["results"]; !hasResults {
		id := wave2cSciencePlain(obj["id"], 64)
		name := wave2cSciencePlain(obj["name"], 200)
		if id == "" || name == "" {
			return nil, false
		}
		mindate := wave2cScienceNormalizeDate(jsonScalarToString(obj["mindate"]))
		maxdate := wave2cScienceNormalizeDate(jsonScalarToString(obj["maxdate"]))
		cov := ""
		if dc, okDC := wave2cScienceParseFloat(obj["datacoverage"]); okDC && dc >= 0 && dc <= 1 {
			cov = fmt.Sprintf("%.1f%%", dc*100)
		}
		var bullets []string
		bullets = append(bullets, "- **ID**: `"+id+"`")
		if mindate != "" || maxdate != "" {
			bullets = append(bullets, fmt.Sprintf("- **Coverage Window**: %s to %s", wave2cScienceFirstNonEmpty(mindate, "?"), wave2cScienceFirstNonEmpty(maxdate, "?")))
		}
		if cov != "" {
			bullets = append(bullets, "- **Data Coverage**: "+cov)
		}
		rec := map[string]any{
			"source": "noaa-ncei-cdo",
			"id":     id,
			"name":   name,
		}
		if mindate != "" {
			rec["mindate"] = mindate
		}
		if maxdate != "" {
			rec["maxdate"] = maxdate
		}
		if cov != "" {
			rec["datacoverage"] = cov
		}
		title := fmt.Sprintf("%s (%s) — NOAA NCEI CDO", name, id)
		return &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: maxdate,
			Markdown:      "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
			Records:       []map[string]any{rec},
			Total:         wave2cScienceIntPtr(1),
			Returned:      wave2cScienceIntPtr(1),
			Truncated:     wave2cScienceBoolPtr(false),
		}, true
	}

	resultsArr, okRes := obj["results"].([]any)
	if !okRes || len(resultsArr) == 0 {
		return nil, false
	}

	totalCount := len(resultsArr)
	if meta, okM := obj["metadata"].(map[string]any); okM {
		if rs, okRS := meta["resultset"].(map[string]any); okRS {
			if c, okC := wave2cScienceParseFloat(rs["count"]); okC && int(c) > totalCount {
				totalCount = int(c)
			}
		}
	}

	var recs []map[string]any
	var rows [][]string
	isObsMode := false
	for _, item := range resultsArr {
		if len(recs) >= wave2cScienceMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		if m["datatype"] != nil && m["date"] != nil {
			isObsMode = true
			dt := wave2cScienceNormalizeDate(jsonScalarToString(m["date"]))
			dtype := wave2cSciencePlain(m["datatype"], 64)
			station := wave2cSciencePlain(m["station"], 64)
			val := wave2cSciencePlain(m["value"], 32)
			if dt == "" && dtype == "" {
				continue
			}
			rec := map[string]any{
				"source":   "noaa-ncei-cdo",
				"date":     dt,
				"datatype": dtype,
				"value":    val,
			}
			if station != "" {
				rec["station"] = station
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(dt, "-"),
				wave2cScienceFirstNonEmpty(station, "-"),
				wave2cScienceFirstNonEmpty(dtype, "-"),
				wave2cScienceFirstNonEmpty(val, "-"),
			})
			continue
		}
		id := wave2cSciencePlain(m["id"], 64)
		name := wave2cSciencePlain(m["name"], 200)
		mindate := wave2cScienceNormalizeDate(jsonScalarToString(m["mindate"]))
		maxdate := wave2cScienceNormalizeDate(jsonScalarToString(m["maxdate"]))
		cov := ""
		if dc, okDC := wave2cScienceParseFloat(m["datacoverage"]); okDC && dc >= 0 && dc <= 1 {
			cov = fmt.Sprintf("%.1f%%", dc*100)
		}
		if id == "" && name == "" {
			continue
		}
		rec := map[string]any{
			"source": "noaa-ncei-cdo",
		}
		if id != "" {
			rec["id"] = id
		}
		if name != "" {
			rec["name"] = name
		}
		if mindate != "" {
			rec["mindate"] = mindate
		}
		if maxdate != "" {
			rec["maxdate"] = maxdate
		}
		if cov != "" {
			rec["datacoverage"] = cov
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cScienceFirstNonEmpty(id, "-"),
			wave2cScienceFirstNonEmpty(name, "-"),
			wave2cScienceFirstNonEmpty(mindate, "-"),
			wave2cScienceFirstNonEmpty(maxdate, "-"),
			wave2cScienceFirstNonEmpty(cov, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "NOAA NCEI Climate Data Online (CDO)"
	headers := []string{"ID", "Name", "Min Date", "Max Date", "Coverage"}
	if isObsMode {
		title = "NOAA NCEI Climate Observations"
		headers = []string{"Date", "Station", "Datatype", "Value"}
	}
	blocks := []string{
		"# " + title,
		fmt.Sprintf("- **Returned**: %d of %d records", len(recs), totalCount),
		"## Results\n\n" + formatDeclarativeGFMTable(headers, rows),
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2cScienceIntPtr(totalCount),
		Returned:  wave2cScienceIntPtr(len(recs)),
		Truncated: wave2cScienceBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #104 NOAA Tides & Currents (CO-OPS) JSON Formatter ────────────────────────────────────────────

func wave2cScienceFormatNoaaTidesJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}

	// 1. Metadata API (/mdapi/prod/webapi/stations/{id}.json)
	if stations, hasSt := obj["stations"].([]any); hasSt && len(stations) > 0 {
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, item := range stations {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			sm, okSM := item.(map[string]any)
			if !okSM {
				continue
			}
			sid := wave2cSciencePlain(sm["id"], 32)
			name := wave2cSciencePlain(sm["name"], 160)
			state := wave2cSciencePlain(sm["state"], 32)
			shef := wave2cSciencePlain(sm["shefcode"], 32)
			if sid == "" && name == "" {
				continue
			}
			rec := map[string]any{
				"source": "noaa-tides-currents",
				"kind":   "station",
			}
			if sid != "" {
				rec["stationId"] = sid
				wave2cScienceAddLink(&links, seen, "https://tidesandcurrents.noaa.gov/stationhome.html?id="+url.QueryEscape(sid), origURL)
			}
			if name != "" {
				rec["name"] = name
			}
			if state != "" {
				rec["state"] = state
			}
			if shef != "" {
				rec["shefcode"] = shef
			}
			coordStr := "-"
			if lat, lon, okC := wave2cScienceValidateCoords(sm["lat"], sm["lng"]); okC {
				rec["lat"] = lat
				rec["lon"] = lon
				coordStr = fmt.Sprintf("%s, %s", wave2cScienceFormatCoord(lat), wave2cScienceFormatCoord(lon))
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(sid, "-"),
				wave2cScienceFirstNonEmpty(name, "-"),
				wave2cScienceFirstNonEmpty(state, "-"),
				coordStr,
				wave2cScienceFirstNonEmpty(shef, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "NOAA CO-OPS Tide & Current Stations"
		if len(recs) == 1 {
			if n, _ := recs[0]["name"].(string); n != "" {
				sid, _ := recs[0]["stationId"].(string)
				title = fmt.Sprintf("NOAA Station %s (%s)", n, sid)
			}
		}
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(title),
			fmt.Sprintf("- **Stations**: %d of %d", len(recs), len(stations)),
			"## Stations\n\n" + formatDeclarativeGFMTable([]string{"ID", "Station", "State", "Coordinates", "SHEF"}, rows),
		}
		truncated := len(stations) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2cScienceIntPtr(len(stations)),
			Returned:  wave2cScienceIntPtr(len(recs)),
			Truncated: wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 2. DataGetter API (/api/prod/datagetter)
	var dataArr []any
	isPredictions := false
	if d, okD := obj["data"].([]any); okD && len(d) > 0 {
		dataArr = d
	} else if p, okP := obj["predictions"].([]any); okP && len(p) > 0 {
		dataArr = p
		isPredictions = true
	}
	if len(dataArr) == 0 {
		return nil, false
	}

	stationID := ""
	stationName := ""
	coordStr := ""
	if meta, okM := obj["metadata"].(map[string]any); okM {
		stationID = wave2cSciencePlain(meta["id"], 32)
		stationName = wave2cSciencePlain(meta["name"], 160)
		if lat, lon, okC := wave2cScienceValidateCoords(meta["lat"], meta["lon"]); okC {
			coordStr = fmt.Sprintf("%s, %s", wave2cScienceFormatCoord(lat), wave2cScienceFormatCoord(lon))
		}
	}

	var recs []map[string]any
	var rows [][]string
	for _, item := range dataArr {
		if len(recs) >= wave2cScienceMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		ts := wave2cScienceNormalizeDate(jsonScalarToString(m["t"]))
		if ts == "" {
			ts = wave2cSciencePlain(m["t"], 32)
		}
		valNum, okVal := wave2cScienceParseFloat(m["v"])
		valStr := wave2cSciencePlain(m["v"], 32)
		if ts == "" || valStr == "" {
			continue
		}
		rec := map[string]any{
			"source": "noaa-tides-currents",
			"time":   ts,
			"value":  valStr,
		}
		if okVal {
			rec["numericValue"] = valNum
		}
		if stationID != "" {
			rec["stationId"] = stationID
		}
		sigmaOrType := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["type"], 16), wave2cSciencePlain(m["s"], 16))
		qual := wave2cSciencePlain(m["q"], 16)
		if sigmaOrType != "" {
			if isPredictions {
				rec["tideType"] = sigmaOrType
			} else {
				rec["sigma"] = sigmaOrType
			}
		}
		if qual != "" {
			rec["quality"] = qual
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			ts,
			valStr,
			wave2cScienceFirstNonEmpty(sigmaOrType, "-"),
			wave2cScienceFirstNonEmpty(qual, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "NOAA CO-OPS Water Levels"
	if isPredictions {
		title = "NOAA CO-OPS Tide Predictions"
	}
	if stationName != "" && stationID != "" {
		title = fmt.Sprintf("%s — %s (%s)", title, stationName, stationID)
	}
	var bullets []string
	if stationID != "" {
		bullets = append(bullets, "- **Station ID**: `"+stationID+"`")
	}
	if stationName != "" {
		bullets = append(bullets, "- **Station Name**: "+stationName)
	}
	if coordStr != "" {
		bullets = append(bullets, "- **Coordinates**: "+coordStr)
	}
	bullets = append(bullets, fmt.Sprintf("- **Readings**: %d of %d", len(recs), len(dataArr)))
	col3 := "Sigma"
	if isPredictions {
		col3 = "Type"
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		strings.Join(bullets, "\n"),
		"## Observations\n\n" + formatDeclarativeGFMTable([]string{"Time", "Value", col3, "Quality"}, rows),
	}
	var links []string
	if stationID != "" {
		links = append(links, "https://tidesandcurrents.noaa.gov/stationhome.html?id="+url.QueryEscape(stationID))
	}
	truncated := len(dataArr) > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cScienceIntPtr(len(dataArr)),
		Returned:  wave2cScienceIntPtr(len(recs)),
		Truncated: wave2cScienceBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #105 USGS Water JSON & RDB Formatters ─────────────────────────────────────────────────────────

func wave2cScienceFormatUsgsWaterJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}

	// 1. OGC API GeoJSON (api.waterdata.usgs.gov/ogcapi/v0/...)
	if features, hasFeat := obj["features"].([]any); hasFeat && len(features) > 0 {
		var recs []map[string]any
		var rows [][]string
		for _, item := range features {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			fm, okFM := item.(map[string]any)
			if !okFM {
				continue
			}
			props, _ := fm["properties"].(map[string]any)
			if props == nil {
				continue
			}
			locID := wave2cScienceFirstNonEmpty(wave2cSciencePlain(props["id"], 64), wave2cSciencePlain(fm["id"], 64))
			locName := wave2cScienceFirstNonEmpty(wave2cSciencePlain(props["monitoring_location_name"], 200), wave2cSciencePlain(props["name"], 200))
			agency := wave2cSciencePlain(props["agency_code"], 32)
			state := wave2cSciencePlain(props["state_name"], 64)
			county := wave2cSciencePlain(props["county_name"], 64)
			siteType := wave2cSciencePlain(props["site_type"], 64)
			huc := wave2cSciencePlain(props["hydrologic_unit_code"], 32)
			if locID == "" && locName == "" {
				continue
			}
			rec := map[string]any{
				"source": "usgs-water",
				"kind":   "monitoring-location",
			}
			if locID != "" {
				rec["id"] = locID
			}
			if locName != "" {
				rec["name"] = locName
			}
			if agency != "" {
				rec["agency"] = agency
			}
			if state != "" {
				rec["state"] = state
			}
			if county != "" {
				rec["county"] = county
			}
			if siteType != "" {
				rec["siteType"] = siteType
			}
			if huc != "" {
				rec["huc"] = huc
			}
			if geom, okG := fm["geometry"].(map[string]any); okG {
				if coords, okC := geom["coordinates"].([]any); okC && len(coords) >= 2 {
					if lat, lon, valid := wave2cScienceValidateCoords(coords[1], coords[0]); valid {
						rec["lat"] = lat
						rec["lon"] = lon
					}
				}
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(locID, "-"),
				wave2cScienceFirstNonEmpty(locName, "-"),
				wave2cScienceFirstNonEmpty(state, "-"),
				wave2cScienceFirstNonEmpty(siteType, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		totalCount := len(features)
		if numMatch, okNM := wave2cScienceParseFloat(obj["numberMatched"]); okNM && int(numMatch) > totalCount {
			totalCount = int(numMatch)
		}
		title := "USGS Water Monitoring Locations"
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Returned**: %d of %d monitoring locations", len(recs), totalCount),
			"## Monitoring Locations\n\n" + formatDeclarativeGFMTable([]string{"ID", "Location Name", "State", "Type"}, rows),
		}
		truncated := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   recs,
			Total:     wave2cScienceIntPtr(totalCount),
			Returned:  wave2cScienceIntPtr(len(recs)),
			Truncated: wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 1b. OGC API Collections list (/ogcapi/v0/collections?f=json)
	if colsArr, hasCols := obj["collections"].([]any); hasCols && len(colsArr) > 0 {
		var recs []map[string]any
		var rows [][]string
		var links []string
		seenLinks := make(map[string]bool)
		for _, item := range colsArr {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			cm, okCM := item.(map[string]any)
			if !okCM {
				continue
			}
			cid := wave2cSciencePlain(cm["id"], 80)
			ctitle := wave2cSciencePlain(cm["title"], 200)
			cdesc := wave2cSciencePlain(cm["description"], 300)
			itype := wave2cSciencePlain(cm["itemType"], 48)
			if cid == "" && ctitle == "" {
				continue
			}
			rec := map[string]any{
				"source": "usgs-water",
				"kind":   "ogc-collection",
			}
			if cid != "" {
				rec["id"] = cid
			}
			if ctitle != "" {
				rec["title"] = ctitle
			}
			if cdesc != "" {
				rec["description"] = cdesc
			}
			if itype != "" {
				rec["itemType"] = itype
			}
			if clinks, okCL := cm["links"].([]any); okCL {
				for _, l := range clinks {
					lm, okLM := l.(map[string]any)
					if !okLM {
						continue
					}
					href := SanitizeSchemaHTTPSURL(jsonScalarToString(lm["href"]), origURL)
					if href != "" && !seenLinks[href] {
						seenLinks[href] = true
						links = append(links, href)
						if _, hasURL := rec["url"]; !hasURL {
							rec["url"] = href
						}
					}
				}
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(cid, "-"),
				wave2cScienceFirstNonEmpty(ctitle, "-"),
				wave2cScienceFirstNonEmpty(itype, "-"),
				wave2cScienceFirstNonEmpty(cdesc, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "USGS Water OGC API Collections"
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Returned**: %d of %d collections", len(recs), len(colsArr)),
			"## Collections\n\n" + formatDeclarativeGFMTable([]string{"ID", "Title", "Item Type", "Description"}, rows),
		}
		truncated := len(colsArr) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2cScienceIntPtr(len(colsArr)),
			Returned:  wave2cScienceIntPtr(len(recs)),
			Truncated: wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 1c. OGC API Single Collection metadata (/ogcapi/v0/collections/{id}?f=json)
	if colID := wave2cSciencePlain(obj["id"], 80); colID != "" && obj["links"] != nil {
		colTitle := wave2cScienceFirstNonEmpty(wave2cSciencePlain(obj["title"], 200), colID)
		colDesc := wave2cSciencePlain(obj["description"], 1200)
		itemType := wave2cSciencePlain(obj["itemType"], 48)
		var kw []string
		if kwArr, okKW := obj["keywords"].([]any); okKW {
			for _, k := range kwArr {
				if ks := wave2cSciencePlain(k, 64); ks != "" {
					kw = append(kw, ks)
				}
			}
		}
		var links []string
		var linkLines []string
		seenLinks := make(map[string]bool)
		if linksArr, okL := obj["links"].([]any); okL {
			for _, l := range linksArr {
				lm, okLM := l.(map[string]any)
				if !okLM {
					continue
				}
				href := SanitizeSchemaHTTPSURL(jsonScalarToString(lm["href"]), origURL)
				if href == "" {
					continue
				}
				if !seenLinks[href] {
					seenLinks[href] = true
					links = append(links, href)
				}
				lTitle := wave2cScienceFirstNonEmpty(wave2cSciencePlain(lm["title"], 120), wave2cSciencePlain(lm["rel"], 48), "Link")
				if len(linkLines) < 12 {
					linkLines = append(linkLines, fmt.Sprintf("- **%s**: %s", escapeDeclMarkdownBrackets(lTitle), href))
				}
			}
		}
		if colDesc == "" && len(links) == 0 {
			return nil, false
		}
		rec := map[string]any{
			"source": "usgs-water",
			"kind":   "ogc-collection",
			"id":     colID,
			"title":  colTitle,
		}
		if itemType != "" {
			rec["itemType"] = itemType
		}
		if colDesc != "" {
			rec["description"] = colDesc
		}
		if len(kw) > 0 {
			rec["keywords"] = strings.Join(kw, ", ")
		}
		var bullets []string
		bullets = append(bullets, "- **Collection ID**: `"+colID+"`")
		if itemType != "" {
			bullets = append(bullets, "- **Item Type**: "+itemType)
		}
		if len(kw) > 0 {
			bullets = append(bullets, "- **Keywords**: "+escapeDeclMarkdownBrackets(strings.Join(kw, ", ")))
		}
		blocks := []string{
			"# USGS Water Collection: " + escapeDeclMarkdownBrackets(colTitle),
			strings.Join(bullets, "\n"),
		}
		if colDesc != "" {
			blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBlock(colDesc))
		}
		if len(linkLines) > 0 {
			blocks = append(blocks, "## Links\n\n"+strings.Join(linkLines, "\n"))
		}
		return &DeclarativeFormattedDoc{
			Title:       "USGS Water Collection: " + colTitle,
			Description: colDesc,
			Markdown:    strings.Join(blocks, "\n\n"),
			Links:       links,
			Records:     []map[string]any{rec},
			Total:       wave2cScienceIntPtr(1),
			Returned:    wave2cScienceIntPtr(1),
			Truncated:   wave2cScienceBoolPtr(false),
		}, true
	}

	// 2. NWIS WaterServices JSON (value.timeSeries[])
	valObj, okVal := obj["value"].(map[string]any)
	if !okVal || valObj == nil {
		return nil, false
	}
	tsArr, okTS := valObj["timeSeries"].([]any)
	if !okTS || len(tsArr) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	firstSiteName := ""
	firstSiteCode := ""

	for _, item := range tsArr {
		if len(recs) >= wave2cScienceMaxRecords {
			break
		}
		tsm, okTM := item.(map[string]any)
		if !okTM {
			continue
		}
		siteName := ""
		siteCode := ""
		var latOut, lonOut float64
		hasCoords := false
		if si, okSI := tsm["sourceInfo"].(map[string]any); okSI {
			siteName = wave2cSciencePlain(si["siteName"], 200)
			if scArr, okSC := si["siteCode"].([]any); okSC && len(scArr) > 0 {
				if sc0, ok0 := scArr[0].(map[string]any); ok0 {
					siteCode = wave2cSciencePlain(sc0["value"], 32)
				}
			}
			if gl, okGL := si["geoLocation"].(map[string]any); okGL {
				if gg, okGG := gl["geogLocation"].(map[string]any); okGG {
					latOut, lonOut, hasCoords = wave2cScienceValidateCoords(gg["latitude"], gg["longitude"])
				}
			}
		}
		if firstSiteName == "" && siteName != "" {
			firstSiteName = siteName
			firstSiteCode = siteCode
		}
		varCode := ""
		varName := ""
		unitCode := ""
		if vr, okVR := tsm["variable"].(map[string]any); okVR {
			varName = wave2cSciencePlain(vr["variableName"], 160)
			if vcArr, okVC := vr["variableCode"].([]any); okVC && len(vcArr) > 0 {
				if vc0, ok0 := vcArr[0].(map[string]any); ok0 {
					varCode = wave2cSciencePlain(vc0["value"], 32)
				}
			}
			if un, okUN := vr["unit"].(map[string]any); okUN {
				unitCode = wave2cSciencePlain(un["unitCode"], 32)
			}
		}
		valsOuter, _ := tsm["values"].([]any)
		var valStr, dtStr string
		var numVal float64
		hasNum := false
		if len(valsOuter) > 0 {
			if vBlock, okVB := valsOuter[0].(map[string]any); okVB {
				if vInner, okVI := vBlock["value"].([]any); okVI && len(vInner) > 0 {
					// Take most recent reading (last entry in series)
					if lastObs, okLO := vInner[len(vInner)-1].(map[string]any); okLO {
						dtStr = wave2cScienceNormalizeDate(jsonScalarToString(lastObs["dateTime"]))
						if nv, okNV := wave2cScienceParseFloat(lastObs["value"]); okNV && nv > -999990 {
							numVal = nv
							hasNum = true
							valStr = wave2cSciencePlain(lastObs["value"], 32)
						}
					}
				}
			}
		}
		if siteCode == "" && varCode == "" && valStr == "" {
			continue
		}
		rec := map[string]any{
			"source": "usgs-water",
			"kind":   "timeseries",
		}
		if siteCode != "" {
			rec["siteCode"] = siteCode
		}
		if siteName != "" {
			rec["siteName"] = siteName
		}
		if varCode != "" {
			rec["parameterCode"] = varCode
		}
		if varName != "" {
			rec["parameter"] = varName
		}
		if unitCode != "" {
			rec["unit"] = unitCode
		}
		if hasNum {
			rec["value"] = numVal
		}
		if dtStr != "" {
			rec["dateTime"] = dtStr
		}
		if hasCoords {
			rec["lat"] = latOut
			rec["lon"] = lonOut
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cScienceFirstNonEmpty(siteCode, "-"),
			wave2cScienceFirstNonEmpty(varCode, varName, "-"),
			wave2cScienceFirstNonEmpty(valStr, "-"),
			wave2cScienceFirstNonEmpty(unitCode, "-"),
			wave2cScienceFirstNonEmpty(dtStr, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "USGS Water Services Observations"
	if firstSiteName != "" {
		title = firstSiteName
		if firstSiteCode != "" {
			title = fmt.Sprintf("%s (USGS %s)", firstSiteName, firstSiteCode)
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Time Series**: %d of %d", len(recs), len(tsArr)),
		"## Latest Readings\n\n" + formatDeclarativeGFMTable([]string{"Site", "Parameter", "Value", "Unit", "Observed"}, rows),
	}
	truncated := len(tsArr) > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2cScienceIntPtr(len(tsArr)),
		Returned:  wave2cScienceIntPtr(len(recs)),
		Truncated: wave2cScienceBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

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

// ── #106 USGS Earthquakes GeoJSON Formatter ───────────────────────────────────────────────────────

func wave2cScienceFormatUsgsEarthquakesJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}
	if meta, okM := obj["metadata"].(map[string]any); okM {
		if st, okSt := wave2cScienceParseFloat(meta["status"]); okSt && st >= 400 {
			return nil, false
		}
	}

	var featureList []any
	isSingleFeature := false
	if arr, hasF := obj["features"].([]any); hasF {
		featureList = arr
	} else if strings.EqualFold(wave2cSciencePlain(obj["type"], 32), "Feature") {
		featureList = []any{obj}
		isSingleFeature = true
	} else {
		return nil, false
	}
	if len(featureList) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)
	latestISO := ""

	for _, item := range featureList {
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
		evID := wave2cSciencePlain(fm["id"], 64)
		place := wave2cSciencePlain(props["place"], 200)
		evTitle := wave2cSciencePlain(props["title"], 240)
		magType := wave2cSciencePlain(props["magType"], 16)
		status := wave2cSciencePlain(props["status"], 32)
		isoTime := wave2cScienceEpochMsToISO(props["time"])
		if latestISO == "" && isoTime != "" {
			latestISO = isoTime
		}
		magStr := ""
		var magVal float64
		hasMag := false
		if mv, okMV := wave2cScienceParseFloat(props["mag"]); okMV && mv >= -2.0 && mv <= 10.0 {
			magVal = mv
			hasMag = true
			magStr = fmt.Sprintf("%.1f", mv)
		}
		var latVal, lonVal, depthKm float64
		hasCoords := false
		hasDepth := false
		depthStr := "-"
		if geom, okG := fm["geometry"].(map[string]any); okG {
			if coords, okC := geom["coordinates"].([]any); okC && len(coords) >= 2 {
				if lat, lon, valid := wave2cScienceValidateCoords(coords[1], coords[0]); valid {
					latVal = lat
					lonVal = lon
					hasCoords = true
				}
				if len(coords) >= 3 {
					if d, okD := wave2cScienceParseFloat(coords[2]); okD && d >= -10 && d <= 800 {
						depthKm = d
						hasDepth = true
						depthStr = fmt.Sprintf("%.1f", d)
					}
				}
			}
		}
		if place == "" && evTitle == "" && evID == "" {
			continue
		}
		rec := map[string]any{
			"source": "usgs-earthquakes",
		}
		if evID != "" {
			rec["id"] = evID
		}
		if hasMag {
			rec["mag"] = magVal
		}
		if magType != "" {
			rec["magType"] = magType
		}
		if place != "" {
			rec["place"] = place
		}
		if isoTime != "" {
			rec["time"] = isoTime
		}
		if status != "" {
			rec["status"] = status
		}
		if hasCoords {
			rec["lat"] = latVal
			rec["lon"] = lonVal
		}
		if hasDepth {
			rec["depthKm"] = depthKm
		}
		if evURL := SanitizeSchemaHTTPSURL(jsonScalarToString(props["url"]), origURL); evURL != "" {
			rec["url"] = evURL
			wave2cScienceAddLink(&links, seen, evURL, origURL)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cScienceFirstNonEmpty(magStr, "-"),
			wave2cScienceFirstNonEmpty(place, evTitle, "-"),
			depthStr,
			wave2cScienceFirstNonEmpty(isoTime, "-"),
			wave2cScienceFirstNonEmpty(evID, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	totalCount := len(featureList)
	feedTitle := ""
	if meta, okM := obj["metadata"].(map[string]any); okM {
		feedTitle = wave2cSciencePlain(meta["title"], 200)
		if c, okC := wave2cScienceParseFloat(meta["count"]); okC && int(c) > totalCount {
			totalCount = int(c)
		}
	}
	title := wave2cScienceFirstNonEmpty(feedTitle, "USGS Earthquakes")
	if isSingleFeature {
		if p, _ := recs[0]["place"].(string); p != "" {
			title = fmt.Sprintf("USGS Earthquake — %s", p)
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Events**: %d of %d", len(recs), totalCount),
		"## Earthquakes\n\n" + formatDeclarativeGFMTable([]string{"Mag", "Place", "Depth (km)", "Time (UTC)", "Event ID"}, rows),
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: latestISO,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2cScienceIntPtr(totalCount),
		Returned:      wave2cScienceIntPtr(len(recs)),
		Truncated:     wave2cScienceBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #107 NASA APIs (APOD, NeoWs, EPIC, NASA Images) JSON Formatter ────────────────────────────────

func wave2cScienceFormatNasaApisJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	// 1. Top-level array (EPIC or APOD range)
	if arr, isArr := parsed.([]any); isArr {
		if len(arr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, item := range arr {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM || wave2cScienceIsGenericError(m) {
				continue
			}
			// EPIC entry
			if ident := wave2cSciencePlain(m["identifier"], 64); ident != "" {
				caption := wave2cSciencePlain(m["caption"], 200)
				img := wave2cSciencePlain(m["image"], 120)
				dt := wave2cScienceNormalizeDate(jsonScalarToString(m["date"]))
				rec := map[string]any{
					"source":     "nasa-apis",
					"kind":       "epic",
					"identifier": ident,
				}
				if caption != "" {
					rec["caption"] = caption
				}
				if img != "" {
					rec["image"] = img
				}
				if dt != "" {
					rec["date"] = dt
				}
				recs = append(recs, rec)
				rows = append(rows, []string{ident, wave2cScienceFirstNonEmpty(dt, "-"), wave2cScienceFirstNonEmpty(img, "-"), wave2cScienceFirstNonEmpty(caption, "-")})
				continue
			}
			// APOD item
			if title := wave2cSciencePlain(m["title"], 200); title != "" {
				dt := wave2cScienceNormalizeDate(jsonScalarToString(m["date"]))
				mediaType := wave2cSciencePlain(m["media_type"], 32)
				imgURL := SanitizeSchemaHTTPSURL(jsonScalarToString(m["url"]), origURL)
				rec := map[string]any{
					"source": "nasa-apis",
					"kind":   "apod",
					"title":  title,
				}
				if dt != "" {
					rec["date"] = dt
				}
				if mediaType != "" {
					rec["mediaType"] = mediaType
				}
				if imgURL != "" {
					rec["url"] = imgURL
					wave2cScienceAddLink(&links, seen, imgURL, origURL)
				}
				recs = append(recs, rec)
				rows = append(rows, []string{wave2cScienceFirstNonEmpty(dt, "-"), title, wave2cScienceFirstNonEmpty(mediaType, "-")})
			}
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "NASA API Imagery"
		headers := []string{"Date", "Title", "Media Type"}
		if recs[0]["kind"] == "epic" {
			title = "NASA EPIC Earth Polychromatic Imagery"
			headers = []string{"Identifier", "Date", "Image", "Caption"}
		}
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Returned**: %d of %d items", len(recs), len(arr)),
			"## Items\n\n" + formatDeclarativeGFMTable(headers, rows),
		}
		truncated := len(arr) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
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

	// 2. APOD single object
	if apTitle := wave2cSciencePlain(obj["title"], 240); apTitle != "" && (obj["explanation"] != nil || obj["media_type"] != nil) {
		dt := wave2cScienceNormalizeDate(jsonScalarToString(obj["date"]))
		expl := wave2cSciencePlain(obj["explanation"], 2500)
		mediaType := wave2cSciencePlain(obj["media_type"], 32)
		copyright := wave2cSciencePlain(obj["copyright"], 120)
		u := SanitizeSchemaHTTPSURL(jsonScalarToString(obj["url"]), origURL)
		hd := SanitizeSchemaHTTPSURL(jsonScalarToString(obj["hdurl"]), origURL)
		var bullets []string
		if dt != "" {
			bullets = append(bullets, "- **Date**: "+dt)
		}
		if mediaType != "" {
			bullets = append(bullets, "- **Media Type**: `"+mediaType+"`")
		}
		if copyright != "" {
			bullets = append(bullets, "- **Copyright**: "+copyright)
		}
		if u != "" {
			bullets = append(bullets, "- **URL**: "+u)
		}
		if hd != "" {
			bullets = append(bullets, "- **HD URL**: "+hd)
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(apTitle)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if expl != "" {
			blocks = append(blocks, "## Explanation\n\n"+escapeDeclMarkdownBrackets(expl))
		}
		var links []string
		seen := make(map[string]bool)
		wave2cScienceAddLink(&links, seen, u, origURL)
		wave2cScienceAddLink(&links, seen, hd, origURL)
		rec := map[string]any{
			"source": "nasa-apis",
			"kind":   "apod",
			"title":  apTitle,
		}
		if dt != "" {
			rec["date"] = dt
		}
		if mediaType != "" {
			rec["mediaType"] = mediaType
		}
		if u != "" {
			rec["url"] = u
		}
		return &DeclarativeFormattedDoc{
			Title:         apTitle,
			Description:   sliceRunesMax(expl, 260),
			Author:        copyright,
			PublishedTime: dt,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       []map[string]any{rec},
			Total:         wave2cScienceIntPtr(1),
			Returned:      wave2cScienceIntPtr(1),
			Truncated:     wave2cScienceBoolPtr(false),
		}, true
	}

	// 3. NeoWs (/neo/rest/v1/feed/...)
	if neoMap, hasNeo := obj["near_earth_objects"].(map[string]any); hasNeo && len(neoMap) > 0 {
		dates := make([]string, 0, len(neoMap))
		for dk := range neoMap {
			dates = append(dates, dk)
		}
		sort.Strings(dates)

		totalCount := 0
		if ec, okEC := wave2cScienceParseFloat(obj["element_count"]); okEC && int(ec) > 0 {
			totalCount = int(ec)
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		counted := 0
		for _, dk := range dates {
			arr, okArr := neoMap[dk].([]any)
			if !okArr {
				continue
			}
			counted += len(arr)
			for _, item := range arr {
				if len(recs) >= wave2cScienceMaxRecords {
					continue
				}
				nm, okNM := item.(map[string]any)
				if !okNM {
					continue
				}
				nid := wave2cSciencePlain(nm["id"], 32)
				name := wave2cSciencePlain(nm["name"], 120)
				if nid == "" && name == "" {
					continue
				}
				haz := false
				if b, okB := nm["is_potentially_hazardous_asteroid"].(bool); okB {
					haz = b
				}
				magH := ""
				if mh, okMH := wave2cScienceParseFloat(nm["absolute_magnitude_h"]); okMH {
					magH = fmt.Sprintf("%.2f", mh)
				}
				missKm := ""
				appDate := wave2cScienceNormalizeDate(dk)
				if caArr, okCA := nm["close_approach_data"].([]any); okCA && len(caArr) > 0 {
					if ca0, ok0 := caArr[0].(map[string]any); ok0 {
						if ad := wave2cScienceNormalizeDate(jsonScalarToString(ca0["close_approach_date"])); ad != "" {
							appDate = ad
						}
						if md, okMD := ca0["miss_distance"].(map[string]any); okMD {
							if mk, okMK := wave2cScienceParseFloat(md["kilometers"]); okMK && mk >= 0 {
								missKm = fmt.Sprintf("%.0f km", mk)
							}
						}
					}
				}
				rec := map[string]any{
					"source":    "nasa-apis",
					"kind":      "neo",
					"id":        nid,
					"name":      name,
					"hazardous": haz,
				}
				if appDate != "" {
					rec["closeApproachDate"] = appDate
				}
				if magH != "" {
					rec["absoluteMagnitudeH"] = magH
				}
				if missKm != "" {
					rec["missDistance"] = missKm
				}
				if jpl := SanitizeSchemaHTTPSURL(jsonScalarToString(nm["nasa_jpl_url"]), origURL); jpl != "" {
					rec["url"] = jpl
					wave2cScienceAddLink(&links, seen, jpl, origURL)
				}
				recs = append(recs, rec)
				hazStr := "No"
				if haz {
					hazStr = "Yes"
				}
				rows = append(rows, []string{
					wave2cScienceFirstNonEmpty(name, nid),
					wave2cScienceFirstNonEmpty(appDate, "-"),
					wave2cScienceFirstNonEmpty(magH, "-"),
					wave2cScienceFirstNonEmpty(missKm, "-"),
					hazStr,
				})
			}
		}
		if len(recs) == 0 {
			return nil, false
		}
		if counted > totalCount {
			totalCount = counted
		}
		title := "NASA Near-Earth Objects (NeoWs)"
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Returned**: %d of %d objects", len(recs), totalCount),
			"## Close Approaches\n\n" + formatDeclarativeGFMTable([]string{"Object", "Approach Date", "Abs Mag (H)", "Miss Distance", "Hazardous"}, rows),
		}
		truncated := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2cScienceIntPtr(totalCount),
			Returned:  wave2cScienceIntPtr(len(recs)),
			Truncated: wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 4. NASA Images API (collection.items[])
	if coll, okCol := obj["collection"].(map[string]any); okCol {
		items, okItems := coll["items"].([]any)
		if !okItems || len(items) == 0 {
			return nil, false
		}
		totalCount := len(items)
		if meta, okM := coll["metadata"].(map[string]any); okM {
			if th, okTH := wave2cScienceParseFloat(meta["total_hits"]); okTH && int(th) > totalCount {
				totalCount = int(th)
			}
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, item := range items {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			im, okIM := item.(map[string]any)
			if !okIM {
				continue
			}
			dataArr, _ := im["data"].([]any)
			if len(dataArr) == 0 {
				continue
			}
			d0, okD0 := dataArr[0].(map[string]any)
			if !okD0 {
				continue
			}
			nasaID := wave2cSciencePlain(d0["nasa_id"], 80)
			itTitle := wave2cSciencePlain(d0["title"], 200)
			mediaType := wave2cSciencePlain(d0["media_type"], 32)
			center := wave2cSciencePlain(d0["center"], 32)
			created := wave2cScienceNormalizeDate(jsonScalarToString(d0["date_created"]))
			if nasaID == "" && itTitle == "" {
				continue
			}
			rec := map[string]any{
				"source": "nasa-apis",
				"kind":   "image-library",
			}
			if nasaID != "" {
				rec["nasaId"] = nasaID
			}
			if itTitle != "" {
				rec["title"] = itTitle
			}
			if mediaType != "" {
				rec["mediaType"] = mediaType
			}
			if center != "" {
				rec["center"] = center
			}
			if created != "" {
				rec["dateCreated"] = created
			}
			if href := SanitizeSchemaHTTPSURL(jsonScalarToString(im["href"]), origURL); href != "" {
				rec["assetCollectionUrl"] = href
				wave2cScienceAddLink(&links, seen, href, origURL)
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(nasaID, "-"),
				wave2cScienceFirstNonEmpty(itTitle, "-"),
				wave2cScienceFirstNonEmpty(mediaType, "-"),
				wave2cScienceFirstNonEmpty(center, "-"),
				wave2cScienceFirstNonEmpty(created, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "NASA Image & Video Library Search"
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Returned**: %d of %d results", len(recs), totalCount),
			"## Media Items\n\n" + formatDeclarativeGFMTable([]string{"NASA ID", "Title", "Type", "Center", "Date"}, rows),
		}
		truncated := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2cScienceIntPtr(totalCount),
			Returned:  wave2cScienceIntPtr(len(recs)),
			Truncated: wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	return nil, false
}

// ── #108 EPA Envirofacts & ECHO JSON Formatter ────────────────────────────────────────────────────

func wave2cScienceFormatEpaEnvirofactsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	// 1. Envirofacts JSON array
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
			facID := wave2cScienceFirstNonEmpty(
				wave2cSciencePlain(m["tri_facility_id"], 64),
				wave2cSciencePlain(m["facility_id"], 64),
				wave2cSciencePlain(m["registry_id"], 64),
				wave2cSciencePlain(m["pgm_sys_id"], 64),
				wave2cSciencePlain(m["id"], 64),
			)
			facName := wave2cScienceFirstNonEmpty(
				wave2cSciencePlain(m["facility_name"], 200),
				wave2cSciencePlain(m["name"], 200),
				wave2cSciencePlain(m["parent_co_name"], 200),
			)
			city := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["city_name"], 80), wave2cSciencePlain(m["city"], 80))
			state := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["state_abbr"], 16), wave2cSciencePlain(m["state"], 16))
			zip := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["zip_code"], 16), wave2cSciencePlain(m["zip"], 16))
			addr := wave2cSciencePlain(m["street_address"], 160)
			if facID == "" && facName == "" {
				continue
			}
			rec := map[string]any{
				"source": "epa-envirofacts-echo",
			}
			if facID != "" {
				rec["facilityId"] = facID
			}
			if facName != "" {
				rec["facilityName"] = facName
			}
			if addr != "" {
				rec["streetAddress"] = addr
			}
			if city != "" {
				rec["city"] = city
			}
			if state != "" {
				rec["state"] = state
			}
			if zip != "" {
				rec["zip"] = zip
			}
			if lat, lon, okC := wave2cScienceValidateCoords(m["pref_latitude"], m["pref_longitude"]); okC {
				rec["lat"] = lat
				rec["lon"] = lon
			} else if lat, lon, okC2 := wave2cScienceValidateCoords(m["latitude83"], m["longitude83"]); okC2 {
				rec["lat"] = lat
				rec["lon"] = lon
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(facID, "-"),
				wave2cScienceFirstNonEmpty(facName, "-"),
				wave2cScienceFirstNonEmpty(city, "-"),
				wave2cScienceFirstNonEmpty(state, "-"),
				wave2cScienceFirstNonEmpty(zip, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "EPA Envirofacts Facilities"
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Returned**: %d of %d facilities", len(recs), len(arr)),
			"## Facilities\n\n" + formatDeclarativeGFMTable([]string{"Facility ID", "Facility Name", "City", "State", "ZIP"}, rows),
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

	// 2. ECHO REST envelope ({"Results": {...}})
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}
	resObj, okRes := obj["Results"].(map[string]any)
	if !okRes || resObj == nil {
		return nil, false
	}
	if errVal, hasErr := resObj["Error"]; hasErr && errVal != nil {
		return nil, false
	}
	if errMsg, hasEM := resObj["ErrorMessage"]; hasEM && wave2cSciencePlain(errMsg, 100) != "" {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	if facArr, okF := resObj["Facilities"].([]any); okF && len(facArr) > 0 {
		for _, item := range facArr {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			fm, okFM := item.(map[string]any)
			if !okFM {
				continue
			}
			fid := wave2cScienceFirstNonEmpty(wave2cSciencePlain(fm["RegistryID"], 64), wave2cSciencePlain(fm["SourceID"], 64))
			fname := wave2cSciencePlain(fm["FacName"], 200)
			city := wave2cSciencePlain(fm["FacCity"], 80)
			state := wave2cSciencePlain(fm["FacState"], 16)
			zip := wave2cSciencePlain(fm["FacZip"], 16)
			if fid == "" && fname == "" {
				continue
			}
			rec := map[string]any{
				"source":       "epa-envirofacts-echo",
				"registryId":   fid,
				"facilityName": fname,
			}
			if city != "" {
				rec["city"] = city
			}
			if state != "" {
				rec["state"] = state
			}
			if zip != "" {
				rec["zip"] = zip
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(fid, "-"),
				wave2cScienceFirstNonEmpty(fname, "-"),
				wave2cScienceFirstNonEmpty(city, "-"),
				wave2cScienceFirstNonEmpty(state, "-"),
				wave2cScienceFirstNonEmpty(zip, "-"),
			})
		}
	} else if fi, okFI := resObj["FacilityInfo"].(map[string]any); okFI {
		fid := wave2cScienceFirstNonEmpty(wave2cSciencePlain(fi["RegistryID"], 64), wave2cSciencePlain(fi["SourceID"], 64))
		fname := wave2cSciencePlain(fi["FacName"], 200)
		city := wave2cSciencePlain(fi["FacCity"], 80)
		state := wave2cSciencePlain(fi["FacState"], 16)
		zip := wave2cSciencePlain(fi["FacZip"], 16)
		if fid != "" || fname != "" {
			rec := map[string]any{
				"source":       "epa-envirofacts-echo",
				"registryId":   fid,
				"facilityName": fname,
			}
			if city != "" {
				rec["city"] = city
			}
			if state != "" {
				rec["state"] = state
			}
			if zip != "" {
				rec["zip"] = zip
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(fid, "-"),
				wave2cScienceFirstNonEmpty(fname, "-"),
				wave2cScienceFirstNonEmpty(city, "-"),
				wave2cScienceFirstNonEmpty(state, "-"),
				wave2cScienceFirstNonEmpty(zip, "-"),
			})
		}
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "EPA ECHO Facility Report"
	if len(recs) == 1 {
		if fn, _ := recs[0]["facilityName"].(string); fn != "" {
			title = fn + " — EPA ECHO"
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		"## Facilities\n\n" + formatDeclarativeGFMTable([]string{"Registry ID", "Facility", "City", "State", "ZIP"}, rows),
	}
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2cScienceIntPtr(len(recs)),
		Returned:  wave2cScienceIntPtr(len(recs)),
		Truncated: wave2cScienceBoolPtr(false),
	}, true
}

// ── #109 AirNow JSON Formatter ────────────────────────────────────────────────────────────────────

func wave2cScienceFormatAirNowJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if obj, isObj := parsed.(map[string]any); isObj {
		if wave2cScienceIsGenericError(obj) {
			return nil, false
		}
		return nil, false
	}
	arr, isArr := parsed.([]any)
	if !isArr || len(arr) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	areaTitle := ""
	latestDate := ""

	for _, item := range arr {
		if len(recs) >= wave2cScienceMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		dateObs := wave2cScienceNormalizeDate(jsonScalarToString(m["DateObserved"]))
		if dateObs == "" {
			dateObs = wave2cScienceNormalizeDate(jsonScalarToString(m["DateForecast"]))
		}
		if latestDate == "" && dateObs != "" {
			latestDate = dateObs
		}
		area := wave2cSciencePlain(m["ReportingArea"], 120)
		state := wave2cSciencePlain(m["StateCode"], 16)
		param := wave2cSciencePlain(m["ParameterName"], 32)
		tz := wave2cSciencePlain(m["LocalTimeZone"], 16)
		hr := wave2cSciencePlain(m["HourObserved"], 16)
		if areaTitle == "" && area != "" {
			areaTitle = strings.TrimSpace(strings.Trim(area+", "+state, ", "))
		}
		aqiStr := ""
		var aqiNum float64
		hasAQI := false
		if av, okAV := wave2cScienceParseFloat(m["AQI"]); okAV && av >= 0 && av <= 1000 {
			aqiNum = av
			hasAQI = true
			aqiStr = fmt.Sprintf("%.0f", av)
		}
		catName := ""
		if cat, okC := m["Category"].(map[string]any); okC {
			catName = wave2cSciencePlain(cat["Name"], 64)
		}
		if area == "" && param == "" && !hasAQI {
			continue
		}
		rec := map[string]any{
			"source": "airnow",
		}
		if dateObs != "" {
			rec["date"] = dateObs
		}
		if hr != "" {
			rec["hourObserved"] = hr
		}
		if tz != "" {
			rec["timeZone"] = tz
		}
		if area != "" {
			rec["reportingArea"] = area
		}
		if state != "" {
			rec["state"] = state
		}
		if param != "" {
			rec["parameter"] = param
		}
		if hasAQI {
			rec["aqi"] = int(math.Round(aqiNum))
		}
		if catName != "" {
			rec["category"] = catName
		}
		if lat, lon, okC := wave2cScienceValidateCoords(m["Latitude"], m["Longitude"]); okC {
			rec["lat"] = lat
			rec["lon"] = lon
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cScienceFirstNonEmpty(strings.TrimSpace(strings.Trim(area+", "+state, ", ")), "-"),
			wave2cScienceFirstNonEmpty(param, "-"),
			wave2cScienceFirstNonEmpty(aqiStr, "-"),
			wave2cScienceFirstNonEmpty(catName, "-"),
			wave2cScienceFirstNonEmpty(dateObs, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "AirNow Air Quality"
	if areaTitle != "" {
		title = "AirNow Air Quality — " + areaTitle
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d readings", len(recs), len(arr)),
		"## Air Quality Observations\n\n" + formatDeclarativeGFMTable([]string{"Area", "Parameter", "AQI", "Category", "Date"}, rows),
	}
	truncated := len(arr) > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: latestDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       recs,
		Total:         wave2cScienceIntPtr(len(arr)),
		Returned:      wave2cScienceIntPtr(len(recs)),
		Truncated:     wave2cScienceBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #110 FEMA OpenFEMA v2 JSON Formatter ──────────────────────────────────────────────────────────

func wave2cScienceFormatFemaOpenFemaJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}
	if errVal, hasErr := obj["err"]; hasErr && errVal != nil {
		return nil, false
	}

	entityName := ""
	totalCount := 0
	if meta, okM := obj["metadata"].(map[string]any); okM {
		entityName = wave2cSciencePlain(meta["entityname"], 80)
		if c, okC := wave2cScienceParseFloat(meta["count"]); okC && int(c) > 0 {
			totalCount = int(c)
		}
	}

	var rowsArr []any
	if entityName != "" {
		if arr, okArr := obj[entityName].([]any); okArr {
			rowsArr = arr
		}
	}
	if len(rowsArr) == 0 {
		keys := make([]string, 0, len(obj))
		for k := range obj {
			if k != "metadata" {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			if arr, okArr := obj[k].([]any); okArr && len(arr) > 0 {
				if entityName == "" {
					entityName = k
				}
				rowsArr = arr
				break
			}
		}
	}
	if len(rowsArr) == 0 {
		return nil, false
	}
	if len(rowsArr) > totalCount {
		totalCount = len(rowsArr)
	}

	var recs []map[string]any
	var rows [][]string
	isDisasters := strings.EqualFold(entityName, "DisasterDeclarationsSummaries")

	for _, item := range rowsArr {
		if len(recs) >= wave2cScienceMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		if isDisasters || m["disasterNumber"] != nil || m["declarationTitle"] != nil {
			isDisasters = true
			declID := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["femaDeclarationString"], 48), wave2cSciencePlain(m["disasterNumber"], 32))
			state := wave2cSciencePlain(m["state"], 16)
			incType := wave2cSciencePlain(m["incidentType"], 48)
			declTitle := wave2cSciencePlain(m["declarationTitle"], 180)
			area := wave2cSciencePlain(m["designatedArea"], 120)
			declDate := wave2cScienceNormalizeDate(jsonScalarToString(m["declarationDate"]))
			if declID == "" && declTitle == "" {
				continue
			}
			rec := map[string]any{
				"source": "fema-openfema",
				"entity": wave2cScienceFirstNonEmpty(entityName, "DisasterDeclarationsSummaries"),
			}
			if declID != "" {
				rec["declaration"] = declID
			}
			if declTitle != "" {
				rec["title"] = declTitle
			}
			if state != "" {
				rec["state"] = state
			}
			if incType != "" {
				rec["incidentType"] = incType
			}
			if area != "" {
				rec["designatedArea"] = area
			}
			if declDate != "" {
				rec["declarationDate"] = declDate
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(declID, "-"),
				wave2cScienceFirstNonEmpty(state, "-"),
				wave2cScienceFirstNonEmpty(incType, "-"),
				wave2cScienceFirstNonEmpty(declTitle, "-"),
				wave2cScienceFirstNonEmpty(declDate, "-"),
			})
			continue
		}

		// Generic OpenFEMA v2 dataset row
		id := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["id"], 64), wave2cSciencePlain(m["disasterNumber"], 32))
		label := wave2cScienceFirstNonEmpty(
			wave2cSciencePlain(m["title"], 180),
			wave2cSciencePlain(m["projectTitle"], 180),
			wave2cSciencePlain(m["name"], 180),
			wave2cSciencePlain(m["incidentType"], 120),
		)
		state := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["state"], 32), wave2cSciencePlain(m["stateCode"], 16))
		dt := wave2cScienceNormalizeDate(wave2cScienceFirstNonEmpty(jsonScalarToString(m["declarationDate"]), jsonScalarToString(m["lastRefresh"])))
		if id == "" && label == "" && state == "" {
			continue
		}
		rec := map[string]any{
			"source": "fema-openfema",
			"entity": entityName,
		}
		if id != "" {
			rec["id"] = id
		}
		if label != "" {
			rec["title"] = label
		}
		if state != "" {
			rec["state"] = state
		}
		if dt != "" {
			rec["date"] = dt
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cScienceFirstNonEmpty(id, "-"),
			wave2cScienceFirstNonEmpty(label, "-"),
			wave2cScienceFirstNonEmpty(state, "-"),
			wave2cScienceFirstNonEmpty(dt, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "OpenFEMA Dataset"
	if entityName != "" {
		title = "OpenFEMA — " + entityName
	}
	headers := []string{"ID", "Title", "State", "Date"}
	if isDisasters {
		headers = []string{"Declaration", "State", "Incident", "Title", "Date"}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d records", len(recs), totalCount),
		"## Records\n\n" + formatDeclarativeGFMTable(headers, rows),
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2cScienceIntPtr(totalCount),
		Returned:  wave2cScienceIntPtr(len(recs)),
		Truncated: wave2cScienceBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #111 National Park Service (NPS) v1 JSON Formatter ────────────────────────────────────────────

func wave2cScienceFormatNpsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}
	dataArr, okData := obj["data"].([]any)
	if !okData || len(dataArr) == 0 {
		return nil, false
	}
	totalCount := len(dataArr)
	if t, okT := wave2cScienceParseFloat(obj["total"]); okT && int(t) > totalCount {
		totalCount = int(t)
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, item := range dataArr {
		if len(recs) >= wave2cScienceMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		parkCode := wave2cSciencePlain(m["parkCode"], 16)
		name := wave2cScienceFirstNonEmpty(
			wave2cSciencePlain(m["fullName"], 200),
			wave2cSciencePlain(m["title"], 200),
			wave2cSciencePlain(m["name"], 200),
		)
		desig := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["designation"], 80), wave2cSciencePlain(m["category"], 80))
		states := wave2cSciencePlain(m["states"], 48)
		desc := wave2cSciencePlain(m["description"], 360)
		itemID := wave2cSciencePlain(m["id"], 64)
		if name == "" && parkCode == "" {
			continue
		}
		rec := map[string]any{
			"source": "nps",
		}
		if itemID != "" {
			rec["id"] = itemID
		}
		if parkCode != "" {
			rec["parkCode"] = parkCode
		}
		if name != "" {
			rec["name"] = name
		}
		if desig != "" {
			rec["designation"] = desig
		}
		if states != "" {
			rec["states"] = states
		}
		if desc != "" && len(dataArr) <= 3 {
			rec["description"] = desc
		}
		if lat, lon, okC := wave2cScienceValidateCoords(m["latitude"], m["longitude"]); okC {
			rec["lat"] = lat
			rec["lon"] = lon
		} else if ll := strings.ToLower(jsonScalarToString(m["latLong"])); ll != "" {
			if match := wave2cScienceRxLatLonPair.FindStringSubmatch(ll); len(match) == 3 {
				if lat, lon, okC2 := wave2cScienceValidateCoords(match[1], match[2]); okC2 {
					rec["lat"] = lat
					rec["lon"] = lon
				}
			}
		}
		if u := SanitizeSchemaHTTPSURL(jsonScalarToString(m["url"]), origURL); u != "" {
			rec["url"] = u
			wave2cScienceAddLink(&links, seen, u, origURL)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cScienceFirstNonEmpty(parkCode, "-"),
			wave2cScienceFirstNonEmpty(name, "-"),
			wave2cScienceFirstNonEmpty(desig, "-"),
			wave2cScienceFirstNonEmpty(states, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "National Park Service Results"
	if len(recs) == 1 {
		if n, _ := recs[0]["name"].(string); n != "" {
			title = n
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d records", len(recs), totalCount),
		"## Parks & Records\n\n" + formatDeclarativeGFMTable([]string{"Park Code", "Name", "Designation", "States"}, rows),
	}
	if len(dataArr) == 1 {
		if m0, ok0 := dataArr[0].(map[string]any); ok0 {
			if desc := wave2cSciencePlain(m0["description"], 1200); desc != "" {
				blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBrackets(desc))
			}
		}
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cScienceIntPtr(totalCount),
		Returned:  wave2cScienceIntPtr(len(recs)),
		Truncated: wave2cScienceBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #112 Recreation.gov RIDB v1 JSON Formatter ────────────────────────────────────────────────────

func wave2cScienceFormatRidbJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}
	// Reject {"message":"Forbidden"} / {"Message":"..."} without payload
	if msg := wave2cScienceFirstNonEmpty(wave2cSciencePlain(obj["message"], 120), wave2cSciencePlain(obj["Message"], 120)); msg != "" && obj["RECDATA"] == nil && obj["FacilityID"] == nil && obj["RecAreaID"] == nil {
		return nil, false
	}

	var items []any
	totalCount := 0
	if recData, hasRecData := obj["RECDATA"].([]any); hasRecData {
		if len(recData) == 0 {
			return nil, false
		}
		items = recData
		totalCount = len(recData)
		if md, okMD := obj["METADATA"].(map[string]any); okMD {
			if res, okR := md["RESULTS"].(map[string]any); okR {
				if tc, okTC := wave2cScienceParseFloat(res["TOTAL_COUNT"]); okTC && int(tc) > totalCount {
					totalCount = int(tc)
				}
			}
		}
	} else if obj["FacilityID"] != nil || obj["RecAreaID"] != nil || obj["CampsiteID"] != nil {
		items = []any{obj}
		totalCount = 1
	} else {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, item := range items {
		if len(recs) >= wave2cScienceMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		id := wave2cScienceFirstNonEmpty(
			wave2cSciencePlain(m["FacilityID"], 32),
			wave2cSciencePlain(m["RecAreaID"], 32),
			wave2cSciencePlain(m["CampsiteID"], 32),
		)
		name := wave2cScienceFirstNonEmpty(
			wave2cSciencePlain(m["FacilityName"], 200),
			wave2cSciencePlain(m["RecAreaName"], 200),
			wave2cSciencePlain(m["CampsiteName"], 200),
		)
		kind := wave2cScienceFirstNonEmpty(
			wave2cSciencePlain(m["FacilityTypeDescription"], 64),
			wave2cSciencePlain(m["CampsiteType"], 64),
			"Recreation Area",
		)
		descRaw := wave2cScienceFirstNonEmpty(jsonScalarToString(m["FacilityDescription"]), jsonScalarToString(m["RecAreaDescription"]))
		desc := SanitizeSchemaPlainField(stripTagsInlineLinear(descRaw), 600)
		if id == "" && name == "" {
			continue
		}
		rec := map[string]any{
			"source": "recreation-gov-ridb",
			"id":     id,
			"name":   name,
			"type":   kind,
		}
		if b, okB := m["Reservable"].(bool); okB {
			rec["reservable"] = b
		}
		if lat, lon, okC := wave2cScienceValidateCoords(m["FacilityLatitude"], m["FacilityLongitude"]); okC {
			rec["lat"] = lat
			rec["lon"] = lon
		} else if lat, lon, okC2 := wave2cScienceValidateCoords(m["RecAreaLatitude"], m["RecAreaLongitude"]); okC2 {
			rec["lat"] = lat
			rec["lon"] = lon
		}
		if desc != "" && len(items) == 1 {
			rec["description"] = desc
		}
		if m["FacilityID"] != nil && id != "" {
			wave2cScienceAddLink(&links, seen, "https://www.recreation.gov/camping/campgrounds/"+url.PathEscape(id), origURL)
		}
		recs = append(recs, rec)
		resStr := "-"
		if b, okB := m["Reservable"].(bool); okB {
			if b {
				resStr = "Yes"
			} else {
				resStr = "No"
			}
		}
		rows = append(rows, []string{
			wave2cScienceFirstNonEmpty(id, "-"),
			wave2cScienceFirstNonEmpty(name, "-"),
			kind,
			resStr,
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "Recreation.gov RIDB Facilities"
	if len(recs) == 1 {
		if n, _ := recs[0]["name"].(string); n != "" {
			title = n
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d records", len(recs), totalCount),
		"## Facilities\n\n" + formatDeclarativeGFMTable([]string{"ID", "Name", "Type", "Reservable"}, rows),
	}
	if len(items) == 1 {
		if d, _ := recs[0]["description"].(string); d != "" {
			blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBrackets(d))
		}
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cScienceIntPtr(totalCount),
		Returned:  wave2cScienceIntPtr(len(recs)),
		Truncated: wave2cScienceBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #113 USFS & BLM Trails ArcGIS FeatureServer/MapServer JSON Formatter ──────────────────────────

func wave2cScienceFormatUsfsBlmTrailsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}

	// 1. ArcGIS /query feature results
	if features, hasFeat := obj["features"].([]any); hasFeat {
		if len(features) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, item := range features {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			fm, okFM := item.(map[string]any)
			if !okFM {
				continue
			}
			attrs, okA := fm["attributes"].(map[string]any)
			if !okA || len(attrs) == 0 {
				continue
			}
			name := wave2cScienceFirstNonEmpty(
				wave2cSciencePlain(attrs["trail_name"], 200),
				wave2cSciencePlain(attrs["TRAIL_NAME"], 200),
				wave2cSciencePlain(attrs["RecAreaName"], 200),
				wave2cSciencePlain(attrs["ROUTE_NAME"], 200),
				wave2cSciencePlain(attrs["NAME"], 200),
				wave2cSciencePlain(attrs["name"], 200),
			)
			code := wave2cScienceFirstNonEmpty(
				wave2cSciencePlain(attrs["trail_no"], 64),
				wave2cSciencePlain(attrs["TRAIL_NO"], 64),
				wave2cSciencePlain(attrs["RecAreaID"], 64),
				wave2cSciencePlain(attrs["ROUTE_ID"], 64),
				wave2cSciencePlain(attrs["OBJECTID"], 32),
			)
			kind := wave2cScienceFirstNonEmpty(
				wave2cSciencePlain(attrs["trail_type"], 80),
				wave2cSciencePlain(attrs["PLAN_ROUTE_DSGNTN"], 80),
				wave2cSciencePlain(attrs["ActivityNames"], 120),
				wave2cSciencePlain(attrs["trail_class"], 64),
			)
			admin := wave2cScienceFirstNonEmpty(
				wave2cSciencePlain(attrs["admin_org"], 80),
				wave2cSciencePlain(attrs["managing_org"], 80),
				wave2cSciencePlain(attrs["State"], 32),
				wave2cSciencePlain(attrs["ADMIN_ST"], 32),
			)
			surface := wave2cScienceFirstNonEmpty(
				wave2cSciencePlain(attrs["trail_surface"], 64),
				wave2cSciencePlain(attrs["StayLimit"], 64),
			)
			length := wave2cSciencePlain(attrs["segment_length"], 32)
			if name == "" && code == "" {
				continue
			}
			rec := map[string]any{
				"source": "usfs-blm-trails",
				"kind":   "feature",
			}
			if code != "" {
				rec["id"] = code
			}
			if name != "" {
				rec["name"] = name
			}
			if kind != "" {
				rec["classification"] = kind
			}
			if admin != "" {
				rec["admin"] = admin
			}
			if surface != "" {
				rec["surface"] = surface
			}
			if length != "" {
				if lf, okLF := wave2cScienceParseFloat(length); okLF && lf >= 0 {
					rec["lengthMiles"] = lf
				}
			}
			if geom, okG := fm["geometry"].(map[string]any); okG {
				if lat, lon, okC := wave2cScienceValidateCoords(geom["y"], geom["x"]); okC {
					rec["lat"] = lat
					rec["lon"] = lon
				}
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(code, "-"),
				wave2cScienceFirstNonEmpty(name, "-"),
				wave2cScienceFirstNonEmpty(kind, "-"),
				wave2cScienceFirstNonEmpty(admin, "-"),
				wave2cScienceFirstNonEmpty(surface, length, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "USFS / BLM Trails & Recreation Features"
		if len(recs) == 1 {
			if n, _ := recs[0]["name"].(string); n != "" {
				title = n
			}
		}
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(title),
			fmt.Sprintf("- **Returned**: %d of %d features", len(recs), len(features)),
			"## Features\n\n" + formatDeclarativeGFMTable([]string{"ID", "Name", "Type / Activities", "Admin / State", "Surface / Length"}, rows),
		}
		truncated := len(features) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   recs,
			Total:     wave2cScienceIntPtr(len(features)),
			Returned:  wave2cScienceIntPtr(len(recs)),
			Truncated: wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 2. ArcGIS Layer / MapServer / FeatureServer metadata
	layerName := wave2cScienceFirstNonEmpty(
		wave2cSciencePlain(obj["name"], 200),
		wave2cSciencePlain(obj["mapName"], 200),
		wave2cSciencePlain(obj["serviceDescription"], 200),
	)
	geomType := wave2cSciencePlain(obj["geometryType"], 64)
	fieldsArr, _ := obj["fields"].([]any)
	layersArr, _ := obj["layers"].([]any)
	if layerName == "" && len(fieldsArr) == 0 && len(layersArr) == 0 {
		return nil, false
	}

	title := wave2cScienceFirstNonEmpty(layerName, "USFS / BLM ArcGIS Service")
	var bullets []string
	if geomType != "" {
		bullets = append(bullets, "- **Geometry Type**: `"+geomType+"`")
	}
	if copyTxt := wave2cSciencePlain(obj["copyrightText"], 200); copyTxt != "" {
		bullets = append(bullets, "- **Attribution**: "+copyTxt)
	}
	if maxRec := wave2cSciencePlain(obj["maxRecordCount"], 16); maxRec != "" {
		bullets = append(bullets, "- **Max Record Count**: "+maxRec)
	}

	var recs []map[string]any
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}

	if len(fieldsArr) > 0 {
		var rows [][]string
		for _, item := range fieldsArr {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			fm, okFM := item.(map[string]any)
			if !okFM {
				continue
			}
			fn := wave2cSciencePlain(fm["name"], 80)
			fa := wave2cSciencePlain(fm["alias"], 120)
			ft := strings.TrimPrefix(wave2cSciencePlain(fm["type"], 64), "esriFieldType")
			if fn == "" {
				continue
			}
			recs = append(recs, map[string]any{
				"source": "usfs-blm-trails",
				"kind":   "field",
				"name":   fn,
				"alias":  fa,
				"type":   ft,
			})
			rows = append(rows, []string{"`" + fn + "`", wave2cScienceFirstNonEmpty(fa, "-"), wave2cScienceFirstNonEmpty(ft, "-")})
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Layer Fields\n\n"+formatDeclarativeGFMTable([]string{"Field", "Alias", "Type"}, rows))
		}
	} else if len(layersArr) > 0 {
		var rows [][]string
		for _, item := range layersArr {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			lm, okLM := item.(map[string]any)
			if !okLM {
				continue
			}
			lid := wave2cSciencePlain(lm["id"], 16)
			lname := wave2cSciencePlain(lm["name"], 160)
			if lname == "" {
				continue
			}
			recs = append(recs, map[string]any{
				"source": "usfs-blm-trails",
				"kind":   "layer",
				"id":     lid,
				"name":   lname,
			})
			rows = append(rows, []string{wave2cScienceFirstNonEmpty(lid, "0"), lname})
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Sublayers\n\n"+formatDeclarativeGFMTable([]string{"ID", "Layer"}, rows))
		}
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{
			"source": "usfs-blm-trails",
			"kind":   "service",
			"name":   title,
		})
	}
	totalItems := len(fieldsArr)
	if totalItems == 0 {
		totalItems = len(layersArr)
	}
	if totalItems == 0 {
		totalItems = len(recs)
	}
	truncated := totalItems > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2cScienceIntPtr(totalItems),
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

func wave2cScienceHasNegativeURL(baseURL string) bool {
	uLower := strings.ToLower(strings.TrimSpace(baseURL))
	if uLower == "" {
		return false
	}
	if strings.Contains(uLower, "/404") ||
		strings.Contains(uLower, "/not-found") ||
		strings.Contains(uLower, "/maintenance") ||
		strings.Contains(uLower, "error=true") {
		return true
	}
	pathOnly := uLower
	if schemeIdx := strings.Index(pathOnly, "://"); schemeIdx >= 0 {
		rest := pathOnly[schemeIdx+3:]
		if slashIdx := strings.IndexByte(rest, '/'); slashIdx >= 0 {
			pathOnly = rest[slashIdx:]
		} else {
			pathOnly = "/"
		}
	}
	if cut := strings.IndexAny(pathOnly, "?#"); cut >= 0 {
		pathOnly = pathOnly[:cut]
	}
	return strings.HasSuffix(pathOnly, "/error") ||
		strings.Contains(pathOnly, "/error/") ||
		strings.HasSuffix(pathOnly, "/error.html") ||
		strings.HasSuffix(pathOnly, "/error.htm")
}

func wave2cScienceIsNegativeTitle(title string) bool {
	if title == "" {
		return false
	}
	return wave2cScienceRxNotFoundTitle.MatchString(title) ||
		wave2cScienceRxMaintTitle.MatchString(title) ||
		wave2cScienceRxErrorTitle.MatchString(title)
}

func wave2cScienceExtractTitleQuick(probe string) string {
	src := probe
	if strings.Contains(src, "<!--") {
		src = stripHtmlCommentsLinearGo(src, false)
	}
	open, ok := findOpenTagLinearDeclHTML(src, "title", nil, 0)
	if !ok {
		return ""
	}
	cStart, _, cOk := findCloseTagLinearDeclHTML(src, "title", open.openEnd)
	if !cOk || cStart < open.openEnd || cStart-open.openEnd > 512 {
		return ""
	}
	return SanitizeSchemaPlainField(stdhtml.UnescapeString(src[open.openEnd:cStart]), 256)
}

func wave2cScienceHasNegativeShell(rawHTML, baseURL string) bool {
	if len(rawHTML) == 0 || wave2cScienceHasNegativeURL(baseURL) {
		return true
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	lower := asciiLowerExtractString(probe)
	if strings.Contains(lower, "cf-browser-verification") ||
		strings.Contains(lower, "challenge-platform") ||
		strings.Contains(lower, "errors.edgesuite.net") ||
		strings.Contains(lower, "<title>access denied</title>") ||
		strings.Contains(lower, "you don't have permission to access") ||
		strings.Contains(lower, "the request could not be satisfied") ||
		strings.Contains(lower, "attention required! | cloudflare") ||
		strings.Contains(lower, "all query workers are busy") ||
		strings.Contains(lower, "invalid api key") {
		return true
	}
	if title := wave2cScienceExtractTitleQuick(probe); wave2cScienceIsNegativeTitle(title) {
		return true
	}
	// Empty SPA shell guard (React/Next/Vue/Angular + Recreation.gov recApp)
	if len(rawHTML) < 8192 &&
		(strings.Contains(lower, `<div id="root"></div>`) ||
			strings.Contains(lower, `<div id="app"></div>`) ||
			strings.Contains(lower, `<div id="__next"></div>`) ||
			strings.Contains(lower, `<app-root></app-root>`) ||
			(strings.Contains(lower, `id="recapp"`) && !strings.Contains(lower, `id="rec-sr-content"`))) &&
		!strings.Contains(lower, "<article") &&
		!strings.Contains(lower, "<table") &&
		!strings.Contains(lower, "<h1") &&
		!strings.Contains(lower, "application/ld+json") {
		return true
	}
	return false
}

func wave2cScienceExtractTableBlock(doc *HTMLDoc) (string, int) {
	if doc == nil {
		return "", 0
	}
	rows := doc.TableRows("table")
	if len(rows) < 2 {
		return "", 0
	}
	headers := rows[0]
	if len(headers) == 0 {
		return "", 0
	}
	cols := len(headers)
	if cols > 6 {
		cols = 6
	}
	cleanHdr := make([]string, cols)
	for i := 0; i < cols; i++ {
		cleanHdr[i] = SanitizeSchemaPlainField(headers[i], 80)
		if cleanHdr[i] == "" {
			cleanHdr[i] = fmt.Sprintf("Col %d", i+1)
		}
	}
	var dataRows [][]string
	for rIdx := 1; rIdx < len(rows) && len(dataRows) < wave2cScienceMaxRecords; rIdx++ {
		r := rows[rIdx]
		if len(r) == 0 {
			continue
		}
		dr := make([]string, cols)
		nonEmpty := false
		for c := 0; c < cols; c++ {
			if c < len(r) {
				dr[c] = SanitizeSchemaPlainField(r[c], 140)
				if dr[c] != "" {
					nonEmpty = true
				}
			}
		}
		if nonEmpty {
			dataRows = append(dataRows, dr)
		}
	}
	if len(dataRows) == 0 {
		return "", 0
	}
	return formatDeclarativeGFMTable(cleanHdr, dataRows), len(dataRows)
}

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
	if title == "" || wave2cScienceIsNegativeTitle(title) {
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
	tableMD, _ := wave2cScienceExtractTableBlock(doc)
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
	if title == "" || wave2cScienceIsNegativeTitle(title) {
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

func wave2cScienceExtractGenericGovHTML(rawHTML, baseURL, extractorID, source string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2cScienceMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 256)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 256)
	}
	if title == "" || wave2cScienceIsNegativeTitle(title) {
		return nil
	}
	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:description"), 1000)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 1000)
	}
	var paras []string
	seen := make(map[string]bool)
	for _, p := range doc.Select("main p, article p, p", 24) {
		txt := SanitizeSchemaPlainField(p.Text(), 900)
		if len(txt) < 20 || seen[txt] {
			continue
		}
		seen[txt] = true
		paras = append(paras, txt)
		if len(paras) >= 10 {
			break
		}
	}
	tableMD, _ := wave2cScienceExtractTableBlock(doc)
	if desc == "" && len(paras) == 0 && tableMD == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	rec := map[string]any{
		"source": source,
		"title":  title,
		"url":    baseURL,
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
