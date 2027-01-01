package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

func builtInAdapterYAML(t *testing.T, id string) string {
	t.Helper()
	matches, _ := filepath.Glob("../../internal/extract/adapters/*/" + id + "/adapter.yaml")
	if len(matches) != 1 {
		t.Fatalf("adapter %s: found %v", id, matches)
	}
	b, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func evalAsPlayground(t *testing.T, manifestYAML, pageURL, body string) string {
	t.Helper()
	out := evalAdapterFixture(adapterFixtureEvalInput{
		ManifestYAML: manifestYAML, URL: pageURL, ContentType: "text/html", Mode: "auto", Body: body, OnlyMainContent: true,
	}, defaultHTMLToMD)
	if !out.OK || !out.Extracted || out.Doc == nil {
		t.Fatalf("evaluator did not extract %s: %+v", pageURL, out)
	}
	return out.Doc.Markdown
}

// The playground shows what a scrape of the same page returns, so the evaluator must add the page text below a thin
// card exactly when a scrape does, and leave it out exactly when a scrape does.
func TestEvalAdapterFixtureAddsPageTextAsAScrapeDoes(t *testing.T) {
	prose := strings.Repeat("<p>Asthma is a common condition that affects your breathing and it can usually be treated well.</p>", 20)
	medical := `<!doctype html><html><head><title>Asthma</title><script type="application/ld+json">
{"@context":"https://schema.org","@type":"MedicalWebPage","name":"Asthma","description":"Find out about asthma."}</script></head>
<body><nav><a href="/menu">Menu entry</a></nav><main><h1>Asthma</h1>` + prose + `<h2>Symptoms of asthma</h2><ul><li>wheezing</li></ul></main></body></html>`
	steps := strings.Repeat("<p>My grandmother always stirred the pot slowly while telling a long story about the village.</p>", 20)
	recipe := `<!doctype html><html><head><title>Soup</title><script type="application/ld+json">
{"@context":"https://schema.org","@type":"Recipe","name":"Soup","recipeIngredient":["1 onion","2 carrots"],"recipeInstructions":[{"@type":"HowToStep","text":"Chop."},{"@type":"HowToStep","text":"Boil."}]}</script></head>
<body><main><h1>Soup</h1>` + steps + `</main></body></html>`

	for _, tc := range []struct {
		name, adapter, url, body string
		wantPageText             bool
	}{
		{"thin card", "schema-medical", "https://www.nhs.uk/conditions/asthma/", medical, true},
		{"adapter with complete output", "schema-recipe", "https://cooking.example.com/recipes/soup", recipe, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live := extract.ExtractHTMLDocumentFull(tc.body, extract.FullExtractOptions{BaseURL: tc.url, OnlyMainContent: true})
			if live.ExtractorID != tc.adapter {
				t.Fatalf("a scrape used extractor %q, want %q", live.ExtractorID, tc.adapter)
			}
			if got := strings.Contains(live.Markdown, "## Page Text"); got != tc.wantPageText {
				t.Fatalf("a scrape has page text = %v, want %v:\n%s", got, tc.wantPageText, live.Markdown)
			}
			evaluated := evalAsPlayground(t, builtInAdapterYAML(t, tc.adapter), tc.url, tc.body)
			if strings.TrimSpace(evaluated) != strings.TrimSpace(live.Markdown) {
				t.Errorf("evaluator and scrape differ.\n--- evaluator ---\n%s\n--- scrape ---\n%s", evaluated, live.Markdown)
			}
		})
	}
}

func TestEvalAdapterFixturePageTextGuards(t *testing.T) {
	manifest := func(extra string) string {
		return `
id: demo-thin
name: Demo Thin Card
category: developer
dsl: 2
description: Emits a short card.
` + extra + `domains:
  - thin.example.com
exampleUrls:
  - https://thin.example.com/item/1
htmlRoutes:
  - id: demo-thin
    match:
      pathPrefix: /item/
    mode: dsl_v2
    dslV2:
      source:
        kind: html
      vars:
        title:
          cssText: [h1]
          trim: true
      emit:
        titleTemplate: "{title}"
`
	}
	const pageURL = "https://thin.example.com/item/1"
	body := `<!doctype html><html><body><main><h1>Widget</h1>` + strings.Repeat("<p>Detailed paragraph prose about the widget for testing.</p>", 40) + `</main></body></html>`
	pageMD := "# Widget\n\n" + strings.TrimSpace(strings.Repeat("detailed paragraph prose for testing ", 50))
	eval := func(in adapterFixtureEvalInput) string {
		t.Helper()
		in.URL, in.ContentType = pageURL, "text/html"
		out := evalAdapterFixture(in, defaultHTMLToMD)
		if !out.OK || !out.Extracted || out.Doc == nil {
			t.Fatalf("evaluator did not extract: %+v", out)
		}
		return out.Doc.Markdown
	}
	hasPageText := func(md string) bool { return strings.Contains(md, "## Page Text") }

	if md := eval(adapterFixtureEvalInput{ManifestYAML: manifest(""), Body: body}); hasPageText(md) {
		t.Errorf("a fixture check got page text it did not ask for:\n%s", md)
	}
	if md := eval(adapterFixtureEvalInput{ManifestYAML: manifest(""), Body: body, OnlyMainContent: true}); !hasPageText(md) || !strings.Contains(md, "Detailed paragraph prose about the widget") {
		t.Errorf("the page text read from the body is missing:\n%s", md)
	}
	for _, in := range []adapterFixtureEvalInput{
		{ManifestYAML: manifest("completeOutput: true\n"), Body: body, OnlyMainContent: true},
		{ManifestYAML: manifest("completeOutput: true\n"), Body: body, CurrentMD: pageMD},
	} {
		if md := eval(in); hasPageText(md) {
			t.Errorf("an adapter with complete output got page text (currentMd=%v):\n%s", in.CurrentMD != "", md)
		}
	}
}
