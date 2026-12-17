package crawl

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/captcha"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/identity"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/tlsfp"
)

// DefaultUserAgent is sent when no custom User-Agent is configured. Always identify crawlers honestly
// (includes contact mailto for SEC EDGAR Fair Access & OpenAlex/Crossref/NCBI Polite Pools).
const DefaultUserAgent = "EdgeFetch (bot@edgefetch.dev)"

// InteractSpec configures stateful or single-turn headless Chromium interaction (`firecrawl_interact` parity).
type InteractSpec struct {
	SessionID          string                   `json:"sessionId,omitempty"`
	KeepSession        bool                     `json:"keepSession,omitempty"`
	CloseSession       bool                     `json:"closeSession,omitempty"`
	IncludeScreenshots bool                     `json:"includeScreenshots,omitempty"`
	Actions            []browser.InteractAction `json:"actions,omitempty"`
}

// Request describes a single URL to fetch within a batch.
type Request struct {
	// metadataProbe marks a small discovery GET (`/llms.txt`, `/.well-known/llms.txt`) made on the crawler's own
	// behalf. Like the `/robots.txt` check, it skips the between-requests pause; it still honours Retry-After, 429 and
	// throttle penalties, the circuit breaker, robots.txt and a declared `Crawl-delay` (internal; never from callers).
	metadataProbe bool
	// auxiliary marks an optional secondary GET made while enriching another result (`/llms.txt` probes, companion
	// `.md` files). An HTTP 429 there is recorded for the host but never retried inline: waiting up to 30 s twice
	// for an optional file stalled whole page scrapes (internal; never from callers).
	auxiliary bool

	ID              string        `json:"id"`
	URL             string        `json:"url"`
	Method          string        `json:"method,omitempty"`      // "GET" (default) or "POST" (e.g. Workday CXS JSON search)
	RequestBody     string        `json:"requestBody,omitempty"` // Optional UTF-8 POST body when Method == "POST"
	ContentType     string        `json:"contentType,omitempty"` // Optional Content-Type header when Method == "POST"
	Kind            classify.Kind `json:"kind"`
	KindAuto        bool          `json:"kindAuto,omitempty"`
	Accept          string        `json:"accept,omitempty"`
	IfNoneMatch     string        `json:"ifNoneMatch,omitempty"`
	IfModifiedSince string        `json:"ifModifiedSince,omitempty"`
	Formats         []string      `json:"formats,omitempty"`
	OnlyMainContent *bool         `json:"onlyMainContent,omitempty"`
	// IncludeImages keeps inline images in the Markdown (default true, like the hub). The `images` format is
	// separate: it lists the page's images.
	IncludeImages      *bool  `json:"includeImages,omitempty"`
	DiscoverLlms       *bool  `json:"discoverLlms,omitempty"`
	PreferLlmsMarkdown *bool  `json:"preferLlmsMarkdown,omitempty"`
	RedactPII          bool   `json:"redactPii,omitempty"`
	Query              string `json:"query,omitempty"`
	JSONFilter         string `json:"jsonFilter,omitempty"` // record filter for over-budget JSON arrays extracted on the node
	// IncludeTags / ExcludeTags scope over-budget HTML extracted on the node (same semantics as the Hub's edge path).
	IncludeTags        []string          `json:"includeTags,omitempty"`
	ExcludeTags        []string          `json:"excludeTags,omitempty"`
	Headers            map[string]string `json:"headers,omitempty"`
	RenderMode         string            `json:"renderMode,omitempty"` // "off" (default), "auto", "always"
	Mobile             bool              `json:"mobile,omitempty"`
	ViewportWidth      int               `json:"viewportWidth,omitempty"`
	ViewportHeight     int               `json:"viewportHeight,omitempty"`
	ScreenshotFullPage bool              `json:"screenshotFullPage,omitempty"`
	ScreenshotQuality  int               `json:"screenshotQuality,omitempty"`
	AcceptLanguage     string            `json:"acceptLanguage,omitempty"`
	WaitForMs          int               `json:"waitForMs,omitempty"`
	WaitSelector       string            `json:"waitSelector,omitempty"`
	MaxPages           int               `json:"maxPages,omitempty"`
	MaxBytes           int               `json:"maxBytes,omitempty"`
	BlockTrackers      *bool             `json:"blockTrackers,omitempty"`
	UserAgentProfile   string            `json:"userAgentProfile,omitempty"`
	MinIntervalMs      int               `json:"minIntervalMs,omitempty"`
	Interact           *InteractSpec     `json:"interact,omitempty"`
	// SiteDoc lets the node finish an adapter feed that is over MaxBytes (see SiteDocSpec).
	SiteDoc *SiteDocSpec `json:"siteDoc,omitempty"`
	// StoreLarge keeps a text body over MaxBytes as an artifact set when the hub allows it (see SetStore). Without
	// SiteDoc the result is then ok and truncated, with the start of the text as Body, instead of too_large.
	StoreLarge bool `json:"storeLarge,omitempty"`
}

// Timing records where a single HTTP attempt spent wall-clock milliseconds via Go's `net/http/httptrace` hooks.
// When `Reused == true` (warm HTTP/2 or keep-alive socket), `DNSMs`, `ConnectMs`, and `TLSMs` are `0`.
type Timing struct {
	DNSMs            int64 `json:"dnsMs"`
	ConnectMs        int64 `json:"connectMs"`
	TLSMs            int64 `json:"tlsMs"`
	TTFBMs           int64 `json:"ttfbMs"`
	RobotsMs         int64 `json:"robotsMs,omitempty"`
	ArtifactUploadMs int64 `json:"artifactUploadMs,omitempty"`
	// ArtifactHub is the hub's own per-step breakdown of the artifact upload (from its Server-Timing header).
	ArtifactHub *ArtifactHubTiming `json:"artifactHub,omitempty"`
	Reused      bool               `json:"reused"`
	RemoteAddr  string             `json:"remoteAddr,omitempty"`
	Proto       string             `json:"proto,omitempty"`
}

// ArtifactHubTiming is where the hub spent an artifact upload, in milliseconds: authz (job authorization RPC),
// read (request body), verify (compressed + uncompressed SHA-256), confirm (job confirmation RPC), meta (time
// still waiting on the overlapped META dedupe lookup), cache / r2head / r2 (the storage step that finished the
// upload) and total (handler wall clock). NetworkMs is the node-measured upload time minus total: transit to and
// from the hub plus Worker routing.
type ArtifactHubTiming struct {
	AuthzMs   int64  `json:"authzMs"`
	ReadMs    int64  `json:"readMs"`
	VerifyMs  int64  `json:"verifyMs"`
	ConfirmMs int64  `json:"confirmMs"`
	MetaMs    int64  `json:"metaMs"`
	StorageMs int64  `json:"storageMs"`
	Storage   string `json:"storage,omitempty"`
	TotalMs   int64  `json:"totalMs"`
	NetworkMs int64  `json:"networkMs"`
}

// ParseArtifactServerTiming reads the hub's `Server-Timing` header from an artifact upload response. It returns nil
// when the header is absent (an older hub) or carries no total.
func ParseArtifactServerTiming(header string) *ArtifactHubTiming {
	if strings.TrimSpace(header) == "" {
		return nil
	}
	out := &ArtifactHubTiming{}
	sawTotal := false
	for _, metric := range strings.Split(header, ",") {
		parts := strings.Split(strings.TrimSpace(metric), ";")
		name := strings.TrimSpace(parts[0])
		var dur int64 = -1
		for _, p := range parts[1:] {
			p = strings.TrimSpace(p)
			if v, ok := strings.CutPrefix(p, "dur="); ok {
				if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 && f < 1e9 {
					dur = int64(f)
				}
			}
		}
		if dur < 0 {
			continue
		}
		switch name {
		case "authz":
			out.AuthzMs = dur
		case "read":
			out.ReadMs = dur
		case "verify":
			out.VerifyMs = dur
		case "confirm":
			out.ConfirmMs = dur
		case "meta":
			out.MetaMs = dur
		case "cache", "r2head", "r2":
			out.StorageMs, out.Storage = dur, name
		case "total":
			out.TotalMs, sawTotal = dur, true
		}
	}
	if !sawTotal {
		return nil
	}
	return out
}

// ArtifactRef references a gzipped response body uploaded directly to R2 (`PUT /agent/artifacts/<blobSha256>`) so
// large page bodies never pass through the `AgentHubDO` Durable Object or accumulate in batch RAM.
type ArtifactRef struct {
	BlobSHA256    string `json:"blobSha256"`
	ContentSHA256 string `json:"contentSha256"`
	ContentBytes  int    `json:"contentBytes"`
	StoredBytes   int    `json:"storedBytes"`
	Encoding      string `json:"encoding"`
	Retention     string `json:"retention"`
}

// TraceStep records an explicit per-request execution, policy, or active adapter pack step in Result.Trace
// (for example, step: "robots_bypass" when an owner-allowlisted host skipped /robots.txt under respectRobots: false,
// or step: "adapter_pack" with packSeq > 0 when a signed remote adapter pack is active).
type TraceStep struct {
	Step    string `json:"step"`
	Outcome string `json:"outcome,omitempty"`
	Host    string `json:"host,omitempty"`
	Source  string `json:"source,omitempty"`
	Hop     int    `json:"hop"`
	PackSeq uint64 `json:"packSeq,omitempty"`
}

// AppendAdapterPackTraceStep appends an `adapter_pack` provenance step when `packSeq > 0` (idempotent).
func AppendAdapterPackTraceStep(steps []TraceStep, packSeq uint64) []TraceStep {
	if packSeq == 0 {
		return steps
	}
	for _, st := range steps {
		if st.Step == "adapter_pack" && st.PackSeq == packSeq {
			return steps
		}
	}
	return append(steps, TraceStep{Step: "adapter_pack", PackSeq: packSeq})
}

// RobotsBypassHostFromTrace returns unique canonical hostnames recorded in steps with step == "robots_bypass"
// (comma-joined in hop order), or "" when no robots.txt bypass occurred.
func RobotsBypassHostFromTrace(steps []TraceStep) string {
	if len(steps) == 0 {
		return ""
	}
	var hosts []string
	seen := make(map[string]bool, len(steps))
	for _, st := range steps {
		if st.Step == "robots_bypass" && st.Host != "" && !seen[st.Host] {
			seen[st.Host] = true
			hosts = append(hosts, st.Host)
		}
	}
	return strings.Join(hosts, ",")
}

// BatchRobotsBypassHostFromResults returns unique canonical hostnames recorded across all Result.Trace slices in results.
func BatchRobotsBypassHostFromResults(results []Result) string {
	if len(results) == 0 {
		return ""
	}
	var hosts []string
	seen := make(map[string]bool, len(results))
	for _, r := range results {
		for _, st := range r.Trace {
			if st.Step == "robots_bypass" && st.Host != "" && !seen[st.Host] {
				seen[st.Host] = true
				hosts = append(hosts, st.Host)
			}
		}
	}
	return strings.Join(hosts, ",")
}

// Result reports the outcome, headers of interest, phase timings, and optional body or R2 artifact of one `Request`.
type Result struct {
	ID                 string             `json:"id"`
	URL                string             `json:"url"`
	Kind               classify.Kind      `json:"kind"`
	Outcome            classify.Outcome   `json:"outcome"`
	BlockedReason      string             `json:"blockedReason,omitempty"`
	Problem            string             `json:"problem,omitempty"`
	Status             int                `json:"status"`
	ContentType        string             `json:"contentType,omitempty"`
	ContentSource      string             `json:"contentSource,omitempty"`
	ResponseHeaders    map[string]string  `json:"headers,omitempty"`
	PaymentHeaders     map[string]string  `json:"paymentHeaders,omitempty"`
	CfMitigated        string             `json:"cfMitigated,omitempty"`
	WAF                *classify.WAFMatch `json:"waf,omitempty"`
	ETag               string             `json:"etag,omitempty"`
	LastModified       string             `json:"lastModified,omitempty"`
	RetryAfter         string             `json:"retryAfter,omitempty"`
	RetryAfterMs       int64              `json:"retryAfterMs,omitempty"`
	Bytes              int                `json:"bytes"`
	Truncated          bool               `json:"truncated,omitempty"`
	BodyOmitted        bool               `json:"bodyOmitted,omitempty"`
	ExtractedOnNode    bool               `json:"extractedOnNode,omitempty"`
	MarkdownOverBudget bool               `json:"markdownOverBudget,omitempty"`
	// ContentScopingApplied confirms the node applied the request's IncludeTags/ExcludeTags to node-extracted
	// markdown. The Hub only accepts node markdown for a tag-scoped request when this is true, so an older node that
	// ignores the fields can never leak excluded content.
	ContentScopingApplied bool             `json:"contentScopingApplied,omitempty"`
	ExtractorID           string           `json:"extractorId,omitempty"`
	Records               []map[string]any `json:"records,omitempty"`
	Attempts              int              `json:"attempts"`
	DurationMs            int64            `json:"durationMs"`
	Timing                Timing           `json:"timing"`
	Body                  string           `json:"body,omitempty"`
	BodyEncoding          string           `json:"bodyEncoding,omitempty"`
	Artifact              *ArtifactRef     `json:"artifact,omitempty"`
	// SiteDoc is the document a site adapter produced on the node from a feed over the request's byte cap, and
	// SiteDocAdapter the adapter that produced it. The raw feed is not returned (BodyOmitted).
	SiteDoc           json.RawMessage                `json:"siteDoc,omitempty"`
	SiteDocAdapter    string                         `json:"siteDocAdapter,omitempty"`
	ArtifactSet       *artifactset.Summary           `json:"artifactSet,omitempty"`
	ArtifactError     string                         `json:"artifactError,omitempty"`
	FinalURL          string                         `json:"finalUrl,omitempty"`
	Title             string                         `json:"title,omitempty"`
	Description       string                         `json:"description,omitempty"`
	Favicon           string                         `json:"favicon,omitempty"`
	Language          string                         `json:"language,omitempty"`
	CanonicalURL      string                         `json:"canonicalUrl,omitempty"`
	Markdown          string                         `json:"markdown,omitempty"`
	Text              string                         `json:"text,omitempty"`
	Links             []string                       `json:"links,omitempty"`
	Images            []extract.ImageInfo            `json:"images,omitempty"`
	Branding          *extract.BrandingProfile       `json:"branding,omitempty"`
	Llms              *extract.LlmsDiscovery         `json:"llms,omitempty"`
	Rendered          bool                           `json:"rendered,omitempty"`
	BlockedTrackers   *int                           `json:"blockedTrackers,omitempty"`
	SessionID         string                         `json:"sessionId,omitempty"`
	ScreenshotBase64  string                         `json:"screenshotBase64,omitempty"`
	ActionScreenshots []string                       `json:"actionScreenshots,omitempty"`
	ActionScrapes     []browser.ActionScrapeSnapshot `json:"actionScrapes,omitempty"`
	JavascriptReturns []browser.ActionJSReturn       `json:"javascriptReturns,omitempty"`
	ActionResults     []browser.ActionResult         `json:"actionResults,omitempty"`
	CapturedJSON      []browser.CapturedJSONResponse `json:"capturedJson,omitempty"`
	PDFBase64         string                         `json:"pdfBase64,omitempty"`
	PDFEngine         string                         `json:"pdfEngine,omitempty"`
	SHA256            string                         `json:"sha256,omitempty"`
	BodyBase64        string                         `json:"bodyBase64,omitempty"`
	// BodyBase64Omitted is set when BodyBase64 was dropped because it did not fit the batch MaxTotalBytes budget.
	BodyBase64Omitted bool        `json:"bodyBase64Omitted,omitempty"`
	Trace             []TraceStep `json:"trace,omitempty"`

	traceSpanID   string
	traceStart    time.Time
	traceEnd      time.Time
	botAuthSigned bool
}

// DecodeBody returns the exact raw response bytes for `r.Body`, decoding `"base64"` payloads losslessly when the origin
// response contained non-UTF-8 bytes.
func (r Result) DecodeBody() ([]byte, error) {
	if r.Body == "" {
		return nil, nil
	}
	if r.BodyEncoding == "base64" {
		return base64.StdEncoding.DecodeString(r.Body)
	}
	return []byte(r.Body), nil
}

// Bool returns a pointer to v for configuring optional tri-state boolean fields on Options.
func Bool(v bool) *bool { return &v }

// Options bounds a crawl batch. Zero values take safe defaults in Normalize() (including RespectRobots = true).
type Options struct {
	PauseMs            int   `json:"pauseMs"`
	PauseJitterMs      int   `json:"pauseJitterMs,omitempty"`
	GapMs              int   `json:"gapMs"`
	Concurrency        int   `json:"concurrency"`
	TimeoutMs          int   `json:"timeoutMs"`
	MaxBytes           int   `json:"maxBytes"`
	MaxTotalBytes      int   `json:"maxTotalBytes,omitempty"`
	MaxInlineBodyBytes int   `json:"maxInlineBodyBytes,omitempty"`
	Retries            int   `json:"retries"`
	IncludeBody        bool  `json:"includeBody"`
	DiscoverLlms       *bool `json:"discoverLlms,omitempty"`
	RespectRobots      *bool `json:"respectRobots,omitempty"`
	// Robots is accepted as a wire alias for RespectRobots. When both are omitted, Normalize() defaults to true.
	Robots *bool `json:"robots,omitempty"`
}

const (
	DefaultPauseMs       = 2000
	MaxPauseJitterMs     = 30_000
	DefaultTimeoutMs     = 30_000
	MaxTimeoutMs         = 120_000
	DefaultMaxBytes      = 8 << 20
	MaxMaxBytes          = 16 << 20
	MaxStreamingPDFBytes = 64 << 20 // 64 MiB default disk-streamed PDF ceiling (override via EDGEFETCH_MAX_PDF_BYTES)
	DefaultMaxTotalBytes = 16 << 20 // 16 MiB batch body ceiling stays safely below Hub's 20 MiB reply cap & 128 MiB GOMEMLIMIT
	MaxMaxTotalBytes     = 18 << 20
	MaxConcurrency       = 4
	MaxRetries           = 3
	MaxRedirects         = 5
)

// RobotsEnabled reports whether /robots.txt enforcement is active (defaulting to true when unset).
func (o Options) RobotsEnabled() bool {
	if o.RespectRobots != nil {
		return *o.RespectRobots
	}
	if o.Robots != nil {
		return *o.Robots
	}
	return true
}

// Normalize clamps out-of-range or zero fields on a value copy of Options.
func (o Options) Normalize() Options {
	enabled := o.RobotsEnabled()
	o.RespectRobots = Bool(enabled)
	o.Robots = nil
	if o.PauseMs <= 0 {
		o.PauseMs = DefaultPauseMs
	}
	if o.PauseJitterMs < 0 {
		o.PauseJitterMs = 0
	}
	if o.PauseJitterMs > MaxPauseJitterMs {
		o.PauseJitterMs = MaxPauseJitterMs
	}
	if o.GapMs < 0 {
		o.GapMs = 0
	}
	if o.Concurrency <= 0 {
		o.Concurrency = 1
	}
	if o.Concurrency > MaxConcurrency {
		o.Concurrency = MaxConcurrency
	}
	if o.TimeoutMs <= 0 {
		o.TimeoutMs = DefaultTimeoutMs
	}
	if o.TimeoutMs > MaxTimeoutMs {
		o.TimeoutMs = MaxTimeoutMs
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultMaxBytes
	}
	if o.MaxBytes > MaxMaxBytes {
		o.MaxBytes = MaxMaxBytes
	}
	if o.MaxTotalBytes <= 0 {
		o.MaxTotalBytes = DefaultMaxTotalBytes
	}
	if o.MaxTotalBytes > MaxMaxTotalBytes {
		o.MaxTotalBytes = MaxMaxTotalBytes
	}
	if o.MaxInlineBodyBytes < 0 {
		o.MaxInlineBodyBytes = 0
	}
	if o.MaxInlineBodyBytes > MaxMaxBytes {
		o.MaxInlineBodyBytes = MaxMaxBytes
	}
	if o.Retries < 0 {
		o.Retries = 0
	}
	if o.Retries > MaxRetries {
		o.Retries = MaxRetries
	}
	return o
}

// ValidateUserAgent ensures a configured `User-Agent` is non-empty printable ASCII with zero CR/LF header-injection bytes.
func ValidateUserAgent(ua string) error {
	ua = strings.TrimSpace(ua)
	if len(ua) == 0 || len(ua) > 256 {
		return fmt.Errorf("user_agent must be 1..256 characters (got %d)", len(ua))
	}
	for i := 0; i < len(ua); i++ {
		b := ua[i]
		if b < 0x20 || b > 0x7E {
			return fmt.Errorf("user_agent contains non-printable ASCII byte 0x%02x", b)
		}
	}
	return nil
}

var allowlistedUserAgentProfiles = extract.AllowlistedUserAgentProfiles

// ResolveEffectiveUserAgent resolves an allowlisted User-Agent profile override for a request/host,
// never accepting arbitrary unvetted caller User-Agent strings.
func ResolveEffectiveUserAgent(profile, host, fallback string) string {
	return extract.ResolveEffectiveUserAgent(profile, host, fallback)
}

func resolveEffectiveMinIntervalMs(reqMinIntervalMs int, host string) int {
	return extract.ResolveEffectiveMinIntervalMs(reqMinIntervalMs, host)
}

// Crawler executes polite, rate-limited HTTP GET batches.
// Never copy a `Crawler` value after creation (`sync.Mutex` fields must stay at a fixed address).
type Crawler struct {
	client    *http.Client
	allow     func(*url.URL) error
	userAgent string
	log       *slog.Logger

	// Injectable clock/sleep/jitter hooks make multi-second pacing tests run in < 1 ms without mocking frameworks.
	Sleep  func(ctx context.Context, d time.Duration) error
	Now    func() time.Time
	Jitter func(d time.Duration) time.Duration

	hostsMu           sync.Mutex
	hosts             *politeness.Registry
	llms              *llmsCache
	renderer          *browser.Renderer
	otelExp           *otel.Exporter
	botSigner         *botauth.Signer
	robotsBypassHosts []string
	globalMu          sync.Mutex
	globalNext        time.Time

	// Opt-in anti-bot evasion (off by default; see SetEvasion). When enabled, the renderer injects
	// stealth browser hardening and 403/429/challenge render results rotate identity and retry with
	// exponential backoff. Never weakens robots.txt/Content-Signal/SSRF/402 invariants.
	evasion            bool
	identities         *identity.Pool
	evasionMaxAttempts int
}

// NewCrawler constructs a `Crawler` whose HTTP redirects are handled hop-by-hop (re-checking URL rules, per-host locks,
// pacing, and `/robots.txt` on every redirect hop).
func NewCrawler(transport http.RoundTripper, allow func(*url.URL) error, userAgent string, log *slog.Logger) *Crawler {
	if strings.TrimSpace(userAgent) == "" {
		userAgent = DefaultUserAgent
	}
	if allow == nil {
		allow = PublicHTTPS
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	var rngMu sync.Mutex
	c := &Crawler{
		client:    client,
		allow:     allow,
		userAgent: userAgent,
		log:       log,
		Sleep:     SleepCtx,
		Now:       time.Now,
		hosts:     politeness.NewRegistry(),
		Jitter: func(d time.Duration) time.Duration {
			if d <= 0 {
				return 0
			}
			rngMu.Lock()
			defer rngMu.Unlock()
			return time.Duration(rng.Int63n(int64(d) + 1))
		},
	}
	r := browser.NewRenderer("", allow, userAgent, 2, log)
	r.CheckRobots = func(ctx context.Context, rawURL string) error {
		host := hostOf(rawURL)
		if !c.shouldCheckRobots(ctx, host, Options{}) {
			return nil
		}
		hs := c.hostStateFor(host)
		if err := hs.Acquire(ctx); err != nil {
			return err
		}
		defer hs.Release()
		allowed, _, _, reason := c.checkRobots(ctx, hs, rawURL)
		if !allowed {
			return errors.New(reason)
		}
		return nil
	}
	c.renderer = r
	return c
}

// SetRenderer replaces the browser renderer (used by unit tests with mock CDP WebSockets).
func (c *Crawler) SetRenderer(r *browser.Renderer) {
	c.renderer = r
	if r != nil && c.otelExp != nil {
		r.SetOtelExporter(c.otelExp)
	}
}

// SetTrackerList updates the in-memory EasyPrivacy tracker host set on the Crawler's headless browser renderer.
func (c *Crawler) SetTrackerList(version string, hosts []string, extraNeverBlock ...string) {
	if c == nil || c.renderer == nil {
		return
	}
	c.renderer.SetTrackerList(version, hosts, extraNeverBlock...)
}

// TrackerListVersion returns the currently loaded in-memory tracker list version on the Crawler's renderer.
func (c *Crawler) TrackerListVersion() string {
	if c == nil || c.renderer == nil {
		return ""
	}
	return c.renderer.TrackerListVersion()
}

// SetAllowNoSandboxBrowser configures whether the headless Chromium renderer may run with `--no-sandbox`
// when host AppArmor/seccomp policy blocks unprivileged user namespaces (e.g. Home Assistant OS opt-in).
func (c *Crawler) SetAllowNoSandboxBrowser(allow bool) {
	if c == nil || c.renderer == nil {
		return
	}
	c.renderer.SetAllowNoSandbox(allow)
}

// SetBrowserUpstreamDial routes headless-browser (`interact` / rendered fetch) tunnels through fn, for example a
// SOCKS5 egress dialer. fn must enforce the public-peer policy itself; see browser.Renderer.SetUpstreamDial.
func (c *Crawler) SetBrowserUpstreamDial(fn func(ctx context.Context, network, addr string) (net.Conn, error)) {
	if c == nil || c.renderer == nil {
		return
	}
	c.renderer.SetUpstreamDial(fn)
}

// SetOtelExporter attaches an optional non-blocking OpenTelemetry OTLP/HTTP span exporter.
func (c *Crawler) SetOtelExporter(exp *otel.Exporter) {
	c.otelExp = exp
	if c.renderer != nil {
		c.renderer.SetOtelExporter(exp)
	}
}

// SetEvasion enables opt-in anti-bot evasion: stealth browser hardening plus identity rotation and
// exponential backoff on 403/429/challenge render results, and (when proxies are configured) egress
// rotation. Off by default. cfg.MaxAttempts bounds total render attempts per URL (clamped to [1, 8]);
// a nil cfg.Pool enables stealth hardening without rotation. Evasion never weakens robots.txt,
// Content-Signal, HTTP 402 non-payment, or SSRF target validation (egress dials sit upstream of the
// SSRF target check, never around it).
func (c *Crawler) SetEvasion(cfg identity.EvasionConfig) {
	if c == nil || !cfg.Enabled {
		return
	}
	c.evasion = true
	c.identities = cfg.Pool
	c.evasionMaxAttempts = cfg.MaxAttempts
	if c.evasionMaxAttempts < 1 {
		c.evasionMaxAttempts = 4
	}
	if c.evasionMaxAttempts > 8 {
		c.evasionMaxAttempts = 8
	}
	// Non-browser HTTP fetcher: present a browser ClientHello instead of Go's default fingerprint,
	// using the pool's first identity profile (coherent with its User-Agent). Defaults to Chrome auto.
	profile := "chrome_auto"
	if cfg.Pool != nil {
		if first := cfg.Pool.Peek(); first.TLSProfile != "" {
			profile = first.TLSProfile
		}
	}
	c.applyTLSProfile(profile)
	if c.renderer != nil {
		c.renderer.SetEvasion(true)
		c.renderer.SetEgress(cfg.ProxyPool)
	}
}

// DisableEvasion turns off opt-in anti-bot evasion, restoring the default TLS ClientHello and removing
// identity rotation and egress proxies. It is idempotent and safe to call when evasion is already off
// (used by the Hub admin toggle when the effective state resolves to "off"). Never affects the
// robots.txt/Content-Signal/SSRF/402 invariants.
func (c *Crawler) DisableEvasion() {
	if c == nil {
		return
	}
	c.evasion = false
	c.identities = nil
	c.evasionMaxAttempts = 0
	if c.client != nil {
		if tr, ok := c.client.Transport.(*http.Transport); ok {
			tr.DialTLSContext = nil
		}
	}
	if c.renderer != nil {
		c.renderer.SetEvasion(false)
		c.renderer.SetEgress(nil)
	}
}

// EvasionEnabled reports whether opt-in anti-bot evasion is currently enabled.
func (c *Crawler) EvasionEnabled() bool {
	if c == nil {
		return false
	}
	return c.evasion
}

// SetCaptchaSolver attaches the opt-in interactive-CAPTCHA solver to the renderer. A nil solver
// disables solving. Off by default — only set when the operator configures a solver API key.
func (c *Crawler) SetCaptchaSolver(s *captcha.Solver) {
	if c == nil || c.renderer == nil {
		return
	}
	c.renderer.SetCaptchaSolver(s)
}

// applyTLSProfile installs a browser-profiled ClientHello on the crawler's HTTP transport. It is a
// no-op when the transport is not a plain *http.Transport (e.g. a custom RoundTripper). The SSRF
// dial guard is preserved inside tlsfp.DialTLSContext. HTTP/2 is deliberately disabled here: Go's
// http2 client emits a distinctive SETTINGS frame that utls does not spoof, so HTTP/2 would leak a Go
// fingerprint even with a browser ClientHello. HTTP/1.1 + browser ClientHello is the coherent posture.
func (c *Crawler) applyTLSProfile(profile string) {
	if c == nil || c.client == nil || profile == "" {
		return
	}
	tr, ok := c.client.Transport.(*http.Transport)
	if !ok {
		return
	}
	tr.DialTLSContext = tlsfp.DialTLSContext(profile)
	tr.ForceAttemptHTTP2 = false
}

// SetBotSigner attaches an optional IETF RFC 9421 Ed25519 Web Bot Auth request signer.
func (c *Crawler) SetBotSigner(s *botauth.Signer) {
	c.botSigner = s
}

// Close shuts down any running headless Chromium subprocess, loopback SSRF proxy, and OTLP exporter.
func (c *Crawler) Close() error {
	if c == nil {
		return nil
	}
	if c.otelExp != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		c.otelExp.Shutdown(ctx)
		cancel()
	}
	if c.renderer == nil {
		return nil
	}
	return c.renderer.Close()
}

// WarmUp verifies crawler HTTP client readiness and probes headless browser version/sandbox state when configured.
func (c *Crawler) WarmUp(ctx context.Context) error {
	if c == nil || c.client == nil {
		return errors.New("crawler HTTP client is not initialized")
	}
	if c.renderer != nil {
		c.renderer.ProbeStartup(ctx)
	}
	return nil
}

// BrowserInfo returns the detected headless Chromium version and OS sandbox state ("on", "off", or "unknown").
func (c *Crawler) BrowserInfo() (string, string) {
	if c == nil || c.renderer == nil {
		return "", ""
	}
	return c.renderer.BrowserInfo()
}

// CanRender reports whether this node can run a headless browser render (`browser-v1`).
func (c *Crawler) CanRender() bool {
	return c != nil && c.renderer != nil && c.renderer.Available()
}

// Capabilities returns the runtime feature tokens advertised in `X-Agent-Capabilities` (`artifacts-v1`, `site-doc-v1`, `artifact-sets-v1`, plus
// `browser-v1` when Chromium is present and `pdf-v1` when Poppler `pdftotext` is installed).
func (c *Crawler) Capabilities() []string {
	caps := []string{"artifacts-v1", "site-doc-v1", "artifact-sets-v1"}
	if c.CanRender() {
		caps = append(caps, "browser-v1")
	}
	if extract.HasPDFToText() {
		caps = append(caps, "pdf-v1")
	}
	if c != nil && c.botSigner != nil {
		caps = append(caps, "bot-auth-v1")
	}
	return caps
}

type jobRobotsBypassCtxKey struct{}

// WithJobRobotsBypassHosts attaches Hub-authorized per-job robots_bypass_hosts onto ctx for remote worker execution.
func WithJobRobotsBypassHosts(ctx context.Context, hosts []string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(hosts) == 0 {
		return ctx
	}
	clean := make([]string, 0, len(hosts))
	for _, raw := range hosts {
		if h := normalizeHostRule(raw); h != "" {
			clean = append(clean, h)
		}
	}
	if len(clean) == 0 {
		return ctx
	}
	return context.WithValue(ctx, jobRobotsBypassCtxKey{}, clean)
}

func jobRobotsBypassHostsFromContext(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	hosts, _ := ctx.Value(jobRobotsBypassCtxKey{}).([]string)
	return hosts
}

// SetRobotsBypassHosts configures the owner-controlled host allowlist permitted to set `respectRobots: false`.
// By default this list is empty, meaning `/robots.txt` is always enforced even if a caller sends `respectRobots: false`.
func (c *Crawler) SetRobotsBypassHosts(hosts []string) {
	clean := make([]string, 0, len(hosts))
	for _, raw := range hosts {
		if h := normalizeHostRule(raw); h != "" {
			clean = append(clean, h)
		}
	}
	c.hostsMu.Lock()
	c.robotsBypassHosts = clean
	c.hostsMu.Unlock()
}

// AllowsRobotsBypass reports whether `host` matches the owner's explicit `robots_bypass_hosts` allowlist.
func (c *Crawler) AllowsRobotsBypass(host string) bool {
	return c.AllowsRobotsBypassWithHosts(host, nil)
}

func canonicalBypassHost(raw string) string {
	h := politeness.CanonicalHost(raw)
	if h == "" {
		return ""
	}
	if canon, ok := mcpfed.CanonicalizeHostnameLabels(h); ok {
		return canon
	}
	return h
}

// AllowsRobotsBypassWithHosts reports whether `host` matches either `c`'s configured `robots_bypass_hosts` or `extra`
// (such as Hub-authorized per-job bypass hosts), while never bypassing `strict_robots` adapter hosts.
func (c *Crawler) AllowsRobotsBypassWithHosts(host string, extra []string) bool {
	if c == nil && len(extra) == 0 {
		return false
	}
	h := canonicalBypassHost(host)
	if h == "" {
		return false
	}
	if extract.ResolveAdapterPolicyForURL("https://" + h + "/").StrictRobots {
		return false
	}
	var allowedList []string
	if c != nil {
		c.hostsMu.Lock()
		allowedList = c.robotsBypassHosts
		c.hostsMu.Unlock()
	}
	for _, allowed := range allowedList {
		if h == allowed || strings.HasSuffix(h, "."+allowed) {
			return true
		}
	}
	for _, rawAllowed := range extra {
		allowed := normalizeHostRule(rawAllowed)
		if allowed != "" && (h == allowed || strings.HasSuffix(h, "."+allowed)) {
			return true
		}
	}
	return false
}

func (c *Crawler) shouldCheckRobots(ctx context.Context, host string, opts Options) bool {
	if opts.RobotsEnabled() {
		return true
	}
	return !c.AllowsRobotsBypassWithHosts(host, jobRobotsBypassHostsFromContext(ctx))
}

// Logger exposes the crawler's base structured logger.
func (c *Crawler) Logger() *slog.Logger {
	return c.log
}

func (c *Crawler) hostStateFor(host string) *politeness.HostState {
	c.hostsMu.Lock()
	if c.hosts == nil {
		c.hosts = politeness.NewRegistry()
	}
	reg := c.hosts
	c.hostsMu.Unlock()
	return reg.Get(host, c.Now())
}

func (c *Crawler) waitGlobalGap(ctx context.Context, gap time.Duration) error {
	if gap <= 0 {
		return ctx.Err()
	}
	c.globalMu.Lock()
	now := c.Now()
	start := c.globalNext
	if start.Before(now) {
		start = now
	}
	c.globalNext = start.Add(gap)
	c.globalMu.Unlock()
	wait := start.Sub(now)
	if wait <= 0 {
		return ctx.Err()
	}
	return c.Sleep(ctx, wait)
}

func (c *Crawler) bumpGlobalThrottle(d time.Duration) {
	if d <= 0 {
		return
	}
	c.globalMu.Lock()
	if until := c.Now().Add(d); until.After(c.globalNext) {
		c.globalNext = until
	}
	c.globalMu.Unlock()
}

// SleepCtx pauses for `d` or returns early when `ctx` cancels, freeing the underlying timer immediately via `defer t.Stop()`.
func SleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ResultSink transforms an individual `Result` as soon as its fetch completes (for example, uploading its body to R2
// and releasing `res.Body` from memory before the next URL in the batch runs).
type ResultSink func(idx int, res Result) Result

// Run executes `reqs` with `c.log` and returns results in exact input order.
func (c *Crawler) Run(ctx context.Context, reqs []Request, opts Options) []Result {
	return c.RunLogged(ctx, reqs, opts, c.log)
}

// RunLogged executes `reqs` using a request-scoped structured logger (carrying distributed trace IDs).
func (c *Crawler) RunLogged(ctx context.Context, reqs []Request, opts Options, log *slog.Logger) []Result {
	return c.RunWithSink(ctx, reqs, opts, log, nil)
}

// RunWithSink executes `reqs` and invokes optional `sink(i, res)` immediately as each fetch finishes so streaming
// artifact uploaders can free `res.Body` before subsequent URLs execute.
func (c *Crawler) RunWithSink(ctx context.Context, reqs []Request, opts Options, log *slog.Logger, sink ResultSink) []Result {
	opts = opts.Normalize()
	results := make([]Result, len(reqs))

	order := []string{}
	byHost := map[string][]int{}
	for i, r := range reqs {
		h := hostOf(r.URL)
		if _, seen := byHost[h]; !seen {
			order = append(order, h)
		}
		byHost[h] = append(byHost[h], i)
	}

	gap := time.Duration(opts.GapMs) * time.Millisecond
	minPause := time.Duration(opts.PauseMs) * time.Millisecond
	maxJitter := time.Duration(opts.PauseJitterMs) * time.Millisecond
	sem := make(chan struct{}, opts.Concurrency)
	var retainedBodyBytes atomic.Int64
	var wg sync.WaitGroup

	for _, h := range order {
		idx := byHost[h]
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			remMs := c.hostStateFor(h).CoolingDownRetryAfterMs(c.Now())
			for _, i := range idx {
				if remMs > 0 {
					results[i] = rateLimitedCooldownResult(reqs[i], remMs)
				} else {
					results[i] = notTried(reqs[i], "crawl cancelled")
				}
			}
			continue
		}

		wg.Add(1)
		go func(host string, idx []int) {
			defer wg.Done()
			defer func() { <-sem }()

			stopped := ""
			for n, i := range idx {
				r := reqs[i]
				if r.Kind == "" {
					r.Kind = classify.KindPage
					r.KindAuto = true
				}
				if stopped != "" {
					if stopped == "crawl cancelled" {
						if remMs := c.hostStateFor(host).CoolingDownRetryAfterMs(c.Now()); remMs > 0 {
							results[i] = rateLimitedCooldownResult(r, remMs)
							continue
						}
					}
					results[i] = notTried(r, stopped)
					continue
				}
				reqCtx := ctx
				var fetchSpanID string
				if batchTC, ok := otel.TraceContextFromContext(ctx); ok && batchTC.Sampled {
					fetchSpanID = otel.RandomHex(8)
					reqCtx = otel.WithTraceContext(ctx, otel.TraceContext{
						TraceID:      batchTC.TraceID,
						SpanID:       fetchSpanID,
						ParentSpanID: batchTC.SpanID,
						Sampled:      true,
					})
				}
				reqStart := time.Now()
				res, cancelled := c.runRequest(reqCtx, r, opts, n > 0, minPause, maxJitter, gap, log)
				reqEnd := time.Now()
				res.traceSpanID = fetchSpanID
				res.traceStart = reqStart
				res.traceEnd = reqEnd
				if sink != nil {
					res = sink(i, res)
				}
				if opts.MaxInlineBodyBytes > 0 && len(res.Body) > opts.MaxInlineBodyBytes {
					res.Body = ""
					res.BodyEncoding = ""
					res.BodyOmitted = true
				}
				if opts.IncludeBody && len(res.Body) > 0 {
					encodedLen := int64(len(res.Body))
					for {
						cur := retainedBodyBytes.Load()
						if cur+encodedLen > int64(opts.MaxTotalBytes) {
							res.Body = ""
							res.BodyEncoding = ""
							res.Truncated = true
							res.BodyOmitted = true
							if res.Problem == "" {
								res.Problem = fmt.Sprintf("batch total body budget (%d bytes) exceeded", opts.MaxTotalBytes)
							}
							break
						}
						if retainedBodyBytes.CompareAndSwap(cur, cur+encodedLen) {
							break
						}
					}
				}
				// BodyBase64 (rawBase64 / binary requests) is returned outside `Body`, so it must be charged against the
				// same batch budget: a 16 MiB binary is ~21.3 MiB of base64, over the Hub's 20 MiB agent reply cap.
				if len(res.BodyBase64) > 0 {
					encodedLen := int64(len(res.BodyBase64))
					for {
						cur := retainedBodyBytes.Load()
						if cur+encodedLen > int64(opts.MaxTotalBytes) {
							res.BodyBase64 = ""
							res.BodyBase64Omitted = true
							res.Truncated = true
							if res.Problem == "" {
								res.Problem = fmt.Sprintf("base64 body exceeds batch total body budget (%d bytes)", opts.MaxTotalBytes)
							}
							break
						}
						if retainedBodyBytes.CompareAndSwap(cur, cur+encodedLen) {
							break
						}
					}
				}
				results[i] = res
				if cancelled {
					stopped = "crawl cancelled"
					continue
				}
				if classify.StopsHost(r.Kind, res.Outcome) {
					stopped = fmt.Sprintf("host stopped after %s on %s", res.Outcome, redactURLForLog(r.URL))
				}
			}
		}(h, idx)
	}
	wg.Wait()
	return results
}

func isRedirectStatus(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

// runRequest runs one request of a batch. A page that makes a parser panic fails only its own request: without the
// recover it would end the whole process and every other job on the node.
func (c *Crawler) runRequest(
	ctx context.Context,
	r Request,
	opts Options,
	paceInitialHop bool,
	minPause, maxJitter, gap time.Duration,
	log *slog.Logger,
) (res Result, cancelled bool) {
	defer func() {
		if p := recover(); p != nil {
			log.Error("crawl_request_panic",
				slog.String("request_id", r.ID),
				slog.String("url", redactURLForLog(r.URL)),
				slog.String("panic", RedactEmbeddedURLs(fmt.Sprint(p))),
				slog.String("stack", string(debug.Stack())))
			res = Result{ID: r.ID, URL: r.URL, Kind: r.Kind, Outcome: classify.OutcomeError, Problem: "internal_error: the response could not be processed"}
			cancelled = false
		}
	}()
	res, cancelled = c.runRequestWithRedirects(ctx, r, opts, paceInitialHop, minPause, maxJitter, gap, log)
	keepUnextractedText(ctx, r, opts, &res)
	return res, cancelled
}

// holdingHost runs work on remote content for a caller that holds hs. If it panics, hs is freed first; the host would
// otherwise stay locked for every later request to that site.
func holdingHost(hs *politeness.HostState, work func()) {
	done := false
	defer func() {
		if !done {
			hs.Release()
		}
	}()
	work()
	done = true
}

func (c *Crawler) runRequestWithRedirects(
	ctx context.Context,
	origReq Request,
	opts Options,
	paceInitialHop bool,
	minPause, maxJitter, gap time.Duration,
	log *slog.Logger,
) (Result, bool) {
	if origReq.Kind == "" {
		origReq.Kind = classify.KindPage
		origReq.KindAuto = true
	}
	if err := ValidateCustomHeaders(origReq.Headers); err != nil {
		return Result{ID: origReq.ID, URL: origReq.URL, Kind: origReq.Kind, Outcome: classify.OutcomeError, Problem: err.Error()}, false
	}
	started := c.Now()

	// Resumed or session-closing `interact` turn (`origReq.URL == ""` with `origReq.Interact.SessionID != ""`).
	if origReq.Interact != nil && strings.TrimSpace(origReq.URL) == "" {
		res := c.runBrowserStep(ctx, origReq, opts, started)
		c.logResult(ctx, log, origReq, res)
		return res, false
	}

	// Explicit headless browser render (`KindRender`, `renderMode: "always"`, or `Interact != nil`):
	// Enforce URL SSRF policy (`c.allow`), per-host pacing, AND `/robots.txt` BEFORE launching/navigating Chromium!
	if origReq.Kind == classify.KindRender || strings.EqualFold(origReq.RenderMode, "always") || origReq.Interact != nil {
		parsedOrig, parseErr := url.Parse(origReq.URL)
		if parseErr != nil {
			res := Result{ID: origReq.ID, URL: origReq.URL, Kind: origReq.Kind, Outcome: classify.OutcomeError, Problem: RedactEmbeddedURLs(parseErr.Error())}
			c.logResult(ctx, log, origReq, res)
			return res, false
		}
		if c.allow != nil {
			if allowErr := c.allow(parsedOrig); allowErr != nil {
				res := Result{
					ID:            origReq.ID,
					URL:           origReq.URL,
					Kind:          origReq.Kind,
					Outcome:       classify.OutcomeBlockedSSRF,
					BlockedReason: "ssrf",
					Problem:       ssrfProblemFromAllowErr(allowErr),
					DurationMs:    c.Now().Sub(started).Milliseconds(),
				}
				c.logResult(ctx, log, origReq, res)
				return res, false
			}
		}
		curHost := hostOf(origReq.URL)
		hs := c.hostStateFor(curHost)
		if err := hs.Acquire(ctx); err != nil {
			if remMs := hs.CoolingDownRetryAfterMs(c.Now()); remMs > 0 {
				return rateLimitedCooldownResult(origReq, remMs), true
			}
			return notTried(origReq, "crawl cancelled"), true
		}
		if why := hs.CheckCircuit(c.Now(), curHost); why != "" {
			hs.Release()
			return Result{ID: origReq.ID, URL: origReq.URL, Kind: origReq.Kind, Outcome: classify.OutcomeError, Problem: why}, false
		}
		var waitDur time.Duration
		effMinPause := minPause
		if minIntMs := resolveEffectiveMinIntervalMs(origReq.MinIntervalMs, curHost); minIntMs > 0 {
			if d := time.Duration(minIntMs) * time.Millisecond; d > effMinPause {
				effMinPause = d
			}
		}
		if paceInitialHop {
			waitDur = effMinPause
			if cd := hs.CrawlDelay(c.Now()); cd > waitDur {
				waitDur = cd
			}
			if maxJitter > 0 {
				waitDur += c.Jitter(maxJitter)
			}
			if rem := hs.WaitDelay(c.Now()); rem > waitDur {
				waitDur = rem
			}
		} else {
			waitDur = hs.WaitDelay(c.Now())
			if effMinPause > minPause && effMinPause > waitDur {
				waitDur = effMinPause
			}
		}
		if waitDur > 0 {
			if err := c.Sleep(ctx, waitDur); err != nil {
				hs.Release()
				if remMs := hs.CoolingDownRetryAfterMs(c.Now()); remMs > 0 {
					return rateLimitedCooldownResult(origReq, remMs), true
				}
				return notTried(origReq, "crawl cancelled"), true
			}
		}
		if err := c.waitGlobalGap(ctx, gap); err != nil {
			hs.Release()
			if remMs := hs.CoolingDownRetryAfterMs(c.Now()); remMs > 0 {
				return rateLimitedCooldownResult(origReq, remMs), true
			}
			return notTried(origReq, "crawl cancelled"), true
		}
		var traceSteps []TraceStep
		if c.shouldCheckRobots(ctx, curHost, opts) {
			effUA := ResolveEffectiveUserAgent(origReq.UserAgentProfile, curHost, c.userAgent)
			var robRes robotsCheckResult
			holdingHost(hs, func() { robRes = c.checkRobotsDetailed(ctx, hs, origReq.URL, effUA) })
			if !robRes.allowed {
				hs.Release()
				outcome := classify.OutcomeError
				blockedReason := ""
				switch {
				case robRes.dnsNotFound:
					outcome = classify.OutcomeDNSNotFound
				case robRes.ssrfBlocked:
					outcome = classify.OutcomeBlockedSSRF
					blockedReason = "ssrf"
				case robRes.distressed:
					outcome = classify.OutcomeStop
				}
				res := Result{
					ID:            origReq.ID,
					URL:           origReq.URL,
					Kind:          origReq.Kind,
					Outcome:       outcome,
					BlockedReason: blockedReason,
					Problem:       robRes.reason,
					DurationMs:    c.Now().Sub(started).Milliseconds(),
				}
				c.logResult(ctx, log, origReq, res)
				return res, false
			}
			if robRes.fetched && gap > 0 {
				if err := c.waitGlobalGap(ctx, gap); err != nil {
					hs.Release()
					return notTried(origReq, "crawl cancelled"), true
				}
			}
		} else {
			traceSteps = append(traceSteps, TraceStep{
				Step:    "robots_bypass",
				Outcome: "robots_bypassed",
				Host:    canonicalBypassHost(curHost),
				Source:  "robots_bypass_hosts",
				Hop:     0,
			})
		}
		nextFloor := minPause
		if maxJitter > 0 {
			nextFloor += c.Jitter(maxJitter)
		}
		hs.RecordOutcome(c.Now(), nextFloor, 0, http.StatusOK, false, false)
		hs.Release()

		res := c.runBrowserStep(ctx, origReq, opts, started)
		if len(traceSteps) > 0 {
			res.Trace = traceSteps
		}
		c.logResult(ctx, log, origReq, res)
		return res, false
	}
	curURLStr := origReq.URL
	prevHost := ""
	totalAttempts := 0
	anyBotSigned := false
	// leftOrigin stays true once a redirect leaves the requested origin: the caller's headers may hold credentials, and a
	// chain that comes back was steered by the other origin.
	leftOrigin := false
	var traceSteps []TraceStep
	withTrace := func(r Result) Result {
		if len(traceSteps) > 0 {
			r.Trace = traceSteps
		}
		return r
	}
	// visitedHops holds every URL requested in this redirect chain. The crawler sends no cookies between hops, so a
	// Location that points back at one of them repeats forever: stop at once instead of spending the full hop budget.
	visitedHops := map[string]bool{curURLStr: true}

	for hop := 0; hop <= MaxRedirects; hop++ {
		parsedCur, err := url.Parse(curURLStr)
		if err != nil {
			return withTrace(Result{ID: origReq.ID, URL: origReq.URL, Kind: origReq.Kind, Outcome: classify.OutcomeError, Problem: RedactEmbeddedURLs(err.Error())}), false
		}
		if c.allow != nil {
			if err := c.allow(parsedCur); err != nil {
				outcome := classify.OutcomeBlockedSSRF
				blockedReason := "ssrf"
				problem := ssrfProblemFromAllowErr(err)
				if isSchemeDowngradeRedirect(origReq.URL, hop, parsedCur, c.allow) {
					outcome = classify.Outcome("blocked")
					blockedReason = "scheme_downgrade"
					problem = "HTTPS-to-HTTP redirect downgrade is not permitted"
				}
				res := withTrace(Result{
					ID:            origReq.ID,
					URL:           origReq.URL,
					Kind:          origReq.Kind,
					Outcome:       outcome,
					BlockedReason: blockedReason,
					Problem:       problem,
					Attempts:      totalAttempts,
					DurationMs:    c.Now().Sub(started).Milliseconds(),
				})
				c.logResult(ctx, log, origReq, res)
				return res, false
			}
		}

		curHost := hostOf(curURLStr)
		hs := c.hostStateFor(curHost)
		if err := hs.Acquire(ctx); err != nil {
			if remMs := hs.CoolingDownRetryAfterMs(c.Now()); remMs > 0 {
				return withTrace(rateLimitedCooldownResult(origReq, remMs)), true
			}
			return withTrace(notTried(origReq, "crawl cancelled")), true
		}

		if why := hs.CheckCircuit(c.Now(), curHost); why != "" {
			hs.Release()
			return withTrace(Result{ID: origReq.ID, URL: origReq.URL, Kind: origReq.Kind, Outcome: classify.OutcomeError, Problem: why}), false
		}

		// A plain GET for /robots.txt that this crawler already fetched for its own robots check is answered from that
		// cached response: no request goes to the origin, so no pacing slot is spent on it.
		if hop == 0 && opts.RobotsEnabled() {
			if res, ok := robotsCacheHit(origReq, parsedCur, hs.CachedRobots(c.Now()), opts, c.Now().Sub(started)); ok {
				hs.Release()
				c.logResult(ctx, log, origReq, res)
				return res, false
			}
		}

		effMinPause := minPause
		if minIntMs := resolveEffectiveMinIntervalMs(origReq.MinIntervalMs, curHost); minIntMs > 0 {
			if d := time.Duration(minIntMs) * time.Millisecond; d > effMinPause {
				effMinPause = d
			}
		}

		var waitDur time.Duration
		if origReq.metadataProbe && hs.CrawlDelay(c.Now()) == 0 {
			waitDur = hs.PenaltyDelay(c.Now())
		} else if (hop == 0 && paceInitialHop) || (hop > 0 && curHost == prevHost) {
			waitDur = effMinPause
			if cd := hs.CrawlDelay(c.Now()); cd > waitDur {
				waitDur = cd
			}
			if maxJitter > 0 {
				waitDur += c.Jitter(maxJitter)
			}
			if rem := hs.WaitDelay(c.Now()); rem > waitDur {
				waitDur = rem
			}
		} else {
			waitDur = hs.WaitDelay(c.Now())
		}
		if waitDur > 0 {
			if err := c.Sleep(ctx, waitDur); err != nil {
				hs.Release()
				if remMs := hs.CoolingDownRetryAfterMs(c.Now()); remMs > 0 {
					return withTrace(rateLimitedCooldownResult(origReq, remMs)), true
				}
				return withTrace(notTried(origReq, "crawl cancelled")), true
			}
		}
		prevHost = curHost

		if err := c.waitGlobalGap(ctx, gap); err != nil {
			hs.Release()
			if remMs := hs.CoolingDownRetryAfterMs(c.Now()); remMs > 0 {
				return withTrace(rateLimitedCooldownResult(origReq, remMs)), true
			}
			return withTrace(notTried(origReq, "crawl cancelled")), true
		}

		var robotsElapsedMs int64
		if c.shouldCheckRobots(ctx, curHost, opts) {
			robStart := c.Now()
			effUA := ResolveEffectiveUserAgent(origReq.UserAgentProfile, curHost, c.userAgent)
			var robRes robotsCheckResult
			holdingHost(hs, func() { robRes = c.checkRobotsDetailed(ctx, hs, curURLStr, effUA) })
			robotsElapsedMs = c.Now().Sub(robStart).Milliseconds()
			if !robRes.allowed {
				hs.Release()
				outcome := classify.OutcomeError
				blockedReason := ""
				switch {
				case robRes.dnsNotFound:
					outcome = classify.OutcomeDNSNotFound
				case robRes.ssrfBlocked:
					outcome = classify.OutcomeBlockedSSRF
					blockedReason = "ssrf"
				case robRes.distressed:
					outcome = classify.OutcomeStop
				case origReq.Kind == classify.KindPage || origReq.Kind == classify.KindText:
					outcome = classify.OutcomeSkip
				}
				res := withTrace(Result{
					ID:            origReq.ID,
					URL:           origReq.URL,
					Kind:          origReq.Kind,
					Outcome:       outcome,
					BlockedReason: blockedReason,
					Problem:       robRes.reason,
					Attempts:      totalAttempts,
					DurationMs:    c.Now().Sub(started).Milliseconds(),
					Timing:        Timing{RobotsMs: robotsElapsedMs},
				})
				c.logResult(ctx, log, origReq, res)
				return res, false
			}
			if robRes.fetched && gap > 0 {
				if err := c.waitGlobalGap(ctx, gap); err != nil {
					hs.Release()
					if remMs := hs.CoolingDownRetryAfterMs(c.Now()); remMs > 0 {
						return withTrace(rateLimitedCooldownResult(origReq, remMs)), true
					}
					return withTrace(notTried(origReq, "crawl cancelled")), true
				}
			}
		} else {
			traceSteps = append(traceSteps, TraceStep{
				Step:    "robots_bypass",
				Outcome: "robots_bypassed",
				Host:    canonicalBypassHost(curHost),
				Source:  "robots_bypass_hosts",
				Hop:     hop,
			})
		}

		hopReq := origReq
		hopReq.URL = curURLStr
		if hop > 0 {
			hopReq.Method = http.MethodGet
			hopReq.RequestBody = ""
			hopReq.ContentType = ""
			hopReq.IfNoneMatch = ""
			hopReq.IfModifiedSince = ""
			leftOrigin = leftOrigin || !sameOriginURL(origReq.URL, curURLStr)
			if leftOrigin {
				hopReq.Headers = nil
			}
		}
		var res Result
		var loc string
		var rawBody []byte
		holdingHost(hs, func() { res, loc, rawBody = c.fetchSingleHop(ctx, hopReq, opts) })
		if res.botAuthSigned {
			anyBotSigned = true
		} else if anyBotSigned {
			res.botAuthSigned = true
		}
		res.Timing.RobotsMs += robotsElapsedMs
		totalAttempts += res.Attempts
		res.ID = origReq.ID
		res.URL = origReq.URL
		if hop > 0 && !isRedirectStatus(res.Status) {
			res.FinalURL = curURLStr
		}
		res.Attempts = totalAttempts

		retryAfter := time.Duration(res.RetryAfterMs) * time.Millisecond
		nextFloor := effMinPause
		if maxJitter > 0 {
			nextFloor += c.Jitter(maxJitter)
		}
		throttled := res.Status == http.StatusTooManyRequests || res.Status == http.StatusServiceUnavailable || res.Outcome == classify.OutcomeChallenge || res.Outcome == classify.OutcomeRateLimited
		transientDead := (res.Status == 0 && res.Outcome == classify.OutcomeError) || retriableStatus(res.Status)
		hs.RecordOutcome(c.Now(), nextFloor, retryAfter, res.Status, throttled, transientDead)
		hs.Release()

		if gap > 0 && (res.Outcome == classify.OutcomeChallenge || res.Outcome == classify.OutcomeRateLimited || res.Status == http.StatusTooManyRequests) {
			cool := politeness.DefaultThrottlePause
			if retryAfter > cool {
				cool = retryAfter
			}
			c.bumpGlobalThrottle(cool)
		}

		if isRedirectStatus(res.Status) && loc != "" && res.CfMitigated == "" {
			if hop == MaxRedirects {
				res.Outcome = classify.OutcomeError
				res.Problem = fmt.Sprintf("more than %d redirects", MaxRedirects)
				res.Body = ""
				res.DurationMs = c.Now().Sub(started).Milliseconds()
				res = withTrace(res)
				c.logResult(ctx, log, origReq, res)
				return res, false
			}
			locURL, lErr := url.Parse(loc)
			if lErr != nil {
				res.Outcome = classify.OutcomeError
				res.Problem = "invalid redirect Location: " + lErr.Error()
				res.Body = ""
				res.DurationMs = c.Now().Sub(started).Milliseconds()
				res = withTrace(res)
				c.logResult(ctx, log, origReq, res)
				return res, false
			}
			nextURLStr := parsedCur.ResolveReference(locURL).String()
			if visitedHops[nextURLStr] {
				res.Outcome = classify.OutcomeError
				res.Problem = "redirect loop: " + RedactEmbeddedURLs(nextURLStr) + " was already requested in this chain"
				res.Body = ""
				res.DurationMs = c.Now().Sub(started).Milliseconds()
				res = withTrace(res)
				c.logResult(ctx, log, origReq, res)
				return res, false
			}
			visitedHops[nextURLStr] = true
			curURLStr = nextURLStr
			continue
		}

		if strings.EqualFold(origReq.RenderMode, "auto") &&
			res.Outcome == classify.OutcomeOK &&
			c.renderer != nil &&
			c.renderer.Available() &&
			extract.NeedsBrowserRender(string(rawBody)) {
			targetForRender := res.FinalURL
			if targetForRender == "" {
				targetForRender = origReq.URL
			}
			upReq := origReq
			upReq.URL = targetForRender
			if leftOrigin || !sameOriginURL(origReq.URL, targetForRender) {
				upReq.Headers = nil
			}
			renderedRes := c.runBrowserStep(ctx, upReq, opts, started)
			if renderedRes.Outcome == classify.OutcomeOK || renderedRes.Outcome == classify.OutcomeChallenge {
				renderedRes.ID = origReq.ID
				renderedRes.URL = origReq.URL
				if len(renderedRes.ResponseHeaders) == 0 && len(res.ResponseHeaders) > 0 {
					renderedRes.ResponseHeaders = res.ResponseHeaders
				}
				if res.botAuthSigned {
					renderedRes.botAuthSigned = true
				}
				renderedRes = withTrace(renderedRes)
				c.logResult(ctx, log, origReq, renderedRes)
				return renderedRes, false
			}
		}

		c.enrichResult(ctx, origReq, opts, rawBody, &res)
		res.DurationMs = c.Now().Sub(started).Milliseconds()
		res = withTrace(res)
		c.logResult(ctx, log, origReq, res)
		return res, false
	}

	return withTrace(Result{ID: origReq.ID, URL: origReq.URL, Kind: origReq.Kind, Outcome: classify.OutcomeError, Problem: "redirect loop"}), false
}

func notTried(r Request, why string) Result {
	k := r.Kind
	if k == "" {
		k = classify.KindPage
	}
	return Result{ID: r.ID, URL: r.URL, Kind: k, Outcome: classify.OutcomeNotTried, Problem: why}
}

func rateLimitedCooldownResult(r Request, remMs int64) Result {
	k := r.Kind
	if k == "" {
		k = classify.KindPage
	}
	return Result{
		ID:           r.ID,
		URL:          r.URL,
		Kind:         k,
		Status:       http.StatusTooManyRequests,
		RetryAfterMs: remMs,
		Outcome:      classify.OutcomeRateLimited,
		Problem:      fmt.Sprintf("HTTP 429 host cooling down (%dms remaining)", remMs),
	}
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return politeness.CanonicalHost(raw)
	}
	if h := politeness.CanonicalHost(u.Hostname()); h != "" {
		return h
	}
	return politeness.CanonicalHost(u.Host)
}

func retriableStatus(status int) bool {
	return status == 500 || status == 502 || status == 504
}

func isDNSNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		if dnsErr.IsTimeout || dnsErr.IsTemporary {
			return false
		}
		if dnsErr.IsNotFound {
			return true
		}
		return strings.Contains(strings.ToLower(dnsErr.Err), "no such host")
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "timeout") || strings.Contains(lower, "timed out") || strings.Contains(lower, "temporary") {
		return false
	}
	return strings.Contains(lower, "no such host")
}

func isSSRFBlockError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, politeness.ErrNonPublicPeer) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "refusing connection to non-public ip") ||
		strings.Contains(lower, "blocked by ssrf policy") ||
		strings.Contains(lower, "non-public peer ip")
}

func isSchemeDowngradeRedirect(origURL string, hop int, parsedCur *url.URL, allow func(*url.URL) error) bool {
	if hop <= 0 || parsedCur == nil || !strings.EqualFold(parsedCur.Scheme, "http") {
		return false
	}
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(origURL)), "https://") {
		return false
	}
	if allow == nil {
		return true
	}
	cloned := *parsedCur
	cloned.Scheme = "https"
	if cloned.Host != "" && strings.HasSuffix(cloned.Host, ":80") {
		cloned.Host = strings.TrimSuffix(cloned.Host, ":80")
	}
	return allow(&cloned) == nil
}

const robotsDowngradeReason = "robots_unreachable: robots.txt is only served over http (HTTPS-to-HTTP redirect downgrade is not permitted)"

// sameHostHTTPSUpgrade returns next over HTTPS when an HTTPS page redirects to plain HTTP on its own host and default
// port, else nil.
func sameHostHTTPSUpgrade(cur, next *url.URL) *url.URL {
	if cur.Scheme != "https" || next.Scheme != "http" || !strings.EqualFold(cur.Hostname(), next.Hostname()) ||
		(next.Port() != "" && next.Port() != "80") || (cur.Port() != "" && cur.Port() != "443") {
		return nil
	}
	up := *next
	up.Scheme, up.Host = "https", cur.Host
	return &up
}

func isSyntheticRedirectBlockBody(status int, body []byte) bool {
	if status != http.StatusForbidden || len(body) == 0 || len(body) > 512 {
		return false
	}
	trimmed := strings.ToLower(strings.TrimSpace(string(body)))
	return strings.HasPrefix(trimmed, "forbidden redirect target:")
}

func ssrfProblemFromAllowErr(err error) string {
	if err == nil || isSSRFBlockError(err) {
		return "blocked by SSRF policy: non-public target address"
	}
	clean := strings.TrimSpace(RedactEmbeddedURLs(err.Error()))
	lower := strings.ToLower(clean)
	if clean == "" ||
		strings.Contains(lower, "not allowed") ||
		strings.Contains(lower, "only https") {
		return "blocked by SSRF policy: non-public target address"
	}
	return "blocked by SSRF policy: " + clean
}

func isPermanentFetchError(err error) bool {
	if err == nil {
		return false
	}
	if isSSRFBlockError(err) || isDNSNotFoundError(err) {
		return true
	}
	var certVerErr *tls.CertificateVerificationError
	var unknownAuth x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var certInv x509.CertificateInvalidError
	if errors.As(err, &certVerErr) || errors.As(err, &unknownAuth) || errors.As(err, &hostErr) || errors.As(err, &certInv) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "refusing connection to non-public IP") || strings.Contains(msg, "unsupported protocol scheme")
}

const maxCuratedResponseHeaderBytes = 512

var safeResponseHeaderAllowlist = []string{
	"server",
	"powered-by",
	"x-powered-by",
	"x-generator",
	"x-shopid",
	"x-shopify-stage",
	"x-wix-request-id",
	"x-drupal-cache",
	"x-drupal-dynamic-cache",
	"x-nextjs-cache",
	"x-remix-response",
	"x-vercel-id",
	"x-nf-request-id",
	"x-github-request-id",
	"x-hs-hub-id",
	"x-typo3-parsetime",
	"cf-ray",
	"cf-cache-status",
	"cf-mitigated",
	"via",
	"vary",
	"link",
	"x-robots-tag",
	"content-signal",
	"x-markdown-tokens",
	"cache-control",
}

func extractSafeResponseHeaders(h http.Header) map[string]string {
	if len(h) == 0 {
		return nil
	}
	var out map[string]string
	for _, key := range safeResponseHeaderAllowlist {
		vals := h.Values(key)
		if len(vals) == 0 {
			vals = h[key]
		}
		if len(vals) == 0 {
			continue
		}
		val := strings.TrimSpace(strings.Join(vals, ", "))
		if val == "" {
			continue
		}
		if len(val) > maxCuratedResponseHeaderBytes {
			cut := maxCuratedResponseHeaderBytes
			for cut > 0 && !utf8.RuneStart(val[cut]) {
				cut--
			}
			val = val[:cut]
		}
		if out == nil {
			out = make(map[string]string, 4)
		}
		out[key] = val
	}
	return out
}

type streamedPDFResult struct {
	rawBytes    int
	sha256Hex   string
	text        string
	usedPoppler bool
	err         error
	spooled     *spooledResult // set instead of the PDF fields for a body over the byte cap handled on the node
}

func (c *Crawler) fetchSingleHop(ctx context.Context, r Request, opts Options) (Result, string, []byte) {
	if r.Kind == "" {
		r.Kind = classify.KindPage
		r.KindAuto = true
	}
	res := Result{ID: r.ID, URL: r.URL, Kind: r.Kind}
	accept, err := classify.AcceptFor(r.Kind, r.Accept)
	if err != nil {
		res.Outcome, res.Problem = classify.OutcomeError, err.Error()
		return res, "", nil
	}

	var redirectLoc string
	var finalBody []byte
	for attempt := 1; ; attempt++ {
		res.Attempts = attempt
		status, header, body, truncated, maxLimitUsed, pdfStream, timing, botSigned, fetchErr := c.onceWithPDFStream(ctx, r, accept, opts)
		res.Timing = timing
		if botSigned {
			res.botAuthSigned = true
		}
		if fetchErr != nil {
			if ctx.Err() != nil {
				res.Outcome, res.Problem = classify.OutcomeError, RedactEmbeddedURLs(ctx.Err().Error())
				break
			}
			if !isPermanentFetchError(fetchErr) && attempt <= opts.Retries {
				c.backoff(ctx, attempt)
				continue
			}
			switch {
			case isDNSNotFoundError(fetchErr):
				res.Outcome = classify.OutcomeDNSNotFound
				res.Problem = "domain does not exist (DNS NXDOMAIN)"
			case isSSRFBlockError(fetchErr):
				res.Outcome = classify.OutcomeBlockedSSRF
				res.BlockedReason = "ssrf"
				res.Problem = "blocked by SSRF policy: non-public target address"
			default:
				res.Outcome = classify.OutcomeError
				res.Problem = RedactEmbeddedURLs(fetchErr.Error())
			}
			break
		}
		if retriableStatus(status) && header.Get("cf-mitigated") == "" && attempt <= opts.Retries && classify.ClassifyWAF(status, header, body) == nil {
			c.backoff(ctx, attempt)
			continue
		}

		res.Status = status
		res.Bytes = len(body)
		res.Truncated = truncated
		res.ContentType = header.Get("content-type")
		res.ResponseHeaders = extractSafeResponseHeaders(header)
		res.CfMitigated = header.Get("cf-mitigated")
		res.ETag = header.Get("etag")
		res.LastModified = header.Get("last-modified")
		res.RetryAfter = header.Get("retry-after")
		redirectLoc = strings.TrimSpace(header.Get("location"))
		res.RetryAfterMs = 0
		ra := politeness.ParseRetryAfter(res.RetryAfter, c.Now())
		if ra > 0 {
			res.RetryAfterMs = ra.Milliseconds()
		} else if status == http.StatusTooManyRequests && res.CfMitigated == "" {
			res.RetryAfterMs = politeness.DefaultThrottlePause.Milliseconds()
		}

		// 3-Strikes Adaptive 429 Backoff ("3 strikes and you're out!"):
		// Retry non-challenge HTTP 429 on Strike 1 and Strike 2 when Retry-After <= 30s and enough caller budget remains.
		// Larger Retry-After windows (> 30s, e.g. 300s or 99999s) record the host cooldown and return immediately without
		// pinning the worker goroutine for minutes.
		const maxInline429RetryWait = 30 * time.Second
		if status == http.StatusTooManyRequests && !r.auxiliary && res.CfMitigated == "" && classify.ClassifyWAF(status, header, body) == nil && attempt < 3 && ra <= maxInline429RetryWait {
			var wait time.Duration
			if ra > 0 {
				wait = ra + 250*time.Millisecond + c.Jitter(500*time.Millisecond)
			} else if attempt == 1 {
				wait = 4*time.Second + c.Jitter(time.Second)
			} else {
				wait = 10*time.Second + c.Jitter(2*time.Second)
			}
			if deadline, hasDeadline := ctx.Deadline(); !hasDeadline || !c.Now().Add(wait+1500*time.Millisecond).After(deadline) {
				c.hostStateFor(hostOf(r.URL)).NoteRateLimit(c.Now(), wait)
				if c.Sleep(ctx, wait) == nil {
					continue
				}
			}
		}

		if isRedirectStatus(status) && redirectLoc != "" && res.CfMitigated == "" {
			break
		}

		if truncated {
			if status == http.StatusPaymentRequired || status == http.StatusTooManyRequests || header.Get("cf-mitigated") != "" {
				res.Outcome, res.Problem = classify.Classify(r.Kind, status, header, body)
			} else if status >= 200 && status <= 299 {
				// The origin served the document; it is simply bigger than this request may read. Report that as its own
				// outcome (the hub answers 413) instead of a generic error, so callers stop retrying and know to fetch
				// the file elsewhere or raise the cap.
				res.Outcome, res.Problem = classify.OutcomeTooLarge, fmt.Sprintf("body over %d bytes", maxLimitUsed)
			} else {
				res.Outcome, res.Problem = classify.OutcomeError, fmt.Sprintf("body over %d bytes", maxLimitUsed)
			}
		} else if pdfStream != nil && pdfStream.spooled != nil {
			sp := pdfStream.spooled
			res.Outcome, res.Problem = classify.OutcomeOK, ""
			res.Bytes = int(sp.bytes)
			res.ArtifactSet = sp.set
			if sp.doc != nil {
				res.SiteDoc, res.SiteDocAdapter = sp.doc, sp.adapterID
				res.BodyOmitted = true
			} else {
				res.Truncated = true
				if opts.IncludeBody {
					res.Body, res.BodyEncoding = sp.text, "utf-8"
				}
			}
		} else if pdfStream != nil {
			res.Bytes = pdfStream.rawBytes
			res.SHA256 = pdfStream.sha256Hex
			if pdfStream.err != nil {
				if r.Kind == classify.KindScrape {
					res.Outcome, res.Problem = classify.OutcomeError, pdfStream.err.Error()
				} else {
					res.Outcome, res.Problem = classify.OutcomeOK, pdfStream.err.Error()
				}
			} else {
				pdfTxt := pdfStream.text
				if r.Query != "" {
					pdfTxt = extract.RerankPassages(pdfTxt, r.Query, 24_000)
				}
				if r.RedactPII {
					pdfTxt = extract.RedactPII(pdfTxt)
				}
				res.Outcome, res.Problem = classify.OutcomeOK, ""
				res.Markdown = pdfTxt
				if hasFormat(r.Formats, "text") {
					res.Text = pdfTxt
				}
				res.PDFEngine = "pure-go"
				if pdfStream.usedPoppler {
					res.PDFEngine = "poppler-pdftotext"
				}
				if opts.IncludeBody {
					res.Body = pdfTxt
					res.BodyEncoding = "utf-8"
					res.ContentType = "text/markdown; charset=utf-8"
				}
			}
		} else if status == http.StatusNotModified && (r.IfNoneMatch != "" || r.IfModifiedSince != "") && res.CfMitigated == "" {
			res.Outcome, res.Problem = classify.OutcomeOK, ""
		} else if isSyntheticRedirectBlockBody(status, body) {
			res.Status = 0
			res.Bytes = 0
			res.Outcome = classify.OutcomeBlockedSSRF
			res.BlockedReason = "ssrf"
			res.Problem = "blocked by SSRF policy: non-public target address"
			body = nil
		} else {
			res.WAF = classify.ClassifyWAF(status, header, body)
			res.Outcome, res.Problem = classify.ClassifyAuto(r.Kind, r.KindAuto, status, header, body)
		}
		finalBody = body
		if pdfStream == nil && opts.IncludeBody {
			if utf8.Valid(body) {
				res.Body = string(body)
				res.BodyEncoding = "utf-8"
			} else {
				res.Body = base64.StdEncoding.EncodeToString(body)
				res.BodyEncoding = "base64"
			}
		}
		break
	}
	return res, redirectLoc, finalBody
}

// RedactEmbeddedURLs delegates to `politeness.RedactEmbeddedURLs` so crawl logs, `Result.Problem`, and OTel spans
// share 100% identical linear-time URL and credential redaction.
func RedactEmbeddedURLs(s string) string {
	return politeness.RedactEmbeddedURLs(s)
}

func redactURLForLog(raw string) string {
	return politeness.SanitizeURL(raw)
}

func resolveMaxStreamingPDFBytes(opts Options) int {
	if envRaw := strings.TrimSpace(os.Getenv("EDGEFETCH_MAX_PDF_BYTES")); envRaw != "" {
		if n, err := strconv.Atoi(envRaw); err == nil {
			if n < 1024 {
				return 1024
			}
			if n > 256<<20 {
				return 256 << 20
			}
			return n
		}
	}
	// Only a cap below the general body ceiling narrows the disk-streamed PDF limit. Callers that ask for the ceiling
	// itself (the hub sends maxBytes = MaxMaxBytes on every scrape) mean "as much as allowed", and a 16 MiB clamp there
	// rejected large owner's manuals the node can stream to disk and parse.
	if opts.MaxBytes > 0 && opts.MaxBytes != DefaultMaxBytes && opts.MaxBytes < MaxMaxBytes {
		return opts.MaxBytes
	}
	return MaxStreamingPDFBytes
}

func (c *Crawler) logResult(ctx context.Context, log *slog.Logger, r Request, res Result) {
	level := slog.LevelInfo
	switch res.Outcome {
	case classify.OutcomeChallenge, classify.OutcomeStop, classify.OutcomeRateLimited, classify.OutcomePaymentRequired, classify.OutcomeBlockedSSRF, classify.Outcome("blocked"):
		level = slog.LevelWarn
	case classify.OutcomeError:
		level = slog.LevelError
	}
	attrs := []any{
		slog.String("store", r.ID), slog.String("url", redactURLForLog(r.URL)), slog.String("kind", string(r.Kind)),
		slog.Int("status", res.Status), slog.String("outcome", string(res.Outcome)),
	}
	if res.BlockedReason != "" {
		attrs = append(attrs, slog.String("blocked_reason", res.BlockedReason))
	}
	attrs = append(attrs,
		slog.String("problem", RedactEmbeddedURLs(res.Problem)),
		slog.Int("attempts", res.Attempts), slog.Int64("duration_ms", res.DurationMs), slog.Int("bytes", res.Bytes),
		slog.Bool("truncated", res.Truncated),
		slog.Int64("dns_ms", res.Timing.DNSMs), slog.Int64("connect_ms", res.Timing.ConnectMs), slog.Int64("tls_ms", res.Timing.TLSMs),
		slog.Int64("ttfb_ms", res.Timing.TTFBMs), slog.Bool("conn_reused", res.Timing.Reused),
		slog.String("remote_addr", res.Timing.RemoteAddr), slog.String("proto", res.Timing.Proto))
	log.Log(ctx, level, "fetch", attrs...)
}

func (c *Crawler) backoff(ctx context.Context, attempt int) {
	d := time.Second << (attempt - 1)
	if d > 10*time.Second {
		d = 10 * time.Second
	}
	floor := d / 4
	_ = c.Sleep(ctx, floor+c.Jitter(d-floor))
}

func ms(from, to time.Time) int64 {
	if from.IsZero() || to.IsZero() || to.Before(from) {
		return 0
	}
	return to.Sub(from).Milliseconds()
}

// errRequestTimeout reports a request that ran past its per-request timeout. That timer cancels a context whose own
// deadline is longer (site feeds may need more time once they are known to be large), so Go would otherwise report
// the timeout as "context canceled", and the hub could not tell it from a cancelled job.
type errRequestTimeout struct{ after time.Duration }

func (e errRequestTimeout) Error() string {
	return fmt.Sprintf("context deadline exceeded (no answer within the %s request timeout)", e.after)
}
func (e errRequestTimeout) Is(target error) bool { return target == context.DeadlineExceeded }
func (e errRequestTimeout) Timeout() bool        { return true }

func (c *Crawler) onceWithPDFStream(ctx context.Context, r Request, accept string, opts Options) (int, http.Header, []byte, bool, int, *streamedPDFResult, Timing, bool, error) {
	var headFired atomic.Bool
	var headAfter time.Duration
	status, header, body, truncated, maxUsed, pdf, tm, botSigned, err := c.onceWithPDFStreamTimed(ctx, r, accept, opts, &headFired, &headAfter)
	// When this request's own timer fired (and the caller did not cancel), whatever came back is cut short: the read may
	// surface "context canceled", another transport error, or even a clean EOF with a partial body. Report all of them
	// as a timeout so the hub can tell a slow source from a broken one.
	if headFired.Load() && ctx.Err() == nil {
		return 0, nil, nil, false, maxUsed, nil, tm, botSigned, errRequestTimeout{after: headAfter}
	}
	return status, header, body, truncated, maxUsed, pdf, tm, botSigned, err
}

func (c *Crawler) onceWithPDFStreamTimed(ctx context.Context, r Request, accept string, opts Options, headFired *atomic.Bool, headAfter *time.Duration) (int, http.Header, []byte, bool, int, *streamedPDFResult, Timing, bool, error) {
	var tm Timing
	var dnsStart, dnsDone, connStart, connDone, tlsStart, tlsDone, wrote, firstByte time.Time
	var mu sync.Mutex
	at := func(t *time.Time, first bool) {
		mu.Lock()
		defer mu.Unlock()
		if !first || t.IsZero() {
			*t = time.Now()
		}
	}
	trace := &httptrace.ClientTrace{
		DNSStart:             func(httptrace.DNSStartInfo) { at(&dnsStart, true) },
		DNSDone:              func(httptrace.DNSDoneInfo) { at(&dnsDone, false) },
		ConnectStart:         func(string, string) { at(&connStart, true) },
		ConnectDone:          func(string, string, error) { at(&connDone, false) },
		TLSHandshakeStart:    func() { at(&tlsStart, true) },
		TLSHandshakeDone:     func(tls.ConnectionState, error) { at(&tlsDone, false) },
		WroteRequest:         func(httptrace.WroteRequestInfo) { at(&wrote, false) },
		GotFirstResponseByte: func() { at(&firstByte, true) },
		GotConn: func(info httptrace.GotConnInfo) {
			mu.Lock()
			defer mu.Unlock()
			tm.Reused = info.Reused
			if info.Conn != nil {
				tm.RemoteAddr = info.Conn.RemoteAddr().String()
			}
		},
	}
	phases := func() {
		mu.Lock()
		defer mu.Unlock()
		tm.DNSMs, tm.ConnectMs, tm.TLSMs, tm.TTFBMs = ms(dnsStart, dnsDone), ms(connStart, connDone), ms(tlsStart, tlsDone), ms(wrote, firstByte)
	}

	timeoutDur := time.Duration(opts.TimeoutMs) * time.Millisecond
	if (r.Kind == classify.KindScrape || r.Kind == classify.KindPDF) && timeoutDur < 95*time.Second {
		if u, uErr := url.Parse(r.URL); uErr == nil && strings.HasSuffix(strings.ToLower(u.Path), ".pdf") {
			timeoutDur = 95 * time.Second
		}
	}
	actx, cancel := context.WithTimeout(httptrace.WithClientTrace(ctx, trace), max(timeoutDur, siteDocTimeoutFor(ctx, r)))
	defer cancel()
	// A site feed gets the longer deadline only once it is known to be over the byte cap. Until then the normal
	// timeout applies, so a slow origin still fails over as quickly as before.
	*headAfter = timeoutDur
	headTimer := time.AfterFunc(timeoutDur, func() {
		headFired.Store(true)
		cancel()
	})
	defer headTimer.Stop()

	method := http.MethodGet
	var reqBodyReader io.Reader
	if strings.EqualFold(strings.TrimSpace(r.Method), http.MethodPost) {
		method = http.MethodPost
		reqBodyReader = strings.NewReader(r.RequestBody)
	}
	req, err := http.NewRequestWithContext(actx, method, r.URL, reqBodyReader)
	if err != nil {
		return 0, nil, nil, false, opts.MaxBytes, nil, tm, false, err
	}
	effUA := ResolveEffectiveUserAgent(r.UserAgentProfile, hostOf(r.URL), c.userAgent)
	req.Header.Set("User-Agent", effUA)
	req.Header.Set("Accept", accept)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	if method == http.MethodPost {
		ct := strings.TrimSpace(r.ContentType)
		if ct == "" {
			ct = "application/json"
		}
		req.Header.Set("Content-Type", ct)
	}
	for k, v := range r.Headers {
		req.Header.Set(strings.TrimSpace(k), v)
	}
	if r.IfNoneMatch != "" {
		req.Header.Set("If-None-Match", r.IfNoneMatch)
	}
	if r.IfModifiedSince != "" {
		req.Header.Set("If-Modified-Since", r.IfModifiedSince)
	}
	var botSigned bool
	if c.botSigner != nil {
		if signErr := c.botSigner.SignRequest(req, c.Now()); signErr == nil {
			botSigned = true
		}
	}

	resp, err := c.client.Do(req)
	if err != nil {
		phases()
		return 0, nil, nil, false, opts.MaxBytes, nil, tm, botSigned, err
	}
	defer resp.Body.Close()
	tm.Proto = resp.Proto

	// Stream PDFs up to 256 MiB directly to an ephemeral `/tmp` file when extracting Markdown/text (`KindScrape` / `KindPDF`),
	// avoiding 100+ MiB heap spikes on service manuals while seeking the PDF `xref` trailer on disk via Poppler `pdftotext`.
	canStreamPDF := (r.Kind == classify.KindScrape || r.Kind == classify.KindPDF) &&
		!hasFormat(r.Formats, "base64") &&
		resp.StatusCode >= 200 && resp.StatusCode <= 299 &&
		resp.Header.Get("cf-mitigated") == ""

	var prefix []byte
	if canStreamPDF {
		var pErr error
		prefix, pErr = io.ReadAll(io.LimitReader(resp.Body, 1024))
		if pErr != nil {
			phases()
			return 0, nil, nil, false, opts.MaxBytes, nil, tm, botSigned, pErr
		}
		ctLower := strings.ToLower(resp.Header.Get("content-type"))
		if strings.Contains(ctLower, "application/pdf") || extract.IsPDFBytes(prefix) {
			pdfMax := resolveMaxStreamingPDFBytes(opts)
			if cl := resp.ContentLength; cl > int64(pdfMax) {
				phases()
				return resp.StatusCode, resp.Header, nil, true, pdfMax, nil, tm, botSigned, nil
			}
			if tmpFile, tmpErr := os.CreateTemp("", "edgefetch-pdf-*.pdf"); tmpErr == nil {
				tmpPath := tmpFile.Name()
				defer func() {
					_ = tmpFile.Close()
					_ = os.Remove(tmpPath)
				}()
				hasher := sha256.New()
				mw := io.MultiWriter(tmpFile, hasher)
				var totalWritten int64
				if len(prefix) > 0 {
					n, wErr := mw.Write(prefix)
					totalWritten += int64(n)
					if wErr != nil {
						phases()
						return 0, nil, nil, false, pdfMax, nil, tm, botSigned, wErr
					}
				}
				remLimit := int64(pdfMax) - totalWritten + 1
				if remLimit < 1 {
					remLimit = 1
				}
				copyBuf := make([]byte, 32*1024)
				copied, cErr := io.CopyBuffer(mw, io.LimitReader(resp.Body, remLimit), copyBuf)
				totalWritten += copied
				phases()
				if cErr != nil {
					return 0, nil, nil, false, pdfMax, nil, tm, botSigned, cErr
				}
				if totalWritten > int64(pdfMax) {
					return resp.StatusCode, resp.Header, nil, true, pdfMax, nil, tm, botSigned, nil
				}
				_ = tmpFile.Close()
				sum := hasher.Sum(nil)
				txt, usedPoppler, extErr := extract.ExtractPDFFileText(actx, tmpPath, r.MaxPages)
				return resp.StatusCode, resp.Header, nil, false, pdfMax, &streamedPDFResult{
					rawBytes:    int(totalWritten),
					sha256Hex:   hex.EncodeToString(sum),
					text:        txt,
					usedPoppler: usedPoppler,
					err:         extErr,
				}, tm, botSigned, nil
			}
		}
	}

	effMaxBytes := opts.MaxBytes
	if r.MaxBytes >= 1024 && r.MaxBytes < effMaxBytes {
		effMaxBytes = r.MaxBytes
	}

	// Read `effMaxBytes + 1` bytes so normal responses hit `EOF` cleanly (returning the HTTP/2 or keep-alive socket to the
	// pool for reuse) while oversized streams are detected and cut off without unbounded memory allocation.
	remBytes := int64(effMaxBytes) - int64(len(prefix)) + 1
	if remBytes < 1 {
		remBytes = 1
	}
	tail, err := io.ReadAll(io.LimitReader(resp.Body, remBytes))
	phases()
	if err != nil {
		return 0, nil, nil, false, effMaxBytes, nil, tm, botSigned, err
	}
	limited := tail
	if len(prefix) > 0 {
		limited = make([]byte, 0, len(prefix)+len(tail))
		limited = append(limited, prefix...)
		limited = append(limited, tail...)
	}
	truncated := len(limited) > effMaxBytes
	if truncated {
		store := setStoreFor(ctx, r)
		if (wantsSiteDoc(r, resp, limited) || (store != nil && wantsLargeText(r, resp, limited))) && headTimer.Stop() {
			sp, spErr := spoolLargeBody(r, resp, limited, store)
			if spErr != nil {
				return 0, nil, nil, false, effMaxBytes, nil, tm, botSigned, spErr
			}
			if sp != nil {
				return resp.StatusCode, resp.Header, nil, false, effMaxBytes, &streamedPDFResult{spooled: sp}, tm, botSigned, nil
			}
		}
	}
	if truncated {
		limited = limited[:effMaxBytes]
	}
	return resp.StatusCode, resp.Header, limited, truncated, effMaxBytes, nil, tm, botSigned, nil
}

func parseRobotsCacheTTL(header http.Header) time.Duration {
	const (
		minTTL  = 60 * time.Second
		maxSecs = int64(politeness.RobotsCacheTTL / time.Second)
	)
	for _, rawVal := range header.Values("Cache-Control") {
		for _, dir := range strings.Split(rawVal, ",") {
			k, v, ok := strings.Cut(dir, "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(k), "max-age") {
				continue
			}
			v = strings.TrimSpace(v)
			if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
				v = strings.TrimSpace(v[1 : len(v)-1])
			}
			if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
				if secs < int64(minTTL/time.Second) {
					return minTTL
				}
				if secs >= maxSecs {
					return politeness.RobotsCacheTTL
				}
				return time.Duration(secs) * time.Second
			} else if errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(v, "-") {
				return politeness.RobotsCacheTTL
			}
		}
	}
	return politeness.RobotsCacheTTL
}

type robotsCheckResult struct {
	allowed     bool
	distressed  bool
	dnsNotFound bool
	ssrfBlocked bool
	fetched     bool
	reason      string
}

func (c *Crawler) checkRobots(ctx context.Context, hs *politeness.HostState, rawURL string) (allowed, distressed, fetched bool, reason string) {
	r := c.checkRobotsDetailed(ctx, hs, rawURL, c.userAgent)
	return r.allowed, r.distressed, r.fetched, r.reason
}

func (c *Crawler) checkRobotsDetailed(ctx context.Context, hs *politeness.HostState, rawURL, userAgent string) robotsCheckResult {
	u, err := url.Parse(rawURL)
	if err != nil {
		return robotsCheckResult{reason: RedactEmbeddedURLs(err.Error())}
	}
	now := c.Now()
	entry := hs.CachedRobots(now)
	fetched := false
	if entry == nil {
		if ctx.Err() != nil {
			return robotsCheckResult{
				distressed: true,
				reason:     "robots_unreachable: caller context cancelled before /robots.txt fetch: " + RedactEmbeddedURLs(ctx.Err().Error()),
			}
		}
		var pause time.Duration
		entry, pause = c.fetchRobotsWithUA(ctx, u, userAgent)
		hs.SetRobots(c.Now(), entry, pause)
		fetched = true
	}
	if entry.DNSNotFound {
		return robotsCheckResult{
			dnsNotFound: true,
			fetched:     fetched,
			reason:      "domain does not exist (DNS NXDOMAIN)",
		}
	}
	if entry.SSRFBlocked {
		return robotsCheckResult{
			ssrfBlocked: true,
			fetched:     fetched,
			reason:      "blocked by SSRF policy: non-public target address",
		}
	}
	if entry.Distressed {
		msg := entry.Reason
		if msg == "" {
			msg = "robots_unreachable: robots.txt unreachable (disallow assumed per RFC 9309)"
		} else if !strings.HasPrefix(msg, "robots_unreachable: ") {
			msg = "robots_unreachable: " + msg
		}
		return robotsCheckResult{
			distressed: true,
			fetched:    fetched,
			reason:     RedactEmbeddedURLs(msg),
		}
	}
	if !entry.Allowed(u.RequestURI()) {
		if entry.ContentSignalBlocked() {
			return robotsCheckResult{
				fetched: fetched,
				reason:  "disallowed by /robots.txt Content-Signal: ai-input=no",
			}
		}
		return robotsCheckResult{
			fetched: fetched,
			reason:  "robots.txt disallowed " + u.Path,
		}
	}
	return robotsCheckResult{allowed: true, fetched: fetched}
}

// robotsOriginURL is the canonical `scheme://host/robots.txt` key a cached robots response answers for.
func robotsOriginURL(u *url.URL) string {
	return (&url.URL{Scheme: strings.ToLower(u.Scheme), Host: strings.ToLower(u.Host), Path: "/robots.txt"}).String()
}

// robotsCacheHit answers an explicit `/robots.txt` request from the robots response the crawler already holds for the
// host (fetched for its own RFC 9309 check). Only plain, unconditional GETs of exactly `/robots.txt` with no custom
// headers, formats, or render/interact options qualify; anything else falls through to a normal (paced) fetch.
func robotsCacheHit(r Request, cur *url.URL, entry *politeness.RobotsEntry, opts Options, elapsed time.Duration) (Result, bool) {
	if entry == nil || entry.Distressed || entry.RawFromURL == "" || entry.RawStatus == 0 {
		return Result{}, false
	}
	if cur == nil || cur.Path != "/robots.txt" || cur.RawQuery != "" || cur.User != nil || robotsOriginURL(cur) != entry.RawFromURL {
		return Result{}, false
	}
	if (r.Method != "" && !strings.EqualFold(r.Method, http.MethodGet)) || r.RequestBody != "" || len(r.Headers) > 0 ||
		r.IfNoneMatch != "" || r.IfModifiedSince != "" || len(r.Formats) > 0 || r.Interact != nil ||
		(r.RenderMode != "" && !strings.EqualFold(r.RenderMode, "off")) {
		return Result{}, false
	}
	if r.Kind != classify.KindText && !r.KindAuto {
		return Result{}, false
	}
	body := []byte(entry.RawBody)
	if (opts.MaxBytes > 0 && len(body) > opts.MaxBytes) || (r.MaxBytes > 0 && len(body) > r.MaxBytes) {
		return Result{}, false
	}
	header := map[string][]string{"Content-Type": {"text/plain; charset=utf-8"}}
	res := Result{
		ID:            r.ID,
		URL:           r.URL,
		Kind:          r.Kind,
		Status:        entry.RawStatus,
		ContentSource: "robots-cache",
		Bytes:         len(body),
		DurationMs:    elapsed.Milliseconds(),
	}
	if entry.RawFinalURL != "" && entry.RawFinalURL != entry.RawFromURL {
		res.FinalURL = entry.RawFinalURL
	}
	if entry.RawStatus >= 200 && entry.RawStatus < 300 {
		res.ContentType = header["Content-Type"][0]
	}
	res.Outcome, res.Problem = classify.ClassifyAuto(r.Kind, r.KindAuto, entry.RawStatus, header, body)
	if opts.IncludeBody && len(body) > 0 {
		res.Body = entry.RawBody
		res.BodyEncoding = "utf-8"
	}
	return res, true
}

// fetchRobots implements RFC 9309 §2.3.1 & §2.4 (following up to MaxRedirects = 5 validated redirects):
//   - 3xx (up to 5 consecutive public redirects): validate Location via `c.allow` and follow; > 5 valid redirects -> unavailable (allow all).
//   - 2xx: parse rules and cache for Cache-Control max-age clamped to [60s, RobotsCacheTTL (24h)].
//   - 4xx except 429 (e.g. 404, 403, 410): "unavailable" -> allow all for clamped Cache-Control max-age / RobotsCacheTTL (24h).
//   - NXDOMAIN (`IsNotFound` / `"no such host"` without timeout): `DNSNotFound: true` -> `"dns_not_found"` (never `robots_unreachable`).
//   - Network/timeout error, SSRF redirect failure, body read error, 429, or 5xx: "unreachable" -> disallow all for RobotsDistressTTL (60s).
func (c *Crawler) fetchRobots(ctx context.Context, target *url.URL) (*politeness.RobotsEntry, time.Duration) {
	return c.fetchRobotsWithUA(ctx, target, c.userAgent)
}

func (c *Crawler) fetchRobotsWithUA(ctx context.Context, target *url.URL, userAgent string) (*politeness.RobotsEntry, time.Duration) {
	if strings.TrimSpace(userAgent) == "" {
		userAgent = c.userAgent
	}
	if ctx.Err() != nil {
		return &politeness.RobotsEntry{
			Distressed: true,
			Reason:     "robots_unreachable: caller context cancelled: " + RedactEmbeddedURLs(ctx.Err().Error()),
			ExpiresAt:  c.Now().Add(politeness.RobotsDistressTTL),
		}, 0
	}
	robTimeout := politeness.RobotsTimeout
	if robTimeout <= 0 || robTimeout > politeness.MaxRobotsFetchTimeout {
		robTimeout = politeness.MaxRobotsFetchTimeout
	}
	robotsCtx, cancelAll := context.WithTimeout(context.WithoutCancel(ctx), robTimeout)
	defer cancelAll()
	curURL := &url.URL{Scheme: target.Scheme, Host: target.Host, Path: "/robots.txt"}
	visited := map[string]bool{curURL.String(): true}

	for hop := 0; hop <= MaxRedirects; hop++ {
		if c.allow != nil {
			if err := c.allow(curURL); err != nil {
				return &politeness.RobotsEntry{
					Distressed: true,
					Reason:     "robots_unreachable: robots.txt disallowed redirect target: " + RedactEmbeddedURLs(err.Error()),
					ExpiresAt:  c.Now().Add(politeness.RobotsDistressTTL),
				}, politeness.DefaultThrottlePause
			}
		}

		var resp *http.Response
		var err error
		for robAttempt := 0; robAttempt < 2; robAttempt++ {
			req, reqErr := http.NewRequestWithContext(robotsCtx, http.MethodGet, curURL.String(), nil)
			if reqErr != nil {
				return &politeness.RobotsEntry{
					Distressed: true,
					Reason:     "robots_unreachable: robots.txt request invalid: " + RedactEmbeddedURLs(reqErr.Error()),
					ExpiresAt:  c.Now().Add(politeness.RobotsDistressTTL),
				}, politeness.DefaultThrottlePause
			}
			req.Header.Set("User-Agent", userAgent)
			req.Header.Set("Accept", "text/plain,*/*;q=0.8")
			if c.botSigner != nil {
				_ = c.botSigner.SignRequest(req, c.Now())
			}

			resp, err = c.client.Do(req)
			if err == nil {
				break
			}
			isTimeout := errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "timeout")
			if robotsCtx.Err() != nil || isTimeout || isPermanentFetchError(err) {
				break
			}
		}
		if err != nil {
			if hop == 0 && isDNSNotFoundError(err) {
				return &politeness.RobotsEntry{
					Distressed:  true,
					DNSNotFound: true,
					Reason:      "domain does not exist (DNS NXDOMAIN)",
					ExpiresAt:   c.Now().Add(politeness.RobotsDistressTTL),
				}, 0
			}
			if hop == 0 && isSSRFBlockError(err) {
				return &politeness.RobotsEntry{
					Distressed:  true,
					SSRFBlocked: true,
					Reason:      "blocked by SSRF policy: non-public target address",
					ExpiresAt:   c.Now().Add(politeness.RobotsDistressTTL),
				}, 0
			}
			prefixMsg := "robots_unreachable: robots.txt unreachable (disallow assumed per RFC 9309): "
			if errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "timeout") {
				prefixMsg = "robots_unreachable: timed out fetching /robots.txt (disallow assumed per RFC 9309): "
			}
			return &politeness.RobotsEntry{
				Distressed: true,
				Reason:     prefixMsg + RedactEmbeddedURLs(err.Error()),
				ExpiresAt:  c.Now().Add(politeness.RobotsDistressTTL),
			}, politeness.DefaultThrottlePause
		}

		now := c.Now()
		if isRedirectStatus(resp.StatusCode) {
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if loc == "" {
				return &politeness.RobotsEntry{
					Distressed: true,
					Reason:     fmt.Sprintf("robots_unreachable: robots.txt redirect HTTP %d missing Location", resp.StatusCode),
					ExpiresAt:  now.Add(politeness.RobotsDistressTTL),
				}, politeness.DefaultThrottlePause
			}
			locURL, parseErr := url.Parse(loc)
			if parseErr != nil {
				return &politeness.RobotsEntry{
					Distressed: true,
					Reason:     "robots_unreachable: robots.txt invalid redirect Location: " + RedactEmbeddedURLs(parseErr.Error()),
					ExpiresAt:  now.Add(politeness.RobotsDistressTTL),
				}, politeness.DefaultThrottlePause
			}
			nextURL := curURL.ResolveReference(locURL)
			if upgraded := sameHostHTTPSUpgrade(curURL, nextURL); upgraded != nil {
				// The file is asked for over HTTPS instead; nothing is ever sent in clear text. A site that answers the
				// upgraded address with the same redirect has no HTTPS copy, and that is not the same as having no rules.
				if visited[upgraded.String()] {
					return &politeness.RobotsEntry{
						Distressed: true,
						Reason:     robotsDowngradeReason,
						ExpiresAt:  now.Add(politeness.RobotsDistressTTL),
					}, politeness.DefaultThrottlePause
				}
				nextURL = upgraded
			}
			visited[nextURL.String()] = true
			if c.allow != nil {
				if err := c.allow(nextURL); err != nil {
					reason := "robots_unreachable: robots.txt disallowed redirect target: " + RedactEmbeddedURLs(err.Error())
					if isSchemeDowngradeRedirect(curURL.String(), 1, nextURL, c.allow) {
						reason = robotsDowngradeReason
					}
					return &politeness.RobotsEntry{
						Distressed: true,
						Reason:     reason,
						ExpiresAt:  now.Add(politeness.RobotsDistressTTL),
					}, politeness.DefaultThrottlePause
				}
			}
			if hop == MaxRedirects {
				// RFC 9309 §2.3.1.2: > 5 consecutive valid redirects -> treat /robots.txt as unavailable (allow all).
				return &politeness.RobotsEntry{ExpiresAt: now.Add(politeness.RobotsCacheTTL)}, 0
			}
			curURL = nextURL
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			pause := politeness.ParseRetryAfter(resp.Header.Get("Retry-After"), now)
			if pause < politeness.DefaultThrottlePause {
				pause = politeness.DefaultThrottlePause
			}
			_ = resp.Body.Close()
			return &politeness.RobotsEntry{
				Distressed: true,
				Reason:     fmt.Sprintf("robots_unreachable: /robots.txt returned HTTP %d (disallow assumed per RFC 9309)", resp.StatusCode),
				ExpiresAt:  now.Add(politeness.RobotsDistressTTL),
			}, pause
		}
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			ttl := parseRobotsCacheTTL(resp.Header)
			_ = resp.Body.Close()
			return &politeness.RobotsEntry{
				ExpiresAt:   now.Add(ttl),
				RawFromURL:  robotsOriginURL(target),
				RawFinalURL: curURL.String(),
				RawStatus:   resp.StatusCode,
			}, 0
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			_ = resp.Body.Close()
			return &politeness.RobotsEntry{
				Distressed: true,
				Reason:     fmt.Sprintf("robots_unreachable: /robots.txt returned unexpected HTTP %d", resp.StatusCode),
				ExpiresAt:  now.Add(politeness.RobotsDistressTTL),
			}, politeness.DefaultThrottlePause
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, politeness.RobotsMaxBytes+1))
		_ = resp.Body.Close()
		if err != nil {
			return &politeness.RobotsEntry{
				Distressed: true,
				Reason:     "robots_unreachable: /robots.txt read failed (disallow assumed per RFC 9309): " + RedactEmbeddedURLs(err.Error()),
				ExpiresAt:  now.Add(politeness.RobotsDistressTTL),
			}, politeness.DefaultThrottlePause
		}
		if len(raw) > politeness.RobotsMaxBytes {
			raw = raw[:politeness.RobotsMaxBytes]
			if nl := strings.LastIndexAny(string(raw), "\r\n\u0085\u2028\u2029"); nl >= 0 {
				raw = raw[:nl]
			} else {
				raw = nil
			}
		}

		ttl := parseRobotsCacheTTL(resp.Header)
		uaProduct := strings.ToLower(userAgent)
		if slash := strings.IndexByte(uaProduct, '/'); slash > 0 {
			uaProduct = uaProduct[:slash]
		}
		entry := politeness.ParseRobotsTxt(string(raw), uaProduct, now.Add(ttl))
		if len(raw) <= politeness.RobotsRawCacheMaxBytes && utf8.Valid(raw) {
			entry.RawFromURL = robotsOriginURL(target)
			entry.RawFinalURL = curURL.String()
			entry.RawStatus = resp.StatusCode
			entry.RawBody = string(raw)
		}
		return entry, 0
	}

	return &politeness.RobotsEntry{ExpiresAt: c.Now().Add(politeness.RobotsCacheTTL)}, 0
}

// Summary aggregates outcome and status-code histograms across a `FetchReply`.
type Summary struct {
	Total     int            `json:"total"`
	ByOutcome map[string]int `json:"byOutcome"`
	ByStatus  map[string]int `json:"byStatus"`
}

// Summarize computes `Summary` counts over `results`.
func Summarize(results []Result) Summary {
	s := Summary{
		Total:     len(results),
		ByOutcome: make(map[string]int),
		ByStatus:  make(map[string]int),
	}
	for _, r := range results {
		s.ByOutcome[string(r.Outcome)]++
		s.ByStatus[fmt.Sprintf("%d", r.Status)]++
	}
	return s
}

// sameOriginURL reports whether two URLs share scheme, host and effective port.
func sameOriginURL(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil || !strings.EqualFold(ua.Scheme, ub.Scheme) || !strings.EqualFold(ua.Hostname(), ub.Hostname()) {
		return false
	}
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if strings.EqualFold(u.Scheme, "http") {
			return "80"
		}
		return "443"
	}
	return port(ua) == port(ub)
}
