package socks5

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// DefaultPort is the IANA-registered SOCKS port used when a proxy URL omits one.
const DefaultPort = "1080"

// maxCredentialLen is the RFC 1929 limit on the username and password (one length byte each).
const maxCredentialLen = 255

// Proxy is a parsed `socks5://` or `socks5h://` egress proxy endpoint.
//
// Its credentials live in unexported fields and every formatting path (String, GoString, LogValue, Redacted) masks
// them, so a Proxy can be logged or wrapped into an error without leaking `user:pass`.
type Proxy struct {
	remoteDNS bool
	addr      string // host:port of the proxy itself
	user      string
	pass      string
	hasAuth   bool
}

// Parse validates a proxy URL of the form `socks5://[user[:pass]@]host[:port]` or `socks5h://...`.
//
// `socks5` resolves target hostnames locally so EdgeFetch can apply its public-IP SSRF check to the exact address it
// asks the proxy to reach. `socks5h` sends the hostname to the proxy, which resolves it (no local DNS leak).
//
// Errors never echo the input: `net/url` parse errors repeat the full URL, password included.
func Parse(raw string) (*Proxy, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("empty proxy URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("invalid proxy URL (expected socks5://[user:pass@]host:port or socks5h://...)")
	}
	p := &Proxy{}
	switch strings.ToLower(u.Scheme) {
	case "socks5":
	case "socks5h":
		p.remoteDNS = true
	case "":
		return nil, errors.New("proxy URL needs a scheme: socks5:// or socks5h://")
	default:
		// The scheme alone is safe to echo; it never carries credentials.
		return nil, fmt.Errorf("unsupported proxy scheme %q: only socks5 and socks5h are supported", sanitizeScheme(u.Scheme))
	}
	if u.Opaque != "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("proxy URL must not carry a path, query or fragment")
	}
	host := u.Hostname()
	if host == "" {
		return nil, errors.New("proxy URL has no host")
	}
	if strings.ContainsAny(host, " \t\r\n%") {
		return nil, errors.New("proxy URL host is invalid")
	}
	port := u.Port()
	if port == "" {
		if strings.HasSuffix(u.Host, ":") {
			return nil, errors.New("proxy URL has an empty port")
		}
		port = DefaultPort
	}
	if n, perr := strconv.Atoi(port); perr != nil || n < 1 || n > 65535 {
		return nil, errors.New("proxy URL port must be between 1 and 65535")
	}
	p.addr = net.JoinHostPort(host, port)
	if u.User != nil {
		p.user = u.User.Username()
		p.pass, _ = u.User.Password()
		p.hasAuth = true
		if p.user == "" {
			return nil, errors.New("proxy URL credentials need a username")
		}
		if len(p.user) > maxCredentialLen || len(p.pass) > maxCredentialLen {
			return nil, fmt.Errorf("proxy username and password must each be at most %d bytes", maxCredentialLen)
		}
	}
	return p, nil
}

func sanitizeScheme(s string) string {
	if len(s) > 16 {
		s = s[:16]
	}
	return s
}

// RemoteDNS reports whether the proxy resolves target hostnames (`socks5h`).
func (p *Proxy) RemoteDNS() bool { return p != nil && p.remoteDNS }

// Addr returns the proxy's own `host:port`.
func (p *Proxy) Addr() string {
	if p == nil {
		return ""
	}
	return p.addr
}

// HasAuth reports whether RFC 1929 username/password authentication is configured.
func (p *Proxy) HasAuth() bool { return p != nil && p.hasAuth }

// Scheme returns `socks5h` or `socks5`.
func (p Proxy) Scheme() string {
	if p.remoteDNS {
		return "socks5h"
	}
	return "socks5"
}

// Redacted renders the proxy URL with credentials masked: `socks5h://***:***@proxy.lan:1080`.
// The username is masked too, because operators often put tokens there.
func (p *Proxy) Redacted() string {
	if p == nil {
		return ""
	}
	return p.redacted()
}

func (p Proxy) redacted() string {
	if p.hasAuth {
		return p.Scheme() + "://***:***@" + p.addr
	}
	return p.Scheme() + "://" + p.addr
}

// String implements fmt.Stringer with the redacted form. Value receivers cover both `Proxy` and `*Proxy`, so a
// dereferenced copy formatted with `%v` / `%+v` / `%#v` is masked too.
func (p Proxy) String() string { return p.redacted() }

// GoString keeps `%#v` from dumping the unexported credential fields.
func (p Proxy) GoString() string { return p.redacted() }

// LogValue implements slog.LogValuer with the redacted form.
func (p Proxy) LogValue() slog.Value { return slog.StringValue(p.redacted()) }
