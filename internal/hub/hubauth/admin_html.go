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
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/release"
)

func (m *Manager) getenv(k string) string {
	if m.cfg.Getenv != nil {
		return m.cfg.Getenv(k)
	}
	return ""
}

func (m *Manager) currentTelemetryViewLocked() map[string]any {
	dnt := errorreport.DoNotTrack(m.getenv("DO_NOT_TRACK"))
	endpoint := cmp.Or(otel.DevTelemetryEndpoint(m.getenv), errorreport.DefaultURL)
	if dnt {
		return map[string]any{"enabled": false, "source": "do_not_track", "doNotTrack": true, "endpoint": endpoint}
	}
	if m.st.TelemetryOptIn != nil {
		src := "admin_opt_out"
		if *m.st.TelemetryOptIn {
			src = "admin_opt_in"
		}
		return map[string]any{"enabled": *m.st.TelemetryOptIn, "source": src, "doNotTrack": false, "endpoint": endpoint}
	}
	envOn := otel.IsDevTelemetryEnabled(m.cfg.Getenv)
	src := "default_off"
	if envOn {
		src = "env"
	}
	return map[string]any{"enabled": envOn, "source": src, "doNotTrack": false, "endpoint": endpoint}
}

// HandleAdminTelemetry serves GET and POST /admin/api/telemetry, enforcing DO_NOT_TRACK=1 hard disable.
func (m *Manager) HandleAdminTelemetry(w http.ResponseWriter, r *http.Request, sess verifiedSession, isHTTPS bool) {
	if r.Method == http.MethodGet {
		m.mu.Lock()
		view := m.currentTelemetryViewLocked()
		m.mu.Unlock()
		writeJSONResp(w, isHTTPS, http.StatusOK, map[string]any{"ok": true, "telemetry": view, "devTelemetry": view})
		return
	}
	if !sess.IsOwner {
		writeJSONResp(w, isHTTPS, http.StatusForbidden, map[string]string{"error": "forbidden_role"})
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
		m.st.TelemetryOptIn = &v
		toggled = &v
		_ = m.saveLocked()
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

// ValidateFederatedMcpServerURL validates a 3rd-party HTTPS MCP server URL via internal/mcpfed.
func ValidateFederatedMcpServerURL(rawURL, selfHost string) mcpfed.SafeHTTPSURLResult {
	return mcpfed.IsSafePublicHTTPSURL(rawURL, selfHost)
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
		m.mu.Lock()
		for k, row := range m.st.McpServers {
			if row.UserID == ownerID && (row.ID == target || row.Slug == target) {
				delete(m.st.McpServers, k)
				deleted = true
				break
			}
		}
		if deleted {
			_ = m.saveLocked()
		}
		m.mu.Unlock()
		writeJSONResp(w, isHTTPS, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
		return
	}
	writeJSONResp(w, isHTTPS, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
}

func (m *Manager) handleUpsertMcpServer(w http.ResponseWriter, r *http.Request, ownerID, origin string, isHTTPS bool) {
	buf, tooBig, err := readCappedBody(w, r, 65536)
	if tooBig {
		writeJSONResp(w, isHTTPS, http.StatusRequestEntityTooLarge, map[string]string{"error": "payload_too_large"})
		return
	}
	var body struct {
		Name            string          `json:"name"`
		Slug            string          `json:"slug"`
		RemoteURL       string          `json:"remoteUrl"`
		URL             string          `json:"url"`
		Transport       string          `json:"transport"`
		BearerToken     *string         `json:"bearerToken"`
		Headers         json.RawMessage `json:"headers"`
		Domains         json.RawMessage `json:"domains"`
		AutoRouteScrape bool            `json:"autoRouteScrape"`
		Enabled         *bool           `json:"enabled"`
	}
	if err != nil || json.Unmarshal(buf, &body) != nil {
		writeJSONResp(w, isHTTPS, http.StatusBadRequest, map[string]string{"error": "invalid_json"})
		return
	}
	rawRemote := strings.TrimSpace(body.RemoteURL)
	if rawRemote == "" {
		rawRemote = strings.TrimSpace(body.URL)
	}
	selfHost := ""
	if u, uErr := url.Parse(origin); uErr == nil {
		selfHost = u.Hostname()
	}
	urlCheck := ValidateFederatedMcpServerURL(rawRemote, selfHost)
	if !urlCheck.OK {
		writeJSONResp(w, isHTTPS, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_remote_url", "message": urlCheck.Reason})
		return
	}
	if refusal := mcpfed.CheckClosedAPIMCPTarget(body.Slug, body.Name, urlCheck.Normalized, urlCheck.Origin); refusal.Refused {
		writeJSONResp(w, isHTTPS, http.StatusForbidden, map[string]any{"ok": false, "error": refusal.Error, "target": refusal.Target, "message": refusal.Reason})
		return
	}
	if mcpfed.IsCommunityDirectoryMcpBlocked(body.Slug, body.Name, urlCheck.Normalized, urlCheck.Origin, "", false, "") {
		writeJSONResp(w, isHTTPS, http.StatusForbidden, map[string]any{"ok": false, "error": "community_mcp_vault_blocked", "message": "Community directory MCP servers are untrusted and blocked from Vault credential access."})
		return
	}
	hdrs, hdrOK, hdrMsg := mcpfed.SanitizeSecretHeadersInput(body.BearerToken, body.Headers, len(body.Headers) > 0)
	if !hdrOK {
		writeJSONResp(w, isHTTPS, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_headers", "message": hdrMsg})
		return
	}
	domains, domOK, domMsg := mcpfed.ValidateConnectorDomains(body.Domains, urlCheck.Origin, body.AutoRouteScrape)
	if !domOK {
		writeJSONResp(w, isHTTPS, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_domains", "message": domMsg})
		return
	}
	cleanName := strings.TrimSpace(mcpfed.StripMCPSmugglingChars(body.Name))
	if cleanName == "" {
		cleanName = urlCheck.Hostname
	}
	slug := strings.ToLower(strings.TrimSpace(body.Slug))
	if slug != "" {
		if !mcpfed.IsValidMCPConnectorSlug(slug) {
			writeJSONResp(w, isHTTPS, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_slug"})
			return
		}
	} else {
		slug = mcpfed.NormalizeMCPConnectorSlug(cleanName)
	}

	authType, kind := "none", "none"
	if len(hdrs) > 0 {
		authType, kind = "headers", "headers"
	}
	nowMs, mapKey := m.cfg.Now().UnixMilli(), ownerID+"|"+slug
	m.mu.Lock()
	existing, hasExisting := m.st.McpServers[mapKey]
	serverID, createdAt := "mcp_"+randomHex(10), nowMs
	if hasExisting {
		serverID, createdAt = existing.ID, existing.CreatedAt
	}
	m.mu.Unlock()

	var encCreds *string
	secVer := 2
	payloadObj := mcpfed.OrderedObject{{Key: "kind", Value: kind}, {Key: "pinnedOrigin", Value: urlCheck.Origin}, {Key: "pinnedUrl", Value: urlCheck.Normalized}}
	if len(hdrs) > 0 {
		payloadObj.Set("headers", hdrs)
		sp := mcpfed.SealVaultParams{VaultMasterKey: m.vaultKey, UserID: ownerID, RemoteOrigin: urlCheck.Origin, Payload: payloadObj}
		sp.ID, sp.Slug, sp.AuthType = &serverID, &slug, &authType
		sealed := SealVaultPayload(sp)
		if !sealed.OK {
			st := sealed.Status
			if st == 0 {
				st = http.StatusServiceUnavailable
			}
			writeJSONResp(w, isHTTPS, st, sealed)
			return
		}
		ct := sealed.Ciphertext
		encCreds, secVer = &ct, sealed.SecretVersion
	}
	transport := "streamable-http"
	if body.Transport == "sse" {
		transport = "sse"
	}
	parsedSec, _ := mcpfed.ParseVaultSecretPayloadObject(payloadObj)
	row := mcpfed.StoredMCPServerRow{ID: serverID, UserID: ownerID, Slug: slug, Name: cleanName, RemoteURL: urlCheck.Normalized}
	row.RemoteOrigin, row.Transport, row.AuthType, row.EncryptedCredentials, row.SecretVersion = urlCheck.Origin, transport, authType, encCreds, &secVer
	row.AuthSummary, row.Domains, row.AutoRouteScrape = mcpfed.BuildMaskedAuthSummary(parsedSec), domains, body.AutoRouteScrape
	if existing.RemoteURL == row.RemoteURL { // another server's tool list says nothing about this one
		row.CachedTools = existing.CachedTools
	}
	row.ToolCount, row.Enabled = len(row.CachedTools), body.Enabled == nil || *body.Enabled
	row.CreatedAt, row.UpdatedAt = createdAt, nowMs
	m.mu.Lock()
	m.st.McpServers[mapKey] = row
	_ = m.saveLocked()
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
			row.CachedTools, row.ToolCount = append([]mcpfed.CachedMCPToolSchema(nil), tools...), len(tools)
			m.st.McpServers[key] = row
			_ = m.saveLocked()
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
