package extract

import (
	"bytes"
	"encoding/json"
	"strings"
)

const wave2cIpArchivesMaxJSONBytes = maxSiteJSONBytes

var wave2cIpArchivesDSLV2HTMLModes = map[string]string{
	"uspto_patentsview_html":       "uspto-patentsview",
	"uspto_tsdr_html":              "uspto-tsdr",
	"uspto_ppubs_html":             "uspto-ppubs",
	"copyright_office_html":        "copyright-office",
	"loc_gov_html":                 "loc-gov",
	"chronicling_america_html":     "chronicling-america",
	"national_archives_html":       "national-archives",
	"dpla_html":                    "dpla",
	"smithsonian_open_access_html": "smithsonian-open-access",
}

// IsWave2cIpArchivesJSONMode reports whether mode is handled by Group C IP, Archives & Culture JSON formatters.
func IsWave2cIpArchivesJSONMode(mode string) bool {
	switch mode {
	case "uspto_patentsview_json",
		"uspto_tsdr_json",
		"loc_gov_json",
		"chronicling_america_json",
		"national_archives_json",
		"dpla_json",
		"smithsonian_open_access_json",
		"hathitrust_json":
		return true
	default:
		return false
	}
}

// FormatWave2cIpArchivesJSONDoc formats a Group C JSON twin payload into a DeclarativeFormattedDoc.
func FormatWave2cIpArchivesJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2cIpArchivesJSONMode(mode) {
		return nil, false
	}
	if len(raw) == 0 || len(raw) > wave2cIpArchivesMaxJSONBytes {
		return nil, false
	}
	trimmedBytes := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
	if len(trimmedBytes) == 0 || (trimmedBytes[0] != '{' && trimmedBytes[0] != '[') {
		return nil, false
	}
	switch mode {
	case "uspto_patentsview_json":
		return formatAdapterDSLV2HostRouteJSON("uspto-patentsview", "api.patentsview.org", trimmedBytes, origURL)
	case "uspto_tsdr_json":
		return formatAdapterDSLV2CompanionJSON("uspto-tsdr", trimmedBytes, origURL)
	case "national_archives_json":
		return formatAdapterDSLV2CompanionJSON("national-archives", trimmedBytes, origURL)
	case "dpla_json":
		return formatAdapterDSLV2CompanionJSON("dpla", trimmedBytes, origURL)
	case "smithsonian_open_access_json":
		return formatAdapterDSLV2CompanionJSON("smithsonian-open-access", trimmedBytes, origURL)
	case "hathitrust_json":
		return formatAdapterDSLV2CompanionJSONParams("hathitrust", trimmedBytes, origURL, params)
	case "loc_gov_json":
		return formatAdapterDSLV2CompanionJSONParams("loc-gov", trimmedBytes, origURL, params)
	case "chronicling_america_json":
		return formatAdapterDSLV2CompanionJSONParams("chronicling-america", trimmedBytes, origURL, params)
	}
	return nil, false
}

// FormatWave2cIpArchivesJSONMode formats a Group C JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2cIpArchivesJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2cIpArchivesJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2cIpArchivesHTMLMode reports whether mode is handled by Group C IP, Archives & Culture HTML extractors.
func IsWave2cIpArchivesHTMLMode(mode string) bool {
	_, ok := wave2cIpArchivesDSLV2HTMLModes[mode]
	return ok
}

// RunWave2cIpArchivesHTMLMode executes a Group C HTML fallback extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2cIpArchivesHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	adapterID, ok := wave2cIpArchivesDSLV2HTMLModes[mode]
	if !ok || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	res := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, baseURL, nil, adapterID)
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

func wave2cIpArchivesRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave2cIpArchivesDSLV2HTMLModes[mode]
	if !ok || ctx == nil || strings.TrimSpace(ctx.rawHTML) == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	return dispatchLegacyHTMLModeToDSLV2(adapterID, ctx.rawHTML, ctx.baseURL, ctx.getCurrentMD, extractorID)
}
