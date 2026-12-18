// Package docs embeds the API description and the MCP tool list that both hubs serve.
package docs

import _ "embed"

// OpenAPI is openapi.json, the description of every HTTP operation. Each hub sets its own version and address in it.
//
//go:embed openapi.json
var OpenAPI []byte

// MCPTools is mcp-tools.json, the MCP tools in tools/list order.
//
//go:embed mcp-tools.json
var MCPTools []byte
