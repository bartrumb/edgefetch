package extract

import "testing"

// TestBatch45HTMLRoutesRejectUnrelatedLivePages covers live pages the batch 45 routes must decline. They are not fixture
// negativeCases because those also assert that the whole page is dead, while these pages are live but not the adapter's.
func TestBatch45HTMLRoutesRejectUnrelatedLivePages(t *testing.T) {
	cases := []struct{ adapter, name, url, html string }{
		{`company-newsrooms`, `unrelated-article`, `https://blog.example.org/post`, `<!doctype html><html><head><title>Editorial on precision</title><script type="application/ld+json">{"@type":"Article","headline":"Making a precision tool"}</script></head><body><article><h1>Making a precision tool</h1></article></body></html>`},
		{`used-bikes-shopify`, `upway-js-404-path`, `https://upway.co/products/specialized-turbo-vado-4.js`, `<!doctype html><html><head><title>2023 Specialized Turbo Vado 4.0 | Upway</title></head><body data-upway-hydrogen=""><h1>Electric Bikes for Sale</h1></body></html>`},
		{`used-bikes-shopify`, `upway-homepage-fallback`, `https://upway.co/products/missing`, `<html><head><title>Electric Bikes for Sale | Up to 60% Off</title></head><body data-upway-hydrogen=""><h1>Electric Bikes for Sale</h1></body></html>`},
		{`ifixit`, `embed-widget-rejected`, `https://www.ifixit.com/Guide/embed/41537`, `<!doctype html><html><head><title>Chain Replacement - iFixit</title></head><body><main><h1>Bicycle Chain Replacement</h1><ol class="steps"><li>Open quick link.</li></ol></main></body></html>`},
		{`ir-portal-pack`, `generic-corp-non-ir`, `https://www.acme.example.com/about`, `<!doctype html><html><head><title>About Acme Corporation</title><script type="application/ld+json">{"@type":"Organization","name":"Acme Corporation"}</script></head><body><article><h1>About Acme Corporation</h1></article></body></html>`},
		{`q4-ir`, `empty-q4-shell`, `https://investors.braze.com/news`, `<!doctype html><html><head><title>Investor Relations</title><script src="https://s202.q4cdn.com/app.js"></script></head><body><div class="module_container"></div></body></html>`},
		{`canvas-public-courses`, `opengov-non-canvas`, `https://torranceca.opengov.com/transparency`, `<!doctype html><html><head><meta name="description" content="Municipal transparency portal"><script src="/reporting-classic-app/assets/@opengov/ovid/app.js"></script></head><body><h1>Financial Transparency</h1></body></html>`},
		{`cpsc-ebike-incidents`, `unhydrated-spinner-shell`, `https://www.saferproducts.gov/PublicSearch?Term=ebike`, `<html><head><title>Search Result - SaferProducts</title></head><body><form id="searchResult"><div id="tableResultsRefresh">Refreshing table results. Please wait.</div></form></body></html>`},
	}
	for _, c := range cases {
		t.Run(c.adapter+"/"+c.name, func(t *testing.T) {
			m := LookupBuiltInManifest(c.adapter)
			if m == nil || len(m.HTMLRoutes) == 0 {
				t.Fatalf("no HTML routes for %s", c.adapter)
			}
			if res, ok := ExtractHTMLOnManifest(m, c.html, c.url, "", nil); ok && res != nil {
				t.Fatalf("%s must reject this page, got %q", c.adapter, res.Markdown)
			}
		})
	}
}
