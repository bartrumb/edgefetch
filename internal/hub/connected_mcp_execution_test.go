package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

func fullMCPPrincipal(userID, role string) *AuthPrincipal {
	return &AuthPrincipal{
		Authenticated: true,
		Role:          role,
		UserID:        userID,
		Scopes:        []string{"crawl:read", "crawl:fetch", "mcp:call"},
	}
}

func jsonHTTPResp(r *http.Request, status int, hdr http.Header, body any) *http.Response {
	b, _ := json.Marshal(body)
	if hdr == nil {
		hdr = http.Header{}
	}
	if hdr.Get("Content-Type") == "" {
		hdr.Set("Content-Type", "application/json")
	}
	return &http.Response{
		StatusCode: status,
		Header:     hdr,
		Body:       io.NopCloser(strings.NewReader(string(b))),
		Request:    r,
	}
}

func TestConnectedMcpSharedSessionRetryAndConcurrency(t *testing.T) {
	t.Run("shared-mcp hides origin on list and executes with session-expired initialize retry", func(t *testing.T) {
		var mu sync.Mutex
		var methods []string
		var sessionHeaders []string
		callCount := 0

		cli := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				var req struct {
					JSONRPC string         `json:"jsonrpc"`
					ID      any            `json:"id"`
					Method  string         `json:"method"`
					Params  map[string]any `json:"params"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				mu.Lock()
				methods = append(methods, req.Method)
				sessionHeaders = append(sessionHeaders, r.Header.Get("Mcp-Session-Id"))
				mu.Unlock()

				switch req.Method {
				case "initialize":
					hdr := http.Header{"Mcp-Session-Id": []string{"sess-fresh-123"}}
					return jsonHTTPResp(r, http.StatusOK, hdr, map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]any{
							"protocolVersion": "2025-11-25",
							"capabilities":    map[string]any{},
							"serverInfo":      map[string]any{"name": "demo", "version": "1.0"},
						},
					}), nil
				case "tools/call":
					mu.Lock()
					callCount++
					mu.Unlock()
					if r.Header.Get("Mcp-Session-Id") != "sess-fresh-123" {
						return jsonHTTPResp(r, http.StatusNotFound, nil, map[string]any{
							"jsonrpc": "2.0",
							"id":      req.ID,
							"error":   map[string]any{"code": -32000, "message": "Session not found or expired"},
						}), nil
					}
					return jsonHTTPResp(r, http.StatusOK, nil, map[string]any{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]any{
							"content": []map[string]any{
								{"type": "text", "text": "Shared issue details for ENG-42"},
							},
						},
					}), nil
				default:
					return jsonHTTPResp(r, http.StatusOK, nil, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}}), nil
				}
			}),
		}

		rte := newRouteTestEnv(t, cli)
		rte.handler.pubCli = cli
		rte.handler.deps.ListConnectedMcp = func(_ context.Context, _ string) ([]ConnectedMcpConfig, error) {
			return []ConnectedMcpConfig{{
				ID:             "srv_shared_1",
				UserID:         "owner",
				Slug:           "team-linear",
				Name:           "Team Linear",
				EndpointURL:    "https://mcp.linear.app/mcp",
				Enabled:        true,
				DomainPatterns: []string{"linear.app"},
				ToolsCache:     []map[string]any{{"name": "get_issue", "description": "Read issue", "readOnlyHint": true}},
			}}, nil
		}

		member := fullMCPPrincipal("gh_member", "member")
		listOut, listStatus := rte.handler.ExecuteFederatedMcpQuery(context.Background(), map[string]any{"action": "list_connected"}, *member)
		if listStatus != http.StatusOK || listOut["ok"] != true {
			t.Fatalf("list_connected status=%d body=%v", listStatus, listOut)
		}
		listJSON, _ := json.Marshal(listOut)
		if strings.Contains(string(listJSON), "https://mcp.linear.app") {
			t.Fatalf("shared server remote URL leaked to non-owner: %s", listJSON)
		}
		if !strings.Contains(string(listJSON), `"ref":"owner/team-linear"`) || !strings.Contains(string(listJSON), `"sharedBy":"owner"`) {
			t.Fatalf("expected shared server summary without leaked URL in list, got: %s", listJSON)
		}

		callOut, callStatus := rte.handler.ExecuteFederatedMcpQuery(context.Background(), map[string]any{
			"action":    "call_tool",
			"server":    "shared-mcp:owner/team-linear",
			"tool":      "get_issue",
			"arguments": map[string]any{"id": "ENG-42"},
		}, *member)
		if callStatus != http.StatusOK || callOut["ok"] != true {
			t.Fatalf("call_tool status=%d body=%v", callStatus, callOut)
		}
		callJSON, _ := json.Marshal(callOut)
		if !strings.Contains(string(callJSON), "ENG-42") {
			t.Fatalf("expected tool result text, got %s", callJSON)
		}
		if callCount != 2 {
			t.Fatalf("expected initial tools/call + retry after initialize, got %d calls (methods=%v sessions=%v)", callCount, methods, sessionHeaders)
		}
	})

	t.Run("virtual REST connector executes through keyed fetch and sanitizes output", func(t *testing.T) {
		var sawAuth string
		var sawPath string
		cli := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/robots.txt" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader("User-agent: *\nAllow: /\n")),
						Request:    r,
					}, nil
				}
				sawAuth = r.Header.Get("Authorization")
				sawPath = r.URL.Path
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"id":999,"firstname":"Ada","lastname":"Lovelace"}`)),
					Request:    r,
				}, nil
			}),
		}

		rte := newRouteTestEnv(t, cli)
		rte.handler.pubCli = cli
		rte.handler.deps.ListConnectedMcp = func(_ context.Context, _ string) ([]ConnectedMcpConfig, error) {
			return []ConnectedMcpConfig{{
				ID:               "srv_strava_1",
				UserID:           "owner",
				Slug:             "strava",
				Name:             "Strava",
				EndpointURL:      "https://www.strava.com/api/v3",
				AuthType:         "oauth2",
				OAuthAccessToken: "strava-secret-token-777",
				Enabled:          true,
			}}, nil
		}

		owner := fullMCPPrincipal("owner", "owner")
		out, status := rte.handler.ExecuteFederatedMcpQuery(context.Background(), map[string]any{
			"action": "call_tool",
			"server": "strava",
			"tool":   "get_athlete",
		}, *owner)
		if status != http.StatusOK || out["ok"] != true {
			t.Fatalf("virtual REST status=%d body=%v", status, out)
		}
		if sawAuth != "Bearer strava-secret-token-777" || sawPath != "/api/v3/athlete" {
			t.Fatalf("auth=%q path=%q", sawAuth, sawPath)
		}
		raw, _ := json.Marshal(out)
		if !strings.Contains(string(raw), "Ada") {
			t.Fatalf("expected athlete payload in response, got %s", raw)
		}
		if strings.Contains(string(raw), "strava-secret-token-777") {
			t.Fatalf("OAuth token leaked in response: %s", raw)
		}
	})

	t.Run("MaxConcurrentCallsPerUser rejects excess concurrent calls with 429", func(t *testing.T) {
		started := make(chan struct{}, 10)
		release := make(chan struct{})
		cli := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				started <- struct{}{}
				<-release
				var req struct {
					ID any `json:"id"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				return jsonHTTPResp(r, http.StatusOK, nil, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}},
				}), nil
			}),
		}

		rte := newRouteTestEnv(t, cli)
		rte.handler.pubCli = cli
		rte.handler.deps.ListConnectedMcp = func(_ context.Context, _ string) ([]ConnectedMcpConfig, error) {
			return []ConnectedMcpConfig{{
				ID:          "srv_conc",
				UserID:      "owner",
				Slug:        "slow-mcp",
				Name:        "Slow MCP",
				EndpointURL: "https://slow.mcp.example/mcp",
				Enabled:     true,
				ToolsCache:  []map[string]any{{"name": "read_item", "readOnlyHint": true}},
			}}, nil
		}

		owner := fullMCPPrincipal("owner", "owner")
		limit := mcpfed.MaxConcurrentCallsPerUser
		var wg sync.WaitGroup
		for range limit {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _ = rte.handler.ExecuteFederatedMcpQuery(context.Background(), map[string]any{
					"action": "call_tool",
					"server": "slow-mcp",
					"tool":   "read_item",
				}, *owner)
			}()
		}
		for range limit {
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				close(release)
				t.Fatal("timed out waiting for concurrent MCP calls to start")
			}
		}

		out, status := rte.handler.ExecuteFederatedMcpQuery(context.Background(), map[string]any{
			"action": "call_tool",
			"server": "slow-mcp",
			"tool":   "read_item",
		}, *owner)
		close(release)
		wg.Wait()

		if status != http.StatusTooManyRequests || strField(out["error"]) != "too_many_concurrent_mcp_queries" {
			t.Fatalf("expected 429 too_many_concurrent_mcp_queries, got status=%d body=%v", status, out)
		}
	})
}

func TestConnectedMcpScrapeRoutingAcrossV1V2MCPAndAgent(t *testing.T) {
	var mcpCalls atomic.Int32
	cli := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			var req struct {
				ID     any            `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Method == "tools/call" {
				mcpCalls.Add(1)
				return jsonHTTPResp(r, http.StatusOK, nil, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "text", "text": "# Issue ENG-77\n\nResolved via connected MCP server."},
						},
					},
				}), nil
			}
			return jsonHTTPResp(r, http.StatusOK, nil, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}}), nil
		}),
	}

	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if !strings.Contains(string(b), "Resolved via connected MCP server.") {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"q1","type":"function","function":{"name":"query_mcp","arguments":"{\"action\":\"call_tool\",\"server\":\"linear\",\"tool\":\"get_issue\",\"arguments\":{\"url\":\"https://linear.app/team/issue/ENG-77\"}}"}}]}}]}`)
			return
		}
		_, _ = io.WriteString(w, says("ENG-77 was resolved via connected MCP server."))
	}))
	defer llmSrv.Close()

	rte := newRouteTestEnv(t, llmSrv.Client())
	rte.handler.pubCli = cli
	rte.handler.deps.DispatchFetch = nil // prove connected-MCP scrape routing works without a node
	rte.env["EDGEFETCH_LLM_PROVIDER"] = "ollama"
	rte.env["EDGEFETCH_LLM_BASE_URL"] = llmSrv.URL + "/v1"
	rte.env["EDGEFETCH_LLM_MODEL"] = "m"
	rte.handler.deps.ListConnectedMcp = func(_ context.Context, _ string) ([]ConnectedMcpConfig, error) {
		return []ConnectedMcpConfig{{
			ID:              "srv_linear_1",
			UserID:          "owner",
			Slug:            "linear",
			Name:            "Linear",
			EndpointURL:     "https://mcp.linear.app/mcp",
			Enabled:         true,
			AutoRouteScrape: true,
			DomainPatterns:  []string{"linear.app"},
			ToolsCache: []map[string]any{{
				"name":         "get_issue",
				"description":  "Fetch a Linear issue by URL",
				"readOnlyHint": true,
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"url": map[string]any{"type": "string"},
					},
				},
			}},
		}}, nil
	}

	owner := fullMCPPrincipal("owner", "owner")

	// 1. /v1/scrape auto-routes to connected MCP server and marks visibility private.
	rec1, body1 := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{
		"url": "https://linear.app/team/issue/ENG-77",
	}, nil, owner)
	if rec1.Code != http.StatusOK || body1["ok"] != true || body1["visibility"] != "private" {
		t.Fatalf("/v1/scrape connected MCP failed: status=%d body=%v", rec1.Code, body1)
	}
	if !strings.Contains(strField(body1["markdown"]), "Resolved via connected MCP server.") {
		t.Fatalf("/v1/scrape markdown = %q", body1["markdown"])
	}

	// 2. /v2/scrape (Firecrawl compat) routes to connected MCP server with mcp:call scope.
	rec2, body2 := doJSONReq(t, rte.handler, "POST", "/v2/scrape", map[string]any{
		"url": "https://linear.app/team/issue/ENG-77",
	}, nil, owner)
	if rec2.Code != http.StatusOK || body2["success"] != true || body2["visibility"] != "private" {
		t.Fatalf("/v2/scrape connected MCP failed: status=%d body=%v", rec2.Code, body2)
	}

	// 3. MCP tool `scrape` passes principal through and routes to connected MCP server.
	mcpOut, _, mcpStatus := rte.handler.ExecuteScrape(WithPrincipal(context.Background(), *owner), ScrapeRequest{
		URL: "https://linear.app/team/issue/ENG-77",
	}, nil, owner.EffectiveOwnerID())
	if mcpStatus != http.StatusOK || mcpOut["ok"] != true || mcpOut["visibility"] != "private" {
		t.Fatalf("MCP scrape connected MCP failed: status=%d body=%v", mcpStatus, mcpOut)
	}

	// 4. /v1/agent with mcpServers invokes query_mcp and completes.
	rec4, body4 := doJSONReq(t, rte.handler, "POST", "/v1/agent", map[string]any{
		"prompt":     "Check ENG-77 status in Linear",
		"mcpServers": []string{"linear"},
	}, nil, owner)
	if rec4.Code != http.StatusOK || body4["status"] != "completed" {
		t.Fatalf("/v1/agent connected MCP failed: status=%d body=%v", rec4.Code, body4)
	}
	if !strings.Contains(strField(body4["markdown"]), "ENG-77") {
		t.Fatalf("/v1/agent markdown = %q", body4["markdown"])
	}
	if mcpCalls.Load() < 4 {
		t.Fatalf("expected at least 4 connected MCP calls across v1/v2/mcp/agent, got %d", mcpCalls.Load())
	}
}
