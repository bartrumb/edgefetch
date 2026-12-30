package crawljob

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func decode(t *testing.T, text string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func encode(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestReadOptions(t *testing.T) {
	plain := `{"userId":"owner","visibility":"public","limit":25,"maxDepth":2,"allowSubdomains":false,"allowExternalLinks":false,"crawlEntireDomain":true,` +
		`"regexOnFullURL":false,"ignoreQueryParameters":false,"deduplicateSimilarURLs":true,"sitemap":"include","includePaths":[],"excludePaths":[],"collectionId":"crw_1","target":"auto"}`
	for _, tc := range []struct{ name, payload, user, changed string }{
		{"defaults", `{}`, "", `{}`},
		{"numbers as text", `{"limit":"7","maxDepth":"3","delay":"1.5"}`, "owner", `{"limit":7,"maxDepth":3,"delayMs":1500}`},
		{"numbers out of range", `{"limit":9999,"maxDiscoveryDepth":99,"delay":100}`, "owner", `{"limit":200,"maxDepth":8,"delayMs":30000}`},
		{"numbers below the range", `{"limit":-4,"maxDepth":-1,"delay":-1}`, "owner", `{"limit":1,"maxDepth":0}`},
		{"fractions", `{"limit":7.9,"delay":0}`, "owner", `{"limit":7,"delayMs":0}`},
		{"switches", `{"allowSubdomains":true,"allowExternalLinks":1,"crawlEntireDomain":false,"regexOnFullURL":true,"ignoreQueryParameters":true,"deduplicateSimilarURLs":false}`, "owner",
			`{"allowSubdomains":true,"allowExternalLinks":true,"crawlEntireDomain":false,"regexOnFullURL":true,"ignoreQueryParameters":true,"deduplicateSimilarURLs":false}`},
		{"robots", `{"robots":false}`, "owner", `{"respectRobots":false}`},
		{"sitemap only", `{"sitemap":" ONLY "}`, "owner", `{"sitemap":"only"}`},
		{"ignoreSitemap wins", `{"sitemap":"only","ignoreSitemap":true}`, "owner", `{"sitemap":"skip"}`},
		{"a member's crawl is private", `{"visibility":"public"}`, "gh_1", `{"userId":"gh_1","visibility":"private"}`},
		{"own headers make it private", `{"headers":{"X-Key":"k"}}`, "owner", `{"visibility":"private"}`},
		{"collection", `{"collectionId":" docs "}`, "owner", `{"collectionId":"docs"}`},
		{"a stored collection key", `{"collectionId":"private:gh_1:docs"}`, "gh_1", `{"userId":"gh_1","visibility":"private","collectionId":"private:gh_1:docs"}`},
		{"no collection", `{"collectionId":""}`, "owner", `{"collectionId":null}`},
		{"rest", `{"renderMode":"always","target":"agent","site":" shop ","includePaths":["/a"],"excludePaths":["/b"]}`, "owner",
			`{"renderMode":"always","target":"agent","site":"shop","includePaths":["/a"],"excludePaths":["/b"]}`},
		{"unknown modes", `{"renderMode":"fast","target":"mars"}`, "owner", `{}`},
		{"webhook", `{"webhook":{"url":"https://hooks.example.com/in#x","secret":" s ","events":["crawl.page","failed"],"metadata":{"a":1}}}`, "owner",
			`{"webhook":{"url":"https://hooks.example.com/in#x","secret":"s","events":["crawl.page","crawl.failed"],"metadata":{"a":1}}}`},
		{"webhook with no events named", `{"webhook":{"url":"https://hooks.example.com/","events":[]}}`, "owner", `{"webhook":{"url":"https://hooks.example.com/"}}`},
	} {
		payload := decode(t, tc.payload)
		payload["url"] = " https://Docs.Example.com#top "
		root, got, refusal := ReadOptions(payload, tc.user, "crw_1", PublicAddress("hub.example.com"))
		if refusal != nil || root.String() != "https://docs.example.com/" {
			t.Errorf("%s: %v %v", tc.name, root, refusal)
			continue
		}
		want := decode(t, plain)
		for k, v := range decode(t, tc.changed) {
			if want[k] = v; v == nil {
				delete(want, k)
			}
		}
		if have := decode(t, encode(t, got)); !reflect.DeepEqual(have, want) {
			t.Errorf("%s:\n got %v\nwant %v", tc.name, have, want)
		}
	}
}

func TestReadOptionsRefusals(t *testing.T) {
	for _, tc := range []struct{ payload, code, message string }{
		{`{}`, "invalid_url", "non-empty https://"},
		{`{"url":7}`, "invalid_url", "non-empty https://"},
		{`{"url":"nonsense"}`, "invalid_url", "invalid URL: nonsense"},
		{`{"url":"http://docs.example.com/"}`, "invalid_url", "https://"},
		{`{"url":"https://user:pw@docs.example.com/"}`, "invalid_url", ""},
		{`{"url":"https://hub.example.com/"}`, "invalid_url", ""},
		{`{"url":"https://10.0.0.1/"}`, "invalid_url", ""},
		{`{"url":"https://docs.example.com/","cookies":"a=b"}`, "session_cookies_not_supported", "cookies"},
		{`{"url":"https://docs.example.com/","includePaths":"/a"}`, "invalid_pattern", "includePaths must be an array"},
		{`{"url":"https://docs.example.com/","excludePaths":["("]}`, "invalid_pattern", "excludePaths[0]"},
		{`{"url":"https://docs.example.com/","collectionId":"two words"}`, "invalid_collection_id", ""},
		{`{"url":"https://docs.example.com/","webhook":{}}`, "invalid_webhook_url", ""},
		{`{"url":"https://docs.example.com/","webhook":{"url":"https://127.0.0.1/"}}`, "invalid_webhook_url", ""},
		{`{"url":"https://docs.example.com/","webhook":{"url":"https://hooks.example.com/","events":["crawl.page","crawl.pages"]}}`, "invalid_webhook_events",
			`crawl.started, crawl.page, crawl.completed, crawl.failed; got "crawl.pages"`},
		{`{"url":"https://docs.example.com/","webhook":{"url":"https://hooks.example.com/","events":"all"}}`, "invalid_webhook_events", `got "all"`},
	} {
		_, _, refusal := ReadOptions(decode(t, tc.payload), "owner", "crw_1", PublicAddress("hub.example.com"))
		if refusal == nil || refusal.Status != 400 || refusal.Code != tc.code || !strings.Contains(refusal.Message, tc.message) {
			t.Errorf("%s: %+v", tc.payload, refusal)
		}
	}
}

func TestStoredOptionsHideTheSecret(t *testing.T) {
	o := Options{Limit: 5, Webhook: &Webhook{URL: "https://hooks.example.com/", Secret: "s3cret", Events: []string{Page}}}
	if got := encode(t, StoredOptions(o)); strings.Contains(got, "s3cret") || !strings.Contains(got, `"webhook":{"url":"https://hooks.example.com/","events":["crawl.page"],"hasSecret":true}`) || !strings.Contains(got, `"limit":5`) {
		t.Errorf("with a secret: %s", got)
	}
	o.Webhook.Secret = ""
	if got := encode(t, StoredOptions(o)); strings.Contains(got, "hasSecret") {
		t.Errorf("without a secret: %s", got)
	}
}

func TestDeliver(t *testing.T) {
	hook := Webhook{URL: "https://hooks.example.com/", Events: []string{Page}, Metadata: json.RawMessage(`{"b":1,"a":12345678901234567890}`)}
	if Deliver(hook, Started, "crw_1", nil, 1) != nil {
		t.Error("sent an event nobody asked for")
	}
	d := Deliver(hook, Page, "crw_1", json.RawMessage(`{"title":"a <b> & c"}`), 1700000000)
	body := `{"event":"crawl.page","crawlId":"crw_1","timestamp":1700000000,"metadata":{"b":1,"a":12345678901234567890},"data":{"title":"a <b> & c"}}`
	if d == nil || d.Body != body || d.Signed != "1700000000."+body || d.Headers["X-EdgeFetch-Event"] != Page || d.Headers["X-EdgeFetch-Timestamp"] != "1700000000" {
		t.Errorf("delivery: %+v", d)
	}
	hook.Events, hook.Metadata = nil, nil
	if d := Deliver(hook, "agent.completed", "agt_1", json.RawMessage(`{}`), 5); d == nil || strings.Contains(d.Body, "metadata") {
		t.Errorf("all events: %+v", d)
	}
}

func TestSettle(t *testing.T) {
	const now = 100 * 60_000
	at := int64(5)
	for _, tc := range []struct {
		name   string
		record Record
		stored Stored
		status string
		counts Counts
		ended  bool
		finish int64
	}{
		{"still going", Record{Status: "running", Limit: 10, UpdatedAt: now - 1000, Counts: Counts{4, 2, 0}}, Stored{Fetched: 3}, "running", Counts{4, 3, 0}, false, 0},
		{"stored pages show it is alive", Record{Status: "running", Limit: 10, UpdatedAt: 0}, Stored{1, 0, now - 1000}, "running", Counts{1, 1, 0}, false, 0},
		{"read all it may", Record{Status: "running", Limit: 3, UpdatedAt: now}, Stored{2, 1, now - 7}, "completed", Counts{3, 2, 1}, true, now - 7},
		{"stopped with pages", Record{Status: "running", Limit: 10, UpdatedAt: 1, Counts: Counts{9, 2, 0}}, Stored{}, "completed", Counts{9, 2, 0}, true, now},
		{"stopped without pages", Record{Status: "queued", Limit: 10, UpdatedAt: 1, Counts: Counts{1, 0, 0}}, Stored{}, "failed", Counts{1, 0, 0}, true, now},
		{"only failed pages", Record{Status: "running", Limit: 2, UpdatedAt: now}, Stored{Failed: 2}, "failed", Counts{2, 0, 2}, true, now},
		{"keeps when it finished", Record{Status: "running", Limit: 1, UpdatedAt: now, FinishedAt: &at}, Stored{Fetched: 1}, "completed", Counts{1, 1, 0}, true, 5},
		{"no limit stored", Record{Status: "running", UpdatedAt: now}, Stored{Fetched: 24}, "running", Counts{24, 24, 0}, false, 0},
		{"cancelled stays", Record{Status: "cancelled", Limit: 1, UpdatedAt: 1}, Stored{Fetched: 1}, "cancelled", Counts{1, 1, 0}, false, 0},
	} {
		got, ended := Settle(tc.record, tc.stored, now)
		finish := int64(0)
		if got.FinishedAt != nil {
			finish = *got.FinishedAt
		}
		if got.Status != tc.status || got.Counts != tc.counts || ended != tc.ended || finish != tc.finish {
			t.Errorf("%s: %+v, ended %v, finished %d", tc.name, got, ended, finish)
		}
	}
}

func TestStatusReply(t *testing.T) {
	r := Record{ID: "crw_1", UserID: "gh_1", Private: true, CollectionID: "private:gh_1:docs", Status: "running"}
	for _, tc := range []struct {
		offset, limit, stored, from, count int
		next                               any
	}{{0, 0, 30, 0, 25, 25}, {25, 0, 30, 25, 25, nil}, {-3, 500, 51, 0, 50, 50}, {0, -1, 2, 0, 1, 1}, {90, 10, 3, 90, 10, nil}} {
		from, count := PageRange(tc.offset, tc.limit)
		out := StatusReply(r, from, count, tc.stored)
		if from != tc.from || count != tc.count || out["nextOffset"] != tc.next || out["hasMore"] != (tc.next != nil) {
			t.Errorf("%+v: %d %d %v", tc, from, count, out)
		}
		if out["collectionId"] != "docs" || out["visibility"] != "private" {
			t.Errorf("reply: %v", out)
		}
	}
}

func TestPreview(t *testing.T) {
	for _, tc := range []struct{ url, prompt, want string }{
		{"https://docs.example.com/", "", `{"url":"https://docs.example.com/","limit":25,"maxDiscoveryDepth":2,"allowSubdomains":false,"crawlEntireDomain":true,"sitemap":"include"}`},
		{"https://docs.example.com/guide#x", "up to 9999 pages, levels: 9", `{"url":"https://docs.example.com/guide","limit":200,"maxDiscoveryDepth":8,"allowSubdomains":false,"crawlEntireDomain":false,"sitemap":"include"}`},
		{"https://docs.example.com/", "only /docs and /api skip /admin limit 10 depth 3 allow subdomains sitemap only",
			`{"url":"https://docs.example.com/","limit":10,"maxDiscoveryDepth":3,"allowSubdomains":true,"crawlEntireDomain":false,"sitemap":"only","includePaths":["/docs","/api"],"excludePaths":["/admin"]}`},
		{"https://docs.example.com/", "Include /brand, /vendor or /docs and ignore sitemaps. No subdomains, do not include subdomains",
			`{"url":"https://docs.example.com/","limit":25,"maxDiscoveryDepth":2,"allowSubdomains":false,"crawlEntireDomain":false,"sitemap":"skip","includePaths":["/brand","/vendor","/docs"]}`},
	} {
		out, refusal := Preview(map[string]any{"url": tc.url, "prompt": tc.prompt, "limit": 3.0}, PublicAddress(""))
		if refusal != nil || out["ok"] != true || out["success"] != true || !reflect.DeepEqual(decode(t, encode(t, out["data"])), decode(t, tc.want)) {
			t.Errorf("%q: %s %v", tc.prompt, encode(t, out), refusal)
		}
	}
	if _, refusal := Preview(map[string]any{"url": "http://bad"}, PublicAddress("")); refusal == nil || refusal.Code != "invalid_url" {
		t.Errorf("a bad address: %v", refusal)
	}
}

func TestReadBatch(t *testing.T) {
	many := strings.Repeat(`"https://a.example.com/",`, maxBatchURLs) + `"https://a.example.com/"`
	for _, tc := range []struct{ payload, user, code, want string }{
		{`{}`, "", "missing_urls", ""},
		{`{"urls":"https://a.example.com/"}`, "", "missing_urls", ""},
		{`{"urls":[]}`, "", "missing_urls", ""},
		{`{"urls":[` + many + `]}`, "", "too_many_urls", ""},
		{`{"urls":["https://a.example.com/"],"cookies":"a=b"}`, "", "session_cookies_not_supported", ""},
		{`{"urls":["https://a.example.com/","http://127.0.0.1/"]}`, "", "invalid_url", ""},
		{`{"urls":["https://a.example.com/"],"ignoreInvalidURLs":"true"}`, "", "invalid_request", ""},
		{`{"urls":["https://A.example.com#x",5],"ignoreInvalidURLs":true,"maxConcurrency":"99","sync":true,"interact":[],"sessionId":"s","formats":["markdown"]}`, "owner", "",
			`{"urls":["https://a.example.com/"],"invalid":[{"url":"5","error":"url must be a non-empty https:// string"}],"concurrency":8,"private":false,"item":{"formats":["markdown"]}}`},
		{`{"urls":["https://a.example.com/"]}`, "gh_1", "", `{"urls":["https://a.example.com/"],"invalid":[],"concurrency":4,"private":true,"item":{}}`},
	} {
		b, refusal := ReadBatch(decode(t, tc.payload), tc.user, PublicAddress(""))
		if tc.code != "" {
			if refusal == nil || refusal.Code != tc.code {
				t.Errorf("%.80s: %+v", tc.payload, refusal)
			}
			continue
		}
		if refusal != nil || !reflect.DeepEqual(decode(t, encode(t, b)), decode(t, tc.want)) {
			t.Errorf("%s:\n got %s %v\nwant %s", tc.payload, encode(t, b), refusal, tc.want)
		}
	}
}

func TestProblem(t *testing.T) {
	for _, tc := range []struct {
		status int
		reply  string
		want   string
	}{
		{200, `{"ok":true}`, ""}, {200, `{}`, ""}, {200, `{"ok":false,"error":"soft"}`, "soft"}, {502, `{}`, "HTTP 502"},
		{403, `{"error":"waf","message":"Blocked"}`, "Blocked"}, {403, `{"error":"waf","message":"","problem":"p"}`, "p"},
	} {
		if got := Problem(tc.status, decode(t, tc.reply)); got != tc.want {
			t.Errorf("%d %s: %q", tc.status, tc.reply, got)
		}
	}
}

func TestRefuseJob(t *testing.T) {
	if RefuseJob("crawl", false, MemberJobsAtOnce-1) != nil {
		t.Error("refused a job within the limits")
	}
	for _, r := range []struct {
		over    bool
		running int
	}{{true, 0}, {false, MemberJobsAtOnce}} {
		if got := RefuseJob("crawl", r.over, r.running); got == nil || got.Status != 429 || got.Code != "rate_limited" {
			t.Errorf("%+v: %+v", r, got)
		}
	}
}

func TestJobsToDrop(t *testing.T) {
	const now = 100 * keepJobsMs
	var jobs []KeptJob
	add := func(user string, n int, at int64) {
		for i := range n {
			jobs = append(jobs, KeptJob{fmt.Sprintf("%s-%d", user, i), user, at + int64(i)})
		}
	}
	check := func(name string, want ...string) {
		t.Helper()
		if got := JobsToDrop(jobs, now); !reflect.DeepEqual(got, append([]string{}, want...)) {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
		jobs = nil
	}
	add("owner", 2, now-keepJobsMs-1)
	check("a day old", "owner-0", "owner-1")
	add("gh_1", maxMemberJobs+2, now-1000)
	add("gh_2", 1, now-5000)
	check("a member's own oldest go first", "gh_1-0", "gh_1-1")
	add("gh_2", 1, now-5000)
	add("owner", maxKeptJobs, now-1000)
	check("who has the most loses one", "owner-0")
}

func TestProgressAdd(t *testing.T) {
	read := func(status int, reply string, pages int) Answer {
		a := Answer{Status: status, Pages: pages}
		if err := json.Unmarshal([]byte(reply), &a.Reply); err != nil {
			t.Fatal(err)
		}
		return a
	}
	start := Progress{Counts: Counts{Discovered: 1}}
	one, problem, _ := start.Add(read(200, `{"ok":true,"total":7,"errors":[{"url":"https://example.com/b","status":500}],"trace":[{"url":"a"}]}`, 2))
	if problem != "" || one.Done || one.Counts != (Counts{Discovered: 7, Fetched: 2, Failed: 1}) || len(one.Trace) != 1 {
		t.Fatalf("after one step: %+v, %q", one, problem)
	}
	two, _, _ := one.Add(read(200, `{"ok":true,"done":true,"total":3}`, 1))
	if !two.Done || two.Counts != (Counts{Discovered: 7, Fetched: 3, Failed: 1}) {
		t.Errorf("after the last step: %+v", two)
	}
	one.Trace = make([]map[string]any, maxTraceSteps)
	if long, _, _ := one.Add(read(200, `{"ok":true,"trace":[{"url":"b"}]}`, 1)); len(long.Trace) != maxTraceSteps {
		t.Errorf("a trace of %d steps was kept", len(long.Trace))
	}
	for _, c := range []struct {
		answer   Answer
		problem  string
		mayRetry bool
	}{
		{read(503, `{"error":"no_agent_connected"}`, 0), "no_agent_connected", true},
		{read(429, `{"message":"Too many requests."}`, 0), "Too many requests.", true},
		{read(400, `{"error":"invalid_url","message":"Bad address."}`, 0), "Bad address.", false},
		{read(200, `{}`, 0), "HTTP 200", false},
	} {
		after, problem, mayRetry := two.Add(c.answer)
		if problem != c.problem || mayRetry != c.mayRetry || after.Counts != two.Counts {
			t.Errorf("Add(%+v) = %+v, %q, %v", c.answer, after, problem, mayRetry)
		}
	}
}

func TestEndEvent(t *testing.T) {
	counts := Counts{Discovered: 3, Fetched: 2, Failed: 1}
	event, data := EndEvent("https://example.com/", "private:owner:notes", "owner", counts, "")
	if event != Completed || data["collectionId"] != "notes" || data["fetchedCount"] != 2 {
		t.Errorf("a finished crawl: %s %v", event, data)
	}
	event, data = EndEvent("https://example.com/", "notes", "owner", counts, "The crawl was stopped.")
	if event != Failed || data["error"] != "The crawl was stopped." || data["collectionId"] != nil {
		t.Errorf("a failed crawl: %s %v", event, data)
	}
}

func TestStatusReplyAvoidsSignedOverflow(t *testing.T) {
	reply := StatusReply(Record{ID: "crw_1", UserID: "owner", Status: "completed"}, math.MaxInt-5, 25, 10)
	if reply["hasMore"] != false || reply["nextOffset"] != nil {
		t.Fatalf("near-MaxInt offset wrapped: hasMore=%v nextOffset=%v", reply["hasMore"], reply["nextOffset"])
	}
}

func TestCrawlJobHelpersAndBatchFormatting(t *testing.T) {
	if got := FormatCrawlID("12345678-1234-1234-1234-1234567890ab"); got != "crw_123456781234123412341234" {
		t.Fatalf("FormatCrawlID=%q", got)
	}
	sha := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	prep, err := PrepareStoredPage(StoredPageInput{UserID: "gh_1", MetaTitle: "Fallback", ContentSHA256: sha, PipelineVersion: 51})
	if err != nil || !prep.IsPrivate || prep.Title != "Fallback" || prep.InlineMaxChars != InlineMarkdownMaxChars || prep.PreviewMaxChars != WebhookPreviewMaxChars || prep.IndexOwner != "gh_1" {
		t.Fatalf("prep=%+v err=%v", prep, err)
	}
	if b := StepBudget(500, true, 0); !b.Stop || b.Error != "The crawl was stopped." {
		t.Fatalf("StepBudget timeout 0 fetched=%+v", b)
	}
	if b := StepBudget(500, true, 2); !b.Stop || b.Error != "" {
		t.Fatalf("StepBudget timeout 2 fetched=%+v", b)
	}
	if b := StepBudget(60_000, false, 0); b.Stop || b.StepSeconds != StepSeconds {
		t.Fatalf("StepBudget full=%+v", b)
	}
	opts := ParseStoredOptions(`{"visibility":"private","collectionId":"c1","limit":10,"maxDepth":1,"trace":[{"step":"a"}],"errorStatus":503}`, "owner")
	if !opts.Private || opts.AllowedKeyPrefix != "private/owner/" || opts.Limit != 10 || opts.MaxDepth == nil || *opts.MaxDepth != 1 || len(opts.Trace) != 1 || opts.ErrorStatus == nil || *opts.ErrorStatus != 503 {
		t.Fatalf("opts=%+v", opts)
	}
	md1 := 1
	stEcho := StatusReply(Record{ID: "crw_echo", UserID: "owner", Status: "completed", Limit: 2, MaxDepth: &md1}, 0, 25, 1)
	if stEcho["limit"] != 2 || stEcho["maxDepth"] != 1 {
		t.Fatalf("StatusReply must echo crawl limit=2 and maxDepth=1; got %+v", stEcho)
	}
	if _, hasPageLimit := stEcho["pageLimit"]; hasPageLimit {
		t.Fatalf("StatusReply must not emit pageLimit; got %+v", stEcho)
	}
	if _, hasRPS := stEcho["resultPageSize"]; hasRPS {
		t.Fatalf("StatusReply must omit resultPageSize when hasMore=false; got %+v", stEcho)
	}
	stMore := StatusReply(Record{ID: "crw_more", UserID: "owner", Status: "completed", Limit: 50, MaxDepth: &md1}, 0, 25, 30)
	if stMore["limit"] != 50 || stMore["hasMore"] != true || stMore["nextOffset"] != 25 || stMore["resultPageSize"] != 25 {
		t.Fatalf("StatusReply with hasMore=true must emit resultPageSize=25; got %+v", stMore)
	}
	md0 := 0
	stZero := StatusReply(Record{ID: "crw_zero", UserID: "owner", Status: "completed", Limit: 1, MaxDepth: &md0}, 0, 25, 1)
	if stZero["limit"] != 1 || stZero["maxDepth"] != 0 {
		t.Fatalf("StatusReply must echo maxDepth=0; got %+v", stZero)
	}
	if off, lim := ParseRangeQuery("5", "10", nil, nil); off != 5 || lim != 10 {
		t.Fatalf("ParseRangeQuery=%d,%d", off, lim)
	}
	if off, lim := ParseRangeQuery("3000000000", "3000000000", nil, nil); off != math.MaxInt32 || lim != maxStatusPages {
		t.Fatalf("ParseRangeQuery 3e9=%d,%d", off, lim)
	}
	big := 1e20
	if off, lim := ParseRangeQuery("", "", &big, &big); off != math.MaxInt32 || lim != maxStatusPages {
		t.Fatalf("ParseRangeQuery 1e20=%d,%d", off, lim)
	}
	if off, lim := ParseRangeQuery("-3000000000", "-5", nil, nil); off != 0 || lim != 1 {
		t.Fatalf("ParseRangeQuery negative=%d,%d", off, lim)
	}
	if p := SmallCrawlPollStep("completed", 250, 1000); !p.Terminal {
		t.Fatalf("poll completed=%+v", p)
	}
	if p := SmallCrawlPollStep("running", 0, 5000); p.Terminal || p.GiveUp || p.SleepMs != 250 || p.NextDelayMs != 500 {
		t.Fatalf("poll running=%+v", p)
	}
	st503 := 503
	code, body := FormatStartReply("crw_1", "https://hub.test", "col", &FinishedOutcome{Status: "failed", FetchedCount: 0, HTTPStatus: &st503, Error: "down"})
	if code != 503 || body["error"] != "crawl_failed" || body["url"] != "https://hub.test/v1/crawl/crw_1" {
		t.Fatalf("start reply=%d %+v", code, body)
	}
	act := ReadMCPAction(map[string]any{"crawlId": " crw_9 ", "cancel": true, "offset": float64(4), "limit": float64(12)})
	if act.ExistingID != "crw_9" || !act.Cancel || act.Offset != 4 || act.Limit == nil || *act.Limit != 12 {
		t.Fatalf("act=%+v", act)
	}
	if !ShouldWaitSync(false, SmallCrawlSyncLimit) || ShouldWaitSync(true, 1) {
		t.Fatalf("ShouldWaitSync mismatch")
	}
	if qCode, qBody := FormatMCPQueued("crw_1", "col", "private"); qCode != 202 || qBody["visibility"] != "private" || qBody["pollHint"] == nil {
		t.Fatalf("queued=%d %+v", qCode, qBody)
	}
	if sCode, isFail := FormatMCPSyncStatus("failed", 0, &st503); sCode != 503 || !isFail {
		t.Fatalf("syncStatus=%d %v", sCode, isFail)
	}
	if got := FormatBatchID("12345678-1234-1234-1234-1234567890ab"); got != "bch_123456781234123412341234" {
		t.Fatalf("FormatBatchID=%q", got)
	}
	rec := NewBatchRecord("bch_1", "owner", Batch{URLs: []string{"https://a.test"}, Private: true}, 1000)
	if rec.Visibility != "private" || rec.ExpiresAt != 1000+keepJobsMs || rec.Total != 1 {
		t.Fatalf("rec=%+v", rec)
	}
	if CancelBatchStatus("scraping") != "cancelled" || CancelBatchStatus("completed") != "completed" {
		t.Fatal("CancelBatchStatus mismatch")
	}
	stRep := FormatBatchReply(BatchReplyInput{Action: "status", Found: true, ID: "bch_1", Visibility: "private", Status: "completed"})
	if stRep.HTTPStatus != 200 || !stRep.IsPrivate || !stRep.IncludeData || stRep.Body["visibility"] != nil {
		t.Fatalf("stRep=%+v", stRep)
	}
	cancelMissing := FormatBatchReply(BatchReplyInput{Action: "cancel", Found: false, ID: "bch_missing"})
	if cancelMissing.HTTPStatus != 404 || cancelMissing.Body["ok"] != false || cancelMissing.Body["error"] != "batch_not_found" {
		t.Fatalf("cancelMissing=%+v", cancelMissing)
	}
	if _, hasStatus := cancelMissing.Body["status"]; hasStatus {
		t.Fatalf("cancelMissing must not include status field: %+v", cancelMissing.Body)
	}
	cancelScraping := FormatBatchReply(BatchReplyInput{Action: "cancel", Found: true, ID: "bch_1", Status: "scraping"})
	if cancelScraping.HTTPStatus != 200 || cancelScraping.NextJobStatus != "cancelled" || cancelScraping.Body["status"] != "cancelled" {
		t.Fatalf("cancelScraping=%+v", cancelScraping)
	}
	cancelDone := FormatBatchReply(BatchReplyInput{Action: "cancel", Found: true, ID: "bch_1", Status: "completed"})
	if cancelDone.HTTPStatus != 200 || cancelDone.NextJobStatus != "completed" || cancelDone.Body["status"] != "completed" {
		t.Fatalf("cancelDone=%+v", cancelDone)
	}
	longUTF8Event := strings.Repeat("a", 77) + "😀tail"
	refusal := unknownEvent(longUTF8Event)
	if refusal == nil || !utf8.ValidString(refusal.Message) {
		t.Fatalf("unknownEvent returned invalid UTF-8 message: %+v", refusal)
	}
	if strings.Contains(refusal.Message, "tail") {
		t.Fatalf("unknownEvent did not truncate long input: %q", refusal.Message)
	}
}

func TestTargetBlockedInfoAndRefusalBody(t *testing.T) {
	for _, tc := range []struct {
		raw, self, wantClass string
	}{
		{"https://127.0.0.1/secret", "", "loopback"},
		{"https://10.0.0.1/", "", "private"},
		{"https://169.254.169.254/latest/meta-data/", "", "link_local"},
		{"https://100.64.0.1/", "", "cgnat"},
		{"https://hub.example.com/", "hub.example.com", "self"},
		{"https://printer.local/", "", "non_public"},
	} {
		_, _, refusal := ReadOptions(map[string]any{"url": tc.raw}, "owner", "crw_1", PublicAddress(tc.self))
		if refusal == nil {
			t.Fatalf("%s: expected refusal", tc.raw)
		}
		blk := TargetBlockedInfo(tc.raw, tc.self)
		if blk["phase"] != "target" || blk["addressClass"] != tc.wantClass {
			t.Errorf("%s: blocked=%+v, want phase=target addressClass=%q", tc.raw, blk, tc.wantClass)
		}
	}

	b, refusal := ReadBatch(map[string]any{
		"urls":              []any{"https://a.example.com/", "https://169.254.169.254/latest/meta-data/"},
		"ignoreInvalidURLs": true,
	}, "owner", PublicAddress(""))
	if refusal != nil || len(b.Invalid) != 1 {
		t.Fatalf("unexpected batch result: b=%+v refusal=%+v", b, refusal)
	}
	blk, _ := b.Invalid[0]["blocked"].(map[string]any)
	if blk["phase"] != "target" || blk["addressClass"] != "link_local" {
		t.Fatalf("expected target/link_local on ignored batch SSRF URL, got %+v", b.Invalid[0])
	}
}
