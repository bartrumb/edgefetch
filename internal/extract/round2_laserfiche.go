package extract

import (
	"net/url"
	"strings"
)

// ── #208 Laserfiche WebLink public document portals ─────────────────────────────────────────
//
// WebLink's HTML pages sit behind a CookieCheck.aspx redirect, while the JSON services
// (DocumentService.aspx/GetBasicDocumentInfo, FolderListingService.aspx/GetFolderListing2) are formatted
// by pure-data dslV2 routes in internal/extract/adapters/public-records/laserfiche-weblink/adapter.yaml.

// round2RunLaserficheMissingRepo answers WebLink links that lack `repo`. Without a session cookie
// WebLink serves only its "Cookies are not enabled" page and the JSON services need the repository
// name, so there is no cookieless way to discover it. Return a clear, actionable error instead of
// rendering the error page as content.
// round2IsLaserficheCookieError fingerprints WebLink's "Cookies are not enabled" CookieCheck page
// across both localized and unlocalized WebLink resource-token shells.
func round2IsLaserficheCookieError(rawHTML string) bool {
	return (round2HasFold(rawHTML, "cookies are not enabled") && round2HasFold(rawHTML, "weblink", "laserfiche")) ||
		(round2HasFold(rawHTML, "str_error_page_title") && round2HasFold(rawHTML, "index_cookie_warning"))
}

var round2RxLaserficheRepoName = newLazyRegexp(`\\?"repoName\\?"\s*:\s*\\?"([^"\\]{1,120})\\?"`)

func round2RunLaserficheCrawlerPreRender(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	if !round2HasFold(rawHTML, "crawlerprerender") || waveCommonHasNegativeShell("", rawHTML, "", base.String(), &wave2dDevNegShellOpts) {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, round2MaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("title"), 160)
	if title != "" && (waveCommonIsNegativeTitle(title, &wave3GovTitleOpts) || waveCommonIsGenericTitle(title, &wave3GovTitleOpts)) {
		return nil
	}
	if title == "" {
		if cfg := wave3GovExtractBalancedJSONAfterNeedle(rawHTML, "str_json:", 8192); cfg != nil {
			if rn := wave3GovPlain(cfg["repoName"], 120); rn != "" {
				title = rn
			}
		}
		if title == "" {
			if m := round2RxLaserficheRepoName.FindStringSubmatch(rawHTML); len(m) >= 2 {
				title = SanitizeSchemaPlainField(m[1], 120)
			}
		}
		if title == "" {
			title = "Laserfiche WebLink Repository"
		}
	}
	var links []string
	var recs []map[string]any
	seen := map[string]bool{}
	for _, a := range doc.Select("#CrawlerPreRender a[href], span#CrawlerPreRender a[href], a[href]", 80) {
		if len(recs) >= round2MaxRecords {
			break
		}
		txt := strings.TrimSpace(SanitizeSchemaPlainField(a.Text(), 240))
		if txt == "" || txt == "STR_HOME" || txt == "STR_SEARCH" || txt == "STR_MY_WEBLINK" || txt == "STR_ABOUT" {
			continue
		}
		href := round2Abs(base, a.AttrOrEmpty("href"))
		lowU := strings.ToLower(href)
		if href == "" || seen[href] || (!strings.Contains(lowU, "docview.aspx") && !strings.Contains(lowU, "browse.aspx") && !strings.Contains(lowU, "electronicfile.aspx")) {
			continue
		}
		seen[href] = true
		links = append(links, href)
		recs = append(recs, map[string]any{"source": "laserfiche-weblink", "title": txt, "url": href})
	}
	if len(recs) == 0 {
		return nil
	}
	var sb strings.Builder
	sb.WriteString("# " + round2Inline(title) + "\n\n")
	round2Bullet(&sb, "Platform", "Laserfiche WebLink (`"+base.Hostname()+"`)")
	sb.WriteString("\n## Repository Contents\n\n")
	for _, r := range recs {
		sb.WriteString("- " + round2Link(r["title"].(string), r["url"].(string)) + "\n")
	}
	return &DeclarativePostFetchResult{
		ExtractorID:  extractorID,
		Title:        title,
		Markdown:     sb.String(),
		Links:        links,
		ReplaceLinks: true,
		Records:      recs,
		Total:        round2Total(len(recs)),
		Returned:     round2Total(len(recs)),
	}
}

func round2RunLaserficheMissingRepo(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	if !round2IsLaserficheCookieError(rawHTML) {
		return round2RunLaserficheCrawlerPreRender(rawHTML, base, extractorID)
	}
	if base.Query().Get("repo") != "" {
		return nil
	}
	id := base.Query().Get("id")
	if id == "" {
		id = base.Query().Get("startid")
	}
	if id == "" {
		return nil
	}
	var sb strings.Builder
	sb.WriteString("# Laserfiche WebLink: missing `repo` parameter\n\n")
	sb.WriteString("This WebLink portal only serves its records to visitors with a session cookie, which EdgeFetch does not keep. " +
		"Its document and folder services work without one, but they need the repository name, and this link does not include it.\n\n")
	round2Bullet(&sb, "Portal", "`"+base.Hostname()+"`")
	if id != "" {
		round2Bullet(&sb, "Entry ID", "`"+round2Inline(id)+"`")
	}
	sb.WriteString("\nAdd `&repo=REPOSITORY_NAME` to the URL and fetch it again, for example `" +
		round2Inline(base.Path) + "?id=" + round2Inline(id) + "&repo=REPOSITORY_NAME`. " +
		"WebLink share links and the portal's own Browse and Search links include `repo=`.\n")
	return &DeclarativePostFetchResult{ExtractorID: extractorID, Title: "Laserfiche WebLink: missing repo parameter",
		Markdown: sb.String(), Records: []map[string]any{{"error": "missing_repo_parameter", "host": base.Hostname(), "entryId": id}},
		Total: round2Total(0), Returned: round2Total(0)}
}
