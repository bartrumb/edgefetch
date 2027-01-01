package extract

import (
	"net/url"
	"path"
	"strings"
	"unicode"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// maxLeadChromeBytes bounds how much text before a page's first heading can be judged as navigation.
const maxLeadChromeBytes = 4096

// dropLeadingPageChrome removes what a site prints above the page's own content: the logo that links to the home
// page, and the breadcrumb or version links before the first level-1 heading. Text that is mostly not links (a
// byline, a date, a summary) stays.
func dropLeadingPageChrome(md, baseURL string) string {
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || base.Host == "" {
		return md
	}
	for {
		line, rest, found := strings.Cut(md, "\n")
		if !found || !isHomeLinkLine(line, base) {
			break
		}
		md = strings.TrimLeft(rest, "\n")
	}

	title := firstH1Offset(md)
	hasVersionMenu := false
	if title < 0 {
		title = firstHeadingOffset(md, reAnyHeadingLine)
		if title > 0 && title <= maxLeadChromeBytes {
			hasVersionMenu = isVersionMenu(md[:title], base)
			if !hasVersionMenu {
				return md
			}
		}
	} else if title > 0 && title <= maxLeadChromeBytes {
		hasVersionMenu = isVersionMenu(md[:title], base)
	}
	if title <= 0 || title > maxLeadChromeBytes || !isLinkNavigationOrVersionBar(md[:title], base, hasVersionMenu) {
		return md
	}
	return md[title:]
}

var reAnyHeadingLine = newLazyRegexp(`(?m)^#{1,6}[ \t]+\S`)

// firstH1Offset returns the byte offset of the first "# " line outside code fences, or -1.
func firstH1Offset(md string) int { return firstHeadingOffset(md, reAnyH1Line) }

func firstHeadingOffset(md string, heading *lazyRegexp) int {
	offset := 0
	for i, part := range SplitMarkdownByCodeFences(md) {
		if i%2 == 0 {
			if loc := heading.FindStringIndex(part); loc != nil {
				return offset + loc[0]
			}
		}
		offset += len(part)
	}
	return -1
}

// isHomeLinkLine reports whether line holds one link or linked image, and it points at the site's home page.
func isHomeLinkLine(line string, base *url.URL) bool {
	links, outside := splitLeadLinks(line)
	return len(links) == 1 && strings.TrimSpace(outside) == "" && isHomeURL(links[0].target, base)
}

// isLinkNavigationOrVersionBar reports whether lead is a run of links with at most a few labels between them.
// When hasVersionMenu is true, DocBook/reference pager tables ("| Prev | Up | Home | Next |") and "---" rules
// inside the version bar are allowed instead of keeping the version menu above the first heading.
func isLinkNavigationOrVersionBar(lead string, base *url.URL, hasVersionMenu bool) bool {
	for _, line := range strings.Split(lead, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, ">") ||
			strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			return false
		}
		if strings.HasPrefix(line, "|") && !hasVersionMenu {
			return false
		}
	}
	links, outside := splitLeadLinks(lead)
	plain := 0
	for _, line := range strings.Split(outside, "\n") {
		line = strings.TrimSpace(line)
		if hasVersionMenu && (line == "---" || strings.HasPrefix(line, "|")) {
			continue
		}
		// "Supported versions:" names the links below it.
		if !strings.HasSuffix(line, ":") || len(strings.Fields(line)) > 3 {
			plain += countLettersAndDigits(line)
		}
	}
	if len(links) == 0 || strings.Contains(outside, "![") {
		return false
	}
	if len(links) == 1 && !isAncestorURL(links[0].target, base) {
		return false
	}
	inLinks := 0
	for _, l := range links {
		inLinks += countLettersAndDigits(l.label)
	}
	return plain*10 <= (plain+inLinks)*4
}

// isVersionMenu reports whether lead links to this same page in at least three other versions or languages, as
// "/docs/18/select.html" does on "/docs/19/select.html".
func isVersionMenu(lead string, base *url.URL) bool {
	name := path.Base(base.Path)
	if name == "." || name == "/" {
		return false
	}
	links, _ := splitLeadLinks(lead)
	others := make(map[string]bool)
	for _, l := range links {
		u, err := base.Parse(l.target)
		if err == nil && strings.EqualFold(u.Host, base.Host) && u.Path != base.Path && path.Base(u.Path) == name {
			others[u.Path] = true
		}
	}
	return len(others) >= 3
}

type leadLink struct{ label, target string }

// splitLeadLinks separates the inline links of md from the text around them. An image that is not inside a link stays
// in the outside text.
func splitLeadLinks(md string) (links []leadLink, outside string) {
	var sb strings.Builder
	for i := 0; i < len(md); {
		if md[i] == '[' && (i == 0 || (md[i-1] != '!' && md[i-1] != '\\')) {
			if label, target, end, ok := parseInlineLink(md, i); ok {
				links = append(links, leadLink{label, target})
				i = end
				continue
			}
		}
		sb.WriteByte(md[i])
		i++
	}
	return links, sb.String()
}

// parseInlineLink reads "[label](target)" at md[start]. The label may hold a nested image.
func parseInlineLink(md string, start int) (label, target string, end int, ok bool) {
	depth := 0
	for i := start; i < len(md); i++ {
		switch md[i] {
		case '\\':
			i++
		case '[':
			depth++
		case ']':
			depth--
			if depth > 0 {
				continue
			}
			if i+1 >= len(md) || md[i+1] != '(' {
				return "", "", 0, false
			}
			closing := strings.IndexByte(md[i+2:], ')')
			if closing < 0 {
				return "", "", 0, false
			}
			target, _, _ = strings.Cut(strings.TrimSpace(md[i+2:i+2+closing]), " ")
			return md[start+1 : i], target, i + 2 + closing + 1, true
		}
	}
	return "", "", 0, false
}

func isHomeURL(raw string, base *url.URL) bool {
	u, err := base.Parse(raw)
	if err != nil || !strings.EqualFold(u.Host, base.Host) || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	switch strings.ToLower(u.Path) {
	case "", "/", "/index.html", "/index.htm", "/index.php":
		return true
	}
	return false
}

// isAncestorURL reports whether raw is the page itself or a directory above it.
func isAncestorURL(raw string, base *url.URL) bool {
	u, err := base.Parse(raw)
	if err != nil || !strings.EqualFold(u.Host, base.Host) || u.RawQuery != "" {
		return false
	}
	parent := strings.TrimSuffix(u.Path, "/")
	return base.Path == parent || strings.HasPrefix(base.Path, parent+"/")
}

func countLettersAndDigits(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n++
		}
	}
	return n
}

// isSiteNameHeading reports whether the inside of an <h1> is only a link to the home page. Blogs print their own name
// that way above every post, so it is not the title of the page.
func isSiteNameHeading(inner, baseURL string) bool {
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || base.Host == "" {
		return false
	}
	siteName := false
	rest := replacePairedHTMLElementsLinear(inner, []string{"a"}, func(_, _, attrs, _ string) string {
		siteName = isHomeURL(parseTagAttrs(attrs)["href"], base)
		return ""
	}, 4096, 2048)
	return siteName && strings.TrimSpace(cleanInlineHTML(rest)) == ""
}

// stripHackerNewsChrome removes the orange menu bar and the footer links from a Hacker News list page.
func stripHackerNewsChrome(rawHTML, baseURL string) string {
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || !strings.EqualFold(base.Hostname(), "news.ycombinator.com") {
		return rawHTML
	}
	if bar := strings.Index(rawHTML, `<span class="pagetop">`); bar >= 0 {
		start := strings.LastIndex(rawHTML[:bar], "<table")
		end := strings.Index(rawHTML[bar:], "</table>")
		if start >= 0 && end >= 0 {
			rawHTML = rawHTML[:start] + rawHTML[bar+end+len("</table>"):]
		}
	}
	return replacePairedHTMLElementsLinear(rawHTML, []string{"span"}, func(full, _, attrs, _ string) string {
		if hasClassToken(attrs, "yclinks") {
			return ""
		}
		return full
	}, maxHTMLScanChars, 8192)
}

// NormalizeMarkdownFencesAndHTML separates paragraph-interrupting code fences and converts
// safe embedded HTML blocks/inline tags to Markdown before downstream fail-closed sanitization.
func NormalizeMarkdownFencesAndHTML(md string) string {
	return ConvertEmbeddedHTMLInMarkdownDoc(dsl.NormalizeBlankLineBeforeFences(md))
}

// OriginMarkdown prepares Markdown that a site serves itself. Sites put the page title in YAML front matter, which is
// not shown to readers, so the title is returned and also becomes the heading when the text has none. Paragraph-
// interrupting code fences are normalized and convertible embedded HTML blocks/inline tags are rendered to Markdown
// before downstream fail-closed sanitization.
func OriginMarkdown(md string) (title, description, body string) {
	title, description, body = ParseMarkdownFrontmatter(md)
	title = SanitizeScrapedMetadataField(title, 512)
	description = SanitizeScrapedMetadataField(description, 2000)
	body = trimATXHeadingTrailingSpaces(NormalizeMarkdownFencesAndHTML(body))
	if title != "" && strings.TrimSpace(body) != "" && firstH1Offset(body) < 0 {
		body = "# " + title + "\n\n" + strings.TrimLeft(body, "\r\n")
	}
	return title, description, body
}

// FirstMarkdownH1Title returns the first level-1 ATX heading outside code fences, sanitized for metadata.
func FirstMarkdownH1Title(md string) string {
	h1 := firstH1HeadingText(md)
	if h1 == "" {
		return ""
	}
	return SanitizeScrapedMetadataField(h1, 512)
}

func trimATXHeadingTrailingSpaces(md string) string {
	if !strings.Contains(md, "# ") {
		return md
	}
	parts := SplitMarkdownByCodeFences(md)
	changed := false
	for idx := 0; idx < len(parts); idx += 2 {
		lines := strings.Split(parts[idx], "\n")
		for li, line := range lines {
			trimmedStart := strings.TrimLeft(line, " ")
			if len(trimmedStart) > 2 && trimmedStart[0] == '#' {
				hashes := len(trimmedStart) - len(strings.TrimLeft(trimmedStart, "#"))
				if hashes <= 6 && hashes < len(trimmedStart) && trimmedStart[hashes] == ' ' {
					if r := strings.TrimRight(line, " \t"); r != line {
						lines[li] = r
						changed = true
					}
				}
			}
		}
		parts[idx] = strings.Join(lines, "\n")
	}
	if !changed {
		return md
	}
	return strings.Join(parts, "")
}

func firstH1HeadingText(md string) string {
	off := firstH1Offset(md)
	if off < 0 {
		return ""
	}
	rest := md[off:]
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		rest = rest[:nl]
	}
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimLeft(rest, " \t"), "# "))
}

// IsRawMarkdownTextReply reports whether rawURL and contentType identify a raw Markdown document served as text/plain
// or with no content type (such as raw.githubusercontent.com README.md or /llms.txt).
func IsRawMarkdownTextReply(rawURL, contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if ct != "" && !strings.Contains(ct, "text/plain") && !strings.Contains(ct, "markdown") {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	p := strings.ToLower(strings.TrimSpace(u.Path))
	return strings.HasSuffix(p, ".md") || strings.HasSuffix(p, ".mdx") || strings.HasSuffix(p, ".markdown") ||
		strings.HasSuffix(p, "/llms.txt") || strings.HasSuffix(p, "/llms-full.txt")
}
