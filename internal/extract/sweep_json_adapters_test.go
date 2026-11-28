package extract

import (
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

// Regression tests for adapter bugs found by the v2.8.29 production adapter sweep. Each test drives the same two
// steps the crawler runs on a twin: the fetch-time classify.Classify gate on the resolved twin Kind, then Format.

// mediumFormatJSONBody is a trimmed capture of https://medium.com/p/62edea66ffa4?format=json (HTTP 200,
// Content-Type: application/json; charset=utf-8). Medium always prefixes the body with its anti-XSSI guard.
const mediumFormatJSONBody = `])}while(1);</x>{"success":true,"payload":{"value":{"id":"62edea66ffa4","versionId":"6af06460bbd4",` +
	`"creatorId":"504c7870fdb6","homeCollectionId":"15f753907972","title":"Updating Our Rules — June 2023",` +
	`"detectedLanguage":"en","createdAt":1687975119111,"firstPublishedAt":1687975282039,"latestPublishedAt":1687975282039,` +
	`"content":{"subtitle":"This month, we are updating our Rules.","bodyModel":{"paragraphs":[` +
	`{"name":"d67f","type":3,"text":"Updating Our Rules — June 2023","markups":[]},` +
	`{"name":"c92b","type":1,"text":"This month, we are updating our Rules. As the world evolves, so do the ways in which people use Medium. To accommodate this, we regularly assess our rules, and adjust them accordingly.","markups":[]},` +
	`{"name":"8399","type":1,"text":"New changes to our rules include expanding and improving the language around how we define hateful conflict to include slurs, deadnaming, and intentional misgendering.","markups":[]}` +
	`]}}}}}`

func TestSweepMediumAntiXSSITwinPassesFetchClassification(t *testing.T) {
	hdr := map[string][]string{"Content-Type": {"application/json; charset=utf-8"}}
	for _, rawURL := range []string{
		"https://medium.com/p/62edea66ffa4?format=json",
		"https://medium.com/p/62edea66ffa4",
		"https://medium.com/@medium/updating-our-rules-june-2023-62edea66ffa4",
	} {
		m, ok := ResolveDeclarativeTwin(rawURL)
		if !ok || m.AdapterID != "medium" {
			t.Fatalf("%s: expected medium twin, got ok=%v match=%+v", rawURL, ok, m)
		}
		// The crawler rejects a kind=json twin whose body fails json.Valid ("not JSON (application/json; charset=utf-8)"),
		// which is what production returned. The guarded body must pass the fetch gate for the twin's declared kind.
		if out, prob := classify.Classify(m.Kind, 200, hdr, []byte(mediumFormatJSONBody)); out != classify.OutcomeOK {
			t.Fatalf("%s: twin kind %q rejected anti-XSSI Medium body: outcome=%s problem=%q", rawURL, m.Kind, out, prob)
		}
		doc, fOK := m.Format(mediumFormatJSONBody)
		if !fOK || doc == nil {
			t.Fatalf("%s: Format rejected anti-XSSI Medium body", rawURL)
		}
		if !strings.Contains(doc.Title, "Updating Our Rules") {
			t.Fatalf("%s: unexpected title %q", rawURL, doc.Title)
		}
		if !strings.Contains(doc.Markdown, "hateful conflict") || strings.Contains(doc.Markdown, "while(1)") {
			t.Fatalf("%s: unexpected markdown:\n%s", rawURL, doc.Markdown)
		}
	}

	// API error envelopes behind the same guard stay rejected.
	m, _ := ResolveDeclarativeTwin("https://medium.com/p/62edea66ffa4?format=json")
	if doc, ok := m.Format(`])}while(1);</x>{"success":false,"error":"Post not found"}`); ok {
		t.Fatalf("Medium error envelope must be rejected, got %+v", doc)
	}
}

// samhsaLocatorRowBody is a trimmed capture of the findtreatment.gov exportsAsJson/v2 response for
// sAddr=40.7506,-73.9972 (one row, services list shortened).
const samhsaLocatorRowBody = `{"page":1,"totalPages":21,"recordCount":42,"rows":[{"_irow":1,"name1":"Postgraduate Center for Mental Health",` +
	`"name2":"CCBHC","street1":"213 West 35th Street","city":"New York","street2":"","state":"NY","zip":"10001",` +
	`"phone":"212-576-4104","intake1":null,"hotline1":null,"website":"https://www.pgcmh.org","latitude":"40.7522262",` +
	`"longitude":"-73.9913934","miles":0.3,"typeFacility":"SA","services":[{"f1":"Type of Care","f2":"TC","f3":"Substance use treatment"}]}]}`

func TestSweepHRSASAMHSALocatorExampleURL(t *testing.T) {
	m := LookupBuiltInManifest("hrsa-samhsa-locator")
	if m == nil || len(m.ExampleURLs) == 0 {
		t.Fatal("hrsa-samhsa-locator manifest missing")
	}
	ex := m.ExampleURLs[0]
	if !strings.Contains(ex, "sAddr=40.7506%2C-73.9972") {
		t.Fatalf("example URL must use a lat,long sAddr (a bare ZIP geocodes unreliably upstream): %s", ex)
	}
	tw, ok := ResolveDeclarativeTwin(ex)
	if !ok || tw.AdapterID != "hrsa-samhsa-locator" || tw.FetchURL != ex {
		t.Fatalf("example URL must resolve to the locator twin unchanged, got ok=%v match=%+v", ok, tw)
	}
	if out, prob := classify.Classify(tw.Kind, 200, map[string][]string{"Content-Type": {"application/json"}}, []byte(samhsaLocatorRowBody)); out != classify.OutcomeOK {
		t.Fatalf("locator body rejected at fetch: %s %q", out, prob)
	}
	doc, fOK := tw.Format(samhsaLocatorRowBody)
	if !fOK || !strings.Contains(doc.Title, "42 facilities") || !strings.Contains(doc.Markdown, "Postgraduate Center for Mental Health") {
		t.Fatalf("locator row not formatted: ok=%v doc=%+v", fOK, doc)
	}
	// Pinned: an empty result set is not claimed (hub fixture negative case "empty-rows").
	if doc, ok := tw.Format(`{"page":1,"totalPages":0,"recordCount":0,"rows":[]}`); ok {
		t.Fatalf("empty locator result set must stay rejected, got %+v", doc)
	}
}

func TestSweepHUDFHFAAuthModeIsHonest(t *testing.T) {
	var summaryAuth string
	for _, s := range ListDeclarativeAdapters() {
		if s.ID == "hud-fhfa" {
			summaryAuth = s.AuthMode
		}
	}
	if summaryAuth != "key" {
		t.Fatalf("hud-fhfa summary auth_mode = %q, want key (huduser.gov /hudapi/ needs HUD_API_KEY)", summaryAuth)
	}
	cases := map[string]string{
		"https://www.huduser.gov/hudapi/public/fmr/listStates":                   "key",
		"https://www.fhfa.gov/hpi/download/quarterly_datasets/hpi_at_state.csv":  "pub",
		"https://www.fhfa.gov/hpi/download/quarterly_datasets/hpi_at_state.json": "pub",
	}
	for rawURL, want := range cases {
		tw, ok := ResolveDeclarativeTwin(rawURL)
		if !ok || tw.AdapterID != "hud-fhfa" || tw.AuthMode != want {
			t.Fatalf("%s: want hud-fhfa twin auth %q, got ok=%v match=%+v", rawURL, want, ok, tw)
		}
	}
}

// TestSweepKeyExampleURLsDeclareKeyAuth keeps adapter metadata honest across the registry: when an example URL
// resolves to a twin that needs an official API key, the manifest must not advertise itself as public.
func TestSweepKeyExampleURLsDeclareKeyAuth(t *testing.T) {
	for _, s := range ListDeclarativeAdapters() {
		if s.AuthMode == "key" {
			continue
		}
		for _, ex := range s.ExampleURLs {
			tw, ok := ResolveDeclarativeTwin(ex)
			if ok && tw.AdapterID == s.ID && tw.AuthMode == "key" {
				t.Errorf("adapter %q declares auth_mode %q but example %s resolves to a key twin", s.ID, s.AuthMode, ex)
			}
		}
	}
}

// nvdCVE20243094Body is a trimmed capture of https://services.nvd.nist.gov/rest/json/cves/2.0?cveId=CVE-2024-3094.
const nvdCVE20243094Body = `{"resultsPerPage":1,"startIndex":0,"totalResults":1,"format":"NVD_CVE","version":"2.0",` +
	`"vulnerabilities":[{"cve":{"id":"CVE-2024-3094","sourceIdentifier":"secalert@redhat.com","published":"2024-03-29T17:15:21.150",` +
	`"lastModified":"2026-11-23T14:17:21.190","vulnStatus":"Modified","cveTags":[],"descriptions":[{"lang":"en","value":` +
	`"Malicious code was discovered in the upstream tarballs of xz, starting with version 5.6.0."},{"lang":"es","value":` +
	`"Se descubrió código malicioso en los archivos tar ascendentes de xz."}],"metrics":{"cvssMetricV31":[{"source":` +
	`"nvd@nist.gov","type":"Primary","cvssData":{"version":"3.1","vectorString":"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:C/C:H/I:H/A:H",` +
	`"baseScore":10.0,"baseSeverity":"CRITICAL"}}]},"weaknesses":[{"source":"secalert@redhat.com","type":"Secondary",` +
	`"description":[{"lang":"en","value":"CWE-506"}]}],"references":[{"url":"https://access.redhat.com/security/cve/CVE-2024-3094",` +
	`"source":"secalert@redhat.com","tags":["Vendor Advisory"]},{"url":"https://tukaani.org/xz-backdoor/","source":` +
	`"af854a3a-2127-422b-91ae-364da2661108","tags":["Issue Tracking","Vendor Advisory"]}]}}]}`

func TestSweepNISTNVDDetailPageSelectsAPITwin(t *testing.T) {
	// nvd.nist.gov/vuln/detail/* is now an Angular SPA shell that redirects to the lowercase CVE path, so the
	// keyless NVD REST twin is the only structured source. Both spellings must route to it.
	for _, rawURL := range []string{
		"https://nvd.nist.gov/vuln/detail/CVE-2024-3094",
		"https://nvd.nist.gov/vuln/detail/cve-2024-3094",
	} {
		tw, ok := ResolveDeclarativeTwin(rawURL)
		if !ok || tw.AdapterID != "nist-nvd" {
			t.Fatalf("%s: expected nist-nvd twin, got ok=%v match=%+v", rawURL, ok, tw)
		}
		if tw.FetchURL != "https://services.nvd.nist.gov/rest/json/cves/2.0?cveId=CVE-2024-3094" || tw.Kind != classify.KindJSON {
			t.Fatalf("%s: unexpected twin %+v", rawURL, tw)
		}
		if tw.AuthMode == "key" || tw.RequiresPageKeyOptIn {
			t.Fatalf("%s: NVD REST v2 twin must stay keyless, got %+v", rawURL, tw)
		}
		doc, fOK := tw.Format(nvdCVE20243094Body)
		if !fOK || !strings.HasPrefix(doc.Title, "CVE-2024-3094 (CRITICAL 10") || !strings.Contains(doc.Markdown, "CWE-506") {
			t.Fatalf("%s: NVD body not formatted: ok=%v doc=%+v", rawURL, fOK, doc)
		}
	}
}
