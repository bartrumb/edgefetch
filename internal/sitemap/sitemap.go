// Package sitemap reads the addresses out of sitemap XML. Both hubs use it: the self-hosted one directly, the
// Cloudflare one through cmd/edgefetch-wasm.
package sitemap

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	headBytes     = 4096
	maxLocUnits   = 8192 // a longer <loc> is not an address
	nestedLocFrom = 2048
)

var reIndexTag = regexp.MustCompile(`(?i)<\s*sitemapindex\b`)

// IsIndex reports whether xml is a `<sitemapindex>` (a list of sitemaps) and not a `<urlset>`.
func IsIndex(xml string) bool { return reIndexTag.MatchString(xml[:min(len(xml), headBytes)]) }

// Locs calls visit with the text of each `<loc>` and the offset just after it, until visit returns false. It tolerates
// malformed XML and takes linear time.
func Locs(xml string, visit func(raw string, end int) bool) {
	for pos := 0; pos < len(xml); {
		openIdx := indexTag(xml, "<loc", pos)
		if openIdx < 0 || openIdx+4 >= len(xml) {
			return
		}
		if !endsTagName(xml[openIdx+4]) {
			pos = openIdx + 4
			continue
		}
		openGt := indexFrom(xml, ">", openIdx+4)
		if openGt < 0 {
			return
		}
		if xml[openGt-1] == '/' {
			pos = openGt + 1
			continue
		}
		closeIdx := indexTag(xml, "</loc", openGt+1)
		if closeIdx < 0 {
			return
		}
		closeGt := indexFrom(xml, ">", closeIdx+5)
		if closeGt < 0 {
			return
		}
		// An unclosed <loc> swallows what follows it, so take the last <loc> before the closing tag.
		start := openGt + 1
		if longerThan(xml[start:closeIdx], nestedLocFrom) {
			nested := openIdx
			for i := openIdx; i >= 0 && i < closeIdx; i = indexTag(xml[:closeIdx], "<loc", i+1) {
				nested = i
			}
			if nested > openIdx && nested+4 < closeIdx && endsTagName(xml[nested+4]) {
				if gt := indexFrom(xml, ">", nested+4); gt > nested && gt < closeIdx {
					start = gt + 1
				}
			}
		}
		pos = closeGt + 1
		if longerThan(xml[start:closeIdx], maxLocUnits) {
			continue
		}
		raw := strings.TrimFunc(strings.ReplaceAll(unwrapCDATA(xml[start:closeIdx]), "&amp;", "&"), isSpace)
		if raw != "" && !visit(raw, pos) {
			return
		}
	}
}

func indexFrom(s, sub string, from int) int {
	if i := strings.Index(s[min(from, len(s)):], sub); i >= 0 {
		return from + i
	}
	return -1
}

// longerThan counts characters, so that a long address in a non-Latin script is not refused for its byte length.
func longerThan(s string, chars int) bool {
	return len(s) > chars && utf8.RuneCountInString(s) > chars
}

func endsTagName(c byte) bool { return strings.IndexByte(" \t\n\v\f\r/>", c) >= 0 }

// indexTag finds tag, which is lowercase and starts with "<", in any letter case.
func indexTag(s, tag string, from int) int {
	for {
		i := indexFrom(s, "<", from)
		if i < 0 || i+len(tag) > len(s) {
			return -1
		}
		if strings.EqualFold(s[i:i+len(tag)], tag) {
			return i
		}
		from = i + 1
	}
}

// isSpace leaves out U+0085, which is not whitespace in XML 1.0 or in a URL.
func isSpace(r rune) bool { return r != '\u0085' && unicode.IsSpace(r) }

func unwrapCDATA(raw string) string {
	if !strings.Contains(raw, "<![CDATA[") {
		return raw
	}
	var b strings.Builder
	for {
		before, rest, found := strings.Cut(raw, "<![CDATA[")
		b.WriteString(before)
		if !found {
			return b.String()
		}
		inner, after, _ := strings.Cut(rest, "]]>")
		b.WriteString(inner)
		raw = after
	}
}
