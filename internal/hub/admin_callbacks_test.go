package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/hub/hubauth"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

func TestNumberEventsIsStableAcrossPolls(t *testing.T) {
	older := []map[string]any{{"ts": int64(5)}, {"ts": int64(5)}, {"ts": 4.0}} // newest first
	newer := append([]map[string]any{{"ts": int64(5)}}, map[string]any{"ts": int64(5)}, map[string]any{"ts": int64(5)}, map[string]any{"ts": 4.0})
	numberEvents(older)
	numberEvents(newer)
	for i, want := range []int64{5001, 5000, 4000} {
		if older[i]["id"] != want || newer[i+1]["id"] != want {
			t.Errorf("event %d: %v, then %v; want %d", i, older[i]["id"], newer[i+1]["id"], want)
		}
	}
	if newer[0]["id"] != int64(5002) {
		t.Errorf("new event: %v", newer[0]["id"])
	}
}

func TestConnectorTestFromTheForm(t *testing.T) {
	var auth string
	asked := 0
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		auth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":"fed-1","result":{"tools":[{"name":"look_up","description":"x","inputSchema":{"type":"object"}}]}}`)
	}))
	defer remote.Close()
	s := &Server{routes: NewRouteHandler(RouteDeps{
		OperatorClient: remote.Client(), Getenv: func(string) string { return "" },
		SaveConnectedMcpTools: func(string, string, string, []mcpfed.CachedMCPToolSchema) { t.Error("an unsaved connector was saved") },
	})}
	member := hubauth.Principal{Authenticated: true, UserID: "gh_2", Role: "member"}

	out, status := s.testConnector(context.Background(), member, "unsaved", &hubauth.ConnectedMcpServer{
		Name: "acme", RemoteURL: remote.URL + "/mcp", Headers: map[string]string{"Authorization": "Bearer secret-1"},
	})
	if status != http.StatusOK || out["ok"] != true || out["toolCount"] != 1 || auth != "Bearer secret-1" {
		b, _ := json.Marshal(out)
		t.Errorf("%d %s (authorization %q)", status, b, auth)
	}
	if s.routes.deps.SaveConnectedMcpTools == nil {
		t.Error("testConnector mutated s.routes.deps.SaveConnectedMcpTools")
	}
	if out, status := s.testConnector(context.Background(), member, "mcp_1", nil); status != http.StatusNotFound || out["ok"] != false {
		t.Errorf("a connector the caller does not have: %d %v", status, out)
	}

	// A saved connector is asked again, however fresh its stored list is.
	saved := ConnectedMcpConfig{
		ID: "mcp_3", Slug: "acme", Name: "acme", EndpointURL: remote.URL + "/mcp", Enabled: true,
		ToolsCache: []map[string]any{{"name": "old_1"}, {"name": "old_2"}},
	}
	s.routes = NewRouteHandler(RouteDeps{
		OperatorClient: remote.Client(), Getenv: func(string) string { return "" },
		ListConnectedMcp: func(context.Context, string) ([]ConnectedMcpConfig, error) { return []ConnectedMcpConfig{saved}, nil },
	})
	before := asked
	if out, status := s.testConnector(context.Background(), member, "mcp_3", nil); status != http.StatusOK || out["toolCount"] != 1 || asked != before+1 {
		t.Errorf("a saved connector: %d %v (asked %d times)", status, out, asked-before)
	}
}
