package mcpfed

import (
	"fmt"
	"strings"
	"testing"
)

func TestValidateAdminRobotsBypassHostsAndMerge(t *testing.T) {
	// Valid owned hostnames including uppercase & Unicode IDNA labels, deduplicated in order.
	got, hErr := ValidateAdminRobotsBypassHosts([]string{
		"Staging.Owned-Example.COM",
		"docs.owned-example.com",
		"staging.owned-example.com",
		"münchen.de",
	}, false)
	if hErr != nil {
		t.Fatalf("unexpected validation error: %+v", hErr)
	}
	want := []string{"staging.owned-example.com", "docs.owned-example.com", "xn--mnchen-3ya.de"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}

	// Empty array is valid (clears dynamic Admin Console list).
	empty, hErr := ValidateAdminRobotsBypassHosts([]string{}, false)
	if hErr != nil || len(empty) != 0 {
		t.Fatalf("expected empty slice ok, got %v err=%+v", empty, hErr)
	}

	// A leading wildcard is the same entry as the bare domain, which covers its subdomains.
	wild, hErr := ValidateAdminRobotsBypassHosts([]string{"*.Example.com", "example.com", "*.docs.example.org"}, false)
	if hErr != nil || strings.Join(wild, ",") != "example.com,docs.example.org" {
		t.Fatalf("wildcards: got %v err=%+v", wild, hErr)
	}
	for host, want := range map[string]bool{"example.com": true, "a.b.example.com": true, "docs.example.org": true, "example.org": false, "notexample.com": false} {
		if IsRobotsBypassHostAllowed(host, wild) != want {
			t.Errorf("%s: allowed = %v", host, !want)
		}
	}

	// Reject other wildcards, schemes, ports, paths, whitespace, IPs, .local/.home.arpa, bare TLDs, and PSL/shared hosting.
	badInputs := []struct {
		host    string
		wantErr string
	}{
		{"*.*.example.com", "wildcard_not_allowed"},
		{"example.*", "wildcard_not_allowed"},
		{"*example.com", "wildcard_not_allowed"},
		{"*.", "invalid_robots_bypass_host"},
		{"*.com", "public_suffix_not_allowed"},
		{"*.github.io", "public_suffix_not_allowed"},
		{"*.10.0.0.1", "ip_literal_not_allowed"},
		{"sub.*.example.com", "wildcard_not_allowed"},
		{"https://docs.example.com", "url_syntax_not_allowed"},
		{"http://docs.example.com", "url_syntax_not_allowed"},
		{"docs.example.com/path", "url_syntax_not_allowed"},
		{"docs.example.com?x=1", "url_syntax_not_allowed"},
		{"user@docs.example.com", "url_syntax_not_allowed"},
		{"docs.example.com:8080", "port_not_allowed"},
		{"docs.example.com:443", "port_not_allowed"},
		{"[::1]:8080", "port_not_allowed"},
		{"", "invalid_robots_bypass_host"},
		{" *", "invalid_robots_bypass_host"},
		{"* ", "invalid_robots_bypass_host"},
		{" docs.example.com", "invalid_robots_bypass_host"},
		{"docs.example.com ", "invalid_robots_bypass_host"},
		{"bad host.example.com", "invalid_robots_bypass_host"},
		{"docs.example.com\t", "invalid_robots_bypass_host"},
		{".example.com", "invalid_robots_bypass_host"},
		{"example.com.", "invalid_robots_bypass_host"},
		{"127.0.0.1", "ip_literal_not_allowed"},
		{"10.0.0.1", "ip_literal_not_allowed"},
		{"172.16.0.1", "ip_literal_not_allowed"},
		{"172.30.32.2", "ip_literal_not_allowed"},
		{"192.168.1.10", "ip_literal_not_allowed"},
		{"169.254.169.254", "ip_literal_not_allowed"},
		{"100.64.0.1", "ip_literal_not_allowed"},
		{"8.8.8.8", "ip_literal_not_allowed"},
		{"::1", "ip_literal_not_allowed"},
		{"[::1]", "ip_literal_not_allowed"},
		{"[fd00::1]", "ip_literal_not_allowed"},
		{"fd00::1", "ip_literal_not_allowed"},
		{"fe80::1", "ip_literal_not_allowed"},
		{"127.1", "ip_literal_not_allowed"},
		{"localhost", "disallowed_robots_bypass_host"},
		{"sub.localhost", "disallowed_robots_bypass_host"},
		{"supervisor", "disallowed_robots_bypass_host"},
		{"homeassistant", "disallowed_robots_bypass_host"},
		{"hassio", "disallowed_robots_bypass_host"},
		{"intranet", "disallowed_robots_bypass_host"},
		{"printer.local", "disallowed_robots_bypass_host"},
		{"nas.home.arpa", "disallowed_robots_bypass_host"},
		{"router.lan", "disallowed_robots_bypass_host"},
		{"svc.internal", "disallowed_robots_bypass_host"},
		{"host.localdomain", "disallowed_robots_bypass_host"},
		{"ad.corp", "disallowed_robots_bypass_host"},
		{"hub.home", "disallowed_robots_bypass_host"},
		{"dns.arpa", "disallowed_robots_bypass_host"},
		{"hidden.onion", "disallowed_robots_bypass_host"},
		{"app.nip.io", "disallowed_robots_bypass_host"},
		{"foo.unknowninternal", "disallowed_robots_bypass_host"},
		{"com", "public_suffix_not_allowed"},
		{"org", "public_suffix_not_allowed"},
		{"co.uk", "public_suffix_not_allowed"},
		{"github.io", "public_suffix_not_allowed"},
		{"myshopify.com", "public_suffix_not_allowed"},
		{"user.github.io", "public_suffix_not_allowed"},
		{"shop.myshopify.com", "public_suffix_not_allowed"},
	}
	for _, tc := range badInputs {
		for _, allowPriv := range []bool{false, true} {
			if c, err := ValidateAdminRobotsBypassHosts([]string{tc.host}, allowPriv); err == nil || err.Error != tc.wantErr {
				t.Fatalf("input %q (allowPrivate=%v): got (%q, %+v), want error %q", tc.host, allowPriv, c, err, tc.wantErr)
			}
		}
	}

	// Startup env / HAOS add-on normalization strips internal hosts, private IPs, and suffixes while keeping owned public FQDNs.
	normEnv := NormalizeRobotsBypassHosts([]string{
		"none, localhost, supervisor, homeassistant, 192.168.1.10, 172.30.32.2, [fd00::1], nas.local, printer.home.arpa, *.example.org, docs.owned.com",
	})
	if strings.Join(normEnv, ",") != "example.org,docs.owned.com" {
		t.Fatalf("NormalizeRobotsBypassHosts kept disallowed entries: got %v", normEnv)
	}

	// Max 64 hosts enforced.
	sixtyFive := make([]string, 65)
	for i := range sixtyFive {
		sixtyFive[i] = fmt.Sprintf("host-%d.example.com", i)
	}
	if _, maxErr := ValidateAdminRobotsBypassHosts(sixtyFive, false); maxErr == nil || maxErr.Error != "too_many_hosts" {
		t.Fatalf("expected too_many_hosts on 65 entries, got %+v", maxErr)
	}

	// Merge semantics + host/call matching.
	rec := ParseStoredRobotsBypassRecord(`{"hosts":["staging.owned.com","env.owned.com"],"updatedAt":1234,"updatedBy":"owner"}`, false)
	view := BuildRobotsBypassView([]string{"none, env.owned.com, docs.owned.com"}, rec)
	if strings.Join(view.EnvHosts, ",") != "env.owned.com,docs.owned.com" {
		t.Fatalf("unexpected EnvHosts: %v", view.EnvHosts)
	}
	if strings.Join(view.AdminHosts, ",") != "staging.owned.com,env.owned.com" {
		t.Fatalf("unexpected AdminHosts: %v", view.AdminHosts)
	}
	if strings.Join(view.EffectiveHosts, ",") != "env.owned.com,docs.owned.com,staging.owned.com" {
		t.Fatalf("unexpected EffectiveHosts: %v", view.EffectiveHosts)
	}
	if !IsRobotsBypassHostAllowed("https://api.staging.owned.com/v1", view.EffectiveHosts) {
		t.Fatal("expected subdomain of staging.owned.com to match")
	}
	if IsRobotsBypassHostAllowed("https://evil-staging.owned.com/v1", view.EffectiveHosts) {
		t.Fatal("expected sibling prefix host not to match")
	}
	if !IsRobotsBypassHostAllowed("https://www.rei.com/product/1", []string{"rei.com"}) {
		t.Fatal("expected explicit rei.com allowlist entry to override strict_robots")
	}
	if IsRobotsBypassHostAllowed("https://www.rei.com/product/1", []string{"example.com"}) {
		t.Fatal("expected unallowlisted strict_robots host to stay refused")
	}

	decAllow := CheckCallRobotsBypassPolicy(`{"options":{"respectRobots":false},"requests":[{"url":"https://sub.staging.owned.com/secret"}]}`, view.EffectiveHosts)
	if !decAllow.OK || len(decAllow.BypassedHosts) != 1 || decAllow.BypassedHosts[0] != "sub.staging.owned.com" {
		t.Fatalf("expected CheckCallRobotsBypassPolicy allow, got %+v", decAllow)
	}
	decDeny := CheckCallRobotsBypassPolicy(`{"options":{"respectRobots":false},"requests":[{"url":"https://thirdparty.example.org/secret"}]}`, view.EffectiveHosts)
	if decDeny.OK || decDeny.Error != "robots_required" {
		t.Fatalf("expected CheckCallRobotsBypassPolicy robots_required, got %+v", decDeny)
	}
}

func TestRobotsBypassWildcardAllAndStrictRobotsOverride(t *testing.T) {
	// Bare "*" is accepted and deduplicated alongside explicit domains.
	got, hErr := ValidateAdminRobotsBypassHosts([]string{"*", "Example.com", "*"}, false)
	if hErr != nil || strings.Join(got, ",") != "*,example.com" {
		t.Fatalf("ValidateAdminRobotsBypassHosts wildcard *: got (%v, %+v), want ([* example.com], nil)", got, hErr)
	}

	// Explicit strict_robots adapter hosts are accepted and canonicalized.
	strictGot, hErr := ValidateAdminRobotsBypassHosts([]string{"www.rei.com", "*.www.rei.com", "weather.gov"}, false)
	if hErr != nil || strings.Join(strictGot, ",") != "www.rei.com,weather.gov" {
		t.Fatalf("ValidateAdminRobotsBypassHosts strict_robots hosts: got (%v, %+v), want ([www.rei.com weather.gov], nil)", strictGot, hErr)
	}

	// NormalizeRobotsBypassHosts & SanitizeDispatchedRobotsBypassHosts preserve "*" while rejecting malformed wildcard shapes
	// that would otherwise reduce to "*" after stripping "*." / dots / URL schemes.
	if norm := NormalizeRobotsBypassHosts([]string{"*, none, localhost, docs.owned.com"}); strings.Join(norm, ",") != "*,docs.owned.com" {
		t.Fatalf("NormalizeRobotsBypassHosts(*): got %v, want [* docs.owned.com]", norm)
	}
	for _, badWild := range []string{"*.*", "*..*", ".*", ".*.", "..*..", "*。*", "https://*/path", "https://*.*/path"} {
		if norm := NormalizeRobotsBypassHosts([]string{badWild}); len(norm) != 0 {
			t.Errorf("NormalizeRobotsBypassHosts(%q) = %v, want empty (must not escalate to *)", badWild, norm)
		}
		if disp := SanitizeDispatchedRobotsBypassHosts([]string{badWild}, false); len(disp) != 0 {
			t.Errorf("SanitizeDispatchedRobotsBypassHosts(%q) = %v, want empty (must not escalate to *)", badWild, disp)
		}
	}
	if disp := SanitizeDispatchedRobotsBypassHosts([]string{"*", "127.0.0.1", "www.rei.com"}, false); strings.Join(disp, ",") != "*,www.rei.com" {
		t.Fatalf("SanitizeDispatchedRobotsBypassHosts(*): got %v, want [* www.rei.com]", disp)
	}

	// "*" matches any external public non-suffix domain (including strict_robots and shared-hosting sites)
	// while still refusing localhost, IP literals, internal/LAN suffixes, bare TLDs/suffixes, and userinfo confusion.
	for _, allowed := range []string{
		"https://example.com/a",
		"https://www.rei.com/product/1",
		"https://user.github.io/page",
		"https://shop.myshopify.com/products",
		"https://docs.owned-acme.test/x",
	} {
		if !IsRobotsBypassHostAllowed(allowed, []string{"*"}) {
			t.Errorf("expected %q allowed under [*]", allowed)
		}
	}
	for _, refused := range []string{
		"https://localhost/a",
		"https://127.0.0.1/a",
		"https://169.254.169.254/latest/meta-data",
		"https://[::1]/a",
		"https://nas.local/a",
		"https://printer.home.arpa/a",
		"https://svc.internal/a",
		"https://127.0.0.1.nip.io/a",
		"https://com/a",
		"https://co.uk/a",
		"https://github.io/a",
		"evil.com@sub.owned.example.com",
	} {
		if IsRobotsBypassHostAllowed(refused, []string{"*"}) {
			t.Errorf("expected %q refused even under [*]", refused)
		}
	}

	// Explicit strict_robots entry overrides strict_robots; unallowlisted strict_robots host still returns strict-robots message.
	if !IsRobotsBypassHostAllowed("https://www.rei.com/product/1", []string{"rei.com"}) {
		t.Fatal("expected explicit rei.com to override strict_robots")
	}
	decStrictAllowed := CheckCallRobotsBypassPolicy(`{"options":{"respectRobots":false},"requests":[{"url":"https://www.rei.com/product/1"}]}`, []string{"*"})
	if !decStrictAllowed.OK || len(decStrictAllowed.BypassedHosts) != 1 || decStrictAllowed.BypassedHosts[0] != "www.rei.com" {
		t.Fatalf("expected [*] to allow strict_robots call, got %+v", decStrictAllowed)
	}
	decStrictDenied := CheckCallRobotsBypassPolicy(`{"options":{"respectRobots":false},"requests":[{"url":"https://www.rei.com/product/1"}]}`, []string{"example.com"})
	if decStrictDenied.OK || decStrictDenied.Error != "robots_required" || !strings.Contains(decStrictDenied.Message, "strict-robots host") {
		t.Fatalf("expected unallowlisted strict_robots host to fail with strict-robots host message, got %+v", decStrictDenied)
	}
}
