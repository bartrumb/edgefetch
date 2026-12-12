package extract

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"
)

const (
	wave3CommMaxHTMLBytes = 2 * 1024 * 1024
	wave3CommMaxJSONBytes = maxSiteJSONBytes
)

// wave3CommunityDSLV2HTMLModes maps every Category E Community HTML mode migrated to its adapter's
// `mode: dsl_v2` htmlRoute (DSL v2 batch 43).
var wave3CommunityDSLV2HTMLModes = map[string]string{
	"wild_apricot_html":       "wild-apricot",
	"association_ams_html":    "association-ams-pack",
	"bikereg_usacycling_html": "bikereg-usacycling",
	"lemmy_html":              "lemmy",
	"fediverse_pack_html":     "fediverse-pack",
}

func registerBuiltinHTMLModesWave3Community() {
	registerDSLV2DispatchHTMLModes(wave3CommunityDSLV2HTMLModes)
}

// IsWave3CommunityHTMLMode reports whether mode is handled by Category E Community HTML extractors (#243-#250).
func IsWave3CommunityHTMLMode(mode string) bool {
	_, ok := wave3CommunityDSLV2HTMLModes[mode]
	return ok
}

// IsWave3CommunityJSONMode reports whether mode is handled by Category E Community JSON formatters (#245-#250).
func IsWave3CommunityJSONMode(mode string) bool {
	switch mode {
	case "runsignup_json",
		"bikereg_json",
		"lemmy_json",
		"fediverse_pack_json":
		return true
	default:
		return false
	}
}

func wave3CommDefaultExtractorID(mode string) string {
	switch mode {
	case "wild_apricot_html":
		return "wild-apricot"
	case "association_ams_html":
		return "association-ams-pack"
	case "runsignup_json":
		return "runsignup"
	case "bikereg_usacycling_html", "bikereg_json":
		return "bikereg-usacycling"
	case "lemmy_html", "lemmy_json":
		return "lemmy"
	case "fediverse_pack_html", "fediverse_pack_json":
		return "fediverse-pack"
	default:
		return ""
	}
}

// Wave3CommunityRunHTML executes a Category E Community HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3CommunityRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3CommunityDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3CommMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3CommMaxHTMLBytes)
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

// FormatWave3CommunityJSONDoc formats a Category E Community JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3CommunityJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3CommunityJSONMode(mode) || len(raw) == 0 || len(raw) > wave3CommMaxJSONBytes {
		return nil, false
	}
	payload := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
		return nil, false
	}
	if mode == "fediverse_pack_json" {
		// DSL v2 batch 25: the three fediverse-pack twin routes inherit one shared pure-data dslV2 spec (P35).
		return formatAdapterDSLV2CompanionJSONParams("fediverse-pack", payload, origURL, params)
	}
	if mode == "lemmy_json" {
		// DSL v2 batch 35: all five lemmy v3 JSON twin routes inherit one shared pure-data dslV2 spec (P35).
		return formatAdapterDSLV2CompanionJSONParams("lemmy", payload, origURL, params)
	}
	if mode == "runsignup_json" {
		// DSL v2 batch 36: commerce-social/runsignup is 100% pure-data dslV2 (both twin routes inherit the shared P35 spec).
		return formatAdapterDSLV2CompanionJSONParams("runsignup", payload, origURL, params)
	}
	if mode == "bikereg_json" {
		// DSL v2 batch 36: commerce-social/bikereg-usacycling twin routes inherit the shared pure-data dslV2 spec (P35).
		return formatAdapterDSLV2CompanionJSONParams("bikereg-usacycling", payload, origURL, params)
	}
	return nil, false
}

// FormatWave3CommunityJSONMode formats a Category E Community JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3CommunityJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3CommunityJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}
