package mcpfed

import (
	"strconv"
	"strings"
)

// ExchangeFailure is why a hub got no answer from a server. The message may quote the server.
type ExchangeFailure struct {
	Status  int    `json:"status"`
	Error   string `json:"error"`
	Message string `json:"message"`
}

// exchangeFailures has the ways in which an exchange with a server fails. "%" stands for the HTTP status.
var exchangeFailures = map[string]ExchangeFailure{
	"unauthorized":   {401, "remote_mcp_unauthorized", "Remote MCP server rejected credentials (HTTP 401 Unauthorized)"},
	"timeout":        {504, "remote_mcp_timeout", "Remote MCP exchange timed out"},
	"too_large":      {502, "remote_mcp_response_too_large", "Remote MCP response exceeded the 4 MiB limit of an exchange"},
	"unreadable":     {502, "remote_mcp_read_error", "Failed reading downstream MCP response stream"},
	"redirect":       {502, "remote_mcp_redirect_blocked", "Blocked HTTP % redirect from remote MCP endpoint"},
	"http":           {502, "remote_mcp_http_error", "Remote MCP server returned HTTP %"},
	"no_reply":       {502, "remote_mcp_invalid_jsonrpc", "Remote MCP server did not return a valid JSON-RPC 2.0 response matching request id"},
	"too_deep":       {502, "remote_mcp_invalid_jsonrpc", "Remote MCP JSON response exceeded maximum nesting depth"},
	"no_endpoint":    {502, "remote_mcp_invalid_sse", "Legacy MCP SSE stream did not name a message endpoint"},
	"other_endpoint": {502, "remote_mcp_redirect_blocked", "Blocked cross-origin or non-public SSE message endpoint"},
}

// ExchangeFailed is the failure that a hub names. httpStatus is what the server answered, if that matters.
func ExchangeFailed(name string, httpStatus int) *ExchangeFailure {
	failure := exchangeFailures[name]
	failure.Message = strings.Replace(failure.Message, "%", strconv.Itoa(httpStatus), 1)
	return &failure
}

var timeoutTextRe = newLazyRegexp(`(?i)timeout|timed out|deadline exceeded|aborted`)

// ServerUnreachable is the failure for a connection that broke with the error text.
func ServerUnreachable(text, origin string, secret *VaultSecretPayload) *ExchangeFailure {
	if timeoutTextRe.MatchString(text) {
		return ExchangeFailed("timeout", 0)
	}
	message := SanitizeConnectorText(text, 240, origin, true, secret).Text
	if message == "" {
		message = "Remote MCP request failed"
	}
	return &ExchangeFailure{502, "remote_mcp_unreachable", message}
}
