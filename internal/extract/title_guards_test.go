package extract

import (
	"strings"
	"testing"
)

// The live page's heading is the site's own name, which the adapter lists as a generic title.
func TestCensusHomePageKeepsItsAdapter(t *testing.T) {
	html := `<!doctype html><html><head><title>U.S. Census Bureau - USA Trade Online</title>
<meta name="description" content="USA Trade Online is the official U.S. Census Bureau platform for import and export data."></head>
<body><header><h1>USA Trade Online</h1></header><main><p>Welcome to the new version of USA Trade Online. Check out our tutorial.</p>
<p>Organize your saved reports by using the tags.</p></main></body></html>`
	doc := ExtractHTMLDocumentFull(html, FullExtractOptions{BaseURL: "https://usatradeonline.census.gov/home", OnlyMainContent: true})
	if doc.ExtractorID != "census-foreign-trade" || !strings.Contains(doc.Markdown, "Organize your saved reports") {
		t.Fatalf("extractor = %q, Markdown:\n%s", doc.ExtractorID, doc.Markdown)
	}
}
