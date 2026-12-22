package mcpfed

import (
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

var robotsBypassSeedCorpus = []string{
	// Valid ASCII & Punycode / Unicode IDN domains + fullwidth dots
	"owned.example.com",
	"DOCS.OWNED.EXAMPLE.COM",
	"bücher.example.com",
	"BÜCHER.EXAMPLE.COM",
	"xn--bcher-kva.example.com",
	"XN--BCHER-KVA.EXAMPLE.COM",
	"日本語.jp",
	"xn--wgv71a119e.jp",
	"example。com",
	"owned．example｡com",
	"bücher。example．com",
	// Invalid / non-bijective / uppercase-decoded Punycode & compatibility codepoints
	"xn--",
	"xn---",
	"xn--.example.com",
	"xn---.example.com",
	"xn--a-.example.com",
	"xn--zca.example.com",
	"xn--9999999999999999999999",
	"xn--9999999999999999999999.example.com",
	"ab--cd.example.com",
	"Kelvin.example.com",
	"xn--elvin-3sa.example.com",
	"\u0301leadingmark.example.com",
	"ﬁle.example.com",
	"ｅｘａｍｐｌｅ.com",
	// Bidi RTL/LTR overrides, zero-width joiners, Unicode Tags (\U000E0001..\U000E007F), invalid UTF-8
	"owned\u202e.example.com",
	"owned\u202d.example.com",
	"owned\u200d.example.com",
	"owned\u200c.example.com",
	"owned\u200b.example.com",
	"owned\U000E0001.example.com",
	"owned\U000E0041\U000E007F.example.com",
	string([]byte{'o', 'w', 'n', 0xff, '.', 'c', 'o', 'm'}),
	// IP literals (IPv4, IPv6, IPv4-mapped IPv6, Supervisor, CGNAT, numeric/hex/octal IPv4)
	"127.0.0.1",
	"10.0.0.1",
	"172.30.32.2",
	"192.168.1.1",
	"100.64.0.1",
	"169.254.169.254",
	"93.184.216.34",
	"2130706433",
	"0x7f.0.0.1",
	"0177.0.0.1",
	"[::1]",
	"::1",
	"[fd00::1]",
	"fd00::1",
	"[fe80::1]",
	"[::ffff:127.0.0.1]",
	"::ffff:127.0.0.1",
	"127。0。0。1",
	// Single-label internal hosts & reserved/LAN/rebinding suffixes
	"localhost",
	"supervisor",
	"homeassistant",
	"hassio",
	"intranet",
	"mybox.local",
	"nas.home.arpa",
	"router.lan",
	"printer.internal",
	"srv.localdomain",
	"dc.corp",
	"box.home",
	"ptr.in-addr.arpa",
	"hidden.onion",
	"sub.localhost",
	"127.0.0.1.nip.io",
	// Bare TLDs, multi-label public suffixes, PSL private shared-hosting suffixes, strict_robots hosts
	"com",
	"org",
	"jp",
	"co.uk",
	"com.au",
	"github.io",
	"myshopify.com",
	"pages.dev",
	"workers.dev",
	"vercel.app",
	"linkedin.com",
	"www.linkedin.com",
	// Wildcards, ports, schemes, paths, queries, fragments, userinfo
	"*",
	"*.example.com",
	"owned.*.example.com",
	"owned.example.com:443",
	"owned.example.com:8080",
	"[::1]:8080",
	"https://owned.example.com",
	"https://owned.example.com/path?x=1#frag",
	"evil.com@owned.example.com",
	"https://evil.com@owned.example.com/",
	// Empty / leading / trailing dots & hyphens, overlong labels (>63) and overlong FQDNs (>253)
	"",
	".",
	"..",
	".owned.example.com",
	"owned.example.com.",
	"owned..example.com",
	"-owned.example.com",
	"owned-.example.com",
	strings.Repeat("a", 63) + ".example.com",
	strings.Repeat("a", 64) + ".example.com",
	strings.Repeat("a", 50) + "." + strings.Repeat("b", 50) + "." + strings.Repeat("c", 50) + "." + strings.Repeat("d", 50) + "." + strings.Repeat("e", 50) + ".com",
}

func assertCanonicalRobotsBypassInvariants(t testing.TB, rawInput, out string) {
	t.Helper()

	if out == "" {
		t.Fatalf("CanonicalizeRobotsBypassHost(%q) succeeded with empty output", rawInput)
	}
	if out == "*" {
		if strings.TrimSpace(rawInput) != "*" {
			t.Fatalf("non-wildcard input %q canonicalized to *", rawInput)
		}
		if reCanon, err := CanonicalizeRobotsBypassHost("*"); err != nil || reCanon != "*" {
			t.Fatalf("idempotence failure for *: got (%q, %v)", reCanon, err)
		}
		if norm := NormalizeRobotsBypassHosts([]string{"*"}); !slices.Equal(norm, []string{"*"}) {
			t.Fatalf("NormalizeRobotsBypassHosts([*]) = %v", norm)
		}
		if !IsRobotsBypassHostAllowed("https://owned.example.com/private", []string{"*"}) {
			t.Fatal("expected * to allow external public domain")
		}
		if IsRobotsBypassHostAllowed("https://localhost/private", []string{"*"}) || IsRobotsBypassHostAllowed("https://127.0.0.1/private", []string{"*"}) {
			t.Fatal("expected * to refuse localhost and IP literals")
		}
		return
	}
	if len(out) > MaxRobotsBypassHostLen {
		t.Fatalf("CanonicalizeRobotsBypassHost(%q) = %q (%d bytes > %d)", rawInput, out, len(out), MaxRobotsBypassHostLen)
	}
	for i := 0; i < len(out); i++ {
		c := out[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '-') {
			t.Fatalf("CanonicalizeRobotsBypassHost(%q) = %q contains non-lowercase-ASCII byte 0x%02x at %d", rawInput, out, c, i)
		}
	}
	if strings.HasPrefix(out, ".") || strings.HasSuffix(out, ".") {
		t.Fatalf("CanonicalizeRobotsBypassHost(%q) = %q has leading/trailing dot", rawInput, out)
	}

	labels := strings.Split(out, ".")
	if len(labels) < 2 {
		t.Fatalf("CanonicalizeRobotsBypassHost(%q) = %q has fewer than 2 labels", rawInput, out)
	}
	for idx, lbl := range labels {
		if len(lbl) < 1 || len(lbl) > 63 {
			t.Fatalf("CanonicalizeRobotsBypassHost(%q) = %q label[%d] %q has invalid length %d", rawInput, out, idx, lbl, len(lbl))
		}
		if lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			t.Fatalf("CanonicalizeRobotsBypassHost(%q) = %q label[%d] %q has leading/trailing hyphen", rawInput, out, idx, lbl)
		}
	}

	// Idempotence: Canonicalize(out) == out, and Normalize([]string{in}) == Normalize([]string{out}).
	reCanon, err := CanonicalizeRobotsBypassHost(out)
	if err != nil {
		t.Fatalf("idempotence failure: CanonicalizeRobotsBypassHost(%q) returned error on canonical output %q: %v", rawInput, out, err)
	}
	if reCanon != out {
		t.Fatalf("idempotence failure: CanonicalizeRobotsBypassHost(%q) = %q, but second pass = %q", rawInput, out, reCanon)
	}
	normIn := NormalizeRobotsBypassHosts([]string{rawInput})
	normOut := NormalizeRobotsBypassHosts([]string{out})
	if !slices.Equal(normIn, normOut) || !slices.Equal(normOut, []string{out}) {
		t.Fatalf("normalize mismatch for %q -> %q: normIn=%v normOut=%v", rawInput, out, normIn, normOut)
	}

	// Security & scope invariants: never IP literal, never internal/reserved suffix, never PSL public/private suffix.
	if _, addrErr := netip.ParseAddr(out); addrErr == nil {
		t.Fatalf("CanonicalizeRobotsBypassHost(%q) = %q parsed as netip.Addr", rawInput, out)
	}
	if _, address := publichost.Address(out); address {
		t.Fatalf("CanonicalizeRobotsBypassHost(%q) = %q is an IP address", rawInput, out)
	}
	for _, forbiddenSuffix := range []string{
		".local",
		".home.arpa",
		".lan",
		".internal",
		".localdomain",
		".corp",
		".home",
		".arpa",
		".onion",
		".localhost",
	} {
		if strings.HasSuffix(out, forbiddenSuffix) {
			t.Fatalf("CanonicalizeRobotsBypassHost(%q) = %q ends with forbidden suffix %q", rawInput, out, forbiddenSuffix)
		}
	}
	if extract.IsPublicOrPrivateSuffix(out) {
		t.Fatalf("CanonicalizeRobotsBypassHost(%q) = %q matched extract.IsPublicOrPrivateSuffix", rawInput, out)
	}
	if extract.HasPrivateSharedHostingSuffix(out) {
		t.Fatalf("CanonicalizeRobotsBypassHost(%q) = %q matched extract.HasPrivateSharedHostingSuffix", rawInput, out)
	}
	if !IsRobotsBypassHostAllowed("https://"+out+"/private", []string{out}) {
		t.Fatalf("IsRobotsBypassHostAllowed failed to match canonicalized host %q", out)
	}
}

func FuzzCanonicalizeRobotsBypassHost(f *testing.F) {
	for _, seed := range robotsBypassSeedCorpus {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		out, err := CanonicalizeRobotsBypassHost(in)
		if err != nil {
			if out != "" {
				t.Fatalf("CanonicalizeRobotsBypassHost(%q) returned non-empty %q alongside error %v", in, out, err)
			}
			return
		}
		assertCanonicalRobotsBypassInvariants(t, in, out)
	})
}

func FuzzNormalizeRobotsBypassHosts(f *testing.F) {
	for i, seed := range robotsBypassSeedCorpus {
		other := robotsBypassSeedCorpus[(i+7)%len(robotsBypassSeedCorpus)]
		f.Add(seed, other)
	}
	f.Add("owned.example.com, bücher.example.com, *.sub.example.com", "https://docs.example.org/path, 127.0.0.1, github.io")
	f.Add("https://evil.com@owned.example.com", "evil.com@owned.example.com, [::ffff:127.0.0.1]")
	f.Add("*.*, *..*, .*, .*., *。*", "https://*/path, https://*.*/path")

	f.Fuzz(func(t *testing.T, a, b string) {
		norm := NormalizeRobotsBypassHosts([]string{a, b})
		hasExactStarToken := false
		for _, item := range []string{a, b} {
			for _, part := range strings.Split(item, ",") {
				if strings.TrimSpace(part) == "*" {
					hasExactStarToken = true
				}
			}
		}
		seen := make(map[string]bool, len(norm))
		for _, host := range norm {
			if host == "*" && !hasExactStarToken {
				t.Fatalf("NormalizeRobotsBypassHosts(%q, %q) escalated non-star input to * in %v", a, b, norm)
			}
			if seen[host] {
				t.Fatalf("NormalizeRobotsBypassHosts(%q, %q) returned duplicate host %q in %v", a, b, host, norm)
			}
			seen[host] = true
			assertCanonicalRobotsBypassInvariants(t, host, host)
		}
		// Idempotence: normalizing the normalized slice must return the exact same slice.
		reNorm := NormalizeRobotsBypassHosts(norm)
		if !slices.Equal(reNorm, norm) {
			t.Fatalf("NormalizeRobotsBypassHosts not idempotent: first=%v second=%v", norm, reNorm)
		}
		sanitized := SanitizeDispatchedRobotsBypassHosts([]string{a, b}, false)
		hasExactStarArg := strings.TrimSpace(a) == "*" || strings.TrimSpace(b) == "*"
		for _, host := range sanitized {
			if host == "*" && !hasExactStarArg {
				t.Fatalf("SanitizeDispatchedRobotsBypassHosts(%q, %q) escalated non-star input to * in %v", a, b, sanitized)
			}
			assertCanonicalRobotsBypassInvariants(t, host, host)
		}
	})
}

func TestCanonicalizeRobotsBypassHostDeterministicPairs(t *testing.T) {
	validPairs := []struct {
		in   string
		want string
	}{
		{"owned.example.com", "owned.example.com"},
		{"BÜCHER.EXAMPLE.COM", "xn--bcher-kva.example.com"},
		{"bücher。example．com", "xn--bcher-kva.example.com"},
		{"XN--BCHER-KVA.EXAMPLE.COM", "xn--bcher-kva.example.com"},
		{"日本語.jp", "xn--wgv71a119e.jp"},
		{"owned．example｡com", "owned.example.com"},
		{"*", "*"},
		{"www.rei.com", "www.rei.com"},
	}
	for _, tc := range validPairs {
		got, err := CanonicalizeRobotsBypassHost(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("CanonicalizeRobotsBypassHost(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
		assertCanonicalRobotsBypassInvariants(t, tc.in, got)
	}

	upperPuny, ok := encodePunycode([]rune{'Ü'})
	if !ok {
		t.Fatal("encodePunycode(['Ü']) failed")
	}
	kelvinPuny, ok := encodePunycode([]rune("Kelvin"))
	if !ok {
		t.Fatal("encodePunycode(\"Kelvin\") failed")
	}

	mustReject := []string{
		"xn--",
		"xn---",
		"xn--a-.example.com",
		upperPuny + ".example.com",
		"xn--9999999999999999999999.example.com",
		"Kelvin.example.com",
		kelvinPuny + ".example.com",
		"127.0.0.1",
		"172.30.32.2",
		"[::1]",
		"[fd00::1]",
		"[::ffff:127.0.0.1]",
		"localhost",
		"supervisor",
		"homeassistant",
		"nas.local",
		"box.home.arpa",
		"svc.internal",
		"hidden.onion",
		"com",
		"co.uk",
		"github.io",
		"myshopify.com",
		"a.*.example.com",
		"owned.example.com:8443",
		"evil.com@owned.example.com",
		"https://evil.com@owned.example.com",
	}
	for _, bad := range mustReject {
		if got, err := CanonicalizeRobotsBypassHost(bad); err == nil {
			t.Fatalf("CanonicalizeRobotsBypassHost(%q) unexpectedly succeeded with %q", bad, got)
		}
	}
	if IsRobotsBypassHostAllowed("evil.com@sub.owned.example.com", []string{"owned.example.com"}) {
		t.Fatal("expected userinfo host confusion evil.com@sub.owned.example.com to be rejected")
	}
}
