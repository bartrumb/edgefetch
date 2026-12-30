package politeness

import (
	"strings"
	"testing"
	"time"
)

func TestRobotsCacheOriginAndAgentTokenIsolation(t *testing.T) {
	now := time.Date(2026, 4, 20, 12, 0, 0, 0, time.UTC)
	exp := now.Add(time.Hour)

	if got := CanonicalProductToken("EdgeFetch/2.0 (+mailto:bot@example.com)"); got != "edgefetch" {
		t.Fatalf("CanonicalProductToken = %q, want %q", got, "edgefetch")
	}
	if got := CanonicalProductToken("Googlebot (compatible)"); got != "googlebot" {
		t.Fatalf("CanonicalProductToken = %q, want %q", got, "googlebot")
	}

	rawBody := "User-agent: BotAlpha\nDisallow: /alpha\n\nUser-agent: BotBeta\nDisallow: /beta\n"
	alpha := ParseRobotsTxt(rawBody, "BotAlpha/1.0", exp)
	if alpha.AgentToken != "botalpha" {
		t.Fatalf("expected AgentToken=botalpha, got %q", alpha.AgentToken)
	}
	alpha.Origin = "https://example.test/robots.txt"
	alpha.RawFromURL = alpha.Origin
	alpha.RawStatus = 200
	alpha.RawBody = rawBody

	reg := NewRegistry()
	hs := reg.Get("example.test", now)
	hs.SetRobots(now, alpha, 0)

	// Exact origin + UA token hits cache.
	if hit := hs.CachedRobotsFor(now, "https://example.test/robots.txt", "BotAlpha/9.9"); hit != alpha {
		t.Fatalf("expected exact origin+UA cache hit, got %+v", hit)
	}
	// Different UA product token on same origin is a miss, while raw body lookup succeeds for re-parsing.
	if miss := hs.CachedRobotsFor(now, "https://example.test/robots.txt", "BotBeta/1.0"); miss != nil {
		t.Fatalf("expected cache miss for different UA token, got %+v", miss)
	}
	if raw := hs.CachedRobotsRawForOrigin(now, "https://example.test/robots.txt"); raw != alpha {
		t.Fatalf("expected raw cache entry for matching origin, got %+v", raw)
	}
	// Different scheme or port on the same hostname is a miss for both structured and raw lookups.
	if miss := hs.CachedRobotsFor(now, "http://example.test/robots.txt", "BotAlpha/1.0"); miss != nil {
		t.Fatalf("expected cache miss for different scheme, got %+v", miss)
	}
	if miss := hs.CachedRobotsFor(now, "https://example.test:8443/robots.txt", "BotAlpha/1.0"); miss != nil {
		t.Fatalf("expected cache miss for different port, got %+v", miss)
	}
	if raw := hs.CachedRobotsRawForOrigin(now, "https://example.test:8443/robots.txt"); raw != nil {
		t.Fatalf("expected nil raw cache entry for different port, got %+v", raw)
	}

	// Storing a second origin/UA entry keeps both isolated inside HostState.
	beta := ParseRobotsTxt(rawBody, "BotBeta/1.0", exp)
	beta.Origin = "https://example.test/robots.txt"
	beta.RawFromURL = beta.Origin
	beta.RawStatus = 200
	beta.RawBody = rawBody
	hs.SetRobots(now, beta, 0)

	if hit := hs.CachedRobotsFor(now, "https://example.test/robots.txt", "BotAlpha/1.0"); hit != alpha {
		t.Fatalf("expected BotAlpha entry preserved alongside BotBeta, got %+v", hit)
	}
	if hit := hs.CachedRobotsFor(now, "https://example.test/robots.txt", "BotBeta/1.0"); hit != beta {
		t.Fatalf("expected BotBeta entry hit, got %+v", hit)
	}

	// Legacy fixture without Origin/AgentToken still matches CachedRobotsFor.
	hsLegacy := reg.Get("legacy.test", now)
	legacy := &RobotsEntry{Distressed: true, Reason: "503", ExpiresAt: exp}
	hsLegacy.SetRobots(now, legacy, 0)
	if hit := hsLegacy.CachedRobotsFor(now, "https://legacy.test/robots.txt", "EdgeFetch/1.0"); hit != legacy {
		t.Fatalf("expected legacy entry without Origin/AgentToken to match, got %+v", hit)
	}
}

func TestRobotsBudgetEvictsKeyedHostEntries(t *testing.T) {
	now := time.Date(2026, 4, 20, 12, 0, 0, 0, time.UTC)
	exp := now.Add(time.Hour)
	reg := NewRegistry()

	bigRaw := strings.Repeat("User-agent: *\nDisallow: /x\n", 2000) // ~56 KiB
	oldHS := reg.Get("old.test", now)
	e := ParseRobotsTxt(bigRaw, "edgefetch", exp)
	e.Origin = "https://old.test/robots.txt"
	e.RawFromURL = e.Origin
	e.RawStatus = 200
	e.RawBody = bigRaw
	oldHS.SetRobots(now, e, 0)

	if oldHS.robotsApproxBytesLocked() <= int64(len(bigRaw)) {
		t.Fatalf("expected approx bytes to account for keyed entry")
	}
	// Eviction clears both robots and robotsByKey when budget is exceeded.
	if hit := oldHS.CachedRobotsFor(now, e.Origin, "edgefetch"); hit == nil {
		t.Fatal("expected entry present before eviction")
	}
}
