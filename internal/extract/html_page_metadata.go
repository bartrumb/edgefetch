package extract

import (
	"net/url"
	"strings"
)

// htmlPageMetadata is what the head of a page, its JSON-LD and its first <time> and logo say about it.
type htmlPageMetadata struct {
	title, description, siteName string
	author                       string
	publishedTime, modifiedTime  string
	language                     string
	canonicalURL                 string
	markdownAlternateURL         string
	robotsMeta                   string
	favicon, logo, ogImage       string
	themeColor                   string
	colors, fonts                []string

	structuredData []map[string]any
	schema         schemaMetaResult
}

func readHTMLPageMetadata(html, baseURL string) htmlPageMetadata {
	r := pageMetadataReader{baseURL: baseURL, faviconRank: 2}
	if hasJSONLDScript(html) {
		r.structuredData = flattenJsonLdEntities(html)
		r.schema = extractSchemaMetadataAndBody(r.structuredData, baseURL)
	}
	if t := documentTitle(html); !isPlaceholderMetaValue(t) {
		r.title = t
	}
	r.scan(html)
	r.fillGaps()
	r.colors, r.fonts = extractStyleSignals(html)
	if r.markdownAlternateURL == "" && strings.Contains(html, "available as Markdown at") {
		if m := reCommentCompanion.FindStringSubmatch(html); len(m) >= 2 {
			r.markdownAlternateURL = resolveHTTPSHref(m[1], baseURL, false)
		}
	}
	return r.htmlPageMetadata
}

// ExtractHTMLMarkdownAlternateURL scans the HTML <head> (or first 64 KiB) for a
// `<link rel="alternate" type="text/markdown|application/markdown" href="...">` or
// companion comment and resolves it against baseURL as an HTTPS URL.
func ExtractHTMLMarkdownAlternateURL(html, baseURL string) string {
	head := html
	if idx := indexFoldASCIIExtract(head, "</head>"); idx >= 0 {
		head = head[:idx+len("</head>")]
	}
	if len(head) > 64<<10 {
		head = head[:64<<10]
	}
	r := pageMetadataReader{baseURL: baseURL, faviconRank: 2}
	r.scan(head)
	if r.markdownAlternateURL == "" && strings.Contains(head, "available as Markdown at") {
		if m := reCommentCompanion.FindStringSubmatch(head); len(m) >= 2 {
			r.markdownAlternateURL = resolveHTTPSHref(m[1], baseURL, false)
		}
	}
	return r.markdownAlternateURL
}

func hasJSONLDScript(html string) bool {
	if indexFoldASCIIExtract(html, "ld+json") >= 0 {
		return true
	}
	return strings.Contains(html, "&#") &&
		(indexFoldASCIIExtract(html, "ld&#x2b;json") >= 0 || indexFoldASCIIExtract(html, "ld&#43;json") >= 0)
}

// documentTitle returns the text of the first <title> outside an <svg>: the title of an icon is not the page title.
func documentTitle(html string) string {
	if indexFoldASCIIExtract(html, "<title") < 0 {
		return ""
	}
	title := ""
	inSVG := false
	scanHTMLTagsSkippingRawTextLinear(html, func(tag scannedTag) bool {
		if tag.tagNameLower == "svg" {
			inSVG = !tag.isClosing && !tag.isSelfClosing
			return true
		}
		if inSVG || tag.isClosing || tag.isDeclaration || tag.tagNameLower != "title" {
			return true
		}
		if tag.isSelfClosing {
			return false
		}
		closePos := findNextValidCloseTagFold(html, "</title", tag.end)
		if closePos >= tag.end && closePos-tag.end <= 4096 {
			title = cleanInlineHTML(html[tag.end:closePos])
		}
		return false
	}, maxHTMLScanChars, false)
	return title
}

// pageMetadataReader collects metadata from tags in page order. The first value of a field wins.
type pageMetadataReader struct {
	htmlPageMetadata
	baseURL         string
	faviconRank     int // rank of the favicon so far; lower is better
	citationAuthors []string
	firstDatetime   string // of the first <time datetime>
}

// scan reads the metadata tags. Behind the head of a large page only a <time>, a <relative-time> or a logo <img>
// matters, so there it looks at fewer tags and stops as soon as it has a time and a logo.
func (r *pageMetadataReader) scan(html string) {
	if lastGt := strings.LastIndexByte(html, '>'); lastGt >= 0 {
		html = html[:lastGt+1]
	}
	if !containsAnyFoldASCIIExtract(html, "<html", "<meta", "<link", "<time", "<relative-time", "<img") {
		return
	}
	headMask := buildTagFirstByteMask("hmltri")
	headEnd := -1
	if len(html) > 64*1024 {
		headEnd = indexFoldASCIIExtract(html[:min(len(html), 256*1024)], "</head")
	}
	if headEnd <= 0 {
		scanHTMLTagsFilteredSkippingRawText(html, &headMask, r.onTag, maxHTMLScanChars, false)
		return
	}
	scanHTMLTagsFilteredSkippingRawText(html[:headEnd], &headMask, r.onTag, maxHTMLScanChars, false)
	if r.firstDatetime != "" && r.logo != "" {
		return
	}
	bodyMask := buildTagFirstByteMask("tri")
	scanHTMLTagsFilteredSkippingRawText(html[headEnd:], &bodyMask, func(tag scannedTag) bool {
		r.onTag(tag)
		return r.firstDatetime == "" || r.logo == ""
	}, maxHTMLScanChars, false)
}

func (r *pageMetadataReader) onTag(tag scannedTag) bool {
	if tag.isClosing || tag.isDeclaration {
		return true
	}
	switch tag.tagNameLower {
	case "html":
		if r.language == "" {
			r.language = sanitizeHTMLLangAttr(parseTagAttrs(tag.attrs)["lang"])
		}
	case "meta":
		r.onMeta(parseTagAttrs(tag.attrs))
	case "link":
		r.onLink(parseTagAttrs(tag.attrs))
	case "time", "relative-time":
		if r.firstDatetime == "" {
			r.firstDatetime = strings.TrimSpace(parseTagAttrs(tag.attrs)["datetime"])
		}
	case "img":
		if r.logo == "" {
			r.onImage(parseTagAttrs(tag.attrs))
		}
	}
	return true
}

func (r *pageMetadataReader) onMeta(attrs map[string]string) {
	key := attrs["name"]
	if key == "" {
		key = attrs["property"]
	}
	content := strings.TrimSpace(attrs["content"])
	if content == "" || isPlaceholderMetaValue(content) {
		return
	}
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "description", "og:description":
		setIfEmpty(&r.description, content)
	case "og:title":
		setIfEmpty(&r.title, content)
	case "og:image", "twitter:image":
		if r.ogImage == "" {
			r.ogImage = resolveHTTPSHref(content, r.baseURL, false)
		}
	case "theme-color":
		setIfEmpty(&r.themeColor, content)
	case "og:site_name", "application-name":
		setIfEmpty(&r.siteName, content)
	case "robots", "googlebot":
		setIfEmpty(&r.robotsMeta, content)
	case "author", "article:author", "sailthru.author", "byl":
		if r.author == "" && !hasPrefixFoldASCIIFullDoc(content, "http://") && !hasPrefixFoldASCIIFullDoc(content, "https://") {
			if name := cleanAuthorMetaString(content); !isPlaceholderMetaValue(name) {
				r.author = name
			}
		}
	case "citation_author", "dc.creator":
		if len(r.citationAuthors) < 10 {
			if name := cleanAuthorMetaString(content); name != "" {
				r.citationAuthors = append(r.citationAuthors, name)
			}
		}
	case "article:published_time", "date", "pubdate", "publishdate",
		"citation_publication_date", "citation_date", "citation_online_date",
		"dc.date", "dc.date.issued", "dcterms.created", "dcterms.issued":
		setIfEmpty(&r.publishedTime, content)
	case "article:modified_time", "og:updated_time":
		setIfEmpty(&r.modifiedTime, content)
	}
}

func (r *pageMetadataReader) onLink(attrs map[string]string) {
	rel := strings.ToLower(attrs["rel"])
	if strings.Contains(rel, "icon") && r.faviconRank > 0 {
		if icon := resolveFaviconHref(attrs["href"], r.baseURL); icon != "" {
			if rank := faviconRelRank(rel); rank < r.faviconRank {
				r.favicon = icon
				r.faviconRank = rank
			}
		}
	}
	href := resolveHTTPSHref(attrs["href"], r.baseURL, false)
	if strings.Contains(rel, "canonical") {
		setIfEmpty(&r.canonicalURL, href)
	}
	if strings.Contains(rel, "alternate") {
		mimeType := strings.ToLower(attrs["type"])
		if strings.Contains(mimeType, "text/markdown") || strings.Contains(mimeType, "application/markdown") {
			setIfEmpty(&r.markdownAlternateURL, href)
		}
	}
}

func (r *pageMetadataReader) onImage(attrs map[string]string) {
	words := strings.ToLower(attrs["alt"] + " " + attrs["class"] + " " + attrs["id"] + " " + attrs["src"])
	if !strings.Contains(words, "logo") {
		return
	}
	src := attrs["src"]
	if src == "" {
		src = attrs["data-src"]
	}
	r.logo = resolveHTTPSHref(src, r.baseURL, false)
}

// fillGaps takes the fields that no tag named from weaker sources.
func (r *pageMetadataReader) fillGaps() {
	setIfEmpty(&r.author, strings.Join(uniqueNames(r.citationAuthors), ", "))
	setIfEmpty(&r.author, r.schema.author)
	setIfEmpty(&r.publishedTime, r.schema.publishedTime)
	setIfEmpty(&r.publishedTime, r.firstDatetime)
	setIfEmpty(&r.modifiedTime, r.schema.modifiedTime)
	setIfEmpty(&r.siteName, r.schema.siteName)
	if r.favicon == "" && r.baseURL != "" {
		if u, err := url.Parse(r.baseURL); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
			r.favicon = u.Scheme + "://" + u.Host + "/favicon.ico"
		}
	}
}
