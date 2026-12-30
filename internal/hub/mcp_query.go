package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// ExecuteFederatedMcpQuery answers a query to the MCP servers that the caller has connected.
func (h *RouteHandler) ExecuteFederatedMcpQuery(ctx context.Context, payload map[string]any, p AuthPrincipal) (map[string]any, int) {
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.mcp_query", 1, nil)
	reply := h.queryConnectedServers(ctx, payload, p, "")
	span.End(reply.Status < 400, "")
	body := map[string]any{}
	raw, _ := mcpfed.MarshalUnescapedJSON(reply.Body)
	_ = json.Unmarshal(raw, &body)
	return body, reply.Status
}

func (h *RouteHandler) activeMCPCalls(owner string) int {
	h.mcpCallsMu.Lock()
	defer h.mcpCallsMu.Unlock()
	return h.mcpCallsByUser[owner]
}

func (h *RouteHandler) acquireMCPCall(owner string) bool {
	h.mcpCallsMu.Lock()
	defer h.mcpCallsMu.Unlock()
	if h.mcpCallsByUser == nil {
		h.mcpCallsByUser = make(map[string]int)
	}
	if h.mcpCallsByUser[owner] >= mcpfed.MaxConcurrentCallsPerUser {
		return false
	}
	h.mcpCallsByUser[owner]++
	return true
}

func (h *RouteHandler) releaseMCPCall(owner string) {
	h.mcpCallsMu.Lock()
	defer h.mcpCallsMu.Unlock()
	if n := h.mcpCallsByUser[owner]; n <= 1 {
		delete(h.mcpCallsByUser, owner)
	} else {
		h.mcpCallsByUser[owner] = n - 1
	}
}

func (h *RouteHandler) connectedRows(servers []ConnectedMcpConfig, callerOwner string) []mcpfed.StoredMCPServerRow {
	rows := make([]mcpfed.StoredMCPServerRow, len(servers))
	for i, server := range servers {
		rows[i] = h.connectedRow(server, callerOwner)
	}
	return rows
}

func matchConnectedServer(rows []mcpfed.StoredMCPServerRow, owner, rawRef string) (idx int, ambiguous bool) {
	ref := strings.TrimSpace(rawRef)
	if ref == "" {
		return -1, false
	}
	// 1. Caller's own servers win first.
	for i, row := range rows {
		if row.UserID != owner {
			continue
		}
		if strings.EqualFold(row.ID, ref) || strings.EqualFold(row.Slug, ref) || strings.EqualFold(row.Name, ref) {
			return i, false
		}
	}
	// 2. Shared servers: accept "shared-mcp:<owner>/<slug>", "<owner>/<slug>", or unambiguous "<slug>"/"<id>"/"<name>".
	clean := ref
	if len(clean) >= len("shared-mcp:") && strings.EqualFold(clean[:len("shared-mcp:")], "shared-mcp:") {
		clean = strings.TrimSpace(clean[len("shared-mcp:"):])
	}
	if strings.Contains(clean, "/") {
		ownerPart, slugPart, ok := mcpfed.ParseSharedServerRef(clean)
		if !ok {
			return -1, false
		}
		for i, row := range rows {
			if row.UserID == owner {
				continue
			}
			if row.UserID == ownerPart && strings.EqualFold(row.Slug, slugPart) {
				return i, false
			}
		}
		return -1, false
	}
	matched := -1
	for i, row := range rows {
		if row.UserID == owner {
			continue
		}
		if strings.EqualFold(row.ID, clean) || strings.EqualFold(row.Slug, clean) || strings.EqualFold(row.Name, clean) {
			if matched >= 0 {
				return -1, true
			}
			matched = i
		}
	}
	return matched, false
}

func (h *RouteHandler) queryConnectedServers(ctx context.Context, payload map[string]any, p AuthPrincipal, baseURLOverride string) *mcpfed.QueryReply {
	input, _ := json.Marshal(payload)
	query, refusal := mcpfed.ReadQuery(input, nil)
	if missing := query.RefuseScope(p.HasScope); missing != nil {
		return missing
	}
	if refusal != nil {
		return refusal
	}
	owner := p.EffectiveOwnerID()
	var servers []ConnectedMcpConfig
	if h.deps.ListConnectedMcp != nil {
		var err error
		servers, err = h.deps.ListConnectedMcp(ctx, owner)
		if err != nil {
			return &mcpfed.QueryReply{
				Status: http.StatusServiceUnavailable,
				Body: mcpfed.OrderedObject{
					{Key: "ok", Value: false},
					{Key: "visibility", Value: "private"},
					{Key: "error", Value: "storage_unavailable"},
					{Key: "message", Value: "Connected MCP server storage is temporarily unavailable."},
					{Key: "sanitized", Value: true},
					{Key: "fullySanitized", Value: true},
				},
			}
		}
	}
	rows := h.connectedRows(servers, owner)
	if query.Action == "list_connected" {
		ownRows := make([]mcpfed.StoredMCPServerRow, 0, len(rows))
		var sharedList []mcpfed.SharedServerSummary
		for _, row := range rows {
			if row.UserID == owner {
				ownRows = append(ownRows, row)
			} else {
				sharedList = append(sharedList, mcpfed.SharedServerSummary{
					Ref:       row.UserID + "/" + row.Slug,
					SharedBy:  row.UserID,
					Slug:      row.Slug,
					Name:      row.Name,
					Enabled:   row.Enabled,
					ToolCount: row.ToolCount,
				})
			}
		}
		reply := mcpfed.ConnectedServers(owner, ownRows, sharedList)
		return &reply
	}
	i, ambiguous := matchConnectedServer(rows, owner, query.Server)
	if ambiguous {
		return &mcpfed.QueryReply{
			Status: http.StatusConflict,
			Body: mcpfed.OrderedObject{
				{Key: "ok", Value: false},
				{Key: "visibility", Value: "private"},
				{Key: "error", Value: "ambiguous_shared_server"},
				{Key: "message", Value: `More than one shared MCP server uses that slug; pass "<ownerUserId>/<slug>".`},
				{Key: "sanitized", Value: true},
				{Key: "fullySanitized", Value: true},
			},
		}
	}
	if i < 0 {
		return query.NotConnected()
	}
	return h.askConnectedServer(ctx, query, servers[i], rows[i], owner, baseURLOverride)
}

// connectedRow describes a connected server for the rules, without its credentials.
func (h *RouteHandler) connectedRow(c ConnectedMcpConfig, callerOwner string) mcpfed.StoredMCPServerRow {
	rowOwner := firstNonEmpty(c.UserID, callerOwner)
	origin := ""
	if address, err := url.Parse(strings.TrimSpace(c.EndpointURL)); err == nil && address.Host != "" {
		origin = strings.ToLower(address.Scheme + "://" + address.Host)
	}
	row := mcpfed.StoredMCPServerRow{
		ID: c.ID, UserID: rowOwner, Slug: c.Slug, Name: c.Name, RemoteURL: c.EndpointURL, RemoteOrigin: origin,
		Transport: c.Transport, AuthType: c.AuthType, Domains: c.DomainPatterns, AutoRouteScrape: c.AutoRouteScrape,
		Enabled: c.Enabled, TrustTier: c.TrustTier, Untrusted: c.Untrusted, Source: c.Source, UpdatedAt: c.UpdatedAtMs,
	}
	if row.Slug == "" {
		row.Slug = mcpfed.NormalizeMCPConnectorSlug(firstNonEmpty(c.ID, c.Name))
	}
	convertJSON(c.ToolsCache, &row.CachedTools)
	row.ToolCount = len(row.CachedTools)
	if secret, fail := h.resolveMcpSecret(c, rowOwner, origin); fail == nil {
		row.AuthSummary = mcpfed.BuildMaskedAuthSummary(*secret)
	}
	return row
}

func (h *RouteHandler) askConnectedServer(ctx context.Context, query mcpfed.Query, server ConnectedMcpConfig, row mcpfed.StoredMCPServerRow, owner, baseURLOverride string) *mcpfed.QueryReply {
	address, err := url.Parse(strings.TrimSpace(row.RemoteURL))
	access := mcpfed.ServerAccess{
		CallerID:       owner,
		SelfHost:       hostOfURL(h.publicOriginOf(nil)),
		ActiveCalls:    h.activeMCPCalls(owner),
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
	if !h.acquireMCPCall(owner) {
		return query.ExchangeFailed(row, mcpfed.ExchangeFailure{
			Status:  http.StatusTooManyRequests,
			Error:   "too_many_concurrent_mcp_queries",
			Message: fmt.Sprintf("Too many concurrent federated MCP requests (%d max per user).", mcpfed.MaxConcurrentCallsPerUser),
		}, nil, extraSecrets, access)
	}
	defer h.releaseMCPCall(owner)

	secret, fail := h.resolveMcpSecret(server, row.UserID, plan.Origin)
	if fail != nil {
		return query.ExchangeFailed(row, *fail, nil, extraSecrets, access)
	}
	if plan.Virtual != nil {
		return h.callVirtualConnectedServer(ctx, query, row, plan, secret, extraSecrets, access)
	}
	rpc, problem := h.sendConnectedRPC(ctx, plan, query, secret, access)
	if problem != nil {
		return query.ExchangeFailed(row, *problem, secret, extraSecrets, access)
	}
	if query.Action == "call_tool" {
		sanitizeBase := firstNonEmpty(baseURLOverride, plan.Origin)
		status, body := mcpfed.SanitizeCallToolRPCResponseWithExtra(
			rpc, row.Slug, row.Name, plan.Origin, query.Tool, sanitizeBase, access.SelfHost, false, secret, extraSecrets...)
		body = mcpfed.HideSharedServer(body, row, owner)
		return &mcpfed.QueryReply{Status: status, Body: body}
	}
	listed := mcpfed.ReadToolList(nil, rpc, plan.Origin, secret)
	if listed.Problem != nil {
		return query.ExchangeFailed(row, *listed.Problem, secret, extraSecrets, access)
	}
	tools, reply := mcpfed.ListedTools(row, listed.Tools, listed.PromptInjectionScrubbed, secret, access)
	if h.deps.SaveConnectedMcpTools != nil && len(tools) > 0 {
		h.deps.SaveConnectedMcpTools(row.UserID, server.ID, server.EndpointURL, tools)
	}
	return reply
}

func (h *RouteHandler) callVirtualConnectedServer(
	ctx context.Context,
	query mcpfed.Query,
	row mcpfed.StoredMCPServerRow,
	plan mcpfed.QueryPlan,
	secret *mcpfed.VaultSecretPayload,
	extraSecrets []string,
	access mcpfed.ServerAccess,
) *mcpfed.QueryReply {
	cred, credFail := mcpfed.ResolveVirtualRESTCredential(secret, "", plan.Virtual.ServerID)
	if credFail != nil {
		return query.ExchangeFailed(row, *credFail, secret, extraSecrets, access)
	}
	extraHeaders := map[string]string{}
	for _, e := range cred.Extra {
		if v, ok := e.Value.(string); ok {
			extraHeaders[e.Key] = v
		}
	}
	reply := h.fetchWithOfficialAPIKey(ctx, keyedFetchParams{
		URL:          plan.Virtual.URL,
		APIKey:       cred.APIKey,
		Injection:    extract.OfficialAPIKeyInjection{Kind: "header", Name: cred.Header, Prefix: cred.Prefix},
		Method:       plan.Virtual.Method,
		Body:         plan.Virtual.Body,
		ExtraHeaders: extraHeaders,
		ExtraSecrets: extraSecrets,
		UserAgent:    firstNonEmpty(h.getenv("USER_AGENT"), h.getenv("EDGEFETCH_USER_AGENT")),
		SelfHost:     access.SelfHost,
		TimeoutMs:    float64(mcpfed.RemoteMCPTimeoutMs),
	})
	if !reply.OK {
		return query.ExchangeFailed(row, mcpfed.ExchangeFailure{
			Status:  reply.Status,
			Error:   reply.Error,
			Message: reply.Message,
		}, secret, append(extraSecrets, cred.APIKey), access)
	}
	allExtra := make([]string, 0, len(extraSecrets)+1)
	allExtra = append(allExtra, extraSecrets...)
	allExtra = append(allExtra, cred.APIKey)
	status, body := mcpfed.SanitizeVirtualRESTAnswer(
		reply.Body, row.Slug, row.Name, plan.Origin, query.Tool, access.SelfHost, secret, allExtra...)
	body = mcpfed.HideSharedServer(body, row, access.CallerID)
	return &mcpfed.QueryReply{Status: status, Body: body}
}

const connectedRPCID = "fed-1"

// sendConnectedRPC sends one request to a server over Streamable HTTP, retrying once after an MCP `initialize`
// handshake when the remote server reports a missing or expired session.
func (h *RouteHandler) sendConnectedRPC(
	ctx context.Context,
	plan mcpfed.QueryPlan,
	query mcpfed.Query,
	secret *mcpfed.VaultSecretPayload,
	access mcpfed.ServerAccess,
) (mcpfed.OrderedObject, *mcpfed.ExchangeFailure) {
	ctx, cancel := context.WithTimeout(ctx, mcpfed.RemoteMCPTimeout)
	defer cancel()

	rpc := map[string]any{"jsonrpc": "2.0", "id": connectedRPCID, "method": "tools/list", "params": map[string]any{}}
	if query.Action == "call_tool" {
		rpc["method"], rpc["params"] = "tools/call", map[string]any{"name": query.Tool, "arguments": query.Arguments}
	}
	body, _ := json.Marshal(rpc)

	answer, respStatus, _, rawText, problem := h.sendSingleConnectedRPC(ctx, plan, body, connectedRPCID, "", secret, access)
	needsInit := (problem == nil && mcpfed.AsksForSession(answer)) ||
		(problem != nil && (respStatus == http.StatusBadRequest || respStatus == http.StatusNotFound) && looksLikeSessionExpired(rawText))
	if !needsInit {
		return answer, problem
	}

	initObj := append(mcpfed.OrderedObject{{Key: "jsonrpc", Value: "2.0"}}, mcpfed.InitializeRPC(agent.Version)...)
	initBody, _ := mcpfed.MarshalUnescapedJSON(initObj)
	_, _, sessionID, _, initProblem := h.sendSingleConnectedRPC(ctx, plan, initBody, "ef-init-1", "", secret, access)
	if initProblem != nil {
		if problem != nil {
			return nil, problem
		}
		return answer, nil
	}
	retryAnswer, _, _, _, retryProblem := h.sendSingleConnectedRPC(ctx, plan, body, connectedRPCID, sessionID, secret, access)
	return retryAnswer, retryProblem
}

func looksLikeSessionExpired(rawText string) bool {
	lower := strings.ToLower(rawText)
	return strings.Contains(lower, "session") || (strings.Contains(lower, "not") && strings.Contains(lower, "initialized"))
}

func (h *RouteHandler) sendSingleConnectedRPC(
	ctx context.Context,
	plan mcpfed.QueryPlan,
	body []byte,
	expectedID, sessionID string,
	secret *mcpfed.VaultSecretPayload,
	access mcpfed.ServerAccess,
) (answer mcpfed.OrderedObject, status int, nextSessionID string, rawText string, problem *mcpfed.ExchangeFailure) {
	headers, ok, message := mcpfed.BuildPinnedOutboundHeaders(secret, plan.Origin, sessionID)
	if !ok {
		return nil, 0, "", "", &mcpfed.ExchangeFailure{Status: 502, Error: "origin_pin_violation", Message: message}
	}
	unreachable := func(err error) *mcpfed.ExchangeFailure {
		return mcpfed.ServerUnreachable(err.Error(), plan.Origin, secret)
	}
	curURL := plan.URL
	for redirects := 0; ; redirects++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, curURL, bytes.NewReader(body))
		if err != nil {
			return nil, 0, "", "", &mcpfed.ExchangeFailure{Status: 400, Error: "unsafe_remote_mcp_url", Message: "The server's address is invalid."}
		}
		for _, header := range headers {
			if value, ok := header.Value.(string); ok {
				req.Header.Set(header.Key, value)
			}
		}
		resp, err := noRedirectClient(h.safeOutboundClientFor(req.URL)).Do(req)
		if err != nil {
			return nil, 0, "", "", unreachable(err)
		}
		status = resp.StatusCode
		if resp.StatusCode == http.StatusUnauthorized {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			return nil, status, "", "", mcpfed.ExchangeFailed("unauthorized", 0)
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if redirects == 0 && (resp.StatusCode == http.StatusTemporaryRedirect || resp.StatusCode == http.StatusPermanentRedirect) {
				next := resolvePinnedRedirect(curURL, loc, plan.Origin, access.SelfHost, access.MayUseLoopback)
				if next != "" {
					curURL = next
					continue
				}
			}
			return nil, status, "", "", mcpfed.ExchangeFailed("redirect", resp.StatusCode)
		}
		nextSessionID = strings.TrimSpace(resp.Header.Get("Mcp-Session-Id"))
		if nextSessionID == "" {
			nextSessionID = sessionID
		}
		raw, rErr := io.ReadAll(io.LimitReader(resp.Body, mcpfed.MaxRemoteMCPResponseBytes+1))
		_ = resp.Body.Close()
		if rErr != nil {
			return nil, status, nextSessionID, "", unreachable(rErr)
		}
		if len(raw) > mcpfed.MaxRemoteMCPResponseBytes {
			return nil, status, nextSessionID, "", mcpfed.ExchangeFailed("too_large", 0)
		}
		rawText = string(raw)
		parsed, tooDeep, found := mcpfed.ParseRemoteJSONRPCBody(rawText, resp.Header.Get("Content-Type"), mcpfed.RPCID{Present: true, Str: expectedID})
		switch {
		case found:
			return parsed, status, nextSessionID, rawText, nil
		case tooDeep:
			return nil, status, nextSessionID, rawText, mcpfed.ExchangeFailed("too_deep", 0)
		case resp.StatusCode >= 300:
			return nil, status, nextSessionID, rawText, mcpfed.ExchangeFailed("http", resp.StatusCode)
		}
		return nil, status, nextSessionID, rawText, mcpfed.ExchangeFailed("no_reply", 0)
	}
}

func resolvePinnedRedirect(baseURL, location, origin, selfHost string, mayUseLoopback bool) string {
	if !mayUseLoopback {
		return mcpfed.ServerAddress(baseURL, location, origin, selfHost)
	}
	base, err := url.Parse(baseURL)
	if err != nil || strings.TrimSpace(location) == "" {
		return ""
	}
	to, err := base.Parse(strings.TrimSpace(location))
	if err != nil || to.Host == "" {
		return ""
	}
	if !strings.EqualFold(to.Scheme+"://"+to.Host, origin) {
		return ""
	}
	return to.String()
}

// tryScrapeViaConnectedMcp reads targetURL through a matching connected MCP server (own or shared), returning false
// when the caller lacks `mcp:call`, no server matches, or the tool returns no usable text.
func (h *RouteHandler) tryScrapeViaConnectedMcp(
	ctx context.Context,
	p AuthPrincipal,
	targetURL, query string,
	preferMCP bool,
	allowedServerIDs map[string]bool,
	allowedTools []string,
) (*mcpfed.ScrapeAnswer, bool) {
	if !p.HasScope("mcp:call") || h.deps.ListConnectedMcp == nil || strings.TrimSpace(targetURL) == "" {
		return nil, false
	}
	owner := p.EffectiveOwnerID()
	servers, err := h.deps.ListConnectedMcp(ctx, owner)
	if err != nil || len(servers) == 0 {
		return nil, false
	}
	allRows := h.connectedRows(servers, owner)
	// Own servers first; drop shared servers whose slug collides with an own or earlier shared server.
	callable := make([]mcpfed.StoredMCPServerRow, 0, len(allRows))
	refBySlug := map[string]string{}
	seenSlugs := map[string]bool{}
	for _, row := range allRows {
		if row.UserID != owner {
			continue
		}
		slugLower := strings.ToLower(row.Slug)
		callable = append(callable, row)
		if !seenSlugs[slugLower] {
			seenSlugs[slugLower] = true
			refBySlug[slugLower] = row.Slug
		}
	}
	for _, row := range allRows {
		if row.UserID == owner {
			continue
		}
		slugLower := strings.ToLower(row.Slug)
		if seenSlugs[slugLower] {
			continue
		}
		seenSlugs[slugLower] = true
		callable = append(callable, row)
		refBySlug[slugLower] = row.UserID + "/" + row.Slug
	}
	if len(callable) == 0 {
		return nil, false
	}
	allowedToolsMap := make(map[string]bool, len(allowedTools))
	for _, t := range allowedTools {
		allowedToolsMap[t] = true
	}
	plan := mcpfed.SelectScrapeMCPCandidate(
		callable,
		targetURL,
		query,
		preferMCP,
		len(allowedServerIDs) > 0,
		allowedServerIDs,
		allowedToolsMap,
		hostOfURL(h.publicOriginOf(nil)),
		owner,
	)
	if !plan.Matched {
		return nil, false
	}
	ref := refBySlug[strings.ToLower(plan.ServerSlug)]
	if ref == "" {
		ref = plan.ServerSlug
	}
	argsMap := map[string]any{}
	if rawArgs, mErr := mcpfed.MarshalUnescapedJSON(plan.ToolArguments); mErr == nil {
		_ = json.Unmarshal(rawArgs, &argsMap)
	}
	callPayload := map[string]any{
		"action":    "call_tool",
		"server":    ref,
		"tool":      plan.ToolName,
		"arguments": argsMap,
	}
	if len(allowedTools) > 0 {
		callPayload["allowedMcpTools"] = allowedTools
	}
	reply := h.queryConnectedServers(ctx, callPayload, p, plan.SafeForwardURL)
	rawBody, err := mcpfed.MarshalUnescapedJSON(reply.Body)
	if err != nil {
		return nil, false
	}
	page, ok := plan.Answer(reply.Status, rawBody)
	if !ok {
		return nil, false
	}
	return &page, true
}

// resolveMcpSecret opens the credentials of a connected server.
func (h *RouteHandler) resolveMcpSecret(c ConnectedMcpConfig, ownerID, remoteOrigin string) (*mcpfed.VaultSecretPayload, *mcpfed.ExchangeFailure) {
	if c.SealedAuth != "" {
		opened := mcpfed.UnsealVaultCredentials(mcpfed.UnsealVaultParams{
			VaultMasterKey: firstNonEmpty(h.deps.VaultMasterKey, h.getenv("VAULT_MASTER_KEY")),
			UserID:         ownerID, RemoteOrigin: remoteOrigin, RemoteURL: c.EndpointURL, Ciphertext: c.SealedAuth,
		})
		if !opened.OK {
			status := firstPositiveStatus(opened.Status, 500)
			errCode := firstNonEmpty(opened.Error, "vault_decryption_failed")
			msg := firstNonEmpty(opened.Message, "The credentials of this server could not be read.")
			return nil, &mcpfed.ExchangeFailure{Status: status, Error: errCode, Message: msg}
		}
		secret, err := mcpfed.ParseVaultSecretPayloadObject(opened.Payload)
		if err != nil {
			return nil, &mcpfed.ExchangeFailure{Status: 500, Error: "vault_decryption_failed", Message: "The credentials of this server could not be read."}
		}
		return &secret, nil
	}
	if tok := strings.TrimSpace(c.OAuthAccessToken); tok != "" {
		return &mcpfed.VaultSecretPayload{
			Kind:         "oauth2",
			PinnedOrigin: strings.ToLower(remoteOrigin),
			OAuth:        &mcpfed.VaultSecretOAuth{AccessToken: tok},
		}, nil
	}
	none := mcpfed.NoneSecret(remoteOrigin)
	secret := &none
	if len(c.PlainHeaders) > 0 {
		secret.Kind = "headers"
		for _, name := range slices.Sorted(maps.Keys(c.PlainHeaders)) {
			secret.Headers.Set(name, c.PlainHeaders[name])
		}
	}
	return secret, nil
}
