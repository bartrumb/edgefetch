package classify

import (
	"strings"
	"testing"
)

func TestClassifyContentStateVisibleHTMLSoft404Guardrails(t *testing.T) {
	// Reviewer Probe 1: >16 KB <head> + 500-word body mentioning soft-404 phrases with Markdown: "" MUST stay "active".
	var headMeta strings.Builder
	for i := 0; i < 250; i++ {
		headMeta.WriteString(`<meta name="extra-tag" content="0123456789abcdef0123456789abcdef0123456789abcdef">`)
	}
	var bodyWords strings.Builder
	for i := 0; i < 50; i++ {
		bodyWords.WriteString("This troubleshooting guide explains how community threads and forum archives work in production systems. ")
	}
	probe1HTML := `<!doctype html><html><head><title>Forum Troubleshooting Guide</title>` +
		headMeta.String() +
		`</head><body><main><h1>Forum Troubleshooting Guide</h1><p>` +
		bodyWords.String() +
		`</p><p>If you ever see "the discussion you requested could not be found" or "vBulletin Message: No thread specified", check thread permissions.</p></main></body></html>`

	res1 := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://docs.example.com/forum-troubleshooting",
		Title:    "Forum Troubleshooting Guide",
		RawHTML:  probe1HTML,
		Markdown: "",
	})
	if res1.State != "active" {
		t.Fatalf("Reviewer Probe 1: got state=%q (%s), want active", res1.State, res1.Reason)
	}

	// Reviewer Probe 2: <pre><code>{"error":"status page not found"}</code></pre> with Markdown: "" MUST stay "active".
	probe2HTML := `<!doctype html><html><head><title>Status API Docs</title></head><body><h1>Handling Errors</h1><p>Example error response:</p><pre><code>{"error":"status page not found"}</code></pre></body></html>`
	res2 := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://docs.example.com/status-api",
		Title:    "Status API Docs",
		RawHTML:  probe2HTML,
		Markdown: "",
	})
	if res2.State != "active" {
		t.Fatalf("Reviewer Probe 2: got state=%q (%s), want active", res2.State, res2.Reason)
	}

	// JSON-LD rich schema vetoes words==0 visible-HTML fallback soft-404.
	richSchemaHTML := `<!doctype html><html><head><title>API Reference</title><script type="application/ld+json">{"@type":"TechArticle","headline":"API Reference"}</script></head><body><p>The discussion you requested could not be found in v1.</p></body></html>`
	resRich := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://docs.example.com/api-ref",
		Title:    "API Reference",
		RawHTML:  richSchemaHTML,
		Markdown: "",
	})
	if resRich.State != "active" {
		t.Fatalf("rich JSON-LD veto: got state=%q (%s), want active", resRich.State, resRich.Reason)
	}

	// Actual soft-404s MUST still return "soft_404".
	soft404Cases := []struct {
		name string
		raw  string
		md   string
	}{
		{
			name: "vBulletin soft-404 HTML",
			raw:  `<!doctype html><html><head><title>Forum</title></head><body><table><tr><td>vBulletin Message</td></tr><tr><td>Invalid Thread specified.</td></tr></table></body></html>`,
		},
		{
			name: "Higher Logic soft-404 HTML",
			raw:  `<!doctype html><html><head><title>Community</title></head><body><div>The discussion you requested could not be found. Error Code: 1234-abcd</div></body></html>`,
		},
		{
			name: "Status.io JSON soft-404 raw",
			raw:  `{"error":"status page not found"}`,
		},
		{
			name: "Status.io JSON soft-404 markdown",
			md:   `{"error":"status page not found"}`,
		},
	}
	for _, tc := range soft404Cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyContentStateFull(ContentStateInput{
				Status:   200,
				URL:      "https://example.com/missing",
				RawHTML:  tc.raw,
				Markdown: tc.md,
			})
			if got.State != "soft_404" {
				t.Fatalf("%s: got state=%q (%s), want soft_404", tc.name, got.State, got.Reason)
			}
		})
	}
}

func TestClassifyContentStateWave2CM3BRemediations(t *testing.T) {
	// 1. Empty JSON & XML shells MUST classify as empty_shell even when generic formatter produces words > 0 Markdown.
	emptyShellCases := []struct {
		name string
		url  string
		raw  string
		md   string
	}{
		{
			name: "HathiTrust empty JSON with words>0 markdown",
			url:  "https://catalog.hathitrust.org/api/volumes/brief/oclc/999999999.json",
			raw:  `{"records":{},"items":[]}`,
			md:   "```json\n{\n  \"items\": [],\n  \"records\": {}\n}\n```",
		},
		{
			name: "MedlinePlus empty XML with words>0 markdown",
			url:  "https://wsearch.nlm.nih.gov/ws/query?db=healthTopics&term=zzzznotfound999&retmax=2",
			raw:  `<nlmSearchResult><term>zzzznotfound999</term><count>0</count><list num="0" start="0"/></nlmSearchResult>`,
			md:   `<nlmSearchResult><term>zzzznotfound999</term><count>0</count><list num="0" start="0"/></nlmSearchResult>`,
		},
		{
			name: "USPTO PPUBS empty div.layout SPA shell",
			url:  "https://ppubs.uspto.gov/basic/",
			raw:  `<!doctype html><html><head><title>Patent Public Search</title></head><body><div class="layout"></div><script src="main.js"></script></body></html>`,
			md:   "",
		},
	}
	for _, tc := range emptyShellCases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyContentStateFull(ContentStateInput{
				Status:   200,
				URL:      tc.url,
				FinalURL: tc.url,
				RawHTML:  tc.raw,
				Markdown: tc.md,
			})
			if got.State != "empty_shell" {
				t.Fatalf("%s: got state=%q (%s), want empty_shell", tc.name, got.State, got.Reason)
			}
		})
	}

	// 2. API error envelopes & TranStats /Homepage.asp redirect MUST classify as soft_404 even when words > 0.
	soft404Cases := []struct {
		name     string
		url      string
		finalURL string
		raw      string
		md       string
	}{
		{
			name:     "FMCSA Must provide Webkey",
			url:      "https://mobile.fmcsa.dot.gov/qc/services/carriers/44110",
			finalURL: "https://mobile.fmcsa.dot.gov/qc/services/carriers/44110",
			raw:      `{"content":"Must provide Webkey"}`,
			md:       "```json\n{\n  \"content\": \"Must provide Webkey\"\n}\n```",
		},
		{
			name:     "FMCSA Webkey not found",
			url:      "https://mobile.fmcsa.dot.gov/qc/services/carriers/44110",
			finalURL: "https://mobile.fmcsa.dot.gov/qc/services/carriers/44110",
			raw:      `{"content":"Webkey not found"}`,
			md:       "```json\n{\n  \"content\": \"Webkey not found\"\n}\n```",
		},
		{
			name:     "AirNow WebServiceError",
			url:      "https://www.airnowapi.org/aq/observation/zipCode/current/?format=application/json&zipCode=20002",
			finalURL: "https://www.airnowapi.org/aq/observation/zipCode/current/?format=application/json&zipCode=20002",
			raw:      `{"WebServiceError":[{"Message":"Request not authenticated."}]}`,
			md:       "```json\n{\n  \"WebServiceError\": [{\"Message\": \"Request not authenticated.\"}]\n}\n```",
		},
		{
			name:     "EPA ECHO Results.Error",
			url:      "https://data.epa.gov/efservice/tri_facility/state_abbr/DC/rows/0:2/JSON",
			finalURL: "https://data.epa.gov/efservice/tri_facility/state_abbr/DC/rows/0:2/JSON",
			raw:      `{"Results":{"Error":{"ErrorMessage":"Invalid p_id"}}}`,
			md:       "```json\n{\n  \"Results\": {\"Error\": {\"ErrorMessage\": \"Invalid p_id\"}}\n}\n```",
		},
		{
			name:     "Weather.gov RFC 7807 ProblemDetail",
			url:      "https://api.weather.gov/points/0,0",
			finalURL: "https://api.weather.gov/points/0,0",
			raw:      `{"type":"https://api.weather.gov/problems/InvalidParameter","title":"Invalid Parameter","status":400,"detail":"Unable to provide data for requested point"}`,
			md:       "```json\n{\n  \"type\": \"https://api.weather.gov/problems/InvalidParameter\",\n  \"title\": \"Invalid Parameter\",\n  \"status\": 400,\n  \"detail\": \"Unable to provide data for requested point\"\n}\n```",
		},
		{
			name:     "BTS TranStats redirect to /Homepage.asp",
			url:      "https://www.transtats.bts.gov/Tables.asp?QO_VQ=EFD&QO_anzr=Nv4",
			finalURL: "https://www.transtats.bts.gov/Homepage.asp",
			raw:      `<html><head><title>TranStats</title></head><body><h1>Bureau of Transportation Statistics</h1><p>Welcome to TranStats.</p></body></html>`,
			md:       "# Bureau of Transportation Statistics\n\nWelcome to TranStats.",
		},
	}
	for _, tc := range soft404Cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyContentStateFull(ContentStateInput{
				Status:   200,
				URL:      tc.url,
				FinalURL: tc.finalURL,
				RawHTML:  tc.raw,
				Markdown: tc.md,
			})
			if got.State != "soft_404" {
				t.Fatalf("%s: got state=%q (%s), want soft_404", tc.name, got.State, got.Reason)
			}
		})
	}

	// 3. Anti-false-positive guardrails: populated APIs, non-empty div.layout, and direct /Homepage.asp MUST stay active.
	activeCases := []struct {
		name     string
		url      string
		finalURL string
		raw      string
		md       string
	}{
		{
			name:     "FMCSA populated carrier content",
			url:      "https://mobile.fmcsa.dot.gov/qc/services/carriers/44110",
			finalURL: "https://mobile.fmcsa.dot.gov/qc/services/carriers/44110",
			raw:      `{"content":{"carrier":{"dotNumber":44110,"legalName":"GREYHOUND LINES INC"}}}`,
			md:       "# GREYHOUND LINES INC\n\nUSDOT: 44110",
		},
		{
			name:     "EPA ECHO populated Facilities with empty Error",
			url:      "https://data.epa.gov/efservice/tri_facility/state_abbr/DC/rows/0:2/JSON",
			finalURL: "https://data.epa.gov/efservice/tri_facility/state_abbr/DC/rows/0:2/JSON",
			raw:      `{"Results":{"Message":"Success","Facilities":[{"FacName":"Acme Facility"}]}}`,
			md:       "Acme Facility",
		},
		{
			name:     "JSON with status 400 and populated data array stays active",
			url:      "https://api.example.com/report",
			finalURL: "https://api.example.com/report",
			raw:      `{"title":"HTTP Status Summary","status":400,"items":[{"id":"1"}]}`,
			md:       "HTTP Status Summary",
		},
		{
			name:     "Real HTML page with div.layout and real content stays active",
			url:      "https://ppubs.uspto.gov/basic/patent",
			finalURL: "https://ppubs.uspto.gov/basic/patent",
			raw:      `<!doctype html><html><head><title>Patent US1234567</title></head><body><div class="layout"><h1>Patent US1234567</h1><p>Methods and apparatus for efficient data processing across distributed computing clusters with verified fault tolerance.</p></div><script src="main.js"></script></body></html>`,
			md:       "# Patent US1234567\n\nMethods and apparatus for efficient data processing across distributed computing clusters with verified fault tolerance.",
		},
		{
			name:     "Direct request to TranStats Homepage.asp stays active",
			url:      "https://www.transtats.bts.gov/Homepage.asp",
			finalURL: "https://www.transtats.bts.gov/Homepage.asp",
			raw:      `<html><head><title>TranStats</title></head><body><h1>TranStats Aviation &amp; Surface Data</h1><p>Browse transportation databases.</p></body></html>`,
			md:       "# TranStats Aviation & Surface Data\n\nBrowse transportation databases.",
		},
	}
	for _, tc := range activeCases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyContentStateFull(ContentStateInput{
				Status:   200,
				URL:      tc.url,
				FinalURL: tc.finalURL,
				RawHTML:  tc.raw,
				Markdown: tc.md,
			})
			if got.State != "active" {
				t.Fatalf("%s: got state=%q (%s), want active", tc.name, got.State, got.Reason)
			}
		})
	}
}
