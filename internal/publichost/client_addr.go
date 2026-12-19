package publichost

import (
	"net"
	"net/netip"
	"strings"
)

// ClientAddr reads the address of a caller, with or without a port or zone. An IPv4 address mapped to IPv6 is returned
// as IPv4.
func ClientAddr(raw string) (netip.Addr, bool) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "[") {
		if end := strings.IndexByte(s, ']'); end > 1 {
			s = s[1:end]
		}
	} else if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	s, _, _ = strings.Cut(s, "%")
	addr, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

// RateLimitKey returns what a caller's attempts are counted under. An IPv6 customer gets a whole /64, so that is what counts.
func RateLimitKey(addr netip.Addr) string {
	if addr.Is6() && !addr.IsLoopback() {
		if network, err := addr.Prefix(64); err == nil {
			return network.Masked().Addr().String()
		}
	}
	return addr.String()
}
