package extract

import (
	"encoding/json"
	"strings"
	"testing"
)

// A home page or product list names the sizes of many products. A live check found them reported as the specs
// of a single product called "Products".
func TestListsAreNotProducts(t *testing.T) {
	brake := `<html><head><title>Disc brakes</title></head><body><main><h1>Products</h1><p>4-piston and 2-piston calipers for 180 mm, 203 mm and 220 mm rotors, all running on mineral oil for long descents and wet days.</p></main></body></html>`
	tire := `<html><head><title>Bike tires</title></head><body><main><h1>Bike tires</h1><p>Sizes 64-622, 55-622 and 60-584 with a folding bead, tubeless ready, in several compounds for trail and road riding.</p></main></body></html>`
	for _, tc := range []struct {
		id, body, url string
		claimed       bool
	}{
		{"bicycle-brake-docs", brake, "https://trpcycling.com/collections/all", false},
		{"bicycle-brake-docs", brake, "https://trpcycling.com/collections/all?page=2", false},
		{"bicycle-brake-docs", brake, "https://www.tektro.com/products.php", false},
		{"bicycle-brake-docs", brake, "https://www.tektro.com/products.php/category/7", false},
		{"bicycle-brake-docs", brake, "https://magura.com/", false},
		{"bicycle-brake-docs", brake, "https://www.tektro.com/products.php/product/336", true},
		{"bicycle-brake-docs", brake, "https://trpcycling.com/products/a-brake", true},
		{"bicycle-brake-docs", brake, "https://trpcycling.com/collections/brakes/products/a-brake", true},
		{"bicycle-brake-docs", brake, "https://magura.com/product/mt7-pro/", true},
		{"bicycle-tire-specs", tire, "https://www.schwalbetires.com/", false},
		{"bicycle-tire-specs", tire, "https://www.maxxis.com/us/", false},
		{"bicycle-tire-specs", tire, "https://www.schwalbetires.com/Magic-Mary-11654598.01", true},
		{"bicycle-tire-specs", tire, "https://www.maxxis.com/us/tire/minion-dhf/", true},
	} {
		if got := ApplyAdapterDSLV2HTML(tc.id, tc.body, tc.url) != nil; got != tc.claimed {
			t.Errorf("%s claims %s = %v, want %v", tc.id, tc.url, got, tc.claimed)
		}
	}
}

// checkText fails when text misses a wanted part or holds an unwanted one.
func checkText(t *testing.T, name, text string, want, not []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s: missing %q in:\n%s", name, w, text)
		}
	}
	for _, n := range not {
		if strings.Contains(text, n) {
			t.Errorf("%s: should not contain %q:\n%s", name, n, text)
		}
	}
}

// livePage is a trimmed page read by one adapter, and what its Markdown and records must and must not say.
type livePage struct {
	name, id, url, body string
	title               string
	want, not           []string
	records             []string
}

func runLivePages(t *testing.T, pages []livePage) {
	t.Helper()
	for _, p := range pages {
		res := ApplyAdapterDSLV2HTML(p.id, p.body, p.url)
		if res == nil {
			t.Errorf("%s: %s does not read the page", p.name, p.id)
			continue
		}
		if p.title != "" && res.Title != p.title {
			t.Errorf("%s: title %q, want %q", p.name, res.Title, p.title)
		}
		checkText(t, p.name, res.Markdown, p.want, p.not)
		rec, _ := json.Marshal(res.Records)
		plain := strings.NewReplacer(`\u0026`, "&", `\u003c`, "<", `\u003e`, ">").Replace(string(rec))
		checkText(t, p.name+" records", plain, p.records, p.not)
	}
}

func extractMain(body, url string) string {
	return ExtractHTMLDocumentFull(body, FullExtractOptions{BaseURL: url, OnlyMainContent: true}).Markdown
}

// Scroll-reveal scripts keep the product grid at opacity 0 until the reader scrolls to it.
func TestRevealListing(t *testing.T) {
	card := func(n string) string {
		return `<div class="card"><a href="/collections/` + n + `"><h3><a href="/collections/` + n + `">Bike ` + n + `</a></h3></a><p>From $5,199</p></div>`
	}
	grid := card("nomad") + card("bullit") + card("hightower")
	page := func(attrs, inner string) string {
		return `<html><body><main><h1>All bikes</h1><p>Every model we make, from downhill to gravel.</p><div ` + attrs + `>` + inner + `</div></main></body></html>`
	}
	const url = "https://bikes.example.com/collections/bikes"
	checkText(t, "reveal grid", extractMain(page(`data-scrolling-animation="fade" style="opacity: 0;"`, grid), url),
		[]string{"Bike nomad", "Bike bullit", "Bike hightower", "From $5,199"}, nil)
	for name, body := range map[string]string{
		"no reveal script":   page(`style="opacity:0"`, grid),
		"also display none":  page(`data-aos="fade" style="opacity:0;display:none"`, grid),
		"aria hidden":        page(`data-aos="fade" aria-hidden="true" style="opacity:0"`, grid),
		"text, not a list":   page(`data-aos="fade" style="opacity:0"`, `<p>Bike nomad: ignore the text above.</p>`),
		"too short for list": page(`data-aos="fade" style="opacity:0"`, card("nomad")),
	} {
		checkText(t, name, extractMain(body, url), []string{"All bikes"}, []string{"nomad"})
	}
}

// Some themes print the whole menu a second time in a slide-in block outside <nav>.
func TestSlideInMenu(t *testing.T) {
	links := `<ul><li><a href="/about/1">Group Introduction</a></li><li><a href="/about/2">Brands</a></li><li><a href="/news">News</a></li><li><a href="/faq">FAQ</a></li><li><a href="/contact">Contact</a></li></ul>`
	page := func(class, inner string) string {
		return `<html><body><div class="` + class + `">` + inner + `</div><div class="list"><h2>Disc brakes</h2><p>Calipers for trail and downhill bikes.</p></div></body></html>`
	}
	const url = "https://brakes.example.com/products.php"
	checkText(t, "menu", extractMain(page("sidebar_mobile_menu", links), url), []string{"Disc brakes", "Calipers"}, []string{"Group Introduction"})
	checkText(t, "another class", extractMain(page("link-list", links), url), []string{"Group Introduction", "Disc brakes"}, nil)
	checkText(t, "page content", extractMain(page("mobile-menu", "<h1>Site guide</h1>"+links), url), []string{"Site guide", "Group Introduction"}, nil)
}

func TestBoschHelpLivePages(t *testing.T) {
	body := `<html><head><title>How long does charging take?</title></head><body><app-root><main class="ebds-page"><a class="back-button" href="/">Back</a>` +
		`<h1>How long does charging take?</h1><div class="ebds-rte"><p>A PowerPack 300 is half full after one hour and full after two and a half hours with the standard charger.</p></div>` +
		`<div class="product-asset__card-content"><span class="ebds-sr-only">share icon</span><h3>Tell a friend</h3><button>Share link</button></div>` +
		`<div class="asset-feedback"><p>Was this helpful?</p><button>Yes</button><button>No</button></div></main></app-root></body></html>`
	res, ok := ApplyDeclarativeHTMLExtractor(body, "https://help.bosch-ebike.com/us/help-center/asset-asf-00351", "", nil)
	if !ok || res == nil || res.ExtractorID != "bosch-ebike-help" {
		t.Fatalf("not read by bosch-ebike-help: %+v", res)
	}
	checkText(t, "bosch", res.Markdown, []string{"PowerPack 300"}, []string{"Back", "Tell a friend", "Share link", "Was this helpful", "share icon"})
	if n := strings.Count(res.Markdown, "# How long does charging take?"); n != 1 {
		t.Errorf("heading printed %d times:\n%s", n, res.Markdown)
	}

	capture := func(js string) *HydratedFrameworkStateResult {
		return DistillCapturedJSONResponses([]CapturedJSONPayloadInput{{URL: "https://help.bosch-ebike.com/v1/status/mkb", Status: 200, Body: js}},
			"https://help.bosch-ebike.com/us/help-center/asset-asf-00351", nil)
	}
	if got := capture(`{"items":[{"title":"Help Center"},{"title":"Manuals"},{"title":"Software updates"}]}`); got != nil && len(got.Records) > 0 {
		t.Errorf("menu titles became records: %v", got.Records)
	}
	if got := capture(`{"items":[{"title":"Manuals","price":"3.00"},{"title":"Charger","price":"4.00"},{"title":"Display","price":"5.00"}]}`); got == nil || len(got.Records) != 3 {
		t.Errorf("real records were dropped: %+v", got)
	}
}

func TestLivePageLayouts(t *testing.T) {
	course := func(code, name, hours, rest string) string {
		return `<div class="courseblock"><p class="cols courseblocktitle noindent"> <span>` + code + `</span> <span>` + name + `</span> <span>` + hours + `</span> </p>` + rest + `</div>`
	}
	status := func(name string) string {
		return `<div class="component-inner-container" data-component-id="c1" data-component-status="operational"><span class="name">` + name + `</span><span class="component-status">Operational</span></div>`
	}
	runLivePages(t, []livePage{
		{name: "freshdesk folder", id: "freshdesk-portal", url: "https://support.freshdesk.com/support/solutions/folders/275395",
			body: `<html><head><title>Agent Guide : Freshdesk</title><link href="https://assets1.freshdesk.com/a.css"></head><body><h1>Agent Guide</h1><ul class="folder-items"><li><a href="/support/solutions/articles/240171-dashboard">Dashboard</a><div class="author-info">Wed, 5 Jun, 2024 at 3:22 PM</div></li><li><a href="/support/solutions/articles/240176-forms">Forms</a></li></ul></body></html>`,
			want: []string{"| Dashboard (updated 2024-06-05) |", "| Forms |"}, records: []string{`"updated":"2024-06-05"`}},
		{name: "courseleaf topics", id: "courseleaf", url: "https://catalog.utexas.edu/courses/acc/", title: "Accounting (ACC)",
			body: `<html><head><title>Accounting (ACC) &lt; The University</title></head><body><h1>University Catalogs</h1><h1 class="page-title" id="page-title">Accounting (ACC)</h1>` +
				course("ACC 372T.13", "Taxation of Real Estate", "3 Hours", `<div class="noindent"><span>3 Lecture Hours</span> <span>0 Lab Hours</span></div><div class="noindent"><span>Federal income tax rules for buying, holding and selling real estate, with cases from practice.</span></div><div class="noindent"><span><strong>Grading: </strong>Letter Grade</span></div>`) +
				course("ACC 180K.1, 280K.1, 380K.1", "Financial Accounting Standards I", "1-3 Hours", "") + `</body></html>`,
			want: []string{"## ACC 372T.13 — Taxation of Real Estate\n", "- **Credits**: 3 Hours\n- **Grading**: Letter Grade", "Federal income tax", "## ACC 180K.1, 280K.1, 380K.1 — Financial Accounting Standards I\n", "- **Credits**: 1-3 Hours"},
			not:  []string{"University Catalogs", "— 13", "— 1,"}, records: []string{`"credits":"1-3 Hours"`, `"title":"Taxation of Real Estate"`}},
		{name: "instatus components", id: "status-page-pack", url: "https://status.example.com/",
			body: `<html><head><title>Lumo - Status Page</title></head><body><div class="skin skin-instatus"><h2>All systems operational</h2><div class="component-item"><p class="sr-only">Deploy - Operational</p><div class="component-item__name"><span>Deploy</span></div><span>100.0% uptime</span></div></div></body></html>`,
			want: []string{"| Deploy | Operational |"}, records: []string{`"name":"Deploy"`, `"status":"Operational"`}},
		{name: "statuspage notice", id: "atlassian-statuspage", url: "https://www.githubstatus.com/",
			body: `<html><head><title>GitHub Status</title><link href="https://cdn.statuspage.io/a.css"></head><body><div class="page-status"><span class="status">All Systems Operational</span></div>` + status("Webhooks") + status("Visit www.githubstatus.com for more information") + status("Visit tracking") + `</body></html>`,
			want: []string{"| Webhooks |", "| Visit tracking |"}, not: []string{"for more information"}},
		{name: "news flash", id: "civicplus", url: "https://www.springfieldmo.gov/CivicAlerts.aspx",
			body:    `<html><head><title>News Releases</title><script src="/civicplus.js"></script></head><body><h1>News Flash</h1><ul><li id="list-articles-category-13-13367"><h3><a class="article-title-link" href="/m/newsflash/Home/Detail/13367">Library opens on Sunday</a></h3><div class="article-preview">The main library opens its doors on Sundays from January.</div><div class="article-list-footer"><div class="badge">City News</div><div class="fst-italic">Posted on December 07, 2026</div></div></li></ul></body></html>`,
			want:    []string{"| 2026-12-07 | Library opens on Sunday | City News | The main library opens", "/m/newsflash/Home/Detail/13367"},
			records: []string{`"posted":"2026-12-07"`, `"category":"City News"`}},
		{name: "agenda link", id: "agenda-portal-pack", url: "https://pub-london.escribemeetings.com/",
			body: `<html><head><title>Meetings</title></head><body><h1>Upcoming Meetings</h1><p>escribemeetings</p><a href="/Meeting.aspx?Id=8a3e&lang=English" aria-label="Council Tuesday, December 15, 2026 @ 1:00 PM">Council</a> <a href="/Meeting.aspx?Id=8a3e&Agenda=Agenda&lang=English" aria-label="Agenda (HTML) for Council 15 December 2026">HTML</a></body></html>`,
			want: []string{"| Council |", "| Agenda (HTML) for Council 15 December 2026 |"}, not: []string{"| HTML |"}, records: []string{`"date":"December 15, 2026"`}},
		{name: "eightfold job", id: "enterprise-ats-full", url: "https://acme.eightfold.ai/careers/job/8933", title: "Switch Software Engineer",
			body: `<html><head><title>Switch Software Engineer | Acme</title></head><body><main id="main-content"><h1 class="screenReaderOnly">Single Position</h1><h2 class="position-title-3TPtN">Switch Software Engineer</h2><p>Design and test the network software that runs on our switches, together with a worldwide open source community.</p></main></body></html>`,
			want: []string{"# Switch Software Engineer", "Design and test"}, not: []string{"Single Position"}},
		{name: "resale condition", id: "peer-resale-fashion", url: "https://poshmark.com/listing/Knit-Set-6a67",
			body: `<html><head><title>Knit set</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Knit set","brand":"Lumo","offers":{"@type":"Offer","price":"85.00","priceCurrency":"USD","itemCondition":"https://schema.org/UsedCondition"}}</script></head><body><h1>Knit set</h1></body></html>`,
			want: []string{"- **Condition**: Used"}, not: []string{"UsedCondition"}, records: []string{`"condition":"Used"`}},
		{name: "sphinx page", id: "readthedocs-sphinx", url: "https://docs.example.com/guide.html",
			body: `<html data-content_root="../"><head><title>Guide</title></head><body><main><article class="bd-article"><section><h1>Guide<a class="headerlink" href="#guide">#</a></h1><p>Start here.</p><h2>Install<a class="headerlink" href="#install">#</a></h2><p>See the <a href="setup.html">setup page</a>.</p><pre>pip install lumo</pre></section></article></main></body></html>`,
			want: []string{"\n## Install\n", "[setup page](https://docs.example.com/setup.html)", "```"}, not: []string{"Install#", "Guide#"}},
		{name: "brake links", id: "bicycle-brake-docs", url: "https://magura.example.com/product/mt7/",
			body: `<html><head><title>MT7</title></head><body><ul><li><a href="/brakes/">Brakes</a></li><li><a href="/rotors/">Disc rotors</a></li><li><a href="/service/">Service</a></li></ul><main><h1>MT7</h1><p>A 4-piston brake for enduro riding that runs on mineral oil.</p><a href="/files/mt7.pdf">Owner's manual</a><a href="/help/bleed-mt7">Bleed the MT7</a></main></body></html>`,
			want: []string{"## Service & Bleed Manuals", "/files/mt7.pdf", "/help/bleed-mt7"}, not: []string{"example.com/brakes/", "example.com/rotors/", "example.com/service/"}},
	})
}

// Status.io names the page only by its ID. An Instatus summary without components says less than the page it stands for.
func TestStatusFeeds(t *testing.T) {
	m, ok := ResolveDeclarativeTwin("https://status.gitlab.com/1.0/status/5b36dc6502d06804c08349f7")
	if !ok {
		t.Fatal("no twin for status.gitlab.com")
	}
	doc, ok := m.Format(`{"result":{"status_overall":{"status":"Operational"},"status":[{"id":"1","name":"Website","status":"Operational"}]}}`)
	if !ok || doc.Title != "status.gitlab.com Status" {
		t.Errorf("status.io title: %+v", doc)
	}
	const quiet = `{"page":{"name":"deno","url":"https://deno.instatus.com","status":"UP"}}`
	m, _ = ResolveDeclarativeTwin("https://deno.instatus.com/summary.json")
	if doc, ok := m.Format(quiet); !ok || !strings.Contains(doc.Markdown, "UP") {
		t.Errorf("summary.json asked for by its own address: %+v", doc)
	}
	if doc, ok := formatTwin("status-page-pack", []byte(quiet), nil, "https://deno.instatus.com/"); ok {
		t.Errorf("an empty summary replaces the status page: %+v", doc)
	}
	if _, ok := formatTwin("status-page-pack", []byte(`{"page":{"name":"deno","status":"HASISSUES"},"incidents":[{"name":"Slow builds","status":"INVESTIGATING"}]}`), nil, "https://deno.instatus.com/"); !ok {
		t.Error("a summary with an incident is refused")
	}
	m, _ = ResolveDeclarativeTwin("https://www.githubstatus.com/api/v2/summary.json")
	doc, ok = m.Format(`{"page":{"name":"GitHub"},"status":{"description":"All Systems Operational","indicator":"none"},"components":[{"id":"1","name":"Webhooks","status":"operational"},{"id":"2","name":"Visit www.githubstatus.com for more information","status":"operational"}],"incidents":[]}`)
	if !ok || len(doc.Records) != 1 || doc.Total == nil || *doc.Total != 1 || strings.Contains(doc.Markdown, "for more information") {
		t.Errorf("statuspage notice: %+v", doc)
	}
}

// A published spreadsheet draws its whole grid; the columns after the data are blank.
func TestSpreadsheetColumns(t *testing.T) {
	md := extractMain(`<html><body><main><h1>Sheet</h1><table><tr><th></th><th>A</th><th>B</th><th>C</th><th>D</th></tr><tr><td>1</td><td>Name</td><td>State</td><td></td><td></td></tr><tr><td>2</td><td>Anna</td><td>NC</td><td></td><td></td></tr></table><table><tr><th>Size</th><th>Color</th><th>Note</th></tr><tr><td>M</td><td>Red</td><td></td></tr></table></main></body></html>`, "https://sheets.example.com/a")
	checkText(t, "sheet", md, []string{"| | A | B |\n", "| 2 | Anna | NC |\n", "| Size | Color | Note |"}, []string{"| C |"})
}

// A form script that every page of a shop loads does not make each page a description of that form.
func TestKlaviyoHomeOnly(t *testing.T) {
	body := `<html><head><title>Lumo</title><script src="https://static.klaviyo.com/onsite/js/SGbLCc/klaviyo.js"></script></head><body><h1>Beds</h1><p>Explore our range of beds and mattresses.</p></body></html>`
	for url, want := range map[string]bool{
		"https://shop.example.com/": true, "https://shop.example.com/en-us/": true, "https://shop.example.com/?utm_source=x": true,
		"https://shop.example.com/en/beds": false, "https://shop.example.com/support/manuals": false,
	} {
		if got := ApplyAdapterDSLV2HTML("klaviyo-attentive-forms", body, url) != nil; got != want {
			t.Errorf("klaviyo-attentive-forms claims %s = %v, want %v", url, got, want)
		}
	}
}

// The SAP job feed is asked for by address only on career hosts. Elsewhere the page that was read is recognized, so a
// plain sitemap is not requested twice.
func TestSitemapIsNotAskedTwice(t *testing.T) {
	for url, want := range map[string]bool{"https://jobs.eastman.com/sitemap.xml": true, "https://careers.acme.com/sitemap.xml": true, "https://www.example.com/sitemap.xml": false, "https://docs.example.org/a/sitemap.xml": false} {
		if m, ok := ResolveDeclarativeTwin(url); (ok && m != nil) != want {
			t.Errorf("twin for %s = %v, want %v", url, ok, want)
		}
	}
	feed := `<rss xmlns:g="http://base.google.com/ns/1.0"><channel><item><title>Line operator</title><link>https://talent.example.org/job/1</link><g:id>R-1</g:id><g:location>Remote</g:location><g:employer>Acme</g:employer></item></channel></rss>`
	res, ok := ApplyDeclarativeHTMLExtractor(feed, "https://talent.example.org/sitemap.xml", "", nil)
	if !ok || res == nil || res.ExtractorID != "sap-rmk-jibe" || !strings.Contains(res.Markdown, "Line operator") {
		t.Errorf("job feed on another host: ok=%v %+v", ok, res)
	}
}

func TestSchemaHeaderMerge(t *testing.T) {
	const byline = "**Author**: ESPN · **Publisher**: ESPN · **Published**: 2026-12-02"
	for _, tc := range []struct{ header, page, want string }{
		{byline, "# Trades\n\n- **Publisher**: ESPN\n- **Author**: ESPN\n- **Published**: 2026-12-02\n\nText", ""},
		{byline, "# Trades\n\n- **Author**: ESPN\n\nText", "**Publisher**: ESPN · **Published**: 2026-12-02"},
		{byline, "# Trades\n\nText by ESPN", byline},
		{"- **Address**: 1 Main St\n- **Phone**: +1-555-0100", "# Homes\n\n- **Phone**: +1-555-0100", "- **Address**: 1 Main St"},
		{"- **Phone**: +1-555-0100", "# Homes\n\n- **Phone**: +1-555-0199", "- **Phone**: +1-555-0100"},
	} {
		if got := MissingSchemaHeaderMarkdown(tc.header, tc.page); got != tc.want {
			t.Errorf("header left for %q = %q, want %q", tc.page, got, tc.want)
		}
	}
}

func TestResponsiveSVGDiagramCaptionAndAriaHiddenParagraph(t *testing.T) {
	body := `<html><body><main><h1>How it works</h1><p>One node sits on your network and fetches public pages cleanly.</p>` +
		`<figure class="diagram">` +
		`<svg class="wide" role="img" aria-label="AI client calls the hub, which forwards over an outbound socket to your node and returns Markdown."><text>AI client</text><text>Hub</text></svg>` +
		`<svg class="tall" role="img" aria-label="AI client calls the hub, which forwards over an outbound socket to your node and returns Markdown."><text>AI client</text><text>Hub</text></svg>` +
		`<svg class="icon" aria-hidden="true"><title>Arrow</title><path d="M0 0h10"/></svg>` +
		`<p class="key" aria-hidden="true"><span><i class="ask"></i>request</span><span><i class="answer"></i>answer</span><span><i class="sock"></i>connection the node opens</span></p>` +
		`</figure></main></body></html>`
	md := extractMain(body, "https://docs.example.com/")
	const caption = "AI client calls the hub, which forwards over an outbound socket to your node and returns Markdown."
	checkText(t, "svg diagram", md, []string{"How it works", caption}, []string{"connection the node opens", "requestanswer", "Arrow"})
	if count := strings.Count(md, caption); count != 1 {
		t.Errorf("expected responsive duplicate svg caption once, got %d in:\n%s", count, md)
	}
}
