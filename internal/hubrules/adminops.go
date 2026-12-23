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

// AdminRoute classifies any /admin API route (both GET reads and mutating writes), including its RBAC and audit-span rules.
type AdminRoute struct {
	AdminOp
	Mutating          bool   `json:"mutating"`
	Handler           string `json:"handler,omitempty"`
	OwnerOnly         bool   `json:"ownerOnly,omitempty"`
	AuditSpan         bool   `json:"auditSpan,omitempty"`
	AllowsOwnerBearer bool   `json:"allowsOwnerBearer,omitempty"`
}

// AdminPolicyConfig bundles static admin-portal HTTP policy constants and refusal shapes.
type AdminPolicyConfig struct {
	MutatingMethods    []string     `json:"mutatingMethods"`
	OwnerOnlyRefusal   AdminRefusal `json:"ownerOnlyRefusal"`
	CSRFRefusal        AdminRefusal `json:"csrfRefusal"`
	OriginRefusal      AdminRefusal `json:"originRefusal"`
	LoginMaxBodyBytes  int          `json:"loginMaxBodyBytes"`
	LogoutMaxBodyBytes int          `json:"logoutMaxBodyBytes"`
	GapRadarDays       int          `json:"gapRadarDays"`
	GapRadarLimit      int          `json:"gapRadarLimit"`
}

// AdminPolicy returns the canonical static admin-portal policy configuration.
func AdminPolicy() AdminPolicyConfig {
	return AdminPolicyConfig{
		MutatingMethods:    []string{"POST", "PUT", "PATCH", "DELETE"},
		OwnerOnlyRefusal:   AdminRefusal{Status: 403, Error: "forbidden_role", Message: "Owner role required"},
		CSRFRefusal:        AdminRefusal{Status: 403, Error: "invalid_csrf"},
		OriginRefusal:      AdminRefusal{Status: 403, Error: "invalid_origin"},
		LoginMaxBodyBytes:  8_192,
		LogoutMaxBodyBytes: 4_096,
		GapRadarDays:       7,
		GapRadarLimit:      10,
	}
}

var adminGetRoutes = map[string]struct {
	handler   string
	ownerOnly bool
}{
	"/admin/api/state":                  {"state", false},
	"/admin/api/api-keys":               {"api_keys", false},
	"/admin/api/mcp/shares":             {"shares", false},
	"/admin/api/mcp/registry":           {"mcp_registry", false},
	"/admin/api/mcp/servers":            {"mcp_servers", false},
	"/admin/mcp/oauth/start":            {"mcp_oauth_start_link", false},
	"/admin/mcp/oauth/callback":         {"mcp_oauth_callback", false},
	"/admin/api/users":                  {"users", true},
	"/admin/api/caller-keys":            {"caller_keys", true},
	"/admin/api/caller-keys/events":     {"caller_key_events", true},
	"/admin/api/node-tokens":            {"node_tokens", true},
	"/admin/api/secrets":                {"secrets", true},
	"/admin/settings/robots-bypass":     {"robots_bypass", true},
	"/admin/api/settings/robots-bypass": {"robots_bypass", true},
	"/admin/api/policies":               {"policies", true},
}

// ClassifyAdminRoute resolves the handler key, mutating flag, owner-only gate, and audit-span behavior for a dashboard route.
func ClassifyAdminRoute(method, path string) AdminRoute {
	if method == "GET" {
		if r, ok := adminGetRoutes[path]; ok {
			return AdminRoute{Handler: r.handler, OwnerOnly: r.ownerOnly}
		}
		return AdminRoute{}
	}
	switch method {
	case "POST", "PUT", "PATCH", "DELETE":
	default:
		return AdminRoute{}
	}
	op := ReadAdminOp(method, path)
	if path == "/admin/api/mcp/probe" {
		return AdminRoute{AdminOp: op, Mutating: true, Handler: "mcp_probe"}
	}
	switch op.Name {
	case "grant_revoke", "api_keys_set", "api_keys_delete", "share_set", "share_delete":
		return AdminRoute{AdminOp: op, Mutating: true, Handler: op.Name, AuditSpan: true}
	case "mcp_oauth", "mcp_test", "mcp_connect", "mcp_disconnect":
		return AdminRoute{AdminOp: op, Mutating: true, Handler: op.Name}
	case "":
		return AdminRoute{AdminOp: op, Mutating: true, OwnerOnly: true, AuditSpan: true}
	default:
		return AdminRoute{
			AdminOp:           op,
			Mutating:          true,
			Handler:           op.Name,
			OwnerOnly:         true,
			AuditSpan:         true,
			AllowsOwnerBearer: method == "POST" && op.Name == "tracker_refresh",
		}
	}
}
