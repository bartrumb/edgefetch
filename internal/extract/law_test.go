package extract

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

func TestWave2cLawManifestsPoliciesAndRoutes(t *testing.T) {
	slugs := []string{
		"congress-gov",
		"regulations-gov",
		"courtlistener",
		"pacer-case-locator",
		"supremecourt-gov",
		"uscode-house",
		"ecfr",
		"state-legislatures",
		"municode",
		"ecode360-general-code",
		"american-legal-publishing",
		"state-court-portals",
	}

	manifests := make(map[string]*DeclarativeAdapterManifest, len(slugs))
	allSlice := make([]DeclarativeAdapterManifest, 0, len(slugs))
	for _, slug := range slugs {
		raw, err := os.ReadFile(resolveManifestPath(slug))
		if err != nil {
			t.Fatalf("read manifest %s: %v", slug, err)
		}
		m, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("parse manifest %s: %v", slug, err)
		}
		if m.ID != slug {
			t.Fatalf("manifest %s id mismatch: got %q", slug, m.ID)
		}
		if m.Category != "public-records" {
			t.Fatalf("manifest %s category=%q, want public-records", slug, m.Category)
		}
		for _, d := range m.Domains {
			if strings.Contains(d, "*") {
				t.Fatalf("manifest %s must not use wildcard domain %q", slug, d)
			}
		}
		for rIdx, r := range m.Routes {
			fu := strings.ToLower(r.Twin.FetchURL)
			if strings.Contains(fu, "/api/versioner/v1/full/") || strings.Contains(fu, "/api/renderer/v1/content/") {
				t.Fatalf("manifest %s route %d references disallowed eCFR route %q", slug, rIdx, fu)
			}
			if strings.Contains(fu, "pluralpolicy.com") || strings.Contains(fu, "unblock.federalregister.gov") {
				t.Fatalf("manifest %s route %d references forbidden cross-domain twin %q", slug, rIdx, fu)
			}
			for _, b := range r.Extract.Bullets {
				if strings.ContainsAny(b.Label, "{}") {
					t.Fatalf("manifest %s bullet label contains template braces: %q", slug, b.Label)
				}
			}
		}
		manifests[slug] = m
		allSlice = append(allSlice, *m)
	}

	if err := ValidateDeclarativeManifestSetClaims(allSlice); err != nil {
		t.Fatalf("ValidateDeclarativeManifests failed: %v", err)
	}

	// #61 congress-gov policy & routes
	if manifests["congress-gov"].MinIntervalMs != 2000 || manifests["congress-gov"].AuthMode != "key" {
		t.Fatalf("congress-gov policy mismatch: minInterval=%d auth=%q", manifests["congress-gov"].MinIntervalMs, manifests["congress-gov"].AuthMode)
	}
	tm, ok := ResolveTwinOnManifest(manifests["congress-gov"], "https://www.congress.gov/bill/118th-congress/house-bill/815")
	if !ok || tm.FetchURL != "https://api.congress.gov/v3/bill/118/hr/815?format=json" {
		t.Fatalf("congress-gov bill twin mismatch: ok=%v tm=%+v", ok, tm)
	}
	tmSen, okSen := ResolveTwinOnManifest(manifests["congress-gov"], "https://www.congress.gov/bill/118th-congress/senate-bill/210")
	if !okSen || tmSen.FetchURL != "https://api.congress.gov/v3/bill/118/s/210?format=json" {
		t.Fatalf("congress-gov senate bill twin mismatch: ok=%v tm=%+v", okSen, tmSen)
	}

	// #62 regulations-gov routes
	regDoc, okReg := ResolveTwinOnManifest(manifests["regulations-gov"], "https://www.regulations.gov/document/FTC-2023-0007-0001")
	if !okReg || regDoc.FetchURL != "https://api.regulations.gov/v4/documents/FTC-2023-0007-0001" {
		t.Fatalf("regulations-gov document twin mismatch: ok=%v tm=%+v", okReg, regDoc)
	}
	regDock, okDock := ResolveTwinOnManifest(manifests["regulations-gov"], "https://www.regulations.gov/docket/FTC-2023-0007")
	if !okDock || regDock.FetchURL != "https://api.regulations.gov/v4/dockets/FTC-2023-0007" {
		t.Fatalf("regulations-gov docket twin mismatch: ok=%v tm=%+v", okDock, regDock)
	}

	// #63 courtlistener routes
	clOp, okCL := ResolveTwinOnManifest(manifests["courtlistener"], "https://www.courtlistener.com/opinion/108713/marbury-v-madison/")
	if !okCL || clOp.FetchURL != "https://www.courtlistener.com/api/rest/v4/clusters/108713/" {
		t.Fatalf("courtlistener opinion twin mismatch: ok=%v tm=%+v", okCL, clOp)
	}

	// #64 pacer-case-locator upgraded to auth_mode: html (public pacer.uscourts.gov + login_wall on pcl/pacer.login)
	if manifests["pacer-case-locator"].AuthMode != "html" || !manifests["pacer-case-locator"].StrictRobots || manifests["pacer-case-locator"].MinIntervalMs < 1500 || len(manifests["pacer-case-locator"].HTMLRoutes) == 0 || manifests["pacer-case-locator"].HTMLRoutes[0].EffectiveMode() != "dsl_v2" {
		t.Fatalf("pacer-case-locator upgraded manifest mismatch: %+v", manifests["pacer-case-locator"])
	}
	if pacerHit := classify.ClassifyDetectOnly("https://ecf.nysd.uscourts.gov/cgi-bin/login.pl", ""); pacerHit.Matched {
		t.Fatalf("expected retired ClassifyDetectOnly to return Matched=false, got %+v", pacerHit)
	}

	// #65 supremecourt-gov policy
	if manifests["supremecourt-gov"].MinIntervalMs != 1000 || !manifests["supremecourt-gov"].StrictRobots {
		t.Fatalf("supremecourt-gov policy mismatch: %+v", manifests["supremecourt-gov"])
	}

	// #66 uscode-house exampleUrls
	uscodeEx := strings.Join(manifests["uscode-house"].ExampleURLs, " ")
	if !strings.Contains(uscodeEx, "/us/usc/t17/s107/") || !strings.Contains(uscodeEx, "/browse.html") {
		t.Fatalf("uscode-house missing verified exampleUrls: %+v", manifests["uscode-house"].ExampleURLs)
	}

	// #67 ecfr strict_robots & allowed routes only
	if !manifests["ecfr"].StrictRobots {
		t.Fatalf("ecfr must set strict_robots: true")
	}
	if badEcfr, okBad := ResolveTwinOnManifest(manifests["ecfr"], "https://www.ecfr.gov/api/versioner/v1/full/2025-01-01/title-16.xml"); okBad || badEcfr != nil {
		t.Fatalf("ecfr must never resolve disallowed full path, got %+v", badEcfr)
	}
	// /current/ pages search the section, part or title the URL names, never the words "title 16".
	const ecfrSearch = "https://www.ecfr.gov/api/search/v1/results?hierarchy%5Btitle%5D=16"
	const ecfrTail = "&date=current&order=hierarchy&per_page=100"
	for path, filter := range map[string]string{
		"title-16":            "",
		"title-16/chapter-II": "",
		"title-16/chapter-II/subchapter-B/part-1512": "&hierarchy%5Bpart%5D=1512",
		"title-16/part-1512/subpart-A":               "&hierarchy%5Bpart%5D=1512",
		"title-16/subpart-B":                         "",
		"title-16/part-":                             "",
	} {
		tm, ok := ResolveTwinOnManifest(manifests["ecfr"], "https://www.ecfr.gov/current/"+path)
		if want := ecfrSearch + filter + ecfrTail; !ok || tm.FetchURL != want {
			t.Errorf("ecfr /current/%s: ok=%v tm=%+v, want %s", path, ok, tm, want)
		}
	}
	// Section pages read the section text from GovInfo's annual edition (eCFR's full-text APIs are robots-disallowed).
	const ecfrSectionText = "https://www.govinfo.gov/link/cfr/16/1512?sectionnum=2&year=mostrecent&link-type=xml"
	for _, path := range []string{
		"title-16/chapter-II/subchapter-C/part-1512/subpart-A/section-1512.2",
		"title-16/section-1512.2",
	} {
		tm, ok := ResolveTwinOnManifest(manifests["ecfr"], "https://www.ecfr.gov/current/"+path)
		if !ok || tm == nil || tm.FetchURL != ecfrSectionText {
			t.Errorf("ecfr /current/%s: ok=%v tm=%+v, want %s", path, ok, tm, ecfrSectionText)
		}
	}

	// #68 state-legislatures routes
	osTwin, okOS := ResolveTwinOnManifest(manifests["state-legislatures"], "https://openstates.org/tx/bills/89/HB1/")
	if !okOS || osTwin.FetchURL != "https://v3.openstates.org/bills/tx/89/HB1" {
		t.Fatalf("openstates bill twin mismatch: ok=%v tm=%+v", okOS, osTwin)
	}
	lsTwin, okLS := ResolveTwinOnManifest(manifests["state-legislatures"], "https://api.legiscan.com/?op=getBill&id=1167968")
	if !okLS || lsTwin.FetchURL != "https://api.legiscan.com/?op=getBill&id=1167968" {
		t.Fatalf("legiscan twin mismatch: ok=%v tm=%+v", okLS, lsTwin)
	}

	// #72 state-court-portals upgraded to auth_mode: html (www.txcourts.gov + research.txcourts.gov; never search.txcourts.gov)
	if manifests["state-court-portals"].AuthMode != "html" || !manifests["state-court-portals"].StrictRobots || manifests["state-court-portals"].MinIntervalMs < 2000 || manifests["state-court-portals"].MaxConcurrent != 1 || len(manifests["state-court-portals"].HTMLRoutes) == 0 || manifests["state-court-portals"].HTMLRoutes[0].EffectiveMode() != "dsl_v2" {
		t.Fatalf("state-court-portals upgraded manifest mismatch: %+v", manifests["state-court-portals"])
	}
	if scHit := classify.ClassifyDetectOnly("https://research.txcourts.gov/CourtRecordsSearch/#!/home", ""); scHit.Matched {
		t.Fatalf("expected retired ClassifyDetectOnly to return Matched=false, got %+v", scHit)
	}
}

func TestWave2cLawJSONExtractorsAndNegatives(t *testing.T) {
	if !IsWave2cLawJSONMode("congress_gov_json") || !IsWave2cLawJSONMode("ecfr_api_json") || IsWave2cLawJSONMode("unknown_json") {
		t.Fatalf("IsWave2cLawJSONMode mismatch")
	}

	mustDecode := func(mode, raw, origURL string) DeclarativeFormattedDoc {
		t.Helper()
		outStr, ok := FormatWave2cLawJSONMode(mode, []byte(raw), nil, origURL)
		if !ok || outStr == "" {
			t.Fatalf("%s failed on %s", mode, origURL)
		}
		var doc DeclarativeFormattedDoc
		if err := json.Unmarshal([]byte(outStr), &doc); err != nil {
			t.Fatalf("%s invalid JSON output: %v", mode, err)
		}
		return doc
	}

	// #61 Congress.gov single bill + 30-item truncation
	billDoc := mustDecode("congress_gov_json", `{"bill":{"congress":118,"type":"HR","number":"815","title":"Making emergency supplemental appropriations","originChamber":"House","introducedDate":"2023-02-02","updateDate":"2024-04-24","legislationUrl":"https://www.congress.gov/bill/118th-congress/house-bill/815","policyArea":{"name":"International Affairs"},"sponsors":[{"fullName":"Rep. Rogers, Harold [R-KY-5]"}],"latestAction":{"actionDate":"2024-04-24","text":"Became Public Law No: 118-50."},"laws":[{"type":"Public Law","number":"118-50"}]}}`, "https://api.congress.gov/v3/bill/118/hr/815?format=json")
	if !strings.Contains(billDoc.Markdown, "HR 815") || !strings.Contains(billDoc.Markdown, "118-50") {
		t.Fatalf("unexpected congress bill markdown: %s", billDoc.Markdown)
	}
	var billsItems []string
	for i := 1; i <= 30; i++ {
		billsItems = append(billsItems, fmt.Sprintf(`{"congress":118,"type":"HR","number":"%d","title":"Bill %d","updateDate":"2024-01-15"}`, i, i))
	}
	billsList := mustDecode("congress_gov_json", `{"bills":[`+strings.Join(billsItems, ",")+`],"pagination":{"count":30}}`, "https://api.congress.gov/v3/bill/118")
	if len(billsList.Records) != 25 || billsList.Truncated == nil || !*billsList.Truncated || billsList.NextCursor == "" {
		t.Fatalf("expected 25 capped congress bills, got len=%d trunc=%v", len(billsList.Records), billsList.Truncated)
	}

	// #62 Regulations.gov JSON:API document
	regDoc := mustDecode("regulations_gov_json", `{"data":{"id":"FTC-2023-0007-0001","type":"documents","links":{"self":"https://api.regulations.gov/v4/documents/FTC-2023-0007-0001"},"attributes":{"title":"Non-Compete Clause Rule","docketId":"FTC-2023-0007","documentType":"Proposed Rule","agencyId":"FTC","postedDate":"2023-01-19T05:00:00Z","openForComment":false,"frDocNum":"2023-00414","fileFormats":[{"fileUrl":"https://downloads.regulations.gov/FTC-2023-0007-0001/content.pdf","format":"pdf"}]}}}`, "https://api.regulations.gov/v4/documents/FTC-2023-0007-0001")
	if !strings.Contains(regDoc.Markdown, "Non-Compete Clause Rule") || !strings.Contains(regDoc.Markdown, "FTC-2023-0007") {
		t.Fatalf("unexpected regulations markdown: %s", regDoc.Markdown)
	}

	// #63 CourtListener court + paginated list
	clCourt := mustDecode("courtlistener_v4_json", `{"id":"scotus","short_name":"Supreme Court","full_name":"Supreme Court of the United States","citation_string":"U.S.","jurisdiction":"F","url":"https://www.supremecourt.gov/","start_date":"1789-09-24"}`, "https://www.courtlistener.com/api/rest/v4/courts/scotus/")
	if !strings.Contains(clCourt.Markdown, "Supreme Court of the United States") || clCourt.Records[0]["citationString"] != "U.S." {
		t.Fatalf("unexpected courtlistener court doc: %+v", clCourt)
	}

	// #67 eCFR titles, structure, ancestry, versions, search
	var titleItems []string
	for i := 1; i <= 30; i++ {
		titleItems = append(titleItems, fmt.Sprintf(`{"number":%d,"name":"Title %d","latest_amended_on":"2025-01-01","up_to_date_as_of":"2025-01-15","reserved":false}`, i, i))
	}
	ecfrTitles := mustDecode("ecfr_api_json", `{"titles":[`+strings.Join(titleItems, ",")+`]}`, "https://www.ecfr.gov/api/versioner/v1/titles.json")
	if len(ecfrTitles.Records) != 25 || ecfrTitles.Total == nil || *ecfrTitles.Total != 30 {
		t.Fatalf("expected 25/30 eCFR titles, got %d", len(ecfrTitles.Records))
	}
	ecfrSearch := mustDecode("ecfr_api_json", `{"results":[{"starts_on":"2025-01-01","type":"Section","hierarchy":{"title":"16","part":"1512","section":"1512.18"},"headings":{"section":"Tests and test procedures"},"full_text_excerpt":"<strong>Bicycle</strong> braking <script>alert(1)</script> requirements."}],"meta":{"total_count":1,"description":"bicycle"}}`, "https://www.ecfr.gov/api/search/v1/results?query=bicycle")
	if !strings.Contains(ecfrSearch.Markdown, "16 CFR 1512.18") || strings.Contains(ecfrSearch.Markdown, "<script>") {
		t.Fatalf("unexpected ecfr search markdown: %s", ecfrSearch.Markdown)
	}

	// #68 State Legislatures (Open States v3 + LegiScan)
	osBill := mustDecode("state_legislatures_json", `{"id":"ocd-bill/1","session":"89","jurisdiction":{"name":"Texas"},"identifier":"HB 1","title":"General Appropriations Bill","subject":["Budget"],"updated_at":"2025-02-01T12:00:00Z","openstates_url":"https://openstates.org/tx/bills/89/HB%201/"}`, "https://v3.openstates.org/bills/tx/89/HB%201")
	if !strings.Contains(osBill.Markdown, "HB 1") || !strings.Contains(osBill.Markdown, "Texas") {
		t.Fatalf("unexpected openstates markdown: %s", osBill.Markdown)
	}
	lsBill := mustDecode("state_legislatures_json", `{"status":"OK","bill":{"bill_id":1167968,"bill_number":"HB1","state":"TX","title":"Relating to state finance","status_date":"2025-03-10","url":"https://legiscan.com/TX/bill/HB1/2025","sponsors":[{"name":"Jane Doe"}]}}`, "https://api.legiscan.com/?op=getBill&id=1167968")
	if !strings.Contains(lsBill.Markdown, "HB1") || !strings.Contains(lsBill.Markdown, "Relating to state finance") {
		t.Fatalf("unexpected legiscan markdown: %s", lsBill.Markdown)
	}

	// #69 Municode JSON is `dsl: 2` (covered by the batch-1 goldens).

	// Negative JSON error payloads MUST return ("", false)
	negatives := []struct {
		mode string
		body string
		url  string
	}{
		{"congress_gov_json", `{"error":{"code":"API_KEY_MISSING","message":"No api_key was supplied"}}`, "https://api.congress.gov/v3/bill/118/hr/815"},
		{"regulations_gov_json", `{"errors":[{"status":"404","title":"Not Found"}]}`, "https://api.regulations.gov/v4/documents/BAD"},
		{"courtlistener_v4_json", `{"detail":"Authentication credentials were not provided."}`, "https://www.courtlistener.com/api/rest/v4/clusters/108713/"},
		{"ecfr_api_json", `{"error":"Not Found"}`, "https://www.ecfr.gov/api/versioner/v1/ancestry/2025-01-01/title-99.json"},
		{"state_legislatures_json", `{"status":"ERROR","alert":{"message":"Invalid API key"}}`, "https://api.legiscan.com/?op=getBill&id=1"},
		{"state_legislatures_json", `{"detail":"Must provide API Key as ?apikey or X-API-KEY"}`, "https://v3.openstates.org/jurisdictions"},
	}
	for _, tc := range negatives {
		if got, ok := FormatWave2cLawJSONMode(tc.mode, []byte(tc.body), nil, tc.url); ok || got != "" {
			t.Fatalf("%s expected error payload rejection, got ok=%v out=%s", tc.mode, ok, got)
		}
	}
}

func TestWave2cLawHTMLExtractorsAndNegatives(t *testing.T) {
	if !IsWave2cLawHTMLMode("supremecourt_html") || !IsWave2cLawHTMLMode("uscode_house_html") || IsWave2cLawHTMLMode("unknown_html") {
		t.Fatalf("IsWave2cLawHTMLMode mismatch")
	}

	mustHTML := func(mode, rawHTML, baseURL string) DeclarativePostFetchResult {
		t.Helper()
		outStr, ok := RunWave2cLawHTMLMode(mode, rawHTML, baseURL)
		if !ok || outStr == "" {
			t.Fatalf("%s failed on %s", mode, baseURL)
		}
		var res DeclarativePostFetchResult
		if err := json.Unmarshal([]byte(outStr), &res); err != nil {
			t.Fatalf("%s invalid JSON output: %v", mode, err)
		}
		return res
	}

	// #65 Supreme Court Docket + Slip Opinions + Orders
	docketHTML := `<!doctype html><html><head><title>Docket for 23-939</title><meta name="Term" content="2024"><meta name="CaseNumber" content="23-939"><meta name="Petitioner" content="Smith"><meta name="Respondent" content="United States"><meta name="Docketed" content="February 28, 2024"></head><body><table id="docketinfo"><tr><td>Lower Ct:</td><td>United States Court of Appeals for the Ninth Circuit</td></tr></table><div id="proceedings"><table class="ProceedingItem"><tr><td class="ProceedingDate">Feb 28 2024</td><td>Petition for a writ of certiorari filed. <span class="documentlinks"><a class="documentanchor" href="https://www.supremecourt.gov/DocketPDF/23/23-939/pet.pdf">Petition</a></span></td></tr></table></div></body></html>`
	docketRes := mustHTML("supremecourt_html", docketHTML, "https://www.supremecourt.gov/docket/docketfiles/html/public/23-939.html")
	if docketRes.ExtractorID != "supremecourt-gov" || !strings.Contains(docketRes.Markdown, "Smith v. United States") || !strings.Contains(docketRes.Markdown, "23-939") {
		t.Fatalf("unexpected supremecourt docket output: %+v", docketRes)
	}

	slipHTML := `<!doctype html><html><body><div id="pagetitle"><h3>Opinions of the Court - 2024</h3></div><table class="table table-bordered"><tr><th>R-</th><th>Date</th><th>Docket</th><th>Name</th><th>J.</th><th>Citation</th></tr><tr><td>1</td><td>11/04/24</td><td>23-939</td><td><a href="/opinions/24pdf/23-939.pdf">Smith v. United States</a></td><td>K</td><td>604 U.S. ___</td></tr></table></body></html>`
	slipRes := mustHTML("supremecourt_html", slipHTML, "https://www.supremecourt.gov/opinions/slipopinion/24")
	if !strings.Contains(slipRes.Markdown, "Smith v. United States") || !strings.Contains(slipRes.Markdown, "604 U.S.") {
		t.Fatalf("unexpected supremecourt slip opinion output: %+v", slipRes)
	}

	ordersHTML := `<!doctype html><html><body><div id="pagetitle"><h3>Orders of the Court - Term Year 2024</h3></div><div class="card-body"><div class="column2"><div><a href="/orders/courtorders/110424zor.pdf">11/04/2024 Order List</a></div></div></div></body></html>`
	ordersRes := mustHTML("supremecourt_html", ordersHTML, "https://www.supremecourt.gov/orders/ordersofthecourt/24")
	if !strings.Contains(ordersRes.Markdown, "Order List") {
		t.Fatalf("unexpected supremecourt orders output: %+v", ordersRes)
	}

	// #66 US Code section + browse
	uscHTML := `<!doctype html><html><head><title>17 USC 107</title></head><body><div class="contextHeadline">17 U.S.C. 107 - Limitations on exclusive rights: Fair use</div><div class="lawsInEffect">Text contains those laws in effect through Public Law 119-142 (November 10, 2026).</div><div class="titleExpcite">TITLE 17—COPYRIGHTS</div><div class="statutory-body-container"><p class="statutory-body">Notwithstanding the provisions of sections 106 and 106A, the fair use of a copyrighted work is not an infringement of copyright.</p></div><p class="source-credit">(Pub. L. 94-553, title I, § 101, Oct. 19, 1976, 90 Stat. 2546.)</p></body></html>`
	uscRes := mustHTML("uscode_house_html", uscHTML, "https://uscode.house.gov/us/usc/t17/s107/")
	if uscRes.ExtractorID != "uscode-house" || !strings.Contains(uscRes.Markdown, "Fair use") || !strings.Contains(uscRes.Markdown, "Pub. L. 94-553") {
		t.Fatalf("unexpected uscode output: %+v", uscRes)
	}
	if len(uscRes.Records) != 1 {
		t.Fatalf("expected 1 uscode record, got %d", len(uscRes.Records))
	}
	if _, hasCurrency := uscRes.Records[0]["currency"]; hasCurrency {
		t.Fatalf("uscode-house must NOT put lawsInEffect prose in rec[\"currency\"]")
	}
	if got, _ := uscRes.Records[0]["lawsInEffect"].(string); !strings.Contains(got, "Public Law 119-142") {
		t.Fatalf("uscode-house rec[\"lawsInEffect\"] = %q, want Public Law 119-142", got)
	}

	uscBrowseHTML := `<!doctype html><html><head><title>Search &amp; Browse - US Code</title></head><body><div id="content"><div class="browse-titles"><details class="tree-title"><summary>Front Matter</summary><ul class="tree-sections"><li><a href="static/constitution.html">Constitution of the United States</a></li></ul></details><div id="titles-list"><details class="tree-title" data-lazy-title="1"><summary>* Title 1 — GENERAL PROVISIONS</summary><ul class="tree-sections"><li><a href="us/usc/t1/frontmatter/">TITLE 1—Front Matter</a></li></ul></details><details class="tree-title" data-lazy-title="17"><summary>* Title 17 — COPYRIGHTS</summary><ul class="tree-sections"><li><a href="us/usc/t17/frontmatter/">TITLE 17—Front Matter</a></li></ul></details></div></div></div></body></html>`
	uscBrowseRes := mustHTML("uscode_house_html", uscBrowseHTML, "https://uscode.house.gov/browse.html")
	if uscBrowseRes.ExtractorID != "uscode-house" || len(uscBrowseRes.Records) < 3 || !strings.Contains(uscBrowseRes.Markdown, "TITLE 17") {
		t.Fatalf("unexpected uscode browse.html output: %+v", uscBrowseRes)
	}

	// #70 eCode360 & #71 American Legal Publishing
	ec360 := mustHTML("ecode360_html", `<!doctype html><html><body><h1 class="chapterTitle">Chapter 120: Bicycles and Micromobility</h1><div class="section"><span class="sectionNum">§ 120-1</span> <span class="sectionTitle">Helmets</span><div class="sectionBody">Riders under 14 must wear approved helmets.</div></div></body></html>`, "https://ecode360.com/NY0101")
	if ec360.ExtractorID != "ecode360-general-code" || !strings.Contains(ec360.Markdown, "§ 120-1") {
		t.Fatalf("unexpected ecode360 output: %+v", ec360)
	}
	amlegal := mustHTML("amlegal_html", `<!doctype html><html><body><h1 class="code-title">San Francisco Transportation Code</h1><div class="document-content"><div class="law-section"><h2 class="section-title">Sec. 7.2.12 Bicycle Lanes</h2><p>Parking in a designated bicycle lane is prohibited.</p></div></div></body></html>`, "https://codelibrary.amlegal.com/codes/san_francisco/latest/overview")
	if amlegal.ExtractorID != "american-legal-publishing" || !strings.Contains(amlegal.Markdown, "Bicycle Lanes") {
		t.Fatalf("unexpected amlegal output: %+v", amlegal)
	}

	// Negative HTML shells MUST all return ("", false)
	negHTML := []struct {
		mode string
		html string
		url  string
	}{
		{"congress_gov_html", `<!doctype html><html><head><title>Just a moment...</title></head><body><div class="cf-browser-verification">Checking your browser</div></body></html>`, "https://www.congress.gov/bill/118th-congress/house-bill/815"},
		{"regulations_gov_html", `<html><head><title>ERROR: The request could not be satisfied</title></head><body><h1>403 ERROR</h1><p>Generated by cloudfront (CloudFront)</p></body></html>`, "https://www.regulations.gov/document/FTC-2023-0007-0001"},
		{"courtlistener_html", `<html><head><title>Human Verification</title></head><body><div id="aws-waf-captcha"></div></body></html>`, "https://www.courtlistener.com/opinion/108713/marbury-v-madison/"},
		{"supremecourt_html", `<!doctype html><html><head><title>404 - Page Not Found</title></head><body><h1>404 - Page Not Found</h1></body></html>`, "https://www.supremecourt.gov/opinions/24pdf/23-939_missing.pdf"},
		{"uscode_house_html", `<!doctype html><html><head><title>Page Not Found - US Code</title></head><body><div id="content"></div></body></html>`, "https://uscode.house.gov/view.xhtml?req=missing"},
		{"municode_html", `<!doctype html><html><head><title>Municode Library</title></head><body><ui-view></ui-view><script src="/app.js"></script></body></html>`, "https://library.municode.com/tx/austin/codes/code_of_ordinances"},
		{"ecode360_html", `<!doctype html><html><head><title>Just a moment...</title></head><body><div id="challenge-platform"></div></body></html>`, "https://ecode360.com/NY0101"},
		{"amlegal_html", `<!doctype html><html><head><title>Access Denied</title></head><body><h1>Access Denied</h1></body></html>`, "https://codelibrary.amlegal.com/codes/san_francisco/latest/overview"},
		{"ecode360_html", `<html><head><title>Error</title></head><body><h1>Error</h1><p>Request failed.</p></body></html>`, "https://ecode360.com/error"},
	}
	for _, tc := range negHTML {
		if got, ok := RunWave2cLawHTMLMode(tc.mode, tc.html, tc.url); ok || got != "" {
			t.Fatalf("%s expected negative shell rejection for %s, got ok=%v out=%s", tc.mode, tc.url, ok, got)
		}
	}
}
