package classify

import "strings"

// What callers are told when a page could not be fetched for one of these reasons.
const (
	DNSNotFoundMessage     = "Domain does not exist (DNS NXDOMAIN). Do not retry."
	SSRFBlockedMessage     = "Target or redirect resolved to a non-public/metadata IP address and was blocked."
	SchemeDowngradeMessage = "HTTPS-to-HTTP redirect downgrade is not permitted."
)

var (
	reResolverOnIP      = newLazyRegexp(`(?i)\s+on\s+(?:\[[0-9a-fA-F:.]+\]|(?:\d{1,3}\.){3}\d{1,3})(?::\d+)?\b`)
	reResolverIPPort    = newLazyRegexp(`\b(?:\d{1,3}\.){3}\d{1,3}:53:?\s*`)
	reSpaces            = newLazyRegexp(`\s{2,}`)
	reRedirectDowngrade = newLazyRegexp(`(?i)https-to-http\s+redirect\s+downgrade|scheme_downgrade|redirect\s+downgrade\s+to\s+cleartext\s+http`)
	reNotPublicTarget   = newLazyRegexp(`(?i)\b(?:blocked_ssrf|ssrf)\b|non-public(?:\s+ip|\s+peer|\s+address)?|metadata\s+(?:ip|endpoint|address|service)|private\s+(?:ip|network|address)|loopback\s+(?:ip|address)|link-local\s+(?:ip|address)|disallowed_url|disallowed\s+redirect\s+target|forbidden\s+redirect\s+target|resolved\s+to\s+(?:a\s+)?(?:private|loopback|link-local|reserved|non-public|internal)`)
)

// IsDNSNotFound reports whether a fetch failed because the domain does not exist.
func IsDNSNotFound(outcome, problem string) bool {
	return strings.EqualFold(outcome, "dns_not_found") || reDNSNotFoundCSGo.MatchString(problem)
}

// IsSchemeDowngrade reports whether a fetch failed because the site redirected from https to http.
func IsSchemeDowngrade(outcome, problem string) bool {
	return strings.EqualFold(outcome, "scheme_downgrade") || reRedirectDowngrade.MatchString(problem)
}

// IsNotPublicTarget reports whether a fetch was refused because the page or a redirect is not on the public internet.
func IsNotPublicTarget(outcome, problem string) bool {
	return !IsSchemeDowngrade(outcome, problem) && (strings.EqualFold(outcome, "blocked_ssrf") || reNotPublicTarget.MatchString(problem))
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
