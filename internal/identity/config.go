package identity

import (
	"net/url"
	"strconv"
	"strings"
)

// EvasionConfig is the resolved opt-in evasion configuration loaded from the environment. It is empty
// (Enabled == false) unless the operator explicitly opts in with EDGEFETCH_EVASION=1.
type EvasionConfig struct {
	Enabled     bool
	Pool        *Pool      // coherent identities rotated across retries
	ProxyPool   *ProxyPool // egress proxies rotated at the connection level
	MaxAttempts int        // total render attempts per URL (clamped to [1, 8])
}

// LoadEvasionConfig resolves evasion configuration from getenv. It returns a zero-value EvasionConfig
// (off) unless EDGEFETCH_EVASION is truthy, keeping anti-bot evasion strictly opt-in.
//
//   - EDGEFETCH_EVASION: "1" | "true" | "yes" | "on" enables evasion (off by default).
//   - EDGEFETCH_EVASION_PROXIES: comma-separated egress proxy URLs, optional credentials
//     (e.g. "http://user:pass@host:8000,socks5://host:1080"). Empty disables egress rotation.
//   - EDGEFETCH_EVASION_MAX_ATTEMPTS: total attempts per URL (default 4, clamped to [1, 8]).
func LoadEvasionConfig(getenv func(string) string) EvasionConfig {
	if getenv == nil || !truthy(getenv("EDGEFETCH_EVASION")) {
		return EvasionConfig{}
	}
	return buildEvasionConfig(getenv)
}

// BuildEvasionConfig builds an EvasionConfig with an explicit enabled flag, reading the optional
// egress proxy pool and max-attempts from getenv. It is used when a Hub admin toggle (not the
// EDGEFETCH_EVASION environment variable) is the master switch, so the toggle can enable evasion
// while still honoring EDGEFETCH_EVASION_PROXIES / EDGEFETCH_EVASION_MAX_ATTEMPTS.
func BuildEvasionConfig(getenv func(string) string, enabled bool) EvasionConfig {
	if getenv == nil || !enabled {
		return EvasionConfig{}
	}
	return buildEvasionConfig(getenv)
}

func buildEvasionConfig(getenv func(string) string) EvasionConfig {
	maxAttempts := parseMaxAttempts(getenv("EDGEFETCH_EVASION_MAX_ATTEMPTS"))
	proxies := parseProxies(getenv("EDGEFETCH_EVASION_PROXIES"))
	ids := BuiltinIdentities()
	if len(proxies) > 0 {
		// Pin each identity to a distinct proxy exit so IP + UA + platform rotate together.
		for i := range ids {
			ids[i].Proxy = proxies[i%len(proxies)]
		}
	}
	return EvasionConfig{
		Enabled:     true,
		Pool:        NewPool(ids...),
		ProxyPool:   NewProxyPool(proxies...),
		MaxAttempts: maxAttempts,
	}
}

func truthy(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func parseMaxAttempts(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 1 {
		return 4
	}
	if n > 8 {
		return 8
	}
	return n
}

func parseProxies(csv string) []Proxy {
	if strings.TrimSpace(csv) == "" {
		return nil
	}
	var out []Proxy
	for _, part := range strings.Split(csv, ",") {
		raw := strings.TrimSpace(part)
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			continue
		}
		pr := Proxy{}
		if u.User != nil {
			pr.User = u.User.Username()
			pr.Pass, _ = u.User.Password()
			u.User = nil
		}
		pr.URL = u.String()
		out = append(out, pr)
	}
	return out
}
