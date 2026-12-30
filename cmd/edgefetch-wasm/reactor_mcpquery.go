package main

import (
	"encoding/json"
	"slices"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

// queriedServer is a query with the stored server it goes to.
type queriedServer struct {
	Query  mcpfed.Query              `json:"query"`
	Row    mcpfed.StoredMCPServerRow `json:"row"`
	Access mcpfed.ServerAccess       `json:"access"`
}

// handleMcpQueryRPC answers queries to connected MCP servers, and the steps of an agent run that use them.
func handleMcpQueryRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "mcp_query_open":
		var p struct {
			Input        json.RawMessage `json:"input"`
			AllowedTools json.RawMessage `json:"allowedTools"`
			// Scopes is set when nothing has checked the scopes of the caller yet.
			Scopes []string `json:"scopes"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		query, reply := mcpfed.ReadQuery(p.Input, p.AllowedTools)
		if p.Scopes != nil {
			if missing := query.RefuseScope(func(scope string) bool { return slices.Contains(p.Scopes, scope) }); missing != nil {
				reply = missing
			}
		}
		return map[string]any{"query": query, "reply": reply}, true, nil

	case "mcp_query_not_connected":
		var p mcpfed.Query
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return p.NotConnected(), true, nil

	case "mcp_query_plan":
		var p queriedServer
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return p.Query.Plan(p.Row, p.Access), true, nil

	case "mcp_query_connected":
		var p struct {
			CallerID string                       `json:"callerId"`
			Rows     []mcpfed.StoredMCPServerRow  `json:"rows"`
			Shared   []mcpfed.SharedServerSummary `json:"shared"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return mcpfed.ConnectedServers(p.CallerID, p.Rows, p.Shared), true, nil

	case "mcp_query_listed":
		var p struct {
			queriedServer
			Tools       []mcpfed.CachedMCPToolSchema `json:"tools"`
			WasScrubbed bool                         `json:"wasScrubbed"`
			Secret      json.RawMessage              `json:"secret"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		tools, reply := mcpfed.ListedTools(p.Row, p.Tools, p.WasScrubbed, decodeOptionalVaultSecret(p.Secret), p.Access)
		return map[string]any{"tools": tools, "reply": reply}, true, nil

	case "mcp_query_failed":
		var p struct {
			queriedServer
			Problem      mcpfed.ExchangeFailure `json:"problem"`
			Secret       json.RawMessage        `json:"secret"`
			ExtraSecrets []string               `json:"extraSecrets"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return p.Query.ExchangeFailed(p.Row, p.Problem, decodeOptionalVaultSecret(p.Secret), p.ExtraSecrets, p.Access), true, nil

	case "mcp_exchange_failed":
		var p struct {
			Failure    string `json:"failure"`
			HTTPStatus int    `json:"httpStatus"`
			// Thrown is the error of a connection that broke.
			Thrown string                     `json:"thrown"`
			Origin string                     `json:"origin"`
			Secret *mcpfed.VaultSecretPayload `json:"secret"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		if p.Failure == "" {
			return map[string]any{"problem": mcpfed.ServerUnreachable(p.Thrown, p.Origin, p.Secret)}, true, nil
		}
		return map[string]any{"problem": mcpfed.ExchangeFailed(p.Failure, p.HTTPStatus)}, true, nil

	case "mcp_server_address":
		var p struct {
			Base     string `json:"base"`
			Address  string `json:"address"`
			Origin   string `json:"origin"`
			SelfHost string `json:"selfHost"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"url": mcpfed.ServerAddress(p.Base, p.Address, p.Origin, p.SelfHost)}, true, nil

	case "agent_mcp_servers":
		var p struct {
			Rows     []mcpfed.StoredMCPServerRow `json:"rows"`
			Wishes   agentloop.MCPWishes         `json:"wishes"`
			CallerID string                      `json:"callerId"`
			Prompt   string                      `json:"prompt"`
			URLs     []string                    `json:"urls"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		servers, routed := agentloop.ServersForRun(p.Rows, p.Wishes, p.CallerID, p.Prompt, p.URLs)
		return map[string]any{"servers": servers, "routed": routed}, true, nil

	case "agent_mcp_ask":
		var p struct {
			Args      json.RawMessage             `json:"args"`
			Servers   []mcpfed.StoredMCPServerRow `json:"servers"`
			CallerID  string                      `json:"callerId"`
			IsEnabled bool                        `json:"isEnabled"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return agentloop.AskServers(p.Args, p.Servers, p.CallerID, p.IsEnabled), true, nil

	case "agent_mcp_page":
		var p struct {
			URL  string              `json:"url"`
			Page mcpfed.ScrapeAnswer `json:"page"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return agentloop.ServerReadPage(p.URL, p.Page), true, nil
	}
	return nil, false, nil
}

// handleMcpQueryRawRPC takes the answers of servers, which can be large, as text.
func handleMcpQueryRawRPC(op string, meta json.RawMessage, text string) (any, bool, error) {
	switch op {
	case "mcp_query_scraped":
		var p struct {
			Plan   mcpfed.ScrapeMCPPlan `json:"plan"`
			Status int                  `json:"status"`
		}
		if err := json.Unmarshal(meta, &p); err != nil {
			return nil, true, err
		}
		page, ok := p.Plan.Answer(p.Status, json.RawMessage(text))
		if !ok {
			return map[string]any{"page": nil}, true, nil
		}
		return map[string]any{"page": page}, true, nil

	case "mcp_server_sse_endpoint":
		var m struct {
			Ended *bool `json:"ended"`
		}
		if len(meta) > 0 {
			if err := json.Unmarshal(meta, &m); err != nil {
				return nil, true, err
			}
		}
		if m.Ended != nil {
			address, found, consumed := mcpfed.SSEEndpointStream(text, *m.Ended)
			return map[string]any{"address": address, "found": found, "consumed": consumed}, true, nil
		}
		address, found := mcpfed.SSEEndpoint(text)
		return map[string]any{"address": address, "found": found}, true, nil

	case "mcp_server_tools":
		var p struct {
			Initialized mcpfed.OrderedObject `json:"initialized"`
			Origin      string               `json:"origin"`
			Secret      json.RawMessage      `json:"secret"`
		}
		if err := json.Unmarshal(meta, &p); err != nil {
			return nil, true, err
		}
		var listed mcpfed.OrderedObject
		if err := listed.UnmarshalJSON([]byte(text)); err != nil {
			return nil, true, err
		}
		return mcpfed.ReadToolList(p.Initialized, listed, p.Origin, decodeOptionalVaultSecret(p.Secret)), true, nil

	case "agent_mcp_answered":
		var p struct {
			Server agentloop.ServerOfRun `json:"server"`
			Call   agentloop.ServerCall  `json:"call"`
			Status int                   `json:"status"`
		}
		if err := json.Unmarshal(meta, &p); err != nil {
			return nil, true, err
		}
		return agentloop.ServerAnswered(p.Server, p.Call, p.Status, json.RawMessage(text)), true, nil
	}
	return nil, false, nil
}
