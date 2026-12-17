package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
)

func wave3K2DecodeDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal DeclarativeFormattedDoc: %v\nraw=%s", err, raw)
	}
	return &doc
}

func wave3K2ResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func TestWave3RegulatorsHealthManifestsAndRoutingPrecedence(t *testing.T) {
	catK2IDs := []string{
		"gao-reports",
		"cbo",
		"everycrsreport",
		"gov-wordpress-newsrooms",
		"gsa-site-scanning",
		"va-lighthouse-facilities",
		"healthcare-gov-marketplace",
		"cms-price-transparency",
		"medicaid-nadac",
		"usps-addresses",
		"carrier-tracking-official",
		"sba-dsbs-loans",
	}

	byID := make(map[string]*DeclarativeAdapterManifest, len(catK2IDs))
	for _, id := range catK2IDs {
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

	// #289 gao-reports must set strict_robots: true
	if !byID["gao-reports"].StrictRobots {
		t.Fatalf("gao-reports must enforce strict_robots: true")
	}

	// #291 everycrsreport must map .html -> .json and /reports.csv (not reports.json)
	ecrs := byID["everycrsreport"]
	if tm, ok := wave3K2ResolveManifest(t, ecrs, "https://www.everycrsreport.com/reports/IN11532.html"); !ok || tm.FetchURL != "https://www.everycrsreport.com/reports/IN11532.json" {
		t.Fatalf("everycrsreport .html twin mismatch: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3K2ResolveManifest(t, ecrs, "https://www.everycrsreport.com/reports.csv"); !ok || tm.route.DSLV2 == nil {
		t.Fatalf("everycrsreport /reports.csv route mismatch: ok=%v tm=%+v", ok, tm)
	}

	// #292 gov-wordpress-newsrooms must exclude whitehouse.gov from /wp-json/wp/v2/posts
	gwp := byID["gov-wordpress-newsrooms"]
	if tm, ok := wave3K2ResolveManifest(t, gwp, "https://www.whitehouse.gov/wp-json/wp/v2/posts"); ok || tm != nil {
		t.Fatalf("gov-wordpress-newsrooms must exclude whitehouse.gov from /wp-json/: %+v", tm)
	}
	if tm, ok := wave3K2ResolveManifest(t, gwp, "https://news.va.gov/wp-json/wp/v2/posts?per_page=1"); !ok || tm.route.DSLV2 == nil {
		t.Fatalf("gov-wordpress-newsrooms news.va.gov wp-json failed: ok=%v tm=%+v", ok, tm)
	}

	// #295 healthcare-gov-marketplace POST /api/v1/plans/search
	hc := byID["healthcare-gov-marketplace"]
	if tm, ok := wave3K2ResolveManifest(t, hc, "https://marketplace.api.healthcare.gov/api/v1/plans/search"); !ok || tm.Method != "POST" || tm.ContentType != "application/json" || tm.RequestBody == "" {
		t.Fatalf("healthcare-gov-marketplace POST route mismatch: ok=%v tm=%+v", ok, tm)
	}

	// #296 cms-price-transparency universalEngine, Range header, maxBytes, and no collision with my.clevelandclinic.org
	cms := byID["cms-price-transparency"]
	if !cms.UniversalEngine {
		t.Fatalf("cms-price-transparency must set universalEngine: true")
	}
	for _, d := range cms.Domains {
		if d == "my.clevelandclinic.org" {
			t.Fatalf("cms-price-transparency must NOT duplicate my.clevelandclinic.org (owned by schema-medical.yaml)")
		}
	}
	if tm, ok := wave3K2ResolveManifest(t, cms, "https://stanfordhealthcare.org/content/dam/SHC/946174066_stanford_standardcharges.json"); !ok || tm.EffectiveMaxBytes() != 2097152 || tm.Headers["Range"] != "bytes=0-2097151" {
		t.Fatalf("cms-price-transparency MRF JSON Range/maxBytes mismatch: ok=%v tm=%+v", ok, tm)
	}

	// #299 carrier-tracking-official headers & POST
	ct := byID["carrier-tracking-official"]
	if tm, ok := wave3K2ResolveManifest(t, ct, "https://onlinetools.ups.com/api/track/v1/details/1Z999AA10123456784"); !ok || tm.Headers["transactionSrc"] != "edgefetch" {
		t.Fatalf("carrier-tracking-official UPS transactionSrc mismatch: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3K2ResolveManifest(t, ct, "https://apis.fedex.com/track/v1/trackingnumbers?trackingNumber=794812345678"); !ok || tm.Method != "POST" || !strings.Contains(tm.RequestBody, "794812345678") {
		t.Fatalf("carrier-tracking-official FedEx POST mismatch: ok=%v tm=%+v", ok, tm)
	}

	// Full manifest set validation on disk + live registry precedence check for #298 vs #299 and #296 universalEngine!
	allEntries := readAllManifestYAMLsForTest(t)
	var allManifests []DeclarativeAdapterManifest
	reg := &declarativeRegistry{byHost: make(map[string][]*DeclarativeAdapterManifest)}
	seenIDs := make(map[string]bool)
	twinOwners := make(map[string]string)
	for _, ent := range allEntries {
		m, pErr := ParseDeclarativeYAMLManifest(ent.Raw)
		if pErr != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s): %v", ent.Label, pErr)
		}
		allManifests = append(allManifests, *m)
	}
	if err := ValidateDeclarativeManifestSetClaims(allManifests); err != nil {
		t.Fatalf("ValidateDeclarativeManifests across all disk YAML files failed: %v", err)
	}
	for i := range allManifests {
		mCopy := allManifests[i]
		if regErr := registerManifestInRegistry(reg, &mCopy, seenIDs, twinOwners); regErr != nil {
			t.Fatalf("registerManifestInRegistry(%s): %v", mCopy.ID, regErr)
		}
	}

	// Verify #298 usps-addresses vs #299 carrier-tracking-official routing precedence on apis.usps.com!
	if m, ok := resolveDeclarativeTwinWithRegistry(reg, "https://apis.usps.com/addresses/v3/address?streetAddress=475&city=DC&state=DC", DeclarativeResolveOptions{}); !ok || m.AdapterID != "usps-addresses" {
		t.Fatalf("apis.usps.com/addresses/v3/... must resolve to usps-addresses: ok=%v m=%+v", ok, m)
	}
	if m, ok := resolveDeclarativeTwinWithRegistry(reg, "https://apis.usps.com/tracking/v3/tracking/9400111899223344556677", DeclarativeResolveOptions{}); !ok || m.AdapterID != "carrier-tracking-official" {
		t.Fatalf("apis.usps.com/tracking/... must resolve to carrier-tracking-official via universalEngine: ok=%v m=%+v", ok, m)
	}
	if m, ok := resolveDeclarativeTwinWithRegistry(reg, "https://apis-tem.usps.com/tracking/v3/tracking/9400111899223344556677", DeclarativeResolveOptions{}); !ok || m.AdapterID != "carrier-tracking-official" {
		t.Fatalf("apis-tem.usps.com/tracking/... must resolve to carrier-tracking-official: ok=%v m=%+v", ok, m)
	}

	// Verify #296 universalEngine resolves my.clevelandclinic.org/cms-hpt.txt cleanly even though schema-medical owns my.clevelandclinic.org!
	if m, ok := resolveDeclarativeTwinWithRegistry(reg, "https://my.clevelandclinic.org/cms-hpt.txt", DeclarativeResolveOptions{}); !ok || m.AdapterID != "cms-price-transparency" {
		t.Fatalf("my.clevelandclinic.org/cms-hpt.txt must resolve to cms-price-transparency: ok=%v m=%+v", ok, m)
	}

	// Verify #297 medicaid-nadac owns data.medicaid.gov and #300 sba-dsbs-loans owns data.sba.gov over universal dkan!
	if m, ok := resolveDeclarativeTwinWithRegistry(reg, "https://data.medicaid.gov/dataset/fbb83258-11c7-47f5-8b18-5f8e79f7e704", DeclarativeResolveOptions{}); !ok || m.AdapterID != "medicaid-nadac" {
		t.Fatalf("data.medicaid.gov/dataset/... must resolve to medicaid-nadac: ok=%v m=%+v", ok, m)
	}
	if m, ok := resolveDeclarativeTwinWithRegistry(reg, "https://data.sba.gov/api/1/metastore/schemas/dataset/items/SBA-OCA-CKAN-002", DeclarativeResolveOptions{}); !ok || m.AdapterID != "sba-dsbs-loans" {
		t.Fatalf("data.sba.gov/api/1/metastore/... must resolve to sba-dsbs-loans: ok=%v m=%+v", ok, m)
	}
}

func TestWave3RegulatorsHealthHTMLExtractorsAndNegatives(t *testing.T) {
	modes := []string{
		"gao_reports_html",
		"cbo_html",
		"everycrs_html",
		"gov_wp_newsroom_html",
		"gsa_site_scanning_html",
		"va_facilities_html",
		"healthcare_gov_html",
		"cms_price_transparency_html",
		"medicaid_nadac_html",
		"usps_docs_html",
		"sba_dsbs_loans_html",
	}
	for _, m := range modes {
		if !IsWave3RegulatorsHealthHTMLMode(m) {
			t.Fatalf("IsWave3RegulatorsHealthHTMLMode(%q) = false", m)
		}
		if getExternalHTMLModeLazy(m) == nil {
			t.Fatalf("RegisterExternalHTMLModeLazy missing %q", m)
		}
	}

	// #289 GAO positive + Akamai Access Denied negative
	gaoGood := `<!doctype html><html><head><title>GAO-27-108423 | U.S. GAO</title></head><body class="page-node-type-product gao-uswds"><main><h1>Federal Cybersecurity Governance</h1><p>What GAO Found: agencies need stronger risk monitoring.</p><a href="/assets/gao-27-108423.pdf">PDF</a></main></body></html>`
	if raw, ok := RunWave3RegulatorsHealthHTMLMode("gao_reports_html", gaoGood, "https://www.gao.gov/products/gao-27-108423"); !ok || !strings.Contains(raw, "GAO-27-108423") {
		t.Fatalf("gao_reports_html positive failed: ok=%v raw=%s", ok, raw)
	}
	// Production trace: the live product page nests a site-wide "Jump To" menu and a share bar inside <main>.
	gaoChrome := `<!doctype html><html><head><title>Federal Spending Transparency | U.S. GAO</title></head><body class="page-node-type-product"><main id="main-content"><div class="jumptocontainer"><a href="#block-jump">Jump To:</a><nav id="block-jump"><header>Jump To</header><ul><li><a href="">Elder Abuse</a></li><li><a href="">Flood Insurance</a></li><li><a href="">CARES Act Oversight Reports</a></li></ul></nav></div><section class="social-share"><ul><li><a href="#">Share on Facebook</a></li></ul></section><h1>Federal Spending Transparency</h1><span>GAO-24-106214</span><h2>What GAO Found</h2><p>Agencies must report spending data on USAspending.gov.</p></main></body></html>`
	if raw, ok := RunWave3RegulatorsHealthHTMLMode("gao_reports_html", gaoChrome, "https://www.gao.gov/products/gao-24-106214"); !ok || !strings.Contains(raw, "USAspending.gov") {
		t.Fatalf("gao_reports_html chrome page failed: ok=%v raw=%s", ok, raw)
	} else {
		for _, leak := range []string{"Elder Abuse", "Flood Insurance", "CARES Act", "Jump To", "Share on Facebook"} {
			if strings.Contains(raw, leak) {
				t.Errorf("gao_reports_html leaked page chrome %q: %s", leak, raw)
			}
		}
	}
	if _, ok := RunWave3RegulatorsHealthHTMLMode("gao_reports_html", `<html><head><title>Access Denied</title></head><body><h1>Access Denied</h1><p>Reference #18.errors.edgesuite.net</p></body></html>`, "https://www.gao.gov/reports-testimonies"); ok {
		t.Fatalf("gao_reports_html must reject Akamai Access Denied")
	}

	// #290 CBO DataDome challenge must return false
	ddHTML := `<html><head><title>cbo.gov</title></head><body><p id="cmsg">Please enable JS and disable any ad blocker</p><script data-cfasync="false">var dd={'rt':'c','cid':'abc','host':'geo.captcha-delivery.com'}</script></body></html>`
	if _, ok := RunWave3RegulatorsHealthHTMLMode("cbo_html", ddHTML, "https://www.cbo.gov/publication/62899"); ok {
		t.Fatalf("cbo_html must reject DataDome challenge")
	}
	cboGood := `<!doctype html><html><head><title>Cost Estimate H.R. 4120 | Congressional Budget Office</title></head><body><main><h1>Cost Estimate for H.R. 4120</h1><p>CBO estimates enacting this bill would increase spending by $1.4 billion.</p></main></body></html>`
	if raw, ok := RunWave3RegulatorsHealthHTMLMode("cbo_html", cboGood, "https://www.cbo.gov/publication/62899"); !ok || !strings.Contains(raw, "62899") {
		t.Fatalf("cbo_html positive failed: ok=%v raw=%s", ok, raw)
	}

	// #292 gov_wp_newsroom_html rejects WooCommerce & 403, extracts White House HTML
	whGood := `<!doctype html><html><head><title>Presidential Actions - The White House</title><meta property="article:published_time" content="2026-11-20"/></head><body class="wp-block-post"><main><h1>Presidential Actions Briefing</h1><p>Executive actions published by the White House press office.</p></main></body></html>`
	if raw, ok := RunWave3RegulatorsHealthHTMLMode("gov_wp_newsroom_html", whGood, "https://www.whitehouse.gov/presidential-actions/"); !ok || !strings.Contains(raw, "The White House") {
		t.Fatalf("gov_wp_newsroom_html positive failed: ok=%v raw=%s", ok, raw)
	}
	if _, ok := RunWave3RegulatorsHealthHTMLMode("gov_wp_newsroom_html", `<html><head><title>Store</title></head><body class="woocommerce"><main><h1>Shop</h1><p>Cart</p></main></body></html>`, "https://example.gov/shop"); ok {
		t.Fatalf("gov_wp_newsroom_html must reject WooCommerce")
	}

	// #294 VA Facilities rejects unhydrated page-react.html shell
	vaReactShell := `<!doctype html><html><head><title>Find VA Locations | Veterans Affairs</title></head><body><div id="react-root"></div><script>/* layout: page-react.html */</script></body></html>`
	if _, ok := RunWave3RegulatorsHealthHTMLMode("va_facilities_html", vaReactShell, "https://www.va.gov/find-locations"); ok {
		t.Fatalf("va_facilities_html must reject unhydrated React locator shell")
	}

	// #296 cms_price_transparency_html prefilter & positive
	cmsHTML := `<!doctype html><html><head><title>Hospital Price Transparency</title></head><body><main><h1>Hospital Price Transparency (45 CFR 180)</h1><p>Download our machine-readable standard charges file.</p><a href="https://stanfordhealthcare.org/cms-hpt.txt">cms-hpt.txt</a></main></body></html>`
	if raw, ok := RunWave3RegulatorsHealthHTMLMode("cms_price_transparency_html", cmsHTML, "https://stanfordhealthcare.org/pricing-transparency"); !ok || !strings.Contains(raw, "cms-hpt.txt") {
		t.Fatalf("cms_price_transparency_html positive failed: ok=%v raw=%s", ok, raw)
	}
	if _, ok := RunWave3RegulatorsHealthHTMLMode("cms_price_transparency_html", `<html><head><title>Regular Blog</title></head><body><main><h1>Hello World</h1><p>Unrelated post.</p></main></body></html>`, "https://example.com/blog"); ok {
		t.Fatalf("cms_price_transparency_html prefilter must reject unrelated pages")
	}

	// #297 medicaid_nadac_html rejects empty DKAN React shell ("CMS Medicaid Data" generic title)
	medicaidShell := `<!doctype html><html><head><title>CMS Medicaid Data</title><meta property="og:title" content="CMS Medicaid Data"/></head><body><div id="root"></div><script src="/static/js/main.js"></script></body></html>`
	if _, ok := RunWave3RegulatorsHealthHTMLMode("medicaid_nadac_html", medicaidShell, "https://data.medicaid.gov/dataset/fbb83258-11c7-47f5-8b18-5f8e79f7e704"); ok {
		t.Fatalf("medicaid_nadac_html must reject generic CMS Medicaid Data React shell")
	}

	// #300 sba_dsbs_loans_html rejects empty React SPA shell on search.certifications.sba.gov
	sbaShell := `<!doctype html><html><head><title>SBA Small Business Search</title></head><body><div id="root"></div><script src="/static/js/main.5f8aeefa.js"></script></body></html>`
	if _, ok := RunWave3RegulatorsHealthHTMLMode("sba_dsbs_loans_html", sbaShell, "https://search.certifications.sba.gov/"); ok {
		t.Fatalf("sba_dsbs_loans_html must reject empty React SPA shell")
	}
	sbaDataHTML := `<!doctype html><html><head><title>SBA FOIA Quarterly Reports | SBA open data</title></head><body><main><h1>SBA FOIA Quarterly Reports</h1><p>DKAN dataset containing quarterly FOIA metrics.</p></main></body></html>`
	if raw, ok := RunWave3RegulatorsHealthHTMLMode("sba_dsbs_loans_html", sbaDataHTML, "https://data.sba.gov/dataset/sba-foia-quarterly-reports"); !ok || !strings.Contains(raw, "SBA FOIA Quarterly Reports") {
		t.Fatalf("sba_dsbs_loans_html positive failed: ok=%v raw=%s", ok, raw)
	}
}

func TestWave3RegulatorsHealthCMSPriceTransparencyStreamingAndArchives(t *testing.T) {
	// 1. ZIP (PK\x03\x04) & gzip (\x1f\x8b) magic bytes in BOTH cms_mrf_json and cms_mrf_csv
	zipBytes := append([]byte{'P', 'K', 0x03, 0x04}, []byte("mock-zip-central-dir-bytes")...)
	gzipBytes := append([]byte{0x1f, 0x8b, 0x08, 0x00}, []byte("mock-gzip-stream")...)

	for _, tc := range []struct {
		name string
		raw  []byte
		want string
	}{
		{"zip", zipBytes, "ZIP"},
		{"gzip", gzipBytes, "GZIP"},
	} {
		rawJ, okJ := FormatWave3RegulatorsHealthJSONMode("cms_mrf_json", tc.raw, nil, "https://my.clevelandclinic.org/panacea_standardcharges.json")
		if !okJ || !strings.Contains(rawJ, tc.want) {
			t.Fatalf("cms_mrf_json %s magic detection failed: ok=%v raw=%s", tc.name, okJ, rawJ)
		}
		rawC, okC := FormatWave3RegulatorsHealthTextMode("cms_mrf_csv", string(tc.raw), nil, "https://my.clevelandclinic.org/panacea_standardcharges.csv")
		if !okC || !strings.Contains(rawC, tc.want) {
			t.Fatalf("cms_mrf_csv %s magic detection failed: ok=%v raw=%s", tc.name, okC, rawC)
		}
	}

	// 2. Truncated Hospital MRF JSON (> 25 items + incomplete tail at 2 MiB boundary)
	var mrfItems []string
	for i := 1; i <= 28; i++ {
		mrfItems = append(mrfItems, fmt.Sprintf(`{"description":"MRI Brain Scan %d","code_information":[{"code":"7055%d","type":"CPT"}],"standard_charges":[{"gross_charge":2500.00,"discounted_cash":1250.00}]}`, i, i))
	}
	truncatedMRFJSON := `{"hospital_name":"Stanford Health Care","last_updated_on":"2026-04-01","version":"3.0.0","location_name":["Stanford Hospital"],"hospital_address":["300 Pasteur Dr"],"type_2_npi":["1234567890"],"standard_charge_information":[` +
		strings.Join(mrfItems, ",") + `,{"description":"Truncated tail` // intentionally truncated without closing brace/bracket!
	rawMRFJ, okMRFJ := FormatWave3RegulatorsHealthJSONMode("cms_mrf_json", []byte(truncatedMRFJSON), nil, "https://stanfordhealthcare.org/946174066_standardcharges.json")
	if !okMRFJ {
		t.Fatalf("cms_mrf_json truncated stream failed")
	}
	docMRFJ := wave3K2DecodeDoc(t, rawMRFJ)
	if len(docMRFJ.Records) != 25 || !strings.Contains(docMRFJ.Markdown, "Stanford Health Care") {
		t.Fatalf("cms_mrf_json cap/title mismatch: len=%d md=%s", len(docMRFJ.Records), docMRFJ.Markdown)
	}

	// Also verify early truncation (< 25 items, EOF mid-object)
	earlyTrunc := `{"hospital_name":"Mount Sinai Hospital","last_updated_on":"2026-03-01","version":"3.0.0","standard_charge_information":[{"description":"Chest X-Ray","code_information":[{"code":"71046","type":"CPT"}],"standard_charges":[{"gross_charge":450,"discounted_cash":220}]},{"description":"Broken`
	rawEarly, okEarly := FormatWave3RegulatorsHealthJSONMode("cms_mrf_json", []byte(earlyTrunc), nil, "https://www.mountsinai.org/mrf_standardcharges.json")
	if !okEarly || !strings.Contains(rawEarly, "Mount Sinai Hospital") || !strings.Contains(rawEarly, "Chest X-Ray") {
		t.Fatalf("cms_mrf_json early truncation failed: ok=%v raw=%s", okEarly, rawEarly)
	}

	// 3. CMS TiC Table of Contents & UHC TiC Blobs
	ticTOC := `{"reporting_entity_name":"Example Health Plan","reporting_entity_type":"health insurance issuer","last_updated_on":"2026-11-01","version":"1.0.0","reporting_structure":[{"reporting_plans":[{"plan_name":"Gold PPO 1000"}],"in_network_files":[{"location":"https://example.org/in_network_1.json.gz"}]}]}`
	if rawTOC, okTOC := FormatWave3RegulatorsHealthJSONMode("cms_mrf_json", []byte(ticTOC), nil, "https://example.org/table-of-contents.json"); !okTOC || !strings.Contains(rawTOC, "Example Health Plan") || !strings.Contains(rawTOC, "Gold PPO 1000") {
		t.Fatalf("cms_mrf_json TiC TOC failed: ok=%v raw=%s", okTOC, rawTOC)
	}
	uhcBlobs := `{"blobs":[{"name":"2026-11-01_uhc_index.json.gz","downloadUrl":"https://transparency-in-coverage.uhc.com/api/v1/uhc/blobs/download/123","size":9876543}]}`
	if rawUHC, okUHC := FormatWave3RegulatorsHealthJSONMode("cms_mrf_json", []byte(uhcBlobs), nil, "https://transparency-in-coverage.uhc.com/api/v1/uhc/blobs/"); !okUHC || !strings.Contains(rawUHC, "2026-11-01_uhc_index.json.gz") {
		t.Fatalf("cms_mrf_json UHC blobs failed: ok=%v raw=%s", okUHC, rawUHC)
	}

	// 4. Hospital MRF CSV with quoted multiline Row-0 attestation + > 25 rows + truncated final quote
	var csvLines []string
	csvLines = append(csvLines, `hospital_name,last_updated_on,version,location_name,hospital_address,license_number|NY,type_2_npi,"To the best of its knowledge and belief, the hospital has included all applicable standard charge information in accordance with`+"\n"+`45 CFR 180.50 requirements.",attester_name`)
	csvLines = append(csvLines, `NYU Langone Health,2026-02-01,3.0.0,Tisch Hospital,"550 First Ave, New York, NY 10016",7002053H,1234567890,Attested,Jane Doe`)
	csvLines = append(csvLines, `description,code|1,code|1|type,standard_charge|gross,standard_charge|discounted_cash`)
	for i := 1; i <= 27; i++ {
		csvLines = append(csvLines, fmt.Sprintf(`"Procedure Item %d",9921%d,CPT,500.00,250.00`, i, i%9))
	}
	csvLines = append(csvLines, `"Truncated final row without closing quote`)
	rawCSV, okCSV := FormatWave3RegulatorsHealthTextMode("cms_mrf_csv", strings.Join(csvLines, "\n"), nil, "https://nyulangone.org/nyu_standardcharges.csv")
	if !okCSV {
		t.Fatalf("cms_mrf_csv failed on multiline attestation + truncated tail")
	}
	docCSV := wave3K2DecodeDoc(t, rawCSV)
	if len(docCSV.Records) != 25 || !strings.Contains(docCSV.Markdown, "NYU Langone Health") || !strings.Contains(docCSV.Markdown, "7002053H") {
		t.Fatalf("cms_mrf_csv mismatch: len=%d md=%s", len(docCSV.Records), docCSV.Markdown)
	}

	// 5. cms_hpt_txt stanza parser
	hpt := "location-name: Stanford Health Care\nsource-page-url: https://stanfordhealthcare.org/pricing.html\nmrf-url: https://stanfordhealthcare.org/mrf.json\ncontact-email: pricing@stanfordhealthcare.org\n\nlocation-name: ValleyCare\nmrf-url: https://stanfordhealthcare.org/valleycare_mrf.json\n"
	if rawHPT, okHPT := FormatWave3RegulatorsHealthTextMode("cms_hpt_txt", hpt, nil, "https://stanfordhealthcare.org/cms-hpt.txt"); !okHPT || !strings.Contains(rawHPT, "ValleyCare") {
		t.Fatalf("cms_hpt_txt failed: ok=%v raw=%s", okHPT, rawHPT)
	}
}

func TestWave3RegulatorsHealthOtherJSONAndTextModes(t *testing.T) {
	// #291 everycrs_csv + truncated tail
	csvCRS := "number,url,sha1,latestPubDate,title,latestPDF,latestHTML\nIN11532,/reports/IN11532.html,abc,2026-10-14,\"Federal Grants, Overview\",/files/IN11532.pdf,/reports/IN11532.html\nR47000,/reports/R47000.html,def,2026-10-01,\"Truncated"
	if raw, ok := FormatWave3RegulatorsHealthTextMode("everycrs_csv", csvCRS, nil, "https://www.everycrsreport.com/reports.csv"); !ok || !strings.Contains(raw, "IN11532") {
		t.Fatalf("everycrs_csv failed: ok=%v raw=%s", ok, raw)
	}

	// #299 carrier_tracking_json: USPS, UPS, FedEx + error rejections
	upsPayload := `{"trackResponse":{"shipment":[{"package":[{"trackingNumber":"1Z999AA10123456784","currentStatus":{"description":"Delivered"},"deliveryDate":[{"date":"20261126"}],"activity":[{"date":"20261126","time":"103000","status":{"description":"Delivered"},"location":{"address":{"city":"ATLANTA","stateProvince":"GA","countryCode":"US"}}}]}]}]}}`
	if raw, ok := FormatWave3RegulatorsHealthJSONMode("carrier_tracking_json", []byte(upsPayload), nil, "https://onlinetools.ups.com/api/track/v1/details/1Z999AA10123456784"); !ok || !strings.Contains(raw, "UPS Tracking") || !strings.Contains(raw, "ATLANTA") {
		t.Fatalf("carrier_tracking_json UPS failed: ok=%v raw=%s", ok, raw)
	}
	fedexPayload := `{"output":{"completeTrackResults":[{"trackResults":[{"trackingNumberInfo":{"trackingNumber":"784592018372"},"latestStatusDetail":{"statusByLocale":"Delivered"},"scanEvents":[{"date":"2026-11-26T09:15:00-06:00","eventDescription":"Delivered","scanLocation":{"city":"MEMPHIS","stateOrProvinceCode":"TN","countryCode":"US"}}]}]}]}}`
	if raw, ok := FormatWave3RegulatorsHealthJSONMode("carrier_tracking_json", []byte(fedexPayload), nil, "https://apis.fedex.com/track/v1/trackingnumbers"); !ok || !strings.Contains(raw, "FedEx Tracking") || !strings.Contains(raw, "MEMPHIS") {
		t.Fatalf("carrier_tracking_json FedEx failed: ok=%v raw=%s", ok, raw)
	}

	// #297 medicaid_nadac_json datastore query
	nadacQuery := `{"results":[{"ndc_description":"ATORVASTATIN 20 MG TABLET","ndc":"00093505798","nadac_per_unit":"0.04123","pricing_unit":"EA","effective_date":"2026-11-18"}],"count":1}`
	if raw, ok := FormatWave3RegulatorsHealthJSONMode("medicaid_nadac_json", []byte(nadacQuery), nil, "https://data.medicaid.gov/api/1/datastore/query/e3af839d/0"); !ok || !strings.Contains(raw, "ATORVASTATIN 20 MG TABLET") {
		t.Fatalf("medicaid_nadac_json datastore query failed: ok=%v raw=%s", ok, raw)
	}
}

func TestWave3RegulatorsHealthFixturesJSONValidAndSelfConsistent(t *testing.T) {
	catK2IDs := []string{
		"gao-reports",
		"cbo",
		"everycrsreport",
		"gov-wordpress-newsrooms",
		"gsa-site-scanning",
		"va-lighthouse-facilities",
		"healthcare-gov-marketplace",
		"cms-price-transparency",
		"medicaid-nadac",
		"usps-addresses",
		"carrier-tracking-official",
		"sba-dsbs-loans",
	}

	for _, id := range catK2IDs {
		raw, err := os.ReadFile(resolveAdapterFixturePath(id))
		if err != nil {
			t.Fatalf("read fixture %s.json: %v", id, err)
		}
		var fx struct {
			AdapterID        string   `json:"adapterId"`
			Mode             string   `json:"mode"`
			InputURL         string   `json:"inputUrl"`
			ExpectedFetchURL string   `json:"expectedFetchUrl"`
			MockPayload      string   `json:"mockPayload"`
			ExpectTitle      string   `json:"expectTitleIncludes"`
			ExpectIncludes   []string `json:"expectMarkdownIncludes"`
			NegativeCases    []struct {
				Name     string `json:"name"`
				Status   int    `json:"status"`
				FinalURL string `json:"finalUrl"`
				Payload  string `json:"payload"`
			} `json:"negativeCases"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("invalid JSON in %s.json: %v", id, err)
		}
		if fx.AdapterID != id || (fx.Mode != "twin" && fx.Mode != "html") || fx.InputURL == "" || fx.MockPayload == "" || len(fx.NegativeCases) < 4 {
			t.Fatalf("fixture %s.json contract failed: id=%q mode=%q neg=%d", id, fx.AdapterID, fx.Mode, len(fx.NegativeCases))
		}

		// Verify golden + negative payloads against Go extractor/formatter
		mRaw, err := os.ReadFile(resolveManifestPath(id))
		if err != nil {
			t.Fatalf("read manifest %s.yaml: %v", id, err)
		}
		m, err := ParseDeclarativeYAMLManifest(mRaw)
		if err != nil {
			t.Fatalf("parse %s.yaml: %v", id, err)
		}

		if fx.Mode == "html" {
			mode := m.HTMLRoutes[0].EffectiveMode()
			if mode == "dsl_v2" {
				// Migrated route: run the legacy mode name, which now dispatches to this dslV2 route.
				mode = wave3K2LegacyHTMLModeForAdapter(id)
			}
			out, ok := RunWave3RegulatorsHealthHTMLMode(mode, fx.MockPayload, fx.InputURL)
			if !ok {
				t.Fatalf("fixture %s golden HTML failed", id)
			}
			for _, needle := range fx.ExpectIncludes {
				if !strings.Contains(out, needle) {
					t.Fatalf("fixture %s HTML missing %q in %s", id, needle, out)
				}
			}
			for _, nc := range fx.NegativeCases {
				targetURL := nc.FinalURL
				if targetURL == "" {
					targetURL = fx.InputURL
				}
				if negOut, okNeg := RunWave3RegulatorsHealthHTMLMode(mode, nc.Payload, targetURL); okNeg {
					t.Fatalf("fixture %s negative case %q unexpectedly matched: %s", id, nc.Name, negOut)
				}
			}
		} else {
			tm, ok := wave3K2ResolveManifest(t, m, fx.InputURL)
			if !ok || tm == nil {
				t.Fatalf("fixture %s inputUrl %s failed to match manifest twin", id, fx.InputURL)
			}
			if fx.ExpectedFetchURL != "" && tm.FetchURL != fx.ExpectedFetchURL {
				t.Fatalf("fixture %s expectedFetchUrl %q != %q", id, fx.ExpectedFetchURL, tm.FetchURL)
			}
			var out string
			var okFmt bool
			if tm.route.DSLV2 != nil {
				if doc, okD := FormatTwinOnManifest(m, fx.InputURL, fx.MockPayload, fx.InputURL); okD && doc != nil {
					if rawB, errM := json.Marshal(doc); errM == nil {
						out = string(rawB)
						okFmt = true
					}
				}
			} else if tm.RouteExtractTextMode() != "" {
				out, okFmt = FormatWave3RegulatorsHealthTextMode(tm.RouteExtractTextMode(), fx.MockPayload, tm.params, fx.InputURL)
			} else {
				out, okFmt = FormatWave3RegulatorsHealthJSONMode(tm.ExtractMode(), []byte(fx.MockPayload), tm.params, fx.InputURL)
			}
			if !okFmt {
				t.Fatalf("fixture %s golden twin format failed", id)
			}
			for _, needle := range fx.ExpectIncludes {
				if !strings.Contains(out, needle) {
					t.Fatalf("fixture %s twin missing %q in %s", id, needle, out)
				}
			}
			for _, nc := range fx.NegativeCases {
				if nc.FinalURL != "" {
					continue
				}
				var okNeg bool
				if tm.route.DSLV2 != nil {
					_, okNeg = FormatTwinOnManifest(m, fx.InputURL, nc.Payload, fx.InputURL)
				} else if tm.RouteExtractTextMode() != "" {
					_, okNeg = FormatWave3RegulatorsHealthTextMode(tm.RouteExtractTextMode(), nc.Payload, tm.params, fx.InputURL)
				} else {
					_, okNeg = FormatWave3RegulatorsHealthJSONMode(tm.ExtractMode(), []byte(nc.Payload), tm.params, fx.InputURL)
				}
				if okNeg {
					t.Fatalf("fixture %s negative case %q unexpectedly formatted", id, nc.Name)
				}
			}
		}
	}

	// Regression tests for P2: F5 BIG-IP ASM (neutral <title>) and 78 KB <div id="root"></div> shells
	f5Shell := `<!doctype html><html><head><title>Notice</title></head><body><p>The requested URL was rejected. Please consult with your administrator.<br>Your support ID is: 12345678901234567890</p></body></html>`
	largeReactRoot := `<!doctype html><html><head><title>SBA Search</title><style>` + strings.Repeat(".s{padding:0}", 6500) + `</style></head><body><div id="root"></div><script src="/static/js/app.js"></script></body></html>`
	for _, tc := range []struct {
		mode string
		url  string
		html string
		name string
	}{
		{"gao_reports_html", "https://www.gao.gov/products/gao-26-100001", f5Shell, "gao-f5-asm"},
		{"cbo_html", "https://www.cbo.gov/publication/60001", f5Shell, "cbo-f5-asm"},
		{"sba_dsbs_loans_html", "https://search.certifications.sba.gov/profile/123", largeReactRoot, "sba-78kb-div-root"},
	} {
		if _, ok := RunWave3RegulatorsHealthHTMLMode(tc.mode, tc.html, tc.url); ok {
			t.Fatalf("%s must reject negative shell", tc.name)
		}
	}
}

// wave3K2LegacyHTMLModeForAdapter returns the legacy HTML mode name that dispatches to adapterID's dslV2 htmlRoute.
func wave3K2LegacyHTMLModeForAdapter(adapterID string) string {
	for _, mode := range []string{
		"gao_reports_html", "cbo_html", "everycrs_html", "gov_wp_newsroom_html", "gsa_site_scanning_html",
		"va_facilities_html", "healthcare_gov_html", "cms_price_transparency_html", "medicaid_nadac_html",
		"usps_docs_html", "sba_dsbs_loans_html",
	} {
		if wave3K2DefaultExtractorID(mode) == adapterID {
			return mode
		}
	}
	return ""
}
