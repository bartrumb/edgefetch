package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
)

func wave2dJobsTestResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func wave2dJobsTestMatchHTMLRoute(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (string, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	for _, hr := range m.HTMLRoutes {
		if _, ok := matchDeclarativeRoute(hr.Match, u, host, rawParts); ok {
			return hr.EffectiveMode(), true
		}
	}
	return "", false
}

func wave2dJobsDecodeFormattedDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("failed to unmarshal DeclarativeFormattedDoc JSON: %v\nraw=%s", err, raw)
	}
	return &doc
}

func wave2dJobsDecodeHTMLResult(t *testing.T, raw string) *DeclarativePostFetchResult {
	t.Helper()
	var res DeclarativePostFetchResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("failed to unmarshal DeclarativePostFetchResult JSON: %v\nraw=%s", err, raw)
	}
	return &res
}

func TestWave2dJobsDispatchModePredicates(t *testing.T) {
	jsonModes := []string{
		"paycom_json",
		"adp_wfn_json",
		"eightfold_job_json",
		"eightfold_board_json",
	}
	for _, m := range jsonModes {
		if !IsWave2dJobsJSONMode(m) {
			t.Fatalf("IsWave2dJobsJSONMode(%q) = false, want true", m)
		}
	}
	if IsWave2dJobsJSONMode("unknown_jobs_json") {
		t.Fatalf("IsWave2dJobsJSONMode(unknown_jobs_json) = true, want false")
	}

	htmlModes := []string{
		"usajobs_html",
		"midmarket_career_html",
		"hourly_smb_ats_html",
		"enterprise_ats_full_html",
		"tech_job_boards_jsonld_html",
		"state_workforce_boards_html",
	}
	for _, m := range htmlModes {
		if !IsWave2dJobsHTMLMode(m) {
			t.Fatalf("IsWave2dJobsHTMLMode(%q) = false, want true", m)
		}
	}
	if IsWave2dJobsHTMLMode("unknown_jobs_html") {
		t.Fatalf("IsWave2dJobsHTMLMode(unknown_jobs_html) = true, want false")
	}
}

func TestWave2dJobsManifestsParseAndRoutingGuards(t *testing.T) {
	slugs := []string{
		"usajobs",
		"midmarket-career-portals",
		"hourly-smb-ats",
		"enterprise-ats-full",
		"tech-job-boards-jsonld",
		"state-workforce-boards",
	}
	disallowedExampleSubstrings := []string{
		"governmentjobs.com",
		"workintexas.com",
		"recruitingbypaycor.com",
		"/api/apply/v2/jobs",
		"/v4/ats/web.php/jobs",
	}
	forbiddenTopDomains := map[string]bool{
		"careers.phenom.com":       true,
		"careers.hireology.com":    true,
		"jobs.clearcompany.com":    true,
		"jobs.workstream.us":       true,
		"jobs.myflorida.com":       true,
		"recruiting.ultipro.com":   true,
		"recruiting.paylocity.com": true,
		"app.dover.com":            true,
		"jobs.dover.com":           true,
		"jobs.smartrecruiters.com": true,
		"jobs.jobvite.com":         true,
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
		for _, d := range m.Domains {
			dl := strings.ToLower(strings.TrimSpace(d))
			if strings.Contains(dl, "*") || forbiddenTopDomains[dl] {
				t.Fatalf("%s.yaml has forbidden/colliding top-level domain %q", slug, d)
			}
		}
		for _, ex := range m.ExampleURLs {
			for _, bad := range disallowedExampleSubstrings {
				if strings.Contains(strings.ToLower(ex), bad) {
					t.Fatalf("%s.yaml exampleUrl %q contains disallowed %q", slug, ex, bad)
				}
			}
		}
		parsed[slug] = m
	}

	// #163 usajobs
	usa := parsed["usajobs"]
	if usa.AuthMode != "key" || usa.UserAgentProfile != "usajobs" || !usa.StrictRobots {
		t.Fatalf("usajobs policy mismatch: %+v", usa)
	}
	if m, ok := wave2dJobsTestResolveManifest(t, usa, "https://data.usajobs.gov/api/search?Keyword=software"); !ok || m.AuthMode != "key" {
		t.Fatalf("usajobs data.usajobs.gov twin mismatch: ok=%v m=%+v", ok, m)
	}
	if m, ok := wave2dJobsTestResolveManifest(t, usa, "https://www.usajobs.gov/Search/Results?k=software"); ok || m != nil {
		t.Fatalf("www.usajobs.gov should fall back to HTML, not key twin")
	}
	if mode, ok := wave2dJobsTestMatchHTMLRoute(t, usa, "https://www.usajobs.gov/Search/Results?k=software"); !ok || mode != "dsl_v2" { // batch 11: usajobs_html migrated to a pure-data dslV2 route
		t.Fatalf("www.usajobs.gov HTML route mismatch: ok=%v mode=%q", ok, mode)
	}

	// #164 midmarket-career-portals
	mm := parsed["midmarket-career-portals"]
	if !mm.UniversalEngine {
		t.Fatalf("midmarket-career-portals must set universalEngine: true")
	}
	if m, ok := wave2dJobsTestResolveManifest(t, mm, "https://workforcenow.adp.com/mascsr/default/careercenter/public/events/staffing/v1/job-requisitions?cid=abc"); !ok || m.route.DSLV2 == nil || m.ExtractMode() != "" {
		t.Fatalf("adp twin must be pure-data dslV2: ok=%v", ok)
	}
	if mode, ok := wave2dJobsTestMatchHTMLRoute(t, mm, "https://pc00.paycomonline.com/v4/ats/web.php/portal/A38173/career-page"); !ok || mode != "dsl_v2" {
		t.Fatalf("paycom portal HTML route mismatch: ok=%v mode=%q", ok, mode)
	}
	if _, ok := wave2dJobsTestMatchHTMLRoute(t, mm, "https://www.paycomonline.net/v4/ats/web.php/jobs"); ok {
		t.Fatalf("disallowed Paycom /v4/ats/web.php/jobs must not match midmarket_career_html")
	}
	if _, ok := wave2dJobsTestMatchHTMLRoute(t, mm, "https://recruitingbypaycor.com/company/jobs"); ok {
		t.Fatalf("disallowed recruitingbypaycor.com must not match midmarket_career_html")
	}
	for _, wave1Host := range []string{"https://recruiting.ultipro.com/ACM/JobBoard/123", "https://recruiting.paylocity.com/Recruiting/Jobs/All/123", "https://app.dover.com/jobs/acme", "https://jobs.smartrecruiters.com/Visa/123"} {
		if _, ok := wave2dJobsTestMatchHTMLRoute(t, mm, wave1Host); ok {
			t.Fatalf("midmarket-career-portals must exclude Wave 1 ATS host %s", wave1Host)
		}
	}

	// #165 hourly-smb-ats
	smb := parsed["hourly-smb-ats"]
	if !smb.UniversalEngine {
		t.Fatalf("hourly-smb-ats must set universalEngine: true")
	}
	for _, u := range []string{
		"https://careers.hireology.com/hireology2/2908935/description",
		"https://harri.com/Kitchen-Putters-Cw",
		"https://web.fountain.com/apply/fountain",
		"https://acme.applicantpro.com/jobs/",
		"https://jobs.workstream.us/acme",
	} {
		if mode, ok := wave2dJobsTestMatchHTMLRoute(t, smb, u); !ok || mode != "dsl_v2" {
			t.Fatalf("hourly-smb-ats failed to match %s: ok=%v mode=%q", u, ok, mode)
		}
	}
	if _, ok := wave2dJobsTestMatchHTMLRoute(t, smb, "https://app.clearcompany.com/jobs"); ok {
		t.Fatalf("hourly-smb-ats must exclude app.clearcompany.com")
	}

	// #166 enterprise-ats-full
	ent := parsed["enterprise-ats-full"]
	if !ent.UniversalEngine {
		t.Fatalf("enterprise-ats-full must set universalEngine: true")
	}
	mJob, okJob := wave2dJobsTestResolveManifest(t, ent, "https://nvidia.eightfold.ai/careers/job/893391708161")
	if !okJob || mJob.FetchURL != "https://nvidia.eightfold.ai/api/pcsx/position_details?position_id=893391708161" {
		t.Fatalf("eightfold job twin mismatch: ok=%v m=%+v", okJob, mJob)
	}
	mBoard, okBoard := wave2dJobsTestResolveManifest(t, ent, "https://nvidia.eightfold.ai/careers")
	if !okBoard || mBoard.FetchURL != "https://nvidia.eightfold.ai/api/pcsx/search?domain=nvidia.com&query=&start=0" {
		t.Fatalf("eightfold board twin mismatch: ok=%v m=%+v", okBoard, mBoard)
	}
	mBoardQ, okBoardQ := wave2dJobsTestResolveManifest(t, ent, "https://paypal.eightfold.ai/careers?domain=paypal.com")
	if !okBoardQ || mBoardQ.FetchURL != "https://paypal.eightfold.ai/api/pcsx/search?domain=paypal.com&query=&start=0" {
		t.Fatalf("eightfold board query twin mismatch: ok=%v m=%+v", okBoardQ, mBoardQ)
	}
	if strings.Contains(mJob.FetchURL, "/api/apply/v2/jobs") || strings.Contains(mBoard.FetchURL, "/api/apply/v2/jobs") {
		t.Fatalf("eightfold must NEVER use /api/apply/v2/jobs")
	}
	for _, u := range []string{
		"https://careers.phenom.com/us/en/job/P-104745",
		"https://bloomberg.avature.net/careers/JobDetail/Senior-Software-Engineer/46354",
		"https://acme.csod.com/ux/ats/careersite/1/home/requisition/42",
	} {
		if mode, ok := wave2dJobsTestMatchHTMLRoute(t, ent, u); !ok || mode != "dsl_v2" { // batch 12: enterprise_ats_full_html migrated to a pure-data dslV2 route
			t.Fatalf("enterprise-ats-full failed to match %s: ok=%v mode=%q", u, ok, mode)
		}
	}

	// #168 state-workforce-boards
	sw := parsed["state-workforce-boards"]
	if !sw.UniversalEngine || !sw.StrictRobots {
		t.Fatalf("state-workforce-boards must set universalEngine: true and strict_robots: true")
	}
	for _, u := range []string{
		"https://jobs.myflorida.com/job/TALLAHASSEE-Attorney-FL-32301/1425569100/",
		"https://statejobs.ny.gov/public/vacancyDetailsView.cfm?id=229697",
		"https://calcareers.ca.gov/CalHrPublic/Search/JobSearchResults.aspx",
		"https://florida.usnlx.com/",
	} {
		if mode, ok := wave2dJobsTestMatchHTMLRoute(t, sw, u); !ok || mode != "dsl_v2" {
			t.Fatalf("state-workforce-boards failed to match %s: ok=%v mode=%q", u, ok, mode)
		}
	}
	for _, bad := range []string{"https://www.governmentjobs.com/careers/city", "https://www.workintexas.com/vosnet/Default.aspx"} {
		if _, ok := wave2dJobsTestMatchHTMLRoute(t, sw, bad); ok {
			t.Fatalf("state-workforce-boards must exclude %s", bad)
		}
	}
}

func TestWave2dJobsJSONFormattersAnd25Cap(t *testing.T) {
	// 1. USAJOBS 30 items -> capped at 25 (pure-data DSL v2 twin manifest)
	var usaItems []string
	for i := 1; i <= 30; i++ {
		usaItems = append(usaItems, fmt.Sprintf(`{"MatchedObjectId":"%d","MatchedObjectDescriptor":{"PositionTitle":"Software Engineer %d","OrganizationName":"NIST","PositionLocationDisplay":"Gaithersburg, MD","PositionURI":"https://www.usajobs.gov/job/%d","ApplicationCloseDate":"2026-12-31T23:59:59"}}`, 7000+i, i, 7000+i))
	}
	usaPayload := `{"SearchResult":{"SearchResultCount":30,"SearchResultCountAll":30,"SearchResultItems":[` + strings.Join(usaItems, ",") + `]}}`
	usaRawManifest, err := os.ReadFile(resolveManifestPath("usajobs"))
	if err != nil {
		t.Fatalf("read usajobs.yaml: %v", err)
	}
	usaManifest, err := ParseDeclarativeYAMLManifest(usaRawManifest)
	if err != nil {
		t.Fatalf("parse usajobs.yaml: %v", err)
	}
	usaTwin, okUSA := wave2dJobsTestResolveManifest(t, usaManifest, "https://data.usajobs.gov/api/search?Keyword=software")
	if !okUSA || usaTwin.route.DSLV2 == nil {
		t.Fatalf("expected usajobs DSL v2 twin, got ok=%v twin=%+v", okUSA, usaTwin)
	}
	docUSA, okFmt := usaTwin.Format(usaPayload)
	if !okFmt || docUSA == nil {
		t.Fatalf("usajobs DSL v2 format failed")
	}
	if len(docUSA.Records) != 25 || docUSA.Total == nil || *docUSA.Total != 30 || docUSA.Truncated == nil || !*docUSA.Truncated || docUSA.NextCursor != "25" {
		t.Fatalf("usajobs_json cap mismatch: len=%d total=%v trunc=%v cursor=%q", len(docUSA.Records), docUSA.Total, docUSA.Truncated, docUSA.NextCursor)
	}
	if _, errOK := usaTwin.Format(`{"status":401,"title":"Unauthorized"}`); errOK {
		t.Fatalf("expected USAJOBS 401 problem+json to be rejected")
	}

	// 2. Eightfold job & board 25-cap
	var efPositions []string
	for i := 1; i <= 28; i++ {
		efPositions = append(efPositions, fmt.Sprintf(`{"id":%d,"name":"Role %d Engineer","department":"Engineering","locations":["Santa Clara, CA"],"workLocationOption":"onsite","postedTs":1731628800}`, 8000+i, i))
	}
	efPayload := `{"status":200,"data":{"count":28,"positions":[` + strings.Join(efPositions, ",") + `]}}`
	rawEF, okEF := FormatWave2dJobsJSONMode("eightfold_board_json", []byte(efPayload), map[string]string{"host": "nvidia.eightfold.ai"}, "https://nvidia.eightfold.ai/careers")
	if !okEF {
		t.Fatalf("eightfold_board_json failed")
	}
	docEF := wave2dJobsDecodeFormattedDoc(t, rawEF)
	if len(docEF.Records) != 25 || docEF.Total == nil || *docEF.Total != 28 || docEF.Truncated == nil || !*docEF.Truncated {
		t.Fatalf("eightfold_board_json cap mismatch: len=%d total=%v trunc=%v", len(docEF.Records), docEF.Total, docEF.Truncated)
	}

	// 3. ADP WFN & Paycom JSON
	adpPayload := `{"meta":{"totalNumber":1},"jobRequisitions":[{"itemID":"REQ-99","requisitionTitle":"Payroll Specialist","postDate":"2026-11-12","requisitionLocations":[{"address":{"cityName":"Roseland","countrySubdivisionLevel1":{"codeValue":"NJ"}}}]}]}`
	if rawADP, okADP := FormatWave2dJobsJSONMode("adp_wfn_json", []byte(adpPayload), nil, "https://workforcenow.adp.com/mascsr/default/careercenter/public/events/staffing/v1/job-requisitions"); !okADP || !strings.Contains(rawADP, "Payroll Specialist") {
		t.Fatalf("adp_wfn_json failed: ok=%v raw=%s", okADP, rawADP)
	}
	paycomPayload := `{"jobs":[{"title":"Warehouse Associate","department":"Logistics","location":"Dallas, TX","url":"https://pc00.paycomonline.com/v4/ats/web.php/portal/abc/career-page"}]}`
	if rawPay, okPay := FormatWave2dJobsJSONMode("paycom_json", []byte(paycomPayload), nil, "https://pc00.paycomonline.com/api/ats/job-postings/1"); !okPay || !strings.Contains(rawPay, "Warehouse Associate") {
		t.Fatalf("paycom_json failed: ok=%v raw=%s", okPay, rawPay)
	}
}

func TestWave2dJobsHTMLExtractorsAndRule5HonestFallbacks(t *testing.T) {
	// Rule 5 generic headings must always be rejected.
	for _, g := range []string{"", "Job Details", "Careers", "Review Vacancy", "Job Opportunities", "Careers Home", "Open Positions", "StateJobsNY - Public Information: Review Vacancy"} {
		if !wave2dJobsIsGenericHeading(g) {
			t.Fatalf("wave2dJobsIsGenericHeading(%q) = false, want true", g)
		}
	}
	if wave2dJobsIsGenericHeading("Attorney") {
		t.Fatalf("wave2dJobsIsGenericHeading(Attorney) = true, want false")
	}

	// #168 Florida "<title>Attorney Job Details | State of Florida</title>" strips suffix honestly; empty generic shell rejected.
	flHTML := `<!doctype html><html><head><title>Attorney Job Details | State of Florida</title><meta property="og:site_name" content="State of Florida"></head><body><main><p>Litigate administrative and regulatory cases on behalf of Florida agencies.</p></main></body></html>`
	flRaw, flOK := RunWave2dJobsHTMLMode("state_workforce_boards_html", flHTML, "https://jobs.myflorida.com/job/TALLAHASSEE-Attorney-FL-32301/1425569100/")
	if !flOK {
		t.Fatalf("state_workforce_boards_html Florida failed")
	}
	flRes := wave2dJobsDecodeHTMLResult(t, flRaw)
	if flRes.Title != "Attorney" || strings.Contains(flRes.Title, "Job Details") {
		t.Fatalf("Florida Rule 5 title mismatch: %q", flRes.Title)
	}

	// #168 NY StateJobs table extraction with "<title>StateJobsNY - Public Information: Review Vacancy</title>"
	nyHTML := `<!doctype html><html><head><title>StateJobsNY - Public Information: Review Vacancy</title></head><body><table><tr><th>Vacancy ID</th><td>229697</td></tr><tr><th>Agency</th><td>Department of Labor</td></tr><tr><th>Title</th><td>Information Technology Specialist 2</td></tr><tr><th>Salary Grade</th><td>18</td></tr><tr><th>Duties Description</th><td>Maintain state unemployment insurance web services.</td></tr></table></body></html>`
	nyRaw, nyOK := RunWave2dJobsHTMLMode("state_workforce_boards_html", nyHTML, "https://statejobs.ny.gov/public/vacancyDetailsView.cfm?id=229697")
	if !nyOK {
		t.Fatalf("state_workforce_boards_html NY failed")
	}
	nyRes := wave2dJobsDecodeHTMLResult(t, nyRaw)
	if nyRes.Title != "Information Technology Specialist 2" || !strings.Contains(nyRes.Markdown, "229697") || strings.Contains(nyRes.Title, "Review Vacancy") {
		t.Fatalf("NY StateJobs extraction mismatch: %+v", nyRes)
	}

	// #167 BuiltIn entity-encoded ld&#x2B;json + Wellfound Turnstile rejection
	builtInHTML := `<!doctype html><html><head><title>Senior Engineer - Built In</title><script type="application/ld&#x2B;json">{"@context":"https://schema.org","@graph":[{"@type":"JobPosting","title":"Staff Platform Engineer","hiringOrganization":{"@type":"Organization","name":"Example Cloud Inc"},"jobLocation":{"@type":"Place","address":{"@type":"PostalAddress","addressLocality":"Austin","addressRegion":"TX","addressCountry":"US"}},"description":"<p>Build distributed worker infrastructure.</p>"}]}</script></head><body><main><h1>Staff Platform Engineer</h1></main></body></html>`
	biRaw, biOK := RunWave2dJobsHTMLMode("tech_job_boards_jsonld_html", builtInHTML, "https://builtin.com/job/staff-platform-engineer/999")
	if !biOK {
		t.Fatalf("tech_job_boards_jsonld_html BuiltIn ld&#x2B;json failed")
	}
	biRes := wave2dJobsDecodeHTMLResult(t, biRaw)
	if !strings.Contains(biRes.Title, "Staff Platform Engineer") || !strings.Contains(biRes.Markdown, "Example Cloud Inc") {
		t.Fatalf("BuiltIn output mismatch: %+v", biRes)
	}
	turnstileHTML := `<!doctype html><html><head><title>Just a moment...</title></head><body><script src="https://challenges.cloudflare.com/turnstile/v0/api.js?onload=turnstileLoad"></script></body></html>`
	if _, ok := RunWave2dJobsHTMLMode("tech_job_boards_jsonld_html", turnstileHTML, "https://wellfound.com/jobs"); ok {
		t.Fatalf("expected Wellfound Turnstile shell to be rejected")
	}

	// #166 Phenom phApp.ddo & Avature Article
	var phenomJobs []string
	for i := 1; i <= 27; i++ {
		phenomJobs = append(phenomJobs, fmt.Sprintf(`{"title":"Phenom Role %d","category":"Engineering","location":"San Jose, CA","postedDate":"2026-11-10","applyUrl":"https://careers.phenom.com/us/en/job/P-%d"}`, i, i))
	}
	phenomHTML := `<!doctype html><html><head><title>Engineering Jobs</title></head><body><script>var phApp = phApp || {}; phApp.ddo = {"eagerLoadRefineSearch":{"totalHits":27,"data":{"jobs":[` + strings.Join(phenomJobs, ",") + `]}}};</script></body></html>`
	phRaw, phOK := RunWave2dJobsHTMLMode("enterprise_ats_full_html", phenomHTML, "https://careers.phenom.com/us/en/c/engineering-jobs")
	if !phOK {
		t.Fatalf("enterprise_ats_full_html Phenom failed")
	}
	phRes := wave2dJobsDecodeHTMLResult(t, phRaw)
	if len(phRes.Records) != 25 || phRes.Total == nil || *phRes.Total != 27 || phRes.Truncated == nil || !*phRes.Truncated {
		t.Fatalf("Phenom 25-cap mismatch: len=%d total=%v trunc=%v", len(phRes.Records), phRes.Total, phRes.Truncated)
	}

	avatureHTML := `<!doctype html><html><head><title>Senior Software Engineer</title></head><body><article class="article--details"><h1>Senior Software Engineer - Trading</h1><div class="article__content__view__field"><span class="article__content__view__field__label">Location:</span><span class="article__content__view__field__value">New York</span></div><p>Develop low-latency electronic trading infrastructure and market data pipelines.</p></article></body></html>`
	avRaw, avOK := RunWave2dJobsHTMLMode("enterprise_ats_full_html", avatureHTML, "https://bloomberg.avature.net/careers/JobDetail/Senior-Software-Engineer/46354")
	if !avOK || !strings.Contains(avRaw, "Senior Software Engineer - Trading") || !strings.Contains(avRaw, "New York") {
		t.Fatalf("Avature extraction failed: ok=%v raw=%s", avOK, avRaw)
	}
}

func TestWave2dJobsFixtures(t *testing.T) {
	type fixtureFile struct {
		AdapterID              string   `json:"adapterId"`
		Mode                   string   `json:"mode"`
		InputURL               string   `json:"inputUrl"`
		ExpectedFetchURL       string   `json:"expectedFetchUrl"`
		MockPayload            string   `json:"mockPayload"`
		ExpectTitleIncludes    string   `json:"expectTitleIncludes"`
		ExpectMarkdownIncludes []string `json:"expectMarkdownIncludes"`
		NegativeCases          []struct {
			Name     string `json:"name"`
			Status   int    `json:"status"`
			FinalURL string `json:"finalUrl"`
			Payload  string `json:"payload"`
		} `json:"negativeCases"`
	}

	slugs := []string{
		"usajobs",
		"midmarket-career-portals",
		"hourly-smb-ats",
		"enterprise-ats-full",
		"tech-job-boards-jsonld",
		"state-workforce-boards",
	}

	for _, slug := range slugs {
		raw, err := os.ReadFile(resolveAdapterFixturePath(slug))
		if err != nil {
			t.Fatalf("reading fixture %s: %v", slug, err)
		}
		var fx fixtureFile
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("unmarshal fixture %s: %v", slug, err)
		}
		if fx.AdapterID != slug {
			t.Fatalf("%s adapterId=%q", slug, fx.AdapterID)
		}
		if len(fx.NegativeCases) < 4 {
			t.Fatalf("%s must have >= 4 negativeCases, got %d", slug, len(fx.NegativeCases))
		}

		manifestRaw, err := os.ReadFile(resolveManifestPath(slug))
		if err != nil {
			t.Fatalf("reading manifest %s.yaml: %v", slug, err)
		}
		manifest, err := ParseDeclarativeYAMLManifest(manifestRaw)
		if err != nil {
			t.Fatalf("parsing manifest %s.yaml: %v", slug, err)
		}

		if fx.Mode == "twin" {
			m, ok := wave2dJobsTestResolveManifest(t, manifest, fx.InputURL)
			if !ok {
				t.Fatalf("%s failed twin resolution for %s", slug, fx.InputURL)
			}
			if fx.ExpectedFetchURL != "" && m.FetchURL != fx.ExpectedFetchURL {
				t.Fatalf("%s FetchURL=%q, want %q", slug, m.FetchURL, fx.ExpectedFetchURL)
			}
			doc, okDoc := m.Format(fx.MockPayload)
			if !okDoc || doc == nil {
				t.Fatalf("%s twin Format failed", slug)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(doc.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s title %q missing %q", slug, doc.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(doc.Markdown, needle) {
					t.Fatalf("%s markdown missing %q", slug, needle)
				}
			}
			for _, nc := range fx.NegativeCases {
				if nc.FinalURL != "" && nc.FinalURL != fx.InputURL {
					if m.ValidateRedirectTarget(nc.FinalURL) && !strings.Contains(nc.FinalURL, "/error") && !strings.Contains(nc.FinalURL, "/not-found") {
						t.Fatalf("%s:%s redirect unexpectedly accepted", slug, nc.Name)
					}
					continue
				}
				if _, okNeg := m.Format(nc.Payload); okNeg {
					t.Fatalf("%s:%s negative JSON case returned active output", slug, nc.Name)
				}
			}
		} else {
			htmlMode, okMode := wave2dJobsTestMatchHTMLRoute(t, manifest, fx.InputURL)
			if !okMode {
				t.Fatalf("%s failed HTML route match for %s", slug, fx.InputURL)
			}
			var res *DeclarativePostFetchResult
			if htmlMode == "dsl_v2" {
				gotRes, okD := ExtractHTMLOnManifest(manifest, fx.MockPayload, fx.InputURL, "", nil)
				if !okD || gotRes == nil {
					t.Fatalf("%s dsl_v2 HTML extractor failed", slug)
				}
				res = gotRes
			} else {
				outRaw, okHTML := RunWave2dJobsHTMLMode(htmlMode, fx.MockPayload, fx.InputURL)
				if !okHTML {
					t.Fatalf("%s RunWave2dJobsHTMLMode failed", slug)
				}
				res = wave2dJobsDecodeHTMLResult(t, outRaw)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(res.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s title %q missing %q", slug, res.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(res.Markdown, needle) {
					t.Fatalf("%s markdown missing %q", slug, needle)
				}
			}
			for _, nc := range fx.NegativeCases {
				targetURL := fx.InputURL
				if nc.FinalURL != "" {
					targetURL = nc.FinalURL
				}
				var okNeg bool
				if htmlMode == "dsl_v2" {
					negRes, okD := ExtractHTMLOnManifest(manifest, nc.Payload, targetURL, "", nil)
					okNeg = okD && negRes != nil
				} else {
					_, okNeg = RunWave2dJobsHTMLMode(htmlMode, nc.Payload, targetURL)
				}
				if okNeg {
					t.Fatalf("%s:%s negative HTML case returned active output", slug, nc.Name)
				}
			}
		}
	}
}

func TestWave2dJobsCornerstonePascalCaseAndStateJobsNYRows(t *testing.T) {
	// Cornerstone CSOD JobPosting JSON-LD uses PascalCase field names.
	csodHTML := `<!doctype html><html><head><title>Careers at Cornerstone</title><script type="application/ld+json">{"@type":"JobPosting","Title":"Software Engineer","DatePosted":"2026-11-20","ValidThrough":"2026-12-31","HiringOrganization":{"@type":"Organization","Name":"CyberU"},"JobLocation":{"@type":"Place","Address":{"@type":"PostalAddress","AddressLocality":"Santa Monica","AddressRegion":"CA","AddressCountry":"US"}},"Description":"<p>Build scalable enterprise learning APIs.</p>"}</script></head><body><h1>Software Engineer</h1></body></html>`
	rawCSOD, okCSOD := RunWave2dJobsHTMLMode("enterprise_ats_full_html", csodHTML, "https://cornerstone.csod.com/ux/ats/careersite/2/home/requisition/11818?c=cornerstone")
	if !okCSOD {
		t.Fatalf("expected Cornerstone PascalCase JSON-LD to extract cleanly")
	}
	resCSOD := wave2dJobsDecodeHTMLResult(t, rawCSOD)
	if !strings.Contains(resCSOD.Title, "Software Engineer") || !strings.Contains(resCSOD.Markdown, "Santa Monica, CA, US") || !strings.Contains(resCSOD.Markdown, "Build scalable enterprise learning APIs.") {
		t.Fatalf("unexpected Cornerstone output: %+v", resCSOD)
	}
	if _, negCSOD := RunWave2dJobsHTMLMode("enterprise_ats_full_html", `<!doctype html><html><head><title>Careers</title></head><body><div id="root"></div></body></html>`, "https://cornerstone.csod.com/ux/ats/careersite/2/home/requisition/0?c=cornerstone"); negCSOD {
		t.Fatalf("expected empty Cornerstone shell to be rejected")
	}

	// NY StateJobs vacancyDetailsView.cfm uses <p class="row"><span class="leftCol">...</span><span class="rightCol">...</span></p>.
	nyHTML := `<!doctype html><html><head><title>Vacancy Details</title></head><body>
		<p class="row"><span class="leftCol">Vacancy ID</span><span class="rightCol">229697</span></p>
		<p class="row"><span class="leftCol">Title</span><span class="rightCol">Licensed Master Social Worker</span></p>
		<p class="row"><span class="leftCol">Agency</span><span class="rightCol">Mental Health, Office of</span></p>
		<p class="row"><span class="leftCol">Location</span><span class="rightCol">Buffalo, NY</span></p>
		<p class="row"><span class="leftCol">Salary Grade</span><span class="rightCol">20</span></p>
		<p class="row"><span class="leftCol">Duties Description</span><span class="rightCol">Provide clinical social work assessments across mobile teams.</span></p>
	</body></html>`
	rawNY, okNY := RunWave2dJobsHTMLMode("state_workforce_boards_html", nyHTML, "https://statejobs.ny.gov/public/vacancyDetailsView.cfm?id=229697")
	if !okNY {
		t.Fatalf("expected NY StateJobs p.row extraction to succeed")
	}
	resNY := wave2dJobsDecodeHTMLResult(t, rawNY)
	if resNY.Title != "Licensed Master Social Worker" || !strings.Contains(resNY.Markdown, "229697") || !strings.Contains(resNY.Markdown, "Mental Health, Office of") || !strings.Contains(resNY.Markdown, "Buffalo, NY") {
		t.Fatalf("unexpected NY StateJobs output: %+v", resNY)
	}
	if _, negNY := RunWave2dJobsHTMLMode("state_workforce_boards_html", `<!doctype html><html><head><title>Error</title></head><body><p>Invalid Vacancy ID requested.</p></body></html>`, "https://statejobs.ny.gov/public/vacancyDetailsView.cfm?id=999999999"); negNY {
		t.Fatalf("expected invalid NY StateJobs vacancy to be rejected")
	}
}

func TestWave2dJobsNormalizeTimestampUnixHandles64BitValues(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{json.Number("1735689600"), "2025-01-01"},    // seconds
		{json.Number("1735689600000"), "2025-01-01"}, // milliseconds (> 32 bits)
		{float64(1735689600000), "2025-01-01"},
		{"1735689600000", "2025-01-01"},
		{json.Number("4102444801"), ""}, // past the 2100 ceiling
		{json.Number("946684799"), ""},  // before 2000
		{json.Number("0"), ""},
		{"not-a-number", ""},
	}
	for _, c := range cases {
		if got := wave2dJobsNormalizeTimestampUnix(c.in); got != c.want {
			t.Errorf("wave2dJobsNormalizeTimestampUnix(%#v) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestUSAJobsJSONLDScalarPathTypes pins the usajobs level-1 JSON-LD reads to scalar values (PRIMITIVES-RFC P30
// `pathTypes: [string, number, bool]`, as on the enterprise-ats-full route). Legacy wave2dJobsNormalizeJobPostingLD
// read every field through a scalar switch, so an array- or object-valued `title`, `name`, location part, salary
// field, date or URL read "" there and must read "" here too, instead of the DSL's first-element path read.
func TestUSAJobsJSONLDScalarPathTypes(t *testing.T) {
	const u = "https://www.usajobs.gov/job/800100201"
	page := func(posting string) string {
		return `<!doctype html><html><head><title>USAJOBS - Job Announcement</title><script type="application/ld+json">` +
			posting + `</script></head><body><main><h1 id="job-title">Announcement</h1></main></body></html>`
	}
	run := func(posting string) (*DeclarativePostFetchResult, bool) {
		raw, ok := RunWave2dJobsHTMLMode("usajobs_html", page(posting), u)
		if !ok {
			return nil, false
		}
		return wave2dJobsDecodeHTMLResult(t, raw), true
	}

	// An array-valued title is ignored, so the string `name` supplies the title.
	res, ok := run(`{"@type":"JobPosting","title":["Array Title"],"name":"Hydrologist","hiringOrganization":"U.S. Geological Survey","description":"Conduct streamflow measurement."}`)
	if !ok {
		t.Fatal("array title with a string name must format")
	}
	if !strings.HasPrefix(res.Title, "Hydrologist") || strings.Contains(res.Markdown, "Array Title") {
		t.Fatalf("array title must be ignored: title=%q markdown=%q", res.Title, res.Markdown)
	}

	// Numbers and booleans are scalars and stay readable.
	if res, ok := run(`{"@type":"JobPosting","title":12345,"hiringOrganization":{"name":"Example Agency"},"description":"Numeric title."}`); !ok || !strings.HasPrefix(res.Title, "12345") {
		t.Fatalf("numeric title must stay readable: ok=%v res=%+v", ok, res)
	}

	// Array- or object-valued fields do not leak into the bullets.
	res, ok = run(`{"@type":"JobPosting","title":"Cartographer","hiringOrganization":{"name":["Array Agency"]},` +
		`"jobLocation":{"address":{"addressLocality":["Array City"],"addressRegion":"VA"}},` +
		`"jobLocationType":["TELECOMMUTE"],"baseSalary":{"currency":["USD"],"value":{"value":[98000],"unitText":"YEAR"}},` +
		`"datePosted":["2026-11-18"],"validThrough":{"v":"12/19/2026"},"url":["https://www.usajobs.gov/job/1"],` +
		`"description":["Array description"]}`)
	if !ok {
		t.Fatal("scalar title with array-valued fields must format")
	}
	for _, leak := range []string{"Array Agency", "Array City", "Remote", "USD", "98000", "2026-11-18", "2026-12-19", "https://www.usajobs.gov/job/1", "Array description"} {
		if strings.Contains(res.Markdown, leak) {
			t.Errorf("non-scalar value %q leaked into the markdown:\n%s", leak, res.Markdown)
		}
	}
	if !strings.Contains(res.Markdown, "VA") {
		t.Errorf("scalar region must still render:\n%s", res.Markdown)
	}

	// With only an array title and no usable name, level 1 yields nothing and the page falls through to the
	// later levels; it must never render the array element as the title.
	if res, ok := run(`{"@type":"JobPosting","title":["Only Array"],"description":"x"}`); ok && strings.Contains(res.Title, "Only Array") {
		t.Fatalf("array-only title must not become the title: %q", res.Title)
	}
}

// The NEOGOV feed cannot filter or page, so a filtered careers URL must not be answered with the agency's full list.
func TestNeogovCareersPageUsesFeedOnlyWithoutFilters(t *testing.T) {
	raw, err := os.ReadFile(resolveManifestPath("neogov"))
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := ParseDeclarativeYAMLManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	for u, want := range map[string]bool{
		"https://www.governmentjobs.com/careers/lacounty":                       true,
		"https://www.governmentjobs.com/careers/lacounty?sort=PostingDate":      true,
		"https://www.governmentjobs.com/careers/lacounty?keywords=nurse":        false,
		"https://www.governmentjobs.com/careers/lacounty?page=2":                false,
		"https://www.governmentjobs.com/careers/lacounty?department%5B0%5D=DHS": false,
		"https://www.governmentjobs.com/careers/lacounty/jobs/4050839-0":        false,
		"https://www.governmentjobs.com/careers/home":                           false,
	} {
		if m, ok := wave2dJobsTestResolveManifest(t, manifest, u); ok != want {
			t.Errorf("%s: matched=%v (%+v), want %v", u, ok, m, want)
		}
	}
}
