package identity

import (
	"testing"
	"time"
)

func TestPoolRoundRobin(t *testing.T) {
	a := Identity{Name: "a", UserAgent: "ua-a"}
	b := Identity{Name: "b", UserAgent: "ua-b"}
	c := Identity{Name: "c", UserAgent: "ua-c"}
	p := NewPool(a, b, c)
	if p.Len() != 3 {
		t.Fatalf("expected 3 identities, got %d", p.Len())
	}
	got := []string{}
	for i := 0; i < 7; i++ {
		got = append(got, p.Next().Name)
	}
	want := []string{"a", "b", "c", "a", "b", "c", "a"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("round-robin mismatch at %d: got %q want %q (full=%v)", i, got[i], want[i], got)
		}
	}
}

func TestPoolEmptyAndSkipBlank(t *testing.T) {
	p := NewPool(Identity{}, Identity{Name: "x"})
	if p.Len() != 1 {
		t.Fatalf("blank identity should be dropped, got len=%d", p.Len())
	}
	if id := p.Next(); id.Name != "x" {
		t.Fatalf("expected identity x, got %q", id.Name)
	}
	var nilPool *Pool
	if id := nilPool.Next(); id.Name != "" {
		t.Fatalf("nil pool should return zero identity, got %q", id.Name)
	}
}

func TestDefaultsFill(t *testing.T) {
	id := (Identity{Name: "win-chrome", UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64)"}).Defaults()
	if id.AcceptLanguage != "en-US,en;q=0.9" {
		t.Fatalf("expected default Accept-Language, got %q", id.AcceptLanguage)
	}
	if id.Platform != "Win32" {
		t.Fatalf("expected default platform Win32, got %q", id.Platform)
	}
	if id.ViewportWidth != 1920 || id.ViewportHeight != 1080 {
		t.Fatalf("expected 1920x1080 default viewport, got %dx%d", id.ViewportWidth, id.ViewportHeight)
	}
	if id.CanvasSeed != "win-chrome" {
		t.Fatalf("expected canvas seed to default to name, got %q", id.CanvasSeed)
	}
}

func TestDefaultsPreserveExplicit(t *testing.T) {
	id := (Identity{
		Name:           "mac-safari",
		UserAgent:      "Safari UA",
		AcceptLanguage: "en-GB,en;q=0.8",
		Platform:       "MacIntel",
		ViewportWidth:  1440,
		ViewportHeight: 900,
		CanvasSeed:     "seed-9",
	}).Defaults()
	if id.AcceptLanguage != "en-GB,en;q=0.8" || id.Platform != "MacIntel" {
		t.Fatalf("explicit values were overwritten: %+v", id)
	}
	if id.ViewportWidth != 1440 || id.ViewportHeight != 900 {
		t.Fatalf("explicit viewport was overwritten: %+v", id)
	}
	if id.CanvasSeed != "seed-9" {
		t.Fatalf("explicit canvas seed was overwritten: %q", id.CanvasSeed)
	}
}

func TestRandJitterBounds(t *testing.T) {
	for base := int64(1); base <= 1024; base *= 2 {
		for i := 0; i < 200; i++ {
			v := RandJitter(base)
			if v < base || v > base+base/2 {
				t.Fatalf("jitter %d out of [%d, %d]", v, base, base+base/2)
			}
		}
	}
	if RandJitter(0) != 0 || RandJitter(-5) != 0 {
		t.Fatalf("non-positive base must return 0")
	}
}

func TestProxyPoolCooldown(t *testing.T) {
	now := time.Now()
	p := NewProxyPool(
		Proxy{URL: "http://a:8000"},
		Proxy{URL: "http://b:8000"},
	)
	// First pick a, then b.
	first, _ := p.Next()
	if first.URL != "http://a:8000" {
		t.Fatalf("expected first proxy a, got %s", first.URL)
	}
	// Burn a with two failures -> cooldown 60s.
	p.ReportFailure("http://a:8000")
	p.ReportFailure("http://a:8000")
	// Next must skip a and return b.
	second, err := p.Next()
	if err != nil || second.URL != "http://b:8000" {
		t.Fatalf("expected b after a burned, got %s err=%v", second.URL, err)
	}
	// Round-robin would try a again, but it is in cooldown, so b again.
	third, err := p.Next()
	if err != nil || third.URL != "http://b:8000" {
		t.Fatalf("expected b while a in cooldown, got %s err=%v", third.URL, err)
	}
	// Success on b clears its (nonexistent) streak; failure cooldown for a must persist.
	if p.health["http://a:8000"].until.Before(now.Add(30 * time.Second)) {
		t.Fatalf("a cooldown unexpectedly short: %v", p.health["http://a:8000"].until)
	}
	// Reporting success on a clears cooldown, making a available again.
	p.ReportSuccess("http://a:8000")
	fourth, err := p.Next()
	if err != nil || fourth.URL != "http://a:8000" {
		t.Fatalf("expected a after success reset, got %s err=%v", fourth.URL, err)
	}
}

func TestProxyPoolEmpty(t *testing.T) {
	var nilPool *ProxyPool
	if _, err := nilPool.Next(); err != ErrNoHealthyProxy {
		t.Fatalf("nil pool should return ErrNoHealthyProxy, got %v", err)
	}
	empty := NewProxyPool()
	if _, err := empty.Next(); err != ErrNoHealthyProxy {
		t.Fatalf("empty pool should return ErrNoHealthyProxy, got %v", err)
	}
}
