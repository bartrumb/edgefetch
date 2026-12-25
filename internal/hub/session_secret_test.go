package hub

import (
	"encoding/hex"
	"testing"
)

func TestSessionSecretUsesPerProcessRandomFallback(t *testing.T) {
	t.Parallel()
	h := &RouteHandler{
		deps: RouteDeps{
			Getenv: func(string) string { return "" },
		},
	}
	s1 := h.sessionSecret()
	s2 := h.sessionSecret()
	if s1 == "" || s1 == "edgefetch-ephemeral-session-key" {
		t.Fatalf("expected random fallback session secret, got %q", s1)
	}
	if s1 != s2 {
		t.Fatalf("expected stable per-process fallback secret across calls")
	}
	if raw, err := hex.DecodeString(s1); err != nil || len(raw) != 32 {
		t.Fatalf("expected 32-byte hex fallback secret, got len=%d err=%v", len(raw), err)
	}
}
