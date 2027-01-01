package extract

import "strings"

const (
	// maxThinSiteMarkdownBytes is the longest adapter output checked for missing page text. Longer output already
	// carries the page, and skipping it saves the generic pass.
	maxThinSiteMarkdownBytes = 12 << 10
	minPageTextWords         = 150
	minNewPageTextWords      = 40
	minRepeatedBlockWords    = 3
	pageTextHeading          = "## Page Text"

	// minArticleWords is the least text `<article>` elements must hold to stand for a page that has more text elsewhere.
	minArticleWords = 10
	// maxControlArticleWords is the longest `<article>` text that can be only page controls, such as a pager.
	maxControlArticleWords = 60
)

// SiteMarkdownWithPageText is the rule a scrape applies to a site adapter's Markdown: the page's own text goes below
// a thin card, unless the caller asked for more than the main content, the adapter declares its output complete, or
// the card is long enough to carry the page already. pageMarkdown is only called when the text is needed. The adapter
// evaluator calls this too, so that it shows what a scrape returns.
func SiteMarkdownWithPageText(siteMD string, onlyMainContent, completeOutput bool, pageMarkdown func() string) string {
	if !onlyMainContent || completeOutput || len(siteMD) > maxThinSiteMarkdownBytes {
		return siteMD
	}
	return appendPageTextToThinSiteMarkdown(siteMD, pageMarkdown())
}

// MainContentMarkdown is the Markdown of a page's main content as a scrape has it before a site adapter replaces it.
func MainContentMarkdown(rawHTML, baseURL string) string {
	p := newHTMLPage(rawHTML, FullExtractOptions{BaseURL: baseURL, OnlyMainContent: true})
	if p.hasTags {
		p.htmlPageMetadata = readHTMLPageMetadata(p.html, p.baseURL)
		p.detectKnownPage()
	}
	p.buildGenericBody()
	return p.md
}

// appendPageTextToThinSiteMarkdown keeps a page's own text when a site adapter returned only a summary of it. Many
// adapters emit a short card built from structured data; used alone it would drop the article it describes. The page
// text is added below the card when the card holds less than half of the page's words, without the blocks the card
// already has.
func appendPageTextToThinSiteMarkdown(siteMD, pageMD string) string {
	pageWords := countTextWords(pageMD)
	if pageWords < minPageTextWords || countSiteProseWords(siteMD)*2 >= pageWords {
		return siteMD
	}
	page := strings.TrimSpace(pageMD)
	if strings.HasPrefix(page, "# ") {
		heading, rest, _ := strings.Cut(page, "\n")
		if siteHeading, _, _ := strings.Cut(strings.TrimSpace(siteMD), "\n"); strings.TrimSpace(heading) == strings.TrimSpace(siteHeading) {
			page = strings.TrimSpace(rest)
		}
	}
	page = withoutRepeatedBlocks(page, siteMD)
	if countTextWords(page) < minNewPageTextWords {
		return siteMD
	}
	return strings.TrimSpace(siteMD) + "\n\n" + pageTextHeading + "\n\n" + page
}

// countSiteProseWords counts words in a site adapter's Markdown outside GFM pipe-table rows and `- **Tags**:` dumps,
// so table-heavy product cards (e.g., variant SKU/price grids) with thin descriptions still append novel page copy.
func countSiteProseWords(md string) int {
	total := 0
	fence := ""
	for line := range strings.SplitSeq(md, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case fence != "":
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
			total += countTextWords(trimmed)
			continue
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			fence = trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, trimmed[:1]))]
			continue
		case strings.HasPrefix(trimmed, "|"):
			continue
		case strings.HasPrefix(trimmed, "- **Tags**:"):
			continue
		}
		total += countTextWords(trimmed)
	}
	return total
}

// articlesMissPageText reports whether a page's `<article>` elements hold almost no text while the page does. Some
// shops wrap only gallery images in `<article>`; using those as the page body would return nothing. Others wrap only the
// pager below a result list, which is short text without a heading or paragraph.
func articlesMissPageText(articlesHTML, pageHTML string) bool {
	text := func(fragment string) string {
		return stripHTMLTagsQuoteAwareLinear(fragment, " ", maxHTMLScanChars)
	}
	words := countTextWordsUpTo(text(articlesHTML), maxControlArticleWords)
	if words >= minArticleWords && (words >= maxControlArticleWords || !holdsOnlyControls(articlesHTML)) {
		return false
	}
	need := max(minPageTextWords, 5*words)
	return countTextWordsUpTo(text(pageHTML), need) >= need
}

// holdsOnlyControls reports whether a fragment holds a form control but no heading or paragraph.
func holdsOnlyControls(fragment string) bool {
	return hasAnyOpenTagFoldASCII(fragment, []string{"select", "button", "input"}) &&
		!hasAnyOpenTagFoldASCII(fragment, []string{"p", "h1", "h2", "h3", "h4", "h5", "h6"})
}

// adapterOutputIsComplete reports whether a built-in adapter declares completeOutput.
func adapterOutputIsComplete(id string) bool {
	m := LookupBuiltInManifest(id)
	return m != nil && m.CompleteOutput
}

// withoutRepeatedBlocks drops blank-line-separated blocks of page that siteMD already contains (after normalizing
// whitespace and inline Markdown punctuation) as well as link-heavy nav/menu/footer blocks. Short blocks stay, because
// a word or two can match by chance, and a fenced code block counts as one.
func withoutRepeatedBlocks(page, siteMD string) string {
	site := " " + normalizeBlockForDedupe(siteMD) + " "
	var kept, block []string
	fence := ""
	flush := func(isFence bool) {
		joined := strings.Join(block, "\n")
		block = block[:0]
		if !isFence && isLinkHeavyMarkdownBlock(joined) {
			return
		}
		norm := normalizeBlockForDedupe(joined)
		words := strings.Fields(norm)
		if len(words) > 0 && (len(words) < minRepeatedBlockWords || !strings.Contains(site, " "+norm+" ")) {
			kept = append(kept, joined)
		}
	}
	blockIsFence := false
	for line := range strings.SplitSeq(page, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case fence != "":
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			fence = trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, trimmed[:1]))]
			blockIsFence = true
		case trimmed == "":
			flush(blockIsFence)
			blockIsFence = false
			continue
		}
		block = append(block, line)
	}
	flush(blockIsFence)
	return strings.Join(kept, "\n\n")
}

// normalizeBlockForDedupe strips Markdown links to their labels and replaces inline formatting punctuation with spaces
// so adapter-reformatted bullets, tables, bold spans, and links match the generic page text.
func normalizeBlockForDedupe(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '[' {
			if label, next, ok := readMarkdownInlineLink(s, i); ok {
				sb.WriteByte(' ')
				sb.WriteString(label)
				sb.WriteByte(' ')
				i = next
				continue
			}
		}
		switch s[i] {
		case '*', '_', '`', '|', '#':
			sb.WriteByte(' ')
		default:
			sb.WriteByte(s[i])
		}
		i++
	}
	return strings.Join(strings.Fields(sb.String()), " ")
}

// isLinkHeavyMarkdownBlock reports whether strictly more than half of the block's words sit inside `[label](url)` links.
func isLinkHeavyMarkdownBlock(block string) bool {
	if !strings.Contains(block, "](") {
		return false
	}
	linkWords, totalWords := 0, 0
	var outside strings.Builder
	for i := 0; i < len(block); {
		if block[i] == '[' && (i == 0 || block[i-1] != '!') {
			if label, next, ok := readMarkdownInlineLink(block, i); ok {
				lw := countTextWords(label)
				linkWords += lw
				totalWords += lw
				outside.WriteByte(' ')
				i = next
				continue
			}
		}
		outside.WriteByte(block[i])
		i++
	}
	if linkWords == 0 {
		return false
	}
	totalWords += countTextWords(outside.String())
	return linkWords*2 > totalWords
}

// readMarkdownInlineLink reads a non-nested `[label](url)` inline link starting at s[start] == '['.
func readMarkdownInlineLink(s string, start int) (label string, end int, ok bool) {
	closeBracket := strings.IndexByte(s[start+1:], ']')
	if closeBracket < 0 {
		return "", 0, false
	}
	rb := start + 1 + closeBracket
	if rb+1 >= len(s) || s[rb+1] != '(' {
		return "", 0, false
	}
	label = s[start+1 : rb]
	if strings.ContainsAny(label, "\n[") {
		return "", 0, false
	}
	depth := 1
	for j := rb + 2; j < len(s); j++ {
		switch s[j] {
		case '\n':
			return "", 0, false
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return label, j + 1, true
			}
		}
	}
	return "", 0, false
}
