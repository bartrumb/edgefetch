package hub

import (
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

func TestServersForPageKeepsOnlyTheServersACallIsLimitedTo(t *testing.T) {
	run := &agentRunMCP{servers: []mcpfed.StoredMCPServerRow{{ID: "mcp_a"}, {ID: "mcp_b"}}}
	if got := run.serversForPage(nil); len(got) != 2 {
		t.Fatalf("no limit: %v", got)
	}
	if got := run.serversForPage(&[]string{"mcp_b", "mcp_other"}); len(got) != 1 || !got["mcp_b"] {
		t.Fatalf("limited to mcp_b: %v", got)
	}
	// An empty limit means that no server may read the page, not that all may.
	if got := run.serversForPage(&[]string{}); len(got) != 0 {
		t.Fatalf("empty limit: %v", got)
	}
	var none *agentRunMCP
	if got := none.serversForPage(nil); len(got) != 0 {
		t.Fatalf("run without servers: %v", got)
	}
}
