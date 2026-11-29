package extract

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func wave3ScholarlyDecodeDoc(t *testing.T, raw string) *DeclarativeFormattedDoc {
	t.Helper()
	var doc DeclarativeFormattedDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal DeclarativeFormattedDoc: %v\nraw=%s", err, raw)
	}
	return &doc
}

func wave3ScholarlyResolveManifest(t *testing.T, m *DeclarativeAdapterManifest, rawURL string) (*DeclarativeTwinMatch, bool) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", rawURL, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	return resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
}

func TestWave3ScholarlyManifestsRoutesAndCompliance(t *testing.T) {
	catLIDs := []string{
		"semantic-scholar",
		"unpaywall",
		"core-ac",
		"orcid",
		"ror",
		"dblp",
		"biorxiv-medrxiv",
		"nasa-ads",
		"nih-reporter",
		"nsf-awards",
		"doe-osti",
		"research-repo-pack",
		"datacite",
		"ssrn-nber",
	}

	byID := make(map[string]*DeclarativeAdapterManifest)
	claimedDomains := make(map[string]string)

	for _, id := range catLIDs {
		raw, err := os.ReadFile(filepath.Join("manifests", id+".yaml"))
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
		if m.Category != "research-health" {
			t.Fatalf("%s.yaml must use category research-health, got %q", id, m.Category)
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
	}

	// Verify strict disjointness from existing scholarly/baseline manifests
	for _, existingID := range []string{
		"arxiv", "doi-crossref", "openalex", "pubmed-pmc", "nasa-apis",
		"clinicaltrials", "dailymed", "medlineplus", "pubchem", "rxnorm-rxnav", "schema-course",
	} {
		raw, err := os.ReadFile(filepath.Join("manifests", existingID+".yaml"))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", existingID, err)
		}
		em, err := ParseDeclarativeYAMLManifest(raw)
		if err != nil {
			t.Fatalf("ParseDeclarativeYAMLManifest(%s.yaml): %v", existingID, err)
		}
		for _, d := range em.Domains {
			ld := strings.ToLower(strings.TrimSpace(d))
			if owner, overlap := claimedDomains[ld]; overlap {
				t.Fatalf("Cat L %s overlaps %s domain %q", owner, existingID, ld)
			}
		}
	}

	// #301 semantic-scholar
	s2 := byID["semantic-scholar"]
	if tm, ok := wave3ScholarlyResolveManifest(t, s2, "https://www.semanticscholar.org/paper/Attention-is-All-you-Need-Vaswani-Shazeer/204e3073870fae3d05bcbc2f6a8e263d9b72e776"); !ok ||
		tm.route.Extract.JSONMode != "semantic_scholar_json" ||
		!strings.HasPrefix(tm.FetchURL, "https://api.semanticscholar.org/graph/v1/paper/204e3073870fae3d05bcbc2f6a8e263d9b72e776") {
		t.Fatalf("semantic-scholar paper twin failed: ok=%v tm=%+v", ok, tm)
	}

	// #302 unpaywall: ALWAYS enforce email=bot@edgefetch.dev (never caller email!)
	upw := byID["unpaywall"]
	for _, u := range []string{
		"https://api.unpaywall.org/v2/10.1038/s41586-021-03819-2",
		"https://api.unpaywall.org/v2/10.1038/s41586-021-03819-2?email=personal.user@gmail.com",
	} {
		tm, ok := wave3ScholarlyResolveManifest(t, upw, u)
		if !ok || tm.route.Extract.JSONMode != "unpaywall_json" {
			t.Fatalf("unpaywall resolve failed for %s: ok=%v tm=%+v", u, ok, tm)
		}
		if !strings.Contains(tm.FetchURL, "email=bot%40edgefetch.dev") || strings.Contains(tm.FetchURL, "gmail.com") {
			t.Fatalf("unpaywall must enforce bot@edgefetch.dev only, got FetchURL=%q", tm.FetchURL)
		}
	}

	// #303 core-ac: auth_mode=key
	core := byID["core-ac"]
	if tm, ok := wave3ScholarlyResolveManifest(t, core, "https://core.ac.uk/works/11689643"); !ok ||
		tm.route.Twin.AuthMode != "key" ||
		tm.FetchURL != "https://api.core.ac.uk/v3/works/11689643" {
		t.Fatalf("core-ac work twin failed: ok=%v tm=%+v", ok, tm)
	}

	// #304 orcid
	orc := byID["orcid"]
	if tm, ok := wave3ScholarlyResolveManifest(t, orc, "https://orcid.org/0000-0002-1825-0097"); !ok ||
		tm.FetchURL != "https://pub.orcid.org/v3.0/0000-0002-1825-0097/record" {
		t.Fatalf("orcid twin failed: ok=%v tm=%+v", ok, tm)
	}

	// #305 ror
	ror := byID["ror"]
	if tm, ok := wave3ScholarlyResolveManifest(t, ror, "https://ror.org/03yrm5c26"); !ok ||
		tm.FetchURL != "https://api.ror.org/v2/organizations/03yrm5c26" {
		t.Fatalf("ror twin failed: ok=%v tm=%+v", ok, tm)
	}

	// #306 dblp: /search/publ/api -> JSON, /rec/*.xml -> XML, /rec/*.html -> falls through to htmlRoutes (robots.txt Disallow: /rec/xml)
	dblp := byID["dblp"]
	if tm, ok := wave3ScholarlyResolveManifest(t, dblp, "https://dblp.org/search/publ/api?q=attention&format=json"); !ok || tm.route.Extract.JSONMode != "dblp_json" {
		t.Fatalf("dblp search API failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3ScholarlyResolveManifest(t, dblp, "https://dblp.org/rec/conf/nips/VaswaniSPUJGKP17.xml"); !ok || tm.route.Extract.TextMode != "dblp_xml" {
		t.Fatalf("dblp xml route failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3ScholarlyResolveManifest(t, dblp, "https://dblp.org/rec/conf/nips/VaswaniSPUJGKP17.html"); ok || tm != nil {
		t.Fatalf("dblp .html must NOT upgrade to /rec/*.xml (robots.txt disallowed): %+v", tm)
	}

	// #307 biorxiv-medrxiv: Rule 7 — www.medrxiv.org MUST NOT twin-fetch api.biorxiv.org
	bio := byID["biorxiv-medrxiv"]
	if tm, ok := wave3ScholarlyResolveManifest(t, bio, "https://api.biorxiv.org/details/medrxiv/10.1101/2020.05.28.20116129/na/json"); !ok || tm.route.Extract.JSONMode != "biorxiv_medrxiv_json" {
		t.Fatalf("biorxiv-medrxiv direct API failed: ok=%v tm=%+v", ok, tm)
	}
	if tm, ok := wave3ScholarlyResolveManifest(t, bio, "https://www.medrxiv.org/content/10.1101/2020.05.28.20116129v1"); ok || tm != nil {
		t.Fatalf("Rule 7 violation: www.medrxiv.org must route via htmlRoutes, not twin-fetch api.biorxiv.org: %+v", tm)
	}

	// #308 nasa-ads: auth_mode=key
	ads := byID["nasa-ads"]
	if tm, ok := wave3ScholarlyResolveManifest(t, ads, "https://ui.adsabs.harvard.edu/abs/2017arXiv170603762V/abstract"); !ok ||
		tm.route.Twin.AuthMode != "key" ||
		!strings.HasPrefix(tm.FetchURL, "https://api.adsabs.harvard.edu/v1/search/query") {
		t.Fatalf("nasa-ads twin failed: ok=%v tm=%+v", ok, tm)
	}

	// #309 nih-reporter: POST twin
	nih := byID["nih-reporter"]
	if tm, ok := wave3ScholarlyResolveManifest(t, nih, "https://reporter.nih.gov/project-details/10476325"); !ok ||
		tm.Method != "POST" ||
		tm.ContentType != "application/json" ||
		!strings.Contains(tm.RequestBody, "10476325") {
		t.Fatalf("nih-reporter POST twin failed: ok=%v tm=%+v", ok, tm)
	}

	// #310 nsf-awards
	nsf := byID["nsf-awards"]
	if tm, ok := wave3ScholarlyResolveManifest(t, nsf, "https://www.nsf.gov/awardsearch/show-award?AWD_ID=2535346"); !ok ||
		tm.FetchURL != "https://api.nsf.gov/services/v1/awards/2535346.json" {
		t.Fatalf("nsf-awards twin failed: ok=%v tm=%+v", ok, tm)
	}

	// #311 doe-osti
	osti := byID["doe-osti"]
	if tm, ok := wave3ScholarlyResolveManifest(t, osti, "https://www.osti.gov/biblio/1800000"); !ok ||
		tm.FetchURL != "https://www.osti.gov/api/v1/records/1800000" {
		t.Fatalf("doe-osti twin failed: ok=%v tm=%+v", ok, tm)
	}

	// #312 research-repo-pack: Zenodo /records & OSF HTML must NOT upgrade to API; Figshare upgrades to api.figshare.com
	repo := byID["research-repo-pack"]
	if tm, ok := wave3ScholarlyResolveManifest(t, repo, "https://zenodo.org/records/24485086"); ok || tm != nil {
		t.Fatalf("zenodo.org/records must NOT upgrade to /api/records (robots.txt Disallow: /api): %+v", tm)
	}
	if tm, ok := wave3ScholarlyResolveManifest(t, repo, "https://osf.io/k7thf/"); ok || tm != nil {
		t.Fatalf("osf.io must NOT upgrade to api.osf.io (robots.txt Disallow: /): %+v", tm)
	}
	if tm, ok := wave3ScholarlyResolveManifest(t, repo, "https://figshare.com/articles/dataset/Global_Climate/35148283"); !ok ||
		tm.FetchURL != "https://api.figshare.com/v2/articles/35148283" {
		t.Fatalf("figshare article twin failed: ok=%v tm=%+v", ok, tm)
	}

	// #313 datacite
	dc := byID["datacite"]
	if _, claimedDOI := claimedDomains["doi.org"]; claimedDOI {
		t.Fatalf("datacite must NOT claim doi.org")
	}
	if tm, ok := wave3ScholarlyResolveManifest(t, dc, "https://commons.datacite.org/doi.org/10.5281/zenodo.24485086"); !ok ||
		tm.FetchURL != "https://api.datacite.org/dois/10.5281/zenodo.24485086" {
		t.Fatalf("datacite commons twin failed: ok=%v tm=%+v", ok, tm)
	}
}

func TestWave3ScholarlyJSONAndXMLFormatters(t *testing.T) {
	// #301 semantic_scholar_json
	s2Raw, ok := FormatWave3ScholarlyJSONMode("semantic_scholar_json", []byte(`{"paperId":"204e3073870fae3d05bcbc2f6a8e263d9b72e776","title":"Attention Is All You Need","year":2017,"venue":"NeurIPS","citationCount":95000,"externalIds":{"DOI":"10.48550/arXiv.1706.03762"},"openAccessPdf":{"url":"https://arxiv.org/pdf/1706.03762.pdf"},"authors":[{"name":"Ashish Vaswani"}],"abstract":"Transformer sequence transduction."}`), nil, "https://api.semanticscholar.org/graph/v1/paper/204e3073870fae3d05bcbc2f6a8e263d9b72e776")
	if !ok {
		t.Fatalf("semantic_scholar_json failed")
	}
	s2Doc := wave3ScholarlyDecodeDoc(t, s2Raw)
	if !strings.Contains(s2Doc.Markdown, "Ashish Vaswani") || !strings.Contains(s2Doc.Markdown, "10.48550/arXiv.1706.03762") {
		t.Fatalf("unexpected semantic_scholar_json output: %+v", s2Doc)
	}
	if _, neg := FormatWave3ScholarlyJSONMode("semantic_scholar_json", []byte(`{"error":"Paper not found"}`), nil, "https://api.semanticscholar.org/graph/v1/paper/bad"); neg {
		t.Fatalf("semantic_scholar_json must reject error")
	}

	// #302 unpaywall_json
	upwRaw, ok := FormatWave3ScholarlyJSONMode("unpaywall_json", []byte(`{"doi":"10.1038/s41586-021-03819-2","title":"AlphaFold","is_oa":true,"oa_status":"hybrid","journal_name":"Nature","published_date":"2021-07-15","best_oa_location":{"url_for_pdf":"https://www.nature.com/articles/s41586-021-03819-2.pdf","license":"cc-by"},"z_authors":[{"given":"John","family":"Jumper"}]}`), nil, "https://api.unpaywall.org/v2/10.1038/s41586-021-03819-2?email=bot@edgefetch.dev")
	if !ok {
		t.Fatalf("unpaywall_json failed")
	}
	upwDoc := wave3ScholarlyDecodeDoc(t, upwRaw)
	if !strings.Contains(upwDoc.Markdown, "hybrid") || !strings.Contains(upwDoc.Markdown, "John Jumper") {
		t.Fatalf("unexpected unpaywall_json output: %+v", upwDoc)
	}
	if _, neg := FormatWave3ScholarlyJSONMode("unpaywall_json", []byte(`{"error":true,"HTTP_status_code":404}`), nil, "https://api.unpaywall.org/v2/10.9999/bad?email=bot@edgefetch.dev"); neg {
		t.Fatalf("unpaywall_json must reject 404")
	}

	// #303 core_ac_json
	if _, ok := FormatWave3ScholarlyJSONMode("core_ac_json", []byte(`{"id":11689643,"title":"Solar Grid Study","doi":"10.1016/j.solener.2020.01.001","yearPublished":2020,"authors":[{"name":"Elena Vance"}]}`), nil, "https://api.core.ac.uk/v3/works/11689643"); !ok {
		t.Fatalf("core_ac_json failed")
	}
	if _, neg := FormatWave3ScholarlyJSONMode("core_ac_json", []byte(`{"results":[]}`), nil, "https://api.core.ac.uk/v3/search/works?q=none"); neg {
		t.Fatalf("core_ac_json must reject empty results")
	}

	// #304 orcid_json
	if _, ok := FormatWave3ScholarlyJSONMode("orcid_json", []byte(`{"orcid-identifier":{"path":"0000-0002-1825-0097"},"person":{"name":{"credit-name":{"value":"Josiah Carberry"}}}}`), nil, "https://pub.orcid.org/v3.0/0000-0002-1825-0097/record"); !ok {
		t.Fatalf("orcid_json failed")
	}
	if _, neg := FormatWave3ScholarlyJSONMode("orcid_json", []byte(`{"error-code":9016,"developer-message":"not found"}`), nil, "https://pub.orcid.org/v3.0/bad/record"); neg {
		t.Fatalf("orcid_json must reject error-code")
	}

	// #305 ror_json
	if _, ok := FormatWave3ScholarlyJSONMode("ror_json", []byte(`{"id":"https://ror.org/03yrm5c26","status":"active","names":[{"types":["ror_display"],"value":"California Digital Library"}],"domains":["cdlib.org"]}`), nil, "https://api.ror.org/v2/organizations/03yrm5c26"); !ok {
		t.Fatalf("ror_json failed")
	}
	if _, neg := FormatWave3ScholarlyJSONMode("ror_json", []byte(`{"errors":["not found"]}`), nil, "https://api.ror.org/v2/organizations/000000000"); neg {
		t.Fatalf("ror_json must reject errors")
	}

	// #306 dblp_json & dblp_xml
	if _, ok := FormatWave3ScholarlyJSONMode("dblp_json", []byte(`{"result":{"hits":{"@total":"1","hit":[{"info":{"title":"Attention Is All You Need","authors":{"author":[{"text":"Ashish Vaswani"}]},"venue":"NIPS","year":"2017"}}]}}}`), nil, "https://dblp.org/search/publ/api?q=attention&format=json"); !ok {
		t.Fatalf("dblp_json failed")
	}
	if _, ok := FormatWave3ScholarlyTextMode("dblp_xml", `<?xml version="1.0"?><dblp><inproceedings key="conf/nips/VaswaniSPUJGKP17"><author>Ashish Vaswani</author><title>Attention Is All You Need.</title><booktitle>NIPS</booktitle><year>2017</year></inproceedings></dblp>`, nil, "https://dblp.org/rec/conf/nips/VaswaniSPUJGKP17.xml"); !ok {
		t.Fatalf("dblp_xml failed")
	}
	if _, neg := FormatWave3ScholarlyTextMode("dblp_xml", `<html><head><title>Making sure you're not a bot!</title><script id="anubis_version">"v1.27.0"</script></head></html>`, nil, "https://dblp.org/rec/conf/nips/VaswaniSPUJGKP17.xml"); neg {
		t.Fatalf("dblp_xml must reject Anubis PoW HTML")
	}

	// #307 biorxiv_medrxiv_json
	if _, ok := FormatWave3ScholarlyJSONMode("biorxiv_medrxiv_json", []byte(`{"collection":[{"doi":"10.1101/2020.09.02.278911","title":"Viral Genomics","authors":"Smith, A.","date":"2020-09-03","version":"1","server":"bioRxiv"}]}`), nil, "https://api.biorxiv.org/details/biorxiv/10.1101/2020.09.02.278911/na/json"); !ok {
		t.Fatalf("biorxiv_medrxiv_json failed")
	}
	if _, neg := FormatWave3ScholarlyJSONMode("biorxiv_medrxiv_json", []byte(`{"messages":[{"status":"DOI not recognizable"}],"collection":[]}`), nil, "https://api.biorxiv.org/details/biorxiv/bad/na/json"); neg {
		t.Fatalf("biorxiv_medrxiv_json must reject empty collection")
	}

	// #308 nasa_ads_json
	if _, ok := FormatWave3ScholarlyJSONMode("nasa_ads_json", []byte(`{"response":{"numFound":1,"docs":[{"bibcode":"2017arXiv170603762V","title":["Attention Is All You Need"],"author":["Vaswani, Ashish"],"year":"2017","citation_count":95000}]}}`), nil, "https://api.adsabs.harvard.edu/v1/search/query"); !ok {
		t.Fatalf("nasa_ads_json failed")
	}
	if _, neg := FormatWave3ScholarlyJSONMode("nasa_ads_json", []byte(`{"message":"Missing \"Authorization\" in headers."}`), nil, "https://api.adsabs.harvard.edu/v1/search/query"); neg {
		t.Fatalf("nasa_ads_json must reject 401 unauthorized")
	}

	// #309 nih_reporter_json
	if _, ok := FormatWave3ScholarlyJSONMode("nih_reporter_json", []byte(`{"meta":{"total":1},"results":[{"appl_id":10476325,"project_num":"5R01CA242003-04","project_title":"Cancer Biomarkers","award_amount":485000,"organization":{"org_name":"STANFORD UNIVERSITY"}}]}`), nil, "https://api.reporter.nih.gov/v2/projects/search"); !ok {
		t.Fatalf("nih_reporter_json failed")
	}
	if _, neg := FormatWave3ScholarlyJSONMode("nih_reporter_json", []byte(`{"meta":{"total":0},"results":[]}`), nil, "https://api.reporter.nih.gov/v2/projects/search"); neg {
		t.Fatalf("nih_reporter_json must reject empty results")
	}

	// #310 nsf_awards_json
	if _, ok := FormatWave3ScholarlyJSONMode("nsf_awards_json", []byte(`{"response":{"award":[{"id":"2535346","title":"EPSCoR Fellowship","awardeeName":"University of Nebraska-Lincoln","pdPIName":"Brigitte Tenhumberg","fundsObligatedAmt":"1749000","date":"08/25/2026"}]}}`), nil, "https://api.nsf.gov/services/v1/awards/2535346.json"); !ok {
		t.Fatalf("nsf_awards_json failed")
	}
	if _, neg := FormatWave3ScholarlyJSONMode("nsf_awards_json", []byte(`{"response":{"award":[]}}`), nil, "https://api.nsf.gov/services/v1/awards/2100001.json"); neg {
		t.Fatalf("nsf_awards_json must reject empty award array")
	}

	// #311 doe_osti_json (both array and single object!)
	if _, ok := FormatWave3ScholarlyJSONMode("doe_osti_json", []byte(`[{"osti_id":"1800000","title":"Wigner Solid Melting","doi":"10.1103/physrevlett.125.036601","publication_date":"2020-07-14T00:00:00Z"}]`), nil, "https://www.osti.gov/api/v1/records/1800000"); !ok {
		t.Fatalf("doe_osti_json root array failed")
	}
	if _, ok := FormatWave3ScholarlyJSONMode("doe_osti_json", []byte(`{"osti_id":"1800000","title":"Wigner Solid Melting","doi":"10.1103/physrevlett.125.036601"}`), nil, "https://www.osti.gov/api/v1/records/1800000"); !ok {
		t.Fatalf("doe_osti_json single object failed")
	}
	if _, neg := FormatWave3ScholarlyJSONMode("doe_osti_json", []byte(`[]`), nil, "https://www.osti.gov/api/v1/records/0"); neg {
		t.Fatalf("doe_osti_json must reject empty array")
	}

	// #312 research_repo_pack_json (Zenodo, Figshare, Dryad, OSF)
	if _, ok := FormatWave3ScholarlyJSONMode("research_repo_pack_json", []byte(`{"id":24485086,"doi":"10.5281/zenodo.24485086","metadata":{"title":"Zenodo Corpus","publication_date":"2025-01-10","creators":[{"name":"Doe, Jane"}]}}`), nil, "https://zenodo.org/api/records/24485086"); !ok {
		t.Fatalf("research_repo_pack_json zenodo failed")
	}
	if _, ok := FormatWave3ScholarlyJSONMode("research_repo_pack_json", []byte(`{"id":35148283,"title":"Figshare Dataset","doi":"10.6084/m9.figshare.35148283","authors":[{"full_name":"Alice"}]}`), nil, "https://api.figshare.com/v2/articles/35148283"); !ok {
		t.Fatalf("research_repo_pack_json figshare failed")
	}
	if _, ok := FormatWave3ScholarlyJSONMode("research_repo_pack_json", []byte(`{"id":99,"identifier":"doi:10.5061/dryad.7rh4625","title":"Dryad Ecological Data","publicationDate":"2024-03-01","storageSize":1024}`), nil, "https://datadryad.org/api/v2/datasets/doi%3A10.5061%2Fdryad.7rh4625"); !ok {
		t.Fatalf("research_repo_pack_json dryad failed")
	}
	if _, ok := FormatWave3ScholarlyJSONMode("research_repo_pack_json", []byte(`{"data":{"id":"k7thf","type":"nodes","attributes":{"title":"OSF Preprint Project","description":"Open Science Framework study"}}}`), nil, "https://api.osf.io/v2/nodes/k7thf/"); !ok {
		t.Fatalf("research_repo_pack_json osf failed")
	}

	// #313 datacite_json
	if _, ok := FormatWave3ScholarlyJSONMode("datacite_json", []byte(`{"data":{"id":"10.5281/zenodo.24485086","type":"dois","attributes":{"doi":"10.5281/zenodo.24485086","titles":[{"title":"Multilingual Benchmark"}],"publisher":"Zenodo","publicationYear":2025}}}`), nil, "https://api.datacite.org/dois/10.5281/zenodo.24485086"); !ok {
		t.Fatalf("datacite_json failed")
	}
	if _, neg := FormatWave3ScholarlyJSONMode("datacite_json", []byte(`{"errors":[{"status":"404","title":"Not found"}]}`), nil, "https://api.datacite.org/dois/10.9999/bad"); neg {
		t.Fatalf("datacite_json must reject errors")
	}
}

func TestWave3ScholarlyHTMLExtractorsAndNegativeGuards(t *testing.T) {
	// Positive HTML checks
	start := time.Now()
	nberHTML := `<!doctype html><html><head><title>Macroeconomic Effects | NBER</title><meta name="citation_title" content="Macroeconomic Effects"><meta name="citation_author" content="Alice Economist"><meta name="citation_publication_date" content="2022/04/25"><meta name="citation_doi" content="10.3386/w30000"><meta name="citation_technical_report_number" content="w30000"></head><body><main><h1>Macroeconomic Effects</h1><div class="page-header__intro"><p>We analyze supply chain bottlenecks and inflation dynamics across sectors.</p></div></main></body></html>`
	rawOut, ok := RunWave3ScholarlyHTMLMode("ssrn_nber_html", nberHTML, "https://www.nber.org/papers/w30000")
	if !ok || !strings.Contains(rawOut, "10.3386/w30000") || !strings.Contains(rawOut, "Alice Economist") {
		t.Fatalf("ssrn_nber_html positive NBER failed: ok=%v out=%s", ok, rawOut)
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond*time.Duration(extractRaceSlowdown) {
		t.Fatalf("ssrn_nber_html exceeded latency target: %v", elapsed)
	}

	zenodoHTML := `<!doctype html><html><head><title>Open Corpus | Zenodo</title><meta name="citation_title" content="Open Corpus"><meta name="citation_author" content="Jane Doe"><meta name="citation_doi" content="10.5281/zenodo.24485086"><meta name="citation_publication_date" content="2025-01-10"></head><body><main><h1>Open Corpus</h1><div id="description"><p>Curated open dataset for benchmark evaluation.</p></div></main></body></html>`
	if out, zOK := RunWave3ScholarlyHTMLMode("research_repo_pack_html", zenodoHTML, "https://zenodo.org/records/24485086"); !zOK || !strings.Contains(out, "Zenodo") {
		t.Fatalf("research_repo_pack_html Zenodo failed: ok=%v out=%s", zOK, out)
	}

	bioHTML := `<!doctype html><html><head><meta name="citation_title" content="Viral Genomics"><meta name="citation_author" content="Smith, A."><meta name="citation_doi" content="10.1101/2020.09.02.278911"></head><body><main><h1>Viral Genomics</h1><div class="pane-biorxiv-abstract"><p>Genomic surveillance reveals transmission clusters across regions.</p></div></main></body></html>`
	if out, bOK := RunWave3ScholarlyHTMLMode("biorxiv_medrxiv_html", bioHTML, "https://www.biorxiv.org/content/10.1101/2020.09.02.278911v1"); !bOK || !strings.Contains(out, "10.1101/2020.09.02.278911") {
		t.Fatalf("biorxiv_medrxiv_html failed: ok=%v out=%s", bOK, out)
	}

	// Negative CSR / WAF / PoW / CF / Overload shell rejections
	negCases := []struct {
		mode string
		url  string
		html string
	}{
		{"orcid_html", "https://orcid.org/0000-0002-1825-0097", `<!doctype html><html><head><title>ORCID</title><meta name="robots" content="[ROBOTS_PARAMETERS]"></head><body><app-root></app-root></body></html>`},
		{"dblp_html", "https://dblp.org/rec/conf/nips/VaswaniSPUJGKP17.html", `<!doctype html><html><head><title>Making sure you're not a bot!</title><script id="anubis_version">"v1.27.0"</script><script id="anubis_challenge">{}</script></head><body><h1>Making sure you're not a bot!</h1></body></html>`},
		{"core_ac_html", "https://core.ac.uk/works/11689643", `<!doctype html><html><head><title>Just a moment...</title></head><body><div id="challenge-platform">cf-turnstile</div></body></html>`},
		{"ror_html", "https://ror.org/03yrm5c26", `<!doctype html><html><head><title>Vercel Security Checkpoint</title></head><body><p>We're verifying your browser</p></body></html>`},
		{"biorxiv_medrxiv_html", "https://www.medrxiv.org/content/10.1101/2020.05.28.20116129v1", `<!doctype html><html><head><title>Attention Required! | Cloudflare</title></head><body><h1>Sorry, you have been blocked</h1></body></html>`},
		{"nih_reporter_html", "https://reporter.nih.gov/project-details/10476325", `<!doctype html><html><head><title>RePORT &rsaquo; RePORTER</title></head><body><div id="root"></div></body></html>`},
		{"nsf_awards_html", "https://www.nsf.gov/awardsearch/show-award?AWD_ID=2535346", `<!doctype html><html><head><title>Award Details - NSF Award Search</title></head><body><app-root></app-root></body></html>`},
		{"datacite_html", "https://commons.datacite.org/doi.org/10.5281/zenodo.24485086", `<html><body><h2>This website is under heavy load (queue full)</h2></body></html>`},
		{"ssrn_nber_html", "https://papers.ssrn.com/sol3/papers.cfm?abstract_id=4131630", `<!doctype html><html><head><title>Just a moment...</title></head><body><div id="challenge-platform"></div></body></html>`},
		{"semantic_scholar_html", "https://www.semanticscholar.org/paper/foo/204e3073870fae3d05bcbc2f6a8e263d9b72e776", `<!doctype html><html><head><title>Semantic Scholar</title></head><body><div id="app"></div><script src="https://awswaf.com/challenge.js"></script></body></html>`},
	}

	for _, nc := range negCases {
		if out, negOK := RunWave3ScholarlyHTMLMode(nc.mode, nc.html, nc.url); negOK {
			t.Fatalf("%s must reject negative shell for %s, got: %s", nc.mode, nc.url, out)
		}
	}
}

func TestWave3ScholarlyFixturesGoldenAndNegative(t *testing.T) {
	catLIDs := []string{
		"semantic-scholar",
		"unpaywall",
		"core-ac",
		"orcid",
		"ror",
		"dblp",
		"biorxiv-medrxiv",
		"nasa-ads",
		"nih-reporter",
		"nsf-awards",
		"doe-osti",
		"research-repo-pack",
		"datacite",
		"ssrn-nber",
	}

	type fixtureNeg struct {
		Name     string `json:"name"`
		Status   int    `json:"status"`
		InputURL string `json:"inputUrl"`
		FinalURL string `json:"finalUrl"`
		Payload  string `json:"payload"`
	}
	type fixture struct {
		AdapterID              string       `json:"adapterId"`
		Mode                   string       `json:"mode"`
		InputURL               string       `json:"inputUrl"`
		ExpectedFetchURL       string       `json:"expectedFetchUrl"`
		MockPayload            string       `json:"mockPayload"`
		ExpectTitleIncludes    string       `json:"expectTitleIncludes"`
		ExpectMarkdownIncludes []string     `json:"expectMarkdownIncludes"`
		NegativeCases          []fixtureNeg `json:"negativeCases"`
	}

	for _, id := range catLIDs {
		rawManifest, err := os.ReadFile(filepath.Join("manifests", id+".yaml"))
		if err != nil {
			t.Fatalf("read %s.yaml: %v", id, err)
		}
		m, err := ParseDeclarativeYAMLManifest(rawManifest)
		if err != nil {
			t.Fatalf("parse %s.yaml: %v", id, err)
		}

		rawFx, err := os.ReadFile(filepath.Join("..", "..", "hub", "test", "fixtures", "adapters", id+".json"))
		if err != nil {
			t.Fatalf("read fixture %s.json: %v", id, err)
		}
		var fx fixture
		if err := json.Unmarshal(rawFx, &fx); err != nil {
			t.Fatalf("unmarshal fixture %s.json: %v", id, err)
		}
		if fx.AdapterID != id || len(fx.NegativeCases) < 4 {
			t.Fatalf("fixture %s.json invalid header/negative count: %+v", id, len(fx.NegativeCases))
		}

		if fx.Mode == "twin" {
			tm, ok := wave3ScholarlyResolveManifest(t, m, fx.InputURL)
			if !ok {
				t.Fatalf("%s: expected twin resolution for %s", id, fx.InputURL)
			}
			if fx.ExpectedFetchURL != "" && tm.FetchURL != fx.ExpectedFetchURL {
				t.Fatalf("%s: FetchURL=%q want=%q", id, tm.FetchURL, fx.ExpectedFetchURL)
			}
			var rawDoc string
			var fmtOK bool
			if tm.route.Extract.JSONMode != "" {
				rawDoc, fmtOK = FormatWave3ScholarlyJSONMode(tm.route.Extract.JSONMode, []byte(fx.MockPayload), tm.params, fx.InputURL)
			} else if tm.route.Extract.TextMode != "" {
				rawDoc, fmtOK = FormatWave3ScholarlyTextMode(tm.route.Extract.TextMode, fx.MockPayload, tm.params, fx.InputURL)
			}
			if !fmtOK {
				t.Fatalf("%s: golden formatter failed", id)
			}
			doc := wave3ScholarlyDecodeDoc(t, rawDoc)
			if fx.ExpectTitleIncludes != "" && !strings.Contains(doc.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s: title %q missing %q", id, doc.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(doc.Markdown, needle) {
					t.Fatalf("%s: markdown missing %q", id, needle)
				}
			}
		} else {
			if len(m.HTMLRoutes) == 0 {
				t.Fatalf("%s: expected htmlRoutes for mode=html", id)
			}
			rawOut, ok := RunWave3ScholarlyHTMLMode(m.HTMLRoutes[0].Mode, fx.MockPayload, fx.InputURL)
			if !ok {
				t.Fatalf("%s: golden HTML extractor failed", id)
			}
			var res DeclarativePostFetchResult
			if err := json.Unmarshal([]byte(rawOut), &res); err != nil {
				t.Fatalf("%s: unmarshal HTML result: %v", id, err)
			}
			if fx.ExpectTitleIncludes != "" && !strings.Contains(res.Title, fx.ExpectTitleIncludes) {
				t.Fatalf("%s: title %q missing %q", id, res.Title, fx.ExpectTitleIncludes)
			}
			for _, needle := range fx.ExpectMarkdownIncludes {
				if !strings.Contains(res.Markdown, needle) {
					t.Fatalf("%s: markdown missing %q", id, needle)
				}
			}
		}

		for _, nc := range fx.NegativeCases {
			ncURL := nc.InputURL
			if ncURL == "" {
				ncURL = fx.InputURL
			}
			if nc.FinalURL != "" {
				if len(m.HTMLRoutes) > 0 {
					if _, negOK := RunWave3ScholarlyHTMLMode(m.HTMLRoutes[0].Mode, nc.Payload, nc.FinalURL); negOK {
						t.Fatalf("%s:%s redirect HTML unexpectedly succeeded", id, nc.Name)
					}
				}
				continue
			}
			trim := strings.TrimSpace(nc.Payload)
			if strings.HasPrefix(trim, "{") || strings.HasPrefix(trim, "[") {
				if tm, ok := wave3ScholarlyResolveManifest(t, m, ncURL); ok && tm.route.Extract.JSONMode != "" {
					if _, negOK := FormatWave3ScholarlyJSONMode(tm.route.Extract.JSONMode, []byte(nc.Payload), tm.params, ncURL); negOK {
						t.Fatalf("%s:%s negative JSON unexpectedly succeeded", id, nc.Name)
					}
				}
			} else if len(m.HTMLRoutes) > 0 {
				if _, negOK := RunWave3ScholarlyHTMLMode(m.HTMLRoutes[0].Mode, nc.Payload, ncURL); negOK {
					t.Fatalf("%s:%s negative HTML unexpectedly succeeded", id, nc.Name)
				}
			}
		}
	}
}

func TestWave3ScholarlyUTF8SafeDescriptionTruncation(t *testing.T) {
	// Place a 3-byte UTF-8 rune ("—") straddling byte offset 260 (bytes 259..261).
	abstract := strings.Repeat("a", 259) + "—" + strings.Repeat("b", 50)
	payload := `{"paperId":"p1","title":"UTF-8 Abstract Paper","abstract":"` + abstract + `","year":2026,"authors":[{"name":"Ada Lovelace"}]}`
	raw, ok := FormatWave3ScholarlyJSONMode("semantic_scholar_json", []byte(payload), nil, "https://api.semanticscholar.org/graph/v1/paper/p1")
	if !ok {
		t.Fatalf("expected semantic_scholar_json to format UTF-8 abstract")
	}
	doc := wave3ScholarlyDecodeDoc(t, raw)
	if !utf8.ValidString(doc.Description) || strings.ContainsRune(doc.Description, '\uFFFD') {
		t.Fatalf("description contains invalid UTF-8 or replacement rune: %q", doc.Description)
	}
	if !strings.HasSuffix(doc.Description, "...") {
		t.Fatalf("expected truncated description suffix '...', got %q", doc.Description)
	}
}

func TestWave3ScholarlyDryadJSONLDRepoPack(t *testing.T) {
	// #312 research-repo-pack Dryad page with @id DOI, []any description, and creator (no citation_* meta tags)
	dryadHTML := `<!doctype html><html><head><title>Cenozoic marine diversification</title><meta property="og:title" content="Cenozoic marine diversification"><script type="application/ld+json">{"@context":"https://schema.org","@type":"Dataset","@id":"https://doi.org/10.5061/dryad.7rh4625","url":"https://datadryad.org/dataset/doi:10.5061/dryad.7rh4625","name":"Cenozoic marine diversification","description":["Over the Cenozoic, marine biodiversity shifted dramatically.","Includes fossil occurrence tables."],"creator":[{"@type":"Person","name":"Jane Paleontologist"},{"@type":"Person","givenName":"Alan","familyName":"Grant"}]}</script></head><body><h1>Cenozoic marine diversification</h1></body></html>`
	declRes, okDecl := ApplyDeclarativeHTMLExtractor(dryadHTML, "https://datadryad.org/dataset/doi:10.5061/dryad.7rh4625", "", nil)
	if !okDecl || declRes == nil || declRes.ExtractorID != "research-repo-pack" {
		t.Fatalf("expected research-repo-pack on Dryad without schema-dataset preemption, got ok=%v res=%+v", okDecl, declRes)
	}
	if !strings.Contains(declRes.Markdown, "10.5061/dryad.7rh4625") ||
		!strings.Contains(declRes.Markdown, "Jane Paleontologist") ||
		!strings.Contains(declRes.Markdown, "Alan Grant") ||
		!strings.Contains(declRes.Markdown, "Over the Cenozoic") {
		t.Fatalf("Dryad extracted markdown missing expected DOI/authors/description:\n%s", declRes.Markdown)
	}

	// #312 research-repo-pack Dryad page with passive AWS WAF jsapi.js script + real body markers MUST still extract cleanly
	dryadWithPassiveWAF := `<!doctype html><html><head><title>Distinct predatory behaviors in sabertooth cats</title><script type="text/javascript" src="https://16077a4ae659.us-west-2.captcha-sdk.awswaf.com/16077a4ae659/jsapi.js" defer></script><script type="application/ld+json">{"@context":"https://schema.org","@type":"Dataset","@id":"https://doi.org/10.5061/dryad.7rh4625","url":"https://datadryad.org/dataset/doi:10.5061/dryad.7rh4625","name":"Distinct predatory behaviors in scimitar- and dirk-toothed sabertooth cats","description":["Morphological dataset and supplementary tables."],"creator":[{"@type":"Person","name":"Jane Paleontologist"}]}</script></head><body><h1>Distinct predatory behaviors in scimitar- and dirk-toothed sabertooth cats</h1></body></html>`
	wafRes, okWaf := ApplyDeclarativeHTMLExtractor(dryadWithPassiveWAF, "https://datadryad.org/dataset/doi:10.5061/dryad.7rh4625", "", nil)
	if !okWaf || wafRes == nil || wafRes.ExtractorID != "research-repo-pack" {
		t.Fatalf("expected research-repo-pack on Dryad with passive awswaf jsapi.js + body markers, got ok=%v res=%+v", okWaf, wafRes)
	}
	// Thin <16KB AWS WAF challenge shell without real body markers MUST still be rejected
	thinWAF := `<!doctype html><html><head><title>Verification</title><script src="https://16077a4ae659.us-west-2.captcha-sdk.awswaf.com/16077a4ae659/jsapi.js"></script></head><body><div id="challenge"></div></body></html>`
	if negRes := Wave3ScholarlyRunHTML("research_repo_pack_html", thinWAF, "https://datadryad.org/dataset/doi:10.5061/dryad.7rh4625", "research-repo-pack"); negRes != nil {
		t.Fatalf("expected thin awswaf shell without body markers to be rejected, got %+v", negRes)
	}
}
