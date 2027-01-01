// Declarative twin response formatting: JSON, XML, and text dispatch, embedded HTML conversion,
// typed value formatters, ordered JSON key walking, and GFM table and code-fence rendering.
package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// FormatJSONWithExtractSpec formats a raw JSON/Inertia twin payload against an explicit DeclarativeExtractSpec and route params.
func FormatJSONWithExtractSpec(rawBody string, ext DeclarativeExtractSpec, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if params == nil {
		params = map[string]string{}
	}
	tm := &DeclarativeTwinMatch{
		params:  params,
		origURL: origURL,
		route:   DeclarativeRouteSpec{Extract: ext},
	}
	doc, ok := tm.formatJSONTwin(rawBody, ext)
	if !ok || doc == nil {
		return nil, false
	}
	return sanitizeDeclarativeFormattedDoc(doc)
}

// Format transforms a fetched JSON, XML, or text twin body into clean GitHub-Flavored Markdown and structured metadata.
// Returns `(nil, false)` on malformed, HTML soft-404, or schema-mismatched payloads so callers safely fall back to HTML scraping.
func (m *DeclarativeTwinMatch) Format(rawBody string) (*DeclarativeFormattedDoc, bool) {
	if m == nil {
		return nil, false
	}
	doc, ok := m.format(rawBody)
	observeTwinOutcome(m, doc, ok)
	return doc, ok
}

func (m *DeclarativeTwinMatch) format(rawBody string) (*DeclarativeFormattedDoc, bool) {
	body := strings.TrimPrefix(rawBody, "\ufeff")
	if m.route.DSLV2 != nil {
		spec := m.route.DSLV2.Spec()
		if spec == nil {
			return nil, false
		}
		return formatDSLV2TwinRouteWithFetch(*spec, body, m.origURL, m.FetchURL, m.params)
	}
	var doc *DeclarativeFormattedDoc
	var ok bool
	switch ext := m.route.Extract; {
	case m.route.Uses != "":
		formatter := goTwinFormatter(strings.TrimPrefix(m.route.Uses, goFormatterPrefix))
		if formatter == nil || body == "" {
			return nil, false
		}
		doc, ok = formatter(body, m.params, m.origURL)
	case m.route.Twin.Kind == "text" || ext.XML != nil:
		doc, ok = m.formatTextTwinWithExt(body, ext)
	default:
		doc, ok = m.formatJSONTwin(body, ext)
	}
	if !ok || doc == nil {
		return nil, false
	}
	return sanitizeDeclarativeFormattedDoc(doc)
}

func escapeDangerousRawHTMLInLineDecl(line string) string {
	firstLt := strings.IndexByte(line, '<')
	hasInline := strings.Contains(line, "](")
	hasRef := strings.Contains(line, "]:")
	if firstLt < 0 && !hasInline && !hasRef && !strings.Contains(line, "//") {
		return line
	}
	out := line
	if firstLt >= 0 {
		var sb strings.Builder
		sb.Grow(len(line) + 8)
		i := 0
		n := len(line)
		var scannedByLen [32]int
		for i < n {
			ch := line[i]
			if ch == '`' {
				tEnd := i + 1
				for tEnd < n && line[tEnd] == '`' {
					tEnd++
				}
				tickLen := tEnd - i
				if tickLen < 32 {
					search := tEnd
					if scannedByLen[tickLen] > search {
						search = scannedByLen[tickLen]
					}
					closeStart := -1
					for search < n {
						rel := strings.IndexByte(line[search:], '`')
						if rel < 0 {
							scannedByLen[tickLen] = n
							break
						}
						hit := search + rel
						cEnd := hit + 1
						for cEnd < n && line[cEnd] == '`' {
							cEnd++
						}
						if cEnd-hit == tickLen {
							closeStart = hit
							scannedByLen[tickLen] = cEnd
							break
						}
						search = cEnd
						scannedByLen[tickLen] = cEnd
					}
					if closeStart >= 0 {
						sb.WriteString(line[i : closeStart+tickLen])
						i = closeStart + tickLen
						continue
					}
				}
				sb.WriteString(line[i:tEnd])
				i = tEnd
				continue
			}
			if ch == '<' {
				sb.WriteString("&lt;")
				i++
				continue
			}
			sb.WriteByte(ch)
			i++
		}
		out = sb.String()
	}
	if hasInline || hasRef || strings.Contains(out, "//") {
		out = neutralizeAllUnsafeMarkdownLinksLinear(out)
	}
	return out
}

// SanitizeDeclarativeTwinMarkdown applies the Markdown pass DeclarativeTwinMatch.Format runs over every twin
// document: raw HTML outside fences is escaped and unsafe or bare-protocol links are neutralized.
func SanitizeDeclarativeTwinMarkdown(md string) string {
	return escapeDangerousRawHTMLOutsideFencesDecl(md)
}

func escapeDangerousRawHTMLOutsideFencesDecl(s string) string {
	if s == "" {
		return ""
	}
	noNul := stripInvisibleAndNUL(s)
	noNul = normalizeMarkdownLineEndings(noNul)
	if strings.IndexByte(noNul, '<') < 0 && !strings.Contains(noNul, "](") && !strings.Contains(noNul, "]:") && !strings.Contains(noNul, "//") {
		return strings.TrimSpace(noNul)
	}
	lines := strings.Split(noNul, "\n")
	inFence := false
	var fenceCh byte
	fenceLen := 0
	for i, ln := range lines {
		lead := 0
		for lead < len(ln) && lead < 4 && ln[lead] == ' ' {
			lead++
		}
		if lead <= 3 && lead+3 <= len(ln) {
			c0 := ln[lead]
			if c0 == '`' || c0 == '~' {
				p := lead
				for p < len(ln) && ln[p] == c0 {
					p++
				}
				rLen := p - lead
				if !inFence && rLen >= 3 && !(c0 == '`' && strings.IndexByte(ln[p:], '`') >= 0) {
					inFence = true
					fenceCh = c0
					fenceLen = rLen
					continue
				}
				if inFence && c0 == fenceCh && rLen >= fenceLen && isBlankASCIILine(ln[p:]) {
					inFence = false
					fenceCh = 0
					fenceLen = 0
					continue
				}
			}
		}
		if inFence {
			continue
		}
		lines[i] = escapeDangerousRawHTMLInLineDecl(ln)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// ConvertEmbeddedHTMLInMarkdownDoc converts raw HTML blocks and inline tags embedded in a Markdown document (a
// README or model card body) to Markdown, leaving fenced code blocks, indented code blocks and inline code spans
// untouched. It runs before the twin Markdown pass (escapeDangerousRawHTMLOutsideFencesDeclGo), which still
// escapes every `<` this conversion leaves behind, so the escaping guarantees are unchanged. Only Markdown
// document bodies go through it: JSON/HTML field values keep the plain escape.
func ConvertEmbeddedHTMLInMarkdownDoc(md string) string {
	if strings.IndexByte(md, '<') < 0 || strings.IndexByte(md, '>') < 0 {
		return md
	}
	md = stripInvisibleAndNUL(md)
	lines := strings.Split(normalizeMarkdownLineEndings(md), "\n")
	out := make([]string, 0, len(lines))
	// Consecutive prose lines (outside fenced and indented code) are collected into one run, so an HTML block
	// that spans several lines (a README badge row, a `<table>`) converts as a unit.
	var run []string
	flushRun := func() {
		if len(run) == 0 {
			return
		}
		out = append(out, convertEmbeddedHTMLInMarkdownProseDecl(strings.Join(run, "\n")))
		run = run[:0]
	}
	inFence := false
	var fenceCh byte
	fenceLen := 0
	inIndented := false
	prevBlank := true
	for _, ln := range lines {
		lead := 0
		for lead < len(ln) && lead < 4 && ln[lead] == ' ' {
			lead++
		}
		if lead <= 3 && lead+3 <= len(ln) {
			c0 := ln[lead]
			if c0 == '`' || c0 == '~' {
				p := lead
				for p < len(ln) && ln[p] == c0 {
					p++
				}
				rLen := p - lead
				if !inFence && rLen >= 3 && !(c0 == '`' && strings.IndexByte(ln[p:], '`') >= 0) {
					flushRun()
					inFence = true
					inIndented = false
					fenceCh = c0
					fenceLen = rLen
					out = append(out, ln)
					continue
				}
				if inFence && c0 == fenceCh && rLen >= fenceLen && isBlankASCIILine(ln[p:]) {
					inFence = false
					fenceCh = 0
					fenceLen = 0
					prevBlank = false
					out = append(out, ln)
					continue
				}
			}
		}
		if inFence {
			out = append(out, ln)
			continue
		}
		blank := isBlankASCIILine(ln)
		indented := isIndentedCodeLineDecl(ln)
		if inIndented && !blank && !indented {
			inIndented = false
		}
		if !inIndented && !blank && indented && prevBlank {
			inIndented = true
		}
		prevBlank = blank
		if inIndented {
			// Indented code blocks are literal text: never converted.
			flushRun()
			out = append(out, ln)
			continue
		}
		run = append(run, ln)
	}
	flushRun()
	return strings.Join(out, "\n")
}

// isIndentedCodeLineDeclGo reports whether ln starts with four columns of indentation (spaces, or a tab before
// the fourth column), the CommonMark indented-code-block marker.
func isIndentedCodeLineDecl(ln string) bool {
	for i := 0; i < len(ln) && i < 4; i++ {
		switch ln[i] {
		case ' ':
			continue
		case '\t':
			return true
		default:
			return false
		}
	}
	return len(ln) >= 4
}

// embeddedHTMLConvertibleTagsDeclGo are the HTML elements convertEmbeddedHTMLInMarkdownProseDeclGo hands to the
// shared prose converter (convertInlineHTMLInProseGo / convertSimpleHTMLTablesInProseGo) or to the dangerous
// subtree stripper. Every other `<name` stays literal text and is escaped, so type syntax such as `Vec<String>`
// is never mistaken for an MDX component and removed.
var embeddedHTMLConvertibleTagsDecl = func() map[string]bool {
	m := map[string]bool{
		"br": true, "hr": true, "img": true,
		"table": true, "thead": true, "tbody": true, "tfoot": true, "tr": true, "th": true, "td": true,
		"caption": true, "colgroup": true, "col": true,
	}
	for k := range inlinePairedHTMLTags {
		m[k] = true
	}
	for k := range inlineWrapperStripTags {
		m[k] = true
	}
	for k := range dangerousHTMLBlockSet {
		m[k] = true
	}
	return m
}()

// embeddedHTMLDropTagsDeclGo are presentational wrappers common in README HTML that the prose converter does not
// know: the tag is removed and its content kept.
var embeddedHTMLDropTagsDecl = map[string]bool{
	"center": true, "picture": true, "source": true, "font": true, "small": true, "big": true,
	"abbr": true, "mark": true, "ins": true, "figure": true, "figcaption": true, "tt": true,
}

// convertEmbeddedHTMLInMarkdownProseDeclGo converts raw HTML embedded in a Markdown prose run (no fences, no
// indented code) to Markdown with the same converter SanitizeMarkdown uses: links become `[text](url)`, images
// become Markdown images (tiny badges and unsafe sources are dropped), simple tables become GFM tables, and
// wrappers are removed. Dangerous subtrees (script, style, iframe, ...) and hidden chrome are stripped first,
// and inline code spans are stashed so their text is never touched. The twin Markdown pass still escapes every
// `<` left over, so anything this pass does not convert is escaped exactly as before.
func convertEmbeddedHTMLInMarkdownProseDecl(chunk string) string {
	if strings.IndexByte(chunk, '<') < 0 || strings.IndexByte(chunk, '>') < 0 {
		return chunk
	}
	var stash []string
	work := stashMarkdownInlineCodeSpansLinear(chunk, &stash)
	work, ok := isolateConvertibleEmbeddedHTMLTagsDecl(work)
	if !ok {
		return chunk
	}
	if strings.Contains(work, "<!--") && strings.Contains(work, "-->") {
		work = stripHtmlCommentsLinear(work, false)
	}
	work = stripDangerousHTMLSubtrees(work)
	work = stripSanitizeHiddenAndChromeSubtrees(work)
	work = convertInlineHTMLInProse(work, "", &stash)
	work = restoreMarkdownInlineCodeStash(work, stash)
	// Block conversions pad their output with blank lines; keep the run's own leading/trailing newlines instead,
	// so a converted table or badge row sits next to a fence exactly as the source did.
	lead := len(chunk) - len(strings.TrimLeft(chunk, "\n"))
	trail := len(chunk) - len(strings.TrimRight(chunk, "\n"))
	work = strings.Trim(collapseExcessBlankLines(work), "\n")
	if work == "" {
		return strings.Repeat("\n", lead)
	}
	return strings.Repeat("\n", lead) + work + strings.Repeat("\n", trail)
}

// isolateConvertibleEmbeddedHTMLTagsDeclGo makes one linear pass over the tags of s: convertible tags are kept,
// presentational drop tags are removed, and the `<` of every other tag is escaped to `&lt;`. ok is false when s
// holds no convertible or drop tag, so the caller can leave the run untouched.
func isolateConvertibleEmbeddedHTMLTagsDecl(s string) (string, bool) {
	noDbl, noSgl := false, false
	var sb strings.Builder
	found := false
	last := 0
	pos := 0
	for pos < len(s) {
		tag, ok := scanNextHTMLTagQuoteAware(s, pos, &noDbl, &noSgl)
		if !ok {
			break
		}
		switch {
		case embeddedHTMLConvertibleTagsDecl[tag.tagLower]:
			found = true
			pos = tag.end
		case embeddedHTMLDropTagsDecl[tag.tagLower]:
			found = true
			if sb.Cap() == 0 {
				sb.Grow(len(s))
			}
			sb.WriteString(s[last:tag.start])
			last = tag.end
			pos = tag.end
		default:
			// Escape every `<` up to the tag's end and resume after it. Resuming one byte past the `<` instead would
			// rescan the same span from each `<` inside it: a run like `<tag "unclosed <tag "unclosed ...`, whose
			// quotes pair across tags, is one long tag and would cost O(n^2).
			if sb.Cap() == 0 {
				sb.Grow(len(s) + 16)
			}
			sb.WriteString(s[last:tag.start])
			sb.WriteString(strings.ReplaceAll(s[tag.start:tag.end], "<", "&lt;"))
			last = tag.end
			pos = tag.end
		}
	}
	if !found {
		return s, false
	}
	if last == 0 {
		return s, true
	}
	sb.WriteString(s[last:])
	return sb.String(), true
}

func sanitizeDeclarativeFormattedDoc(doc *DeclarativeFormattedDoc) (*DeclarativeFormattedDoc, bool) {
	if doc == nil {
		return nil, false
	}
	doc.Title = SanitizeScrapedMeta(doc.Title)
	doc.Description = SanitizeScrapedMeta(doc.Description)
	doc.Author = SanitizeScrapedMeta(doc.Author)
	doc.PublishedTime = SanitizeScrapedMeta(doc.PublishedTime)
	doc.Markdown = SanitizeDeclarativeTwinMarkdown(doc.Markdown)
	if len(doc.Links) > 0 {
		filtered := make([]string, 0, len(doc.Links))
		seen := make(map[string]bool, len(doc.Links))
		for _, l := range doc.Links {
			clean := strings.TrimSpace(l)
			if isSafePublicHTTPSFeedURL(clean) && !seen[clean] {
				seen[clean] = true
				filtered = append(filtered, clean)
			}
		}
		if len(filtered) > 0 {
			doc.Links = filtered
		} else {
			doc.Links = nil
		}
	}
	return doc, strings.TrimSpace(doc.Markdown) != ""
}

func isLikelyHTMLSoft404(s string) bool {
	trimmed := strings.TrimLeft(s, " \t\r\n")
	if trimmed == "" {
		return true
	}
	prefix := trimmed
	if len(prefix) > 64 {
		prefix = prefix[:64]
	}
	lower := strings.ToLower(prefix)
	return strings.HasPrefix(lower, "<!doctype html") || strings.HasPrefix(lower, "<html")
}

func findLinearElementInner(src, tagLower string, start int) (string, int, bool) {
	n := len(src)
	tLen := len(tagLower)
	pos := start
	for pos < n {
		rel := strings.IndexByte(src[pos:], '<')
		if rel < 0 {
			return "", -1, false
		}
		lt := pos + rel
		if lt+1+tLen >= n {
			return "", -1, false
		}
		match := true
		for k := 0; k < tLen; k++ {
			c := src[lt+1+k]
			if c >= 'A' && c <= 'Z' {
				c += 32
			}
			if c != tagLower[k] {
				match = false
				break
			}
		}
		after := lt + 1 + tLen
		if !match || (src[after] != '>' && src[after] != '/' && src[after] != ' ' && src[after] != '\t' && src[after] != '\n' && src[after] != '\r') {
			pos = lt + 1
			continue
		}
		gtRel := strings.IndexByte(src[after:], '>')
		if gtRel < 0 {
			return "", -1, false
		}
		openEnd := after + gtRel + 1
		if src[openEnd-2] == '/' {
			return "", openEnd, true
		}
		// Find close `</tagLower`
		cPos := openEnd
		for cPos < n {
			cRel := strings.Index(src[cPos:], "</")
			if cRel < 0 {
				return "", -1, false
			}
			cLt := cPos + cRel
			if cLt+2+tLen >= n {
				return "", -1, false
			}
			cMatch := true
			for k := 0; k < tLen; k++ {
				c := src[cLt+2+k]
				if c >= 'A' && c <= 'Z' {
					c += 32
				}
				if c != tagLower[k] {
					cMatch = false
					break
				}
			}
			endName := cLt + 2 + tLen
			for endName < n && (src[endName] == ' ' || src[endName] == '\t' || src[endName] == '\r' || src[endName] == '\n') {
				endName++
			}
			if cMatch && endName < n && src[endName] == '>' {
				return src[openEnd:cLt], endName + 1, true
			}
			cPos = cLt + 2
		}
		return "", -1, false
	}
	return "", -1, false
}

func findAllLinearElementInners(src, tagName string, maxItems int) []string {
	tagLower := strings.ToLower(tagName)
	var out []string
	pos := 0
	for pos < len(src) && len(out) < maxItems {
		inner, nextPos, ok := findLinearElementInner(src, tagLower, pos)
		if !ok {
			break
		}
		out = append(out, inner)
		pos = nextPos
	}
	return out
}

func hasUnsafeFeedURLChars(u string) bool {
	for i := 0; i < len(u); i++ {
		c := u[i]
		if c <= 0x20 || c == 0x7f || c == '(' || c == ')' || c == '[' || c == ']' || c == '<' || c == '>' || c == '"' || c == '\'' || c == '`' || c == '\\' {
			return true
		}
		if c >= 0x80 {
			for _, r := range u[i:] {
				if isIgnorableURIRune(r) {
					return true
				}
			}
			break
		}
	}
	return false
}

func isSafePublicHTTPSFeedURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "https://") || len(s) > 2048 {
		return false
	}
	if hasUnsafeFeedURLChars(s) {
		return false
	}
	checkParsed := func(target string) bool {
		u, err := url.Parse(target)
		if err != nil || u.Scheme != "https" || u.User != nil {
			return false
		}
		if port := u.Port(); port != "" && port != "443" {
			return false
		}
		return IsSafePublicHostname(u.Hostname())
	}
	if !checkParsed(s) {
		return false
	}
	if strings.IndexByte(s, '&') >= 0 {
		decoded := decodeURIEntitiesLinear(s)
		if decoded != s {
			if !strings.HasPrefix(decoded, "https://") || len(decoded) > 2048 || hasUnsafeFeedURLChars(decoded) {
				return false
			}
			if !checkParsed(decoded) {
				return false
			}
		}
	}
	return true
}

func sortedMapKeys[V any](m map[string]V) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func extractXMLTagText(xmlSrc, tagName string) string {
	inner, _, ok := findLinearElementInner(xmlSrc, strings.ToLower(tagName), 0)
	if !ok {
		return ""
	}
	trimmed := strings.TrimSpace(inner)
	if strings.HasPrefix(trimmed, "<![CDATA[") && strings.HasSuffix(trimmed, "]]>") {
		trimmed = strings.TrimSpace(trimmed[9 : len(trimmed)-3])
	}
	return stripTagsInlineLinear(trimmed)
}

func formatXMLTwin(rawXML string, xmlSpec *DeclarativeXMLSpec, params map[string]string) (*DeclarativeFormattedDoc, bool) {
	clean := stripInvisibleAndNUL(rawXML)
	if strings.TrimSpace(clean) == "" {
		return nil, false
	}
	if len(xmlSpec.RequireAnyTags) > 0 {
		head := clean
		if len(head) > 65536 {
			head = head[:65536]
		}
		headLow := strings.ToLower(head)
		anyHit := false
		for _, t := range xmlSpec.RequireAnyTags {
			if strings.Contains(headLow, "<"+strings.ToLower(t)) {
				anyHit = true
				break
			}
		}
		if !anyHit {
			return nil, false
		}
	}

	if xmlSpec.Mode == "jats_article" {
		title := SanitizeScrapedMeta(extractXMLTagText(clean, "article-title"))
		if title == "" {
			return nil, false
		}
		abs := SanitizeScrapedMeta(extractXMLTagText(clean, "abstract"))
		bodyInner, _, _ := findLinearElementInner(clean, "body", 0)
		var bodyBlocks []string
		for _, sec := range findAllLinearElementInners(bodyInner, "sec", 60) {
			secTitle := SanitizeScrapedMeta(extractXMLTagText(sec, "title"))
			var paras []string
			for _, p := range findAllLinearElementInners(sec, "p", 100) {
				pt := escapeDeclMarkdownBlock(SanitizeScrapedMeta(stripTagsInlineLinear(p)))
				if pt != "" {
					paras = append(paras, pt)
				}
			}
			if len(paras) > 0 && len(bodyBlocks) < 30 {
				if secTitle != "" {
					bodyBlocks = append(bodyBlocks, "## "+escapeDeclMarkdownBrackets(secTitle)+"\n\n"+strings.Join(paras, "\n\n"))
				} else {
					bodyBlocks = append(bodyBlocks, strings.Join(paras, "\n\n"))
				}
			}
		}
		sections := []string{"# " + escapeDeclMarkdownBrackets(title)}
		if pmcid := sanitizeDeclInlineCodeVal(params["pmcid"]); pmcid != "" {
			sections = append(sections, "- **PMCID**: `"+pmcid+"`")
		}
		if abs != "" {
			sections = append(sections, "## Abstract\n\n"+escapeDeclMarkdownBlock(abs))
		}
		sections = append(sections, bodyBlocks...)
		return &DeclarativeFormattedDoc{
			Title:    SanitizeScrapedMetadataField(title, 512),
			Markdown: strings.Join(sections, "\n\n"),
		}, true
	}

	itemTag := xmlSpec.ItemTag
	if itemTag == "" {
		itemTag = "item"
	}
	blocks := findAllLinearElementInners(clean, itemTag, 500)
	topVars := make(map[string]string, len(params)+4)
	for k, v := range params {
		topVars[k] = v
	}
	topVars["itemCount"] = strconv.Itoa(len(blocks))

	if xmlSpec.ChannelTitleFallbackParam != "" {
		head := clean
		if len(head) > 4000 {
			head = head[:4000]
		}
		if idx := indexFoldASCIIExtract(head, "<"+asciiLowerExtractString(itemTag)); idx >= 0 {
			head = head[:idx]
		}
		ct := extractXMLTagText(head, "title")
		if ct == "" {
			ct = params[xmlSpec.ChannelTitleFallbackParam]
		}
		topVars["channelTitle"] = ct
	}
	if len(xmlSpec.FirstItemVars) > 0 && len(blocks) > 0 {
		for _, vn := range sortedMapKeys(xmlSpec.FirstItemVars) {
			tList := xmlSpec.FirstItemVars[vn]
			got := ""
			for _, tg := range tList {
				got = extractXMLTagText(blocks[0], tg)
				if got != "" {
					break
				}
			}
			if got == "" {
				got = params["host"]
			}
			topVars[vn] = got
		}
	}

	tpl := xmlSpec.TitleTemplate
	if tpl == "" {
		tpl = "{host} ({itemCount})"
	}
	title := SanitizeScrapedMeta(strings.TrimSpace(expandTemplate(tpl, func(k string) string { return topVars[k] })))
	if title == "" {
		return nil, false
	}
	if len(blocks) == 0 {
		if xmlSpec.EmptyText == "" {
			return nil, false
		}
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: SanitizeScrapedMarkdown("# " + escapeDeclMarkdownBrackets(title) + "\n\n" + xmlSpec.EmptyText),
		}, true
	}

	limit := xmlSpec.Limit
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	if limit > len(blocks) {
		limit = len(blocks)
	}
	xmlItemVarKeys := sortedMapKeys(xmlSpec.ItemVars)
	var rows [][]string
	var links []string
	for _, b := range blocks[:limit] {
		rowVars := make(map[string]string, len(topVars)+len(xmlSpec.ItemVars))
		for k, v := range topVars {
			rowVars[k] = v
		}
		for _, ivName := range xmlItemVarKeys {
			ivSpec := xmlSpec.ItemVars[ivName]
			val := ""
			for _, tg := range ivSpec.Tags {
				val = extractXMLTagText(b, tg)
				if val != "" {
					break
				}
			}
			if val != "" && ivSpec.SplitColonPart != nil {
				if cIdx := strings.IndexByte(val, ':'); cIdx > 0 {
					if *ivSpec.SplitColonPart == 0 {
						val = strings.TrimSpace(val[:cIdx])
					} else {
						val = strings.TrimSpace(val[cIdx+1:])
					}
				} else if *ivSpec.SplitColonPart == 0 {
					val = ivSpec.Default
				}
			}
			if ivSpec.SliceMax > 0 && val != "" {
				val = sliceRunesMax(val, ivSpec.SliceMax)
			}
			if val == "" {
				val = ivSpec.Default
			}
			rowVars[ivName] = val
		}
		if xmlSpec.RequireItemVar != "" && strings.TrimSpace(rowVars[xmlSpec.RequireItemVar]) == "" {
			continue
		}
		if xmlSpec.CollectLinkVar != "" {
			lv := strings.TrimSpace(rowVars[xmlSpec.CollectLinkVar])
			if isSafePublicHTTPSFeedURL(lv) {
				links = append(links, lv)
			}
		}
		row := make([]string, len(xmlSpec.Columns))
		for cIdx, c := range xmlSpec.Columns {
			cell := ""
			if strings.HasPrefix(c.Template, "[{") && strings.HasSuffix(c.Template, "})") {
				mid := strings.Index(c.Template, "}]({")
				if mid > 2 && strings.Index(c.Template[mid+4:], "}") == len(c.Template)-(mid+4)-2 {
					labelVar := c.Template[2:mid]
					urlVar := c.Template[mid+4 : len(c.Template)-2]
					lTxt := escapeDeclMarkdownBrackets(strings.TrimSpace(rowVars[labelVar]))
					uTxt := strings.TrimSpace(rowVars[urlVar])
					if isSafePublicHTTPSFeedURL(uTxt) {
						cell = "[" + lTxt + "](" + sanitizeDeclLinkURLVal(uTxt) + ")"
					} else {
						cell = lTxt
					}
				} else {
					cell = strings.TrimSpace(expandSafeMarkdownTemplate(c.Template, func(k string) string { return rowVars[k] }, nil))
				}
			} else {
				cell = strings.TrimSpace(expandSafeMarkdownTemplate(c.Template, func(k string) string { return rowVars[k] }, nil))
			}
			if cell == "" {
				cell = "-"
			}
			row[cIdx] = cell
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, false
	}
	headers := make([]string, len(xmlSpec.Columns))
	for i, c := range xmlSpec.Columns {
		headers[i] = c.Header
	}
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: SanitizeScrapedMarkdown("# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable(headers, rows)),
		Links:    links,
	}, true
}

func extractInertiaDataPageBytes(rawHTML string) ([]byte, bool) {
	idx := strings.Index(rawHTML, "data-page=")
	if idx < 0 {
		return nil, false
	}
	rest := rawHTML[idx+len("data-page="):]
	if len(rest) < 2 || (rest[0] != '"' && rest[0] != '\'') {
		return nil, false
	}
	q := rest[0]
	end := strings.IndexByte(rest[1:], q)
	if end < 0 {
		return nil, false
	}
	unesc := html.UnescapeString(rest[1 : 1+end])
	return []byte(unesc), true
}

func (m *DeclarativeTwinMatch) formatTextTwinWithExt(rawBody string, ext DeclarativeExtractSpec) (*DeclarativeFormattedDoc, bool) {
	if ext.XML != nil {
		return formatXMLTwin(rawBody, ext.XML, m.params)
	}
	if ext.JSONSource == "inertia_data_page" {
		return m.formatJSONTwin(rawBody, ext)
	}
	if isLikelyHTMLSoft404(rawBody) {
		return nil, false
	}
	fallbackTitle := strings.TrimSpace(expandTemplate(ext.TitleTemplate, func(k string) string { return m.params[k] }))
	safeHeadingTitle := escapeDeclMarkdownBrackets(SanitizeScrapedMeta(fallbackTitle))
	prepared := ConvertEmbeddedHTMLInMarkdownDoc(dsl.NormalizeBlankLineBeforeFences(stripInvisibleAndNUL(rawBody)))
	md := strings.TrimSpace(SanitizeScrapedMarkdown(prepared))
	if md == "" {
		return nil, false
	}
	if safeHeadingTitle != "" && !strings.HasPrefix(md, "# ") {
		md = "# " + safeHeadingTitle + "\n\n" + md
	}
	return &DeclarativeFormattedDoc{Title: fallbackTitle, Markdown: md}, true
}

func (m *DeclarativeTwinMatch) formatJSONTwin(rawBody string, ext DeclarativeExtractSpec) (*DeclarativeFormattedDoc, bool) {
	if ext.JSONSource == "inertia_data_page" {
		jb, ok := extractInertiaDataPageBytes(rawBody)
		if !ok {
			return nil, false
		}
		return m.formatJSONBytesTwin(jb, ext)
	}
	return m.formatJSONBytesTwin([]byte(rawBody), ext)
}

func renderTableColumnCell(itemObj map[string]any, col DeclarativeTableColumn, lookup func(string) string, isComposedVar func(string) bool) string {
	if col.Template != "" {
		if col.Code {
			rendered := stripInvisibleAndNUL(strings.TrimSpace(expandTemplate(col.Template, lookup)))
			if rendered == "" {
				return "-"
			}
			return "`" + sanitizeDeclInlineCodeVal(rendered) + "`"
		}
		rendered := stripInvisibleAndNUL(strings.TrimSpace(expandSafeMarkdownTemplate(col.Template, lookup, isComposedVar)))
		if rendered == "" {
			return "-"
		}
		return rendered
	}
	if col.Format == "paired_percent" {
		outcomes := parseJSONStringArrayField(itemObj[col.OutcomesField], col.DefaultOutcomes)
		prices := parseJSONFloatArrayField(itemObj[col.PricesField])
		parts := make([]string, 0, len(outcomes))
		for idx, o := range outcomes {
			safeOutcome := escapeDeclMarkdownBrackets(SanitizeScrapedMeta(o))
			if safeOutcome == "" {
				safeOutcome = "-"
			}
			if idx < len(prices) && !math.IsNaN(prices[idx]) && !math.IsInf(prices[idx], 0) {
				parts = append(parts, fmt.Sprintf("%s: %.1f%%", safeOutcome, prices[idx]*100.0))
			} else {
				parts = append(parts, safeOutcome)
			}
		}
		if len(parts) == 0 {
			return "-"
		}
		return strings.Join(parts, " · ")
	}

	val := ""
	for _, p := range col.Paths {
		raw := getByDotPath(itemObj, p)
		if raw == nil {
			continue
		}
		switch col.Format {
		case "usd_compact":
			val = formatUSDCompact(raw)
		case "int_comma":
			if f, ok := jsonValueToFloat(raw); ok {
				if n, okN := safeRoundInt64(f); okN {
					val = formatIntComma(n)
				}
			}
		case "bytes_human":
			val = formatBytesHuman(raw)
		case "epoch_ms_date":
			if f, ok := jsonValueToFloat(raw); ok && f > 0 && f <= float64(maxSafeEpochMillisExtract) {
				if ms, okMS := safeFloatToInt64(f); okMS {
					val = time.UnixMilli(ms).UTC().Format("2006-01-02")
				}
			}
		case "strip_tags":
			val = stripTagsInlineLinear(jsonScalarToString(raw))
		default:
			val = strings.TrimSpace(jsonScalarToString(raw))
		}
		if val != "" {
			break
		}
	}
	if col.StripPrefix != "" && len(val) >= len(col.StripPrefix) && strings.EqualFold(val[:len(col.StripPrefix)], col.StripPrefix) {
		val = val[len(col.StripPrefix):]
	}
	if val == "" && col.FallbackVar != "" {
		val = strings.TrimSpace(lookup(col.FallbackVar))
	}
	val = stripInvisibleAndNUL(val)
	if col.SliceMax > 0 && val != "" {
		val = sliceRunesMax(val, col.SliceMax)
	}
	if val == "" {
		return "-"
	}
	if col.Code {
		return "`" + sanitizeDeclInlineCodeVal(val) + "`"
	}
	return escapeDeclMarkdownBrackets(val)
}

func parseJSONStringArrayField(raw any, fallback []string) []string {
	var v = raw
	if s, isStr := raw.(string); isStr {
		if dec, ok := decodeJSONWithNumbers([]byte(s)); ok {
			v = dec
		}
	}
	if arr, isArr := v.([]any); isArr {
		capLen := len(arr)
		if capLen > 50 {
			capLen = 50
		}
		out := make([]string, 0, capLen)
		for _, el := range arr[:capLen] {
			out = append(out, jsonScalarToString(el))
		}
		return out
	}
	return append([]string(nil), fallback...)
}

func parseJSONFloatArrayField(raw any) []float64 {
	var v = raw
	if s, isStr := raw.(string); isStr {
		if dec, ok := decodeJSONWithNumbers([]byte(s)); ok {
			v = dec
		}
	}
	if arr, isArr := v.([]any); isArr {
		capLen := len(arr)
		if capLen > 50 {
			capLen = 50
		}
		out := make([]float64, capLen)
		for i, el := range arr[:capLen] {
			if f, ok := jsonValueToFloat(el); ok {
				out[i] = f
			} else {
				out[i] = math.NaN()
			}
		}
		return out
	}
	return nil
}

func formatBytesHuman(raw any) string {
	f, ok := jsonValueToFloat(raw)
	if !ok || f <= 0 {
		return "-"
	}
	if f > 1048576 {
		return fmt.Sprintf("%.1f MB", f/1048576.0)
	}
	return fmt.Sprintf("%d KB", int64(math.Round(f/1024.0)))
}

func reconstructInvertedAbstract(raw any) string {
	obj, isObj := raw.(map[string]any)
	if !isObj {
		return ""
	}
	words := make([]string, 10000)
	maxIdx := -1
	entries := 0
	for _, token := range sortedMapKeys(obj) {
		posAny := obj[token]
		entries++
		if entries > 5000 {
			break
		}
		arr, isA := posAny.([]any)
		if !isA {
			continue
		}
		for _, p := range arr {
			if pf, ok := jsonValueToFloat(p); ok && pf >= 0 && pf < float64(len(words)) {
				idx := int(pf)
				words[idx] = token
				if idx > maxIdx {
					maxIdx = idx
				}
			}
		}
	}
	if maxIdx < 0 {
		return ""
	}
	var nonEmpty []string
	for i := 0; i <= maxIdx; i++ {
		if words[i] != "" {
			nonEmpty = append(nonEmpty, words[i])
		}
	}
	return strings.TrimSpace(strings.Join(nonEmpty, " "))
}

func extractGitlabBlobPlainSource(raw any) string {
	s, isS := raw.(string)
	if !isS || s == "" {
		return ""
	}
	preInner, _, ok := findLinearElementInner(s, "pre", 0)
	if !ok {
		return ""
	}
	codeInner, _, okC := findLinearElementInner(preInner, "code", 0)
	if !okC {
		codeInner = preInner
	}
	var sb strings.Builder
	sb.Grow(len(codeInner))
	i := 0
	n := len(codeInner)
	cachedGt := strings.IndexByte(codeInner, '>')
	for i < n {
		if codeInner[i] != '<' {
			sb.WriteByte(codeInner[i])
			i++
			continue
		}
		if cachedGt < i+1 {
			rel := strings.IndexByte(codeInner[i+1:], '>')
			if rel < 0 {
				sb.WriteString(codeInner[i:])
				break
			}
			cachedGt = i + 1 + rel
		}
		i = cachedGt + 1
	}
	plain := html.UnescapeString(strings.ReplaceAll(sb.String(), "&#x000A;", "\n"))
	plain = strings.TrimRight(strings.ReplaceAll(plain, "\r\n", "\n"), " \t\n")
	if strings.TrimSpace(plain) == "" {
		return ""
	}
	return plain
}

// isSECodePrecedingLine reports whether a line allows an immediately following 4-space/tab
// parseSELanguageHint parses a Stack Exchange language hint comment such as
// `<!-- language: lang-c++ -->` or `<!-- language-all: lang-java -->`, returning a
// sanitized Markdown fence info string and true when the line is a language hint comment.
func parseSELanguageHint(line string) (string, bool) {
	tr := strings.TrimSpace(line)
	if !strings.HasPrefix(tr, "<!--") || !strings.HasSuffix(tr, "-->") || len(tr) < 7 {
		return "", false
	}
	inner := strings.TrimSpace(tr[4 : len(tr)-3])
	low := strings.ToLower(inner)
	var raw string
	switch {
	case strings.HasPrefix(low, "language-all:"):
		raw = strings.TrimSpace(low[len("language-all:"):])
	case strings.HasPrefix(low, "language:"):
		raw = strings.TrimSpace(low[len("language:"):])
	default:
		return "", false
	}
	raw = strings.TrimPrefix(raw, "lang-")
	raw = strings.TrimPrefix(raw, "prettify-")
	switch raw {
	case "c++":
		return "cpp", true
	case "c#":
		return "csharp", true
	case "f#":
		return "fsharp", true
	case "js":
		return "javascript", true
	case "py":
		return "python", true
	case "rb":
		return "ruby", true
	case "sh", "bsh":
		return "bash", true
	case "vb":
		return "vbnet", true
	case "", "none", "default":
		return "", true
	}
	if len(raw) > 24 {
		return "", true
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '+' || c == '.' || c == '-') {
			return "", true
		}
	}
	return raw, true
}

// isSECodePrecedingLine reports whether a line can legally precede a 4-space/tab
// indented line to open a Stack Exchange code block (blank line, HTML comment like
// `<!-- language: lang-c++ -->`, or a standalone closing/void HTML block tag).
func isSECodePrecedingLine(line string) bool {
	tr := strings.TrimSpace(line)
	if tr == "" {
		return true
	}
	if strings.HasPrefix(tr, "<!--") && strings.HasSuffix(tr, "-->") {
		return true
	}
	low := strings.ToLower(tr)
	switch low {
	case "<br>", "<br/>", "<br />", "<hr>", "<hr/>", "<hr />",
		"</p>", "</div>", "</blockquote>", "</ul>", "</ol>", "</table>", "</pre>", "</details>", "</summary>":
		return true
	}
	return false
}

func cleanStackExchangeMarkdown(raw any) string {
	s, isS := raw.(string)
	if !isS || strings.TrimSpace(s) == "" {
		return ""
	}
	decoded := html.UnescapeString(strings.ReplaceAll(s, "\r\n", "\n"))
	lines := strings.Split(decoded, "\n")
	out := make([]string, 0, len(lines)+8)
	inFence := false
	inIndented := false
	canStartIndented := true
	pendingLang := ""
	closeIndented := func() {
		if !inIndented {
			return
		}
		// Keep trailing blank lines outside the closing fence.
		trailingBlanks := 0
		for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
			out = out[:len(out)-1]
			trailingBlanks++
		}
		out = append(out, "```")
		for k := 0; k < trailingBlanks; k++ {
			out = append(out, "")
		}
		inIndented = false
	}
	for _, line := range lines {
		tr := strings.TrimLeft(line, " \t")
		isBlank := strings.TrimSpace(line) == ""
		if !inFence {
			if lang, isHint := parseSELanguageHint(line); isHint {
				closeIndented()
				pendingLang = lang
				canStartIndented = true
				continue
			}
		}
		if !inIndented && (strings.HasPrefix(tr, "```") || strings.HasPrefix(tr, "~~~")) {
			if !inFence && len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
				out = append(out, "")
			}
			inFence = !inFence
			pendingLang = ""
			out = append(out, line)
			canStartIndented = false
			continue
		}
		if inFence {
			out = append(out, line)
			canStartIndented = isSECodePrecedingLine(line)
			continue
		}
		isIndented := strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t")
		if inIndented {
			if isIndented {
				if strings.HasPrefix(line, "    ") {
					out = append(out, line[4:])
				} else {
					out = append(out, line[1:])
				}
				canStartIndented = false
				continue
			}
			if isBlank {
				out = append(out, "")
				canStartIndented = true
				continue
			}
			closeIndented()
			if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
				out = append(out, "")
			}
		} else if isIndented && canStartIndented {
			inIndented = true
			if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
				out = append(out, "")
			}
			out = append(out, "```"+pendingLang)
			pendingLang = ""
			if strings.HasPrefix(line, "    ") {
				out = append(out, line[4:])
			} else {
				out = append(out, line[1:])
			}
			canStartIndented = false
			continue
		}
		for _, tag := range []string{"<sub>", "</sub>", "<sup>", "</sup>", "<kbd>", "</kbd>"} {
			line = strings.ReplaceAll(line, tag, "")
		}
		if !isBlank {
			pendingLang = ""
		}
		out = append(out, dsl.ResolveSEProtocolRelativeLinks(line))
		canStartIndented = isSECodePrecedingLine(line)
	}
	closeIndented()
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func lookupPubchemTocField(obj map[string]any, targetHeading string, depth int) string {
	if depth > 8 {
		return ""
	}
	secs, isA := obj["Section"].([]any)
	if !isA {
		return ""
	}
	for _, rs := range secs {
		so, okS := rs.(map[string]any)
		if !okS {
			continue
		}
		if jsonScalarToString(so["TOCHeading"]) == targetHeading {
			if infoArr, isI := so["Information"].([]any); isI && len(infoArr) > 0 {
				if ioObj, okIO := infoArr[0].(map[string]any); okIO {
					if valObj, okVO := ioObj["Value"].(map[string]any); okVO {
						if smArr, isSM := valObj["StringWithMarkup"].([]any); isSM && len(smArr) > 0 {
							if sm0, ok0 := smArr[0].(map[string]any); ok0 {
								if s := strings.TrimSpace(jsonScalarToString(sm0["String"])); s != "" {
									return s
								}
							}
						}
					}
				}
			}
		}
		if sub := lookupPubchemTocField(so, targetHeading, depth+1); sub != "" {
			return sub
		}
	}
	return ""
}

func formatExtractedJSONValue(raw any, spec DeclarativeVarSpec, origURL string) string {
	if raw == nil {
		return ""
	}
	if spec.PreferWhere != nil {
		arr, isArr := raw.([]any)
		if !isArr {
			return ""
		}
		picked := selectPreferWhereElement(arr, spec.PreferWhere)
		if picked == nil {
			return ""
		}
		raw = picked
		if spec.SubField != "" {
			raw = getByDotPath(picked, spec.SubField)
			spec.SubField = ""
		}
		spec.PreferWhere = nil
		if raw == nil {
			return ""
		}
	}
	switch spec.Format {
	case "int_comma":
		if f, ok := jsonValueToFloat(raw); ok {
			if n, okN := safeRoundInt64(f); okN {
				return formatIntComma(n)
			}
		}
		return ""
	case "usd_compact":
		return formatUSDCompact(raw)
	case "usd_per_million_tokens":
		return formatUSDPerMillionTokens(raw)
	case "date_parts":
		arr, isArr := raw.([]any)
		if !isArr || len(arr) == 0 {
			return ""
		}
		parts := make([]string, 0, len(arr))
		for idx, el := range arr {
			f, ok := jsonValueToFloat(el)
			if !ok {
				continue
			}
			n, okN := safeFloatToInt64(f)
			if !okN {
				continue
			}
			if idx == 0 {
				parts = append(parts, strconv.FormatInt(n, 10))
			} else {
				parts = append(parts, fmt.Sprintf("%02d", n))
			}
		}
		return strings.Join(parts, "-")
	case "array_len":
		if arr, isA := raw.([]any); isA {
			return strconv.Itoa(len(arr))
		}
		return ""
	case "array_len_comma":
		if arr, isA := raw.([]any); isA {
			return formatIntComma(int64(len(arr)))
		}
		return ""
	case "object_keys":
		obj, isO := raw.(map[string]any)
		if !isO || len(obj) == 0 {
			return ""
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if spec.Limit > 0 && len(keys) > spec.Limit {
			keys = keys[:spec.Limit]
		} else if len(keys) > 200 {
			keys = keys[:200]
		}
		if spec.ItemWrap != "" {
			for i, k := range keys {
				cleanK := k
				if spec.ItemWrap == "`" {
					cleanK = sanitizeDeclInlineCodeVal(cleanK)
				}
				keys[i] = spec.ItemWrap + cleanK + spec.ItemWrap
			}
		} else if strings.Contains(spec.Join, "`") {
			for i, k := range keys {
				keys[i] = sanitizeDeclInlineCodeVal(k)
			}
		}
		sep := spec.Join
		if sep == "" {
			sep = ", "
		}
		return strings.Join(keys, sep)
	case "epoch_sec_date":
		if f, ok := jsonValueToFloat(raw); ok && f > 0 && f <= float64(maxSafeEpochSecsExtract) {
			if sec, okS := safeFloatToInt64(f); okS {
				return time.Unix(sec, 0).UTC().Format("2006-01-02")
			}
		}
		return ""
	case "epoch_ms_date":
		if f, ok := jsonValueToFloat(raw); ok && f > 0 && f <= float64(maxSafeEpochMillisExtract) {
			if ms, okMS := safeFloatToInt64(f); okMS {
				return time.UnixMilli(ms).UTC().Format("2006-01-02")
			}
		}
		return ""
	case "bytes_human":
		return formatBytesHuman(raw)
	case "inverted_abstract":
		return reconstructInvertedAbstract(raw)
	case "gitlab_blob_html":
		return extractGitlabBlobPlainSource(raw)
	case "html_to_md":
		s, isS := raw.(string)
		if !isS || strings.TrimSpace(s) == "" {
			return ""
		}
		if strings.IndexByte(s, '<') < 0 && strings.IndexByte(s, '&') < 0 {
			return strings.TrimSpace(SanitizeMarkdown(s, origURL))
		}
		doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+s+"</body></html>", FullExtractOptions{
			BaseURL:         origURL,
			OnlyMainContent: false,
			IncludeImages:   true,
			IsFragment:      true,
		})
		if strings.TrimSpace(doc.Markdown) != "" {
			return strings.TrimSpace(doc.Markdown)
		}
		return stripTagsInlineLinear(stripScriptsStylesNoscriptDeclHTML(s))
	case "se_markdown":
		return cleanStackExchangeMarkdown(raw)
	case "fiscal_mmdd":
		s := strings.TrimSpace(jsonScalarToString(raw))
		if len(s) == 4 {
			return s[:2] + "/" + s[2:]
		}
		return ""
	}

	if arr, isArr := raw.([]any); isArr {
		lim := spec.Limit
		if lim <= 0 || lim > 500 {
			lim = 500
		}
		if lim > len(arr) {
			lim = len(arr)
		}
		var items []string
		for _, el := range arr[:lim] {
			itemStr := ""
			if spec.SubFieldsJoin != nil {
				if obj, okObj := el.(map[string]any); okObj {
					var subParts []string
					for _, sf := range spec.SubFieldsJoin.Fields {
						if sv := strings.TrimSpace(jsonScalarToString(obj[sf])); sv != "" {
							subParts = append(subParts, sv)
						}
					}
					if len(subParts) > 0 {
						itemStr = strings.Join(subParts, spec.SubFieldsJoin.Sep)
					} else if spec.SubFieldsJoin.FallbackField != "" {
						itemStr = jsonScalarToString(obj[spec.SubFieldsJoin.FallbackField])
					}
				}
			} else if spec.SubField != "" {
				if obj, okObj := el.(map[string]any); okObj {
					itemStr = jsonScalarToString(getByDotPath(obj, spec.SubField))
				}
			} else {
				itemStr = jsonScalarToString(el)
			}
			if itemStr != "" {
				if spec.ItemWrap != "" {
					cleanItem := itemStr
					if spec.ItemWrap == "`" {
						cleanItem = sanitizeDeclInlineCodeVal(cleanItem)
					}
					itemStr = spec.ItemWrap + cleanItem + spec.ItemWrap
				} else if strings.Contains(spec.Join, "`") {
					itemStr = sanitizeDeclInlineCodeVal(itemStr)
				}
				items = append(items, itemStr)
			}
		}
		if len(items) == 0 {
			return ""
		}
		if spec.Join != "" {
			return strings.Join(items, spec.Join)
		}
		return items[0]
	}

	return jsonScalarToString(raw)
}

func decodeJSONWithNumbers(raw []byte) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	return v, true
}

func extractOrderedObjectKeys(raw []byte, pathSegs []string) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	keys, _ := walkOrderedJSONKeys(dec, pathSegs)
	return keys
}

func walkOrderedJSONKeys(dec *json.Decoder, segs []string) ([]string, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, isDelim := tok.(json.Delim)
	if !isDelim {
		return nil, nil
	}
	if len(segs) == 0 {
		if delim != '{' {
			return nil, skipJSONCompositeRest(dec, delim)
		}
		var keys []string
		for dec.More() {
			kt, kErr := dec.Token()
			if kErr != nil {
				return keys, kErr
			}
			if ks, ok := kt.(string); ok {
				keys = append(keys, ks)
			}
			if err := skipJSONValue(dec); err != nil {
				return keys, err
			}
		}
		_, _ = dec.Token()
		return keys, nil
	}

	head := segs[0]
	switch delim {
	case '{':
		var found []string
		for dec.More() {
			kt, kErr := dec.Token()
			if kErr != nil {
				return nil, kErr
			}
			ks, _ := kt.(string)
			if ks == head && found == nil {
				res, rErr := walkOrderedJSONKeys(dec, segs[1:])
				if rErr != nil {
					return res, rErr
				}
				found = res
			} else {
				if err := skipJSONValue(dec); err != nil {
					return nil, err
				}
			}
		}
		_, _ = dec.Token()
		return found, nil
	case '[':
		wantIdx, convErr := strconv.Atoi(head)
		if convErr != nil || wantIdx < 0 {
			return nil, skipJSONCompositeRest(dec, '[')
		}
		idx := 0
		var found []string
		for dec.More() {
			if idx == wantIdx {
				res, rErr := walkOrderedJSONKeys(dec, segs[1:])
				if rErr != nil {
					return res, rErr
				}
				found = res
			} else {
				if err := skipJSONValue(dec); err != nil {
					return nil, err
				}
			}
			idx++
		}
		_, _ = dec.Token()
		return found, nil
	}
	return nil, nil
}

func skipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, isDelim := tok.(json.Delim); isDelim {
		return skipJSONCompositeRest(dec, delim)
	}
	return nil
}

func skipJSONCompositeRest(dec *json.Decoder, open json.Delim) error {
	depth := 1
	_ = open
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if d, isDelim := tok.(json.Delim); isDelim {
			if d == '{' || d == '[' {
				depth++
			} else if d == '}' || d == ']' {
				depth--
			}
		}
	}
	return nil
}

func getByDotPath(root any, dotPath string) any {
	if dotPath == "" || root == nil {
		return root
	}
	cur := root
	for _, seg := range strings.Split(dotPath, ".") {
		if cur == nil {
			return nil
		}
		switch typed := cur.(type) {
		case map[string]any:
			cur = typed[seg]
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(typed) {
				return nil
			}
			cur = typed[idx]
		default:
			return nil
		}
	}
	return cur
}

func jsonScalarToString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case json.Number:
		s := t.String()
		if strings.IndexByte(s, '.') >= 0 || strings.IndexByte(s, 'e') >= 0 || strings.IndexByte(s, 'E') >= 0 {
			if f, err := t.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return strconv.FormatFloat(f, 'f', -1, 64)
			}
		}
		return s
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func jsonValueToFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case json.Number:
		f, err := t.Float64()
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	case float64:
		return t, !math.IsNaN(t) && !math.IsInf(t, 0)
	case string:
		trimmed := strings.TrimSpace(t)
		if trimmed == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(trimmed, 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		return 0, false
	}
}

func isJSONTruthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case json.Number:
		f, err := t.Float64()
		return err == nil && f != 0 && !math.IsNaN(f)
	case float64:
		return t != 0 && !math.IsNaN(t)
	default:
		return true
	}
}

func formatIntComma(n int64) string {
	neg := n < 0
	if neg {
		if n == math.MinInt64 {
			return strconv.FormatInt(n, 10)
		}
		n = -n
	}
	raw := strconv.FormatInt(n, 10)
	if len(raw) <= 3 {
		if neg {
			return "-" + raw
		}
		return raw
	}
	var sb strings.Builder
	if neg {
		sb.WriteByte('-')
	}
	rem := len(raw) % 3
	if rem > 0 {
		sb.WriteString(raw[:rem])
		if len(raw) > rem {
			sb.WriteByte(',')
		}
	}
	for i := rem; i < len(raw); i += 3 {
		if i > rem {
			sb.WriteByte(',')
		}
		sb.WriteString(raw[i : i+3])
	}
	return sb.String()
}

func formatUSDCompact(v any) string {
	num, ok := jsonValueToFloat(v)
	if !ok {
		return ""
	}
	abs := math.Abs(num)
	sign := ""
	if num < 0 {
		sign = "-"
	}
	if abs >= 1e9 {
		return fmt.Sprintf("%s$%.2fB", sign, abs/1e9)
	}
	if abs >= 1e6 {
		return fmt.Sprintf("%s$%.2fM", sign, abs/1e6)
	}
	if abs >= 1e3 {
		if n, okN := safeRoundInt64(abs); okN {
			return fmt.Sprintf("%s$%s", sign, formatIntComma(n))
		}
		return ""
	}
	return fmt.Sprintf("%s$%.2f", sign, abs)
}

func formatUSDPerMillionTokens(v any) string {
	num, ok := jsonValueToFloat(v)
	if !ok || num < 0 {
		return ""
	}
	if num == 0 {
		return "$0.00 / 1M tokens"
	}
	scaled := num * 1_000_000.0
	if math.IsNaN(scaled) || math.IsInf(scaled, 0) {
		return ""
	}
	return fmt.Sprintf("$%.2f / 1M tokens", scaled)
}

func stripLeadingMarkdownH1(md string) string {
	norm := strings.ReplaceAll(md, "\r\n", "\n")
	if !strings.HasPrefix(norm, "# ") {
		return md
	}
	nl := strings.IndexByte(norm, '\n')
	if nl < 0 {
		return md
	}
	trimmed := strings.TrimSpace(norm[nl+1:])
	if trimmed == "" {
		return md
	}
	return trimmed
}

func demoteLeadingMarkdownH1(md string) string {
	norm := strings.TrimSpace(strings.ReplaceAll(md, "\r\n", "\n"))
	if strings.HasPrefix(norm, "# ") {
		return "## " + norm[2:]
	}
	return md
}

func applyStringFormat(s, format string) string {
	switch format {
	case "trim":
		return strings.TrimSpace(s)
	case "strip_tags":
		return stripTagsInlineLinear(s)
	case "strip_leading_h1":
		return stripLeadingMarkdownH1(s)
	case "demote_h1":
		return demoteLeadingMarkdownH1(s)
	case "jats_abstract":
		cleaned := stripTagsInlineLinear(s)
		if len(cleaned) >= 9 && strings.EqualFold(cleaned[:8], "abstract") && (cleaned[8] == ' ' || cleaned[8] == '\t') {
			cleaned = strings.TrimSpace(cleaned[9:])
		}
		return cleaned
	default:
		return s
	}
}

func stripLeadingYAMLFrontmatter(s string) string {
	norm := strings.ReplaceAll(s, "\r\n", "\n")
	if !strings.HasPrefix(norm, "---") {
		return s
	}
	searchCap := len(norm)
	if searchCap > 1510 {
		searchCap = 1510
	}
	window := norm[:searchCap]
	closeIdx := strings.Index(window[3:], "\n---")
	if closeIdx < 0 {
		return s
	}
	afterDash := 3 + closeIdx + 4
	if afterDash >= len(norm) || norm[afterDash] != '\n' {
		return s
	}
	for afterDash < len(norm) && norm[afterDash] == '\n' {
		afterDash++
	}
	return norm[afterDash:]
}

func collapseNewlinesWithIndent(s, indent string) string {
	var out strings.Builder
	out.Grow(len(s) + 8)
	prevNL := false
	for i := 0; i < len(s); i++ {
		if s[i] == '\r' {
			continue
		}
		if s[i] == '\n' {
			if !prevNL {
				out.WriteByte('\n')
				out.WriteString(indent)
				prevNL = true
			}
			continue
		}
		prevNL = false
		out.WriteByte(s[i])
	}
	return out.String()
}

func sliceRunesMax(s string, maxUnits int) string {
	if maxUnits <= 0 || len(s) <= maxUnits {
		return s
	}
	units := 0
	for byteIdx := 0; byteIdx < len(s); {
		r, width := utf8.DecodeRuneInString(s[byteIdx:])
		uLen := 1
		if r > 0xFFFF {
			uLen = 2
		}
		if units+uLen > maxUnits {
			return s[:byteIdx]
		}
		units += uLen
		byteIdx += width
	}
	return s
}

func escapeDeclarativeGFMCell(val string, maxLen int) string {
	if maxLen <= 0 {
		maxLen = 180
	}
	clean := strings.ReplaceAll(val, "\r", " ")
	clean = strings.ReplaceAll(clean, "\n", " ")
	clean = strings.ReplaceAll(clean, "|", "\\|")
	clean = strings.Join(strings.Fields(clean), " ")
	if clean == "" {
		return "-"
	}
	return dsl.CutTableCell(clean, maxLen)
}

func formatDeclarativeGFMTable(headers []string, rows [][]string) string {
	if len(headers) == 0 || len(rows) == 0 {
		return ""
	}
	headCells := make([]string, len(headers))
	sepCells := make([]string, len(headers))
	for i, h := range headers {
		headCells[i] = escapeDeclarativeGFMCell(h, 80)
		sepCells[i] = "---"
	}
	lines := make([]string, 0, len(rows)+2)
	lines = append(lines, "| "+strings.Join(headCells, " | ")+" |")
	lines = append(lines, "| "+strings.Join(sepCells, " | ")+" |")
	for _, r := range rows {
		cells := make([]string, len(headers))
		for i := range headers {
			v := ""
			if i < len(r) {
				v = r[i]
			}
			cells[i] = escapeDeclarativeGFMCell(v, 180)
		}
		lines = append(lines, "| "+strings.Join(cells, " | ")+" |")
	}
	return strings.Join(lines, "\n")
}

func safeDeclarativeFence(code, lang string) string {
	maxTicks := 2
	run := 0
	for i := 0; i < len(code); i++ {
		if code[i] == '`' {
			run++
			if run > maxTicks {
				maxTicks = run
			}
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", maxTicks+1)
	norm := strings.TrimRight(strings.ReplaceAll(code, "\r\n", "\n"), " \t\n")
	return fence + lang + "\n" + norm + "\n" + fence
}

var declarativeCodeFenceMap = map[string]string{
	"ts": "ts", "tsx": "tsx", "js": "js", "jsx": "jsx", "mjs": "js", "cjs": "js",
	"py": "python", "go": "go", "rs": "rust", "rb": "ruby", "java": "java", "kt": "kotlin",
	"swift": "swift", "c": "c", "h": "c", "cpp": "cpp", "hpp": "cpp", "cs": "csharp",
	"php": "php", "sh": "bash", "bash": "bash", "zsh": "zsh", "ps1": "powershell",
	"yaml": "yaml", "yml": "yaml", "toml": "toml", "json": "json", "sql": "sql",
	"graphql": "graphql", "proto": "protobuf", "tf": "hcl", "hcl": "hcl", "nix": "nix",
	"zig": "zig", "lua": "lua", "ex": "elixir", "exs": "elixir", "erl": "erlang",
	"css": "css", "scss": "scss", "html": "html", "xml": "xml",
}

func detectDeclarativeFenceLang(filePath string) (string, bool) {
	base := filePath
	if idx := strings.LastIndexByte(filePath, '/'); idx >= 0 {
		base = filePath[idx+1:]
	}
	lower := strings.ToLower(base)
	if lower == "dockerfile" || strings.HasPrefix(lower, "dockerfile.") {
		return "dockerfile", false
	}
	if lower == "makefile" || lower == "gnumakefile" {
		return "makefile", false
	}
	dot := strings.LastIndexByte(lower, '.')
	if dot < 0 || dot == len(lower)-1 {
		return "", false
	}
	ext := lower[dot+1:]
	if ext == "md" || ext == "mdx" || ext == "markdown" {
		return "markdown", true
	}
	if mapped, ok := declarativeCodeFenceMap[ext]; ok {
		return mapped, false
	}
	return ext, false
}
