package extract

import (
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"
)

func wave3K1DecodeDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal DeclarativeFormattedDoc: %v\nraw=%s", err, raw)
	}
	return &doc
}

func wave3K1ResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func TestWave3RegulatorsManifestsOnDisk(t *testing.T) {
	catK1IDs := []string{
		"dol-enforcement",
		"osha-establishment",
		"nlrb-cases",
		"eeoc-litigation",
		"ftc-cases",
		"fcc-ecfs",
		"fcc-uls",
		"ferc-nrc-dockets",
		"financial-regulators-enforcement",
		"oversight-gov",
	}

	byID := make(map[string]*DeclarativeAdapterManifest, len(catK1IDs))
	for _, id := range catK1IDs {
		raw, err := os.ReadFile(resolveManifestPath(id))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", id, err)
		}
		m, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml): %v", id, err)
		}
		if m.ID != id {
			t.Fatalf("%s.yaml has mismatched id=%q", id, m.ID)
		}
		if m.AuthMode == "detect-only" || m.DetectOnly != nil {
			t.Fatalf("%s.yaml uses retired detect-only", id)
		}
		for _, hr := range m.HTMLRoutes {
			for _, b := range hr.Bullets {
				if strings.ContainsAny(b.Label, "{}") {
					t.Fatalf("%s.yaml bullet label contains {}: %q", id, b.Label)
				}
			}
		}
		byID[id] = m
	}

	// #283 ftc-cases: Crawl-delay: 5 enforcement
	ftc := byID["ftc-cases"]
	if !ftc.StrictRobots || ftc.MinIntervalMs != 5000 || ftc.MaxConcurrent != 1 {
		t.Fatalf("ftc-cases.yaml politeness mismatch: strict_robots=%v min_interval_ms=%d max_concurrent=%d", ftc.StrictRobots, ftc.MinIntervalMs, ftc.MaxConcurrent)
	}

	// #280 osha-establishment: strict_robots + min_interval_ms: 1500
	osha := byID["osha-establishment"]
	if !osha.StrictRobots || osha.MinIntervalMs != 1500 {
		t.Fatalf("osha-establishment.yaml politeness mismatch: strict_robots=%v min_interval_ms=%d", osha.StrictRobots, osha.MinIntervalMs)
	}

	// #286 ferc-nrc-dockets: strict_robots: true
	if !byID["ferc-nrc-dockets"].StrictRobots {
		t.Fatalf("ferc-nrc-dockets.yaml must set strict_robots: true")
	}

	// #284 fcc-ecfs: must NOT claim apps.fcc.gov; keyed route on publicapi.fcc.gov/ecfs/
	ecfs := byID["fcc-ecfs"]
	if ecfs.AuthMode != "key" {
		t.Fatalf("fcc-ecfs.yaml auth_mode=%q want key", ecfs.AuthMode)
	}
	for _, d := range ecfs.Domains {
		if d == "apps.fcc.gov" {
			t.Fatalf("fcc-ecfs.yaml must NOT claim apps.fcc.gov")
		}
	}
	if tm, ok := wave3K1ResolveManifest(t, ecfs, "https://publicapi.fcc.gov/ecfs/filings?limit=2"); !ok || tm.AuthMode != "key" || tm.route.DSLV2 == nil { // gitleaks:allow
		t.Fatalf("fcc-ecfs API route mismatch: ok=%v tm=%+v", ok, tm)
	}

	// #285 fcc-uls: must NOT claim apps.fcc.gov or www.fcc.gov; min_interval_ms: 1000
	uls := byID["fcc-uls"]
	if uls.MinIntervalMs != 1000 {
		t.Fatalf("fcc-uls.yaml min_interval_ms=%d want 1000", uls.MinIntervalMs)
	}
	for _, d := range uls.Domains {
		if d == "apps.fcc.gov" || d == "www.fcc.gov" {
			t.Fatalf("fcc-uls.yaml must NOT claim %q", d)
		}
	}
	// The Socrata /resource/ rows route is dsl: 2; the catalog, views and
	// license-view routes stay on the legacy fcc_uls_json formatter.
	if tm, ok := wave3K1ResolveManifest(t, uls, "https://opendata.fcc.gov/resource/dpvg-tvcx.json?$limit=2"); !ok || tm.route.DSLV2 == nil {
		t.Fatalf("fcc-uls /resource/ route must resolve to a dslV2 spec: ok=%v tm=%+v", ok, tm)
	}
	for _, u := range []string{
		"https://opendata.fcc.gov/api/catalog/v1?q=ULS&limit=3",
		"https://opendata.fcc.gov/api/views/dpvg-tvcx.json",
		"https://data.fcc.gov/api/license-view/basicSearch/getLicenses?searchValue=Verizon&format=json",
	} {
		if tm, ok := wave3K1ResolveManifest(t, uls, u); !ok || tm.ExtractMode() != "fcc_uls_json" {
			t.Fatalf("fcc-uls route mismatch for %s: ok=%v tm=%+v", u, ok, tm)
		}
	}

	// #279 dol-enforcement: keyed route on apiprod.dol.gov/v4/
	dol := byID["dol-enforcement"]
	if dol.AuthMode != "key" {
		t.Fatalf("dol-enforcement.yaml auth_mode=%q want key", dol.AuthMode)
	}
	if tm, ok := wave3K1ResolveManifest(t, dol, "https://apiprod.dol.gov/v4/get/WHD/whd_enforcement/json?limit=2"); !ok || tm.AuthMode != "key" || tm.ExtractMode() != "dol_enforcement_json" {
		t.Fatalf("dol-enforcement API route mismatch: ok=%v tm=%+v", ok, tm)
	}

	// #287 financial-regulators-enforcement: OCC RSS XML route
	fin := byID["financial-regulators-enforcement"]
	tmRSS, okRSS := wave3K1ResolveManifest(t, fin, "https://www.occ.gov/rss/occ_news.xml")
	if !okRSS || tmRSS.route.Extract.XML == nil || tmRSS.route.Extract.XML.Mode != "items_table" {
		t.Fatalf("financial-regulators-enforcement OCC RSS route mismatch: ok=%v tm=%+v", okRSS, tmRSS)
	}
	occRSS := `<?xml version="1.0" encoding="Windows-1252" ?><rss version="2.0"><channel><title>OCC News</title><item><title>Agencies Announce Threshold</title><description>Annual appraisal exemption threshold update.</description><pubDate>25 Nov 2026 15:00:00 -0500</pubDate><link>https://www.occ.gov/news-issuances/news-releases/2026/nr-ia-2026-105.html</link></item></channel></rss>`
	rssDoc, okDoc := formatXMLTwinGo(occRSS, tmRSS.route.Extract.XML, map[string]string{"host": "www.occ.gov"})
	if !okDoc || !strings.Contains(rssDoc.Title, "OCC News") || !strings.Contains(rssDoc.Markdown, "Agencies Announce Threshold") {
		t.Fatalf("OCC RSS XML format failed: ok=%v doc=%+v", okDoc, rssDoc)
	}
}

func TestWave3RegulatorsHTMLExtractorsAndGuardrails(t *testing.T) {
	modes := []string{
		"dol_enforcement_html",
		"osha_establishment_html",
		"nlrb_cases_html",
		"eeoc_litigation_html",
		"ftc_cases_html",
		"fcc_ecfs_html",
		"fcc_uls_html",
		"ferc_nrc_dockets_html",
		"financial_regulators_html",
		"oversight_gov_html",
	}
	for _, m := range modes {
		if !IsWave3RegulatorsHTMLMode(m) {
			t.Fatalf("IsWave3RegulatorsHTMLMode(%q) = false", m)
		}
		if getExternalHTMLModeLazy(m) == nil {
			t.Fatalf("RegisterExternalHTMLModeLazy missing %q", m)
		}
	}

	// #279 DOL HTML positive & empty data.dol.gov React shell rejection
	dolHTML := `<!doctype html><html><head><title>Wage and Hour Division Data | U.S. Department of Labor</title></head><body><main id="main-content"><h1>Wage and Hour Division Enforcement Data</h1><p>Explore FLSA back wages, civil money penalties, and enforcement case records published by the U.S. Department of Labor.</p><a href="https://apiprod.dol.gov/v4/get/WHD/whd_enforcement/json?limit=2">WHD Enforcement API</a></main></body></html>`
	rawDOL, okDOL := RunWave3RegulatorsHTMLMode("dol_enforcement_html", dolHTML, "https://www.dol.gov/agencies/whd/data")
	if !okDOL || !strings.Contains(rawDOL, "Wage and Hour Division") {
		t.Fatalf("dol_enforcement_html failed: ok=%v raw=%s", okDOL, rawDOL)
	}
	if _, okEmpty := RunWave3RegulatorsHTMLMode("dol_enforcement_html", `<!doctype html><html><head><title></title></head><body><div id="root"></div></body></html>`, "https://data.dol.gov/"); okEmpty {
		t.Fatalf("dol_enforcement_html must reject empty data.dol.gov React shell")
	}

	// #280 OSHA HTML positive & CloudFront 403 rejection
	oshaHTML := `<!doctype html><html><head><title>Establishment Search Results | OSHA</title></head><body><main id="main-content"><h1>Establishment Search Results</h1><p>Inspection history for industrial manufacturing establishments in Region 5.</p><table><thead><tr><th>Activity</th><th>Opened</th><th>Establishment</th></tr></thead><tbody><tr><td>1745210</td><td>2026-04-12</td><td>Midwest Metalworks Inc.</td></tr></tbody></table></main></body></html>`
	rawOSHA, okOSHA := RunWave3RegulatorsHTMLMode("osha_establishment_html", oshaHTML, "https://www.osha.gov/pls/imis/establishment.html")
	if !okOSHA || !strings.Contains(rawOSHA, "Midwest Metalworks Inc.") {
		t.Fatalf("osha_establishment_html failed: ok=%v raw=%s", okOSHA, rawOSHA)
	}
	if _, okCF := RunWave3RegulatorsHTMLMode("osha_establishment_html", `<html><head><title>ERROR: The request could not be satisfied</title></head><body><h1>403 ERROR</h1><p>Generated by cloudfront (CloudFront).</p></body></html>`, "https://www.osha.gov/pls/imis/establishment.html"); okCF {
		t.Fatalf("osha_establishment_html must reject CloudFront 403 block")
	}

	// #281 NLRB HTML (including >200KB header padding before <main>) & generic/not-found rejection
	pad := strings.Repeat("<!-- nav -->", 20000)
	nlrbHTML := `<!doctype html><html><head><title>Trader Joe's East Inc. | National Labor Relations Board</title></head><body>` + pad + `<main><div id="block-mainpagecontent"><h1 class="uswds-page-title">Trader Joe's East Inc.</h1><p><b class="margin-right-05">Case Number:</b> 13-CA-394913</p><p><b class="margin-right-05">Date Filed:</b> 09/15/2026</p><p><b class="margin-right-05">Status:</b> Open</p><p><b class="margin-right-05">Region Assigned:</b> Region 13, Chicago, Illinois</p><table><thead><tr><th>Date</th><th>Document</th></tr></thead><tbody><tr><td>2026-09-15</td><td>Charge Filed</td></tr></tbody></table></div></main></body></html>`
	rawNLRB, okNLRB := RunWave3RegulatorsHTMLMode("nlrb_cases_html", nlrbHTML, "https://www.nlrb.gov/case/13-CA-394913")
	if !okNLRB || !strings.Contains(rawNLRB, "13-CA-394913") || !strings.Contains(rawNLRB, "Region 13, Chicago, Illinois") {
		t.Fatalf("nlrb_cases_html failed on padded Drupal page: ok=%v raw=%s", okNLRB, rawNLRB)
	}
	if _, okGen := RunWave3RegulatorsHTMLMode("nlrb_cases_html", `<html><head><title>Cases | National Labor Relations Board</title></head><body><main><h1>Cases</h1><p>Search NLRB case filings.</p></main></body></html>`, "https://www.nlrb.gov/cases-decisions/cases"); okGen {
		t.Fatalf("nlrb_cases_html must reject generic /cases-decisions/cases shell without docket rows or case number")
	}

	// #282 EEOC HTML positive & negative
	eeocHTML := `<!doctype html><html><head><title>Boss Man Tacos to Pay $42,000 | EEOC</title></head><body><main id="main-content"><article><div class="press-release__site-subheading"><span class="press-release__site-subheading-label">Press Release</span> 11-25-2026</div><h1>Boss Man Tacos to Pay $42,000 in EEOC Sexual Harassment Suit</h1><p>The U.S. Equal Employment Opportunity Commission announced a $42,000 federal consent decree resolving Title VII retaliation claims.</p></article></main></body></html>`
	rawEEOC, okEEOC := RunWave3RegulatorsHTMLMode("eeoc_litigation_html", eeocHTML, "https://www.eeoc.gov/newsroom/boss-man-tacos-pay-42000-eeoc-sexual-harassment-suit")
	if !okEEOC || !strings.Contains(rawEEOC, "$42,000") || !strings.Contains(rawEEOC, "11-25-2026") {
		t.Fatalf("eeoc_litigation_html failed: ok=%v raw=%s", okEEOC, rawEEOC)
	}

	// #283 FTC HTML positive & negative
	ftcHTML := `<!doctype html><html><head><title>Banned Debt Collectors | Federal Trade Commission</title></head><body><main id="main-content"><h1>Legal Library: Banned Debt Collectors</h1><div><strong>Matter Number:</strong> <span>192 3088</span></div><p>The Federal Trade Commission maintains a list of individuals and businesses banned from debt collection.</p><a href="/legal-library/browse/cases-proceedings/1923088-example">Phantom Recovery LLC</a></main></body></html>`
	rawFTC, okFTC := RunWave3RegulatorsHTMLMode("ftc_cases_html", ftcHTML, "https://www.ftc.gov/legal-library/browse/cases-proceedings/banned-debt-collectors")
	if !okFTC || !strings.Contains(rawFTC, "192 3088") {
		t.Fatalf("ftc_cases_html failed: ok=%v raw=%s", okFTC, rawFTC)
	}

	// #284 & #285 FCC HTML positive & Akamai 403 rejection
	if _, okAkamai := RunWave3RegulatorsHTMLMode("fcc_ecfs_html", `<html><head><title>Access Denied</title></head><body><h1>Access Denied</h1><p>errors.edgesuite.net</p></body></html>`, "https://www.fcc.gov/ecfs/search/search-filings"); okAkamai {
		t.Fatalf("fcc_ecfs_html must reject Akamai 403")
	}
	ulsHTML := `<!doctype html><html><head><title>ULS License - WQVF475</title></head><body><main><h1>ULS License WQVF475 - Electronic Innovations Inc.</h1><p>Universal Licensing System active license details.</p><table><tr><th>Call Sign</th><th>FRN</th><th>Status</th></tr><tr><td>WQVF475</td><td>0024248098</td><td>Active</td></tr></table></main></body></html>`
	rawULS, okULS := RunWave3RegulatorsHTMLMode("fcc_uls_html", ulsHTML, "https://wireless2.fcc.gov/UlsApp/UlsSearch/license.jsp?licKey=12345")
	if !okULS || !strings.Contains(rawULS, "WQVF475") {
		t.Fatalf("fcc_uls_html failed: ok=%v raw=%s", okULS, rawULS)
	}

	// #286 FERC/NRC HTML positive & Cloudflare / Angular shell rejection
	nrcHTML := `<!doctype html><html><head><title>ADAMS Public Documents | U.S. NRC</title></head><body><main id="main-content"><h1>ADAMS Public Documents</h1><p>Publicly available NRC regulatory records including ML26101A014.</p><table><tr><th>Accession</th><th>Title</th></tr><tr><td>ML26101A014</td><td>Inspection Report</td></tr></table></main></body></html>`
	rawNRC, okNRC := RunWave3RegulatorsHTMLMode("ferc_nrc_dockets_html", nrcHTML, "https://www.nrc.gov/documents-reports/adams-public-documents")
	if !okNRC || !strings.Contains(rawNRC, "ML26101A014") {
		t.Fatalf("ferc_nrc_dockets_html failed: ok=%v raw=%s", okNRC, rawNRC)
	}
	if _, okCFChl := RunWave3RegulatorsHTMLMode("ferc_nrc_dockets_html", `<html><head><title>Just a moment...</title></head><body><script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script></body></html>`, "https://elibrary.ferc.gov/eLibrary/search"); okCFChl {
		t.Fatalf("ferc_nrc_dockets_html must reject Cloudflare challenge")
	}
	if _, okAng := RunWave3RegulatorsHTMLMode("ferc_nrc_dockets_html", `<html><head><title>NRC ADAMS</title></head><body><app-root></app-root></body></html>`, "https://adams-search.nrc.gov/"); okAng {
		t.Fatalf("ferc_nrc_dockets_html must reject unhydrated <app-root></app-root>")
	}

	// #287 CFTC / OCC / FinCEN HTML + OCC 404 marker rejection
	occHTML := `<!doctype html><html><head><title>Third-Party Relationships | OCC</title></head><body><main id="main_content"><p><span class="category">OCC Bulletin 2023-17</span> | <span class="date">June 6, 2023</span></p><h1>Third-Party Relationships: Interagency Guidance on Risk Management</h1><section class="occgov-issuance-content"><h2>Summary</h2><p>The Office of the Comptroller of the Currency issued interagency third-party risk management guidance for national banks and federal savings associations.</p></section></main></body></html>`
	rawOCC, okOCC := RunWave3RegulatorsHTMLMode("financial_regulators_html", occHTML, "https://www.occ.gov/news-issuances/bulletins/2023/bulletin-2023-17.html")
	if !okOCC || !strings.Contains(rawOCC, "2023-17") || !strings.Contains(rawOCC, "Office of the Comptroller of the Currency") {
		t.Fatalf("financial_regulators_html OCC failed: ok=%v raw=%s", okOCC, rawOCC)
	}
	if _, okOCC404 := RunWave3RegulatorsHTMLMode("financial_regulators_html", `<html><head><meta name="rx-contentitemname" content="404"><title>OCC</title></head><body><main><h1>Missing</h1><p>Not available.</p></main></body></html>`, "https://www.occ.gov/news-issuances/missing.html"); okOCC404 {
		t.Fatalf("financial_regulators_html must reject OCC rx-contentitemname=404")
	}

	// #288 Oversight.gov positive & Azure App GW 406 rejection
	ovHTML := `<!doctype html><html><head><title>Reports | Oversight.gov</title></head><body><main id="main-content"><h1>Inspector General Reports</h1><p>Federal Offices of Inspector General audit and evaluation reports.</p><table><tr><th>Title</th><th>OIG</th></tr><tr><td>Cybersecurity Audit</td><td>DOJ OIG</td></tr></table></main></body></html>`
	rawOV, okOV := RunWave3RegulatorsHTMLMode("oversight_gov_html", ovHTML, "https://www.oversight.gov/reports")
	if !okOV || !strings.Contains(rawOV, "DOJ OIG") {
		t.Fatalf("oversight_gov_html failed: ok=%v raw=%s", okOV, rawOV)
	}
	if _, ok406 := RunWave3RegulatorsHTMLMode("oversight_gov_html", `<html><head><title>406 Not Acceptable</title></head><body><p>Bad request. Reference: abc123</p></body></html>`, "https://www.oversight.gov/reports"); ok406 {
		t.Fatalf("oversight_gov_html must reject Azure App GW 406")
	}
}

func TestWave3RegulatorsJSONFormattersAndFixtures(t *testing.T) {
	for _, m := range []string{"dol_enforcement_json", "fcc_uls_json"} {
		if !IsWave3RegulatorsJSONMode(m) {
			t.Fatalf("IsWave3RegulatorsJSONMode(%q) = false", m)
		}
	}

	// 1. DOL OSHA inspection JSON + missing token rejection
	oshaJSON := `{"data":[{"activity_nr":"1745210","estab_name":"Midwest Metalworks","site_city":"Cleveland","site_state":"OH","open_date":"2026-04-12","total_current_penalty":16131,"nr_instances":2}]}`
	rawDOL, okDOL := FormatWave3RegulatorsJSONMode("dol_enforcement_json", []byte(oshaJSON), nil, "https://apiprod.dol.gov/v4/get/OSHA/inspection/json?limit=2")
	if !okDOL || !strings.Contains(rawDOL, "1745210") || !strings.Contains(rawDOL, "16131.00") {
		t.Fatalf("dol_enforcement_json OSHA failed: ok=%v raw=%s", okDOL, rawDOL)
	}
	if _, okErr := FormatWave3RegulatorsJSONMode("dol_enforcement_json", []byte(`{"message":"Missing Authentication Token"}`), nil, "https://apiprod.dol.gov/v4/get/OSHA/inspection/json"); okErr {
		t.Fatalf("dol_enforcement_json must reject Missing Authentication Token")
	}

	// 2. FCC ULS legacy data.fcc.gov + Socrata catalog v1 + Errors.Err rejection
	legacyULS := `{"status":"OK","Licenses":{"totalRows":"1","License":[{"callsign":"WPTJ776","licName":"VERIZON WIRELESS","frn":"0003290673","serviceDesc":"AW - AWS","statusDesc":"Active","expiredDate":"04/15/2031","licDetailURL":"https://wireless2.fcc.gov/UlsApp/UlsSearch/license.jsp?licKey=123"}]}}`
	rawLeg, okLeg := FormatWave3RegulatorsJSONMode("fcc_uls_json", []byte(legacyULS), nil, "https://data.fcc.gov/api/license-view/basicSearch/getLicenses?searchValue=Verizon&format=json")
	if !okLeg || !strings.Contains(rawLeg, "WPTJ776") || !strings.Contains(rawLeg, "VERIZON WIRELESS") {
		t.Fatalf("fcc_uls_json legacy format failed: ok=%v raw=%s", okLeg, rawLeg)
	}
	catULS := `{"resultSetSize":1,"results":[{"resource":{"id":"dpvg-tvcx","name":"ULS Microwave Locations","description":"FCC ULS microwave dataset","updatedAt":"2026-01-15T00:00:00.000Z"},"link":"https://opendata.fcc.gov/d/dpvg-tvcx"}]}`
	rawCat, okCat := FormatWave3RegulatorsJSONMode("fcc_uls_json", []byte(catULS), nil, "https://opendata.fcc.gov/api/catalog/v1?q=ULS")
	if !okCat || !strings.Contains(rawCat, "dpvg-tvcx") || !strings.Contains(rawCat, "ULS Microwave Locations") {
		t.Fatalf("fcc_uls_json catalog format failed: ok=%v raw=%s", okCat, rawCat)
	}
	if _, okErrULS := FormatWave3RegulatorsJSONMode("fcc_uls_json", []byte(`{"status":"Err","Errors":{"Err":{"code":"100","msg":"No records"}}}`), nil, "https://data.fcc.gov/api/license-view/basicSearch/getLicenses"); okErrULS {
		t.Fatalf("fcc_uls_json must reject Errors.Err")
	}

	// 3. Validate the fixtures on disk (fcc-ecfs is `dsl: 2`, covered by the batch-1 goldens)
	type fixtureNeg struct {
		Name     string `json:"name"`
		Status   int    `json:"status"`
		FinalURL string `json:"finalUrl"`
		Payload  string `json:"payload"`
	}
	type fixtureFile struct {
		AdapterID              string       `json:"adapterId"`
		Mode                   string       `json:"mode"`
		InputURL               string       `json:"inputUrl"`
		ExpectedFetchURL       string       `json:"expectedFetchUrl"`
		MockPayload            string       `json:"mockPayload"`
		ExpectTitleIncludes    string       `json:"expectTitleIncludes"`
		ExpectMarkdownIncludes []string     `json:"expectMarkdownIncludes"`
		NegativeCases          []fixtureNeg `json:"negativeCases"`
	}

	fixtures := []struct {
		slug   string
		goMode string
		isJSON bool
	}{
		{"dol-enforcement", "dol_enforcement_json", true},
		{"osha-establishment", "osha_establishment_html", false},
		{"nlrb-cases", "nlrb_cases_html", false},
		{"eeoc-litigation", "eeoc_litigation_html", false},
		{"ftc-cases", "ftc_cases_html", false},
		{"fcc-uls", "fcc_uls_json", true},
		{"ferc-nrc-dockets", "ferc_nrc_dockets_html", false},
		{"financial-regulators-enforcement", "financial_regulators_html", false},
		{"oversight-gov", "oversight_gov_html", false},
	}

	for _, tc := range fixtures {
		raw, err := os.ReadFile(resolveAdapterFixturePath(tc.slug))
		if err != nil {
			t.Fatalf("read fixture %s.json: %v", tc.slug, err)
		}
		var fx fixtureFile
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("parse fixture %s.json: %v", tc.slug, err)
		}
		if fx.AdapterID != tc.slug {
			t.Fatalf("%s.json adapterId=%q want %q", tc.slug, fx.AdapterID, tc.slug)
		}
		if len(fx.NegativeCases) < 4 {
			t.Fatalf("%s.json has %d negativeCases; want >= 4", tc.slug, len(fx.NegativeCases))
		}
		if tc.isJSON {
			out, ok := FormatWave3RegulatorsJSONMode(tc.goMode, []byte(fx.MockPayload), nil, fx.InputURL)
			if !ok {
				t.Fatalf("%s.json golden JSON formatting failed", tc.slug)
			}
			doc := wave3K1DecodeDoc(t, out)
			if fx.ExpectTitleIncludes != "" && !strings.Contains(doc.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s.json title %q missing %q", tc.slug, doc.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(doc.Markdown, needle) {
					t.Fatalf("%s.json markdown missing %q", tc.slug, needle)
				}
			}
			for _, nc := range fx.NegativeCases {
				if _, okNeg := FormatWave3RegulatorsJSONMode(tc.goMode, []byte(nc.Payload), nil, fx.InputURL); okNeg {
					t.Fatalf("%s.json negativeCase %q unexpectedly succeeded", tc.slug, nc.Name)
				}
			}
		} else {
			out, ok := RunWave3RegulatorsHTMLMode(tc.goMode, fx.MockPayload, fx.InputURL)
			if !ok {
				t.Fatalf("%s.json golden HTML extraction failed", tc.slug)
			}
			var res DeclarativePostFetchResult
			if err := json.Unmarshal([]byte(out), &res); err != nil {
				t.Fatalf("%s.json decode PostFetchResult: %v", tc.slug, err)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(res.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s.json title %q missing %q", tc.slug, res.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(res.Markdown, needle) {
					t.Fatalf("%s.json markdown missing %q", tc.slug, needle)
				}
			}
			for _, nc := range fx.NegativeCases {
				targetURL := fx.InputURL
				if nc.FinalURL != "" {
					targetURL = nc.FinalURL
				}
				if _, okNeg := RunWave3RegulatorsHTMLMode(tc.goMode, nc.Payload, targetURL); okNeg {
					t.Fatalf("%s.json negativeCase %q unexpectedly succeeded", tc.slug, nc.Name)
				}
			}
		}
	}

	// Regression tests for P2: F5 BIG-IP ASM (neutral <title>), DataDome var dd=, and 78 KB <div id="root"></div> shells
	f5Shell := `<!doctype html><html><head><title>Notice</title></head><body><p>The requested URL was rejected. Please consult with your administrator.<br>Your support ID is: 12345678901234567890</p></body></html>`
	ddShell := `<!doctype html><html><head><title>Notice</title><script>var dd={'rt':'c','cid':'abc','hsh':'def','t':'fe'};</script></head><body><script src="https://geo.captcha-delivery.com/captcha/?initialCid=abc"></script></body></html>`
	ddMinimalShell := `<!doctype html><html><head><title>Notice</title><script>var dd={};</script></head><body><p>Please enable JS and disable any ad blocker.</p></body></html>`
	largeReactRoot := `<!doctype html><html><head><title>NLRB Case Search</title><style>` + strings.Repeat(".c{margin:0}", 6500) + `</style></head><body><div id="root"></div><script src="/static/js/main.js"></script></body></html>`
	attrFirstReactRoot := `<!doctype html><html><head><title>NLRB Case Search</title><style>` + strings.Repeat(".c{margin:0}", 6500) + `</style></head><body><div class="shell" id="root"></div><script src="/static/js/main.js"></script></body></html>`
	for _, tc := range []struct {
		mode string
		url  string
		html string
		name string
	}{
		{"ftc_cases_html", "https://www.ftc.gov/legal-library/browse/cases-proceedings/example-case", f5Shell, "ftc-f5-asm"},
		{"nlrb_cases_html", "https://www.nlrb.gov/case/01-CA-123456", f5Shell, "nlrb-f5-asm"},
		{"nlrb_cases_html", "https://www.nlrb.gov/case/01-CA-123456", ddShell, "nlrb-datadome"},
		{"nlrb_cases_html", "https://www.nlrb.gov/case/01-CA-123456", largeReactRoot, "nlrb-78kb-div-root"},
		{"nlrb_cases_html", "https://www.nlrb.gov/case/01-CA-123456", attrFirstReactRoot, "nlrb-78kb-attr-div-root"},
		{"bis_entity_list_html", "https://www.bis.gov/entity-list", ddMinimalShell, "bis-datadome-minimal"},
		{"bis_entity_list_html", "https://www.bis.gov/entity-list", attrFirstReactRoot, "bis-78kb-attr-div-root"},
	} {
		if _, ok := RunWave3RegulatorsHTMLMode(tc.mode, tc.html, tc.url); ok {
			t.Fatalf("%s must reject negative shell", tc.name)
		}
	}

	// M7: CFTC >= 16 KB real Drupal release embedding passive challenge-platform script must succeed
	cftcHTML := `<!doctype html><html><head><title>CFTC Charges Entity | CFTC</title><script src="/cdn-cgi/challenge-platform/scripts/jsd/main.js"></script></head><body><main><h1>CFTC Orders Company to Pay Penalty</h1><p>` + strings.Repeat("The Commodity Futures Trading Commission today issued an order filing and settling charges. ", 180) + `</p></main></body></html>`
	if rawCFTC, okCFTC := RunWave3RegulatorsHTMLMode("financial_regulators_html", cftcHTML, "https://www.cftc.gov/PressRoom/PressReleases/9331-26"); !okCFTC || !strings.Contains(rawCFTC, "CFTC Orders Company") {
		t.Fatalf("financial_regulators_html must not false-positive on passive challenge-platform in >=16KB cftc.gov page: ok=%v", okCFTC)
	}
}
