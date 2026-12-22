package otlp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

func TestFetchSpans(t *testing.T) {
	end := time.UnixMilli(1_700_000_000_000)
	spans := FetchSpans([]json.RawMessage{
		json.RawMessage(`{"url":"https://ex.example/a","kind":" Scrape ","status":200,"outcome":"ok","durationMs":120,"rendered":true,"blockedTrackers":3,
			"timing":{"dnsMs":1,"connectMs":2,"tlsMs":3,"ttfbMs":4,"reused":true,"proto":"h2"},
			"trace":[{"step":"robots_bypass","host":"A.example"},{"step":"robots_bypass","host":"a.example"},{"step":"fetch","host":"b.example"}]}`),
		json.RawMessage(`{"url":"https://ex.example/b","status":403,"outcome":"stop","problem":"HTTP 403\nat https://h.example/?key=CANARY","waf":{"vendor":"cloudflare"},"kind":"bad kind!"}`),
		json.RawMessage(`{"status":422,"outcome":"stop","expectedMiss":true}`),
		json.RawMessage(`{"url":["wrong"],"status":"wrong","outcome":"gone","trace":7}`),
		json.RawMessage(`{"status":404,"outcome":"error"}`),
	}, "site-1", end)
	if len(spans) != 5 {
		t.Fatalf("got %d spans", len(spans))
	}
	first := spans[0]
	if first.Name != "edgefetch.fetch.scrape" || !first.StatusOK || end.Sub(first.Start) != 120*time.Millisecond {
		t.Errorf("first = %+v", first)
	}
	for key, want := range map[string]any{
		"crawler.via": "site-1", "browser.blocked_trackers": 3, "net.tls_ms": 3, "net.conn_reused": true, "network.protocol.name": "h2",
		"edgefetch.robots.bypassed": true, "edgefetch.robots.bypass_host": "a.example",
	} {
		if first.Attributes[key] != want {
			t.Errorf("%s = %v, want %v", key, first.Attributes[key], want)
		}
	}
	blocked := spans[1]
	if blocked.StatusOK || blocked.Name != "edgefetch.fetch.page" || blocked.Attributes["edgefetch.waf.vendor"] != "cloudflare" {
		t.Errorf("blocked = %+v", blocked)
	}
	if problem := blocked.Attributes["crawler.problem"].(string); !strings.HasPrefix(problem, "HTTP 403 at https://h.example/") || strings.Contains(problem, "CANARY") {
		t.Errorf("problem = %q", problem)
	}
	if miss := spans[2]; !miss.StatusOK || miss.Attributes["crawler.outcome"] != "not_found" || miss.Attributes["edgefetch.expected_miss"] != true {
		t.Errorf("miss = %+v", miss)
	}
	if odd := spans[3]; !odd.StatusOK || odd.Attributes["http.response.status_code"] != 0 || odd.Attributes["url.full"] != "" {
		t.Errorf("odd = %+v", odd)
	}
	if !spans[4].StatusOK {
		t.Error("a plain 404 is an answer, not a failure")
	}
	many := make([]json.RawMessage, 100)
	for i := range many {
		many[i] = json.RawMessage(`{"status":200,"outcome":"ok"}`)
	}
	if got := FetchSpans(many, "x", end); len(got) != MaxFetchSpans {
		t.Errorf("got %d spans", len(got))
	}
}

func TestFetchSpansSkipsNonObjectsAndClampsZeroEndTime(t *testing.T) {
	spans := FetchSpans([]json.RawMessage{
		json.RawMessage(`null`),
		json.RawMessage(`42`),
		json.RawMessage(`"str"`),
		json.RawMessage(`[1,2]`),
		json.RawMessage(`{"url":"https://ok.example/","status":200,"outcome":"ok","durationMs":25}`),
	}, "site-1", time.UnixMilli(0))
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want 1 (non-object entries must be skipped): %+v", len(spans), spans)
	}
	if spans[0].Attributes["url.full"] != "https://ok.example/" {
		t.Errorf("url.full = %v", spans[0].Attributes["url.full"])
	}
	if spans[0].Start.Before(time.Unix(0, 0)) || spans[0].End.Before(time.Unix(0, 0)) {
		t.Errorf("timestamps before unix epoch: start=%v end=%v", spans[0].Start, spans[0].End)
	}
}

func TestFetchSpansWorkdayExpectedMiss(t *testing.T) {
	cxsBody := `{"errorCode":"S17","errorCaseId":"case-9","httpStatus":422}`
	wafBody := `<html><title>Access denied</title></html>`
	cxsMiss := jobs.IsWorkdayDefinitiveMiss("workday-board", 422, "application/json", cxsBody)
	wafMiss := jobs.IsWorkdayDefinitiveMiss("workday-board", 422, "text/html", wafBody)
	if !cxsMiss || wafMiss {
		t.Fatalf("IsWorkdayDefinitiveMiss: cxs=%v waf=%v, want true/false", cxsMiss, wafMiss)
	}
	missRaw, _ := json.Marshal(map[string]any{
		"url": "https://synthco.wd5.myworkdayjobs.com/wday/cxs/synthco/External/jobs", "status": 422, "outcome": "error", "expectedMiss": cxsMiss,
	})
	wafRaw, _ := json.Marshal(map[string]any{
		"url": "https://synthco.wd5.myworkdayjobs.com/wday/cxs/synthco/Careers/jobs", "status": 422, "outcome": "error", "expectedMiss": wafMiss,
	})
	spans := FetchSpans([]json.RawMessage{missRaw, wafRaw}, "site-1", time.UnixMilli(1_700_000_000_000))
	if len(spans) != 2 {
		t.Fatalf("got %d spans, want 2", len(spans))
	}
	if !spans[0].StatusOK || spans[0].Attributes["crawler.outcome"] != "not_found" || spans[0].Attributes["edgefetch.expected_miss"] != true {
		t.Errorf("workday CXS miss span = %+v", spans[0])
	}
	if spans[1].StatusOK || spans[1].Attributes["crawler.outcome"] != "error" || spans[1].Attributes["edgefetch.expected_miss"] != nil {
		t.Errorf("workday WAF 422 span = %+v", spans[1])
	}
}

func TestFetchSpansWrongNumericTypesAndRedaction(t *testing.T) {
	end := time.UnixMilli(1_700_000_000_000)
	spans := FetchSpans([]json.RawMessage{
		json.RawMessage(`{"url":"https://user:CANARY_USER@ex.example/p?api_key=CANARY_Q#frag","status":200,"outcome":"ok","durationMs":"x","blockedTrackers":"bad","timing":{"ttfbMs":250}}`),
		json.RawMessage(`{"url":"https://ex.example/c","status":200,"outcome":"ok","durationMs":true,"blockedTrackers":false,"timing":{"ttfbMs":80}}`),
		json.RawMessage(`{"url":"https://ex.example/d","status":200,"outcome":"ok","durationMs":null,"blockedTrackers":null,"timing":{"ttfbMs":140}}`),
	}, "site-1", end)
	if len(spans) != 3 {
		t.Fatalf("got %d spans, want 3", len(spans))
	}
	if spans[0].Attributes["url.full"] != "https://ex.example/p" {
		t.Errorf("url.full was not redacted in FetchSpans: %v", spans[0].Attributes["url.full"])
	}
	if got := end.Sub(spans[0].Start); got != 250*time.Millisecond {
		t.Errorf("string durationMs did not fall back to ttfbMs: got %v, want 250ms", got)
	}
	if got := end.Sub(spans[1].Start); got != 80*time.Millisecond {
		t.Errorf("bool durationMs did not fall back to ttfbMs: got %v, want 80ms", got)
	}
	if got := end.Sub(spans[2].Start); got != 140*time.Millisecond {
		t.Errorf("null durationMs did not fall back to ttfbMs: got %v, want 140ms", got)
	}
	if _, exists := spans[0].Attributes["browser.blocked_trackers"]; exists {
		t.Errorf("string blockedTrackers emitted bogus attribute: %v", spans[0].Attributes["browser.blocked_trackers"])
	}
	if _, exists := spans[1].Attributes["browser.blocked_trackers"]; exists {
		t.Errorf("bool blockedTrackers emitted bogus attribute: %v", spans[1].Attributes["browser.blocked_trackers"])
	}
	if _, exists := spans[2].Attributes["browser.blocked_trackers"]; exists {
		t.Errorf("null blockedTrackers emitted bogus attribute: %v", spans[2].Attributes["browser.blocked_trackers"])
	}
}

func TestAudienceOf(t *testing.T) {
	request := func(status int, path string) Span {
		return Span{Name: "edgefetch.http", Kind: 2, Attributes: map[string]any{"http.response.status_code": status, "url.path": path}}
	}
	named := func(name, key, value string) Span { return Span{Name: name, Attributes: map[string]any{key: value}} }
	for name, tc := range map[string]struct {
		spans []Span
		want  Audience
	}{
		"cron job":               {[]Span{{Name: "cron"}}, Authenticated},
		"public page":            {[]Span{request(200, "/openapi.json")}, PublicUnauth},
		"refused scrape":         {[]Span{request(401, "/v1/scrape"), {Name: "edgefetch.scrape"}}, UnauthRejected},
		"scrape":                 {[]Span{request(502, "/v1/scrape"), {Name: "edgefetch.scrape"}}, Authenticated},
		"admin call":             {[]Span{request(200, "/admin/api/keys")}, Authenticated},
		"failed admin login":     {[]Span{request(401, "/admin/login"), {Name: "edgefetch.admin.login"}}, SecurityAudit},
		"admin without session":  {[]Span{request(200, "/admin"), named("edgefetch.admin.page", "admin.outcome", "unauthorized")}, SecurityAudit},
		"token given":            {[]Span{request(200, "/oauth/token"), {Name: "edgefetch.oauth.token"}}, Authenticated},
		"token refused":          {[]Span{request(400, "/oauth/token"), {Name: "edgefetch.oauth.token"}}, SecurityAudit},
		"stolen refresh token":   {[]Span{request(400, "/oauth/token"), named("edgefetch.oauth.refresh", "oauth.outcome", "replay_detected")}, Authenticated},
		"consent not given yet":  {[]Span{request(200, "/oauth/authorize"), {Name: "edgefetch.oauth.authorize"}}, SecurityAudit},
		"outbound work happened": {[]Span{request(401, "/x"), {Name: "anything", Kind: 3}}, Authenticated},
	} {
		if got := AudienceOf(tc.spans); got != tc.want {
			t.Errorf("%s: got %s, want %s", name, got, tc.want)
		}
	}
}

func TestWorkdaySpecFromSourceAndFetchSpansWithMiss(t *testing.T) {
	if got := WorkdaySpecFromSource("scrape:ats:workday-board"); got != "workday-board" {
		t.Fatalf("WorkdaySpecFromSource board = %q", got)
	}
	if got := WorkdaySpecFromSource("mcp:ats:workday-job"); got != "workday-job" {
		t.Fatalf("WorkdaySpecFromSource job = %q", got)
	}
	if got := WorkdaySpecFromSource("scrape:ats:greenhouse"); got != "" {
		t.Fatalf("WorkdaySpecFromSource non-workday = %q", got)
	}
	cxsBody := `{"errorCode":"S17","errorCaseId":"case-9","httpStatus":422}`
	called := 0
	spans := FetchSpans([]json.RawMessage{
		json.RawMessage(`{"url":"https://ok.example/","status":200,"outcome":"ok","body":"ok"}`),
		json.RawMessage(`{"url":"https://wd.example/jobs","status":422,"outcome":"error","contentType":"application/json","body":` + string(mustJSON(t, cxsBody)) + `}`),
		json.RawMessage(`{"url":"https://waf.example/jobs","status":422,"outcome":"error","contentType":"text/html","body":"<html>Access denied</html>"}`),
	}, "site-1", time.UnixMilli(1_700_000_000_000), func(status int, ct, body string) bool {
		called++
		return jobs.IsWorkdayDefinitiveMiss("workday-board", status, ct, body)
	})
	if called != 2 {
		t.Fatalf("isExpectedMiss called %d times, want 2 (skipping outcome=ok)", called)
	}
	if len(spans) != 3 || !spans[1].StatusOK || spans[1].Attributes["crawler.outcome"] != "not_found" || spans[1].Attributes["edgefetch.expected_miss"] != true {
		t.Fatalf("expected workday miss span to be ok/not_found, got %+v", spans)
	}
	if spans[2].StatusOK || spans[2].Attributes["crawler.outcome"] != "error" {
		t.Fatalf("expected WAF 422 to remain error, got %+v", spans[2])
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
