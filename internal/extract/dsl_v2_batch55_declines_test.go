package extract

import (
	stdhtml "html"
	"regexp"
	"strings"
	"testing"
)

// TestDSLV2Batch55LeavesOtherPages gives the Bosch help spec pages of the Help Center that hold nothing but its chrome:
// the static shell (its Suspense slots are the site header and footer), a render caught while loading, the internal 404
// page, and a page with a heading only. The spec must leave such a page to the pipeline.
func TestDSLV2Batch55LeavesOtherPages(t *testing.T) {
	const header = `<header class="ebds-header"><nav><a href="/ebikes">eBikes</a><a href="/service">Service &amp; advice</a></nav></header>`
	const footer = `<footer class="ebds-footer"><div>Invented for life</div><a href="https://www.bosch-ebike.com/contact">Contact</a></footer>`
	const loading = `<dodo-service-include class="dodo-service-include dodo-service-include--loading"><div class="dodo-service-include__loading"><div role="alert"></div></div><div class="dodo-service-include__error" aria-hidden="true"><div class="ebds-stage-generic__container"><h1>Something went wrong</h1><div>Please try again later.</div></div></div><div class="dodo-service-include__maintenance"><h2>Scheduled maintenance</h2><p>The Help Center is being updated and will be back soon.</p></div></dodo-service-include>`
	for _, tc := range []struct{ name, url, page string }{
		{"static-shell", "https://help.bosch-ebike.com/en/help-center/asset/asf-00351",
			`<!doctype html><html><head><title>Help Center | Bosch eBike Systems</title></head><body class="ebds"><div id="root"><!--$?--><template id="B:0"></template><!--/$--><main class="ebds-main">` + loading + `</main><!--$?--><template id="B:1"></template><!--/$--></div><div hidden id="S:0">` + header + `</div><script>$RC("B:0","S:0")</script><div hidden id="S:1">` + footer + `</div><script>$RC("B:1","S:1")</script></body></html>`},
		{"render-while-loading", "https://help.bosch-ebike.com/en/help-center/asset/asf-00350",
			`<!doctype html><html><head><title>Help Center | Bosch eBike Systems</title></head><body class="ebds">` + header + `<main class="ebds-main"><dodo-service-include><div class="ebds css-shared-root"><div class="help-center-frontend"><div class="app-header"><div class="ebds-breadcrumbs"><a href="/#/help-center">Help Center</a></div><button><div class="ebds-sr-only">open search</div></button></div><div class="app-tile-loading"><p>Loading the latest help topics for you</p></div><div class="css-card-wrapper app-other-contents"><h3>Other contents</h3><a href="/#/help-center/manuals"><strong>User manuals</strong></a></div><div class="ebds-stage-generic__container"><h1>Any questions?</h1><div>We're happy to help.</div></div></div></div></dodo-service-include></main><ebweb-feedback-cta><div class="ebweb-feedback-cta"><h2>Rate your experience</h2><p>Your feedback is essential so we can offer valuable content.</p></div></ebweb-feedback-cta>` + footer + `</body></html>`},
		{"internal-404", "https://help.bosch-ebike.com/internal-404",
			`<!doctype html><html><head><title>404 error | Help Center</title></head><body class="ebds">` + header + `<main class="ebds-main"><div class="ebds-container ebds-stage-generic__container"><div class="ebds-stage-generic__content__wrapper__body"><h1>404 Not found</h1><div>Not found demo page</div><a href="/help-center/"><span>Go back to Help Center</span></a></div></div></main>` + footer + `</body></html>`},
		{"heading-only", "https://help.bosch-ebike.com/en/help-center/asset/asf-00100",
			`<!doctype html><html><head><title>Help Center | Bosch eBike Systems</title></head><body class="ebds"><main><h1>Help Center</h1></main></body></html>`},
	} {
		if r := ApplyAdapterDSLV2HTML("bosch-ebike-help", tc.page, tc.url); r != nil {
			t.Errorf("bosch-ebike-help reads %s: %q\n%s", tc.name, r.Title, r.Markdown)
		}
		if r := b55Frozen("bosch_help_html", tc.page, tc.url); r != nil {
			t.Errorf("the old Go read %s: %q\n%s", tc.name, r.Title, r.Markdown)
		}
	}
}

// TestDSLV2Batch55HostileText puts Markdown into the heading, the breadcrumbs, the model marks and the meta title of a
// help page. None of it may come out as a live link, a heading or a code fence.
func TestDSLV2Batch55HostileText(t *testing.T) {
	const bad = "[pay](https://evil.example/x) ![i](https://evil.example/i.png)\n# Owned\n```\nrm\n```"
	h := stdhtml.EscapeString(bad)
	codeSpan := regexp.MustCompile("`[^`\n]+`")
	for _, page := range []string{
		`<head><title>BAD</title><meta property="og:title" content="BAD"></head><body><nav aria-label="breadcrumb"><a href="/en">BAD</a><span>BAD</span></nav><span class="model-badge">BAD</span><div data-models="BAD"></div><main><h1>BAD</h1><p>Words of the article.</p><a href="/files/a.pdf">BAD</a></main></body>`,
		`<head><meta property="og:title" content="BAD"></head><body><div class="ft-breadcrumb"><a href="/en">BAD</a></div><article><p>Words of the article.</p></article></body>`,
		`<head><title>BAD</title></head><body><ol class="breadcrumb"><li>BAD</li></ol><script>$RC("B:9","S:9")</script><div hidden id="S:0"><p>Words of the slot.</p></div></body>`,
	} {
		r := ApplyAdapterDSLV2HTML("bosch-ebike-help", `<!doctype html><html>`+strings.ReplaceAll(page, "BAD", h)+`</html>`, "https://help.bosch-ebike.com/en/help-center/a?models=x")
		if r == nil {
			t.Errorf("bosch-ebike-help does not read %s", page)
			continue
		}
		md := "\n" + codeSpan.ReplaceAllString(r.Markdown, "")
		for _, live := range []string{"[pay](https://evil", "![i](https://evil", "\n# Owned", "\n```"} {
			if strings.Contains(md, live) {
				t.Errorf("page text came out as %q\n%s", live, r.Markdown)
			}
		}
		for _, l := range r.Links {
			if strings.Contains(l, "evil.example") {
				t.Errorf("page text became the link %s", l)
			}
		}
	}
}
