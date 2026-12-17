package hub

import (
	"io"
	"log/slog"
	"net/http"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestAdminEvasionTogglePersistenceAndLiveEffect(t *testing.T) {
	silentLog := slog.New(slog.NewJSONHandler(io.Discard, nil))

	newHub := func(getenv func(string) string) (*Server, *crawl.Crawler) {
		fc := crawl.NewCrawler(http.DefaultTransport, crawl.PublicHTTPS, crawl.DefaultUserAgent, silentLog)
		t.Cleanup(func() { _ = fc.Close() })
		h := NewServer(Config{
			DataDir:         t.TempDir(),
			CallerToken:     "caller-evasion-token-0123456789ab",
			AgentToken:      "agent-evasion-token-0123456789ab",
			SessionSecret:   "session-evasion-secret-0123456789ab",
			FallbackCrawler: fc,
			Allow:           crawl.PublicHTTPS,
			Logger:          silentLog,
			Getenv:          getenv,
		})
		return h, fc
	}

	h, fc := newHub(func(string) string { return "" })
	if h.effectiveEvasion() {
		t.Fatal("evasion must be off by default")
	}

	view, err := h.updateAdminEvasion(true, "owner")
	if err != nil {
		t.Fatalf("enable: %v", err)
	}
	if !view.Enabled || !view.AdminEnabled || view.EnvEnabled {
		t.Fatalf("unexpected enable view: %+v", view)
	}
	if !h.effectiveEvasion() {
		t.Fatal("expected effective evasion after enable")
	}
	if !fc.EvasionEnabled() {
		t.Fatal("expected fallback crawler evasion enabled")
	}

	view, err = h.updateAdminEvasion(false, "owner")
	if err != nil {
		t.Fatalf("disable: %v", err)
	}
	if view.Enabled || h.effectiveEvasion() {
		t.Fatal("expected evasion off after disable")
	}
	if fc.EvasionEnabled() {
		t.Fatal("expected fallback crawler evasion disabled")
	}

	// Env-level EDGEFETCH_EVASION=1 enables evasion independently of the admin toggle.
	h2, _ := newHub(func(k string) string {
		if k == "EDGEFETCH_EVASION" {
			return "1"
		}
		return ""
	})
	if !h2.effectiveEvasion() {
		t.Fatal("expected env-level EDGEFETCH_EVASION=1 to enable evasion")
	}
	if v := h2.currentEvasionView(); !v.EnvEnabled || !v.Enabled {
		t.Fatalf("expected env-enabled view: %+v", v)
	}
}
