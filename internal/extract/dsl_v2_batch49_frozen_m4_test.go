package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// b49PlainText makes the frozen Go read text fields the way the specs do: tags are removed, where the Go kept them as
// "&lt;b>" text (or, in a description, joined the words on both sides).
var b49PlainText = false

func b49Text(s string) string {
	if b49PlainText {
		s = SanitizeSchemaPlainField(s, 4000)
	}
	return SanitizeScrapedMeta(s)
}

// b49Segment keeps the link of an id with parentheses: the Go left them in the path and then refused the address.
func b49Segment(s string) string {
	if b49PlainText {
		return strings.NewReplacer("(", "%28", ")", "%29").Replace(encodePathPcharSegment(s))
	}
	return encodePathPcharSegment(s)
}

func b49RunUkgProHTMLExtractorDeclHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	pathLow := strings.ToLower(ctx.path)
	if !strings.Contains(pathLow, "/jobboard") || strings.Contains(pathLow, "/jobboardview") {
		return nil
	}
	var records []map[string]any
	if loc := reUKGPreloadedDeclHTML.FindStringIndex(ctx.rawHTML); loc != nil {
		if balanced, _, okB := extractBalancedJSObjectAtM4(ctx.rawHTML, loc[1], 1_500_000); okB {
			if state := decodeJSOrJSONObjectM4(balanced); state != nil {
				if opps, okO := caseInsensitiveFieldM4(state, "opportunities", "jobs").([]any); okO {
					for _, el := range opps {
						if len(records) >= 250 {
							break
						}
						obj, okM := el.(map[string]any)
						if !okM {
							continue
						}
						title := b49Text(strFieldM4(obj, "Title", "title", "JobTitle", "jobTitle"))
						if title == "" {
							continue
						}
						id := b49Text(strFieldM4(obj, "Id", "id"))
						locStr := b49Text(strFieldM4(obj, "Location", "location", "Locations"))
						comp := b49Text(strFieldM4(obj, "Compensation", "compensation", "Salary", "salary"))
						posted := b49Text(strFieldM4(obj, "PostedDate", "postedDate", "postedAt"))
						if len(posted) > 10 {
							posted = sliceRunesMax(posted, 10)
						}
						applyURL := strFieldM4(obj, "ApplyUrl", "applyUrl", "Url", "url")
						if applyURL == "" {
							applyURL = ctx.baseURL
						}
						rec := map[string]any{
							"title":  title,
							"source": "ukg",
						}
						if id != "" {
							rec["id"] = id
						}
						if locStr != "" {
							rec["location"] = locStr
							rec["locations"] = []string{locStr}
						}
						if comp != "" {
							rec["compensation"] = comp
						}
						if posted != "" {
							rec["postedAt"] = posted
						}
						if isSafePublicHTTPSFeedURL(applyURL) {
							rec["url"] = applyURL
							rec["applyUrl"] = applyURL
						}
						records = append(records, rec)
					}
				}
			}
		}
	}
	if len(records) == 0 {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, 0)
	title := SanitizeScrapedMeta(strings.TrimSpace(doc.Text("h1")))
	if title == "" {
		title = SanitizeScrapedMeta(strings.TrimSpace(doc.Text("title")))
	}
	if title == "" {
		title = "UKG Pro Job Board"
	}
	md, links, _ := formatJobsBoardMarkdownAndRecordsM4(title, records)
	total := len(records)
	ret := len(records)
	trunc := false
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    md,
		Links:       links,
		Records:     records,
		Total:       &total,
		Returned:    &ret,
		Truncated:   &trunc,
	}
}

func b49RunPaylocityHTMLExtractorDeclHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	loc := rePaylocityPageDataDeclHTML.FindStringIndex(ctx.rawHTML)
	if loc == nil {
		return nil
	}
	balanced, _, okB := extractBalancedJSObjectAtM4(ctx.rawHTML, loc[1], 1_500_000)
	if !okB {
		return nil
	}
	state := decodeJSOrJSONObjectM4(balanced)
	if state == nil {
		return nil
	}
	rawJobs, okJ := caseInsensitiveFieldM4(state, "Jobs", "jobs").([]any)
	if !okJ || len(rawJobs) == 0 {
		return nil
	}
	var records []map[string]any
	for _, el := range rawJobs {
		if len(records) >= 250 {
			break
		}
		obj, okM := el.(map[string]any)
		if !okM {
			continue
		}
		title := b49Text(strFieldM4(obj, "Title", "title", "JobTitle", "jobTitle"))
		if title == "" {
			continue
		}
		rawJobID := strFieldM4(obj, "JobId", "jobId", "Id", "id")
		jobID := b49Text(rawJobID)
		locStr := b49Text(strFieldM4(obj, "LocationName", "locationName", "Location", "location"))
		posted := b49Text(strFieldM4(obj, "PublishedDate", "publishedDate", "PostedDate"))
		if len(posted) > 10 {
			posted = sliceRunesMax(posted, 10)
		}
		jobURL := strFieldM4(obj, "JobUrl", "jobUrl", "ApplyUrl", "applyUrl", "Url", "url")
		if jobURL == "" && isSafePathSegmentM4(rawJobID) {
			jobURL = "https://recruiting.paylocity.com/Recruiting/Jobs/Details/" + b49Segment(StripInvisibleSchemaChars(rawJobID))
		}
		rec := map[string]any{
			"title":  title,
			"source": "paylocity",
		}
		if jobID != "" {
			rec["id"] = jobID
		}
		if locStr != "" {
			rec["location"] = locStr
			rec["locations"] = []string{locStr}
		}
		if posted != "" {
			rec["postedAt"] = posted
		}
		if isSafePublicHTTPSFeedURL(jobURL) {
			rec["url"] = jobURL
			rec["applyUrl"] = jobURL
		}
		records = append(records, rec)
	}
	if len(records) == 0 {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, 0)
	title := SanitizeScrapedMeta(strings.TrimSpace(doc.Text("h1")))
	if title == "" {
		title = SanitizeScrapedMeta(strings.TrimSpace(doc.Text("title")))
	}
	if title == "" {
		title = "Paylocity Job Board"
	}
	md, links, _ := formatJobsBoardMarkdownAndRecordsM4(title, records)
	total := len(records)
	ret := len(records)
	trunc := false
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    md,
		Links:       links,
		Records:     records,
		Total:       &total,
		Returned:    &ret,
		Truncated:   &trunc,
	}
}

func b49ExtractDoverLocationsM4(obj map[string]any) (string, []string) {
	var locs []string
	seen := make(map[string]bool)
	addLoc := func(raw string) {
		clean := b49Text(strings.TrimSpace(raw))
		if clean == "" || seen[clean] {
			return
		}
		seen[clean] = true
		locs = append(locs, clean)
	}
	if scalar := strFieldM4(obj, "location", "locationName"); scalar != "" {
		addLoc(scalar)
	}
	if rawLocs := caseInsensitiveFieldM4(obj, "locations"); rawLocs != nil {
		switch lv := rawLocs.(type) {
		case string:
			addLoc(lv)
		case []any:
			for _, el := range lv {
				switch item := el.(type) {
				case string:
					addLoc(item)
				case map[string]any:
					if nm := strFieldM4(item, "name", "location", "city", "label", "title"); nm != "" {
						addLoc(nm)
					}
				}
			}
		case map[string]any:
			if nm := strFieldM4(lv, "name", "location", "city", "label", "title"); nm != "" {
				addLoc(nm)
			}
		}
	}
	if len(locs) == 0 {
		return "", nil
	}
	return strings.Join(locs, "; "), locs
}

func b49ExtractDoverCompensationM4(obj map[string]any) string {
	if scalar := strFieldM4(obj, "compensation", "salary"); scalar != "" {
		return b49Text(scalar)
	}
	cMin := strFieldM4(obj, "compensation_min", "compensationMin", "salary_min", "salaryMin")
	cMax := strFieldM4(obj, "compensation_max", "compensationMax", "salary_max", "salaryMax")
	curr := strFieldM4(obj, "compensation_currency", "compensationCurrency", "currency")
	if cMin == "" && cMax == "" {
		if rawComp := caseInsensitiveFieldM4(obj, "compensation", "salary"); rawComp != nil {
			if cm, ok := rawComp.(map[string]any); ok {
				cMin = strFieldM4(cm, "min", "minValue", "minimum")
				cMax = strFieldM4(cm, "max", "maxValue", "maximum")
				if curr == "" {
					curr = strFieldM4(cm, "currency")
				}
			}
		}
	}
	if cMin == "" && cMax == "" {
		return ""
	}
	if b49PlainText {
		cMin, cMax, curr = b49Text(cMin), b49Text(cMax), b49Text(curr)
	}
	var rangeStr string
	switch {
	case cMin != "" && cMax != "":
		rangeStr = cMin + " - " + cMax
	case cMin != "":
		rangeStr = cMin + "+"
	default:
		rangeStr = "up to " + cMax
	}
	if curr != "" {
		return b49Text(curr + " " + rangeStr)
	}
	return b49Text(rangeStr)
}

func b49RunDoverHTMLExtractorDeclHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	inner, ok := findElementInnerLinearDeclHTML(ctx.rawHTML, "script", func(a string) bool {
		id, _ := getAttrValueLinearDeclHTML(a, "id")
		return id == "__NEXT_DATA__"
	}, 0)
	if !ok {
		return nil
	}
	var root map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(inner)), &root); err != nil || root == nil {
		return nil
	}
	props, _ := caseInsensitiveFieldM4(root, "props").(map[string]any)
	pageProps, _ := caseInsensitiveFieldM4(props, "pageProps").(map[string]any)
	if pageProps == nil {
		return nil
	}
	companyName := ""
	companySlug := ""
	if coObj, okC := caseInsensitiveFieldM4(pageProps, "company").(map[string]any); okC {
		companyName = b49Text(strFieldM4(coObj, "name"))
		companySlug = strFieldM4(coObj, "slug")
	}
	if companySlug == "" && len(ctx.parts) >= 2 && strings.EqualFold(ctx.parts[0], "jobs") {
		companySlug = ctx.parts[1]
	}
	var rawJobs []any
	for _, key := range []string{"jobs", "jobPostings", "openRoles"} {
		if arr, okA := caseInsensitiveFieldM4(pageProps, key).([]any); okA && len(arr) > 0 {
			rawJobs = arr
			break
		}
	}
	if len(rawJobs) == 0 {
		return nil
	}
	var records []map[string]any
	for _, el := range rawJobs {
		if len(records) >= 250 {
			break
		}
		obj, okM := el.(map[string]any)
		if !okM {
			continue
		}
		title := b49Text(strFieldM4(obj, "title", "JobTitle", "jobTitle", "Title"))
		if title == "" {
			continue
		}
		id := b49Text(strFieldM4(obj, "id"))
		locStr, locList := b49ExtractDoverLocationsM4(obj)
		jobURL := strFieldM4(obj, "url", "applyUrl")
		if jobURL != "" && strings.HasPrefix(jobURL, "/") && !strings.HasPrefix(jobURL, "//") && ctx.u != nil {
			if ref, err := url.Parse(jobURL); err == nil {
				jobURL = ctx.u.ResolveReference(ref).String()
			}
		}
		if jobURL == "" {
			if slug := strFieldM4(obj, "slug"); isSafePathSegmentM4(slug) {
				if ctx.host == "app.dover.com" || (strings.HasSuffix(ctx.host, ".dover.com") && len(ctx.parts) >= 2 && strings.EqualFold(ctx.parts[0], "jobs")) {
					if isSafePathSegmentM4(companySlug) {
						jobURL = "https://app.dover.com/apply/" + b49Segment(StripInvisibleSchemaChars(companySlug)) + "/" + b49Segment(slug)
					} else if companySlug == "" {
						jobURL = "https://app.dover.com/apply/" + b49Segment(slug)
					}
				} else if ctx.u != nil {
					basePath := strings.TrimRight(ctx.u.Path, "/")
					jobURL = ctx.u.Scheme + "://" + ctx.u.Host + basePath + "/" + b49Segment(slug)
				}
			}
		}
		if jobURL == "" {
			jobURL = ctx.baseURL
		}
		comp := b49ExtractDoverCompensationM4(obj)
		posted := b49Text(strFieldM4(obj, "postedAt", "publishedAt", "createdAt"))
		desc := strFieldM4(obj, "description")
		if !b49PlainText {
			desc = stripTagsInlineLinear(desc)
		}
		desc = b49Text(desc)
		rec := map[string]any{
			"title":  title,
			"source": "dover",
		}
		if id != "" {
			rec["id"] = id
		}
		if companyName != "" {
			rec["company"] = companyName
		}
		if locStr != "" {
			rec["location"] = locStr
			rec["locations"] = locList
		}
		if comp != "" {
			rec["compensation"] = comp
		}
		if posted != "" {
			rec["postedAt"] = posted
		}
		if desc != "" {
			rec["description"] = sliceRunesMax(desc, 1000)
		}
		if isSafePublicHTTPSFeedURL(jobURL) {
			rec["url"] = jobURL
			rec["applyUrl"] = jobURL
		}
		records = append(records, rec)
	}
	if len(records) == 0 {
		return nil
	}
	boardTitle := "Dover Job Board"
	if companyName != "" {
		boardTitle = SanitizeScrapedMeta(fmt.Sprintf("%s — Dover Job Board (%d open roles)", companyName, len(records)))
	}
	md, links, _ := formatJobsBoardMarkdownAndRecordsM4(boardTitle, records)
	total := len(records)
	ret := len(records)
	trunc := false
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       boardTitle,
		Markdown:    md,
		Links:       links,
		Records:     records,
		Total:       &total,
		Returned:    &ret,
		Truncated:   &trunc,
	}
}

var (
	reUKGPreloadedDeclHTML      = newLazyRegexp(`(?i)window\.__PRELOADED_STATE__\s*=`)
	rePaylocityPageDataDeclHTML = newLazyRegexp(`(?i)window\.pageData\s*=`)
)

func isSafePathSegmentM4(seg string) bool {
	return seg != "" && seg != "." && seg != ".."
}

func formatJobsBoardMarkdownAndRecordsM4(boardTitle string, rows []map[string]any) (string, []string, [][]string) {
	var links []string
	seenLink := make(map[string]bool)
	var tableRows [][]string
	for _, r := range rows {
		title := strFieldM4(r, "title")
		loc := strFieldM4(r, "location")
		if loc == "" {
			loc = "-"
		}
		posted := strFieldM4(r, "postedAt")
		if posted == "" {
			posted = "-"
		} else if len(posted) > 10 {
			posted = sliceRunesMax(posted, 10)
		}
		u := strFieldM4(r, "url", "applyUrl")
		if isSafePublicHTTPSFeedURL(u) && !seenLink[u] {
			seenLink[u] = true
			links = append(links, u)
		}
		titleCell := escapeTableCellM4(title)
		if isSafePublicHTTPSFeedURL(u) {
			titleCell = fmt.Sprintf("[%s](%s)", escapeTableCellM4(title), PercentEncodeUnsafeRecordURLChars(u))
		}
		tableRows = append(tableRows, []string{
			titleCell,
			escapeTableCellM4(loc),
			escapeTableCellM4(posted),
		})
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(SanitizeScrapedMeta(boardTitle)))
	if len(tableRows) > 0 {
		blocks = append(blocks, formatDeclarativeGFMTable([]string{"Role", "Location", "Posted"}, tableRows))
	}
	return strings.Join(blocks, "\n\n"), links, tableRows
}

func decodeJSOrJSONObjectM4(raw string) map[string]any {
	var state map[string]any
	if json.Unmarshal([]byte(raw), &state) == nil && state != nil {
		return state
	}
	norm := normalizeJSObjectLiteralToJSONM4(raw)
	if json.Unmarshal([]byte(norm), &state) == nil && state != nil {
		return state
	}
	return nil
}
