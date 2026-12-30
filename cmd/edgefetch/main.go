// Command edgefetch is a minimal-supply-chain web crawler (one Go dependency, with no transitive dependencies)
// that runs in three modes from one static binary:
//   - server mode (default): listens on $EDGEFETCH_BIND_ADDR or :$PORT (GET /healthz, POST /fetch) authenticated via
//     EDGEFETCH_SERVER_TOKEN (unless bound strictly to loopback or EDGEFETCH_ALLOW_UNAUTHENTICATED=1).
//   - agent mode (--mode=agent, EDGEFETCH_MODE=agent, or /data/options.json on Home Assistant OS): opens zero inbound
//     ports; drops root privileges (65532:65532), dials outbound wss:// to AgentHubDO, and executes pull jobs on demand.
//   - one-shot CLI mode (edgefetch scrape <url>, edgefetch doctor, edgefetch version): polite terminal scraper and
//     self-diagnostics tool.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/fallbackroots"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/priv"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
	"github.com/bartrumb/edgefetch/v2/internal/ws"
)

const maxResponseHeaderBytes = 64 << 10 // 64 KiB cap prevents giant origin response headers from exhausting memory.

func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    maxResponseHeaderBytes,
	}
}

const originHTTP2EnvVar = "EDGEFETCH_ORIGIN_HTTP2"

func originHTTP2Enabled(getenv func(string) string) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	return isTruthyEnv(getenv(originHTTP2EnvVar))
}

// configureOriginHTTPProtocol pins origin page fetches to HTTP/1.1 by default (ForceAttemptHTTP2=false,
// non-nil empty TLSNextProto map, and ALPN ["http/1.1"]) because some storefronts and CDNs reject automated
// Go HTTP/2 clients with HTTP 429 while serving HTTP/1.1 normally. Setting EDGEFETCH_ORIGIN_HTTP2=1 restores
// HTTP/2 negotiation without a release.
func configureOriginHTTPProtocol(tr *http.Transport, enableHTTP2 bool) {
	if tr == nil {
		return
	}
	tlsCfg := ws.ClassicTLSConfig()
	if enableHTTP2 {
		tr.ForceAttemptHTTP2 = true
		tr.TLSNextProto = nil
		tr.TLSClientConfig = tlsCfg
		return
	}
	tlsCfg.NextProtos = []string{"http/1.1"}
	tr.ForceAttemptHTTP2 = false
	tr.TLSNextProto = make(map[string]func(string, *tls.Conn) http.RoundTripper)
	tr.TLSClientConfig = tlsCfg
}

func newCrawlTransport(idleTimeout time.Duration, maxIdlePerHost int) *http.Transport {
	tr := &http.Transport{
		Proxy: nil, // Never inherit ambient HTTP_PROXY / HTTPS_PROXY environment variables.
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
			Control:   politeness.RejectNonPublicPeer,
		}).DialContext,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  30 * time.Second,
		ExpectContinueTimeout:  1 * time.Second,
		MaxResponseHeaderBytes: maxResponseHeaderBytes,
		MaxIdleConns:           32,
		MaxIdleConnsPerHost:    maxIdlePerHost,
		IdleConnTimeout:        idleTimeout,
	}
	configureOriginHTTPProtocol(tr, originHTTP2Enabled(os.Getenv))
	return tr
}

func newHubTransport() *http.Transport {
	return newHubTransportWithPool(90*time.Second, 2)
}

func newHubTransportWithPool(idleTimeout time.Duration, maxIdlePerHost int) *http.Transport {
	if idleTimeout <= 0 {
		idleTimeout = 90 * time.Second
	}
	if maxIdlePerHost <= 0 {
		maxIdlePerHost = 2
	}
	return &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  30 * time.Second,
		ExpectContinueTimeout:  1 * time.Second,
		MaxResponseHeaderBytes: maxResponseHeaderBytes,
		MaxIdleConns:           32,
		MaxIdleConnsPerHost:    maxIdlePerHost,
		IdleConnTimeout:        idleTimeout,
		ForceAttemptHTTP2:      true,
		TLSClientConfig:        ws.ClassicTLSConfig(),
	}
}

func shouldAllowPrivateOrigin(args []string, getenv func(string) string) bool {
	if hasFlag(args, "--allow-private") {
		return true
	}
	if getenv != nil && isTruthyEnv(getenv("EDGEFETCH_ALLOW_PRIVATE_ORIGIN")) {
		return true
	}
	return false
}

func parseCanonicalAddr(host string) (netip.Addr, bool) {
	clean := politeness.CanonicalHost(strings.Trim(strings.TrimSpace(host), "[]"))
	if clean == "" {
		return netip.Addr{}, false
	}
	if addr, err := netip.ParseAddr(clean); err == nil {
		return addr.WithZone("").Unmap(), true
	}
	if ip := net.ParseIP(clean); ip != nil {
		if addr, ok := netip.AddrFromSlice(ip); ok {
			return addr.WithZone("").Unmap(), true
		}
	}
	return netip.Addr{}, false
}

func allowHTTPAndHTTPSNoUserInfo(u *url.URL) error {
	if u == nil {
		return errors.New("nil URL")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return fmt.Errorf("only http/https URLs permitted: %s", u.Redacted())
	}
	if u.User != nil {
		return errors.New("URL with user info")
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return errors.New("URL missing host")
	}
	if addr, ok := parseCanonicalAddr(host); ok && addr.IsUnspecified() {
		return fmt.Errorf("unspecified IP host %q not permitted", host)
	}
	if publichost.IsCloudMetadataHost(host) {
		return fmt.Errorf("cloud metadata host %q not permitted", host)
	}
	return nil
}

func isLoopbackHostname(h string) bool {
	clean := politeness.CanonicalHost(strings.Trim(strings.TrimSpace(h), "[]"))
	if clean == "localhost" || strings.HasSuffix(clean, ".localhost") {
		return true
	}
	if addr, ok := parseCanonicalAddr(clean); ok {
		return addr.IsLoopback() || addr.IsUnspecified()
	}
	return false
}

func canonicalPort(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if n, err := strconv.Atoi(p); err == nil && n >= 1 && n <= 65535 {
		return strconv.Itoa(n)
	}
	return p
}

func normalizeURLPort(u *url.URL) string {
	if u == nil {
		return ""
	}
	if p := u.Port(); p != "" {
		return canonicalPort(p)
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

const blockedHubResolveTTL = 30 * time.Second

type blockedHubRule struct {
	authority   string
	host        string
	port        string
	isLoopback  bool
	literalAddr netip.Addr
	lookupFn    func(context.Context, string, string) ([]netip.Addr, error)
	nowFn       func() time.Time

	mu          sync.Mutex
	resolved    bool
	resolvedAt  time.Time
	resolvedIPs []netip.Addr
	resolvedLB  bool
}

func (r *blockedHubRule) ensureResolved() ([]netip.Addr, bool, bool) {
	if r.isLoopback || r.literalAddr.IsValid() || r.host == "" {
		return nil, false, true
	}
	nowFn := r.nowFn
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.resolved && now.Sub(r.resolvedAt) < blockedHubResolveTTL {
		return r.resolvedIPs, r.resolvedLB, true
	}

	lookup := r.lookupFn
	if lookup == nil {
		lookup = net.DefaultResolver.LookupNetIP
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	ips, err := lookup(ctx, "ip", r.host)
	if err != nil {
		return r.resolvedIPs, r.resolvedLB, r.resolved
	}

	var cleanIPs []netip.Addr
	lb := false
	seen := make(map[netip.Addr]struct{}, len(ips))
	for _, ip := range ips {
		clean := ip.WithZone("").Unmap()
		if !clean.IsValid() {
			continue
		}
		if clean.IsLoopback() || clean.IsUnspecified() {
			lb = true
		}
		if _, ok := seen[clean]; !ok {
			seen[clean] = struct{}{}
			cleanIPs = append(cleanIPs, clean)
		}
	}
	if len(cleanIPs) == 0 {
		return r.resolvedIPs, r.resolvedLB, r.resolved
	}
	r.resolvedIPs = cleanIPs
	r.resolvedLB = lb
	r.resolvedAt = now
	r.resolved = true
	return cleanIPs, lb, true
}

// isCloudMetadataAddr reports addresses that hand a machine's own cloud credentials to whoever asks: the link-local range
// (AWS, Google, Azure and others at 169.254.169.254, ECS and EKS next to it), IPv6 transition forms embedding them,
// AWS/Oracle/link-local IPv6 metadata endpoints, Alibaba, and Azure's host agent. --allow-private opens a home or office
// network, never these.
func isCloudMetadataAddr(addr netip.Addr) bool {
	return publichost.IsCloudMetadataAddr(addr)
}

func newAgentPrivateControl(hubURLs []string) func(network, address string, c syscall.RawConn) error {
	return newAgentPrivateControlWithLookup(hubURLs, nil)
}

func newAgentPrivateControlWithLookup(hubURLs []string, lookupFn func(context.Context, string, string) ([]netip.Addr, error)) func(network, address string, c syscall.RawConn) error {
	rules := make([]*blockedHubRule, 0, len(hubURLs))
	for _, hURL := range hubURLs {
		hubParsed, pErr := url.Parse(hURL)
		if pErr != nil {
			continue
		}
		hubHost := politeness.CanonicalHost(hubParsed.Hostname())
		if hubHost == "" {
			continue
		}
		hubPort := normalizeURLPort(hubParsed)
		hubAddr, isLiteral := parseCanonicalAddr(hubHost)
		if !isLiteral {
			hubAddr = netip.Addr{}
		}
		rules = append(rules, &blockedHubRule{
			authority:   hubParsed.Host,
			host:        hubHost,
			port:        hubPort,
			isLoopback:  isLoopbackHostname(hubHost),
			literalAddr: hubAddr,
			lookupFn:    lookupFn,
		})
	}

	return func(_, address string, _ syscall.RawConn) error {
		host, rawPort, err := net.SplitHostPort(address)
		if err != nil {
			return fmt.Errorf("invalid dial address %q: %w", address, err)
		}
		port := canonicalPort(rawPort)
		addr, ok := parseCanonicalAddr(host)
		if !ok {
			return fmt.Errorf("refusing dial to unparseable peer IP %q", host)
		}
		if addr.IsUnspecified() {
			return fmt.Errorf("refusing dial to unspecified IP %q", host)
		}
		if isCloudMetadataAddr(addr) {
			return fmt.Errorf("refusing dial to cloud metadata address %q", host)
		}
		for _, r := range rules {
			if r.port != "" && port != r.port {
				continue
			}
			if r.isLoopback {
				if addr.IsLoopback() {
					return fmt.Errorf("refusing dial to coordination hub loopback authority %q (%s)", r.authority, address)
				}
				continue
			}
			if r.literalAddr.IsValid() {
				if addr == r.literalAddr {
					return fmt.Errorf("refusing dial to coordination hub authority %q (%s)", r.authority, address)
				}
				continue
			}
			resolvedIPs, resolvedLB, ok := r.ensureResolved()
			if !ok {
				return fmt.Errorf("refusing dial: unable to resolve coordination hub %q", r.authority)
			}
			if resolvedLB && addr.IsLoopback() {
				return fmt.Errorf("refusing dial to coordination hub loopback authority %q (%s)", r.authority, address)
			}
			for _, rip := range resolvedIPs {
				if addr == rip {
					return fmt.Errorf("refusing dial to coordination hub authority %q (%s)", r.authority, address)
				}
			}
		}
		return nil
	}
}

func newAgentPrivateTransportWithPool(idleTimeout time.Duration, maxIdlePerHost int, hubURLs []string) *http.Transport {
	if idleTimeout <= 0 {
		idleTimeout = 90 * time.Second
	}
	if maxIdlePerHost <= 0 {
		maxIdlePerHost = 2
	}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
			Control:   newAgentPrivateControl(hubURLs),
		}).DialContext,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  30 * time.Second,
		ExpectContinueTimeout:  1 * time.Second,
		MaxResponseHeaderBytes: maxResponseHeaderBytes,
		MaxIdleConns:           32,
		MaxIdleConnsPerHost:    maxIdlePerHost,
		IdleConnTimeout:        idleTimeout,
	}
	configureOriginHTTPProtocol(tr, originHTTP2Enabled(os.Getenv))
	return tr
}

func withBlockedAuthority(base func(*url.URL) error, hubURL *url.URL) func(*url.URL) error {
	if hubURL == nil {
		return base
	}
	hubHost := politeness.CanonicalHost(hubURL.Hostname())
	hubPort := normalizeURLPort(hubURL)
	if hubHost == "" || hubPort == "" {
		return crawl.WithBlockedHost(base, hubHost)
	}
	hubIsLoopback := isLoopbackHostname(hubHost)
	return func(u *url.URL) error {
		if err := base(u); err != nil {
			return err
		}
		targetHost := politeness.CanonicalHost(u.Hostname())
		targetPort := normalizeURLPort(u)
		hostMatches := targetHost == hubHost || (hubIsLoopback && isLoopbackHostname(targetHost))
		if hostMatches && targetPort == hubPort {
			return fmt.Errorf("refusing recursive fetch of coordination hub %q", hubURL.Host)
		}
		return nil
	}
}

func resolveCrawlPolicy(allowPrivate bool, idleTimeout time.Duration, maxIdlePerHost int) (func(*url.URL) error, *http.Transport) {
	if !allowPrivate {
		return crawl.PublicHTTPS, newCrawlTransport(idleTimeout, maxIdlePerHost)
	}
	return allowHTTPAndHTTPSNoUserInfo, newAgentPrivateTransportWithPool(idleTimeout, maxIdlePerHost, nil)
}

func newAgentCrawlPolicy(allowPrivate bool, allowedHosts, hubURLs []string, idleTimeout time.Duration, maxIdlePerHost int) (func(*url.URL) error, *http.Transport) {
	var baseAllow func(*url.URL) error
	var crawlTr *http.Transport
	if !allowPrivate {
		baseAllow, crawlTr = resolveCrawlPolicy(false, idleTimeout, maxIdlePerHost)
	} else {
		baseAllow = allowHTTPAndHTTPSNoUserInfo
		crawlTr = newAgentPrivateTransportWithPool(idleTimeout, maxIdlePerHost, hubURLs)
	}
	allow := crawl.WithAllowedHosts(baseAllow, allowedHosts)
	for _, hURL := range hubURLs {
		hubParsed, pErr := url.Parse(hURL)
		if pErr != nil || hubParsed.Hostname() == "" {
			continue
		}
		if allowPrivate && isLoopbackHostname(hubParsed.Hostname()) && normalizeURLPort(hubParsed) != "" {
			allow = withBlockedAuthority(allow, hubParsed)
		} else {
			allow = crawl.WithBlockedHost(allow, hubParsed.Hostname())
		}
	}
	return allow, crawlTr
}

type runtimeModes struct {
	server bool
	agent  bool
	hub    bool
	mcp    bool
}

func extractRawMode(args []string) (rawMode string, hasModeFlag bool, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case strings.HasPrefix(a, "--mode="):
			rawMode = strings.TrimPrefix(a, "--mode=")
			hasModeFlag = true
		case strings.HasPrefix(a, "-mode="):
			rawMode = strings.TrimPrefix(a, "-mode=")
			hasModeFlag = true
		case a == "--mode" || a == "-mode":
			hasModeFlag = true
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return "", true, fmt.Errorf("missing value for %s", a)
			}
			i++
			rawMode = args[i]
		case a == "agent" || a == "server" || a == "hub" || a == "controller":
			rawMode = a
		}
	}
	return rawMode, hasModeFlag, nil
}

func isMCPModeFlag(args []string) bool {
	rawMode, hasModeFlag, err := extractRawMode(args)
	if err != nil || !hasModeFlag {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(rawMode), "mcp")
}

func parseRuntimeModesWithAddon(args []string, envMode, haOptionsPath string) (runtimeModes, *agent.AddonOptions, error) {
	rawMode, hasModeFlag, err := extractRawMode(args)
	if err != nil {
		return runtimeModes{}, nil, err
	}
	if !hasModeFlag && rawMode == "" {
		rawMode = strings.TrimSpace(envMode)
	}
	if hasModeFlag && strings.TrimSpace(rawMode) == "" {
		return runtimeModes{}, nil, errors.New("empty --mode value")
	}
	if rawMode != "" {
		var m runtimeModes
		for _, part := range strings.Split(strings.ToLower(rawMode), ",") {
			tok := strings.TrimSpace(part)
			if tok == "" {
				continue
			}
			switch tok {
			case "agent", "worker":
				m.agent = true
			case "hub", "controller":
				m.hub = true
			case "server":
				m.server = true
			case "mcp":
				m.mcp = true
			default:
				return runtimeModes{}, nil, fmt.Errorf("unknown mode %q in %q", tok, rawMode)
			}
		}
		if m.mcp && (m.agent || m.hub || m.server) {
			return runtimeModes{}, nil, fmt.Errorf("invalid mode %q: mcp cannot be combined with other modes", rawMode)
		}
		if m.mcp || m.agent || m.hub || m.server {
			if m.hub && !m.agent && !m.server && !m.mcp && haOptionsPath != "" {
				if opts, ok, aErr := agent.LoadAddonOptions(haOptionsPath); aErr == nil && ok && opts.Mode == "hub" {
					return m, &opts, nil
				}
			}
			return m, nil, nil
		}
		return runtimeModes{}, nil, fmt.Errorf("invalid mode %q", rawMode)
	}
	if haOptionsPath != "" {
		opts, exists, aErr := agent.LoadAddonOptions(haOptionsPath)
		if aErr != nil {
			return runtimeModes{}, nil, aErr
		}
		if exists {
			if opts.Mode == "hub" {
				return runtimeModes{hub: true}, &opts, nil
			}
			return runtimeModes{agent: true}, &opts, nil
		}
	}
	return runtimeModes{server: true}, nil, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func hasFlag(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func flagValue(args []string, prefix string) string {
	for _, a := range args {
		if strings.HasPrefix(a, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(a, prefix))
		}
	}
	return ""
}

const maxJobsFlagPrefix = "--max-jobs="

// withMaxJobsFlag lets --max-jobs=N win over EDGEFETCH_MAX_JOBS, with the same checks.
func withMaxJobsFlag(args []string, getenv func(string) string) func(string) string {
	v := flagValue(args, maxJobsFlagPrefix)
	if v == "" {
		return getenv
	}
	return func(key string) string {
		if key == "EDGEFETCH_MAX_JOBS" {
			return v
		}
		return getenv(key)
	}
}

func isTruthyEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func isLoopbackBind(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil || host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateServerSecurity(addr, serverToken string, allowUnauthenticated bool) error {
	tok := strings.TrimSpace(serverToken)
	if tok != "" {
		if len(tok) < 24 {
			return errors.New("EDGEFETCH_SERVER_TOKEN must be at least 24 characters")
		}
		return nil
	}
	if isLoopbackBind(addr) || allowUnauthenticated {
		return nil
	}
	return errors.New("refusing unauthenticated non-loopback bind: set EDGEFETCH_SERVER_TOKEN (>= 24 chars), bind --addr=127.0.0.1:8080, or pass --allow-unauthenticated inside an isolated container bridge")
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if clean := strings.TrimSpace(p); clean != "" {
			out = append(out, clean)
		}
	}
	return out
}

type mainDeps struct {
	getenv                  func(string) string
	unsetenv                func(string) error
	goos                    string
	haPath                  string
	haTestBindAddr          string
	lockDownSecrets         func(...string) error
	prepareHubDataDir       func(dataDir, hubDir string) error
	dropRoot                func() error
	verifySecretsUnreadable func(string) error
	runAgent                func(context.Context, agent.Config, *crawl.Crawler, func(*url.URL) error, http.RoundTripper, *slog.Logger, agent.RuntimeOpts) error
	runDesktop              func(context.Context, []string, io.Writer, io.Writer) int
	stdin                   io.Reader
	onListen                func(net.Addr)
	supervisorURL           string
	supervisorHostname      func() (string, error)
	supervisorClient        *http.Client
	interfaceAddrs          func() ([]net.Addr, error)
}

func haOptionsFilePresent(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func defaultVerifySecretsUnreadable(startedAsRoot bool, goos, path string) error {
	if !startedAsRoot || goos != "linux" || os.Geteuid() == 0 || !haOptionsFilePresent(path) {
		return nil
	}
	f, err := os.Open(path)
	if err == nil {
		_ = f.Close()
		return fmt.Errorf("secret file %s remained readable after privilege drop", path)
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return nil
}

func main() {
	fallbackroots.Register()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	if code := runMain(ctx, os.Args, os.Stdout, os.Stderr, mainDeps{}); code != 0 {
		os.Exit(code)
	}
}

func runMain(ctx context.Context, args []string, stdout, stderr io.Writer, deps mainDeps) int {
	fallbackroots.Register()
	if selfExe, err := os.Executable(); err == nil {
		_ = RecoverInterruptedUpdate(selfExe)
	}
	deps = deps.withDefaults()
	supervisorToken := deps.takeSupervisorToken()

	args, diagnosticsFlag := takeFlag(args, adapterDiagnosticsFlag)
	if diagnosticsFlag || isTruthyEnv(deps.getenv("EDGEFETCH_ADAPTER_DIAGNOSTICS")) || addonWantsAdapterDiagnostics(deps.haPath) {
		enableAdapterDiagnostics(stderr)
	}
	args, browserFlag, hasBrowserFlag := takeValueFlag(args, browserFlagPrefix)
	if err := applyBrowserChoice(browserFlag, hasBrowserFlag); err != nil {
		_, _ = fmt.Fprintf(stderr, "edgefetch: %v\n", err)
		return 2
	}
	var cliArgs []string
	if len(args) > 1 {
		cliArgs = args[1:]
	}
	cliArgs, err := scrapeBareURL(cliArgs)
	if err != nil {
		_, _ = fmt.Fprint(stderr, err.Error())
		return 2
	}
	oneShot := cliDeps{getenv: deps.getenv, haPath: deps.haPath, stdin: deps.stdin}
	if isOneShotCLI(cliArgs) {
		return runOneShotCLI(ctx, cliArgs, stdout, stderr, oneShot)
	}
	// Without arguments or settings there is no server to start: open the launchpad on a desktop, show the help elsewhere.
	if len(args) <= 1 && !deps.hasServerSettings() {
		if deps.goos == "windows" || deps.goos == "darwin" {
			return deps.runDesktop(ctx, nil, stdout, stderr)
		}
		printUsage(stderr)
		return 2
	}

	modes, haAddon, modeErr := parseRuntimeModesWithAddon(cliArgs, deps.firstEnv("EDGEFETCH_MODE", "CRAWLER_MODE"), deps.haPath)
	if modeErr != nil {
		_, _ = fmt.Fprintf(stderr, "invalid mode configuration: %v\n", modeErr)
		return 2
	}
	if modes.mcp {
		return runOneShotCLI(ctx, []string{"mcp"}, stdout, stderr, oneShot)
	}

	log := slog.New(slog.NewJSONHandler(stdout, nil))
	hubTr := newHubTransport()
	logBrowserSelection(log)
	if modes.agent && !modes.hub && !modes.server {
		return runAgentOnly(ctx, cliArgs, deps, hubTr, log)
	}
	run := &serverRun{deps: deps, args: cliArgs, modes: modes, hubTr: hubTr, log: log, supervisorToken: supervisorToken}
	if modes.hub && !modes.agent && !modes.server && haAddon != nil && haAddon.Mode == "hub" {
		run.addon = haAddon
	}
	return run.run(ctx)
}

// isHomeAssistantAddonEnv reports whether the process is running inside the Home Assistant add-on runtime.
func isHomeAssistantAddonEnv(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	return strings.TrimSpace(getenv("SUPERVISOR_TOKEN")) != "" ||
		strings.TrimSpace(getenv("HASSIO_TOKEN")) != "" ||
		isTruthyEnv(getenv("EDGEFETCH_HA_ADDON"))
}

// withDefaults fills in what a test did not replace.
func (d mainDeps) withDefaults() mainDeps {
	if d.getenv == nil {
		d.getenv = os.Getenv
	}
	if d.unsetenv == nil {
		d.unsetenv = os.Unsetenv
	}
	if d.goos == "" {
		d.goos = runtime.GOOS
	}
	if d.haPath == "" && isHomeAssistantAddonEnv(d.getenv) {
		d.haPath = agent.DefaultHAOptionsPath
	}
	if d.lockDownSecrets == nil {
		d.lockDownSecrets = priv.LockDownSecretPaths
	}
	if d.prepareHubDataDir == nil {
		d.prepareHubDataDir = priv.PrepareHubDataDir
	}
	if d.dropRoot == nil {
		d.dropRoot = priv.DropRoot
	}
	if d.verifySecretsUnreadable == nil {
		goos := d.goos
		startedAsRoot := goos == "linux" && os.Geteuid() == 0
		d.verifySecretsUnreadable = func(path string) error {
			return defaultVerifySecretsUnreadable(startedAsRoot, goos, path)
		}
	}
	if d.supervisorHostname == nil {
		d.supervisorHostname = os.Hostname
	}
	if d.interfaceAddrs == nil {
		d.interfaceAddrs = net.InterfaceAddrs
	}
	if d.runAgent == nil {
		d.runAgent = agent.RunAll
	}
	if d.runDesktop == nil {
		d.runDesktop = runDesktopMode
	}
	return d
}

// takeSupervisorToken reads the Home Assistant Supervisor token and removes it from the process environment, so that
// child processes such as Chromium and pdftotext never inherit it.
func (d mainDeps) takeSupervisorToken() string {
	token := d.firstEnv("SUPERVISOR_TOKEN", "HASSIO_TOKEN")
	_ = d.unsetenv("SUPERVISOR_TOKEN")
	_ = d.unsetenv("HASSIO_TOKEN")
	return token
}

// firstEnv returns the first of the named variables that is not blank.
func (d mainDeps) firstEnv(names ...string) string {
	for _, name := range names {
		if v := strings.TrimSpace(d.getenv(name)); v != "" {
			return v
		}
	}
	return ""
}

// hasServerSettings tells whether anything outside the command line asks for a server or an agent.
func (d mainDeps) hasServerSettings() bool {
	return haOptionsFilePresent(d.haPath) || d.firstEnv(
		"EDGEFETCH_MODE", "CRAWLER_MODE", "PORT", "EDGEFETCH_BIND_ADDR",
		"EDGEFETCH_SERVER_TOKEN", "EDGEFETCH_CALLER_TOKEN", "CALLER_TOKEN", "CRAWLER_TOKEN",
		"EDGEFETCH_ALLOW_UNAUTHENTICATED", "EDGEFETCH_HUB_URL", "EDGEFETCH_HUB_URLS",
	) != ""
}

// scrapeBareURL turns a page address without a command into a scrape of it. The error is the message for a word that is
// neither a command nor an address.
func scrapeBareURL(args []string) ([]string, error) {
	if isOneShotCLI(args) {
		return args, nil
	}
	rawMode, hasModeFlag, modeErr := extractRawMode(args)
	if hasModeFlag || rawMode != "" || modeErr != nil {
		return args, nil
	}
	i := slices.IndexFunc(args, func(a string) bool { return !strings.HasPrefix(a, "-") })
	if i < 0 {
		return args, nil
	}
	pageURL, ok := bareURL(args[i])
	if !ok {
		return nil, errors.New(unknownCommandMessage(args[i]))
	}
	return slices.Concat([]string{"scrape"}, args[:i], []string{pageURL}, args[i+1:]), nil
}

func configureCrawlerBotAuth(c *crawl.Crawler, hubURLs []string, getenv func(string) string, log *slog.Logger) (*botauth.Signer, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	privKey := firstNonEmpty(getenv("BOT_SIGNING_PRIVATE_KEY"), getenv("EDGEFETCH_BOT_SIGNING_KEY"))
	if privKey == "" {
		return nil, nil
	}
	dirURL := firstNonEmpty(getenv("EDGEFETCH_BOT_DIRECTORY_URL"), getenv("BOT_DIRECTORY_URL"))
	if dirURL == "" && len(hubURLs) > 0 {
		if u, err := url.Parse(hubURLs[0]); err == nil && u.Host != "" {
			scheme := "https"
			if u.Scheme == "ws" || u.Scheme == "http" {
				scheme = "http"
			}
			dirURL = scheme + "://" + u.Host + "/.well-known/http-message-signatures-directory"
		}
	}
	signer, err := botauth.NewSigner(privKey, dirURL)
	if err != nil {
		log.Error("bot_auth_config_invalid", slog.String("error", err.Error()))
		return nil, err
	}
	c.SetBotSigner(signer)
	log.Info("bot_auth_enabled", slog.String("kid", signer.KeyID()), slog.String("directory", dirURL))
	return signer, nil
}
