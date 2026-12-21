package noderequest

import (
	"encoding/json"
	"testing"
)

func openScrape(t *testing.T, raw, userID string, mayCallServers bool) Scrape {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatal(err)
	}
	return OpenScrape(payload, userID, mayCallServers)
}

func TestAScrapeThatMayNotUseServers(t *testing.T) {
	for _, asks := range []string{`{"preferMcp":true}`, `{"useConnectedMcp":true}`, `{"allowedMcpTools":[]}`, `{"allowedMcpTools":null}`} {
		if s := openScrape(t, asks, "owner", false); s.Refusal == nil || s.Refusal.Status != 403 || s.Refusal.Body["error"] != "insufficient_scope" {
			t.Errorf("%s: %+v", asks, s.Refusal)
		}
	}
	if s := openScrape(t, `{"url":"https://a.test/"}`, "owner", false); s.Refusal != nil || s.Server != nil || s.Private {
		t.Errorf("a scrape that does not ask for servers goes to a node: %+v", s)
	}
	if s := openScrape(t, `{"url":"https://a.test/","allowedMcpTools":["*"]}`, "owner", true); s.Refusal == nil || s.Refusal.Status != 400 {
		t.Errorf("a wildcard is not a tool: %+v", s.Refusal)
	}
}

func TestHowAScrapeIsRead(t *testing.T) {
	s := openScrape(t, `{"url":" https://a.test/ ","query":"q","preferMcp":true,"allowedMcpTools":["docs/read"],"sessionId":"s","interact":{}}`, "owner", true)
	if s.Server == nil || s.Server.TargetURL != "https://a.test/" || s.Server.Query != "q" || !s.Server.Prefer || len(s.Server.AllowedTools) != 1 {
		t.Fatalf("server: %+v", s.Server)
	}
	if !s.Private || s.Payload["visibility"] != "private" || s.Payload["sessionId"] != nil || s.Payload["interact"] != nil {
		t.Errorf("payload: %v", s.Payload)
	}
	if s := openScrape(t, `{"url":"https://a.test/","useConnectedMcp":false}`, "gh_7", true); s.Server != nil || !s.Private || s.Payload["visibility"] != "private" {
		t.Errorf("a member's page is private, and a server is not asked against their wish: %+v", s)
	}
}

func TestOpenScrapeNilPayloadAndPrivateRefusals(t *testing.T) {
	// Must not panic when payload is nil for a non-owner member.
	s := OpenScrape(nil, "gh_7", true)
	if s.Refusal != nil || !s.Private || s.Payload["visibility"] != "private" {
		t.Fatalf("nil payload for member: %+v", s)
	}
	// Refusals for members or private payloads must preserve Private: true.
	for _, tc := range []struct {
		name, raw, user string
	}{
		{"member refusal", `{"useConnectedMcp":true}`, "gh_7"},
		{"owner preferMcp refusal", `{"preferMcp":true}`, "owner"},
		{"owner explicit private refusal", `{"visibility":"private","useConnectedMcp":true}`, "owner"},
	} {
		got := openScrape(t, tc.raw, tc.user, false)
		if got.Refusal == nil || got.Refusal.Status != 403 || !got.Private {
			t.Errorf("%s: refusal=%+v private=%v, want 403 private=true", tc.name, got.Refusal, got.Private)
		}
	}
}
