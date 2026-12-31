// Domain- and framework-specific HTML/Markdown extractors (Substack preload, Hacker News threads,
// LaTeX/GFM callouts, Sphinx/VitePress code fences, GitHub, arXiv, StackExchange, IETF RFC, MediaWiki, MDN).
package extract

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/htmlquote"
)

type substackPreload struct {
	title         string
	subtitle      string
	author        string
	publishedTime string
	bodyHTML      string
}

func extractSubstackPreloadData(rawHTML string) *substackPreload {
	if !strings.Contains(rawHTML, "preloads-json") && !(strings.Contains(rawHTML, "window._preloads") && strings.Contains(rawHTML, "body_html")) {
		return nil
	}
	readFromData := func(data any) *substackPreload {
		d, ok := data.(map[string]any)
		if !ok {
			return nil
		}
		var post map[string]any
		if p, ok := d["post"].(map[string]any); ok {
			post = p
		} else if fd, ok := d["feedData"].(map[string]any); ok {
			if ip, ok := fd["initialPost"].(map[string]any); ok {
				post, _ = ip["post"].(map[string]any)
			}
		}
		if post == nil {
			return nil
		}
		bodyHTML, _ := post["body_html"].(string)
		bodyHTML = strings.TrimSpace(bodyHTML)
		title, _ := post["title"].(string)
		title = strings.TrimSpace(title)
		subtitle, _ := post["subtitle"].(string)
		subtitle = strings.TrimSpace(subtitle)
		pubTime, _ := post["post_date"].(string)
		pubTime = strings.TrimSpace(pubTime)
		author := ""
		if bylines, ok := post["publishedBylines"].([]any); ok && len(bylines) > 0 {
			if b0, ok := bylines[0].(map[string]any); ok {
				if nm, ok := b0["name"].(string); ok {
					author = strings.TrimSpace(nm)
				}
			}
		}
		if bodyHTML == "" && title == "" {
			return nil
		}
		return &substackPreload{
			title:         title,
			subtitle:      subtitle,
			author:        author,
			publishedTime: pubTime,
			bodyHTML:      bodyHTML,
		}
	}

	if strings.Contains(rawHTML, "preloads-json") {
		preloadStr := ""
		replaceHTMLTagBlocksLinear(rawHTML, "script", func(_, attrStr, inner string) string {
			if preloadStr == "" && strings.EqualFold(parseTagAttrs(attrStr)["id"], "preloads-json") {
				preloadStr = inner
			}
			return ""
		}, maxHTMLScanChars)
		if preloadStr != "" {
			var parsed any
			if err := json.Unmarshal([]byte(preloadStr), &parsed); err == nil {
				if res := readFromData(parsed); res != nil {
					return res
				}
			}
		}
	}

	if markerIdx := strings.Index(rawHTML, "window._preloads"); markerIdx >= 0 {
		const parsePrefix = `JSON.parse("`
		relParse := strings.Index(rawHTML[markerIdx:], parsePrefix)
		if relParse >= 0 && relParse < 200 {
			start := markerIdx + relParse + len(parsePrefix)
			maxEnd := start + 1_500_000
			if maxEnd > len(rawHTML) {
				maxEnd = len(rawHTML)
			}
			i := start
			for i < maxEnd {
				if rawHTML[i] == '\\' {
					i += 2
				} else if rawHTML[i] == '"' {
					break
				} else {
					i++
				}
			}
			if i < maxEnd {
				var jsonStr string
				if err := json.Unmarshal([]byte(`"`+rawHTML[start:i]+`"`), &jsonStr); err == nil {
					var parsed any
					if err := json.Unmarshal([]byte(jsonStr), &parsed); err == nil {
						if res := readFromData(parsed); res != nil {
							return res
						}
					}
				}
			}
		}
	}
	return nil
}

func hasClassToken(attrStr, tokenLower string) bool {
	cls := strings.ToLower(parseTagAttrs(attrStr)["class"])
	if cls == "" {
		return false
	}
	for _, tok := range strings.Fields(cls) {
		if tok == tokenLower {
			return true
		}
	}
	return false
}

func findFirstClassSubtreeLinear(rawHTML string, tagNames []string, classTokenLower string) (inner string, endIdx int, ok bool) {
	tagSet := make(map[string]bool, len(tagNames))
	for _, t := range tagNames {
		tagSet[t] = true
	}
	matchTag := ""
	depth := 0
	innerStart := -1
	scanHTMLTagsLinear(rawHTML, func(tag scannedTag) bool {
		if !tagSet[tag.tagNameLower] {
			return true
		}
		if matchTag == "" {
			if tag.isClosing || tag.isSelfClosing {
				return true
			}
			if hasClassToken(tag.attrs, classTokenLower) {
				matchTag = tag.tagNameLower
				depth = 1
				innerStart = tag.end
			}
			return true
		}
		if tag.tagNameLower != matchTag {
			return true
		}
		if tag.isClosing {
			depth--
			if depth == 0 {
				inner = rawHTML[innerStart:tag.index]
				endIdx = tag.end
				ok = true
				return false
			}
		} else if !tag.isSelfClosing {
			depth++
		}
		return true
	}, maxHTMLScanChars, false)
	return inner, endIdx, ok
}

func findFirstAnchorInFragment(frag string) (href, text string, ok bool) {
	replacePairedHTMLElementsLinear(frag, []string{"a"}, func(_, _, attrStr, inner string) string {
		if !ok {
			attrs := parseTagAttrs(attrStr)
			href = attrs["href"]
			text = cleanInlineHTML(inner)
			ok = true
		}
		return ""
	}, 24000, 4000)
	return href, text, ok
}

func findHNAuthorInFragment(frag string) string {
	author := ""
	replacePairedHTMLElementsLinear(frag, []string{"a"}, func(_, _, attrStr, inner string) string {
		if author == "" {
			attrs := parseTagAttrs(attrStr)
			href := attrs["href"]
			if strings.HasPrefix(href, "user?id=") || hasClassToken(attrStr, "hnuser") {
				if c := cleanInlineHTML(inner); c != "" {
					author = c
				}
			}
		}
		return ""
	}, 32000, 1000)
	return author
}

func findSpanAttrInFragment(frag, classTokenLower, attrNameLower string) string {
	val := ""
	scanHTMLTagsLinear(frag, func(tag scannedTag) bool {
		if !tag.isClosing && tag.tagNameLower == "span" && hasClassToken(tag.attrs, classTokenLower) {
			val = parseTagAttrs(tag.attrs)[attrNameLower]
			return false
		}
		return true
	}, 32000, false)
	return val
}

func hnFragmentToMarkdown(fragHTML, baseURL string) string {
	var codeBlocks []string
	s := fragHTML
	if strings.Contains(fragHTML, "reply") {
		s = replacePairedHTMLElementsLinear(fragHTML, []string{"div"}, func(full, _, attrStr, _ string) string {
			if hasClassToken(attrStr, "reply") {
				return ""
			}
			return full
		}, maxHTMLScanChars, maxHTMLScanChars)
	}
	s = replacePairedHTMLElementsLinear(s, []string{"pre"}, func(_, _, _, inner string) string {
		clean := strings.TrimRight(DecodeHTMLEntities(stripHTMLTagsQuoteAwareLinear(inner, "", maxHTMLScanChars)), " \t\r\n")
		idx := len(codeBlocks)
		codeBlocks = append(codeBlocks, "\n\n"+MakeSafeCodeFence(clean, "", false)+"\n\n")
		return "@@HNCODE_" + strconv.Itoa(idx) + "@@"
	}, maxHTMLScanChars, maxHTMLScanChars)
	s = replacePairedHTMLElementsLinear(s, []string{"code"}, func(_, _, _, c string) string {
		span := formatInlineCodeSpan(cleanInlineHTML(c))
		if span == "" {
			return ""
		}
		idx := len(codeBlocks)
		codeBlocks = append(codeBlocks, span)
		return "@@HNCODE_" + strconv.Itoa(idx) + "@@"
	}, maxHTMLScanChars, maxHTMLScanChars)
	s = replacePairedHTMLElementsLinear(s, []string{"a"}, func(_, _, attrStr, inner string) string {
		attrs := parseTagAttrs(attrStr)
		href := resolveHTTPSHref(attrs["href"], baseURL, true)
		var label string
		if href != "" {
			label = cleanInlineHTML(inner)
		} else {
			label = cleanInlineHTMLMarkdownProse(inner)
		}
		if label == "" {
			return href
		}
		if href != "" {
			dupSuf := " (" + href + ")"
			if len(label) > len(dupSuf) && strings.HasSuffix(label, dupSuf) {
				if stripped := strings.TrimSpace(label[:len(label)-len(dupSuf)]); stripped != "" {
					label = stripped
				}
			}
			return "[" + escapeMarkdownLinkLabel(label) + "](" + href + ")"
		}
		return label
	}, maxHTMLScanChars, 16384)
	s = replacePairedHTMLElementsLinear(s, []string{"i", "em"}, func(_, _, _, inner string) string {
		t := cleanInlineHTML(inner)
		if t == "" {
			return ""
		}
		return "*" + t + "*"
	}, maxHTMLScanChars, 16384)
	s = replaceHTMLOpenTagsLinear(s, []string{"p", "br"}, func(t scannedTag) string {
		if t.tagNameLower == "p" {
			return "\n\n"
		}
		return "\n"
	}, maxHTMLScanChars)
	s = stripHTMLTagsQuoteAwareLinear(s, "", maxHTMLScanChars)
	s = DecodeHTMLEntities(s)
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = reSpaceRun.ReplaceAllString(strings.TrimSpace(l), " ")
	}
	s = collapseExcessBlankLines(strings.TrimSpace(strings.Join(lines, "\n")))
	return reSentinelHnCode.ReplaceAllStringFunc(s, func(m string) string {
		sub := reSentinelHnCode.FindStringSubmatch(m)
		if len(sub) >= 2 {
			if idx, err := strconv.Atoi(sub[1]); err == nil && idx >= 0 && idx < len(codeBlocks) {
				block := codeBlocks[idx]
				codeBlocks[idx] = "" // only once, see replaceSentinelPrefixFullDocGo
				return block
			}
		}
		return ""
	})
}

func extractHNCommentsFromHTML(afterHeaderHTML, hnBase string) []string {
	if !strings.Contains(afterHeaderHTML, "comtr") {
		return nil
	}
	type comRow struct {
		attrs map[string]string
		inner string
	}
	var comRows []comRow
	comDepth := 0
	comInnerStart := -1
	var comAttrs map[string]string
	scanHTMLTagsLinear(afterHeaderHTML, func(tag scannedTag) bool {
		if tag.tagNameLower != "tr" {
			return true
		}
		if comDepth == 0 {
			if !tag.isClosing && !tag.isSelfClosing && hasClassToken(tag.attrs, "comtr") {
				parsed := parseTagAttrs(tag.attrs)
				if !hasClassToken(tag.attrs, "noshow") {
					comDepth = 1
					comInnerStart = tag.end
					comAttrs = parsed
				}
			}
			return true
		}
		if tag.isClosing {
			comDepth--
			if comDepth == 0 {
				if tag.index-comInnerStart <= 32000 {
					comRows = append(comRows, comRow{attrs: comAttrs, inner: afterHeaderHTML[comInnerStart:tag.index]})
					if len(comRows) >= 120 {
						return false
					}
				}
			}
		} else if !tag.isSelfClosing {
			comDepth++
		}
		return true
	}, maxHTMLScanChars, false)

	var commentItems []string
	seenIDs := make(map[string]bool)
	for _, cr := range comRows {
		cid := cr.attrs["id"]
		if cid != "" {
			if seenIDs[cid] {
				continue
			}
			seenIDs[cid] = true
		}
		rowHTML := cr.inner
		px := 0
		if strings.Contains(rowHTML, "ind") {
			if indInner, _, ok := findFirstClassSubtreeLinear(rowHTML, []string{"td"}, "ind"); ok {
				scanHTMLTagsLinear(indInner, func(t scannedTag) bool {
					if !t.isClosing && t.tagNameLower == "img" {
						if w, err := strconv.Atoi(strings.TrimSpace(parseTagAttrs(t.attrs)["width"])); err == nil {
							px = w
						}
						return false
					}
					return true
				}, 1024, false)
			}
		}
		depth := (px + 20) / 40
		if depth < 0 {
			depth = 0
		} else if depth > 5 {
			depth = 5
		}
		cAuthor := findHNAuthorInFragment(rowHTML)
		if cAuthor == "" {
			cAuthor = "[deleted]"
		}
		cDate := ""
		if strings.Contains(rowHTML, "age") {
			ageTitle := findSpanAttrInFragment(rowHTML, "age", "title")
			cDate = strings.Split(ageTitle, "T")[0]
		}
		if !strings.Contains(rowHTML, "commtext") {
			continue
		}
		commInner, _, ok := findFirstClassSubtreeLinear(rowHTML, []string{"div", "span"}, "commtext")
		if !ok || commInner == "" {
			continue
		}
		cBody := hnFragmentToMarkdown(commInner, hnBase)
		if cBody == "" || cBody == "[dead]" || cBody == "[flagged]" {
			continue
		}
		indent := strings.Repeat("  ", depth)
		bodyLines := strings.Split(cBody, "\n")
		for idx := 1; idx < len(bodyLines); idx++ {
			if bodyLines[idx] != "" {
				bodyLines[idx] = indent + "  " + bodyLines[idx]
			}
		}
		header := "**" + cAuthor + "**"
		if cDate != "" {
			header += " *(" + cDate + ")*"
		}
		commentItems = append(commentItems, indent+"- "+header+": "+strings.Join(bodyLines, "\n"))
	}
	return commentItems
}

func normalizeLatexSource(rawTex string) string {
	tex := strings.TrimSpace(DecodeHTMLEntities(rawTex))
	if m := reWikiDisplayStyle.FindStringSubmatch(tex); len(m) >= 2 {
		tex = strings.TrimSpace(m[1])
	}
	return tex
}

func mapCalloutTypeToGFM(rawType string) string {
	switch strings.ToLower(strings.TrimSpace(rawType)) {
	case "tip", "hint", "success":
		return "TIP"
	case "important":
		return "IMPORTANT"
	case "warning", "warn", "attention":
		return "WARNING"
	case "caution", "danger", "error", "bug", "failure":
		return "CAUTION"
	default:
		return "NOTE"
	}
}

func convertCalloutsLinear(rawHTML string, stashInline func(string) string) string {
	if indexFoldASCIIExtract(rawHTML, "markdown-alert-") < 0 &&
		indexFoldASCIIExtract(rawHTML, "admonition") < 0 &&
		indexFoldASCIIExtract(rawHTML, "starlight-aside--") < 0 &&
		indexFoldASCIIExtract(rawHTML, "data-callout") < 0 &&
		indexFoldASCIIExtract(rawHTML, "custom-block") < 0 {
		return rawHTML
	}

	var chunks []string
	lastIdx := 0
	matchTag := ""
	matchAttr := ""
	innerStart := 0
	depth := 0

	scanHTMLTagsLinear(rawHTML, func(tag scannedTag) bool {
		if tag.tagNameLower != "div" && tag.tagNameLower != "aside" {
			return true
		}
		if depth == 0 {
			if tag.isClosing || tag.isSelfClosing {
				return true
			}
			lowAttr := asciiLowerExtractString(tag.attrs)
			if !strings.Contains(lowAttr, "markdown-alert-") &&
				!strings.Contains(lowAttr, "admonition") &&
				!strings.Contains(lowAttr, "starlight-aside--") &&
				!strings.Contains(lowAttr, "data-callout") &&
				!strings.Contains(lowAttr, "custom-block") {
				return true
			}
			attrs := parseTagAttrs(tag.attrs)
			cls := strings.ToLower(attrs["class"])
			isCallout := attrs["data-callout"] != "" ||
				strings.Contains(cls, "markdown-alert-") ||
				strings.Contains(cls, "admonition") ||
				strings.Contains(cls, "starlight-aside--") ||
				hasClassToken(tag.attrs, "custom-block")
			if !isCallout {
				return true
			}
			matchTag = tag.tagNameLower
			matchAttr = tag.attrs
			innerStart = tag.end
			chunks = append(chunks, rawHTML[lastIdx:tag.index])
			lastIdx = tag.index
			depth = 1
			return true
		}
		if tag.tagNameLower != matchTag {
			return true
		}
		if tag.isClosing {
			depth--
			if depth == 0 {
				inner := rawHTML[innerStart:tag.index]
				if len(inner) <= 12000 {
					attrs := parseTagAttrs(matchAttr)
					cls := strings.ToLower(attrs["class"])
					rawType := attrs["data-callout"]
					if rawType == "" {
						if m := reCalloutClassType.FindStringSubmatch(cls); len(m) >= 5 {
							for _, grp := range m[1:5] {
								if grp != "" {
									rawType = grp
									break
								}
							}
						}
					}
					if rawType == "" {
						rawType = "note"
					}
					gfmType := mapCalloutTypeToGFM(rawType)
					customTitle := ""
					bodyWithoutTitle := reCalloutTitleElem.ReplaceAllStringFunc(inner, func(tm string) string {
						sub := reCalloutTitleElem.FindStringSubmatch(tm)
						if len(sub) >= 3 {
							cand := cleanInlineHTML(sub[2])
							if cand != "" && !strings.EqualFold(cand, rawType) && !strings.EqualFold(cand, gfmType) {
								customTitle = cand
							}
						}
						return ""
					})
					withCode := bodyWithoutTitle
					if stashInline != nil && strings.Contains(asciiLowerExtractString(withCode), "<code") {
						withCode = replacePairedHTMLElementsLinear(withCode, []string{"code"}, func(_, _, _, cInner string) string {
							return stashInline(formatInlineCodeSpan(cleanInlineHTML(cInner)))
						}, 12000, 4000)
					}
					bodyText := cleanInlineHTML(withCode)
					if bodyText != "" {
						titleSuffix := ""
						if customTitle != "" {
							titleSuffix = " " + customTitle
						}
						chunks = append(chunks, "\n\n> [!"+gfmType+"]"+titleSuffix+"\n> "+bodyText+"\n\n")
						lastIdx = tag.end
						return true
					}
				}
				chunks = append(chunks, rawHTML[lastIdx:tag.end])
				lastIdx = tag.end
			}
		} else if !tag.isSelfClosing {
			depth++
		}
		return true
	}, maxHTMLScanChars, false)

	if len(chunks) == 0 {
		return rawHTML
	}
	if lastIdx < len(rawHTML) {
		chunks = append(chunks, rawHTML[lastIdx:])
	}
	return strings.Join(chunks, "")
}

func propagateSphinxPreLangLinear(out string) string {
	if !strings.Contains(out, "highlight-") || indexFoldASCIIExtract(out, "<pre") < 0 {
		return out
	}
	var chunks []string
	cursor := 0
	searchFrom := 0
	for searchFrom < len(out) {
		relPre := indexFoldASCIIExtract(out[searchFrom:], "<pre")
		if relPre < 0 {
			break
		}
		preIdx := searchFrom + relPre
		preEnd := preIdx + 4
		if preEnd >= len(out) || !isTagNameBoundaryByte(out[preEnd]) {
			searchFrom = preIdx + 4
			continue
		}
		winStart := preIdx - 760
		if winStart < cursor {
			winStart = cursor
		}
		winBefore := out[winStart:preIdx]
		if !strings.Contains(winBefore, "highlight-") || indexFoldASCIIExtract(winBefore, "<div") < 0 {
			searchFrom = preEnd
			continue
		}
		winEnd := preEnd + 1
		if winEnd > len(out) {
			winEnd = len(out)
		}
		window := out[winStart:winEnd]
		loc := reSphinxPre.FindStringSubmatchIndex(window)
		if loc == nil {
			searchFrom = preEnd
			continue
		}
		sub1 := window[loc[2]:loc[3]]
		sub2 := window[loc[4]:loc[5]]
		if !hasClassToken(sub2, "highlight") {
			searchFrom = preEnd
			continue
		}
		lm := reSphinxOuterLang.FindStringSubmatch(sub1)
		if len(lm) < 2 || strings.HasPrefix(strings.ToLower(lm[1]), "source-") {
			searchFrom = preEnd
			continue
		}
		norm := normalizeFenceLang(lm[1])
		if norm == "" {
			searchFrom = preEnd
			continue
		}
		absStart := winStart + loc[0]
		absEnd := winStart + loc[1]
		chunks = append(chunks, out[cursor:absStart])
		chunks = append(chunks, "<div"+sub1+"><div"+sub2+`><pre data-wrapper-lang="`+norm+`"`)
		cursor = absEnd
		searchFrom = absEnd
	}
	if len(chunks) == 0 {
		return out
	}
	chunks = append(chunks, out[cursor:])
	return strings.Join(chunks, "")
}

func propagateVitePressPreLangLinear(out string) string {
	if indexFoldASCIIExtract(out, "<pre") < 0 {
		return out
	}
	nextLang := indexFoldASCIIExtract(out, "language-")
	nextShort := indexFoldASCIIExtract(out, "lang-")
	nextHS := indexFoldASCIIExtract(out, "highlight-source-")
	if nextLang < 0 && nextShort < 0 && nextHS < 0 {
		return out
	}
	var chunks []string
	cursor := 0
	searchFrom := 0
	for {
		if nextLang >= 0 && nextLang < searchFrom {
			if rel := indexFoldASCIIExtract(out[searchFrom:], "language-"); rel >= 0 {
				nextLang = searchFrom + rel
			} else {
				nextLang = -1
			}
		}
		if nextShort >= 0 && nextShort < searchFrom {
			if rel := indexFoldASCIIExtract(out[searchFrom:], "lang-"); rel >= 0 {
				nextShort = searchFrom + rel
			} else {
				nextShort = -1
			}
		}
		if nextHS >= 0 && nextHS < searchFrom {
			if rel := indexFoldASCIIExtract(out[searchFrom:], "highlight-source-"); rel >= 0 {
				nextHS = searchFrom + rel
			} else {
				nextHS = -1
			}
		}
		cand := nextLang
		if nextShort >= 0 && (cand < 0 || nextShort < cand) {
			cand = nextShort
		}
		if nextHS >= 0 && (cand < 0 || nextHS < cand) {
			cand = nextHS
		}
		if cand < 0 {
			break
		}
		winStart := cand - 505
		if winStart < cursor {
			winStart = cursor
		}
		ltRel := strings.LastIndexByte(out[winStart:cand], '<')
		if ltRel < 0 {
			searchFrom = cand + 5
			continue
		}
		divPos := winStart + ltRel
		if divPos+4 >= cand || !strings.EqualFold(out[divPos:divPos+4], "<div") ||
			!isTagNameBoundaryByte(out[divPos+4]) ||
			strings.IndexByte(out[divPos+4:cand], '>') >= 0 {
			searchFrom = cand + 5
			continue
		}
		winEnd := divPos + 1200
		if winEnd > len(out) {
			winEnd = len(out)
		}
		window := out[divPos:winEnd]
		if indexFoldASCIIExtract(window, "<pre") < 0 {
			searchFrom = cand + 5
			continue
		}
		loc := reVitePressPre.FindStringSubmatchIndex(window)
		if loc == nil || loc[0] != 0 {
			searchFrom = cand + 5
			continue
		}
		sub1 := window[loc[2]:loc[3]]
		sub2 := window[loc[4]:loc[5]]
		lm := reVitePressLang.FindStringSubmatch(sub1)
		if len(lm) < 2 {
			searchFrom = cand + 5
			continue
		}
		cleanedMid := reShortBtn.ReplaceAllString(sub2, "")
		cleanedMid = reShortLangSpan.ReplaceAllString(cleanedMid, "")
		absEnd := divPos + loc[1]
		chunks = append(chunks, out[cursor:divPos])
		chunks = append(chunks, "<div"+sub1+">"+cleanedMid+`<pre data-wrapper-lang="`+lm[1]+`"`)
		cursor = absEnd
		searchFrom = absEnd
	}
	if len(chunks) == 0 {
		return out
	}
	chunks = append(chunks, out[cursor:])
	return strings.Join(chunks, "")
}

func pruneHighLinkDensityBlocks(rawHTML string) string {
	if !hasAnyExactOpenTagFoldASCII(rawHTML, []string{"a"}) ||
		!hasAnyExactOpenTagFoldASCII(rawHTML, []string{"div", "section", "ul"}) {
		return rawHTML
	}
	src := truncateUTF8Safe(rawHTML, maxHTMLScanChars)
	type htmlSpan struct{ start, end int }
	type stackEntry struct {
		tag         string
		openStart   int
		openEnd     int
		attrs       string
		hasExcluded bool
	}
	const maxDepth = 64
	const maxInnerBytes = 12000
	var stack []stackEntry
	var spans []htmlSpan
	isHighLinkDensityBlock := func(tag, attrStr, inner string) bool {
		if !hasAnyExactOpenTagFoldASCII(inner, []string{"a"}) {
			return false
		}
		type aPair struct{ attrs, inner string }
		var anchors []aPair
		replacePairedHTMLElementsLinear(inner, []string{"a"}, func(_, _, aAttrs, aInner string) string {
			anchors = append(anchors, aPair{aAttrs, aInner})
			return ""
		}, maxInnerBytes, 4000)
		if len(anchors) < 5 {
			return false
		}
		totalText := cleanInlineHTML(inner)
		words := countTextWords(totalText)
		if words == 0 || words >= 95 {
			return false
		}
		anchorTextLen := 0
		hashOnly := 0
		for _, am := range anchors {
			aAttrs := parseTagAttrs(am.attrs)
			if strings.HasPrefix(strings.TrimSpace(aAttrs["href"]), "#") {
				hashOnly++
			}
			anchorTextLen += len(cleanInlineHTML(am.inner))
		}
		denom := len(totalText)
		if denom < 1 {
			denom = 1
		}
		if float64(anchorTextLen)/float64(denom) < 0.8 {
			return false
		}
		isSamePageToc := hashOnly >= 4 && hashOnly == len(anchors)
		attrs := parseTagAttrs(attrStr)
		hasClutter := reClutterAttr.MatchString(attrs["class"] + " " + attrs["id"])
		return isSamePageToc || (hasClutter && tag != "article")
	}

	scanHTMLTagsLinear(src, func(t scannedTag) bool {
		switch t.tagNameLower {
		case "pre", "code", "table", "h1", "article", "figure", "math":
			if !t.isClosing {
				for i := range stack {
					stack[i].hasExcluded = true
				}
			}
			return true
		case "div", "section", "ul":
		default:
			return true
		}
		if !t.isClosing {
			if !t.isSelfClosing && len(stack) < maxDepth {
				stack = append(stack, stackEntry{
					tag:       t.tagNameLower,
					openStart: t.index,
					openEnd:   t.end,
					attrs:     t.attrs,
				})
			}
			return true
		}
		matchIdx := -1
		for i := len(stack) - 1; i >= 0; i-- {
			if stack[i].tag == t.tagNameLower {
				matchIdx = i
				break
			}
		}
		if matchIdx < 0 {
			return true
		}
		entry := stack[matchIdx]
		stack = stack[:matchIdx]
		if entry.hasExcluded || t.index-entry.openEnd > maxInnerBytes {
			return true
		}
		if isHighLinkDensityBlock(entry.tag, entry.attrs, src[entry.openEnd:t.index]) {
			spans = append(spans, htmlSpan{start: entry.openStart, end: t.end})
		}
		return true
	}, maxHTMLScanChars, false)

	if len(spans) == 0 {
		return rawHTML
	}
	// Remove inner spans contained inside an outer pruned span and emit outer spans in source order.
	keep := spans[:0]
	for _, sp := range spans {
		for len(keep) > 0 && sp.start <= keep[len(keep)-1].start && sp.end >= keep[len(keep)-1].end {
			keep = keep[:len(keep)-1]
		}
		keep = append(keep, sp)
	}
	var sb strings.Builder
	sb.Grow(len(src))
	cursor := 0
	for _, sp := range keep {
		if sp.start < cursor {
			continue
		}
		sb.WriteString(src[cursor:sp.start])
		cursor = sp.end
	}
	sb.WriteString(src[cursor:])
	if len(src) < len(rawHTML) {
		sb.WriteString(rawHTML[len(src):])
	}
	candidate := sb.String()
	if candidate == rawHTML {
		return rawHTML
	}
	beforeWords := countTextWords(stripHTMLTagsQuoteAwareLinear(rawHTML, " ", maxHTMLScanChars))
	if beforeWords < 140 {
		return rawHTML
	}
	afterWords := countTextWords(stripHTMLTagsQuoteAwareLinear(candidate, " ", maxHTMLScanChars))
	if float64(afterWords) >= float64(beforeWords)*0.55 {
		return candidate
	}
	return rawHTML
}

func cleanGitHubIssueOrPRMarkdown(md string) string {
	out := reGitHubDupH2.ReplaceAllString(md, "$1")
	low := asciiLowerExtractString(out)
	if idx := strings.Index(low, "[sign up for free](https://github.com/join"); idx >= 0 {
		out = out[:idx]
	}
	low2 := asciiLowerExtractString(out)
	if idx := strings.Index(low2, "\n### reviewers"); idx >= 0 {
		out = out[:idx]
	}
	return strings.TrimSpace(out)
}

func cleanArxivAbstractMarkdown(md string) string {
	out := reArxivBreadcrumb.ReplaceAllString(md, "")
	out = reArxivTitlePrefix.ReplaceAllString(out, "# ")
	out = reArxivFooter.ReplaceAllString(out, "")
	return strings.TrimSpace(out)
}

func extractBalancedDivAt(src string, openStart int) (string, bool) {
	depth := 0
	innerStart := -1
	var inner string
	found := false
	scanHTMLTagsLinear(src[openStart:], func(tag scannedTag) bool {
		if tag.tagNameLower != "div" {
			return true
		}
		if !tag.isClosing && !tag.isSelfClosing {
			depth++
			if depth == 1 {
				innerStart = tag.end
			}
			return true
		}
		if tag.isClosing && depth > 0 {
			depth--
			if depth == 0 {
				inner = src[openStart+innerStart : openStart+tag.index]
				found = true
				return false
			}
		}
		return true
	}, maxHTMLScanChars, false)
	return inner, found
}

func extractStackExchangeHTML(rawHTML, baseURL string, includeImages bool) (title, md string, ok bool) {
	cleanHTML := stripHTMLTagsLinear(rawHTML, []string{"script", "style", "noscript", "svg"}, "", maxHTMLScanChars)
	qHeaderIdx := -1
	qOpenIdx := -1
	qOpenAttrs := ""
	type ansOpen struct {
		idx   int
		attrs string
	}
	var ansOpens []ansOpen

	scanHTMLTagsLinear(cleanHTML, func(tag scannedTag) bool {
		if tag.isClosing || tag.isSelfClosing || tag.tagNameLower != "div" {
			return true
		}
		attrs := parseTagAttrs(tag.attrs)
		id := strings.TrimSpace(attrs["id"])
		lowID := strings.ToLower(id)
		if lowID == "question-header" && qHeaderIdx < 0 {
			qHeaderIdx = tag.index
		} else if lowID == "question" && qOpenIdx < 0 {
			qOpenIdx = tag.index
			qOpenAttrs = tag.attrs
		} else if strings.HasPrefix(lowID, "answer-") && len(ansOpens) < 12 {
			allDigits := len(lowID) > 7
			for i := 7; i < len(lowID); i++ {
				if lowID[i] < '0' || lowID[i] > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				ansOpens = append(ansOpens, ansOpen{idx: tag.index, attrs: tag.attrs})
			}
		}
		return true
	}, maxHTMLScanChars, false)

	if qOpenIdx < 0 {
		return "", "", false
	}
	h1Source := cleanHTML
	if qHeaderIdx >= 0 {
		if qhInner, qhOk := extractBalancedDivAt(cleanHTML, qHeaderIdx); qhOk {
			h1Source = qhInner
		}
	}
	rawH1 := ""
	replacePairedHTMLElementsLinear(h1Source, []string{"h1"}, func(_, _, _, hInner string) string {
		if rawH1 == "" {
			rawH1 = cleanInlineHTML(hInner)
		}
		return ""
	}, 65536, 4096)
	rawH1 = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(rawH1, "[duplicate]"), "[closed]"))
	if rawH1 == "" {
		return "", "", false
	}
	qInner, qOk := extractBalancedDivAt(cleanHTML, qOpenIdx)
	if !qOk {
		return "", "", false
	}

	extractPostBody := func(block string) string {
		bodyIdx := -1
		scanHTMLTagsLinear(block, func(t scannedTag) bool {
			if !t.isClosing && !t.isSelfClosing && t.tagNameLower == "div" {
				if hasClassToken(t.attrs, "s-prose") ||
					hasClassToken(t.attrs, "js-post-body") ||
					hasClassToken(t.attrs, "post-text") {
					bodyIdx = t.index
					return false
				}
			}
			return true
		}, len(block), false)
		if bodyIdx < 0 {
			return ""
		}
		inner, bOk := extractBalancedDivAt(block, bodyIdx)
		if !bOk || strings.TrimSpace(inner) == "" {
			return ""
		}
		sub := ExtractHTMLDocumentFull(inner, FullExtractOptions{
			BaseURL:         baseURL,
			OnlyMainContent: false,
			IncludeImages:   includeImages,
		})
		return strings.TrimSpace(sub.Markdown)
	}

	extractComments := func(block string) []string {
		var out []string
		replacePairedHTMLElementsLinear(block, []string{"span"}, func(_, _, attrStr, sInner string) string {
			if len(out) < 6 && hasClassToken(attrStr, "comment-copy") {
				if txt := cleanInlineHTML(sInner); txt != "" {
					out = append(out, "> - *Comment*: "+txt)
				}
			}
			return ""
		}, len(block), 4096)
		return out
	}

	qMd := extractPostBody(qInner)
	if qMd == "" {
		return "", "", false
	}
	qScore := strings.TrimSpace(parseTagAttrs(qOpenAttrs)["data-score"])
	if qScore == "" {
		if vcInner, _, vcOk := findFirstClassSubtreeLinear(qInner, []string{"div"}, "js-vote-count"); vcOk {
			qScore = cleanInlineHTML(vcInner)
		}
	}
	var tags []string
	seenTags := make(map[string]bool)
	replacePairedHTMLElementsLinear(qInner, []string{"a"}, func(_, _, attrStr, aInner string) string {
		if len(tags) < 8 && hasClassToken(attrStr, "post-tag") {
			if t := cleanInlineHTML(aInner); t != "" && !seenTags[t] {
				seenTags[t] = true
				tags = append(tags, "`"+t+"`")
			}
		}
		return ""
	}, len(qInner), 512)

	sections := []string{"# " + rawH1}
	var qMeta []string
	if qScore != "" {
		qMeta = append(qMeta, "**Votes**: "+qScore)
	}
	if len(tags) > 0 {
		qMeta = append(qMeta, "**Tags**: "+strings.Join(tags, ", "))
	}
	if len(qMeta) > 0 {
		sections = append(sections, strings.Join(qMeta, " · "))
	}
	sections = append(sections, "## Question\n\n"+qMd)
	if qComs := extractComments(qInner); len(qComs) > 0 {
		sections = append(sections, strings.Join(qComs, "\n"))
	}

	type seAns struct {
		accepted bool
		score    int
		md       string
		comments []string
	}
	var answers []seAns
	for _, ao := range ansOpens {
		aInner, aOk := extractBalancedDivAt(cleanHTML, ao.idx)
		if !aOk {
			continue
		}
		headCheck := aInner
		if len(headCheck) > 2000 {
			headCheck = headCheck[:2000]
		}
		accepted := hasClassToken(ao.attrs, "accepted-answer") ||
			hasClassToken(ao.attrs, "js-accepted-answer") ||
			strings.Contains(asciiLowerExtractString(headCheck), "js-accepted-answer-indicator")
		scoreRaw := strings.TrimSpace(parseTagAttrs(ao.attrs)["data-score"])
		if scoreRaw == "" {
			if vcInner, _, vcOk := findFirstClassSubtreeLinear(aInner, []string{"div"}, "js-vote-count"); vcOk {
				scoreRaw = cleanInlineHTML(vcInner)
			}
		}
		score, _ := strconv.Atoi(scoreRaw)
		aMd := extractPostBody(aInner)
		if aMd == "" {
			continue
		}
		answers = append(answers, seAns{accepted: accepted, score: score, md: aMd, comments: extractComments(aInner)})
	}

	sort.SliceStable(answers, func(i, j int) bool {
		if answers[i].accepted != answers[j].accepted {
			return answers[i].accepted
		}
		return answers[i].score > answers[j].score
	})
	limit := len(answers)
	if limit > 8 {
		limit = 8
	}
	for i := 0; i < limit; i++ {
		a := answers[i]
		var heading string
		if a.accepted {
			heading = "## \u2705 Accepted Answer (Score: " + strconv.Itoa(a.score) + ")"
		} else {
			heading = "## Answer " + strconv.Itoa(i+1) + " (Score: " + strconv.Itoa(a.score) + ")"
		}
		sections = append(sections, heading+"\n\n"+a.md)
		if len(a.comments) > 0 {
			sections = append(sections, strings.Join(a.comments, "\n"))
		}
	}
	return rawH1, strings.Join(sections, "\n\n"), true
}

// trimTermColon drops the colon a page writes after a definition term. The Markdown for a term adds its own.
func trimTermColon(term string) string {
	if t := strings.TrimRight(strings.TrimSuffix(term, ":"), " "); t != "" {
		return t
	}
	return term
}

func extractIETFRfcFast(rawHTML, docTitle, baseURL string) (string, string, []string, bool) {
	if strings.Contains(rawHTML, `class="newpage"`) || strings.Contains(rawHTML, `class='newpage'`) {
		if rfcMD, ok := extractIETFRfc(rawHTML, "", docTitle); ok {
			return docTitle, rfcMD, nil, true
		}
	}
	return extractXML2RFCMarkdown(rawHTML, baseURL, docTitle)
}

func extractIETFRfc(rawHTML, currentMD, docTitle string) (string, bool) {
	var preBlocks []string
	if strings.Contains(asciiLowerExtractString(rawHTML), "newpage") {
		replacePairedHTMLElementsLinear(rawHTML, []string{"pre"}, func(_, _, attrStr, inner string) string {
			if len(preBlocks) < 400 && hasClassToken(attrStr, "newpage") {
				preBlocks = append(preBlocks, DecodeHTMLEntities(stripHTMLTagsQuoteAwareLinear(inner, "", 65536)))
			}
			return ""
		}, maxHTMLScanChars, 65536)
	}
	sourceText := currentMD
	if len(preBlocks) > 0 {
		sourceText = strings.Join(preBlocks, "\n")
	}
	if len(strings.TrimSpace(sourceText)) < 80 {
		return "", false
	}
	norm := strings.ReplaceAll(strings.ReplaceAll(sourceText, "\r\n", "\n"), "\f", "\n")
	var cleanedLines []string
	for _, rawLine := range strings.Split(norm, "\n") {
		rTrim := strings.TrimRight(rawLine, " \t\r")
		if reRfcPageFooter.MatchString(rTrim) {
			continue
		}
		fullTrim := strings.TrimLeft(rTrim, " \t")
		if strings.HasPrefix(fullTrim, "RFC ") && strings.Contains(fullTrim, "  ") && reRfcRunningHeader.MatchString(fullTrim) {
			continue
		}
		if rawLine == fullTrim {
			if m := reRfcSectionHeading.FindStringSubmatch(fullTrim); len(m) >= 3 {
				depth := strings.Count(m[1], ".") + 2
				if depth > 4 {
					depth = 4
				}
				cleanedLines = append(cleanedLines, "\n"+strings.Repeat("#", depth)+" "+m[1]+". "+m[2]+"\n")
				continue
			}
		}
		cleanedLines = append(cleanedLines, rawLine)
	}
	md := strings.TrimSpace(collapseExcessBlankLines(strings.Join(cleanedLines, "\n")))
	if docTitle != "" && !strings.HasPrefix(md, "# ") {
		md = "# " + docTitle + "\n\n" + md
	}
	return md, true
}

func stripMediaWikiInlineLinksLinear(ln string) string {
	if !strings.Contains(ln, "](") || strings.IndexByte(ln, ')') < 0 {
		return ln
	}
	if !strings.Contains(ln, "wikidata.org/wiki/Special:EntityPage/") &&
		!strings.Contains(ln, "action=edit") &&
		!strings.Contains(ln, "#cite_note") &&
		!strings.Contains(ln, "#cite_ref") &&
		!strings.Contains(ln, "Wikipedia:Citation_needed") &&
		!strings.Contains(ln, "Wikipedia:Please_clarify") &&
		!strings.Contains(ln, "Wikipedia:Disputed_statement") {
		return ln
	}
	var out strings.Builder
	lastEmit := 0
	searchPos := 0
	n := len(ln)
	for searchPos < n {
		rel := strings.Index(ln[searchPos:], "](")
		if rel < 0 {
			break
		}
		mid := searchPos + rel
		scanCap := mid + 2050
		if scanCap > n {
			scanCap = n
		}
		parenDepth := 1
		endParen := -1
		nextMid := -1
		for p := mid + 2; p < scanCap; p++ {
			ch := ln[p]
			if ch == ']' && p+1 < n && ln[p+1] == '(' {
				nextMid = p
				break
			}
			if ch == '(' {
				parenDepth++
			} else if ch == ')' {
				parenDepth--
				if parenDepth == 0 {
					endParen = p
					break
				}
			}
		}
		if nextMid >= 0 {
			searchPos = nextMid
			continue
		}
		if endParen < 0 {
			if scanCap >= n {
				break
			}
			searchPos = scanCap
			continue
		}
		isEscapedInnerClose := mid > lastEmit+1 && ln[mid-1] == ']' && isBackslashEscapedAt(ln, mid-1)
		isDoubleClose := !isEscapedInnerClose && mid > lastEmit && ln[mid-1] == ']'
		lblEnd := mid
		if isDoubleClose {
			lblEnd = mid - 1
		}
		minBack := lblEnd - 66
		if minBack < lastEmit {
			minBack = lastEmit
		}
		openBr := -1
		for b := lblEnd - 1; b >= minBack; b-- {
			if ln[b] == '[' && !isBackslashEscapedAt(ln, b) {
				openBr = b
				break
			}
			if ln[b] == ']' && !isBackslashEscapedAt(ln, b) {
				break
			}
		}
		if openBr >= 0 && lblEnd > openBr {
			hasDoubleOpen := isDoubleClose && openBr > lastEmit && ln[openBr-1] == '['
			if !isDoubleClose || hasDoubleOpen {
				openStart := openBr
				if hasDoubleOpen {
					openStart = openBr - 1
				}
				label := ln[openBr+1 : lblEnd]
				if isEscapedInnerClose && strings.IndexByte(label, '\\') >= 0 {
					unesc := strings.NewReplacer(`\[`, `[`, `\]`, `]`, `\\`, `\`).Replace(label)
					if len(unesc) >= 2 && unesc[0] == '[' && unesc[len(unesc)-1] == ']' {
						label = unesc[1 : len(unesc)-1]
					} else {
						label = unesc
					}
				}
				uStr := ln[mid+2 : endParen]
				lowU := asciiLowerExtractString(uStr)
				isWikidata := !hasDoubleOpen && (strings.HasPrefix(lowU, "https://www.wikidata.org/wiki/special:entitypage/") || strings.HasPrefix(lowU, "https://wikidata.org/wiki/special:entitypage/"))
				isActionEdit := strings.Contains(lowU, "?action=edit") || strings.Contains(lowU, "&action=edit")
				isRedLink := isActionEdit && strings.Contains(lowU, "redlink=1") && strings.TrimSpace(label) != "" && !reMwEditOrCiteToken.MatchString(strings.TrimSpace(label))
				isCiteLink := (strings.HasPrefix(lowU, "#cite_note") || strings.HasPrefix(lowU, "#cite_ref") ||
					strings.Contains(lowU, "wikipedia:citation_needed") || strings.Contains(lowU, "wikipedia:please_clarify") ||
					strings.Contains(lowU, "wikipedia:disputed_statement")) && reMwCiteLabel.MatchString(label)
				if isRedLink {
					out.WriteString(ln[lastEmit:openStart])
					out.WriteString(label)
					lastEmit = endParen + 1
					searchPos = endParen + 1
					continue
				}
				if isWikidata || isActionEdit || isCiteLink {
					cutStart := openStart
					if isWikidata || isActionEdit {
						for cutStart > lastEmit && (ln[cutStart-1] == ' ' || ln[cutStart-1] == '\t') {
							cutStart--
						}
					}
					out.WriteString(ln[lastEmit:cutStart])
					lastEmit = endParen + 1
					searchPos = endParen + 1
					continue
				}
			}
		}
		searchPos = endParen + 1
	}
	if lastEmit == 0 {
		return ln
	}
	out.WriteString(ln[lastEmit:])
	return out.String()
}

func stripMediaWikiBracketMarkersLinear(ln string) string {
	if strings.IndexByte(ln, '[') < 0 || strings.IndexByte(ln, ']') < 0 {
		return ln
	}
	var sb strings.Builder
	sb.Grow(len(ln))
	lastEmit := 0
	i := 0
	n := len(ln)
	for i < n {
		if ln[i] != '[' {
			i++
			continue
		}
		closeRel := strings.IndexByte(ln[i+1:], ']')
		if closeRel < 0 {
			break
		}
		closeIdx := i + 1 + closeRel
		if closeIdx-i > 80 {
			i++
			continue
		}
		after := closeIdx + 1
		// Never touch Markdown links `[label](url)` or reference definitions `[id]: url`!
		if after < n && (ln[after] == '(' || ln[after] == ':') {
			i = after
			continue
		}
		inner := ln[i+1 : closeIdx]
		isBlank := isBlankASCIILine(inner)
		isEditOrCite := !isBlank && reMwEditOrCiteToken.MatchString(inner)
		isNumCite := !isBlank && !isEditOrCite && reMwNumBracketToken.MatchString(inner)
		if isBlank || isEditOrCite || isNumCite {
			cutStart := i
			if isBlank || isEditOrCite {
				for cutStart > lastEmit && (ln[cutStart-1] == ' ' || ln[cutStart-1] == '\t') {
					cutStart--
				}
			}
			sb.WriteString(ln[lastEmit:cutStart])
			lastEmit = after
			i = after
			continue
		}
		i++
	}
	if lastEmit == 0 {
		return ln
	}
	sb.WriteString(ln[lastEmit:])
	return sb.String()
}

func cleanMediaWikiMarkdown(rawMD string) string {
	bounded := truncateUTF8Safe(rawMD, maxHTMLScanChars)
	lines := strings.Split(bounded, "\n")
	out := make([]string, 0, len(lines))
	inFence := false
	var fenceChar byte
	fenceLen := 0

	for i, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if fp, rest, ok := parseFenceHeaderPrefix(ln); ok {
			leadSp := 0
			for leadSp < len(fp) && (fp[leadSp] == ' ' || fp[leadSp] == '\t') {
				leadSp++
			}
			ticks := fp[leadSp:]
			if leadSp <= 3 && len(ticks) >= 3 {
				if !inFence {
					if !(ticks[0] == '`' && strings.IndexByte(rest, '`') >= 0) {
						inFence = true
						fenceChar = ticks[0]
						fenceLen = len(ticks)
						out = append(out, ln)
						continue
					}
				} else if ticks[0] == fenceChar && len(ticks) >= fenceLen && isBlankASCIILine(rest) {
					inFence = false
					fenceChar = 0
					fenceLen = 0
					out = append(out, ln)
					continue
				}
			}
		}
		if inFence {
			out = append(out, ln)
			continue
		}
		if reMwChromeFooter.MatchString(trimmed) {
			break
		}
		if !strings.HasPrefix(trimmed, "|") {
			if reMwDropLine1.MatchString(trimmed) ||
				reMwDropJump.MatchString(trimmed) ||
				reMwDropWikidata.MatchString(trimmed) ||
				reMwDropTagline.MatchString(trimmed) ||
				reMwDropLangCount.MatchString(trimmed) ||
				(i < 40 && reMwDropChecked.MatchString(trimmed)) {
				continue
			}
		}
		if strings.IndexByte(ln, '[') >= 0 && strings.IndexByte(ln, ']') >= 0 {
			ln = stripMediaWikiInlineLinksLinear(ln)
			ln = stripMediaWikiBracketMarkersLinear(ln)
		}
		if trimmed != "" && strings.TrimSpace(ln) == "" {
			continue
		}
		out = append(out, ln)
	}
	return strings.TrimSpace(collapseExcessBlankLines(strings.Join(out, "\n")))
}

// sanitizeHTMLLangAttrFullDocGo returns the `<html lang>` value only when it has a BCP 47 shape
// (`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$`, at most 35 bytes); otherwise "". Templating leaks such as
// `{lang}`, `[locale]`, or `<%= locale %>` are rejected. Linear scan, no regexp.
func sanitizeHTMLLangAttr(raw string) string {
	v := strings.TrimSpace(raw)
	if len(v) < 2 || len(v) > 35 {
		return ""
	}
	isAlpha := func(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }
	isAlnum := func(c byte) bool { return isAlpha(c) || (c >= '0' && c <= '9') }
	i := 0
	for i < len(v) && isAlpha(v[i]) {
		i++
	}
	if i < 2 || i > 3 {
		return ""
	}
	for i < len(v) {
		if v[i] != '-' {
			return ""
		}
		i++
		start := i
		for i < len(v) && isAlnum(v[i]) {
			i++
		}
		if n := i - start; n < 2 || n > 8 {
			return ""
		}
	}
	return v
}

// ExtractHTMLDocumentFull extracts clean GFM Markdown, metadata, links, images, branding,
// structured JSON-LD data, and optional paginated slices from raw HTML without external DOM dependencies.
func insertSpaceBeforeAnchorLinear(s string) string {
	if !strings.Contains(s, "<a") {
		return s
	}
	var sb strings.Builder
	last := 0
	pos := 0
	n := len(s)
	for pos < n {
		rel := strings.Index(s[pos:], "<a")
		if rel < 0 {
			break
		}
		idx := pos + rel
		if idx > 0 && isASCIIAlnumExtract(s[idx-1]) {
			if idx+2 == n || !(isASCIIAlnumExtract(s[idx+2]) || s[idx+2] == '_') {
				if sb.Cap() == 0 {
					sb.Grow(n + 32)
				}
				sb.WriteString(s[last:idx])
				sb.WriteByte(' ')
				last = idx
			}
		}
		pos = idx + 2
	}
	if last == 0 {
		return s
	}
	sb.WriteString(s[last:])
	return sb.String()
}

func insertSpaceBetweenAdjacentCloseOpenTag(s, closeTagLower, openTagLower string) string {
	cLen := len(closeTagLower)
	oLen := len(openTagLower)
	if len(s) < cLen+oLen {
		return s
	}
	var sb strings.Builder
	last := 0
	pos := 0
	n := len(s)
	for pos+cLen+oLen <= n {
		rel := indexFoldASCIIExtract(s[pos:], closeTagLower)
		if rel < 0 {
			break
		}
		idx := pos + rel
		mid := idx + cLen
		if mid+oLen <= n && hasASCIIPrefixFoldExtract(s[mid:], openTagLower) {
			after := mid + oLen
			if after == n || !(isASCIIAlnumExtract(s[after]) || s[after] == '_') {
				if sb.Cap() == 0 {
					sb.Grow(n + 16)
				}
				sb.WriteString(s[last:mid])
				sb.WriteByte(' ')
				last = mid
			}
		}
		pos = idx + cLen
	}
	if last == 0 {
		return s
	}
	sb.WriteString(s[last:])
	return sb.String()
}

func replaceMdnLangHeadersLinear(md string) string {
	if !strings.Contains(md, "```") {
		return md
	}
	var sb strings.Builder
	last := 0
	pos := 0
	n := len(md)
	for pos < n {
		rel := strings.Index(md[pos:], "```")
		if rel < 0 {
			break
		}
		fenceIdx := pos + rel
		winStart := fenceIdx - 48
		if winStart < last {
			winStart = last
		}
		remEnd := fenceIdx + 3 + 65
		if remEnd > n {
			remEnd = n
		}
		lineEndRel := strings.IndexByte(md[fenceIdx+3:remEnd], '\n')
		if lineEndRel >= 0 && lineEndRel <= 64 {
			winEnd := fenceIdx + 3 + lineEndRel + 1
			idx := reMdnLangHeader.FindStringSubmatchIndex(md[winStart:winEnd])
			if len(idx) >= 8 && !(winStart > 0 && idx[2] == idx[3]) {
				mStart := winStart + idx[0]
				mEnd := winStart + idx[1]
				lang := strings.TrimSpace(md[winStart+idx[6] : winStart+idx[7]])
				if lang == "" {
					lang = normalizeFenceLang(md[winStart+idx[4] : winStart+idx[5]])
				}
				if sb.Cap() == 0 {
					sb.Grow(n)
				}
				sb.WriteString(md[last:mStart])
				sb.WriteString(md[winStart+idx[2] : winStart+idx[3]])
				sb.WriteString("```")
				sb.WriteString(lang)
				sb.WriteByte('\n')
				last = mEnd
				pos = mEnd
				continue
			}
		}
		pos = fenceIdx + 3
	}
	if last == 0 {
		return md
	}
	sb.WriteString(md[last:])
	return sb.String()
}

func hasListBlockMarkerQuick(seg string) bool {
	if strings.Contains(seg, "```") || strings.Contains(seg, "~~~") || strings.Contains(seg, "@@EFFENCE_") || strings.Contains(seg, "@@EFCODE_") {
		return reListBlockContent.MatchString(seg)
	}
	if strings.IndexByte(seg, '#') < 0 && strings.IndexByte(seg, '|') < 0 && strings.IndexByte(seg, '>') < 0 {
		return false
	}
	pos := 0
	n := len(seg)
	for pos < n {
		for pos < n && (seg[pos] == ' ' || seg[pos] == '\t') {
			pos++
		}
		if pos < n && (seg[pos] == '#' || seg[pos] == '|' || seg[pos] == '>') {
			return reListBlockContent.MatchString(seg)
		}
		rel := strings.IndexByte(seg[pos:], '\n')
		if rel < 0 {
			break
		}
		pos += rel + 1
	}
	return false
}

func hasPrefixFoldASCIIFullDoc(s, prefixLower string) bool {
	if len(s) < len(prefixLower) {
		return false
	}
	for i := 0; i < len(prefixLower); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 32
		}
		if c != prefixLower[i] {
			return false
		}
	}
	return true
}

func hasSuffixFoldASCIIFullDoc(s, suffixLower string) bool {
	if len(s) < len(suffixLower) {
		return false
	}
	off := len(s) - len(suffixLower)
	for i := 0; i < len(suffixLower); i++ {
		c := s[off+i]
		if c >= 'A' && c <= 'Z' {
			c += 32
		}
		if c != suffixLower[i] {
			return false
		}
	}
	return true
}

func extractPreOnlyDocumentFast(boundedRawHTML string) (string, bool) {
	md, _, _, ok := extractPreOnlyDocumentFastParts(boundedRawHTML)
	return md, ok
}

func extractPreOnlyDocumentFastParts(boundedRawHTML string) (string, string, int, bool) {
	headLim := len(boundedRawHTML)
	if headLim > 4096 {
		headLim = 4096
	}
	preIdx := indexFoldASCIIExtract(boundedRawHTML[:headLim], "<pre")
	if preIdx < 0 || preIdx+4 >= len(boundedRawHTML) {
		return "", "", 0, false
	}
	after := boundedRawHTML[preIdx+4]
	if after != '>' && !isASCIIWhitespaceByte(after) && after != '/' {
		return "", "", 0, false
	}
	prefix := boundedRawHTML[:preIdx]
	for _, dis := range []string{"<main", "<article", "<section", "<table", "<ul", "<ol", "<p", "<h1", "<h2", "<h3", "<div", "<blockquote", "<form", "<nav", "<header", "<aside", "<footer"} {
		if indexFoldASCIIExtract(prefix, dis) >= 0 {
			return "", "", 0, false
		}
	}
	preOpenEnd := -1
	var quote byte
	for cur := preIdx + 4; cur < len(boundedRawHTML); cur++ {
		ch := boundedRawHTML[cur]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
		} else if (ch == '"' || ch == '\'') && htmlquote.OpensValue(boundedRawHTML, cur) {
			quote = ch
		} else if ch == '>' {
			preOpenEnd = cur + 1
			break
		}
	}
	if preOpenEnd < 0 {
		return "", "", 0, false
	}
	preEnd := len(boundedRawHTML)
	suffixStart := len(boundedRawHTML)
	if closeRel := indexFoldASCIIExtract(boundedRawHTML[preOpenEnd:], "</pre"); closeRel >= 0 {
		closeIdx := preOpenEnd + closeRel
		if closeIdx-preOpenEnd < 64*1024 {
			return "", "", 0, false
		}
		suffix := boundedRawHTML[closeIdx:]
		for _, dis := range []string{"<main", "<article", "<section", "<table", "<ul", "<ol", "<p", "<h1", "<h2", "<h3", "<div", "<blockquote"} {
			if indexFoldASCIIExtract(suffix, dis) >= 0 {
				return "", "", 0, false
			}
		}
		preEnd = closeIdx
		suffixStart = closeIdx
	} else if preEnd-preOpenEnd < 64*1024 {
		return "", "", 0, false
	}
	inner := boundedRawHTML[preOpenEnd:preEnd]
	if strings.IndexByte(inner, '<') >= 0 && strings.IndexByte(inner, '>') >= 0 {
		inner = stripHTMLTagsQuoteAwareLinear(inner, "", maxHTMLScanChars)
	}
	if strings.IndexByte(inner, '&') >= 0 {
		inner = decodeMarkdownProseEntitiesPreservingLinksAndLt(inner)
	}
	// Single-pass linear whitespace normalization (trim per-line horizontal space, collapse blank lines <= 1)
	var sb strings.Builder
	sb.Grow(len(inner))
	n := len(inner)
	pos := 0
	blankRun := 0
	emittedAny := false
	for pos < n {
		nlRel := strings.IndexByte(inner[pos:], '\n')
		lineEnd := n
		if nlRel >= 0 {
			lineEnd = pos + nlRel
		}
		line := inner[pos:lineEnd]
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		// Trim leading/trailing spaces & tabs
		s := 0
		e := len(line)
		for s < e && (line[s] == ' ' || line[s] == '\t') {
			s++
		}
		for e > s && (line[e-1] == ' ' || line[e-1] == '\t') {
			e--
		}
		if s >= e {
			if emittedAny {
				blankRun++
			}
		} else {
			if emittedAny {
				if blankRun > 0 {
					sb.WriteString("\n\n")
				} else {
					sb.WriteByte('\n')
				}
			}
			blankRun = 0
			emittedAny = true
			// Collapse internal runs of >= 2 spaces/tabs to single space using slice writes
			seg := line[s:e]
			if strings.Contains(seg, "  ") || strings.IndexByte(seg, '\t') >= 0 {
				runStart := 0
				for i := 0; i < len(seg); {
					ch := seg[i]
					if ch == ' ' || ch == '\t' {
						j := i + 1
						for j < len(seg) && (seg[j] == ' ' || seg[j] == '\t') {
							j++
						}
						if ch == '\t' || j-i > 1 {
							if i > runStart {
								sb.WriteString(seg[runStart:i])
							}
							sb.WriteByte(' ')
							runStart = j
						}
						i = j
					} else {
						i++
					}
				}
				if runStart < len(seg) {
					sb.WriteString(seg[runStart:])
				}
			} else {
				sb.WriteString(seg)
			}
		}
		if nlRel < 0 {
			break
		}
		pos = lineEnd + 1
	}
	out := sb.String()
	if out == "" {
		return "", "", 0, false
	}
	return out, prefix, suffixStart, true
}

// replaceSentinelPrefixFullDocGo puts each entry of stash in the place of its first placeholder and empties it. Further
// placeholders of the same entry are removed: a page can hide them in character references, and one long entry written
// many times would fill the memory.
func replaceSentinelPrefix(s, prefix, suffix string, stash []string) string {
	if !strings.Contains(s, prefix) {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	pos := 0
	n := len(s)
	pLen := len(prefix)
	sLen := len(suffix)
	for pos < n {
		rel := strings.Index(s[pos:], prefix)
		if rel < 0 {
			break
		}
		hit := pos + rel
		numStart := hit + pLen
		p := numStart
		for p < n && s[p] >= '0' && s[p] <= '9' {
			p++
		}
		if p > numStart && p+sLen <= n && s[p:p+sLen] == suffix {
			idx, err := strconv.Atoi(s[numStart:p])
			sb.WriteString(s[pos:hit])
			if err == nil && idx >= 0 && idx < len(stash) {
				sb.WriteString(stash[idx])
				stash[idx] = ""
			}
			pos = p + sLen
			continue
		}
		sb.WriteString(s[pos:numStart])
		pos = numStart
	}
	if pos == 0 {
		return s
	}
	sb.WriteString(s[pos:])
	return sb.String()
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func stripMarkdownImagesLinear(prose string) string {
	if !strings.Contains(prose, "![") {
		return prose
	}
	lines := strings.Split(prose, "\n")
	changed := false
	for li, line := range lines {
		if !strings.Contains(line, "![") {
			continue
		}
		cursors := newMdLineCursors()
		var out strings.Builder
		lastIdx := 0
		i := 0
		for i < len(line) {
			ch := line[i]
			if ch == '`' && !isBackslashEscapedAt(line, i) {
				tEnd, sEnd := scanCodeSpanEndLinear(line, i, cursors)
				if sEnd > 0 {
					i = sEnd
				} else {
					i = tEnd
				}
				continue
			}
			if ch == '!' && !isBackslashEscapedAt(line, i) {
				if tok := tryParseMarkdownLinkOrImageAt(line, i, cursors, false); tok != nil && tok.isImage {
					out.WriteString(line[lastIdx:i])
					i = tok.end
					lastIdx = i
					changed = true
					continue
				}
			}
			i++
		}
		if lastIdx > 0 {
			out.WriteString(line[lastIdx:])
			lines[li] = out.String()
		}
	}
	if !changed {
		return prose
	}
	return strings.Join(lines, "\n")
}
