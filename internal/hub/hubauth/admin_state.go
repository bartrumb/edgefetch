package hubauth

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

// listedUser is a GitHub user as the dashboard shows it, without the sealed GitHub token.
type listedUser struct {
	GitHubUser
	TokenCount       int `json:"tokenCount"`
	StoredTokenCount int `json:"storedTokenCount"`
	ActiveTokenCount int `json:"activeTokenCount"`
	// UsedTokenCount stays 0: this hub forgets a refresh token as soon as it is used.
	UsedTokenCount int `json:"usedTokenCount"`
	GrantCount     int `json:"grantCount"`
}

// listUsersLocked returns the users, the last one to sign in first, and how many tokens they hold together: their
// access tokens and the refresh token of each grant.
func (m *Manager) listUsersLocked(nowMs int64) (users []listedUser, totalTokens int) {
	users = []listedUser{}
	for _, u := range m.st.Users {
		if u.Disabled {
			continue
		}
		u.SealedToken = ""
		row := listedUser{GitHubUser: u}
		live := map[string]bool{}
		for _, g := range m.st.Grants {
			if g.UserID != u.UserID {
				continue
			}
			row.StoredTokenCount++
			if !g.Revoked && g.ExpiresAt > nowMs {
				live[g.GrantID] = true
				row.ActiveTokenCount++
				row.GrantCount++
			}
		}
		for _, t := range m.st.AccessTokens {
			if t.UserID != u.UserID {
				continue
			}
			row.StoredTokenCount++
			if live[t.GrantID] && t.ExpiresAt > nowMs {
				row.ActiveTokenCount++
			}
		}
		row.TokenCount = row.StoredTokenCount
		totalTokens += row.StoredTokenCount
		users = append(users, row)
	}
	slices.SortFunc(users, func(a, b listedUser) int {
		return cmp.Or(cmp.Compare(b.LastLoginAt, a.LastLoginAt), strings.Compare(a.UserID, b.UserID))
	})
	return users, totalTokens
}

// HandleAdminUsers serves GET /admin/api/users (owner only).
func (m *Manager) HandleAdminUsers(w http.ResponseWriter, sess verifiedSession, isHTTPS bool) {
	if !sess.IsOwner {
		writeJSONResp(w, isHTTPS, http.StatusForbidden, map[string]string{"error": "forbidden_role"})
		return
	}
	m.mu.Lock()
	users, total := m.listUsersLocked(m.cfg.Now().UnixMilli())
	m.mu.Unlock()
	writeJSONResp(w, isHTTPS, http.StatusOK, map[string]any{"ok": true, "users": users, "totalStoredTokens": total})
}

// adminPreviewChars is how much of a fetched body the dashboard gets to see.
const adminPreviewChars = 32_768

// fetchPreview is the fetch tester's reply for the dashboard: long bodies are cut.
func fetchPreview(status int, via string, body []byte) map[string]any {
	var reply any
	if json.Unmarshal(body, &reply) != nil {
		reply = string(body)
	}
	fields, _ := reply.(map[string]any)
	results, _ := fields["results"].([]any)
	for _, result := range results {
		row, _ := result.(map[string]any)
		text, _ := row["body"].(string)
		if chars := []rune(text); len(chars) > adminPreviewChars {
			row["body"] = string(chars[:adminPreviewChars]) + "\n... [truncated in Admin UI preview]"
		}
	}
	return map[string]any{"status": status, "via": via, "reply": reply}
}

// HandleAdminMcpRegistry serves GET /admin/api/mcp/registry: a search of the public MCP directories.
func (m *Manager) HandleAdminMcpRegistry(w http.ResponseWriter, r *http.Request, isHTTPS bool) {
	if m.cfg.Callbacks.SearchMcpRegistry == nil {
		writeJSONResp(w, isHTTPS, http.StatusNotImplemented, map[string]string{"error": "not_implemented"})
		return
	}
	q := r.URL.Query()
	limit, err := strconv.Atoi(q.Get("limit"))
	if err != nil {
		limit = 20
	}
	remoteOnly := q.Get("remoteOnly") == "true" || q.Get("remoteOnly") == "1"
	out, status := m.cfg.Callbacks.SearchMcpRegistry(r.Context(), strings.TrimSpace(cmp.Or(q.Get("q"), q.Get("query"))), remoteOnly, limit)
	writeJSONResp(w, isHTTPS, status, out)
}

func refuseConnectorTarget(slug, name, remoteURL, remoteOrigin, trustTier string, untrusted bool, source string) (int, map[string]any) {
	if closed := mcpfed.CheckClosedAPIMCPTarget(slug, name, remoteURL, remoteOrigin); closed.Refused {
		return http.StatusForbidden, map[string]any{"ok": false, "error": closed.Error, "message": closed.Guidance, "target": closed.Target}
	}
	if mcpfed.IsCommunityDirectoryMcpBlocked(slug, name, remoteURL, remoteOrigin, trustTier, untrusted, source) {
		return http.StatusForbidden, map[string]any{
			"ok":      false,
			"error":   "community_mcp_vault_blocked",
			"message": "Community directory MCP servers (Smithery, Glama, PulseMCP) are untrusted and blocked from Vault credential access.",
		}
	}
	return 0, nil
}

func isUntrustedFlag(v any) bool {
	return v == true || v == "true" || v == "1"
}

// HandleAdminMcpTest serves POST /admin/api/mcp/test: it lists the tools of a saved connector, named by slug or id, or
// of the one typed into the form.
func (m *Manager) HandleAdminMcpTest(w http.ResponseWriter, r *http.Request, sess verifiedSession, origin string, isHTTPS bool) {
	refuse := func(status int, code, message string) {
		writeJSONResp(w, isHTTPS, status, map[string]any{"ok": false, "error": code, "message": message})
	}
	if m.cfg.Callbacks.TestConnector == nil {
		refuse(http.StatusNotImplemented, "not_implemented", "This hub cannot test connectors.")
		return
	}
	form, fields, status, problem := readConnectorForm(w, r)
	if problem != "" {
		refuse(status, problem, "The request is too large or not valid JSON.")
		return
	}
	saved, _ := hubrules.OptionalText(fields, "slug")
	if saved == "" {
		saved, _ = hubrules.OptionalText(fields, "id")
	}
	if address, _ := hubrules.OptionalText(fields, "remoteUrl"); saved != "" && address == "" {
		trustTier, _ := hubrules.OptionalText(fields, "trustTier")
		source, _ := hubrules.OptionalText(fields, "source")
		m.testSavedConnector(w, r, sess, saved, trustTier, isUntrustedFlag(fields["untrusted"]), source, isHTTPS)
		return
	}
	server, refusal := mcpfed.ReadConnectorServer(form, hostnameOf(origin))
	if refusal != nil {
		writeJSONResp(w, isHTTPS, refusal.Status, refusal.Body)
		return
	}
	typed := ConnectedMcpServer{
		ID: "unsaved", Name: server.Hostname, RemoteURL: server.RemoteURL, RemoteOrigin: server.RemoteOrigin,
		Transport: server.Transport, Headers: map[string]string{},
	}
	for _, h := range server.Secret.Headers {
		if v, isText := h.Value.(string); isText {
			typed.Headers[h.Key] = v
		}
	}
	out, status := m.cfg.Callbacks.TestConnector(r.Context(), sess.Principal, typed.ID, &typed)
	writeJSONResp(w, isHTTPS, status, out)
}

func (m *Manager) testSavedConnector(w http.ResponseWriter, r *http.Request, sess verifiedSession, ref, trustTier string, untrusted bool, source string, isHTTPS bool) {
	ownerID := sess.EffectiveOwnerID()
	var found mcpfed.StoredMCPServerRow
	m.mu.Lock()
	for _, row := range m.st.McpServers {
		if row.UserID == ownerID && (row.Slug == ref || row.ID == ref) {
			found = row
			break
		}
	}
	m.mu.Unlock()
	if found.ID == "" {
		writeJSONResp(w, isHTTPS, http.StatusNotFound, map[string]any{"ok": false, "error": "mcp_server_not_found"})
		return
	}
	if st, refused := refuseConnectorTarget(found.Slug, found.Name, found.RemoteURL, found.RemoteOrigin, trustTier, untrusted, source); refused != nil {
		writeJSONResp(w, isHTTPS, st, refused)
		return
	}
	out, status := m.cfg.Callbacks.TestConnector(r.Context(), sess.Principal, found.ID, nil)
	if out == nil {
		out = map[string]any{}
	}
	out["slug"] = found.Slug
	m.recordConnectorTest(found, out)
	writeJSONResp(w, isHTTPS, status, out)
}

// recordConnectorTest keeps the outcome of a test for the connector list, unless the connector was changed meanwhile.
func (m *Manager) recordConnectorTest(tested mcpfed.StoredMCPServerRow, out map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, row := range m.st.McpServers {
		if row.UserID != tested.UserID || row.ID != tested.ID || row.RemoteURL != tested.RemoteURL {
			continue
		}
		// The test has stored the tools already.
		test := mcpfed.ConnectorTest{Tools: row.CachedTools}
		test.OK, _ = out["ok"].(bool)
		message, _ := out["message"].(string)
		code, _ := out["error"].(string)
		test.Message = cmp.Or(message, code)
		row.RecordTest(test, m.cfg.Now().UnixMilli())
		m.st.McpServers[key] = row
		_ = m.saveLocked()
		return
	}
}
