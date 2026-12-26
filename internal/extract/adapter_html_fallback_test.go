package extract

import (
	"strings"
	"testing"
)

func TestAmericanLegalPublishingExtractsCurrSectionHTML(t *testing.T) {
	// Real codelibrary.amlegal.com section pages render ordinance text inside <div id="curr-section">.
	html := `<!doctype html><html lang="en"><head>
<title>CHARTER</title>
</head><body>
<h1 class="sr-only">CHARTER</h1>
<div id="curr-section">
  <div id="section-0">
    <div class="jsx-parser">
      <div id="rid-0-0-0-52610" class="rbox Chapter"><div>CHARTER</div></div>
      <div id="rid-0-0-0-5789" class="rbox Normal-Level"><div class="Currency">The Charter was last amended by provisions approved November 3, 2022.</div></div>
      <div id="rid-0-0-0-52532" class="rbox Normal-Level"><div class="Currency">See the Comprehensive Ordinance Table for amendments to the San Francisco Municipal Code.</div></div>
    </div>
  </div>
</div>
</body></html>`
	ext := ExtractHTMLDocumentFull(html, FullExtractOptions{
		BaseURL:         "https://codelibrary.amlegal.com/codes/san_francisco/latest/sf_charter/0-0-0-52610",
		OnlyMainContent: true,
	})
	if ext.ExtractorID != "american-legal-publishing" {
		t.Fatalf("expected extractorId=american-legal-publishing, got %q", ext.ExtractorID)
	}
	if !strings.Contains(ext.Markdown, "San Francisco Municipal Code") {
		t.Fatalf("expected ordinance body in markdown, got:\n%s", ext.Markdown)
	}
}

func TestSubstackProfileFallbackWhenPreloadsExceedsHydrationCap(t *testing.T) {
	// Real substack.com/@handle pages carry >1 MiB in <script id="preloads-json"> (past the 512 KiB hydration cap).
	oversized := `{"padding":"` + strings.Repeat("x", 600_000) + `"}`
	html := `<!doctype html><html lang="en"><head>
<title>Hamish McKenzie | Substack</title>
<meta property="og:title" content="Hamish McKenzie | Substack">
<meta name="description" content="Co-founder of Substack. Chief Writing Officer.">
<script type="application/json" id="preloads-json">` + oversized + `</script>
</head><body><div id="entry"></div></body></html>`

	ext := ExtractHTMLDocumentFull(html, FullExtractOptions{
		BaseURL:         "https://substack.com/@hamish",
		OnlyMainContent: true,
	})
	if ext.ExtractorID != "substack-notes-beehiiv" {
		t.Fatalf("expected extractorId=substack-notes-beehiiv on oversized preloads profile, got %q", ext.ExtractorID)
	}
	if ext.Title != "Hamish McKenzie" {
		t.Fatalf("expected title %q, got %q", "Hamish McKenzie", ext.Title)
	}
	if !strings.Contains(ext.Markdown, "@hamish") || !strings.Contains(ext.Markdown, "Chief Writing Officer") {
		t.Fatalf("expected handle and bio in markdown, got:\n%s", ext.Markdown)
	}

	emptyShell := `<!doctype html><html><head><title>Substack</title></head><body><div id="root"></div></body></html>`
	emptyExt := ExtractHTMLDocumentFull(emptyShell, FullExtractOptions{
		BaseURL:         "https://substack.com/@hamish",
		OnlyMainContent: true,
	})
	if emptyExt.ExtractorID == "substack-notes-beehiiv" {
		t.Fatalf("expected empty Substack shell to be rejected, got extractorId=%q", emptyExt.ExtractorID)
	}
}
