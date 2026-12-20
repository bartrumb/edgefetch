package publichost

import (
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"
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

// RateLimitKey returns a valid IP address (with non-loopback, non-unspecified IPv6 addresses masked to /64) for Go hub
// rate limiting and caller IP tracking.
func RateLimitKey(addr netip.Addr) string {
	addr = addr.Unmap()
	if addr.Is6() && !addr.IsLoopback() && !addr.IsUnspecified() {
		if network, err := addr.Prefix(64); err == nil {
			return network.Masked().Addr().String()
		}
	}
	return addr.String()
}

var reIPv4WithPort = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^(\d{1,3}(?:\.\d{1,3}){3}):\d{1,5}$`)
})

// ClientRateLimitKey reads an untrusted client address header (which may be empty, a comma-separated proxy list,
// bracketed, carry a port or zone, or be malformed) and returns the bucket key for Worker login and registration lockouts.
func ClientRateLimitKey(raw string) string {
	first, _, _ := strings.Cut(raw, ",")
	clean := strings.ToLower(strings.TrimSpace(first))
	if clean == "" {
		return "local"
	}
	if addr, ok := ClientAddr(clean); ok {
		if addr.Is6() && addr.IsLoopback() {
			return "127.0.0.1"
		}
		if addr.Is6() {
			b := addr.As16()
			return fmt.Sprintf("%04x:%04x:%04x:%04x::/64",
				uint16(b[0])<<8|uint16(b[1]),
				uint16(b[2])<<8|uint16(b[3]),
				uint16(b[4])<<8|uint16(b[5]),
				uint16(b[6])<<8|uint16(b[7]),
			)
		}
		return addr.String()
	}
	if strings.HasPrefix(clean, "[") {
		if end := strings.IndexByte(clean, ']'); end > 0 {
			clean = clean[1:end]
		}
	} else if m := reIPv4WithPort().FindStringSubmatch(clean); m != nil {
		clean = m[1]
	}
	if len(clean) > 45 {
		limit := 45
		for limit > 0 && !utf8.RuneStart(clean[limit]) {
			limit--
		}
		clean = clean[:limit]
	}
	return clean
}
