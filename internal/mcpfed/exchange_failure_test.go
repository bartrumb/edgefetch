package mcpfed

import (
	"strings"
	"testing"
)

func TestServerUnreachable(t *testing.T) {
	secret := &VaultSecretPayload{Kind: "headers", Headers: OrderedObject{{Key: "Authorization", Value: "Bearer made-up-token-99"}}}
	for _, tc := range []struct {
		text, code string
		status     int
	}{
		{"The operation was aborted due to timeout", "remote_mcp_timeout", 504},
		{"context deadline exceeded", "remote_mcp_timeout", 504},
		{"connection refused for made-up-token-99", "remote_mcp_unreachable", 502},
		{"", "remote_mcp_unreachable", 502},
	} {
		got := ServerUnreachable(tc.text, "https://mcp.notes.example", secret)
		if got.Status != tc.status || got.Error != tc.code || got.Message == "" || strings.Contains(got.Message, "made-up-token-99") {
			t.Errorf("%q: %+v", tc.text, got)
		}
	}
	if got := ExchangeFailed("http", 418); got.Message != "Remote MCP server returned HTTP 418" || got.Status != 502 {
		t.Errorf("http: %+v", got)
	}
}
