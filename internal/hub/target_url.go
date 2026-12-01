package hub

import (
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

// Target URL rejections, with the Cloudflare hub's reasons and messages (validatePublicHttpsTargetUrl in
// hub/src/overflow.ts). Callers answer them as `400 invalid_url` with the message.
const (
	targetURLInvalid     = "invalid_url"
	targetURLScheme      = "scheme_not_allowed"
	targetURLCredentials = "credentials_not_allowed"
	targetURLPort        = "port_not_allowed"
	targetURLIPLiteral   = "ip_literal_not_allowed"
	targetURLSSRF        = "ssrf"
)

var reNumericTLD = regexp.MustCompile(`(?i)^(?:\d+|0x[0-9a-f]+)$`)

// validateTargetURL checks a caller-supplied target URL. It returns an empty reason when the URL may be fetched,
// otherwise the reason and the message to show. allow is the node's URL policy, which has the final say on hosts.
func validateTargetURL(raw string, allow func(*url.URL) error) (reason, message string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return targetURLInvalid, "url must be a non-empty https:// string"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return targetURLInvalid, "invalid URL: " + raw
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return targetURLScheme, "only https:// URLs are permitted"
	}
	if u.User != nil {
		return targetURLCredentials, "URLs with embedded credentials are not permitted"
	}
	if p := u.Port(); p != "" && p != "443" {
		return targetURLPort, "only port 443 is permitted"
	}
	host := u.Hostname()
	if addr, err := netip.ParseAddr(host); err == nil {
		if isPublicIP(addr) {
			return targetURLIPLiteral, "IP address literals are not allowed (" + host + "); provide a public DNS hostname."
		}
		return targetURLSSRF, "disallowed non-public IP address (" + host + "): private, loopback, and metadata IPs are blocked"
	}
	labels := strings.Split(host, ".")
	if reNumericTLD.MatchString(labels[len(labels)-1]) {
		// Shorthand and hex IPv4 forms (127.1, 0x7f.1) reach internal addresses.
		return targetURLSSRF, "disallowed non-public IP address (" + host + "): private, loopback, and metadata IPs are blocked"
	}
	if allow != nil && allow(u) != nil {
		return targetURLSSRF, "disallowed hostname: " + host
	}
	return "", ""
}

func isPublicIP(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsGlobalUnicast() && !a.IsPrivate() && !a.IsLoopback() && !a.IsLinkLocalUnicast()
}
