package classify

import (
	"strings"
	"testing"
)

func TestClassifyContentStateVisibleHTMLSoft404Guardrails(t *testing.T) {
	// Reviewer Probe 1: >16 KB <head> + 500-word body mentioning soft-404 phrases with Markdown: "" MUST stay "active".
	var headMeta strings.Builder
	for i := 0; i < 250; i++ {
		headMeta.WriteString(`<meta name="extra-tag" content="0123456789abcdef0123456789abcdef0123456789abcdef">`)
	}
	var bodyWords strings.Builder
	for i := 0; i < 50; i++ {
		bodyWords.WriteString("This troubleshooting guide explains how community threads and forum archives work in production systems. ")
	}
	probe1HTML := `<!doctype html><html><head><title>Forum Troubleshooting Guide</title>` +
		headMeta.String() +
		`</head><body><main><h1>Forum Troubleshooting Guide</h1><p>` +
		bodyWords.String() +
		`</p><p>If you ever see "the discussion you requested could not be found" or "vBulletin Message: No thread specified", check thread permissions.</p></main></body></html>`

	res1 := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://docs.example.com/forum-troubleshooting",
		Title:    "Forum Troubleshooting Guide",
		RawHTML:  probe1HTML,
		Markdown: "",
	})
	if res1.State != "active" {
		t.Fatalf("Reviewer Probe 1: got state=%q (%s), want active", res1.State, res1.Reason)
	}

	// Reviewer Probe 2: <pre><code>{"error":"status page not found"}</code></pre> with Markdown: "" MUST stay "active".
	probe2HTML := `<!doctype html><html><head><title>Status API Docs</title></head><body><h1>Handling Errors</h1><p>Example error response:</p><pre><code>{"error":"status page not found"}</code></pre></body></html>`
	res2 := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://docs.example.com/status-api",
		Title:    "Status API Docs",
		RawHTML:  probe2HTML,
		Markdown: "",
	})
	if res2.State != "active" {
		t.Fatalf("Reviewer Probe 2: got state=%q (%s), want active", res2.State, res2.Reason)
	}

	// JSON-LD rich schema vetoes words==0 visible-HTML fallback soft-404.
	richSchemaHTML := `<!doctype html><html><head><title>API Reference</title><script type="application/ld+json">{"@type":"TechArticle","headline":"API Reference"}</script></head><body><p>The discussion you requested could not be found in v1.</p></body></html>`
	resRich := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://docs.example.com/api-ref",
		Title:    "API Reference",
		RawHTML:  richSchemaHTML,
		Markdown: "",
	})
	if resRich.State != "active" {
		t.Fatalf("rich JSON-LD veto: got state=%q (%s), want active", resRich.State, resRich.Reason)
	}

	// Actual soft-404s MUST still return "soft_404".
	soft404Cases := []struct {
		name string
		raw  string
		md   string
	}{
		{
			name: "vBulletin soft-404 HTML",
			raw:  `<!doctype html><html><head><title>Forum</title></head><body><table><tr><td>vBulletin Message</td></tr><tr><td>Invalid Thread specified.</td></tr></table></body></html>`,
		},
		{
			name: "Higher Logic soft-404 HTML",
			raw:  `<!doctype html><html><head><title>Community</title></head><body><div>The discussion you requested could not be found. Error Code: 1234-abcd</div></body></html>`,
		},
		{
			name: "Status.io JSON soft-404 raw",
			raw:  `{"error":"status page not found"}`,
		},
		{
			name: "Status.io JSON soft-404 markdown",
			md:   `{"error":"status page not found"}`,
		},
	}
	for _, tc := range soft404Cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyContentStateFull(ContentStateInput{
				Status:   200,
				URL:      "https://example.com/missing",
				RawHTML:  tc.raw,
				Markdown: tc.md,
			})
			if got.State != "soft_404" {
				t.Fatalf("%s: got state=%q (%s), want soft_404", tc.name, got.State, got.Reason)
			}
		})
	}
}
