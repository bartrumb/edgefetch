package websearch

import (
	"strings"
)

const (
	// BreakerThreshold consecutive failures open a provider's circuit.
	BreakerThreshold = 5
	// BreakerOpenMs is how long an open circuit skips the provider before one half-open probe.
	BreakerOpenMs = 60_000
	// SlowCallMs marks a successful call this slow as a soft failure for the breaker.
	SlowCallMs = 8_000
	// MaxPacingWaitMs bounds how long a search waits in a provider's pacing queue before giving up on it.
	MaxPacingWaitMs = 30_000
)

// BreakerState is one provider's circuit. Hubs keep it in memory (the Worker per isolate) and pass it to the plan.
type BreakerState struct {
	Failures  int   `json:"failures"`
	OpenUntil int64 `json:"openUntil,omitempty"`
	// Probing is set while the single half-open probe is in flight.
	Probing bool `json:"probing,omitempty"`
}

// BreakerAllow says whether a call may go out now and returns the state to store before it does. An open circuit
// refuses until OpenUntil; then exactly one probe goes out (others are refused until it reports back).
func BreakerAllow(s BreakerState, nowMs int64) (bool, BreakerState) {
	if s.OpenUntil == 0 {
		return true, s
	}
	if nowMs < s.OpenUntil || s.Probing {
		return false, s
	}
	s.Probing = true
	return true, s
}

// BreakerRecord updates a circuit with a call's outcome: success closes it; a failure (hard, empty or slow) counts
// toward the threshold and reopens it after a failed probe.
func BreakerRecord(s BreakerState, failed bool, nowMs int64) BreakerState {
	if !failed {
		return BreakerState{}
	}
	s.Failures++
	if s.Probing || s.Failures >= BreakerThreshold {
		return BreakerState{Failures: s.Failures, OpenUntil: nowMs + BreakerOpenMs}
	}
	s.Probing = false
	return s
}

// CallRecord is the outcome of one provider call (or a decision not to call it).
type CallRecord struct {
	Provider string `json:"provider"`
	// Code is "" on success, else a stable code (see ErrorCode); skipped providers carry their reason.
	Code    string  `json:"code,omitempty"`
	Ms      int64   `json:"ms"`
	Hits    int     `json:"hits"`
	CostUSD float64 `json:"costUsd"`
	// Breaker is the circuit state after the call: closed, open or half_open.
	Breaker string `json:"breaker,omitempty"`
	Skipped bool   `json:"skipped,omitempty"`
	// Cached is set when the list came from the search cache (no call, no cost).
	Cached bool `json:"cached,omitempty"`
}

// SoftFailure reports a successful call that should still count against the provider: no hits, or very slow.
func SoftFailure(r CallRecord) bool {
	return r.Code == "" && !r.Skipped && !r.Cached && (r.Hits == 0 || r.Ms >= SlowCallMs)
}

// ErrorCode maps a provider failure to a stable code. Raw error text (which can carry hostnames, upstream messages
// or account details) is never returned to callers.
func ErrorCode(raw string) string {
	m := strings.ToLower(raw)
	switch {
	case m == "":
		return ""
	case strings.Contains(m, "_http_429") || strings.Contains(m, "rate_limit"):
		return "rate_limited"
	case strings.Contains(m, "_cooldown_"):
		return "cooling_down"
	case strings.Contains(m, "pacing_wait"):
		return "pacing_timeout"
	case strings.Contains(m, "breaker_open"):
		return "breaker_open"
	case strings.Contains(m, "budget"):
		return "budget_exceeded"
	case strings.Contains(m, "timeout") || strings.Contains(m, "aborted") || strings.Contains(m, "deadline"):
		return "timeout"
	case strings.Contains(m, "_http_401") || strings.Contains(m, "_http_403"):
		return "auth_rejected"
	case strings.Contains(m, "_http_4"):
		return "bad_request"
	case strings.Contains(m, "_http_5"):
		return "upstream_error"
	case strings.Contains(m, "parse_error"):
		return "bad_reply"
	case strings.Contains(m, "missing ") || strings.Contains(m, "invalid ") || strings.Contains(m, "secret_not_allowed"):
		return "misconfigured"
	}
	return "unavailable"
}

// BreakerLabel names a circuit state for telemetry.
func BreakerLabel(s BreakerState, nowMs int64) string {
	switch {
	case s.OpenUntil == 0:
		return "closed"
	case nowMs >= s.OpenUntil:
		return "half_open"
	}
	return "open"
}

// CostOf is a provider's list price per call (0 when unknown).
func CostOf(id string) float64 {
	if s, ok := Lookup(id); ok {
		return s.Cost.USDPerRequest
	}
	return 0
}
