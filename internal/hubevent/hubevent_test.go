package hubevent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestForReply(t *testing.T) {
	var reply Reply
	if err := json.Unmarshal([]byte(`{"source":"scrape","target":"auto","via":"agent:one","httpStatus":200,"results":[
		{"id":"1","url":"https://me:pw@store.example.com/p?api_key=SECRET#x","kind":"page","status":200,"outcome":"ok","bytes":10,"durationMs":20,
		 "blockedTrackers":5,"timing":{"ttfbMs":4,"reused":true,"proto":"h2"},
		 "trace":[{"step":"robots_bypass","host":"Store.example.com"},{"step":"robots_bypass","host":"store.example.com"},{"step":"other","host":"x"}]},
		{"url":"https://a.example.com/429","status":429,"outcome":"rate_limited"},
		{"url":"https://a.example.com/402","status":402,"outcome":"payment_required"},
		{"url":"https://a.example.com/403","status":403,"outcome":"challenge"},
		{"url":"https://a.example.com/disallowed","status":200,"outcome":"content_signal_disallowed"},
		{"url":"https://a.example.com/502","status":502,"outcome":"stop"},
		{"url":"https://a.example.com/500","status":500,"outcome":"ok","problem":"server error"},
		{"url":"https://a.example.com/none"}
	]}`), &reply); err != nil {
		t.Fatal(err)
	}
	events := ForReply(reply)
	if len(events) != 9 {
		t.Fatalf("%d entries, want one per request and one for robots.txt", len(events))
	}
	if events[0].Name != "robots_bypass_used" || events[0].Details["hosts"] != "store.example.com" {
		t.Errorf("robots.txt entry = %+v", events[0])
	}
	if want := "[scrape] 200 ok via agent:one — https://store.example.com/p (20ms, ttfb=4ms, H2-reused, blocked=5)"; events[1].Summary != want {
		t.Errorf("summary = %q\nwant      %q", events[1].Summary, want)
	}
	if events[1].Details["blockedTrackers"] != 5 {
		t.Errorf("blockedTrackers detail = %#v, want 5", events[1].Details["blockedTrackers"])
	}
	if events[3].Details["outcome"] != "payment_required" || events[5].Details["outcome"] != "content_signal_disallowed" {
		t.Errorf("outcomes = %v, %v", events[3].Details["outcome"], events[5].Details["outcome"])
	}
	for i, want := range []string{Warn, Info, Warn, Warn, Warn, Warn, Warn, Error, Error} {
		if events[i].Level != want {
			t.Errorf("entry %d (%s) is %s, want %s", i, events[i].Summary, events[i].Level, want)
		}
	}
	if events[7].Details["problem"] != "server error" {
		t.Errorf("details = %v", events[7].Details)
	}
	if all, _ := json.Marshal(events); strings.Contains(string(all), "SECRET") || strings.Contains(string(all), "pw@") {
		t.Errorf("a secret of an address is in the log: %s", all)
	}
}

func TestForReplyWithoutResults(t *testing.T) {
	got := ForReply(Reply{Via: "hub", Target: "agent", HTTPStatus: 503})
	if len(got) != 1 || got[0].Level != Error || got[0].Summary != "HTTP 503 via hub" {
		t.Errorf("got %+v", got)
	}
	if got := ForReply(Reply{Source: "mcp", Via: "hub", HTTPStatus: 200}); got[0].Level != Info || got[0].Summary != "[mcp] HTTP 200 via hub" {
		t.Errorf("got %+v", got)
	}
}

func TestLongReplyGetsTenEntries(t *testing.T) {
	long := "https://x.example/" + strings.Repeat("ü", 100)
	got := ForReply(Reply{Via: "a", Results: make([]Fetch, 25)})
	if len(got) != 10 {
		t.Errorf("%d entries", len(got))
	}
	if cut := cut(long, 139); len(cut) != 138 || strings.ContainsRune(cut, '\uFFFD') {
		t.Errorf("cut to %d bytes: %q", len(cut), cut)
	}
}
