package hub

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

// TestMCPSessionSurvivesRedeploy covers a hub redeploy on the Go hub: a client that initialized against one
// hub process keeps calling tools after the hub restarts (a new RouteHandler, no shared state) without
// re-initializing. Listed tools must still run, and a tool name this build does not have must get a JSON-RPC error
// asking the client to re-initialize, never a bare "Unknown tool" result.
func TestMCPSessionSurvivesRedeploy(t *testing.T) {
	p := &AuthPrincipal{Authenticated: true, Kind: "oauth", UserID: "u1", Scopes: []string{"crawl:read", "crawl:fetch", "mcp:call"}}

	before := newRouteTestEnv(t, nil)
	recInit, initOut := doJSONReq(t, before.handler, "POST", "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "long-lived-client", "version": "1.0"}},
	}, nil, p)
	if recInit.Code != http.StatusOK || initOut["result"] == nil {
		t.Fatalf("initialize failed: %d %v", recInit.Code, initOut)
	}
	sessionHdrs := map[string]string{"Mcp-Protocol-Version": "2025-03-26", "Mcp-Session-Id": "pre-deploy-session-0001"}
	if sid := recInit.Header().Get("Mcp-Session-Id"); sid != "" {
		sessionHdrs["Mcp-Session-Id"] = sid
	}

	// Redeploy: a brand-new handler. The client replays its old session headers and does not re-initialize.
	after := newRouteTestEnv(t, nil)
	recCall, callOut := doJSONReq(t, after.handler, "POST", "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "find_extractors", "arguments": map[string]any{"query": "jobs"}},
	}, sessionHdrs, p)
	if recCall.Code != http.StatusOK || callOut["error"] != nil {
		t.Fatalf("listed tool failed after redeploy: %d %v", recCall.Code, callOut)
	}
	if strings.Contains(recCall.Body.String(), "Unknown tool") {
		t.Fatalf("listed tool answered Unknown tool after redeploy: %s", recCall.Body.String())
	}

	recUnknown, unknownOut := doJSONReq(t, after.handler, "POST", "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "retired_tool", "arguments": map[string]any{}},
	}, sessionHdrs, p)
	if recUnknown.Code != http.StatusOK {
		t.Fatalf("unknown tool: HTTP %d", recUnknown.Code)
	}
	if unknownOut["result"] != nil {
		t.Fatalf("unknown tool must be a JSON-RPC error, got result %v", unknownOut["result"])
	}
	errObj, _ := unknownOut["error"].(map[string]any)
	if code, _ := errObj["code"].(float64); code != -32602 {
		t.Fatalf("want error code -32602, got %v", errObj)
	}
	if msg, _ := errObj["message"].(string); !strings.Contains(strings.ToLower(msg), "re-initialize") {
		t.Fatalf("error message must ask to re-initialize, got %q", msg)
	}
	data, _ := errObj["data"].(map[string]any)
	if data["error"] != "unknown_tool" || data["tool"] != "retired_tool" || data["reinitialize"] != true {
		t.Fatalf("unexpected error data %v", data)
	}
	tools, _ := data["tools"].([]any)
	if !slices.Contains(tools, any("jobs")) {
		t.Fatalf("error data must list current tools, got %v", tools)
	}

	// The call aliases kept for older clients are not unknown.
	after.handler.pubCli = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return textResponse(r, http.StatusOK, `{"servers":[]}`), nil
	})}
	recAlias, aliasOut := doJSONReq(t, after.handler, "POST", "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": "discover_mcp_servers", "arguments": map[string]any{"query": "docs"}},
	}, sessionHdrs, p)
	if recAlias.Code != http.StatusOK || aliasOut["error"] != nil {
		t.Fatalf("alias discover_mcp_servers must still dispatch: %d %v", recAlias.Code, aliasOut)
	}
}
