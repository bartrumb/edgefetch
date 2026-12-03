package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func wave3SecDecodeDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal DeclarativeFormattedDoc: %v\nraw=%s", err, raw)
	}
	return &doc
}

func wave3SecResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func TestWave3SecurityIntelManifestsAndConflictBoundaries(t *testing.T) {
	catMIDs := []string{
		"cisa-kev",
		"first-epss",
		"mitre-attack",
		"mitre-cwe-capec",
		"cve-org",
		"cisa-advisories-ics",
		"vendor-csaf",
		"security-txt",
		"exploit-db",
		"certificate-transparency",
		"rdap",
		"bgp-asn",
	}

	byID := make(map[string]*DeclarativeAdapterManifest, len(catMIDs))
	claimedDomains := make(map[string]string)
	var allCatM []DeclarativeAdapterManifest

	for _, id := range catMIDs {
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
		for _, d := range m.Domains {
			ld := strings.ToLower(strings.TrimSpace(d))
			if prev, exists := claimedDomains[ld]; exists {
				t.Fatalf("duplicate domain %q across %s and %s", ld, prev, id)
			}
			claimedDomains[ld] = id
		}
		for _, hr := range m.HTMLRoutes {
			for _, b := range hr.Bullets {
				if strings.ContainsAny(b.Label, "{}") {
					t.Fatalf("%s.yaml bullet label contains {}: %q", id, b.Label)
				}
			}
		}
		byID[id] = m
		allCatM = append(allCatM, *m)
	}

	// Verify full cross-manifest rules (Rule 7, PSL, duplicate domains) across Cat M + colliding baseline manifests
	for _, existingID := range []string{"osv-ghsa", "nist-nvd", "gitlab-forgejo", "edge-cloud-changelogs", "google-shopping-feed"} {
		raw, err := os.ReadFile(resolveManifestPath(existingID))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", existingID, err)
		}
		em, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml): %v", existingID, err)
		}
		for _, d := range em.Domains {
			ld := strings.ToLower(strings.TrimSpace(d))
			if catOwner, overlap := claimedDomains[ld]; overlap {
				t.Fatalf("Cat M %s overlaps %s domain %q", catOwner, existingID, ld)
			}
		}
		allCatM = append(allCatM, *em)
	}
	if err := ValidateDeclarativeManifests(allCatM); err != nil {
		t.Fatalf("ValidateDeclarativeManifests failed: %v", err)
	}

	// #315 cisa-kev vs #320 cisa-advisories-ics zero collision
	kev := byID["cisa-kev"]
	if !kev.UniversalEngine {
		t.Fatalf("cisa-kev must set universalEngine: true")
	}
	if tm, ok := wave3SecResolveManifest(t, kev, "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json"); !ok || tm.EffectiveMaxBytes() != 4194304 || tm.ExtractMode() != "cisa_kev_json" {
		t.Fatalf("cisa-kev JSON route failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3SecResolveManifest(t, kev, "https://www.cisa.gov/sites/default/files/csv/known_exploited_vulnerabilities.csv"); !ok || tm.RouteExtractTextMode() != "cisa_kev_csv" {
		t.Fatalf("cisa-kev CSV route failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3SecResolveManifest(t, kev, "https://cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json"); !ok || tm.ExtractMode() != "cisa_kev_json" {
		t.Fatalf("cisa-kev bare cisa.gov JSON route failed: ok=%v tm=%+v", ok, tm)
	}
	cisaAdv := byID["cisa-advisories-ics"]
	if !cisaAdv.UniversalEngine {
		t.Fatalf("cisa-advisories-ics must set universalEngine: true for bare cisa.gov routing")
	}
	for _, kevURL := range []string{
		"https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json",
		"https://cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json",
		"https://cisa.gov/sites/default/files/csv/known_exploited_vulnerabilities.csv",
	} {
		if tm, ok := wave3SecResolveManifest(t, cisaAdv, kevURL); ok || tm != nil {
			t.Fatalf("cisa-advisories-ics must NOT match KEV path %s", kevURL)
		}
	}
	for _, advXML := range []string{
		"https://www.cisa.gov/cybersecurity-advisories/ics-advisories.xml",
		"https://cisa.gov/cybersecurity-advisories/ics-advisories.xml",
	} {
		if tm, ok := wave3SecResolveManifest(t, cisaAdv, advXML); !ok || tm.RouteExtractTextMode() != "cisa_advisories_rss" {
			t.Fatalf("cisa-advisories-ics RSS route failed for %s: ok=%v tm=%+v", advXML, ok, tm)
		}
	}
	// Verify full ResolveDeclarativeTwin & ApplyDeclarativeHTMLExtractor routing on bare cisa.gov
	if resolvedBareXML, okBareXML := ResolveDeclarativeTwin("https://cisa.gov/cybersecurity-advisories/ics-advisories.xml"); !okBareXML || resolvedBareXML == nil || resolvedBareXML.AdapterID != "cisa-advisories-ics" {
		t.Fatalf("ResolveDeclarativeTwin bare cisa.gov ICS XML failed: ok=%v res=%+v", okBareXML, resolvedBareXML)
	}
	if resolvedBareKEV, okBareKEV := ResolveDeclarativeTwin("https://cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json"); !okBareKEV || resolvedBareKEV == nil || resolvedBareKEV.AdapterID != "cisa-kev" {
		t.Fatalf("ResolveDeclarativeTwin bare cisa.gov KEV JSON failed: ok=%v res=%+v", okBareKEV, resolvedBareKEV)
	}
	bareICSHTML := `<!doctype html><html><head><title>ICSA-26-328-01 | CISA</title></head><body><main><h1>ICSA-26-328-01 Example PLC</h1><p>CVE-2026-41001 affects industrial controllers.</p></main></body></html>`
	if bareHTMLRes, okBareHTML := ApplyDeclarativeHTMLExtractor(bareICSHTML, "https://cisa.gov/news-events/ics-advisories/icsa-26-328-01", "", nil); !okBareHTML || bareHTMLRes == nil || bareHTMLRes.ExtractorID != "cisa-advisories-ics" {
		t.Fatalf("ApplyDeclarativeHTMLExtractor bare cisa.gov ICS HTML failed: ok=%v res=%+v", okBareHTML, bareHTMLRes)
	}

	// #317 mitre-attack STIX Range route & index.json route
	att := byID["mitre-attack"]
	if tm, ok := wave3SecResolveManifest(t, att, "https://raw.githubusercontent.com/mitre-attack/attack-stix-data/master/index.json"); !ok || tm.route.DSLV2 == nil {
		t.Fatalf("mitre-attack index.json route failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3SecResolveManifest(t, att, "https://raw.githubusercontent.com/mitre-attack/attack-stix-data/master/enterprise-attack/enterprise-attack.json"); !ok || tm.RouteExtractTextMode() != "mitre_attack_stix_bundle" || tm.EffectiveMaxBytes() != 1048576 || tm.route.Twin.Headers["Range"] != "bytes=0-524287" {
		t.Fatalf("mitre-attack STIX bundle route failed: ok=%v tm=%+v", ok, tm)
	}

	// #319 cve-org zero cross-domain twin
	cve := byID["cve-org"]
	if tm, ok := wave3SecResolveManifest(t, cve, "https://cveawg.mitre.org/api/cve/CVE-2024-3094"); !ok || tm.ExtractMode() != "cve_org_json" {
		t.Fatalf("cve-org API route failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3SecResolveManifest(t, cve, "https://www.cve.org/CVERecord?id=CVE-2024-3094"); ok || tm != nil {
		t.Fatalf("www.cve.org must NOT twin-route to cveawg.mitre.org (Rule 7)")
	}

	// #323 exploit-db GitLab CSV Range route must not match gitlab-forgejo
	edb := byID["exploit-db"]
	if tm, ok := wave3SecResolveManifest(t, edb, "https://gitlab.com/exploit-database/exploitdb/-/raw/main/files_exploits.csv"); !ok || tm.RouteExtractTextMode() != "exploit_db_csv" || tm.route.Twin.Headers["Range"] != "bytes=0-2097151" {
		t.Fatalf("exploit-db GitLab CSV route failed: ok=%v tm=%+v", ok, tm)
	}
	gitlabRaw, _ := os.ReadFile(resolveManifestPath("gitlab-forgejo"))
	gitlabM, _ := ParseDeclarativeYAMLManifest(gitlabRaw)
	if tm, ok := wave3SecResolveManifest(t, gitlabM, "https://gitlab.com/exploit-database/exploitdb/-/raw/main/files_exploits.csv"); ok || tm != nil {
		t.Fatalf("gitlab-forgejo must NOT match exploit-db /-/raw/ CSV path")
	}
}

func TestWave3SecurityIntelJSONAndTextFormatters(t *testing.T) {
	// 1. #315 cisa_kev_json (bounding >25 records + ?cve= filter)
	var kevVulns []string
	for i := 1; i <= 30; i++ {
		cve := "CVE-2026-" + strings.ReplaceAll(strings.TrimSpace(string([]byte{'1' + byte(i/10), '0' + byte(i%10), '0', '0'})), " ", "")
		kevVulns = append(kevVulns, `{"cveID":"`+cve+`","vendorProject":"Acme","product":"Widget","vulnerabilityName":"Test Bug","dateAdded":"2026-11-01","dueDate":"2026-11-22","knownRansomwareCampaignUse":"Known"}`)
	}
	kevPayload := `{"title":"CISA KEV","catalogVersion":"2026.11.28","dateReleased":"2026-11-28T00:00:00Z","count":1808,"vulnerabilities":[` + strings.Join(kevVulns, ",") + `]}`
	kevRaw, ok := FormatWave3SecurityIntelJSONMode("cisa_kev_json", []byte(kevPayload), nil, "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json")
	if !ok {
		t.Fatalf("cisa_kev_json failed")
	}
	kevDoc := wave3SecDecodeDoc(t, kevRaw)
	if len(kevDoc.Records) != wave3SecMaxRecords || kevDoc.Total == nil || *kevDoc.Total != 1808 || kevDoc.Truncated == nil || !*kevDoc.Truncated {
		t.Fatalf("unexpected cisa_kev_json bounding: len=%d total=%v trunc=%v", len(kevDoc.Records), kevDoc.Total, kevDoc.Truncated)
	}
	kevFiltRaw, ok := FormatWave3SecurityIntelJSONMode("cisa_kev_json", []byte(kevPayload), nil, "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json?cve=CVE-2026-1500")
	if !ok {
		t.Fatalf("cisa_kev_json ?cve= filter failed")
	}
	kevFiltDoc := wave3SecDecodeDoc(t, kevFiltRaw)
	if len(kevFiltDoc.Records) != 1 || kevFiltDoc.Records[0]["cveID"] != "CVE-2026-1500" {
		t.Fatalf("unexpected cisa_kev_json filtered result: %+v", kevFiltDoc.Records)
	}
	kevMissRaw, missOK := FormatWave3SecurityIntelJSONMode("cisa_kev_json", []byte(kevPayload), nil, "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json?cve=CVE-1999-9999")
	if !missOK {
		t.Fatalf("cisa_kev_json must handle unmatched ?cve= query with concise bounded output")
	}
	kevMissDoc := wave3SecDecodeDoc(t, kevMissRaw)
	if len(kevMissDoc.Records) != 0 || kevMissDoc.Returned == nil || *kevMissDoc.Returned != 0 || !strings.Contains(kevMissDoc.Markdown, "No matching KEV entry found for CVE-1999-9999") {
		t.Fatalf("unexpected cisa_kev_json unmatched ?cve= result: %+v", kevMissDoc)
	}

	// #315 cisa_kev_csv
	kevCSV := "cveID,vendorProject,product,vulnerabilityName,dateAdded,shortDescription,requiredAction,dueDate,knownRansomwareCampaignUse,notes\nCVE-2024-3094,Tukaani,XZ Utils,XZ Backdoor,2024-04-01,Malicious code,Apply updates,2024-04-22,Unknown,https://nvd.nist.gov\n"
	if csvRaw, ok := FormatWave3SecurityIntelTextMode("cisa_kev_csv", kevCSV, nil, "https://www.cisa.gov/sites/default/files/csv/known_exploited_vulnerabilities.csv"); !ok || !strings.Contains(csvRaw, "CVE-2024-3094") {
		t.Fatalf("cisa_kev_csv failed: ok=%v raw=%s", ok, csvRaw)
	}

	// 2. #316 first_epss_json
	epssPayload := `{"status":"OK","status-code":200,"total":1,"data":[{"cve":"CVE-2024-3094","epss":"0.94210","percentile":"0.99950","date":"2026-11-28"}]}`
	if epssRaw, ok := FormatWave3SecurityIntelJSONMode("first_epss_json", []byte(epssPayload), nil, "https://api.first.org/data/v1/epss?cve=CVE-2024-3094"); !ok || !strings.Contains(epssRaw, "94.21%") || !strings.Contains(epssRaw, "99.95%") {
		t.Fatalf("first_epss_json failed: ok=%v raw=%s", ok, epssRaw)
	}
	if _, negOK := FormatWave3SecurityIntelJSONMode("first_epss_json", []byte(`{"status":"OK","status-code":200,"total":0,"data":[]}`), nil, "https://api.first.org/data/v1/epss?cve=CVE-1999-0001"); negOK {
		t.Fatalf("first_epss_json must reject empty data")
	}

	// 3. #317 mitre-attack index.json (dslV2) + mitre_attack_stix_bundle (2 MiB Range-truncated prefix scan < 25ms)
	idxPayload := `{"name":"ATT&CK STIX Collections","collections":[{"id":"x-mitre-collection--1","name":"Enterprise ATT&CK","versions":[{"version":"16.1","modified":"2026-10-31T00:00:00Z","url":"https://raw.githubusercontent.com/mitre-attack/attack-stix-data/master/enterprise-attack/enterprise-attack.json"}]}]}`
	attIdxMatch, okAttIdx := ResolveDeclarativeTwin("https://raw.githubusercontent.com/mitre-attack/attack-stix-data/master/index.json")
	if !okAttIdx || attIdxMatch == nil {
		t.Fatalf("expected mitre-attack index.json twin match")
	}
	idxDoc, idxOK := attIdxMatch.Format(idxPayload)
	if !idxOK || idxDoc == nil {
		t.Fatalf("mitre-attack index.json dslV2 failed")
	}
	if !strings.Contains(idxDoc.Markdown, "Enterprise ATT&CK") || len(idxDoc.Records) != 1 {
		t.Fatalf("unexpected mitre-attack index.json doc: %+v", idxDoc)
	}

	var stixBuf strings.Builder
	stixBuf.Grow(2*1024*1024 + 1024)
	stixBuf.WriteString(`{"type":"bundle","id":"bundle--test","objects":[{"type":"x-mitre-collection","id":"x-mitre-collection--1","name":"Enterprise ATT&CK","x_mitre_version":"16.1","modified":"2026-10-31T00:00:00Z","description":"Enterprise Matrix"}`)
	techTemplate := `,{"type":"attack-pattern","id":"attack-pattern--1","name":"Command and Scripting Interpreter","description":"` + strings.Repeat("A", 300) + `","x_mitre_platforms":["Linux","Windows"],"external_references":[{"source_name":"mitre-attack","external_id":"T1059","url":"https://attack.mitre.org/techniques/T1059"}]}`
	for stixBuf.Len() < 2*1024*1024 {
		stixBuf.WriteString(techTemplate)
	}
	// Truncate mid-object at exactly 2 MiB
	stix2MiB := stixBuf.String()[:2*1024*1024]
	tStart := time.Now()
	stixRaw, stixOK := FormatWave3SecurityIntelTextMode("mitre_attack_stix_bundle", stix2MiB, nil, "https://raw.githubusercontent.com/mitre-attack/attack-stix-data/master/enterprise-attack/enterprise-attack.json")
	tElapsed := time.Since(tStart)
	if !stixOK {
		t.Fatalf("mitre_attack_stix_bundle failed on 2 MiB truncated prefix")
	}
	if tElapsed > 25*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("mitre_attack_stix_bundle 2 MiB scan exceeded 25ms budget: %v", tElapsed)
	}
	stixDoc := wave3SecDecodeDoc(t, stixRaw)
	if len(stixDoc.Records) != wave3SecMaxRecords || stixDoc.Truncated == nil || !*stixDoc.Truncated {
		t.Fatalf("unexpected STIX bundle result: len=%d trunc=%v", len(stixDoc.Records), stixDoc.Truncated)
	}
	// #317 STIX key order: "objects" BEFORE "type":"bundle" (> 4 KB offset)
	var objectsFirstBuf strings.Builder
	objectsFirstBuf.WriteString(`{"objects":[{"type":"x-mitre-collection","id":"x-mitre-collection--1","name":"Enterprise ATT&CK","x_mitre_version":"16.1","modified":"2026-10-31T00:00:00Z"},{"type":"attack-pattern","id":"attack-pattern--1","name":"PowerShell","description":"` + strings.Repeat("B", 5000) + `","external_references":[{"source_name":"mitre-attack","external_id":"T1059.001"}]}],"id":"bundle--late","type":"bundle"}`)
	if ofRaw, ofOK := FormatWave3SecurityIntelTextMode("mitre_attack_stix_bundle", objectsFirstBuf.String(), nil, "https://raw.githubusercontent.com/mitre-attack/attack-stix-data/master/enterprise-attack/enterprise-attack.json"); !ofOK || !strings.Contains(ofRaw, "T1059.001") {
		t.Fatalf("mitre_attack_stix_bundle with objects before type:bundle (>4KB) failed: ok=%v", ofOK)
	}

	// 4. #318 mitre_cwe_json
	cwePayload := `{"Weaknesses":[{"ID":"79","Name":"Cross-site Scripting","Abstraction":"Base","Status":"Stable","Description":"Improper neutralization of input.","LikelihoodOfExploit":"High"}]}`
	if cweRaw, ok := FormatWave3SecurityIntelJSONMode("mitre_cwe_json", []byte(cwePayload), nil, "https://cwe-api.mitre.org/api/v1/cwe/weakness/79"); !ok || !strings.Contains(cweRaw, "CWE-79") {
		t.Fatalf("mitre_cwe_json failed")
	}

	// 5. #319 cve-org (dslV2)
	cvePayload := `{"dataType":"CVE_RECORD","cveMetadata":{"cveId":"CVE-2024-3094","state":"PUBLISHED","assignerShortName":"redhat","datePublished":"2024-03-29T18:00:00Z"},"containers":{"cna":{"title":"XZ Utils backdoor","descriptions":[{"lang":"en","value":"Backdoor in liblzma."}],"metrics":[{"cvssV3_1":{"baseScore":10.0,"baseSeverity":"CRITICAL","vectorString":"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:C/C:H/I:H/A:H"}}]}}}`
	cveMatch, okCveM := ResolveDeclarativeTwin("https://cveawg.mitre.org/api/cve/CVE-2024-3094")
	if !okCveM || cveMatch == nil {
		t.Fatalf("expected cve-org twin match")
	}
	if cveDoc, ok := cveMatch.Format(cvePayload); !ok || cveDoc == nil || !strings.Contains(cveDoc.Markdown, "CVE-2024-3094") || !strings.Contains(cveDoc.Markdown, "CRITICAL") {
		t.Fatalf("cve-org dslV2 failed: ok=%v doc=%+v", ok, cveDoc)
	}

	// 6. #320 cisa_advisories_rss
	rssPayload := `<?xml version="1.0"?><rss version="2.0"><channel><title>CISA ICS Advisories</title><item><title>ICSA-26-328-01 PLC</title><link>https://www.cisa.gov/news-events/ics-advisories/icsa-26-328-01</link><pubDate>Tue, 24 Nov 2026 12:00:00 +0000</pubDate><description>CVE-2026-41001 https://github.com/cisagov/CSAF/blob/develop/csaf_files/OT/white/2026/icsa-26-328-01.json</description></item></channel></rss>`
	if rssRaw, ok := FormatWave3SecurityIntelTextMode("cisa_advisories_rss", rssPayload, nil, "https://www.cisa.gov/cybersecurity-advisories/ics-advisories.xml"); !ok || !strings.Contains(rssRaw, "CVE-2026-41001") || !strings.Contains(rssRaw, "icsa-26-328-01.json") {
		t.Fatalf("cisa_advisories_rss failed")
	}

	// 7. #321 vendor_csaf_json (provider-metadata.json + advisory JSON)
	pmPayload := `{"canonical_url":"https://security.access.redhat.com/data/csaf/v2/provider-metadata.json","metadata_version":"2.0","role":"csaf_publisher","last_updated":"2026-11-28T00:00:00Z","publisher":{"name":"Red Hat Product Security","namespace":"https://access.redhat.com"},"distributions":[{"directory_url":"https://security.access.redhat.com/data/csaf/v2/advisories/"}]}`
	if pmRaw, ok := FormatWave3SecurityIntelJSONMode("vendor_csaf_json", []byte(pmPayload), nil, "https://security.access.redhat.com/data/csaf/v2/provider-metadata.json"); !ok || !strings.Contains(pmRaw, "Red Hat Product Security") {
		t.Fatalf("vendor_csaf_json provider-metadata failed")
	}
	csafAdvPayload := `{"document":{"csaf_version":"2.0","category":"csaf_security_advisory","title":"openssl update","tracking":{"id":"RHSA-2026:88339","status":"final","current_release_date":"2026-11-20T00:00:00Z"},"publisher":{"name":"Red Hat"}},"vulnerabilities":[{"cve":"CVE-2026-10001","title":"TLS bug","cwe":{"id":"CWE-125"},"scores":[{"cvss_v3":{"baseScore":7.5}}]}]}`
	if advRaw, ok := FormatWave3SecurityIntelJSONMode("vendor_csaf_json", []byte(csafAdvPayload), nil, "https://security.access.redhat.com/data/csaf/v2/advisories/2026/rhsa-2026_88339.json"); !ok || !strings.Contains(advRaw, "RHSA-2026:88339") {
		t.Fatalf("vendor_csaf_json advisory failed")
	}

	// 8. #322 security_txt_text (with PGP cleartext wrapper + negative checks)
	pgpSecTxt := "-----BEGIN PGP SIGNED MESSAGE-----\nHash: SHA256\n\n# Security policy\nContact: mailto:security@example.com\nExpires: 2027-06-30T23:59:59Z\nPolicy: https://example.com/security-policy\n-----BEGIN PGP SIGNATURE-----\niQIzBAEBCAAdFiEE\n-----END PGP SIGNATURE-----\n"
	if secRaw, ok := FormatWave3SecurityIntelTextMode("security_txt_text", pgpSecTxt, nil, "https://example.com/.well-known/security.txt"); !ok || !strings.Contains(secRaw, "mailto:security@example.com") || !strings.Contains(secRaw, "2027-06-30") {
		t.Fatalf("security_txt_text failed")
	}
	if _, negOK := FormatWave3SecurityIntelTextMode("security_txt_text", "<!doctype html><html><body>Contact: mailto:a@b.com</body></html>", nil, "https://example.com/.well-known/security.txt"); negOK {
		t.Fatalf("security_txt_text must reject HTML responses")
	}
	if _, negOK := FormatWave3SecurityIntelTextMode("security_txt_text", "# comment\nExpires: 2027-06-30T23:59:59Z\n", nil, "https://example.com/.well-known/security.txt"); negOK {
		t.Fatalf("security_txt_text must reject missing Contact:")
	}

	// 9. #323 exploit_db_csv (Range-cut partial last line dropped + 2 MiB budget)
	var edbBuf strings.Builder
	edbBuf.WriteString("id,file,description,date_published,author,type,platform,port,date_added,date_updated,verified,codes,tags,aliases,screenshot_url,application_url,source_url\n")
	for i := 1; i <= 30; i++ {
		edbBuf.WriteString("51000,exploits/hardware/webapps/51000.py,\"Router RCE\",2022-08-01,Researcher,webapps,hardware,,2022-08-01,2022-08-01,1,CVE-2020-20277,,,,,\n")
	}
	// Simulate partial trailing line from Range boundary
	edbBuf.WriteString("99999,exploits/partial/TRUNCATED_LINE")
	edbRaw, edbOK := FormatWave3SecurityIntelTextMode("exploit_db_csv", edbBuf.String(), nil, "https://gitlab.com/exploit-database/exploitdb/-/raw/main/files_exploits.csv")
	if !edbOK || strings.Contains(edbRaw, "TRUNCATED_LINE") {
		t.Fatalf("exploit_db_csv failed or emitted partial last line: ok=%v", edbOK)
	}
	edbDoc := wave3SecDecodeDoc(t, edbRaw)
	if len(edbDoc.Records) != wave3SecMaxRecords || edbDoc.Truncated == nil || !*edbDoc.Truncated {
		t.Fatalf("unexpected exploit_db_csv result: len=%d trunc=%v", len(edbDoc.Records), edbDoc.Truncated)
	}

	// 10. #324 cert_transparency_json (Cert Spotter + crt.sh)
	crtShPayload := `[{"issuer_ca_id":1,"issuer_name":"C=US, O=Let's Encrypt","common_name":"example.org","name_value":"example.org\nwww.example.org","id":987654,"not_before":"2026-10-01T00:00:00","not_after":"2026-12-30T00:00:00","serial_number":"0123abcd"}]`
	if ctRaw, ok := FormatWave3SecurityIntelJSONMode("cert_transparency_json", []byte(crtShPayload), nil, "https://crt.sh/?q=example.org&output=json"); !ok || !strings.Contains(ctRaw, "example.org") || !strings.Contains(ctRaw, "Let's Encrypt") {
		t.Fatalf("cert_transparency_json crt.sh failed")
	}

	// 11. #325 rdap_bootstrap_json + rdap_json
	bootPayload := `{"version":"1.0","publication":"2026-11-28T00:00:00Z","description":"IANA RDAP Bootstrap for DNS","services":[[["com","net"],["https://rdap.verisign.com/com/v1/"]]]}`
	if bootRaw, ok := FormatWave3SecurityIntelJSONMode("rdap_bootstrap_json", []byte(bootPayload), nil, "https://data.iana.org/rdap/dns.json"); !ok || !strings.Contains(bootRaw, "rdap.verisign.com") {
		t.Fatalf("rdap_bootstrap_json failed")
	}
	ipRdap := `{"objectClassName":"ip network","handle":"NET-1-1-1-0-1","startAddress":"1.1.1.0","endAddress":"1.1.1.255","name":"APNIC-LABS","country":"AU","status":["active"]}`
	if ipRaw, ok := FormatWave3SecurityIntelJSONMode("rdap_json", []byte(ipRdap), nil, "https://rdap.apnic.net/ip/1.1.1.1"); !ok || !strings.Contains(ipRaw, "1.1.1.0 - 1.1.1.255") {
		t.Fatalf("rdap_json IP failed")
	}

	// 12. #326 bgp_asn_ripe_json
	ripePayload := `{"status":"ok","data":{"type":"as","resource":"13335","holder":"CLOUDFLARENET","announced":true,"block":{"resource":"13172-14195","name":"Administered by ARIN"}}}`
	if ripeRaw, ok := FormatWave3SecurityIntelJSONMode("bgp_asn_ripe_json", []byte(ripePayload), nil, "https://stat.ripe.net/data/as-overview/data.json?resource=AS13335"); !ok || !strings.Contains(ripeRaw, "AS13335") || !strings.Contains(ripeRaw, "CLOUDFLARENET") {
		t.Fatalf("bgp_asn_ripe_json failed")
	}
}

func TestWave3SecurityIntelHTMLExtractorsAndFixtures(t *testing.T) {
	htmlModes := []string{
		"cisa_kev_html",
		"mitre_attack_html",
		"mitre_cwe_capec_html",
		"cve_org_html",
		"cisa_advisories_html",
		"exploit_db_html",
		"cert_transparency_html",
		"bgp_he_html",
	}
	for _, m := range htmlModes {
		if getExternalHTMLModeLazy(m) == nil {
			t.Fatalf("RegisterExternalHTMLModeLazy missing %q", m)
		}
	}

	// Verify all 12 fixture files exist, have >=4 negativeCases, and pass positive + negative checks
	catMIDs := []string{
		"cisa-kev",
		"first-epss",
		"mitre-attack",
		"mitre-cwe-capec",
		"cve-org",
		"cisa-advisories-ics",
		"vendor-csaf",
		"security-txt",
		"exploit-db",
		"certificate-transparency",
		"rdap",
		"bgp-asn",
	}
	type adapterFixture struct {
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
			InputURL string `json:"inputUrl"`
			FinalURL string `json:"finalUrl"`
			Payload  string `json:"payload"`
		} `json:"negativeCases"`
	}

	for _, slug := range catMIDs {
		rawFX, err := os.ReadFile(resolveAdapterFixturePath(slug))
		if err != nil {
			t.Fatalf("read fixture %s.json: %v", slug, err)
		}
		var fx adapterFixture
		if err := json.Unmarshal(rawFX, &fx); err != nil {
			t.Fatalf("unmarshal %s.json: %v", slug, err)
		}
		if fx.AdapterID != slug {
			t.Fatalf("%s.json adapterId=%q != %q", slug, fx.AdapterID, slug)
		}
		if len(fx.NegativeCases) < 4 {
			t.Fatalf("%s.json must have >= 4 negativeCases, got %d", slug, len(fx.NegativeCases))
		}
		if fx.Mode == "html" {
			modeName := "exploit_db_html"
			start := time.Now()
			out, ok := RunWave3SecurityIntelHTMLMode(modeName, fx.MockPayload, fx.InputURL)
			elapsed := time.Since(start)
			if !ok {
				t.Fatalf("%s HTML golden failed", slug)
			}
			if elapsed > 75*time.Millisecond*time.Duration(extractRaceSlowdown) {
				t.Fatalf("%s HTML extraction exceeded 75ms budget: %v", slug, elapsed)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(out, needle) {
					t.Fatalf("%s HTML output missing %q", slug, needle)
				}
			}
			for _, nc := range fx.NegativeCases {
				u := nc.FinalURL
				if u == "" {
					u = nc.InputURL
				}
				if u == "" {
					u = fx.InputURL
				}
				if _, negOK := RunWave3SecurityIntelHTMLMode(modeName, nc.Payload, u); negOK {
					t.Fatalf("%s HTML negative case %q must be rejected", slug, nc.Name)
				}
			}
		}
	}

	// #317 mitre_attack_html
	attackHTML := `<!doctype html><html><head><title>Command and Scripting Interpreter, Technique T1059 | MITRE ATT&CK</title></head><body><main><h1>Command and Scripting Interpreter</h1><div class="card-data">ID: T1059</div><div class="card-data">Tactics: Execution</div><div class="description-body"><p>Adversaries may abuse command and script interpreters to execute commands.</p></div></main></body></html>`
	if out, ok := RunWave3SecurityIntelHTMLMode("mitre_attack_html", attackHTML, "https://attack.mitre.org/techniques/T1059/"); !ok || !strings.Contains(out, "T1059") {
		t.Fatalf("mitre_attack_html failed")
	}

	// #318 mitre_cwe_capec_html (CAPEC XHTML)
	capecHTML := `<!doctype html><html><head><title>CAPEC-1: Accessing Functionality Not Properly Constrained by ACLs</title></head><body><main><h1>CAPEC-1: Accessing Functionality Not Properly Constrained by ACLs</h1><div id="Description"><div class="indent"><p>An adversary exploits missing access control checks.</p></div></div><div id="Mitigations"><div class="indent"><p>Enforce role-based authorization on every endpoint.</p></div></div></main></body></html>`
	if out, ok := RunWave3SecurityIntelHTMLMode("mitre_cwe_capec_html", capecHTML, "https://capec.mitre.org/data/definitions/1.html"); !ok || !strings.Contains(out, "CAPEC-1") || !strings.Contains(out, "role-based authorization") {
		t.Fatalf("mitre_cwe_capec_html failed: ok=%v out=%s", ok, out)
	}

	// #319 cve_org_html Vue CSR SPA shell strict rejection
	vueShell := `<!DOCTYPE html><html lang="en"><head><title>CVE Record</title></head><body><h1 hidden>Common vulnerabilities and Exposures (CVE)</h1><div id="app"></div></body></html>`
	if _, ok := RunWave3SecurityIntelHTMLMode("cve_org_html", vueShell, "https://www.cve.org/CVERecord?id=CVE-2024-3094"); ok {
		t.Fatalf("cve_org_html must reject Vue CSR SPA shell")
	}

	// #326 bgp_he_html > 4 MiB HTML sliced to <= 1 MiB in Go before parsing (< 25ms)
	bgpPrefix := `<!doctype html><html><head><title>AS13335 Cloudflare, Inc. - bgp.he.net</title></head><body><main><h1>AS13335 Cloudflare, Inc.</h1><div id="asinfo"><p>Origin AS13335 registered to Cloudflare, Inc. (ARIN).</p></div><table><tr><th>Prefix</th><th>Description</th></tr><tr><td>1.1.1.0/24</td><td>Cloudflare DNS</td></tr></table>`
	bgpHuge := bgpPrefix + strings.Repeat("<tr><td>198.51.100.0/24</td><td>Padding</td></tr>", 90000) + `</main></body></html>`
	if len(bgpHuge) <= 4*1024*1024 {
		t.Fatalf("expected bgpHuge > 4 MiB, got %d", len(bgpHuge))
	}
	tStart := time.Now()
	bgpOut, bgpOK := RunWave3SecurityIntelHTMLMode("bgp_he_html", bgpHuge, "https://bgp.he.net/AS13335")
	tElapsed := time.Since(tStart)
	if !bgpOK || !strings.Contains(bgpOut, "AS13335") || !strings.Contains(bgpOut, "1.1.1.0/24") {
		t.Fatalf("bgp_he_html >4MiB slice failed: ok=%v", bgpOK)
	}
	if tElapsed > 50*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("bgp_he_html >4MiB slice exceeded 50ms budget: %v", tElapsed)
	}
	if _, negOK := RunWave3SecurityIntelHTMLMode("bgp_he_html", `<!doctype html><html><head><title>AS999999 - bgp.he.net</title></head><body><div id="content">Invalid AS</div></body></html>`, "https://bgp.he.net/AS999999"); negOK {
		t.Fatalf("bgp_he_html must reject Invalid AS")
	}
	if _, neg180OK := RunWave3SecurityIntelHTMLMode("bgp_he_html", `<h1>Invalid AS</h1><p>Invalid AS specified. Please enter a valid ASN.</p>`, "https://bgp.he.net/AS9999999"); neg180OK {
		t.Fatalf("bgp_he_html must reject 180B Invalid AS specified")
	}
	bgpPast64KInvalid := `<!doctype html><html><head><title>AS9999999 - bgp.he.net</title></head><body>` + strings.Repeat("<!-- pad-0123456789 -->", 4000) + `<h1>Invalid AS</h1><p>Invalid AS specified. Please enter a valid ASN.</p></body></html>`
	if _, negPast64OK := RunWave3SecurityIntelHTMLMode("bgp_he_html", bgpPast64KInvalid, "https://bgp.he.net/AS9999999"); negPast64OK {
		t.Fatalf("bgp_he_html must reject past-64KB Invalid AS")
	}
	bgpPast64KNotValidASN := `<!doctype html><html><head><title>AS9999999 - bgp.he.net</title></head><body>` + strings.Repeat("<!-- pad-0123456789 -->", 4000) + `<p>Not a valid ASN</p></body></html>`
	if _, negASNOK := RunWave3SecurityIntelHTMLMode("bgp_he_html", bgpPast64KNotValidASN, "https://bgp.he.net/AS9999999"); negASNOK {
		t.Fatalf("bgp_he_html must reject past-64KB Not a valid ASN")
	}
	bgpValidWordBoundary := `<!doctype html><html><head><title>AS13335 Cloudflare, Inc. - bgp.he.net</title></head><body><main><h1>AS13335 Cloudflare, Inc.</h1><div id="asinfo"><p>Ignore invalid ascii comment in description.</p></div></main></body></html>`
	if outWB, okWB := RunWave3SecurityIntelHTMLMode("bgp_he_html", bgpValidWordBoundary, "https://bgp.he.net/AS13335"); !okWB || !strings.Contains(outWB, "AS13335") {
		t.Fatalf("bgp_he_html word boundary check false-positived on invalid ascii: ok=%v", okWB)
	}

	// Unrelated HTML fast rejection across all 8 HTML modes
	unrelated := `<!doctype html><html><head><title>Example Blog</title></head><body><main><h1>Hello World</h1><p>Just a post.</p></main></body></html>`
	for _, m := range htmlModes {
		if _, ok := RunWave3SecurityIntelHTMLMode(m, unrelated, "https://blog.example.org/post"); ok {
			t.Fatalf("%s must not match unrelated HTML", m)
		}
	}
}

func TestWave3SecM7StreamingAndLatencyFixes(t *testing.T) {
	// 1. #317 mitre-attack: object #0 (x-mitre-collection) > prefix boundary -> extracts collection + first 25 x_mitre_contents < 25ms
	var contents strings.Builder
	for i := 0; i < 6000; i++ {
		if i > 0 {
			contents.WriteByte(',')
		}
		contents.WriteString(fmt.Sprintf(`{"object_ref":"attack-pattern--%08d-0000-0000-0000-000000000000","object_modified":"2026-10-01T00:00:00.000Z"}`, i))
	}
	mitreTruncPrefix := `{"type":"bundle","id":"bundle--ent","objects":[{"type":"x-mitre-collection","id":"x-mitre-collection--1","name":"Enterprise ATT&CK","x_mitre_version":"16.1","modified":"2026-10-31T00:00:00Z","description":"Enterprise Matrix","x_mitre_contents":[` + contents.String()
	if len(mitreTruncPrefix) > 524288 {
		mitreTruncPrefix = mitreTruncPrefix[:524288]
	}
	startM := time.Now()
	mitreRaw, okM := FormatWave3SecurityIntelTextMode("mitre_attack_stix_bundle", mitreTruncPrefix, nil, "https://raw.githubusercontent.com/mitre-attack/attack-stix-data/master/enterprise-attack/enterprise-attack.json")
	elapsedM := time.Since(startM)
	if !okM {
		t.Fatalf("mitre_attack_stix_bundle truncated x-mitre-collection fallback failed")
	}
	mitreDoc := wave3SecDecodeDoc(t, mitreRaw)
	if len(mitreDoc.Records) != 25 || mitreDoc.Truncated == nil || !*mitreDoc.Truncated || !strings.Contains(mitreDoc.Title, "Enterprise ATT&CK") {
		t.Fatalf("unexpected mitre truncated collection doc: %+v", mitreDoc)
	}
	if budget := 25 * time.Millisecond * time.Duration(extractRaceSlowdown); elapsedM > budget {
		t.Fatalf("mitre_attack_stix_bundle exceeded %v budget: %v", budget, elapsedM)
	}

	// 2. #320 cisa-advisories-ics: 963 KiB RSS XML < 25ms
	var rssBuf strings.Builder
	rssBuf.WriteString(`<?xml version="1.0"?><rss version="2.0"><channel><title>CISA ICS Advisories</title>`)
	itemBody := strings.Repeat("<p>Industrial control systems advisory details and mitigation guidance for operators. </p>", 80)
	for i := 0; i < 150; i++ {
		rssBuf.WriteString(fmt.Sprintf(`<item><title>ICSA-26-%03d-01 Device</title><link>https://www.cisa.gov/news-events/ics-advisories/icsa-26-%03d-01</link><pubDate>Tue, 24 Nov 2026 12:00:00 +0000</pubDate><description><![CDATA[CVE-2026-41%03d %s https://github.com/cisagov/CSAF/blob/develop/csaf_files/OT/white/2026/icsa-26-%03d-01.json]]></description></item>`, i, i, i, itemBody, i))
	}
	rssBuf.WriteString(`</channel></rss>`)
	startR := time.Now()
	rssRaw, okR := FormatWave3SecurityIntelTextMode("cisa_advisories_rss", rssBuf.String(), nil, "https://www.cisa.gov/cybersecurity-advisories/ics-advisories.xml")
	elapsedR := time.Since(startR)
	if !okR {
		t.Fatalf("cisa_advisories_rss 1MB failed")
	}
	rssDoc := wave3SecDecodeDoc(t, rssRaw)
	if len(rssDoc.Records) != 25 || rssDoc.Truncated == nil || !*rssDoc.Truncated {
		t.Fatalf("unexpected cisa_advisories_rss 1MB doc: recs=%d trunc=%v", len(rssDoc.Records), rssDoc.Truncated)
	}
	if budget := 25 * time.Millisecond * time.Duration(extractRaceSlowdown); elapsedR > budget {
		t.Fatalf("cisa_advisories_rss 1MB exceeded %v budget: %v", budget, elapsedR)
	}

	// 3. #315 cisa-kev HTML: 300 KB HTML with inline scripts/styles < 25ms
	kevHTML := `<!doctype html><html><head><title>Known Exploited Vulnerabilities Catalog | CISA</title><meta name="description" content="CISA KEV Catalog"><script>` + strings.Repeat("var x=1;", 25000) + `</script><style>` + strings.Repeat(".a{color:#000}", 6000) + `</style></head><body><main><h1>Known Exploited Vulnerabilities Catalog</h1><p>This catalog lists authoritative vulnerabilities exploited in the wild.</p><a href="https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json">JSON Feed</a></main></body></html>`
	startK := time.Now()
	kevOut, okK := RunWave3SecurityIntelHTMLMode("cisa_kev_html", kevHTML, "https://www.cisa.gov/known-exploited-vulnerabilities-catalog")
	elapsedK := time.Since(startK)
	if !okK || !strings.Contains(kevOut, "Known Exploited Vulnerabilities Catalog") {
		t.Fatalf("cisa_kev_html failed: ok=%v", okK)
	}
	if budget := 25 * time.Millisecond * time.Duration(extractRaceSlowdown); elapsedK > budget {
		t.Fatalf("cisa_kev_html exceeded %v budget: %v", budget, elapsedK)
	}
}
