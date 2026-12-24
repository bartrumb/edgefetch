package websearch

import (
	"testing"
)

func TestV2911PrivateTenantCacheAndDocTwinDedup(t *testing.T) {
	// 1. OAuth member (Private=true, UserID="gh_alice", no explicit visibility:"private") caches under private:gh_alice:...
	// while another user gh_bob and explicit visibility:"private" stay completely isolated.
	cacheStore := map[string][]Item{}
	providerCalls := 0
	runFor := func(payloadJSON, userID string, private bool) *SearchReply {
		t.Helper()
		hub := &testHub{t: t, answer: func(h *testHub, c SearchCall) SearchEvent {
			if c.Cache != nil {
				return SearchEvent{Stored: cacheStore[c.Cache.Key]}
			}
			return hitsOf(h, c)
		}}
		in := searchFor(payloadJSON, "serper")
		in.CacheName = "cache:test"
		in.Private = private
		in.UserID = userID
		reply := hub.run(in)
		providerCalls += len(hub.providersAsked())
		for _, st := range hub.stored {
			cacheStore[st.Key] = st.Items
		}
		return reply
	}

	r1 := runFor(`{"query":"edgefetch docs","mode":"serper"}`, "gh_alice", true)
	if r1.Body["cached"] != false || providerCalls != 1 {
		t.Fatalf("first alice call should miss cache: cached=%v calls=%d", r1.Body["cached"], providerCalls)
	}
	if _, hasDur := r1.Body["durationMs"]; !hasDur {
		t.Fatalf("expected top-level durationMs in search reply, got %+v", r1.Body)
	}
	if pt, _ := r1.Body["providerTimings"].(map[string]int64); len(pt) == 0 {
		t.Fatalf("expected providerTimings map in search reply, got %+v", r1.Body)
	}

	r2 := runFor(`{"query":"edgefetch docs","mode":"serper"}`, "gh_alice", true)
	if r2.Body["cached"] != true || providerCalls != 1 {
		t.Fatalf("second alice call must hit alice tenant cache: cached=%v calls=%d", r2.Body["cached"], providerCalls)
	}

	rBob := runFor(`{"query":"edgefetch docs","mode":"serper"}`, "gh_bob", true)
	if rBob.Body["cached"] != false || providerCalls != 2 {
		t.Fatalf("bob must not hit alice tenant cache: cached=%v calls=%d", rBob.Body["cached"], providerCalls)
	}

	rExplicitPriv := runFor(`{"query":"edgefetch docs","mode":"serper","visibility":"private"}`, "gh_alice", true)
	if rExplicitPriv.Body["cached"] != false || providerCalls != 3 {
		t.Fatalf("explicit visibility:private must bypass cache: cached=%v calls=%d", rExplicitPriv.Body["cached"], providerCalls)
	}

	// 2. Doc-twin dedup collapses /guide/ and /guide/index.md into the canonical HTML URL.
	fused := Fuse(FuseInput{
		Query:      "edgefetch guide",
		MaxResults: 5,
		Lists: []List{
			{Provider: "edge-map", Items: []Item{{URL: "https://edgefetch.dev/guide/index.md", Title: "Guide MD", Snippet: "Markdown twin"}}},
			{Provider: "serper", Items: []Item{{URL: "https://edgefetch.dev/guide/", Title: "Guide HTML", Snippet: "HTML page"}}},
		},
	})
	if len(fused) != 1 {
		t.Fatalf("expected companion index.md and HTML page to dedupe into 1 result, got %d: %+v", len(fused), fused)
	}
	if fused[0].URL != "https://edgefetch.dev/guide/" {
		t.Fatalf("expected canonical HTML URL to win over index.md, got %q", fused[0].URL)
	}
	if len(fused[0].Providers) != 2 {
		t.Fatalf("expected both providers merged, got %v", fused[0].Providers)
	}
}

func TestV2912OAuthRRFZeroHitProviderCachesCleanly(t *testing.T) {
	type cachedEntry struct {
		items []Item
		ttlMs int64
	}
	cacheStore := map[string]cachedEntry{}
	providerCalls := map[string]int{}
	runRRF := func(userID string) *SearchReply {
		t.Helper()
		hub := &testHub{t: t, answer: func(h *testHub, c SearchCall) SearchEvent {
			if c.Cache != nil {
				if e, ok := cacheStore[c.Cache.Key]; ok {
					return SearchEvent{Stored: e.items, CacheHit: true}
				}
				return SearchEvent{}
			}
			if c.Provider != nil {
				if c.Provider.Provider == "brave" {
					return SearchEvent{Status: 200, Body: `{"web":{"results":[]}}`}
				}
				return SearchEvent{Status: 200, Body: `{"organic":[{"title":"EdgeFetch Guide","link":"https://edgefetch.dev/guide/","snippet":"Guide"}]}`}
			}
			return hitsOf(h, c)
		}}
		in := searchFor(`{"query":"EdgeFetch guide site:edgefetch.dev","maxResults":5,"mode":"rrf"}`, "serper", "brave")
		in.CacheName = "cache:d1"
		in.Private = true
		in.UserID = userID
		reply := hub.run(in)
		for _, p := range hub.providersAsked() {
			providerCalls[p]++
		}
		for _, st := range hub.stored {
			cacheStore[st.Key] = cachedEntry{items: st.Items, ttlMs: st.TTLMs}
		}
		return reply
	}

	r1 := runRRF("gh_42")
	if r1.Body["cached"] != false || providerCalls["serper"] != 1 || providerCalls["brave"] != 1 {
		t.Fatalf("call 1 expected miss with both providers called once: cached=%v calls=%v", r1.Body["cached"], providerCalls)
	}
	r2 := runRRF("gh_42")
	if r2.Body["cached"] != true || providerCalls["serper"] != 1 || providerCalls["brave"] != 1 {
		t.Fatalf("call 2 expected full cache hit (0 repeat provider calls): cached=%v calls=%v", r2.Body["cached"], providerCalls)
	}
	if cost, _ := r2.Body["costUsd"].(float64); cost != 0 {
		t.Fatalf("call 2 expected costUsd=0, got %v", r2.Body["costUsd"])
	}
	trace, _ := r2.Body["trace"].([]TraceStep)
	if len(trace) == 0 || trace[0].Step != "cache" || trace[0].Code != "hit" {
		t.Fatalf("call 2 expected trace[0]={cache, hit}, got %+v", r2.Body["trace"])
	}
}
