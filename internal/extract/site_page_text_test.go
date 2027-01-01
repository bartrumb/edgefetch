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

func TestPageTextOmitsBlocksTheCardHas(t *testing.T) {
	readme := "Install the package with pip first.\n\n```python\nimport requests\n\nrequests.get(url)\n```"
	card := "# requests 2.0\n\n" + readme
	fresh := strings.TrimSpace(strings.Repeat("release notes ", 100))
	got := appendPageTextToThinSiteMarkdown(card, "# Requests\n\n"+readme+"\n\nOK\n\n"+fresh)
	if want := card + "\n\n" + pageTextHeading + "\n\n# Requests\n\nOK\n\n" + fresh; got != want {
		t.Errorf("got:\n%s", got)
	}
	long := strings.TrimSpace(strings.Repeat("word ", 50))
	if got := appendPageTextToThinSiteMarkdown(long, strings.Repeat(long+"\n\n", 5)); got != long {
		t.Errorf("a page that only repeats the card was added:\n%s", got)
	}
}

func TestCompleteOutputAdaptersSkipPageText(t *testing.T) {
	story := strings.Repeat("<p>I first cooked this pasta on a rainy evening and the whole family asked for more of it.</p>", 40)
	doc := ExtractHTMLDocumentFull(`<!doctype html><html><head><title>Pasta</title><script type="application/ld+json">
{"@context":"https://schema.org","@type":"Recipe","name":"Pasta","recipeIngredient":["200 g penne","1 onion"],"recipeInstructions":[{"@type":"HowToStep","text":"Boil the penne."}]}</script></head>
<body><main><h1>Pasta</h1>`+story+`</main></body></html>`, FullExtractOptions{BaseURL: "https://www.budgetbytes.com/pasta/", OnlyMainContent: true})
	if doc.ExtractorID != "schema-recipe" || !strings.Contains(doc.Markdown, "200 g penne") || strings.Contains(doc.Markdown, "rainy evening") {
		t.Errorf("extractor=%q, markdown:\n%s", doc.ExtractorID, doc.Markdown)
	}
}

func TestTableHeavyProductCardKeepsStorefrontDetails(t *testing.T) {
	var rows strings.Builder
	rows.WriteString("# Wool Runner NZ\n\n- **Brand / Vendor**: Allbirds\n- **Tags**: ")
	rows.WriteString(strings.Repeat("allbirds::meta => value, ", 20))
	rows.WriteString("\n\n## Variants & Pricing\n\n| Variant | SKU | Price | Availability |\n| --- | --- | --- | --- |\n")
	for range 14 {
		rows.WriteString("| 10 | `A12012M100` | $110.00 | Available |\n")
	}
	rows.WriteString("\n## Product Details\n\nRethinking a classic is never easy.")
	siteMD := rows.String()

	pageMD := "# Wool Runner NZ\n\n" +
		"Rethinking a classic is never easy.\n\n" +
		"### MATERIALLY BETTER\n\n" +
		strings.Repeat("Our responsibly-sourced Merino wool upper provides a cozy fit that is soft and itch-free on the inside and durable on the outside. ", 8) +
		"\n\n[Varsity](/products/a) [Slide](/products/b) [Cruiser](/products/c)"

	got := appendPageTextToThinSiteMarkdown(siteMD, pageMD)
	if !strings.Contains(got, pageTextHeading) || !strings.Contains(got, "Merino wool upper") {
		t.Fatalf("expected storefront details appended below variant table:\n%s", got)
	}
	if strings.Contains(got, "/products/a") {
		t.Fatalf("expected link-heavy cross-sell block excluded:\n%s", got)
	}
}

func TestSiteMarkdownWithPageTextLeavesTheCardAloneWhenAScrapeWould(t *testing.T) {
	card := "# Widget\n\nA short card."
	page := "# Widget\n\n" + strings.TrimSpace(strings.Repeat("detailed paragraph prose for testing ", 50))
	pageRead := 0
	pageMarkdown := func() string { pageRead++; return page }

	if got := SiteMarkdownWithPageText(card, true, false, pageMarkdown); !strings.Contains(got, pageTextHeading) || pageRead != 1 {
		t.Fatalf("thin card: page text missing or page read %d times:\n%s", pageRead, got)
	}
	pageRead = 0
	for name, got := range map[string]string{
		"more than the main content was asked for": SiteMarkdownWithPageText(card, false, false, pageMarkdown),
		"the adapter's output is complete":         SiteMarkdownWithPageText(card, true, true, pageMarkdown),
		"the card is long":                         SiteMarkdownWithPageText(card+strings.Repeat(" x", maxThinSiteMarkdownBytes), true, false, pageMarkdown),
	} {
		if strings.Contains(got, pageTextHeading) {
			t.Errorf("%s: page text was added", name)
		}
	}
	if pageRead != 0 {
		t.Errorf("the page was read %d times for cards that are left alone", pageRead)
	}
}
