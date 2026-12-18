package extract

import (
	"encoding/json"
	"net/url"
	"strings"
)

// maxPageLinks and maxPageImages bound the links and images reported for one page.
const (
	maxPageLinks  = 250
	maxPageImages = 60
)

// htmlPage is one HTML document on its way to an ExtractedDocumentFull. Each step of ExtractHTMLDocumentFull reads the
// fields that earlier steps filled in.
type htmlPage struct {
	opts    FullExtractOptions
	baseURL string
	rawHTML string // the whole page
	html    string // the part of rawHTML that is read, without NULs or text that looks like a placeholder
	hasTags bool   // html holds at least one '<' and one '>'

	htmlPageMetadata
	md     string
	links  []string
	images []ImageInfo

	// What a reader for one kind of page found; nil or false when the page is another kind.
	preformatted    bool // the page is one <pre> block, and md already holds its text
	youTube         *YouTubeWatchMeta
	substack        *substackPreloadFullDocGo
	hackerNews      *hackerNewsPage
	site            *DeclarativePostFetchResult
	inertiaHydrated bool
	extractorID     string

	// Set by buildGenericBody.
	genericBuilt   bool
	noscriptChunks []string
	visibleHTML    string   // html without comments, scripts and other elements that show no text
	body           string   // the part of visibleHTML that became md
	bodyCode       []string // what the placeholders in body stand for
	primaryH1      string
}

// ExtractHTMLDocumentFull turns an HTML page into Markdown, plain text, metadata, links and images. Pages of a known
// kind have their own readers; every other page goes through buildGenericBody.
func ExtractHTMLDocumentFull(rawHTML string, opts FullExtractOptions) ExtractedDocumentFull {
	p := newHTMLPage(rawHTML, opts)
	if !opts.IsFragment && p.hasTags {
		metaHTML := p.html
		if opts.SkipUniversalExtractors {
			metaHTML = p.readPreformattedPage()
		}
		p.htmlPageMetadata = readHTMLPageMetadata(metaHTML, p.baseURL)
	}
	wholePage := !opts.IsFragment && opts.OnlyMainContent && len(opts.IncludeTags) == 0 && len(opts.ExcludeTags) == 0
	if wholePage && p.hasTags && !p.preformatted {
		p.detectKnownPage()
	}
	switch {
	case p.preformatted:
		// The text of the <pre> block is the page.
	case p.youTube != nil:
		p.useYouTubePage()
	case p.hackerNews != nil:
		p.useHackerNewsPage()
	case wholePage && p.hasTags:
		p.readWholePage()
	default:
		p.buildGenericBody()
	}
	return p.result()
}

func newHTMLPage(rawHTML string, opts FullExtractOptions) *htmlPage {
	p := &htmlPage{opts: opts, baseURL: strings.TrimSpace(opts.BaseURL), rawHTML: rawHTML}
	if !opts.IsFragment && isBgpHeNetBaseURLGo(p.baseURL) {
		p.rawHTML = trimBgpHeNetTruncatedHTMLGo(rawHTML)
	}
	p.html = dropReservedText(truncateUTF8SafeFullDocGo(p.rawHTML, maxHTMLScanCharsFullDocGo))
	p.hasTags = hasTagBrackets(p.html)
	return p
}

func hasTagBrackets(s string) bool {
	return strings.IndexByte(s, '<') >= 0 && strings.IndexByte(s, '>') >= 0
}

// dropReservedText removes NULs and breaks up the placeholders that stand for stashed code, so that a page cannot write
// one of its own. Removing them instead could join the text around them to a new one.
func dropReservedText(s string) string {
	if strings.IndexByte(s, 0) >= 0 {
		s = strings.ReplaceAll(s, "\x00", "")
	}
	s = strings.ReplaceAll(s, "@@EF", "@@ EF")
	return strings.ReplaceAll(s, "@@HNCODE_", "@@ HNCODE_")
}

// readPreformattedPage reads a page that is one <pre> block, and returns the HTML to read metadata from: the page
// without that block, or all of it when the page is of another kind.
func (p *htmlPage) readPreformattedPage() string {
	md, before, afterIdx, ok := extractPreOnlyDocumentFastPartsFullDocGo(p.html)
	if !ok {
		return p.html
	}
	p.preformatted = true
	p.md = md
	if afterIdx < len(p.html) {
		return before + p.html[afterIdx:]
	}
	return before
}

// detectKnownPage looks for YouTube, Substack and Hacker News pages and takes their metadata.
func (p *htmlPage) detectKnownPage() {
	p.youTube = ExtractYouTubeWatchMetadataFromHTML(p.html, p.baseURL)
	p.substack = extractSubstackPreloadDataFullDocGo(p.html)
	if s := p.substack; s != nil {
		if s.title != "" {
			p.title = s.title
		}
		setIfEmpty(&p.description, s.subtitle)
		setIfEmpty(&p.author, s.author)
		setIfEmpty(&p.publishedTime, s.publishedTime)
	}
	p.hackerNews = extractHackerNewsPage(p.html, p.baseURL)
	if hn := p.hackerNews; hn != nil {
		if hn.title != "" {
			p.title = hn.title
		}
		setIfEmpty(&p.author, hn.author)
		setIfEmpty(&p.publishedTime, hn.publishedTime)
	}
}

func setIfEmpty(dst *string, value string) {
	if *dst == "" {
		*dst = value
	}
}

func (p *htmlPage) useYouTubePage() {
	p.buildGenericBody() // for the links and images
	if p.youTube.Title != "" {
		p.title = p.youTube.Title
	}
	if p.youTube.Description != "" {
		p.description = truncateUTF8SafeFullDocGo(p.youTube.Description, 320)
	}
	p.md = p.youTube.Markdown
}

func (p *htmlPage) useHackerNewsPage() {
	p.buildGenericBody() // for the links and images
	p.md = p.hackerNews.markdown
	if len(p.hackerNews.links) > 0 {
		p.links = mergePageLinks(p.hackerNews.links, p.links)
	}
}

// mergePageLinks returns the links of both lists in order, without repeats, up to maxPageLinks.
func mergePageLinks(first, second []string) []string {
	merged := make([]string, 0, len(first)+len(second))
	seen := make(map[string]bool, len(first))
	for _, list := range [2][]string{first, second} {
		for _, l := range list {
			if !seen[l] && len(merged) < maxPageLinks {
				seen[l] = true
				merged = append(merged, l)
			}
		}
	}
	return merged
}

// readWholePage reads a page with the most specific reader that knows it, then repairs a result that is too short.
func (p *htmlPage) readWholePage() {
	if p.baseURL != "" && reGitHubIssueURLFullDocGo.MatchString(p.baseURL) {
		p.buildGenericBody()
		p.md = cleanGitHubIssueOrPRMarkdownFullDocGo(p.md)
	} else if !p.readWithSiteExtractor() {
		p.readKnownFormat()
	}
	if p.schema.articleBody != "" {
		p.rescueFromArticleBody()
	} else if len(p.noscriptChunks) > 0 {
		p.rescueFromNoscript()
	}
	p.rescueFromInertiaProps()
}

// readWithSiteExtractor runs the declarative site adapters and reports whether one of them knew the page.
func (p *htmlPage) readWithSiteExtractor() bool {
	if p.opts.SkipUniversalExtractors {
		return false
	}
	adapterHTML := p.html
	if len(p.rawHTML) > maxHTMLScanCharsFullDocGo {
		// Adapters read embedded state, which a large page may hold after the part that is read as text.
		adapterHTML = dropReservedText(truncateUTF8SafeFullDocGo(p.rawHTML, HardMaxHTMLDocChars))
	}
	genericMarkdown := func() string {
		p.buildGenericBody()
		return p.md
	}
	fragmentMarkdown := func(frag, fragBase string) (string, []string) {
		sub := ExtractHTMLDocumentFull(frag, FullExtractOptions{
			BaseURL:       fragBase,
			IncludeImages: p.opts.IncludeImages,
			IsFragment:    true,
		})
		return sub.Markdown, sub.Links
	}
	res, ok := ApplyDeclarativeHTMLExtractorLazy(adapterHTML, p.baseURL, "", genericMarkdown, true, fragmentMarkdown)
	if !ok || res == nil {
		return false
	}
	p.useSiteResult(res)
	return true
}

func (p *htmlPage) useSiteResult(res *DeclarativePostFetchResult) {
	p.site = res
	p.extractorID = res.ExtractorID
	p.md = res.Markdown
	if res.Title != "" {
		p.title = res.Title
	}
	setIfEmpty(&p.description, res.Description)
	setIfEmpty(&p.author, res.Author)
	setIfEmpty(&p.publishedTime, res.PublishedTime)

	if !p.genericBuilt && (!res.ReplaceLinks || p.opts.IncludeImages) {
		p.collectLinksAndImages(!res.ReplaceLinks, p.opts.IncludeImages)
	}
	if res.ReplaceLinks {
		p.links = append([]string(nil), res.Links[:min(len(res.Links), maxPageLinks)]...)
	} else if len(res.Links) > 0 {
		p.links = mergePageLinks(res.Links, p.links)
	}

	if p.opts.OnlyMainContent && len(p.md) <= maxThinSiteMarkdownBytes && !adapterOutputIsComplete(res.ExtractorID) {
		// The generic pass also sets the links and images; only its text is wanted here.
		siteMD, links, images := p.md, p.links, p.images
		p.buildGenericBody()
		p.md = appendPageTextToThinSiteMarkdown(siteMD, p.md)
		p.links, p.images = links, images
	}
}

// collectLinksAndImages fills links and images from the page without building its Markdown.
func (p *htmlPage) collectLinksAndImages(wantLinks, wantImages bool) {
	seenLinks := make(map[string]bool)
	seenImages := make(map[string]bool)
	skipTag := ""
	skipDepth := 0
	mask := buildTagFirstByteMaskFullDocGo("aints") // <a>, <img>, and the first letters of the skipped elements
	scanHTMLTagsFilteredSkippingRawTextFullDocGo(p.html, &mask, func(tag scannedTagFullDocGo) bool {
		name := tag.tagNameLower
		opens := !tag.isClosing && !tag.isSelfClosing && !voidHTMLTagsFullDocGo[name]
		if skipDepth > 0 {
			if name == skipTag {
				if tag.isClosing {
					skipDepth--
				} else if opens {
					skipDepth++
				}
			}
			return true
		}
		if opens && (name == "script" || name == "style" || name == "noscript" || name == "template" || name == "svg") {
			skipTag = name
			skipDepth = 1
			return true
		}
		if tag.isClosing {
			return true
		}
		if wantLinks && name == "a" && len(p.links) < maxPageLinks {
			if href := anchorURL(tag.attrs, p.baseURL); href != "" && !seenLinks[href] {
				seenLinks[href] = true
				p.links = append(p.links, href)
			}
		} else if wantImages && name == "img" && len(p.images) < maxPageImages {
			if img, ok := contentImage(tag.attrs, p.baseURL); ok && !seenImages[img.URL] {
				seenImages[img.URL] = true
				p.images = append(p.images, img)
			}
		}
		return (wantLinks && len(p.links) < maxPageLinks) || (wantImages && len(p.images) < maxPageImages)
	}, maxHTMLScanCharsFullDocGo, false)
}

// readKnownFormat reads the page and cleans it up with the rules for RFCs, Stack Exchange, MediaWiki or arXiv when it
// is one of those.
func (p *htmlPage) readKnownFormat() {
	var base *url.URL
	host := ""
	if p.baseURL != "" {
		if base, _ = url.Parse(p.baseURL); base != nil {
			host = strings.ToLower(base.Hostname())
		}
	}
	isRFC := host == "rfc-editor.org" || host == "www.rfc-editor.org" || host == "datatracker.ietf.org" ||
		(strings.Contains(p.html, `class="newpage"`) && strings.Contains(p.html, "[Page "))
	if isRFC && p.readRFC() {
		return
	}

	if md, ok := extractPreOnlyDocumentFastFullDocGo(p.html); ok {
		p.md = md
	} else {
		p.buildGenericBody()
	}
	switch {
	case isStackExchangeQuestion(p.html, host, base):
		if title, md, ok := extractStackExchangeHTMLFullDocGo(p.html, p.baseURL, p.opts.IncludeImages); ok {
			p.title = title
			p.md = md
			p.extractorID = "stackexchange-qa"
		}
	case isRFC:
		if md, ok := extractIETFRfcFullDocGo(p.html, p.md, p.title); ok {
			p.md = md
			p.extractorID = "ietf-rfc"
		}
	case isMediaWikiPage(p.html, host):
		if md := cleanMediaWikiMarkdownFullDocGo(p.md); md != "" {
			p.md = md
			p.extractorID = "mediawiki"
		}
	case p.baseURL != "" && reArxivAbsURLFullDocGo.MatchString(p.baseURL):
		p.md = cleanArxivAbstractMarkdownFullDocGo(p.md)
	}
}

func (p *htmlPage) readRFC() bool {
	title, md, links, ok := extractIETFRfcFastFullDocGo(p.html, p.title, p.baseURL)
	if !ok {
		return false
	}
	setIfEmpty(&p.title, title)
	p.md = md
	p.extractorID = "ietf-rfc"
	if len(links) > 0 {
		p.links = links
	}
	return true
}

func isStackExchangeQuestion(html, host string, base *url.URL) bool {
	if !reStackExHostFullDocGo.MatchString(host) &&
		!(strings.Contains(html, `id="question"`) && strings.Contains(html, `id="question-header"`)) {
		return false
	}
	return base == nil || strings.HasPrefix(base.Path, "/questions/") || strings.HasPrefix(base.Path, "/q/")
}

func isMediaWikiPage(html, host string) bool {
	if strings.HasSuffix(host, ".wikipedia.org") || host == "wiki.archlinux.org" {
		return true
	}
	head := asciiLowerExtractString(html[:min(len(html), 4000)])
	return strings.Contains(head, `content="mediawiki`) || strings.Contains(head, `content='mediawiki`)
}

// rescueFromArticleBody replaces a very short text with the schema.org articleBody when that one is much longer.
func (p *htmlPage) rescueFromArticleBody() {
	articleBody := p.schema.articleBody
	words := countTextWordsUpToFullDocGo(p.md, 30)
	if words >= 30 || countTextWordsFullDocGo(articleBody) <= max(words*2, 40) {
		return
	}
	var md string
	if strings.IndexByte(articleBody, '<') >= 0 {
		md = cleanInlineHTMLMarkdownProseFullDocGo(articleBody)
	} else {
		md = strings.TrimSpace(decodeMarkdownProseEntitiesPreservingLinksAndLtGo(articleBody))
	}
	if md == "" {
		return
	}
	if p.title != "" && !strings.HasPrefix(md, "# ") {
		md = "# " + p.title + "\n\n" + md
	}
	p.md = md
}

// rescueFromNoscript replaces a very short text with the <noscript> text when that one is much longer.
func (p *htmlPage) rescueFromNoscript() {
	words := countTextWordsUpToFullDocGo(p.md, 25)
	if words >= 25 {
		return
	}
	rescued := ExtractHTMLDocumentFull(strings.Join(p.noscriptChunks, "\n\n"), FullExtractOptions{
		BaseURL:       p.baseURL,
		IncludeImages: p.opts.IncludeImages,
	})
	if countTextWordsFullDocGo(rescued.Markdown) <= max(words*2, 35) {
		return
	}
	p.md = rescued.Markdown
	siteChoseLinks := p.site != nil && p.site.ReplaceLinks
	if len(p.links) == 0 && len(rescued.Links) > 0 && !siteChoseLinks {
		p.links = rescued.Links
	}
}

// rescueFromInertiaProps reads the page props that Inertia.js leaves in `data-page` when the page itself shows little
// text.
func (p *htmlPage) rescueFromInertiaProps() {
	if !strings.Contains(p.html, `data-page="{&quot;component&quot;`) && !strings.Contains(p.html, `data-page='{"component"`) {
		return
	}
	if countTextWordsUpToFullDocGo(p.md, 50) >= 50 {
		return
	}
	raw, ok := extractInertiaDataPageBytesGo(p.html)
	if !ok {
		return
	}
	var props map[string]any
	if err := json.Unmarshal(raw, &props); err != nil {
		return
	}
	doc := FormatInertiaPagePropsToMarkdown(props, p.baseURL)
	if doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return
	}
	p.md = doc.Markdown
	setIfEmpty(&p.title, doc.Title)
	setIfEmpty(&p.description, doc.Description)
	p.inertiaHydrated = true
}

// result sanitizes what the readers found and cuts out the requested slice of the Markdown.
func (p *htmlPage) result() ExtractedDocumentFull {
	md, text := p.sanitizedText()
	p.sanitizeMetadata()

	finalMD, totalChars, returnedChars := md, len(md), len(md)
	truncated := false
	var nextOffset *int
	if p.opts.Offset > 0 || p.opts.MaxChars > 0 {
		finalMD, totalChars, returnedChars, truncated, nextOffset = sliceMarkdownWithOffsetAndMaxCharsFullDocGo(
			md, p.opts.Offset, p.opts.MaxChars, p.opts.AllowPdfPageMarkers,
		)
	}

	authoritative := p.extractorID == "browser-addons-amo-cws"
	doc := ExtractedDocumentFull{
		Title:                 p.title,
		Description:           p.description,
		Author:                p.author,
		PublishedTime:         p.publishedTime,
		ModifiedTime:          p.modifiedTime,
		SiteName:              p.siteName,
		WordCount:             countTextWordsFullDocGo(finalMD),
		Language:              p.language,
		Favicon:               p.favicon,
		OGImage:               p.ogImage,
		CanonicalURL:          p.canonicalURL,
		MarkdownAlternateURL:  p.markdownAlternateURL,
		RobotsMeta:            p.robotsMeta,
		ExtractorID:           p.extractorID,
		UnhydratedCSRShell:    !p.opts.IsFragment && IsObviousUnhydratedCSRShell(p.html),
		Authoritative:         authoritative,
		SkipOverlayEnrichment: authoritative || IsDomainSpecificExtractorID(p.extractorID),
		InertiaHydrated:       p.inertiaHydrated,
		Markdown:              finalMD,
		RawSanitizedMarkdown:  md,
		Text:                  text,
		Links:                 p.links,
		Images:                p.images,
		Branding: BrandingProfile{
			Title:        p.title,
			Description:  p.description,
			CanonicalURL: p.canonicalURL,
			Favicon:      p.favicon,
			Logo:         p.logo,
			OGImage:      p.ogImage,
			ThemeColor:   p.themeColor,
			Colors:       p.colors,
			Fonts:        p.fonts,
		},
		StructuredData: p.structuredData,
		TotalChars:     totalChars,
		ReturnedChars:  returnedChars,
		Truncated:      truncated,
		NextOffset:     nextOffset,
	}
	if doc.Links == nil {
		doc.Links = []string{}
	}
	if doc.Images == nil {
		doc.Images = []ImageInfo{}
	}
	if p.site != nil {
		doc.Records = p.site.Records
		doc.Total = p.site.Total
		doc.Returned = p.site.Returned
		doc.NextCursor = p.site.NextCursor
		if p.site.Truncated != nil && *p.site.Truncated {
			doc.Truncated = true
		}
	}
	return doc
}

// sanitizedText returns the Markdown and the plain text of the page, both made safe to hand to a model.
func (p *htmlPage) sanitizedText() (md, text string) {
	wantText := !p.opts.IsFragment && !p.opts.SkipPlainText
	// A page that was not read from its visible HTML has no other plain text than its Markdown.
	textIsMarkdown := p.youTube != nil || p.inertiaHydrated || !p.genericBuilt || p.site != nil
	if wantText {
		switch {
		case p.youTube != nil:
			text = p.youTube.Markdown
		case p.hackerNews != nil:
			text = p.hackerNews.markdown
		case textIsMarkdown:
			text = p.md
		default:
			text = restoreInlineCode(restoreTasksAndCode(cleanPlainHTMLTextFullDocGo(p.body), p.bodyCode), p.bodyCode)
		}
	}
	md = p.md
	if p.opts.RedactPII {
		md = redactPIIMarkdownSafeFullDocGo(md)
		text = redactPIIMarkdownSafeFullDocGo(text)
	}
	md = SanitizeMarkdownWithOptions(md, p.baseURL, p.opts.AllowPdfPageMarkers)
	switch {
	case text == "":
	case textIsMarkdown:
		text = md
	default:
		text = stripInvisibleSmugglingCharsGo(text)
		text = neutralizeAllUnsafeMarkdownLinksLinearGo(text)
		text = escapeUnsafeTextOpenersGo(text)
	}
	return md, text
}

func (p *htmlPage) sanitizeMetadata() {
	if p.opts.RedactPII {
		for _, field := range []*string{&p.title, &p.description, &p.author, &p.siteName} {
			*field = redactPIIMarkdownSafeFullDocGo(*field)
		}
	}
	p.title = SanitizeScrapedMetadataField(p.title, 512)
	p.description = SanitizeScrapedMetadataField(p.description, 2000)
	p.author = SanitizeScrapedMetadataField(p.author, 256)
	p.siteName = SanitizeScrapedMetadataField(p.siteName, 256)
	p.robotsMeta = SanitizeScrapedMetadataField(p.robotsMeta, 256)
	p.publishedTime = SanitizeScrapedTimestampField(p.publishedTime, 128)
	p.modifiedTime = SanitizeScrapedTimestampField(p.modifiedTime, 128)
}
