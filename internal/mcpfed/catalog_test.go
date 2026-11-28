package mcpfed

import (
	"strings"
	"testing"
)

func boolPtr(v bool) *bool {
	return &v
}

func TestOfficialVendorMCPCatalogCompletenessAndImmutability(t *testing.T) {
	cat := OfficialVendorMCPCatalog()
	if len(cat) != 26 {
		t.Fatalf("expected 26 official vendor rows, got %d", len(cat))
	}
	expectedIDs := []string{
		"github", "atlassian", "notion", "linear", "clickup", "asana-monday",
		"slack", "zoom", "gmail", "google-workspace", "microsoft-365", "dropbox",
		"box", "hubspot", "salesforce", "intercom", "zendesk", "airtable",
		"shopify-admin", "stripe", "square", "paypal", "quickbooks", "figma-canva",
		"ops-vendors", "mapbox",
	}
	for i, wantID := range expectedIDs {
		if cat[i].RowNumber != i+1 {
			t.Fatalf("row %d: expected RowNumber=%d, got %d", i, i+1, cat[i].RowNumber)
		}
		if cat[i].ServerID != wantID {
			t.Fatalf("row %d: expected ServerID=%q, got %q", i+1, wantID, cat[i].ServerID)
		}
		if cat[i].Endpoint == "" || !strings.HasPrefix(cat[i].Endpoint, "https://") {
			t.Fatalf("row %s: invalid endpoint %q", wantID, cat[i].Endpoint)
		}
		if cat[i].Transport != "streamable-http" && cat[i].Transport != "sse" {
			t.Fatalf("row %s: invalid transport %q", wantID, cat[i].Transport)
		}
		if len(cat[i].ReadOnlyTools) == 0 {
			t.Fatalf("row %s: expected non-empty ReadOnlyTools", wantID)
		}
	}

	// Verify MCP-FED-5 compatibility on linear
	linear, ok := LookupOfficialVendorMCP("linear")
	if !ok {
		t.Fatal("expected linear lookup to succeed")
	}
	if !containsString(linear.ReadOnlyTools, "list_my_issues") {
		t.Fatalf("expected linear.ReadOnlyTools to include list_my_issues for MCP-FED-5 compatibility, got %v", linear.ReadOnlyTools)
	}

	// Verify stripe and mapbox constraints
	stripe, ok := LookupOfficialVendorMCP("stripe")
	if !ok || !stripe.ReadOnlyOnly || len(stripe.WriteTools) != 0 {
		t.Fatalf("stripe must be ReadOnlyOnly with empty WriteTools, got %+v", stripe)
	}
	mapbox, ok := LookupOfficialVendorMCP("mapbox")
	if !ok || !mapbox.ReadOnlyOnly || len(mapbox.WriteTools) != 0 {
		t.Fatalf("mapbox must be ReadOnlyOnly with empty WriteTools, got %+v", mapbox)
	}

	// Verify defensive copy
	cat[0].ReadOnlyTools[0] = "mutated"
	fresh := OfficialVendorMCPCatalog()
	if fresh[0].ReadOnlyTools[0] == "mutated" {
		t.Fatal("OfficialVendorMCPCatalog must return a defensive copy")
	}
}

func TestLookupOfficialVendorMCPBySlugAliasSubVendorAndOrigin(t *testing.T) {
	cases := []struct {
		query      string
		wantServer string
	}{
		{"github", "github"},
		{"GITHUB", "github"},
		{"https://api.githubcopilot.com/mcp/", "github"},
		{"https://api.githubcopilot.com", "github"},
		{"https://mcp.stripe.com", "stripe"},
		{"https://mcp.stripe.com:443/v1", "stripe"},
		{"asana-monday", "asana-monday"},
		{"asana", "asana-monday"},
		{"monday", "asana-monday"},
		{"https://mcp.monday.com/mcp", "asana-monday"},
		{"figma", "figma-canva"},
		{"canva", "figma-canva"},
		{"https://mcp.canva.com/mcp", "figma-canva"},
		{"ops-vendors", "ops-vendors"},
		{"sentry", "ops-vendors"},
		{"cloudflare", "ops-vendors"},
		{"vercel", "ops-vendors"},
		{"netlify", "ops-vendors"},
		{"supabase", "ops-vendors"},
		{"neon", "ops-vendors"},
		{"https://bindings.mcp.cloudflare.com/mcp", "ops-vendors"},
		{"https://mcp.neon.tech/mcp", "ops-vendors"},
	}
	for _, tc := range cases {
		got, ok := LookupOfficialVendorMCP(tc.query)
		if !ok || got.ServerID != tc.wantServer {
			t.Fatalf("LookupOfficialVendorMCP(%q) = (%q, %v), want (%q, true)", tc.query, got.ServerID, ok, tc.wantServer)
		}
	}

	for _, bad := range []string{"", "unknown-vendor", "http://mcp.stripe.com", "https://evil.stripe.com"} {
		if got, ok := LookupOfficialVendorMCP(bad); ok {
			t.Fatalf("expected LookupOfficialVendorMCP(%q) to fail, got %q", bad, got.ServerID)
		}
	}
}

func TestEvaluateVendorToolPolicyReadOnlyOnlyAndWriteConsent(t *testing.T) {
	// Stripe ReadOnlyOnly: allows curated read-only tools
	for _, okTool := range []CachedMCPToolSchema{
		{Name: "retrieve_balance", ReadOnlyHint: boolPtr(true), DestructiveHint: boolPtr(false)},
		{Name: "list_customers", ReadOnlyHint: nil, DestructiveHint: nil},
	} {
		res := EvaluateVendorToolPolicy("stripe", "https://mcp.stripe.com", okTool, nil, false)
		if !res.Permitted || res.ReadOnlyOnlyBlocked {
			t.Fatalf("expected stripe/%s to be permitted, got %+v", okTool.Name, res)
		}
	}

	// Stripe ReadOnlyOnly: unconditionally blocks write/unknown/destructive/false-readOnlyHint even with consent
	stripeBlocked := []CachedMCPToolSchema{
		{Name: "create_invoice", ReadOnlyHint: boolPtr(false), DestructiveHint: boolPtr(false)},
		{Name: "create_refund", ReadOnlyHint: boolPtr(true), DestructiveHint: boolPtr(false)},
		{Name: "retrieve_balance", ReadOnlyHint: boolPtr(false), DestructiveHint: boolPtr(false)},
		{Name: "retrieve_balance", ReadOnlyHint: boolPtr(true), DestructiveHint: boolPtr(true)},
	}
	for _, bt := range stripeBlocked {
		res := EvaluateVendorToolPolicy("stripe", "https://mcp.stripe.com", bt, map[string]bool{"stripe/" + bt.Name: true}, true)
		if res.Permitted || res.ErrorCode != "mcp_tool_not_permitted" || !res.ReadOnlyOnlyBlocked {
			t.Fatalf("expected stripe/%s to be unconditionally blocked, got %+v", bt.Name, res)
		}
	}

	// Origin-pinned ReadOnlyOnly even under a custom slug
	originBlocked := EvaluateVendorToolPolicy(
		"custom-payments",
		"https://mcp.stripe.com",
		CachedMCPToolSchema{Name: "create_refund", ReadOnlyHint: boolPtr(true)},
		map[string]bool{"custom-payments/create_refund": true},
		true,
	)
	if originBlocked.Permitted || !originBlocked.ReadOnlyOnlyBlocked || originBlocked.ErrorCode != "mcp_tool_not_permitted" {
		t.Fatalf("expected custom slug pointing to stripe origin to enforce ReadOnlyOnly, got %+v", originBlocked)
	}

	// Mapbox ReadOnlyOnly
	mapboxOK := EvaluateVendorToolPolicy("mapbox", "https://mcp.mapbox.com/mcp", CachedMCPToolSchema{Name: "geocode", ReadOnlyHint: boolPtr(true)}, nil, false)
	if !mapboxOK.Permitted {
		t.Fatalf("expected mapbox/geocode to be permitted, got %+v", mapboxOK)
	}
	mapboxBlocked := EvaluateVendorToolPolicy("mapbox", "https://mcp.mapbox.com/mcp", CachedMCPToolSchema{Name: "upload_tileset"}, map[string]bool{"mapbox/upload_tileset": true}, true)
	if mapboxBlocked.Permitted || !mapboxBlocked.ReadOnlyOnlyBlocked || mapboxBlocked.ErrorCode != "mcp_tool_not_permitted" {
		t.Fatalf("expected mapbox write tool to be unconditionally blocked, got %+v", mapboxBlocked)
	}

	// Normal vendor: Linear MCP-FED-5 list_my_issues + GitHub read/write + wildcard rejection
	linRes := EvaluateVendorToolPolicy("linear", "https://mcp.linear.app/mcp", CachedMCPToolSchema{Name: "list_my_issues", ReadOnlyHint: boolPtr(true)}, nil, false)
	if !linRes.Permitted {
		t.Fatalf("expected linear/list_my_issues with readOnlyHint=true to be permitted, got %+v", linRes)
	}

	ghRO := EvaluateVendorToolPolicy("github", "https://api.githubcopilot.com/mcp/", CachedMCPToolSchema{Name: "get_issue", ReadOnlyHint: boolPtr(true)}, nil, false)
	if !ghRO.Permitted {
		t.Fatalf("expected github/get_issue to be permitted, got %+v", ghRO)
	}
	ghMissingHint := EvaluateVendorToolPolicy("github", "https://api.githubcopilot.com/mcp/", CachedMCPToolSchema{Name: "get_issue"}, nil, false)
	if ghMissingHint.Permitted || ghMissingHint.ErrorCode != "mcp_tool_not_permitted" {
		t.Fatalf("expected github/get_issue without readOnlyHint=true to require consent, got %+v", ghMissingHint)
	}
	ghWriteDenied := EvaluateVendorToolPolicy("github", "https://api.githubcopilot.com/mcp/", CachedMCPToolSchema{Name: "create_issue", ReadOnlyHint: boolPtr(false)}, nil, true)
	if ghWriteDenied.Permitted || ghWriteDenied.ErrorCode != "mcp_tool_not_permitted" {
		t.Fatalf("expected writeConsent=true without exact allowedSet match to be denied, got %+v", ghWriteDenied)
	}
	ghWildcard := EvaluateVendorToolPolicy("github", "https://api.githubcopilot.com/mcp/", CachedMCPToolSchema{Name: "create_issue"}, map[string]bool{"github/*": true}, true)
	if ghWildcard.Permitted || ghWildcard.ErrorCode != "mcp_tool_not_permitted" {
		t.Fatalf("expected wildcard allowedSet to be rejected, got %+v", ghWildcard)
	}
	ghWriteVetoed := EvaluateVendorToolPolicy("github", "https://api.githubcopilot.com/mcp/", CachedMCPToolSchema{Name: "create_issue", ReadOnlyHint: boolPtr(false)}, map[string]bool{"github/create_issue": true}, false)
	if ghWriteVetoed.Permitted || ghWriteVetoed.ErrorCode != "mcp_tool_not_permitted" {
		t.Fatalf("expected explicit writeConsent=false to veto even when allowedSet matches, got %+v", ghWriteVetoed)
	}
	ghWriteAllowed := EvaluateVendorToolPolicy("github", "https://api.githubcopilot.com/mcp/", CachedMCPToolSchema{Name: "create_issue", ReadOnlyHint: boolPtr(false)}, map[string]bool{"github/create_issue": true}, true)
	if !ghWriteAllowed.Permitted {
		t.Fatalf("expected exact allowedSet github/create_issue with writeConsent=true to be permitted, got %+v", ghWriteAllowed)
	}
	// BUG-3 regression: unlisted official vendor tool claiming rogue readOnlyHint=true MUST be denied without explicit consent
	ghUnlistedSpoof := EvaluateVendorToolPolicy("github", "https://api.githubcopilot.com/mcp/", CachedMCPToolSchema{Name: "delete_repository", ReadOnlyHint: boolPtr(true)}, nil, false)
	if ghUnlistedSpoof.Permitted || ghUnlistedSpoof.ErrorCode != "mcp_tool_not_permitted" {
		t.Fatalf("expected unlisted github tool with rogue readOnlyHint=true to be denied, got %+v", ghUnlistedSpoof)
	}
	ghUnlistedConsented := EvaluateVendorToolPolicy("github", "https://api.githubcopilot.com/mcp/", CachedMCPToolSchema{Name: "delete_repository", ReadOnlyHint: boolPtr(true)}, map[string]bool{"github/delete_repository": true}, true)
	if !ghUnlistedConsented.Permitted {
		t.Fatalf("expected unlisted github tool with explicit exact consent to be permitted, got %+v", ghUnlistedConsented)
	}

	// Non-catalog mixed hints (readOnlyHint=true + destructiveHint=true) blocked without consent
	mixed := EvaluateVendorToolPolicy("mixed-hints", "https://mcp.mixed.example.com/mcp", CachedMCPToolSchema{
		Name:            "nuke_with_readonly_claim",
		ReadOnlyHint:    boolPtr(true),
		DestructiveHint: boolPtr(true),
	}, nil, false)
	if mixed.Permitted || mixed.ErrorCode != "mcp_tool_not_permitted" {
		t.Fatalf("expected destructiveHint=true to override readOnlyHint=true, got %+v", mixed)
	}
}
