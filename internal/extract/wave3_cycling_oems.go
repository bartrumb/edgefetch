package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"strconv"
	"strings"
)

const (
	wave3CyclingMaxHTMLBytes    = 2 * 1024 * 1024
	wave3CyclingStdHTMLMaxBytes = 1 * 1024 * 1024
	wave3CyclingMaxJSONBytes    = 2 * 1024 * 1024
	wave3CyclingMaxRecords      = 25
	wave3CyclingMaxBodyChars    = 32000
)

var (
	wave3CyclingRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|403|410|429|page\s+not\s+found|not\s+found|error\s*404|404\s+error\s+page|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|403\s+forbidden|forbidden|403\s+error|warning:\s*blocked|cname\s+cross-user\s+banned|uh\s+oh!)(?:\b|$)`)
	wave3CyclingRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3CyclingRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:400|401|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|404\s+error\s+page|(?:400|401|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:400|401|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3CyclingRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|99\s*spokes|geometry\s*geeks|ul\s*product\s*iq|saferproducts)$`)
	wave3CyclingRxHTMLTag       = newLazyRegexp(`<[^>]+>`)
	wave3CyclingRxSpaceCollapse = newLazyRegexp(`[ \t\r\n]+`)
	wave3CyclingRxISODate       = newLazyRegexp(`^(\d{4})-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])(?:$|T\d{2}:\d{2}| \d{2}:\d{2})`)
	wave3CyclingRxNextData      = newLazyRegexp(`(?is)<script\b[^>]*\bid\s*=\s*["']__NEXT_DATA__["'][^>]*>(.*?)</script>`)
	wave3CyclingRxPriceNum      = newLazyRegexp(`(?:USD|CAD|EUR|GBP|AUD|\$|€|£)?\s*([0-9][0-9,]*(?:\.[0-9]{1,2})?)`)
	wave3CyclingRxBatteryWh     = newLazyRegexp(`(?i)\b(\d{3,4}(?:\.\d+)?)\s*Wh\b`)
	wave3CyclingRxMotorWatts    = newLazyRegexp(`(?i)\b(\d{3,4})\s*W\b(?:\s*(?:motor|hub|mid-?drive|Bosch|Shimano|Bafang))?|\b(Bosch\s+[A-Za-z0-9 +\-]{2,40}|Shimano\s+(?:EP\d|STEPS\s+[A-Za-z0-9]+)|Bafang\s+[A-Za-z0-9 \-]+|Brose\s+[A-Za-z0-9 \-]+)`)
	wave3CyclingRxTorqueNm      = newLazyRegexp(`(?i)\b(\d{2,3})\s*Nm\b`)
	wave3CyclingRxPayloadCap    = newLazyRegexp(`(?i)(?:GVWR|gross\s+vehicle\s+weight(?:\s+rating)?|max(?:imum)?\s+(?:payload|load|capacity|weight)|payload(?:\s+capacity)?|cargo\s+capacity)\s*[:\-]?\s*(\d{2,4}\s*(?:kg|lbs?|pounds))`)
	wave3CyclingRxEbikeClass    = newLazyRegexp(`(?i)\b(Class\s*[123](?:\s*/\s*[123])?)\b`)
	wave3CyclingRxULStandard    = newLazyRegexp(`(?i)\b((?:ANSI/CAN/)?UL\s*(?:2849|2271|2272|2580|1642|2054|94))\b`)
	wave3CyclingRxULFileNum     = newLazyRegexp(`\b(E\d{5,7})\b`)
	wave3CyclingRxULCCN         = newLazyRegexp(`(?i)\b(?:CCN|Category\s*Control\s*Number)\s*[:\-]?\s*([A-Z]{4}\d?)\b`)
	wave3CyclingRxStatuteCite   = newLazyRegexp(`(?i)\b(Minn\.\s*Stat\.\s*§?\s*\d+\.\d+|RCW\s+\d+\.\d+\.\d+|C\.R\.S\.?\s*§?\s*\d+-\d+-\d+|Cal\.\s*Veh\.\s*Code\s*§?\s*\d+(?:\.\d+)?|\d+\s+U\.S\.C\.\s*§?\s*\d+|16\s+CFR\s+(?:Part\s+)?\d+)\b`)
	wave3CyclingRxStateName     = newLazyRegexp(`\b(Alabama|Alaska|Arizona|Arkansas|California|Colorado|Connecticut|Delaware|Florida|Georgia|Hawaii|Idaho|Illinois|Indiana|Iowa|Kansas|Kentucky|Louisiana|Maine|Maryland|Massachusetts|Michigan|Minnesota|Mississippi|Missouri|Montana|Nebraska|Nevada|New Hampshire|New Jersey|New Mexico|New York|North Carolina|North Dakota|Ohio|Oklahoma|Oregon|Pennsylvania|Rhode Island|South Carolina|South Dakota|Tennessee|Texas|Utah|Vermont|Virginia|Washington|West Virginia|Wisconsin|Wyoming)\b`)
)

// registerBuiltinHTMLModesWave3CyclingOems registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3CyclingOems() {
	registerWave3CyclingOEMsHTMLModes()
}

// RegisterWave3CyclingOEMsHTMLModes registers all Category O2 HTML modes (#350-#358) lazily.
func RegisterWave3CyclingOEMsHTMLModes() {
	registerWave3CyclingOEMsHTMLModes()
}

func registerWave3CyclingOEMsHTMLModes() {
	for _, mode := range []string{
		"cargo_ebike_oems_html",
		"us_ebike_oems_html",
		"qbp_frame_brands_html",
		"mtb_geometry_brands_html",
		"geometrygeeks_99spokes_html",
		"sheldon_brown_html",
		"ul_product_iq_html",
		"e_bike_state_laws_html",
		"cpsc_ebike_incidents_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3CyclingOEMsRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3CyclingOEMsHTMLMode reports whether mode is one of the 9 Category O2 HTML modes (#350-#358).
func IsWave3CyclingOEMsHTMLMode(mode string) bool {
	switch mode {
	case "cargo_ebike_oems_html",
		"us_ebike_oems_html",
		"qbp_frame_brands_html",
		"mtb_geometry_brands_html",
		"geometrygeeks_99spokes_html",
		"sheldon_brown_html",
		"ul_product_iq_html",
		"e_bike_state_laws_html",
		"cpsc_ebike_incidents_html":
		return true
	default:
		return false
	}
}

// IsWave3CyclingOEMsJSONMode reports whether mode is handled by Category O2 JSON formatters (`cpsc_ebike_incidents_json`).
func IsWave3CyclingOEMsJSONMode(mode string) bool {
	return mode == "cpsc_ebike_incidents_json"
}

func wave3CyclingDefaultExtractorID(mode string) string {
	switch mode {
	case "cargo_ebike_oems_html":
		return "cargo-ebike-oems"
	case "us_ebike_oems_html":
		return "us-ebike-oems"
	case "qbp_frame_brands_html":
		return "qbp-frame-brands"
	case "mtb_geometry_brands_html":
		return "mtb-geometry-brands"
	case "geometrygeeks_99spokes_html":
		return "geometrygeeks-99spokes"
	case "sheldon_brown_html":
		return "sheldon-brown"
	case "ul_product_iq_html":
		return "ul-product-iq"
	case "e_bike_state_laws_html":
		return "e-bike-state-laws"
	case "cpsc_ebike_incidents_html", "cpsc_ebike_incidents_json":
		return "cpsc-ebike-incidents"
	default:
		return ""
	}
}

// Wave3CyclingOEMsRunHTML executes a Category O2 HTML extractor and returns DeclarativePostFetchResult.
func Wave3CyclingOEMsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3CyclingOEMsHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	maxHTML := wave3CyclingStdHTMLMaxBytes
	switch mode {
	case "cargo_ebike_oems_html", "us_ebike_oems_html", "qbp_frame_brands_html", "mtb_geometry_brands_html", "e_bike_state_laws_html":
		maxHTML = wave3CyclingMaxHTMLBytes
	}
	if len(rawHTML) > maxHTML {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, maxHTML)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	probeLower := asciiLowerExtractString(probe)
	urlLower := asciiLowerExtractString(baseURL)

	if !wave3CyclingMatchesModePrefilter(mode, rawHTML, probeLower, urlLower) {
		return nil
	}
	if wave3CyclingHasNegativeShell(mode, rawHTML, probeLower, urlLower) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3CyclingDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "cargo_ebike_oems_html":
		res = wave3CyclingExtractCargoOEMHTML(rawHTML, baseURL, extractorID)
	case "us_ebike_oems_html":
		res = wave3CyclingExtractUSEbikeOEMHTML(rawHTML, baseURL, extractorID)
	case "qbp_frame_brands_html":
		res = wave3CyclingExtractQBPFrameHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	case "mtb_geometry_brands_html":
		res = wave3CyclingExtractMTBGeometryHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	case "geometrygeeks_99spokes_html":
		res = wave3CyclingExtractGeometryGeeks99SpokesHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	case "sheldon_brown_html":
		res = wave3CyclingExtractSheldonBrownHTML(rawHTML, baseURL, extractorID)
	case "ul_product_iq_html":
		res = wave3CyclingExtractULProductIQHTML(rawHTML, baseURL, extractorID)
	case "e_bike_state_laws_html":
		res = wave3CyclingExtractEBikeStateLawsHTML(rawHTML, baseURL, urlLower, extractorID)
	case "cpsc_ebike_incidents_html":
		res = wave3CyclingExtractCPSCPublicSearchHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3CyclingFinalizePostFetch(res)
}

// RunWave3CyclingOEMsHTMLMode executes a Category O2 HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3CyclingOEMsHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3CyclingOEMsRunHTML(mode, rawHTML, baseURL, wave3CyclingDefaultExtractorID(mode))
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

// FormatWave3CyclingOEMsJSONDoc formats a Category O2 JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3CyclingOEMsJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return formatWave3CyclingOEMsJSON(mode, raw, params, origURL)
}

func formatWave3CyclingOEMsJSON(mode string, raw []byte, _ map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3CyclingOEMsJSONMode(mode) || len(raw) == 0 || len(raw) > wave3CyclingMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '[' && trimmed[0] != '{') {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(trimmed)
	if !ok || parsed == nil {
		return nil, false
	}
	doc, handled := wave3CyclingFormatCPSCIncidentsJSON(parsed, origURL)
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3CyclingFinalizeDoc(doc), true
}

// FormatWave3CyclingOEMsJSONMode formats a Category O2 JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3CyclingOEMsJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := formatWave3CyclingOEMsJSON(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// ── Prefilters & Shared Negative-Shell Guards ───────────────────────────────────────────────────

func wave3CyclingMatchesModePrefilter(mode, rawHTML, probeLower, urlLower string) bool {
	switch mode {
	case "cargo_ebike_oems_html":
		return strings.Contains(urlLower, "yubabikes.com") ||
			strings.Contains(urlLower, "xtracycle.com") ||
			strings.Contains(urlLower, "ternbicycles.com") ||
			strings.Contains(urlLower, "r-m.de") ||
			strings.Contains(probeLower, "yuba") ||
			strings.Contains(probeLower, "xtracycle") ||
			strings.Contains(probeLower, "tern") ||
			strings.Contains(probeLower, "riese") ||
			strings.Contains(probeLower, "payload") ||
			strings.Contains(probeLower, "gvwr") ||
			hasJSONLDScriptToken(probeLower) ||
			strings.Contains(probeLower, "<table")
	case "us_ebike_oems_html":
		return strings.Contains(urlLower, "gazellebikes.com") ||
			strings.Contains(urlLower, "electra.trekbikes.com") ||
			strings.Contains(urlLower, "bennobikes.com") ||
			strings.Contains(urlLower, "pedegoelectricbikes.com") ||
			strings.Contains(urlLower, "serial1.com") ||
			strings.Contains(probeLower, "gazelle") ||
			strings.Contains(probeLower, "electra") ||
			strings.Contains(probeLower, "benno") ||
			strings.Contains(probeLower, "pedego") ||
			strings.Contains(probeLower, "serial 1") ||
			strings.Contains(probeLower, "serial1") ||
			hasJSONLDScriptToken(probeLower)
	case "qbp_frame_brands_html":
		return strings.Contains(urlLower, "surlybikes.com") ||
			strings.Contains(urlLower, "salsacycles.com") ||
			strings.Contains(urlLower, "allcitycycles.com") ||
			strings.Contains(urlLower, "retiredbrandresources.com") ||
			strings.Contains(probeLower, "surly") ||
			strings.Contains(probeLower, "salsa") ||
			strings.Contains(probeLower, "all-city") ||
			hasJSONLDScriptToken(probeLower) ||
			strings.Contains(probeLower, "<table")
	case "mtb_geometry_brands_html":
		return strings.Contains(urlLower, "yeticycles.com") ||
			strings.Contains(urlLower, "ibiscycles.com") ||
			strings.Contains(urlLower, "pivotcycles.com") ||
			strings.Contains(urlLower, "transitionbikes.com") ||
			strings.Contains(urlLower, "revelbikes.com") ||
			strings.Contains(probeLower, "__nuxt") ||
			strings.Contains(probeLower, "reach") ||
			strings.Contains(probeLower, "stack") ||
			strings.Contains(probeLower, "wheelbase") ||
			hasJSONLDScriptToken(probeLower) ||
			strings.Contains(probeLower, "<table")
	case "geometrygeeks_99spokes_html":
		return strings.Contains(urlLower, "geometrygeeks.bike") ||
			strings.Contains(urlLower, "99spokes.com") ||
			strings.Contains(probeLower, "bike-geometry-table") ||
			strings.Contains(probeLower, "geometry geeks") ||
			strings.Contains(probeLower, "99 spokes") ||
			strings.Contains(probeLower, "99spokes") ||
			strings.Contains(probeLower, "__next_data__")
	case "sheldon_brown_html":
		return strings.Contains(urlLower, "sheldonbrown.com") ||
			strings.Contains(probeLower, "sheldon brown") ||
			strings.Contains(probeLower, "<table") ||
			strings.Contains(probeLower, "<dl")
	case "ul_product_iq_html":
		return strings.Contains(urlLower, "iq.ul.com") ||
			strings.Contains(urlLower, "productiq.ulprospector.com") ||
			strings.Contains(urlLower, "iq.ulprospector.com") ||
			strings.Contains(probeLower, "ul iq") ||
			strings.Contains(probeLower, "product iq") ||
			strings.Contains(probeLower, "ul 2849") ||
			strings.Contains(probeLower, "ul 2271")
	case "e_bike_state_laws_html":
		return strings.Contains(urlLower, "ncsl.org") ||
			strings.Contains(urlLower, "revisor.mn.gov") ||
			strings.Contains(urlLower, "app.leg.wa.gov") ||
			strings.Contains(urlLower, "content.leg.colorado.gov") ||
			strings.Contains(urlLower, "leg.colorado.gov") ||
			strings.Contains(probeLower, "electric bicycle") ||
			strings.Contains(probeLower, "e-bike") ||
			strings.Contains(probeLower, "ncsl")
	case "cpsc_ebike_incidents_html":
		return strings.Contains(urlLower, "saferproducts.gov") ||
			strings.Contains(probeLower, "saferproducts") ||
			strings.Contains(probeLower, "incident") ||
			strings.Contains(probeLower, "<table")
	default:
		return false
	}
}

func wave3CyclingIsNegativeURL(urlLower string) bool {
	if urlLower == "" {
		return false
	}
	if strings.Contains(urlLower, "/404") ||
		strings.Contains(urlLower, "/not-found") ||
		strings.Contains(urlLower, "/page-not-found") ||
		strings.Contains(urlLower, "/404-error-page") ||
		strings.Contains(urlLower, "/maintenance") ||
		strings.Contains(urlLower, "error=true") ||
		strings.Contains(urlLower, "error=1") {
		return true
	}
	pathOnly := urlLower
	if idx := strings.Index(pathOnly, "://"); idx >= 0 {
		rest := pathOnly[idx+3:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			pathOnly = rest[slash:]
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
		strings.HasSuffix(pathOnly, "/error.htm") ||
		strings.HasSuffix(pathOnly, "/error.aspx") ||
		strings.HasSuffix(pathOnly, "/login") ||
		strings.Contains(pathOnly, "/login/")
}

func wave3CyclingIsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave3CyclingRxNotFoundTitle.MatchString(t) ||
		wave3CyclingRxMaintTitle.MatchString(t) ||
		wave3CyclingRxErrorTitle.MatchString(t)
}

func wave3CyclingIsGenericTitle(title string) bool {
	return wave3CyclingRxGenericTitle.MatchString(strings.TrimSpace(title))
}

func wave3CyclingHasNegativeShell(mode, rawHTML, probeLower, urlLower string) bool {
	if wave3CyclingIsNegativeURL(urlLower) {
		return true
	}
	for _, marker := range []string{
		"cf-browser-verification",
		"cf-mitigated",
		"_cf_chl_opt",
		"cf_chl_opt",
		"attention required! | cloudflare",
		"sorry, you have been blocked",
		"you have been blocked",
		"<title>just a moment...</title>",
		"warning: blocked - ul prospector",
		"cname cross-user banned",
		"errors.edgesuite.net",
		"error from cloudfront",
		"the request could not be satisfied",
		"you don't have permission to access",
		"the requested url was rejected",
		"your support id is",
		"geo.captcha-delivery.com",
		"captcha-delivery.com",
		"vercel security checkpoint",
		"failed to verify your browser",
		"scheduled maintenance",
		"down for maintenance",
		"site is currently under maintenance",
		"temporarily unavailable",
		"no http resource was found",
		"404 error page",
	} {
		if strings.Contains(probeLower, marker) {
			return true
		}
	}
	title := extractTitleLinearQuick(probeLower)
	if title == "" {
		title = extractTitleLinearQuick(rawHTML)
	}
	if wave3CyclingIsNegativeTitle(title) {
		return true
	}
	if canon := strings.ToLower(extractMetaContentDeclHTML(rawHTML, "og:url")); strings.HasSuffix(canon, "/404") || strings.Contains(canon, "/404?") {
		return true
	}

	rawLower := probeLower
	hasRealBodyMarkers := hasJSONLDScriptToken(rawLower) ||
		strings.Contains(rawLower, "<h1") ||
		strings.Contains(rawLower, "<article") ||
		strings.Contains(rawLower, "<table") ||
		strings.Contains(rawLower, "__next_data__") ||
		strings.Contains(rawLower, "__nuxt")
	if !hasRealBodyMarkers && len(rawHTML) > 65536 {
		tail := rawHTML[65536:]
		hasRealBodyMarkers = indexFoldASCIIExtract(tail, "<h1") >= 0 ||
			indexFoldASCIIExtract(tail, "<article") >= 0 ||
			indexFoldASCIIExtract(tail, "<table") >= 0 ||
			indexFoldASCIIExtract(tail, "application/ld+json") >= 0 ||
			indexFoldASCIIExtract(tail, "__next_data__") >= 0 ||
			indexFoldASCIIExtract(tail, "__nuxt") >= 0
	}

	if !hasRealBodyMarkers {
		if strings.Contains(rawLower, "<app-root></app-root>") ||
			wave3HasEmptyRootDivShell(rawHTML, probeLower, true) {
			return true
		}
	}
	if mode == "geometrygeeks_99spokes_html" {
		// Reject empty Next.js shell on 99spokes even if __NEXT_DATA__ tag exists without actual bike/geometry payload.
		hasEmptyNextDiv := strings.Contains(rawLower, `<div id="__next"></div>`)
		if !hasEmptyNextDiv && len(rawHTML) > 65536 {
			hasEmptyNextDiv = indexFoldASCIIExtract(rawHTML[65536:], `<div id="__next"></div>`) >= 0
		}
		if hasEmptyNextDiv {
			hasGeoPayload := strings.Contains(rawLower, "<table") ||
				strings.Contains(rawLower, "<h1") ||
				strings.Contains(rawLower, "bike-geometry-table") ||
				strings.Contains(rawLower, `"reach"`) ||
				strings.Contains(rawLower, `"geometry"`)
			if !hasGeoPayload && len(rawHTML) > 65536 {
				tail := rawHTML[65536:]
				hasGeoPayload = indexFoldASCIIExtract(tail, "<table") >= 0 ||
					indexFoldASCIIExtract(tail, "<h1") >= 0 ||
					indexFoldASCIIExtract(tail, "bike-geometry-table") >= 0 ||
					indexFoldASCIIExtract(tail, `"reach"`) >= 0 ||
					indexFoldASCIIExtract(tail, `"geometry"`) >= 0
			}
			if !hasGeoPayload {
				return true
			}
		}
	}
	return false
}

// ── Shared Extraction Utilities ─────────────────────────────────────────────────────────────────

func wave3CyclingCleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = wave3CyclingRxHTMLTag.ReplaceAllString(s, " ")
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
		if strings.IndexByte(s, '<') >= 0 {
			s = wave3CyclingRxHTMLTag.ReplaceAllString(s, " ")
		}
	}
	if !strings.ContainsAny(s, "\t\r\n") && !strings.Contains(s, "  ") {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(wave3CyclingRxSpaceCollapse.ReplaceAllString(s, " "))
}

func wave3CyclingStringVal(v any) string {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case json.Number:
		return tv.String()
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		if tv == math.Trunc(tv) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		if tv {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func wave3CyclingPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3CyclingStringVal(v), maxLen)
}

func wave3CyclingFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3CyclingNormalizeISODate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 48)
	if s == "" {
		return ""
	}
	if m := wave3CyclingRxISODate.FindStringSubmatch(s); len(m) == 4 {
		return m[1] + "-" + m[2] + "-" + m[3]
	}
	return ""
}

func wave3CyclingAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3CyclingExtractTitle(doc *HTMLDoc, rawHTML string) string {
	if doc != nil {
		if h1 := SanitizeSchemaPlainField(wave3CyclingCleanText(doc.Text("h1")), 240); h1 != "" && !wave3CyclingIsGenericTitle(h1) && !wave3CyclingIsNegativeTitle(h1) {
			return h1
		}
	}
	if og := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 240); og != "" && !wave3CyclingIsGenericTitle(og) && !wave3CyclingIsNegativeTitle(og) {
		return og
	}
	if t := SanitizeSchemaPlainField(extractTitleLinearQuick(rawHTML), 240); t != "" && !wave3CyclingIsGenericTitle(t) && !wave3CyclingIsNegativeTitle(t) {
		return t
	}
	if doc != nil {
		if h2 := SanitizeSchemaPlainField(wave3CyclingCleanText(doc.Text("h2")), 240); h2 != "" && !wave3CyclingIsGenericTitle(h2) && !wave3CyclingIsNegativeTitle(h2) {
			return h2
		}
	}
	return ""
}

func wave3CyclingExtractMetaDesc(rawHTML string) string {
	return wave3CyclingFirstNonEmpty(
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:description"), 600),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 600),
	)
}

type wave3CyclingProductJSONLD struct {
	Name         string
	Brand        string
	SKU          string
	Price        string
	Currency     string
	Availability string
	Description  string
	URL          string
}

func wave3CyclingSlimHTMLForDOM(rawHTML string, maxBytes int) string {
	slim := stripScriptsAndStylesDeclHTML(rawHTML)
	if maxBytes > 0 && len(slim) > maxBytes {
		slim = truncateUTF8SafeFullDocGo(slim, maxBytes)
	}
	return slim
}

func wave3CyclingExtractJSONLDNodes(rawHTML string) []map[string]any {
	return extractJSONLDObjectsDeclHTML(rawHTML, 24)
}

func wave3CyclingHasJSONLDType(obj map[string]any, wanted ...string) bool {
	if obj == nil {
		return false
	}
	check := func(s string) bool {
		s = strings.TrimSpace(strings.ToLower(s))
		if idx := strings.LastIndexAny(s, "/:"); idx >= 0 {
			s = s[idx+1:]
		}
		for _, w := range wanted {
			if s == strings.ToLower(w) {
				return true
			}
		}
		return false
	}
	switch t := obj["@type"].(type) {
	case string:
		return check(t)
	case []any:
		for _, item := range t {
			if s, ok := item.(string); ok && check(s) {
				return true
			}
		}
	}
	return false
}

func wave3CyclingParsePrice(raw string) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" || strings.HasPrefix(cleaned, "-") {
		return ""
	}
	m := wave3CyclingRxPriceNum.FindStringSubmatch(cleaned)
	if len(m) < 2 {
		return ""
	}
	numStr := strings.ReplaceAll(m[1], ",", "")
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || val <= 0 || val > 1000000 {
		return ""
	}
	return strconv.FormatFloat(val, 'f', 2, 64)
}

func wave3CyclingExtractProductJSONLD(nodes []map[string]any, baseURL string) *wave3CyclingProductJSONLD {
	for _, obj := range nodes {
		if !wave3CyclingHasJSONLDType(obj, "Product", "IndividualProduct", "ProductGroup", "Vehicle") {
			continue
		}
		p := &wave3CyclingProductJSONLD{
			Name:        wave3CyclingPlain(obj["name"], 240),
			SKU:         wave3CyclingPlain(obj["sku"], 80),
			Description: wave3CyclingPlain(obj["description"], 800),
			URL:         SanitizeSchemaHTTPSURL(wave3CyclingStringVal(obj["url"]), baseURL),
		}
		switch b := obj["brand"].(type) {
		case string:
			p.Brand = wave3CyclingPlain(b, 120)
		case map[string]any:
			p.Brand = wave3CyclingPlain(b["name"], 120)
		}
		extractOffer := func(om map[string]any) {
			if om == nil {
				return
			}
			if p.Price == "" {
				p.Price = wave3CyclingFirstNonEmpty(
					wave3CyclingParsePrice(wave3CyclingStringVal(om["price"])),
					wave3CyclingParsePrice(wave3CyclingStringVal(om["lowPrice"])),
				)
			}
			if p.Currency == "" {
				cur := strings.ToUpper(wave3CyclingPlain(om["priceCurrency"], 8))
				if len(cur) == 3 {
					p.Currency = cur
				}
			}
			if p.Availability == "" {
				avail := wave3CyclingStringVal(om["availability"])
				if idx := strings.LastIndexAny(avail, "/:"); idx >= 0 {
					avail = avail[idx+1:]
				}
				p.Availability = wave3CyclingPlain(avail, 48)
			}
		}
		switch off := obj["offers"].(type) {
		case map[string]any:
			extractOffer(off)
		case []any:
			for _, item := range off {
				if om, ok := item.(map[string]any); ok {
					extractOffer(om)
					if p.Price != "" {
						break
					}
				}
			}
		}
		if p.Name != "" || p.SKU != "" || p.Price != "" {
			return p
		}
	}
	return nil
}

func wave3CyclingExtractHTMLTables(doc *HTMLDoc, selector string, maxTables, maxRows, maxCols int) ([]string, [][][]string) {
	if doc == nil {
		return nil, nil
	}
	tables := doc.Select(selector, maxTables*2)
	var rendered []string
	var parsed [][][]string
	for _, tbl := range tables {
		if len(rendered) >= maxTables {
			break
		}
		rows := tbl.TableRows()
		if len(rows) < 2 {
			continue
		}
		// Skip single-row noscript warnings or empty layout tables.
		var cleanRows [][]string
		for _, r := range rows {
			if len(r) == 0 {
				continue
			}
			joined := strings.ToLower(strings.Join(r, " "))
			if strings.Contains(joined, "must use a web browser") || strings.Contains(joined, "add to compare") {
				continue
			}
			cleanRows = append(cleanRows, r)
		}
		if len(cleanRows) < 2 {
			continue
		}
		headers := cleanRows[0]
		cols := len(headers)
		if cols == 0 {
			continue
		}
		if cols > maxCols {
			cols = maxCols
		}
		cleanHdr := make([]string, cols)
		nonEmptyHdr := 0
		for i := 0; i < cols; i++ {
			cleanHdr[i] = SanitizeSchemaPlainField(headers[i], 64)
			if cleanHdr[i] == "" {
				if i == 0 {
					cleanHdr[i] = "Metric"
				} else {
					cleanHdr[i] = fmt.Sprintf("Col %d", i+1)
				}
			} else {
				nonEmptyHdr++
			}
		}
		if nonEmptyHdr == 0 && cols < 2 {
			continue
		}
		var dataRows [][]string
		for i := 1; i < len(cleanRows) && len(dataRows) < maxRows; i++ {
			r := cleanRows[i]
			dr := make([]string, cols)
			nonEmpty := false
			for c := 0; c < cols; c++ {
				if c < len(r) {
					dr[c] = SanitizeSchemaPlainField(r[c], 120)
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
			continue
		}
		rendered = append(rendered, formatDeclarativeGFMTable(cleanHdr, dataRows))
		allRows := append([][]string{cleanHdr}, dataRows...)
		parsed = append(parsed, allRows)
	}
	return rendered, parsed
}

func wave3CyclingExtractBodyProse(doc *HTMLDoc, baseURL string) (string, []string) {
	if doc == nil {
		return "", nil
	}
	var container *HTMLNode
	for _, sel := range []string{"main", "article", "[role='main']", ".article-body", ".content", "body"} {
		if c := doc.First(sel); c != nil {
			container = c
			break
		}
	}
	if container == nil {
		container = &doc.HTMLNode
	}

	var parts []string
	seenText := make(map[string]bool)
	totalBytes := 0
	for _, nd := range container.Select("h2, h3, h4, p, li, blockquote, dt, dd", 120) {
		txt := wave3CyclingCleanText(nd.Text())
		if txt == "" || seenText[txt] {
			continue
		}
		seenText[txt] = true
		var line string
		switch nd.Tag() {
		case "h2":
			line = "## " + escapeDeclMarkdownBrackets(txt)
		case "h3", "h4":
			line = "### " + escapeDeclMarkdownBrackets(txt)
		case "li":
			line = "- " + txt
		case "blockquote":
			line = "> " + txt
		case "dt":
			line = "**" + txt + "**"
		default:
			line = txt
		}
		if totalBytes > 0 && totalBytes+len(line)+2 > 8000 {
			break
		}
		parts = append(parts, line)
		totalBytes += len(line) + 2
	}

	md := strings.Join(parts, "\n\n")
	if md == "" {
		md = wave3CyclingCleanText(container.Text())
		if len(md) > 8000 {
			md = truncateUTF8SafeFullDocGo(md, 8000)
		}
	}

	var links []string
	seenLinks := make(map[string]bool)
	for _, a := range container.Select("a[href]", 100) {
		wave3CyclingAddLink(&links, seenLinks, a.AttrOrEmpty("href"), baseURL)
	}
	return md, links
}

func wave3CyclingExtractNextDataObj(rawHTML string) map[string]any {
	if indexFoldASCIIExtract(rawHTML, "__next_data__") < 0 {
		return nil
	}
	m := wave3CyclingRxNextData.FindStringSubmatch(rawHTML)
	if len(m) < 2 {
		return nil
	}
	raw := strings.TrimSpace(m[1])
	if raw == "" || raw[0] != '{' {
		return nil
	}
	parsed, ok := decodeJSONWithNumbers([]byte(raw))
	if !ok {
		return nil
	}
	obj, _ := parsed.(map[string]any)
	return obj
}

func wave3CyclingNestedMap(obj map[string]any, keys ...string) map[string]any {
	cur := obj
	for _, k := range keys {
		if cur == nil {
			return nil
		}
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func wave3CyclingIntPtr(n int) *int    { return &n }
func wave3CyclingBoolPtr(b bool) *bool { return &b }

func wave3CyclingFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave3CyclingMaxRecords {
		if doc.Total == nil {
			doc.Total = wave3CyclingIntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave3CyclingMaxRecords]
		doc.Returned = wave3CyclingIntPtr(len(doc.Records))
		doc.Truncated = wave3CyclingBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if len(doc.Markdown) > wave3CyclingMaxBodyChars {
		doc.Markdown = truncateUTF8SafeFullDocGo(doc.Markdown, wave3CyclingMaxBodyChars)
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return nil
}

func wave3CyclingFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3CyclingMaxRecords {
		if res.Total == nil {
			res.Total = wave3CyclingIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3CyclingMaxRecords]
		res.Returned = wave3CyclingIntPtr(len(res.Records))
		res.Truncated = wave3CyclingBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	if len(res.Markdown) > wave3CyclingMaxBodyChars {
		res.Markdown = truncateUTF8SafeFullDocGo(res.Markdown, wave3CyclingMaxBodyChars)
	}
	return res
}

// ── #350 Cargo E-Bike OEMs ──────────────────────────────────────────────────────────────────────

func wave3CyclingExtractCargoOEMHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	nodes := wave3CyclingExtractJSONLDNodes(rawHTML)
	prod := wave3CyclingExtractProductJSONLD(nodes, baseURL)
	desc := wave3CyclingExtractMetaDesc(rawHTML)
	if desc == "" && prod != nil {
		desc = prod.Description
	}
	slimFull := wave3CyclingSlimHTMLForDOM(rawHTML, 512*1024)
	domTarget := slimFull
	inMain := false
	if openMain, okOpen := findOpenTagLinearDeclHTML(slimFull, "main", nil, 0); okOpen && !openMain.selfClosing {
		var inner string
		if closeStart, _, okClose := findCloseTagLinearDeclHTML(slimFull, "main", openMain.openEnd); okClose {
			inner = slimFull[openMain.openEnd:closeStart]
		} else if openMain.openEnd < len(slimFull) {
			inner = slimFull[openMain.openEnd:]
		}
		if strings.TrimSpace(inner) != "" {
			domTarget = "<main>" + inner + "</main>"
			inMain = true
		}
	}
	const cargoDOMMaxBytes = 128 * 1024
	if len(domTarget) > cargoDOMMaxBytes {
		domTarget = truncateUTF8SafeFullDocGo(domTarget, cargoDOMMaxBytes)
	}
	doc := ParseHTMLDoc(domTarget, cargoDOMMaxBytes)

	title := ""
	if inMain && doc != nil {
		if h1 := SanitizeSchemaPlainField(wave3CyclingCleanText(doc.Text("h1")), 240); h1 != "" && !wave3CyclingIsGenericTitle(h1) && !wave3CyclingIsNegativeTitle(h1) {
			title = h1
		}
	}
	if title == "" && !inMain {
		if og := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 240); og != "" && !wave3CyclingIsGenericTitle(og) && !wave3CyclingIsNegativeTitle(og) {
			title = og
		}
	}
	if title == "" {
		title = wave3CyclingExtractTitle(doc, rawHTML)
	}
	if title == "" && prod != nil {
		title = prod.Name
	}
	if title == "" {
		return nil
	}

	bodyText := ""
	if doc != nil {
		bodyText = doc.Text("main")
		if bodyText == "" {
			bodyText = doc.Text("body")
		}
		if len(bodyText) > 128*1024 {
			bodyText = bodyText[:128*1024]
		}
	}
	scanText := title + "\n" + desc + "\n" + bodyText

	payload := ""
	if m := wave3CyclingRxPayloadCap.FindStringSubmatch(scanText); len(m) >= 2 {
		payload = SanitizeSchemaPlainField(m[1], 48)
	}
	batteryWh := ""
	if m := wave3CyclingRxBatteryWh.FindStringSubmatch(scanText); len(m) >= 2 {
		batteryWh = m[1] + " Wh"
	}
	motor := ""
	if m := wave3CyclingRxMotorWatts.FindStringSubmatch(scanText); len(m) >= 3 {
		if m[2] != "" {
			motor = SanitizeSchemaPlainField(m[2], 64)
		} else if m[1] != "" {
			motor = m[1] + "W"
		}
	}
	torque := ""
	if m := wave3CyclingRxTorqueNm.FindStringSubmatch(scanText); len(m) >= 2 {
		torque = m[1] + " Nm"
	}

	var tables []string
	if indexFoldASCIIExtract(domTarget, "<table") >= 0 {
		tables, _ = wave3CyclingExtractHTMLTables(doc, "table", 3, 25, 8)
	}
	dlMap := map[string]string{}
	if doc != nil && indexFoldASCIIExtract(domTarget, "<dl") >= 0 {
		dlMap = doc.DLMap("dl")
	}

	var bullets []string
	rec := map[string]any{"model": title}
	if prod != nil && prod.Brand != "" {
		bullets = append(bullets, "- **Brand**: "+prod.Brand)
		rec["brand"] = prod.Brand
	}
	if prod != nil && prod.Price != "" {
		priceStr := prod.Price
		if prod.Currency != "" {
			priceStr = prod.Currency + " " + priceStr
		}
		bullets = append(bullets, "- **Price**: "+priceStr)
		rec["price"] = prod.Price
		if prod.Currency != "" {
			rec["currency"] = prod.Currency
		}
	}
	if payload != "" {
		bullets = append(bullets, "- **Payload / GVWR**: "+payload)
		rec["payload"] = payload
	}
	if batteryWh != "" {
		bullets = append(bullets, "- **Battery**: "+batteryWh)
		rec["batteryWh"] = batteryWh
	}
	if motor != "" {
		motorLine := motor
		if torque != "" {
			motorLine += " (" + torque + ")"
			rec["torque"] = torque
		}
		bullets = append(bullets, "- **Motor**: "+motorLine)
		rec["motor"] = motor
	} else if torque != "" {
		bullets = append(bullets, "- **Motor Torque**: "+torque)
		rec["torque"] = torque
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(dlMap) > 0 {
		var dlRows [][]string
		for k, v := range dlMap {
			if len(dlRows) >= 15 {
				break
			}
			dlRows = append(dlRows, []string{SanitizeSchemaPlainField(k, 64), SanitizeSchemaPlainField(v, 140)})
		}
		if len(dlRows) > 0 {
			blocks = append(blocks, "## Specifications\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, dlRows))
		}
	}
	for idx, tbl := range tables {
		heading := "## Cargo & Bike Specifications"
		if idx > 0 {
			heading = fmt.Sprintf("## Specifications Table %d", idx+1)
		}
		blocks = append(blocks, heading+"\n\n"+tbl)
	}

	var links []string
	seenLinks := make(map[string]bool)
	if prod != nil && prod.URL != "" {
		wave3CyclingAddLink(&links, seenLinks, prod.URL, baseURL)
		rec["url"] = prod.URL
	}
	prose, pLinks := wave3CyclingExtractBodyProse(doc, baseURL)
	if len(tables) == 0 && len(bullets) <= 1 && prose == "" && desc == "" {
		return nil
	}
	for _, l := range pLinks {
		wave3CyclingAddLink(&links, seenLinks, l, baseURL)
	}
	var overviewParts []string
	if desc != "" {
		overviewParts = append(overviewParts, desc)
	}
	if prose != "" && (desc == "" || !strings.Contains(prose, desc)) {
		overviewParts = append(overviewParts, prose)
	}
	if len(overviewParts) > 0 {
		blocks = append(blocks, "## Overview\n\n"+strings.Join(overviewParts, "\n\n"))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
	}
}

// ── #351 US E-Bike OEMs ─────────────────────────────────────────────────────────────────────────

func wave3CyclingExtractUSEbikeOEMHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	nodes := wave3CyclingExtractJSONLDNodes(rawHTML)
	prod := wave3CyclingExtractProductJSONLD(nodes, baseURL)
	desc := wave3CyclingExtractMetaDesc(rawHTML)
	if desc == "" && prod != nil {
		desc = prod.Description
	}
	slimHTML := wave3CyclingSlimHTMLForDOM(rawHTML, 512*1024)
	doc := ParseHTMLDoc(slimHTML, 512*1024)

	title := wave3CyclingExtractTitle(doc, rawHTML)
	if title == "" && prod != nil {
		title = prod.Name
	}
	if title == "" {
		return nil
	}

	bodyText := ""
	if doc != nil {
		bodyText = doc.Text("main")
		if bodyText == "" {
			bodyText = doc.Text("body")
		}
		if len(bodyText) > 128*1024 {
			bodyText = bodyText[:128*1024]
		}
	}
	scanText := title + "\n" + desc + "\n" + bodyText

	ebikeClass := ""
	if m := wave3CyclingRxEbikeClass.FindStringSubmatch(scanText); len(m) >= 2 {
		ebikeClass = SanitizeSchemaPlainField(m[1], 32)
	}
	batteryWh := ""
	if m := wave3CyclingRxBatteryWh.FindStringSubmatch(scanText); len(m) >= 2 {
		batteryWh = m[1] + " Wh"
	}
	motor := ""
	if m := wave3CyclingRxMotorWatts.FindStringSubmatch(scanText); len(m) >= 3 {
		if m[2] != "" {
			motor = SanitizeSchemaPlainField(m[2], 64)
		} else if m[1] != "" {
			motor = m[1] + "W"
		}
	}
	torque := ""
	if m := wave3CyclingRxTorqueNm.FindStringSubmatch(scanText); len(m) >= 2 {
		torque = m[1] + " Nm"
	}

	tables, _ := wave3CyclingExtractHTMLTables(doc, "table", 3, 25, 8)
	var bullets []string
	rec := map[string]any{"model": title}
	if prod != nil && prod.Brand != "" {
		bullets = append(bullets, "- **Brand**: "+prod.Brand)
		rec["brand"] = prod.Brand
	}
	if ebikeClass != "" {
		bullets = append(bullets, "- **E-Bike Class**: "+ebikeClass)
		rec["ebikeClass"] = ebikeClass
	}
	if batteryWh != "" {
		bullets = append(bullets, "- **Battery**: "+batteryWh)
		rec["batteryWh"] = batteryWh
	}
	if motor != "" {
		mStr := motor
		if torque != "" {
			mStr += " (" + torque + ")"
			rec["torque"] = torque
		}
		bullets = append(bullets, "- **Motor**: "+mStr)
		rec["motor"] = motor
	}
	if prod != nil && prod.Price != "" {
		pStr := prod.Price
		if prod.Currency != "" {
			pStr = prod.Currency + " " + pStr
		}
		bullets = append(bullets, "- **Price**: "+pStr)
		rec["price"] = prod.Price
		if prod.Currency != "" {
			rec["currency"] = prod.Currency
		}
	}
	if prod != nil && prod.Availability != "" {
		bullets = append(bullets, "- **Availability**: "+prod.Availability)
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	for idx, tbl := range tables {
		heading := "## E-Bike Specifications"
		if idx > 0 {
			heading = fmt.Sprintf("## Specifications Table %d", idx+1)
		}
		blocks = append(blocks, heading+"\n\n"+tbl)
	}

	var links []string
	seenLinks := make(map[string]bool)
	if prod != nil && prod.URL != "" {
		wave3CyclingAddLink(&links, seenLinks, prod.URL, baseURL)
		rec["url"] = prod.URL
	}
	prose, pLinks := wave3CyclingExtractBodyProse(doc, baseURL)
	if len(tables) == 0 && len(bullets) <= 1 && prose == "" && desc == "" {
		return nil
	}
	for _, l := range pLinks {
		wave3CyclingAddLink(&links, seenLinks, l, baseURL)
	}
	var overviewParts []string
	if desc != "" {
		overviewParts = append(overviewParts, desc)
	}
	if prose != "" && (desc == "" || !strings.Contains(prose, desc)) {
		overviewParts = append(overviewParts, prose)
	}
	if len(overviewParts) > 0 {
		blocks = append(blocks, "## Overview\n\n"+strings.Join(overviewParts, "\n\n"))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
	}
}

// ── #352 Frame & Touring Bike Brands ────────────────────────────────────────────────────────────

func wave3CyclingExtractQBPFrameHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	// Handle retiredbrandresources.com minimal retirement notice cleanly as non-active when no geometry/product specs exist.
	isRetiredBrandNotice := strings.Contains(urlLower, "retiredbrandresources") || strings.Contains(probeLower, "retiredbrandresources")
	doc := ParseHTMLDoc(rawHTML, wave3CyclingMaxHTMLBytes)
	nodes := wave3CyclingExtractJSONLDNodes(rawHTML)
	prod := wave3CyclingExtractProductJSONLD(nodes, baseURL)
	tables, parsedTables := wave3CyclingExtractHTMLTables(doc, "table", 4, 25, 10)

	if isRetiredBrandNotice && len(tables) == 0 && prod == nil {
		return nil
	}

	title := wave3CyclingExtractTitle(doc, rawHTML)
	if title == "" && prod != nil {
		title = prod.Name
	}
	if title == "" {
		return nil
	}
	desc := wave3CyclingExtractMetaDesc(rawHTML)
	if desc == "" && prod != nil {
		desc = prod.Description
	}

	var bullets []string
	rec := map[string]any{"model": title}
	if prod != nil && prod.Brand != "" {
		bullets = append(bullets, "- **Brand**: "+prod.Brand)
		rec["brand"] = prod.Brand
	}
	if prod != nil && prod.SKU != "" {
		bullets = append(bullets, "- **SKU**: `"+prod.SKU+"`")
		rec["sku"] = prod.SKU
	}
	if prod != nil && prod.Price != "" {
		pStr := prod.Price
		if prod.Currency != "" {
			pStr = prod.Currency + " " + pStr
		}
		bullets = append(bullets, "- **Price**: "+pStr)
		rec["price"] = prod.Price
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}

	var recs []map[string]any
	recs = append(recs, rec)
	for idx, tbl := range tables {
		heading := "## Frame & Geometry Specifications"
		if idx > 0 {
			heading = fmt.Sprintf("## Specifications Table %d", idx+1)
		}
		blocks = append(blocks, heading+"\n\n"+tbl)
		if idx < len(parsedTables) && len(parsedTables[idx]) >= 2 {
			hdr := parsedTables[idx][0]
			for _, r := range parsedTables[idx][1:] {
				if len(recs) >= wave3CyclingMaxRecords {
					break
				}
				rowRec := map[string]any{"metric": r[0]}
				for c := 1; c < len(r) && c < len(hdr); c++ {
					if r[c] != "" {
						rowRec[hdr[c]] = r[c]
					}
				}
				recs = append(recs, rowRec)
			}
		}
	}

	var links []string
	seenLinks := make(map[string]bool)
	if prod != nil && prod.URL != "" {
		wave3CyclingAddLink(&links, seenLinks, prod.URL, baseURL)
	}
	if len(tables) == 0 {
		prose, pLinks := wave3CyclingExtractBodyProse(doc, baseURL)
		if prose == "" && desc == "" && len(bullets) == 0 {
			return nil
		}
		if prose != "" {
			blocks = append(blocks, "## Frame Details\n\n"+prose)
		}
		for _, l := range pLinks {
			wave3CyclingAddLink(&links, seenLinks, l, baseURL)
		}
	} else if desc != "" {
		blocks = append(blocks, "## Frame Overview\n\n"+desc)
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #353 MTB Geometry Brands ────────────────────────────────────────────────────────────────────

func wave3CyclingScanNuxtGeomKVLinear(src string, kv map[string]string, rows *[][]string, seenKeys map[string]bool) {
	if src == "" || len(*rows) >= 20 {
		return
	}
	n := len(src)
	pos := 0
	visits := 0
	for pos < n && len(*rows) < 20 && visits < 25000 {
		rel := strings.IndexByte(src[pos:], ':')
		if rel < 0 {
			break
		}
		colon := pos + rel
		pos = colon + 1
		visits++

		// Scan backwards from colon for optional whitespace + optional quote + identifier
		kEnd := colon - 1
		for kEnd >= 0 && (src[kEnd] == ' ' || src[kEnd] == '\t') {
			kEnd--
		}
		if kEnd < 0 {
			continue
		}
		quoteChar := byte(0)
		if src[kEnd] == '"' || src[kEnd] == '\'' {
			quoteChar = src[kEnd]
			kEnd--
		}
		kStart := kEnd
		for kStart >= 0 && ((src[kStart] >= 'a' && src[kStart] <= 'z') || (src[kStart] >= 'A' && src[kStart] <= 'Z')) {
			if kEnd-kStart >= 24 {
				break
			}
			kStart--
		}
		kStart++
		if kStart > kEnd {
			continue
		}
		if quoteChar != 0 {
			if kStart == 0 || src[kStart-1] != quoteChar {
				continue
			}
		} else if kStart > 0 {
			prev := src[kStart-1]
			if prev != '{' && prev != ',' && prev != ' ' && prev != '\t' && prev != '\n' && prev != '\r' {
				continue
			}
		}

		rawKey := src[kStart : kEnd+1]
		lk := strings.ToLower(rawKey)
		switch lk {
		case "reach", "stack", "headtubeangle", "seattubeangle", "chainstay", "chainstaylength", "wheelbase", "bbdrop", "standover", "fronttravel", "reartravel":
		default:
			continue
		}

		// Scan forward from colon+1 for optional whitespace + optional quote + numeric value
		vStart := colon + 1
		for vStart < n && (src[vStart] == ' ' || src[vStart] == '\t') {
			vStart++
		}
		if vStart >= n {
			continue
		}
		vQuote := byte(0)
		if src[vStart] == '"' || src[vStart] == '\'' {
			vQuote = src[vStart]
			vStart++
		}
		vEnd := vStart
		seenDot := false
		for vEnd < n && vEnd-vStart < 24 {
			c := src[vEnd]
			if c >= '0' && c <= '9' {
				vEnd++
				continue
			}
			if c == '.' && !seenDot && vEnd > vStart {
				seenDot = true
				vEnd++
				continue
			}
			break
		}
		if vEnd == vStart || src[vEnd-1] == '.' {
			continue
		}
		if vQuote != 0 {
			if vEnd >= n || src[vEnd] != vQuote {
				continue
			}
		} else if vEnd < n {
			next := src[vEnd]
			if next != ',' && next != '}' && next != ']' && next != ' ' && next != '\t' && next != '\n' && next != '\r' && next != ';' {
				continue
			}
		}

		k := SanitizeSchemaPlainField(rawKey, 40)
		v := SanitizeSchemaPlainField(src[vStart:vEnd], 32)
		if k == "" || v == "" || seenKeys[lk] {
			continue
		}
		seenKeys[lk] = true
		kv[k] = v
		*rows = append(*rows, []string{k, v})
	}
}

func wave3CyclingExtractNuxtGeometry(rawHTML string) (map[string]string, [][]string) {
	if indexFoldASCIIExtract(rawHTML, "__nuxt") < 0 {
		return nil, nil
	}
	kv := make(map[string]string)
	var rows [][]string
	seenKeys := make(map[string]bool)

	// 1. Bounded linear scan of <script id="__NUXT_DATA__">...</script> (no full-tree JSON unmarshal)
	for _, needle := range []string{`id="__nuxt_data__"`, `id='__nuxt_data__'`} {
		if idx := indexFoldASCIIExtract(rawHTML, needle); idx >= 0 {
			gt := strings.IndexByte(rawHTML[idx:], '>')
			if gt >= 0 {
				bodyStart := idx + gt + 1
				maxSlice := bodyStart + 512*1024
				if maxSlice > len(rawHTML) {
					maxSlice = len(rawHTML)
				}
				window := rawHTML[bodyStart:maxSlice]
				if endRel := indexFoldASCIIExtract(window, "</script"); endRel >= 0 {
					window = window[:endRel]
				}
				wave3CyclingScanNuxtGeomKVLinear(window, kv, &rows, seenKeys)
				break
			}
		}
	}

	// 2. Bounded linear scan of window.__NUXT__ literals
	if len(rows) == 0 {
		if idx := indexFoldASCIIExtract(rawHTML, "window.__nuxt__"); idx >= 0 {
			maxSlice := idx + 256*1024
			if maxSlice > len(rawHTML) {
				maxSlice = len(rawHTML)
			}
			window := rawHTML[idx:maxSlice]
			if endRel := indexFoldASCIIExtract(window, "</script"); endRel >= 0 {
				window = window[:endRel]
			}
			wave3CyclingScanNuxtGeomKVLinear(window, kv, &rows, seenKeys)
		}
	}

	return kv, rows
}

func wave3CyclingExtractMTBGeometryHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	nodes := wave3CyclingExtractJSONLDNodes(rawHTML)
	prod := wave3CyclingExtractProductJSONLD(nodes, baseURL)
	desc := wave3CyclingExtractMetaDesc(rawHTML)
	if desc == "" && prod != nil {
		desc = prod.Description
	}
	nuxtKV, nuxtRows := wave3CyclingExtractNuxtGeometry(rawHTML)

	slimHTML := wave3CyclingSlimHTMLForDOM(rawHTML, 512*1024)
	doc := ParseHTMLDoc(slimHTML, 512*1024)

	title := wave3CyclingExtractTitle(doc, rawHTML)
	if title == "" && prod != nil {
		title = prod.Name
	}
	if title == "" {
		return nil
	}

	tables, parsedTables := wave3CyclingExtractHTMLTables(doc, "table", 4, 25, 10)

	var bullets []string
	var recs []map[string]any
	if prod != nil {
		if prod.Brand != "" {
			bullets = append(bullets, "- **Brand**: "+prod.Brand)
		}
		if prod.Price != "" {
			pStr := prod.Price
			if prod.Currency != "" {
				pStr = prod.Currency + " " + pStr
			}
			bullets = append(bullets, "- **Price**: "+pStr)
		}
	}
	if strings.Contains(urlLower, "yeticycles.com") || strings.Contains(probeLower, "__nuxt__") {
		bullets = append(bullets, "- **Hydration Source**: Nuxt SSR")
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}

	if len(nuxtRows) > 0 {
		blocks = append(blocks, "## Hydration Geometry Specs\n\n"+formatDeclarativeGFMTable([]string{"Parameter", "Value"}, nuxtRows))
		rec := map[string]any{"model": title}
		for k, v := range nuxtKV {
			rec[k] = v
		}
		recs = append(recs, rec)
	}

	for idx, tbl := range tables {
		heading := "## Geometry & Build Kits"
		if idx > 0 {
			heading = fmt.Sprintf("## Build / Geometry Table %d", idx+1)
		}
		blocks = append(blocks, heading+"\n\n"+tbl)
		if idx < len(parsedTables) && len(parsedTables[idx]) >= 2 {
			hdr := parsedTables[idx][0]
			for _, r := range parsedTables[idx][1:] {
				if len(recs) >= wave3CyclingMaxRecords {
					break
				}
				rowRec := map[string]any{"metric": r[0]}
				for c := 1; c < len(r) && c < len(hdr); c++ {
					if r[c] != "" {
						rowRec[hdr[c]] = r[c]
					}
				}
				recs = append(recs, rowRec)
			}
		}
	}

	var links []string
	seenLinks := make(map[string]bool)
	if prod != nil && prod.URL != "" {
		wave3CyclingAddLink(&links, seenLinks, prod.URL, baseURL)
	}
	if len(tables) == 0 && len(nuxtRows) == 0 {
		prose, pLinks := wave3CyclingExtractBodyProse(doc, baseURL)
		if prose == "" && desc == "" {
			return nil
		}
		if prose != "" {
			blocks = append(blocks, "## Build Kits & Overview\n\n"+prose)
		}
		for _, l := range pLinks {
			wave3CyclingAddLink(&links, seenLinks, l, baseURL)
		}
	} else if desc != "" {
		blocks = append(blocks, "## Overview\n\n"+desc)
	}

	if len(recs) == 0 {
		rec := map[string]any{"model": title}
		if prod != nil && prod.Price != "" {
			rec["price"] = prod.Price
		}
		recs = append(recs, rec)
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #354 Geometry Geeks & 99 Spokes (REAL adapter, NEVER detect-only) ───────────────────────────

func wave3CyclingExtractGeometryGeeks99SpokesHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CyclingMaxHTMLBytes)
	nodes := wave3CyclingExtractJSONLDNodes(rawHTML)
	prod := wave3CyclingExtractProductJSONLD(nodes, baseURL)

	// 1. Check 99spokes __NEXT_DATA__ hydration JSON if present.
	nextObj := wave3CyclingExtractNextDataObj(rawHTML)
	var nextBike map[string]any
	if nextObj != nil {
		if pp := wave3CyclingNestedMap(nextObj, "props", "pageProps"); pp != nil {
			if b, ok := pp["bike"].(map[string]any); ok {
				nextBike = b
			} else if pp["geometry"] != nil || pp["specs"] != nil || pp["sizes"] != nil {
				nextBike = pp
			}
		}
	}

	title := wave3CyclingExtractTitle(doc, rawHTML)
	if title == "" && nextBike != nil {
		title = wave3CyclingFirstNonEmpty(
			wave3CyclingPlain(nextBike["name"], 200),
			wave3CyclingPlain(nextBike["model"], 200),
		)
	}
	if title == "" && prod != nil {
		title = prod.Name
	}
	if title == "" {
		return nil
	}
	desc := wave3CyclingExtractMetaDesc(rawHTML)
	if desc == "" && prod != nil {
		desc = prod.Description
	}

	var blocks []string
	var recs []map[string]any
	var links []string
	seenLinks := make(map[string]bool)
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))

	var bullets []string
	if prod != nil && prod.Brand != "" {
		bullets = append(bullets, "- **Brand**: "+prod.Brand)
	}
	if nextBike != nil {
		if maker := wave3CyclingPlain(nextBike["maker"], 80); maker != "" {
			bullets = append(bullets, "- **Maker**: "+maker)
		}
		if yr := wave3CyclingPlain(nextBike["year"], 16); yr != "" {
			bullets = append(bullets, "- **Model Year**: "+yr)
		}
		if cat := wave3CyclingPlain(nextBike["category"], 64); cat != "" {
			bullets = append(bullets, "- **Category**: "+cat)
		}
		if price := wave3CyclingParsePrice(wave3CyclingStringVal(nextBike["msrp"])); price != "" {
			bullets = append(bullets, "- **MSRP**: $"+price)
		}
	} else if prod != nil && prod.Price != "" {
		pStr := prod.Price
		if prod.Currency != "" {
			pStr = prod.Currency + " " + pStr
		}
		bullets = append(bullets, "- **MSRP / Price**: "+pStr)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}

	// 2. GeometryGeeks `table.bike-geometry-table` or generic HTML geometry tables.
	tableSelector := "table.bike-geometry-table, table"
	if strings.Contains(probeLower, "bike-geometry-table") {
		tableSelector = "table.bike-geometry-table"
	}
	tables, parsedTables := wave3CyclingExtractHTMLTables(doc, tableSelector, 3, 30, 12)
	for idx, tbl := range tables {
		heading := "## Geometry Table"
		if idx > 0 {
			heading = fmt.Sprintf("## Component & Geometry Table %d", idx+1)
		}
		blocks = append(blocks, heading+"\n\n"+tbl)
		if idx < len(parsedTables) && len(parsedTables[idx]) >= 2 {
			hdr := parsedTables[idx][0]
			for _, r := range parsedTables[idx][1:] {
				if len(recs) >= wave3CyclingMaxRecords {
					break
				}
				rowRec := map[string]any{"metric": r[0]}
				for c := 1; c < len(r) && c < len(hdr); c++ {
					if r[c] != "" {
						rowRec[hdr[c]] = r[c]
					}
				}
				recs = append(recs, rowRec)
			}
		}
	}

	// 3. 99spokes __NEXT_DATA__ geometry & component specs.
	if nextBike != nil {
		if sizesArr, ok := nextBike["sizes"].([]any); ok && len(sizesArr) > 0 {
			var geoRows [][]string
			for i, rawSz := range sizesArr {
				if i >= wave3CyclingMaxRecords {
					break
				}
				sm, okSM := rawSz.(map[string]any)
				if !okSM {
					continue
				}
				szName := wave3CyclingFirstNonEmpty(wave3CyclingPlain(sm["name"], 32), wave3CyclingPlain(sm["size"], 32), "-")
				reach := wave3CyclingFirstNonEmpty(wave3CyclingPlain(sm["reach"], 24), "-")
				stack := wave3CyclingFirstNonEmpty(wave3CyclingPlain(sm["stack"], 24), "-")
				hta := wave3CyclingFirstNonEmpty(wave3CyclingPlain(sm["headTubeAngle"], 24), wave3CyclingPlain(sm["hta"], 24), "-")
				sta := wave3CyclingFirstNonEmpty(wave3CyclingPlain(sm["seatTubeAngle"], 24), wave3CyclingPlain(sm["sta"], 24), "-")
				cs := wave3CyclingFirstNonEmpty(wave3CyclingPlain(sm["chainstayLength"], 24), wave3CyclingPlain(sm["chainstay"], 24), "-")
				wb := wave3CyclingFirstNonEmpty(wave3CyclingPlain(sm["wheelbase"], 24), "-")
				geoRows = append(geoRows, []string{szName, reach, stack, hta, sta, cs, wb})
				recs = append(recs, map[string]any{
					"size":          szName,
					"reach":         reach,
					"stack":         stack,
					"headTubeAngle": hta,
					"seatTubeAngle": sta,
					"chainstay":     cs,
					"wheelbase":     wb,
				})
			}
			if len(geoRows) > 0 {
				blocks = append(blocks, "## Geometry by Size\n\n"+formatDeclarativeGFMTable(
					[]string{"Size", "Reach", "Stack", "HTA", "STA", "Chainstay", "Wheelbase"},
					geoRows,
				))
			}
		}
		if comps, ok := nextBike["components"].(map[string]any); ok && len(comps) > 0 {
			var compRows [][]string
			for k, v := range comps {
				if len(compRows) >= 20 {
					break
				}
				sv := ""
				switch tv := v.(type) {
				case map[string]any:
					sv = wave3CyclingFirstNonEmpty(wave3CyclingPlain(tv["description"], 120), wave3CyclingPlain(tv["model"], 120), wave3CyclingPlain(tv["name"], 120))
				default:
					sv = wave3CyclingPlain(tv, 120)
				}
				if sv != "" {
					compRows = append(compRows, []string{SanitizeSchemaPlainField(k, 48), sv})
				}
			}
			if len(compRows) > 0 {
				blocks = append(blocks, "## Components\n\n"+formatDeclarativeGFMTable([]string{"Component", "Specification"}, compRows))
			}
		}
	}

	if len(tables) == 0 && len(recs) == 0 {
		// Must have real geometry/component content; reject bare non-bike shells.
		prose, pLinks := wave3CyclingExtractBodyProse(doc, baseURL)
		if prose == "" && desc == "" {
			return nil
		}
		if strings.Contains(urlLower, "99spokes.com") && prose == "" {
			return nil
		}
		if prose != "" {
			blocks = append(blocks, "## Specifications\n\n"+prose)
		}
		for _, l := range pLinks {
			wave3CyclingAddLink(&links, seenLinks, l, baseURL)
		}
	}
	if prod != nil && prod.URL != "" {
		wave3CyclingAddLink(&links, seenLinks, prod.URL, baseURL)
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{"bike": title})
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #355 Sheldon Brown Technical Reference ──────────────────────────────────────────────────────

func wave3CyclingExtractSheldonBrownHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CyclingStdHTMLMaxBytes)
	title := wave3CyclingExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3CyclingExtractMetaDesc(rawHTML)
	tables, parsedTables := wave3CyclingExtractHTMLTables(doc, "table", 3, 25, 8)
	dlMap := map[string]string{}
	if doc != nil {
		dlMap = doc.DLMap("dl")
	}

	var blocks []string
	var recs []map[string]any
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if desc != "" {
		blocks = append(blocks, "> "+desc)
	}

	if len(dlMap) > 0 {
		var glossRows [][]string
		for term, defn := range dlMap {
			if len(glossRows) >= wave3CyclingMaxRecords {
				break
			}
			ct := SanitizeSchemaPlainField(term, 80)
			cd := SanitizeSchemaPlainField(defn, 220)
			if ct != "" && cd != "" {
				glossRows = append(glossRows, []string{ct, cd})
				recs = append(recs, map[string]any{"term": ct, "definition": cd})
			}
		}
		if len(glossRows) > 0 {
			blocks = append(blocks, "## Glossary & Definitions\n\n"+formatDeclarativeGFMTable([]string{"Term", "Definition"}, glossRows))
		}
	}

	for idx, tbl := range tables {
		heading := "## Reference & Crib Table"
		if idx > 0 {
			heading = fmt.Sprintf("## Technical Table %d", idx+1)
		}
		blocks = append(blocks, heading+"\n\n"+tbl)
		if idx < len(parsedTables) && len(parsedTables[idx]) >= 2 && len(recs) < wave3CyclingMaxRecords {
			hdr := parsedTables[idx][0]
			for _, r := range parsedTables[idx][1:] {
				if len(recs) >= wave3CyclingMaxRecords {
					break
				}
				rowRec := map[string]any{}
				for c := 0; c < len(r) && c < len(hdr); c++ {
					if r[c] != "" {
						rowRec[hdr[c]] = r[c]
					}
				}
				if len(rowRec) > 0 {
					recs = append(recs, rowRec)
				}
			}
		}
	}

	prose, links := wave3CyclingExtractBodyProse(doc, baseURL)
	if prose != "" {
		blocks = append(blocks, "## Technical Article\n\n"+prose)
	} else if len(tables) == 0 && len(dlMap) == 0 {
		return nil
	}

	if len(recs) == 0 {
		recs = append(recs, map[string]any{"title": title})
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Author:      "Sheldon Brown",
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #356 UL Product iQ / UL iQ ──────────────────────────────────────────────────────────────────

func wave3CyclingExtractULProductIQHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CyclingStdHTMLMaxBytes)
	title := wave3CyclingExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3CyclingExtractMetaDesc(rawHTML)

	bodyText := ""
	if doc != nil {
		bodyText = doc.Text("body")
	}
	scanText := title + "\n" + desc + "\n" + bodyText

	var standards []string
	seenStd := make(map[string]bool)
	for _, m := range wave3CyclingRxULStandard.FindAllStringSubmatch(scanText, 12) {
		if len(m) >= 2 {
			stdName := strings.ToUpper(wave3CyclingCleanText(m[1]))
			if stdName != "" && !seenStd[stdName] {
				seenStd[stdName] = true
				standards = append(standards, stdName)
			}
		}
	}

	var fileNums []string
	seenFile := make(map[string]bool)
	for _, m := range wave3CyclingRxULFileNum.FindAllStringSubmatch(scanText, 12) {
		if len(m) >= 2 && !seenFile[m[1]] {
			seenFile[m[1]] = true
			fileNums = append(fileNums, m[1])
		}
	}

	ccn := ""
	if m := wave3CyclingRxULCCN.FindStringSubmatch(scanText); len(m) >= 2 {
		ccn = m[1]
	}

	tables, parsedTables := wave3CyclingExtractHTMLTables(doc, "table", 3, 25, 8)
	var dbNames []string
	if doc != nil {
		for _, inp := range doc.Select(`input[type="submit"], button`, 20) {
			val := SanitizeSchemaPlainField(inp.AttrOrEmpty("value"), 80)
			if val == "" {
				val = SanitizeSchemaPlainField(inp.Text(), 80)
			}
			if val != "" && !strings.EqualFold(val, "Search") && !strings.EqualFold(val, "Submit") {
				dbNames = append(dbNames, val)
			}
		}
	}

	if len(standards) == 0 && len(fileNums) == 0 && len(tables) == 0 && len(dbNames) == 0 && strings.TrimSpace(bodyText) == "" {
		return nil
	}

	var bullets []string
	rec := map[string]any{"title": title}
	if len(standards) > 0 {
		bullets = append(bullets, "- **UL Standards**: "+strings.Join(standards, ", "))
		rec["standards"] = standards
	}
	if len(fileNums) > 0 {
		bullets = append(bullets, "- **UL File Numbers**: `"+strings.Join(fileNums, "`, `")+"`")
		rec["fileNumbers"] = fileNums
	}
	if ccn != "" {
		bullets = append(bullets, "- **Category Control Number (CCN)**: `"+ccn+"`")
		rec["ccn"] = ccn
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(dbNames) > 0 {
		var dbRows [][]string
		for _, d := range dbNames {
			dbRows = append(dbRows, []string{d})
		}
		blocks = append(blocks, "## UL iQ Certification Databases\n\n"+formatDeclarativeGFMTable([]string{"Database"}, dbRows))
		rec["databases"] = dbNames
	}
	for idx, tbl := range tables {
		heading := "## Certification Listings"
		if idx > 0 {
			heading = fmt.Sprintf("## Certification Table %d", idx+1)
		}
		blocks = append(blocks, heading+"\n\n"+tbl)
	}

	var recs []map[string]any
	recs = append(recs, rec)
	if len(parsedTables) > 0 && len(parsedTables[0]) >= 2 {
		hdr := parsedTables[0][0]
		for _, r := range parsedTables[0][1:] {
			if len(recs) >= wave3CyclingMaxRecords {
				break
			}
			rowRec := map[string]any{}
			for c := 0; c < len(r) && c < len(hdr); c++ {
				if r[c] != "" {
					rowRec[hdr[c]] = r[c]
				}
			}
			if len(rowRec) > 0 {
				recs = append(recs, rowRec)
			}
		}
	}

	prose, links := wave3CyclingExtractBodyProse(doc, baseURL)
	if prose != "" && len(tables) == 0 && len(dbNames) == 0 {
		blocks = append(blocks, "## Details\n\n"+prose)
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #357 E-Bike State Laws & Legislative Citations ──────────────────────────────────────────────

func wave3CyclingStateSlug(stateName string) string {
	switch strings.ToLower(strings.TrimSpace(stateName)) {
	case "alabama":
		return "AL"
	case "alaska":
		return "AK"
	case "arizona":
		return "AZ"
	case "arkansas":
		return "AR"
	case "california":
		return "CA"
	case "colorado":
		return "CO"
	case "connecticut":
		return "CT"
	case "delaware":
		return "DE"
	case "florida":
		return "FL"
	case "georgia":
		return "GA"
	case "hawaii":
		return "HI"
	case "idaho":
		return "ID"
	case "illinois":
		return "IL"
	case "indiana":
		return "IN"
	case "iowa":
		return "IA"
	case "kansas":
		return "KS"
	case "kentucky":
		return "KY"
	case "louisiana":
		return "LA"
	case "maine":
		return "ME"
	case "maryland":
		return "MD"
	case "massachusetts":
		return "MA"
	case "michigan":
		return "MI"
	case "minnesota":
		return "MN"
	case "mississippi":
		return "MS"
	case "missouri":
		return "MO"
	case "montana":
		return "MT"
	case "nebraska":
		return "NE"
	case "nevada":
		return "NV"
	case "new hampshire":
		return "NH"
	case "new jersey":
		return "NJ"
	case "new mexico":
		return "NM"
	case "new york":
		return "NY"
	case "north carolina":
		return "NC"
	case "north dakota":
		return "ND"
	case "ohio":
		return "OH"
	case "oklahoma":
		return "OK"
	case "oregon":
		return "OR"
	case "pennsylvania":
		return "PA"
	case "rhode island":
		return "RI"
	case "south carolina":
		return "SC"
	case "south dakota":
		return "SD"
	case "tennessee":
		return "TN"
	case "texas":
		return "TX"
	case "utah":
		return "UT"
	case "vermont":
		return "VT"
	case "virginia":
		return "VA"
	case "washington":
		return "WA"
	case "west virginia":
		return "WV"
	case "wisconsin":
		return "WI"
	case "wyoming":
		return "WY"
	default:
		return ""
	}
}

func wave3CyclingExtractEBikeStateLawsHTML(rawHTML, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	desc := wave3CyclingExtractMetaDesc(rawHTML)
	slimHTML := wave3CyclingSlimHTMLForDOM(rawHTML, 512*1024)
	doc := ParseHTMLDoc(slimHTML, 512*1024)
	title := wave3CyclingExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	prose, pLinks := wave3CyclingExtractBodyProse(doc, baseURL)
	tables, _ := wave3CyclingExtractHTMLTables(doc, "table", 3, 25, 8)
	if prose == "" && len(tables) == 0 && desc == "" {
		return nil
	}

	scanText := title + "\n" + desc + "\n" + prose
	stateName := ""
	switch {
	case strings.Contains(urlLower, "revisor.mn.gov"):
		stateName = "Minnesota"
	case strings.Contains(urlLower, "app.leg.wa.gov"):
		stateName = "Washington"
	case strings.Contains(urlLower, "content.leg.colorado.gov") || strings.Contains(urlLower, "leg.colorado.gov"):
		stateName = "Colorado"
	default:
		if m := wave3CyclingRxStateName.FindStringSubmatch(title + "\n" + desc); len(m) >= 2 {
			stateName = m[1]
		}
	}

	var citations []string
	seenCite := make(map[string]bool)
	for _, m := range wave3CyclingRxStatuteCite.FindAllStringSubmatch(scanText, 10) {
		if len(m) >= 2 {
			c := SanitizeSchemaPlainField(m[1], 80)
			if c != "" && !seenCite[c] {
				seenCite[c] = true
				citations = append(citations, c)
			}
		}
	}

	var classes []string
	seenClass := make(map[string]bool)
	for _, m := range wave3CyclingRxEbikeClass.FindAllStringSubmatch(scanText, 6) {
		if len(m) >= 2 {
			cl := SanitizeSchemaPlainField(m[1], 24)
			if cl != "" && !seenClass[strings.ToLower(cl)] {
				seenClass[strings.ToLower(cl)] = true
				classes = append(classes, cl)
			}
		}
	}

	cornellRef := "https://www.law.cornell.edu/cfr/text/16/part-1512"
	legiscanRef := "https://legiscan.com/"
	if code := wave3CyclingStateSlug(stateName); code != "" {
		legiscanRef = "https://legiscan.com/" + code + "/legislation"
	}

	var bullets []string
	rec := map[string]any{"title": title}
	if stateName != "" {
		bullets = append(bullets, "- **Jurisdiction**: "+stateName)
		rec["jurisdiction"] = stateName
	}
	if len(citations) > 0 {
		bullets = append(bullets, "- **Statute Citations**: `"+strings.Join(citations, "`, `")+"`")
		rec["citations"] = citations
	}
	if len(classes) > 0 {
		bullets = append(bullets, "- **E-Bike Classes Referenced**: "+strings.Join(classes, ", "))
		rec["ebikeClasses"] = classes
	}
	bullets = append(bullets,
		fmt.Sprintf("- **Federal & Statutory Cross-References**: [Cornell LII 16 CFR Part 1512](%s) · [LegiScan State Legislation](%s)", cornellRef, legiscanRef),
	)

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	blocks = append(blocks, strings.Join(bullets, "\n"))
	for idx, tbl := range tables {
		heading := "## State Statute & Legislative Table"
		if idx > 0 {
			heading = fmt.Sprintf("## Legislative Table %d", idx+1)
		}
		blocks = append(blocks, heading+"\n\n"+tbl)
	}
	if prose != "" {
		blocks = append(blocks, "## Statutory & Legislative Text\n\n"+prose)
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3CyclingAddLink(&links, seenLinks, cornellRef, baseURL)
	wave3CyclingAddLink(&links, seenLinks, legiscanRef, baseURL)
	for _, l := range pLinks {
		wave3CyclingAddLink(&links, seenLinks, l, baseURL)
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
	}
}

// ── #358 CPSC SaferProducts E-Bike & Micromobility Incidents ────────────────────────────────────

func wave3CyclingJoinSubField(arrAny any, field string, limit int) string {
	arr, ok := arrAny.([]any)
	if !ok || len(arr) == 0 {
		return ""
	}
	var vals []string
	seen := make(map[string]bool)
	for _, item := range arr {
		if len(vals) >= limit {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		s := wave3CyclingPlain(m[field], 160)
		if s != "" && !seen[s] {
			seen[s] = true
			vals = append(vals, s)
		}
	}
	return strings.Join(vals, "; ")
}

func wave3CyclingFormatCPSCIncidentsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	items, ok := parsed.([]any)
	if !ok {
		// Reject error objects like {"Message":"No HTTP resource was found..."}.
		return nil, false
	}
	if len(items) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, rawItem := range items {
		if len(recs) >= wave3CyclingMaxRecords {
			break
		}
		it, okIt := rawItem.(map[string]any)
		if !okIt {
			continue
		}
		recallNum := wave3CyclingPlain(it["RecallNumber"], 32)
		recallID := wave3CyclingPlain(it["RecallID"], 32)
		title := wave3CyclingPlain(it["Title"], 200)
		if recallNum == "" && recallID == "" && title == "" {
			continue
		}
		recallDate := wave3CyclingNormalizeISODate(wave3CyclingStringVal(it["RecallDate"]))
		if recallDate == "" {
			recallDate = wave3CyclingNormalizeISODate(wave3CyclingStringVal(it["LastPublishDate"]))
		}
		itemURL := SanitizeSchemaHTTPSURL(wave3CyclingStringVal(it["URL"]), origURL)
		hazards := wave3CyclingJoinSubField(it["Hazards"], "Name", 4)
		injuries := wave3CyclingJoinSubField(it["Injuries"], "Name", 4)
		products := wave3CyclingJoinSubField(it["Products"], "Name", 4)
		mfrs := wave3CyclingJoinSubField(it["Manufacturers"], "Name", 4)
		desc := wave3CyclingPlain(it["Description"], 320)

		idCell := wave3CyclingFirstNonEmpty(recallNum, recallID, "-")
		titleCell := escapeDeclMarkdownBrackets(wave3CyclingFirstNonEmpty(title, products, idCell))
		if itemURL != "" {
			titleCell = fmt.Sprintf("[%s](%s)", titleCell, itemURL)
			wave3CyclingAddLink(&links, seenLinks, itemURL, origURL)
		}
		hazardCell := escapeDeclMarkdownBrackets(wave3CyclingFirstNonEmpty(hazards, injuries, desc, "-"))
		dateCell := wave3CyclingFirstNonEmpty(recallDate, "-")
		mfrCell := escapeDeclMarkdownBrackets(wave3CyclingFirstNonEmpty(mfrs, "-"))

		rows = append(rows, []string{idCell, titleCell, dateCell, mfrCell, hazardCell})

		rec := map[string]any{
			"recallId":     recallID,
			"recallNumber": recallNum,
			"title":        title,
			"recallDate":   recallDate,
		}
		if itemURL != "" {
			rec["url"] = itemURL
		}
		if products != "" {
			rec["products"] = products
		}
		if hazards != "" {
			rec["hazards"] = hazards
		}
		if injuries != "" {
			rec["injuries"] = injuries
		}
		if mfrs != "" {
			rec["manufacturers"] = mfrs
		}
		recs = append(recs, rec)
	}

	if len(recs) == 0 {
		return nil, false
	}

	docTitle := fmt.Sprintf("CPSC SaferProducts Micromobility & E-Bike Reports (%d of %d)", len(recs), len(items))
	var blocks []string
	blocks = append(blocks, "# "+docTitle)
	blocks = append(blocks, formatDeclarativeGFMTable(
		[]string{"Recall #", "Report / Product", "Date", "Manufacturer", "Hazards / Summary"},
		rows,
	))

	doc := &DeclarativeFormattedDoc{
		Title:    docTitle,
		Markdown: strings.Join(blocks, "\n\n"),
		Links:    links,
		Records:  recs,
		Total:    wave3CyclingIntPtr(len(items)),
		Returned: wave3CyclingIntPtr(len(recs)),
	}
	if len(items) > len(recs) {
		doc.Truncated = wave3CyclingBoolPtr(true)
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave3CyclingExtractCPSCPublicSearchHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CyclingStdHTMLMaxBytes)
	title := wave3CyclingExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3CyclingExtractMetaDesc(rawHTML)

	tables, parsedTables := wave3CyclingExtractHTMLTables(doc, "table", 2, 25, 8)
	var recs []map[string]any
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))

	for idx, tbl := range tables {
		heading := "## SaferProducts Incident Results"
		if idx > 0 {
			heading = fmt.Sprintf("## SaferProducts Table %d", idx+1)
		}
		blocks = append(blocks, heading+"\n\n"+tbl)
		if idx < len(parsedTables) && len(parsedTables[idx]) >= 2 {
			hdr := parsedTables[idx][0]
			for _, r := range parsedTables[idx][1:] {
				if len(recs) >= wave3CyclingMaxRecords {
					break
				}
				rowRec := map[string]any{}
				for c := 0; c < len(r) && c < len(hdr); c++ {
					if r[c] != "" {
						rowRec[hdr[c]] = r[c]
					}
				}
				if len(rowRec) > 0 {
					recs = append(recs, rowRec)
				}
			}
		}
	}

	// Reject unhydrated PublicSearch shells that contain only the search form & spinner without result rows/cards.
	if len(tables) == 0 {
		if doc != nil {
			reportItems := doc.Select(".search-result-item, .incident-report, .report-detail, article", 25)
			var cardRows [][]string
			for _, it := range reportItems {
				txt := SanitizeSchemaPlainField(it.Text(), 220)
				if txt != "" {
					cardRows = append(cardRows, []string{txt})
					recs = append(recs, map[string]any{"summary": txt})
				}
			}
			if len(cardRows) > 0 {
				blocks = append(blocks, "## Incident Reports\n\n"+formatDeclarativeGFMTable([]string{"Report"}, cardRows))
			}
		}
		if len(recs) == 0 {
			return nil
		}
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       nil,
		Records:     recs,
	}
}
