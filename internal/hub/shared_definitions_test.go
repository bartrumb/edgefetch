package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/docs"
)

func TestEveryListedToolCanBeCalled(t *testing.T) {
	for _, name := range CanonicalMCPToolNames {
		if !isDispatchableMCPTool(name) || requiredScopeForMCPTool(name, nil) == "" {
			t.Errorf("%s is listed but cannot be called", name)
		}
	}
}

// Every operation the Go hub describes must reach a handler, not the router's not_found.
func TestGoHubServesEveryOperationItDescribes(t *testing.T) {
	const token = "test-caller-token-0123456789abcdef"
	srv := NewServer(Config{CallerToken: token, AgentToken: "test-agent-token-0123456789abcdef", DataDir: t.TempDir()})
	defer srv.Close()
	var spec struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal([]byte(hubOpenAPITemplate()), &spec); err != nil {
		t.Fatal(err)
	}
	pathParam := regexp.MustCompile(`\{[^}]+\}`)
	for path, operations := range spec.Paths {
		for method := range operations {
			req := httptest.NewRequest(strings.ToUpper(method), "http://127.0.0.1"+pathParam.ReplaceAllString(path, "missing"), strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			unrouted := rec.Code == http.StatusNotFound && strings.TrimSpace(rec.Body.String()) == `{"error":"not_found"}`
			if unrouted || rec.Code == http.StatusMethodNotAllowed {
				t.Errorf("%s %s is described but not served (%d)", strings.ToUpper(method), path, rec.Code)
			}
		}
	}
	for _, path := range cloudflareOnlyPaths {
		if !strings.Contains(string(docs.OpenAPI), `"`+path+`"`) {
			t.Errorf("%s is not in docs/openapi.json", path)
		}
	}
}
