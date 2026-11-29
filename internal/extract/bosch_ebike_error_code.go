package extract

import (
	"bytes"
	"strings"
)

// Bosch eBike Help Center error-code JSON twin (`bosch-ebike-help` adapter).
//
// help.bosch-ebike.com is a hash-routed SPA: every server path (for example
// /en/help-center/error/6A0004) 302-redirects to `/#/help-center/...`, and the static HTML is only the
// dodo-service-include shell. The error-code page renders the keyless public endpoint
// `GET /v2/error_code?externalID=<3-6 hex>&languageId=<lang>` (robots.txt only disallows /api/*,
// /login and /logout). The endpoint answers one code with one entry per eBike system generation
// (BES2 = Bosch eBike Connect generation, BES3 = smart system):
//
//	{"statusCode":200,"message":"Success","data":[{"generation":"BES3","version":"21.4.0","code":"6A0004",
//	  "severity":"CRITICAL_ERROR","title":"...","description":"...","measures":"...","hidden":false,
//	  "component_name":"Battery","target_release":"MY24.0"}]}
//
// Unknown codes answer HTTP 404 `{"message":"Error Code not found","statusCode":404}` and malformed ids
// HTTP 400; both envelopes are rejected here so they never surface as an adapter document.

const (
	boschEbikeErrorCodeJSONMode    = "bosch_ebike_error_code_json"
	boschEbikeErrorCodeMaxJSON     = 512 * 1024
	boschEbikeErrorCodeMaxEntries  = 16
	boschEbikeErrorCodeMaxTextRune = 4000
)

// IsBoschEbikeErrorCodeJSONMode reports whether mode is the Bosch eBike Help Center error-code formatter.
func IsBoschEbikeErrorCodeJSONMode(mode string) bool {
	return mode == boschEbikeErrorCodeJSONMode
}

func boschEbikeErrorCodeText(v any) string {
	s := strings.TrimSpace(jsonScalarToString(v))
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 || strings.IndexByte(s, '&') >= 0 {
		s = cleanPlainHTMLTextFullDocGo(s)
	}
	s = strings.Join(strings.Fields(s), " ")
	return sliceRunesMax(s, boschEbikeErrorCodeMaxTextRune)
}

func boschEbikeGenerationLabel(gen string) string {
	switch strings.ToUpper(gen) {
	case "BES3":
		return "BES3 (smart system)"
	case "BES2":
		return "BES2 (eBike Connect / Gen 2-4)"
	default:
		return gen
	}
}

// FormatBoschEbikeErrorCodeJSONDoc formats a /v2/error_code response into a per-generation
// code / severity / description / remedy document with one record per generation entry.
func FormatBoschEbikeErrorCodeJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsBoschEbikeErrorCodeJSONMode(mode) || len(raw) == 0 || len(raw) > boschEbikeErrorCodeMaxJSON {
		return nil, false
	}
	payload := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(payload) == 0 || payload[0] != '{' {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(payload)
	if !ok {
		return nil, false
	}
	root, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	if sc := jsonScalarToString(root["statusCode"]); sc != "" && sc != "200" {
		return nil, false
	}
	entries, ok := root["data"].([]any)
	if !ok || len(entries) == 0 {
		return nil, false
	}

	wantCode := strings.ToUpper(strings.TrimSpace(params["code"]))
	type entry struct {
		code, generation, version, severity, component, title, description, remedy, targetRelease string
		hidden                                                                                    bool
	}
	var list []entry
	for _, raw := range entries {
		if len(list) >= boschEbikeErrorCodeMaxEntries {
			break
		}
		obj, isObj := raw.(map[string]any)
		if !isObj {
			continue
		}
		code := strings.ToUpper(strings.TrimSpace(jsonScalarToString(obj["code"])))
		if !validateDeclarativeParam(code, "hex", nil, nil, 3, 6) {
			continue
		}
		if wantCode != "" && code != wantCode {
			continue
		}
		e := entry{
			code:          code,
			generation:    boschEbikeErrorCodeText(obj["generation"]),
			version:       boschEbikeErrorCodeText(obj["version"]),
			severity:      boschEbikeErrorCodeText(obj["severity"]),
			component:     boschEbikeErrorCodeText(obj["component_name"]),
			title:         boschEbikeErrorCodeText(obj["title"]),
			description:   boschEbikeErrorCodeText(obj["description"]),
			remedy:        boschEbikeErrorCodeText(obj["measures"]),
			targetRelease: boschEbikeErrorCodeText(obj["target_release"]),
		}
		if b, isB := obj["hidden"].(bool); isB {
			e.hidden = b
		}
		if e.title == "" && e.description == "" && e.remedy == "" {
			continue
		}
		list = append(list, e)
	}
	if len(list) == 0 {
		return nil, false
	}

	code := list[0].code
	title := "Bosch eBike error code " + code
	esc := escapeMarkdownBracketsOnlyGo

	rows := make([][]string, 0, len(list))
	records := make([]map[string]any, 0, len(list))
	sections := make([]string, 0, len(list))
	for _, e := range list {
		severity := e.severity
		if e.hidden {
			severity = strings.TrimSpace(severity + " (inactive)")
		}
		rows = append(rows, []string{
			esc(boschEbikeGenerationLabel(e.generation)),
			esc(e.code),
			esc(severity),
			esc(e.component),
			esc(e.description),
			esc(e.remedy),
		})
		rec := map[string]any{
			"code":        e.code,
			"generation":  e.generation,
			"severity":    e.severity,
			"title":       e.title,
			"description": e.description,
			"remedy":      e.remedy,
			"hidden":      e.hidden,
		}
		if e.component != "" {
			rec["component"] = e.component
		}
		if e.version != "" {
			rec["version"] = e.version
		}
		if e.targetRelease != "" {
			rec["targetRelease"] = e.targetRelease
		}
		records = append(records, rec)

		head := "## " + esc(boschEbikeGenerationLabel(e.generation))
		if e.title != "" {
			head += ": " + esc(e.title)
		}
		var lines []string
		lines = append(lines, head)
		var facts []string
		facts = append(facts, "- **Code**: "+esc(e.code))
		if severity != "" {
			facts = append(facts, "- **Severity**: "+esc(severity))
		}
		if e.component != "" {
			facts = append(facts, "- **Component**: "+esc(e.component))
		}
		if e.targetRelease != "" {
			facts = append(facts, "- **Release**: "+esc(e.targetRelease))
		}
		lines = append(lines, strings.Join(facts, "\n"))
		if e.description != "" {
			lines = append(lines, "**Description**: "+esc(e.description))
		}
		if e.remedy != "" {
			lines = append(lines, "**Solution steps**: "+esc(e.remedy))
		}
		sections = append(sections, strings.Join(lines, "\n\n"))
	}

	blocks := []string{
		"# " + esc(title),
		formatDeclarativeGFMTable([]string{"Generation", "Code", "Severity", "Component", "Description", "Remedy"}, rows),
	}
	blocks = append(blocks, sections...)

	desc := list[0].title
	if desc == "" {
		desc = list[0].description
	}
	n := len(records)
	doc := &DeclarativeFormattedDoc{
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     records,
		Returned:    &n,
	}
	if strings.HasPrefix(origURL, "https://help.bosch-ebike.com/") {
		doc.Links = []string{origURL}
	}
	doc.Markdown = SanitizeScrapedMarkdown(doc.Markdown)
	if sanitized, okS := sanitizeDeclarativeFormattedDocGo(doc); okS && sanitized != nil {
		return sanitized, true
	}
	return nil, false
}
