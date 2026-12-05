package crawl

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

const (
	MaxRequestsPerCall       = 400
	MaxCallBodyBytes         = 1 << 20 // 1 MiB request payload ceiling
	DefaultMaxSeconds        = 600
	MaxMaxSeconds            = 1800
	MaxConcurrentServerCalls = 4
)

// FetchCall is the wire payload accepted by `POST /fetch` and WebSocket `dispatch`.
type FetchCall struct {
	Requests   []Request `json:"requests"`
	Options    Options   `json:"options"`
	MaxSeconds int       `json:"maxSeconds"`
}

// FetchReply is the wire payload returned by `POST /fetch` and uploaded to `POST /agent/reply`.
type FetchReply struct {
	PackSeq    uint64      `json:"packSeq"`
	Results    []Result    `json:"results"`
	Summary    Summary     `json:"summary"`
	DurationMs int64       `json:"durationMs"`
	Trace      []TraceStep `json:"trace,omitempty"`
}

// CollectBatchTrace aggregates all per-result TraceStep entries across results in order (deduplicating adapter_pack steps; nil when empty).
func CollectBatchTrace(results []Result) []TraceStep {
	var out []TraceStep
	var sawPackSeq map[uint64]bool
	for _, r := range results {
		for _, st := range r.Trace {
			if st.Step == "adapter_pack" {
				if sawPackSeq == nil {
					sawPackSeq = make(map[uint64]bool, 1)
				}
				if sawPackSeq[st.PackSeq] {
					continue
				}
				sawPackSeq[st.PackSeq] = true
			}
			out = append(out, st)
		}
	}
	return out
}

var disallowedPublicHostSuffixes = []string{
	".localhost",
	".localhost.localdomain",
	".local",
	".home.arpa",
	".arpa",
	".internal",
	".intranet",
	".corp",
	".lan",
	".nip.io",
	".sslip.io",
	".xip.io",
	".localtest.me",
	".lvh.me",
	".vcap.me",
	".traefik.me",
	".1u.ms",
	".rebind.network",
}

var disallowedPublicExactHosts = map[string]bool{
	"localhost":                  true,
	"localhost.localdomain":      true,
	"local":                      true,
	"home.arpa":                  true,
	"arpa":                       true,
	"nip.io":                     true,
	"sslip.io":                   true,
	"xip.io":                     true,
	"localtest.me":               true,
	"lvh.me":                     true,
	"vcap.me":                    true,
	"traefik.me":                 true,
	"1u.ms":                      true,
	"rebind.network":             true,
	"metadata.goog":              true,
	"metadata.google.internal":   true,
	"instance-data.ec2.internal": true,
}

func isDisallowedPublicHost(host string) bool {
	if disallowedPublicExactHosts[host] {
		return true
	}
	for _, suf := range disallowedPublicHostSuffixes {
		if strings.HasSuffix(host, suf) {
			return true
		}
	}
	return false
}

// PublicHTTPS enforces the baseline SSRF URL invariant: https on port 443 with a multi-label DNS hostname (never an
// IP literal, localhost, mDNS .local, RFC 8375 .home.arpa, .internal, or credentialed user:pass@ URL).
// Paired with politeness.RejectNonPublicPeer at dial time.
func PublicHTTPS(u *url.URL) error {
	if u.Scheme != "https" {
		return fmt.Errorf("only https URLs: %s", politeness.SanitizeURL(u.String()))
	}
	if u.User != nil {
		return errors.New("URL with user info")
	}
	if p := u.Port(); p != "" && p != "443" {
		return fmt.Errorf("port %s not allowed", p)
	}
	host := politeness.CanonicalHost(u.Hostname())
	if host == "" ||
		net.ParseIP(host) != nil ||
		isNetipLiteralOrShorthandIP(host) ||
		isDisallowedPublicHost(host) ||
		!strings.Contains(host, ".") {
		return fmt.Errorf("host %q not allowed", host)
	}
	return nil
}

func isNetipLiteralOrShorthandIP(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	if strings.ContainsAny(host, ":%[] \t\r\n/\\") {
		return true
	}
	lastDot := strings.LastIndexByte(host, '.')
	if lastDot < 0 || lastDot == len(host)-1 {
		return true
	}
	tld := host[lastDot+1:]
	if tld[0] < 'a' || tld[0] > 'z' {
		return true
	}
	return false
}

// WithAllowedHosts restricts base to exact or subdomain matches of hosts when hosts contains non-empty entries.
func WithAllowedHosts(base func(*url.URL) error, hosts []string) func(*url.URL) error {
	clean := make([]string, 0, len(hosts))
	for _, raw := range hosts {
		h := normalizeHostRule(raw)
		if h != "" {
			clean = append(clean, h)
		}
	}
	if len(clean) == 0 {
		return base
	}
	return func(u *url.URL) error {
		if err := base(u); err != nil {
			return err
		}
		host := politeness.CanonicalHost(u.Hostname())
		for _, allowed := range clean {
			if host == allowed || strings.HasSuffix(host, "."+allowed) {
				return nil
			}
		}
		return fmt.Errorf("host %q is not in allowed_hosts", host)
	}
}

// WithBlockedHost wraps base so an outbound agent can never be instructed to recursively fetch its own coordination hub.
func WithBlockedHost(base func(*url.URL) error, blockedHost string) func(*url.URL) error {
	blocked := normalizeHostRule(blockedHost)
	if blocked == "" {
		return base
	}
	return func(u *url.URL) error {
		if err := base(u); err != nil {
			return err
		}
		if politeness.CanonicalHost(u.Hostname()) == blocked {
			return fmt.Errorf("refusing recursive fetch of coordination hub %q", blocked)
		}
		return nil
	}
}

func normalizeHostRule(raw string) string {
	h := strings.ToLower(strings.TrimSpace(raw))
	// Ignore empty placeholders like `[]` or `*` entered into Home Assistant UI list fields.
	if h == "" || h == "[]" || h == "*" || h == "none" {
		return ""
	}
	if strings.Contains(h, "://") {
		if u, err := url.Parse(h); err == nil {
			h = strings.ToLower(u.Hostname())
		}
	}
	h = strings.TrimPrefix(h, "*.")
	h = strings.TrimPrefix(h, ".")
	h = strings.TrimSuffix(h, ".")
	return canonicalBypassHost(h)
}

// ValidateCall checks batch bounds, `Accept` kinds, URL rules, and default `robots.txt` enforcement before network IO.
func ValidateCall(call FetchCall, allow func(*url.URL) error) (code, msg string, ok bool) {
	return ValidateCallWithBypassHosts(nil, call, allow, nil)
}

// ValidateCallWithCrawler validates `call`, rejecting `respectRobots: false` unless every target host is explicitly
// allowlisted on `c` via `SetRobotsBypassHosts` (off by default).
func ValidateCallWithCrawler(c *Crawler, call FetchCall, allow func(*url.URL) error) (code, msg string, ok bool) {
	return ValidateCallWithBypassHosts(c, call, allow, nil)
}

// ValidateCallWithBypassHosts validates `call` against `c` and any additional Hub-authorized `extraBypassHosts`.
func ValidateCallWithBypassHosts(c *Crawler, call FetchCall, allow func(*url.URL) error, extraBypassHosts []string) (code, msg string, ok bool) {
	if len(call.Requests) == 0 || len(call.Requests) > MaxRequestsPerCall {
		return "bad_requests", fmt.Sprintf("send 1 to %d requests", MaxRequestsPerCall), false
	}
	robotsDisabled := !call.Options.RobotsEnabled()
	for i, req := range call.Requests {
		if _, err := classify.AcceptFor(req.Kind, req.Accept); err != nil {
			return "bad_kind", fmt.Sprintf("request %d: %v", i, err), false
		}
		isResumedInteract := req.Interact != nil && strings.TrimSpace(req.Interact.SessionID) != "" && strings.TrimSpace(req.URL) == ""
		if isResumedInteract {
			if robotsDisabled {
				return "robots_required", fmt.Sprintf("request %d: disabling robots.txt is not permitted on interact sessions", i), false
			}
		} else {
			u, err := url.Parse(req.URL)
			if err == nil {
				err = allow(u)
			}
			if err != nil {
				return "bad_url", fmt.Sprintf("request %d: %v", i, err), false
			}
			if robotsDisabled {
				canonHost := politeness.CanonicalHost(u.Hostname())
				if canonHost != "" && extract.ResolveAdapterPolicyForURL("https://"+canonHost+"/").StrictRobots {
					return "robots_required", fmt.Sprintf("request %d: disabling robots.txt is not permitted for strict-robots host %q", i, canonHost), false
				}
				if !c.AllowsRobotsBypassWithHosts(u.Hostname(), extraBypassHosts) {
					return "robots_required", fmt.Sprintf("request %d: disabling robots.txt is not permitted for host %q", i, canonHost), false
				}
			}
		}
		if req.Interact != nil {
			for aIdx, act := range req.Interact.Actions {
				if strings.EqualFold(strings.TrimSpace(act.Type), "navigate") {
					nu, nErr := url.Parse(strings.TrimSpace(act.URL))
					if nErr == nil {
						nErr = allow(nu)
					}
					if nErr != nil {
						return "bad_url", fmt.Sprintf("request %d action %d: %v", i, aIdx, nErr), false
					}
				}
			}
		}
	}
	return "", "", true
}

// ExecuteCall enforces `MaxSeconds`, runs `c.RunLogged`, and logs batch summary metrics.
func ExecuteCall(ctx context.Context, c *Crawler, call FetchCall, log *slog.Logger) FetchReply {
	return ExecuteCallWithTrace(ctx, c, call, nil, log, nil)
}

// ExecuteCallWithSink enforces `MaxSeconds`, runs `c.RunWithSink`, and logs batch summary metrics.
func ExecuteCallWithSink(ctx context.Context, c *Crawler, call FetchCall, log *slog.Logger, sink ResultSink) FetchReply {
	return ExecuteCallWithTrace(ctx, c, call, nil, log, sink)
}

// ExecuteCallWithTrace enforces `MaxSeconds`, executes `call`, logs batch summary metrics, and emits stitched W3C OTLP
// spans when `c` has an OpenTelemetry exporter configured.
func ExecuteCallWithTrace(ctx context.Context, c *Crawler, call FetchCall, traceHdr http.Header, log *slog.Logger, sink ResultSink) FetchReply {
	secs := call.MaxSeconds
	if secs <= 0 {
		secs = DefaultMaxSeconds
	}
	if secs > MaxMaxSeconds {
		secs = MaxMaxSeconds
	}
	if len(call.Requests) > 1 && call.Options.GapMs <= 0 {
		effPause := call.Options.PauseMs
		if effPause <= 0 {
			effPause = DefaultPauseMs
		}
		if effPause < 250 {
			call.Options.GapMs = effPause
		} else {
			call.Options.GapMs = 250
		}
	}
	cctx, cancel := context.WithTimeout(ctx, time.Duration(secs)*time.Second)
	defer cancel()

	var tc otel.TraceContext
	hasTrace := false
	if c != nil && c.otelExp != nil {
		tc = otel.ExtractOrNew(traceHdr)
		hasTrace = tc.Sampled
		if hasTrace {
			cctx = otel.WithTraceContext(cctx, tc)
		}
	}

	started := time.Now()
	results := c.RunWithSink(cctx, call.Requests, call.Options, log, sink)
	ended := time.Now()
	activePackSeq := extract.ActiveAdapterPackSeq()
	if activePackSeq > 0 {
		for i := range results {
			results[i].Trace = AppendAdapterPackTraceStep(results[i].Trace, activePackSeq)
		}
	}
	batchTrace := CollectBatchTrace(results)
	if len(batchTrace) == 0 && activePackSeq > 0 {
		batchTrace = []TraceStep{{Step: "adapter_pack", PackSeq: activePackSeq}}
	}
	reply := FetchReply{
		PackSeq:    activePackSeq,
		Results:    results,
		Summary:    Summarize(results),
		DurationMs: ended.Sub(started).Milliseconds(),
		Trace:      batchTrace,
	}
	log.Info("call",
		slog.Int("requests", len(call.Requests)), slog.Int64("duration_ms", reply.DurationMs),
		slog.Uint64("pack_seq", activePackSeq),
		slog.Any("by_outcome", reply.Summary.ByOutcome), slog.Any("by_status", reply.Summary.ByStatus))

	if hasTrace && c != nil && c.otelExp != nil {
		batchAttrs := map[string]any{
			"crawler.requests":    len(call.Requests),
			"crawler.duration_ms": reply.DurationMs,
			"edgefetch.pack_seq":  int64(activePackSeq),
		}
		if batchBypassHost := BatchRobotsBypassHostFromResults(results); batchBypassHost != "" {
			batchAttrs["edgefetch.robots.bypassed"] = true
			batchAttrs["edgefetch.robots.bypass_host"] = batchBypassHost
		}
		c.otelExp.Record(otel.Span{
			TraceID:      tc.TraceID,
			SpanID:       tc.SpanID,
			ParentSpanID: tc.ParentSpanID,
			Name:         "edgefetch.go.batch",
			Kind:         2,
			Start:        started,
			End:          ended,
			StatusOK:     reply.Summary.ByOutcome[string(classify.OutcomeError)] == 0,
			Attributes:   batchAttrs,
		})
		for _, r := range results {
			spanID := r.traceSpanID
			if spanID == "" {
				spanID = otel.RandomHex(8)
			}
			fStart, fEnd := r.traceStart, r.traceEnd
			if fStart.IsZero() || fEnd.IsZero() {
				dur := time.Duration(r.DurationMs) * time.Millisecond
				if dur <= 0 {
					dur = time.Millisecond
				}
				fStart = ended.Add(-dur)
				fEnd = ended
			}
			attrs := map[string]any{
				"url.full":                  otel.SanitizeURL(r.URL),
				"http.response.status_code": r.Status,
				"crawler.outcome":           string(r.Outcome),
				"crawler.rendered":          r.Rendered,
				"edgefetch.pack_seq":        int64(activePackSeq),
				"net.dns_ms":                r.Timing.DNSMs,
				"net.connect_ms":            r.Timing.ConnectMs,
				"net.tls_ms":                r.Timing.TLSMs,
				"net.ttfb_ms":               r.Timing.TTFBMs,
				"net.conn_reused":           r.Timing.Reused,
				"network.protocol.name":     r.Timing.Proto,
			}
			if r.botAuthSigned {
				attrs["bot_auth.signed"] = true
			}
			if prob := otel.SanitizeSpanProblem(r.Problem); prob != "" {
				attrs[otel.SpanProblemAttr] = prob
			}
			if r.WAF != nil && r.WAF.Vendor != "" {
				attrs["edgefetch.waf.vendor"] = r.WAF.Vendor
			}
			if bypassHost := RobotsBypassHostFromTrace(r.Trace); bypassHost != "" {
				attrs["edgefetch.robots.bypassed"] = true
				attrs["edgefetch.robots.bypass_host"] = bypassHost
			}
			c.otelExp.Record(otel.Span{
				TraceID:      tc.TraceID,
				SpanID:       spanID,
				ParentSpanID: tc.SpanID,
				Name:         "edgefetch.go.fetch." + string(r.Kind),
				Kind:         3,
				Start:        fStart,
				End:          fEnd,
				StatusOK:     r.Outcome == classify.OutcomeOK || r.Outcome == classify.OutcomeNotFound || r.Outcome == classify.OutcomeGone || r.Outcome == classify.OutcomeSkip,
				ErrorMessage: otel.RedactEmbeddedURLs(r.Problem),
				Attributes:   attrs,
			})
		}
	}
	return reply
}

// NewHandler constructs an unauthenticated HTTP router (/healthz, /fetch) for loopback or isolated container bridges.
func NewHandler(c *Crawler, allow func(*url.URL) error) http.Handler {
	return NewAuthenticatedHandler(c, allow, "")
}

// NewAuthenticatedHandler constructs the HTTP router (/healthz, /fetch) for server mode.
// When bearerToken is non-empty, POST /fetch requires a constant-time verified Authorization: Bearer <token> header.
func NewAuthenticatedHandler(c *Crawler, allow func(*url.URL) error, bearerToken string) http.Handler {
	mux := http.NewServeMux()
	wantAuth := strings.TrimSpace(bearerToken) != ""
	wantDigest := sha256.Sum256([]byte(strings.TrimSpace(bearerToken)))
	callSem := make(chan struct{}, MaxConcurrentServerCalls)

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeHTTPError(w, http.StatusMethodNotAllowed, "method", "GET only")
			return
		}
		packSt := extract.ActiveAdapterPackStatus(time.Now().UTC())
		body := map[string]any{"ok": true, "packSeq": packSt.PackSeq}
		if packSt.PackExpired {
			body["packExpired"] = true
		}
		writeJSON(w, http.StatusOK, body)
	})

	mux.HandleFunc("/fetch", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeHTTPError(w, http.StatusMethodNotAllowed, "method", "POST only")
			return
		}
		if wantAuth {
			got, ok := parseBearerHeader(r.Header.Get("Authorization"))
			gotDigest := sha256.Sum256([]byte(got))
			if !ok || subtle.ConstantTimeCompare(gotDigest[:], wantDigest[:]) != 1 {
				w.Header().Set("WWW-Authenticate", "Bearer")
				writeHTTPError(w, http.StatusUnauthorized, "unauthorized", "valid Bearer token required")
				return
			}
		}
		select {
		case callSem <- struct{}{}:
			defer func() { <-callSem }()
		default:
			w.Header().Set("Retry-After", "2")
			writeHTTPError(w, http.StatusServiceUnavailable, "server_busy", fmt.Sprintf("at most %d concurrent /fetch calls allowed", MaxConcurrentServerCalls))
			return
		}
		var call FetchCall
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxCallBodyBytes))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&call); err != nil {
			writeHTTPError(w, http.StatusBadRequest, "bad_json", err.Error())
			return
		}
		if code, msg, ok := ValidateCallWithCrawler(c, call, allow); !ok {
			writeHTTPError(w, http.StatusBadRequest, code, msg)
			return
		}
		reply := ExecuteCallWithTrace(r.Context(), c, call, r.Header, CallLogger(c.Logger(), r.Header), nil)
		writeJSON(w, http.StatusOK, reply)
	})
	return mux
}

func parseBearerHeader(val string) (string, bool) {
	if len(val) < 8 || !strings.EqualFold(val[:7], "Bearer ") {
		return "", false
	}
	tok := strings.TrimSpace(val[7:])
	if tok == "" {
		return "", false
	}
	return tok, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("content-type", "application/json")
	w.Header().Set("cache-control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeHTTPError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"error": code, "message": msg})
}

var traceHeaderFields = []struct{ header, field string }{
	{"x-trace-id", "trace_id"},
	{"x-span-id", "parent_span_id"},
	{"x-request-id", "ray_id"},
}

var validTraceToken = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// CallLogger attaches sanitized distributed trace identifiers (including W3C `traceparent`) onto `base`.
func CallLogger(base *slog.Logger, h http.Header) *slog.Logger {
	var attrs []any
	hasTraceID := false
	for _, t := range traceHeaderFields {
		if v := h.Get(t.header); validTraceToken.MatchString(v) {
			if t.field == "trace_id" {
				hasTraceID = true
			}
			attrs = append(attrs, slog.String(t.field, v))
		}
	}
	if !hasTraceID && h != nil {
		if tc, ok := otel.ParseTraceparent(h.Get("traceparent")); ok {
			attrs = append(attrs, slog.String("trace_id", tc.TraceID), slog.String("parent_span_id", tc.ParentSpanID))
		}
	}
	return base.With(attrs...)
}
