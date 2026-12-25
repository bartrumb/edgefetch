package fetchtool

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRetryAfterSeconds(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for in, want := range map[string]string{
		"":                              "",
		"30":                            "30",
		"Tue, 01 Dec 2026 00:01:00 GMT": "60",
		"Mon, 30 Nov 2026 00:00:00 GMT": "0",
		"soon":                          "",
	} {
		if got := retryAfterSeconds(in, now); got != want {
			t.Errorf("retryAfterSeconds(%q) = %q, want %q", in, got, want)
		}
	}
}

// finish runs Finish on results as a node sends them, with bodies, for a batch of pages whose kind the hub guessed.
func finish(t *testing.T, inline int, summary map[string]any, raw ...string) Reply {
	t.Helper()
	p := Plan{Batch: true, IncludeBody: true, InlineChars: inline}
	results := make([]Result, len(raw))
	for i, r := range raw {
		if err := json.Unmarshal([]byte(r), &results[i]); err != nil {
			t.Fatalf("%s: %v", r, err)
		}
		results[i].BodyLength = len(results[i].Body)
		p.Requests = append(p.Requests, Request{ID: results[i].ID, KindAuto: true})
	}
	return p.Finish(200, results, summary, now)
}

func TestOutcomesForClients(t *testing.T) {
	summary := map[string]any{"total": 8.0, "byOutcome": map[string]any{"error": 1.0, "skip": 4.0, "gone": 2.0, "ok": 1.0}, "byStatus": map[string]any{"200": 4.0}}
	got := finish(t, 100, summary,
		`{"id":"1","url":"https://example.com/big","status":206,"outcome":"error","problem":"body over the limit","truncated":true,"body":"start"}`,
		`{"id":"2","url":"https://example.com/data","status":200,"outcome":"skip","kind":"page","contentType":"application/json","body":"{}"}`,
		`{"id":"3","url":"https://example.com/img","status":200,"outcome":"skip","contentType":"image/png"}`,
		`{"id":"4","url":"https://example.com/old","status":304,"outcome":"skip"}`,
		`{"id":"5","url":"https://example.com/none","status":404,"outcome":"gone"}`,
		`{"id":"6","url":"https://example.com/gone","status":410,"outcome":"gone"}`,
		`{"id":"7","url":"https://example.com/ok","status":200,"outcome":"ok","body":"fine"}`,
		`{"id":"8","url":"https://example.com/feed","status":200,"outcome":"skip","contentType":"application/atom+xml; charset=utf-8","body":"<feed/>"}`,
	)
	for i, want := range []any{"ok", "ok", nil, nil, "not_found", nil, nil, "ok"} {
		if got.Changes[i]["outcome"] != want {
			t.Errorf("result %d: %v, want outcome %v", i+1, got.Changes[i], want)
		}
	}
	if problem, set := got.Changes[0]["problem"]; !set || problem != nil {
		t.Error("a file that is only cut is not a problem")
	}
	if got.Changes[1]["kind"] != "json" {
		t.Errorf("%v", got.Changes[1])
	}
	if p, _ := got.Changes[2]["problem"].(string); !strings.Contains(p, `"image/png" skipped`) {
		t.Errorf("%v", got.Changes[2])
	}
	if got.Changes[3]["problem"] != "HTTP 304 skipped" {
		t.Errorf("%v", got.Changes[3])
	}
	raw, _ := json.Marshal(got.Summary)
	if string(raw) != `{"byOutcome":{"gone":1,"not_found":1,"ok":4,"skip":2},"byStatus":{"200":4},"total":8}` {
		t.Errorf("%s", raw)
	}
}

func TestSkippedKindThatTheCallerChose(t *testing.T) {
	p := Plan{Requests: []Request{{ID: "mcp-1", Kind: "page"}}, IncludeBody: true, InlineChars: 100}
	got := p.Finish(200, []Result{{ID: "mcp-1", Outcome: "skip", Status: 200, ContentType: "application/json", BodyLength: 2}}, nil, now)
	if c := got.Changes[0]; c["outcome"] != nil || c["kind"] != nil || c["problem"] == nil {
		t.Errorf("%v", c)
	}
}

func TestFailuresForClients(t *testing.T) {
	got := finish(t, 100, map[string]any{"byOutcome": map[string]any{"stop": 4.0, "blocked_ssrf": 2.0}},
		`{"url":"https://dead.example/","outcome":"stop","problem":"robots_unreachable: lookup dead.example on 10.0.0.53:53: no such host"}`,
		`{"url":"https://a.example/r","status":403,"outcome":"blocked_ssrf","problem":"dial tcp 169.254.169.254:80: non-public peer blocked","body":"trace","artifact":{"blobSha256":"aa"}}`,
		`{"url":"https://a.example/d","outcome":"blocked_ssrf","blockedReason":"scheme_downgrade"}`,
		`{"url":"https://a.example/p","status":403,"outcome":"stop","body":"Forbidden redirect target: internal address","artifact":{"blobSha256":"aa"}}`,
		`{"url":"https://a.example/e","status":502,"outcome":"stop","body":"<span class=\"x\" id=\"cf-footer-ip\">198.51.100.42</span>"}`,
		`{"url":"https://a.example/l","status":429,"outcome":"stop","retryAfter":"12"}`,
	)
	c := got.Changes
	if c[0]["outcome"] != "dns_not_found" || c[0]["error"] != "dns_not_found" || c[0]["retryable"] != false || strings.Contains(c[0]["problem"].(string), "10.0.0.53") {
		t.Errorf("no such domain: %v", c[0])
	}
	for i, reason := range map[int]string{1: "ssrf", 2: "scheme_downgrade", 3: "ssrf"} {
		if c[i]["outcome"] != "blocked" || c[i]["blocked"].(map[string]any)["reason"] != reason {
			t.Errorf("result %d: %v, want %s", i+1, c[i], reason)
		}
		for _, field := range []string{"body", "artifact", "artifactId"} {
			if v, set := c[i][field]; !set || v != nil {
				t.Errorf("result %d must lose %s: %v", i+1, field, c[i])
			}
		}
	}
	if c[1]["status"] != 0 || c[2]["status"] != nil || c[3]["status"] != 0 {
		t.Errorf("status: %v %v %v", c[1], c[2], c[3])
	}
	if body := c[4]["body"]; body != `<span class="x" id="cf-footer-ip">[redacted]</span>` {
		t.Errorf("address of the node: %v", body)
	}
	if blocked, _ := c[5]["blocked"].(map[string]any); c[5]["rateLimited"] != true || blocked["reason"] != "rate_limited" {
		t.Errorf("rate limit: %v", c[5])
	}
	if by := got.Summary["byOutcome"].(map[string]any); by["dns_not_found"] != 1 || by["blocked"] != 3 || by["stop"] != 2 || by["blocked_ssrf"] != nil {
		t.Errorf("%v", by)
	}
}

func TestHeadersForClients(t *testing.T) {
	got := finish(t, 100, nil,
		`{"status":200,"outcome":"ok","headers":{"x-generator":"Drupal 11","set-cookie":"sid=secret","authorization":"Bearer leak"}}`,
		`{"status":200,"outcome":"ok","headers":{"x-edgefetch-cart-currency":"CAD","content-language":"en-CA"}}`,
		`{"status":200,"outcome":"ok","headers":{"set-cookie":"a=b"}}`,
		`{"status":200,"outcome":"ok","headers":"not an object"}`,
		`{"status":200,"outcome":"ok"}`,
	)
	raw, _ := json.Marshal(got.Changes)
	if string(raw) != `[{"headers":{"x-generator":"Drupal 11"}},{},{"headers":null},{"headers":null},{}]` {
		t.Errorf("%s", raw)
	}
}

func TestPagingForClients(t *testing.T) {
	long := strings.Repeat("x", 120)
	results := []string{
		`{"status":200,"outcome":"ok","body":"` + long + `","artifact":{"blobSha256":"aa"}}`,
		`{"status":200,"outcome":"ok","body":"` + long + `","truncated":true,"artifactSet":{"id":"set:bb","chars":9000}}`,
		`{"status":200,"outcome":"ok","bodyOmitted":true,"artifact":{"blobSha256":"aa"}}`,
		`{"status":200,"outcome":"ok","body":"short","artifact":{"blobSha256":"aa"}}`,
	}
	want := func(c map[string]any, id any, next any, whole any) {
		t.Helper()
		if c["artifactId"] != id || c["nextOffset"] != next || c["bodyOriginalChars"] != whole || (next != nil) != (c["hasMore"] == true) {
			t.Errorf("%v, want artifact %v, next %v of %v", c, id, next, whole)
		}
	}
	c := finish(t, 100, nil, results...).Changes
	want(c[0], "aa", 100, 120)
	want(c[1], "set:bb", 100, 9000)
	want(c[2], "aa", 0, nil)
	want(c[3], "aa", nil, nil)

	// Without bodies the caller has seen nothing, so reading starts at 0.
	views := make([]Result, len(results))
	for i, r := range results {
		_ = json.Unmarshal([]byte(r), &views[i])
		views[i].BodyLength = len(views[i].Body)
	}
	c = Plan{Batch: true, InlineChars: 100}.Finish(200, views, nil, now).Changes
	for i, id := range []string{"aa", "set:bb", "aa", "aa"} {
		want(c[i], id, 0, nil)
		if c[i]["bodyOmitted"] != true {
			t.Errorf("batch item %d expected bodyOmitted=true, got %v", i, c[i])
		}
		if body, set := c[i]["body"]; !set || body != nil || c[i]["truncated"] != nil {
			t.Errorf("%v", c[i])
		}
	}
	emptyBatch := Plan{Batch: true, InlineChars: 100}.Finish(200, []Result{{Status: 200, Outcome: "ok"}}, nil, now).Changes
	if emptyBatch[0]["bodyOmitted"] != true || emptyBatch[0]["hasMore"] != false || emptyBatch[0]["nextCall"] != nil {
		t.Errorf("0-byte batch item expected bodyOmitted=true hasMore=false nextCall=nil, got %v", emptyBatch[0])
	}
}

func TestReplyForOnePage(t *testing.T) {
	for _, tc := range []struct {
		status int
		result Result
		failed bool
		http   int
		fields map[string]any
	}{
		{200, Result{Status: 200, Outcome: "ok"}, false, 200, nil},
		{200, Result{Status: 503, Outcome: "stop"}, false, 200, nil},
		{503, Result{Outcome: "error"}, true, 503, nil},
		{200, Result{Outcome: "stop", Problem: "no such host"}, true, 422, map[string]any{"error": "dns_not_found", "retryable": false}},
		{200, Result{Outcome: "blocked_ssrf"}, true, 403, map[string]any{"outcome": "blocked", "error": "ssrf", "retryable": false}},
	} {
		got := Plan{IncludeBody: true, InlineChars: 100, Notes: map[string]any{"note": 1}}.Finish(tc.status, []Result{tc.result}, nil, now)
		if got.IsError != tc.failed || got.Fields["ok"] != !tc.failed || got.Fields["httpStatus"] != tc.http || got.Fields["note"] != 1 {
			t.Errorf("%+v: %+v", tc.result, got)
		}
		for k, v := range tc.fields {
			if got.Fields[k] != v {
				t.Errorf("%+v: %s = %v, want %v", tc.result, k, got.Fields[k], v)
			}
		}
	}
}

func TestRefusedPagesCount(t *testing.T) {
	p := Plan{Batch: true, Refused: []Refusal{{Index: 1}}}
	got := p.Finish(200, []Result{{Status: 200, Outcome: "ok"}}, map[string]any{"total": 1.0, "byOutcome": map[string]any{"ok": 1.0}}, now)
	if got.Summary["total"] != 2 || got.Summary["byOutcome"].(map[string]any)["blocked"] != 1 {
		t.Errorf("%v", got.Summary)
	}
}

func TestPlanRawFallback(t *testing.T) {
	p := Plan{InlineChars: 5}
	got := p.RawFallback(502, "agent:s1")
	if !got.IsError || got.Fields["via"] != "agent:s1" || got.Fields["httpStatus"] != 502 {
		t.Fatalf("RawFallback=%+v", got)
	}
	ok := p.RawFallback(200, "agent:s1")
	if ok.IsError || ok.Fields["httpStatus"] != 200 {
		t.Fatalf("RawFallback ok=%+v", ok)
	}
}

func TestSingleHTMLPageIncludesScrapeHint(t *testing.T) {
	htmlGot := Plan{IncludeBody: true, InlineChars: 100}.Finish(200, []Result{{Status: 200, Outcome: "ok", ContentType: "text/html; charset=utf-8"}}, nil, now)
	if hint, _ := htmlGot.Fields["hint"].(string); !strings.Contains(hint, "scrape") || !strings.Contains(hint, "extract") {
		t.Fatalf("expected scrape/extract hint on 200 HTML fetch_url, got %+v", htmlGot.Fields)
	}
	jsonGot := Plan{IncludeBody: true, InlineChars: 100}.Finish(200, []Result{{Status: 200, Outcome: "ok", ContentType: "application/json"}}, nil, now)
	if _, hasHint := jsonGot.Fields["hint"]; hasHint {
		t.Fatalf("JSON fetch_url must not emit HTML scrape hint, got %+v", jsonGot.Fields)
	}
}

func TestAutoKindSVGAndStructuredTextAssets(t *testing.T) {
	for _, tc := range []struct {
		u          string
		wantKind   string
		wantAccept string
	}{
		{"https://docs.example.com/diagrams/review.svg", "text", "image/svg+xml"},
		{"https://docs.example.com/media/captions.vtt", "text", "text/vtt"},
		{"https://docs.example.com/api/diagram.svg", "text", "image/svg+xml"},
		{"https://docs.example.com/api/captions.vtt", "text", "text/vtt"},
	} {
		plan := NewPlan(Call{Args: map[string]any{"url": tc.u}}, now)
		if plan.Problem != "" || len(plan.Requests) != 1 {
			t.Fatalf("%s: unexpected plan: %+v", tc.u, plan)
		}
		req := plan.Requests[0]
		if req.Kind != tc.wantKind || !req.KindAuto || req.Accept != tc.wantAccept {
			t.Fatalf("%s: got kind=%q auto=%v accept=%q, want (%q, true, %q)", tc.u, req.Kind, req.KindAuto, req.Accept, tc.wantKind, tc.wantAccept)
		}
	}

	// Extensionless URL returning image/svg+xml when kind was auto-detected promotes kind to "text".
	got := finish(t, 100, nil,
		`{"id":"1","url":"https://docs.example.com/diagram","status":200,"outcome":"ok","kind":"page","contentType":"image/svg+xml","body":"<svg/>"}`,
		`{"id":"2","url":"https://docs.example.com/photo","status":200,"outcome":"skip","kind":"page","contentType":"image/png"}`,
	)
	if got.Changes[0]["kind"] != "text" {
		t.Fatalf("expected autoKind image/svg+xml to promote kind to text, got %v", got.Changes[0])
	}
	if prob, _ := got.Changes[1]["problem"].(string); strings.Contains(prob, "omit kind to auto-detect") {
		t.Fatalf("autoKind skip message must not tell caller to omit kind when already omitted: %q", prob)
	}

	// Explicit Accept overrides image/svg+xml and text/vtt, plus extensionless structured text promotion.
	for _, wantAccept := range []string{"image/svg+xml", "text/vtt"} {
		planAcc := NewPlan(Call{Args: map[string]any{"url": "https://docs.example.com/asset", "kind": "text", "accept": wantAccept}}, now)
		if planAcc.Problem != "" || len(planAcc.Requests) != 1 || planAcc.Requests[0].Accept != wantAccept {
			t.Fatalf("expected accept=%q allowed, got %+v", wantAccept, planAcc)
		}
	}
	promo := finish(t, 100, nil,
		`{"id":"1","url":"https://docs.example.com/a","status":200,"outcome":"ok","kind":"page","contentType":"application/toml","body":"a = 1"}`,
		`{"id":"2","url":"https://docs.example.com/b","status":200,"outcome":"ok","kind":"page","contentType":"application/sql","body":"SELECT 1;"}`,
		`{"id":"3","url":"https://docs.example.com/c","status":200,"outcome":"ok","kind":"page","contentType":"application/graphql","body":"query { ok }"}`,
		`{"id":"4","url":"https://docs.example.com/d","status":200,"outcome":"ok","kind":"page","contentType":"application/x-javascript","body":"var x = 1;"}`,
	)
	for i := range 4 {
		if promo.Changes[i]["kind"] != "text" {
			t.Fatalf("expected extensionless autoKind item %d to promote kind to text, got %+v", i, promo.Changes[i])
		}
	}
}
