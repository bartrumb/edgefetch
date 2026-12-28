package crawl

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

// fetchRobots implements RFC 9309 §2.3.1 & §2.4 (following up to MaxRedirects = 5 validated redirects):
//   - 3xx (up to 5 consecutive public redirects): validate Location via `c.allow` and follow; > 5 valid redirects -> unavailable (allow all).
//   - 2xx: parse rules and cache for Cache-Control max-age clamped to [60s, RobotsCacheTTL (24h)].
//   - 4xx except 429 (e.g. 404, 403, 410): "unavailable" -> allow all for clamped Cache-Control max-age / RobotsCacheTTL (24h).
//   - NXDOMAIN (`IsNotFound` / `"no such host"` without timeout): `DNSNotFound: true` -> `"dns_not_found"` (never `robots_unreachable`).
//   - 429, 5xx, mid-stream body read error, or redirect to a forbidden address: "unreachable" -> disallow all for RobotsDistressTTL (60s).
//   - No answer before headers (timeout, network error): allow all for RobotsDistressTTL. A 5 s tarpit timeout on the body counts up to its last whole line.
func (c *Crawler) fetchRobots(ctx context.Context, target *url.URL) (*politeness.RobotsEntry, time.Duration) {
	return c.fetchRobotsWithUA(ctx, target, c.userAgent)
}

// ValidateCall checks batch bounds, `Accept` kinds, URL rules, and default `robots.txt` enforcement before network IO.
func ValidateCall(call FetchCall, allow func(*url.URL) error) (code, msg string, ok bool) {
	return ValidateCallWithBypassHosts(nil, call, allow, nil)
}

// ExecuteCallWithSink enforces `MaxSeconds`, runs `c.RunWithSink`, and logs batch summary metrics.
func ExecuteCallWithSink(ctx context.Context, c *Crawler, call FetchCall, log *slog.Logger, sink ResultSink) FetchReply {
	return ExecuteCallWithTrace(ctx, c, call, nil, log, sink)
}

// NewHandler constructs an unauthenticated HTTP router (/healthz, /fetch) for loopback or isolated container bridges.
func NewHandler(c *Crawler, allow func(*url.URL) error) http.Handler {
	return NewAuthenticatedHandler(c, allow, "")
}

// runAuxiliaryFetch is a test helper wrapping runAuxiliaryFetchProbe with metadataProbe=false.
func (c *Crawler) runAuxiliaryFetch(ctx context.Context, targetURL, accept string, maxBytes int, opts Options) (Result, []byte, bool) {
	return c.runAuxiliaryFetchProbe(ctx, targetURL, accept, maxBytes, opts, false, SameHost)
}
