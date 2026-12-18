package mcpfed

import (
	"encoding/json"
	"testing"
)

func TestDecideToolCall(t *testing.T) {
	const (
		github = "https://api.githubcopilot.com"
		stripe = "https://mcp.stripe.com"
		custom = "https://mcp.notes.example.com"
	)
	listed := func(name string, readOnly bool) json.RawMessage {
		b, err := json.Marshal([]map[string]any{{"name": name, "readOnlyHint": readOnly, "inputSchema": map[string]any{"type": "object"}}})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, tc := range []struct {
		name     string
		req      ToolCallRequest
		permit   bool
		readOnly bool
		locked   bool
	}{
		{"a vendor's curated read before its tools were listed", ToolCallRequest{Slug: "github", RemoteOrigin: github, Tool: "get_issue"}, true, true, false},
		{"a vendor's write before its tools were listed", ToolCallRequest{Slug: "github", RemoteOrigin: github, Tool: "create_issue"}, false, false, false},
		{"that write with consent", ToolCallRequest{Slug: "github", RemoteOrigin: github, Tool: "create_issue", AllowedTools: []string{"github/create_issue"}}, true, false, false},
		{"that write with consent withdrawn", ToolCallRequest{Slug: "github", RemoteOrigin: github, Tool: "create_issue", AllowedTools: []string{"github/create_issue"}, WriteConsent: boolPtr(false)}, false, false, false},
		{"a tool that calls itself read-only but is not curated", ToolCallRequest{Slug: "github", RemoteOrigin: github, Tool: "delete_repository", CachedTools: listed("delete_repository", true)}, false, false, false},
		{"a tool missing from the list", ToolCallRequest{Slug: "github", RemoteOrigin: github, Tool: "get_issue", CachedTools: listed("search_code", true)}, false, false, false},
		{"a tool whose only listed tools were unusable", ToolCallRequest{Slug: "github", RemoteOrigin: github, Tool: "get_issue", CachedTools: json.RawMessage(`[{"name":"bad__name"}]`)}, false, false, false},
		{"a custom server that was never listed", ToolCallRequest{Slug: "notes", RemoteOrigin: custom, Tool: "read_note"}, false, false, false},
		{"a custom server's read-only tool", ToolCallRequest{Slug: "notes", RemoteOrigin: custom, Tool: "read_note", CachedTools: listed("read_note", true)}, true, true, false},
		{"a custom server's other tool", ToolCallRequest{Slug: "notes", RemoteOrigin: custom, Tool: "save_note", CachedTools: listed("save_note", false)}, false, false, false},
		{"a read-only vendor's curated tool", ToolCallRequest{Slug: "stripe", RemoteOrigin: stripe, Tool: "retrieve_balance"}, true, true, false},
		{"a read-only vendor behind another slug", ToolCallRequest{Slug: "github", RemoteOrigin: stripe, Tool: "create_refund", AllowedTools: []string{"github/create_refund"}}, false, false, true},
		{"a virtual server's read", ToolCallRequest{Slug: "strava", RemoteOrigin: "https://www.strava.com", Tool: "get_athlete"}, true, true, false},
		{"a virtual server's write", ToolCallRequest{Slug: "strava", RemoteOrigin: "https://www.strava.com", Tool: "create_activity"}, false, false, false},
		{"a virtual server's read that the server calls a write", ToolCallRequest{Slug: "strava", RemoteOrigin: "https://www.strava.com", Tool: "get_athlete", CachedTools: listed("get_athlete", false)}, false, false, false},
	} {
		got := DecideToolCall(tc.req)
		if got.Permitted != tc.permit || got.ReadOnly != tc.readOnly || got.ReadOnlyOnly != tc.locked {
			t.Errorf("%s: got %+v", tc.name, got)
		}
		if !got.Permitted && (got.ErrorCode != "mcp_tool_not_permitted" || got.Reason == "") {
			t.Errorf("%s: a refusal needs a code and a reason, got %+v", tc.name, got)
		}
	}
}

func TestListedVendorTools(t *testing.T) {
	tools := func(names ...string) []CachedMCPToolSchema {
		out := make([]CachedMCPToolSchema, len(names))
		for i, n := range names {
			out[i] = CachedMCPToolSchema{Name: n, ReadOnlyHint: boolPtr(true)}
		}
		return out
	}
	locked := ListedVendorTools("payments", "https://mcp.stripe.com", append(tools("retrieve_balance", "create_refund"), CachedMCPToolSchema{Name: "list_customers"}))
	if len(locked) != 1 || locked[0].Name != "retrieve_balance" {
		t.Errorf("a read-only vendor must show its curated, declared read-only tools alone, got %+v", locked)
	}
	github := ListedVendorTools("github", "https://api.githubcopilot.com", tools("get_issue", "delete_repository"))
	if len(github) != 2 || !*github[0].ReadOnlyHint || *github[1].ReadOnlyHint {
		t.Errorf("an uncurated tool must lose its read-only claim, got %+v", github)
	}
	if own := ListedVendorTools("notes", "https://mcp.notes.example.com", tools("read_note")); len(own) != 1 || !*own[0].ReadOnlyHint {
		t.Errorf("a custom server's list must stay as it is, got %+v", own)
	}
}

func TestVendorDirectory(t *testing.T) {
	official := OfficialVendorDirectory()
	if len(official) != len(officialVendorMCPCatalog) {
		t.Fatalf("got %d entries for %d vendors", len(official), len(officialVendorMCPCatalog))
	}
	for _, e := range official {
		if e.Title == "" || e.Description == "" || !IsSafePublicHTTPSURL(e.Remotes[0].URL, "").OK {
			t.Errorf("incomplete entry: %+v", e)
		}
	}
	if all := SearchVendorDirectory("", 100); len(all) != len(official)+len(publicVirtualMCPFacades) {
		t.Errorf("an empty query must find everything, got %d", len(all))
	}
	if some := SearchVendorDirectory("", 5); len(some) != 5 {
		t.Errorf("the limit was ignored: %d entries", len(some))
	}
	for query, want := range map[string]string{"Jira": "atlassian", "strava": "strava", "mcp.linear.app": "linear"} {
		if got := SearchVendorDirectory(query, 100); len(got) != 1 || got[0].ServerID != want {
			t.Errorf("search %q: got %+v, want %s", query, got, want)
		}
	}
}
