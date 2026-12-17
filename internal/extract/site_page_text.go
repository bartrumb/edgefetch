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

// appendPageTextToThinSiteMarkdown keeps a page's own text when a site adapter returned only a summary of it. Many
// adapters emit a short card built from structured data; used alone it would drop the article it describes. The page
// text is added below the card when the card holds less than half of the page's words, without the blocks the card
// already has.
func appendPageTextToThinSiteMarkdown(siteMD, pageMD string) string {
	pageWords := countTextWordsFullDocGo(pageMD)
	if pageWords < minPageTextWords || countTextWordsFullDocGo(siteMD)*2 >= pageWords {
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
	if countTextWordsFullDocGo(page) < minNewPageTextWords {
		return siteMD
	}
	return strings.TrimSpace(siteMD) + "\n\n" + pageTextHeading + "\n\n" + page
}

// articlesMissPageText reports whether a page's `<article>` elements hold almost no text while the page does. Some
// shops wrap only gallery images in `<article>`; using those as the page body would return nothing. Others wrap only the
// pager below a result list, which is short text without a heading or paragraph.
func articlesMissPageText(articlesHTML, pageHTML string) bool {
	text := func(fragment string) string {
		return stripHTMLTagsQuoteAwareLinearFullDocGo(fragment, " ", maxHTMLScanCharsFullDocGo)
	}
	words := countTextWordsUpToFullDocGo(text(articlesHTML), maxControlArticleWords)
	if words >= minArticleWords && (words >= maxControlArticleWords || !holdsOnlyControls(articlesHTML)) {
		return false
	}
	need := max(minPageTextWords, 5*words)
	return countTextWordsUpToFullDocGo(text(pageHTML), need) >= need
}

// holdsOnlyControls reports whether a fragment holds a form control but no heading or paragraph.
func holdsOnlyControls(fragment string) bool {
	return hasAnyOpenTagFoldASCIIFullDocGo(fragment, []string{"select", "button", "input"}) &&
		!hasAnyOpenTagFoldASCIIFullDocGo(fragment, []string{"p", "h1", "h2", "h3", "h4", "h5", "h6"})
}

// adapterOutputIsComplete reports whether a built-in adapter declares completeOutput.
func adapterOutputIsComplete(id string) bool {
	m := LookupBuiltInManifest(id)
	return m != nil && m.CompleteOutput
}

// withoutRepeatedBlocks drops the blank-line-separated blocks of page that siteMD already contains, ignoring
// whitespace. Short blocks stay, because a word or two can match by chance, and a fenced code block counts as one.
func withoutRepeatedBlocks(page, siteMD string) string {
	site := " " + strings.Join(strings.Fields(siteMD), " ") + " "
	var kept, block []string
	fence := ""
	flush := func() {
		words := strings.Fields(strings.Join(block, " "))
		if len(words) > 0 && (len(words) < minRepeatedBlockWords || !strings.Contains(site, " "+strings.Join(words, " ")+" ")) {
			kept = append(kept, strings.Join(block, "\n"))
		}
		block = block[:0]
	}
	for line := range strings.SplitSeq(page, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case fence != "":
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			fence = trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, trimmed[:1]))]
		case trimmed == "":
			flush()
			continue
		}
		block = append(block, line)
	}
	flush()
	return strings.Join(kept, "\n\n")
}
