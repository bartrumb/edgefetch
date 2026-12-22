package hub

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/docs"
	"github.com/bartrumb/edgefetch/v2/internal/mcpserver"
)

// requiredMCPToolMentions lists facts both hubs must state in docs/mcp-tools.json: `<tool>` checks the tool
// description, `<tool>.<property>` checks that property's description.
var requiredMCPToolMentions = map[string][]string{
	"jobs": {"coverage", "complete", "boardSource"},
	"search.rerank": {
		"cohere/rerank-5-fast",
		"cohere/rerank-5-pro",
		"cohere/rerank-4-fast",
		"cohere/rerank-4-pro",
		"cohere/rerank-v3.5",
		"mongodb/rerank-2.5",
		"mongodb/rerank-2.5-lite",
		"voyage/",
		"voyageai/",
	},
}

// mcpSchemaPropertyPaths mirrors schemaPropertyPaths in hub/test/mcp-schema-parity.test.ts: top-level property names
// plus one level of nesting (`obj.key`, `arr[].key`), sorted.
func mcpSchemaPropertyPaths(schema map[string]any) []string {
	out := []string{}
	props, _ := schema["properties"].(map[string]any)
	for key, raw := range props {
		out = append(out, key)
		prop, _ := raw.(map[string]any)
		switch prop["type"] {
		case "object":
			if sub, ok := prop["properties"].(map[string]any); ok {
				for k := range sub {
					out = append(out, key+"."+k)
				}
			}
		case "array":
			items, _ := prop["items"].(map[string]any)
			if sub, ok := items["properties"].(map[string]any); ok {
				for k := range sub {
					out = append(out, key+"[]."+k)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// servedTools asks a hub for its tools.
func servedTools(t *testing.T) []map[string]any {
	t.Helper()
	_, reply := doJSONReq(t, newRouteTestEnv(t, nil).handler, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, nil, nil)
	result, _ := reply["result"].(map[string]any)
	listed, _ := result["tools"].([]any)
	tools := make([]map[string]any, len(listed))
	for i, tool := range listed {
		tools[i], _ = tool.(map[string]any)
	}
	return tools
}

// TestMCPToolSchemaParity verifies that the Go Hub's tools/list matches the canonical docs/mcp-tools.json contract
// (shared by both hubs), including tool order, input schema property paths, and required description mentions.
func TestMCPToolSchemaParity(t *testing.T) {
	var canonical []struct {
		Name        string         `json:"name"`
		InputSchema map[string]any `json:"inputSchema"`
	}
	if err := json.Unmarshal(docs.MCPTools, &canonical); err != nil {
		t.Fatalf("parse docs/mcp-tools.json: %v", err)
	}
	if len(canonical) == 0 {
		t.Fatal("docs/mcp-tools.json lists no tools")
	}

	wantTools := map[string][]string{}
	wantOrder := make([]string, 0, len(canonical))
	for _, tool := range canonical {
		if _, dup := wantTools[tool.Name]; dup {
			t.Errorf("canonical tool %q declared twice in docs/mcp-tools.json", tool.Name)
		}
		wantTools[tool.Name] = mcpSchemaPropertyPaths(tool.InputSchema)
		wantOrder = append(wantOrder, tool.Name)
	}

	goTools := map[string][]string{}
	goNames := []string{}
	defs := servedTools(t)
	for _, def := range defs {
		name, _ := def["name"].(string)
		if _, dup := goTools[name]; dup {
			t.Errorf("Go tool %q declared twice", name)
		}
		schema, _ := def["inputSchema"].(map[string]any)
		goTools[name] = mcpSchemaPropertyPaths(schema)
		goNames = append(goNames, name)
	}

	for name, want := range wantTools {
		got, ok := goTools[name]
		if !ok {
			t.Errorf("tool %q is in docs/mcp-tools.json but missing from Go hub tools/list", name)
			continue
		}
		for _, p := range want {
			if !slices.Contains(got, p) {
				t.Errorf("tool %q: Go schema lacks property %q", name, p)
			}
		}
		for _, p := range got {
			if !slices.Contains(want, p) {
				t.Errorf("tool %q: Go schema declares %q, which docs/mcp-tools.json does not", name, p)
			}
		}
	}
	for name := range goTools {
		if _, ok := wantTools[name]; !ok {
			t.Errorf("Go tool %q is not in docs/mcp-tools.json", name)
		}
	}

	// Facts both hubs must state: `<tool>` checks the tool description, `<tool>.<property>` that property's description.
	for key, terms := range requiredMCPToolMentions {
		tool, prop, hasProp := strings.Cut(key, ".")
		var text string
		for _, def := range defs {
			if def["name"] != tool {
				continue
			}
			if !hasProp {
				text, _ = def["description"].(string)
				break
			}
			schema, _ := def["inputSchema"].(map[string]any)
			props, _ := schema["properties"].(map[string]any)
			pd, _ := props[prop].(map[string]any)
			text, _ = pd["description"].(string)
		}
		for _, term := range terms {
			if !strings.Contains(text, term) {
				t.Errorf("Go %s description must mention %q, got %q", key, term, text)
			}
		}
	}

	if !slices.Equal(goNames, wantOrder) {
		t.Errorf("served tool order %v does not match docs/mcp-tools.json order %v", goNames, wantOrder)
	}
	if !slices.Equal(goNames, mcpserver.ToolNames()) {
		t.Errorf("the tool names %v do not match tools/list order %v", mcpserver.ToolNames(), goNames)
	}
}
