package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

const (
	DefaultHAOptionsPath   = "/data/options.json"
	DefaultPauseMs         = 1000
	DefaultPauseJitterMs   = 400
	MinTokenLength         = hubrules.MinTokenLength
	LegacyDefaultUserAgent = "EdgeFetch/2.7 (bot@edgefetch.dev)"
)

// AddonOptions holds parsed Home Assistant OS `/data/options.json` settings across `worker` and `hub` modes.
type AddonOptions struct {
	Mode                  string   `json:"mode"`
	HubURL                string   `json:"hub_url"`
	HubURLs               []string `json:"hub_urls,omitempty"`
	AgentToken            string   `json:"agent_token"`
	CallerKey             string   `json:"caller_key"`
	SiteID                string   `json:"site_id"`
	UserAgent             string   `json:"user_agent"`
	PauseMs               int      `json:"pause_ms"`
	PauseJitterMs         int      `json:"pause_jitter_ms"`
	AllowedHosts          []string `json:"allowed_hosts"`
	RobotsBypassHosts     []string `json:"robots_bypass_hosts,omitempty"`
	AllowNoSandboxBrowser bool     `json:"allow_no_sandbox_browser,omitempty"`
	DisableInteractJS     bool     `json:"disable_interact_js,omitempty"`
	AdapterDiagnostics    bool     `json:"adapter_diagnostics,omitempty"`
	MaxJobs               int      `json:"max_jobs,omitempty"`
}

// NormalizeAddonUserAgent trims a configured User-Agent and upgrades empty or legacy `EdgeFetch/2.7` defaults
// to `crawl.DefaultUserAgent` so upgraded add-on installations do not advertise stale hardcoded versions.
func NormalizeAddonUserAgent(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == LegacyDefaultUserAgent {
		return crawl.DefaultUserAgent
	}
	return trimmed
}

// LoadAddonOptions reads `/data/options.json` when present and validates its `mode` (`worker` default or `hub`).
// Returns `(opts, false, nil)` when `optionsPath` is empty, missing, or unreadable due to dropped root permissions.
func LoadAddonOptions(optionsPath string) (AddonOptions, bool, error) {
	if strings.TrimSpace(optionsPath) == "" {
		return AddonOptions{}, false, nil
	}
	raw, err := os.ReadFile(optionsPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || (optionsPath == DefaultHAOptionsPath && errors.Is(err, os.ErrPermission)) {
			return AddonOptions{}, false, nil
		}
		return AddonOptions{}, false, fmt.Errorf("read %s: %w", optionsPath, err)
	}
	defer func() {
		for i := range raw {
			raw[i] = 0
		}
	}()

	opts := AddonOptions{
		Mode:          "worker",
		UserAgent:     crawl.DefaultUserAgent,
		PauseMs:       DefaultPauseMs,
		PauseJitterMs: DefaultPauseJitterMs,
	}
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &opts); err != nil {
			return AddonOptions{}, true, fmt.Errorf("parse %s: %w", optionsPath, err)
		}
	}

	switch strings.ToLower(strings.TrimSpace(opts.Mode)) {
	case "", "worker", "agent":
		opts.Mode = "worker"
	case "hub", "controller":
		opts.Mode = "hub"
	default:
		return AddonOptions{}, true, fmt.Errorf("invalid add-on mode %q in %s (expected \"worker\" or \"hub\")", opts.Mode, optionsPath)
	}
	opts.CallerKey = strings.TrimSpace(opts.CallerKey)
	opts.UserAgent = NormalizeAddonUserAgent(opts.UserAgent)
	opts.RobotsBypassHosts = mcpfed.NormalizeRobotsBypassHosts(opts.RobotsBypassHosts)
	return opts, true, nil
}

// Config holds validated settings for outbound `agent` mode (including multi-controller HA via `HubURLs`).
type Config struct {
	// Existing fields unchanged; multiHub is set by RunAll when connected to 2+ hubs.
	HubURL                string   `json:"hub_url"`
	HubURLs               []string `json:"hub_urls,omitempty"`
	AgentToken            string   `json:"agent_token"`
	SiteID                string   `json:"site_id"`
	UserAgent             string   `json:"user_agent"`
	PauseMs               int      `json:"pause_ms"`
	PauseJitterMs         int      `json:"pause_jitter_ms"`
	AllowedHosts          []string `json:"allowed_hosts"`
	RobotsBypassHosts     []string `json:"robots_bypass_hosts,omitempty"`
	AllowNoSandboxBrowser bool     `json:"allow_no_sandbox_browser,omitempty"`
	DisableInteractJS     bool     `json:"disable_interact_js,omitempty"`
	// MaxJobs is how many dispatched jobs run at once per hub connection, at most fleet.MaxJobsCeiling. 0 picks a default
	// from the Go heap limit (slots.go); 1 runs them one after another.
	MaxJobs  int  `json:"max_jobs,omitempty"`
	multiHub bool // set by RunAll when connected to 2+ hubs so global crawler/browser signer is not shared across hubs
}

func firstEnv(getenv func(string) string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "127.0.0.1" || h == "::1" || h == "localhost"
}

func isDockerBridgeHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	switch h {
	case "hub", "edgefetch-hub", "edgefetch", "host.docker.internal":
		return true
	}
	if custom := strings.ToLower(strings.TrimSpace(os.Getenv("EDGEFETCH_INSECURE_HUB_HOST"))); custom != "" && h == custom {
		return true
	}
	return false
}

// normalizeHubURL accepts `https://...` or `wss://...` (and `http://`/`ws://` for local loopback tests) and strips any
// trailing `/agent/ws` path so users can pass either the Hub origin or full WebSocket endpoint URL interchangeably.
func normalizeHubURL(raw string) string {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "wss://"):
		s = "https://" + s[len("wss://"):]
	case strings.HasPrefix(lower, "ws://"):
		s = "http://" + s[len("ws://"):]
	}
	if strings.HasSuffix(strings.ToLower(s), "/agent/ws") {
		s = strings.TrimRight(s[:len(s)-len("/agent/ws")], "/")
	}
	return s
}

// LoadConfigFrom loads the options file at optionsPath (when present) and overlays `EDGEFETCH_*` (or `CRAWLER_*`) values from getenv.
func LoadConfigFrom(optionsPath string, getenv func(string) string) (Config, error) {
	cfg := Config{
		UserAgent:     crawl.DefaultUserAgent,
		PauseMs:       DefaultPauseMs,
		PauseJitterMs: DefaultPauseJitterMs,
	}

	if optionsPath != "" {
		raw, err := os.ReadFile(optionsPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) && !(optionsPath == DefaultHAOptionsPath && errors.Is(err, os.ErrPermission)) {
			return Config{}, fmt.Errorf("read %s: %w", optionsPath, err)
		}
		if err == nil {
			// Best-effort zeroing of the raw read slice on return (note: json.Unmarshal still allocates immutable Go
			// string copies for parsed fields on the heap).
			defer func() {
				for i := range raw {
					raw[i] = 0
				}
			}()
			if len(strings.TrimSpace(string(raw))) > 0 {
				if err := json.Unmarshal(raw, &cfg); err != nil {
					return Config{}, fmt.Errorf("parse %s: %w", optionsPath, err)
				}
			}
		}
	}

	if v := firstEnv(getenv, "EDGEFETCH_HUB_URL", "CRAWLER_HUB_URL"); v != "" {
		cfg.HubURL = v
	}
	if v := firstEnv(getenv, "EDGEFETCH_HUB_URLS", "CRAWLER_HUB_URLS"); v != "" {
		parts := strings.Split(v, ",")
		urls := make([]string, 0, len(parts))
		for _, p := range parts {
			if clean := strings.TrimSpace(p); clean != "" {
				urls = append(urls, clean)
			}
		}
		if len(urls) > 0 {
			cfg.HubURLs = urls
		}
	}
	if v := firstEnv(getenv, "EDGEFETCH_AGENT_TOKEN", "CRAWLER_AGENT_TOKEN"); v != "" {
		cfg.AgentToken = v
	}
	if v := firstEnv(getenv, "EDGEFETCH_SITE_ID", "CRAWLER_SITE_ID"); v != "" {
		cfg.SiteID = v
	}
	if v := firstEnv(getenv, "EDGEFETCH_USER_AGENT", "CRAWLER_USER_AGENT"); v != "" {
		cfg.UserAgent = v
	}
	if v := firstEnv(getenv, "EDGEFETCH_PAUSE_MS", "CRAWLER_PAUSE_MS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return Config{}, fmt.Errorf("invalid pause_ms %q: %w", v, err)
		}
		cfg.PauseMs = n
	}
	if v := firstEnv(getenv, "EDGEFETCH_PAUSE_JITTER_MS", "CRAWLER_PAUSE_JITTER_MS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return Config{}, fmt.Errorf("invalid pause_jitter_ms %q: %w", v, err)
		}
		cfg.PauseJitterMs = n
	}
	if v := firstEnv(getenv, "EDGEFETCH_MAX_JOBS", "CRAWLER_MAX_JOBS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return Config{}, fmt.Errorf("invalid max_jobs %q: %w", v, err)
		}
		cfg.MaxJobs = n
	}
	if v := firstEnv(getenv, "EDGEFETCH_ALLOWED_HOSTS", "CRAWLER_ALLOWED_HOSTS"); v != "" {
		parts := strings.Split(v, ",")
		hosts := make([]string, 0, len(parts))
		for _, p := range parts {
			if h := strings.TrimSpace(p); h != "" {
				hosts = append(hosts, h)
			}
		}
		cfg.AllowedHosts = hosts
	}
	if v := firstEnv(getenv, "EDGEFETCH_ROBOTS_BYPASS_HOSTS", "CRAWLER_ROBOTS_BYPASS_HOSTS"); v != "" {
		parts := strings.Split(v, ",")
		hosts := make([]string, 0, len(parts))
		for _, p := range parts {
			if h := strings.TrimSpace(p); h != "" {
				hosts = append(hosts, h)
			}
		}
		cfg.RobotsBypassHosts = hosts
	}
	if v := firstEnv(getenv, "EDGEFETCH_ALLOW_NO_SANDBOX", "CRAWLER_ALLOW_NO_SANDBOX"); v != "" {
		cfg.AllowNoSandboxBrowser = v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes")
	}
	if v := firstEnv(getenv, "EDGEFETCH_DISABLE_INTERACT_JS", "CRAWLER_DISABLE_INTERACT_JS"); v != "" {
		cfg.DisableInteractJS = v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes")
	}

	var rawHubs []string
	if len(cfg.HubURLs) > 0 {
		rawHubs = append(rawHubs, cfg.HubURLs...)
	}
	if strings.TrimSpace(cfg.HubURL) != "" {
		rawHubs = append(rawHubs, cfg.HubURL)
	}

	// Security Invariant: NEVER allow cleartext `http://` to a public FQDN or LAN IP, even if a test env var is set,
	// so `Bearer <agent_token>` can never traverse a LAN or WAN interface unencrypted.
	allowLoopbackHTTP := firstEnv(getenv, "EDGEFETCH_ALLOW_INSECURE_HUB", "CRAWLER_ALLOW_INSECURE_HUB") == "1"
	allowDockerHTTP := firstEnv(getenv, "EDGEFETCH_ALLOW_INSECURE_DOCKER_HUB") == "1"

	seenHubs := make(map[string]bool, len(rawHubs))
	normalizedHubs := make([]string, 0, len(rawHubs))
	for _, rh := range rawHubs {
		norm := normalizeHubURL(rh)
		if norm == "" || seenHubs[norm] {
			continue
		}
		u, err := url.Parse(norm)
		if err != nil || u.Host == "" {
			return Config{}, fmt.Errorf("invalid hub_url %q", rh)
		}
		allowedCleartext := u.Scheme == "http" && ((allowLoopbackHTTP && isLoopbackHost(u.Hostname())) || (allowDockerHTTP && isDockerBridgeHost(u.Hostname())))
		if u.Scheme != "https" && !allowedCleartext {
			return Config{}, fmt.Errorf("hub_url must use https or wss, not %q. Set EDGEFETCH_ALLOW_INSECURE_HUB=1 for a hub on this machine (localhost), or EDGEFETCH_ALLOW_INSECURE_DOCKER_HUB=1 for one on the Docker network", u.Redacted())
		}
		seenHubs[norm] = true
		normalizedHubs = append(normalizedHubs, norm)
	}
	if len(normalizedHubs) == 0 {
		return Config{}, errors.New("hub_url is required (e.g. https://your-hub.workers.dev)")
	}
	cfg.HubURLs = normalizedHubs
	cfg.HubURL = normalizedHubs[0]

	cfg.SiteID = strings.ToLower(strings.TrimSpace(cfg.SiteID))
	cfg.AgentToken = strings.TrimSpace(cfg.AgentToken)
	cfg.UserAgent = NormalizeAddonUserAgent(cfg.UserAgent)
	cfg.RobotsBypassHosts = mcpfed.NormalizeRobotsBypassHosts(cfg.RobotsBypassHosts)

	if err := crawl.ValidateUserAgent(cfg.UserAgent); err != nil {
		return Config{}, err
	}
	if cfg.PauseMs < 1000 {
		cfg.PauseMs = 1000
	}
	if cfg.PauseMs > 60_000 {
		cfg.PauseMs = 60_000
	}
	cfg.MaxJobs = cfg.maxJobs()
	if cfg.PauseJitterMs < 0 {
		cfg.PauseJitterMs = 0
	}
	if cfg.PauseJitterMs > crawl.MaxPauseJitterMs {
		cfg.PauseJitterMs = crawl.MaxPauseJitterMs
	}
	if len(cfg.AgentToken) < MinTokenLength {
		return Config{}, fmt.Errorf("agent_token must be at least %d characters", MinTokenLength)
	}
	if !hubrules.ValidSiteID(cfg.SiteID) {
		return Config{}, fmt.Errorf("site_id %q must match %s", cfg.SiteID, hubrules.SiteIDPattern)
	}

	return cfg, nil
}

// TokenHint is what logs may say about the node's token.
func TokenHint(token string) string { return hubrules.TokenHint(token) }
