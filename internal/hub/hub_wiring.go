package hub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubauth"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubstore"
	"github.com/bartrumb/edgefetch/v2/internal/hubevent"
	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/release"
	"github.com/coder/websocket"
)

func resolveOrInitHubID(store *hubstore.Store) string {
	if store != nil {
		if raw, ok := store.GetSetting("hub_id"); ok {
			clean := strings.TrimSpace(raw)
			if strings.HasPrefix(clean, "efhub_") && len(clean) >= 18 && len(clean) <= 64 {
				return clean
			}
		}
	}
	var b [12]byte
	_, _ = rand.Read(b[:])
	id := "efhub_" + hex.EncodeToString(b[:])
	if store != nil {
		store.SetSetting("hub_id", id)
	}
	return id
}

// hubWiring holds what the parts of a hub share while they are set up.
type hubWiring struct {
	s *Server
	// getenv is the process environment unless the server's configuration brings its own.
	getenv       func(string) string
	dataDir      string
	client       *http.Client
	publicOrigin string
	// sessionSecret and vaultKey are empty when the operator sets none.
	sessionSecret, vaultKey string
}

func (s *Server) initSubsystems() {
	w := s.newWiring()
	w.openStores()
	s.configuredOrigin = w.publicOrigin
	w.startTrackerList()
	bypassHosts := w.loadRobotsBypass()
	w.startAuth()
	s.routes = NewRouteHandler(w.routeDeps(bypassHosts))
}

func (s *Server) newWiring() *hubWiring {
	w := &hubWiring{s: s, getenv: s.cfg.Getenv, dataDir: strings.TrimSpace(s.cfg.DataDir), client: s.cfg.OperatorClient}
	if w.getenv == nil {
		w.getenv = os.Getenv
	}
	if w.dataDir == "" && s.cfg.Getenv != nil {
		w.dataDir = strings.TrimSpace(s.cfg.Getenv("EDGEFETCH_DATA_DIR"))
	}
	if w.client == nil {
		w.client = &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	// Only a canonical origin is kept: it is written into OAuth metadata, the API description and links.
	if raw := strings.TrimSpace(s.cfg.PublicOrigin); raw != "" {
		if w.publicOrigin, _, _ = hubrules.ParsePublicOrigin(raw); w.publicOrigin == "" {
			s.log.Error("hub_public_origin_ignored", slog.String("error", "PublicOrigin is not an http(s) origin; the address of each request is used instead"))
		}
	}
	if w.publicOrigin == "" {
		w.publicOrigin = hubauth.ResolveConfiguredPublicOrigin(w.getenv)
	}
	w.sessionSecret = firstNonEmpty(s.cfg.SessionSecret, w.getenv("SESSION_SECRET"), w.getenv("EDGEFETCH_SESSION_SECRET"))
	w.vaultKey = firstNonEmpty(s.cfg.VaultMasterKey, w.getenv("VAULT_MASTER_KEY"), w.getenv("EDGEFETCH_VAULT_MASTER_KEY"))
	return w
}

// openStores opens the hub's files, or keeps everything in memory if the data folder cannot be used.
func (w *hubWiring) openStores() {
	s := w.s
	store, err := hubstore.NewStore(w.dataDir, s.maxBlobCap)
	if err != nil {
		store, _ = hubstore.NewStore("", s.maxBlobCap)
	}
	s.store = store
	s.searchState = hubstore.NewSearchState(w.dataDir)
	s.hubID = resolveOrInitHubID(store)

	if !s.cfg.NoLocalCollections {
		colIdx, err := hubstore.NewCollectionIndex(w.dataDir)
		if err != nil {
			colIdx, _ = hubstore.NewCollectionIndex("")
		}
		s.colIndex = colIdx
	}
}

func (w *hubWiring) startTrackerList() {
	s := w.s
	tm, tmErr := hubstore.NewTrackerManager(hubstore.TrackerConfig{
		Store:        s.store,
		Client:       w.client,
		PublicOrigin: w.publicOrigin,
		Getenv:       w.getenv,
		OnUpdate:     s.broadcastTrackerList,
	})
	if tmErr == nil && tm != nil {
		s.trackerMgr = tm
		bgCtx, cancel := context.WithCancel(context.Background())
		s.bgCancel = cancel
		tm.StartBackground(bgCtx)
	}
}

// loadRobotsBypass combines the hosts from the configuration with those that the admin saved, and returns them.
func (w *hubWiring) loadRobotsBypass() []string {
	s := w.s
	rawStartupBypass := s.cfg.RobotsBypassHosts
	if len(rawStartupBypass) == 0 {
		rawStartupBypass = splitCSV(firstNonEmpty(w.getenv("EDGEFETCH_ROBOTS_BYPASS_HOSTS"), w.getenv("ROBOTS_BYPASS_HOSTS"), w.getenv("CRAWLER_ROBOTS_BYPASS_HOSTS")))
	}
	var storedBypassRec mcpfed.StoredRobotsBypassRecord
	if s.store != nil {
		if rawSetting, ok := s.store.GetSetting(mcpfed.RobotsBypassSettingKey); ok {
			storedBypassRec = mcpfed.ParseStoredRobotsBypassRecord(rawSetting, false)
		}
	}
	initialBypassView := mcpfed.BuildRobotsBypassView(rawStartupBypass, storedBypassRec)
	s.startupBypassHosts = initialBypassView.EnvHosts
	s.adminBypassRec = storedBypassRec
	s.effectiveBypass = initialBypassView.EffectiveHosts
	if s.cfg.FallbackCrawler != nil {
		s.cfg.FallbackCrawler.SetRobotsBypassHosts(initialBypassView.EffectiveHosts)
	}
	return initialBypassView.EffectiveHosts
}

func (w *hubWiring) gitHubConfig() hubauth.GitHubConfig {
	if w.s.cfg.GitHub.ClientID != "" {
		return w.s.cfg.GitHub
	}
	return hubauth.GitHubConfig{
		ClientID:     strings.TrimSpace(w.getenv("GITHUB_CLIENT_ID")),
		ClientSecret: strings.TrimSpace(w.getenv("GITHUB_CLIENT_SECRET")),
		OwnerID:      strings.TrimSpace(w.getenv("GITHUB_OWNER_ID")),
		OwnerLogin:   strings.TrimSpace(w.getenv("GITHUB_OWNER_LOGIN")),
		SignupMode:   strings.TrimSpace(w.getenv("SIGNUP_MODE")),
		AllowedUsers: strings.TrimSpace(w.getenv("GITHUB_ALLOWED_USERS")),
	}
}

func (w *hubWiring) redirectAllowlist() []string {
	if list := w.s.cfg.RedirectAllowlist; len(list) > 0 {
		return list
	}
	return hubauth.ParseRedirectAllowlist(w.getenv("OAUTH_REDIRECT_ALLOWLIST"))
}

func (w *hubWiring) startAuth() {
	s := w.s
	mcpTok := strings.TrimSpace(s.cfg.McpToken)
	if mcpTok == "" && s.cfg.Getenv != nil {
		mcpTok = strings.TrimSpace(w.getenv("MCP_TOKEN"))
	}
	s.cfg.McpToken = mcpTok
	disabled := strings.TrimSpace(w.getenv("EDGEFETCH_DISABLE_UPDATE_CHECK"))
	authMgr, aErr := hubauth.NewManager(hubauth.Config{
		DataDir:             w.dataDir,
		ServiceName:         "EdgeFetch Hub",
		McpSlug:             "edgefetch",
		HubVersion:          agent.Version,
		CallerToken:         s.cfg.CallerToken,
		McpToken:            mcpTok,
		SessionSecret:       w.sessionSecret,
		VaultMasterKey:      w.vaultKey,
		PublicOrigin:        w.publicOrigin,
		AllowedLoopbackPort: s.cfg.AllowedLoopbackPort,
		TrustProxy:          s.cfg.TrustProxy,
		TrustFly:            s.cfg.TrustFly,
		DisableUpdateCheck:  s.cfg.DisableUpdateCheck || disabled == "1" || strings.EqualFold(disabled, "true"),
		RedirectAllowlist:   w.redirectAllowlist(),
		GitHub:              w.gitHubConfig(),
		Getenv:              w.getenv,
		Logger:              s.log,
		HTTPClient:          w.client,
		OtelExporter:        s.cfg.OtelExporter,
		Callbacks:           s.adminCallbacks(),
	})
	if aErr != nil {
		// Without the manager nobody can be authenticated, so ServeHTTP refuses every request that needs it.
		s.authInitErr = aErr
		s.log.Error("hub_auth_setup_failed", slog.String("error", aErr.Error()))
	} else {
		s.authMgr = authMgr
	}
}

// adminCallbacks is what the admin page can do to the running hub.
func (s *Server) adminCallbacks() hubauth.Callbacks {
	return hubauth.Callbacks{
		GetAdminState:     s.buildAdminState,
		ExecuteAdminFetch: s.executeAdminFetch,
		ClearAffinities:   s.clearAffinities,
		ClearEvents: func(context.Context) error {
			if s.store != nil {
				s.store.ClearEvents()
			}
			return nil
		},
		RefreshTrackerList: func(ctx context.Context) (bool, any, error) {
			if s.trackerMgr == nil {
				return false, nil, nil
			}
			updated, err := s.trackerMgr.RefreshNow(ctx)
			status := s.trackerMgr.Status()
			if updated {
				event, _ := hubevent.Audit("tracker_list_refreshed", map[string]any{
					"version": status["version"], "hostCount": status["hostCount"], "source": "admin_refresh",
				})
				s.recordEvents(event)
			}
			return updated, status, err
		},
		RecordEvent: func(event hubevent.Event) { s.recordEvents(event) },
		OnTelemetryToggle: func(enabled bool) {
			if s.cfg.OtelExporter != nil {
				s.cfg.OtelExporter.SetRuntimeDevTelemetry(enabled)
			}
		},
		SearchMcpRegistry: func(ctx context.Context, query string, remoteOnly bool, limit int) (map[string]any, int) {
			return s.routes.ExecuteDiscoverMcpRegistry(ctx, query, remoteOnly, limit)
		},
		TestConnector: s.testConnector,
		GetRobotsBypass: func(context.Context) (mcpfed.RobotsBypassView, error) {
			return s.currentRobotsBypassView(), nil
		},
		SetRobotsBypass: func(_ context.Context, rawHosts []string, actor string) (mcpfed.RobotsBypassView, *mcpfed.RobotsBypassError, error) {
			return s.updateAdminRobotsBypassHosts(rawHosts, actor)
		},
	}
}

func (s *Server) capabilitiesPayload() map[string]any {
	trackerStatus := map[string]any{"available": false, "reason": "not_loaded"}
	trackerAvail := false
	if s.trackerMgr != nil {
		st := s.trackerMgr.Status()
		trackerStatus = st
		trackerAvail, _ = st["available"].(bool)
	}
	return map[string]any{
		"ok":      true,
		"runtime": "go-hub",
		"version": agent.Version,
		"capabilities": map[string]bool{
			"fetch":           true,
			"scrape":          true,
			"extract":         true,
			"map":             true,
			"crawl":           true,
			"interact":        true,
			"search":          true,
			"jobs":            true,
			"catalog":         true,
			"agent":           true,
			"extractors":      true,
			"mcp":             true,
			"oauth":           true,
			"artifacts":       true,
			"localFallback":   s.cfg.FallbackCrawler != nil,
			"trackerBlocking": trackerAvail,
		},
		"trackerBlocking": trackerStatus,
	}
}

func isLoopbackHostOrIP(raw string) bool {
	host := strings.Trim(strings.ToLower(strings.TrimSpace(raw)), "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isLoopbackRemoteAddr(remoteAddr string) bool {
	raw := strings.TrimSpace(remoteAddr)
	if raw == "" {
		return false
	}
	host, _, err := net.SplitHostPort(raw)
	if err != nil {
		host = raw
	}
	return isLoopbackHostOrIP(host)
}

func isSecureOrLoopbackOrigin(rawOrigin string) bool {
	u, err := url.Parse(strings.TrimSpace(rawOrigin))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Scheme, "https") {
		return true
	}
	if !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	return isLoopbackHostOrIP(u.Hostname())
}

func defaultOriginPort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "wss":
		return "443"
	case "http", "ws":
		return "80"
	default:
		return ""
	}
}

func sameBotAuthOrigin(dirU, originU *url.URL) bool {
	if isLoopbackHostOrIP(originU.Hostname()) && isLoopbackHostOrIP(dirU.Hostname()) {
		return true
	}
	return strings.EqualFold(dirU.Scheme, originU.Scheme) &&
		strings.EqualFold(dirU.Hostname(), originU.Hostname()) &&
		defaultOriginPort(dirU) == defaultOriginPort(originU)
}

func (s *Server) isPeerTransportSecureForBotAuth(r *http.Request, reqOrigin string) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	xfp := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
	if xfp != "" {
		first, _, _ := strings.Cut(xfp, ",")
		return s.cfg.TrustProxy && strings.EqualFold(strings.TrimSpace(first), "https")
	}
	return isLoopbackRemoteAddr(r.RemoteAddr) && isSecureOrLoopbackOrigin(reqOrigin)
}

func (s *Server) sendBotAuthToSession(ctx context.Context, sess *agentSession, reqOrigin string, r *http.Request) {
	if s.cfg.BotSigner == nil || sess == nil || sess.conn == nil {
		return
	}
	seed := s.cfg.BotSigner.SeedB64URL()
	if seed == "" || !s.isPeerTransportSecureForBotAuth(r, reqOrigin) || !isSecureOrLoopbackOrigin(reqOrigin) {
		return
	}
	originU, err := url.Parse(strings.TrimSpace(reqOrigin))
	if err != nil || originU.Scheme == "" || originU.Host == "" {
		return
	}
	dirURL := strings.TrimSpace(s.cfg.BotSigner.DirectoryURL())
	if dirURL == "" {
		dirURL = strings.TrimRight(strings.TrimSpace(reqOrigin), "/") + botauth.DirectoryPath
	}
	dirU, err := url.Parse(dirURL)
	if err != nil || dirU.User != nil || dirU.RawQuery != "" || dirU.Fragment != "" || !isSecureOrLoopbackOrigin(dirURL) || !sameBotAuthOrigin(dirU, originU) {
		return
	}
	frame, err := json.Marshal(map[string]string{
		"type":         "bot_auth",
		"signingKey":   seed,
		"directoryUrl": dirURL,
	})
	if err != nil {
		return
	}
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_ = sess.conn.Write(wctx, websocket.MessageText, frame)
}

func (s *Server) sendTrackerListToSession(ctx context.Context, sess *agentSession) {
	if s.trackerMgr == nil || sess == nil || sess.conn == nil {
		return
	}
	ver, hosts := s.trackerMgr.CurrentList()
	if ver == "" || len(hosts) == 0 {
		return
	}
	frames := hubstore.BuildTrackerListFrames(ver, hosts)
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, fr := range frames {
		if sess.conn.Write(wctx, websocket.MessageText, []byte(fr)) != nil {
			return
		}
	}
}

func (s *Server) broadcastTrackerList(ver string, hosts []string) {
	if ver == "" || len(hosts) == 0 {
		return
	}
	frames := hubstore.BuildTrackerListFrames(ver, hosts)
	s.mu.Lock()
	sessions := make([]*agentSession, 0, len(s.agents))
	for _, sess := range s.agents {
		sessions = append(sessions, sess)
	}
	s.mu.Unlock()
	for _, sess := range sessions {
		go func(target *agentSession) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for _, fr := range frames {
				if target.conn.Write(ctx, websocket.MessageText, []byte(fr)) != nil {
					return
				}
			}
		}(sess)
	}
}

// adminAgent is a node as the dashboard shows it. The address and the Go version are for the owner only.
type adminAgent struct {
	AgentInfo
	PublicIP  string `json:"publicIp,omitempty"`
	GoVersion string `json:"goVersion,omitempty"`
}

// numberEvents gives each event, newest first, an ID that stays the same from one poll to the next. The dashboard uses
// it to keep an opened event open.
func numberEvents(events []map[string]any) []map[string]any {
	var lastTS, sameTS int64
	for _, ev := range slices.Backward(events) {
		ts, _ := ev["ts"].(int64)
		if read, isFloat := ev["ts"].(float64); isFloat { // as it comes back from disk
			ts = int64(read)
		}
		if ts != lastTS {
			lastTS, sameTS = ts, 0
		}
		ev["id"] = ts*1000 + sameTS
		sameTS++
	}
	return events
}

// testConnector lists the tools of one of the caller's connectors, or those of unsaved when it is set. An unsaved one
// passes the same checks as a saved one, but nothing about it is kept.
func (s *Server) testConnector(ctx context.Context, caller hubauth.Principal, id string, unsaved *hubauth.ConnectedMcpServer) (map[string]any, int) {
	routes := s.routes
	if unsaved != nil {
		deps := s.routes.deps
		deps.SaveConnectedMcpTools = nil
		deps.ListConnectedMcp = func(context.Context, string) ([]ConnectedMcpConfig, error) {
			return []ConnectedMcpConfig{{ID: id, Name: unsaved.Name, EndpointURL: unsaved.RemoteURL, Transport: unsaved.Transport, Enabled: true, PlainHeaders: unsaved.Headers}}, nil
		}
		routes = &RouteHandler{
			deps:      deps,
			mem:       s.routes.mem,
			catSt:     s.routes.catSt,
			opCli:     s.routes.opCli,
			pubCli:    s.routes.pubCli,
			salaries:  s.routes.salaries,
			jobs:      s.routes.jobs,
			jobPages:  s.routes.jobPages,
			jobBoards: s.routes.jobBoards,
		}
	}
	// Who is signed in to the dashboard may use their own connectors.
	principal := AuthPrincipal{Authenticated: true, Kind: caller.Kind, UserID: caller.UserID, Role: caller.Role, IsOwner: caller.IsOwner, Scopes: []string{"mcp:call"}}
	out, status := routes.ExecuteFederatedMcpQuery(ctx, map[string]any{"action": "list_tools", "server": id, "refresh": true}, principal)
	if tools, ok := out["tools"].([]any); ok {
		out["toolCount"] = len(tools)
	}
	return out, status
}

func (s *Server) buildAdminState(_ context.Context) (hubauth.AdminHubState, error) {
	fleet := s.ListAgents()
	agentsList, _ := fleet["agents"].([]AgentInfo)
	nodes := make([]adminAgent, 0, len(agentsList))
	vers := make([]release.Node, 0, len(agentsList))
	now := time.Now()
	s.mu.Lock()
	for _, a := range agentsList {
		node := adminAgent{AgentInfo: a}
		if sess := s.agents[a.SiteID]; sess != nil {
			sess.mu.Lock()
			node.PublicIP, node.GoVersion = sess.publicIP, sess.goVersion
			sess.mu.Unlock()
		}
		nodes = append(nodes, node)
		vers = append(vers, release.Node{SiteID: a.SiteID, Version: a.Version})
	}
	affList := make([]map[string]any, 0, len(s.affinities))
	for host, aff := range s.affinities {
		if now.Before(aff.expiresAt) {
			affList = append(affList, map[string]any{"host": host, "siteId": aff.siteID, "expiresAt": aff.expiresAt.UnixMilli()})
		}
	}
	s.mu.Unlock()
	var tracker any
	if s.trackerMgr != nil {
		tracker = s.trackerMgr.Status()
	}
	events := []map[string]any{}
	if s.store != nil {
		events = numberEvents(s.store.ListPortalEvents(75, 75))
	}
	connCount, _ := fleet["connected"].(int)
	ipsCount, _ := fleet["distinctPublicIps"].(int)
	return hubauth.AdminHubState{
		Connected:         connCount,
		DistinctPublicIPs: ipsCount,
		Agents:            vers,
		AgentsRaw:         nodes,
		Affinities:        affList,
		TrackerList:       tracker,
		Events:            events,
	}, nil
}

func (s *Server) effectiveRobotsBypassHosts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.effectiveBypass...)
}

// robotsBypassHostsFor is the list that applies to a request: for a relayed one, that of the hub it came from.
func (s *Server) robotsBypassHostsFor(ctx context.Context) []string {
	if c, relayed := relayCallerOf(ctx); relayed {
		return c.RobotsBypassHosts
	}
	return s.effectiveRobotsBypassHosts()
}

func (s *Server) currentRobotsBypassView() mcpfed.RobotsBypassView {
	s.mu.Lock()
	startup := append([]string(nil), s.startupBypassHosts...)
	rec := s.adminBypassRec
	rec.Hosts = append([]string(nil), s.adminBypassRec.Hosts...)
	s.mu.Unlock()
	return mcpfed.BuildRobotsBypassView(startup, rec)
}

func (s *Server) updateAdminRobotsBypassHosts(rawHosts []string, actor string) (mcpfed.RobotsBypassView, *mcpfed.RobotsBypassError, error) {
	actorID := firstNonEmpty(actor, "owner")
	rec, rErr := mcpfed.NewRobotsBypassRecord(rawHosts, actorID, time.Now().UnixMilli())
	if rErr != nil {
		s.recordEvents(hubevent.RobotsBypassRejected(actorID, rErr.Error))
		return mcpfed.RobotsBypassView{}, rErr, nil
	}
	if s.store != nil {
		rawJSON, err := json.Marshal(rec)
		if err != nil {
			return mcpfed.RobotsBypassView{}, nil, err
		}
		s.store.SetSetting(mcpfed.RobotsBypassSettingKey, string(rawJSON))
	}
	s.mu.Lock()
	startup := append([]string(nil), s.startupBypassHosts...)
	s.adminBypassRec = rec
	view := mcpfed.BuildRobotsBypassView(startup, rec)
	s.effectiveBypass = append([]string(nil), view.EffectiveHosts...)
	s.mu.Unlock()

	if s.cfg.FallbackCrawler != nil {
		s.cfg.FallbackCrawler.SetRobotsBypassHosts(view.EffectiveHosts)
	}
	s.recordEvents(hubevent.RobotsBypassUpdated(actorID, view.AdminHosts, len(view.EffectiveHosts)))
	s.log.Info("admin_robots_bypass_updated", "actor", actorID, "admin_hosts", len(view.AdminHosts), "effective_hosts", len(view.EffectiveHosts))
	return view, nil, nil
}

func (s *Server) authorizedJobBypassHosts(ctx context.Context, reqs []crawl.Request) []string {
	eff := s.robotsBypassHostsFor(ctx)
	if len(eff) == 0 {
		return nil
	}
	if slices.Contains(eff, "*") {
		return []string{"*"}
	}
	out := make([]string, 0, len(reqs))
	seen := make(map[string]bool, len(reqs))
	for _, rq := range reqs {
		h := hostOfURL(rq.URL)
		if ch, ok := mcpfed.CanonicalizeHostnameLabels(h); ok {
			h = ch
		}
		if h == "" || seen[h] {
			continue
		}
		if IsRobotBypassedHost(rq.URL, eff) {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out
}

func (s *Server) executeAdminFetch(ctx context.Context, req hubauth.AdminFetchRequest) (int, string, []byte, error) {
	kind := classify.Kind(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = classify.KindScrape
	}
	effBypass := s.effectiveRobotsBypassHosts()
	call := crawl.FetchCall{
		MaxSeconds: 45,
		Options: crawl.Options{
			Concurrency:   1,
			PauseMs:       req.PauseMs,
			PauseJitterMs: req.PauseJitterMs,
			IncludeBody:   req.IncludeBody,
			RespectRobots: crawl.Bool(req.RespectRobots),
		},
		Requests: []crawl.Request{{ID: "admin-1", URL: strings.TrimSpace(req.URL), Kind: kind}},
	}
	if code, msg, ok := crawl.ValidateCallWithBypassHosts(s.cfg.FallbackCrawler, call, s.allow, effBypass); !ok {
		b, _ := json.Marshal(map[string]string{"error": code, "message": msg})
		return http.StatusBadRequest, "hub", b, nil
	}
	rep, via, st, err := s.DispatchOrFallback(ctx, call, req.Target, req.Site, nil)
	if err != nil {
		b, _ := json.Marshal(dispatchErrorBody(err))
		return st, via, b, nil
	}
	b, _ := json.Marshal(rep)
	return http.StatusOK, via, b, nil
}

func (s *Server) clearAffinities(_ context.Context, siteID string) error {
	targetSite := strings.TrimSpace(siteID)
	s.mu.Lock()
	if targetSite == "" {
		s.affinities = make(map[string]affinityEntry)
	} else {
		for h, aff := range s.affinities {
			if aff.siteID == targetSite {
				delete(s.affinities, h)
			}
		}
	}
	s.mu.Unlock()
	return nil
}

// offersNodeProtocol reports whether the client expects the hub to choose the node protocol in its answer.
func offersNodeProtocol(r *http.Request) bool {
	for _, offered := range strings.Split(strings.Join(r.Header.Values("Sec-WebSocket-Protocol"), ","), ",") {
		if strings.TrimSpace(offered) == "edgefetch-agent" {
			return true
		}
	}
	return false
}

// recordEvents adds entries to the activity log, if this hub keeps one.
func (s *Server) recordEvents(events ...hubevent.Event) {
	if s.store != nil && !s.closed.Load() {
		s.store.AppendEvents(events...)
	}
}

func (s *Server) recordFetches(target, via string, status int, reply crawl.FetchReply) {
	if s.store == nil {
		return
	}
	answer := hubevent.Reply{Target: target, Via: via, HTTPStatus: status}
	for _, r := range reply.Results {
		f := hubevent.Fetch{
			ID: r.ID, URL: r.URL, Kind: string(r.Kind), Status: r.Status, Outcome: string(r.Outcome), Problem: r.Problem, Bytes: r.Bytes,
			DurationMs: r.DurationMs, BlockedTrackers: r.BlockedTrackers,
			Timing: hubevent.Timing{
				DNSMs: r.Timing.DNSMs, ConnectMs: r.Timing.ConnectMs, TLSMs: r.Timing.TLSMs, TTFBMs: r.Timing.TTFBMs,
				Reused: r.Timing.Reused, Proto: r.Timing.Proto, RemoteAddr: r.Timing.RemoteAddr,
			},
		}
		for _, step := range r.Trace {
			f.Trace = append(f.Trace, hubevent.Step{Step: step.Step, Host: step.Host})
		}
		answer.Results = append(answer.Results, f)
	}
	s.store.AppendEvents(hubevent.ForReply(answer)...)
}
