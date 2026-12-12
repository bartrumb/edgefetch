package extract

import (
	"strings"
	"testing"
)

func TestThinSiteAdapterKeepsPageText(t *testing.T) {
	article := strings.Repeat("<p>Asthma is a common condition that affects your breathing and it can usually be treated well.</p>", 20)
	page := func(body string) string {
		return `<!doctype html><html><head><title>Asthma</title><script type="application/ld+json">
{"@context":"https://schema.org","@type":"MedicalWebPage","name":"Asthma","description":"Find out about asthma."}</script></head>
<body><nav><a href="/menu">Menu entry</a></nav><main><h1>Asthma</h1>` + body + `<h2>Symptoms of asthma</h2><ul><li>wheezing</li></ul></main></body></html>`
	}
	run := func(body string) ExtractedDocumentFull {
		return ExtractHTMLDocumentFull(page(body), FullExtractOptions{BaseURL: "https://www.nhs.uk/conditions/asthma/", OnlyMainContent: true})
	}

	doc := run(article)
	if doc.ExtractorID != "schema-medical" || doc.Title != "Asthma" {
		t.Fatalf("extractor=%q title=%q", doc.ExtractorID, doc.Title)
	}
	for _, want := range []string{"**Schema Type**: MedicalWebPage", pageTextHeading, "affects your breathing", "## Symptoms of asthma", "wheezing"} {
		if !strings.Contains(doc.Markdown, want) {
			t.Errorf("missing %q in:\n%s", want, doc.Markdown)
		}
	}
	if strings.Contains(doc.Markdown, "Menu entry") || strings.Count(doc.Markdown, "# Asthma\n") != 1 {
		t.Errorf("menu text or repeated title in:\n%s", doc.Markdown)
	}
	if short := run("<p>Short page.</p>"); strings.Contains(short.Markdown, pageTextHeading) {
		t.Errorf("page text added to a short page:\n%s", short.Markdown)
	}
}

func TestAppendPageTextToThinSiteMarkdown(t *testing.T) {
	words := func(n int) string { return strings.TrimSpace(strings.Repeat("word ", n)) }
	for name, tc := range map[string]struct {
		site, page string
		added      bool
	}{
		"card under half the page": {"# T\n\n" + words(50), "# T\n\n" + words(300), true},
		"card with half the page":  {words(150), words(300), false},
		"page under the minimum":   {words(5), words(minPageTextWords - 1), false},
	} {
		got := appendPageTextToThinSiteMarkdown(tc.site, tc.page)
		if added := strings.Contains(got, pageTextHeading); added != tc.added || !strings.HasPrefix(got, tc.site) || strings.Count(got, "# T\n") > 1 {
			t.Errorf("%s: added=%v, output %.80q", name, added, got)
		}
	}
}

func TestImageOnlyArticlesDoNotReplacePage(t *testing.T) {
	gallery := strings.Repeat(`<article class="gallery-image"><img src="https://example.com/bike.jpg" alt=""></article>`, 4)
	run := func(articles, body string) string {
		return ExtractHTMLDocumentFull(`<!doctype html><html><head><title>Bike</title></head><body><header>Site header</header><div id="main-content"><h1>Bike</h1>`+
			articles+body+`</div><footer>Site footer</footer></body></html>`, FullExtractOptions{BaseURL: "https://example.com/products/bike", OnlyMainContent: true}).Markdown
	}
	details := strings.Repeat("<p>The step-through frame makes getting on and off this bike easy for every rider.</p>", 15)

	got := run(gallery, details)
	if !strings.Contains(got, "step-through frame") || strings.Contains(got, "Site footer") || strings.Contains(got, "Site header") {
		t.Errorf("want the product text without the header and footer, got:\n%s", got)
	}
	real := "<article><p>A short news item that still says enough to be the body of this page today.</p></article>"
	if got := run(real, details); strings.Contains(got, "step-through frame") || !strings.Contains(got, "short news item") {
		t.Errorf("an article with text must still be the page body, got:\n%s", got)
	}
}
