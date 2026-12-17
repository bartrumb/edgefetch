package extract

import (
	"fmt"
	stdhtml "html"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Frozen copy of the job board Go that DSL v2 batch 49 replaced (wave3_jobs_public.go; the UKG Pro, Paylocity and Dover
// boards are in dsl_v2_batch49_frozen_m4_test.go), for the parity tests only. The specs differ from it on purpose in the
// ways PRIMITIVES-RFC lists under "Batch 49"; b49Intended, b49PlainText and the b49M4Cells family normalize those.

const (
	b49JobsMaxRecords   = 25
	b49JobsMaxHTMLBytes = 512 * 1024
)

var (
	b49JobsRxTitleSep      = newLazyRegexp(`\s*\|\s*|\s+[-\x{2013}\x{2014}]\s+`)
	b49JobsRxJobPostingTok = newLazyRegexp(`(?i)JobPosting`)

	b49JobsTitleOpts = waveNegativeTitleOpts{
		DisallowTrailingErrorSep:  true,
		AllowTrailingPunctGeneric: true,
		ExtraNotFoundWordTokens: []string{
			"job not found", "position not found", "requisition not found",
			"vacancy not found", "organization portal disabled",
		},
		ExtraGenericTitles: []string{
			"job detail", "job details", "job description", "job info", "job information", "job posting",
			"career", "careers",
			"career home", "career portal", "career site", "career page", "career center", "career opportunities",
			"careers home", "careers portal", "careers site", "careers page", "careers center", "careers opportunities",
			"review vacancy",
			"search jobs", "search results", "search openings", "search positions", "search careers",
			"job search", "job search results",
			"job search - basic search", "job search-basic search", "job search | basic search", "job search|basic search",
			"job", "jobs", "job listing", "job listings", "job openings", "job opportunities",
			"current openings", "open positions", "position", "positions", "role", "roles",
			"search", "apply", "apply now", "join our team", "login", "log in", "sign in",
			"application error", "organization portal disabled",
		},
	}
	b49JobsNegShellOpts = waveNegativeShellOpts{
		AllowEmptyRawHTML: true,
		CheckH1Negative:   true,
		SPAShellMaxBytes:  -1,
		URL: waveNegativeURLOpts{
			SkipDefault404AndMaint: true,
			ExtraURLSubstrings: []string{
				"/404", "/not-found", "/notfound", "/error", "/maintenance",
				"/public/disabledportal", "404.homerun.co", "disabled=1",
				"/users/sign_in", "/cdn-cgi/", "_incapsula_resource",
			},
		},
		Title: b49JobsTitleOpts,
		HardBodyMarkers: []string{
			"_incapsula_resource", "incapsula incident id", "request unsuccessful. incapsula",
			"turnstileload", "challenges.cloudflare.com/turnstile",
			"enable javascript and cookies to continue", "checking your browser before accessing",
			"organization portal disabled", "portal is currently disabled",
			"errors.badcorptoken", "404.homerun.co",
			"job board does not exist", "job board is unavailable", "job board is currently disabled",
			"you have encountered a system error", "please verify that you have entered the correct url",
			"vacancy not found", "this job posting is no longer available",
		},
		CustomCheck: func(_ string, rawHTML, probeLower, _ string, _ string, _ bool) bool {
			if strings.Count(probeLower, "<h1") <= 1 && strings.Count(probeLower, "<title") <= 1 {
				return false
			}
			probe := rawHTML
			if len(probe) > 65536 {
				probe = probe[:65536]
			}
			doc := ParseHTMLDoc(probe, 65536)
			if doc == nil {
				return false
			}
			for _, t := range doc.Select("title", 4) {
				txt := strings.TrimSpace(SanitizeSchemaPlainField(t.Text(), 220))
				if txt != "" && waveCommonIsNegativeTitle(txt, &b49JobsTitleOpts) {
					return true
				}
			}
			for _, h := range doc.Select("h1", 4) {
				txt := strings.TrimSpace(SanitizeSchemaPlainField(h.Text(), 220))
				if txt != "" && waveCommonIsNegativeTitle(txt, &b49JobsTitleOpts) {
					return true
				}
			}
			return false
		},
	}
)

// b49IsWave3Mode reports whether mode is handled by Category C Public-Sector & Staffing Jobs HTML extractors (#226-#233).
func b49IsWave3Mode(mode string) bool {
	switch mode {
	case "neogov_html",
		"bullhorn_portal_html",
		"taleo_full_html",
		"paradox_olivia_html",
		"staffing_ats_pack_html",
		"smb_ats_full_html",
		"edu_job_boards_html",
		"healthcare_careers_html":
		return true
	default:
		return false
	}
}

func b49JobsMatchesModePrefilter(mode, rawHTML, baseURL string) bool {
	probe128K := rawHTML
	if len(probe128K) > 131_072 {
		probe128K = probe128K[:131_072]
	}
	switch mode {
	case "neogov_html":
		return containsAnyFoldASCIIExtract(rawHTML, "governmentjobs", "schooljobs", "neogov", "jobposting", "job-listing")
	case "bullhorn_portal_html":
		return containsAnyFoldASCIIExtract(baseURL, "bullhornstaffing.com") ||
			containsAnyFoldASCIIExtract(rawHTML, "bullhorn", "bh-career", "oscp")
	case "taleo_full_html":
		return containsAnyFoldASCIIExtract(baseURL, "taleo.net", "/careersection/") ||
			containsAnyFoldASCIIExtract(rawHTML, "taleo", "careersection", "requisitionlist", "jobposting", "ftllist")
	case "paradox_olivia_html":
		return containsAnyFoldASCIIExtract(baseURL, "paradox.ai", "mchire.com") ||
			containsAnyFoldASCIIExtract(probe128K, "paradox", "mchire", "olivia")
	case "staffing_ats_pack_html":
		return containsAnyFoldASCIIExtract(baseURL, "crelate.com", "jobdiva.com", "ceipal.com") ||
			containsAnyFoldASCIIExtract(rawHTML, "crelate", "jobdiva", "ceipal")
	case "healthcare_careers_html":
		return containsAnyFoldASCIIExtract(baseURL, "healthcaresource.com", "symplr.com") ||
			containsAnyFoldASCIIExtract(rawHTML, "healthcaresource", "symplr")
	default:
		return true
	}
}

// b49LegacyWave3Run executes a Category C HTML extractor and returns a DeclarativePostFetchResult.
func b49LegacyWave3Run(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	if !b49IsWave3Mode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > b49JobsMaxHTMLBytes*4 {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, b49JobsMaxHTMLBytes*4)
	}
	if !b49JobsMatchesModePrefilter(mode, rawHTML, baseURL) {
		return nil
	}
	if waveCommonHasNegativeShell("", rawHTML, "", baseURL, &b49JobsNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = b49JobsDefaultExtractorID(mode)
	}
	var res *DeclarativePostFetchResult
	switch mode {
	case "neogov_html":
		res = b49JobsExtractNeoGovHTML(rawHTML, baseURL, extractorID)
	case "bullhorn_portal_html":
		res = b49JobsExtractBullhornHTML(rawHTML, baseURL, extractorID)
	case "taleo_full_html":
		res = b49JobsExtractTaleoHTML(rawHTML, baseURL, extractorID)
	case "paradox_olivia_html":
		res = b49JobsExtractParadoxHTML(rawHTML, baseURL, extractorID)
	case "staffing_ats_pack_html":
		res = b49JobsExtractStaffingATSPackHTML(rawHTML, baseURL, extractorID)
	case "smb_ats_full_html":
		res = b49JobsExtractSMBAtsFullHTML(rawHTML, baseURL, extractorID)
	case "edu_job_boards_html":
		res = b49JobsExtractEduJobBoardsHTML(rawHTML, baseURL, extractorID)
	case "healthcare_careers_html":
		res = b49JobsExtractHealthcareCareersHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if res.Title != "" && b49JobsIsGenericHeading(res.Title) {
		res.Title = ""
	}
	return res
}

func b49JobsDefaultExtractorID(mode string) string {
	switch mode {
	case "neogov_html":
		return "neogov"
	case "bullhorn_portal_html":
		return "bullhorn-career-portal"
	case "taleo_full_html":
		return "taleo-full"
	case "paradox_olivia_html":
		return "paradox-olivia"
	case "staffing_ats_pack_html":
		return "staffing-ats-pack"
	case "smb_ats_full_html":
		return "smb-ats-full"
	case "edu_job_boards_html":
		return "edu-job-boards"
	case "healthcare_careers_html":
		return "healthcare-careers"
	default:
		return ""
	}
}

// ── Shared Helpers ──────────────────────────────────────────────────────────────────────────────

func b49JobsAttr(n *HTMLNode, name string) string {
	if n == nil {
		return ""
	}
	v, _ := n.Attr(name)
	return v
}

func b49JobsContainsASCIIFold(haystack, needle string) bool {
	return indexFoldASCIIExtract(haystack, needle) >= 0
}

func b49JobsHostLower(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

func b49JobsIsGenericHeading(raw string) bool {
	clean := strings.TrimSpace(stripTagsInlineLinear(raw))
	if clean == "" {
		return true
	}
	return waveCommonIsGenericTitle(clean, &b49JobsTitleOpts)
}

func b49JobsCleanJobTitle(raw string) string {
	clean := strings.TrimSpace(SanitizeSchemaPlainField(stripTagsInlineLinear(raw), 240))
	if clean == "" || b49JobsIsGenericHeading(clean) {
		return ""
	}
	return clean
}

func b49JobsCleanPageTitle(rawTitle string) string {
	clean := strings.TrimSpace(SanitizeSchemaPlainField(stripTagsInlineLinear(rawTitle), 260))
	if clean == "" || b49JobsIsGenericHeading(clean) {
		return ""
	}
	parts := b49JobsRxTitleSep.Split(clean, 6)
	for _, p := range parts {
		cand := strings.TrimSpace(p)
		if cand == "" || b49JobsIsGenericHeading(cand) {
			continue
		}
		return cand
	}
	return ""
}

func b49JobsPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func b49JobsFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func b49JobsIntPtr(n int) *int {
	v := n
	return &v
}

func b49JobsBoolPtr(b bool) *bool {
	v := b
	return &v
}

func b49JobsMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func b49JobsSlice(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return nil
}

func b49JobsNormalizeDate(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if ymd, ok := waveCommonMatchISODatePrefix(s, false); ok {
		return ymd
	}
	if mm, dd, yyyy, _, ok := waveCommonParseUSSlashDate(s, false); ok {
		mo, _ := strconv.Atoi(mm)
		dy, _ := strconv.Atoi(dd)
		yr, _ := strconv.Atoi(yyyy)
		if yr >= 1900 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			return fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
		}
	}
	if len(s) <= 40 {
		for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02 15:04:05", "Jan 2, 2006", "January 2, 2006", "Jan 2, 2006, 3:04:05 PM", "January 2, 2006, 3:04:05 PM"} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.Format("2006-01-02")
			}
		}
	}
	return ""
}

func b49JobsEscapeMDCell(s string) string {
	clean := SanitizeSchemaPlainField(s, 180)
	clean = strings.ReplaceAll(clean, "|", "\\|")
	clean = strings.ReplaceAll(clean, "\n", " ")
	clean = strings.ReplaceAll(clean, "\r", " ")
	return strings.TrimSpace(clean)
}

func b49JobsLinearHTMLToText(rawHTMLOrText string, maxChars int) string {
	trimmed := strings.TrimSpace(rawHTMLOrText)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) > 131_072 {
		trimmed = truncateUTF8SafeFullDocGo(trimmed, 131_072)
	}
	if strings.IndexByte(trimmed, '&') >= 0 {
		trimmed = stdhtml.UnescapeString(trimmed)
	}
	if strings.IndexByte(trimmed, '<') < 0 {
		return SanitizeSchemaPlainField(trimmed, maxChars)
	}

	var sb strings.Builder
	sb.Grow(len(trimmed))
	n := len(trimmed)
	pos := 0
	for pos < n {
		rel := strings.IndexByte(trimmed[pos:], '<')
		if rel < 0 {
			sb.WriteString(trimmed[pos:])
			break
		}
		sb.WriteString(trimmed[pos : pos+rel])
		lt := pos + rel
		if lt+1 >= n {
			break
		}
		// Find end of tag (quote-aware)
		cur := lt + 1
		var quote byte
		tagEnd := -1
		for cur < n {
			ch := trimmed[cur]
			if quote != 0 {
				if ch == quote {
					quote = 0
				}
			} else if ch == '"' || ch == '\'' {
				quote = ch
			} else if ch == '>' {
				tagEnd = cur + 1
				break
			}
			cur++
		}
		if tagEnd < 0 {
			break
		}
		tagBody := strings.TrimSpace(trimmed[lt+1 : tagEnd-1])
		closing := false
		if strings.HasPrefix(tagBody, "/") {
			closing = true
			tagBody = strings.TrimSpace(tagBody[1:])
		}
		nameEnd := 0
		for nameEnd < len(tagBody) {
			c := tagBody[nameEnd]
			if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '/' {
				break
			}
			nameEnd++
		}
		tagLower := asciiLowerExtractString(tagBody[:nameEnd])
		pos = tagEnd
		if !closing && (tagLower == "script" || tagLower == "style" || tagLower == "noscript" || tagLower == "svg") {
			if closeIdx := indexFoldASCIIExtract(trimmed[pos:], "</"+tagLower); closeIdx >= 0 {
				if cgt := strings.IndexByte(trimmed[pos+closeIdx:], '>'); cgt >= 0 {
					pos += closeIdx + cgt + 1
					continue
				}
			}
			continue
		}
		switch tagLower {
		case "br":
			sb.WriteByte('\n')
		case "li":
			if closing {
				sb.WriteByte('\n')
			} else {
				sb.WriteString("\n- ")
			}
		case "p", "div", "section", "article", "h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "tr":
			sb.WriteString("\n\n")
		default:
			sb.WriteByte(' ')
		}
	}

	rawText := sb.String()
	if strings.IndexByte(rawText, '&') >= 0 {
		rawText = stdhtml.UnescapeString(rawText)
	}
	lines := strings.Split(rawText, "\n")
	cleaned := make([]string, 0, len(lines))
	blankRun := 0
	for _, ln := range lines {
		fields := strings.Fields(ln)
		if len(fields) == 0 {
			blankRun++
			if blankRun <= 1 && len(cleaned) > 0 {
				cleaned = append(cleaned, "")
			}
			continue
		}
		blankRun = 0
		cleaned = append(cleaned, strings.Join(fields, " "))
	}
	joined := strings.TrimSpace(strings.Join(cleaned, "\n"))
	md := strings.TrimSpace(SanitizeScrapedMarkdown(joined))
	if md != "" {
		return sliceRunesMax(md, maxChars)
	}
	return SanitizeSchemaPlainField(joined, maxChars)
}

func b49JobsRichText(rawHTMLOrText string, baseURL string, maxChars int) string {
	trimmed := strings.TrimSpace(rawHTMLOrText)
	if trimmed == "" {
		return ""
	}
	if waveCommonHasHTMLTagProbe(trimmed) {
		ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+trimmed+"</body></html>", FullExtractOptions{
			BaseURL:                 baseURL,
			OnlyMainContent:         false,
			IncludeImages:           false,
			IsFragment:              true,
			SkipUniversalExtractors: true,
			SkipPlainText:           true,
		})
		md := strings.TrimSpace(SanitizeScrapedMarkdown(ext.Markdown))
		if md != "" {
			return sliceRunesMax(md, maxChars)
		}
	}
	return SanitizeSchemaPlainField(stripTagsInlineLinear(trimmed), maxChars)
}

func b49JobsDedupLinks(links []string, limit int) []string {
	if limit <= 0 {
		limit = 30
	}
	seen := make(map[string]bool, len(links))
	out := make([]string, 0, len(links))
	for _, l := range links {
		if isSafePublicHTTPSFeedURL(l) && !seen[l] {
			seen[l] = true
			out = append(out, l)
			if len(out) >= limit {
				break
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func b49JobsIsEmptySPAShell(rawHTML string, doc *HTMLDoc) bool {
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	if b49JobsContainsASCIIFold(probe, "jobposting") {
		return false
	}
	hasSPAContainer := b49JobsContainsASCIIFold(probe, `id="root"`) ||
		b49JobsContainsASCIIFold(probe, `id="app"`) ||
		b49JobsContainsASCIIFold(probe, `id="__next"`) ||
		b49JobsContainsASCIIFold(probe, `<app-root`)
	if !hasSPAContainer || doc == nil {
		return false
	}
	if len(rawHTML) > len(probe) && b49JobsRxJobPostingTok.MatchString(rawHTML) {
		return false
	}
	bodyTxt := ""
	if b := doc.First("body"); b != nil {
		bodyTxt = strings.TrimSpace(SanitizeSchemaPlainField(b.Text(), 400))
	}
	if len(bodyTxt) < 60 {
		return true
	}
	lowBody := strings.ToLower(bodyTxt)
	if strings.Contains(lowBody, "please enable javascript") && len(bodyTxt) < 160 {
		return true
	}
	return false
}

// ── Entity-Aware JSON-LD Scanner ────────────────────────────────────────────────────────────────

func b49JobsExtractJobPostingLDs(rawHTML string) []map[string]any {
	all := waveCommonExtractJSONLDObjects(rawHTML, 60, b49JobsRxJobPostingTok.MatchString, true)
	var postings []map[string]any
	for _, obj := range all {
		if strings.Contains(strings.ToLower(jsonLDTypeStringDeclHTML(obj)), "jobposting") {
			postings = append(postings, obj)
		}
	}
	return postings
}

type b49PostingNorm struct {
	Title          string
	Company        string
	Locations      []string
	Remote         bool
	Salary         string
	EmploymentType string
	DatePosted     string
	ValidThrough   string
	URL            string
	Description    string
}

func b49JobsNormalizeJobPostingLD(obj map[string]any, baseURL string) (b49PostingNorm, bool) {
	var out b49PostingNorm
	if obj == nil {
		return out, false
	}
	out.Title = b49JobsCleanJobTitle(b49JobsPlain(caseInsensitiveFieldM4(obj, "title"), 220))
	if out.Title == "" {
		out.Title = b49JobsCleanJobTitle(b49JobsPlain(caseInsensitiveFieldM4(obj, "name"), 220))
	}
	if out.Title == "" {
		return out, false
	}
	switch org := caseInsensitiveFieldM4(obj, "hiringOrganization").(type) {
	case string:
		cand := b49JobsPlain(org, 140)
		if !b49JobsIsGenericHeading(cand) {
			out.Company = cand
		}
	case map[string]any:
		cand := b49JobsPlain(caseInsensitiveFieldM4(org, "name"), 140)
		if !b49JobsIsGenericHeading(cand) {
			out.Company = cand
		}
	}
	if strings.EqualFold(b49JobsPlain(caseInsensitiveFieldM4(obj, "jobLocationType"), 40), "TELECOMMUTE") {
		out.Remote = true
	}
	rawLocVal := caseInsensitiveFieldM4(obj, "jobLocation")
	var rawLocs []any
	if arr := b49JobsSlice(rawLocVal); len(arr) > 0 {
		rawLocs = arr
	} else if rawLocVal != nil {
		rawLocs = []any{rawLocVal}
	}
	seenLoc := make(map[string]bool)
	for _, rl := range rawLocs {
		switch lv := rl.(type) {
		case string:
			c := b49JobsPlain(lv, 120)
			if c != "" && !seenLoc[c] {
				seenLoc[c] = true
				out.Locations = append(out.Locations, c)
			}
		case map[string]any:
			addr := lv
			if sub := b49JobsMap(caseInsensitiveFieldM4(lv, "address")); sub != nil {
				addr = sub
			}
			var parts []string
			for _, k := range []string{"addressLocality", "addressRegion", "addressCountry"} {
				if p := b49JobsPlain(caseInsensitiveFieldM4(addr, k), 60); p != "" {
					parts = append(parts, p)
				}
			}
			locStr := strings.Join(parts, ", ")
			if locStr == "" {
				locStr = b49JobsPlain(caseInsensitiveFieldM4(lv, "name"), 120)
			}
			if locStr != "" && !seenLoc[locStr] {
				seenLoc[locStr] = true
				out.Locations = append(out.Locations, locStr)
			}
		}
	}
	if sal := b49JobsFormatBaseSalary(caseInsensitiveFieldM4(obj, "baseSalary")); sal != "" {
		out.Salary = sal
	}
	switch et := caseInsensitiveFieldM4(obj, "employmentType").(type) {
	case string:
		out.EmploymentType = b49JobsPlain(et, 80)
	case []any:
		var ets []string
		for _, item := range et {
			if s := b49JobsPlain(item, 40); s != "" {
				ets = append(ets, s)
			}
		}
		out.EmploymentType = strings.Join(ets, ", ")
	}
	out.DatePosted = b49JobsNormalizeDate(b49JobsPlain(caseInsensitiveFieldM4(obj, "datePosted"), 40))
	out.ValidThrough = b49JobsNormalizeDate(b49JobsPlain(caseInsensitiveFieldM4(obj, "validThrough"), 40))
	out.URL = waveCommonSafeHTTPSURL(b49JobsPlain(caseInsensitiveFieldM4(obj, "url"), 500), baseURL)
	if descRaw := jsonScalarToString(caseInsensitiveFieldM4(obj, "description")); descRaw != "" {
		out.Description = b49JobsLinearHTMLToText(descRaw, 16000)
	}
	return out, true
}

func b49JobsFormatBaseSalary(v any) string {
	m := b49JobsMap(v)
	if m == nil {
		return ""
	}
	cur := b49JobsPlain(caseInsensitiveFieldM4(m, "currency"), 8)
	val := b49JobsMap(caseInsensitiveFieldM4(m, "value"))
	if val == nil {
		val = m
	}
	minV := b49JobsPlain(caseInsensitiveFieldM4(val, "minValue"), 24)
	maxV := b49JobsPlain(caseInsensitiveFieldM4(val, "maxValue"), 24)
	exactV := b49JobsPlain(caseInsensitiveFieldM4(val, "value"), 24)
	unit := b49JobsPlain(caseInsensitiveFieldM4(val, "unitText"), 20)
	var amt string
	if minV != "" && maxV != "" {
		amt = minV + " - " + maxV
	} else if exactV != "" {
		amt = exactV
	} else if minV != "" {
		amt = minV
	} else if maxV != "" {
		amt = maxV
	}
	if amt == "" {
		return ""
	}
	if cur != "" {
		amt = cur + " " + amt
	}
	if unit != "" {
		amt += " / " + strings.ToLower(unit)
	}
	return amt
}

func b49JobsBuildPostingResult(jp b49PostingNorm, baseURL, extractorID string) *DeclarativePostFetchResult {
	heading := jp.Title
	if jp.Company != "" {
		heading = jp.Title + " — " + jp.Company
	}
	var lines []string
	lines = append(lines, "# "+heading, "")
	if jp.Company != "" {
		lines = append(lines, "- **Company**: "+jp.Company)
	}
	if len(jp.Locations) > 0 {
		locText := strings.Join(jp.Locations, "; ")
		if jp.Remote && !strings.Contains(strings.ToLower(locText), "remote") {
			locText += " (Remote)"
		}
		lines = append(lines, "- **Location**: "+locText)
	} else if jp.Remote {
		lines = append(lines, "- **Location**: Remote")
	}
	if jp.EmploymentType != "" {
		lines = append(lines, "- **Employment Type**: "+jp.EmploymentType)
	}
	if jp.Salary != "" {
		lines = append(lines, "- **Compensation**: "+jp.Salary)
	}
	if jp.DatePosted != "" {
		lines = append(lines, "- **Posted**: "+jp.DatePosted)
	}
	if jp.ValidThrough != "" {
		lines = append(lines, "- **Closes**: "+jp.ValidThrough)
	}
	applyLink := b49JobsFirstNonEmpty(jp.URL, waveCommonSafeHTTPSURL(baseURL, baseURL))
	if applyLink != "" {
		lines = append(lines, "- **URL**: "+applyLink)
	}
	if jp.Description != "" {
		lines = append(lines, "", "## Description", "", jp.Description)
	}
	rec := map[string]any{
		"title": jp.Title,
	}
	if jp.Company != "" {
		rec["company"] = jp.Company
	}
	if len(jp.Locations) > 0 {
		rec["location"] = strings.Join(jp.Locations, "; ")
	} else if jp.Remote {
		rec["location"] = "Remote"
	}
	if jp.Salary != "" {
		rec["salary"] = jp.Salary
	}
	if jp.EmploymentType != "" {
		rec["employmentType"] = jp.EmploymentType
	}
	if jp.DatePosted != "" {
		rec["datePosted"] = jp.DatePosted
	}
	if applyLink != "" {
		rec["url"] = applyLink
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         heading,
		Author:        jp.Company,
		PublishedTime: jp.DatePosted,
		Markdown:      strings.Join(lines, "\n"),
		Links:         b49JobsDedupLinks([]string{applyLink}, 10),
		Records:       []map[string]any{rec},
		Total:         b49JobsIntPtr(1),
		Returned:      b49JobsIntPtr(1),
		Truncated:     b49JobsBoolPtr(false),
	}
}

func b49JobsBuildListingsResult(title, baseURL, extractorID string, recs []map[string]any, total int, links []string) *DeclarativePostFetchResult {
	if len(recs) == 0 {
		return nil
	}
	if total < len(recs) {
		total = len(recs)
	}
	truncated := len(recs) > b49JobsMaxRecords || total > b49JobsMaxRecords
	if len(recs) > b49JobsMaxRecords {
		recs = recs[:b49JobsMaxRecords]
	}
	cleanTitle := b49JobsCleanJobTitle(title)
	if cleanTitle == "" {
		cleanTitle = "Open Positions"
	}
	var lines []string
	lines = append(lines, "# "+cleanTitle, "")
	lines = append(lines, fmt.Sprintf("Showing %d of %d open roles.", len(recs), total), "")
	lines = append(lines, "| Role | Company / Org | Location | Type | Posted |", "| --- | --- | --- | --- | --- |")
	var collectedLinks []string
	collectedLinks = append(collectedLinks, links...)
	for _, r := range recs {
		rTitle := b49JobsEscapeMDCell(b49JobsPlain(r["title"], 140))
		if rTitle == "" {
			rTitle = "Open Role"
		}
		rURL := waveCommonSafeHTTPSURL(b49JobsPlain(r["url"], 500), baseURL)
		roleCell := rTitle
		if rURL != "" {
			roleCell = "[" + rTitle + "](" + rURL + ")"
			collectedLinks = append(collectedLinks, rURL)
		}
		org := b49JobsEscapeMDCell(b49JobsFirstNonEmpty(b49JobsPlain(r["company"], 100), b49JobsPlain(r["department"], 100), "-"))
		loc := b49JobsEscapeMDCell(b49JobsFirstNonEmpty(b49JobsPlain(r["location"], 100), "-"))
		emp := b49JobsEscapeMDCell(b49JobsFirstNonEmpty(b49JobsPlain(r["employmentType"], 60), "-"))
		posted := b49JobsEscapeMDCell(b49JobsFirstNonEmpty(b49JobsPlain(r["datePosted"], 32), "-"))
		lines = append(lines, fmt.Sprintf("| %s | %s | %s | %s | %s |", roleCell, org, loc, emp, posted))
	}
	res := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       cleanTitle,
		Markdown:    strings.Join(lines, "\n"),
		Links:       b49JobsDedupLinks(collectedLinks, 30),
		Records:     recs,
		Total:       b49JobsIntPtr(total),
		Returned:    b49JobsIntPtr(len(recs)),
		Truncated:   b49JobsBoolPtr(truncated),
	}
	if truncated {
		res.NextCursor = strconv.Itoa(len(recs))
	}
	return res
}

func b49JobsCollectJobArrayFromAny(v any, baseURL string, depth int) []map[string]any {
	if v == nil || depth > 8 {
		return nil
	}
	var out []map[string]any
	switch tv := v.(type) {
	case []any:
		for _, el := range tv {
			m := b49JobsMap(el)
			if m == nil {
				continue
			}
			t := b49JobsCleanJobTitle(b49JobsFirstNonEmpty(
				b49JobsPlain(caseInsensitiveFieldM4(m, "title"), 180),
				b49JobsPlain(caseInsensitiveFieldM4(m, "position_name"), 180),
				b49JobsPlain(caseInsensitiveFieldM4(m, "job_title"), 180),
				b49JobsPlain(caseInsensitiveFieldM4(m, "name"), 180),
			))
			if t == "" {
				continue
			}
			rec := map[string]any{"title": t}
			if org := b49JobsFirstNonEmpty(
				b49JobsPlain(caseInsensitiveFieldM4(m, "company"), 100),
				b49JobsPlain(caseInsensitiveFieldM4(m, "organization_name"), 100),
				b49JobsPlain(caseInsensitiveFieldM4(m, "department"), 100),
			); org != "" {
				rec["company"] = org
			}
			if loc := b49JobsFirstNonEmpty(
				b49JobsPlain(caseInsensitiveFieldM4(m, "location"), 120),
				b49JobsPlain(caseInsensitiveFieldM4(m, "location_name"), 120),
				b49JobsPlain(caseInsensitiveFieldM4(m, "city"), 80),
			); loc != "" {
				rec["location"] = loc
			}
			if emp := b49JobsFirstNonEmpty(
				b49JobsPlain(caseInsensitiveFieldM4(m, "employmentType"), 60),
				b49JobsPlain(caseInsensitiveFieldM4(m, "employment_type"), 60),
				b49JobsPlain(caseInsensitiveFieldM4(m, "contract_details"), 60),
			); emp != "" {
				rec["employmentType"] = emp
			}
			if dp := b49JobsNormalizeDate(b49JobsFirstNonEmpty(
				b49JobsPlain(caseInsensitiveFieldM4(m, "datePosted"), 40),
				b49JobsPlain(caseInsensitiveFieldM4(m, "posted_at"), 40),
				b49JobsPlain(caseInsensitiveFieldM4(m, "created_at"), 40),
			)); dp != "" {
				rec["datePosted"] = dp
			}
			if u := waveCommonSafeHTTPSURL(b49JobsFirstNonEmpty(
				b49JobsPlain(caseInsensitiveFieldM4(m, "url"), 500),
				b49JobsPlain(caseInsensitiveFieldM4(m, "apply_url"), 500),
				b49JobsPlain(caseInsensitiveFieldM4(m, "job_url"), 500),
			), baseURL); u != "" {
				rec["url"] = u
			}
			out = append(out, rec)
			if len(out) >= 100 {
				break
			}
		}
		if len(out) > 0 {
			return out
		}
	case map[string]any:
		for _, k := range []string{"jobs", "jobListings", "results", "data", "postings", "openings", "positions", "requisitionList", "items"} {
			if sub, ok := tv[k]; ok {
				if found := b49JobsCollectJobArrayFromAny(sub, baseURL, depth+1); len(found) > 0 {
					return found
				}
			}
		}
		for _, k := range []string{"props", "pageProps", "initialState", "jobBoard", "careerPage", "data"} {
			if sub := b49JobsMap(tv[k]); sub != nil {
				if found := b49JobsCollectJobArrayFromAny(sub, baseURL, depth+1); len(found) > 0 {
					return found
				}
			}
		}
	}
	return nil
}

// ── #226 NeoGov (`neogov_json` + `neogov_html`) ────────────────────────────────────────────────

func b49JobsExtractNeoGovHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !b49JobsContainsASCIIFold(rawHTML, "governmentjobs") &&
		!b49JobsContainsASCIIFold(rawHTML, "schooljobs") &&
		!b49JobsContainsASCIIFold(rawHTML, "neogov") &&
		!b49JobsContainsASCIIFold(rawHTML, "jobposting") &&
		!b49JobsContainsASCIIFold(rawHTML, "job-listing") {
		return nil
	}
	if postings := b49JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if len(postings) == 1 {
			if jp, ok := b49JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
				return b49JobsBuildPostingResult(jp, baseURL, extractorID)
			}
		}
		var recs []map[string]any
		for _, p := range postings {
			if jp, ok := b49JobsNormalizeJobPostingLD(p, baseURL); ok {
				rec := map[string]any{"title": jp.Title}
				if jp.Company != "" {
					rec["company"] = jp.Company
				}
				if len(jp.Locations) > 0 {
					rec["location"] = strings.Join(jp.Locations, "; ")
				}
				if jp.EmploymentType != "" {
					rec["employmentType"] = jp.EmploymentType
				}
				if jp.DatePosted != "" {
					rec["datePosted"] = jp.DatePosted
				}
				if jp.URL != "" {
					rec["url"] = jp.URL
				}
				recs = append(recs, rec)
			}
		}
		if len(recs) > 0 {
			return b49JobsBuildListingsResult("NeoGov Public Sector Jobs", baseURL, extractorID, recs, len(recs), nil)
		}
	}

	doc := ParseHTMLDoc(rawHTML, b49JobsMaxHTMLBytes*2)
	if doc == nil || b49JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}

	// Single job posting DOM fallback
	var h1Title string
	if h1 := doc.First("h1"); h1 != nil {
		h1Title = b49JobsCleanJobTitle(h1.Text())
	}
	var descMD string
	for _, sel := range []string{`#job-description`, `.job-description`, `[itemprop="description"]`, `main`} {
		if el := doc.First(sel); el != nil {
			cand := b49JobsRichText(el.OuterHTML(), baseURL, 14000)
			if len(cand) >= 40 {
				descMD = cand
				break
			}
		}
	}
	if h1Title != "" && descMD != "" && !b49JobsContainsASCIIFold(baseURL, "/careers/") {
		return b49JobsBuildPostingResult(b49PostingNorm{
			Title:       h1Title,
			Description: descMD,
			URL:         waveCommonSafeHTTPSURL(baseURL, baseURL),
		}, baseURL, extractorID)
	}

	// Board list DOM fallback (`.job-listing`, `li.list-item`, `a.item-details-link`, `[data-job-id]`)
	var recs []map[string]any
	for _, sel := range []string{`li.list-item`, `.job-listing`, `tr.job-item`, `[data-job-id]`} {
		for _, item := range doc.Select(sel, 50) {
			var jt, ju string
			if a := item.First(`a`); a != nil {
				jt = b49JobsCleanJobTitle(a.Text())
				ju = waveCommonSafeHTTPSURL(b49JobsAttr(a, "href"), baseURL)
			}
			if jt == "" {
				if h := item.First(`h2, h3, .job-title`); h != nil {
					jt = b49JobsCleanJobTitle(h.Text())
				}
			}
			if jt == "" {
				continue
			}
			rec := map[string]any{"title": jt}
			if ju != "" {
				rec["url"] = ju
			}
			if loc := item.First(`.job-location, .location`); loc != nil {
				if lt := SanitizeSchemaPlainField(loc.Text(), 100); lt != "" {
					rec["location"] = lt
				}
			}
			if dept := item.First(`.department, .agency`); dept != nil {
				if dt := SanitizeSchemaPlainField(dept.Text(), 100); dt != "" {
					rec["company"] = dt
				}
			}
			recs = append(recs, rec)
		}
		if len(recs) > 0 {
			break
		}
	}
	if len(recs) > 0 {
		pageTitle := ""
		if tEl := doc.First("title"); tEl != nil {
			pageTitle = b49JobsCleanPageTitle(tEl.Text())
		}
		if pageTitle == "" {
			pageTitle = b49JobsFirstNonEmpty(h1Title, "NeoGov Public Sector Jobs")
		}
		return b49JobsBuildListingsResult(pageTitle, baseURL, extractorID, recs, len(recs), nil)
	}
	if h1Title != "" && descMD != "" {
		return b49JobsBuildPostingResult(b49PostingNorm{
			Title:       h1Title,
			Description: descMD,
			URL:         waveCommonSafeHTTPSURL(baseURL, baseURL),
		}, baseURL, extractorID)
	}
	return nil
}

// ── #227 Bullhorn Career Portal (`bullhorn_joborder_json` + `bullhorn_portal_html`) ───────────────

func b49JobsExtractBullhornHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	host := b49JobsHostLower(baseURL)
	if !strings.Contains(host, "bullhornstaffing.com") &&
		!b49JobsContainsASCIIFold(rawHTML, "bullhorn") &&
		!b49JobsContainsASCIIFold(rawHTML, "bh-career") &&
		!b49JobsContainsASCIIFold(rawHTML, "oscp") {
		return nil
	}
	if postings := b49JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if jp, ok := b49JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
			return b49JobsBuildPostingResult(jp, baseURL, extractorID)
		}
	}
	doc := ParseHTMLDoc(rawHTML, b49JobsMaxHTMLBytes*2)
	if doc == nil || b49JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}
	var recs []map[string]any
	for _, card := range doc.Select(`.job-board-card, .job-card, .bhi-job, li.job-item, [data-job-id]`, 40) {
		var jt, ju string
		if a := card.First(`a`); a != nil {
			jt = b49JobsCleanJobTitle(a.Text())
			ju = waveCommonSafeHTTPSURL(b49JobsAttr(a, "href"), baseURL)
		}
		if jt == "" {
			if h := card.First(`h2, h3, h4, .job-title`); h != nil {
				jt = b49JobsCleanJobTitle(h.Text())
			}
		}
		if jt == "" {
			continue
		}
		rec := map[string]any{"title": jt}
		if ju != "" {
			rec["url"] = ju
		}
		if loc := card.First(`.location, .job-location`); loc != nil {
			if lt := SanitizeSchemaPlainField(loc.Text(), 100); lt != "" {
				rec["location"] = lt
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		return b49JobsBuildListingsResult("Bullhorn Career Portal Jobs", baseURL, extractorID, recs, len(recs), nil)
	}
	if h1 := doc.First("h1"); h1 != nil {
		if jt := b49JobsCleanJobTitle(h1.Text()); jt != "" {
			if descEl := doc.First(`.job-description, [itemprop="description"], main`); descEl != nil {
				if desc := b49JobsRichText(descEl.OuterHTML(), baseURL, 14000); len(desc) >= 40 {
					return b49JobsBuildPostingResult(b49PostingNorm{
						Title:       jt,
						Description: desc,
						URL:         waveCommonSafeHTTPSURL(baseURL, baseURL),
					}, baseURL, extractorID)
				}
			}
		}
	}
	return nil
}

// ── #228 Oracle Taleo (`taleo_full_html` SSR FreeMarker fallback) ──────────────────────────────

func b49JobsExtractTaleoHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	host := b49JobsHostLower(baseURL)
	if !strings.Contains(host, "taleo.net") &&
		!b49JobsContainsASCIIFold(baseURL, "/careersection/") &&
		!b49JobsContainsASCIIFold(rawHTML, "taleo") &&
		!b49JobsContainsASCIIFold(rawHTML, "careersection") &&
		!b49JobsContainsASCIIFold(rawHTML, "requisitionlist") &&
		!b49JobsContainsASCIIFold(rawHTML, "jobposting") &&
		!b49JobsContainsASCIIFold(rawHTML, "ftllist") {
		return nil
	}
	if postings := b49JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if jp, ok := b49JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
			return b49JobsBuildPostingResult(jp, baseURL, extractorID)
		}
	}
	if fillRes := b49JobsExtractTaleoFillList(rawHTML, baseURL, extractorID); fillRes != nil {
		return fillRes
	}
	doc := ParseHTMLDoc(rawHTML, b49JobsMaxHTMLBytes*2)
	if doc == nil || b49JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}

	// Taleo FreeMarker job listing table / list (`.ftllist`, `#requisitionListInterface`, `span.titlelink a`)
	var recs []map[string]any
	for _, row := range doc.Select(`#requisitionListInterface tr.ftlrow, .ftllist tr, li.job-item, div.requisition`, 50) {
		var jt, ju string
		if a := row.First(`span.titlelink a, a.titlelink, h2 a, h3 a, a`); a != nil {
			jt = b49JobsCleanJobTitle(a.Text())
			ju = waveCommonSafeHTTPSURL(b49JobsAttr(a, "href"), baseURL)
		}
		if jt == "" {
			continue
		}
		rec := map[string]any{"title": jt}
		if ju != "" {
			rec["url"] = ju
		}
		if loc := row.First(`.location, span[id*="location"]`); loc != nil {
			if lt := SanitizeSchemaPlainField(loc.Text(), 100); lt != "" {
				rec["location"] = lt
			}
		}
		if pd := row.First(`.postingdate, span[id*="postingDate"]`); pd != nil {
			if pt := b49JobsNormalizeDate(SanitizeSchemaPlainField(pd.Text(), 40)); pt != "" {
				rec["datePosted"] = pt
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		host := b49JobsHostLower(baseURL)
		boardTitle := "Oracle Taleo Career Section"
		if host != "" {
			boardTitle = "Oracle Taleo Career Section — " + host
		}
		return b49JobsBuildListingsResult(boardTitle, baseURL, extractorID, recs, len(recs), nil)
	}

	// Taleo jobdetail.ftl page
	var reqTitle string
	for _, sel := range []string{`span#requisitionDescriptionInterface\.reqTitleLinkAction\.row1`, `h1.titlepage`, `.editablesection h1`, `h1`} {
		if el := doc.First(sel); el != nil {
			if cand := b49JobsCleanJobTitle(el.Text()); cand != "" {
				reqTitle = cand
				break
			}
		}
	}
	if reqTitle != "" {
		var descMD string
		for _, sel := range []string{`#requisitionDescriptionInterface\.ID1458\.row1`, `.mastercontentpanel3`, `.contentlinepanel`, `main`} {
			if el := doc.First(sel); el != nil {
				cand := b49JobsRichText(el.OuterHTML(), baseURL, 14000)
				if len(cand) >= 40 {
					descMD = cand
					break
				}
			}
		}
		if descMD != "" {
			return b49JobsBuildPostingResult(b49PostingNorm{
				Title:       reqTitle,
				Description: descMD,
				URL:         waveCommonSafeHTTPSURL(baseURL, baseURL),
			}, baseURL, extractorID)
		}
	}
	return nil
}

func b49JobsIsASCIIDigits(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func b49JobsExtractFillListArgs(rawHTML, ifaceMarker, listMarker string) []string {
	idx := strings.Index(rawHTML, ifaceMarker)
	if idx < 0 {
		return nil
	}
	sub := rawHTML[idx+len(ifaceMarker):]
	if len(sub) > 256*1024 {
		sub = sub[:256*1024]
	}
	arrStart := strings.IndexByte(sub, '[')
	if arrStart < 0 || arrStart > 160 {
		return nil
	}
	if listMarker != "" && !strings.Contains(sub[:arrStart], listMarker) {
		return nil
	}
	s := sub[arrStart+1:]
	var args []string
	i := 0
	for i < len(s) && len(args) < 4096 {
		for i < len(s) && (s[i] == ' ' || s[i] == ',' || s[i] == '\n' || s[i] == '\r' || s[i] == '\t') {
			i++
		}
		if i >= len(s) || s[i] == ']' {
			break
		}
		q := s[i]
		if q != '\'' && q != '"' {
			end := strings.IndexAny(s[i:], ",]")
			if end < 0 {
				break
			}
			args = append(args, strings.TrimSpace(s[i:i+end]))
			i += end
			continue
		}
		i++
		var buf strings.Builder
		for i < len(s) {
			ch := s[i]
			if ch == '\\' && i+1 < len(s) {
				next := s[i+1]
				switch next {
				case 'n':
					buf.WriteByte('\n')
				case 'r':
					buf.WriteByte('\r')
				case 't':
					buf.WriteByte('\t')
				default:
					buf.WriteByte(next)
				}
				i += 2
				continue
			}
			if ch == q {
				i++
				break
			}
			buf.WriteByte(ch)
			i++
		}
		rawVal := buf.String()
		if unesc, err := url.PathUnescape(rawVal); err == nil {
			args = append(args, unesc)
		} else {
			args = append(args, rawVal)
		}
	}
	return args
}

func b49JobsTaleoCareerSectionPrefix(baseURL string) string {
	bu, err := url.Parse(baseURL)
	if err != nil {
		return "/careersection/"
	}
	lowPath := strings.ToLower(bu.Path)
	idx := strings.Index(lowPath, "/careersection/")
	if idx < 0 {
		return "/careersection/"
	}
	rest := bu.Path[idx+len("/careersection/"):]
	parts := strings.Split(strings.TrimLeft(rest, "/"), "/")
	if len(parts) >= 2 && parts[0] != "" && !strings.HasSuffix(strings.ToLower(parts[0]), ".ftl") && !strings.EqualFold(parts[0], "rest") {
		return "/careersection/" + parts[0] + "/"
	}
	return "/careersection/"
}

func b49JobsExtractTaleoFillList(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !strings.Contains(rawHTML, "fillList(") {
		return nil
	}
	if args := b49JobsExtractFillListArgs(rawHTML, "fillList('requisitionDescriptionInterface'", "'descRequisition'"); len(args) >= 12 {
		var title string
		if len(args) > 9 {
			title = b49JobsCleanJobTitle(args[9])
		}
		if title == "" {
			for _, a := range args {
				if strings.HasPrefix(a, "Submission for the position: ") {
					cand := strings.TrimPrefix(a, "Submission for the position: ")
					if cut := strings.Index(cand, " - (Job Number:"); cut > 0 {
						cand = cand[:cut]
					}
					if t := b49JobsCleanJobTitle(cand); t != "" {
						title = t
						break
					}
				}
			}
		}
		var blocks []string
		seenBlocks := make(map[string]bool)
		for _, a := range args {
			if !strings.HasPrefix(a, "!*!") {
				continue
			}
			frag := strings.TrimSpace(strings.TrimPrefix(a, "!*!"))
			if frag == "" || seenBlocks[frag] {
				continue
			}
			seenBlocks[frag] = true
			if txt := b49JobsLinearHTMLToText(frag, 12000); txt != "" {
				blocks = append(blocks, txt)
			}
			if len(blocks) >= 3 {
				break
			}
		}
		if title != "" && len(blocks) > 0 {
			var datePosted, validThrough, salary, payBasis string
			for k := 12; k < len(args); k++ {
				a := strings.TrimSpace(args[k])
				if a == "" {
					continue
				}
				if d := b49JobsNormalizeDate(a); d != "" {
					if datePosted == "" {
						datePosted = d
					} else if validThrough == "" && d != datePosted {
						validThrough = d
					}
					continue
				}
				if salary == "" && strings.Contains(a, "$") && len(a) <= 60 {
					salary = SanitizeSchemaPlainField(a, 60)
					continue
				}
				if salary != "" && payBasis == "" && (a == "Yearly" || a == "Hourly" || a == "Monthly" || a == "Biweekly") {
					payBasis = a
				}
			}
			if salary != "" && payBasis != "" && !strings.Contains(strings.ToLower(salary), strings.ToLower(payBasis)) {
				salary = salary + " (" + payBasis + ")"
			}
			return b49JobsBuildPostingResult(b49PostingNorm{
				Title:        title,
				Salary:       salary,
				DatePosted:   datePosted,
				ValidThrough: validThrough,
				URL:          waveCommonSafeHTTPSURL(baseURL, baseURL),
				Description:  strings.Join(blocks, "\n\n"),
			}, baseURL, extractorID)
		}
	}

	if args := b49JobsExtractFillListArgs(rawHTML, "fillList('requisitionListInterface'", "'listRequisition'"); len(args) >= 12 {
		csPrefix := b49JobsTaleoCareerSectionPrefix(baseURL)
		bu, _ := url.Parse(baseURL)
		var recs []map[string]any
		seenJob := make(map[string]bool)
		for i := 0; i+11 < len(args); i++ {
			jobID := strings.TrimSpace(args[i])
			if len(jobID) < 3 || len(jobID) > 16 || !b49JobsIsASCIIDigits(jobID) {
				continue
			}
			if strings.TrimSpace(args[i+2]) != jobID || strings.TrimSpace(args[i+1]) == "" || args[i+1] != args[i+3] {
				continue
			}
			if seenJob[jobID] {
				continue
			}
			jt := b49JobsCleanJobTitle(args[i+1])
			if jt == "" {
				continue
			}
			seenJob[jobID] = true
			rec := map[string]any{"title": jt, "id": jobID}
			if bu != nil && bu.Host != "" {
				rec["url"] = fmt.Sprintf("https://%s%sjobdetail.ftl?job=%s", bu.Host, csPrefix, url.QueryEscape(jobID))
			}
			for k := i + 4; k < len(args) && k <= i+18; k++ {
				if rec["datePosted"] == nil {
					if d := b49JobsNormalizeDate(args[k]); d != "" {
						rec["datePosted"] = d
						continue
					}
				}
				if rec["salary"] == nil && strings.Contains(args[k], "$") && len(args[k]) <= 60 {
					rec["salary"] = SanitizeSchemaPlainField(args[k], 60)
				}
			}
			recs = append(recs, rec)
			if len(recs) >= b49JobsMaxRecords {
				break
			}
		}
		if len(recs) > 0 {
			host := b49JobsHostLower(baseURL)
			boardTitle := "Oracle Taleo Career Section"
			if host != "" {
				boardTitle = "Oracle Taleo Career Section — " + host
			}
			return b49JobsBuildListingsResult(boardTitle, baseURL, extractorID, recs, len(recs), nil)
		}
	}
	return nil
}

// ── #229 Paradox Olivia (`paradox_olivia_html`) ────────────────────────────────────────────────

func b49JobsExtractParadoxHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	host := b49JobsHostLower(baseURL)
	isParadoxHost := strings.Contains(host, "paradox.ai") || strings.Contains(host, "mchire.com")
	probe := rawHTML
	if len(probe) > 131_072 {
		probe = probe[:131_072]
	}
	probeLower := asciiLowerExtractString(probe)
	hasParadoxSig := strings.Contains(probeLower, "paradox.ai") ||
		strings.Contains(probeLower, "mchire") ||
		(strings.Contains(probeLower, "olivia") && (strings.Contains(probeLower, "paradox") || strings.Contains(probeLower, "jobposting") || strings.Contains(probeLower, "__next_data__"))) ||
		(strings.Contains(probeLower, "paradox") && (strings.Contains(probeLower, "jobposting") || strings.Contains(probeLower, "careers")))
	if !isParadoxHost && !hasParadoxSig {
		return nil
	}

	if postings := b49JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if len(postings) == 1 {
			if jp, ok := b49JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
				return b49JobsBuildPostingResult(jp, baseURL, extractorID)
			}
		}
		var recs []map[string]any
		for _, p := range postings {
			if jp, ok := b49JobsNormalizeJobPostingLD(p, baseURL); ok {
				rec := map[string]any{"title": jp.Title}
				if jp.Company != "" {
					rec["company"] = jp.Company
				}
				if len(jp.Locations) > 0 {
					rec["location"] = strings.Join(jp.Locations, "; ")
				}
				if jp.EmploymentType != "" {
					rec["employmentType"] = jp.EmploymentType
				}
				if jp.DatePosted != "" {
					rec["datePosted"] = jp.DatePosted
				}
				if jp.URL != "" {
					rec["url"] = jp.URL
				}
				recs = append(recs, rec)
			}
		}
		if len(recs) > 0 {
			return b49JobsBuildListingsResult("Paradox Olivia Career Portal", baseURL, extractorID, recs, len(recs), nil)
		}
	}

	if nextData := waveCommonExtractNextDataObj(rawHTML); nextData != nil {
		if recs := b49JobsCollectJobArrayFromAny(nextData, baseURL, 0); len(recs) > 0 {
			return b49JobsBuildListingsResult("Paradox Olivia Career Portal", baseURL, extractorID, recs, len(recs), nil)
		}
	}

	doc := ParseHTMLDoc(rawHTML, b49JobsMaxHTMLBytes*2)
	if doc == nil || b49JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}
	var recs []map[string]any
	for _, card := range doc.Select(`[data-testid*="job"], .job-card, .job-item, li.job-listing`, 40) {
		var jt, ju string
		if a := card.First(`a`); a != nil {
			jt = b49JobsCleanJobTitle(a.Text())
			ju = waveCommonSafeHTTPSURL(b49JobsAttr(a, "href"), baseURL)
		}
		if jt == "" {
			if h := card.First(`h2, h3, .job-title`); h != nil {
				jt = b49JobsCleanJobTitle(h.Text())
			}
		}
		if jt == "" {
			continue
		}
		rec := map[string]any{"title": jt}
		if ju != "" {
			rec["url"] = ju
		}
		if loc := card.First(`.location, [data-testid*="location"]`); loc != nil {
			if lt := SanitizeSchemaPlainField(loc.Text(), 100); lt != "" {
				rec["location"] = lt
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		pageTitle := ""
		if tEl := doc.First("title"); tEl != nil {
			pageTitle = b49JobsCleanPageTitle(tEl.Text())
		}
		if pageTitle == "" {
			pageTitle = "Paradox Olivia Career Portal"
		}
		return b49JobsBuildListingsResult(pageTitle, baseURL, extractorID, recs, len(recs), nil)
	}
	return nil
}

// ── #230 Staffing ATS Pack (`staffing_ats_json` + `staffing_ats_pack_html`) ────────────────────

func b49JobsExtractStaffingATSPackHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	host := b49JobsHostLower(baseURL)
	isKnownHost := strings.Contains(host, "crelate.com") || strings.Contains(host, "jobdiva.com") || strings.Contains(host, "ceipal.com")
	if !isKnownHost &&
		!b49JobsContainsASCIIFold(rawHTML, "crelate") &&
		!b49JobsContainsASCIIFold(rawHTML, "jobdiva") &&
		!b49JobsContainsASCIIFold(rawHTML, "ceipal") {
		return nil
	}
	if postings := b49JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if len(postings) == 1 {
			if jp, ok := b49JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
				return b49JobsBuildPostingResult(jp, baseURL, extractorID)
			}
		}
		var recs []map[string]any
		for _, p := range postings {
			if jp, ok := b49JobsNormalizeJobPostingLD(p, baseURL); ok {
				rec := map[string]any{"title": jp.Title}
				if jp.Company != "" {
					rec["company"] = jp.Company
				}
				if len(jp.Locations) > 0 {
					rec["location"] = strings.Join(jp.Locations, "; ")
				}
				if jp.EmploymentType != "" {
					rec["employmentType"] = jp.EmploymentType
				}
				if jp.URL != "" {
					rec["url"] = jp.URL
				}
				recs = append(recs, rec)
			}
		}
		if len(recs) > 0 {
			return b49JobsBuildListingsResult("Staffing ATS Open Roles", baseURL, extractorID, recs, len(recs), nil)
		}
	}

	if nextData := waveCommonExtractNextDataObj(rawHTML); nextData != nil {
		if recs := b49JobsCollectJobArrayFromAny(nextData, baseURL, 0); len(recs) > 0 {
			return b49JobsBuildListingsResult("Staffing ATS Open Roles", baseURL, extractorID, recs, len(recs), nil)
		}
	}

	doc := ParseHTMLDoc(rawHTML, b49JobsMaxHTMLBytes*2)
	if doc == nil || b49JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}
	var recs []map[string]any
	for _, card := range doc.Select(`.portal-job, .job-listing, .job-item, .job-card, tr.job-row, #openjobs tr`, 50) {
		var jt, ju string
		if a := card.First(`a`); a != nil {
			jt = b49JobsCleanJobTitle(a.Text())
			ju = waveCommonSafeHTTPSURL(b49JobsAttr(a, "href"), baseURL)
		}
		if jt == "" {
			if h := card.First(`h2, h3, .job-title`); h != nil {
				jt = b49JobsCleanJobTitle(h.Text())
			}
		}
		if jt == "" {
			continue
		}
		rec := map[string]any{"title": jt}
		if ju != "" {
			rec["url"] = ju
		}
		if loc := card.First(`.location, .job-location`); loc != nil {
			if lt := SanitizeSchemaPlainField(loc.Text(), 100); lt != "" {
				rec["location"] = lt
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		return b49JobsBuildListingsResult("Staffing ATS Open Roles", baseURL, extractorID, recs, len(recs), nil)
	}
	if h1 := doc.First("h1"); h1 != nil {
		if jt := b49JobsCleanJobTitle(h1.Text()); jt != "" {
			if descEl := doc.First(`.job-description, [itemprop="description"], main`); descEl != nil {
				if desc := b49JobsRichText(descEl.OuterHTML(), baseURL, 14000); len(desc) >= 40 {
					return b49JobsBuildPostingResult(b49PostingNorm{
						Title:       jt,
						Description: desc,
						URL:         waveCommonSafeHTTPSURL(baseURL, baseURL),
					}, baseURL, extractorID)
				}
			}
		}
	}
	return nil
}

// ── #231 SMB ATS Full (`manatal_jobs_json`, `smb_ats_json`, `smb_ats_full_html`) ──────────────

func b49JobsExtractSMBAtsFullHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if postings := b49JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if len(postings) == 1 {
			if jp, ok := b49JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
				return b49JobsBuildPostingResult(jp, baseURL, extractorID)
			}
		}
		var recs []map[string]any
		for _, p := range postings {
			if jp, ok := b49JobsNormalizeJobPostingLD(p, baseURL); ok {
				rec := map[string]any{"title": jp.Title}
				if jp.Company != "" {
					rec["company"] = jp.Company
				}
				if len(jp.Locations) > 0 {
					rec["location"] = strings.Join(jp.Locations, "; ")
				}
				if jp.EmploymentType != "" {
					rec["employmentType"] = jp.EmploymentType
				}
				if jp.URL != "" {
					rec["url"] = jp.URL
				}
				recs = append(recs, rec)
			}
		}
		if len(recs) > 0 {
			return b49JobsBuildListingsResult("Open Positions", baseURL, extractorID, recs, len(recs), nil)
		}
	}
	doc := ParseHTMLDoc(rawHTML, b49JobsMaxHTMLBytes*2)
	if doc == nil || b49JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}
	var recs []map[string]any
	for _, card := range doc.Select(`.job-list-item, .vacancy-item, .job-opening, li.job, tr.jobRow`, 50) {
		var jt, ju string
		if a := card.First(`a`); a != nil {
			jt = b49JobsCleanJobTitle(a.Text())
			ju = waveCommonSafeHTTPSURL(b49JobsAttr(a, "href"), baseURL)
		}
		if jt == "" {
			continue
		}
		rec := map[string]any{"title": jt}
		if ju != "" {
			rec["url"] = ju
		}
		if loc := card.First(`.location, .job-location`); loc != nil {
			if lt := SanitizeSchemaPlainField(loc.Text(), 100); lt != "" {
				rec["location"] = lt
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		return b49JobsBuildListingsResult("Open Positions", baseURL, extractorID, recs, len(recs), nil)
	}
	if h1 := doc.First("h1"); h1 != nil {
		if jt := b49JobsCleanJobTitle(h1.Text()); jt != "" {
			if descEl := doc.First(`.job-description, [itemprop="description"], main`); descEl != nil {
				if desc := b49JobsRichText(descEl.OuterHTML(), baseURL, 14000); len(desc) >= 40 {
					return b49JobsBuildPostingResult(b49PostingNorm{
						Title:       jt,
						Description: desc,
						URL:         waveCommonSafeHTTPSURL(baseURL, baseURL),
					}, baseURL, extractorID)
				}
			}
		}
	}
	return nil
}

// ── #232 Education Job Boards (`edu_job_boards_html`) ──────────────────────────────────────────

func b49JobsExtractEduJobBoardsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if postings := b49JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if len(postings) == 1 {
			if jp, ok := b49JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
				return b49JobsBuildPostingResult(jp, baseURL, extractorID)
			}
		}
		var recs []map[string]any
		for _, p := range postings {
			if jp, ok := b49JobsNormalizeJobPostingLD(p, baseURL); ok {
				rec := map[string]any{"title": jp.Title}
				if jp.Company != "" {
					rec["company"] = jp.Company
				}
				if len(jp.Locations) > 0 {
					rec["location"] = strings.Join(jp.Locations, "; ")
				}
				if jp.EmploymentType != "" {
					rec["employmentType"] = jp.EmploymentType
				}
				if jp.DatePosted != "" {
					rec["datePosted"] = jp.DatePosted
				}
				if jp.URL != "" {
					rec["url"] = jp.URL
				}
				recs = append(recs, rec)
			}
		}
		if len(recs) > 0 {
			return b49JobsBuildListingsResult("Education Job Board", baseURL, extractorID, recs, len(recs), nil)
		}
	}

	doc := ParseHTMLDoc(rawHTML, b49JobsMaxHTMLBytes*2)
	if doc == nil || b49JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}

	// Reject unhydrated EdJoin / K12JobSpot CSR Underscore templates (`<%- item.postingID %>` with no real jobs)
	var recs []map[string]any
	for _, card := range doc.Select(`.lister__item, .job-listing, .job-card, .posting-card, .job-row, table.jobs tr`, 50) {
		txt := card.Text()
		if strings.Contains(txt, "<%-") || strings.Contains(txt, "<%=") {
			continue
		}
		var jt, ju string
		if a := card.First(`a.lister__view-details, h3 a, h2 a, a.job-title, a`); a != nil {
			jt = b49JobsCleanJobTitle(a.Text())
			ju = waveCommonSafeHTTPSURL(b49JobsAttr(a, "href"), baseURL)
		}
		if jt == "" {
			if h := card.First(`h2, h3, .job-title`); h != nil {
				jt = b49JobsCleanJobTitle(h.Text())
			}
		}
		if jt == "" || strings.Contains(jt, "<%") {
			continue
		}
		rec := map[string]any{"title": jt}
		if ju != "" {
			rec["url"] = ju
		}
		if org := card.First(`.lister__meta-item--recruiter, .employer, .district-name, .company`); org != nil {
			if ot := SanitizeSchemaPlainField(org.Text(), 100); ot != "" && !strings.Contains(ot, "<%") {
				rec["company"] = ot
			}
		}
		if loc := card.First(`.lister__meta-item--location, .location, .job-location`); loc != nil {
			if lt := SanitizeSchemaPlainField(loc.Text(), 100); lt != "" && !strings.Contains(lt, "<%") {
				rec["location"] = lt
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		pageTitle := ""
		if tEl := doc.First("title"); tEl != nil {
			pageTitle = b49JobsCleanPageTitle(tEl.Text())
		}
		if pageTitle == "" {
			pageTitle = "Education Job Board"
		}
		return b49JobsBuildListingsResult(pageTitle, baseURL, extractorID, recs, len(recs), nil)
	}

	// Single posting DOM fallback (Chronicle / HigherEdJobs / K12JobSpot / EdJoin detail page)
	if h1 := doc.First("h1"); h1 != nil {
		if jt := b49JobsCleanJobTitle(h1.Text()); jt != "" && !strings.Contains(jt, "<%") {
			for _, sel := range []string{`.mds-prose`, `#jobDesc`, `.job-description`, `[itemprop="description"]`, `main`} {
				if el := doc.First(sel); el != nil {
					desc := b49JobsRichText(el.OuterHTML(), baseURL, 14000)
					if len(desc) >= 40 && !strings.Contains(desc, "<%- item.") {
						return b49JobsBuildPostingResult(b49PostingNorm{
							Title:       jt,
							Description: desc,
							URL:         waveCommonSafeHTTPSURL(baseURL, baseURL),
						}, baseURL, extractorID)
					}
				}
			}
		}
	}
	return nil
}

// ── #233 Healthcare Careers (`healthcare_careers_html`) ────────────────────────────────────────

func b49JobsExtractHealthcareCareersHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	host := b49JobsHostLower(baseURL)
	if host == "careers.symplr.com" {
		return nil
	}
	isKnownHost := strings.Contains(host, "healthcaresource.com") || host == "www.symplr.com" || host == "symplr.com"
	if !isKnownHost {
		// Never hijack Paradox Olivia career portals or arbitrary hosts with a stray symplr/healthcaresource mention.
		if strings.Contains(host, "paradox.ai") ||
			strings.Contains(host, "mchire.com") ||
			b49JobsContainsASCIIFold(rawHTML, "paradox.ai") ||
			b49JobsContainsASCIIFold(rawHTML, "olivia.js") ||
			b49JobsContainsASCIIFold(rawHTML, "mchire") ||
			(b49JobsContainsASCIIFold(rawHTML, "olivia") && (b49JobsContainsASCIIFold(rawHTML, "paradox") || b49JobsContainsASCIIFold(rawHTML, "__next_data__"))) {
			return nil
		}
		hasPortalDomainRef := b49JobsContainsASCIIFold(rawHTML, "healthcaresource.com") ||
			b49JobsContainsASCIIFold(rawHTML, "symplr.com/")
		hasVendorWord := b49JobsContainsASCIIFold(rawHTML, "healthcaresource") ||
			b49JobsContainsASCIIFold(rawHTML, "symplr")
		hasPortalDOMSig := b49JobsContainsASCIIFold(rawHTML, `id="jobtitle"`) ||
			b49JobsContainsASCIIFold(rawHTML, `id='jobtitle'`) ||
			b49JobsContainsASCIIFold(rawHTML, `id="jobdescription"`) ||
			b49JobsContainsASCIIFold(rawHTML, `id='jobdescription'`) ||
			b49JobsContainsASCIIFold(rawHTML, "jobrow") ||
			b49JobsContainsASCIIFold(rawHTML, "hc-careers") ||
			b49JobsContainsASCIIFold(rawHTML, "symplr-careers") ||
			b49JobsContainsASCIIFold(rawHTML, "symplr talent")
		if !hasPortalDomainRef && !(hasVendorWord && hasPortalDOMSig) {
			return nil
		}
	}
	if postings := b49JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if len(postings) == 1 {
			if jp, ok := b49JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
				return b49JobsBuildPostingResult(jp, baseURL, extractorID)
			}
		}
		var recs []map[string]any
		for _, p := range postings {
			if jp, ok := b49JobsNormalizeJobPostingLD(p, baseURL); ok {
				rec := map[string]any{"title": jp.Title}
				if jp.Company != "" {
					rec["company"] = jp.Company
				}
				if len(jp.Locations) > 0 {
					rec["location"] = strings.Join(jp.Locations, "; ")
				}
				if jp.EmploymentType != "" {
					rec["employmentType"] = jp.EmploymentType
				}
				if jp.URL != "" {
					rec["url"] = jp.URL
				}
				recs = append(recs, rec)
			}
		}
		if len(recs) > 0 {
			return b49JobsBuildListingsResult("Healthcare Career Portal", baseURL, extractorID, recs, len(recs), nil)
		}
	}

	doc := ParseHTMLDoc(rawHTML, b49JobsMaxHTMLBytes*2)
	if doc == nil || b49JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}
	var recs []map[string]any
	for _, card := range doc.Select(`.job-posting, .job-listing, .job-card, tr.jobRow, li.job-item`, 50) {
		var jt, ju string
		if a := card.First(`a`); a != nil {
			jt = b49JobsCleanJobTitle(a.Text())
			ju = waveCommonSafeHTTPSURL(b49JobsAttr(a, "href"), baseURL)
		}
		if jt == "" {
			if h := card.First(`h2, h3, .job-title, #jobTitle`); h != nil {
				jt = b49JobsCleanJobTitle(h.Text())
			}
		}
		if jt == "" {
			continue
		}
		rec := map[string]any{"title": jt}
		if ju != "" {
			rec["url"] = ju
		}
		if loc := card.First(`.location, .job-location`); loc != nil {
			if lt := SanitizeSchemaPlainField(loc.Text(), 100); lt != "" {
				rec["location"] = lt
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		return b49JobsBuildListingsResult("Healthcare Career Portal", baseURL, extractorID, recs, len(recs), nil)
	}

	var h1Title string
	for _, sel := range []string{`#jobTitle`, `.job-title`, `h1`} {
		if el := doc.First(sel); el != nil {
			if cand := b49JobsCleanJobTitle(el.Text()); cand != "" {
				h1Title = cand
				break
			}
		}
	}
	if h1Title != "" {
		for _, sel := range []string{`#jobDescription`, `.job-description`, `[itemprop="description"]`, `main`} {
			if el := doc.First(sel); el != nil {
				if desc := b49JobsRichText(el.OuterHTML(), baseURL, 14000); len(desc) >= 40 {
					return b49JobsBuildPostingResult(b49PostingNorm{
						Title:       h1Title,
						Description: desc,
						URL:         waveCommonSafeHTTPSURL(baseURL, baseURL),
					}, baseURL, extractorID)
				}
			}
		}
	}
	return nil
}
