package extract

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"
)

const (
	wave2dLocalMaxJSONBytes = maxSiteJSONBytes
	wave2dLocalMaxCSVBytes  = 4 * 1024 * 1024
	wave2dLocalMaxHTMLBytes = 1024 * 1024
)

// wave2dLocalDSLV2HTMLModes maps every Wave 2D Category U HTML mode migrated to its adapter's `mode: dsl_v2`
// htmlRoute (DSL v2 batch 41). The names stay valid so packs and older manifests that still say
// `uses: legacy/<mode>` keep loading and produce the adapter route's output.
var wave2dLocalDSLV2HTMLModes = map[string]string{
	"ticketmaster_html":    "ticketmaster-discovery",
	"county_assessor_html": "county-assessor",
	"hud_fhfa_html":        "hud-fhfa",
}

// IsWave2dLocalJSONMode reports whether mode is handled by Wave 2D Category U (Local & Events) JSON formatters (#183-187, #192).
func IsWave2dLocalJSONMode(mode string) bool {
	switch mode {
	case "yelp_fusion_json",
		"google_places_json",
		"foursquare_places_json",
		"eventbrite_json",
		"ticketmaster_json",
		"hud_user_json",
		"fhfa_hpi_json":
		return true
	default:
		return false
	}
}

// FormatWave2dLocalJSONDoc formats a Category U local/events/housing API JSON payload into a DeclarativeFormattedDoc.
func FormatWave2dLocalJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dLocalJSONMode(mode) || len(raw) == 0 || len(raw) > wave2dLocalMaxJSONBytes {
		return nil, false
	}
	payload := bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF"))
	payload = bytes.TrimSpace(payload)
	if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
		return nil, false
	}
	switch mode {
	case "yelp_fusion_json":
		return formatAdapterDSLV2CompanionJSONParams("yelp-fusion", payload, origURL, params)
	case "google_places_json":
		return formatAdapterDSLV2CompanionJSONParams("google-places", payload, origURL, params)
	case "foursquare_places_json":
		return formatAdapterDSLV2CompanionJSONParams("foursquare-places", payload, origURL, params)
	case "eventbrite_json":
		return formatAdapterDSLV2CompanionJSONParams("eventbrite", payload, origURL, params)
	case "ticketmaster_json":
		return formatAdapterDSLV2CompanionJSONParams("ticketmaster-discovery", payload, origURL, params)
	case "hud_user_json":
		return formatAdapterDSLV2HostRouteJSON("hud-fhfa", "www.huduser.gov", payload, origURL)
	case "fhfa_hpi_json":
		return formatAdapterDSLV2HostRouteJSON("hud-fhfa", "www.fhfa.gov", payload, origURL)
	default:
		return nil, false
	}
}

// FormatWave2dLocalJSONMode formats a Category U JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dLocalJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dLocalJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2dLocalTextMode reports whether mode is handled by Wave 2D Category U text/CSV formatters (#192).
func IsWave2dLocalTextMode(mode string) bool {
	return mode == "fhfa_hpi_csv"
}

// FormatWave2dLocalTextDoc formats a Category U text/CSV payload into a DeclarativeFormattedDoc.
func FormatWave2dLocalTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dLocalTextMode(mode) || len(rawBody) == 0 || len(rawBody) > wave2dLocalMaxCSVBytes {
		return nil, false
	}
	return formatAdapterDSLV2DelimitedRouteParams("hud-fhfa", rawBody, origURL, params)
}

// FormatWave2dLocalTextMode formats a Category U text/CSV payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dLocalTextMode(mode string, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dLocalTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2dLocalHTMLMode reports whether mode is handled by Wave 2D Category U HTML extractors (#186-189, #191-192).
func IsWave2dLocalHTMLMode(mode string) bool {
	_, ok := wave2dLocalDSLV2HTMLModes[mode]
	return ok
}

// Wave2dLocalRunHTML executes a Category U post-fetch HTML extractor and returns DeclarativePostFetchResult.
func Wave2dLocalRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave2dLocalDSLV2HTMLModes[mode]
	if !ok || ctx == nil || ctx.rawHTML == "" || strings.IndexByte(ctx.rawHTML, '<') < 0 || strings.IndexByte(ctx.rawHTML, '>') < 0 {
		return nil
	}
	rawHTML := ctx.rawHTML
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > wave2dLocalMaxHTMLBytes {
		rawHTML = rawHTML[:wave2dLocalMaxHTMLBytes]
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, ctx.baseURL, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return out
}

// RunWave2dLocalHTMLMode executes a Category U HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2dLocalHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	adapterID, ok := wave2dLocalDSLV2HTMLModes[mode]
	if !ok || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return "", false
	}
	ctx := &htmlExtractContextDeclHTML{
		u:       u,
		baseURL: trimmedBase,
		host:    strings.TrimSuffix(strings.ToLower(u.Hostname()), "."),
		path:    u.Path,
		rawHTML: rawHTML,
	}
	res := Wave2dLocalRunHTML(mode, ctx, adapterID)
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
