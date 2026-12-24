package websearch

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/rerank"
)

// testHub answers the calls of a search in the order they were asked for. Its clock moves only when a test says so.
type testHub struct {
	t      *testing.T
	health *Health
	now    int64
	answer func(h *testHub, c SearchCall) SearchEvent
	asked  []SearchCall
	stored []StoredList
	waited []int64
}

func (h *testHub) run(in SearchInput) *SearchReply {
	h.t.Helper()
	if h.health == nil {
		h.health = &Health{}
	}
	in.NowMs = h.now
	s, act := StartSearch(h.health, in)
	var open []SearchCall
	for range 100 {
		if act.Store != nil {
			h.stored = append(h.stored, *act.Store)
		}
		if act.Reply != nil {
			return act.Reply
		}
		open = append(open, act.Calls...)
		h.asked = append(h.asked, act.Calls...)
		// The Worker keeps the state as JSON between the steps.
		raw, err := json.Marshal(s)
		if err != nil {
			h.t.Fatal(err)
		}
		s = &Search{}
		if err := json.Unmarshal(raw, s); err != nil {
			h.t.Fatal(err)
		}
		ev := SearchEvent{}
		next := slices.IndexFunc(open, func(c SearchCall) bool { return !h.hangs(c) })
		if next < 0 {
			if act.WaitMs == 0 {
				h.t.Fatalf("the search waits for nothing: %s", raw)
			}
			h.now += act.WaitMs
			h.waited = append(h.waited, act.WaitMs)
		} else {
			ev = h.answer(h, open[next])
			ev.ID = open[next].ID
			open = slices.Delete(open, next, next+1)
		}
		ev.NowMs = h.now
		act = s.Step(h.health, ev)
	}
	h.t.Fatal("the search does not end")
	return nil
}

func (h *testHub) hangs(c SearchCall) bool { return h.answer(h, c).Failure == "hangs" }

func (h *testHub) providersAsked() []string {
	var out []string
	for _, c := range h.asked {
		if c.Provider != nil {
			out = append(out, c.Provider.Provider)
		}
	}
	return out
}

func searchFor(payload string, providers ...string) SearchInput {
	configured := map[string]bool{}
	for _, p := range providers {
		configured[p] = true
	}
	return SearchInput{
		PlanInput: PlanInput{Payload: json.RawMessage(payload), Configured: configured, SpendKnown: true},
		Vars:      map[string]string{"baseUrl": "https://searx.example.com"},
	}
}

const (
	serperHits = `{"organic":[{"title":"A","link":"https://a.example.com/","snippet":"a"},{"title":"B","link":"https://b.example.com/","snippet":"b"},{"title":"C","link":"https://c.example.com/","snippet":"c"}]}`
	braveHits  = `{"web":{"results":[{"title":"A","url":"https://a.example.com/","description":"a"},{"title":"D","url":"https://d.example.com/","description":"d"}]}}`
	searxHits  = `{"results":[{"url":"https://a.example.com/","title":"A","content":"a"},{"url":"https://b.example.com/","title":"B","content":"b"},{"url":"https://c.example.com/","title":"C","content":"c"}]}`
)

func hitsOf(_ *testHub, c SearchCall) SearchEvent {
	if c.Provider == nil {
		return SearchEvent{}
	}
	return SearchEvent{Status: 200, Body: map[string]string{"serper": serperHits, "brave": braveHits, "searxng": searxHits}[c.Provider.Provider]}
}

func urlsOf(r *SearchReply) []string {
	var out []string
	for _, hit := range r.Body["results"].([]Result) {
		out = append(out, hit.URL)
	}
	return out
}

func errorsOf(r *SearchReply) []ProviderError {
	failed, _ := r.Body["providerErrors"].([]ProviderError)
	return failed
}

func TestSearchFusesItsProviders(t *testing.T) {
	hub := &testHub{t: t, answer: hitsOf}
	reply := hub.run(searchFor(`{"query":"x","mode":"rrf"}`, "serper", "brave"))
	if reply.Status != 200 || reply.Via != "serper+brave" || urlsOf(reply)[0] != "https://a.example.com/" || len(urlsOf(reply)) != 4 {
		t.Fatalf("reply = %+v", reply)
	}
	if reply.Telemetry == nil || len(reply.Spend) != 2 || reply.Query != "x" {
		t.Fatalf("telemetry = %+v, spend = %+v", reply.Telemetry, reply.Spend)
	}
	if c := hub.asked[0].Provider; c.SecretEnv != "SERPER_API_KEY" || c.TimeoutMs == 0 {
		t.Fatalf("call = %+v", c)
	}
}

func TestSearchDoesNotDependOnWhoAnswersFirst(t *testing.T) {
	in := searchFor(`{"query":"x","mode":"rrf"}`, "serper", "brave")
	first := (&testHub{t: t, answer: hitsOf}).run(in)

	s, act := StartSearch(&Health{}, in)
	var last SearchAction
	for _, c := range slices.Backward(act.Calls) {
		ev := hitsOf(nil, c)
		ev.ID = c.ID
		last = s.Step(&Health{}, ev)
	}
	if last.Reply == nil || !reflect.DeepEqual(last.Reply.Body, first.Body) || last.Reply.Via != first.Via {
		t.Fatalf("\n%+v\n%+v", last.Reply, first)
	}
}

func TestSearchRefusals(t *testing.T) {
	in := searchFor(`{"query":""}`, "serper")
	in.Private = true
	if _, act := StartSearch(&Health{}, in); act.Reply.Status != 400 || act.Reply.Body["visibility"] != "private" {
		t.Fatalf("empty query: %+v", act.Reply)
	}
	if _, act := StartSearch(&Health{}, searchFor(`{"query":"x"}`)); act.Reply.Status != 503 || act.Reply.Body["retryable"] != true {
		t.Fatalf("no provider: %+v", act.Reply)
	}
}

func TestSearchTriesAgainInOtherWays(t *testing.T) {
	// Brave refuses the optional parameters on some plans.
	hub := &testHub{t: t, answer: func(h *testHub, c SearchCall) SearchEvent {
		if strings.Contains(c.Provider.URL, "extra_snippets") {
			return SearchEvent{Status: 422, Body: `{}`}
		}
		return hitsOf(h, c)
	}}
	if reply := hub.run(searchFor(`{"query":"x"}`, "brave")); len(urlsOf(reply)) != 2 || len(hub.asked) != 2 || errorsOf(reply) != nil {
		t.Fatalf("reduced request: %+v", reply.Body)
	}

	// The second replica answers when the first is down, and its HTML page when it has JSON turned off.
	in := searchFor(`{"query":"x"}`, "searxng")
	in.Vars["baseUrl"] = "https://one.example.com;https://two.example.com"
	const page = `<article class="result"><h3><a href="https://a.example.com/">A</a></h3><p class="content">a</p></article>`
	hub = &testHub{t: t, answer: func(_ *testHub, c SearchCall) SearchEvent {
		switch {
		case strings.HasPrefix(c.Provider.URL, "https://one."):
			return SearchEvent{Failure: "searxng_transport_error"}
		case strings.Contains(c.Provider.URL, "format=json"):
			return SearchEvent{Status: 403}
		}
		return SearchEvent{Status: 200, Body: page}
	}}
	if reply := hub.run(in); !slices.Equal(urlsOf(reply), []string{"https://a.example.com/"}) || len(hub.asked) != 3 || len(reply.Spend) != 1 {
		t.Fatalf("replica and HTML: %+v after %d calls", reply.Body, len(hub.asked))
	}

	// When the page does not help either, the first failure is the one to report.
	hub.answer = func(_ *testHub, c SearchCall) SearchEvent { return SearchEvent{Status: 403} }
	if reply := hub.run(searchFor(`{"query":"x"}`, "searxng")); !slices.Equal(errorsOf(reply), []ProviderError{{"searxng", "auth_rejected"}}) {
		t.Fatalf("errors = %+v", errorsOf(reply))
	}
}

func TestSearchKeepsRequestsToAProviderApart(t *testing.T) {
	health := &Health{}
	hub := &testHub{t: t, health: health, answer: hitsOf}
	in := searchFor(`{"query":"x"}`, "brave")
	hub.run(in)
	hub.run(in)
	if !slices.Equal(hub.waited, []int64{1050}) {
		t.Fatalf("waited %v", hub.waited)
	}
	if in.IsUnpaced = true; len(hub.run(in).Body) == 0 || len(hub.waited) != 1 {
		t.Fatalf("an unpaced search waited: %v", hub.waited)
	}
	in.IsUnpaced = false

	// A 429 stops the searches that wait for their turn too.
	hub.answer = func(*testHub, SearchCall) SearchEvent { return SearchEvent{Status: 429, RetryAfter: "20"} }
	s, act := StartSearch(health, searchInputAt(in, hub.now))
	if len(act.Calls) != 0 || act.WaitMs == 0 {
		t.Fatalf("the next search should wait for its turn: %+v", act)
	}
	health.coolDown("brave", hub.now+20_000)
	act = s.Step(health, SearchEvent{NowMs: hub.now + act.WaitMs})
	if act.Reply == nil || !slices.Equal(errorsOf(act.Reply), []ProviderError{{"brave", "cooling_down"}}) || act.Reply.Spend != nil {
		t.Fatalf("reply = %+v", act.Reply)
	}
	hub.now += 40_000
	if reply := hub.run(in); errorsOf(reply)[0].Error != "rate_limited" {
		t.Fatalf("errors = %+v", errorsOf(reply))
	}
	before := len(hub.asked)
	if reply := hub.run(in); errorsOf(reply)[0].Error != "cooling_down" || len(hub.asked) != before {
		t.Fatalf("asked during the pause: %+v", errorsOf(reply))
	}
}

func searchInputAt(in SearchInput, now int64) SearchInput {
	in.NowMs = now
	return in
}

func TestSearchProbesAProviderOnlyWhenItAsksIt(t *testing.T) {
	health := &Health{circuits: map[string]BreakerState{"tavily": {Failures: BreakerThreshold, OpenUntil: 1000}}}
	hub := &testHub{t: t, health: health, now: 2000, answer: hitsOf}
	// Tavily is the fallback here, and Serper finds enough.
	hub.run(searchFor(`{"query":"x"}`, "serper", "tavily"))
	if state := health.circuits["tavily"]; state.Probing || !slices.Equal(hub.providersAsked(), []string{"serper"}) {
		t.Fatalf("the probe is taken without a call: %+v, asked %v", state, hub.providersAsked())
	}
	if !health.mayAsk("tavily", 2000) || health.mayAsk("tavily", 2001) || !health.mayAsk("tavily", 2000+BreakerOpenMs) {
		t.Fatal("one probe at a time, and another one when the first never reports back")
	}
}

func TestSearchCache(t *testing.T) {
	cached := []Item{{URL: "https://a.example.com/", Title: "A"}}
	hub := &testHub{t: t, answer: func(h *testHub, c SearchCall) SearchEvent {
		if c.Cache != nil && c.Cache.Provider == "brave" {
			return SearchEvent{Stored: cached}
		}
		return hitsOf(h, c)
	}}
	in := searchFor(`{"query":"x","mode":"rrf"}`, "serper", "brave")
	in.CacheName = "cache:test"
	reply := hub.run(in)
	if !slices.Equal(hub.providersAsked(), []string{"serper"}) || len(hub.stored) != 1 || len(hub.stored[0].Items) != 3 || hub.stored[0].TTLMs == 0 {
		t.Fatalf("asked %v, stored %+v", hub.providersAsked(), hub.stored)
	}
	if reply.Via != "cache:test(brave)+serper" || reply.Body["cached"] != true || reply.Telemetry.Cache != "partial" || len(reply.Spend) != 1 {
		t.Fatalf("reply = %+v", reply)
	}

	in.Private = true
	before := len(hub.stored)
	reply = hub.run(in)
	if len(hub.stored) != before || reply.Telemetry != nil || reply.Query != "" || reply.Body["cached"] != false || len(reply.Spend) != 2 {
		t.Fatalf("a private search stays out of the cache and the statistics, and still costs: %+v", reply)
	}
}

func TestSearchReranks(t *testing.T) {
	answerModel := SearchEvent{Status: 200, Body: `{"results":[{"index":2,"relevance_score":0.97},{"index":0,"relevance_score":0.2},{"index":1,"relevance_score":0.1}]}`}
	hub := &testHub{t: t, answer: func(h *testHub, c SearchCall) SearchEvent {
		if c.Rerank != nil {
			return answerModel
		}
		return hitsOf(h, c)
	}}
	in := searchFor(`{"query":"x","rerank":true}`, "serper")
	in.HasRerankKey = true
	if reply := hub.run(in); urlsOf(reply)[0] != "https://c.example.com/" || reply.Attributes["search.rerank.applied"] != true {
		t.Fatalf("reranked: %v %v", urlsOf(reply), reply.Attributes)
	}
	answerModel = SearchEvent{Failure: "timeout"}
	if reply := hub.run(in); urlsOf(reply)[0] != "https://a.example.com/" || reply.Attributes["search.rerank.fallback"] != "timeout" {
		t.Fatalf("a failure keeps the order: %v %v", urlsOf(reply), reply.Attributes)
	}
	in.HasRerankKey = false
	if reply := hub.run(in); !slices.Contains(reply.Body["unhonoredOptions"].([]string), "rerank") {
		t.Fatalf("no key: %v", reply.Body["unhonoredOptions"])
	}
	// What the providers cost counts against the caller's budget.
	in = searchFor(`{"query":"x","rerank":true,"budgetUsd":0.001}`, "serper")
	in.HasRerankKey = true
	if reply := hub.run(in); reply.Attributes["search.rerank.fallback"] != "budget_exhausted" {
		t.Fatalf("budget: %v", reply.Attributes)
	}
}

func TestSearchDoesNotWaitLongForASlowSiteMap(t *testing.T) {
	onSite := `{"organic":[{"title":"A","link":"https://docs.example.com/a"},{"title":"B","link":"https://docs.example.com/b"},{"title":"C","link":"https://docs.example.com/c"}]}`
	isDown := false
	hub := &testHub{t: t, answer: func(_ *testHub, c SearchCall) SearchEvent {
		switch {
		case c.Node == nil:
			return SearchEvent{Status: 200, Body: onSite}
		case isDown:
			return SearchEvent{Failure: "unavailable"}
		}
		return SearchEvent{Failure: "hangs"}
	}}
	in := searchFor(`{"query":"site:docs.example.com install"}`, "serper")
	in.AllowLiveFetch = true
	if reply := hub.run(in); len(urlsOf(reply)) != 3 || !slices.Equal(hub.waited, []int64{siteMapGraceMs}) {
		t.Fatalf("waited %v for %v", hub.waited, urlsOf(reply))
	}
	isDown = true
	if reply := hub.run(in); !slices.Equal(errorsOf(reply), []ProviderError{{"edge-map:docs.example.com", "unavailable"}}) {
		t.Fatalf("errors = %+v", errorsOf(reply))
	}
}

func TestSearchGuessesAWikipediaArticle(t *testing.T) {
	hub := &testHub{t: t, answer: func(_ *testHub, c SearchCall) SearchEvent {
		if c.Node != nil {
			return SearchEvent{Status: 200, Via: "node-1", FinalURL: "https://en.wikipedia.org/wiki/Alan_Turing"}
		}
		return SearchEvent{Status: 200, Body: `{"organic":[]}`}
	}}
	in := searchFor(`{"query":"Alan Turing","wikipedia":true}`, "serper")
	in.AllowLiveFetch, in.Private = true, true
	reply := hub.run(in)
	if !slices.Equal(urlsOf(reply), []string{"https://en.wikipedia.org/wiki/Alan_Turing"}) || !strings.HasSuffix(reply.Via, "wikipedia-direct:node-1") {
		t.Fatalf("reply = %+v", reply)
	}
	node := hub.asked[len(hub.asked)-1].Node
	if node.Path != "/v1/scrape" || node.Payload["ephemeral"] != true || node.Payload["visibility"] != "private" {
		t.Fatalf("call = %+v", node)
	}
}

func TestSearchReadsPagesAndMarksInjectedOnes(t *testing.T) {
	hub := &testHub{t: t, answer: func(h *testHub, c SearchCall) SearchEvent {
		if c.Node != nil {
			return SearchEvent{Status: 200, Via: "node-1", Pages: []PageMarkup{{URL: "https://b.example.com/", Triggers: []string{"role"}}, {URL: "https://a.example.com/"}}}
		}
		return hitsOf(h, c)
	}}
	in := searchFor(`{"query":"x","include_raw_content":true,"chunks_per_source":99}`, "serper")
	in.AllowLiveFetch = true
	reply := hub.run(in)
	node := hub.asked[len(hub.asked)-1].Node
	if node.Payload["chunksPerSource"] != float64(10) && node.Payload["chunksPerSource"] != 10 || node.Texts["https://a.example.com/"] != "A\na" {
		t.Fatalf("call = %+v", node)
	}
	if reply.Via != "serper+node-1" || len(urlsOf(reply)) != 3 || reply.Body["results"].([]Result)[1].PromptInjection == nil {
		t.Fatalf("reply = %+v", reply)
	}
	in.Payload = json.RawMessage(`{"query":"x","include_raw_content":true,"checkPromptInjection":true}`)
	if reply := hub.run(in); slices.Contains(urlsOf(reply), "https://b.example.com/") || len(urlsOf(reply)) != 2 {
		t.Fatalf("flagged results stay: %v", urlsOf(reply))
	}
	in.AllowLiveFetch = false
	before := len(hub.asked)
	if hub.run(in); len(hub.asked) != before+1 {
		t.Fatal("a caller without live fetch must not have pages read")
	}
}

func TestSearchStopsAtItsTimeout(t *testing.T) {
	hub := &testHub{t: t, answer: func(h *testHub, c SearchCall) SearchEvent {
		if h.now == 0 && c.Provider.Provider == "serper" {
			if c.Provider.TimeoutMs != 2000 {
				t.Errorf("timeout = %d", c.Provider.TimeoutMs)
			}
		}
		return SearchEvent{Failure: "TimeoutError"}
	}}
	s, act := StartSearch(&Health{}, searchInputAt(searchFor(`{"query":"x","timeoutMs":2000}`, "serper", "brave", "tavily"), 0))
	ev := hub.answer(hub, act.Calls[0])
	ev.ID, ev.NowMs = act.Calls[0].ID, 2000
	if act = s.Step(&Health{}, ev); act.Reply == nil || errorsOf(act.Reply)[0] != (ProviderError{"serper", "timeout"}) {
		t.Fatalf("action = %+v", act)
	}
}

func TestSearchPacingQueueLatencyAndTimeoutBounds(t *testing.T) {
	// (a) Queue wait time must not count toward CallRecord.Ms / SoftFailure and falsely trip the breaker.
	h := &Health{}
	braveOK := `{"web":{"results":[{"url":"https://a.example.com","title":"A","description":"a"}]}}`
	for i := range BreakerThreshold + 1 {
		base := int64(i * 20_000)
		h.nextAt = map[string]int64{"brave": base + 9_000}
		s, act := StartSearch(h, searchInputAt(searchFor(`{"query":"x","providers":["brave"]}`, "brave"), base))
		if act.WaitMs != 9_000 || len(act.Calls) != 0 {
			t.Fatalf("iter %d start = %+v, want WaitMs=9000 and no calls", i, act)
		}
		act = s.Step(h, SearchEvent{NowMs: base + 9_000})
		if len(act.Calls) != 1 || act.Calls[0].Provider == nil {
			t.Fatalf("iter %d after wait = %+v, want 1 brave call", i, act)
		}
		act = s.Step(h, SearchEvent{ID: act.Calls[0].ID, NowMs: base + 9_150, Status: 200, Body: braveOK})
		if act.Reply == nil {
			t.Fatalf("iter %d expected final reply", i)
		}
		var braveStep *TraceStep
		for _, step := range act.Reply.Body["trace"].([]TraceStep) {
			if step.Step == "brave" {
				braveStep = &step
				break
			}
		}
		if braveStep == nil || braveStep.Ms != 150 || h.circuits["brave"].Failures != 0 || BreakerLabel(h.circuits["brave"], base+9_150) != "closed" {
			t.Fatalf("iter %d trace = %+v, breaker = %+v, want brave ms=150 failures=0 closed", i, act.Reply.Body["trace"], h.circuits["brave"])
		}
	}

	// (b) Pacing slot beyond timeoutMs fails immediately without advancing nextAt or sending a 1ms call.
	h2 := &Health{nextAt: map[string]int64{"brave": 2_500}}
	_, act := StartSearch(h2, searchInputAt(searchFor(`{"query":"x","timeoutMs":1000,"providers":["brave"]}`, "brave"), 1_000))
	if act.Reply == nil || act.WaitMs != 0 || len(act.Calls) != 0 {
		t.Fatalf("expected immediate timeout reply, got %+v", act)
	}
	if !slices.Equal(errorsOf(act.Reply), []ProviderError{{"brave", "timeout"}}) {
		t.Fatalf("errors = %+v, want brave timeout", errorsOf(act.Reply))
	}
	if h2.nextAt["brave"] != 2_500 {
		t.Fatalf("nextAt advanced to %d, want unchanged 2500", h2.nextAt["brave"])
	}

	// (c) Rerank skips with fallback="timeout" instead of issuing a doomed 1ms call when now >= until.
	in := searchInputAt(searchFor(`{"query":"x","timeoutMs":1000,"rerank":true}`, "serper"), 0)
	in.HasRerankKey, in.RerankModel = true, "cohere/rerank-5-fast"
	s3, act3 := StartSearch(&Health{}, in)
	if len(act3.Calls) != 1 {
		t.Fatalf("start calls = %+v", act3.Calls)
	}
	serperOK := `{"organic":[{"link":"https://a.example.com","title":"A","snippet":"a"},{"link":"https://b.example.com","title":"B","snippet":"b"}]}`
	act3 = s3.Step(&Health{}, SearchEvent{ID: act3.Calls[0].ID, NowMs: 1_200, Status: 200, Body: serperOK})
	if act3.Reply == nil || len(act3.Calls) != 0 {
		t.Fatalf("expected immediate reply without rerank call when past deadline, got %+v", act3)
	}
	info, _ := act3.Reply.Body["rerank"].(*rerank.Info)
	if info == nil || info.Fallback != "timeout" {
		t.Fatalf("rerank info = %+v, want Fallback=timeout", info)
	}
}

func TestSearchReturnsErrorWhenAllAttemptedExternalProvidersFail(t *testing.T) {
	// (a) Upstream HTTP 500 across all attempted providers -> 502, ok=false, retryable=false, preserving providerErrors.
	hub500 := &testHub{t: t, answer: func(_ *testHub, c SearchCall) SearchEvent {
		return SearchEvent{Status: 500, Body: "upstream exploded"}
	}}
	reply500 := hub500.run(searchFor(`{"query":"all fail","mode":"rrf"}`, "serper", "brave"))
	if reply500.Status != 502 || reply500.Body["ok"] != false || reply500.Body["error"] != "search_providers_failed" || reply500.Body["retryable"] != false {
		t.Fatalf("all 500 reply: status=%d body=%+v", reply500.Status, reply500.Body)
	}
	if len(errorsOf(reply500)) != 2 {
		t.Fatalf("expected 2 providerErrors preserved, got %+v", errorsOf(reply500))
	}

	// (b) Transient failures only (timeout/rate_limited) -> 503, ok=false, retryable=true, preserving providerErrors.
	hubTransient := &testHub{t: t, answer: func(_ *testHub, c SearchCall) SearchEvent {
		if c.Provider != nil && c.Provider.Provider == "serper" {
			return SearchEvent{Status: 429, RetryAfter: "3", Body: "rate limit"}
		}
		return SearchEvent{Failure: "TimeoutError"}
	}}
	reply503 := hubTransient.run(searchFor(`{"query":"transient fail","mode":"rrf"}`, "serper", "brave"))
	if reply503.Status != 503 || reply503.Body["ok"] != false || reply503.Body["error"] != "search_providers_failed" || reply503.Body["retryable"] != true {
		t.Fatalf("all transient reply: status=%d body=%+v", reply503.Status, reply503.Body)
	}
	if len(errorsOf(reply503)) != 2 {
		t.Fatalf("expected 2 providerErrors preserved, got %+v", errorsOf(reply503))
	}

	// (c) A provider succeeding with zero organic hits is still a valid 200 ok=true search.
	hubEmpty := &testHub{t: t, answer: func(_ *testHub, c SearchCall) SearchEvent {
		return SearchEvent{Status: 200, Body: `{"organic":[]}`}
	}}
	replyEmpty := hubEmpty.run(searchFor(`{"query":"no matches"}`, "serper"))
	if replyEmpty.Status != 200 || replyEmpty.Body["ok"] != true {
		t.Fatalf("empty 200 reply: status=%d body=%+v", replyEmpty.Status, replyEmpty.Body)
	}

	// (d) Partial failure (one fails, one succeeds with hits) stays 200 ok=true with providerErrors.
	hubPartial := &testHub{t: t, answer: func(h *testHub, c SearchCall) SearchEvent {
		if c.Provider != nil && c.Provider.Provider == "serper" {
			return SearchEvent{Status: 500, Body: "err"}
		}
		return hitsOf(h, c)
	}}
	replyPartial := hubPartial.run(searchFor(`{"query":"partial","mode":"rrf"}`, "serper", "brave"))
	if replyPartial.Status != 200 || replyPartial.Body["ok"] != true || len(errorsOf(replyPartial)) != 1 || len(urlsOf(replyPartial)) == 0 {
		t.Fatalf("partial reply: status=%d body=%+v", replyPartial.Status, replyPartial.Body)
	}

	// (e) Once circuit breaker opens for every configured provider (dropped into Plan.Skipped),
	// search still returns 503 search_providers_failed with providerErrors (never flipping back to 200 ok=true).
	breakerHub := &testHub{t: t, answer: func(_ *testHub, c SearchCall) SearchEvent {
		return SearchEvent{Status: 500, Body: "down"}
	}}
	for i := range BreakerThreshold {
		r := breakerHub.run(searchFor(`{"query":"open breaker"}`, "serper"))
		if r.Status != 502 {
			t.Fatalf("failure %d: got status=%d, want 502", i+1, r.Status)
		}
	}
	openReply := breakerHub.run(searchFor(`{"query":"after breaker opens"}`, "serper"))
	if openReply.Status != 503 || openReply.Body["ok"] != false || openReply.Body["error"] != "search_providers_failed" || openReply.Body["retryable"] != true {
		t.Fatalf("open breaker reply: status=%d body=%+v", openReply.Status, openReply.Body)
	}
	if errs := errorsOf(openReply); len(errs) != 1 || errs[0] != (ProviderError{"serper", "breaker_open"}) {
		t.Fatalf("open breaker providerErrors = %+v, want [{serper breaker_open}]", errs)
	}

	// (f) Budget cap dropping every configured provider returns 502 search_providers_failed with budget_exceeded.
	budgetHub := &testHub{t: t, answer: hitsOf}
	budgetReply := budgetHub.run(searchFor(`{"query":"over budget","budgetUsd":0.0001}`, "serper"))
	if budgetReply.Status != 502 || budgetReply.Body["ok"] != false || budgetReply.Body["error"] != "search_providers_failed" {
		t.Fatalf("budget exceeded reply: status=%d body=%+v", budgetReply.Status, budgetReply.Body)
	}
	if errs := errorsOf(budgetReply); len(errs) != 1 || errs[0] != (ProviderError{"serper", "budget_exceeded"}) {
		t.Fatalf("budget exceeded providerErrors = %+v, want [{serper budget_exceeded}]", errs)
	}

	// (g) Mixed failure: one provider fails with 500 while another is dropped by budget cap -> both preserved in providerErrors.
	mixedHub := &testHub{t: t, answer: func(_ *testHub, c SearchCall) SearchEvent {
		return SearchEvent{Status: 500, Body: "down"}
	}}
	mixedReply := mixedHub.run(searchFor(`{"query":"mixed fail","mode":"rrf","budgetUsd":0.002}`, "serper", "brave"))
	if mixedReply.Status != 502 || mixedReply.Body["ok"] != false || mixedReply.Body["error"] != "search_providers_failed" {
		t.Fatalf("mixed fail reply: status=%d body=%+v", mixedReply.Status, mixedReply.Body)
	}
	errs := errorsOf(mixedReply)
	if !slices.Contains(errs, ProviderError{"serper", "upstream_error"}) || !slices.Contains(errs, ProviderError{"brave", "budget_exceeded"}) {
		t.Fatalf("mixed fail providerErrors = %+v, want both serper upstream_error and brave budget_exceeded", errs)
	}
}

func TestSearchEchoesModeAndZeroHitProviderTrace(t *testing.T) {
	hub := &testHub{t: t, answer: func(h *testHub, c SearchCall) SearchEvent {
		if c.Provider != nil && c.Provider.Provider == "brave" {
			return SearchEvent{Status: 200, Body: `{"web":{"results":[]}}`}
		}
		return hitsOf(h, c)
	}}
	reply := hub.run(searchFor(`{"query":"edgefetch","mode":"rrf","trace":true}`, "serper", "brave"))
	if reply.Status != 200 || reply.Body["ok"] != true {
		t.Fatalf("reply: status=%d body=%+v", reply.Status, reply.Body)
	}
	if reply.Body["mode"] != "rrf" {
		t.Fatalf("expected top-level mode=rrf, got %#v", reply.Body["mode"])
	}
	raw, err := json.Marshal(reply.Body["trace"])
	if err != nil {
		t.Fatalf("marshal trace: %v", err)
	}
	var steps []map[string]any
	if err := json.Unmarshal(raw, &steps); err != nil {
		t.Fatalf("unmarshal trace: %v", err)
	}
	foundBraveZero := false
	for _, st := range steps {
		if st["step"] == "brave" {
			hitsVal, hasHits := st["hits"]
			if !hasHits || hitsVal != float64(0) {
				t.Fatalf("expected brave step to serialize hits:0, got %#v", st)
			}
			foundBraveZero = true
		}
	}
	if !foundBraveZero {
		t.Fatalf("expected brave step in trace, got %s", string(raw))
	}
}
