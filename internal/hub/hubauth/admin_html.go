package hubauth

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/errorreport"
	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/release"
)

func (m *Manager) getenv(k string) string {
	if m.cfg.Getenv != nil {
		return m.cfg.Getenv(k)
	}
	return ""
}

func (m *Manager) currentTelemetryViewLocked() map[string]any {
	setting := ""
	if m.st.TelemetryOptIn != nil {
		if *m.st.TelemetryOptIn {
			setting = "1"
		} else {
			setting = "0"
		}
	}
	st := errorreport.ResolveState(
		m.getenv("DO_NOT_TRACK"),
		setting,
		m.getenv("EDGEFETCH_DEV_TELEMETRY"),
		m.getenv("EDGEFETCH_DEV_TELEMETRY_URL"),
		m.getenv("EDGEFETCH_DEV_TELEMETRY_ENDPOINT"),
	)
	return map[string]any{
		"enabled":    st.Enabled,
		"source":     st.Source,
		"doNotTrack": st.DoNotTrack,
		"endpoint":   st.Endpoint,
	}
}

// HandleAdminTelemetry serves GET and POST /admin/api/telemetry, enforcing DO_NOT_TRACK=1 hard disable.
func (m *Manager) HandleAdminTelemetry(w http.ResponseWriter, r *http.Request, sess verifiedSession, isHTTPS bool) {
	if !sess.IsOwner {
		writeJSONResp(w, isHTTPS, http.StatusForbidden, map[string]string{"error": "forbidden_role"})
		return
	}
	if r.Method == http.MethodGet {
		m.mu.Lock()
		view := m.currentTelemetryViewLocked()
		m.mu.Unlock()
		writeJSONResp(w, isHTTPS, http.StatusOK, map[string]any{"ok": true, "telemetry": view, "devTelemetry": view})
		return
	}
	buf, tooBig, err := readCappedBody(w, r, 4096)
	if tooBig {
		writeJSONResp(w, isHTTPS, http.StatusRequestEntityTooLarge, map[string]string{"error": "payload_too_large"})
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err != nil || json.Unmarshal(buf, &body) != nil || body.Enabled == nil {
		writeJSONResp(w, isHTTPS, http.StatusBadRequest, map[string]string{"error": "invalid_enabled_flag"})
		return
	}
	m.mu.Lock()
	var toggled *bool
	if !errorreport.DoNotTrack(m.getenv("DO_NOT_TRACK")) {
		v := *body.Enabled
		prev := m.st.TelemetryOptIn
		m.st.TelemetryOptIn = &v
		if err := m.saveLocked(); err != nil {
			m.st.TelemetryOptIn = prev
			m.logSaveFailed("telemetry_toggle", err)
			m.mu.Unlock()
			writeJSONResp(w, isHTTPS, http.StatusInternalServerError, map[string]string{"error": "state_persist_failed"})
			return
		}
		toggled = &v
	}
	view := m.currentTelemetryViewLocked()
	m.mu.Unlock()
	if toggled != nil {
		m.audit("dev_telemetry_updated", map[string]any{"enabled": *toggled})
		if m.cfg.Callbacks.OnTelemetryToggle != nil {
			m.cfg.Callbacks.OnTelemetryToggle(*toggled)
		}
	}
	writeJSONResp(w, isHTTPS, http.StatusOK, map[string]any{"ok": true, "telemetry": view, "devTelemetry": view})
}

// HandleAdminTrackerListRefresh serves POST /admin/api/tracker-list/refresh (owner-only).
func (m *Manager) HandleAdminTrackerListRefresh(w http.ResponseWriter, r *http.Request, sess verifiedSession, isHTTPS bool) {
	span := m.startSpan(r, "edgefetch.admin.tracker_refresh", nil)
	finish := func(status int, ok bool) {
		span.SetAttribute("http.response.status_code", status)
		span.End(ok, "")
	}
	if !sess.IsOwner {
		finish(http.StatusForbidden, false)
		writeJSONResp(w, isHTTPS, http.StatusForbidden, map[string]string{"error": "forbidden_role"})
		return
	}
	if _, tooBig, _ := readCappedBody(w, r, 4096); tooBig {
		finish(http.StatusRequestEntityTooLarge, false)
		writeJSONResp(w, isHTTPS, http.StatusRequestEntityTooLarge, map[string]string{"error": "payload_too_large"})
		return
	}
	if m.cfg.Callbacks.RefreshTrackerList == nil {
		finish(http.StatusNotImplemented, false)
		writeJSONResp(w, isHTTPS, http.StatusNotImplemented, map[string]string{"error": "tracker_refresh_unavailable"})
		return
	}
	updated, trkStatus, err := m.cfg.Callbacks.RefreshTrackerList(r.Context())
	if err != nil {
		finish(http.StatusBadGateway, false)
		writeJSONResp(w, isHTTPS, http.StatusBadGateway, map[string]any{"ok": false, "updated": false, "reason": err.Error(), "trackerList": trkStatus})
		return
	}
	finish(http.StatusOK, true)
	writeJSONResp(w, isHTTPS, http.StatusOK, map[string]any{"ok": true, "updated": updated, "trackerList": trkStatus})
}

// checkForUpdate tells whether the hub or a node is out of date. It asks GitHub at most once an hour, and never when
// EDGEFETCH_DISABLE_UPDATE_CHECK or DO_NOT_TRACK is set.
func (m *Manager) checkForUpdate(ctx context.Context, nodes []release.Node) release.Status {
	in := release.CheckInput{
		CurrentVersion: m.cfg.HubVersion, Nodes: nodes, Disable: m.getenv("EDGEFETCH_DISABLE_UPDATE_CHECK"),
		DoNotTrack: m.getenv("DO_NOT_TRACK"), Now: m.cfg.Now().UnixMilli(),
	}
	if m.cfg.DisableUpdateCheck {
		in.Disable = "1"
	}
	m.mu.Lock()
	in.Latest = m.latestRelease
	m.mu.Unlock()
	out := release.Check(in)
	if out.FetchURL != "" {
		reply := m.fetchLatestRelease(ctx, cmp.Or(strings.TrimSpace(m.cfg.ReleaseAPIURL), out.FetchURL), out.UserAgent)
		in.Reply = &reply
		out = release.Check(in)
		m.mu.Lock()
		m.latestRelease = out.Latest
		m.mu.Unlock()
	}
	return out.Status
}

// fetchLatestRelease returns GitHub's reply, or "" when there is none.
func (m *Manager) fetchLatestRelease(ctx context.Context, apiURL, userAgent string) string {
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 65536))
	if err != nil || resp.StatusCode != http.StatusOK {
		return ""
	}
	return string(body)
}

func writeHTML(w http.ResponseWriter, isHTTPS bool, status int, body string) {
	ApplySecurityHeaders(w, isHTTPS)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

// SealVaultPayload encrypts a VaultSecretPayload with v2. AES-256-GCM row-bound AAD.
func SealVaultPayload(params mcpfed.SealVaultParams) mcpfed.SealVaultResult {
	return mcpfed.SealVaultCredentials(params)
}

// OpenVaultPayload authenticates and decrypts a v2. AES-256-GCM vault ciphertext.
func OpenVaultPayload(params mcpfed.UnsealVaultParams) mcpfed.UnsealVaultResult {
	return mcpfed.UnsealVaultCredentials(params)
}

func (m *Manager) listPublicMcpServersLocked(ownerID string) []mcpfed.PublicMCPServerSummary {
	out := make([]mcpfed.PublicMCPServerSummary, 0)
	for _, row := range m.st.McpServers {
		if row.UserID == ownerID {
			out = append(out, mcpfed.ToPublicMCPServerSummary(row))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// HandleAdminMcpServers implements GET/POST/DELETE /admin/api/mcp/servers(/:id).
func (m *Manager) HandleAdminMcpServers(w http.ResponseWriter, r *http.Request, sess verifiedSession, origin string, isHTTPS bool) {
	ownerID, p := sess.EffectiveOwnerID(), r.URL.Path
	if p == "/admin/api/mcp/servers" && r.Method == http.MethodGet {
		m.mu.Lock()
		list := m.listPublicMcpServersLocked(ownerID)
		m.mu.Unlock()
		_, vaultOK, _ := mcpfed.ValidateVaultMasterKey(m.vaultKey)
		writeJSONResp(w, isHTTPS, http.StatusOK, map[string]any{"ok": true, "userId": ownerID, "vaultConfigured": vaultOK, "servers": list})
		return
	}
	if (p == "/admin/api/mcp/servers" || p == "/admin/api/mcp/connect") && r.Method == http.MethodPost {
		m.handleUpsertMcpServer(w, r, ownerID, origin, isHTTPS)
		return
	}
	if (strings.HasPrefix(p, "/admin/api/mcp/servers/") && r.Method == http.MethodDelete) || (p == "/admin/api/mcp/disconnect" && r.Method == http.MethodPost) {
		target := strings.TrimSpace(strings.TrimPrefix(p, "/admin/api/mcp/servers/"))
		if p == "/admin/api/mcp/disconnect" {
			fields, status, code := readJSONFields(w, r, 16384, true)
			if code != "" {
				writeJSONResp(w, isHTTPS, status, map[string]string{"error": code})
				return
			}
			if target, _ = hubrules.OptionalText(fields, "slug"); target == "" {
				target, _ = hubrules.OptionalText(fields, "id")
			}
		}
		if dec, err := url.PathUnescape(target); err == nil {
			target = strings.TrimSpace(dec)
		}
		if target == "" {
			writeJSONResp(w, isHTTPS, http.StatusBadRequest, map[string]string{"error": "missing_id"})
			return
		}
		deleted := false
		var deletedKey string
		var deletedRow mcpfed.StoredMCPServerRow
		m.mu.Lock()
		for k, row := range m.st.McpServers {
			if row.UserID == ownerID && (row.ID == target || row.Slug == target) {
				deletedKey, deletedRow = k, row
				delete(m.st.McpServers, k)
				deleted = true
				break
			}
		}
		if deleted {
			if err := m.saveLocked(); err != nil {
				m.st.McpServers[deletedKey] = deletedRow
				m.logSaveFailed("delete_mcp_server", err)
				m.mu.Unlock()
				writeJSONResp(w, isHTTPS, http.StatusInternalServerError, map[string]string{"error": "state_persist_failed"})
				return
			}
		}
		m.mu.Unlock()
		writeJSONResp(w, isHTTPS, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
		return
	}
	writeJSONResp(w, isHTTPS, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
}

func hostnameOf(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// readConnectorForm reads a form whose address may also be in "url".
func readConnectorForm(w http.ResponseWriter, r *http.Request) (form json.RawMessage, fields map[string]json.RawMessage, status int, problem string) {
	buf, tooBig, err := readCappedBody(w, r, 65536)
	if tooBig {
		return nil, nil, http.StatusRequestEntityTooLarge, "payload_too_large"
	}
	if err != nil || json.Unmarshal(buf, &fields) != nil || fields == nil {
		return nil, nil, http.StatusBadRequest, "invalid_json"
	}
	if address, _ := hubrules.OptionalText(fields, "remoteUrl"); address == "" && fields["url"] != nil {
		fields["remoteUrl"] = fields["url"]
	}
	form, _ = json.Marshal(fields)
	return form, fields, 0, ""
}

func (m *Manager) handleUpsertMcpServer(w http.ResponseWriter, r *http.Request, ownerID, origin string, isHTTPS bool) {
	form, _, status, problem := readConnectorForm(w, r)
	if problem != "" {
		writeJSONResp(w, isHTTPS, status, map[string]string{"error": problem})
		return
	}
	connector, refusal := mcpfed.ReadConnector(form, hostnameOf(origin))
	if refusal != nil {
		writeJSONResp(w, isHTTPS, refusal.Status, refusal.Body)
		return
	}
	mapKey := ownerID + "|" + connector.Slug
	id, existing := "mcp_"+randomHex(10), (*mcpfed.StoredMCPServerRow)(nil)
	m.mu.Lock()
	if row, ok := m.st.McpServers[mapKey]; ok {
		id, existing = row.ID, &row
	}
	m.mu.Unlock()

	row := connector.Row(id, ownerID, existing, m.cfg.Now().UnixMilli())
	if connector.AuthType != "none" {
		sealed := SealVaultPayload(mcpfed.SealVaultParams{
			VaultMasterKey: m.vaultKey, UserID: ownerID, RemoteOrigin: connector.RemoteOrigin, Payload: connector.Secret.Object(),
			ID: &id, Slug: &connector.Slug, AuthType: &connector.AuthType,
		})
		if !sealed.OK {
			writeJSONResp(w, isHTTPS, sealed.Status, sealed)
			return
		}
		row.EncryptedCredentials, row.SecretVersion = &sealed.Ciphertext, &sealed.SecretVersion
	}
	m.mu.Lock()
	prevRow, hadPrev := m.st.McpServers[mapKey]
	m.st.McpServers[mapKey] = row
	if err := m.saveLocked(); err != nil {
		if hadPrev {
			m.st.McpServers[mapKey] = prevRow
		} else {
			delete(m.st.McpServers, mapKey)
		}
		m.logSaveFailed("upsert_mcp_server", err)
		m.mu.Unlock()
		writeJSONResp(w, isHTTPS, http.StatusInternalServerError, map[string]string{"error": "state_persist_failed"})
		return
	}
	m.mu.Unlock()
	writeJSONResp(w, isHTTPS, http.StatusOK, map[string]any{"ok": true, "server": mcpfed.ToPublicMCPServerSummary(row)})
}

// SaveMcpServerTools stores the tools a connector listed, unless the connector was changed or removed meanwhile.
func (m *Manager) SaveMcpServerTools(ownerID, serverID, remoteURL string, tools []mcpfed.CachedMCPToolSchema) {
	ownerID = mcpfed.ResolveCallerUserID(ownerID, "")
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, row := range m.st.McpServers {
		if row.UserID == ownerID && row.ID == serverID && row.RemoteURL == remoteURL {
			prev := row
			row.CachedTools, row.ToolCount = append([]mcpfed.CachedMCPToolSchema(nil), tools...), len(tools)
			m.st.McpServers[key] = row
			if err := m.saveLocked(); err != nil {
				m.st.McpServers[key] = prev
				m.logSaveFailed("save_mcp_tools", err)
			}
			return
		}
	}
}

// ListDecryptedMcpServers decrypts all enabled MCP servers belonging to ownerID for /v1/mcp/query and call_connected_mcp.
func (m *Manager) ListDecryptedMcpServers(ownerID string) ([]ConnectedMcpServer, error) {
	ownerID = mcpfed.ResolveCallerUserID(ownerID, "")
	m.mu.Lock()
	rows := make([]mcpfed.StoredMCPServerRow, 0)
	for _, r := range m.st.McpServers {
		if r.UserID == ownerID && r.Enabled {
			rows = append(rows, r)
		}
	}
	m.mu.Unlock()
	sort.Slice(rows, func(i, j int) bool { return rows[i].Slug < rows[j].Slug })
	out := make([]ConnectedMcpServer, 0, len(rows))
	for _, row := range rows {
		hdrMap := make(map[string]string)
		var oauthTok *mcpfed.VaultSecretOAuth
		if row.EncryptedCredentials != nil && *row.EncryptedCredentials != "" && row.AuthType != "none" {
			idCopy, slugCopy, authCopy := row.ID, row.Slug, row.AuthType
			up := mcpfed.UnsealVaultParams{VaultMasterKey: m.vaultKey, UserID: ownerID, RemoteOrigin: row.RemoteOrigin, RemoteURL: row.RemoteURL}
			up.ID, up.Slug, up.AuthType, up.SecretVersion, up.Ciphertext = &idCopy, &slugCopy, &authCopy, row.SecretVersion, *row.EncryptedCredentials
			unsealed := OpenVaultPayload(up)
			if !unsealed.OK {
				return nil, errors.New(unsealed.Message)
			}
			parsed, err := mcpfed.ParseVaultSecretPayloadObject(unsealed.Payload)
			if err != nil {
				return nil, err
			}
			for _, e := range parsed.Headers {
				if s, ok := e.Value.(string); ok {
					hdrMap[e.Key] = s
				}
			}
			oauthTok = parsed.OAuth
		}
		item := ConnectedMcpServer{ID: row.ID, UserID: row.UserID, Slug: row.Slug, Name: row.Name, RemoteURL: row.RemoteURL, RemoteOrigin: row.RemoteOrigin}
		item.Transport, item.AuthType, item.Domains, item.AutoRouteScrape = row.Transport, row.AuthType, row.Domains, row.AutoRouteScrape
		item.Tools, item.Headers, item.OAuth = row.CachedTools, hdrMap, oauthTok
		out = append(out, item)
	}
	return out, nil
}
