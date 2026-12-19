package nodecall

import (
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/fleet"
)

func TestUnanswered(t *testing.T) {
	for _, tc := range []struct {
		why     Unanswered
		status  int
		code    string
		message string
		retry   int
	}{
		{Unanswered{Reason: NoNodes}, 503, "no_agents", "No remote worker nodes are currently connected", 0},
		{Unanswered{Reason: NoNodes, Site: "home"}, 503, "no_agents", "Worker node 'home' is not connected", 0},
		{Unanswered{Reason: NoNodes, NeedsBrowser: true}, 503, "browser_worker_required", NoBrowser, 0},
		{Unanswered{Reason: NoNodes, NeedsBrowser: true, Site: "home"}, 503, "browser_worker_required", "Worker node 'home' is offline or does not have browser", 0},
		{Unanswered{Reason: Busy}, 503, "no_agents", "No connected node has room", 0},
		{Unanswered{Reason: Cooling, WaitMs: 1_001}, 429, "all_agents_rate_limited", "in 429 cooldown for this host", 2},
		{Unanswered{Reason: Cooling}, 429, "all_agents_rate_limited", "in 429 cooldown for this host", 0},
		{Unanswered{Reason: Blocked, WaitMs: 290_000, MaxSeconds: 60}, 429, "rate_limited", "waiting 290s (exceeds 60s request budget)", 290},
		{Unanswered{Reason: Failed, Problem: "agent home timed out"}, 502, "agent_failed", "agent home timed out", 0},
		{Unanswered{Reason: Failed}, 502, "agent_failed", "dispatch failed", 0},
	} {
		got := tc.why.Refusal()
		if got.Status != tc.status || got.Code != tc.code || !strings.Contains(got.Error(), tc.message) || got.RetryAfterSec != tc.retry {
			t.Errorf("%+v: %+v", tc.why, got)
		}
	}
}

func TestPolicyForANode(t *testing.T) {
	node := func(capabilities ...string) fleet.Node { return fleet.Node{Capabilities: capabilities} }
	full := &UploadPolicy{Mode: "r2", Retention: Transient, MaxContentBytes: 1, Sets: &SetLimit{2}, SetUserID: "ann"}
	if got := full.For(node("artifacts-v1", "artifact-sets-v1")); got != full {
		t.Errorf("a node that knows all of it: %+v", got)
	}
	if got := full.For(node("artifacts-v1")); got == nil || got.Sets != nil || got.SetUserID != "" || got.Mode != "r2" || full.Sets == nil {
		t.Errorf("a node that does not know sets: %+v", got)
	}
	onlySets := &UploadPolicy{Mode: "sets", Sets: &SetLimit{2}}
	for name, got := range map[string]*UploadPolicy{
		"no uploads": full.For(node("browser-v1")), "sets only": onlySets.For(node("artifacts-v1")), "no policy": (*UploadPolicy)(nil).For(node("artifacts-v1")),
	} {
		if got != nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
