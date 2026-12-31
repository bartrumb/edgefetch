package hubrules

import (
	"net/url"
	"strings"
)

// TokenlessGuardOptions controls request validation when an HTTP listener runs without a bearer token.
type TokenlessGuardOptions struct {
	// AllowedLoopbackPort pins loopback Host and Origin headers to one listening port when non-empty.
	AllowedLoopbackPort string
	// AllowContainerHost permits non-loopback service Host headers (for example inside an isolated container bridge
	// started with --allow-unauthenticated) while still refusing browser Origin/Sec-Fetch-Site requests and non-JSON writes.
	AllowContainerHost bool
	// AllowBrowserExtensionOrigin permits chrome-extension:// and moz-extension:// origins (for example the user-initiated
	// Tab Clipper posting to /v1/ingest-tab with X-EdgeFetch-Clipper: 1) while still refusing arbitrary web origins.
	AllowBrowserExtensionOrigin bool
	// AllowedExtensionIDs restricts accepted browser extension origins to an exact case-insensitive ID allowlist when non-empty.
	AllowedExtensionIDs []string
}

// ParseAllowedExtensionIDs parses a comma- or whitespace-separated list of browser extension IDs.
func ParseAllowedExtensionIDs(raw string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	}) {
		if id := strings.ToLower(strings.TrimSpace(part)); id != "" {
			out = append(out, id)
		}
	}
	return out
}

// IsBrowserExtensionOrigin reports whether raw is a well-formed chrome-extension:// or moz-extension:// origin
// (optionally restricted to allowedIDs when non-empty).
func IsBrowserExtensionOrigin(raw string, allowedIDs []string) bool {
	ou, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return isBrowserExtensionOrigin(ou, allowedIDs)
}

func isBrowserExtensionOrigin(ou *url.URL, allowedIDs []string) bool {
	if ou == nil {
		return false
	}
	scheme := strings.ToLower(ou.Scheme)
	if scheme != "chrome-extension" && scheme != "moz-extension" {
		return false
	}
	if ou.User != nil || ou.Host == "" || ou.Port() != "" || ou.Path != "" || ou.RawQuery != "" || ou.Fragment != "" {
		return false
	}
	if len(allowedIDs) > 0 {
		host := strings.ToLower(ou.Host)
		matched := false
		for _, id := range allowedIDs {
			if trimmed := strings.ToLower(strings.TrimSpace(id)); trimmed != "" && host == trimmed {
				matched = true
				break
			}
		}
		return matched
	}
	return true
}

// IsStrictLoopbackHostname reports whether h is literally 127.0.0.1, localhost, or ::1 (optionally bracketed as [::1]).
func IsStrictLoopbackHostname(h string) bool {
	trimmed := strings.TrimSpace(h)
	if strings.HasPrefix(trimmed, "[") && !strings.Contains(trimmed, ":") {
		return false
	}
	clean := strings.ToLower(strings.Trim(trimmed, "[]"))
	return clean == "127.0.0.1" || clean == "localhost" || clean == "::1"
}

func splitHostPortTokenless(rawHost string) (hostPart, portPart string) {
	if strings.HasPrefix(rawHost, "[") {
		if idx := strings.LastIndex(rawHost, "]:"); idx >= 0 {
			rest := rawHost[idx+2:]
			if !strings.ContainsAny(rest, ":]") {
				return rawHost[1:idx], rest
			}
		}
		return rawHost, ""
	}
	if strings.Count(rawHost, ":") == 1 {
		idx := strings.IndexByte(rawHost, ':')
		return rawHost[:idx], rawHost[idx+1:]
	}
	return rawHost, ""
}

func hasControlOrSpace(s string) bool {
	for _, r := range s {
		if r <= ' ' || r == 0x7f {
			return true
		}
	}
	return false
}

// ValidateTokenlessRequest validates Host, browser fetch metadata, Origin, and write Content-Type on an unauthenticated
// HTTP endpoint. It returns (0, "") when allowed, or an HTTP status code (403 or 415) and message when refused.
func ValidateTokenlessRequest(method, rawHost, origin, secFetchSite, contentType string, opts TokenlessGuardOptions) (int, string) {
	trimmedHost := strings.TrimSpace(rawHost)
	m := strings.ToUpper(strings.TrimSpace(method))
	isWrite := m == "POST" || m == "PUT" || m == "PATCH" || m == "DELETE"

	if opts.AllowContainerHost {
		if trimmedHost == "" || hasControlOrSpace(trimmedHost) {
			return 403, "missing or invalid Host header"
		}
		if sfs := strings.ToLower(strings.TrimSpace(secFetchSite)); sfs != "" && sfs != "none" {
			return 403, "browser requests are forbidden on unauthenticated server"
		}
		if strings.TrimSpace(origin) != "" {
			return 403, "cross-origin browser requests are forbidden"
		}
		if isWrite {
			ct := strings.ToLower(strings.TrimSpace(contentType))
			if !strings.HasPrefix(ct, "application/json") {
				return 415, "unauthenticated endpoints require Content-Type: application/json"
			}
		}
		return 0, ""
	}

	if trimmedHost == "" {
		return 403, "missing Host header on tokenless loopback server"
	}
	hostPart, portPart := splitHostPortTokenless(trimmedHost)
	if !IsStrictLoopbackHostname(hostPart) {
		return 403, "Host header must be 127.0.0.1, localhost, or [::1]"
	}
	wantPort := strings.TrimSpace(opts.AllowedLoopbackPort)
	if wantPort != "" && portPart != wantPort {
		return 403, "Host header port mismatch"
	}

	trimmedOrigin := strings.TrimSpace(origin)
	extensionOrigin := false
	if trimmedOrigin != "" {
		ou, oErr := url.Parse(trimmedOrigin)
		if oErr == nil && opts.AllowBrowserExtensionOrigin && isBrowserExtensionOrigin(ou, opts.AllowedExtensionIDs) {
			extensionOrigin = true
		} else if oErr != nil || (ou.Scheme != "http" && ou.Scheme != "https") || !IsStrictLoopbackHostname(ou.Hostname()) {
			return 403, "cross-origin browser requests are forbidden"
		} else if wantPort != "" && ou.Port() != wantPort {
			return 403, "Origin port mismatch"
		}
	}

	if !extensionOrigin {
		if sfs := strings.ToLower(strings.TrimSpace(secFetchSite)); sfs == "cross-site" {
			return 403, "cross-site browser requests are forbidden"
		}
	}

	if isWrite {
		ct := strings.ToLower(strings.TrimSpace(contentType))
		if !strings.HasPrefix(ct, "application/json") {
			return 415, "tokenless loopback endpoints require Content-Type: application/json"
		}
	}
	return 0, ""
}
