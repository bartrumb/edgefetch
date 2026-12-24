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
