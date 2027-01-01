package extract

import "testing"

func TestResolveEffectiveMinIntervalMsHonorsAdapterPolicy(t *testing.T) {
	if got := ResolveEffectiveMinIntervalMs(1000, "www.costco.com"); got < 3000 {
		t.Fatalf("ResolveEffectiveMinIntervalMs(1000, www.costco.com) = %d, want >= 3000", got)
	}
	if got := ResolveEffectiveMinIntervalMs(5000, "www.costco.com"); got != 5000 {
		t.Fatalf("ResolveEffectiveMinIntervalMs(5000, www.costco.com) = %d, want 5000", got)
	}
	if got := ResolveEffectiveMinIntervalMs(1200, "unknown-example-site.example"); got < 1200 {
		t.Fatalf("ResolveEffectiveMinIntervalMs(1200, unknown) = %d, want >= 1200", got)
	}
}
