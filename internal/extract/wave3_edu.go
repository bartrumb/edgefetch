package extract

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"
)

const (
	wave3EduMaxHTMLBytes = 2 * 1024 * 1024
	wave3EduMaxJSONBytes = maxSiteJSONBytes
)

// wave3EduDSLV2HTMLModes maps Category B Education HTML modes migrated to pure-data dslV2 (DSL v2 batch 45).
var wave3EduDSLV2HTMLModes = map[string]string{
	"finalsite_html":         "finalsite",
	"blackboard_wcm_html":    "blackboard-wcm",
	"edlio_thrillshare_html": "edlio-thrillshare",
	"acalog_html":            "acalog",
	"coursedog_html":         "coursedog",
	"canvas_public_html":     "canvas-public-courses",
	"edx_coursera_html":      "edx-coursera",
	"schema_course_html":     "schema-course",
}

// registerBuiltinHTMLModesWave3Edu registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Edu() {
	registerDSLV2DispatchHTMLModes(wave3EduDSLV2HTMLModes)
}

// IsWave3EduHTMLMode reports whether mode is handled by Category B Education HTML extractors (#217-#225).
func IsWave3EduHTMLMode(mode string) bool {
	_, ok := wave3EduDSLV2HTMLModes[mode]
	return ok
}

// IsWave3EduJSONMode reports whether mode is handled by Category B Education JSON formatters (#222-#224).
func IsWave3EduJSONMode(mode string) bool {
	return mode == "coursedog_json"
}

func wave3EduDefaultExtractorID(mode string) string {
	if mode == "coursedog_json" {
		return "coursedog"
	}
	return wave3EduDSLV2HTMLModes[mode]
}

// Wave3EduRunHTML executes a Category B Education HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3EduRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3EduDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3EduMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3EduMaxHTMLBytes)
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

// FormatWave3EduJSONDoc formats a Category B Education JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3EduJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3EduJSONMode(mode) || len(raw) == 0 || len(raw) > wave3EduMaxJSONBytes {
		return nil, false
	}
	payload := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
		return nil, false
	}
	return formatAdapterDSLV2CompanionJSON("coursedog", payload, origURL)
}

// FormatWave3EduJSONMode formats a Category B Education JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3EduJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3EduJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}
