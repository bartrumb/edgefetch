package hub

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/fleet"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubauth"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubstore"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/ws"
)

const (
	maxAgentFrameBytes    = 1 << 20  // 1 MiB WebSocket control frame cap
	maxGzipReplyBytes     = 20 << 20 // 20 MiB compressed reply cap
	maxDecodedReplyBytes  = 32 << 20 // 32 MiB uncompressed reply cap
	maxArtifactStoreBytes = 64 << 20 // 64 MiB bounded in-memory artifact ring
	defaultCooldownDur    = 15 * time.Second
	stickyAffinityTTL     = 10 * time.Minute
	maxConcurrentCalls    = 8
	maxJobArtifactUploads = 32
)

var (
	reSiteID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	reJobID  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	reSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// scrapePayload aliases ScrapeRequest for backward test compatibility.
type scrapePayload = ScrapeRequest

// Config configures a self-hosted Go Hub controller instance.
type Config struct {
	CallerToken         string
	McpToken            string
	AgentToken          string
	AgentTokens         map[string]string
	PeerURLs            []string
	PeerToken           string
	PeerHTTPClient      *http.Client
	OperatorClient      *http.Client
	FallbackCrawler     *crawl.Crawler
	BotSigner           *botauth.Signer
	BotPublicJWKs       []botauth.PublicJWK
	BotContactURL       string
	UserAgent           string
	AllowedLoopbackPort string
	MaxConcurrentCalls  int
	Allow               func(*url.URL) error
	Logger              *slog.Logger
	DispatchTimeout     time.Duration
	MaxArtifactMemory   int
	OtelExporter        *otel.Exporter
	DataDir             string
	// NoLocalCollections keeps no collection index. A node sets it when it answers requests the Cloudflare hub
	// forwards: collections live on that hub, so search uses only the web providers configured here.
	NoLocalCollections bool
	SessionSecret      string
	VaultMasterKey     string
	PublicOrigin       string
	TrustProxy         bool
	TrustFly           bool
	DisableOAuth       bool
	DisableUpdateCheck bool
	RobotsBypassHosts  []string
	RedirectAllowlist  []string
	GitHub             hubauth.GitHubConfig
	Getenv             func(string) string
}

type agentSession struct {
	siteID       string
	arch         string
	version      string
	publicIP     string
	capabilities []string
	connectedAt  time.Time
	conn         *websocket.Conn

	mu sync.Mutex
	// maxJobs is the announced job capacity, clamped; nodes that announce none (and browser nodes) get 1.
	maxJobs   int
	running   []*agent.JobShape
	lastJobAt time.Time
	jobsOK    int64
	jobsErr   int64
	replaced  bool
}

func (s *agentSession) hasCapability(want string) bool {
	for _, c := range s.capabilities {
		if strings.EqualFold(strings.TrimSpace(c), want) {
			return true
		}
	}
	return false
}

// jobShape is job as this node would run it: without a browser no job can turn into a render. Call with s.mu held.
func (s *agentSession) jobShape(job agent.JobShape) agent.JobShape {
	job.MayRender = job.MayRender && s.hasCapability("browser-v1")
	return job
}

// canStart reports whether job may run on this node right now. Call with s.mu held.
func (s *agentSession) canStart(job agent.JobShape) bool {
	running := make([]agent.JobShape, 0, len(s.running))
	for _, r := range s.running {
		running = append(running, *r)
	}
	return s.jobShape(job).CanJoin(running, agent.ClampMaxJobs(s.maxJobs))
}

// load is the used share of the node's job slots. Call with s.mu held.
func (s *agentSession) load() float64 {
	return float64(len(s.running)) / float64(agent.ClampMaxJobs(s.maxJobs))
}

// release frees a slot that pickAgent claimed. Releasing it twice is harmless.
func (s *agentSession) release(slot *agent.JobShape) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = slices.DeleteFunc(s.running, func(r *agent.JobShape) bool { return r == slot })
}

type pendingJob struct {
	jobID         string
	jobNonce      string
	siteID        string
	session       *agentSession
	slot          *agent.JobShape // the node slot this job holds
	requests      []crawl.Request
	replyClaimed  bool
	uploading     bool
	uploadsCount  int
	uploadedBlobs map[string]bool
	sets          *jobSets // nil when the job may not store artifact sets
	doneCh        chan jobOutcome
	createdAt     time.Time
}

type jobOutcome struct {
	reply crawl.FetchReply
	raw   string
	err   error
}

type storedBlob struct {
	sha256        string
	contentSHA256 string
	gzBytes       []byte
	storedAt      time.Time
}

type affinityEntry struct {
	siteID    string
	expiresAt time.Time
}

func sessionFleetStats(sess *agentSession) fleet.Stats {
	var lj int64
	if !sess.lastJobAt.IsZero() {
		lj = sess.lastJobAt.UnixMilli()
	}
	return fleet.Stats{
		SiteID:    sess.siteID,
		LastJobAt: lj,
		JobsOK:    sess.jobsOK,
		JobsErr:   sess.jobsErr,
	}
}

func applyFleetStatsToSession(sess *agentSession, st fleet.Stats) {
	if st.LastJobAt > 0 {
		sess.lastJobAt = time.UnixMilli(st.LastJobAt)
	}
	sess.jobsOK = st.JobsOK
	sess.jobsErr = st.JobsErr
}

// AgentInfo summarizes a connected worker node in `GET /agents` and MCP `list_agents`.
type AgentInfo struct {
	SiteID       string   `json:"siteId"`
	Arch         string   `json:"arch"`
	Version      string   `json:"version,omitempty"`
	Capabilities []string `json:"capabilities"`
	Busy         bool     `json:"busy"`
	MaxJobs      int      `json:"maxJobs"`
	ActiveJobs   int      `json:"activeJobs"`
	ConnectedAt  int64    `json:"connectedAt"`
	LastJobAt    int64    `json:"lastJobAt,omitempty"`
	JobsOK       int64    `json:"jobsOk"`
	JobsErr      int64    `json:"jobsErr"`
}

// Server coordinates connected Go edge workers and serves `/fetch`, `/v1/*`, `/v2/*`, `/oauth/*`, `/admin`, and `/mcp`.
type Server struct {
	cfg              Config
	log              *slog.Logger
	allow            func(*url.URL) error
	callSem          chan struct{}
	closed           atomic.Bool
	configuredOrigin string
	hubID            string

	store      *hubstore.Store
	colIndex   *hubstore.CollectionIndex
	trackerMgr *hubstore.TrackerManager
	bgCancel   context.CancelFunc
	authMgr    *hubauth.Manager
	routes     *RouteHandler

	// authInitErr is set when authMgr could not be built; the hub then refuses every request that needs a caller.
	authInitErr error

	mu                 sync.Mutex
	startupBypassHosts []string
	adminBypassRec     mcpfed.StoredRobotsBypassRecord
	effectiveBypass    []string
	startupEvasion     bool
	adminEvasionRec    mcpfed.StoredEvasionRecord
	agents             map[string]*agentSession
	siteStats          map[string]fleet.Stats
	lastJobStamp       int64
	pending            map[string]*pendingJob
	cooldowns          map[string]time.Time // "<siteID>|<host>" -> expiresAt
	affinities         map[string]affinityEntry
	blobs              map[string]storedBlob
	blobOrder          []string
	blobBytes          int
	maxBlobCap         int
}

// ParseAgentTokensJSON parses `EDGEFETCH_AGENT_TOKENS` (`{"site-1":"<token>"}`) and enforces >= 24-char secrets.
func ParseAgentTokensJSON(raw string) (map[string]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	var parsed map[string]string
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return nil, fmt.Errorf("invalid EDGEFETCH_AGENT_TOKENS JSON: %w", err)
	}
	out := make(map[string]string, len(parsed))
	for k, v := range parsed {
		site := strings.ToLower(strings.TrimSpace(k))
		tok := strings.TrimSpace(v)
		if !reSiteID.MatchString(site) {
			return nil, fmt.Errorf("invalid site_id %q in EDGEFETCH_AGENT_TOKENS", k)
		}
		if len(tok) < agent.MinTokenLength {
			return nil, fmt.Errorf("token for site %q must be at least %d characters", site, agent.MinTokenLength)
		}
		out[site] = tok
	}
	return out, nil
}

// AuthSetupError returns why sign-in could not be set up, or nil. A server with such an error answers only the health
// and public metadata routes.
func (s *Server) AuthSetupError() error { return s.authInitErr }

// NewServer constructs a ready-to-serve Go Hub `http.Handler`.
func NewServer(cfg Config) *Server {
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	allow := cfg.Allow
	if allow == nil {
		allow = crawl.PublicHTTPS
	}
	if cfg.DispatchTimeout <= 0 {
		cfg.DispatchTimeout = 60 * time.Second
	}
	maxCap := cfg.MaxArtifactMemory
	if maxCap <= 0 {
		maxCap = maxArtifactStoreBytes
	}
	conc := cfg.MaxConcurrentCalls
	if conc <= 0 {
		conc = maxConcurrentCalls
	}
	srv := &Server{
		cfg:        cfg,
		log:        log,
		allow:      allow,
		callSem:    make(chan struct{}, conc),
		agents:     make(map[string]*agentSession),
		siteStats:  make(map[string]fleet.Stats),
		pending:    make(map[string]*pendingJob),
		cooldowns:  make(map[string]time.Time),
		affinities: make(map[string]affinityEntry),
		blobs:      make(map[string]storedBlob),
		maxBlobCap: maxCap,
	}
	srv.initSubsystems()
	return srv
}

const maxTrackedSiteStats = 512

func (s *Server) storeSiteStatsLocked(siteID string, next fleet.Stats) {
	id := strings.ToLower(strings.TrimSpace(siteID))
	if id == "" {
		return
	}
	merged := fleet.MergeStats(s.siteStats[id], next)
	merged.SiteID = id
	s.siteStats[id] = merged
	for len(s.siteStats) > maxTrackedSiteStats {
		victim := ""
		var victimStamp int64
		for k, st := range s.siteStats {
			if k == id || s.agents[k] != nil {
				continue
			}
			if victim == "" || st.LastJobAt < victimStamp || (st.LastJobAt == victimStamp && k < victim) {
				victim = k
				victimStamp = st.LastJobAt
			}
		}
		if victim == "" {
			break
		}
		delete(s.siteStats, victim)
	}
}

// Close disconnects any active agent WebSockets cleanly during server shutdown.
func (s *Server) Close() error {
	s.closed.Store(true)
	if s.bgCancel != nil {
		s.bgCancel()
	}
	if s.trackerMgr != nil {
		s.trackerMgr.Stop()
	}
	s.mu.Lock()
	sessions := make([]*agentSession, 0, len(s.agents))
	for _, sess := range s.agents {
		sessions = append(sessions, sess)
	}
	s.agents = make(map[string]*agentSession)
	s.mu.Unlock()

	for _, sess := range sessions {
		if sess.conn != nil {
			_ = sess.conn.Close(websocket.StatusGoingAway, "hub_shutdown")
		}
	}
	if s.cfg.OtelExporter != nil {
		_ = s.cfg.OtelExporter.Close()
	}
	return nil
}

func (s *Server) resolvedBotJWKs() []botauth.PublicJWK {
	seen := make(map[string]struct{})
	out := make([]botauth.PublicJWK, 0, 2)
	if s.cfg.BotSigner != nil {
		j := s.cfg.BotSigner.PublicJWK()
		seen[j.Kid] = struct{}{}
		out = append(out, j)
	}
	for _, j := range s.cfg.BotPublicJWKs {
		if j.Kid == "" {
			continue
		}
		if _, dup := seen[j.Kid]; dup {
			continue
		}
		seen[j.Kid] = struct{}{}
		out = append(out, j)
	}
	return out
}

func (s *Server) handleBotTransparencyRoutes(w http.ResponseWriter, r *http.Request) {
	keys := s.resolvedBotJWKs()
	if r.URL.Path == "/.well-known/http-message-signatures-directory" {
		body, _ := json.MarshalIndent(botauth.DirectoryDocument{Keys: keys}, "", "  ")
		w.Header().Set("Content-Type", "application/http-message-signatures-directory+json; charset=utf-8")
		if s.cfg.BotSigner != nil {
			w.Header().Set("Cache-Control", "public, max-age=240")
			_ = s.cfg.BotSigner.SignDirectoryResponse(w.Header(), r, body, time.Now())
		} else {
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}
		return
	}

	ua := strings.TrimSpace(s.cfg.UserAgent)
	if ua == "" {
		ua = crawl.DefaultUserAgent
	}
	contact := strings.TrimSpace(s.cfg.BotContactURL)
	if contact == "" {
		contact = "https://github.com/bartrumb/edgefetch"
	}
	scheme := "https"
	if r.TLS == nil && !strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "http"
	}
	host := r.Host
	if host == "" && r.URL != nil {
		host = r.URL.Host
	}
	kids := make([]string, 0, len(keys))
	for _, k := range keys {
		kids = append(kids, k.Kid)
	}
	// Advertise the honest default: halt on challenges without bypass. When the operator has opted
	// into anti-bot evasion (EDGEFETCH_EVASION=1 or the Admin Console toggle), surface that the
	// default is conditional.
	antiBotChallenges := "halt-immediately-never-bypass"
	if s.effectiveEvasion() {
		antiBotChallenges = "halt-by-default-opt-in-evasion"
	}
	w.Header().Set("Cache-Control", "public, max-age=3600")
	writeJSON(w, http.StatusOK, map[string]any{
		"bot":             "EdgeFetch",
		"version":         agent.Version,
		"category":        "user-triggered-agent-retrieval",
		"userAgent":       ua,
		"operatorContact": contact,
		"policies": map[string]any{
			"robotsTxt":         "strict-rfc9309",
			"contentSignals":    "honored (ai-input)",
			"crawlDelay":        "honored",
			"retryAfter":        "honored",
			"antiBotChallenges": antiBotChallenges,
			"aiModelTraining":   false,
		},
		"webBotAuth": map[string]any{
			"rfc9421Supported":    true,
			"directorySelfSigned": s.cfg.BotSigner != nil,
			"directoryUrl":        scheme + "://" + host + "/.well-known/http-message-signatures-directory",
			"activeKeyIds":        kids,
		},
	})
}

type statusResponseWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusResponseWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.status = http.StatusOK
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *statusResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *statusResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func requestFullURL(r *http.Request) string {
	if r == nil || r.URL == nil {
		return ""
	}
	if r.URL.IsAbs() {
		return r.URL.String()
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		return r.URL.Path
	}
	return scheme + "://" + host + r.URL.RequestURI()
}

// ServeHTTP routes control-plane (`/agent/*`), OAuth/Admin, and caller-plane (`/health`, `/agents`, `/fetch`, `/v1/*`, `/v2/*`, `/mcp`) requests.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rootTC := otel.ExtractOrNew(r.Header)
	w.Header().Set("X-Trace-Id", rootTC.TraceID)
	w.Header().Set("Traceparent", otel.FormatTraceparent(rootTC))
	r = r.WithContext(otel.WithTraceContext(r.Context(), rootTC))

	if r.URL.Path == "/agent/ws" {
		s.handleAgentWS(w, r)
		return
	}

	sw := &statusResponseWriter{ResponseWriter: w, status: http.StatusOK}
	httpSpan := otel.StartSpan(s.cfg.OtelExporter, rootTC, "edgefetch.http", 2, map[string]any{
		"http.request.method": r.Method,
		"url.path":            r.URL.Path,
		"url.full":            otel.SanitizeURL(requestFullURL(r)),
	})
	defer func() {
		httpSpan.SetAttribute("http.response.status_code", sw.status)
		httpSpan.End(sw.status >= 200 && sw.status < 400, "")
	}()
	w = sw

	fallbackOrigin := "http://127.0.0.1"
	if r.TLS != nil {
		fallbackOrigin = "https://127.0.0.1"
	}
	if r.Host != "" {
		fallbackOrigin = strings.Split(fallbackOrigin, "://")[0] + "://" + r.Host
	}
	origin, validHost := hubauth.ResolveRequestPublicOrigin(r, s.configuredOrigin, fallbackOrigin, s.cfg.TrustProxy)
	hubauth.ApplySecurityHeaders(w, strings.HasPrefix(origin, "https://"))
	if !validHost && strings.TrimSpace(s.cfg.CallerToken) != "" {
		httpSpan.Suppress()
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_host"})
		return
	}

	switch {
	case (r.URL.Path == "/health" || r.URL.Path == "/healthz") && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		s.mu.Lock()
		n := len(s.agents)
		s.mu.Unlock()
		packSt := extract.ActiveAdapterPackStatusWithHooks(time.Now().UTC(), s.log, nil)
		healthBody := map[string]any{"ok": true, "mode": "hub", "hubId": s.hubID, "version": agent.Version, "connectedAgents": n, "packSeq": packSt.PackSeq}
		if packSt.PackExpired {
			healthBody["packExpired"] = true
			httpSpan.SetAttribute("edgefetch.pack_expired", true)
			httpSpan.SetAttribute("edgefetch.alert", extract.AdapterPackExpiredAlertEvent)
		}
		writeJSON(w, http.StatusOK, healthBody)
		return

	case r.URL.Path == "/readyz" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		s.mu.Lock()
		n := len(s.agents)
		s.mu.Unlock()
		ready := n > 0 || s.cfg.FallbackCrawler != nil
		st := http.StatusOK
		if !ready {
			st = http.StatusServiceUnavailable
		}
		packSt := extract.ActiveAdapterPackStatusWithHooks(time.Now().UTC(), s.log, nil)
		readyBody := map[string]any{"ok": ready, "ready": ready, "mode": "hub", "hubId": s.hubID, "version": agent.Version, "connectedAgents": n, "packSeq": packSt.PackSeq}
		if packSt.PackExpired {
			readyBody["packExpired"] = true
		}
		writeJSON(w, st, readyBody)
		return

	case r.URL.Path == "/openapi.json":
		s.handleOpenAPI(w, r)
		return

	case faviconForPath(r.URL.Path) != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		serveFavicon(w, r, faviconForPath(r.URL.Path))
		return

	case (r.URL.Path == "/.well-known/http-message-signatures-directory" || r.URL.Path == "/.well-known/edgefetch-bot.json") &&
		(r.Method == http.MethodGet || r.Method == http.MethodHead):
		s.handleBotTransparencyRoutes(w, r)
		return

	case strings.HasPrefix(r.URL.Path, "/agent/artifacts/") && r.Method == http.MethodPut:
		if s.handleAgentArtifactPut(w, r) == http.StatusUnauthorized {
			httpSpan.Suppress()
		}
		return

	case r.URL.Path == "/agent/reply" && r.Method == http.MethodPost:
		if s.handleAgentReply(w, r) == http.StatusUnauthorized {
			httpSpan.Suppress()
		}
		return

	case r.URL.Path == "/v1/ingest-tab" && r.Method == http.MethodOptions:
		s.routes.HandleIngestTab(w, r)
		return
	}

	if s.authInitErr != nil {
		httpSpan.Suppress()
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "auth_setup_failed", "message": "The hub could not set up sign-in, so it refuses requests. See hub_auth_setup_failed in the hub log."})
		return
	}
	if s.authMgr != nil {
		if !s.cfg.DisableOAuth && s.authMgr.HandleOAuthOrWellKnown(w, r, origin) {
			return
		}
		if s.authMgr.HandleAdmin(w, r, origin) {
			if sw.status == http.StatusUnauthorized {
				httpSpan.Suppress()
			}
			return
		}
	}

	// Tavily drop-in compatibility passes `api_key` inside the JSON request body when no Authorization header is set.
	if strings.HasPrefix(r.URL.Path, "/compat/tavily/") && r.Method == http.MethodPost && extractCallerToken(r) == "" {
		rawBody, tooLarge, rErr := ReadBoundedBody(w, r, maxScrapeBodyBytes)
		if tooLarge {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": "payload_too_large"})
			return
		}
		if rErr == nil {
			r.Body = io.NopCloser(bytes.NewReader(rawBody))
			if apiKey := ExtractTavilyBodyAPIKey(rawBody); apiKey != "" {
				r.Header.Set("X-Api-Key", apiKey)
			}
		}
	}

	tokenlessMode := strings.TrimSpace(s.cfg.CallerToken) == "" && strings.TrimSpace(s.cfg.McpToken) == ""
	if tokenlessMode {
		if code, msg := s.validateTokenlessLoopbackRequest(r); code != 0 {
			writeJSON(w, code, map[string]string{"error": "loopback_origin_rejected", "message": msg})
			return
		}
	}

	ownerOnly := r.URL.Path == "/fetch" || r.URL.Path == "/agents"
	allowMcpTok := !ownerOnly
	reqScope := ""
	if r.URL.Path == "/v1/capabilities" || r.URL.Path == "/v1/extractors" {
		reqScope = "crawl:read"
	}
	if s.authMgr != nil {
		dec := s.authMgr.AuthorizeCaller(r, reqScope, allowMcpTok, ownerOnly)
		if !dec.Allowed {
			if dec.WWWAuthenticate != "" {
				w.Header().Set("WWW-Authenticate", dec.WWWAuthenticate)
			} else if dec.Status == http.StatusUnauthorized {
				w.Header().Set("WWW-Authenticate", "Bearer")
			}
			if dec.Status == http.StatusUnauthorized {
				// H9: suppress OTLP export on unauthenticated 401 traffic while preserving response trace headers.
				httpSpan.Suppress()
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized", "message": "valid Bearer or x-api-key token required"})
				return
			}
			writeJSON(w, dec.Status, map[string]string{"error": "forbidden", "message": "insufficient permissions or scope"})
			return
		}
		r = r.WithContext(WithPrincipal(r.Context(), AuthPrincipal{
			Authenticated: dec.Principal.Authenticated,
			Kind:          dec.Principal.Kind,
			UserID:        dec.Principal.UserID,
			GitHubLogin:   dec.Principal.GitHubLogin,
			Role:          dec.Principal.Role,
			Scopes:        dec.Principal.Scopes,
			GrantID:       dec.Principal.GrantID,
			ClientID:      dec.Principal.ClientID,
			IsOwner:       dec.Principal.IsOwner,
		}))
	} else if !s.isCallerAuthorized(r) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		httpSpan.Suppress()
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized", "message": "valid Bearer or x-api-key token required"})
		return
	}

	switch {
	case r.URL.Path == "/" && r.Method == http.MethodGet && tokenlessMode:
		s.serveDesktopLaunchpad(w, r)

	case r.URL.Path == "/agents" && r.Method == http.MethodGet:
		_, sp, _ := otel.StartChildSpan(r.Context(), s.cfg.OtelExporter, "edgefetch.agents", 1, nil)
		out := s.ListAgents()
		sp.End(true, "")
		writeJSON(w, http.StatusOK, out)

	case r.URL.Path == "/v1/capabilities" && r.Method == http.MethodGet:
		_, sp, _ := otel.StartChildSpan(r.Context(), s.cfg.OtelExporter, "edgefetch.capabilities", 1, nil)
		out := s.capabilitiesPayload()
		sp.End(true, "")
		writeJSON(w, http.StatusOK, out)

	case r.URL.Path == "/v1/extractors" && r.Method == http.MethodGet:
		_, sp, _ := otel.StartChildSpan(r.Context(), s.cfg.OtelExporter, "edgefetch.extractors", 1, nil)
		s.handleCallerExtractors(w, r)
		sp.End(true, "")

	case r.URL.Path == "/fetch" && r.Method == http.MethodPost:
		s.withCallerConcurrencyGate(w, r, s.handleCallerFetch)

	case s.routes != nil && r.URL.Path == "/mcp":
		s.withCallerConcurrencyGate(w, r, s.routes.HandleMCP)

	default:
		if s.routes != nil {
			handled := false
			s.withCallerConcurrencyGate(w, r, func(rw http.ResponseWriter, req *http.Request) {
				handled = s.routes.TryServeRoute(rw, req)
			})
			if handled {
				return
			}
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
	}
}

func (s *Server) withCallerConcurrencyGate(w http.ResponseWriter, r *http.Request, fn func(http.ResponseWriter, *http.Request)) {
	select {
	case s.callSem <- struct{}{}:
		defer func() { <-s.callSem }()
		fn(w, r)
	default:
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "server_busy", "message": "too many concurrent hub requests"})
	}
}

func isLoopbackHostnameOnly(h string) bool {
	clean := strings.ToLower(strings.Trim(strings.TrimSpace(h), "[]"))
	return clean == "127.0.0.1" || clean == "localhost" || clean == "::1"
}

func (s *Server) validateTokenlessLoopbackRequest(r *http.Request) (int, string) {
	rawHost := strings.TrimSpace(r.Host)
	if rawHost == "" {
		return http.StatusForbidden, "missing Host header on tokenless loopback server"
	}
	hostPart, portPart, splitErr := net.SplitHostPort(rawHost)
	if splitErr != nil {
		hostPart = rawHost
		portPart = ""
	}
	if !isLoopbackHostnameOnly(hostPart) {
		return http.StatusForbidden, "Host header must be 127.0.0.1, localhost, or [::1]"
	}
	wantPort := strings.TrimSpace(s.cfg.AllowedLoopbackPort)
	if wantPort != "" && portPart != wantPort {
		return http.StatusForbidden, "Host header port mismatch"
	}

	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs == "cross-site" {
		return http.StatusForbidden, "cross-site browser requests are forbidden"
	}

	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		ou, oErr := url.Parse(origin)
		if oErr != nil || (ou.Scheme != "http" && ou.Scheme != "https") || !isLoopbackHostnameOnly(ou.Hostname()) {
			return http.StatusForbidden, "cross-origin browser requests are forbidden"
		}
		if wantPort != "" && ou.Port() != wantPort {
			return http.StatusForbidden, "Origin port mismatch"
		}
	}

	if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if !strings.HasPrefix(ct, "application/json") {
			return http.StatusUnsupportedMediaType, "tokenless loopback endpoints require Content-Type: application/json"
		}
	}
	return 0, ""
}

func (s *Server) isCallerAuthorized(r *http.Request) bool {
	want := strings.TrimSpace(s.cfg.CallerToken)
	if want == "" {
		return true
	}
	got := extractCallerToken(r)
	if got == "" {
		return false
	}
	return constantTimeEquals(got, want)
}

func (s *Server) authorizeAgent(r *http.Request) (string, bool) {
	siteID, _, ok := s.authorizeAgentWithSubprotocol(r)
	return siteID, ok
}

func (s *Server) authorizeAgentWithSubprotocol(r *http.Request) (siteID string, wantsSubproto bool, ok bool) {
	tok := extractBearer(r)
	if tok == "" {
		tok = strings.TrimSpace(r.Header.Get("X-Agent-Token"))
	}
	subTok, subProto := extractAgentSubprotocolToken(r)
	if tok == "" {
		tok = subTok
	}
	if tok == "" {
		return "", subProto, false
	}
	hdrSite := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Agent-Site")))
	if hdrSite == "" && r.URL != nil {
		hdrSite = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("site")))
	}
	mappedSites := make(map[string]bool, len(s.cfg.AgentTokens))

	if len(s.cfg.AgentTokens) > 0 {
		matchedSite := ""
		for site, secret := range s.cfg.AgentTokens {
			mappedSites[site] = true
			if len(secret) >= agent.MinTokenLength && constantTimeEquals(tok, secret) {
				matchedSite = site
			}
		}
		if matchedSite != "" && (hdrSite == "" || hdrSite == matchedSite) {
			return matchedSite, subProto, true
		}
	}

	shared := strings.TrimSpace(s.cfg.AgentToken)
	if len(shared) >= agent.MinTokenLength && constantTimeEquals(tok, shared) {
		if reSiteID.MatchString(hdrSite) && !mappedSites[hdrSite] {
			return hdrSite, subProto, true
		}
	}
	return "", subProto, false
}

func (s *Server) handleAgentWS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}
	siteID, wantsSubproto, ok := s.authorizeAgentWithSubprotocol(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	acceptOpts := &websocket.AcceptOptions{
		CompressionMode: websocket.CompressionDisabled,
	}
	if wantsSubproto {
		acceptOpts.Subprotocols = []string{"edgefetch-agent"}
	}
	conn, err := websocket.Accept(w, r, acceptOpts)
	if err != nil {
		return
	}
	conn.SetReadLimit(maxAgentFrameBytes)

	caps := splitCSV(r.Header.Get("X-Agent-Capabilities"))
	pubIP := hubauth.ResolveClientIP(r, s.cfg.TrustProxy, s.cfg.TrustFly)
	sess := &agentSession{
		siteID:       siteID,
		arch:         firstNonEmpty(r.Header.Get("X-Agent-Arch"), "unknown"),
		version:      strings.TrimSpace(r.Header.Get("X-Agent-Version")),
		publicIP:     pubIP,
		capabilities: caps,
		maxJobs:      parseMaxJobs(r.Header.Get("X-Agent-Max-Jobs")),
		connectedAt:  time.Now(),
		conn:         conn,
	}

	s.mu.Lock()
	old := s.agents[siteID]
	prevStats := s.siteStats[siteID]
	prevStats.SiteID = siteID
	if old != nil {
		old.mu.Lock()
		old.replaced = true
		prevStats = fleet.MergeStats(prevStats, sessionFleetStats(old))
		old.mu.Unlock()
	}
	applyFleetStatsToSession(sess, prevStats)
	s.storeSiteStatsLocked(siteID, prevStats)
	s.agents[siteID] = sess
	s.mu.Unlock()

	if old != nil {
		_ = old.conn.Close(websocket.StatusPolicyViolation, "replaced_by_newer_session")
	}

	helloBytes, _ := json.Marshal(map[string]string{"type": "hello", "siteId": siteID})
	_ = conn.Write(r.Context(), websocket.MessageText, helloBytes)
	s.sendTrackerListToSession(r.Context(), sess)
	s.log.Info("hub_agent_connected", slog.String("site", siteID), slog.String("arch", sess.arch), slog.String("version", sess.version))

	defer func() {
		s.mu.Lock()
		sess.mu.Lock()
		snapStats := sessionFleetStats(sess)
		sess.mu.Unlock()
		if s.agents[siteID] == sess {
			delete(s.agents, siteID)
		}
		s.storeSiteStatsLocked(siteID, snapStats)
		for jid, pj := range s.pending {
			if pj.session == sess {
				delete(s.pending, jid)
				select {
				case pj.doneCh <- jobOutcome{err: errors.New("agent_disconnected")}:
				default:
				}
			}
		}
		s.mu.Unlock()
		_ = conn.CloseNow()
	}()

	for {
		_, data, readErr := conn.Read(r.Context())
		if readErr != nil {
			return
		}
		text := strings.TrimSpace(string(data))
		if text == "ping" {
			_ = conn.Write(r.Context(), websocket.MessageText, []byte("pong"))
			continue
		}
		var hello struct {
			Type         string   `json:"type"`
			Version      string   `json:"version"`
			Arch         string   `json:"arch"`
			Capabilities []string `json:"capabilities"`
			MaxJobs      int      `json:"maxJobs"`
		}
		if json.Unmarshal(data, &hello) == nil && hello.Type == "agent_hello" {
			sess.mu.Lock()
			if hello.Version != "" {
				sess.version = hello.Version
			}
			if hello.Arch != "" {
				sess.arch = hello.Arch
			}
			if len(hello.Capabilities) > 0 {
				sess.capabilities = hello.Capabilities
			}
			if hello.MaxJobs > 0 {
				sess.maxJobs = agent.ClampMaxJobs(hello.MaxJobs)
			}
			sess.mu.Unlock()
		}
	}
}

func (s *Server) handleAgentArtifactPut(w http.ResponseWriter, r *http.Request) int {
	siteID, ok := s.authorizeAgent(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return http.StatusUnauthorized
	}
	if kind := strings.TrimSpace(r.Header.Get("X-Artifact-Kind")); kind != "" {
		return s.handleSetPartPut(w, r, siteID, kind)
	}
	blobSHA := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/agent/artifacts/")))
	jobID := strings.TrimSpace(r.Header.Get("X-Job-Id"))
	jobNonce := strings.TrimSpace(r.Header.Get("X-Job-Nonce"))
	contentSHA := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Content-Sha256")))
	if !reSHA256.MatchString(blobSHA) || !reJobID.MatchString(jobID) || !reJobID.MatchString(jobNonce) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_artifact_headers"})
		return http.StatusBadRequest
	}
	releaseUpload, acquireCode := s.acquirePendingJobArtifactSlot(jobID, jobNonce, siteID)
	if acquireCode != 0 {
		writeJSON(w, acquireCode, map[string]string{"error": "artifact_upload_rejected"})
		return acquireCode
	}
	defer releaseUpload("")

	gzBytes, err := io.ReadAll(io.LimitReader(r.Body, crawl.MaxMaxBytes+1024))
	if err != nil || len(gzBytes) > crawl.MaxMaxBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "artifact_too_large"})
		return http.StatusRequestEntityTooLarge
	}
	sum := sha256.Sum256(gzBytes)
	if hex.EncodeToString(sum[:]) != blobSHA {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "blob_sha256_mismatch"})
		return http.StatusBadRequest
	}

	s.storeBlob(storedBlob{
		sha256:        blobSHA,
		contentSHA256: contentSHA,
		gzBytes:       gzBytes,
		storedAt:      time.Now(),
	})
	if s.store != nil {
		_ = s.store.PutGzipBlob("raw", blobSHA, contentSHA, gzBytes)
	}
	releaseUpload(blobSHA)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "blobSha256": blobSHA})
	return http.StatusOK
}

func (s *Server) storeBlob(b storedBlob) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.blobs[b.sha256]; exists {
		return
	}
	for s.blobBytes+len(b.gzBytes) > s.maxBlobCap && len(s.blobOrder) > 0 {
		evict := s.blobOrder[0]
		s.blobOrder = s.blobOrder[1:]
		if old, ok := s.blobs[evict]; ok {
			s.blobBytes -= len(old.gzBytes)
			delete(s.blobs, evict)
		}
	}
	if len(b.gzBytes) <= s.maxBlobCap {
		s.blobs[b.sha256] = b
		s.blobOrder = append(s.blobOrder, b.sha256)
		s.blobBytes += len(b.gzBytes)
	}
}

func (s *Server) hydrateArtifacts(reply *crawl.FetchReply) {
	for i := range reply.Results {
		res := &reply.Results[i]
		if res.Body != "" || res.Artifact == nil || res.Artifact.BlobSHA256 == "" {
			continue
		}
		s.mu.Lock()
		bl, ok := s.blobs[res.Artifact.BlobSHA256]
		s.mu.Unlock()
		if ok {
			zr, err := gzip.NewReader(bytes.NewReader(bl.gzBytes))
			if err == nil {
				raw, rErr := io.ReadAll(io.LimitReader(zr, crawl.MaxMaxBytes+1))
				_ = zr.Close()
				if rErr == nil && len(raw) <= crawl.MaxMaxBytes {
					res.Body = string(raw)
					continue
				}
			}
		}
		if s.store != nil {
			if raw, okDisk, dErr := s.store.GetDecodedBlob("raw", res.Artifact.BlobSHA256, crawl.MaxMaxBytes); dErr == nil && okDisk {
				res.Body = string(raw)
			}
		}
	}
}

func (s *Server) handleAgentReply(w http.ResponseWriter, r *http.Request) int {
	siteID, ok := s.authorizeAgent(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return http.StatusUnauthorized
	}
	jobID := strings.TrimSpace(r.Header.Get("X-Job-Id"))
	jobNonce := strings.TrimSpace(r.Header.Get("X-Job-Nonce"))
	if !reJobID.MatchString(jobID) || !reJobID.MatchString(jobNonce) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_job_headers"})
		return http.StatusBadRequest
	}
	dispatchedReqs, allowedBlobs, storedSets, claimed := s.claimPendingJobReply(jobID, jobNonce, siteID)
	if !claimed {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown_or_already_claimed_job"})
		return http.StatusNotFound
	}

	var reader io.Reader = io.LimitReader(r.Body, maxGzipReplyBytes+1)
	rawCompressed, err := io.ReadAll(reader)
	if err != nil || len(rawCompressed) > maxGzipReplyBytes {
		s.completePending(jobID, jobNonce, siteID, jobOutcome{err: errors.New("reply_too_large")})
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "too_large"})
		return http.StatusRequestEntityTooLarge
	}

	decoded := rawCompressed
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		zr, gzErr := gzip.NewReader(bytes.NewReader(rawCompressed))
		if gzErr != nil {
			s.completePending(jobID, jobNonce, siteID, jobOutcome{err: gzErr})
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_gzip"})
			return http.StatusBadRequest
		}
		decBytes, rErr := io.ReadAll(io.LimitReader(zr, maxDecodedReplyBytes+1))
		_ = zr.Close()
		if rErr != nil || len(decBytes) > maxDecodedReplyBytes {
			s.completePending(jobID, jobNonce, siteID, jobOutcome{err: errors.New("decompressed_too_large")})
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "too_large"})
			return http.StatusRequestEntityTooLarge
		}
		decoded = decBytes
	}

	var reply crawl.FetchReply
	if err := json.Unmarshal(decoded, &reply); err != nil {
		s.completePending(jobID, jobNonce, siteID, jobOutcome{err: err})
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_reply_json"})
		return http.StatusBadRequest
	}
	if len(reply.Results) != len(dispatchedReqs) {
		s.completePending(jobID, jobNonce, siteID, jobOutcome{err: errors.New("mismatched_result_count")})
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "mismatched_result_count"})
		return http.StatusBadRequest
	}
	for i := range reply.Results {
		reply.Results[i].ID = dispatchedReqs[i].ID
		reply.Results[i].URL = dispatchedReqs[i].URL
		if reply.Results[i].RetryAfterMs > 120_000 {
			reply.Results[i].RetryAfterMs = 120_000
		}
		if reply.Results[i].Artifact != nil {
			bsha := strings.ToLower(strings.TrimSpace(reply.Results[i].Artifact.BlobSHA256))
			if !allowedBlobs[bsha] {
				reply.Results[i].Artifact = nil
			}
		}
	}
	trustedSets(reply.Results, storedSets)

	s.completePending(jobID, jobNonce, siteID, jobOutcome{reply: reply, raw: string(decoded)})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	return http.StatusOK
}

func (s *Server) acquirePendingJobArtifactSlot(jobID, jobNonce, siteID string) (func(uploadedSHA string), int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pj, ok := s.pending[jobID]
	if !ok || pj.siteID != siteID || !constantTimeEquals(jobNonce, pj.jobNonce) || pj.replyClaimed {
		return nil, http.StatusNotFound
	}
	if pj.uploading {
		return nil, http.StatusConflict
	}
	if pj.uploadsCount >= maxJobArtifactUploads {
		return nil, http.StatusTooManyRequests
	}
	pj.uploading = true
	var once sync.Once
	return func(uploadedSHA string) {
		once.Do(func() {
			s.mu.Lock()
			if cur, still := s.pending[jobID]; still && cur == pj {
				cur.uploading = false
				if uploadedSHA != "" {
					cur.uploadsCount++
					if cur.uploadedBlobs == nil {
						cur.uploadedBlobs = make(map[string]bool)
					}
					cur.uploadedBlobs[uploadedSHA] = true
				}
			}
			s.mu.Unlock()
		})
	}, 0
}

func (s *Server) claimPendingJobReply(jobID, jobNonce, siteID string) ([]crawl.Request, map[string]bool, map[string]artifactset.Summary, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pj, ok := s.pending[jobID]
	if !ok || pj.siteID != siteID || !constantTimeEquals(jobNonce, pj.jobNonce) || pj.replyClaimed {
		return nil, nil, nil, false
	}
	pj.replyClaimed = true
	reqs := append([]crawl.Request(nil), pj.requests...)
	blobs := make(map[string]bool, len(pj.uploadedBlobs))
	for k, v := range pj.uploadedBlobs {
		blobs[k] = v
	}
	var sets map[string]artifactset.Summary
	if pj.sets != nil {
		sets = maps.Clone(pj.sets.stored)
	}
	return reqs, blobs, sets, true
}

func (s *Server) completePending(jobID, jobNonce, siteID string, out jobOutcome) {
	s.mu.Lock()
	pj, ok := s.pending[jobID]
	if ok && pj.siteID == siteID && constantTimeEquals(jobNonce, pj.jobNonce) {
		delete(s.pending, jobID)
	} else {
		pj = nil
	}
	s.mu.Unlock()
	if pj == nil {
		return
	}

	if pj.session != nil {
		s.mu.Lock()
		stamp := fleet.NextJobStamp(time.Now().UnixMilli(), s.lastJobStamp, 0)
		s.lastJobStamp = stamp
		pj.session.release(pj.slot)
		pj.session.mu.Lock()
		pj.session.lastJobAt = time.UnixMilli(stamp)
		if out.err != nil {
			pj.session.jobsErr++
		} else {
			pj.session.jobsOK++
		}
		snapStats := sessionFleetStats(pj.session)
		pj.session.mu.Unlock()
		s.storeSiteStatsLocked(pj.siteID, snapStats)
		s.mu.Unlock()
	}

	if out.err == nil {
		now := time.Now()
		s.mu.Lock()
		for _, r := range out.reply.Results {
			h := hostOfURL(r.URL)
			if h == "" {
				continue
			}
			if r.Outcome == classify.OutcomeStop || r.Outcome == classify.OutcomeRateLimited || r.Outcome == classify.OutcomeChallenge {
				cd := defaultCooldownDur
				if r.RetryAfterMs > 0 {
					cd = time.Duration(r.RetryAfterMs) * time.Millisecond
				}
				s.cooldowns[siteID+"|"+h] = now.Add(cd)
				if aff, hasAff := s.affinities[h]; hasAff && aff.siteID == siteID {
					delete(s.affinities, h)
				}
			} else if r.Outcome == classify.OutcomeOK {
				s.affinities[h] = affinityEntry{siteID: siteID, expiresAt: now.Add(stickyAffinityTTL)}
			}
		}
		s.mu.Unlock()
	}

	select {
	case pj.doneCh <- out:
	default:
	}
}

// ListAgents returns fleet status across all currently connected WebSocket workers.
func (s *Server) ListAgents() map[string]any {
	s.mu.Lock()
	list := make([]AgentInfo, 0, len(s.agents))
	ips := make(map[string]bool)
	for _, sess := range s.agents {
		sess.mu.Lock()
		info := AgentInfo{
			SiteID:       sess.siteID,
			Arch:         sess.arch,
			Version:      sess.version,
			Capabilities: append([]string(nil), sess.capabilities...),
			Busy:         len(sess.running) > 0,
			MaxJobs:      agent.ClampMaxJobs(sess.maxJobs),
			ActiveJobs:   len(sess.running),
			ConnectedAt:  sess.connectedAt.UnixMilli(),
			JobsOK:       sess.jobsOK,
			JobsErr:      sess.jobsErr,
		}
		if !sess.lastJobAt.IsZero() {
			info.LastJobAt = sess.lastJobAt.UnixMilli()
		}
		if sess.publicIP != "" {
			ips[sess.publicIP] = true
		}
		sess.mu.Unlock()
		list = append(list, info)
	}
	s.mu.Unlock()
	sort.Slice(list, func(i, j int) bool { return list[i].SiteID < list[j].SiteID })

	trackerAvail := false
	var trackerVer any
	if s.trackerMgr != nil {
		ver, hosts := s.trackerMgr.CurrentList()
		if ver != "" && len(hosts) > 0 {
			trackerAvail = true
			trackerVer = ver
		}
	}
	return map[string]any{
		"connected":                len(list),
		"distinctPublicIps":        len(ips),
		"trackerBlockingAvailable": trackerAvail,
		"trackerListVersion":       trackerVer,
		"agents":                   list,
	}
}

func cloneHeaderWithTrace(src http.Header, traceMap map[string]string) http.Header {
	dst := http.Header{}
	if src != nil {
		dst = src.Clone()
	}
	for k, v := range traceMap {
		if v != "" {
			dst.Set(k, v)
		}
	}
	return dst
}

// DispatchOrFallback routes `call` to a connected WebSocket agent (failing over on 429/disconnect), or falls back to
// the Hub's in-process `FallbackCrawler` when `target` is `"auto"` or `"container"`.
func (s *Server) DispatchOrFallback(
	ctx context.Context,
	call crawl.FetchCall,
	target, preferredSite string,
	traceHdr http.Header,
) (reply crawl.FetchReply, via string, status int, err error) {
	if target == "" {
		target = "auto"
	}
	if _, hasParent := otel.TraceContextFromContext(ctx); !hasParent {
		ctx = otel.WithTraceContext(ctx, otel.ExtractOrNew(traceHdr))
	}
	dispAttrs := map[string]any{
		"crawler.target":   target,
		"crawler.requests": len(call.Requests),
	}
	if len(call.Requests) > 0 {
		dispAttrs["url.full"] = otel.SanitizeURL(call.Requests[0].URL)
	}
	dispCtx, dispSpan, dispTC := otel.StartChildSpan(ctx, s.cfg.OtelExporter, "edgefetch.dispatch", 3, dispAttrs)
	defer func() {
		hubPackSeq := extract.ActiveAdapterPackSeq()
		effectivePackSeq := reply.PackSeq
		if effectivePackSeq == 0 {
			effectivePackSeq = hubPackSeq
		}
		if err == nil && status >= 200 && status < 400 {
			reply.PackSeq = effectivePackSeq
			s.ensureBypassTraceOnReply(call, &reply)
			if effectivePackSeq > 0 {
				for i := range reply.Results {
					reply.Results[i].Trace = crawl.AppendAdapterPackTraceStep(reply.Results[i].Trace, effectivePackSeq)
				}
				reply.Trace = crawl.CollectBatchTrace(reply.Results)
				if len(reply.Trace) == 0 {
					reply.Trace = []crawl.TraceStep{{Step: "adapter_pack", PackSeq: effectivePackSeq}}
				}
			}
			if bypassHost := crawl.BatchRobotsBypassHostFromResults(reply.Results); bypassHost != "" {
				dispSpan.SetAttribute("edgefetch.robots.bypassed", true)
				dispSpan.SetAttribute("edgefetch.robots.bypass_host", bypassHost)
				if !call.Options.RobotsEnabled() && s.store != nil {
					s.store.AppendEvent(map[string]any{
						"level":    "warn",
						"category": "crawl",
						"event":    "robots_bypass_used",
						"summary":  "Owner-allowlisted robots.txt bypass used for " + strings.ReplaceAll(bypassHost, ",", ", "),
						"details":  map[string]any{"hosts": bypassHost, "via": via},
					})
				}
			}
		}
		dispSpan.SetAttribute("edgefetch.pack_seq", int64(effectivePackSeq))
		dispSpan.SetAttribute("crawler.via", via)
		dispSpan.SetAttribute("http.response.status_code", status)
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		dispSpan.End(err == nil && status >= 200 && status < 400, errMsg)
	}()

	reqID := ""
	if traceHdr != nil {
		reqID = traceHdr.Get("x-request-id")
	}
	traceMap := map[string]string{
		"traceparent":  otel.FormatTraceparent(dispTC),
		"x-trace-id":   dispTC.TraceID,
		"x-span-id":    dispTC.SpanID,
		"x-request-id": firstNonEmpty(reqID, dispTC.SpanID),
	}
	derivedHdr := cloneHeaderWithTrace(traceHdr, traceMap)

	needsBrowser := false
	primaryHost := ""
	for _, rq := range call.Requests {
		if primaryHost == "" {
			primaryHost = hostOfURL(rq.URL)
		}
		if rq.Kind == classify.KindRender || rq.RenderMode == "always" || rq.Interact != nil {
			needsBrowser = true
		}
	}

	job := agent.ShapeOf(call, true)
	alreadyHopped := traceHdr != nil && strings.TrimSpace(traceHdr.Get("X-EdgeFetch-Peer-Hop")) != ""
	var lastAgentReply *crawl.FetchReply
	var lastAgentVia string

	triedSites := make(map[string]bool)
	if target == "auto" || target == "agent" {
		for attempt := 0; attempt < 3; attempt++ {
			sess, slot := s.pickAgent(job, primaryHost, preferredSite, needsBrowser, triedSites)
			if sess == nil && s.cfg.FallbackCrawler == nil && len(triedSites) == 0 && s.hasConnectedCandidate(preferredSite, needsBrowser) {
				sess, slot = s.waitForIdleAgent(dispCtx, job, primaryHost, preferredSite, needsBrowser, triedSites)
			}
			if sess == nil {
				break
			}
			triedSites[sess.siteID] = true
			rep, dispErr := s.dispatchToSession(dispCtx, sess, slot, call, traceMap)
			if dispErr != nil {
				if preferredSite != "" {
					break
				}
				continue
			}
			if call.Options.IncludeBody {
				s.hydrateArtifacts(&rep)
			}
			markChallengeResults(&rep)
			if replyMayMoveOn(rep) && preferredSite == "" {
				if next, nextSlot := s.pickAgent(job, primaryHost, "", needsBrowser, triedSites); next != nil {
					next.release(nextSlot)
					continue
				}
				if !alreadyHopped && len(s.cfg.PeerURLs) > 0 {
					repCopy := rep
					lastAgentReply = &repCopy
					lastAgentVia = "agent:" + sess.siteID
					break
				}
			}
			return rep, "agent:" + sess.siteID, http.StatusOK, nil
		}
		if target == "agent" && lastAgentReply == nil {
			return crawl.FetchReply{}, "hub", http.StatusServiceUnavailable, errors.New("no matching healthy remote agents available")
		}
	}

	if lastAgentReply != nil && !alreadyHopped && len(s.cfg.PeerURLs) > 0 {
		if peerRep, peerVia, ok := s.tryPeerHandoff(dispCtx, call, primaryHost, traceMap); ok {
			return peerRep, peerVia, http.StatusOK, nil
		}
		return *lastAgentReply, lastAgentVia, http.StatusOK, nil
	}

	if s.cfg.FallbackCrawler == nil {
		if !alreadyHopped && len(s.cfg.PeerURLs) > 0 {
			if peerRep, peerVia, ok := s.tryPeerHandoff(dispCtx, call, primaryHost, traceMap); ok {
				return peerRep, peerVia, http.StatusOK, nil
			}
		}
		return crawl.FetchReply{}, "hub", http.StatusServiceUnavailable, errors.New("no remote agents connected and local fallback crawler disabled")
	}
	localCtx := dispCtx
	if owner := s.setOwnerFor(dispCtx, call); owner != "" {
		localCtx = crawl.WithSetStore(dispCtx, localSetStore{store: s.store, ownerID: owner})
	}
	rep := crawl.ExecuteCallWithTrace(localCtx, s.cfg.FallbackCrawler, call, derivedHdr, crawl.CallLogger(s.log, derivedHdr), nil)
	if replyMayMoveOn(rep) && !alreadyHopped && len(s.cfg.PeerURLs) > 0 {
		if peerRep, peerVia, ok := s.tryPeerHandoff(dispCtx, call, primaryHost, traceMap); ok {
			return peerRep, peerVia, http.StatusOK, nil
		}
	}
	return rep, "local-hub", http.StatusOK, nil
}

func (s *Server) hasConnectedCandidate(preferredSite string, needsBrowser bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.agents {
		if preferredSite != "" && sess.siteID != preferredSite {
			continue
		}
		if needsBrowser && !sess.hasCapability("browser-v1") {
			continue
		}
		return true
	}
	return false
}

// waitForIdleAgent waits up to 10 s for a connected node with a free slot for job.
func (s *Server) waitForIdleAgent(ctx context.Context, job agent.JobShape, host, preferredSite string, needsBrowser bool, exclude map[string]bool) (*agentSession, *agent.JobShape) {
	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-waitCtx.Done():
			return nil, nil
		case <-ticker.C:
			if sess, slot := s.pickAgent(job, host, preferredSite, needsBrowser, exclude); sess != nil {
				return sess, slot
			}
			if !s.hasConnectedCandidate(preferredSite, needsBrowser) {
				return nil, nil
			}
		}
	}
}

func (s *Server) tryPeerHandoff(ctx context.Context, call crawl.FetchCall, primaryHost string, traceMap map[string]string) (crawl.FetchReply, string, bool) {
	client := s.cfg.PeerHTTPClient
	if client == nil {
		client = &http.Client{
			Timeout: 35 * time.Second,
			Transport: &http.Transport{
				Proxy:                 nil,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: 30 * time.Second,
				ForceAttemptHTTP2:     true,
				TLSClientConfig:       ws.ClassicTLSConfig(),
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	peerTok := firstNonEmpty(s.cfg.PeerToken, s.cfg.CallerToken)
	// A set stored by a peer could not be read here.
	call.Requests = slices.Clone(call.Requests)
	for i := range call.Requests {
		call.Requests[i].StoreLarge = false
	}
	bodyBytes, err := json.Marshal(call)
	if err != nil {
		return crawl.FetchReply{}, "", false
	}

	now := time.Now()
	for _, rawPeer := range s.cfg.PeerURLs {
		base := strings.TrimRight(strings.TrimSpace(rawPeer), "/")
		if base == "" {
			continue
		}
		pu, pErr := url.Parse(base)
		if pErr != nil {
			continue
		}
		if pu.Scheme != "https" && !(pu.Scheme == "http" && isLoopbackHostnameOnly(pu.Hostname())) {
			continue
		}
		cdKey := "peer:" + base + "|" + primaryHost
		s.mu.Lock()
		exp, cooled := s.cooldowns[cdKey]
		if cooled && now.Before(exp) {
			s.mu.Unlock()
			continue
		}
		if cooled {
			delete(s.cooldowns, cdKey)
		}
		s.mu.Unlock()

		req, rErr := http.NewRequestWithContext(ctx, http.MethodPost, base+"/fetch", bytes.NewReader(bodyBytes))
		if rErr != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-EdgeFetch-Peer-Hop", "1")
		if peerTok != "" {
			req.Header.Set("Authorization", "Bearer "+peerTok)
		}
		for hk, hv := range traceMap {
			if hv != "" {
				req.Header.Set(hk, hv)
			}
		}

		resp, dErr := client.Do(req)
		if dErr != nil {
			continue
		}
		var peerReply crawl.FetchReply
		decErr := json.NewDecoder(io.LimitReader(resp.Body, maxDecodedReplyBytes)).Decode(&peerReply)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || decErr != nil {
			continue
		}
		markChallengeResults(&peerReply)
		if replyMayMoveOn(peerReply) {
			cd := defaultCooldownDur
			for _, r := range peerReply.Results {
				if r.RetryAfterMs > 0 {
					cd = time.Duration(r.RetryAfterMs) * time.Millisecond
					break
				}
			}
			s.mu.Lock()
			s.cooldowns[cdKey] = time.Now().Add(cd)
			s.mu.Unlock()
			continue
		}
		peerHost := base
		if pu, pErr := url.Parse(base); pErr == nil && pu.Host != "" {
			peerHost = pu.Host
		}
		trustedSets(peerReply.Results, nil)
		return peerReply, "peer:" + peerHost, true
	}
	return crawl.FetchReply{}, "", false
}

// pickAgent claims a slot for job on an eligible node: the host's pinned node when it can start the job, else the
// least loaded node (relative to its capacity), least recently used first. The caller releases the returned slot, or
// hands it to dispatchToSession. It returns nil when no node can start the job now.
func (s *Server) pickAgent(job agent.JobShape, host, preferredSite string, needsBrowser bool, exclude map[string]bool) (*agentSession, *agent.JobShape) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()

	isEligible := func(sess *agentSession) bool {
		if sess == nil || exclude[sess.siteID] {
			return false
		}
		if preferredSite != "" && sess.siteID != preferredSite {
			return false
		}
		if host != "" {
			if exp, cooled := s.cooldowns[sess.siteID+"|"+host]; cooled {
				if now.Before(exp) {
					return false
				}
				delete(s.cooldowns, sess.siteID+"|"+host)
			}
		}
		sess.mu.Lock()
		ok := sess.canStart(job) && (!needsBrowser || sess.hasCapability("browser-v1"))
		sess.mu.Unlock()
		return ok
	}

	claim := func(sess *agentSession) (*agentSession, *agent.JobShape) {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		slot := sess.jobShape(job)
		sess.running = append(sess.running, &slot)
		return sess, &slot
	}

	if preferredSite == "" && host != "" {
		if aff, ok := s.affinities[host]; ok {
			if now.Before(aff.expiresAt) {
				if sess := s.agents[aff.siteID]; isEligible(sess) {
					s.affinities[host] = affinityEntry{siteID: sess.siteID, expiresAt: now.Add(stickyAffinityTTL)}
					return claim(sess)
				}
			} else {
				delete(s.affinities, host)
			}
		}
	}

	cands := make([]fleet.Candidate, 0, len(s.agents))
	minLoad := 1.0
	for _, sess := range s.agents {
		if !isEligible(sess) {
			continue
		}
		sess.mu.Lock()
		load := sess.load()
		merged := fleet.MergeStats(s.siteStats[sess.siteID], sessionFleetStats(sess))
		sess.mu.Unlock()
		if load > minLoad {
			continue
		}
		if load < minLoad {
			minLoad, cands = load, cands[:0]
		}
		cands = append(cands, fleet.Candidate{
			SiteID:      sess.siteID,
			PublicIP:    sess.publicIP,
			LastJobAt:   merged.LastJobAt,
			ConnectedAt: sess.connectedAt.UnixMilli(),
		})
	}
	order := fleet.OrderCandidates(cands, nil)
	if len(order) == 0 {
		return nil, nil
	}
	win := s.agents[order[0]]
	if win == nil {
		return nil, nil
	}
	return claim(win)
}

// dispatchToSession runs call on sess in the slot pickAgent claimed for it, and frees the slot when the job ends.
func (s *Server) dispatchToSession(ctx context.Context, sess *agentSession, slot *agent.JobShape, call crawl.FetchCall, traceMap map[string]string) (crawl.FetchReply, error) {
	jobID := "job_" + randomHex(10)
	jobNonce := randomHex(16)
	pj := &pendingJob{
		jobID:         jobID,
		jobNonce:      jobNonce,
		siteID:        sess.siteID,
		session:       sess,
		slot:          slot,
		requests:      append([]crawl.Request(nil), call.Requests...),
		uploadedBlobs: make(map[string]bool),
		doneCh:        make(chan jobOutcome, 1),
		createdAt:     time.Now(),
	}

	if owner := s.setOwnerFor(ctx, call); owner != "" {
		sess.mu.Lock()
		capable := sess.hasCapability("artifact-sets-v1")
		sess.mu.Unlock()
		if capable {
			pj.sets = &jobSets{ownerID: owner, blocks: map[string]artifactset.Block{}, stored: map[string]artifactset.Summary{}}
		}
	}

	s.mu.Lock()
	s.pending[jobID] = pj
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.pending, jobID)
		s.mu.Unlock()
		sess.release(slot)
	}()

	env := map[string]any{
		"type":     "dispatch",
		"jobId":    jobID,
		"jobNonce": jobNonce,
		"trace":    traceMap,
		"call":     call,
	}
	if !call.Options.RobotsEnabled() {
		if jobBypass := s.authorizedJobBypassHosts(call.Requests); len(jobBypass) > 0 {
			env["robotsBypassHosts"] = jobBypass
		}
	}
	if call.Options.IncludeBody {
		policy := map[string]any{
			"mode":            "r2",
			"retention":       "transient",
			"maxContentBytes": crawl.MaxMaxBytes,
		}
		if pj.sets != nil {
			policy["sets"] = map[string]any{"maxBytes": artifactset.MaxBytes}
		}
		env["artifacts"] = policy
	}
	frame, err := json.Marshal(env)
	if err != nil {
		return crawl.FetchReply{}, err
	}

	timeout := s.cfg.DispatchTimeout
	if call.MaxSeconds > 0 {
		if d := time.Duration(call.MaxSeconds+5) * time.Second; d < timeout {
			timeout = d
		}
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if werr := sess.conn.Write(dctx, websocket.MessageText, frame); werr != nil {
		return crawl.FetchReply{}, werr
	}

	select {
	case out := <-pj.doneCh:
		return out.reply, out.err
	case <-dctx.Done():
		return crawl.FetchReply{}, dctx.Err()
	}
}

// parseMaxJobs reads the job capacity a node announces. Anything but a positive number is one job at a time.
func parseMaxJobs(raw string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(raw))
	return agent.ClampMaxJobs(n)
}

func allowAgentDispatchURL(u *url.URL) error {
	if u == nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return errors.New("only http/https URLs without credentials permitted")
	}
	return nil
}

func (s *Server) handleCallerFetch(w http.ResponseWriter, r *http.Request) {
	target := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("target")))
	if target != "" && target != "auto" && target != "agent" && target != "container" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_target"})
		return
	}
	site := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("site")))
	if site != "" && !reSiteID.MatchString(site) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_site"})
		return
	}

	var call crawl.FetchCall
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, crawl.MaxCallBodyBytes))
	if err := dec.Decode(&call); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_json", "message": err.Error()})
		return
	}
	callAllow := s.allow
	if target == "agent" {
		callAllow = allowAgentDispatchURL
	}
	effBypass := s.effectiveRobotsBypassHosts()
	if code, msg, ok := crawl.ValidateCallWithBypassHosts(s.cfg.FallbackCrawler, call, callAllow, effBypass); !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": code, "message": msg})
		return
	}

	ctx := r.Context()
	fromPeer := strings.TrimSpace(r.Header.Get("X-EdgeFetch-Peer-Hop")) != ""
	for i := range call.Requests {
		call.Requests[i].StoreLarge = !fromPeer
	}
	if !fromPeer {
		ctx = withSetOwner(ctx, "owner")
	}
	reply, via, status, err := s.DispatchOrFallback(ctx, call, target, site, r.Header)
	if err != nil {
		writeJSON(w, status, map[string]string{"error": "hub_unavailable", "message": err.Error()})
		return
	}
	w.Header().Set("X-Crawler-Via", via)
	writeJSON(w, http.StatusOK, reply)
}

func (s *Server) handleCallerExtractors(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	category := strings.TrimSpace(q.Get("category"))
	query := firstNonEmpty(q.Get("query"), q.Get("q"))
	limit, _ := strconv.Atoi(strings.TrimSpace(q.Get("limit")))
	extractors := extract.FindDeclarativeAdapters(query, category, limit)
	categories := make(map[string]int)
	for _, ex := range extractors {
		categories[ex.Category]++
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"count":      len(extractors),
		"total":      len(extractors),
		"runtime":    "go-declarative",
		"categories": categories,
		"extractors": extractors,
	})
}

func extractBearer(r *http.Request) string {
	val := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(val) < 8 || !strings.EqualFold(val[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(val[7:])
}

func extractCallerToken(r *http.Request) string {
	if b := extractBearer(r); b != "" {
		return b
	}
	apiKey := strings.TrimSpace(r.Header.Get("X-Api-Key"))
	if apiKey != "" && !strings.ContainsAny(apiKey, " \t\r\n") {
		return apiKey
	}
	return ""
}

func constantTimeEquals(a, b string) bool {
	da := sha256.Sum256([]byte(a))
	db := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(da[:], db[:]) == 1
}

func hostOfURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

func clientIPOf(r *http.Request) string {
	if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
		return cf
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		return strings.TrimSpace(first)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return strconv.Itoa(len(r.RemoteAddr))
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if c := strings.TrimSpace(p); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func randomHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) serveDesktopLaunchpad(w http.ResponseWriter, r *http.Request) {
	safeHost := r.Host
	if safeHost == "" {
		safeHost = "127.0.0.1:8787"
	}
	origin := "http://" + safeHost
	mcpURL := origin + "/mcp"
	vscodeLink := "vscode:mcp/install?%7B%22name%22%3A%22edgefetch%22%2C%22type%22%3A%22http%22%2C%22url%22%3A%22" + url.QueryEscape(mcpURL) + "%22%7D"
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <link rel="icon" type="image/png" href="/favicon.png">
  <link rel="apple-touch-icon" href="/apple-touch-icon.png">
  <title>EdgeFetch %s — Local Desktop MCP Launchpad</title>
  <style>
    :root { color-scheme: dark; }
    body { font: 14px/1.55 system-ui, -apple-system, sans-serif; margin: 0; background: #0b1120; color: #e2e8f0; padding: 28px 16px; }
    main { max-width: 860px; margin: 0 auto; display: grid; gap: 18px; }
    .card { background: #1e293b; border: 1px solid #334155; border-radius: 12px; padding: 20px; }
    h1 { margin: 0 0 6px; font-size: 1.3rem; color: #f8fafc; }
    h2 { margin: 0 0 10px; font-size: 1rem; color: #f8fafc; }
    p { margin: 0; color: #94a3b8; }
    .btns { display: flex; gap: 10px; flex-wrap: wrap; margin-top: 12px; }
    a.btn, button { font: inherit; font-weight: 600; font-size: 0.85rem; text-decoration: none; padding: 8px 14px; border-radius: 8px; border: 1px solid #3b82f6; background: #2563eb; color: #fff; cursor: pointer; }
    a.btn.alt { background: #0f172a; border-color: #475569; color: #38bdf8; }
    input[type="url"] { width: 100%%; box-sizing: border-box; padding: 9px 12px; border-radius: 8px; border: 1px solid #475569; background: #0f172a; color: #f8fafc; font: inherit; }
    pre { background: #090d16; border: 1px solid #334155; border-radius: 8px; padding: 12px; overflow: auto; max-height: 360px; color: #7dd3fc; font-size: 0.82rem; margin: 10px 0 0; }
  </style>
</head>
<body>
  <main>
    <section class="card">
      <h1>EdgeFetch v%s — Local Desktop MCP Running</h1>
      <p>Listening strictly on loopback (<code>%s</code>) with HTTP/2 + SSRF-proxied OS Browser JS rendering.</p>
      <div class="btns">
        <a class="btn" id="cursor-btn" href="#">+ Install in Cursor</a>
        <a class="btn" href="%s">+ Install in VS Code</a>
        <a class="btn alt" href="/v1/capabilities" target="_blank">View Capabilities JSON</a>
      </div>
      <pre>claude mcp add --transport http edgefetch %s
# Or zero-daemon stdio mode (Claude Desktop / Cursor / Windsurf):
edgefetch install-mcp</pre>
    </section>
    <section class="card">
      <h2>Live Local Scrape Tester</h2>
      <form id="f" style="display:grid;grid-template-columns:1fr auto;gap:10px">
        <input id="u" type="url" required value="https://example.com" placeholder="https://...">
        <button type="submit" id="b">Scrape to Markdown</button>
      </form>
      <pre id="out">Click "Scrape to Markdown" to test your local node...</pre>
    </section>
  </main>
  <script>
    const mcpUrl = %q;
    document.getElementById('cursor-btn').href = 'cursor://anysphere.cursor-deeplink/mcp/install?name=edgefetch&config=' + encodeURIComponent(btoa(JSON.stringify({ url: mcpUrl })));
    document.getElementById('f').addEventListener('submit', async (e) => {
      e.preventDefault();
      const b = document.getElementById('b');
      b.disabled = true; b.textContent = 'Scraping...';
      try {
        const r = await fetch('/v1/scrape', { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ url: document.getElementById('u').value }) });
        const j = await r.json();
        document.getElementById('out').textContent = j.markdown || JSON.stringify(j, null, 2);
      } finally { b.disabled = false; b.textContent = 'Scrape to Markdown'; }
    });
  </script>
</body>
</html>`, agent.Version, agent.Version, html.EscapeString(origin), html.EscapeString(vscodeLink), html.EscapeString(mcpURL), mcpURL)
}
