package extract

import (
	"math"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/weburl"
)

// KeyedRequestRules say how a hub asks an API with a key: as whom, how often, and how long it waits.
type KeyedRequestRules struct {
	Host      string `json:"host"`
	UserAgent string `json:"userAgent"`
	// PauseMs is the least time between two requests to the host. OneAtATime is set when they may not overlap.
	PauseMs    int  `json:"pauseMs"`
	OneAtATime bool `json:"oneAtATime"`
	TimeoutMs  int  `json:"timeoutMs"`
	MaxBytes   int  `json:"maxBytes"`
}

// RulesForKeyedRequest returns the rules for a request to rawURL. keyOwner is the address of whoever the key belongs to:
// USAJOBS wants it as the user agent. timeoutMs and maxBytes are what the caller would like, or 0.
func RulesForKeyedRequest(rawURL, keyOwner string, timeoutMs, maxBytes float64) KeyedRequestRules {
	policy := ResolveAdapterPolicyForURL(rawURL)
	within := func(v, fallback, lowest, highest float64) int {
		if v == 0 {
			v = fallback
		}
		return int(min(max(math.Floor(v), lowest), highest))
	}
	rules := KeyedRequestRules{
		UserAgent: ResolveEffectiveUserAgent(policy.UserAgentProfile, "", ""),
		PauseMs:   max(0, policy.MinIntervalMs),
		TimeoutMs: within(timeoutMs, 15_000, 500, 30_000),
		MaxBytes:  within(maxBytes, 2<<20, 1<<10, 8<<20),
	}
	if u, ok := weburl.Parse(rawURL, ""); ok {
		rules.Host = strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	}
	if (policy.AdapterID == "usajobs" || policy.UserAgentProfile == "usajobs") && IsValidUserAgentHeaderValue(keyOwner) {
		rules.UserAgent = strings.TrimSpace(keyOwner)
	}
	rules.OneAtATime = policy.MaxConcurrent == 1 || rules.PauseMs > 0
	return rules
}

// RefuseKeyedRedirect says why the redirect of a request with a key is not followed: that could take the key, in a header
// or in the address, to another server.
func RefuseKeyedRedirect(from, location string) (code, message string) {
	const crossOrigin = "cross_origin_redirect_blocked"
	base, ok := weburl.Parse(from, "")
	if !ok {
		return crossOrigin, "Blocked cross-origin 3xx redirect on authenticated official API request."
	}
	to, ok := base, true
	if location = strings.TrimSpace(location); location != "" {
		to, ok = weburl.Parse(location, from)
	}
	if !ok || to.Scheme != base.Scheme || to.Host != base.Host {
		return crossOrigin, "Blocked cross-origin 3xx redirect on authenticated official API request."
	}
	return "redirect_blocked", "Blocked 3xx redirect on authenticated official API request (origin-pinned)."
}

// HasPageBesidesAPI reports whether the page a caller asked for can be read when its site's API gives no answer. The
// API's own address has nothing else, and Walmart refuses readers of its pages.
func HasPageBesidesAPI(adapterID, apiURL, pageURL string) bool {
	return adapterID != "walmart" && !IsSameAPIEndpointOriginAndPath(apiURL, pageURL)
}

// KeyedRefusalStatus is the status a hub answers with when an API refused its request. A fault of the API is a bad gateway.
func KeyedRefusalStatus(status int) int {
	if status >= 400 && status < 500 {
		return status
	}
	return 502
}
