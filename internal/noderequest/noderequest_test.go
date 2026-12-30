package noderequest

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/fleet"
)

func read(t *testing.T, raw string, c Caller) Plan {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatal(err)
	}
	if c.Path == "" {
		c.Path = "/v1/scrape"
	}
	return Read(payload, c)
}

func TestWhatANodeGets(t *testing.T) {
	for _, tc := range []struct{ name, payload, want string }{
		{"nothing about connected servers", `{"url":"https://a.test/","preferMcp":true,"allowedMcpTools":["a.b"],"auth":{"type":"bearer"},"site":"x","target":"agent"}`, `{"url":"https://a.test/"}`},
		{"no keys", `{"url":"u","apiKeys":{"a":"k"},"headers":{"X-Edgefetch-Api-Keys":"{}","x-data-gov-api-key":"k","X-Region":"eu"}}`, `{"headers":{"X-Region":"eu"},"url":"u"}`},
		{"no collection and no model", `{"url":"u","collectionId":"docs","llm":{"apiKey":"k"}}`, `{"url":"u"}`},
		{"no comparison", `{"formats":["changes"]}`, `{"formats":["text"]}`},
	} {
		p := read(t, tc.payload, Caller{UserID: "owner"})
		if got, _ := json.Marshal(p.ForNode); p.Refusal != nil || string(got) != tc.want {
			t.Errorf("%s: %s %+v", tc.name, got, p.Refusal)
		}
	}
	if p := read(t, `{"url":"u","llm":{}}`, Caller{Path: "/v1/map"}); p.ForNode["llm"] == nil {
		t.Error("only reading a page uses the hub's language model")
	}
}

func TestWhatTheHubDoes(t *testing.T) {
	p := read(t, `{"collectionId":" docs ","formats":["summary",{"type":"json","prompt":" find it "},{"type":"changeTracking","tag":"n"}]}`, Caller{UserID: "gh_7"})
	if p.CollectionID != "private:gh_7:docs" || !p.Private || !p.Summary || p.JSON.Prompt != "find it" || p.Changes.Tag != "n" {
		t.Errorf("%+v", p)
	}
	if p = read(t, `{"formats":["json",{"type":"json"}]}`, Caller{}); p.JSON != nil || p.Summary || p.Changes != nil {
		t.Errorf("%+v", p)
	}
}

func TestRefusals(t *testing.T) {
	self := Caller{UserID: "owner", SelfHost: "hub.test"}
	for _, tc := range []struct {
		payload string
		caller  Caller
		status  int
		code    string
	}{
		{`{"url":"https://HUB.test./x"}`, self, 400, "invalid_url"},
		{`{"urls":["https://a.test","https://hub.test"]}`, self, 400, "invalid_url"},
		{`{"url":"https://a.test","cookies":"a=b"}`, self, 400, "session_cookies_not_supported"},
		{`{"collectionId":"private:gh_8:mine"}`, Caller{UserID: "gh_7"}, 403, "forbidden_collection"},
		{`{"sessionId":"efi_1"}`, Caller{Path: "/v1/interact"}, 400, "invalid_session_id"},
	} {
		p := read(t, tc.payload, tc.caller)
		if p.Refusal == nil || p.Refusal.Status != tc.status || p.Refusal.Body["error"] != tc.code {
			t.Errorf("%s: %+v", tc.payload, p.Refusal)
		}
	}
	if p := read(t, `{"url":"https://other.hub.test/"}`, self); p.Refusal != nil {
		t.Errorf("another host: %+v", p.Refusal)
	}
	selfRefusal := read(t, `{"url":"https://HUB.test./x"}`, self)
	blk, _ := selfRefusal.Refusal.Body["blocked"].(map[string]any)
	if blk["phase"] != "target" || blk["addressClass"] != "self" || blk["reason"] != "ssrf" {
		t.Fatalf("expected structured blocked target/self on self-host refusal, got %+v", selfRefusal.Refusal.Body)
	}
}

func TestWhichNode(t *testing.T) {
	p := read(t, `{"sessionId":" Home.efi_ab.cd ","site":"other"}`, Caller{Path: "/v1/interact"})
	if p.Site != "home" || p.ForNode["sessionId"] != "efi_ab.cd" || !p.KeepsSession || !p.NeedsBrowser {
		t.Errorf("%+v", p)
	}
	for payload, want := range map[string]bool{
		`{}`: false, `{"renderMode":" Always "}`: true, `{"renderMode":"auto"}`: false, `{"mobile":true}`: true, `{"actions":[]}`: false,
		`{"actions":[{}]}`: true, `{"formats":["screenshot"]}`: true, `{"formats":[{"type":"screenshot"}]}`: true, `{"formats":["markdown"]}`: false,
	} {
		if got := read(t, payload, Caller{}).NeedsBrowser; got != want {
			t.Errorf("%s needs a browser: %v", payload, got)
		}
	}
	for payload, want := range map[string]bool{
		`{}`: false, `{"maxAge":5}`: true, `{"maxAgeMs":0,"maxAge":5}`: false, `{"maxAge":"5"}`: true, `{"maxAge":5,"noCache":true}`: false,
	} {
		if got := read(t, payload, Caller{}).TakesCached; got != want {
			t.Errorf("%s takes a cached answer: %v", payload, got)
		}
	}
}

func TestWhenABrowserNodeIsAskedNext(t *testing.T) {
	const url = `"url":"https://app.example.com/"`
	for payload, want := range map[string]string{
		`{` + url + `}`: fleet.NoBrowserProblem, `{` + url + `,"renderMode":"auto"}`: fleet.NoBrowserProblem,
		`{"urls":["https://app.example.com/"]}`: fleet.NoBrowserProblem,
		`{` + url + `,"renderMode":"off"}`:      "", `{` + url + `,"renderMode":"always"}`: "",
		`{` + url + `,"site":"home"}`: "", `{"urls":["https://a.example.com/","https://b.example.com/"]}`: "",
	} {
		if got := read(t, payload, Caller{Path: "/v1/scrape"}).BrowserIfProblem; got != want {
			t.Errorf("%s: %q, want %q", payload, got, want)
		}
	}
	if got := read(t, `{`+url+`}`, Caller{Path: "/v1/crawl"}).BrowserIfProblem; got != "" {
		t.Errorf("a crawl is not repeated: %q", got)
	}
}

func TestNoNode(t *testing.T) {
	for want, p := range map[string]Plan{
		"The node that holds this browser session is busy or not connected.": {KeepsSession: true, Site: "a"},
		`The node "home" is busy or not connected.`:                          {Site: "home"},
		"No connected node has a browser right now.":                         {NeedsBrowser: true},
		"No connected node has room for this request right now.":             {},
	} {
		if got := p.NoNode(); got.Status != 503 || got.Body["message"] != want {
			t.Errorf("%+v", got)
		}
	}
}

func TestSearchMode(t *testing.T) {
	for want, names := range map[string][]string{"serper": {"SEARCH", "SERPER_API_KEY"}, "any": {"SEARXNG_URL"}, "": {"OTHER"}} {
		if got := SearchMode(names); got != want {
			t.Errorf("%v: %q", names, got)
		}
	}
	if !reflect.DeepEqual(Read(nil, Caller{}).ForNode, map[string]any{}) {
		t.Error("an empty request")
	}
}

func TestNodeRequestEnvelopeShapePageAndScreenshots(t *testing.T) {
	urls := make([]any, MaxExtractURLs+5)
	for i := range urls {
		urls[i] = "https://example.com/"
	}
	p := Read(map[string]any{"urls": urls, "respectRobots": false}, Caller{Path: "/v1/extract", UserID: "owner", HasBucket: true})
	if !p.ReadsPages || len(p.PageURLs) != MaxExtractURLs || !p.NeedsRobotsBypass || p.LargeFilesMaxBytes != 0 {
		t.Fatalf("extract plan=%+v", p)
	}
	sp := Read(map[string]any{"url": "https://example.com/"}, Caller{Path: "/v1/scrape", UserID: "gh_1", HasBucket: true})
	if sp.LargeFilesMaxBytes == 0 || sp.LargeFilesOf != "gh_1" || !sp.PrivateScreenshots || !sp.PrivateFetches {
		t.Fatalf("scrape plan=%+v", sp)
	}
	ip := Read(map[string]any{"url": "https://example.com/"}, Caller{Path: "/v1/interact", UserID: "owner", Principal: "  "})
	if ip.Principal != "default" || !ip.PrivateScreenshots {
		t.Fatalf("interact plan=%+v", ip)
	}
	if nn := (Plan{KeepsSession: false}).NoNode(); nn.RetryAfter != "10" {
		t.Fatalf("NoNode retryAfter=%+v", nn)
	}
	if nn := (Plan{KeepsSession: true}).NoNode(); nn.RetryAfter != "" {
		t.Fatalf("NoNode keepsSession retryAfter=%+v", nn)
	}

	shaped := ShapeReply(ShapeReplyInput{
		Path: "/v1/interact", SiteID: "s1", HeaderVia: "local-hub", BodyVia: "local-hub",
		SessionID: "efi_abc.sig", KeepSession: true, HasFailedResults: true,
		Refused: []RefusedPage{{URL: "https://a.test/", Status: 403, Body: map[string]any{"error": "key_missing", "message": "need key"}}},
	})
	if shaped.Via != "agent:s1" || shaped.SetBodyVia != "agent:s1" || shaped.SetSessionID != "s1.efi_abc.sig" || len(shaped.AppendedFailed) != 1 {
		t.Fatalf("shaped=%+v", shaped)
	}
	filt := ResolveOfficialAPIRefusals(OfficialAPIFilterInput{
		PageURLs: []any{"https://a.test/"}, Refused: []RefusedPage{{URL: "https://a.test/", Status: 401, Body: map[string]any{"error": "x"}}}, IsPrivate: true,
	})
	if !filt.ShortCircuit || filt.Status != 401 || filt.Body["visibility"] != "private" {
		t.Fatalf("filt=%+v", filt)
	}

	sha := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hp, err := PlanHubPage(HubPageInput{BodyOK: true, HasChanges: true, KeepsText: false, PayloadURL: "https://a.test/", UserID: "gh_1", IsPrivate: true, HasBucket: true, URLSHA256: sha, PipelineVersion: 51})
	if err != nil || !hp.Active || !hp.DeleteText || hp.TooLargeWarning == "" || hp.LastVersionKey == "" || hp.SummaryMaxChars != SummaryMaxChars {
		t.Fatalf("hp=%+v err=%v", hp, err)
	}
	llm := FinishHubLLMJSON(map[string]any{"u": "https://a.test/a b"}, []any{"Keyless heuristic schema extraction used"}, true)
	if llm.JSONExtractionMode != "llm" || !llm.DeleteWarnings {
		t.Fatalf("llm=%+v", llm)
	}
	chk := CheckIndexPage(true, "active", "gh_1")
	if !chk.Indexable || chk.Scope != "gh_1:" {
		t.Fatalf("chk=%+v", chk)
	}
	ids := FormatIndexPageIDs("gh_1", "https://a.test/", "", sha, sha)
	if ids.DocumentID != "pdoc_"+sha[:32] || ids.PageID != "pg_"+sha[:32] || ids.Title != "https://a.test/" {
		t.Fatalf("ids=%+v", ids)
	}
	if sc := CheckScreenshot(100, 50, []int{0xff, 0xd8, 0xff}); !sc.OK || sc.MimeType != "image/jpeg" {
		t.Fatalf("jpeg sc=%+v", sc)
	}
	if sc := CheckScreenshot(100, 50, []int{0x89, 0x50, 0x4e}); !sc.OK || sc.MimeType != "image/png" {
		t.Fatalf("png sc=%+v", sc)
	}
	attached := AttachScreenshots(&StoredShot{ArtifactID: "a", MimeType: "image/png", Bytes: 10}, 2, []StoredShot{{ArtifactID: "b", MimeType: "image/png", Bytes: 5}})
	if attached["screenshotArtifactId"] != "a" || attached["actionScreenshotArtifacts"] != nil {
		t.Fatalf("attached=%+v", attached)
	}
}

func TestReadMultiURLScrapePlan(t *testing.T) {
	urls := make([]any, 20)
	for i := range urls {
		urls[i] = "https://example.com/p"
	}
	plan := Read(map[string]any{
		"urls":         urls,
		"maxAgeMs":     float64(60000),
		"collectionId": "docs",
		"formats":      []any{"markdown", "summary", "changes"},
	}, Caller{Path: "/v1/scrape", UserID: "owner", HasBucket: true})
	if plan.Refusal != nil {
		t.Fatalf("unexpected refusal: %+v", plan.Refusal)
	}
	if len(plan.PageURLs) != MaxScrapeURLs {
		t.Fatalf("expected PageURLs capped at %d, got %d", MaxScrapeURLs, len(plan.PageURLs))
	}
	if plan.TakesCached {
		t.Fatalf("multi-URL scrape must not enable single-URL onlyCached probe")
	}
	if plan.CollectionID == "" {
		t.Fatalf("multi-URL scrape should keep CollectionID for per-page indexing")
	}
	if plan.Summary || plan.Changes != nil || plan.JSON != nil {
		t.Fatalf("multi-URL scrape must skip single-page summary/changes/json hub parts: %+v", plan)
	}
	shaped := ShapeReply(ShapeReplyInput{
		Path: "/v1/scrape", SiteID: "s1",
		Refused: []RefusedPage{{URL: "https://a.test/", Status: 403, Body: map[string]any{"error": "key_missing", "message": "need key"}}},
	})
	if len(shaped.AppendedFailed) != 1 || shaped.AppendedFailed[0]["url"] != "https://a.test/" {
		t.Fatalf("expected ShapeReply AppendedFailed on /v1/scrape refusal, got %+v", shaped)
	}
	actRef := OpenScrape(map[string]any{
		"urls":    []any{"https://docs.example.com/a"},
		"actions": []any{map[string]any{"type": "wait"}},
	}, "owner", false)
	if actRef.Refusal == nil || actRef.Refusal.Status != 400 || actRef.Refusal.Body["error"] != "actions_not_supported_for_multi_url" {
		t.Fatalf("expected OpenScrape to refuse multi-URL actions with 400, got %+v", actRef.Refusal)
	}
	hpEph, err := PlanHubPage(HubPageInput{
		BodyOK: true, HasCollectionID: true, HasSearch: true, Ephemeral: true, HasURLsArray: true,
		PayloadURL: "https://docs.example.com/a",
	})
	if err != nil || hpEph.ShouldIndex {
		t.Fatalf("ephemeral multi-URL scrape must not index into collections: hp=%+v err=%v", hpEph, err)
	}
	hpKeep, err := PlanHubPage(HubPageInput{
		BodyOK: true, HasCollectionID: true, HasSearch: true, Ephemeral: false, HasURLsArray: true,
		PayloadURL: "https://docs.example.com/a",
	})
	if err != nil || !hpKeep.ShouldIndex {
		t.Fatalf("non-ephemeral multi-URL scrape with collectionId must index: hp=%+v err=%v", hpKeep, err)
	}

	// ShapeReply strips duplicate actionResults on /v1/interact and cleans google.com/goto & off-company leads on /v1/jobs.
	intShaped := ShapeReply(ShapeReplyInput{Path: "/v1/interact", SiteID: "s1", HasActions: true})
	if !intShaped.DeleteActionResults {
		t.Fatalf("expected ShapeReply DeleteActionResults on /v1/interact with actions, got %+v", intShaped)
	}
	jobsShaped := ShapeReply(ShapeReplyInput{
		Path:    "/v1/jobs",
		SiteID:  "s1",
		Company: "NotARealCompanyXYZ123",
		UnverifiedLeads: []map[string]any{
			{"title": "Wrapper", "url": "https://www.google.com/goto?id=999", "snippet": "NotARealCompanyXYZ123"},
			{"title": "Indeed Generic", "url": "https://www.indeed.com/q-engineering-jobs.html", "snippet": "Engineering jobs"},
			{"title": "Unwrapped Real", "url": "https://www.google.com/goto?url=https%3A%2F%2Fnotarealcompanyxyz123.example%2Fcareers", "snippet": "Careers"},
		},
	})
	if !jobsShaped.ReplaceUnverifiedLeads || len(jobsShaped.UnverifiedLeads) != 1 || jobsShaped.UnverifiedLeads[0].URL != "https://notarealcompanyxyz123.example/careers" {
		t.Fatalf("expected ShapeReply to unwrap valid lead and drop goto/generic leads, got %+v", jobsShaped)
	}
	if jobsShaped.LeadsDropped != 2 || jobsShaped.LeadsDroppedReasons["redirect_url"] != 1 || jobsShaped.LeadsDroppedReasons["company_token_missing"] != 1 {
		t.Fatalf("expected ShapeReply dropped lead diagnostics, got %+v", jobsShaped)
	}
	jobsFB := ShapeReply(ShapeReplyInput{
		Path: "/v1/jobs", SiteID: "s1", FallbackSearch: true, Coverage: "none", Company: "NotARealCompanyXYZ123", Query: "engineer",
	})
	if !jobsFB.SetFallbackSearch || !jobsFB.SetFallbackRan {
		t.Fatalf("expected ShapeReply to backfill fallbackSearch/fallbackRan on /v1/jobs, got %+v", jobsFB)
	}
	intResumed := ShapeReply(ShapeReplyInput{
		Path: "/v1/interact", SiteID: "s1", FinalURL: "https://example.com/page", WantsRecords: false,
	})
	if intResumed.SetURL != "https://example.com/page" || !intResumed.DeleteRecords {
		t.Fatalf("expected ShapeReply to backfill url and strip unrequested records on /v1/interact, got %+v", intResumed)
	}
}

func TestCanonicalStickyHostAcrossEndpoints(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		payload string
		want    string
	}{
		{"scrape www strips prefix", "/v1/scrape", `{"url":"https://WWW.HenryRose.com./products/x"}`, "henryrose.com"},
		{"scrape multi-url mixes www and apex", "/v1/scrape", `{"urls":["https://www.henryrose.com/a","https://henryrose.com/b"]}`, "henryrose.com"},
		{"scrape multi-url distinct hosts clears sticky", "/v1/scrape", `{"urls":["https://www.henryrose.com/a","https://tentree.com/b"]}`, ""},
		{"scrape www.com kept intact", "/v1/scrape", `{"url":"https://www.com/x"}`, "www.com"},
		{"extract www strips prefix", "/v1/extract", `{"urls":["https://www.henryrose.com/a","https://henryrose.com/b"]}`, "henryrose.com"},
		{"catalog sets canonical sticky host", "/v1/catalog", `{"url":"https://www.henryrose.com/"}`, "henryrose.com"},
		{"map sets canonical sticky host", "/v1/map", `{"url":"https://www.henryrose.com/"}`, "henryrose.com"},
		{"crawl sets canonical sticky host", "/v1/crawl", `{"url":"https://www.henryrose.com/"}`, "henryrose.com"},
		{"explicit site suppresses sticky host", "/v1/catalog", `{"url":"https://www.henryrose.com/","site":"node-a"}`, ""},
	}
	for _, tc := range cases {
		p := read(t, tc.payload, Caller{Path: tc.path})
		if p.StickyHost != tc.want {
			t.Errorf("%s: StickyHost=%q, want %q", tc.name, p.StickyHost, tc.want)
		}
	}
}
