package classify

import "testing"

func TestIsDeterministicClientError(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   bool
	}{
		{0, false},
		{200, false},
		{304, false},
		{400, true},
		{401, true},
		{403, true},
		{404, true},
		{408, false}, // Request Timeout: the next executor may get through
		{410, true},
		{422, true},
		{425, false}, // Too Early: replay-safe later
		{429, false}, // rate limit is per egress IP
		{451, true},
		{499, true},
		{500, false},
		{503, false},
	} {
		if got := IsDeterministicClientError(tc.status); got != tc.want {
			t.Errorf("IsDeterministicClientError(%d) = %v, want %v", tc.status, got, tc.want)
		}
	}
}

func TestRetryOnAnotherExecutor(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		outcome string
		want    bool
	}{
		{"transport error", 0, "error", true},
		{"no status, no outcome", 0, "", true},
		{"origin 5xx", 500, "error", true},
		{"origin 502", 502, "error", true},
		{"origin 503 stop", 503, "stop", true},
		{"rate limited", 429, "rate_limited", true},
		{"request timeout", 408, "error", true},
		{"too early", 425, "error", true},
		{"workday unknown-site 422", 422, "error", false},
		{"bad request", 400, "error", false},
		{"forbidden", 403, "stop", false},
		{"not found", 404, "not_found", false},
		{"gone", 410, "gone", false},
		{"payment required", 402, "payment_required", false},
		{"ok", 200, "ok", false},
		{"304", 304, "ok", false},
		{"challenge on 200", 200, "challenge", false},
		{"challenge on 503", 503, "challenge", false},
		{"dns", 0, "dns_not_found", false},
		{"ssrf", 0, "blocked_ssrf", false},
		{"blocked", 0, "blocked", false},
		{"robots", 0, "robots_disallowed", false},
		{"content signal", 0, "content_signal_disallowed", false},
		{"not_found on 500 (definitive ATS miss)", 500, "not_found", false},
	} {
		if got := RetryOnAnotherExecutor(tc.status, tc.outcome); got != tc.want {
			t.Errorf("%s: RetryOnAnotherExecutor(%d, %q) = %v, want %v", tc.name, tc.status, tc.outcome, got, tc.want)
		}
	}
}
