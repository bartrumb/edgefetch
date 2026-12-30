package nodecall

import (
	"fmt"
	"strconv"

	"github.com/bartrumb/edgefetch/v2/internal/fleet"
)

// Reasons why a call got no answer from a node.
const (
	// NoNodes means that no connected node can take the call.
	NoNodes = "no_nodes"
	// Busy means that the nodes that can take it have no room.
	Busy = "busy"
	// Cooling means that a site asked every node to slow down.
	Cooling = "cooling"
	// Blocked means that a site wants to be left alone for longer than the call has.
	Blocked = "blocked"
	// Failed means that the nodes that tried it failed.
	Failed = "failed"
	// TimedOut means that the caller canceled or the local politeness wait exceeded the call's budget.
	TimedOut = "timed_out"
)

// Unanswered is a call that no node answered.
type Unanswered struct {
	Reason string `json:"reason"`
	// Site is the node the caller asked for, or "".
	Site         string `json:"site"`
	NeedsBrowser bool   `json:"needsBrowser"`
	// WaitMs is how long the site still wants to be left alone, if that is why.
	WaitMs     int64   `json:"waitMs"`
	MaxSeconds float64 `json:"maxSeconds"`
	// Problem is what the last node said.
	Problem string `json:"problem"`
}

// Refusal is the answer to the caller.
func (u Unanswered) Refusal() *Refusal {
	wait := 0
	if u.WaitMs > 0 {
		wait = int((u.WaitMs + 999) / 1000)
	}
	switch u.Reason {
	case Busy:
		return &Refusal{Status: 503, Code: "no_agents", Message: "No connected node has room for this request right now."}
	case Cooling:
		return &Refusal{Status: 429, Code: "all_agents_rate_limited", RetryAfterSec: wait,
			Message: "all connected remote sites are currently in 429 cooldown for this host"}
	case Blocked:
		return &Refusal{Status: 429, Code: "rate_limited", RetryAfterSec: wait,
			Message: fmt.Sprintf("origin Retry-After requires waiting %ds (exceeds %ss request budget)", wait, strconv.FormatFloat(u.MaxSeconds, 'f', -1, 64))}
	case Failed:
		problem := u.Problem
		if problem == "" {
			problem = "dispatch failed"
		}
		return &Refusal{Status: 502, Code: "agent_failed", Message: problem}
	case TimedOut:
		problem := u.Problem
		if problem == "" {
			problem = "request timed out waiting for host politeness pause or node turn"
		}
		return &Refusal{Status: 504, Code: "timeout", Message: problem}
	}
	const advice = "(enable allow_no_sandbox_browser in the Home Assistant add-on configuration, or connect a worker with Chromium enabled)."
	switch {
	case u.NeedsBrowser && u.Site != "":
		return &Refusal{Status: 503, Code: "browser_worker_required",
			Message: fmt.Sprintf("Worker node '%s' is offline or does not have browser rendering enabled %s", u.Site, advice)}
	case u.NeedsBrowser:
		return &Refusal{Status: 503, Code: "browser_worker_required", Message: NoBrowser}
	case u.Site != "":
		return &Refusal{Status: 503, Code: "no_agents", Message: fmt.Sprintf("Worker node '%s' is not connected", u.Site)}
	}
	return &Refusal{Status: 503, Code: "no_agents", Message: "No remote worker nodes are currently connected"}
}

// NoBrowser tells a caller that no node has a browser.
const NoBrowser = "Browser rendering is not enabled on any connected worker node. Enable allow_no_sandbox_browser in the " +
	"Home Assistant add-on configuration, or connect a worker with Chromium enabled."

// For returns the part of the policy that a node with these capabilities knows, or nil if it knows none of it.
func (p *UploadPolicy) For(node fleet.Node) *UploadPolicy {
	if p == nil || !node.Can("artifacts-v1") {
		return nil
	}
	if p.Sets == nil || node.Can("artifact-sets-v1") {
		return p
	}
	if p.Mode != "r2" {
		return nil
	}
	plain := *p
	plain.Sets, plain.SetUserID = nil, ""
	return &plain
}
