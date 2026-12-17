package extract

import (
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func wave3JobsTestResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func wave3JobsTestMatchHTMLRoute(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (string, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	for _, hr := range m.HTMLRoutes {
		if _, ok := matchDeclarativeRoute(hr.Match, u, host, rawParts); ok {
			mode := hr.EffectiveMode()
			for legacy, id := range wave3JobsDSLV2HTMLModes {
				if mode == "dsl_v2" && id == m.ID {
					mode = legacy // a migrated route still answers to its legacy name
				}
			}
			return mode, true
		}
	}
	return "", false
}

func wave3JobsDecodeFormattedDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("failed to unmarshal DeclarativeFormattedDoc JSON: %v\nraw=%s", err, raw)
	}
	return &doc
}

func wave3JobsDecodeHTMLResult(t *testing.T, raw string) *DeclarativePostFetchResult {
	t.Helper()
	var res DeclarativePostFetchResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("failed to unmarshal DeclarativePostFetchResult JSON: %v\nraw=%s", err, raw)
	}
	return &res
}

func TestWave3JobsPublicDispatchModePredicatesAndLazyRegistration(t *testing.T) {
	jsonModes := []string{
		"neogov_json",
		"bullhorn_joborder_json",
		"staffing_ats_json",
		"manatal_jobs_json",
		"smb_ats_json",
	}
	for _, m := range jsonModes {
		if !IsWave3JobsPublicJSONMode(m) {
			t.Fatalf("IsWave3JobsPublicJSONMode(%q) = false, want true", m)
		}
	}
	if IsWave3JobsPublicJSONMode("unknown_cat_c_json") {
		t.Fatalf("IsWave3JobsPublicJSONMode(unknown_cat_c_json) = true, want false")
	}

	htmlModes := []string{
		"neogov_html",
		"bullhorn_portal_html",
		"taleo_full_html",
		"paradox_olivia_html",
		"staffing_ats_pack_html",
		"smb_ats_full_html",
		"edu_job_boards_html",
		"healthcare_careers_html",
	}
	for _, m := range htmlModes {
		if !IsWave3JobsPublicHTMLMode(m) {
			t.Fatalf("IsWave3JobsPublicHTMLMode(%q) = false, want true", m)
		}
		if getExternalHTMLModeLazy(m) == nil {
			t.Fatalf("RegisterExternalHTMLModeLazy missing mode %q", m)
		}
	}
	if IsWave3JobsPublicHTMLMode("unknown_cat_c_html") {
		t.Fatalf("IsWave3JobsPublicHTMLMode(unknown_cat_c_html) = true, want false")
	}
}

func TestWave3JobsPublicManifestsParseAndSapExclusions(t *testing.T) {
	slugs := []string{
		"neogov",
		"bullhorn-career-portal",
		"taleo-full",
		"paradox-olivia",
		"staffing-ats-pack",
		"smb-ats-full",
		"edu-job-boards",
		"healthcare-careers",
	}

	parsed := make(map[string]*DeclarativeAdapterManifest, len(slugs))
	for _, slug := range slugs {
		raw, err := os.ReadFile(resolveManifestPath(slug))
		if err != nil {
			t.Fatalf("failed reading %s.yaml: %v", slug, err)
		}
		m, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml) failed: %v", slug, err)
		}
		if m.ID != slug {
			t.Fatalf("%s.yaml ID=%q, want %q", slug, m.ID, slug)
		}
		if m.Category != "jobs" {
			t.Fatalf("%s.yaml category=%q, want jobs", slug, m.Category)
		}
		for _, d := range m.Domains {
			dl := strings.ToLower(strings.TrimSpace(d))
			if strings.HasPrefix(dl, "careers.") && strings.HasSuffix(dl, ".com") {
				t.Fatalf("%s.yaml must NEVER claim careers.<x>.com domain %q (sap-rmk-jibe collision)", slug, d)
			}
		}
		parsed[slug] = m
	}

	// Verify sap-rmk-jibe.yaml excludes the exact jobs.*.com hosts claimed by Cat C manifests on all routes & htmlRoutes
	sapRaw, err := os.ReadFile(resolveManifestPath("sap-rmk-jibe"))
	if err != nil {
		t.Fatalf("failed reading sap-rmk-jibe.yaml: %v", err)
	}
	sap, err := ParseDeclarativeYAMLManifest(sapRaw)
	if err != nil {
		t.Fatalf("ParseDeclarativeYAMLManifest(sap-rmk-jibe.yaml) failed: %v", err)
	}
	requiredExcluded := []string{"jobs.mchire.com", "jobs.crelate.com", "jobs.manatal.com", "jobs.chronicle.com"}
	for idx, r := range sap.Routes {
		exSet := make(map[string]bool)
		for _, eh := range r.Match.ExcludeHosts {
			exSet[eh] = true
		}
		for _, req := range requiredExcluded {
			if !exSet[req] {
				t.Fatalf("sap-rmk-jibe.yaml routes[%d].match.excludeHosts missing %q", idx, req)
			}
		}
	}
	for idx, hr := range sap.HTMLRoutes {
		exSet := make(map[string]bool)
		for _, eh := range hr.Match.ExcludeHosts {
			exSet[eh] = true
		}
		for _, req := range requiredExcluded {
			if !exSet[req] {
				t.Fatalf("sap-rmk-jibe.yaml htmlRoutes[%d].match.excludeHosts missing %q", idx, req)
			}
		}
	}

	// #226 neogov: strict_robots: true + RSS twin + HTML route
	neo := parsed["neogov"]
	if !neo.StrictRobots {
		t.Fatalf("neogov must set strict_robots: true")
	}
	if tm, ok := wave3JobsTestResolveManifest(t, neo, "https://www.governmentjobs.com/careers/lacounty/rss"); !ok || tm.Kind != "text" || tm.route.Extract.XML == nil {
		t.Fatalf("neogov RSS twin mismatch: ok=%v tm=%+v", ok, tm)
	}
	if mode, ok := wave3JobsTestMatchHTMLRoute(t, neo, "https://www.schooljobs.com/careers/lausd"); !ok || mode != "neogov_html" {
		t.Fatalf("neogov HTML route mismatch: ok=%v mode=%q", ok, mode)
	}

	// #227 bullhorn-career-portal
	bh := parsed["bullhorn-career-portal"]
	if !bh.UniversalEngine {
		t.Fatalf("bullhorn-career-portal must set universalEngine: true")
	}
	if tm, ok := wave3JobsTestResolveManifest(t, bh, "https://public-rest33.bullhornstaffing.com/rest-services/sample/search/JobOrder?query=(isOpen:1)"); !ok || tm.route.DSLV2 == nil || tm.ExtractMode() != "" {
		t.Fatalf("bullhorn twin must be pure-data dslV2: ok=%v tm=%+v", ok, tm)
	}

	// #228 taleo-full: searchjobs POST twin (requiring portal, pure-data DSL v2) + FTL HTML
	tal := parsed["taleo-full"]
	if !tal.UniversalEngine {
		t.Fatalf("taleo-full must set universalEngine: true")
	}
	if tm, ok := wave3JobsTestResolveManifest(t, tal, "https://chicago.taleo.net/careersection/rest/jobboard/searchjobs?lang=en&portal=101430233"); !ok || tm.Method != "POST" || tm.route.DSLV2 == nil {
		t.Fatalf("taleo POST searchjobs twin mismatch: ok=%v tm=%+v", ok, tm)
	}
	if mode, ok := wave3JobsTestMatchHTMLRoute(t, tal, "https://chicago.taleo.net/careersection/100/jobsearch.ftl"); !ok || mode != "taleo_full_html" {
		t.Fatalf("taleo FTL HTML route mismatch: ok=%v mode=%q", ok, mode)
	}

	// #229 paradox-olivia: universalEngine: true
	po := parsed["paradox-olivia"]
	if !po.UniversalEngine {
		t.Fatalf("paradox-olivia must set universalEngine: true")
	}

	// #230 staffing-ats-pack: Crelate RSS + JSON + HTML
	stf := parsed["staffing-ats-pack"]
	if tm, ok := wave3JobsTestResolveManifest(t, stf, "https://jobs.crelate.com/portal/promotive/rss"); !ok || tm.Kind != "text" {
		t.Fatalf("crelate RSS twin mismatch: ok=%v", ok)
	}

	// #231 smb-ats-full: Manatal API + jobs.manatal.com upgrade
	smb := parsed["smb-ats-full"]
	if tm, ok := wave3JobsTestResolveManifest(t, smb, "https://api.manatal.com/open/v3/career-page/manatal/jobs/"); !ok || tm.route.DSLV2 == nil || tm.ExtractMode() != "" {
		t.Fatalf("manatal API twin must be pure-data dslV2: ok=%v", ok)
	}
	if tm, ok := wave3JobsTestResolveManifest(t, smb, "https://jobs.manatal.com/manatal"); !ok || tm.FetchURL != "https://api.manatal.com/open/v3/career-page/manatal/jobs/" {
		t.Fatalf("jobs.manatal.com twin upgrade mismatch: ok=%v tm=%+v", ok, tm)
	}

	// #232 edu-job-boards: Chronicle RSS
	edu := parsed["edu-job-boards"]
	if tm, ok := wave3JobsTestResolveManifest(t, edu, "https://jobs.chronicle.com/jobsrss/?countrycode=US"); !ok || tm.Kind != "text" {
		t.Fatalf("chronicle RSS twin mismatch: ok=%v", ok)
	}

	// #233 healthcare-careers: excludes careers.symplr.com + universalEngine: true
	hc := parsed["healthcare-careers"]
	if !hc.UniversalEngine {
		t.Fatalf("healthcare-careers must set universalEngine: true")
	}
	if _, ok := wave3JobsTestMatchHTMLRoute(t, hc, "https://careers.symplr.com/jobs"); ok {
		t.Fatalf("healthcare-careers must exclude careers.symplr.com")
	}
	if mode, ok := wave3JobsTestMatchHTMLRoute(t, hc, "https://pm.healthcaresource.com/CS/midwesthealth"); !ok || mode != "healthcare_careers_html" {
		t.Fatalf("healthcare-careers HTML route mismatch: ok=%v mode=%q", ok, mode)
	}
}

func TestWave3JobsPublicJSONAndHTMLPositiveAndNegatives(t *testing.T) {
	// #227 Bullhorn: valid + errors.badCorpToken + empty data
	bhPayload := `{"total":1,"start":0,"count":1,"data":[{"id":10421,"title":"Registered Nurse - ICU","employmentType":"Contract","publishedCategory":{"name":"Healthcare"},"address":{"city":"Denver","state":"CO","countryName":"United States"},"dateLastPublished":1795132800000}]}`
	if raw, ok := FormatWave3JobsPublicJSONMode("bullhorn_joborder_json", []byte(bhPayload), map[string]string{"cluster": "public-rest33"}, "https://public-rest33.bullhornstaffing.com/rest-services/sample/search/JobOrder"); !ok {
		t.Fatalf("bullhorn_joborder_json positive failed")
	} else {
		doc := wave3JobsDecodeFormattedDoc(t, raw)
		if !strings.Contains(doc.Markdown, "Registered Nurse - ICU") || !strings.Contains(doc.Markdown, "Denver, CO, United States") {
			t.Fatalf("bullhorn_joborder_json unexpected markdown: %s", doc.Markdown)
		}
	}
	if _, ok := FormatWave3JobsPublicJSONMode("bullhorn_joborder_json", []byte(`{"errorMessageKey":"errors.badCorpToken","errorMessage":"Invalid corpToken","errorCode":400}`), nil, "https://public-rest33.bullhornstaffing.com/rest-services/bad/search/JobOrder"); ok {
		t.Fatalf("bullhorn_joborder_json must reject errors.badCorpToken")
	}
	if _, ok := FormatWave3JobsPublicJSONMode("bullhorn_joborder_json", []byte(`{"total":0,"data":[]}`), nil, "https://public-rest33.bullhornstaffing.com/rest-services/sample/search/JobOrder"); ok {
		t.Fatalf("bullhorn_joborder_json must reject empty data array")
	}

	// #228 Taleo searchjobs JSON (via pure-data DSL v2 twin manifest) + jobdetail.ftl HTML
	talRawManifest, err := os.ReadFile(resolveManifestPath("taleo-full"))
	if err != nil {
		t.Fatalf("reading taleo-full.yaml: %v", err)
	}
	talManifest, err := ParseDeclarativeYAMLManifest(talRawManifest)
	if err != nil {
		t.Fatalf("parsing taleo-full.yaml: %v", err)
	}
	talTwin, okTalTwin := wave3JobsTestResolveManifest(t, talManifest, "https://chicago.taleo.net/careersection/rest/jobboard/searchjobs?lang=en&portal=101430233&section=100")
	if !okTalTwin || talTwin.route.DSLV2 == nil {
		t.Fatalf("expected taleo-full DSL v2 twin, got ok=%v twin=%+v", okTalTwin, talTwin)
	}
	talSearch := `{"requisitionList":[{"jobId":"40128","contestNo":"2026-0041","column":["Municipal Budget Analyst","[\"Chicago, IL\"]","2026-11-18"]}],"pagingData":{"totalCount":1}}`
	if doc, ok := talTwin.Format(talSearch); !ok || doc == nil || !strings.Contains(doc.Markdown, "Municipal Budget Analyst") || !strings.Contains(doc.Markdown, "jobdetail.ftl?job=2026-0041&lang=en") {
		t.Fatalf("taleo-full DSL v2 searchjobs failed: ok=%v doc=%+v", ok, doc)
	}
	if _, ok := talTwin.Format(`{"requisitionList":[]}`); ok {
		t.Fatalf("taleo-full DSL v2 must reject empty requisitionList")
	}
	talDetailHTML := `<!doctype html><html><head><title>Job Description - Municipal Budget Analyst</title></head><body><h1 class="titlepage">Municipal Budget Analyst</h1><div class="mastercontentpanel3"><p>Prepare and monitor multi-year municipal capital budgets across city departments.</p></div></body></html>`
	if raw, ok := RunWave3JobsPublicHTMLMode("taleo_full_html", talDetailHTML, "https://chicago.taleo.net/careersection/100/jobdetail.ftl?job=40128"); !ok || !strings.Contains(raw, "Municipal Budget Analyst") {
		t.Fatalf("taleo_full_html jobdetail.ftl failed: ok=%v raw=%s", ok, raw)
	}
	talFillListHTML := `<!doctype html><html><head><title>All Jobs</title><script>api.fillList('requisitionListInterface', 'listRequisition', ['false','false','false','209551','ATTORNEY - EXCLUDED','209551','ATTORNEY - EXCLUDED','209551','209551','209551','209551','209551','%24119,472','Nov 27, 2026','416856-1']);</script></head><body><table id="requisitionListInterface"></table></body></html>`
	if raw, ok := RunWave3JobsPublicHTMLMode("taleo_full_html", talFillListHTML, "https://chicago.taleo.net/careersection/100/joblist.ftl"); !ok || !strings.Contains(raw, "ATTORNEY - EXCLUDED") || !strings.Contains(raw, "jobdetail.ftl?job=209551") {
		t.Fatalf("taleo_full_html joblist.ftl fillList failed: ok=%v raw=%s", ok, raw)
	}
	talFillDetailHTML := `<!doctype html><html><head><title></title><script>api.fillList('requisitionDescriptionInterface', 'descRequisition', ['209551','true','209551','false','Submission for the position: ATTORNEY - EXCLUDED','false','209551','false','true','ATTORNEY - EXCLUDED','416856-1','416856-1','!*!%3Cp%3ERepresent%20city%20departments%20in%20procurement%20matters.%3C%2Fp%3E','!*!%3Cp%3ERepresent%20city%20departments%20in%20procurement%20matters.%3C%2Fp%3E','!*!%3Cp%3EJuris%20Doctorate%20required.%3C%2Fp%3E','!*!%3Cp%3EJuris%20Doctorate%20required.%3C%2Fp%3E','Nov 27, 2026, 9:00:38 AM','Nov 27, 2026, 9:00:38 AM','Dec 11, 2026, 11:59:00 PM','Dec 11, 2026, 11:59:00 PM','00','00','%24119,472','%24119,472','Yearly','Yearly']);</script></head><body></body></html>`
	if raw, ok := RunWave3JobsPublicHTMLMode("taleo_full_html", talFillDetailHTML, "https://chicago.taleo.net/careersection/100/jobdetail.ftl?job=209551"); !ok || !strings.Contains(raw, "ATTORNEY - EXCLUDED") || !strings.Contains(raw, "procurement matters") || !strings.Contains(raw, "2026-11-27") {
		t.Fatalf("taleo_full_html descRequisition fillList failed: ok=%v raw=%s", ok, raw)
	}
	talBlankSearchHTML := `<!doctype html><html><head><title>Job Search - Basic Search</title><script>api.fillList('requisitionListInterface', 'listRequisition', []);</script></head><body><form id="ftlform"><table id="requisitionListInterface"></table></form></body></html>`
	if raw, ok := RunWave3JobsPublicHTMLMode("taleo_full_html", talBlankSearchHTML, "https://chicago.taleo.net/careersection/100/jobsearch.ftl"); ok {
		t.Fatalf("taleo_full_html must reject blank jobsearch.ftl form, got %s", raw)
	}

	// #229 Paradox Olivia: __NEXT_DATA__ board + non-Paradox universal isolation
	paradoxNext := `<!doctype html><html><head><title>McDonald's Careers</title><script src="https://cdn.paradox.ai/olivia.js"></script><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"jobs":[{"title":"Crew Member","location":"Chicago, IL","employmentType":"Part-Time","url":"https://jobs.mchire.com/job/101"}]}}}</script></head><body><div id="__next"></div></body></html>`
	if raw, ok := RunWave3JobsPublicHTMLMode("paradox_olivia_html", paradoxNext, "https://jobs.mchire.com/jobs"); !ok || !strings.Contains(raw, "Crew Member") {
		t.Fatalf("paradox_olivia_html __NEXT_DATA__ failed: ok=%v raw=%s", ok, raw)
	}
	unrelatedHTML := `<!doctype html><html><head><title>Simpson's Paradox in Statistics</title></head><body><article><h1>Simpson's Paradox</h1><p>A statistical phenomenon in probability and data science.</p></article></body></html>`
	if _, ok := RunWave3JobsPublicHTMLMode("paradox_olivia_html", unrelatedHTML, "https://en.wikipedia.org/wiki/Simpson%27s_paradox"); ok {
		t.Fatalf("paradox_olivia_html must not match unrelated pages mentioning paradox")
	}

	// #230 Staffing ATS: Organization Portal Disabled rejected
	disabledHTML := `<!doctype html><html><head><title>Organization Portal Disabled</title></head><body><h1>Organization Portal Disabled</h1><p>This portal is currently disabled.</p></body></html>`
	if _, ok := RunWave3JobsPublicHTMLMode("staffing_ats_pack_html", disabledHTML, "https://jobs.crelate.com/portal/corapt"); ok {
		t.Fatalf("staffing_ats_pack_html must reject Organization Portal Disabled")
	}

	// #231 SMB ATS: 404.homerun.co rejected + Manatal single & paginated nextCursor
	if _, ok := RunWave3JobsPublicHTMLMode("smb_ats_full_html", `<!doctype html><html><head><title>Vacancy Not Found</title></head><body><h1>Not Found</h1></body></html>`, "https://404.homerun.co/vacancies/jobs/homerun"); ok {
		t.Fatalf("smb_ats_full_html must reject 404.homerun.co")
	}
	manatalPage := `{"count":33,"next":"https://core.api.manatal.com/open/v3/career-page/manatal/jobs/?page=2","previous":null,"results":[{"id":2883259,"hash":"L9Y69V66","organization_name":"Manatal","position_name":"Backend Engineer","city":"Bangkok","country":"Thailand","is_remote":true,"contract_details":"Full-time","created_at":"2026-11-15T08:00:00Z"}]}`
	if raw, ok := FormatWave3JobsPublicJSONMode("manatal_jobs_json", []byte(manatalPage), map[string]string{"slug": "manatal"}, "https://api.manatal.com/open/v3/career-page/manatal/jobs/"); !ok {
		t.Fatalf("manatal_jobs_json failed")
	} else {
		doc := wave3JobsDecodeFormattedDoc(t, raw)
		if doc.NextCursor != "https://core.api.manatal.com/open/v3/career-page/manatal/jobs/?page=2" || doc.Truncated == nil || !*doc.Truncated {
			t.Fatalf("manatal_jobs_json pagination mismatch: %+v", doc)
		}
	}

	// #232 Edu Job Boards: _Incapsula_Resource WAF & unhydrated <%- item. CSR rejected
	incapsulaHTML := `<html><body><iframe src="/_Incapsula_Resource?SWJIYLWA=abc">Request unsuccessful. Incapsula incident ID: 1234</iframe></body></html>`
	if _, ok := RunWave3JobsPublicHTMLMode("edu_job_boards_html", incapsulaHTML, "https://www.higheredjobs.com/"); ok {
		t.Fatalf("edu_job_boards_html must reject _Incapsula_Resource")
	}
	edjoinCSR := `<!doctype html><html><head><title>EdJoin</title></head><body><div class="job-card"><a href="/Home/JobPosting/<%- item.postingID %>"><%- item.positionTitle %></a></div></body></html>`
	if _, ok := RunWave3JobsPublicHTMLMode("edu_job_boards_html", edjoinCSR, "https://www.edjoin.org/Home/Jobs?keywords=teacher"); ok {
		t.Fatalf("edu_job_boards_html must reject unhydrated Underscore CSR template")
	}

	// #233 Healthcare Careers: Application Error rejected + careers.symplr.com excluded
	appErrHTML := `<!doctype html><html><head><title>Application Error</title></head><body><p>You have encountered a system error. Please verify that you have entered the correct URL .</p></body></html>`
	if _, ok := RunWave3JobsPublicHTMLMode("healthcare_careers_html", appErrHTML, "https://pm.healthcaresource.com/CS/henryford"); ok {
		t.Fatalf("healthcare_careers_html must reject Application Error")
	}
	symplrJibeHTML := `<!doctype html><html><head><title>symplr Careers</title><script type="application/ld+json">{"@type":"JobPosting","title":"Senior DevOps Engineer","description":"Manage cloud systems."}</script></head><body><h1>Senior DevOps Engineer</h1></body></html>`
	if _, ok := RunWave3JobsPublicHTMLMode("healthcare_careers_html", symplrJibeHTML, "https://careers.symplr.com/jobs/2662"); ok {
		t.Fatalf("healthcare_careers_html must never extract on careers.symplr.com")
	}
}

func TestWave3JobsPublicFixtures(t *testing.T) {
	slugs := []string{
		"neogov",
		"bullhorn-career-portal",
		"taleo-full",
		"paradox-olivia",
		"staffing-ats-pack",
		"smb-ats-full",
		"edu-job-boards",
		"healthcare-careers",
	}

	type fixtureNeg struct {
		Name     string `json:"name"`
		Status   int    `json:"status"`
		FinalURL string `json:"finalUrl"`
		Payload  string `json:"payload"`
	}
	type fixtureDoc struct {
		AdapterID              string       `json:"adapterId"`
		Mode                   string       `json:"mode"`
		InputURL               string       `json:"inputUrl"`
		ExpectedFetchURL       string       `json:"expectedFetchUrl"`
		MockPayload            string       `json:"mockPayload"`
		ExpectTitleIncludes    string       `json:"expectTitleIncludes"`
		ExpectMarkdownIncludes []string     `json:"expectMarkdownIncludes"`
		NegativeCases          []fixtureNeg `json:"negativeCases"`
	}

	for _, slug := range slugs {
		rawFX, err := os.ReadFile(resolveAdapterFixturePath(slug))
		if err != nil {
			t.Fatalf("failed reading fixture %s.json: %v", slug, err)
		}
		var fx fixtureDoc
		if err := json.Unmarshal(rawFX, &fx); err != nil {
			t.Fatalf("invalid JSON in %s.json: %v", slug, err)
		}
		if fx.AdapterID != slug {
			t.Fatalf("%s.json adapterId=%q, want %q", slug, fx.AdapterID, slug)
		}
		if len(fx.NegativeCases) < 4 {
			t.Fatalf("%s.json has %d negativeCases, want >= 4", slug, len(fx.NegativeCases))
		}

		rawManifest, err := os.ReadFile(resolveManifestPath(slug))
		if err != nil {
			t.Fatalf("failed reading manifest %s.yaml: %v", slug, err)
		}
		manifest, err := ParseDeclarativeYAMLManifest(rawManifest)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml): %v", slug, err)
		}

		if fx.Mode == "twin" {
			m, ok := wave3JobsTestResolveManifest(t, manifest, fx.InputURL)
			if !ok {
				t.Fatalf("%s twin resolve failed for %s", slug, fx.InputURL)
			}
			if fx.ExpectedFetchURL != "" && m.FetchURL != fx.ExpectedFetchURL {
				t.Fatalf("%s fetchUrl=%q, want %q", slug, m.FetchURL, fx.ExpectedFetchURL)
			}
			doc, okDoc := m.Format(fx.MockPayload)
			if !okDoc || doc == nil {
				t.Fatalf("%s m.Format failed", slug)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(doc.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s title=%q missing %q", slug, doc.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(doc.Markdown, needle) {
					t.Fatalf("%s markdown missing %q", slug, needle)
				}
			}
			for _, nc := range fx.NegativeCases {
				if nc.FinalURL != "" && nc.FinalURL != fx.InputURL {
					continue
				}
				if negDoc, okNeg := m.Format(nc.Payload); okNeg && negDoc != nil && strings.TrimSpace(negDoc.Markdown) != "" {
					t.Fatalf("%s negativeCase %q unexpectedly succeeded", slug, nc.Name)
				}
			}
		} else {
			htmlMode, ok := wave3JobsTestMatchHTMLRoute(t, manifest, fx.InputURL)
			if !ok {
				t.Fatalf("%s HTML route match failed for %s", slug, fx.InputURL)
			}
			outRaw, okHTML := RunWave3JobsPublicHTMLMode(htmlMode, fx.MockPayload, fx.InputURL)
			if !okHTML {
				t.Fatalf("%s RunWave3JobsPublicHTMLMode failed", slug)
			}
			res := wave3JobsDecodeHTMLResult(t, outRaw)
			if fx.ExpectTitleIncludes != "" && !strings.Contains(res.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s HTML title=%q missing %q", slug, res.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(res.Markdown, needle) {
					t.Fatalf("%s HTML markdown missing %q", slug, needle)
				}
			}
			for _, nc := range fx.NegativeCases {
				targetURL := fx.InputURL
				if nc.FinalURL != "" {
					targetURL = nc.FinalURL
				}
				if _, okNeg := RunWave3JobsPublicHTMLMode(htmlMode, nc.Payload, targetURL); okNeg {
					t.Fatalf("%s HTML negativeCase %q unexpectedly succeeded", slug, nc.Name)
				}
			}
		}
	}
}

func TestWave3JobsHealthcareCareersDoesNotHijackParadoxOlivia(t *testing.T) {
	// #233 healthcare-careers vs #229 paradox-olivia: stray "symplr" mention on Paradox page must NOT hijack paradox-olivia
	paradoxHTML := `<!doctype html><html lang="en"><head><title>Registered Nurse | Memorial Health</title><script src="https://cdn.paradox.ai/olivia.js"></script><script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting","title":"Registered Nurse","hiringOrganization":{"@type":"Organization","name":"Memorial Health"},"description":"<p>Provide patient care across inpatient units.</p>"}</script></head><body><h1>Registered Nurse</h1><div>Powered by symplr legacy link</div></body></html>`
	u := "https://careers.memorialhealth.org/jobs/123"

	if raw, ok := RunWave3JobsPublicHTMLMode("healthcare_careers_html", paradoxHTML, u); ok {
		t.Fatalf("healthcare_careers_html must NOT hijack Paradox Olivia page with stray symplr mention: %s", raw)
	}
	if _, ok := RunWave3JobsPublicHTMLMode("paradox_olivia_html", paradoxHTML, u); !ok {
		t.Fatalf("paradox_olivia_html should extract Paradox Olivia page")
	}
	declRes, ok := ApplyDeclarativeHTMLExtractor(paradoxHTML, u, "", nil)
	if !ok || declRes == nil || declRes.ExtractorID != "paradox-olivia" {
		t.Fatalf("ApplyDeclarativeHTMLExtractor expected paradox-olivia, got ok=%v res=%+v", ok, declRes)
	}

	// Stray symplr mention on an arbitrary non-HealthcareSource host without HealthcareSource/symplr portal DOM markers must not match
	strayHTML := `<!doctype html><html><head><title>Software Engineer | Example Corp</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting","title":"Software Engineer","description":"Build backend APIs."}</script></head><body><h1>Software Engineer</h1><footer>Integrates with symplr scheduling</footer></body></html>`
	if raw, ok := RunWave3JobsPublicHTMLMode("healthcare_careers_html", strayHTML, "https://jobs.examplecorp.org/role/42"); ok {
		t.Fatalf("healthcare_careers_html must NOT match arbitrary host with stray symplr text: %s", raw)
	}
}

func TestWave3JobsM7ParadoxOliviaLatency(t *testing.T) {
	descHTML := strings.Repeat(`<p>Package Handler loads and unloads packages safely in a fast-paced warehouse environment.</p><ul><li>Lift up to 50 lbs</li><li>Weekly pay</li></ul>`, 60)
	ldJSON, _ := json.Marshal(map[string]any{
		"@context":           "https://schema.org",
		"@type":              "JobPosting",
		"title":              "Warehouse Package Handler",
		"hiringOrganization": map[string]any{"@type": "Organization", "name": "FedEx"},
		"jobLocation":        map[string]any{"@type": "Place", "address": map[string]any{"addressLocality": "Memphis", "addressRegion": "TN", "addressCountry": "US"}},
		"employmentType":     "PART_TIME",
		"datePosted":         "2026-11-20",
		"description":        descHTML,
	})
	paradoxHTML := `<!doctype html><html><head><title>Warehouse Package Handler - FedEx</title><script src="https://cdn.paradox.ai/olivia.js"></script><script type="application/ld+json">` + string(ldJSON) + `</script></head><body><h1>Warehouse Package Handler</h1>` + strings.Repeat("<div>nav</div>", 5000) + `</body></html>`
	start := time.Now()
	raw, ok := RunWave3JobsPublicHTMLMode("paradox_olivia_html", paradoxHTML, "https://careers.fedex.com/jobs/12345")
	elapsed := time.Since(start)
	if !ok || !strings.Contains(raw, "Warehouse Package Handler") || !strings.Contains(raw, "Weekly pay") {
		t.Fatalf("paradox_olivia_html latency test failed: ok=%v", ok)
	}
	if elapsed > 25*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("paradox_olivia_html exceeded 25ms latency budget: %v", elapsed)
	}
}
