package extract

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/htmlquote"
)

const (
	wave3JobsMaxRecords   = 25
	wave3JobsMaxJSONBytes = maxSiteJSONBytes
	wave3JobsMaxHTMLBytes = 512 * 1024
)

var (
	wave3JobsRxJobPostingTok = newLazyRegexp(`(?i)JobPosting`)

	wave3JobsTitleOpts = waveNegativeTitleOpts{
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
	wave3JobsNegShellOpts = waveNegativeShellOpts{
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
		Title: wave3JobsTitleOpts,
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
				if txt != "" && waveCommonIsNegativeTitle(txt, &wave3JobsTitleOpts) {
					return true
				}
			}
			for _, h := range doc.Select("h1", 4) {
				txt := strings.TrimSpace(SanitizeSchemaPlainField(h.Text(), 220))
				if txt != "" && waveCommonIsNegativeTitle(txt, &wave3JobsTitleOpts) {
					return true
				}
			}
			return false
		},
	}
)

// wave3JobsDSLV2HTMLModes maps each HTML mode that moved to DSL v2 (batch 49) to the adapter whose spec runs it.
var wave3JobsDSLV2HTMLModes = map[string]string{
	"neogov_html":             "neogov",
	"bullhorn_portal_html":    "bullhorn-career-portal",
	"paradox_olivia_html":     "paradox-olivia",
	"staffing_ats_pack_html":  "staffing-ats-pack",
	"smb_ats_full_html":       "smb-ats-full",
	"edu_job_boards_html":     "edu-job-boards",
	"healthcare_careers_html": "healthcare-careers",
}

// registerBuiltinHTMLModesWave3JobsPublic registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3JobsPublic() {
	registerExternalHTMLModeLazyBuiltin("taleo_full_html", func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
		return Wave3JobsPublicRunHTML("taleo_full_html", rawHTML, baseURL, extractorID)
	})
	registerDSLV2DispatchHTMLModes(wave3JobsDSLV2HTMLModes)
}

// IsWave3JobsPublicJSONMode reports whether mode is handled by Category C Public-Sector & Staffing Jobs JSON formatters (#226-#233).
func IsWave3JobsPublicJSONMode(mode string) bool {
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

// FormatWave3JobsPublicJSONDoc formats a Category C JSON payload into a DeclarativeFormattedDoc. Every mode was
// migrated to its adapter's `dslV2` twin route (DSL v2 batch 8); the names stay registered so packs and older
// manifests that still say `uses: legacy/<mode>` keep loading and produce the adapter route's output.
func FormatWave3JobsPublicJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3JobsPublicJSONMode(mode) {
		return nil, false
	}
	if len(raw) == 0 || len(raw) > wave3JobsMaxJSONBytes {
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

// FormatWave3JobsPublicJSONMode formats a Category C JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3JobsPublicJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3JobsPublicJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave3JobsPublicHTMLMode reports whether mode is handled by Category C Public-Sector & Staffing Jobs HTML extractors (#226-#233).
func IsWave3JobsPublicHTMLMode(mode string) bool {
	return mode == "taleo_full_html" || wave3JobsDSLV2HTMLModes[mode] != ""
}

// Wave3JobsPublicRunHTML executes a Category C HTML extractor and returns a DeclarativePostFetchResult.
func Wave3JobsPublicRunHTML(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	if adapterID := wave3JobsDSLV2HTMLModes[mode]; adapterID != "" {
		return dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, baseURL, nil, extractorID)
	}
	if mode != "taleo_full_html" || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > wave3JobsMaxHTMLBytes*4 {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3JobsMaxHTMLBytes*4)
	}
	if waveCommonHasNegativeShell("", rawHTML, "", baseURL, &wave3JobsNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = "taleo-full"
	}
	res := wave3JobsExtractTaleoHTML(rawHTML, baseURL, extractorID)
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if res.Title != "" && wave3JobsIsGenericHeading(res.Title) {
		res.Title = ""
	}
	return res
}

// RunWave3JobsPublicHTMLMode executes a Category C HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3JobsPublicHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := Wave3JobsPublicRunHTML(mode, rawHTML, baseURL, "")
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

// ── Shared Helpers ──────────────────────────────────────────────────────────────────────────────

func wave3JobsAttr(n *HTMLNode, name string) string {
	if n == nil {
		return ""
	}
	v, _ := n.Attr(name)
	return v
}

func wave3JobsContainsASCIIFold(haystack, needle string) bool {
	return indexFoldASCIIExtract(haystack, needle) >= 0
}

func wave3JobsHostLower(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

func wave3JobsIsGenericHeading(raw string) bool {
	clean := strings.TrimSpace(stripTagsInlineLinear(raw))
	if clean == "" {
		return true
	}
	return waveCommonIsGenericTitle(clean, &wave3JobsTitleOpts)
}

func wave3JobsCleanJobTitle(raw string) string {
	clean := strings.TrimSpace(SanitizeSchemaPlainField(stripTagsInlineLinear(raw), 240))
	if clean == "" || wave3JobsIsGenericHeading(clean) {
		return ""
	}
	return clean
}

func wave3JobsPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave3JobsFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3JobsIntPtr(n int) *int {
	v := n
	return &v
}

func wave3JobsBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave3JobsMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func wave3JobsSlice(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return nil
}

func wave3JobsNormalizeDate(raw string) string {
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

func wave3JobsEscapeMDCell(s string) string {
	clean := SanitizeSchemaPlainField(s, 180)
	clean = strings.ReplaceAll(clean, "|", "\\|")
	clean = strings.ReplaceAll(clean, "\n", " ")
	clean = strings.ReplaceAll(clean, "\r", " ")
	return strings.TrimSpace(clean)
}

func wave3JobsLinearHTMLToText(rawHTMLOrText string, maxChars int) string {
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

func wave3JobsRichText(rawHTMLOrText string, baseURL string, maxChars int) string {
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

func wave3JobsDedupLinks(links []string, limit int) []string {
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

func wave3JobsIsEmptySPAShell(rawHTML string, doc *HTMLDoc) bool {
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	if wave3JobsContainsASCIIFold(probe, "jobposting") {
		return false
	}
	hasSPAContainer := wave3JobsContainsASCIIFold(probe, `id="root"`) ||
		wave3JobsContainsASCIIFold(probe, `id="app"`) ||
		wave3JobsContainsASCIIFold(probe, `id="__next"`) ||
		wave3JobsContainsASCIIFold(probe, `<app-root`)
	if !hasSPAContainer || doc == nil {
		return false
	}
	if len(rawHTML) > len(probe) && wave3JobsRxJobPostingTok.MatchString(rawHTML) {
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

func wave3JobsExtractJobPostingLDs(rawHTML string) []map[string]any {
	all := waveCommonExtractJSONLDObjects(rawHTML, 60, wave3JobsRxJobPostingTok.MatchString, true)
	var postings []map[string]any
	for _, obj := range all {
		if strings.Contains(strings.ToLower(jsonLDTypeStringDeclHTML(obj)), "jobposting") {
			postings = append(postings, obj)
		}
	}
	return postings
}

type wave3JobPostingNorm struct {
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

func wave3JobsNormalizeJobPostingLD(obj map[string]any, baseURL string) (wave3JobPostingNorm, bool) {
	var out wave3JobPostingNorm
	if obj == nil {
		return out, false
	}
	out.Title = wave3JobsCleanJobTitle(wave3JobsPlain(caseInsensitiveFieldM4(obj, "title"), 220))
	if out.Title == "" {
		out.Title = wave3JobsCleanJobTitle(wave3JobsPlain(caseInsensitiveFieldM4(obj, "name"), 220))
	}
	if out.Title == "" {
		return out, false
	}
	switch org := caseInsensitiveFieldM4(obj, "hiringOrganization").(type) {
	case string:
		cand := wave3JobsPlain(org, 140)
		if !wave3JobsIsGenericHeading(cand) {
			out.Company = cand
		}
	case map[string]any:
		cand := wave3JobsPlain(caseInsensitiveFieldM4(org, "name"), 140)
		if !wave3JobsIsGenericHeading(cand) {
			out.Company = cand
		}
	}
	if strings.EqualFold(wave3JobsPlain(caseInsensitiveFieldM4(obj, "jobLocationType"), 40), "TELECOMMUTE") {
		out.Remote = true
	}
	rawLocVal := caseInsensitiveFieldM4(obj, "jobLocation")
	var rawLocs []any
	if arr := wave3JobsSlice(rawLocVal); len(arr) > 0 {
		rawLocs = arr
	} else if rawLocVal != nil {
		rawLocs = []any{rawLocVal}
	}
	seenLoc := make(map[string]bool)
	for _, rl := range rawLocs {
		switch lv := rl.(type) {
		case string:
			c := wave3JobsPlain(lv, 120)
			if c != "" && !seenLoc[c] {
				seenLoc[c] = true
				out.Locations = append(out.Locations, c)
			}
		case map[string]any:
			addr := lv
			if sub := wave3JobsMap(caseInsensitiveFieldM4(lv, "address")); sub != nil {
				addr = sub
			}
			var parts []string
			for _, k := range []string{"addressLocality", "addressRegion", "addressCountry"} {
				if p := wave3JobsPlain(caseInsensitiveFieldM4(addr, k), 60); p != "" {
					parts = append(parts, p)
				}
			}
			locStr := strings.Join(parts, ", ")
			if locStr == "" {
				locStr = wave3JobsPlain(caseInsensitiveFieldM4(lv, "name"), 120)
			}
			if locStr != "" && !seenLoc[locStr] {
				seenLoc[locStr] = true
				out.Locations = append(out.Locations, locStr)
			}
		}
	}
	if sal := wave3JobsFormatBaseSalary(caseInsensitiveFieldM4(obj, "baseSalary")); sal != "" {
		out.Salary = sal
	}
	switch et := caseInsensitiveFieldM4(obj, "employmentType").(type) {
	case string:
		out.EmploymentType = wave3JobsPlain(et, 80)
	case []any:
		var ets []string
		for _, item := range et {
			if s := wave3JobsPlain(item, 40); s != "" {
				ets = append(ets, s)
			}
		}
		out.EmploymentType = strings.Join(ets, ", ")
	}
	out.DatePosted = wave3JobsNormalizeDate(wave3JobsPlain(caseInsensitiveFieldM4(obj, "datePosted"), 40))
	out.ValidThrough = wave3JobsNormalizeDate(wave3JobsPlain(caseInsensitiveFieldM4(obj, "validThrough"), 40))
	out.URL = waveCommonSafeHTTPSURL(wave3JobsPlain(caseInsensitiveFieldM4(obj, "url"), 500), baseURL)
	if descRaw := jsonScalarToString(caseInsensitiveFieldM4(obj, "description")); descRaw != "" {
		out.Description = wave3JobsLinearHTMLToText(descRaw, 16000)
	}
	return out, true
}

func wave3JobsFormatBaseSalary(v any) string {
	m := wave3JobsMap(v)
	if m == nil {
		return ""
	}
	cur := wave3JobsPlain(caseInsensitiveFieldM4(m, "currency"), 8)
	val := wave3JobsMap(caseInsensitiveFieldM4(m, "value"))
	if val == nil {
		val = m
	}
	minV := wave3JobsPlain(caseInsensitiveFieldM4(val, "minValue"), 24)
	maxV := wave3JobsPlain(caseInsensitiveFieldM4(val, "maxValue"), 24)
	exactV := wave3JobsPlain(caseInsensitiveFieldM4(val, "value"), 24)
	unit := wave3JobsPlain(caseInsensitiveFieldM4(val, "unitText"), 20)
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

func wave3JobsBuildPostingResult(jp wave3JobPostingNorm, baseURL, extractorID string) *DeclarativePostFetchResult {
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
	applyLink := wave3JobsFirstNonEmpty(jp.URL, waveCommonSafeHTTPSURL(baseURL, baseURL))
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
		Links:         wave3JobsDedupLinks([]string{applyLink}, 10),
		Records:       []map[string]any{rec},
		Total:         wave3JobsIntPtr(1),
		Returned:      wave3JobsIntPtr(1),
		Truncated:     wave3JobsBoolPtr(false),
	}
}

func wave3JobsBuildListingsResult(title, baseURL, extractorID string, recs []map[string]any, total int, links []string) *DeclarativePostFetchResult {
	if len(recs) == 0 {
		return nil
	}
	if total < len(recs) {
		total = len(recs)
	}
	truncated := len(recs) > wave3JobsMaxRecords || total > wave3JobsMaxRecords
	if len(recs) > wave3JobsMaxRecords {
		recs = recs[:wave3JobsMaxRecords]
	}
	cleanTitle := wave3JobsCleanJobTitle(title)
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
		rTitle := wave3JobsEscapeMDCell(wave3JobsPlain(r["title"], 140))
		if rTitle == "" {
			rTitle = "Open Role"
		}
		rURL := waveCommonSafeHTTPSURL(wave3JobsPlain(r["url"], 500), baseURL)
		roleCell := rTitle
		if rURL != "" {
			roleCell = "[" + rTitle + "](" + rURL + ")"
			collectedLinks = append(collectedLinks, rURL)
		}
		org := wave3JobsEscapeMDCell(wave3JobsFirstNonEmpty(wave3JobsPlain(r["company"], 100), wave3JobsPlain(r["department"], 100), "-"))
		loc := wave3JobsEscapeMDCell(wave3JobsFirstNonEmpty(wave3JobsPlain(r["location"], 100), "-"))
		emp := wave3JobsEscapeMDCell(wave3JobsFirstNonEmpty(wave3JobsPlain(r["employmentType"], 60), "-"))
		posted := wave3JobsEscapeMDCell(wave3JobsFirstNonEmpty(wave3JobsPlain(r["datePosted"], 32), "-"))
		lines = append(lines, fmt.Sprintf("| %s | %s | %s | %s | %s |", roleCell, org, loc, emp, posted))
	}
	res := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       cleanTitle,
		Markdown:    strings.Join(lines, "\n"),
		Links:       wave3JobsDedupLinks(collectedLinks, 30),
		Records:     recs,
		Total:       wave3JobsIntPtr(total),
		Returned:    wave3JobsIntPtr(len(recs)),
		Truncated:   wave3JobsBoolPtr(truncated),
	}
	if truncated {
		res.NextCursor = strconv.Itoa(len(recs))
	}
	return res
}

// ── #226 NeoGov (`neogov_json` + `neogov_html`) ────────────────────────────────────────────────

// ── #227 Bullhorn Career Portal (`bullhorn_joborder_json` + `bullhorn_portal_html`) ───────────────

// ── #228 Oracle Taleo (`taleo_full_html` SSR FreeMarker fallback) ──────────────────────────────

func wave3JobsExtractTaleoHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	host := wave3JobsHostLower(baseURL)
	if !strings.Contains(host, "taleo.net") &&
		!wave3JobsContainsASCIIFold(baseURL, "/careersection/") &&
		!wave3JobsContainsASCIIFold(rawHTML, "taleo") &&
		!wave3JobsContainsASCIIFold(rawHTML, "careersection") &&
		!wave3JobsContainsASCIIFold(rawHTML, "requisitionlist") &&
		!wave3JobsContainsASCIIFold(rawHTML, "jobposting") &&
		!wave3JobsContainsASCIIFold(rawHTML, "ftllist") {
		return nil
	}
	if postings := wave3JobsExtractJobPostingLDs(rawHTML); len(postings) > 0 {
		if jp, ok := wave3JobsNormalizeJobPostingLD(postings[0], baseURL); ok {
			return wave3JobsBuildPostingResult(jp, baseURL, extractorID)
		}
	}
	if fillRes := wave3JobsExtractTaleoFillList(rawHTML, baseURL, extractorID); fillRes != nil {
		return fillRes
	}
	doc := ParseHTMLDoc(rawHTML, wave3JobsMaxHTMLBytes*2)
	if doc == nil || wave3JobsIsEmptySPAShell(rawHTML, doc) {
		return nil
	}

	// Taleo FreeMarker job listing table / list (`.ftllist`, `#requisitionListInterface`, `span.titlelink a`)
	var recs []map[string]any
	for _, row := range doc.Select(`#requisitionListInterface tr.ftlrow, .ftllist tr, li.job-item, div.requisition`, 50) {
		var jt, ju string
		if a := row.First(`span.titlelink a, a.titlelink, h2 a, h3 a, a`); a != nil {
			jt = wave3JobsCleanJobTitle(a.Text())
			ju = waveCommonSafeHTTPSURL(wave3JobsAttr(a, "href"), baseURL)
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
			if pt := wave3JobsNormalizeDate(SanitizeSchemaPlainField(pd.Text(), 40)); pt != "" {
				rec["datePosted"] = pt
			}
		}
		recs = append(recs, rec)
	}
	if len(recs) > 0 {
		host := wave3JobsHostLower(baseURL)
		boardTitle := "Oracle Taleo Career Section"
		if host != "" {
			boardTitle = "Oracle Taleo Career Section — " + host
		}
		return wave3JobsBuildListingsResult(boardTitle, baseURL, extractorID, recs, len(recs), nil)
	}

	// Taleo jobdetail.ftl page
	var reqTitle string
	for _, sel := range []string{`span#requisitionDescriptionInterface\.reqTitleLinkAction\.row1`, `h1.titlepage`, `.editablesection h1`, `h1`} {
		if el := doc.First(sel); el != nil {
			if cand := wave3JobsCleanJobTitle(el.Text()); cand != "" {
				reqTitle = cand
				break
			}
		}
	}
	if reqTitle != "" {
		var descMD string
		for _, sel := range []string{`#requisitionDescriptionInterface\.ID1458\.row1`, `.mastercontentpanel3`, `.contentlinepanel`, `main`} {
			if el := doc.First(sel); el != nil {
				cand := wave3JobsRichText(el.OuterHTML(), baseURL, 14000)
				if len(cand) >= 40 {
					descMD = cand
					break
				}
			}
		}
		if descMD != "" {
			return wave3JobsBuildPostingResult(wave3JobPostingNorm{
				Title:       reqTitle,
				Description: descMD,
				URL:         waveCommonSafeHTTPSURL(baseURL, baseURL),
			}, baseURL, extractorID)
		}
	}
	return nil
}

func wave3JobsIsASCIIDigits(s string) bool {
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

func wave3JobsExtractFillListArgs(rawHTML, ifaceMarker, listMarker string) []string {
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

func wave3JobsTaleoCareerSectionPrefix(baseURL string) string {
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

func wave3JobsExtractTaleoFillList(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !strings.Contains(rawHTML, "fillList(") {
		return nil
	}
	if args := wave3JobsExtractFillListArgs(rawHTML, "fillList('requisitionDescriptionInterface'", "'descRequisition'"); len(args) >= 12 {
		var title string
		if len(args) > 9 {
			title = wave3JobsCleanJobTitle(args[9])
		}
		if title == "" {
			for _, a := range args {
				if strings.HasPrefix(a, "Submission for the position: ") {
					cand := strings.TrimPrefix(a, "Submission for the position: ")
					if cut := strings.Index(cand, " - (Job Number:"); cut > 0 {
						cand = cand[:cut]
					}
					if t := wave3JobsCleanJobTitle(cand); t != "" {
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
			if txt := wave3JobsLinearHTMLToText(frag, 12000); txt != "" {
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
				if d := wave3JobsNormalizeDate(a); d != "" {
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
			return wave3JobsBuildPostingResult(wave3JobPostingNorm{
				Title:        title,
				Salary:       salary,
				DatePosted:   datePosted,
				ValidThrough: validThrough,
				URL:          waveCommonSafeHTTPSURL(baseURL, baseURL),
				Description:  strings.Join(blocks, "\n\n"),
			}, baseURL, extractorID)
		}
	}

	if args := wave3JobsExtractFillListArgs(rawHTML, "fillList('requisitionListInterface'", "'listRequisition'"); len(args) >= 12 {
		csPrefix := wave3JobsTaleoCareerSectionPrefix(baseURL)
		bu, _ := url.Parse(baseURL)
		var recs []map[string]any
		seenJob := make(map[string]bool)
		for i := 0; i+11 < len(args); i++ {
			jobID := strings.TrimSpace(args[i])
			if len(jobID) < 3 || len(jobID) > 16 || !wave3JobsIsASCIIDigits(jobID) {
				continue
			}
			if strings.TrimSpace(args[i+2]) != jobID || strings.TrimSpace(args[i+1]) == "" || args[i+1] != args[i+3] {
				continue
			}
			if seenJob[jobID] {
				continue
			}
			jt := wave3JobsCleanJobTitle(args[i+1])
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
					if d := wave3JobsNormalizeDate(args[k]); d != "" {
						rec["datePosted"] = d
						continue
					}
				}
				if rec["salary"] == nil && strings.Contains(args[k], "$") && len(args[k]) <= 60 {
					rec["salary"] = SanitizeSchemaPlainField(args[k], 60)
				}
			}
			recs = append(recs, rec)
			if len(recs) >= wave3JobsMaxRecords {
				break
			}
		}
		if len(recs) > 0 {
			host := wave3JobsHostLower(baseURL)
			boardTitle := "Oracle Taleo Career Section"
			if host != "" {
				boardTitle = "Oracle Taleo Career Section — " + host
			}
			return wave3JobsBuildListingsResult(boardTitle, baseURL, extractorID, recs, len(recs), nil)
		}
	}
	return nil
}

// ── #229 Paradox Olivia (`paradox_olivia_html`) ────────────────────────────────────────────────

// ── #230 Staffing ATS Pack (`staffing_ats_json` + `staffing_ats_pack_html`) ────────────────────

// ── #231 SMB ATS Full (`manatal_jobs_json`, `smb_ats_json`, `smb_ats_full_html`) ──────────────

// ── #232 Education Job Boards (`edu_job_boards_html`) ──────────────────────────────────────────

// ── #233 Healthcare Careers (`healthcare_careers_html`) ────────────────────────────────────────
