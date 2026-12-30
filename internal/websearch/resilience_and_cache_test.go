package websearch

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRetryAfterMsAndBodyFieldBounds(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	// Huge numeric Retry-After values cap to MaxRateLimitCooldownMs without negative overflow.
	for _, hdr := range []string{"1e30", "10000000000", "999999999"} {
		if got := RetryAfterMs(hdr, now); got != MaxRateLimitCooldownMs {
			t.Errorf("RetryAfterMs(%q) = %d, want %d", hdr, got, MaxRateLimitCooldownMs)
		}
	}
	if got := RetryAfterMs("0.1", now); got != minRateLimitCooldownMs {
		t.Errorf("RetryAfterMs(0.1) = %d, want %d", got, minRateLimitCooldownMs)
	}

	// Far-future HTTP date caps cleanly before int cast (safe on 32-bit and 64-bit).
	if got := RetryAfterMs("Thu, 31 Dec 2099 23:59:59 GMT", now); got != MaxRateLimitCooldownMs {
		t.Errorf("RetryAfterMs(2099 date) = %d, want %d", got, MaxRateLimitCooldownMs)
	}
	if got := RetryAfterMs(now.Add(500*time.Millisecond).Format(time.RFC1123), now); got != DefaultRateLimitCooldownMs {
		// RFC1123 has 1-second resolution; 500ms rounds down to now (d <= 0 -> default).
		t.Errorf("RetryAfterMs(truncated RFC1123) = %d, want %d", got, DefaultRateLimitCooldownMs)
	}
	if got := RetryAfterMs(now.Add(1*time.Second).Format(time.RFC1123), now); got != minRateLimitCooldownMs {
		t.Errorf("RetryAfterMs(1s RFC1123) = %d, want %d", got, minRateLimitCooldownMs)
	}

	// RetryAfterBodyField on ceramic enforces both minRateLimitCooldownMs floor and MaxRateLimitCooldownMs cap.
	tiny := ParseReply("ceramic", Input{Query: "q"}, 429, "", []byte(`{"retry_after_seconds":0.05}`))
	if !tiny.RateLimited || tiny.RetryAfterMs != minRateLimitCooldownMs {
		t.Fatalf("tiny body retry_after_seconds: got %+v, want retryAfterMs=%d", tiny, minRateLimitCooldownMs)
	}
	huge := ParseReply("ceramic", Input{Query: "q"}, 429, "", []byte(`{"retry_after_seconds":1e30}`))
	if !huge.RateLimited || huge.RetryAfterMs != MaxRateLimitCooldownMs {
		t.Fatalf("huge body retry_after_seconds: got %+v, want retryAfterMs=%d", huge, MaxRateLimitCooldownMs)
	}
}

func TestSendQueuedAbortedRetryReportsFailureAndPreservesCost(t *testing.T) {
	// Put brave into half-open state so the first attempt acts as a probe.
	health := &Health{
		circuits: map[string]BreakerState{
			"brave": {Failures: BreakerThreshold, OpenUntil: 500},
		},
	}
	in := searchInputAt(searchFor(`{"query":"x","providers":["brave"]}`, "brave"), 1_000)
	s, act := StartSearch(health, in)
	if len(act.Calls) != 1 || act.Calls[0].Provider == nil {
		t.Fatalf("expected initial brave probe call, got %+v", act)
	}

	// Attempt 1 replies 422 -> schedules a reduced-param retry, queued behind brave's 1050ms pacing gap.
	act = s.Step(health, SearchEvent{ID: act.Calls[0].ID, NowMs: 1_100, Status: 422, Body: `{}`})
	if len(act.Calls) != 0 || act.WaitMs == 0 {
		t.Fatalf("expected queued brave retry with WaitMs > 0, got %+v", act)
	}

	// Round-trip Search state through JSON as the Worker does between steps.
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal search: %v", err)
	}
	s = &Search{}
	if err := json.Unmarshal(raw, s); err != nil {
		t.Fatalf("unmarshal search: %v", err)
	}

	// Before the queued retry fires, another call puts brave into cooldown.
	health.coolDown("brave", 1_100+20_000)
	act = s.Step(health, SearchEvent{NowMs: 1_100 + act.WaitMs})
	if act.Reply == nil {
		t.Fatalf("expected final reply after aborted queued retry, got %+v", act)
	}
	// Prior attempt cost must be preserved in Spend and costUsd (not dropped as skipped).
	if len(act.Reply.Spend) != 1 || act.Reply.Spend[0].Provider != "brave" || act.Reply.Spend[0].CostUSD != CostOf("brave") {
		t.Fatalf("expected brave spend preserved (%v), got %+v", CostOf("brave"), act.Reply.Spend)
	}
	if cost, _ := act.Reply.Body["costUsd"].(float64); cost != CostOf("brave") {
		t.Fatalf("expected costUsd=%v, got %v", CostOf("brave"), act.Reply.Body["costUsd"])
	}
	// Half-open probe failure must have been reported to the breaker, reopening it.
	br := health.circuits["brave"]
	if br.Probing || br.Failures != BreakerThreshold+1 || br.OpenUntil <= 1_100+act.WaitMs {
		t.Fatalf("expected reopened circuit after failed probe retry abort, got %+v", br)
	}
}

func TestSearxngHTMLFallbackRateLimitAndReplicaFailover(t *testing.T) {
	// (a) HTTP 429 during HTML fallback returns RateLimited with RetryAfterMs and activates cooldown.
	health := &Health{}
	hub := &testHub{
		t:      t,
		health: health,
		now:    10_000,
		answer: func(_ *testHub, c SearchCall) SearchEvent {
			if strings.Contains(c.Provider.URL, "format=json") {
				return SearchEvent{Status: 403}
			}
			return SearchEvent{Status: 429, RetryAfter: "30"}
		},
	}
	reply := hub.run(searchFor(`{"query":"x"}`, "searxng"))
	if !slices.Equal(errorsOf(reply), []ProviderError{{"searxng", "rate_limited"}}) {
		t.Fatalf("expected rate_limited on HTML fallback 429, got %+v", errorsOf(reply))
	}
	if health.coolUntil["searxng"] != hub.now+30_000 {
		t.Fatalf("expected searxng coolUntil=%d, got %d", hub.now+30_000, health.coolUntil["searxng"])
	}

	// (b) When replica 0 fails both JSON and HTML fallback, failover resets JSONFailure and tries replica 1.
	in := searchFor(`{"query":"x"}`, "searxng")
	in.Vars["baseUrl"] = "https://one.example.com;https://two.example.com"
	hub2 := &testHub{
		t: t,
		answer: func(_ *testHub, c SearchCall) SearchEvent {
			switch {
			case strings.HasPrefix(c.Provider.URL, "https://one.") && strings.Contains(c.Provider.URL, "format=json"):
				return SearchEvent{Status: 403}
			case strings.HasPrefix(c.Provider.URL, "https://one."):
				return SearchEvent{Status: 500}
			default:
				return SearchEvent{Status: 200, Body: searxHits}
			}
		},
	}
	reply2 := hub2.run(in)
	if reply2.Status != 200 || len(urlsOf(reply2)) != 3 || len(hub2.asked) != 3 {
		t.Fatalf("expected failover to replica 1 after replica 0 HTML failure: status=%d urls=%v asked=%d", reply2.Status, urlsOf(reply2), len(hub2.asked))
	}
	if !strings.HasPrefix(hub2.asked[2].Provider.URL, "https://two.example.com/") || !strings.Contains(hub2.asked[2].Provider.URL, "format=json") {
		t.Fatalf("expected 3rd call to hit replica 1 JSON endpoint, got %q", hub2.asked[2].Provider.URL)
	}
}

func TestHealthCoolDownMonotonicAndReserveAtomic(t *testing.T) {
	var h Health
	h.coolDown("brave", 60_000)
	h.coolDown("brave", 15_000)
	if h.coolUntil["brave"] != 60_000 {
		t.Fatalf("shorter coolDown overwrote longer cooldown: got %d, want 60000", h.coolUntil["brave"])
	}
	h.coolDown("brave", 90_000)
	if h.coolUntil["brave"] != 90_000 {
		t.Fatalf("longer coolDown did not extend cooldown: got %d, want 90000", h.coolUntil["brave"])
	}

	// Concurrent coolDown and reserve under -race.
	var h2 Health
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(2)
		go func(n int) {
			defer wg.Done()
			h2.coolDown("serper", int64(5_000+n*100))
		}(i)
		go func() {
			defer wg.Done()
			_, _ = h2.reserve("serper", 100, 1_000, 0)
		}()
	}
	wg.Wait()
	if h2.coolUntil["serper"] != 6_500 {
		t.Fatalf("expected max coolUntil=6500, got %d", h2.coolUntil["serper"])
	}
	beforeNext := h2.nextAt["serper"]
	if _, fail := h2.reserve("serper", 100, 2_000, 0); !strings.Contains(fail, "cooldown") || h2.nextAt["serper"] != beforeNext {
		t.Fatalf("expected reserve blocked during cooldown without advancing nextAt: fail=%q nextAt=%d->%d", fail, beforeNext, h2.nextAt["serper"])
	}
}

func TestCacheMaterialIncludesCountAndEngine(t *testing.T) {
	k5 := CacheMaterial("serper", Input{Query: "golang", Count: 5})
	k10 := CacheMaterial("serper", Input{Query: "golang", Count: 10})
	k0 := CacheMaterial("serper", Input{Query: "golang", Count: 0})
	if k5 == k10 || k5 == k0 || k10 == k0 {
		t.Fatalf("expected distinct CacheMaterial for Count 0/5/10: %q / %q / %q", k0, k5, k10)
	}

	kExa := CacheMaterial("cloudflare", Input{Query: "golang", Count: 10, Vars: map[string]string{"engine": "exa"}})
	kExaUpper := CacheMaterial("cloudflare", Input{Query: "golang", Count: 10, Vars: map[string]string{"engine": "EXA"}})
	kLinkup := CacheMaterial("cloudflare", Input{Query: "golang", Count: 10, Vars: map[string]string{"engine": "linkup"}})
	kNone := CacheMaterial("cloudflare", Input{Query: "golang", Count: 10})
	if kExa != kExaUpper {
		t.Fatalf("expected case-insensitive engine normalization: %q vs %q", kExa, kExaUpper)
	}
	if kExa == kLinkup || kExa == kNone {
		t.Fatalf("expected distinct CacheMaterial for cloudflare engines: exa=%q linkup=%q none=%q", kExa, kLinkup, kNone)
	}

	// MakePlan propagates both Count and CloudflareEngine into CacheKeys.
	pExa := MakePlan(PlanInput{
		Payload:          []byte(`{"query":"golang","maxResults":5}`),
		Configured:       map[string]bool{"cloudflare": true},
		CloudflareEngine: "exa",
	})
	pLinkup := MakePlan(PlanInput{
		Payload:          []byte(`{"query":"golang","maxResults":5}`),
		Configured:       map[string]bool{"cloudflare": true},
		CloudflareEngine: "linkup",
	})
	pMore := MakePlan(PlanInput{
		Payload:          []byte(`{"query":"golang","maxResults":10}`),
		Configured:       map[string]bool{"cloudflare": true},
		CloudflareEngine: "exa",
	})
	if pExa.CacheKeys["cloudflare"] == pLinkup.CacheKeys["cloudflare"] {
		t.Fatalf("MakePlan CacheKeys must differ across CloudflareEngine: %q", pExa.CacheKeys["cloudflare"])
	}
	if pExa.CacheKeys["cloudflare"] == pMore.CacheKeys["cloudflare"] {
		t.Fatalf("MakePlan CacheKeys must differ across maxResults: %q", pExa.CacheKeys["cloudflare"])
	}
}
