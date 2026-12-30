package dsl

import (
	stdhtml "html"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/htmlquote"
)

// evalTextLinesPlainField implements `plainField` with `mode: "textLines"`: an HTML fragment becomes plain text that
// keeps its lines. Block tags start a new paragraph, `<br>` a new line and `<li>` a "- " line; other tags become a
// space, and script, style, noscript and svg content is dropped. The fragment may be entity-encoded as a whole, so
// entities are decoded before and after the tags are read. A "<" that does not start a tag stays text. Text without
// any tag is a `plainField` value on one line. The scan is linear and the result passes the scraped-Markdown sanitizer.
func evalTextLinesPlainField(in string, maxChars int, hooks *SanitizerHooks) string {
	s := stdhtml.UnescapeString(strings.TrimSpace(in))
	if s == "" {
		return ""
	}
	if maxChars <= 0 || maxChars > MaxPlainFieldChars {
		maxChars = MaxPlainFieldChars
	}
	var sb strings.Builder
	sb.Grow(len(s))
	tags := false
	var unclosed map[string]bool
	for pos := 0; pos < len(s); {
		rel := strings.IndexByte(s[pos:], '<')
		if rel < 0 {
			sb.WriteString(s[pos:])
			break
		}
		sb.WriteString(s[pos : pos+rel])
		lt := pos + rel
		if lt+1 >= len(s) || !isTextLinesTagStart(s[lt+1]) {
			sb.WriteByte('<')
			pos = lt + 1
			continue
		}
		end := textLinesTagEnd(s, lt+1)
		if end < 0 {
			break
		}
		tags = true
		name, closing := textLinesTagName(s[lt+1 : end-1])
		pos = end
		switch name {
		case "script", "style", "noscript", "svg":
			if closing || unclosed[name] {
				continue
			}
			c := indexFoldASCII(s[pos:], "</"+name)
			if c < 0 { // one search per element name keeps the scan linear
				if unclosed == nil {
					unclosed = make(map[string]bool, 4)
				}
				unclosed[name] = true
				continue
			}
			if gt := strings.IndexByte(s[pos+c:], '>'); gt >= 0 {
				pos += c + gt + 1
			}
		case "br":
			sb.WriteByte('\n')
		case "li":
			if closing {
				sb.WriteByte('\n')
			} else {
				sb.WriteString("\n- ")
			}
		case "p", "div", "section", "article", "h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "tr":
			sb.WriteString("\n\n")
		default:
			sb.WriteByte(' ')
		}
	}
	if !tags {
		return evalPlainFieldStep(s, maxChars, hooks)
	}
	var lines []string
	for _, line := range strings.Split(stdhtml.UnescapeString(sb.String()), "\n") {
		if line = strings.Join(strings.Fields(line), " "); line != "" || (len(lines) > 0 && lines[len(lines)-1] != "") {
			lines = append(lines, line)
		}
	}
	text := strings.TrimSpace(strings.Join(lines, "\n"))
	md := ""
	if hooks != nil && hooks.SanitizeUntrustedMarkdown != nil {
		md = hooks.SanitizeUntrustedMarkdown(text)
	} else {
		md = escapeDangerousRawHTMLOutsideFences(text)
	}
	md = strings.TrimSpace(md)
	if maxChars >= 24 {
		return TruncateProseUTF16WordEllipsis(md, maxChars)
	}
	return sliceUTF16UnitsMax(md, maxChars)
}

func isTextLinesTagStart(c byte) bool {
	return c == '/' || c == '!' || c == '?' || (c|0x20 >= 'a' && c|0x20 <= 'z')
}

// textLinesTagEnd returns the index after the ">" that closes the tag whose text starts at i, skipping quoted
// attribute values, or -1.
func textLinesTagEnd(s string, i int) int {
	var quote byte
	for ; i < len(s); i++ {
		switch ch := s[i]; {
		case quote != 0:
			if ch == quote {
				quote = 0
			}
		case (ch == '"' || ch == '\'') && htmlquote.OpensValue(s, i):
			quote = ch
		case ch == '>':
			return i + 1
		}
	}
	return -1
}

func textLinesTagName(body string) (name string, closing bool) {
	body = strings.TrimSpace(body)
	if strings.HasPrefix(body, "/") {
		closing, body = true, strings.TrimSpace(body[1:])
	}
	if end := strings.IndexAny(body, " \t\r\n/"); end >= 0 {
		body = body[:end]
	}
	return asciiLowerString(body), closing
}
