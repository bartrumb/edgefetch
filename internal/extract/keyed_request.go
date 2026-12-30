package extract

import (
	"fmt"
	"maps"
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

// DefaultKeyedPauseMs is the minimum per-host pause enforced on keyed official API calls.
const DefaultKeyedPauseMs = 1000

// RulesForKeyedRequest returns the rules for a request to rawURL. keyOwner is the address of whoever the key belongs to:
// USAJOBS wants it as the user agent. fallbackUA is an optional operator-configured User-Agent. timeoutMs and maxBytes
// are what the caller would like, or 0.
func RulesForKeyedRequest(rawURL, keyOwner, fallbackUA string, timeoutMs, maxBytes float64) KeyedRequestRules {
	policy := ResolveAdapterPolicyForURL(rawURL)
	within := func(v, fallback, lowest, highest float64) int {
		if v == 0 {
			v = fallback
		}
		return int(min(max(math.Floor(v), lowest), highest))
	}
	host := ""
	if u, ok := weburl.Parse(rawURL, ""); ok {
		host = strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	}
	rules := KeyedRequestRules{
		Host:       host,
		UserAgent:  ResolveEffectiveUserAgent(policy.UserAgentProfile, host, fallbackUA),
		PauseMs:    max(DefaultKeyedPauseMs, policy.MinIntervalMs),
		OneAtATime: true,
		TimeoutMs:  within(timeoutMs, 15_000, 500, 30_000),
		MaxBytes:   within(maxBytes, 2<<20, 1<<10, 8<<20),
	}
	if (policy.AdapterID == "usajobs" || policy.UserAgentProfile == "usajobs") && IsValidUserAgentHeaderValue(keyOwner) {
		rules.UserAgent = strings.TrimSpace(keyOwner)
	}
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

// OfficialAPIDecisionInput describes a failed official-API key lookup or upstream fetch.
type OfficialAPIDecisionInput struct {
	Phase     string         `json:"phase"` // "key" or "fetch"
	AdapterID string         `json:"adapterId"`
	APIURL    string         `json:"apiUrl"`
	PageURL   string         `json:"pageUrl"`
	IsPrivate bool           `json:"isPrivate"`
	Status    int            `json:"status"`
	Outcome   string         `json:"outcome"`
	Error     string         `json:"error"`
	BlockedBy string         `json:"blockedBy,omitempty"`
	Provider  string         `json:"provider"`
	Message   string         `json:"message"`
	Extra     map[string]any `json:"extra"`
}

// OfficialAPIDecision decides whether an official-API failure refuses the page or falls back to scraping the page.
type OfficialAPIDecision struct {
	HasPage bool           `json:"hasPage"`
	Refuse  bool           `json:"refuse"`
	Status  int            `json:"status,omitempty"`
	Body    map[string]any `json:"body,omitempty"`
}

// DecideOfficialAPIOutcome unifies HasPageBesidesAPI, KeyedRefusalStatus, and refusal envelope formatting.
func DecideOfficialAPIOutcome(in OfficialAPIDecisionInput) OfficialAPIDecision {
	hasPage := HasPageBesidesAPI(in.AdapterID, in.APIURL, in.PageURL)
	switch in.Phase {
	case "key":
		if in.Outcome == "vault_error" {
			return OfficialAPIDecision{
				HasPage: hasPage,
				Refuse:  true,
				Status:  in.Status,
				Body: map[string]any{
					"ok":       false,
					"success":  false,
					"outcome":  in.Outcome,
					"error":    in.Error,
					"adapter":  in.AdapterID,
					"provider": in.Provider,
					"message":  in.Message,
				},
			}
		}
		if hasPage {
			return OfficialAPIDecision{HasPage: true, Refuse: false}
		}
		body := maps.Clone(in.Extra)
		if body == nil {
			body = map[string]any{}
		}
		body["ok"] = false
		body["success"] = false
		if in.IsPrivate {
			body["visibility"] = "private"
		}
		return OfficialAPIDecision{HasPage: false, Refuse: true, Status: in.Status, Body: body}
	case "fetch":
		status := KeyedRefusalStatus(in.Status)
		robotsPageBlocked := in.BlockedBy == "robots_page" || in.Error == "robots_page_disallowed"
		if hasPage && !robotsPageBlocked {
			return OfficialAPIDecision{HasPage: true, Refuse: false, Status: status}
		}
		body := map[string]any{
			"ok":      false,
			"success": false,
			"error":   in.Error,
			"adapter": in.AdapterID,
			"message": in.Message,
		}
		if robotsPageBlocked {
			body["blockedBy"] = "robots_page"
		}
		return OfficialAPIDecision{
			HasPage: hasPage,
			Refuse:  true,
			Status:  status,
			Body:    body,
		}
	default:
		return OfficialAPIDecision{HasPage: hasPage}
	}
}

// KeyedFetchError is a formatted error reply for origin-pinned official API fetches.
type KeyedFetchError struct {
	OK      bool   `json:"ok"`
	Status  int    `json:"status"`
	Error   string `json:"error"`
	Message string `json:"message"`
}

// FormatKeyedFetchError formats origin-mismatch and upstream-HTTP error responses, scrubbing secrets from the message.
func FormatKeyedFetchError(kind string, status int, finalURL string, secrets []string, redactText func(string) string) KeyedFetchError {
	if kind == "origin_pin_mismatch" {
		return KeyedFetchError{OK: false, Status: 403, Error: "origin_pin_mismatch", Message: "API key fetch origin mismatch"}
	}
	msg := ScrubSecretsFromText(fmt.Sprintf("Official API returned HTTP %d for %s", status, finalURL), secrets, redactText)
	return KeyedFetchError{OK: false, Status: status, Error: fmt.Sprintf("upstream_http_%d", status), Message: msg}
}
