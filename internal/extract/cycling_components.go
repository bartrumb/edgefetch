package extract

import (
	"strings"
)

const (
	cyclingComponentsMaxHTMLBytes    = 2 * 1024 * 1024
	cyclingComponentsStdHTMLMaxBytes = 1 * 1024 * 1024
	cyclingComponentsMaxJSONBytes    = maxSiteJSONBytes / 2
)

// Canonical ISO 5775 bicycle rim bead seat diameters (mm).

// cyclingComponentsDSLV2HTMLModes maps Category O1 Bike Components & Help HTML modes migrated to pure-data dslV2 (DSL v2 batch 45).
var cyclingComponentsDSLV2HTMLModes = map[string]string{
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

// registerBuiltinHTMLModesCyclingComponents registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesCyclingComponents() {
	registerCyclingComponentsHTMLModes()
}

func registerCyclingComponentsHTMLModes() {
	registerDSLV2DispatchHTMLModes(cyclingComponentsDSLV2HTMLModes)
}

// IsCyclingComponentsJSONMode reports whether mode is handled by Category O1 JSON formatters (`ifixit_json`).
func IsCyclingComponentsJSONMode(mode string) bool {
	return mode == "ifixit_json"
}

// FormatCyclingComponentsJSONDoc formats a Category O1 JSON twin payload (`ifixit_json`) into DeclarativeFormattedDoc.
func FormatCyclingComponentsJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return formatCyclingComponentsJSON(mode, raw, params, origURL)
}

func formatCyclingComponentsJSON(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if mode != "ifixit_json" || len(raw) == 0 || len(raw) > cyclingComponentsMaxJSONBytes {
		return nil, false
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff"))
	if trimmed == "" || trimmed[0] != '{' {
		return nil, false
	}
	return formatAdapterDSLV2CompanionJSONParams("ifixit", []byte(trimmed), origURL, params)
}
