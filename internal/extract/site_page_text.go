package extract

import "strings"

const (
	// maxThinSiteMarkdownBytes is the longest adapter output checked for missing page text. Longer output already
	// carries the page, and skipping it saves the generic pass.
	maxThinSiteMarkdownBytes = 12 << 10
	minPageTextWords         = 150
	pageTextHeading          = "## Page Text"

	// minArticleWords is the least text `<article>` elements must hold to stand for a page that has more text elsewhere.
	minArticleWords = 10
)

// appendPageTextToThinSiteMarkdown keeps a page's own text when a site adapter returned only a summary of it. Many
// adapters emit a short card built from structured data; used alone it would drop the article it describes. The page
// text is added below the card when the card holds less than half of the page's words.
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
	return strings.TrimSpace(siteMD) + "\n\n" + pageTextHeading + "\n\n" + page
}

// articlesMissPageText reports whether a page's `<article>` elements hold almost no text while the page does. Some
// shops wrap only gallery images in `<article>`; using those as the page body would return nothing.
func articlesMissPageText(articlesHTML, pageHTML string) bool {
	text := func(fragment string) string {
		return stripHTMLTagsQuoteAwareLinearFullDocGo(fragment, " ", maxHTMLScanCharsFullDocGo)
	}
	return countTextWordsUpToFullDocGo(text(articlesHTML), minArticleWords) < minArticleWords &&
		countTextWordsUpToFullDocGo(text(pageHTML), minPageTextWords) >= minPageTextWords
}
