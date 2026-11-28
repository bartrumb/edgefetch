package mcpfed

import (
	"fmt"
	"net/url"
	"strings"
)

// VendorSubVendor describes an individual vendor endpoint inside a grouped Official Vendor MCP catalog row.
type VendorSubVendor struct {
	ServerID string `json:"serverId"`
	Endpoint string `json:"endpoint"`
	Domain   string `json:"domain"`
}

// OfficialVendorMCPEntry describes one row of the 26-row Official Vendor Remote MCP catalog.
type OfficialVendorMCPEntry struct {
	RowNumber            int               `json:"rowNumber"`
	ServerID             string            `json:"serverId"`
	Aliases              []string          `json:"aliases,omitempty"`
	SubVendors           []VendorSubVendor `json:"subVendors,omitempty"`
	DisplayName          string            `json:"displayName"`
	Category             string            `json:"category"`
	Endpoint             string            `json:"endpoint"`
	Transport            string            `json:"transport"`
	AuthMethod           string            `json:"authMethod"`
	Domains              []string          `json:"domains"`
	ReadOnlyTools        []string          `json:"readOnlyTools"`
	WriteTools           []string          `json:"writeTools"`
	ReadOnlyOnly         bool              `json:"readOnlyOnly"`
	EndpointConfigurable bool              `json:"endpointConfigurable"`
	Notes                string            `json:"notes,omitempty"`
}

// VendorToolPolicyResult reports the outcome of EvaluateVendorToolPolicy.
type VendorToolPolicyResult struct {
	Permitted            bool   `json:"permitted"`
	ErrorCode            string `json:"errorCode,omitempty"`
	Reason               string `json:"reason,omitempty"`
	RequiresWriteConsent bool   `json:"requiresWriteConsent,omitempty"`
	ReadOnlyOnlyBlocked  bool   `json:"readOnlyOnlyBlocked,omitempty"`
	MatchedVendor        string `json:"matchedVendor,omitempty"`
}

var officialVendorMCPCatalog = []OfficialVendorMCPEntry{
	{
		RowNumber:     1,
		ServerID:      "github",
		DisplayName:   "GitHub",
		Category:      "Code",
		Endpoint:      "https://api.githubcopilot.com/mcp/",
		Transport:     "streamable-http",
		AuthMethod:    "OAuth 2.1 PKCE / PAT",
		Domains:       []string{"github.com", "api.github.com"},
		ReadOnlyTools: []string{"get_file_contents", "search_code", "list_issues", "get_issue", "list_pull_requests", "get_pull_request", "search_repositories"},
		WriteTools:    []string{"create_issue", "create_pull_request", "push_files", "merge_pull_request"},
		Notes:         "Official GitHub Remote MCP",
	},
	{
		RowNumber:     2,
		ServerID:      "atlassian",
		DisplayName:   "Atlassian (Jira & Confluence)",
		Category:      "Work",
		Endpoint:      "https://mcp.atlassian.com/v1/sse",
		Transport:     "sse",
		AuthMethod:    "OAuth 2.1 PKCE",
		Domains:       []string{"atlassian.net", "atlassian.com"},
		ReadOnlyTools: []string{"search_jira", "get_jira_issue", "search_confluence", "get_confluence_page"},
		WriteTools:    []string{"create_jira_issue", "update_jira_issue", "create_confluence_page", "update_confluence_page"},
		Notes:         "Jira + Confluence",
	},
	{
		RowNumber:     3,
		ServerID:      "notion",
		DisplayName:   "Notion",
		Category:      "Work",
		Endpoint:      "https://mcp.notion.com/mcp",
		Transport:     "streamable-http",
		AuthMethod:    "OAuth 2.1 PKCE",
		Domains:       []string{"notion.so", "notion.site"},
		ReadOnlyTools: []string{"notion-search", "notion-fetch", "get_page", "query_database", "list_comments"},
		WriteTools:    []string{"create_page", "update_page", "append_block_children", "create_comment"},
		Notes:         "Official Notion MCP",
	},
	{
		RowNumber:     4,
		ServerID:      "linear",
		DisplayName:   "Linear",
		Category:      "Work",
		Endpoint:      "https://mcp.linear.app/mcp",
		Transport:     "streamable-http",
		AuthMethod:    "OAuth 2.1 PKCE",
		Domains:       []string{"linear.app"},
		ReadOnlyTools: []string{"list_issues", "get_issue", "list_projects", "list_teams", "search_documentation", "list_my_issues", "search_issues"},
		WriteTools:    []string{"create_issue", "update_issue", "create_comment"},
		Notes:         "Official Linear MCP",
	},
	{
		RowNumber:     5,
		ServerID:      "clickup",
		DisplayName:   "ClickUp",
		Category:      "Work",
		Endpoint:      "https://mcp.clickup.com/mcp",
		Transport:     "streamable-http",
		AuthMethod:    "OAuth 2.1 PKCE",
		Domains:       []string{"clickup.com"},
		ReadOnlyTools: []string{"get_task", "search_tasks", "list_spaces", "list_lists", "get_doc"},
		WriteTools:    []string{"create_task", "update_task", "create_comment"},
		Notes:         "Official ClickUp MCP",
	},
	{
		RowNumber: 6,
		ServerID:  "asana-monday",
		Aliases:   []string{"asana", "monday"},
		SubVendors: []VendorSubVendor{
			{ServerID: "asana", Endpoint: "https://mcp.asana.com/mcp", Domain: "asana.com"},
			{ServerID: "monday", Endpoint: "https://mcp.monday.com/mcp", Domain: "monday.com"},
		},
		DisplayName:          "Asana / Monday",
		Category:             "Work",
		Endpoint:             "https://mcp.asana.com/mcp",
		Transport:            "streamable-http",
		AuthMethod:           "OAuth 2.1 PKCE",
		Domains:              []string{"asana.com", "monday.com"},
		ReadOnlyTools:        []string{"search_tasks", "get_task", "list_projects", "list_boards", "get_item"},
		WriteTools:           []string{"create_task", "update_task", "create_item", "update_item"},
		EndpointConfigurable: true,
		Notes:                "Combines asana / monday as row 6",
	},
	{
		RowNumber:     7,
		ServerID:      "slack",
		DisplayName:   "Slack",
		Category:      "Chat",
		Endpoint:      "https://mcp.slack.com/mcp",
		Transport:     "streamable-http",
		AuthMethod:    "OAuth 2.1 PKCE",
		Domains:       []string{"slack.com"},
		ReadOnlyTools: []string{"list_channels", "read_channel_history", "search_messages", "get_thread_replies", "list_users"},
		WriteTools:    []string{"post_message", "reply_thread", "add_reaction"},
		Notes:         "Official Slack MCP",
	},
	{
		RowNumber:     8,
		ServerID:      "zoom",
		DisplayName:   "Zoom",
		Category:      "Meetings",
		Endpoint:      "https://mcp.zoom.us/mcp/zoom/streamable",
		Transport:     "streamable-http",
		AuthMethod:    "OAuth 2.1 PKCE",
		Domains:       []string{"zoom.us"},
		ReadOnlyTools: []string{"list_meetings", "get_meeting", "get_meeting_transcript", "list_recordings"},
		WriteTools:    []string{"create_meeting", "update_meeting", "delete_meeting"},
		Notes:         "Official Zoom MCP",
	},
	{
		RowNumber:     9,
		ServerID:      "gmail",
		DisplayName:   "Gmail",
		Category:      "Mail/Docs",
		Endpoint:      "https://gmailmcp.googleapis.com/mcp/v1",
		Transport:     "streamable-http",
		AuthMethod:    "OAuth 2.1 PKCE (Google)",
		Domains:       []string{"mail.google.com", "gmail.com"},
		ReadOnlyTools: []string{"search_messages", "get_message", "get_thread", "list_labels"},
		WriteTools:    []string{"send_message", "create_draft", "modify_labels"},
		Notes:         "Official Google Gmail MCP",
	},
	{
		RowNumber:            10,
		ServerID:             "google-workspace",
		DisplayName:          "Google Workspace (Drive & Calendar)",
		Category:             "Mail/Docs",
		Endpoint:             "https://workspace-mcp.googleapis.com/mcp",
		Transport:            "streamable-http",
		AuthMethod:           "OAuth 2.1 PKCE (Google)",
		Domains:              []string{"drive.google.com", "calendar.google.com", "docs.google.com"},
		ReadOnlyTools:        []string{"search_files", "get_file", "list_events", "get_event"},
		WriteTools:           []string{"create_file", "update_file", "create_event", "update_event"},
		EndpointConfigurable: true,
		Notes:                "Drive / Calendar",
	},
	{
		RowNumber:            11,
		ServerID:             "microsoft-365",
		DisplayName:          "Microsoft 365",
		Category:             "Mail/Docs",
		Endpoint:             "https://mcp.microsoft365.com/mcp",
		Transport:            "streamable-http",
		AuthMethod:           "OAuth 2.1 PKCE (Entra ID)",
		Domains:              []string{"outlook.office.com", "sharepoint.com", "teams.microsoft.com"},
		ReadOnlyTools:        []string{"search_mail", "get_mail", "search_sharepoint", "get_file", "list_teams_messages"},
		WriteTools:           []string{"send_mail", "post_teams_message", "upload_file"},
		EndpointConfigurable: true,
		Notes:                "Outlook / SharePoint / Teams",
	},
	{
		RowNumber:     12,
		ServerID:      "dropbox",
		DisplayName:   "Dropbox",
		Category:      "Files",
		Endpoint:      "https://mcp.dropbox.com/claude_app_mcp",
		Transport:     "streamable-http",
		AuthMethod:    "OAuth 2.1 PKCE",
		Domains:       []string{"dropbox.com"},
		ReadOnlyTools: []string{"search_files", "list_folder", "get_metadata", "get_file_content"},
		WriteTools:    []string{"upload_file", "create_folder", "move_file", "delete_file"},
		Notes:         "Official Dropbox MCP",
	},
	{
		RowNumber:     13,
		ServerID:      "box",
		DisplayName:   "Box",
		Category:      "Files",
		Endpoint:      "https://mcp.box.com",
		Transport:     "streamable-http",
		AuthMethod:    "OAuth 2.1 PKCE",
		Domains:       []string{"box.com", "app.box.com"},
		ReadOnlyTools: []string{"search_files", "get_file", "list_folder_items", "ask_box_ai"},
		WriteTools:    []string{"upload_file", "update_file", "create_folder"},
		Notes:         "Official Box MCP",
	},
	{
		RowNumber:     14,
		ServerID:      "hubspot",
		DisplayName:   "HubSpot",
		Category:      "CRM",
		Endpoint:      "https://mcp.hubspot.com/anthropic",
		Transport:     "streamable-http",
		AuthMethod:    "OAuth 2.1 PKCE",
		Domains:       []string{"hubspot.com", "app.hubspot.com"},
		ReadOnlyTools: []string{"search_crm_objects", "get_crm_object", "list_properties"},
		WriteTools:    []string{"create_crm_object", "update_crm_object", "create_engagement"},
		Notes:         "Official HubSpot MCP",
	},
	{
		RowNumber:            15,
		ServerID:             "salesforce",
		DisplayName:          "Salesforce",
		Category:             "CRM",
		Endpoint:             "https://mcp.salesforce.com/mcp",
		Transport:            "streamable-http",
		AuthMethod:           "OAuth 2.1 PKCE",
		Domains:              []string{"salesforce.com"},
		ReadOnlyTools:        []string{"query_soql", "search_sosl", "get_record", "describe_sobject"},
		WriteTools:           []string{"create_record", "update_record", "delete_record"},
		EndpointConfigurable: true,
		Notes:                "Vendor-announced Salesforce MCP",
	},
	{
		RowNumber:     16,
		ServerID:      "intercom",
		DisplayName:   "Intercom",
		Category:      "Support",
		Endpoint:      "https://mcp.intercom.com/mcp",
		Transport:     "streamable-http",
		AuthMethod:    "OAuth 2.1 PKCE",
		Domains:       []string{"intercom.com", "app.intercom.com"},
		ReadOnlyTools: []string{"search_conversations", "get_conversation", "search_contacts", "list_articles"},
		WriteTools:    []string{"reply_conversation", "create_note", "update_contact"},
		Notes:         "Official Intercom MCP",
	},
	{
		RowNumber:            17,
		ServerID:             "zendesk",
		DisplayName:          "Zendesk",
		Category:             "Support",
		Endpoint:             "https://mcp.zendesk.com/mcp",
		Transport:            "streamable-http",
		AuthMethod:           "OAuth 2.1 PKCE",
		Domains:              []string{"zendesk.com"},
		ReadOnlyTools:        []string{"search_tickets", "get_ticket", "list_comments", "search_articles"},
		WriteTools:           []string{"create_ticket", "update_ticket", "add_comment"},
		EndpointConfigurable: true,
		Notes:                "Vendor-announced Zendesk MCP",
	},
	{
		RowNumber:     18,
		ServerID:      "airtable",
		DisplayName:   "Airtable",
		Category:      "Data",
		Endpoint:      "https://mcp.airtable.com/mcp",
		Transport:     "streamable-http",
		AuthMethod:    "OAuth 2.1 PKCE",
		Domains:       []string{"airtable.com"},
		ReadOnlyTools: []string{"list_bases", "list_tables", "list_records", "get_record", "search_records"},
		WriteTools:    []string{"create_record", "update_record", "delete_record"},
		Notes:         "Official Airtable MCP",
	},
	{
		RowNumber:     19,
		ServerID:      "shopify-admin",
		DisplayName:   "Shopify Admin",
		Category:      "Commerce",
		Endpoint:      "https://setup.shopify.com/mcp",
		Transport:     "streamable-http",
		AuthMethod:    "OAuth 2.1 PKCE",
		Domains:       []string{"admin.shopify.com"},
		ReadOnlyTools: []string{"get_products", "get_orders", "get_customers", "get_inventory"},
		WriteTools:    []string{"create_product", "update_product", "update_inventory", "fulfill_order"},
		Notes:         "Official Shopify Admin MCP",
	},
	{
		RowNumber:     20,
		ServerID:      "stripe",
		DisplayName:   "Stripe (Read-Only)",
		Category:      "Finance",
		Endpoint:      "https://mcp.stripe.com",
		Transport:     "streamable-http",
		AuthMethod:    "OAuth 2.1 PKCE",
		Domains:       []string{"dashboard.stripe.com", "stripe.com"},
		ReadOnlyTools: []string{"list_customers", "list_invoices", "list_payment_intents", "retrieve_balance", "search_charges"},
		WriteTools:    []string{},
		ReadOnlyOnly:  true,
		Notes:         "Strictly read-only tools only",
	},
	{
		RowNumber:     21,
		ServerID:      "square",
		DisplayName:   "Square",
		Category:      "Finance",
		Endpoint:      "https://mcp.squareup.com/sse",
		Transport:     "sse",
		AuthMethod:    "OAuth 2.1 PKCE",
		Domains:       []string{"squareup.com"},
		ReadOnlyTools: []string{"list_catalog", "list_orders", "list_payments", "list_locations"},
		WriteTools:    []string{"create_order", "update_catalog", "create_payment"},
		Notes:         "Official Square MCP",
	},
	{
		RowNumber:     22,
		ServerID:      "paypal",
		DisplayName:   "PayPal",
		Category:      "Finance",
		Endpoint:      "https://mcp.paypal.com",
		Transport:     "streamable-http",
		AuthMethod:    "OAuth 2.1 PKCE",
		Domains:       []string{"paypal.com"},
		ReadOnlyTools: []string{"list_transactions", "get_order", "list_invoices", "get_dispute"},
		WriteTools:    []string{"create_invoice", "create_order", "capture_order"},
		Notes:         "Official PayPal MCP",
	},
	{
		RowNumber:            23,
		ServerID:             "quickbooks",
		DisplayName:          "QuickBooks",
		Category:             "Finance",
		Endpoint:             "https://mcp.quickbooks.intuit.com/mcp",
		Transport:            "streamable-http",
		AuthMethod:           "OAuth 2.1 PKCE",
		Domains:              []string{"quickbooks.intuit.com"},
		ReadOnlyTools:        []string{"query_entities", "get_invoice", "get_report", "list_accounts"},
		WriteTools:           []string{"create_invoice", "create_bill", "update_customer"},
		EndpointConfigurable: true,
		Notes:                "Vendor-announced QuickBooks MCP",
	},
	{
		RowNumber: 24,
		ServerID:  "figma-canva",
		Aliases:   []string{"figma", "canva"},
		SubVendors: []VendorSubVendor{
			{ServerID: "figma", Endpoint: "https://mcp.figma.com/mcp", Domain: "figma.com"},
			{ServerID: "canva", Endpoint: "https://mcp.canva.com/mcp", Domain: "canva.com"},
		},
		DisplayName:          "Figma / Canva",
		Category:             "Design",
		Endpoint:             "https://mcp.figma.com/mcp",
		Transport:            "streamable-http",
		AuthMethod:           "OAuth 2.1 PKCE",
		Domains:              []string{"figma.com", "canva.com"},
		ReadOnlyTools:        []string{"get_file", "get_design", "list_designs", "export_node"},
		WriteTools:           []string{"create_design", "post_comment"},
		EndpointConfigurable: true,
		Notes:                "Combines figma / canva as row 24",
	},
	{
		RowNumber: 25,
		ServerID:  "ops-vendors",
		Aliases:   []string{"sentry", "cloudflare", "vercel", "netlify", "supabase", "neon"},
		SubVendors: []VendorSubVendor{
			{ServerID: "sentry", Endpoint: "https://mcp.sentry.dev/mcp", Domain: "sentry.io"},
			{ServerID: "cloudflare", Endpoint: "https://bindings.mcp.cloudflare.com/mcp", Domain: "dash.cloudflare.com"},
			{ServerID: "vercel", Endpoint: "https://mcp.vercel.com", Domain: "vercel.com"},
			{ServerID: "netlify", Endpoint: "https://netlify-mcp.netlify.app/mcp", Domain: "netlify.com"},
			{ServerID: "supabase", Endpoint: "https://mcp.supabase.com/mcp", Domain: "supabase.com"},
			{ServerID: "neon", Endpoint: "https://mcp.neon.tech/mcp", Domain: "neon.tech"},
		},
		DisplayName:          "Ops Vendors (Sentry, Cloudflare, Vercel, Netlify, Supabase, Neon)",
		Category:             "Ops",
		Endpoint:             "https://mcp.sentry.dev/mcp",
		Transport:            "streamable-http",
		AuthMethod:           "OAuth 2.1 PKCE",
		Domains:              []string{"sentry.io", "dash.cloudflare.com", "vercel.com", "netlify.com", "supabase.com", "neon.tech"},
		ReadOnlyTools:        []string{"list_issues", "get_event", "list_workers", "list_deployments", "query_readonly", "list_branches"},
		WriteTools:           []string{"deploy", "run_migration", "delete_project", "resolve_issue"},
		EndpointConfigurable: true,
		Notes:                "Groups 6 Ops vendors as row 25",
	},
	{
		RowNumber:     26,
		ServerID:      "mapbox",
		DisplayName:   "Mapbox",
		Category:      "Maps",
		Endpoint:      "https://mcp.mapbox.com/mcp",
		Transport:     "streamable-http",
		AuthMethod:    "OAuth 2.1 PKCE / Token",
		Domains:       []string{"mapbox.com"},
		ReadOnlyTools: []string{"geocode", "reverse_geocode", "directions", "isochrone", "matrix"},
		WriteTools:    []string{},
		ReadOnlyOnly:  true,
		Notes:         "Official Mapbox MCP (read-only geo tools)",
	},
}

func cloneOfficialVendorEntry(e OfficialVendorMCPEntry) OfficialVendorMCPEntry {
	out := e
	if e.Aliases != nil {
		out.Aliases = append([]string(nil), e.Aliases...)
	}
	if e.SubVendors != nil {
		out.SubVendors = append([]VendorSubVendor(nil), e.SubVendors...)
	}
	out.Domains = append([]string(nil), e.Domains...)
	out.ReadOnlyTools = append([]string(nil), e.ReadOnlyTools...)
	out.WriteTools = append([]string(nil), e.WriteTools...)
	return out
}

// OfficialVendorMCPCatalog returns a copy of all 26 Official Vendor Remote MCP catalog rows.
func OfficialVendorMCPCatalog() []OfficialVendorMCPEntry {
	out := make([]OfficialVendorMCPEntry, len(officialVendorMCPCatalog))
	for i, entry := range officialVendorMCPCatalog {
		out[i] = cloneOfficialVendorEntry(entry)
	}
	return out
}

func normalizeHTTPSOrigin(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || !strings.Contains(trimmed, "://") {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" {
		return ""
	}
	port := u.Port()
	if port != "" && port != "443" {
		return "https://" + host + ":" + port
	}
	return "https://" + host
}

// LookupOfficialVendorMCP resolves a catalog entry by serverId, alias, subVendor ID, or HTTPS origin.
func LookupOfficialVendorMCP(slugOrOriginOrAlias string) (OfficialVendorMCPEntry, bool) {
	needle := strings.ToLower(strings.TrimSpace(slugOrOriginOrAlias))
	if needle == "" {
		return OfficialVendorMCPEntry{}, false
	}
	originNeedle := normalizeHTTPSOrigin(needle)
	for _, entry := range officialVendorMCPCatalog {
		if entry.ServerID == needle {
			return cloneOfficialVendorEntry(entry), true
		}
		for _, alias := range entry.Aliases {
			if alias == needle {
				return cloneOfficialVendorEntry(entry), true
			}
		}
		for _, sv := range entry.SubVendors {
			if sv.ServerID == needle {
				return cloneOfficialVendorEntry(entry), true
			}
			if originNeedle != "" && normalizeHTTPSOrigin(sv.Endpoint) == originNeedle {
				return cloneOfficialVendorEntry(entry), true
			}
		}
		if originNeedle != "" && normalizeHTTPSOrigin(entry.Endpoint) == originNeedle {
			return cloneOfficialVendorEntry(entry), true
		}
	}
	return OfficialVendorMCPEntry{}, false
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

// EvaluateVendorToolPolicy enforces per-vendor read-only allowlists, unconditional ReadOnlyOnly locks (stripe, mapbox),
// and explicit per-call write consent without wildcards.
func EvaluateVendorToolPolicy(
	slug, remoteOrigin string,
	tool CachedMCPToolSchema,
	allowedSet map[string]bool,
	writeConsent bool,
) VendorToolPolicyResult {
	cleanSlug := strings.ToLower(strings.TrimSpace(slug))
	if !IsSafeMCPIdentifier(tool.Name) {
		return VendorToolPolicyResult{
			Permitted: false,
			ErrorCode: "mcp_tool_not_permitted",
			Reason:    fmt.Sprintf("unsafe MCP tool identifier %q", tool.Name),
		}
	}
	if cleanSlug != "" && !IsValidMCPConnectorSlug(cleanSlug) {
		return VendorToolPolicyResult{
			Permitted: false,
			ErrorCode: "mcp_tool_not_permitted",
			Reason:    fmt.Sprintf("invalid MCP connector slug %q", slug),
		}
	}
	for k, v := range allowedSet {
		if v && (strings.Contains(k, "*") || strings.Contains(k, "__")) {
			return VendorToolPolicyResult{
				Permitted: false,
				ErrorCode: "mcp_tool_not_permitted",
				Reason:    "wildcard or unsafe allowedMcpTools entries are forbidden",
			}
		}
	}

	entry, hasEntry := LookupOfficialVendorMCP(cleanSlug)
	originEntry, hasOriginEntry := LookupOfficialVendorMCP(remoteOrigin)
	if !hasEntry && hasOriginEntry {
		entry = originEntry
		hasEntry = true
	} else if hasEntry && hasOriginEntry && originEntry.ReadOnlyOnly && !entry.ReadOnlyOnly {
		entry = originEntry
	}

	effectiveSlug := cleanSlug
	if effectiveSlug == "" && hasEntry {
		effectiveSlug = entry.ServerID
	}

	exactAllowed := false
	if allowedSet != nil && effectiveSlug != "" {
		exactAllowed = allowedSet[effectiveSlug+"/"+tool.Name]
	}

	if hasEntry && entry.ReadOnlyOnly {
		inRO := containsString(entry.ReadOnlyTools, tool.Name)
		notDestructive := tool.DestructiveHint == nil || !*tool.DestructiveHint
		readOnlyOK := tool.ReadOnlyHint == nil || *tool.ReadOnlyHint
		if inRO && notDestructive && readOnlyOK {
			return VendorToolPolicyResult{
				Permitted:     true,
				MatchedVendor: entry.ServerID,
			}
		}
		return VendorToolPolicyResult{
			Permitted:           false,
			ErrorCode:           "mcp_tool_not_permitted",
			Reason:              fmt.Sprintf("vendor %q is strictly read-only; tool %q is blocked", entry.ServerID, tool.Name),
			ReadOnlyOnlyBlocked: true,
			MatchedVendor:       entry.ServerID,
		}
	}

	hintsReadOnly := tool.ReadOnlyHint != nil && *tool.ReadOnlyHint && (tool.DestructiveHint == nil || !*tool.DestructiveHint)

	if hasEntry {
		inRO := containsString(entry.ReadOnlyTools, tool.Name)
		inW := containsString(entry.WriteTools, tool.Name)
		if inRO && !inW && hintsReadOnly {
			return VendorToolPolicyResult{
				Permitted:     true,
				MatchedVendor: entry.ServerID,
			}
		}
		if exactAllowed && writeConsent {
			return VendorToolPolicyResult{
				Permitted:     true,
				MatchedVendor: entry.ServerID,
			}
		}
		return VendorToolPolicyResult{
			Permitted:            false,
			ErrorCode:            "mcp_tool_not_permitted",
			Reason:               fmt.Sprintf("tool %q on vendor %q requires explicit per-call consent (%s/%s)", tool.Name, entry.ServerID, effectiveSlug, tool.Name),
			RequiresWriteConsent: true,
			MatchedVendor:        entry.ServerID,
		}
	}

	if hintsReadOnly {
		return VendorToolPolicyResult{Permitted: true}
	}
	if exactAllowed && writeConsent {
		return VendorToolPolicyResult{Permitted: true}
	}
	return VendorToolPolicyResult{
		Permitted:            false,
		ErrorCode:            "mcp_tool_not_permitted",
		Reason:               fmt.Sprintf("tool %q requires explicit per-call consent (%s/%s)", tool.Name, effectiveSlug, tool.Name),
		RequiresWriteConsent: true,
	}
}
