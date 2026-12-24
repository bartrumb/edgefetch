package websearch

import (
	"testing"
)

func TestV2914FusedSearchCacheSkipsEdgeMapAndRerankWithTenantIsolation(t *testing.T) {
	fusedStore := map[string]FusedCacheSnapshot{}
	provStore := map[string][]Item{}
	var nodeCalls, rerankCalls, providerCalls int

	runSearch := func(userID string, payload string) *SearchReply {
		h := &Health{}
		in := SearchInput{
			PlanInput: PlanInput{
				NowMs:   1_000_000,
				Payload: []byte(payload),
				Configured: map[string]bool{
					"serper": true,
					"brave":  true,
				},
				DefaultMode:    "rrf",
				AllowLiveFetch: true,
			},
			Private:      userID != "owner",
			UserID:       userID,
			CacheName:    "cache:d1",
			IsUnpaced:    true,
			HasRerankKey: true,
			RerankModel:  "cohere/rerank-5-fast",
		}
		s, act := StartSearch(h, in)
		now := int64(1_000_000)
		pending := append([]SearchCall(nil), act.Calls...)
		for act.Reply == nil {
			if act.Store != nil {
				provStore[act.Store.Key] = act.Store.Items
			}
			if act.StoreFused != nil {
				fusedStore[act.StoreFused.Key] = act.StoreFused.Snapshot
			}
			if len(pending) == 0 {
				t.Fatalf("stuck with no calls and no reply")
			}
			c := pending[0]
			pending = pending[1:]
			now += 5
			var ev SearchEvent
			ev.ID = c.ID
			ev.NowMs = now
			switch {
			case c.Cache != nil && c.Cache.Provider == "__fused__":
				if snap, ok := fusedStore[c.Cache.Key]; ok {
					cp := snap
					ev.CacheHit = true
					ev.StoredFused = &cp
				}
			case c.Cache != nil:
				if items, ok := provStore[c.Cache.Key]; ok {
					ev.CacheHit = true
					ev.Stored = items
				}
			case c.Node != nil:
				nodeCalls++
				ev.Status = 200
				ev.Via = "agent:node-1"
				ev.Entries = []MapEntry{{URL: "https://edgefetch.dev/concepts/search/", Title: "Search", Description: "Search guide"}}
			case c.Provider != nil:
				providerCalls++
				ev.Status = 200
				if c.Provider.Provider == "serper" {
					ev.Body = `{"organic":[{"title":"EdgeFetch Search","link":"https://edgefetch.dev/concepts/search/","snippet":"RRF search"},{"title":"EdgeFetch Architecture","link":"https://edgefetch.dev/concepts/architecture/","snippet":"Hub and node architecture"}]}`
				} else {
					ev.Body = `{"web":{"results":[]}}`
				}
			case c.Rerank != nil:
				rerankCalls++
				ev.Status = 200
				ev.Body = `{"results":[{"index":1,"relevance_score":0.99},{"index":0,"relevance_score":0.50}]}`
			}
			act = s.Step(h, ev)
			pending = append(pending, act.Calls...)
			if act.Store != nil {
				provStore[act.Store.Key] = act.Store.Items
			}
			if act.StoreFused != nil {
				fusedStore[act.StoreFused.Key] = act.StoreFused.Snapshot
			}
		}
		return act.Reply
	}

	const q = `{"query":"search site:edgefetch.dev","maxResults":5}`

	// 1. Cold run for alice hits providers, edge-map node, and reranker.
	r1 := runSearch("gh_alice", q)
	if r1.Status != 200 || r1.Body["cached"] != false {
		t.Fatalf("cold search unexpected: status=%d body=%+v", r1.Status, r1.Body)
	}
	if nodeCalls != 1 || rerankCalls != 1 || providerCalls != 2 {
		t.Fatalf("expected 1 node, 1 rerank, 2 provider calls on cold run; got node=%d rerank=%d prov=%d", nodeCalls, rerankCalls, providerCalls)
	}

	// 2. Warm repeat for alice hits fused cache with 0 node, 0 rerank, 0 provider calls, and $0 cost.
	r2 := runSearch("gh_alice", q)
	if r2.Status != 200 || r2.Body["cached"] != true || r2.Body["costUsd"] != 0.0 {
		t.Fatalf("warm fused search unexpected: status=%d body=%+v", r2.Status, r2.Body)
	}
	if nodeCalls != 1 || rerankCalls != 1 || providerCalls != 2 {
		t.Fatalf("warm fused cache hit must make 0 live calls; got node=%d rerank=%d prov=%d", nodeCalls, rerankCalls, providerCalls)
	}
	if trace, _ := r2.Body["trace"].([]TraceStep); len(trace) == 0 || trace[0].Step != "cache" || trace[0].Code != "hit" {
		t.Fatalf("expected trace[0]={cache,hit}, got %+v", r2.Body["trace"])
	}
	if pt, _ := r2.Body["providerTimings"].(map[string]int64); pt["serper"] != 0 || pt["brave"] != 0 {
		t.Fatalf("expected 0ms providerTimings on fused hit, got %+v", pt)
	}

	// 3. Different user bob is tenant-isolated and misses alice's fused cache.
	rBob := runSearch("gh_bob", q)
	if rBob.Status != 200 || rBob.Body["cached"] != false {
		t.Fatalf("bob must miss alice's private fused cache: status=%d body=%+v", rBob.Status, rBob.Body)
	}
	if nodeCalls != 2 || rerankCalls != 2 || providerCalls != 4 {
		t.Fatalf("expected bob to execute fresh calls; got node=%d rerank=%d prov=%d", nodeCalls, rerankCalls, providerCalls)
	}

	// 4. Explicit visibility:"private" never reads or writes fused cache.
	rPriv := runSearch("gh_alice", `{"query":"search site:edgefetch.dev","maxResults":5,"visibility":"private"}`)
	if rPriv.Status != 200 || rPriv.Body["cached"] != false {
		t.Fatalf("explicit private must bypass fused cache: status=%d body=%+v", rPriv.Status, rPriv.Body)
	}
	if nodeCalls != 3 || rerankCalls != 3 {
		t.Fatalf("explicit private must run live calls; got node=%d rerank=%d", nodeCalls, rerankCalls)
	}
}
