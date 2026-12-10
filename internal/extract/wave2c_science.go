package extract

import (
	"encoding/json"
	"fmt"
	"math"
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
	case "weather_gov_json":
		// DSL v2 batch 35: research-health/weather-gov twin route is pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSON("weather-gov", []byte(trimmed), origURL)
	case "openstreetmap_json":
		// DSL v2 batch 35: public-records/openstreetmap is 100% pure-data dslV2; the kept legacy mode name dispatches to it.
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
	// DSL v2 batch 35: research-health/usgs-water is 100% pure-data dslV2; the kept legacy mode name dispatches to its delimited RDB route.
	return formatAdapterDSLV2DelimitedRouteParams("usgs-water", rawBody, origURL, params)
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
