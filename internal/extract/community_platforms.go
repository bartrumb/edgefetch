package extract

import (
	"bytes"
)

const (
	communityMaxHTMLBytes = 2 * 1024 * 1024
	communityMaxJSONBytes = maxSiteJSONBytes
)

// communityDSLV2HTMLModes maps every Community HTML mode migrated to its adapter's `mode: dsl_v2` htmlRoute.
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

// IsCommunityJSONMode reports whether mode is handled by Community JSON formatters.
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

// FormatCommunityJSONDoc formats a Community JSON twin payload into DeclarativeFormattedDoc.
func FormatCommunityJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsCommunityJSONMode(mode) || len(raw) == 0 || len(raw) > communityMaxJSONBytes {
		return nil, false
	}
	payload := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
		return nil, false
	}
	if mode == "fediverse_pack_json" {
		// The three fediverse-pack twin routes inherit one shared pure-data dslV2 spec.
		return formatAdapterDSLV2CompanionJSONParams("fediverse-pack", payload, origURL, params)
	}
	if mode == "lemmy_json" {
		// All five lemmy v3 JSON twin routes inherit one shared pure-data dslV2 spec.
		return formatAdapterDSLV2CompanionJSONParams("lemmy", payload, origURL, params)
	}
	if mode == "runsignup_json" {
		// commerce-social/runsignup is 100% pure-data dslV2 (both twin routes inherit the shared P35 spec).
		return formatAdapterDSLV2CompanionJSONParams("runsignup", payload, origURL, params)
	}
	if mode == "bikereg_json" {
		// commerce-social/bikereg-usacycling twin routes inherit the shared pure-data dslV2 spec.
		return formatAdapterDSLV2CompanionJSONParams("bikereg-usacycling", payload, origURL, params)
	}
	return nil, false
}
