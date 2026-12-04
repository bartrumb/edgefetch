package hub

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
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

// TestMCPToolSchemaParity fails when the Go Hub's tools/list and the Cloudflare hub's MCP_TOOL_SCHEMAS disagree on
// tool names or input properties, so schema drift fails CI instead of production (v2.8.45 #4).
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

	// Round-trip through JSON so the comparison sees exactly what tools/list serves.
	defsJSON, err := json.Marshal(buildMCPCanonicalToolDefinitions())
	if err != nil {
		t.Fatalf("marshal Go tool definitions: %v", err)
	}
	var defs []map[string]any
	if err := json.Unmarshal(defsJSON, &defs); err != nil {
		t.Fatalf("unmarshal Go tool definitions: %v", err)
	}

	goTools := map[string][]string{}
	goNames := []string{}
	for _, def := range defs {
		name, _ := def["name"].(string)
		if _, dup := goTools[name]; dup {
			t.Errorf("Go tool %q declared twice", name)
		}
		schema, _ := def["inputSchema"].(map[string]any)
		goTools[name] = mcpSchemaPropertyPaths(schema)
		goNames = append(goNames, name)
	}

	for name, reason := range goHubOmittedMCPTools {
		if _, ok := contract.Tools[name]; !ok {
			t.Errorf("goHubOmittedMCPTools lists %q (%s), but MCP_TOOL_SCHEMAS no longer has it; drop the entry", name, reason)
		}
		if _, ok := goTools[name]; ok {
			t.Errorf("Go Hub advertises %q but goHubOmittedMCPTools says it is not implemented (%s); drop the entry", name, reason)
		}
	}

	for name, want := range contract.Tools {
		if _, omitted := goHubOmittedMCPTools[name]; omitted {
			continue
		}
		got, ok := goTools[name]
		if !ok {
			t.Errorf("tool %q is in MCP_TOOL_SCHEMAS but missing from buildMCPCanonicalToolDefinitions()", name)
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

	if !slices.Equal(goNames, CanonicalMCPToolNames) {
		t.Errorf("CanonicalMCPToolNames %v does not match tools/list order %v", CanonicalMCPToolNames, goNames)
	}
}
