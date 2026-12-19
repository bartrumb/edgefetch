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
