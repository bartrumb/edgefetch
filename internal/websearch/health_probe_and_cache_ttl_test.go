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
}
