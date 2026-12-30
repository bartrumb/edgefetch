package websearch

import "testing"

func TestHealthReleaseProbeAndCacheTTLClamp(t *testing.T) {
	var h Health
	h.setCircuit("serper", BreakerState{Failures: BreakerThreshold, OpenUntil: 100, Probing: true})
	h.releaseProbe("serper")
	if h.circuits["serper"].Probing || h.circuits["serper"].OpenUntil != 1 {
		t.Fatalf("expected half-open probe released, got %+v", h.circuits["serper"])
	}
	plan := MakePlan(PlanInput{
		NowMs:      1000,
		Payload:    []byte(`{"query":"test","cacheTtl":1e30,"maxAgeMs":1e30}`),
		Configured: map[string]bool{"serper": true},
	})
	if plan.CacheTTLMs != MaxCacheTTLMs {
		t.Fatalf("expected CacheTTLMs clamped to %d, got %d", MaxCacheTTLMs, plan.CacheTTLMs)
	}
	if plan.CacheMaxAgeMs <= 0 {
		t.Fatalf("expected CacheMaxAgeMs not to overflow negative, got %d", plan.CacheMaxAgeMs)
	}
	// Overflow-huge maxResults/timeoutMs/chunks must clamp cleanly without integer overflow.
	hugePlan := MakePlan(PlanInput{
		NowMs:      1000,
		Payload:    []byte(`{"query":"test","maxResults":1e30,"timeoutMs":1e30}`),
		Configured: map[string]bool{"serper": true},
	})
	if hugePlan.MaxResults != MaxMaxResults || hugePlan.TimeoutMs != 60_000 {
		t.Fatalf("expected clamped maxResults=%d timeoutMs=60000, got %d / %d", MaxMaxResults, hugePlan.MaxResults, hugePlan.TimeoutMs)
	}
	// When only cloudflare/ceramic is configured and Wikipedia resolver disables it before applyHealthAndBudgets,
	// HasExternal must be false.
	wikiPlan := MakePlan(PlanInput{
		NowMs:            1000,
		Payload:          []byte(`{"query":"Alan Turing","wikipedia":true}`),
		Configured:       map[string]bool{"cloudflare": true},
		CloudflareEngine: "exa",
		AllowLiveFetch:   true,
	})
	if wikiPlan.HasExternal {
		t.Fatalf("expected HasExternal=false when no external provider enters phases/fallback, got %+v", wikiPlan)
	}
	// Edge-map sub-requests must carry ephemeral=true and private visibility when Private=true, and
	// toCollection / articleReplied failures must be recorded in providerErrors.
	var h2 Health
	in := SearchInput{
		PlanInput: PlanInput{
			NowMs:               1000,
			Payload:             []byte(`{"query":"site:docs.example.com install"}`),
			Configured:          map[string]bool{"serper": true},
			AllowLiveFetch:      true,
			HasCollectionSearch: true,
		},
		Collections: []StoredCollection{{Key: "col1", Name: "docs"}},
		Private:     true,
	}
	s, act := StartSearch(&h2, in)
	var foundMap bool
	for _, call := range act.Calls {
		if call.Node != nil && call.Node.Path == "/v1/map" {
			foundMap = true
			if call.Node.Payload["ephemeral"] != true || call.Node.Payload["visibility"] != "private" {
				t.Fatalf("expected ephemeral=true & visibility=private on edge-map call, got %+v", call.Node.Payload)
			}
		}
		if call.Collection != nil {
			s.Step(&h2, SearchEvent{ID: call.ID, NowMs: 1010, Failure: "collection_timeout"})
		}
	}
	if !foundMap {
		t.Fatal("expected edge-map node call")
	}
	foundColErr := false
	for _, pe := range s.errors() {
		if pe.Provider == "collection:docs" {
			foundColErr = true
		}
	}
	if !foundColErr {
		t.Fatalf("expected toCollection failure tracked in errors, got %+v", s.errors())
	}
	s.articleReplied(SearchEvent{Status: 502})
	foundWikiErr := false
	for _, pe := range s.errors() {
		if pe.Provider == "wikipedia-direct" && pe.Error == "http_502" {
			foundWikiErr = true
		}
	}
	if !foundWikiErr {
		t.Fatalf("expected articleReplied 502 tracked in errors, got %+v", s.errors())
	}
}
