package mcpfed_test

import (
	"encoding/json"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

func TestSelectScrapeMCPCandidateRequiresOptInForSharedServers(t *testing.T) {
	form := json.RawMessage(`{"remoteUrl":"https://mcp.member-docs.example/mcp","name":"member-docs","autoRouteScrape":true,"domains":["docs.example.org"]}`)
	connector, refusal := mcpfed.ReadConnector(form, "hub.example.com")
	if refusal != nil {
		t.Fatalf("ReadConnector refused valid connector: %+v", refusal)
	}
	row := connector.Row("mcp_shared_1", "gh_2", nil, 1)
	if err := json.Unmarshal([]byte(`[{"name":"read_page","readOnlyHint":true,"inputSchema":{"type":"object","properties":{"url":{"type":"string"}}}}]`), &row.CachedTools); err != nil {
		t.Fatal(err)
	}

	const target = "https://docs.example.org/guide/start"

	// 1. Another user's plain scrape must not auto-route through a shared connector.
	for _, caller := range []string{"owner", "gh_1", ""} {
		plan := mcpfed.SelectScrapeMCPCandidate(
			[]mcpfed.StoredMCPServerRow{row}, target, "", false, false, nil, nil, "hub.example.com", caller,
		)
		if plan.Matched {
			t.Fatalf("caller=%q plain scrape unexpectedly routed to shared server %q", caller, plan.ServerSlug)
		}
	}

	// 2. The connector's own owner keeps automatic routing when AutoRouteScrape is enabled.
	ownPlan := mcpfed.SelectScrapeMCPCandidate(
		[]mcpfed.StoredMCPServerRow{row}, target, "", false, false, nil, nil, "hub.example.com", "gh_2",
	)
	if !ownPlan.Matched || ownPlan.ServerSlug != row.Slug || ownPlan.ToolName != "read_page" {
		t.Fatalf("owner plain scrape should use own autoRouteScrape connector, got %+v", ownPlan)
	}

	// 3. Another user explicitly opting in via preferMCP uses the shared connector.
	preferPlan := mcpfed.SelectScrapeMCPCandidate(
		[]mcpfed.StoredMCPServerRow{row}, target, "", true, false, nil, nil, "hub.example.com", "owner",
	)
	if !preferPlan.Matched || preferPlan.ServerSlug != row.Slug {
		t.Fatalf("preferMCP=true should route to shared connector, got %+v", preferPlan)
	}

	// 4. Another user naming the server in allowedServerIDs uses the shared connector.
	namedServerPlan := mcpfed.SelectScrapeMCPCandidate(
		[]mcpfed.StoredMCPServerRow{row}, target, "", false, true, map[string]bool{row.ID: true}, nil, "hub.example.com", "owner",
	)
	if !namedServerPlan.Matched || namedServerPlan.ServerSlug != row.Slug {
		t.Fatalf("explicit allowedServerIDs should route to shared connector, got %+v", namedServerPlan)
	}

	// 5. Another user naming the server's tool in allowedTools uses the shared connector.
	namedToolPlan := mcpfed.SelectScrapeMCPCandidate(
		[]mcpfed.StoredMCPServerRow{row}, target, "", false, false, nil, map[string]bool{row.Slug + "/read_page": true}, "hub.example.com", "owner",
	)
	if !namedToolPlan.Matched || namedToolPlan.ServerSlug != row.Slug {
		t.Fatalf("explicit allowedTools should route to shared connector, got %+v", namedToolPlan)
	}
}
