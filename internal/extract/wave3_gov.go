package extract

import (
	"bytes"
	"encoding/json"
	stdhtml "html"
	"math"
	"strconv"
	"strings"
)

const (
	wave3GovMaxHTMLBytes = 2 * 1024 * 1024
	wave3GovMaxJSONBytes = 4 * 1024 * 1024
	wave3GovMaxTextBytes = 4 * 1024 * 1024
	wave3GovMaxRecords   = 25
)

var (
	wave3GovTitleOpts = waveNegativeTitleOpts{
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
	wave3GovNegShellOpts = waveNegativeShellOpts{
		SPAShellMaxBytes:     8192,
		ExtraRichBodyMarkers: []string{"__og_zeus_global_vars", "reporting-classic-app", "window.gon"},
		URL: waveNegativeURLOpts{
			RejectErrorAspx:  true,
			RejectLoginPaths: true,
		},
		Title: wave3GovTitleOpts,
		HardBodyMarkers: []string{
			"just a moment...", "error from cloudfront", "the request could not be satisfied",
			"<title>not acceptable</title>", "window.kpsdk", "kp_uidz",
			"_incapsula_resource", "incapsula incident", "x-amzn-waf-action",
		},
	}
	wave3GovJSONErrorOpts = waveJSONErrorOpts{
		CheckStatusFailWords: true,
		CheckMessageMaxKeys:  3,
	}
	wave3GovFinalizeOpts = waveFinalizeOpts{
		MaxRecords:        wave3GovMaxRecords,
		SanitizeScrapedMD: true,
		EscapeRawHTML:     true,
		SetReturnedTotal:  true,
	}
	wave3GovRxDateLike = newLazyRegexp(`\b(?:\d{4}-\d{2}-\d{2}|\d{1,2}/\d{1,2}/\d{2,4}|(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]*\s+\d{1,2},\s+\d{4})\b`)
)

// wave3GovDSLV2HTMLModes maps the HTML modes migrated to their adapter's `mode: dsl_v2` htmlRoute (DSL v2 batch 7).
// The names stay registered as dispatchers so packs and older manifests that still say `uses: legacy/<mode>` keep
// loading and produce the adapter route's output.
var wave3GovDSLV2HTMLModes = map[string]string{
	"boarddocs_html":     "boarddocs",
	"civicclerk_html":    "civicclerk",
	"primegov_html":      "primegov",
	"agenda_portal_html": "agenda-portal-pack",
	"accela_html":        "accela-citizen-access",
	"tyler_energov_html": "tyler-energov",
	"arcgis_hub_html":    "arcgis-hub",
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
	for _, mode := range []string{
		"govdelivery_html",
		"municipal_cms_html",
		"opengov_html",
		"public_bid_html",
		"junar_tyler_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return wave3GovRunHTMLModeCore(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3GovHTMLMode reports whether mode is one of the Category A Local Government HTML extractors (#202-#216).
func IsWave3GovHTMLMode(mode string) bool {
	switch mode {
	case "govdelivery_html",
		"municipal_cms_html",
		"boarddocs_html",
		"civicclerk_html",
		"primegov_html",
		"agenda_portal_html",
		"accela_html",
		"tyler_energov_html",
		"opengov_html",
		"public_bid_html",
		"arcgis_hub_html",
		"junar_tyler_html":
		return true
	default:
		return false
	}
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
	switch mode {
	case "boarddocs_text":
		return waveCommonFormatTextMode(rawBody, wave3GovMaxTextBytes, params, origURL, wave3GovFormatBoardDocsText, wave3GovFinalizeOpts)
	default:
		return nil, false
	}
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
	if adapterID, ok := wave3GovDSLV2HTMLModes[mode]; ok {
		return dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, baseURL, nil, extractorID)
	}
	if len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3GovMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3GovMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	probeLower := asciiLowerExtractString(probe)
	urlLower := asciiLowerExtractString(baseURL)

	// Cheap byte prefilter BEFORE common negative-shell checks or DOM extraction.
	if !wave3GovMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if waveCommonHasNegativeShell("", rawHTML, probeLower, urlLower, &wave3GovNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3GovDefaultExtractorID(mode)
	}

	switch mode {
	case "govdelivery_html":
		return wave3GovExtractGovDeliveryHTML(rawHTML, probeLower, baseURL, extractorID)
	case "municipal_cms_html":
		return wave3GovExtractMunicipalCMSHTML(rawHTML, probeLower, baseURL, extractorID)
	case "opengov_html":
		return wave3GovExtractOpenGovHTML(rawHTML, probeLower, baseURL, extractorID)
	case "public_bid_html":
		return wave3GovExtractPublicBidHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	case "junar_tyler_html":
		return wave3GovExtractJunarTylerHTML(rawHTML, probeLower, baseURL, urlLower, extractorID)
	default:
		return nil
	}
}

func wave3GovMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "govdelivery_html":
		return strings.Contains(probeLower, "shared_bulletin") ||
			strings.Contains(probeLower, "bulletin_display") ||
			strings.Contains(probeLower, "bulletin_content") ||
			strings.Contains(probeLower, "bulletin_subject") ||
			strings.Contains(probeLower, "bulletin_body") ||
			strings.Contains(urlLower, "govdelivery.com")
	case "municipal_cms_html":
		return strings.Contains(probeLower, "revize") ||
			strings.Contains(probeLower, "opencities") ||
			strings.Contains(probeLower, "visioninternet") ||
			strings.Contains(probeLower, "revizebaseurl")
	case "opengov_html":
		return strings.Contains(probeLower, "opengov") ||
			strings.Contains(probeLower, "window.__og_zeus") ||
			strings.Contains(probeLower, "rapp_standalone") ||
			strings.Contains(urlLower, "opengov.com")
	case "public_bid_html":
		return strings.Contains(probeLower, "bidnet") ||
			strings.Contains(probeLower, "bonfirehub") ||
			strings.Contains(probeLower, "bidsync") ||
			strings.Contains(probeLower, "periscope") ||
			strings.Contains(probeLower, "mets-field") ||
			strings.Contains(urlLower, "bidnetdirect.com") ||
			strings.Contains(urlLower, "bonfirehub.com") ||
			strings.Contains(urlLower, "bidsync.com")
	case "junar_tyler_html":
		return strings.Contains(probeLower, "junar") ||
			strings.Contains(probeLower, "datastreambox") ||
			strings.Contains(probeLower, "datastream/datatable") ||
			strings.Contains(probeLower, "dataviews/") ||
			strings.Contains(urlLower, "junar.com") ||
			strings.Contains(urlLower, "data.paloalto.gov") ||
			strings.Contains(urlLower, "data.tylertech.com")
	default:
		return false
	}
}

// ── Shared Negative-Shell, Sanitizing & DOM Helpers ──────────────────────────────────────────────

func wave3GovPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3GovStringVal(v), maxLen)
}

func wave3GovFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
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

func wave3GovMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func wave3GovSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func wave3GovIntPtr(n int) *int {
	v := n
	return &v
}

func wave3GovBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave3GovAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3GovExtractByID(rawHTML, tagName, id string) string {
	if strings.EqualFold(tagName, "div") {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "div", func(attrStr string) bool {
			v, okID := getAttrValueLinearDeclHTML(attrStr, "id")
			return okID && strings.EqualFold(strings.TrimSpace(v), id)
		}, 0)
		if !ok {
			return ""
		}
		if inner, okB := extractBalancedDivAtDeclHTML(rawHTML, open.index); okB {
			return inner
		}
		return ""
	}
	inner, ok := findElementInnerLinearDeclHTML(rawHTML, tagName, func(attrStr string) bool {
		v, okID := getAttrValueLinearDeclHTML(attrStr, "id")
		return okID && strings.EqualFold(strings.TrimSpace(v), id)
	}, 0)
	if !ok {
		return ""
	}
	return inner
}

func wave3GovExtractByClassSub(rawHTML, tagName, classNeedle string) string {
	needle := strings.ToLower(classNeedle)
	if strings.EqualFold(tagName, "div") {
		open, ok := findOpenTagLinearDeclHTML(rawHTML, "div", func(attrStr string) bool {
			v, okC := getAttrValueLinearDeclHTML(attrStr, "class")
			return okC && strings.Contains(strings.ToLower(v), needle)
		}, 0)
		if !ok {
			return ""
		}
		if inner, okB := extractBalancedDivAtDeclHTML(rawHTML, open.index); okB {
			return inner
		}
		return ""
	}
	inner, ok := findElementInnerLinearDeclHTML(rawHTML, tagName, func(attrStr string) bool {
		v, okC := getAttrValueLinearDeclHTML(attrStr, "class")
		return okC && strings.Contains(strings.ToLower(v), needle)
	}, 0)
	if !ok {
		return ""
	}
	return inner
}

func wave3GovFragToMD(frag, baseURL string) string {
	if strings.TrimSpace(frag) == "" {
		return ""
	}
	doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         false,
		IncludeImages:           false,
		IsFragment:              true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return strings.TrimSpace(doc.Markdown)
}

func wave3GovExtractLinks(frag, baseURL string, maxLinks int) []struct{ Text, URL string } {
	anchors := waveCommonExtractAnchors(frag, maxLinks*3)
	out := make([]struct{ Text, URL string }, 0, maxLinks)
	seen := make(map[string]bool)
	for _, a := range anchors {
		if len(out) >= maxLinks {
			break
		}
		u := SanitizeSchemaHTTPSURL(stdhtml.UnescapeString(strings.TrimSpace(a[0])), baseURL)
		if u == "" || seen[u] {
			continue
		}
		txt := waveCommonCleanText(a[1])
		if txt == "" {
			continue
		}
		seen[u] = true
		out = append(out, struct{ Text, URL string }{Text: txt, URL: u})
	}
	return out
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

func wave3GovHasType(obj map[string]any, wanted ...string) bool {
	ts := strings.ToLower(jsonLDTypeStringDeclHTML(obj))
	if ts == "" {
		return false
	}
	for _, part := range strings.Split(ts, ",") {
		p := strings.TrimSpace(part)
		if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
			p = p[idx+1:]
		}
		if idx := strings.LastIndexByte(p, ':'); idx >= 0 {
			p = p[idx+1:]
		}
		for _, w := range wanted {
			if p == strings.ToLower(w) {
				return true
			}
		}
	}
	return false
}

func wave3GovNameField(v any) string {
	switch tv := v.(type) {
	case string:
		return waveCommonCleanText(tv)
	case map[string]any:
		if n := waveCommonCleanText(wave3GovStringVal(tv["name"])); n != "" {
			return n
		}
		if d := wave3GovMap(tv["data"]); d != nil {
			return waveCommonCleanText(wave3GovStringVal(d["name"]))
		}
		return ""
	case []any:
		var parts []string
		for _, el := range tv {
			if n := wave3GovNameField(el); n != "" {
				parts = append(parts, n)
			}
		}
		return strings.Join(parts, ", ")
	default:
		return ""
	}
}

func wave3GovStripHeaderChrome(rawHTML string) string {
	out := rawHTML
	for _, tag := range []string{"header", "nav"} {
		for i := 0; i < 6; i++ {
			open, ok := findOpenTagLinearDeclHTML(out, tag, nil, 0)
			if !ok {
				break
			}
			_, closeEnd, okClose := findCloseTagLinearDeclHTML(out, tag, open.openEnd)
			if !okClose {
				break
			}
			out = out[:open.index] + " " + out[closeEnd:]
		}
	}
	return out
}

func wave3GovCapRecords(recs []map[string]any, total int) ([]map[string]any, *int, *int, *bool) {
	if len(recs) == 0 {
		return nil, nil, nil, nil
	}
	if total < len(recs) {
		total = len(recs)
	}
	if len(recs) > wave3GovMaxRecords {
		recs = recs[:wave3GovMaxRecords]
		return recs, wave3GovIntPtr(total), wave3GovIntPtr(len(recs)), wave3GovBoolPtr(true)
	}
	trunc := total > len(recs)
	if trunc {
		return recs, wave3GovIntPtr(total), wave3GovIntPtr(len(recs)), wave3GovBoolPtr(true)
	}
	return recs, wave3GovIntPtr(total), wave3GovIntPtr(len(recs)), nil
}

func wave3GovMDCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

// ── #202 Granicus GovDelivery (`govdelivery_html`) ───────────────────────────────────────────────

func wave3GovExtractGovDeliveryBodyFrag(slimHTML string) string {
	for _, id := range []string{"bulletin_body", "bulletin_content", "shared_bulletin"} {
		if frag := wave3GovExtractByID(slimHTML, "div", id); frag != "" {
			return frag
		}
	}
	for _, cls := range []string{"bulletin_body", "bulletin_content"} {
		if frag := wave3GovExtractByClassSub(slimHTML, "div", cls); frag != "" {
			return frag
		}
	}
	// Email HTML inside #bulletin_body / #bulletin_content frequently contains unclosed <div> tags
	// that cause balanced-div depth matching to reach EOF. Slice boundedly up to bulletin_footer / </body>.
	for _, id := range []string{"bulletin_body", "bulletin_content", "shared_bulletin"} {
		open, ok := findOpenTagLinearDeclHTML(slimHTML, "div", func(attrStr string) bool {
			v, okID := getAttrValueLinearDeclHTML(attrStr, "id")
			return okID && strings.EqualFold(strings.TrimSpace(v), id)
		}, 0)
		if !ok || open.selfClosing || open.openEnd >= len(slimHTML) {
			continue
		}
		tail := slimHTML[open.openEnd:]
		if len(tail) > 262_144 {
			tail = truncateUTF8SafeFullDocGo(tail, 262_144)
		}
		endIdx := len(tail)
		for _, stopNeedle := range []string{`id="bulletin_footer"`, `id='bulletin_footer'`, `class="bulletin_footer"`, `class='bulletin_footer'`, "</body", "</html"} {
			if idx := indexFoldASCIIExtract(tail, stopNeedle); idx >= 0 && idx < endIdx {
				if lt := strings.LastIndexByte(tail[:idx], '<'); lt >= 0 {
					endIdx = lt
				} else {
					endIdx = idx
				}
			}
		}
		if endIdx > 0 {
			return tail[:endIdx]
		}
	}
	if mFrag, okM := findElementInnerLinearDeclHTML(slimHTML, "main", nil, 0); okM && strings.TrimSpace(mFrag) != "" {
		return mFrag
	}
	if aFrag, okA := findElementInnerLinearDeclHTML(slimHTML, "article", nil, 0); okA && strings.TrimSpace(aFrag) != "" {
		return aFrag
	}
	// Email-style GovDelivery templates wrap the entire bulletin inside a layout <table>.
	bestTable := ""
	pos := 0
	for i := 0; i < 8 && pos < len(slimHTML); i++ {
		openT, okT := findOpenTagLinearDeclHTML(slimHTML, "table", nil, pos)
		if !okT {
			break
		}
		if openT.selfClosing {
			pos = openT.openEnd
			continue
		}
		innerT, okInner := findElementInnerLinearDeclHTML(slimHTML, "table", nil, openT.index)
		if okInner && len(innerT) > len(bestTable) {
			bestTable = innerT
		}
		pos = openT.openEnd
		if okInner {
			pos = openT.openEnd + len(innerT)
		}
	}
	if len(strings.Fields(waveCommonCleanText(bestTable))) >= 5 {
		return bestTable
	}
	if bFrag, okB := findElementInnerLinearDeclHTML(slimHTML, "body", nil, 0); okB {
		return bFrag
	}
	return ""
}

func wave3GovExtractGovDeliveryHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	headProbe := rawHTML
	if len(headProbe) > 131_072 {
		headProbe = truncateUTF8SafeFullDocGo(headProbe, 131_072)
	}
	slimHTML := stripScriptsAndStylesDeclHTML(rawHTML)
	if len(slimHTML) > 393_216 {
		slimHTML = truncateUTF8SafeFullDocGo(slimHTML, 393_216)
	}

	subjFrag := wave3GovFirstNonEmpty(
		wave3GovExtractByClassSub(slimHTML, "h1", "bulletin_subject"),
		wave3GovExtractByClassSub(slimHTML, "div", "bulletin_subject"),
	)
	h1 := wave3GovFirstNonEmpty(waveCommonCleanText(subjFrag), waveCommonExtractH1(slimHTML))
	if h1 != "" && waveCommonIsGenericTitle(h1, &wave3GovTitleOpts) {
		h1 = ""
	}
	title := wave3GovFirstNonEmpty(h1, waveCommonExtractMetaBounded(headProbe, "og:title"), waveCommonCleanText(extractTitleLinearQuick(headProbe)))
	if title == "" || waveCommonIsNegativeTitle(title, &wave3GovTitleOpts) || waveCommonIsGenericTitle(title, &wave3GovTitleOpts) {
		return nil
	}

	bodyFrag := wave3GovExtractGovDeliveryBodyFrag(slimHTML)
	var bodyMD string
	if strings.TrimSpace(bodyFrag) != "" {
		doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+bodyFrag+"</body></html>", FullExtractOptions{
			BaseURL:                 baseURL,
			OnlyMainContent:         false,
			IncludeImages:           false,
			IsFragment:              false,
			SkipUniversalExtractors: true,
			SkipPlainText:           true,
		})
		bodyMD = strings.TrimSpace(doc.Markdown)
	}
	if len(strings.Fields(bodyMD)) < 5 {
		return nil
	}

	headerFrag := wave3GovExtractByID(slimHTML, "div", "bulletin_header")
	headerTxt := waveCommonCleanText(headerFrag)
	pubDate := wave3GovRxDateLike.FindString(headerTxt + " " + waveCommonCleanText(wave3GovExtractByID(slimHTML, "div", "bulletin_footer")))

	var links []string
	seen := make(map[string]bool)
	for _, lk := range wave3GovExtractLinks(bodyFrag, baseURL, 25) {
		wave3GovAddLink(&links, seen, lk.URL, baseURL)
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Platform**: Granicus GovDelivery\n")
	if pubDate != "" {
		md.WriteString("- **Date**: ")
		md.WriteString(pubDate)
		md.WriteByte('\n')
	}
	if headerTxt != "" && len(headerTxt) <= 180 {
		md.WriteString("- **Sender**: ")
		md.WriteString(headerTxt)
		md.WriteByte('\n')
	}
	md.WriteString("\n## Bulletin\n\n")
	md.WriteString(bodyMD)
	md.WriteByte('\n')

	rec := map[string]any{
		"source": "granicus-govdelivery",
		"title":  title,
		"url":    baseURL,
	}
	if pubDate != "" {
		rec["date"] = pubDate
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   waveCommonExtractMetaBounded(headProbe, "description"),
		PublishedTime: pubDate,
		Markdown:      md.String(),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3GovIntPtr(1),
		Returned:      wave3GovIntPtr(1),
	}
}

// ── #203 Municipal CMS Pack (`municipal_cms_html`) ───────────────────────────────────────────────

func wave3GovExtractMunicipalCMSHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	platform := "revize"
	if strings.Contains(probeLower, "opencities") || strings.Contains(probeLower, "visioninternet") {
		platform = "opencities"
	}
	headProbe := rawHTML
	if len(headProbe) > 131_072 {
		headProbe = truncateUTF8SafeFullDocGo(headProbe, 131_072)
	}
	slimHTML := stripScriptsAndStylesDeclHTML(rawHTML)
	if len(slimHTML) > 786_432 {
		slimHTML = truncateUTF8SafeFullDocGo(slimHTML, 786_432)
	}

	ogTitle := waveCommonExtractMetaBounded(headProbe, "og:title")
	pageTitle := waveCommonCleanText(extractTitleLinearQuick(headProbe))
	h1 := waveCommonExtractH1(slimHTML)
	if h1 != "" {
		if waveCommonIsNegativeTitle(h1, &wave3GovTitleOpts) {
			return nil
		}
		if waveCommonIsGenericTitle(h1, &wave3GovTitleOpts) {
			h1 = ""
		}
	}
	title := wave3GovFirstNonEmpty(h1, ogTitle, pageTitle)
	if title == "" || waveCommonIsNegativeTitle(title, &wave3GovTitleOpts) || waveCommonIsGenericTitle(title, &wave3GovTitleOpts) {
		return nil
	}

	var bodyFrag string
	if bodyFrag = wave3GovExtractByID(slimHTML, "div", "main-content"); bodyFrag == "" {
		if bodyFrag = wave3GovExtractByID(slimHTML, "div", "main"); bodyFrag == "" {
			if bodyFrag = wave3GovExtractByID(slimHTML, "div", "post"); bodyFrag == "" {
				if bodyFrag = wave3GovExtractByID(slimHTML, "main", "main"); bodyFrag == "" {
					if bodyFrag = wave3GovExtractByClassSub(slimHTML, "div", "document-center"); bodyFrag == "" {
						bodyFrag = wave3GovExtractByClassSub(slimHTML, "div", "main-content")
					}
				}
			}
		}
	}
	if bodyFrag == "" {
		if mFrag, okM := findElementInnerLinearDeclHTML(slimHTML, "main", nil, 0); okM {
			bodyFrag = mFrag
		} else if aFrag, okA := findElementInnerLinearDeclHTML(slimHTML, "article", nil, 0); okA {
			bodyFrag = aFrag
		}
	}
	if len(bodyFrag) > 80*1024 {
		bodyFrag = truncateUTF8SafeFullDocGo(bodyFrag, 80*1024)
	}
	bodyMD := wave3GovFragToMD(bodyFrag, baseURL)

	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)
	linkSource := bodyFrag
	if linkSource == "" {
		linkSource = slimHTML
	}
	for _, lk := range wave3GovExtractLinks(linkSource, baseURL, 40) {
		lowU := strings.ToLower(lk.URL)
		if strings.HasSuffix(lowU, ".pdf") || strings.Contains(lowU, "document_center") ||
			strings.Contains(lowU, "agenda") || strings.Contains(lowU, "minutes") ||
			strings.Contains(lowU, "revize") {
			if !seen[lk.URL] {
				wave3GovAddLink(&links, seen, lk.URL, baseURL)
				recs = append(recs, map[string]any{
					"source":   "municipal-cms-pack",
					"platform": platform,
					"title":    lk.Text,
					"url":      lk.URL,
				})
			}
		}
	}
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 12 {
		return nil
	}

	desc := waveCommonExtractMetaBounded(headProbe, "description")
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **CMS Platform**: ")
	md.WriteString(platform)
	md.WriteByte('\n')
	if desc != "" {
		md.WriteString("- **Summary**: ")
		md.WriteString(desc)
		md.WriteByte('\n')
	}
	if len(recs) > 0 {
		md.WriteString("\n## Documents & Resources\n\n| Title | URL |\n|---|---|\n")
		capN := len(recs)
		if capN > wave3GovMaxRecords {
			capN = wave3GovMaxRecords
		}
		for _, r := range recs[:capN] {
			md.WriteString("| ")
			md.WriteString(wave3GovMDCell(wave3GovStringVal(r["title"])))
			md.WriteString(" | ")
			md.WriteString(wave3GovMDCell(wave3GovStringVal(r["url"])))
			md.WriteString(" |\n")
		}
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}

	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       total,
		Returned:    ret,
		Truncated:   trunc,
	}
}

// ── #204 BoardDocs (`boarddocs_text` & `boarddocs_html`) ─────────────────────────────────────────

func wave3GovFormatBoardDocsText(rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawBody, "\ufeff"))
	if trimmed == "" {
		return nil, false
	}
	low := asciiLowerExtractString(trimmed)
	if strings.Contains(low, "error from cloudfront") ||
		strings.Contains(low, "the request could not be satisfied") ||
		strings.Contains(low, "<title>404") ||
		strings.Contains(low, "<h1>403") {
		return nil, false
	}

	orgLabel := wave3GovFirstNonEmpty(params["org"], params["state"], "BoardDocs")
	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)

	if trimmed[0] == '{' || trimmed[0] == '[' {
		parsed, ok := decodeJSONWithNumbers([]byte(trimmed))
		if !ok || parsed == nil {
			return nil, false
		}
		var arr []any
		if m := wave3GovMap(parsed); m != nil {
			if waveCommonIsJSONError(m, &wave3GovJSONErrorOpts) {
				return nil, false
			}
			arr = wave3GovSlice(m["meetings"])
			if arr == nil {
				arr = wave3GovSlice(m["items"])
			}
			if arr == nil {
				arr = wave3GovSlice(m["data"])
			}
		} else {
			arr = wave3GovSlice(parsed)
		}
		for _, el := range arr {
			m := wave3GovMap(el)
			if m == nil {
				continue
			}
			name := wave3GovFirstNonEmpty(wave3GovPlain(m["name"], 200), wave3GovPlain(m["title"], 200), wave3GovPlain(m["description"], 200))
			if name == "" {
				continue
			}
			dt := wave3GovFirstNonEmpty(wave3GovPlain(m["date"], 48), wave3GovPlain(m["startDate"], 48))
			u := SanitizeSchemaHTTPSURL(wave3GovStringVal(m["url"]), origURL)
			if u != "" {
				wave3GovAddLink(&links, seen, u, origURL)
			}
			rec := map[string]any{"source": "boarddocs", "title": name}
			if dt != "" {
				rec["date"] = dt
			}
			if u != "" {
				rec["url"] = u
			}
			recs = append(recs, rec)
		}
	} else {
		// Domino XML (<meetings><meeting>...) or HTML fragment
		for _, tag := range []string{"meeting", "agendaitem", "item"} {
			blocks := findAllLinearElementInnersGo(trimmed, tag, 60)
			if len(blocks) == 0 {
				continue
			}
			for _, b := range blocks {
				name := wave3GovFirstNonEmpty(
					waveCommonCleanText(extractXMLTagTextGo(b, "name")),
					waveCommonCleanText(extractXMLTagTextGo(b, "title")),
					waveCommonCleanText(extractXMLTagTextGo(b, "subject")),
				)
				if name == "" {
					continue
				}
				dt := wave3GovFirstNonEmpty(
					waveCommonCleanText(extractXMLTagTextGo(b, "date")),
					waveCommonCleanText(extractXMLTagTextGo(b, "start")),
				)
				id := waveCommonCleanText(extractXMLTagTextGo(b, "id"))
				rec := map[string]any{"source": "boarddocs", "title": name}
				if dt != "" {
					rec["date"] = dt
				}
				if id != "" {
					rec["id"] = id
				}
				recs = append(recs, rec)
			}
			if len(recs) > 0 {
				break
			}
		}
		if len(recs) == 0 {
			for _, lk := range wave3GovExtractLinks(trimmed, origURL, 30) {
				wave3GovAddLink(&links, seen, lk.URL, origURL)
				recs = append(recs, map[string]any{
					"source": "boarddocs",
					"title":  lk.Text,
					"url":    lk.URL,
				})
			}
		}
	}

	if len(recs) == 0 {
		return nil, false
	}

	title := "BoardDocs Meetings: " + strings.ToUpper(orgLabel)
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n| Item | Date | ID / Link |\n|---|---|---|\n")
	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	for _, r := range capped {
		md.WriteString("| ")
		md.WriteString(wave3GovMDCell(wave3GovStringVal(r["title"])))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["date"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["url"]), wave3GovStringVal(r["id"]), "-")))
		md.WriteString(" |\n")
	}

	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  md.String(),
		Links:     links,
		Records:   capped,
		Total:     total,
		Returned:  ret,
		Truncated: trunc,
	}, true
}

// ── #205 CivicClerk (`civicclerk_json` & `civicclerk_html`) ──────────────────────────────────────

// ── #206 PrimeGov (`primegov_html`; the JSON twins are `dsl: 2`) ────────────────────────────────────────────

// ── #207 Agenda Portal Pack (`agenda_portal_html`) ───────────────────────────────────────────────

// ── #209 Accela Citizen Access (`accela_html`, strictly read-only GET) ───────────────────────────

// ── #210 Tyler EnerGov (`tyler_energov_json` & `tyler_energov_html`) ────────────────────────────

// ── #211 OpenGov Portals (`opengov_json` & `opengov_html`) ───────────────────────────────────────

func wave3GovExtractOpenGovHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	rawTitle := waveCommonCleanText(extractTitleLinearQuick(rawHTML))
	if waveCommonIsNegativeTitle(rawTitle, &wave3GovTitleOpts) {
		return nil
	}

	var entityName, fiscalYear, desc string
	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)

	hasGonAssign := strings.Contains(rawHTML, "window.gon =") || strings.Contains(rawHTML, "window.gon=")
	hasOpenGovMarkers := hasGonAssign ||
		strings.Contains(rawHTML, "window.__data") ||
		strings.Contains(rawHTML, "__OG_ZEUS_GLOBAL_VARS") ||
		strings.Contains(rawHTML, "reporting-classic-app")
	if hasOpenGovMarkers {
		var gon map[string]any
		if strings.Contains(rawHTML, "window.gon =") {
			gon = wave3GovExtractBalancedJSONAfterNeedle(rawHTML, "window.gon =", 262144)
		}
		if gon == nil && strings.Contains(rawHTML, "window.gon=") {
			gon = wave3GovExtractBalancedJSONAfterNeedle(rawHTML, "window.gon=", 262144)
		}
		if gon == nil && strings.Contains(rawHTML, "window.__data =") {
			gon = wave3GovExtractBalancedJSONAfterNeedle(rawHTML, "window.__data =", 262144)
		}
		if gon == nil && strings.Contains(rawHTML, "window.__data=") {
			gon = wave3GovExtractBalancedJSONAfterNeedle(rawHTML, "window.__data=", 262144)
		}
		if gon != nil {
			entityName = wave3GovFirstNonEmpty(
				wave3GovPlain(getByDotPath(gon, "entity.name"), 180),
				wave3GovPlain(getByDotPath(gon, "site.name"), 180),
				wave3GovPlain(gon["entityName"], 180),
			)
			fiscalYear = wave3GovPlain(gon["currentFiscalYear"], 24)
			if views := wave3GovSlice(gon["views"]); len(views) > 0 {
				for _, v := range views {
					vm := wave3GovMap(v)
					if vm == nil {
						continue
					}
					vt := wave3GovFirstNonEmpty(wave3GovPlain(vm["title"], 180), wave3GovPlain(vm["name"], 180))
					if vt != "" {
						recs = append(recs, map[string]any{
							"source": "opengov-portals",
							"title":  vt,
							"id":     wave3GovPlain(vm["id"], 64),
						})
					}
				}
			}
		}
		if zeus := wave3GovExtractBalancedJSONAfterNeedle(rawHTML, "window.__OG_ZEUS_GLOBAL_VARS", 131072); zeus != nil {
			entityName = wave3GovFirstNonEmpty(entityName, wave3GovPlain(zeus["entityName"], 180), wave3GovPlain(zeus["title"], 180))
		}
	}

	h1 := waveCommonExtractH1(rawHTML)
	if h1 != "" && waveCommonIsNegativeTitle(h1, &wave3GovTitleOpts) {
		return nil
	}
	ogTitle := waveCommonExtractMetaBounded(rawHTML, "og:title")
	desc = waveCommonExtractMetaBounded(rawHTML, "description")
	if waveCommonIsNegativeTitle(ogTitle, &wave3GovTitleOpts) || waveCommonIsNegativeTitle(desc, &wave3GovTitleOpts) {
		return nil
	}
	title := wave3GovFirstNonEmpty(entityName, h1, ogTitle, rawTitle)
	if title == "" && (hasOpenGovMarkers || strings.Contains(strings.ToLower(baseURL), "opengov.com")) {
		if descTitle := wave3GovPlain(desc, 140); descTitle != "" && !waveCommonIsGenericTitle(descTitle, &wave3GovTitleOpts) {
			title = descTitle
		} else if host := waveCommonHostOf(baseURL); host != "" {
			title = "OpenGov Transparency — " + host
		}
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave3GovTitleOpts) || waveCommonIsGenericTitle(title, &wave3GovTitleOpts) {
		return nil
	}

	for _, lk := range wave3GovExtractLinks(rawHTML, baseURL, 25) {
		if strings.Contains(strings.ToLower(lk.URL), "opengov.com") {
			wave3GovAddLink(&links, seen, lk.URL, baseURL)
		}
	}

	bodyMD := wave3GovFragToMD(wave3GovFirstNonEmpty(wave3GovExtractByID(rawHTML, "main", "main"), wave3GovExtractByID(rawHTML, "div", "App")), baseURL)
	hasTransparencySignal := hasOpenGovMarkers && (desc != "" || len(links) > 0 || strings.Contains(strings.ToLower(baseURL), "/transparency"))
	if len(recs) == 0 && entityName == "" && len(strings.Fields(bodyMD)) < 15 && !hasTransparencySignal {
		return nil
	}
	if len(recs) == 0 {
		rec := map[string]any{
			"source": "opengov-portals",
			"title":  title,
			"url":    baseURL,
		}
		if desc != "" {
			rec["description"] = desc
		}
		recs = append(recs, rec)
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Platform**: OpenGov Portal\n")
	if fiscalYear != "" {
		md.WriteString("- **Fiscal Year**: ")
		md.WriteString(fiscalYear)
		md.WriteByte('\n')
	}
	if desc != "" {
		md.WriteString("- **Description**: ")
		md.WriteString(desc)
		md.WriteByte('\n')
	}
	if bodyMD != "" {
		md.WriteByte('\n')
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       total,
		Returned:    ret,
		Truncated:   trunc,
	}
}

// ── #212 Public Bid Portals (`public_bid_html`) ──────────────────────────────────────────────────

func wave3GovExtractPublicBidHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	platform := "bidnet"
	if strings.Contains(probeLower, "bonfirehub") || strings.Contains(urlLower, "bonfirehub.com") {
		platform = "bonfire"
	} else if strings.Contains(probeLower, "bidsync") || strings.Contains(probeLower, "periscope") || strings.Contains(urlLower, "bidsync.com") {
		platform = "periscope"
	}

	// Strip header/nav (including BidNet's header .loginWindow password dropdown!) before checking bid content.
	mainSource := wave3GovStripHeaderChrome(rawHTML)
	mainLower := asciiLowerExtractString(mainSource)

	// Extract BidNet .mets-field pairs (using balanced div scanner because mets-field contains nested label/body divs)
	type kvPair struct{ K, V string }
	var fields []kvPair
	pos := 0
	for i := 0; i < 60 && pos < len(mainSource); i++ {
		open, ok := findOpenTagLinearDeclHTML(mainSource, "div", func(attrStr string) bool {
			c, okC := getAttrValueLinearDeclHTML(attrStr, "class")
			if !okC {
				return false
			}
			lc := strings.ToLower(c)
			return strings.Contains(lc, "mets-field") && !strings.Contains(lc, "mets-field-body") && !strings.Contains(lc, "mets-field-label")
		}, pos)
		if !ok {
			break
		}
		chunk, okDiv := extractBalancedDivAtDeclHTML(mainSource, open.index)
		if !okDiv {
			pos = open.openEnd
			continue
		}
		pos = open.openEnd + len(chunk)
		lbl := waveCommonCleanText(wave3GovExtractByClassSub(chunk, "div", "mets-field-label"))
		if lbl == "" {
			lbl = waveCommonCleanText(wave3GovExtractByClassSub(chunk, "span", "mets-field-label"))
		}
		val := waveCommonCleanText(wave3GovExtractByClassSub(chunk, "div", "mets-field-body"))
		if val == "" {
			val = waveCommonCleanText(wave3GovExtractByClassSub(chunk, "span", "mets-field-body"))
		}
		if lbl != "" && val != "" {
			fields = append(fields, kvPair{K: strings.TrimSuffix(lbl, ":"), V: val})
		}
	}

	var orgName string
	for _, obj := range extractJSONLDObjectsDeclHTML(rawHTML, 20) {
		if wave3GovHasType(obj, "Organization", "GovernmentOrganization") {
			orgName = wave3GovNameField(obj["name"])
			break
		}
	}

	h1 := waveCommonExtractH1(mainSource)
	if h1 == "" {
		h1 = waveCommonExtractH1(rawHTML)
	}
	title := wave3GovFirstNonEmpty(h1, waveCommonExtractMetaBounded(rawHTML, "og:title"), waveCommonCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || waveCommonIsNegativeTitle(title, &wave3GovTitleOpts) || waveCommonIsGenericTitle(title, &wave3GovTitleOpts) {
		return nil
	}

	// Collect solicitation links
	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)
	for _, lk := range wave3GovExtractLinks(mainSource, baseURL, 40) {
		lowU := strings.ToLower(lk.URL)
		if strings.Contains(lowU, "/solicitations/") ||
			strings.Contains(lowU, "/portal/opportunities/") ||
			strings.Contains(lowU, "biddetail") {
			wave3GovAddLink(&links, seen, lk.URL, baseURL)
			recs = append(recs, map[string]any{
				"source":   "public-bid-portals",
				"platform": platform,
				"title":    lk.Text,
				"url":      lk.URL,
			})
		}
	}

	hasBidData := len(fields) > 0 || len(recs) > 0
	if !hasBidData {
		// Genuinely login-gated detail/download pages without bid metadata -> return nil so ClassifyContentState emits login_wall!
		if strings.Contains(mainLower, `type="password"`) ||
			strings.Contains(mainLower, `type='password'`) ||
			strings.Contains(mainLower, "register to download") ||
			strings.Contains(mainLower, "must be logged in") ||
			strings.Contains(mainLower, "sign in to view") ||
			strings.Contains(mainLower, "log in to view") {
			return nil
		}
		bodyMD := wave3GovFragToMD(mainSource, baseURL)
		if len(strings.Fields(bodyMD)) < 25 {
			return nil
		}
	}

	if len(recs) == 0 {
		rec := map[string]any{
			"source":   "public-bid-portals",
			"platform": platform,
			"title":    title,
			"url":      baseURL,
		}
		if orgName != "" {
			rec["agency"] = orgName
		}
		for _, f := range fields {
			lk := strings.ToLower(f.K)
			switch {
			case strings.Contains(lk, "closing") || strings.Contains(lk, "due"):
				rec["closingDate"] = f.V
			case strings.Contains(lk, "reference") || strings.Contains(lk, "solicitation") || strings.Contains(lk, "bid number"):
				rec["solicitationId"] = f.V
			case strings.Contains(lk, "location") || strings.Contains(lk, "state"):
				rec["location"] = f.V
			}
		}
		recs = append(recs, rec)
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Platform**: ")
	md.WriteString(platform)
	md.WriteByte('\n')
	if orgName != "" {
		md.WriteString("- **Agency**: ")
		md.WriteString(orgName)
		md.WriteByte('\n')
	}
	for _, f := range fields {
		md.WriteString("- **")
		md.WriteString(f.K)
		md.WriteString("**: ")
		md.WriteString(f.V)
		md.WriteByte('\n')
	}
	if desc := waveCommonExtractMetaBounded(rawHTML, "description"); desc != "" {
		md.WriteString("\n## Solicitation Summary\n\n")
		md.WriteString(desc)
		md.WriteByte('\n')
	}
	if mainFrag, okM := findElementInnerLinearDeclHTML(mainSource, "main", nil, 0); okM {
		if mainMD := wave3GovFragToMD(mainFrag, baseURL); mainMD != "" && len(strings.Fields(mainMD)) >= 10 {
			md.WriteString("\n## Details\n\n")
			md.WriteString(mainMD)
			md.WriteByte('\n')
		}
	}
	if len(recs) > 1 {
		md.WriteString("\n## Open Solicitations\n\n| Solicitation | URL |\n|---|---|\n")
		cappedTmp, _, _, _ := wave3GovCapRecords(recs, len(recs))
		for _, r := range cappedTmp {
			md.WriteString("| ")
			md.WriteString(wave3GovMDCell(wave3GovStringVal(r["title"])))
			md.WriteString(" | ")
			md.WriteString(wave3GovMDCell(wave3GovStringVal(r["url"])))
			md.WriteString(" |\n")
		}
	}

	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: waveCommonExtractMetaBounded(rawHTML, "description"),
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       total,
		Returned:    ret,
		Truncated:   trunc,
	}
}

// ── #213 ArcGIS Hub (`arcgis_hub_json` & `arcgis_hub_html`) ────────────────────────────────────

// ── #216 Junar & Tyler Data & Insights (`junar_tyler_json` & `junar_tyler_html`) ─────────────────

func wave3GovExtractJunarTylerHTML(rawHTML, probeLower, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	h1 := waveCommonExtractH1(rawHTML)
	title := wave3GovFirstNonEmpty(h1, waveCommonExtractMetaBounded(rawHTML, "og:title"), waveCommonCleanText(extractTitleLinearQuick(rawHTML)))
	if title == "" || waveCommonIsNegativeTitle(title, &wave3GovTitleOpts) || waveCommonIsGenericTitle(title, &wave3GovTitleOpts) {
		return nil
	}

	dsFrag := wave3GovFirstNonEmpty(
		wave3GovExtractByClassSub(rawHTML, "div", "dataStreamBox"),
		wave3GovExtractByClassSub(rawHTML, "div", "datastream"),
		wave3GovExtractByID(rawHTML, "main", "main"),
	)
	bodyMD := wave3GovFragToMD(dsFrag, baseURL)

	var links []string
	seen := make(map[string]bool)
	var recs []map[string]any
	for _, lk := range wave3GovExtractLinks(wave3GovFirstNonEmpty(dsFrag, rawHTML), baseURL, 35) {
		lowU := strings.ToLower(lk.URL)
		if strings.Contains(lowU, "/dataviews/") || strings.Contains(lowU, "/datastreams/") || strings.HasSuffix(lowU, ".csv") {
			wave3GovAddLink(&links, seen, lk.URL, baseURL)
			recs = append(recs, map[string]any{
				"source": "junar-tyler-data",
				"title":  lk.Text,
				"url":    lk.URL,
			})
		}
	}
	if len(recs) == 0 && len(strings.Fields(bodyMD)) < 10 && !strings.Contains(probeLower, "datatable") {
		return nil
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{
			"source": "junar-tyler-data",
			"title":  title,
			"url":    baseURL,
		})
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Platform**: Junar / Tyler Open Data\n")
	if bodyMD != "" {
		md.WriteByte('\n')
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}
	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: waveCommonExtractMetaBounded(rawHTML, "description"),
		Markdown:    md.String(),
		Links:       links,
		Records:     capped,
		Total:       total,
		Returned:    ret,
		Truncated:   trunc,
	}
}
