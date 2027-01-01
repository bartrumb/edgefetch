package nodecall

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/fleet"
)

func TestReadRefuses(t *testing.T) {
	for _, tc := range []struct {
		body, code string
		status     int
	}{
		{strings.Repeat(" ", MaxCallBytes+1), "call_too_large", 413},
		{"{", "bad_json", 400},
		{"[]", "bad_json", 400},
		{"{}", "bad_requests", 400},
		{`{"requests":[]}`, "bad_requests", 400},
		{`{"requests":"x"}`, "bad_requests", 400},
	} {
		if _, refusal := Read(tc.body); refusal == nil || refusal.Code != tc.code || refusal.Status != tc.status {
			t.Errorf("%.20q: got %+v, want %d %s", tc.body, refusal, tc.status, tc.code)
		}
	}
}

func TestRead(t *testing.T) {
	call, refusal := Read(`{"maxSeconds":20,"options":{"pauseMs":90000},"requests":[
		{"id":"a","url":"https://WWW.Example.com./x","renderMode":"auto"},
		{"url":"https://www.example.com/y","kind":"pdf","siteDoc":{"a":1}},
		{"url":"https://other.example/","interact":{"sessionId":"s1"}},
		"nonsense"]}`)
	want := Call{
		Requests: []Request{
			{ID: "a", URL: "https://WWW.Example.com./x", Host: "www.example.com", MayRender: true},
			{URL: "https://www.example.com/y", Host: "www.example.com", PDF: true, SiteDoc: true},
			{URL: "https://other.example/", Host: "other.example", NeedsBrowser: true, MayRender: true, Session: "s1"},
			{},
		},
		Hosts: []string{"www.example.com", "other.example"}, NeedsBrowser: true, MaxSeconds: 20, PauseMs: MaxPauseMs,
	}
	if refusal != nil || !reflect.DeepEqual(call, want) {
		t.Errorf("got %+v (%+v)\nwant %+v", call, refusal, want)
	}
	shape := Shape(call.Requests)
	if keys := []string{"site:example.com", "site:other.example", "session:s1"}; !reflect.DeepEqual(shape, fleet.Job{Keys: keys, MayRender: true}) {
		t.Errorf("shape = %+v", shape)
	}

	call, _ = Read(`{"requests":[{"url":"https://a.example/"}],"maxSeconds":-1,"options":{"pauseMs":"x"}}`)
	if call.MaxSeconds != DefaultMaxSeconds || call.PauseMs != DefaultPauseMs || call.NeedsBrowser {
		t.Errorf("defaults = %+v", call)
	}
}

func node(id, ip string, lastJobAt int64, capabilities ...string) fleet.Node {
	return fleet.Node{Candidate: fleet.Candidate{SiteID: id, PublicIP: ip, LastJobAt: lastJobAt}, MaxJobs: 4, Capabilities: capabilities}
}

func requests(urls ...string) []Request {
	var out []Request
	for _, u := range urls {
		out = append(out, NewRequest("", u, "", "", false, ""))
	}
	return out
}

func TestAssign(t *testing.T) {
	a, b := node("a", "8.8.8.8", 10), node("b", "9.9.9.9", 20)
	for _, tc := range []struct {
		name  string
		round Round
		want  string // node: places
		pins  map[string]string
	}{
		{"one host stays together", Round{Requests: requests("https://x.example/1", "https://x.example/2")}, "a:[0 1]", map[string]string{"x.example": "a"}},
		{"hosts are spread", Round{Requests: requests("https://x.example/", "https://y.example/")}, "a:[0] b:[1]", map[string]string{"x.example": "a", "y.example": "b"}},
		{"only what is unanswered", Round{Requests: requests("https://x.example/", "https://y.example/"), Pending: []int{1}}, "a:[1]", map[string]string{"y.example": "a"}},
		{"pinned", Round{Requests: requests("https://x.example/"), Pins: map[string]string{"x.example": "b"}}, "b:[0]", map[string]string{"x.example": "b"}},
		{"tried", Round{Requests: requests("https://x.example/"), Tried: [][]string{{"a"}}}, "b:[0]", map[string]string{"x.example": "b"}},
		{"address tried", Round{Requests: requests("https://x.example/"), Tried: [][]string{{AddressKey("8.8.8.8")}}}, "b:[0]", map[string]string{"x.example": "b"}},
		{"one request of a host was tried", Round{Requests: requests("https://x.example/1", "https://x.example/2"), Tried: [][]string{nil, {"a"}}}, "a:[0] b:[1]", map[string]string{"x.example": "b"}},
		{"cooling", Round{Requests: requests("https://x.example/"), Cooling: map[string][]string{"x.example": {"a"}}}, "b:[0]", map[string]string{"x.example": "b"}},
		{"cooling address of the pinned node", Round{Requests: requests("https://x.example/"), Pins: map[string]string{"x.example": "a"}, Cooling: map[string][]string{"x.example": {AddressKey("8.8.8.8")}}}, "b:[0]", map[string]string{"x.example": "b"}},
		{"cooling everywhere", Round{Requests: requests("https://x.example/"), Cooling: map[string][]string{"x.example": {"a", "b"}}}, "", map[string]string{}},
		{"the caller's node, even when cooling", Round{Requests: requests("https://x.example/"), Nodes: []fleet.Node{a}, OnlySite: "a", Cooling: map[string][]string{"x.example": {"a"}}}, "a:[0]", map[string]string{}},
		{"no nodes", Round{Requests: requests("https://x.example/"), Nodes: []fleet.Node{}}, "", map[string]string{}},
		{"a render goes to a browser", Round{Requests: []Request{NewRequest("", "https://x.example/", "", "auto", false, "")}, Nodes: []fleet.Node{a, node("c", "", 30, fleet.BrowserCapability)}}, "c:[0]", map[string]string{"x.example": "c"}},
		{"without a browser anywhere", Round{Requests: []Request{NewRequest("", "https://x.example/", "", "auto", false, "")}}, "a:[0]", map[string]string{"x.example": "a"}},
		{"a feed goes to a node that can cut it", Round{Requests: []Request{{URL: "https://x.example/", Host: "x.example", SiteDoc: true}}, Nodes: []fleet.Node{a, node("c", "", 30, "site-doc-v1")}}, "c:[0]", map[string]string{"x.example": "c"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			round := tc.round
			round.Now = 1_000
			if round.Nodes == nil {
				round.Nodes = []fleet.Node{a, b}
			}
			if round.Pending == nil {
				for i := range round.Requests {
					round.Pending = append(round.Pending, i)
				}
			}
			if round.Tried == nil {
				round.Tried = make([][]string, len(round.Requests))
			}
			got := Assign(round)
			var batches []string
			for _, batch := range got.Batches {
				batches = append(batches, fmt.Sprintf("%s:%v", batch.SiteID, batch.Requests))
			}
			if s := strings.Join(batches, " "); s != tc.want || !reflect.DeepEqual(got.Pins, tc.pins) {
				t.Errorf("got %q pins %v, want %q pins %v", s, got.Pins, tc.want, tc.pins)
			}
		})
	}
}

func TestHostHealth(t *testing.T) {
	ttfb := func(ms float64) *float64 { return &ms }
	h := HostHealth{Host: "x.example"}
	var pauses []int64
	for i := range 4 {
		h = h.After(Outcome{Status: 429, Outcome: "error", TTFBMs: ttfb(200), Now: int64(i)})
		pauses = append(pauses, h.PauseMs)
	}
	if want := []int64{3_000, 6_000, 12_000, 24_000}; !reflect.DeepEqual(pauses, want) {
		t.Errorf("pauses after 429s = %v, want %v", pauses, want)
	}
	if h = h.After(Outcome{Status: 200, Outcome: "ok", TTFBMs: ttfb(100)}); h.TTFBMs != 175 || h.PauseMs != 16_800 {
		t.Errorf("after a good answer: %+v", h)
	}
	for range 20 {
		h = h.After(Outcome{Status: 200, Outcome: "ok"})
	}
	if h.PauseMs != 0 || h.RateLimitStreak != 0 || h.RateLimitCount != 4 || h.OKCount != 21 || h.TTFBMs != 175 {
		t.Errorf("good answers do not end the pause: %+v", h)
	}
	for _, tc := range []struct {
		name string
		o    Outcome
		want int64
	}{
		{"Retry-After", Outcome{Status: 429, RetryAfterMs: 4_000}, 4_000},
		{"tiny Retry-After", Outcome{Status: 429, RetryAfterMs: 10}, 2_000},
		{"huge Retry-After", Outcome{Status: 429, RetryAfterMs: 3_600_000}, MaxPauseMs},
		{"challenge", Outcome{Status: 403, Outcome: "challenge", WAFVendor: "cloudflare"}, 5_000},
		{"server error", Outcome{Status: 503, Outcome: "error"}, 2_500},
		{"not found", Outcome{Status: 404, Outcome: "error"}, 0},
	} {
		got := HostHealth{}.After(tc.o)
		if got.PauseMs != tc.want || got.LastWAFVendor != tc.o.WAFVendor {
			t.Errorf("%s: %+v, want a pause of %d", tc.name, got, tc.want)
		}
	}
}

// judge checks one result of a call to https://x.example/ that has a minute left.
func judge(t *testing.T, request Request, change func(*Reply), result string) (Judged, HostHealth) {
	t.Helper()
	request.URL, request.Host = "https://x.example/", "x.example"
	const now = 1_800_000_000_000
	reply := Reply{Requests: []Request{request}, SelfHost: "hub.example", Limits: Limits{Now: now, DeadlineAt: now + 60_000, PauseMs: 1_000}}
	if change != nil {
		change(&reply)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(result), &fields); err != nil {
		t.Fatal(err)
	}
	got := Judge(reply, []map[string]any{fields})
	return got.Results[0], got.Health["x.example"]
}

func TestWhatAResultMeansForTheNextNode(t *testing.T) {
	const minute = 60_000
	onlyThis := func(r *Reply) { r.OnlyThisNode = true }
	session := Request{Session: "s1"}
	for _, tc := range []struct {
		name    string
		request Request
		change  func(*Reply)
		result  string
		want    Verdict
	}{
		{"page", Request{}, nil, `{"status":200,"outcome":"ok"}`, Verdict{HostWaitMs: 1_000}},
		{"refused", Request{}, nil, `{"status":403,"outcome":"stop"}`, Verdict{HostWaitMs: 1_000}},
		{"challenge", Request{}, nil, `{"status":403,"outcome":"challenge"}`, Verdict{HostWaitMs: 5_000}},
		{"429", Request{}, nil, `{"status":429,"outcome":"error"}`, Verdict{TryAnother: true, Unpin: true, HostWaitMs: 15_000, CoolNodeMs: 15_000 + 5*minute}},
		{"429 with Retry-After", Request{}, nil, `{"status":429,"outcome":"error","retryAfter":"20"}`, Verdict{TryAnother: true, Unpin: true, HostWaitMs: 20_000, CoolNodeMs: 20_000 + 5*minute}},
		{"429 with what is left of an earlier wait", Request{}, nil, `{"status":429,"outcome":"rate_limited","retryAfterMs":4000}`, Verdict{TryAnother: true, Unpin: true, HostWaitMs: 4_000, CoolNodeMs: 4_000 + 5*minute}},
		{"429 that asks for too much", Request{}, nil, `{"status":429,"outcome":"error","retryAfter":"61"}`, Verdict{OverBudget: true, Unpin: true, HostWaitMs: 61_000, CoolNodeMs: 61_000 + 5*minute}},
		{"429 that asks for a day", Request{}, nil, `{"status":429,"outcome":"error","retryAfter":"86400"}`, Verdict{OverBudget: true, Unpin: true, HostWaitMs: 60 * minute, CoolNodeMs: 60 * minute}},
		{"429 on the caller's node", Request{}, onlyThis, `{"status":429,"outcome":"error"}`, Verdict{Unpin: true, HostWaitMs: 15_000, CoolNodeMs: 15_000 + 5*minute}},
		{"429 that is a challenge", Request{}, nil, `{"status":429,"outcome":"error","headers":{"x-vercel-mitigated":"challenge"}}`, Verdict{HostWaitMs: 3_000}},
		{"429 with a challenge page", Request{}, nil, `{"status":429,"outcome":"error","bodyStart":"<title>Just a moment...</title>"}`, Verdict{HostWaitMs: 3_000}},
		{"node has no connection", Request{}, nil, `{"status":0,"outcome":"error","problem":"dial tcp: connection refused"}`, Verdict{TryAnother: true, Unpin: true, HostWaitMs: 1_000}},
		{"no connection on the caller's node", Request{}, onlyThis, `{"status":0,"outcome":"error","problem":"dial tcp"}`, Verdict{Unpin: true, HostWaitMs: 1_000}},
		{"no time left", Request{}, func(r *Reply) { r.DeadlineAt = r.Now + 500 }, `{"status":0,"outcome":"error","problem":"dial tcp"}`, Verdict{Unpin: true, HostWaitMs: 1_000}},
		{"session lives on one node", session, nil, `{"status":0,"outcome":"error","problem":"dial tcp"}`, Verdict{HostWaitMs: 1_000}},
		{"robots.txt", Request{}, nil, `{"status":0,"outcome":"error","problem":"refused by robots.txt"}`, Verdict{HostWaitMs: 1_000}},
		{"request the node refuses to run", Request{}, nil, `{"status":0,"outcome":"error","problem":"bad_kind: request 0: accept \"image/png\" is not allowed for kind text"}`, Verdict{HostWaitMs: 1_000}},
		{"address that this node does not serve", Request{}, nil, `{"status":0,"outcome":"error","problem":"bad_url: request 0: host \"img.example.com\" is not in allowed_hosts"}`, Verdict{TryAnother: true, Unpin: true, HostWaitMs: 1_000}},
		{"action does not fit", Request{}, nil, `{"status":0,"outcome":"error","problem":"interact action 2: selector \"#a\" was not found"}`, Verdict{HostWaitMs: 1_000}},
		{"private address", Request{}, nil, `{"status":0,"outcome":"error","problem":"refusing connection to non-public IP 10.0.0.1"}`, Verdict{HostWaitMs: 1_000}},
		{"slow source of an adapter", Request{ID: "twin-x"}, nil, `{"status":0,"outcome":"error","problem":"context deadline exceeded"}`, Verdict{HostWaitMs: 1_000}},
		{"slow ats source", Request{ID: "ats-1"}, nil, `{"status":0,"outcome":"error","problem":"context deadline exceeded"}`, Verdict{HostWaitMs: 1_000}},
		{"slow generic source", Request{ID: "source-1"}, nil, `{"status":0,"outcome":"error","problem":"context deadline exceeded"}`, Verdict{HostWaitMs: 1_000}},
		{"slow github source", Request{ID: "github-1"}, nil, `{"status":0,"outcome":"error","problem":"context deadline exceeded"}`, Verdict{HostWaitMs: 1_000}},
		{"slow page", Request{ID: "scrape-1"}, nil, `{"status":0,"outcome":"error","problem":"context deadline exceeded"}`, Verdict{TryAnother: true, Unpin: true, HostWaitMs: 1_000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, _ := judge(t, tc.request, tc.change, tc.result); got.Verdict != tc.want {
				t.Errorf("got %+v, want %+v", got.Verdict, tc.want)
			}
		})
	}
}

func TestRequestsThatWereNotTriedFollowTheRateLimit(t *testing.T) {
	r := requests("https://x.example/1", "https://y.example/1", "https://x.example/2", "https://y.example/2")
	got := Judge(Reply{Requests: r, Limits: Limits{DeadlineAt: 60_000}}, []map[string]any{
		{"status": 429.0, "outcome": "rate_limited"},
		{"status": 403.0, "outcome": "stop"},
		{"status": 0.0, "outcome": "not_tried"},
		{"status": 0.0, "outcome": "not_tried"},
	}).Results
	if !got[0].TryAnother || got[2].Verdict != got[0].Verdict {
		t.Errorf("after a 429: %+v, want %+v", got[2].Verdict, got[0].Verdict)
	}
	if got[3].TryAnother {
		t.Errorf("after a refusal: %+v", got[3].Verdict)
	}
}

func TestHealthIsCountedOverTheReply(t *testing.T) {
	r := requests("https://x.example/1", "https://x.example/2", "nonsense")
	got := Judge(Reply{Requests: r, Health: map[string]HostHealth{"x.example": {OKCount: 5}}}, []map[string]any{
		{"status": 200.0, "outcome": "ok", "timing": map[string]any{"ttfbMs": 80.0}},
		{"status": 503.0, "outcome": "error", "waf": map[string]any{"vendor": "akamai"}},
		{},
	})
	want := HostHealth{Host: "x.example", OKCount: 6, ChallengeCount: 1, TTFBMs: 80, PauseMs: 5_000, LastWAFVendor: "akamai"}
	if len(got.Health) != 1 || got.Health["x.example"] != want {
		t.Errorf("health = %+v, want %+v", got.Health, want)
	}
}

func TestSourceTimeouts(t *testing.T) {
	for _, tc := range []struct {
		id, problem string
		want        bool
	}{
		{"twin-a", "context deadline exceeded (no answer within the 30s request timeout)", true},
		{"twin-a", `Get "https://a.example/": context canceled`, true},
		{"twin-a", `Get "https://a.example/": net/http: request canceled (Client.Timeout exceeded)`, true},
		{"ats-board", "context deadline exceeded", true},
		{"source-feed", "net/http: request canceled (Client.Timeout exceeded)", true},
		{"github-repo", "context canceled", true},
		{"ats-board", "connection reset", false},
		{"source-feed", "connection refused", false},
		{"github-repo", "EOF", false},
		{"twin-a", "connection reset", false},
		{"scrape-1", "context canceled", false},
		{"scrape-1", "context deadline exceeded", false},
	} {
		if got := IsSourceTimeout(tc.id, tc.problem); got != tc.want {
			t.Errorf("IsSourceTimeout(%q, %q) = %v", tc.id, tc.problem, got)
		}
	}
}

func TestRetryAfterDate(t *testing.T) {
	at := time.UnixMilli(1_800_000_000_000).Add(20 * time.Second).UTC().Format("Mon, 02 Jan 2006 15:04:05 GMT")
	got, _ := judge(t, Request{}, nil, `{"status":429,"outcome":"error","retryAfter":"`+at+`"}`)
	if got.HostWaitMs != 20_000 {
		t.Errorf("wait = %d, want 20000", got.HostWaitMs)
	}
}

// apply makes the changes to a result, the way a hub does.
func apply(t *testing.T, result string, changes []Change) map[string]any {
	t.Helper()
	var root any
	if err := json.Unmarshal([]byte(result), &root); err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		at := root
		for _, step := range c.Path[:len(c.Path)-1] {
			switch step := step.(type) {
			case string:
				at = at.(map[string]any)[step]
			case int:
				at = at.([]any)[step]
			}
		}
		field := c.Path[len(c.Path)-1].(string)
		if c.Value == nil {
			delete(at.(map[string]any), field)
			continue
		}
		var value any
		if err := json.Unmarshal(c.Value, &value); err != nil {
			t.Fatal(err)
		}
		at.(map[string]any)[field] = value
	}
	return root.(map[string]any)
}

func TestWhatANodeMayNotSay(t *testing.T) {
	uploads := func(private bool) func(*Reply) {
		return func(r *Reply) {
			r.Private, r.Blobs = private, []string{"abc"}
			r.Sets = map[string]json.RawMessage{"s1": json.RawMessage(`{"id":"s1","pages":2}`)}
		}
	}
	for _, tc := range []struct {
		name         string
		change       func(*Reply)
		result, want string
	}{
		{"its own ID and URL", nil, `{"id":"other","url":"https://evil.example/"}`, `{"id":"r1","url":"https://x.example/"}`},
		{"public addresses stay", nil, `{"finalUrl":"https://y.example/"}`, `{"finalUrl":"https://y.example/","id":"r1","url":"https://x.example/"}`},
		{"public addresses normalize", nil, `{"finalUrl":"  https://EXAMPLE.COM:443  ","beforeUrl":"https://B.EXAMPLE:443/p"}`, `{"finalUrl":"https://example.com/","beforeUrl":"https://b.example/p","id":"r1","url":"https://x.example/"}`},
		{"private addresses", nil, `{"finalUrl":"http://10.0.0.1/","beforeUrl":"http://localhost/","afterUrl":7}`, `{"id":"r1","url":"https://x.example/"}`},
		{"the hub's own address", nil, `{"finalUrl":"https://hub.example/admin"}`, `{"id":"r1","url":"https://x.example/"}`},
		{
			"addresses in actions", nil,
			`{"actionResults":[{"ok":true,"finalUrl":"http://192.168.0.1/"}],"actions":[{"afterUrl":"http://127.0.0.1/"},3],"interact":{"actionResults":[{"beforeUrl":"http://[::1]/"}]}}`,
			`{"actionResults":[{"ok":true}],"actions":[{},3],"interact":{"actionResults":[{}]},"id":"r1","url":"https://x.example/"}`,
		},
		{"files it stored", uploads(false), `{"artifact":{"blobSha256":"ABC"}}`, `{"artifact":{"blobSha256":"ABC"},"id":"r1","url":"https://x.example/"}`},
		{"files of others", uploads(false), `{"artifact":{"blobSha256":"def"}}`, `{"id":"r1","url":"https://x.example/"}`},
		{"a file without a name", uploads(false), `{"artifact":{}}`, `{"id":"r1","url":"https://x.example/"}`},
		{"a set is described by the hub", uploads(false), `{"artifactSet":{"id":"s1","pages":99}}`, `{"artifactSet":{"id":"s1","pages":2},"id":"r1","url":"https://x.example/"}`},
		{"a set of a member", uploads(true), `{"artifactSet":{"id":"s1"}}`, `{"artifactSet":{"id":"s1","pages":2,"visibility":"private"},"id":"r1","url":"https://x.example/"}`},
		{"a set of others", uploads(true), `{"artifactSet":{"id":"s2"}}`, `{"id":"r1","url":"https://x.example/"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			judged, _ := judge(t, Request{ID: "r1"}, tc.change, tc.result)
			if got, want := apply(t, tc.result, judged.Changes), apply(t, tc.want, nil); !reflect.DeepEqual(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}

func TestAssignBoundsAndNegativeRateLimitStreakDoNotPanic(t *testing.T) {
	out := Assign(Round{
		Requests: []Request{{ID: "r0", URL: "https://example.com/", Host: "example.com"}},
		Pending:  []int{-1, 0, 99},
		Nodes:    []fleet.Node{{Candidate: fleet.Candidate{SiteID: "s1"}, MaxJobs: 1}},
		Now:      1_000,
	})
	if len(out.Batches) != 1 || !reflect.DeepEqual(out.Batches[0].Requests, []int{0}) {
		t.Fatalf("unexpected batches with out-of-bounds pending & short Tried: %+v", out.Batches)
	}
	// All-blank or literal empty SiteIDs: fleet.Choose returns ok=false; Assign must not panic or emit an empty-SiteID batch/pin.
	for _, blank := range []string{"   ", ""} {
		blankOut := Assign(Round{
			Requests: []Request{{ID: "r0", URL: "https://example.com/", Host: "example.com"}},
			Pending:  []int{0},
			Nodes:    []fleet.Node{{Candidate: fleet.Candidate{SiteID: blank}, MaxJobs: 1}},
			Now:      1_000,
		})
		if len(blankOut.Batches) != 0 || len(blankOut.Pins) != 0 {
			t.Fatalf("expected empty batches/pins for blank SiteID %q, got %+v", blank, blankOut)
		}
	}
	// Judge with more results than requests must not panic.
	j := Judge(Reply{Requests: []Request{{ID: "r0", URL: "https://example.com/", Host: "example.com"}}}, []map[string]any{
		{"status": float64(200), "outcome": "ok"},
		{"status": float64(200), "outcome": "ok"},
	})
	if len(j.Results) != 2 {
		t.Fatalf("expected 2 judged results, got %d", len(j.Results))
	}
	h := (HostHealth{Host: "example.com", RateLimitStreak: -5}).After(Outcome{Status: 429, RetryAfterMs: 3_000, Now: 1_000})
	if h.PauseMs <= 0 {
		t.Fatalf("expected positive PauseMs for corrupted negative streak, got %+v", h)
	}
	h5 := (HostHealth{Host: "example.com", PauseMs: 99_999}).After(Outcome{Status: 503, Outcome: "error", Now: 1_000})
	if h5.PauseMs > 30_000 {
		t.Fatalf("expected 5xx PauseMs capped at 30000ms, got %d", h5.PauseMs)
	}
	inf := math.Inf(1)
	hInf := (HostHealth{Host: "example.com", TTFBMs: 120}).After(Outcome{Status: 200, Outcome: "ok", TTFBMs: &inf, Now: 1_000})
	if hInf.TTFBMs != 120 {
		t.Fatalf("expected +Inf TTFBMs ignored, got %d", hInf.TTFBMs)
	}
	huge := 1e20
	hHuge := (HostHealth{Host: "example.com"}).After(Outcome{Status: 200, Outcome: "ok", TTFBMs: &huge, Now: 1_000})
	if hHuge.TTFBMs < 0 || hHuge.TTFBMs > 86_400_000 {
		t.Fatalf("expected huge TTFBMs clamped into [0, 86400000], got %d", hHuge.TTFBMs)
	}
	// Huge maxSeconds is clamped to prevent int64 deadline overflow; explicit empty id:"" overwrites forged node id.
	bigCall, ref := Read(`{"maxSeconds":1e20,"requests":[{"id":"","url":"https://example.com/"}]}`)
	if ref != nil || bigCall.MaxSeconds > 365*24*3600 {
		t.Fatalf("expected huge maxSeconds clamped <= 365d, got %+v ref=%+v", bigCall, ref)
	}
	jEmpty := Judge(Reply{Requests: bigCall.Requests}, []map[string]any{{"id": "spoofed", "status": float64(200), "outcome": "ok"}})
	gotEmpty := apply(t, `{"id":"spoofed","status":200,"outcome":"ok"}`, jEmpty.Results[0].Changes)
	if gotEmpty["id"] != "" {
		t.Fatalf("expected explicit empty request id to overwrite spoofed node id, got %v", gotEmpty["id"])
	}
	// Padded authorized artifact blobSha256 is trimmed to canonical value.
	jArt := Judge(
		Reply{Requests: []Request{{ID: "r1", URL: "https://example.com/"}}, Blobs: []string{"abcdef"}},
		[]map[string]any{{"status": float64(200), "outcome": "ok", "artifact": map[string]any{"blobSha256": "  ABCDEF  "}}},
	)
	gotArt := apply(t, `{"status":200,"outcome":"ok","artifact":{"blobSha256":"  ABCDEF  "}}`, jArt.Results[0].Changes)
	if gotArt["artifact"].(map[string]any)["blobSha256"] != "ABCDEF" {
		t.Fatalf("expected trimmed blobSha256, got %+v", gotArt["artifact"])
	}
	// Oversized action list (> MaxActions) is deleted by corrections.
	tooMany := make([]any, 257)
	for i := range tooMany {
		tooMany[i] = map[string]any{"x": 1}
	}
	jMany := Judge(
		Reply{Requests: []Request{{ID: "r1", URL: "https://example.com/"}}},
		[]map[string]any{{"status": float64(200), "outcome": "ok", "actions": tooMany}},
	)
	hasDeleteActions := false
	for _, ch := range jMany.Results[0].Changes {
		if len(ch.Path) == 1 && ch.Path[0] == "actions" && ch.Value == nil {
			hasDeleteActions = true
		}
	}
	if !hasDeleteActions {
		t.Fatalf("expected >256 actions array to be deleted, changes=%+v", jMany.Results[0].Changes)
	}
}

func TestJudgeShortRequestsAndOverflowAndChallengeBatch(t *testing.T) {
	// More results than requests with 429 + not_tried must not panic.
	jShort := Judge(
		Reply{
			Requests: []Request{{ID: "r0", URL: "https://a.example/", Host: "a.example"}},
			Limits:   Limits{Now: 1_000, DeadlineAt: 61_000},
		},
		[]map[string]any{
			{"status": float64(429), "outcome": "rate_limited", "retryAfter": "5"},
			{"outcome": "not_tried"},
		},
	)
	if len(jShort.Results) != 2 || jShort.Results[1].TryAnother {
		t.Fatalf("short requests with not_tried: %+v", jShort.Results)
	}

	// Empty hosts must not match each other in the not_tried loop or poison other empty-host challenges.
	jEmptyHost := Judge(
		Reply{
			Requests: []Request{{ID: "r0"}, {ID: "r1"}},
			Limits:   Limits{Now: 1_000, DeadlineAt: 61_000},
		},
		[]map[string]any{
			{"status": float64(429), "outcome": "rate_limited", "retryAfter": "5"},
			{"outcome": "not_tried"},
		},
	)
	if jEmptyHost.Results[1].TryAnother || jEmptyHost.Results[1].CoolNodeMs != 0 {
		t.Fatalf("empty host matched another empty host: %+v", jEmptyHost.Results[1])
	}
	jEmptyChallenge := Judge(
		Reply{
			Requests: []Request{{ID: "r0"}, {ID: "r1"}},
			Limits:   Limits{Now: 1_000, DeadlineAt: 61_000, PauseMs: DefaultPauseMs},
		},
		[]map[string]any{
			{"status": float64(403), "outcome": "challenge"},
			{"status": float64(0), "outcome": "error", "problem": "dial tcp: network is unreachable"},
		},
	)
	if !jEmptyChallenge.Results[1].TryAnother {
		t.Fatalf("empty-host challenge must not poison an unrelated empty-host node failure: %+v", jEmptyChallenge.Results[1])
	}

	// Huge/+Inf retryAfterMs must not overflow int64 to negative; NaN/<=0/<1 fall back to DefaultRateLimitWait;
	// small retryAfterMs still respects host health pause floor.
	for _, huge := range []float64{1e20, math.Inf(1)} {
		j := Judge(
			Reply{
				Requests: []Request{{ID: "r0", URL: "https://a.example/", Host: "a.example"}},
				Limits:   Limits{Now: 1_000, DeadlineAt: 61_000},
			},
			[]map[string]any{{"status": float64(429), "outcome": "rate_limited", "retryAfterMs": huge}},
		)
		v := j.Results[0].Verdict
		if !v.OverBudget || v.TryAnother || v.HostWaitMs != MaxCooldown.Milliseconds() || v.CoolNodeMs != MaxCooldown.Milliseconds() {
			t.Fatalf("huge retryAfterMs=%v produced %+v", huge, v)
		}
	}
	for _, bad := range []float64{math.NaN(), -5, 0, 0.5} {
		j := Judge(
			Reply{
				Requests: []Request{{ID: "r0", URL: "https://a.example/", Host: "a.example"}},
				Limits:   Limits{Now: 1_000, DeadlineAt: 61_000},
			},
			[]map[string]any{{"status": float64(429), "outcome": "rate_limited", "retryAfterMs": bad}},
		)
		v := j.Results[0].Verdict
		if v.HostWaitMs != DefaultRateLimitWait.Milliseconds() {
			t.Fatalf("bad retryAfterMs=%v: HostWaitMs=%d, want %d", bad, v.HostWaitMs, DefaultRateLimitWait.Milliseconds())
		}
	}
	jSmall := Judge(
		Reply{
			Requests: []Request{{ID: "r0", URL: "https://a.example/", Host: "a.example"}},
			Limits:   Limits{Now: 1_000, DeadlineAt: 61_000, PauseMs: DefaultPauseMs},
		},
		[]map[string]any{{"status": float64(429), "outcome": "rate_limited", "retryAfterMs": float64(1)}},
	)
	if jSmall.Results[0].HostWaitMs < 2_000 || jSmall.Results[0].CoolNodeMs <= NodeRateLimitCooldown.Milliseconds() {
		t.Fatalf("tiny retryAfterMs violated pause floor: %+v", jSmall.Results[0])
	}

	// Mixed [429, challenge, not_tried] across bare and www. variants of the same site must never fail over,
	// while a 429 on a different host in the same batch still may.
	jMix := Judge(
		Reply{
			Requests: []Request{
				{ID: "r0", URL: "https://www.shop.example.com/a", Host: "www.shop.example.com"},
				{ID: "r1", URL: "https://shop.example.com/b", Host: "shop.example.com"},
				{ID: "r2", URL: "https://shop.example.com/c", Host: "shop.example.com"},
				{ID: "r3", URL: "https://other.example.com/d", Host: "other.example.com"},
			},
			Limits: Limits{Now: 1_000, DeadlineAt: 61_000},
		},
		[]map[string]any{
			{"status": float64(429), "outcome": "rate_limited", "retryAfter": "5"},
			{"status": float64(403), "outcome": "challenge"},
			{"outcome": "not_tried"},
			{"status": float64(429), "outcome": "rate_limited", "retryAfter": "5"},
		},
	)
	for _, idx := range []int{0, 1, 2} {
		if jMix.Results[idx].TryAnother {
			t.Errorf("same-site result %d must not retry alongside a challenge: %+v", idx, jMix.Results[idx])
		}
	}
	if jMix.Results[0].CoolNodeMs <= 0 || !jMix.Results[0].Unpin {
		t.Errorf("req0 429 cooldown/unpin should still be recorded: %+v", jMix.Results[0])
	}
	if !jMix.Results[3].TryAnother {
		t.Errorf("different host req3 should still retry: %+v", jMix.Results[3])
	}

	// Intervening non-429 stop (e.g. 403 stop) between a 429 and not_tried must prevent not_tried from copying the 429 retry verdict.
	jStop := Judge(
		Reply{
			Requests: []Request{
				{ID: "r0", URL: "https://shop.example.com/a", Host: "shop.example.com"},
				{ID: "r1", URL: "https://shop.example.com/b", Host: "shop.example.com"},
				{ID: "r2", URL: "https://shop.example.com/c", Host: "shop.example.com"},
			},
			Limits: Limits{Now: 1_000, DeadlineAt: 61_000},
		},
		[]map[string]any{
			{"status": float64(429), "outcome": "rate_limited", "retryAfter": "5"},
			{"status": float64(403), "outcome": "stop"},
			{"outcome": "not_tried"},
		},
	)
	if jStop.Results[2].TryAnother || jStop.Results[2].CoolNodeMs != 0 {
		t.Fatalf("not_tried copied earlier 429 across intervening 403 stop: %+v", jStop.Results[2])
	}
}

func TestAttemptBudgetJobFailureRoutedReplyAndHelpers(t *testing.T) {
	maxSec, timeoutMs := AttemptBudget(60, 12_500, nil)
	if maxSec != 13 || timeoutMs != 23_000 {
		t.Fatalf("AttemptBudget(60, 12500, nil) = (%v, %d), want (13, 23000)", maxSec, timeoutMs)
	}
	maxSecLow, timeoutLow := AttemptBudget(60, 0, nil)
	if maxSecLow != 1 || timeoutLow != 11_000 {
		t.Fatalf("AttemptBudget(60, 0, nil) = (%v, %d), want (1, 11000)", maxSecLow, timeoutLow)
	}
	override := int64(42_000)
	_, timeoutOver := AttemptBudget(60, 12_500, &override)
	if timeoutOver != 42_000 {
		t.Fatalf("AttemptBudget override = %d, want 42000", timeoutOver)
	}
	if _, timeoutHigh := AttemptBudget(999, 999_000, nil); timeoutHigh != MaxJobTimeoutMs {
		t.Fatalf("AttemptBudget upper clamp = %d, want %d", timeoutHigh, MaxJobTimeoutMs)
	}

	if st, msg := JobFailure("site-1", "too_large", true); st != 413 || msg != "agent site-1 reply failed permanently: too_large" {
		t.Fatalf("JobFailure permanent too_large = (%d, %q)", st, msg)
	}
	if st, msg := JobFailure("site-1", "eof", false); st != 502 || msg != "agent site-1 reply failed: eof" {
		t.Fatalf("JobFailure transient = (%d, %q)", st, msg)
	}

	okOut := FormatRoutedReply(RoutedReplyInput{OK: true, SiteID: "s1+s2"})
	if okOut.Status != 200 || okOut.Via != "agent:s1+s2" {
		t.Fatalf("FormatRoutedReply ok = %+v", okOut)
	}
	rlOut := FormatRoutedReply(RoutedReplyInput{OK: false, Status: 429, Error: "rate_limited", Message: "wait", RetryAfterSec: 15})
	if rlOut.Status != 429 || rlOut.RetryAfter != "15" || rlOut.BodyText != `{"error":"rate_limited","message":"wait"}` {
		t.Fatalf("FormatRoutedReply 429 = %+v", rlOut)
	}

	nodes := []fleet.Node{
		{Candidate: fleet.Candidate{SiteID: "plain"}, MaxJobs: 1},
		{Candidate: fleet.Candidate{SiteID: "browser"}, Capabilities: []string{"browser-v1"}, MaxJobs: 1},
	}
	if !HasEligibleNode(nodes, "", true) || HasEligibleNode(nodes, "plain", true) || !HasEligibleNode(nodes, "PLAIN", false) {
		t.Fatal("HasEligibleNode filtering failed")
	}
	out := Assign(Round{
		Requests:     []Request{{ID: "r0", URL: "https://example.com/", Host: "example.com", NeedsBrowser: true}},
		Pending:      []int{0},
		Nodes:        nodes,
		NeedsBrowser: true,
		Now:          1_000,
	})
	if out.EligibleNodes != 1 || len(out.Batches) != 1 || out.Batches[0].SiteID != "browser" {
		t.Fatalf("Assign NeedsBrowser = %+v, want EligibleNodes=1 [browser]", out)
	}
	noBrowserOut := Assign(Round{
		Requests:     []Request{{ID: "r0", URL: "https://example.com/", Host: "example.com", NeedsBrowser: true}},
		Pending:      []int{0},
		Nodes:        []fleet.Node{{Candidate: fleet.Candidate{SiteID: "plain"}, MaxJobs: 1}},
		NeedsBrowser: true,
		Now:          1_000,
	})
	if noBrowserOut.EligibleNodes != 0 || len(noBrowserOut.Batches) != 0 {
		t.Fatalf("Assign with no browser node = %+v, want EligibleNodes=0", noBrowserOut)
	}
	if got := DistinctSites([]string{"b", "a", "b", "", "c"}); got != "b+a+c" {
		t.Fatalf("DistinctSites = %q, want b+a+c", got)
	}
	if !ValidRelayReplyStatus(true, float64(200)) || ValidRelayReplyStatus(false, float64(200)) || ValidRelayReplyStatus(true, "200") {
		t.Fatal("ValidRelayReplyStatus failed")
	}
	shape := ShapeOfReply()
	if shape.MaxFrameBytes != MaxFrameBytes || shape.MaxCallBytes != MaxCallBytes || shape.MaxRounds != MaxRounds || shape.MaxTurnsGivenBack != MaxTurnsGivenBack {
		t.Fatalf("ShapeOfReply missing dispatch bounds: %+v", shape)
	}
}

func TestEffectivePauseMsFloorsAtDefault(t *testing.T) {
	for _, tc := range []struct {
		in   int
		want int64
	}{
		{0, DefaultPauseMs},
		{1, DefaultPauseMs},
		{500, DefaultPauseMs},
		{2500, 2500},
		{MaxPauseMs + 5000, MaxPauseMs},
	} {
		if got := EffectivePauseMs(tc.in); got != tc.want {
			t.Errorf("EffectivePauseMs(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
	for _, tc := range []struct {
		body string
		want int64
	}{
		{`{"options":{"pauseMs":1},"requests":[{"url":"https://a.example/"}]}`, DefaultPauseMs},
		{`{"options":{"pauseMs":50},"requests":[{"url":"https://a.example/"}]}`, DefaultPauseMs},
		{`{"options":{"pauseMs":2500},"requests":[{"url":"https://a.example/"}]}`, 2500},
	} {
		call, refusal := Read(tc.body)
		if refusal != nil {
			t.Fatalf("Read(%s) refused: %+v", tc.body, refusal)
		}
		if call.PauseMs != tc.want {
			t.Errorf("Read(%s).PauseMs = %d, want %d", tc.body, call.PauseMs, tc.want)
		}
	}
}

func TestCanonicalStickyHost(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"www.example.com", "example.com"},
		{"  WWW.Example.COM. ", "example.com"},
		{"www.shop.example.com", "shop.example.com"},
		{"www.com", "www.com"},
		{"www.com.", "www.com"},
		{"example.com", "example.com"},
		{"", ""},
	} {
		if got := CanonicalStickyHost(tc.in); got != tc.want {
			t.Errorf("CanonicalStickyHost(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
