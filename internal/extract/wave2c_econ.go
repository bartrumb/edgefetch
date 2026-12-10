package extract

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	wave2cEconMaxRecords   = 25
	wave2cEconMaxJSONBytes = 4 * 1024 * 1024
	wave2cEconMaxHTMLBytes = 512 * 1024
)

var (
	wave2cEconNegShellOpts = waveNegativeShellOpts{
		URL: waveNegativeURLOpts{
			ExtraURLSubstrings: []string{"missing_key.html"},
		},
		Title: waveNegativeTitleOpts{
			AllowTrailingPunctGeneric: true,
			ExtraNotFoundWordTokens:   []string{"missing key", "invalid key", "invalid api key"},
			ExtraErrorSuffixes:        []string{"error - st. louis fed", "error-st. louis fed"},
			ExtraGenericTitles:        []string{"career", "careers", "job detail", "job details"},
		},
		HardBodyMarkers:  []string{"the requested url was rejected", "missing_key.html", "invalid api key"},
		SPAShellMaxBytes: 4096,
	}
	wave2cEconJSONErrorOpts = waveJSONErrorOpts{}
	wave2cEconFinalizeOpts  = waveFinalizeOpts{SanitizeScrapedMD: true, PublishedMeta: true}
	wave2cEconRxTitleSplit  = newLazyRegexp(`\s*:\s+|\s+:\s*|\s*\|\s*|\s+[-\x{2013}\x{2014}]\s+`)
)

// IsWave2cEconJSONMode reports whether mode is handled by the Category K Economy & Statistics JSON formatter.
func IsWave2cEconJSONMode(mode string) bool {
	switch mode {
	case "bls_json",
		"census_json",
		"eia_json",
		"usda_fdc_json",
		"usda_nass_json":
		return true
	default:
		return false
	}
}

// FormatWave2cEconJSONMode formats a Category K Economy & Statistics JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2cEconJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := wave2cEconFormatJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// wave2cEconDSLV2HTMLModes maps the generic gov HTML modes migrated to their adapter's `mode: dsl_v2` htmlRoute
// (DSL v2 batch 10). The names stay valid so packs and older manifests that still say `uses: legacy/<mode>` keep
// loading and produce the adapter route's output.
var wave2cEconDSLV2HTMLModes = map[string]string{
	"bls_html":               "bls",
	"bea_html":               "bea",
	"census_html":            "census",
	"eia_html":               "eia",
	"usda_fdc_html":          "usda-nass-fdc",
	"college_scorecard_html": "college-scorecard",
	"nces_ipeds_html":        "nces-ipeds",
}

// IsWave2cEconHTMLMode reports whether mode is handled by the Category K Economy & Statistics HTML extractor.
func IsWave2cEconHTMLMode(mode string) bool {
	switch mode {
	case "fred_html",
		"bls_html",
		"bea_html",
		"census_html",
		"eia_html",
		"usda_fdc_html",
		"college_scorecard_html",
		"nces_ipeds_html":
		return true
	default:
		return false
	}
}

// RunWave2cEconHTMLMode executes a Category K HTML fallback extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2cEconHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := wave2cEconRunHTMLResult(mode, rawHTML, baseURL, wave2cEconDefaultExtractorIDForHTMLMode(mode))
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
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

func wave2cEconDefaultExtractorIDForHTMLMode(mode string) string {
	switch mode {
	case "fred_html":
		return "fred"
	case "bls_html":
		return "bls"
	case "bea_html":
		return "bea"
	case "census_html":
		return "census"
	case "eia_html":
		return "eia"
	case "usda_fdc_html":
		return "usda-nass-fdc"
	case "college_scorecard_html":
		return "college-scorecard"
	case "nces_ipeds_html":
		return "nces-ipeds"
	default:
		return ""
	}
}

func wave2cEconFormatJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2cEconJSONMode(mode) {
		return nil, false
	}
	if len(raw) == 0 || len(raw) > wave2cEconMaxJSONBytes {
		return nil, false
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	if mode == "usda_nass_json" {
		// Migrated to the usda-nass-fdc adapter's QuickStats dslV2 route (DSL v2 batch 2). The mode name stays so packs
		// and manifests that still say `uses: legacy/usda_nass_json` (the frozen pack baseline) keep validating.
		return formatAdapterDSLV2HostRouteJSON("usda-nass-fdc", "quickstats.nass.usda.gov", []byte(trimmed), origURL)
	}
	if mode == "bls_json" {
		// DSL v2 batch 30: public-records/bls is 100% pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSON("bls", []byte(trimmed), origURL)
	}
	if mode == "usda_fdc_json" {
		// DSL v2 batch 30: research-health/usda-nass-fdc is 100% pure-data dslV2; the kept legacy mode name dispatches to FDC.
		return formatAdapterDSLV2HostRouteJSON("usda-nass-fdc", "api.nal.usda.gov", []byte(trimmed), origURL)
	}
	if mode == "eia_json" {
		// DSL v2 batch 32: public-records/eia is 100% pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSON("eia", []byte(trimmed), origURL)
	}
	if mode == "census_json" {
		// DSL v2 batch 36: public-records/census is 100% pure-data dslV2 (all 4 twin routes inherit the shared P35 spec).
		return formatAdapterDSLV2CompanionJSONParams("census", []byte(trimmed), origURL, params)
	}
	return nil, false
}

func wave2cEconRunHTMLResult(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2cEconHTMLMode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2cEconDefaultExtractorIDForHTMLMode(mode)
	}
	if adapterID, ok := wave2cEconDSLV2HTMLModes[mode]; ok {
		return dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, baseURL, nil, extractorID)
	}
	if waveCommonHasNegativeShell("", rawHTML, "", baseURL, &wave2cEconNegShellOpts) {
		return nil
	}
	if mode == "fred_html" {
		return wave2cEconExtractFredHTML(rawHTML, baseURL, extractorID)
	}
	return nil
}

func wave2cEconIntPtr(n int) *int {
	v := n
	return &v
}

func wave2cEconBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2cEconPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2cEconFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func wave2cEconParseFloat(v any) (float64, bool) {
	if f, ok := jsonValueToFloat(v); ok {
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, true
		}
		return 0, false
	}
	s := strings.TrimSpace(jsonScalarToString(v))
	if s == "" {
		return 0, false
	}
	s = strings.ReplaceAll(s, ",", "")
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func wave2cEconNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if _, ok := waveCommonMatchISODatePrefix(s, false); ok {
		if _, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return s
		}
		return ""
	}
	if mm, dd, yyyy, _, ok := waveCommonParseUSSlashDate(s, false); ok {
		mo, _ := strconv.Atoi(mm)
		dy, _ := strconv.Atoi(dd)
		yr, _ := strconv.Atoi(yyyy)
		if yr >= 1700 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
	}
	return ""
}

// ── Category K HTML Fallback Extractors & Negative Guards ─────────────────────────────────────────

func wave2cEconIsGenericTitle(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return trimmed == "" || waveCommonIsGenericTitle(trimmed, &wave2cEconNegShellOpts.Title)
}

func wave2cEconCleanCompositeTitle(raw string) string {
	clean := SanitizeSchemaPlainField(raw, 256)
	if clean == "" {
		return ""
	}
	if !wave2cEconIsGenericTitle(clean) {
		parts := wave2cEconRxTitleSplit.Split(clean, 8)
		if len(parts) <= 1 {
			return clean
		}
		var kept []string
		dropped := false
		for _, p := range parts {
			seg := strings.TrimSpace(strings.Trim(p, ":|-"))
			if seg == "" || wave2cEconIsGenericTitle(seg) {
				dropped = true
				continue
			}
			kept = append(kept, seg)
		}
		if !dropped {
			return clean
		}
		if len(kept) > 0 {
			return SanitizeSchemaPlainField(strings.Join(kept, " — "), 256)
		}
	}
	return ""
}

func wave2cEconPickNonGenericTitle(doc *HTMLDoc, rawHTML, baseURL string) string {
	if doc != nil {
		if h1 := wave2cEconCleanCompositeTitle(doc.Text("h1")); h1 != "" {
			return h1
		}
	}
	if ogTitle := wave2cEconCleanCompositeTitle(extractMetaContentDeclHTML(rawHTML, "og:title")); ogTitle != "" {
		return ogTitle
	}
	if quickTitle := wave2cEconCleanCompositeTitle(extractTitleLinearQuick(rawHTML)); quickTitle != "" {
		return quickTitle
	}
	if doc != nil {
		if docTitle := wave2cEconCleanCompositeTitle(doc.Text("title")); docTitle != "" {
			return docTitle
		}
		for _, h2 := range doc.Select("main h2, article h2, h2", 6) {
			if cand := wave2cEconCleanCompositeTitle(h2.Text()); cand != "" {
				return cand
			}
		}
	}
	siteName := wave2cEconCleanCompositeTitle(extractMetaContentDeclHTML(rawHTML, "og:site_name"))
	slugTitle := wave2cEconCleanCompositeTitle(ExtractSlugTitleFromURL(baseURL))
	if siteName != "" && slugTitle != "" && !strings.EqualFold(siteName, slugTitle) {
		return SanitizeSchemaPlainField(siteName+" — "+slugTitle, 256)
	}
	if slugTitle != "" {
		return slugTitle
	}
	if siteName != "" {
		return siteName
	}
	if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil && u.Hostname() != "" {
		return SanitizeSchemaPlainField(strings.ToLower(u.Hostname()), 256)
	}
	return ""
}

func wave2cEconExtractFredHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2cEconMaxHTMLBytes)
	title := wave2cEconPickNonGenericTitle(doc, rawHTML, baseURL)
	if title == "" || waveCommonIsNegativeTitle(title, &wave2cEconNegShellOpts.Title) {
		return nil
	}
	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:description"), 1000)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 1000)
	}
	seriesID := ""
	if u, err := url.Parse(baseURL); err == nil {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 2 && strings.EqualFold(parts[0], "series") {
			seriesID = SanitizeSchemaPlainField(parts[1], 64)
		}
	}
	specs := doc.DLMap("dl")
	var bullets []string
	if seriesID != "" {
		bullets = append(bullets, "- **Series ID**: `"+seriesID+"`")
	}
	keys := make([]string, 0, len(specs))
	for k := range specs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v := SanitizeSchemaPlainField(specs[k], 200); v != "" {
			bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+v)
		}
	}
	// The "Explore Our Apps" waffle menu (rendered twice: desktop + mobile) and the hidden graph copyright note are
	// site chrome; skip their paragraphs so they neither leak into the body nor consume the 12-paragraph budget.
	chrome := doc.Select("#switch-prod-list, .switch-products-list, .copyright-note", 16)
	var paras []string
	seenPara := make(map[string]bool)
	considered := 0
	for _, p := range doc.Select("main p, article p, p", 64) {
		if wave2cEconFredIsChrome(p, chrome) {
			continue
		}
		considered++
		if considered > 12 {
			break
		}
		if txt := SanitizeSchemaPlainField(p.Text(), 800); len(txt) >= 20 && !seenPara[txt] {
			seenPara[txt] = true
			paras = append(paras, txt)
		}
	}
	tableMD := wave2cEconFredObservationsTable(doc)
	if tableMD == "" {
		tableMD, _ = waveCommonExtractTableBlock(doc, "table", wave2cEconMaxRecords, false)
	}
	if len(bullets) == 0 && desc == "" && len(paras) == 0 && tableMD == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	rec := map[string]any{
		"source": "fred",
		"title":  title,
		"url":    baseURL,
	}
	if seriesID != "" {
		rec["seriesId"] = seriesID
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2cEconIntPtr(1),
		Returned:    wave2cEconIntPtr(1),
		Truncated:   wave2cEconBoolPtr(false),
	}
}

// wave2cEconFredIsChrome reports whether p is (or sits inside) one of the FRED site-chrome nodes.
func wave2cEconFredIsChrome(p *HTMLNode, chrome []*HTMLNode) bool {
	for _, c := range chrome {
		if p.SameNode(c) || p.IsDescendantOf(c) {
			return true
		}
	}
	return false
}

// wave2cEconFredObservationsTable renders FRED's header-less `#recent-obs` table ("Q3 2026:" | "33,056.203" | "")
// as a named "Period | Value" table, skipping the trailing single-cell "View All" navigation row.
func wave2cEconFredObservationsTable(doc *HTMLDoc) string {
	var rows [][]string
	for _, r := range doc.TableRows("#recent-obs") {
		if len(r) < 2 {
			continue
		}
		period := strings.TrimSpace(strings.TrimSuffix(SanitizeSchemaPlainField(r[0], 48), ":"))
		value := SanitizeSchemaPlainField(r[1], 48)
		if period == "" || value == "" {
			continue
		}
		rows = append(rows, []string{period, value})
		if len(rows) >= wave2cEconMaxRecords {
			break
		}
	}
	if len(rows) == 0 {
		return ""
	}
	return formatDeclarativeGFMTable([]string{"Period", "Value"}, rows)
}
