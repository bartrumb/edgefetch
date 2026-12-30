package agent

import (
	"encoding/json"
	"testing"
)

func TestSessionBrowserReporterSyncsOnlyOnChange(t *testing.T) {
	var sent []map[string]any
	rep := &sessionBrowserReporter{
		writeText: func(msg string) error {
			var m map[string]any
			if err := json.Unmarshal([]byte(msg), &m); err != nil {
				t.Fatalf("invalid json: %v", err)
			}
			sent = append(sent, m)
			return nil
		},
		maxJobs:         3,
		lastVer:         "",
		lastSandbox:     "unknown",
		lastConfinement: "",
	}
	rep.syncFields("HeadlessChrome/159.0", "off", "seccomp+loopback-proxy", "v20261201")
	if len(sent) != 1 {
		t.Fatalf("expected 1 hello frame on transition, got %d", len(sent))
	}
	if _, hasCaps := sent[0]["capabilities"]; hasCaps {
		t.Fatalf("mid-session browser update must omit capabilities so bot-auth-v1 is preserved, got %+v", sent[0])
	}
	if sent[0]["type"] != "agent_hello" || sent[0]["browserVersion"] != "HeadlessChrome/159.0" ||
		sent[0]["browserSandbox"] != "off" || sent[0]["browserConfinement"] != "seccomp+loopback-proxy" ||
		sent[0]["trackerListVersion"] != "v20261201" {
		t.Fatalf("unexpected agent_hello payload: %+v", sent[0])
	}
	// Repeating identical values must not emit duplicate hello frames.
	rep.syncFields("HeadlessChrome/159.0", "off", "seccomp+loopback-proxy", "v20261201")
	if len(sent) != 1 {
		t.Fatalf("expected no duplicate hello frame when unchanged, got %d", len(sent))
	}
	// Updating browserConfinement alone emits a fresh hello frame.
	rep.syncFields("HeadlessChrome/159.0", "off", "apparmor:edgefetch+seccomp+loopback-proxy", "")
	if len(sent) != 2 || sent[1]["browserConfinement"] != "apparmor:edgefetch+seccomp+loopback-proxy" {
		t.Fatalf("expected second hello frame on confinement change, got %+v", sent)
	}
}
