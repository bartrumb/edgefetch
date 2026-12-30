package publichost

import (
	"net/netip"
	"strconv"
	"strings"
)

var (
	ipv6GlobalUnicastPrefix = netip.MustParsePrefix("2000::/3")
	cgnatPrefix             = netip.MustParsePrefix("100.64.0.0/10")

	nat64WellKnownPrefix = netip.MustParsePrefix("64:ff9b::/96")
	nat64LocalPrefix     = netip.MustParsePrefix("64:ff9b:1::/48")
	sixToFourPrefix      = netip.MustParsePrefix("2002::/16")
	ipv4CompatPrefix     = netip.MustParsePrefix("::/96")
	siitPrefix           = netip.MustParsePrefix("0:0:0:0:ffff:0::/96")

	alibabaIMDSv4   = netip.MustParseAddr("100.100.100.200")
	azureWireIPv4   = netip.MustParseAddr("168.63.129.16")
	awsIMDSv6       = netip.MustParseAddr("fd00:ec2::254")
	awsTimeIMDSv6   = netip.MustParseAddr("fd00:ec2::23")
	oracleIMDSv6    = netip.MustParseAddr("fd20:ce::254")
	linkLocalIMDSv6 = netip.MustParseAddr("fe80::a9fe:a9fe")
)

var cloudMetadataDomains = []string{
	"metadata.google.internal",
	"metadata.goog",
	"instance-data.ec2.internal",
	"metadata.tencentyun.com",
	"metadata.azure.internal",
}

// nonPublicPrefixes pre-parses IANA special-purpose IPv4 and IPv6 blocks (RFC 6890 / RFC 3879 / RFC 4291 / RFC 6052 /
// RFC 7526 / RFC 9637 / RFC 4843 / RFC 7343 / RFC 9602) at package initialization using netip.Prefix.
var nonPublicPrefixes = func() []netip.Prefix {
	cidrs := []string{
		"0.0.0.0/8",           // RFC 1122 "This host on this network" (e.g. 0.1.2.3 -> local stack on Linux)
		"100.64.0.0/10",       // RFC 6598 Carrier-Grade NAT & Tailscale mesh IPs
		"192.0.0.0/24",        // RFC 6890 IETF Protocol Assignments
		"192.0.2.0/24",        // RFC 5737 TEST-NET-1
		"192.88.99.0/24",      // RFC 7526 Deprecated 6to4 Relay Anycast
		"198.18.0.0/15",       // RFC 2544 Benchmarking
		"198.51.100.0/24",     // RFC 5737 TEST-NET-2
		"203.0.113.0/24",      // RFC 5737 TEST-NET-3
		"240.0.0.0/4",         // RFC 1112 Reserved
		"::/96",               // RFC 4291 §2.5.5.1 Deprecated IPv4-Compatible IPv6 (e.g. ::7f00:1)
		"0:0:0:0:ffff:0::/96", // RFC 2765 SIIT IPv4-Translated IPv6 (e.g. ::ffff:0:127.0.0.1)
		"100::/64",            // RFC 6666 Discard-Only Prefix
		"64:ff9b::/96",        // RFC 6052 IPv4-IPv6 NAT64 Well-Known Prefix
		"64:ff9b:1::/48",      // RFC 8215 Local-Use IPv4/IPv6 Translation Prefix
		"2001::/32",           // RFC 4380 Teredo Tunneling
		"2001:2::/48",         // RFC 5180 Benchmarking
		"2001:10::/28",        // RFC 4843 ORCHID
		"2001:20::/28",        // RFC 7343 ORCHIDv2
		"2001:db8::/32",       // RFC 3849 Documentation
		"2002::/16",           // RFC 3056 6to4 Transition Anycast
		"3fff::/20",           // RFC 9637 IPv6 Documentation Prefix
		"5f00::/16",           // RFC 9602 Segment Routing over IPv6 (SRv6) SIDs
		"fec0::/10",           // RFC 3879 Deprecated Site-Local IPv6 (e.g. fec0::1)
	}
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, s := range cidrs {
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p)
		}
	}
	return out
}()

func isCloudMetadataIPv4(a netip.Addr) bool {
	return a.Is4() && (a.IsLinkLocalUnicast() || a == alibabaIMDSv4 || a == azureWireIPv4)
}

// IsCloudMetadataAddr reports whether addr targets a cloud instance metadata service (IMDS) or host agent,
// unwrapping IPv4-in-IPv6 and IPv6 transition prefixes that embed an IPv4 address (NAT64, 6to4, IPv4-compatible, SIIT).
// These addresses are never safe to reach even when private LAN access is enabled.
func IsCloudMetadataAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.WithZone("").Unmap()
	if addr.Is4() {
		return isCloudMetadataIPv4(addr)
	}
	if addr == awsIMDSv6 || addr == awsTimeIMDSv6 || addr == oracleIMDSv6 || addr == linkLocalIMDSv6 {
		return true
	}
	b := addr.As16()
	if nat64WellKnownPrefix.Contains(addr) || ipv4CompatPrefix.Contains(addr) || siitPrefix.Contains(addr) {
		if isCloudMetadataIPv4(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})) {
			return true
		}
	}
	if nat64LocalPrefix.Contains(addr) {
		// RFC 8215 / RFC 6052 permits /48, /56, /64, and /96 IPv4 embedding under 64:ff9b:1::/48.
		for _, v4 := range [][4]byte{
			{b[12], b[13], b[14], b[15]},
			{b[6], b[7], b[9], b[10]},
			{b[7], b[9], b[10], b[11]},
			{b[9], b[10], b[11], b[12]},
		} {
			if isCloudMetadataIPv4(netip.AddrFrom4(v4)) {
				return true
			}
		}
	}
	if sixToFourPrefix.Contains(addr) {
		if isCloudMetadataIPv4(netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]})) {
			return true
		}
	}
	return false
}

// ParseAddrOrLegacy parses host as a canonical IP address or legacy inet_aton-style IPv4 notation
// (e.g. "127.1", "0x7f000001", "0177.0.0.1"), returning the unmapped, zone-stripped netip.Addr.
func ParseAddrOrLegacy(host string) (netip.Addr, bool) {
	h := Canonical(host)
	if h == "" {
		return netip.Addr{}, false
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.WithZone("").Unmap(), true
	}
	if ip, ok := parseLegacyIPv4(h); ok {
		return ip, true
	}
	return netip.Addr{}, false
}

// parseLegacyIPv4 parses non-canonical inet_aton-style IPv4 notations (single 32-bit integer,
// short dotted, octal, or hexadecimal octets) into a netip.Addr.
func parseLegacyIPv4(host string) (netip.Addr, bool) {
	if host == "" || strings.ContainsAny(host, ":[]+-_ \t\r\n") {
		return netip.Addr{}, false
	}
	parts := strings.Split(host, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	var vals [4]uint64
	for i, part := range parts {
		if part == "" {
			return netip.Addr{}, false
		}
		v, err := strconv.ParseUint(part, 0, 32)
		if err != nil {
			return netip.Addr{}, false
		}
		vals[i] = v
	}
	var ip uint32
	switch len(parts) {
	case 1:
		ip = uint32(vals[0])
	case 2:
		if vals[0] > 0xff || vals[1] > 0xffffff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1])
	case 3:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xffff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1]<<16 | vals[2])
	case 4:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xff || vals[3] > 0xff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1]<<16 | vals[2]<<8 | vals[3])
	}
	return netip.AddrFrom4([4]byte{byte(ip >> 24), byte(ip >> 16), byte(ip >> 8), byte(ip)}), true
}

// IsCloudMetadataHost reports whether host (an IP literal in canonical or legacy notation, or a hostname)
// names a cloud instance metadata service (IMDS).
func IsCloudMetadataHost(host string) bool {
	h := strings.TrimRight(Canonical(host), ".")
	if h == "" {
		return false
	}
	if a, err := netip.ParseAddr(h); err == nil {
		return IsCloudMetadataAddr(a)
	}
	if a, ok := parseLegacyIPv4(h); ok {
		return IsCloudMetadataAddr(a)
	}
	if h == "instance-data" {
		return true
	}
	for _, domain := range cloudMetadataDomains {
		if h == domain || strings.HasSuffix(h, "."+domain) {
			return true
		}
	}
	return false
}

// AddressClass classifies a rejected non-public host into a safe token with zero raw IP digits:
// "loopback", "private", "link_local", "cgnat", "unspecified", "multicast", "self", or "non_public".
// It returns "" for valid public DNS names and public IP literals.
func AddressClass(host, selfHost string) string {
	h := Canonical(host)
	if h == "" {
		return ""
	}
	if self := Canonical(selfHost); self != "" && h == self {
		return "self"
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || h == "localhost.localdomain" {
		return "loopback"
	}
	if addr, ok := parseAddrOrLegacy(h); ok {
		hasZone := addr.Zone() != ""
		addr = addr.WithZone("").Unmap()
		switch {
		case addr.IsUnspecified():
			return "unspecified"
		case addr.IsLoopback():
			return "loopback"
		case addr.IsMulticast():
			return "multicast"
		case addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast():
			return "link_local"
		case addr.Is4() && cgnatPrefix.Contains(addr):
			return "cgnat"
		case IsCloudMetadataAddr(addr):
			return "link_local"
		case addr.IsPrivate():
			return "private"
		case hasZone || !PublicAddr(addr):
			return "non_public"
		default:
			return ""
		}
	}
	if IsCloudMetadataHost(h) {
		return "link_local"
	}
	if !Name(h) {
		return "non_public"
	}
	return ""
}

func parseAddrOrLegacy(h string) (netip.Addr, bool) {
	if a, err := netip.ParseAddr(h); err == nil {
		return a, true
	}
	return parseLegacyIPv4(h)
}

// PublicAddr reports whether addr is a globally routable unicast address.
func PublicAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	// Unwrap IPv4-mapped IPv6 (::ffff:127.0.0.1 -> 127.0.0.1) so IPv4 prefixes apply uniformly.
	addr = addr.Unmap()
	if IsCloudMetadataAddr(addr) {
		return false
	}
	if addr.Is6() && !ipv6GlobalUnicastPrefix.Contains(addr) {
		return false
	}
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	for _, p := range nonPublicPrefixes {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}
