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

func TestClassifyContentStateEmptyAndErrorPages(t *testing.T) {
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

func TestClassifyContentStateMaintenanceAndRestrictedPages(t *testing.T) {
	// 1. HTTP 503 maintenance & 402 Access Restricted HTML pages must classify as temporarily_unavailable.
	unavailCases := []struct {
		name   string
		status int
		raw    string
		md     string
		title  string
	}{
		{
			name:   "503 scheduled maintenance",
			status: 503,
			raw:    `<html><head><title>Scheduled Maintenance</title></head><body><h1>Down for Maintenance</h1></body></html>`,
			md:     "# Down for Maintenance",
			title:  "Scheduled Maintenance",
		},
		{
			name:   "503 service unavailable",
			status: 503,
			raw:    `<html><head><title>Service Unavailable</title></head><body><h1>503 Service Unavailable</h1></body></html>`,
			md:     "# 503 Service Unavailable",
			title:  "Service Unavailable",
		},
		{
			name:   "402 access restricted",
			status: 402,
			raw:    `<html><head><title>Access Restricted</title></head><body><h1>Access Restricted</h1><p>We're unable to allow access from this network.</p></body></html>`,
			md:     "# Access Restricted\n\nWe're unable to allow access from this network.",
			title:  "Access Restricted",
		},
	}
	for _, tc := range unavailCases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyContentStateFull(ContentStateInput{
				Status:   tc.status,
				URL:      "https://example.com/item",
				FinalURL: "https://example.com/item",
				Title:    tc.title,
				RawHTML:  tc.raw,
				Markdown: tc.md,
			})
			if got.State != "temporarily_unavailable" {
				t.Fatalf("%s: got state=%q (%s), want temporarily_unavailable", tc.name, got.State, got.Reason)
			}
		})
	}

	// 2. HTTP 404 / 401 JSON error envelopes (objects, WP REST, arrays, XSSI-prefixed) must classify as soft_404.
	apiErrCases := []struct {
		name   string
		status int
		raw    string
		md     string
	}{
		{
			name:   "BestBuy errorCode/errorMessage 404",
			status: 404,
			raw:    `{"errorCode":"404","errorMessage":"The requested SKU was not found."}`,
			md:     "```json\n{\"errorCode\":\"404\",\"errorMessage\":\"The requested SKU was not found.\"}\n```",
		},
		{
			name:   "WP REST 404 code + data.status",
			status: 404,
			raw:    `{"code":"rest_post_invalid_id","message":"Invalid post ID.","data":{"status":404}}`,
			md:     "```json\n{\"code\":\"rest_post_invalid_id\",\"message\":\"Invalid post ID.\",\"data\":{\"status\":404}}\n```",
		},
		{
			name:   "Apple lookup errorMessage 404",
			status: 404,
			raw:    `{"errorMessage":"Invalid value(s) for key(s): [id]","queryParameters":{"id":"0"}}`,
			md:     "```json\n{\"errorMessage\":\"Invalid value(s) for key(s): [id]\"}\n```",
		},
		{
			name:   "JWPlayer status 404 + message",
			status: 404,
			raw:    `{"message":"Cannot get media 8L4mSJXS: not found","status":404}`,
			md:     "```json\n{\"message\":\"Cannot get media 8L4mSJXS: not found\",\"status\":404}\n```",
		},
		{
			name:   "Twitch 401 unauthorized JSON",
			status: 401,
			raw:    `{"error":"Unauthorized","status":401,"message":"Invalid OAuth token"}`,
			md:     "```json\n{\"error\":\"Unauthorized\",\"status\":401,\"message\":\"Invalid OAuth token\"}\n```",
		},
		{
			name:   "NYT 401 Apigee fault JSON",
			status: 401,
			raw:    `{"fault":{"faultstring":"Failed to resolve API Key variable request.queryparam.api-key","detail":{"errorcode":"steps.oauth.v2.FailedToResolveAPIKey"}}}`,
			md:     "```json\n{\"fault\":{\"faultstring\":\"Failed\"}}\n```",
		},
		{
			name:   "Brightcove 404 JSON error array",
			status: 404,
			raw:    `[{"error_code":"VIDEO_NOT_FOUND","message":"The video was not found."}]`,
			md:     "VIDEO_NOT_FOUND: The video was not found.",
		},
		{
			name:   "Brightcove 401 JSON error array",
			status: 401,
			raw:    `[{"error_code":"INVALID_POLICY_KEY","message":"Policy key invalid."}]`,
			md:     "INVALID_POLICY_KEY: Policy key invalid.",
		},
		{
			name:   "Medium XSSI-prefixed 404 JSON error",
			status: 404,
			raw:    `])}while(1);</x>{"success":false,"error":"Post not found"}`,
			md:     `])}while(1);</x>{"success":false,"error":"Post not found"}`,
		},
	}
	for _, tc := range apiErrCases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyContentStateFull(ContentStateInput{
				Status:   tc.status,
				URL:      "https://api.example.com/item",
				FinalURL: "https://api.example.com/item",
				RawHTML:  tc.raw,
				Markdown: tc.md,
			})
			if got.State != "soft_404" {
				t.Fatalf("%s: got state=%q (%s), want soft_404", tc.name, got.State, got.Reason)
			}
		})
	}

	// 3. Login heading without <input type="password"> (e.g., Wistia login wall) must classify as login_wall.
	wistiaLogin := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://fast.wistia.com/embed/medias/123",
		FinalURL: "https://fast.wistia.com/embed/medias/123",
		Title:    "Sign in to your Wistia account",
		RawHTML:  `<html><head><title>Sign in to your Wistia account</title></head><body><h1>Sign in to your Wistia account</h1></body></html>`,
		Markdown: "# Sign in to your Wistia account",
	})
	if wistiaLogin.State != "login_wall" {
		t.Fatalf("wistia login wall: got state=%q (%s), want login_wall", wistiaLogin.State, wistiaLogin.Reason)
	}

	// 4. Entity-encoded ld&#x2B;json rich schema must still veto maintenance/soft-404 false positives.
	ldEntityRich := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://builtin.com/job/staff-backend-engineer/1",
		FinalURL: "https://builtin.com/job/staff-backend-engineer/1",
		Title:    "Staff Backend Engineer",
		RawHTML:  `<html><head><title>Staff Backend Engineer</title><script type="application/ld&#x2B;json">{"@type":"JobPosting","title":"Staff Backend Engineer"}</script></head><body><p>Our service is temporarily unavailable for walk-ins, apply online. Check back soon.</p></body></html>`,
		Markdown: "Our service is temporarily unavailable for walk-ins, apply online. Check back soon.",
	})
	if ldEntityRich.State != "active" {
		t.Fatalf("ld&#x2B;json rich schema veto: got state=%q (%s), want active", ldEntityRich.State, ldEntityRich.Reason)
	}

	// 5. plain-text 404 without rawHTML/soft-404 cues must remain active.
	plainText404 := ClassifyContentStateFull(ContentStateInput{
		Status:   404,
		Markdown: "plain active text",
		Rendered: true,
	})
	if plainText404.State != "active" {
		t.Fatalf("SEC-R3-B8 plain-text 404: got state=%q (%s), want active", plainText404.State, plainText404.Reason)
	}
}

func TestRedirectShellsWithLongBody(t *testing.T) {
	longBody := strings.Repeat("Explore community segments routes clubs challenges and sign up free today. ", 25)
	stravaRes := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://www.strava.com/segments/99999999999999",
		FinalURL: "https://www.strava.com/register/free",
		Title:    "Sign Up | Strava",
		Markdown: longBody,
	})
	if stravaRes.State == "active" {
		t.Fatalf("expected strava /register/free redirect to be non-active even with >=120 words, got %+v", stravaRes)
	}

	typeformRes := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://form.typeform.com/to/NONEXISTENT999",
		FinalURL: "https://www.typeform.com/explore?utm_source=typeform.com&utm_medium=typeform&content=typeform-incorrectURL",
		Title:    "Explore Typeform",
		Markdown: longBody,
	})
	if typeformRes.State == "active" {
		t.Fatalf("expected typeform /explore?typeform-incorrectURL redirect to be non-active even with >=120 words, got %+v", typeformRes)
	}

	for _, tc := range []struct {
		name string
		in   ContentStateInput
	}{
		{
			name: "fairfax-usesearch-no",
			in: ContentStateInput{
				Status:   200,
				URL:      "https://icare.fairfaxcounty.gov/ffxcare/Datalets/Datalet.aspx?mode=&UseSearch=no",
				FinalURL: "https://icare.fairfaxcounty.gov/ffxcare/Datalets/Datalet.aspx?mode=&UseSearch=no",
				RawHTML:  `<html><head><title>Fairfax County</title></head><body><div class="DataletHeader">Select a parcel</div></body></html>`,
			},
		},
		{
			name: "ticketmaster-empty-embedded",
			in: ContentStateInput{
				Status:  200,
				RawHTML: `{"_embedded":{"events":[]},"page":{"totalElements":0}}`,
			},
		},
		{
			name: "calendly-unavailability-reason",
			in: ContentStateInput{
				Status:  200,
				RawHTML: `{"name":"Acme Sales","unavailability_reason":{"code":"profile_no_active"}}`,
			},
		},
		{
			name: "kaggle-site-container-spa",
			in: ContentStateInput{
				Status:  200,
				RawHTML: `<!doctype html><html><head><title>Kaggle</title></head><body><div id="site-container"></div></body></html>`,
			},
		},
		{
			name: "empty-200-body",
			in: ContentStateInput{
				Status: 200,
			},
		},
		{
			name: "mlb-empty-dates",
			in: ContentStateInput{
				Status:  200,
				RawHTML: `{"totalItems":0,"totalGames":0,"dates":[]}`,
			},
		},
		{
			name: "deps-dev-grpc-404",
			in: ContentStateInput{
				Status:  404,
				RawHTML: `{"code":5,"message":"package not found"}`,
			},
		},
		{
			name: "mlb-messagenumber-404",
			in: ContentStateInput{
				Status:  404,
				RawHTML: `{"messageNumber":10,"message":"Object not found"}`,
			},
		},
		{
			name: "hud-fhfa-aws-waf-challenge-with-title",
			in: ContentStateInput{
				Status:   202,
				Title:    "Challenge",
				Markdown: "<html><head><title>Challenge</title></head><body><script>x-amzn-waf-action</script></body></html>",
				RawHTML:  "<html><head><title>Challenge</title></head><body><script>x-amzn-waf-action</script></body></html>",
			},
		},
		{
			name: "os-package-snap-404",
			in: ContentStateInput{
				Status:  404,
				RawHTML: `{"error-list":[{"code":"resource-not-found","message":"Snap not found"}]}`,
			},
		},
		{
			name: "slide-decks-404",
			in: ContentStateInput{
				Status:   404,
				Title:    "Deck Not Found - Speaker Deck",
				Markdown: "# Deck Not Found",
				RawHTML:  `<!doctype html><html><head><title>Deck Not Found - Speaker Deck</title></head><body><h1>Deck Not Found</h1></body></html>`,
			},
		},
		{
			name: "repology-empty-array-404",
			in: ContentStateInput{
				Status:  404,
				RawHTML: `[]`,
			},
		},
		{
			name: "public-share-links-307-redirect",
			in: ContentStateInput{
				Status:   307,
				URL:      "https://docs.google.com/spreadsheets/d/1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms/gviz/tq?tqx=out:csv",
				FinalURL: "https://doc-08-4o-sheets.googleusercontent.com/export/l5e123/sheet.csv",
				RawHTML:  "Student Name,Gender\nAlexandra,Female",
			},
		},
		{
			name: "repology-403-html-block",
			in: ContentStateInput{
				Status:   403,
				Title:    "403 Forbidden",
				Markdown: "# Access Denied",
				RawHTML:  `<html><head><title>403 Forbidden</title></head><body><h1>Access Denied</h1></body></html>`,
			},
		},
		{
			name: "mcp-500-smithery-error",
			in: ContentStateInput{
				Status:  500,
				RawHTML: `{"error":"Internal server error"}`,
			},
		},
		{
			name: "typeform-404-json",
			in: ContentStateInput{
				Status:  404,
				RawHTML: `{"code":"FORM_NOT_FOUND","description":"Form PxcVKQGb not found"}`,
			},
		},
		{
			name: "calendly-404-message-json",
			in: ContentStateInput{
				Status:  404,
				RawHTML: `{"message":"not found"}`,
			},
		},
		{
			name: "transtats-error-page-meta-with-heading",
			in: ContentStateInput{
				Status:   200,
				URL:      "https://www.transtats.bts.gov/error",
				Title:    "BTS",
				RawHTML:  `<html><head><title>BTS</title><meta name="description" content="TranStats error page"></head><body><h1>An error has occurred</h1></body></html>`,
				Markdown: "# An error has occurred",
			},
		},
		{
			name: "iasworld-commonsearch-form-shell",
			in: ContentStateInput{
				Status:   200,
				URL:      "https://icare.fairfaxcounty.gov/ffxcare/search/commonsearch.aspx?mode=parid",
				FinalURL: "https://icare.fairfaxcounty.gov/ffxcare/search/commonsearch.aspx?mode=parid",
				RawHTML:  `<!doctype html><html><head><title>Fairfax County - Map Number Search</title><meta name="Description" content="iasWorld"></head><body><div id='divSMaint' style='display:none;'>The System is currently unavailable due to maintenance.</div><form id="frmSearch"><input name="parid" /></form></body></html>`,
				Markdown: "",
			},
		},
		{
			name: "icims-generic-job-details-shell",
			in: ContentStateInput{
				Status:   200,
				URL:      "https://careers-compsych.icims.com/jobs/2526/senior-cloud-architect/job",
				FinalURL: "https://careers-compsych.icims.com/jobs/2526/senior-cloud-architect/job",
				RawHTML:  `<!doctype html><html><head><title>Job Details</title></head><body><h1>Job Details</h1></body></html>`,
				Markdown: "",
			},
		},
	} {
		got := ClassifyContentStateFull(tc.in)
		if got.State == "active" {
			t.Fatalf("%s: expected non-active state, got %+v", tc.name, got)
		}
	}
}

func TestClassifyContentStateSalesforceAuraCSRShell(t *testing.T) {
	// 1. Live Salesforce Experience Cloud unhydrated Aura CSR shell (<40 words, no TechArticle/forceCommunityRichText) -> empty_shell
	auraShellHTML := `<!doctype html><html><head><title>Salesforce Help</title></head><body class="null loading"><div class="auraMsgBox auraLoadingBox" id="auraLoadingBox"><span>Loading</span></div><div id="auraErrorMask"><div class="auraErrorBox" id="auraError"><span id="auraErrorTitle">Sorry to interrupt</span><div id="auraErrorMessage">CSS Error</div><a id="auraErrorReload" href="?">Refresh</a></div></div><script src="/s/sfsites/auraFW/javascript/abc/aura_prod.js"></script></body></html>`
	gotLive := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://help.salesforce.com/s/articleView?language=en_US&id=000391748&type=1",
		FinalURL: "https://help.salesforce.com/s/articleView?language=en_US&id=000391748&type=1",
		Title:    "Salesforce Help",
		RawHTML:  auraShellHTML,
		Markdown: "# Salesforce Help\n\nLoading × Sorry to interrupt CSS Error Refresh",
	})
	if gotLive.State != "empty_shell" {
		t.Fatalf("expected Salesforce Aura CSR shell to classify empty_shell, got %+v", gotLive)
	}

	// 2. Fixture-style siteforce:communityApp unhydrated Aura shell -> empty_shell
	gotSiteforce := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://help.mulesoft.com/s/article/example",
		FinalURL: "https://help.mulesoft.com/s/article/example",
		Title:    "Salesforce Help",
		RawHTML:  `<!doctype html><html><head><title>Salesforce Help</title><script type="application/ld+json">{"@type":"WebSite","name":"Salesforce Help"}</script></head><body><div id="root"></div><noscript>Please enable JavaScript to continue.</noscript><script>/* markup://siteforce:communityApp */</script><div>Loading × Sorry to interrupt CSS Error Refresh</div></body></html>`,
		Markdown: "Loading × Sorry to interrupt CSS Error Refresh",
	})
	if gotSiteforce.State != "empty_shell" {
		t.Fatalf("expected siteforce Aura shell to classify empty_shell, got %+v", gotSiteforce)
	}

	// 3. Hydrated Salesforce Knowledge page with TechArticle or .forceCommunityRichText MUST stay active
	gotHydrated := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://help.salesforce.com/s/articleView?language=en_US&id=000391748&type=1",
		FinalURL: "https://help.salesforce.com/s/articleView?language=en_US&id=000391748&type=1",
		Title:    "Configure SAML Single Sign-On | Salesforce Help",
		RawHTML:  `<!doctype html><html><head><title>Configure SAML</title><script type="application/ld+json">{"@type":"TechArticle","headline":"Configure SAML"}</script></head><body><div id="auraErrorMask">Sorry to interrupt CSS Error</div><div class="forceCommunityRichText"><p>Enable SAML 2.0 SSO.</p></div></body></html>`,
		Markdown: "# Configure SAML\n\nEnable SAML 2.0 SSO.",
	})
	if gotHydrated.State != "active" {
		t.Fatalf("expected hydrated Salesforce TechArticle/.forceCommunityRichText page to stay active, got %+v", gotHydrated)
	}

	// 4. Unhydrated AngularJS <ui-view></ui-view> SPA shell -> empty_shell
	gotUIView := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://resy.com/cities/new-york-ny/venues/carbone",
		FinalURL: "https://resy.com/cities/new-york-ny/venues/carbone",
		RawHTML:  `<!doctype html><html ng-app="resyApp"><head><title ng-bind="metadata.title">Resy | Right This Way</title><meta name="description" content="{{metadata.description}}"></head><body><ui-view></ui-view><script src="/app.js"></script></body></html>`,
		Markdown: "",
	})
	if gotUIView.State != "empty_shell" {
		t.Fatalf("expected unhydrated <ui-view> SPA shell to classify empty_shell, got %+v", gotUIView)
	}

	// 5. HTTP 429 Kasada bot-gate shell -> temporarily_unavailable
	gotKasada429 := ClassifyContentStateFull(ContentStateInput{
		Status:   429,
		URL:      "https://www.costco.com/p/-/costco-shop-card/10024438",
		FinalURL: "https://www.costco.com/p/-/costco-shop-card/10024438",
		RawHTML:  `<html><head><title>Costco Wholesale</title><script>window.KPSDK={};</script><script src="/149e9513-01fa-4fb0-aad4-566afd725d1b/ips.js?KP_UIDz=abc123"></script></head><body></body></html>`,
		Markdown: "Costco Wholesale",
	})
	if gotKasada429.State != "temporarily_unavailable" {
		t.Fatalf("expected HTTP 429 Kasada bot-gate shell to classify temporarily_unavailable, got %+v", gotKasada429)
	}

	// 6. Empty <sdnList> > 8192 bytes (10 KB) with zero <sdnEntry> elements -> empty_shell
	largeEmptySDN := `<?xml version="1.0" encoding="utf-8"?><sdnList><publshInformation><Publish_Date>11/28/2026</Publish_Date><Record_Count>0</Record_Count></publshInformation><!-- ` + strings.Repeat("padding ", 1300) + ` --></sdnList>`
	if len(largeEmptySDN) <= 8192 {
		t.Fatalf("test fixture must exceed 8192 bytes, got %d", len(largeEmptySDN))
	}
	gotLargeSDN := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML",
		FinalURL: "https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML",
		RawHTML:  largeEmptySDN,
		Markdown: largeEmptySDN,
	})
	if gotLargeSDN.State != "empty_shell" {
		t.Fatalf("expected >8KiB empty <sdnList> to classify empty_shell, got %+v", gotLargeSDN)
	}

	// 7. Nested /exports/error, /exports/error/SDN.XML, /Published/error/SDN.XML, /error.xml, and /Error.aspx redirect paths -> soft_404
	for _, errFin := range []string{
		"https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/exports/error",
		"https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/exports/error/SDN.XML",
		"https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/Published/error/SDN.XML",
		"https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/error.xml",
		"https://wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com/Error.aspx",
	} {
		gotRedir := ClassifyContentStateFull(ContentStateInput{
			Status:   200,
			URL:      "https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML",
			FinalURL: errFin,
			RawHTML:  `<!doctype html><html><head><title>Notice</title></head><body><p>` + strings.Repeat("Service error details ", 120) + `</p></body></html>`,
			Markdown: strings.Repeat("Service error details ", 120),
		})
		if gotRedir.State != "soft_404" {
			t.Fatalf("expected redirect to %s to classify soft_404, got %+v", errFin, gotRedir)
		}
	}

	// 8. UTF-8 BOM-prefixed > 8192-byte empty <sdnList> -> empty_shell
	bomLargeSDN := "\uFEFF" + largeEmptySDN
	gotBOMSDN := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML",
		FinalURL: "https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.XML",
		RawHTML:  bomLargeSDN,
		Markdown: bomLargeSDN,
	})
	if gotBOMSDN.State != "empty_shell" {
		t.Fatalf("expected UTF-8 BOM >8KiB empty <sdnList> to classify empty_shell, got %+v", gotBOMSDN)
	}
}

func TestClassifyB4EmptyShellsAndSoft404s(t *testing.T) {
	cases := []struct {
		name      string
		url       string
		raw       string
		wantState string
	}{
		{
			name:      "gerrit xssi empty array",
			url:       "https://review.opendev.org/changes/?q=status:merged",
			raw:       ")]}'\n[]",
			wantState: "empty_shell",
		},
		{
			name:      "nsf empty response.award array",
			url:       "https://api.nsf.gov/services/v1/awards/9999999.json",
			raw:       `{"response":{"award":[]}}`,
			wantState: "empty_shell",
		},
		{
			name:      "first epss empty data array",
			url:       "https://api.first.org/data/v1/epss?cve=CVE-9999-99999",
			raw:       `{"status":"OK","status-code":200,"total":0,"data":[]}`,
			wantState: "empty_shell",
		},
		{
			name:      "dblp empty result.hits",
			url:       "https://dblp.org/search/publ/api?q=zzzznotfound999&format=json",
			raw:       `{"result":{"hits":{"@total":"0","hit":[]}}}`,
			wantState: "empty_shell",
		},
		{
			name:      "security.txt missing Contact directive",
			url:       "https://www.cloudflare.com/.well-known/security.txt",
			raw:       "# Comment only\nExpires: 2027-06-30T23:59:59Z\n",
			wantState: "empty_shell",
		},
		{
			name:      "cws item not available soft_404",
			url:       "https://chromewebstore.google.com/detail/missing/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			raw:       `<!doctype html><html><head><title>Item not available - Chrome Web Store</title></head><body><p>This item is no longer available.</p></body></html>`,
			wantState: "soft_404",
		},
		{
			name:      "bgp.he.net Invalid AS soft_404",
			url:       "https://bgp.he.net/AS999999999",
			raw:       `<!doctype html><html><head><title>AS999999999 - bgp.he.net</title></head><body><div id="content">Invalid AS</div></body></html>`,
			wantState: "soft_404",
		},
		{
			name:      "bgp.he.net 180B Invalid AS specified soft_404",
			url:       "https://bgp.he.net/AS9999999",
			raw:       `<h1>Invalid AS</h1><p>Invalid AS specified. Please enter a valid ASN.</p>`,
			wantState: "soft_404",
		},
		{
			name:      "bgp.he.net Not a valid ASN soft_404",
			url:       "https://bgp.he.net/AS9999999",
			raw:       `<!doctype html><html><head><title>bgp.he.net</title></head><body><p>Not a valid ASN</p></body></html>`,
			wantState: "soft_404",
		},
		{
			name:      "bgp.he.net past-64KB Invalid AS soft_404",
			url:       "https://bgp.he.net/AS9999999",
			raw:       `<!doctype html><html><head><title>AS9999999 - bgp.he.net</title>` + strings.Repeat("<!-- pad -->", 6000) + `</head><body><h1>Invalid AS</h1><p>Invalid AS specified. Please enter a valid ASN.</p></body></html>`,
			wantState: "soft_404",
		},
		{
			name:      "wordpress.org plugin not found soft_404 (#332)",
			url:       "https://wordpress.org/plugins/missing-plugin/",
			raw:       `<!doctype html><html><head><title>Plugin not found | WordPress.org</title></head><body><h1>Plugin not found</h1></body></html>`,
			wantState: "soft_404",
		},
		{
			name:      "forge.puppet.com module not found soft_404 (#336)",
			url:       "https://forge.puppet.com/modules/puppetlabs/nope",
			raw:       `<!doctype html><html><head><title>Module not found | Puppet Forge</title></head><body><h1>Module not found</h1></body></html>`,
			wantState: "soft_404",
		},
		{
			name:      "marketplace.visualstudio.com extension not found soft_404 (#333)",
			url:       "https://marketplace.visualstudio.com/items?itemName=missing.nope",
			raw:       `<!doctype html><html><head><title>Extension not found | Visual Studio Marketplace</title></head><body><h1>Extension not found</h1></body></html>`,
			wantState: "soft_404",
		},
		{
			name:      "apis-guru 0-complete-entry truncated list.json prefix (#337)",
			url:       "https://api.apis.guru/v2/list.json",
			raw:       `{"onlypartial.com":{"preferred":"1.0.0","versions":{"1.0.0":{"info":{"title":"TRUNCATED`,
			wantState: "empty_shell",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyContentStateFull(ContentStateInput{
				Status:   200,
				URL:      tc.url,
				FinalURL: tc.url,
				RawHTML:  tc.raw,
			})
			if got.State != tc.wantState {
				t.Fatalf("%s: got state=%q (%s), want %q", tc.name, got.State, got.Reason, tc.wantState)
			}
		})
	}
	// Also text/plain, where RawHTML is omitted and text is in Markdown, plus CISA KEV 0-match & APIs.guru bounded notice.
	mdCases := []struct {
		name      string
		url       string
		md        string
		wantState string
	}{
		{
			name:      "security.txt markdown-only path",
			url:       "https://www.cloudflare.com/.well-known/security.txt",
			md:        "# Comment only\nExpires: 2027-06-30T23:59:59Z\n",
			wantState: "empty_shell",
		},
		{
			name:      "cisa-kev 0-match cve query (#315)",
			url:       "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json?cve=CVE-9999-99999",
			md:        "# CISA KEV — CVE-9999-99999\n\n- **Returned**: 0\n\nNo matching KEV entry found for CVE-9999-99999.",
			wantState: "empty_shell",
		},
		{
			name:      "apis-guru 0-entry truncated notice (#337)",
			url:       "https://api.apis.guru/v2/list.json",
			md:        "# APIs.guru Directory Index (Bounded Sample)\n\n- **Returned**: 0\n- **Truncated**: true\n\nNo complete API entries fit within the bounded prefix.",
			wantState: "empty_shell",
		},
		{
			name:      "wordpress.org plugin not found markdown fallback (#332)",
			url:       "https://wordpress.org/plugins/missing-plugin/",
			md:        "# Plugin not found",
			wantState: "soft_404",
		},
		{
			name:      "forge.puppet.com module not found markdown fallback (#336)",
			url:       "https://forge.puppet.com/modules/puppetlabs/nope",
			md:        "# Module not found",
			wantState: "soft_404",
		},
		{
			name:      "marketplace.visualstudio.com extension not found markdown fallback (#333)",
			url:       "https://marketplace.visualstudio.com/items?itemName=missing.nope",
			md:        "# Extension not found",
			wantState: "soft_404",
		},
	}
	for _, tc := range mdCases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyContentStateFull(ContentStateInput{
				Status:   200,
				URL:      tc.url,
				FinalURL: tc.url,
				Markdown: tc.md,
			})
			if got.State != tc.wantState {
				t.Fatalf("%s: got %q (%s), want %q", tc.name, got.State, got.Reason, tc.wantState)
			}
		})
	}
}

func TestClassifyContentStateRedirectToError(t *testing.T) {
	// Even when the error page includes >=120 words of site chrome/navigation,
	// redirecting to /error, /404, /not-found, or ?error=true must classify as soft_404.
	longChrome := strings.Repeat("Navigation Footer Privacy Terms Support Help Contact Catalog Categories ", 20)
	cases := []struct {
		url      string
		finalUrl string
	}{
		{"https://shop.example.com/products/widget", "https://shop.example.com/error"},
		{"https://seattle.legistar.com/Legislation.aspx", "https://seattle.legistar.com/Error.aspx"},
		{"https://shop.example.com/products/widget", "https://shop.example.com/404.html"},
		{"https://shop.example.com/products/widget", "https://shop.example.com/not-found/"},
		{"https://shop.example.com/products/widget", "https://shop.example.com/search?error=true"},
	}
	for _, tc := range cases {
		res := ClassifyContentStateFull(ContentStateInput{
			Status:   200,
			URL:      tc.url,
			FinalURL: tc.finalUrl,
			Markdown: longChrome,
			RawHTML:  "<html><body><p>" + longChrome + "</p></body></html>",
		})
		if res.State != "soft_404" {
			t.Fatalf("%q -> %q: expected soft_404, got %+v", tc.url, tc.finalUrl, res)
		}
	}
	// Non-redirect targeting /products/error-correction remains active if content is rich.
	okRes := ClassifyContentStateFull(ContentStateInput{
		Status:   200,
		URL:      "https://docs.example.com/error-handling",
		FinalURL: "https://docs.example.com/error-handling",
		Markdown: longChrome,
		RawHTML:  "<html><body><main><p>" + longChrome + "</p></main></body></html>",
	})
	if okRes.State != "active" {
		t.Fatalf("expected active on non-error target, got %+v", okRes)
	}
}
