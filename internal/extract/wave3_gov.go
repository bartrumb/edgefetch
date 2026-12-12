package extract

import (
	"bytes"
	"encoding/json"
	"math"
	"net/url"
	"strconv"
	"strings"
)

var wave3GovTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{"406", "not acceptable", "forbidden"},
	ExtraErrorPrefixes: []string{
		"str_error_page_title",
		"opengov - page not found", "opengov-page not found", "opengov \u2013 page not found", "opengov \u2014 page not found",
	},
	ExtraGenericTitles: []string{
		"welcome to portal home", "search", "message bar",
		"accela citizen access", "selfservice public site", "arcgis hub",
		"public portal", "public portal | civicclerk", "public portal|civicclerk",
		"public portal - civicclerk", "public portal-civicclerk",
		"public portal \u2022 civicclerk", "public portal\u2022civicclerk",
	},
}

const (
	wave3GovMaxHTMLBytes = 2 * 1024 * 1024
	wave3GovMaxJSONBytes = maxSiteJSONBytes
	wave3GovMaxTextBytes = 4 * 1024 * 1024
)

// wave3GovDSLV2HTMLModes maps every Category A Local Government HTML mode migrated to its adapter's `mode: dsl_v2`
// htmlRoute (DSL v2 batches 7 & 44).
var wave3GovDSLV2HTMLModes = map[string]string{
	"boarddocs_html":     "boarddocs",
	"civicclerk_html":    "civicclerk",
	"primegov_html":      "primegov",
	"agenda_portal_html": "agenda-portal-pack",
	"accela_html":        "accela-citizen-access",
	"tyler_energov_html": "tyler-energov",
	"arcgis_hub_html":    "arcgis-hub",
	"govdelivery_html":   "granicus-govdelivery",
	"municipal_cms_html": "municipal-cms-pack",
	"opengov_html":       "opengov-portals",
	"public_bid_html":    "public-bid-portals",
	"junar_tyler_html":   "junar-tyler-data",
}

// wave3GovDSLV2JSONModes maps the JSON modes migrated to their adapter's `dslV2` twin route (DSL v2 batch 7).
var wave3GovDSLV2JSONModes = map[string]string{
	"civicclerk_json":    "civicclerk",
	"tyler_energov_json": "tyler-energov",
	"arcgis_hub_json":    "arcgis-hub",
	"junar_tyler_json":   "junar-tyler-data",
}

// registerBuiltinHTMLModesWave3Gov registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Gov() {
	registerDSLV2DispatchHTMLModes(wave3GovDSLV2HTMLModes)
}

// IsWave3GovHTMLMode reports whether mode is one of the Category A Local Government HTML extractors (#202-#216).
func IsWave3GovHTMLMode(mode string) bool {
	_, ok := wave3GovDSLV2HTMLModes[mode]
	return ok
}

// RunWave3GovHTMLMode executes a Category A HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3GovHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	if !IsWave3GovHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	res := wave3GovRunHTMLModeCore(mode, rawHTML, baseURL, wave3GovDefaultExtractorID(mode))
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

// IsWave3GovJSONMode reports whether mode is one of the Category A Local Government JSON formatters.
func IsWave3GovJSONMode(mode string) bool {
	switch mode {
	case "civicclerk_json",
		"tyler_energov_json",
		"opengov_json",
		"arcgis_hub_json",
		"junar_tyler_json":
		return true
	default:
		return false
	}
}

// FormatWave3GovJSONDoc formats a Category A JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3GovJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3GovJSONMode(mode) || len(raw) == 0 || len(raw) > wave3GovMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	if mode == "opengov_json" {
		// Migrated to the opengov-portals adapter's dslV2 spec (PRIMITIVES-RFC P6). The mode name stays so packs and
		// manifests that still say `uses: legacy/opengov_json` (the frozen pack baseline) validate.
		return formatAdapterDSLV2CompanionJSON("opengov-portals", trimmed, origURL)
	}
	// Every other mode was migrated to its adapter's dslV2 twin route (DSL v2 batch 7).
	return formatAdapterDSLV2CompanionJSON(wave3GovDSLV2JSONModes[mode], trimmed, origURL)
}

// FormatWave3GovJSONMode formats a Category A JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3GovJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3GovJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave3GovTextMode reports whether mode is handled by Category A text/XML/mixed formatters (`boarddocs_text`).
func IsWave3GovTextMode(mode string) bool {
	return mode == "boarddocs_text"
}

// FormatWave3GovTextDoc formats a Category A text/XML/JSON payload (BoardDocs Domino responses).
func FormatWave3GovTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if mode != "boarddocs_text" || len(rawBody) == 0 {
		return nil, false
	}
	if len(rawBody) > wave3GovMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, wave3GovMaxTextBytes)
	}
	// DSL v2 batch 37: public-records/boarddocs is 100% pure-data dslV2 (JSON/XML/HTML multi-format twin spec).
	if len(params) == 0 && origURL != "" {
		if tm, ok := ResolveDeclarativeTwin(origURL); ok && tm != nil && tm.AdapterID == "boarddocs" {
			params = tm.params
		}
	}
	reg := loadRegistry()
	if reg != nil && reg.byID != nil {
		if m := reg.byID["boarddocs"]; m != nil {
			for i := range m.Routes {
				if spec := effectiveRouteDSLV2Spec(m, i); spec != nil {
					return formatDSLV2TwinRouteGo(*spec, rawBody, origURL, params)
				}
			}
		}
	}
	return nil, false
}

// FormatWave3GovTextMode formats a Category A text payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3GovTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3GovTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave3GovDefaultExtractorID(mode string) string {
	switch mode {
	case "govdelivery_html":
		return "granicus-govdelivery"
	case "municipal_cms_html":
		return "municipal-cms-pack"
	case "boarddocs_html":
		return "boarddocs"
	case "civicclerk_html":
		return "civicclerk"
	case "primegov_html":
		return "primegov"
	case "agenda_portal_html":
		return "agenda-portal-pack"
	case "accela_html":
		return "accela-citizen-access"
	case "tyler_energov_html":
		return "tyler-energov"
	case "opengov_html":
		return "opengov-portals"
	case "public_bid_html":
		return "public-bid-portals"
	case "arcgis_hub_html":
		return "arcgis-hub"
	case "junar_tyler_html":
		return "junar-tyler-data"
	default:
		return ""
	}
}

func wave3GovRunHTMLModeCore(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3GovDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3GovMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3GovMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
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

func wave3GovPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3GovStringVal(v), maxLen)
}

func wave3GovStringVal(v any) string {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case json.Number:
		return tv.String()
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		if tv == math.Trunc(tv) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		if tv {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func wave3GovExtractBalancedJSONAfterNeedle(src, needle string, maxScan int) map[string]any {
	var emptyFallback map[string]any
	offset := 0
	for attempt := 0; attempt < 6 && offset < len(src); attempt++ {
		rel := strings.Index(src[offset:], needle)
		if rel < 0 {
			break
		}
		after := offset + rel + len(needle)
		openRel := strings.IndexByte(src[after:], '{')
		if openRel < 0 {
			break
		}
		openIdx := after + openRel
		depth := 0
		inStr := false
		esc := false
		endCap := openIdx + maxScan
		if endCap > len(src) {
			endCap = len(src)
		}
		matchedEnd := -1
		for i := openIdx; i < endCap; i++ {
			ch := src[i]
			if inStr {
				if esc {
					esc = false
				} else if ch == '\\' {
					esc = true
				} else if ch == '"' {
					inStr = false
				}
				continue
			}
			switch ch {
			case '"':
				inStr = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					matchedEnd = i
					if parsed, ok := decodeJSONWithNumbers([]byte(src[openIdx : i+1])); ok {
						if obj, _ := parsed.(map[string]any); obj != nil {
							if len(obj) > 0 {
								return obj
							}
							if emptyFallback == nil {
								emptyFallback = obj
							}
						}
					}
				}
			}
			if matchedEnd >= 0 {
				break
			}
		}
		offset = after
	}
	return emptyFallback
}
