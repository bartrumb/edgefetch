// Command edgefetch is a minimal-supply-chain HTTP/2 crawler (one Go dependency, with no transitive dependencies)
// that runs in three modes from one static binary:
//   - server mode (default): listens on $EDGEFETCH_BIND_ADDR or :$PORT (GET /healthz, POST /fetch) authenticated via
//     EDGEFETCH_SERVER_TOKEN (unless bound strictly to loopback or EDGEFETCH_ALLOW_UNAUTHENTICATED=1).
//   - agent mode (--mode=agent, EDGEFETCH_MODE=agent, or /data/options.json on Home Assistant OS): opens zero inbound
//     ports; drops root privileges (65532:65532), dials outbound wss:// to AgentHubDO, and executes pull jobs on demand.
//   - one-shot CLI mode (edgefetch scrape <url>, edgefetch doctor, edgefetch version): polite terminal scraper and
//     self-diagnostics tool.
package main

import (
	"bytes"
	"context"
	"encoding/json"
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
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/bartrumb/edgefetch/v2/internal/captcha"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/hub"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubauth"
	"github.com/bartrumb/edgefetch/v2/internal/identity"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/priv"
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

func newCrawlTransport(idleTimeout time.Duration, maxIdlePerHost int) *http.Transport {
	return &http.Transport{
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
		ForceAttemptHTTP2:      true,
		TLSClientConfig:        ws.ClassicTLSConfig(),
	}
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

func (r *blockedHubRule) ensureResolved() ([]netip.Addr, bool) {
	if r.isLoopback || r.literalAddr.IsValid() || r.host == "" {
		return nil, false
	}
	nowFn := r.nowFn
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.resolved && now.Sub(r.resolvedAt) < blockedHubResolveTTL {
		return r.resolvedIPs, r.resolvedLB
	}

	lookup := r.lookupFn
	if lookup == nil {
		lookup = net.DefaultResolver.LookupNetIP
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	ips, err := lookup(ctx, "ip", r.host)
	if err != nil {
		return r.resolvedIPs, r.resolvedLB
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
		return r.resolvedIPs, r.resolvedLB
	}
	r.resolvedIPs = cleanIPs
	r.resolvedLB = lb
	r.resolvedAt = now
	r.resolved = true
	return cleanIPs, lb
}

// isCloudMetadataAddr reports addresses that hand a machine's own cloud credentials to whoever asks: the link-local range
// (AWS, Google, Azure and others at 169.254.169.254, ECS and EKS next to it), AWS over IPv6, Alibaba, and Azure's host
// agent. --allow-private opens a home or office network, never these.
func isCloudMetadataAddr(addr netip.Addr) bool {
	addr = addr.Unmap().WithZone("")
	if addr.Is4() && addr.IsLinkLocalUnicast() {
		return true
	}
	switch addr.String() {
	case "100.100.100.200", "168.63.129.16", "fd00:ec2::254", "fd00:ec2::23", "fd20:ce::254":
		return true
	}
	return false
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
			resolvedIPs, resolvedLB := r.ensureResolved()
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
	return &http.Transport{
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
		ForceAttemptHTTP2:      true,
		TLSClientConfig:        ws.ClassicTLSConfig(),
	}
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

func parseRuntimeModes(args []string, envMode, haOptionsPath string) (runtimeModes, error) {
	modes, _, err := parseRuntimeModesWithAddon(args, envMode, haOptionsPath)
	return modes, err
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

func resolveRuntimeModes(args []string, envMode, haOptionsPath string) runtimeModes {
	m, err := parseRuntimeModes(args, envMode, haOptionsPath)
	if err != nil {
		return runtimeModes{}
	}
	return m
}

func shouldRunAgent(args []string, envMode, haOptionsPath string) bool {
	m := resolveRuntimeModes(args, envMode, haOptionsPath)
	return m.agent && !m.hub && !m.server && !m.mcp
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

const (
	defaultSupervisorURL        = "http://supervisor"
	supervisorDiscoveryEndpoint = "/discovery"
)

var (
	validDiscoveryUUID       = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	supervisorInternalPrefix = netip.MustParsePrefix("172.30.32.0/23")
)

type supervisorDiscoveryConfig struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

type supervisorDiscoveryPayload struct {
	Service string                    `json:"service"`
	Config  supervisorDiscoveryConfig `json:"config"`
}

func haOptionsFilePresent(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// resolveHAHubBindAddr binds Home Assistant add-on hub mode strictly to the container's Supervisor internal bridge IP
// (`172.30.32.0/23`), failing closed if no Supervisor internal interface is present. CLI `--addr=` and
// `EDGEFETCH_BIND_ADDR` overrides are intentionally ignored so Hub mode can never be exposed outside `172.30.32.0/23`.
func resolveHAHubBindAddr(port string, listAddrs func() ([]net.Addr, error)) (string, error) {
	if listAddrs == nil {
		listAddrs = net.InterfaceAddrs
	}
	addrs, err := listAddrs()
	if err != nil {
		return "", fmt.Errorf("failed to enumerate network interfaces: %w", err)
	}
	for _, a := range addrs {
		var ip netip.Addr
		switch v := a.(type) {
		case *net.IPNet:
			if parsed, ok := netip.AddrFromSlice(v.IP); ok {
				ip = parsed.Unmap()
			}
		case *net.IPAddr:
			if parsed, ok := netip.AddrFromSlice(v.IP); ok {
				ip = parsed.Unmap()
			}
		default:
			if pfx, pErr := netip.ParsePrefix(strings.TrimSpace(a.String())); pErr == nil {
				ip = pfx.Addr().Unmap()
			} else if parsed, aErr := netip.ParseAddr(strings.TrimSpace(a.String())); aErr == nil {
				ip = parsed.Unmap()
			}
		}
		if ip.IsValid() && ip.Is4() && supervisorInternalPrefix.Contains(ip) {
			return net.JoinHostPort(ip.String(), port), nil
		}
	}
	return "", errors.New("no Home Assistant Supervisor internal network interface (172.30.32.0/23) found")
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

func newSupervisorHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: (&net.Dialer{
				Timeout:   3 * time.Second,
				KeepAlive: 15 * time.Second,
			}).DialContext,
			ResponseHeaderTimeout:  5 * time.Second,
			MaxResponseHeaderBytes: maxResponseHeaderBytes,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func announceSupervisorDiscovery(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	supervisorToken string,
	host string,
	port int,
	log *slog.Logger,
) string {
	tok := strings.TrimSpace(supervisorToken)
	if tok == "" {
		return ""
	}
	cleanHost := strings.TrimSpace(host)
	if cleanHost == "" {
		log.Warn("supervisor_discovery_skipped", slog.String("reason", "empty container hostname"))
		return ""
	}
	if port <= 0 || port > 65535 {
		port = 8080
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultSupervisorURL
	}
	// SECURITY INVARIANT: supervisorDiscoveryPayload contains ONLY {"service":"edgefetch","config":{"host":...,"port":...}}.
	// Never include caller_key, agent_token, or any credential in Supervisor discovery messages.
	bodyBytes, err := json.Marshal(supervisorDiscoveryPayload{
		Service: "edgefetch",
		Config: supervisorDiscoveryConfig{
			Host: cleanHost,
			Port: port,
		},
	})
	if err != nil {
		log.Warn("supervisor_discovery_failed", slog.String("error", err.Error()))
		return ""
	}
	if client == nil {
		client = newSupervisorHTTPClient()
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, base+supervisorDiscoveryEndpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		log.Warn("supervisor_discovery_failed", slog.String("error", err.Error()))
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		log.Warn("supervisor_discovery_failed", slog.String("error", err.Error()))
		return ""
	}
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16<<10))
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		log.Warn("supervisor_discovery_failed", slog.Int("status", resp.StatusCode))
		return ""
	}

	var parsed struct {
		UUID string `json:"uuid"`
		Data struct {
			UUID string `json:"uuid"`
		} `json:"data"`
	}
	_ = json.Unmarshal(respBytes, &parsed)
	uuid := firstNonEmpty(parsed.Data.UUID, parsed.UUID)
	if !validDiscoveryUUID.MatchString(uuid) {
		uuid = ""
	}
	log.Info("supervisor_discovery_announced",
		slog.String("service", "edgefetch"),
		slog.String("host", cleanHost),
		slog.Int("port", port))
	return uuid
}

func retractSupervisorDiscovery(
	client *http.Client,
	baseURL string,
	supervisorToken string,
	uuid string,
	log *slog.Logger,
) {
	tok := strings.TrimSpace(supervisorToken)
	if tok == "" || !validDiscoveryUUID.MatchString(uuid) {
		return
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultSupervisorURL
	}
	if client == nil {
		client = newSupervisorHTTPClient()
	}
	reqCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodDelete, base+supervisorDiscoveryEndpoint+"/"+uuid, nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := client.Do(req)
	if err != nil {
		log.Warn("supervisor_discovery_retract_failed", slog.String("error", err.Error()))
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16<<10))
	_ = resp.Body.Close()
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	if code := runMain(ctx, os.Args, os.Stdout, os.Stderr, mainDeps{}); code != 0 {
		os.Exit(code)
	}
}

func runMain(ctx context.Context, args []string, stdout, stderr io.Writer, deps mainDeps) int {
	if selfExe, err := os.Executable(); err == nil {
		_ = RecoverInterruptedUpdate(selfExe)
	}
	if deps.getenv == nil {
		deps.getenv = os.Getenv
	}
	if deps.unsetenv == nil {
		deps.unsetenv = os.Unsetenv
	}
	if deps.goos == "" {
		deps.goos = runtime.GOOS
	}
	if deps.haPath == "" {
		deps.haPath = agent.DefaultHAOptionsPath
	}
	if deps.lockDownSecrets == nil {
		deps.lockDownSecrets = priv.LockDownSecretPaths
	}
	if deps.prepareHubDataDir == nil {
		deps.prepareHubDataDir = priv.PrepareHubDataDir
	}
	if deps.dropRoot == nil {
		deps.dropRoot = priv.DropRoot
	}
	startedAsRoot := deps.goos == "linux" && os.Geteuid() == 0
	if deps.verifySecretsUnreadable == nil {
		deps.verifySecretsUnreadable = func(path string) error {
			return defaultVerifySecretsUnreadable(startedAsRoot, deps.goos, path)
		}
	}
	// Capture Supervisor token in memory for discovery and immediately scrub SUPERVISOR_TOKEN / HASSIO_TOKEN
	// from the process environment so child Chromium / pdftotext subprocesses can never inherit them.
	supTok := strings.TrimSpace(firstNonEmpty(deps.getenv("SUPERVISOR_TOKEN"), deps.getenv("HASSIO_TOKEN")))
	_ = deps.unsetenv("SUPERVISOR_TOKEN")
	_ = deps.unsetenv("HASSIO_TOKEN")
	if deps.supervisorHostname == nil {
		deps.supervisorHostname = os.Hostname
	}
	if deps.interfaceAddrs == nil {
		deps.interfaceAddrs = net.InterfaceAddrs
	}
	if deps.runAgent == nil {
		deps.runAgent = agent.RunAll
	}
	if deps.runDesktop == nil {
		deps.runDesktop = runDesktopMode
	}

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

	if isOneShotCLI(cliArgs) {
		return runOneShotCLI(ctx, cliArgs, stdout, stderr, cliDeps{
			getenv: deps.getenv,
			haPath: deps.haPath,
			stdin:  deps.stdin,
		})
	}

	// Zero-setup Desktop Double-Click Experience (Windows / macOS): when launched with zero CLI args and no server/agent
	// env vars or Home Assistant options.json configured, start the loopback-only Desktop Launchpad (`127.0.0.1:8787`)!
	if len(args) <= 1 && (deps.goos == "windows" || deps.goos == "darwin") &&
		!haOptionsFilePresent(deps.haPath) &&
		firstNonEmpty(
			deps.getenv("EDGEFETCH_MODE"),
			deps.getenv("CRAWLER_MODE"),
			deps.getenv("PORT"),
			deps.getenv("EDGEFETCH_BIND_ADDR"),
			deps.getenv("EDGEFETCH_SERVER_TOKEN"),
			deps.getenv("EDGEFETCH_CALLER_TOKEN"),
			deps.getenv("CALLER_TOKEN"),
			deps.getenv("EDGEFETCH_HUB_URL"),
			deps.getenv("EDGEFETCH_HUB_URLS"),
		) == "" {
		return deps.runDesktop(ctx, nil, stdout, stderr)
	}

	envMode := firstNonEmpty(deps.getenv("EDGEFETCH_MODE"), deps.getenv("CRAWLER_MODE"))
	modes, haAddon, modeErr := parseRuntimeModesWithAddon(cliArgs, envMode, deps.haPath)
	if modeErr != nil {
		_, _ = fmt.Fprintf(stderr, "invalid mode configuration: %v\n", modeErr)
		return 2
	}
	if modes.mcp {
		return runOneShotCLI(ctx, []string{"mcp"}, stdout, stderr, cliDeps{
			getenv: deps.getenv,
			haPath: deps.haPath,
			stdin:  deps.stdin,
		})
	}

	log := slog.New(slog.NewJSONHandler(stdout, nil))
	hubTr := newHubTransport()
	logBrowserSelection(log)
	agentGetenv := withMaxJobsFlag(cliArgs, deps.getenv)

	if modes.agent && !modes.hub && !modes.server {
		cfg, err := agent.LoadConfigFrom(deps.haPath, agentGetenv)
		if err != nil {
			log.Error("agent_config", slog.String("error", err.Error()))
			return 2
		}
		if err := deps.lockDownSecrets(deps.haPath); err != nil {
			log.Error("agent_lockdown_secrets", slog.String("error", err.Error()))
			return 2
		}
		if err := deps.dropRoot(); err != nil {
			log.Error("agent_drop_privileges", slog.String("error", err.Error()))
			return 2
		}
		if err := deps.verifySecretsUnreadable(deps.haPath); err != nil {
			log.Error("secrets_readable_after_drop_root", slog.String("error", err.Error()))
			return 2
		}

		allowPrivate := shouldAllowPrivateOrigin(cliArgs, deps.getenv)
		egressProxy, proxyErr := resolveEgressProxy(flagValue(cliArgs, proxyFlagPrefix), deps.getenv)
		if proxyErr != nil {
			log.Error("egress_proxy_config", slog.String("error", proxyErr.Error()))
			return 2
		}
		allow, crawlTr := newAgentCrawlPolicy(allowPrivate, cfg.AllowedHosts, cfg.HubURLs, 90*time.Second, 4)
		applyEgressProxy(crawlTr, egressProxy, allowPrivate, cfg.HubURLs)
		siteLog := log.With(slog.String("site", cfg.SiteID))
		siteLog.Info("agent_startup",
			slog.Int("controllers", len(cfg.HubURLs)),
			slog.Int("max_jobs", cfg.MaxJobs),
			slog.Bool("allow_private", allowPrivate),
			slog.String("egress_proxy", egressProxyLabel(egressProxy)),
			slog.String("token", agent.TokenHint(cfg.AgentToken)),
			slog.Int("gomaxprocs", runtime.GOMAXPROCS(0)),
			slog.String("go", runtime.Version()))
		crawler := crawl.NewCrawler(crawlTr, allow, cfg.UserAgent, siteLog)
		defer func() { _ = crawler.Close() }()
		attachBrowserEgress(crawler, egressProxy)
		crawler.SetRobotsBypassHosts(mcpfed.NormalizeRobotsBypassHosts(cfg.RobotsBypassHosts))
		crawler.SetAllowNoSandboxBrowser(cfg.AllowNoSandboxBrowser)
		crawler.SetOtelExporter(otel.NewExporterFromEnv(deps.getenv, "edgefetch-agent-"+cfg.SiteID, agent.Version, hubTr))
		applyEvasion(crawler, addonEvasionGetenv(deps.getenv, haAddon))
		if _, err := configureCrawlerBotAuth(crawler, cfg.HubURLs, deps.getenv, siteLog); err != nil {
			return 2
		}
		warmCtx, cancelWarm := context.WithTimeout(ctx, 6*time.Second)
		_ = crawler.WarmUp(warmCtx)
		cancelWarm()

		relayOpts := agent.RuntimeOpts{HubRelay: newLocalHubRelay(crawler, allow, siteLog)}
		if err := deps.runAgent(ctx, cfg, crawler, allow, hubTr, siteLog, relayOpts); err != nil {
			log.Error("agent_stopped", slog.String("error", err.Error()))
			return 1
		}
		return 0
	}

	isHAHub := modes.hub && !modes.agent && !modes.server && haAddon != nil && haAddon.Mode == "hub"
	hubDataDir := strings.TrimSpace(deps.getenv("EDGEFETCH_DATA_DIR"))
	if hubDataDir == "" && isHAHub {
		hubDataDir = filepath.Join(filepath.Dir(deps.haPath), "hub")
	}

	port := firstNonEmpty(deps.getenv("PORT"), "8080")
	envBindAddr := deps.getenv("EDGEFETCH_BIND_ADDR")
	flagAddr := flagValue(cliArgs, "--addr=")
	addr := firstNonEmpty(envBindAddr, ":"+port)
	if flagAddr != "" {
		addr = flagAddr
	}

	serverToken := firstNonEmpty(deps.getenv("EDGEFETCH_CALLER_TOKEN"), deps.getenv("CALLER_TOKEN"), deps.getenv("EDGEFETCH_SERVER_TOKEN"), deps.getenv("CRAWLER_TOKEN"))
	if serverToken == "" && isHAHub {
		serverToken = haAddon.CallerKey
	}
	allowUnauth := hasFlag(cliArgs, "--allow-unauthenticated") || isTruthyEnv(deps.getenv("EDGEFETCH_ALLOW_UNAUTHENTICATED"))
	if isHAHub {
		// SECURITY INVARIANT: Home Assistant add-on hub mode MUST refuse to start without a configured caller_key
		// (>= 24 Unicode characters) — never auto-generate a secret and never permit unauthenticated/loopback bypass.
		cleanCallerKey := strings.TrimSpace(serverToken)
		if cleanCallerKey == "" {
			log.Error("hub_caller_key_required", slog.String("error", "caller_key is required in hub mode (at least 24 characters); configure caller_key in the Home Assistant add-on options"))
			return 2
		}
		if utf8.RuneCountInString(cleanCallerKey) < agent.MinTokenLength {
			log.Error("hub_caller_key_invalid", slog.String("error", fmt.Sprintf("caller_key must be at least %d characters", agent.MinTokenLength)))
			return 2
		}
		serverToken = cleanCallerKey
		allowUnauth = false
		if strings.TrimSpace(deps.haTestBindAddr) != "" {
			addr = strings.TrimSpace(deps.haTestBindAddr)
		} else {
			haAddr, bindErr := resolveHAHubBindAddr(port, deps.interfaceAddrs)
			if bindErr != nil {
				log.Error("hub_supervisor_network_required", slog.String("error", bindErr.Error()))
				return 2
			}
			addr = haAddr
		}
	} else if err := validateServerSecurity(addr, serverToken, allowUnauth); err != nil {
		log.Error("server_security_config", slog.String("error", err.Error()))
		return 2
	}

	addonDefaultUA := ""
	if isHAHub {
		addonDefaultUA = haAddon.UserAgent
	}
	ua := firstNonEmpty(deps.getenv("EDGEFETCH_USER_AGENT"), deps.getenv("USER_AGENT"), deps.getenv("CRAWLER_USER_AGENT"), addonDefaultUA, crawl.DefaultUserAgent)
	if err := crawl.ValidateUserAgent(ua); err != nil {
		log.Error("invalid_user_agent", slog.String("error", err.Error()))
		return 2
	}

	allowPrivate := shouldAllowPrivateOrigin(cliArgs, deps.getenv)
	if isHAHub {
		// SECURITY INVARIANT: Home Assistant add-on hub mode NEVER permits private/LAN/Supervisor origin fetches,
		// even if --allow-private or EDGEFETCH_ALLOW_PRIVATE_ORIGIN was set.
		allowPrivate = false
	}
	var (
		allow    func(*url.URL) error
		crawlTr  *http.Transport
		agentCfg agent.Config
	)
	if modes.agent {
		var err error
		agentCfg, err = agent.LoadConfigFrom(deps.haPath, agentGetenv)
		if err != nil {
			log.Error("hybrid_agent_config", slog.String("error", err.Error()))
			return 2
		}
		allow, crawlTr = newAgentCrawlPolicy(allowPrivate, agentCfg.AllowedHosts, agentCfg.HubURLs, 60*time.Second, 2)
	} else {
		allow, crawlTr = resolveCrawlPolicy(allowPrivate, 60*time.Second, 2)
		if isHAHub && len(haAddon.AllowedHosts) > 0 {
			allow = crawl.WithAllowedHosts(allow, haAddon.AllowedHosts)
		}
	}
	egressProxy, proxyErr := resolveEgressProxy(flagValue(cliArgs, proxyFlagPrefix), deps.getenv)
	if proxyErr != nil {
		log.Error("egress_proxy_config", slog.String("error", proxyErr.Error()))
		return 2
	}
	applyEgressProxy(crawlTr, egressProxy, allowPrivate, agentCfg.HubURLs)
	if egressProxy != nil {
		log.Info("egress_proxy", slog.String("proxy", egressProxyLabel(egressProxy)), slog.Bool("remote_dns", egressProxy.RemoteDNS()))
	}

	defaultOtelSvc := "edgefetch-server"
	if modes.hub {
		defaultOtelSvc = "edgefetch-go-hub"
	}
	disableFallback := isTruthyEnv(deps.getenv("EDGEFETCH_DISABLE_FALLBACK_CRAWLER"))
	var crawler *crawl.Crawler
	if !(modes.hub && !modes.agent && disableFallback) {
		crawler = crawl.NewCrawler(crawlTr, allow, ua, log)
		defer func() { _ = crawler.Close() }()
		attachBrowserEgress(crawler, egressProxy)
	}
	bypassHosts := mcpfed.NormalizeRobotsBypassHosts(splitCSV(firstNonEmpty(deps.getenv("EDGEFETCH_ROBOTS_BYPASS_HOSTS"), deps.getenv("ROBOTS_BYPASS_HOSTS"), deps.getenv("CRAWLER_ROBOTS_BYPASS_HOSTS"))))
	if len(bypassHosts) == 0 && len(agentCfg.RobotsBypassHosts) > 0 {
		bypassHosts = mcpfed.NormalizeRobotsBypassHosts(agentCfg.RobotsBypassHosts)
	}
	if len(bypassHosts) == 0 && isHAHub && len(haAddon.RobotsBypassHosts) > 0 {
		bypassHosts = mcpfed.NormalizeRobotsBypassHosts(haAddon.RobotsBypassHosts)
	}
	otelExp := otel.NewExporterFromEnv(deps.getenv, defaultOtelSvc, agent.Version, hubTr)
	if modes.hub && otelExp == nil && !otel.IsDoNotTrack(deps.getenv("DO_NOT_TRACK")) {
		otelExp = otel.NewStandbyDevTelemetryExporter(deps.getenv, defaultOtelSvc, agent.Version, hubTr)
	}
	if otelExp != nil {
		defer func() { _ = otelExp.Close() }()
	}
	if crawler != nil {
		crawler.SetRobotsBypassHosts(bypassHosts)
		crawler.SetAllowNoSandboxBrowser(agentCfg.AllowNoSandboxBrowser || (isHAHub && haAddon.AllowNoSandboxBrowser) || isTruthyEnv(deps.getenv("EDGEFETCH_ALLOW_NO_SANDBOX")))
		crawler.SetOtelExporter(otelExp)
		applyEvasion(crawler, addonEvasionGetenv(deps.getenv, haAddon))
	}
	botSigner, botErr := configureCrawlerBotAuth(crawler, agentCfg.HubURLs, deps.getenv, log)
	if botErr != nil {
		return 2
	}

	var agentTokensMap map[string]string
	var sharedAgentTok, mcpToken string
	if modes.hub {
		var tokErr error
		agentTokensMap, tokErr = hub.ParseAgentTokensJSON(firstNonEmpty(deps.getenv("EDGEFETCH_AGENT_TOKENS"), deps.getenv("AGENT_TOKENS")))
		if tokErr != nil {
			log.Error("hub_agent_tokens_config", slog.String("error", tokErr.Error()))
			return 2
		}
		sharedAgentTok = firstNonEmpty(deps.getenv("EDGEFETCH_AGENT_TOKEN"), deps.getenv("AGENT_TOKEN"))
		if sharedAgentTok != "" && utf8.RuneCountInString(sharedAgentTok) < agent.MinTokenLength {
			log.Error("hub_agent_token_config", slog.String("error", "EDGEFETCH_AGENT_TOKEN must be at least 24 characters"))
			return 2
		}
		mcpToken = strings.TrimSpace(deps.getenv("MCP_TOKEN"))
		if mcpToken != "" && utf8.RuneCountInString(mcpToken) < agent.MinTokenLength {
			log.Error("hub_mcp_token_config", slog.String("error", "MCP_TOKEN must be at least 24 characters"))
			return 2
		}
	}

	ln, listenErr := net.Listen("tcp", addr)
	if listenErr != nil {
		log.Error("listen", slog.String("addr", addr), slog.String("error", listenErr.Error()))
		return 1
	}
	listenNetAddr := ln.Addr()
	if modes.hub {
		maxTotal, _ := strconv.Atoi(firstNonEmpty(deps.getenv("EDGEFETCH_MAX_TOTAL_SOCKETS"), deps.getenv("EDGEFETCH_MAX_CONNECTIONS_TOTAL")))
		maxPerIP, _ := strconv.Atoi(firstNonEmpty(deps.getenv("EDGEFETCH_MAX_ESTABLISHED_SOCKETS_PER_IP"), deps.getenv("EDGEFETCH_MAX_CONNECTIONS_PER_IP")))
		ln = hubauth.WrapListener(ln, hubauth.ConnGuardOptions{
			MaxTotal: maxTotal,
			MaxPerIP: maxPerIP,
		})
	}
	// Drop root privileges after reading /data/options.json, locking down /data, preparing /data/hub (when in HA hub
	// mode), and binding the TCP listener — and BEFORE creating Hub DataDir state — so unprivileged UID 65532 owns
	// /data/hub cleanly while /data/options.json stays unreadable (0600 root:root).
	if err := deps.lockDownSecrets(deps.haPath); err != nil {
		log.Error("lockdown_secrets", slog.String("error", err.Error()))
		_ = ln.Close()
		return 2
	}
	if isHAHub {
		if err := deps.prepareHubDataDir(filepath.Dir(deps.haPath), hubDataDir); err != nil {
			log.Error("hub_prepare_data_dir", slog.String("error", err.Error()))
			_ = ln.Close()
			return 2
		}
	}
	if err := deps.dropRoot(); err != nil {
		log.Error("drop_privileges", slog.String("error", err.Error()))
		_ = ln.Close()
		return 2
	}
	if err := deps.verifySecretsUnreadable(deps.haPath); err != nil {
		log.Error("secrets_readable_after_drop_root", slog.String("error", err.Error()))
		_ = ln.Close()
		return 2
	}

	var handler http.Handler
	var goHub *hub.Server
	if modes.hub {
		opTr := hubTr
		if isHAHub {
			opTr = newCrawlTransport(90*time.Second, 2)
		}
		operatorClient := &http.Client{
			Timeout:   35 * time.Second,
			Transport: opTr,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		goHub = hub.NewServer(hub.Config{
			CallerToken:        serverToken,
			McpToken:           mcpToken,
			AgentToken:         sharedAgentTok,
			AgentTokens:        agentTokensMap,
			PeerURLs:           splitCSV(deps.getenv("EDGEFETCH_PEERS")),
			PeerToken:          firstNonEmpty(deps.getenv("EDGEFETCH_PEER_TOKEN"), serverToken),
			OperatorClient:     operatorClient,
			FallbackCrawler:    crawler,
			BotSigner:          botSigner,
			BotContactURL:      deps.getenv("BOT_CONTACT_URL"),
			UserAgent:          ua,
			Allow:              allow,
			Logger:             log,
			OtelExporter:       otelExp,
			DataDir:            hubDataDir,
			SessionSecret:      firstNonEmpty(deps.getenv("EDGEFETCH_SESSION_SECRET"), deps.getenv("SESSION_SECRET")),
			VaultMasterKey:     firstNonEmpty(deps.getenv("EDGEFETCH_VAULT_MASTER_KEY"), deps.getenv("VAULT_MASTER_KEY")),
			PublicOrigin:       strings.TrimSpace(deps.getenv("EDGEFETCH_PUBLIC_ORIGIN")),
			TrustProxy:         isTruthyEnv(deps.getenv("EDGEFETCH_TRUST_PROXY")),
			TrustFly:           isTruthyEnv(deps.getenv("EDGEFETCH_TRUST_FLY_CLIENT_IP")),
			DisableOAuth:       isHAHub,
			DisableUpdateCheck: isTruthyEnv(deps.getenv("EDGEFETCH_DISABLE_UPDATE_CHECK")),
			RobotsBypassHosts:  bypassHosts,
			RedirectAllowlist:  hubauth.ParseRedirectAllowlist(deps.getenv("OAUTH_REDIRECT_ALLOWLIST")),
			Getenv:             deps.getenv,
		})
		defer func() { _ = goHub.Close() }()
		if err := goHub.AuthSetupError(); err != nil {
			log.Error("hub_not_started", slog.String("error", "sign-in setup failed: "+err.Error()))
			_ = ln.Close()
			return 2
		}
		handler = goHub
	} else {
		handler = crawl.NewAuthenticatedHandler(crawler, allow, serverToken)
	}

	srv := newHTTPServer(addr, handler)
	if modes.hub {
		// Long-lived /agent/ws WebSockets must not be killed by a 30s HTTP ReadTimeout!
		srv.ReadTimeout = 0
		hubauth.TrackConnState(srv, hubauth.ConnGuardOptions{})
	}

	serveErrCh := make(chan error, 1)
	go func() {
		log.Info("listening",
			slog.String("addr", ln.Addr().String()),
			slog.Bool("hub_mode", modes.hub),
			slog.Bool("hybrid_agent", modes.agent),
			slog.Int("gomaxprocs", runtime.GOMAXPROCS(0)),
			slog.String("go", runtime.Version()))
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server", slog.String("error", err.Error()))
			serveErrCh <- err
		}
	}()

	var discoveryUUID string
	if isHAHub && supTok != "" {
		discHost, hErr := deps.supervisorHostname()
		if hErr != nil {
			log.Warn("supervisor_discovery_hostname_failed", slog.String("error", hErr.Error()))
		} else {
			discPort := 8080
			if tcpAddr, ok := listenNetAddr.(*net.TCPAddr); ok && tcpAddr.Port > 0 {
				discPort = tcpAddr.Port
			}
			discoveryUUID = announceSupervisorDiscovery(ctx, deps.supervisorClient, deps.supervisorURL, supTok, discHost, discPort, log)
		}
	}
	if deps.onListen != nil {
		deps.onListen(ln.Addr())
	}

	var hybridWg sync.WaitGroup
	if modes.agent {
		hybridWg.Add(1)
		go func() {
			defer hybridWg.Done()
			siteLog := log.With(slog.String("site", agentCfg.SiteID))
			if err := deps.runAgent(ctx, agentCfg, crawler, allow, hubTr, siteLog, agent.RuntimeOpts{}); err != nil {
				siteLog.Error("hybrid_agent_stopped", slog.String("error", err.Error()))
			}
		}()
	}

	exitCode := 0
	select {
	case <-ctx.Done():
	case <-serveErrCh:
		exitCode = 1
	}

	log.Info("shutting down")
	if discoveryUUID != "" {
		retractSupervisorDiscovery(deps.supervisorClient, deps.supervisorURL, supTok, discoveryUUID, log)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("shutdown", slog.String("error", err.Error()))
	}
	hybridWg.Wait()
	return exitCode
}

// applyEvasion enables opt-in anti-bot evasion and, independently, the opt-in CAPTCHA solver on a
// crawler when configured. Both are off by default; never weakens robots.txt, Content-Signal,
// HTTP 402, or SSRF target validation.
func applyEvasion(c *crawl.Crawler, getenv func(string) string) {
	if c == nil || getenv == nil {
		return
	}
	if evasion := identity.LoadEvasionConfig(getenv); evasion.Enabled {
		c.SetEvasion(evasion)
	}
	if cfg := captcha.ConfigFromEnv(getenv); cfg != nil {
		c.SetCaptchaSolver(captcha.New(*cfg))
	}
}

// addonEvasionGetenv overlays Home Assistant OS add-on evasion options (/data/options.json) onto the
// process environment so applyEvasion picks up evasion configured via the add-on, falling back to the
// EDGEFETCH_EVASION* environment variables. The add-on options are additive: they enable evasion but
// never shadow a more specific env value when the add-on option is left unset.
func addonEvasionGetenv(getenv func(string) string, haAddon *agent.AddonOptions) func(string) string {
	if haAddon == nil {
		return getenv
	}
	return func(k string) string {
		switch k {
		case "EDGEFETCH_EVASION":
			if haAddon.Evasion {
				return "1"
			}
		case "EDGEFETCH_EVASION_PROXIES":
			if v := strings.TrimSpace(haAddon.EvasionProxies); v != "" {
				return v
			}
		case "EDGEFETCH_EVASION_MAX_ATTEMPTS":
			if haAddon.EvasionMaxAttempts > 0 {
				return strconv.Itoa(haAddon.EvasionMaxAttempts)
			}
		}
		if getenv == nil {
			return ""
		}
		return getenv(k)
	}
}

func configureCrawlerBotAuth(c *crawl.Crawler, hubURLs []string, getenv func(string) string, log *slog.Logger) (*botauth.Signer, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	privKey := firstNonEmpty(getenv("EDGEFETCH_BOT_SIGNING_KEY"), getenv("BOT_SIGNING_PRIVATE_KEY"))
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
