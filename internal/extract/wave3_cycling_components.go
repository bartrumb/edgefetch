package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

const (
	wave3CycMaxHTMLBytes    = 2 * 1024 * 1024
	wave3CycStdHTMLMaxBytes = 1 * 1024 * 1024
	wave3CycMaxJSONBytes    = maxSiteJSONBytes / 2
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

// wave3CyclingComponentsDSLV2HTMLModes maps Category O1 Bike Components & Help HTML modes migrated to pure-data dslV2 (DSL v2 batch 45).
var wave3CyclingComponentsDSLV2HTMLModes = map[string]string{
	"fox_ridefox_html":               "fox-ridefox",
	"park_tool_html":                 "park-tool",
	"ifixit_html":                    "ifixit",
	"ebike_drive_systems_html":       "ebike-drive-systems",
	"specialized_turbo_support_html": "specialized-turbo-support",
	"bicycle_tire_specs_html":        "bicycle-tire-specs",
	"wheel_hub_specs_html":           "wheel-hub-specs",
	"bicycle_brake_docs_html":        "bicycle-brake-docs",
	"suspension_cockpit_compat_html": "suspension-cockpit-compat",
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
	registerDSLV2DispatchHTMLModes(wave3CyclingComponentsDSLV2HTMLModes)
}

// IsWave3CyclingComponentsHTMLMode reports whether mode is one of the 9 Category O1 HTML modes (#341-#349).
func IsWave3CyclingComponentsHTMLMode(mode string) bool {
	_, ok := wave3CyclingComponentsDSLV2HTMLModes[mode]
	return ok
}

// IsWave3CyclingComponentsJSONMode reports whether mode is handled by Category O1 JSON formatters (`ifixit_json`).
func IsWave3CyclingComponentsJSONMode(mode string) bool {
	return mode == "ifixit_json"
}

func wave3CycDefaultExtractorID(mode string) string {
	if mode == "ifixit_json" {
		return "ifixit"
	}
	return wave3CyclingComponentsDSLV2HTMLModes[mode]
}

// Wave3CyclingComponentsRunHTML executes a Category O1 HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3CyclingComponentsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3CyclingComponentsDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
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
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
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

func formatWave3CyclingComponentsJSON(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if mode != "ifixit_json" || len(raw) == 0 || len(raw) > wave3CycMaxJSONBytes {
		return nil, false
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff"))
	if trimmed == "" || trimmed[0] != '{' {
		return nil, false
	}
	return formatAdapterDSLV2CompanionJSONParams("ifixit", []byte(trimmed), origURL, params)
}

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
