package compat

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

var both = []string{"crawl:read", "crawl:fetch"}

func TestOpenFindsTheAction(t *testing.T) {
	for _, tc := range []struct {
		method, path, body string
		action, id         string
		status             int
	}{
		{"POST", "/v2/scrape", `{"url":"https://example.com/"}`, "scrape", "", 0},
		{"POST", "/compat/firecrawl/v2/map", `{}`, "map", "", 0},
		{"POST", "/v2/crawl", `{}`, "crawl", "", 0},
		{"POST", "/v2/crawl/params-preview", `{}`, "crawl_preview", "", 0},
		{"GET", "/v2/crawl/crw_1", "", "crawl_status", "crw_1", 0},
		{"DELETE", "/v2/crawl/crw_1", "", "crawl_cancel", "crw_1", 0},
		{"GET", "/v2/crawl/params-preview", "", "", "", 404},
		{"POST", "/v2/batch/scrape", `{}`, "batch", "", 0},
		{"GET", "/v2/batch/scrape/b%20c", "", "batch_status", "b c", 0},
		{"DELETE", "/v2/batch/scrape/b1", "", "batch_cancel", "b1", 0},
		{"GET", "/v2/agent/agt_1", "", "agent_status", "agt_1", 0},
		{"GET", "/v2/agent/agt_1/trace", "", "agent_trace", "agt_1", 0},
		{"DELETE", "/v2/agent/agt_1", "", "agent_cancel", "agt_1", 0},
		{"GET", "/v2/agent/a/b", "", "", "", 404},
		{"GET", "/v2/agent/", "", "", "", 404},
		{"GET", "/v2/agent/%zz", "", "", "", 400},
		{"GET", "/v2/scrape", "", "", "", 404},
		{"POST", "/compat/tavily/search", `{"query":"q"}`, "search", "", 0},
		{"POST", "/compat/tavily/extract", `{}`, "extract", "", 0},
		{"POST", "/compat/tavily/map", `{}`, "map", "", 0},
		{"POST", "/compat/tavily/crawl", `{}`, "", "", 404},
		{"POST", "/v2/scrape", `not json`, "", "", 400},
		{"POST", "/v2/scrape", `null`, "", "", 400},
	} {
		plan, ok := Open(Request{Method: tc.method, Path: tc.path, Scopes: both}, []byte(tc.body))
		status := 0
		if plan.Refusal != nil {
			status = plan.Refusal.Status
		}
		if !ok || plan.Action != tc.action || plan.ID != tc.id || status != tc.status {
			t.Errorf("%s %s = %q %q %d, want %q %q %d", tc.method, tc.path, plan.Action, plan.ID, status, tc.action, tc.id, tc.status)
		}
	}
	for _, path := range []string{"/v1/scrape", "/v2", "/v20/scrape", "/compat/firecrawl/v1/scrape"} {
		if _, ok := Open(Request{Method: "POST", Path: path, Scopes: both}, nil); ok {
			t.Errorf("%s belongs to neither service", path)
		}
	}
}

func TestOpenChecksTheCaller(t *testing.T) {
	read, none := []string{"crawl:read"}, []string{}
	for _, tc := range []struct {
		name, path, body string
		scopes           []string
		problem          string
		cookie           bool
		status           int
		key              string
	}{
		{"nobody", "/v2/scrape", `{}`, nil, "", false, 401, ""},
		{"a key in the body does not open Firecrawl's routes", "/v2/scrape", `{"api_key":"k"}`, nil, "", false, 401, ""},
		{"no scope", "/v2/scrape", `{}`, none, "", false, 403, ""},
		{"search needs only to read", "/v2/search", `{"query":"q"}`, read, "", false, 0, ""},
		{"fetch scope also opens Firecrawl search", "/v2/search", `{"query":"q"}`, []string{"crawl:fetch"}, "", false, 0, ""},
		{"fetch scope also opens Tavily search", "/compat/tavily/search", `{"query":"q"}`, []string{"crawl:fetch"}, "", false, 0, ""},
		{"other routes need to fetch", "/v2/map", `{}`, read, "", false, 403, ""},
		{"Tavily without a key", "/compat/tavily/search", `{}`, nil, "", false, 401, ""},
		{"Tavily with a key in the body", "/compat/tavily/search", `{"api_key":" k1 "}`, nil, "", false, 0, "k1"},
		{"a key with a space is none", "/compat/tavily/search", `{"api_key":"k 1"}`, nil, "", false, 401, ""},
		{"a signed-in caller without a scope", "/compat/tavily/search", `{"api_key":"k1"}`, none, "", false, 403, ""},
		{"a caller for MCP only", "/compat/tavily/search", `{"query":"q"}`, []string{"mcp:call"}, "", false, 403, ""},
		{"an MCP-only caller cannot fall back to a Tavily body key", "/compat/tavily/search", `{"api_key":"k1","query":"q"}`, []string{"mcp:call"}, "", false, 403, ""},
		{"an MCP-only caller sending bad JSON on Tavily gets 403 not 400", "/compat/tavily/extract", `not json`, []string{"mcp:call"}, "", false, 403, ""},
		{"too large", "/v2/scrape", ``, both, "too_large", false, 413, ""},
		{"broken off", "/v2/scrape", ``, both, "read_error", false, 400, ""},
		{"cookie header", "/v2/scrape", `{}`, both, "", true, 400, ""},
		{"cookies in the body", "/v2/scrape", `{"headers":{"Cookie":"a=b"}}`, both, "", false, 400, ""},
	} {
		plan, _ := Open(Request{Method: "POST", Path: tc.path, Scopes: tc.scopes, BodyProblem: tc.problem, HasCookie: tc.cookie}, []byte(tc.body))
		status := 0
		if plan.Refusal != nil {
			status = plan.Refusal.Status
		}
		if status != tc.status || plan.Key != tc.key {
			t.Errorf("%s: status %d, key %q", tc.name, status, plan.Key)
		}
		if status == 403 {
			wantScope := "crawl:fetch"
			if strings.HasSuffix(tc.path, "/search") {
				wantScope = "crawl:read"
			}
			if plan.Refusal.Scope != wantScope {
				t.Errorf("%s: refusal scope %q, want %q", tc.name, plan.Refusal.Scope, wantScope)
			}
		}
		if plan.Key != "" && (plan.WrongKey == nil || plan.WrongKey.Status != 401) {
			t.Errorf("%s: a wrong key must be refused: %+v", tc.name, plan.WrongKey)
		}
		if plan.Payload["api_key"] != nil {
			t.Errorf("%s: the key stays in the payload", tc.name)
		}
	}
	if plan, _ := Open(Request{Method: "POST", Path: "/v2/scrape", Scopes: both, UserID: "gh_7"}, []byte(`{}`)); !plan.Private {
		t.Error("the answer to a member is private")
	}
}

func TestOpenMapsThePayload(t *testing.T) {
	for _, tc := range []struct{ path, body, accept, want string }{
		{"/v2/scrape", `{"maxAge":5}`, "", `{"maxAge":5,"maxAgeMs":5}`},
		{"/v2/search", `{"query":"q","sources":["web"]}`, "", `{"query":"q"}`},
		{"/v2/search", `{"query":"q","sources":[{"type":"news"}]}`, "", `{"query":"q","topic":"news"}`},
		{"/v2/search", `{"query":"q","sources":["images"]}`, "", `{"query":"q","searchType":"images"}`},
		{"/v2/search", `{"query":"q","sources":[{"type":"images"}]}`, "", `{"query":"q","searchType":"images"}`},
		{"/v2/search", `{"query":"q","topic":"images"}`, "", `{"query":"q","topic":"images","searchType":"images"}`},
		{"/v2/search", `{"query":"q","sources":["web","images","news"]}`, "", `{"query":"q","sources":["web","images","news"]}`},
		{"/v2/extract", `{"urls":["u"],"prompt":"p"}`, "", `{"urls":["u"],"prompt":"p","query":"p"}`},
		{"/v2/agent", `{"prompt":"p"}`, "", `{"prompt":"p","async":true}`},
		{"/v2/agent", `{"prompt":"p","sync":true}`, "", `{"prompt":"p","sync":true}`},
		{"/v2/agent", `{"prompt":"p"}`, "text/event-stream", `{"prompt":"p"}`},
		{"/v2/agent", `{"prompt":"p","zeroDataRetention":true}`, "", `{"prompt":"p","zeroDataRetention":true}`},
		{"/compat/tavily/search", `{"query":"q","include_raw_content":"markdown"}`, "", `{"query":"q","include_raw_content":true}`},
		{"/compat/tavily/extract", `{"urls":"https://a.example/"}`, "", `{"urls":["https://a.example/"],"includeRawContent":true}`},
		{"/compat/tavily/extract", `{"url":"https://a.example/"}`, "", `{"url":"https://a.example/","urls":["https://a.example/"],"includeRawContent":true}`},
		{"/compat/tavily/map", `{"base_url":"https://a.example/"}`, "", `{"base_url":"https://a.example/","url":"https://a.example/"}`},
	} {
		plan, _ := Open(Request{Method: "POST", Path: tc.path, Accept: tc.accept, Scopes: both}, []byte(tc.body))
		if want := decoded(t, tc.want); !reflect.DeepEqual(plan.Payload, want) {
			t.Errorf("%s %s = %v, want %v", tc.path, tc.body, plan.Payload, want)
		}
	}
	for query, want := range map[string][2]int{"": {0, 25}, "?offset=5&limit=10": {5, 10}, "?offset=-1&limit=x": {0, 25}, "offset=abc": {0, 25}} {
		plan, _ := Open(Request{Method: "GET", Path: "/v2/crawl/c1", Query: query, Scopes: both}, nil)
		if plan.Offset != want[0] || plan.Limit != want[1] {
			t.Errorf("%q = %d, %d", query, plan.Offset, plan.Limit)
		}
	}
	if plan, _ := Open(Request{Method: "POST", Path: "/compat/firecrawl/v2/crawl", Scopes: both}, []byte(`{}`)); plan.Address != "/compat/firecrawl/v2/crawl/" {
		t.Errorf("a client asks for the job where it started it: %q", plan.Address)
	}
}

func TestReplyShapes(t *testing.T) {
	for _, tc := range []struct{ name, method, path, body, answer, want string }{
		{"scrape", "POST", "/v2/scrape", `{}`, `{"ok":true,"markdown":"m"}`, `{"success":true,"data":{"ok":true,"markdown":"m"}}`},
		{"map", "POST", "/v2/map", `{}`, `{"ok":true,"links":["l"]}`, `{"success":true,"links":["l"]}`},
		{
			"web results by group", "POST", "/v2/search", `{"query":"q"}`, `{"results":[{"url":"u","content":"c","rawContent":"# r"},"odd"]}`,
			`{"success":true,"results":[{"url":"u","content":"c","rawContent":"# r","description":"c","snippet":"c","markdown":"# r"},"odd"],
			  "data":{"web":[{"url":"u","content":"c","rawContent":"# r","description":"c","snippet":"c","markdown":"# r"},"odd"]}}`,
		},
		{"news results by group", "POST", "/v2/search", `{"query":"q","topic":"news"}`, `{"results":[]}`, `{"success":true,"results":[],"data":{"news":[]}}`},
		{
			"image results with positions", "POST", "/v2/search", `{"query":"q","sources":["images"]}`,
			`{"results":[{"url":"https://a.example/1","imageUrl":"https://cdn.example/1.jpg"}],"images":[{"url":"https://a.example/1","imageUrl":"https://cdn.example/1.jpg"},{"url":"https://a.example/2","imageUrl":"https://cdn.example/2.jpg"}]}`,
			`{"success":true,"results":[{"url":"https://a.example/1","imageUrl":"https://cdn.example/1.jpg"}],"images":[{"url":"https://a.example/1","imageUrl":"https://cdn.example/1.jpg","position":1},{"url":"https://a.example/2","imageUrl":"https://cdn.example/2.jpg","position":2}],"data":{"images":[{"url":"https://a.example/1","imageUrl":"https://cdn.example/1.jpg","position":1},{"url":"https://a.example/2","imageUrl":"https://cdn.example/2.jpg","position":2}]}}`,
		},
		{
			"mixed source groups", "POST", "/v2/search", `{"query":"q","sources":["web","images","news"]}`,
			`{"web":[{"url":"https://w.example/1","content":"web hit"}],"images":[{"url":"https://i.example/1","imageUrl":"https://cdn.example/1.jpg"}],"news":[{"url":"https://n.example/1","content":"news hit"}]}`,
			`{"success":true,"web":[{"url":"https://w.example/1","content":"web hit"}],"images":[{"url":"https://i.example/1","imageUrl":"https://cdn.example/1.jpg"}],"news":[{"url":"https://n.example/1","content":"news hit"}],"data":{"web":[{"url":"https://w.example/1","content":"web hit","description":"web hit","snippet":"web hit"}],"images":[{"url":"https://i.example/1","imageUrl":"https://cdn.example/1.jpg","position":1}],"news":[{"url":"https://n.example/1","content":"news hit","description":"news hit","snippet":"news hit"}]}}`,
		},
		{"job state", "GET", "/v2/crawl/c1", ``, `{"status":"running","total":3}`, `{"success":true,"status":"scraping","total":3}`},
		{"finished job", "GET", "/v2/crawl/c1", ``, `{"status":"completed"}`, `{"success":true,"status":"completed"}`},
		{"cancelled job", "DELETE", "/v2/crawl/c1", ``, `{"ok":true}`, `{"success":true,"status":"cancelled"}`},
		{
			"Tavily search", "POST", "/compat/tavily/search", `{}`, `{"query":"q","results":[{"url":"u","snippet":"s","score":0.5}]}`,
			`{"query":"q","results":[{"url":"u","snippet":"s","score":0.5,"content":"s"}],"response_time":1.5}`,
		},
		{
			"Tavily extract", "POST", "/compat/tavily/extract", `{}`, `{"ok":true,"results":[{"url":"u","rawContent":"r"}],"failedResults":[]}`,
			`{"results":[{"url":"u","rawContent":"r","raw_content":"r"}],"failed_results":[],"response_time":1.5}`,
		},
		{"Tavily map", "POST", "/compat/tavily/map", `{}`, `{"url":"u","links":["l"]}`, `{"base_url":"u","results":["l"],"response_time":1.5}`},
	} {
		plan, _ := Open(Request{Method: tc.method, Path: tc.path, Scopes: both}, []byte(tc.body))
		// The Worker gets the shape as JSON.
		var shape Shape
		text, _ := json.Marshal(plan.Good)
		_ = json.Unmarshal(text, &shape)
		got := shape.Reply(decoded(t, tc.answer), 1.5)
		gotJSON, _ := json.Marshal(got)
		if gotNorm, want := decoded(t, string(gotJSON)), decoded(t, tc.want); !reflect.DeepEqual(gotNorm, want) {
			t.Errorf("%s = %v, want %v", tc.name, gotNorm, want)
		}
	}
	plan, _ := Open(Request{Method: "POST", Path: "/v2/scrape", Scopes: both}, []byte(`{}`))
	if got := plan.Failed.Reply(object{"ok": false, "error": "blocked", "message": "m"}, 0); got["success"] != false || got["error"] != "blocked" || got["message"] != "m" {
		t.Errorf("a failure keeps its reason: %v", got)
	}
}

func decoded(t *testing.T, text string) object {
	t.Helper()
	var out object
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	return out
}
