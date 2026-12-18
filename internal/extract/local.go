package extract

import (
	"bytes"
	"strings"
)

const (
	localMaxJSONBytes = maxSiteJSONBytes
	localMaxCSVBytes  = 4 * 1024 * 1024
	localMaxHTMLBytes = 1024 * 1024
)

// localDSLV2HTMLModes maps every Wave 2D Category U HTML mode migrated to its adapter's `mode: dsl_v2`
// htmlRoute (DSL v2 batch 41). The names stay valid so packs and older manifests that still say
// `uses: legacy/<mode>` keep loading and produce the adapter route's output.
var localDSLV2HTMLModes = map[string]string{
	"ticketmaster_html":    "ticketmaster-discovery",
	"county_assessor_html": "county-assessor",
	"hud_fhfa_html":        "hud-fhfa",
}

// IsLocalJSONMode reports whether mode is handled by Wave 2D Category U (Local & Events) JSON formatters (#183-187, #192).
func IsLocalJSONMode(mode string) bool {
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

// FormatLocalJSONDoc formats a Category U local/events/housing API JSON payload into a DeclarativeFormattedDoc.
func FormatLocalJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsLocalJSONMode(mode) || len(raw) == 0 || len(raw) > localMaxJSONBytes {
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

// IsLocalTextMode reports whether mode is handled by Wave 2D Category U text/CSV formatters (#192).
func IsLocalTextMode(mode string) bool {
	return mode == "fhfa_hpi_csv"
}

// FormatLocalTextDoc formats a Category U text/CSV payload into a DeclarativeFormattedDoc.
func FormatLocalTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsLocalTextMode(mode) || len(rawBody) == 0 || len(rawBody) > localMaxCSVBytes {
		return nil, false
	}
	return formatAdapterDSLV2DelimitedRouteParams("hud-fhfa", rawBody, origURL, params)
}

// IsLocalHTMLMode reports whether mode is handled by Wave 2D Category U HTML extractors (#186-189, #191-192).
func IsLocalHTMLMode(mode string) bool {
	_, ok := localDSLV2HTMLModes[mode]
	return ok
}

// LocalRunHTML executes a Category U post-fetch HTML extractor and returns DeclarativePostFetchResult.
func LocalRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := localDSLV2HTMLModes[mode]
	if !ok || ctx == nil || ctx.rawHTML == "" || strings.IndexByte(ctx.rawHTML, '<') < 0 || strings.IndexByte(ctx.rawHTML, '>') < 0 {
		return nil
	}
	rawHTML := ctx.rawHTML
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > localMaxHTMLBytes {
		rawHTML = rawHTML[:localMaxHTMLBytes]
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
