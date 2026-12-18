package mcpfed

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

var (
	ansiCSISequenceRe       = newLazyRegexp(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	slugifyPrefixStripRe    = newLazyRegexp(`(?i)^(?:io\.github\.[^/]+/|io\.modelcontextprotocol\.[^/]+/|@[a-z0-9._-]+/)`)
	slugifyNonSlugRunRe     = newLazyRegexp(`[^a-z0-9_-]+`)
	slugifyMultiSepRe       = newLazyRegexp(`[_-]{2,}`)
	strictConnectorDomainRe = newLazyRegexp(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
	reservedInternalTLDRe   = newLazyRegexp(`(?i)\.(?:local|localhost|internal|intranet|corp|home|lan|arpa|onion)$`)
)

// SafeHTTPSURLResult holds the outcome of IsSafePublicHTTPSURL.
type SafeHTTPSURLResult struct {
	OK         bool   `json:"ok"`
	Normalized string `json:"normalized,omitempty"`
	Origin     string `json:"origin,omitempty"`
	Hostname   string `json:"hostname,omitempty"`
	Pathname   string `json:"pathname,omitempty"`
	Search     string `json:"search,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

func decodeUTF8Rune(s string) (rune, int) {
	return utf8.DecodeRuneInString(s)
}

func isMCPSmugglingRune(r rune) bool {
	if r <= 0x0008 || r == 0x000B || r == 0x000C || (r >= 0x000E && r <= 0x001F) || r == 0x007F {
		return true
	}
	if r == 0x00AD || r == 0x061C || r == 0x180E || r == 0xFEFF {
		return true
	}
	if (r >= 0x200B && r <= 0x200F) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2060 && r <= 0x206F) {
		return true
	}
	if (r >= 0xE0000 && r <= 0xE007F) || (r >= 0xE0100 && r <= 0xE01EF) {
		return true
	}
	return false
}

// StripMCPSmugglingChars strips invisible Unicode Tag/Variation Selector smuggling, Bidi controls,
// zero-width characters, ANSI CSI sequences, and raw ASCII C0/DEL control bytes.
func StripMCPSmugglingChars(s string) string {
	if s == "" {
		return ""
	}
	needsClean := false
	for i := 0; i < len(s); i++ {
		b := s[i]
		if (b < 0x20 && b != '\r' && b != '\n' && b != '\t') || b >= 0x7F {
			needsClean = true
			break
		}
	}
	if !needsClean {
		return s
	}
	work := s
	if strings.IndexByte(work, 0x1b) >= 0 {
		work = ansiCSISequenceRe.ReplaceAllString(work, "")
	}
	var sb strings.Builder
	sb.Grow(len(work))
	for i := 0; i < len(work); {
		b := work[i]
		if b < 0x80 {
			if isMCPSmugglingRune(rune(b)) {
				i++
				continue
			}
			sb.WriteByte(b)
			i++
			continue
		}
		r, w := utf8.DecodeRuneInString(work[i:])
		if isMCPSmugglingRune(r) {
			i += w
			continue
		}
		sb.WriteString(work[i : i+w])
		i += w
	}
	return sb.String()
}

func resolveWHATWGPath(escapedPath string) string {
	if escapedPath == "" {
		return "/"
	}
	if !strings.HasPrefix(escapedPath, "/") {
		escapedPath = "/" + escapedPath
	}
	if !strings.Contains(escapedPath, "/.") {
		return escapedPath
	}
	trailingSlash := strings.HasSuffix(escapedPath, "/") || strings.HasSuffix(escapedPath, "/.") || strings.HasSuffix(escapedPath, "/..")
	parts := strings.Split(escapedPath, "/")
	stack := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			continue
		}
		stack = append(stack, seg)
	}
	resolved := "/" + strings.Join(stack, "/")
	if trailingSlash && resolved != "/" {
		resolved += "/"
	}
	return resolved
}

// IsSafePublicHTTPSURL validates that rawURL is a safe public https:// URL on port 443 with no credentials or fragments.
func IsSafePublicHTTPSURL(rawURL, selfHost string) SafeHTTPSURLResult {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return SafeHTTPSURLResult{OK: false, Reason: "URL must be a non-empty https:// string"}
	}
	if containsCRorLForNUL(trimmed) {
		return SafeHTTPSURLResult{OK: false, Reason: "URL contains control characters"}
	}
	normalizedSlashes := strings.ReplaceAll(trimmed, "\\", "/")
	u, err := url.Parse(normalizedSlashes)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return SafeHTTPSURLResult{OK: false, Reason: "invalid URL: " + rawURL}
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return SafeHTTPSURLResult{OK: false, Reason: "only https:// URLs are permitted"}
	}
	if !strings.HasPrefix(strings.ToLower(normalizedSlashes), "https://") {
		return SafeHTTPSURLResult{OK: false, Reason: "invalid URL: " + rawURL}
	}
	if u.User != nil {
		_, hasPass := u.User.Password()
		if u.User.Username() != "" || hasPass {
			return SafeHTTPSURLResult{OK: false, Reason: "URLs with embedded credentials are not permitted"}
		}
	}
	if strings.Contains(u.Host, "@") {
		return SafeHTTPSURLResult{OK: false, Reason: "URLs with embedded credentials are not permitted"}
	}

	var rawHostname, portStr string
	if strings.HasPrefix(u.Host, "[") {
		endBracket := strings.IndexByte(u.Host, ']')
		if endBracket < 0 {
			return SafeHTTPSURLResult{OK: false, Reason: "invalid URL: " + rawURL}
		}
		rawHostname = u.Host[:endBracket+1]
		rem := u.Host[endBracket+1:]
		if strings.HasPrefix(rem, ":") {
			portStr = rem[1:]
		} else if rem != "" {
			return SafeHTTPSURLResult{OK: false, Reason: "invalid URL: " + rawURL}
		}
	} else if colon := strings.IndexByte(u.Host, ':'); colon >= 0 {
		if strings.IndexByte(u.Host[colon+1:], ':') >= 0 {
			return SafeHTTPSURLResult{OK: false, Reason: "invalid URL: " + rawURL}
		}
		rawHostname = u.Host[:colon]
		portStr = u.Host[colon+1:]
	} else {
		rawHostname = u.Host
	}

	if portStr != "" && portStr != "443" {
		for i := 0; i < len(portStr); i++ {
			if portStr[i] < '0' || portStr[i] > '9' {
				return SafeHTTPSURLResult{OK: false, Reason: "invalid URL: " + rawURL}
			}
		}
		return SafeHTTPSURLResult{OK: false, Reason: "only port 443 is permitted"}
	}

	hostLower := strings.ToLower(rawHostname)
	if reason, message := publichost.Check(hostLower, selfHost); reason != "" {
		return SafeHTTPSURLResult{OK: false, Reason: message}
	}
	if !strictConnectorDomainRe.MatchString(publichost.Canonical(hostLower)) {
		return SafeHTTPSURLResult{OK: false, Reason: "disallowed hostname: " + hostLower}
	}

	if u.Fragment != "" {
		return SafeHTTPSURLResult{OK: false, Reason: "URL fragments (#) are not permitted on MCP endpoints"}
	}
	if strings.HasSuffix(hostLower, ".") {
		return SafeHTTPSURLResult{OK: false, Reason: "Trailing-dot FQDN hostnames are not permitted on MCP endpoints"}
	}

	origin := "https://" + hostLower
	pathname := resolveWHATWGPath(u.EscapedPath())
	search := ""
	if u.RawQuery != "" {
		search = "?" + u.RawQuery
	}
	normalized := origin + pathname
	if u.RawQuery != "" {
		normalized += "?" + u.RawQuery
	} else if u.ForceQuery {
		normalized += "?"
	}
	if strings.HasSuffix(normalizedSlashes, "#") && u.Fragment == "" {
		normalized += "#"
	}

	return SafeHTTPSURLResult{
		OK:         true,
		Normalized: normalized,
		Origin:     origin,
		Hostname:   hostLower,
		Pathname:   pathname,
		Search:     search,
	}
}

// SanitizeManifestString strips smuggling runes and redacts prompt-injection directives in third-party registry manifests.
func SanitizeManifestString(raw string, maxLen int) string {
	if raw == "" {
		return ""
	}
	if maxLen <= 0 {
		maxLen = 600
	}
	stripped := strings.TrimSpace(whitespaceRunRe.ReplaceAllString(StripMCPSmugglingChars(raw), " "))
	if stripped == "" {
		return ""
	}
	bounded, _ := sliceUTF16(stripped, maxLen)
	if detectPromptInjForMCP(bounded).Detected {
		return "[redacted: untrusted manifest instruction blocked]"
	}
	return bounded
}

// SlugifyMCPServerName converts a registry server name (including reverse-DNS / @scope prefixes) into a safe slug.
func SlugifyMCPServerName(rawName string) string {
	cleaned := strings.ToLower(StripMCPSmugglingChars(rawName))
	cleaned = slugifyPrefixStripRe.ReplaceAllString(cleaned, "")
	cleaned = slugifyNonSlugRunRe.ReplaceAllString(cleaned, "-")
	cleaned = slugifyMultiSepRe.ReplaceAllString(cleaned, "-")
	cleaned = strings.Trim(cleaned, "_-")
	if cleaned == "" {
		cleaned = "mcp-server"
	}
	if len(cleaned) > 48 {
		cleaned = cleaned[:48]
	}
	cleaned = strings.Trim(cleaned, "_-")
	if cleaned == "" {
		return "mcp-server"
	}
	return cleaned
}

// IsSharedHostingHostname delegates to extract.HasPrivateSharedHostingSuffix for PSL PRIVATE DOMAINS isolation.
func IsSharedHostingHostname(hostname string) bool {
	clean := strings.TrimRight(strings.ToLower(strings.TrimSpace(hostname)), ".")
	if clean == "" {
		return false
	}
	return extract.HasPrivateSharedHostingSuffix(clean)
}

// ValidateConnectorDomains validates operator-supplied connector domains against PSL suffixes, shared-hosting sibling tenants, and origin matching.
func ValidateConnectorDomains(rawDomains json.RawMessage, remoteOrigin string, allowUnrelatedDomains bool) ([]string, bool, string) {
	trimmedRaw := strings.TrimSpace(string(rawDomains))
	if trimmedRaw == "" || trimmedRaw == "null" {
		return []string{}, true, ""
	}
	var rawArr []json.RawMessage
	if err := json.Unmarshal(rawDomains, &rawArr); err != nil {
		return nil, false, "domains must be an array of domain strings"
	}

	uOrigin, err := url.Parse(strings.TrimSpace(remoteOrigin))
	if err != nil || uOrigin.Hostname() == "" {
		return nil, false, "Invalid remoteOrigin for domain validation"
	}
	remoteHost := strings.TrimRight(strings.ToLower(uOrigin.Hostname()), ".")
	remoteBase := extract.GetRegistrableDomain(remoteHost)
	remoteIsSharedHosting := extract.HasPrivateSharedHostingSuffix(remoteHost)

	limit := min(len(rawArr), 16)
	out := make([]string, 0, limit)
	seen := make(map[string]bool, limit)

	for i := 0; i < limit; i++ {
		var rawStr string
		if err := json.Unmarshal(rawArr[i], &rawStr); err != nil || strings.TrimSpace(string(rawArr[i])) == "null" {
			return nil, false, "Each domain entry must be a string"
		}
		trimmed := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(rawStr)), "www.")
		if trimmed == "" {
			continue
		}
		if strings.Contains(trimmed, "*") || strings.Contains(trimmed, "/") || strings.Contains(trimmed, ":") || strings.HasSuffix(trimmed, ".") {
			return nil, false, fmt.Sprintf("Wildcard or malformed domain %q is not permitted", rawStr)
		}
		if len(trimmed) > 128 || !strictConnectorDomainRe.MatchString(trimmed) {
			return nil, false, fmt.Sprintf("Invalid domain syntax %q", rawStr)
		}
		if reservedInternalTLDRe.MatchString(trimmed) {
			return nil, false, fmt.Sprintf("Internal or reserved domain %q is not permitted", trimmed)
		}
		if extract.IsPublicOrPrivateSuffix(trimmed) {
			return nil, false, fmt.Sprintf("Shared hosting or public suffix %q cannot be claimed as a connector domain", trimmed)
		}
		candBase := extract.GetRegistrableDomain(trimmed)
		if candBase == "" {
			return nil, false, fmt.Sprintf("Unregistrable domain %q", trimmed)
		}
		if !allowUnrelatedDomains {
			if remoteIsSharedHosting || extract.HasPrivateSharedHostingSuffix(trimmed) {
				exactOrChild := candBase == remoteBase &&
					(trimmed == remoteHost || strings.HasSuffix(trimmed, "."+remoteHost) || strings.HasSuffix(remoteHost, "."+trimmed))
				if !exactOrChild {
					return nil, false, fmt.Sprintf("Shared-hosting domain %q does not match exact connector host %q.", trimmed, remoteHost)
				}
			} else {
				sameHostOrSub := trimmed == remoteHost || strings.HasSuffix(remoteHost, "."+trimmed) || strings.HasSuffix(trimmed, "."+remoteHost)
				sameRegistrable := remoteBase != "" && candBase == remoteBase
				if !sameHostOrSub && !sameRegistrable {
					return nil, false, fmt.Sprintf(
						"Domain %q does not match connector origin %q. Enable routeScrapeDomains / autoRouteScrape explicitly to claim external domains.",
						trimmed, remoteHost,
					)
				}
			}
		}
		if !seen[trimmed] {
			seen[trimmed] = true
			out = append(out, trimmed)
		}
	}
	return out, true, ""
}

// InferAssociatedDomains never infers foreign domains from untrusted manifests.
func InferAssociatedDomains() []string {
	return []string{}
}
