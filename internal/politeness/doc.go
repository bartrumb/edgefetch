// Package politeness serializes requests per host, enforces `Retry-After` cooldowns, trips a
// circuit breaker on failing origins, matches `/robots.txt` rules, and blocks non-public peer
// addresses at dial time.
//
//   - Cancelable host locks: [HostState] uses a buffered `chan struct{}` (capacity 1) for the
//     lock and a separate `sync.Mutex` for fields, so waiting requests stop as soon as their
//     context ends.
//   - Separate pacing and failure tracking: `nextAllowed` spaces out our own requests while
//     `penaltyUntil` tracks site-requested waits from `Retry-After` or HTTP `429`. A `429`
//     slows traffic down without tripping the circuit breaker; five consecutive transport or
//     5xx errors within a minute open the circuit for 30 seconds.
//   - Linear `robots.txt` matching: evaluates RFC 9309 `*` and `$` patterns and
//     `Content-Signal: ai-input=no` in linear time without regular expressions, checking both
//     raw and normalized paths inside a 4 MiB scan cap.
//   - Dial-time address check: [RejectNonPublicPeer] inspects the resolved `netip.Addr` inside
//     `net.Dialer.Control` right before TCP `connect()`, blocking DNS rebinding to private,
//     loopback, link-local, CGNAT, or IPv6 transition addresses.
package politeness
