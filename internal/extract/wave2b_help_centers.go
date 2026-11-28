package extract

import (
	"html"
	"net/url"
	"strconv"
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
	reWave2bHCNotFoundTitle     = newLazyRegexp(`(?i)(?:^|\s*[|\x{2013}\x{2014}:\x{00b7}\x{2022}]\s*|\s+-\s*)(?:404(?:\s*(?:(?:page|article)\s+)?not\s+found|\s*error)?|(?:http\s+)?403(?:\s*forbidden)?|forbidden|(?:page|article)\s+not\s+found|not\s+found|access\s+denied|error\s*40[34]|not\s+permitted)(?:\s*[.!?]?\s*$|\s*[|\x{2013}\x{2014}\x{00b7}\x{2022}]\s*|\s+-\s*)|oops!\s*page\s+not\s+found|uh\s+oh\.\s*that\s+page\s+doesn.?t\s+exist|doesn.?t\s+exist\s*\(404\)|\(404\)(?:\s*[.!?]?\s*$|\s*[|\-\x{2013}\x{2014}:\x{00b7}\x{2022}])|4o.?4!|\battention\s+required\b|\bjust\s+a\s+moment\b`)
	reWave2bHCExactErrorHeading = newLazyRegexp(`(?i)^(?:404(?:\s*[-|:\x{2013}\x{2014}]\s*(?:(?:page|article)\s+)?not\s+found|\s*(?:(?:page|article)\s+)?not\s+found|\s*error)?|403(?:\s*[-|:\x{2013}\x{2014}]\s*forbidden|\s+forbidden)?|forbidden|(?:page|article)\s+not\s+found|not\s+found|access\s+denied|error\s*40[34]|4o.?4!?)[.!?]?$`)
	reWave2bHCMaintTitle        = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|503\s+service)`)
	reWave2bHCErrorTitle        = newLazyRegexp(`(?i)^(?:(?:(?:403|404|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:403|404|500|502|503|http\s+\d{3})\s+error|error\s+(?:403|404|500|502|503)|error)(?:\s*[|\x{2013}\x{2014}]\s*.*|\s+-\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	reWave2bHCLoginTitle        = newLazyRegexp(`(?i)(?:^|\b)(?:helpjuice\s+login|log\s+in\s+to\s+atlassian|sign\s+in\s*[-|:]|login\s*[-|:]|welcome\s+back!)(?:\b|$)`)
	reWave2bHCDatePrefix        = newLazyRegexp(`(?i)^(?:modified\s+on|last\s+modified\s+on|updated\s+on|published\s+on|last\s+updated)\s*:\s*`)
	reWave2bHCTZAbbrev          = newLazyRegexp(`\s+(?:EST|EDT|CST|CDT|MST|MDT|PST|PDT|UTC|GMT)$`)
	reWave2bHCHelpjuiceDate     = newLazyRegexp(`(?i)\b(\d{1,2}/\d{1,2}/\d{4}(?:\s+\d{1,2}:\d{2}\s*(?:am|pm))?|(?:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*\s+\d{1,2},\s*\d{4})\b`)
	reWave2bHCD360Date          = newLazyRegexp(`(?i)(?:Updated|Published)\s+on\s+([A-Za-z]+\s+\d{1,2},\s*\d{4})`)
	reWave2bHCAtTime            = newLazyRegexp(`(?i)\s+at\s+`)
)

func formatWave2bHelpCenterJSONMode(mode string, parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	switch mode {
	case "confluence_public":
		return formatConfluencePublicJSON(parsed, origURL)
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
	case "freshdesk_portal_html":
		res = runFreshdeskPortalHTML(ctx, extractorID)
	case "intercom_help_html":
		res = runIntercomHelpHTML(ctx, extractorID)
	case "helpscout_docs_html":
		res = runHelpScoutDocsHTML(ctx, extractorID)
	case "kb_platform_pack_html":
		res = runKBPlatformPackHTML(ctx, extractorID)
	case "servicenow_kb_html":
		res = runServiceNowKBHTML(ctx, extractorID)
	case "salesforce_knowledge_html":
		res = runSalesforceKnowledgeHTML(ctx, extractorID)
	case "confluence_public_html":
		res = runConfluencePublicHTML(ctx, extractorID)
	case "notion_public_site_html":
		res = runNotionPublicSiteHTML(ctx, extractorID)
	default:
		return nil
	}
	if res != nil && (isHelpCenterExactErrorHeading(res.Title) || isHelpCenterNegativeTitleDeclHTML(res.Title)) {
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

func isHelpCenterNegativeTitleDeclHTML(title string) bool {
	if title == "" {
		return false
	}
	return reWave2bHCMaintTitle.MatchString(title) ||
		reWave2bHCErrorTitle.MatchString(title) ||
		reWave2bHCLoginTitle.MatchString(title) ||
		reWave2bHCNotFoundTitle.MatchString(title)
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
		if isHelpCenterNegativeTitleDeclHTML(pageTitle) || isHelpCenterExactErrorHeading(pageTitle) {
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

func hasHelpCenterNegativeURLDeclHTML(baseURL string) bool {
	uLower := strings.ToLower(strings.TrimSpace(baseURL))
	if uLower == "" {
		return false
	}
	if strings.Contains(uLower, "/404") ||
		strings.Contains(uLower, "/not-found") ||
		strings.Contains(uLower, "/not-authorized") ||
		strings.Contains(uLower, "/users/sign_in") ||
		strings.Contains(uLower, "/s/login") ||
		strings.Contains(uLower, "/login/normal/") ||
		strings.Contains(uLower, "/support/login-verification") ||
		strings.Contains(uLower, "/maintenance") ||
		strings.Contains(uLower, "nav_to.do") ||
		strings.Contains(uLower, "login.do") ||
		strings.Contains(uLower, "error=true") ||
		strings.Contains(uLower, "ec=302") {
		return true
	}
	pathOnly := uLower
	if schemeIdx := strings.Index(pathOnly, "://"); schemeIdx >= 0 {
		rest := pathOnly[schemeIdx+3:]
		if slashIdx := strings.IndexByte(rest, '/'); slashIdx >= 0 {
			pathOnly = rest[slashIdx:]
		} else {
			pathOnly = "/"
		}
	}
	if cut := strings.IndexAny(pathOnly, "?#"); cut >= 0 {
		pathOnly = pathOnly[:cut]
	}
	return strings.HasSuffix(pathOnly, "/error") ||
		strings.Contains(pathOnly, "/error/") ||
		strings.HasSuffix(pathOnly, "/error.html") ||
		strings.HasSuffix(pathOnly, "/error.htm") ||
		strings.HasSuffix(pathOnly, "/login")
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

func hasHelpCenterNegativeShellWithLowerDeclHTML(rawHTML, baseURL, preLower64K string) bool {
	if len(rawHTML) == 0 {
		return true
	}
	if hasHelpCenterNegativeURLDeclHTML(baseURL) {
		return true
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	lower := preLower64K
	if lower == "" {
		lower = asciiLowerExtractString(probe)
	}
	if strings.Contains(lower, "cf-browser-verification") ||
		strings.Contains(lower, "challenge-platform") ||
		strings.Contains(lower, "errors.edgesuite.net") ||
		strings.Contains(lower, "<title>access denied</title>") ||
		strings.Contains(lower, "attention required! | cloudflare") {
		return true
	}
	title := extractTitleLinearQuick(probe)
	if isHelpCenterNegativeTitleDeclHTML(title) {
		return true
	}
	if strings.Contains(lower, "you don't have permission to access") ||
		strings.Contains(lower, "you do not have permission to access") {
		visibleLower := asciiLowerExtractString(stripScriptsStylesNoscriptDeclHTML(probe))
		if (strings.Contains(visibleLower, "you don't have permission to access") ||
			strings.Contains(visibleLower, "you do not have permission to access")) && !hasNonErrorHelpCenterBodyDOM(rawHTML) {
			return true
		}
	}
	if len(rawHTML) < 4096 &&
		(strings.Contains(lower, `<div id="root"></div>`) ||
			strings.Contains(lower, `<div id="app"></div>`) ||
			strings.Contains(lower, `<div id="__next"></div>`)) &&
		!strings.Contains(lower, "<article") &&
		!strings.Contains(lower, "<table") &&
		!strings.Contains(lower, "<h1") &&
		!strings.Contains(lower, "application/ld+json") &&
		!strings.Contains(lower, "__next_data__") &&
		!strings.Contains(lower, "d360-article") {
		return true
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

func extractJSONLDAuthorName(v any) string {
	switch tv := v.(type) {
	case string:
		return SanitizeSchemaPlainField(tv, 120)
	case map[string]any:
		return wave2aPlain(tv["name"], 120)
	case []any:
		var names []string
		for _, item := range tv {
			if n := extractJSONLDAuthorName(item); n != "" {
				names = append(names, n)
			}
			if len(names) >= 3 {
				break
			}
		}
		return strings.Join(names, ", ")
	default:
		return ""
	}
}

func extractBreadcrumbTrailFromLD(rawHTML string) []string {
	lds := extractHelpCenterJSONLDArticles(rawHTML, "BreadcrumbList")
	for _, ld := range lds {
		items, ok := ld["itemListElement"].([]any)
		if !ok || len(items) == 0 {
			continue
		}
		var out []string
		for _, it := range items {
			obj, okObj := it.(map[string]any)
			if !okObj {
				continue
			}
			name := wave2aPlain(obj["name"], 120)
			if name == "" {
				if sub, okSub := obj["item"].(map[string]any); okSub {
					name = wave2aPlain(sub["name"], 120)
				}
			}
			if name != "" {
				out = append(out, name)
			}
			if len(out) >= 10 {
				break
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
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

func resolveHelpCenterHref(rawHref, baseURL string) string {
	href := strings.TrimSpace(rawHref)
	if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(strings.ToLower(href), "javascript:") {
		return ""
	}
	if strings.HasPrefix(href, "https://") {
		return SanitizeSchemaHTTPSURL(href, baseURL)
	}
	bu, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	ref, rErr := url.Parse(href)
	if rErr != nil {
		return ""
	}
	resolved := bu.ResolveReference(ref)
	if resolved.Scheme != "https" {
		return ""
	}
	return SanitizeSchemaHTTPSURL(resolved.String(), baseURL)
}

func normalizeHelpCenterKeywords(v any) []string {
	switch tv := v.(type) {
	case string:
		var out []string
		for _, p := range strings.Split(tv, ",") {
			if clean := SanitizeSchemaPlainField(p, 64); clean != "" {
				out = append(out, clean)
			}
			if len(out) >= 10 {
				break
			}
		}
		return out
	case []any:
		var out []string
		for _, it := range tv {
			if clean := wave2aPlain(it, 64); clean != "" {
				out = append(out, clean)
			}
			if len(out) >= 10 {
				break
			}
		}
		return out
	default:
		return nil
	}
}

// #43 freshdesk-portal
func runFreshdeskPortalHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	slice := ctx.rawHTML
	if len(slice) > 180_000 {
		slice = slice[:180_000]
	}
	lowerPath := strings.ToLower(ctx.path)
	hostHit := strings.HasSuffix(ctx.host, ".freshdesk.com") &&
		(strings.Contains(lowerPath, "/solutions/") || strings.Contains(lowerPath, "/support/"))
	rawDomCandidate := strings.Contains(slice, "fw-content--single-article") ||
		strings.Contains(slice, "article-content-wrapper") ||
		strings.Contains(slice, "sol-breadcrumb") ||
		strings.Contains(slice, "folder-items") ||
		strings.Contains(slice, "folder-content")
	scriptMarkerHit := strings.Contains(slice, "window.store") && strings.Contains(slice, "currentPageName")
	if !hostHit && !rawDomCandidate && !scriptMarkerHit {
		return nil
	}
	domMarkerHit := false
	if rawDomCandidate && !hostHit {
		stripped := stripScriptsStylesNoscriptDeclHTML(slice)
		domMarkerHit = strings.Contains(stripped, "fw-content--single-article") ||
			strings.Contains(stripped, "article-content-wrapper") ||
			strings.Contains(stripped, "sol-breadcrumb") ||
			strings.Contains(stripped, "folder-items") ||
			strings.Contains(stripped, "folder-content")
	}
	if !hostHit && !domMarkerHit && !scriptMarkerHit {
		return nil
	}
	if ctx.getHelpCenterNeg() {
		return nil
	}
	lowerSlice := ctx.getLowerProbe180K()
	if strings.Contains(lowerSlice, "the page you were looking for doesn") ||
		strings.Contains(lowerSlice, "doesn't exist (404)") {
		return nil
	}

	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2bHelpCenterMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	hasExplicitFreshdeskDOM := doc.First(".article-content-wrapper, .fw-content--single-article, .sol-breadcrumb, .folder-items, .folder-content") != nil
	if !hostHit && !hasExplicitFreshdeskDOM && !scriptMarkerHit {
		return nil
	}
	ogTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:title"]`, "content"), 280)
	ogSite := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 160)
	pageTitle := extractHelpCenterDocTitle(doc)

	fdSelectors := []string{
		".article-content-wrapper",
		".fw-content--single-article",
		".article-body",
		"article.kb-article",
	}
	if hostHit || doc.First(".fw-content--single-article, .sol-breadcrumb") != nil {
		fdSelectors = append(fdSelectors, "article")
	}
	var bodyNode *HTMLNode
	var bodyIsBareFallback bool
	for _, sel := range fdSelectors {
		if cand := doc.First(sel); cand != nil && strings.TrimSpace(cand.Text()) != "" {
			bodyNode = cand
			bodyIsBareFallback = (sel == "article")
			break
		}
	}

	if bodyNode != nil {
		if isHelpCenterErrorBodyNode(bodyNode, bodyIsBareFallback) {
			return nil
		}
		skipTags := map[string]bool{"script": true, "style": true, "noscript": true}
		skipClasses := map[string]bool{
			"plans-table":            true,
			"css-article-navigation": true,
			"article-votes":          true,
			"print-icon":             true,
		}
		bodyHTML := serializeHTMLNodeExcluding(bodyNode, skipTags, skipClasses)
		bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
		if strings.TrimSpace(bodyMD) == "" {
			return nil
		}
		title := extractHelpCenterTitleFallback(
			firstNonEmptyWave2a(
				doc.Text(".page-title"),
				doc.Text(".article-title"),
				doc.Text("h1"),
			),
			ogTitle,
			ogSite,
			pageTitle,
			ctx.baseURL,
		)
		var breadcrumbs []string
		for _, bc := range doc.Select(".sol-breadcrumb a, a.sol-breadcrumb", 10) {
			if txt := SanitizeSchemaPlainField(bc.Text(), 100); txt != "" {
				breadcrumbs = append(breadcrumbs, txt)
			}
		}
		modDate := normalizeHelpCenterDate(doc.Text(".author-info"))
		author := SanitizeSchemaPlainField(doc.Text(".author"), 120)

		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if ogSite != "" {
			mdParts = append(mdParts, "- **Portal**: "+escapeDeclMarkdownBrackets(ogSite))
		}
		if len(breadcrumbs) > 0 {
			mdParts = append(mdParts, "- **Path**: "+escapeDeclMarkdownBrackets(strings.Join(breadcrumbs, " > ")))
		}
		if modDate != "" {
			mdParts = append(mdParts, "- **Updated**: "+modDate)
		}
		mdParts = append(mdParts, bodyMD)
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         title,
			Author:        author,
			PublishedTime: modDate,
			Markdown:      strings.Join(mdParts, "\n\n"),
			Links:         links,
		}
	}

	// Folder / category listing branch
	var allLinks []*HTMLNode
	for _, sel := range []string{
		".folder-items a",
		".folder-content a",
		`a[href*="/solutions/articles/"]`,
	} {
		hits := doc.Select(sel, 200)
		if len(hits) > 0 {
			allLinks = hits
			break
		}
	}
	if len(allLinks) == 0 {
		return nil
	}
	var rows [][]string
	var recs []map[string]any
	var links []string
	seenURLs := make(map[string]bool)
	totalItems := 0
	truncated := false
	for _, a := range allLinks {
		href, okH := a.Attr("href")
		if !okH {
			continue
		}
		absURL := resolveHelpCenterHref(href, ctx.baseURL)
		if absURL == "" || (!strings.Contains(absURL, "/solutions/articles/") && !strings.Contains(absURL, "/solutions/folders/")) {
			continue
		}
		if seenURLs[absURL] {
			continue
		}
		seenURLs[absURL] = true
		artTitle := SanitizeSchemaPlainField(a.Text(), 180)
		if artTitle == "" {
			continue
		}
		totalItems++
		if len(recs) >= wave2bHelpCenterMaxRecords {
			truncated = true
			continue
		}
		rows = append(rows, []string{escapeDeclMarkdownBrackets(artTitle), absURL})
		recs = append(recs, map[string]any{
			"type":  "article",
			"title": artTitle,
			"url":   absURL,
		})
		links = append(links, absURL)
	}
	if len(recs) == 0 {
		return nil
	}
	title := extractHelpCenterTitleFallback(
		firstNonEmptyWave2a(doc.Text(".page-title"), doc.Text("h1")),
		ogTitle,
		ogSite,
		pageTitle,
		ctx.baseURL,
	)
	var mdParts []string
	if title != "" {
		mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
	}
	mdParts = append(mdParts, formatDeclarativeGFMTable([]string{"Article", "URL"}, rows))
	res := &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(mdParts, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2aIntPtr(totalItems),
		Returned:    wave2aIntPtr(len(recs)),
	}
	if truncated {
		res.Truncated = wave2aBoolPtr(true)
	}
	return res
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

// #44 intercom-help
func renderIntercomBlocksMD(blocks []any, baseURL string, htmlToMD func(frag, base string) (string, []string), depth int, count *int) (string, []string) {
	if depth > wave2bHelpCenterMaxDepth || len(blocks) == 0 || *count >= wave2bHelpCenterMaxBlocks {
		return "", nil
	}
	var parts []string
	var links []string
	for _, rawBlk := range blocks {
		if *count >= wave2bHelpCenterMaxBlocks {
			break
		}
		blk, ok := rawBlk.(map[string]any)
		if !ok || blk == nil {
			continue
		}
		*count++
		bType := strings.ToLower(strings.TrimSpace(jsonScalarToString(blk["type"])))
		rawText := jsonScalarToString(blk["text"])
		switch bType {
		case "heading", "subheading":
			txt, lks := wave2aHTMLToMD(rawText, baseURL, htmlToMD)
			links = append(links, lks...)
			clean := SanitizeSchemaPlainField(txt, 240)
			if clean != "" {
				if bType == "subheading" {
					parts = append(parts, "### "+escapeDeclMarkdownBrackets(clean))
				} else {
					parts = append(parts, "## "+escapeDeclMarkdownBrackets(clean))
				}
			}
		case "unorderednestedlist", "orderednestedlist", "list":
			if items, okItems := blk["items"].([]any); okItems && len(items) > 0 {
				var listLines []string
				for idx, rawItem := range items {
					if *count >= wave2bHelpCenterMaxBlocks {
						break
					}
					itemObj, okIO := rawItem.(map[string]any)
					if !okIO {
						continue
					}
					if subBlocks, okSB := itemObj["content"].([]any); okSB && len(subBlocks) > 0 {
						itemMD, lks := renderIntercomBlocksMD(subBlocks, baseURL, htmlToMD, depth+1, count)
						links = append(links, lks...)
						itemLine := strings.TrimSpace(strings.ReplaceAll(itemMD, "\n\n", " "))
						if itemLine != "" {
							prefix := "- "
							if bType == "orderednestedlist" {
								prefix = strconv.Itoa(idx+1) + ". "
							}
							listLines = append(listLines, prefix+itemLine)
						}
					}
				}
				if len(listLines) > 0 {
					parts = append(parts, strings.Join(listLines, "\n"))
					continue
				}
			}
			if md, lks := wave2aHTMLToMD(rawText, baseURL, htmlToMD); md != "" {
				links = append(links, lks...)
				parts = append(parts, md)
			}
		case "code":
			codeTxt := sanitizeWave2bCodeBlockText(rawText, 16000)
			if codeTxt != "" {
				parts = append(parts, "```\n"+codeTxt+"\n```")
			}
		case "callout", "quote":
			md, lks := wave2aHTMLToMD(rawText, baseURL, htmlToMD)
			links = append(links, lks...)
			if md != "" {
				parts = append(parts, "> "+strings.ReplaceAll(md, "\n", "\n> "))
			}
		case "image":
			if imgURL := SanitizeSchemaHTTPSURL(blk["url"], baseURL); imgURL != "" {
				links = append(links, imgURL)
			}
		default:
			if rawText != "" {
				md, lks := wave2aHTMLToMD(rawText, baseURL, htmlToMD)
				links = append(links, lks...)
				if md != "" {
					parts = append(parts, md)
				}
			}
			if subBlocks, okSB := blk["content"].([]any); okSB && len(subBlocks) > 0 {
				subMD, lks := renderIntercomBlocksMD(subBlocks, baseURL, htmlToMD, depth+1, count)
				links = append(links, lks...)
				if subMD != "" {
					parts = append(parts, subMD)
				}
			}
		}
	}
	return strings.Join(parts, "\n\n"), links
}

func runIntercomHelpHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	slice := ctx.rawHTML
	if len(slice) > wave2bHelpCenterMaxHTMLBytes {
		slice = slice[:wave2bHelpCenterMaxHTMLBytes]
	}
	hasNextData := strings.Contains(slice, "__NEXT_DATA__")
	hostHit := strings.HasSuffix(ctx.host, ".intercom.help")
	rawDomCandidate := strings.Contains(slice, "DocsArticle_") ||
		strings.Contains(slice, "DocsCollection_") ||
		strings.Contains(slice, `id="docs-main"`)
	nextDataMarker := hasNextData && (strings.Contains(slice, `"articleContent"`) || strings.Contains(slice, `"helpCenterSite"`) || strings.Contains(slice, `"articleSummaries"`))
	if !hostHit && !rawDomCandidate && !nextDataMarker {
		return nil
	}
	var stripped string
	getStripped := func() string {
		if stripped == "" {
			stripped = stripScriptsStylesNoscriptDeclHTML(slice)
		}
		return stripped
	}
	domMarkerHit := false
	if rawDomCandidate && !hostHit {
		s := getStripped()
		domMarkerHit = strings.Contains(s, "DocsArticle_") ||
			strings.Contains(s, "DocsCollection_") ||
			strings.Contains(s, `id="docs-main"`)
	}
	if !hostHit && !domMarkerHit && !nextDataMarker {
		return nil
	}
	if ctx.getHelpCenterNeg() {
		return nil
	}
	// Check visible stripped HTML (not __NEXT_DATA__ intl dictionary) for Intercom 404 copy.
	lowerVisible := asciiLowerExtractString(getStripped())
	if strings.Contains(lowerVisible, "that page doesn") && strings.Contains(lowerVisible, "uh oh") {
		return nil
	}

	var doc *HTMLDoc
	getDoc := func() *HTMLDoc {
		if doc == nil {
			doc = ParseHTMLDoc(getStripped(), wave2bHelpCenterMaxHTMLBytes)
		}
		return doc
	}
	ogTitle := ""
	ogSite := ""
	pageTitle := extractTitleLinearQuick(slice)
	if isHelpCenterNegativeTitleDeclHTML(pageTitle) || isHelpCenterExactErrorHeading(pageTitle) {
		return nil
	}

	// Primary: __NEXT_DATA__ hydration
	if nextJSON := extractNextDataJSONDeclHTML(ctx.rawHTML); nextJSON != "" {
		if parsed, ok := decodeJSONWithNumbers([]byte(nextJSON)); ok {
			if rootObj, okObj := parsed.(map[string]any); okObj {
				if pp, okPP := getByDotPath(rootObj, "props.pageProps").(map[string]any); okPP {
					var breadcrumbs []string
					if bcArr, okBC := pp["breadcrumbs"].([]any); okBC {
						for _, rawBC := range bcArr {
							if bcObj, okBCO := rawBC.(map[string]any); okBCO {
								if nm := wave2aPlain(bcObj["name"], 100); nm != "" {
									breadcrumbs = append(breadcrumbs, nm)
								}
							}
						}
					}
					if ac, okAC := pp["articleContent"].(map[string]any); okAC && ac != nil {
						title := extractHelpCenterTitleFallback(
							wave2aPlain(ac["title"], 280),
							ogTitle,
							ogSite,
							pageTitle,
							ctx.baseURL,
						)
						desc := wave2aPlain(ac["description"], 360)
						updated := normalizeHelpCenterDate(firstNonEmptyWave2a(
							jsonScalarToString(ac["lastUpdatedDate"]),
							jsonScalarToString(ac["lastUpdated"]),
						))
						var author string
						if authObj, okAuth := ac["author"].(map[string]any); okAuth {
							author = wave2aPlain(authObj["name"], 120)
						}
						var bodyMD string
						var links []string
						if blocks, okBlocks := ac["blocks"].([]any); okBlocks && len(blocks) > 0 {
							cnt := 0
							bodyMD, links = renderIntercomBlocksMD(blocks, ctx.baseURL, ctx.htmlToMD, 0, &cnt)
						}
						if strings.TrimSpace(bodyMD) == "" {
							bodyMD = wave2aPlain(ac["markdown"], 32000)
						}
						if strings.TrimSpace(bodyMD) == "" && desc != "" {
							bodyMD = desc
						}
						if strings.TrimSpace(bodyMD) != "" {
							var mdParts []string
							if title != "" {
								mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
							}
							if desc != "" && desc != bodyMD {
								mdParts = append(mdParts, "> "+escapeDeclMarkdownBrackets(desc))
							}
							if len(breadcrumbs) > 0 {
								mdParts = append(mdParts, "- **Path**: "+escapeDeclMarkdownBrackets(strings.Join(breadcrumbs, " > ")))
							}
							if author != "" {
								mdParts = append(mdParts, "- **Author**: "+escapeDeclMarkdownBrackets(author))
							}
							if updated != "" {
								mdParts = append(mdParts, "- **Updated**: "+updated)
							}
							mdParts = append(mdParts, bodyMD)
							return &DeclarativePostFetchResult{
								ExtractorID:   extractorID,
								Title:         title,
								Description:   desc,
								Author:        author,
								PublishedTime: updated,
								Markdown:      strings.Join(mdParts, "\n\n"),
								Links:         links,
							}
						}
					}

					if col, okCol := pp["collection"].(map[string]any); okCol && col != nil {
						title := extractHelpCenterTitleFallback(
							firstNonEmptyWave2a(wave2aPlain(col["name"], 280), wave2aPlain(col["title"], 280)),
							ogTitle,
							ogSite,
							pageTitle,
							ctx.baseURL,
						)
						desc := wave2aPlain(col["description"], 360)
						rawArts, _ := col["articleSummaries"].([]any)
						if len(rawArts) == 0 {
							rawArts, _ = col["articles"].([]any)
						}
						var rows [][]string
						var recs []map[string]any
						var links []string
						truncated := false
						totalCount := 0
						for _, ra := range rawArts {
							ao, okAO := ra.(map[string]any)
							if !okAO {
								continue
							}
							atitle := wave2aPlain(ao["title"], 180)
							if atitle == "" {
								continue
							}
							totalCount++
							if len(recs) >= wave2bHelpCenterMaxRecords {
								truncated = true
								continue
							}
							aurl := resolveHelpCenterHref(jsonScalarToString(ao["url"]), ctx.baseURL)
							asum := wave2aPlain(ao["summary"], 220)
							aupd := normalizeHelpCenterDate(jsonScalarToString(ao["lastUpdatedDate"]))
							rec := map[string]any{"type": "article", "title": atitle}
							if aurl != "" {
								rec["url"] = aurl
								links = append(links, aurl)
							}
							if asum != "" {
								rec["summary"] = asum
							}
							if aupd != "" {
								rec["updatedAt"] = aupd
							}
							recs = append(recs, rec)
							rows = append(rows, []string{escapeDeclMarkdownBrackets(atitle), firstNonEmptyWave2a(aurl, "-")})
						}
						if len(recs) > 0 {
							var mdParts []string
							if title != "" {
								mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
							}
							if desc != "" {
								mdParts = append(mdParts, escapeDeclMarkdownBrackets(desc))
							}
							mdParts = append(mdParts, formatDeclarativeGFMTable([]string{"Article", "URL"}, rows))
							res := &DeclarativePostFetchResult{
								ExtractorID: extractorID,
								Title:       title,
								Description: desc,
								Markdown:    strings.Join(mdParts, "\n\n"),
								Links:       links,
								Records:     recs,
								Total:       wave2aIntPtr(totalCount),
								Returned:    wave2aIntPtr(len(recs)),
							}
							if truncated {
								res.Truncated = wave2aBoolPtr(true)
							}
							return res
						}
					}
				}
			}
		}
	}

	doc = getDoc()
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	hasExplicitIntercomDOM := doc.First(`[class*="DocsArticle_"], [class*="DocsCollection_"], #docs-main`) != nil
	ogTitle = SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:title"]`, "content"), 280)
	ogSite = SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 160)
	pageTitle = extractHelpCenterDocTitle(doc)
	if !hostHit && !hasExplicitIntercomDOM && len(extractHelpCenterJSONLDArticles(ctx.rawHTML, "TechArticle")) == 0 {
		return nil
	}
	if hasNextData && doc.First("article") == nil && !hasExplicitIntercomDOM && len(extractHelpCenterJSONLDArticles(ctx.rawHTML, "Article", "TechArticle")) == 0 {
		return nil
	}

	// Fallback: JSON-LD Article / TechArticle or DOM <article>
	lds := extractHelpCenterJSONLDArticles(ctx.rawHTML, "Article", "TechArticle")
	var ldHeadline, ldDesc, ldAuthor, ldDate string
	if len(lds) > 0 {
		ld := lds[0]
		ldHeadline = wave2aPlain(ld["headline"], 280)
		if ldHeadline == "" {
			ldHeadline = wave2aPlain(ld["name"], 280)
		}
		ldDesc = wave2aPlain(ld["description"], 360)
		ldAuthor = extractJSONLDAuthorName(ld["author"])
		ldDate = normalizeHelpCenterDate(firstNonEmptyWave2a(
			jsonScalarToString(ld["dateModified"]),
			jsonScalarToString(ld["datePublished"]),
		))
	}
	var bodyHTML string
	for _, sel := range []string{"article", "#docs-main .article", "#docs-main"} {
		if n := doc.First(sel); n != nil && strings.TrimSpace(n.Text()) != "" {
			if isHelpCenterErrorBodyNode(n, true) {
				return nil
			}
			bodyHTML = serializeHTMLNodeExcluding(n, map[string]bool{"script": true, "style": true, "nav": true, "h1": true}, nil)
			break
		}
	}
	bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
	if strings.TrimSpace(bodyMD) == "" && ldDesc == "" {
		return nil
	}
	title := extractHelpCenterTitleFallback(
		firstNonEmptyWave2a(doc.Text("h1"), ldHeadline),
		ogTitle,
		ogSite,
		pageTitle,
		ctx.baseURL,
	)
	var mdParts []string
	if title != "" {
		mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
	}
	if ldAuthor != "" {
		mdParts = append(mdParts, "- **Author**: "+escapeDeclMarkdownBrackets(ldAuthor))
	}
	if ldDate != "" {
		mdParts = append(mdParts, "- **Updated**: "+ldDate)
	}
	if bodyMD != "" {
		mdParts = append(mdParts, bodyMD)
	} else if ldDesc != "" {
		mdParts = append(mdParts, escapeDeclMarkdownBrackets(ldDesc))
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   ldDesc,
		Author:        ldAuthor,
		PublishedTime: ldDate,
		Markdown:      strings.Join(mdParts, "\n\n"),
		Links:         links,
	}
}

// #45 helpscout-docs
func runHelpScoutDocsHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	slice := ctx.rawHTML
	if len(slice) > 180_000 {
		slice = slice[:180_000]
	}
	hostHit := strings.HasSuffix(ctx.host, ".helpscoutdocs.com")
	rawDomCandidate := strings.Contains(slice, `id="fullArticle"`) ||
		strings.Contains(slice, `id='fullArticle'`) ||
		strings.Contains(slice, "helpscoutdocs") ||
		strings.Contains(slice, "articleList")
	beaconHit := strings.Contains(slice, "beacon-v2.helpscout.net")
	if !hostHit && !rawDomCandidate && !beaconHit {
		return nil
	}
	domMarkerHit := false
	if rawDomCandidate && !hostHit {
		stripped := stripScriptsStylesNoscriptDeclHTML(slice)
		domMarkerHit = strings.Contains(stripped, `id="fullArticle"`) ||
			strings.Contains(stripped, `id='fullArticle'`) ||
			strings.Contains(stripped, "helpscoutdocs") ||
			(strings.Contains(stripped, "articleList") && (strings.Contains(stripped, `id="main-content"`) || strings.Contains(stripped, "helpscout")))
	}
	if !hostHit && !domMarkerHit && !beaconHit {
		return nil
	}
	if ctx.getHelpCenterNeg() {
		return nil
	}
	lowerSlice := ctx.getLowerProbe180K()
	if strings.Contains(lowerSlice, `id="errorcontainer"`) ||
		strings.Contains(lowerSlice, "<h1>page not found</h1>") ||
		strings.Contains(lowerSlice, "<h1>not found</h1>") ||
		strings.Contains(lowerSlice, "- not found</title>") {
		return nil
	}

	doc := ParseHTMLDoc(ctx.rawHTML, wave2bHelpCenterMaxHTMLBytes)
	if doc.First("#errorContainer") != nil || hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	ogTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:title"]`, "content"), 280)
	ogSite := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 160)
	pageTitle := extractHelpCenterDocTitle(doc)

	if art := doc.First("#fullArticle"); art != nil {
		if isHelpCenterErrorBodyNode(art, false) {
			return nil
		}
		title := extractHelpCenterTitleFallback(
			firstNonEmptyWave2a(art.Text("h1.title"), art.Text("h1"), doc.Text("h1")),
			ogTitle,
			ogSite,
			pageTitle,
			ctx.baseURL,
		)
		updated := normalizeHelpCenterDate(firstNonEmptyWave2a(
			art.AttrOf("time.lu", "datetime"),
			art.Text("time.lu"),
			doc.AttrOf("time.lu", "datetime"),
		))
		breadcrumbs := extractBreadcrumbTrailFromLD(ctx.rawHTML)
		skipTags := map[string]bool{"script": true, "style": true, "noscript": true}
		skipClasses := map[string]bool{"printArticle": true, "articleRatings": true, "title": true}
		bodyHTML := serializeHTMLNodeExcluding(art, skipTags, skipClasses)
		bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
		if strings.TrimSpace(bodyMD) == "" {
			return nil
		}
		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if len(breadcrumbs) > 0 {
			mdParts = append(mdParts, "- **Path**: "+escapeDeclMarkdownBrackets(strings.Join(breadcrumbs, " > ")))
		}
		if updated != "" {
			mdParts = append(mdParts, "- **Updated**: "+updated)
		}
		mdParts = append(mdParts, bodyMD)
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         title,
			PublishedTime: updated,
			Markdown:      strings.Join(mdParts, "\n\n"),
			Links:         links,
		}
	}

	// Collection list branch
	if listItems := doc.Select("ul.articleList li a", 200); len(listItems) > 0 {
		var rows [][]string
		var recs []map[string]any
		var links []string
		totalItems := 0
		truncated := false
		for _, a := range listItems {
			href, okH := a.Attr("href")
			if !okH {
				continue
			}
			absURL := resolveHelpCenterHref(href, ctx.baseURL)
			atitle := SanitizeSchemaPlainField(a.Text(), 180)
			if absURL == "" || atitle == "" {
				continue
			}
			totalItems++
			if len(recs) >= wave2bHelpCenterMaxRecords {
				truncated = true
				continue
			}
			rows = append(rows, []string{escapeDeclMarkdownBrackets(atitle), absURL})
			recs = append(recs, map[string]any{"type": "article", "title": atitle, "url": absURL})
			links = append(links, absURL)
		}
		if len(recs) > 0 {
			title := extractHelpCenterTitleFallback(
				firstNonEmptyWave2a(doc.Text("#main-content h1"), doc.Text("h1")),
				ogTitle,
				ogSite,
				pageTitle,
				ctx.baseURL,
			)
			var mdParts []string
			if title != "" {
				mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
			}
			mdParts = append(mdParts, formatDeclarativeGFMTable([]string{"Article", "URL"}, rows))
			res := &DeclarativePostFetchResult{
				ExtractorID: extractorID,
				Title:       title,
				Markdown:    strings.Join(mdParts, "\n\n"),
				Links:       links,
				Records:     recs,
				Total:       wave2aIntPtr(totalItems),
				Returned:    wave2aIntPtr(len(recs)),
			}
			if truncated {
				res.Truncated = wave2aBoolPtr(true)
			}
			return res
		}
	}

	// Generic host fallback when host is explicitly *.helpscoutdocs.com
	if hostHit {
		if art := doc.First("article"); art != nil {
			if isHelpCenterErrorBodyNode(art, true) {
				return nil
			}
			bodyHTML := serializeHTMLNodeExcluding(art, map[string]bool{"script": true, "style": true, "noscript": true}, nil)
			bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
			if strings.TrimSpace(bodyMD) != "" {
				title := extractHelpCenterTitleFallback(doc.Text("h1"), ogTitle, ogSite, pageTitle, ctx.baseURL)
				return &DeclarativePostFetchResult{
					ExtractorID: extractorID,
					Title:       title,
					Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + bodyMD,
					Links:       links,
				}
			}
		}
	}
	return nil
}

// #46 kb-platform-pack (Document360, Helpjuice, KnowledgeOwl)
func runKBPlatformPackHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	slice := ctx.rawHTML
	if len(slice) > 200_000 {
		slice = slice[:200_000]
	}

	rawD360 := strings.Contains(slice, "data-d360-site-theme") ||
		strings.Contains(slice, "d360-article") ||
		strings.Contains(slice, "editor360-published-content") ||
		strings.Contains(slice, "editor360-preview-content")
	rawHelpjuice := strings.Contains(slice, "helpjuice-article-body-content") ||
		strings.Contains(slice, "helpjuice-editor-content") ||
		((strings.Contains(slice, "static.helpjuice.com") || strings.Contains(slice, "assets.helpjuice.com")) && strings.Contains(slice, "article-title"))
	rawKnowledgeOwl := strings.Contains(slice, "hg-site") ||
		strings.Contains(slice, "ko-documentation-categories") ||
		strings.Contains(slice, "hg-article-body") ||
		strings.Contains(slice, "faq-nav-content")

	if !rawD360 && !rawHelpjuice && !rawKnowledgeOwl {
		return nil
	}

	stripped := stripScriptsStylesNoscriptDeclHTML(slice)
	isD360 := rawD360 && (strings.Contains(stripped, "data-d360-site-theme") ||
		strings.Contains(stripped, "d360-article") ||
		strings.Contains(stripped, "editor360-published-content") ||
		strings.Contains(stripped, "editor360-preview-content"))
	isHelpjuice := rawHelpjuice && (strings.Contains(stripped, "helpjuice-article-body-content") ||
		strings.Contains(stripped, "helpjuice-editor-content") ||
		((strings.Contains(slice, "static.helpjuice.com") || strings.Contains(slice, "assets.helpjuice.com")) && strings.Contains(stripped, "article-title")))
	isKnowledgeOwl := rawKnowledgeOwl && (strings.Contains(stripped, "hg-site") ||
		strings.Contains(stripped, "ko-documentation-categories") ||
		strings.Contains(stripped, "hg-article-body") ||
		strings.Contains(stripped, "faq-nav-content"))

	if !isD360 && !isHelpjuice && !isKnowledgeOwl {
		return nil
	}
	if ctx.getHelpCenterNeg() {
		return nil
	}
	lowerSlice := ctx.getLowerProbe200K()

	// Platform-specific 404 & login-wall guards (Rule 3)
	if strings.Contains(lowerSlice, "oops! page not found") ||
		strings.Contains(lowerSlice, "<title>helpjuice login</title>") ||
		strings.Contains(lowerSlice, "helpjuice – 404") ||
		strings.Contains(lowerSlice, "helpjuice - 404") ||
		strings.Contains(lowerSlice, "4o’4!") ||
		strings.Contains(lowerSlice, "4o'4!") ||
		strings.Contains(lowerSlice, "article not found | knowledgeowl") ||
		(strings.Contains(lowerSlice, "welcome back!") && strings.Contains(lowerSlice, "helpjuice")) {
		return nil
	}

	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2bHelpCenterMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	ogTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:title"]`, "content"), 280)
	ogSite := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 160)
	pageTitle := extractHelpCenterDocTitle(doc)

	if isD360 {
		var bodyNode *HTMLNode
		for _, sel := range []string{"article.editor360-preview-content", "d360-article#articleContent", "#articleContent"} {
			if n := doc.First(sel); n != nil && strings.TrimSpace(n.Text()) != "" {
				bodyNode = n
				break
			}
		}
		if bodyNode == nil || isHelpCenterErrorBodyNode(bodyNode, false) {
			return nil
		}
		skipTags := map[string]bool{
			"script":                    true,
			"style":                     true,
			"noscript":                  true,
			"d360-social-sharing":       true,
			"d360-article-more-options": true,
			"d360-feedback-question":    true,
		}
		skipClasses := map[string]bool{"non-visibility-content": true, "article-title": true}
		bodyHTML := serializeHTMLNodeExcluding(bodyNode, skipTags, skipClasses)
		bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
		if strings.TrimSpace(bodyMD) == "" {
			return nil
		}
		title := extractHelpCenterTitleFallback(
			firstNonEmptyWave2a(doc.Text("h1.article-title"), doc.Text("h1")),
			ogTitle,
			ogSite,
			pageTitle,
			ctx.baseURL,
		)
		var breadcrumbs []string
		for _, bc := range doc.Select(`.breadcrumb-nav a`, 10) {
			if txt := SanitizeSchemaPlainField(bc.Text(), 100); txt != "" {
				breadcrumbs = append(breadcrumbs, txt)
			}
		}
		var updated string
		if infoTxt := doc.Text(".article-info-top"); infoTxt != "" {
			if m := reWave2bHCD360Date.FindStringSubmatch(infoTxt); len(m) >= 2 {
				updated = normalizeHelpCenterDate(m[1])
			}
		}
		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if len(breadcrumbs) > 0 {
			mdParts = append(mdParts, "- **Path**: "+escapeDeclMarkdownBrackets(strings.Join(breadcrumbs, " > ")))
		}
		if updated != "" {
			mdParts = append(mdParts, "- **Updated**: "+updated)
		}
		mdParts = append(mdParts, bodyMD)
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         title,
			PublishedTime: updated,
			Markdown:      strings.Join(mdParts, "\n\n"),
			Links:         links,
		}
	}

	if isHelpjuice {
		var bodyNode *HTMLNode
		for _, sel := range []string{".helpjuice-article-body-content", ".helpjuice-editor-content"} {
			if n := doc.First(sel); n != nil && strings.TrimSpace(n.Text()) != "" {
				bodyNode = n
				break
			}
		}
		if bodyNode == nil || isHelpCenterErrorBodyNode(bodyNode, false) {
			return nil
		}
		bodyHTML := serializeHTMLNodeExcluding(bodyNode, map[string]bool{"script": true, "style": true}, nil)
		bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
		if strings.TrimSpace(bodyMD) == "" {
			return nil
		}
		// Never grab generic h1 on Helpjuice because hidden modal h1.intro.center exists on the page
		title := extractHelpCenterTitleFallback(
			doc.Text("h1.article-title"),
			ogTitle,
			ogSite,
			pageTitle,
			ctx.baseURL,
		)
		desc := SanitizeSchemaPlainField(doc.Text("p.article-description"), 360)
		var breadcrumbs []string
		for _, bc := range doc.Select("ul.breadcrumbs a", 10) {
			if txt := SanitizeSchemaPlainField(bc.Text(), 100); txt != "" {
				breadcrumbs = append(breadcrumbs, txt)
			}
		}
		var updated string
		for _, candidate := range []string{doc.Text("a.last_updated"), doc.Text(".author")} {
			if m := reWave2bHCHelpjuiceDate.FindStringSubmatch(candidate); len(m) >= 2 {
				if d := normalizeHelpCenterDate(m[1]); d != "" {
					updated = d
					break
				}
			}
		}
		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if desc != "" {
			mdParts = append(mdParts, "> "+escapeDeclMarkdownBrackets(desc))
		}
		if len(breadcrumbs) > 0 {
			mdParts = append(mdParts, "- **Path**: "+escapeDeclMarkdownBrackets(strings.Join(breadcrumbs, " > ")))
		}
		if updated != "" {
			mdParts = append(mdParts, "- **Updated**: "+updated)
		}
		mdParts = append(mdParts, bodyMD)
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         title,
			Description:   desc,
			PublishedTime: updated,
			Markdown:      strings.Join(mdParts, "\n\n"),
			Links:         links,
		}
	}

	// KnowledgeOwl branch
	if artBody := doc.First(".hg-article-body"); artBody != nil && strings.TrimSpace(artBody.Text()) != "" {
		if isHelpCenterErrorBodyNode(artBody, false) {
			return nil
		}
		bodyHTML := serializeHTMLNodeExcluding(artBody, map[string]bool{"script": true, "style": true}, nil)
		bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
		if strings.TrimSpace(bodyMD) == "" {
			return nil
		}
		title := extractHelpCenterTitleFallback(
			firstNonEmptyWave2a(doc.Text("h1.hg-article-title"), doc.Text("h1")),
			ogTitle,
			ogSite,
			pageTitle,
			ctx.baseURL,
		)
		var breadcrumbs []string
		for _, bc := range doc.Select("ul.hg-breadcrumbs a", 10) {
			if txt := SanitizeSchemaPlainField(bc.Text(), 100); txt != "" {
				breadcrumbs = append(breadcrumbs, txt)
			}
		}
		updated := normalizeHelpCenterDate(doc.Text(".metadata"))
		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if len(breadcrumbs) > 0 {
			mdParts = append(mdParts, "- **Path**: "+escapeDeclMarkdownBrackets(strings.Join(breadcrumbs, " > ")))
		}
		if updated != "" {
			mdParts = append(mdParts, "- **Updated**: "+updated)
		}
		mdParts = append(mdParts, bodyMD)
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         title,
			PublishedTime: updated,
			Markdown:      strings.Join(mdParts, "\n\n"),
			Links:         links,
		}
	}

	// KnowledgeOwl category listing branch
	if catLinks := doc.Select(".faq-nav-content .article-block a", 200); len(catLinks) > 0 {
		var rows [][]string
		var recs []map[string]any
		var links []string
		totalItems := 0
		truncated := false
		for _, a := range catLinks {
			href, okH := a.Attr("href")
			if !okH {
				continue
			}
			absURL := resolveHelpCenterHref(href, ctx.baseURL)
			atitle := SanitizeSchemaPlainField(a.Text(), 180)
			if absURL == "" || atitle == "" {
				continue
			}
			totalItems++
			if len(recs) >= wave2bHelpCenterMaxRecords {
				truncated = true
				continue
			}
			rows = append(rows, []string{escapeDeclMarkdownBrackets(atitle), absURL})
			recs = append(recs, map[string]any{"type": "article", "title": atitle, "url": absURL})
			links = append(links, absURL)
		}
		if len(recs) > 0 {
			title := extractHelpCenterTitleFallback(
				firstNonEmptyWave2a(doc.Text("h1.faq-header"), doc.Text("h1")),
				ogTitle,
				ogSite,
				pageTitle,
				ctx.baseURL,
			)
			desc := SanitizeSchemaPlainField(doc.Text(".faq-top-description"), 360)
			var mdParts []string
			if title != "" {
				mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
			}
			if desc != "" {
				mdParts = append(mdParts, escapeDeclMarkdownBrackets(desc))
			}
			mdParts = append(mdParts, formatDeclarativeGFMTable([]string{"Article", "URL"}, rows))
			res := &DeclarativePostFetchResult{
				ExtractorID: extractorID,
				Title:       title,
				Description: desc,
				Markdown:    strings.Join(mdParts, "\n\n"),
				Links:       links,
				Records:     recs,
				Total:       wave2aIntPtr(totalItems),
				Returned:    wave2aIntPtr(len(recs)),
			}
			if truncated {
				res.Truncated = wave2aBoolPtr(true)
			}
			return res
		}
	}
	return nil
}

// #47 servicenow-kb
func runServiceNowKBHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	slice := ctx.rawHTML
	if len(slice) > wave2bHelpCenterMaxHTMLBytes {
		slice = slice[:wave2bHelpCenterMaxHTMLBytes]
	}
	lowerBase := strings.ToLower(ctx.baseURL)
	lowerPath := strings.ToLower(ctx.path)
	isSNHost := strings.HasSuffix(ctx.host, ".service-now.com")
	isSupportSNKB := ctx.host == "support.servicenow.com" &&
		(strings.HasPrefix(lowerPath, "/kb") || strings.Contains(lowerBase, "kb_view.do") || strings.Contains(lowerBase, "sysparm_article="))
	urlHit := strings.Contains(lowerBase, "kb_article_view") ||
		strings.Contains(lowerBase, "kb_article") ||
		strings.Contains(lowerBase, "kb_view.do") ||
		strings.Contains(lowerBase, "sysparm_article=") ||
		isSupportSNKB
	rawDomCandidate := strings.Contains(slice, `ng-app="sn.$sp"`) ||
		strings.Contains(slice, "hi-kb-article-content") ||
		strings.Contains(slice, "kb-article-content") ||
		strings.Contains(slice, `id="kb_article"`) ||
		strings.Contains(slice, `class="kb_article"`)
	techArticleOnSNHost := (isSNHost || isSupportSNKB) && strings.Contains(slice, `"TechArticle"`)
	if !urlHit && !rawDomCandidate && !techArticleOnSNHost {
		return nil
	}
	domMarkerHit := false
	snAppHit := false
	if rawDomCandidate {
		stripped := stripScriptsStylesNoscriptDeclHTML(slice)
		snAppHit = strings.Contains(stripped, `ng-app="sn.$sp"`)
		domMarkerHit = snAppHit ||
			strings.Contains(stripped, "hi-kb-article-content") ||
			strings.Contains(stripped, "kb-article-content") ||
			strings.Contains(stripped, `id="kb_article"`) ||
			strings.Contains(stripped, `class="kb_article"`)
	}
	markerHit := urlHit || domMarkerHit || techArticleOnSNHost
	if !markerHit {
		return nil
	}
	if ctx.getHelpCenterNeg() {
		return nil
	}
	lowerSlice := ctx.getLowerProbe512K()
	if strings.Contains(lowerSlice, "the article you are looking for") ||
		strings.Contains(lowerSlice, "article not found") ||
		strings.Contains(lowerSlice, "record not found") ||
		strings.Contains(lowerSlice, "external_logout_complete") {
		return nil
	}

	doc := ParseHTMLDoc(ctx.rawHTML, wave2bHelpCenterMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	ogTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:title"]`, "content"), 280)
	ogSite := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 160)
	pageTitle := extractHelpCenterDocTitle(doc)

	// 1. Primary: TechArticle JSON-LD (or Article JSON-LD when SN KB URL/DOM markers are present)
	ldTypes := []string{"TechArticle"}
	if urlHit || domMarkerHit {
		ldTypes = append(ldTypes, "Article")
	}
	lds := extractHelpCenterJSONLDArticles(ctx.rawHTML, ldTypes...)
	for _, ld := range lds {
		articleBodyRaw := jsonScalarToString(ld["articleBody"])
		if strings.TrimSpace(articleBodyRaw) == "" {
			continue
		}
		bodyMD, links := wave2aHTMLToMD(articleBodyRaw, ctx.baseURL, ctx.htmlToMD)
		if strings.TrimSpace(bodyMD) == "" {
			continue
		}
		headline := firstNonEmptyWave2a(wave2aPlain(ld["headline"], 280), wave2aPlain(ld["name"], 280))
		title := extractHelpCenterTitleFallback(headline, ogTitle, ogSite, pageTitle, ctx.baseURL)
		desc := wave2aPlain(ld["description"], 360)
		author := extractJSONLDAuthorName(ld["author"])
		pubDate := normalizeHelpCenterDate(firstNonEmptyWave2a(
			jsonScalarToString(ld["dateModified"]),
			jsonScalarToString(ld["datePublished"]),
		))
		keywords := normalizeHelpCenterKeywords(ld["keywords"])
		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if author != "" {
			mdParts = append(mdParts, "- **Author**: "+escapeDeclMarkdownBrackets(author))
		}
		if pubDate != "" {
			mdParts = append(mdParts, "- **Updated**: "+pubDate)
		}
		if len(keywords) > 0 {
			mdParts = append(mdParts, "- **Keywords**: "+escapeDeclMarkdownBrackets(strings.Join(keywords, ", ")))
		}
		mdParts = append(mdParts, bodyMD)
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         title,
			Description:   desc,
			Author:        author,
			PublishedTime: pubDate,
			Markdown:      strings.Join(mdParts, "\n\n"),
			Links:         links,
		}
	}

	// Reject generic "Knowledge Article View - Now Support Portal" soft-404 when no TechArticle JSON-LD exists
	if strings.HasPrefix(strings.ToLower(pageTitle), "knowledge article view") {
		return nil
	}

	// 2. Fallback: Classic / rendered ServiceNow KB DOM
	snSelectors := []string{".kb-article-content", "#kb_article", ".kb_article", "article.kb-article"}
	if urlHit || snAppHit {
		snSelectors = append(snSelectors, "article")
	}
	var bodyNode *HTMLNode
	for _, sel := range snSelectors {
		if cand := doc.First(sel); cand != nil {
			txt := strings.TrimSpace(cand.Text())
			lowTxt := strings.ToLower(txt)
			if txt != "" && lowTxt != "loading..." && lowTxt != "loading" && !strings.Contains(lowTxt, "not found") {
				if isHelpCenterErrorBodyNode(cand, sel == "article") {
					return nil
				}
				bodyNode = cand
				break
			}
		}
	}
	if bodyNode == nil {
		return nil
	}
	bodyHTML := serializeHTMLNodeExcluding(bodyNode, map[string]bool{"script": true, "style": true, "noscript": true}, nil)
	bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
	if strings.TrimSpace(bodyMD) == "" || strings.EqualFold(strings.TrimSpace(bodyMD), "loading...") {
		return nil
	}
	title := extractHelpCenterTitleFallback(
		firstNonEmptyWave2a(doc.Text(".kb-article-title"), doc.Text("h1")),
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

// salesforceHelpArticleBodyHTML rebuilds the full help.salesforce.com Knowledge article body (Description,
// Resolution, Additional Resources, ...) from the rendered <c-hc-knowledge-article> component: each
// `.article-headers` label becomes an <h2> and each `.article-content` section is kept in document order.
// Returns "" when the component (or any section content) is absent, e.g. on the unhydrated static shell.
func salesforceHelpArticleBodyHTML(doc *HTMLDoc) string {
	if doc == nil {
		return ""
	}
	host := doc.First("c-hc-knowledge-article")
	if host == nil {
		return ""
	}
	skip := map[string]bool{"script": true, "style": true, "noscript": true}
	var sb strings.Builder
	sections := 0
	for _, part := range host.Select(".article-headers, .article-content", 40) {
		if strings.Contains(" "+part.AttrOrEmpty("class")+" ", " article-headers ") {
			if label := SanitizeSchemaPlainField(part.Text(), 120); label != "" {
				sb.WriteString("<h2>" + html.EscapeString(label) + "</h2>")
			}
			continue
		}
		if inner := serializeHTMLNodeExcluding(part, skip, nil); strings.TrimSpace(inner) != "" {
			sb.WriteString("<div>" + inner + "</div>")
			sections++
		}
	}
	if sections == 0 {
		return ""
	}
	return sb.String()
}

// #48 salesforce-knowledge
func runSalesforceKnowledgeHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	slice := ctx.rawHTML
	if len(slice) > 200_000 {
		slice = slice[:200_000]
	}

	hostHit := strings.HasSuffix(ctx.host, ".force.com") ||
		strings.HasSuffix(ctx.host, ".my.site.com") ||
		ctx.host == "help.salesforce.com" ||
		ctx.host == "help.mulesoft.com"
	rawDomCandidate := strings.Contains(slice, "forceCommunity") ||
		strings.Contains(slice, "lightning-formatted-rich-text") ||
		strings.Contains(slice, "forceKnowledge") ||
		strings.Contains(slice, "selfServiceArticleLayout")
	siteforceTech := strings.Contains(slice, "siteforce:communityApp") && strings.Contains(slice, `"TechArticle"`)
	if !hostHit && !rawDomCandidate && !siteforceTech {
		return nil
	}
	domMarkerHit := false
	if rawDomCandidate && !hostHit {
		stripped := stripScriptsStylesNoscriptDeclHTML(slice)
		domMarkerHit = strings.Contains(stripped, "forceCommunity") ||
			strings.Contains(stripped, "lightning-formatted-rich-text") ||
			strings.Contains(stripped, "forceKnowledge") ||
			strings.Contains(stripped, "selfServiceArticleLayout")
	}
	if !hostHit && !domMarkerHit && !siteforceTech {
		return nil
	}
	if ctx.getHelpCenterNeg() {
		return nil
	}
	lowerSlice := ctx.getLowerProbe200K()

	// Reject JS/meta /s/login redirects and unhydrated Aura error shells; allow hydrated KB pages with a header /s/login nav link
	hasLoginRef := strings.Contains(lowerSlice, "/s/login") || strings.Contains(lowerSlice, "ec=302")
	hasRedirectShell := strings.Contains(lowerSlice, "window.location") ||
		strings.Contains(lowerSlice, "location.replace") ||
		strings.Contains(lowerSlice, "location.href") ||
		strings.Contains(lowerSlice, `http-equiv="refresh"`) ||
		strings.Contains(lowerSlice, `http-equiv='refresh'`)
	if (hasLoginRef && hasRedirectShell) ||
		(strings.Contains(lowerSlice, "sorry to interrupt") && strings.Contains(lowerSlice, "css error")) {
		return nil
	}

	doc := ParseHTMLDoc(ctx.rawHTML, wave2bHelpCenterMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	ogTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:title"]`, "content"), 280)
	ogSite := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 160)
	pageTitle := extractHelpCenterDocTitle(doc)

	// 1. TechArticle / Article JSON-LD (never match WebSite JSON-LD alone; if /s/login link is present, require TechArticle or Knowledge DOM)
	sfLDTypes := []string{"TechArticle"}
	if !hasLoginRef {
		sfLDTypes = append(sfLDTypes, "Article")
	}
	// help.salesforce.com renders the article inside the open shadow root of <c-hc-knowledge-article>
	// (flattened by the renderer); its TechArticle JSON-LD carries only a ~160-char truncated `description`.
	helpBodyHTML := salesforceHelpArticleBodyHTML(doc)
	lds := extractHelpCenterJSONLDArticles(ctx.rawHTML, sfLDTypes...)
	for _, ld := range lds {
		rawBody := jsonScalarToString(ld["articleBody"])
		if strings.TrimSpace(rawBody) == "" {
			rawBody = helpBodyHTML
		}
		if strings.TrimSpace(rawBody) == "" {
			rawBody = jsonScalarToString(ld["description"])
		}
		if strings.TrimSpace(rawBody) == "" {
			continue
		}
		bodyMD, links := wave2aHTMLToMD(rawBody, ctx.baseURL, ctx.htmlToMD)
		if strings.TrimSpace(bodyMD) == "" {
			continue
		}
		headline := firstNonEmptyWave2a(wave2aPlain(ld["headline"], 280), wave2aPlain(ld["name"], 280))
		title := extractHelpCenterTitleFallback(headline, ogTitle, ogSite, pageTitle, ctx.baseURL)
		author := extractJSONLDAuthorName(ld["author"])
		pubDate := normalizeHelpCenterDate(firstNonEmptyWave2a(
			jsonScalarToString(ld["dateModified"]),
			jsonScalarToString(ld["datePublished"]),
		))
		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if author != "" {
			mdParts = append(mdParts, "- **Author**: "+escapeDeclMarkdownBrackets(author))
		}
		if pubDate != "" {
			mdParts = append(mdParts, "- **Updated**: "+pubDate)
		}
		mdParts = append(mdParts, bodyMD)
		return &DeclarativePostFetchResult{
			ExtractorID:   extractorID,
			Title:         title,
			Author:        author,
			PublishedTime: pubDate,
			Markdown:      strings.Join(mdParts, "\n\n"),
			Links:         links,
		}
	}

	// 2. Hydrated Knowledge DOM
	sfSelectors := []string{
		".forceCommunityRichText",
		".uiOutputRichText",
		"lightning-formatted-rich-text",
		".selfServiceArticleLayout .article-content",
		".article-content",
		"article.kb-article",
	}
	if !hasLoginRef {
		sfSelectors = append(sfSelectors, "article")
	}
	var bodyNode *HTMLNode
	for _, sel := range sfSelectors {
		if cand := doc.First(sel); cand != nil {
			txt := strings.TrimSpace(cand.Text())
			lowTxt := strings.ToLower(txt)
			if txt != "" &&
				!strings.Contains(lowTxt, "sorry to interrupt") &&
				!strings.Contains(lowTxt, "css error") &&
				lowTxt != "loading" &&
				lowTxt != "loading..." {
				if isHelpCenterErrorBodyNode(cand, sel == "article") {
					return nil
				}
				bodyNode = cand
				break
			}
		}
	}
	if bodyNode == nil && helpBodyHTML == "" {
		return nil
	}
	bodyHTML := helpBodyHTML
	if bodyHTML == "" {
		bodyHTML = serializeHTMLNodeExcluding(bodyNode, map[string]bool{"script": true, "style": true, "noscript": true}, nil)
	}
	bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
	if strings.TrimSpace(bodyMD) == "" {
		return nil
	}
	title := extractHelpCenterTitleFallback(
		firstNonEmptyWave2a(doc.Text(".article-head h1"), doc.Text("h1")),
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

// #49 confluence-public (JSON + SSR HTML)
func formatConfluencePublicJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil || isWave2bJSONErrorObject(obj) {
		return nil, false
	}
	if msg := strings.ToLower(jsonScalarToString(obj["message"])); msg != "" &&
		(strings.Contains(msg, "notfoundexception") ||
			strings.Contains(msg, "forbidden") ||
			strings.Contains(msg, "cannot access confluence") ||
			strings.Contains(msg, "not permitted")) {
		return nil, false
	}

	title := wave2aPlain(obj["title"], 280)
	if title == "" {
		return nil, false
	}
	pageID := wave2aPlain(obj["id"], 64)
	status := strings.ToLower(wave2aPlain(obj["status"], 32))
	if status == "trashed" || status == "deleted" {
		return nil, false
	}

	var bodyHTML string
	for _, p := range []string{
		"body.view.value",
		"body.export_view.value",
		"body.styled_view.value",
		"body.storage.value",
	} {
		if raw := jsonScalarToString(getByDotPath(obj, p)); strings.TrimSpace(raw) != "" {
			bodyHTML = raw
			break
		}
	}

	spaceName := wave2aPlain(getByDotPath(obj, "space.name"), 140)
	spaceKey := wave2aPlain(getByDotPath(obj, "space.key"), 64)
	verNum := wave2aPlain(getByDotPath(obj, "version.number"), 32)
	if verNum != "" {
		if _, err := strconv.Atoi(verNum); err != nil {
			verNum = ""
		}
	}
	author := firstNonEmptyWave2a(
		wave2aPlain(getByDotPath(obj, "version.by.publicName"), 120),
		wave2aPlain(getByDotPath(obj, "version.by.displayName"), 120),
	)
	updated := normalizeHelpCenterDate(firstNonEmptyWave2a(
		jsonScalarToString(getByDotPath(obj, "version.when")),
		jsonScalarToString(getByDotPath(obj, "version.createdAt")),
		jsonScalarToString(obj["createdAt"]),
	))

	if strings.TrimSpace(bodyHTML) == "" {
		return nil, false
	}

	var ancestors []string
	if ancArr, okAnc := obj["ancestors"].([]any); okAnc {
		for _, a := range ancArr {
			if ao, okAO := a.(map[string]any); okAO {
				if at := wave2aPlain(ao["title"], 120); at != "" {
					ancestors = append(ancestors, at)
				}
			}
			if len(ancestors) >= 10 {
				break
			}
		}
	}

	bodyMD, links := wave2aHTMLToMD(bodyHTML, origURL, nil)
	if strings.TrimSpace(bodyMD) == "" {
		return nil, false
	}
	var mdParts []string
	mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
	if spaceName != "" || spaceKey != "" {
		spLabel := spaceName
		if spaceKey != "" && spaceName != "" {
			spLabel = spaceName + " (" + spaceKey + ")"
		} else if spLabel == "" {
			spLabel = spaceKey
		}
		mdParts = append(mdParts, "- **Space**: "+escapeDeclMarkdownBrackets(spLabel))
	}
	if len(ancestors) > 0 {
		mdParts = append(mdParts, "- **Path**: "+escapeDeclMarkdownBrackets(strings.Join(ancestors, " > ")))
	}
	if verNum != "" {
		mdParts = append(mdParts, "- **Version**: "+verNum)
	}
	if author != "" {
		mdParts = append(mdParts, "- **Author**: "+escapeDeclMarkdownBrackets(author))
	}
	if updated != "" {
		mdParts = append(mdParts, "- **Updated**: "+updated)
	}
	if bodyMD != "" {
		mdParts = append(mdParts, bodyMD)
	}

	rec := map[string]any{"source": "confluence-public", "title": title}
	if pageID != "" {
		rec["id"] = pageID
	}
	if spaceKey != "" {
		rec["spaceKey"] = spaceKey
	}
	if spaceName != "" {
		rec["spaceName"] = spaceName
	}
	if verNum != "" {
		rec["version"] = verNum
	}
	if updated != "" {
		rec["updatedAt"] = updated
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Author:        author,
		PublishedTime: updated,
		Markdown:      strings.Join(mdParts, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func runConfluencePublicHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	slice := ctx.rawHTML
	if len(slice) > wave2bHelpCenterMaxHTMLBytes {
		slice = slice[:wave2bHelpCenterMaxHTMLBytes]
	}
	lowerPath := strings.ToLower(ctx.path)
	hostHit := strings.HasSuffix(ctx.host, ".atlassian.net") && strings.Contains(lowerPath, "/wiki/")
	rawDomCandidate := strings.Contains(slice, "ajs-site-title") ||
		strings.Contains(slice, "confluence-base-url") ||
		strings.Contains(slice, "ak-renderer-document") ||
		strings.Contains(slice, "contentLayout2") ||
		strings.Contains(slice, "wiki-content")
	if !hostHit && !rawDomCandidate {
		return nil
	}
	var stripped string
	getStripped := func() string {
		if stripped == "" {
			// Strip large inline <style>/<script>/<noscript> so 2MB Atlassian SSR pages keep their article body.
			stripped = stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
		}
		return stripped
	}
	domMarkerHit := false
	if rawDomCandidate && !hostHit {
		s := getStripped()
		domMarkerHit = strings.Contains(s, "ajs-site-title") ||
			strings.Contains(s, "confluence-base-url") ||
			strings.Contains(s, "ak-renderer-document") ||
			strings.Contains(s, "contentLayout2") ||
			strings.Contains(s, "wiki-content")
	}
	if !hostHit && !domMarkerHit {
		return nil
	}
	if ctx.getHelpCenterNeg() {
		return nil
	}
	lowerSlice := ctx.getLowerProbe512K()
	if strings.Contains(lowerSlice, `id="login-form"`) ||
		strings.Contains(lowerSlice, "log in to atlassian") {
		return nil
	}

	doc := ParseHTMLDoc(getStripped(), wave2bHelpCenterMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	hasConfluenceBody := false
	for _, sel := range []string{".ak-renderer-document", ".wiki-content"} {
		if cand := doc.First(sel); cand != nil {
			if !isHelpCenterErrorBodyNode(cand, false) {
				hasConfluenceBody = true
				break
			}
		}
	}
	if !hasConfluenceBody && (strings.Contains(lowerSlice, "you don't have permission") || strings.Contains(lowerSlice, "not permitted")) {
		lowerStripped := asciiLowerExtractString(getStripped())
		if strings.Contains(lowerStripped, "you don't have permission") || strings.Contains(lowerStripped, "not permitted") {
			return nil
		}
	}
	pageMetaTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[name="ajs-page-title"]`, "content"), 280)
	if isHelpCenterNegativeTitleDeclHTML(pageMetaTitle) || isHelpCenterExactErrorHeading(pageMetaTitle) {
		return nil
	}
	siteMetaTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[name="ajs-site-title"]`, "content"), 160)
	spaceName := SanitizeSchemaPlainField(doc.AttrOf(`meta[name="ajs-space-name"]`, "content"), 140)
	spaceKey := SanitizeSchemaPlainField(doc.AttrOf(`meta[name="ajs-space-key"]`, "content"), 64)
	ogTitle := SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:title"]`, "content"), 280)
	pageTitle := extractHelpCenterDocTitle(doc)

	confSelectors := []string{".ak-renderer-document", ".wiki-content"}
	if hostHit || doc.First(`meta[name="ajs-site-title"], meta[name="confluence-base-url"], .contentLayout2`) != nil {
		confSelectors = append(confSelectors, "#main-content", "article", "main")
	} else {
		// On non-Atlassian hosts without Confluence meta/layout markers, never fall back to bare #main-content/article/main.
		if !hasConfluenceBody {
			return nil
		}
	}
	var bodyNode *HTMLNode
	for _, sel := range confSelectors {
		if cand := doc.First(sel); cand != nil && strings.TrimSpace(cand.Text()) != "" {
			bodyNode = cand
			break
		}
	}
	if bodyNode == nil || isHelpCenterErrorBodyNode(bodyNode, !hasConfluenceBody) {
		return nil
	}
	bodyHTML := serializeHTMLNodeExcluding(bodyNode, map[string]bool{"script": true, "style": true, "noscript": true}, nil)
	bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
	if strings.TrimSpace(bodyMD) == "" {
		return nil
	}
	title := extractHelpCenterTitleFallback(
		firstNonEmptyWave2a(pageMetaTitle, doc.Text("h1#title-text"), doc.Text("h1")),
		ogTitle,
		siteMetaTitle,
		pageTitle,
		ctx.baseURL,
	)
	var mdParts []string
	if title != "" {
		mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
	}
	if spaceName != "" || spaceKey != "" {
		spLabel := spaceName
		if spaceKey != "" && spaceName != "" {
			spLabel = spaceName + " (" + spaceKey + ")"
		} else if spLabel == "" {
			spLabel = spaceKey
		}
		mdParts = append(mdParts, "- **Space**: "+escapeDeclMarkdownBrackets(spLabel))
	}
	mdParts = append(mdParts, bodyMD)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(mdParts, "\n\n"),
		Links:       links,
	}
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
	if !ok || obj == nil || isWave2bJSONErrorObject(obj) {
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
