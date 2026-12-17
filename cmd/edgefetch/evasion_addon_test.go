package main

import (
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
)

func TestAddonEvasionGetenv(t *testing.T) {
	base := func(k string) string {
		if k == "EDGEFETCH_EVASION" {
			return "1"
		}
		return ""
	}
	// nil add-on: passthrough.
	if g := addonEvasionGetenv(base, nil); g("EDGEFETCH_EVASION") != "1" {
		t.Fatal("nil add-on must passthrough to env")
	}
	// Add-on enables evasion (and supplies proxies/max-attempts) even when env is empty.
	addon := &agent.AddonOptions{Evasion: true, EvasionProxies: "http://a:8000", EvasionMaxAttempts: 3}
	g := addonEvasionGetenv(func(string) string { return "" }, addon)
	if g("EDGEFETCH_EVASION") != "1" {
		t.Fatal("addon evasion=true must resolve EDGEFETCH_EVASION=1")
	}
	if g("EDGEFETCH_EVASION_PROXIES") != "http://a:8000" {
		t.Fatal("addon evasion_proxies must resolve")
	}
	if g("EDGEFETCH_EVASION_MAX_ATTEMPTS") != "3" {
		t.Fatal("addon evasion_max_attempts must resolve")
	}
	// Unset add-on fields fall back to env.
	g2 := addonEvasionGetenv(base, &agent.AddonOptions{})
	if g2("EDGEFETCH_EVASION") != "1" {
		t.Fatal("add-on unset must fall back to env EDGEFETCH_EVASION")
	}
}
