package extract

import (
	"bytes"
)

const (
	wave3GovMaxHTMLBytes = 2 * 1024 * 1024
	wave3GovMaxJSONBytes = maxSiteJSONBytes
	wave3GovMaxTextBytes = 4 * 1024 * 1024
)

// wave3GovDSLV2HTMLModes maps every Category A Local Government HTML mode migrated to its adapter's `mode: dsl_v2`
// htmlRoute (DSL v2 batches 7 & 44).
var wave3GovDSLV2HTMLModes = map[string]string{
	"boarddocs_html":     "boarddocs",
	"civicclerk_html":    "civicclerk",
	"primegov_html":      "primegov",
	"agenda_portal_html": "agenda-portal-pack",
	"accela_html":        "accela-citizen-access",
	"tyler_energov_html": "tyler-energov",
	"arcgis_hub_html":    "arcgis-hub",
	"govdelivery_html":   "granicus-govdelivery",
	"municipal_cms_html": "municipal-cms-pack",
	"opengov_html":       "opengov-portals",
	"public_bid_html":    "public-bid-portals",
	"junar_tyler_html":   "junar-tyler-data",
}

// wave3GovDSLV2JSONModes maps the JSON modes migrated to their adapter's `dslV2` twin route (DSL v2 batch 7).
var wave3GovDSLV2JSONModes = map[string]string{
	"civicclerk_json":    "civicclerk",
	"tyler_energov_json": "tyler-energov",
	"arcgis_hub_json":    "arcgis-hub",
	"junar_tyler_json":   "junar-tyler-data",
}

// registerBuiltinHTMLModesWave3Gov registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Gov() {
	registerDSLV2DispatchHTMLModes(wave3GovDSLV2HTMLModes)
}

// IsWave3GovJSONMode reports whether mode is one of the Category A Local Government JSON formatters.
func IsWave3GovJSONMode(mode string) bool {
	switch mode {
	case "civicclerk_json",
		"tyler_energov_json",
		"opengov_json",
		"arcgis_hub_json",
		"junar_tyler_json":
		return true
	default:
		return false
	}
}

// FormatWave3GovJSONDoc formats a Category A JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3GovJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3GovJSONMode(mode) || len(raw) == 0 || len(raw) > wave3GovMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	if mode == "opengov_json" {
		// Migrated to the opengov-portals adapter's dslV2 spec (PRIMITIVES-RFC P6). The mode name stays so packs and
		// manifests that still say `uses: legacy/opengov_json` (the frozen pack baseline) validate.
		return formatAdapterDSLV2CompanionJSON("opengov-portals", trimmed, origURL)
	}
	// Every other mode was migrated to its adapter's dslV2 twin route (DSL v2 batch 7).
	return formatAdapterDSLV2CompanionJSON(wave3GovDSLV2JSONModes[mode], trimmed, origURL)
}

// IsWave3GovTextMode reports whether mode is handled by Category A text/XML/mixed formatters (`boarddocs_text`).
func IsWave3GovTextMode(mode string) bool {
	return mode == "boarddocs_text"
}

// FormatWave3GovTextDoc formats a Category A text/XML/JSON payload (BoardDocs Domino responses).
func FormatWave3GovTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if mode != "boarddocs_text" || len(rawBody) == 0 {
		return nil, false
	}
	if len(rawBody) > wave3GovMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, wave3GovMaxTextBytes)
	}
	// DSL v2 batch 37: public-records/boarddocs is 100% pure-data dslV2 (JSON/XML/HTML multi-format twin spec).
	if len(params) == 0 && origURL != "" {
		if tm, ok := ResolveDeclarativeTwin(origURL); ok && tm != nil && tm.AdapterID == "boarddocs" {
			params = tm.params
		}
	}
	reg := loadRegistry()
	if reg != nil && reg.byID != nil {
		if m := reg.byID["boarddocs"]; m != nil {
			for i := range m.Routes {
				if spec := effectiveRouteDSLV2Spec(m, i); spec != nil {
					return formatDSLV2TwinRouteGo(*spec, rawBody, origURL, params)
				}
			}
		}
	}
	return nil, false
}
