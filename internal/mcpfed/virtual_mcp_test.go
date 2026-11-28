package mcpfed

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

type stubDealerPortalProvider struct {
	id      string
	domains []string
}

func (s stubDealerPortalProvider) ProviderID() string { return s.id }
func (s stubDealerPortalProvider) Domains() []string  { return s.domains }
func (s stubDealerPortalProvider) Query(req DealerPortalQueryRequest) (DealerPortalQueryResponse, error) {
	return DealerPortalQueryResponse{
		Provider: s.id,
		OK:       true,
		Data: OrderedObject{
			{Key: "sku", Value: req.SKU},
			{Key: "operation", Value: req.Operation},
		},
	}, nil
}

func TestListAndLookupVirtualMCPFacadesPublicVsInternal(t *testing.T) {
	pub := ListVirtualMCPFacades(false)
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
		if f.InternalOnly || !f.ExposedPublicly {
			t.Fatalf("public facade %q must not be internalOnly or non-public: %+v", f.ServerID, f)
		}
		if IsInternalOnlyDealerPortalTarget(f.ServerID) {
			t.Fatalf("public list must never contain internal dealer target %q", f.ServerID)
		}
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
		for _, tool := range f.Tools {
			cached := tool.ToCachedToolSchema()
			if cached.ReadOnlyHint == nil || *cached.ReadOnlyHint != tool.ReadOnly {
				t.Fatalf("%s/%s cached schema ReadOnlyHint mismatch", f.ServerID, tool.Name)
			}
		}
	}
	for id := range expected {
		if !seen[id] {
			t.Fatalf("missing expected public virtual MCP facade %q", id)
		}
	}

	// Mutating returned slice must not mutate internal catalog state.
	pub[0].ReadOnlyTools[0] = "mutated_tool"
	pubAgain := ListVirtualMCPFacades(false)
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
		got, ok := LookupVirtualMCPFacade(probe.input, false)
		if !ok || got.ServerID != probe.want {
			t.Fatalf("LookupVirtualMCPFacade(%q, false) = (%q, %v), want (%q, true)", probe.input, got.ServerID, ok, probe.want)
		}
	}

	// Closed APIs and empty inputs must never resolve.
	for _, miss := range []string{"", "linkedin", "https://www.linkedin.com/mcp", "indeed", "glassdoor", "zillow"} {
		if _, ok := LookupVirtualMCPFacade(miss, false); ok {
			t.Fatalf("LookupVirtualMCPFacade(%q, false) should not match", miss)
		}
	}
}

func TestVirtualMCPToolPolicyAndRESTMappings(t *testing.T) {
	// Read-only tools succeed without consent.
	for _, tc := range []struct {
		target string
		tool   string
		method string
		path   string
	}{
		{"strava", "get_athlete", "GET", "/athlete"},
		{"https://www.strava.com/api/v3", "list_activities", "GET", "/athlete/activities"},
		{"strava", "get_activity", "GET", "/activities/{id}"},
		{"strava", "list_routes", "GET", "/athlete/routes"},
		{"strava", "get_segment", "GET", "/segments/{id}"},
		{"strava", "explore_segments", "GET", "/segments/explore"},
		{"trailforks", "get_trail", "GET", "/trail"},
		{"https://www.trailforks.com/api/1", "search_trails", "GET", "/trails"},
		{"trailforks", "get_trail_reports", "GET", "/reports"},
		{"trailforks", "list_routes", "GET", "/routes"},
		{"garmin-connect", "list_activities", "GET", "/activities"},
		{"https://apis.garmin.com/wellness-api/rest", "get_wellness_summary", "GET", "/dailies"},
		{"garmin-connect", "get_route", "GET", "/routes/{id}"},
	} {
		pol := EvaluateVirtualMCPToolPolicy(tc.target, tc.tool, nil, false, false)
		if !pol.Permitted || !pol.IsReadOnly {
			t.Fatalf("expected read-only virtual tool %s/%s permitted, got %+v", tc.target, tc.tool, pol)
		}
		mapping, ok := ResolveVirtualMCPRESTMapping(tc.target, tc.tool)
		if !ok || !mapping.Matched || mapping.Method != tc.method || mapping.Path != tc.path || !mapping.ReadOnly {
			t.Fatalf("ResolveVirtualMCPRESTMapping(%q, %q) = (%+v, %v), want method=%s path=%s",
				tc.target, tc.tool, mapping, ok, tc.method, tc.path)
		}
	}

	// Write tools MUST be blocked without explicit consent.
	for _, tc := range []struct {
		target string
		tool   string
		method string
		path   string
	}{
		{"strava", "create_activity", "POST", "/activities"},
		{"strava", "update_activity", "PUT", "/activities/{id}"},
		{"trailforks", "submit_trail_report", "POST", "/report"},
		{"garmin-connect", "upload_course", "POST", "/courses"},
	} {
		blocked := EvaluateVirtualMCPToolPolicy(tc.target, tc.tool, nil, false, false)
		if blocked.Permitted || !blocked.RequiresWriteConsent || blocked.ErrorCode != "mcp_tool_not_permitted" {
			t.Fatalf("expected write tool %s/%s blocked without consent, got %+v", tc.target, tc.tool, blocked)
		}

		// Mismatched allowlist must also be blocked even if writeConsent=true.
		wrongConsent := EvaluateVirtualMCPToolPolicy(tc.target, tc.tool, map[string]bool{tc.target + "/other_tool": true}, true, false)
		if wrongConsent.Permitted || wrongConsent.ErrorCode != "mcp_tool_not_permitted" {
			t.Fatalf("expected mismatched consent for %s/%s blocked, got %+v", tc.target, tc.tool, wrongConsent)
		}

		// Explicit writeConsent=false vetoes even when exact allowlist is present.
		vetoed := EvaluateVirtualMCPToolPolicy(tc.target, tc.tool, map[string]bool{tc.target + "/" + tc.tool: true}, false, false)
		if vetoed.Permitted || vetoed.ErrorCode != "mcp_tool_not_permitted" {
			t.Fatalf("expected writeConsent=false to veto %s/%s, got %+v", tc.target, tc.tool, vetoed)
		}

		// Exact "<slug>/<tool>" consent + writeConsent=true permits the call.
		allowed := EvaluateVirtualMCPToolPolicy(tc.target, tc.tool, map[string]bool{tc.target + "/" + tc.tool: true}, true, false)
		if !allowed.Permitted || allowed.IsReadOnly {
			t.Fatalf("expected exact consent for %s/%s to permit call, got %+v", tc.target, tc.tool, allowed)
		}

		// Explicit writeConsent=true with empty allowlist MUST NOT bypass per-tool consent.
		consentFlag := EvaluateVirtualMCPToolPolicy(tc.target, tc.tool, nil, true, false)
		if consentFlag.Permitted || consentFlag.ErrorCode != "mcp_tool_not_permitted" {
			t.Fatalf("expected writeConsent=true with empty allowlist for %s/%s to be denied, got %+v", tc.target, tc.tool, consentFlag)
		}

		// EvaluateMCPToolPermission parity: empty allowlist + writeConsent=true denied even with destructiveHint=true.
		evalEmpty := EvaluateMCPToolPermission(tc.target, "", CachedMCPToolSchema{Name: tc.tool, DestructiveHint: boolPtr(true)}, nil, true, false)
		if evalEmpty.Permitted || evalEmpty.ErrorCode != "mcp_tool_not_permitted" {
			t.Fatalf("expected EvaluateMCPToolPermission empty allowlist + writeConsent=true for %s/%s to be denied, got %+v", tc.target, tc.tool, evalEmpty)
		}

		mapping, ok := ResolveVirtualMCPRESTMapping(tc.target, tc.tool)
		if !ok || mapping.Method != tc.method || mapping.Path != tc.path || mapping.ReadOnly {
			t.Fatalf("ResolveVirtualMCPRESTMapping(%q, %q) = (%+v, %v), want write method=%s path=%s",
				tc.target, tc.tool, mapping, ok, tc.method, tc.path)
		}
	}

	// Unknown and unsafe tool identifiers must be rejected.
	if res := EvaluateVirtualMCPToolPolicy("strava", "nonexistent_tool", map[string]bool{"strava/nonexistent_tool": true}, true, false); res.Permitted {
		t.Fatalf("uncurated virtual tool must never be permitted: %+v", res)
	}
	if res := EvaluateVirtualMCPToolPolicy("strava", "__proto__", map[string]bool{"strava/__proto__": true}, true, false); res.Permitted || res.ErrorCode != "invalid_tool_identifier" {
		t.Fatalf("unsafe tool identifier must be rejected: %+v", res)
	}
	if _, ok := ResolveVirtualMCPRESTMapping("dealer-portal-internal", "lookup_sku"); ok {
		t.Fatal("ResolveVirtualMCPRESTMapping must never expose internal dealer portal")
	}
}

func TestInternalDealerPortalHookNeverExposedPublicly(t *testing.T) {
	internalTargets := []string{
		"dealer-portal-internal",
		"qbp",
		"jbi",
		"hlc",
		"qbp.com",
		"b2b.qbp.com",
		"https://b2b.qbp.com/api/inventory",
		"jbi.bike",
		"https://www.jbi.bike/catalog",
		"hlc.bike",
		"https://hlc.bike/portal",
		"query qbp sku CR1234",
	}
	for _, target := range internalTargets {
		if !IsInternalOnlyDealerPortalTarget(target) {
			t.Fatalf("expected IsInternalOnlyDealerPortalTarget(%q) == true", target)
		}
		if _, ok := LookupVirtualMCPFacade(target, false); ok {
			t.Fatalf("LookupVirtualMCPFacade(%q, false) MUST NOT expose internal dealer portal", target)
		}
		pol := EvaluateVirtualMCPToolPolicy(target, "lookup_sku", nil, false, false)
		if pol.Permitted || !pol.InternalOnlyBlocked {
			t.Fatalf("public policy check for %q must block internal-only target, got %+v", target, pol)
		}
	}

	for _, publicTarget := range []string{"strava", "trailforks", "garmin-connect", "https://www.strava.com/mcp", "github"} {
		if IsInternalOnlyDealerPortalTarget(publicTarget) {
			t.Fatalf("public target %q must not match IsInternalOnlyDealerPortalTarget", publicTarget)
		}
	}

	// Internal lookup with includeInternal=true succeeds, while public list never includes it.
	if withInternal := ListVirtualMCPFacades(true); len(withInternal) != 4 {
		t.Fatalf("expected 4 facades when includeInternal=true, got %d", len(withInternal))
	}
	internalSpec, ok := LookupVirtualMCPFacade("dealer-portal-internal", true)
	if !ok || internalSpec.ServerID != "dealer-portal-internal" || !internalSpec.InternalOnly || internalSpec.ExposedPublicly {
		t.Fatalf("unexpected internal spec: (%+v, %v)", internalSpec, ok)
	}

	// Register/lookup/unregister internal DealerPortalProvider safely under concurrency.
	for _, pid := range []string{"qbp", "jbi", "hlc"} {
		UnregisterInternalDealerPortalProvider(pid)
	}
	if err := RegisterInternalDealerPortalProvider(nil); err == nil {
		t.Fatal("expected nil DealerPortalProvider to fail registration")
	}
	if err := RegisterInternalDealerPortalProvider(stubDealerPortalProvider{id: "invalid__id"}); err == nil {
		t.Fatal("expected invalid provider ID to fail registration")
	}

	providers := []stubDealerPortalProvider{
		{id: "qbp", domains: []string{"qbp.com", "b2b.qbp.com"}},
		{id: "jbi", domains: []string{"jbi.bike"}},
		{id: "hlc", domains: []string{"hlc.bike"}},
	}
	for _, p := range providers {
		if err := RegisterInternalDealerPortalProvider(p); err != nil {
			t.Fatalf("RegisterInternalDealerPortalProvider(%q): %v", p.id, err)
		}
		defer UnregisterInternalDealerPortalProvider(p.id)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			p, found := LookupInternalDealerPortalProvider("https://b2b.qbp.com/orders")
			if !found || p.ProviderID() != "qbp" {
				t.Errorf("goroutine %d failed to lookup qbp provider", idx)
				return
			}
			resp, err := p.Query(DealerPortalQueryRequest{
				Provider:  "qbp",
				Operation: "lookup_sku",
				SKU:       fmt.Sprintf("SKU-%d", idx),
			})
			if err != nil || !resp.OK || resp.Provider != "qbp" {
				t.Errorf("goroutine %d query failed: resp=%+v err=%v", idx, resp, err)
			}
		}(i)
	}
	wg.Wait()

	if p, ok := LookupInternalDealerPortalProvider("jbi.bike"); !ok || p.ProviderID() != "jbi" {
		t.Fatalf("expected jbi lookup by domain, got (%v, %v)", p, ok)
	}
	if p, ok := LookupInternalDealerPortalProvider("hlc"); !ok || p.ProviderID() != "hlc" {
		t.Fatalf("expected hlc lookup by ID, got (%v, %v)", p, ok)
	}

	// Registering internal providers must STILL keep ListVirtualMCPFacades(false) free of internal targets.
	for _, f := range ListVirtualMCPFacades(false) {
		if IsInternalOnlyDealerPortalTarget(f.ServerID) {
			t.Fatalf("public facade list leaked internal target %q", f.ServerID)
		}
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
