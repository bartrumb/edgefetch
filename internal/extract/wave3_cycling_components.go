package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"sort"
	"strconv"
	"strings"
)

const (
	wave3CycMaxHTMLBytes    = 2 * 1024 * 1024
	wave3CycStdHTMLMaxBytes = 1 * 1024 * 1024
	wave3CycMaxJSONBytes    = 2 * 1024 * 1024
	wave3CycMaxRecords      = 25
)

var (
	wave3CycRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|406|429|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|403\s+forbidden|forbidden|403\s+error|vercel\s+security\s+checkpoint|security\s+checkpoint)(?:\b|$)`)
	wave3CycRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3CycRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:400|401|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:400|401|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:400|401|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3CycRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|kenda\s+tire\s*\|\s*corporate\s*\|\s*error)$`)
	wave3CycRxHTMLTag       = newLazyRegexp(`<[^>]+>`)
	wave3CycRxSpaceCollapse = newLazyRegexp(`[ \t\r\n]+`)
	wave3CycRxPriceNum      = newLazyRegexp(`(?:USD|CAD|EUR|GBP|AUD|CHF|\$|€|£)?\s*([0-9][0-9,]*(?:\.[0-9]{1,2})?)`)
	wave3CycRxGTIN          = newLazyRegexp(`^\d{8}$|^\d{12}$|^\d{13}$|^\d{14}$`)

	// #341 FOX Tune ID / code
	wave3CycRxFoxTuneCode = newLazyRegexp(`(?i)\b(?:tune\s*(?:id|code)|id\s*code|4-?digit\s*code)\s*[:#]?\s*([A-Z0-9]{4,8})\b`)
	wave3CycRxFoxPathCode = newLazyRegexp(`(?i)/code/([A-Z0-9]{4,8})(?:[/?#]|$)`)

	// #344 E-bike drive system specs
	wave3CycRxTorqueNm   = newLazyRegexp(`(?i)\b(\d{2,3}(?:\.\d+)?)\s*Nm\b`)
	wave3CycRxBatteryWh  = newLazyRegexp(`(?i)\b(\d{3,4}(?:\.\d+)?)\s*Wh\b`)
	wave3CycRxMotorWatt  = newLazyRegexp(`(?i)\b(\d{3,4})\s*W(?:att)?s?\b`)
	wave3CycRxDriveVolt  = newLazyRegexp(`(?i)\b(24|36|43|48|50\.4|52)\s*V\b`)
	wave3CycRxWeightSpec = newLazyRegexp(`(?i)\b(\d{2,4}(?:\.\d+)?)\s*(g|grams|kg)\b`)

	// #346 Tire specs (ETRTO ISO 5775 + imperial/French + TPI + tubeless)
	wave3CycRxETRTOCandidate = newLazyRegexp(`(?:^|[^0-9A-Za-z])(\d{2,3})\s*-\s*(\d{3})(?:$|[^0-9A-Za-z])`)
	wave3CycRxTireSizeImp    = newLazyRegexp(`(?i)\b((?:700|650)\s*[x×]\s*\d{2,3}(?:\s*[bBcC])?|(?:20|24|26|27\.5|29)\s*[x×]\s*\d+(?:\.\d{1,2})?)\b`)
	wave3CycRxTPI            = newLazyRegexp(`(?i)\b(\d{2,3})\s*TPI\b`)

	// #347 Wheel & hub specs
	wave3CycRxHubOLD        = newLazyRegexp(`(?i)\b(100|110|130|135|142|148|150|157|177|197)\s*mm\b`)
	wave3CycRxHubHoles      = newLazyRegexp(`(?i)\b(16|20|24|28|32|36)\s*(?:H|hole|holes|spoke)\b`)
	wave3CycRxHubEngagement = newLazyRegexp(`(?i)\b(\d{2,3}\s*(?:T\s*ratchet|POE|points?\s+of\s+engagement)|[0-9]+(?:\.[0-9]+)?\s*(?:deg|degree|°)\s*engagement)\b`)

	// #348 Brake specs
	wave3CycRxBrakeRotor   = newLazyRegexp(`(?i)\b(140|160|180|200|203|220|223)\s*mm\b`)
	wave3CycRxBrakeThick   = newLazyRegexp(`(?i)\b(1\.8|2\.0|2\.25|2\.3)\s*mm\b`)
	wave3CycRxBrakePistons = newLazyRegexp(`(?i)\b([246])\s*-?\s*piston\b`)

	// #349 Suspension & cockpit compatibility
	wave3CycRxSHIS      = newLazyRegexp(`(?i)\b((?:IS|ZS|EC)(?:34|41|42|44|49|52|56)(?:/[0-9.]+)?)\b`)
	wave3CycRxBCD       = newLazyRegexp(`(?i)\b((?:94|96|104|110|130|144)\s*BCD|Direct\s+Mount|3-Bolt|8-Bolt|Cinch)\b`)
	wave3CycRxShockSize = newLazyRegexp(`(?i)\b((?:165|185|190|200|205|210|216|225|230|240|250)\s*[x×]\s*(?:38|40|42\.5|45|47\.5|50|52\.5|55|57\.5|60|62\.5|65|70|75)(?:\s*mm)?)\b`)
	wave3CycRxClampDiam = newLazyRegexp(`(?i)\b(27\.2|30\.9|31\.6|31\.8|34\.9|35(?:\.0)?)\s*mm\b`)
)

// Canonical ISO 5775 bicycle rim bead seat diameters (mm).
var wave3CycISO5775BSDs = map[int]bool{
	203: true,
	254: true,
	305: true,
	349: true,
	355: true,
	406: true,
	451: true,
	507: true,
	540: true,
	559: true,
	571: true,
	584: true,
	590: true,
	622: true,
	630: true,
	635: true,
}

// registerBuiltinHTMLModesWave3CyclingComponents registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3CyclingComponents() {
	registerWave3CyclingComponentsHTMLModes()
}

// RegisterWave3CyclingComponentsHTMLModes registers all Category O1 Bike Components & Help HTML modes lazily.
func RegisterWave3CyclingComponentsHTMLModes() {
	registerWave3CyclingComponentsHTMLModes()
}

func registerWave3CyclingComponentsHTMLModes() {
	for _, mode := range []string{
		"fox_ridefox_html",
		"park_tool_html",
		"ifixit_html",
		"ebike_drive_systems_html",
		"specialized_turbo_support_html",
		"bicycle_tire_specs_html",
		"wheel_hub_specs_html",
		"bicycle_brake_docs_html",
		"suspension_cockpit_compat_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3CyclingComponentsRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3CyclingComponentsHTMLMode reports whether mode is one of the 9 Category O1 HTML modes (#341-#349).
func IsWave3CyclingComponentsHTMLMode(mode string) bool {
	switch mode {
	case "fox_ridefox_html",
		"park_tool_html",
		"ifixit_html",
		"ebike_drive_systems_html",
		"specialized_turbo_support_html",
		"bicycle_tire_specs_html",
		"wheel_hub_specs_html",
		"bicycle_brake_docs_html",
		"suspension_cockpit_compat_html":
		return true
	default:
		return false
	}
}

// IsWave3CyclingComponentsJSONMode reports whether mode is handled by Category O1 JSON formatters (`ifixit_json`).
func IsWave3CyclingComponentsJSONMode(mode string) bool {
	return mode == "ifixit_json"
}

func wave3CycDefaultExtractorID(mode string) string {
	switch mode {
	case "fox_ridefox_html":
		return "fox-ridefox"
	case "park_tool_html":
		return "park-tool"
	case "ifixit_html", "ifixit_json":
		return "ifixit"
	case "ebike_drive_systems_html":
		return "ebike-drive-systems"
	case "specialized_turbo_support_html":
		return "specialized-turbo-support"
	case "bicycle_tire_specs_html":
		return "bicycle-tire-specs"
	case "wheel_hub_specs_html":
		return "wheel-hub-specs"
	case "bicycle_brake_docs_html":
		return "bicycle-brake-docs"
	case "suspension_cockpit_compat_html":
		return "suspension-cockpit-compat"
	default:
		return ""
	}
}

// Wave3CyclingComponentsRunHTML executes a Category O1 HTML extractor and returns DeclarativePostFetchResult.
func Wave3CyclingComponentsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3CyclingComponentsHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	maxHTML := wave3CycStdHTMLMaxBytes
	if mode == "bicycle_tire_specs_html" || mode == "wheel_hub_specs_html" || mode == "suspension_cockpit_compat_html" || mode == "ebike_drive_systems_html" {
		maxHTML = wave3CycMaxHTMLBytes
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

	// Cheap byte prefilter BEFORE common negative-shell checks or DOM parsing.
	if !wave3CycMatchesPrefilter(mode, rawHTML, probeLower, urlLower) {
		return nil
	}
	if wave3CycHasNegativeShell(mode, rawHTML, probeLower, urlLower) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3CycDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "fox_ridefox_html":
		res = wave3CycExtractFoxRidefoxHTML(rawHTML, baseURL, extractorID)
	case "park_tool_html":
		res = wave3CycExtractParkToolHTML(rawHTML, baseURL, extractorID)
	case "ifixit_html":
		res = wave3CycExtractIFixitHTML(rawHTML, baseURL, extractorID)
	case "ebike_drive_systems_html":
		res = wave3CycExtractEBikeDriveHTML(rawHTML, baseURL, extractorID)
	case "specialized_turbo_support_html":
		res = wave3CycExtractSpecializedTurboSupportHTML(rawHTML, baseURL, extractorID)
	case "bicycle_tire_specs_html":
		res = wave3CycExtractBicycleTireSpecsHTML(rawHTML, baseURL, extractorID)
	case "wheel_hub_specs_html":
		res = wave3CycExtractWheelHubSpecsHTML(rawHTML, baseURL, extractorID)
	case "bicycle_brake_docs_html":
		res = wave3CycExtractBicycleBrakeDocsHTML(rawHTML, baseURL, extractorID)
	case "suspension_cockpit_compat_html":
		res = wave3CycExtractSuspensionCockpitHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3CycFinalizePostFetch(res)
}

// RunWave3CyclingComponentsHTMLMode executes a Category O1 HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3CyclingComponentsHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3CyclingComponentsRunHTML(mode, rawHTML, baseURL, wave3CycDefaultExtractorID(mode))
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

// FormatWave3CyclingComponentsJSONDoc formats a Category O1 JSON twin payload (`ifixit_json`) into DeclarativeFormattedDoc.
func FormatWave3CyclingComponentsJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return formatWave3CyclingComponentsJSON(mode, raw, params, origURL)
}

// FormatWave3CyclingComponentsJSONMode formats a Category O1 JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3CyclingComponentsJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := formatWave3CyclingComponentsJSON(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func formatWave3CyclingComponentsJSON(mode string, raw []byte, _ map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3CyclingComponentsJSONMode(mode) || len(raw) == 0 || len(raw) > wave3CycMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(trimmed)
	if !ok || parsed == nil {
		return nil, false
	}
	doc, handled := wave3CycFormatIFixitJSON(parsed, origURL)
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3CycFinalizeDoc(doc), true
}

// ── Prefilters & Negative-Shell Guards ───────────────────────────────────────────────────────────

func wave3CycMatchesPrefilter(mode, rawHTML, probeLower, urlLower string) bool {
	if strings.Contains(probeLower, "<h1") ||
		strings.Contains(probeLower, "<table") ||
		strings.Contains(probeLower, "<article") ||
		strings.Contains(probeLower, "application/ld+json") {
		return true
	}
	switch mode {
	case "fox_ridefox_html":
		return strings.Contains(urlLower, "ridefox.com") &&
			(strings.Contains(probeLower, "ridefox") || strings.Contains(probeLower, "tune") || strings.Contains(probeLower, "float") || strings.Contains(probeLower, "service"))
	case "park_tool_html":
		return strings.Contains(urlLower, "parktool.com") &&
			(strings.Contains(probeLower, "park tool") || strings.Contains(probeLower, "repair") || strings.Contains(probeLower, "<ol") || strings.Contains(probeLower, "tools needed"))
	case "ifixit_html":
		return strings.Contains(urlLower, "ifixit.com") &&
			(strings.Contains(probeLower, "ifixit") || strings.Contains(probeLower, "step") || strings.Contains(probeLower, "difficulty"))
	case "ebike_drive_systems_html":
		return (strings.Contains(urlLower, "yamaha") || strings.Contains(urlLower, "brose") || strings.Contains(urlLower, "qore-system") || strings.Contains(urlLower, "mahle") || strings.Contains(urlLower, "fazua")) &&
			(strings.Contains(probeLower, "wh") || strings.Contains(probeLower, "nm") || strings.Contains(probeLower, "motor") || strings.Contains(probeLower, "battery") || strings.Contains(probeLower, "drive"))
	case "specialized_turbo_support_html":
		return strings.Contains(urlLower, "support.specialized.com") &&
			(strings.Contains(probeLower, "turbo") || strings.Contains(probeLower, "specialized") || strings.Contains(probeLower, "kb"))
	case "bicycle_tire_specs_html":
		if strings.Contains(probeLower, "tpi") || strings.Contains(probeLower, "etrto") || strings.Contains(probeLower, "tubeless") || strings.Contains(probeLower, "data-row") {
			return true
		}
		if len(rawHTML) > 65536 {
			tail := rawHTML[65536:]
			return indexFoldASCIIExtract(tail, "tpi") >= 0 ||
				indexFoldASCIIExtract(tail, "<table") >= 0 ||
				indexFoldASCIIExtract(tail, "application/ld+json") >= 0
		}
		return false
	case "wheel_hub_specs_html":
		if strings.Contains(probeLower, "hub") || strings.Contains(probeLower, "boost") || strings.Contains(probeLower, "148") || strings.Contains(probeLower, "142") || strings.Contains(probeLower, "engagement") || strings.Contains(probeLower, "bearing") {
			return true
		}
		if len(rawHTML) > 65536 {
			tail := rawHTML[65536:]
			return indexFoldASCIIExtract(tail, "<h1") >= 0 ||
				indexFoldASCIIExtract(tail, "<table") >= 0 ||
				indexFoldASCIIExtract(tail, "application/ld+json") >= 0
		}
		return false
	case "bicycle_brake_docs_html":
		if strings.Contains(probeLower, "rotor") || strings.Contains(probeLower, "caliper") || strings.Contains(probeLower, "brake") || strings.Contains(probeLower, "mineral oil") || strings.Contains(probeLower, "dot ") {
			return true
		}
		if len(rawHTML) > 65536 {
			tail := rawHTML[65536:]
			return indexFoldASCIIExtract(tail, "<h1") >= 0 ||
				indexFoldASCIIExtract(tail, "<table") >= 0 ||
				indexFoldASCIIExtract(tail, "application/ld+json") >= 0
		}
		return false
	case "suspension_cockpit_compat_html":
		if strings.Contains(probeLower, "shis") || strings.Contains(probeLower, "bcd") || strings.Contains(probeLower, "headset") || strings.Contains(probeLower, "chainring") || strings.Contains(probeLower, "shock") || strings.Contains(probeLower, "compat") {
			return true
		}
		if len(rawHTML) > 65536 {
			tail := rawHTML[65536:]
			return indexFoldASCIIExtract(tail, "<h1") >= 0 ||
				indexFoldASCIIExtract(tail, "<table") >= 0 ||
				indexFoldASCIIExtract(tail, "application/ld+json") >= 0
		}
		return false
	default:
		return false
	}
}

func wave3CycIsNegativeURL(urlLower string) bool {
	if urlLower == "" {
		return false
	}
	if strings.Contains(urlLower, "/404") ||
		strings.Contains(urlLower, "/not-found") ||
		strings.Contains(urlLower, "/page-not-found") ||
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

func wave3CycIsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave3CycRxNotFoundTitle.MatchString(t) ||
		wave3CycRxMaintTitle.MatchString(t) ||
		wave3CycRxErrorTitle.MatchString(t)
}

func wave3CycIsGenericTitle(title string) bool {
	return wave3CycRxGenericTitle.MatchString(strings.TrimSpace(title))
}

func wave3CycHasNegativeShell(mode, rawHTML, probeLower, urlLower string) bool {
	if wave3CycIsNegativeURL(urlLower) {
		return true
	}
	if mode == "ifixit_html" && strings.Contains(urlLower, "/embed/") {
		return true
	}
	for _, marker := range []string{
		"cf-browser-verification",
		"_cf_chl_opt",
		"cf_chl_opt",
		"attention required! | cloudflare",
		"just a moment...",
		"sorry, you have been blocked",
		"enable javascript and cookies to continue",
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
		"temporarily unavailable",
		"missing authentication token",
		"whoops, we couldn't find that page",
		"kenda tire | corporate | error",
	} {
		if strings.Contains(probeLower, marker) {
			return true
		}
	}

	title := extractTitleLinearQuick(probeLower)
	if title == "" {
		title = extractTitleLinearQuick(rawHTML)
	}
	if wave3CycIsNegativeTitle(title) {
		return true
	}

	rawLower := probeLower
	if len(rawHTML) > len(probeLower) && len(rawHTML) <= 256*1024 {
		rawLower = asciiLowerExtractString(rawHTML)
	}
	hasRealBodyMarkers := hasJSONLDScriptToken(rawLower) ||
		strings.Contains(rawLower, "<h1") ||
		strings.Contains(rawLower, "<article") ||
		strings.Contains(rawLower, "<table") ||
		strings.Contains(rawLower, "__next_data__") ||
		strings.Contains(rawLower, "__nuxt__")
	if !hasRealBodyMarkers && len(rawHTML) > 65536 {
		tail := rawHTML[65536:]
		hasRealBodyMarkers = indexFoldASCIIExtract(tail, "<h1") >= 0 ||
			indexFoldASCIIExtract(tail, "<table") >= 0 ||
			indexFoldASCIIExtract(tail, "application/ld+json") >= 0
	}

	// Cloudflare Turnstile / challenge-platform script tags: many valid 200 product pages
	// (industrynine.com, tektro.com, wolftoothcomponents.com) embed CF script tags.
	// Only reject if the page is small and lacks product/article body markers.
	if (strings.Contains(probeLower, "challenge-platform") || strings.Contains(probeLower, "cf-turnstile")) &&
		len(rawHTML) < 16384 && !hasRealBodyMarkers {
		return true
	}

	// #345 specialized-turbo-support eGain JS launcher shell rejection.
	if mode == "specialized_turbo_support_html" {
		isEGainLauncher := strings.Contains(probeLower, "loading_container") ||
			strings.Contains(probeLower, "parselaunchparams") ||
			strings.Contains(probeLower, "saveparamsandloadpage") ||
			strings.Contains(probeLower, "egglobal")
		hasRenderedKB := strings.Contains(rawLower, "<article") ||
			strings.Contains(rawLower, "kb-article") ||
			strings.Contains(rawLower, "article-body") ||
			(strings.Contains(rawLower, "<h1") && strings.Contains(rawLower, "<p") && !strings.Contains(rawLower, `<p class="loading_container">`))
		if isEGainLauncher && !hasRenderedKB {
			return true
		}
	}

	// Empty SPA / Aura / Nuxt / Next.js shells.
	if (strings.Contains(rawLower, "<app-root></app-root>") ||
		strings.Contains(rawLower, "salesforce/aura") ||
		wave3HasEmptyRootDivShell(rawHTML, probeLower, true)) && !hasRealBodyMarkers {
		return true
	}
	return false
}

// ── Shared Extraction & Hygiene Helpers ──────────────────────────────────────────────────────────

func wave3CycCleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = wave3CycRxHTMLTag.ReplaceAllString(s, " ")
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
		if strings.IndexByte(s, '<') >= 0 {
			s = wave3CycRxHTMLTag.ReplaceAllString(s, " ")
		}
	}
	if !strings.ContainsAny(s, "\t\r\n") && !strings.Contains(s, "  ") {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(wave3CycRxSpaceCollapse.ReplaceAllString(s, " "))
}

func wave3CycStringVal(v any) string {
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

func wave3CycPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3CycStringVal(v), maxLen)
}

func wave3CycFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3CycIntPtr(n int) *int    { return &n }
func wave3CycBoolPtr(b bool) *bool { return &b }

func wave3CycFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave3CycMaxRecords {
		if doc.Total == nil {
			doc.Total = wave3CycIntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave3CycMaxRecords]
		doc.Returned = wave3CycIntPtr(len(doc.Records))
		doc.Truncated = wave3CycBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return nil
}

func wave3CycFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3CycMaxRecords {
		if res.Total == nil {
			res.Total = wave3CycIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3CycMaxRecords]
		res.Returned = wave3CycIntPtr(len(res.Records))
		res.Truncated = wave3CycBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3CycAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3CycExtractTitle(doc *HTMLDoc, rawHTML string) string {
	if doc != nil {
		if h1 := SanitizeSchemaPlainField(wave3CycCleanText(doc.Text("h1")), 240); h1 != "" && !wave3CycIsGenericTitle(h1) && !wave3CycIsNegativeTitle(h1) {
			return h1
		}
	}
	if og := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 240); og != "" && !wave3CycIsGenericTitle(og) && !wave3CycIsNegativeTitle(og) {
		return og
	}
	if t := SanitizeSchemaPlainField(extractTitleLinearQuick(rawHTML), 240); t != "" && !wave3CycIsGenericTitle(t) && !wave3CycIsNegativeTitle(t) {
		return t
	}
	return ""
}

func wave3CycExtractMetaDesc(rawHTML string) string {
	return wave3CycFirstNonEmpty(
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:description"), 600),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 600),
	)
}

func wave3CycSlimHTMLForDOM(rawHTML string, maxBytes int) string {
	slim := stripScriptsAndStylesDeclHTML(rawHTML)
	if maxBytes > 0 && len(slim) > maxBytes {
		slim = truncateUTF8SafeFullDocGo(slim, maxBytes)
	}
	return slim
}

func wave3CycFragToMD(frag, baseURL string) string {
	if strings.TrimSpace(frag) == "" {
		return ""
	}
	if len(frag) > 128*1024 {
		frag = truncateUTF8SafeFullDocGo(frag, 128*1024)
	}
	doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         false,
		IncludeImages:           false,
		IsFragment:              true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return strings.TrimSpace(doc.Markdown)
}

func wave3CycParseStrictPrice(raw string) (string, string) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "$$", "$")
	if cleaned == "" || strings.HasPrefix(cleaned, "-") {
		return "", ""
	}
	var currency string
	upper := strings.ToUpper(cleaned)
	switch {
	case strings.Contains(upper, "USD") || strings.Contains(cleaned, "$"):
		currency = "USD"
	case strings.Contains(upper, "EUR") || strings.Contains(cleaned, "€"):
		currency = "EUR"
	case strings.Contains(upper, "GBP") || strings.Contains(cleaned, "£"):
		currency = "GBP"
	case strings.Contains(upper, "CAD"):
		currency = "CAD"
	case strings.Contains(upper, "AUD"):
		currency = "AUD"
	}
	m := wave3CycRxPriceNum.FindStringSubmatch(cleaned)
	if len(m) < 2 {
		return "", ""
	}
	numStr := strings.ReplaceAll(m[1], ",", "")
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || val <= 0 || val > 1_000_000 {
		return "", ""
	}
	return strconv.FormatFloat(val, 'f', 2, 64), currency
}

func wave3CycValidGTIN(raw string) string {
	s := strings.TrimSpace(raw)
	if wave3CycRxGTIN.MatchString(s) {
		return s
	}
	return ""
}

type wave3CycProductMeta struct {
	Name         string
	Brand        string
	SKU          string
	MPN          string
	GTIN         string
	Price        string
	Currency     string
	Availability string
	Description  string
}

func wave3CycExtractProductJSONLD(rawHTML string) wave3CycProductMeta {
	var out wave3CycProductMeta
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 32) {
		if !jsonLDHasType(ld, "Product") && !jsonLDHasType(ld, "ProductGroup") {
			continue
		}
		if out.Name == "" {
			out.Name = wave3CycPlain(ld["name"], 220)
		}
		if out.Description == "" {
			out.Description = wave3CycPlain(ld["description"], 800)
		}
		if out.Brand == "" {
			switch br := ld["brand"].(type) {
			case map[string]any:
				out.Brand = wave3CycPlain(br["name"], 100)
			case string:
				out.Brand = wave3CycPlain(br, 100)
			}
		}
		if out.SKU == "" {
			out.SKU = wave3CycPlain(ld["sku"], 80)
		}
		if out.MPN == "" {
			out.MPN = wave3CycPlain(ld["mpn"], 80)
		}
		if out.GTIN == "" {
			for _, gk := range []string{"gtin14", "gtin13", "gtin12", "gtin8", "gtin"} {
				if g := wave3CycValidGTIN(wave3CycStringVal(ld[gk])); g != "" {
					out.GTIN = g
					break
				}
			}
		}
		parseOffer := func(o map[string]any) {
			if out.Price == "" {
				p, c := wave3CycParseStrictPrice(wave3CycStringVal(o["price"]))
				if p != "" {
					out.Price = p
					if nc := normalizeCurrencyWave2b(o["priceCurrency"]); nc != "" {
						out.Currency = nc
					} else if c != "" {
						out.Currency = c
					}
				}
			}
			if out.Availability == "" {
				out.Availability = normalizeAvailabilityDeclHTML(wave3CycStringVal(o["availability"]))
			}
		}
		switch off := ld["offers"].(type) {
		case map[string]any:
			parseOffer(off)
		case []any:
			for _, elem := range off {
				if om, ok := elem.(map[string]any); ok {
					parseOffer(om)
					if out.Price != "" {
						break
					}
				}
			}
		}
	}
	return out
}

func wave3CycAppendProductBullets(bullets *[]string, pm wave3CycProductMeta) {
	if pm.Brand != "" {
		*bullets = append(*bullets, "- **Brand**: "+pm.Brand)
	}
	if pm.SKU != "" {
		*bullets = append(*bullets, "- **SKU**: `"+pm.SKU+"`")
	}
	if pm.MPN != "" && pm.MPN != pm.SKU {
		*bullets = append(*bullets, "- **MPN**: `"+pm.MPN+"`")
	}
	if pm.GTIN != "" {
		*bullets = append(*bullets, "- **GTIN**: `"+pm.GTIN+"`")
	}
	if pm.Price != "" {
		if pm.Currency != "" {
			*bullets = append(*bullets, "- **Price**: "+pm.Price+" "+pm.Currency)
		} else {
			*bullets = append(*bullets, "- **Price**: "+pm.Price)
		}
	}
	if pm.Availability != "" {
		*bullets = append(*bullets, "- **Availability**: "+pm.Availability)
	}
}

func wave3CycApplyProductToRecord(rec map[string]any, pm wave3CycProductMeta) {
	if pm.Brand != "" {
		rec["brand"] = pm.Brand
	}
	if pm.SKU != "" {
		rec["sku"] = pm.SKU
	}
	if pm.MPN != "" {
		rec["mpn"] = pm.MPN
	}
	if pm.GTIN != "" {
		rec["gtin"] = pm.GTIN
	}
	if pm.Price != "" {
		rec["price"] = pm.Price
	}
	if pm.Currency != "" {
		rec["currency"] = pm.Currency
	}
	if pm.Availability != "" {
		rec["availability"] = pm.Availability
	}
}

func wave3CycExtractTablesMarkdown(doc *HTMLDoc, maxTables int) (string, [][][]string) {
	if doc == nil {
		return "", nil
	}
	tables := doc.Select("table", maxTables)
	if len(tables) == 0 {
		return "", nil
	}
	var sections []string
	var parsedTables [][][]string
	for _, tbl := range tables {
		rows := tbl.TableRows()
		if len(rows) < 2 || len(rows[0]) == 0 {
			continue
		}
		cols := len(rows[0])
		if cols > 10 {
			cols = 10
		}
		headers := make([]string, cols)
		for c := 0; c < cols; c++ {
			headers[c] = SanitizeSchemaPlainField(rows[0][c], 80)
			if headers[c] == "" {
				headers[c] = fmt.Sprintf("Col %d", c+1)
			}
		}
		var dataRows [][]string
		for rIdx := 1; rIdx < len(rows) && len(dataRows) < wave3CycMaxRecords; rIdx++ {
			r := rows[rIdx]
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
			continue
		}
		sections = append(sections, formatDeclarativeGFMTable(headers, dataRows))
		parsedTables = append(parsedTables, append([][]string{headers}, dataRows...))
	}
	return strings.Join(sections, "\n\n"), parsedTables
}

func wave3CycExtractDLSpecs(doc *HTMLDoc) ([][]string, map[string]string) {
	if doc == nil {
		return nil, nil
	}
	dl := doc.DLMap("dl")
	if len(dl) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(dl))
	for k := range dl {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var rows [][]string
	clean := make(map[string]string, len(dl))
	for _, k := range keys {
		ck := SanitizeSchemaPlainField(k, 80)
		cv := SanitizeSchemaPlainField(dl[k], 240)
		if ck == "" || cv == "" {
			continue
		}
		clean[ck] = cv
		if len(rows) < wave3CycMaxRecords {
			rows = append(rows, []string{ck, cv})
		}
	}
	return rows, clean
}

func wave3CycExtractManualLinks(doc *HTMLDoc, baseURL string, extraKeywords ...string) ([]string, []string) {
	if doc == nil {
		return nil, nil
	}
	var mdLines []string
	var rawLinks []string
	seen := make(map[string]bool)
	for _, a := range doc.Select("a[href]", 150) {
		href := SanitizeSchemaHTTPSURL(a.AttrOrEmpty("href"), baseURL)
		if href == "" || seen[href] {
			continue
		}
		hl := strings.ToLower(href)
		txt := SanitizeSchemaPlainField(a.Text(), 120)
		tl := strings.ToLower(txt)
		matched := strings.Contains(hl, ".pdf") ||
			strings.Contains(hl, "manual") ||
			strings.Contains(hl, "service") ||
			strings.Contains(hl, "datasheet") ||
			strings.Contains(hl, "tech") ||
			strings.Contains(tl, "manual") ||
			strings.Contains(tl, "service guide") ||
			strings.Contains(tl, "bleed") ||
			strings.Contains(tl, "datasheet") ||
			strings.Contains(tl, "pdf")
		if !matched {
			for _, kw := range extraKeywords {
				if kw != "" && (strings.Contains(hl, kw) || strings.Contains(tl, kw)) {
					matched = true
					break
				}
			}
		}
		if !matched {
			continue
		}
		seen[href] = true
		rawLinks = append(rawLinks, href)
		label := txt
		if label == "" {
			label = href
		}
		mdLines = append(mdLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(label), href))
		if len(rawLinks) >= 12 {
			break
		}
	}
	return mdLines, rawLinks
}

func wave3CycExtractMainMarkdown(doc *HTMLDoc, baseURL string, selectors ...string) string {
	if doc == nil {
		return ""
	}
	for _, sel := range selectors {
		frag := doc.HTML(sel)
		if strings.TrimSpace(frag) == "" {
			continue
		}
		if md := wave3CycFragToMD(frag, baseURL); md != "" {
			return md
		}
	}
	return ""
}

func wave3CycFindAllUnique(rx *lazyRegexp, text string, limit int) []string {
	if rx == nil || text == "" || limit <= 0 {
		return nil
	}
	matches := rx.FindAllStringSubmatch(text, limit*3)
	var out []string
	seen := make(map[string]bool)
	for _, m := range matches {
		val := ""
		if len(m) >= 2 && strings.TrimSpace(m[1]) != "" {
			val = strings.TrimSpace(m[1])
		} else if len(m) >= 1 {
			val = strings.TrimSpace(m[0])
		}
		if val == "" {
			continue
		}
		key := strings.ToLower(val)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, val)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// ── #341 FOX RideFOX ─────────────────────────────────────────────────────────────────────────────

func wave3CycExtractFoxRidefoxHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CycStdHTMLMaxBytes)
	if doc == nil {
		return nil
	}
	title := wave3CycExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	pm := wave3CycExtractProductJSONLD(rawHTML)
	desc := wave3CycFirstNonEmpty(wave3CycExtractMetaDesc(rawHTML), pm.Description)

	// Extract FOX Tune ID / 4-char code from URL or page text
	tuneCode := ""
	if m := wave3CycRxFoxPathCode.FindStringSubmatch(baseURL); len(m) >= 2 {
		tuneCode = strings.ToUpper(m[1])
	}
	bodyText := doc.Text("main, article, body")
	if tuneCode == "" {
		if m := wave3CycRxFoxTuneCode.FindStringSubmatch(bodyText); len(m) >= 2 {
			tuneCode = strings.ToUpper(m[1])
		}
	}

	dlRows, dlMap := wave3CycExtractDLSpecs(doc)
	tablesMD, _ := wave3CycExtractTablesMarkdown(doc, 6)
	manualLines, manualLinks := wave3CycExtractManualLinks(doc, baseURL, "tune", "interval", "chart", "oil")
	mainMD := wave3CycExtractMainMarkdown(doc, baseURL, "main", "article", ".help-content", ".tech-content", ".product__description")

	if len(dlRows) == 0 && tablesMD == "" && len(manualLines) == 0 && mainMD == "" && desc == "" && tuneCode == "" {
		return nil
	}

	var bullets []string
	if tuneCode != "" {
		bullets = append(bullets, "- **FOX Tune ID**: `"+tuneCode+"`")
	}
	wave3CycAppendProductBullets(&bullets, pm)
	for _, k := range []string{"model year", "year", "chassis", "travel", "wheel size", "damper", "air spring", "rake", "offset", "service interval", "serial"} {
		if v := dlMap[k]; v != "" {
			bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+v)
		}
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(dlRows) > 0 {
		blocks = append(blocks, "## Specifications\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, dlRows))
	}
	if tablesMD != "" {
		blocks = append(blocks, "## Technical & Service Tables\n\n"+tablesMD)
	}
	if len(manualLines) > 0 {
		blocks = append(blocks, "## Service Docs & Manuals\n\n"+strings.Join(manualLines, "\n"))
	}
	if mainMD != "" && tablesMD == "" && len(dlRows) == 0 {
		blocks = append(blocks, mainMD)
	} else if mainMD != "" && len(mainMD) <= 2000 {
		blocks = append(blocks, "## Details\n\n"+mainMD)
	}

	rec := map[string]any{
		"source": "fox-ridefox",
		"title":  title,
		"url":    baseURL,
	}
	if tuneCode != "" {
		rec["tuneCode"] = tuneCode
	}
	wave3CycApplyProductToRecord(rec, pm)
	if len(dlMap) > 0 {
		rec["specs"] = dlMap
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3CycAddLink(&links, seenLinks, baseURL, baseURL)
	for _, ml := range manualLinks {
		wave3CycAddLink(&links, seenLinks, ml, baseURL)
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

// ── #342 Park Tool ───────────────────────────────────────────────────────────────────────────────

func wave3CycExtractParkToolHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CycStdHTMLMaxBytes)
	if doc == nil {
		return nil
	}
	title := wave3CycExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	pm := wave3CycExtractProductJSONLD(rawHTML)
	desc := wave3CycFirstNonEmpty(wave3CycExtractMetaDesc(rawHTML), pm.Description)

	var ldTools []string
	var ldSteps []string
	var ldTime string
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 24) {
		if !jsonLDHasType(ld, "HowTo") && !jsonLDHasType(ld, "TechArticle") && !jsonLDHasType(ld, "Article") {
			continue
		}
		if t := wave3CycPlain(ld["totalTime"], 64); t != "" && ldTime == "" {
			ldTime = t
		}
		for _, toolKey := range []string{"tool", "supply"} {
			if arr, ok := ld[toolKey].([]any); ok {
				for _, item := range arr {
					if m, okM := item.(map[string]any); okM {
						if nm := wave3CycPlain(m["name"], 120); nm != "" {
							ldTools = append(ldTools, nm)
						}
					} else if s := wave3CycPlain(item, 120); s != "" {
						ldTools = append(ldTools, s)
					}
				}
			}
		}
		if steps, ok := ld["step"].([]any); ok {
			for _, st := range steps {
				if sm, okS := st.(map[string]any); okS {
					txt := wave3CycFirstNonEmpty(wave3CycPlain(sm["text"], 500), wave3CycPlain(sm["name"], 240))
					if txt != "" {
						ldSteps = append(ldSteps, txt)
					}
				}
			}
		}
	}

	// DOM tools needed & ordered repair steps
	var domTools []string
	for _, node := range doc.Select(".tools-needed li, #tools-needed li, [data-tools] li", 30) {
		if t := SanitizeSchemaPlainField(node.Text(), 140); t != "" {
			domTools = append(domTools, t)
		}
	}
	if len(domTools) == 0 {
		domTools = ldTools
	}

	var domSteps []string
	for _, node := range doc.Select("article ol li, main ol li, .repair-steps li, .article-body ol li", 40) {
		if t := SanitizeSchemaPlainField(node.Text(), 500); t != "" {
			domSteps = append(domSteps, t)
		}
	}
	if len(domSteps) == 0 {
		domSteps = ldSteps
	}

	dlRows, _ := wave3CycExtractDLSpecs(doc)
	tablesMD, _ := wave3CycExtractTablesMarkdown(doc, 6)
	manualLines, manualLinks := wave3CycExtractManualLinks(doc, baseURL, "repair", "instruction")
	mainMD := wave3CycExtractMainMarkdown(doc, baseURL, "article", "main", ".article-body", ".product-description")

	if len(domTools) == 0 && len(domSteps) == 0 && len(dlRows) == 0 && tablesMD == "" && mainMD == "" && desc == "" {
		return nil
	}

	var bullets []string
	wave3CycAppendProductBullets(&bullets, pm)
	if ldTime != "" {
		bullets = append(bullets, "- **Estimated Time**: "+ldTime)
	}
	if len(domTools) > 0 {
		bullets = append(bullets, fmt.Sprintf("- **Tools Needed**: %d", len(domTools)))
	}
	if len(domSteps) > 0 {
		bullets = append(bullets, fmt.Sprintf("- **Repair Steps**: %d", len(domSteps)))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(domTools) > 0 {
		var tLines []string
		for _, t := range domTools {
			tLines = append(tLines, "- "+escapeDeclMarkdownBrackets(t))
		}
		blocks = append(blocks, "## Tools Needed\n\n"+strings.Join(tLines, "\n"))
	}
	if len(domSteps) > 0 {
		var sLines []string
		for i, st := range domSteps {
			if i >= wave3CycMaxRecords {
				break
			}
			sLines = append(sLines, fmt.Sprintf("%d. %s", i+1, st))
		}
		blocks = append(blocks, "## Repair Steps\n\n"+strings.Join(sLines, "\n"))
	}
	if len(dlRows) > 0 {
		blocks = append(blocks, "## Specifications\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, dlRows))
	}
	if tablesMD != "" {
		blocks = append(blocks, "## Specification Tables\n\n"+tablesMD)
	}
	if len(manualLines) > 0 {
		blocks = append(blocks, "## Manuals & Instructions\n\n"+strings.Join(manualLines, "\n"))
	}
	if len(domSteps) == 0 && mainMD != "" {
		blocks = append(blocks, mainMD)
	}

	var recs []map[string]any
	if len(domSteps) > 0 {
		for i, st := range domSteps {
			if i >= wave3CycMaxRecords {
				break
			}
			recs = append(recs, map[string]any{
				"source": "park-tool",
				"step":   i + 1,
				"text":   st,
			})
		}
	} else {
		rec := map[string]any{
			"source": "park-tool",
			"title":  title,
			"url":    baseURL,
		}
		wave3CycApplyProductToRecord(rec, pm)
		recs = append(recs, rec)
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3CycAddLink(&links, seenLinks, baseURL, baseURL)
	for _, ml := range manualLinks {
		wave3CycAddLink(&links, seenLinks, ml, baseURL)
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

// ── #343 iFixit (JSON + HTML) ────────────────────────────────────────────────────────────────────

func wave3CycFormatIFixitJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}
	if errFlag, isErr := obj["error"].(bool); isErr && errFlag {
		return nil, false
	}
	if msg := wave3CycPlain(obj["message"], 200); msg != "" && obj["guideid"] == nil && obj["wikiid"] == nil {
		return nil, false
	}

	var links []string
	seenLinks := make(map[string]bool)
	canonURL := SanitizeSchemaHTTPSURL(obj["url"], origURL)
	wave3CycAddLink(&links, seenLinks, canonURL, origURL)

	// Case 1: Guide JSON (`/api/2.0/guides/{id}`)
	if obj["guideid"] != nil {
		guideID := wave3CycPlain(obj["guideid"], 32)
		title := wave3CycPlain(obj["title"], 240)
		if title == "" {
			return nil, false
		}
		subject := wave3CycPlain(obj["subject"], 160)
		category := wave3CycPlain(obj["category"], 120)
		difficulty := wave3CycPlain(obj["difficulty"], 64)
		timeReq := wave3CycPlain(obj["time_required"], 64)
		summary := wave3CycPlain(obj["summary"], 1000)
		intro := wave3CycPlain(obj["introduction_raw"], 1600)
		if intro == "" {
			intro = wave3CycCleanText(wave3CycStringVal(obj["introduction_rendered"]))
		}
		conclusion := wave3CycPlain(obj["conclusion_raw"], 1000)

		var bullets []string
		bullets = append(bullets, "- **Guide ID**: `"+guideID+"`")
		if category != "" {
			bullets = append(bullets, "- **Category**: "+category)
		}
		if subject != "" {
			bullets = append(bullets, "- **Subject**: "+subject)
		}
		if difficulty != "" {
			bullets = append(bullets, "- **Difficulty**: "+difficulty)
		}
		if timeReq != "" {
			bullets = append(bullets, "- **Time Required**: "+timeReq)
		}
		if canonURL != "" {
			bullets = append(bullets, "- **URL**: "+canonURL)
		}

		var tools []string
		if arr, okT := obj["tools"].([]any); okT {
			for _, it := range arr {
				if m, okM := it.(map[string]any); okM {
					nm := wave3CycFirstNonEmpty(wave3CycPlain(m["text"], 160), wave3CycPlain(m["title"], 160), wave3CycPlain(m["name"], 160))
					if nm != "" {
						tools = append(tools, "- "+escapeDeclMarkdownBrackets(nm))
					}
					wave3CycAddLink(&links, seenLinks, wave3CycStringVal(m["url"]), origURL)
				}
			}
		}

		var parts []string
		if arr, okP := obj["parts"].([]any); okP {
			for _, it := range arr {
				if m, okM := it.(map[string]any); okM {
					nm := wave3CycFirstNonEmpty(wave3CycPlain(m["text"], 160), wave3CycPlain(m["title"], 160), wave3CycPlain(m["name"], 160))
					if nm != "" {
						parts = append(parts, "- "+escapeDeclMarkdownBrackets(nm))
					}
					wave3CycAddLink(&links, seenLinks, wave3CycStringVal(m["url"]), origURL)
				}
			}
		}

		var stepsMD []string
		var recs []map[string]any
		if arr, okS := obj["steps"].([]any); okS {
			for idx, rawStep := range arr {
				sm, okM := rawStep.(map[string]any)
				if !okM {
					continue
				}
				stepTitle := wave3CycPlain(sm["title"], 160)
				var lineTexts []string
				if linesArr, okL := sm["lines"].([]any); okL {
					for _, rl := range linesArr {
						if lm, okLM := rl.(map[string]any); okLM {
							txt := wave3CycFirstNonEmpty(wave3CycPlain(lm["text_raw"], 600), wave3CycCleanText(wave3CycStringVal(lm["text_rendered"])))
							if txt != "" {
								lineTexts = append(lineTexts, txt)
							}
						}
					}
				}
				joined := strings.Join(lineTexts, " ")
				if stepTitle == "" && joined == "" {
					continue
				}
				stepLabel := fmt.Sprintf("Step %d", idx+1)
				if stepTitle != "" {
					stepLabel += ": " + stepTitle
				}
				if idx < wave3CycMaxRecords {
					if joined != "" {
						stepsMD = append(stepsMD, fmt.Sprintf("%d. **%s** — %s", idx+1, escapeDeclMarkdownBrackets(stepLabel), joined))
					} else {
						stepsMD = append(stepsMD, fmt.Sprintf("%d. **%s**", idx+1, escapeDeclMarkdownBrackets(stepLabel)))
					}
				}
				recs = append(recs, map[string]any{
					"guideId":    guideID,
					"stepNumber": idx + 1,
					"title":      stepTitle,
					"text":       sliceRunesMax(joined, 400),
				})
			}
		}

		blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
		if summary != "" {
			blocks = append(blocks, summary)
		}
		if intro != "" && intro != summary {
			blocks = append(blocks, "## Introduction\n\n"+intro)
		}
		if len(tools) > 0 {
			blocks = append(blocks, "## Tools\n\n"+strings.Join(tools, "\n"))
		}
		if len(parts) > 0 {
			blocks = append(blocks, "## Parts\n\n"+strings.Join(parts, "\n"))
		}
		if len(stepsMD) > 0 {
			blocks = append(blocks, "## Steps\n\n"+strings.Join(stepsMD, "\n"))
		}
		if conclusion != "" {
			blocks = append(blocks, "## Conclusion\n\n"+conclusion)
		}
		if len(recs) == 0 {
			recs = append(recs, map[string]any{
				"guideId":    guideID,
				"title":      title,
				"difficulty": difficulty,
				"time":       timeReq,
			})
		}

		return &DeclarativeFormattedDoc{
			Title:       title,
			Description: sliceRunesMax(wave3CycFirstNonEmpty(summary, intro), 260),
			Markdown:    strings.Join(blocks, "\n\n"),
			Links:       links,
			Records:     recs,
		}, true
	}

	// Case 2: Wiki JSON (`/api/2.0/wikis/{ns}/{name}`)
	if obj["wikiid"] != nil {
		wikiID := wave3CycPlain(obj["wikiid"], 32)
		ns := wave3CycPlain(obj["namespace"], 64)
		title := wave3CycFirstNonEmpty(wave3CycPlain(obj["display_title"], 240), wave3CycPlain(obj["title"], 240))
		if title == "" {
			return nil, false
		}
		desc := wave3CycPlain(obj["description"], 800)
		contentsMD := ""
		if rendered := wave3CycStringVal(obj["contents_rendered"]); rendered != "" {
			contentsMD = wave3CycFragToMD(rendered, origURL)
		}
		if contentsMD == "" {
			contentsMD = wave3CycPlain(obj["contents_raw"], 4000)
		}
		if contentsMD == "" && desc == "" {
			return nil, false
		}
		var bullets []string
		bullets = append(bullets, "- **Wiki ID**: `"+wikiID+"`")
		if ns != "" {
			bullets = append(bullets, "- **Namespace**: `"+ns+"`")
		}
		if anc, okA := obj["ancestors"].([]any); okA && len(anc) > 0 {
			var crumb []string
			for _, a := range anc {
				if s := wave3CycPlain(a, 64); s != "" {
					crumb = append(crumb, s)
				}
			}
			if len(crumb) > 0 {
				bullets = append(bullets, "- **Ancestors**: "+strings.Join(crumb, " > "))
			}
		}
		if canonURL != "" {
			bullets = append(bullets, "- **URL**: "+canonURL)
		}

		blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
		if desc != "" {
			blocks = append(blocks, desc)
		}
		if contentsMD != "" {
			blocks = append(blocks, contentsMD)
		}
		return &DeclarativeFormattedDoc{
			Title:       title,
			Description: sliceRunesMax(desc, 260),
			Markdown:    strings.Join(blocks, "\n\n"),
			Links:       links,
			Records: []map[string]any{{
				"wikiId":    wikiID,
				"namespace": ns,
				"title":     title,
			}},
		}, true
	}

	return nil, false
}

func wave3CycExtractIFixitHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CycStdHTMLMaxBytes)
	if doc == nil {
		return nil
	}
	title := wave3CycExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3CycExtractMetaDesc(rawHTML)
	var steps []string
	for _, s := range doc.Select(".stepLines li, .step-lines li, ol.steps li, [itemprop='step'] [itemprop='text']", 40) {
		if t := SanitizeSchemaPlainField(s.Text(), 500); t != "" {
			steps = append(steps, t)
		}
	}
	var tools []string
	for _, t := range doc.Select(".tools-list li, #tools li, [itemprop='tool']", 25) {
		if txt := SanitizeSchemaPlainField(t.Text(), 140); txt != "" {
			tools = append(tools, txt)
		}
	}
	mainMD := wave3CycExtractMainMarkdown(doc, baseURL, "main", "article", ".guide-body", ".wiki-content")
	if len(steps) == 0 && len(tools) == 0 && mainMD == "" && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(tools) > 0 {
		var tl []string
		for _, t := range tools {
			tl = append(tl, "- "+escapeDeclMarkdownBrackets(t))
		}
		blocks = append(blocks, "## Tools\n\n"+strings.Join(tl, "\n"))
	}
	if len(steps) > 0 {
		var sl []string
		for i, st := range steps {
			if i >= wave3CycMaxRecords {
				break
			}
			sl = append(sl, fmt.Sprintf("%d. %s", i+1, st))
		}
		blocks = append(blocks, "## Steps\n\n"+strings.Join(sl, "\n"))
	} else if mainMD != "" {
		blocks = append(blocks, mainMD)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{{"source": "ifixit", "title": title, "url": baseURL}},
	}
}

// ── #344 E-Bike Drive Systems ────────────────────────────────────────────────────────────────────

func wave3CycExtractEBikeDriveHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CycMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := wave3CycExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	pm := wave3CycExtractProductJSONLD(rawHTML)
	desc := wave3CycFirstNonEmpty(wave3CycExtractMetaDesc(rawHTML), pm.Description)
	bodyText := doc.Text("main, article, body")

	torques := wave3CycFindAllUnique(wave3CycRxTorqueNm, bodyText, 6)
	batteries := wave3CycFindAllUnique(wave3CycRxBatteryWh, bodyText, 6)
	powers := wave3CycFindAllUnique(wave3CycRxMotorWatt, bodyText, 6)
	volts := wave3CycFindAllUnique(wave3CycRxDriveVolt, bodyText, 4)

	dlRows, dlMap := wave3CycExtractDLSpecs(doc)
	tablesMD, _ := wave3CycExtractTablesMarkdown(doc, 6)
	manualLines, manualLinks := wave3CycExtractManualLinks(doc, baseURL, "drive", "battery", "motor", "system")
	mainMD := wave3CycExtractMainMarkdown(doc, baseURL, "main", "article", ".specs", ".technical-data")

	if len(torques) == 0 && len(batteries) == 0 && len(powers) == 0 && len(dlRows) == 0 && tablesMD == "" && mainMD == "" && desc == "" {
		return nil
	}

	var bullets []string
	wave3CycAppendProductBullets(&bullets, pm)
	if len(torques) > 0 {
		bullets = append(bullets, "- **Torque**: "+strings.Join(torques, ", ")+" Nm")
	}
	if len(powers) > 0 {
		bullets = append(bullets, "- **Motor Power**: "+strings.Join(powers, ", ")+" W")
	}
	if len(batteries) > 0 {
		bullets = append(bullets, "- **Battery Capacity**: "+strings.Join(batteries, ", ")+" Wh")
	}
	if len(volts) > 0 {
		bullets = append(bullets, "- **System Voltage**: "+strings.Join(volts, ", ")+" V")
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(dlRows) > 0 {
		blocks = append(blocks, "## Drive System Specifications\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, dlRows))
	}
	if tablesMD != "" {
		blocks = append(blocks, "## Specification Tables\n\n"+tablesMD)
	}
	if len(manualLines) > 0 {
		blocks = append(blocks, "## Manuals & Datasheets\n\n"+strings.Join(manualLines, "\n"))
	}
	if mainMD != "" && tablesMD == "" && len(dlRows) == 0 {
		blocks = append(blocks, mainMD)
	}

	rec := map[string]any{
		"source": "ebike-drive-systems",
		"title":  title,
		"url":    baseURL,
	}
	wave3CycApplyProductToRecord(rec, pm)
	if len(torques) > 0 {
		rec["torqueNm"] = torques
	}
	if len(batteries) > 0 {
		rec["batteryWh"] = batteries
	}
	if len(powers) > 0 {
		rec["motorWatts"] = powers
	}
	if len(dlMap) > 0 {
		rec["specs"] = dlMap
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3CycAddLink(&links, seenLinks, baseURL, baseURL)
	for _, ml := range manualLinks {
		wave3CycAddLink(&links, seenLinks, ml, baseURL)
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

// ── #345 Specialized Turbo Support ───────────────────────────────────────────────────────────────

func wave3CycExtractSpecializedTurboSupportHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CycStdHTMLMaxBytes)
	if doc == nil {
		return nil
	}
	title := wave3CycExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3CycExtractMetaDesc(rawHTML)

	// Extract Article / TechArticle / FAQPage JSON-LD if rendered
	var ldAuthor, ldUpdated, ldBody string
	var qaLines []string
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 24) {
		if jsonLDHasType(ld, "Article") || jsonLDHasType(ld, "TechArticle") || jsonLDHasType(ld, "WebPage") {
			if ldAuthor == "" {
				ldAuthor = extractJSONLDAuthorName(ld["author"])
			}
			if ldUpdated == "" {
				ldUpdated = wave3CycPlain(ld["dateModified"], 32)
			}
			if ldBody == "" {
				ldBody = wave3CycPlain(ld["articleBody"], 2400)
			}
		}
		if jsonLDHasType(ld, "FAQPage") {
			if mainEnt, ok := ld["mainEntity"].([]any); ok {
				for _, rq := range mainEnt {
					if qm, okQ := rq.(map[string]any); okQ {
						q := wave3CycPlain(qm["name"], 240)
						a := ""
						if am, okA := qm["acceptedAnswer"].(map[string]any); okA {
							a = wave3CycPlain(am["text"], 800)
						}
						if q != "" && a != "" {
							qaLines = append(qaLines, fmt.Sprintf("### %s\n\n%s", escapeDeclMarkdownBrackets(q), a))
						}
					}
				}
			}
		}
	}

	var breadcrumbs []string
	for _, b := range doc.Select("nav[aria-label*='breadcrumb'] a, .breadcrumb a, .breadcrumbs a", 12) {
		if bt := SanitizeSchemaPlainField(b.Text(), 64); bt != "" {
			breadcrumbs = append(breadcrumbs, bt)
		}
	}

	tablesMD, _ := wave3CycExtractTablesMarkdown(doc, 6)
	manualLines, manualLinks := wave3CycExtractManualLinks(doc, baseURL, "turbo", "firmware", "diagnostic", "battery")
	mainMD := wave3CycExtractMainMarkdown(doc, baseURL, "article", ".kb-article", ".article-body", "main")
	if mainMD == "" && ldBody != "" {
		mainMD = ldBody
	}
	if mainMD == "" && len(qaLines) == 0 && tablesMD == "" {
		return nil
	}

	var bullets []string
	if len(breadcrumbs) > 0 {
		bullets = append(bullets, "- **Breadcrumbs**: "+strings.Join(breadcrumbs, " > "))
	}
	if ldAuthor != "" {
		bullets = append(bullets, "- **Author**: "+ldAuthor)
	}
	if ldUpdated != "" {
		bullets = append(bullets, "- **Updated**: "+ldUpdated)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if mainMD != "" {
		blocks = append(blocks, mainMD)
	}
	if len(qaLines) > 0 {
		blocks = append(blocks, "## Diagnostic Q&A\n\n"+strings.Join(qaLines, "\n\n"))
	}
	if tablesMD != "" {
		blocks = append(blocks, "## Diagnostic & Error Code Tables\n\n"+tablesMD)
	}
	if len(manualLines) > 0 {
		blocks = append(blocks, "## Related Manuals & Support Links\n\n"+strings.Join(manualLines, "\n"))
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3CycAddLink(&links, seenLinks, baseURL, baseURL)
	for _, ml := range manualLinks {
		wave3CycAddLink(&links, seenLinks, ml, baseURL)
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		Author:        ldAuthor,
		PublishedTime: ldUpdated,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records: []map[string]any{{
			"source": "specialized-turbo-support",
			"title":  title,
			"url":    baseURL,
		}},
	}
}

// ── #346 Bicycle Tire Specs (Strict ISO 5775 ETRTO Validator) ────────────────────────────────────

// IsValidISO5775ETRTO validates an ETRTO NN-NNN tire size against ISO 5775 rim bead seat
// diameters and realistic bicycle tire widths (18..130 mm).
func IsValidISO5775ETRTO(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	parts := strings.Split(s, "-")
	if len(parts) != 2 {
		return "", false
	}
	width, errW := strconv.Atoi(strings.TrimSpace(parts[0]))
	bsd, errB := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errW != nil || errB != nil {
		return "", false
	}
	if width < 18 || width > 130 || !wave3CycISO5775BSDs[bsd] {
		return "", false
	}
	return fmt.Sprintf("%d-%d", width, bsd), true
}

func wave3CycExtractValidatedETRTOTokens(text string, limit int) []string {
	if text == "" || limit <= 0 {
		return nil
	}
	matches := wave3CycRxETRTOCandidate.FindAllStringSubmatch(text, -1)
	var out []string
	seen := make(map[string]bool)
	for _, m := range matches {
		if len(m) < 3 {
			continue
		}
		norm, ok := IsValidISO5775ETRTO(m[1] + "-" + m[2])
		if !ok || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func wave3CycExtractBicycleTireSpecsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	pm := wave3CycExtractProductJSONLD(rawHTML)
	desc := wave3CycFirstNonEmpty(wave3CycExtractMetaDesc(rawHTML), pm.Description)
	slimHTML := wave3CycSlimHTMLForDOM(rawHTML, 512*1024)
	doc := ParseHTMLDoc(slimHTML, 512*1024)
	if doc == nil {
		return nil
	}
	title := wave3CycExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}

	// Collect text from body AND data-row attributes (used by Teravail/Shopify variant tables).
	var scanBuf strings.Builder
	scanBuf.WriteString(doc.Text("main, article, body"))
	for _, rowNode := range doc.Select("[data-row]", 40) {
		if dr := SanitizeSchemaPlainField(rowNode.AttrOrEmpty("data-row"), 160); dr != "" {
			scanBuf.WriteByte(' ')
			scanBuf.WriteString(dr)
		}
	}
	scanText := scanBuf.String()
	if len(scanText) > 128*1024 {
		scanText = scanText[:128*1024]
	}

	etrtoList := wave3CycExtractValidatedETRTOTokens(scanText, 25)
	impSizes := wave3CycFindAllUnique(wave3CycRxTireSizeImp, scanText, 12)
	tpis := wave3CycFindAllUnique(wave3CycRxTPI, scanText, 8)
	weights := wave3CycFindAllUnique(wave3CycRxWeightSpec, scanText, 8)

	lowerScan := strings.ToLower(scanText)
	var compounds []string
	for _, comp := range []string{"3C MaxxTerra", "3C MaxxGrip", "3C MaxxSpeed", "ADDIX Speedgrip", "ADDIX Soft", "ADDIX Ultra Soft", "ADDIX Race", "BlackChili", "Light & Supple", "Durable", "Dual Compound", "SG2"} {
		if strings.Contains(lowerScan, strings.ToLower(comp)) {
			compounds = append(compounds, comp)
		}
	}
	var beads []string
	for _, bead := range []string{"Foldable", "Folding", "Wire", "Aramid", "Kevlar"} {
		if strings.Contains(lowerScan, strings.ToLower(bead)) {
			beads = append(beads, bead)
		}
	}
	var tubeless []string
	for _, tl := range []string{"Tubeless Ready", "TLR", "TLE", "TCS", "TR", "Hookless"} {
		if tl == "TR" {
			if strings.Contains(scanText, " TR ") || strings.Contains(scanText, "(TR)") || strings.Contains(scanText, "/TR") {
				tubeless = append(tubeless, tl)
			}
			continue
		}
		if strings.Contains(lowerScan, strings.ToLower(tl)) {
			tubeless = append(tubeless, tl)
		}
	}

	dlRows, _ := wave3CycExtractDLSpecs(doc)
	tablesMD, _ := wave3CycExtractTablesMarkdown(doc, 6)
	mainMD := ""
	if tablesMD == "" && len(dlRows) == 0 {
		mainMD = wave3CycExtractMainMarkdown(doc, baseURL, "main", "article", ".product__description")
	}

	if len(etrtoList) == 0 && len(impSizes) == 0 && len(tpis) == 0 && len(dlRows) == 0 && tablesMD == "" && mainMD == "" && desc == "" {
		return nil
	}

	var bullets []string
	wave3CycAppendProductBullets(&bullets, pm)
	if len(etrtoList) > 0 {
		bullets = append(bullets, "- **ETRTO (ISO 5775)**: "+strings.Join(etrtoList, ", "))
	}
	if len(impSizes) > 0 {
		bullets = append(bullets, "- **Wheel / Tire Sizes**: "+strings.Join(impSizes, ", "))
	}
	if len(tpis) > 0 {
		bullets = append(bullets, "- **TPI**: "+strings.Join(tpis, ", "))
	}
	if len(compounds) > 0 {
		bullets = append(bullets, "- **Compound**: "+strings.Join(compounds, ", "))
	}
	if len(beads) > 0 {
		bullets = append(bullets, "- **Bead**: "+strings.Join(beads, ", "))
	}
	if len(tubeless) > 0 {
		bullets = append(bullets, "- **Tubeless**: "+strings.Join(tubeless, ", "))
	}
	if len(weights) > 0 {
		bullets = append(bullets, "- **Weights**: "+strings.Join(weights, ", "))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(dlRows) > 0 {
		blocks = append(blocks, "## Tire Specifications\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, dlRows))
	}
	if tablesMD != "" {
		blocks = append(blocks, "## Size & Spec Tables\n\n"+tablesMD)
	}
	if mainMD != "" && tablesMD == "" && len(dlRows) == 0 {
		blocks = append(blocks, mainMD)
	}

	rec := map[string]any{
		"source": "bicycle-tire-specs",
		"title":  title,
		"url":    baseURL,
	}
	wave3CycApplyProductToRecord(rec, pm)
	if len(etrtoList) > 0 {
		rec["etrtoSizes"] = etrtoList
	}
	if len(impSizes) > 0 {
		rec["tireSizes"] = impSizes
	}
	if len(tpis) > 0 {
		rec["tpi"] = tpis
	}
	if len(compounds) > 0 {
		rec["compounds"] = compounds
	}
	if len(beads) > 0 {
		rec["beads"] = beads
	}
	if len(tubeless) > 0 {
		rec["tubeless"] = tubeless
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
	}
}

// ── #347 Wheel & Hub Specs ───────────────────────────────────────────────────────────────────────

func wave3CycExtractWheelHubSpecsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CycMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	title := wave3CycExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	pm := wave3CycExtractProductJSONLD(rawHTML)
	desc := wave3CycFirstNonEmpty(wave3CycExtractMetaDesc(rawHTML), pm.Description)
	bodyText := doc.Text("main, article, body")
	lowerText := strings.ToLower(bodyText)

	olds := wave3CycFindAllUnique(wave3CycRxHubOLD, bodyText, 8)
	holes := wave3CycFindAllUnique(wave3CycRxHubHoles, bodyText, 6)
	engagements := wave3CycFindAllUnique(wave3CycRxHubEngagement, bodyText, 6)

	var freehubs []string
	for _, fh := range []string{"XD", "XDR", "Micro Spline", "HG", "Shimano HG", "Campagnolo", "N3W"} {
		if strings.Contains(lowerText, strings.ToLower(fh)) {
			freehubs = append(freehubs, fh)
		}
	}
	var mounts []string
	for _, mt := range []string{"Center Lock", "Centerlock", "6-Bolt", "IS 6-Bolt"} {
		if strings.Contains(lowerText, strings.ToLower(mt)) {
			mounts = append(mounts, mt)
		}
	}

	dlRows, dlMap := wave3CycExtractDLSpecs(doc)
	tablesMD, _ := wave3CycExtractTablesMarkdown(doc, 6)
	manualLines, manualLinks := wave3CycExtractManualLinks(doc, baseURL, "hub", "wheel", "ratchet", "bearing")
	mainMD := wave3CycExtractMainMarkdown(doc, baseURL, "main", "article", ".product__description", ".collection-products")

	if len(olds) == 0 && len(holes) == 0 && len(engagements) == 0 && len(freehubs) == 0 && len(dlRows) == 0 && tablesMD == "" && mainMD == "" && desc == "" {
		return nil
	}

	var bullets []string
	wave3CycAppendProductBullets(&bullets, pm)
	if len(olds) > 0 {
		bullets = append(bullets, "- **Axle Spacing (O.L.D.)**: "+strings.Join(olds, ", ")+" mm")
	}
	if len(holes) > 0 {
		bullets = append(bullets, "- **Spoke Drilling**: "+strings.Join(holes, ", ")+"H")
	}
	if len(engagements) > 0 {
		bullets = append(bullets, "- **Engagement**: "+strings.Join(engagements, ", "))
	}
	if len(freehubs) > 0 {
		bullets = append(bullets, "- **Freehub Bodies**: "+strings.Join(freehubs, ", "))
	}
	if len(mounts) > 0 {
		bullets = append(bullets, "- **Rotor Mount**: "+strings.Join(mounts, ", "))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(dlRows) > 0 {
		blocks = append(blocks, "## Hub & Wheel Specifications\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, dlRows))
	}
	if tablesMD != "" {
		blocks = append(blocks, "## Technical Tables\n\n"+tablesMD)
	}
	if len(manualLines) > 0 {
		blocks = append(blocks, "## Service Manuals & Exploded Views\n\n"+strings.Join(manualLines, "\n"))
	}
	if mainMD != "" && tablesMD == "" && len(dlRows) == 0 {
		blocks = append(blocks, mainMD)
	}

	rec := map[string]any{
		"source": "wheel-hub-specs",
		"title":  title,
		"url":    baseURL,
	}
	wave3CycApplyProductToRecord(rec, pm)
	if len(olds) > 0 {
		rec["axleSpacingMm"] = olds
	}
	if len(freehubs) > 0 {
		rec["freehubs"] = freehubs
	}
	if len(engagements) > 0 {
		rec["engagement"] = engagements
	}
	if len(dlMap) > 0 {
		rec["specs"] = dlMap
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3CycAddLink(&links, seenLinks, baseURL, baseURL)
	for _, ml := range manualLinks {
		wave3CycAddLink(&links, seenLinks, ml, baseURL)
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

// ── #348 Bicycle Brake Docs ──────────────────────────────────────────────────────────────────────

func wave3CycExtractBicycleBrakeDocsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3CycStdHTMLMaxBytes)
	if doc == nil {
		return nil
	}
	title := wave3CycExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	pm := wave3CycExtractProductJSONLD(rawHTML)
	desc := wave3CycFirstNonEmpty(wave3CycExtractMetaDesc(rawHTML), pm.Description)
	bodyText := doc.Text("main, article, body")
	lowerText := strings.ToLower(bodyText)

	rotors := wave3CycFindAllUnique(wave3CycRxBrakeRotor, bodyText, 8)
	thicknesses := wave3CycFindAllUnique(wave3CycRxBrakeThick, bodyText, 4)
	pistons := wave3CycFindAllUnique(wave3CycRxBrakePistons, bodyText, 4)

	var fluids []string
	for _, fl := range []string{"Mineral Oil", "Royal Blood", "DOT 5.1", "DOT 4"} {
		if strings.Contains(lowerText, strings.ToLower(fl)) {
			fluids = append(fluids, fl)
		}
	}
	var mounts []string
	for _, mt := range []string{"Post Mount", "Flat Mount", "IS Mount", "Center Lock", "6-Bolt"} {
		if strings.Contains(lowerText, strings.ToLower(mt)) {
			mounts = append(mounts, mt)
		}
	}

	dlRows, dlMap := wave3CycExtractDLSpecs(doc)
	tablesMD, _ := wave3CycExtractTablesMarkdown(doc, 6)
	manualLines, manualLinks := wave3CycExtractManualLinks(doc, baseURL, "brake", "bleed", "rotor", "pad")
	mainMD := wave3CycExtractMainMarkdown(doc, baseURL, "main", "article", ".product__description", ".woocommerce-product-details__short-description")

	if len(rotors) == 0 && len(fluids) == 0 && len(pistons) == 0 && len(dlRows) == 0 && tablesMD == "" && mainMD == "" && desc == "" {
		return nil
	}

	var bullets []string
	wave3CycAppendProductBullets(&bullets, pm)
	if len(pistons) > 0 {
		bullets = append(bullets, "- **Caliper Pistons**: "+strings.Join(pistons, ", ")+"-piston")
	}
	if len(fluids) > 0 {
		bullets = append(bullets, "- **Brake Fluid**: "+strings.Join(fluids, ", "))
	}
	if len(rotors) > 0 {
		bullets = append(bullets, "- **Rotor Sizes**: "+strings.Join(rotors, ", ")+" mm")
	}
	if len(thicknesses) > 0 {
		bullets = append(bullets, "- **Rotor Thickness**: "+strings.Join(thicknesses, ", ")+" mm")
	}
	if len(mounts) > 0 {
		bullets = append(bullets, "- **Mount Standard**: "+strings.Join(mounts, ", "))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(dlRows) > 0 {
		blocks = append(blocks, "## Brake Specifications\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, dlRows))
	}
	if tablesMD != "" {
		blocks = append(blocks, "## Rotor & Pad Compatibility Tables\n\n"+tablesMD)
	}
	if len(manualLines) > 0 {
		blocks = append(blocks, "## Service & Bleed Manuals\n\n"+strings.Join(manualLines, "\n"))
	}
	if mainMD != "" && tablesMD == "" && len(dlRows) == 0 {
		blocks = append(blocks, mainMD)
	}

	rec := map[string]any{
		"source": "bicycle-brake-docs",
		"title":  title,
		"url":    baseURL,
	}
	wave3CycApplyProductToRecord(rec, pm)
	if len(fluids) > 0 {
		rec["fluid"] = fluids
	}
	if len(rotors) > 0 {
		rec["rotorSizesMm"] = rotors
	}
	if len(pistons) > 0 {
		rec["pistons"] = pistons
	}
	if len(dlMap) > 0 {
		rec["specs"] = dlMap
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3CycAddLink(&links, seenLinks, baseURL, baseURL)
	for _, ml := range manualLinks {
		wave3CycAddLink(&links, seenLinks, ml, baseURL)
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

// ── #349 Suspension & Cockpit Compatibility ──────────────────────────────────────────────────────

func wave3CycExtractSuspensionCockpitHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	pm := wave3CycExtractProductJSONLD(rawHTML)
	desc := wave3CycFirstNonEmpty(wave3CycExtractMetaDesc(rawHTML), pm.Description)
	slimHTML := wave3CycSlimHTMLForDOM(rawHTML, 512*1024)
	doc := ParseHTMLDoc(slimHTML, 512*1024)
	if doc == nil {
		return nil
	}
	title := wave3CycExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	bodyText := doc.Text("main, article, body")
	if len(bodyText) > 128*1024 {
		bodyText = bodyText[:128*1024]
	}

	shisCodes := wave3CycFindAllUnique(wave3CycRxSHIS, bodyText, 12)
	bcds := wave3CycFindAllUnique(wave3CycRxBCD, bodyText, 8)
	shockSizes := wave3CycFindAllUnique(wave3CycRxShockSize, bodyText, 8)
	clamps := wave3CycFindAllUnique(wave3CycRxClampDiam, bodyText, 6)

	dlRows, dlMap := wave3CycExtractDLSpecs(doc)
	tablesMD, _ := wave3CycExtractTablesMarkdown(doc, 8)
	manualLines, manualLinks := wave3CycExtractManualLinks(doc, baseURL, "fit", "compat", "shis", "spring", "headset", "shock")
	mainMD := ""
	if tablesMD == "" && len(dlRows) == 0 {
		mainMD = wave3CycExtractMainMarkdown(doc, baseURL, "main", "article", ".product__description")
	}

	hasStructuredProduct := pm.Name != "" && (pm.Price != "" || pm.Brand != "")
	shopifyProductType := ""
	if hasStructuredProduct {
		if idx := indexFoldASCIIExtract(rawHTML, "var meta"); idx >= 0 {
			if rawMeta, _, okMeta := ExtractBalancedJSONAt(rawHTML, idx+len("var meta"), 65536); okMeta {
				if metaObj, okObj := parseJSONObjectDeclHTML(rawMeta); okObj && metaObj != nil {
					if pObj, okP := metaObj["product"].(map[string]any); okP {
						shopifyProductType = wave3CycPlain(pObj["type"], 120)
					}
				}
			}
		}
	}

	if len(shisCodes) == 0 && len(bcds) == 0 && len(shockSizes) == 0 && len(clamps) == 0 && len(dlRows) == 0 && tablesMD == "" && mainMD == "" && desc == "" && !hasStructuredProduct {
		return nil
	}

	var bullets []string
	wave3CycAppendProductBullets(&bullets, pm)
	if shopifyProductType != "" {
		bullets = append(bullets, "- **Product Type**: "+shopifyProductType)
	}
	if len(shisCodes) > 0 {
		bullets = append(bullets, "- **SHIS Headset Standards**: "+strings.Join(shisCodes, ", "))
	}
	if len(bcds) > 0 {
		bullets = append(bullets, "- **Chainring Mount / BCD**: "+strings.Join(bcds, ", "))
	}
	if len(shockSizes) > 0 {
		bullets = append(bullets, "- **Shock Eye-to-Eye x Stroke**: "+strings.Join(shockSizes, ", "))
	}
	if len(clamps) > 0 {
		bullets = append(bullets, "- **Clamp / Post Diameters**: "+strings.Join(clamps, ", ")+" mm")
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(dlRows) > 0 {
		blocks = append(blocks, "## Compatibility & Fitment Specs\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, dlRows))
	}
	if tablesMD != "" {
		blocks = append(blocks, "## Compatibility Charts\n\n"+tablesMD)
	}
	if len(manualLines) > 0 {
		blocks = append(blocks, "## Fitment & Tuning Manuals\n\n"+strings.Join(manualLines, "\n"))
	}
	if mainMD != "" && tablesMD == "" && len(dlRows) == 0 {
		blocks = append(blocks, mainMD)
	}

	rec := map[string]any{
		"source": "suspension-cockpit-compat",
		"title":  title,
		"url":    baseURL,
	}
	wave3CycApplyProductToRecord(rec, pm)
	if shopifyProductType != "" {
		rec["productType"] = shopifyProductType
	}
	if len(shisCodes) > 0 {
		rec["shis"] = shisCodes
	}
	if len(bcds) > 0 {
		rec["bcd"] = bcds
	}
	if len(shockSizes) > 0 {
		rec["shockSizes"] = shockSizes
	}
	if len(clamps) > 0 {
		rec["diametersMm"] = clamps
	}
	if len(dlMap) > 0 {
		rec["specs"] = dlMap
	}

	var links []string
	seenLinks := make(map[string]bool)
	wave3CycAddLink(&links, seenLinks, baseURL, baseURL)
	for _, ml := range manualLinks {
		wave3CycAddLink(&links, seenLinks, ml, baseURL)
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
