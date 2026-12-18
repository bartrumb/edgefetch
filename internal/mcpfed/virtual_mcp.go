package mcpfed

import (
	"fmt"
	"net/url"
	"strings"
)

// VirtualMCPToolSpec is one tool of a virtual MCP server, with the vendor API request it stands for.
type VirtualMCPToolSpec struct {
	Name        string
	Title       string
	Description string
	ReadOnly    bool
	Destructive bool
	InputSchema OrderedObject
	Endpoint    restEndpoint
}

// VirtualMCPFacadeSpec is a service without an MCP server of its own whose REST API the hub offers as one.
type VirtualMCPFacadeSpec struct {
	ServerID    string
	DisplayName string
	Description string
	Category    string
	MCPEndpoint string
	RESTBaseURL string
	Domains     []string
	Tools       []VirtualMCPToolSpec
}

func (f *VirtualMCPFacadeSpec) tool(name string) *VirtualMCPToolSpec {
	for i := range f.Tools {
		if f.Tools[i].Name == name {
			return &f.Tools[i]
		}
	}
	return nil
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

var (
	stravaActivityID    = []string{"id", "activityId", "activity_id"}
	stravaActivityURLRe = newLazyRegexp(`/activities/(\d+)`)
	stravaSegmentURLRe  = newLazyRegexp(`/segments/(\d+)`)
	trailforksTrailID   = []string{"trailid", "id", "trailId"}
	garminUploadWindow  = sameNames("uploadStartTimeInSeconds", "uploadEndTimeInSeconds")
)

var publicVirtualMCPFacades = []VirtualMCPFacadeSpec{
	{
		ServerID:    "strava",
		DisplayName: "Strava",
		Description: "Virtual OAuth MCP facade for Strava athlete profiles, activities, routes, and segments.",
		Category:    "Sports & Fitness",
		MCPEndpoint: "https://www.strava.com/mcp",
		RESTBaseURL: "https://www.strava.com/api/v3",
		Domains:     []string{"strava.com", "www.strava.com"},
		Tools: []VirtualMCPToolSpec{
			{
				Name:        "get_athlete",
				Title:       "Get Strava Athlete",
				Description: "Get authenticated Strava athlete profile",
				ReadOnly:    true,
				Endpoint:    restEndpoint{Method: "GET", Path: "/athlete"},
				InputSchema: makeObjectSchema(OrderedObject{}),
			},
			{
				Name:        "list_activities",
				Title:       "List Strava Activities",
				Description: "List authenticated athlete activities",
				ReadOnly:    true,
				Endpoint:    restEndpoint{Method: "GET", Path: "/athlete/activities", Query: sameNames("per_page", "page", "before", "after")},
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
				Endpoint:    restEndpoint{Method: "GET", Path: "/activities/{id}", ID: stravaActivityID, IDFromURL: stravaActivityURLRe},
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
				Endpoint:    restEndpoint{Method: "GET", Path: "/athlete/routes", Query: sameNames("page", "per_page")},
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
				Endpoint:    restEndpoint{Method: "GET", Path: "/segments/{id}", ID: []string{"id", "segmentId", "segment_id"}, IDFromURL: stravaSegmentURLRe},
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
				Endpoint:    restEndpoint{Method: "GET", Path: "/segments/explore", Query: []restArg{{"bounds", []string{"bounds"}}, {"activity_type", []string{"activity_type", "activityType"}}}},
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
				Endpoint:    restEndpoint{Method: "POST", Path: "/activities"},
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
				Endpoint:    restEndpoint{Method: "PUT", Path: "/activities/{id}", ID: stravaActivityID},
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "id", Value: makeStringProp("Strava activity ID")},
					{Key: "name", Value: makeStringProp("Updated activity name")},
					{Key: "description", Value: makeStringProp("Updated activity description")},
				}, "id"),
			},
		},
	},
	{
		ServerID:    "trailforks",
		DisplayName: "Trailforks",
		Description: "Virtual OAuth MCP facade for Trailforks trail conditions, routes, and ride reports.",
		Category:    "Outdoor & Trails",
		MCPEndpoint: "https://www.trailforks.com/mcp",
		RESTBaseURL: "https://www.trailforks.com/api/1",
		Domains:     []string{"trailforks.com", "www.trailforks.com"},
		Tools: []VirtualMCPToolSpec{
			{
				Name:        "get_trail",
				Title:       "Get Trailforks Trail",
				Description: "Get Trailforks trail status, difficulty, and condition",
				ReadOnly:    true,
				Endpoint:    restEndpoint{Method: "GET", Path: "/trail", Query: []restArg{{"id", trailforksTrailID}}},
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "id", Value: makeStringProp("Trailforks trail ID")},
				}),
			},
			{
				Name:        "search_trails",
				Title:       "Search Trailforks Trails",
				Description: "Search Trailforks trails by query or region",
				ReadOnly:    true,
				Endpoint:    restEndpoint{Method: "GET", Path: "/trails", Query: []restArg{{"query", []string{"query", "q"}}, {"region", []string{"region"}}, {"page", []string{"page"}}}},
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
				Endpoint:    restEndpoint{Method: "GET", Path: "/reports", Query: []restArg{{"id", trailforksTrailID}, {"rows", []string{"rows"}}}},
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
				Endpoint:    restEndpoint{Method: "GET", Path: "/routes", Query: sameNames("region", "page")},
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
				Destructive: true,
				Endpoint:    restEndpoint{Method: "POST", Path: "/report"},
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
		ServerID:    "garmin-connect",
		DisplayName: "Garmin Connect",
		Description: "Virtual OAuth MCP facade for Garmin Connect activities, wellness summaries, and routes.",
		Category:    "Sports & Fitness",
		MCPEndpoint: "https://apis.garmin.com/mcp",
		RESTBaseURL: "https://apis.garmin.com/wellness-api/rest",
		Domains:     []string{"connect.garmin.com", "apis.garmin.com"},
		Tools: []VirtualMCPToolSpec{
			{
				Name:        "list_activities",
				Title:       "List Garmin Activities",
				Description: "List Garmin Connect activities for the authenticated user",
				ReadOnly:    true,
				Endpoint:    restEndpoint{Method: "GET", Path: "/activities", Query: garminUploadWindow},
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
				Endpoint:    restEndpoint{Method: "GET", Path: "/dailies", Query: garminUploadWindow},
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
				Endpoint:    restEndpoint{Method: "GET", Path: "/routes/{id}", ID: []string{"id", "routeId", "route_id"}, IDOptional: true},
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "id", Value: makeStringProp("Garmin route ID")},
				}),
			},
			{
				Name:        "upload_course",
				Title:       "Upload Garmin Course",
				Description: "Upload a course to Garmin Connect (requires explicit write consent)",
				ReadOnly:    false,
				Destructive: true,
				Endpoint:    restEndpoint{Method: "POST", Path: "/courses"},
				InputSchema: makeObjectSchema(OrderedObject{
					{Key: "courseName", Value: makeStringProp("Course name")},
					{Key: "distanceInMeters", Value: makeNumberProp("Distance in meters")},
					{Key: "gpx", Value: makeStringProp("GPX XML payload")},
				}, "courseName"),
			},
		},
	},
}

// LookupVirtualMCPFacade finds a virtual MCP server by slug, endpoint or domain. The result is shared: do not change it.
func LookupVirtualMCPFacade(slugOrOrigin string) (*VirtualMCPFacadeSpec, bool) {
	lower := strings.ToLower(strings.TrimSpace(slugOrOrigin))
	if lower == "" {
		return nil, false
	}
	host := extractNormalizedHostname(lower)
	for i := range publicVirtualMCPFacades {
		if f := &publicVirtualMCPFacades[i]; matchesVirtualMCPFacade(f, lower, host) {
			return f, true
		}
	}
	return nil, false
}

func matchesVirtualMCPFacade(f *VirtualMCPFacadeSpec, lowerInput, host string) bool {
	if lowerInput == f.ServerID {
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
	if refusal := CheckClosedAPIMCPTarget(slugOrOrigin); refusal.Refused {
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

	matchedTool := facade.tool(cleanTool)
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
