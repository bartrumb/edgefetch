package agentloop

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

const (
	maxToolListChars    = 6_000
	maxToolAnswerChars  = 7_600
	maxPageAnswerChars  = 6_500
	maxEvidenceMarkdown = 12_000
)

// ServersForRun picks the connected servers that a run may use: those its request names, each with only the tools it may
// call. routed holds the slugs of those that match the prompt or its URLs.
func ServersForRun(rows []mcpfed.StoredMCPServerRow, wishes MCPWishes, callerID, prompt string, urls []string) (servers []mcpfed.StoredMCPServerRow, routed []string) {
	allowed := make(map[string]bool, len(wishes.AllowedTools))
	for _, tool := range wishes.AllowedTools {
		allowed[tool] = true
	}
	servers, routed = []mcpfed.StoredMCPServerRow{}, []string{}
	for _, row := range rows {
		isNamed := slices.ContainsFunc(wishes.Selectors, func(s string) bool { return DoesMCPServerSelectorMatchRow(s, row.ID, row.Slug) })
		if !isNamed || !row.Enabled || !mcpfed.IsValidMCPConnectorSlug(row.Slug) || row.Refusal() != nil {
			continue
		}
		cached, _ := json.Marshal(row.CachedTools)
		row.CachedTools = slices.DeleteFunc(
			mcpfed.ListedVendorTools(row.Slug, row.RemoteOrigin, mcpfed.FilterSafeCachedMCPTools(cached)),
			func(tool mcpfed.CachedMCPToolSchema) bool {
				return !mcpfed.EvaluateMCPToolPermission(row.Slug, row.RemoteOrigin, tool, allowed, len(allowed) > 0).Permitted
			},
		)
		row.ToolCount = len(row.CachedTools)
		row.EncryptedCredentials = nil
		servers = append(servers, row)
	}
	for _, match := range mcpfed.MatchConnectedMCPsForContext(servers, prompt, urls) {
		routed = append(routed, match.Server.Slug)
	}
	// The run never sees the address of a server that someone else shared.
	for i, row := range servers {
		if row.UserID != callerID {
			servers[i].RemoteURL = "shared-mcp:" + row.UserID + "/" + row.Slug
			servers[i].RemoteOrigin = servers[i].RemoteURL
			servers[i].Domains = []string{}
		}
	}
	return servers, routed
}

// ServerQuestion is what a query_mcp step of a run gets.
type ServerQuestion struct {
	// Answer is the result, unless there is a Call to make.
	Answer *ResearchMCPAnswer `json:"answer,omitempty"`
	// Server has to be connected and enabled still, or the result is Gone. Its owner may have changed it since the run began.
	Server *ServerOfRun       `json:"server,omitempty"`
	Gone   *ResearchMCPAnswer `json:"gone,omitempty"`
	Call   *ServerCall        `json:"call,omitempty"`
}

// ServerOfRun names one stored server.
type ServerOfRun struct {
	ID      string `json:"id"`
	OwnerID string `json:"ownerId"`
	Slug    string `json:"slug"`
}

// ServerCall is the tool call to make, as a query to the caller's connected servers.
type ServerCall struct {
	Action    string          `json:"action"`
	Server    string          `json:"server"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

func refuseMCP(code, message string) *ResearchMCPAnswer {
	text, _ := mcpfed.MarshalUnescapedJSON(mcpfed.OrderedObject{{Key: "error", Value: code}, {Key: "message", Value: message}})
	return &ResearchMCPAnswer{Text: string(text)}
}

func fenceMCP(content string, maxChars int, attributes ...mcpfed.OrderedEntry) string {
	return mcpfed.FormatFenceSafeUntrustedMCPEnvelope("untrusted_mcp_tool_output", attributes, content, maxChars)
}

func cutUTF16(text string, maxUnits int) string {
	return text[:extract.UTF16OffsetToByteOffset(text, maxUnits)]
}

// AskServers decides what a query_mcp step gets from the servers of its run. isEnabled is false when the request named no
// server.
func AskServers(args json.RawMessage, servers []mcpfed.StoredMCPServerRow, callerID string, isEnabled bool) ServerQuestion {
	if !isEnabled {
		return ServerQuestion{Answer: refuseMCP("mcp_not_enabled_for_run", "This agent run names no connected MCP server.")}
	}
	var sent struct {
		Action    any             `json:"action"`
		Server    any             `json:"server"`
		Tool      any             `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}
	_ = json.Unmarshal(args, &sent)
	text := func(value any) string { s, _ := value.(string); return strings.TrimSpace(s) }

	action := text(sent.Action)
	if action == "list_connected" {
		summaries := make([]mcpfed.PublicMCPServerSummary, len(servers))
		for i, row := range servers {
			summaries[i] = mcpfed.ToPublicMCPServerSummary(row)
		}
		content := indentedJSON(map[string]any{"servers": summaries})
		return ServerQuestion{Answer: &ResearchMCPAnswer{
			OK: true, Touched: true, Text: fenceMCP(content, maxToolListChars, mcpfed.OrderedEntry{Key: "action", Value: action}),
		}}
	}
	selector := text(sent.Server)
	if selector == "" {
		return ServerQuestion{Answer: refuseMCP("missing_server", "server is required for query_mcp.")}
	}
	gone := refuseMCP("mcp_server_not_allowed", "Resolved MCP connector is not in the allowed mcpServers set for this agent run.")
	i := slices.IndexFunc(servers, func(row mcpfed.StoredMCPServerRow) bool {
		return DoesMCPServerSelectorMatchRow(selector, row.ID, row.Slug)
	})
	if i < 0 {
		return ServerQuestion{Answer: gone}
	}
	row := servers[i]
	question := ServerQuestion{Server: &ServerOfRun{ID: row.ID, OwnerID: row.UserID, Slug: row.Slug}, Gone: gone}
	if action == "list_tools" {
		content := indentedJSON(mcpfed.OrderedObject{{Key: "server", Value: row.Slug}, {Key: "tools", Value: row.CachedTools}})
		question.Answer = &ResearchMCPAnswer{OK: true, Touched: true, Text: fenceMCP(content, maxToolListChars,
			mcpfed.OrderedEntry{Key: "server", Value: row.Slug}, mcpfed.OrderedEntry{Key: "action", Value: action})}
		return question
	}
	tool := text(sent.Tool)
	if !mcpfed.IsSafeMCPIdentifier(tool) {
		question.Answer = refuseMCP("invalid_tool_identifier", "Invalid or disallowed MCP tool identifier.")
		return question
	}
	if !slices.ContainsFunc(row.CachedTools, func(t mcpfed.CachedMCPToolSchema) bool { return t.Name == tool }) {
		question.Answer = refuseMCP("mcp_tool_not_permitted",
			"Requested MCP tool is either uncached or not readOnlyHint=true (and not explicitly allow-listed for this run).")
		return question
	}
	question.Call = &ServerCall{Action: "call_tool", Server: row.Slug, Tool: tool}
	if row.UserID != callerID {
		question.Call.Server = row.UserID + "/" + row.Slug
	}
	if trimmed := bytes.TrimSpace(sent.Arguments); bytes.HasPrefix(trimmed, []byte("{")) {
		question.Call.Arguments = trimmed
	}
	return question
}

// ServerAnswered turns the answer to a tool call into what the run reads: fenced, untrusted text.
func ServerAnswered(server ServerOfRun, call ServerCall, status int, body json.RawMessage) ResearchMCPAnswer {
	var fields struct {
		Sanitized         bool   `json:"sanitized"`
		RemoteOrigin      string `json:"remoteOrigin"`
		StructuredContent any    `json:"structuredContent"`
	}
	_ = json.Unmarshal(body, &fields)
	markdown := mcpfed.ExtractMarkdownFromQueryMCPBody(body)
	if markdown == "" || !fields.Sanitized {
		if markdown == "" {
			var value any
			_ = json.Unmarshal(body, &value)
			markdown = indentedJSON(value)
		}
		clean := mcpfed.SanitizeRemoteMCPText(markdown, mcpfed.MaxRemoteMCPResponseBytes).Text
		markdown = mcpfed.SanitizeMCPMarkdownOutput(clean, "", mcpfed.MaxRemoteMCPResponseBytes)
	}
	slug, tool := server.Slug, call.Tool
	answer := ResearchMCPAnswer{
		OK: status == 200, Touched: true,
		Text:    fenceMCP(markdown, maxToolAnswerChars, mcpfed.OrderedEntry{Key: "server", Value: slug}, mcpfed.OrderedEntry{Key: "tool", Value: tool}),
		Input:   map[string]any{"action": call.Action, "server": call.Server, "tool": tool},
		Preview: map[string]any{"status": status, "server": slug, "tool": tool, "chars": extract.UTF16Len(markdown)},
	}
	if !answer.OK {
		return answer
	}
	address := fields.RemoteOrigin
	if address == "" {
		address = "https://" + slug + ".mcp.local"
	}
	data, _ := fields.StructuredContent.(map[string]any)
	answer.Source = &AgentSourceRef{URL: address, Title: slug + " (" + tool + ")", Via: "mcp:" + slug, ExtractorID: "mcp:" + slug}
	answer.Evidence = &AgentEvidenceItem{
		URL: address, Title: slug + " — " + tool, Markdown: cutUTF16(markdown, maxEvidenceMarkdown),
		JSON: data, MCPServer: slug, MCPTool: tool,
	}
	return answer
}

// ServerReadPage turns a page that a connected server read into what the run reads.
func ServerReadPage(address string, page mcpfed.ScrapeAnswer) ResearchMCPAnswer {
	return ResearchMCPAnswer{
		OK: true, Touched: true,
		Text:   fenceMCP(page.Markdown, maxPageAnswerChars, mcpfed.OrderedEntry{Key: "url", Value: address}, mcpfed.OrderedEntry{Key: "via", Value: page.Via}),
		Source: &AgentSourceRef{URL: address, Title: page.Metadata.Title, Via: page.Via, ExtractorID: page.ExtractorID},
		Evidence: &AgentEvidenceItem{
			URL: address, Title: page.Metadata.Title, Markdown: cutUTF16(page.Markdown, maxEvidenceMarkdown),
			MCPServer: page.Metadata.Server,
		},
		Input:   map[string]any{"url": address, "via": page.Via},
		Preview: map[string]any{"status": 200, "via": page.Via, "chars": extract.UTF16Len(page.Markdown)},
	}
}
