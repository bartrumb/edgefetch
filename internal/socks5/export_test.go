package socks5

// HasAuth reports whether RFC 1929 username/password authentication is configured.
func (p *Proxy) HasAuth() bool { return p != nil && p.hasAuth }

// Addr returns the proxy's own `host:port`.
func (p *Proxy) Addr() string {
	if p == nil {
		return ""
	}
	return p.addr
}
