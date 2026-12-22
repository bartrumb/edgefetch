package mcpfed

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

const (
	actionListConnected = "list_connected"
	actionListTools     = "list_tools"
	actionCallTool      = "call_tool"
)

// Query is what a caller asks of the servers a person has connected.
type Query struct {
	Action string `json:"action"`
	// Server is an ID, a slug or the reference of a shared server.
	Server    string          `json:"server"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	// Refresh asks the server again for what the hub has kept.
	Refresh bool `json:"refresh"`
	// AllowedTools holds exact "<slug>/<tool>" entries.
	AllowedTools []string `json:"allowedTools"`
	WriteConsent *bool    `json:"writeConsent,omitempty"`
}

// QueryReply answers a query.
type QueryReply struct {
	Status int           `json:"status"`
	Body   OrderedObject `json:"body"`
}

func refuseQuery(status int, code, message string, extra ...OrderedEntry) *QueryReply {
	body := OrderedObject{{Key: "ok", Value: false}, {Key: "visibility", Value: "private"}}
	body = append(body, extra...)
	return &QueryReply{status, append(body,
		OrderedEntry{Key: "error", Value: code},
		OrderedEntry{Key: "message", Value: message},
		OrderedEntry{Key: "sanitized", Value: true},
		OrderedEntry{Key: "fullySanitized", Value: true},
	)}
}

// ServerRefusal is why a server may not be used at all.
type ServerRefusal struct {
	Error   string `json:"error"`
	Message string `json:"message"`
	// Target is the site whose API is closed.
	Target string `json:"target,omitempty"`
}

// CommunityServerRefusal refuses a server of a public directory, which nobody has reviewed.
var CommunityServerRefusal = ServerRefusal{
	Error:   "community_mcp_vault_blocked",
	Message: "Community directory MCP servers (Smithery, Glama, PulseMCP) are untrusted and blocked from Vault credential access.",
}

// ServerIdentity is what is known about a server. The last three come from the directory that listed it.
type ServerIdentity struct {
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	RemoteURL    string `json:"remoteUrl"`
	RemoteOrigin string `json:"remoteOrigin"`
	TrustTier    string `json:"trustTier"`
	Untrusted    bool   `json:"untrusted"`
	Source       string `json:"source"`
}

// UnmarshalJSON reads an identity that a caller sent: a field of another type counts as absent.
func (s *ServerIdentity) UnmarshalJSON(data []byte) error {
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	text := func(name string) string { value, _ := fields[name].(string); return value }
	mark := fields["untrusted"]
	*s = ServerIdentity{
		Slug: text("slug"), Name: text("name"), RemoteURL: text("remoteUrl"), RemoteOrigin: text("remoteOrigin"),
		TrustTier: text("trustTier"), Untrusted: mark == true || mark == "true" || mark == "1", Source: text("source"),
	}
	return nil
}

// Refusal is why the server may not be used, or nil when it may: it stands in for a site with a closed API, or it comes
// from a community directory.
func (s ServerIdentity) Refusal() *ServerRefusal {
	if closed := CheckClosedAPIMCPTarget(s.Slug, s.Name, s.RemoteURL, s.RemoteOrigin); closed.Refused {
		return &ServerRefusal{Error: closed.Error, Message: closed.Guidance, Target: closed.Target}
	}
	if IsCommunityDirectoryMcpBlocked(s.Slug, s.Name, s.RemoteURL, s.RemoteOrigin, s.TrustTier, s.Untrusted, s.Source) {
		return &CommunityServerRefusal
	}
	return nil
}

// Refusal is why a stored server may not be used, or nil.
func (row StoredMCPServerRow) Refusal() *ServerRefusal {
	return ServerIdentity{
		Slug: row.Slug, Name: row.Name, RemoteURL: row.RemoteURL, RemoteOrigin: row.RemoteOrigin,
		TrustTier: row.TrustTier, Untrusted: row.Untrusted, Source: row.Source,
	}.Refusal()
}

func (r ServerRefusal) reply() *QueryReply {
	if r.Target == "" {
		return refuseQuery(403, r.Error, r.Message)
	}
	return refuseQuery(403, r.Error, r.Message, OrderedEntry{Key: "target", Value: r.Target}, OrderedEntry{Key: "guidance", Value: r.Message})
}

// ReadQuery checks a query before the hub looks for the server. allowedTools are entries that the hub adds to those of
// the query.
func ReadQuery(input, allowedTools json.RawMessage) (Query, *QueryReply) {
	var sent struct {
		Action       any             `json:"action"`
		Server       any             `json:"server"`
		Tool         any             `json:"tool"`
		Arguments    json.RawMessage `json:"arguments"`
		Refresh      any             `json:"refresh"`
		AllowedTools json.RawMessage `json:"allowedMcpTools"`
		WriteConsent any             `json:"writeConsent"`
	}
	_ = json.Unmarshal(input, &sent)
	text := func(value any) string { s, _ := value.(string); return strings.TrimSpace(s) }
	q := Query{Action: text(sent.Action), Server: text(sent.Server), Tool: text(sent.Tool), Arguments: json.RawMessage("{}"), Refresh: sent.Refresh == true}
	if sent.Action == nil {
		q.Action = actionListConnected
	}
	if strings.HasPrefix(string(sent.Arguments), "{") {
		q.Arguments = sent.Arguments
	}
	if sent.WriteConsent != nil {
		consents := sent.WriteConsent == true
		q.WriteConsent = &consents
	}
	q.AllowedTools = []string{}
	for _, list := range []json.RawMessage{allowedTools, sent.AllowedTools} {
		allowed, ok, code, message := ParseAllowedMCPTools(list)
		if !ok {
			return q, refuseQuery(400, code, message)
		}
		for _, tool := range allowed {
			if !slices.Contains(q.AllowedTools, tool) {
				q.AllowedTools = append(q.AllowedTools, tool)
			}
		}
	}
	switch q.Action {
	case actionListConnected:
		return q, nil
	case actionListTools, actionCallTool:
	default:
		return q, refuseQuery(400, "invalid_action", `action must be one of "list_connected", "list_tools", or "call_tool"`)
	}
	if q.Server == "" {
		return q, refuseQuery(400, "missing_server", "server id or slug is required for list_tools and call_tool")
	}
	if refusal := (ServerIdentity{Slug: q.Server, RemoteURL: q.Server}).Refusal(); refusal != nil {
		return q, refusal.reply()
	}
	return q, nil
}

// MissingScope is the scope that the caller needs for the query and does not have, or "".
func (q Query) MissingScope(hasScope func(string) bool) string {
	switch {
	case hasScope("mcp:call"):
		return ""
	case q.Action == actionListTools || q.Action == actionCallTool:
		return "mcp:call"
	case hasScope("crawl:read"):
		return ""
	}
	return "crawl:read"
}

// RefuseScope answers a query that the caller has no scope for, and is nil for any other.
func (q Query) RefuseScope(hasScope func(string) bool) *QueryReply {
	needed := q.MissingScope(hasScope)
	if needed == "" {
		return nil
	}
	return &QueryReply{Status: 403, Body: OrderedObject{
		{Key: "ok", Value: false}, {Key: "error", Value: "insufficient_scope"}, {Key: "required", Value: needed},
	}}
}

// NotConnected answers a query whose server the caller does not have.
func (q Query) NotConnected() *QueryReply {
	name := SanitizeConnectorText(q.Server, 80, "", false, nil).Text
	return refuseQuery(404, "mcp_server_not_connected", fmt.Sprintf(`No connected MCP server matching "%s" found for current user`, name))
}

// MaxConcurrentCallsPerUser caps simultaneous outbound federated MCP exchanges per user.
const MaxConcurrentCallsPerUser = 8

// ServerAccess says who asks a server, and through which hub.
type ServerAccess struct {
	CallerID    string `json:"callerId"`
	SelfHost    string `json:"selfHost"`
	ActiveCalls int    `json:"activeCalls,omitempty"`
	// VerifyRef asks Plan to confirm that q.Server matches row.ID or row.Slug case-insensitively (false when access policy resolved a shared ref).
	VerifyRef bool `json:"verifyRef,omitempty"`
	// MayUseLoopback is set by a hub whose operator runs servers on the same machine.
	MayUseLoopback bool `json:"-"`
}

// VirtualRequest is the request to a vendor's REST API that a tool call stands for.
type VirtualRequest struct {
	ServerID string `json:"serverId"`
	Method   string `json:"method"`
	URL      string `json:"url"`
	Body     string `json:"body,omitempty"`
}

// QueryPlan is an answer, or what the hub has to ask the server.
type QueryPlan struct {
	Reply *QueryReply `json:"reply,omitempty"`
	// URL and Origin of the server. Every request, redirect and message endpoint must have that origin.
	URL     string          `json:"url,omitempty"`
	Origin  string          `json:"origin,omitempty"`
	Virtual *VirtualRequest `json:"virtual,omitempty"`
	// CacheKey is set for a call that changes nothing, so that its answer may be kept. It is hashed before use.
	CacheKey string `json:"cacheKey,omitempty"`
}

// Plan decides what a query to a known server gets.
func (q Query) Plan(row StoredMCPServerRow, access ServerAccess) QueryPlan {
	refuse := func(status int, code, message string) QueryPlan {
		return QueryPlan{Reply: refuseQuery(status, code, message)}
	}
	if access.VerifyRef && !strings.EqualFold(row.ID, q.Server) && !strings.EqualFold(row.Slug, q.Server) {
		return QueryPlan{Reply: q.NotConnected()}
	}
	if !IsValidMCPConnectorSlug(row.Slug) {
		return refuse(400, "invalid_server_slug", `Connected MCP server has an invalid slug ("__" and unsafe characters are forbidden)`)
	}
	if !row.Enabled {
		return refuse(409, "mcp_server_disabled", fmt.Sprintf(`Connected MCP server "%s" is currently disabled`, row.Slug))
	}
	if refusal := row.Refusal(); refusal != nil {
		return QueryPlan{Reply: refusal.reply()}
	}
	plan := QueryPlan{URL: row.RemoteURL, Origin: row.RemoteOrigin}
	if !access.MayUseLoopback {
		address := IsSafePublicHTTPSURL(row.RemoteURL, access.SelfHost)
		if !address.OK {
			return refuse(400, "unsafe_remote_mcp_url", address.Reason)
		}
		if address.Origin != strings.ToLower(row.RemoteOrigin) {
			return refuse(400, "unsafe_remote_mcp_url", "Remote URL origin does not match pinned vault origin")
		}
		plan.URL, plan.Origin = address.Normalized, address.Origin
	}
	if server, isVirtual := VirtualServerForRow(row.Slug, row.RemoteURL, len(row.CachedTools)); isVirtual {
		return q.planVirtual(row, server, access, plan)
	}

	if q.Action == actionListTools {
		if !q.Refresh && len(row.CachedTools) > 0 {
			cached, _ := json.Marshal(row.CachedTools)
			tools := ListedVendorTools(row.Slug, row.RemoteOrigin, FilterSafeCachedMCPTools(cached))
			return QueryPlan{Reply: shared(toolListing(row.Slug, row.Domains, true, tools, cleanTools(tools, row, StructuredSanitizeOptions{})), row, access)}
		}
		if access.ActiveCalls >= MaxConcurrentCallsPerUser {
			return QueryPlan{Reply: q.ExchangeFailed(row, ExchangeFailure{
				Status:  429,
				Error:   "too_many_concurrent_mcp_queries",
				Message: fmt.Sprintf("Too many concurrent federated MCP requests (%d max per user).", MaxConcurrentCallsPerUser),
			}, nil, nil, access)}
		}
		return plan
	}
	if !IsSafeMCPIdentifier(q.Tool) {
		return refuse(400, "missing_tool", `Valid tool name (without "__") is required when action="call_tool"`)
	}
	cached, _ := json.Marshal(row.CachedTools)
	decision := DecideToolCall(ToolCallRequest{
		Slug: row.Slug, RemoteOrigin: row.RemoteOrigin, Tool: q.Tool, CachedTools: cached,
		AllowedTools: q.AllowedTools, WriteConsent: q.WriteConsent,
	})
	if !decision.Permitted {
		about := []OrderedEntry{{Key: "server", Value: row.Slug}, {Key: "tool", Value: q.Tool}}
		if decision.ReadOnlyOnly {
			about = append(about, OrderedEntry{Key: "readOnlyOnly", Value: true})
		}
		return QueryPlan{Reply: refuseQuery(403, decision.ErrorCode, decision.Reason, about...)}
	}
	if access.ActiveCalls >= MaxConcurrentCallsPerUser {
		return QueryPlan{Reply: q.ExchangeFailed(row, ExchangeFailure{
			Status:  429,
			Error:   "too_many_concurrent_mcp_queries",
			Message: fmt.Sprintf("Too many concurrent federated MCP requests (%d max per user).", MaxConcurrentCallsPerUser),
		}, nil, nil, access)}
	}
	if decision.ReadOnly {
		plan.CacheKey = q.cacheKey(row, access)
	}
	return plan
}

func (q Query) planVirtual(row StoredMCPServerRow, server VirtualServer, access ServerAccess, plan QueryPlan) QueryPlan {
	about := []OrderedEntry{{Key: "server", Value: row.Slug}}
	if q.Tool != "" {
		about = append(about, OrderedEntry{Key: "tool", Value: q.Tool})
	}
	// A person's own account is behind the token, so a row shared by someone else is not used here.
	if row.UserID != access.CallerID {
		message := fmt.Sprintf(`No connected MCP server matching "%s" found for current user`, row.Slug)
		return QueryPlan{Reply: refuseQuery(404, "mcp_server_not_connected", message, about...)}
	}
	if q.Action == actionListTools {
		clean := SanitizedConnectorStructuredResult{Value: server.Tools, Sanitized: true, FullySanitized: true}
		return QueryPlan{Reply: toolListing(row.Slug, server.Domains, false, server.Tools, clean)}
	}
	call := PlanVirtualCall(VirtualCallRequest{
		ServerID: server.ServerID, Slug: row.Slug, Tool: q.Tool, Arguments: q.Arguments,
		AllowedTools: q.AllowedTools, WriteConsent: q.WriteConsent,
	})
	if call.Error != "" {
		return QueryPlan{Reply: refuseQuery(call.Status, call.Error, call.Message, about...)}
	}
	plan.Virtual = &VirtualRequest{ServerID: server.ServerID, Method: call.Method, URL: call.URL, Body: call.Body}
	for _, tool := range server.Tools {
		if tool.Name == q.Tool && tool.ReadOnlyHint != nil && *tool.ReadOnlyHint {
			plan.CacheKey = q.cacheKey(row, access)
		}
	}
	return plan
}

// cacheKey separates callers, and the owners of two servers with one slug. It is "" when the call cannot be kept.
func (q Query) cacheKey(row StoredMCPServerRow, access ServerAccess) string {
	who := access.CallerID
	if row.UserID != who {
		who += "|" + row.UserID
	}
	key, err := BuildFederatedMCPCacheKey(who, row.Slug, q.Tool, q.Arguments)
	if err != nil {
		return ""
	}
	return key.Preimage
}

func cleanTools(tools []CachedMCPToolSchema, row StoredMCPServerRow, opts StructuredSanitizeOptions) SanitizedConnectorStructuredResult {
	opts.BaseURL = row.RemoteOrigin
	return cleanJSON(tools, opts)
}

// cleanJSON cleans a value of any Go type by way of its JSON.
func cleanJSON(value any, opts StructuredSanitizeOptions) SanitizedConnectorStructuredResult {
	text, err := MarshalUnescapedJSON(value)
	if err == nil {
		if value, err = ParseOrderedJSON(text, 128); err == nil {
			return SanitizeConnectorStructuredValue(value, opts)
		}
	}
	return SanitizedConnectorStructuredResult{Value: "[truncated]", Sanitized: true, Truncated: true, Triggers: []string{}}
}

func toolListing(slug string, domains []string, isCached bool, tools []CachedMCPToolSchema, clean SanitizedConnectorStructuredResult) *QueryReply {
	if domains == nil {
		domains = []string{}
	}
	return &QueryReply{200, OrderedObject{
		{Key: "ok", Value: true},
		{Key: "action", Value: actionListTools},
		{Key: "visibility", Value: "private"},
		{Key: "cached", Value: isCached},
		{Key: "server", Value: slug},
		{Key: "domains", Value: domains},
		{Key: "count", Value: len(tools)},
		{Key: "sanitized", Value: clean.Sanitized},
		{Key: "fullySanitized", Value: clean.FullySanitized},
		{Key: "tools", Value: clean.Value},
	}}
}

// ListedTools answers list_tools with what the server just sent. Tools is the list to keep for the server.
func ListedTools(row StoredMCPServerRow, sent []CachedMCPToolSchema, wasScrubbed bool, secret *VaultSecretPayload, access ServerAccess) (tools []CachedMCPToolSchema, reply *QueryReply) {
	tools = ListedVendorTools(row.Slug, row.RemoteOrigin, sent)
	clean := cleanTools(tools, row, StructuredSanitizeOptions{ApplyRedact: true, RedactSecret: secret})
	reply = toolListing(row.Slug, row.Domains, false, tools, clean)
	if wasScrubbed || clean.Detected {
		reply.Body.Set("promptInjectionScrubbed", true)
	}
	return tools, shared(reply, row, access)
}

// ExchangeFailed answers a query to a server that gave no answer.
func (q Query) ExchangeFailed(row StoredMCPServerRow, problem ExchangeFailure, secret *VaultSecretPayload, extraSecrets []string, access ServerAccess) *QueryReply {
	about := []OrderedEntry{{Key: "server", Value: row.Slug}}
	if q.Action == actionCallTool {
		about = append(about, OrderedEntry{Key: "tool", Value: q.Tool})
	}
	clean := SanitizeConnectorTextWithExtra(problem.Message, 400, row.RemoteOrigin, true, secret, extraSecrets...)
	reply := refuseQuery(problem.Status, problem.Error, clean.Text, about...)
	reply.Body.Set("sanitized", clean.Sanitized)
	reply.Body.Set("fullySanitized", clean.FullySanitized)
	return shared(reply, row, access)
}

func shared(reply *QueryReply, row StoredMCPServerRow, access ServerAccess) *QueryReply {
	reply.Body = HideSharedServer(reply.Body, row, access.CallerID)
	return reply
}

// HideSharedServer keeps the address of a server from a member whom its owner lets use it: the URL and origin become
// `shared-mcp:<owner>/<slug>`, and the domains go. The owner's own answer stays as it is.
func HideSharedServer(body OrderedObject, row StoredMCPServerRow, callerID string) OrderedObject {
	if row.UserID == callerID {
		return body
	}
	label := "shared-mcp:" + row.UserID + "/" + row.Slug
	text, err := MarshalUnescapedJSON(body)
	if err != nil {
		return refuseQuery(502, "mcp_answer_unreadable", "The answer of the shared server could not be read.").Body
	}
	for _, address := range []string{row.RemoteURL, row.RemoteOrigin} {
		if len(address) < 8 {
			continue
		}
		quoted, _ := MarshalUnescapedJSON(address)
		text = []byte(strings.ReplaceAll(string(text), strings.Trim(strings.TrimSpace(string(quoted)), `"`), label))
	}
	value, err := ParseOrderedJSON(text, 128)
	hidden, isObject := value.(OrderedObject)
	if err != nil || !isObject {
		return refuseQuery(502, "mcp_answer_unreadable", "The answer of the shared server could not be read.").Body
	}
	hidden.Delete("domains")
	hidden.Set("sharedBy", row.UserID)
	return hidden
}

// MayKeep reports whether the answer of a call that changes nothing may be given again for a while.
func (r QueryReply) MayKeep() bool {
	ok, _ := r.Body.GetBool("ok")
	isError, _ := r.Body.GetBool("isError")
	isClean, isStated := r.Body.GetBool("fullySanitized")
	return r.Status == 200 && ok && !isError && (isClean || !isStated)
}

// SharedServerSummary is a server of another person that the caller may use.
type SharedServerSummary struct {
	Ref      string `json:"ref"`
	SharedBy string `json:"sharedBy"`
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	// ToolCount counts the tools the owner's server has listed.
	ToolCount int `json:"toolCount"`
}

// ConnectedServers answers list_connected.
func ConnectedServers(callerID string, rows []StoredMCPServerRow, sharedServers []SharedServerSummary) QueryReply {
	own := make([]any, len(rows))
	for i, row := range rows {
		s := ToPublicMCPServerSummary(row)
		own[i] = OrderedObject{
			{Key: "slug", Value: s.Slug},
			{Key: "name", Value: s.Name},
			{Key: "remoteUrl", Value: s.RemoteURL},
			{Key: "transport", Value: s.Transport},
			{Key: "authType", Value: s.AuthType},
			{Key: "authSummary", Value: s.AuthSummary},
			{Key: "domains", Value: s.Domains},
			{Key: "autoRouteScrape", Value: s.AutoRouteScrape},
			{Key: "toolCount", Value: s.ToolCount},
			{Key: "enabled", Value: s.Enabled},
			{Key: "lastVerifiedAt", Value: s.LastVerifiedAt},
		}
	}
	clean := cleanJSON(own, StructuredSanitizeOptions{})
	body := OrderedObject{
		{Key: "ok", Value: true},
		{Key: "action", Value: actionListConnected},
		{Key: "visibility", Value: "private"},
		{Key: "userId", Value: callerID},
		{Key: "count", Value: len(rows)},
		{Key: "sanitized", Value: clean.Sanitized},
		{Key: "fullySanitized", Value: clean.FullySanitized},
		{Key: "servers", Value: clean.Value},
	}
	if len(sharedServers) > 0 {
		others := cleanJSON(sharedServers, StructuredSanitizeOptions{})
		body.Set("sanitized", clean.Sanitized && others.Sanitized)
		body.Set("fullySanitized", clean.FullySanitized && others.FullySanitized)
		body.Set("shared", others.Value)
	}
	return QueryReply{200, body}
}
