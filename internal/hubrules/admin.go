package hubrules

import (
	"cmp"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// AdminPreviewChars is how much of a fetched body the dashboard gets to see.
const AdminPreviewChars = 32_768

// The kinds of request the crawl tester of the dashboard may send.
var testFetchKinds = []string{"feed", "page", "scrape", "render", "pdf", "json"}

// TestFetch is what the crawl tester of the dashboard asks for.
type TestFetch struct {
	URL           string `json:"url"`
	Kind          string `json:"kind"`
	Target        string `json:"target"`
	Site          string `json:"site,omitempty"`
	PauseMs       int    `json:"pauseMs"`
	PauseJitterMs int    `json:"pauseJitterMs"`
	RespectRobots bool   `json:"respectRobots"`
	IncludeBody   bool   `json:"includeBody"`
}

// ReadTestFetch reads the crawl tester's request. The second value is the error code to answer with, or "".
func ReadTestFetch(fields map[string]json.RawMessage, defaultTarget string, targets []string) (TestFetch, string) {
	text := func(name string) string {
		value, _ := jsonText(fields[name])
		return strings.TrimSpace(value)
	}
	flag := func(name string, missing bool) bool {
		var value *bool
		if json.Unmarshal(fields[name], &value) != nil || value == nil {
			return missing
		}
		return *value
	}
	pause := func(name string, missing, longest float64) int {
		var value *float64
		if json.Unmarshal(fields[name], &value) != nil || value == nil {
			value = &missing
		}
		return int(math.Floor(min(longest, max(0, *value))))
	}
	f := TestFetch{
		URL: text("url"), Kind: text("kind"), Target: strings.ToLower(text("target")), Site: strings.ToLower(text("site")),
		PauseMs: pause("pauseMs", 1500, 30_000), PauseJitterMs: pause("pauseJitterMs", 750, 15_000),
		RespectRobots: flag("respectRobots", flag("robots", true)), IncludeBody: flag("includeBody", false),
	}
	if f.Target == "" {
		f.Target = defaultTarget
	}
	if f.Target == "container" {
		f.Target = "auto"
	}
	if !slices.Contains(testFetchKinds, f.Kind) {
		f.Kind = "scrape"
	}
	switch {
	case f.URL == "":
		return f, "missing_url"
	case !slices.Contains(targets, f.Target):
		return f, "invalid_target"
	case f.Site != "" && !ValidSiteID(f.Site):
		return f, "invalid_site"
	}
	return f, ""
}

var apiKeyProvider = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`) })

// ReadAPIKeyChange reads a request to store a key for a provider, or to delete it. A deletion can name the provider in
// the address instead.
func ReadAPIKeyChange(fields map[string]json.RawMessage, queryProvider string, remove bool) (provider, key string, refusal *AdminRefusal) {
	provider, _ = OptionalText(fields, "provider")
	if remove && strings.TrimSpace(queryProvider) != "" {
		provider = queryProvider
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	if !apiKeyProvider().MatchString(provider) {
		return "", "", &AdminRefusal{400, "invalid_provider", "Invalid provider identifier."}
	}
	if remove {
		return provider, "", nil
	}
	if key, _ = jsonText(fields["apiKey"]); strings.TrimSpace(key) == "" {
		return provider, "", &AdminRefusal{400, "invalid_api_key", "API key must be non-empty."}
	}
	return provider, key, nil
}

// BuildTestFetchCall marshals the crawl-tester fetch call JSON body for executeFetch.
func BuildTestFetchCall(f TestFetch) string {
	payload := map[string]any{
		"maxSeconds": 60,
		"options": map[string]any{
			"includeBody":   f.IncludeBody,
			"respectRobots": f.RespectRobots,
			"pauseMs":       f.PauseMs,
			"pauseJitterMs": f.PauseJitterMs,
		},
		"requests": []map[string]any{
			{"id": "admin-1", "url": f.URL, "kind": f.Kind},
		},
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

// FetchPreview shapes the fetch tester's reply for the dashboard, truncating long result bodies.
func FetchPreview(status int, via string, body []byte) map[string]any {
	var reply any
	if json.Unmarshal(body, &reply) != nil {
		reply = string(body)
	}
	fields, _ := reply.(map[string]any)
	results, _ := fields["results"].([]any)
	for _, result := range results {
		row, _ := result.(map[string]any)
		text, _ := row["body"].(string)
		if chars := []rune(text); len(chars) > AdminPreviewChars {
			row["body"] = string(chars[:AdminPreviewChars]) + "\n... [truncated in Admin UI preview]"
		}
	}
	return map[string]any{"status": status, "via": via, "reply": reply}
}

// LenientFormValue extracts the first matching parameter from an application/x-www-form-urlencoded body,
// matching WHATWG URLSearchParams behavior (optional single leading '?', '+' as space, lenient per-byte %HH decoding).
func LenientFormValue(body, wantKey string) string {
	body = strings.TrimPrefix(body, "?")
	for pair := range strings.SplitSeq(body, "&") {
		if pair == "" {
			continue
		}
		rawKey, rawVal, _ := strings.Cut(pair, "=")
		if lenientPercentDecode(rawKey) != wantKey {
			continue
		}
		return lenientPercentDecode(rawVal)
	}
	return ""
}

func fromHexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

func lenientPercentDecode(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '+':
			out = append(out, ' ')
		case '%':
			if i+2 < len(s) {
				if hi, ok1 := fromHexDigit(s[i+1]); ok1 {
					if lo, ok2 := fromHexDigit(s[i+2]); ok2 {
						out = append(out, (hi<<4)|lo)
						i += 2
						continue
					}
				}
			}
			out = append(out, '%')
		default:
			out = append(out, s[i])
		}
	}
	return string(out)
}

// AdminLoginDecision is Go's decision for POST /admin/login with an owner token.
type AdminLoginDecision struct {
	OK            bool     `json:"ok"`
	Bucket        string   `json:"bucket,omitempty"`
	WindowMs      int64    `json:"windowMs,omitempty"`
	MaxFailures   int      `json:"maxFailures,omitempty"`
	RecordFailure bool     `json:"recordFailure,omitempty"`
	Refusal       *Refusal `json:"refusal,omitempty"`
}

// CheckAdminOwnerLogin validates an owner-token login submission.
func CheckAdminOwnerLogin(hasOwnerSecret, bodyOK bool, formBody, ownerSecret, clientIP string) AdminLoginDecision {
	if !hasOwnerSecret {
		return AdminLoginDecision{Refusal: LoginRefused("owner_token_disabled", 0)}
	}
	if !bodyOK {
		return AdminLoginDecision{Refusal: LoginRefused("payload_too_large", 0)}
	}
	bucket := "admin:" + clientIP
	supplied := strings.TrimSpace(LenientFormValue(formBody, "token"))
	if MatchesSecret(supplied, ownerSecret) {
		return AdminLoginDecision{OK: true, Bucket: bucket}
	}
	return AdminLoginDecision{
		Bucket:        bucket,
		WindowMs:      AttemptWindowMs,
		MaxFailures:   MaxFailedLogins,
		RecordFailure: true,
		Refusal:       LoginRefused("unauthorized", 0),
	}
}

// AdminLogoutPlan is Go's CSRF check and cookie-clearing plan for POST /admin/logout.
type AdminLogoutPlan struct {
	OK           bool          `json:"ok"`
	Refusal      *AdminRefusal `json:"refusal,omitempty"`
	TTLMs        int64         `json:"ttlMs,omitempty"`
	ClearCookies []string      `json:"clearCookies,omitempty"`
	Location     string        `json:"location,omitempty"`
}

// PlanAdminLogout validates the logout CSRF form field and returns which cookies to clear.
func PlanAdminLogout(signedIn, bodyOK bool, formBody, sessionCSRF, cookieName string) AdminLogoutPlan {
	formCSRF := ""
	if bodyOK {
		formCSRF = LenientFormValue(formBody, "csrf")
	}
	if !signedIn || sessionCSRF == "" || !SameText(formCSRF, sessionCSRF) {
		return AdminLogoutPlan{Refusal: &AdminRefusal{Status: 403, Error: "invalid_csrf"}}
	}
	clear := []string{cookieName}
	if cookieName != "ef_admin_session" {
		clear = append(clear, "ef_admin_session")
	}
	return AdminLogoutPlan{
		OK:           true,
		TTLMs:        SessionTTLMs,
		ClearCookies: clear,
		Location:     "/admin",
	}
}

// AffinityClearPlan holds the validated siteId and span attribute for POST /admin/api/affinity/clear.
type AffinityClearPlan struct {
	SiteID     string        `json:"siteId,omitempty"`
	SpanSiteID string        `json:"spanSiteId,omitempty"`
	Refusal    *AdminRefusal `json:"refusal,omitempty"`
}

// ReadAffinityClear validates the optional siteId field of an affinity-clear request.
func ReadAffinityClear(fields map[string]json.RawMessage) AffinityClearPlan {
	siteID, ok := OptionalText(fields, "siteId")
	if !ok {
		return AffinityClearPlan{Refusal: &AdminRefusal{Status: 400, Error: "invalid_site"}}
	}
	return AffinityClearPlan{SiteID: siteID, SpanSiteID: cmp.Or(siteID, "all")}
}

// TelemetryTogglePlan holds the validated boolean enabled flag for POST /admin/api/telemetry.
type TelemetryTogglePlan struct {
	Enabled bool          `json:"enabled"`
	Refusal *AdminRefusal `json:"refusal,omitempty"`
}

// ReadTelemetryToggle validates availability and the boolean enabled flag for telemetry opt-in/out.
func ReadTelemetryToggle(available bool, fields map[string]json.RawMessage) TelemetryTogglePlan {
	if !available {
		return TelemetryTogglePlan{Refusal: &AdminRefusal{Status: 501, Error: "telemetry_settings_unavailable"}}
	}
	var enabled *bool
	if raw, ok := fields["enabled"]; !ok || json.Unmarshal(raw, &enabled) != nil || enabled == nil {
		return TelemetryTogglePlan{Refusal: &AdminRefusal{Status: 400, Error: "invalid_enabled_flag"}}
	}
	return TelemetryTogglePlan{Enabled: *enabled}
}

// TrackerRefreshPlan holds HTTP status, audit outcome, and failure reason for POST /admin/api/tracker-list/refresh.
type TrackerRefreshPlan struct {
	Status     int           `json:"status,omitempty"`
	Outcome    string        `json:"outcome,omitempty"`
	FailReason string        `json:"failReason,omitempty"`
	Refusal    *AdminRefusal `json:"refusal,omitempty"`
}

// TrackerRefreshOutcome maps a tracker-list refresh result into its HTTP status and audit span labels.
func TrackerRefreshOutcome(available, ok, updated bool, reason string) TrackerRefreshPlan {
	if !available {
		return TrackerRefreshPlan{Refusal: &AdminRefusal{Status: 501, Error: "tracker_refresh_unavailable"}}
	}
	if !ok {
		return TrackerRefreshPlan{Status: 502, Outcome: "failed", FailReason: cmp.Or(reason, "refresh_failed")}
	}
	outcome := "unchanged"
	if updated {
		outcome = "updated"
	}
	return TrackerRefreshPlan{Status: 200, Outcome: outcome}
}

// GrantRevokePlan holds the validated grantId and caller-scoped userId for POST /admin/api/grants/revoke.
type GrantRevokePlan struct {
	GrantID     string        `json:"grantId,omitempty"`
	ScopeUserID string        `json:"scopeUserId,omitempty"`
	Refusal     *AdminRefusal `json:"refusal,omitempty"`
}

// ReadGrantRevoke validates grantId and scopes non-owner revocations to the caller's own userId.
func ReadGrantRevoke(fields map[string]json.RawMessage, callerID, role string) GrantRevokePlan {
	grantID, _ := OptionalText(fields, "grantId")
	if grantID == "" {
		return GrantRevokePlan{Refusal: &AdminRefusal{Status: 400, Error: "missing_grant_id"}}
	}
	scopeUserID := ""
	if role != "owner" {
		scopeUserID = callerID
	}
	return GrantRevokePlan{GrantID: grantID, ScopeUserID: scopeUserID}
}
