package extract

import (
	"strings"
	"testing"
)

// widgetAdapters read the API behind a search box, review list or store locator that other sites embed.
var widgetAdapters = []string{
	"aem", "algolia", "bazaarvoice", "bloomreach-discovery", "constructor-io", "coveo", "dealer-locator-pack",
	"judge-me", "klevu", "okendo", "powerreviews", "rebuy-searchanise", "searchspring", "shopify-filter-apps",
	"small-search", "stamped-loox-junip", "stockist", "storemapper", "storerocket", "yext-locator", "yotpo",
}

// TestWidgetAdaptersLeavePagesAlone: a page that carries one of these widgets is the shop's page, so the adapter's page
// route returns nothing and the store or generic reader takes it.
func TestWidgetAdaptersLeavePagesAlone(t *testing.T) {
	reg := loadRegistry()
	if reg == nil {
		t.Fatal("no registry")
	}
	bodies := map[string]string{
		"empty":      "",
		"plain-text": "Plain text body without any markup.",
		"product-page": `<!doctype html><html><head><title>Trail Shoe</title>` +
			`<meta property="og:title" content="Trail Shoe">` +
			`<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Trail Shoe","offers":{"@type":"Offer","price":"89.00","priceCurrency":"USD"}}</script>` +
			`</head><body><main><h1>Trail Shoe</h1><p>A lightweight shoe for rocky trails.</p>` +
			`<div class="yotpo-main-widget" data-product-id="1"></div><div id="bv-reviews"></div>` +
			`<div class="searchspring-results"></div><div id="storemapper"></div></main></body></html>`,
		"not-found": `<!doctype html><html><head><title>404 Not Found</title></head><body><h1>Page not found</h1></body></html>`,
	}
	for _, id := range widgetAdapters {
		m := reg.byID[id]
		if m == nil {
			t.Fatalf("%s: adapter not registered", id)
		}
		m.ensureRoutes()
		var hr *DeclarativeHTMLRouteSpec
		for i := range m.HTMLRoutes {
			if m.HTMLRoutes[i].ID == id {
				hr = &m.HTMLRoutes[i]
			}
		}
		if hr == nil {
			t.Fatalf("%s: no htmlRoute with id %q", id, id)
		}
		if !isPureDataDSLV2HTMLRoute(*hr) {
			t.Fatalf("%s: htmlRoute is not a pure-data dsl_v2 route (mode=%q uses=%q)", id, hr.Mode, hr.Uses)
		}
		rawURL, _ := synthesizeMatchingURLForAdapter(m, hr.Match)
		for name, body := range bodies {
			ctx, rawParts, ok := newDSLV2HTMLTestContext(m, rawURL, body, "")
			if !ok {
				t.Fatalf("%s: unparseable URL %q", id, rawURL)
			}
			if res := executeDeclarativeHTMLRouteDeclHTML(m, *hr, ctx, rawParts); res != nil {
				t.Errorf("%s route emitted on %s body: title=%q markdown=%q", id, name, res.Title, strings.TrimSpace(res.Markdown))
			}
		}
	}
}
