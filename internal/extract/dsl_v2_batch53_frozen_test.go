package extract

// Frozen copies of the Go page extractors that DSL v2 batch 53 replaced. Tests only: the parity suite compares the specs
// with them. Helpers without the b53 prefix keep their names because tests of older batches call them.

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// b53Frozen runs the old Go of one mode with the page checks its dispatcher made.
func b53Frozen(mode, rawHTML, pageURL string) *DeclarativePostFetchResult {
	u, err := url.Parse(pageURL)
	if err != nil || strings.IndexByte(rawHTML, '<') < 0 {
		return nil
	}
	ctx := &htmlExtractContextDeclHTML{u: u, baseURL: pageURL, host: strings.ToLower(u.Hostname()), path: u.Path, rawHTML: rawHTML, getCurrentMD: func() string { return b51PageMD(rawHTML, pageURL) }, htmlToMD: func(frag, base string) (string, []string) {
		ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{BaseURL: base, IncludeImages: true})
		return ext.Markdown, ext.Links
	}}
	for _, p := range strings.Split(u.Path, "/") {
		if p != "" {
			ctx.parts = append(ctx.parts, p)
		}
	}
	has := func(needles ...string) bool { return containsAnyFoldASCIIExtract(rawHTML, needles...) }
	shell := func(opts *waveNegativeShellOpts) bool {
		return waveCommonHasNegativeShell(mode, rawHTML, "", pageURL, opts)
	}
	var out *DeclarativePostFetchResult
	switch mode {
	case "xenforo_html":
		out = b53RunXenForoExtractorDeclHTML(ctx, "xenforo-thread")
	case "gist_files":
		out = b53RunGistExtractorDeclHTML(ctx, "github-gist")
	case "vanilla_forums_html", "classic_forum_pack_html", "modern_community_pack_html":
		out = b53RunWave2bCommunityHTMLMode(mode, ctx, strings.ReplaceAll(strings.TrimSuffix(mode, "_html"), "_", "-"))
	case "townnews_blox_html":
		out = b53RunWave2aHTMLMode(mode, ctx, "townnews-blox")
	case "aftership_tracking_html", "branded_tracking_pack_html", "gorgias_reamaze_html":
		switch {
		case shell(&wave3StoreNegShellOpts):
		case mode == "aftership_tracking_html" && (has("aftership") || has("__next_data__") && has("tracking", "checkpoint")):
			out = b53Wave3StoreExtractAfterShipHTML(rawHTML, pageURL, "aftership-tracking-page")
		case mode == "branded_tracking_pack_html" && has("narvar", "parcelpanel", "routeapp.io", "tracking.route.com", "route tracking", "malomo", "wonderment"):
			out = b53Wave3StoreExtractBrandedTrackingHTML(rawHTML, pageURL, "branded-tracking-pack")
		case mode == "gorgias_reamaze_html" && has("gorgias.help", "gorgias-help", "reamaze"):
			out = b53Wave3StoreExtractGorgiasReamazeHTML(rawHTML, pageURL, "gorgias-reamaze")
		}
	case "imdb_datasets_html", "bandcamp_html":
		if shell(&wave3MediaNegShellOpts) {
			return nil
		}
		if mode == "bandcamp_html" {
			out = b53Wave3MediaExtractBandcampHTML(rawHTML, pageURL, "bandcamp")
		} else {
			out = b53Wave3MediaExtractIMDbDatasetsHTML(rawHTML, pageURL, "imdb-datasets")
		}
	case "pacer_case_locator_html", "state_court_portals_html":
		if shell(&wave2UpgradedNegShellOpts) {
			return nil
		}
		if mode == "pacer_case_locator_html" {
			out = b53Wave2UpgradedExtractPacerHTML(rawHTML, pageURL, "pacer-case-locator")
		} else {
			out = b53Wave2UpgradedExtractStateCourtPortalsHTML(rawHTML, pageURL, "state-court-portals")
		}
	case "chambermaster_html":
		if !shell(&wave2dDevNegShellOpts) {
			out = b53Round2RunChamberMaster(rawHTML, u, "chambermaster-growthzone")
		}
	case "laserfiche_missing_repo_html":
		out = b53Round2RunLaserficheMissingRepo(rawHTML, u, "laserfiche-weblink")
	default:
		panic("no frozen Go for " + mode)
	}
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTMLWithOpts(out, false)
}

var b53ReGistTitleSuffixDeclHTML = newLazyRegexp(`(?i)\s*·\s*GitHub\s*$`)

func extractBalancedDivAtDeclHTML(htmlSrc string, openTagIndex int) (string, bool) {
	if openTagIndex < 0 || openTagIndex+4 > len(htmlSrc) {
		return "", false
	}
	var noDbl, noSgl bool
	openTag, ok := scanNextHTMLTagQuoteAwareGo(htmlSrc, openTagIndex, &noDbl, &noSgl)
	if !ok || openTag.start != openTagIndex || openTag.tagLower != "div" || openTag.isClosing {
		return "", false
	}
	if openTag.selfClosing {
		return "", true
	}
	bodyStart := openTag.end
	depth := 1
	pos := bodyStart
	for pos < len(htmlSrc) {
		tag, okTag := scanNextHTMLTagQuoteAwareGo(htmlSrc, pos, &noDbl, &noSgl)
		if !okTag {
			return "", false
		}
		if tag.tagLower == "div" {
			if tag.isClosing {
				depth--
				if depth == 0 {
					return htmlSrc[bodyStart:tag.start], true
				}
			} else if !tag.selfClosing {
				depth++
			}
		}
		pos = tag.end
	}
	return "", false
}

func b53RunGistExtractorDeclHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(ctx.rawHTML, 0)
	desc := SanitizeScrapedMeta(doc.Text(`div[itemprop="about"]`))
	titleRaw := SanitizeScrapedMeta(strings.TrimSpace(b53ReGistTitleSuffixDeclHTML.ReplaceAllString(doc.Text("title"), "")))

	var files []string
	for _, box := range doc.Select("div.file", 20) {
		name := SanitizeScrapedMeta(box.Text("strong.gist-blob-name"))
		if name == "" {
			continue
		}
		safeName := escapeDeclMarkdownBrackets(name)
		if mdArticleHTML := box.HTML("article.markdown-body"); mdArticleHTML != "" {
			md, _ := ctx.htmlToMD(mdArticleHTML, ctx.baseURL)
			files = append(files, "## "+safeName+"\n\n"+strings.TrimSpace(md))
			continue
		}
		tds := box.Select("td.blob-code-inner", 2000)
		if len(tds) > 0 {
			codeLines := make([]string, len(tds))
			for i, td := range tds {
				codeLines[i] = td.Text()
			}
			lang, _ := detectDeclarativeFenceLang(name)
			files = append(files, "## "+safeName+"\n\n"+safeDeclarativeFence(strings.Join(codeLines, "\n"), lang))
		}
	}
	if len(files) == 0 {
		return nil
	}
	title := titleRaw
	if title == "" {
		title = desc
	}
	if title == "" {
		title = "GitHub Gist"
	}
	sections := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" && desc != title {
		sections = append(sections, escapeDeclMarkdownBlock(desc))
	}
	sections = append(sections, strings.Join(files, "\n\n"))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(sections, "\n\n"),
	}
}

func b53ExtractFirstRawElementSliceDeclHTML(src, tagFilter, classFilterLower, attrKey, attrVal string) (rawElementSpanDeclHTML, bool) {
	if src == "" {
		return rawElementSpanDeclHTML{}, false
	}
	matchTag := ""
	depth := 0
	startIdx := -1
	endIdx := -1
	scanHTMLTagsLinearFullDocGo(src, func(tag scannedTagFullDocGo) bool {
		if tag.isDeclaration {
			return true
		}
		if depth == 0 {
			if matchesRawElemSelectorDeclHTML(tag, tagFilter, classFilterLower, attrKey, attrVal) {
				matchTag = tag.tagNameLower
				startIdx = tag.index
				depth = 1
			}
			return true
		}
		if tag.tagNameLower == matchTag {
			if tag.isClosing {
				depth--
				if depth == 0 {
					endIdx = tag.end
					return false
				}
			} else if !tag.isSelfClosing && !voidHTMLTagsFullDocGo[tag.tagNameLower] {
				depth++
			}
		}
		return true
	}, HardMaxHTMLDocChars, true)
	if startIdx >= 0 && endIdx > startIdx {
		return rawElementSpanDeclHTML{html: src[startIdx:endIdx], start: startIdx, end: endIdx}, true
	}
	return rawElementSpanDeclHTML{}, false
}

func b53FormatXenForoQuoteBlockDeclHTML(quoteInnerHTML string, ctx *htmlExtractContextDeclHTML) string {
	cleanQuote := stripTagsByClassLinearDeclHTML(quoteInnerHTML, map[string]bool{
		"bbcodeblock-expandlink": true,
	}, 256*1024)
	qDoc := ParseHTMLDoc(cleanQuote, 256*1024)
	quoteTitle := ""
	if sp, ok := b53ExtractFirstRawElementSliceDeclHTML(cleanQuote, "", "bbcodeblock-title", "", ""); ok {
		quoteTitle = SanitizeScrapedMeta(stripTagsInlineEscapingBracketEntitiesGo(sp.html))
	} else if titleNode := qDoc.First(".bbCodeBlock-title"); titleNode != nil {
		quoteTitle = SanitizeScrapedMeta(escapeMarkdownLinkLabelGo(titleNode.Text()))
	}
	contentHTML := ""
	if rawExp, ok := ExtractFirstRawElementOrBoundedHTML(cleanQuote, RawElementSelector{Class: "bbcodeblock-expandcontent"}); ok {
		contentHTML = rawExp
	} else if rawCnt, ok := ExtractFirstRawElementOrBoundedHTML(cleanQuote, RawElementSelector{Class: "bbcodeblock-content"}); ok {
		contentHTML = rawCnt
	} else {
		contentHTML = cleanQuote
	}
	qMD, _ := ctx.htmlToMD(contentHTML, ctx.baseURL)
	qMD = strings.TrimSpace(qMD)
	if qMD == "" && quoteTitle == "" {
		return ""
	}
	var lines []string
	if quoteTitle != "" {
		lines = append(lines, "> **"+escapeMarkdownBracketsOnlyGo(quoteTitle)+"**")
	}
	if qMD != "" {
		for _, ln := range strings.Split(qMD, "\n") {
			tr := strings.TrimRight(ln, " \t\r")
			if tr == "" {
				lines = append(lines, ">")
			} else {
				lines = append(lines, "> "+tr)
			}
		}
	}
	return strings.Join(lines, "\n")
}

func b53ConvertXenForoBodyDeclHTML(bbHTML string, ctx *htmlExtractContextDeclHTML) (string, []string) {
	if strings.TrimSpace(bbHTML) == "" {
		return "", nil
	}
	if indexFoldASCIIExtract(bbHTML, "<blockquote") < 0 {
		return ctx.htmlToMD(bbHTML, ctx.baseURL)
	}
	type blockRange struct{ start, end, innerStart, innerEnd int }
	var blocks []blockRange
	depth := 0
	startIdx := 0
	innerStart := 0
	scanHTMLTagsLinearFullDocGo(bbHTML, func(tag scannedTagFullDocGo) bool {
		if tag.isDeclaration {
			return true
		}
		if tag.tagNameLower == "blockquote" {
			if !tag.isClosing && !tag.isSelfClosing {
				if depth == 0 {
					startIdx = tag.index
					innerStart = tag.end
				}
				depth++
			} else if tag.isClosing && depth > 0 {
				depth--
				if depth == 0 {
					blocks = append(blocks, blockRange{
						start:      startIdx,
						end:        tag.end,
						innerStart: innerStart,
						innerEnd:   tag.index,
					})
				}
			}
		}
		return true
	}, 512*1024, true)

	if len(blocks) == 0 {
		return ctx.htmlToMD(bbHTML, ctx.baseURL)
	}

	var mdParts []string
	var allLinks []string
	seenLink := make(map[string]bool)
	pushLinks := func(ls []string) {
		for _, l := range ls {
			if !seenLink[l] {
				seenLink[l] = true
				allLinks = append(allLinks, l)
			}
		}
	}

	cursor := 0
	for _, br := range blocks {
		if br.start > cursor {
			segHTML := bbHTML[cursor:br.start]
			if strings.TrimSpace(segHTML) != "" {
				segMD, segLinks := ctx.htmlToMD(segHTML, ctx.baseURL)
				pushLinks(segLinks)
				if tr := strings.TrimSpace(segMD); tr != "" {
					mdParts = append(mdParts, tr)
				}
			}
		}
		if br.innerEnd >= br.innerStart && br.innerEnd <= len(bbHTML) {
			inner := bbHTML[br.innerStart:br.innerEnd]
			if qFormatted := b53FormatXenForoQuoteBlockDeclHTML(inner, ctx); qFormatted != "" {
				mdParts = append(mdParts, qFormatted)
			}
		}
		cursor = br.end
	}
	if cursor < len(bbHTML) {
		tailHTML := bbHTML[cursor:]
		if strings.TrimSpace(tailHTML) != "" {
			tailMD, tailLinks := ctx.htmlToMD(tailHTML, ctx.baseURL)
			pushLinks(tailLinks)
			if tr := strings.TrimSpace(tailMD); tr != "" {
				mdParts = append(mdParts, tr)
			}
		}
	}
	return strings.Join(mdParts, "\n\n"), allLinks
}

func b53RunXenForoExtractorDeclHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	lowPath := strings.ToLower(ctx.path)
	if strings.Contains(lowPath, "/forums/") ||
		strings.Contains(lowPath, "/forums-old/") ||
		strings.Contains(lowPath, "/sphere/search/") ||
		strings.Contains(lowPath, "/search/") {
		return nil
	}
	if (!strings.Contains(ctx.rawHTML, "message--post") && !strings.Contains(ctx.rawHTML, "MessageCard")) || !strings.Contains(ctx.rawHTML, "bbWrapper") {
		return nil
	}

	cleaned := stripDropTagsLinearDeclHTML(ctx.rawHTML, map[string]bool{
		"script": true, "style": true, "noscript": true, "template": true, "svg": true,
	}, HardMaxHTMLDocChars)
	cleaned = stripTagsByClassLinearDeclHTML(cleaned, map[string]bool{
		"p-body-sidebar":         true,
		"message-signature":      true,
		"bbcodeblock-expandlink": true,
		"reactionsbar":           true,
		"message-lastedit":       true,
		"message-footer":         true,
		"message-actionbar":      true,
		"message-attachments":    true,
		"js-selecttoquoteend":    true,
	}, HardMaxHTMLDocChars)

	doc := ParseHTMLDoc(cleaned, HardMaxHTMLDocChars)
	isMessageCard := false
	posts := doc.Select("article.message--post", 25)
	if len(posts) == 0 {
		posts = doc.Select("div.MessageCard.js-post", 25)
		isMessageCard = len(posts) > 0
	}
	if len(posts) == 0 {
		return nil
	}

	threadTitle := extractRawTitleBySelectorsDeclHTML(
		cleaned,
		doc,
		[]RawElementSelector{
			{Tag: "h1", Class: "p-title-value"},
			{Tag: "h1", Class: "messagecard__thread-title"},
			{Tag: "h1"},
		},
		[]string{"h1.p-title-value", "h1.MessageCard__thread-title", "h1"},
	)
	if threadTitle == "" {
		threadTitle = extractRawMetaTitleEscapingBracketsDeclHTML(ctx.rawHTML, "og:title")
	}
	if threadTitle == "" {
		threadTitle = extractRawTitleBySelectorsDeclHTML(
			cleaned,
			doc,
			[]RawElementSelector{{Tag: "title"}},
			[]string{"title"},
		)
	}
	if threadTitle == "" {
		threadTitle = "Forum Thread"
	}

	var sections []string
	sections = append(sections, "# "+escapeMarkdownBracketsOnlyGo(threadTitle))

	var postBlocks []string
	var records []map[string]any
	var collectedLinks []string
	seenLinks := make(map[string]bool)
	addLink := func(raw string) {
		resolved := resolveRelativeHTTPSURLDeclHTML(raw, ctx.u)
		if resolved != "" && !seenLinks[resolved] && len(collectedLinks) < 100 {
			seenLinks[resolved] = true
			collectedLinks = append(collectedLinks, resolved)
		}
	}
	addLink(ctx.baseURL)

	topAuthor := ""
	topPublished := ""
	replyNum := 0

	var rawPosts []rawElementSpanDeclHTML
	if isMessageCard {
		rawPosts = extractAllTopLevelRawElementSlicesOrBoundedDeclHTML(cleaned, "div", "js-post", "", "", 25, true)
	} else {
		rawPosts = extractAllTopLevelRawElementSlicesOrBoundedDeclHTML(cleaned, "article", "message--post", "", "", 25, true)
	}
	if len(rawPosts) == 0 {
		return nil
	}
	useAlignedPosts := len(rawPosts) == len(posts)

	for idx, rawPost := range rawPosts {
		if len(records) >= 25 {
			break
		}
		var post *HTMLNode
		if useAlignedPosts {
			post = posts[idx]
		} else {
			pDoc := ParseHTMLDoc(rawPost.html, 256*1024)
			if isMessageCard {
				post = pDoc.First("div.MessageCard.js-post")
			} else {
				post = pDoc.First("article.message--post")
			}
		}
		bbHTML, okBB := ExtractFirstRawElementOrBoundedHTML(rawPost.html,
			RawElementSelector{Tag: "div", Class: "bbwrapper"},
			RawElementSelector{Class: "bbwrapper"},
		)
		if !okBB || strings.TrimSpace(bbHTML) == "" {
			continue
		}
		bodyMD, postLinks := b53ConvertXenForoBodyDeclHTML(bbHTML, ctx)
		bodyMD = strings.TrimSpace(bodyMD)
		if bodyMD == "" {
			continue
		}
		for _, pl := range postLinks {
			if !seenLinks[pl] && len(collectedLinks) < 100 {
				seenLinks[pl] = true
				collectedLinks = append(collectedLinks, pl)
			}
		}

		author := ""
		if post != nil {
			author = SanitizeScrapedMeta(escapeMarkdownLinkLabelGo(post.AttrOrEmpty("data-author")))
		}
		if author == "" {
			if sp, ok := b53ExtractFirstRawElementSliceDeclHTML(rawPost.html, "", "message-name", "", ""); ok {
				author = SanitizeScrapedMeta(stripTagsInlineEscapingBracketEntitiesGo(sp.html))
			}
			if author == "" && post != nil {
				author = SanitizeScrapedMeta(escapeMarkdownLinkLabelGo(firstNonEmptyWave2a(post.Text(".message-name"), post.Text(".username"))))
			}
		}
		if author == "" {
			author = "Member"
		}
		postID := ""
		if post != nil {
			postID = SanitizeScrapedMeta(post.AttrOrEmpty("data-content"))
			if postID == "" {
				postID = SanitizeScrapedMeta(post.AttrOrEmpty("id"))
			}
		}

		ts := ""
		var timeNode *HTMLNode
		if post != nil {
			timeNode = post.First("time.u-dt")
			if timeNode == nil {
				timeNode = post.First("time[datetime]")
			}
			if timeNode == nil {
				timeNode = post.First("time[data-time]")
			}
		}
		if timeNode != nil {
			if dt := strings.TrimSpace(timeNode.AttrOrEmpty("datetime")); dt != "" {
				ts = SanitizeScrapedMeta(dt)
			} else if epochStr := strings.TrimSpace(timeNode.AttrOrEmpty("data-time")); epochStr != "" {
				if sec, err := strconv.ParseInt(epochStr, 10, 64); err == nil && sec > 0 {
					ts = time.Unix(sec, 0).UTC().Format("2006-01-02T15:04:05Z")
				}
			}
			if ts == "" {
				ts = SanitizeScrapedMeta(timeNode.Text())
			}
		}

		safeAuthor := escapeMarkdownBracketsOnlyGo(author)
		safeTs := escapeMarkdownBracketsOnlyGo(ts)
		var heading string
		if idx == 0 {
			if safeTs != "" {
				heading = fmt.Sprintf("## Original Post — %s (%s)", safeAuthor, safeTs)
			} else {
				heading = fmt.Sprintf("## Original Post — %s", safeAuthor)
			}
			topAuthor = author
			topPublished = ts
		} else {
			replyNum++
			if safeTs != "" {
				heading = fmt.Sprintf("## Reply #%d — %s (%s)", replyNum, safeAuthor, safeTs)
			} else {
				heading = fmt.Sprintf("## Reply #%d — %s", replyNum, safeAuthor)
			}
		}
		postBlocks = append(postBlocks, heading+"\n\n"+bodyMD)
		rec := map[string]any{
			"author": author,
			"body":   bodyMD,
		}
		if postID != "" {
			rec["postId"] = postID
		}
		if ts != "" {
			rec["publishedAt"] = ts
		}
		records = append(records, rec)
	}

	if len(postBlocks) == 0 {
		return nil
	}

	if nextLink := doc.First("a.pageNav-jump--next"); nextLink != nil {
		addLink(nextLink.AttrOrEmpty("href"))
	}
	if canonLink := doc.First(`link[rel="canonical"]`); canonLink != nil {
		addLink(canonLink.AttrOrEmpty("href"))
	}

	sections = append(sections, strings.Join(postBlocks, "\n\n"))
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         threadTitle,
		Author:        topAuthor,
		PublishedTime: topPublished,
		Markdown:      strings.Join(sections, "\n\n"),
		Links:         collectedLinks,
		Records:       records,
	}
}

// round2RunLaserficheMissingRepo answers WebLink links that lack `repo`. Without a session cookie
// WebLink serves only its "Cookies are not enabled" page and the JSON services need the repository
// name, so there is no cookieless way to discover it. Return a clear, actionable error instead of
// rendering the error page as content.
// b53Round2IsLaserficheCookieError fingerprints WebLink's "Cookies are not enabled" CookieCheck page
// across both localized and unlocalized WebLink resource-token shells.
func b53Round2IsLaserficheCookieError(rawHTML string) bool {
	return (round2HasFold(rawHTML, "cookies are not enabled") && round2HasFold(rawHTML, "weblink", "laserfiche")) ||
		(round2HasFold(rawHTML, "str_error_page_title") && round2HasFold(rawHTML, "index_cookie_warning"))
}

var b53Round2RxLaserficheRepoName = newLazyRegexp(`\\?"repoName\\?"\s*:\s*\\?"([^"\\]{1,120})\\?"`)

func b53Round2RunLaserficheCrawlerPreRender(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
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
			if m := b53Round2RxLaserficheRepoName.FindStringSubmatch(rawHTML); len(m) >= 2 {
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

func b53Round2RunLaserficheMissingRepo(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	if !b53Round2IsLaserficheCookieError(rawHTML) {
		return b53Round2RunLaserficheCrawlerPreRender(rawHTML, base, extractorID)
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

// round2HasFold reports whether s contains any of the lowercase ASCII needles, case-insensitively, without
// allocating a lowercased copy of the page.
func round2HasFold(s string, lowerNeedles ...string) bool {
	return containsAnyFoldASCIIExtract(s, lowerNeedles...)
}

func b53Round2IsChamberMaster(rawHTML string) bool {
	return (round2HasFold(rawHTML, "gz-") && round2HasFold(rawHTML, "chambermaster", "growthzone", "mni.hit.")) ||
		round2HasFold(rawHTML, `class="gz-card`, `class='gz-card`, `class="gz-list-card`, `class="gz-results-card`) ||
		round2HasFold(rawHTML, "mn-content", "mn-module-content", "mn-directory-list")
}

func b53Round2ChamberAddress(n *HTMLNode) string {
	var parts []string
	for _, sel := range []string{".gz-street-address", ".gz-address-city", "[itemprop=addressRegion]", "[itemprop=postalCode]"} {
		if v := SanitizeSchemaPlainField(n.Text(sel), 160); v != "" {
			parts = append(parts, v)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	if len(parts) >= 2 {
		return parts[0] + ", " + strings.Join(parts[1:], " ")
	}
	return parts[0]
}

func b53Round2RunChamberMaster(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	if !b53Round2IsChamberMaster(rawHTML) {
		return nil
	}
	if strings.HasPrefix(strings.ToLower(base.Path), "/login") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, round2MaxHTMLBytes)
	// Member detail page.
	if h1 := doc.First("h1.gz-pagetitle"); h1 != nil {
		name := SanitizeSchemaPlainField(h1.Text(), 200)
		if name == "" {
			return nil
		}
		rec := map[string]any{"name": name}
		var cats []string
		for _, c := range doc.Select(".gz-details-categories .gz-cat", 20) {
			if v := SanitizeSchemaPlainField(c.Text(), 120); v != "" {
				cats = append(cats, v)
			}
		}
		addr := b53Round2ChamberAddress(&doc.HTMLNode)
		phone := SanitizeSchemaPlainField(doc.Text("[itemprop=telephone]"), 40)
		website := round2Abs(base, doc.AttrOf("a[itemprop=url]", "href"))
		hours := ""
		if hp := doc.Select(".gz-details-hours p", 4); len(hp) >= 2 {
			hours = SanitizeSchemaPlainField(hp[1].Text(), 400)
		}
		about := SanitizeSchemaPlainField(doc.Text(".gz-details-about p"), 3000)
		var social []string
		for _, a := range doc.Select(".gz-card-social a", 10) {
			if href := round2Abs(base, a.AttrOrEmpty("href")); href != "" {
				social = append(social, href)
			}
		}
		var sb strings.Builder
		sb.WriteString("# " + round2Inline(name) + "\n\n")
		round2Bullet(&sb, "Categories", round2Inline(strings.Join(cats, ", ")))
		round2Bullet(&sb, "Address", round2Inline(addr))
		round2Bullet(&sb, "Phone", round2Inline(phone))
		if website != "" {
			round2Bullet(&sb, "Website", round2Link(website, website))
		}
		round2Bullet(&sb, "Hours", round2Inline(hours))
		round2Bullet(&sb, "Directory", "ChamberMaster / GrowthZone (`"+base.Hostname()+"`)")
		if about != "" {
			sb.WriteString("\n## About\n\n" + round2Inline(about) + "\n")
		}
		for k, v := range map[string]string{"address": addr, "phone": phone, "website": website, "hours": hours, "about": about} {
			if v != "" {
				rec[k] = v
			}
		}
		if len(cats) > 0 {
			rec["categories"] = cats
		}
		if len(social) > 0 {
			rec["social"] = social
		}
		links := append([]string{}, social...)
		if website != "" {
			links = append([]string{website}, links...)
		}
		return &DeclarativePostFetchResult{ExtractorID: extractorID, Title: name, Description: sliceRunesMax(about, 300),
			Markdown: sb.String(), Links: links, Records: []map[string]any{rec}, Total: round2Total(1), Returned: round2Total(1)}
	}
	// Directory / category listing.
	cards := doc.Select("div.gz-results-card", 1000)
	var recs []map[string]any
	var links []string
	for _, c := range cards {
		if len(recs) >= round2MaxRecords {
			break
		}
		a := c.First(".gz-card-title a")
		if a == nil {
			continue
		}
		name := SanitizeSchemaPlainField(a.Text(), 200)
		if name == "" {
			continue
		}
		rec := map[string]any{"name": name}
		if href := round2Abs(base, a.AttrOrEmpty("href")); href != "" {
			rec["url"] = href
			links = append(links, href)
		}
		if v := b53Round2ChamberAddress(c); v != "" {
			rec["address"] = v
		}
		if v := SanitizeSchemaPlainField(c.Text(".gz-card-phone"), 40); v != "" {
			rec["phone"] = v
		}
		if v := round2Abs(base, c.AttrOf(".gz-card-website a", "href")); v != "" {
			rec["website"] = v
		}
		if v := SanitizeSchemaPlainField(c.AttrOrEmpty("data-memid"), 20); v != "" {
			rec["memberId"] = v
		}
		if v := SanitizeSchemaPlainField(c.AttrOrEmpty("data-gz-wp"), 40); v != "" {
			rec["membershipLevel"] = v
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		for _, sel := range []string{"div.mn-listing", "div.mn-event", "div.gz-events-card", "div.gz-card"} {
			for _, m := range doc.Select(sel, 100) {
				if len(recs) >= round2MaxRecords {
					break
				}
				a := m.First("a[href]")
				if a == nil {
					continue
				}
				name := SanitizeSchemaPlainField(a.Text(), 200)
				if name == "" {
					continue
				}
				rec := map[string]any{"name": name}
				if href := round2Abs(base, a.AttrOrEmpty("href")); href != "" {
					rec["url"] = href
					links = append(links, href)
				}
				if summary := SanitizeSchemaPlainField(m.Text("p"), 240); summary != "" {
					rec["address"] = summary
				}
				recs = append(recs, rec)
			}
		}
	}
	if len(recs) == 0 {
		return nil
	}
	title := SanitizeSchemaPlainField(doc.Text("title"), 200)
	if title == "" {
		title = "Member Directory"
	}
	var sb strings.Builder
	sb.WriteString("# " + round2Inline(title) + "\n\n")
	round2Bullet(&sb, "Directory", "ChamberMaster / GrowthZone (`"+base.Hostname()+"`)")
	round2Bullet(&sb, "Members", round2Countf("%d (showing %d)", len(cards), len(recs)))
	sb.WriteString("\n")
	round2TableHeader(&sb, []string{"Member", "Address", "Phone", "Website"})
	for _, r := range recs {
		name, _ := r["name"].(string)
		u, _ := r["url"].(string)
		addr, _ := r["address"].(string)
		phone, _ := r["phone"].(string)
		web, _ := r["website"].(string)
		webCell := "-"
		if web != "" {
			webCell = round2Link("Website", web)
		}
		round2TableRow(&sb, []string{round2Link(name, u), round2Cell(addr), round2Cell(phone), webCell})
	}
	return &DeclarativePostFetchResult{ExtractorID: extractorID, Title: title, Markdown: sb.String(), Links: links, ReplaceLinks: true,
		Records: recs, Total: round2Total(len(cards)), Returned: round2Total(len(recs)), Truncated: wave2dDevBoolPtr(len(cards) > len(recs))}
}

var b53Wave2UpgradedRxHeaderStrip = newLazyRegexp(`(?is)<header\b[^>]*>.*?</header>|<nav\b[^>]*>.*?</nav>|<footer\b[^>]*>.*?</footer>`)

func b53Wave2UpgradedMatchesLoginHeading(s string) bool {
	norm := strings.ToLower(strings.TrimSpace(waveCommonCollapseSpace(s)))
	for _, pref := range []string{"log in", "login", "sign in", "pacer: login", "pacer:login", "authentication required"} {
		if norm == pref || (strings.HasPrefix(norm, pref) && !((norm[len(pref)] >= 'a' && norm[len(pref)] <= 'z') || (norm[len(pref)] >= '0' && norm[len(pref)] <= '9'))) {
			return true
		}
	}
	return false
}

func b53Wave2UpgradedExtractPacerHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowURL := strings.ToLower(baseURL)
	if strings.Contains(lowURL, "pacer.login.uscourts.gov") || strings.Contains(lowURL, "csologin/login") || strings.Contains(lowURL, "/cgi-bin/login") {
		return nil
	}
	probe := truncateUTF8SafeFullDocGo(rawHTML, 65536)
	lowProbe := asciiLowerExtractString(probe)
	// Login-gated JSF / CM-ECF / SSO portals must return nil so ClassifyContentState reports login_wall
	if strings.Contains(lowProbe, `type="password"`) ||
		strings.Contains(lowProbe, `type='password'`) ||
		strings.Contains(lowProbe, "log in to pacer systems") ||
		strings.Contains(lowProbe, "log in to pcl") ||
		b53Wave2UpgradedMatchesLoginHeading(strings.TrimSpace(extractTitleLinearQuick(probe))) {
		return nil
	}

	h1 := waveCommonExtractH1(rawHTML)
	if h1 == "" || waveCommonIsNegativeTitle(h1, &wave2UpgradedNegShellOpts.Title) || waveCommonIsGenericTitle(h1, &wave2UpgradedNegShellOpts.Title) || b53Wave2UpgradedMatchesLoginHeading(h1) {
		return nil
	}
	desc := waveCommonExtractMetaBounded(rawHTML, "description")

	// Extract <main> or <article> and strip Drupal header/nav/footer chrome ("Log In" link in header)
	frag := ""
	if mainInner, ok := findElementInnerLinearDeclHTML(rawHTML, "main", nil, 0); ok {
		frag = mainInner
	} else if artInner, ok := findElementInnerLinearDeclHTML(rawHTML, "article", nil, 0); ok {
		frag = artInner
	}
	if frag != "" {
		frag = b53Wave2UpgradedRxHeaderStrip.ReplaceAllString(frag, " ")
	}
	bodyMD := wave2UpgradedFragToMD(frag, baseURL)
	if bodyMD == "" && desc == "" {
		return nil
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(h1)
	md.WriteString("\n\n")
	if desc != "" {
		md.WriteString(desc)
		md.WriteString("\n\n")
	}
	if bodyMD != "" {
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       h1,
		Description: desc,
		Markdown:    strings.TrimSpace(md.String()),
		Records:     []map[string]any{{"title": h1, "url": baseURL}},
	}
}

func b53Wave2UpgradedExtractStateCourtPortalsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	probe := truncateUTF8SafeFullDocGo(rawHTML, 65536)
	lowProbe := asciiLowerExtractString(probe)
	// Reject login gates and re:SearchTX / Odyssey auth portals
	if strings.Contains(lowProbe, `type="password"`) ||
		strings.Contains(lowProbe, `type='password'`) ||
		strings.Contains(lowProbe, "sign in to continue") ||
		strings.Contains(lowProbe, "log in to continue") ||
		b53Wave2UpgradedMatchesLoginHeading(strings.TrimSpace(extractTitleLinearQuick(probe))) {
		return nil
	}

	h1 := waveCommonExtractH1(rawHTML)
	titleTag := waveCommonCleanText(extractTitleLinearQuick(probe))
	title := wave2UpgradedFirstNonEmpty(h1, titleTag)
	if title == "" || waveCommonIsNegativeTitle(title, &wave2UpgradedNegShellOpts.Title) || waveCommonIsGenericTitle(title, &wave2UpgradedNegShellOpts.Title) {
		return nil
	}
	desc := waveCommonExtractMetaBounded(rawHTML, "description")

	frag := ""
	if mainInner, ok := findElementInnerLinearDeclHTML(rawHTML, "main", nil, 0); ok {
		frag = mainInner
	} else if open, ok := findOpenTagLinearDeclHTML(rawHTML, "div", func(attrStr string) bool {
		idVal, _ := getAttrValueLinearDeclHTML(attrStr, "id")
		clsVal, _ := getAttrValueLinearDeclHTML(attrStr, "class")
		idLow := strings.ToLower(idVal)
		clsLow := strings.ToLower(clsVal)
		return idLow == "main" || idLow == "content" || strings.Contains(clsLow, "main-content")
	}, 0); ok {
		if divMain, okBal := extractBalancedDivAtDeclHTML(rawHTML, open.index); okBal {
			frag = divMain
		}
	}
	if frag != "" {
		frag = b53Wave2UpgradedRxHeaderStrip.ReplaceAllString(frag, " ")
	}
	bodyMD := wave2UpgradedFragToMD(frag, baseURL)
	if len(bodyMD) < 25 && len(desc) < 20 {
		return nil
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n")
	if desc != "" {
		md.WriteString(desc)
		md.WriteString("\n\n")
	}
	if bodyMD != "" {
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.TrimSpace(md.String()),
		Records:     []map[string]any{{"title": title, "url": baseURL}},
	}
}

func b53RunWave2aHTMLMode(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || ctx.rawHTML == "" {
		return nil
	}
	slice := ctx.rawHTML
	if len(slice) > 150_000 {
		slice = slice[:150_000]
	}

	switch mode {
	case "townnews_blox_html":
		if !strings.Contains(slice, "cdn.bloxcms.com") &&
			!strings.Contains(slice, "bloxcms.com/shared-content/") &&
			!strings.Contains(slice, "bloxcms.com/content/") &&
			!strings.Contains(slice, "tncms-") &&
			!strings.Contains(slice, "TN.Asset") {
			return nil
		}
		return extractWave2aSchemaFallbackHTML(ctx, extractorID, []string{"NewsArticle", "Article"})

	default:
		return nil
	}
}

func extractWave2aSchemaFallbackHTML(ctx *htmlExtractContextDeclHTML, extractorID string, wantTypes []string) *DeclarativePostFetchResult {
	ldObjs := ExtractJSONLDObjects(ctx.rawHTML, 50)
	for _, ld := range ldObjs {
		t := strings.ToLower(jsonScalarToString(ld["@type"]))
		for _, want := range wantTypes {
			if strings.Contains(t, strings.ToLower(want)) {
				name := firstNonEmptyWave2a(wave2aPlain(ld["headline"], 350), wave2aPlain(ld["name"], 350))
				desc := wave2aPlain(ld["description"], 1000)
				author := wave2aPlain(ld["author"], 200)
				if author == "" {
					if am, okAM := ld["author"].(map[string]any); okAM {
						author = wave2aPlain(am["name"], 200)
					} else if aa, okAA := ld["author"].([]any); okAA && len(aa) > 0 {
						var names []string
						for _, el := range aa {
							if s := wave2aPlain(el, 120); s != "" {
								names = append(names, s)
							} else if am, okAM := el.(map[string]any); okAM {
								if s2 := wave2aPlain(am["name"], 120); s2 != "" {
									names = append(names, s2)
								}
							}
						}
						author = strings.Join(names, ", ")
					}
				}
				pubDate := normalizeISODateWave2a(wave2aPlain(ld["datePublished"], 64))
				artBody := wave2aPlain(ld["articleBody"], 8000)
				if name != "" {
					if curMD := ctx.getMD(); strings.TrimSpace(curMD) != "" {
						return &DeclarativePostFetchResult{
							ExtractorID:   extractorID,
							Title:         name,
							Description:   desc,
							Author:        author,
							PublishedTime: pubDate,
							Markdown:      curMD,
						}
					}
					var parts []string
					parts = append(parts, "# "+escapeDeclMarkdownBrackets(name))
					var meta []string
					if author != "" {
						meta = append(meta, "- **By**: "+escapeDeclMarkdownBrackets(author))
					}
					if pubDate != "" {
						meta = append(meta, "- **Published**: "+pubDate)
					}
					if len(meta) > 0 {
						parts = append(parts, strings.Join(meta, "\n"))
					}
					if desc != "" {
						parts = append(parts, desc)
					}
					if artBody != "" {
						parts = append(parts, artBody)
					}
					return &DeclarativePostFetchResult{
						ExtractorID:   extractorID,
						Title:         name,
						Description:   desc,
						Author:        author,
						PublishedTime: pubDate,
						Markdown:      strings.Join(parts, "\n\n"),
					}
				}
			}
		}
	}
	return b53ExtractWave2aGenericHTMLFallback(ctx, extractorID)
}

func b53ExtractWave2aGenericHTMLFallback(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if _, err := url.Parse(ctx.baseURL); err != nil {
		return nil
	}
	if curMD := ctx.getMD(); strings.TrimSpace(curMD) != "" {
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Markdown:    curMD,
		}
	}
	doc := ParseHTMLDoc(ctx.rawHTML, 512*1024)
	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:site_name"]`, "content"),
		doc.Text("title"),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 350)
	bodyText := SanitizeSchemaPlainField(firstNonEmptyWave2a(doc.Text("main"), doc.Text("article"), doc.Text("body")), 8000)
	if title == "" && bodyText == "" {
		return nil
	}
	md := ""
	if title != "" {
		md = "# " + escapeDeclMarkdownBrackets(title)
	}
	if bodyText != "" {
		if md != "" {
			md += "\n\n"
		}
		md += bodyText
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    md,
	}
}

const wave2bCommunityMaxRecords = 25

const b53Wave2bCommunityMaxHTMLBytes = 512 * 1024

var b53ReWave2bCommVBPostID = newLazyRegexp(`(?i)^post(?:_message_)?(\d{1,20})$`)

var b53ReWave2bCommPHPBBPostID = newLazyRegexp(`(?i)^p(\d{1,20})$`)

var b53ReWave2bCommIPSComment = newLazyRegexp(`(?i)^elComment_(\d{1,20})$`)

var b53ReWave2bCommVanillaID = newLazyRegexp(`(?i)^(?:Discussion|Comment)_(\d{1,20})$`)

var b53ReWave2bCommErrorBody = newLazyRegexp(`(?i)(?:vbulletin\s+message|no\s+thread\s+specified|the\s+requested\s+topic\s+does\s+not\s+exist|this\s+topic\s+does\s+not\s+exist|sorry,\s+we\s+could\s+not\s+find\s+that|discussion\s+not\s+found\.?|the\s+(?:discussion|topic|post)\s+you\s+requested)`)

var b53ReWave2bCommHLErrorCode = newLazyRegexp(`(?i)\berror\s+code\s*:\s*[0-9a-z-]{4,}`)

func b53RunWave2bCommunityHTMLMode(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || ctx.rawHTML == "" {
		return nil
	}
	var res *DeclarativePostFetchResult
	switch mode {
	case "vanilla_forums_html":
		res = b53RunVanillaForumsHTML(ctx, extractorID)
	case "classic_forum_pack_html":
		res = b53RunClassicForumPackHTML(ctx, extractorID)
	case "modern_community_pack_html":
		res = b53RunModernCommunityPackHTML(ctx, extractorID)
	default:
		return nil
	}
	if res != nil && (isHelpCenterExactErrorHeading(res.Title) || waveCommonIsNegativeTitle(res.Title, &wave2bHelpCenterNegShellOpts.Title) || isCommunityErrorTitle(res.Title)) {
		return nil
	}
	return res
}

func b53FormatCommunityQuoteMD(author, bodyMD string) string {
	body := strings.TrimSpace(bodyMD)
	if body == "" {
		return ""
	}
	var out []string
	if cleanAuthor := SanitizeSchemaPlainField(author, 100); cleanAuthor != "" {
		out = append(out, "> **"+escapeMarkdownBracketsOnlyGo(cleanAuthor)+"** wrote:")
	}
	for _, ln := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(ln)
		if trimmed == "" {
			out = append(out, ">")
		} else {
			out = append(out, "> "+trimmed)
		}
	}
	return strings.Join(out, "\n")
}

func b53ExtractNodeMDWithQuotes(node *HTMLNode, baseURL string, htmlToMD func(frag, base string) (string, []string), skipTags, skipClasses map[string]bool, quoteSelector string) (string, []string) {
	if node == nil {
		return "", nil
	}
	var quoteBlocks []string
	var collectedLinks []string
	seenLinks := make(map[string]bool)

	if quoteSelector != "" {
		quotes := node.Select(quoteSelector, 12)
		for _, q := range quotes {
			var qAuthor string
			if uAttr, okU := q.Attr("data-ipsquote-username"); okU {
				qAuthor = SanitizeSchemaPlainField(uAttr, 100)
			}
			if qAuthor == "" {
				qAuthor = SanitizeSchemaPlainField(firstNonEmptyWave2a(q.Text("cite"), q.Text(".ipsQuote_citation"), q.Text(".b-quote__author"), q.Text("strong")), 100)
			}
			qHTML := serializeHTMLNodeExcluding(q, map[string]bool{"script": true, "style": true, "cite": true}, map[string]bool{"ipsQuote_citation": true})
			qMD, qLinks := wave2aHTMLToMD(qHTML, baseURL, htmlToMD)
			for _, lk := range qLinks {
				appendCommunityLink(&collectedLinks, seenLinks, lk, baseURL)
			}
			if formattedQ := b53FormatCommunityQuoteMD(qAuthor, qMD); formattedQ != "" {
				quoteBlocks = append(quoteBlocks, formattedQ)
			}
		}
	}

	skipWithQuotes := make(map[string]bool, len(skipTags)+1)
	for k, v := range skipTags {
		skipWithQuotes[k] = v
	}
	if quoteSelector != "" && strings.Contains(quoteSelector, "blockquote") {
		skipWithQuotes["blockquote"] = true
	}
	skipClsWithQuotes := make(map[string]bool, len(skipClasses)+2)
	for k, v := range skipClasses {
		skipClsWithQuotes[k] = v
	}
	if strings.Contains(quoteSelector, ".ipsQuote") {
		skipClsWithQuotes["ipsQuote"] = true
	}
	if strings.Contains(quoteSelector, ".b-quote") {
		skipClsWithQuotes["b-quote"] = true
	}

	bodyHTML := serializeHTMLNodeExcluding(node, skipWithQuotes, skipClsWithQuotes)
	bodyMD, bodyLinks := wave2aHTMLToMD(bodyHTML, baseURL, htmlToMD)
	for _, lk := range bodyLinks {
		appendCommunityLink(&collectedLinks, seenLinks, lk, baseURL)
	}
	bodyMD = strings.TrimSpace(bodyMD)
	if len(quoteBlocks) > 0 {
		if bodyMD != "" {
			bodyMD = strings.Join(quoteBlocks, "\n\n") + "\n\n" + bodyMD
		} else {
			bodyMD = strings.Join(quoteBlocks, "\n\n")
		}
	}
	return bodyMD, collectedLinks
}

func b53RunVanillaForumsHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	probe := ctx.rawHTML
	if len(probe) > 150_000 {
		probe = probe[:150_000]
	}
	if !strings.Contains(probe, "ItemDiscussion") &&
		!strings.Contains(probe, "ItemComment") &&
		!strings.Contains(probe, "Message userContent") &&
		!strings.Contains(probe, "vanillaforums") {
		return nil
	}
	if ctx.getCommunityNeg() {
		return nil
	}

	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, b53Wave2bCommunityMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	skipTags := map[string]bool{"script": true, "style": true, "noscript": true, "template": true, "svg": true}
	skipClasses := map[string]bool{"UserSignature": true, "Reactions": true, "FlagButton": true, "QuoteLink": true, "ShareLinks": true, "Options": true}

	type forumPost struct {
		id     string
		author string
		date   string
		bodyMD string
		links  []string
		isOP   bool
	}
	var posts []forumPost

	extractVanillaItem := func(el *HTMLNode, isOP bool) {
		bodyEl := el.First(".Message.userContent")
		if bodyEl == nil {
			bodyEl = el.First(".Message")
		}
		if bodyEl == nil {
			return
		}
		bodyMD, lk := b53ExtractNodeMDWithQuotes(bodyEl, ctx.baseURL, ctx.htmlToMD, skipTags, skipClasses, "blockquote")
		if strings.TrimSpace(bodyMD) == "" {
			return
		}
		pid := ""
		if idAttr, okID := el.Attr("id"); okID {
			if m := b53ReWave2bCommVanillaID.FindStringSubmatch(strings.TrimSpace(idAttr)); len(m) == 2 {
				pid = m[1]
			}
		}
		author := SanitizeSchemaPlainField(firstNonEmptyWave2a(el.Text(".Author a.Username"), el.Text(".Username"), el.Text(".Author")), 120)
		rawDate := firstNonEmptyWave2a(el.AttrOf("time", "datetime"), el.Text("time"), el.Text(".DateCreated"))
		posts = append(posts, forumPost{
			id:     pid,
			author: author,
			date:   normalizeCommunityDate(rawDate),
			bodyMD: bodyMD,
			links:  lk,
			isOP:   isOP,
		})
	}

	if op := doc.First(".ItemDiscussion"); op != nil {
		extractVanillaItem(op, true)
	}
	comments := doc.Select("li.ItemComment", 60)
	for _, c := range comments {
		extractVanillaItem(c, false)
	}
	if len(posts) == 0 {
		return nil
	}

	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text(".PageTitle h1"),
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 280)
	if title == "" || isCommunityErrorTitle(title) || waveCommonIsNegativeTitle(title, &wave2bHelpCenterNegShellOpts.Title) {
		return nil
	}

	var sections []string
	sections = append(sections, "# "+escapeMarkdownBracketsOnlyGo(title))
	var recs []map[string]any
	var allLinks []string
	seenLinks := make(map[string]bool)
	appendCommunityLink(&allLinks, seenLinks, ctx.baseURL, ctx.baseURL)

	total := len(posts)
	topAuthor := ""
	topDate := ""
	for i, p := range posts {
		for _, lk := range p.links {
			appendCommunityLink(&allLinks, seenLinks, lk, ctx.baseURL)
		}
		if i == 0 {
			topAuthor = p.author
			topDate = p.date
		}
		if len(recs) >= wave2bCommunityMaxRecords {
			continue
		}
		header := "### Reply " + strconv.Itoa(i)
		if p.isOP {
			header = "### Original Post"
		}
		var metaBits []string
		if p.author != "" {
			metaBits = append(metaBits, "**"+escapeMarkdownBracketsOnlyGo(p.author)+"**")
		}
		if p.date != "" {
			metaBits = append(metaBits, p.date)
		}
		if len(metaBits) > 0 {
			header += " — " + strings.Join(metaBits, " · ")
		}
		sections = append(sections, header+"\n\n"+p.bodyMD)

		rec := map[string]any{"position": i + 1}
		if p.id != "" {
			rec["id"] = p.id
		}
		if p.author != "" {
			rec["author"] = p.author
		}
		if p.date != "" {
			rec["publishedAt"] = p.date
		}
		rec["excerpt"] = SanitizeSchemaPlainField(p.bodyMD, 300)
		recs = append(recs, rec)
	}

	res := &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Author:        topAuthor,
		PublishedTime: topDate,
		Markdown:      strings.Join(sections, "\n\n"),
		Links:         allLinks,
		Records:       recs,
		Total:         wave2aIntPtr(total),
		Returned:      wave2aIntPtr(len(recs)),
		Truncated:     wave2aBoolPtr(total > len(recs)),
	}
	if total > len(recs) {
		res.NextCursor = strconv.Itoa(len(recs))
	}
	return res
}

func b53RunClassicForumPackHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	probe := ctx.rawHTML
	if len(probe) > 150_000 {
		probe = probe[:150_000]
	}

	// Reject XenForo pages so we never preempt xenforo-thread
	if (strings.Contains(probe, "message--post") || strings.Contains(probe, "MessageCard")) && strings.Contains(probe, "bbWrapper") {
		return nil
	}

	// 1. Invision Community (IPS)
	if (strings.Contains(probe, "cPost") || strings.Contains(probe, "ipsComment")) &&
		(strings.Contains(probe, "ipsType_richText") || strings.Contains(probe, "cAuthorPane_author") || strings.Contains(probe, "ipsQuote")) {
		if ctx.getCommunityNeg() {
			return nil
		}
		return b53RunInvisionForumHTML(ctx, extractorID)
	}

	// 2. vBulletin (vB3/4 & vB5 Connect) — reject HTTP 200 vBulletin Message soft-404s first
	if strings.Contains(probe, "vBulletin") || strings.Contains(probe, "post_message_") ||
		strings.Contains(probe, "bigusername") || strings.Contains(probe, "js-post__content-text") ||
		(strings.Contains(probe, "b-post") && strings.Contains(probe, "b-userinfo")) {
		if strings.Contains(probe, "vBulletin Message") && !strings.Contains(probe, "post_message_") && !strings.Contains(probe, "js-post__content-text") {
			return nil
		}
		if ctx.getCommunityNeg() {
			return nil
		}
		return b53RunVBulletinForumHTML(ctx, extractorID)
	}

	// 3. phpBB
	if (strings.Contains(probe, "postbody") || strings.Contains(probe, "postprofile")) &&
		(strings.Contains(probe, "topic-title") || strings.Contains(probe, "viewtopic") || strings.Contains(probe, "post_content") || strings.Contains(probe, "phpbb")) {
		if ctx.getCommunityNeg() {
			return nil
		}
		return b53RunPHPBBForumHTML(ctx, extractorID)
	}

	return nil
}

func b53RunInvisionForumHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, b53Wave2bCommunityMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	postEls := doc.Select("article.cPost", 60)
	if len(postEls) == 0 {
		postEls = doc.Select(".cPost.ipsComment", 60)
	}
	if len(postEls) == 0 {
		return nil
	}

	skipTags := map[string]bool{"script": true, "style": true, "noscript": true, "template": true, "svg": true}
	skipClasses := map[string]bool{
		"ipsComment_controls": true, "ipsReact": true, "cPost_signature": true,
		"ipsBadge": true, "ipsComment_tools": true, "ipsShareLinks": true,
	}

	var title string
	if h1 := doc.First("h1.ipsType_pageTitle"); h1 != nil {
		cleanH1 := serializeHTMLNodeExcluding(h1, skipTags, map[string]bool{"ipsBadge": true, "ipsType_break": false})
		h1Doc := ParseHTMLDoc("<div>"+cleanH1+"</div>", 8192)
		title = SanitizeSchemaPlainField(h1Doc.Text("div"), 280)
	}
	title = SanitizeSchemaPlainField(firstNonEmptyWave2a(
		title,
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 280)
	if title == "" || isCommunityErrorTitle(title) || waveCommonIsNegativeTitle(title, &wave2bHelpCenterNegShellOpts.Title) {
		return nil
	}

	return b53BuildClassicForumResult(ctx, extractorID, "invision", title, postEls, func(el *HTMLNode) (string, string, string, string, []string) {
		bodyEl := el.First(`[data-role="commentContent"]`)
		if bodyEl == nil {
			bodyEl = el.First(".ipsType_richText")
		}
		if bodyEl == nil {
			return "", "", "", "", nil
		}
		bodyMD, links := b53ExtractNodeMDWithQuotes(bodyEl, ctx.baseURL, ctx.htmlToMD, skipTags, skipClasses, "blockquote.ipsQuote, blockquote")
		pid := ""
		if idAttr, ok := el.Attr("id"); ok {
			if m := b53ReWave2bCommIPSComment.FindStringSubmatch(strings.TrimSpace(idAttr)); len(m) == 2 {
				pid = m[1]
			}
		}
		author := SanitizeSchemaPlainField(firstNonEmptyWave2a(el.Text(".cAuthorPane_author a"), el.Text(".cAuthorPane_author"), el.Text(`[itemprop="author"]`)), 120)
		rawDate := firstNonEmptyWave2a(el.AttrOf("time", "datetime"), el.Text("time"))
		return pid, author, normalizeCommunityDate(rawDate), bodyMD, links
	})
}

func b53RunVBulletinForumHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, b53Wave2bCommunityMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	// Reject HTTP 200 vBulletin Message soft-404s
	fullTextLow := strings.ToLower(SanitizeSchemaPlainField(doc.Text("body"), 2000))
	if b53ReWave2bCommErrorBody.MatchString(fullTextLow) && doc.First(`[id^="post_message_"]`) == nil && doc.First(".js-post__content-text") == nil {
		return nil
	}

	skipTags := map[string]bool{"script": true, "style": true, "noscript": true, "template": true, "svg": true}
	skipClasses := map[string]bool{"vbmenu_popup": true, "postbit_signature": true, "b-post__footer": true, "b-post__actions": true}

	// Prefer vB3/4 post tables (`table[id^="post"]`) or `li[id^="post_"]`, then vB5 `.b-post`
	isVB5 := false
	postEls := doc.Select(`table[id^="post"]`, 60)
	if len(postEls) == 0 {
		postEls = doc.Select(`li[id^="post_"]`, 60)
	}
	if len(postEls) == 0 {
		postEls = doc.Select(`div[id^="post_message_"]`, 60)
	}
	if len(postEls) == 0 {
		postEls = doc.Select(".b-post", 60)
		isVB5 = len(postEls) > 0
	}
	if len(postEls) == 0 {
		return nil
	}

	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text("h1.main-title"),
		doc.Text(".threadtitle"),
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 280)
	if title == "" || isCommunityErrorTitle(title) || waveCommonIsNegativeTitle(title, &wave2bHelpCenterNegShellOpts.Title) {
		return nil
	}

	return b53BuildClassicForumResult(ctx, extractorID, "vbulletin", title, postEls, func(el *HTMLNode) (string, string, string, string, []string) {
		var bodyEl *HTMLNode
		if isVB5 {
			bodyEl = el.First(".js-post__content-text")
			if bodyEl == nil {
				bodyEl = el.First(".b-post__content")
			}
		} else {
			if idAttr, ok := el.Attr("id"); ok && strings.HasPrefix(strings.ToLower(idAttr), "post_message_") {
				bodyEl = el
			} else {
				bodyEl = el.First(`[id^="post_message_"]`)
				if bodyEl == nil {
					bodyEl = el.First(".postcontent")
				}
			}
		}
		if bodyEl == nil {
			return "", "", "", "", nil
		}
		quoteSel := "blockquote"
		if isVB5 {
			quoteSel = ".b-quote, blockquote"
		}
		bodyMD, links := b53ExtractNodeMDWithQuotes(bodyEl, ctx.baseURL, ctx.htmlToMD, skipTags, skipClasses, quoteSel)
		// Handle classic vB3/4 table quote (`td.alt2` inside quote wrapper) if no blockquote was matched
		if !isVB5 && !strings.Contains(bodyMD, "\n> ") && !strings.HasPrefix(bodyMD, "> ") {
			for _, qt := range bodyEl.Select("td.alt2", 4) {
				qText := strings.TrimSpace(qt.Text())
				if qText != "" && (strings.Contains(qText, "Originally Posted by") || len(qText) < 1000) {
					qHTML := serializeHTMLNodeExcluding(qt, skipTags, nil)
					qMD, _ := wave2aHTMLToMD(qHTML, ctx.baseURL, ctx.htmlToMD)
					if fq := b53FormatCommunityQuoteMD("", qMD); fq != "" {
						bodyMD = fq + "\n\n" + bodyMD
					}
					break
				}
			}
		}
		pid := ""
		if idAttr, ok := el.Attr("id"); ok {
			if m := b53ReWave2bCommVBPostID.FindStringSubmatch(strings.TrimSpace(idAttr)); len(m) == 2 {
				pid = m[1]
			}
		}
		if pid == "" {
			if idAttr, ok := bodyEl.Attr("id"); ok {
				if m := b53ReWave2bCommVBPostID.FindStringSubmatch(strings.TrimSpace(idAttr)); len(m) == 2 {
					pid = m[1]
				}
			}
		}
		var author, rawDate string
		if isVB5 {
			author = SanitizeSchemaPlainField(firstNonEmptyWave2a(el.Text(".b-userinfo__details a"), el.Text(".b-post__author")), 120)
			rawDate = firstNonEmptyWave2a(el.AttrOf("time", "datetime"), el.Text(".b-post__timestamp"), el.Text("time"))
		} else {
			author = SanitizeSchemaPlainField(firstNonEmptyWave2a(el.Text("a.bigusername"), el.Text(".username"), el.Text(".bigusername")), 120)
			rawDate = firstNonEmptyWave2a(el.AttrOf("time", "datetime"), el.Text("td.thead"), el.Text(".postdate"), el.Text(".date"))
		}
		return pid, author, normalizeCommunityDate(rawDate), bodyMD, links
	})
}

func b53RunPHPBBForumHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, b53Wave2bCommunityMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	postEls := doc.Select("div.post", 60)
	if len(postEls) == 0 {
		postEls = doc.Select(".postbody", 60)
	}
	if len(postEls) == 0 {
		return nil
	}

	skipTags := map[string]bool{"script": true, "style": true, "noscript": true, "template": true, "svg": true}
	skipClasses := map[string]bool{"signature": true, "notice": true, "post-buttons": true, "back2top": true}

	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text("h2.topic-title a"),
		doc.Text("h2.topic-title"),
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 280)
	if title == "" || isCommunityErrorTitle(title) || waveCommonIsNegativeTitle(title, &wave2bHelpCenterNegShellOpts.Title) {
		return nil
	}

	return b53BuildClassicForumResult(ctx, extractorID, "phpbb", title, postEls, func(el *HTMLNode) (string, string, string, string, []string) {
		bodyEl := el.First(".postbody .content")
		if bodyEl == nil {
			bodyEl = el.First(".content")
		}
		if bodyEl == nil {
			return "", "", "", "", nil
		}
		bodyMD, links := b53ExtractNodeMDWithQuotes(bodyEl, ctx.baseURL, ctx.htmlToMD, skipTags, skipClasses, "blockquote")
		pid := ""
		if idAttr, ok := el.Attr("id"); ok {
			if m := b53ReWave2bCommPHPBBPostID.FindStringSubmatch(strings.TrimSpace(idAttr)); len(m) == 2 {
				pid = m[1]
			}
		}
		author := SanitizeSchemaPlainField(firstNonEmptyWave2a(
			el.Text("dl.postprofile a.username-coloured"),
			el.Text("dl.postprofile a.username"),
			el.Text("dl.postprofile dt a"),
			el.Text("p.author strong a"),
			el.Text("p.author strong"),
		), 120)
		rawDate := firstNonEmptyWave2a(
			el.AttrOf("p.author time", "datetime"),
			el.Text("a.postedTime"),
			el.Text("p.author time"),
		)
		return pid, author, normalizeCommunityDate(rawDate), bodyMD, links
	})
}

func b53BuildClassicForumResult(
	ctx *htmlExtractContextDeclHTML,
	extractorID string,
	platform string,
	title string,
	postEls []*HTMLNode,
	extractFn func(el *HTMLNode) (id, author, date, bodyMD string, links []string),
) *DeclarativePostFetchResult {
	var sections []string
	sections = append(sections, "# "+escapeMarkdownBracketsOnlyGo(title))
	var recs []map[string]any
	var allLinks []string
	seenLinks := make(map[string]bool)
	appendCommunityLink(&allLinks, seenLinks, ctx.baseURL, ctx.baseURL)

	total := 0
	topAuthor := ""
	topDate := ""
	for _, el := range postEls {
		if len(recs) >= wave2bCommunityMaxRecords {
			if strings.TrimSpace(el.Text()) != "" {
				total++
			}
			continue
		}
		pid, author, date, bodyMD, links := extractFn(el)
		if strings.TrimSpace(bodyMD) == "" {
			continue
		}
		total++
		for _, lk := range links {
			appendCommunityLink(&allLinks, seenLinks, lk, ctx.baseURL)
		}
		if total == 1 {
			topAuthor = author
			topDate = date
		}
		label := "### Original Post"
		if total > 1 {
			label = "### Reply " + strconv.Itoa(total-1)
		}
		var metaBits []string
		if author != "" {
			metaBits = append(metaBits, "**"+escapeMarkdownBracketsOnlyGo(author)+"**")
		}
		if date != "" {
			metaBits = append(metaBits, date)
		}
		if len(metaBits) > 0 {
			label += " — " + strings.Join(metaBits, " · ")
		}
		sections = append(sections, label+"\n\n"+bodyMD)

		rec := map[string]any{
			"platform": platform,
			"position": total,
		}
		if pid != "" {
			rec["id"] = pid
		}
		if author != "" {
			rec["author"] = author
		}
		if date != "" {
			rec["publishedAt"] = date
		}
		rec["excerpt"] = SanitizeSchemaPlainField(bodyMD, 300)
		recs = append(recs, rec)
	}

	if total == 0 {
		return nil
	}
	res := &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Author:        topAuthor,
		PublishedTime: topDate,
		Markdown:      strings.Join(sections, "\n\n"),
		Links:         allLinks,
		Records:       recs,
		Total:         wave2aIntPtr(total),
		Returned:      wave2aIntPtr(len(recs)),
		Truncated:     wave2aBoolPtr(total > len(recs)),
	}
	if total > len(recs) {
		res.NextCursor = strconv.Itoa(len(recs))
	}
	return res
}

func b53RunModernCommunityPackHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	probe := ctx.rawHTML
	if len(probe) > 150_000 {
		probe = probe[:150_000]
	}

	// 1. Higher Logic (reject HTTP 200 Forum | Information / Error Code soft-404s)
	if strings.Contains(probe, "DiscussionContentContainer") ||
		strings.Contains(probe, "messageContentColumn") ||
		strings.Contains(probe, "HigherLogic") ||
		strings.Contains(probe, "messagetitle-container") {
		if b53ReWave2bCommHLErrorCode.MatchString(probe) && !strings.Contains(probe, "DiscussionContentContainer") {
			return nil
		}
		if ctx.getCommunityNeg() {
			return nil
		}
		return b53RunHigherLogicHTML(ctx, extractorID)
	}

	// 2. Bettermode (rendered SSR DOM ONLY — NEVER parse/emit window['__BM_DATA__'] JWTs!)
	if strings.Contains(probe, "window.BM") ||
		strings.Contains(probe, "__BM_DATA__") ||
		strings.Contains(probe, "tribe-s3-production") ||
		strings.Contains(probe, "bettermode") {
		if ctx.getCommunityNeg() {
			return nil
		}
		return b53RunBettermodeHTML(ctx, extractorID)
	}

	// 3. Circle.so
	if strings.Contains(probe, "CIRCLE_APP_VERSION") ||
		strings.Contains(probe, "assets-v2.circle.so") ||
		strings.Contains(probe, "circle.so") && (strings.Contains(probe, "post__body") || strings.Contains(probe, "tpr-content") || strings.Contains(probe, "post-show__content") || strings.Contains(probe, "article.post-card")) ||
		strings.Contains(probe, "post__body") || strings.Contains(probe, "tpr-content") {
		if ctx.getCommunityNeg() {
			return nil
		}
		return b53RunCircleHTML(ctx, extractorID)
	}

	return nil
}

func b53RunHigherLogicHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(ctx.rawHTML, b53Wave2bCommunityMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	if b53ReWave2bCommHLErrorCode.MatchString(doc.Text("body")) && doc.First("#DiscussionContentContainer") == nil {
		return nil
	}
	postEls := doc.Select("#DiscussionContentContainer > li", 60)
	if len(postEls) == 0 {
		postEls = doc.Select(".messageContentColumn", 60)
	}
	if len(postEls) == 0 {
		return nil
	}

	// Reject HTTP 200 soft-404 error notices placed inside #DiscussionContentContainer / .messageContentColumn,
	// while preserving legitimate long troubleshooting posts (>= 400 chars) that cite an Error Code.
	for _, el := range postEls {
		bEl := el.First(".messageContentColumn")
		if bEl == nil {
			bEl = el
		}
		opTxt := strings.TrimSpace(bEl.Text())
		if opTxt == "" {
			continue
		}
		if isHelpCenterErrorBodyNode(bEl, false) {
			return nil
		}
		if len(opTxt) < 400 && (b53ReWave2bCommErrorBody.MatchString(opTxt) || b53ReWave2bCommHLErrorCode.MatchString(opTxt)) {
			return nil
		}
		break
	}

	// CRITICAL TRAP FIX: Higher Logic `#PageTitleH1` is the sub-community/board name, NOT the thread title!
	// Prefer `.messagetitle` (OP item title) -> `og:title` -> `<title>` -> non-PageTitleH1 `h1`.
	var nonBoardH1 string
	for _, h := range doc.Select("h1", 5) {
		if idAttr, okID := h.Attr("id"); okID && strings.EqualFold(strings.TrimSpace(idAttr), "PageTitleH1") {
			continue
		}
		if txt := SanitizeSchemaPlainField(h.Text(), 280); txt != "" {
			nonBoardH1 = txt
			break
		}
	}
	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text(".messagetitle"),
		nonBoardH1,
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 280)
	if title == "" || isCommunityErrorTitle(title) || waveCommonIsNegativeTitle(title, &wave2bHelpCenterNegShellOpts.Title) {
		return nil
	}

	skipTags := map[string]bool{"script": true, "style": true, "noscript": true, "template": true, "svg": true}
	skipClasses := map[string]bool{"ByLine": true, "ActionButtons": true, "ReplyButtons": true, "LikeButton": true}

	return b53BuildClassicForumResult(ctx, extractorID, "higher-logic", title, postEls, func(el *HTMLNode) (string, string, string, string, []string) {
		bodyEl := el.First(".messageContentColumn")
		if bodyEl == nil {
			bodyEl = el
		}
		if isHelpCenterErrorBodyNode(bodyEl, false) {
			return "", "", "", "", nil
		}
		if bodyTxt := strings.TrimSpace(bodyEl.Text()); len(bodyTxt) < 400 && b53ReWave2bCommErrorBody.MatchString(bodyTxt) {
			return "", "", "", "", nil
		}
		bodyMD, links := b53ExtractNodeMDWithQuotes(bodyEl, ctx.baseURL, ctx.htmlToMD, skipTags, skipClasses, "blockquote")
		author := SanitizeSchemaPlainField(firstNonEmptyWave2a(
			el.Text(`a[id*="NameLink"]`),
			el.Text(`a[biobubblekey]`),
			el.Text(".ByLine a"),
		), 120)
		rawDate := firstNonEmptyWave2a(el.AttrOf("time", "datetime"), el.Text("time"))
		return "", author, normalizeCommunityDate(rawDate), bodyMD, links
	})
}

func b53RunBettermodeHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	// Security: strip all scripts/styles/noscript before parsing so __BM_DATA__ JWTs are never touched.
	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, b53Wave2bCommunityMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}

	proseEls := doc.Select("article.prose", 40)
	if len(proseEls) == 0 {
		proseEls = doc.Select(`[data-testid*="comment"] .prose`, 40)
	}
	if len(proseEls) == 0 {
		return nil
	}

	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text("main h1"),
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 280)
	if title == "" || isCommunityErrorTitle(title) || waveCommonIsNegativeTitle(title, &wave2bHelpCenterNegShellOpts.Title) {
		return nil
	}

	opAuthor := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text(`.post-member-bar a[href^="/member/"]`),
		doc.Text(`.post-member-bar`),
	), 120)
	opDate := normalizeCommunityDate(firstNonEmptyWave2a(
		doc.AttrOf("time", "datetime"),
		doc.AttrOf("time", "dateTime"),
		doc.Text("time"),
	))

	skipTags := map[string]bool{"script": true, "style": true, "noscript": true, "template": true, "svg": true}
	idx := 0
	return b53BuildClassicForumResult(ctx, extractorID, "bettermode", title, proseEls, func(el *HTMLNode) (string, string, string, string, []string) {
		idx++
		if isHelpCenterErrorBodyNode(el, false) {
			return "", "", "", "", nil
		}
		bodyMD, links := b53ExtractNodeMDWithQuotes(el, ctx.baseURL, ctx.htmlToMD, skipTags, nil, "blockquote")
		if idx == 1 {
			return "", opAuthor, opDate, bodyMD, links
		}
		return "", "", "", bodyMD, links
	})
}

func b53RunCircleHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, b53Wave2bCommunityMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}

	postEls := doc.Select("article.post-card", 40)
	if len(postEls) == 0 {
		postEls = doc.Select(".post__body, .tpr-content, .trix-content, .post-show__content", 40)
	}
	if len(postEls) == 0 {
		return nil
	}

	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text("h1.post-show__title"),
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 280)
	if title == "" || isCommunityErrorTitle(title) || waveCommonIsNegativeTitle(title, &wave2bHelpCenterNegShellOpts.Title) {
		return nil
	}

	opAuthor := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text(".post-author__name"),
		doc.Text(".author-name"),
		doc.Text(".user-name"),
	), 120)
	opDate := normalizeCommunityDate(firstNonEmptyWave2a(doc.AttrOf("time", "datetime"), doc.Text("time")))

	skipTags := map[string]bool{"script": true, "style": true, "noscript": true, "template": true, "svg": true}
	return b53BuildClassicForumResult(ctx, extractorID, "circle", title, postEls, func(el *HTMLNode) (string, string, string, string, []string) {
		bodyEl := el.First(".post__body, .tpr-content, .trix-content, .post-show__content")
		if bodyEl == nil {
			bodyEl = el
		}
		if isHelpCenterErrorBodyNode(bodyEl, false) {
			return "", "", "", "", nil
		}
		if bodyTxt := strings.TrimSpace(bodyEl.Text()); len(bodyTxt) < 400 && b53ReWave2bCommErrorBody.MatchString(bodyTxt) {
			return "", "", "", "", nil
		}
		bodyMD, links := b53ExtractNodeMDWithQuotes(bodyEl, ctx.baseURL, ctx.htmlToMD, skipTags, nil, "blockquote")
		a := SanitizeSchemaPlainField(firstNonEmptyWave2a(el.Text(".post-author__name"), el.Text(".author-name"), opAuthor), 120)
		d := normalizeCommunityDate(firstNonEmptyWave2a(el.AttrOf("time", "datetime"), el.Text("time")))
		if d == "" {
			d = opDate
		}
		return "", a, d, bodyMD, links
	})
}

var wave3GovTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{"406", "not acceptable", "forbidden"},
	ExtraErrorPrefixes: []string{
		"str_error_page_title",
		"opengov - page not found", "opengov-page not found", "opengov \u2013 page not found", "opengov \u2014 page not found",
	},
	ExtraGenericTitles: []string{
		"welcome to portal home", "search", "message bar",
		"accela citizen access", "selfservice public site", "arcgis hub",
		"public portal", "public portal | civicclerk", "public portal|civicclerk",
		"public portal - civicclerk", "public portal-civicclerk",
		"public portal \u2022 civicclerk", "public portal\u2022civicclerk",
	},
}

func wave3GovPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3GovStringVal(v), maxLen)
}

func wave3GovStringVal(v any) string {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case json.Number:
		return tv.String()
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		if tv == math.Trunc(tv) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		if tv {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func wave3GovExtractBalancedJSONAfterNeedle(src, needle string, maxScan int) map[string]any {
	var emptyFallback map[string]any
	offset := 0
	for attempt := 0; attempt < 6 && offset < len(src); attempt++ {
		rel := strings.Index(src[offset:], needle)
		if rel < 0 {
			break
		}
		after := offset + rel + len(needle)
		openRel := strings.IndexByte(src[after:], '{')
		if openRel < 0 {
			break
		}
		openIdx := after + openRel
		depth := 0
		inStr := false
		esc := false
		endCap := openIdx + maxScan
		if endCap > len(src) {
			endCap = len(src)
		}
		matchedEnd := -1
		for i := openIdx; i < endCap; i++ {
			ch := src[i]
			if inStr {
				if esc {
					esc = false
				} else if ch == '\\' {
					esc = true
				} else if ch == '"' {
					inStr = false
				}
				continue
			}
			switch ch {
			case '"':
				inStr = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					matchedEnd = i
					if parsed, ok := decodeJSONWithNumbers([]byte(src[openIdx : i+1])); ok {
						if obj, _ := parsed.(map[string]any); obj != nil {
							if len(obj) > 0 {
								return obj
							}
							if emptyFallback == nil {
								emptyFallback = obj
							}
						}
					}
				}
			}
			if matchedEnd >= 0 {
				break
			}
		}
		offset = after
	}
	return emptyFallback
}

var b53Wave3MediaRxDataTralbumDbl = newLazyRegexp(`(?is)\bdata-tralbum\s*=\s*"([^"]*)"`)

var b53Wave3MediaRxDataTralbumSgl = newLazyRegexp(`(?is)\bdata-tralbum\s*=\s*'([^']*)'`)

var b53Wave3MediaRxImdbGZLink = newLazyRegexp(`https?://datasets\.imdbws\.com/[A-Za-z0-9._-]+\.tsv\.gz`)

func wave3MediaFloatVal(v any) (float64, bool) {
	switch tv := v.(type) {
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return 0, false
		}
		return tv, true
	case int:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case json.Number:
		f, err := tv.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case string:
		s := strings.TrimSpace(strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(tv), "$"), ",", ""))
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func wave3MediaAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func b53Wave3MediaExtractIMDbDatasetsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	var links []string
	seen := make(map[string]bool)
	for _, match := range b53Wave3MediaRxImdbGZLink.FindAllString(rawHTML, 25) {
		wave3MediaAddLink(&links, seen, match, baseURL)
	}

	var recs []map[string]any
	var rows [][]string
	for _, l := range links {
		if len(recs) >= wave3MediaMaxRecords {
			break
		}
		fname := l
		if slash := strings.LastIndexByte(l, '/'); slash >= 0 && slash+1 < len(l) {
			fname = l[slash+1:]
		}
		rows = append(rows, []string{escapeDeclMarkdownBrackets(fname), l})
		recs = append(recs, map[string]any{
			"dataset":              fname,
			"url":                  l,
			"nonCommercialLicense": true,
			"license":              "IMDb Non-Commercial Datasets",
		})
	}

	nextObj := waveCommonExtractNextDataObj(rawHTML)
	var doc *HTMLDoc
	if len(recs) == 0 {
		doc = ParseHTMLDoc(rawHTML, wave3MediaMaxHTMLBytes)
		if doc != nil {
			for _, a := range doc.Select("a[href]", 60) {
				href := SanitizeSchemaHTTPSURL(a.AttrOrEmpty("href"), baseURL)
				if strings.Contains(href, "datasets.imdbws.com") && strings.HasSuffix(strings.ToLower(href), ".tsv.gz") {
					wave3MediaAddLink(&links, seen, href, baseURL)
					fname := href[strings.LastIndexByte(href, '/')+1:]
					rows = append(rows, []string{escapeDeclMarkdownBrackets(fname), href})
					recs = append(recs, map[string]any{
						"dataset":              fname,
						"url":                  href,
						"nonCommercialLicense": true,
						"license":              "IMDb Non-Commercial Datasets",
					})
				}
			}
		}
	}

	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3MediaTitleOpts, true, false)
	if title == "" {
		if nextObj != nil {
			if pp := wave3MediaNestedMap(nextObj, "props", "pageProps"); pp != nil {
				title = wave3MediaPlain(pp["title"], 200)
			}
		}
	}
	if len(recs) == 0 && title == "" {
		return nil
	}
	if title == "" {
		title = "IMDb Non-Commercial Datasets"
	}

	desc := waveCommonExtractMetaDesc(rawHTML)
	if len(recs) == 0 && desc == "" && doc != nil {
		desc = SanitizeSchemaPlainField(waveCommonCleanText(doc.Text("main p, article p")), 600)
	}
	if len(recs) == 0 && desc == "" {
		return nil
	}
	if len(recs) == 0 {
		recs = []map[string]any{{
			"title":                title,
			"nonCommercialLicense": true,
			"license":              "IMDb Non-Commercial Datasets",
		}}
	}

	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		"- **License**: IMDb Non-Commercial Datasets (`nonCommercialLicense: true`) — Personal and non-commercial use only per IMDb Non-Commercial Datasets terms.",
	}
	if desc != "" {
		blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(desc))
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Available Dataset Files\n\n"+formatDeclarativeGFMTable([]string{"File", "URL"}, rows))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

func b53Wave3MediaExtractBandcampHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	var ldMusic map[string]any
	for _, obj := range ldObjs {
		if waveCommonHasJSONLDType(obj, "MusicAlbum", "MusicRecording") {
			ldMusic = obj
			break
		}
	}

	var tralbum map[string]any
	rawAttr := ""
	if m := b53Wave3MediaRxDataTralbumDbl.FindStringSubmatch(rawHTML); len(m) >= 2 {
		rawAttr = m[1]
	} else if m := b53Wave3MediaRxDataTralbumSgl.FindStringSubmatch(rawHTML); len(m) >= 2 {
		rawAttr = m[1]
	}
	if rawAttr != "" {
		unescaped := strings.TrimSpace(stdhtml.UnescapeString(rawAttr))
		if strings.HasPrefix(unescaped, "{") {
			if parsed, ok := decodeJSONWithNumbers([]byte(unescaped)); ok {
				tralbum, _ = parsed.(map[string]any)
			}
		}
	}

	if ldMusic == nil && tralbum == nil {
		return nil
	}

	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc == nil {
			doc = ParseHTMLDoc(rawHTML, wave3MediaMaxHTMLBytes)
		}
		return doc
	}

	var title, artist, relDate, priceDisp, about string
	var tracks [][]string
	var trackNames []string
	var tags []string

	if tralbum != nil {
		artist = wave3MediaPlain(tralbum["artist"], 160)
		relDate = wave3MediaPlain(tralbum["album_release_date"], 48)
		if cur := wave3MediaNestedMap(tralbum, "current"); cur != nil {
			title = wave3MediaPlain(cur["title"], 240)
			if relDate == "" {
				relDate = wave3MediaPlain(cur["release_date"], 48)
			}
			about = wave3MediaPlain(cur["about"], 1600)
			if mp, okM := wave3MediaFloatVal(cur["minimum_price"]); okM {
				curCode := wave3MediaPlain(cur["currency"], 8)
				if mp == 0 {
					priceDisp = "Name Your Price / Free"
				} else if curCode != "" {
					priceDisp = fmt.Sprintf("%.2f %s", mp, curCode)
				} else {
					priceDisp = fmt.Sprintf("%.2f", mp)
				}
			}
		}
		if tArr, okT := tralbum["trackinfo"].([]any); okT {
			for idx, rt := range tArr {
				if len(tracks) >= wave3MediaMaxRecords {
					break
				}
				tm, okTM := rt.(map[string]any)
				if !okTM {
					continue
				}
				tn := wave3MediaPlain(tm["title"], 180)
				if tn == "" {
					continue
				}
				num := wave3MediaPlain(tm["track_num"], 12)
				if num == "" {
					num = strconv.Itoa(idx + 1)
				}
				dur := "-"
				if dSec, okD := wave3MediaFloatVal(tm["duration"]); okD && dSec > 0 {
					sec := int(dSec)
					dur = fmt.Sprintf("%d:%02d", sec/60, sec%60)
				}
				trackNames = append(trackNames, tn)
				tracks = append(tracks, []string{escapeDeclMarkdownBrackets(num), escapeDeclMarkdownBrackets(tn), escapeDeclMarkdownBrackets(dur)})
			}
		}
	}

	if ldMusic != nil {
		if title == "" {
			title = wave3MediaPlain(ldMusic["name"], 240)
		}
		if artist == "" {
			artist = wave3MediaNameField(ldMusic["byArtist"], 160)
		}
		if relDate == "" {
			relDate = wave3MediaPlain(ldMusic["datePublished"], 48)
		}
		if about == "" {
			about = wave3MediaPlain(ldMusic["description"], 1600)
		}
		if len(tags) == 0 {
			if kw := wave3MediaNameField(ldMusic["keywords"], 200); kw != "" {
				for _, k := range strings.Split(kw, ",") {
					if ck := strings.TrimSpace(k); ck != "" {
						tags = append(tags, ck)
					}
				}
			}
		}
		if len(tracks) == 0 {
			if trkObj := wave3MediaNestedMap(ldMusic, "track"); trkObj != nil {
				if els, okE := trkObj["itemListElement"].([]any); okE {
					for idx, el := range els {
						if len(tracks) >= wave3MediaMaxRecords {
							break
						}
						em, okEM := el.(map[string]any)
						if !okEM {
							continue
						}
						item := em
						if sub := wave3MediaNestedMap(em, "item"); sub != nil {
							item = sub
						}
						tn := wave3MediaPlain(item["name"], 180)
						if tn == "" {
							continue
						}
						pos := wave3MediaFirstNonEmpty(wave3MediaPlain(em["position"], 12), strconv.Itoa(idx+1))
						trackNames = append(trackNames, tn)
						tracks = append(tracks, []string{escapeDeclMarkdownBrackets(pos), escapeDeclMarkdownBrackets(tn), "-"})
					}
				}
			}
		}
	}

	if len(tags) == 0 && strings.Contains(rawHTML, "tag") {
		if d := ensureDoc(); d != nil {
			for _, tn := range d.Select(".tralbum-tags .tag, a.tag", 12) {
				if ts := SanitizeSchemaPlainField(waveCommonCleanText(tn.Text()), 48); ts != "" {
					tags = append(tags, ts)
				}
			}
		}
	}

	if title == "" {
		title = waveCommonExtractDocTitle(ensureDoc(), rawHTML, &wave3MediaTitleOpts, true, false)
	}
	if title == "" {
		return nil
	}

	var bullets []string
	if artist != "" {
		bullets = append(bullets, "- **Artist**: "+escapeDeclMarkdownBrackets(artist))
	}
	if relDate != "" {
		bullets = append(bullets, "- **Release Date**: "+escapeDeclMarkdownBrackets(relDate))
	}
	if priceDisp != "" {
		bullets = append(bullets, "- **Price**: "+escapeDeclMarkdownBrackets(priceDisp))
	}
	if len(tags) > 0 {
		bullets = append(bullets, "- **Tags**: "+escapeDeclMarkdownBrackets(strings.Join(tags, ", ")))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if about != "" {
		blocks = append(blocks, "## About\n\n"+escapeDeclPlainTextPreservingNewlines(about))
	}
	if len(tracks) > 0 {
		blocks = append(blocks, "## Tracklist\n\n"+formatDeclarativeGFMTable([]string{"#", "Track", "Duration"}, tracks))
	}

	rec := map[string]any{"title": title}
	if artist != "" {
		rec["artist"] = artist
	}
	if relDate != "" {
		rec["releaseDate"] = relDate
	}
	if priceDisp != "" {
		rec["price"] = priceDisp
	}
	if len(trackNames) > 0 {
		rec["tracks"] = trackNames
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Author:        artist,
		PublishedTime: relDate,
		Description:   sliceRunesMax(about, 260),
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{rec},
	}
}

const wave3StoreMaxHTMLBytes = 2 * 1024 * 1024

const wave3StoreMaxRecords = 30

var b53Wave3StoreRxHydratedTrack = newLazyRegexp(`(?i)(?:"trackingNumber"|"tracking_number"|"checkpoints"|"trackingStatus"|"deliveryStatus"|"orderNumber"|"order_number"|"courierSlug"|"slug"\s*:\s*"(?:ups|usps|fedex|dhl|ontrac|lasership|dpd|royal-mail))`)

var b53Wave3StoreTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"forbidden", "tracking not found", "shipment not found",
		"article not found", "product not found",
	},
	ExtraGenericTitles: []string{
		"search", "menu", "navigation", "route tracking",
	},
}

var wave3StoreNegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectStoreSegments: true,
	},
	Title:            b53Wave3StoreTitleOpts,
	CheckH1Negative:  true,
	SPAShellMaxBytes: -1,
	HardBodyMarkers: []string{
		"cf-mitigated", "cdn-cgi/challenge-platform",
		"checking your browser before accessing",
		"enable javascript and cookies to continue",
		"ddos-guard", "px-captcha",
	},
	CustomCheck: func(_, _, low, _, _ string, _ bool) bool {
		doc := ParseHTMLDoc(low, 64*1024)
		title := strings.TrimSpace(doc.Text("title"))
		h1 := strings.TrimSpace(doc.Text("h1"))
		if waveCommonIsNegativeTitle(title, &b53Wave3StoreTitleOpts) || waveCommonIsNegativeTitle(h1, &b53Wave3StoreTitleOpts) {
			return true
		}
		bodyText := waveCommonCleanText(doc.Text("body"))
		if strings.Contains(low, "scheduled maintenance") || strings.Contains(low, "down for maintenance") || strings.Contains(low, "temporarily unavailable") {
			if len(bodyText) < 800 {
				return true
			}
		}
		if len(bodyText) < 120 &&
			!strings.Contains(low, "__next_data__") &&
			!strings.Contains(low, "__remixcontext") &&
			!strings.Contains(low, "selling_plan") &&
			!strings.Contains(low, "ld+json") &&
			!strings.Contains(low, "klaviyo") &&
			!strings.Contains(low, "attn.tv") {
			if strings.Contains(low, `id="root"`) || strings.Contains(low, `id='root'`) ||
				strings.Contains(low, `id="app"`) || strings.Contains(low, `id='app'`) ||
				strings.Contains(low, `id="__next"`) || strings.Contains(low, `id="__nuxt"`) ||
				waveCommonIsGenericTitle(title, &b53Wave3StoreTitleOpts) {
				return true
			}
		}
		return false
	},
}

func wave3StorePlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(v, maxLen)
}

func wave3StoreFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func b53Wave3StoreLowerProbe(rawHTML string, maxBytes int) string {
	return strings.ToLower(truncateUTF8SafeFullDocGo(rawHTML, maxBytes))
}

func b53Wave3StoreValidateISODate(raw string) string {
	s := strings.TrimSpace(raw)
	if d, ok := waveCommonMatchISODatePrefix(s, false); ok {
		return d
	}
	return ""
}

func b53Wave3StoreHTMLToMD(frag, baseURL string) (string, []string) {
	trimmed := strings.TrimSpace(frag)
	if trimmed == "" {
		return "", nil
	}
	if !strings.Contains(trimmed, "<") {
		return SanitizeSchemaPlainField(trimmed, 8000), nil
	}
	ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+trimmed+"</body></html>", FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         false,
		IncludeImages:           true,
		IsFragment:              true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return ext.Markdown, ext.Links
}

func b53Wave3StoreExtractScriptJSONByID(rawHTML, scriptID string) (any, bool) {
	marker := fmt.Sprintf(`id="%s"`, scriptID)
	idx := indexFoldASCIIExtract(rawHTML, strings.ToLower(marker))
	if idx < 0 {
		markerSQ := fmt.Sprintf(`id='%s'`, scriptID)
		idx = indexFoldASCIIExtract(rawHTML, strings.ToLower(markerSQ))
	}
	if idx < 0 {
		return nil, false
	}
	gt := strings.IndexByte(rawHTML[idx:], '>')
	if gt < 0 {
		return nil, false
	}
	start := idx + gt + 1
	endRel := indexFoldASCIIExtract(rawHTML[start:], "</script>")
	if endRel < 0 || endRel > 1024*1024 {
		return nil, false
	}
	rawJSON := strings.TrimSpace(rawHTML[start : start+endRel])
	if rawJSON == "" || (rawJSON[0] != '{' && rawJSON[0] != '[') {
		return nil, false
	}
	return decodeJSONWithNumbers([]byte(rawJSON))
}

func wave3StoreAppendLink(links *[]string, seen map[string]bool, rawURL string) {
	if rawURL == "" || seen[rawURL] || len(*links) >= 40 {
		return
	}
	seen[rawURL] = true
	*links = append(*links, rawURL)
}

func wave3StoreAsSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func b53Wave3StoreExtractAfterShipHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	low := b53Wave3StoreLowerProbe(rawHTML, 256*1024)
	if !strings.Contains(low, "aftership") &&
		!(strings.Contains(rawHTML, "__NEXT_DATA__") && (strings.Contains(low, "tracking") || strings.Contains(low, "checkpoint"))) {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 256*1024)
	title := wave3StoreFirstNonEmpty(
		wave3StorePlain(doc.Text("h1"), 220),
		wave3StorePlain(doc.Text("title"), 220),
	)

	var md []string
	var recs []map[string]any
	var links []string
	seenLinks := map[string]bool{}

	// 1. Parse __NEXT_DATA__ for tracking payload or portal brand config
	trackingNum := ""
	courier := ""
	status := ""
	estDelivery := ""
	brandName := ""

	type checkpointRow struct {
		Time     string
		Location string
		Status   string
		Message  string
	}
	var checkpoints []checkpointRow

	if nextObj, okNext := b53Wave3StoreExtractScriptJSONByID(rawHTML, "__NEXT_DATA__"); okNext {
		if nm := waveCommonAsMap(nextObj); nm != nil {
			if props := waveCommonAsMap(nm["props"]); props != nil {
				if pageProps := waveCommonAsMap(props["pageProps"]); pageProps != nil {
					if org := waveCommonAsMap(pageProps["organization"]); org != nil {
						brandName = wave3StorePlain(org["name"], 140)
					}
					if brandName == "" {
						if portal := waveCommonAsMap(pageProps["portal"]); portal != nil {
							brandName = wave3StorePlain(portal["brandName"], 140)
						}
					}
					tr := waveCommonAsMap(pageProps["tracking"])
					if tr == nil {
						tr = waveCommonAsMap(pageProps["shipment"])
					}
					if tr != nil {
						trackingNum = wave3StoreFirstNonEmpty(wave3StorePlain(tr["tracking_number"], 80), wave3StorePlain(tr["trackingNumber"], 80))
						courier = wave3StoreFirstNonEmpty(wave3StorePlain(tr["courier_name"], 100), wave3StorePlain(tr["slug"], 80), wave3StorePlain(tr["courier"], 100))
						status = wave3StoreFirstNonEmpty(wave3StorePlain(tr["subtag_message"], 120), wave3StorePlain(tr["tag"], 80), wave3StorePlain(tr["status"], 80))
						estDelivery = wave3StoreFirstNonEmpty(
							b53Wave3StoreValidateISODate(wave3StorePlain(tr["expected_delivery"], 40)),
							wave3StorePlain(tr["expected_delivery"], 60),
						)
						for i, rawCP := range wave3StoreAsSlice(tr["checkpoints"]) {
							if i >= 25 {
								break
							}
							if cpm := waveCommonAsMap(rawCP); cpm != nil {
								checkpoints = append(checkpoints, checkpointRow{
									Time:     wave3StoreFirstNonEmpty(wave3StorePlain(cpm["checkpoint_time"], 40), wave3StorePlain(cpm["time"], 40)),
									Location: wave3StoreFirstNonEmpty(wave3StorePlain(cpm["location"], 100), wave3StorePlain(cpm["city"], 80)),
									Status:   wave3StoreFirstNonEmpty(wave3StorePlain(cpm["tag"], 60), wave3StorePlain(cpm["subtag_message"], 80)),
									Message:  wave3StorePlain(cpm["message"], 200),
								})
							}
						}
					}
				}
			}
		}
	}

	// 2. Fallback to hydrated AfterShip DOM
	if trackingNum == "" {
		trackingNum = wave3StorePlain(doc.Text(".tracking-number, [data-testid='tracking-number']"), 80)
	}
	if status == "" {
		status = wave3StorePlain(doc.Text(".tracking-status, [data-testid='tracking-status'], .tag-label"), 120)
	}
	if courier == "" {
		courier = wave3StorePlain(doc.Text(".courier-name, [data-testid='courier-name']"), 100)
	}
	if len(checkpoints) == 0 {
		for _, cp := range doc.Select(".checkpoint, .checkpoints-list li", 20) {
			msg := waveCommonCleanText(cp.Text())
			if len(msg) > 6 {
				checkpoints = append(checkpoints, checkpointRow{Message: wave3StorePlain(msg, 200)})
			}
		}
	}

	bodyText := waveCommonCleanText(doc.Text("main, .tracking-container, body"))
	hasTrackingData := trackingNum != "" || status != "" || len(checkpoints) > 0
	hasHydratedPortal := brandName != "" && len(bodyText) >= 80
	if !hasTrackingData && !hasHydratedPortal {
		return nil
	}

	heading := wave3StoreFirstNonEmpty(title, brandName, "AfterShip Order Tracking")
	md = append(md, "# "+escapeDeclMarkdownBrackets(heading))
	var bullets []string
	if brandName != "" {
		bullets = append(bullets, "- **Merchant**: "+escapeDeclMarkdownBrackets(brandName))
	}
	if trackingNum != "" {
		bullets = append(bullets, "- **Tracking Number**: `"+trackingNum+"`")
	}
	if courier != "" {
		bullets = append(bullets, "- **Carrier**: "+escapeDeclMarkdownBrackets(courier))
	}
	if status != "" {
		bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(status))
	}
	if estDelivery != "" {
		bullets = append(bullets, "- **Estimated Delivery**: "+escapeDeclMarkdownBrackets(estDelivery))
	}
	if len(bullets) > 0 {
		md = append(md, strings.Join(bullets, "\n"))
	}

	if len(checkpoints) > 0 {
		var rows []string
		for _, cp := range checkpoints {
			rows = append(rows, fmt.Sprintf("| %s | %s | %s | %s |",
				escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(cp.Time, "-")),
				escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(cp.Location, "-")),
				escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(cp.Status, "-")),
				escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(cp.Message, "-"))))
			recs = append(recs, map[string]any{
				"type":     "checkpoint",
				"time":     cp.Time,
				"location": cp.Location,
				"status":   cp.Status,
				"message":  cp.Message,
			})
		}
		md = append(md, "## Tracking Checkpoints\n\n| Time | Location | Status | Event |\n|---|---|---|---|\n"+strings.Join(rows, "\n"))
	} else if bodyText != "" {
		md = append(md, "## Tracking Portal\n\n"+wave3StorePlain(bodyText, 1200))
		recs = append(recs, map[string]any{"type": "portal", "brand": brandName, "tracking_number": trackingNum})
	}

	for _, a := range doc.Select("a[href]", 20) {
		if href, ok := a.Attr("href"); ok {
			wave3StoreAppendLink(&links, seenLinks, waveCommonResolveHTTPURL(href, baseURL, true))
		}
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       heading,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

func b53Wave3StoreExtractBrandedTrackingHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	probe := truncateUTF8SafeFullDocGo(rawHTML, 256*1024)
	low := strings.ToLower(probe)
	if !strings.Contains(low, "narvar") &&
		!strings.Contains(low, "parcelpanel") &&
		!strings.Contains(low, "routeapp.io") &&
		!strings.Contains(low, "tracking.route.com") &&
		!strings.Contains(low, "route tracking") &&
		!strings.Contains(low, "malomo") &&
		!strings.Contains(low, "wonderment") {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 256*1024)
	bodyText := waveCommonCleanText(doc.Text("body"))

	// Strictly reject empty 1 KB CSR shells like tracking.route.com/ lacking hydrated tracking/order/checkpoint payload
	hasHydratedTrack := b53Wave3StoreRxHydratedTrack.MatchString(probe)
	if !hasHydratedTrack && len(bodyText) < 200 {
		return nil
	}
	if strings.Contains(low, "route tracking") && !hasHydratedTrack {
		return nil
	}

	platform := "Branded Tracking"
	switch {
	case strings.Contains(low, "narvar"):
		platform = "Narvar"
	case strings.Contains(low, "parcelpanel"):
		platform = "ParcelPanel"
	case strings.Contains(low, "route"):
		platform = "Route"
	case strings.Contains(low, "malomo"):
		platform = "Malomo"
	case strings.Contains(low, "wonderment"):
		platform = "Wonderment"
	}

	trackingNum := ""
	orderNum := ""
	carrier := ""
	status := ""
	retailer := ""
	var checkpointLines []string
	var recs []map[string]any

	if nextObj, okNext := b53Wave3StoreExtractScriptJSONByID(rawHTML, "__NEXT_DATA__"); okNext {
		if nm := waveCommonAsMap(nextObj); nm != nil {
			if props := waveCommonAsMap(nm["props"]); props != nil {
				if pp := waveCommonAsMap(props["pageProps"]); pp != nil {
					retailer = wave3StoreFirstNonEmpty(wave3StorePlain(pp["retailer"], 100), wave3StorePlain(pp["retailerName"], 100), wave3StorePlain(pp["brand"], 100))
					trackingNum = wave3StoreFirstNonEmpty(wave3StorePlain(pp["trackingNumber"], 80), wave3StorePlain(pp["tracking_number"], 80))
					orderNum = wave3StoreFirstNonEmpty(wave3StorePlain(pp["orderNumber"], 80), wave3StorePlain(pp["order_number"], 80))
					carrier = wave3StoreFirstNonEmpty(wave3StorePlain(pp["carrier"], 80), wave3StorePlain(pp["carrierName"], 80))
					status = wave3StoreFirstNonEmpty(wave3StorePlain(pp["status"], 100), wave3StorePlain(pp["deliveryStatus"], 100))
					if tr := waveCommonAsMap(pp["tracking"]); tr != nil {
						trackingNum = wave3StoreFirstNonEmpty(trackingNum, wave3StorePlain(tr["trackingNumber"], 80), wave3StorePlain(tr["tracking_number"], 80))
						carrier = wave3StoreFirstNonEmpty(carrier, wave3StorePlain(tr["carrier"], 80))
						status = wave3StoreFirstNonEmpty(status, wave3StorePlain(tr["status"], 100))
						for i, rawCP := range wave3StoreAsSlice(tr["checkpoints"]) {
							if i >= 20 {
								break
							}
							if cpm := waveCommonAsMap(rawCP); cpm != nil {
								msg := wave3StoreFirstNonEmpty(wave3StorePlain(cpm["message"], 200), wave3StorePlain(cpm["description"], 200), wave3StorePlain(cpm["status"], 120))
								dt := wave3StoreFirstNonEmpty(wave3StorePlain(cpm["time"], 40), wave3StorePlain(cpm["date"], 40))
								loc := wave3StorePlain(cpm["location"], 100)
								if msg != "" {
									checkpointLines = append(checkpointLines, fmt.Sprintf("- %s %s %s", dt, loc, msg))
									recs = append(recs, map[string]any{"type": "checkpoint", "time": dt, "location": loc, "message": msg})
								}
							}
						}
					}
				}
			}
		}
	}

	if trackingNum == "" {
		trackingNum = wave3StorePlain(doc.Text(".tracking-number, .pp_tracking_number, [data-testid='tracking-number']"), 80)
	}
	if status == "" {
		status = wave3StorePlain(doc.Text(".tracking-status, .pp_tracking_status, .shipment-status"), 120)
	}
	if carrier == "" {
		carrier = wave3StorePlain(doc.Text(".carrier-name, .pp_carrier_name"), 100)
	}
	if len(checkpointLines) == 0 {
		for _, el := range doc.Select(".pp_checkpoint, .tracking-event, .checkpoint-item", 20) {
			txt := waveCommonCleanText(el.Text())
			if len(txt) > 6 {
				checkpointLines = append(checkpointLines, "- "+wave3StorePlain(txt, 220))
				recs = append(recs, map[string]any{"type": "checkpoint", "message": wave3StorePlain(txt, 220)})
			}
		}
	}

	title := wave3StoreFirstNonEmpty(
		wave3StorePlain(doc.Text("h1"), 200),
		wave3StorePlain(doc.Text("title"), 200),
		platform+" Tracking",
	)
	hasHydratedPayload := trackingNum != "" || orderNum != "" || status != "" || len(checkpointLines) > 0 || (retailer != "" && len(bodyText) >= 120)
	if !hasHydratedPayload {
		return nil
	}

	var md []string
	md = append(md, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Tracking Platform**: "+platform)
	if retailer != "" {
		bullets = append(bullets, "- **Retailer**: "+escapeDeclMarkdownBrackets(retailer))
	}
	if orderNum != "" {
		bullets = append(bullets, "- **Order**: `"+orderNum+"`")
	}
	if trackingNum != "" {
		bullets = append(bullets, "- **Tracking Number**: `"+trackingNum+"`")
	}
	if carrier != "" {
		bullets = append(bullets, "- **Carrier**: "+escapeDeclMarkdownBrackets(carrier))
	}
	if status != "" {
		bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(status))
	}
	md = append(md, strings.Join(bullets, "\n"))
	if len(checkpointLines) > 0 {
		md = append(md, "## Checkpoints\n\n"+strings.Join(checkpointLines, "\n"))
	} else if bodyText != "" {
		md = append(md, "## Tracking Details\n\n"+wave3StorePlain(bodyText, 1200))
		recs = append(recs, map[string]any{"type": "tracking", "platform": platform, "retailer": retailer, "status": status})
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(md, "\n\n"),
		Records:     recs,
	}
}

func b53Wave3StoreExtractGorgiasReamazeHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	low := b53Wave3StoreLowerProbe(rawHTML, 256*1024)
	isGorgias := strings.Contains(low, "assets.gorgias.help") || strings.Contains(low, "gorgias.help") || strings.Contains(low, "gorgias-help")
	if !isGorgias && len(rawHTML) > 256*1024 {
		isGorgias = indexFoldASCIIExtract(rawHTML, "gorgias.help") >= 0 || indexFoldASCIIExtract(rawHTML, "gorgias-help") >= 0
	}
	isReamaze := strings.Contains(low, "cdn.reamaze.com") || strings.Contains(low, "reamaze.com") || (strings.Contains(low, "topic-index") && strings.Contains(low, "reamaze"))
	if !isGorgias && !isReamaze {
		return nil
	}

	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc == nil {
			slim := stripScriptsAndStylesDeclHTML(rawHTML)
			if len(slim) > 512*1024 {
				slim = truncateUTF8SafeFullDocGo(slim, 512*1024)
			}
			doc = ParseHTMLDoc(slim, 512*1024)
		}
		return doc
	}
	var md []string
	var recs []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	title := ""
	desc := ""

	resolveGorgiasSlugURL := func(m map[string]any) string {
		if m == nil {
			return ""
		}
		if direct := wave3StoreFirstNonEmpty(wave3StorePlain(m["url"], 400), wave3StorePlain(m["path"], 400)); direct != "" {
			return waveCommonResolveHTTPURL(direct, baseURL, true)
		}
		slug := strings.Trim(wave3StorePlain(m["slug"], 200), "/")
		if slug == "" {
			return ""
		}
		if u, err := url.Parse(baseURL); err == nil && u.Scheme != "" && u.Host != "" {
			if idxArt := strings.Index(u.Path, "/articles/"); idxArt >= 0 {
				return waveCommonResolveHTTPURL(u.Path[:idxArt+len("/articles/")]+slug, baseURL, true)
			}
			return waveCommonResolveHTTPURL("/articles/"+slug, baseURL, true)
		}
		return ""
	}

	if isGorgias {
		// Parse Gorgias __NEXT_DATA__
		if nextObj, okNext := b53Wave3StoreExtractScriptJSONByID(rawHTML, "__NEXT_DATA__"); okNext {
			if nm := waveCommonAsMap(nextObj); nm != nil {
				if props := waveCommonAsMap(nm["props"]); props != nil {
					if pp := waveCommonAsMap(props["pageProps"]); pp != nil {
						if art := waveCommonAsMap(pp["article"]); art != nil {
							title = wave3StorePlain(art["title"], 250)
							desc = wave3StorePlain(art["excerpt"], 300)
							bodyHTML := wave3StoreFirstNonEmpty(wave3StorePlain(art["body"], 64*1024), wave3StorePlain(art["bodyHtml"], 64*1024))
							if bodyHTML != "" {
								bodyMD, bodyLinks := b53Wave3StoreHTMLToMD(bodyHTML, baseURL)
								if title != "" {
									md = append(md, "# "+escapeDeclMarkdownBrackets(title))
								}
								md = append(md, "- **Help Center**: Gorgias")
								if upd := b53Wave3StoreValidateISODate(wave3StorePlain(art["updatedAt"], 40)); upd != "" {
									md[len(md)-1] += "\n- **Updated**: " + upd
								}
								if bodyMD != "" {
									md = append(md, bodyMD)
								}
								for _, l := range bodyLinks {
									wave3StoreAppendLink(&links, seenLinks, l)
								}
								recs = append(recs, map[string]any{"type": "article", "platform": "gorgias", "title": title})
							}
						}
						if len(recs) == 0 {
							var articleItems []string
							var navItems []string
							seenCats := map[string]bool{}

							if selCat := waveCommonAsMap(pp["selectedCategory"]); selCat != nil {
								if ct := wave3StoreFirstNonEmpty(wave3StorePlain(selCat["name"], 220), wave3StorePlain(selCat["title"], 220)); ct != "" {
									title = ct
								}
								if cd := wave3StoreFirstNonEmpty(wave3StorePlain(selCat["description"], 300), wave3StorePlain(selCat["subtitle"], 300)); cd != "" {
									desc = cd
								}
							}

							childArticles := wave3StoreAsSlice(pp["childrenArticles"])
							if len(childArticles) == 0 {
								if selCat := waveCommonAsMap(pp["selectedCategory"]); selCat != nil {
									childArticles = wave3StoreAsSlice(selCat["childrenArticles"])
									if len(childArticles) == 0 {
										childArticles = wave3StoreAsSlice(selCat["articles"])
									}
								}
							}
							for _, rawArt := range childArticles {
								if len(recs) >= wave3StoreMaxRecords {
									break
								}
								am := waveCommonAsMap(rawArt)
								if am == nil {
									continue
								}
								at := wave3StoreFirstNonEmpty(wave3StorePlain(am["title"], 200), wave3StorePlain(am["name"], 200))
								if at == "" {
									continue
								}
								au := resolveGorgiasSlugURL(am)
								ax := wave3StoreFirstNonEmpty(wave3StorePlain(am["excerpt"], 240), wave3StorePlain(am["description"], 240), wave3StorePlain(am["summary"], 240))
								line := "- " + escapeDeclMarkdownBrackets(at)
								if au != "" {
									line = fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(at), au)
									wave3StoreAppendLink(&links, seenLinks, au)
								}
								if ax != "" {
									line += " — " + escapeDeclMarkdownBrackets(ax)
								}
								articleItems = append(articleItems, line)
								rec := map[string]any{"type": "article", "platform": "gorgias", "title": at}
								if title != "" {
									rec["category"] = title
								}
								if au != "" {
									rec["url"] = au
								}
								if ax != "" {
									rec["excerpt"] = ax
								}
								recs = append(recs, rec)
							}

							appendCategories := func(rawCats []any) {
								for _, rawCat := range rawCats {
									cm := waveCommonAsMap(rawCat)
									if cm == nil {
										continue
									}
									cn := wave3StoreFirstNonEmpty(wave3StorePlain(cm["name"], 140), wave3StorePlain(cm["title"], 140))
									if cn == "" {
										continue
									}
									ck := strings.ToLower(cn)
									if seenCats[ck] {
										continue
									}
									seenCats[ck] = true
									cu := resolveGorgiasSlugURL(cm)
									if cu != "" {
										navItems = append(navItems, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(cn), cu))
										wave3StoreAppendLink(&links, seenLinks, cu)
									} else {
										navItems = append(navItems, "- "+escapeDeclMarkdownBrackets(cn))
									}
									if len(recs) < wave3StoreMaxRecords {
										catRec := map[string]any{"type": "category", "platform": "gorgias", "name": cn}
										if cu != "" {
											catRec["url"] = cu
										}
										recs = append(recs, catRec)
									}
								}
							}
							appendCategories(wave3StoreAsSlice(pp["categories"]))
							appendCategories(wave3StoreAsSlice(pp["sidebarCategories"]))

							for _, rawNav := range wave3StoreAsSlice(pp["headerNavigationItems"]) {
								if nm2 := waveCommonAsMap(rawNav); nm2 != nil {
									nt := wave3StorePlain(nm2["label"], 120)
									nu := waveCommonResolveHTTPURL(wave3StorePlain(nm2["url"], 400), baseURL, true)
									if nt != "" {
										if nu != "" {
											navItems = append(navItems, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(nt), nu))
											wave3StoreAppendLink(&links, seenLinks, nu)
										} else {
											navItems = append(navItems, "- "+escapeDeclMarkdownBrackets(nt))
										}
									}
								}
							}
							if len(articleItems) > 0 || len(navItems) > 0 {
								if title == "" {
									d := ensureDoc()
									title = wave3StoreFirstNonEmpty(wave3StorePlain(d.Text("h1"), 220), wave3StorePlain(d.Text("title"), 220), "Gorgias Help Center")
								}
								md = append(md, "# "+escapeDeclMarkdownBrackets(title))
								md = append(md, "- **Help Center**: Gorgias")
								if desc != "" {
									md = append(md, escapeDeclMarkdownBrackets(desc))
								}
								if len(articleItems) > 0 {
									md = append(md, "## Articles\n\n"+strings.Join(articleItems, "\n"))
								}
								if len(navItems) > 0 {
									md = append(md, "## Topics\n\n"+strings.Join(navItems, "\n"))
								}
							}
						}
					}
				}
			}
		}
	}

	// Re:amaze branch (or Gorgias DOM fallback)
	if len(md) == 0 {
		d := ensureDoc()
		platform := "Re:amaze"
		if isGorgias {
			platform = "Gorgias"
		}
		title = wave3StoreFirstNonEmpty(
			wave3StorePlain(d.Text(`h1[itemprop="name"]`), 250),
			wave3StorePlain(d.Text("h1"), 250),
			wave3StorePlain(d.Text("title"), 250),
		)
		if title == "" {
			return nil
		}
		bodyHTML := wave3StoreFirstNonEmpty(
			d.HTML(`[itemprop="text"]`),
			d.HTML(".kb-article-body"),
			d.HTML(".article-content"),
			d.HTML("article"),
		)
		bodyMD, bodyLinks := b53Wave3StoreHTMLToMD(bodyHTML, baseURL)
		for _, l := range bodyLinks {
			wave3StoreAppendLink(&links, seenLinks, l)
		}

		var topicLines []string
		for _, a := range d.Select(".topic-index a, .content-list a, .kb-topic-list a", 30) {
			txt := waveCommonCleanText(a.Text())
			href, _ := a.Attr("href")
			resolved := waveCommonResolveHTTPURL(href, baseURL, true)
			if txt != "" && resolved != "" {
				topicLines = append(topicLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(txt), resolved))
				wave3StoreAppendLink(&links, seenLinks, resolved)
				if len(recs) < wave3StoreMaxRecords {
					recs = append(recs, map[string]any{"type": "article_link", "platform": strings.ToLower(platform), "title": txt, "url": resolved})
				}
			}
		}

		if bodyMD == "" && len(topicLines) == 0 {
			return nil
		}
		md = append(md, "# "+escapeDeclMarkdownBrackets(title))
		md = append(md, "- **Help Center**: "+platform)
		if bodyMD != "" {
			md = append(md, bodyMD)
			if len(recs) == 0 {
				recs = append(recs, map[string]any{"type": "article", "platform": strings.ToLower(platform), "title": title})
			}
		}
		if len(topicLines) > 0 {
			md = append(md, "## Articles & Topics\n\n"+strings.Join(topicLines, "\n"))
		}
	}

	if len(md) == 0 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

func waveCommonResolveHTTPURL(rawRef, baseURL string, allowProtoRel bool) string {
	ref := strings.TrimSpace(stdhtml.UnescapeString(rawRef))
	lowRef := strings.ToLower(ref)
	if ref == "" || strings.HasPrefix(ref, "#") || strings.HasPrefix(lowRef, "javascript:") || strings.HasPrefix(lowRef, "mailto:") {
		return ""
	}
	if allowProtoRel && strings.HasPrefix(ref, "//") {
		ref = "https:" + ref
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if u.IsAbs() {
		if u.Scheme == "https" || u.Scheme == "http" {
			return u.String()
		}
		return ""
	}
	if baseURL == "" {
		return ""
	}
	b, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	res := b.ResolveReference(u)
	if res.Scheme == "https" || res.Scheme == "http" {
		return res.String()
	}
	return ""
}
