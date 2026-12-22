package hubevent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBounded(t *testing.T) {
	long := strings.Repeat("x", 5000)
	got := Event{
		Name: long, Summary: long,
		Details: map[string]any{"n": 1.5, "ok": true, "none": nil, "list": []any{long}, "problem": long, "url": "https://a.example/"},
	}.Bounded()
	if len(got.Name) != 64 || len(got.Summary) != 320 || len(got.Details["list"].(string)) != 512 {
		t.Errorf("name %d, summary %d, list %v", len(got.Name), len(got.Summary), got.Details["list"])
	}
	text, err := json.Marshal(got.Details)
	if err != nil || len(text) > 4096 {
		t.Errorf("%d bytes of details: %v", len(text), err)
	}
	if problem := got.Details["problem"].(string); len(problem) != 2500 || got.Details["url"] != "https://a.example/" || got.Details["n"] != 1.5 {
		t.Errorf("details = %v", got.Details)
	}

	many := map[string]any{}
	for i := range 400 {
		many[strings.Repeat("k", 20)+string(rune('a'+i%26))+strings.Repeat("z", i)] = i
	}
	text, _ = json.Marshal(Event{Details: many}.Bounded().Details)
	if len(text) > 4096 || len(text) < 1000 {
		t.Errorf("many fields make %d bytes", len(text))
	}
	if details := (Event{}).Bounded().Details; details == nil {
		t.Error("no details are an empty object, not null")
	}
	emptyKey := Event{Details: map[string]any{"": long, "keep": "ok"}}.Bounded()
	if emptyKey.Details["keep"] != "ok" {
		t.Errorf("empty-string key caused unrelated key to be dropped: %+v", emptyKey.Details)
	}
}

func TestNodeReady(t *testing.T) {
	first := NodeReady("home", "2.9.4", map[string]any{"type": "agent_hello", "siteId": "forged", "goVersion": "go1.27", "arch": "arm64"})
	if first.Name != "agent_ready" || first.Level != Info || first.Details["siteId"] != "home" ||
		first.Summary != `Remote node "home" reported agent_ready (v2.9.4, go1.27, arm64)` {
		t.Errorf("%+v", first)
	}
	again := NodeReady("home", "", map[string]any{"reconnectAttempt": 2.0})
	if again.Name != "agent_reconnected" || again.Summary != `Remote node "home" reported agent_reconnected (go, )` {
		t.Errorf("%+v", again)
	}
	if NodeReady("home", "", nil).Details["siteId"] != "home" {
		t.Error("a message without fields")
	}
}

func TestUnsaved(t *testing.T) {
	hash := strings.Repeat("ab", 32)
	for want, u := range map[string]Unsaved{
		"ingest_manifest_error: Failed to write R2 ingest manifest: no space":                {JobID: "job_1", Problem: "no space"},
		"ingest_workflow_error: Failed to enqueue IngestWorkflow for job_1: busy":            {JobID: "job_1", ManifestKey: "m", Problem: "busy"},
		"artifact_verification_failed: Rejected unverified artifact abababababab (bad_hash)": {JobID: "job_1", BlobSHA256: hash, Problem: "bad_hash", SiteID: "home"},
	} {
		if got := u.Event(); got == nil || got.Name+": "+got.Summary != want || got.Level != Warn {
			t.Errorf("%+v, want %s", got, want)
		}
	}
	if got := (Unsaved{ManifestKey: "m", Problem: "instance Already Exists"}).Event(); got != nil {
		t.Errorf("a job that runs already: %+v", got)
	}
}

func TestTrackerListBootstrapped(t *testing.T) {
	if got := TrackerListBootstrapped("2026", 5); got.Summary != "Bootstrapped EasyPrivacy tracker list v2026 (5 hosts) via DO alarm" {
		t.Errorf("%+v", got)
	}
}

func TestBoundMcpActivity(t *testing.T) {
	p, ua, m := BoundMcpActivity(strings.Repeat("p", 150), "", strings.Repeat("m", 100))
	if len(p) != 120 || ua != "unknown" || len(m) != 80 {
		t.Fatalf("BoundMcpActivity = (%d, %q, %d), want (120, unknown, 80)", len(p), ua, len(m))
	}
	_, ua2, _ := BoundMcpActivity("cli", strings.Repeat("u", 150), "ping")
	if len(ua2) != 120 {
		t.Fatalf("BoundMcpActivity ua len = %d, want 120", len(ua2))
	}
}
