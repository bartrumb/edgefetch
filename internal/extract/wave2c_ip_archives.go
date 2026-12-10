package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	wave2cIpArchivesMaxRecords   = 25
	wave2cIpArchivesMaxJSONBytes = 4 * 1024 * 1024
	wave2cIpArchivesMaxHTMLBytes = 512 * 1024
)

var (
	wave2cIpRxYearMonth = newLazyRegexp(`^(\d{4})-(0[1-9]|1[0-2])$`)
	wave2cIpRxYearOnly  = newLazyRegexp(`^(1[6-9]\d{2}|20\d{2}|2100)$`)

	wave2cIpNegShellOpts = waveNegativeShellOpts{
		Title: waveNegativeTitleOpts{
			ExtraNotFoundWordTokens: []string{"missing key", "invalid key", "invalid api key", "smithsonian request verification"},
			ExtraGenericTitles: []string{
				"search", "copyright public records system",
				"national archives nextgen catalog", "uspto",
				"patent public search", "dpla",
			},
		},
		HardBodyMarkers: []string{
			"<title>error 403 forbidden</title>", "the requested url was rejected",
			"smithsonian request verification", "x-amzn-waf-action", "challenge.js", "invalid api key",
		},
		CheckAppRootPrefix:   true,
		ExtraSPAShellMarkers: []string{`<div class="layout"></div>`, `<div class="layout">`},
		SPAShellMaxBytes:     32768,
	}
	wave2cIpJSONErrorOpts = waveJSONErrorOpts{
		CheckUnboundedDetail: true,
		CheckMessageMaxKeys:  -1,
	}
	wave2cIpFinalizeOpts    = waveFinalizeOpts{SanitizeScrapedMD: true, PublishedMeta: true}
	wave2cIpRxMonthTextDate = newLazyRegexp(`(?i)^([A-Za-z]{3,9})\.?\s+(\d{1,2}),\s*(\d{4})$`)
	wave2cIpRxDigits        = newLazyRegexp(`^\d{1,16}$`)
	wave2cIpRxISBN10        = newLazyRegexp(`^\d{9}[\dX]$`)
	wave2cIpRxISBN13        = newLazyRegexp(`^(?:978|979)\d{10}$`)
	wave2cIpRxISSN          = newLazyRegexp(`^\d{4}-?\d{3}[\dX]$`)
	wave2cIpRxLCCN          = newLazyRegexp(`^[a-z]{0,3}\d{6,12}(?:-\d+)?$`)
	wave2cIpRxTSDRSerial    = newLazyRegexp(`^\d{6,10}$`)
	wave2cIpRxTSDRReg       = newLazyRegexp(`^\d{5,9}$`)
)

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
	// Migrated to the adapters' dslV2 twin routes (DSL v2 batch 3); the legacy mode names stay compiled in for packs
	// and manifests that still say `uses: legacy/<mode>` (PRIMITIVES-RFC P10 policy).
	switch mode {
	case "uspto_patentsview_json":
		// The api.patentsview.org route's spec holds both legacy shapes (ODP application bag, then patents[]).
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
		// DSL v2 batch 36: public-records/hathitrust is 100% pure-data dslV2 (both twin routes inherit the shared P35 spec).
		return formatAdapterDSLV2CompanionJSONParams("hathitrust", trimmedBytes, origURL, params)
	case "loc_gov_json":
		// DSL v2 batch 37: public-records/loc-gov twin routes share one P35 pure-data dslV2 spec.
		return formatAdapterDSLV2CompanionJSONParams("loc-gov", trimmedBytes, origURL, params)
	case "chronicling_america_json":
		// DSL v2 batch 37: public-records/chronicling-america twin routes share one P35 pure-data dslV2 spec.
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
	switch mode {
	case "uspto_patentsview_html",
		"uspto_tsdr_html",
		"uspto_ppubs_html",
		"copyright_office_html",
		"loc_gov_html",
		"chronicling_america_html",
		"national_archives_html",
		"dpla_html",
		"smithsonian_open_access_html":
		return true
	default:
		return false
	}
}

// RunWave2cIpArchivesHTMLMode executes a Group C HTML fallback extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2cIpArchivesHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	if !IsWave2cIpArchivesHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return "", false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	decodedParts := make([]string, len(rawParts))
	for i, rp := range rawParts {
		if dec, dErr := url.PathUnescape(rp); dErr == nil {
			decodedParts[i] = dec
		} else {
			decodedParts[i] = rp
		}
	}
	ctx := &htmlExtractContextDeclHTML{
		u:       u,
		baseURL: trimmedBase,
		host:    host,
		path:    u.Path,
		parts:   decodedParts,
		rawHTML: rawHTML,
	}
	res := wave2cIpArchivesRunHTML(mode, ctx, wave2cIpDefaultExtractorIDForHTMLMode(mode))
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
	if !IsWave2cIpArchivesHTMLMode(mode) || ctx == nil || ctx.rawHTML == "" || strings.IndexByte(ctx.rawHTML, '>') < 0 {
		return nil
	}
	if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &wave2cIpNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2cIpDefaultExtractorIDForHTMLMode(mode)
	}
	switch mode {
	case "uspto_tsdr_html":
		return wave2cIpExtractTsdrHTML(ctx.rawHTML, ctx.baseURL, extractorID)
	case "uspto_ppubs_html":
		return wave2cIpExtractPpubsHTML(ctx.rawHTML, ctx.baseURL, extractorID)
	case "uspto_patentsview_html":
		return wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "uspto-patentsview")
	case "copyright_office_html":
		return wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "copyright-office")
	case "loc_gov_html":
		return wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "loc-gov")
	case "chronicling_america_html":
		return wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "chronicling-america")
	case "national_archives_html":
		return wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "national-archives")
	case "dpla_html":
		return wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "dpla")
	case "smithsonian_open_access_html":
		return wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "smithsonian-open-access")
	default:
		return nil
	}
}

func wave2cIpDefaultExtractorIDForHTMLMode(mode string) string {
	switch mode {
	case "uspto_patentsview_html":
		return "uspto-patentsview"
	case "uspto_tsdr_html":
		return "uspto-tsdr"
	case "uspto_ppubs_html":
		return "uspto-ppubs"
	case "copyright_office_html":
		return "copyright-office"
	case "loc_gov_html":
		return "loc-gov"
	case "chronicling_america_html":
		return "chronicling-america"
	case "national_archives_html":
		return "national-archives"
	case "dpla_html":
		return "dpla"
	case "smithsonian_open_access_html":
		return "smithsonian-open-access"
	default:
		return ""
	}
}

// ── Common Sanitizers & Rule 4 Validators ─────────────────────────────────────────────────────────

func wave2cIpIntPtr(n int) *int {
	v := n
	return &v
}

func wave2cIpBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2cIpPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2cIpFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave2cIpParseInt(v any) (int, bool) {
	if f, ok := jsonValueToFloat(v); ok {
		return int(f), true
	}
	s := strings.TrimSpace(jsonScalarToString(v))
	if s == "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return n, true
}

func wave2cIpNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if _, ok := waveCommonMatchISODatePrefix(s, false); ok {
		day := s[:10]
		if day == "0001-01-01" || day == "9999-12-31" {
			return ""
		}
		if _, err := time.Parse("2006-01-02", day); err == nil {
			return day
		}
		return ""
	}
	if mm, dd, yyyy, _, ok := waveCommonParseUSSlashDate(s, false); ok {
		mo, _ := strconv.Atoi(mm)
		dy, _ := strconv.Atoi(dd)
		yr, _ := strconv.Atoi(yyyy)
		if yr >= 1600 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
		return ""
	}
	if yyyy, mm, dd, ok := waveCommonParseCompactYMD(s); ok {
		yr, _ := strconv.Atoi(yyyy)
		mo, _ := strconv.Atoi(mm)
		dy, _ := strconv.Atoi(dd)
		if yr >= 1600 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
		return ""
	}
	if m := wave2cIpRxMonthTextDate.FindStringSubmatch(s); len(m) == 4 {
		mo := wave2cIpMonthNameToInt(m[1])
		dy, _ := strconv.Atoi(m[2])
		yr, _ := strconv.Atoi(m[3])
		if mo > 0 && yr >= 1600 && yr <= 2100 && dy >= 1 && dy <= 31 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
		return ""
	}
	if wave2cIpRxYearMonth.MatchString(s) {
		return s
	}
	if wave2cIpRxYearOnly.MatchString(s) {
		return s
	}
	return ""
}

func wave2cIpMonthNameToInt(name string) int {
	switch strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), ".")) {
	case "jan", "january":
		return 1
	case "feb", "february":
		return 2
	case "mar", "march":
		return 3
	case "apr", "april":
		return 4
	case "may":
		return 5
	case "jun", "june":
		return 6
	case "jul", "july":
		return 7
	case "aug", "august":
		return 8
	case "sep", "sept", "september":
		return 9
	case "oct", "october":
		return 10
	case "nov", "november":
		return 11
	case "dec", "december":
		return 12
	default:
		return 0
	}
}

func wave2cIpValidateISBN(raw string) string {
	s := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(SanitizeSchemaPlainField(raw, 32)))
	if wave2cIpRxISBN13.MatchString(s) || wave2cIpRxISBN10.MatchString(s) {
		return s
	}
	return ""
}

func wave2cIpValidateISSN(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(SanitizeSchemaPlainField(raw, 24)))
	if !wave2cIpRxISSN.MatchString(s) {
		return ""
	}
	digits := strings.ReplaceAll(s, "-", "")
	if len(digits) == 8 {
		return digits[:4] + "-" + digits[4:]
	}
	return ""
}

func wave2cIpValidateLCCN(raw string) string {
	s := strings.ToLower(strings.ReplaceAll(SanitizeSchemaPlainField(raw, 32), " ", ""))
	if wave2cIpRxLCCN.MatchString(s) {
		return s
	}
	return ""
}

func wave2cIpValidateOCLC(raw string) string {
	s := strings.TrimSpace(SanitizeSchemaPlainField(raw, 24))
	if wave2cIpRxDigits.MatchString(s) && len(s) <= 12 {
		return s
	}
	return ""
}

func wave2cIpValidateTSDRSerial(raw string) string {
	s := strings.TrimSpace(SanitizeSchemaPlainField(raw, 24))
	if wave2cIpRxTSDRSerial.MatchString(s) {
		return s
	}
	return ""
}

func wave2cIpValidateTSDRReg(raw string) string {
	s := strings.TrimSpace(SanitizeSchemaPlainField(raw, 24))
	if wave2cIpRxTSDRReg.MatchString(s) {
		return s
	}
	return ""
}

func wave2cIpJoinStringList(v any, maxItems int, maxItemLen int) string {
	switch tv := v.(type) {
	case string:
		return SanitizeSchemaPlainField(tv, maxItemLen*2)
	case []any:
		var out []string
		seen := make(map[string]bool)
		for _, el := range tv {
			if len(out) >= maxItems {
				break
			}
			var s string
			switch em := el.(type) {
			case string:
				s = SanitizeSchemaPlainField(em, maxItemLen)
			case map[string]any:
				s = wave2cIpFirstNonEmpty(
					wave2cIpPlain(em["name"], maxItemLen),
					wave2cIpPlain(em["title"], maxItemLen),
					wave2cIpPlain(em["content"], maxItemLen),
					wave2cIpPlain(em["value"], maxItemLen),
				)
			default:
				s = SanitizeSchemaPlainField(jsonScalarToString(el), maxItemLen)
			}
			if s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
		return strings.Join(out, ", ")
	case map[string]any:
		return wave2cIpFirstNonEmpty(
			wave2cIpPlain(tv["name"], maxItemLen),
			wave2cIpPlain(tv["displayDate"], maxItemLen),
			wave2cIpPlain(tv["content"], maxItemLen),
			wave2cIpPlain(tv["title"], maxItemLen),
		)
	default:
		return ""
	}
}

// ── Group C HTML Fallback Extractors & Negative Guards ────────────────────────────────────────────

func wave2cIpExtractTsdrHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2cIpArchivesMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	kv := make(map[string]string)
	var orderedKeys []string
	rows := doc.Select(".row", 120)
	for _, r := range rows {
		kNode := r.First(".key")
		vNode := r.First(".value")
		if kNode == nil || vNode == nil {
			continue
		}
		k := strings.TrimSuffix(SanitizeSchemaPlainField(kNode.Text(), 100), ":")
		v := SanitizeSchemaPlainField(vNode.Text(), 600)
		if k == "" || v == "" {
			continue
		}
		if _, exists := kv[k]; !exists {
			orderedKeys = append(orderedKeys, k)
		}
		kv[k] = v
	}

	mark := kv["Mark"]
	serial := wave2cIpValidateTSDRSerial(kv["US Serial Number"])
	regNum := wave2cIpValidateTSDRReg(kv["US Registration Number"])
	filingDate := wave2cIpNormalizeDate(kv["Application Filing Date"])
	regDate := wave2cIpNormalizeDate(kv["Registration Date"])
	status := wave2cIpFirstNonEmpty(kv["Status"], kv["TM5 Common Status Descriptor"])

	if mark == "" && serial == "" && regNum == "" {
		return wave2cIpExtractSpaGuardedGovHTML(rawHTML, baseURL, extractorID, "uspto-tsdr")
	}

	title := mark
	if title != "" && serial != "" {
		title = fmt.Sprintf("%s (SN %s)", mark, serial)
	} else if title == "" && serial != "" {
		title = "USPTO Trademark SN " + serial
	} else if title == "" && regNum != "" {
		title = "USPTO Trademark RN " + regNum
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave2cIpNegShellOpts.Title) {
		return nil
	}

	var bullets []string
	for _, k := range orderedKeys {
		if len(bullets) >= 16 {
			break
		}
		v := kv[k]
		if v == "" {
			continue
		}
		bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+escapeDeclMarkdownBrackets(v))
	}
	if len(bullets) == 0 {
		return nil
	}

	rec := map[string]any{
		"source": "uspto-tsdr",
		"url":    baseURL,
	}
	if mark != "" {
		rec["mark"] = mark
	}
	if serial != "" {
		rec["serialNumber"] = serial
	}
	if regNum != "" {
		rec["registrationNumber"] = regNum
	}
	if filingDate != "" {
		rec["filingDate"] = filingDate
	}
	if regDate != "" {
		rec["registrationDate"] = regDate
	}
	if status != "" {
		rec["status"] = status
	}

	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		strings.Join(bullets, "\n"),
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		PublishedTime: wave2cIpFirstNonEmpty(regDate, filingDate),
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         []string{baseURL},
		Records:       []map[string]any{rec},
		Total:         wave2cIpIntPtr(1),
		Returned:      wave2cIpIntPtr(1),
		Truncated:     wave2cIpBoolPtr(false),
	}
}

func wave2cIpExtractPpubsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := asciiLowerExtractString(rawHTML)
	if strings.Contains(lower, `<div class="layout">`) &&
		!strings.Contains(lower, "<h1") &&
		!strings.Contains(lower, "<form") &&
		!strings.Contains(lower, "<table") {
		return nil
	}
	return wave2cIpExtractSpaGuardedGovHTML(rawHTML, baseURL, extractorID, "uspto-ppubs")
}

func wave2cIpExtractSpaGuardedGovHTML(rawHTML, baseURL, extractorID, source string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2cIpArchivesMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	h1 := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	ogTitle := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 256)
	pageTitle := SanitizeSchemaPlainField(doc.Text("title"), 256)

	var ldTitle, ldDesc, ldAuthor, ldDate string
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 12) {
		if ldTitle == "" {
			ldTitle = wave2cIpFirstNonEmpty(wave2cIpPlain(ld["name"], 240), wave2cIpPlain(ld["headline"], 240))
		}
		if ldDesc == "" {
			ldDesc = wave2cIpPlain(ld["description"], 1000)
		}
		if ldAuthor == "" {
			ldAuthor = wave2cIpJoinStringList(ld["author"], 3, 100)
		}
		if ldDate == "" {
			ldDate = wave2cIpNormalizeDate(wave2cIpFirstNonEmpty(
				jsonScalarToString(ld["datePublished"]),
				jsonScalarToString(ld["dateCreated"]),
			))
		}
	}

	title := wave2cIpFirstNonEmpty(ldTitle, h1, ogTitle, pageTitle)
	if title == "" || waveCommonIsNegativeTitle(title, &wave2cIpNegShellOpts.Title) || waveCommonIsGenericTitle(title, &wave2cIpNegShellOpts.Title) {
		return nil
	}

	desc := wave2cIpFirstNonEmpty(
		ldDesc,
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:description"), 1000),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 1000),
	)
	specs := doc.DLMap("dl")
	var bullets []string
	specKeys := make([]string, 0, len(specs))
	for k := range specs {
		specKeys = append(specKeys, k)
	}
	sort.Strings(specKeys)
	for _, k := range specKeys {
		if len(bullets) >= 12 {
			break
		}
		if v := SanitizeSchemaPlainField(specs[k], 200); v != "" {
			bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+escapeDeclMarkdownBrackets(v))
		}
	}

	var paras []string
	seen := make(map[string]bool)
	for _, p := range doc.Select("main p, article p, p", 20) {
		txt := SanitizeSchemaPlainField(p.Text(), 900)
		if len(txt) < 20 || seen[txt] {
			continue
		}
		seen[txt] = true
		paras = append(paras, txt)
		if len(paras) >= 10 {
			break
		}
	}
	tableMD, _ := waveCommonExtractTableBlock(doc, "table", wave2cIpArchivesMaxRecords, false)

	// Require genuine extracted content (never return empty shell with only a <title>)
	if desc == "" && len(bullets) == 0 && len(paras) == 0 && tableMD == "" {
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
		"source": source,
		"title":  title,
		"url":    baseURL,
	}
	if ldDate != "" {
		rec["publishedTime"] = ldDate
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		Author:        ldAuthor,
		PublishedTime: ldDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         []string{baseURL},
		Records:       []map[string]any{rec},
		Total:         wave2cIpIntPtr(1),
		Returned:      wave2cIpIntPtr(1),
		Truncated:     wave2cIpBoolPtr(false),
	}
}
