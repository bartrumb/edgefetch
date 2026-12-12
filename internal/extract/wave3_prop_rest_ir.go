package extract

import (
	"encoding/json"
	"net/url"
	"strings"
)

const wave3PRIRMaxHTMLBytes = 2 * 1024 * 1024

// wave3PRIRDSLV2HTMLModes maps Categories F/G/H Property, Restaurant & Investor Relations HTML modes migrated to pure-data dslV2 (DSL v2 batch 45).
var wave3PRIRDSLV2HTMLModes = map[string]string{
	"multifamily_portals_html": "multifamily-portals",
	"idx_broker_showcase_html": "idx-broker-showcase",
	"bentobox_html":            "bentobox",
	"square_toast_menu_html":   "square-toast-menu",
	"schema_menu_html":         "schema-menu",
	"q4_ir_html":               "q4-ir",
	"ir_portal_pack_html":      "ir-portal-pack",
	"company_newsrooms_html":   "company-newsrooms",
}

// registerBuiltinHTMLModesWave3PropRestIr registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3PropRestIr() {
	registerDSLV2DispatchHTMLModes(wave3PRIRDSLV2HTMLModes)
}

// IsWave3PropRestIRHTMLMode reports whether mode is handled by Categories F/G/H HTML extractors (#253-#261).
func IsWave3PropRestIRHTMLMode(mode string) bool {
	_, ok := wave3PRIRDSLV2HTMLModes[mode]
	return ok
}

func wave3PRIRDefaultExtractorID(mode string) string {
	return wave3PRIRDSLV2HTMLModes[mode]
}

// Wave3PropRestIRRunHTML executes a Category F/G/H HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3PropRestIRRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3PRIRDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3PRIRMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3PRIRMaxHTMLBytes)
	}
	trimmed := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '[' {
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

// RunWave3PropRestIRHTMLMode executes a Category F/G/H HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3PropRestIRHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3PropRestIRRunHTML(mode, rawHTML, baseURL, wave3PRIRDefaultExtractorID(mode))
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
