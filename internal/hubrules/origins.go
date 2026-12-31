package hubrules

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// MCPOAuthBindCookie is the unprefixed name of the short-lived cookie binding a browser to an MCP OAuth sign-in.
const MCPOAuthBindCookie = "ef_mcp_oauth_bind"

// trustedMCPHosts are the web apps that run MCP clients in the browser. Their subdomains count too.
var trustedMCPHosts = []string{
	"claude.ai", "claude.com", "antigravity.google", "gemini.google.com", "aistudio.google.com",
	"chatgpt.com", "openai.com", "platform.openai.com", "grok.com", "x.ai",
	"perplexity.ai", "mistral.ai", "cursor.sh", "cursor.com", "vscode.dev", "insiders.vscode.dev",
	"windsurf.com", "codeium.com", "modelcontextprotocol.io", "smithery.ai",
}

var hostName = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z0-9_-]+(\.[a-z0-9_-]+)*$`) })

// webURL reads an http or https address. It refuses what browsers and Go read differently (backslashes, control
// characters, hosts that are not plain ASCII), so that no address means one thing here and another in the browser.
func webURL(raw string) (*url.URL, bool) {
	for _, c := range raw {
		if c <= ' ' || c == '\\' || c == 0x7F {
			return nil, false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || strings.Contains(u.Host, "@") || strings.HasSuffix(u.Hostname(), ".") {
		return nil, false
	}
	host := hostOf(u)
	if !IsLoopbackHost(host) && !hostName().MatchString(host) {
		return nil, false
	}
	return u, true
}

func hostOf(u *url.URL) string { return strings.TrimRight(strings.ToLower(u.Hostname()), ".") }

// originOf is the origin of u as a browser writes it, or of nothing as "".
func originOf(u *url.URL) string {
	host, port := hostOf(u), u.Port()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" && !(u.Scheme == "http" && port == "80" || u.Scheme == "https" && port == "443") {
		host += ":" + port
	}
	return u.Scheme + "://" + host
}

func originOfAddress(raw string) string {
	if u, ok := webURL(strings.TrimSpace(raw)); ok {
		return originOf(u)
	}
	return ""
}

// EffectiveOrigin resolves a configured public origin when valid, falling back to the request origin.
func EffectiveOrigin(self, public string) string {
	if o := originOfAddress(public); o != "" {
		return o
	}
	if o := originOfAddress(self); o != "" {
		return o
	}
	return strings.TrimRight(strings.TrimSpace(self), "/")
}

// OAuthBrowserOrigin checks whether origin is trusted for OAuth/MCP browser calls and builds the matching CORS headers.
func OAuthBrowserOrigin(origin, self string, extra []string) (bool, map[string]string) {
	trusted := TrustedBrowserOrigin(origin, self, extra)
	trimmed := strings.TrimSpace(origin)
	if !trusted || trimmed == "" {
		return trusted, map[string]string{}
	}
	allowOrigin := trimmed
	if !strings.HasPrefix(trimmed, "vscode-webview:") {
		if u, ok := webURL(trimmed); ok {
			allowOrigin = originOf(u)
		}
	}
	return true, map[string]string{
		"access-control-allow-origin":  allowOrigin,
		"access-control-allow-methods": "GET, POST, OPTIONS",
		"access-control-allow-headers": "authorization, x-api-key, content-type, accept, mcp-protocol-version, mcp-session-id, traceparent",
		"vary":                         "Origin",
	}
}

// FormatCookie serializes an HttpOnly Set-Cookie header value.
func FormatCookie(name, value string, maxAge int, path, sameSite string, secure bool) string {
	if sameSite == "" {
		sameSite = "Lax"
	}
	if path == "" {
		path = "/"
	}
	out := name + "=" + value + "; HttpOnly; SameSite=" + sameSite + "; Path=" + path + "; Max-Age=" + strconv.Itoa(maxAge)
	if secure {
		out += "; Secure"
	}
	return out
}

// ParsePublicOrigin reads a configured public origin (such as EDGEFETCH_PUBLIC_ORIGIN) and returns its canonical
// origin, scheme with trailing colon (protocol), and host[:port]. Returns empty strings if invalid.
func ParsePublicOrigin(raw string) (origin, protocol, host string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 2048 {
		return "", "", ""
	}
	for _, c := range trimmed {
		if c <= ' ' || c == '\\' || c == 0x7F {
			return "", "", ""
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || strings.Contains(u.Host, "@") {
		return "", "", ""
	}
	hostname := strings.ToLower(u.Hostname())
	if hostname == "" || strings.HasSuffix(hostname, ".") || strings.Contains(hostname, "..") {
		return "", "", ""
	}
	if !IsLoopbackHost(hostname) && !validPublicHostname(hostname) {
		return "", "", ""
	}
	portStr := ""
	if port := u.Port(); port != "" {
		portNum, pErr := strconv.Atoi(port)
		if pErr != nil || portNum < 1 || portNum > 65535 {
			return "", "", ""
		}
		if !((u.Scheme == "http" && portNum == 80) || (u.Scheme == "https" && portNum == 443)) {
			portStr = strconv.Itoa(portNum)
		}
	}
	authority := hostOf(u)
	if strings.Contains(authority, ":") {
		authority = "[" + authority + "]"
	}
	if portStr != "" {
		authority += ":" + portStr
	}
	if authority == "" {
		return "", "", ""
	}
	return u.Scheme + "://" + authority, u.Scheme + ":", authority
}

func validPublicHostname(host string) bool {
	if len(host) == 0 || len(host) > 255 {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return false
			}
		}
	}
	return true
}

// IsLoopbackHost reports whether the host is this computer, by one of the names that a browser cannot be lied to about.
func IsLoopbackHost(host string) bool {
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1", "[::1]":
		return true
	}
	return false
}

// hostAllowed reports whether the host is in the list or below an entry of it. `*.example.com` and `.example.com` mean
// the same as `example.com`.
func hostAllowed(host string, allowed []string) bool {
	for _, entry := range allowed {
		entry = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(entry)), "*.")
		entry = strings.TrimRight(strings.TrimPrefix(entry, "."), ".")
		if entry != "" && (host == entry || strings.HasSuffix(host, "."+entry)) {
			return true
		}
	}
	return false
}

// parseAllowlistEntry splits an OAUTH_REDIRECT_ALLOWLIST entry into its host pattern, whether subdomains are permitted,
// and an optional path prefix (without trailing slash).
func parseAllowlistEntry(raw string) (host string, wildcard bool, pathPrefix string, ok bool) {
	entry := strings.TrimSpace(raw)
	if entry == "" {
		return "", false, "", false
	}
	rawHost, rawPath, hasPath := strings.Cut(entry, "/")
	rawHost = strings.ToLower(strings.TrimSpace(rawHost))
	if strings.HasPrefix(rawHost, "*.") {
		wildcard = true
		rawHost = rawHost[2:]
	} else if strings.HasPrefix(rawHost, ".") {
		wildcard = true
		rawHost = rawHost[1:]
	}
	rawHost = strings.TrimRight(rawHost, ".")
	if rawHost == "" || strings.Contains(rawHost, "*") {
		return "", false, "", false
	}
	if hasPath {
		trimmedPath := strings.TrimRight(rawPath, "/")
		if trimmedPath != "" {
			pathPrefix = "/" + trimmedPath
		}
	}
	return rawHost, wildcard, pathPrefix, true
}

func allowlistHostMatches(host, entryHost string, wildcard bool) bool {
	if wildcard {
		return host == entryHost || strings.HasSuffix(host, "."+entryHost)
	}
	return host == entryHost
}

// extraHostAllowed matches OAUTH_REDIRECT_ALLOWLIST entries against a browser Origin host. Bare hosts match exactly;
// subdomains require a leading `*.` or `.`. Any optional `/path` suffix is ignored for Origin matching.
func extraHostAllowed(host string, allowed []string) bool {
	for _, raw := range allowed {
		entryHost, wildcard, _, ok := parseAllowlistEntry(raw)
		if ok && allowlistHostMatches(host, entryHost, wildcard) {
			return true
		}
	}
	return false
}

// redirectEntryAllowed matches a parsed https URL against OAUTH_REDIRECT_ALLOWLIST entries. Bare hosts match exactly;
// subdomains require a leading `*.` or `.`. When an entry includes a `/path` suffix, the URL path must equal that prefix
// or sit beneath it without dot segments or percent-encoding differences.
func redirectEntryAllowed(u *url.URL, allowed []string) bool {
	host := hostOf(u)
	for _, raw := range allowed {
		entryHost, wildcard, pathPrefix, ok := parseAllowlistEntry(raw)
		if !ok || !allowlistHostMatches(host, entryHost, wildcard) {
			continue
		}
		if pathPrefix == "" {
			return true
		}
		if hasDotSegment(u.Path) || u.Path != u.EscapedPath() {
			continue
		}
		if u.EscapedPath() == pathPrefix || strings.HasPrefix(u.EscapedPath(), pathPrefix+"/") {
			return true
		}
	}
	return false
}

// TrustedBrowserOrigin reports whether a page with this Origin header may call the MCP and OAuth endpoints. Programs
// send no Origin. extra are the hosts in OAUTH_REDIRECT_ALLOWLIST.
func TrustedBrowserOrigin(origin, self string, extra []string) bool {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return true
	}
	if id, ok := strings.CutPrefix(origin, "vscode-webview://"); ok {
		return id != "" && strings.Trim(strings.ToLower(id), "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
	}
	u, ok := webURL(origin)
	if !ok {
		return false
	}
	host := hostOf(u)
	if IsLoopbackHost(host) {
		return true
	}
	if u.Scheme != "https" {
		return originOf(u) == originOfAddress(self)
	}
	if own, ok := webURL(strings.TrimSpace(self)); ok && host == hostOf(own) {
		return true
	}
	return hostAllowed(host, trustedMCPHosts) || extraHostAllowed(host, extra)
}

// SameOrigin reports whether a form or API call that changes something comes from a page of this hub. own are the
// addresses of the hub. Programs send neither header; browsers always send one of them on such a request.
func SameOrigin(secFetchSite, origin string, own ...string) bool {
	secFetchSite, origin = strings.ToLower(strings.TrimSpace(secFetchSite)), strings.TrimSpace(origin)
	if secFetchSite == "cross-site" || secFetchSite == "same-site" {
		return false
	}
	if origin == "" {
		return true
	}
	if strings.EqualFold(origin, "null") {
		// Privacy extensions and `Referrer-Policy: no-referrer` hide the origin of a genuine form.
		return secFetchSite == "same-origin"
	}
	from := originOfAddress(origin)
	for _, address := range own {
		if from != "" && from == originOfAddress(address) {
			return true
		}
	}
	return false
}

// SecureCookies reports whether browsers reach the hub over HTTPS, at its own or its public address.
func SecureCookies(self, public string) bool {
	return hasHTTPS(self) || hasHTTPS(public)
}

func hasHTTPS(address string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(address)), "https://")
}

// CookieName adds the prefix that makes a browser take the cookie only from this very host over HTTPS.
func CookieName(name string, secure bool) string {
	if secure {
		return "__Host-" + name
	}
	return name
}

// ReadCookie returns the first cookie of that name in a Cookie header.
func ReadCookie(header, name string) (value string, found bool) {
	for part := range strings.SplitSeq(header, ";") {
		if value, found = strings.CutPrefix(strings.TrimSpace(part), name+"="); found {
			if decoded, err := url.PathUnescape(value); err == nil {
				return decoded, true
			}
			return value, true
		}
	}
	return "", false
}

// HostCookie reads a cookie that the hub set under CookieName. Over HTTPS only the prefixed one counts: another host of
// the same domain can set the plain one.
func HostCookie(header, name string, secure bool) string {
	value, found := ReadCookie(header, CookieName(name, true))
	if !found && !secure {
		value, _ = ReadCookie(header, name)
	}
	return value
}
