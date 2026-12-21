package hubrules

import (
	"strings"
	"testing"
)

func TestRefusals(t *testing.T) {
	for _, c := range []struct {
		outcome string
		want    OAuthError
	}{
		{"method_not_allowed", OAuthError{405, "method_not_allowed", "method_not_allowed", ""}},
		{"payload_too_large", OAuthError{413, "payload_too_large", "invalid_request", "Request payload too large"}},
		{"registration_limit", OAuthError{429, "rate_limited", "too_many_requests", "Too many client registrations from this IP"}},
		{"slow_down", OAuthError{429, "rate_limited", "slow_down", "Refresh rate limit exceeded for grant"}},
		{"replay_detected", OAuthError{400, "replay_detected", "invalid_grant", "Refresh token is invalid, expired, or revoked"}},
		{"invalid_grant", OAuthError{400, "invalid_grant", "invalid_grant", "Refresh token is invalid, expired, or revoked"}},
	} {
		if got := *OAuthRefused(c.outcome); got != c.want {
			t.Errorf("%s: got %+v", c.outcome, got)
		}
	}
	if got := OverQuota("full"); got.Status != 429 || got.Code != "user_quota_exceeded" || got.Description != "full" {
		t.Errorf("quota: %+v", got)
	}

	// The wait is what is left of the window, not the window.
	for seconds, want := range map[int64]string{0: "in 1 minute.", 1: "in 1 minute.", 60: "in 1 minute.", 61: "in 2 minutes.", AttemptWindowMs / 1000: "in 10 minutes."} {
		for page, message := range map[string]string{
			"login":    LoginRefused("rate_limited", seconds).Message,
			"consent":  ConsentRefused("rate_limited", seconds).Message,
			"callback": CallbackRefused("rate_limited", seconds).Message,
		} {
			if !strings.HasSuffix(message, want) {
				t.Errorf("%s, %d seconds: %q", page, seconds, message)
			}
		}
	}
	for status, got := range map[int]int{
		403: LoginRefused("owner_token_disabled", 0).Status, 413: LoginRefused("payload_too_large", 0).Status,
		401: LoginRefused("unauthorized", 0).Status, 400: CallbackRefused("missing_state_cookie", 0).Status,
		503: CallbackRefused("owner_id_required", 0).Status, 429: ConsentRefused("rate_limited", 1).Status,
	} {
		if got != status {
			t.Errorf("got status %d, want %d", got, status)
		}
	}
	for _, reason := range []string{"missing_token", "token_rejected", "grant_revoked"} {
		if CallerRefused(reason) == "" {
			t.Errorf("no words for %s", reason)
		}
	}
}

func TestRegistrationReply(t *testing.T) {
	c := Client{ClientID: "mcp_1", ClientName: "App", RedirectURIs: []string{"http://127.0.0.1/cb"}}
	reply := c.RegistrationReply(1_700_000_000_999)
	if reply["client_id"] != "mcp_1" || reply["client_id_issued_at"] != int64(1_700_000_000) {
		t.Errorf("got %v", reply)
	}
	if _, given := reply["application_type"]; given {
		t.Error("an application type that the client did not name")
	}
	c.ApplicationType = "native"
	if c.RegistrationReply(0)["application_type"] != "native" {
		t.Error("the application type is missing")
	}
}
