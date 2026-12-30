package mcpfed

import "strings"

const mapsSearchTool = "search_places"

// MapsSearch is the call that asks a connected Google Maps server for places, or nil when the server has no search. The
// name of the argument differs between servers: the first text that the tool requires, or else one that sounds right.
func MapsSearch(tools []CachedMCPToolSchema, text string) OrderedObject {
	for _, tool := range tools {
		if tool.Name != mapsSearchTool {
			continue
		}
		return OrderedObject{
			{Key: "action", Value: actionCallTool}, {Key: "server", Value: GoogleMapsMCPSlug}, {Key: "tool", Value: mapsSearchTool},
			{Key: "arguments", Value: OrderedObject{{Key: mapsSearchArgument(tool.InputSchema), Value: text}}},
		}
	}
	return nil
}

func mapsSearchArgument(schema OrderedObject) string {
	properties, _ := schema.GetObject("properties")
	isText := func(name string) bool {
		property, _ := properties.GetObject(name)
		kind, _ := property.GetString("type")
		return kind == "string"
	}
	required, _ := schema.Get("required")
	switch names := required.(type) {
	case []any:
		for _, name := range names {
			if name, ok := name.(string); ok && isText(name) {
				return name
			}
		}
	case []string:
		for _, name := range names {
			if isText(name) {
				return name
			}
		}
	}
	for _, property := range properties {
		name := strings.ToLower(property.Key)
		if (strings.Contains(name, "query") || strings.Contains(name, "text")) && isText(property.Key) {
			return property.Key
		}
	}
	return "textQuery"
}
