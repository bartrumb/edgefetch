package extract

import (
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"
)

func TestWave2cMoneyManifestsAndSamFpdsSeparation(t *testing.T) {
	reg, err := loadRegistryFromFS(os.DirFS(".").(fs.ReadDirFS))
	if err != nil {
		t.Fatalf("loadRegistryFromFS failed: %v", err)
	}

	expectedIDs := []string{
		"fec",
		"senate-lda",
		"sam-gov",
		"grants-gov",
		"fpds-sam-contract-awards",
		"treasury-fiscal-data",
		"propublica-nonprofits",
		"irs-teos",
		"fdic-bankfind",
		"ncua-credit-unions",
		"finra-brokercheck",
		"cfpb-complaints",
		"opencorporates",
		"state-sos-business",
	}
	for _, id := range expectedIDs {
		m, ok := reg.byID[id]
		if !ok || m == nil {
			t.Fatalf("missing Category J manifest %q in manifests/", id)
		}
		if len(m.ExampleURLs) == 0 {
			t.Fatalf("manifest %q has empty exampleUrls", id)
		}
		if id == "finra-brokercheck" {
			if m.AuthMode != "pub" || m.MinIntervalMs < 1000 || len(m.Routes) < 3 || len(m.HTMLRoutes) == 0 {
				t.Fatalf("finra-brokercheck must be upgraded to auth_mode=pub with routes + htmlRoutes: %+v", m)
			}
			if tm, ok := resolveDeclarativeTwinWithRegistry(reg, "https://brokercheck.finra.org/individual/summary/810315", DeclarativeResolveOptions{}); !ok || tm.FetchURL != "https://api.brokercheck.finra.org/search/individual/810315" {
				t.Fatalf("finra-brokercheck individual twin mismatch: ok=%v tm=%+v", ok, tm)
			}
			continue
		}
		if id == "state-sos-business" {
			// CA bizfileonline.sos.ca.gov twin routes are behind Incapsula WAF, so live exampleUrls use comptroller.texas.gov HTML.
			if caTwin, okCA := resolveDeclarativeTwinWithRegistry(reg, "https://bizfileonline.sos.ca.gov/search/business/8600001", DeclarativeResolveOptions{}); !okCA || caTwin == nil || caTwin.AdapterID != id {
				t.Fatalf("state-sos-business CA twin route failed: ok=%v match=%+v", okCA, caTwin)
			}
			continue
		}
		if len(m.Routes) > 0 {
			resolvedAny := false
			for _, ex := range m.ExampleURLs {
				if match, okM := resolveDeclarativeTwinWithRegistry(reg, ex, DeclarativeResolveOptions{}); okM && match != nil {
					if match.AdapterID != id {
						t.Fatalf("exampleUrl %q resolved to %q instead of %q", ex, match.AdapterID, id)
					}
					resolvedAny = true
				}
			}
			if !resolvedAny {
				t.Fatalf("twin-capable manifest %q failed to resolve any exampleUrl: %v", id, m.ExampleURLs)
			}
		}
	}

	// Collision-free #75 sam-gov vs #77 fpds-sam-contract-awards routing
	samOpp, okOpp := resolveDeclarativeTwinWithRegistry(reg, "https://sam.gov/opp/sam-opp-75001/view", DeclarativeResolveOptions{})
	if !okOpp || samOpp.AdapterID != "sam-gov" || samOpp.FetchURL != "https://api.sam.gov/opportunities/v2/search?noticeid=sam-opp-75001" {
		t.Fatalf("unexpected sam.gov opp match: ok=%v match=%+v", okOpp, samOpp)
	}
	samDirectOpp, okDOpp := resolveDeclarativeTwinWithRegistry(reg, "https://api.sam.gov/opportunities/v2/search?limit=1", DeclarativeResolveOptions{})
	if !okDOpp || samDirectOpp.AdapterID != "sam-gov" {
		t.Fatalf("expected api.sam.gov/opportunities to route to sam-gov, got ok=%v match=%+v", okDOpp, samDirectOpp)
	}
	samEntity, okEnt := resolveDeclarativeTwinWithRegistry(reg, "https://api.sam.gov/prod/entity-information/v3/entities?ueiSAM=ABC123", DeclarativeResolveOptions{})
	if !okEnt || samEntity.AdapterID != "sam-gov" {
		t.Fatalf("expected api.sam.gov/prod/entity-information to route to sam-gov, got ok=%v match=%+v", okEnt, samEntity)
	}
	samAwards, okAwards := resolveDeclarativeTwinWithRegistry(reg, "https://api.sam.gov/contract-awards/v1/search?limit=1", DeclarativeResolveOptions{})
	if !okAwards || samAwards.AdapterID != "fpds-sam-contract-awards" || samAwards.AuthMode != "key" {
		t.Fatalf("expected api.sam.gov/contract-awards to route to fpds-sam-contract-awards (key), got ok=%v match=%+v", okAwards, samAwards)
	}
	fpdsAtom, okAtom := resolveDeclarativeTwinWithRegistry(reg, "https://www.fpds.gov/ezsearch/FEEDS/ATOM?FEEDNAME=PUBLIC&q=LAST_MOD_DATE:[2026/06/25,2026/06/26]", DeclarativeResolveOptions{})
	if !okAtom || fpdsAtom.AdapterID != "fpds-sam-contract-awards" || fpdsAtom.AuthMode != "pub" || !strings.Contains(fpdsAtom.FetchURL, "FEEDNAME=PUBLIC") {
		t.Fatalf("expected fpds Atom route (authMode=pub, FEEDNAME=PUBLIC), got ok=%v match=%+v", okAtom, fpdsAtom)
	}

	// #74 senate-lda live lda.gov + Crawl-delay 4000ms + strict_robots
	ldaMatch, okLDA := resolveDeclarativeTwinWithRegistry(reg, "https://lda.gov/filings/public/filing/a934e791-d564-4fd3-8b78-041f8cfcf115/", DeclarativeResolveOptions{})
	if !okLDA || ldaMatch.AdapterID != "senate-lda" || ldaMatch.AuthMode != "pub" || ldaMatch.MinIntervalMs != 4000 || !ldaMatch.StrictRobots {
		t.Fatalf("unexpected senate-lda match: ok=%v match=%+v", okLDA, ldaMatch)
	}
	if ldaMatch.FetchURL != "https://lda.gov/api/v1/filings/a934e791-d564-4fd3-8b78-041f8cfcf115/" {
		t.Fatalf("unexpected senate-lda fetchUrl: %q", ldaMatch.FetchURL)
	}

	// #76 grants-gov POST + JSON requestBody
	grantsMatch, okGrants := resolveDeclarativeTwinWithRegistry(reg, "https://www.grants.gov/search-results-detail/357601", DeclarativeResolveOptions{})
	if !okGrants || grantsMatch.AdapterID != "grants-gov" || grantsMatch.Method != "POST" || grantsMatch.ContentType != "application/json" || grantsMatch.RequestBody != `{"opportunityId":357601}` {
		t.Fatalf("unexpected grants-gov POST match: ok=%v match=%+v", okGrants, grantsMatch)
	}

	// #81 fdic-bankfind 1000ms pacing + direct api.fdic.gov
	fdicMatch, okFDIC := resolveDeclarativeTwinWithRegistry(reg, "https://www.fdic.gov/resources/resolutions/bank-failures/", DeclarativeResolveOptions{})
	if !okFDIC || fdicMatch.AdapterID != "fdic-bankfind" || fdicMatch.MinIntervalMs != 1000 || !strings.HasPrefix(fdicMatch.FetchURL, "https://api.fdic.gov/banks/") {
		t.Fatalf("unexpected fdic-bankfind match: ok=%v match=%+v", okFDIC, fdicMatch)
	}

	// #80, #82, #86 strict_robots + pacing
	if !reg.byID["irs-teos"].StrictRobots || !reg.byID["ncua-credit-unions"].StrictRobots || !reg.byID["state-sos-business"].StrictRobots {
		t.Fatalf("expected strict_robots=true on irs-teos, ncua-credit-unions, state-sos-business")
	}
	if reg.byID["state-sos-business"].MinIntervalMs < 2000 || reg.byID["state-sos-business"].MaxConcurrent != 1 {
		t.Fatalf("expected state-sos-business minInterval>=2000 & maxConcurrent=1")
	}
}

func wave2cMoneyLoadManifest(t *testing.T, slug string) *DeclarativeAdapterManifest {
	t.Helper()
	raw, err := os.ReadFile(resolveManifestPath(slug))
	if err != nil {
		t.Fatalf("read %s manifest: %v", slug, err)
	}
	m, err := ParseDeclarativeYAMLManifest(raw)
	if err != nil {
		t.Fatalf("parse %s manifest: %v", slug, err)
	}
	return m
}

func TestWave2cMoneyModePredicatesAndJSONExtractors(t *testing.T) {
	jsonModes := []string{
		"fec_json", "senate_lda_json", "sam_gov_json", "grants_gov_json",
		"fpds_sam_awards_json", "treasury_fiscal_json", "propublica_nonprofit_json",
		"irs_teos_json", "opencorporates_json", "state_sos_json",
	}
	for _, m := range jsonModes {
		if !IsWave2cMoneyJSONMode(m) {
			t.Fatalf("IsWave2cMoneyJSONMode(%q) = false", m)
		}
	}
	if IsWave2cMoneyJSONMode("unknown_json") {
		t.Fatalf("unexpected true for unknown_json")
	}
	if !IsWave2cMoneyTextMode("fpds_atom_xml") || IsWave2cMoneyTextMode("other") {
		t.Fatalf("unexpected IsWave2cMoneyTextMode result")
	}

	// #73 FEC candidate + pagination cap <= 25
	var fecItems []string
	for i := 1; i <= 30; i++ {
		fecItems = append(fecItems, fmt.Sprintf(`{"candidate_id":"S8FL%05d","name":"CANDIDATE %d","party":"DEM","office":"S","state":"FL","cycles":[2026]}`, i, i))
	}
	fecSearchJSON := `{"pagination":{"count":30},"results":[` + strings.Join(fecItems, ",") + `]}`
	fecDoc, okFEC := FormatWave2cMoneyJSONDoc("fec_json", []byte(fecSearchJSON), nil, "https://api.open.fec.gov/v1/candidates/")
	if !okFEC || fecDoc == nil || len(fecDoc.Records) != 25 || fecDoc.Total == nil || *fecDoc.Total != 30 || fecDoc.Truncated == nil || !*fecDoc.Truncated {
		t.Fatalf("expected FEC search capped at 25/30, got ok=%v doc=%+v", okFEC, fecDoc)
	}
	fecSingleMD, okSingleFEC := FormatWave2cMoneyJSONMode("fec_json", []byte(`{"results":[{"candidate_id":"S8FL00216","name":"BARTLETT, HAMILTON ALLEN SMITH","party_full":"DEMOCRATIC PARTY","office_full":"Senate","state":"FL","cycles":[2018]}]}`), nil, "https://www.fec.gov/data/candidate/S8FL00216/")
	if !okSingleFEC || !strings.Contains(fecSingleMD, "S8FL00216") || !strings.Contains(fecSingleMD, "DEMOCRATIC PARTY") {
		t.Fatalf("FEC single candidate failed: ok=%v md=%s", okSingleFEC, fecSingleMD)
	}

	// #74 Senate LDA
	ldaMD, okLDA := FormatWave2cMoneyJSONMode("senate_lda_json", []byte(`{"filing_uuid":"a934e791-d564-4fd3-8b78-041f8cfcf115","filing_type_display":"1st Quarter - Report","filing_year":2026,"expenses":"40000.00","dt_posted":"2026-04-20T14:30:00Z","registrant":{"name":"Civic Grid Advisors LLC"},"client":{"name":"Clean Grid Coalition"},"lobbying_activities":[{"general_issue_code_display":"Energy/Nuclear","description":"Grid modernization"}]}`), nil, "https://lda.gov/api/v1/filings/a934e791-d564-4fd3-8b78-041f8cfcf115/")
	if !okLDA || !strings.Contains(ldaMD, "$40,000.00") || !strings.Contains(ldaMD, "Clean Grid Coalition") {
		t.Fatalf("Senate LDA single failed: ok=%v md=%s", okLDA, ldaMD)
	}

	// #75 SAM.gov opportunities + #77 SAM contract awards
	samMD, okSAM := FormatWave2cMoneyJSONMode("sam_gov_json", []byte(`{"totalRecords":1,"opportunitiesData":[{"noticeId":"sam-opp-75001","title":"Edge Telemetry Modernization","solicitationNumber":"SOL-75001","fullParentPathName":"DEPT OF INTERIOR","postedDate":"2026-10-15"}]}`), nil, "https://sam.gov/opp/sam-opp-75001/view")
	if !okSAM || !strings.Contains(samMD, "SOL-75001") {
		t.Fatalf("SAM opportunities failed: ok=%v md=%s", okSAM, samMD)
	}
	samAwardMD, okAward := FormatWave2cMoneyJSONMode("fpds_sam_awards_json", []byte(`{"totalRecords":1,"awardSummary":[{"piid":"140D0426F7701","title":"Telemetry Contract","recipientName":"Acme Systems","obligatedAmount":425000,"dateSigned":"2026-06-25"}]}`), nil, "https://api.sam.gov/contract-awards/v1/search?limit=1")
	if !okAward || !strings.Contains(samAwardMD, "140D0426F7701") || !strings.Contains(samAwardMD, "$425,000.00") {
		t.Fatalf("SAM contract awards failed: ok=%v md=%s", okAward, samAwardMD)
	}

	// #76 Grants.gov (honest range fallback when floor absent)
	grantsMD, okGrants := FormatWave2cMoneyJSONMode("grants_gov_json", []byte(`{"errorcode":0,"msg":"Webservice Succeeds","data":{"id":357601,"opportunityNumber":"FOA-76","opportunityTitle":"Regional Innovation Engines","owningAgencyCode":"NSF","synopsis":{"agencyName":"National Science Foundation","awardCeiling":15000000}}}`), nil, "https://www.grants.gov/search-results-detail/357601")
	if !okGrants || !strings.Contains(grantsMD, "$15,000,000.00") || strings.Contains(grantsMD, "N/A") {
		t.Fatalf("Grants.gov failed or leaked N/A: ok=%v md=%s", okGrants, grantsMD)
	}

	// #77 FPDS Atom XML
	fpdsXML := `<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom"><title>FPDS-NG Feed</title><entry><title>MOD 0 TO 140D0426F7701</title><link href="https://www.fpds.gov/ezsearch/FEEDS/ATOM?FEEDNAME=PUBLIC"/><modified>2026-06-25T12:00:00Z</modified><content xmlns:ns1="https://www.fpds.gov/FPDS"><ns1:award><ns1:awardID><ns1:awardContractID><ns1:agencyID name="DEPT OF INTERIOR">140D</ns1:agencyID><ns1:PIID>140D0426F7701</ns1:PIID></ns1:awardContractID></ns1:awardID><ns1:relevantContractDates><ns1:signedDate>2026-06-25</ns1:signedDate></ns1:relevantContractDates><ns1:dollarValues><ns1:obligatedAmount>425000</ns1:obligatedAmount></ns1:dollarValues></ns1:award></content></entry></feed>`
	fpdsDoc, okFPDS := FormatWave2cMoneyTextDoc("fpds_atom_xml", fpdsXML, nil, "https://www.fpds.gov/ezsearch/FEEDS/ATOM?FEEDNAME=PUBLIC")
	if !okFPDS || fpdsDoc == nil || len(fpdsDoc.Records) != 1 || fpdsDoc.Records[0]["piid"] != "140D0426F7701" || !strings.Contains(fpdsDoc.Markdown, "$425,000.00") {
		t.Fatalf("FPDS Atom XML failed: ok=%v doc=%+v", okFPDS, fpdsDoc)
	}

	// #78 Treasury Fiscal Data
	treasMD, okTreas := FormatWave2cMoneyJSONMode("treasury_fiscal_json", []byte(`{"data":[{"record_date":"2026-10-30","tot_pub_debt_out_amt":"36123456789012.34"}],"meta":{"labels":{"record_date":"Record Date","tot_pub_debt_out_amt":"Total Public Debt Outstanding"},"total-count":1}}`), nil, "https://fiscaldata.treasury.gov/datasets/debt-to-the-penny/")
	if !okTreas || !strings.Contains(treasMD, "Record Date") || !strings.Contains(treasMD, "36123456789012.34") {
		t.Fatalf("Treasury Fiscal failed: ok=%v md=%s", okTreas, treasMD)
	}

	// #79 ProPublica Nonprofits
	ppMD, okPP := FormatWave2cMoneyJSONMode("propublica_nonprofit_json", []byte(`{"organization":{"ein":521693387,"name":"World Wildlife Fund Inc","city":"Washington","state":"DC","ntee_code":"C30"},"filings_with_data":[{"tax_prd_yr":2023,"formtype":0,"totrevenue":450000000}]}`), nil, "https://projects.propublica.org/nonprofits/organizations/521693387")
	if !okPP || !strings.Contains(ppMD, "52-1693387") || !strings.Contains(ppMD, "$450,000,000.00") {
		t.Fatalf("ProPublica failed: ok=%v md=%s", okPP, ppMD)
	}

	// #80 IRS TEOS, #81 FDIC, #82 NCUA, #84 CFPB, #85 OpenCorporates, #86 State SOS
	if md, ok := FormatWave2cMoneyJSONMode("irs_teos_json", []byte(`{"organizations":[{"ein":"521693387","name":"World Wildlife Fund Inc","city":"Washington","state":"DC","deductibilityStatus":"PC"}]}`), nil, "https://apps.irs.gov/app/eos/allSearch?ein=521693387"); !ok || !strings.Contains(md, "52-1693387") {
		t.Fatalf("IRS TEOS JSON failed: ok=%v md=%s", ok, md)
	}
	fdicManifest := wave2cMoneyLoadManifest(t, "fdic-bankfind")
	fdicURL := "https://api.fdic.gov/banks/institutions?filters=CERT:3511&limit=1"
	if doc, ok := FormatTwinOnManifest(fdicManifest, fdicURL, `{"meta":{"total":1},"data":[{"data":{"CERT":3511,"NAME":"Wells Fargo Bank, National Association","CITY":"Sioux Falls","STALP":"SD","ASSET":1700000000}}]}`, fdicURL); !ok || doc == nil || !strings.Contains(doc.Markdown, "CERT #3511") {
		t.Fatalf("FDIC dsl:2 failed: ok=%v doc=%+v", ok, doc)
	}
	ncuaManifest := wave2cMoneyLoadManifest(t, "ncua-credit-unions")
	ncuaURL := "https://mapping.ncua.gov/api/CreditUnionDetails/60006"
	if doc, ok := FormatTwinOnManifest(ncuaManifest, ncuaURL, `{"charterNumber":"60006","creditUnionName":"Elevations Credit Union","city":"Boulder","state":"CO","assets":3200000000}`, ncuaURL); !ok || doc == nil || !strings.Contains(doc.Markdown, "60006") {
		t.Fatalf("NCUA dsl:2 failed: ok=%v doc=%+v", ok, doc)
	}
	cfpbManifest := wave2cMoneyLoadManifest(t, "cfpb-complaints")
	cfpbURL := "https://www.consumerfinance.gov/data-research/consumer-complaints/search/api/v1/3204968"
	if doc, ok := FormatTwinOnManifest(cfpbManifest, cfpbURL, `{"hits":{"total":{"value":1},"hits":[{"_source":{"complaint_id":"3204968","company":"EQUIFAX, INC.","product":"Credit reporting","issue":"Incorrect information on your report","date_received":"2019-04-08"}}]}}`, cfpbURL); !ok || doc == nil || !strings.Contains(doc.Markdown, "EQUIFAX, INC.") {
		t.Fatalf("CFPB dsl:2 failed: ok=%v doc=%+v", ok, doc)
	}
	if md, ok := FormatWave2cMoneyJSONMode("opencorporates_json", []byte(`{"results":{"company":{"name":"DEMO CORPS HOLDINGS, LLC","company_number":"3857729","jurisdiction_code":"us_de","incorporation_date":"2004-09-21","current_status":"Active"}}}`), nil, "https://api.opencorporates.com/v0.4/companies/us_de/3857729"); !ok || !strings.Contains(md, "3857729") {
		t.Fatalf("OpenCorporates JSON failed: ok=%v md=%s", ok, md)
	}
	if md, ok := FormatWave2cMoneyJSONMode("state_sos_json", []byte(`{"rows":{"1":{"ENTITY_NUM":"C8600001","TITLE":["PACIFIC TRAIL WORKS LLC"],"STATUS":"Active","FILING_DATE":"2024-03-15"}}}`), nil, "https://bizfileonline.sos.ca.gov/api/Records/businesssearch/8600001"); !ok || !strings.Contains(md, "C8600001") {
		t.Fatalf("State SOS JSON failed: ok=%v md=%s", ok, md)
	}
}

func TestWave2cMoneyHTMLAndNegativeRejections(t *testing.T) {
	// 1. OpenCorporates HTML fallback omits login-gated fields (Rule 5)
	ocHTML := `<!doctype html><html><body><h1>DEMO CORPS HOLDINGS, LLC</h1><dl class="attributes"><dt>Company Number</dt><dd class="company_number">3857729</dd><dt>Status</dt><dd>Active</dd><dt>Directors / Officers</dt><dd><a href="/users/sign_in">Please log in to see this data</a></dd></dl></body></html>`
	ocMD, okOC := RunWave2cMoneyHTMLMode("opencorporates_html", ocHTML, "https://opencorporates.com/companies/us_de/3857729")
	if !okOC || !strings.Contains(ocMD, "3857729") || strings.Contains(ocMD, "Please log in") {
		t.Fatalf("OpenCorporates HTML failed or leaked login prompt: ok=%v md=%s", okOC, ocMD)
	}

	// 2. NCUA public HTML extraction
	ncuaHTML := `<!doctype html><html><head><title>Call Report Data | NCUA</title></head><body><main><h1>Credit Union Call Report Data</h1><p>Quarterly 5300 Call Report financial performance data for federally insured credit unions.</p></main></body></html>`
	if md, ok := RunWave2cMoneyHTMLMode("ncua_html", ncuaHTML, "https://ncua.gov/analysis/credit-union-corporate-call-report-data"); !ok || !strings.Contains(md, "5300 Call Report") {
		t.Fatalf("NCUA HTML failed: ok=%v md=%s", ok, md)
	}

	// 3. State SOS DE WebForms HTML extraction
	deHTML := `<!doctype html><html><head><title>Division of Corporations - Filing</title></head><body><h1>Entity Details</h1><table><tr><th>Entity Name</th><td>ACME HOLDINGS LLC</td></tr><tr><th>File Number</th><td>3857729</td></tr></table></body></html>`
	if md, ok := RunWave2cMoneyHTMLMode("state_sos_html", deHTML, "https://icis.corp.delaware.gov/ecorp/entitysearch/namesearch.aspx"); !ok || !strings.Contains(md, "ACME HOLDINGS LLC") {
		t.Fatalf("State SOS DE HTML failed: ok=%v md=%s", ok, md)
	}

	// 3b. State SOS TX Comptroller HTML extraction skips nav <p> and selects main <p>
	txHTML := `<!doctype html><html><head><title>Franchise Tax</title></head><body><nav><p>Global navigation link description that is long enough to be skipped.</p></nav><main><h1>Franchise Tax</h1><p>Texas franchise tax is a privilege tax imposed on each taxable entity formed or organized in Texas.</p></main></body></html>`
	txMD, okTX := RunWave2cMoneyHTMLMode("state_sos_html", txHTML, "https://comptroller.texas.gov/taxes/franchise/")
	if !okTX || !strings.Contains(txMD, "Texas franchise tax is a privilege tax") || strings.Contains(txMD, "Global navigation link") {
		t.Fatalf("State SOS TX HTML failed or included nav <p>: ok=%v md=%s", okTX, txMD)
	}

	// 4. Negative HTML / WAF / Maintenance / Incapsula / Cloudflare / Empty SPA / Error URL checks
	negHTMLCases := []struct {
		mode string
		url  string
		html string
	}{
		{"irs_teos_html", "https://apps.irs.gov/app/eos/", `<html><head><title>Access Denied</title></head><body><h1>Access Denied</h1><p>You don't have permission to access. errors.edgesuite.net</p></body></html>`},
		{"senate_lda_html", "https://lda.senate.gov/filings/public/filing/1/", `<html><head><title>U.S. Senate: Site Under Maintenance</title></head><body><h1>Site Under Maintenance</h1></body></html>`},
		{"state_sos_html", "https://bizfileonline.sos.ca.gov/search/business", `<html><head><META NAME="robots" CONTENT="NOINDEX, NOFOLLOW"><script src="/_Incapsula_Resource?SWJIYLWA=1"></script></head><body><p>Request unsuccessful. Incapsula incident ID: 999</p></body></html>`},
		{"state_sos_html", "https://search.sunbiz.org/Inquiry/CorporationSearch/ByName", `<html><head><title>Just a moment...</title></head><body><div class="challenge-platform">Enable JavaScript</div></body></html>`},
		{"sam_gov_html", "https://sam.gov/opp/1/view", `<!doctype html><html><head><title>SAM.gov</title></head><body><app-root></app-root><script src="main.js"></script></body></html>`},
		{"fdic_bankfind_html", "https://banks.data.fdic.gov/bankfind-suite/bankfind", `<!doctype html><html><head><title>BankFind Suite</title></head><body><div id="root"></div><script src="/app.js"></script></body></html>`},
		{"ncua_html", "https://mapping.ncua.gov/CreditUnionDetails/60006", `<!doctype html><html><head><title>Credit Union Locator</title></head><body><app-root></app-root></body></html>`},
		{"fec_html", "https://www.fec.gov/error", `<html><head><title>Error</title></head><body><h1>Something went wrong</h1><p>An unexpected error occurred during processing.</p></body></html>`},
	}
	for _, tc := range negHTMLCases {
		if md, ok := RunWave2cMoneyHTMLMode(tc.mode, tc.html, tc.url); ok || md != "" {
			t.Fatalf("expected %s on %s to reject negative HTML, got md=%q", tc.mode, tc.url, md)
		}
	}

	// 5. Negative JSON / XML error checks
	negJSONCases := []struct {
		mode string
		body string
	}{
		{"fec_json", `{"message":"Candidate not found","status":404}`},
		{"fec_json", `{"results":[]}`},
		{"senate_lda_json", `{"detail":"Not found."}`},
		{"sam_gov_json", `{"error":{"code":404,"message":"Not found"}}`},
		{"grants_gov_json", `{"errorcode":1,"msg":"Opportunity not found"}`},
		{"grants_gov_json", `{"message":"Missing Authentication Token"}`},
		{"fpds_sam_awards_json", `{"awardSummary":[]}`},
		{"treasury_fiscal_json", `{"data":[]}`},
		{"propublica_nonprofit_json", `{"error":"Organization not found"}`},
		{"irs_teos_json", `{"organizations":[]}`},
		{"opencorporates_json", `{"error":{"message":"Invalid Api Token. Please check your OpenCorporates account"}}`},
		{"state_sos_json", `{"rows":{}}`},
	}
	for _, tc := range negJSONCases {
		if md, ok := FormatWave2cMoneyJSONMode(tc.mode, []byte(tc.body), nil, "https://example.gov/"); ok || md != "" {
			t.Fatalf("expected %s to reject negative JSON %s, got md=%q", tc.mode, tc.body, md)
		}
	}
	for _, tc := range []struct {
		slug string
		url  string
		body string
	}{
		{"fdic-bankfind", "https://api.fdic.gov/banks/institutions?limit=1", `{"data":[]}`},
		{"ncua-credit-unions", "https://mapping.ncua.gov/api/CreditUnionDetails/60006", `{"error":"Not found"}`},
		{"cfpb-complaints", "https://www.consumerfinance.gov/data-research/consumer-complaints/search/api/v1/3204968", `{"hits":{"total":{"value":0},"hits":[]}}`},
	} {
		m := wave2cMoneyLoadManifest(t, tc.slug)
		if doc, ok := FormatTwinOnManifest(m, tc.url, tc.body, tc.url); ok || doc != nil {
			t.Fatalf("expected %s dsl:2 to reject negative JSON %s, got doc=%+v", tc.slug, tc.body, doc)
		}
	}

	if md, ok := FormatWave2cMoneyTextMode("fpds_atom_xml", `<html><head><title>ezSearch - Page not found</title></head></html>`, nil, "https://www.fpds.gov/ezsearch/FEEDS/ATOM"); ok || md != "" {
		t.Fatalf("expected fpds_atom_xml to reject HTML error page")
	}
	if md, ok := FormatWave2cMoneyTextMode("fpds_atom_xml", `<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom"><title>Empty</title></feed>`, nil, "https://www.fpds.gov/ezsearch/FEEDS/ATOM"); ok || md != "" {
		t.Fatalf("expected fpds_atom_xml to reject empty Atom feed")
	}
}
