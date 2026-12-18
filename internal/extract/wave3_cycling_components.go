package extract

import (
	"strings"
)

const (
	wave3CycMaxHTMLBytes    = 2 * 1024 * 1024
	wave3CycStdHTMLMaxBytes = 1 * 1024 * 1024
	wave3CycMaxJSONBytes    = maxSiteJSONBytes / 2
)

// Canonical ISO 5775 bicycle rim bead seat diameters (mm).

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

func registerWave3CyclingComponentsHTMLModes() {
	registerDSLV2DispatchHTMLModes(wave3CyclingComponentsDSLV2HTMLModes)
}

// IsWave3CyclingComponentsJSONMode reports whether mode is handled by Category O1 JSON formatters (`ifixit_json`).
func IsWave3CyclingComponentsJSONMode(mode string) bool {
	return mode == "ifixit_json"
}

// FormatWave3CyclingComponentsJSONDoc formats a Category O1 JSON twin payload (`ifixit_json`) into DeclarativeFormattedDoc.
func FormatWave3CyclingComponentsJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return formatWave3CyclingComponentsJSON(mode, raw, params, origURL)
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
