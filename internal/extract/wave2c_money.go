package extract

import (
	"encoding/xml"
	"fmt"
	stdhtml "html"
	"io"
	"math"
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
	wave2cMoneyReNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|page\s+not\s+found|not\s+found|error\s*404|access\s+denied|attention\s+required|just\s+a\s+moment|request\s+unsuccessful|ezsearch\s*-\s*page\s+not\s+found)(?:\b|$)`)
	wave2cMoneyReMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+(?:is\s+)?under\s+maintenance|site\s+maintenance|503\s+service)`)
	wave2cMoneyReErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:403|404|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:403|404|500|502|503|http\s+\d{3})\s+error|error\s+(?:403|404|500|502|503)|error|runtime\s+error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave2cMoneyReISODate       = newLazyRegexp(`^\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01])(?:$|T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?$| \d{2}:\d{2}(?::\d{2})?)`)
	wave2cMoneyReSlashDate     = newLazyRegexp(`^(\d{1,2})/(\d{1,2})/(\d{4})$`)
	wave2cMoneyReYMDDate       = newLazyRegexp(`^(\d{4})/(\d{2})/(\d{2})`)
	wave2cMoneyReEIN           = newLazyRegexp(`^(\d{2})-?(\d{7})$`)
	wave2cMoneyReFECID         = newLazyRegexp(`^[A-Z0-9]{6,12}$`)
	wave2cMoneyReDigits        = newLazyRegexp(`^\d+$`)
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
		"fdic_bankfind_json",
		"ncua_json",
		"cfpb_complaints_json",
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
	parsed, ok := decodeJSONWithNumbers(raw)
	if !ok || parsed == nil {
		return nil, false
	}
	return wave2cMoneyDispatchJSON(mode, parsed, params, origURL)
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
	if mode != "fpds_atom_xml" {
		return nil, false
	}
	return wave2cMoneyFormatFPDSAtomXML(rawBody, params, origURL)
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

func wave2cMoneyDispatchJSON(mode string, parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	switch mode {
	case "fec_json":
		return wave2cMoneyFormatFECJSON(parsed, origURL)
	case "senate_lda_json":
		return wave2cMoneyFormatSenateLDAJSON(parsed, origURL)
	case "sam_gov_json":
		return wave2cMoneyFormatSAMGovJSON(parsed, origURL)
	case "grants_gov_json":
		return wave2cMoneyFormatGrantsGovJSON(parsed, origURL)
	case "fpds_sam_awards_json":
		return wave2cMoneyFormatSAMAwardsJSON(parsed, origURL)
	case "treasury_fiscal_json":
		return wave2cMoneyFormatTreasuryFiscalJSON(parsed, origURL)
	case "propublica_nonprofit_json":
		return wave2cMoneyFormatProPublicaJSON(parsed, origURL)
	case "irs_teos_json":
		return wave2cMoneyFormatIRSTeosJSON(parsed, origURL)
	case "fdic_bankfind_json":
		return wave2cMoneyFormatFDICBankFindJSON(parsed, origURL)
	case "ncua_json":
		return wave2cMoneyFormatNCUAJSON(parsed, origURL)
	case "cfpb_complaints_json":
		return wave2cMoneyFormatCFPBJSON(parsed, origURL)
	case "opencorporates_json":
		return wave2cMoneyFormatOpenCorporatesJSON(parsed, origURL)
	case "state_sos_json":
		return wave2cMoneyFormatStateSOSJSON(parsed, origURL)
	default:
		return nil, false
	}
}

func wave2cMoneyRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || strings.TrimSpace(ctx.rawHTML) == "" {
		return nil
	}
	if wave2cMoneyHasNegativeShell(ctx.rawHTML, ctx.baseURL) {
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
	case "irs_teos_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "irs-teos")
	case "ncua_html":
		return wave2cMoneyRunNCUAHTML(ctx, extractorID)
	case "fec_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "fec")
	case "senate_lda_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "senate-lda")
	case "sam_gov_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "sam-gov")
	case "grants_gov_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "grants-gov")
	case "fpds_sam_awards_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "fpds-sam-contract-awards")
	case "treasury_fiscal_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "treasury-fiscal-data")
	case "propublica_nonprofit_html":
		return wave2cMoneyRunProPublicaHTML(ctx, extractorID)
	case "fdic_bankfind_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "fdic-bankfind")
	case "cfpb_complaints_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "cfpb-complaints")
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
	if wave2cMoneyReISODate.MatchString(s) {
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
	if m := wave2cMoneyReYMDDate.FindStringSubmatch(s); len(m) >= 4 {
		cand := fmt.Sprintf("%s-%s-%s", m[1], m[2], m[3])
		if _, err := time.Parse("2006-01-02", cand); err == nil {
			return cand
		}
	}
	if m := wave2cMoneyReSlashDate.FindStringSubmatch(s); len(m) >= 4 {
		mo, err1 := strconv.Atoi(m[1])
		dy, err2 := strconv.Atoi(m[2])
		yr, err3 := strconv.Atoi(m[3])
		if err1 == nil && err2 == nil && err3 == nil && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 && yr >= 1900 && yr <= 2100 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
	}
	return ""
}

func wave2cMoneyFormatMoney(v any) (float64, string, bool) {
	if v == nil {
		return 0, "", false
	}
	var f float64
	var rawStr string
	if num, ok := jsonValueToFloat(v); ok {
		if math.IsNaN(num) || math.IsInf(num, 0) {
			return 0, "", false
		}
		f = num
		rawStr = strings.TrimSpace(jsonScalarToString(v))
	} else {
		s := strings.TrimSpace(jsonScalarToString(v))
		if s == "" {
			return 0, "", false
		}
		clean := strings.TrimSpace(strings.TrimLeft(s, "$"))
		clean = strings.ReplaceAll(clean, ",", "")
		parsed, err := strconv.ParseFloat(clean, 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			return 0, "", false
		}
		f = parsed
		rawStr = clean
	}
	neg := f < 0
	absVal := math.Abs(f)
	formatted := strconv.FormatFloat(absVal, 'f', 2, 64)
	if dot := strings.IndexByte(rawStr, '.'); dot >= 0 && len(rawStr)-dot-1 == 2 && absVal < 1e15 {
		// Preserve exact decimal precision when finite and <= 15 digits
		formatted = strconv.FormatFloat(absVal, 'f', 2, 64)
	}
	parts := strings.SplitN(formatted, ".", 2)
	intPart := parts[0]
	var withCommas strings.Builder
	for i := 0; i < len(intPart); i++ {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			withCommas.WriteByte(',')
		}
		withCommas.WriteByte(intPart[i])
	}
	out := "$" + withCommas.String() + "." + parts[1]
	if neg {
		out = "-" + out
	}
	return f, out, true
}

func wave2cMoneyNormalizeEIN(raw any) string {
	s := strings.TrimSpace(jsonScalarToString(raw))
	if s == "" {
		return ""
	}
	if m := wave2cMoneyReEIN.FindStringSubmatch(s); len(m) >= 3 {
		return m[1] + "-" + m[2]
	}
	return ""
}

func wave2cMoneyIsJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	for _, errKey := range []string{"error", "errors", "errorMessage", "errorCode", "exception"} {
		if v, exists := obj[errKey]; exists && v != nil {
			switch tv := v.(type) {
			case string:
				if strings.TrimSpace(tv) != "" {
					return true
				}
			case []any:
				if len(tv) > 0 {
					return true
				}
			case map[string]any:
				if len(tv) > 0 {
					return true
				}
			case bool:
				if tv {
					return true
				}
			}
		}
	}
	for _, statusKey := range []string{"status", "status_code", "statusCode", "code"} {
		if f, ok := jsonValueToFloat(obj[statusKey]); ok && f >= 400 {
			return true
		}
	}
	if msg := strings.TrimSpace(jsonScalarToString(obj["message"])); msg != "" {
		low := strings.ToLower(msg)
		if strings.Contains(low, "not found") ||
			strings.Contains(low, "invalid") ||
			strings.Contains(low, "missing authentication") ||
			strings.Contains(low, "unauthorized") ||
			strings.Contains(low, "forbidden") ||
			strings.Contains(low, "api key") ||
			strings.Contains(low, "rate limit") {
			return true
		}
	}
	if detail := strings.TrimSpace(jsonScalarToString(obj["detail"])); detail != "" && len(obj) <= 3 {
		return true
	}
	return false
}

func wave2cMoneyIsCanonicalSummary(obj map[string]any) (string, string, string, string, bool) {
	if obj == nil || wave2cMoneyIsJSONError(obj) {
		return "", "", "", "", false
	}
	id := wave2cMoneyPlain(obj["id"], 120)
	title := wave2cMoneyPlain(obj["title"], 256)
	if id == "" || title == "" {
		return "", "", "", "", false
	}
	summary := wave2cMoneyPlain(obj["summary"], 1000)
	updatedAt := wave2cMoneyNormalizeDate(jsonScalarToString(obj["updatedAt"]))
	return id, title, summary, updatedAt, true
}

func wave2cMoneyBuildCanonicalDoc(source, id, title, summary, updatedAt, origURL string) (*DeclarativeFormattedDoc, bool) {
	bullets := []string{"- **Record ID**: `" + id + "`"}
	if updatedAt != "" {
		bullets = append(bullets, "- **Updated**: "+updatedAt)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if summary != "" {
		blocks = append(blocks, summary)
	}
	rec := map[string]any{
		"source": source,
		"id":     id,
		"title":  title,
	}
	if summary != "" {
		rec["summary"] = summary
	}
	if updatedAt != "" {
		rec["updatedAt"] = updatedAt
	}
	if origURL != "" {
		rec["url"] = origURL
	}
	var links []string
	if origURL != "" {
		links = append(links, origURL)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   SanitizeSchemaPlainField(summary, 280),
		PublishedTime: updatedAt,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2cMoneyIntPtr(1),
		Returned:      wave2cMoneyIntPtr(1),
		Truncated:     wave2cMoneyBoolPtr(false),
	}, true
}

func wave2cMoneyHasNegativeURL(baseURL string) bool {
	uLower := strings.ToLower(strings.TrimSpace(baseURL))
	if uLower == "" {
		return false
	}
	if strings.Contains(uLower, "/404") ||
		strings.Contains(uLower, "/not-found") ||
		strings.Contains(uLower, "/maintenance") ||
		strings.Contains(uLower, "error=true") {
		return true
	}
	pathOnly := uLower
	if schemeIdx := strings.Index(pathOnly, "://"); schemeIdx >= 0 {
		rest := pathOnly[schemeIdx+3:]
		if slashIdx := strings.IndexByte(rest, '/'); slashIdx >= 0 {
			pathOnly = rest[slashIdx:]
		} else {
			pathOnly = "/"
		}
	}
	if cut := strings.IndexAny(pathOnly, "?#"); cut >= 0 {
		pathOnly = pathOnly[:cut]
	}
	return strings.HasSuffix(pathOnly, "/error") ||
		strings.Contains(pathOnly, "/error/") ||
		strings.HasSuffix(pathOnly, "/error.html") ||
		strings.HasSuffix(pathOnly, "/error.htm") ||
		strings.HasSuffix(pathOnly, "/error.aspx")
}

func wave2cMoneyExtractTitleQuick(probe string) string {
	src := probe
	if strings.Contains(src, "<!--") {
		src = stripHtmlCommentsLinearGo(src, false)
	}
	if indexFoldASCIIExtract(src, "<svg") >= 0 {
		src = stripHTMLDropTagsDeclHTML(src, map[string]bool{"svg": true})
	}
	open, ok := findOpenTagLinearDeclHTML(src, "title", nil, 0)
	if !ok {
		return ""
	}
	cStart, _, cOk := findCloseTagLinearDeclHTML(src, "title", open.openEnd)
	if !cOk || cStart < open.openEnd || cStart-open.openEnd > 512 {
		return ""
	}
	return SanitizeSchemaPlainField(stdhtml.UnescapeString(src[open.openEnd:cStart]), 256)
}

func wave2cMoneyIsNegativeTitle(title string) bool {
	if title == "" {
		return false
	}
	return wave2cMoneyReNotFoundTitle.MatchString(title) ||
		wave2cMoneyReMaintTitle.MatchString(title) ||
		wave2cMoneyReErrorTitle.MatchString(title)
}

func wave2cMoneyHasNegativeShell(rawHTML, baseURL string) bool {
	if len(strings.TrimSpace(rawHTML)) == 0 {
		return true
	}
	if wave2cMoneyHasNegativeURL(baseURL) {
		return true
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	lower := asciiLowerExtractString(probe)

	// Reject Cloudflare, Akamai EdgeSuite, Incapsula/Imperva, Senate Maintenance, and ASP.NET runtime errors.
	if strings.Contains(lower, "cf-browser-verification") ||
		strings.Contains(lower, "challenge-platform") ||
		strings.Contains(lower, "attention required! | cloudflare") ||
		strings.Contains(lower, "just a moment...") ||
		strings.Contains(lower, "errors.edgesuite.net") ||
		strings.Contains(lower, "<title>access denied</title>") ||
		strings.Contains(lower, "you don't have permission to access") ||
		strings.Contains(lower, "_incapsula_resource") ||
		strings.Contains(lower, "incapsula incident id") ||
		strings.Contains(lower, "request unsuccessful. incapsula") ||
		strings.Contains(lower, "site under maintenance") ||
		strings.Contains(lower, "scheduled maintenance") ||
		strings.Contains(lower, "temporarily unavailable") ||
		strings.Contains(lower, "server error in '/' application") {
		return true
	}

	title := wave2cMoneyExtractTitleQuick(probe)
	if wave2cMoneyIsNegativeTitle(title) {
		return true
	}

	// Reject empty Angular / React / Next / Nuxt CSR shells lacking substantive visible DOM content.
	hasSPAShell := strings.Contains(lower, `<app-root></app-root>`) ||
		strings.Contains(lower, `<div id="root"></div>`) ||
		strings.Contains(lower, `<div id="app"></div>`) ||
		strings.Contains(lower, `<div id="__next"></div>`) ||
		strings.Contains(lower, `<div id="__nuxt"></div>`)
	if hasSPAShell &&
		!strings.Contains(lower, "<article") &&
		!strings.Contains(lower, "<table") &&
		!strings.Contains(lower, "<dl") &&
		!strings.Contains(lower, "<h1") &&
		!strings.Contains(lower, "application/ld+json") {
		return true
	}
	return false
}

// ============================================================================
// #73 FEC Campaign Finance (fec_json)
// ============================================================================

func wave2cMoneyFormatFECJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cMoneyIsJSONError(obj) {
		return nil, false
	}
	results, hasRes := obj["results"].([]any)
	if !hasRes {
		if id, title, summary, updatedAt, isCan := wave2cMoneyIsCanonicalSummary(obj); isCan {
			return wave2cMoneyBuildCanonicalDoc("fec", id, title, summary, updatedAt, origURL)
		}
		return nil, false
	}
	if len(results) == 0 {
		return nil, false
	}

	totalCount := len(results)
	if pag, okP := obj["pagination"].(map[string]any); okP {
		if c, okC := jsonValueToFloat(pag["count"]); okC && c >= float64(len(results)) {
			totalCount = int(c)
		}
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	var singleDoc *DeclarativeFormattedDoc

	for idx, item := range results {
		rm, okR := item.(map[string]any)
		if !okR || len(rm) == 0 {
			continue
		}
		if len(recs) >= wave2cMoneyMaxRecords {
			break
		}
		candID := strings.ToUpper(wave2cMoneyPlain(rm["candidate_id"], 24))
		commID := strings.ToUpper(wave2cMoneyPlain(rm["committee_id"], 24))
		id := wave2cMoneyFirstNonEmpty(candID, commID)
		name := wave2cMoneyPlain(rm["name"], 240)
		if id == "" || name == "" {
			continue
		}
		if candID != "" && !wave2cMoneyReFECID.MatchString(candID) {
			continue
		}
		if commID != "" && !wave2cMoneyReFECID.MatchString(commID) {
			continue
		}

		party := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(rm["party_full"], 80), wave2cMoneyPlain(rm["party"], 32))
		office := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(rm["office_full"], 64), wave2cMoneyPlain(rm["office"], 32))
		state := wave2cMoneyPlain(rm["state"], 16)
		district := wave2cMoneyPlain(rm["district"], 16)
		incumbent := wave2cMoneyPlain(rm["incumbent_challenge_full"], 64)
		commType := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(rm["committee_type_full"], 80), wave2cMoneyPlain(rm["committee_type"], 24))
		treasurer := wave2cMoneyPlain(rm["treasurer_name"], 120)
		_, receiptsStr, hasReceipts := wave2cMoneyFormatMoney(rm["receipts"])
		_, disbStr, hasDisb := wave2cMoneyFormatMoney(rm["disbursements"])
		_, cashStr, hasCash := wave2cMoneyFormatMoney(rm["cash_on_hand_end_period"])

		var cycles []string
		if rawCyc, okCyc := rm["cycles"].([]any); okCyc {
			for _, cy := range rawCyc {
				if cs := wave2cMoneyPlain(cy, 12); cs != "" && wave2cMoneyReDigits.MatchString(cs) {
					cycles = append(cycles, cs)
				}
				if len(cycles) >= 12 {
					break
				}
			}
		}

		recURL := ""
		if candID != "" {
			recURL = "https://www.fec.gov/data/candidate/" + candID + "/"
		} else if commID != "" {
			recURL = "https://www.fec.gov/data/committee/" + commID + "/"
		}
		if recURL != "" {
			links = append(links, recURL)
		}

		rec := map[string]any{
			"source": "fec",
			"id":     id,
			"name":   name,
		}
		if candID != "" {
			rec["candidateId"] = candID
		}
		if commID != "" {
			rec["committeeId"] = commID
		}
		if party != "" {
			rec["party"] = party
		}
		if office != "" {
			rec["office"] = office
		}
		if state != "" {
			rec["state"] = state
		}
		if district != "" {
			rec["district"] = district
		}
		if incumbent != "" {
			rec["incumbentChallenge"] = incumbent
		}
		if commType != "" {
			rec["committeeType"] = commType
		}
		if treasurer != "" {
			rec["treasurerName"] = treasurer
		}
		if len(cycles) > 0 {
			rec["cycles"] = cycles
		}
		if hasReceipts {
			rec["receipts"] = receiptsStr
		}
		if hasDisb {
			rec["disbursements"] = disbStr
		}
		if hasCash {
			rec["cashOnHand"] = cashStr
		}
		if recURL != "" {
			rec["url"] = recURL
		}
		recs = append(recs, rec)

		if idx == 0 && len(results) == 1 {
			title := fmt.Sprintf("%s (%s) — FEC", name, id)
			var bullets []string
			bullets = append(bullets, "- **FEC ID**: `"+id+"`")
			if party != "" {
				bullets = append(bullets, "- **Party**: "+party)
			}
			if office != "" {
				bullets = append(bullets, "- **Office**: "+office)
			}
			if state != "" {
				loc := state
				if district != "" && district != "00" {
					loc += " (District " + district + ")"
				}
				bullets = append(bullets, "- **State**: "+loc)
			}
			if incumbent != "" {
				bullets = append(bullets, "- **Status**: "+incumbent)
			}
			if commType != "" {
				bullets = append(bullets, "- **Committee Type**: "+commType)
			}
			if treasurer != "" {
				bullets = append(bullets, "- **Treasurer**: "+treasurer)
			}
			if len(cycles) > 0 {
				bullets = append(bullets, "- **Election Cycles**: "+strings.Join(cycles, ", "))
			}
			if hasReceipts {
				bullets = append(bullets, "- **Receipts**: "+receiptsStr)
			}
			if hasDisb {
				bullets = append(bullets, "- **Disbursements**: "+disbStr)
			}
			if hasCash {
				bullets = append(bullets, "- **Cash on Hand**: "+cashStr)
			}
			if recURL != "" {
				bullets = append(bullets, "- **FEC Profile**: ["+escapeDeclMarkdownBrackets(name)+"]("+recURL+")")
			}
			singleDoc = &DeclarativeFormattedDoc{
				Title:       title,
				Description: fmt.Sprintf("FEC campaign finance summary for %s (%s)", name, id),
				Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
				Links:       links,
				Records:     recs,
				Total:       wave2cMoneyIntPtr(totalCount),
				Returned:    wave2cMoneyIntPtr(1),
				Truncated:   wave2cMoneyBoolPtr(false),
			}
		}

		rows = append(rows, []string{
			id,
			escapeDeclMarkdownBrackets(name),
			wave2cMoneyFirstNonEmpty(party, commType, "-"),
			wave2cMoneyFirstNonEmpty(office, "-"),
			wave2cMoneyFirstNonEmpty(state, "-"),
		})
	}

	if len(recs) == 0 {
		return nil, false
	}
	if singleDoc != nil {
		return singleDoc, true
	}

	title := "FEC Campaign Finance Search Results"
	truncated := totalCount > len(recs)
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
		"## Results\n\n" + formatDeclarativeGFMTable([]string{"FEC ID", "Name", "Party / Type", "Office", "State"}, rows),
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cMoneyIntPtr(totalCount),
		Returned:  wave2cMoneyIntPtr(len(recs)),
		Truncated: wave2cMoneyBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

// ============================================================================
// #74 Senate LDA Lobbying Disclosures (senate_lda_json)
// ============================================================================

func wave2cMoneyFormatSenateLDAJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cMoneyIsJSONError(obj) {
		return nil, false
	}

	if results, hasRes := obj["results"].([]any); hasRes {
		if len(results) == 0 {
			return nil, false
		}
		totalCount := len(results)
		if c, okC := jsonValueToFloat(obj["count"]); okC && c >= float64(len(results)) {
			totalCount = int(c)
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		for _, item := range results {
			fm, okF := item.(map[string]any)
			if !okF {
				continue
			}
			if len(recs) >= wave2cMoneyMaxRecords {
				break
			}
			rec, row, fURL := wave2cMoneyExtractSenateLDAFiling(fm)
			if rec == nil {
				continue
			}
			recs = append(recs, rec)
			rows = append(rows, row)
			if fURL != "" {
				links = append(links, fURL)
			}
		}
		if len(recs) == 0 {
			return nil, false
		}
		truncated := totalCount > len(recs)
		title := "Senate LDA Lobbying Disclosures"
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
			"## Filings\n\n" + formatDeclarativeGFMTable([]string{"UUID", "Type", "Year / Period", "Registrant", "Client"}, rows),
		}
		out := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2cMoneyIntPtr(totalCount),
			Returned:  wave2cMoneyIntPtr(len(recs)),
			Truncated: wave2cMoneyBoolPtr(truncated),
		}
		if truncated {
			out.NextCursor = strconv.Itoa(len(recs))
		}
		return out, true
	}

	// Single filing object
	uuid := wave2cMoneyPlain(obj["filing_uuid"], 64)
	if uuid == "" {
		if id, title, summary, updatedAt, isCan := wave2cMoneyIsCanonicalSummary(obj); isCan {
			return wave2cMoneyBuildCanonicalDoc("senate-lda", id, title, summary, updatedAt, origURL)
		}
		return nil, false
	}

	rec, _, docURL := wave2cMoneyExtractSenateLDAFiling(obj)
	if rec == nil {
		return nil, false
	}
	regName := wave2cMoneyPlain(rec["registrantName"], 160)
	clientName := wave2cMoneyPlain(rec["clientName"], 160)
	filingType := wave2cMoneyPlain(rec["filingType"], 120)
	yearStr := wave2cMoneyPlain(rec["filingYear"], 12)
	period := wave2cMoneyPlain(rec["filingPeriod"], 80)

	title := "Senate LDA Filing " + uuid
	if regName != "" && clientName != "" {
		title = fmt.Sprintf("Senate LDA Filing: %s for %s", regName, clientName)
	} else if regName != "" {
		title = fmt.Sprintf("Senate LDA Filing: %s (%s)", regName, uuid)
	}

	var bullets []string
	bullets = append(bullets, "- **Filing UUID**: `"+uuid+"`")
	if filingType != "" {
		bullets = append(bullets, "- **Filing Type**: "+filingType)
	}
	if yearStr != "" || period != "" {
		bullets = append(bullets, "- **Period**: "+strings.TrimSpace(yearStr+" "+period))
	}
	if posted := wave2cMoneyPlain(rec["dtPosted"], 64); posted != "" {
		bullets = append(bullets, "- **Posted**: "+posted)
	}
	if regName != "" {
		bullets = append(bullets, "- **Registrant**: "+regName)
	}
	if clientName != "" {
		bullets = append(bullets, "- **Client**: "+clientName)
	}
	if inc := wave2cMoneyPlain(rec["income"], 40); inc != "" {
		bullets = append(bullets, "- **Income**: "+inc)
	}
	if exp := wave2cMoneyPlain(rec["expenses"], 40); exp != "" {
		bullets = append(bullets, "- **Expenses**: "+exp)
	}
	if docURL != "" {
		bullets = append(bullets, "- **Document**: [Official Filing Document]("+docURL+")")
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if acts, okA := obj["lobbying_activities"].([]any); okA && len(acts) > 0 {
		var actRows [][]string
		for _, a := range acts {
			am, okM := a.(map[string]any)
			if !okM {
				continue
			}
			code := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(am["general_issue_code_display"], 80), wave2cMoneyPlain(am["general_issue_code"], 16))
			desc := wave2cMoneyPlain(am["description"], 300)
			if code != "" || desc != "" {
				actRows = append(actRows, []string{wave2cMoneyFirstNonEmpty(code, "-"), wave2cMoneyFirstNonEmpty(desc, "-")})
			}
			if len(actRows) >= 15 {
				break
			}
		}
		if len(actRows) > 0 {
			blocks = append(blocks, "## Lobbying Activities\n\n"+formatDeclarativeGFMTable([]string{"Issue", "Description"}, actRows))
		}
	}

	var links []string
	if docURL != "" {
		links = append(links, docURL)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: wave2cMoneyPlain(rec["dtPosted"], 64),
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2cMoneyIntPtr(1),
		Returned:      wave2cMoneyIntPtr(1),
		Truncated:     wave2cMoneyBoolPtr(false),
	}, true
}

func wave2cMoneyExtractSenateLDAFiling(fm map[string]any) (map[string]any, []string, string) {
	uuid := wave2cMoneyPlain(fm["filing_uuid"], 64)
	if uuid == "" {
		return nil, nil, ""
	}
	filingType := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(fm["filing_type_display"], 120), wave2cMoneyPlain(fm["filing_type"], 24))
	yearStr := wave2cMoneyPlain(fm["filing_year"], 12)
	period := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(fm["filing_period_display"], 80), wave2cMoneyPlain(fm["filing_period"], 32))
	dtPosted := wave2cMoneyNormalizeDate(jsonScalarToString(fm["dt_posted"]))
	docURL := SanitizeSchemaHTTPSURL(fm["filing_document_url"], "https://lda.gov/")

	var regName, regLoc string
	if rm, okR := fm["registrant"].(map[string]any); okR {
		regName = wave2cMoneyPlain(rm["name"], 160)
		city := wave2cMoneyPlain(rm["city"], 80)
		state := wave2cMoneyPlain(rm["state"], 24)
		if city != "" && state != "" {
			regLoc = city + ", " + state
		}
	}
	var clientName, clientDesc string
	if cm, okC := fm["client"].(map[string]any); okC {
		clientName = wave2cMoneyPlain(cm["name"], 160)
		clientDesc = wave2cMoneyPlain(cm["general_description"], 240)
	}

	rec := map[string]any{
		"source":     "senate-lda",
		"filingUuid": uuid,
	}
	if filingType != "" {
		rec["filingType"] = filingType
	}
	if yearStr != "" {
		rec["filingYear"] = yearStr
	}
	if period != "" {
		rec["filingPeriod"] = period
	}
	if dtPosted != "" {
		rec["dtPosted"] = dtPosted
	}
	if regName != "" {
		rec["registrantName"] = regName
	}
	if regLoc != "" {
		rec["registrantLocation"] = regLoc
	}
	if clientName != "" {
		rec["clientName"] = clientName
	}
	if clientDesc != "" {
		rec["clientDescription"] = clientDesc
	}
	if _, incStr, okInc := wave2cMoneyFormatMoney(fm["income"]); okInc {
		rec["income"] = incStr
	}
	if _, expStr, okExp := wave2cMoneyFormatMoney(fm["expenses"]); okExp {
		rec["expenses"] = expStr
	}
	if docURL != "" {
		rec["documentUrl"] = docURL
	}

	row := []string{
		uuid,
		wave2cMoneyFirstNonEmpty(filingType, "-"),
		wave2cMoneyFirstNonEmpty(strings.TrimSpace(yearStr+" "+period), "-"),
		wave2cMoneyFirstNonEmpty(regName, "-"),
		wave2cMoneyFirstNonEmpty(clientName, "-"),
	}
	return rec, row, docURL
}

// ============================================================================
// #75 SAM.gov Opportunities & Entities (sam_gov_json)
// ============================================================================

func wave2cMoneyFormatSAMGovJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cMoneyIsJSONError(obj) {
		return nil, false
	}

	// Opportunities v2: opportunitiesData[]
	if opps, hasOpps := obj["opportunitiesData"].([]any); hasOpps {
		if len(opps) == 0 {
			return nil, false
		}
		totalCount := len(opps)
		if tr, okT := jsonValueToFloat(obj["totalRecords"]); okT && tr >= float64(len(opps)) {
			totalCount = int(tr)
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		for _, item := range opps {
			om, okM := item.(map[string]any)
			if !okM {
				continue
			}
			if len(recs) >= wave2cMoneyMaxRecords {
				break
			}
			noticeID := wave2cMoneyPlain(om["noticeId"], 120)
			title := wave2cMoneyPlain(om["title"], 240)
			if noticeID == "" && title == "" {
				continue
			}
			solNum := wave2cMoneyPlain(om["solicitationNumber"], 120)
			agency := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(om["fullParentPathName"], 200), wave2cMoneyPlain(om["department"], 160))
			posted := wave2cMoneyNormalizeDate(jsonScalarToString(om["postedDate"]))
			deadline := wave2cMoneyNormalizeDate(jsonScalarToString(om["responseDeadLine"]))
			oppType := wave2cMoneyPlain(om["type"], 80)
			naics := wave2cMoneyPlain(om["naicsCode"], 24)
			uiLink := SanitizeSchemaHTTPSURL(om["uiLink"], "https://sam.gov/")
			if uiLink == "" && noticeID != "" {
				uiLink = "https://sam.gov/opp/" + url.PathEscape(noticeID) + "/view"
			}
			if uiLink != "" {
				links = append(links, uiLink)
			}

			rec := map[string]any{"source": "sam-gov"}
			if noticeID != "" {
				rec["noticeId"] = noticeID
			}
			if title != "" {
				rec["title"] = title
			}
			if solNum != "" {
				rec["solicitationNumber"] = solNum
			}
			if agency != "" {
				rec["agency"] = agency
			}
			if posted != "" {
				rec["postedDate"] = posted
			}
			if deadline != "" {
				rec["responseDeadLine"] = deadline
			}
			if oppType != "" {
				rec["type"] = oppType
			}
			if naics != "" {
				rec["naicsCode"] = naics
			}
			if uiLink != "" {
				rec["url"] = uiLink
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cMoneyFirstNonEmpty(solNum, noticeID, "-"),
				escapeDeclMarkdownBrackets(wave2cMoneyFirstNonEmpty(title, "-")),
				wave2cMoneyFirstNonEmpty(agency, "-"),
				wave2cMoneyFirstNonEmpty(posted, "-"),
				wave2cMoneyFirstNonEmpty(deadline, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		docTitle := "SAM.gov Contract Opportunities"
		if len(recs) == 1 {
			if t := wave2cMoneyPlain(recs[0]["title"], 240); t != "" {
				docTitle = t + " — SAM.gov"
			}
		}
		truncated := totalCount > len(recs)
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(docTitle),
			fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
			"## Opportunities\n\n" + formatDeclarativeGFMTable([]string{"Solicitation / ID", "Title", "Agency", "Posted", "Deadline"}, rows),
		}
		out := &DeclarativeFormattedDoc{
			Title:     docTitle,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2cMoneyIntPtr(totalCount),
			Returned:  wave2cMoneyIntPtr(len(recs)),
			Truncated: wave2cMoneyBoolPtr(truncated),
		}
		if truncated {
			out.NextCursor = strconv.Itoa(len(recs))
		}
		return out, true
	}

	// Entity Information v3: entityData[]
	if ents, hasEnts := obj["entityData"].([]any); hasEnts {
		if len(ents) == 0 {
			return nil, false
		}
		totalCount := len(ents)
		if tr, okT := jsonValueToFloat(obj["totalRecords"]); okT && tr >= float64(len(ents)) {
			totalCount = int(tr)
		}
		var recs []map[string]any
		var rows [][]string
		for _, item := range ents {
			em, okM := item.(map[string]any)
			if !okM {
				continue
			}
			if len(recs) >= wave2cMoneyMaxRecords {
				break
			}
			reg, _ := em["entityRegistration"].(map[string]any)
			if reg == nil {
				reg = em
			}
			uei := wave2cMoneyPlain(reg["ueiSAM"], 32)
			legalName := wave2cMoneyPlain(reg["legalBusinessName"], 240)
			if uei == "" && legalName == "" {
				continue
			}
			cage := wave2cMoneyPlain(reg["cageCode"], 16)
			status := wave2cMoneyPlain(reg["registrationStatus"], 64)
			expDate := wave2cMoneyNormalizeDate(jsonScalarToString(reg["registrationExpirationDate"]))
			rec := map[string]any{"source": "sam-gov"}
			if uei != "" {
				rec["ueiSAM"] = uei
			}
			if legalName != "" {
				rec["legalBusinessName"] = legalName
			}
			if cage != "" {
				rec["cageCode"] = cage
			}
			if status != "" {
				rec["registrationStatus"] = status
			}
			if expDate != "" {
				rec["expirationDate"] = expDate
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cMoneyFirstNonEmpty(uei, "-"),
				escapeDeclMarkdownBrackets(wave2cMoneyFirstNonEmpty(legalName, "-")),
				wave2cMoneyFirstNonEmpty(cage, "-"),
				wave2cMoneyFirstNonEmpty(status, "-"),
				wave2cMoneyFirstNonEmpty(expDate, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "SAM.gov Entity Registrations"
		truncated := totalCount > len(recs)
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
			"## Entities\n\n" + formatDeclarativeGFMTable([]string{"UEI", "Legal Business Name", "CAGE", "Status", "Expires"}, rows),
		}
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   recs,
			Total:     wave2cMoneyIntPtr(totalCount),
			Returned:  wave2cMoneyIntPtr(len(recs)),
			Truncated: wave2cMoneyBoolPtr(truncated),
		}, true
	}

	if id, title, summary, updatedAt, isCan := wave2cMoneyIsCanonicalSummary(obj); isCan {
		return wave2cMoneyBuildCanonicalDoc("sam-gov", id, title, summary, updatedAt, origURL)
	}
	return nil, false
}

// ============================================================================
// #76 Grants.gov Opportunity (grants_gov_json)
// ============================================================================

func wave2cMoneyFormatGrantsGovJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cMoneyIsJSONError(obj) {
		return nil, false
	}
	if ec, okEC := jsonValueToFloat(obj["errorcode"]); okEC && ec != 0 {
		return nil, false
	}

	dataObj, hasData := obj["data"].(map[string]any)
	if !hasData || len(dataObj) == 0 {
		if id, title, summary, updatedAt, isCan := wave2cMoneyIsCanonicalSummary(obj); isCan {
			return wave2cMoneyBuildCanonicalDoc("grants-gov", id, title, summary, updatedAt, origURL)
		}
		return nil, false
	}

	oppID := wave2cMoneyPlain(dataObj["id"], 32)
	oppNum := wave2cMoneyPlain(dataObj["opportunityNumber"], 80)
	title := wave2cMoneyPlain(dataObj["opportunityTitle"], 256)
	if oppID == "" || title == "" {
		return nil, false
	}
	agencyCode := wave2cMoneyPlain(dataObj["owningAgencyCode"], 40)
	var categoryDesc string
	if catObj, okCat := dataObj["opportunityCategory"].(map[string]any); okCat {
		categoryDesc = wave2cMoneyPlain(catObj["description"], 120)
	}

	syn, _ := dataObj["synopsis"].(map[string]any)
	var agencyName, postDate, respDate, synDesc, contactEmail string
	var ceilingStr, floorStr, estFundStr string
	if syn != nil {
		agencyName = wave2cMoneyPlain(syn["agencyName"], 160)
		postDate = wave2cMoneyNormalizeDate(jsonScalarToString(syn["postingDate"]))
		respDate = wave2cMoneyNormalizeDate(jsonScalarToString(syn["responseDate"]))
		synDesc = SanitizeSchemaPlainField(stripTagsInlineLinear(jsonScalarToString(syn["synopsisDesc"])), 2400)
		contactEmail = wave2cMoneyPlain(syn["agencyContactEmail"], 120)
		_, ceilingStr, _ = wave2cMoneyFormatMoney(syn["awardCeiling"])
		_, floorStr, _ = wave2cMoneyFormatMoney(syn["awardFloor"])
		_, estFundStr, _ = wave2cMoneyFormatMoney(syn["estimatedFunding"])
	}

	detailURL := "https://www.grants.gov/search-results-detail/" + oppID
	rec := map[string]any{
		"source": "grants-gov",
		"id":     oppID,
		"title":  title,
		"url":    detailURL,
	}
	if oppNum != "" {
		rec["opportunityNumber"] = oppNum
	}
	if agencyName != "" {
		rec["agencyName"] = agencyName
	} else if agencyCode != "" {
		rec["agencyCode"] = agencyCode
	}
	if categoryDesc != "" {
		rec["category"] = categoryDesc
	}
	if postDate != "" {
		rec["postingDate"] = postDate
	}
	if respDate != "" {
		rec["responseDate"] = respDate
	}
	if ceilingStr != "" {
		rec["awardCeiling"] = ceilingStr
	}
	if floorStr != "" {
		rec["awardFloor"] = floorStr
	}
	if estFundStr != "" {
		rec["estimatedFunding"] = estFundStr
	}

	var bullets []string
	bullets = append(bullets, "- **Opportunity ID**: `"+oppID+"`")
	if oppNum != "" {
		bullets = append(bullets, "- **Opportunity Number**: `"+oppNum+"`")
	}
	if agencyName != "" {
		bullets = append(bullets, "- **Agency**: "+agencyName)
	} else if agencyCode != "" {
		bullets = append(bullets, "- **Agency Code**: "+agencyCode)
	}
	if categoryDesc != "" {
		bullets = append(bullets, "- **Category**: "+categoryDesc)
	}
	if postDate != "" {
		bullets = append(bullets, "- **Posted**: "+postDate)
	}
	if respDate != "" {
		bullets = append(bullets, "- **Close Date**: "+respDate)
	}
	if estFundStr != "" {
		bullets = append(bullets, "- **Estimated Funding**: "+estFundStr)
	}
	if ceilingStr != "" && floorStr != "" {
		bullets = append(bullets, "- **Award Range**: "+floorStr+" to "+ceilingStr)
	} else if ceilingStr != "" {
		bullets = append(bullets, "- **Award Ceiling**: "+ceilingStr)
	} else if floorStr != "" {
		bullets = append(bullets, "- **Award Floor**: "+floorStr)
	}
	if contactEmail != "" {
		bullets = append(bullets, "- **Contact**: "+contactEmail)
	}
	bullets = append(bullets, "- **URL**: ["+escapeDeclMarkdownBrackets(title)+"]("+detailURL+")")

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if synDesc != "" {
		blocks = append(blocks, "## Synopsis\n\n"+synDesc)
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   SanitizeSchemaPlainField(synDesc, 280),
		PublishedTime: postDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         []string{detailURL},
		Records:       []map[string]any{rec},
		Total:         wave2cMoneyIntPtr(1),
		Returned:      wave2cMoneyIntPtr(1),
		Truncated:     wave2cMoneyBoolPtr(false),
	}, true
}

// ============================================================================
// #77 FPDS Atom XML & SAM.gov Contract Awards JSON
// ============================================================================

type wave2cMoneyFPDSFeedEntry struct {
	id           string
	title        string
	link         string
	updated      string
	summary      string
	piid         string
	agencyName   string
	signedDate   string
	obligatedAmt string
}

func wave2cMoneyFormatFPDSAtomXML(rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	clean := strings.TrimSpace(stripInvisibleAndNUL(rawBody))
	if clean == "" {
		return nil, false
	}
	head := clean
	if len(head) > 16384 {
		head = head[:16384]
	}
	headLow := asciiLowerExtractString(head)
	if strings.Contains(headLow, "<html") ||
		strings.Contains(headLow, "ezsearch - page not found") ||
		strings.Contains(headLow, "just a moment") ||
		strings.Contains(headLow, "access denied") ||
		!strings.Contains(headLow, "<feed") {
		return nil, false
	}

	dec := xml.NewDecoder(strings.NewReader(clean))
	dec.Strict = false

	var feedTitle string
	var entries []wave2cMoneyFPDSFeedEntry
	var cur *wave2cMoneyFPDSFeedEntry
	var stack []string
	var textBuf strings.Builder
	tokens := 0

xmlLoop:
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false
		}
		tokens++
		if tokens > wave2cMoneyMaxXMLTokens {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			stack = append(stack, local)
			textBuf.Reset()
			if local == "entry" {
				cur = &wave2cMoneyFPDSFeedEntry{}
			} else if local == "link" && cur != nil {
				for _, attr := range t.Attr {
					if strings.EqualFold(attr.Name.Local, "href") && cur.link == "" {
						cur.link = SanitizeSchemaHTTPSURL(attr.Value, "https://www.fpds.gov/")
					}
				}
			} else if local == "agencyid" && cur != nil {
				for _, attr := range t.Attr {
					if strings.EqualFold(attr.Name.Local, "name") && cur.agencyName == "" {
						cur.agencyName = SanitizeSchemaPlainField(attr.Value, 160)
					}
				}
			}
		case xml.CharData:
			if len(stack) > 0 {
				textBuf.Write(t)
			}
		case xml.EndElement:
			local := strings.ToLower(t.Name.Local)
			val := SanitizeSchemaPlainField(textBuf.String(), 600)
			textBuf.Reset()
			if cur == nil {
				if local == "title" && feedTitle == "" && val != "" {
					feedTitle = val
				}
			} else {
				switch local {
				case "id":
					if cur.id == "" {
						cur.id = val
					}
				case "title":
					if cur.title == "" {
						cur.title = val
					}
				case "updated", "modified":
					if cur.updated == "" {
						cur.updated = wave2cMoneyNormalizeDate(val)
					}
				case "summary":
					if cur.summary == "" {
						cur.summary = val
					}
				case "piid":
					if cur.piid == "" {
						cur.piid = val
					}
				case "signeddate":
					if cur.signedDate == "" {
						cur.signedDate = wave2cMoneyNormalizeDate(val)
					}
				case "obligatedamount", "dollarsobligated":
					if cur.obligatedAmt == "" {
						if _, amtStr, okAmt := wave2cMoneyFormatMoney(val); okAmt {
							cur.obligatedAmt = amtStr
						}
					}
				case "agencyid":
					if cur.agencyName == "" && val != "" {
						cur.agencyName = val
					}
				case "entry":
					if cur.title != "" || cur.piid != "" || cur.id != "" {
						entries = append(entries, *cur)
					}
					cur = nil
				}
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			if len(entries) >= wave2cMoneyMaxRecords*2 {
				break xmlLoop
			}
		}
	}

	if len(entries) == 0 {
		return nil, false
	}
	totalCount := len(entries)
	capLen := len(entries)
	if capLen > wave2cMoneyMaxRecords {
		capLen = wave2cMoneyMaxRecords
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, e := range entries[:capLen] {
		rec := map[string]any{
			"source": "fpds-sam-contract-awards",
		}
		if e.id != "" {
			rec["id"] = e.id
		}
		if e.piid != "" {
			rec["piid"] = e.piid
		}
		if e.title != "" {
			rec["title"] = e.title
		}
		if e.agencyName != "" {
			rec["agency"] = e.agencyName
		}
		if e.signedDate != "" {
			rec["signedDate"] = e.signedDate
		} else if e.updated != "" {
			rec["updated"] = e.updated
		}
		if e.obligatedAmt != "" {
			rec["obligatedAmount"] = e.obligatedAmt
		}
		if e.summary != "" {
			rec["summary"] = e.summary
		}
		if e.link != "" {
			rec["url"] = e.link
			if !seenLinks[e.link] {
				seenLinks[e.link] = true
				links = append(links, e.link)
			}
		}
		recs = append(recs, rec)

		dispTitle := escapeDeclMarkdownBrackets(wave2cMoneyFirstNonEmpty(e.title, e.piid, e.id))
		if e.link != "" {
			dispTitle = "[" + dispTitle + "](" + e.link + ")"
		}
		rows = append(rows, []string{
			wave2cMoneyFirstNonEmpty(e.piid, e.id, "-"),
			dispTitle,
			wave2cMoneyFirstNonEmpty(e.agencyName, "-"),
			wave2cMoneyFirstNonEmpty(e.obligatedAmt, e.summary, "-"),
			wave2cMoneyFirstNonEmpty(e.signedDate, e.updated, "-"),
		})
	}

	title := wave2cMoneyFirstNonEmpty(feedTitle, "FPDS Federal Contract Awards Feed")
	if q := wave2cMoneyPlain(params["q"], 100); q != "" && feedTitle == "" {
		title = "FPDS Contract Awards: " + q
	}
	truncated := totalCount > len(recs)
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
		"## Contract Awards\n\n" + formatDeclarativeGFMTable([]string{"PIID / ID", "Award", "Agency", "Amount / Summary", "Date"}, rows),
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cMoneyIntPtr(totalCount),
		Returned:  wave2cMoneyIntPtr(len(recs)),
		Truncated: wave2cMoneyBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

func wave2cMoneyFormatSAMAwardsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cMoneyIsJSONError(obj) {
		return nil, false
	}
	var rawList []any
	for _, k := range []string{"awardSummary", "results", "data", "contractAwards"} {
		if arr, okArr := obj[k].([]any); okArr {
			rawList = arr
			break
		}
	}
	if rawList == nil {
		if id, title, summary, updatedAt, isCan := wave2cMoneyIsCanonicalSummary(obj); isCan {
			return wave2cMoneyBuildCanonicalDoc("fpds-sam-contract-awards", id, title, summary, updatedAt, origURL)
		}
		return nil, false
	}
	if len(rawList) == 0 {
		return nil, false
	}

	totalCount := len(rawList)
	if tr, okT := jsonValueToFloat(obj["totalRecords"]); okT && tr >= float64(len(rawList)) {
		totalCount = int(tr)
	}
	var recs []map[string]any
	var rows [][]string
	for _, item := range rawList {
		am, okM := item.(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cMoneyMaxRecords {
			break
		}
		piid := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(am["piid"], 64), wave2cMoneyPlain(am["awardId"], 64), wave2cMoneyPlain(am["id"], 64))
		title := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(am["title"], 240), wave2cMoneyPlain(am["descriptionOfRequirement"], 240), piid)
		if piid == "" && title == "" {
			continue
		}
		agency := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(am["awardingAgencyName"], 160), wave2cMoneyPlain(am["departmentName"], 160))
		recipient := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(am["recipientName"], 160), wave2cMoneyPlain(am["vendorName"], 160))
		_, amtStr, _ := wave2cMoneyFormatMoney(am["obligatedAmount"])
		if amtStr == "" {
			_, amtStr, _ = wave2cMoneyFormatMoney(am["baseAndAllOptionsValue"])
		}
		signedDate := wave2cMoneyNormalizeDate(wave2cMoneyFirstNonEmpty(jsonScalarToString(am["dateSigned"]), jsonScalarToString(am["signedDate"])))

		rec := map[string]any{"source": "fpds-sam-contract-awards"}
		if piid != "" {
			rec["piid"] = piid
		}
		if title != "" {
			rec["title"] = title
		}
		if agency != "" {
			rec["agency"] = agency
		}
		if recipient != "" {
			rec["recipient"] = recipient
		}
		if amtStr != "" {
			rec["obligatedAmount"] = amtStr
		}
		if signedDate != "" {
			rec["signedDate"] = signedDate
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cMoneyFirstNonEmpty(piid, "-"),
			escapeDeclMarkdownBrackets(wave2cMoneyFirstNonEmpty(title, "-")),
			wave2cMoneyFirstNonEmpty(recipient, "-"),
			wave2cMoneyFirstNonEmpty(amtStr, "-"),
			wave2cMoneyFirstNonEmpty(signedDate, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	truncated := totalCount > len(recs)
	title := "SAM.gov Contract Awards"
	blocks := []string{
		"# " + title,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
		"## Contract Awards\n\n" + formatDeclarativeGFMTable([]string{"PIID", "Description", "Recipient", "Obligated", "Signed"}, rows),
	}
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2cMoneyIntPtr(totalCount),
		Returned:  wave2cMoneyIntPtr(len(recs)),
		Truncated: wave2cMoneyBoolPtr(truncated),
	}, true
}

// ============================================================================
// #78 U.S. Treasury Fiscal Data (treasury_fiscal_json)
// ============================================================================

func wave2cMoneyFormatTreasuryFiscalJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cMoneyIsJSONError(obj) {
		return nil, false
	}
	dataArr, hasData := obj["data"].([]any)
	if !hasData {
		if id, title, summary, updatedAt, isCan := wave2cMoneyIsCanonicalSummary(obj); isCan {
			return wave2cMoneyBuildCanonicalDoc("treasury-fiscal-data", id, title, summary, updatedAt, origURL)
		}
		return nil, false
	}
	if len(dataArr) == 0 {
		return nil, false
	}

	meta, _ := obj["meta"].(map[string]any)
	labelsMap, _ := meta["labels"].(map[string]any)
	totalCount := len(dataArr)
	if tc, okTC := jsonValueToFloat(meta["total-count"]); okTC && tc >= float64(len(dataArr)) {
		totalCount = int(tc)
	}

	firstRow, okFirst := dataArr[0].(map[string]any)
	if !okFirst || len(firstRow) == 0 {
		return nil, false
	}

	var keys []string
	for k := range labelsMap {
		if _, exists := firstRow[k]; exists {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		for k := range firstRow {
			keys = append(keys, k)
		}
		sort.Strings(keys)
	} else {
		// Deterministic column order with record_date first if present
		sort.Slice(keys, func(i, j int) bool {
			if keys[i] == "record_date" {
				return true
			}
			if keys[j] == "record_date" {
				return false
			}
			return keys[i] < keys[j]
		})
	}
	if len(keys) > 6 {
		keys = keys[:6]
	}

	headers := make([]string, len(keys))
	for i, k := range keys {
		lbl := ""
		if labelsMap != nil {
			lbl = wave2cMoneyPlain(labelsMap[k], 64)
		}
		headers[i] = wave2cMoneyFirstNonEmpty(lbl, k)
	}

	var recs []map[string]any
	var rows [][]string
	for _, item := range dataArr {
		rm, okR := item.(map[string]any)
		if !okR {
			continue
		}
		if len(recs) >= wave2cMoneyMaxRecords {
			break
		}
		rec := map[string]any{"source": "treasury-fiscal-data"}
		row := make([]string, len(keys))
		for i, k := range keys {
			val := wave2cMoneyPlain(rm[k], 160)
			if val != "" {
				rec[k] = val
			}
			row[i] = wave2cMoneyFirstNonEmpty(val, "-")
		}
		recs = append(recs, rec)
		rows = append(rows, row)
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "U.S. Treasury Fiscal Data"
	if slugTitle := ExtractSlugTitleFromURL(origURL); slugTitle != "" &&
		!strings.EqualFold(slugTitle, "debt to penny") &&
		!strings.EqualFold(slugTitle, "debt to the penny") {
		title = "U.S. Treasury Fiscal Data — " + slugTitle
	} else if strings.Contains(strings.ToLower(origURL), "debt") {
		title = "U.S. Treasury Debt to the Penny"
	}

	truncated := totalCount > len(recs)
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
		"## Dataset Records\n\n" + formatDeclarativeGFMTable(headers, rows),
	}
	out := &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: wave2cMoneyNormalizeDate(jsonScalarToString(firstRow["record_date"])),
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       recs,
		Total:         wave2cMoneyIntPtr(totalCount),
		Returned:      wave2cMoneyIntPtr(len(recs)),
		Truncated:     wave2cMoneyBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

// ============================================================================
// #79 ProPublica Nonprofit Explorer (propublica_nonprofit_json)
// ============================================================================

func wave2cMoneyFormatProPublicaJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cMoneyIsJSONError(obj) {
		return nil, false
	}
	org, hasOrg := obj["organization"].(map[string]any)
	if !hasOrg || len(org) == 0 {
		if id, title, summary, updatedAt, isCan := wave2cMoneyIsCanonicalSummary(obj); isCan {
			return wave2cMoneyBuildCanonicalDoc("propublica-nonprofits", id, title, summary, updatedAt, origURL)
		}
		return nil, false
	}

	name := wave2cMoneyPlain(org["name"], 240)
	einDigits := wave2cMoneyPlain(org["ein"], 20)
	if name == "" || einDigits == "" {
		return nil, false
	}
	einFormatted := wave2cMoneyNormalizeEIN(einDigits)
	if einFormatted == "" {
		einFormatted = einDigits
	}
	city := wave2cMoneyPlain(org["city"], 80)
	state := wave2cMoneyPlain(org["state"], 24)
	ntee := wave2cMoneyPlain(org["ntee_code"], 24)
	subsec := wave2cMoneyPlain(org["subsection_code"], 16)
	rulingDate := wave2cMoneyNormalizeDate(jsonScalarToString(org["ruling_date"]))
	orgURL := "https://projects.propublica.org/nonprofits/organizations/" + einDigits

	rec := map[string]any{
		"source": "propublica-nonprofits",
		"ein":    einDigits,
		"name":   name,
		"url":    orgURL,
	}
	if city != "" {
		rec["city"] = city
	}
	if state != "" {
		rec["state"] = state
	}
	if ntee != "" {
		rec["nteeCode"] = ntee
	}
	if subsec != "" {
		rec["subsectionCode"] = subsec
	}

	title := fmt.Sprintf("%s (EIN %s) — ProPublica Nonprofit Explorer", name, einFormatted)
	var bullets []string
	bullets = append(bullets, "- **EIN**: `"+einFormatted+"` (`"+einDigits+"`)")
	if city != "" || state != "" {
		bullets = append(bullets, "- **Location**: "+strings.Trim(strings.TrimSpace(city+", "+state), ", "))
	}
	if ntee != "" {
		bullets = append(bullets, "- **NTEE Code**: `"+ntee+"`")
	}
	if subsec != "" {
		bullets = append(bullets, "- **IRS Subsection**: 501(c)("+subsec+")")
	}
	if rulingDate != "" {
		bullets = append(bullets, "- **Ruling Date**: "+rulingDate)
	}
	bullets = append(bullets, "- **Profile**: ["+escapeDeclMarkdownBrackets(name)+"]("+orgURL+")")

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	links := []string{orgURL}

	if filings, okF := obj["filings_with_data"].([]any); okF && len(filings) > 0 {
		var rows [][]string
		for _, fItem := range filings {
			fm, okM := fItem.(map[string]any)
			if !okM {
				continue
			}
			taxYr := wave2cMoneyPlain(fm["tax_prd_yr"], 12)
			formType := wave2cMoneyPlain(fm["formtype"], 16)
			_, revStr, _ := wave2cMoneyFormatMoney(fm["totrevenue"])
			_, expStr, _ := wave2cMoneyFormatMoney(fm["totfuncexpns"])
			_, astStr, _ := wave2cMoneyFormatMoney(fm["totassetsend"])
			pdfURL := SanitizeSchemaHTTPSURL(fm["pdf_url"], "https://projects.propublica.org/")
			if pdfURL != "" {
				links = append(links, pdfURL)
			}
			rows = append(rows, []string{
				wave2cMoneyFirstNonEmpty(taxYr, "-"),
				wave2cMoneyFirstNonEmpty(formType, "-"),
				wave2cMoneyFirstNonEmpty(revStr, "-"),
				wave2cMoneyFirstNonEmpty(expStr, "-"),
				wave2cMoneyFirstNonEmpty(astStr, "-"),
			})
			if len(rows) >= 15 {
				break
			}
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Form 990 Filings\n\n"+formatDeclarativeGFMTable([]string{"Tax Year", "Form", "Revenue", "Expenses", "Assets"}, rows))
		}
	}

	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   []map[string]any{rec},
		Total:     wave2cMoneyIntPtr(1),
		Returned:  wave2cMoneyIntPtr(1),
		Truncated: wave2cMoneyBoolPtr(false),
	}, true
}

// ============================================================================
// #80 IRS TEOS (irs_teos_json)
// ============================================================================

func wave2cMoneyFormatIRSTeosJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cMoneyIsJSONError(obj) {
		return nil, false
	}
	var items []any
	for _, k := range []string{"organizations", "items", "results", "data"} {
		if arr, okArr := obj[k].([]any); okArr {
			items = arr
			break
		}
	}
	if items == nil {
		if id, title, summary, updatedAt, isCan := wave2cMoneyIsCanonicalSummary(obj); isCan {
			return wave2cMoneyBuildCanonicalDoc("irs-teos", id, title, summary, updatedAt, origURL)
		}
		return nil, false
	}
	if len(items) == 0 {
		return nil, false
	}

	totalCount := len(items)
	var recs []map[string]any
	var rows [][]string
	for _, it := range items {
		om, okM := it.(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cMoneyMaxRecords {
			break
		}
		ein := wave2cMoneyFirstNonEmpty(wave2cMoneyNormalizeEIN(om["ein"]), wave2cMoneyPlain(om["ein"], 24))
		name := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(om["name"], 240), wave2cMoneyPlain(om["organizationName"], 240))
		if ein == "" && name == "" {
			continue
		}
		city := wave2cMoneyPlain(om["city"], 80)
		state := wave2cMoneyPlain(om["state"], 24)
		deduct := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(om["deductibilityStatus"], 120), wave2cMoneyPlain(om["deductibility"], 120))
		rec := map[string]any{"source": "irs-teos"}
		if ein != "" {
			rec["ein"] = ein
		}
		if name != "" {
			rec["name"] = name
		}
		if city != "" {
			rec["city"] = city
		}
		if state != "" {
			rec["state"] = state
		}
		if deduct != "" {
			rec["deductibilityStatus"] = deduct
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cMoneyFirstNonEmpty(ein, "-"),
			escapeDeclMarkdownBrackets(wave2cMoneyFirstNonEmpty(name, "-")),
			wave2cMoneyFirstNonEmpty(strings.Trim(strings.TrimSpace(city+", "+state), ", "), "-"),
			wave2cMoneyFirstNonEmpty(deduct, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	truncated := totalCount > len(recs)
	title := "IRS Tax Exempt Organization Search (TEOS)"
	blocks := []string{
		"# " + title,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
		"## Organizations\n\n" + formatDeclarativeGFMTable([]string{"EIN", "Organization", "Location", "Deductibility"}, rows),
	}
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2cMoneyIntPtr(totalCount),
		Returned:  wave2cMoneyIntPtr(len(recs)),
		Truncated: wave2cMoneyBoolPtr(truncated),
	}, true
}

// ============================================================================
// #81 FDIC BankFind Suite (fdic_bankfind_json)
// ============================================================================

func wave2cMoneyFormatFDICBankFindJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cMoneyIsJSONError(obj) {
		return nil, false
	}
	dataArr, hasData := obj["data"].([]any)
	if !hasData {
		if id, title, summary, updatedAt, isCan := wave2cMoneyIsCanonicalSummary(obj); isCan {
			return wave2cMoneyBuildCanonicalDoc("fdic-bankfind", id, title, summary, updatedAt, origURL)
		}
		return nil, false
	}
	if len(dataArr) == 0 {
		return nil, false
	}

	totalCount := len(dataArr)
	if meta, okM := obj["meta"].(map[string]any); okM {
		if tot, okT := jsonValueToFloat(meta["total"]); okT && tot >= float64(len(dataArr)) {
			totalCount = int(tot)
		}
	}

	var recs []map[string]any
	var rows [][]string
	var links []string

	for _, item := range dataArr {
		wrapper, okW := item.(map[string]any)
		if !okW {
			continue
		}
		if len(recs) >= wave2cMoneyMaxRecords {
			break
		}
		inner, okIn := wrapper["data"].(map[string]any)
		if !okIn {
			inner = wrapper
		}
		cert := wave2cMoneyPlain(inner["CERT"], 24)
		name := wave2cMoneyPlain(inner["NAME"], 240)
		if cert == "" && name == "" {
			continue
		}
		city := wave2cMoneyPlain(inner["CITY"], 80)
		state := wave2cMoneyPlain(inner["STALP"], 16)
		cityState := wave2cMoneyPlain(inner["CITYST"], 100)
		if cityState == "" && (city != "" || state != "") {
			cityState = strings.Trim(strings.TrimSpace(city+", "+state), ", ")
		}
		bkClass := wave2cMoneyPlain(inner["BKCLASS"], 24)
		failDate := wave2cMoneyNormalizeDate(jsonScalarToString(inner["FAILDATE"]))
		repDate := wave2cMoneyNormalizeDate(jsonScalarToString(inner["REPDTE"]))
		webAddr := SanitizeSchemaHTTPSURL(inner["WEBADDR"], "https://www.fdic.gov/")
		if webAddr != "" {
			links = append(links, webAddr)
		}

		// FDIC reports ASSET / DEP / NETINC in thousands of dollars ($000s)
		_, assetStr, hasAsset := wave2cMoneyFormatMoney(inner["ASSET"])
		_, depStr, hasDep := wave2cMoneyFormatMoney(inner["DEP"])

		rec := map[string]any{"source": "fdic-bankfind"}
		if cert != "" {
			rec["cert"] = cert
		}
		if name != "" {
			rec["name"] = name
		}
		if cityState != "" {
			rec["location"] = cityState
		}
		if bkClass != "" {
			rec["bankClass"] = bkClass
		}
		if hasAsset {
			rec["assetsThousands"] = assetStr
		}
		if hasDep {
			rec["depositsThousands"] = depStr
		}
		if failDate != "" {
			rec["failDate"] = failDate
		}
		if repDate != "" {
			rec["reportDate"] = repDate
		}
		if webAddr != "" {
			rec["website"] = webAddr
		}
		recs = append(recs, rec)

		rows = append(rows, []string{
			wave2cMoneyFirstNonEmpty(cert, "-"),
			escapeDeclMarkdownBrackets(wave2cMoneyFirstNonEmpty(name, "-")),
			wave2cMoneyFirstNonEmpty(cityState, "-"),
			wave2cMoneyFirstNonEmpty(bkClass, failDate, "-"),
			wave2cMoneyFirstNonEmpty(assetStr, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "FDIC BankFind Institutions"
	if len(recs) == 1 {
		if n := wave2cMoneyPlain(recs[0]["name"], 240); n != "" {
			if c := wave2cMoneyPlain(recs[0]["cert"], 24); c != "" {
				title = fmt.Sprintf("%s (CERT #%s) — FDIC BankFind", n, c)
			} else {
				title = n + " — FDIC BankFind"
			}
		}
	} else if strings.Contains(strings.ToLower(origURL), "failures") {
		title = "FDIC Failed Bank List"
	}

	truncated := totalCount > len(recs)
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
		"## Institutions\n\n" + formatDeclarativeGFMTable([]string{"CERT", "Institution", "Location", "Class / Fail Date", "Assets ($000s)"}, rows),
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cMoneyIntPtr(totalCount),
		Returned:  wave2cMoneyIntPtr(len(recs)),
		Truncated: wave2cMoneyBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

// ============================================================================
// #82 NCUA Credit Unions (ncua_json)
// ============================================================================

func wave2cMoneyFormatNCUAJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cMoneyIsJSONError(obj) {
		return nil, false
	}
	charter := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(obj["charterNumber"], 24), wave2cMoneyPlain(obj["CharterNumber"], 24), wave2cMoneyPlain(obj["charter"], 24))
	cuName := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(obj["creditUnionName"], 240), wave2cMoneyPlain(obj["CreditUnionName"], 240), wave2cMoneyPlain(obj["name"], 240))
	if charter == "" && cuName == "" {
		if id, title, summary, updatedAt, isCan := wave2cMoneyIsCanonicalSummary(obj); isCan {
			return wave2cMoneyBuildCanonicalDoc("ncua-credit-unions", id, title, summary, updatedAt, origURL)
		}
		return nil, false
	}

	city := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(obj["city"], 80), wave2cMoneyPlain(obj["City"], 80))
	state := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(obj["state"], 24), wave2cMoneyPlain(obj["State"], 24))
	_, assetsStr, hasAssets := wave2cMoneyFormatMoney(obj["assets"])
	if !hasAssets {
		_, assetsStr, hasAssets = wave2cMoneyFormatMoney(obj["Assets"])
	}

	title := wave2cMoneyFirstNonEmpty(cuName, "NCUA Charter #"+charter)
	if cuName != "" && charter != "" {
		title = fmt.Sprintf("%s (Charter #%s) — NCUA", cuName, charter)
	}
	var bullets []string
	if charter != "" {
		bullets = append(bullets, "- **Charter Number**: `"+charter+"`")
	}
	if city != "" || state != "" {
		bullets = append(bullets, "- **Location**: "+strings.Trim(strings.TrimSpace(city+", "+state), ", "))
	}
	if hasAssets {
		bullets = append(bullets, "- **Total Assets**: "+assetsStr)
	}
	rec := map[string]any{"source": "ncua-credit-unions"}
	if charter != "" {
		rec["charterNumber"] = charter
	}
	if cuName != "" {
		rec["name"] = cuName
	}
	if city != "" {
		rec["city"] = city
	}
	if state != "" {
		rec["state"] = state
	}
	if hasAssets {
		rec["assets"] = assetsStr
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   []map[string]any{rec},
		Total:     wave2cMoneyIntPtr(1),
		Returned:  wave2cMoneyIntPtr(1),
		Truncated: wave2cMoneyBoolPtr(false),
	}, true
}

// ============================================================================
// #84 CFPB Consumer Complaints (cfpb_complaints_json)
// ============================================================================

func wave2cMoneyFormatCFPBJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cMoneyIsJSONError(obj) {
		return nil, false
	}

	hitsWrapper, hasHits := obj["hits"].(map[string]any)
	if !hasHits {
		if id, title, summary, updatedAt, isCan := wave2cMoneyIsCanonicalSummary(obj); isCan {
			return wave2cMoneyBuildCanonicalDoc("cfpb-complaints", id, title, summary, updatedAt, origURL)
		}
		return nil, false
	}
	hitsArr, okArr := hitsWrapper["hits"].([]any)
	if !okArr || len(hitsArr) == 0 {
		return nil, false
	}

	totalCount := len(hitsArr)
	if totObj, okTot := hitsWrapper["total"].(map[string]any); okTot {
		if v, okV := jsonValueToFloat(totObj["value"]); okV && v >= float64(len(hitsArr)) {
			totalCount = int(v)
		}
	}

	var recs []map[string]any
	var rows [][]string
	var singleDoc *DeclarativeFormattedDoc

	for idx, item := range hitsArr {
		hm, okH := item.(map[string]any)
		if !okH {
			continue
		}
		if len(recs) >= wave2cMoneyMaxRecords {
			break
		}
		src, okS := hm["_source"].(map[string]any)
		if !okS {
			src = hm
		}
		cid := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(src["complaint_id"], 32), wave2cMoneyPlain(hm["_id"], 32))
		company := wave2cMoneyPlain(src["company"], 200)
		product := wave2cMoneyPlain(src["product"], 160)
		issue := wave2cMoneyPlain(src["issue"], 200)
		if cid == "" && company == "" && issue == "" {
			continue
		}
		subProduct := wave2cMoneyPlain(src["sub_product"], 160)
		subIssue := wave2cMoneyPlain(src["sub_issue"], 200)
		state := wave2cMoneyPlain(src["state"], 16)
		dateRec := wave2cMoneyNormalizeDate(jsonScalarToString(src["date_received"]))
		resp := wave2cMoneyPlain(src["company_response"], 120)
		timely := wave2cMoneyPlain(src["timely"], 24)
		narrative := wave2cMoneyPlain(src["complaint_what_happened"], 2000)

		rec := map[string]any{"source": "cfpb-complaints"}
		if cid != "" {
			rec["complaintId"] = cid
		}
		if company != "" {
			rec["company"] = company
		}
		if product != "" {
			rec["product"] = product
		}
		if subProduct != "" {
			rec["subProduct"] = subProduct
		}
		if issue != "" {
			rec["issue"] = issue
		}
		if subIssue != "" {
			rec["subIssue"] = subIssue
		}
		if state != "" {
			rec["state"] = state
		}
		if dateRec != "" {
			rec["dateReceived"] = dateRec
		}
		if resp != "" {
			rec["companyResponse"] = resp
		}
		if timely != "" {
			rec["timely"] = timely
		}
		if narrative != "" {
			rec["narrative"] = narrative
		}
		recs = append(recs, rec)

		if idx == 0 && len(hitsArr) == 1 {
			title := fmt.Sprintf("CFPB Complaint #%s", cid)
			if company != "" {
				title += " — " + company
			}
			var bullets []string
			if cid != "" {
				bullets = append(bullets, "- **Complaint ID**: `"+cid+"`")
			}
			if company != "" {
				bullets = append(bullets, "- **Company**: "+company)
			}
			if product != "" {
				pStr := product
				if subProduct != "" {
					pStr += " (" + subProduct + ")"
				}
				bullets = append(bullets, "- **Product**: "+pStr)
			}
			if issue != "" {
				iStr := issue
				if subIssue != "" {
					iStr += " — " + subIssue
				}
				bullets = append(bullets, "- **Issue**: "+iStr)
			}
			if state != "" {
				bullets = append(bullets, "- **State**: "+state)
			}
			if dateRec != "" {
				bullets = append(bullets, "- **Date Received**: "+dateRec)
			}
			if resp != "" {
				bullets = append(bullets, "- **Company Response**: "+resp)
			}
			if timely != "" {
				bullets = append(bullets, "- **Timely Response**: "+timely)
			}
			blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
			if narrative != "" {
				blocks = append(blocks, "## Narrative\n\n"+narrative)
			}
			singleDoc = &DeclarativeFormattedDoc{
				Title:         title,
				Description:   SanitizeSchemaPlainField(issue, 280),
				PublishedTime: dateRec,
				Markdown:      strings.Join(blocks, "\n\n"),
				Records:       recs,
				Total:         wave2cMoneyIntPtr(totalCount),
				Returned:      wave2cMoneyIntPtr(1),
				Truncated:     wave2cMoneyBoolPtr(false),
			}
		}

		rows = append(rows, []string{
			wave2cMoneyFirstNonEmpty(cid, "-"),
			escapeDeclMarkdownBrackets(wave2cMoneyFirstNonEmpty(company, "-")),
			wave2cMoneyFirstNonEmpty(product, "-"),
			wave2cMoneyFirstNonEmpty(issue, "-"),
			wave2cMoneyFirstNonEmpty(dateRec, "-"),
		})
	}

	if len(recs) == 0 {
		return nil, false
	}
	if singleDoc != nil {
		return singleDoc, true
	}
	truncated := totalCount > len(recs)
	title := "CFPB Consumer Complaints"
	blocks := []string{
		"# " + title,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
		"## Complaints\n\n" + formatDeclarativeGFMTable([]string{"ID", "Company", "Product", "Issue", "Received"}, rows),
	}
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2cMoneyIntPtr(totalCount),
		Returned:  wave2cMoneyIntPtr(len(recs)),
		Truncated: wave2cMoneyBoolPtr(truncated),
	}, true
}

// ============================================================================
// #85 OpenCorporates (opencorporates_json)
// ============================================================================

func wave2cMoneyFormatOpenCorporatesJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cMoneyIsJSONError(obj) {
		return nil, false
	}
	resObj, hasRes := obj["results"].(map[string]any)
	if !hasRes {
		if id, title, summary, updatedAt, isCan := wave2cMoneyIsCanonicalSummary(obj); isCan {
			return wave2cMoneyBuildCanonicalDoc("opencorporates", id, title, summary, updatedAt, origURL)
		}
		return nil, false
	}
	comp, hasComp := resObj["company"].(map[string]any)
	if !hasComp || len(comp) == 0 {
		return nil, false
	}

	name := wave2cMoneyPlain(comp["name"], 240)
	compNum := wave2cMoneyPlain(comp["company_number"], 64)
	jur := wave2cMoneyPlain(comp["jurisdiction_code"], 24)
	if name == "" || compNum == "" {
		return nil, false
	}
	compType := wave2cMoneyPlain(comp["company_type"], 120)
	status := wave2cMoneyPlain(comp["current_status"], 80)
	incDate := wave2cMoneyNormalizeDate(jsonScalarToString(comp["incorporation_date"]))
	addr := wave2cMoneyPlain(comp["registered_address_in_full"], 300)
	ocURL := SanitizeSchemaHTTPSURL(comp["opencorporates_url"], "https://opencorporates.com/")
	regURL := SanitizeSchemaHTTPSURL(comp["registry_url"], "https://opencorporates.com/")

	title := fmt.Sprintf("%s (%s/%s) — OpenCorporates", name, wave2cMoneyFirstNonEmpty(jur, "reg"), compNum)
	var bullets []string
	bullets = append(bullets, "- **Company Number**: `"+compNum+"`")
	if jur != "" {
		bullets = append(bullets, "- **Jurisdiction**: `"+jur+"`")
	}
	if compType != "" {
		bullets = append(bullets, "- **Company Type**: "+compType)
	}
	if status != "" {
		bullets = append(bullets, "- **Status**: "+status)
	}
	if incDate != "" {
		bullets = append(bullets, "- **Incorporation Date**: "+incDate)
	}
	if addr != "" {
		bullets = append(bullets, "- **Registered Address**: "+addr)
	}
	var links []string
	if ocURL != "" {
		bullets = append(bullets, "- **OpenCorporates**: ["+escapeDeclMarkdownBrackets(name)+"]("+ocURL+")")
		links = append(links, ocURL)
	}
	if regURL != "" {
		bullets = append(bullets, "- **Official Registry**: [Registry Record]("+regURL+")")
		links = append(links, regURL)
	}

	rec := map[string]any{
		"source":        "opencorporates",
		"name":          name,
		"companyNumber": compNum,
	}
	if jur != "" {
		rec["jurisdictionCode"] = jur
	}
	if compType != "" {
		rec["companyType"] = compType
	}
	if status != "" {
		rec["status"] = status
	}
	if incDate != "" {
		rec["incorporationDate"] = incDate
	}
	if addr != "" {
		rec["registeredAddress"] = addr
	}
	if ocURL != "" {
		rec["url"] = ocURL
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: incDate,
		Markdown:      "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2cMoneyIntPtr(1),
		Returned:      wave2cMoneyIntPtr(1),
		Truncated:     wave2cMoneyBoolPtr(false),
	}, true
}

// ============================================================================
// #86 State SOS Business Registries (state_sos_json & state_sos_html)
// ============================================================================

func wave2cMoneyFormatStateSOSJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cMoneyIsJSONError(obj) {
		return nil, false
	}
	if rowsObj, okRows := obj["rows"].(map[string]any); okRows && len(rowsObj) > 0 {
		var recs []map[string]any
		var tblRows [][]string
		for _, k := range wave2cMoneySortedKeys(rowsObj) {
			rm, okR := rowsObj[k].(map[string]any)
			if !okR {
				continue
			}
			if len(recs) >= wave2cMoneyMaxRecords {
				break
			}
			entNum := wave2cMoneyFirstNonEmpty(wave2cMoneyPlain(rm["ENTITY_NUM"], 48), k)
			titleList, _ := rm["TITLE"].([]any)
			entName := ""
			if len(titleList) > 0 {
				entName = wave2cMoneyPlain(titleList[0], 240)
			}
			if entName == "" {
				entName = wave2cMoneyPlain(rm["NAME"], 240)
			}
			if entName == "" {
				continue
			}
			status := wave2cMoneyPlain(rm["STATUS"], 80)
			filingDate := wave2cMoneyNormalizeDate(jsonScalarToString(rm["FILING_DATE"]))
			jur := wave2cMoneyPlain(rm["JURISDICTION"], 80)

			rec := map[string]any{
				"source":       "state-sos-business",
				"entityNumber": entNum,
				"name":         entName,
			}
			if status != "" {
				rec["status"] = status
			}
			if filingDate != "" {
				rec["filingDate"] = filingDate
			}
			if jur != "" {
				rec["jurisdiction"] = jur
			}
			recs = append(recs, rec)
			tblRows = append(tblRows, []string{
				entNum,
				escapeDeclMarkdownBrackets(entName),
				wave2cMoneyFirstNonEmpty(status, "-"),
				wave2cMoneyFirstNonEmpty(filingDate, "-"),
				wave2cMoneyFirstNonEmpty(jur, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "State SOS Business Search Results"
		blocks := []string{
			"# " + title,
			"## Entities\n\n" + formatDeclarativeGFMTable([]string{"Entity #", "Name", "Status", "Filing Date", "Jurisdiction"}, tblRows),
		}
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   recs,
			Total:     wave2cMoneyIntPtr(len(recs)),
			Returned:  wave2cMoneyIntPtr(len(recs)),
			Truncated: wave2cMoneyBoolPtr(false),
		}, true
	}

	if id, title, summary, updatedAt, isCan := wave2cMoneyIsCanonicalSummary(obj); isCan {
		return wave2cMoneyBuildCanonicalDoc("state-sos-business", id, title, summary, updatedAt, origURL)
	}
	return nil, false
}

func wave2cMoneySortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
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
	if title == "" || wave2cMoneyIsNegativeTitle(title) {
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
	if title == "" || wave2cMoneyIsNegativeTitle(title) {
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

func wave2cMoneyRunNCUAHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	// mapping.ncua.gov is an Angular CSR shell (and disallowed by robots.txt); only extract real content on ncua.gov
	return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "ncua-credit-unions")
}

func wave2cMoneyRunProPublicaHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "propublica-nonprofits")
}

func wave2cMoneyRunGenericGovHTML(ctx *htmlExtractContextDeclHTML, extractorID, source string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(ctx.rawHTML, wave2cMoneyMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 240)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 240)
	}
	if title == "" || wave2cMoneyIsNegativeTitle(title) {
		return nil
	}

	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:description"), 800)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 800)
	}
	var bullets []string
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
	for _, p := range doc.Select("main p, article p, section p, p", 20) {
		txt := SanitizeSchemaPlainField(p.Text(), 800)
		if len(txt) >= 20 {
			paras = append(paras, txt)
		}
		if len(paras) >= 8 {
			break
		}
	}
	if len(bullets) == 0 && len(paras) == 0 && desc == "" {
		return nil
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	rec := map[string]any{
		"source": source,
		"title":  title,
		"url":    ctx.baseURL,
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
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
