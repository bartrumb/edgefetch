package agent

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func anySliceToStrings(t *testing.T, v any) []string {
	t.Helper()
	raw, ok := v.([]any)
	if !ok {
		t.Fatalf("expected JSON array, got %T (%v)", v, v)
	}
	out := make([]string, len(raw))
	for i, item := range raw {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("expected string element at %d, got %T", i, item)
		}
		out[i] = s
	}
	return out
}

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
		lastCaps:        []string{"http11-v1", "browser-v1", "bot-auth-v1"},
	}
	initialCaps := []string{"http11-v1", "browser-v1", "bot-auth-v1"}
	rep.syncFields("HeadlessChrome/159.0", "off", "seccomp+loopback-proxy", "v20261201", initialCaps)
	if len(sent) != 1 {
		t.Fatalf("expected 1 hello frame on transition, got %d", len(sent))
	}
	gotCaps0 := anySliceToStrings(t, sent[0]["capabilities"])
	if !slices.Equal(gotCaps0, initialCaps) {
		t.Fatalf("mid-session browser update must include capabilities preserving bot-auth-v1: got %v, want %v", gotCaps0, initialCaps)
	}
	if sent[0]["type"] != "agent_hello" || sent[0]["browserVersion"] != "HeadlessChrome/159.0" ||
		sent[0]["browserSandbox"] != "off" || sent[0]["browserConfinement"] != "seccomp+loopback-proxy" ||
		sent[0]["trackerListVersion"] != "v20261201" {
		t.Fatalf("unexpected agent_hello payload: %+v", sent[0])
	}
	// Repeating identical values must not emit duplicate hello frames.
	rep.syncFields("HeadlessChrome/159.0", "off", "seccomp+loopback-proxy", "v20261201", initialCaps)
	if len(sent) != 1 {
		t.Fatalf("expected no duplicate hello frame when unchanged, got %d", len(sent))
	}
	// Updating browserConfinement alone emits a fresh hello frame.
	rep.syncFields("HeadlessChrome/159.0", "off", "apparmor:edgefetch+seccomp+loopback-proxy", "", initialCaps)
	if len(sent) != 2 || sent[1]["browserConfinement"] != "apparmor:edgefetch+seccomp+loopback-proxy" {
		t.Fatalf("expected second hello frame on confinement change, got %+v", sent)
	}
	// Dropping browser-v1 mid-session emits a fresh hello frame even when version/sandbox/confinement are unchanged.
	degradedCaps := []string{"http11-v1", "bot-auth-v1"}
	rep.syncFields("HeadlessChrome/159.0", "off", "apparmor:edgefetch+seccomp+loopback-proxy", "", degradedCaps)
	if len(sent) != 3 {
		t.Fatalf("expected third hello frame when capabilities change, got %d", len(sent))
	}
	gotCaps2 := anySliceToStrings(t, sent[2]["capabilities"])
	if !slices.Equal(gotCaps2, degradedCaps) {
		t.Fatalf("expected degraded capabilities %v, got %v", degradedCaps, gotCaps2)
	}
}

func TestSessionBrowserReporterSyncPreservesBotAuthCapability(t *testing.T) {
	kp, err := botauth.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	signer, err := botauth.NewSigner(kp.PrivateKeySeedB64URL, "https://hub.example.com/.well-known/http-message-signatures-directory")
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	cr := crawl.NewCrawler(http.DefaultTransport, crawl.PublicHTTPS, crawl.DefaultUserAgent, log)
	defer func() { _ = cr.Close() }()

	botState := &sessionBotAuth{syncGlobal: false}
	botState.signer.Store(signer)
	botState.received.Store(true)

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
		maxJobs:     1,
		lastSandbox: "stale-value",
		lastCaps:    slices.Clone(cr.Capabilities()),
	}
	rep.sync(cr, botState)
	if len(sent) != 1 {
		t.Fatalf("expected 1 hello frame, got %d", len(sent))
	}
	gotCaps := anySliceToStrings(t, sent[0]["capabilities"])
	if !slices.Contains(gotCaps, "bot-auth-v1") {
		t.Fatalf("expected bot-auth-v1 in synced capabilities, got %v", gotCaps)
	}
}
