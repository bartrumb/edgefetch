package mcpfed

import (
	"fmt"
	"net/url"
	"strings"
)

const (
	// ClosedAPIRefusalGuidance is the standard remediation message for closed-API MCP refusals.
	ClosedAPIRefusalGuidance = "Use the official API or user-authorized MCP; Virtual OAuth MCP and cookie-based access are prohibited."
)

var (
	closedAPITargetTokenRe = newLazyRegexp(`(?i)(?:^|[^a-z0-9])(linkedin|indeed|glassdoor|zillow)(?:$|[^a-z0-9])`)
)

// VirtualMCPToolSpec describes a curated tool exposed by a Virtual OAuth MCP facade.
type VirtualMCPToolSpec struct {
	Name        string        `json:"name"`
	Title       string        `json:"title,omitempty"`
	Description string        `json:"description,omitempty"`
	ReadOnly    bool          `json:"readOnly"`
	Destructive bool          `json:"destructive,omitempty"`
	InputSchema OrderedObject `json:"inputSchema"`
}

// VirtualMCPFacadeSpec describes a Virtual OAuth MCP facade.
type VirtualMCPFacadeSpec struct {
	ServerID          string               `json:"serverId"`
	DisplayName       string               `json:"displayName"`
	Kind              string               `json:"kind"`
	MCPEndpoint       string               `json:"mcpEndpoint,omitempty"`
	RESTBaseURL       string               `json:"restBaseUrl,omitempty"`
	Transport         string               `json:"transport,omitempty"`
	AuthMethod        string               `json:"authMethod"`
	OAuthAuthorizeURL string               `json:"oauthAuthorizeUrl,omitempty"`
	OAuthTokenURL     string               `json:"oauthTokenUrl,omitempty"`
	Domains           []string             `json:"domains"`
	BridgeAdapter     string               `json:"bridgeAdapter,omitempty"`
	ReadOnlyTools     []string             `json:"readOnlyTools"`
	WriteTools        []string             `json:"writeTools"`
	Tools             []VirtualMCPToolSpec `json:"tools"`
}

// VirtualMCPToolPolicyResult captures tool-level allowlist and write-consent evaluation for a Virtual MCP facade.
type VirtualMCPToolPolicyResult struct {
	Permitted            bool   `json:"permitted"`
	FacadeSlug           string `json:"facadeSlug,omitempty"`
	ToolName             string `json:"toolName,omitempty"`
	IsReadOnly           bool   `json:"isReadOnly"`
	RequiresWriteConsent bool   `json:"requiresWriteConsent"`
	ErrorCode            string `json:"errorCode,omitempty"`
	Reason               string `json:"reason,omitempty"`
}

// ClosedAPIRefusalResult captures explicit closed-API refusals for Virtual OAuth MCPs and federation.
type ClosedAPIRefusalResult struct {
	Refused  bool   `json:"refused"`
	Status   int    `json:"status,omitempty"`
	Error    string `json:"error,omitempty"`
	Target   string `json:"target,omitempty"`
	Guidance string `json:"guidance,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// CheckClosedAPIMCPTarget enforces explicit refusals for closed-API targets
// (`linkedin`, `indeed`, `glassdoor`, `zillow`).
func CheckClosedAPIMCPTarget(slug, name, remoteURL string) ClosedAPIRefusalResult {
	if target := matchClosedAPIHost(remoteURL); target != "" {
		return newClosedAPIRefusal(target)
	}
	for _, candidate := range []string{slug, name} {
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "" {
			continue
		}
		if target := matchClosedAPIHost(trimmed); target != "" {
			return newClosedAPIRefusal(target)
		}
		if m := closedAPITargetTokenRe.FindStringSubmatch(strings.ToLower(trimmed)); len(m) == 2 {
			return newClosedAPIRefusal(strings.ToLower(m[1]))
		}
	}
	return ClosedAPIRefusalResult{Refused: false}
}

func newClosedAPIRefusal(target string) ClosedAPIRefusalResult {
	return ClosedAPIRefusalResult{
		Refused:  true,
		Status:   403,
		Error:    "closed_api_refusal",
		Target:   target,
		Guidance: ClosedAPIRefusalGuidance,
		Reason:   fmt.Sprintf("Closed API / anti-scraping target %q: Virtual OAuth MCP and cookie-based access are prohibited.", target),
	}
}

func matchClosedAPIHost(raw string) string {
	host := extractNormalizedHostname(raw)
	if host == "" {
		return ""
	}
	switch {
	case host == "linkedin.com" || strings.HasSuffix(host, ".linkedin.com") ||
		host == "lnkd.in" || strings.HasSuffix(host, ".lnkd.in"):
		return "linkedin"
	case host == "indeed.com" || strings.HasSuffix(host, ".indeed.com"):
		return "indeed"
	case host == "glassdoor.com" || strings.HasSuffix(host, ".glassdoor.com") ||
		host == "glassdoor.co.uk" || strings.HasSuffix(host, ".glassdoor.co.uk") ||
		host == "glassdoor.ca" || strings.HasSuffix(host, ".glassdoor.ca") ||
		host == "glassdoor.de" || strings.HasSuffix(host, ".glassdoor.de") ||
		host == "glassdoor.fr" || strings.HasSuffix(host, ".glassdoor.fr") ||
		host == "glassdoor.in" || strings.HasSuffix(host, ".glassdoor.in") ||
		host == "glassdoor.com.au" || strings.HasSuffix(host, ".glassdoor.com.au"):
		return "glassdoor"
	case host == "zillow.com" || strings.HasSuffix(host, ".zillow.com") ||
		host == "zillowgroup.com" || strings.HasSuffix(host, ".zillowgroup.com"):
		return "zillow"
	default:
		return ""
	}
}

func extractNormalizedHostname(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return ""
	}
	candidate := trimmed
	if !strings.Contains(candidate, "://") {
		if !strings.Contains(candidate, ".") {
			return ""
		}
		candidate = "https://" + candidate
	}
	u, err := url.Parse(candidate)
	if err != nil {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	return host
}

func makeObjectSchema(props OrderedObject, required ...string) OrderedObject {
	if props == nil {
		props = OrderedObject{}
	}
	schema := OrderedObject{
		{Key: "type", Value: "object"},
		{Key: "properties", Value: props},
	}
	if len(required) > 0 {
		reqAny := make([]any, len(required))
		for i, r := range required {
			reqAny[i] = r
		}
		schema = append(schema, OrderedEntry{Key: "required", Value: reqAny})
	}
	return schema
}

func makeStringProp(desc string) OrderedObject {
	return OrderedObject{
		{Key: "type", Value: "string"},
		{Key: "description", Value: desc},
	}
}

func makeIntegerProp(desc string) OrderedObject {
	return OrderedObject{
		{Key: "type", Value: "integer"},
		{Key: "description", Value: desc},
	}
}

func makeNumberProp(desc string) OrderedObject {
	return OrderedObject{
		{Key: "type", Value: "number"},
		{Key: "description", Value: desc},
	}
}

func cloneOrderedObject(src OrderedObject) OrderedObject {
	if src == nil {
		return OrderedObject{}
	}
	out := make(OrderedObject, len(src))
	for i, entry := range src {
		out[i] = OrderedEntry{
			Key:   entry.Key,
			Value: cloneOrderedValue(entry.Value),
		}
	}
	return out
}

func cloneOrderedValue(v any) any {
	switch x := v.(type) {
	case OrderedObject:
		return cloneOrderedObject(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = cloneOrderedValue(item)
		}
		return out
	case []string:
		return append([]string{}, x...)
	default:
		return x
	}
}

func cloneVirtualMCPFacadeSpec(spec VirtualMCPFacadeSpec) VirtualMCPFacadeSpec {
	out := spec
	out.Domains = append([]string{}, spec.Domains...)
	out.ReadOnlyTools = append([]string{}, spec.ReadOnlyTools...)
	out.WriteTools = append([]string{}, spec.WriteTools...)
	out.Tools = make([]VirtualMCPToolSpec, len(spec.Tools))
	for i, t := range spec.Tools {
		out.Tools[i] = t
		out.Tools[i].InputSchema = cloneOrderedObject(t.InputSchema)
	}
	return out
}

var publicVirtualMCPFacades = []VirtualMCPFacadeSpec{
	{
		ServerID:          "strava",
		DisplayName:       "Strava Virtual OAuth MCP",
		Kind:              "virtual_oauth_mcp",
		MCPEndpoint:       "https://www.strava.com/mcp",
		RESTBaseURL:       "https://www.strava.com/api/v3",
		Transport:         "streamable-http",
		AuthMethod:        "OAuth 2.1 (VAULT_MASTER_KEY)",
		OAuthAuthorizeURL: "https://www.strava.com/oauth/authorize",
		OAuthTokenURL:     "https://www.strava.com/oauth/token",
		Domains:           []string{"strava.com", "www.strava.com"},
		BridgeAdapter:     "strava-segments",
		ReadOnlyTools:     []string{"get_athlete", "list_activities", "get_activity", "list_routes", "get_segment", "explore_segments"},
		WriteTools:        []string{"create_activity", "update_activity"},
		Tools: []VirtualMCPToolSpec{
			{
				Name:        "get_athlete",
				Title:       "Get Strava Athlete",
				Description: "Get authenticated Strava athlete profile",
				ReadOnly:    true,
				InputSchema: makeObjectSchema(OrderedObject{}),
			},
			{
				Name:        "list_activities",
				Title:       "List Strava Activities",
				Description: "List authenticated athlete activities",
				ReadOnly:    true,
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "before", Value: makeIntegerProp("Epoch timestamp filter before")},
					{Key: "after", Value: makeIntegerProp("Epoch timestamp filter after")},
					{Key: "page", Value: makeIntegerProp("Page number")},
					{Key: "per_page", Value: makeIntegerProp("Number of items per page")},
				}),
			},
			{
				Name:        "get_activity",
				Title:       "Get Strava Activity",
				Description: "Get detailed Strava activity by ID or URL",
				ReadOnly:    true,
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "id", Value: makeStringProp("Strava activity ID")},
					{Key: "url", Value: makeStringProp("Target resource URL")},
				}),
			},
			{
				Name:        "list_routes",
				Title:       "List Strava Routes",
				Description: "List authenticated athlete saved routes",
				ReadOnly:    true,
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "page", Value: makeIntegerProp("Page number")},
					{Key: "per_page", Value: makeIntegerProp("Number of items per page")},
				}),
			},
			{
				Name:        "get_segment",
				Title:       "Get Strava Segment",
				Description: "Get Strava segment details and metadata",
				ReadOnly:    true,
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "id", Value: makeStringProp("Strava segment ID")},
					{Key: "url", Value: makeStringProp("Target resource URL")},
				}),
			},
			{
				Name:        "explore_segments",
				Title:       "Explore Strava Segments",
				Description: "Explore Strava segments within geographic bounds",
				ReadOnly:    true,
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "bounds", Value: makeStringProp("Bounding box: south,west,north,east")},
					{Key: "activity_type", Value: makeStringProp("running or riding")},
				}, "bounds"),
			},
			{
				Name:        "create_activity",
				Title:       "Create Strava Activity",
				Description: "Create a manual Strava activity (requires explicit write consent)",
				ReadOnly:    false,
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "name", Value: makeStringProp("Activity name")},
					{Key: "sport_type", Value: makeStringProp("Sport type, e.g. Ride or Run")},
					{Key: "start_date_local", Value: makeStringProp("ISO 8601 local start timestamp")},
					{Key: "elapsed_time", Value: makeIntegerProp("Elapsed time in seconds")},
				}, "name", "sport_type", "start_date_local", "elapsed_time"),
			},
			{
				Name:        "update_activity",
				Title:       "Update Strava Activity",
				Description: "Update Strava activity metadata (requires explicit write consent)",
				ReadOnly:    false,
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "id", Value: makeStringProp("Strava activity ID")},
					{Key: "name", Value: makeStringProp("Updated activity name")},
					{Key: "description", Value: makeStringProp("Updated activity description")},
				}, "id"),
			},
		},
	},
	{
		ServerID:        "trailforks",
		DisplayName:     "Trailforks Virtual OAuth MCP",
		Kind:            "virtual_oauth_mcp",
		MCPEndpoint:     "https://www.trailforks.com/mcp",
		RESTBaseURL:     "https://www.trailforks.com/api/1",
		Transport:       "streamable-http",
		AuthMethod:      "OAuth / API key (VAULT_MASTER_KEY)",
		Domains:         []string{"trailforks.com", "www.trailforks.com"},
		BridgeAdapter:   "trailforks-mtb-project",
		ReadOnlyTools:   []string{"get_trail", "search_trails", "get_trail_reports", "list_routes"},
		WriteTools:      []string{"submit_trail_report"},
		Tools: []VirtualMCPToolSpec{
			{
				Name:        "get_trail",
				Title:       "Get Trailforks Trail",
				Description: "Get Trailforks trail status, difficulty, and condition",
				ReadOnly:    true,
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "id", Value: makeStringProp("Trailforks trail ID")},
					{Key: "url", Value: makeStringProp("Target resource URL")},
				}),
			},
			{
				Name:        "search_trails",
				Title:       "Search Trailforks Trails",
				Description: "Search Trailforks trails by query or region",
				ReadOnly:    true,
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "q", Value: makeStringProp("Search query")},
					{Key: "region", Value: makeStringProp("Region identifier")},
					{Key: "page", Value: makeIntegerProp("Page number")},
				}),
			},
			{
				Name:        "get_trail_reports",
				Title:       "Get Trailforks Reports",
				Description: "Get recent trail condition reports",
				ReadOnly:    true,
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "trailid", Value: makeStringProp("Trailforks trail ID")},
					{Key: "rows", Value: makeIntegerProp("Maximum number of reports")},
				}),
			},
			{
				Name:        "list_routes",
				Title:       "List Trailforks Routes",
				Description: "List curated Trailforks routes by region",
				ReadOnly:    true,
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "region", Value: makeStringProp("Region identifier")},
					{Key: "page", Value: makeIntegerProp("Page number")},
				}),
			},
			{
				Name:        "submit_trail_report",
				Title:       "Submit Trailforks Report",
				Description: "Submit a new trail condition report (requires explicit write consent)",
				ReadOnly:    false,
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "trailid", Value: makeStringProp("Trailforks trail ID")},
					{Key: "status", Value: makeIntegerProp("Trail status code")},
					{Key: "condition", Value: makeIntegerProp("Trail condition code")},
					{Key: "description", Value: makeStringProp("Condition report summary")},
				}, "trailid", "description"),
			},
		},
	},
	{
		ServerID:        "garmin-connect",
		DisplayName:     "Garmin Connect Virtual OAuth MCP",
		Kind:            "virtual_oauth_mcp",
		MCPEndpoint:     "https://apis.garmin.com/mcp",
		RESTBaseURL:     "https://apis.garmin.com/wellness-api/rest",
		Transport:       "streamable-http",
		AuthMethod:      "OAuth (VAULT_MASTER_KEY)",
		Domains:         []string{"connect.garmin.com", "apis.garmin.com"},
		ReadOnlyTools:   []string{"list_activities", "get_wellness_summary", "get_route"},
		WriteTools:      []string{"upload_course"},
		Tools: []VirtualMCPToolSpec{
			{
				Name:        "list_activities",
				Title:       "List Garmin Activities",
				Description: "List Garmin Connect activities for the authenticated user",
				ReadOnly:    true,
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "uploadStartTimeInSeconds", Value: makeIntegerProp("Start window UTC epoch seconds")},
					{Key: "uploadEndTimeInSeconds", Value: makeIntegerProp("End window UTC epoch seconds")},
				}),
			},
			{
				Name:        "get_wellness_summary",
				Title:       "Get Garmin Wellness Summary",
				Description: "Get daily Garmin Connect wellness summary",
				ReadOnly:    true,
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "uploadStartTimeInSeconds", Value: makeIntegerProp("Start window UTC epoch seconds")},
					{Key: "uploadEndTimeInSeconds", Value: makeIntegerProp("End window UTC epoch seconds")},
				}),
			},
			{
				Name:        "get_route",
				Title:       "Get Garmin Route",
				Description: "Get saved Garmin Connect route metadata",
				ReadOnly:    true,
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "id", Value: makeStringProp("Garmin route ID")},
					{Key: "url", Value: makeStringProp("Target resource URL")},
				}),
			},
			{
				Name:        "upload_course",
				Title:       "Upload Garmin Course",
				Description: "Upload a course to Garmin Connect (requires explicit write consent)",
				ReadOnly:    false,
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "courseName", Value: makeStringProp("Course name")},
					{Key: "distanceInMeters", Value: makeNumberProp("Distance in meters")},
					{Key: "gpx", Value: makeStringProp("GPX XML payload")},
				}, "courseName"),
			},
		},
	},
}

// ListVirtualMCPFacades returns Virtual OAuth MCP facade specs.
func ListVirtualMCPFacades() []VirtualMCPFacadeSpec {
	out := make([]VirtualMCPFacadeSpec, 0, len(publicVirtualMCPFacades))
	for _, f := range publicVirtualMCPFacades {
		out = append(out, cloneVirtualMCPFacadeSpec(f))
	}
	return out
}

// LookupVirtualMCPFacade resolves a Virtual OAuth MCP facade by canonical slug, bridge adapter, endpoint, or domain.
func LookupVirtualMCPFacade(slugOrOrigin string) (VirtualMCPFacadeSpec, bool) {
	trimmed := strings.TrimSpace(slugOrOrigin)
	if trimmed == "" {
		return VirtualMCPFacadeSpec{}, false
	}
	lower := strings.ToLower(trimmed)
	host := extractNormalizedHostname(lower)

	for _, f := range publicVirtualMCPFacades {
		if matchesVirtualMCPFacade(f, lower, host) {
			return cloneVirtualMCPFacadeSpec(f), true
		}
	}
	return VirtualMCPFacadeSpec{}, false
}

func matchesVirtualMCPFacade(f VirtualMCPFacadeSpec, lowerInput, host string) bool {
	if lowerInput == f.ServerID || (f.BridgeAdapter != "" && lowerInput == f.BridgeAdapter) {
		return true
	}
	normInput := strings.TrimRight(lowerInput, "/")
	if f.MCPEndpoint != "" && normInput == strings.TrimRight(strings.ToLower(f.MCPEndpoint), "/") {
		return true
	}
	if f.RESTBaseURL != "" && (normInput == strings.TrimRight(strings.ToLower(f.RESTBaseURL), "/") ||
		strings.HasPrefix(normInput, strings.TrimRight(strings.ToLower(f.RESTBaseURL), "/")+"/")) {
		return true
	}
	if host != "" {
		for _, dom := range f.Domains {
			cleanDom := strings.TrimSuffix(strings.ToLower(dom), ".")
			if host == cleanDom || strings.HasSuffix(host, "."+cleanDom) {
				return true
			}
		}
	}
	return false
}

// EvaluateVirtualMCPToolPolicy enforces closed-API refusal, curated read-only default allowlists, and explicit per-call write consent for Virtual OAuth MCP tools.
func EvaluateVirtualMCPToolPolicy(slugOrOrigin, toolName string, allowedSet map[string]bool, writeConsent bool) VirtualMCPToolPolicyResult {
	if refusal := CheckClosedAPIMCPTarget(slugOrOrigin, "", slugOrOrigin); refusal.Refused {
		return VirtualMCPToolPolicyResult{
			Permitted: false,
			ToolName:  toolName,
			ErrorCode: refusal.Error,
			Reason:    refusal.Reason,
		}
	}
	facade, ok := LookupVirtualMCPFacade(slugOrOrigin)
	if !ok {
		return VirtualMCPToolPolicyResult{
			Permitted: false,
			ToolName:  toolName,
			ErrorCode: "unknown_virtual_mcp",
			Reason:    fmt.Sprintf("Unknown virtual MCP facade %q.", slugOrOrigin),
		}
	}
	cleanTool := strings.TrimSpace(toolName)
	if !IsSafeMCPIdentifier(cleanTool) {
		return VirtualMCPToolPolicyResult{
			Permitted:  false,
			FacadeSlug: facade.ServerID,
			ToolName:   toolName,
			ErrorCode:  "invalid_tool_identifier",
			Reason:     fmt.Sprintf("Unsafe or invalid MCP tool identifier %q.", toolName),
		}
	}

	var matchedTool *VirtualMCPToolSpec
	for i := range facade.Tools {
		if facade.Tools[i].Name == cleanTool {
			matchedTool = &facade.Tools[i]
			break
		}
	}
	if matchedTool == nil {
		return VirtualMCPToolPolicyResult{
			Permitted:  false,
			FacadeSlug: facade.ServerID,
			ToolName:   cleanTool,
			ErrorCode:  "mcp_tool_not_permitted",
			Reason:     fmt.Sprintf("Tool %q is not in the curated allowlist for virtual MCP %q.", cleanTool, facade.ServerID),
		}
	}

	if matchedTool.ReadOnly && !matchedTool.Destructive {
		return VirtualMCPToolPolicyResult{
			Permitted:  true,
			FacadeSlug: facade.ServerID,
			ToolName:   cleanTool,
			IsReadOnly: true,
		}
	}

	consentKey := facade.ServerID + "/" + cleanTool
	hasExplicitConsent := allowedSet[consentKey] && writeConsent
	if !hasExplicitConsent {
		return VirtualMCPToolPolicyResult{
			Permitted:            false,
			FacadeSlug:           facade.ServerID,
			ToolName:             cleanTool,
			IsReadOnly:           false,
			RequiresWriteConsent: true,
			ErrorCode:            "mcp_tool_not_permitted",
			Reason:               fmt.Sprintf("Mutating virtual MCP tool %q requires explicit per-call write consent (%q).", cleanTool, consentKey),
		}
	}

	return VirtualMCPToolPolicyResult{
		Permitted:  true,
		FacadeSlug: facade.ServerID,
		ToolName:   cleanTool,
		IsReadOnly: false,
	}
}
