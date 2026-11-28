package extract

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

const (
	wave2cLawMaxRecords   = 25
	wave2cLawMaxJSONBytes = 4 * 1024 * 1024
	wave2cLawMaxHTMLBytes = 1024 * 1024
)

var (
	wave2cLawReNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|page\s+not\s+found|not\s+found|error\s*404|access\s+denied|attention\s+required|just\s+a\s+moment|human\s+verification)(?:\b|$)`)
	wave2cLawReMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|503\s+service)`)
	wave2cLawReErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:403|404|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:403|404|500|502|503|http\s+\d{3})\s+error|error\s+(?:403|404|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave2cLawReDocketOrder   = newLazyRegexp(`(?i)^(\d{1,2}/\d{1,2}/\d{4})\s+(.+)$`)
)

// IsWave2cLawJSONMode reports whether mode is handled by Category I Federal Law & Courts JSON extractors.
func IsWave2cLawJSONMode(mode string) bool {
	switch mode {
	case "congress_gov_json",
		"regulations_gov_json",
		"courtlistener_v4_json",
		"ecfr_api_json",
		"state_legislatures_json",
		"municode_json":
		return true
	default:
		return false
	}
}

// IsWave2cLawHTMLMode reports whether mode is handled by Category I Federal Law & Courts HTML extractors.
func IsWave2cLawHTMLMode(mode string) bool {
	switch mode {
	case "congress_gov_html",
		"regulations_gov_html",
		"courtlistener_html",
		"supremecourt_html",
		"uscode_house_html",
		"state_legislatures_html",
		"municode_html",
		"ecode360_html",
		"amlegal_html":
		return true
	default:
		return false
	}
}

// FormatWave2cLawJSONMode formats a raw JSON twin payload for Category I Federal Law & Courts adapters,
// returning a JSON-encoded DeclarativeFormattedDoc and true when matched and valid.
func FormatWave2cLawJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	if !IsWave2cLawJSONMode(mode) || len(raw) == 0 || len(raw) > wave2cLawMaxJSONBytes {
		return "", false
	}
	parsed, ok := decodeJSONWithNumbers(raw)
	if !ok || parsed == nil {
		return "", false
	}
	doc, docOK := wave2cLawFormatJSONDoc(mode, parsed, params, origURL)
	if !docOK || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// RunWave2cLawHTMLMode runs a post-fetch HTML extractor for Category I Federal Law & Courts adapters,
// returning a JSON-encoded DeclarativePostFetchResult and true when matched and valid.
func RunWave2cLawHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	if !IsWave2cLawHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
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
	extractorID := wave2cLawAdapterIDForHTMLMode(mode)
	res := wave2cLawRunHTMLCtx(mode, ctx, extractorID)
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

func wave2cLawAdapterIDForHTMLMode(mode string) string {
	switch mode {
	case "congress_gov_html":
		return "congress-gov"
	case "regulations_gov_html":
		return "regulations-gov"
	case "courtlistener_html":
		return "courtlistener"
	case "supremecourt_html":
		return "supremecourt-gov"
	case "uscode_house_html":
		return "uscode-house"
	case "state_legislatures_html":
		return "state-legislatures"
	case "municode_html":
		return "municode"
	case "ecode360_html":
		return "ecode360-general-code"
	case "amlegal_html":
		return "american-legal-publishing"
	default:
		return ""
	}
}

func wave2cLawFormatJSONDoc(mode string, parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	switch mode {
	case "congress_gov_json":
		return wave2cLawFormatCongressJSON(parsed, params, origURL)
	case "regulations_gov_json":
		return wave2cLawFormatRegulationsJSON(parsed, origURL)
	case "courtlistener_v4_json":
		return wave2cLawFormatCourtListenerJSON(parsed, origURL)
	case "ecfr_api_json":
		return wave2cLawFormatECFRJSON(parsed, origURL)
	case "state_legislatures_json":
		return wave2cLawFormatStateLegislaturesJSON(parsed, origURL)
	case "municode_json":
		return wave2cLawFormatMunicodeJSON(parsed, origURL)
	default:
		return nil, false
	}
}

func wave2cLawRunHTMLCtx(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || strings.TrimSpace(ctx.rawHTML) == "" {
		return nil
	}
	switch mode {
	case "congress_gov_html":
		return wave2cLawRunGenericLawPortalHTML(ctx, extractorID, "congress.gov")
	case "regulations_gov_html":
		return wave2cLawRunGenericLawPortalHTML(ctx, extractorID, "regulations.gov")
	case "courtlistener_html":
		return wave2cLawRunGenericLawPortalHTML(ctx, extractorID, "courtlistener.com")
	case "supremecourt_html":
		return wave2cLawRunSupremecourtHTML(ctx, extractorID)
	case "uscode_house_html":
		return wave2cLawRunUscodeHouseHTML(ctx, extractorID)
	case "state_legislatures_html":
		return wave2cLawRunGenericLawPortalHTML(ctx, extractorID, "state-legislatures")
	case "municode_html":
		return wave2cLawRunMunicodeHTML(ctx, extractorID)
	case "ecode360_html":
		return wave2cLawRunEcode360HTML(ctx, extractorID)
	case "amlegal_html":
		return wave2cLawRunAmlegalHTML(ctx, extractorID)
	default:
		return nil
	}
}

// ── Shared Sanitization & Negative-Shell Guards ─────────────────────────────────────────────────

func wave2cLawIsJSONErrorObject(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	if st, ok := obj["status"].(string); ok {
		if strings.EqualFold(strings.TrimSpace(st), "ERROR") {
			return true
		}
	}
	for _, errKey := range []string{"error", "errors", "errorMessage", "errorCode", "exception", "alert"} {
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
	for _, statusKey := range []string{"status_code", "statusCode"} {
		if f, ok := jsonValueToFloat(obj[statusKey]); ok && f >= 400 {
			return true
		}
	}
	if detail, okD := obj["detail"].(string); okD && strings.TrimSpace(detail) != "" && len(obj) <= 2 {
		return true
	}
	return false
}

func wave2cLawIsNegativeTitle(title string) bool {
	if title == "" {
		return false
	}
	return wave2cLawReNotFoundTitle.MatchString(title) ||
		wave2cLawReMaintTitle.MatchString(title) ||
		wave2cLawReErrorTitle.MatchString(title)
}

func wave2cLawHasNegativeURL(baseURL string) bool {
	uLower := strings.ToLower(strings.TrimSpace(baseURL))
	if uLower == "" {
		return false
	}
	if strings.Contains(uLower, "unblock.federalregister.gov") ||
		strings.Contains(uLower, "/404") ||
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
		strings.HasSuffix(pathOnly, "/error.htm")
}

func wave2cLawExtractTitleQuick(probe string) string {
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

func wave2cLawHasNegativeHTMLShell(rawHTML, baseURL string) bool {
	if strings.TrimSpace(rawHTML) == "" {
		return true
	}
	if wave2cLawHasNegativeURL(baseURL) {
		return true
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	for _, marker := range []string{
		"cf-browser-verification",
		"challenge-platform",
		"just a moment...",
		"attention required! | cloudflare",
		"errors.edgesuite.net",
		"the request could not be satisfied",
		"generated by cloudfront",
		"aws-waf-captcha",
		"awswaf",
		"<title>access denied</title>",
		"you don't have permission to access",
	} {
		if indexFoldASCIIExtract(probe, marker) >= 0 {
			return true
		}
	}
	title := wave2cLawExtractTitleQuick(probe)
	if wave2cLawIsNegativeTitle(title) {
		return true
	}
	if len(rawHTML) < 4096 &&
		(indexFoldASCIIExtract(probe, `<div id="root"></div>`) >= 0 ||
			indexFoldASCIIExtract(probe, `<div id="app"></div>`) >= 0 ||
			indexFoldASCIIExtract(probe, `<div id="__next"></div>`) >= 0 ||
			indexFoldASCIIExtract(probe, `<app-root></app-root>`) >= 0 ||
			indexFoldASCIIExtract(probe, `<ui-view></ui-view>`) >= 0) &&
		indexFoldASCIIExtract(probe, "<article") < 0 &&
		indexFoldASCIIExtract(probe, "<table") < 0 &&
		indexFoldASCIIExtract(probe, "<h1") < 0 &&
		indexFoldASCIIExtract(probe, "application/ld+json") < 0 {
		return true
	}
	return false
}

func wave2cLawPlain(v any, maxLen int) string {
	return wave2aPlain(v, maxLen)
}

func wave2cLawAbsHTTPSURL(rawVal any, baseURL string) string {
	s := strings.TrimSpace(jsonScalarToString(rawVal))
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//") && baseURL != "" {
		if baseU, err := url.Parse(baseURL); err == nil && baseU.Scheme == "https" && baseU.Host != "" {
			s = "https://" + baseU.Host + s
		}
	}
	return SanitizeSchemaHTTPSURL(s, baseURL)
}

func wave2cLawNonNegInt(v any) (int, bool) {
	f, ok := jsonValueToFloat(v)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0, false
	}
	return int(f), true
}

func wave2cLawSafeCell(v string) string {
	clean := SanitizeSchemaPlainField(v, 220)
	if clean == "" {
		return "-"
	}
	return escapeDeclMarkdownBrackets(strings.ReplaceAll(clean, "|", "&#124;"))
}

// ── #61 congress-gov JSON ───────────────────────────────────────────────────────────────────────

func wave2cLawFormatCongressJSON(parsed any, _ map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cLawIsJSONErrorObject(obj) {
		return nil, false
	}

	if billObj, okB := obj["bill"].(map[string]any); okB && len(billObj) > 0 {
		return wave2cLawFormatCongressBill(billObj, origURL)
	}
	if billsArr, okBs := obj["bills"].([]any); okBs {
		return wave2cLawFormatCongressBillsList(obj, billsArr, origURL)
	}
	if amdObj, okA := obj["amendment"].(map[string]any); okA && len(amdObj) > 0 {
		return wave2cLawFormatCongressAmendment(amdObj, origURL)
	}
	if memObj, okM := obj["member"].(map[string]any); okM && len(memObj) > 0 {
		return wave2cLawFormatCongressMember(memObj, origURL)
	}
	if nomObj, okN := obj["nomination"].(map[string]any); okN && len(nomObj) > 0 {
		return wave2cLawFormatCongressNomination(nomObj, origURL)
	}
	if comObj, okC := obj["committee"].(map[string]any); okC && len(comObj) > 0 {
		return wave2cLawFormatCongressCommittee(comObj, origURL)
	}
	if sumArr, okS := obj["summaries"].([]any); okS {
		return wave2cLawFormatCongressSummaries(obj, sumArr, origURL)
	}
	return nil, false
}

func wave2cLawFormatCongressBill(bill map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	cong := wave2cLawPlain(bill["congress"], 16)
	bType := strings.ToUpper(wave2cLawPlain(bill["type"], 16))
	num := wave2cLawPlain(bill["number"], 24)
	title := wave2cLawPlain(bill["title"], 400)
	if title == "" {
		title = strings.TrimSpace(bType + " " + num)
	}
	if title == "" {
		return nil, false
	}
	billCode := strings.TrimSpace(bType + " " + num)
	chamber := wave2cLawPlain(bill["originChamber"], 64)
	introDate := normalizeISODateWave2a(jsonScalarToString(bill["introducedDate"]))
	updateDate := normalizeISODateWave2a(jsonScalarToString(bill["updateDate"]))
	legURL := wave2cLawAbsHTTPSURL(bill["legislationUrl"], origURL)

	var policyArea string
	if pa, ok := bill["policyArea"].(map[string]any); ok {
		policyArea = wave2cLawPlain(pa["name"], 120)
	}

	var latestActionDate, latestActionText string
	if la, ok := bill["latestAction"].(map[string]any); ok {
		latestActionDate = normalizeISODateWave2a(jsonScalarToString(la["actionDate"]))
		latestActionText = wave2cLawPlain(la["text"], 400)
	}

	var sponsors []string
	if rawSponsors, ok := bill["sponsors"].([]any); ok {
		for _, rs := range rawSponsors {
			sm, okS := rs.(map[string]any)
			if !okS {
				continue
			}
			sName := wave2cLawPlain(sm["fullName"], 120)
			if sName == "" {
				sName = wave2cLawPlain(sm["lastName"], 80)
			}
			if sName != "" {
				sponsors = append(sponsors, sName)
			}
			if len(sponsors) >= 8 {
				break
			}
		}
	}

	var laws []string
	if rawLaws, ok := bill["laws"].([]any); ok {
		for _, rl := range rawLaws {
			lm, okL := rl.(map[string]any)
			if !okL {
				continue
			}
			lt := wave2cLawPlain(lm["type"], 40)
			ln := wave2cLawPlain(lm["number"], 40)
			if ln != "" {
				laws = append(laws, strings.TrimSpace(lt+" "+ln))
			}
		}
	}

	rec := map[string]any{
		"source": "congress-gov",
		"title":  title,
	}
	if cong != "" {
		rec["congress"] = cong
	}
	if billCode != "" {
		rec["bill"] = billCode
	}
	if chamber != "" {
		rec["originChamber"] = chamber
	}
	if introDate != "" {
		rec["introducedDate"] = introDate
	}
	if updateDate != "" {
		rec["updateDate"] = updateDate
	}
	if policyArea != "" {
		rec["policyArea"] = policyArea
	}
	if latestActionText != "" {
		rec["latestAction"] = latestActionText
	}
	if latestActionDate != "" {
		rec["latestActionDate"] = latestActionDate
	}
	if len(sponsors) > 0 {
		rec["sponsors"] = sponsors
	}
	if len(laws) > 0 {
		rec["laws"] = laws
	}
	if legURL != "" {
		rec["url"] = legURL
	}

	var bullets []string
	if billCode != "" {
		bullets = append(bullets, "- **Bill**: `"+billCode+"`")
	}
	if cong != "" {
		bullets = append(bullets, "- **Congress**: "+cong)
	}
	if chamber != "" {
		bullets = append(bullets, "- **Origin Chamber**: "+chamber)
	}
	if introDate != "" {
		bullets = append(bullets, "- **Introduced**: "+introDate)
	}
	if policyArea != "" {
		bullets = append(bullets, "- **Policy Area**: "+policyArea)
	}
	if len(sponsors) > 0 {
		bullets = append(bullets, "- **Sponsors**: "+strings.Join(sponsors, "; "))
	}
	if len(laws) > 0 {
		bullets = append(bullets, "- **Laws**: "+strings.Join(laws, ", "))
	}
	if latestActionText != "" {
		laLine := latestActionText
		if latestActionDate != "" {
			laLine = latestActionDate + " — " + latestActionText
		}
		bullets = append(bullets, "- **Latest Action**: "+laLine)
	}
	if cObj, okC := bill["cosponsors"].(map[string]any); okC {
		if cnt, okCnt := wave2cLawNonNegInt(cObj["count"]); okCnt {
			bullets = append(bullets, fmt.Sprintf("- **Cosponsors**: %d", cnt))
		}
	}
	if aObj, okA := bill["actions"].(map[string]any); okA {
		if cnt, okCnt := wave2cLawNonNegInt(aObj["count"]); okCnt {
			bullets = append(bullets, fmt.Sprintf("- **Actions**: %d", cnt))
		}
	}
	if legURL != "" {
		bullets = append(bullets, "- **Legislation URL**: ["+escapeDeclMarkdownBrackets(billCode)+"]("+legURL+")")
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	var links []string
	if legURL != "" {
		links = append(links, legURL)
	}
	pubTime := introDate
	if pubTime == "" {
		pubTime = updateDate
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   wave2cLawPlain(latestActionText, 280),
		PublishedTime: pubTime,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2aIntPtr(1),
		Returned:      wave2aIntPtr(1),
		Truncated:     wave2aBoolPtr(false),
	}, true
}

func wave2cLawFormatCongressBillsList(root map[string]any, bills []any, origURL string) (*DeclarativeFormattedDoc, bool) {
	total := len(bills)
	if pg, ok := root["pagination"].(map[string]any); ok {
		if cnt, okC := wave2cLawNonNegInt(pg["count"]); okC {
			total = cnt
		}
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	truncated := false
	for _, rawB := range bills {
		bm, okM := rawB.(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		cong := wave2cLawPlain(bm["congress"], 12)
		bType := strings.ToUpper(wave2cLawPlain(bm["type"], 16))
		num := wave2cLawPlain(bm["number"], 24)
		title := wave2cLawPlain(bm["title"], 260)
		code := strings.TrimSpace(bType + " " + num)
		if title == "" {
			title = code
		}
		if title == "" {
			continue
		}
		chamber := wave2cLawPlain(bm["originChamber"], 48)
		uDate := normalizeISODateWave2a(jsonScalarToString(bm["updateDate"]))
		itemURL := wave2cLawAbsHTTPSURL(bm["url"], origURL)
		var laText string
		if la, okL := bm["latestAction"].(map[string]any); okL {
			laText = wave2cLawPlain(la["text"], 160)
		}
		rec := map[string]any{
			"source": "congress-gov",
			"title":  title,
		}
		if code != "" {
			rec["bill"] = code
		}
		if cong != "" {
			rec["congress"] = cong
		}
		if chamber != "" {
			rec["originChamber"] = chamber
		}
		if uDate != "" {
			rec["updateDate"] = uDate
		}
		if itemURL != "" {
			rec["url"] = itemURL
			links = append(links, itemURL)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(code),
			wave2cLawSafeCell(cong),
			wave2cLawSafeCell(title),
			wave2cLawSafeCell(laText),
			wave2cLawSafeCell(uDate),
		})
	}
	if len(recs) == 0 && len(bills) > 0 {
		return nil, false
	}
	if total > len(recs) {
		truncated = true
	}
	docTitle := "Congress.gov Bills"
	blocks := []string{
		"# " + docTitle,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Bills\n\n"+formatDeclarativeGFMTable([]string{"Bill", "Congress", "Title", "Latest Action", "Updated"}, rows))
	} else {
		blocks = append(blocks, "No bills found.")
	}
	out := &DeclarativeFormattedDoc{
		Title:     docTitle,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

func wave2cLawFormatCongressAmendment(amd map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	cong := wave2cLawPlain(amd["congress"], 16)
	aType := strings.ToUpper(wave2cLawPlain(amd["type"], 16))
	num := wave2cLawPlain(amd["number"], 24)
	purpose := wave2cLawPlain(amd["purpose"], 400)
	desc := wave2cLawPlain(amd["description"], 400)
	title := firstNonEmptyWave2a(strings.TrimSpace(aType+" "+num), purpose)
	if title == "" {
		return nil, false
	}
	uDate := normalizeISODateWave2a(jsonScalarToString(amd["updateDate"]))
	subDate := normalizeISODateWave2a(jsonScalarToString(amd["submittedDate"]))
	var laText string
	if la, ok := amd["latestAction"].(map[string]any); ok {
		laText = wave2cLawPlain(la["text"], 300)
	}
	rec := map[string]any{"source": "congress-gov", "title": title}
	if cong != "" {
		rec["congress"] = cong
	}
	if purpose != "" {
		rec["purpose"] = purpose
	}
	if subDate != "" {
		rec["submittedDate"] = subDate
	}
	var bullets []string
	if cong != "" {
		bullets = append(bullets, "- **Congress**: "+cong)
	}
	if subDate != "" {
		bullets = append(bullets, "- **Submitted**: "+subDate)
	}
	if purpose != "" {
		bullets = append(bullets, "- **Purpose**: "+purpose)
	}
	if laText != "" {
		bullets = append(bullets, "- **Latest Action**: "+laText)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" && desc != purpose {
		blocks = append(blocks, desc)
	}
	var links []string
	if u := wave2cLawAbsHTTPSURL(amd["legislationUrl"], origURL); u != "" {
		links = append(links, u)
	}
	pub := firstNonEmptyWave2a(subDate, uDate)
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   firstNonEmptyWave2a(purpose, desc),
		PublishedTime: pub,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2aIntPtr(1),
		Returned:      wave2aIntPtr(1),
		Truncated:     wave2aBoolPtr(false),
	}, true
}

func wave2cLawFormatCongressMember(mem map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	bio := wave2cLawPlain(mem["bioguideId"], 32)
	name := firstNonEmptyWave2a(
		wave2cLawPlain(mem["directOrderName"], 160),
		wave2cLawPlain(mem["invertedOrderName"], 160),
		wave2cLawPlain(mem["name"], 160),
		bio,
	)
	if name == "" {
		return nil, false
	}
	state := wave2cLawPlain(mem["state"], 48)
	party := wave2cLawPlain(mem["partyName"], 64)
	offURL := wave2cLawAbsHTTPSURL(mem["officialWebsiteUrl"], origURL)
	rec := map[string]any{"source": "congress-gov", "name": name}
	if bio != "" {
		rec["bioguideId"] = bio
	}
	if state != "" {
		rec["state"] = state
	}
	if party != "" {
		rec["party"] = party
	}
	var bullets []string
	if bio != "" {
		bullets = append(bullets, "- **Bioguide ID**: `"+bio+"`")
	}
	if state != "" {
		bullets = append(bullets, "- **State**: "+state)
	}
	if party != "" {
		bullets = append(bullets, "- **Party**: "+party)
	}
	if offURL != "" {
		bullets = append(bullets, "- **Official Website**: "+offURL)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(name)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	var links []string
	if offURL != "" {
		links = append(links, offURL)
	}
	return &DeclarativeFormattedDoc{
		Title:     name,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   []map[string]any{rec},
		Total:     wave2aIntPtr(1),
		Returned:  wave2aIntPtr(1),
		Truncated: wave2aBoolPtr(false),
	}, true
}

func wave2cLawFormatCongressNomination(nom map[string]any, _ string) (*DeclarativeFormattedDoc, bool) {
	cong := wave2cLawPlain(nom["congress"], 16)
	num := wave2cLawPlain(nom["number"], 24)
	citation := wave2cLawPlain(nom["citation"], 64)
	desc := wave2cLawPlain(nom["description"], 500)
	title := firstNonEmptyWave2a(citation, strings.TrimSpace("Nomination "+num), desc)
	if title == "" {
		return nil, false
	}
	recDate := normalizeISODateWave2a(jsonScalarToString(nom["receivedDate"]))
	var laText string
	if la, ok := nom["latestAction"].(map[string]any); ok {
		laText = wave2cLawPlain(la["text"], 300)
	}
	rec := map[string]any{"source": "congress-gov", "title": title}
	if cong != "" {
		rec["congress"] = cong
	}
	if num != "" {
		rec["number"] = num
	}
	if recDate != "" {
		rec["receivedDate"] = recDate
	}
	var bullets []string
	if cong != "" {
		bullets = append(bullets, "- **Congress**: "+cong)
	}
	if recDate != "" {
		bullets = append(bullets, "- **Received**: "+recDate)
	}
	if laText != "" {
		bullets = append(bullets, "- **Latest Action**: "+laText)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   desc,
		PublishedTime: recDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{rec},
		Total:         wave2aIntPtr(1),
		Returned:      wave2aIntPtr(1),
		Truncated:     wave2aBoolPtr(false),
	}, true
}

func wave2cLawFormatCongressCommittee(com map[string]any, _ string) (*DeclarativeFormattedDoc, bool) {
	code := wave2cLawPlain(com["systemCode"], 32)
	name := firstNonEmptyWave2a(wave2cLawPlain(com["name"], 240), code)
	if name == "" {
		return nil, false
	}
	chamber := wave2cLawPlain(com["chamber"], 48)
	cType := wave2cLawPlain(com["committeeTypeCode"], 64)
	rec := map[string]any{"source": "congress-gov", "name": name}
	if code != "" {
		rec["systemCode"] = code
	}
	if chamber != "" {
		rec["chamber"] = chamber
	}
	var bullets []string
	if code != "" {
		bullets = append(bullets, "- **System Code**: `"+code+"`")
	}
	if chamber != "" {
		bullets = append(bullets, "- **Chamber**: "+chamber)
	}
	if cType != "" {
		bullets = append(bullets, "- **Type**: "+cType)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(name)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	return &DeclarativeFormattedDoc{
		Title:     name,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   []map[string]any{rec},
		Total:     wave2aIntPtr(1),
		Returned:  wave2aIntPtr(1),
		Truncated: wave2aBoolPtr(false),
	}, true
}

func wave2cLawFormatCongressSummaries(root map[string]any, summaries []any, origURL string) (*DeclarativeFormattedDoc, bool) {
	total := len(summaries)
	if pg, ok := root["pagination"].(map[string]any); ok {
		if cnt, okC := wave2cLawNonNegInt(pg["count"]); okC {
			total = cnt
		}
	}
	var recs []map[string]any
	var blocks []string
	blocks = append(blocks, "# Congress.gov Legislative Summaries")
	truncated := false
	for _, rs := range summaries {
		sm, okM := rs.(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		ver := wave2cLawPlain(sm["versionCode"], 24)
		actDesc := wave2cLawPlain(sm["actionDesc"], 160)
		actDate := normalizeISODateWave2a(jsonScalarToString(sm["actionDate"]))
		rawTxt := jsonScalarToString(sm["text"])
		mdTxt, _ := wave2aHTMLToMD(rawTxt, origURL, nil)
		if mdTxt == "" && actDesc == "" {
			continue
		}
		rec := map[string]any{"source": "congress-gov"}
		if ver != "" {
			rec["versionCode"] = ver
		}
		if actDesc != "" {
			rec["actionDesc"] = actDesc
		}
		if actDate != "" {
			rec["actionDate"] = actDate
		}
		recs = append(recs, rec)
		head := firstNonEmptyWave2a(actDesc, "Summary "+ver)
		if actDate != "" {
			head = head + " (" + actDate + ")"
		}
		sec := "## " + escapeDeclMarkdownBrackets(head)
		if mdTxt != "" {
			sec += "\n\n" + mdTxt
		}
		blocks = append(blocks, sec)
	}
	if len(recs) == 0 && len(summaries) > 0 {
		return nil, false
	}
	if total > len(recs) {
		truncated = true
	}
	return &DeclarativeFormattedDoc{
		Title:     "Congress.gov Legislative Summaries",
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}, true
}

// ── #62 regulations-gov JSON ────────────────────────────────────────────────────────────────────

func wave2cLawFormatRegulationsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cLawIsJSONErrorObject(obj) {
		return nil, false
	}
	if single, okS := obj["data"].(map[string]any); okS && len(single) > 0 {
		return wave2cLawFormatRegulationsSingle(single, origURL)
	}
	if coll, okC := obj["data"].([]any); okC {
		return wave2cLawFormatRegulationsList(obj, coll, origURL)
	}
	return nil, false
}

func wave2cLawBuildRegulationsItemRecord(item map[string]any, origURL string) (map[string]any, []string) {
	id := wave2cLawPlain(item["id"], 80)
	typ := wave2cLawPlain(item["type"], 32)
	attrs, _ := item["attributes"].(map[string]any)
	title := firstNonEmptyWave2a(
		wave2cLawPlain(attrs["title"], 360),
		id,
	)
	agency := wave2cLawPlain(attrs["agencyId"], 40)
	docketID := wave2cLawPlain(attrs["docketId"], 80)
	docType := firstNonEmptyWave2a(wave2cLawPlain(attrs["documentType"], 80), wave2cLawPlain(attrs["docketType"], 80))
	posted := normalizeISODateWave2a(jsonScalarToString(attrs["postedDate"]))
	if posted == "" {
		posted = normalizeISODateWave2a(jsonScalarToString(attrs["modifyDate"]))
	}
	commentEnd := normalizeISODateWave2a(jsonScalarToString(attrs["commentEndDate"]))
	frDoc := wave2cLawPlain(attrs["frDocNum"], 64)
	cfrPart := wave2cLawPlain(attrs["cfrPart"], 120)
	rin := wave2cLawPlain(attrs["rin"], 32)
	abstract := firstNonEmptyWave2a(
		wave2cLawPlain(attrs["docAbstract"], 1000),
		wave2cLawPlain(attrs["dkAbstract"], 1000),
		wave2cLawPlain(attrs["comment"], 1000),
	)

	var webURL string
	if id != "" {
		switch strings.ToLower(typ) {
		case "dockets":
			webURL = "https://www.regulations.gov/docket/" + url.PathEscape(id)
		case "comments":
			webURL = "https://www.regulations.gov/comment/" + url.PathEscape(id)
		default:
			webURL = "https://www.regulations.gov/document/" + url.PathEscape(id)
		}
	}
	var selfLink string
	if linksObj, okL := item["links"].(map[string]any); okL {
		selfLink = wave2cLawAbsHTTPSURL(linksObj["self"], origURL)
	}

	rec := map[string]any{
		"source": "regulations-gov",
	}
	if id != "" {
		rec["id"] = id
	}
	if typ != "" {
		rec["type"] = typ
	}
	if title != "" {
		rec["title"] = title
	}
	if agency != "" {
		rec["agencyId"] = agency
	}
	if docketID != "" {
		rec["docketId"] = docketID
	}
	if docType != "" {
		rec["documentType"] = docType
	}
	if posted != "" {
		rec["postedDate"] = posted
	}
	if commentEnd != "" {
		rec["commentEndDate"] = commentEnd
	}
	if frDoc != "" {
		rec["frDocNum"] = frDoc
	}
	if cfrPart != "" {
		rec["cfrPart"] = cfrPart
	}
	if rin != "" {
		rec["rin"] = rin
	}
	if openForComment, okO := attrs["openForComment"].(bool); okO {
		rec["openForComment"] = openForComment
	}
	if abstract != "" {
		rec["abstract"] = abstract
	}
	if webURL != "" {
		rec["url"] = webURL
	} else if selfLink != "" {
		rec["url"] = selfLink
	}
	row := []string{
		wave2cLawSafeCell(id),
		wave2cLawSafeCell(firstNonEmptyWave2a(docType, typ)),
		wave2cLawSafeCell(agency),
		wave2cLawSafeCell(title),
		wave2cLawSafeCell(posted),
	}
	return rec, row
}

func wave2cLawFormatRegulationsSingle(item map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	rec, _ := wave2cLawBuildRegulationsItemRecord(item, origURL)
	title := wave2cLawPlain(rec["title"], 360)
	if title == "" {
		return nil, false
	}
	attrs, _ := item["attributes"].(map[string]any)
	var bullets []string
	if id := wave2cLawPlain(rec["id"], 80); id != "" {
		bullets = append(bullets, "- **ID**: `"+id+"`")
	}
	if typ := wave2cLawPlain(rec["type"], 32); typ != "" {
		bullets = append(bullets, "- **Resource Type**: "+typ)
	}
	if dt := wave2cLawPlain(rec["documentType"], 80); dt != "" {
		bullets = append(bullets, "- **Document Type**: "+dt)
	}
	if ag := wave2cLawPlain(rec["agencyId"], 40); ag != "" {
		bullets = append(bullets, "- **Agency**: "+ag)
	}
	if dk := wave2cLawPlain(rec["docketId"], 80); dk != "" {
		bullets = append(bullets, "- **Docket ID**: `"+dk+"`")
	}
	if posted := wave2cLawPlain(rec["postedDate"], 64); posted != "" {
		bullets = append(bullets, "- **Posted**: "+posted)
	}
	if cEnd := wave2cLawPlain(rec["commentEndDate"], 64); cEnd != "" {
		bullets = append(bullets, "- **Comment End Date**: "+cEnd)
	}
	if ofc, okO := rec["openForComment"].(bool); okO {
		bullets = append(bullets, fmt.Sprintf("- **Open For Comment**: %v", ofc))
	}
	if fr := wave2cLawPlain(rec["frDocNum"], 64); fr != "" {
		bullets = append(bullets, "- **FR Document Number**: `"+fr+"`")
	}
	if cfr := wave2cLawPlain(rec["cfrPart"], 120); cfr != "" {
		bullets = append(bullets, "- **CFR Part**: "+cfr)
	}
	if rin := wave2cLawPlain(rec["rin"], 32); rin != "" {
		bullets = append(bullets, "- **RIN**: `"+rin+"`")
	}

	var links []string
	seenLink := make(map[string]bool)
	addLink := func(u string) {
		if u != "" && !seenLink[u] {
			seenLink[u] = true
			links = append(links, u)
		}
	}
	addLink(wave2cLawPlain(rec["url"], 500))
	if linksObj, okL := item["links"].(map[string]any); okL {
		addLink(wave2cLawAbsHTTPSURL(linksObj["self"], origURL))
	}

	var fileLines []string
	if ffArr, okFF := attrs["fileFormats"].([]any); okFF {
		for _, rf := range ffArr {
			fm, okF := rf.(map[string]any)
			if !okF {
				continue
			}
			fURL := wave2cLawAbsHTTPSURL(fm["fileUrl"], origURL)
			fFmt := wave2cLawPlain(fm["format"], 32)
			if fURL == "" {
				continue
			}
			addLink(fURL)
			label := firstNonEmptyWave2a(strings.ToUpper(fFmt), "File")
			fileLines = append(fileLines, "- ["+escapeDeclMarkdownBrackets(label)+"]("+fURL+")")
		}
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if abs := wave2cLawPlain(rec["abstract"], 1000); abs != "" {
		blocks = append(blocks, "## Summary\n\n"+abs)
	}
	if len(fileLines) > 0 {
		blocks = append(blocks, "## Attachments\n\n"+strings.Join(fileLines, "\n"))
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   wave2cLawPlain(rec["abstract"], 280),
		Author:        wave2cLawPlain(rec["agencyId"], 64),
		PublishedTime: wave2cLawPlain(rec["postedDate"], 64),
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2aIntPtr(1),
		Returned:      wave2aIntPtr(1),
		Truncated:     wave2aBoolPtr(false),
	}, true
}

func wave2cLawFormatRegulationsList(root map[string]any, coll []any, origURL string) (*DeclarativeFormattedDoc, bool) {
	total := len(coll)
	if meta, okM := root["meta"].(map[string]any); okM {
		if te, okT := wave2cLawNonNegInt(meta["totalElements"]); okT {
			total = te
		}
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	truncated := false
	for _, rawItem := range coll {
		im, okI := rawItem.(map[string]any)
		if !okI || len(im) == 0 {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		rec, row := wave2cLawBuildRegulationsItemRecord(im, origURL)
		if len(rec) <= 1 {
			continue
		}
		recs = append(recs, rec)
		rows = append(rows, row)
		if u := wave2cLawPlain(rec["url"], 500); u != "" {
			links = append(links, u)
		}
	}
	if len(recs) == 0 && len(coll) > 0 {
		return nil, false
	}
	if total > len(recs) {
		truncated = true
	}
	title := "Regulations.gov Search Results"
	blocks := []string{
		"# " + title,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Items\n\n"+formatDeclarativeGFMTable([]string{"ID", "Type", "Agency", "Title", "Posted"}, rows))
	} else {
		blocks = append(blocks, "No rulemaking records matched.")
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

// ── #63 courtlistener JSON ──────────────────────────────────────────────────────────────────────

func wave2cLawFormatCourtListenerJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cLawIsJSONErrorObject(obj) {
		return nil, false
	}
	if results, okR := obj["results"].([]any); okR {
		return wave2cLawFormatCourtListenerList(obj, results, origURL)
	}
	// Single court (/api/rest/v4/courts/scotus/)
	if fullName := wave2cLawPlain(obj["full_name"], 240); fullName != "" && (obj["short_name"] != nil || obj["citation_string"] != nil || obj["jurisdiction"] != nil) {
		return wave2cLawFormatCourtListenerCourt(obj, origURL)
	}
	// Single cluster or docket (/api/rest/v4/clusters/{id}/ or /dockets/{id}/)
	if caseName := firstNonEmptyWave2a(wave2cLawPlain(obj["case_name"], 320), wave2cLawPlain(obj["case_name_full"], 400)); caseName != "" {
		return wave2cLawFormatCourtListenerCase(obj, caseName, origURL)
	}
	// Single opinion (/api/rest/v4/opinions/{id}/)
	if obj["html_with_citations"] != nil || obj["plain_text"] != nil || obj["author_str"] != nil {
		return wave2cLawFormatCourtListenerOpinion(obj, origURL)
	}
	// Single person
	if fullP := firstNonEmptyWave2a(wave2cLawPlain(obj["name_full"], 200), strings.TrimSpace(wave2cLawPlain(obj["name_first"], 80)+" "+wave2cLawPlain(obj["name_last"], 80))); fullP != "" {
		return wave2cLawFormatCourtListenerPerson(obj, fullP, origURL)
	}
	return nil, false
}

func wave2cLawFormatCourtListenerCourt(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	id := wave2cLawPlain(obj["id"], 32)
	fullName := wave2cLawPlain(obj["full_name"], 240)
	shortName := wave2cLawPlain(obj["short_name"], 120)
	cit := wave2cLawPlain(obj["citation_string"], 64)
	jur := wave2cLawPlain(obj["jurisdiction"], 32)
	startDate := normalizeISODateWave2a(jsonScalarToString(obj["start_date"]))
	courtURL := wave2cLawAbsHTTPSURL(obj["url"], origURL)

	rec := map[string]any{
		"source":   "courtlistener",
		"fullName": fullName,
	}
	if id != "" {
		rec["id"] = id
	}
	if shortName != "" {
		rec["shortName"] = shortName
	}
	if cit != "" {
		rec["citationString"] = cit
	}
	if jur != "" {
		rec["jurisdiction"] = jur
	}
	if startDate != "" {
		rec["startDate"] = startDate
	}
	if courtURL != "" {
		rec["url"] = courtURL
	}
	var bullets []string
	if id != "" {
		bullets = append(bullets, "- **Court ID**: `"+id+"`")
	}
	if shortName != "" {
		bullets = append(bullets, "- **Short Name**: "+shortName)
	}
	if cit != "" {
		bullets = append(bullets, "- **Citation**: `"+cit+"`")
	}
	if jur != "" {
		bullets = append(bullets, "- **Jurisdiction**: "+jur)
	}
	if startDate != "" {
		bullets = append(bullets, "- **Start Date**: "+startDate)
	}
	if courtURL != "" {
		bullets = append(bullets, "- **Court Website**: "+courtURL)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(fullName)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	var links []string
	if courtURL != "" {
		links = append(links, courtURL)
	}
	return &DeclarativeFormattedDoc{
		Title:     fullName,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   []map[string]any{rec},
		Total:     wave2aIntPtr(1),
		Returned:  wave2aIntPtr(1),
		Truncated: wave2aBoolPtr(false),
	}, true
}

func wave2cLawFormatCourtListenerCase(obj map[string]any, caseName, origURL string) (*DeclarativeFormattedDoc, bool) {
	id := wave2cLawPlain(obj["id"], 40)
	docketNum := wave2cLawPlain(obj["docket_number"], 80)
	dateFiled := normalizeISODateWave2a(jsonScalarToString(obj["date_filed"]))
	judges := wave2cLawPlain(obj["judges"], 200)
	assigned := wave2cLawPlain(obj["assigned_to_str"], 200)
	cause := wave2cLawPlain(obj["cause"], 200)
	nature := wave2cLawPlain(obj["nature_of_suit"], 200)
	absURL := wave2cLawAbsHTTPSURL(obj["absolute_url"], "https://www.courtlistener.com/")
	if absURL == "" {
		absURL = wave2cLawAbsHTTPSURL(obj["resource_uri"], origURL)
	}

	var citations []string
	if rawCits, ok := obj["citations"].([]any); ok {
		for _, rc := range rawCits {
			if cm, okM := rc.(map[string]any); okM {
				vol := wave2cLawPlain(cm["volume"], 16)
				rep := wave2cLawPlain(cm["reporter"], 32)
				pg := wave2cLawPlain(cm["page"], 16)
				cStr := strings.TrimSpace(vol + " " + rep + " " + pg)
				if cStr != "" {
					citations = append(citations, cStr)
				}
			} else if cs := wave2cLawPlain(rc, 64); cs != "" {
				citations = append(citations, cs)
			}
			if len(citations) >= 6 {
				break
			}
		}
	}

	syllabusMD, _ := wave2aHTMLToMD(jsonScalarToString(obj["syllabus"]), "https://www.courtlistener.com/", nil)
	rec := map[string]any{
		"source":   "courtlistener",
		"caseName": caseName,
	}
	if id != "" {
		rec["id"] = id
	}
	if docketNum != "" {
		rec["docketNumber"] = docketNum
	}
	if dateFiled != "" {
		rec["dateFiled"] = dateFiled
	}
	if len(citations) > 0 {
		rec["citations"] = citations
	}
	if judges != "" {
		rec["judges"] = judges
	} else if assigned != "" {
		rec["assignedTo"] = assigned
	}
	if absURL != "" {
		rec["url"] = absURL
	}

	var bullets []string
	if id != "" {
		bullets = append(bullets, "- **ID**: `"+id+"`")
	}
	if docketNum != "" {
		bullets = append(bullets, "- **Docket Number**: `"+docketNum+"`")
	}
	if dateFiled != "" {
		bullets = append(bullets, "- **Date Filed**: "+dateFiled)
	}
	if len(citations) > 0 {
		bullets = append(bullets, "- **Citations**: "+strings.Join(citations, "; "))
	}
	if cnt, okC := wave2cLawNonNegInt(obj["citation_count"]); okC && cnt > 0 {
		bullets = append(bullets, fmt.Sprintf("- **Citation Count**: %d", cnt))
	}
	if judges != "" {
		bullets = append(bullets, "- **Judges**: "+judges)
	}
	if assigned != "" {
		bullets = append(bullets, "- **Assigned To**: "+assigned)
	}
	if cause != "" {
		bullets = append(bullets, "- **Cause**: "+cause)
	}
	if nature != "" {
		bullets = append(bullets, "- **Nature of Suit**: "+nature)
	}
	if absURL != "" {
		bullets = append(bullets, "- **CourtListener URL**: ["+escapeDeclMarkdownBrackets(caseName)+"]("+absURL+")")
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(caseName)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if syllabusMD != "" {
		blocks = append(blocks, "## Syllabus\n\n"+syllabusMD)
	}
	var links []string
	if absURL != "" {
		links = append(links, absURL)
	}
	return &DeclarativeFormattedDoc{
		Title:         caseName,
		Description:   wave2cLawPlain(syllabusMD, 280),
		Author:        firstNonEmptyWave2a(judges, assigned),
		PublishedTime: dateFiled,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2aIntPtr(1),
		Returned:      wave2aIntPtr(1),
		Truncated:     wave2aBoolPtr(false),
	}, true
}

func wave2cLawFormatCourtListenerOpinion(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	id := wave2cLawPlain(obj["id"], 40)
	author := wave2cLawPlain(obj["author_str"], 160)
	opType := wave2cLawPlain(obj["type"], 64)
	dateCreated := normalizeISODateWave2a(jsonScalarToString(obj["date_created"]))
	absURL := wave2cLawAbsHTTPSURL(obj["absolute_url"], "https://www.courtlistener.com/")
	bodyMD, bodyLinks := wave2aHTMLToMD(jsonScalarToString(obj["html_with_citations"]), "https://www.courtlistener.com/", nil)
	if bodyMD == "" {
		bodyMD = SanitizeSchemaPlainField(jsonScalarToString(obj["plain_text"]), 24000)
	}
	if bodyMD == "" && author == "" {
		return nil, false
	}
	title := "CourtListener Opinion"
	if id != "" {
		title += " #" + id
	}
	if author != "" {
		title += " (" + author + ")"
	}
	rec := map[string]any{
		"source": "courtlistener",
		"title":  title,
	}
	if id != "" {
		rec["id"] = id
	}
	if author != "" {
		rec["author"] = author
	}
	if opType != "" {
		rec["type"] = opType
	}
	if dateCreated != "" {
		rec["dateCreated"] = dateCreated
	}
	if absURL != "" {
		rec["url"] = absURL
	}
	var bullets []string
	if id != "" {
		bullets = append(bullets, "- **Opinion ID**: `"+id+"`")
	}
	if author != "" {
		bullets = append(bullets, "- **Author**: "+author)
	}
	if opType != "" {
		bullets = append(bullets, "- **Type**: "+opType)
	}
	if dateCreated != "" {
		bullets = append(bullets, "- **Date**: "+dateCreated)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if bodyMD != "" {
		blocks = append(blocks, "## Opinion Text\n\n"+bodyMD)
	}
	links := make([]string, 0, len(bodyLinks)+1)
	if absURL != "" {
		links = append(links, absURL)
	}
	for _, bl := range bodyLinks {
		if bl != "" {
			links = append(links, bl)
		}
		if len(links) >= 25 {
			break
		}
	}
	_ = origURL
	return &DeclarativeFormattedDoc{
		Title:         title,
		Author:        author,
		PublishedTime: dateCreated,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2aIntPtr(1),
		Returned:      wave2aIntPtr(1),
		Truncated:     wave2aBoolPtr(false),
	}, true
}

func wave2cLawFormatCourtListenerPerson(obj map[string]any, fullName, origURL string) (*DeclarativeFormattedDoc, bool) {
	id := wave2cLawPlain(obj["id"], 40)
	dob := normalizeISODateWave2a(jsonScalarToString(obj["date_dob"]))
	absURL := wave2cLawAbsHTTPSURL(obj["absolute_url"], "https://www.courtlistener.com/")
	if absURL == "" {
		absURL = wave2cLawAbsHTTPSURL(obj["resource_uri"], origURL)
	}
	rec := map[string]any{"source": "courtlistener", "name": fullName}
	if id != "" {
		rec["id"] = id
	}
	if dob != "" {
		rec["dateOfBirth"] = dob
	}
	if absURL != "" {
		rec["url"] = absURL
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(fullName)}
	var bullets []string
	if id != "" {
		bullets = append(bullets, "- **Person ID**: `"+id+"`")
	}
	if dob != "" {
		bullets = append(bullets, "- **Born**: "+dob)
	}
	if absURL != "" {
		bullets = append(bullets, "- **Profile**: "+absURL)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	var links []string
	if absURL != "" {
		links = append(links, absURL)
	}
	return &DeclarativeFormattedDoc{
		Title:     fullName,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   []map[string]any{rec},
		Total:     wave2aIntPtr(1),
		Returned:  wave2aIntPtr(1),
		Truncated: wave2aBoolPtr(false),
	}, true
}

func wave2cLawFormatCourtListenerList(root map[string]any, results []any, origURL string) (*DeclarativeFormattedDoc, bool) {
	total := len(results)
	if cnt, okC := wave2cLawNonNegInt(root["count"]); okC {
		total = cnt
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	truncated := false
	for _, rr := range results {
		rm, okM := rr.(map[string]any)
		if !okM || len(rm) == 0 {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		id := wave2cLawPlain(rm["id"], 48)
		name := firstNonEmptyWave2a(
			wave2cLawPlain(rm["case_name"], 240),
			wave2cLawPlain(rm["caseName"], 240),
			wave2cLawPlain(rm["full_name"], 240),
			wave2cLawPlain(rm["name_full"], 240),
			wave2cLawPlain(rm["short_name"], 120),
			id,
		)
		if name == "" {
			continue
		}
		courtOrDocket := firstNonEmptyWave2a(
			wave2cLawPlain(rm["docket_number"], 80),
			wave2cLawPlain(rm["docketNumber"], 80),
			wave2cLawPlain(rm["court"], 100),
			wave2cLawPlain(rm["citation_string"], 64),
		)
		dateVal := firstNonEmptyWave2a(
			normalizeISODateWave2a(jsonScalarToString(rm["date_filed"])),
			normalizeISODateWave2a(jsonScalarToString(rm["dateFiled"])),
			normalizeISODateWave2a(jsonScalarToString(rm["start_date"])),
		)
		itemURL := wave2cLawAbsHTTPSURL(rm["absolute_url"], "https://www.courtlistener.com/")
		if itemURL == "" {
			itemURL = wave2cLawAbsHTTPSURL(rm["url"], origURL)
		}
		rec := map[string]any{"source": "courtlistener", "title": name}
		if id != "" {
			rec["id"] = id
		}
		if courtOrDocket != "" {
			rec["docketOrCourt"] = courtOrDocket
		}
		if dateVal != "" {
			rec["date"] = dateVal
		}
		if itemURL != "" {
			rec["url"] = itemURL
			links = append(links, itemURL)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(name),
			wave2cLawSafeCell(courtOrDocket),
			wave2cLawSafeCell(dateVal),
			wave2cLawSafeCell(id),
		})
	}
	if len(recs) == 0 && len(results) > 0 {
		return nil, false
	}
	if total > len(recs) || wave2cLawPlain(root["next"], 300) != "" {
		truncated = true
	}
	title := "CourtListener Results"
	blocks := []string{
		"# " + title,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Records\n\n"+formatDeclarativeGFMTable([]string{"Name / Case", "Court / Docket", "Date", "ID"}, rows))
	} else {
		blocks = append(blocks, "No records found.")
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

// ── #67 ecfr JSON ───────────────────────────────────────────────────────────────────────────────

func wave2cLawFormatECFRJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cLawIsJSONErrorObject(obj) {
		return nil, false
	}
	if titles, okT := obj["titles"].([]any); okT {
		return wave2cLawFormatECFRTitles(titles)
	}
	if results, okR := obj["results"].([]any); okR {
		return wave2cLawFormatECFRSearch(obj, results, origURL)
	}
	if ancestors, okA := obj["ancestors"].([]any); okA {
		return wave2cLawFormatECFRAncestry(ancestors)
	}
	if versions, okV := obj["content_versions"].([]any); okV {
		return wave2cLawFormatECFRVersions(versions)
	}
	if agencies, okAg := obj["agencies"].([]any); okAg {
		return wave2cLawFormatECFRAgencies(agencies)
	}
	if obj["identifier"] != nil && (obj["children"] != nil || obj["label"] != nil) {
		return wave2cLawFormatECFRStructure(obj)
	}
	return nil, false
}

func wave2cLawFormatECFRTitles(titles []any) (*DeclarativeFormattedDoc, bool) {
	total := len(titles)
	var recs []map[string]any
	var rows [][]string
	truncated := false
	for _, rt := range titles {
		tm, okM := rt.(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		num := wave2cLawPlain(tm["number"], 16)
		name := wave2cLawPlain(tm["name"], 240)
		if num == "" && name == "" {
			continue
		}
		amended := normalizeISODateWave2a(jsonScalarToString(tm["latest_amended_on"]))
		upToDate := normalizeISODateWave2a(jsonScalarToString(tm["up_to_date_as_of"]))
		reserved, _ := tm["reserved"].(bool)
		rec := map[string]any{
			"source":   "ecfr",
			"number":   num,
			"name":     name,
			"reserved": reserved,
		}
		if amended != "" {
			rec["latestAmendedOn"] = amended
		}
		if upToDate != "" {
			rec["upToDateAsOf"] = upToDate
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(num),
			wave2cLawSafeCell(name),
			wave2cLawSafeCell(amended),
			wave2cLawSafeCell(upToDate),
		})
	}
	if len(recs) == 0 && len(titles) > 0 {
		return nil, false
	}
	title := "eCFR Titles Index"
	blocks := []string{
		"# " + title,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Titles\n\n"+formatDeclarativeGFMTable([]string{"Title", "Name", "Latest Amended", "Up To Date"}, rows))
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

func wave2cLawFormatECFRStructure(root map[string]any) (*DeclarativeFormattedDoc, bool) {
	topLabel := firstNonEmptyWave2a(
		wave2cLawPlain(root["label"], 240),
		wave2cLawPlain(root["label_level"], 120),
		wave2cLawPlain(root["identifier"], 64),
	)
	if topLabel == "" {
		return nil, false
	}
	topDesc := wave2cLawPlain(root["label_description"], 300)
	title := topLabel
	if topDesc != "" && !strings.Contains(strings.ToLower(topLabel), strings.ToLower(topDesc)) {
		title = topLabel + " — " + topDesc
	}

	var recs []map[string]any
	var rows [][]string
	totalSeen := 0
	var walk func(node map[string]any, depth int)
	walk = func(node map[string]any, depth int) {
		children, ok := node["children"].([]any)
		if !ok {
			return
		}
		for _, rc := range children {
			cm, okC := rc.(map[string]any)
			if !okC {
				continue
			}
			totalSeen++
			if len(recs) < wave2cLawMaxRecords {
				ident := wave2cLawPlain(cm["identifier"], 64)
				cType := wave2cLawPlain(cm["type"], 32)
				lbl := firstNonEmptyWave2a(wave2cLawPlain(cm["label"], 200), wave2cLawPlain(cm["label_level"], 120), ident)
				cDesc := wave2cLawPlain(cm["label_description"], 200)
				rec := map[string]any{
					"source":     "ecfr",
					"identifier": ident,
					"type":       cType,
					"label":      lbl,
				}
				if cDesc != "" {
					rec["description"] = cDesc
				}
				recs = append(recs, rec)
				rows = append(rows, []string{
					wave2cLawSafeCell(cType),
					wave2cLawSafeCell(ident),
					wave2cLawSafeCell(firstNonEmptyWave2a(cDesc, lbl)),
				})
			}
			if depth < 2 {
				walk(cm, depth+1)
			}
		}
	}
	walk(root, 0)

	if len(recs) == 0 {
		recs = append(recs, map[string]any{
			"source":     "ecfr",
			"identifier": wave2cLawPlain(root["identifier"], 64),
			"type":       wave2cLawPlain(root["type"], 32),
			"label":      topLabel,
		})
		totalSeen = 1
	}
	truncated := totalSeen > len(recs)
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalSeen),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Structure\n\n"+formatDeclarativeGFMTable([]string{"Type", "Identifier", "Heading"}, rows))
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2aIntPtr(totalSeen),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

func wave2cLawFormatECFRAncestry(ancestors []any) (*DeclarativeFormattedDoc, bool) {
	if len(ancestors) == 0 {
		return nil, false
	}
	total := len(ancestors)
	var recs []map[string]any
	var rows [][]string
	truncated := false
	for _, ra := range ancestors {
		am, okM := ra.(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		ident := wave2cLawPlain(am["identifier"], 64)
		typ := wave2cLawPlain(am["type"], 32)
		lbl := firstNonEmptyWave2a(wave2cLawPlain(am["label"], 200), ident)
		desc := wave2cLawPlain(am["label_description"], 200)
		rec := map[string]any{
			"source":     "ecfr",
			"type":       typ,
			"identifier": ident,
			"label":      lbl,
		}
		if desc != "" {
			rec["description"] = desc
		}
		recs = append(recs, rec)
		headingCell := lbl
		if desc != "" && !strings.EqualFold(lbl, desc) {
			if headingCell != "" {
				headingCell += " — " + desc
			} else {
				headingCell = desc
			}
		}
		rows = append(rows, []string{
			wave2cLawSafeCell(typ),
			wave2cLawSafeCell(ident),
			wave2cLawSafeCell(headingCell),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := "eCFR Ancestry: " + wave2cLawPlain(recs[len(recs)-1]["label"], 160)
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		"## Hierarchy\n\n" + formatDeclarativeGFMTable([]string{"Type", "Identifier", "Heading"}, rows),
	}
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}, true
}

func wave2cLawFormatECFRVersions(versions []any) (*DeclarativeFormattedDoc, bool) {
	total := len(versions)
	var recs []map[string]any
	var rows [][]string
	truncated := false
	for _, rv := range versions {
		vm, okM := rv.(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		ident := wave2cLawPlain(vm["identifier"], 64)
		name := wave2cLawPlain(vm["name"], 240)
		if ident == "" && name == "" {
			continue
		}
		dateVal := firstNonEmptyWave2a(
			normalizeISODateWave2a(jsonScalarToString(vm["date"])),
			normalizeISODateWave2a(jsonScalarToString(vm["amendment_date"])),
			normalizeISODateWave2a(jsonScalarToString(vm["issue_date"])),
		)
		part := wave2cLawPlain(vm["part"], 32)
		sec := wave2cLawPlain(vm["section"], 32)
		rec := map[string]any{
			"source":     "ecfr",
			"identifier": ident,
			"name":       name,
		}
		if dateVal != "" {
			rec["date"] = dateVal
		}
		if part != "" {
			rec["part"] = part
		}
		if sec != "" {
			rec["section"] = sec
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(dateVal),
			wave2cLawSafeCell(ident),
			wave2cLawSafeCell(name),
		})
	}
	if len(recs) == 0 && len(versions) > 0 {
		return nil, false
	}
	title := "eCFR Content Versions"
	blocks := []string{
		"# " + title,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Versions\n\n"+formatDeclarativeGFMTable([]string{"Date", "Identifier", "Section"}, rows))
	} else {
		blocks = append(blocks, "No versions recorded.")
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

func wave2cLawFormatECFRSearch(root map[string]any, results []any, origURL string) (*DeclarativeFormattedDoc, bool) {
	total := len(results)
	var queryDesc string
	if meta, okM := root["meta"].(map[string]any); okM {
		if tc, okC := wave2cLawNonNegInt(meta["total_count"]); okC {
			total = tc
		}
		queryDesc = wave2cLawPlain(meta["description"], 200)
	}
	var recs []map[string]any
	var rows [][]string
	truncated := false
	for _, rr := range results {
		rm, okM := rr.(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		startsOn := normalizeISODateWave2a(jsonScalarToString(rm["starts_on"]))
		typ := wave2cLawPlain(rm["type"], 32)
		hier, _ := rm["hierarchy"].(map[string]any)
		headings, _ := rm["headings"].(map[string]any)
		cfrTitle := wave2cLawPlain(hier["title"], 16)
		part := wave2cLawPlain(hier["part"], 24)
		section := wave2cLawPlain(hier["section"], 32)
		heading := firstNonEmptyWave2a(
			wave2cLawPlain(headings["section"], 240),
			wave2cLawPlain(headings["part"], 240),
			wave2cLawPlain(headings["title"], 240),
		)
		excerptRaw := jsonScalarToString(rm["full_text_excerpt"])
		excerptMD, _ := wave2aHTMLToMD(excerptRaw, origURL, nil)
		excerpt := SanitizeSchemaPlainField(excerptMD, 300)
		cite := strings.TrimSpace(cfrTitle + " CFR")
		if section != "" {
			cite = strings.TrimSpace(cfrTitle + " CFR " + section)
		} else if part != "" {
			cite = strings.TrimSpace(cfrTitle + " CFR Part " + part)
		}
		if heading == "" && cite == "CFR" && excerpt == "" {
			continue
		}
		rec := map[string]any{
			"source":   "ecfr",
			"citation": cite,
			"type":     typ,
		}
		if heading != "" {
			rec["heading"] = heading
		}
		if startsOn != "" {
			rec["startsOn"] = startsOn
		}
		if excerpt != "" {
			rec["excerpt"] = excerpt
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(cite),
			wave2cLawSafeCell(heading),
			wave2cLawSafeCell(startsOn),
			wave2cLawSafeCell(excerpt),
		})
	}
	if len(recs) == 0 && len(results) > 0 {
		return nil, false
	}
	if total > len(recs) {
		truncated = true
	}
	title := "eCFR Search Results"
	if queryDesc != "" {
		title = "eCFR Search: " + queryDesc
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Results\n\n"+formatDeclarativeGFMTable([]string{"Citation", "Heading", "Effective", "Excerpt"}, rows))
	} else {
		blocks = append(blocks, "No eCFR results found.")
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

func wave2cLawFormatECFRAgencies(agencies []any) (*DeclarativeFormattedDoc, bool) {
	total := len(agencies)
	var recs []map[string]any
	var rows [][]string
	truncated := false
	for _, ra := range agencies {
		am, okM := ra.(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		name := wave2cLawPlain(am["name"], 200)
		shortName := wave2cLawPlain(am["short_name"], 64)
		slug := wave2cLawPlain(am["slug"], 120)
		if name == "" && slug == "" {
			continue
		}
		rec := map[string]any{"source": "ecfr", "name": name}
		if shortName != "" {
			rec["shortName"] = shortName
		}
		if slug != "" {
			rec["slug"] = slug
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(name),
			wave2cLawSafeCell(shortName),
			wave2cLawSafeCell(slug),
		})
	}
	if len(recs) == 0 && len(agencies) > 0 {
		return nil, false
	}
	title := "eCFR Federal Agencies"
	blocks := []string{
		"# " + title,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Agencies\n\n"+formatDeclarativeGFMTable([]string{"Agency", "Short Name", "Slug"}, rows))
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

// ── #68 state-legislatures JSON (Open States v3 & LegiScan) ─────────────────────────────────────

func wave2cLawFormatStateLegislaturesJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cLawIsJSONErrorObject(obj) {
		return nil, false
	}
	// LegiScan getBill
	if billObj, okB := obj["bill"].(map[string]any); okB && len(billObj) > 0 {
		return wave2cLawFormatLegiScanBill(billObj, origURL)
	}
	// LegiScan getMasterList
	if mlObj, okML := obj["masterlist"].(map[string]any); okML && len(mlObj) > 0 {
		return wave2cLawFormatLegiScanMasterList(mlObj, origURL)
	}
	// LegiScan getSearch
	if srObj, okSR := obj["searchresult"].(map[string]any); okSR && len(srObj) > 0 {
		return wave2cLawFormatLegiScanSearch(srObj, origURL)
	}
	// Open States v3 paginated list
	if results, okR := obj["results"].([]any); okR {
		return wave2cLawFormatOpenStatesList(obj, results, origURL)
	}
	// Open States v3 single bill
	if ident := wave2cLawPlain(obj["identifier"], 64); ident != "" && (obj["jurisdiction"] != nil || obj["session"] != nil || obj["openstates_url"] != nil) {
		return wave2cLawFormatOpenStatesBill(obj, ident, origURL)
	}
	// Open States v3 single jurisdiction
	if name := wave2cLawPlain(obj["name"], 160); name != "" && obj["legislative_sessions"] != nil {
		return wave2cLawFormatOpenStatesJurisdiction(obj, name, origURL)
	}
	return nil, false
}

func wave2cLawFormatLegiScanBill(bill map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	bID := wave2cLawPlain(bill["bill_id"], 32)
	bNum := wave2cLawPlain(bill["bill_number"], 48)
	title := firstNonEmptyWave2a(wave2cLawPlain(bill["title"], 360), bNum, bID)
	if title == "" {
		return nil, false
	}
	state := wave2cLawPlain(bill["state"], 16)
	desc := wave2cLawPlain(bill["description"], 1000)
	statusDate := normalizeISODateWave2a(jsonScalarToString(bill["status_date"]))
	billURL := wave2cLawAbsHTTPSURL(bill["url"], origURL)
	stateLink := wave2cLawAbsHTTPSURL(bill["state_link"], origURL)

	var sessTitle string
	if sess, okS := bill["session"].(map[string]any); okS {
		sessTitle = firstNonEmptyWave2a(wave2cLawPlain(sess["session_title"], 120), wave2cLawPlain(sess["session_name"], 120))
	}
	var sponsors []string
	if rawSp, okSp := bill["sponsors"].([]any); okSp {
		for _, rs := range rawSp {
			if sm, okM := rs.(map[string]any); okM {
				if nm := wave2cLawPlain(sm["name"], 100); nm != "" {
					sponsors = append(sponsors, nm)
				}
			}
			if len(sponsors) >= 8 {
				break
			}
		}
	}

	rec := map[string]any{
		"source": "legiscan",
		"title":  title,
	}
	if bID != "" {
		rec["billId"] = bID
	}
	if bNum != "" {
		rec["billNumber"] = bNum
	}
	if state != "" {
		rec["state"] = state
	}
	if sessTitle != "" {
		rec["session"] = sessTitle
	}
	if statusDate != "" {
		rec["statusDate"] = statusDate
	}
	if len(sponsors) > 0 {
		rec["sponsors"] = sponsors
	}
	if billURL != "" {
		rec["url"] = billURL
	} else if stateLink != "" {
		rec["url"] = stateLink
	}

	var bullets []string
	if bNum != "" {
		bullets = append(bullets, "- **Bill Number**: `"+bNum+"`")
	}
	if state != "" {
		bullets = append(bullets, "- **State**: "+state)
	}
	if sessTitle != "" {
		bullets = append(bullets, "- **Session**: "+sessTitle)
	}
	if statusDate != "" {
		bullets = append(bullets, "- **Status Date**: "+statusDate)
	}
	if len(sponsors) > 0 {
		bullets = append(bullets, "- **Sponsors**: "+strings.Join(sponsors, "; "))
	}
	if billURL != "" {
		bullets = append(bullets, "- **LegiScan URL**: "+billURL)
	}
	if stateLink != "" {
		bullets = append(bullets, "- **State Link**: "+stateLink)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" && desc != title {
		blocks = append(blocks, desc)
	}
	var links []string
	if billURL != "" {
		links = append(links, billURL)
	}
	if stateLink != "" && stateLink != billURL {
		links = append(links, stateLink)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   wave2cLawPlain(desc, 280),
		PublishedTime: statusDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2aIntPtr(1),
		Returned:      wave2aIntPtr(1),
		Truncated:     wave2aBoolPtr(false),
	}, true
}

func wave2cLawFormatLegiScanMasterList(ml map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var sessName string
	if sess, okS := ml["session"].(map[string]any); okS {
		sessName = firstNonEmptyWave2a(wave2cLawPlain(sess["session_title"], 120), wave2cLawPlain(sess["session_name"], 120))
	}
	var keys []string
	for k := range ml {
		if k == "session" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		ni, errI := strconv.Atoi(keys[i])
		nj, errJ := strconv.Atoi(keys[j])
		if errI == nil && errJ == nil {
			return ni < nj
		}
		return keys[i] < keys[j]
	})
	total := len(keys)
	var recs []map[string]any
	var rows [][]string
	var links []string
	truncated := false
	for _, k := range keys {
		bm, okM := ml[k].(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		num := wave2cLawPlain(bm["number"], 40)
		title := firstNonEmptyWave2a(wave2cLawPlain(bm["title"], 240), num)
		if title == "" {
			continue
		}
		lastAct := wave2cLawPlain(bm["last_action"], 180)
		lastDate := normalizeISODateWave2a(jsonScalarToString(bm["last_action_date"]))
		bURL := wave2cLawAbsHTTPSURL(bm["url"], origURL)
		rec := map[string]any{"source": "legiscan", "number": num, "title": title}
		if lastDate != "" {
			rec["lastActionDate"] = lastDate
		}
		if bURL != "" {
			rec["url"] = bURL
			links = append(links, bURL)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(num),
			wave2cLawSafeCell(title),
			wave2cLawSafeCell(lastAct),
			wave2cLawSafeCell(lastDate),
		})
	}
	if len(recs) == 0 && total > 0 {
		return nil, false
	}
	docTitle := "LegiScan Master List"
	if sessName != "" {
		docTitle += ": " + sessName
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(docTitle),
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Bills\n\n"+formatDeclarativeGFMTable([]string{"Bill", "Title", "Last Action", "Date"}, rows))
	}
	out := &DeclarativeFormattedDoc{
		Title:     docTitle,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

func wave2cLawFormatLegiScanSearch(sr map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	total := 0
	if sum, okS := sr["summary"].(map[string]any); okS {
		if cnt, okC := wave2cLawNonNegInt(sum["count"]); okC {
			total = cnt
		}
	}
	var keys []string
	for k := range sr {
		if k == "summary" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		ni, errI := strconv.Atoi(keys[i])
		nj, errJ := strconv.Atoi(keys[j])
		if errI == nil && errJ == nil {
			return ni < nj
		}
		return keys[i] < keys[j]
	})
	if total == 0 {
		total = len(keys)
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	truncated := false
	for _, k := range keys {
		bm, okM := sr[k].(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		num := wave2cLawPlain(bm["bill_number"], 40)
		state := wave2cLawPlain(bm["state"], 16)
		title := firstNonEmptyWave2a(wave2cLawPlain(bm["title"], 240), num)
		if title == "" {
			continue
		}
		lastDate := normalizeISODateWave2a(jsonScalarToString(bm["last_action_date"]))
		bURL := wave2cLawAbsHTTPSURL(bm["url"], origURL)
		rec := map[string]any{"source": "legiscan", "billNumber": num, "state": state, "title": title}
		if bURL != "" {
			rec["url"] = bURL
			links = append(links, bURL)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(state),
			wave2cLawSafeCell(num),
			wave2cLawSafeCell(title),
			wave2cLawSafeCell(lastDate),
		})
	}
	if total > len(recs) {
		truncated = true
	}
	docTitle := "LegiScan Bill Search Results"
	blocks := []string{
		"# " + docTitle,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Results\n\n"+formatDeclarativeGFMTable([]string{"State", "Bill", "Title", "Last Action Date"}, rows))
	} else {
		blocks = append(blocks, "No bills found.")
	}
	return &DeclarativeFormattedDoc{
		Title:     docTitle,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}, true
}

func wave2cLawFormatOpenStatesBill(obj map[string]any, ident, origURL string) (*DeclarativeFormattedDoc, bool) {
	title := firstNonEmptyWave2a(wave2cLawPlain(obj["title"], 360), ident)
	sess := wave2cLawPlain(obj["session"], 64)
	var jurName string
	if jm, okJ := obj["jurisdiction"].(map[string]any); okJ {
		jurName = wave2cLawPlain(jm["name"], 80)
	}
	createdAt := normalizeISODateWave2a(jsonScalarToString(obj["created_at"]))
	updatedAt := normalizeISODateWave2a(jsonScalarToString(obj["updated_at"]))
	osURL := wave2cLawAbsHTTPSURL(obj["openstates_url"], origURL)

	var subjects []string
	if rawSub, okS := obj["subject"].([]any); okS {
		for _, rs := range rawSub {
			if s := wave2cLawPlain(rs, 64); s != "" {
				subjects = append(subjects, s)
			}
			if len(subjects) >= 8 {
				break
			}
		}
	}
	var sponsors []string
	if rawSp, okSp := obj["sponsorships"].([]any); okSp {
		for _, rs := range rawSp {
			if sm, okM := rs.(map[string]any); okM {
				if nm := wave2cLawPlain(sm["name"], 100); nm != "" {
					sponsors = append(sponsors, nm)
				}
			}
			if len(sponsors) >= 8 {
				break
			}
		}
	}
	var latestAction string
	if rawAct, okA := obj["actions"].([]any); okA && len(rawAct) > 0 {
		if am, okM := rawAct[len(rawAct)-1].(map[string]any); okM {
			latestAction = wave2cLawPlain(am["description"], 300)
		}
	}

	rec := map[string]any{
		"source":     "openstates",
		"identifier": ident,
		"title":      title,
	}
	if jurName != "" {
		rec["jurisdiction"] = jurName
	}
	if sess != "" {
		rec["session"] = sess
	}
	if updatedAt != "" {
		rec["updatedAt"] = updatedAt
	}
	if len(subjects) > 0 {
		rec["subjects"] = subjects
	}
	if len(sponsors) > 0 {
		rec["sponsors"] = sponsors
	}
	if osURL != "" {
		rec["url"] = osURL
	}

	var bullets []string
	bullets = append(bullets, "- **Identifier**: `"+ident+"`")
	if jurName != "" {
		bullets = append(bullets, "- **Jurisdiction**: "+jurName)
	}
	if sess != "" {
		bullets = append(bullets, "- **Session**: "+sess)
	}
	if createdAt != "" {
		bullets = append(bullets, "- **Created**: "+createdAt)
	}
	if updatedAt != "" {
		bullets = append(bullets, "- **Updated**: "+updatedAt)
	}
	if len(subjects) > 0 {
		bullets = append(bullets, "- **Subjects**: "+strings.Join(subjects, ", "))
	}
	if len(sponsors) > 0 {
		bullets = append(bullets, "- **Sponsors**: "+strings.Join(sponsors, "; "))
	}
	if latestAction != "" {
		bullets = append(bullets, "- **Latest Action**: "+latestAction)
	}
	if osURL != "" {
		bullets = append(bullets, "- **Open States URL**: "+osURL)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	var links []string
	if osURL != "" {
		links = append(links, osURL)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   wave2cLawPlain(latestAction, 280),
		PublishedTime: firstNonEmptyWave2a(createdAt, updatedAt),
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2aIntPtr(1),
		Returned:      wave2aIntPtr(1),
		Truncated:     wave2aBoolPtr(false),
	}, true
}

func wave2cLawFormatOpenStatesJurisdiction(obj map[string]any, name, _ string) (*DeclarativeFormattedDoc, bool) {
	id := wave2cLawPlain(obj["id"], 160)
	cls := wave2cLawPlain(obj["classification"], 48)
	var rows [][]string
	if rawSess, okS := obj["legislative_sessions"].([]any); okS {
		for _, rs := range rawSess {
			sm, okM := rs.(map[string]any)
			if !okM {
				continue
			}
			if len(rows) >= wave2cLawMaxRecords {
				break
			}
			rows = append(rows, []string{
				wave2cLawSafeCell(wave2cLawPlain(sm["identifier"], 48)),
				wave2cLawSafeCell(wave2cLawPlain(sm["name"], 120)),
				wave2cLawSafeCell(normalizeISODateWave2a(jsonScalarToString(sm["start_date"]))),
				wave2cLawSafeCell(normalizeISODateWave2a(jsonScalarToString(sm["end_date"]))),
			})
		}
	}
	rec := map[string]any{"source": "openstates", "name": name}
	if id != "" {
		rec["id"] = id
	}
	if cls != "" {
		rec["classification"] = cls
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(name)}
	if len(rows) > 0 {
		blocks = append(blocks, "## Legislative Sessions\n\n"+formatDeclarativeGFMTable([]string{"Session", "Name", "Start", "End"}, rows))
	}
	return &DeclarativeFormattedDoc{
		Title:     name,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   []map[string]any{rec},
		Total:     wave2aIntPtr(1),
		Returned:  wave2aIntPtr(1),
		Truncated: wave2aBoolPtr(false),
	}, true
}

func wave2cLawFormatOpenStatesList(root map[string]any, results []any, origURL string) (*DeclarativeFormattedDoc, bool) {
	total := len(results)
	if pg, okP := root["pagination"].(map[string]any); okP {
		if ti, okT := wave2cLawNonNegInt(pg["total_items"]); okT {
			total = ti
		}
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	truncated := false
	for _, rr := range results {
		rm, okM := rr.(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		ident := wave2cLawPlain(rm["identifier"], 64)
		title := firstNonEmptyWave2a(wave2cLawPlain(rm["title"], 240), wave2cLawPlain(rm["name"], 200), ident)
		if title == "" {
			continue
		}
		var jur string
		if jm, okJ := rm["jurisdiction"].(map[string]any); okJ {
			jur = wave2cLawPlain(jm["name"], 64)
		}
		sess := wave2cLawPlain(rm["session"], 48)
		updated := normalizeISODateWave2a(jsonScalarToString(rm["updated_at"]))
		u := wave2cLawAbsHTTPSURL(rm["openstates_url"], origURL)
		rec := map[string]any{"source": "openstates", "title": title}
		if ident != "" {
			rec["identifier"] = ident
		}
		if jur != "" {
			rec["jurisdiction"] = jur
		}
		if sess != "" {
			rec["session"] = sess
		}
		if u != "" {
			rec["url"] = u
			links = append(links, u)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(jur),
			wave2cLawSafeCell(firstNonEmptyWave2a(ident, sess)),
			wave2cLawSafeCell(title),
			wave2cLawSafeCell(updated),
		})
	}
	if len(recs) == 0 && len(results) > 0 {
		return nil, false
	}
	if total > len(recs) {
		truncated = true
	}
	title := "Open States Legislative Records"
	blocks := []string{
		"# " + title,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Records\n\n"+formatDeclarativeGFMTable([]string{"Jurisdiction", "Identifier", "Title", "Updated"}, rows))
	} else {
		blocks = append(blocks, "No records found.")
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

// ── #69 municode JSON ───────────────────────────────────────────────────────────────────────────

func wave2cLawFormatMunicodeJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if arr, okA := parsed.([]any); okA {
		return wave2cLawFormatMunicodeArray(arr, origURL)
	}
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cLawIsJSONErrorObject(obj) || len(obj) == 0 {
		return nil, false
	}
	if arr, okA := obj["Clients"].([]any); okA {
		return wave2cLawFormatMunicodeArray(arr, origURL)
	}
	if arr, okA := obj["Docs"].([]any); okA && obj["Title"] == nil && obj["Content"] == nil {
		return wave2cLawFormatMunicodeArray(arr, origURL)
	}
	// Single Client object
	if cName := firstNonEmptyWave2a(wave2cLawPlain(obj["ClientName"], 200), wave2cLawPlain(obj["name"], 200)); cName != "" && (obj["ClientID"] != nil || obj["clientId"] != nil || obj["UrlSlug"] != nil || obj["urlSlug"] != nil) {
		cID := firstNonEmptyWave2a(wave2cLawPlain(obj["ClientID"], 32), wave2cLawPlain(obj["clientId"], 32))
		stCode := wave2cLawPlain(obj["stateCode"], 16)
		if stObj, okS := obj["State"].(map[string]any); okS && stCode == "" {
			stCode = wave2cLawPlain(stObj["StateAbbreviation"], 16)
		}
		slug := firstNonEmptyWave2a(wave2cLawPlain(obj["UrlSlug"], 120), wave2cLawPlain(obj["urlSlug"], 120))
		rec := map[string]any{"source": "municode", "name": cName}
		if cID != "" {
			rec["clientId"] = cID
		}
		if stCode != "" {
			rec["state"] = stCode
		}
		if slug != "" {
			rec["slug"] = slug
		}
		var bullets []string
		if cID != "" {
			bullets = append(bullets, "- **Client ID**: `"+cID+"`")
		}
		if stCode != "" {
			bullets = append(bullets, "- **State**: "+stCode)
		}
		if slug != "" {
			bullets = append(bullets, "- **Slug**: `"+slug+"`")
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(cName)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		return &DeclarativeFormattedDoc{
			Title:     cName,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   []map[string]any{rec},
			Total:     wave2aIntPtr(1),
			Returned:  wave2aIntPtr(1),
			Truncated: wave2aBoolPtr(false),
		}, true
	}

	// CodesContent node
	nodeID := firstNonEmptyWave2a(wave2cLawPlain(obj["NodeId"], 80), wave2cLawPlain(obj["nodeId"], 80), wave2cLawPlain(obj["Id"], 80))
	title := firstNonEmptyWave2a(
		wave2cLawPlain(obj["Title"], 260),
		wave2cLawPlain(obj["title"], 260),
		wave2cLawPlain(obj["Name"], 260),
		wave2cLawPlain(obj["name"], 260),
		nodeID,
	)
	rawContent := firstNonEmptyWave2a(jsonScalarToString(obj["Content"]), jsonScalarToString(obj["content"]))
	contentMD, contentLinks := wave2aHTMLToMD(rawContent, origURL, nil)
	ordNum := firstNonEmptyWave2a(wave2cLawPlain(obj["OrdinanceNumber"], 80), wave2cLawPlain(obj["ordinanceNumber"], 80))

	var childDocs []any
	if d, okD := obj["Docs"].([]any); okD {
		childDocs = d
	} else if c, okC := obj["Children"].([]any); okC {
		childDocs = c
	} else if c, okC := obj["children"].([]any); okC {
		childDocs = c
	}
	if title == "" && contentMD == "" && len(childDocs) == 0 {
		return nil, false
	}
	if title == "" {
		title = "Municode Ordinance Content"
	}
	rec := map[string]any{"source": "municode", "title": title}
	if nodeID != "" {
		rec["nodeId"] = nodeID
	}
	if ordNum != "" {
		rec["ordinanceNumber"] = ordNum
	}
	recs := []map[string]any{rec}
	var childRows [][]string
	for _, rc := range childDocs {
		cm, okM := rc.(map[string]any)
		if !okM {
			continue
		}
		cTitle := firstNonEmptyWave2a(wave2cLawPlain(cm["Title"], 200), wave2cLawPlain(cm["title"], 200), wave2cLawPlain(cm["Name"], 200))
		cNode := firstNonEmptyWave2a(wave2cLawPlain(cm["NodeId"], 80), wave2cLawPlain(cm["nodeId"], 80), wave2cLawPlain(cm["Id"], 80))
		if cTitle == "" && cNode == "" {
			continue
		}
		if len(recs) < wave2cLawMaxRecords {
			recs = append(recs, map[string]any{"source": "municode", "nodeId": cNode, "title": firstNonEmptyWave2a(cTitle, cNode)})
		}
		if len(childRows) < wave2cLawMaxRecords {
			childRows = append(childRows, []string{wave2cLawSafeCell(cNode), wave2cLawSafeCell(cTitle)})
		}
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	var bullets []string
	if nodeID != "" {
		bullets = append(bullets, "- **Node ID**: `"+nodeID+"`")
	}
	if ordNum != "" {
		bullets = append(bullets, "- **Ordinance**: `"+ordNum+"`")
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if contentMD != "" {
		blocks = append(blocks, contentMD)
	}
	if len(childRows) > 0 {
		blocks = append(blocks, "## Sections\n\n"+formatDeclarativeGFMTable([]string{"Node ID", "Title"}, childRows))
	}
	total := len(childDocs) + 1
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     contentLinks,
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(total > len(recs)),
	}, true
}

func wave2cLawFormatMunicodeArray(arr []any, _ string) (*DeclarativeFormattedDoc, bool) {
	if len(arr) == 0 {
		return nil, false
	}
	total := len(arr)
	var recs []map[string]any
	var rows [][]string
	truncated := false
	for _, item := range arr {
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		id := firstNonEmptyWave2a(
			wave2cLawPlain(m["StateID"], 32),
			wave2cLawPlain(m["ClientID"], 32),
			wave2cLawPlain(m["clientId"], 32),
			wave2cLawPlain(m["NodeId"], 64),
			wave2cLawPlain(m["nodeId"], 64),
		)
		name := firstNonEmptyWave2a(
			wave2cLawPlain(m["StateName"], 160),
			wave2cLawPlain(m["ClientName"], 200),
			wave2cLawPlain(m["name"], 200),
			wave2cLawPlain(m["Title"], 200),
			wave2cLawPlain(m["title"], 200),
		)
		abbr := firstNonEmptyWave2a(
			wave2cLawPlain(m["StateAbbreviation"], 16),
			wave2cLawPlain(m["stateCode"], 16),
			wave2cLawPlain(m["UrlSlug"], 120),
			wave2cLawPlain(m["urlSlug"], 120),
		)
		if name == "" && id == "" {
			continue
		}
		rec := map[string]any{"source": "municode", "name": firstNonEmptyWave2a(name, id)}
		if id != "" {
			rec["id"] = id
		}
		if abbr != "" {
			rec["code"] = abbr
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(id),
			wave2cLawSafeCell(name),
			wave2cLawSafeCell(abbr),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := "Municode Directory"
	blocks := []string{
		"# " + title,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
		"## Entries\n\n" + formatDeclarativeGFMTable([]string{"ID", "Name", "Code / Slug"}, rows),
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

// ── #65 supremecourt-gov HTML ───────────────────────────────────────────────────────────────────

func wave2cLawRunSupremecourtHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if wave2cLawHasNegativeHTMLShell(ctx.rawHTML, ctx.baseURL) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, wave2cLawMaxHTMLBytes)

	// 1. Docket page: meta[name="CaseNumber"] / table#docketinfo / #proceedings
	if doc.First("table#docketinfo") != nil || doc.First("#proceedings") != nil || extractMetaContentDeclHTML(ctx.rawHTML, "CaseNumber") != "" {
		return wave2cLawExtractSupremecourtDocket(ctx, doc, extractorID)
	}

	// 2. Slip opinions table: table.table.table-bordered
	if tbl := doc.First("table.table-bordered"); tbl != nil {
		return wave2cLawExtractSupremecourtOpinionsTable(ctx, doc, tbl, extractorID)
	}

	// 3. Orders list: .card-body .column2
	if col2 := doc.First(".card-body .column2"); col2 != nil {
		return wave2cLawExtractSupremecourtOrders(ctx, doc, col2, extractorID)
	}

	return nil
}

func wave2cLawExtractSupremecourtDocket(ctx *htmlExtractContextDeclHTML, doc *HTMLDoc, extractorID string) *DeclarativePostFetchResult {
	caseNum := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "CaseNumber"), 64)
	term := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "Term"), 32)
	caseType := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "CaseType"), 64)
	petitioner := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "Petitioner"), 200)
	respondent := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "Respondent"), 200)
	docketed := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "Docketed"), 64)

	title := ""
	if petitioner != "" && respondent != "" {
		title = petitioner + " v. " + respondent
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text(".title"), 240)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("h1"), 240)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 240)
	}
	if title == "" || wave2cLawIsNegativeTitle(title) {
		return nil
	}

	var bullets []string
	if caseNum != "" {
		bullets = append(bullets, "- **Docket Number**: `"+caseNum+"`")
	}
	if term != "" {
		bullets = append(bullets, "- **Term**: "+term)
	}
	if caseType != "" {
		bullets = append(bullets, "- **Case Type**: "+caseType)
	}
	if docketed != "" {
		bullets = append(bullets, "- **Docketed**: "+docketed)
	}
	if petitioner != "" {
		bullets = append(bullets, "- **Petitioner**: "+petitioner)
	}
	if respondent != "" {
		bullets = append(bullets, "- **Respondent**: "+respondent)
	}

	for _, tr := range doc.TableRows("table#docketinfo") {
		if len(tr) >= 2 && tr[0] != "" && tr[1] != "" {
			k := SanitizeSchemaPlainField(strings.TrimSuffix(tr[0], ":"), 80)
			v := SanitizeSchemaPlainField(tr[1], 300)
			if k != "" && v != "" {
				bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+v)
			}
		}
		if len(bullets) >= 20 {
			break
		}
	}

	var recs []map[string]any
	var procRows [][]string
	var links []string
	seenLink := make(map[string]bool)
	procTables := doc.Select("#proceedings table.ProceedingItem", 120)
	totalProcs := len(procTables)
	for _, pt := range procTables {
		pDate := SanitizeSchemaPlainField(pt.Text(".ProceedingDate"), 40)
		rows := pt.TableRows()
		var pText string
		for _, r := range rows {
			if len(r) >= 2 {
				pText = SanitizeSchemaPlainField(r[1], 400)
				break
			}
		}
		if pText == "" {
			pText = SanitizeSchemaPlainField(pt.Text(), 400)
		}
		var docURL string
		for _, a := range pt.Select("a.documentanchor", 4) {
			if u := wave2cLawAbsHTTPSURL(a.AttrOrEmpty("href"), ctx.baseURL); u != "" {
				if docURL == "" {
					docURL = u
				}
				if !seenLink[u] && len(links) < 25 {
					seenLink[u] = true
					links = append(links, u)
				}
			}
		}
		if len(recs) < wave2cLawMaxRecords {
			rec := map[string]any{
				"source":     "supremecourt-gov",
				"caseNumber": caseNum,
				"date":       pDate,
				"proceeding": pText,
			}
			if docURL != "" {
				rec["url"] = docURL
			}
			recs = append(recs, rec)
			procRows = append(procRows, []string{
				wave2cLawSafeCell(pDate),
				wave2cLawSafeCell(pText),
			})
		}
	}

	if len(bullets) == 0 && len(procRows) == 0 {
		return nil
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{
			"source":     "supremecourt-gov",
			"caseNumber": caseNum,
			"title":      title,
			"url":        ctx.baseURL,
		})
		totalProcs = 1
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(procRows) > 0 {
		blocks = append(blocks, "## Proceedings\n\n"+formatDeclarativeGFMTable([]string{"Date", "Proceeding"}, procRows))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2aIntPtr(totalProcs),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(totalProcs > len(recs)),
	}
}

func wave2cLawExtractSupremecourtOpinionsTable(ctx *htmlExtractContextDeclHTML, doc *HTMLDoc, tbl *HTMLNode, extractorID string) *DeclarativePostFetchResult {
	title := firstNonEmptyWave2a(
		SanitizeSchemaPlainField(doc.Text("#pagetitle h3"), 200),
		SanitizeSchemaPlainField(doc.Text("h1"), 200),
		SanitizeSchemaPlainField(doc.Text("title"), 200),
	)
	if title == "" || wave2cLawIsNegativeTitle(title) {
		return nil
	}
	trNodes := tbl.Select("tr", 200)
	var recs []map[string]any
	var rows [][]string
	var links []string
	totalCount := 0
	for _, tr := range trNodes {
		cells := tr.Select("td", 10)
		if len(cells) < 4 {
			continue
		}
		totalCount++
		rNum := SanitizeSchemaPlainField(cells[0].Text(), 24)
		dateStr := SanitizeSchemaPlainField(cells[1].Text(), 32)
		docket := SanitizeSchemaPlainField(cells[2].Text(), 40)
		name := SanitizeSchemaPlainField(cells[3].Text(), 240)
		if name == "" {
			continue
		}
		justice := ""
		if len(cells) >= 5 {
			justice = SanitizeSchemaPlainField(cells[4].Text(), 40)
		}
		citation := ""
		if len(cells) >= 6 {
			citation = SanitizeSchemaPlainField(cells[5].Text(), 48)
		}
		pdfURL := ""
		if a := cells[3].First("a"); a != nil {
			pdfURL = wave2cLawAbsHTTPSURL(a.AttrOrEmpty("href"), ctx.baseURL)
		}
		if len(recs) < wave2cLawMaxRecords {
			rec := map[string]any{
				"source": "supremecourt-gov",
				"name":   name,
				"docket": docket,
				"date":   dateStr,
			}
			if rNum != "" {
				rec["rNumber"] = rNum
			}
			if justice != "" {
				rec["justice"] = justice
			}
			if citation != "" {
				rec["citation"] = citation
			}
			if pdfURL != "" {
				rec["url"] = pdfURL
				links = append(links, pdfURL)
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cLawSafeCell(dateStr),
				wave2cLawSafeCell(docket),
				wave2cLawSafeCell(name),
				wave2cLawSafeCell(justice),
				wave2cLawSafeCell(citation),
			})
		}
	}
	if len(recs) == 0 {
		return nil
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
		"## Slip Opinions\n\n" + formatDeclarativeGFMTable([]string{"Date", "Docket", "Name", "Justice", "Citation"}, rows),
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2aIntPtr(totalCount),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(totalCount > len(recs)),
	}
}

func wave2cLawExtractSupremecourtOrders(ctx *htmlExtractContextDeclHTML, doc *HTMLDoc, col2 *HTMLNode, extractorID string) *DeclarativePostFetchResult {
	title := firstNonEmptyWave2a(
		SanitizeSchemaPlainField(doc.Text("#pagetitle h3"), 200),
		SanitizeSchemaPlainField(doc.Text("h1"), 200),
		SanitizeSchemaPlainField(doc.Text("title"), 200),
	)
	if title == "" || wave2cLawIsNegativeTitle(title) {
		return nil
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	totalCount := 0
	for _, a := range col2.Select("a", 200) {
		orderTitle := SanitizeSchemaPlainField(a.Text(), 240)
		orderURL := wave2cLawAbsHTTPSURL(a.AttrOrEmpty("href"), ctx.baseURL)
		if orderTitle == "" || orderURL == "" {
			continue
		}
		totalCount++
		dateStr := ""
		if m := wave2cLawReDocketOrder.FindStringSubmatch(orderTitle); len(m) >= 3 {
			dateStr = m[1]
			orderTitle = SanitizeSchemaPlainField(m[2], 240)
		}
		if len(recs) < wave2cLawMaxRecords {
			rec := map[string]any{
				"source": "supremecourt-gov",
				"title":  orderTitle,
				"url":    orderURL,
			}
			if dateStr != "" {
				rec["date"] = dateStr
			}
			recs = append(recs, rec)
			links = append(links, orderURL)
			rows = append(rows, []string{
				wave2cLawSafeCell(dateStr),
				wave2cLawSafeCell(orderTitle),
			})
		}
	}
	if len(recs) == 0 {
		return nil
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
		"## Orders\n\n" + formatDeclarativeGFMTable([]string{"Date", "Order"}, rows),
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2aIntPtr(totalCount),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(totalCount > len(recs)),
	}
}

// ── #66 uscode-house HTML ───────────────────────────────────────────────────────────────────────

func wave2cLawRunUscodeHouseHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if wave2cLawHasNegativeHTMLShell(ctx.rawHTML, ctx.baseURL) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, wave2cLawMaxHTMLBytes)
	titleTag := SanitizeSchemaPlainField(doc.Text("title"), 240)
	if strings.Contains(strings.ToLower(titleTag), "page not found") {
		return nil
	}

	// Browse / tree index page (/browse.html or /browse-tree/...)
	if strings.Contains(ctx.path, "browse") || doc.First("details.tree-node") != nil || doc.First("a.section-link") != nil {
		return wave2cLawExtractUscodeBrowse(ctx, doc, extractorID)
	}

	title := firstNonEmptyWave2a(
		SanitizeSchemaPlainField(doc.Text(".contextHeadline"), 260),
		SanitizeSchemaPlainField(doc.Text("h3.section-head"), 260),
		SanitizeSchemaPlainField(doc.Text("h1"), 260),
		titleTag,
	)
	if title == "" || wave2cLawIsNegativeTitle(title) {
		return nil
	}

	lawsInEffect := SanitizeSchemaPlainField(doc.Text(".lawsInEffect"), 200)
	titleCite := SanitizeSchemaPlainField(doc.Text(".titleExpcite"), 200)
	parentCite := SanitizeSchemaPlainField(doc.Text(".parent1ExpCite"), 200)
	srcCredit := SanitizeSchemaPlainField(doc.Text("p.source-credit"), 600)

	var bodyMD string
	var bodyLinks []string
	for _, sel := range []string{"div.statutory-body-container", "#view", "main", "#content"} {
		if el := doc.First(sel); el != nil {
			inner := el.HTML()
			if strings.TrimSpace(inner) != "" {
				bodyMD, bodyLinks = wave2aHTMLToMD(inner, ctx.baseURL, ctx.htmlToMD)
				if strings.TrimSpace(bodyMD) != "" {
					break
				}
			}
		}
	}
	if strings.TrimSpace(bodyMD) == "" {
		var paras []string
		for _, p := range doc.Select("p.statutory-body, p.statutory-body-1em, p.statutory-body-2em", 80) {
			if txt := SanitizeSchemaPlainField(p.Text(), 2000); txt != "" {
				paras = append(paras, txt)
			}
		}
		bodyMD = strings.Join(paras, "\n\n")
	}
	if strings.TrimSpace(bodyMD) == "" {
		return nil
	}

	var notes []string
	for _, nb := range doc.Select("div.note-block", 5) {
		if nt := SanitizeSchemaPlainField(nb.Text(), 800); nt != "" {
			notes = append(notes, nt)
		}
	}

	rec := map[string]any{
		"source": "uscode-house",
		"title":  title,
		"url":    ctx.baseURL,
	}
	var bullets []string
	if titleCite != "" {
		rec["titleCite"] = titleCite
		bullets = append(bullets, "- **Title**: "+titleCite)
	}
	if parentCite != "" {
		rec["parentCite"] = parentCite
		bullets = append(bullets, "- **Chapter/Part**: "+parentCite)
	}
	if lawsInEffect != "" {
		rec["lawsInEffect"] = lawsInEffect
		bullets = append(bullets, "- **Laws in Effect**: "+lawsInEffect)
	}
	if srcCredit != "" {
		rec["sourceCredit"] = srcCredit
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	blocks = append(blocks, "## Statutory Text\n\n"+bodyMD)
	if srcCredit != "" {
		blocks = append(blocks, "## Source Credit\n\n"+srcCredit)
	}
	if len(notes) > 0 {
		blocks = append(blocks, "## Editorial Notes\n\n"+strings.Join(notes, "\n\n"))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: lawsInEffect,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       bodyLinks,
		Records:     []map[string]any{rec},
		Total:       wave2aIntPtr(1),
		Returned:    wave2aIntPtr(1),
		Truncated:   wave2aBoolPtr(false),
	}
}

func wave2cLawExtractUscodeBrowse(ctx *htmlExtractContextDeclHTML, doc *HTMLDoc, extractorID string) *DeclarativePostFetchResult {
	title := firstNonEmptyWave2a(
		SanitizeSchemaPlainField(doc.Text("h1"), 200),
		SanitizeSchemaPlainField(doc.Text("title"), 200),
		"United States Code Browse",
	)
	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)
	totalCount := 0
	anchors := doc.Select("a.section-link, details.tree-node a, details.tree-title a, #titles-list a[href*='/us/usc/'], #content a[href*='/us/usc/'], main a[href*='/us/usc/'], main a[href*='/browse-tree/'], .browse-titles a[href*='static/']", 200)
	for _, a := range anchors {
		label := SanitizeSchemaPlainField(a.Text(), 220)
		href := wave2cLawAbsHTTPSURL(a.AttrOrEmpty("href"), ctx.baseURL)
		if label == "" || href == "" || seen[href] {
			continue
		}
		seen[href] = true
		totalCount++
		if len(recs) < wave2cLawMaxRecords {
			recs = append(recs, map[string]any{
				"source": "uscode-house",
				"title":  label,
				"url":    href,
			})
			links = append(links, href)
			rows = append(rows, []string{wave2cLawSafeCell(label), href})
		}
	}
	if len(recs) == 0 {
		return nil
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
		"## Sections\n\n" + formatDeclarativeGFMTable([]string{"Section", "URL"}, rows),
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2aIntPtr(totalCount),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(totalCount > len(recs)),
	}
}

// ── #69 municode, #70 ecode360, #71 american-legal-publishing & Portal Fallbacks ────────────────

func wave2cLawExtractBestTitle(ctx *htmlExtractContextDeclHTML, doc *HTMLDoc, selectors ...string) string {
	for _, sel := range selectors {
		if t := SanitizeSchemaPlainField(doc.Text(sel), 260); t != "" && !wave2cLawIsNegativeTitle(t) {
			return t
		}
	}
	if og := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 260); og != "" && !wave2cLawIsNegativeTitle(og) {
		return og
	}
	if tt := SanitizeSchemaPlainField(doc.Text("title"), 260); tt != "" && !wave2cLawIsNegativeTitle(tt) {
		return tt
	}
	return ExtractSlugTitleFromURL(ctx.baseURL)
}

func wave2cLawRunMunicodeHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	return wave2cLawExtractMunicipalCodeHTML(
		ctx,
		extractorID,
		"municode",
		[]string{"h1.chunk-title", ".code-title", "h1"},
		[]string{".chunk-content", "#code-content", ".chunks", "article", "main"},
		".chunk, .code-section, section",
		"h2, h3, .chunk-title, .section-title",
	)
}

func wave2cLawRunEcode360HTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	return wave2cLawExtractMunicipalCodeHTML(
		ctx,
		extractorID,
		"ecode360-general-code",
		[]string{"h1.chapterTitle", "h1.articleTitle", ".heading-title", "h1"},
		[]string{"div.sectionBody", "div.content", "#codeContent", "article", "main"},
		"div.section, div.code-section",
		"span.sectionNum, .sec-num, span.sectionTitle, .sec-title, h2, h3",
	)
}

func wave2cLawRunAmlegalHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	return wave2cLawExtractMunicipalCodeHTML(
		ctx,
		extractorID,
		"american-legal-publishing",
		[]string{".code-title", "h1"},
		[]string{"div.document-content", "div.content-body", "main.code-container", "article", "main"},
		".law-section, .section-wrapper, div[data-node-id]",
		".section-title, h2, h3",
	)
}

func wave2cLawExtractMunicipalCodeHTML(
	ctx *htmlExtractContextDeclHTML,
	extractorID string,
	source string,
	titleSelectors []string,
	bodySelectors []string,
	sectionSelector string,
	sectionHeadingSelector string,
) *DeclarativePostFetchResult {
	if wave2cLawHasNegativeHTMLShell(ctx.rawHTML, ctx.baseURL) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, wave2cLawMaxHTMLBytes)
	title := wave2cLawExtractBestTitle(ctx, doc, titleSelectors...)
	if title == "" || wave2cLawIsNegativeTitle(title) {
		return nil
	}

	var recs []map[string]any
	var rows [][]string
	sections := doc.Select(sectionSelector, 100)
	totalSecs := len(sections)
	for _, sec := range sections {
		if len(recs) >= wave2cLawMaxRecords {
			break
		}
		sHeading := SanitizeSchemaPlainField(sec.Text(sectionHeadingSelector), 200)
		sBody := SanitizeSchemaPlainField(sec.Text(), 600)
		if sHeading == "" && sBody == "" {
			continue
		}
		if sHeading == "" {
			sHeading = SanitizeSchemaPlainField(sBody, 120)
		}
		recs = append(recs, map[string]any{
			"source":  source,
			"heading": sHeading,
			"excerpt": sBody,
			"url":     ctx.baseURL,
		})
		rows = append(rows, []string{wave2cLawSafeCell(sHeading), wave2cLawSafeCell(sBody)})
	}

	var bodyMD string
	var bodyLinks []string
	for _, sel := range bodySelectors {
		if el := doc.First(sel); el != nil {
			inner := el.HTML()
			if strings.TrimSpace(inner) != "" {
				bodyMD, bodyLinks = wave2aHTMLToMD(inner, ctx.baseURL, ctx.htmlToMD)
				if strings.TrimSpace(bodyMD) != "" {
					break
				}
			}
		}
	}
	if strings.TrimSpace(bodyMD) == "" && len(rows) == 0 {
		return nil
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{
			"source": source,
			"title":  title,
			"url":    ctx.baseURL,
		})
		totalSecs = 1
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if bodyMD != "" {
		blocks = append(blocks, bodyMD)
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Code Sections\n\n"+formatDeclarativeGFMTable([]string{"Section", "Excerpt"}, rows))
	}
	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 280)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       bodyLinks,
		Records:     recs,
		Total:       wave2aIntPtr(totalSecs),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(totalSecs > len(recs)),
	}
}

func wave2cLawRunGenericLawPortalHTML(ctx *htmlExtractContextDeclHTML, extractorID, source string) *DeclarativePostFetchResult {
	if wave2cLawHasNegativeHTMLShell(ctx.rawHTML, ctx.baseURL) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, wave2cLawMaxHTMLBytes)
	title := wave2cLawExtractBestTitle(ctx, doc, "h1.legDetail", "h1", ".bill-title")
	if title == "" || wave2cLawIsNegativeTitle(title) {
		return nil
	}
	desc := firstNonEmptyWave2a(
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:description"), 600),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 600),
	)
	var bodyMD string
	var bodyLinks []string
	for _, sel := range []string{"#bill-summary", "#opinion-content", ".document-details", "article", "main"} {
		if el := doc.First(sel); el != nil {
			inner := el.HTML()
			if strings.TrimSpace(inner) != "" {
				bodyMD, bodyLinks = wave2aHTMLToMD(inner, ctx.baseURL, ctx.htmlToMD)
				if strings.TrimSpace(bodyMD) != "" {
					break
				}
			}
		}
	}
	var bullets []string
	dl := doc.DLMap("dl")
	if len(dl) > 0 {
		keys := make([]string, 0, len(dl))
		for k := range dl {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := SanitizeSchemaPlainField(dl[k], 240)
			if v != "" {
				bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+v)
			}
			if len(bullets) >= 12 {
				break
			}
		}
	}
	if strings.TrimSpace(bodyMD) == "" && len(bullets) == 0 && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if bodyMD != "" {
		blocks = append(blocks, bodyMD)
	} else if desc != "" {
		blocks = append(blocks, desc)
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
		Links:       bodyLinks,
		Records:     []map[string]any{rec},
		Total:       wave2aIntPtr(1),
		Returned:    wave2aIntPtr(1),
		Truncated:   wave2aBoolPtr(false),
	}
}
