package hubrules

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const maxRedirectLength = 512

var geminiRelayPath = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^/(r|a)/user_bound_custom-mcp-[A-Za-z0-9_-]+$`)
})

func isGoogleOAuthRelayHost(host string) bool {
	switch host {
	case "oauth-redirect.googleusercontent.com",
		"oauth-redirect-sandbox.googleusercontent.com",
		"oauth-redirect-test.googleusercontent.com":
		return true
	}
	return false
}

func isGoogleOAuthRelaySubdomain(host string) bool {
	return strings.HasSuffix(host, ".oauth-redirect.googleusercontent.com") ||
		strings.HasSuffix(host, ".oauth-redirect-sandbox.googleusercontent.com") ||
		strings.HasSuffix(host, ".oauth-redirect-test.googleusercontent.com")
}

// ValidRedirectURI reports whether a client may ask for codes to be sent there: to a program on the same computer over
// http, or over https to a host that the operator allowed. The hub itself is never one, because a page of it must not
// receive codes. Google's oauth-redirect*.googleusercontent.com relay hosts are further restricted to Gemini's
// /(r|a)/user_bound_custom-mcp-<id> paths so no arbitrary Cloud project can claim the host.
func ValidRedirectURI(raw, self string, allowed []string) bool {
	u, ok := webURL(raw)
	if !ok || len(raw) > maxRedirectLength || strings.Contains(raw, "#") {
		return false
	}
	if u.Scheme == "http" {
		return IsLoopbackHost(u.Hostname())
	}
	host := hostOf(u)
	if originOf(u) == originOfAddress(self) || !redirectEntryAllowed(u, allowed) {
		return false
	}
	if isGoogleOAuthRelaySubdomain(host) {
		return false
	}
	if isGoogleOAuthRelayHost(host) {
		if strings.Contains(u.Host, ":") && u.Port() != "443" {
			return false
		}
		if strings.Contains(raw, "?") || u.RawQuery != "" || u.ForceQuery || hasDotSegment(u.Path) {
			return false
		}
		return u.Path == u.EscapedPath() && geminiRelayPath().MatchString(u.EscapedPath())
	}
	return true
}

// IsLoopbackRedirect reports whether the address is a program on the computer of the person.
func IsLoopbackRedirect(raw string) bool {
	u, ok := webURL(raw)
	return ok && u.Scheme == "http" && IsLoopbackHost(u.Hostname())
}

// MatchesRedirect reports whether the client registered the address. Programs listen on a free port, so a registered
// loopback address without a port matches any port (RFC 8252, section 7.3).
func MatchesRedirect(requested string, registered []string) bool {
	if slices.Contains(registered, requested) {
		return true
	}
	if !IsLoopbackRedirect(requested) {
		return false
	}
	want, _ := webURL(requested)
	for _, raw := range registered {
		if !IsLoopbackRedirect(raw) {
			continue
		}
		have, _ := webURL(raw)
		if have.Port() == "" && strings.EqualFold(have.Hostname(), want.Hostname()) &&
			rootPath(have) == rootPath(want) && have.RawQuery == want.RawQuery {
			return true
		}
	}
	return false
}

func rootPath(u *url.URL) string {
	if u.EscapedPath() == "" {
		return "/"
	}
	return u.EscapedPath()
}

// Param is a name and value in an address.
type Param struct{ Name, Value string }

// RedirectWith adds parameters to a redirect address, in place of any with the same name. Empty values are left out.
func RedirectWith(redirectURI string, params ...Param) string {
	base, query, _ := strings.Cut(redirectURI, "?")
	replaced := func(pair string) bool {
		name, _, _ := strings.Cut(pair, "=")
		name, err := url.QueryUnescape(name)
		return err != nil || pair == "" || slices.ContainsFunc(params, func(p Param) bool { return p.Name == name })
	}
	pairs := slices.DeleteFunc(strings.Split(query, "&"), replaced)
	for _, p := range params {
		if p.Value != "" {
			pairs = append(pairs, p.Name+"="+url.QueryEscape(p.Value))
		}
	}
	if u, err := url.Parse(base); err == nil && u.Path == "" {
		base += "/"
	}
	return base + "?" + strings.Join(pairs, "&")
}
