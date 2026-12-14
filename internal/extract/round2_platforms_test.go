package extract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Fixtures in testdata/round2 are trimmed live responses captured on 2026-11-28 with a plain
// EdgeFetch UA, one request at a time, after checking robots.txt.

func round2Fixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "round2", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(raw)
}

func round2MustContain(t *testing.T, label, md string, needles ...string) {
	t.Helper()
	for _, n := range needles {
		if !strings.Contains(md, n) {
			t.Errorf("%s: markdown missing %q\n---\n%s", label, n, md)
		}
	}
}

type round2TwinCase struct {
	name         string
	reqURL       string
	fixture      string
	wantAdapter  string
	wantFetchURL string
	wantMethod   string
	wantRecords  int
	wantTitle    string
	needles      []string
}

func TestRound2JSONTwins(t *testing.T) {
	cases := []round2TwinCase{
		{
			name:        "dkan-metastore-list",
			reqURL:      "https://data.healthcare.gov/api/1/metastore/schemas/dataset/items?show-reference-ids=false",
			fixture:     "dkan_items.json",
			wantAdapter: "dkan",
			wantRecords: 3,
			wantTitle:   "data.healthcare.gov DKAN datasets",
			needles:     []string{"State Drug Utilization Data 1991", "`ae4d5347-5137-5f6c-b66c-3420fa0316d8`", "| csv |"},
		},
		{
			name:         "dkan-dataset-page",
			reqURL:       "https://data.healthcare.gov/dataset/ae4d5347-5137-5f6c-b66c-3420fa0316d8",
			wantAdapter:  "dkan",
			wantFetchURL: "https://data.healthcare.gov/api/1/metastore/schemas/dataset/items/ae4d5347-5137-5f6c-b66c-3420fa0316d8?show-reference-ids=false",
		},
		{
			name:        "dkan-datastore-query",
			reqURL:      "https://data.healthcare.gov/api/1/datastore/query/ae4d5347-5137-5f6c-b66c-3420fa0316d8/0?limit=3",
			fixture:     "dkan_query.json",
			wantAdapter: "dkan",
			wantRecords: 3,
			needles:     []string{"2476814 total", "| Utilization Type | State | NDC |", "| FFSU | AK | 00002010102 |", "00002032702"},
		},
		{
			name:         "opendatasoft-explore-page",
			reqURL:       "https://public.opendatasoft.com/explore/dataset/us-state-boundaries/",
			fixture:      "opendatasoft_dataset.json",
			wantAdapter:  "opendatasoft",
			wantFetchURL: "https://public.opendatasoft.com/api/explore/v2.1/catalog/datasets/us-state-boundaries",
			wantRecords:  1,
			wantTitle:    "US State Boundaries",
			needles:      []string{"`us-state-boundaries`", "Public domain", "| `arealand` |", "/records?limit=20"},
		},
		{
			name:        "opendatasoft-records",
			reqURL:      "https://public.opendatasoft.com/api/explore/v2.1/catalog/datasets/us-state-boundaries/records?limit=3&select=name,stusab,region,division",
			fixture:     "opendatasoft_records.json",
			wantAdapter: "opendatasoft",
			wantRecords: 3,
			needles:     []string{"56 total", "| name | stusab | region | division |", "| New Jersey | NJ | 1 | 2 |", "Louisiana"},
		},
		{
			name:         "taleo-searchjobs",
			reqURL:       "https://hdr.taleo.net/careersection/rest/jobboard/searchjobs?lang=en&portal=101430233&section=ex",
			fixture:      "taleo_searchjobs.json",
			wantAdapter:  "taleo-full",
			wantFetchURL: "https://hdr.taleo.net/careersection/rest/jobboard/searchjobs?lang=en&portal=101430233",
			wantMethod:   "POST",
			wantRecords:  5,
			needles:      []string{"2205 total", "Construction Project Manager", "Canada-British Columbia-Vancouver", "jobdetail.ftl?job=198266"},
		},
		{
			name:         "shopify-storefront",
			reqURL:       "https://henryrose.com/api/2025-07/graphql.json?handle=the-layering-collection",
			fixture:      "shopify_storefront_product.json",
			wantAdapter:  "shopify-storefront-graphql",
			wantFetchURL: "https://henryrose.com/api/2025-07/graphql.json",
			wantMethod:   "POST",
			wantRecords:  1,
			wantTitle:    "The Layering Collection",
			needles:      []string{"Henry Rose", "150.00 USD", "19009-18-006", "195.00 USD", "Minis + Gift Sets"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, ok := ResolveDeclarativeTwin(tc.reqURL)
			if !ok || m == nil {
				t.Fatalf("expected twin for %s", tc.reqURL)
			}
			if m.AdapterID != tc.wantAdapter {
				t.Fatalf("adapter = %q, want %q", m.AdapterID, tc.wantAdapter)
			}
			if tc.wantFetchURL != "" && m.FetchURL != tc.wantFetchURL {
				t.Fatalf("fetchURL = %q, want %q", m.FetchURL, tc.wantFetchURL)
			}
			if tc.wantMethod != "" && m.Method != tc.wantMethod {
				t.Fatalf("method = %q, want %q", m.Method, tc.wantMethod)
			}
			if tc.fixture == "" {
				return
			}
			doc, ok := m.Format(round2Fixture(t, tc.fixture))
			if !ok || doc == nil {
				t.Fatalf("Format returned no doc")
			}
			if len(doc.Records) != tc.wantRecords {
				t.Errorf("records = %d, want %d", len(doc.Records), tc.wantRecords)
			}
			if tc.wantTitle != "" && doc.Title != tc.wantTitle {
				t.Errorf("title = %q, want %q", doc.Title, tc.wantTitle)
			}
			round2MustContain(t, tc.name, doc.Markdown, tc.needles...)
		})
	}
}

func TestRound2ShopifyStorefrontRequestBody(t *testing.T) {
	m, ok := ResolveDeclarativeTwin("https://henryrose.com/api/2025-07/graphql.json?handle=the-layering-collection")
	if !ok {
		t.Fatal("expected twin")
	}
	if !strings.Contains(m.RequestBody, `product(handle: \"the-layering-collection\")`) {
		t.Fatalf("request body does not query the handle: %s", m.RequestBody)
	}
	if _, hasToken := m.Headers["X-Shopify-Storefront-Access-Token"]; hasToken {
		t.Fatal("storefront twin must stay tokenless")
	}
	// A GraphQL error payload must fall back instead of rendering an empty product.
	if doc, ok := m.Format(`{"errors":[{"message":"Throttled"}]}`); ok && doc != nil {
		t.Fatalf("expected nil doc on GraphQL error, got %q", doc.Markdown)
	}
	if doc, ok := m.Format(`{"data":{"shop":{"name":"X"},"product":null}}`); ok && doc != nil {
		t.Fatalf("expected nil doc for unknown handle, got %q", doc.Markdown)
	}
}

func TestRound2TaleoHeadersAndBody(t *testing.T) {
	m, ok := ResolveDeclarativeTwin("https://hdr.taleo.net/careersection/rest/jobboard/searchjobs?lang=en&portal=101430233")
	if !ok {
		t.Fatal("expected twin")
	}
	if m.Headers["tz"] == "" || !strings.Contains(m.RequestBody, `"pageNo":1`) {
		t.Fatalf("taleo twin missing tz header or body: %#v %s", m.Headers, m.RequestBody)
	}
	if _, ok := ResolveDeclarativeTwin("https://hdr.taleo.net/careersection/rest/jobboard/searchjobs?lang=en"); ok {
		t.Fatal("portal query param must be required")
	}
	if _, ok := ResolveDeclarativeTwin("https://example.com/careersection/rest/jobboard/searchjobs?portal=101430233"); ok {
		t.Fatal("taleo route must stay on *.taleo.net")
	}
}

type round2HTMLCase struct {
	name        string
	pageURL     string
	fixture     string
	wantID      string
	wantRecords int
	wantTitle   string
	needles     []string
}

func TestRound2HTMLAdapters(t *testing.T) {
	cases := []round2HTMLCase{
		{
			name: "civicplus-agendacenter", pageURL: "https://www.gulfshoresal.gov/AgendaCenter", fixture: "civicplus_agendacenter.html",
			wantID: "civicplus", wantRecords: 4, wantTitle: "Agenda Center — Gulf Shores, AL",
			needles: []string{"## City Council", "Regular Council Meeting Agenda - November 23, 2026",
				"https://www.gulfshoresal.gov/AgendaCenter/ViewFile/Agenda/_11232026-1183", "[Minutes](https://www.gulfshoresal.gov/AgendaCenter/ViewFile/Minutes/_11022026-1178)",
				"Nov 20, 2026 11:05 AM"},
		},
		{
			name: "courseleaf-dept", pageURL: "https://catalog.unc.edu/courses/comp/", fixture: "courseleaf_courses.html",
			wantID: "courseleaf", wantRecords: 3, wantTitle: "Computer Science (COMP)",
			needles: []string{"## COMP 50 — First-Year Seminar: Everyday Computing", "**Credits**: 3 Credits", "**Grading**: Letter grade",
				"Robotics with LEGO"},
		},
		{
			name: "chambermaster-category", pageURL: "https://business.fortworthchamber.com/list/category/apartments-25", fixture: "chambermaster_category.html",
			wantID: "chambermaster-growthzone", wantRecords: 3,
			needles: []string{"[The Harden at Public Market](https://business.fortworthchamber.com/list/member/the-harden-at-public-market-50786)",
				"1440 Henderson St., Fort Worth", "(817) 693-2800"},
		},
		{
			name: "chambermaster-member", pageURL: "https://business.fortworthchamber.com/list/member/the-harden-at-public-market-50786", fixture: "chambermaster_member.html",
			wantID: "chambermaster-growthzone", wantRecords: 1, wantTitle: "The Harden at Public Market",
			needles: []string{"**Categories**: Apartments", "**Phone**: (817) 693-2800", "https://thehardenatpublicmarket.com",
				"Monday through Thursday 9:00am", "## About"},
		},
		{
			name: "schema-recipe", pageURL: "https://www.budgetbytes.com/one-pot-creamy-cajun-chicken-pasta/", fixture: "schema_recipe.html",
			wantID: "schema-recipe", wantRecords: 1, wantTitle: "One Pot Cajun Chicken Pasta",
			needles: []string{"**Author**: Beth Moncel", "**Total Time**: 30 min", "## Ingredients", "2 tsp smoked paprika", "## Instructions", "1. ",
				"## Nutrition", "498 kcal", "**Rating**: 4.64"},
		},
		{
			name: "schema-event-series", pageURL: "https://neworleanscitypark.org/series/crescent-city-farmers-market-2/", fixture: "schema_event_series.html",
			wantID: "schema-event", wantRecords: 3,
			needles: []string{"| Event | Start | End | Venue | Address | Price |", "2026-11-29T08:00:00-06:00", "City Putt, New Orleans City Park",
				"33 Dreyfous Drive, New Orleans, LA, 70119, US"},
		},
		{
			name: "job-board-nexxt", pageURL: "https://www.nexxt.com/jobs/registered-nurse-rn-lebanon-oh-3496987559-job.html", fixture: "jobboard_nexxt_job.html",
			wantID: "job-boards-jsonld-pack", wantRecords: 1, wantTitle: "Registered Nurse (RN) — VitalCore Health Strategies",
			needles: []string{"**Location**: Lebanon, OH, 45036, US", "**Job ID**: 3496987559"},
		},
		{
			name: "job-board-reed", pageURL: "https://www.reed.co.uk/jobs/nurse-wca/57553089", fixture: "jobboard_reed_job.html",
			wantID: "job-boards-jsonld-pack", wantRecords: 1, wantTitle: "Nurse - WCA — Maximus",
			needles: []string{"**Salary**: GBP 38000–56000 per year", "FULL_TIME, PART_TIME", "**Apply By**: 2026-12-22"},
		},
		{
			name: "job-board-alljobs", pageURL: "https://www.alljobs.co.il/Search/UploadSingle.aspx?JobID=8822511", fixture: "jobboard_alljobs_job.html",
			wantID: "job-boards-jsonld-pack", wantRecords: 1,
			needles: []string{"Full Stack Developer", "**Job ID**: 8822511", ", IL"},
		},
		{
			name: "job-board-careerarc-malformed-jsonld", pageURL: "https://www.careerarc.com/job-listing/state-of-vermont-jobs-trooper-probationary-53326582",
			fixture: "jobboard_careerarc_job.html", wantID: "job-boards-jsonld-pack", wantRecords: 1, wantTitle: "Trooper - Probationary — State of Vermont",
			needles: []string{"Montpelier, VT, 05602, US", `Group "C" retirement`, "**Industry**: Government, Nonprofit, Education"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, ok := ApplyDeclarativeHTMLExtractor(round2Fixture(t, tc.fixture), tc.pageURL, "", nil)
			if !ok || out == nil {
				t.Fatalf("no adapter result for %s", tc.pageURL)
			}
			if out.ExtractorID != tc.wantID {
				t.Fatalf("extractorId = %q, want %q", out.ExtractorID, tc.wantID)
			}
			if len(out.Records) != tc.wantRecords {
				t.Errorf("records = %d, want %d", len(out.Records), tc.wantRecords)
			}
			if tc.wantTitle != "" && out.Title != tc.wantTitle {
				t.Errorf("title = %q, want %q", out.Title, tc.wantTitle)
			}
			round2MustContain(t, tc.name, out.Markdown, tc.needles...)
		})
	}
}

// schema-localbusiness is exercised at the mode level: its live sample (Chipotle, a Yext page)
// is owned by yext-locator when routed by host, which correctly takes priority.
func TestRound2SchemaLocalBusinessMode(t *testing.T) {
	out := runSchemaHTMLMode(t, "schema_localbusiness_html", round2Fixture(t, "schema_localbusiness.html"),
		"https://locations.chipotle.com/co/boulder/1650-28th-st", "")
	if out == nil {
		t.Fatal("expected LocalBusiness result")
	}
	if out.ExtractorID != "schema-localbusiness" || out.Title != "Chipotle Mexican Grill" {
		t.Fatalf("unexpected result %q %q", out.ExtractorID, out.Title)
	}
	round2MustContain(t, "localbusiness", out.Markdown, "**Type**: Restaurant", "1650 28th St, Boulder, CO, 80301, US",
		"**Phone**: +17204060500", "Mo,Tu,We,Th,Fr,Sa,Su 10:45-23:00", "## Amenities", "Free WiFi")
	// Universal mode on a custom domain also works.
	if runSchemaHTMLMode(t, "schema_localbusiness_html", round2Fixture(t, "schema_localbusiness.html"), "https://example-shop.com/stores/boulder", "") == nil {
		t.Fatal("expected universal match on any host")
	}
}

func TestRound2UniversalModesStayQuietOnUnrelatedPages(t *testing.T) {
	plain := `<!doctype html><html><head><title>Hello</title></head><body><main><h1>Hello</h1><p>Plain page with a catAgendaRow word and class="courseblock" text but no platform.</p></main></body></html>`
	article := `<!doctype html><html><head><title>News</title><script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":"NewsArticle","headline":"Council votes"},{"@type":"LocalBusiness","name":"Cafe","address":{"@type":"PostalAddress","streetAddress":"1 Main St"}}]}</script></head><body><p>x</p></body></html>`
	for _, mode := range []string{"civicplus_agenda_html", "courseleaf_courses_html", "chambermaster_html", "job_boards_jsonld_html"} {
		if out := Round2RunHTML(mode, plain, "https://example.com/page", ""); out != nil {
			t.Errorf("%s fired on a plain page: %q", mode, out.Markdown)
		}
	}
	for _, mode := range []string{"schema_event_html", "schema_localbusiness_html", "schema_recipe_html"} {
		if out := runSchemaHTMLMode(t, mode, plain, "https://example.com/page", ""); out != nil {
			t.Errorf("%s fired on a plain page: %q", mode, out.Markdown)
		}
	}
	if out := runSchemaHTMLMode(t, "schema_localbusiness_html", article, "https://example.com/news/1", ""); out != nil {
		t.Errorf("schema-localbusiness must not take over article pages: %q", out.Markdown)
	}
	// WAF/challenge shells never produce output.
	challenge := `<!doctype html><html><head><title>Just a moment...</title></head><body>cf-browser-verification catAgendaRow civicplus</body></html>`
	if out := ApplyAdapterDSLV2HTML("civicplus", challenge, "https://www.gulfshoresal.gov/AgendaCenter"); out != nil {
		t.Errorf("civicplus fired on a challenge page")
	}
}

func TestRound2RepairJSONQuotes(t *testing.T) {
	in := "{\"a\": \"Group \"C\" retirement\",\n \"b\": [\"x\"], \"c\": \"line1\nline2\"}"
	got := round2RepairJSONQuotes(in)
	if parseJSONValueSchemaGo(got) == nil {
		t.Fatalf("repaired JSON still invalid: %s", got)
	}
	if !strings.Contains(got, `Group \"C\" retirement`) {
		t.Fatalf("quotes not escaped: %s", got)
	}
	valid := `{"a":"b","c":[1,2,{"d":"e"}]}`
	if round2RepairJSONQuotes(valid) != valid {
		t.Fatalf("valid JSON must pass through unchanged")
	}
}

func TestSchemaRecipeDuration(t *testing.T) {
	for in, want := range map[string]string{"PT30M": "30 min", "PT1H30M": "1 hr 30 min", "P0DT0H20M": "20 min", "PT45S": "45 sec"} {
		page := `<html><head><title>Toast</title><script type="application/ld+json">{"@type":"Recipe","name":"Toast","totalTime":"` + in + `","recipeIngredient":["bread"],"recipeInstructions":"Toast it."}</script></head><body><h1>Toast</h1></body></html>`
		if out := ApplyAdapterDSLV2HTML("schema-recipe", page, "https://example.com/toast"); out == nil || !strings.Contains(out.Markdown, "**: "+want+"\n") {
			t.Errorf("duration %q must read %q, got %+v", in, want, out)
		}
	}
}

func TestRound2BOMPrefixedBodies(t *testing.T) {
	m, ok := ResolveDeclarativeTwin("https://public.opendatasoft.com/api/explore/v2.1/catalog/datasets/us-state-boundaries/records?limit=3")
	if !ok {
		t.Fatal("expected twin")
	}
	body := round2BOM + round2Fixture(t, "opendatasoft_records.json")
	if doc, ok := m.Format(body); !ok || doc == nil || len(doc.Records) != 3 {
		t.Fatalf("BOM-prefixed JSON must still format")
	}
	html := round2BOM + round2Fixture(t, "schema_recipe.html")
	if out := ApplyAdapterDSLV2HTML("schema-recipe", html, "https://www.budgetbytes.com/one-pot-creamy-cajun-chicken-pasta/"); out == nil {
		t.Fatal("BOM-prefixed HTML must still extract")
	}
	if round2BOM != "\xef\xbb\xbf" {
		t.Fatalf("round2BOM must be the UTF-8 BOM, got %q", round2BOM)
	}
}

func TestRound2LaserficheWebLink(t *testing.T) {
	doc, ok := ResolveDeclarativeTwin("https://cc-publicdocs.santa-ana.org/WebLink/DocView.aspx?id=82504&dbid=1&repo=Clerk")
	if !ok || doc.AdapterID != "laserfiche-weblink" {
		t.Fatalf("expected laserfiche twin, got %+v", doc)
	}
	if doc.FetchURL != "https://cc-publicdocs.santa-ana.org/WebLink/DocumentService.aspx/GetBasicDocumentInfo" || doc.Method != "POST" {
		t.Fatalf("unexpected fetch %s %s", doc.Method, doc.FetchURL)
	}
	if doc.RequestBody != `{"repoName":"Clerk","entryId":82504}` {
		t.Fatalf("unexpected body %s", doc.RequestBody)
	}
	for k := range doc.Headers {
		if strings.EqualFold(k, "cookie") {
			t.Fatal("laserfiche twin must never send cookies")
		}
	}
	out, ok := doc.Format(round2Fixture(t, "laserfiche_docinfo.json"))
	if !ok || out == nil || len(out.Records) != 1 || out.Title != "PUBLIC RECORDS - DRAFT ONLY" {
		t.Fatalf("doc format failed: %+v", out)
	}
	round2MustContain(t, "laserfiche-doc", out.Markdown, "**Folder Path**: Policies / PUBLIC RECORDS - DRAFT ONLY", "**Template**: City Clerk",
		"**Pages**: 5", "https://cc-publicdocs.santa-ana.org/WebLink/Browse.aspx?id=82479&repo=Clerk")
	// Wrong repository or unknown id: WebLink returns an all-null shell, which must fall back.
	if o, ok := doc.Format(`{"data":{"name":null,"id":82504,"metadata":null,"pageCount":0}}`); ok && o != nil {
		t.Fatal("null WebLink shell must not render")
	}

	folder, ok := ResolveDeclarativeTwin("https://cc-publicdocs.santa-ana.org/WebLink/Browse.aspx?id=82479&dbid=1&repo=Clerk")
	if !ok || folder.FetchURL != "https://cc-publicdocs.santa-ana.org/WebLink/FolderListingService.aspx/GetFolderListing2" {
		t.Fatalf("expected folder twin, got %+v", folder)
	}
	fout, ok := folder.Format(round2Fixture(t, "laserfiche_folder.json"))
	if !ok || fout == nil || len(fout.Records) != 4 || fout.Title != "Policies" {
		t.Fatalf("folder format failed: %+v", fout)
	}
	round2MustContain(t, "laserfiche-folder", fout.Markdown, "16 (showing 4)",
		"[Budget and Financial Policies_rev June 2017](https://cc-publicdocs.santa-ana.org/WebLink/DocView.aspx?id=95570&repo=Clerk)",
		"| Document | 5 | 8/3/2017 12:32:54 AM |", "City Clerk")

	// repo is required: without it the services answer with empty shells.
	if _, ok := ResolveDeclarativeTwin("https://cc-publicdocs.santa-ana.org/WebLink/DocView.aspx?id=82504&dbid=1"); ok {
		t.Fatal("DocView without repo must not resolve a twin")
	}
}

func TestRound2LaserficheMissingRepoError(t *testing.T) {
	page := round2Fixture(t, "laserfiche_cookie_error.html")
	out, ok := ApplyDeclarativeHTMLExtractor(page, "https://cc-publicdocs.santa-ana.org/WebLink/DocView.aspx?id=82504&dbid=1", "", nil)
	if !ok || out == nil || out.ExtractorID != "laserfiche-weblink" {
		t.Fatalf("expected laserfiche missing-repo error, got %+v", out)
	}
	round2MustContain(t, "missing-repo", out.Markdown, "missing `repo` parameter", "&repo=REPOSITORY_NAME", "`82504`")
	if len(out.Records) != 1 || out.Records[0]["error"] != "missing_repo_parameter" {
		t.Fatalf("expected a machine-readable error record, got %+v", out.Records)
	}
	// A URL that already has repo must not be answered with the error.
	if o := Round2RunHTML("laserfiche_missing_repo_html", page, "https://cc-publicdocs.santa-ana.org/WebLink/DocView.aspx?id=82504&repo=Clerk", ""); o != nil {
		t.Fatal("repo present: no missing-repo error")
	}
	// Other sites' cookie errors are not WebLink.
	other := `<html><head><title>Error</title></head><body><p>Cookies are not enabled.</p></body></html>`
	if o := Round2RunHTML("laserfiche_missing_repo_html", other, "https://example.com/x?id=1", ""); o != nil {
		t.Fatal("non-WebLink cookie page must not match")
	}
}

// Universal engines must never claim a host owned by a detect-only adapter (#195 ncaa-espn): that host's
// bounded JSON-LD fallback is its only extraction path, so a SportsEvent page there must not become schema-event.
func TestRound2UniversalEnginesSkipDetectOnlyHosts(t *testing.T) {
	page := `<!doctype html><html><head><title>Colorado vs. Utah</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"SportsEvent","name":"Colorado vs. Utah","startDate":"2026-11-28T19:00:00Z","location":{"@type":"Place","name":"Folsom Field","address":{"@type":"PostalAddress","addressLocality":"Boulder","addressRegion":"CO"}}}</script></head><body><p>Game</p></body></html>`
	if out, ok := ApplyDeclarativeHTMLExtractor(page, "https://www.espn.com/college-football/game/_/gameId/1", "", nil); ok && out != nil && out.ExtractorID == "schema-event" {
		t.Fatalf("schema-event claimed a detect-only ESPN page: %q", out.Markdown)
	}
	// The same page on a host no adapter claims still reaches the universal engine.
	out, ok := ApplyDeclarativeHTMLExtractor(page, "https://events.example.org/game/1", "", nil)
	if !ok || out == nil || out.ExtractorID != "schema-event" {
		t.Fatalf("schema-event should handle unclaimed hosts, got ok=%v out=%+v", ok, out)
	}
}
