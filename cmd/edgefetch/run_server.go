package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/errorreport"
	"github.com/bartrumb/edgefetch/v2/internal/hub"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubauth"
	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/socks5"
)

// serverRun is a process that listens for requests: a crawl server, a hub, or either of them with an agent.
type serverRun struct {
	deps  mainDeps
	args  []string
	modes runtimeModes
	// addon holds the add-on's options when the process is a hub in a Home Assistant add-on, and is nil otherwise.
	addon           *agent.AddonOptions
	supervisorToken string
	hubTr           *http.Transport
	log             *slog.Logger

	addr, callerToken string
	publicOrigin      string
	allowUnauth       bool
	userAgent         string
	agentCfg          agent.Config // only set when an agent runs as well

	allowPrivate bool
	allow        func(*url.URL) error
	crawlTr      *http.Transport
	egressProxy  *socks5.Proxy
	bypassHosts  []string

	// crawler is nil in a hub that leaves all fetching to its nodes.
	crawler   *crawl.Crawler
	otelExp   *otel.Exporter
	botSigner *botauth.Signer
	goHub     *hub.Server

	siteTokens                 map[string]string
	sharedAgentToken, mcpToken string
}

// run returns the exit code of the process. Everything that can be wrong with the settings is checked before it listens.
func (r *serverRun) run(ctx context.Context) int {
	defer r.close()
	if !r.readAddress() || !r.readUserAgent() || !r.readCrawlPolicy() || !r.startCrawler() || !r.readHubTokens() || !r.readPublicOrigin() {
		return 2
	}
	ln, err := r.listen()
	if err != nil {
		r.log.Error("listen", slog.String("addr", r.addr), slog.String("error", err.Error()))
		return 1
	}
	if !r.dropPrivileges() {
		_ = ln.Close()
		return 2
	}
	handler := r.newHandler(ln.Addr())
	if handler == nil {
		_ = ln.Close()
		return 2
	}
	return r.serve(ctx, ln, handler)
}

func (r *serverRun) close() {
	if r.goHub != nil {
		_ = r.goHub.Close()
	}
	if r.otelExp != nil {
		_ = r.otelExp.Close()
	}
	if r.crawler != nil {
		_ = r.crawler.Close()
	}
}

// readAddress decides where to listen and which token callers need.
func (r *serverRun) readAddress() bool {
	port := firstNonEmpty(r.deps.getenv("PORT"), "8080")
	r.callerToken = r.deps.firstEnv("EDGEFETCH_CALLER_TOKEN", "CALLER_TOKEN", "EDGEFETCH_SERVER_TOKEN", "CRAWLER_TOKEN")
	if r.addon != nil {
		return r.readAddonAddress(port)
	}
	r.addr = firstNonEmpty(flagValue(r.args, "--addr="), r.deps.getenv("EDGEFETCH_BIND_ADDR"), ":"+port)
	r.allowUnauth = hasFlag(r.args, "--allow-unauthenticated") || isTruthyEnv(r.deps.getenv("EDGEFETCH_ALLOW_UNAUTHENTICATED"))
	if err := validateServerSecurity(r.addr, r.callerToken, r.allowUnauth); err != nil {
		r.log.Error("server_security_config", slog.String("error", err.Error()))
		return false
	}
	return true
}

// readAddonAddress is readAddress for a hub in a Home Assistant add-on.
//
// SECURITY INVARIANT: such a hub MUST refuse to start without a configured caller_key (>= 24 Unicode characters). Never
// generate a secret for it, and never permit the unauthenticated or loopback bypass.
func (r *serverRun) readAddonAddress(port string) bool {
	r.callerToken = strings.TrimSpace(firstNonEmpty(r.callerToken, r.addon.CallerKey))
	if r.callerToken == "" {
		r.log.Error("hub_caller_key_required", slog.String("error", "caller_key is required in hub mode (at least 24 characters); configure caller_key in the Home Assistant add-on options"))
		return false
	}
	if utf8.RuneCountInString(r.callerToken) < agent.MinTokenLength {
		r.log.Error("hub_caller_key_invalid", slog.String("error", fmt.Sprintf("caller_key must be at least %d characters", agent.MinTokenLength)))
		return false
	}
	if r.addr = strings.TrimSpace(r.deps.haTestBindAddr); r.addr != "" {
		return true
	}
	addr, err := resolveHAHubBindAddr(port, r.deps.interfaceAddrs)
	if err != nil {
		r.log.Error("hub_supervisor_network_required", slog.String("error", err.Error()))
		return false
	}
	r.addr = addr
	return true
}

func (r *serverRun) readUserAgent() bool {
	addonDefault := ""
	if r.addon != nil {
		addonDefault = r.addon.UserAgent
	}
	r.userAgent = firstNonEmpty(r.deps.firstEnv("EDGEFETCH_USER_AGENT", "USER_AGENT", "CRAWLER_USER_AGENT"), addonDefault, crawl.DefaultUserAgent)
	if err := crawl.ValidateUserAgent(r.userAgent); err != nil {
		r.log.Error("invalid_user_agent", slog.String("error", err.Error()))
		return false
	}
	return true
}

// readCrawlPolicy decides which addresses may be fetched, and through which proxy.
func (r *serverRun) readCrawlPolicy() bool {
	// SECURITY INVARIANT: a hub in a Home Assistant add-on NEVER fetches from private, LAN or Supervisor addresses, even
	// with --allow-private or EDGEFETCH_ALLOW_PRIVATE_ORIGIN.
	r.allowPrivate = r.addon == nil && shouldAllowPrivateOrigin(r.args, r.deps.getenv)
	if r.modes.agent {
		cfg, err := agent.LoadConfigFrom(r.deps.haPath, withMaxJobsFlag(r.args, r.deps.getenv))
		if err != nil {
			r.log.Error("hybrid_agent_config", slog.String("error", err.Error()))
			return false
		}
		r.agentCfg = cfg
		r.allow, r.crawlTr = newAgentCrawlPolicy(r.allowPrivate, cfg.AllowedHosts, cfg.HubURLs, 60*time.Second, 2)
	} else {
		r.allow, r.crawlTr = resolveCrawlPolicy(r.allowPrivate, 60*time.Second, 2)
		if r.addon != nil && len(r.addon.AllowedHosts) > 0 {
			r.allow = crawl.WithAllowedHosts(r.allow, r.addon.AllowedHosts)
		}
	}
	proxy, err := resolveEgressProxy(flagValue(r.args, proxyFlagPrefix), r.deps.getenv)
	if err != nil {
		r.log.Error("egress_proxy_config", slog.String("error", err.Error()))
		return false
	}
	r.egressProxy = proxy
	configureOriginHTTPProtocol(r.crawlTr, originHTTP2Enabled(r.deps.getenv))
	applyEgressProxy(r.crawlTr, proxy, r.allowPrivate, r.agentCfg.HubURLs)
	if proxy != nil {
		r.log.Info("egress_proxy", slog.String("proxy", egressProxyLabel(proxy)), slog.Bool("remote_dns", proxy.RemoteDNS()))
	}
	r.bypassHosts = r.robotsBypassHosts()
	return true
}

func (r *serverRun) robotsBypassHosts() []string {
	hosts := mcpfed.NormalizeRobotsBypassHosts(splitCSV(r.deps.firstEnv("EDGEFETCH_ROBOTS_BYPASS_HOSTS", "ROBOTS_BYPASS_HOSTS", "CRAWLER_ROBOTS_BYPASS_HOSTS")))
	if len(hosts) == 0 && len(r.agentCfg.RobotsBypassHosts) > 0 {
		hosts = mcpfed.NormalizeRobotsBypassHosts(r.agentCfg.RobotsBypassHosts)
	}
	if len(hosts) == 0 && r.addon != nil && len(r.addon.RobotsBypassHosts) > 0 {
		hosts = mcpfed.NormalizeRobotsBypassHosts(r.addon.RobotsBypassHosts)
	}
	return hosts
}

func (r *serverRun) startCrawler() bool {
	getenv := r.deps.getenv
	if !r.modes.hub || r.modes.agent || !isTruthyEnv(getenv("EDGEFETCH_DISABLE_FALLBACK_CRAWLER")) {
		r.crawler = crawl.NewCrawler(r.crawlTr, r.allow, r.userAgent, r.log)
		attachBrowserEgress(r.crawler, r.egressProxy)
	}
	service := "edgefetch-server"
	if r.modes.hub {
		service = "edgefetch-go-hub"
	}
	r.otelExp = otel.NewExporterFromEnv(getenv, service, agent.Version, r.hubTr)
	if r.modes.hub && r.otelExp == nil && !errorreport.DoNotTrack(getenv("DO_NOT_TRACK")) {
		r.otelExp = otel.NewStandbyDevTelemetryExporter(getenv, service, agent.Version, r.hubTr)
	}
	if r.crawler != nil {
		r.crawler.SetRobotsBypassHosts(r.bypassHosts)
		r.crawler.SetAllowNoSandboxBrowser(r.agentCfg.AllowNoSandboxBrowser || (r.addon != nil && r.addon.AllowNoSandboxBrowser) || isTruthyEnv(getenv("EDGEFETCH_ALLOW_NO_SANDBOX")))
		r.crawler.SetDisableInteractJS(r.agentCfg.DisableInteractJS || (r.addon != nil && r.addon.DisableInteractJS) || resolveDisableInteractJS(getenv, r.args))
		r.crawler.SetOtelExporter(r.otelExp)
	}
	if r.modes.hub {
		signer, err := configureCrawlerBotAuth(r.crawler, r.agentCfg.HubURLs, getenv, r.log)
		if err != nil {
			return false
		}
		r.botSigner = signer
	}
	return true
}

// readHubTokens reads the tokens that nodes and MCP clients use with a hub.
func (r *serverRun) readHubTokens() bool {
	if !r.modes.hub {
		return true
	}
	tokens, err := hub.ParseAgentTokensJSON(r.deps.firstEnv("EDGEFETCH_AGENT_TOKENS", "AGENT_TOKENS"))
	if err != nil {
		r.log.Error("hub_agent_tokens_config", slog.String("error", err.Error()))
		return false
	}
	r.siteTokens = tokens
	tooShort := func(token string) bool { return token != "" && utf8.RuneCountInString(token) < agent.MinTokenLength }
	if r.sharedAgentToken = r.deps.firstEnv("EDGEFETCH_AGENT_TOKEN", "AGENT_TOKEN"); tooShort(r.sharedAgentToken) {
		r.log.Error("hub_agent_token_config", slog.String("error", "EDGEFETCH_AGENT_TOKEN must be at least 24 characters"))
		return false
	}
	if r.mcpToken = strings.TrimSpace(r.deps.getenv("MCP_TOKEN")); tooShort(r.mcpToken) {
		r.log.Error("hub_mcp_token_config", slog.String("error", "MCP_TOKEN must be at least 24 characters"))
		return false
	}
	return true
}

// readPublicOrigin reads the hub's public address. A value that is not an origin stops the start, because the hub
// would otherwise publish sign-in and API addresses the operator did not mean.
func (r *serverRun) readPublicOrigin() bool {
	raw := strings.TrimSpace(r.deps.getenv("EDGEFETCH_PUBLIC_ORIGIN"))
	if !r.modes.hub || raw == "" {
		return true
	}
	origin, _, _ := hubrules.ParsePublicOrigin(raw)
	if origin == "" {
		r.log.Error("hub_public_origin_config", slog.String("error", "EDGEFETCH_PUBLIC_ORIGIN must be an http:// or https:// origin with a valid host and port, such as https://hub.example.com"))
		return false
	}
	r.publicOrigin = origin
	return true
}

func (r *serverRun) listen() (net.Listener, error) {
	ln, err := net.Listen("tcp", r.addr)
	if err != nil || !r.modes.hub {
		return ln, err
	}
	maxTotal, _ := strconv.Atoi(r.deps.firstEnv("EDGEFETCH_MAX_TOTAL_SOCKETS", "EDGEFETCH_MAX_CONNECTIONS_TOTAL"))
	maxPerIP, _ := strconv.Atoi(r.deps.firstEnv("EDGEFETCH_MAX_ESTABLISHED_SOCKETS_PER_IP", "EDGEFETCH_MAX_CONNECTIONS_PER_IP"))
	return hubauth.WrapListener(ln, hubauth.ConnGuardOptions{MaxTotal: maxTotal, MaxPerIP: maxPerIP}), nil
}

func (r *serverRun) hubDataDir() string {
	dir := strings.TrimSpace(r.deps.getenv("EDGEFETCH_DATA_DIR"))
	if dir == "" && r.addon != nil {
		dir = filepath.Join(filepath.Dir(r.deps.haPath), "hub")
	}
	return dir
}

// dropPrivileges gives up root. It runs after /data/options.json is read and the port is bound, and before the hub creates
// its files: the unprivileged UID 65532 then owns /data/hub, while /data/options.json stays unreadable (0600 root:root).
func (r *serverRun) dropPrivileges() bool {
	haPath := r.deps.haPath
	if err := r.deps.lockDownSecrets(haPath); err != nil {
		r.log.Error("lockdown_secrets", slog.String("error", err.Error()))
		return false
	}
	if r.addon != nil {
		if err := r.deps.prepareHubDataDir(filepath.Dir(haPath), r.hubDataDir()); err != nil {
			r.log.Error("hub_prepare_data_dir", slog.String("error", err.Error()))
			return false
		}
	}
	if err := r.deps.dropRoot(); err != nil {
		r.log.Error("drop_privileges", slog.String("error", err.Error()))
		return false
	}
	if err := r.deps.verifySecretsUnreadable(haPath); err != nil {
		r.log.Error("secrets_readable_after_drop_root", slog.String("error", err.Error()))
		return false
	}
	return true
}

// newHandler returns nil if the hub cannot authenticate anybody.
func (r *serverRun) newHandler(boundAddr net.Addr) http.Handler {
	if !r.modes.hub {
		var srvOpts crawl.ServerOptions
		if strings.TrimSpace(r.callerToken) == "" {
			if r.allowUnauth {
				srvOpts.AllowContainerHost = true
			} else if tcpAddr, ok := boundAddr.(*net.TCPAddr); ok && tcpAddr.Port > 0 {
				srvOpts.AllowedLoopbackPort = strconv.Itoa(tcpAddr.Port)
			}
		}
		return crawl.NewAuthenticatedHandler(r.crawler, r.allow, r.callerToken, srvOpts)
	}
	r.goHub = hub.NewServer(r.hubConfig(boundAddr))
	if err := r.goHub.AuthSetupError(); err != nil {
		r.log.Error("hub_not_started", slog.String("error", "sign-in setup failed: "+err.Error()))
		return nil
	}
	return r.goHub
}

func (r *serverRun) hubConfig(boundAddr net.Addr) hub.Config {
	getenv := r.deps.getenv
	operatorTr := r.hubTr
	if r.addon != nil {
		operatorTr = newCrawlTransport(90*time.Second, 2)
		configureOriginHTTPProtocol(operatorTr, originHTTP2Enabled(getenv))
	}
	allowedLoopbackPort := ""
	if strings.TrimSpace(r.callerToken) == "" && strings.TrimSpace(r.mcpToken) == "" && !r.allowUnauth {
		if tcpAddr, ok := boundAddr.(*net.TCPAddr); ok && tcpAddr.Port > 0 {
			allowedLoopbackPort = strconv.Itoa(tcpAddr.Port)
		}
	}
	return hub.Config{
		CallerToken:         r.callerToken,
		McpToken:            r.mcpToken,
		AgentToken:          r.sharedAgentToken,
		AgentTokens:         r.siteTokens,
		AllowedLoopbackPort: allowedLoopbackPort,
		AllowLoopbackMCP:    isTruthyEnv(getenv("EDGEFETCH_ALLOW_LOOPBACK_MCP")),
		PeerURLs:            splitCSV(getenv("EDGEFETCH_PEERS")),
		PeerToken:           firstNonEmpty(getenv("EDGEFETCH_PEER_TOKEN"), r.callerToken),
		OperatorClient: &http.Client{
			Timeout:   35 * time.Second,
			Transport: operatorTr,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		FallbackCrawler:    r.crawler,
		BotSigner:          r.botSigner,
		BotContactURL:      getenv("BOT_CONTACT_URL"),
		UserAgent:          r.userAgent,
		Allow:              r.allow,
		Logger:             r.log,
		OtelExporter:       r.otelExp,
		DataDir:            r.hubDataDir(),
		SessionSecret:      r.deps.firstEnv("EDGEFETCH_SESSION_SECRET", "SESSION_SECRET"),
		VaultMasterKey:     r.deps.firstEnv("EDGEFETCH_VAULT_MASTER_KEY", "VAULT_MASTER_KEY"),
		PublicOrigin:       r.publicOrigin,
		TrustProxy:         isTruthyEnv(getenv("EDGEFETCH_TRUST_PROXY")),
		TrustFly:           isTruthyEnv(getenv("EDGEFETCH_TRUST_FLY_CLIENT_IP")),
		DisableOAuth:       r.addon != nil,
		DisableUpdateCheck: isTruthyEnv(getenv("EDGEFETCH_DISABLE_UPDATE_CHECK")),
		RobotsBypassHosts:  r.bypassHosts,
		RedirectAllowlist:  hubauth.ParseRedirectAllowlist(getenv("OAUTH_REDIRECT_ALLOWLIST")),
		Getenv:             getenv,
	}
}

// serve answers requests until ctx ends or the server fails. It then waits for open requests and for the agent.
func (r *serverRun) serve(ctx context.Context, ln net.Listener, handler http.Handler) int {
	srv := newHTTPServer(r.addr, handler)
	if r.modes.hub {
		// Keep long-lived /agent/ws WebSockets alive past the 30s HTTP ReadTimeout.
		srv.ReadTimeout = 0
		hubauth.TrackConnState(srv, hubauth.ConnGuardOptions{})
	}
	failed := make(chan error, 1)
	go func() {
		r.log.Info("listening",
			slog.String("addr", ln.Addr().String()),
			slog.Bool("hub_mode", r.modes.hub),
			slog.Bool("hybrid_agent", r.modes.agent),
			slog.Int("gomaxprocs", runtime.GOMAXPROCS(0)),
			slog.String("go", runtime.Version()))
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			r.log.Error("server", slog.String("error", err.Error()))
			failed <- err
		}
	}()
	discoveryUUID := r.announce(ctx, ln.Addr())
	if r.deps.onListen != nil {
		r.deps.onListen(ln.Addr())
	}
	var agentDone sync.WaitGroup
	if r.modes.agent {
		agentDone.Add(1)
		go func() {
			defer agentDone.Done()
			r.runHybridAgent(ctx)
		}()
	}

	exitCode := 0
	select {
	case <-ctx.Done():
	case <-failed:
		exitCode = 1
	}
	r.log.Info("shutting down")
	if discoveryUUID != "" {
		retractSupervisorDiscovery(r.deps.supervisorClient, r.deps.supervisorURL, r.supervisorToken, discoveryUUID, r.log)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		r.log.Error("shutdown", slog.String("error", err.Error()))
	}
	agentDone.Wait()
	return exitCode
}

// announce tells Home Assistant where the add-on's hub listens. It returns the ID to take the message back with.
func (r *serverRun) announce(ctx context.Context, addr net.Addr) string {
	if r.addon == nil || r.supervisorToken == "" {
		return ""
	}
	host, err := r.deps.supervisorHostname()
	if err != nil {
		r.log.Warn("supervisor_discovery_hostname_failed", slog.String("error", err.Error()))
		return ""
	}
	port := 8080
	if tcpAddr, ok := addr.(*net.TCPAddr); ok && tcpAddr.Port > 0 {
		port = tcpAddr.Port
	}
	return announceSupervisorDiscovery(ctx, r.deps.supervisorClient, r.deps.supervisorURL, r.supervisorToken, host, port, r.log)
}

func (r *serverRun) runHybridAgent(ctx context.Context) {
	siteLog := r.log.With(slog.String("site", r.agentCfg.SiteID))
	if err := r.deps.runAgent(ctx, r.agentCfg, r.crawler, r.allow, r.hubTr, siteLog, agent.RuntimeOpts{}); err != nil {
		siteLog.Error("hybrid_agent_stopped", slog.String("error", err.Error()))
	}
}
