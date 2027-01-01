package browser

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// ErrChallengeDetected is returned when a rendered DOM contains a CAPTCHA or anti-bot challenge;
// EdgeFetch halts immediately and never attempts to solve, click through, or wait out challenges.
var ErrChallengeDetected = errors.New("anti-bot challenge detected in rendered DOM")

// ErrSessionPoolFull is returned when a kept interact session cannot be opened: the pool is full and the caller has no
// idle session of its own to give up.
var ErrSessionPoolFull = errors.New("browser session pool is full")

const (
	defaultRenderSettleMs      = 900
	maxRenderSettleMs          = 15_000
	sessionIdleTTL             = 3 * time.Minute
	browserIdleTTL             = 3 * time.Minute
	maxActiveSessions          = 8
	maxPerOwnerSessions        = 4
	maxRenderedDOMChars        = 16 << 20 // 16 MiB cap in JS prevents >24 MiB CDP frames from dropping shared connection
	maxSessionFrameEntries     = 256      // hard cap on per-session frame maps (frameOrigins, childFrames, frameTainted)
	maxSessionNetEntries       = 512      // hard cap on per-session network/request provenance maps
	maxCapturedJSONResponses   = 6        // max same-origin 200 OK JSON XHR/Fetch payloads harvested per render
	maxSingleCapturedJSONBytes = 256 << 10
	maxTotalCapturedJSONBytes  = 512 << 10
	maxTrackedJSONCandidates   = 64
	maxScreenshotWidth         = 8192
	maxScreenshotHeight        = 16384
	maxScreenshotArea          = 16_777_216 // 4096 * 4096 device pixels ceiling for full-page & viewport captures

	// MaxInteractActions bounds the number of browser actions executed in a single Task / /v1/interact turn.
	MaxInteractActions = 50
	// MaxActionScreenshots bounds the number of per-action screenshots retained in a single Task/Interact response.
	MaxActionScreenshots = 16
	// MaxSingleActionScreenshotChars bounds a single base64-encoded action screenshot (4 MiB chars, ~3 MiB raw image).
	MaxSingleActionScreenshotChars = 4 << 20
	// MaxTotalActionScreenshotsChars bounds cumulative base64-encoded action screenshots across a single Task/Interact response (8 MiB chars).
	MaxTotalActionScreenshotsChars = 8 << 20
	// MaxActionScrapes bounds the number of mid-sequence `{ "type": "scrape" }` DOM snapshots per Task.
	MaxActionScrapes = 8
	// MaxTotalActionScrapesBytes bounds cumulative HTML bytes across `actionScrapes` per Task (8 MiB).
	MaxTotalActionScrapesBytes = 8 << 20
	// MaxSingleActionJSReturnBytes bounds a single serialized `executeJavascript` return payload (256 KiB).
	MaxSingleActionJSReturnBytes = 256 << 10
	// MaxTotalActionJSReturnBytes bounds cumulative serialized `executeJavascript` return payloads per Task (2 MiB).
	MaxTotalActionJSReturnBytes = 2 << 20
)

var (
	idleReaperInterval       = 30 * time.Second
	navLoadTimeout           = 15 * time.Second
	actionNavWatchWindow     = 400 * time.Millisecond
	actionNavLoadTimeout     = 10 * time.Second
	enterSubmitFallbackDelay = 50 * time.Millisecond
	staleInFlightTTL         = 8 * time.Second
	minIdleBudget            = 3500 * time.Millisecond
	readProcFile             = os.ReadFile
)

// Task describes a browser render or interaction request.
type Task struct {
	URL                      string
	UserAgent                string
	AcceptLanguage           string
	Headers                  map[string]string
	Mobile                   bool
	ViewportWidth            int
	ViewportHeight           int
	WaitForMs                int
	WaitSelector             string
	Screenshot               bool
	ScreenshotFullPage       bool
	ScreenshotQuality        int
	BlockTrackers            *bool // nil defaults to true when a tracker list is loaded on Renderer; false disables for this Task
	Actions                  []InteractAction
	SessionID                string // Optional existing session to resume
	OwnerKey                 string // Optional caller/principal key scoping kept-session reuse
	QuotaKey                 string // Optional user that the per-owner limit on kept sessions counts; OwnerKey when empty
	KeepSession              bool   // Retain tab open for follow-up `interact` calls
	CloseSession             bool   // Close `SessionID` immediately after or without running actions
	IncludeActionScreenshots bool   // Forward action screenshots explicitly requested via screenshot actions or actions[].screenshot:true
}

// Output holds the rendered DOM, HTTP metadata, screenshot, action outputs, and optional session handle.
type Output struct {
	Status            int
	Headers           http.Header
	FinalURL          string
	HTML              string
	ScreenshotBase64  string
	ActionScreenshots []string
	ActionScrapes     []ActionScrapeSnapshot
	JavascriptReturns []ActionJSReturn
	ActionResults     []ActionResult
	CapturedJSON      []CapturedJSONResponse
	PDFBase64         string
	SessionID         string
	BlockedTrackers   int
}

// Renderer manages a shared headless Chromium process + SSRF-safe loopback CONNECT proxy.
type Renderer struct {
	chromeBin   string
	allow       func(*url.URL) error
	CheckRobots func(ctx context.Context, rawURL string) error
	userAgent   string
	log         *slog.Logger
	// botSigner signs Document requests (Web Bot Auth); see botsign.go.
	botSigner atomic.Pointer[botauth.Signer]
	// consentDismiss closes cookie consent banners with their reject control after load (EDGEFETCH_CONSENT_BANNERS).
	consentDismiss    bool
	sem               chan struct{}
	requireSandbox    bool
	allowNoSandbox    bool
	disableInteractJS atomic.Bool

	// remoteWS is the DevTools address of a browser this process did not start.
	remoteWS   string
	proxyDial  func(ctx context.Context, network, addr string) (net.Conn, error)
	extraFlags []string

	probeOnce        sync.Once
	mu               sync.Mutex
	proxy            *SSRFProxy
	cmd              *exec.Cmd
	userDataDir      string
	cdp              *cdpConn
	sessions         map[string]*retainedSession
	activeByTarget   map[string]*retainedSession
	activeRuns       int
	taintedByHeaders bool
	sandboxFallback  bool
	disabledByPolicy bool
	sandboxState     string
	browserVersion   string
	lastUsedAt       time.Time
	closed           bool
	otelExp          *otel.Exporter

	trackerSnap atomic.Pointer[trackerSnapshot]
}

// NewRenderer constructs a Renderer bounded to `maxConcurrent` simultaneous tabs (default 2).
func NewRenderer(chromeBin string, allow func(*url.URL) error, userAgent string, maxConcurrent int, log *slog.Logger) *Renderer {
	if maxConcurrent <= 0 {
		maxConcurrent = 2
	}
	if maxConcurrent > 4 {
		maxConcurrent = 4
	}
	if chromeBin == "" {
		chromeBin = FindChromeBinary()
	}
	initialSandbox := ""
	if chromeBin != "" {
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			initialSandbox = "on"
		} else {
			initialSandbox = "unknown"
		}
	}
	r := &Renderer{
		chromeBin:      chromeBin,
		allow:          allow,
		userAgent:      userAgent,
		log:            log,
		sem:            make(chan struct{}, maxConcurrent),
		requireSandbox: isSandboxRequiredByEnv(),
		allowNoSandbox: isNoSandboxAllowedByEnv(),
		consentDismiss: consentModeFromEnv(),
		sessions:       make(map[string]*retainedSession),
		activeByTarget: make(map[string]*retainedSession),
		sandboxState:   initialSandbox,
	}
	r.disableInteractJS.Store(isDisableInteractJSByEnv())
	return r
}

// NewRemoteRenderer drives a browser that is already running, at its DevTools WebSocket address.
func NewRemoteRenderer(wsURL string, allow func(*url.URL) error, userAgent string) *Renderer {
	r := NewRenderer("", allow, userAgent, 2, nil)
	r.remoteWS = wsURL
	return r
}

// Available reports whether a headless browser binary (or a remote one) is available and permitted by sandbox policy.
func (r *Renderer) Available() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	disabled := r.disabledByPolicy
	r.mu.Unlock()
	return !disabled && (r.chromeBin != "" || r.remoteWS != "")
}

// SetUpstreamDial routes the loopback CONNECT proxy's upstream TCP dials through fn instead of the default direct
// dialer guarded by `politeness.RejectNonPublicPeer`. fn MUST enforce an equivalent public-peer policy itself (for
// example `socks5.Dialer`, which checks every target before it reaches the SOCKS proxy). Nil restores the default.
// It takes effect the next time Chromium is launched.
func (r *Renderer) SetUpstreamDial(fn func(ctx context.Context, network, addr string) (net.Conn, error)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.proxyDial = fn
	r.mu.Unlock()
}

// SetAllowNoSandbox configures whether Chromium may fall back to `--no-sandbox` when the host OS or
// Home Assistant OS AppArmor/seccomp profile blocks unprivileged user namespaces (`CLONE_NEWUSER`).
// Ignored when EDGEFETCH_REQUIRE_BROWSER_SANDBOX is set.
func (r *Renderer) SetAllowNoSandbox(allow bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.allowNoSandbox = allow || isNoSandboxAllowedByEnv()
	if r.allowNoSandbox && !r.requireSandbox {
		r.disabledByPolicy = false
	}
	r.mu.Unlock()
}

// SetDisableInteractJS disables the browser interact executeJavascript action when true.
func (r *Renderer) SetDisableInteractJS(disable bool) {
	if r == nil {
		return
	}
	r.disableInteractJS.Store(disable || isDisableInteractJSByEnv())
}

// SetOtelExporter attaches an optional non-blocking OpenTelemetry OTLP/HTTP span exporter.
func (r *Renderer) SetOtelExporter(exp *otel.Exporter) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.otelExp = exp
	r.mu.Unlock()
}

func (r *Renderer) otelExporter() *otel.Exporter {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	exp := r.otelExp
	r.mu.Unlock()
	return exp
}

// BrowserInfo returns the detected Chromium product version and OS process sandbox state ("on", "off", or "unknown").
func (r *Renderer) BrowserInfo() (version string, sandbox string) {
	if r == nil {
		return "", ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.browserVersion, r.sandboxState
}

// BrowserConfinement returns the runtime-measured host/container confinement summary when Chromium runs without its
// inner OS sandbox ("off"), and "" otherwise.
func (r *Renderer) BrowserConfinement() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	sb := r.sandboxState
	r.mu.Unlock()
	if sb != "off" {
		return ""
	}
	return MeasureLinuxBrowserConfinement()
}

// Close terminates any active Chromium subprocess, loopback SSRF proxy, and temporary profile directory.
func (r *Renderer) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	r.shutdownLocked()
	return nil
}
