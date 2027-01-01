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
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/bartrumb/edgefetch/v2/internal/botauth/botkeys"
	"github.com/bartrumb/edgefetch/v2/internal/compat"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/fetchtool"
	"github.com/bartrumb/edgefetch/v2/internal/fleet"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubauth"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubstore"
	"github.com/bartrumb/edgefetch/v2/internal/hubevent"
	"github.com/bartrumb/edgefetch/v2/internal/hubpages"
	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/mcpserver"
	"github.com/bartrumb/edgefetch/v2/internal/nodecall"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

const (
	maxAgentFrameBytes    = 1 << 20  // 1 MiB WebSocket control frame cap
	maxGzipReplyBytes     = 20 << 20 // 20 MiB compressed reply cap
	maxDecodedReplyBytes  = 32 << 20 // 32 MiB uncompressed reply cap
	maxArtifactStoreBytes = 64 << 20 // 64 MiB bounded in-memory artifact ring
	maxConcurrentCalls    = 8
	maxJobArtifactUploads = 32
)

var (
	reJobID  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	reSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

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
	AllowLoopbackMCP    bool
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
	siteID             string
	arch               string
	version            string
	publicIP           string
	goVersion          string
	browserVersion     string
	browserSandbox     string
	browserConfinement string
	capabilities       []string
	connectedAt        time.Time
	conn               *websocket.Conn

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
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.capabilities {
		if strings.EqualFold(strings.TrimSpace(c), want) {
			return true
		}
	}
	return false
}

// node describes the session for the rules in package fleet. Call with s.mu held.
func (s *agentSession) node() fleet.Node {
	jobs := make([]fleet.Job, len(s.running))
	for i, r := range s.running {
		jobs[i] = *r
	}
	return fleet.Node{
		Candidate:    fleet.Candidate{SiteID: s.siteID, PublicIP: s.publicIP, ConnectedAt: s.connectedAt.UnixMilli()},
		Capabilities: s.capabilities,
		MaxJobs:      s.maxJobs,
		Jobs:         jobs,
	}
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
	reply        crawl.FetchReply
	retryAfterMs []int64
	raw          string
	err          error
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
	SiteID             string   `json:"siteId"`
	Arch               string   `json:"arch"`
	Version            string   `json:"version,omitempty"`
	BrowserVersion     string   `json:"browserVersion,omitempty"`
	BrowserSandbox     string   `json:"browserSandbox,omitempty"`
	BrowserConfinement string   `json:"browserConfinement,omitempty"`
	Capabilities       []string `json:"capabilities"`
	Busy               bool     `json:"busy"`
	MaxJobs            int      `json:"maxJobs"`
	ActiveJobs         int      `json:"activeJobs"`
	ConnectedAt        int64    `json:"connectedAt"`
	LastJobAt          int64    `json:"lastJobAt,omitempty"`
	JobsOK             int64    `json:"jobsOk"`
	JobsErr            int64    `json:"jobsErr"`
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
	sleep            func(context.Context, time.Duration) error
	now              func() time.Time

	store       *hubstore.Store
	searchState *hubstore.SearchState
	colIndex    *hubstore.CollectionIndex
	trackerMgr  *hubstore.TrackerManager
	bgCancel    context.CancelFunc
	authMgr     *hubauth.Manager
	routes      *RouteHandler

	// authInitErr is set when authMgr could not be built; the hub then refuses every request that needs a caller.
	authInitErr error

	mu                 sync.Mutex
	wsWG               sync.WaitGroup
	startupBypassHosts []string
	adminBypassRec     mcpfed.StoredRobotsBypassRecord
	effectiveBypass    []string
	agents             map[string]*agentSession
	siteStats          map[string]fleet.Stats
	lastJobStamp       int64
	pending            map[string]*pendingJob
	cooldowns          map[string]time.Time     // coolingKey -> end
	hostWaits          map[string]time.Time     // host -> notBefore (politeness pause or 429)
	hostPaceOnly       map[string]time.Time     // host -> notBefore when wait is strictly local politeness pacing (no origin 429)
	affinities         map[string]affinityEntry // host -> the node it stays with
	blobs              map[string]storedBlob
	blobOrder          []string
	blobBytes          int
	maxBlobCap         int
}

// ParseAgentTokensJSON reads `EDGEFETCH_AGENT_TOKENS` (`{"site-1":"<token>"}`). A hub does not start with an entry that
// no node could use.
func ParseAgentTokensJSON(raw string) (map[string]string, error) {
	sites, problems, err := hubrules.ParseNodeTokens(raw)
	if err == nil && len(problems) > 0 {
		err = errors.New(strings.Join(problems, "; "))
	}
	if err != nil {
		return nil, err
	}
	return sites, nil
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
	sleep := sleepFor
	if cfg.FallbackCrawler != nil && cfg.FallbackCrawler.Sleep != nil {
		sleep = cfg.FallbackCrawler.Sleep
	}
	srv := &Server{
		cfg:          cfg,
		log:          log,
		allow:        allow,
		callSem:      make(chan struct{}, conc),
		agents:       make(map[string]*agentSession),
		siteStats:    make(map[string]fleet.Stats),
		pending:      make(map[string]*pendingJob),
		cooldowns:    make(map[string]time.Time),
		hostWaits:    make(map[string]time.Time),
		hostPaceOnly: make(map[string]time.Time),
		affinities:   make(map[string]affinityEntry),
		blobs:        make(map[string]storedBlob),
		maxBlobCap:   maxCap,
		sleep:        sleep,
		now:          time.Now,
	}
	srv.initSubsystems()
	return srv
}

func (s *Server) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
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

var wsCloseGraceTimeout = 2 * time.Second

// Close disconnects any active agent WebSockets cleanly during server shutdown.
func (s *Server) Close() error {
	s.closed.Store(true)
	if s.bgCancel != nil {
		s.bgCancel()
	}
	if s.trackerMgr != nil {
		s.trackerMgr.Stop()
	}
	if s.routes != nil {
		s.routes.Close()
	}
	s.mu.Lock()
	sessions := make([]*agentSession, 0, len(s.agents))
	for _, sess := range s.agents {
		sessions = append(sessions, sess)
	}
	s.agents = make(map[string]*agentSession)
	s.mu.Unlock()

	var closeWG sync.WaitGroup
	for _, sess := range sessions {
		if sess.conn == nil {
			continue
		}
		closeWG.Add(1)
		go func(conn *websocket.Conn) {
			defer closeWG.Done()
			_ = conn.Close(websocket.StatusGoingAway, "hub_shutdown")
			_ = conn.CloseNow()
		}(sess.conn)
	}
	done := make(chan struct{})
	go func() {
		closeWG.Wait()
		s.wsWG.Wait()
		close(done)
	}()
	timer := time.NewTimer(wsCloseGraceTimeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
	if s.cfg.OtelExporter != nil {
		_ = s.cfg.OtelExporter.Close()
	}
	return nil
}

func (s *Server) resolvedBotJWKs() []botauth.PublicJWK {
	keys := s.cfg.BotPublicJWKs
	if s.cfg.BotSigner != nil {
		keys = append([]botauth.PublicJWK{s.cfg.BotSigner.PublicJWK()}, keys...)
	}
	return botkeys.Distinct(keys)
}

func (s *Server) handleBotTransparencyRoutes(w http.ResponseWriter, r *http.Request) {
	keys := s.resolvedBotJWKs()
	if r.URL.Path == "/.well-known/http-message-signatures-directory" {
		body := botkeys.Directory{Keys: keys}.JSON()
		w.Header().Set("Content-Type", "application/http-message-signatures-directory+json; charset=utf-8")
		w.Header().Set("Cache-Control", botkeys.CacheControl(s.cfg.BotSigner != nil))
		if s.cfg.BotSigner != nil {
			_ = s.cfg.BotSigner.SignDirectoryResponse(w.Header(), r, body, time.Now())
		}
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}
		return
	}

	origin := strings.TrimRight(strings.TrimSpace(s.configuredOrigin), "/")
	if origin == "" {
		scheme := "https"
		if r.TLS == nil && (!s.cfg.TrustProxy || !isProxiedHTTPSHeader(r)) {
			scheme = "http"
		}
		host := r.Host
		if host == "" && r.URL != nil {
			host = r.URL.Host
		}
		if parsed, _, _ := hubrules.ParsePublicOrigin(scheme + "://" + host); parsed != "" {
			origin = parsed
		} else {
			origin = scheme + "://127.0.0.1"
		}
	}
	kids := make([]string, 0, len(keys))
	for _, k := range keys {
		kids = append(kids, k.Kid)
	}
	params := hubpages.BotParams{
		Version:      agent.Version,
		UserAgent:    s.cfg.UserAgent,
		Contact:      s.cfg.BotContactURL,
		Origin:       origin,
		KeyIDs:       kids,
		SelfSigned:   s.cfg.BotSigner != nil,
		ExemptsHosts: len(s.effectiveRobotsBypassHosts()) > 0,
	}
	if r.URL.Path == "/bot" || r.URL.Path == "/bot/" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(hubpages.BotPageHTML(params)))
		}
		return
	}
	body, _ := json.Marshal(hubpages.BotDocument(params))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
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

func isProxiedHTTPSHeader(r *http.Request) bool {
	if r == nil {
		return false
	}
	parts := strings.Split(strings.Join(r.Header.Values("X-Forwarded-Proto"), ","), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		if tok := strings.TrimSpace(parts[i]); tok != "" {
			return strings.EqualFold(tok, "https")
		}
	}
	return false
}

func requestFullURLWithTrust(r *http.Request, trustProxy bool) string {
	if r == nil || r.URL == nil {
		return ""
	}
	if r.URL.IsAbs() {
		return r.URL.String()
	}
	scheme := "http"
	if r.TLS != nil || (trustProxy && isProxiedHTTPSHeader(r)) {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		return r.URL.Path
	}
	return scheme + "://" + host + r.URL.RequestURI()
}

var (
	requestBodyReadTimeout  = 30 * time.Second
	requestDrainReadTimeout = 10 * time.Second
)

type bodyDeadlineReader struct {
	rc       io.ReadCloser
	ctrl     *http.ResponseController
	deadline time.Time
	cleared  bool
}

func (b *bodyDeadlineReader) Read(p []byte) (int, error) {
	if !b.cleared && b.ctrl != nil {
		_ = b.ctrl.SetReadDeadline(b.deadline)
	}
	n, err := b.rc.Read(p)
	if err == io.EOF && !b.cleared && b.ctrl != nil {
		// Clear the read deadline once the body finishes so long-running handlers are never interrupted by background reads.
		_ = b.ctrl.SetReadDeadline(time.Time{})
		b.cleared = true
	}
	return n, err
}

func (b *bodyDeadlineReader) Close() error {
	return b.rc.Close()
}

// ServeHTTP routes control-plane (`/agent/*`), OAuth/Admin, and caller-plane (`/health`, `/agents`, `/fetch`, `/v1/*`, `/v2/*`, `/mcp`) requests.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rootTC := otel.ExtractOrNew(r.Header)
	w.Header().Set("X-Trace-Id", rootTC.TraceID)
	w.Header().Set("Traceparent", otel.FormatTraceparent(rootTC))
	r = r.WithContext(otel.WithTraceContext(r.Context(), rootTC))

	if r.URL.Path == "/agent/ws" {
		fallbackOrigin := "http://127.0.0.1"
		if r.TLS != nil {
			fallbackOrigin = "https://127.0.0.1"
		}
		if r.Host != "" {
			fallbackOrigin = strings.Split(fallbackOrigin, "://")[0] + "://" + r.Host
		}
		wsOrigin, _ := hubauth.ResolveRequestPublicOrigin(r, s.configuredOrigin, fallbackOrigin, s.cfg.TrustProxy)
		s.handleAgentWS(w, r, wsOrigin)
		return
	}

	ctrl := http.NewResponseController(w)
	if r.Body != nil && r.Body != http.NoBody {
		r.Body = &bodyDeadlineReader{
			rc:       r.Body,
			ctrl:     ctrl,
			deadline: time.Now().Add(requestBodyReadTimeout),
		}
	}
	defer func() {
		_ = ctrl.SetReadDeadline(time.Now().Add(requestDrainReadTimeout))
	}()

	sw := &statusResponseWriter{ResponseWriter: w, status: http.StatusOK}
	httpSpan := otel.StartSpan(s.cfg.OtelExporter, rootTC, "edgefetch.http", 2, map[string]any{
		"http.request.method": r.Method,
		"url.path":            r.URL.Path,
		"url.full":            requestFullURLWithTrust(r, s.cfg.TrustProxy),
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
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "hub", "hubId": s.hubID, "version": agent.Version, "connectedAgents": n})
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
		writeJSON(w, st, map[string]any{"ok": ready, "ready": ready, "mode": "hub", "hubId": s.hubID, "version": agent.Version, "connectedAgents": n})
		return

	case r.URL.Path == "/openapi.json":
		s.handleOpenAPI(w, r, origin)
		return

	case faviconForPath(r.URL.Path) != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		serveFavicon(w, r, faviconForPath(r.URL.Path))
		return

	case (r.URL.Path == "/bot" || r.URL.Path == "/bot/" || r.URL.Path == "/.well-known/http-message-signatures-directory" || r.URL.Path == "/.well-known/edgefetch-bot.json") &&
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

	if r.URL.Path == "/" && mcpserver.IsRootRequest(r.Method, r.Header.Get("Content-Type"), r.Header.Get("Accept"), r.Header.Get("Mcp-Session-Id") != "") {
		address := *r.URL
		address.Path = "/mcp"
		r.URL = &address
	}

	if s.authInitErr != nil {
		httpSpan.Suppress()
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "auth_setup_failed", "message": "The hub could not set up sign-in, so it refuses requests. See hub_auth_setup_failed in the hub log."})
		return
	}
	tokenlessMode := strings.TrimSpace(s.cfg.CallerToken) == "" && strings.TrimSpace(s.cfg.McpToken) == ""
	if s.authMgr != nil {
		tokenlessMode = s.authMgr.IsTokenless()
	}
	if tokenlessMode {
		if code, msg := s.validateTokenlessLoopbackRequest(r); code != 0 {
			writeJSON(w, code, map[string]string{"error": "loopback_origin_rejected", "message": msg})
			return
		}
	}

	r = r.WithContext(hubauth.WithOrigin(r.Context(), origin))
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

	if compat.TakesKeyInBody(r.Method, r.URL.Path) && extractCallerToken(r) == "" {
		rawBody, tooLarge, rErr := ReadBoundedBody(w, r, maxScrapeBodyBytes)
		if tooLarge {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"success": false, "error": "too_large"})
			return
		}
		if rErr == nil {
			r.Body = io.NopCloser(bytes.NewReader(rawBody))
			if apiKey := compat.BodyKey(rawBody); apiKey != "" {
				r.Header.Set("X-Api-Key", apiKey)
			}
		}
	}

	if !tokenlessMode && (r.URL.Path == "/mcp" || r.URL.Path == "/mcp/") && s.routes != nil && !s.routes.admitMCPOrigin(w, r) {
		// A browser sends its preflight without a token.
		return
	}

	ownerOnly := r.URL.Path == "/fetch" || r.URL.Path == "/fetch/batch" || r.URL.Path == "/agents"
	allowMcpTok := !ownerOnly
	reqScope := ""
	if r.URL.Path == "/v1/capabilities" || r.URL.Path == "/v1/extractors" {
		reqScope = "crawl:read"
	}
	if s.authMgr != nil {
		dec := s.authMgr.AuthorizeCaller(r, reqScope, allowMcpTok, ownerOnly)
		if !dec.Allowed {
			challenge := dec.WWWAuthenticate
			if dec.Status == http.StatusUnauthorized && !s.cfg.DisableOAuth && !ownerOnly && (challenge == "" || challenge == "Bearer") && origin != "" {
				if strings.TrimSpace(r.Header.Get("Authorization")) != "" || strings.TrimSpace(r.Header.Get("X-Api-Key")) != "" {
					challenge = hubrules.InvalidTokenChallenge(origin)
				} else {
					challenge = hubrules.BearerChallenge(origin)
				}
			}
			if challenge != "" {
				w.Header().Set("WWW-Authenticate", challenge)
			} else if dec.Status == http.StatusUnauthorized {
				w.Header().Set("WWW-Authenticate", "Bearer")
			}
			if dec.Status == http.StatusUnauthorized {
				// suppress OTLP export on unauthenticated 401 traffic while preserving response trace headers.
				httpSpan.Suppress()
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized", "message": "valid Bearer or x-api-key token required"})
				return
			}
			writeJSON(w, dec.Status, map[string]string{"error": "forbidden", "message": "insufficient permissions or scope"})
			return
		}
		principal := AuthPrincipal{
			Authenticated: dec.Principal.Authenticated,
			Kind:          dec.Principal.Kind,
			UserID:        dec.Principal.UserID,
			GitHubLogin:   dec.Principal.GitHubLogin,
			Role:          dec.Principal.Role,
			Scopes:        dec.Principal.Scopes,
			GrantID:       dec.Principal.GrantID,
			ClientID:      dec.Principal.ClientID,
			IsOwner:       dec.Principal.IsOwner,
		}
		if caller, ok := relayCallerOf(r.Context()); ok {
			principal = relayPrincipal(principal, caller)
		}
		r = r.WithContext(WithPrincipal(r.Context(), principal))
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

	case (r.URL.Path == "/fetch" || r.URL.Path == "/fetch/batch") && r.Method == http.MethodPost:
		s.withCallerConcurrencyGate(w, r, s.handleCallerFetch)

	case s.routes != nil && (r.URL.Path == "/mcp" || r.URL.Path == "/mcp/"):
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
	return hubrules.IsStrictLoopbackHostname(h)
}

func (s *Server) allowedExtensionIDs() []string {
	if s.cfg.Getenv == nil {
		return nil
	}
	return hubrules.ParseAllowedExtensionIDs(s.cfg.Getenv("EDGEFETCH_CLIPPER_EXTENSION_IDS"))
}

func (s *Server) validateTokenlessLoopbackRequest(r *http.Request) (int, string) {
	allowExt := r.URL.Path == "/v1/ingest-tab" && r.Method == http.MethodPost && r.Header.Get("X-EdgeFetch-Clipper") == "1"
	return hubrules.ValidateTokenlessRequest(
		r.Method,
		r.Host,
		r.Header.Get("Origin"),
		r.Header.Get("Sec-Fetch-Site"),
		r.Header.Get("Content-Type"),
		hubrules.TokenlessGuardOptions{
			AllowedLoopbackPort:         s.cfg.AllowedLoopbackPort,
			AllowBrowserExtensionOrigin: allowExt,
			AllowedExtensionIDs:         s.allowedExtensionIDs(),
		},
	)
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
	return hubrules.MatchesSecret(got, want)
}

func (s *Server) authorizeAgent(r *http.Request) (string, bool) {
	token, site := hubrules.NodeRequest{
		Method: r.Method, Path: r.URL.Path, SiteParam: r.URL.Query().Get("site"),
		Authorization: r.Header.Get("Authorization"),
		AgentToken:    r.Header.Get("X-Agent-Token"),
		AgentSite:     r.Header.Get("X-Agent-Site"),
		Upgrade:       r.Header.Get("Upgrade"),
		Protocols:     strings.Join(r.Header.Values("Sec-WebSocket-Protocol"), ","),
	}.Credentials()
	// This hub issues no node tokens from its dashboard.
	decision := hubrules.AuthorizeNode(token, site, hubrules.NodeSecrets{
		Sites: s.cfg.AgentTokens, Shared: strings.TrimSpace(s.cfg.AgentToken),
	}, &hubrules.IssuedNodeToken{})
	return decision.Site, decision.OK
}

func (s *Server) handleAgentWS(w http.ResponseWriter, r *http.Request, reqOrigin string) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}
	siteID, ok := s.authorizeAgent(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	acceptOpts := &websocket.AcceptOptions{
		CompressionMode: websocket.CompressionDisabled,
	}
	if offersNodeProtocol(r) {
		acceptOpts.Subprotocols = []string{"edgefetch-agent"}
	}
	conn, err := websocket.Accept(w, r, acceptOpts)
	if err != nil {
		return
	}
	conn.SetReadLimit(maxAgentFrameBytes)

	hello := fleet.Hello{
		Arch:               r.Header.Get("X-Agent-Arch"),
		Version:            r.Header.Get("X-Agent-Version"),
		BrowserVersion:     r.Header.Get("X-Agent-Browser-Version"),
		BrowserSandbox:     fleet.Sandbox(r.Header.Get("X-Agent-Browser-Sandbox")),
		BrowserConfinement: r.Header.Get("X-Agent-Browser-Confinement"),
		PublicIP:           hubauth.ResolveClientIP(r, s.cfg.TrustProxy, s.cfg.TrustFly),
		Capabilities:       splitCSV(r.Header.Get("X-Agent-Capabilities")),
		MaxJobs:            fleet.ReadCount(r.Header.Get("X-Agent-Max-Jobs")),
	}.Clean()
	sess := &agentSession{
		siteID:             siteID,
		arch:               firstNonEmpty(hello.Arch, "unknown"),
		version:            hello.Version,
		browserVersion:     hello.BrowserVersion,
		browserSandbox:     string(hello.BrowserSandbox),
		browserConfinement: hello.BrowserConfinement,
		publicIP:           hello.PublicIP,
		capabilities:       hello.Capabilities,
		maxJobs:            int(hello.MaxJobs),
		connectedAt:        time.Now(),
		conn:               conn,
	}

	s.mu.Lock()
	if s.closed.Load() {
		s.mu.Unlock()
		_ = conn.CloseNow()
		return
	}
	s.wsWG.Add(1)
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
	defer s.wsWG.Done()

	if old != nil {
		_ = old.conn.Close(websocket.StatusPolicyViolation, "replaced_by_newer_session")
		_ = old.conn.CloseNow()
	}

	helloBytes, _ := json.Marshal(map[string]string{"type": "hello", "siteId": siteID})
	_ = conn.Write(r.Context(), websocket.MessageText, helloBytes)
	s.sendBotAuthToSession(r.Context(), sess, reqOrigin, r)
	s.sendTrackerListToSession(r.Context(), sess)
	s.log.Info("hub_agent_connected", slog.String("site", siteID), slog.String("arch", sess.arch), slog.String("version", sess.version))

	s.recordEvents(hubevent.NodeConnected(siteID, sess.arch, sess.version))

	var readyLoggedAt time.Time
	closed := websocket.CloseError{Code: websocket.StatusAbnormalClosure}
	defer func() {
		s.mu.Lock()
		sess.mu.Lock()
		replaced := sess.replaced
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
		if !replaced && !s.closed.Load() {
			s.recordEvents(hubevent.NodeLeft(siteID, int(closed.Code), closed.Reason))
		}
	}()

	for {
		_, data, readErr := conn.Read(r.Context())
		if readErr != nil {
			_ = errors.As(readErr, &closed)
			return
		}
		text := strings.TrimSpace(string(data))
		if text == "ping" {
			_ = conn.Write(r.Context(), websocket.MessageText, []byte("pong"))
			continue
		}
		var message struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &message) != nil {
			continue
		}
		if message.Type == "bot_auth_ack" {
			var ack struct {
				Capabilities *[]string `json:"capabilities"`
			}
			if json.Unmarshal(data, &ack) == nil && ack.Capabilities != nil {
				if hello, err := fleet.ParseHello(data); err == nil {
					sess.mu.Lock()
					sess.capabilities = hello.Capabilities
					sess.mu.Unlock()
				}
			}
			continue
		}
		if message.Type != "agent_hello" {
			continue
		}
		if hello, err := fleet.ParseHello(data); err == nil {
			sess.mu.Lock()
			sess.version = firstNonEmpty(hello.Version, sess.version)
			sess.arch = firstNonEmpty(hello.Arch, sess.arch)
			sess.goVersion = firstNonEmpty(hello.GoVersion, sess.goVersion)
			sess.browserVersion = firstNonEmpty(hello.BrowserVersion, sess.browserVersion)
			sess.browserSandbox = firstNonEmpty(string(hello.BrowserSandbox), sess.browserSandbox)
			sess.browserConfinement = firstNonEmpty(hello.BrowserConfinement, sess.browserConfinement)
			if len(hello.Capabilities) > 0 {
				sess.capabilities = hello.Capabilities
			}
			if hello.MaxJobs > 0 {
				sess.maxJobs = int(hello.MaxJobs)
			}
			version := sess.version
			sess.mu.Unlock()
			if time.Since(readyLoggedAt) >= time.Minute { // so that a node cannot fill the log
				readyLoggedAt = time.Now()
				var about map[string]any
				_ = json.Unmarshal(data, &about) // ParseHello has read it
				s.recordEvents(hubevent.NodeReady(siteID, version, about))
			}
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

	if s.store != nil {
		if err := s.store.PutGzipBlob("raw", blobSHA, contentSHA, gzBytes); err != nil {
			status := http.StatusInternalServerError
			code := "artifact_store_failed"
			switch {
			case errors.Is(err, hubstore.ErrContentHashMismatch):
				status, code = http.StatusUnprocessableEntity, "content_sha256_mismatch"
			case errors.Is(err, hubstore.ErrBlobTooLarge):
				status, code = http.StatusUnprocessableEntity, "artifact_too_large"
			case errors.Is(err, hubstore.ErrCorruptGzip), errors.Is(err, hubstore.ErrInvalidSHA256), errors.Is(err, hubstore.ErrBlobDigestMismatch):
				status, code = http.StatusUnprocessableEntity, "invalid_artifact_blob"
			}
			writeJSON(w, status, map[string]string{"error": code})
			return status
		}
	} else {
		if contentSHA != "" && !reSHA256.MatchString(contentSHA) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "invalid_artifact_blob"})
			return http.StatusUnprocessableEntity
		}
		zr, gErr := gzip.NewReader(bytes.NewReader(gzBytes))
		if gErr != nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "invalid_artifact_blob"})
			return http.StatusUnprocessableEntity
		}
		decoded, rErr := io.ReadAll(io.LimitReader(zr, crawl.MaxMaxBytes+1))
		cErr := zr.Close()
		if rErr != nil || cErr != nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "invalid_artifact_blob"})
			return http.StatusUnprocessableEntity
		}
		if len(decoded) > crawl.MaxMaxBytes {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "artifact_too_large"})
			return http.StatusUnprocessableEntity
		}
		if contentSHA != "" {
			cSum := sha256.Sum256(decoded)
			if hex.EncodeToString(cSum[:]) != contentSHA {
				writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "content_sha256_mismatch"})
				return http.StatusUnprocessableEntity
			}
		}
	}
	s.storeBlob(storedBlob{
		sha256:        blobSHA,
		contentSHA256: contentSHA,
		gzBytes:       gzBytes,
		storedAt:      time.Now(),
	})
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
	rawRetry := make([]int64, len(reply.Results))
	for i := range reply.Results {
		reply.Results[i].ID = dispatchedReqs[i].ID
		reply.Results[i].URL = dispatchedReqs[i].URL
		rawRetry[i] = reply.Results[i].RetryAfterMs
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

	s.completePending(jobID, jobNonce, siteID, jobOutcome{reply: reply, retryAfterMs: rawRetry, raw: string(decoded)})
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

	select {
	case pj.doneCh <- out:
	default:
	}
}

// ListAgents returns fleet status across all currently connected WebSocket workers.
func (s *Server) ListAgents() map[string]any {
	s.mu.Lock()
	rawList := make([]AgentInfo, 0, len(s.agents))
	viewNodes := make([]fleet.ViewNode, 0, len(s.agents))
	for _, sess := range s.agents {
		sess.mu.Lock()
		info := AgentInfo{
			SiteID:             sess.siteID,
			Arch:               sess.arch,
			Version:            sess.version,
			BrowserVersion:     sess.browserVersion,
			BrowserSandbox:     sess.browserSandbox,
			BrowserConfinement: sess.browserConfinement,
			Capabilities:       append([]string(nil), sess.capabilities...),
			Busy:               len(sess.running) > 0,
			MaxJobs:            fleet.ClampMaxJobs(sess.maxJobs),
			ActiveJobs:         len(sess.running),
			ConnectedAt:        sess.connectedAt.UnixMilli(),
			JobsOK:             sess.jobsOK,
			JobsErr:            sess.jobsErr,
		}
		if !sess.lastJobAt.IsZero() {
			info.LastJobAt = sess.lastJobAt.UnixMilli()
		}
		pubIP := sess.publicIP
		sess.mu.Unlock()
		rawList = append(rawList, info)
		viewNodes = append(viewNodes, fleet.ViewNode{SiteID: info.SiteID, PublicIP: pubIP})
	}
	s.mu.Unlock()
	order, distinctIPs := fleet.ViewOrder(viewNodes)
	list := make([]AgentInfo, len(order))
	for i, idx := range order {
		list[i] = rawList[idx]
	}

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
		"distinctPublicIps":        distinctIPs,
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

type suppressHistoryCtxKey struct{}

// withSuppressHistory marks ctx so DispatchOrFallback skips recording fetch history events.
func withSuppressHistory(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, suppressHistoryCtxKey{}, true)
}

func historySuppressed(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(suppressHistoryCtxKey{}).(bool)
	return v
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
		dispAttrs["url.full"] = call.Requests[0].URL
	}
	dispCtx, dispSpan, dispTC := otel.StartChildSpan(ctx, s.cfg.OtelExporter, "edgefetch.dispatch", 3, dispAttrs)
	defer func() {
		if err == nil && status >= 200 && status < 400 {
			if len(reply.Trace) == 0 {
				reply.Trace = crawl.CollectBatchTrace(reply.Results)
			}
			if bypassHost := crawl.BatchRobotsBypassHostFromResults(reply.Results); bypassHost != "" {
				dispSpan.SetAttribute("edgefetch.robots.bypassed", true)
				dispSpan.SetAttribute("edgefetch.robots.bypass_host", bypassHost)
			}
		}
		if !historySuppressed(ctx) {
			s.recordFetches(target, via, status, reply)
		} else if s.store != nil {
			if bypassHost := crawl.BatchRobotsBypassHostFromResults(reply.Results); bypassHost != "" {
				s.store.AppendEvents(hubevent.Event{
					Level:    hubevent.Warn,
					Category: "crawl",
					Name:     "robots_bypass_used",
					Summary:  "Owner-allowlisted robots.txt bypass used for " + strings.ReplaceAll(bypassHost, ",", ", "),
					Details:  map[string]any{"hosts": bypassHost, "source": "", "via": via},
				})
			}
		}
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

	hopped := traceHdr != nil && strings.TrimSpace(traceHdr.Get("X-EdgeFetch-Peer-Hop")) != ""
	d := newNodeDispatch(dispCtx, s, call, preferredSite, traceMap, !hopped && len(s.cfg.PeerURLs) > 0)
	return d.run(target, cloneHeaderWithTrace(traceHdr, traceMap))
}

// dispatchToSessionRaw runs call on sess in the slot assignRound claimed for it, and frees the slot when the job ends.
func (s *Server) dispatchToSessionRaw(ctx context.Context, sess *agentSession, slot *agent.JobShape, call crawl.FetchCall, traceMap map[string]string) (crawl.FetchReply, []int64, error) {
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

	var policy *nodecall.UploadPolicy
	if call.Options.IncludeBody {
		policy = &nodecall.UploadPolicy{Mode: "r2", Retention: nodecall.Transient, MaxContentBytes: crawl.MaxMaxBytes}
		owner := s.setOwnerFor(ctx, call)
		if owner != "" {
			policy.Sets = &nodecall.SetLimit{MaxBytes: artifactset.MaxBytes}
		}
		sess.mu.Lock()
		policy = policy.For(sess.node())
		sess.mu.Unlock()
		if policy != nil && policy.Sets != nil {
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
		if jobBypass := s.authorizedJobBypassHosts(ctx, call.Requests); len(jobBypass) > 0 {
			env["robotsBypassHosts"] = jobBypass
		}
	}
	if policy != nil {
		env["artifacts"] = policy
	}
	frame, err := json.Marshal(env)
	if err != nil {
		return crawl.FetchReply{}, nil, err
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
		return crawl.FetchReply{}, nil, werr
	}

	select {
	case out := <-pj.doneCh:
		return out.reply, out.retryAfterMs, out.err
	case <-dctx.Done():
		return crawl.FetchReply{}, nil, dctx.Err()
	}
}

func allowAgentDispatchURL(u *url.URL) error {
	if u == nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return errors.New("only http/https URLs without credentials permitted")
	}
	return nil
}

func (s *Server) handleCallerFetch(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, crawl.MaxCallBodyBytes))
	if err != nil {
		if tooLarge := (*http.MaxBytesError)(nil); errors.As(err, &tooLarge) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "payload_too_large"})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_json"})
		return
	}
	query := r.URL.Query()
	raw, refusal := fetchtool.ReadRaw(fetchtool.RawAsk{
		Batch:      r.URL.Path == "/fetch/batch",
		Target:     query.Get("target"),
		Site:       query.Get("site"),
		Artifacts:  query.Get("artifacts"),
		Hydrate:    query.Get("hydrate"),
		OwnCrawler: s.cfg.FallbackCrawler != nil,
		HasCookie:  strings.TrimSpace(r.Header.Get("Cookie")+r.Header.Get("Cookie2")) != "",
	}, string(body), time.Now())
	if refusal != nil {
		if refusal.RetryAfterSec > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(refusal.RetryAfterSec))
		}
		writeJSON(w, refusal.Status, refusal.Body)
		return
	}
	target, site := raw.Target, raw.Site

	callBody := body
	if raw.Body != "" {
		callBody = []byte(raw.Body)
	}
	var call crawl.FetchCall
	if err := json.Unmarshal(callBody, &call); err != nil {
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
		if sec := retryAfterSeconds(err); sec > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(sec))
		}
		writeJSON(w, status, dispatchErrorBody(err))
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

func extractCallerToken(r *http.Request) string {
	return hubrules.PresentedToken(r.Header.Get("Authorization"), r.Header.Get("X-Api-Key"))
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
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "no-store")
	}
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
