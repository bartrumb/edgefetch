package extract

import (
	"strings"
	"time"
)

const (
	wave2bHelpCenterMaxRecords   = 25
	wave2bHelpCenterMaxHTMLBytes = 512 * 1024
	wave2bHelpCenterMaxBlocks    = 500
	wave2bHelpCenterMaxDepth     = 12
)

var (
	reWave2bHCExactErrorHeading = newLazyRegexp(`(?i)^(?:404(?:\s*[-|:\x{2013}\x{2014}]\s*(?:(?:page|article)\s+)?not\s+found|\s*(?:(?:page|article)\s+)?not\s+found|\s*error)?|403(?:\s*[-|:\x{2013}\x{2014}]\s*forbidden|\s+forbidden)?|forbidden|(?:page|article)\s+not\s+found|not\s+found|access\s+denied|error\s*40[34]|4o.?4!?)[.!?]?$`)

	wave2bHelpCenterNegShellOpts = waveNegativeShellOpts{
		URL: waveNegativeURLOpts{
			ExtraURLSubstrings: []string{
				"/not-authorized", "/users/sign_in", "/s/login", "/login/normal/",
				"/support/login-verification", "nav_to.do", "login.do", "ec=302",
			},
			ExtraPathSuffixes: []string{"/login"},
		},
		Title: waveNegativeTitleOpts{
			HelpCenterStrictTitle: true,
		},
		GatePermissionOnDOM:  true,
		ExtraRichBodyMarkers: []string{"d360-article"},
		SPAShellMaxBytes:     4096,
	}
	reWave2bHCDatePrefix = newLazyRegexp(`(?i)^(?:modified\s+on|last\s+modified\s+on|updated\s+on|published\s+on|last\s+updated)\s*:\s*`)
	reWave2bHCTZAbbrev   = newLazyRegexp(`\s+(?:EST|EDT|CST|CDT|MST|MDT|PST|PDT|UTC|GMT)$`)
	reWave2bHCAtTime     = newLazyRegexp(`(?i)\s+at\s+`)
)

func formatWave2bHelpCenterJSONMode(mode string, parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	switch mode {
	case "notion_public_site":
		return formatNotionPublicSiteJSON(parsed, params, origURL)
	default:
		return nil, false
	}
}

func runWave2bHelpCenterHTMLMode(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || ctx.rawHTML == "" {
		return nil
	}
	var res *DeclarativePostFetchResult
	switch mode {
	case "notion_public_site_html":
		res = runNotionPublicSiteHTML(ctx, extractorID)
	default:
		return nil
	}
	if res != nil && (isHelpCenterExactErrorHeading(res.Title) || waveCommonIsNegativeTitle(res.Title, &wave2bHelpCenterNegShellOpts.Title)) {
		return nil
	}
	return res
}

func isHelpCenterExactErrorHeading(s string) bool {
	clean := strings.TrimSpace(SanitizeSchemaPlainField(s, 280))
	if clean == "" {
		return false
	}
	return reWave2bHCExactErrorHeading.MatchString(clean)
}

func isHelpCenterTitleNodeInSVG(node *HTMLNode) bool {
	if node == nil || node.node == nil {
		return false
	}
	for cur := node.node.parent; cur != nil; cur = cur.parent {
		if cur.kind == nodeElementDOM && cur.name == "svg" {
			return true
		}
	}
	return false
}

func extractHelpCenterDocTitle(doc *HTMLDoc) string {
	if doc == nil {
		return ""
	}
	for _, t := range doc.Select("head > title", 5) {
		if !isHelpCenterTitleNodeInSVG(t) {
			if clean := SanitizeSchemaPlainField(t.Text(), 280); clean != "" {
				return clean
			}
		}
	}
	for _, t := range doc.Select("title", 8) {
		if !isHelpCenterTitleNodeInSVG(t) {
			if clean := SanitizeSchemaPlainField(t.Text(), 280); clean != "" {
				return clean
			}
		}
	}
	return ""
}

func hasHelpCenterErrorHeadingInDoc(doc *HTMLDoc) bool {
	if doc == nil {
		return false
	}
	for _, t := range doc.Select("title", 8) {
		if isHelpCenterTitleNodeInSVG(t) {
			continue
		}
		pageTitle := SanitizeSchemaPlainField(t.Text(), 280)
		if waveCommonIsNegativeTitle(pageTitle, &wave2bHelpCenterNegShellOpts.Title) || isHelpCenterExactErrorHeading(pageTitle) {
			return true
		}
	}
	hasNonEmptyH1 := false
	for _, h := range doc.Select("h1", 5) {
		txt := SanitizeSchemaPlainField(h.Text(), 280)
		if txt != "" {
			hasNonEmptyH1 = true
		}
		if isHelpCenterExactErrorHeading(txt) {
			return true
		}
	}
	if !hasNonEmptyH1 {
		for _, h := range doc.Select("h2", 5) {
			if isHelpCenterExactErrorHeading(h.Text()) {
				return true
			}
		}
	}
	return false
}

func stripHelpCenterCourtesyPrefix(low string) string {
	for i := 0; i < 3; i++ {
		trimmed := strings.TrimSpace(low)
		stripped := ""
		for _, p := range []string{
			"we're sorry",
			"we are sorry",
			"sorry",
			"oops",
			"error",
			"notice",
			"warning",
		} {
			if strings.HasPrefix(trimmed, p) {
				rest := trimmed[len(p):]
				if rest == "" || rest[0] == ',' || rest[0] == '!' || rest[0] == ':' || rest[0] == '.' || rest[0] == '-' || rest[0] == ' ' || rest[0] == '\t' {
					stripped = strings.TrimLeft(rest, " \t\r\n,:!.-")
					break
				}
			}
		}
		if stripped == "" || stripped == trimmed {
			return trimmed
		}
		low = stripped
	}
	return strings.TrimSpace(low)
}

func isUnquotedPermissionDeniedPhrase(low string) bool {
	for _, phrase := range []string{
		"you don't have permission to access this page",
		"you do not have permission to access this page",
		"you don't have permission to access this article",
		"you do not have permission to access this article",
		"you don't have permission to access this",
		"you do not have permission to access this",
		"you don't have permission to view this page",
		"you do not have permission to view this page",
	} {
		idx := strings.Index(low, phrase)
		if idx < 0 {
			continue
		}
		if idx > 0 && (low[idx-1] == '"' || low[idx-1] == '\'' || low[idx-1] == '`') {
			continue
		}
		if phrase == "you don't have permission to access this" || phrase == "you do not have permission to access this" {
			after := low[idx+len(phrase):]
			if strings.HasPrefix(after, " bucket") || (strings.HasPrefix(after, " resource") && idx > 40) {
				continue
			}
		}
		return true
	}
	return false
}

func hasHelpCenterErrorColonContinuation(rest string) bool {
	if rest == "" {
		return true
	}
	if rest[0] != ':' {
		return true
	}
	after := strings.TrimSpace(rest[1:])
	if after == "" {
		return true
	}
	return startsWithHelpCenterErrorText(after) ||
		isUnquotedPermissionDeniedPhrase(after) ||
		strings.Contains(after, "not authorized") ||
		strings.Contains(after, "not permitted") ||
		strings.Contains(after, "restricted")
}

func startsWithHelpCenterErrorText(txt string) bool {
	norm := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(txt)), "\u2019", "'")
	low := stripHelpCenterCourtesyPrefix(norm)
	if low == "" {
		return true
	}
	if isHelpCenterExactErrorHeading(low) {
		return true
	}
	for _, prefix := range []string{
		"page not found",
		"article not found",
		"discussion not found",
		"not found",
		"access denied",
		"403 forbidden",
		"forbidden",
		"you don't have permission",
		"you do not have permission",
		"not permitted",
		"error 404",
		"error 403",
		"404 not found",
		"404 page not found",
		"404 article not found",
		"404 -",
		"404 |",
		"403 -",
		"403 |",
		"404 error",
		"403 error",
		"the page you are looking for",
		"the page you were looking for",
		"the article you requested",
		"the discussion you requested",
		"the topic you requested",
		"the post you requested",
		"this article is no longer available",
		"this page doesn't exist",
		"this page does not exist",
		"this page could not be found",
		"this article could not be found",
		"this page can't be found",
		"this article can't be found",
		"we could not find",
		"we couldn't find",
	} {
		if strings.HasPrefix(low, prefix) {
			rest := low[len(prefix):]
			if rest == "" {
				return true
			}
			// Do not treat plural prose ("404 errors happen...") or colon-subtitled guides ("404 Error: How to Debug...") as error shells.
			if (prefix == "404 error" || prefix == "403 error") && (rest[0] == 's' || rest[0] == 'S') {
				continue
			}
			if rest[0] == ':' {
				return hasHelpCenterErrorColonContinuation(rest)
			}
			if rest[0] == ' ' || rest[0] == '\t' || rest[0] == '.' || rest[0] == '!' || rest[0] == '-' || rest[0] == '|' || rest[0] == ',' || rest[0] == '\n' {
				return true
			}
		}
	}
	return false
}

func isHelpCenterErrorBodyNode(node *HTMLNode, isBareFallback bool) bool {
	if node == nil {
		return true
	}
	txt := strings.TrimSpace(node.Text())
	if txt == "" {
		return true
	}
	if startsWithHelpCenterErrorText(txt) {
		return true
	}
	low := strings.ToLower(txt)
	if len(low) < 350 && isUnquotedPermissionDeniedPhrase(low) {
		return true
	}
	if isBareFallback && len(low) < 350 {
		if strings.Contains(low, "page you are looking for") ||
			strings.Contains(low, "page you were looking for") ||
			strings.Contains(low, "article you requested") ||
			strings.Contains(low, "discussion you requested") ||
			strings.Contains(low, "topic you requested") ||
			strings.Contains(low, "post you requested") ||
			strings.Contains(low, "discussion not found") ||
			strings.Contains(low, "this page could not be found") ||
			strings.Contains(low, "this article could not be found") ||
			strings.Contains(low, "page could not be found") ||
			strings.Contains(low, "article could not be found") ||
			strings.Contains(low, "could not be found.") ||
			strings.Contains(low, "page doesn't exist") ||
			strings.Contains(low, "page does not exist") ||
			strings.Contains(low, "article is no longer available") {
			return true
		}
	}
	return false
}

func hasNonErrorHelpCenterBodyDOM(rawHTML string) bool {
	doc := ParseHTMLDoc(rawHTML, wave2bHelpCenterMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return false
	}
	for _, sel := range []string{
		".article-content-wrapper",
		".fw-content--single-article",
		"#fullArticle",
		"article.editor360-preview-content",
		"d360-article#articleContent",
		".helpjuice-article-body-content",
		".helpjuice-editor-content",
		".hg-article-body",
		".kb-article-content",
		"#kb_article",
		".kb_article",
		".forceCommunityRichText",
		".uiOutputRichText",
		"lightning-formatted-rich-text",
		".selfServiceArticleLayout .article-content",
		".ak-renderer-document",
		".wiki-content",
		".notion-page-content",
		".notion-frame",
		`[class*="DocsArticle_"]`,
		"#docs-main article",
	} {
		if cand := doc.First(sel); cand != nil {
			if !isHelpCenterErrorBodyNode(cand, false) {
				return true
			}
		}
	}
	for _, ld := range extractHelpCenterJSONLDArticles(rawHTML, "TechArticle") {
		body := strings.TrimSpace(jsonScalarToString(ld["articleBody"]))
		if body != "" && !startsWithHelpCenterErrorText(body) {
			return true
		}
	}
	if nextJSON := extractNextDataJSONDeclHTML(rawHTML); nextJSON != "" {
		if parsed, ok := decodeJSONWithNumbers([]byte(nextJSON)); ok {
			if rootObj, okObj := parsed.(map[string]any); okObj {
				if ac, okAC := getByDotPath(rootObj, "props.pageProps.articleContent").(map[string]any); okAC && ac != nil {
					if blocks, okB := ac["blocks"].([]any); okB && len(blocks) > 0 {
						return true
					}
					if strings.TrimSpace(jsonScalarToString(ac["markdown"])) != "" {
						return true
					}
				}
			}
		}
	}
	return false
}

func serializeHTMLNodeExcluding(n *HTMLNode, skipTags map[string]bool, skipClasses map[string]bool) string {
	if n == nil || n.node == nil || n.budget == nil || len(n.node.children) == 0 {
		return ""
	}
	var cloneFiltered func(nodes []*domNodeDOM) []*domNodeDOM
	cloneFiltered = func(nodes []*domNodeDOM) []*domNodeDOM {
		out := make([]*domNodeDOM, 0, len(nodes))
		for _, ch := range nodes {
			if ch == nil {
				continue
			}
			if ch.kind == nodeElementDOM {
				if skipTags != nil && skipTags[ch.name] {
					continue
				}
				if ch.attribs != nil {
					if _, hasHidden := ch.attribs["hidden"]; hasHidden {
						continue
					}
					if cls, ok := ch.attribs["class"]; ok && skipClasses != nil {
						skip := false
						for _, tok := range strings.Fields(cls) {
							if tok == "hidden" || skipClasses[tok] {
								skip = true
								break
							}
						}
						if skip {
							continue
						}
					}
				}
				copied := *ch
				copied.children = cloneFiltered(ch.children)
				out = append(out, &copied)
				continue
			}
			out = append(out, ch)
		}
		return out
	}
	filtered := cloneFiltered(n.node.children)
	if !chargeSerializeBudgetDOM(filtered, n.budget) {
		return ""
	}
	return serializeNodesDOM(filtered)
}

func normalizeHelpCenterDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 96)
	if s == "" {
		return ""
	}
	s = strings.TrimSpace(reWave2bHCDatePrefix.ReplaceAllString(s, ""))
	if iso := normalizeISODateWave2a(s); iso != "" {
		return iso
	}
	norm := reWave2bHCAtTime.ReplaceAllString(s, " ")
	norm = reWave2bHCTZAbbrev.ReplaceAllString(norm, "")
	norm = strings.TrimSpace(norm)
	for _, layout := range []string{
		"Mon, 2 Jan, 2006 3:04 PM",
		"Mon, 2 Jan, 2006 3:04 pm",
		"Mon, 2 Jan 2006 3:04 PM",
		"2 Jan, 2006 3:04 PM",
		"Jan 2, 2006",
		"January 2, 2006",
		"01/02/2006 3:04 pm",
		"1/2/2006 3:04 pm",
		"01/02/2006 3:04 PM",
		"1/2/2006 3:04 PM",
		"01/02/2006",
		"1/2/2006",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, norm); err == nil {
			if strings.Contains(layout, "3:04") {
				return t.UTC().Format(time.RFC3339)
			}
			return t.Format("2006-01-02")
		}
	}
	return ""
}

func extractHelpCenterJSONLDArticles(rawHTML string, wantedTypes ...string) []map[string]any {
	scripts := extractLinearScriptByPredDeclHTML(rawHTML, func(attrStr string) bool {
		return strings.Contains(asciiLowerExtractString(attrStr), "application/ld+json")
	}, wave2bHelpCenterMaxHTMLBytes)
	var matches []map[string]any
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if depth > 6 || len(matches) >= 8 || v == nil {
			return
		}
		switch tv := v.(type) {
		case []any:
			for _, it := range tv {
				walk(it, depth+1)
			}
		case map[string]any:
			for _, wt := range wantedTypes {
				if jsonLDHasType(tv, wt) {
					matches = append(matches, tv)
					break
				}
			}
			if g, ok := tv["@graph"]; ok {
				walk(g, depth+1)
			}
		}
	}
	for _, sc := range scripts {
		if parsed, ok := decodeJSONWithNumbers([]byte(sc)); ok {
			walk(parsed, 0)
		}
	}
	return matches
}

func extractHelpCenterTitleFallback(primary, ogTitle, ogSiteName, pageTitle, baseURL string) string {
	return SanitizeSchemaPlainField(firstNonEmptyWave2a(
		primary,
		ogTitle,
		ogSiteName,
		pageTitle,
		ExtractSlugTitleFromURL(baseURL),
	), 280)
}

func sanitizeWave2bCodeBlockText(raw string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = 16000
	}
	clean := StripInvisibleSchemaChars(raw)
	clean = strings.ReplaceAll(clean, "\r\n", "\n")
	clean = strings.ReplaceAll(clean, "\r", "\n")
	clean = strings.Trim(clean, "\n")
	if strings.TrimSpace(clean) == "" {
		return ""
	}
	clean = strings.ReplaceAll(clean, "```", "'''")
	return sliceRunesMax(clean, maxRunes)
}

// #50 notion-public-site (POST /api/v3/loadCachedPageChunk JSON + fail-closed HTML)
func unwrapNotionBlockValue(raw any) map[string]any {
	obj, ok := raw.(map[string]any)
	if !ok || obj == nil {
		return nil
	}
	if v1, ok1 := obj["value"].(map[string]any); ok1 && v1 != nil {
		if v2, ok2 := v1["value"].(map[string]any); ok2 && v2 != nil {
			return v2
		}
		if _, hasType := v1["type"]; hasType {
			return v1
		}
	}
	if _, hasType := obj["type"]; hasType {
		return obj
	}
	return nil
}

func renderNotionRichText(raw any, origURL string, collectLink func(string)) string {
	arr, ok := raw.([]any)
	if !ok || len(arr) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, segRaw := range arr {
		seg, okSeg := segRaw.([]any)
		if !okSeg || len(seg) == 0 {
			continue
		}
		txt := jsonScalarToString(seg[0])
		if txt == "" {
			continue
		}
		var href string
		var bold, italic, code, strike bool
		if len(seg) >= 2 {
			if annArr, okAnn := seg[1].([]any); okAnn {
				for _, annRaw := range annArr {
					ann, okA := annRaw.([]any)
					if !okA || len(ann) == 0 {
						continue
					}
					tag := jsonScalarToString(ann[0])
					switch tag {
					case "b":
						bold = true
					case "i":
						italic = true
					case "c":
						code = true
					case "s":
						strike = true
					case "a":
						if len(ann) >= 2 {
							if safe := SanitizeSchemaHTTPSURL(ann[1], origURL); safe != "" {
								href = safe
							}
						}
					}
				}
			}
		}
		if code {
			clean := sanitizeDeclInlineCodeVal(txt)
			sb.WriteByte('`')
			sb.WriteString(clean)
			sb.WriteByte('`')
			continue
		}
		clean := escapeDeclMarkdownBrackets(txt)
		if bold {
			clean = "**" + clean + "**"
		}
		if italic {
			clean = "*" + clean + "*"
		}
		if strike {
			clean = "~~" + clean + "~~"
		}
		if href != "" {
			if collectLink != nil {
				collectLink(href)
			}
			sb.WriteByte('[')
			sb.WriteString(clean)
			sb.WriteString("](")
			sb.WriteString(href)
			sb.WriteByte(')')
		} else {
			sb.WriteString(clean)
		}
	}
	return strings.TrimSpace(neutralizeAllUnsafeMarkdownLinksLinearGo(sb.String()))
}

func renderNotionBlockTree(
	blockID string,
	blocks map[string]map[string]any,
	visited map[string]bool,
	origURL string,
	depth int,
	blockCount *int,
	mdParts *[]string,
	links *[]string,
	linkSeen map[string]bool,
	recs *[]map[string]any,
	totalRecs *int,
	truncated *bool,
) {
	if blockID == "" || visited[blockID] || depth > wave2bHelpCenterMaxDepth || *blockCount >= wave2bHelpCenterMaxBlocks {
		return
	}
	blk := blocks[blockID]
	if blk == nil {
		return
	}
	if alive, okAlive := blk["alive"].(bool); okAlive && !alive {
		return
	}
	visited[blockID] = true
	*blockCount++

	collectLink := func(u string) {
		if u != "" && !linkSeen[u] {
			linkSeen[u] = true
			*links = append(*links, u)
		}
	}
	pushRecord := func(rec map[string]any) {
		*totalRecs++
		if len(*recs) >= wave2bHelpCenterMaxRecords {
			*truncated = true
			return
		}
		*recs = append(*recs, rec)
	}

	bType := strings.ToLower(strings.TrimSpace(jsonScalarToString(blk["type"])))
	props, _ := blk["properties"].(map[string]any)
	titleText := ""
	if props != nil {
		titleText = renderNotionRichText(props["title"], origURL, collectLink)
	}

	switch bType {
	case "page":
		if depth > 0 && titleText != "" {
			*mdParts = append(*mdParts, "- **Page**: "+titleText)
			pushRecord(map[string]any{"type": "page", "id": blockID, "title": SanitizeSchemaPlainField(titleText, 160)})
			return
		}
	case "header":
		if titleText != "" {
			*mdParts = append(*mdParts, "## "+titleText)
			pushRecord(map[string]any{"type": "heading", "id": blockID, "title": SanitizeSchemaPlainField(titleText, 160)})
		}
	case "sub_header":
		if titleText != "" {
			*mdParts = append(*mdParts, "### "+titleText)
		}
	case "sub_sub_header":
		if titleText != "" {
			*mdParts = append(*mdParts, "#### "+titleText)
		}
	case "text":
		if titleText != "" {
			*mdParts = append(*mdParts, titleText)
		}
	case "bulleted_list":
		if titleText != "" {
			*mdParts = append(*mdParts, "- "+titleText)
		}
	case "numbered_list":
		if titleText != "" {
			*mdParts = append(*mdParts, "1. "+titleText)
		}
	case "to_do":
		if titleText != "" {
			checked := false
			if props != nil {
				if chkArr, ok := props["checked"].([]any); ok && len(chkArr) > 0 {
					if first, okF := chkArr[0].([]any); okF && len(first) > 0 && jsonScalarToString(first[0]) == "Yes" {
						checked = true
					}
				}
			}
			if checked {
				*mdParts = append(*mdParts, "- [x] "+titleText)
			} else {
				*mdParts = append(*mdParts, "- [ ] "+titleText)
			}
		}
	case "quote", "callout":
		if titleText != "" {
			*mdParts = append(*mdParts, "> "+titleText)
		}
	case "code":
		if props != nil {
			codeRaw := sanitizeWave2bCodeBlockText(renderNotionRawPlain(props["title"]), 16000)
			if codeRaw != "" {
				lang := ""
				if langArr, ok := props["language"].([]any); ok && len(langArr) > 0 {
					if first, okF := langArr[0].([]any); okF && len(first) > 0 {
						lang = strings.ReplaceAll(SanitizeSchemaPlainField(strings.ToLower(jsonScalarToString(first[0])), 24), " ", "")
					}
				}
				*mdParts = append(*mdParts, "```"+lang+"\n"+codeRaw+"\n```")
			}
		}
	case "divider":
		*mdParts = append(*mdParts, "---")
	case "toggle":
		if titleText != "" {
			*mdParts = append(*mdParts, "- **"+titleText+"**")
		}
	case "bookmark":
		if props != nil {
			bURL := SanitizeSchemaHTTPSURL(renderNotionRawPlain(props["link"]), origURL)
			bTitle := firstNonEmptyWave2a(titleText, bURL)
			if bURL != "" {
				collectLink(bURL)
				*mdParts = append(*mdParts, "- ["+escapeDeclMarkdownBrackets(bTitle)+"]("+bURL+")")
				pushRecord(map[string]any{"type": "bookmark", "title": SanitizeSchemaPlainField(bTitle, 160), "url": bURL})
			}
		}
	case "image":
		var imgURL string
		if fmtObj, okF := blk["format"].(map[string]any); okF {
			imgURL = SanitizeSchemaHTTPSURL(fmtObj["display_source"], origURL)
		}
		if imgURL == "" && props != nil {
			imgURL = SanitizeSchemaHTTPSURL(renderNotionRawPlain(props["source"]), origURL)
		}
		if imgURL != "" {
			collectLink(imgURL)
		}
	default:
		if titleText != "" {
			*mdParts = append(*mdParts, titleText)
		}
	}

	if children, okC := blk["content"].([]any); okC {
		for _, childRaw := range children {
			cid := strings.TrimSpace(jsonScalarToString(childRaw))
			if cid != "" {
				renderNotionBlockTree(cid, blocks, visited, origURL, depth+1, blockCount, mdParts, links, linkSeen, recs, totalRecs, truncated)
			}
		}
	}
}

func renderNotionRawPlain(raw any) string {
	arr, ok := raw.([]any)
	if !ok || len(arr) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, segRaw := range arr {
		if seg, okSeg := segRaw.([]any); okSeg && len(seg) > 0 {
			sb.WriteString(jsonScalarToString(seg[0]))
		}
	}
	return strings.Trim(sb.String(), "\r\n")
}

func formatNotionPublicSiteJSON(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil || waveCommonIsJSONError(obj, &wave2bJSONErrorOpts) {
		return nil, false
	}
	rawBlocks, okBlocks := getByDotPath(obj, "recordMap.block").(map[string]any)
	if !okBlocks || len(rawBlocks) == 0 {
		return nil, false
	}

	blocks := make(map[string]map[string]any, len(rawBlocks))
	var firstPageID string
	for k, v := range rawBlocks {
		if u := unwrapNotionBlockValue(v); u != nil {
			blocks[k] = u
			if firstPageID == "" && strings.EqualFold(jsonScalarToString(u["type"]), "page") {
				if alive, okAlive := u["alive"].(bool); !okAlive || alive {
					firstPageID = k
				}
			}
		}
	}
	if len(blocks) == 0 {
		return nil, false
	}

	rootID := strings.TrimSpace(params["pageUuid"])
	if rootID == "" || blocks[rootID] == nil {
		rootID = firstPageID
	}
	rootBlk := blocks[rootID]
	if rootBlk == nil {
		return nil, false
	}
	if alive, okAlive := rootBlk["alive"].(bool); okAlive && !alive {
		return nil, false
	}

	var title string
	if props, okP := rootBlk["properties"].(map[string]any); okP {
		title = SanitizeSchemaPlainField(renderNotionRawPlain(props["title"]), 280)
	}
	if title == "" {
		title = ExtractSlugTitleFromURL(origURL)
	}

	var mdParts []string
	if title != "" {
		mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
	}
	var links []string
	linkSeen := make(map[string]bool)
	var recs []map[string]any
	totalRecs := 0
	truncated := false
	visited := make(map[string]bool)
	blockCount := 0

	renderNotionBlockTree(rootID, blocks, visited, origURL, 0, &blockCount, &mdParts, &links, linkSeen, &recs, &totalRecs, &truncated)
	if len(mdParts) < 2 && len(recs) == 0 {
		return nil, false
	}

	doc := &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: strings.Join(mdParts, "\n\n"),
		Links:    links,
		Records:  recs,
	}
	if len(recs) > 0 {
		doc.Total = wave2aIntPtr(totalRecs)
		doc.Returned = wave2aIntPtr(len(recs))
		if truncated {
			doc.Truncated = wave2aBoolPtr(true)
		}
	}
	return doc, true
}

func runNotionPublicSiteHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	slice := ctx.rawHTML
	if len(slice) > wave2bHelpCenterMaxHTMLBytes {
		slice = slice[:wave2bHelpCenterMaxHTMLBytes]
	}
	// Require .notion.site / notion.so host OR Notion-specific SSR classes; never match bare data-block-id + <main>/<article> on unrelated hosts.
	hostHit := strings.HasSuffix(ctx.host, ".notion.site") || ctx.host == "notion.so" || strings.HasSuffix(ctx.host, ".notion.so")
	rawNotionClass := strings.Contains(slice, "notion-page-content") ||
		strings.Contains(slice, "notion-header-block") ||
		strings.Contains(slice, "notion-frame")
	rawDataBlock := hostHit && strings.Contains(slice, "data-block-id")
	if !rawNotionClass && !rawDataBlock {
		return nil
	}
	stripped := stripScriptsStylesNoscriptDeclHTML(slice)
	notionClassHit := rawNotionClass && (strings.Contains(stripped, "notion-page-content") ||
		strings.Contains(stripped, "notion-header-block") ||
		strings.Contains(stripped, "notion-frame"))
	if !notionClassHit && !(hostHit && strings.Contains(stripped, "data-block-id")) {
		return nil
	}
	if ctx.getHelpCenterNeg() {
		return nil
	}
	lowerSlice := ctx.getLowerProbe512K()
	if strings.Contains(lowerSlice, "<title>notion</title>") && !strings.Contains(stripped, "notion-page-content") && !strings.Contains(stripped, "notion-frame") {
		return nil
	}

	doc := ParseHTMLDoc(ctx.rawHTML, wave2bHelpCenterMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) || isHelpCenterExactErrorHeading(doc.Text(".notion-header-block")) {
		return nil
	}
	selectors := []string{".notion-page-content", ".notion-frame"}
	if hostHit {
		selectors = append(selectors, "main", "article")
	}
	var bodyNode *HTMLNode
	var bodyIsBareFallback bool
	for _, sel := range selectors {
		if cand := doc.First(sel); cand != nil && strings.TrimSpace(cand.Text()) != "" {
			bodyNode = cand
			bodyIsBareFallback = (sel == "main" || sel == "article")
			break
		}
	}
	if bodyNode == nil || isHelpCenterErrorBodyNode(bodyNode, bodyIsBareFallback) {
		return nil
	}
	bodyHTML := serializeHTMLNodeExcluding(bodyNode, map[string]bool{"script": true, "style": true, "noscript": true}, nil)
	bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
	if strings.TrimSpace(bodyMD) == "" {
		return nil
	}
	ogTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:title"]`, "content"), 280)
	ogSite := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 160)
	pageTitle := extractHelpCenterDocTitle(doc)
	if strings.EqualFold(pageTitle, "Notion") {
		pageTitle = ""
	}
	title := extractHelpCenterTitleFallback(
		firstNonEmptyWave2a(doc.Text(".notion-header-block"), doc.Text("h1")),
		ogTitle,
		ogSite,
		pageTitle,
		ctx.baseURL,
	)
	var mdParts []string
	if title != "" {
		mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
	}
	mdParts = append(mdParts, bodyMD)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(mdParts, "\n\n"),
		Links:       links,
	}
}
