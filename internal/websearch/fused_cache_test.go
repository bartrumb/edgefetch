package websearch

import (
	"testing"
)

func TestFusedSearchCacheSkipsEdgeMapAndRerankWithTenantIsolation(t *testing.T) {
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
	if r2.Via != "cache:d1(edge-map+serper+brave)" {
		t.Fatalf("warm fused search via must bracket edge-map inside cache:d1(...), got %q", r2.Via)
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

func TestFusedSearchCacheWithDefaultCollectionBoundAndLimitParsing(t *testing.T) {
	// 1. Search limit alias accepts numeric and string-encoded integers, and gives invalid_argument on bad types.
	for _, tc := range []struct {
		payload string
		wantOK  bool
		wantMax int
		wantErr string
	}{
		{`{"query":"edgefetch","limit":7}`, true, 7, ""},
		{`{"query":"edgefetch","limit":"7"}`, true, 7, ""},
		{`{"query":"edgefetch","limit":"not-a-number"}`, false, 0, "invalid_argument"},
		{`[1,2,3]`, false, 0, "invalid_payload"},
	} {
		pl := MakePlan(PlanInput{
			Payload:    []byte(tc.payload),
			Configured: map[string]bool{"serper": true},
		})
		if pl.OK != tc.wantOK || pl.MaxResults != tc.wantMax || pl.Error != tc.wantErr {
			t.Fatalf("MakePlan(%s) = {ok:%v max:%d err:%q msg:%q}, want {ok:%v max:%d err:%q}",
				tc.payload, pl.OK, pl.MaxResults, pl.Error, pl.Message, tc.wantOK, tc.wantMax, tc.wantErr)
		}
	}

	// 2. When HasCollectionSearch is true with implicit default collection (production D1 SEARCH bound),
	// warm repeat hits the post-rerank fused cache when default collection has 0 hits, and bypasses it
	// cleanly when default collection later returns a matching hit.
	fusedStore := map[string]FusedCacheSnapshot{}
	provStore := map[string][]Item{}
	var nodeCalls, rerankCalls, providerCalls int
	var collectionHits []CollectionHit

	run := func(payload string) *SearchReply {
		h := &Health{}
		in := SearchInput{
			PlanInput: PlanInput{
				NowMs:               1_000_000,
				Payload:             []byte(payload),
				Configured:          map[string]bool{"serper": true, "brave": true},
				DefaultMode:         "rrf",
				AllowLiveFetch:      true,
				HasCollectionSearch: true,
			},
			Collections:  []StoredCollection{{Key: "u:gh_alice:default", Name: "default"}},
			Private:      true,
			UserID:       "gh_alice",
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
			c := pending[0]
			pending = pending[1:]
			now += 2
			ev := SearchEvent{ID: c.ID, NowMs: now}
			switch {
			case c.Collection != nil:
				ev.Hits = collectionHits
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
				ev.Via = "agent:site-arm64"
				ev.Entries = []MapEntry{{URL: "https://edgefetch.dev/adapters/playground/", Title: "Playground", Description: "WASM playground"}}
			case c.Provider != nil:
				providerCalls++
				ev.Status = 200
				if c.Provider.Provider == "serper" {
					ev.Body = `{"organic":[{"title":"Playground","link":"https://edgefetch.dev/adapters/playground/","snippet":"Test adapters"},{"title":"Docs","link":"https://edgefetch.dev/","snippet":"EdgeFetch docs"}]}`
				} else {
					ev.Body = `{"web":{"results":[]}}`
				}
			case c.Rerank != nil:
				rerankCalls++
				ev.Status = 200
				ev.Body = `{"results":[{"index":0,"relevance_score":0.99},{"index":1,"relevance_score":0.50}]}`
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

	const q = `{"query":"site:edgefetch.dev adapter playground","limit":5}`
	r1 := run(q)
	if r1.Status != 200 || r1.Body["cached"] != false || nodeCalls != 1 || rerankCalls != 1 || providerCalls != 2 {
		t.Fatalf("cold run with empty default collection unexpected: status=%d cached=%v node=%d rerank=%d prov=%d",
			r1.Status, r1.Body["cached"], nodeCalls, rerankCalls, providerCalls)
	}
	r2 := run(q)
	if r2.Status != 200 || r2.Body["cached"] != true || r2.Body["costUsd"] != 0.0 || nodeCalls != 1 || rerankCalls != 1 || providerCalls != 2 {
		t.Fatalf("warm repeat with empty default collection must hit fused cache with 0 live calls: status=%d cached=%v cost=%v node=%d rerank=%d prov=%d",
			r2.Status, r2.Body["cached"], r2.Body["costUsd"], nodeCalls, rerankCalls, providerCalls)
	}
	// Now populate default collection: warm repeat must bypass web-only fused snapshot and include the collection hit.
	collectionHits = []CollectionHit{{URL: "https://edgefetch.dev/indexed-note", Title: "Indexed Note", Snippet: "adapter playground note"}}
	r3 := run(q)
	if r3.Status != 200 || nodeCalls != 2 || rerankCalls != 2 {
		t.Fatalf("populated default collection must bypass web-only fused cache and re-fuse: status=%d node=%d rerank=%d",
			r3.Status, nodeCalls, rerankCalls)
	}
}
