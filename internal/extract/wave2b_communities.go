package extract

import (
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	wave2bCommunityMaxRecords   = 25
	wave2bCommunityMaxHTMLBytes = 512 * 1024
)

var (
	reWave2bCommOrdinalDate = newLazyRegexp(`(?i)\b(\d{1,2})(?:st|nd|rd|th)\s+`)
	reWave2bCommVBPostID    = newLazyRegexp(`(?i)^post(?:_message_)?(\d{1,20})$`)
	reWave2bCommPHPBBPostID = newLazyRegexp(`(?i)^p(\d{1,20})$`)
	reWave2bCommIPSComment  = newLazyRegexp(`(?i)^elComment_(\d{1,20})$`)
	reWave2bCommVanillaID   = newLazyRegexp(`(?i)^(?:Discussion|Comment)_(\d{1,20})$`)
	reWave2bCommErrorBody   = newLazyRegexp(`(?i)(?:vbulletin\s+message|no\s+thread\s+specified|the\s+requested\s+topic\s+does\s+not\s+exist|this\s+topic\s+does\s+not\s+exist|sorry,\s+we\s+could\s+not\s+find\s+that|discussion\s+not\s+found\.?|the\s+(?:discussion|topic|post)\s+you\s+requested)`)
	reWave2bCommHLErrorCode = newLazyRegexp(`(?i)\berror\s+code\s*:\s*[0-9a-z-]{4,}`)
)

func formatWave2bCommunityJSONMode(mode string, parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	switch mode {
	case "vanilla_forums":
		return formatVanillaForumsJSON(parsed, origURL)
	default:
		return nil, false
	}
}

func runWave2bCommunityHTMLMode(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || ctx.rawHTML == "" {
		return nil
	}
	var res *DeclarativePostFetchResult
	switch mode {
	case "vanilla_forums_html":
		res = runVanillaForumsHTML(ctx, extractorID)
	case "classic_forum_pack_html":
		res = runClassicForumPackHTML(ctx, extractorID)
	case "modern_community_pack_html":
		res = runModernCommunityPackHTML(ctx, extractorID)
	default:
		return nil
	}
	if res != nil && (isHelpCenterExactErrorHeading(res.Title) || isHelpCenterNegativeTitleDeclHTML(res.Title) || isCommunityErrorTitle(res.Title)) {
		return nil
	}
	return res
}

func isCommunityErrorTitle(title string) bool {
	low := strings.ToLower(strings.TrimSpace(title))
	if low == "" {
		return false
	}
	if low == "forum | information" || low == "information" || low == "vbulletin message" ||
		strings.Contains(low, "sorry, we could not find that") ||
		strings.Contains(low, "error - ") || strings.HasSuffix(low, " | information") {
		return true
	}
	return false
}

func hasCommunityNegativeShellCtx(ctx *htmlExtractContextDeclHTML) bool {
	if ctx == nil {
		return true
	}
	if ctx.getHelpCenterNeg() {
		return true
	}
	probe := ctx.rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	title := extractTitleLinearQuick(probe)
	if isCommunityErrorTitle(title) {
		return true
	}
	lower := ctx.getLowerProbe64K()
	if strings.Contains(lower, "just a moment...") && strings.Contains(lower, "cloudflare") {
		return true
	}
	return false
}

func normalizeCommunityDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 96)
	if s == "" {
		return ""
	}
	if iso := normalizeISODateWave2a(s); iso != "" {
		return iso
	}
	if hc := normalizeHelpCenterDate(s); hc != "" {
		return hc
	}
	// Strip vBulletin ordinal suffixes ("21st November 2026, 22:02" -> "21 November 2026, 22:02")
	noOrd := reWave2bCommOrdinalDate.ReplaceAllString(s, "$1 ")
	noOrd = reWave2bHCTZAbbrev.ReplaceAllString(noOrd, "")
	noOrd = strings.TrimSpace(noOrd)
	for _, layout := range []string{
		"2 January 2006, 15:04",
		"2 January 2006, 3:04 PM",
		"2 Jan 2006, 15:04",
		"01-02-2006, 03:04 PM",
		"1-2-2006, 3:04 PM",
		"Mon Jan 2, 2006 3:04 pm",
		"Mon Jan 02, 2006 3:04 pm",
		"Mon Jan 2, 2006 3:04 PM",
		"Jan 2, 2006 3:04 pm",
		"Jan 2, 2006 3:04 PM",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
	} {
		if t, err := time.Parse(layout, noOrd); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func appendCommunityLink(links *[]string, seen map[string]bool, raw string, baseURL string) {
	if len(*links) >= 100 {
		return
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return
	}
	var baseU *url.URL
	if baseURL != "" {
		baseU, _ = url.Parse(baseURL)
	}
	resolved := resolveRelativeHTTPSURLDeclHTML(trimmed, baseU)
	if resolved != "" && !seen[resolved] {
		seen[resolved] = true
		*links = append(*links, resolved)
	}
}

func formatCommunityQuoteMD(author, bodyMD string) string {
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

func extractNodeMDWithQuotes(node *HTMLNode, baseURL string, htmlToMD func(frag, base string) (string, []string), skipTags, skipClasses map[string]bool, quoteSelector string) (string, []string) {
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
			if formattedQ := formatCommunityQuoteMD(qAuthor, qMD); formattedQ != "" {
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

func formatVanillaForumsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if obj, okObj := parsed.(map[string]any); okObj {
		if isWave2bJSONErrorObject(obj) {
			return nil, false
		}
		if st, okSt := jsonValueToFloat(obj["status"]); okSt && st >= 400 {
			return nil, false
		}
		if arr, okArr := obj["discussions"].([]any); okArr {
			return formatVanillaForumsDiscussionList(arr, origURL)
		}
		if dataArr, okData := obj["data"].([]any); okData {
			return formatVanillaForumsDiscussionList(dataArr, origURL)
		}
		return formatVanillaForumsSingleDiscussion(obj, origURL)
	}
	if arr, okArr := parsed.([]any); okArr {
		return formatVanillaForumsDiscussionList(arr, origURL)
	}
	return nil, false
}

func formatVanillaForumsSingleDiscussion(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	idStr := wave2aPlain(obj["discussionID"], 40)
	if idNum, okID := jsonValueToFloat(obj["discussionID"]); okID && idNum <= 0 {
		idStr = ""
	}
	title := SanitizeSchemaPlainField(jsonScalarToString(obj["name"]), 280)
	rawBody := jsonScalarToString(obj["body"])
	formatKind := strings.ToLower(strings.TrimSpace(jsonScalarToString(obj["format"])))

	if idStr == "" || (title == "" && strings.TrimSpace(rawBody) == "") {
		return nil, false
	}
	if title == "" {
		title = ExtractSlugTitleFromURL(origURL)
	}
	if title == "" {
		return nil, false
	}
	if isCommunityErrorTitle(title) || isHelpCenterNegativeTitleDeclHTML(title) {
		return nil, false
	}

	var author string
	if insUser, okIU := obj["insertUser"].(map[string]any); okIU {
		author = wave2aPlain(firstNonEmptyWave2a(jsonScalarToString(insUser["name"]), jsonScalarToString(insUser["label"])), 120)
	}
	if author == "" {
		author = wave2aPlain(obj["insertUserName"], 120)
	}
	published := normalizeCommunityDate(firstNonEmptyWave2a(jsonScalarToString(obj["dateInserted"]), jsonScalarToString(obj["dateUpdated"])))
	updated := normalizeCommunityDate(jsonScalarToString(obj["dateUpdated"]))
	discType := wave2aPlain(obj["type"], 64)
	catName := ""
	if catObj, okCat := obj["category"].(map[string]any); okCat {
		catName = wave2aPlain(catObj["name"], 120)
	}

	var bodyMD string
	var links []string
	if formatKind == "markdown" || formatKind == "text" {
		bodyMD = SanitizeSchemaPlainField(rawBody, 12000)
	} else {
		bodyMD, links = wave2aHTMLToMD(rawBody, origURL, nil)
	}
	bodyMD = strings.TrimSpace(bodyMD)
	if bodyMD == "" && title == "" {
		return nil, false
	}

	var mdParts []string
	mdParts = append(mdParts, "# "+escapeMarkdownBracketsOnlyGo(title))
	var bullets []string
	bullets = append(bullets, "- **Discussion ID**: "+idStr)
	if author != "" {
		bullets = append(bullets, "- **Author**: "+escapeMarkdownBracketsOnlyGo(author))
	}
	if published != "" {
		bullets = append(bullets, "- **Published**: "+published)
	}
	if updated != "" && updated != published {
		bullets = append(bullets, "- **Updated**: "+updated)
	}
	if catName != "" {
		bullets = append(bullets, "- **Category**: "+escapeMarkdownBracketsOnlyGo(catName))
	}
	if discType != "" {
		bullets = append(bullets, "- **Type**: "+discType)
	}
	if cnt, okCnt := jsonValueToFloat(obj["countComments"]); okCnt && cnt >= 0 {
		bullets = append(bullets, "- **Comments**: "+strconv.Itoa(int(cnt)))
	}
	if views, okV := jsonValueToFloat(obj["countViews"]); okV && views >= 0 {
		bullets = append(bullets, "- **Views**: "+strconv.Itoa(int(views)))
	}
	if len(bullets) > 0 {
		mdParts = append(mdParts, strings.Join(bullets, "\n"))
	}
	if bodyMD != "" {
		mdParts = append(mdParts, bodyMD)
	}

	rec := map[string]any{
		"id":    idStr,
		"title": title,
	}
	if author != "" {
		rec["author"] = author
	}
	if published != "" {
		rec["publishedAt"] = published
	}
	if cnt, okCnt := jsonValueToFloat(obj["countComments"]); okCnt && cnt >= 0 {
		rec["commentsCount"] = int(cnt)
	}
	canon := firstNonEmptyWave2a(jsonScalarToString(obj["canonicalUrl"]), jsonScalarToString(obj["url"]))
	if safeURL := resolveRelativeHTTPSURLDeclHTML(canon, nil); safeURL != "" {
		rec["url"] = safeURL
		seen := make(map[string]bool, len(links)+1)
		for _, lk := range links {
			seen[lk] = true
		}
		if !seen[safeURL] && len(links) < 100 {
			links = append(links, safeURL)
		}
	}
	if bodyMD != "" {
		rec["excerpt"] = SanitizeSchemaPlainField(bodyMD, 300)
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Author:        author,
		PublishedTime: published,
		Markdown:      strings.Join(mdParts, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func formatVanillaForumsDiscussionList(items []any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if len(items) == 0 {
		return nil, false
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)
	total := 0
	for _, raw := range items {
		m, okM := raw.(map[string]any)
		if !okM || isWave2bJSONErrorObject(m) {
			continue
		}
		idStr := wave2aPlain(m["discussionID"], 40)
		name := SanitizeSchemaPlainField(jsonScalarToString(m["name"]), 240)
		if idStr == "" || name == "" {
			continue
		}
		total++
		if len(recs) >= wave2bCommunityMaxRecords {
			continue
		}
		var author string
		if iu, okIU := m["insertUser"].(map[string]any); okIU {
			author = wave2aPlain(iu["name"], 100)
		}
		published := normalizeCommunityDate(firstNonEmptyWave2a(jsonScalarToString(m["dateInserted"]), jsonScalarToString(m["dateUpdated"])))
		commentsStr := "-"
		commentsInt := -1
		if cnt, okCnt := jsonValueToFloat(m["countComments"]); okCnt && cnt >= 0 {
			commentsInt = int(cnt)
			commentsStr = strconv.Itoa(commentsInt)
		}
		rec := map[string]any{
			"id":    idStr,
			"title": name,
		}
		if author != "" {
			rec["author"] = author
		}
		if published != "" {
			rec["publishedAt"] = published
		}
		if commentsInt >= 0 {
			rec["commentsCount"] = commentsInt
		}
		canon := firstNonEmptyWave2a(jsonScalarToString(m["canonicalUrl"]), jsonScalarToString(m["url"]))
		cellTitle := escapeMarkdownBracketsOnlyGo(name)
		if safeURL := resolveRelativeHTTPSURLDeclHTML(canon, nil); safeURL != "" {
			rec["url"] = safeURL
			appendCommunityLink(&links, seenLinks, safeURL, origURL)
			cellTitle = "[" + cellTitle + "](" + safeURL + ")"
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			cellTitle,
			firstNonEmptyWave2a(escapeMarkdownBracketsOnlyGo(author), "-"),
			commentsStr,
			firstNonEmptyWave2a(published, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := ExtractSlugTitleFromURL(origURL)
	if title == "" {
		title = "Vanilla Forums Discussions"
	} else {
		title = title + " — Discussions"
	}
	md := "# " + escapeMarkdownBracketsOnlyGo(title) + "\n\n" + formatMarkdownTable([]string{"Discussion", "Author", "Replies", "Published"}, rows)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  md,
		Links:     links,
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(total > len(recs)),
	}
	if total > len(recs) {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func runVanillaForumsHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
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
	doc := ParseHTMLDoc(cleaned, wave2bCommunityMaxHTMLBytes)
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
		bodyMD, lk := extractNodeMDWithQuotes(bodyEl, ctx.baseURL, ctx.htmlToMD, skipTags, skipClasses, "blockquote")
		if strings.TrimSpace(bodyMD) == "" {
			return
		}
		pid := ""
		if idAttr, okID := el.Attr("id"); okID {
			if m := reWave2bCommVanillaID.FindStringSubmatch(strings.TrimSpace(idAttr)); len(m) == 2 {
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
	if title == "" || isCommunityErrorTitle(title) || isHelpCenterNegativeTitleDeclHTML(title) {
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

func runClassicForumPackHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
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
		return runInvisionForumHTML(ctx, extractorID)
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
		return runVBulletinForumHTML(ctx, extractorID)
	}

	// 3. phpBB
	if (strings.Contains(probe, "postbody") || strings.Contains(probe, "postprofile")) &&
		(strings.Contains(probe, "topic-title") || strings.Contains(probe, "viewtopic") || strings.Contains(probe, "post_content") || strings.Contains(probe, "phpbb")) {
		if ctx.getCommunityNeg() {
			return nil
		}
		return runPHPBBForumHTML(ctx, extractorID)
	}

	return nil
}

func runInvisionForumHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2bCommunityMaxHTMLBytes)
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
	if title == "" || isCommunityErrorTitle(title) || isHelpCenterNegativeTitleDeclHTML(title) {
		return nil
	}

	return buildClassicForumResult(ctx, extractorID, "invision", title, postEls, func(el *HTMLNode) (string, string, string, string, []string) {
		bodyEl := el.First(`[data-role="commentContent"]`)
		if bodyEl == nil {
			bodyEl = el.First(".ipsType_richText")
		}
		if bodyEl == nil {
			return "", "", "", "", nil
		}
		bodyMD, links := extractNodeMDWithQuotes(bodyEl, ctx.baseURL, ctx.htmlToMD, skipTags, skipClasses, "blockquote.ipsQuote, blockquote")
		pid := ""
		if idAttr, ok := el.Attr("id"); ok {
			if m := reWave2bCommIPSComment.FindStringSubmatch(strings.TrimSpace(idAttr)); len(m) == 2 {
				pid = m[1]
			}
		}
		author := SanitizeSchemaPlainField(firstNonEmptyWave2a(el.Text(".cAuthorPane_author a"), el.Text(".cAuthorPane_author"), el.Text(`[itemprop="author"]`)), 120)
		rawDate := firstNonEmptyWave2a(el.AttrOf("time", "datetime"), el.Text("time"))
		return pid, author, normalizeCommunityDate(rawDate), bodyMD, links
	})
}

func runVBulletinForumHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2bCommunityMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	// Reject HTTP 200 vBulletin Message soft-404s
	fullTextLow := strings.ToLower(SanitizeSchemaPlainField(doc.Text("body"), 2000))
	if reWave2bCommErrorBody.MatchString(fullTextLow) && doc.First(`[id^="post_message_"]`) == nil && doc.First(".js-post__content-text") == nil {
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
	if title == "" || isCommunityErrorTitle(title) || isHelpCenterNegativeTitleDeclHTML(title) {
		return nil
	}

	return buildClassicForumResult(ctx, extractorID, "vbulletin", title, postEls, func(el *HTMLNode) (string, string, string, string, []string) {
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
		bodyMD, links := extractNodeMDWithQuotes(bodyEl, ctx.baseURL, ctx.htmlToMD, skipTags, skipClasses, quoteSel)
		// Handle classic vB3/4 table quote (`td.alt2` inside quote wrapper) if no blockquote was matched
		if !isVB5 && !strings.Contains(bodyMD, "\n> ") && !strings.HasPrefix(bodyMD, "> ") {
			for _, qt := range bodyEl.Select("td.alt2", 4) {
				qText := strings.TrimSpace(qt.Text())
				if qText != "" && (strings.Contains(qText, "Originally Posted by") || len(qText) < 1000) {
					qHTML := serializeHTMLNodeExcluding(qt, skipTags, nil)
					qMD, _ := wave2aHTMLToMD(qHTML, ctx.baseURL, ctx.htmlToMD)
					if fq := formatCommunityQuoteMD("", qMD); fq != "" {
						bodyMD = fq + "\n\n" + bodyMD
					}
					break
				}
			}
		}
		pid := ""
		if idAttr, ok := el.Attr("id"); ok {
			if m := reWave2bCommVBPostID.FindStringSubmatch(strings.TrimSpace(idAttr)); len(m) == 2 {
				pid = m[1]
			}
		}
		if pid == "" {
			if idAttr, ok := bodyEl.Attr("id"); ok {
				if m := reWave2bCommVBPostID.FindStringSubmatch(strings.TrimSpace(idAttr)); len(m) == 2 {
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

func runPHPBBForumHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2bCommunityMaxHTMLBytes)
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
	if title == "" || isCommunityErrorTitle(title) || isHelpCenterNegativeTitleDeclHTML(title) {
		return nil
	}

	return buildClassicForumResult(ctx, extractorID, "phpbb", title, postEls, func(el *HTMLNode) (string, string, string, string, []string) {
		bodyEl := el.First(".postbody .content")
		if bodyEl == nil {
			bodyEl = el.First(".content")
		}
		if bodyEl == nil {
			return "", "", "", "", nil
		}
		bodyMD, links := extractNodeMDWithQuotes(bodyEl, ctx.baseURL, ctx.htmlToMD, skipTags, skipClasses, "blockquote")
		pid := ""
		if idAttr, ok := el.Attr("id"); ok {
			if m := reWave2bCommPHPBBPostID.FindStringSubmatch(strings.TrimSpace(idAttr)); len(m) == 2 {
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

func buildClassicForumResult(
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

func runModernCommunityPackHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	probe := ctx.rawHTML
	if len(probe) > 150_000 {
		probe = probe[:150_000]
	}

	// 1. Higher Logic (reject HTTP 200 Forum | Information / Error Code soft-404s)
	if strings.Contains(probe, "DiscussionContentContainer") ||
		strings.Contains(probe, "messageContentColumn") ||
		strings.Contains(probe, "HigherLogic") ||
		strings.Contains(probe, "messagetitle-container") {
		if reWave2bCommHLErrorCode.MatchString(probe) && !strings.Contains(probe, "DiscussionContentContainer") {
			return nil
		}
		if ctx.getCommunityNeg() {
			return nil
		}
		return runHigherLogicHTML(ctx, extractorID)
	}

	// 2. Bettermode (rendered SSR DOM ONLY — NEVER parse/emit window['__BM_DATA__'] JWTs!)
	if strings.Contains(probe, "window.BM") ||
		strings.Contains(probe, "__BM_DATA__") ||
		strings.Contains(probe, "tribe-s3-production") ||
		strings.Contains(probe, "bettermode") {
		if ctx.getCommunityNeg() {
			return nil
		}
		return runBettermodeHTML(ctx, extractorID)
	}

	// 3. Circle.so
	if strings.Contains(probe, "CIRCLE_APP_VERSION") ||
		strings.Contains(probe, "assets-v2.circle.so") ||
		strings.Contains(probe, "circle.so") && (strings.Contains(probe, "post__body") || strings.Contains(probe, "tpr-content") || strings.Contains(probe, "post-show__content") || strings.Contains(probe, "article.post-card")) ||
		strings.Contains(probe, "post__body") || strings.Contains(probe, "tpr-content") {
		if ctx.getCommunityNeg() {
			return nil
		}
		return runCircleHTML(ctx, extractorID)
	}

	return nil
}

func runHigherLogicHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(ctx.rawHTML, wave2bCommunityMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	if reWave2bCommHLErrorCode.MatchString(doc.Text("body")) && doc.First("#DiscussionContentContainer") == nil {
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
		if len(opTxt) < 400 && (reWave2bCommErrorBody.MatchString(opTxt) || reWave2bCommHLErrorCode.MatchString(opTxt)) {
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
	if title == "" || isCommunityErrorTitle(title) || isHelpCenterNegativeTitleDeclHTML(title) {
		return nil
	}

	skipTags := map[string]bool{"script": true, "style": true, "noscript": true, "template": true, "svg": true}
	skipClasses := map[string]bool{"ByLine": true, "ActionButtons": true, "ReplyButtons": true, "LikeButton": true}

	return buildClassicForumResult(ctx, extractorID, "higher-logic", title, postEls, func(el *HTMLNode) (string, string, string, string, []string) {
		bodyEl := el.First(".messageContentColumn")
		if bodyEl == nil {
			bodyEl = el
		}
		if isHelpCenterErrorBodyNode(bodyEl, false) {
			return "", "", "", "", nil
		}
		if bodyTxt := strings.TrimSpace(bodyEl.Text()); len(bodyTxt) < 400 && reWave2bCommErrorBody.MatchString(bodyTxt) {
			return "", "", "", "", nil
		}
		bodyMD, links := extractNodeMDWithQuotes(bodyEl, ctx.baseURL, ctx.htmlToMD, skipTags, skipClasses, "blockquote")
		author := SanitizeSchemaPlainField(firstNonEmptyWave2a(
			el.Text(`a[id*="NameLink"]`),
			el.Text(`a[biobubblekey]`),
			el.Text(".ByLine a"),
		), 120)
		rawDate := firstNonEmptyWave2a(el.AttrOf("time", "datetime"), el.Text("time"))
		return "", author, normalizeCommunityDate(rawDate), bodyMD, links
	})
}

func runBettermodeHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	// Security: strip all scripts/styles/noscript before parsing so __BM_DATA__ JWTs are never touched.
	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2bCommunityMaxHTMLBytes)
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
	if title == "" || isCommunityErrorTitle(title) || isHelpCenterNegativeTitleDeclHTML(title) {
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
	return buildClassicForumResult(ctx, extractorID, "bettermode", title, proseEls, func(el *HTMLNode) (string, string, string, string, []string) {
		idx++
		if isHelpCenterErrorBodyNode(el, false) {
			return "", "", "", "", nil
		}
		bodyMD, links := extractNodeMDWithQuotes(el, ctx.baseURL, ctx.htmlToMD, skipTags, nil, "blockquote")
		if idx == 1 {
			return "", opAuthor, opDate, bodyMD, links
		}
		return "", "", "", bodyMD, links
	})
}

func runCircleHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2bCommunityMaxHTMLBytes)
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
	if title == "" || isCommunityErrorTitle(title) || isHelpCenterNegativeTitleDeclHTML(title) {
		return nil
	}

	opAuthor := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text(".post-author__name"),
		doc.Text(".author-name"),
		doc.Text(".user-name"),
	), 120)
	opDate := normalizeCommunityDate(firstNonEmptyWave2a(doc.AttrOf("time", "datetime"), doc.Text("time")))

	skipTags := map[string]bool{"script": true, "style": true, "noscript": true, "template": true, "svg": true}
	return buildClassicForumResult(ctx, extractorID, "circle", title, postEls, func(el *HTMLNode) (string, string, string, string, []string) {
		bodyEl := el.First(".post__body, .tpr-content, .trix-content, .post-show__content")
		if bodyEl == nil {
			bodyEl = el
		}
		if isHelpCenterErrorBodyNode(bodyEl, false) {
			return "", "", "", "", nil
		}
		if bodyTxt := strings.TrimSpace(bodyEl.Text()); len(bodyTxt) < 400 && reWave2bCommErrorBody.MatchString(bodyTxt) {
			return "", "", "", "", nil
		}
		bodyMD, links := extractNodeMDWithQuotes(bodyEl, ctx.baseURL, ctx.htmlToMD, skipTags, nil, "blockquote")
		a := SanitizeSchemaPlainField(firstNonEmptyWave2a(el.Text(".post-author__name"), el.Text(".author-name"), opAuthor), 120)
		d := normalizeCommunityDate(firstNonEmptyWave2a(el.AttrOf("time", "datetime"), el.Text("time")))
		if d == "" {
			d = opDate
		}
		return "", a, d, bodyMD, links
	})
}

func formatMarkdownTable(headers []string, rows [][]string) string {
	if len(headers) == 0 || len(rows) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("| ")
	for i, h := range headers {
		if i > 0 {
			sb.WriteString(" | ")
		}
		sb.WriteString(strings.ReplaceAll(h, "|", "\\|"))
	}
	sb.WriteString(" |\n|")
	for range headers {
		sb.WriteString(" --- |")
	}
	for _, r := range rows {
		sb.WriteString("\n| ")
		for i := range headers {
			if i > 0 {
				sb.WriteString(" | ")
			}
			cell := "-"
			if i < len(r) && strings.TrimSpace(r[i]) != "" {
				cell = strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(r[i]), "\n", " "), "|", "\\|")
			}
			sb.WriteString(cell)
		}
		sb.WriteString(" |")
	}
	return sb.String()
}

// Keep unused-warning clean if sort is needed in helpers.
var _ = sort.Slice
