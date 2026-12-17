package crawl

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/identity"
)

func newEvasionTestCrawler(t *testing.T) *Crawler {
	t.Helper()
	c := NewCrawler(http.DefaultTransport, nil, DefaultUserAgent, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestSetEvasionConfig(t *testing.T) {
	c := newEvasionTestCrawler(t)
	pool := identity.NewPool(identity.Identity{Name: "a", UserAgent: "ua-a"}, identity.Identity{Name: "b", UserAgent: "ua-b"})
	c.SetEvasion(identity.EvasionConfig{Enabled: true, Pool: pool, MaxAttempts: 20})
	if !c.evasion {
		t.Fatal("expected evasion enabled")
	}
	if c.identities != pool {
		t.Fatal("expected identity pool stored")
	}
	if c.evasionMaxAttempts != 8 {
		t.Fatalf("expected max attempts clamped to 8, got %d", c.evasionMaxAttempts)
	}
	if !c.renderer.EvasionEnabled() {
		t.Fatal("expected renderer evasion enabled")
	}

	// Zero/negative max attempts default to 4.
	c2 := newEvasionTestCrawler(t)
	c2.SetEvasion(identity.EvasionConfig{Enabled: true, Pool: pool, MaxAttempts: 0})
	if c2.evasionMaxAttempts != 4 {
		t.Fatalf("expected default 4 attempts, got %d", c2.evasionMaxAttempts)
	}

	// Disabled config is a no-op.
	c3 := newEvasionTestCrawler(t)
	c3.SetEvasion(identity.EvasionConfig{Enabled: false, Pool: pool, MaxAttempts: 5})
	if c3.evasion {
		t.Fatal("disabled config must not enable evasion")
	}
}

func TestSetEvasionWithoutPoolStillEnablesStealth(t *testing.T) {
	c := newEvasionTestCrawler(t)
	c.SetEvasion(identity.EvasionConfig{Enabled: true, Pool: nil, MaxAttempts: 3})
	if !c.evasion {
		t.Fatal("expected evasion enabled")
	}
	if c.identities != nil && c.identities.Len() > 0 {
		t.Fatal("expected nil/empty identity pool")
	}
	if !c.renderer.EvasionEnabled() {
		t.Fatal("expected renderer stealth enabled even without a rotation pool")
	}
}

func TestDisableEvasion(t *testing.T) {
	tr := &http.Transport{}
	c := NewCrawler(tr, nil, DefaultUserAgent, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	t.Cleanup(func() { _ = c.Close() })
	pool := identity.NewPool(identity.Identity{Name: "a", UserAgent: "ua-a"})
	c.SetEvasion(identity.EvasionConfig{Enabled: true, Pool: pool, MaxAttempts: 4})
	if !c.evasion || !c.renderer.EvasionEnabled() {
		t.Fatal("expected evasion enabled before disable")
	}
	if tr.DialTLSContext == nil {
		t.Fatal("expected TLS profile installed on the transport")
	}
	c.DisableEvasion()
	if c.evasion {
		t.Fatal("expected evasion disabled after DisableEvasion")
	}
	if c.identities != nil {
		t.Fatal("expected identities cleared")
	}
	if c.evasionMaxAttempts != 0 {
		t.Fatalf("expected max attempts reset, got %d", c.evasionMaxAttempts)
	}
	if c.renderer.EvasionEnabled() {
		t.Fatal("expected renderer evasion disabled")
	}
	if tr.DialTLSContext != nil {
		t.Fatal("expected TLS profile reset to default")
	}
	// Idempotent: disabling again is a no-op.
	c.DisableEvasion()
	if c.evasion {
		t.Fatal("DisableEvasion must be idempotent")
	}
}

func TestSleepEvasionBackoffBounds(t *testing.T) {
	var recorded []time.Duration
	c := &Crawler{Sleep: func(_ context.Context, d time.Duration) error {
		recorded = append(recorded, d)
		return nil
	}}
	ctx := context.Background()
	for idx := 1; idx <= 3; idx++ {
		if err := c.sleepEvasionBackoff(ctx, idx); err != nil {
			t.Fatalf("backoff(%d) returned error: %v", idx, err)
		}
	}
	if len(recorded) != 3 {
		t.Fatalf("expected 3 sleeps, got %d", len(recorded))
	}
	// Backoff must grow exponentially and stay within [base, base*1.5).
	for i, wantBase := range []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second} {
		got := recorded[i]
		if got < wantBase || got > wantBase+wantBase/2 {
			t.Fatalf("backoff[%d] = %v, want in [%v, %v)", i, got, wantBase, wantBase+wantBase/2)
		}
	}
}

func TestSleepEvasionBackoffCancelled(t *testing.T) {
	c := &Crawler{Sleep: func(ctx context.Context, _ time.Duration) error {
		return ctx.Err()
	}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.sleepEvasionBackoff(ctx, 1); err == nil {
		t.Fatal("expected cancelled context to short-circuit backoff")
	}
}
