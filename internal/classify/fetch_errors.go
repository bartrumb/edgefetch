package classify

import (
	"net/netip"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

// What callers are told when a page could not be fetched for one of these reasons.
const (
	DNSNotFoundMessage     = "Domain does not exist (DNS NXDOMAIN). Do not retry."
	SSRFBlockedMessage     = "Target or redirect resolved to a non-public/metadata IP address and was blocked."
	SchemeDowngradeMessage = "HTTPS-to-HTTP redirect downgrade is not permitted."
)

var (
	reResolverOnIP    = newLazyRegexp(`(?i)\s+on\s+(?:\[[0-9a-fA-F:.]+\]|(?:\d{1,3}\.){3}\d{1,3})(?::\d+)?\b`)
	reResolverIPPort  = newLazyRegexp(`\b(?:\d{1,3}\.){3}\d{1,3}:53:?\s*`)
	reSpaces          = newLazyRegexp(`(?i)\s{2,}`)
	reNotPublicTarget = newLazyRegexp(`(?i)\b(?:blocked_ssrf|ssrf)\b|non-public(?:\s+ip|\s+peer|\s+address)?|metadata\s+(?:ip|endpoint|address|service)|private\s+(?:ip|network|address)|loopback\s+(?:ip|address)|link-local\s+(?:ip|address)|disallowed_url|disallowed\s+redirect\s+target|forbidden\s+redirect\s+target|resolved\s+to\s+(?:a\s+)?(?:private|loopback|link-local|reserved|non-public|internal)`)
	reIPLiteral       = newLazyRegexp(`(?:\[[0-9a-fA-F:.]+\]|\b(?:\d{1,3}\.){3}\d{1,3}\b|(?:[0-9a-fA-F]{1,4}:){2,7}[0-9a-fA-F]{0,4}|:(?::[0-9a-fA-F]{1,4}){1,7}(?:\.(?:\d{1,3}\.){2}\d{1,3})?|[0-9a-fA-F]{1,4}::(?:[0-9a-fA-F]{1,4}:){0,5}[0-9a-fA-F]{0,4}(?:\.(?:\d{1,3}\.){2}\d{1,3})?)`)
	cgnatPrefix       = netip.MustParsePrefix("100.64.0.0/10")
)

// IsDNSNotFound reports whether a fetch failed because the domain does not exist.
func IsDNSNotFound(outcome, problem string) bool {
	return strings.EqualFold(outcome, "dns_not_found") || reDNSNotFound.MatchString(problem)
}

// IsSchemeDowngrade reports whether a fetch failed because the site redirected from https to http.
func IsSchemeDowngrade(outcome, problem string) bool {
	return strings.EqualFold(outcome, "scheme_downgrade") || reSchemeDowngrade.MatchString(problem)
}

// IsNotPublicTarget reports whether a fetch was refused because the page or a redirect is not on the public internet.
func IsNotPublicTarget(outcome, problem string) bool {
	return !IsSchemeDowngrade(outcome, problem) && (strings.EqualFold(outcome, "blocked_ssrf") || reNotPublicTarget.MatchString(problem))
}

func isASCIIIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// SSRFAddressClass maps any non-public IP literal or category name in an SSRF error to a safe, non-identifying
// RFC address class (never returning raw IP digits).
func SSRFAddressClass(message string) string {
	for _, loc := range reIPLiteral.get().FindAllStringIndex(message, 8) {
		raw := message[loc[0]:loc[1]]
		if raw[0] != '[' {
			if (loc[0] > 0 && isASCIIIdentByte(message[loc[0]-1])) || (loc[1] < len(message) && isASCIIIdentByte(message[loc[1]])) {
				continue
			}
		}
		cand := strings.Trim(raw, "[]")
		addr, err := netip.ParseAddr(cand)
		if err != nil {
			continue
		}
		addr = addr.Unmap()
		if publichost.PublicAddr(addr) {
			continue
		}
		switch {
		case addr.IsUnspecified():
			return "unspecified"
		case addr.IsLoopback():
			return "loopback"
		case addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast():
			return "link_local"
		case addr.Is4() && cgnatPrefix.Contains(addr):
			return "cgnat"
		case publichost.IsCloudMetadataAddr(addr):
			return "link_local"
		case addr.Is4() && addr.IsPrivate():
			return "private_rfc1918"
		case addr.Is6() && addr.IsPrivate():
			return "unique_local_ipv6"
		case addr.IsMulticast():
			return "multicast"
		default:
			return "non_public"
		}
	}
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, "unspecified"):
		return "unspecified"
	case strings.Contains(lower, "loopback") || strings.Contains(lower, "localhost"):
		return "loopback"
	case strings.Contains(lower, "link-local") || strings.Contains(lower, "link_local") || strings.Contains(lower, "metadata"):
		return "link_local"
	case strings.Contains(lower, "cgnat"):
		return "cgnat"
	case strings.Contains(lower, "multicast"):
		return "multicast"
	case strings.Contains(lower, "unique_local"):
		return "unique_local_ipv6"
	case strings.Contains(lower, "private_rfc1918") || strings.Contains(lower, "private"):
		return "private_rfc1918"
	case strings.Contains(lower, "non-public") || strings.Contains(lower, "non_public") || strings.Contains(lower, "disallowed hostname"):
		return "non_public"
	}
	return ""
}

// SSRFPhase infers which fetch stage triggered an SSRF block when not recorded explicitly.
func SSRFPhase(problem string, hop int, inRobots bool) string {
	if inRobots {
		return "robots"
	}
	if hop > 0 {
		return "redirect"
	}
	lower := strings.ToLower(problem)
	if strings.Contains(lower, "robots") {
		return "robots"
	}
	if strings.Contains(lower, "redirect") {
		return "redirect"
	}
	return "target"
}

// ScrubResolverIP removes the address of the DNS resolver (`on 127.0.0.11:53`) from an error message.
func ScrubResolverIP(message string) string {
	if message == "" {
		return message
	}
	message = reResolverOnIP.ReplaceAllString(message, "")
	message = reResolverIPPort.ReplaceAllString(message, "")
	return strings.TrimSpace(reSpaces.ReplaceAllString(message, " "))
}
