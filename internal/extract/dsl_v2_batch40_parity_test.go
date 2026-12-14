package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// DSL v2 Batch 40 HTML parity suite: 22,000 differential HTML mutation trials (1,000 per migrated htmlMode)
// asserting byte-for-byte parity between the frozen legacy Go HTML extractors (icims_portal, 9 wave2c_ip_archives
// HTML modes, 9 wave2c_law HTML modes, 2 wave2c_money HTML modes, and fred_html) and the pure-data dslV2 manifests.

var _ = math.NaN

var (
	frozenB40ReIcimsSingleJob    = newLazyRegexp(`(?i)/jobs/\d+(?:/|$)`)
	frozenB40ReIcimsJobIDHref    = newLazyRegexp(`(?i)/jobs/(\d+)(?:/|\?|$)`)
	frozenB40ReIcimsLeadDigits   = newLazyRegexp(`^\d+\s*-\s*`)
	frozenB40ReIcimsJobTitlePref = newLazyRegexp(`(?i)^(?:Job\s+Title|Title)\s*`)
	frozenB40ReIcimsSpanDate     = newLazyRegexp(`^\d{1,2}/\d{1,2}/\d{4}\b`)
	frozenB40ReIcimsExplicitZero = newLazyRegexp(`(?i)\b(?:no\s+results\s+found|sorry,\s+no\s+jobs|currently\s+no\s+open\s+positions|there\s+are\s+currently\s+no\s+open|no\s+jobs\s+match(?:\s+your\s+search\s+criteria)?|no\s+open\s+(?:jobs|positions|roles)|0\s+results\s+available)\b`)
	frozenB40ReIcimsPageOf       = newLazyRegexp(`(?i)\bPage\s+(\d+)\s+of\s+(\d+)\b`)
	frozenB40ReIcimsCareerSuffix = newLazyRegexp(`(?i)\s*Career\s+Listings\s*$`)
	frozenB40ReIcimsIframeShell  = newLazyRegexp(`(?i)\bicims_content_iframe\b`)
	// Portal chrome headings that iCIMS templates render in h1.iCIMS_Header / <h1> instead of the
	// job title or company name; they must never be used as either.
	frozenB40ReIcimsGenericHeading = newLazyRegexp(`(?i)^\s*(?:job\s+details?|job\s+description|job\s+info(?:rmation)?|job\s+posting|careers?(?:\s+(?:home|portal|site|page|center|opportunities))?|career\s+opportunities|search\s+(?:jobs|results|openings|positions|careers)|job\s+search(?:\s+results)?|jobs?|job\s+listings?|job\s+openings|current\s+openings|open\s+positions|search|home|welcome|apply(?:\s+now)?|join\s+our\s+team|icims|log\s*in|sign\s+in)\s*[:.!]?\s*$`)
	frozenB40ReIcimsTitleSep       = newLazyRegexp(`\s*\|\s*|\s+[-\x{2013}\x{2014}]\s+`)
	frozenB40ReIcimsTitleAtCompany = newLazyRegexp(`(?i)^(?:.*\s)?(?:at|@)\s+(.+)$`)
)

func frozenB40StripQueryParam(u *url.URL, key string) string {
	cloned := *u
	if cloned.RawQuery != "" {
		q := cloned.Query()
		q.Del(key)
		cloned.RawQuery = q.Encode()
	}
	return cloned.String()
}

// frozenB40IsIcimsGenericHeading reports whether a heading is empty or iCIMS portal chrome
// ("Job Details", "Careers", "Search Jobs", ...) rather than a job title or company name.
func frozenB40IsIcimsGenericHeading(raw string) bool {
	clean := strings.TrimSpace(stripTagsInlineLinear(raw))
	return clean == "" || frozenB40ReIcimsGenericHeading.MatchString(clean)
}

// frozenB40IcimsCompanyFallback derives a company label when JSON-LD hiringOrganization and the
// portal heading are absent or generic: og:site_name, then a "<...> at <Company>" segment of
// og:title / <title>, then the portal subdomain slug.
func frozenB40IcimsCompanyFallback(doc *HTMLDoc, hostSlug string) string {
	accept := func(raw string) string {
		clean := strings.TrimSpace(stripTagsInlineLinear(raw))
		if frozenB40IsIcimsGenericHeading(clean) || strings.EqualFold(clean, "iCIMS") {
			return ""
		}
		return sliceRunesMax(clean, 120)
	}
	if doc != nil {
		if site := accept(doc.AttrOf(`meta[property="og:site_name"]`, "content")); site != "" {
			return site
		}
		for _, rawTitle := range []string{doc.AttrOf(`meta[property="og:title"]`, "content"), doc.Text("title")} {
			for _, part := range frozenB40ReIcimsTitleSep.Split(sliceRunesMax(strings.TrimSpace(rawTitle), 300), 8) {
				if m := frozenB40ReIcimsTitleAtCompany.FindStringSubmatch(strings.TrimSpace(part)); len(m) == 2 {
					if name := accept(m[1]); name != "" {
						return name
					}
				}
			}
		}
	}
	return hostSlug
}

func frozenBatch40ParseIcimsPortalHTML(rawHTML, origURL string, htmlToMD func(frag, base string) (string, []string), extractorID string) *DeclarativePostFetchResult {
	u, err := url.Parse(origURL)
	if err != nil || u.Hostname() == "" {
		return nil
	}
	hostSlug := strings.Split(u.Hostname(), ".")[0]
	if hostSlug == "" {
		hostSlug = u.Hostname()
	}
	isSingleJob := frozenB40ReIcimsSingleJob.MatchString(u.Path)
	if !isSingleJob &&
		indexFoldASCIIExtract(rawHTML, "icims") < 0 &&
		!strings.Contains(rawHTML, "/jobs/") &&
		indexFoldASCIIExtract(rawHTML, "jobposting") < 0 &&
		indexFoldASCIIExtract(rawHTML, "no ") < 0 &&
		!strings.Contains(rawHTML, "0 ") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, 0)

	if isSingleJob {
		ldObjects := extractJSONLDObjectsDeclHTML(rawHTML, 100)
		var jobLD map[string]any
		for _, o := range ldObjects {
			if strings.Contains(strings.ToLower(jsonLDTypeStringDeclHTML(o)), "jobposting") {
				jobLD = o
				break
			}
		}
		rawTitle := ""
		if jobLD != nil {
			if tStr, ok := jobLD["title"].(string); ok {
				rawTitle = stripTagsInlineLinear(tStr)
			}
		}
		if frozenB40IsIcimsGenericHeading(rawTitle) {
			rawTitle = ""
		titleScan:
			for _, sel := range []string{"h1.iCIMS_Header", "h1", "h2.iCIMS_Header"} {
				for _, h := range doc.Select(sel, 10) {
					if cand := strings.TrimSpace(h.Text()); !frozenB40IsIcimsGenericHeading(cand) {
						rawTitle = cand
						break titleScan
					}
				}
			}
		}
		title := SanitizeScrapedMeta(rawTitle)
		if title == "" {
			return nil
		}

		rawCompany := ""
		if jobLD != nil {
			switch org := jobLD["hiringOrganization"].(type) {
			case string:
				rawCompany = stripTagsInlineLinear(org)
			case map[string]any:
				if nm, ok := org["name"].(string); ok {
					rawCompany = stripTagsInlineLinear(nm)
				}
			}
		}
		if frozenB40IsIcimsGenericHeading(rawCompany) {
			rawCompany = frozenB40IcimsCompanyFallback(doc, hostSlug)
		}
		company := SanitizeScrapedMeta(rawCompany)

		var rawLocs []any
		if jobLD != nil && jobLD["jobLocation"] != nil {
			if arr, isA := jobLD["jobLocation"].([]any); isA {
				rawLocs = arr
			} else {
				rawLocs = []any{jobLD["jobLocation"]}
			}
		}
		var locations []string
		for _, loc := range rawLocs {
			locMap, okL := loc.(map[string]any)
			if !okL {
				continue
			}
			addr := locMap
			if sub, okA := locMap["address"].(map[string]any); okA {
				addr = sub
			}
			var parts []string
			for _, k := range []string{"addressLocality", "addressRegion", "addressCountry"} {
				if s, okS := addr[k].(string); okS && strings.TrimSpace(s) != "" {
					parts = append(parts, strings.TrimSpace(s))
				}
			}
			if len(parts) > 0 {
				locations = append(locations, strings.Join(parts, ", "))
			}
		}

		descHTML := ""
		if jobLD != nil {
			if dStr, ok := jobLD["description"].(string); ok && strings.TrimSpace(dStr) != "" {
				descHTML = dStr
			}
		}
		if descHTML == "" {
			descHTML = doc.HTML("div.iCIMS_JobContent")
		}
		if descHTML == "" {
			descHTML = doc.HTML("div.iCIMS_InfoMsg_Job")
		}
		bodyMD := ""
		if descHTML != "" {
			md, _ := htmlToMD(descHTML, origURL)
			bodyMD = strings.TrimSpace(md)
		}
		if bodyMD == "" && jobLD == nil {
			return nil
		}

		posted := ""
		empType := ""
		if jobLD != nil {
			if dp, ok := jobLD["datePosted"].(string); ok && len(dp) > 0 {
				posted = sliceRunesMax(dp, 10)
			}
			if et, ok := jobLD["employmentType"].(string); ok {
				empType = et
			}
		}
		canonicalJobURL := frozenB40StripQueryParam(u, "in_iframe")

		bullets := []string{"- **Company**: " + escapeDeclMarkdownBrackets(company)}
		if len(locations) > 0 {
			bullets = append(bullets, "- **Location**: "+escapeDeclMarkdownBrackets(strings.Join(locations, "; ")))
		}
		if empType != "" {
			bullets = append(bullets, "- **Employment Type**: "+escapeDeclMarkdownBrackets(empType))
		}
		if posted != "" {
			bullets = append(bullets, "- **Posted**: "+escapeDeclMarkdownBrackets(posted))
		}

		fullTitle := title + " @ " + company
		headingLine := "# " + escapeDeclMarkdownBrackets(title) + " @ " + escapeDeclMarkdownBrackets(company)
		blocks := []string{headingLine, strings.Join(bullets, "\n")}
		if bodyMD != "" {
			blocks = append(blocks, bodyMD)
		}
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         fullTitle,
			PublishedTime: posted,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         []string{canonicalJobURL},
		}
	}

	cardsByJobID := make(map[string]*HTMLNode)
	for _, card := range doc.Select("li.iCIMS_JobCardItem, div.iCIMS_JobCardItem, div.iCIMS_JobsTable div.row, div.row", 200) {
		for _, cardLink := range card.Select(`a[href*="/jobs/"]`, 8) {
			href := unescapeHrefURLDeclHTML(cardLink.AttrOrEmpty("href"))
			if idM := frozenB40ReIcimsJobIDHref.FindStringSubmatch(href); len(idM) == 2 && cardsByJobID[idM[1]] == nil {
				cardsByJobID[idM[1]] = card
				break
			}
		}
	}

	type icimsCard struct {
		id       string
		title    string
		url      string
		location string
		pay      string
		postedAt string
	}
	var jobs []icimsCard
	seenJobID := make(map[string]bool)

	originBase := &url.URL{Scheme: u.Scheme, Host: u.Host}
	for _, ao := range doc.Select(`a.iCIMS_Anchor, a[href*="/jobs/"]`, 200) {
		rawHref := unescapeHrefURLDeclHTML(ao.AttrOrEmpty("href"))
		idM := frozenB40ReIcimsJobIDHref.FindStringSubmatch(rawHref)
		if len(idM) != 2 {
			continue
		}
		jobID := idM[1]
		if seenJobID[jobID] {
			continue
		}

		rawTitleAttr := strings.TrimSpace(frozenB40ReIcimsLeadDigits.ReplaceAllString(ao.AttrOrEmpty("title"), ""))
		candTxt := ao.Text("h3")
		if candTxt == "" {
			candTxt = ao.Text("h2")
		}
		if candTxt == "" {
			candTxt = ao.Text()
		}
		candTxt = strings.TrimSpace(frozenB40ReIcimsJobTitlePref.ReplaceAllString(candTxt, ""))
		if candTxt == "" {
			candTxt = rawTitleAttr
		}
		linkTitle := SanitizeScrapedMeta(candTxt)
		if linkTitle == "" {
			continue
		}

		refU, errR := url.Parse(rawHref)
		if errR != nil {
			continue
		}
		targetU := originBase.ResolveReference(refU)
		if targetU.Scheme != "https" {
			continue
		}
		resolvedURL := frozenB40StripQueryParam(targetU, "in_iframe")
		if resolvedURL == "" {
			continue
		}

		var location, pay, postedAt string
		if cardNode := cardsByJobID[jobID]; cardNode != nil {
			for _, span := range cardNode.Select("span[title]", 12) {
				tVal := strings.TrimSpace(span.AttrOrEmpty("title"))
				if frozenB40ReIcimsSpanDate.MatchString(tVal) {
					fields := strings.Fields(tVal)
					if len(fields) > 0 {
						postedAt = fields[0]
					} else {
						postedAt = tVal
					}
					break
				}
			}
			for _, dlPairs := range []map[string]string{cardNode.DLMap("div.iCIMS_JobHeaderTag"), cardNode.DLMap()} {
				for _, dtTxt := range sortedMapKeys(dlPairs) {
					ddTxt := dlPairs[dtTxt]
					if ddTxt == "" {
						continue
					}
					if location == "" && strings.Contains(dtTxt, "location") {
						location = ddTxt
					} else if pay == "" && (strings.Contains(dtTxt, "salary") || strings.Contains(dtTxt, "pay") || strings.Contains(dtTxt, "compensation")) {
						pay = ddTxt
					}
				}
				if location != "" && pay != "" {
					break
				}
			}
		}

		seenJobID[jobID] = true
		jobs = append(jobs, icimsCard{
			id:       jobID,
			title:    linkTitle,
			url:      resolvedURL,
			location: location,
			pay:      pay,
			postedAt: postedAt,
		})
	}

	if len(jobs) == 0 {
		for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 100) {
			if strings.Contains(strings.ToLower(jsonLDTypeStringDeclHTML(ld)), "jobposting") {
				ldURLRaw, _ := ld["url"].(string)
				ldURLRaw = strings.TrimSpace(ldURLRaw)
				idM := frozenB40ReIcimsJobIDHref.FindStringSubmatch(ldURLRaw)
				ldTitleRaw, _ := ld["title"].(string)
				ldTitle := SanitizeScrapedMeta(stripTagsInlineLinear(ldTitleRaw))
				if len(idM) == 2 && ldTitle != "" && !seenJobID[idM[1]] {
					if refU, errR := url.Parse(ldURLRaw); errR == nil {
						targetU := originBase.ResolveReference(refU)
						if targetU.Scheme == "https" {
							posted := ""
							if dp, ok := ld["datePosted"].(string); ok {
								posted = sliceRunesMax(dp, 10)
							}
							seenJobID[idM[1]] = true
							jobs = append(jobs, icimsCard{
								id:       idM[1],
								title:    ldTitle,
								url:      frozenB40StripQueryParam(targetU, "in_iframe"),
								postedAt: posted,
							})
						}
					}
				}
			}
		}
	}

	if len(jobs) == 0 {
		if frozenB40ReIcimsIframeShell.MatchString(rawHTML) {
			return nil
		}
		if !frozenB40ReIcimsExplicitZero.MatchString(doc.Text()) {
			return nil
		}
		emptyTitle := hostSlug + " — iCIMS Career Portal"
		matchedEmpty := strings.TrimSpace(frozenB40ReIcimsExplicitZero.FindString(doc.Text()))
		emptyBody := "No open positions currently listed (0 open roles)."
		if matchedEmpty != "" && !strings.Contains(strings.ToLower(matchedEmpty), "0 open roles") {
			emptyBody = matchedEmpty + " (0 open roles)."
		}
		zero := 0
		notTrunc := false
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       emptyTitle,
			Markdown:    "# " + escapeDeclMarkdownBrackets(emptyTitle) + "\n\n" + emptyBody,
			Links:       []string{},
			Records:     []map[string]any{},
			Total:       &zero,
			Returned:    &zero,
			Truncated:   &notTrunc,
		}
	}

	plainHeader := sliceRunesMax(doc.Text(), 80_000)
	curPage := 1
	totalPages := 1
	if pm := frozenB40ReIcimsPageOf.FindStringSubmatch(plainHeader); len(pm) == 3 {
		if cp, err1 := strconv.Atoi(pm[1]); err1 == nil && cp > 1 {
			curPage = cp
		}
		if tp, err2 := strconv.Atoi(pm[2]); err2 == nil && tp > 1 {
			totalPages = tp
		}
	}
	hasNextRel := doc.First(`[rel="next"]`) != nil
	hasMorePages := curPage < totalPages || (totalPages == 1 && hasNextRel)

	portalHeading := doc.Text("h1.iCIMS_Header")
	rawCompLabel := ""
	if portalHeading != "" {
		if stripped := strings.TrimSpace(frozenB40ReIcimsCareerSuffix.ReplaceAllString(portalHeading, "")); !frozenB40IsIcimsGenericHeading(stripped) {
			rawCompLabel = stripped
		}
	}
	if rawCompLabel == "" {
		rawCompLabel = frozenB40IcimsCompanyFallback(doc, hostSlug)
	}
	companyLabel := SanitizeScrapedMeta(rawCompLabel)

	links := make([]string, len(jobs))
	for i, j := range jobs {
		links[i] = j.url
	}
	rowCap := len(jobs)
	if rowCap > 100 {
		rowCap = 100
	}
	rows := make([][]string, rowCap)
	for i := 0; i < rowCap; i++ {
		j := jobs[i]
		loc := j.location
		if loc == "" {
			loc = "-"
		}
		pay := j.pay
		if pay == "" {
			pay = "-"
		}
		rows[i] = []string{
			fmt.Sprintf("[%s](%s)", escapeDeclMarkdownBrackets(j.title), PercentEncodeUnsafeRecordURLChars(j.url)),
			"`" + strings.ReplaceAll(j.id, "`", "'") + "`",
			escapeDeclMarkdownBrackets(loc),
			escapeDeclMarkdownBrackets(pay),
		}
	}

	isTruncated := hasMorePages || len(jobs) > len(rows)
	nextCursor := ""
	if hasMorePages {
		nextCursor = fmt.Sprintf("pr=%d", curPage)
	} else if len(jobs) > len(rows) {
		nextCursor = strconv.Itoa(len(rows))
	}

	var title string
	if totalPages > 1 {
		title = fmt.Sprintf("%s — iCIMS Career Portal (Page %d of %d, %d shown)", companyLabel, curPage, totalPages, len(rows))
	} else {
		title = fmt.Sprintf("%s — iCIMS Career Portal (%d open roles)", companyLabel, len(jobs))
	}

	truncFooter := ""
	if isTruncated && nextCursor != "" {
		pagePart := ""
		if totalPages > 1 {
			pagePart = fmt.Sprintf(" on page %d of %d", curPage, totalPages)
		}
		qPart := "offset=" + nextCursor
		if strings.HasPrefix(nextCursor, "pr=") {
			qPart = nextCursor
		}
		truncFooter = fmt.Sprintf("\n\n*Showing %d open roles%s (list cut short — pass `?%s` for the next page).*", len(rows), pagePart, qPart)
	}

	records := make([]map[string]any, len(jobs))
	for i, j := range jobs {
		rec := map[string]any{
			"id":      j.id,
			"title":   j.title,
			"company": companyLabel,
			"url":     j.url,
			"source":  "icims",
		}
		if j.location != "" {
			rec["location"] = j.location
			rec["locations"] = []string{j.location}
		}
		if j.pay != "" {
			rec["payRaw"] = j.pay
			rec["salary"] = j.pay
		}
		if j.postedAt != "" {
			rec["postedAt"] = j.postedAt
		}
		records[i] = rec
	}

	retCount := len(rows)
	res := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Role", "Job ID", "Location", "Salary"}, rows) + truncFooter,
		Links:       links,
		Records:     records,
		Returned:    &retCount,
		Truncated:   &isTruncated,
		NextCursor:  nextCursor,
	}
	if !hasMorePages {
		tot := len(jobs)
		res.Total = &tot
	}
	return res
}

var (
	frozenB40_wave2cIpRxYearMonth = newLazyRegexp(`^(\d{4})-(0[1-9]|1[0-2])$`)
	frozenB40_wave2cIpRxYearOnly  = newLazyRegexp(`^(1[6-9]\d{2}|20\d{2}|2100)$`)

	frozenB40_wave2cIpNegShellOpts = waveNegativeShellOpts{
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
	frozenB40_wave2cIpRxMonthTextDate = newLazyRegexp(`(?i)^([A-Za-z]{3,9})\.?\s+(\d{1,2}),\s*(\d{4})$`)
	frozenB40_wave2cIpRxTSDRSerial    = newLazyRegexp(`^\d{6,10}$`)
	frozenB40_wave2cIpRxTSDRReg       = newLazyRegexp(`^\d{5,9}$`)
)

func frozenB40_wave2cIpArchivesRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2cIpArchivesHTMLMode(mode) || ctx == nil || ctx.rawHTML == "" || strings.IndexByte(ctx.rawHTML, '>') < 0 {
		return nil
	}
	if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &frozenB40_wave2cIpNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = frozenB40_wave2cIpDefaultExtractorIDForHTMLMode(mode)
	}
	switch mode {
	case "uspto_tsdr_html":
		return frozenB40_wave2cIpExtractTsdrHTML(ctx.rawHTML, ctx.baseURL, extractorID)
	case "uspto_ppubs_html":
		return frozenB40_wave2cIpExtractPpubsHTML(ctx.rawHTML, ctx.baseURL, extractorID)
	case "uspto_patentsview_html":
		return frozenB40_wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "uspto-patentsview")
	case "copyright_office_html":
		return frozenB40_wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "copyright-office")
	case "loc_gov_html":
		return frozenB40_wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "loc-gov")
	case "chronicling_america_html":
		return frozenB40_wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "chronicling-america")
	case "national_archives_html":
		return frozenB40_wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "national-archives")
	case "dpla_html":
		return frozenB40_wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "dpla")
	case "smithsonian_open_access_html":
		return frozenB40_wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "smithsonian-open-access")
	default:
		return nil
	}
}

func frozenB40_wave2cIpDefaultExtractorIDForHTMLMode(mode string) string {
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

func frozenB40_wave2cIpIntPtr(n int) *int {
	v := n
	return &v
}

func frozenB40_wave2cIpBoolPtr(b bool) *bool {
	v := b
	return &v
}

func frozenB40_wave2cIpPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func frozenB40_wave2cIpFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func frozenB40_wave2cIpNormalizeDate(raw string) string {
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
	if m := frozenB40_wave2cIpRxMonthTextDate.FindStringSubmatch(s); len(m) == 4 {
		mo := frozenB40_wave2cIpMonthNameToInt(m[1])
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
	if frozenB40_wave2cIpRxYearMonth.MatchString(s) {
		return s
	}
	if frozenB40_wave2cIpRxYearOnly.MatchString(s) {
		return s
	}
	return ""
}

func frozenB40_wave2cIpMonthNameToInt(name string) int {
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

func frozenB40_wave2cIpValidateTSDRSerial(raw string) string {
	s := strings.TrimSpace(SanitizeSchemaPlainField(raw, 24))
	if frozenB40_wave2cIpRxTSDRSerial.MatchString(s) {
		return s
	}
	return ""
}

func frozenB40_wave2cIpValidateTSDRReg(raw string) string {
	s := strings.TrimSpace(SanitizeSchemaPlainField(raw, 24))
	if frozenB40_wave2cIpRxTSDRReg.MatchString(s) {
		return s
	}
	return ""
}

func frozenB40_wave2cIpJoinStringList(v any, maxItems int, maxItemLen int) string {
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
				s = frozenB40_wave2cIpFirstNonEmpty(
					frozenB40_wave2cIpPlain(em["name"], maxItemLen),
					frozenB40_wave2cIpPlain(em["title"], maxItemLen),
					frozenB40_wave2cIpPlain(em["content"], maxItemLen),
					frozenB40_wave2cIpPlain(em["value"], maxItemLen),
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
		return frozenB40_wave2cIpFirstNonEmpty(
			frozenB40_wave2cIpPlain(tv["name"], maxItemLen),
			frozenB40_wave2cIpPlain(tv["displayDate"], maxItemLen),
			frozenB40_wave2cIpPlain(tv["content"], maxItemLen),
			frozenB40_wave2cIpPlain(tv["title"], maxItemLen),
		)
	default:
		return ""
	}
}

// ── Group C HTML Fallback Extractors & Negative Guards ────────────────────────────────────────────

func frozenB40_wave2cIpExtractTsdrHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, 524288)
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
	serial := frozenB40_wave2cIpValidateTSDRSerial(kv["US Serial Number"])
	regNum := frozenB40_wave2cIpValidateTSDRReg(kv["US Registration Number"])
	filingDate := frozenB40_wave2cIpNormalizeDate(kv["Application Filing Date"])
	regDate := frozenB40_wave2cIpNormalizeDate(kv["Registration Date"])
	status := frozenB40_wave2cIpFirstNonEmpty(kv["Status"], kv["TM5 Common Status Descriptor"])

	if mark == "" && serial == "" && regNum == "" {
		return frozenB40_wave2cIpExtractSpaGuardedGovHTML(rawHTML, baseURL, extractorID, "uspto-tsdr")
	}

	title := mark
	if title != "" && serial != "" {
		title = fmt.Sprintf("%s (SN %s)", mark, serial)
	} else if title == "" && serial != "" {
		title = "USPTO Trademark SN " + serial
	} else if title == "" && regNum != "" {
		title = "USPTO Trademark RN " + regNum
	}
	if title == "" || waveCommonIsNegativeTitle(title, &frozenB40_wave2cIpNegShellOpts.Title) {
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
		PublishedTime: frozenB40_wave2cIpFirstNonEmpty(regDate, filingDate),
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         []string{baseURL},
		Records:       []map[string]any{rec},
		Total:         frozenB40_wave2cIpIntPtr(1),
		Returned:      frozenB40_wave2cIpIntPtr(1),
		Truncated:     frozenB40_wave2cIpBoolPtr(false),
	}
}

func frozenB40_wave2cIpExtractPpubsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := asciiLowerExtractString(rawHTML)
	if strings.Contains(lower, `<div class="layout">`) &&
		!strings.Contains(lower, "<h1") &&
		!strings.Contains(lower, "<form") &&
		!strings.Contains(lower, "<table") {
		return nil
	}
	return frozenB40_wave2cIpExtractSpaGuardedGovHTML(rawHTML, baseURL, extractorID, "uspto-ppubs")
}

func frozenB40_wave2cIpExtractSpaGuardedGovHTML(rawHTML, baseURL, extractorID, source string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, 524288)
	if doc == nil {
		return nil
	}
	h1 := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	ogTitle := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 256)
	pageTitle := SanitizeSchemaPlainField(doc.Text("title"), 256)

	var ldTitle, ldDesc, ldAuthor, ldDate string
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 12) {
		if ldTitle == "" {
			ldTitle = frozenB40_wave2cIpFirstNonEmpty(frozenB40_wave2cIpPlain(ld["name"], 240), frozenB40_wave2cIpPlain(ld["headline"], 240))
		}
		if ldDesc == "" {
			ldDesc = frozenB40_wave2cIpPlain(ld["description"], 1000)
		}
		if ldAuthor == "" {
			ldAuthor = frozenB40_wave2cIpJoinStringList(ld["author"], 3, 100)
		}
		if ldDate == "" {
			ldDate = frozenB40_wave2cIpNormalizeDate(frozenB40_wave2cIpFirstNonEmpty(
				jsonScalarToString(ld["datePublished"]),
				jsonScalarToString(ld["dateCreated"]),
			))
		}
	}

	title := frozenB40_wave2cIpFirstNonEmpty(ldTitle, h1, ogTitle, pageTitle)
	if title == "" || waveCommonIsNegativeTitle(title, &frozenB40_wave2cIpNegShellOpts.Title) || waveCommonIsGenericTitle(title, &frozenB40_wave2cIpNegShellOpts.Title) {
		return nil
	}

	desc := frozenB40_wave2cIpFirstNonEmpty(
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
	tableMD, _ := waveCommonExtractTableBlock(doc, "table", 25, false)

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
		Total:         frozenB40_wave2cIpIntPtr(1),
		Returned:      frozenB40_wave2cIpIntPtr(1),
		Truncated:     frozenB40_wave2cIpBoolPtr(false),
	}
}

var (
	frozenB40_wave2cLawNegShellOpts = waveNegativeShellOpts{
		URL: waveNegativeURLOpts{
			ExtraURLSubstrings: []string{"unblock.federalregister.gov"},
		},
		HardBodyMarkers: []string{
			"just a moment...", "the request could not be satisfied",
			"generated by cloudfront", "aws-waf-captcha", "awswaf",
		},
		ExtraSPAShellMarkers: []string{"<ui-view></ui-view>"},
		SPAShellMaxBytes:     4096,
	}
	frozenB40_wave2cLawReDocketOrder = newLazyRegexp(`(?i)^(\d{1,2}/\d{1,2}/\d{4})\s+(.+)$`)
)

func frozenB40_wave2cLawRunHTMLCtx(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || strings.TrimSpace(ctx.rawHTML) == "" {
		return nil
	}
	switch mode {
	case "congress_gov_html":
		return frozenB40_wave2cLawRunGenericLawPortalHTML(ctx, extractorID, "congress.gov")
	case "regulations_gov_html":
		return frozenB40_wave2cLawRunGenericLawPortalHTML(ctx, extractorID, "regulations.gov")
	case "courtlistener_html":
		return frozenB40_wave2cLawRunGenericLawPortalHTML(ctx, extractorID, "courtlistener.com")
	case "supremecourt_html":
		return frozenB40_wave2cLawRunSupremecourtHTML(ctx, extractorID)
	case "uscode_house_html":
		return frozenB40_wave2cLawRunUscodeHouseHTML(ctx, extractorID)
	case "state_legislatures_html":
		return frozenB40_wave2cLawRunGenericLawPortalHTML(ctx, extractorID, "state-legislatures")
	case "municode_html":
		return frozenB40_wave2cLawExtractMunicipalCodeHTML(
			ctx, extractorID, "municode",
			[]string{"h1.chunk-title", ".code-title", "h1"},
			[]string{".chunk-content", "#code-content", ".chunks", "article", "main"},
			".chunk, .code-section, section",
			"h2, h3, .chunk-title, .section-title",
		)
	case "ecode360_html":
		return frozenB40_wave2cLawExtractMunicipalCodeHTML(
			ctx, extractorID, "ecode360-general-code",
			[]string{"h1.chapterTitle", "h1.articleTitle", ".heading-title", "h1"},
			[]string{"div.sectionBody", "div.content", "#codeContent", "article", "main"},
			"div.section, div.code-section",
			"span.sectionNum, .sec-num, span.sectionTitle, .sec-title, h2, h3",
		)
	case "amlegal_html":
		return frozenB40_wave2cLawExtractMunicipalCodeHTML(
			ctx, extractorID, "american-legal-publishing",
			[]string{".code-title", "h1"},
			[]string{"div.document-content", "div.content-body", "main.code-container", "article", "main"},
			".law-section, .section-wrapper, div[data-node-id]",
			".section-title, h2, h3",
		)
	default:
		return nil
	}
}

// ── Shared Sanitization & Negative-Shell Guards ─────────────────────────────────────────────────

func frozenB40_wave2cLawAbsHTTPSURL(rawVal any, baseURL string) string {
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

func frozenB40_wave2cLawSafeCell(v string) string {
	clean := SanitizeSchemaPlainField(v, 220)
	if clean == "" {
		return "-"
	}
	return escapeDeclMarkdownBrackets(strings.ReplaceAll(clean, "|", "&#124;"))
}

func frozenB40_wave2cLawRunSupremecourtHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &frozenB40_wave2cLawNegShellOpts) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, 1048576)

	// 1. Docket page: meta[name="CaseNumber"] / table#docketinfo / #proceedings
	if doc.First("table#docketinfo") != nil || doc.First("#proceedings") != nil || extractMetaContentDeclHTML(ctx.rawHTML, "CaseNumber") != "" {
		return frozenB40_wave2cLawExtractSupremecourtDocket(ctx, doc, extractorID)
	}

	// 2. Slip opinions table: table.table.table-bordered
	if tbl := doc.First("table.table-bordered"); tbl != nil {
		return frozenB40_wave2cLawExtractSupremecourtOpinionsTable(ctx, doc, tbl, extractorID)
	}

	// 3. Orders list: .card-body .column2
	if col2 := doc.First(".card-body .column2"); col2 != nil {
		return frozenB40_wave2cLawExtractSupremecourtOrders(ctx, doc, col2, extractorID)
	}

	return nil
}

func frozenB40_wave2cLawExtractSupremecourtDocket(ctx *htmlExtractContextDeclHTML, doc *HTMLDoc, extractorID string) *DeclarativePostFetchResult {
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
	if title == "" || waveCommonIsNegativeTitle(title, &frozenB40_wave2cLawNegShellOpts.Title) {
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
			if u := frozenB40_wave2cLawAbsHTTPSURL(a.AttrOrEmpty("href"), ctx.baseURL); u != "" {
				if docURL == "" {
					docURL = u
				}
				if !seenLink[u] && len(links) < 25 {
					seenLink[u] = true
					links = append(links, u)
				}
			}
		}
		if len(recs) < 25 {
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
				frozenB40_wave2cLawSafeCell(pDate),
				frozenB40_wave2cLawSafeCell(pText),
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

func frozenB40_wave2cLawExtractSupremecourtOpinionsTable(ctx *htmlExtractContextDeclHTML, doc *HTMLDoc, tbl *HTMLNode, extractorID string) *DeclarativePostFetchResult {
	title := firstNonEmptyWave2a(
		SanitizeSchemaPlainField(doc.Text("#pagetitle h3"), 200),
		SanitizeSchemaPlainField(doc.Text("h1"), 200),
		SanitizeSchemaPlainField(doc.Text("title"), 200),
	)
	if title == "" || waveCommonIsNegativeTitle(title, &frozenB40_wave2cLawNegShellOpts.Title) {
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
			pdfURL = frozenB40_wave2cLawAbsHTTPSURL(a.AttrOrEmpty("href"), ctx.baseURL)
		}
		if len(recs) < 25 {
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
				frozenB40_wave2cLawSafeCell(dateStr),
				frozenB40_wave2cLawSafeCell(docket),
				frozenB40_wave2cLawSafeCell(name),
				frozenB40_wave2cLawSafeCell(justice),
				frozenB40_wave2cLawSafeCell(citation),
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

func frozenB40_wave2cLawExtractSupremecourtOrders(ctx *htmlExtractContextDeclHTML, doc *HTMLDoc, col2 *HTMLNode, extractorID string) *DeclarativePostFetchResult {
	title := firstNonEmptyWave2a(
		SanitizeSchemaPlainField(doc.Text("#pagetitle h3"), 200),
		SanitizeSchemaPlainField(doc.Text("h1"), 200),
		SanitizeSchemaPlainField(doc.Text("title"), 200),
	)
	if title == "" || waveCommonIsNegativeTitle(title, &frozenB40_wave2cLawNegShellOpts.Title) {
		return nil
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	totalCount := 0
	for _, a := range col2.Select("a", 200) {
		orderTitle := SanitizeSchemaPlainField(a.Text(), 240)
		orderURL := frozenB40_wave2cLawAbsHTTPSURL(a.AttrOrEmpty("href"), ctx.baseURL)
		if orderTitle == "" || orderURL == "" {
			continue
		}
		totalCount++
		dateStr := ""
		if m := frozenB40_wave2cLawReDocketOrder.FindStringSubmatch(orderTitle); len(m) >= 3 {
			dateStr = m[1]
			orderTitle = SanitizeSchemaPlainField(m[2], 240)
		}
		if len(recs) < 25 {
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
				frozenB40_wave2cLawSafeCell(dateStr),
				frozenB40_wave2cLawSafeCell(orderTitle),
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

func frozenB40_wave2cLawRunUscodeHouseHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &frozenB40_wave2cLawNegShellOpts) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, 1048576)
	titleTag := SanitizeSchemaPlainField(doc.Text("title"), 240)
	if strings.Contains(strings.ToLower(titleTag), "page not found") {
		return nil
	}

	// Browse / tree index page (/browse.html or /browse-tree/...)
	if strings.Contains(ctx.path, "browse") || doc.First("details.tree-node") != nil || doc.First("a.section-link") != nil {
		return frozenB40_wave2cLawExtractUscodeBrowse(ctx, doc, extractorID)
	}

	title := firstNonEmptyWave2a(
		SanitizeSchemaPlainField(doc.Text(".contextHeadline"), 260),
		SanitizeSchemaPlainField(doc.Text("h3.section-head"), 260),
		SanitizeSchemaPlainField(doc.Text("h1"), 260),
		titleTag,
	)
	if title == "" || waveCommonIsNegativeTitle(title, &frozenB40_wave2cLawNegShellOpts.Title) {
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

func frozenB40_wave2cLawExtractUscodeBrowse(ctx *htmlExtractContextDeclHTML, doc *HTMLDoc, extractorID string) *DeclarativePostFetchResult {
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
		href := frozenB40_wave2cLawAbsHTTPSURL(a.AttrOrEmpty("href"), ctx.baseURL)
		if label == "" || href == "" || seen[href] {
			continue
		}
		seen[href] = true
		totalCount++
		if len(recs) < 25 {
			recs = append(recs, map[string]any{
				"source": "uscode-house",
				"title":  label,
				"url":    href,
			})
			links = append(links, href)
			rows = append(rows, []string{frozenB40_wave2cLawSafeCell(label), href})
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

func frozenB40_wave2cLawExtractBestTitle(ctx *htmlExtractContextDeclHTML, doc *HTMLDoc, selectors ...string) string {
	for _, sel := range selectors {
		if t := SanitizeSchemaPlainField(doc.Text(sel), 260); t != "" && !waveCommonIsNegativeTitle(t, &frozenB40_wave2cLawNegShellOpts.Title) {
			return t
		}
	}
	if og := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 260); og != "" && !waveCommonIsNegativeTitle(og, &frozenB40_wave2cLawNegShellOpts.Title) {
		return og
	}
	if tt := SanitizeSchemaPlainField(doc.Text("title"), 260); tt != "" && !waveCommonIsNegativeTitle(tt, &frozenB40_wave2cLawNegShellOpts.Title) {
		return tt
	}
	return ExtractSlugTitleFromURL(ctx.baseURL)
}

func frozenB40_wave2cLawExtractMunicipalCodeHTML(
	ctx *htmlExtractContextDeclHTML,
	extractorID string,
	source string,
	titleSelectors []string,
	bodySelectors []string,
	sectionSelector string,
	sectionHeadingSelector string,
) *DeclarativePostFetchResult {
	if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &frozenB40_wave2cLawNegShellOpts) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, 1048576)
	title := frozenB40_wave2cLawExtractBestTitle(ctx, doc, titleSelectors...)
	if title == "" || waveCommonIsNegativeTitle(title, &frozenB40_wave2cLawNegShellOpts.Title) {
		return nil
	}

	var recs []map[string]any
	var rows [][]string
	sections := doc.Select(sectionSelector, 100)
	totalSecs := len(sections)
	for _, sec := range sections {
		if len(recs) >= 25 {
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
		rows = append(rows, []string{frozenB40_wave2cLawSafeCell(sHeading), frozenB40_wave2cLawSafeCell(sBody)})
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

func frozenB40_wave2cLawRunGenericLawPortalHTML(ctx *htmlExtractContextDeclHTML, extractorID, source string) *DeclarativePostFetchResult {
	if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &frozenB40_wave2cLawNegShellOpts) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, 1048576)
	title := frozenB40_wave2cLawExtractBestTitle(ctx, doc, "h1.legDetail", "h1", ".bill-title")
	if title == "" || waveCommonIsNegativeTitle(title, &frozenB40_wave2cLawNegShellOpts.Title) {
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

var (
	frozenB40_wave2cMoneyNegShellOpts = waveNegativeShellOpts{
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

func frozenB40_wave2cMoneyIntPtr(n int) *int    { v := n; return &v }
func frozenB40_wave2cMoneyBoolPtr(b bool) *bool { v := b; return &v }

func frozenB40_wave2cMoneyNormalizeDate(raw string) string {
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

func frozenB40_wave2cMoneyRunOpenCorporatesHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(ctx.rawHTML, 524288)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 240)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 240)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &frozenB40_wave2cMoneyNegShellOpts.Title) {
		return nil
	}

	dl := doc.DLMap("dl.attributes, dl")
	rec := map[string]any{
		"source": "opencorporates",
		"name":   title,
		"url":    ctx.baseURL,
	}
	var bullets []string
	for _, k := range frozenB40_wave2cMoneySortedStringKeys(dl) {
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
			if d := frozenB40_wave2cMoneyNormalizeDate(v); d != "" {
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
		Total:       frozenB40_wave2cMoneyIntPtr(1),
		Returned:    frozenB40_wave2cMoneyIntPtr(1),
		Truncated:   frozenB40_wave2cMoneyBoolPtr(false),
	}
}

func frozenB40_wave2cMoneyRunStateSOSHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(ctx.rawHTML, 524288)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 240)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 240)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &frozenB40_wave2cMoneyNegShellOpts.Title) {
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
	for _, k := range frozenB40_wave2cMoneySortedStringKeys(dl) {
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
		Total:       frozenB40_wave2cMoneyIntPtr(1),
		Returned:    frozenB40_wave2cMoneyIntPtr(1),
		Truncated:   frozenB40_wave2cMoneyBoolPtr(false),
	}
}

func frozenB40_wave2cMoneySortedStringKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

var (
	frozenB40_wave2cEconNegShellOpts = waveNegativeShellOpts{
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
	frozenB40_wave2cEconRxTitleSplit = newLazyRegexp(`\s*:\s+|\s+:\s*|\s*\|\s*|\s+[-\x{2013}\x{2014}]\s+`)
)

func frozenB40_wave2cEconIntPtr(n int) *int {
	v := n
	return &v
}

func frozenB40_wave2cEconBoolPtr(b bool) *bool {
	v := b
	return &v
}

func frozenB40_wave2cEconIsGenericTitle(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return trimmed == "" || waveCommonIsGenericTitle(trimmed, &frozenB40_wave2cEconNegShellOpts.Title)
}

func frozenB40_wave2cEconCleanCompositeTitle(raw string) string {
	clean := SanitizeSchemaPlainField(raw, 256)
	if clean == "" {
		return ""
	}
	if !frozenB40_wave2cEconIsGenericTitle(clean) {
		parts := frozenB40_wave2cEconRxTitleSplit.Split(clean, 8)
		if len(parts) <= 1 {
			return clean
		}
		var kept []string
		dropped := false
		for _, p := range parts {
			seg := strings.TrimSpace(strings.Trim(p, ":|-"))
			if seg == "" || frozenB40_wave2cEconIsGenericTitle(seg) {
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

func frozenB40_wave2cEconPickNonGenericTitle(doc *HTMLDoc, rawHTML, baseURL string) string {
	if doc != nil {
		if h1 := frozenB40_wave2cEconCleanCompositeTitle(doc.Text("h1")); h1 != "" {
			return h1
		}
	}
	if ogTitle := frozenB40_wave2cEconCleanCompositeTitle(extractMetaContentDeclHTML(rawHTML, "og:title")); ogTitle != "" {
		return ogTitle
	}
	if quickTitle := frozenB40_wave2cEconCleanCompositeTitle(extractTitleLinearQuick(rawHTML)); quickTitle != "" {
		return quickTitle
	}
	if doc != nil {
		if docTitle := frozenB40_wave2cEconCleanCompositeTitle(doc.Text("title")); docTitle != "" {
			return docTitle
		}
		for _, h2 := range doc.Select("main h2, article h2, h2", 6) {
			if cand := frozenB40_wave2cEconCleanCompositeTitle(h2.Text()); cand != "" {
				return cand
			}
		}
	}
	siteName := frozenB40_wave2cEconCleanCompositeTitle(extractMetaContentDeclHTML(rawHTML, "og:site_name"))
	slugTitle := frozenB40_wave2cEconCleanCompositeTitle(ExtractSlugTitleFromURL(baseURL))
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

func frozenB40_wave2cEconExtractFredHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, 524288)
	title := frozenB40_wave2cEconPickNonGenericTitle(doc, rawHTML, baseURL)
	if title == "" || waveCommonIsNegativeTitle(title, &frozenB40_wave2cEconNegShellOpts.Title) {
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
		if frozenB40_wave2cEconFredIsChrome(p, chrome) {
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
	tableMD := frozenB40_wave2cEconFredObservationsTable(doc)
	if tableMD == "" {
		tableMD, _ = waveCommonExtractTableBlock(doc, "table", 25, false)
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
		Total:       frozenB40_wave2cEconIntPtr(1),
		Returned:    frozenB40_wave2cEconIntPtr(1),
		Truncated:   frozenB40_wave2cEconBoolPtr(false),
	}
}

// frozenB40_wave2cEconFredIsChrome reports whether p is (or sits inside) one of the FRED site-chrome nodes.
func frozenB40_wave2cEconFredIsChrome(p *HTMLNode, chrome []*HTMLNode) bool {
	for _, c := range chrome {
		if p.SameNode(c) || p.IsDescendantOf(c) {
			return true
		}
	}
	return false
}

// frozenB40_wave2cEconFredObservationsTable renders FRED's header-less `#recent-obs` table ("Q3 2026:" | "33,056.203" | "")
// as a named "Period | Value" table, skipping the trailing single-cell "View All" navigation row.
func frozenB40_wave2cEconFredObservationsTable(doc *HTMLDoc) string {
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
		if len(rows) >= 25 {
			break
		}
	}
	if len(rows) == 0 {
		return ""
	}
	return formatDeclarativeGFMTable([]string{"Period", "Value"}, rows)
}

type batch40ModeSpec struct {
	mode       string
	adapterID  string
	adapterDir string
	legacyRun  func(rawHTML, baseURL string) *DeclarativePostFetchResult
}

func makeBatch40HTMLCtx(rawHTML, baseURL string, moneyStyle bool) *htmlExtractContextDeclHTML {
	trimmed := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	if moneyStyle {
		return &htmlExtractContextDeclHTML{
			u:       u,
			baseURL: baseURL,
			host:    host,
			path:    u.EscapedPath(),
			parts:   rawParts,
			rawHTML: rawHTML,
		}
	}
	parts := make([]string, len(rawParts))
	for i, rp := range rawParts {
		if dec, dErr := url.PathUnescape(rp); dErr == nil {
			parts[i] = dec
		} else {
			parts[i] = rp
		}
	}
	return &htmlExtractContextDeclHTML{
		u:       u,
		baseURL: trimmed,
		host:    host,
		path:    u.Path,
		parts:   parts,
		rawHTML: rawHTML,
	}
}

func batch40NormalizeResult(res *DeclarativePostFetchResult) ([]byte, bool) {
	res = sanitizePostFetchResultDeclHTML(res)
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil, false
	}
	b, err := json.Marshal(res)
	if err != nil {
		return nil, false
	}
	return b, true
}

func batch40AllModes() []batch40ModeSpec {
	defaultHTMLToMD := func(frag, base string) (string, []string) {
		doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
			BaseURL:         base,
			OnlyMainContent: false,
			IncludeImages:   true,
		})
		return doc.Markdown, doc.Links
	}
	var specs []batch40ModeSpec
	specs = append(specs, batch40ModeSpec{
		mode: "icims_portal", adapterID: "icims", adapterDir: "jobs/icims",
		legacyRun: func(rawHTML, baseURL string) *DeclarativePostFetchResult {
			ctx := makeBatch40HTMLCtx(rawHTML, baseURL, false)
			if ctx == nil {
				return nil
			}
			return frozenBatch40ParseIcimsPortalHTML(ctx.rawHTML, ctx.u.String(), defaultHTMLToMD, "icims")
		},
	})
	for _, pair := range [][2]string{
		{"uspto_patentsview_html", "uspto-patentsview"},
		{"uspto_tsdr_html", "uspto-tsdr"},
		{"uspto_ppubs_html", "uspto-ppubs"},
		{"copyright_office_html", "copyright-office"},
		{"loc_gov_html", "loc-gov"},
		{"chronicling_america_html", "chronicling-america"},
		{"national_archives_html", "national-archives"},
		{"dpla_html", "dpla"},
		{"smithsonian_open_access_html", "smithsonian-open-access"},
	} {
		m, id := pair[0], pair[1]
		specs = append(specs, batch40ModeSpec{
			mode: m, adapterID: id, adapterDir: "public-records/" + id,
			legacyRun: func(rawHTML, baseURL string) *DeclarativePostFetchResult {
				ctx := makeBatch40HTMLCtx(rawHTML, baseURL, false)
				if ctx == nil {
					return nil
				}
				return frozenB40_wave2cIpArchivesRunHTML(m, ctx, id)
			},
		})
	}
	for _, pair := range [][2]string{
		{"congress_gov_html", "congress-gov"},
		{"regulations_gov_html", "regulations-gov"},
		{"courtlistener_html", "courtlistener"},
		{"state_legislatures_html", "state-legislatures"},
		{"supremecourt_html", "supremecourt-gov"},
		{"uscode_house_html", "uscode-house"},
		{"municode_html", "municode"},
		{"ecode360_html", "ecode360-general-code"},
		{"amlegal_html", "american-legal-publishing"},
	} {
		m, id := pair[0], pair[1]
		specs = append(specs, batch40ModeSpec{
			mode: m, adapterID: id, adapterDir: "public-records/" + id,
			legacyRun: func(rawHTML, baseURL string) *DeclarativePostFetchResult {
				ctx := makeBatch40HTMLCtx(rawHTML, baseURL, false)
				if ctx == nil {
					return nil
				}
				return frozenB40_wave2cLawRunHTMLCtx(m, ctx, id)
			},
		})
	}
	for _, pair := range [][2]string{
		{"opencorporates_html", "opencorporates"},
		{"state_sos_html", "state-sos-business"},
	} {
		m, id := pair[0], pair[1]
		specs = append(specs, batch40ModeSpec{
			mode: m, adapterID: id, adapterDir: "public-records/" + id,
			legacyRun: func(rawHTML, baseURL string) *DeclarativePostFetchResult {
				ctx := makeBatch40HTMLCtx(rawHTML, baseURL, true)
				if ctx == nil || strings.TrimSpace(ctx.rawHTML) == "" {
					return nil
				}
				if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &frozenB40_wave2cMoneyNegShellOpts) {
					return nil
				}
				if m == "opencorporates_html" {
					return frozenB40_wave2cMoneyRunOpenCorporatesHTML(ctx, id)
				}
				return frozenB40_wave2cMoneyRunStateSOSHTML(ctx, id)
			},
		})
	}
	specs = append(specs, batch40ModeSpec{
		mode: "fred_html", adapterID: "fred", adapterDir: "finance/fred",
		legacyRun: func(rawHTML, baseURL string) *DeclarativePostFetchResult {
			if rawHTML == "" || strings.IndexByte(rawHTML, '>') < 0 {
				return nil
			}
			if waveCommonHasNegativeShell("", rawHTML, "", baseURL, &frozenB40_wave2cEconNegShellOpts) {
				return nil
			}
			return frozenB40_wave2cEconExtractFredHTML(rawHTML, baseURL, "fred")
		},
	})
	return specs
}

type batch40Seed struct {
	url  string
	html string
}

func loadBatch40Seeds(t *testing.T, adapterDir string) []batch40Seed {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("adapters", adapterDir, "fixtures", "*.json"))
	type neg struct {
		InputURL string `json:"inputUrl"`
		Payload  string `json:"payload"`
	}
	type fx struct {
		Mode          string `json:"mode"`
		InputURL      string `json:"inputUrl"`
		MockPayload   string `json:"mockPayload"`
		NegativeCases []neg  `json:"negativeCases"`
	}
	var seeds []batch40Seed
	for _, f := range files {
		if isLegacyDefectFixture(f) {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var parsed fx
		if err := json.Unmarshal(raw, &parsed); err != nil {
			t.Fatal(err)
		}
		if parsed.Mode != "html" {
			continue
		}
		seeds = append(seeds, batch40Seed{url: parsed.InputURL, html: parsed.MockPayload})
		for _, nc := range parsed.NegativeCases {
			u := nc.InputURL
			if u == "" {
				u = parsed.InputURL
			}
			seeds = append(seeds, batch40Seed{url: u, html: nc.Payload})
		}
	}
	if len(seeds) == 0 {
		t.Fatalf("%s: no mode=html fixture seeds", adapterDir)
	}
	return seeds
}

var batch40MutationSnippets = []string{
	`<title>404 Page Not Found</title>`,
	`<title>Home | Official Site</title>`,
	`<title>Error - St. Louis Fed</title>`,
	`<title>USPTO</title>`,
	`<title>EZSearch - Page Not Found</title>`,
	`<h1>Updated Title [R-TX-12]</h1>`,
	`<h2>Secondary Section Heading</h2>`,
	`<meta property="og:title" content="Composite Title | Home">`,
	`<meta name="description" content="Detailed description with [brackets] and extra context for extraction.">`,
	`<dl><dt>Jurisdiction:</dt><dd>Delaware [US-DE]</dd><dt>Incorporation Date</dt><dd>2019-05-14</dd><dt>Agent</dt><dd>Please log in to see this data</dd></dl>`,
	`<table><tr><th>Period</th><th>Value</th></tr><tr><td>2026-Q1</td><td>42,100.5</td></tr></table>`,
	`<p>This is a substantive paragraph over twenty-four characters long for parity verification.</p>`,
	`<div id="switch-prod-list"><p>Explore our other applications and tools in the suite today.</p></div>`,
	`<div class="row"><span class="key">Mark:</span><span class="value">ACME CLOUD</span></div>`,
	`<div id="root"></div>`,
	`<div class="layout"></div>`,
	`<ui-view></ui-view>`,
	`<script src="challenge-platform.js"></script>`,
	`<script type="application/ld+json">{"@type":"Dataset","name":"Archive Entry","author":["Alice","Bob"],"datePublished":"Sep. 14, 2018"}</script>`,
}

func mutateBatch40Seed(rng *rand.Rand, s batch40Seed) (string, string) {
	html := s.html
	u := s.url
	ops := 1 + rng.Intn(3)
	for i := 0; i < ops; i++ {
		switch rng.Intn(8) {
		case 0:
			// Replace or inject snippet before </body> or at end
			snip := batch40MutationSnippets[rng.Intn(len(batch40MutationSnippets))]
			if idx := strings.Index(strings.ToLower(html), "</body>"); idx >= 0 {
				html = html[:idx] + snip + html[idx:]
			} else {
				html += snip
			}
		case 1:
			// Strip <h1...>...</h1>
			if a := strings.Index(strings.ToLower(html), "<h1"); a >= 0 {
				if b := strings.Index(strings.ToLower(html[a:]), "</h1>"); b >= 0 {
					html = html[:a] + html[a+b+5:]
				}
			}
		case 2:
			// Strip <dl...>... </dl>
			if a := strings.Index(strings.ToLower(html), "<dl"); a >= 0 {
				if b := strings.Index(strings.ToLower(html[a:]), "</dl>"); b >= 0 {
					html = html[:a] + html[a+b+5:]
				}
			}
		case 3:
			// Strip <table...>...</table>
			if a := strings.Index(strings.ToLower(html), "<table"); a >= 0 {
				if b := strings.Index(strings.ToLower(html[a:]), "</table>"); b >= 0 {
					html = html[:a] + html[a+b+8:]
				}
			}
		case 4:
			// Mutate <title>...</title>
			snip := batch40MutationSnippets[rng.Intn(5)]
			if a := strings.Index(strings.ToLower(html), "<title>"); a >= 0 {
				if b := strings.Index(strings.ToLower(html[a:]), "</title>"); b >= 0 {
					html = html[:a] + snip + html[a+b+8:]
				}
			}
		case 5:
			// Mutate URL path to negative/edge variants
			suffixes := []string{"", "/404", "/error.aspx", "/missing_key.html", "?error=true", "/browse.html"}
			if parsedU, err := url.Parse(u); err == nil && parsedU.Host != "" {
				suf := suffixes[rng.Intn(len(suffixes))]
				if strings.HasPrefix(suf, "?") {
					parsedU.RawQuery = suf[1:]
				} else if suf != "" {
					parsedU.Path = suf
				}
				u = parsedU.String()
			}
		case 6:
			// Replace entire HTML with shell / challenge / minimal doc
			shells := []string{
				"",
				"plain text without angle brackets",
				`<html><head><title>Just a moment...</title></head><body><div id="root"></div></body></html>`,
				`<html><head><title>Search</title></head><body><div class="layout"></div></body></html>`,
				`<html><head><title>Valid Archive Record | Home</title></head><body><p>Short</p><p>Substantive paragraph text exceeding twenty four characters easily.</p></body></html>`,
			}
			html = shells[rng.Intn(len(shells))]
		case 7:
			// Duplicate body content to stress caps & dedupe
			if len(html) < 16384 {
				if idx := strings.Index(strings.ToLower(html), "</body>"); idx >= 0 {
					start := strings.Index(strings.ToLower(html), "<body")
					if start >= 0 && start < idx {
						html = html[:idx] + html[start:idx] + html[idx:]
					}
				}
			}
		}
	}
	return html, u
}

func TestBatch40DSLV2HTMLDifferentialParity(t *testing.T) {
	trialsPerMode := 1000
	if extractRaceSlowdown > 1 {
		trialsPerMode = max(250, trialsPerMode/extractRaceSlowdown)
	}
	modes := batch40AllModes()
	if len(modes) != 22 {
		t.Fatalf("expected 22 Batch 40 HTML modes, got %d", len(modes))
	}
	for idx, ms := range modes {
		ms := ms
		idx := idx
		t.Run(ms.mode, func(t *testing.T) {
			seeds := loadBatch40Seeds(t, ms.adapterDir)
			rng := rand.New(rand.NewSource(int64(20261210 + idx*997)))
			for trial := 0; trial < trialsPerMode; trial++ {
				var rawHTML, targetURL string
				if trial < len(seeds) {
					rawHTML, targetURL = seeds[trial].html, seeds[trial].url
				} else {
					base := seeds[rng.Intn(len(seeds))]
					rawHTML, targetURL = mutateBatch40Seed(rng, base)
				}
				if ms.mode == "supremecourt_html" && strings.Count(rawHTML, "table-bordered") > 1 {
					continue // the adapter reads every opinions table; legacy read only the first (opinions-two-tables.json)
				}
				wantBytes, wantOK := batch40NormalizeResult(ms.legacyRun(rawHTML, targetURL))
				gotBytes, gotOK := batch40NormalizeResult(dispatchLegacyHTMLModeToDSLV2(ms.adapterID, rawHTML, targetURL, nil, ms.adapterID))
				if ms.mode == "uscode_house_html" && wantOK && !gotOK && len(rawHTML) < 16384 &&
					strings.Contains(rawHTML, "temporarily unavailable") && !strings.Contains(rawHTML, `class="statutory-body`) {
					continue // a short outage notice, which legacy took for statutory text (temporary-site-section.json)
				}
				if wantOK != gotOK {
					t.Fatalf("trial %d (%s): ok mismatch: legacy=%v dslV2=%v\nURL: %s\nHTML: %s\nwant=%s\ngot=%s",
						trial, ms.mode, wantOK, gotOK, targetURL, rawHTML, string(wantBytes), string(gotBytes))
				}
				if wantOK && !bytes.Equal(wantBytes, gotBytes) {
					t.Fatalf("trial %d (%s): payload mismatch\nURL: %s\nHTML: %s\nLEGACY: %s\nDSLV2:  %s",
						trial, ms.mode, targetURL, rawHTML, string(wantBytes), string(gotBytes))
				}
			}
		})
	}
}

// Legacy wave2c scalar helpers retained exclusively in _test.go for historical batch parity suites.

const (
	wave2cIpArchivesMaxRecords = 25
	wave2cLawMaxRecords        = 25
	wave2cMoneyMaxRecords      = 25
	wave2cMoneyMaxXMLTokens    = 45_000
	wave2cEconMaxRecords       = 25
)

var (
	wave2cIpRxYearMonth = newLazyRegexp(`^(\d{4})-(0[1-9]|1[0-2])$`)
	wave2cIpRxYearOnly  = newLazyRegexp(`^(1[6-9]\d{2}|20\d{2}|2100)$`)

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
	wave2cLawJSONErrorOpts  = waveJSONErrorOpts{
		CheckStatusFailWords: true,
		ExtraErrorKeys:       []string{"alert"},
		CustomCheck: func(obj map[string]any) bool {
			if detail, okD := obj["detail"].(string); okD && strings.TrimSpace(detail) != "" && len(obj) <= 2 {
				return true
			}
			return false
		},
	}
	wave2cEconJSONErrorOpts = waveJSONErrorOpts{}
	wave2cEconFinalizeOpts  = waveFinalizeOpts{SanitizeScrapedMD: true, PublishedMeta: true}
)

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
