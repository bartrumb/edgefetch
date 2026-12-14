package extract

import (
	"strings"
	"testing"
)

// Cision draws its Share and Subscribe boxes with the same card classes as its press releases.
func TestCisionShareAndSubscribeBoxesAreNotPressReleases(t *testing.T) {
	const boxes = `<div class="container-card row visible-desktop"><div class="card-information card-social"><h3>Share</h3>` +
		`<a class="twitter" href="https://twitter.com/intent/tweet?url=https://news.cision.com/acme"><i></i></a></div></div>` +
		`<div class="container-card visible-desktop"><div class="card-information card-subscription"><h3>Subscribe</h3>` +
		`<a href="/acme/SubscriptionRegistrationDialog"><i></i></a></div></div>`
	const release = `<div class="container-card"><div class="card-information"><h2><a href="/acme/r/new-plant,c4100001">` +
		`Acme opens a new plant</a></h2><time>2026-11-10</time></div></div>`
	page := func(cards string) string {
		return `<!doctype html><html><head><title>Acme - Cision</title><meta property="og:title" content="Acme"></head><body>` +
			`<h1>Acme</h1>` + cards + `</body></html>`
	}
	for name, cards := range map[string]string{"release and boxes": release + boxes, "boxes only": boxes} {
		doc := ExtractHTMLDocumentFull(page(cards), FullExtractOptions{BaseURL: "https://news.cision.com/acme", OnlyMainContent: true})
		if strings.Contains(doc.Markdown, "SubscriptionRegistrationDialog") || strings.Contains(doc.Markdown, "intent/tweet") {
			t.Errorf("%s: a Share or Subscribe box is listed:\n%s", name, doc.Markdown)
		}
		if strings.Contains(cards, "new-plant") && (doc.ExtractorID != "company-newsrooms" || !strings.Contains(doc.Markdown, "/acme/r/new-plant,c4100001")) {
			t.Errorf("%s: release missing (extractor %q):\n%s", name, doc.ExtractorID, doc.Markdown)
		}
	}
}
