package extract

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"
)

const (
	wave3ResaleMaxHTMLBytes = 2 * 1024 * 1024
	wave3ResaleMaxJSONBytes = maxSiteJSONBytes
)

// wave3ResaleDSLV2HTMLModes maps Category P Resale & Marketplaces HTML modes migrated to pure-data dslV2 (DSL v2 batch 45).
var wave3ResaleDSLV2HTMLModes = map[string]string{
	"used_bikes_shopify_html": "used-bikes-shopify",
}

// registerBuiltinHTMLModesWave3Resale registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Resale() {
	registerWave3ResaleHTMLModes()
}

// RegisterWave3ResaleHTMLModes registers all Category P Resale & Marketplaces HTML modes lazily.
func RegisterWave3ResaleHTMLModes() {
	registerWave3ResaleHTMLModes()
}

func registerWave3ResaleHTMLModes() {
	registerDSLV2DispatchHTMLModes(wave3ResaleDSLV2HTMLModes)
}

// IsWave3ResaleHTMLMode reports whether mode is handled by Category P HTML extractors (#361).
func IsWave3ResaleHTMLMode(mode string) bool {
	_, ok := wave3ResaleDSLV2HTMLModes[mode]
	return ok
}

// IsWave3ResaleJSONMode reports whether mode is one of the Category P JSON formatters (`reverb_listing_json`, `reverb_search_json`).
func IsWave3ResaleJSONMode(mode string) bool {
	switch mode {
	case "reverb_listing_json", "reverb_search_json":
		return true
	default:
		return false
	}
}

func wave3ResaleDefaultExtractorID(mode string) string {
	switch mode {
	case "reverb_listing_json", "reverb_search_json":
		return "reverb"
	case "used_bikes_shopify_html":
		return "used-bikes-shopify"
	default:
		return ""
	}
}

// Wave3ResaleRunHTML executes a Category P HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3ResaleRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3ResaleDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3ResaleMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3ResaleMaxHTMLBytes)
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

// RunWave3ResaleHTMLMode executes a Category P HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3ResaleHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3ResaleRunHTML(mode, rawHTML, baseURL, wave3ResaleDefaultExtractorID(mode))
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

// FormatWave3ResaleJSONDoc formats a Category P JSON twin payload into DeclarativeFormattedDoc via reverb's pure-data dslV2 routes.
func FormatWave3ResaleJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3ResaleJSONMode(mode) || len(raw) == 0 || len(raw) > wave3ResaleMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	switch mode {
	case "reverb_listing_json":
		return formatAdapterDSLV2CompanionJSONParams("reverb", trimmed, origURL, params)
	case "reverb_search_json":
		return formatAdapterDSLV2PickRouteJSON("reverb", dslV2RouteHasPathEquals("/api/listings"), trimmed, origURL, params)
	default:
		return nil, false
	}
}

// FormatWave3ResaleJSONMode formats a Category P JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3ResaleJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3ResaleJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}
