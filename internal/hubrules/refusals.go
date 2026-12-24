package hubrules

import (
	"fmt"
	"strings"
)

// OAuthRefused is the error reply of the OAuth endpoints for an outcome that needs no look at the request.
func OAuthRefused(outcome string) *OAuthError {
	refuse := func(status int, code, description string) *OAuthError {
		return &OAuthError{status, outcome, code, description}
	}
	switch outcome {
	case "method_not_allowed":
		return refuse(405, "method_not_allowed", "")
	case "payload_too_large":
		return refuse(413, "invalid_request", "Request payload too large")
	case "unsupported_grant_type":
		return refuse(400, "unsupported_grant_type", "")
	case "registration_too_large":
		return &OAuthError{413, "payload_too_large", "invalid_client_metadata", ""}
	case "registration_limit":
		return &OAuthError{429, "rate_limited", "too_many_requests", "Too many client registrations from this IP"}
	case "missing_refresh_token":
		return &OAuthError{400, "invalid_request", "invalid_request", "refresh_token and client_id are required"}
	case "slow_down":
		return &OAuthError{429, "rate_limited", "slow_down", "Refresh rate limit exceeded for grant"}
	}
	// A used refresh token looks the same to the client as an unknown one; only the trace tells them apart.
	return refuse(400, "invalid_grant", "Refresh token is invalid, expired, or revoked")
}

// DefaultOverQuotaMessage is the default 429 description when OAuth token storage is full.
const DefaultOverQuotaMessage = "OAuth token quota exceeded; revoke unused grants before minting new tokens"

// OverQuota is the error reply when the storage for one user, or for all, is full.
func OverQuota(description string) *OAuthError {
	if strings.TrimSpace(description) == "" {
		description = DefaultOverQuotaMessage
	}
	return &OAuthError{429, "quota_exceeded", "user_quota_exceeded", description}
}

// tryAgain tells a person when a limit ends. Attempts are counted from the first one, so less than the whole window can
// be left.
func tryAgain(retryAfterSec int64) string {
	minutes := max(1, (retryAfterSec+59)/60)
	if minutes == 1 {
		return "Try again in 1 minute."
	}
	return fmt.Sprintf("Try again in %d minutes.", minutes)
}

// LoginRefused is why the page for the owner token did not let someone in.
func LoginRefused(outcome string, retryAfterSec int64) *Refusal {
	switch outcome {
	case "owner_token_disabled":
		return &Refusal{Status: 403, Outcome: outcome, Message: "Caller token login is disabled; sign in with GitHub."}
	case "payload_too_large":
		return &Refusal{Status: 413, Outcome: outcome, Message: "Login payload too large."}
	case "rate_limited":
		return &Refusal{Status: 429, Outcome: outcome, Message: "Too many failed attempts. " + tryAgain(retryAfterSec)}
	}
	return &Refusal{Status: 401, Outcome: "unauthorized", Message: "Invalid caller token."}
}

// ConsentRefused is why the answer to the consent page did not count.
func ConsentRefused(outcome string, retryAfterSec int64) *Refusal {
	switch outcome {
	case "invalid_origin":
		return &Refusal{Status: 403, Outcome: outcome, Message: "Cross-origin authorization submission rejected."}
	case "rate_limited":
		return &Refusal{Status: 429, Outcome: outcome, Message: "Too many failed authorization attempts. " + tryAgain(retryAfterSec)}
	case "github_only":
		return &Refusal{Status: 401, Outcome: "unauthorized", Message: "Sign in with GitHub first to authorize MCP access."}
	}
	return &Refusal{Status: 401, Outcome: "unauthorized", Message: "Invalid token. Paste your MCP_TOKEN or CALLER_TOKEN."}
}

// CallbackRefused is why a sign-in ended before GitHub said who the person is.
func CallbackRefused(outcome string, retryAfterSec int64) *SignInRefusal {
	counts := outcome != "owner_id_required" && outcome != "rate_limited"
	refuse := func(status int, title, message string) *SignInRefusal {
		return &SignInRefusal{Status: status, Outcome: outcome, Title: title, Message: message, CountsAsFailure: counts}
	}
	switch outcome {
	case "owner_id_required":
		return refuse(503, "Owner ID Configuration Required", OwnerIDMessage+" (owner_id_required).")
	case "rate_limited":
		return refuse(429, "Too Many Sign-In Attempts", "Too many failed GitHub callback attempts from this IP. "+tryAgain(retryAfterSec))
	case "missing_state_cookie":
		return refuse(400, "Sign-In Session Expired", "Missing or expired OAuth state cookie. Please start sign-in again.")
	case "invalid_state_cookie":
		return refuse(400, "Invalid Sign-In State", "OAuth state verification failed or expired. Please try again.")
	case "oauth_denied":
		return refuse(400, "GitHub Sign-In Cancelled", "GitHub authorization was cancelled or denied.")
	case "replayed_state_cookie":
		return refuse(400, "Sign-In State Already Used", "This OAuth sign-in state has already been consumed. Please start sign-in again.")
	case "token_exchange_failed":
		return refuse(401, "GitHub Token Exchange Failed", "Could not exchange GitHub authorization code for an access token.")
	}
	return &SignInRefusal{Status: 400, Outcome: "state_mismatch", Title: "Invalid OAuth Callback", Message: "State parameter mismatch or malformed callback parameters.", CountsAsFailure: counts}
}

// callerRefused are the reasons for a 401 on /v1. They let a caller tell "our token is wrong" from a failure of a site.
var callerRefused = map[string]string{
	"missing_token":  "No caller token was sent. Use Authorization: Bearer <token>.",
	"token_rejected": "The token was not accepted: it is not this hub's CALLER_TOKEN, CALLER_TOKEN_PREVIOUS, MCP_TOKEN, a live named caller key, or a live OAuth access token for this resource.",
	"grant_revoked":  "The OAuth grant behind this token was revoked (user disabled or no longer allowed). Sign in again.",
}

// CallerRefused words the reason why a caller got 401.
func CallerRefused(reason string) string { return callerRefused[reason] }

// RegistrationReply is the answer to a new client (RFC 7591).
func (c Client) RegistrationReply(nowMs int64) map[string]any {
	authMethod := c.EffectiveAuthMethod()
	reply := map[string]any{
		"client_id":                  c.ClientID,
		"client_id_issued_at":        nowMs / 1000,
		"client_name":                c.ClientName,
		"redirect_uris":              c.RedirectURIs,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": authMethod,
	}
	if authMethod != "none" && c.ClientSecret != "" {
		reply["client_secret"] = c.ClientSecret
		reply["client_secret_expires_at"] = int64(0)
	}
	if c.ApplicationType != "" {
		reply["application_type"] = c.ApplicationType
	}
	return reply
}

// TokenReply is the answer with a new pair of tokens.
func TokenReply(access, refresh string, scopes []string, resource string) map[string]any {
	return map[string]any{
		"access_token": access, "token_type": "Bearer", "expires_in": AccessTokenTTLMs / 1000,
		"refresh_token": refresh, "scope": strings.Join(scopes, " "), "resource": resource,
	}
}
