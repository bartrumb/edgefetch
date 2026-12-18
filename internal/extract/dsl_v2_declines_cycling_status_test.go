package extract

import "testing"

// TestDSLV2CyclingAndStatusSpecsLeaveOtherPages gives each spec a good page of the same site or platform that holds nothing for it to
// read. The spec must leave such a page to the pipeline.
func TestDSLV2CyclingAndStatusSpecsLeaveOtherPages(t *testing.T) {
	for _, tc := range []struct{ adapter, name, url, page string }{
		{"arc-xp", "arc-page-without-article", "https://www.clickondetroit.com/news/2026/01/02/lumo-opens/",
			`<!doctype html><html><head><title>Weather</title><link href="/pf/resources/app.css"></head><body><h1>Weather</h1><p>Sunny.</p></body></html>`},
		{"outdoor-retail-specs", "help-page", "https://www.rei.com/product/500100/lumo-gravel-bike",
			`<!doctype html><html><head><title>Returns</title></head><body><main><h1>Returns</h1><p>Return anything within a year.</p></main></body></html>`},
		{"specialized", "product-page-without-facts", "https://www.specialized.com/gb/en/lumo-trail-comp/p/900123",
			`<!doctype html><html><head><title>Lumo Trail Comp</title></head><body><main><h1>Lumo Trail Comp</h1><p>Find a store.</p></main></body></html>`},
		{"trailforks-mtb-project", "page-without-trail", "https://www.mtbproject.com/trail/900200/lumo-ridge",
			`<!doctype html><html><head><title>About</title></head><body><h1>About us</h1></body></html>`},
		{"atlassian-statuspage", "article-about-statuspage", "https://status.example-cloud.com/",
			`<!doctype html><html><head><title>Blog</title></head><body><h1>Blog</h1><p>We moved our status page.</p></body></html>`},
		{"stackexchange-qa", "question-list", "https://bicycles.stackexchange.com/questions/900400/how-do-i-true-a-wheel",
			`<!doctype html><html><head><title>Questions</title></head><body><h1>All Questions</h1><div class="s-post-summary">x</div></body></html>`},
		{"status-page-pack", "link-to-a-status-page", "https://status.instatus.com/",
			`<!doctype html><html><head><title>A library</title></head><body><h1>A library</h1><p>Sponsored by <a href="https://betterstack.com">Better Stack</a>.</p></body></html>`},
		{"civicplus", "civicengage-page-without-lists", "https://www.gulfshoresal.gov/AgendaCenter",
			`<!doctype html><html><head><title>Parks • Lumo Town, CO • CivicEngage</title></head><body><div data-cpRole="x"><h1>Parks</h1><p>Open daily.</p></div></body></html>`},
		{"courseleaf", "program-page", "https://catalog.unc.edu/courses/csci/",
			`<!doctype html><html><head><title>Degree Requirements &lt; Lumo University</title><link rel="stylesheet" href="/css/courseleaf.css"></head><body><main id="contentarea"><h1>Degree Requirements</h1><p>Take 30 hours.</p></main></body></html>`},
		{"cpsc-ebike-battery", "other-standard", "https://www.ul.com/insights/lumo-battery-safety",
			`<!doctype html><html><head><title>Toaster Safety</title></head><body><main><h1>Toaster Safety</h1><p>UL 1026 covers household electric cooking appliances such as a toaster oven.</p></main></body></html>`},
		{"ebike-state-laws", "unknown-state", "https://www.bikeleague.org/state-law/colorado",
			`<!doctype html><html><head><title>State Laws</title></head><body><main><h1>State Laws</h1><div id="lab-state-content"></div></main></body></html>`},
	} {
		if r := ApplyAdapterDSLV2HTML(tc.adapter, tc.page, tc.url); r != nil {
			t.Errorf("%s reads %s: %q", tc.adapter, tc.name, r.Title)
		}
	}
}
