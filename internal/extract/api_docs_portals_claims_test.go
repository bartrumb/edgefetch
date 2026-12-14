package extract

import (
	"strings"
	"testing"
)

// Pages that write about API tools are normal pages: only an embedded API reference makes a portal.
func TestAPIDocsPortalsDeclinesProse(t *testing.T) {
	pages := map[string]string{
		"word in prose": `<h1>Firmware release notes</h1><h2>V12</h2><ul><li>Reduced stoplight setting trigger from 6km/h to 4km/h.</li><li>Cadence control stability is improved.</li></ul>`,
		"code sample":   `<h1>Use Redoc</h1><p>Add the element to your page and point it at your redocly file.</p><h2>V12</h2><ul><li>One</li><li>Two</li></ul><pre><code>&lt;redoc spec-url="https://api.example.com/openapi.json"&gt;&lt;/redoc&gt;</code></pre>`,
		"tool names":    `<h1>About Swagger</h1><p>Swagger UI and elements-api draw a reference from a file.</p><h2>V12</h2><ul><li>One</li><li>Two</li></ul>`,
	}
	for name, body := range pages {
		doc := ExtractHTMLDocumentFull(`<!doctype html><html><head><title>Notes</title></head><body><main>`+body+`</main></body></html>`,
			FullExtractOptions{BaseURL: "https://docs.example.com/notes", OnlyMainContent: true})
		if doc.ExtractorID != "" {
			t.Errorf("%s: claimed by %s", name, doc.ExtractorID)
		}
		if !strings.Contains(doc.Markdown, "\n## V12\n") || !strings.Contains(doc.Markdown, "\n- ") {
			t.Errorf("%s: heading or list lost:\n%s", name, doc.Markdown)
		}
	}
}
