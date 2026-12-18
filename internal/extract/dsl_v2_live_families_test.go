package extract

import (
	"strconv"
	"strings"
	"testing"
)

// The pages below are cut down from live pages that the migrated specs once read worse than the Go formatters did.

func requireLivePage(t *testing.T, id, page, url string, want, reject []string) *DeclarativePostFetchResult {
	t.Helper()
	res, _ := ApplyDeclarativeHTMLExtractor(page, url, "", nil)
	if res == nil || res.ExtractorID != id {
		t.Fatalf("want %s, got %+v", id, res)
	}
	for _, w := range want {
		if !strings.Contains(res.Markdown, w) {
			t.Errorf("missing %q in:\n%s", w, res.Markdown)
		}
	}
	for _, r := range reject {
		if strings.Contains(res.Markdown, r) {
			t.Errorf("unexpected %q in:\n%s", r, res.Markdown)
		}
	}
	return res
}

func TestLiveInvestorPageWithSearchOverlayHeading(t *testing.T) {
	page := `<html><head><title>Example Corp - Press Releases</title><meta property="og:site_name" content="Example Corp"></head><body>
<header><h1 class="title">Search</h1></header><h1>Press Releases</h1><div class="wd_newsfeed_releases">
<div class="wd_item"><div class="wd_title"><a href="/2026-12-03-Partnership">Example Corp Expands Partnership</a></div><div class="wd_date">Dec 3, 2026</div></div></div></body></html>`
	requireLivePage(t, "ir-portal-pack", page, "https://investor.example.com/press-releases",
		[]string{"# Example Corp - Press Releases", "[Example Corp Expands Partnership](https://investor.example.com/2026-12-03-Partnership)", "Dec 3, 2026"}, []string{"# Search"})
}

func TestNavigationHeadingStillRejectsUntitledShells(t *testing.T) {
	for name, head := range map[string]string{"no title": "", "generic title": "<title>Search</title>", "error title": "<title>Page not found</title>"} {
		page := "<html><head>" + head + `</head><body><h1>Search</h1><div class="wd_item"><div class="wd_title"><a href="/a">Some release title</a></div></div></body></html>`
		if res, _ := ApplyDeclarativeHTMLExtractor(page, "https://investor.example.com/press-releases", "", nil); res != nil && res.ExtractorID == "ir-portal-pack" {
			t.Errorf("%s: shell page must be refused:\n%s", name, res.Markdown)
		}
	}
}

func TestLiveMenuWithSectionsOnly(t *testing.T) {
	page := `<html><head><title>Example Grill</title><script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":"Menu","name":"Grill Menu","hasMenuSection":[
{"@type":"MenuSection","name":"Appetizers","url":"https://www.example.com/menu#appetizers"},
{"@type":"MenuSection","name":"Desserts"},
{"@type":"MenuSection","name":"Burgers","hasMenuItem":[{"@type":"MenuItem","name":"House Burger","offers":{"price":"12.50","priceCurrency":"USD"}}]}]}]}</script></head><body><h1>Menu</h1></body></html>`
	res := requireLivePage(t, "schema-menu", page, "https://www.example.com/menu",
		[]string{"- **House Burger** (USD 12.50)", "- [Appetizers](https://www.example.com/menu#appetizers)", "- Desserts"}, []string{"Burgers\n"})
	kinds := map[string]int{}
	for _, r := range res.Records {
		kinds[jsonScalarToString(r["kind"])]++
	}
	if len(res.Records) != 3 || kinds["MenuItem"] != 1 || kinds["MenuSection"] != 2 {
		t.Errorf("want 1 item and 2 sections, got %v", res.Records)
	}
}

func TestLiveCourseCatalogListsCourses(t *testing.T) {
	page := `<html><head><title>All Courses</title></head><body class="ic-app"><noscript><h1>You need to have JavaScript enabled in order to access this site.</h1></noscript>
<div id="content" class="ic-Layout-contentMain"><h1>All Courses</h1><ul id="course_summaries">
<li class="course_summary"><h3><a href="/courses/694">15.062 Data Mining</a></h3><p></p></li>
<li class="course_summary"><h3><a href="/courses/745">15.385 Innovating for Impact</a></h3><p>Do you have a business idea that could make the world better?</p></li></ul></div></body></html>`
	requireLivePage(t, "canvas-public-courses", page, "https://school.instructure.com/search/all_courses",
		[]string{"# All Courses", "- [15.062 Data Mining](https://school.instructure.com/courses/694)", "15.385 Innovating for Impact", "business idea"}, []string{"JavaScript enabled"})
}

func TestLiveAgentPhoneFromSecondEntry(t *testing.T) {
	page := `<html><head><title>Example Realty</title><script type="application/ld+json">[{"@type":"Organization","name":"Example Realty","url":"https://www.example.com/"},{"@type":"RealEstateAgent","name":"Example Realty","telephone":"+1-555-010-0199"}]</script></head><body><div id="idx-main"></div></body></html>`
	res := requireLivePage(t, "idx-broker-showcase", page, "https://www.example.com/", []string{"- **Phone**: +1-555-010-0199"}, nil)
	if len(res.Records) != 1 || jsonScalarToString(res.Records[0]["telephone"]) != "+1-555-010-0199" {
		t.Errorf("the brokerage record must carry the phone number, got %v", res.Records)
	}
}

func TestLiveMapTotalAtReaderLimit(t *testing.T) {
	kml := func(n int) string {
		var b strings.Builder
		b.WriteString(`<?xml version="1.0"?><kml><Document><name>Hydrants</name>`)
		for i := range n {
			b.WriteString("<Placemark><name>P" + strconv.Itoa(i) + "</name><Point><coordinates>15.4,53.1</coordinates></Point></Placemark>")
		}
		return b.String() + "</Document></kml>"
	}
	tw, ok := ResolveDeclarativeTwin("https://www.google.com/maps/d/viewer?mid=1aBcDeFgHiJkLmNoPqRsTuVwXyZ12345")
	if !ok || tw == nil {
		t.Fatal("no twin for the map URL")
	}
	for n, want := range map[int]string{3: "- **Total Placemarks**: 3\n", 1225: "- **Total Placemarks**: 1,000 or more\n"} {
		doc, ok := tw.Format(kml(n))
		if !ok || doc == nil {
			t.Fatalf("%d placemarks: no document", n)
		}
		md := doc.Markdown
		if !strings.Contains(md, want) || strings.Count(md, "Total Placemarks") != 1 {
			t.Errorf("%d placemarks: want %q in:\n%.300s", n, want, md)
		}
	}
}

func TestLiveBikePageKeepsTextBesideTables(t *testing.T) {
	page := `<html><head><title>Example Trail Bike</title><meta name="description" content="A long-travel bike."></head><body><main><h1>Example Trail Bike</h1>
<table><tr><th>Geometry</th><th>S</th><th>M</th></tr><tr><td>Reach</td><td>430</td><td>455</td></tr><tr><td>Stack</td><td>620</td><td>629</td></tr><tr><td>Head Tube Angle</td><td>64</td><td>64</td></tr></table>
<h2>Warranty</h2><p>The frame is covered by a lifetime warranty to the original owner.</p></main></body></html>`
	requireLivePage(t, "mtb-geometry-brands", page, "https://revelbikes.com/products/example-trail-bike",
		[]string{"| Reach | 430 | 455 |", "## Page Details", "## Warranty", "lifetime warranty to the original owner"}, nil)
	res, _ := ApplyDeclarativeHTMLExtractor(page, "https://revelbikes.com/products/example-trail-bike", "", nil)
	if n := strings.Count(res.Markdown, "Reach"); n != 1 {
		t.Errorf("the geometry table must appear once, got %d:\n%s", n, res.Markdown)
	}
}
