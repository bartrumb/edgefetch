package extract

import (
	"encoding/json"
	"net/url"
	"strings"
)

const (
	wave2dRetailMaxJSONBytes = maxSiteJSONBytes
	wave2dRetailMaxXMLBytes  = 4 * 1024 * 1024
	wave2dRetailMaxHTMLBytes = 512 * 1024
)

// wave2dRetailDSLV2HTMLModes maps every Category P Retail HTML mode migrated to its adapter's
// `mode: dsl_v2` htmlRoute (DSL v2 batch 42).
var wave2dRetailDSLV2HTMLModes = map[string]string{
	"home_depot_lowes_html":         "home-depot-lowes",
	"electronics_retail_specs_html": "electronics-retail-specs",
	"home_goods_jsonld_html":        "home-goods-jsonld",
	"auto_parts_fitment_html":       "auto-parts-fitment",
	"hardware_farm_specs_html":      "hardware-farm-specs",
}

// ── Exported Integration Entrypoints ──────────────────────────────────────────────────────────────

// IsWave2dRetailJSONMode reports whether mode is handled by Wave 2D Category P JSON formatters (#131-135).
func IsWave2dRetailJSONMode(mode string) bool {
	switch mode {
	case "bestbuy_json",
		"walmart_json",
		"ebay_json",
		"etsy_json",
		"kroger_json":
		return true
	default:
		return false
	}
}

// FormatWave2dRetailJSONDoc formats a Category P retail API JSON payload into a DeclarativeFormattedDoc.
func FormatWave2dRetailJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dRetailJSONMode(mode) {
		return nil, false
	}
	if len(raw) == 0 || len(raw) > wave2dRetailMaxJSONBytes {
		return nil, false
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff"))
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	// DSL v2 batch 32: all five Category P retail JSON adapters are 100% pure-data dslV2.
	switch mode {
	case "bestbuy_json":
		return formatAdapterDSLV2CompanionJSON("bestbuy", []byte(trimmed), origURL)
	case "walmart_json":
		return formatAdapterDSLV2CompanionJSON("walmart", []byte(trimmed), origURL)
	case "ebay_json":
		return formatAdapterDSLV2CompanionJSON("ebay", []byte(trimmed), origURL)
	case "etsy_json":
		return formatAdapterDSLV2CompanionJSON("etsy", []byte(trimmed), origURL)
	case "kroger_json":
		return formatAdapterDSLV2CompanionJSON("kroger", []byte(trimmed), origURL)
	default:
		return nil, false
	}
}

// FormatWave2dRetailJSONMode formats a Category P JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dRetailJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dRetailJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2dRetailTextMode reports whether mode is handled by Wave 2D Category P XML/Atom feed formatters (#143).
func IsWave2dRetailTextMode(mode string) bool {
	return mode == "google_shopping_feed_xml"
}

// FormatWave2dRetailTextDoc formats a Category P XML/Atom/RSS feed payload into a DeclarativeFormattedDoc.
func FormatWave2dRetailTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dRetailTextMode(mode) {
		return nil, false
	}
	if len(rawBody) == 0 || len(rawBody) > wave2dRetailMaxXMLBytes {
		return nil, false
	}
	// DSL v2 batch 32: commerce-social/google-shopping-feed is 100% pure-data dslV2 (P12 XML tree).
	return formatAdapterDSLV2CompanionText("google-shopping-feed", "", rawBody, origURL)
}

// FormatWave2dRetailTextMode formats a Category P XML/Atom feed payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dRetailTextMode(mode string, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dRetailTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2dRetailHTMLMode reports whether mode is handled by Wave 2D Category P HTML extractors (#137, #139-142).
func IsWave2dRetailHTMLMode(mode string) bool {
	_, ok := wave2dRetailDSLV2HTMLModes[mode]
	return ok
}

// Wave2dRetailRunHTML executes a Category P HTML extractor via its pure-data dslV2 htmlRoute.
func Wave2dRetailRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave2dRetailDSLV2HTMLModes[mode]
	if !ok || ctx == nil || ctx.rawHTML == "" || strings.IndexByte(ctx.rawHTML, '<') < 0 || strings.IndexByte(ctx.rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(ctx.rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	rawHTML := ctx.rawHTML
	if len(rawHTML) > wave2dRetailMaxHTMLBytes {
		rawHTML = rawHTML[:wave2dRetailMaxHTMLBytes]
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, ctx.baseURL, ctx.getCurrentMD, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// RunWave2dRetailHTMLMode executes a Category P HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2dRetailHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	if !IsWave2dRetailHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return "", false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	decodedParts := make([]string, len(rawParts))
	for i, rp := range rawParts {
		if dec, dErr := url.PathUnescape(rp); dErr == nil {
			decodedParts[i] = dec
		} else {
			decodedParts[i] = rp
		}
	}
	ctx := &htmlExtractContextDeclHTML{
		u:       u,
		baseURL: trimmedBase,
		host:    host,
		path:    u.Path,
		parts:   decodedParts,
		rawHTML: rawHTML,
	}
	res := Wave2dRetailRunHTML(mode, ctx, wave2dRetailDefaultExtractorID(mode))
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

func wave2dRetailDefaultExtractorID(mode string) string {
	switch mode {
	case "home_depot_lowes_html":
		return "home-depot-lowes"
	case "electronics_retail_specs_html":
		return "electronics-retail-specs"
	case "home_goods_jsonld_html":
		return "home-goods-jsonld"
	case "auto_parts_fitment_html":
		return "auto-parts-fitment"
	case "hardware_farm_specs_html":
		return "hardware-farm-specs"
	default:
		return ""
	}
}
