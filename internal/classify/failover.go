package classify

// IsDeterministicClientError reports whether an origin HTTP status is a 4xx client error that every executor would
// see identically: the request itself is wrong (unknown resource, bad parameters, forbidden), not the path to the
// origin. 408 Request Timeout, 425 Too Early and 429 Too Many Requests are excluded because they depend on timing or
// on the egress IP, so another executor (or a later attempt) can legitimately get a different answer.
func IsDeterministicClientError(status int) bool {
	if status < 400 || status > 499 {
		return false
	}
	switch status {
	case 408, 425, 429:
		return false
	}
	return true
}

// RetryOnAnotherExecutor is the single failover policy for a failed fetch: it reports whether re-sending the same
// request through a different executor (another worker node or the Cloudflare container) can plausibly change the
// answer. `status` is the origin's HTTP status (0 when no response arrived) and `outcome` the fetch outcome string.
//
// It never fails over on a definitive answer: a success, a deterministic 4xx, a 404/410-style miss, a bot challenge,
// a payment wall, DNS NXDOMAIN, an SSRF block, or a robots / Content-Signal refusal. Re-asking another node for those
// wastes node capacity and the origin's politeness budget and, for a challenge, would be an evasion attempt.
// Transport failures (status 0), 5xx, 408, 425 and 429 stay eligible; callers still apply their own budget and
// Retry-After checks before acting on a true result.
func RetryOnAnotherExecutor(status int, outcome string) bool {
	switch Outcome(outcome) {
	case OutcomeOK, OutcomeNotFound, OutcomeGone, OutcomeChallenge, OutcomePaymentRequired,
		OutcomeDNSNotFound, OutcomeBlockedSSRF:
		return false
	}
	switch outcome {
	case "blocked", "robots_disallowed", "content_signal_disallowed":
		return false
	}
	if status >= 200 && status <= 399 {
		return false
	}
	if status == 402 || IsDeterministicClientError(status) {
		return false
	}
	return true
}
