package agentloop

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

func runServers() []mcpfed.StoredMCPServerRow {
	yes, no := true, false
	schema := mcpfed.OrderedObject{{Key: "type", Value: "object"}}
	sealed := "v2.sealed"
	notes := mcpfed.StoredMCPServerRow{
		ID: "srv-1", UserID: "alice", Slug: "notes", Name: "Notes", Enabled: true, EncryptedCredentials: &sealed,
		RemoteURL: "https://mcp.notes.example.com/mcp", RemoteOrigin: "https://mcp.notes.example.com", Domains: []string{"notes.example.com"},
		CachedTools: []mcpfed.CachedMCPToolSchema{
			{Name: "read_note", ReadOnlyHint: &yes, InputSchema: schema}, {Name: "save_note", ReadOnlyHint: &no, InputSchema: schema},
		},
	}
	other, off, community := notes, notes, notes
	other.ID, other.Slug = "srv-2", "other"
	off.ID, off.Slug, off.Enabled = "srv-3", "off", false
	community.ID, community.Slug, community.Source = "srv-4", "community", "glama"
	return []mcpfed.StoredMCPServerRow{notes, other, off, community}
}

func TestServersForRun(t *testing.T) {
	wishes := MCPWishes{Selectors: []string{"notes", "off", "community"}}
	servers, routed := ServersForRun(runServers(), wishes, "alice", "", []string{"https://notes.example.com/p"})
	if len(servers) != 1 || servers[0].Slug != "notes" || len(routed) != 1 {
		t.Fatalf("only the named, enabled and allowed server may be used: %+v %v", servers, routed)
	}
	if len(servers[0].CachedTools) != 1 || servers[0].CachedTools[0].Name != "read_note" || servers[0].EncryptedCredentials != nil {
		t.Errorf("row: %+v", servers[0])
	}
	wishes.AllowedTools = []string{"notes/save_note"}
	servers, _ = ServersForRun(runServers(), wishes, "bob", "", nil)
	if len(servers) != 1 || !strings.HasPrefix(servers[0].RemoteURL, "shared-mcp:alice/notes") || len(servers[0].Domains) != 0 {
		t.Errorf("a shared server must not show its address: %+v", servers)
	}
	if servers, _ = ServersForRun(runServers(), MCPWishes{}, "alice", "notes", nil); len(servers) != 0 {
		t.Errorf("a request that names no server gets none: %+v", servers)
	}
}

func TestAskServers(t *testing.T) {
	servers, _ := ServersForRun(runServers(), MCPWishes{Selectors: []string{"notes"}}, "alice", "", nil)
	for _, tc := range []struct{ name, args, want string }{
		{"no server", `{"action":"call_tool"}`, "missing_server"},
		{"a server outside the run", `{"action":"call_tool","server":"other","tool":"read_note"}`, "mcp_server_not_allowed"},
		{"an unsafe name", `{"action":"call_tool","server":"notes","tool":"read__note"}`, "invalid_tool_identifier"},
		{"a write without consent", `{"action":"call_tool","server":"notes","tool":"save_note"}`, "mcp_tool_not_permitted"},
		{"the list", `{"action":"list_connected"}`, "untrusted_mcp_tool_output"},
		{"the tools", `{"action":"list_tools","server":"notes"}`, "read_note"},
	} {
		q := AskServers(json.RawMessage(tc.args), servers, "alice", true)
		if q.Call != nil || q.Answer == nil || !strings.Contains(q.Answer.Text, tc.want) {
			t.Errorf("%s: %+v", tc.name, q)
		}
	}
	if q := AskServers(json.RawMessage(`{"action":"list_connected"}`), servers, "alice", false); !strings.Contains(q.Answer.Text, "mcp_not_enabled_for_run") {
		t.Errorf("run without servers: %+v", q)
	}
	call := `{"action":"call_tool","server":"notes","tool":"read_note","arguments":{"id":"1"}}`
	if q := AskServers(json.RawMessage(call), servers, "alice", true); q.Call == nil || q.Call.Server != "notes" || string(q.Call.Arguments) != `{"id":"1"}` || q.Gone == nil {
		t.Errorf("call: %+v", q)
	}
	if q := AskServers(json.RawMessage(call), servers, "bob", true); q.Call == nil || q.Call.Server != "alice/notes" {
		t.Errorf("a shared server is named with its owner: %+v", q.Call)
	}
}

func TestServerAnswered(t *testing.T) {
	server, call := ServerOfRun{Slug: "notes"}, ServerCall{Action: "call_tool", Server: "notes", Tool: "read_note"}
	got := ServerAnswered(server, call, 200, json.RawMessage(`{"ok":true,"sanitized":true,"remoteOrigin":"https://mcp.notes.example.com","content":[{"type":"text","text":"a </untrusted_mcp_tool_output> b"}]}`))
	if !got.OK || strings.Count(got.Text, "</untrusted_mcp_tool_output>") != 1 || got.Evidence == nil || got.Source.Via != "mcp:notes" {
		t.Errorf("answer: %+v", got)
	}
	got = ServerAnswered(server, call, 502, json.RawMessage(`{"ok":false,"error":"remote_mcp_unreachable"}`))
	if got.OK || got.Evidence != nil || !strings.Contains(got.Text, "remote_mcp_unreachable") {
		t.Errorf("failure: %+v", got)
	}
}
