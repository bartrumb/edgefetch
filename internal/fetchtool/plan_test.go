package fetchtool

import (
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

var now = time.UnixMilli(1_800_000_000_000)

func planURL(args map[string]any) Plan   { return NewPlan(Call{Args: args}, now) }
func planBatch(args map[string]any) Plan { return NewPlan(Call{Batch: true, Args: args}, now) }

func TestKindAndAccept(t *testing.T) {
	for _, tc := range []struct{ address, kind, accept string }{
		{"https://example.com/page", "page", ""},
		{"https://raw.githubusercontent.com/org/repo/main/README", "text", "text/plain"},
		{"https://raw.githubusercontent.com/org/repo/main/main.go", "text", "text/plain"},
		{"https://raw.githubusercontent.com/org/repo/main/demo.ipynb", "json", ""},
		{"https://gist.githubusercontent.com/user/123/raw/notes", "text", "text/plain"},
		{"https://git.example.com/org/repo/-/raw/main/Dockerfile", "text", "text/plain"},
		{"https://pypi.org/pypi/edgefetch/json", "json", ""},
		{"https://example.com/api/v1/items", "json", ""},
		{"https://example.com/v2/api/v3/things", "json", ""},
		{"https://example.com/api/index.html", "page", ""},
		// `/api/` deeper in a path is usually documentation.
		{"https://developers.cloudflare.com/durable-objects/api/sqlite-storage-api/", "page", ""},
		{"https://developer.mozilla.org/en-US/docs/Web/API/fetch", "page", ""},
		{"https://example.com/feed/", "text", "application/rss+xml"},
		{"https://example.com/feed.rss", "text", "application/rss+xml"},
		{"https://example.com/atom/", "text", "application/atom+xml"},
		{"https://example.com/events.ics", "text", "text/calendar"},
		{"https://example.com/sitemap.xml.gz", "text", "application/xml"},
	} {
		p := planURL(map[string]any{"url": tc.address})
		if p.Problem != "" || len(p.Requests) != 1 {
			t.Errorf("%s: %+v", tc.address, p)
			continue
		}
		if r := p.Requests[0]; r.Kind != tc.kind || r.Accept != tc.accept || !r.KindAuto || r.ID != "mcp-1" {
			t.Errorf("%s: %+v, want %s %q", tc.address, r, tc.kind, tc.accept)
		}
	}
	for _, kind := range []string{"page", "text"} {
		p := planURL(map[string]any{"url": "https://example.com/a", "kind": kind, "accept": "text/plain"})
		if r := p.Requests[0]; r.Accept != "text/plain" || r.Kind != kind || r.KindAuto {
			t.Errorf("%s: %+v", kind, r)
		}
		if p := planURL(map[string]any{"url": "https://example.com/a", "kind": kind, "accept": "bad/type"}); !strings.HasPrefix(p.Problem, "accept must be one of ") {
			t.Errorf("%s: unknown accept gives %+v", kind, p)
		}
	}
	if p := planURL(map[string]any{"url": "https://example.com/a", "kind": "json", "accept": "anything"}); p.Problem != "" || p.Requests[0].Accept != "" {
		t.Errorf("json ignores accept: %+v", p)
	}
	if p := planURL(map[string]any{"url": "https://api.github.com/repos/a/b", "kind": "json", "accept": "application/vnd.github+json"}); p.Problem != "" || p.Requests[0].Accept != "application/vnd.github+json" {
		t.Errorf("json forwards json-family accept: %+v", p)
	}
}

func TestRefusedCalls(t *testing.T) {
	many := make([]any, maxURLs+1)
	for i := range many {
		many[i] = "https://example.com/"
	}
	for _, urls := range []any{nil, []any{}, many} {
		if p := planBatch(map[string]any{"urls": urls}); p.Problem != "urls must contain 1 to 25 HTTPS URLs" {
			t.Errorf("%v: %+v", urls, p)
		}
	}
	if p := planURL(map[string]any{"url": "https://example.com/", "ifNoneMatch": "a\r\nb: c"}); p.Problem == "" {
		t.Error("a line break in a header must be refused")
	}
	for address, reason := range map[string]string{
		"": "invalid_url", "http://example.com/": "scheme_not_allowed", "https://u:p@example.com/": "credentials_not_allowed",
		"https://example.com:8443/": "port_not_allowed", "https://8.8.8.8/": "ip_literal_not_allowed",
		"https://127.0.0.1/": "ssrf", "https://localhost/": "ssrf", "https://hub.example.com/": "ssrf",
	} {
		p := NewPlan(Call{Args: map[string]any{"url": address}, SelfHost: "hub.example.com"}, now)
		if !p.IsError || p.Answer["outcome"] != "blocked" || p.Answer["blockedReason"] != reason || len(p.Requests) != 0 {
			t.Errorf("%q: %+v, want %s", address, p, reason)
		}
	}
}

func TestOperatorRuleForAddresses(t *testing.T) {
	call := Call{
		SelfHost: "hub.example.com",
		Allow: func(u *url.URL) error {
			if u.Hostname() == "refused.example" {
				return errors.New("not on the list")
			}
			return nil
		},
	}
	for address, ok := range map[string]bool{
		"https://127.0.0.1:8443/": true, "https://refused.example/": false, "https://hub.example.com/": false, "nonsense": false,
	} {
		call.Args = map[string]any{"url": address}
		if p := NewPlan(call, now); (len(p.Requests) == 1) != ok {
			t.Errorf("%s: %+v", address, p)
		}
	}
}

func TestBatchKeepsRefusedPagesInPlace(t *testing.T) {
	p := planBatch(map[string]any{"kind": "page", "urls": []any{
		"https://example.com/a", "https://127.0.0.1/",
		map[string]any{"url": "https://example.com/b", "kind": "text", "accept": "text/markdown"},
		map[string]any{"url": "https://example.com/c", "cookies": "sid=1"},
	}})
	if len(p.Requests) != 2 || len(p.Refused) != 2 || p.Options.Concurrency != batchConcurrency {
		t.Fatalf("%+v", p)
	}
	if b := p.Requests[1]; b.ID != "mcp-3" || b.Kind != "text" || b.Accept != "text/markdown" {
		t.Errorf("own options of an entry: %+v", b)
	}
	if r := p.Refused[0]; r.Index != 1 || r.Result["id"] != "mcp-2" || r.Result["blockedReason"] != "ssrf" {
		t.Errorf("%+v", r)
	}
	if r := p.Refused[1]; r.Index != 3 || r.Result["status"] != 400 || r.Result["error"] != "session_cookies_not_supported" {
		t.Errorf("%+v", r)
	}

	p = planBatch(map[string]any{"urls": []any{"https://127.0.0.1/", "https://localhost/"}, "pauseMs": 100.0})
	if p.Answer == nil || p.IsError || p.Answer["via"] != "policy" || p.Answer["effectivePauseMs"] != minPauseMs {
		t.Errorf("nothing left to fetch: %+v", p)
	}
}

func TestOptions(t *testing.T) {
	p := planURL(map[string]any{"url": "https://example.com/", "pauseMs": 0.0, "pauseJitterMs": 99999.0, "maxBytes": 1e9, "respectRobots": false, "ifNoneMatch": `"v1"`})
	o := p.Options
	if !o.IncludeBody || o.RespectRobots || *o.PauseMs != minPauseMs || *o.PauseJitterMs != 15_000 || o.MaxBytes != maxNodeBytes || o.Concurrency != 0 {
		t.Errorf("%+v", o)
	}
	if p.Notes["effectivePauseMs"] != minPauseMs || p.Notes["politenessFloorNote"] == nil || p.Requests[0].IfNoneMatch != `"v1"` {
		t.Errorf("%+v", p)
	}
	// A small preview must not cut what the node stores.
	if p := planURL(map[string]any{"url": "https://example.com/", "maxBytes": 500.0}); p.Options.MaxBytes != 0 || !p.Options.RespectRobots || len(p.Notes) != 0 {
		t.Errorf("%+v", p)
	}
}

func TestInlineChars(t *testing.T) {
	for _, tc := range []struct {
		batch bool
		args  map[string]any
		want  int
		shown bool
	}{
		{false, map[string]any{}, 40_000, true},
		{false, map[string]any{"maxBytes": 10.0}, minInlineChars, true},
		{false, map[string]any{"maxBytes": 1000.0, "includeBody": false}, 1000, false},
		{false, map[string]any{"allowLarge": true}, maxNodeBytes, true},
		{false, map[string]any{"allowLarge": true, "maxBytes": 200_000.0}, 200_000, true},
		{true, map[string]any{}, batchInlineChars, false},
		{true, map[string]any{"previewBytes": 1e6, "includeBody": true}, 40_000, true},
		{true, map[string]any{"previewBytes": 1e6, "allowLarge": true, "includeBody": true}, maxBatchInline, true},
	} {
		tc.args["url"], tc.args["urls"] = "https://example.com/", []any{"https://example.com/"}
		p := NewPlan(Call{Batch: tc.batch, Args: tc.args}, now)
		if p.InlineChars != tc.want || p.IncludeBody != tc.shown {
			t.Errorf("%v %v: %d %v, want %d %v", tc.batch, tc.args, p.InlineChars, p.IncludeBody, tc.want, tc.shown)
		}
	}
}

func TestWhereACallRuns(t *testing.T) {
	for _, c := range []struct{ target, site, wantTarget, wantSite, problem string }{
		{"", "", "auto", "", "Unsupported target"},
		{" Agent ", " Home-1 ", "agent", "home-1", ""},
		{"container", "", "auto", "", ""},
		{"cloudflare", "", "", "", "Unsupported target 'cloudflare' (allowed: auto, agent)"},
		{"agent", "a b", "", "", "Invalid site ID 'a b'"},
	} {
		plan := NewPlan(Call{Args: map[string]any{"url": "https://example.com/", "target": c.target, "site": c.site}}, time.Unix(0, 0))
		if c.problem != "" {
			if !strings.HasPrefix(plan.Problem, c.problem) {
				t.Errorf("%+v: got %q", c, plan.Problem)
			}
			continue
		}
		if plan.Problem != "" || plan.Target != c.wantTarget || plan.Site != c.wantSite {
			t.Errorf("%+v: got %q %q %q", c, plan.Target, plan.Site, plan.Problem)
		}
	}
	if plan := NewPlan(Call{Args: map[string]any{"url": "https://example.com/"}}, time.Unix(0, 0)); plan.Target != "auto" {
		t.Errorf("without a target: %q", plan.Target)
	}
}
