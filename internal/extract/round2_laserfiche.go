package extract

import (
	"net/url"
	"strings"
)

// ── #208 Laserfiche WebLink public document portals ─────────────────────────────────────────
//
// WebLink's HTML pages sit behind a CookieCheck.aspx redirect, but the JSON services the page
// calls (DocumentService.aspx/GetBasicDocumentInfo, FolderListingService.aspx/GetFolderListing2)
// answer plain anonymous POSTs given the repository name and entry id. No cookies are used.

func round2WebLinkURL(host, vdir, page, repo, id string) string {
	if host == "" || vdir == "" || id == "" {
		return ""
	}
	q := url.Values{}
	q.Set("id", id)
	if repo != "" {
		q.Set("repo", repo)
	}
	return "https://" + host + "/" + url.PathEscape(vdir) + "/" + page + "?" + q.Encode()
}

// round2WebLinkPath renders a WebLink folder path like `\Policies\Doc` as "Policies / Doc".
func round2WebLinkPath(v any) string {
	return strings.ReplaceAll(strings.Trim(round2Plain(v, 500), `\ `), `\`, " / ")
}

func round2FormatLaserficheDoc(parsed any, host string, params map[string]string) *DeclarativeFormattedDoc {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil
	}
	data, _ := obj["data"].(map[string]any)
	if data == nil {
		return nil
	}
	name := round2Plain(data["name"], 300)
	meta, _ := data["metadata"].(map[string]any)
	if name == "" || meta == nil {
		// Unknown entry or wrong repository: WebLink answers with an all-null shell.
		return nil
	}
	id := round2Plain(data["id"], 20)
	repo, vdir := params["repo"], params["vdir"]
	pages, _ := jsonValueToFloat(data["pageCount"])
	rec := map[string]any{"name": name, "entryId": id, "pageCount": int(pages)}
	set := func(k, v string) {
		if v != "" {
			rec[k] = v
		}
	}
	set("path", round2WebLinkPath(meta["path"]))
	set("template", round2Plain(meta["templateName"], 160))
	set("created", round2Plain(meta["created"], 40))
	set("modified", round2Plain(meta["modified"], 40))
	set("extension", round2Plain(data["extension"], 20))
	docURL := round2WebLinkURL(host, vdir, "DocView.aspx", repo, id)
	parentURL := ""
	if pid := round2Plain(data["parentId"], 20); pid != "" && pid != "0" {
		parentURL = round2WebLinkURL(host, vdir, "Browse.aspx", repo, pid)
		set("parentFolderUrl", parentURL)
	}
	set("url", docURL)
	var fields []string
	if fi, ok := meta["fInfo"].([]any); ok {
		for _, f := range fi {
			fm, _ := f.(map[string]any)
			k := round2Plain(fm["name"], 80)
			v := round2Text(fm["values"], 300)
			if v == "" {
				v = round2Plain(fm["value"], 300)
			}
			if k != "" && v != "" && len(fields) < 30 {
				fields = append(fields, k+": "+v)
			}
		}
	}
	if len(fields) > 0 {
		rec["fields"] = fields
	}
	var sb strings.Builder
	sb.WriteString("# " + round2Inline(name) + "\n\n")
	round2Bullet(&sb, "Repository", round2Inline(repo)+" (`"+host+"`, Laserfiche WebLink)")
	round2Bullet(&sb, "Entry ID", "`"+id+"`")
	for _, f := range []struct{ k, l string }{{"path", "Folder Path"}, {"template", "Template"}, {"created", "Created"}, {"modified", "Modified"}} {
		if v, _ := rec[f.k].(string); v != "" {
			round2Bullet(&sb, f.l, round2Inline(v))
		}
	}
	round2Bullet(&sb, "Pages", round2Countf("%d", int(pages)))
	if docURL != "" {
		round2Bullet(&sb, "Document", round2Link("Open in WebLink", docURL))
	}
	if parentURL != "" {
		round2Bullet(&sb, "Parent Folder", round2Link("Browse folder", parentURL))
	}
	if len(fields) > 0 {
		sb.WriteString("\n## Metadata Fields\n\n")
		for _, f := range fields {
			sb.WriteString("- " + round2Inline(f) + "\n")
		}
	}
	var links []string
	for _, l := range []string{docURL, parentURL} {
		if l != "" {
			links = append(links, l)
		}
	}
	mod, _ := rec["modified"].(string)
	return &DeclarativeFormattedDoc{Title: name, PublishedTime: mod, Markdown: sb.String(), Links: links,
		Records: []map[string]any{rec}, Total: round2Total(1), Returned: round2Total(1)}
}

func round2FormatLaserficheFolder(parsed any, host string, params map[string]string) *DeclarativeFormattedDoc {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil
	}
	data, _ := obj["data"].(map[string]any)
	if data == nil {
		return nil
	}
	if failed, _ := data["failed"].(bool); failed {
		return nil
	}
	results, ok := data["results"].([]any)
	if !ok {
		return nil
	}
	folderName := round2Plain(data["name"], 300)
	if folderName == "" && len(results) == 0 {
		return nil
	}
	colIdx := map[string]int{}
	if cols, ok := data["colTypes"].([]any); ok {
		for i, c := range cols {
			cm, _ := c.(map[string]any)
			if n := round2Plain(cm["name"], 60); n != "" {
				colIdx[n] = i
			}
		}
	}
	col := func(row []any, name string) string {
		if i, ok := colIdx[name]; ok && i < len(row) {
			return round2Plain(row[i], 120)
		}
		return ""
	}
	repo, vdir := params["repo"], params["vdir"]
	total := len(results)
	if n, ok := jsonValueToFloat(data["totalEntries"]); ok && int(n) > total {
		total = int(n)
	}
	path := round2WebLinkPath(data["path"])
	var recs []map[string]any
	var links []string
	var sb strings.Builder
	title := folderName
	if title == "" {
		title = "Laserfiche folder"
	}
	sb.WriteString("# " + round2Inline(title) + "\n\n")
	round2Bullet(&sb, "Repository", round2Inline(repo)+" (`"+host+"`, Laserfiche WebLink)")
	round2Bullet(&sb, "Folder Path", round2Inline(path))
	round2Bullet(&sb, "Entries", round2Countf("%d (showing %d)", total, min(len(results), round2MaxRecords)))
	sb.WriteString("\n")
	round2TableHeader(&sb, []string{"Name", "Type", "Pages", "Created", "Modified", "Template"})
	for _, el := range results {
		rm, ok := el.(map[string]any)
		if !ok || len(recs) >= round2MaxRecords {
			continue
		}
		name := round2Plain(rm["name"], 300)
		id := round2Plain(rm["entryId"], 20)
		if name == "" || id == "" {
			continue
		}
		row, _ := rm["data"].([]any)
		typ, _ := jsonValueToFloat(rm["type"])
		kind, page := "Document", "DocView.aspx"
		if int(typ) == 0 {
			kind, page = "Folder", "Browse.aspx"
		} else if int(typ) == -1 || int(typ) == 1 {
			kind = "Shortcut"
		}
		if isEdoc, _ := rm["isEdoc"].(bool); isEdoc {
			kind = "Electronic file"
			if ext := round2Plain(rm["extension"], 12); ext != "" {
				kind += " (" + ext + ")"
			}
		}
		href := round2WebLinkURL(host, vdir, page, repo, id)
		rec := map[string]any{"name": name, "entryId": id, "type": kind}
		for k, v := range map[string]string{"pageCount": col(row, "PageCount"), "created": col(row, "CreationDate"),
			"modified": col(row, "LastModified"), "template": col(row, "TemplateName"), "url": href} {
			if v != "" {
				rec[k] = v
			}
		}
		if href != "" {
			links = append(links, href)
		}
		round2TableRow(&sb, []string{round2Link(name, href), kind, round2Cell(col(row, "PageCount")), round2Cell(col(row, "CreationDate")),
			round2Cell(col(row, "LastModified")), round2Cell(col(row, "TemplateName"))})
		recs = append(recs, rec)
	}
	return &DeclarativeFormattedDoc{Title: title, Markdown: sb.String(), Links: links, Records: recs,
		Total: round2Total(total), Returned: round2Total(len(recs)), Truncated: wave2dDevBoolPtr(total > len(recs))}
}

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
