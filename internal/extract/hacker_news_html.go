package extract

import (
	"net/url"
	"strconv"
	"strings"
)

// hackerNewsPage is what extractHackerNewsPage reads from a page of Hacker News.
type hackerNewsPage struct {
	title         string
	author        string
	publishedTime string
	markdown      string
	links         []string
}

// extractHackerNewsPage reads an item page or a story list of Hacker News, also when the page was saved or is served
// from another host. It returns nil for any other page.
func extractHackerNewsPage(rawHTML, baseURL string) *hackerNewsPage {
	html := truncateUTF8SafeFullDocGo(rawHTML, maxHTMLScanCharsFullDocGo)
	if !isHackerNewsURL(baseURL) && !hasHackerNewsLayout(html) {
		return nil
	}
	if baseURL == "" {
		baseURL = "https://news.ycombinator.com/"
	}
	r := &hackerNewsReader{html: html, baseURL: baseURL, seenLinks: make(map[string]bool)}
	if page := r.itemPage(); page != nil {
		return page
	}
	if !strings.Contains(html, "athing") {
		return nil
	}
	rows := outerTableRows(html)
	if page := r.submissionPage(rows); page != nil {
		return page
	}
	return r.storyList(rows)
}

func isHackerNewsURL(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "news.ycombinator.com" || host == "www.news.ycombinator.com"
}

func hasHackerNewsLayout(html string) bool {
	if !strings.Contains(html, "hnmain") && !strings.Contains(html, "HNMAIN") {
		return false
	}
	found := false
	scanHTMLTagsLinearFullDocGo(html, func(tag scannedTagFullDocGo) bool {
		found = !tag.isClosing && tag.tagNameLower == "table" &&
			strings.EqualFold(parseTagAttrsFullDocGo(tag.attrs)["id"], "hnmain")
		return !found
	}, maxHTMLScanCharsFullDocGo, false)
	return found
}

type hackerNewsReader struct {
	html      string
	baseURL   string
	links     []string
	seenLinks map[string]bool
}

// link resolves href and adds it to the links of the page.
func (r *hackerNewsReader) link(href string) string {
	resolved := resolveHTTPSHrefFullDocGo(href, r.baseURL, false)
	if resolved != "" && !r.seenLinks[resolved] && len(r.links) < maxPageLinks {
		r.seenLinks[resolved] = true
		r.links = append(r.links, resolved)
	}
	return resolved
}

// hackerNewsByline is the line under a title: who posted it, when, and its score.
type hackerNewsByline struct {
	author    string
	timestamp string
	score     string
}

func readHackerNewsByline(html string) hackerNewsByline {
	b := hackerNewsByline{author: findHNAuthorInFragmentFullDocGo(html), score: hackerNewsSpanText(html, "score")}
	if strings.Contains(html, "age") {
		age := findSpanAttrInFragmentFullDocGo(html, "age", "title")
		b.timestamp = strings.TrimSpace(strings.Split(age, " ")[0])
	}
	return b
}

func (b hackerNewsByline) date() string {
	return strings.Split(b.timestamp, "T")[0]
}

func (b hackerNewsByline) markdown() string {
	by := ""
	if b.author != "" {
		by = "by " + b.author
	}
	if line := joinNonEmpty(" · ", b.score, by, b.date()); line != "" {
		return "*" + line + "*"
	}
	return ""
}

func joinNonEmpty(sep string, parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, sep)
}

func hackerNewsSpanText(html, class string) string {
	if !strings.Contains(html, class) {
		return ""
	}
	inner, _, ok := findFirstClassSubtreeLinearFullDocGo(html, []string{"span"}, class)
	if !ok {
		return ""
	}
	return cleanInlineHTMLFullDocGo(inner)
}

// hackerNewsSpanLink returns the first link in the <span> of a class.
func hackerNewsSpanLink(html, class string) (href, text string, ok bool) {
	inner, _, found := findFirstClassSubtreeLinearFullDocGo(html, []string{"span"}, class)
	if !found {
		return "", "", false
	}
	return findFirstAnchorInFragmentFullDocGo(inner)
}

// itemPage reads a story or a comment with its thread from the `<table class="fatitem">` at its top.
func (r *hackerNewsReader) itemPage() *hackerNewsPage {
	if !strings.Contains(r.html, "fatitem") {
		return nil
	}
	item, end, ok := findFirstClassSubtreeLinearFullDocGo(r.html, []string{"table"}, "fatitem")
	if !ok || len(item) == 0 || len(item) > 120000 {
		return nil
	}
	byline := readHackerNewsByline(item)
	var title string
	var sections []string
	href, text, isStory := "", "", false
	if strings.Contains(item, "titleline") {
		href, text, isStory = hackerNewsSpanLink(item, "titleline")
	}
	if isStory {
		title = text
		sections = []string{r.storyHeading(href, text), byline.markdown(), r.itemText(item, "toptext", "div")}
	} else {
		title, sections = r.commentSections(item, byline)
	}
	sections = append(sections, r.comments(end))
	md := strings.TrimSpace(joinNonEmpty("\n\n", sections...))
	if len(md) < 24 {
		return nil
	}
	return &hackerNewsPage{title: title, author: byline.author, publishedTime: byline.timestamp, markdown: md, links: r.links}
}

func (r *hackerNewsReader) storyHeading(href, title string) string {
	if storyURL := r.link(href); storyURL != "" {
		return "# [" + title + "](" + storyURL + ")"
	}
	return "# " + title
}

// commentSections reads the page of a single comment, which names its story only in "on: <story>".
func (r *hackerNewsReader) commentSections(item string, byline hackerNewsByline) (title string, sections []string) {
	title = "Hacker News Thread"
	storyURL := ""
	if strings.Contains(item, "onstory") {
		if href, text, ok := hackerNewsSpanLink(item, "onstory"); ok {
			storyURL = r.link(href)
			if text != "" {
				title = text
			}
		}
	}
	by, on := "", ""
	if byline.author != "" {
		by = "Comment by **" + byline.author + "**"
	}
	if storyURL != "" {
		on = "on [" + title + "](" + storyURL + ")"
	}
	return title, []string{"# " + title, joinNonEmpty(" · ", by, byline.date(), on), r.itemText(item, "commtext", "div", "span")}
}

// itemText returns the text of the first element of a class as Markdown.
func (r *hackerNewsReader) itemText(html, class string, tags ...string) string {
	if !strings.Contains(html, class) {
		return ""
	}
	inner, _, ok := findFirstClassSubtreeLinearFullDocGo(html, tags, class)
	if !ok || inner == "" {
		return ""
	}
	return hnFragmentToMarkdownFullDocGo(inner, r.baseURL)
}

// comments returns the "Comments" section with the comments behind pos, or "".
func (r *hackerNewsReader) comments(pos int) string {
	items := extractHNCommentsFromHTMLFullDocGo(r.html[pos:], r.baseURL)
	if len(items) == 0 {
		return ""
	}
	return "## Comments\n\n" + strings.Join(items, "\n\n")
}

type hackerNewsRow struct {
	attrs string
	inner string
	end   int // behind the closing tag, in the page
}

// isStory reports whether the row is the title row of a story. The next row holds its byline.
func (row hackerNewsRow) isStory() bool {
	return hasClassTokenFullDocGo(row.attrs, "athing") && !hasClassTokenFullDocGo(row.attrs, "comtr")
}

// outerTableRows returns the rows that are not inside another row.
func outerTableRows(html string) []hackerNewsRow {
	const maxRows, maxRowLen = 300, 16000
	var rows []hackerNewsRow
	depth := 0
	var open scannedTagFullDocGo
	scanHTMLTagsLinearFullDocGo(html, func(tag scannedTagFullDocGo) bool {
		if tag.tagNameLower != "tr" || tag.isSelfClosing {
			return true
		}
		if !tag.isClosing {
			if depth == 0 {
				open = tag
			}
			depth++
			return true
		}
		if depth == 0 {
			return true
		}
		depth--
		if depth == 0 && tag.index-open.end <= maxRowLen {
			rows = append(rows, hackerNewsRow{attrs: open.attrs, inner: html[open.end:tag.index], end: tag.end})
		}
		return len(rows) < maxRows
	}, maxHTMLScanCharsFullDocGo, false)
	return rows
}

// submissionPage reads an item page without a `fatitem` table: one story row, its byline, then the comments.
func (r *hackerNewsReader) submissionPage(rows []hackerNewsRow) *hackerNewsPage {
	if !strings.Contains(r.html, "comtr") || len(rows) < 2 || !rows[0].isStory() || hasClassTokenFullDocGo(rows[1].attrs, "athing") {
		return nil
	}
	href, title, ok := hackerNewsSpanLink(rows[0].inner, "titleline")
	if !ok || title == "" {
		return nil
	}
	heading := r.storyHeading(href, title)
	comments := r.comments(rows[1].end)
	if comments == "" {
		return nil
	}
	byline := readHackerNewsByline(rows[1].inner)
	return &hackerNewsPage{
		title: title, author: byline.author, publishedTime: byline.timestamp,
		markdown: joinNonEmpty("\n\n", heading, byline.markdown(), comments), links: r.links,
	}
}

// storyList reads the front page and the other lists of stories.
func (r *hackerNewsReader) storyList(rows []hackerNewsRow) *hackerNewsPage {
	const maxStories = 60
	var stories []string
	for i := 0; i+1 < len(rows) && len(stories) < maxStories; i++ {
		if !rows[i].isStory() || hasClassTokenFullDocGo(rows[i+1].attrs, "athing") {
			continue
		}
		if line := r.storyLine(rows[i], rows[i+1].inner); line != "" {
			stories = append(stories, strconv.Itoa(len(stories)+1)+". "+line)
			i++ // the byline row
		}
	}
	if len(stories) < 2 {
		return nil
	}
	return &hackerNewsPage{
		title:    "Hacker News",
		markdown: "# Hacker News\n\n" + strings.Join(stories, "\n"),
		links:    r.links,
	}
}

func (r *hackerNewsReader) storyLine(row hackerNewsRow, byline string) string {
	if !strings.Contains(row.inner, "titleline") {
		return ""
	}
	href, title, ok := hackerNewsSpanLink(row.inner, "titleline")
	if !ok || title == "" {
		return ""
	}
	line := "**" + title + "**"
	if storyURL := r.link(href); storyURL != "" {
		line = "**[" + title + "](" + storyURL + ")**"
	}
	if site := hackerNewsSpanText(row.inner, "sitestr"); site != "" {
		line += " *(" + site + ")*"
	}
	by := findHNAuthorInFragmentFullDocGo(byline)
	if by != "" {
		by = "by " + by
	}
	comments := r.commentsLink(parseTagAttrsFullDocGo(row.attrs)["id"], byline)
	if meta := joinNonEmpty(" · ", hackerNewsSpanText(byline, "score"), by, comments); meta != "" {
		line += " — " + meta
	}
	return line
}

// commentsLink links to the thread of a story when the last link of its byline is "12 comments" or "discuss".
func (r *hackerNewsReader) commentsLink(id, byline string) string {
	label := ""
	replacePairedHTMLElementsLinearFullDocGo(byline, []string{"a"}, func(_, _, _, inner string) string {
		label = cleanInlineHTMLFullDocGo(inner)
		return ""
	}, 8000, 500)
	lower := strings.ToLower(label)
	if id == "" || (!strings.Contains(lower, "comment") && !strings.Contains(lower, "discuss")) {
		return ""
	}
	return "[" + label + "](" + r.link("https://news.ycombinator.com/item?id="+id) + ")"
}
