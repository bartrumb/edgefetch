package extract

import (
	"strings"
	"testing"
)

// companionNoOpHTMLRoutes maps each companion adapter to the legacy no-op HTML mode its htmlRoute used before DSL v2
// batch 3. The legacy mode returned nil for every page (runCompanionNoOpHTML), so a page on those hosts fell through
// to the twin upgrades and the primary storefront / generic extractors. The dslV2 route must do the same.
var companionNoOpHTMLRoutes = map[string]string{
	"aem":                  "aem_html",
	"algolia":              "algolia_html",
	"bazaarvoice":          "bazaarvoice_html",
	"bloomreach-discovery": "bloomreach_discovery_html",
	"constructor-io":       "constructor_io_html",
	"coveo":                "coveo_html",
	"dealer-locator-pack":  "dealer_locator_pack_html",
	"judge-me":             "judgeme_html",
	"klevu":                "klevu_html",
	"okendo":               "okendo_html",
	"powerreviews":         "powerreviews_html",
	"rebuy-searchanise":    "rebuy_searchanise_html",
	"searchspring":         "searchspring_html",
	"shopify-filter-apps":  "shopify_filter_apps_html",
	"small-search":         "small_search_html",
	"stamped-loox-junip":   "stamped_loox_junip_html",
	"stockist":             "stockist_html",
	"storemapper":          "storemapper_html",
	"storerocket":          "storerocket_html",
	"yext-locator":         "yext_locator_html",
	"yotpo":                "yotpo_html",
}

// TestDSLV2CompanionNoOpHTMLRoutes: each companion htmlRoute is a pure-data dslV2 route that never emits, on any
// body, exactly like the legacy no-op mode it replaced; the legacy mode name stays compiled in and is still a no-op.
func TestDSLV2CompanionNoOpHTMLRoutes(t *testing.T) {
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
	for id, mode := range companionNoOpHTMLRoutes {
		m := reg.byID[id]
		if m == nil {
			t.Fatalf("%s: adapter not registered", id)
		}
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
		if !IsCompiledInFormatterID("legacy/" + mode) {
			t.Errorf("%s: legacy/%s is no longer compiled in; packs that name it would be rejected", id, mode)
		}
		legacy := DeclarativeHTMLRouteSpec{ID: hr.ID, Match: hr.Match, Uses: "legacy/" + mode}
		rawURL, _ := synthesizeMatchingURLForAdapter(m, hr.Match)
		for name, body := range bodies {
			for label, route := range map[string]DeclarativeHTMLRouteSpec{"dslV2": *hr, "legacy": legacy} {
				ctx, rawParts, ok := newDSLV2HTMLTestContext(m, rawURL, body, "")
				if !ok {
					t.Fatalf("%s: unparseable URL %q", id, rawURL)
				}
				if res := executeDeclarativeHTMLRouteDeclHTML(m, route, ctx, rawParts); res != nil {
					t.Errorf("%s %s route emitted on %s body: title=%q markdown=%q", id, label, name, res.Title, strings.TrimSpace(res.Markdown))
				}
			}
		}
	}
}
