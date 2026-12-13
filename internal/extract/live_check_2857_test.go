package extract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Trimmed copies of the real pages behind the defects of the v2.8.57 live check.

func liveCheck2857Page(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "livecheck2857", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func liveCheck2857Check(t *testing.T, name, md string, want, reject []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(md, w) {
			t.Errorf("%s: missing %q", name, w)
		}
	}
	for _, r := range reject {
		if strings.Contains(md, r) {
			t.Errorf("%s: must not contain %q", name, r)
		}
	}
	if t.Failed() {
		t.Logf("%s:\n%.4000s", name, md)
	}
}

func TestLiveCheck2857Twins(t *testing.T) {
	inline := func(body string) func(*testing.T) string { return func(*testing.T) string { return body } }
	file := func(name string) func(*testing.T) string {
		return func(t *testing.T) string { return liveCheck2857Page(t, name) }
	}
	for _, tc := range []struct {
		name, url    string
		body         func(*testing.T) string
		want, reject []string
	}{
		{
			name: "big-cartel links", url: "https://shop.bigcartel.com/products.json", body: file("bigcartel_products.json"),
			want:   []string{"| [RODA x Big Cartel Tee (Benefitting Craft Lake City)](https://shop.bigcartel.com/product/roda-tee) | - | 30.00 | In Stock |"},
			reject: []string{`\[`, `\(`},
		},
		{
			name: "big-cartel hostile name", url: "https://shop.bigcartel.com/products.json",
			body:   inline(`[{"id":1,"name":"a](https://evil.example/x) [b` + "`" + `","permalink":"p","url":"/product/p","status":"active","price":3.0,"options":[]}]`),
			want:   []string{"](https://shop.bigcartel.com/product/p) |"},
			reject: []string{"[a](https://evil.example", "a](https://evil.example"},
		},
		{
			name: "oracle-commerce search", url: "https://www.dollartree.com/ccstore/v1/search?Ntt=bag", body: file("oracle_search.json"),
			want:   []string{"# bag\n", "| GoodSense Trash Bags, 30-gal., 9-ct. Packs | `805937` | 1.50 |"},
			reject: []string{"\\`"},
		},
		{
			name: "chronicle RSS links", url: "https://jobs.chronicle.com/jobsrss/?countrycode=US", body: file("chronicle_rss.xml"),
			want: []string{
				"](https://jobs.chronicle.com/job/38076195/state-university-faculty-assistant-professor-of-industrial-engineering/?TrackID=10&utm_source=rss&utm_medium=feed&utm_campaign=general) |",
			},
			reject: []string{"…"},
		},
		{
			name: "eCFR ancestry", url: "https://www.ecfr.gov/api/versioner/v1/ancestry/2025-01-01/title-16.json?part=1512", body: file("ecfr_ancestry.json"),
			want:   []string{"| title | 16 | Title 16—Commercial Practices |", "| part | 1512 | Part 1512—Requirements for Bicycles |"},
			reject: []string{"Practices — Commercial"},
		},
		{
			name: "arcgis-hub epoch dates", url: "https://hub.arcgis.com/api/search/v1/collections/all/items?limit=3",
			body: inline(`{"type":"FeatureCollection","features":[{"id":"a1","type":"Feature","properties":{"id":"a1","title":"SBU_test2","owner":"SBU_dashboard_columbia","modified":1797203051000}}]}`),
			want: []string{"| SBU_test2 | SBU_dashboard_columbia | 2026-12-"},
		},
		{
			name: "cover art over https", url: "https://coverartarchive.org/release/76df3287-6cda-33eb-8e9a-044b5e15ffdd",
			body: inline(`{"release":"https://musicbrainz.org/release/76df3287-6cda-33eb-8e9a-044b5e15ffdd","images":[{"id":829521842,"types":["Front"],"front":true,"approved":true,"image":"http://coverartarchive.org/release/76df3287-6cda-33eb-8e9a-044b5e15ffdd/829521842.jpg"},{"id":2,"types":["Back"],"front":false,"approved":true,"image":"http://other.example/2.jpg"}]}`),
			want: []string{"| true | true | https://coverartarchive.org/release/76df3287-6cda-33eb-8e9a-044b5e15ffdd/829521842.jpg |"}, reject: []string{"http://"},
		},
		{
			name: "runsignup flags", url: "https://runsignup.com/Rest/races?format=json&events=T&page=1&results_per_page=2",
			body: inline(`{"races":[{"race":{"race_id":68640,"name":"Bacon & Bubbles","next_date":"06/12/2027","is_registration_open":"F","url":"https://runsignup.com/Race/MI/PortHuron/BaconandBubbles","address":{"city":"Port Huron","state":"MI"}}}]}`),
			want: []string{"- **Registration Open**: No"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, ok := FormatDeclarativeTwinByURL(tc.url, tc.body(t), tc.url)
			if !ok || doc == nil {
				t.Fatal("no output")
			}
			liveCheck2857Check(t, tc.name, doc.Markdown, tc.want, tc.reject)
		})
	}
}

func TestLiveCheck2857Pages(t *testing.T) {
	for _, tc := range []struct {
		name, file, url, id string // id "" = no site adapter may claim the page
		want, reject        []string
	}{
		{
			name: "employment type list in a string", file: "chronicle_job.html", id: "edu-job-boards",
			url:  "https://jobs.chronicle.com/job/38070836/director-of-occupational-therapy/",
			want: []string{"- **Employment Type**: FULL_TIME\n"}, reject: []string{`["FULL_TIME"]`},
		},
		{
			name: "medusa listing", file: "medusa_listing.html", url: "https://www.mattsleeps.com/en/beds",
			want:   []string{"Bedframe Calm", "Bedframe Flow - Round", "https://www.mattsleeps.com/en/bedframe/calm"},
			reject: []string{"14002", "7867694356973", "89.00", "matt-memory-pillow"},
		},
		{
			name: "square product page of a restaurant", file: "square_product.html", id: "square-online",
			url:    "https://www.pessosices.com/product/ice-cream-gelato/92",
			want:   []string{"# Ice Cream & Gelato", "Choose any flavor of our Homemade Ice Cream"},
			reject: []string{"Restaurant", "Price"},
		},
		{
			name: "governmentjobs home", file: "governmentjobs_home.html", url: "https://www.governmentjobs.com/",
			want: []string{"Find Your Career in the Public Sector"}, reject: []string{"**URL**"},
		},
		{
			name: "k12jobspot home", file: "k12jobspot_home.html", url: "https://www.k12jobspot.com/en",
			want: []string{"Spot your dream job in education"}, reject: []string{"**URL**"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := ExtractHTMLDocumentFull(liveCheck2857Page(t, tc.file), FullExtractOptions{BaseURL: tc.url, OnlyMainContent: true})
			if doc.ExtractorID != tc.id {
				t.Errorf("extractor = %q, want %q", doc.ExtractorID, tc.id)
			}
			if strings.Contains(doc.Title, "icon") {
				t.Errorf("title %q comes from an icon", doc.Title)
			}
			liveCheck2857Check(t, tc.name, doc.Markdown, tc.want, tc.reject)
		})
	}
	// The listing is a Medusa page by its markers, but has no product of its own.
	if got := ApplyAdapterDSLV2HTML("medusa", liveCheck2857Page(t, "medusa_listing.html"), "https://www.mattsleeps.com/en/beds"); got != nil {
		t.Errorf("medusa claims the listing:\n%s", got.Markdown)
	}
	// A posting at a job URL without JSON-LD is still read.
	page := `<html><head><title>Teacher</title></head><body><main><h1>Science Teacher</h1><p>Teaches biology and chemistry to grades nine to twelve.</p></main></body></html>`
	for _, u := range []string{"https://www.k12jobspot.com/en/job/123", "https://www.k12jobspot.com/?jobId=123"} {
		if got := ApplyAdapterDSLV2HTML("edu-job-boards", page, u); got == nil || !strings.Contains(got.Markdown, "# Science Teacher") {
			t.Errorf("edu-job-boards no longer reads the posting at %s", u)
		}
	}
}

func TestLiveCheck2857SmallFixes(t *testing.T) {
	long := strings.Repeat("word ", 40)
	sphinx := `<html data-content_root="./"><head><title>NumPy: the absolute basics for beginners — NumPy Manual</title></head><body><article class="bd-article"><h1>NumPy: the absolute basics for beginners<a class="headerlink" href="#x">#</a></h1><p>` + long + `</p></article></body></html>`
	if got := ApplyAdapterDSLV2HTML("readthedocs-sphinx", sphinx, "https://numpy.org/doc/stable/user/absolute_beginners.html"); got == nil || got.Title != "NumPy: the absolute basics for beginners" {
		t.Errorf("sphinx title: %+v", got)
	}
	rfc := `<html class="RFC"><head><title>RFC 9421: HTTP Message Signatures</title><meta content="xml2rfc 3.23.0" name="generator"></head><body class="xml2rfc"><div id="internal-metadata"><dl id="identifiers"><dt class="label-stream">Stream:</dt><dd class="stream">Internet Engineering Task Force (IETF)</dd><dt>Category:</dt><dd>Standards Track</dd></dl></div><h1 id="rfcnum">RFC 9421</h1><h1 id="title">HTTP Message Signatures</h1><section id="section-abstract"><h2 id="abstract">Abstract</h2><p>` + long + `</p></section></body></html>`
	_, md, _, ok := extractXML2RFCMarkdownGo(rfc, "https://datatracker.ietf.org/doc/html/rfc9421", "RFC 9421")
	if !ok || !strings.Contains(md, "**Stream**: Internet Engineering Task Force (IETF)") {
		t.Errorf("RFC metadata terms (ok=%v):\n%s", ok, md)
	}
	ftc := `<html><head><title>Banned Debt Collectors | Federal Trade Commission</title></head><body><main><h1>Legal Library: Banned Debt Collectors</h1><p>` + long + `</p><form><label>Matter Number</label><div>Include spaces in matter number if applicable. Ex</div></form></main></body></html>`
	if got := ApplyAdapterDSLV2HTML("ftc-cases", ftc, "https://www.ftc.gov/legal-library/browse/cases-proceedings/banned-debt-collectors"); got != nil && strings.Contains(got.Markdown, "Include spaces") && strings.Contains(got.Markdown, "Docket Number**") {
		t.Errorf("form help text as matter number:\n%s", got.Markdown)
	}
}
