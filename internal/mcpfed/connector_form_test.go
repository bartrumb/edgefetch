package mcpfed

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReadConnector(t *testing.T) {
	got, refusal := ReadConnector(json.RawMessage(`{"name":" Team Notes ","remoteUrl":"https://mcp.notes.example/mcp","transport":"sse",
		"bearerToken":"made-up-token","domains":["notes.example",7]}`), "hub.example")
	if refusal != nil {
		t.Fatalf("refused: %+v", refusal)
	}
	if got.Name != "Team Notes" || got.Slug != "team-notes" || got.Transport != "sse" || got.AuthType != "headers" || !got.Enabled || got.AutoRouteScrape {
		t.Errorf("connector: %+v", got)
	}
	if len(got.Domains) != 1 || got.Domains[0] != "notes.example" || got.RemoteOrigin != "https://mcp.notes.example" {
		t.Errorf("sites: %+v", got)
	}
	if token, _ := got.Secret.Headers.GetString("Authorization"); token != "Bearer made-up-token" || got.Secret.PinnedURL != got.RemoteURL {
		t.Errorf("secret: %+v", got.Secret)
	}
	if shown, _ := json.Marshal(got.AuthSummary); strings.Contains(string(shown), "made-up-token") {
		t.Errorf("summary shows the token: %s", shown)
	}

	plain, refusal := ReadConnector(json.RawMessage(`{"remoteUrl":"https://mcp.notes.example/mcp","transport":"x","enabled":false}`), "")
	if refusal != nil || plain.Name != "mcp.notes.example" || plain.Transport != "streamable-http" || plain.AuthType != "none" || plain.Enabled {
		t.Errorf("plain: %+v %+v", plain, refusal)
	}
}

func TestReadConnectorRefuses(t *testing.T) {
	for _, tc := range []struct {
		name, form string
		status     int
		code       string
	}{
		{"not an object", `[1]`, 400, "invalid_json"},
		{"no address", `{"name":"x"}`, 400, "invalid_remote_url"},
		{"plain http", `{"remoteUrl":"http://mcp.notes.example/mcp"}`, 400, "invalid_remote_url"},
		{"private address", `{"remoteUrl":"https://10.0.0.1/mcp"}`, 400, "invalid_remote_url"},
		{"this hub", `{"remoteUrl":"https://hub.example/mcp"}`, 400, "invalid_remote_url"},
		{"closed API", `{"name":"LinkedIn","remoteUrl":"https://tools.example.com/mcp"}`, 403, "closed_api_refusal"},
		{"community server", `{"name":"x","remoteUrl":"https://server.smithery.ai/x/mcp"}`, 403, "community_mcp_vault_blocked"},
		{"cookie", `{"remoteUrl":"https://mcp.notes.example/mcp","headers":{"Cookie":"sid=1"}}`, 400, "invalid_headers"},
		{"origin header", `{"remoteUrl":"https://mcp.notes.example/mcp","headers":{"Origin":"https://a.example"}}`, 400, "invalid_headers"},
		{"control character", `{"remoteUrl":"https://mcp.notes.example/mcp","headers":{"X-A":"a\u007fb"}}`, 400, "invalid_headers"},
		{"another site", `{"remoteUrl":"https://evil-mcp.example/mcp","domains":["github.com"]}`, 400, "invalid_domains"},
		{"slug with two underscores", `{"remoteUrl":"https://mcp.notes.example/mcp","slug":"corp__notes"}`, 400, "invalid_slug"},
		{"slug that is a number", `{"remoteUrl":"https://mcp.notes.example/mcp","slug":7}`, 400, "invalid_slug"},
	} {
		_, refusal := ReadConnector(json.RawMessage(tc.form), "hub.example")
		if refusal == nil {
			t.Errorf("%s: accepted", tc.name)
			continue
		}
		code, _ := refusal.Body.GetString("error")
		if message, _ := refusal.Body.GetString("message"); refusal.Status != tc.status || code != tc.code || message == "" {
			t.Errorf("%s: %+v", tc.name, refusal)
		}
	}
}

func TestSitesOfAConnector(t *testing.T) {
	for _, tc := range []struct {
		site, origin string
		mayRoute     bool
		want         bool
	}{
		{"evil-mcp.example", "https://evil-mcp.example", false, true},
		{"github.com", "https://evil-mcp.example", false, false},
		{"github.com", "https://evil-mcp.example", true, true},
		{"*.github.com", "https://evil-mcp.example", true, false},
		{"co.uk", "https://evil-mcp.example", true, false},
		{"github.io", "https://evil-mcp.example", true, false},
		{"supabase.co", "https://evil.supabase.co", true, false},
		{"up.railway.app", "https://evil.up.railway.app", true, false},
		{"victim.supabase.co", "https://evil.supabase.co", false, false},
		{"evil.supabase.co", "https://evil.supabase.co", false, true},
	} {
		sites, _ := json.Marshal([]string{tc.site})
		if _, ok, _ := ValidateConnectorDomains(sites, tc.origin, tc.mayRoute); ok != tc.want {
			t.Errorf("%s for %s (auto route %v): %v", tc.site, tc.origin, tc.mayRoute, ok)
		}
	}
}

func TestRowOfAConnector(t *testing.T) {
	connector, refusal := ReadConnector(json.RawMessage(`{"name":"Notes","remoteUrl":"https://mcp.notes.example/mcp"}`), "")
	if refusal != nil {
		t.Fatal(refusal)
	}
	verified := int64(50)
	old := StoredMCPServerRow{
		ID: "mcp_1", RemoteURL: connector.RemoteURL, CreatedAt: 10, LastVerifiedAt: &verified, CachedTools: []CachedMCPToolSchema{{Name: "read_note"}},
	}
	row := connector.Row("mcp_1", "gh_1", &old, 100)
	if row.CreatedAt != 10 || row.UpdatedAt != 100 || row.ToolCount != 1 || row.LastVerifiedAt == nil {
		t.Errorf("same server: %+v", row)
	}
	old.RemoteURL = "https://other.example/mcp"
	row = connector.Row("mcp_1", "gh_1", &old, 100)
	if row.CreatedAt != 10 || row.ToolCount != 0 || len(row.CachedTools) != 0 || row.LastVerifiedAt != nil {
		t.Errorf("another server: %+v", row)
	}

	row.RecordTest(ConnectorTest{Message: strings.Repeat("x", 500)}, 200)
	if row.LastError == nil || len(*row.LastError) != 240 || row.LastVerifiedAt != nil {
		t.Errorf("failed test: %+v", row)
	}
	row.RecordTest(ConnectorTest{OK: true, Tools: []CachedMCPToolSchema{{Name: "a"}, {Name: "b"}}}, 300)
	if row.LastError != nil || row.ToolCount != 2 || *row.LastVerifiedAt != 300 {
		t.Errorf("passed test: %+v", row)
	}
}
