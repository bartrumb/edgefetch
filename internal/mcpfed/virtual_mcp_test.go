package mcpfed

import (
	"strings"
	"testing"
)

func TestListAndLookupVirtualMCPFacades(t *testing.T) {
	pub := ListVirtualMCPFacades()
	if len(pub) != 3 {
		t.Fatalf("expected exactly 3 public virtual MCP facades, got %d", len(pub))
	}

	expected := map[string]struct {
		mcpEndpoint string
		restBase    string
		roTools     []string
		writeTools  []string
	}{
		"strava": {
			mcpEndpoint: "https://www.strava.com/mcp",
			restBase:    "https://www.strava.com/api/v3",
			roTools:     []string{"get_athlete", "list_activities", "get_activity", "list_routes", "get_segment", "explore_segments"},
			writeTools:  []string{"create_activity", "update_activity"},
		},
		"trailforks": {
			mcpEndpoint: "https://www.trailforks.com/mcp",
			restBase:    "https://www.trailforks.com/api/1",
			roTools:     []string{"get_trail", "search_trails", "get_trail_reports", "list_routes"},
			writeTools:  []string{"submit_trail_report"},
		},
		"garmin-connect": {
			mcpEndpoint: "https://apis.garmin.com/mcp",
			restBase:    "https://apis.garmin.com/wellness-api/rest",
			roTools:     []string{"list_activities", "get_wellness_summary", "get_route"},
			writeTools:  []string{"upload_course"},
		},
	}

	seen := make(map[string]bool, len(pub))
	for _, f := range pub {
		seen[f.ServerID] = true
		want, ok := expected[f.ServerID]
		if !ok {
			t.Fatalf("unexpected public virtual MCP facade %q", f.ServerID)
		}
		if f.MCPEndpoint != want.mcpEndpoint || f.RESTBaseURL != want.restBase {
			t.Fatalf("%s endpoints mismatch: got (%q, %q), want (%q, %q)",
				f.ServerID, f.MCPEndpoint, f.RESTBaseURL, want.mcpEndpoint, want.restBase)
		}
		if strings.Join(f.ReadOnlyTools, ",") != strings.Join(want.roTools, ",") {
			t.Fatalf("%s readOnlyTools mismatch: got %v want %v", f.ServerID, f.ReadOnlyTools, want.roTools)
		}
		if strings.Join(f.WriteTools, ",") != strings.Join(want.writeTools, ",") {
			t.Fatalf("%s writeTools mismatch: got %v want %v", f.ServerID, f.WriteTools, want.writeTools)
		}
	}
	for id := range expected {
		if !seen[id] {
			t.Fatalf("missing expected public virtual MCP facade %q", id)
		}
	}

	// Mutating returned slice must not mutate internal catalog state.
	pub[0].ReadOnlyTools[0] = "mutated_tool"
	pubAgain := ListVirtualMCPFacades()
	if pubAgain[0].ReadOnlyTools[0] == "mutated_tool" {
		t.Fatal("ListVirtualMCPFacades must return deep-cloned specs")
	}

	// Lookup by slug, MCP endpoint, REST base, and domain.
	for _, probe := range []struct {
		input string
		want  string
	}{
		{"strava", "strava"},
		{"https://www.strava.com/mcp", "strava"},
		{"https://www.strava.com/api/v3", "strava"},
		{"https://www.strava.com/api/v3/athlete/activities", "strava"},
		{"trailforks", "trailforks"},
		{"https://www.trailforks.com/mcp", "trailforks"},
		{"https://www.trailforks.com/api/1", "trailforks"},
		{"garmin-connect", "garmin-connect"},
		{"https://apis.garmin.com/mcp", "garmin-connect"},
		{"https://apis.garmin.com/wellness-api/rest", "garmin-connect"},
		{"https://connect.garmin.com/modern/home", "garmin-connect"},
	} {
		got, ok := LookupVirtualMCPFacade(probe.input)
		if !ok || got.ServerID != probe.want {
			t.Fatalf("LookupVirtualMCPFacade(%q) = (%q, %v), want (%q, true)", probe.input, got.ServerID, ok, probe.want)
		}
	}

	// Closed APIs and empty inputs must never resolve.
	for _, miss := range []string{"", "linkedin", "https://www.linkedin.com/mcp", "indeed", "glassdoor", "zillow"} {
		if _, ok := LookupVirtualMCPFacade(miss); ok {
			t.Fatalf("LookupVirtualMCPFacade(%q) should not match", miss)
		}
	}
}

func TestVirtualMCPToolPolicy(t *testing.T) {
	// Read-only tools succeed without consent.
	for _, tc := range []struct {
		target string
		tool   string
	}{
		{"strava", "get_athlete"},
		{"https://www.strava.com/api/v3", "list_activities"},
		{"strava", "get_activity"},
		{"strava", "list_routes"},
		{"strava", "get_segment"},
		{"strava", "explore_segments"},
		{"trailforks", "get_trail"},
		{"https://www.trailforks.com/api/1", "search_trails"},
		{"trailforks", "get_trail_reports"},
		{"trailforks", "list_routes"},
		{"garmin-connect", "list_activities"},
		{"https://apis.garmin.com/wellness-api/rest", "get_wellness_summary"},
		{"garmin-connect", "get_route"},
	} {
		pol := EvaluateVirtualMCPToolPolicy(tc.target, tc.tool, nil, false)
		if !pol.Permitted || !pol.IsReadOnly {
			t.Fatalf("expected read-only virtual tool %s/%s permitted, got %+v", tc.target, tc.tool, pol)
		}
	}

	// Write tools MUST be blocked without explicit consent.
	for _, tc := range []struct {
		target string
		tool   string
	}{
		{"strava", "create_activity"},
		{"strava", "update_activity"},
		{"trailforks", "submit_trail_report"},
		{"garmin-connect", "upload_course"},
	} {
		blocked := EvaluateVirtualMCPToolPolicy(tc.target, tc.tool, nil, false)
		if blocked.Permitted || !blocked.RequiresWriteConsent || blocked.ErrorCode != "mcp_tool_not_permitted" {
			t.Fatalf("expected write tool %s/%s blocked without consent, got %+v", tc.target, tc.tool, blocked)
		}

		// Mismatched allowlist must also be blocked even if writeConsent=true.
		wrongConsent := EvaluateVirtualMCPToolPolicy(tc.target, tc.tool, map[string]bool{tc.target + "/other_tool": true}, true)
		if wrongConsent.Permitted || wrongConsent.ErrorCode != "mcp_tool_not_permitted" {
			t.Fatalf("expected mismatched consent for %s/%s blocked, got %+v", tc.target, tc.tool, wrongConsent)
		}

		// Explicit writeConsent=false vetoes even when exact allowlist is present.
		vetoed := EvaluateVirtualMCPToolPolicy(tc.target, tc.tool, map[string]bool{tc.target + "/" + tc.tool: true}, false)
		if vetoed.Permitted || vetoed.ErrorCode != "mcp_tool_not_permitted" {
			t.Fatalf("expected writeConsent=false to veto %s/%s, got %+v", tc.target, tc.tool, vetoed)
		}

		// Exact "<slug>/<tool>" consent + writeConsent=true permits the call.
		allowed := EvaluateVirtualMCPToolPolicy(tc.target, tc.tool, map[string]bool{tc.target + "/" + tc.tool: true}, true)
		if !allowed.Permitted || allowed.IsReadOnly {
			t.Fatalf("expected exact consent for %s/%s to permit call, got %+v", tc.target, tc.tool, allowed)
		}

		// Explicit writeConsent=true with empty allowlist MUST NOT bypass per-tool consent.
		consentFlag := EvaluateVirtualMCPToolPolicy(tc.target, tc.tool, nil, true)
		if consentFlag.Permitted || consentFlag.ErrorCode != "mcp_tool_not_permitted" {
			t.Fatalf("expected writeConsent=true with empty allowlist for %s/%s to be denied, got %+v", tc.target, tc.tool, consentFlag)
		}

		// EvaluateMCPToolPermission parity: empty allowlist + writeConsent=true denied even with destructiveHint=true.
		evalEmpty := EvaluateMCPToolPermission(tc.target, "", CachedMCPToolSchema{Name: tc.tool, DestructiveHint: boolPtr(true)}, nil, true)
		if evalEmpty.Permitted || evalEmpty.ErrorCode != "mcp_tool_not_permitted" {
			t.Fatalf("expected EvaluateMCPToolPermission empty allowlist + writeConsent=true for %s/%s to be denied, got %+v", tc.target, tc.tool, evalEmpty)
		}
	}

	// Unknown and unsafe tool identifiers must be rejected.
	if res := EvaluateVirtualMCPToolPolicy("strava", "nonexistent_tool", map[string]bool{"strava/nonexistent_tool": true}, true); res.Permitted {
		t.Fatalf("uncurated virtual tool must never be permitted: %+v", res)
	}
	if res := EvaluateVirtualMCPToolPolicy("strava", "__proto__", map[string]bool{"strava/__proto__": true}, true); res.Permitted || res.ErrorCode != "invalid_tool_identifier" {
		t.Fatalf("unsafe tool identifier must be rejected: %+v", res)
	}
}

func TestClosedAPIMCPRefusals(t *testing.T) {
	cases := []struct {
		slug      string
		name      string
		remoteURL string
		want      string
	}{
		{slug: "linkedin", want: "linkedin"},
		{remoteURL: "https://linkedin.com/mcp", want: "linkedin"},
		{remoteURL: "https://www.linkedin.com/mcp", want: "linkedin"},
		{remoteURL: "https://api.linkedin.com/v2/me", want: "linkedin"},
		{name: "LinkedIn Connector", want: "linkedin"},
		{slug: "indeed", want: "indeed"},
		{remoteURL: "https://indeed.com/mcp", want: "indeed"},
		{remoteURL: "https://employers.indeed.com/mcp", want: "indeed"},
		{slug: "glassdoor", want: "glassdoor"},
		{remoteURL: "https://glassdoor.com/mcp", want: "glassdoor"},
		{remoteURL: "https://www.glassdoor.com/mcp", want: "glassdoor"},
		{slug: "zillow", want: "zillow"},
		{remoteURL: "https://zillow.com/mcp", want: "zillow"},
		{remoteURL: "https://api.zillow.com/mcp", want: "zillow"},
	}

	for _, tc := range cases {
		res := CheckClosedAPIMCPTarget(tc.slug, tc.name, tc.remoteURL)
		if !res.Refused || res.Status != 403 || res.Error != "closed_api_refusal" || res.Target != tc.want {
			t.Fatalf("CheckClosedAPIMCPTarget(%q, %q, %q) = %+v, want refused=true status=403 target=%q",
				tc.slug, tc.name, tc.remoteURL, res, tc.want)
		}
		if res.Guidance != ClosedAPIRefusalGuidance {
			t.Fatalf("unexpected guidance: %q", res.Guidance)
		}
	}

	for _, allowed := range []struct {
		slug      string
		name      string
		remoteURL string
	}{
		{slug: "strava", name: "Strava", remoteURL: "https://www.strava.com/mcp"},
		{slug: "trailforks", name: "Trailforks", remoteURL: "https://www.trailforks.com/mcp"},
		{slug: "garmin-connect", name: "Garmin Connect", remoteURL: "https://apis.garmin.com/mcp"},
		{slug: "github", name: "GitHub", remoteURL: "https://api.githubcopilot.com/mcp/"},
	} {
		if res := CheckClosedAPIMCPTarget(allowed.slug, allowed.name, allowed.remoteURL); res.Refused {
			t.Fatalf("expected %+v not to be refused, got %+v", allowed, res)
		}
	}
}
