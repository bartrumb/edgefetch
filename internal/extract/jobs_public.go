package extract

import (
	"fmt"
	stdhtml "html"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/htmlquote"
)

const (
	jobsPublicMaxRecords   = 25
	jobsPublicMaxJSONBytes = maxSiteJSONBytes
	jobsPublicMaxHTMLBytes = 512 * 1024
)

var (
	jobsPublicRxJobPostingTok = newLazyRegexp(`(?i)JobPosting`)

	jobsPublicTitleOpts = negativeTitleOpts{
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
	jobsPublicNegShellOpts = negativeShellOpts{
		AllowEmptyRawHTML: true,
		CheckH1Negative:   true,
		SPAShellMaxBytes:  -1,
		URL: negativeURLOpts{
			SkipDefault404AndMaint: true,
			ExtraURLSubstrings: []string{
				"/404", "/not-found", "/notfound", "/error", "/maintenance",
				"/public/disabledportal", "404.homerun.co", "disabled=1",
				"/users/sign_in", "/cdn-cgi/", "_incapsula_resource",
			},
		},
		Title: jobsPublicTitleOpts,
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
				if txt != "" && commonIsNegativeTitle(txt, &jobsPublicTitleOpts) {
					return true
				}
			}
			for _, h := range doc.Select("h1", 4) {
				txt := strings.TrimSpace(SanitizeSchemaPlainField(h.Text(), 220))
				if txt != "" && commonIsNegativeTitle(txt, &jobsPublicTitleOpts) {
					return true
				}
			}
			return false
		},
	}
)

// jobsPublicDSLV2HTMLModes maps each HTML mode that moved to DSL v2 (batch 49) to the adapter whose spec runs it.
var jobsPublicDSLV2HTMLModes = map[string]string{
	"neogov_html":             "neogov",
	"bullhorn_portal_html":    "bullhorn-career-portal",
	"paradox_olivia_html":     "paradox-olivia",
	"staffing_ats_pack_html":  "staffing-ats-pack",
	"smb_ats_full_html":       "smb-ats-full",
	"edu_job_boards_html":     "edu-job-boards",
	"healthcare_careers_html": "healthcare-careers",
}

// registerBuiltinHTMLModesJobsPublic registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesJobsPublic() {
	registerExternalHTMLModeLazyBuiltin("taleo_full_html", func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
		return JobsPublicRunHTML("taleo_full_html", rawHTML, baseURL, extractorID)
	})
	registerDSLV2DispatchHTMLModes(jobsPublicDSLV2HTMLModes)
}

// IsJobsPublicJSONMode reports whether mode is handled by Category C Public-Sector & Staffing Jobs JSON formatters (#226-#233).
func IsJobsPublicJSONMode(mode string) bool {
	switch mode {
	case "neogov_json",
		"bullhorn_joborder_json",
		"staffing_ats_json",
		"manatal_jobs_json",
		"smb_ats_json":
		return true
	default:
		return false
	}
}

// FormatJobsPublicJSONDoc formats a Category C JSON payload into a DeclarativeFormattedDoc. Every mode was
// migrated to its adapter's `dslV2` twin route (DSL v2 batch 8); the names stay registered so packs and older
// manifests that still say `uses: legacy/<mode>` keep loading and produce the adapter route's output.
func FormatJobsPublicJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsJobsPublicJSONMode(mode) {
		return nil, false
	}
	if len(raw) == 0 || len(raw) > jobsPublicMaxJSONBytes {
		return nil, false
	}
	trimmed := []byte(strings.TrimSpace(strings.TrimPrefix(string(raw), "\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	switch mode {
	case "neogov_json":
		return formatAdapterDSLV2CompanionJSON("neogov", trimmed, origURL)
	case "bullhorn_joborder_json":
		return formatAdapterDSLV2CompanionJSONParams("bullhorn-career-portal", trimmed, origURL, params)
	case "staffing_ats_json":
		return formatAdapterDSLV2CompanionJSON("staffing-ats-pack", trimmed, origURL)
	case "manatal_jobs_json":
		return formatAdapterDSLV2CompanionJSONParams("smb-ats-full", trimmed, origURL, params)
	default: // smb_ats_json: the Freshteam / Zoho route comes after the two Manatal routes.
		return formatAdapterDSLV2PickRouteJSON("smb-ats-full", dslV2RouteHasTwinID("smb-ats-full-json"), trimmed, origURL, params)
	}
}

// JobsPublicRunHTML executes a Category C HTML extractor and returns a DeclarativePostFetchResult.
func JobsPublicRunHTML(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	if adapterID := jobsPublicDSLV2HTMLModes[mode]; adapterID != "" {
		return dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, baseURL, nil, extractorID)
	}
	if mode != "taleo_full_html" || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > jobsPublicMaxHTMLBytes*4 {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, jobsPublicMaxHTMLBytes*4)
	}
	if commonHasNegativeShell("", rawHTML, "", baseURL, &jobsPublicNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = "taleo-full"
	}
	res := jobsPublicExtractTaleoHTML(rawHTML, baseURL, extractorID)
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if res.Title != "" && jobsPublicIsGenericHeading(res.Title) {
		res.Title = ""
	}
	return res
}

// ── Shared Helpers ──────────────────────────────────────────────────────────────────────────────

func jobsPublicAttr(n *HTMLNode, name string) string {
	if n == nil {
		return ""
	}
	v, _ := n.Attr(name)
	return v
}

func jobsPublicContainsASCIIFold(haystack, needle string) bool {
	return indexFoldASCIIExtract(haystack, needle) >= 0
}

func jobsPublicHostLower(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

func jobsPublicIsGenericHeading(raw string) bool {
	clean := strings.TrimSpace(stripTagsInlineLinear(raw))
	if clean == "" {
		return true
	}
	return commonIsGenericTitle(clean, &jobsPublicTitleOpts)
}

func jobsPublicCleanJobTitle(raw string) string {
	clean := strings.TrimSpace(SanitizeSchemaPlainField(stripTagsInlineLinear(raw), 240))
	if clean == "" || jobsPublicIsGenericHeading(clean) {
		return ""
	}
	return clean
}

func jobsPublicPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func jobsPublicFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func jobsPublicIntPtr(n int) *int {
	v := n
	return &v
}

func jobsPublicBoolPtr(b bool) *bool {
	v := b
	return &v
}

func jobsPublicMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func jobsPublicSlice(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return nil
}

func jobsPublicNormalizeDate(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if ymd, ok := commonMatchISODatePrefix(s, false); ok {
		return ymd
	}
	if mm, dd, yyyy, _, ok := commonParseUSSlashDate(s, false); ok {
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

func jobsPublicEscapeMDCell(s string) string {
	clean := SanitizeSchemaPlainField(s, 180)
	clean = strings.ReplaceAll(clean, "|", "\\|")
	clean = strings.ReplaceAll(clean, "\n", " ")
	clean = strings.ReplaceAll(clean, "\r", " ")
	return strings.TrimSpace(clean)
}

func jobsPublicLinearHTMLToText(rawHTMLOrText string, maxChars int) string {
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
			} else if (ch == '"' || ch == '\'') && htmlquote.OpensValue(trimmed, cur) {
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

func jobsPublicRichText(rawHTMLOrText string, baseURL string, maxChars int) string {
	trimmed := strings.TrimSpace(rawHTMLOrText)
	if trimmed == "" {
		return ""
	}
	if commonHasHTMLTagProbe(trimmed) {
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

func jobsPublicDedupLinks(links []string, limit int) []string {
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

func jobsPublicIsEmptySPAShell(rawHTML string, doc *HTMLDoc) bool {
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	if jobsPublicContainsASCIIFold(probe, "jobposting") {
		return false
	}
	hasSPAContainer := jobsPublicContainsASCIIFold(probe, `id="root"`) ||
		jobsPublicContainsASCIIFold(probe, `id="app"`) ||
		jobsPublicContainsASCIIFold(probe, `id="__next"`) ||
		jobsPublicContainsASCIIFold(probe, `<app-root`)
	if !hasSPAContainer || doc == nil {
		return false
	}
	if len(rawHTML) > len(probe) && jobsPublicRxJobPostingTok.MatchString(rawHTML) {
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

func jobsPublicExtractJobPostingLDs(rawHTML string) []map[string]any {
	all := commonExtractJSONLDObjects(rawHTML, 60, jobsPublicRxJobPostingTok.MatchString, true)
	var postings []map[string]any
	for _, obj := range all {
		if strings.Contains(strings.ToLower(jsonLDTypeStringDeclHTML(obj)), "jobposting") {
			postings = append(postings, obj)
		}
	}
	return postings
}

type jobPostingNorm struct {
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

func jobsPublicNormalizeJobPostingLD(obj map[string]any, baseURL string) (jobPostingNorm, bool) {
	var out jobPostingNorm
	if obj == nil {
		return out, false
	}
	out.Title = jobsPublicCleanJobTitle(jobsPublicPlain(caseInsensitiveField(obj, "title"), 220))
	if out.Title == "" {
		out.Title = jobsPublicCleanJobTitle(jobsPublicPlain(caseInsensitiveField(obj, "name"), 220))
	}
	if out.Title == "" {
		return out, false
	}
	switch org := caseInsensitiveField(obj, "hiringOrganization").(type) {
	case string:
		cand := jobsPublicPlain(org, 140)
		if !jobsPublicIsGenericHeading(cand) {
			out.Company = cand
		}
	case map[string]any:
		cand := jobsPublicPlain(caseInsensitiveField(org, "name"), 140)
		if !jobsPublicIsGenericHeading(cand) {
			out.Company = cand
		}
	}
	if strings.EqualFold(jobsPublicPlain(caseInsensitiveField(obj, "jobLocationType"), 40), "TELECOMMUTE") {
		out.Remote = true
	}
	rawLocVal := caseInsensitiveField(obj, "jobLocation")
	var rawLocs []any
	if arr := jobsPublicSlice(rawLocVal); len(arr) > 0 {
		rawLocs = arr
	} else if rawLocVal != nil {
		rawLocs = []any{rawLocVal}
	}
	seenLoc := make(map[string]bool)
	for _, rl := range rawLocs {
		switch lv := rl.(type) {
		case string:
			c := jobsPublicPlain(lv, 120)
			if c != "" && !seenLoc[c] {
				seenLoc[c] = true
				out.Locations = append(out.Locations, c)
			}
		case map[string]any:
			addr := lv
			if sub := jobsPublicMap(caseInsensitiveField(lv, "address")); sub != nil {
				addr = sub
			}
			var parts []string
			for _, k := range []string{"addressLocality", "addressRegion", "addressCountry"} {
				if p := jobsPublicPlain(caseInsensitiveField(addr, k), 60); p != "" {
					parts = append(parts, p)
				}
			}
			locStr := strings.Join(parts, ", ")
			if locStr == "" {
				locStr = jobsPublicPlain(caseInsensitiveField(lv, "name"), 120)
			}
			if locStr != "" && !seenLoc[locStr] {
				seenLoc[locStr] = true
				out.Locations = append(out.Locations, locStr)
			}
		}
	}
	if sal := jobsPublicFormatBaseSalary(caseInsensitiveField(obj, "baseSalary")); sal != "" {
		out.Salary = sal
	}
	switch et := caseInsensitiveField(obj, "employmentType").(type) {
	case string:
		out.EmploymentType = jobsPublicPlain(et, 80)
	case []any:
		var ets []string
		for _, item := range et {
			if s := jobsPublicPlain(item, 40); s != "" {
				ets = append(ets, s)
			}
		}
		out.EmploymentType = strings.Join(ets, ", ")
	}
	out.DatePosted = jobsPublicNormalizeDate(jobsPublicPlain(caseInsensitiveField(obj, "datePosted"), 40))
	out.ValidThrough = jobsPublicNormalizeDate(jobsPublicPlain(caseInsensitiveField(obj, "validThrough"), 40))
	out.URL = commonSafeHTTPSURL(jobsPublicPlain(caseInsensitiveField(obj, "url"), 500), baseURL)
	if descRaw := jsonScalarToString(caseInsensitiveField(obj, "description")); descRaw != "" {
		out.Description = jobsPublicLinearHTMLToText(descRaw, 16000)
	}
	return out, true
}

func jobsPublicFormatBaseSalary(v any) string {
	m := jobsPublicMap(v)
	if m == nil {
		return ""
	}
	cur := jobsPublicPlain(caseInsensitiveField(m, "currency"), 8)
	val := jobsPublicMap(caseInsensitiveField(m, "value"))
	if val == nil {
		val = m
	}
	minV := jobsPublicPlain(caseInsensitiveField(val, "minValue"), 24)
	maxV := jobsPublicPlain(caseInsensitiveField(val, "maxValue"), 24)
	exactV := jobsPublicPlain(caseInsensitiveField(val, "value"), 24)
	unit := jobsPublicPlain(caseInsensitiveField(val, "unitText"), 20)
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

func jobsPublicBuildPostingResult(jp jobPostingNorm, baseURL, extractorID string) *DeclarativePostFetchResult {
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
	applyLink := jobsPublicFirstNonEmpty(jp.URL, commonSafeHTTPSURL(baseURL, baseURL))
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
		Links:         jobsPublicDedupLinks([]string{applyLink}, 10),
		Records:       []map[string]any{rec},
		Total:         jobsPublicIntPtr(1),
		Returned:      jobsPublicIntPtr(1),
		Truncated:     jobsPublicBoolPtr(false),
	}
}

func jobsPublicBuildListingsResult(title, baseURL, extractorID string, recs []map[string]any, total int, links []string) *DeclarativePostFetchResult {
	if len(recs) == 0 {
		return nil
	}
	if total < len(recs) {
		total = len(recs)
	}
	truncated := len(recs) > jobsPublicMaxRecords || total > jobsPublicMaxRecords
	if len(recs) > jobsPublicMaxRecords {
		recs = recs[:jobsPublicMaxRecords]
	}
	cleanTitle := jobsPublicCleanJobTitle(title)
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
		rTitle := jobsPublicEscapeMDCell(jobsPublicPlain(r["title"], 140))
		if rTitle == "" {
			rTitle = "Open Role"
		}
		rURL := commonSafeHTTPSURL(jobsPublicPlain(r["url"], 500), baseURL)
		roleCell := rTitle
		if rURL != "" {
			roleCell = "[" + rTitle + "](" + rURL + ")"
			collectedLinks = append(collectedLinks, rURL)
		}
		org := jobsPublicEscapeMDCell(jobsPublicFirstNonEmpty(jobsPublicPlain(r["company"], 100), jobsPublicPlain(r["department"], 100), "-"))
		loc := jobsPublicEscapeMDCell(jobsPublicFirstNonEmpty(jobsPublicPlain(r["location"], 100), "-"))
		emp := jobsPublicEscapeMDCell(jobsPublicFirstNonEmpty(jobsPublicPlain(r["employmentType"], 60), "-"))
		posted := jobsPublicEscapeMDCell(jobsPublicFirstNonEmpty(jobsPublicPlain(r["datePosted"], 32), "-"))
		lines = append(lines, fmt.Sprintf("| %s | %s | %s | %s | %s |", roleCell, org, loc, emp, posted))
	}
	res := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       cleanTitle,
		Markdown:    strings.Join(lines, "\n"),
		Links:       jobsPublicDedupLinks(collectedLinks, 30),
		Records:     recs,
		Total:       jobsPublicIntPtr(total),
		Returned:    jobsPublicIntPtr(len(recs)),
		Truncated:   jobsPublicBoolPtr(truncated),
	}
	if truncated {
		res.NextCursor = strconv.Itoa(len(recs))
	}
	return res
}

// ── #226 NeoGov (`neogov_json` + `neogov_html`) ────────────────────────────────────────────────

// ── #227 Bullhorn Career Portal (`bullhorn_joborder_json` + `bullhorn_portal_html`) ───────────────

// ── #228 Oracle Taleo (`taleo_full_html` SSR FreeMarker fallback) ──────────────────────────────

func jobsPublicExtractTaleoHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	host := jobsPublicHostLower(baseURL)
	if !strings.Contains(host, "taleo.net") &&
		!jobsPublicContainsASCIIFold(baseURL, "/careersection/") &&
		!jobsPublicContainsASCIIFold(rawHTML, "taleo") &&
		!jobsPublicContainsASCIIFold(rawHTML, "careersection") &&
		!jobsPublicContainsASCIIFold(rawHTML, "requisitionlist") &&
		!jobsPublicContainsASCIIFold(rawHTML, "jobposting") &&
		!jobsPublicContainsASCIIFold(rawHTML, "ftllist") {
		return nil
	}
	if postings := jobsPublicExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if jp, ok := jobsPublicNormalizeJobPostingLD(postings[0], baseURL); ok {
			return jobsPublicBuildPostingResult(jp, baseURL, extractorID)
		}
	}
	if fillRes := jobsPublicExtractTaleoFillList(rawHTML, baseURL, extractorID); fillRes != nil {
		return fillRes
	}
	doc := ParseHTMLDoc(rawHTML, jobsPublicMaxHTMLBytes*2)
	if doc == nil || jobsPublicIsEmptySPAShell(rawHTML, doc) {
		return nil
	}

	// Taleo FreeMarker job listing table / list (`.ftllist`, `#requisitionListInterface`, `span.titlelink a`)
	var recs []map[string]any
	for _, row := range doc.Select(`#requisitionListInterface tr.ftlrow, .ftllist tr, li.job-item, div.requisition`, 50) {
		var jt, ju string
		if a := row.First(`span.titlelink a, a.titlelink, h2 a, h3 a, a`); a != nil {
			jt = jobsPublicCleanJobTitle(a.Text())
			ju = commonSafeHTTPSURL(jobsPublicAttr(a, "href"), baseURL)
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
			if pt := jobsPublicNormalizeDate(SanitizeSchemaPlainField(pd.Text(), 40)); pt != "" {
				rec["datePosted"] = pt
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		host := jobsPublicHostLower(baseURL)
		boardTitle := "Oracle Taleo Career Section"
		if host != "" {
			boardTitle = "Oracle Taleo Career Section — " + host
		}
		return jobsPublicBuildListingsResult(boardTitle, baseURL, extractorID, recs, len(recs), nil)
	}

	// Taleo jobdetail.ftl page
	var reqTitle string
	for _, sel := range []string{`span#requisitionDescriptionInterface\.reqTitleLinkAction\.row1`, `h1.titlepage`, `.editablesection h1`, `h1`} {
		if el := doc.First(sel); el != nil {
			if cand := jobsPublicCleanJobTitle(el.Text()); cand != "" {
				reqTitle = cand
				break
			}
		}
	}
	if reqTitle != "" {
		var descMD string
		for _, sel := range []string{`#requisitionDescriptionInterface\.ID1458\.row1`, `.mastercontentpanel3`, `.contentlinepanel`, `main`} {
			if el := doc.First(sel); el != nil {
				cand := jobsPublicRichText(el.OuterHTML(), baseURL, 14000)
				if len(cand) >= 40 {
					descMD = cand
					break
				}
			}
		}
		if descMD != "" {
			return jobsPublicBuildPostingResult(jobPostingNorm{
				Title:       reqTitle,
				Description: descMD,
				URL:         commonSafeHTTPSURL(baseURL, baseURL),
			}, baseURL, extractorID)
		}
	}
	return nil
}

func jobsPublicIsASCIIDigits(s string) bool {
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

func jobsPublicExtractFillListArgs(rawHTML, ifaceMarker, listMarker string) []string {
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

func jobsPublicTaleoCareerSectionPrefix(baseURL string) string {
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

func jobsPublicExtractTaleoFillList(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !strings.Contains(rawHTML, "fillList(") {
		return nil
	}
	if args := jobsPublicExtractFillListArgs(rawHTML, "fillList('requisitionDescriptionInterface'", "'descRequisition'"); len(args) >= 12 {
		var title string
		if len(args) > 9 {
			title = jobsPublicCleanJobTitle(args[9])
		}
		if title == "" {
			for _, a := range args {
				if strings.HasPrefix(a, "Submission for the position: ") {
					cand := strings.TrimPrefix(a, "Submission for the position: ")
					if cut := strings.Index(cand, " - (Job Number:"); cut > 0 {
						cand = cand[:cut]
					}
					if t := jobsPublicCleanJobTitle(cand); t != "" {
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
			if txt := jobsPublicLinearHTMLToText(frag, 12000); txt != "" {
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
				if d := jobsPublicNormalizeDate(a); d != "" {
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
			return jobsPublicBuildPostingResult(jobPostingNorm{
				Title:        title,
				Salary:       salary,
				DatePosted:   datePosted,
				ValidThrough: validThrough,
				URL:          commonSafeHTTPSURL(baseURL, baseURL),
				Description:  strings.Join(blocks, "\n\n"),
			}, baseURL, extractorID)
		}
	}

	if args := jobsPublicExtractFillListArgs(rawHTML, "fillList('requisitionListInterface'", "'listRequisition'"); len(args) >= 12 {
		csPrefix := jobsPublicTaleoCareerSectionPrefix(baseURL)
		bu, _ := url.Parse(baseURL)
		var recs []map[string]any
		seenJob := make(map[string]bool)
		for i := 0; i+11 < len(args); i++ {
			jobID := strings.TrimSpace(args[i])
			if len(jobID) < 3 || len(jobID) > 16 || !jobsPublicIsASCIIDigits(jobID) {
				continue
			}
			if strings.TrimSpace(args[i+2]) != jobID || strings.TrimSpace(args[i+1]) == "" || args[i+1] != args[i+3] {
				continue
			}
			if seenJob[jobID] {
				continue
			}
			jt := jobsPublicCleanJobTitle(args[i+1])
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
					if d := jobsPublicNormalizeDate(args[k]); d != "" {
						rec["datePosted"] = d
						continue
					}
				}
				if rec["salary"] == nil && strings.Contains(args[k], "$") && len(args[k]) <= 60 {
					rec["salary"] = SanitizeSchemaPlainField(args[k], 60)
				}
			}
			recs = append(recs, rec)
			if len(recs) >= jobsPublicMaxRecords {
				break
			}
		}
		if len(recs) > 0 {
			host := jobsPublicHostLower(baseURL)
			boardTitle := "Oracle Taleo Career Section"
			if host != "" {
				boardTitle = "Oracle Taleo Career Section — " + host
			}
			return jobsPublicBuildListingsResult(boardTitle, baseURL, extractorID, recs, len(recs), nil)
		}
	}
	return nil
}

// ── #229 Paradox Olivia (`paradox_olivia_html`) ────────────────────────────────────────────────

// ── #230 Staffing ATS Pack (`staffing_ats_json` + `staffing_ats_pack_html`) ────────────────────

// ── #231 SMB ATS Full (`manatal_jobs_json`, `smb_ats_json`, `smb_ats_full_html`) ──────────────

// ── #232 Education Job Boards (`edu_job_boards_html`) ──────────────────────────────────────────

// ── #233 Healthcare Careers (`healthcare_careers_html`) ────────────────────────────────────────
