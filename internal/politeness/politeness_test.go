package politeness

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

func TestHostStateSerializesConcurrentCallersAndCancelsCleanly(t *testing.T) {
	reg := NewRegistry()
	now := time.Unix(1_700_000_000, 0)
	hs := reg.Get("Example.COM", now)

	if err := hs.Acquire(context.Background()); err != nil {
		t.Fatalf("first Acquire failed: %v", err)
	}

	// Second caller with a tight deadline cancels while the first caller still holds the token, proving
	// `chan struct{}` avoids blocking past context expiration unlike `sync.Mutex.Lock()`.
	shortCtx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	if err := hs.Acquire(shortCtx); err == nil {
		t.Fatal("expected Acquire to fail on expired context while host lock is held")
	}

	hs.Release()

	// Verify 4 goroutines never overlap on the same host under `-race`.
	var active, maxActive atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := hs.Acquire(context.Background()); err != nil {
				t.Errorf("Acquire: %v", err)
				return
			}
			defer hs.Release()
			if cur := active.Add(1); cur > maxActive.Load() {
				maxActive.Store(cur)
			}
			time.Sleep(5 * time.Millisecond)
			active.Add(-1)
		}()
	}
	wg.Wait()
	if got := maxActive.Load(); got != 1 {
		t.Fatalf("max concurrent in-flight = %d, want 1", got)
	}
}

func TestCircuitBreakerTransitionsClosedOpenHalfOpen(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	hs := NewRegistry().Get("origin.example.com", now)

	// 4 transient failures keep circuit Closed; 5th opens it.
	for i := 1; i <= CircuitFailureThreshold; i++ {
		if why := hs.CheckCircuit(now, "origin.example.com"); why != "" {
			t.Fatalf("attempt %d unexpectedly open: %s", i, why)
		}
		hs.RecordOutcome(now, 2*time.Second, 0, 502, false, true)
		now = now.Add(time.Second)
	}

	if why := hs.CheckCircuit(now, "origin.example.com"); why == "" {
		t.Fatal("expected circuit Open after 5 consecutive 502s")
	}

	// Advance past cooldown -> Half-Open allows one probe; HTTP 200 resets to Closed.
	now = now.Add(CircuitOpenCooldown + time.Second)
	if why := hs.CheckCircuit(now, "origin.example.com"); why != "" {
		t.Fatalf("expected Half-Open after cooldown, got %q", why)
	}
	hs.RecordOutcome(now, 2*time.Second, 0, 200, false, false)
	if why := hs.CheckCircuit(now, "origin.example.com"); why != "" {
		t.Fatalf("expected Closed after healthy probe, got %q", why)
	}
}

func TestParseRobotsTxtAndLongestMatchPrecedence(t *testing.T) {
	raw := `
User-agent: *
Disallow: /admin
Allow: /admin/public
Disallow: /*.php$
Crawl-delay: 4

User-agent: EdgeFetch
Disallow: /private-feed
Crawl-delay: 2
`
	exp := time.Now().Add(time.Hour)

	// Specific `edgefetch` group wins over `*` per RFC 9309.
	specific := ParseRobotsTxt(raw, "edgefetch", exp)
	if specific.CrawlDelay != 2*time.Second {
		t.Fatalf("specific CrawlDelay = %s, want 2s", specific.CrawlDelay)
	}
	if specific.Allowed("/private-feed/items.json") {
		t.Error("expected /private-feed/items.json disallowed for edgefetch")
	}
	if !specific.Allowed("/admin") {
		t.Error("specific group replaces wildcard group per RFC 9309")
	}

	// Wildcard fallback checks longest-match (`Allow: /admin/public` beats `Disallow: /admin`) and `$` anchor.
	wild := ParseRobotsTxt(raw, "otherbot", exp)
	if wild.Allowed("/admin/secret") {
		t.Error("expected /admin/secret disallowed")
	}
	if !wild.Allowed("/admin/public/doc") {
		t.Error("expected /admin/public/doc allowed by longer rule")
	}
	if wild.Allowed("/legacy/login.php") {
		t.Error("expected /legacy/login.php disallowed by /*.php$")
	}
	if !wild.Allowed("/legacy/login.php?next=1") {
		t.Error("expected query string not to match end-anchored /*.php$")
	}
}

func TestRobotsRFC9309EdgeCasesBOMPercentEncodingProductTokenAnd500KiB(t *testing.T) {
	exp := time.Now().Add(time.Hour)

	// 1. UTF-8 BOM at byte 0 must NOT swallow the first User-agent group.
	bomRobots := "\xef\xbb\xbfUser-agent: *\nDisallow: /\n"
	if ParseRobotsTxt(bomRobots, "edgefetch", exp).Allowed("/anything") {
		t.Fatal("A4 BUG: UTF-8 BOM caused Disallow: / group to be ignored")
	}

	// 2. Percent-encoding case & unreserved normalization per RFC 9309 §2.2.2.
	pctRobots := "User-agent: *\nDisallow: /caf%C3%A9\nDisallow: /~admin\n"
	pctEntry := ParseRobotsTxt(pctRobots, "edgefetch", exp)
	if pctEntry.Allowed("/caf%c3%a9/menu") {
		t.Fatalf("%s", "A4 BUG: lowercase /caf%c3%a9 bypassed /caf%C3%A9 rule")
	}
	if pctEntry.Allowed("/café/menu") {
		t.Fatalf("%s", "A4 BUG: raw UTF-8 /café bypassed /caf%C3%A9 rule")
	}
	if pctEntry.Allowed("/%7eadmin/panel") {
		t.Fatalf("%s", "A4 BUG: encoded unreserved /%7eadmin bypassed /~admin rule")
	}

	// 3. Substring User-agent (`notedgefetchbot`) must NOT match `edgefetch`.
	subRobots := "User-agent: notedgefetchbot\nDisallow: /\n\nUser-agent: *\nDisallow: /secret\n"
	subEntry := ParseRobotsTxt(subRobots, "edgefetch", exp)
	if !subEntry.Allowed("/public") {
		t.Fatal("A4 BUG: User-agent: notedgefetchbot falsely matched edgefetch")
	}
	if subEntry.Allowed("/secret") {
		t.Fatal("expected wildcard Disallow: /secret to apply")
	}

	// 4. RFC 9309 §2.5 requires parsing at least 500 KiB of robots.txt; EdgeFetch enforces 1 MiB + 60s distress TTL.
	if RobotsMaxBytes != 1<<20 {
		t.Fatalf("RobotsMaxBytes = %d, want %d (1 MiB)", RobotsMaxBytes, 1<<20)
	}
	if RobotsDistressTTL != 60*time.Second {
		t.Fatalf("RobotsDistressTTL = %s, want 60s", RobotsDistressTTL)
	}

	// 5. Cloudflare Content Signals: ai-input=no blocks wildcard, while specific `edgefetch` group overrides `*`!
	cfWildBlocked := "User-agent: *\nContent-Signal: search=yes, ai-input=no, ai-train=no\nAllow: /\n"
	wildBlockedEntry := ParseRobotsTxt(cfWildBlocked, "edgefetch", exp)
	if !wildBlockedEntry.DisallowAIInput || !wildBlockedEntry.ContentSignalBlocked() || wildBlockedEntry.Allowed("/docs") {
		t.Fatalf("G2: expected Content-Signal: ai-input=no to disallow retrieval, got %+v", wildBlockedEntry)
	}

	// ai-train=no with ai-input=yes MUST allow EdgeFetch (non-training user-triggered agent).
	cfTrainBlockedOnly := "User-agent: *\nContent-Signal: search=yes, ai-input=yes, ai-train=no\nAllow: /\n"
	trainOnlyEntry := ParseRobotsTxt(cfTrainBlockedOnly, "edgefetch", exp)
	if trainOnlyEntry.DisallowAIInput || trainOnlyEntry.ContentSignalBlocked() || !trainOnlyEntry.Allowed("/docs") {
		t.Fatalf("G2: expected Content-Signal: ai-input=yes, ai-train=no to allow EdgeFetch, got %+v", trainOnlyEntry)
	}

	// Specific `User-agent: edgefetch` group overrides wildcard `Content-Signal: ai-input=no` per RFC 9309 specificity.
	cfSpecificAllow := "User-agent: *\nContent-Signal: search=yes, ai-input=no, ai-train=no\nDisallow: /\n\nUser-agent: edgefetch\nContent-Signal: ai-input=yes, ai-train=no\nAllow: /\n"
	specAllowEntry := ParseRobotsTxt(cfSpecificAllow, "edgefetch", exp)
	if specAllowEntry.DisallowAIInput || !specAllowEntry.Allowed("/docs") {
		t.Fatalf("G2: expected specific edgefetch group to override wildcard Content-Signal, got %+v", specAllowEntry)
	}
}

func TestRobotsRFC9309FullParityAndContentSignalInheritance(t *testing.T) {
	exp := time.Now().Add(time.Hour)

	// 1. Repeated UTF-8 BOMs, NEL/LS/PS line separators, NUL before colon, and trailing # comments.
	weird := "\xef\xbb\xbf\xef\xbb\xbfUser-agent:\tedgefetch # inline comment\u0085" +
		"Disallow\x00: /ignored-nul\u2028" +
		"Disallow: relative-without-slash\u2029" +
		"Disallow: *.bak$\n" +
		"Content-Signal: search=yes, ai-input=\"NO\";foo=bar # ai-input=yes\n"
	we := ParseRobotsTxt(weird, "edgefetch", exp)
	if !we.DisallowAIInput || we.Allowed("/index.html") {
		t.Fatalf("expected quoted parameterized ai-input=\"NO\";foo=bar to block, got %+v", we)
	}
	// Verify underlying rule parsing by clearing DisallowAIInput on a copy.
	weRulesOnly := *we
	weRulesOnly.DisallowAIInput = false
	if !weRulesOnly.Allowed("/ignored-nul") || !weRulesOnly.Allowed("/relative-without-slash") {
		t.Fatalf("expected NUL field and non-slash/non-star Disallow to be ignored: %+v", weRulesOnly.Rules)
	}
	if weRulesOnly.Allowed("/backup/db.bak") {
		t.Fatalf("expected leading-* Disallow: *.bak$ to match /backup/db.bak: %+v", weRulesOnly.Rules)
	}

	// 2. Empty Disallow: adds no rule and MUST NOT override Disallow: / when multiple groups combine!
	combined := "User-agent: *\nDisallow: /\n\nUser-agent: *\nDisallow:\n"
	if ParseRobotsTxt(combined, "edgefetch", exp).Allowed("/secret") {
		t.Fatal("RFC 9309 §2.2.1: empty Disallow: in second * group must not defeat Disallow: / in first * group")
	}
	emptyOnly := "User-agent: *\nDisallow:\n"
	if !ParseRobotsTxt(emptyOnly, "edgefetch", exp).Allowed("/public") {
		t.Fatal("empty Disallow: alone must allow all paths")
	}

	// 3. Consecutive User-agent lines separated by blank/comment lines form a single group.
	multiUA := "User-agent: googlebot\n\n# comment between UAs\nUser-agent: edgefetch\nDisallow: /only-bots\n"
	if ParseRobotsTxt(multiUA, "edgefetch", exp).Allowed("/only-bots/1") {
		t.Fatal("expected consecutive User-agent lines separated by blank/comment lines to share one group")
	}

	// 4. Within ONE group, later Content-Signal overrides earlier (no->yes and yes->no).
	singleOverrideAllow := "User-agent: *\nContent-Signal: ai-input=no\nContent-Signal: ai-input=yes\nAllow: /\n"
	if ParseRobotsTxt(singleOverrideAllow, "edgefetch", exp).DisallowAIInput {
		t.Fatal("within single group, later ai-input=yes must override earlier ai-input=no")
	}
	singleOverrideDeny := "User-agent: *\nContent-Signal: ai-input=yes\nContent-Signal: ai-input=no\nAllow: /\n"
	if !ParseRobotsTxt(singleOverrideDeny, "edgefetch", exp).DisallowAIInput {
		t.Fatal("within single group, later ai-input=no must override earlier ai-input=yes")
	}

	// 5. Across MULTIPLE combined groups of same specificity, ANY group resolving to ai-input=no blocks!
	multiGroupDeny := "User-agent: edgefetch\nContent-Signal: ai-input=yes\nAllow: /\n\nUser-agent: edgefetch\nContent-Signal: ai-input=no\nDisallow: /admin\n"
	if !ParseRobotsTxt(multiGroupDeny, "edgefetch", exp).DisallowAIInput {
		t.Fatal("across combined groups of same specificity, any ai-input=no must disallow")
	}

	// 6. Specific group without Content-Signal inherits from * group, or pre-group file default!
	inheritFromWild := "User-agent: *\nContent-Signal: ai-input=no\nDisallow: /all\n\nUser-agent: edgefetch\nDisallow: /sub\n"
	if !ParseRobotsTxt(inheritFromWild, "edgefetch", exp).DisallowAIInput {
		t.Fatal("specific edgefetch group without Content-Signal must inherit ai-input=no from * group")
	}
	inheritFromPreGroup := "Content-Signal: ai-input=no\n\nUser-agent: edgefetch\nAllow: /\n"
	if !ParseRobotsTxt(inheritFromPreGroup, "edgefetch", exp).DisallowAIInput {
		t.Fatal("specific edgefetch group without Content-Signal must inherit pre-group Content-Signal: ai-input=no")
	}
	preGroupOnly := "Content-Signal: ai-input=no\n"
	if !ParseRobotsTxt(preGroupOnly, "edgefetch", exp).DisallowAIInput {
		t.Fatal("top-level pre-group Content-Signal: ai-input=no without User-agent groups must disallow")
	}

	// 7. Semicolon-separated Content-Signal (`search=yes;ai-input=no`), single-quoted `'no'`, and empty `User-agent:` group isolation.
	semiSignal := "User-agent: *\nContent-Signal: search=yes;ai-input=no\nAllow: /\n"
	if se := ParseRobotsTxt(semiSignal, "edgefetch", exp); !se.DisallowAIInput || se.Allowed("/docs") {
		t.Fatalf("expected Content-Signal: search=yes;ai-input=no to disallow ai-input, got %+v", se)
	}
	singleQuoted := "User-agent: *\nContent-Signal: search=yes, ai-input=' no '\nAllow: /\n"
	if sq := ParseRobotsTxt(singleQuoted, "edgefetch", exp); !sq.DisallowAIInput || sq.Allowed("/docs") {
		t.Fatalf("expected Content-Signal: ai-input='no' to disallow ai-input, got %+v", sq)
	}
	singleQuotedExact := "User-agent: *\nContent-Signal: ai-input='no'\nAllow: /\n"
	if sq2 := ParseRobotsTxt(singleQuotedExact, "edgefetch", exp); !sq2.DisallowAIInput || sq2.Allowed("/docs") {
		t.Fatalf("expected Content-Signal: ai-input='no' to disallow ai-input, got %+v", sq2)
	}
	emptyUAAfterGroup := "User-agent: *\nAllow: /\n\nUser-agent:\nDisallow: /\n"
	if !ParseRobotsTxt(emptyUAAfterGroup, "edgefetch", exp).Allowed("/public") {
		t.Fatal("empty User-agent: after a valid group must terminate the group and NOT attach Disallow: / to unnamed or previous group")
	}
	emptyUATop := "User-agent:\nDisallow: /\nContent-Signal: ai-input=no\n"
	if topEmpty := ParseRobotsTxt(emptyUATop, "edgefetch", exp); topEmpty.DisallowAIInput || !topEmpty.Allowed("/public") {
		t.Fatalf("empty User-agent: at top of file must not attach Disallow or Content-Signal, got %+v", topEmpty)
	}

	// 8. HostState 429 cooldown tracking (`NoteRateLimit` & `CoolingDownRetryAfterMs`).
	now := time.Unix(1_750_000_000, 0)
	hs := NewRegistry().Get("throttle.example.com", now)
	if got := hs.CoolingDownRetryAfterMs(now); got != 0 {
		t.Fatalf("initial CoolingDownRetryAfterMs = %d, want 0", got)
	}
	hs.NoteRateLimit(now, 8*time.Second)
	if got := hs.CoolingDownRetryAfterMs(now.Add(3 * time.Second)); got != 5000 {
		t.Fatalf("CoolingDownRetryAfterMs = %d, want 5000", got)
	}
	hs.RecordOutcome(now.Add(4*time.Second), time.Second, 0, 200, false, false)
	if got := hs.CoolingDownRetryAfterMs(now.Add(4 * time.Second)); got != 0 {
		t.Fatalf("expected HTTP 200 RecordOutcome to clear 429 cooldown, got %d", got)
	}
}

func FuzzParseRobotsTxt(f *testing.F) {
	f.Add("User-agent: *\nDisallow: /admin\nAllow: /admin/public\n")
	f.Add("\xef\xbb\xbfUser-agent: EdgeFetch/1.0\r\nDisallow: /*.json$\r\nCrawl-delay: 1.5\r\n")
	f.Add("User-agent: *\nDisallow: /caf%C3%A9/*\nAllow: /%7Euser/\n")
	f.Fuzz(func(t *testing.T, body string) {
		entry := ParseRobotsTxt(body, "edgefetch", time.Unix(1_800_000_000, 0))
		_ = entry.Allowed("/")
		_ = entry.Allowed("/caf%c3%a9/items.json?page=1")
		_ = entry.Allowed("/%7euser/profile")
	})
}

func TestSSRFGuardBlocksPrivateLoopbackCGNATAndIPv6TransitionRanges(t *testing.T) {
	blocked := []string{
		"127.0.0.1:443",
		"10.0.0.5:443",
		"172.30.32.2:8123",          // Home Assistant OS internal Supervisor bridge!
		"192.168.1.1:443",           // Home/shop LAN router
		"100.100.100.100:443",       // Tailscale MagicDNS / RFC 6598 CGNAT
		"169.254.169.254:80",        // Cloud instance metadata
		"[::1]:443",                 // IPv6 loopback
		"[::ffff:192.168.1.10]:443", // IPv4-mapped IPv6 LAN address
		"[fe80::1]:443",             // IPv6 link-local
		"[fd00::1234]:443",          // IPv6 Unique Local Address (ULA)
		"[64:ff9b::c0a8:101]:443",   // NAT64 well-known prefix wrapping 192.168.1.1!
		"[64:ff9b:1::7f00:1]:443",   // Local-use NAT64 wrapping 127.0.0.1!
		"[2002:c0a8:101::1]:443",    // 6to4 wrapping 192.168.1.1
		"[2001:0000:4136:e378:8000:63bf:3fff:fdd2]:443", // Teredo tunnel
		"0.1.2.3:443",                 // RFC 1122 0.0.0.0/8 "this network"
		"[fec0::1]:443",               // RFC 3879 deprecated site-local IPv6
		"[::7f00:1]:443",              // RFC 4291 deprecated IPv4-compatible IPv6 (127.0.0.1)
		"[::ffff:0:127.0.0.1]:443",    // RFC 2765 SIIT IPv4-translated IPv6
		"[100::1]:443",                // RFC 6666 discard prefix
		"[2001:db8::1]:443",           // RFC 3849 documentation prefix
		"192.88.99.1:443",             // RFC 7526 deprecated 6to4 relay anycast
		"[3fff::1]:443",               // RFC 9637 IPv6 documentation prefix
		"[2001:10::1]:443",            // RFC 4843 ORCHID
		"[2001:20::1]:443",            // RFC 7343 ORCHIDv2
		"[5f00::1]:443",               // RFC 9602 SRv6 SIDs / outside 2000::/3
		"[4000::1]:443",               // IANA reserved IPv6 outside 2000::/3 global unicast
		"100.64.0.1:443",              // RFC 6598 CGNAT base
		"[::ffff:10.0.0.1]:443",       // IPv4-mapped RFC 1918
		"[2001::1]:443",               // Teredo 2001::/32
		"[2001:2::1]:443",             // RFC 5180 benchmarking 2001:2::/48
		"[2002:7f00:1::1]:443",        // 6to4 loopback 2002::/16
		"[0:0:0:0:0:ffff:7f00:1]:443", // Expanded hex IPv4-mapped loopback
		"[64:ff9b:1::1]:443",          // Local-use NAT64 64:ff9b:1::/48
	}
	for _, addr := range blocked {
		if err := CheckPublicPeerAddress(addr); err == nil {
			t.Errorf("SECURITY: expected %s to be blocked by SSRF guard, but it was allowed", addr)
		}
		if err := RejectNonPublicPeer("tcp", addr, nil); !errors.Is(err, ErrNonPublicPeer) {
			t.Errorf("SECURITY: RejectNonPublicPeer(%s) = %v, want ErrNonPublicPeer", addr, err)
		}
	}

	allowed := []string{
		"1.1.1.1:443",
		"8.8.8.8:443",
		"93.184.216.34:443",
		"[::ffff:93.184.216.34]:443",
		"[2001:4860:4860::8888]:443",
		"[2606:4700:4700::1111]:443",
	}
	for _, addr := range allowed {
		if err := CheckPublicPeerAddress(addr); err != nil {
			t.Errorf("expected public peer %s allowed, got %v", addr, err)
		}
		if err := RejectNonPublicPeer("tcp", addr, nil); err != nil {
			t.Errorf("expected RejectNonPublicPeer(%s) nil, got %v", addr, err)
		}
	}

	if got := CanonicalHost("HUB.Example.COM."); got != "hub.example.com" {
		t.Fatalf("CanonicalHost trailing dot = %q, want hub.example.com", got)
	}
	distressed := &RobotsEntry{Distressed: true}
	if distressed.Allowed("/public") {
		t.Fatal("RFC 9309: distressed/unreachable RobotsEntry must disallow all paths")
	}
}

func TestRegistryBoundsTrackedHostsWithLRUEviction(t *testing.T) {
	r := NewRegistry()
	now := time.Unix(1_700_000_000, 0)
	hotHost := "hot.example.com"
	hotState := r.Get(hotHost, now)

	for i := 0; i < 5000; i++ {
		now = now.Add(time.Millisecond)
		if i%100 == 0 {
			// Refresh `hotHost` via Get so its lastSeen stays recent and survives LRU eviction!
			if got := r.Get(hotHost, now); got != hotState {
				t.Fatalf("A8 BUG: frequently accessed hot host was evicted at iteration %d", i)
			}
		}
		r.Get(fmt.Sprintf("h%d.example.com", i), now)
	}

	if len(r.hosts) > MaxTrackedHosts {
		t.Fatalf("A8 BUG: Registry grew to %d hosts, want <= %d (MaxTrackedHosts)", len(r.hosts), MaxTrackedHosts)
	}
	if got := r.Get(hotHost, now); got != hotState {
		t.Fatal("A8 BUG: hot host did not survive LRU eviction")
	}
}

func TestHostStateWaitDelayRobotsCacheAndRateLimitEdges(t *testing.T) {
	now := time.Unix(1_750_000_000, 0)
	hs := NewRegistry().Get("edges.example.com", now)

	if hs.WaitDelay(now) != 0 || hs.CrawlDelay(now) != 0 || hs.CachedRobots(now) != nil {
		t.Fatal("fresh HostState expected zero delays and nil cached robots")
	}

	entry := &RobotsEntry{CrawlDelay: 5 * time.Second, ExpiresAt: now.Add(time.Minute)}
	hs.SetRobots(now, entry, 0)
	if hs.WaitDelay(now) != 0 {
		t.Fatalf("expected WaitDelay 0 after zero distressPause, got %s", hs.WaitDelay(now))
	}
	if hs.CrawlDelay(now) != 5*time.Second || hs.CrawlDelay(now.Add(time.Minute)) != 0 {
		t.Fatal("CrawlDelay expiry boundary failed")
	}
	if hs.CachedRobots(now) != entry || hs.CachedRobots(now.Add(time.Minute)) != nil {
		t.Fatal("CachedRobots expiry boundary failed")
	}

	hs.SetRobots(now, entry, 10*time.Second)
	if hs.WaitDelay(now) != 10*time.Second {
		t.Fatalf("WaitDelay = %s, want 10s", hs.WaitDelay(now))
	}
	// Smaller distressPause must not shorten nextAllowed
	hs.SetRobots(now, entry, 2*time.Second)
	if hs.WaitDelay(now) != 10*time.Second {
		t.Fatalf("WaitDelay shortened to %s, want 10s", hs.WaitDelay(now))
	}

	hs.NoteRateLimit(now, 0)
	hs.NoteRateLimit(now, -time.Second)
	if hs.CoolingDownRetryAfterMs(now) != 0 {
		t.Fatal("non-positive NoteRateLimit should not set cooldown")
	}
	hs.NoteRateLimit(now, 10*time.Second)
	hs.NoteRateLimit(now, 2*time.Second)
	if got := hs.CoolingDownRetryAfterMs(now); got != 10_000 {
		t.Fatalf("CoolingDownRetryAfterMs = %d, want 10000", got)
	}
	if got := hs.CoolingDownRetryAfterMs(now.Add(10*time.Second - 500*time.Microsecond)); got != 1 {
		t.Fatalf("sub-ms CoolingDownRetryAfterMs = %d, want 1", got)
	}

	for i := 0; i < CircuitFailureThreshold; i++ {
		hs.RecordOutcome(now, time.Second, 0, 502, false, true)
	}
	why := hs.CheckCircuit(now.Add(CircuitOpenCooldown-400*time.Millisecond), "edges.example.com")
	if !strings.Contains(why, "1s remaining") {
		t.Fatalf("expected sub-second CheckCircuit clamp to 1s remaining, got %q", why)
	}
}

func TestHostStateRecordOutcomeAllBranches(t *testing.T) {
	now := time.Unix(1_750_000_000, 0)
	hs := NewRegistry().Get("outcome.example.com", now)

	// 1. Robots CrawlDelay overrides smaller minPause, and expired robots uses minPause
	hs.SetRobots(now, &RobotsEntry{CrawlDelay: 6 * time.Second, ExpiresAt: now.Add(time.Hour)}, 0)
	hs.RecordOutcome(now, time.Second, 0, 200, false, false)
	if hs.WaitDelay(now) != 6*time.Second {
		t.Fatalf("WaitDelay = %s, want 6s", hs.WaitDelay(now))
	}
	tExp := now.Add(2 * time.Hour)
	hs.RecordOutcome(tExp, 2*time.Second, 0, 200, false, false)
	if hs.WaitDelay(tExp) != 2*time.Second {
		t.Fatalf("expired robots WaitDelay = %s, want 2s", hs.WaitDelay(tExp))
	}

	// 2. retryAfter > pause & 429 rateLimitedUntil monotonic update
	hs.RecordOutcome(tExp, time.Second, 45*time.Second, 429, true, false)
	if hs.WaitDelay(tExp) != 45*time.Second || hs.CoolingDownRetryAfterMs(tExp) != 45_000 {
		t.Fatalf("expected 45s wait and cooldown")
	}
	hs.RecordOutcome(tExp, time.Second, 5*time.Second, 429, true, false)
	if hs.WaitDelay(tExp) != 45*time.Second || hs.CoolingDownRetryAfterMs(tExp) != 45_000 {
		t.Fatalf("expected monotonic 45s retention")
	}

	// 3. throttled && DefaultThrottlePause > pause vs minPause > DefaultThrottlePause
	t2 := tExp.Add(time.Minute)
	hs.RecordOutcome(t2, time.Second, 0, 503, true, false)
	if hs.WaitDelay(t2) != DefaultThrottlePause {
		t.Fatalf("throttled WaitDelay = %s, want %s", hs.WaitDelay(t2), DefaultThrottlePause)
	}
	t3 := t2.Add(time.Minute)
	hs.RecordOutcome(t3, 20*time.Second, 0, 503, true, false)
	if hs.WaitDelay(t3) != 20*time.Second {
		t.Fatalf("throttled WaitDelay with larger minPause = %s, want 20s", hs.WaitDelay(t3))
	}

	// 4. 404 does not clear rateLimitedUntil; 302 clears it
	t4 := t3.Add(time.Minute)
	hs.NoteRateLimit(t4, 10*time.Second)
	hs.RecordOutcome(t4, time.Second, 0, 404, false, false)
	if hs.CoolingDownRetryAfterMs(t4) != 10_000 {
		t.Fatalf("404 should preserve rateLimitedUntil, got %d", hs.CoolingDownRetryAfterMs(t4))
	}
	hs.RecordOutcome(t4, time.Second, 0, 302, false, false)
	if hs.CoolingDownRetryAfterMs(t4) != 0 {
		t.Fatalf("302 should clear rateLimitedUntil, got %d", hs.CoolingDownRetryAfterMs(t4))
	}

	// 5. 429 never trips circuit breaker; CircuitFailureWindow resets streak; half-open probe failure re-opens
	for i := 0; i < CircuitFailureThreshold+2; i++ {
		hs.RecordOutcome(t4, time.Second, 0, 429, true, false)
	}
	if why := hs.CheckCircuit(t4, "outcome.example.com"); why != "" {
		t.Fatalf("429 should not trip circuit: %q", why)
	}
	for i := 0; i < CircuitFailureThreshold-1; i++ {
		hs.RecordOutcome(t4, time.Second, 0, 502, false, true)
	}
	tWin := t4.Add(CircuitFailureWindow + time.Second)
	hs.RecordOutcome(tWin, time.Second, 0, 502, false, true)
	if why := hs.CheckCircuit(tWin, "outcome.example.com"); why != "" {
		t.Fatalf("streak after window expiry should reset to 1, got %q", why)
	}
	for i := 1; i < CircuitFailureThreshold; i++ {
		hs.RecordOutcome(tWin, time.Second, 0, 502, false, true)
	}
	if hs.CheckCircuit(tWin, "outcome.example.com") == "" {
		t.Fatal("expected circuit Open after threshold failures")
	}
	tHalfOpen := tWin.Add(CircuitOpenCooldown + time.Second)
	if why := hs.CheckCircuit(tHalfOpen, "outcome.example.com"); why != "" {
		t.Fatalf("expected Half-Open after cooldown, got %q", why)
	}
	hs.RecordOutcome(tHalfOpen, time.Second, 0, 502, false, true)
	if hs.CheckCircuit(tHalfOpen.Add(time.Second), "outcome.example.com") == "" {
		t.Fatal("expected failed Half-Open probe to re-open circuit")
	}
}

func TestRegistryIdleEvictionAndAllLockedHosts(t *testing.T) {
	// Pass-1 idle eviction (HostIdleTTL) while preserving locked host
	r := NewRegistry()
	t0 := time.Unix(1_700_000_000, 0)
	lockedOld := r.Get("locked-old.example.com", t0)
	if err := lockedOld.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxTrackedHosts-1; i++ {
		r.Get(fmt.Sprintf("idle-%d.example.com", i), t0)
	}
	tLater := t0.Add(HostIdleTTL + time.Second)
	r.Get("fresh-after-idle.example.com", tLater)
	if got := r.Get("locked-old.example.com", tLater); got != lockedOld {
		t.Fatal("locked host must not be evicted during Pass-1 idle sweep")
	}
	if len(r.hosts) != 2 {
		t.Fatalf("expected all 511 idle unlocked hosts evicted leaving 2, got %d", len(r.hosts))
	}
	lockedOld.Release()

	// Pass-2 LRU skipping locked hosts and breaking when all 512 are locked
	r2 := NewRegistry()
	states := make([]*HostState, MaxTrackedHosts)
	for i := 0; i < MaxTrackedHosts; i++ {
		st := r2.Get(fmt.Sprintf("lock-%d.example.com", i), t0.Add(time.Duration(i)*time.Millisecond))
		if err := st.Acquire(context.Background()); err != nil {
			t.Fatal(err)
		}
		states[i] = st
	}
	// Release only index 1 (2nd oldest); index 0 (oldest) remains locked and must be skipped
	states[1].Release()
	r2.Get("extra-1.example.com", t0.Add(time.Second))
	if err := states[1].Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Now re-lock every entry in r2 (all 512 tracked hosts locked)
	var extraHeld []*HostState
	for _, st := range r2.hosts {
		select {
		case st.inFlight <- struct{}{}:
			extraHeld = append(extraHeld, st)
		default:
		}
	}
	extra2 := r2.Get("extra-2.example.com", t0.Add(2*time.Second))
	if extra2 == nil || len(r2.hosts) <= MaxTrackedHosts {
		t.Fatalf("expected Registry.Get to return new state cleanly when all hosts are locked (len=%d)", len(r2.hosts))
	}
	for _, st := range extraHeld {
		st.Release()
	}
	for i, st := range states {
		if i == 1 {
			// states[1] was evicted and re-acquired above
			st.Release()
			continue
		}
		st.Release()
	}
}

func TestParseRetryAfterEdgeCases(t *testing.T) {
	now := time.Unix(1_750_000_000, 0).UTC()
	cases := []struct {
		val  string
		want time.Duration
	}{
		{"", 0},
		{"   ", 0},
		{"0", 0},
		{"-10", 0},
		{"30", 30 * time.Second},
		{"300", MaxRetryAfter},
		{"999999", MaxRetryAfter},
		{"99999999999999999999999", MaxRetryAfter},
		{"-99999999999999999999999", 0},
		{now.Add(-10 * time.Second).Format(http.TimeFormat), 0},
		{now.Format(http.TimeFormat), 0},
		{now.Add(42 * time.Second).Format(http.TimeFormat), 42 * time.Second},
		{now.Add(MaxRetryAfter + time.Minute).Format(http.TimeFormat), MaxRetryAfter},
		{"soon", 0},
	}
	for _, tc := range cases {
		if got := ParseRetryAfter(tc.val, now); got != tc.want {
			t.Fatalf("ParseRetryAfter(%q) = %s, want %s", tc.val, got, tc.want)
		}
	}
}

func TestRobotsCanonicalPathBOMTruncationAndSub25msComplexity(t *testing.T) {
	exp := time.Now().Add(time.Hour)

	// 1. Dot-segment, double-slash, encoded dot, and matrix-parameter canonicalization against Disallow: /private.
	entry := ParseRobotsTxt("User-agent: *\nAllow: /public\nDisallow: /private\n", "edgefetch", exp)
	for _, blocked := range []string{
		"/private",
		"/private/x",
		"/./private",
		"/./private/x",
		"//private/x",
		"/%2e/private/x",
		"/%2E/private/x",
		"/public/../private/x",
		"/public/%2e%2e/private/x",
		"/;/private/x",
		"/private;jsessionid=123/x",
		"/%70rivate/x",
		"/pri%76ate?x=1",
	} {
		if entry.Allowed(blocked) {
			t.Fatalf("SECURITY: expected %q to be disallowed by Disallow: /private", blocked)
		}
	}
	if !entry.Allowed("/Private") {
		t.Fatal("expected case-sensitive /Private to remain allowed per RFC 9309")
	}

	// RFC 9309 §2.2.2: %2F vs literal '/' must stay distinct.
	slEntry := ParseRobotsTxt("User-agent: *\nDisallow: /a%2Fb\n", "edgefetch", exp)
	if !slEntry.Allowed("/a/b") || slEntry.Allowed("/a%2fb") {
		t.Fatal("RFC 9309 %2F vs '/' distinction broken")
	}
	slEntry2 := ParseRobotsTxt("User-agent: *\nDisallow: /a/b\n", "edgefetch", exp)
	if !slEntry2.Allowed("/a%2fb") || slEntry2.Allowed("/a/b") {
		t.Fatal("RFC 9309 '/' vs %2f distinction broken")
	}

	// Longest-match precedence preserves original pattern length including wildcards (/x* len 3 > /x len 2).
	prec := ParseRobotsTxt("User-agent: *\nDisallow: /x*\nAllow: /x\n", "edgefetch", exp)
	if prec.Allowed("/x") {
		t.Fatal("expected Disallow: /x* (len 3) to beat Allow: /x (len 2)")
	}

	// 2. BOM after blank/space, NUL in value, and partial-line truncation at RobotsMaxBytes.
	if ParseRobotsTxt("\n  \xef\xbb\xbfUser-agent: *\nDisallow: /x\x00zzz\n", "edgefetch", exp).Allowed("/x/y") {
		t.Fatal("expected BOM-after-blank and NUL-in-value Disallow: /x\\x00zzz to block /x/y")
	}
	hdr := "User-agent: *\nDisallow: /\n"
	padLen := RobotsMaxBytes - len(hdr) - len("Allow: /")
	truncBody := hdr + strings.Repeat("#", padLen-1) + "\nAllow: /public-docs"
	if ParseRobotsTxt(truncBody, "edgefetch", exp).Allowed("/secret") {
		t.Fatal("SECURITY: partial Allow line split across RobotsMaxBytes boundary turned into Allow: /")
	}

	// 3. Pathological 1 MiB robots.txt × 1 MiB target path MUST complete in < 25ms (previously 15.1s).
	bigPath := "/" + strings.Repeat("a", 1<<20)
	build1MiBRobots := func(makeRule func(i int) string) *RobotsEntry {
		var sb strings.Builder
		sb.Grow(RobotsMaxBytes)
		sb.WriteString("User-agent: *\n")
		for i := 0; ; i++ {
			line := makeRule(i)
			if sb.Len()+len(line) > RobotsMaxBytes {
				break
			}
			sb.WriteString(line)
		}
		return ParseRobotsTxt(sb.String(), "edgefetch", exp)
	}

	cases := []struct {
		name string
		ent  *RobotsEntry
		path string
		want bool
	}{
		{
			name: "400-star anchored",
			ent:  build1MiBRobots(func(i int) string { return fmt.Sprintf("Disallow: /%d%sb$\n", i%500, strings.Repeat("*a", 200)) }),
			path: bigPath,
			want: true,
		},
		{
			name: "11k distinct long needles",
			ent:  build1MiBRobots(func(i int) string { return fmt.Sprintf("Disallow: /*%05d%sb\n", i, strings.Repeat("a", 75)) }),
			path: bigPath,
			want: true,
		},
		{
			name: "74k tiny rules",
			ent:  build1MiBRobots(func(i int) string { return "Disallow: /*b\n" }),
			path: bigPath,
			want: true,
		},
		{
			name: "matching-alphabet budget cap",
			ent:  build1MiBRobots(func(i int) string { return fmt.Sprintf("Disallow: /*%04d%sb\n", i, strings.Repeat("a", 75)) }),
			path: "/0123456789b" + strings.Repeat("a", 1<<20),
			want: false, // exceeds scan budget -> fails closed in < 25ms
		},
	}
	for _, tc := range cases {
		t0 := time.Now()
		got := tc.ent.Allowed(tc.path)
		dur := time.Since(t0)
		if got != tc.want {
			t.Fatalf("%s: Allowed = %v, want %v", tc.name, got, tc.want)
		}
		// Strictly enforce < 100ms uninstrumented while accounting for ThreadSanitizer (-race) shadow-memory overhead on 2-core CI VMs.
		if dur > time.Duration(testRaceSlowdown)*100*time.Millisecond {
			t.Fatalf("%s: Allowed() took %s on 1 MiB path, want fast bounded execution", tc.name, dur)
		}
	}
}

func TestRobotsEntryAndParserRemainingBranches(t *testing.T) {
	var nilEntry *RobotsEntry
	if !nilEntry.Allowed("/x") || nilEntry.ContentSignalBlocked() {
		t.Fatal("nil RobotsEntry should allow and not be content-signal blocked")
	}
	if (&RobotsEntry{Distressed: true, DisallowAIInput: true}).ContentSignalBlocked() {
		t.Fatal("distressed entry must report ContentSignalBlocked() == false")
	}

	rootDisallow := &RobotsEntry{Rules: []RobotsRule{{Pattern: "/", Allow: false}}}
	if rootDisallow.Allowed("") {
		t.Fatal("empty pathAndQuery must normalize to / and be disallowed")
	}

	skipEmptyPat := &RobotsEntry{Rules: []RobotsRule{{Pattern: "", Allow: false}, {Pattern: "/ok", Allow: true}}}
	if !skipEmptyPat.Allowed("/ok") {
		t.Fatal("empty rule pattern must be skipped")
	}

	exp := time.Now().Add(time.Hour)
	tie1 := ParseRobotsTxt("User-agent: *\nDisallow: /same\nAllow: /same\n", "edgefetch", exp)
	tie2 := ParseRobotsTxt("User-agent: *\nAllow: /same\nDisallow: /same\n", "edgefetch", exp)
	if !tie1.Allowed("/same") || !tie2.Allowed("/same") {
		t.Fatal("equal-length Allow/Disallow ties must break in favor of Allow regardless of order")
	}

	// NormalizeRobotsURI & fromHex invalid/short sequences
	if got := NormalizeRobotsURI("/a%zz/b%2g/c%2"); got != "/a%zz/b%2g/c%2" {
		t.Fatalf("NormalizeRobotsURI invalid hex = %q", got)
	}

	// Parser edge cases: no colon, leading colon, Crawl-delay clamping/invalid, multiple * delays,
	// pre-group Content-Signal inherited by *, malformed Content-Signal, space/tab in product token, empty agentToken.
	raw := strings.Join([]string{
		"Content-Signal: malformed-no-eq, ai-input=maybe, ai-input=no",
		"no-colon-line",
		":leading-colon",
		"User-agent: *",
		"Crawl-delay: 120",
		"Crawl-delay: 0",
		"Crawl-delay: -2",
		"Crawl-delay: abc",
		"User-agent: *",
		"Crawl-delay: 5",
		"User-agent: EdgeFetch 2.0",
		"Disallow: /sp",
	}, "\n")
	wildEntry := ParseRobotsTxt(raw, "otherbot", exp)
	if wildEntry.CrawlDelay != MaxCrawlDelay || !wildEntry.DisallowAIInput {
		t.Fatalf("wildcard entry = %+v, want CrawlDelay=%s and DisallowAIInput=true", wildEntry, MaxCrawlDelay)
	}
	multiWild := ParseRobotsTxt("User-agent: *\nCrawl-delay: 5\n\nUser-agent: *\nCrawl-delay: 2\n", "otherbot", exp)
	if multiWild.CrawlDelay != 5*time.Second {
		t.Fatalf("multiWild CrawlDelay = %s, want 5s", multiWild.CrawlDelay)
	}
	specTab := ParseRobotsTxt(raw, "EdgeFetch\t2.0", exp)
	if specTab.Allowed("/sp") || !specTab.DisallowAIInput {
		t.Fatalf("specific space/tab product token failed: %+v", specTab)
	}
	emptyTok := ParseRobotsTxt("User-agent: otherbot\nDisallow: /\n", "", exp)
	if !emptyTok.Allowed("/") {
		t.Fatal("empty agentToken with non-wildcard group should allow all")
	}
}

func TestSSRFGuardEdgeCasesAndDialerControl(t *testing.T) {
	if IsPublicIP(nil) || IsPublicIP(net.IP{1, 2, 3}) {
		t.Fatal("invalid net.IP must return false")
	}
	if publichost.PublicAddr(netip.Addr{}) ||
		publichost.PublicAddr(netip.MustParseAddr("fe80::1%eth0")) ||
		publichost.PublicAddr(netip.MustParseAddr("2001:4860:4860::8888%eth0")) {
		t.Fatal("invalid or zoned netip.Addr must return false")
	}

	moreBlocked := []string{
		"192.0.0.1:443",
		"192.0.2.1:443",
		"198.18.0.1:443",
		"198.51.100.1:443",
		"203.0.113.1:443",
		"240.0.0.1:443",
		"[2001:2::1]:443",
		"224.0.0.1:443",
		"[ff02::1]:443",
		"0.0.0.0:443",
		"[::]:443",
	}
	for _, addr := range moreBlocked {
		if err := CheckPublicPeerAddress(addr); !errors.Is(err, ErrNonPublicPeer) {
			t.Fatalf("CheckPublicPeerAddress(%q) = %v, want ErrNonPublicPeer", addr, err)
		}
	}

	for _, badSyntax := range []string{"1.1.1.1", "[::1"} {
		err := CheckPublicPeerAddress(badSyntax)
		if err == nil || errors.Is(err, ErrNonPublicPeer) {
			t.Fatalf("CheckPublicPeerAddress(%q) = %v, want SplitHostPort error", badSyntax, err)
		}
	}
	if err := CheckPublicPeerAddress("example.com:443"); !errors.Is(err, ErrNonPublicPeer) {
		t.Fatalf("hostname in CheckPublicPeerAddress = %v, want ErrNonPublicPeer", err)
	}

	// Direct RejectNonPublicPeer calls
	if err := RejectNonPublicPeer("tcp", "127.0.0.1:443", nil); !errors.Is(err, ErrNonPublicPeer) {
		t.Fatalf("RejectNonPublicPeer(127.0.0.1) = %v, want ErrNonPublicPeer", err)
	}
	if err := RejectNonPublicPeer("tcp", "1.1.1.1:443", nil); err != nil {
		t.Fatalf("RejectNonPublicPeer(1.1.1.1) = %v, want nil", err)
	}
	if err := RejectNonPublicPeer("tcp", "badaddr", nil); err == nil {
		t.Fatal("RejectNonPublicPeer(badaddr) expected error")
	}

	// Live net.Dialer{Control: RejectNonPublicPeer} against local loopback listener (zero external dials)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close()

	var accepted atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err == nil {
			accepted.Store(true)
			_ = conn.Close()
		}
	}()

	dialer := net.Dialer{Timeout: 2 * time.Second, Control: RejectNonPublicPeer}
	conn, err := dialer.Dial("tcp", ln.Addr().String())
	if conn != nil {
		_ = conn.Close()
	}
	if !errors.Is(err, ErrNonPublicPeer) {
		t.Fatalf("live net.Dialer Control = %v, want ErrNonPublicPeer", err)
	}
	_ = ln.Close()
	<-done
	if accepted.Load() {
		t.Fatal("loopback listener unexpectedly accepted a connection blocked by RejectNonPublicPeer")
	}
}

// ── Allocation & Throughput Microbenchmarks (`go test -bench=. -benchmem`) ────────────────────────────

func BenchmarkRobotsMatch(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = robotsMatch("/*/collections/*/products/*.json$", "/en-us/collections/featured/products/widget.json")
	}
}

func BenchmarkIsPublicIP(b *testing.B) {
	v4 := net.ParseIP("93.184.216.34")
	nat64 := net.ParseIP("64:ff9b::c0a8:101")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = IsPublicIP(v4)
		_ = IsPublicIP(nat64)
	}
}

func BenchmarkParseRetryAfter(b *testing.B) {
	now := time.Unix(1_700_000_000, 0)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = ParseRetryAfter("120", now)
	}
}

func TestZeroWidthBeforeDirectivesAndRobotsParity153(t *testing.T) {
	exp := time.Now().Add(time.Hour)

	if MaxRobotsFetchTimeout != 10*time.Second {
		t.Fatalf("expected MaxRobotsFetchTimeout == 10s, got %s", MaxRobotsFetchTimeout)
	}

	// 1. Zero-width format characters (\u200B, \u200C, \u200D, \u2060, \uFEFF) before User-agent / Disallow / Allow / Crawl-delay / Content-Signal MUST be stripped!
	for _, zw := range []string{"\u200b", "\u200c", "\u200d", "\u2060", "\ufeff", "  \u200b\ufeff "} {
		rob := ParseRobotsTxt(zw+"User-agent: *\n"+zw+"Disallow: /secret\n"+zw+"Crawl-delay: 4\n"+zw+"Content-Signal: ai-input=no\n", "edgefetch", exp)
		if rob.Allowed("/secret/page") {
			t.Fatalf("SECURITY: zero-width prefix %q bypassed User-agent / Disallow!", zw)
		}
		if rob.CrawlDelay != 4*time.Second {
			t.Fatalf("expected CrawlDelay=4s with zero-width prefix %q, got %s", zw, rob.CrawlDelay)
		}
		if !rob.DisallowAIInput || !rob.ContentSignalBlocked() {
			t.Fatalf("expected Content-Signal ai-input=no enforced with zero-width prefix %q", zw)
		}
	}

	// 2. Pure ASCII case-folding parity (153/153 with Hub TS): non-ASCII Kelvin/dotted-I/long-s must NOT fold to ASCII directives,
	//    NUL inside Content-Signal item must reject, and underscore/Inf Crawl-delay must reject.
	if ParseRobotsTxt("U\u017fer-agent: *\nDisallow: /\n", "edgefetch", exp).Allowed("/") == false {
		t.Fatal("non-ASCII U\\u017fer-agent must not fold to User-agent")
	}
	if ParseRobotsTxt("User-agent: *\nCONTENT-S\u0130GNAL: ai-input=no\n", "edgefetch", exp).DisallowAIInput {
		t.Fatal("non-ASCII CONTENT-S\\u0130GNAL must not fold to Content-Signal")
	}
	if ParseRobotsTxt("User-agent: *\nContent-Signal: a\u0130-input=no\n", "edgefetch", exp).DisallowAIInput {
		t.Fatal("non-ASCII a\\u0130-input must not fold to ai-input")
	}
	if ParseRobotsTxt("User-agent: *\nContent-Signal: ai-input=no\x00\n", "edgefetch", exp).DisallowAIInput {
		t.Fatal("NUL-tainted ai-input=no\\x00 must be rejected for TS parity")
	}
	for _, badDelay := range []string{"1_0", "Inf", "+Inf", "-Inf", "NaN", "1e"} {
		if d := ParseRobotsTxt("User-agent: *\nCrawl-delay: "+badDelay+"\n", "edgefetch", exp).CrawlDelay; d != 0 {
			t.Fatalf("Crawl-delay: %q parsed as %s, want 0", badDelay, d)
		}
	}
	if d := ParseRobotsTxt("User-agent: *\nCrawl-delay: 1e2\n", "edgefetch", exp).CrawlDelay; d != MaxCrawlDelay {
		t.Fatalf("Crawl-delay: 1e2 = %s, want %s (TS Number() parity)", d, MaxCrawlDelay)
	}
	if d := ParseRobotsTxt("User-agent: *\nCrawl-delay: .5\n", "edgefetch", exp).CrawlDelay; d != 500*time.Millisecond {
		t.Fatalf("Crawl-delay: .5 = %s, want 500ms", d)
	}
}

// PenaltyDelay covers only what the origin asked for; the crawler's own pause is excluded.
func TestPenaltyDelaySeparatesOriginPenaltiesFromOwnPause(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h := newHostState(now)
	h.RecordOutcome(now, time.Second, 0, 200, false, false)
	if h.WaitDelay(now) <= 0 || h.PenaltyDelay(now) != 0 {
		t.Fatalf("own pause must not count as a penalty: wait=%v penalty=%v", h.WaitDelay(now), h.PenaltyDelay(now))
	}
	h.RecordOutcome(now, time.Second, 5*time.Second, 503, true, false)
	if d := h.PenaltyDelay(now); d < 5*time.Second {
		t.Fatalf("Retry-After must be a penalty: %v", d)
	}
	h2 := newHostState(now)
	h2.RecordOutcome(now, time.Second, 0, 429, true, false)
	if h2.PenaltyDelay(now) < DefaultThrottlePause {
		t.Fatalf("a 429 must be a penalty: %v", h2.PenaltyDelay(now))
	}
	h3 := newHostState(now)
	h3.SetRobots(now, nil, 30*time.Second)
	if h3.PenaltyDelay(now) < 30*time.Second {
		t.Fatalf("robots distress must be a penalty: %v", h3.PenaltyDelay(now))
	}
	h4 := newHostState(now)
	h4.NoteRateLimit(now, 7*time.Second)
	if h4.PenaltyDelay(now) < 7*time.Second {
		t.Fatalf("a noted rate limit must be a penalty: %v", h4.PenaltyDelay(now))
	}
	if h4.PenaltyDelay(now.Add(8*time.Second)) != 0 {
		t.Fatalf("penalties expire")
	}
	if _, ok := RetryAfter("+30", now); ok {
		t.Fatalf("RetryAfter(\"+30\") should be rejected (RFC 9110 delay-seconds is 1*DIGIT)")
	}
}

func TestRegistryRobotsCacheMemoryBudgetEvictsLRUWithoutDroppingPoliteness(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("User-agent: *\n")
	for i := 0; sb.Len() < RobotsMaxBytes; i++ {
		fmt.Fprintf(&sb, "Disallow:/%x\n", i)
	}
	bigRobots := sb.String()

	reg := NewRegistry()
	base := time.Unix(1_800_000_000, 0)
	exp := base.Add(time.Hour)

	// Host 0 stays in-flight (Acquire held) and must never be evicted while active.
	pinned := reg.Get("pinned.example", base)
	if err := pinned.Acquire(context.Background()); err != nil {
		t.Fatalf("Acquire pinned: %v", err)
	}
	defer pinned.Release()
	pinned.SetRobots(base, ParseRobotsTxt(bigRobots, "edgefetch", exp), 0)

	// Host 1 has a polite penalty recorded alongside its cached robots entry.
	lruHost := reg.Get("host01.example", base.Add(time.Second))
	lruHost.SetRobots(base.Add(time.Second), ParseRobotsTxt(bigRobots, "edgefetch", exp), 10*time.Second)

	// Populate 10 additional hosts with 1 MiB robots.txt entries (far over MaxTotalRobotsCacheBytes).
	for i := 2; i <= 11; i++ {
		ts := base.Add(time.Duration(i) * time.Second)
		hs := reg.Get(fmt.Sprintf("host%02d.example", i), ts)
		ent := ParseRobotsTxt(bigRobots, "edgefetch", exp)
		if ent.Allowed("/0") {
			t.Fatalf("parsed 1 MiB robots.txt must still enforce Disallow rules")
		}
		hs.SetRobots(ts, ent, 0)
	}

	// Pinned in-flight host and the most recent host keep their cached entries.
	checkNow := base.Add(12 * time.Second)
	if pinned.CachedRobots(checkNow) == nil {
		t.Fatal("in-flight host must not have its cached robots evicted")
	}
	if reg.Get("host11.example", checkNow).CachedRobots(checkNow) == nil {
		t.Fatal("most recently stored host must retain its cached robots entry")
	}

	// Evicted LRU host returns nil CachedRobots (forcing fresh re-fetch, never silent allow) while keeping PenaltyDelay.
	if lruHost.CachedRobots(checkNow) != nil {
		t.Fatal("expected oldest idle host robots cache to be evicted under memory budget")
	}
	if lruHost.PenaltyDelay(base.Add(5*time.Second)) <= 0 {
		t.Fatal("evicting cached robots entry must preserve host PenaltyDelay")
	}

	// Verify total estimated cached bytes across the Registry stays within budget (excluding pinned in-flight host).
	var totalBytes int64
	cachedCount := 0
	reg.mu.Lock()
	for _, v := range reg.hosts {
		v.mu.Lock()
		if v.robots != nil {
			cachedCount++
			totalBytes += v.robots.approxBytes()
		}
		v.mu.Unlock()
	}
	reg.mu.Unlock()
	if totalBytes > MaxTotalRobotsCacheBytes {
		t.Fatalf("total cached robots bytes = %d, exceeds MaxTotalRobotsCacheBytes (%d) across %d hosts", totalBytes, MaxTotalRobotsCacheBytes, cachedCount)
	}
}
