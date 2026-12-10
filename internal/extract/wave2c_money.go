package extract

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	wave2cMoneyMaxJSONBytes = 4 * 1024 * 1024
	wave2cMoneyMaxHTMLBytes = 512 * 1024
	wave2cMoneyMaxRecords   = 25
	wave2cMoneyMaxXMLTokens = 45_000
)

var (
	wave2cMoneyNegShellOpts = waveNegativeShellOpts{
		URL: waveNegativeURLOpts{
			RejectErrorAspx: true,
		},
		Title: waveNegativeTitleOpts{
			ExtraNotFoundSubstrings: []string{"ezsearch - page not found", "ezsearch-page not found"},
		},
		HardBodyMarkers: []string{
			"just a moment...", "_incapsula_resource", "incapsula incident id",
			"request unsuccessful. incapsula", "site under maintenance",
			"scheduled maintenance", "temporarily unavailable", "server error in '/' application",
		},
		ExtraRichBodyMarkers: []string{"<dl"},
		SPAShellMaxBytes:     0,
	}
)

// IsWave2cMoneyJSONMode reports whether mode is handled by Category J (Money, Elections & Contracts) JSON dispatch.
func IsWave2cMoneyJSONMode(mode string) bool {
	switch mode {
	case "fec_json",
		"senate_lda_json",
		"sam_gov_json",
		"grants_gov_json",
		"fpds_sam_awards_json",
		"treasury_fiscal_json",
		"propublica_nonprofit_json",
		"irs_teos_json",
		"opencorporates_json",
		"state_sos_json":
		return true
	default:
		return false
	}
}

// IsWave2cMoneyTextMode reports whether mode is handled by Category J text/XML dispatch.
func IsWave2cMoneyTextMode(mode string) bool {
	return mode == "fpds_atom_xml"
}

// wave2cMoneyDSLV2HTMLModes maps the generic gov HTML modes migrated to their adapter's `mode: dsl_v2` htmlRoute
// (DSL v2 batch 9). The names stay valid so packs and older manifests that still say `uses: legacy/<mode>` keep
// loading and produce the adapter route's output.
var wave2cMoneyDSLV2HTMLModes = map[string]string{
	"irs_teos_html":             "irs-teos",
	"fec_html":                  "fec",
	"senate_lda_html":           "senate-lda",
	"sam_gov_html":              "sam-gov",
	"grants_gov_html":           "grants-gov",
	"fpds_sam_awards_html":      "fpds-sam-contract-awards",
	"treasury_fiscal_html":      "treasury-fiscal-data",
	"fdic_bankfind_html":        "fdic-bankfind",
	"cfpb_complaints_html":      "cfpb-complaints",
	"ncua_html":                 "ncua-credit-unions",
	"propublica_nonprofit_html": "propublica-nonprofits",
}

// IsWave2cMoneyHTMLMode reports whether mode is handled by Category J HTML fallback dispatch.
func IsWave2cMoneyHTMLMode(mode string) bool {
	switch mode {
	case "fec_html",
		"senate_lda_html",
		"sam_gov_html",
		"grants_gov_html",
		"fpds_sam_awards_html",
		"treasury_fiscal_html",
		"propublica_nonprofit_html",
		"irs_teos_html",
		"fdic_bankfind_html",
		"ncua_html",
		"cfpb_complaints_html",
		"opencorporates_html",
		"state_sos_html":
		return true
	default:
		return false
	}
}

// FormatWave2cMoneyJSONMode formats a Category J JSON twin payload and returns rendered markdown.
func FormatWave2cMoneyJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2cMoneyJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	return doc.Markdown, true
}

// FormatWave2cMoneyJSONDoc formats a Category J JSON twin payload into a full DeclarativeFormattedDoc.
func FormatWave2cMoneyJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2cMoneyJSONMode(mode) || len(raw) == 0 || len(raw) > wave2cMoneyMaxJSONBytes {
		return nil, false
	}
	// Every Category J JSON mode is migrated to its adapter's dslV2 spec. The mode names stay so packs and manifests
	// that still say `uses: legacy/<mode>` validate; each runs the adapter's dslV2 twin route.
	switch mode {
	case "treasury_fiscal_json":
		// PRIMITIVES-RFC P7 autoColumns.
		return formatAdapterDSLV2CompanionJSON("treasury-fiscal-data", raw, origURL)
	case "fpds_sam_awards_json":
		// The adapter's first dslV2 route reads the FPDS Atom feed; the contract-awards JSON route is on api.sam.gov.
		return formatAdapterDSLV2HostRouteJSON("fpds-sam-contract-awards", "api.sam.gov", raw, origURL)
	case "sam_gov_json":
		// The legacy mode normalized dates as the api.sam.gov routes do; the first (sam.gov page) route keeps them raw.
		return formatAdapterDSLV2HostRouteJSON("sam-gov", "api.sam.gov", raw, origURL)
	}
	if adapterID := wave2cMoneyJSONModeAdapters[mode]; adapterID != "" {
		return formatAdapterDSLV2CompanionJSON(adapterID, raw, origURL)
	}
	return nil, false
}

// wave2cMoneyJSONModeAdapters maps the migrated Category J JSON modes (DSL v2 batch 6) to the adapter whose first
// dslV2 twin route now formats them.
var wave2cMoneyJSONModeAdapters = map[string]string{
	"fec_json":                  "fec",
	"senate_lda_json":           "senate-lda",
	"grants_gov_json":           "grants-gov",
	"propublica_nonprofit_json": "propublica-nonprofits",
	"irs_teos_json":             "irs-teos",
	"opencorporates_json":       "opencorporates",
	"state_sos_json":            "state-sos-business",
}

// FormatWave2cMoneyTextMode formats a Category J text/XML twin payload (e.g. fpds_atom_xml) and returns rendered markdown.
func FormatWave2cMoneyTextMode(mode string, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2cMoneyTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	return doc.Markdown, true
}

// FormatWave2cMoneyTextDoc formats a Category J text/XML twin payload into a full DeclarativeFormattedDoc.
func FormatWave2cMoneyTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if mode != "fpds_atom_xml" || len(rawBody) == 0 || len(rawBody) > wave2cMoneyMaxJSONBytes {
		return nil, false
	}
	// DSL v2 batch 35: public-records/fpds-sam-contract-awards Atom XML twin routes are pure-data dslV2; the kept legacy mode name dispatches to them.
	return formatAdapterDSLV2XMLRouteParams("fpds-sam-contract-awards", []byte(rawBody), origURL, params)
}

// RunWave2cMoneyHTMLMode runs a Category J HTML fallback extractor and returns rendered markdown.
func RunWave2cMoneyHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res, ok := RunWave2cMoneyHTMLResult(mode, rawHTML, baseURL, "", nil, "")
	if !ok || res == nil {
		return "", false
	}
	return res.Markdown, true
}

// RunWave2cMoneyHTMLResult runs a Category J HTML fallback extractor and returns a full DeclarativePostFetchResult.
func RunWave2cMoneyHTMLResult(
	mode string,
	rawHTML string,
	baseURL string,
	currentMD string,
	htmlToMD func(frag, base string) (string, []string),
	extractorID string,
) (*DeclarativePostFetchResult, bool) {
	if !IsWave2cMoneyHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return nil, false
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil, false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	ctx := &htmlExtractContextDeclHTML{
		u:         u,
		baseURL:   baseURL,
		host:      host,
		path:      u.EscapedPath(),
		parts:     splitNonEmptyEscapedSegments(u.EscapedPath()),
		rawHTML:   rawHTML,
		currentMD: currentMD,
		htmlToMD:  htmlToMD,
	}
	res := wave2cMoneyRunHTML(mode, ctx, extractorID)
	if res == nil {
		return nil, false
	}
	return res, true
}

func wave2cMoneyRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || strings.TrimSpace(ctx.rawHTML) == "" {
		return nil
	}
	if adapterID, ok := wave2cMoneyDSLV2HTMLModes[mode]; ok {
		return dispatchLegacyHTMLModeToDSLV2(adapterID, ctx.rawHTML, ctx.baseURL, ctx.getCurrentMD, extractorID)
	}
	if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &wave2cMoneyNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2cMoneyDefaultExtractorIDForHTMLMode(mode)
	}
	switch mode {
	case "opencorporates_html":
		return wave2cMoneyRunOpenCorporatesHTML(ctx, extractorID)
	case "state_sos_html":
		return wave2cMoneyRunStateSOSHTML(ctx, extractorID)
	default:
		return nil
	}
}

func wave2cMoneyDefaultExtractorIDForHTMLMode(mode string) string {
	switch mode {
	case "fec_html":
		return "fec"
	case "senate_lda_html":
		return "senate-lda"
	case "sam_gov_html":
		return "sam-gov"
	case "grants_gov_html":
		return "grants-gov"
	case "fpds_sam_awards_html":
		return "fpds-sam-contract-awards"
	case "treasury_fiscal_html":
		return "treasury-fiscal-data"
	case "propublica_nonprofit_html":
		return "propublica-nonprofits"
	case "irs_teos_html":
		return "irs-teos"
	case "fdic_bankfind_html":
		return "fdic-bankfind"
	case "ncua_html":
		return "ncua-credit-unions"
	case "cfpb_complaints_html":
		return "cfpb-complaints"
	case "opencorporates_html":
		return "opencorporates"
	case "state_sos_html":
		return "state-sos-business"
	default:
		return ""
	}
}

func wave2cMoneyIntPtr(n int) *int    { v := n; return &v }
func wave2cMoneyBoolPtr(b bool) *bool { v := b; return &v }

func wave2cMoneyPlain(v any, maxLen int) string {
	if v == nil {
		return ""
	}
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2cMoneyFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func wave2cMoneyNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if _, ok := waveCommonMatchISODatePrefix(s, false); ok {
		if _, err := time.Parse("2006-01-02", s[:10]); err != nil {
			return ""
		}
		if len(s) == 10 {
			return s
		}
		for _, layout := range []string{
			time.RFC3339,
			time.RFC3339Nano,
			"2006-01-02T15:04:05-0700",
			"2006-01-02T15:04:05.999999999-0700",
			"2006-01-02T15:04:05",
			"2006-01-02 15:04:05",
		} {
			if _, err := time.Parse(layout, s); err == nil {
				return s
			}
		}
		return s[:10]
	}
	if yyyy, mm, dd, ok := waveCommonParseYMDSlashDate(s, 2, true); ok {
		cand := fmt.Sprintf("%s-%s-%s", yyyy, mm, dd)
		if _, err := time.Parse("2006-01-02", cand); err == nil {
			return cand
		}
	}
	if mm, dd, yyyy, _, ok := waveCommonParseUSSlashDate(s, false); ok {
		mo, err1 := strconv.Atoi(mm)
		dy, err2 := strconv.Atoi(dd)
		yr, err3 := strconv.Atoi(yyyy)
		if err1 == nil && err2 == nil && err3 == nil && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 && yr >= 1900 && yr <= 2100 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
	}
	return ""
}

// ============================================================================
// HTML Fallback Extractors
// ============================================================================

func wave2cMoneyRunOpenCorporatesHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(ctx.rawHTML, wave2cMoneyMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 240)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 240)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave2cMoneyNegShellOpts.Title) {
		return nil
	}

	dl := doc.DLMap("dl.attributes, dl")
	rec := map[string]any{
		"source": "opencorporates",
		"name":   title,
		"url":    ctx.baseURL,
	}
	var bullets []string
	for _, k := range wave2cMoneySortedStringKeys(dl) {
		v := SanitizeSchemaPlainField(dl[k], 300)
		if v == "" {
			continue
		}
		vLow := strings.ToLower(v)
		// Rule 5: omit login-gated OpenCorporates placeholders honestly
		if strings.Contains(vLow, "please log in to see this data") || strings.Contains(vLow, "log in to view") {
			continue
		}
		bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+v)
		kLow := strings.ToLower(k)
		switch {
		case strings.Contains(kLow, "company number"):
			rec["companyNumber"] = v
		case strings.Contains(kLow, "status"):
			rec["status"] = v
		case strings.Contains(kLow, "incorporation date"):
			if d := wave2cMoneyNormalizeDate(v); d != "" {
				rec["incorporationDate"] = d
			}
		case strings.Contains(kLow, "company type"):
			rec["companyType"] = v
		case strings.Contains(kLow, "jurisdiction"):
			rec["jurisdiction"] = v
		case strings.Contains(kLow, "registered address") || strings.Contains(kLow, "agent address"):
			rec["registeredAddress"] = v
		}
	}
	if len(bullets) == 0 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
		Links:       []string{ctx.baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2cMoneyIntPtr(1),
		Returned:    wave2cMoneyIntPtr(1),
		Truncated:   wave2cMoneyBoolPtr(false),
	}
}

func wave2cMoneyRunStateSOSHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(ctx.rawHTML, wave2cMoneyMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 240)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 240)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave2cMoneyNegShellOpts.Title) {
		return nil
	}
	var bullets []string
	for _, tr := range doc.TableRows("table") {
		if len(tr) >= 2 && tr[0] != "" && tr[1] != "" {
			k := SanitizeSchemaPlainField(strings.TrimSuffix(tr[0], ":"), 80)
			v := SanitizeSchemaPlainField(tr[1], 300)
			if k != "" && v != "" {
				bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+v)
			}
			if len(bullets) >= 20 {
				break
			}
		}
	}
	dl := doc.DLMap("dl")
	for _, k := range wave2cMoneySortedStringKeys(dl) {
		v := SanitizeSchemaPlainField(dl[k], 300)
		if v != "" {
			bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+v)
		}
		if len(bullets) >= 20 {
			break
		}
	}
	var paras []string
	seenP := make(map[string]bool)
	for _, sel := range []string{"main p, #main-content p, article p, form p", "p"} {
		for _, p := range doc.Select(sel, 12) {
			txt := SanitizeSchemaPlainField(p.Text(), 500)
			if len(txt) >= 24 && !seenP[txt] {
				seenP[txt] = true
				paras = append(paras, txt)
			}
		}
		if len(paras) > 0 {
			break
		}
	}
	if len(bullets) == 0 && len(paras) == 0 {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	rec := map[string]any{
		"source": "state-sos-business",
		"title":  title,
		"url":    ctx.baseURL,
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{ctx.baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2cMoneyIntPtr(1),
		Returned:    wave2cMoneyIntPtr(1),
		Truncated:   wave2cMoneyBoolPtr(false),
	}
}

func wave2cMoneySortedStringKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
