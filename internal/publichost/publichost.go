// Package publichost decides which hosts are on the public internet.
//
// It looks at names and literal addresses only. The address that a name resolves to is checked when the connection is
// made (politeness.CheckPublicPeerAddress), with the same table of addresses.
package publichost

import (
	"net/netip"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// notPublic lists domains that are never public, together with everything below them: names of local networks, cloud
// metadata services, and DNS services that turn any name into the address written in it (10.0.0.1.nip.io).
var notPublic = map[string]bool{
	"arpa": true, "corp": true, "home": true, "internal": true, "intranet": true, "lan": true,
	"local": true, "localdomain": true, "localhost": true, "onion": true,
	"metadata.goog": true, "metadata.tencentyun.com": true,
	"1u.ms": true, "localtest.me": true, "lvh.me": true, "nip.io": true, "rebind.network": true, "sslip.io": true,
	"traefik.me": true, "vcap.me": true, "xip.io": true,
}

// Canonical returns host in lower case, without brackets around an IPv6 address and without one final dot.
func Canonical(host string) string {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		return host[1 : len(host)-1]
	}
	return host
}

// Name reports whether host is a DNS name that can exist on the public internet. IP addresses in any notation, names
// with a single label and names of local networks are not.
func Name(host string) bool {
	rest := Canonical(host)
	if len(rest) > 253 || !strings.Contains(rest, ".") {
		return false
	}
	for {
		if notPublic[rest] {
			return false
		}
		label, after, more := strings.Cut(rest, ".")
		if !validLabel(label) {
			return false
		}
		if !more {
			// No top-level domain starts with a digit, but short and hexadecimal addresses end that way (127.1, 0x7f.1).
			first, _ := utf8.DecodeRuneInString(label)
			return unicode.IsLetter(first)
		}
		rest = after
	}
}

func validLabel(label string) bool {
	if label == "" || utf8.RuneCountInString(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for _, r := range label {
		if !validRune(r) {
			return false
		}
	}
	return true
}

func validRune(r rune) bool {
	if r < utf8.RuneSelf {
		return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_'
	}
	return (unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r)) && !Lookalike(r) &&
		r != utf8.RuneError && (r < 0xFE00 || r > 0xFE0F) && (r < 0xE0000 || r > 0xE01EF)
}

// Lookalike reports whether r is another form of a common character, such as a full-width digit. DNS turns these into
// the common character, so a name that contains one is not the name that will be looked up.
func Lookalike(r rune) bool {
	switch r {
	case 0x00AA, 0x00B2, 0x00B3, 0x00B5, 0x00B9, 0x00BA, 0x0130, 0x0149, 0x017F, 0x037A, 0x1D78, 0x2C7C, 0x2C7D, 0xA770, 0xA7F8, 0xA7F9:
		return true
	}
	for _, span := range lookalikes {
		if r >= span[0] && r <= span[1] {
			return true
		}
	}
	return false
}

var lookalikes = [][2]rune{
	{0x1D2C, 0x1D6A}, {0x1D9B, 0x1DBF}, {0x2070, 0x209F}, {0x2100, 0x218F}, {0x2460, 0x24FF}, {0x3200, 0x33FF},
	{0xF900, 0xFDFF}, {0xFE30, 0xFFEF}, {0x1D400, 0x1D7FF}, {0x1F100, 0x1F2FF}, {0x2F800, 0x2FA1F},
}

// Reasons why a URL may not be fetched.
const (
	Invalid     = "invalid_url"
	Scheme      = "scheme_not_allowed"
	Credentials = "credentials_not_allowed"
	Port        = "port_not_allowed"
	IPLiteral   = "ip_literal_not_allowed"
	NotPublic   = "ssrf"
)

// CheckURL returns why u is not a public https:// address on port 443, or two empty strings. self is the hub's own
// host name: a hub never fetches from itself.
func CheckURL(u *url.URL, self string) (reason, message string) {
	if !strings.EqualFold(u.Scheme, "https") {
		return Scheme, "only https:// URLs are permitted"
	}
	if u.User != nil {
		return Credentials, "URLs with embedded credentials are not permitted"
	}
	if port := u.Port(); port != "" && port != "443" {
		return Port, "only port 443 is permitted"
	}
	return Check(u.Hostname(), self)
}

// isSelfOrSubdomain reports whether host equals self or is a subdomain of self (when self is non-empty).
func isSelfOrSubdomain(host, self string) bool {
	cHost := Canonical(host)
	cSelf := Canonical(self)
	return cSelf != "" && (cHost == cSelf || strings.HasSuffix(cHost, "."+cSelf))
}

// Check is CheckURL for a host alone.
func Check(host, self string) (reason, message string) {
	public, address := Address(host)
	switch {
	case address && public:
		return IPLiteral, "IP address literals are not allowed (" + host + "); provide a public DNS hostname."
	case address:
		return NotPublic, "disallowed non-public IP address (" + host + "): private, loopback, and metadata IPs are blocked"
	case !Name(host) || isSelfOrSubdomain(host, self):
		return NotPublic, "disallowed hostname: " + host
	}
	return "", ""
}

// Address reports whether host is an IP address rather than a name, and whether that address is public. Short, octal
// and hexadecimal notations count as addresses that are not public.
func Address(host string) (public, address bool) {
	host = Canonical(host)
	if a, err := netip.ParseAddr(host); err == nil {
		return PublicAddr(a), true
	}
	if strings.ContainsAny(host, ":[]") {
		return false, true
	}
	last := host[strings.LastIndexByte(host, '.')+1:]
	digits, hex := strings.CutPrefix(last, "0x")
	if digits == "" {
		return false, false
	}
	for _, c := range digits {
		if (c < '0' || c > '9') && (!hex || c < 'a' || c > 'f') {
			return false, false
		}
	}
	return false, true
}
