package extract

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"
)

const (
	wave2dSportsMaxJSONBytes = maxSiteJSONBytes
	wave2dSportsMaxTextBytes = 2 * 1024 * 1024
	wave2dSportsMaxHTMLBytes = 1024 * 1024
)

// wave2dSportsMiscDSLV2HTMLModes maps every Category V Sports & Misc HTML mode migrated to its adapter's
// `mode: dsl_v2` htmlRoute (DSL v2 batch 42).
var wave2dSportsMiscDSLV2HTMLModes = map[string]wave2dHTMLRouteTarget{
	"mlb_statsapi_html": {adapterID: "mlb-statsapi", routeIdx: 0},
	"nhl_api_html":      {adapterID: "nhl-api", routeIdx: 0},
	"slideshare_html":   {adapterID: "slide-decks", routeIdx: 0},
	"speakerdeck_html":  {adapterID: "slide-decks", routeIdx: 1},
	"public_share_html": {adapterID: "public-share-links", routeIdx: 0},
	"typeform_html":     {adapterID: "public-forms", routeIdx: 0},
	"jotform_html":      {adapterID: "public-forms", routeIdx: 1},
}

// ── Exported Integration Entrypoints ──────────────────────────────────────────────────────────────

// IsWave2dSportsMiscJSONMode reports whether mode is handled by Category V Sports & Misc JSON formatters (#193-#200).
func IsWave2dSportsMiscJSONMode(mode string) bool {
	switch mode {
	case "mlb_statsapi_json",
		"nhl_api_json",
		"strava_segments_json",
		// typeform_json is a pure-data dslV2 route (DSL v2 batch 18); the legacy name dispatches to it.
		"typeform_json":
		return true
	default:
		return false
	}
}

// FormatWave2dSportsMiscJSONDoc formats a Category V Sports & Misc JSON payload into a DeclarativeFormattedDoc.
func FormatWave2dSportsMiscJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dSportsMiscJSONMode(mode) || len(raw) == 0 || len(raw) > wave2dSportsMaxJSONBytes {
		return nil, false
	}
	payload := bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF"))
	payload = bytes.TrimSpace(payload)
	if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
		return nil, false
	}
	if mode == "typeform_json" {
		// DSL v2 batch 18: the three commerce-social/public-forms twin routes are pure-data dslV2; the kept legacy
		// mode name dispatches to that spec.
		return formatAdapterDSLV2CompanionJSONParams("public-forms", payload, origURL, params)
	}
	if mode == "strava_segments_json" {
		// DSL v2 batch 29: commerce-social/strava-segments is pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSONParams("strava-segments", payload, origURL, params)
	}
	if mode == "mlb_statsapi_json" {
		// DSL v2 batch 30: commerce-social/mlb-statsapi is pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSONParams("mlb-statsapi", payload, origURL, params)
	}
	if mode == "nhl_api_json" {
		// DSL v2 batch 35: commerce-social/nhl-api twin route is pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSONParams("nhl-api", payload, origURL, params)
	}
	return nil, false
}

// FormatWave2dSportsMiscJSONMode formats a Category V JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dSportsMiscJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dSportsMiscJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2dSportsMiscTextMode reports whether mode is handled by Category V Sports & Misc text/CSV formatters (#198).
func IsWave2dSportsMiscTextMode(mode string) bool {
	return mode == "public_share_csv"
}

// FormatWave2dSportsMiscTextDoc formats a Category V text/CSV payload into a DeclarativeFormattedDoc.
func FormatWave2dSportsMiscTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if mode != "public_share_csv" || len(rawBody) == 0 || len(rawBody) > wave2dSportsMaxTextBytes {
		return nil, false
	}
	// DSL v2 batch 35: commerce-social/public-share-links CSV twin routes are pure-data dslV2; the kept legacy mode name dispatches to them.
	return formatAdapterDSLV2DelimitedRouteParams("public-share-links", rawBody, origURL, params)
}

// FormatWave2dSportsMiscTextMode formats a Category V text/CSV payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dSportsMiscTextMode(mode string, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dSportsMiscTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2dSportsMiscHTMLMode reports whether mode is handled by Category V Sports & Misc HTML extractors (#193-#200).
func IsWave2dSportsMiscHTMLMode(mode string) bool {
	_, ok := wave2dSportsMiscDSLV2HTMLModes[mode]
	return ok
}

// Wave2dSportsMiscRunHTML executes a Category V Sports & Misc HTML extractor via its pure-data dslV2 htmlRoute.
func Wave2dSportsMiscRunHTML(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	target, ok := wave2dSportsMiscDSLV2HTMLModes[mode]
	if !ok || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > wave2dSportsMaxHTMLBytes*2 {
		rawHTML = rawHTML[:wave2dSportsMaxHTMLBytes*2]
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = target.adapterID
	}
	out := dispatchLegacyHTMLModeToDSLV2Route(target.adapterID, target.routeIdx, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// RunWave2dSportsMiscHTMLMode executes a Category V HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2dSportsMiscHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := Wave2dSportsMiscRunHTML(mode, rawHTML, baseURL, wave2dSportsDefaultExtractorID(mode))
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave2dSportsDefaultExtractorID(mode string) string {
	switch mode {
	case "mlb_statsapi_html":
		return "mlb-statsapi"
	case "nhl_api_html":
		return "nhl-api"
	case "slideshare_html", "speakerdeck_html":
		return "slide-decks"
	case "public_share_html":
		return "public-share-links"
	case "typeform_html", "jotform_html":
		return "public-forms"
	default:
		return ""
	}
}
