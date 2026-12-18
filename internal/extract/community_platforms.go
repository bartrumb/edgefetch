package extract

import (
	"bytes"
)

const (
	communityMaxHTMLBytes = 2 * 1024 * 1024
	communityMaxJSONBytes = maxSiteJSONBytes
)

// communityDSLV2HTMLModes maps every Category E Community HTML mode migrated to its adapter's
// `mode: dsl_v2` htmlRoute (DSL v2 batch 43).
var communityDSLV2HTMLModes = map[string]string{
	"wild_apricot_html":       "wild-apricot",
	"association_ams_html":    "association-ams-pack",
	"bikereg_usacycling_html": "bikereg-usacycling",
	"lemmy_html":              "lemmy",
	"fediverse_pack_html":     "fediverse-pack",
}

func registerBuiltinHTMLModesCommunity() {
	registerDSLV2DispatchHTMLModes(communityDSLV2HTMLModes)
}

// IsCommunityJSONMode reports whether mode is handled by Category E Community JSON formatters (#245-#250).
func IsCommunityJSONMode(mode string) bool {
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

// FormatCommunityJSONDoc formats a Category E Community JSON twin payload into DeclarativeFormattedDoc.
func FormatCommunityJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsCommunityJSONMode(mode) || len(raw) == 0 || len(raw) > communityMaxJSONBytes {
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
