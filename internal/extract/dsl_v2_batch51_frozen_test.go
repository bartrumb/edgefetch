package extract

// Frozen copies of the Go page extractors that DSL v2 batch 51 replaced. Tests only: the parity suites compare the specs
// with them. The helpers at the end keep their names because the frozen code of older batches calls them.

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// b51PageMD is the Markdown of the page as the pipeline hands it to an extractor.
func b51PageMD(rawHTML, pageURL string) string {
	md, _ := dslExtractMainMarkdownNoImagesGo(rawHTML, pageURL)
	return md
}

func b51Frozen(mode, rawHTML, pageURL string) *DeclarativePostFetchResult {
	u, err := url.Parse(pageURL)
	if err != nil {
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
	var out *DeclarativePostFetchResult
	switch mode {
	case "stackexchange_html":
		out = b51RunStackExchangeExtractorDeclHTML(ctx, "stackexchange-qa")
	case "sram_docs_html":
		out = b51RunSramDocsExtractorDeclHTML(ctx, "sram-docs")
	case "giant_liv_html":
		out = b51RunGiantLivHTMLExtractorDeclHTML(ctx, "giant-liv-bikes")
	case "statuspage_html":
		out = b51RunWave2aHTMLMode(mode, ctx, "atlassian-statuspage")
	case "arc_xp_html":
		out = b51RunWave2aHTMLMode(mode, ctx, "arc-xp")
	case "status_page_pack_html":
		out = b51RunStatusPagePackHTML(ctx, "status-page-pack")
		if out != nil && (isHelpCenterExactErrorHeading(out.Title) || waveCommonIsNegativeTitle(out.Title, &wave2bHelpCenterNegShellOpts.Title)) {
			return nil
		}
	case "civicplus_agenda_html", "courseleaf_courses_html":
		if waveCommonHasNegativeShell("", rawHTML, "", pageURL, &wave2dDevNegShellOpts) {
			return nil
		}
		if mode == "civicplus_agenda_html" && b51Round2IsCivicPlus(rawHTML) {
			out = b51Round2RunCivicPlusAgenda(rawHTML, u, "civicplus")
		} else if mode == "courseleaf_courses_html" && b51Round2IsCourseLeaf(rawHTML) {
			out = b51Round2RunCourseLeaf(rawHTML, u, "courseleaf")
		}
	default:
		out = b51RunWave2bCyclingHTMLMode(mode, ctx, "")
	}
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTMLWithOpts(out, false)
}

func b51RunStackExchangeExtractorDeclHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	cleanHTML := stripScriptsAndStylesDeclHTML(ctx.rawHTML)
	var qHeaderInner string
	if qHeaderOpen, ok := findOpenTagLinearDeclHTML(cleanHTML, "div", func(a string) bool {
		id, _ := getAttrValueLinearDeclHTML(a, "id")
		return id == "question-header"
	}, 0); ok {
		qHeaderInner, _ = extractBalancedDivAtDeclHTML(cleanHTML, qHeaderOpen.index)
	}
	h1Scope := cleanHTML
	if qHeaderInner != "" {
		h1Scope = qHeaderInner
	}
	h1Inner, _ := findElementInnerLinearDeclHTML(h1Scope, "h1", nil, 0)
	title := SanitizeScrapedMeta(b51ReSEClosedSuffixDeclHTML.ReplaceAllString(stripTagsInlineLinear(h1Inner), ""))

	qOpen, okQ := findOpenTagLinearDeclHTML(cleanHTML, "div", func(a string) bool {
		id, _ := getAttrValueLinearDeclHTML(a, "id")
		return id == "question"
	}, 0)
	if !okQ || title == "" {
		return nil
	}
	qInner, okQI := extractBalancedDivAtDeclHTML(cleanHTML, qOpen.index)
	if !okQI || qInner == "" {
		return nil
	}

	extractPostBody := func(block string) string {
		bodyOpen, okB := findOpenTagLinearDeclHTML(block, "div", func(a string) bool {
			return attrHasTokenLinearDeclHTML(a, "class", "s-prose") ||
				attrHasTokenLinearDeclHTML(a, "class", "js-post-body") ||
				attrHasTokenLinearDeclHTML(a, "class", "post-text")
		}, 0)
		if !okB {
			return ""
		}
		inner, okI := extractBalancedDivAtDeclHTML(block, bodyOpen.index)
		if !okI || inner == "" {
			return ""
		}
		md, _ := ctx.htmlToMD(inner, ctx.baseURL)
		return strings.TrimSpace(md)
	}

	extractComments := func(block string) []string {
		var out []string
		for _, cm := range findAllElementInnersLinearDeclHTML(block, "span", func(a string) bool {
			return attrHasTokenLinearDeclHTML(a, "class", "comment-copy")
		}, 6) {
			txt := escapeDeclMarkdownBrackets(SanitizeScrapedMeta(stripTagsInlineLinear(cm)))
			if txt != "" && len(out) < 6 {
				out = append(out, "> - *Comment*: "+txt)
			}
		}
		return out
	}

	qScore, hasQScore := getAttrValueLinearDeclHTML(qOpen.attrStr, "data-score")
	if !hasQScore {
		vcInner, _ := findElementInnerLinearDeclHTML(qInner, "div", func(a string) bool {
			return attrHasTokenLinearDeclHTML(a, "class", "js-vote-count")
		}, 0)
		qScore = stripTagsInlineLinear(vcInner)
	}
	qScore = escapeDeclMarkdownBrackets(SanitizeScrapedMeta(qScore))

	var tags []string
	seenTag := make(map[string]bool)
	for _, inner := range findAllElementInnersLinearDeclHTML(qInner, "a", func(a string) bool {
		return attrHasTokenLinearDeclHTML(a, "class", "post-tag")
	}, 16) {
		t := sanitizeDeclInlineCodeVal(SanitizeScrapedMeta(stripTagsInlineLinear(inner)))
		if t != "" && !seenTag[t] {
			seenTag[t] = true
			tags = append(tags, "`"+t+"`")
			if len(tags) >= 8 {
				break
			}
		}
	}

	qMd := extractPostBody(qInner)
	if qMd == "" {
		return nil
	}

	sections := []string{"# " + escapeDeclMarkdownBrackets(title)}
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
	if qComments := extractComments(qInner); len(qComments) > 0 {
		sections = append(sections, strings.Join(qComments, "\n"))
	}

	type seAnswer struct {
		accepted bool
		score    int
		md       string
		comments []string
	}
	var answers []seAnswer
	ansOpens := findAllOpenTagsLinearDeclHTML(cleanHTML, "div", func(a string) bool {
		id, _ := getAttrValueLinearDeclHTML(a, "id")
		return b51ReSEAnswerIDDeclHTML.MatchString(id)
	}, 12)
	for _, am := range ansOpens {
		aInner, okA := extractBalancedDivAtDeclHTML(cleanHTML, am.index)
		if !okA || aInner == "" {
			continue
		}
		head := aInner
		if len(head) > 2000 {
			head = head[:2000]
		}
		accepted := attrHasTokenLinearDeclHTML(am.attrStr, "class", "accepted-answer") ||
			attrHasTokenLinearDeclHTML(am.attrStr, "class", "js-accepted-answer") ||
			b51ReSEAcceptedIndDeclHTML.MatchString(head)
		scoreRaw, hasScore := getAttrValueLinearDeclHTML(am.attrStr, "data-score")
		if !hasScore {
			vcInner, _ := findElementInnerLinearDeclHTML(aInner, "div", func(a string) bool {
				return attrHasTokenLinearDeclHTML(a, "class", "js-vote-count")
			}, 0)
			scoreRaw = stripTagsInlineLinear(vcInner)
		}
		score, _ := strconv.Atoi(strings.TrimSpace(scoreRaw))
		md := extractPostBody(aInner)
		if md == "" {
			continue
		}
		answers = append(answers, seAnswer{
			accepted: accepted,
			score:    score,
			md:       md,
			comments: extractComments(aInner),
		})
	}

	sort.SliceStable(answers, func(i, j int) bool {
		if answers[i].accepted != answers[j].accepted {
			return answers[i].accepted
		}
		return answers[i].score > answers[j].score
	})
	maxAns := len(answers)
	if maxAns > 8 {
		maxAns = 8
	}
	for i := 0; i < maxAns; i++ {
		a := answers[i]
		var heading string
		if a.accepted {
			heading = fmt.Sprintf("## ✅ Accepted Answer (Score: %d)", a.score)
		} else {
			heading = fmt.Sprintf("## Answer %d (Score: %d)", i+1, a.score)
		}
		sections = append(sections, heading+"\n\n"+a.md)
		if len(a.comments) > 0 {
			sections = append(sections, strings.Join(a.comments, "\n"))
		}
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(sections, "\n\n"),
	}
}

var b51ReSEClosedSuffixDeclHTML = newLazyRegexp(`(?i)\s*\[(?:duplicate|closed)\]\s*$`)

var b51ReSEAnswerIDDeclHTML = newLazyRegexp(`(?i)^answer-\d+$`)

var b51ReSEAcceptedIndDeclHTML = newLazyRegexp(`(?i)\bjs-accepted-answer-indicator\b`)

func b51RunSramDocsExtractorDeclHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	trimmed := strings.TrimLeft(ctx.rawHTML, "\ufeff \t\r\n")
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '[' || strings.IndexByte(trimmed, '<') < 0 || strings.IndexByte(trimmed, '>') < 0 {
		return nil
	}
	bounded := truncateUTF8SafeFullDocGo(ctx.rawHTML, HardMaxHTMLDocChars)
	cleaned := stripDataImageURIsDeclHTML(bounded)
	cleaned = stripDropTagsLinearDeclHTML(cleaned, map[string]bool{
		"script": true, "style": true, "noscript": true, "template": true, "svg": true,
	}, HardMaxHTMLDocChars)
	cleaned = stripTagsByClassLinearDeclHTML(cleaned, map[string]bool{
		"dodo-service-include__error": true,
		"ft-toc":                      true,
		"ft-nav":                      true,
		"ft-feedback":                 true,
		"ft-actions":                  true,
		"ft-toolbar":                  true,
		"ft-breadcrumbs":              true,
	}, HardMaxHTMLDocChars)

	doc := ParseHTMLDoc(cleaned, HardMaxHTMLDocChars)
	title := extractRawTitleBySelectorsDeclHTML(
		cleaned,
		doc,
		[]RawElementSelector{
			{Tag: "h1", Class: "ft-topic-title"},
			{Tag: "h1"},
		},
		[]string{"h1.ft-topic-title", "h1"},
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

	breadcrumbs := extractTechDocBreadcrumbsDeclHTML(cleaned, doc)
	models := extractTechDocModelsDeclHTML(ctx, doc)
	pdfLinks := collectTechDocPDFLinksDeclHTML(doc, ctx.u)

	var bodyHTML string
	rawSramMatch := func(sel string) (string, bool) {
		switch sel {
		case ".ft-topic-content":
			return ExtractFirstRawElementOrBoundedHTML(cleaned, RawElementSelector{Class: "ft-topic-content"})
		case "article.topic":
			return ExtractFirstRawElementOrBoundedHTML(cleaned, RawElementSelector{Tag: "article", Class: "topic"})
		case "main article":
			if mainHTML, ok := ExtractFirstRawElementOrBoundedHTML(cleaned, RawElementSelector{Tag: "main"}); ok {
				if artHTML, ok2 := ExtractFirstRawElementOrBoundedHTML(mainHTML, RawElementSelector{Tag: "article"}); ok2 {
					return artHTML, true
				}
			}
			return "", false
		case "main":
			return ExtractFirstRawElementOrBoundedHTML(cleaned, RawElementSelector{Tag: "main"})
		case `[role="main"]`:
			return ExtractFirstRawElementOrBoundedHTML(cleaned, RawElementSelector{Attr: "role", Val: "main"})
		case "article":
			return ExtractFirstRawElementOrBoundedHTML(cleaned, RawElementSelector{Tag: "article"})
		}
		return "", false
	}
	for _, sel := range []string{".ft-topic-content", "article.topic", "main article", "main", `[role="main"]`, "article"} {
		if rawCand, ok := rawSramMatch(sel); ok && strings.TrimSpace(stripTagsInlineLinear(rawCand)) != "" {
			bodyHTML = rawCand
			break
		}
	}
	bodyHTML = stripDropTagsLinearDeclHTML(bodyHTML, map[string]bool{
		"nav": true, "aside": true, "footer": true,
	}, HardMaxHTMLDocChars)
	bodyMD := ""
	var bodyLinks []string
	if strings.TrimSpace(bodyHTML) != "" {
		md, ls := ctx.htmlToMD(bodyHTML, ctx.baseURL)
		bodyMD = strings.TrimSpace(stripLeadingMarkdownH1Go(md))
		bodyLinks = ls
	}
	if bodyMD == "" && len(pdfLinks) == 0 {
		if manualRes := b51ExtractSramManualDataDeclHTML(bounded, ctx, extractorID, models); manualRes != nil {
			return manualRes
		}
		return nil
	}

	if title == "" {
		title = "SRAM Technical Documentation"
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

func b51ExtractSramManualDataDeclHTML(bounded string, ctx *htmlExtractContextDeclHTML, extractorID string, queryModels []string) *DeclarativePostFetchResult {
	if !strings.Contains(bounded, `id="manual-data"`) && !strings.Contains(bounded, `id='manual-data'`) {
		return nil
	}
	var manualJSON string
	scanScriptBlocksLinearSchemaGo(bounded, HardMaxHTMLDocChars, func(attrStr, inner string) bool {
		idVal, hasID := getAttrValueLinearDeclHTML(attrStr, "id")
		if hasID && strings.TrimSpace(idVal) == "manual-data" {
			manualJSON = strings.TrimSpace(inner)
			return false
		}
		return true
	})
	if manualJSON == "" {
		return nil
	}
	parsed, ok := decodeJSONWithNumbers([]byte(manualJSON))
	if !ok {
		return nil
	}
	obj, okObj := parsed.(map[string]any)
	if !okObj || obj == nil {
		return nil
	}
	title := SanitizeSchemaPlainField(jsonScalarToString(obj["title"]), 240)
	if title == "" {
		title = SanitizeSchemaPlainField(jsonScalarToString(obj["publicationName"]), 240)
	}
	if title == "" {
		return nil
	}
	manualType := SanitizeSchemaPlainField(jsonScalarToString(obj["type"]), 80)
	desc := SanitizeSchemaPlainField(jsonScalarToString(obj["metaDescription"]), 400)

	var models []string
	seenModels := make(map[string]bool)
	for _, m := range queryModels {
		if m != "" && !seenModels[m] {
			seenModels[m] = true
			models = append(models, m)
		}
	}
	if filters, okF := obj["filters"].([]any); okF {
		for _, rf := range filters {
			fm, okFM := rf.(map[string]any)
			if !okFM || strings.ToLower(jsonScalarToString(fm["key"])) != "models" {
				continue
			}
			if opts, okO := fm["options"].([]any); okO {
				for _, ro := range opts {
					om, okOM := ro.(map[string]any)
					if !okOM {
						continue
					}
					val := SanitizeSchemaPlainField(firstNonEmptyWave2a(jsonScalarToString(om["text"]), jsonScalarToString(om["value"])), 64)
					if val != "" && !seenModels[val] && len(models) < 16 {
						seenModels[val] = true
						models = append(models, val)
					}
				}
			}
		}
	}

	var htmlParts []string
	totalHTML := 0
	const maxManualHTML = 28 * 1024
	if mods, okM := obj["modules"].([]any); okM {
		for _, rm := range mods {
			if totalHTML >= maxManualHTML {
				break
			}
			mm, okMM := rm.(map[string]any)
			if !okMM {
				continue
			}
			modTitle := SanitizeSchemaPlainField(jsonScalarToString(mm["title"]), 160)
			var modChunks []string
			if children, okC := mm["children"].([]any); okC {
				for _, rc := range children {
					if totalHTML >= maxManualHTML {
						break
					}
					cm, okCM := rc.(map[string]any)
					if !okCM {
						continue
					}
					childTitle := SanitizeSchemaPlainField(jsonScalarToString(cm["title"]), 160)
					if childTitle != "" && childTitle != modTitle {
						modChunks = append(modChunks, "<h3>"+escapeMarkdownBracketsOnlyGo(childTitle)+"</h3>")
					}
					if contents, okCt := cm["content"].([]any); okCt {
						for _, rct := range contents {
							ctm, okCTM := rct.(map[string]any)
							if !okCTM {
								continue
							}
							frag := strings.TrimSpace(jsonScalarToString(ctm["content"]))
							if frag == "" {
								continue
							}
							modChunks = append(modChunks, frag)
							totalHTML += len(frag)
							if totalHTML >= maxManualHTML {
								break
							}
						}
					}
				}
			}
			if len(modChunks) > 0 {
				if modTitle != "" {
					htmlParts = append(htmlParts, "<h2>"+escapeMarkdownBracketsOnlyGo(modTitle)+"</h2>")
				}
				htmlParts = append(htmlParts, modChunks...)
			}
		}
	}

	bodyMD := ""
	var bodyLinks []string
	if len(htmlParts) > 0 {
		bodyMD, bodyLinks = ctx.htmlToMD(strings.Join(htmlParts, "\n"), ctx.baseURL)
		bodyMD = strings.TrimSpace(bodyMD)
	}
	if bodyMD == "" && desc == "" {
		return nil
	}

	var bullets []string
	if manualType != "" {
		bullets = append(bullets, "- **Manual Type**: "+escapeMarkdownBracketsOnlyGo(manualType))
	}
	if len(models) > 0 {
		bullets = append(bullets, "- **Models**: "+escapeMarkdownBracketsOnlyGo(strings.Join(models, ", ")))
	}
	sections := []string{"# " + escapeMarkdownBracketsOnlyGo(title)}
	if len(bullets) > 0 {
		sections = append(sections, strings.Join(bullets, "\n"))
	}
	if desc != "" && !strings.Contains(bodyMD, desc) {
		sections = append(sections, desc)
	}
	if bodyMD != "" {
		sections = append(sections, bodyMD)
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    stripDataImageURIsDeclHTML(strings.Join(sections, "\n\n")),
		Links:       bodyLinks,
	}
}

func b51RunGiantLivHTMLExtractorDeclHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if b51ReGiantDisallowedPath.MatchString(ctx.path) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, 0)
	title := SanitizeScrapedMeta(strings.TrimSpace(doc.Text("main h1")))
	if title == "" {
		title = SanitizeScrapedMeta(strings.TrimSpace(doc.Text("h1")))
	}
	if title == "" {
		title = SanitizeScrapedMeta(strings.TrimSpace(doc.Text("title")))
	}
	if title == "" {
		return nil
	}

	var specLines []string
	for _, row := range doc.Select("#specifications li.datarow, ul.specifications li.datarow, li.datarow", 200) {
		lbl := strings.TrimSpace(row.Text(".label"))
		val := strings.TrimSpace(row.Text(".value"))
		if lbl != "" && val != "" {
			specLines = append(specLines, fmt.Sprintf("- **%s**: %s", escapeMarkdownBracketsM4(SanitizeScrapedMeta(lbl)), escapeMarkdownBracketsM4(SanitizeScrapedMeta(val))))
		}
	}

	var links []string
	var manualLinks []string
	seenLink := make(map[string]bool)
	isAllowedGiantLink := func(raw string) (string, bool) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			return "", false
		}
		if ctx.u != nil {
			if ref, err := url.Parse(trimmed); err == nil {
				trimmed = ctx.u.ResolveReference(ref).String()
			}
		}
		if !isSafePublicHTTPSFeedURL(trimmed) {
			return "", false
		}
		if b51ReGiantDisallowedPath.MatchString(trimmed) {
			return "", false
		}
		return trimmed, true
	}

	var geometryMD string
	if geomTbl := doc.First("table.geometry"); geomTbl != nil && ctx.htmlToMD != nil {
		geomHTML := replacePairedHTMLElementsLinearFullDocGo(geomTbl.OuterHTML(), []string{"a"}, func(full, _, attrs, _ string) string {
			attrMap := parseTagAttrsFullDocGo(attrs)
			href := strings.TrimSpace(attrMap["href"])
			if href == "" || strings.HasPrefix(href, "#") {
				return full
			}
			if _, okAllowed := isAllowedGiantLink(href); !okAllowed {
				return ""
			}
			return full
		}, maxHTMLScanCharsFullDocGo, 16384)
		gmd, _ := ctx.htmlToMD(geomHTML, ctx.baseURL)
		geometryMD = strings.TrimSpace(gmd)
	}

	for _, a := range doc.Select("a[href]", 200) {
		href := a.AttrOrEmpty("href")
		resolved, okL := isAllowedGiantLink(href)
		if !okL || seenLink[resolved] {
			continue
		}
		seenLink[resolved] = true
		links = append(links, resolved)
		if strings.Contains(strings.ToLower(resolved), ".pdf") {
			label := strings.TrimSpace(a.Text())
			if label == "" {
				label = "Owner Manual (PDF)"
			}
			manualLinks = append(manualLinks, fmt.Sprintf("- [%s](%s)", escapeTableCellM4(label), PercentEncodeUnsafeRecordURLChars(resolved)))
		}
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeMarkdownBracketsM4(title))
	if len(specLines) > 0 {
		blocks = append(blocks, "## Specifications\n\n"+strings.Join(specLines, "\n"))
	}
	if geometryMD != "" {
		blocks = append(blocks, "## Geometry\n\n"+geometryMD)
	}
	if len(manualLinks) > 0 {
		blocks = append(blocks, "## Manuals\n\n"+strings.Join(manualLinks, "\n"))
	}

	if len(specLines) == 0 && geometryMD == "" && len(manualLinks) == 0 {
		if mainEl := doc.First("main"); mainEl != nil && ctx.htmlToMD != nil {
			mainHTML := stripHTMLTagsLinearFullDocGo(mainEl.HTML(), []string{"nav", "footer", "header", "aside"}, "", maxHTMLScanCharsFullDocGo)
			mainHTML = replacePairedHTMLElementsLinearFullDocGo(mainHTML, []string{"a"}, func(full, _, attrs, _ string) string {
				attrMap := parseTagAttrsFullDocGo(attrs)
				href := strings.TrimSpace(attrMap["href"])
				if href == "" || strings.HasPrefix(href, "#") {
					return full
				}
				if _, okAllowed := isAllowedGiantLink(href); !okAllowed {
					return ""
				}
				return full
			}, maxHTMLScanCharsFullDocGo, 16384)
			mainMD, _ := ctx.htmlToMD(mainHTML, ctx.baseURL)
			cleaned := strings.TrimSpace(stripLeadingMarkdownH1Go(mainMD))
			if cleaned != "" {
				blocks = append(blocks, cleaned)
			}
		}
	} else if len(specLines) == 0 && geometryMD == "" {
		// Retain any non-list overview paragraphs inside <main> (excluding nav/footer/header/aside;
		// html_dom.go does not support :not() selectors, so filter via IsDescendantOf).
		var paras []string
		excludedChrome := doc.Select("main nav, main footer, main header, main aside", 100)
		for _, p := range doc.Select("main p", 100) {
			inChrome := false
			for _, ex := range excludedChrome {
				if p.IsDescendantOf(ex) {
					inChrome = true
					break
				}
			}
			if inChrome {
				continue
			}
			if txt := strings.TrimSpace(p.Text()); txt != "" {
				paras = append(paras, escapeMarkdownBlockM4(txt))
				if len(paras) >= 50 {
					break
				}
			}
		}
		if len(paras) > 0 {
			blocks = append(blocks, strings.Join(paras, "\n\n"))
		}
	}

	if len(blocks) <= 1 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID:  extractorID,
		Title:        title,
		Markdown:     strings.Join(blocks, "\n\n"),
		Links:        links,
		ReplaceLinks: true,
	}
}

var b51ReGiantDisallowedPath = newLazyRegexp(`(?i)/(?:shop|cart|comparison|account|apiproxy)(?:/|$|\?)`)

func b51RunStatusPagePackHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	probe := ctx.rawHTML
	if len(probe) > 150_000 {
		probe = probe[:150_000]
	}
	// Never preempt Atlassian Statuspage (#55)
	if strings.Contains(probe, "cdn.statuspage.io") || strings.Contains(probe, "sp-container") || strings.Contains(probe, "Powered by Statuspage") {
		return nil
	}
	if !b51HasStatusPagePackFingerprint(probe) {
		return nil
	}
	// Reject Instatus Next.js error boundary or Status.io JSON-in-HTML errors
	if strings.Contains(probe, `id="__next_error__"`) || strings.Contains(probe, "Application error: a client-side exception") {
		return nil
	}
	if ctx.getCommunityNeg() {
		return nil
	}

	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2bStatusCMSMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}

	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:site_name"]`, "content"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 240)
	if title == "" {
		return nil
	}

	var recs []map[string]any
	var compRows [][]string
	total := 0
	for _, sel := range []string{".component", ".component-row", ".list-group-item", ".status-page__resource"} {
		for _, el := range doc.Select(sel, 40) {
			cname := SanitizeSchemaPlainField(firstNonEmptyWave2a(el.Text(".name"), el.Text(".component-name"), el.Text("strong"), el.Text("span")), 140)
			if cname == "" {
				continue
			}
			total++
			if len(recs) >= wave2bStatusCMSMaxRecords {
				continue
			}
			cstat := SanitizeSchemaPlainField(firstNonEmptyWave2a(el.Text(".status"), el.Text(".component-status"), el.Text("small")), 64)
			rec := map[string]any{"type": "component", "name": cname}
			if cstat != "" {
				rec["status"] = cstat
			}
			recs = append(recs, rec)
			compRows = append(compRows, []string{escapeMarkdownBracketsOnlyGo(cname), firstNonEmptyWave2a(cstat, "-")})
		}
		if len(recs) > 0 {
			break
		}
	}

	banner := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text(".status-banner"),
		doc.Text(".page-status"),
		doc.Text(".alert"),
		doc.Text("h2"),
	), 200)
	if banner == "" && len(recs) == 0 {
		return nil
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{"type": "status_summary", "name": title, "status": banner})
		total = 1
	}

	var mdParts []string
	mdParts = append(mdParts, "# "+escapeMarkdownBracketsOnlyGo(title))
	if banner != "" {
		mdParts = append(mdParts, "- **Status**: "+escapeMarkdownBracketsOnlyGo(banner))
	}
	if len(compRows) > 0 {
		mdParts = append(mdParts, "## Components\n\n"+formatMarkdownTable([]string{"Component", "Status"}, compRows))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(mdParts, "\n\n"),
		Records:     recs,
		Total:       wave2aIntPtr(total),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(total > len(recs)),
	}
}

func b51HasStatusPagePackFingerprint(probe string) bool {
	lower := asciiLowerExtractString(probe)
	for _, fp := range b51StatusPagePackFingerprintsLower {
		if strings.Contains(lower, fp) {
			return true
		}
	}
	return false
}

var b51StatusPagePackFingerprintsLower = []string{
	// Instatus (deno.instatus.com, status.instatus.com): `<div class="skin skin-instatus">` page root and the
	// footer `href="https://instatus.com/?utm_source=status-page&amp;utm_medium=powered-by"`.
	"skin-instatus",
	"instatus.com/?utm_source=status-page",
	// Better Stack (status.betterstack.com, status.raycast.com): status-page asset path on the platform CDN and
	// the `status-page__` BEM namespace.
	"incidents.betterstack.com/assets/status_pages",
	"status-page__",
	// Status.io (status.gitlab.com): `//static.status.io/public/statuspage/...` assets and `statusio_*` element ids.
	"static.status.io/",
	"statusio_",
	// Cachet (demo.cachethq.io and self-hosted installs): footer `Powered by <a href="https://cachethq.io" ...>`.
	`powered by <a href="https://cachethq.io`,
}

func b51Round2IsCivicPlus(rawHTML string) bool {
	if !round2HasFold(rawHTML, "civicplus", "civicengage", "data-cprole", "/agendacenter/viewfile/") {
		return false
	}
	return round2HasFold(rawHTML, "catagendarow", "/documentcenter/view/", "/civicalerts.aspx")
}

func b51Round2RunCivicPlusDocsOrAlerts(doc *HTMLDoc, base *url.URL, site, extractorID string) *DeclarativePostFetchResult {
	pathLower := strings.ToLower(base.Path)
	isDocCenter := strings.HasPrefix(pathLower, "/documentcenter")
	isAlerts := strings.HasPrefix(pathLower, "/civicalerts.aspx")
	if !isDocCenter && !isAlerts {
		return nil
	}
	var links []string
	var recs []map[string]any
	seen := map[string]bool{}
	for _, a := range doc.Select("a[href]", 400) {
		if len(recs) >= round2MaxRecords {
			break
		}
		rawHref := a.AttrOrEmpty("href")
		hrefLower := strings.ToLower(rawHref)
		if isDocCenter && !strings.Contains(hrefLower, "/documentcenter/view/") {
			continue
		}
		if isAlerts && (!strings.Contains(hrefLower, "/civicalerts.aspx") || !strings.Contains(hrefLower, "aid=")) {
			continue
		}
		abs := round2Abs(base, rawHref)
		label := SanitizeSchemaPlainField(a.Text(), 260)
		if abs == "" || label == "" || seen[abs] {
			continue
		}
		seen[abs] = true
		kind := "Document"
		if isAlerts {
			kind = "Alert"
		}
		links = append(links, abs)
		recs = append(recs, map[string]any{
			"title":    label,
			"url":      abs,
			"category": kind,
		})
	}
	if len(recs) == 0 {
		return nil
	}
	title := "Document Center"
	moduleLabel := "CivicPlus CivicEngage DocumentCenter"
	colHeader := "Document"
	if isAlerts {
		title = "CivicAlerts"
		moduleLabel = "CivicPlus CivicEngage CivicAlerts"
		colHeader = "Alert"
	}
	if h1 := SanitizeSchemaPlainField(doc.Text("h1"), 160); h1 != "" {
		title = h1
	} else if site != "" {
		title += " — " + site
	}
	var sb strings.Builder
	sb.WriteString("# " + round2Inline(title) + "\n\n")
	round2Bullet(&sb, "Platform", moduleLabel+" (`"+base.Hostname()+"`)")
	round2Bullet(&sb, "Items", round2Countf("%d", len(recs)))
	sb.WriteString("\n")
	round2TableHeader(&sb, []string{colHeader, "Link"})
	for _, r := range recs {
		t := r["title"].(string)
		u := r["url"].(string)
		round2TableRow(&sb, []string{round2Cell(t), round2Link("View", u)})
	}
	return &DeclarativePostFetchResult{
		ExtractorID:  extractorID,
		Title:        title,
		Markdown:     sb.String(),
		Links:        links,
		ReplaceLinks: true,
		Records:      recs,
		Total:        round2Total(len(recs)),
		Returned:     round2Total(len(recs)),
		Truncated:    wave2dDevBoolPtr(false),
	}
}

func b51Round2RunCivicPlusAgenda(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	if !b51Round2IsCivicPlus(rawHTML) {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, round2MaxHTMLBytes)
	site := ""
	if t := doc.Text("title"); t != "" {
		parts := strings.Split(t, "•")
		if len(parts) >= 2 {
			site = SanitizeSchemaPlainField(parts[1], 120)
		}
	}
	type row struct{ category, date, posted, title, agenda, minutes, packet, html string }
	var rows []row
	categories := doc.Select("div.listing", 200)
	if len(categories) == 0 {
		categories = []*HTMLNode{&doc.HTMLNode}
	}
	for _, cat := range categories {
		catName := SanitizeSchemaPlainField(cat.Text("h2"), 160)
		for _, tr := range cat.Select("tr.catAgendaRow", 500) {
			if len(rows) >= round2MaxRecords*4 {
				break
			}
			r := row{category: catName}
			if strong := tr.First("h3 strong"); strong != nil {
				r.date = SanitizeSchemaPlainField(strings.TrimPrefix(strong.AttrOrEmpty("aria-label"), "Agenda for "), 60)
				if r.date == "" {
					r.date = SanitizeSchemaPlainField(strong.Text(), 60)
				}
			}
			if h3 := SanitizeSchemaPlainField(tr.Text("h3"), 200); h3 != "" {
				if i := strings.Index(h3, "Posted "); i >= 0 {
					r.posted = strings.TrimSpace(h3[i+len("Posted "):])
				}
			}
			if a := tr.First("p a"); a != nil {
				r.title = SanitizeSchemaPlainField(a.Text(), 300)
				href := round2Abs(base, a.AttrOrEmpty("href"))
				if strings.Contains(href, "html=true") {
					r.html = href
				} else {
					r.agenda = href
				}
			}
			if a := tr.First("td.minutes a"); a != nil {
				r.minutes = round2Abs(base, a.AttrOrEmpty("href"))
			}
			for _, a := range tr.Select("td.downloads a", 20) {
				href := round2Abs(base, a.AttrOrEmpty("href"))
				switch strings.ToLower(SanitizeSchemaPlainField(a.Text(), 40)) {
				case "pdf", "agenda":
					r.agenda = href
				case "packet":
					r.packet = href
				case "html":
					r.html = href
				}
			}
			if r.title == "" && r.date == "" {
				continue
			}
			rows = append(rows, r)
		}
	}
	if len(rows) == 0 {
		return b51Round2RunCivicPlusDocsOrAlerts(doc, base, site, extractorID)
	}
	title := "Agenda Center"
	if site != "" {
		title += " — " + site
	}
	var sb strings.Builder
	var links []string
	var recs []map[string]any
	sb.WriteString("# " + round2Inline(title) + "\n\n")
	round2Bullet(&sb, "Platform", "CivicPlus CivicEngage AgendaCenter (`"+base.Hostname()+"`)")
	round2Bullet(&sb, "Meetings", round2Countf("%d", len(rows)))
	cur := "\x00"
	for _, r := range rows {
		if len(recs) >= round2MaxRecords {
			break
		}
		if r.category != cur {
			cur = r.category
			heading := r.category
			if heading == "" {
				heading = "Agendas"
			}
			sb.WriteString("\n## " + round2Inline(heading) + "\n\n")
			round2TableHeader(&sb, []string{"Meeting Date", "Agenda", "Minutes", "Packet", "Posted"})
		}
		agendaHref := r.agenda
		if agendaHref == "" {
			agendaHref = r.html
		}
		minutesCell, packetCell := "-", "-"
		if r.minutes != "" {
			minutesCell = round2Link("Minutes", r.minutes)
			links = append(links, r.minutes)
		}
		if r.packet != "" {
			packetCell = round2Link("Packet", r.packet)
		}
		if agendaHref != "" {
			links = append(links, agendaHref)
		}
		round2TableRow(&sb, []string{round2Cell(r.date), round2Link(r.title, agendaHref), minutesCell, packetCell, round2Cell(r.posted)})
		rec := map[string]any{"category": r.category, "meetingDate": r.date, "title": r.title}
		for k, v := range map[string]string{"agendaUrl": r.agenda, "agendaHtmlUrl": r.html, "minutesUrl": r.minutes, "packetUrl": r.packet, "posted": r.posted} {
			if v != "" {
				rec[k] = v
			}
		}
		recs = append(recs, rec)
	}
	return &DeclarativePostFetchResult{ExtractorID: extractorID, Title: title, Markdown: sb.String(), Links: links,
		ReplaceLinks: true, Records: recs, Total: round2Total(len(rows)), Returned: round2Total(len(recs)),
		Truncated: wave2dDevBoolPtr(len(rows) > len(recs))}
}

func b51Round2IsCourseLeaf(rawHTML string) bool {
	return round2HasFold(rawHTML, `class="courseblock`) &&
		round2HasFold(rawHTML, "courseleaf", "courseblocktitle", "detail-code")
}

func b51Round2RunCourseLeaf(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	if !b51Round2IsCourseLeaf(rawHTML) {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, round2MaxHTMLBytes)
	pageTitle := SanitizeSchemaPlainField(doc.Text("h1"), 200)
	if pageTitle == "" {
		pageTitle = SanitizeSchemaPlainField(strings.SplitN(doc.Text("title"), "<", 2)[0], 200)
	}
	blocks := doc.Select("div.courseblock", 1000)
	var recs []map[string]any
	var sb strings.Builder
	for _, b := range blocks {
		if len(recs) >= round2MaxRecords*2 {
			break
		}
		code := b51Round2CleanTitleSuffix(SanitizeSchemaPlainField(b.Text(".detail-code"), 40))
		title := b51Round2CleanTitleSuffix(SanitizeSchemaPlainField(b.Text(".detail-title"), 240))
		hours := b51Round2CleanTitleSuffix(SanitizeSchemaPlainField(b.Text(".detail-hours"), 60))
		if code == "" {
			// Classic CourseLeaf: <p class="courseblocktitle"><strong>ACCT 2010. Title. 3 Credit Hours.</strong></p>
			full := SanitizeSchemaPlainField(b.Text(".courseblocktitle"), 300)
			parts := strings.Split(full, ".")
			var keep []string
			for _, p := range parts {
				if t := strings.TrimSpace(p); t != "" {
					keep = append(keep, t)
				}
			}
			if len(keep) >= 1 {
				code = keep[0]
			}
			if len(keep) >= 2 {
				title = keep[1]
			}
			if len(keep) >= 3 {
				hours = strings.Join(keep[2:], ". ")
			}
		}
		if code == "" || title == "" {
			continue
		}
		desc := SanitizeSchemaPlainField(b.Text(".courseblockextra"), 2000)
		if desc == "" {
			desc = SanitizeSchemaPlainField(b.Text(".courseblockdesc"), 2000)
		}
		rec := map[string]any{"code": code, "title": title}
		if hours != "" {
			rec["credits"] = hours
		}
		if desc != "" {
			rec["description"] = desc
		}
		var extras []string
		for _, sp := range b.Select("span.text", 30) {
			label := strings.TrimRight(SanitizeSchemaPlainField(sp.Text(".label"), 80), ": ")
			if label == "" {
				continue
			}
			full := SanitizeSchemaPlainField(sp.Text(), 600)
			val := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(full, label), ":"))
			val = strings.TrimSpace(strings.TrimRight(val, "."))
			if val == "" {
				continue
			}
			key := strings.ToLower(label)
			switch {
			case strings.HasPrefix(key, "requisite") || strings.HasPrefix(key, "prereq"):
				rec["requisites"] = val
			case strings.HasPrefix(key, "grading"):
				rec["grading"] = val
			}
			extras = append(extras, label+": "+val)
		}
		if len(extras) > 0 {
			rec["details"] = extras
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil
	}
	if pageTitle == "" {
		pageTitle = "Course Catalog"
	}
	sb.WriteString("# " + round2Inline(pageTitle) + "\n\n")
	round2Bullet(&sb, "Catalog", "CourseLeaf (`"+base.Hostname()+"`)")
	round2Bullet(&sb, "Courses", round2Countf("%d", len(recs)))
	for _, r := range recs {
		sb.WriteString("\n## " + round2Inline(r["code"].(string)+" — "+r["title"].(string)) + "\n\n")
		if v, ok := r["credits"].(string); ok {
			round2Bullet(&sb, "Credits", round2Inline(v))
		}
		if v, ok := r["requisites"].(string); ok {
			round2Bullet(&sb, "Requisites", round2Inline(v))
		}
		if v, ok := r["grading"].(string); ok {
			round2Bullet(&sb, "Grading", round2Inline(v))
		}
		if v, ok := r["description"].(string); ok {
			sb.WriteString("\n" + round2Inline(v) + "\n")
		}
	}
	return &DeclarativePostFetchResult{ExtractorID: extractorID, Title: pageTitle, Markdown: sb.String(), Records: recs,
		Total: round2Total(len(blocks)), Returned: round2Total(len(recs)), Truncated: wave2dDevBoolPtr(len(blocks) > len(recs))}
}

func b51Round2CleanTitleSuffix(s string) string {
	return strings.TrimSpace(strings.TrimRight(strings.TrimSpace(s), "."))
}

func b51RunWave2bCyclingHTMLMode(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || ctx.rawHTML == "" {
		return nil
	}
	switch mode {
	case "bike_index_html":
		return b51RunBikeIndexHTML(ctx, extractorID)
	case "specialized_html":
		return b51RunSpecializedHTML(ctx, extractorID)
	case "outdoor_retail_specs_html":
		return b51RunOutdoorRetailSpecsHTML(ctx, extractorID)
	case "trailforks_mtb_html":
		return b51RunTrailforksMTBHTML(ctx, extractorID)
	case "ebike_state_laws_html":
		return b51RunEbikeStateLawsHTML(ctx, extractorID)
	case "cpsc_ebike_battery_html":
		return b51RunCpscEbikeBatteryHTML(ctx, extractorID)
	default:
		return nil
	}
}

func b51RunBikeIndexHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &b51Wave2bCyclingNegShellOpts) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, b51Wave2bCyclingMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 256)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 256)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &b51Wave2bCyclingNegShellOpts.Title) {
		return nil
	}

	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:description"), 1000)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 1000)
	}

	specs := doc.DLMap("dl")
	rec := map[string]any{
		"source": "bike-index",
		"title":  title,
		"url":    ctx.baseURL,
	}
	var bullets []string
	if len(ctx.parts) >= 2 && strings.EqualFold(ctx.parts[0], "bikes") {
		rec["id"] = ctx.parts[1]
		bullets = append(bullets, "- **Bike Index ID**: `"+ctx.parts[1]+"`")
	}
	keys := make([]string, 0, len(specs))
	for k := range specs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := SanitizeSchemaPlainField(specs[k], 256)
		if v == "" {
			continue
		}
		bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+v)
		switch {
		case strings.Contains(k, "serial"):
			rec["serial"] = v
		case strings.Contains(k, "manufacturer") || strings.Contains(k, "make"):
			rec["manufacturer"] = v
		case strings.Contains(k, "model"):
			rec["frameModel"] = v
		case strings.Contains(k, "year"):
			rec["year"] = v
		case strings.Contains(k, "location"):
			rec["stolenLocation"] = v
		}
	}
	if len(bullets) == 0 && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{ctx.baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2aIntPtr(1),
		Returned:    wave2aIntPtr(1),
		Truncated:   wave2aBoolPtr(false),
	}
}

func b51RunSpecializedHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &b51Wave2bCyclingNegShellOpts) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, b51Wave2bCyclingMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 256)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 256)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &b51Wave2bCyclingNegShellOpts.Title) {
		return nil
	}

	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:description"), 1200)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 1200)
	}

	var sku, price, currency, availability string
	// Optional Product JSON-LD fallback if present
	for _, ld := range extractJSONLDObjectsDeclHTML(ctx.rawHTML, 32) {
		if !jsonLDHasType(ld, "Product") && !jsonLDHasType(ld, "ProductGroup") {
			continue
		}
		if s := wave2aPlain(ld["sku"], 64); s != "" {
			sku = s
		}
		if mpn := wave2aPlain(ld["mpn"], 64); sku == "" && mpn != "" {
			sku = mpn
		}
		extractOffer := func(o map[string]any) {
			if price == "" {
				p, c := parseStrictCyclingPrice(jsonScalarToString(o["price"]))
				if p != "" {
					price = p
					if nc := normalizeCurrencyWave2b(o["priceCurrency"]); nc != "" {
						currency = nc
					} else {
						currency = c
					}
				}
			}
			if availability == "" {
				availability = normalizeAvailabilityDeclHTML(jsonScalarToString(o["availability"]))
			}
		}
		switch off := ld["offers"].(type) {
		case map[string]any:
			extractOffer(off)
		case []any:
			for _, elem := range off {
				if m, ok := elem.(map[string]any); ok {
					extractOffer(m)
					if price != "" {
						break
					}
				}
			}
		}
	}

	// Specialized live PDP selectors (`[data-testid="pdp-pricing"]`, `[data-testid="in-stock-attribute"]`)
	if price == "" {
		if priceText := doc.Text(`[data-testid="pdp-pricing"]`); priceText != "" {
			p, c := parseStrictCyclingPrice(priceText)
			if p != "" {
				price = p
				currency = c
			}
		}
	}
	if currency == "" && price != "" {
		if metaCurr := normalizeCurrencyWave2b(extractMetaContentDeclHTML(ctx.rawHTML, "product:price:currency")); metaCurr != "" {
			currency = metaCurr
		} else if ogCurr := normalizeCurrencyWave2b(extractMetaContentDeclHTML(ctx.rawHTML, "og:price:currency")); ogCurr != "" {
			currency = ogCurr
		} else {
			currency = "USD"
		}
	}
	if availability == "" {
		for _, availNode := range doc.Select(`[data-testid="in-stock-attribute"]`, 20) {
			if norm := normalizeAvailabilityDeclHTML(availNode.Text()); norm != "" {
				availability = norm
				break
			}
		}
	}
	if sku == "" && len(ctx.parts) >= 2 {
		for i := 0; i+1 < len(ctx.parts); i++ {
			if ctx.parts[i] == "p" && ctx.parts[i+1] != "" {
				sku = SanitizeSchemaPlainField(ctx.parts[i+1], 64)
				break
			}
		}
	}

	// Technical Specifications (`[data-testid="tech-specs-accordion-children"]` / `#technical-specifications`)
	var specRows [][]string
	var specRecs []map[string]any
	specContainer := doc.First(`[data-testid="tech-specs-accordion-children"]`)
	if specContainer == nil {
		specContainer = doc.First("#technical-specifications")
	}
	if specContainer != nil {
		// Specialized renders <h4> category headings and component divs containing sibling <p> key/value pairs,
		// with <p>Key: Value</p>, <dl>, and <table> as fallbacks.
		nodes := specContainer.Select("h4, p", 240)
		currentCategory := ""
		seenSpecs := make(map[string]bool)
		addSpec := func(k, v, cat string) {
			k = SanitizeSchemaPlainField(strings.TrimSuffix(strings.TrimSpace(k), ":"), 100)
			v = SanitizeSchemaPlainField(strings.TrimSpace(v), 400)
			if k == "" || v == "" {
				return
			}
			dedupKey := strings.ToLower(k) + "\x00" + strings.ToLower(v)
			if seenSpecs[dedupKey] {
				return
			}
			seenSpecs[dedupKey] = true
			if len(specRows) < 40 {
				specRows = append(specRows, []string{k, v})
			}
			if len(specRecs) < 40 {
				rec := map[string]any{"type": "spec", "name": k, "value": v}
				if cat != "" {
					rec["category"] = cat
				}
				specRecs = append(specRecs, rec)
			}
		}
		for i := 0; i < len(nodes); i++ {
			nd := nodes[i]
			if nd.Tag() == "h4" {
				currentCategory = SanitizeSchemaPlainField(nd.Text(), 80)
				continue
			}
			txt := SanitizeSchemaPlainField(nd.Text(), 500)
			if txt == "" {
				continue
			}
			if i+1 < len(nodes) && nodes[i+1].Tag() == "p" && nd.node != nil && nodes[i+1].node != nil && nd.node.parent != nil && nd.node.parent == nodes[i+1].node.parent {
				nextTxt := SanitizeSchemaPlainField(nodes[i+1].Text(), 500)
				pCount := 0
				for _, ch := range nd.node.parent.children {
					if ch.kind == nodeElementDOM && ch.name == "p" {
						pCount++
					}
				}
				kvCur := b51ReWave2bCyclingSpecKVColon.MatchString(txt)
				kvNext := b51ReWave2bCyclingSpecKVColon.MatchString(nextTxt)
				if nextTxt != "" && ((pCount == 2 && nd.node.parent != specContainer.node && (!kvCur || !kvNext)) || (!kvCur && !kvNext && len(txt) <= 80)) {
					addSpec(txt, nextTxt, currentCategory)
					i++
					continue
				}
			}
			if m := b51ReWave2bCyclingSpecKVColon.FindStringSubmatch(txt); len(m) >= 3 {
				addSpec(m[1], m[2], currentCategory)
			}
		}
		if len(specRows) == 0 {
			dl := specContainer.DLMap()
			keys := make([]string, 0, len(dl))
			for k := range dl {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				v := SanitizeSchemaPlainField(dl[k], 400)
				if v == "" {
					continue
				}
				specRows = append(specRows, []string{k, v})
				if len(specRecs) < wave2bCyclingMaxRecords-1 {
					specRecs = append(specRecs, map[string]any{"type": "spec", "name": k, "value": v})
				}
			}
		}
		if len(specRows) == 0 {
			for _, tr := range specContainer.TableRows() {
				if len(tr) >= 2 && tr[0] != "" && tr[1] != "" {
					k := SanitizeSchemaPlainField(tr[0], 100)
					v := SanitizeSchemaPlainField(tr[1], 400)
					specRows = append(specRows, []string{k, v})
					if len(specRecs) < wave2bCyclingMaxRecords-1 {
						specRecs = append(specRecs, map[string]any{"type": "spec", "name": k, "value": v})
					}
				}
			}
		}
	}

	// Geometry Table (`#geometry table` or `.geometry-table table`)
	var geoHeaders []string
	var geoRows [][]string
	geoTable := doc.First("#geometry table")
	if geoTable == nil {
		geoTable = doc.First(".geometry-table table")
	}
	if geoTable == nil {
		geoTable = doc.First(".geometry table")
	}
	if geoTable != nil {
		rawRows := geoTable.TableRows()
		if len(rawRows) >= 2 && len(rawRows[0]) >= 2 {
			geoHeaders = rawRows[0]
			for _, r := range rawRows[1:] {
				if len(r) == len(geoHeaders) {
					geoRows = append(geoRows, r)
				}
			}
		}
	}
	if len(specRows) == 0 {
		for _, sel := range []string{"table.tech-specs", "#specs table", ".product-specs table"} {
			if tbl := doc.First(sel); tbl != nil {
				for _, tr := range tbl.TableRows() {
					if len(tr) >= 2 && tr[0] != "" && tr[1] != "" {
						k := SanitizeSchemaPlainField(tr[0], 100)
						v := SanitizeSchemaPlainField(tr[1], 400)
						specRows = append(specRows, []string{k, v})
						if len(specRecs) < wave2bCyclingMaxRecords-2 {
							specRecs = append(specRecs, map[string]any{"type": "spec", "name": k, "value": v})
						}
					}
				}
				if len(specRows) > 0 {
					break
				}
			}
		}
	}

	// Manuals / Downloads (`#manual-downloads a[href]`)
	var manualLinks []string
	var manualBullets []string
	seenManuals := make(map[string]bool)
	if manuals := doc.First("#manual-downloads"); manuals != nil {
		for _, a := range manuals.Select("a", 20) {
			href := SanitizeSchemaHTTPSURL(a.AttrOrEmpty("href"), ctx.baseURL)
			if href == "" || seenManuals[href] {
				continue
			}
			seenManuals[href] = true
			label := SanitizeSchemaPlainField(a.Text(), 120)
			if label == "" {
				label = "Manual PDF"
			}
			manualLinks = append(manualLinks, href)
			manualBullets = append(manualBullets, "- ["+escapeDeclMarkdownBrackets(label)+"]("+href+")")
		}
	}

	if price == "" && len(specRows) == 0 && len(geoRows) == 0 && desc == "" {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Brand**: Specialized")
	if sku != "" {
		bullets = append(bullets, "- **SKU**: `"+sku+"`")
	}
	if price != "" {
		bullets = append(bullets, "- **Price**: "+price+" "+currency)
	}
	if availability != "" {
		bullets = append(bullets, "- **Availability**: "+availability)
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(specRows) > 0 {
		blocks = append(blocks, "## Technical Specifications\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, specRows))
	}
	if len(geoRows) > 0 {
		blocks = append(blocks, "## Geometry\n\n"+formatDeclarativeGFMTable(geoHeaders, geoRows))
	}
	if len(manualBullets) > 0 {
		blocks = append(blocks, "## Manuals & Downloads\n\n"+strings.Join(manualBullets, "\n"))
	}

	prodRec := map[string]any{
		"type":  "product",
		"brand": "Specialized",
		"title": title,
		"url":   ctx.baseURL,
	}
	if sku != "" {
		prodRec["sku"] = sku
	}
	if price != "" {
		prodRec["price"] = price
		prodRec["currency"] = currency
	}
	if availability != "" {
		prodRec["availability"] = availability
	}

	recs := append([]map[string]any{prodRec}, specRecs...)
	totalRecs := len(recs)
	if len(recs) > wave2bCyclingMaxRecords {
		recs = recs[:wave2bCyclingMaxRecords]
	}

	links := append([]string{ctx.baseURL}, manualLinks...)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2aIntPtr(totalRecs),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(totalRecs > len(recs)),
	}
}

func b51RunOutdoorRetailSpecsHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &b51Wave2bCyclingNegShellOpts) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, b51Wave2bCyclingMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 256)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 256)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &b51Wave2bCyclingNegShellOpts.Title) {
		return nil
	}

	var brand, sku, gtin, price, currency, availability, desc string
	for _, ld := range extractJSONLDObjectsDeclHTML(ctx.rawHTML, 32) {
		if !jsonLDHasType(ld, "Product") && !jsonLDHasType(ld, "ProductGroup") {
			continue
		}
		if n := wave2aPlain(ld["name"], 256); n != "" {
			title = n
		}
		if d := wave2aPlain(ld["description"], 1200); d != "" {
			desc = d
		}
		if s := wave2aPlain(ld["sku"], 64); s != "" {
			sku = s
		} else if mpn := wave2aPlain(ld["mpn"], 64); sku == "" && mpn != "" {
			sku = mpn
		}
		for _, gKey := range []string{"gtin13", "gtin12", "gtin14", "gtin8", "gtin"} {
			if rawG := jsonScalarToString(ld[gKey]); rawG != "" {
				if strictG := NormalizeStrictGTIN(rawG); strictG != "" {
					gtin = strictG
					break
				}
			}
		}
		switch b := ld["brand"].(type) {
		case string:
			brand = SanitizeSchemaPlainField(b, 128)
		case map[string]any:
			brand = wave2aPlain(b["name"], 128)
		}
		parseOffer := func(o map[string]any) {
			if price == "" {
				p, c := parseStrictCyclingPrice(jsonScalarToString(o["price"]))
				if p != "" {
					price = p
					if nc := normalizeCurrencyWave2b(o["priceCurrency"]); nc != "" {
						currency = nc
					} else {
						currency = c
					}
				}
			}
			if availability == "" {
				availability = normalizeAvailabilityDeclHTML(jsonScalarToString(o["availability"]))
			}
		}
		switch off := ld["offers"].(type) {
		case map[string]any:
			parseOffer(off)
		case []any:
			for _, elem := range off {
				if m, ok := elem.(map[string]any); ok {
					parseOffer(m)
					if price != "" {
						break
					}
				}
			}
		}
	}

	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:description"), 1200)
	}
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 1200)
	}
	if brand == "" {
		brand = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:site_name"), 128)
	}
	if brand == "" {
		switch {
		case strings.Contains(ctx.host, "rei.com"):
			brand = "REI Co-op"
		case strings.Contains(ctx.host, "backcountry.com"):
			brand = "Backcountry"
		case strings.Contains(ctx.host, "competitivecyclist.com"):
			brand = "Competitive Cyclist"
		}
	}

	var specRows [][]string
	var specRecs []map[string]any
	for _, sel := range []string{"table.tech-specs", "#specs table", ".product-specs table", "table"} {
		tbl := doc.First(sel)
		if tbl == nil {
			continue
		}
		for _, r := range tbl.TableRows() {
			if len(r) >= 2 && r[0] != "" && r[1] != "" {
				k := SanitizeSchemaPlainField(r[0], 100)
				v := SanitizeSchemaPlainField(r[1], 400)
				specRows = append(specRows, []string{k, v})
				if len(specRecs) < wave2bCyclingMaxRecords-1 {
					specRecs = append(specRecs, map[string]any{"type": "spec", "name": k, "value": v})
				}
			}
		}
		if len(specRows) > 0 {
			break
		}
	}
	if len(specRows) == 0 {
		dl := doc.DLMap("dl")
		keys := make([]string, 0, len(dl))
		for k := range dl {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := SanitizeSchemaPlainField(dl[k], 400)
			if v == "" {
				continue
			}
			specRows = append(specRows, []string{k, v})
			if len(specRecs) < wave2bCyclingMaxRecords-1 {
				specRecs = append(specRecs, map[string]any{"type": "spec", "name": k, "value": v})
			}
		}
	}

	if price == "" && sku == "" && gtin == "" && len(specRows) == 0 {
		return nil
	}

	var bullets []string
	if brand != "" {
		bullets = append(bullets, "- **Brand**: "+brand)
	}
	if sku != "" {
		bullets = append(bullets, "- **SKU**: `"+sku+"`")
	}
	if gtin != "" {
		bullets = append(bullets, "- **GTIN**: `"+gtin+"`")
	}
	if price != "" {
		if currency == "" {
			currency = "USD"
		}
		bullets = append(bullets, "- **Price**: "+price+" "+currency)
	}
	if availability != "" {
		bullets = append(bullets, "- **Availability**: "+availability)
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(specRows) > 0 {
		blocks = append(blocks, "## Technical Specifications\n\n"+formatDeclarativeGFMTable([]string{"Attribute", "Value"}, specRows))
	}

	prodRec := map[string]any{
		"type":  "product",
		"title": title,
		"url":   ctx.baseURL,
	}
	if brand != "" {
		prodRec["brand"] = brand
	}
	if sku != "" {
		prodRec["sku"] = sku
	}
	if gtin != "" {
		prodRec["gtin"] = gtin
	}
	if price != "" {
		prodRec["price"] = price
		prodRec["currency"] = currency
	}
	if availability != "" {
		prodRec["availability"] = availability
	}

	recs := append([]map[string]any{prodRec}, specRecs...)
	totalRecs := len(recs)
	if len(recs) > wave2bCyclingMaxRecords {
		recs = recs[:wave2bCyclingMaxRecords]
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{ctx.baseURL},
		Records:     recs,
		Total:       wave2aIntPtr(totalRecs),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(totalRecs > len(recs)),
	}
}

func b51RunTrailforksMTBHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &b51Wave2bCyclingNegShellOpts) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, b51Wave2bCyclingMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1#trail-title"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("h1"), 256)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 256)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &b51Wave2bCyclingNegShellOpts.Title) {
		return nil
	}

	statsText := SanitizeSchemaPlainField(doc.Text("#trail-stats-bar"), 600)
	if statsText == "" {
		statsText = SanitizeSchemaPlainField(doc.Text(".trail-stats"), 600)
	}
	bodyText := SanitizeSchemaPlainField(doc.Text("#trail-text"), 3000)
	if bodyText == "" {
		bodyText = SanitizeSchemaPlainField(doc.Text(".trail-description"), 3000)
	}
	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:description"), 1000)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 1000)
	}
	if bodyText == "" {
		bodyText = desc
	}

	var lat, lng float64
	var hasGeo bool
	var breadcrumbs []string
	for _, ld := range extractJSONLDObjectsDeclHTML(ctx.rawHTML, 32) {
		if jsonLDHasType(ld, "BreadcrumbList") {
			if elems, ok := ld["itemListElement"].([]any); ok {
				for _, el := range elems {
					if m, okM := el.(map[string]any); okM {
						name := wave2aPlain(m["name"], 96)
						if name == "" {
							if it, okIt := m["item"].(map[string]any); okIt {
								name = wave2aPlain(it["name"], 96)
							}
						}
						if name != "" {
							breadcrumbs = append(breadcrumbs, name)
						}
					}
				}
			}
		}
		if geo, okG := ld["geo"].(map[string]any); okG && !hasGeo {
			lat, lng, hasGeo = parseValidLatLngWave2b(geo["latitude"], geo["longitude"])
		}
	}

	if statsText == "" && bodyText == "" && !hasGeo && len(breadcrumbs) == 0 {
		return nil
	}

	rec := map[string]any{
		"source": "trailforks-mtb-project",
		"title":  title,
		"url":    ctx.baseURL,
	}
	if statsText != "" {
		rec["stats"] = statsText
	}
	if len(breadcrumbs) > 0 {
		rec["region"] = strings.Join(breadcrumbs, " > ")
	}
	if hasGeo {
		rec["latitude"] = lat
		rec["longitude"] = lng
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	var bullets []string
	if len(breadcrumbs) > 0 {
		bullets = append(bullets, "- **Region**: "+strings.Join(breadcrumbs, " > "))
	}
	if statsText != "" {
		bullets = append(bullets, "- **Trail Stats**: "+statsText)
	}
	if hasGeo {
		bullets = append(bullets, fmt.Sprintf("- **Coordinates**: %.6f, %.6f", lat, lng))
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if bodyText != "" {
		blocks = append(blocks, bodyText)
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{ctx.baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2aIntPtr(1),
		Returned:    wave2aIntPtr(1),
		Truncated:   wave2aBoolPtr(false),
	}
}

func b51RunEbikeStateLawsHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &b51Wave2bCyclingNegShellOpts) {
		return nil
	}

	// BikeLeague critical negative check: HTTP 200 OK with empty <div id="lab-state-content"></div> on invalid state slugs!
	if strings.Contains(ctx.host, "bikeleague.org") {
		doc := ParseHTMLDoc(ctx.rawHTML, b51Wave2bCyclingMaxHTMLBytes)
		lab := doc.First("#lab-state-content")
		if lab != nil && strings.TrimSpace(lab.Text()) == "" {
			return nil
		}
		if lab != nil {
			title := SanitizeSchemaPlainField(lab.Text("h3"), 256)
			if title == "" {
				title = SanitizeSchemaPlainField(doc.Text("h1"), 256)
			}
			if title == "" || waveCommonRxNotFoundTitle.MatchString(title) {
				return nil
			}
			var bullets []string
			var recs []map[string]any
			for _, p := range lab.Select("p", 60) {
				txt := SanitizeSchemaPlainField(p.Text(), 1200)
				if txt == "" {
					continue
				}
				label := SanitizeSchemaPlainField(p.Text("strong"), 96)
				bullets = append(bullets, "- "+txt)
				if len(recs) < wave2bCyclingMaxRecords {
					rec := map[string]any{
						"source": "bikeleague",
						"state":  title,
						"text":   txt,
						"url":    ctx.baseURL,
					}
					if label != "" {
						rec["category"] = strings.TrimSuffix(label, ":")
					}
					recs = append(recs, rec)
				}
			}
			if len(recs) == 0 {
				return nil
			}
			blocks := []string{
				"# " + escapeDeclMarkdownBrackets(title),
				strings.Join(bullets, "\n"),
			}
			return &DeclarativePostFetchResult{
				ExtractorID: extractorID,
				Title:       title,
				Markdown:    strings.Join(blocks, "\n\n"),
				Links:       []string{ctx.baseURL},
				Records:     recs,
				Total:       wave2aIntPtr(len(recs)),
				Returned:    wave2aIntPtr(len(recs)),
				Truncated:   wave2aBoolPtr(false),
			}
		}
	}

	// PeopleForBikes __NEXT_DATA__ (Prismic CMS) on /electric-bikes/state-laws or detail /policy pages
	nextScripts := extractLinearScriptByPredDeclHTML(ctx.rawHTML, func(attrStr string) bool {
		return strings.Contains(strings.ToLower(attrStr), `id="__next_data__"`) ||
			strings.Contains(strings.ToLower(attrStr), `id='__next_data__'`)
	}, b51Wave2bCyclingMaxHTMLBytes)
	for _, rawNext := range nextScripts {
		var nextObj map[string]any
		if err := json.Unmarshal([]byte(rawNext), &nextObj); err != nil {
			continue
		}
		props, _ := nextObj["props"].(map[string]any)
		pageProps, _ := props["pageProps"].(map[string]any)
		if pages, ok := pageProps["page"].([]any); ok && len(pages) > 0 {
			totalCount := len(pages)
			var recs []map[string]any
			var rows [][]string
			var links []string
			seen := make(map[string]bool)
			for _, p := range pages {
				if len(recs) >= wave2bCyclingMaxRecords {
					break
				}
				pMap, _ := p.(map[string]any)
				node, _ := pMap["node"].(map[string]any)
				if node == nil {
					node = pMap
				}
				var stateName string
				if locArr, okLoc := node["location"].([]any); okLoc && len(locArr) > 0 {
					if l0, okL0 := locArr[0].(map[string]any); okL0 {
						stateName = wave2aPlain(l0["text"], 128)
					}
				}
				meta, _ := node["_meta"].(map[string]any)
				uid := wave2aPlain(meta["uid"], 128)
				pubDate := normalizeDateWave2b(jsonScalarToString(meta["lastPublicationDate"]))
				var lawURL string
				if eb, okEb := node["ebike_laws"].(map[string]any); okEb {
					lawURL = SanitizeSchemaHTTPSURL(eb["url"], ctx.baseURL)
				}
				if stateName == "" {
					stateName = uid
				}
				if stateName == "" {
					continue
				}
				rec := map[string]any{
					"source": "peopleforbikes",
					"state":  stateName,
				}
				if uid != "" {
					rec["uid"] = uid
				}
				if pubDate != "" {
					rec["publishedDate"] = pubDate
				}
				if lawURL != "" {
					rec["lawPdfUrl"] = lawURL
					if !seen[lawURL] {
						seen[lawURL] = true
						links = append(links, lawURL)
					}
				}
				recs = append(recs, rec)
				rows = append(rows, []string{stateName, uid, pubDate, lawURL})
			}
			if len(recs) > 0 {
				title := "PeopleForBikes Electric Bicycle State Laws"
				blocks := []string{
					"# " + title,
					fmt.Sprintf("- **Total Jurisdictions**: %d\n- **Returned**: %d", totalCount, len(recs)),
					"## State E-Bike Laws\n\n" + formatDeclarativeGFMTable([]string{"Jurisdiction", "UID", "Published", "Summary PDF"}, rows),
				}
				truncated := totalCount > len(recs)
				out := &DeclarativePostFetchResult{
					ExtractorID: extractorID,
					Title:       title,
					Markdown:    strings.Join(blocks, "\n\n"),
					Links:       links,
					Records:     recs,
					Total:       wave2aIntPtr(totalCount),
					Returned:    wave2aIntPtr(len(recs)),
					Truncated:   wave2aBoolPtr(truncated),
				}
				if truncated {
					out.NextCursor = strconv.Itoa(len(recs))
				}
				return out
			}
		}
	}

	// Generic HTML state law / policy fallback for PeopleForBikes & BikeLeague subpages
	doc := ParseHTMLDoc(ctx.rawHTML, b51Wave2bCyclingMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 256)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &b51Wave2bCyclingNegShellOpts.Title) {
		return nil
	}
	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 1000)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:description"), 1000)
	}
	author := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "author"), 128)
	pubTime := normalizeDateWave2b(extractMetaContentDeclHTML(ctx.rawHTML, "article:modified_time"))
	if pubTime == "" {
		pubTime = normalizeDateWave2b(extractMetaContentDeclHTML(ctx.rawHTML, "article:published_time"))
	}

	var sections []string
	var lawPNodes []*HTMLNode
	if mainEl := doc.First("main"); mainEl != nil {
		lawPNodes = mainEl.Select("p", 30)
	} else if artEl := doc.First("article"); artEl != nil {
		lawPNodes = artEl.Select("p", 30)
	} else {
		lawPNodes = doc.Select("p", 30)
	}
	for _, p := range lawPNodes {
		txt := SanitizeSchemaPlainField(p.Text(), 1000)
		if len(txt) >= 24 {
			sections = append(sections, txt)
		}
	}
	if len(sections) == 0 && desc == "" {
		return nil
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(sections) > 0 {
		blocks = append(blocks, strings.Join(sections, "\n\n"))
	}
	rec := map[string]any{
		"source": "ebike-state-laws",
		"title":  title,
		"url":    ctx.baseURL,
	}
	if pubTime != "" {
		rec["publishedTime"] = pubTime
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		Author:        author,
		PublishedTime: pubTime,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         []string{ctx.baseURL},
		Records:       []map[string]any{rec},
		Total:         wave2aIntPtr(1),
		Returned:      wave2aIntPtr(1),
		Truncated:     wave2aBoolPtr(false),
	}
}

func b51RunCpscEbikeBatteryHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &b51Wave2bCyclingNegShellOpts) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, b51Wave2bCyclingMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 256)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 256)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &b51Wave2bCyclingNegShellOpts.Title) {
		return nil
	}

	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:description"), 1000)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 1000)
	}
	author := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "author"), 128)
	pubTime := normalizeDateWave2b(extractMetaContentDeclHTML(ctx.rawHTML, "article:modified_time"))
	if pubTime == "" {
		pubTime = normalizeDateWave2b(extractMetaContentDeclHTML(ctx.rawHTML, "article:published_time"))
	}

	for _, ld := range extractJSONLDObjectsDeclHTML(ctx.rawHTML, 32) {
		if pubTime == "" {
			if dm := normalizeDateWave2b(jsonScalarToString(ld["dateModified"])); dm != "" {
				pubTime = dm
			} else if dp := normalizeDateWave2b(jsonScalarToString(ld["datePublished"])); dp != "" {
				pubTime = dp
			}
		}
		if desc == "" {
			desc = wave2aPlain(ld["description"], 1000)
		}
		if author == "" {
			switch a := ld["author"].(type) {
			case string:
				author = SanitizeSchemaPlainField(a, 128)
			case map[string]any:
				author = wave2aPlain(a["name"], 128)
			}
		}
	}

	var paragraphs []string
	seenP := make(map[string]bool)
	var cpscPNodes []*HTMLNode
	if mainEl := doc.First("main"); mainEl != nil {
		cpscPNodes = mainEl.Select("p", 40)
	} else if artEl := doc.First("article"); artEl != nil {
		cpscPNodes = artEl.Select("p", 40)
	} else {
		cpscPNodes = doc.Select("p", 40)
	}
	for _, p := range cpscPNodes {
		txt := SanitizeSchemaPlainField(p.Text(), 1000)
		if len(txt) < 24 || seenP[txt] {
			continue
		}
		seenP[txt] = true
		paragraphs = append(paragraphs, txt)
		if len(paragraphs) >= 12 {
			break
		}
	}
	if len(paragraphs) == 0 && desc == "" {
		return nil
	}

	combinedText := title + " " + desc + " " + strings.Join(paragraphs, " ")
	lowerCombo := strings.ToLower(combinedText + " " + ctx.path)
	hasStd := strings.Contains(lowerCombo, "ul 2849") ||
		strings.Contains(lowerCombo, "ul2849") ||
		strings.Contains(lowerCombo, "ul 2271") ||
		strings.Contains(lowerCombo, "ul2271") ||
		strings.Contains(lowerCombo, "en 15194")
	hasEbikeTopic := strings.Contains(lowerCombo, "e-bike") ||
		strings.Contains(lowerCombo, "ebike") ||
		strings.Contains(lowerCombo, "electric bike") ||
		strings.Contains(lowerCombo, "electric bicycle") ||
		strings.Contains(lowerCombo, "micromobility") ||
		strings.Contains(lowerCombo, "battery")
	if !hasStd || !hasEbikeTopic {
		return nil
	}
	stdMatches := b51ReWave2bCyclingULStd.FindAllString(combinedText, 12)
	var standards []string
	seenStd := make(map[string]bool)
	for _, s := range stdMatches {
		norm := strings.ToUpper(strings.Join(strings.Fields(s), " "))
		if norm != "" && !seenStd[norm] {
			seenStd[norm] = true
			standards = append(standards, norm)
		}
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if len(standards) > 0 {
		bullets = append(bullets, "- **Standards**: "+strings.Join(standards, ", "))
	}
	if pubTime != "" {
		bullets = append(bullets, "- **Updated**: "+pubTime)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(paragraphs) > 0 {
		blocks = append(blocks, strings.Join(paragraphs, "\n\n"))
	}

	rec := map[string]any{
		"source": "ul-ebike-battery",
		"title":  title,
		"url":    ctx.baseURL,
	}
	if len(standards) > 0 {
		rec["standards"] = standards
	}
	if pubTime != "" {
		rec["updatedDate"] = pubTime
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		Author:        author,
		PublishedTime: pubTime,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         []string{ctx.baseURL},
		Records:       []map[string]any{rec},
		Total:         wave2aIntPtr(1),
		Returned:      wave2aIntPtr(1),
		Truncated:     wave2aBoolPtr(false),
	}
}

const b51Wave2bCyclingMaxHTMLBytes = 512 * 1024

var b51Wave2bCyclingNegShellOpts = waveNegativeShellOpts{
	SPAShellMaxBytes: 4096,
}

var b51ReWave2bCyclingULStd = newLazyRegexp(`(?i)\b((?:ANSI/CAN/)?UL\s*(?:2849|2271|2272|2580)|16\s*CFR\s*(?:Part\s*)?120[0-9]|ASTM\s*[A-Z]\d+(?:-\d+)?)\b`)

var b51ReWave2bCyclingSpecKVColon = newLazyRegexp(`^([A-Za-z0-9][A-Za-z0-9\s/&().-]{1,64}):\s+(.+)$`)

func b51RunWave2aHTMLMode(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || ctx.rawHTML == "" {
		return nil
	}
	slice := ctx.rawHTML
	if len(slice) > 150_000 {
		slice = slice[:150_000]
	}

	switch mode {
	case "arc_xp_html":
		if idx := strings.Index(ctx.rawHTML, "Fusion.globalContent"); idx >= 0 {
			tail := ctx.rawHTML[idx:]
			if braceRel := strings.IndexByte(tail, '{'); braceRel >= 0 && braceRel <= 64 {
				if rawJSON, _, ok := ExtractBalancedJSONAt(tail, braceRel, 512*1024); ok {
					if doc, okF := formatAdapterDSLV2CompanionJSON("arc-xp", []byte(rawJSON), ctx.baseURL); okF && doc != nil {
						return &DeclarativePostFetchResult{
							ExtractorID:   extractorID,
							Title:         doc.Title,
							Description:   doc.Description,
							Author:        doc.Author,
							PublishedTime: doc.PublishedTime,
							Markdown:      doc.Markdown,
							Links:         doc.Links,
							Records:       doc.Records,
						}
					}
				}
			}
		}
		if !strings.Contains(slice, "Fusion.contextPath") &&
			!strings.Contains(slice, "Fusion.layout") &&
			!strings.Contains(slice, "fusion-metadata") &&
			!strings.Contains(slice, "/pf/resources/") &&
			!strings.Contains(slice, "arcpublishing.com/pf/") &&
			!strings.Contains(slice, "arcpublishing.com/resizer/") {
			return nil
		}
		return extractWave2aSchemaFallbackHTML(ctx, extractorID, []string{"NewsArticle", "Article"})

	case "statuspage_html":
		if !strings.Contains(slice, "cdn.statuspage.io") &&
			!strings.Contains(slice, "statuspage.io/assets/") &&
			!strings.Contains(slice, "statuspage.io/api/v2/") &&
			!strings.Contains(slice, "sp-container") &&
			!strings.Contains(slice, "component-inner-container") &&
			!strings.Contains(slice, "Powered by Statuspage") &&
			!strings.Contains(slice, "data-component-id") {
			return nil
		}
		doc := ParseHTMLDoc(ctx.rawHTML, 512*1024)
		status := SanitizeSchemaPlainField(doc.Text(".page-status .status"), 200)
		allComps := doc.Select(".component-inner-container", 200)
		var compRows [][]string
		var recs []map[string]any
		truncated := false
		for _, comp := range allComps {
			cname := SanitizeSchemaPlainField(comp.Text(".name"), 160)
			if cname == "" {
				continue
			}
			if len(recs) >= maxWave2aExtractRecords {
				truncated = true
				break
			}
			cstat := SanitizeSchemaPlainField(comp.Text(".component-status"), 120)
			if cstat == "" {
				if attrStat, okAS := comp.Attr("data-component-status"); okAS {
					cstat = SanitizeSchemaPlainField(attrStat, 120)
				}
			}
			if cstat != "" {
				compRows = append(compRows, []string{cname, cstat})
			} else {
				compRows = append(compRows, []string{cname, "-"})
			}
			rec := map[string]any{"type": "component", "name": cname}
			if cid, okID := comp.Attr("data-component-id"); okID {
				if cleanID := SanitizeSchemaPlainField(cid, 64); cleanID != "" {
					rec["id"] = cleanID
				}
			}
			if cstat != "" {
				rec["status"] = cstat
			}
			recs = append(recs, rec)
		}
		if status == "" && len(compRows) == 0 {
			return nil
		}
		title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
			doc.Text(".page-name"),
			doc.Text("h1"),
			doc.AttrOf(`meta[property="og:site_name"]`, "content"),
			doc.Text("title"),
			ExtractSlugTitleFromURL(ctx.baseURL),
		), 240)
		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if status != "" {
			mdParts = append(mdParts, "- **Status**: "+escapeDeclMarkdownBrackets(status))
		}
		if len(compRows) > 0 {
			mdParts = append(mdParts, formatDeclarativeGFMTable([]string{"Component", "Status"}, compRows))
		}
		res := &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       title,
			Description: status,
			Markdown:    strings.Join(mdParts, "\n\n"),
			Records:     recs,
		}
		if len(recs) > 0 {
			totalComps := len(allComps)
			if totalComps < len(recs) {
				totalComps = len(recs)
			}
			res.Total = wave2aIntPtr(totalComps)
			res.Returned = wave2aIntPtr(len(recs))
			if truncated {
				res.Truncated = wave2aBoolPtr(true)
			}
		}
		return res

	}
	return nil
}

func findAllOpenTagsLinearDeclHTML(htmlSrc, tagName string, pred func(string) bool, maxItems int) []linearOpenTagMatchDeclHTML {
	var out []linearOpenTagMatchDeclHTML
	pos := 0
	for pos < len(htmlSrc) && len(out) < maxItems {
		m, ok := findOpenTagLinearDeclHTML(htmlSrc, tagName, pred, pos)
		if !ok {
			break
		}
		out = append(out, m)
		pos = m.openEnd
	}
	return out
}

const wave2bCyclingMaxRecords = 25

func parseStrictCyclingPrice(raw string) (string, string) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "$$", "$")
	if cleaned == "" || strings.HasPrefix(cleaned, "-") {
		return "", ""
	}
	var currency string
	upper := strings.ToUpper(cleaned)
	switch {
	case strings.Contains(upper, "USD") || strings.Contains(cleaned, "$"):
		currency = "USD"
	case strings.Contains(upper, "EUR") || strings.Contains(cleaned, "€"):
		currency = "EUR"
	case strings.Contains(upper, "GBP") || strings.Contains(cleaned, "£"):
		currency = "GBP"
	case strings.Contains(upper, "CAD"):
		currency = "CAD"
	case strings.Contains(upper, "AUD"):
		currency = "AUD"
	}
	rawNum := waveCommonExtractPriceNum(cleaned)
	if rawNum == "" {
		return "", ""
	}
	numStr := strings.ReplaceAll(rawNum, ",", "")
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || val <= 0 || val > 1_000_000 {
		return "", ""
	}
	return strconv.FormatFloat(val, 'f', 2, 64), currency
}

func normalizeAvailabilityDeclHTML(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case lower == "":
		return ""
	case strings.Contains(lower, "outofstock") ||
		strings.Contains(lower, "out of stock") ||
		strings.Contains(lower, "sold out") ||
		strings.Contains(lower, "not available") ||
		strings.Contains(lower, "unavailable") ||
		strings.Contains(lower, "discontinued"):
		return "OutOfStock"
	case strings.Contains(lower, "preorder") || strings.Contains(lower, "pre-order"):
		return "PreOrder"
	case strings.Contains(lower, "backorder") || strings.Contains(lower, "back-order"):
		return "BackOrder"
	case strings.Contains(lower, "limitedavailability") || strings.Contains(lower, "limited availability"):
		return "LimitedAvailability"
	case strings.Contains(lower, "instock") ||
		strings.Contains(lower, "in stock") ||
		strings.Contains(lower, "available") ||
		strings.Contains(lower, "onlineonly") ||
		strings.Contains(lower, "instoreonly"):
		return "InStock"
	default:
		return ""
	}
}

func normalizeCurrencyWave2b(raw any) string {
	s := strings.ToUpper(strings.TrimSpace(jsonScalarToString(raw)))
	if waveCommonIsCurrency3(s, false) {
		return s
	}
	return ""
}

func normalizeDateWave2b(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if iso := normalizeISODateWave2a(s); iso != "" {
		return iso
	}
	if yyyy, mm, dd, ok := waveCommonParseYMDSlashDate(s, 1, true); ok {
		cand := fmt.Sprintf("%s-%s-%s", yyyy, mm, dd)
		if _, err := time.Parse("2006-01-02", cand); err == nil {
			return cand
		}
	}
	return ""
}

func parseValidLatLngWave2b(latVal, lngVal any) (float64, float64, bool) {
	lat, okLat := parseFiniteFloatWave2b(latVal)
	lng, okLng := parseFiniteFloatWave2b(lngVal)
	if !okLat || !okLng {
		return 0, 0, false
	}
	if lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return 0, 0, false
	}
	if lat == 0 && lng == 0 {
		return 0, 0, false
	}
	return math.Round(lat*1e6) / 1e6, math.Round(lng*1e6) / 1e6, true
}

func parseFiniteFloatWave2b(v any) (float64, bool) {
	if f, ok := jsonValueToFloat(v); ok {
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, true
		}
		return 0, false
	}
	s := strings.TrimSpace(jsonScalarToString(v))
	if s == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func waveCommonParseYMDSlashDate(s string, tailMode int, requireTwoDigits bool) (yyyy, mm, dd string, ok bool) {
	// tailMode: 0 = end-anchored, 1 = optional ` HH:MM(:SS)?`, 2 = allow any trailing suffix
	if len(s) < 8 {
		return "", "", "", false
	}
	for i := 0; i < 4; i++ {
		if s[i] < '0' || s[i] > '9' {
			return "", "", "", false
		}
	}
	if s[4] != '/' {
		return "", "", "", false
	}
	rest := s[5:]
	sl := strings.IndexByte(rest, '/')
	if sl < 1 || sl > 2 || (requireTwoDigits && sl != 2) {
		return "", "", "", false
	}
	mPart := rest[:sl]
	for i := 0; i < len(mPart); i++ {
		if mPart[i] < '0' || mPart[i] > '9' {
			return "", "", "", false
		}
	}
	dRest := rest[sl+1:]
	dLen := 0
	for dLen < len(dRest) && dLen < 2 && dRest[dLen] >= '0' && dRest[dLen] <= '9' {
		dLen++
	}
	if dLen < 1 || (requireTwoDigits && dLen != 2) {
		return "", "", "", false
	}
	dPart := dRest[:dLen]
	tail := dRest[dLen:]
	if tail != "" {
		if tailMode == 0 {
			return "", "", "", false
		}
		if tailMode == 1 {
			tTrim := strings.TrimLeft(tail, " \t")
			if len(tTrim) == len(tail) || (len(tTrim) != 5 && len(tTrim) != 8) {
				return "", "", "", false
			}
			isDig := func(b byte) bool { return b >= '0' && b <= '9' }
			if !isDig(tTrim[0]) || !isDig(tTrim[1]) || tTrim[2] != ':' || !isDig(tTrim[3]) || !isDig(tTrim[4]) {
				return "", "", "", false
			}
			if len(tTrim) == 8 && (tTrim[5] != ':' || !isDig(tTrim[6]) || !isDig(tTrim[7])) {
				return "", "", "", false
			}
		}
	}
	return s[:4], mPart, dPart, true
}
