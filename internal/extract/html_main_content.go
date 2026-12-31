package extract

import (
	"slices"
	"strings"
)

// buildGenericBody reads the page without knowing what kind it is: it drops what shows no text, keeps the main content
// and writes it as Markdown. It runs at most once, and only for pages whose own reader wants it.
func (p *htmlPage) buildGenericBody() {
	if p.genericBuilt {
		return
	}
	p.genericBuilt = true
	p.visibleHTML = p.dropInvisibleElements()
	p.body = p.visibleHTML
	mainOnly := p.opts.OnlyMainContent && len(p.opts.IncludeTags) == 0
	if mainOnly {
		p.body = stripHackerNewsChrome(p.body, p.baseURL)
		p.primaryH1 = primaryHeading(p.body, p.baseURL)
	}

	hasTags := hasTagBrackets(p.body)
	isPostBody := false
	if hasTags {
		isPostBody = p.selectContent()
	}
	if !p.opts.OnlyMainContent || len(p.opts.IncludeTags) > 0 {
		if p.opts.IsFragment || p.opts.StripHiddenSubtrees {
			p.body = stripFullDocHiddenAndChromeSubtrees(p.body)
		}
		p.body = dropSelfLinksAndChromeButtons(p.body, p.opts.IsFragment)
	}

	w := &htmlMarkdownWriter{baseURL: p.baseURL, includeImages: p.opts.IncludeImages}
	if hasTags {
		p.body = standardizeHTMLElements(p.body, w.stashCode, w.stashInline)
		p.bodyCode = slices.Clone(w.stash)
		p.collectBodyLinks(isPostBody)
		if p.opts.IncludeImages {
			p.images = contentImages(p.body, p.baseURL)
		}
		p.md = w.write(p.body)
	} else {
		p.md = p.body
	}
	p.md = w.finish(p.md)

	if mainOnly {
		p.md = dropLeadingPageChrome(p.md, p.baseURL)
		if p.primaryH1 != "" && p.youTube == nil && p.hackerNews == nil && p.md != "" && firstH1Offset(p.md) < 0 {
			p.md = "# " + p.primaryH1 + "\n\n" + p.md
		}
	}
}

// dropInvisibleElements returns the page without comments, scripts, styles and the like. Math in <script> elements,
// images in <noscript> and embedded videos and posts are kept as text, and longer <noscript> texts go to
// noscriptChunks.
func (p *htmlPage) dropInvisibleElements() string {
	html := stripHTMLCommentsLinear(p.html, maxHTMLScanChars)
	if !p.hasTags {
		return html
	}
	if strings.Contains(html, "<?") {
		html = reBogusComment.ReplaceAllString(html, "")
	}
	if indexFoldASCIIExtract(html, "math/tex") >= 0 {
		html = replaceHTMLTagBlocksLinear(html, "script", mathScriptToTeX, maxHTMLScanChars)
	}
	// Keep accessible multi-word diagram descriptions from <svg role="img" aria-label="..."> (deduplicating
	// responsive pairs) before stripping remaining SVG/script/style blocks.
	if indexFoldASCIIExtract(html, "<svg") >= 0 && indexFoldASCIIExtract(html, "aria-label") >= 0 {
		lastSVGCaption := ""
		html = replaceHTMLTagBlocksLinear(html, "svg", func(full, attrs, _ string) string {
			if c := svgAccessibleDiagramCaption(attrs, &lastSVGCaption); c != "" {
				return c
			}
			return full
		}, maxHTMLScanChars)
	}
	// The big blocks go first, so that the searches below do not read megabytes of script.
	html = stripHTMLTagsLinear(html, []string{
		"head", "svg", "template", "canvas",
		"include-fragment", "details-dialog", "details-menu", "tool-tip", "clipboard-copy",
		"script", "style",
	}, "", maxHTMLScanChars)
	if indexFoldASCIIExtract(html, "<noscript") >= 0 {
		html = replaceHTMLTagBlocksLinear(html, "noscript", func(_, _, inner string) string {
			return p.readNoscript(strings.TrimSpace(inner))
		}, maxHTMLScanChars)
	}
	if indexFoldASCIIExtract(html, "<iframe") >= 0 {
		html = replaceHTMLTagBlocksLinear(html, "iframe", func(_, attrs, _ string) string {
			return embedToMarkdownLink(attrs)
		}, maxHTMLScanChars)
	}
	return html
}

// svgAccessibleDiagramCaption preserves a multi-word accessible `aria-label` description from an inline
// `<svg role="img">` diagram (>= 6 words), deduplicating consecutive identical labels used by responsive
// wide/tall SVG pairs, and strips all other SVG markup including raw `<text>` labels.
func svgAccessibleDiagramCaption(attrStr string, lastCaption *string) string {
	attrs := parseTagAttrs(attrStr)
	if strings.EqualFold(strings.TrimSpace(attrs["aria-hidden"]), "true") {
		return ""
	}
	if !strings.EqualFold(strings.TrimSpace(attrs["role"]), "img") {
		return ""
	}
	caption := strings.Join(strings.Fields(decodeHTMLEntitiesSafeDOM(strings.TrimSpace(attrs["aria-label"]))), " ")
	if caption == "" || countTextWords(caption) < 6 {
		return ""
	}
	if lastCaption != nil {
		if caption == *lastCaption {
			return ""
		}
		*lastCaption = caption
	}
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(caption)
	return "<p>" + esc + "</p>"
}

// mathScriptToTeX keeps the formula of a MathJax `<script type="math/tex">` and drops every other script.
func mathScriptToTeX(_, attrs, inner string) string {
	attrs = asciiLowerExtractString(attrs)
	if !strings.Contains(attrs, "math/tex") {
		return ""
	}
	tex := normalizeLatexSource(inner)
	if tex == "" {
		return ""
	}
	return markdownMath(tex, strings.Contains(attrs, "mode=display") || strings.Contains(attrs, "mode = display"))
}

func markdownMath(tex string, isBlock bool) string {
	if isBlock {
		return "\n\n$$\n" + tex + "\n$$\n\n"
	}
	return "$" + strings.Join(strings.Fields(tex), " ") + "$"
}

// readNoscript returns the content of a <noscript> that is one image: the image that a script would load. A text of 35
// words or more is kept aside as a fallback for a page that shows little else.
func (p *htmlPage) readNoscript(inner string) string {
	isSingleImage := false
	scanHTMLTagsLinear(inner, func(tag scannedTag) bool {
		isSingleImage = tag.index == 0 && tag.end == len(inner) && !tag.isClosing && tag.tagNameLower == "img"
		return false
	}, 4096, false)
	if isSingleImage {
		return inner
	}
	if countHTMLWords(inner) >= 35 {
		p.noscriptChunks = append(p.noscriptChunks, inner)
	}
	return ""
}

func countHTMLWords(html string) int {
	return countTextWords(stripHTMLTagsQuoteAwareLinear(html, " ", maxHTMLScanChars))
}

// embedToMarkdownLink links to the video or post that an <iframe> shows; other frames are dropped.
func embedToMarkdownLink(attrStr string) string {
	attrs := parseTagAttrs(attrStr)
	src := attrs["src"]
	if src == "" {
		src = attrs["data-src"]
	}
	if src == "" {
		return ""
	}
	if m := reYouTubeEmbed.FindStringSubmatch(src); len(m) >= 2 {
		return "\n\n[Embedded YouTube Video](https://www.youtube.com/watch?v=" + m[1] + ")\n\n"
	}
	if m := reTwitterDirect.FindStringSubmatch(src); len(m) >= 3 {
		return "\n\n[Embedded Post](https://x.com/" + m[1] + "/status/" + m[2] + ")\n\n"
	}
	if m := reTwitterWidget.FindStringSubmatch(src); len(m) >= 2 {
		return "\n\n[Embedded Post](https://x.com/i/status/" + m[1] + ")\n\n"
	}
	return ""
}

// primaryHeading returns the text of the first <h1> that is not the name of the site, or else of the first <h1>.
func primaryHeading(html, baseURL string) string {
	if indexFoldASCIIExtract(html, "<h1") < 0 {
		return ""
	}
	heading := ""
	headingIsSiteName := false
	html = stripHTMLTagsLinear(html, []string{"nav", "footer", "aside", "dialog", "menu"}, "", maxHTMLScanChars)
	replacePairedHTMLElementsLinear(html, []string{"h1"}, func(_, _, _, inner string) string {
		if heading != "" && !headingIsSiteName {
			return ""
		}
		isSiteName := isSiteNameHeading(inner, baseURL)
		if heading != "" && isSiteName {
			return ""
		}
		inner = replacePairedHTMLElementsLinear(inner, []string{"span", "a"}, func(full, tag, attrs, inner string) string {
			if tag == "span" && isWikiEditLink(attrs) {
				return ""
			}
			if tag == "a" && isWikiRedLink(attrs) {
				return inner
			}
			if tag == "a" && (isSelfLink(attrs) || isPermalinkSymbol(cleanInlineHTML(inner))) {
				return ""
			}
			return full
		}, 2048, 2048)
		if text := cleanHeadingPermalinks(cleanInlineHTMLMarkdownProse(inner)); text != "" {
			heading, headingIsSiteName = text, isSiteName
		}
		return ""
	}, maxHTMLScanChars, 2048)
	return heading
}

func isPermalinkSymbol(label string) bool {
	return label == "¶" || label == "§" || label == "#"
}

// isWikiEditLink reports whether the attributes are those of a MediaWiki "[edit]" link.
func isWikiEditLink(attrs string) bool {
	return hasClassToken(attrs, "mw-editsection") ||
		hasClassToken(attrs, "mw-editsection-bracket") ||
		hasClassToken(attrs, "mw-editsection-divider")
}

// isWikiRedLink reports whether an <a> tag is a MediaWiki redlink to a not-yet-written article
// (action=edit&redlink=1 or class="new" with action=edit), whose visible anchor text belongs to the sentence.
func isWikiRedLink(attrs string) bool {
	low := asciiLowerExtractString(attrs)
	return strings.Contains(low, "redlink=1") || (hasClassToken(attrs, "new") && strings.Contains(low, "action=edit"))
}

// isSelfLink reports whether the attributes are those of an edit link or of a heading's link to itself.
func isSelfLink(attrs string) bool {
	if isWikiRedLink(attrs) {
		return false
	}
	return strings.Contains(asciiLowerExtractString(attrs), "action=edit") ||
		hasClassToken(attrs, "pilcrow") ||
		hasClassToken(attrs, "headerlink") ||
		hasClassToken(attrs, "doc-anchor")
}

// selectContent narrows body to the content that the options ask for. It reports whether body is now only the text of a
// post, without the links around it.
func (p *htmlPage) selectContent() (isPostBody bool) {
	includeTags, excludeTags := p.opts.IncludeTags, p.opts.ExcludeTags
	switch {
	case len(includeTags) > 0:
		p.body = applyIncludeAndExcludeTagSelectors(p.body, includeTags, excludeTags)
	case p.opts.OnlyMainContent:
		p.body, isPostBody = p.mainContent(dropPageRegions(p.body, "nav", "footer", "aside", "dialog", "menu"))
		if len(excludeTags) > 0 {
			p.body = applyIncludeAndExcludeTagSelectors(p.body, nil, excludeTags)
		}
		p.body = stripFullDocHiddenAndChromeSubtrees(p.body)
		p.body = dropPageRegions(p.body, "nav", "footer", "aside")
		p.body = dropPageControls(p.body)
		p.body = pruneHighLinkDensityBlocks(p.body)
	case len(excludeTags) > 0:
		p.body = applyIncludeAndExcludeTagSelectors(p.body, nil, excludeTags)
	}
	return isPostBody
}

func dropPageRegions(html string, tags ...string) string {
	for _, tag := range tags {
		if indexFoldASCIIExtract(html, "<"+tag) >= 0 {
			return stripHTMLTagsLinear(html, tags, "", maxHTMLScanChars)
		}
	}
	return html
}

// mainContent picks the element that holds the main content, from the most specific marker to the least.
func (p *htmlPage) mainContent(html string) (content string, isPostBody bool) {
	articles, markdownBodies := articleContents(html)
	isGitHubIssue := p.baseURL != "" && reGitHubIssueURL.MatchString(p.baseURL)
	if joined := strings.Join(markdownBodies, "\n\n<hr/>\n\n"); !isGitHubIssue && trimmedLen(joined) >= 32 {
		return joined, true
	}
	if post, ok := p.substackPost(html); ok {
		return post, true
	}
	main := mainElementContent(html)
	if p.substack != nil && p.substack.bodyHTML != "" && (main == "" || countHTMLWords(main) < 40) {
		return p.substack.bodyHTML, true
	}
	if trimmedLen(main) >= 32 {
		return main, false
	}
	if joined := strings.Join(articles, "\n\n"); trimmedLen(joined) >= 32 && !articlesMissPageText(joined, html) {
		return joined, false
	}
	if indexFoldASCIIExtract(html, "role") >= 0 {
		if main, ok := extractBalancedRoleMainHTML(html); ok && trimmedLen(main) >= 32 {
			return main, false
		}
	}
	if indexFoldASCIIExtract(html, "id=") >= 0 {
		if main, ok := extractBalancedMainIDHTML(html); ok && trimmedLen(main) >= 32 {
			return main, false
		}
	}
	return dropPageRegions(html, "header"), false
}

func trimmedLen(s string) int { return len(strings.TrimSpace(s)) }

// articleContents returns the content of every <article>, and of those that GitHub marks as rendered Markdown.
func articleContents(html string) (articles, markdownBodies []string) {
	if indexFoldASCIIExtract(html, "<article") < 0 {
		return nil, nil
	}
	replacePairedHTMLElementsLinear(html, []string{"article"}, func(_, _, attrs, inner string) string {
		articles = append(articles, inner)
		if hasClassToken(attrs, "markdown-body") {
			markdownBodies = append(markdownBodies, inner)
		}
		return ""
	}, maxHTMLScanChars, maxHTMLScanChars)
	return articles, markdownBodies
}

func (p *htmlPage) substackPost(html string) (string, bool) {
	if !containsAnyFoldASCIIExtract(html, "body markup", "markup body") || !strings.Contains(html, "markup") {
		return "", false
	}
	post := applyIncludeAndExcludeTagSelectors(html, []string{".markup"}, nil)
	return post, trimmedLen(post) >= 64
}

// mainElementContent returns what stands between the first <main> and the last </main>.
func mainElementContent(html string) string {
	if indexFoldASCIIExtract(html, "<main") < 0 {
		return ""
	}
	start, end := -1, -1
	scanHTMLTagsLinear(html, func(tag scannedTag) bool {
		if tag.tagNameLower != "main" {
			return true
		}
		if !tag.isClosing && !tag.isSelfClosing && start < 0 {
			start = tag.end
		} else if tag.isClosing && start >= 0 {
			end = tag.index
		}
		return true
	}, maxHTMLScanChars, false)
	if start < 0 || end <= start {
		return ""
	}
	return html[start:end]
}

// dropPageControls removes the parts of the main content that operate the page instead of telling something.
func dropPageControls(html string) string {
	return replacePairedHTMLElementsLinear(html, []string{"span", "a", "label", "ul", "form", "button", "details"}, func(full, tag, attrs, inner string) string {
		if tag == "a" && isWikiRedLink(attrs) {
			return inner
		}
		if isPageControl(tag, attrs, inner) {
			return ""
		}
		return full
	}, maxHTMLScanChars, maxHTMLScanChars)
}

func isPageControl(tag, attrs, inner string) bool {
	switch tag {
	case "span":
		return isWikiEditLink(attrs)
	case "a":
		return isSelfLinkAnchor(attrs, inner) ||
			strings.Contains(asciiLowerExtractString(attrs), "https://www.wikidata.org/wiki/special:entitypage/")
	case "label":
		return hasClassToken(attrs, "p-lang-btn-label")
	case "ul":
		return strings.Count(asciiLowerExtractString(inner), "interlanguage-link") >= 3
	case "form":
		return reFeedbackForm.MatchString(inner)
	case "button":
		return isChromeButton(inner)
	case "details":
		return isLinkMenu(inner)
	}
	return false
}

func isSelfLinkAnchor(attrs, inner string) bool {
	if isSelfLink(attrs) {
		return true
	}
	label := cleanInlineHTML(inner)
	return label == "¶" || label == "[¶]"
}

func isChromeButton(inner string) bool {
	return reChromeButton.MatchString(cleanInlineHTML(inner))
}

// isLinkMenu reports whether the content of a <details> is four or more links with little text around them.
func isLinkMenu(inner string) bool {
	if strings.Count(asciiLowerExtractString(inner), "<a") < 4 {
		return false
	}
	withoutLinks := replacePairedHTMLElementsLinear(inner, []string{"a"}, func(_, _, _, _ string) string {
		return " "
	}, 16384, 4096)
	return len(cleanInlineHTML(withoutLinks)) < 120
}

// dropSelfLinksAndChromeButtons is the light clean-up for pages that are read whole, and for fragments.
func dropSelfLinksAndChromeButtons(html string, isFragment bool) string {
	return replacePairedHTMLElementsLinear(html, []string{"span", "a", "button"}, func(full, tag, attrs, inner string) string {
		if tag == "a" && isWikiRedLink(attrs) {
			return inner
		}
		if (tag == "span" && isWikiEditLink(attrs)) ||
			(tag == "a" && isSelfLinkAnchor(attrs, inner)) ||
			(tag == "button" && isFragment && isChromeButton(inner)) {
			return ""
		}
		return full
	}, maxHTMLScanChars, maxHTMLScanChars)
}

// collectBodyLinks takes the links of body. When there are none, or body is only the text of a post, the links of the
// rest of the page follow.
func (p *htmlPage) collectBodyLinks(isPostBody bool) {
	p.links = anchorURLs(p.body, p.baseURL)
	if !p.opts.OnlyMainContent || (len(p.links) > 0 && !isPostBody) {
		return
	}
	seen := make(map[string]bool, len(p.links))
	for _, l := range p.links {
		seen[l] = true
	}
	for _, l := range anchorURLs(p.visibleHTML, p.baseURL) {
		if !seen[l] {
			seen[l] = true
			p.links = append(p.links, l)
			if len(p.links) >= maxPageLinks {
				break
			}
		}
	}
}

func anchorURLs(html, baseURL string) []string {
	urls := make([]string, 0)
	seen := make(map[string]bool)
	replacePairedHTMLElementsLinear(html, []string{"a"}, func(_, _, attrs, _ string) string {
		if len(urls) >= maxPageLinks {
			return ""
		}
		if u := anchorURL(attrs, baseURL); u != "" && !seen[u] {
			seen[u] = true
			urls = append(urls, u)
		}
		return ""
	}, maxHTMLScanChars, 16384)
	return urls
}

// anchorURL resolves the href of an <a> without its fragment; "" when it is not a web address.
func anchorURL(attrs, baseURL string) string {
	return resolveHTTPSHref(parseTagAttrs(attrs)["href"], baseURL, false)
}

func contentImages(html, baseURL string) []ImageInfo {
	if indexFoldASCIIExtract(html, "<img") < 0 {
		return nil
	}
	var images []ImageInfo
	seen := make(map[string]bool)
	scanHTMLTagsLinear(html, func(tag scannedTag) bool {
		if tag.isClosing || tag.tagNameLower != "img" {
			return true
		}
		if img, ok := contentImage(tag.attrs, baseURL); ok && !seen[img.URL] {
			seen[img.URL] = true
			images = append(images, img)
		}
		return len(images) < maxPageImages
	}, maxHTMLScanChars, false)
	return images
}

// contentImage returns the image that an <img> shows, also when a script would load it later. Decorative images do not
// count.
func contentImage(attrStr, baseURL string) (ImageInfo, bool) {
	attrs := parseTagAttrs(attrStr)
	src := attrs["src"]
	if isLazyPlaceholderImageURL(src) {
		src = ""
	}
	for _, candidate := range []string{
		attrs["data-src"],
		attrs["data-lazy-src"],
		attrs["data-original"],
		ExtractLargestURLFromSrcset(firstNonEmptyString(attrs["srcset"], attrs["data-srcset"], attrs["data-lazy-srcset"])),
		attrs["src"],
	} {
		if src != "" {
			break
		}
		src = candidate
	}
	imageURL := resolveHTTPSHref(src, baseURL, false)
	if imageURL == "" || isDecorativeOrTinyImage(attrs, imageURL) {
		return ImageInfo{}, false
	}
	return ImageInfo{URL: imageURL, Alt: strings.TrimSpace(attrs["alt"])}, true
}
