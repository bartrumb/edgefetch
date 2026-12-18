package extract

// Frozen copy of the Go page extractor that DSL v2 batch 55 replaced (Bosch eBike help pages). Tests only: the parity
// suite compares the spec with it. Helpers without the b55 prefix keep their names because tests of older batches call
// them. The React Suspense rescue it called stays live (rescueReactSuspenseSlotsGo), so the copy calls that.

import (
	"net/url"
	"strings"
)

// b55Frozen runs the old Go of one mode with the page checks its dispatcher made.
func b55Frozen(mode, rawHTML, pageURL string) *DeclarativePostFetchResult {
	u, err := url.Parse(pageURL)
	if err != nil || strings.IndexByte(rawHTML, '<') < 0 {
		return nil
	}
	ctx := &htmlExtractContextDeclHTML{u: u, baseURL: pageURL, host: strings.ToLower(u.Hostname()), path: u.Path, rawHTML: rawHTML, getCurrentMD: func() string { return b51PageMD(rawHTML, pageURL) }, htmlToMD: func(frag, base string) (string, []string) {
		ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{BaseURL: base, IncludeImages: true})
		return ext.Markdown, ext.Links
	}}
	for _, p := range strings.Split(u.Path, "/") {
		if p != "" {
			ctx.parts = append(ctx.parts, p)
		}
	}
	switch mode {
	case "bosch_help_html":
		return b55RunBoschHelpExtractorDeclHTML(ctx, "bosch-ebike-help")
	}
	return nil
}

func stripDropTagsLinearDeclHTML(rawHTML string, dropTags map[string]bool, maxChars int) string {
	if rawHTML == "" || len(dropTags) == 0 {
		return rawHTML
	}
	if maxChars <= 0 {
		maxChars = HardMaxHTMLDocChars
	}
	src := truncateUTF8SafeFullDocGo(rawHTML, maxChars)
	anyTagPresent := false
	for t := range dropTags {
		if t != "" && indexFoldASCIIExtract(src, "<"+t) >= 0 {
			anyTagPresent = true
			break
		}
	}
	if !anyTagPresent {
		return src
	}
	var chunks []string
	lastKeep := 0
	skipTag := ""
	skipDepth := 0
	skipStart := 0

	scanHTMLTagsLinearFullDocGo(src, func(tag scannedTagFullDocGo) bool {
		tLower := tag.tagNameLower
		isSelf := !tag.isClosing && (voidHTMLTagsFullDocGo[tLower] || tag.isSelfClosing)
		if skipDepth > 0 {
			if tLower == skipTag {
				if tag.isClosing {
					skipDepth--
					if skipDepth == 0 {
						lastKeep = tag.end
					}
				} else if !isSelf {
					skipDepth++
				}
			}
			return true
		}
		if !tag.isClosing && dropTags[tLower] {
			chunks = append(chunks, src[lastKeep:tag.index])
			if isSelf {
				lastKeep = tag.end
			} else {
				skipTag = tLower
				skipDepth = 1
				skipStart = tag.index
			}
		}
		return true
	}, maxChars, true)

	if len(chunks) == 0 && skipDepth == 0 {
		return src
	}
	if skipDepth > 0 {
		// Unclosed drop tag: drop everything from skipStart onward for safety on <script>/<style>.
		_ = skipStart
	} else if lastKeep < len(src) {
		chunks = append(chunks, src[lastKeep:])
	}
	return strings.Join(chunks, "")
}

func stripTagsByClassLinearDeclHTML(rawHTML string, dropClasses map[string]bool, maxChars int) string {
	if rawHTML == "" || len(dropClasses) == 0 {
		return rawHTML
	}
	if maxChars <= 0 {
		maxChars = HardMaxHTMLDocChars
	}
	src := truncateUTF8SafeFullDocGo(rawHTML, maxChars)
	if indexFoldASCIIExtract(src, "class") < 0 {
		return src
	}
	anyClassPresent := false
	for c := range dropClasses {
		if c != "" && indexFoldASCIIExtract(src, c) >= 0 {
			anyClassPresent = true
			break
		}
	}
	if !anyClassPresent {
		return src
	}
	var chunks []string
	lastKeep := 0
	skipTag := ""
	skipDepth := 0
	skipStart := 0

	scanHTMLTagsLinearFullDocGo(src, func(tag scannedTagFullDocGo) bool {
		tLower := tag.tagNameLower
		isSelf := !tag.isClosing && (voidHTMLTagsFullDocGo[tLower] || tag.isSelfClosing)
		if skipDepth > 0 {
			if tLower == skipTag {
				if tag.isClosing {
					skipDepth--
					if skipDepth == 0 {
						lastKeep = tag.end
					}
				} else if !isSelf {
					skipDepth++
				}
			}
			return true
		}
		if !tag.isClosing && tag.attrs != "" && indexFoldASCIIExtract(tag.attrs, "class") >= 0 {
			attrs := parseTagAttrsFullDocGo(tag.attrs)
			if cls := attrs["class"]; cls != "" {
				matched := false
				for _, tok := range strings.Fields(strings.ToLower(cls)) {
					if dropClasses[tok] {
						matched = true
						break
					}
				}
				if matched {
					chunks = append(chunks, src[lastKeep:tag.index])
					if isSelf {
						lastKeep = tag.end
					} else {
						skipTag = tLower
						skipDepth = 1
						skipStart = tag.index
					}
				}
			}
		}
		return true
	}, maxChars, true)

	if len(chunks) == 0 && skipDepth == 0 {
		return src
	}
	if skipDepth > 0 {
		chunks = append(chunks, src[skipStart:])
	} else if lastKeep < len(src) {
		chunks = append(chunks, src[lastKeep:])
	}
	return strings.Join(chunks, "")
}

func matchesRawElemSelectorDeclHTML(tag scannedTagFullDocGo, tagFilter, classFilterLower, attrKey, attrVal string) bool {
	return matchesRawElemSelectorStructDeclHTML(tag, RawElementSelector{
		Tag:   tagFilter,
		Class: classFilterLower,
		Attr:  attrKey,
		Val:   attrVal,
	})
}

func extractFirstRawElementSpanOrBoundedDeclHTML(rawHTML string, selectors ...RawElementSelector) (rawElementSpanDeclHTML, bool) {
	return extractFirstRawElementHTMLInternal(rawHTML, true, selectors...)
}

func extractAllTopLevelRawElementSlicesDeclHTML(src, tagFilter, classFilterLower, attrKey, attrVal string, limit int) []rawElementSpanDeclHTML {
	if src == "" || limit <= 0 {
		return nil
	}
	if !canAnyRawElemSelectorMatchDeclHTML(src, RawElementSelector{Tag: tagFilter, Class: classFilterLower, Attr: attrKey, Val: attrVal}) {
		return nil
	}
	var out []rawElementSpanDeclHTML
	matchTag := ""
	depth := 0
	startIdx := -1
	scanHTMLTagsLinearFullDocGo(src, func(tag scannedTagFullDocGo) bool {
		if tag.isDeclaration {
			return true
		}
		if depth == 0 {
			if matchesRawElemSelectorDeclHTML(tag, tagFilter, classFilterLower, attrKey, attrVal) {
				matchTag = tag.tagNameLower
				startIdx = tag.index
				depth = 1
			}
			return true
		}
		if tag.tagNameLower == matchTag {
			if tag.isClosing {
				depth--
				if depth == 0 {
					out = append(out, rawElementSpanDeclHTML{html: src[startIdx:tag.end], start: startIdx, end: tag.end})
					if len(out) >= limit {
						return false
					}
					matchTag = ""
					startIdx = -1
				}
			} else if !tag.isSelfClosing && !voidHTMLTagsFullDocGo[tag.tagNameLower] {
				depth++
			}
		}
		return true
	}, HardMaxHTMLDocChars, true)
	return out
}

func extractAllTopLevelRawElementSlicesOrBoundedDeclHTML(src, tagFilter, classFilterLower, attrKey, attrVal string, limit int, flushOnNestedMatch bool) []rawElementSpanDeclHTML {
	if src == "" || limit <= 0 {
		return nil
	}
	sel := RawElementSelector{Tag: tagFilter, Class: classFilterLower, Attr: attrKey, Val: attrVal}
	if !canAnyRawElemSelectorMatchDeclHTML(src, sel) {
		return nil
	}
	var out []rawElementSpanDeclHTML
	matchTag := ""
	depth := 0
	startIdx := -1
	siblingBoundaryIdx := -1
	skipTag := ""
	skipDepth := 0
	innerContainerDepth := make(map[string]int, 8)

	flushBounded := func(limitIdx int) {
		if startIdx < 0 {
			return
		}
		endIdx := limitIdx
		if siblingBoundaryIdx > startIdx && (endIdx < 0 || siblingBoundaryIdx < endIdx) {
			endIdx = siblingBoundaryIdx
		}
		if endIdx > startIdx {
			out = append(out, rawElementSpanDeclHTML{html: src[startIdx:endIdx], start: startIdx, end: endIdx})
		}
		matchTag = ""
		depth = 0
		startIdx = -1
		siblingBoundaryIdx = -1
		for k := range innerContainerDepth {
			delete(innerContainerDepth, k)
		}
	}

	scanHTMLTagsLinearFullDocGo(src, func(tag scannedTagFullDocGo) bool {
		if tag.isDeclaration {
			return true
		}
		tLower := tag.tagNameLower
		isSelf := !tag.isClosing && (voidHTMLTagsFullDocGo[tLower] || tag.isSelfClosing)
		if skipDepth > 0 {
			if tLower == skipTag {
				if tag.isClosing {
					skipDepth--
					if skipDepth == 0 {
						skipTag = ""
					}
				} else if !isSelf {
					skipDepth++
				}
			}
			return true
		}
		if tLower == "script" || tLower == "style" || tLower == "noscript" || tLower == "template" || tLower == "svg" {
			if !tag.isClosing && !isSelf {
				skipTag = tLower
				skipDepth = 1
			}
			return true
		}
		if depth == 0 {
			if matchesRawElemSelectorStructDeclHTML(tag, sel) {
				matchTag = tLower
				startIdx = tag.index
				depth = 1
				siblingBoundaryIdx = -1
			}
			return true
		}
		if flushOnNestedMatch && !tag.isClosing && !isSelf && tLower == matchTag && matchesRawElemSelectorStructDeclHTML(tag, sel) {
			flushBounded(tag.index)
			if len(out) >= limit {
				return false
			}
			matchTag = tLower
			startIdx = tag.index
			depth = 1
			return true
		}
		if tLower == matchTag {
			if tag.isClosing {
				depth--
				if depth == 0 {
					out = append(out, rawElementSpanDeclHTML{html: src[startIdx:tag.end], start: startIdx, end: tag.end})
					if len(out) >= limit {
						return false
					}
					matchTag = ""
					startIdx = -1
					siblingBoundaryIdx = -1
					for k := range innerContainerDepth {
						delete(innerContainerDepth, k)
					}
				}
			} else if !isSelf {
				depth++
			}
			return true
		}
		if tag.isClosing {
			switch tLower {
			case "main", "section", "article", "body", "html", "form", "aside", "footer", "header", "nav":
				if innerContainerDepth[tLower] > 0 {
					innerContainerDepth[tLower]--
				} else {
					flushBounded(tag.index)
					if len(out) >= limit {
						return false
					}
				}
			case "blockquote":
				if innerContainerDepth[tLower] > 0 {
					innerContainerDepth[tLower]--
				}
			}
		} else if !isSelf {
			switch tLower {
			case "footer", "aside":
				if siblingBoundaryIdx < 0 && innerContainerDepth["article"] == 0 && innerContainerDepth["section"] == 0 && innerContainerDepth["blockquote"] == 0 {
					siblingBoundaryIdx = tag.index
				}
				innerContainerDepth[tLower]++
			case "main", "section", "article", "body", "html", "form", "header", "nav", "blockquote":
				innerContainerDepth[tLower]++
			}
		}
		return true
	}, HardMaxHTMLDocChars, true)

	if depth > 0 && startIdx >= 0 && len(out) < limit {
		flushBounded(len(src))
	}
	return out
}

func extractRawTitleBySelectorsDeclHTML(rawHTML string, doc *HTMLDoc, specs []RawElementSelector, cssFallbacks []string) string {
	for idx, spec := range specs {
		slices := extractAllTopLevelRawElementSlicesDeclHTML(rawHTML, spec.Tag, spec.Class, spec.Attr, spec.Val, 8)
		for _, sp := range slices {
			if t := SanitizeScrapedMeta(stripTagsInlineEscapingBracketEntitiesGo(sp.html)); t != "" {
				return t
			}
		}
		if doc != nil && idx < len(cssFallbacks) && cssFallbacks[idx] != "" {
			if rawText := strings.TrimSpace(doc.Text(cssFallbacks[idx])); rawText != "" {
				if t := SanitizeScrapedMeta(escapeMarkdownLinkLabelGo(rawText)); t != "" {
					return t
				}
			}
		}
	}
	return ""
}

func extractRawMetaTitleEscapingBracketsDeclHTML(rawHTML, key string) string {
	if indexFoldASCIIExtract(rawHTML, "<meta") < 0 {
		return ""
	}
	targetKey := strings.ToLower(key)
	result := ""
	scanHTMLTagsLinearFullDocGo(rawHTML, func(tag scannedTagFullDocGo) bool {
		if tag.isDeclaration || tag.isClosing || tag.tagNameLower != "meta" {
			return true
		}
		attrs := parseHTMLTagAttrsGo(tag.attrs)
		nameVal := attrs["name"]
		if nameVal == "" {
			nameVal = attrs["property"]
		}
		if nameVal == "" {
			nameVal = attrs["itemprop"]
		}
		if strings.ToLower(nameVal) == targetKey && attrs["content"] != "" {
			decoded := decodeMarkdownEntitiesEscapingLinkBracketsPreservingLtGo(strings.TrimSpace(attrs["content"]))
			if clean := SanitizeScrapedMeta(decoded); clean != "" {
				result = clean
				return false
			}
		}
		return true
	}, 120_000, true)
	return result
}

func extractRawElemsInsideContainersDeclHTML(rawHTML string, containerSpecs []RawElementSelector, itemTags map[string]bool, limit int) []string {
	if rawHTML == "" || limit <= 0 {
		return nil
	}
	matchTag := ""
	cDepth := 0
	cStart := -1
	var containers []string
	scanHTMLTagsLinearFullDocGo(rawHTML, func(tag scannedTagFullDocGo) bool {
		if tag.isDeclaration {
			return true
		}
		if cDepth == 0 {
			for _, spec := range containerSpecs {
				if matchesRawElemSelectorStructDeclHTML(tag, spec) {
					matchTag = tag.tagNameLower
					cStart = tag.index
					cDepth = 1
					return true
				}
			}
			return true
		}
		if tag.tagNameLower == matchTag {
			if tag.isClosing {
				cDepth--
				if cDepth == 0 {
					containers = append(containers, rawHTML[cStart:tag.end])
					matchTag = ""
					cStart = -1
					if len(containers) >= 8 {
						return false
					}
				}
			} else if !tag.isSelfClosing && !voidHTMLTagsFullDocGo[tag.tagNameLower] {
				cDepth++
			}
		}
		return true
	}, HardMaxHTMLDocChars, true)

	var out []string
	for _, cHTML := range containers {
		type openRec struct {
			tagLower string
			start    int
			depth    int
			outIdx   int
		}
		var stack []openRec
		scanHTMLTagsLinearFullDocGo(cHTML, func(tag scannedTagFullDocGo) bool {
			if tag.isDeclaration {
				return true
			}
			tLower := tag.tagNameLower
			isSelf := !tag.isClosing && (tag.isSelfClosing || voidHTMLTagsFullDocGo[tLower])
			if !tag.isClosing && !isSelf && itemTags[tLower] && len(out) < limit {
				outIdx := len(out)
				out = append(out, "")
				stack = append(stack, openRec{tagLower: tLower, start: tag.index, depth: 1, outIdx: outIdx})
				return true
			}
			if len(stack) > 0 {
				for si := len(stack) - 1; si >= 0; si-- {
					if stack[si].tagLower == tLower {
						if tag.isClosing {
							stack[si].depth--
							if stack[si].depth == 0 {
								out[stack[si].outIdx] = cHTML[stack[si].start:tag.end]
								stack = append(stack[:si], stack[si+1:]...)
							}
						} else if !isSelf {
							stack[si].depth++
						}
						break
					}
				}
			}
			return true
		}, HardMaxHTMLDocChars, true)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func extractTechDocBreadcrumbsDeclHTML(rawHTML string, doc *HTMLDoc) string {
	var crumbs []string
	seen := make(map[string]bool)
	type crumbGroup struct {
		containers []RawElementSelector
		tags       map[string]bool
		fallback   string
	}
	groups := []crumbGroup{
		{
			containers: []RawElementSelector{{Class: "ft-breadcrumb"}},
			tags:       map[string]bool{"a": true, "span": true},
			fallback:   `.ft-breadcrumb a, .ft-breadcrumb span`,
		},
		{
			containers: []RawElementSelector{{Tag: "nav", Attr: "aria-label", AttrSubstr: "breadcrumb"}},
			tags:       map[string]bool{"a": true, "li": true, "span": true},
			fallback:   `nav[aria-label*="breadcrumb" i] a, nav[aria-label*="breadcrumb" i] li, nav[aria-label*="breadcrumb" i] span`,
		},
		{
			containers: []RawElementSelector{{Class: "breadcrumb"}},
			tags:       map[string]bool{"a": true, "li": true},
			fallback:   `.breadcrumb a, .breadcrumb li`,
		},
	}
	for _, g := range groups {
		rawElems := extractRawElemsInsideContainersDeclHTML(rawHTML, g.containers, g.tags, 24)
		for _, elHTML := range rawElems {
			if elHTML == "" {
				continue
			}
			t := SanitizeScrapedMeta(escapeMarkdownBracketsOnlyGo(stripTagsInlineEscapingBracketEntitiesGo(elHTML)))
			if t == "" || t == "/" || t == ">" || t == "›" || seen[t] {
				continue
			}
			seen[t] = true
			crumbs = append(crumbs, t)
		}
		if len(crumbs) == 0 && doc != nil {
			nodes := doc.Select(g.fallback, 24)
			for _, n := range nodes {
				t := SanitizeScrapedMeta(escapeMarkdownLinkLabelGo(n.Text()))
				if t == "" || t == "/" || t == ">" || t == "›" || seen[t] {
					continue
				}
				seen[t] = true
				crumbs = append(crumbs, t)
			}
		}
		if len(crumbs) > 0 {
			break
		}
	}
	return strings.Join(crumbs, " › ")
}

func extractTechDocModelsDeclHTML(ctx *htmlExtractContextDeclHTML, doc *HTMLDoc) []string {
	var models []string
	seen := make(map[string]bool)
	addModel := func(raw string) {
		for _, tok := range strings.Split(raw, ",") {
			m := SanitizeScrapedMeta(tok)
			if m != "" && len(m) <= 64 && !seen[m] && len(models) < 20 {
				seen[m] = true
				models = append(models, m)
			}
		}
	}
	if ctx != nil && ctx.u != nil {
		if qm := ctx.u.Query().Get("models"); qm != "" {
			addModel(qm)
		}
		if qm := ctx.u.Query().Get("model"); qm != "" {
			addModel(qm)
		}
	}
	for _, el := range doc.Select("[data-models], .ft-metadata-value, .model-badge", 20) {
		if dm := el.AttrOrEmpty("data-models"); dm != "" {
			addModel(dm)
		} else {
			addModel(el.Text())
		}
	}
	return models
}

func collectTechDocPDFLinksDeclHTML(doc *HTMLDoc, base *url.URL) []string {
	var pdfs []string
	seen := make(map[string]bool)
	for _, a := range doc.Select("a[href]", 300) {
		href := strings.TrimSpace(a.AttrOrEmpty("href"))
		if href == "" {
			continue
		}
		low := strings.ToLower(href)
		if !strings.Contains(low, ".pdf") {
			continue
		}
		resolved := resolveRelativeHTTPSURLDeclHTML(href, base)
		if resolved == "" {
			continue
		}
		u, err := url.Parse(resolved)
		if err != nil {
			continue
		}
		lowPath := strings.ToLower(u.Path)
		if !strings.HasSuffix(lowPath, ".pdf") && !strings.Contains(strings.ToLower(u.RawQuery), ".pdf") {
			continue
		}
		if !seen[resolved] && len(pdfs) < 40 {
			seen[resolved] = true
			pdfs = append(pdfs, resolved)
		}
	}
	return pdfs
}

func b55RunBoschHelpExtractorDeclHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	bounded := truncateUTF8SafeFullDocGo(ctx.rawHTML, HardMaxHTMLDocChars)
	cleaned := stripDataImageURIsDeclHTML(bounded)
	cleaned = rescueReactSuspenseSlotsGo(cleaned)
	cleaned = stripDropTagsLinearDeclHTML(cleaned, map[string]bool{
		"script": true, "style": true, "noscript": true, "template": true, "svg": true,
	}, HardMaxHTMLDocChars)
	cleaned = stripTagsByClassLinearDeclHTML(cleaned, map[string]bool{
		"dodo-service-include__error": true,
		"cookie-banner":               true,
	}, HardMaxHTMLDocChars)
	// The Help Center is a hash-routed SPA (server paths redirect to /#/help-center/...). Both the static
	// shell and a browser render captured before the topic tiles load contain only dodo-service-include
	// chrome: the loading spinner, the "Scheduled maintenance" placeholder, the help-center search header,
	// "Other contents" quick links, the generic "Any questions?" contact stage and the "Rate your experience"
	// feedback CTA. None of it is page content, so strip it; a shell with nothing else left yields no adapter
	// result instead of landing text. Every one of these blocks carries the Bosch "ebds" design-system classes,
	// so a single substring gate keeps non-Bosch / hostile inputs on the original single strip pass.
	if strings.Contains(cleaned, "ebds") {
		cleaned = stripTagsByClassLinearDeclHTML(cleaned, map[string]bool{
			"dodo-service-include__loading":     true,
			"dodo-service-include__maintenance": true,
			"app-header":                        true,
			"app-tile-loading":                  true,
			"app-other-contents":                true,
			"ebds-stage-generic__container":     true,
			"ebweb-feedback-cta":                true,
			// Article chrome: the "Back" link, the "Tell a friend" share card, "Was this helpful?" and icon names.
			"back-button":                 true,
			"product-asset__card-content": true,
			"asset-feedback":              true,
			"ebds-sr-only":                true,
		}, HardMaxHTMLDocChars)
	}

	doc := ParseHTMLDoc(cleaned, HardMaxHTMLDocChars)
	title := extractRawTitleBySelectorsDeclHTML(
		cleaned,
		doc,
		[]RawElementSelector{{Tag: "h1"}},
		[]string{"h1"},
	)
	if title == "" {
		title = extractRawMetaTitleEscapingBracketsDeclHTML(ctx.rawHTML, "og:title")
	}
	if title == "" {
		title = extractRawTitleBySelectorsDeclHTML(
			cleaned,
			doc,
			[]RawElementSelector{{Tag: "title"}},
			[]string{"title"},
		)
	}
	for _, suf := range []string{" - Bosch eBike Systems", " | Bosch eBike Systems"} {
		if strings.HasSuffix(title, suf) {
			title = strings.TrimSpace(strings.TrimSuffix(title, suf))
		}
	}

	breadcrumbs := extractTechDocBreadcrumbsDeclHTML(cleaned, doc)
	models := extractTechDocModelsDeclHTML(ctx, doc)
	pdfLinks := collectTechDocPDFLinksDeclHTML(doc, ctx.u)

	var bodySpan rawElementSpanDeclHTML
	hasBodySpan := false
	var bodyHTML string
	rawBoschMatch := func(sel string) (rawElementSpanDeclHTML, bool) {
		switch sel {
		case "article":
			return extractFirstRawElementSpanOrBoundedDeclHTML(cleaned, RawElementSelector{Tag: "article"})
		case ".article-body":
			return extractFirstRawElementSpanOrBoundedDeclHTML(cleaned, RawElementSelector{Class: "article-body"})
		case "main":
			return extractFirstRawElementSpanOrBoundedDeclHTML(cleaned, RawElementSelector{Tag: "main"})
		case `[role="main"]`:
			return extractFirstRawElementSpanOrBoundedDeclHTML(cleaned, RawElementSelector{Attr: "role", Val: "main"})
		case `div[data-ef-suspense="1"]`:
			return extractFirstRawElementSpanOrBoundedDeclHTML(cleaned, RawElementSelector{Tag: "div", Attr: "data-ef-suspense", Val: "1"})
		}
		return rawElementSpanDeclHTML{}, false
	}
	for _, sel := range []string{"article", ".article-body", "main", `[role="main"]`, `div[data-ef-suspense="1"]`} {
		if sp, ok := rawBoschMatch(sel); ok && len(strings.TrimSpace(stripTagsInlineLinear(sp.html))) >= 20 {
			bodySpan = sp
			hasBodySpan = true
			bodyHTML = sp.html
			break
		}
	}
	if hasBodySpan {
		rawSlots := extractAllTopLevelRawElementSlicesOrBoundedDeclHTML(cleaned, "div", "", "data-ef-suspense", "1", 16, false)
		if len(rawSlots) > 0 {
			var extra []string
			for _, sl := range rawSlots {
				if sl.start >= bodySpan.start && sl.end <= bodySpan.end {
					continue
				}
				if tr := strings.TrimSpace(sl.html); tr != "" {
					extra = append(extra, tr)
				}
			}
			if len(extra) > 0 {
				bodyHTML += "\n" + strings.Join(extra, "\n")
			}
		}
	} else {
		// Concatenate rescued Suspense slots if main/article was absent or < 20 chars.
		rawSlots := extractAllTopLevelRawElementSlicesOrBoundedDeclHTML(cleaned, "div", "", "data-ef-suspense", "1", 16, false)
		if len(rawSlots) > 0 {
			var parts []string
			for _, sl := range rawSlots {
				if tr := strings.TrimSpace(sl.html); tr != "" {
					parts = append(parts, tr)
				}
			}
			bodyHTML = strings.Join(parts, "\n")
		}
	}
	bodyHTML = stripDropTagsLinearDeclHTML(bodyHTML, map[string]bool{
		"nav": true, "aside": true, "footer": true, "header": true,
	}, HardMaxHTMLDocChars)

	bodyMD := ""
	var bodyLinks []string
	if strings.TrimSpace(bodyHTML) != "" {
		md, ls := ctx.htmlToMD(bodyHTML, ctx.baseURL)
		bodyMD = strings.TrimSpace(stripLeadingMarkdownH1Go(md))
		bodyLinks = ls
	}
	if bodyMD == "" && len(pdfLinks) == 0 {
		return nil
	}

	if title == "" {
		title = "Bosch eBike Systems Help"
	}
	var bullets []string
	if breadcrumbs != "" {
		bullets = append(bullets, "- **Breadcrumbs**: "+escapeMarkdownBracketsOnlyGo(breadcrumbs))
	}
	if len(models) > 0 {
		bullets = append(bullets, "- **Models**: "+escapeMarkdownBracketsOnlyGo(strings.Join(models, ", ")))
	}

	sections := []string{"# " + escapeMarkdownBracketsOnlyGo(title)}
	if len(bullets) > 0 {
		sections = append(sections, strings.Join(bullets, "\n"))
	}
	if bodyMD != "" {
		sections = append(sections, bodyMD)
	}
	if len(pdfLinks) > 0 {
		var pdfLines []string
		for _, p := range pdfLinks {
			pdfLines = append(pdfLines, "- "+formatSafeMarkdownLinkSchemaGo(p, p))
		}
		sections = append(sections, "## PDF Manuals\n\n"+strings.Join(pdfLines, "\n"))
	}

	allLinks := append([]string(nil), pdfLinks...)
	allLinks = append(allLinks, bodyLinks...)
	outMD := stripDataImageURIsDeclHTML(strings.Join(sections, "\n\n"))
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    outMD,
		Links:       allLinks,
	}
}
