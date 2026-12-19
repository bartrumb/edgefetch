package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// ExecuteFederatedMcpQuery answers a query to the MCP servers that the caller has connected.
func (h *RouteHandler) ExecuteFederatedMcpQuery(ctx context.Context, payload map[string]any, p AuthPrincipal) (map[string]any, int) {
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.mcp_query", 1, nil)
	reply := h.queryConnectedServers(ctx, payload, p)
	span.End(reply.Status < 400, "")
	body := map[string]any{}
	raw, _ := mcpfed.MarshalUnescapedJSON(reply.Body)
	_ = json.Unmarshal(raw, &body)
	return body, reply.Status
}

func (h *RouteHandler) queryConnectedServers(ctx context.Context, payload map[string]any, p AuthPrincipal) *mcpfed.QueryReply {
	input, _ := json.Marshal(payload)
	query, refusal := mcpfed.ReadQuery(input, nil)
	if needed := query.MissingScope(p.HasScope); needed != "" {
		return &mcpfed.QueryReply{Status: http.StatusForbidden, Body: mcpfed.OrderedObject{
			{Key: "ok", Value: false}, {Key: "error", Value: "insufficient_scope"}, {Key: "required", Value: needed},
		}}
	}
	if refusal != nil {
		return refusal
	}
	owner := p.EffectiveOwnerID()
	var servers []ConnectedMcpConfig
	if h.deps.ListConnectedMcp != nil {
		servers, _ = h.deps.ListConnectedMcp(ctx, owner)
	}
	rows := make([]mcpfed.StoredMCPServerRow, len(servers))
	for i, server := range servers {
		rows[i] = h.connectedRow(server, owner)
	}
	if query.Action == "list_connected" {
		reply := mcpfed.ConnectedServers(owner, rows, nil)
		return &reply
	}
	i := slices.IndexFunc(rows, func(row mcpfed.StoredMCPServerRow) bool {
		return strings.EqualFold(row.ID, query.Server) || strings.EqualFold(row.Slug, query.Server) || strings.EqualFold(row.Name, query.Server)
	})
	if i < 0 {
		return query.NotConnected()
	}
	return h.askConnectedServer(ctx, query, servers[i], rows[i], owner)
}

// connectedRow describes a connected server for the rules, without its credentials.
func (h *RouteHandler) connectedRow(c ConnectedMcpConfig, owner string) mcpfed.StoredMCPServerRow {
	origin := ""
	if address, err := url.Parse(strings.TrimSpace(c.EndpointURL)); err == nil && address.Host != "" {
		origin = strings.ToLower(address.Scheme + "://" + address.Host)
	}
	row := mcpfed.StoredMCPServerRow{
		ID: c.ID, UserID: owner, Slug: c.Slug, Name: c.Name, RemoteURL: c.EndpointURL, RemoteOrigin: origin,
		Transport: c.Transport, AuthType: c.AuthType, Domains: c.DomainPatterns, Enabled: c.Enabled,
		TrustTier: c.TrustTier, Untrusted: c.Untrusted, Source: c.Source, UpdatedAt: c.UpdatedAtMs,
	}
	if row.Slug == "" {
		row.Slug = mcpfed.NormalizeMCPConnectorSlug(firstNonEmpty(c.ID, c.Name))
	}
	convertJSON(c.ToolsCache, &row.CachedTools)
	row.ToolCount = len(row.CachedTools)
	if secret, ok := h.resolveMcpSecret(c, owner, origin); ok {
		row.AuthSummary = mcpfed.BuildMaskedAuthSummary(*secret)
	}
	return row
}

func (h *RouteHandler) askConnectedServer(ctx context.Context, query mcpfed.Query, server ConnectedMcpConfig, row mcpfed.StoredMCPServerRow, owner string) *mcpfed.QueryReply {
	address, err := url.Parse(strings.TrimSpace(row.RemoteURL))
	access := mcpfed.ServerAccess{
		CallerID: owner, SelfHost: hostOfURL(h.publicOriginOf(nil)),
		MayUseLoopback: err == nil && h.deps.OperatorClient != nil && isLoopbackHostnameOnly(address.Hostname()),
	}
	plan := query.Plan(row, access)
	if plan.Reply != nil {
		return plan.Reply
	}
	var extraSecrets []string
	if key := firstNonEmpty(h.deps.VaultMasterKey, h.getenv("VAULT_MASTER_KEY")); key != "" {
		extraSecrets = []string{key}
	}
	secret, ok := h.resolveMcpSecret(server, owner, plan.Origin)
	if !ok {
		problem := mcpfed.ExchangeFailure{Status: 500, Error: "vault_decryption_failed", Message: "The credentials of this server could not be read."}
		return query.ExchangeFailed(row, problem, nil, extraSecrets, access)
	}
	var rpc mcpfed.OrderedObject
	problem := &mcpfed.ExchangeFailure{Status: 501, Error: "virtual_server_unsupported", Message: "This hub cannot call the REST API of this service."}
	if plan.Virtual == nil {
		rpc, problem = h.sendConnectedRPC(ctx, plan, query, secret)
	}
	if problem != nil {
		return query.ExchangeFailed(row, *problem, secret, extraSecrets, access)
	}
	if query.Action == "call_tool" {
		status, body := mcpfed.SanitizeCallToolRPCResponseWithExtra(
			rpc, row.Slug, row.Name, plan.Origin, query.Tool, plan.Origin, access.SelfHost, false, secret, extraSecrets...)
		return &mcpfed.QueryReply{Status: status, Body: body}
	}
	listed := mcpfed.ReadToolList(nil, rpc, plan.Origin, secret)
	if listed.Problem != nil {
		return query.ExchangeFailed(row, *listed.Problem, secret, extraSecrets, access)
	}
	tools, reply := mcpfed.ListedTools(row, listed.Tools, listed.PromptInjectionScrubbed, secret, access)
	if h.deps.SaveConnectedMcpTools != nil && len(tools) > 0 {
		h.deps.SaveConnectedMcpTools(owner, server.ID, server.EndpointURL, tools)
	}
	return reply
}

const connectedRPCID = "fed-1"

// sendConnectedRPC sends one request to a server over Streamable HTTP, and finds the message that answers it.
func (h *RouteHandler) sendConnectedRPC(ctx context.Context, plan mcpfed.QueryPlan, query mcpfed.Query, secret *mcpfed.VaultSecretPayload) (mcpfed.OrderedObject, *mcpfed.ExchangeFailure) {
	headers, ok, message := mcpfed.BuildPinnedOutboundHeaders(secret, plan.Origin, "")
	if !ok {
		return nil, &mcpfed.ExchangeFailure{Status: 502, Error: "origin_pin_violation", Message: message}
	}
	rpc := map[string]any{"jsonrpc": "2.0", "id": connectedRPCID, "method": "tools/list", "params": map[string]any{}}
	if query.Action == "call_tool" {
		rpc["method"], rpc["params"] = "tools/call", map[string]any{"name": query.Tool, "arguments": query.Arguments}
	}
	body, _ := json.Marshal(rpc)
	ctx, cancel := context.WithTimeout(ctx, mcpfed.RemoteMCPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, plan.URL, bytes.NewReader(body))
	if err != nil {
		return nil, &mcpfed.ExchangeFailure{Status: 400, Error: "unsafe_remote_mcp_url", Message: "The server's address is invalid."}
	}
	for _, header := range headers {
		if value, ok := header.Value.(string); ok {
			req.Header.Set(header.Key, value)
		}
	}
	unreachable := func(err error) *mcpfed.ExchangeFailure {
		return &mcpfed.ExchangeFailure{Status: 502, Error: "remote_mcp_unreachable", Message: err.Error()}
	}
	resp, err := h.safeOutboundClientFor(req.URL).Do(req)
	if err != nil {
		return nil, unreachable(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, &mcpfed.ExchangeFailure{Status: 401, Error: "remote_mcp_unauthorized", Message: "Remote MCP server rejected credentials (HTTP 401 Unauthorized)"}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, mcpfed.MaxRemoteMCPResponseBytes+1))
	if err != nil {
		return nil, unreachable(err)
	}
	if len(raw) > mcpfed.MaxRemoteMCPResponseBytes {
		return nil, &mcpfed.ExchangeFailure{Status: 502, Error: "remote_mcp_response_too_large", Message: "Remote MCP response exceeded the 4 MiB limit of an exchange"}
	}
	answer, _, found := mcpfed.ParseRemoteJSONRPCBody(string(raw), resp.Header.Get("Content-Type"), mcpfed.RPCID{Present: true, Str: connectedRPCID})
	if !found {
		return nil, &mcpfed.ExchangeFailure{Status: 502, Error: "remote_mcp_invalid_jsonrpc", Message: "Remote MCP server did not return a valid JSON-RPC 2.0 response matching request id"}
	}
	return answer, nil
}

// resolveMcpSecret opens the credentials of a connected server.
func (h *RouteHandler) resolveMcpSecret(c ConnectedMcpConfig, ownerID, remoteOrigin string) (*mcpfed.VaultSecretPayload, bool) {
	if c.SealedAuth != "" {
		opened := mcpfed.UnsealVaultCredentials(mcpfed.UnsealVaultParams{
			VaultMasterKey: firstNonEmpty(h.deps.VaultMasterKey, h.getenv("VAULT_MASTER_KEY")),
			UserID:         ownerID, RemoteOrigin: remoteOrigin, RemoteURL: c.EndpointURL, Ciphertext: c.SealedAuth,
		})
		if !opened.OK {
			return nil, false
		}
		secret, err := mcpfed.ParseVaultSecretPayloadObject(opened.Payload)
		return &secret, err == nil
	}
	secret := &mcpfed.VaultSecretPayload{Kind: "none", PinnedOrigin: remoteOrigin}
	if len(c.PlainHeaders) > 0 {
		secret.Kind = "headers"
		for _, name := range slices.Sorted(maps.Keys(c.PlainHeaders)) {
			secret.Headers.Set(name, c.PlainHeaders[name])
		}
	}
	return secret, true
}
