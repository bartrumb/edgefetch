package mcpfed

import (
	"encoding/json"
	"testing"
)

func TestMapsSearch(t *testing.T) {
	for _, tc := range []struct{ name, tools, want string }{
		{"required text", `[{"name":"search_places","inputSchema":{"properties":{"query":{"type":"string"},"limit":{"type":"number"},"place":{"type":"string"}},"required":["limit","place"]}}]`, `{"place":"Acme"}`},
		{"a name that sounds right", `[{"name":"search_places","inputSchema":{"properties":{"near":{"type":"string"},"searchText":{"type":"string"}}}}]`, `{"searchText":"Acme"}`},
		{"nothing to go by", `[{"name":"other","inputSchema":{}},{"name":"search_places","inputSchema":{}}]`, `{"textQuery":"Acme"}`},
		{"no search", `[{"name":"geocode","inputSchema":{}}]`, ``},
	} {
		var tools []CachedMCPToolSchema
		if err := json.Unmarshal([]byte(tc.tools), &tools); err != nil {
			t.Fatal(err)
		}
		args, found := MapsSearch(tools, "Acme").GetObject("arguments")
		got, _ := json.Marshal(args)
		if found != (tc.want != "") || (found && string(got) != tc.want) {
			t.Errorf("%s: %s", tc.name, got)
		}
	}
}

func TestMapsSearchRequiredStringSlice(t *testing.T) {
	tools := []CachedMCPToolSchema{
		{
			Name: "search_places",
			InputSchema: OrderedObject{
				{Key: "properties", Value: OrderedObject{
					{Key: "limit", Value: OrderedObject{{Key: "type", Value: "number"}}},
					{Key: "location", Value: OrderedObject{{Key: "type", Value: "string"}}},
				}},
				{Key: "required", Value: []string{"limit", "location"}},
			},
		},
	}
	args, found := MapsSearch(tools, "Acme").GetObject("arguments")
	if !found {
		t.Fatal("expected MapsSearch arguments")
	}
	got, _ := json.Marshal(args)
	if string(got) != `{"location":"Acme"}` {
		t.Fatalf("MapsSearch arguments = %s, want {\"location\":\"Acme\"}", got)
	}
}
