package extract

import (
	"bytes"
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

// IsWave3EduJSONMode reports whether mode is handled by Category B Education JSON formatters (#222-#224).
func IsWave3EduJSONMode(mode string) bool {
	return mode == "coursedog_json"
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
