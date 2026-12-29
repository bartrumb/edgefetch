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
}

// OfficialVendorMCPEntry is one vendor-run MCP server the hub knows about.
type OfficialVendorMCPEntry struct {
	ServerID      string            `json:"serverId"`
	Aliases       []string          `json:"aliases,omitempty"`
	SubVendors    []VendorSubVendor `json:"subVendors,omitempty"`
	DisplayName   string            `json:"displayName"`
	Description   string            `json:"description"`
	Category      string            `json:"category"`
	Endpoint      string            `json:"endpoint"`
	Transport     string            `json:"transport"`
	Domains       []string          `json:"domains"`
	ReadOnlyTools []string          `json:"readOnlyTools"`
	WriteTools    []string          `json:"writeTools"`
	ReadOnlyOnly  bool              `json:"readOnlyOnly"`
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

// MatchesOfficialVendorRemote reports whether any remote endpoint belongs to EdgeFetch's curated official vendor MCP catalog.
func MatchesOfficialVendorRemote(remotes []MCPRemoteEndpointSpec) bool {
	if len(remotes) == 0 {
		return false
	}
	norm := func(raw string) string {
		return strings.TrimRight(strings.ToLower(strings.TrimSpace(raw)), "/")
	}
	for _, r := range remotes {
		u := norm(r.URL)
		if u == "" {
			continue
		}
		for _, v := range officialVendorMCPCatalog {
			if norm(v.Endpoint) == u {
				return true
			}
			for _, sub := range v.SubVendors {
				if norm(sub.Endpoint) == u {
					return true
				}
			}
		}
	}
	return false
}

var officialVendorMCPCatalog = []OfficialVendorMCPEntry{
	{
		ServerID:      "github",
		DisplayName:   "GitHub",
		Category:      "Code",
		Endpoint:      "https://api.githubcopilot.com/mcp/",
		Transport:     "streamable-http",
		Domains:       []string{"github.com", "api.github.com"},
		ReadOnlyTools: []string{"get_file_contents", "search_code", "list_issues", "get_issue", "list_pull_requests", "get_pull_request", "search_repositories"},
		WriteTools:    []string{"create_issue", "create_pull_request", "push_files", "merge_pull_request"},
		Description:   "Official GitHub Remote MCP for repositories, issues, code search, and pull requests.",
	},
	{
		ServerID:      "atlassian",
		Aliases:       []string{"jira", "confluence", "jira-confluence"},
		DisplayName:   "Atlassian (Jira & Confluence)",
		Category:      "Work",
		Endpoint:      "https://mcp.atlassian.com/v1/sse",
		Transport:     "sse",
		Domains:       []string{"atlassian.net", "atlassian.com"},
		ReadOnlyTools: []string{"search_jira", "get_jira_issue", "search_confluence", "get_confluence_page"},
		WriteTools:    []string{"create_jira_issue", "update_jira_issue", "create_confluence_page", "update_confluence_page"},
		Description:   "Official Atlassian Remote MCP for Jira issues and Confluence pages.",
	},
	{
		ServerID:      "notion",
		DisplayName:   "Notion",
		Category:      "Work",
		Endpoint:      "https://mcp.notion.com/mcp",
		Transport:     "streamable-http",
		Domains:       []string{"notion.so", "notion.site"},
		ReadOnlyTools: []string{"notion-search", "notion-fetch", "get_page", "query_database", "list_comments"},
		WriteTools:    []string{"create_page", "update_page", "append_block_children", "create_comment"},
		Description:   "Official Notion Remote MCP for pages, databases, comments, and search.",
	},
	{
		ServerID:      "linear",
		DisplayName:   "Linear",
		Category:      "Work",
		Endpoint:      "https://mcp.linear.app/mcp",
		Transport:     "streamable-http",
		Domains:       []string{"linear.app"},
		ReadOnlyTools: []string{"list_issues", "get_issue", "list_projects", "list_teams", "search_documentation", "list_my_issues", "search_issues"},
		WriteTools:    []string{"create_issue", "update_issue", "create_comment"},
		Description:   "Official Linear Remote MCP for issues, projects, teams, and documentation.",
	},
	{
		ServerID:      "clickup",
		DisplayName:   "ClickUp",
		Category:      "Work",
		Endpoint:      "https://mcp.clickup.com/mcp",
		Transport:     "streamable-http",
		Domains:       []string{"clickup.com"},
		ReadOnlyTools: []string{"get_task", "search_tasks", "list_spaces", "list_lists", "get_doc"},
		WriteTools:    []string{"create_task", "update_task", "create_comment"},
		Description:   "Official ClickUp Remote MCP for tasks, spaces, lists, and docs.",
	},
	{
		ServerID: "asana-monday",
		Aliases:  []string{"asana", "monday"},
		SubVendors: []VendorSubVendor{
			{ServerID: "asana", Endpoint: "https://mcp.asana.com/mcp"},
			{ServerID: "monday", Endpoint: "https://mcp.monday.com/mcp"},
		},
		DisplayName:   "Asana / Monday",
		Category:      "Work",
		Endpoint:      "https://mcp.asana.com/mcp",
		Transport:     "streamable-http",
		Domains:       []string{"asana.com", "monday.com"},
		ReadOnlyTools: []string{"search_tasks", "get_task", "list_projects", "list_boards", "get_item"},
		WriteTools:    []string{"create_task", "update_task", "create_item", "update_item"},
		Description:   "Official Asana and Monday Remote MCP for tasks, projects, boards, and items.",
	},
	{
		ServerID:      "slack",
		DisplayName:   "Slack",
		Category:      "Chat",
		Endpoint:      "https://mcp.slack.com/mcp",
		Transport:     "streamable-http",
		Domains:       []string{"slack.com"},
		ReadOnlyTools: []string{"list_channels", "read_channel_history", "search_messages", "get_thread_replies", "list_users"},
		WriteTools:    []string{"post_message", "reply_thread", "add_reaction"},
		Description:   "Official Slack Remote MCP for channels, message search, threads, and users.",
	},
	{
		ServerID:      "zoom",
		DisplayName:   "Zoom",
		Category:      "Meetings",
		Endpoint:      "https://mcp.zoom.us/mcp/zoom/streamable",
		Transport:     "streamable-http",
		Domains:       []string{"zoom.us"},
		ReadOnlyTools: []string{"list_meetings", "get_meeting", "get_meeting_transcript", "list_recordings"},
		WriteTools:    []string{"create_meeting", "update_meeting", "delete_meeting"},
		Description:   "Official Zoom Remote MCP for meetings, transcripts, and cloud recordings.",
	},
	{
		ServerID:      "gmail",
		DisplayName:   "Gmail",
		Category:      "Mail/Docs",
		Endpoint:      "https://gmailmcp.googleapis.com/mcp/v1",
		Transport:     "streamable-http",
		Domains:       []string{"mail.google.com", "gmail.com"},
		ReadOnlyTools: []string{"search_messages", "get_message", "get_thread", "list_labels"},
		WriteTools:    []string{"send_message", "create_draft", "modify_labels"},
		Description:   "Official Gmail Remote MCP for searching messages, threads, and labels.",
	},
	{
		ServerID:      "google-workspace",
		DisplayName:   "Google Workspace (Drive & Calendar)",
		Category:      "Mail/Docs",
		Endpoint:      "https://workspace-mcp.googleapis.com/mcp",
		Transport:     "streamable-http",
		Domains:       []string{"drive.google.com", "calendar.google.com", "docs.google.com"},
		ReadOnlyTools: []string{"search_files", "get_file", "list_events", "get_event"},
		WriteTools:    []string{"create_file", "update_file", "create_event", "update_event"},
		Description:   "Official Google Workspace Remote MCP for Drive files and Calendar events.",
	},
	{
		ServerID:      "microsoft-365",
		DisplayName:   "Microsoft 365",
		Category:      "Mail/Docs",
		Endpoint:      "https://mcp.microsoft365.com/mcp",
		Transport:     "streamable-http",
		Domains:       []string{"outlook.office.com", "sharepoint.com", "teams.microsoft.com"},
		ReadOnlyTools: []string{"search_mail", "get_mail", "search_sharepoint", "get_file", "list_teams_messages"},
		WriteTools:    []string{"send_mail", "post_teams_message", "upload_file"},
		Description:   "Official Microsoft 365 Remote MCP for Outlook mail, SharePoint, and Teams.",
	},
	{
		ServerID:      "dropbox",
		DisplayName:   "Dropbox",
		Category:      "Files",
		Endpoint:      "https://mcp.dropbox.com/claude_app_mcp",
		Transport:     "streamable-http",
		Domains:       []string{"dropbox.com"},
		ReadOnlyTools: []string{"search_files", "list_folder", "get_metadata", "get_file_content"},
		WriteTools:    []string{"upload_file", "create_folder", "move_file", "delete_file"},
		Description:   "Official Dropbox Remote MCP for file search, folders, metadata, and contents.",
	},
	{
		ServerID:      "box",
		DisplayName:   "Box",
		Category:      "Files",
		Endpoint:      "https://mcp.box.com",
		Transport:     "streamable-http",
		Domains:       []string{"box.com", "app.box.com"},
		ReadOnlyTools: []string{"search_files", "get_file", "list_folder_items", "ask_box_ai"},
		WriteTools:    []string{"upload_file", "update_file", "create_folder"},
		Description:   "Official Box Remote MCP for files, folders, metadata, and Box AI queries.",
	},
	{
		ServerID:      "hubspot",
		DisplayName:   "HubSpot",
		Category:      "CRM",
		Endpoint:      "https://mcp.hubspot.com/anthropic",
		Transport:     "streamable-http",
		Domains:       []string{"hubspot.com", "app.hubspot.com"},
		ReadOnlyTools: []string{"search_crm_objects", "get_crm_object", "list_properties"},
		WriteTools:    []string{"create_crm_object", "update_crm_object", "create_engagement"},
		Description:   "Official HubSpot Remote MCP for CRM contacts, companies, deals, and properties.",
	},
	{
		ServerID:      "salesforce",
		DisplayName:   "Salesforce",
		Category:      "CRM",
		Endpoint:      "https://mcp.salesforce.com/mcp",
		Transport:     "streamable-http",
		Domains:       []string{"salesforce.com"},
		ReadOnlyTools: []string{"query_soql", "search_sosl", "get_record", "describe_sobject"},
		WriteTools:    []string{"create_record", "update_record", "delete_record"},
		Description:   "Official Salesforce Remote MCP for SOQL/SOSL queries and SObject records.",
	},
	{
		ServerID:      "intercom",
		DisplayName:   "Intercom",
		Category:      "Support",
		Endpoint:      "https://mcp.intercom.com/mcp",
		Transport:     "streamable-http",
		Domains:       []string{"intercom.com", "app.intercom.com"},
		ReadOnlyTools: []string{"search_conversations", "get_conversation", "search_contacts", "list_articles"},
		WriteTools:    []string{"reply_conversation", "create_note", "update_contact"},
		Description:   "Official Intercom Remote MCP for support conversations, contacts, and help articles.",
	},
	{
		ServerID:      "zendesk",
		DisplayName:   "Zendesk",
		Category:      "Support",
		Endpoint:      "https://mcp.zendesk.com/mcp",
		Transport:     "streamable-http",
		Domains:       []string{"zendesk.com"},
		ReadOnlyTools: []string{"search_tickets", "get_ticket", "list_comments", "search_articles"},
		WriteTools:    []string{"create_ticket", "update_ticket", "add_comment"},
		Description:   "Official Zendesk Remote MCP for support tickets, comments, and knowledge articles.",
	},
	{
		ServerID:      "airtable",
		DisplayName:   "Airtable",
		Category:      "Data",
		Endpoint:      "https://mcp.airtable.com/mcp",
		Transport:     "streamable-http",
		Domains:       []string{"airtable.com"},
		ReadOnlyTools: []string{"list_bases", "list_tables", "list_records", "get_record", "search_records"},
		WriteTools:    []string{"create_record", "update_record", "delete_record"},
		Description:   "Official Airtable Remote MCP for bases, tables, and structured records.",
	},
	{
		ServerID:      "shopify-admin",
		Aliases:       []string{"shopify"},
		DisplayName:   "Shopify Admin",
		Category:      "Commerce",
		Endpoint:      "https://setup.shopify.com/mcp",
		Transport:     "streamable-http",
		Domains:       []string{"admin.shopify.com"},
		ReadOnlyTools: []string{"get_products", "get_orders", "get_customers", "get_inventory"},
		WriteTools:    []string{"create_product", "update_product", "update_inventory", "fulfill_order"},
		Description:   "Official Shopify Admin Remote MCP for store products, orders, customers, and inventory.",
	},
	{
		ServerID:      "stripe",
		DisplayName:   "Stripe (Read-Only)",
		Category:      "Finance",
		Endpoint:      "https://mcp.stripe.com",
		Transport:     "streamable-http",
		Domains:       []string{"dashboard.stripe.com", "stripe.com"},
		ReadOnlyTools: []string{"list_customers", "list_invoices", "list_payment_intents", "retrieve_balance", "search_charges"},
		WriteTools:    []string{},
		ReadOnlyOnly:  true,
		Description:   "Official Stripe Remote MCP (strictly read-only billing, customers, and balances).",
	},
	{
		ServerID:      "square",
		DisplayName:   "Square",
		Category:      "Finance",
		Endpoint:      "https://mcp.squareup.com/sse",
		Transport:     "sse",
		Domains:       []string{"squareup.com"},
		ReadOnlyTools: []string{"list_catalog", "list_orders", "list_payments", "list_locations"},
		WriteTools:    []string{"create_order", "update_catalog", "create_payment"},
		Description:   "Official Square Remote MCP for catalog, orders, payments, and locations.",
	},
	{
		ServerID:      "paypal",
		DisplayName:   "PayPal",
		Category:      "Finance",
		Endpoint:      "https://mcp.paypal.com",
		Transport:     "streamable-http",
		Domains:       []string{"paypal.com"},
		ReadOnlyTools: []string{"list_transactions", "get_order", "list_invoices", "get_dispute"},
		WriteTools:    []string{"create_invoice", "create_order", "capture_order"},
		Description:   "Official PayPal Remote MCP for transactions, orders, invoices, and disputes.",
	},
	{
		ServerID:      "quickbooks",
		DisplayName:   "QuickBooks",
		Category:      "Finance",
		Endpoint:      "https://mcp.quickbooks.intuit.com/mcp",
		Transport:     "streamable-http",
		Domains:       []string{"quickbooks.intuit.com"},
		ReadOnlyTools: []string{"query_entities", "get_invoice", "get_report", "list_accounts"},
		WriteTools:    []string{"create_invoice", "create_bill", "update_customer"},
		Description:   "Official QuickBooks Remote MCP for accounting entities, invoices, reports, and accounts.",
	},
	{
		ServerID: "figma-canva",
		Aliases:  []string{"figma", "canva"},
		SubVendors: []VendorSubVendor{
			{ServerID: "figma", Endpoint: "https://mcp.figma.com/mcp"},
			{ServerID: "canva", Endpoint: "https://mcp.canva.com/mcp"},
		},
		DisplayName:   "Figma / Canva",
		Category:      "Design",
		Endpoint:      "https://mcp.figma.com/mcp",
		Transport:     "streamable-http",
		Domains:       []string{"figma.com", "canva.com"},
		ReadOnlyTools: []string{"get_file", "get_design", "list_designs", "export_node"},
		WriteTools:    []string{"create_design", "post_comment"},
		Description:   "Official Figma and Canva Remote MCP for design files, nodes, and exports.",
	},
	{
		ServerID: "ops-vendors",
		Aliases:  []string{"sentry", "cloudflare", "vercel", "netlify", "supabase", "neon"},
		SubVendors: []VendorSubVendor{
			{ServerID: "sentry", Endpoint: "https://mcp.sentry.dev/mcp"},
			{ServerID: "cloudflare", Endpoint: "https://bindings.mcp.cloudflare.com/mcp"},
			{ServerID: "vercel", Endpoint: "https://mcp.vercel.com"},
			{ServerID: "netlify", Endpoint: "https://netlify-mcp.netlify.app/mcp"},
			{ServerID: "supabase", Endpoint: "https://mcp.supabase.com/mcp"},
			{ServerID: "neon", Endpoint: "https://mcp.neon.tech/mcp"},
		},
		DisplayName:   "Ops Vendors (Sentry, Cloudflare, Vercel, Netlify, Supabase, Neon)",
		Category:      "Ops",
		Endpoint:      "https://mcp.sentry.dev/mcp",
		Transport:     "streamable-http",
		Domains:       []string{"sentry.io", "dash.cloudflare.com", "vercel.com", "netlify.com", "supabase.com", "neon.tech"},
		ReadOnlyTools: []string{"list_issues", "get_event", "list_workers", "list_deployments", "query_readonly", "list_branches"},
		WriteTools:    []string{"deploy", "run_migration", "delete_project", "resolve_issue"},
		Description:   "Official Ops Remote MCPs across Sentry, Cloudflare, Vercel, Netlify, Supabase, and Neon.",
	},
	{
		ServerID:      "mapbox",
		DisplayName:   "Mapbox",
		Category:      "Maps",
		Endpoint:      "https://mcp.mapbox.com/mcp",
		Transport:     "streamable-http",
		Domains:       []string{"mapbox.com"},
		ReadOnlyTools: []string{"geocode", "reverse_geocode", "directions", "isochrone", "matrix"},
		WriteTools:    []string{},
		ReadOnlyOnly:  true,
		Description:   "Official Mapbox Remote MCP for geocoding, directions, isochrones, and matrix routing.",
	},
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

// LookupOfficialVendorMCP finds a vendor by server id, alias, sub-vendor or HTTPS origin. The entry shares its lists with
// the catalog: do not change them.
func LookupOfficialVendorMCP(slugOrOriginOrAlias string) (OfficialVendorMCPEntry, bool) {
	needle := strings.ToLower(strings.TrimSpace(slugOrOriginOrAlias))
	if needle == "" {
		return OfficialVendorMCPEntry{}, false
	}
	originNeedle := normalizeHTTPSOrigin(needle)
	for _, entry := range officialVendorMCPCatalog {
		if entry.ServerID == needle {
			return entry, true
		}
		for _, alias := range entry.Aliases {
			if alias == needle {
				return entry, true
			}
		}
		for _, sv := range entry.SubVendors {
			if sv.ServerID == needle {
				return entry, true
			}
			if originNeedle != "" && normalizeHTTPSOrigin(sv.Endpoint) == originNeedle {
				return entry, true
			}
		}
		if originNeedle != "" && normalizeHTTPSOrigin(entry.Endpoint) == originNeedle {
			return entry, true
		}
	}
	return OfficialVendorMCPEntry{}, false
}

// vendorForServer finds the vendor behind a connected server, by slug and by origin. When the two name different
// vendors and one of them is read-only, the read-only one counts: a slug must not talk a server out of that lock.
func vendorForServer(slug, remoteOrigin string) (OfficialVendorMCPEntry, bool) {
	bySlug, okSlug := LookupOfficialVendorMCP(slug)
	byOrigin, okOrigin := LookupOfficialVendorMCP(remoteOrigin)
	if !okSlug || (okOrigin && byOrigin.ReadOnlyOnly && !bySlug.ReadOnlyOnly) {
		return byOrigin, okOrigin
	}
	return bySlug, true
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

// isReadOnlyByHints reports whether a server declares the tool read-only and not destructive. A missing hint is not
// a declaration.
func isReadOnlyByHints(tool CachedMCPToolSchema) bool {
	return tool.ReadOnlyHint != nil && *tool.ReadOnlyHint && (tool.DestructiveHint == nil || !*tool.DestructiveHint)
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

	entry, hasEntry := vendorForServer(cleanSlug, remoteOrigin)

	effectiveSlug := cleanSlug
	if effectiveSlug == "" && hasEntry {
		effectiveSlug = entry.ServerID
	}

	exactAllowed := false
	if allowedSet != nil && effectiveSlug != "" {
		exactAllowed = allowedSet[effectiveSlug+"/"+tool.Name]
	}

	if hasEntry && entry.ReadOnlyOnly {
		if containsString(entry.ReadOnlyTools, tool.Name) && isReadOnlyByHints(tool) {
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

	hintsReadOnly := isReadOnlyByHints(tool)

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
