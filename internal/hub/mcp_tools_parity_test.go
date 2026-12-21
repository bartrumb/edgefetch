package hub

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/mcpserver"
)

// mcpToolSchemaContractPath is recorded from hub/src/mcp.ts MCP_TOOL_SCHEMAS by hub/test/mcp-schema-parity.test.ts.
var mcpToolSchemaContractPath = filepath.Join("..", "..", "hub", "test", "fixtures", "hub-parity", "mcp-tool-schemas.json")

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

// TestMCPToolSchemaParity fails when the Go Hub's tools/list and the Cloudflare hub's MCP_TOOL_SCHEMAS disagree on
// tool names or input properties, so schema drift fails CI instead of production.
func TestMCPToolSchemaParity(t *testing.T) {
	raw, err := os.ReadFile(mcpToolSchemaContractPath)
	if err != nil {
		t.Fatalf("read contract: %v", err)
	}
	var contract struct {
		Tools            map[string][]string `json:"tools"`
		RequiredMentions map[string][]string `json:"requiredMentions"`
	}
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatalf("parse contract: %v", err)
	}
	if len(contract.Tools) == 0 {
		t.Fatal("contract lists no tools")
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

	for name, want := range contract.Tools {
		got, ok := goTools[name]
		if !ok {
			t.Errorf("tool %q is in MCP_TOOL_SCHEMAS but missing from docs/mcp-tools.json", name)
			continue
		}
		for _, p := range want {
			if !slices.Contains(got, p) {
				t.Errorf("tool %q: Go schema lacks property %q", name, p)
			}
		}
		for _, p := range got {
			if !slices.Contains(want, p) {
				t.Errorf("tool %q: Go schema declares %q, which MCP_TOOL_SCHEMAS does not", name, p)
			}
		}
	}
	for name := range goTools {
		if _, ok := contract.Tools[name]; !ok {
			t.Errorf("Go tool %q is not in MCP_TOOL_SCHEMAS", name)
		}
	}

	// Facts both hubs must state: `<tool>` checks the tool description, `<tool>.<property>` that property's description.
	for key, terms := range contract.RequiredMentions {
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
				t.Errorf("Go %s description must mention %q (as MCP_TOOL_SCHEMAS does), got %q", key, term, text)
			}
		}
	}

	if !slices.Equal(goNames, mcpserver.ToolNames()) {
		t.Errorf("the tool names %v do not match tools/list order %v", mcpserver.ToolNames(), goNames)
	}
}
