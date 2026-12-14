package dsl

import (
	"net/url"
	"strings"
)

// evalRegexExtractOnPage runs a `raw` or `markup` regexExtract on a page body.
//
// A `markup` pattern is tried on the raw body first. Most pages do not hold the marker at all, so they cost no more than
// with `raw`; only a page that does is reduced to its markup and tried again.
func evalRegexExtractOnPage(rx *RegexExtractSpec, body, pageURL string) (string, bool) {
	if len(body) > MaxHTMLBytes {
		body = body[:MaxHTMLBytes]
	}
	val, ok := evalCachedLinearRegexSubmatch(rx.Pattern, body, rx.Group)
	if !ok || rx.Source != "markup" {
		return val, ok
	}
	return evalCachedLinearRegexSubmatch(rx.Pattern, pageMarkup(body, pageURL), rx.Group)
}

// pageMarkup returns the part of an HTML page that shows what the page is built with: start tags with their attributes,
// comments, scripts and styles. It leaves out what an author can write or embed on any site:
//   - visible text, the page title and the contents of a textarea
//   - JSON-LD, which repeats the article
//   - attributes that hold text (alt, title, aria-label, placeholder) and meta contents of more than one word, except
//     the generator's
//   - links, pictures and players that point to another site
//
// The scan is linear. A tag, quote or comment that never closes ends it, as it ends the page for a browser.
func pageMarkup(body, pageURL string) string {
	host := ""
	if u, err := url.Parse(strings.TrimSpace(pageURL)); err == nil {
		host = siteHost(u.Host)
	}
	var out strings.Builder
	out.Grow(len(body) / 2)
	for pos := 0; pos < len(body); {
		lt := strings.IndexByte(body[pos:], '<')
		if lt < 0 || pos+lt+1 >= len(body) {
			break
		}
		pos += lt
		if strings.HasPrefix(body[pos:], "<!--") {
			end := strings.Index(body[pos+4:], "-->")
			if end < 0 {
				break
			}
			end += pos + 7
			out.WriteString(body[pos:end])
			out.WriteByte('\n')
			pos = end
			continue
		}
		if !isASCIILetter(body[pos+1]) {
			pos++
			continue
		}
		nameEnd := pos + 1
		for nameEnd < len(body) && !isTagBreak(body[nameEnd]) {
			nameEnd++
		}
		name := asciiLowerString(body[pos+1 : nameEnd])
		mark := out.Len()
		out.WriteString(body[pos:nameEnd])
		end, ldJSON := writeMarkupAttrs(&out, body, nameEnd, name, host)
		if end < 0 {
			kept := out.String()[:mark]
			return kept
		}
		out.WriteString(">\n")
		pos = end
		switch name {
		case "script", "style", "title", "textarea":
			stop := len(body)
			if rel := indexFoldASCII(body[pos:], "</"+name); rel >= 0 {
				stop = pos + rel
			}
			if name == "style" || (name == "script" && !ldJSON) {
				out.WriteString(body[pos:stop])
				out.WriteByte('\n')
			}
			pos = stop
		}
	}
	return out.String()
}

// writeMarkupAttrs copies the attributes of one start tag that pageMarkup keeps, as the page writes them. It returns the
// position after the tag's '>', or -1 when the tag never closes, and whether the tag is a JSON-LD script.
func writeMarkupAttrs(out *strings.Builder, body string, pos int, tag, host string) (end int, ldJSON bool) {
	metaText, metaContent := tag == "meta", ""
	for pos < len(body) {
		c := body[pos]
		if c == '>' {
			if metaContent != "" && !(metaText && strings.ContainsAny(metaContent, " \t\r\n")) {
				out.WriteByte(' ')
				out.WriteString(metaContent)
			}
			return pos + 1, ldJSON
		}
		if isTagBreak(c) {
			pos++
			continue
		}
		start := pos
		for pos++; pos < len(body) && body[pos] != '=' && !isTagBreak(body[pos]); pos++ {
		}
		name := asciiLowerString(body[start:pos])
		eq := pos
		for eq < len(body) && isHTMLSpace(body[eq]) {
			eq++
		}
		value := ""
		if eq < len(body) && body[eq] == '=' {
			for eq++; eq < len(body) && isHTMLSpace(body[eq]); eq++ {
			}
			if eq < len(body) && (body[eq] == '"' || body[eq] == '\'') {
				rel := strings.IndexByte(body[eq+1:], body[eq])
				if rel < 0 {
					return -1, false
				}
				value = body[eq+1 : eq+1+rel]
				pos = eq + rel + 2
			} else {
				for pos = eq; pos < len(body) && body[pos] != '>' && !isHTMLSpace(body[pos]); pos++ {
				}
				value = body[eq:pos]
			}
		}
		attr := body[start:pos]
		switch name {
		case "alt", "title", "aria-label", "placeholder":
			continue
		case "content":
			if tag == "meta" {
				metaContent = attr
				// A value of one word may be an identifier; judge the value, not `content = "x"` as written.
				if !strings.ContainsAny(strings.TrimSpace(value), " \t\r\n") {
					metaText = false
				}
				continue
			}
		case "name":
			if tag == "meta" && strings.EqualFold(strings.TrimSpace(value), "generator") {
				metaText = false
			}
		case "type":
			ldJSON = tag == "script" && indexFoldASCII(value, "ld") >= 0 && indexFoldASCII(value, "json") >= 0
		}
		if linksElsewhere(tag, name, value, host) {
			continue
		}
		out.WriteByte(' ')
		out.WriteString(attr)
	}
	return -1, false
}

// linksElsewhere reports whether an attribute value of a link, a picture or a player is an address outside the page's
// own site. Scripts, stylesheets and forms are not asked: those make up the page.
func linksElsewhere(tag, attr, value, host string) bool {
	switch tag {
	case "a", "area", "img", "source", "picture", "iframe", "video", "audio", "track", "embed", "object":
	default:
		return false
	}
	value = strings.TrimSpace(value)
	rest, absolute := strings.CutPrefix(value, "//")
	if !absolute {
		scheme, after, found := strings.Cut(value, ":")
		if !found || strings.ContainsAny(scheme, "/?#. \t\r\n") {
			return false
		}
		if rest, absolute = strings.CutPrefix(after, "//"); !absolute {
			return attr == "href" || attr == "src" // mailto:, tel:, data:
		}
	}
	if cut := strings.IndexAny(rest, "/?# \t\r\n"); cut >= 0 {
		rest = rest[:cut]
	}
	target := siteHost(rest)
	return host == "" || target != host && !strings.HasSuffix(target, "."+host) && !strings.HasSuffix(host, "."+target)
}

// siteHost is a host without its port and "www.", in lower case.
func siteHost(host string) string {
	host, _, _ = strings.Cut(host, ":")
	return strings.TrimPrefix(strings.TrimSuffix(asciiLowerString(host), "."), "www.")
}

func isHTMLSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
}

func isTagBreak(c byte) bool {
	return isHTMLSpace(c) || c == '/' || c == '>'
}
