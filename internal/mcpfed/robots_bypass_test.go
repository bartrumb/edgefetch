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
		// Bare "*" is rejected in favor of explicit hostnames or *.example.com domains.
		{"*", "wildcard_not_allowed"},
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

func TestRobotsBypassRejectsBareStarAndAllowsExplicitStrictRobots(t *testing.T) {
	// Bare "*" is rejected so robots_bypass_hosts always names explicit hosts or *.domain entries.
	if got, hErr := ValidateAdminRobotsBypassHosts([]string{"*"}, false); hErr == nil || hErr.Error != "wildcard_not_allowed" {
		t.Fatalf("ValidateAdminRobotsBypassHosts wildcard *: got (%v, %+v), want error wildcard_not_allowed", got, hErr)
	}
	if got, hErr := ValidateAdminRobotsBypassHosts([]string{"*", "Example.com"}, false); hErr == nil || hErr.Error != "wildcard_not_allowed" {
		t.Fatalf("ValidateAdminRobotsBypassHosts mixed *: got (%v, %+v), want error wildcard_not_allowed", got, hErr)
	}

	// Explicit strict_robots adapter hosts are accepted and canonicalized.
	strictGot, hErr := ValidateAdminRobotsBypassHosts([]string{"www.rei.com", "*.www.rei.com", "weather.gov"}, false)
	if hErr != nil || strings.Join(strictGot, ",") != "www.rei.com,weather.gov" {
		t.Fatalf("ValidateAdminRobotsBypassHosts strict_robots hosts: got (%v, %+v), want ([www.rei.com weather.gov], nil)", strictGot, hErr)
	}

	// NormalizeRobotsBypassHosts & SanitizeDispatchedRobotsBypassHosts drop bare "*" and malformed wildcard shapes.
	if norm := NormalizeRobotsBypassHosts([]string{"*, none, localhost, docs.owned.com"}); strings.Join(norm, ",") != "docs.owned.com" {
		t.Fatalf("NormalizeRobotsBypassHosts(*): got %v, want [docs.owned.com]", norm)
	}
	for _, badWild := range []string{"*", "*.*", "*..*", ".*", ".*.", "..*..", "*。*", "https://*/path", "https://*.*/path"} {
		if norm := NormalizeRobotsBypassHosts([]string{badWild}); len(norm) != 0 {
			t.Errorf("NormalizeRobotsBypassHosts(%q) = %v, want empty", badWild, norm)
		}
		if disp := SanitizeDispatchedRobotsBypassHosts([]string{badWild}, false); len(disp) != 0 {
			t.Errorf("SanitizeDispatchedRobotsBypassHosts(%q) = %v, want empty", badWild, disp)
		}
	}
	if disp := SanitizeDispatchedRobotsBypassHosts([]string{"*", "127.0.0.1", "www.rei.com"}, false); strings.Join(disp, ",") != "www.rei.com" {
		t.Fatalf("SanitizeDispatchedRobotsBypassHosts(*): got %v, want [www.rei.com]", disp)
	}

	// Even if a stored/injected list contains "*", it matches nothing.
	for _, candidate := range []string{
		"https://example.com/a",
		"https://www.rei.com/product/1",
		"https://user.github.io/page",
		"https://shop.myshopify.com/products",
		"https://docs.owned-acme.test/x",
		"https://localhost/a",
		"https://127.0.0.1/a",
		"evil.com@sub.owned.example.com",
	} {
		if IsRobotsBypassHostAllowed(candidate, []string{"*"}) {
			t.Errorf("expected %q refused under [*]", candidate)
		}
	}

	// Explicit strict_robots entry overrides strict_robots; unallowlisted strict_robots host still returns strict-robots message.
	if !IsRobotsBypassHostAllowed("https://www.rei.com/product/1", []string{"rei.com"}) {
		t.Fatal("expected explicit rei.com to override strict_robots")
	}
	decStrictDenied := CheckCallRobotsBypassPolicy(`{"options":{"respectRobots":false},"requests":[{"url":"https://www.rei.com/product/1"}]}`, []string{"*"})
	if decStrictDenied.OK || decStrictDenied.Error != "robots_required" {
		t.Fatalf("expected [*] not to allow strict_robots call, got %+v", decStrictDenied)
	}
	decExplicitDenied := CheckCallRobotsBypassPolicy(`{"options":{"respectRobots":false},"requests":[{"url":"https://www.rei.com/product/1"}]}`, []string{"example.com"})
	if decExplicitDenied.OK || decExplicitDenied.Error != "robots_required" || !strings.Contains(decExplicitDenied.Message, "strict-robots host") {
		t.Fatalf("expected unallowlisted strict_robots host to fail with strict-robots host message, got %+v", decExplicitDenied)
	}
}

// An entry also covers its subdomains. A domain whose subdomains belong to unrelated tenants is refused in every form an
// entry can arrive in: typed by the owner, set at startup, read back from storage, or sent to a node with a job.
func TestRobotsBypassRefusesDomainsThatCoverOtherTenants(t *testing.T) {
	for _, tc := range []struct{ entry, tenantURL string }{
		// Parents of Public Suffix List private rules.
		{"amazonaws.com", "https://other-bucket.s3.amazonaws.com/private/x"},
		{"*.amazonaws.com", "https://abc123.execute-api.us-east-1.amazonaws.com/prod"},
		{"windows.net", "https://otheraccount.blob.core.windows.net/c/x"},
		{"core.windows.net", "https://otheraccount.blob.core.windows.net/c/x"},
		{"on.aws", "https://abc.lambda-url.us-east-1.on.aws/"},
		// Platforms the Public Suffix List does not name.
		{"wordpress.com", "https://anyblog.wordpress.com/"},
		{"azure.com", "https://tenant.eastus.cloudapp.azure.com/"},
		{"tumblr.com", "https://anyblog.tumblr.com/"},
		{"googleusercontent.com", "https://anyone.googleusercontent.com/x"},
		{"substack.com", "https://anyone.substack.com/p/x"},
		{"ampproject.org", "https://example-com.cdn.ampproject.org/c/x"},
		{"googleapis.com", "https://storage.googleapis.com/other-bucket/x"},
		// Names one step above the tenants of such a platform.
		{"eastus.cloudapp.azure.com", "https://tenant.eastus.cloudapp.azure.com/"},
		{"files.wordpress.com", "https://anyblog.files.wordpress.com/2026/01/x.jpg"},
		{"lightning.force.com", "https://anyorg.lightning.force.com/"},
		{"my.salesforce.com", "https://anyorg.my.salesforce.com/"},
	} {
		if canon, hErr := ValidateAdminRobotsBypassHost(tc.entry, false); hErr == nil || hErr.Error != "public_suffix_not_allowed" {
			t.Errorf("%s: owner entry accepted as %q (err %+v)", tc.entry, canon, hErr)
		}
		if got := NormalizeStartupRobotsBypassHosts([]string{tc.entry}); len(got) != 0 {
			t.Errorf("%s: startup entry kept as %v", tc.entry, got)
		}
		stored := fmt.Sprintf(`{"hosts":[%q]}`, strings.TrimPrefix(tc.entry, "*."))
		if view := BuildRobotsBypassView([]string{tc.entry}, ParseStoredRobotsBypassRecord(stored, false)); len(view.EffectiveHosts) != 0 {
			t.Errorf("%s: effective hosts %v", tc.entry, view.EffectiveHosts)
		}
		if got := SanitizeDispatchedRobotsBypassHosts([]string{tc.entry}, false); len(got) != 0 {
			t.Errorf("%s: dispatched entry kept as %v", tc.entry, got)
		}
		// A list that was stored before the entry was refused must not match either.
		if IsRobotsBypassHostAllowed(tc.tenantURL, []string{tc.entry}) {
			t.Errorf("%s: still lets %s skip robots.txt", tc.entry, tc.tenantURL)
		}
		body := fmt.Sprintf(`{"options":{"respectRobots":false},"requests":[{"url":%q}]}`, tc.tenantURL)
		if dec := CheckCallRobotsBypassPolicy(body, []string{tc.entry}); dec.OK {
			t.Errorf("%s: call for %s allowed: %+v", tc.entry, tc.tenantURL, dec)
		}
	}

	// A site of the owner's own is still accepted, with its subdomains, and so is one tenant's own name on a platform
	// that the Public Suffix List does not name.
	for entry, covered := range map[string]string{
		"owned-example.com":              "https://docs.owned-example.com/a",
		"docs.owned-example.com":         "https://api.docs.owned-example.com/a",
		"myblog.wordpress.com":           "https://myblog.wordpress.com/2026/post",
		"myvm.eastus.cloudapp.azure.com": "https://myvm.eastus.cloudapp.azure.com/status",
	} {
		canon, hErr := ValidateAdminRobotsBypassHost(entry, false)
		if hErr != nil || canon != entry {
			t.Errorf("%s: got %q, %+v", entry, canon, hErr)
		}
		if !IsRobotsBypassHostAllowed(covered, []string{entry}) {
			t.Errorf("%s: does not cover %s", entry, covered)
		}
	}
	if IsRobotsBypassHostAllowed("https://otherblog.wordpress.com/", []string{"myblog.wordpress.com"}) {
		t.Error("one tenant's entry covers another tenant")
	}
}
