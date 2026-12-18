package extract

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestDSLV2RetailAndHelpSpecsLeaveOtherPages gives each spec a good page of the same site or platform that holds nothing for it to
// read, or the platform's own error page. The spec must leave such a page to the pipeline.
func TestDSLV2RetailAndHelpSpecsLeaveOtherPages(t *testing.T) {
	for _, tc := range []struct{ adapter, name, url, page string }{
		{"headless-commerce", "site-without-product", "https://shop.example.com/about",
			`<!doctype html><html><head><title>About</title></head><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"page":{"title":"About","cms":"commercetools"}}}}</script><main><h1>About us</h1><p>Since 1990.</p></main></body></html>`},
		{"legacy-cart", "help-page", "https://shop.example.com/returns",
			`<!doctype html><html><head><title>Returns</title><script src="/catalog/view/javascript/common.js"></script></head><body><div id="content"><h1>Returns</h1><p>Return anything within a year.</p></div></body></html>`},
		{"sfcc-demandware", "help-page", "https://shop.example.com/returns",
			`<!doctype html><html><head><title>Returns</title><link href="/on/demandware.static/x.css"></head><body><main><h1>Returns</h1><p>Return anything within a year.</p></main></body></html>`},
		{"costco-sams-club", "help-page", "https://www.costco.com/returns.html",
			`<!doctype html><html><head><title>Returns</title></head><body><main><h1>Returns</h1><p>Return anything.</p></main></body></html>`},
		{"schema-recipe", "article-about-a-recipe", "https://example.com/blog",
			`<!doctype html><html><head><title>Blog</title><script type="application/ld+json">{"@type":"Article","headline":"My recipe","about":"Recipe"}</script></head><body><h1>My recipe</h1></body></html>`},
		{"schema-software-app", "article", "https://example.com/blog",
			`<!doctype html><html><head><title>Blog</title><script type="application/ld+json">{"@type":"Article","headline":"SoftwareApplication markup"}</script></head><body><h1>SoftwareApplication markup</h1></body></html>`},
		{"freshdesk-portal", "missing-article", "https://lumo.freshdesk.com/support/solutions/articles/1",
			`<!doctype html><html><head><title>Page not found : Lumo</title></head><body><main><h1>Page not found</h1><p>The page you were looking for doesn't exist.</p><a href="/support/solutions">Help</a></main></body></html>`},
		{"helpscout-docs", "missing-article", "https://lumo.helpscoutdocs.com/article/1-x",
			`<!doctype html><html><head><title>404 Not Found - Lumo</title><link href="https://d3eto7onm69fcz.cloudfront.net/assets/stylesheets/launch.css"></head><body><section id="main-content"><h1>Oops!</h1><p>The page you're looking for can't be found.</p></section></body></html>`},
		{"intercom-help", "shop-with-a-chat-widget", "https://shop.example.com/",
			`<!doctype html><html><head><title>Lumo Shop</title><script src="https://widget.intercom.io/widget/x"></script></head><body><main><h1>Lumo Shop</h1><article><p>Bulbs and lamps for every room.</p></article></main></body></html>`},
		{"kb-platform-pack", "blog", "https://blog.example.com/helpjuice-review",
			`<!doctype html><html><head><title>Helpjuice review</title></head><body><article><h1>Helpjuice review</h1><p>We compared Helpjuice and KnowledgeOwl.</p></article></body></html>`},
		{"confluence-public", "sign-in-page", "https://lumo.atlassian.net/wiki/spaces/DOC",
			`<!doctype html><html><head><title>Log in with Atlassian account</title><meta name="ajs-page-id" content="1"></head><body><h1>Log in to continue</h1></body></html>`},
		{"hubspot-cms", "page-with-a-hubspot-file", "https://www.example.com/blog/x",
			`<!doctype html><html><head><title>Blog</title></head><body><article><h1>Blog</h1><img src="https://1.hubspotusercontent-na1.net/a.png"><p>Words of a site that only links a file.</p></article></body></html>`},
		{"servicenow-kb", "portal-shell", "https://support.servicenow.com/kb?id=kb_article_view&sysparm_article=KB1",
			`<!doctype html><html ng-app="sn.$sp"><head><title>Now Support Portal</title></head><body><sp-page-row></sp-page-row></body></html>`},
		{"salesforce-knowledge", "app-shell", "https://help.salesforce.com/s/articleView?id=1&type=1",
			`<!doctype html><html><head><title>Help And Training Community</title></head><body><div class="auraLoadingBox">Loading</div></body></html>`},
	} {
		if r := ApplyAdapterDSLV2HTML(tc.adapter, tc.page, tc.url); r != nil {
			t.Errorf("%s reads %s: %q\n%s", tc.adapter, tc.name, r.Title, r.Markdown)
		}
	}
}

// TestDSLV2RetailAndHelpSpecsHostileText puts Markdown into every text of the structured data. None of it may come out as a live
// link, a heading or a code fence. Fields that hold HTML (an article body, the text of an Intercom block) are not part of
// this: they can hold real links and headings, and go through the same converter as the page itself.
func TestDSLV2RetailAndHelpSpecsHostileText(t *testing.T) {
	const bad = "[pay](https://evil.example/x) ![i](https://evil.example/i.png)\n# Owned\n```\nrm\n```"
	q, _ := json.Marshal(bad)
	ld := func(s string) string {
		return `<!doctype html><html><head><title>Lumo</title><script type="application/ld+json">` + strings.ReplaceAll(s, "BAD", string(q)) + `</script></head><body><main><h1>Lumo</h1></main></body></html>`
	}
	next := func(s string) string {
		return `<!doctype html><html><head><title>Lumo | Lumo Help Center</title><script id="__NEXT_DATA__" type="application/json">` + strings.ReplaceAll(s, "BAD", string(q)) + `</script></head><body><div id="__next"></div></body></html>`
	}
	product := ld(`{"@type":"Product","name":BAD,"brand":{"name":BAD},"sku":"A1","category":BAD,"color":BAD,"description":BAD,"offers":{"@type":"Offer","price":"5.00","priceCurrency":"USD","availability":"https://schema.org/InStock"}}`)
	for _, tc := range []struct{ adapter, url, page string }{
		{"headless-commerce", "https://shop.example.com/products/a", strings.Replace(product, "<body>", `<body><img src="https://images.commercetools.com/a.png">`, 1)},
		{"legacy-cart", "https://shop.example.com/a_p_1.html", strings.Replace(product, "<body>", `<body><script src="/catalog/view/javascript/common.js"></script>`, 1)},
		{"sfcc-demandware", "https://shop.example.com/a.html", strings.Replace(product, "<body>", `<body><img src="/on/demandware.static/a.png">`, 1)},
		{"costco-sams-club", "https://www.costco.com/p/-/a/1", product},
		{"target", "https://www.target.com/p/a/-/A-1000000076", product},
		{"schema-recipe", "https://example.com/r", ld(`{"@type":"Recipe","name":BAD,"author":{"name":BAD},"description":BAD,"recipeIngredient":[BAD,"1 egg"],"recipeInstructions":[{"@type":"HowToSection","name":BAD,"itemListElement":[BAD,{"@type":"HowToStep","text":BAD}]}]}`)},
		{"schema-software-app", "https://example.com/s", ld(`{"@type":"SoftwareApplication","name":BAD,"author":{"name":BAD},"description":BAD,"operatingSystem":BAD,"applicationCategory":BAD,"offers":{"price":"0"}}`)},
		{"intercom-help", "https://help.example.com/en/articles/1-a", next(`{"props":{"pageProps":{"articleContent":{"articleId":"1","title":BAD,"description":BAD,"blocks":[{"type":"paragraph","text":"Words."}],"author":{"name":BAD}},"breadcrumbs":[{"name":BAD}],"helpCenterSite":{"customDomain":"help.example.com"}}}}`)},
		{"servicenow-kb", "https://support.servicenow.com/kb?id=kb_article_view&sysparm_article=KB1", ld(`{"@type":"TechArticle","headline":BAD,"articleBody":"<p>Words.</p>","author":{"name":BAD},"keywords":BAD}`)},
		{"salesforce-knowledge", "https://help.salesforce.com/s/articleView?id=1&type=1", ld(`{"@type":"TechArticle","headline":BAD,"articleBody":"<p>Words.</p>","author":{"name":BAD}}`)},
	} {
		r := ApplyAdapterDSLV2HTML(tc.adapter, tc.page, tc.url)
		if r == nil {
			t.Errorf("%s does not read its page", tc.adapter)
			continue
		}
		for _, live := range []string{"[pay](https://evil", "![i](https://evil", "\n# Owned", "\n```"} {
			if strings.Contains("\n"+r.Markdown, live) {
				t.Errorf("%s: page text came out as %q\n%s", tc.adapter, live, r.Markdown)
			}
		}
		for _, l := range r.Links {
			if strings.Contains(l, "evil.example") {
				t.Errorf("%s: page text became the link %s", tc.adapter, l)
			}
		}
	}
}
