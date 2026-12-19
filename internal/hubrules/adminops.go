package hubrules

import (
	"net/url"
	"strings"
)

// AdminOp is what a changing request to the dashboard does.
type AdminOp struct {
	Name string `json:"name"` // also the name of the audit span; "" for a request that changes nothing
	ID   string `json:"id"`   // the last part of the path, for a request about one item
}

// The fixed addresses. An empty method stands for every changing method.
var adminOps = []struct{ method, path, name string }{
	{"", "/admin/api/events/clear", "events_clear"},
	{"", "/admin/api/affinity/clear", "affinity_clear"},
	{"", "/admin/api/grants/revoke", "grant_revoke"},
	{"POST", "/admin/api/users/role", "user_role"},
	{"POST", "/admin/api/users/delete", "user_delete"},
	{"DELETE", "/admin/api/users", "user_delete"},
	{"", "/admin/api/telemetry", "telemetry_toggle"},
	{"", "/admin/api/tracker-list/refresh", "tracker_refresh"},
	{"", "/admin/api/fetch", "fetch"},
	{"", "/admin/api/mcp/connect", "mcp_connect"},
	{"", "/admin/api/mcp/disconnect", "mcp_disconnect"},
	{"", "/admin/api/mcp/test", "mcp_test"},
	{"", "/admin/mcp/oauth/start", "mcp_oauth"},
	{"DELETE", "/admin/api/api-keys", "api_keys_delete"},
	{"", "/admin/api/api-keys", "api_keys_set"},
	{"POST", "/admin/api/caller-keys", "caller_key_create"},
	{"POST", "/admin/api/node-tokens", "node_token_create"},
	{"DELETE", "/admin/api/secrets", "secret_delete"},
	{"POST", "/admin/api/secrets", "secret_set"},
	{"DELETE", "/admin/api/policies", "policy_delete"},
	{"POST", "/admin/api/policies", "policy_set"},
	{"DELETE", "/admin/api/mcp/shares", "share_delete"},
	{"POST", "/admin/api/mcp/shares", "share_set"},
	{"POST", "/admin/settings/robots-bypass", "robots_bypass_set"},
	{"PUT", "/admin/settings/robots-bypass", "robots_bypass_set"},
	{"POST", "/admin/api/settings/robots-bypass", "robots_bypass_set"},
	{"PUT", "/admin/api/settings/robots-bypass", "robots_bypass_set"},
}

// The addresses that end with the ID of one item.
var adminItemOps = []struct{ method, prefix, name string }{
	{"PATCH", "/admin/api/users/", "user_role"},
	{"DELETE", "/admin/api/users/", "user_delete"},
	{"PATCH", "/admin/api/caller-keys/", "caller_key_rename"},
	{"DELETE", "/admin/api/caller-keys/", "caller_key_revoke"},
	{"DELETE", "/admin/api/node-tokens/", "node_token_revoke"},
	{"DELETE", "/admin/api/secrets/", "secret_delete"},
	{"POST", "/admin/api/secrets/", "secret_set"},
}

// ReadAdminOp says what a request to the dashboard changes.
func ReadAdminOp(method, path string) AdminOp {
	switch method {
	case "POST", "PUT", "PATCH", "DELETE":
	default:
		return AdminOp{}
	}
	for _, op := range adminOps {
		if path == op.path && (op.method == "" || op.method == method) {
			return AdminOp{Name: op.name}
		}
	}
	for _, op := range adminItemOps {
		rest, found := strings.CutPrefix(path, op.prefix)
		if !found || op.method != "" && op.method != method {
			continue
		}
		// "role" and "delete" are addresses of their own below /users/, not users.
		id, err := url.PathUnescape(rest)
		if id = strings.TrimSpace(id); err != nil || id == "" || strings.Contains(rest, "/") || op.prefix == "/admin/api/users/" && (id == "role" || id == "delete") {
			return AdminOp{}
		}
		return AdminOp{Name: op.name, ID: id}
	}
	return AdminOp{}
}
