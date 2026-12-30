package websearch

import (
	"fmt"
	"maps"
	"strings"
	"sync"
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

// Health is how the search providers do, as one hub process (or one instance of the Worker) sees it: their circuits, and
// when the next request to each may go out. All searches of the process share one. The zero value is ready to use.
type Health struct {
	mu        sync.Mutex
	circuits  map[string]BreakerState
	nextAt    map[string]int64 // ms epoch
	coolUntil map[string]int64 // after a 429
}

func (h *Health) plan(in PlanInput) Plan {
	h.mu.Lock()
	in.Breakers = maps.Clone(h.circuits)
	h.mu.Unlock()
	return MakePlan(in)
}

// mayAsk reports whether the provider's circuit lets a call out now. The caller must then make it.
func (h *Health) mayAsk(provider string, nowMs int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	isAllowed, next := BreakerAllow(h.circuits[provider], nowMs)
	h.setCircuit(provider, next)
	return isAllowed
}

func (h *Health) setCircuit(provider string, state BreakerState) {
	if h.circuits == nil {
		h.circuits = map[string]BreakerState{}
	}
	h.circuits[provider] = state
}

// releaseProbe clears a half-open probe flag when a request aborted locally before being sent.
func (h *Health) releaseProbe(provider string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s, ok := h.circuits[provider]; ok && s.Probing {
		s.Probing = false
		s.OpenUntil = 1
		h.circuits[provider] = s
	}
}

// report counts a call for or against its provider, and returns the state of the circuit for the record.
func (h *Health) report(call CallRecord, nowMs int64) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	next := BreakerRecord(h.circuits[call.Provider], call.Code != "" || SoftFailure(call), nowMs)
	h.setCircuit(call.Provider, next)
	return BreakerLabel(next, nowMs)
}

// reserve books the next free moment for a request, at least gapMs after the one before. It returns why not when the
// provider asked for a pause, or when the wait would be too long.
func (h *Health) reserve(provider string, gapMs int, nowMs, untilMs int64) (at int64, failure string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if failure := h.coolingLocked(provider, nowMs); failure != "" {
		return 0, failure
	}
	at = max(nowMs, h.nextAt[provider])
	if at-nowMs > MaxPacingWaitMs {
		return 0, provider + "_pacing_wait"
	}
	if untilMs > 0 && at >= untilMs {
		return 0, "timeout"
	}
	if h.nextAt == nil {
		h.nextAt = map[string]int64{}
	}
	h.nextAt[provider] = at + int64(gapMs)
	return at, ""
}

func (h *Health) coolingLocked(provider string, nowMs int64) string {
	if wait := h.coolUntil[provider] - nowMs; wait > 0 {
		return fmt.Sprintf("%s_cooldown_%ds", provider, (wait+999)/1000)
	}
	return ""
}

// cooling returns an error text while a provider that answered 429 must be left alone.
func (h *Health) cooling(provider string, nowMs int64) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.coolingLocked(provider, nowMs)
}

func (h *Health) coolDown(provider string, untilMs int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.coolUntil == nil {
		h.coolUntil = map[string]int64{}
	}
	if untilMs > h.coolUntil[provider] {
		h.coolUntil[provider] = untilMs
	}
}

// BreakerState is one provider's circuit.
type BreakerState struct {
	Failures  int   `json:"failures"`
	OpenUntil int64 `json:"openUntil,omitempty"`
	// Probing is set while the single half-open probe is in flight.
	Probing bool `json:"probing,omitempty"`
}

// BreakerAllow says whether a call may go out now and returns the state to store before it does. An open circuit
// refuses until OpenUntil; then one probe goes out. The next one goes out when it has reported back, or BreakerOpenMs
// later if it never does.
func BreakerAllow(s BreakerState, nowMs int64) (bool, BreakerState) {
	if s.OpenUntil == 0 {
		return true, s
	}
	if nowMs < s.OpenUntil {
		return false, s
	}
	return true, BreakerState{Failures: s.Failures, OpenUntil: nowMs + BreakerOpenMs, Probing: true}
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
