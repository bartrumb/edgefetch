package mcpfed

import (
	"strings"
	"testing"
)

func TestServerAddressStaysOnTheOrigin(t *testing.T) {
	const base, origin = "https://mcp.example.com/sse", "https://mcp.example.com"
	for address, want := range map[string]string{
		"/messages?s=1":                    origin + "/messages?s=1",
		"https://mcp.example.com/x":        origin + "/x",
		"https://evil.example.com/x":       "",
		"//evil.example.com/x":             "",
		"http://mcp.example.com/x":         "",
		"https://user@mcp.example.com/x":   "",
		"https://mcp.example.com:8443/rpc": "",
		"":                                 "",
	} {
		if got := ServerAddress(base, address, origin, ""); got != want {
			t.Errorf("%q: %q, want %q", address, got, want)
		}
	}
}

func TestSSEEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name, stream string
		hasEnded     bool
		want         string
		found        bool
	}{
		{"complete event", "event: endpoint\r\ndata: /messages\r\n\r\n", false, "/messages", true},
		{"event still arriving", "event: endpoint\ndata: /mess", false, "", false},
		{"stream ended without a blank line", "event: endpoint\ndata: /messages", true, "/messages", true},
		{"another event first", "event: ping\ndata: x\n\nevent: endpoint\ndata: /m\n\n", false, "/m", true},
		{"no such event", "event: message\ndata: {}\n\n", true, "", false},
	} {
		if got, found := SSEEndpoint(tc.stream, tc.hasEnded); got != tc.want || found != tc.found {
			t.Errorf("%s: %q %v", tc.name, got, found)
		}
	}
}

func TestReadToolList(t *testing.T) {
	parse := func(text string) OrderedObject {
		value, err := ParseOrderedJSON([]byte(text), 32)
		if err != nil {
			t.Fatal(err)
		}
		return value.(OrderedObject)
	}
	about := parse(`{"result":{"serverInfo":{"name":"Notes","version":"1.2"}}}`)
	got := ReadToolList(about, parse(`{"result":{"tools":[{"name":"read_note","inputSchema":{"type":"object"}},{"name":"spoof__tool","inputSchema":{}}]}}`), "", nil)
	if got.Problem != nil || len(got.Tools) != 1 || got.ServerInfo == nil || got.ServerInfo.Name != "Notes" {
		t.Errorf("list: %+v", got)
	}
	secret := &VaultSecretPayload{Kind: "headers", Headers: OrderedObject{{Key: "Authorization", Value: "Bearer super_secret_pat_999"}}}
	got = ReadToolList(about, parse(`{"error":{"code":1,"message":"bad token super_secret_pat_999"}}`), "", secret)
	if got.Problem == nil || got.Problem.Error != "remote_mcp_rpc_error" || strings.Contains(got.Problem.Message, "super_secret") {
		t.Errorf("error: %+v", got.Problem)
	}
	if got = ReadToolList(about, nil, "", nil); got.Problem != nil || len(got.Tools) != 0 {
		t.Errorf("not asked: %+v", got)
	}
}
