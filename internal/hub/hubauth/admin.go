package hubauth

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/hubpages"
	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

// ConnectedMcpServer holds a decrypted user-scoped MCP connector for /v1/mcp/query and call_connected_mcp.
type ConnectedMcpServer struct {
	ID              string                       `json:"id"`
	UserID          string                       `json:"userId"`
	Slug            string                       `json:"slug"`
	Name            string                       `json:"name"`
	RemoteURL       string                       `json:"remoteUrl"`
	RemoteOrigin    string                       `json:"remoteOrigin"`
	Transport       string                       `json:"transport"`
	AuthType        string                       `json:"authType"`
	Domains         []string                     `json:"domains"`
	AutoRouteScrape bool                         `json:"autoRouteScrape"`
	Tools           []mcpfed.CachedMCPToolSchema `json:"tools"`
	Headers         map[string]string            `json:"-"`
	OAuth           *mcpfed.VaultSecretOAuth     `json:"-"`
}

type adminCookiePayload struct {
	Sub  string `json:"sub"`
	Role string `json:"role"`
	Auth string `json:"auth"`
	JTI  string `json:"jti"`
	CSRF string `json:"csrf"`
	Exp  int64  `json:"exp"`
}

type verifiedSession struct {
	Principal
	CSRF   string
	JTI    string
	SigKey string
	ExpMs  int64
}

func (m *Manager) mintAdminCookie(now time.Time) (cookieVal, csrf string) {
	csrf = randomHex(20)
	raw, _ := json.Marshal(adminCookiePayload{
		Sub: "owner", Role: "owner", Auth: "owner_token",
		JTI: "jti_" + randomB64URL(16), CSRF: csrf, Exp: now.Add(adminSessionTTL).UnixMilli(),
	})
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	return payloadB64 + "." + hmacB64URL("admin-cookie:"+m.signingSecret, payloadB64+"."+csrf) + "." + csrf, csrf
}

func (m *Manager) verifySessionFromRequest(r *http.Request, isHTTPS bool, now time.Time) (verifiedSession, bool) {
	if r == nil {
		return verifiedSession{}, false
	}
	for _, name := range []string{CookieAdminDev, CookieUserDev} {
		if raw := hostCookie(r, name, isHTTPS); raw != "" {
			if sess, ok := m.verifySessionToken(raw, now); ok {
				return sess, true
			}
		}
	}
	return verifiedSession{}, false
}

func (m *Manager) verifySessionToken(raw string, now time.Time) (verifiedSession, bool) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return verifiedSession{}, false
	}
	nowMs := now.UnixMilli()

	// 1. Owner session cookie: <payloadB64Url>.<sigB64Url>.<csrfHex>
	if constantTimeEqual(parts[1], hmacB64URL("admin-cookie:"+m.signingSecret, parts[0]+"."+parts[2])) {
		decoded, err := base64.RawURLEncoding.DecodeString(parts[0])
		var p adminCookiePayload
		if err != nil || json.Unmarshal(decoded, &p) != nil || p.Exp <= nowMs || p.JTI == "" || len(p.CSRF) < 16 || !constantTimeEqual(p.CSRF, parts[2]) {
			return verifiedSession{}, false
		}
		sigKey, jtiKey := "sig:"+sha256B64URL(parts[1]), "jti:"+sha256B64URL(p.JTI)
		m.mu.Lock()
		rev := m.st.RevokedSessions[sigKey] > nowMs || m.st.RevokedSessions[jtiKey] > nowMs
		m.mu.Unlock()
		if rev {
			return verifiedSession{}, false
		}
		return verifiedSession{
			Principal: Principal{Authenticated: true, Kind: "admin_cookie", UserID: "owner", Role: "owner", Scopes: append([]string(nil), SupportedScopes...), IsOwner: true},
			CSRF:      p.CSRF, JTI: p.JTI, SigKey: sigKey, ExpMs: p.Exp,
		}, true
	}

	// 2. HS256 GitHub session JWT: <headerB64Url>.<payloadB64Url>.<sigB64Url>
	claims, jwtOK := VerifyGitHubSessionJWT(raw, m.signingSecret, now)
	if !jwtOK {
		return verifiedSession{}, false
	}
	sigKey, jtiKey := "sig:"+sha256B64URL(parts[2]), "jti:"+sha256B64URL(claims.JTI)
	m.mu.Lock()
	rev := m.st.RevokedSessions[sigKey] > nowMs || m.st.RevokedSessions[jtiKey] > nowMs
	m.mu.Unlock()
	if rev {
		return verifiedSession{}, false
	}
	liveUser, check := m.liveUser(claims.Sub, max(claims.Epoch, 1), false)
	if check.Status != "ok" {
		return verifiedSession{}, false
	}
	return verifiedSession{
		Principal: Principal{
			Authenticated: true, Kind: "github", UserID: liveUser.UserID, GitHubLogin: liveUser.GitHubLogin,
			AvatarURL: liveUser.AvatarURL, Role: liveUser.Role, Scopes: append([]string(nil), SupportedScopes...), IsOwner: liveUser.Role == "owner",
		},
		CSRF: claims.CSRF, JTI: claims.JTI, SigKey: sigKey, ExpMs: claims.Exp * 1000,
	}, true
}

// attemptsLocked returns after how many seconds the bucket may be used again, or 0 if it may be used now.
func (m *Manager) attemptsLocked(bucket string, now time.Time, limit int) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.loginFails[bucket]
	if left := b.ResetAt - now.UnixMilli(); ok && left > 0 && b.Count >= limit {
		return max(1, (left+999)/1000)
	}
	return 0
}

// countAttempt counts one use of the bucket. The count starts again when the window is over.
func (m *Manager) countAttempt(bucket string, now time.Time, window time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.countAttemptLocked(bucket, now, window)
}

func (m *Manager) countAttemptLocked(bucket string, now time.Time, window time.Duration) {
	nowMs := now.UnixMilli()
	if b := m.loginFails[bucket]; b.ResetAt > nowMs {
		b.Count++
		m.loginFails[bucket] = b
		return
	}
	delete(m.loginFails, bucket)
	if len(m.loginFails) >= maxAttemptBuckets {
		m.dropAttemptBucketLocked(nowMs)
	}
	m.loginFails[bucket] = loginBucket{Count: 1, ResetAt: now.Add(window).UnixMilli()}
}

// dropAttemptBucketLocked makes room for a bucket: the finished ones go, else the one with the fewest attempts, so that
// an attacker with many addresses cannot push out a locked one.
func (m *Manager) dropAttemptBucketLocked(nowMs int64) {
	evict := ""
	for name, b := range m.loginFails {
		if b.ResetAt <= nowMs {
			delete(m.loginFails, name)
			continue
		}
		if name == "reg:__global__" {
			continue
		}
		if least := m.loginFails[evict]; evict == "" || b.Count < least.Count || b.Count == least.Count && b.ResetAt < least.ResetAt {
			evict = name
		}
	}
	if len(m.loginFails) >= maxAttemptBuckets && evict != "" {
		delete(m.loginFails, evict)
	}
}

// isOwnerToken reports whether this is one of the tokens of the operator.
func (m *Manager) isOwnerToken(presented string) bool {
	return hubrules.MatchesSecret(presented, m.cfg.CallerToken, m.cfg.McpToken)
}

func (m *Manager) ownerTokenEnabled() bool {
	return len(strings.TrimSpace(m.cfg.CallerToken)) >= hubrules.MinTokenLength
}

func (m *Manager) clearFailedLogin(bucket string) {
	m.mu.Lock()
	delete(m.loginFails, bucket)
	m.mu.Unlock()
}

func isMutatingMethod(method string) bool {
	return method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete
}

// isSameOriginRequest reports whether a request that changes something comes from a page of this hub.
func (m *Manager) isSameOriginRequest(r *http.Request, origin string) bool {
	if r == nil {
		return false
	}
	scheme := "http://"
	if r.TLS != nil || isHTTPSOrigin(origin) {
		scheme = "https://"
	}
	return hubrules.SameOrigin(r.Header.Get("Sec-Fetch-Site"), r.Header.Get("Origin"), origin, m.cfg.PublicOrigin, scheme+r.Host)
}

// HandleAdmin routes /admin and /admin/* requests, returning true if the path belongs to /admin.
func (m *Manager) HandleAdmin(w http.ResponseWriter, r *http.Request, origin string) bool {
	p := r.URL.Path
	if p != "/admin" && !strings.HasPrefix(p, "/admin/") {
		return false
	}
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	isHTTPS := isHTTPSOrigin(origin) || r.TLS != nil

	switch {
	case p == "/admin/auth/github" && r.Method == http.MethodGet:
		m.HandleGitHubStart(w, r, origin)
		return true
	case p == "/admin/auth/github/callback" && r.Method == http.MethodGet:
		m.HandleGitHubCallback(w, r, origin)
		return true
	case p == "/admin/login":
		m.HandleAdminLogin(w, r, origin)
		return true
	case p == "/admin" && r.Method == http.MethodGet:
		m.HandleAdminPage(w, r, origin)
		return true
	case p == "/admin/logout" && r.Method == http.MethodPost:
		m.HandleAdminLogout(w, r, origin)
		return true
	}

	if p == "/admin/api/tracker-list/refresh" && r.Method == http.MethodPost {
		if tok := presentedToken(r); tok != "" {
			if hubrules.MatchesSecret(tok, m.cfg.CallerToken) && strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))) != "cross-site" {
				m.HandleAdminTrackerListRefresh(w, r, verifiedSession{
					Principal: Principal{Authenticated: true, Kind: "owner", UserID: "owner", Role: "owner", IsOwner: true},
				}, isHTTPS)
				return true
			}
			writeJSONResp(w, isHTTPS, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return true
		}
	}

	if isMutatingMethod(r.Method) && !m.isSameOriginRequest(r, origin) {
		writeJSONResp(w, isHTTPS, http.StatusForbidden, map[string]string{"error": "invalid_origin"})
		return true
	}
	sess, ok := m.verifySessionFromRequest(r, isHTTPS, m.cfg.Now())
	if !ok {
		writeJSONResp(w, isHTTPS, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return true
	}
	if isMutatingMethod(r.Method) && !constantTimeEqual(strings.TrimSpace(r.Header.Get("X-CSRF-Token")), sess.CSRF) {
		writeJSONResp(w, isHTTPS, http.StatusForbidden, map[string]string{"error": "invalid_csrf"})
		return true
	}

	switch {
	case p == "/admin/api/state" && r.Method == http.MethodGet:
		m.HandleAdminState(w, r, sess, isHTTPS)
	case p == "/admin/api/users" && r.Method == http.MethodGet:
		m.HandleAdminUsers(w, sess, isHTTPS)
	case p == "/admin/api/mcp/registry" && r.Method == http.MethodGet:
		m.HandleAdminMcpRegistry(w, r, isHTTPS)
	case p == "/admin/api/mcp/test" && r.Method == http.MethodPost:
		m.HandleAdminMcpTest(w, r, sess, origin, isHTTPS)
	case p == "/admin/api/fetch" && r.Method == http.MethodPost:
		m.HandleAdminFetch(w, r, sess, isHTTPS)
	case p == "/admin/api/affinity/clear" && r.Method == http.MethodPost:
		m.HandleAdminAffinityClear(w, r, sess, isHTTPS)
	case p == "/admin/api/events/clear" && r.Method == http.MethodPost:
		m.HandleAdminEventsClear(w, r, sess, isHTTPS)
	case p == "/admin/api/grants/revoke" && r.Method == http.MethodPost:
		m.HandleAdminGrantsRevoke(w, r, sess, isHTTPS)
	case p == "/admin/api/mcp/servers" || p == "/admin/api/mcp/connect" || p == "/admin/api/mcp/disconnect" || strings.HasPrefix(p, "/admin/api/mcp/servers/"):
		m.HandleAdminMcpServers(w, r, sess, origin, isHTTPS)
	case p == "/admin/api/telemetry" && (r.Method == http.MethodGet || r.Method == http.MethodPost):
		m.HandleAdminTelemetry(w, r, sess, isHTTPS)
	case p == "/admin/api/tracker-list/refresh" && r.Method == http.MethodPost:
		m.HandleAdminTrackerListRefresh(w, r, sess, isHTTPS)
	case p == "/admin/settings/robots-bypass" || p == "/admin/api/settings/robots-bypass":
		m.HandleAdminRobotsBypass(w, r, sess, isHTTPS)
	default:
		writeJSONResp(w, isHTTPS, http.StatusNotFound, map[string]string{"error": "not_found"})
	}
	return true
}

// HandleAdminPage renders the /admin Control Center or login HTML.
func (m *Manager) HandleAdminPage(w http.ResponseWriter, r *http.Request, origin string) {
	isHTTPS := isHTTPSOrigin(origin) || r.TLS != nil
	sess, ok := m.verifySessionFromRequest(r, isHTTPS, m.cfg.Now())
	if !ok {
		writeHTML(w, isHTTPS, http.StatusOK, m.loginPage(""))
		return
	}
	writeHTML(w, isHTTPS, http.StatusOK, hubpages.Dashboard(hubpages.DashboardParams{
		ServiceName: m.cfg.ServiceName, McpSlug: m.cfg.McpSlug, SampleURL: "https://example.com/", Origin: origin, CSRF: sess.CSRF,
		UserID: sess.UserID, GitHubLogin: sess.GitHubLogin, Role: sess.Role, Targets: []string{"auto", "agent"}, DefaultTarget: "auto",
	}))
}

func (m *Manager) loginPage(problem string) string {
	return hubpages.Login(hubpages.LoginParams{
		ServiceName: m.cfg.ServiceName, Error: problem, GitHub: m.isGitHubConfigured(), OwnerToken: m.ownerTokenEnabled(),
	})
}

// HandleAdminLogin authenticates POST /admin/login with per-IP brute-force lockout.
func (m *Manager) HandleAdminLogin(w http.ResponseWriter, r *http.Request, origin string) {
	isHTTPS := isHTTPSOrigin(origin) || r.TLS != nil
	if r.Method == http.MethodGet {
		ApplySecurityHeaders(w, isHTTPS)
		http.Redirect(w, r, "/admin", http.StatusFound)
		return
	}
	span := m.startSpan(r, "edgefetch.admin.login", nil)
	finish := func(status int, success bool) {
		span.SetAttribute("auth.success", success)
		span.SetAttribute("http.response.status_code", status)
		span.End(status >= 200 && status < 400, "")
	}
	if r.Method != http.MethodPost {
		finish(http.StatusMethodNotAllowed, false)
		writeJSONResp(w, isHTTPS, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}
	if !m.isSameOriginRequest(r, origin) {
		finish(http.StatusForbidden, false)
		writeJSONResp(w, isHTTPS, http.StatusForbidden, map[string]string{"error": "invalid_origin"})
		return
	}
	now := m.cfg.Now()
	refuse := func(refusal *hubrules.Refusal) {
		finish(refusal.Status, false)
		writeHTML(w, isHTTPS, refusal.Status, m.loginPage(refusal.Message))
	}
	form, tooBig, err := readParams(w, r, 8192)
	if tooBig {
		refuse(hubrules.LoginRefused("payload_too_large", 0))
		return
	}
	if err != nil {
		refuse(&hubrules.Refusal{Status: http.StatusBadRequest, Message: "Invalid login payload."})
		return
	}
	bucket := "admin:" + ResolveClientIP(r, m.cfg.TrustProxy, m.cfg.TrustFly)
	// Check lockout before verifying the token so locked-out IPs get 429 without an oracle or bypass.
	if retry := m.attemptsLocked(bucket, now, hubrules.MaxFailedLogins); retry > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(retry, 10))
		refuse(hubrules.LoginRefused("rate_limited", retry))
		return
	}
	if !hubrules.MatchesSecret(strings.TrimSpace(form["token"]), m.cfg.CallerToken) {
		if retry := m.takeAttempt(bucket, now, attemptWindow, hubrules.MaxFailedLogins); retry > 0 {
			w.Header().Set("Retry-After", strconv.FormatInt(retry, 10))
			refuse(hubrules.LoginRefused("rate_limited", retry))
			return
		}
		refuse(hubrules.LoginRefused("unauthorized", 0))
		return
	}
	m.clearFailedLogin(bucket)
	cookieVal, _ := m.mintAdminCookie(now)
	cookieName := CookieAdminDev
	if isHTTPS {
		cookieName = CookieAdminSecure
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: cookieVal, Path: "/", MaxAge: int(adminSessionTTL.Seconds()),
		HttpOnly: true, Secure: isHTTPS, SameSite: http.SameSiteLaxMode,
	})
	finish(http.StatusFound, true)
	ApplySecurityHeaders(w, isHTTPS)
	http.Redirect(w, r, "/admin", http.StatusFound)
}

// HandleAdminLogout revokes the active session cookie and redirects to /admin.
func (m *Manager) HandleAdminLogout(w http.ResponseWriter, r *http.Request, origin string) {
	isHTTPS := isHTTPSOrigin(origin) || r.TLS != nil
	span := m.startSpan(r, "edgefetch.admin.logout", nil)
	finish := func(status int) {
		span.SetAttribute("http.response.status_code", status)
		span.End(status >= 200 && status < 400, "")
	}
	if !m.isSameOriginRequest(r, origin) {
		finish(http.StatusForbidden)
		writeJSONResp(w, isHTTPS, http.StatusForbidden, map[string]string{"error": "invalid_origin"})
		return
	}
	now := m.cfg.Now()
	sess, ok := m.verifySessionFromRequest(r, isHTTPS, now)
	form, _, _ := readParams(w, r, 4096)
	csrfCand := strings.TrimSpace(form["csrf"])
	if csrfCand == "" {
		csrfCand = strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
	}
	if !ok || !constantTimeEqual(csrfCand, sess.CSRF) {
		finish(http.StatusForbidden)
		writeJSONResp(w, isHTTPS, http.StatusForbidden, map[string]string{"error": "invalid_csrf"})
		return
	}
	expMs := max(sess.ExpMs, now.Add(adminSessionTTL).UnixMilli())
	m.mu.Lock()
	snap := m.snapshotAuthStateLocked()
	for k, v := range m.st.RevokedSessions {
		if v <= now.UnixMilli() {
			delete(m.st.RevokedSessions, k)
		}
	}
	if sess.SigKey != "" {
		m.st.RevokedSessions[sess.SigKey] = expMs
	}
	if sess.JTI != "" {
		m.st.RevokedSessions["jti:"+sha256B64URL(sess.JTI)] = expMs
	}
	if err := m.saveLocked(); err != nil {
		m.restoreAuthStateLocked(snap)
		m.logSaveFailed("admin_logout", err)
		m.mu.Unlock()
		finish(http.StatusInternalServerError)
		writeJSONResp(w, isHTTPS, http.StatusInternalServerError, map[string]string{"error": "state_persist_failed"})
		return
	}
	m.mu.Unlock()

	for _, cname := range []string{CookieAdminSecure, CookieUserSecure, CookieAdminDev, CookieUserDev} {
		http.SetCookie(w, &http.Cookie{Name: cname, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: isHTTPS, SameSite: http.SameSiteLaxMode})
	}
	finish(http.StatusFound)
	ApplySecurityHeaders(w, isHTTPS)
	http.Redirect(w, r, "/admin", http.StatusFound)
}

// HandleAdminState serves GET /admin/api/state.
func (m *Manager) HandleAdminState(w http.ResponseWriter, r *http.Request, sess verifiedSession, isHTTPS bool) {
	var hubSt AdminHubState
	if m.cfg.Callbacks.GetAdminState != nil {
		hubSt, _ = m.cfg.Callbacks.GetAdminState(r.Context())
	}
	if hubSt.AgentsRaw == nil {
		hubSt.AgentsRaw = []any{}
	}
	if hubSt.Affinities == nil {
		hubSt.Affinities = []any{}
	}
	if hubSt.Events == nil {
		hubSt.Events = []any{}
	}
	nowMs := m.cfg.Now().UnixMilli()
	ownerID := sess.EffectiveOwnerID()

	m.mu.Lock()
	grants := make([]map[string]any, 0, len(m.st.Grants))
	for _, g := range m.st.Grants {
		if g.Revoked || g.ExpiresAt <= nowMs || (!sess.IsOwner && g.UserID != ownerID) {
			continue
		}
		grants = append(grants, map[string]any{
			"grantId": g.GrantID, "clientId": g.ClientID, "clientName": g.ClientName,
			"scopes": g.Scopes, "userId": g.UserID, "createdAt": g.CreatedAt, "expiresAt": g.ExpiresAt,
		})
	}
	mcpSummaries := m.listPublicMcpServersLocked(ownerID)
	tel := m.currentTelemetryViewLocked()
	users, totalTokens := []listedUser{}, 0
	if sess.IsOwner {
		users, totalTokens = m.listUsersLocked(nowMs)
	}
	m.mu.Unlock()

	_, vaultOK, _ := mcpfed.ValidateVaultMasterKey(m.vaultKey)
	state := map[string]any{
		"ok": true, "userId": ownerID, "vaultConfigured": vaultOK, "connected": hubSt.Connected, "grants": grants, "mcpServers": mcpSummaries,
		"viewer":     map[string]string{"userId": cmp.Or(sess.UserID, "owner"), "role": sess.Role, "githubLogin": sess.GitHubLogin, "avatarUrl": sess.AvatarURL},
		"mcpClients": []any{}, "users": users, "agents": []any{}, "affinities": []any{}, "events": []any{},
	}
	if sess.IsOwner { // a member sees nothing of the fleet, the events and the other users
		state["distinctPublicIps"], state["agents"], state["affinities"] = hubSt.DistinctPublicIPs, hubSt.AgentsRaw, hubSt.Affinities
		state["events"], state["totalStoredTokens"], state["trackerList"] = hubSt.Events, totalTokens, hubSt.TrackerList
		state["telemetry"], state["devTelemetry"] = tel, tel
		state["updateStatus"] = m.checkForUpdate(r.Context(), hubSt.Agents)
	}
	writeJSONResp(w, isHTTPS, http.StatusOK, state)
}

// testFetchTargets are the places the crawl tester may send a request to.
var testFetchTargets = []string{"auto", "agent"}

// HandleAdminFetch serves POST /admin/api/fetch.
func (m *Manager) HandleAdminFetch(w http.ResponseWriter, r *http.Request, sess verifiedSession, isHTTPS bool) {
	span := m.startSpan(r, "edgefetch.admin.fetch", nil)
	finish := func(status int) {
		span.SetAttribute("http.response.status_code", status)
		span.End(status >= 200 && status < 400, "")
	}
	if !sess.IsOwner {
		finish(http.StatusForbidden)
		writeJSONResp(w, isHTTPS, http.StatusForbidden, map[string]string{"error": "forbidden_role"})
		return
	}
	fields, status, code := readJSONFields(w, r, 65536, true)
	var req AdminFetchRequest
	if code == "" {
		if req, code = hubrules.ReadTestFetch(fields, "auto", testFetchTargets); code != "" {
			status = http.StatusBadRequest
		}
	}
	if code != "" {
		finish(status)
		writeJSONResp(w, isHTTPS, status, map[string]string{"error": code})
		return
	}
	span.SetAttribute("url.full", req.URL)
	if m.cfg.Callbacks.ExecuteAdminFetch == nil {
		finish(http.StatusNotImplemented)
		writeJSONResp(w, isHTTPS, http.StatusNotImplemented, map[string]string{"error": "not_implemented"})
		return
	}
	st, via, outBody, fErr := m.cfg.Callbacks.ExecuteAdminFetch(r.Context(), req)
	if fErr != nil && st == 0 {
		st = http.StatusBadGateway
	}
	if st == 0 {
		st = http.StatusOK
	}
	finish(http.StatusOK)
	writeJSONResp(w, isHTTPS, http.StatusOK, fetchPreview(st, via, outBody))
}

// HandleAdminAffinityClear serves POST /admin/api/affinity/clear with a strict 64 KiB body cap.
func (m *Manager) HandleAdminAffinityClear(w http.ResponseWriter, r *http.Request, sess verifiedSession, isHTTPS bool) {
	span := m.startSpan(r, "edgefetch.admin.affinity.clear", nil)
	finish := func(status int) {
		span.SetAttribute("http.response.status_code", status)
		span.End(status >= 200 && status < 400, "")
	}
	if !sess.IsOwner {
		finish(http.StatusForbidden)
		writeJSONResp(w, isHTTPS, http.StatusForbidden, map[string]string{"error": "forbidden_role"})
		return
	}
	// A broken request must not be read as "all sites".
	fields, status, code := readJSONFields(w, r, 65536, true)
	site := ""
	if code == "" {
		plan := hubrules.ReadAffinityClear(fields)
		if plan.Refusal != nil {
			status, code = plan.Refusal.Status, plan.Refusal.Error
		} else {
			site = plan.SiteID
		}
	}
	if code != "" {
		finish(status)
		writeJSONResp(w, isHTTPS, status, map[string]string{"error": code})
		return
	}
	if m.cfg.Callbacks.ClearAffinities != nil {
		_ = m.cfg.Callbacks.ClearAffinities(r.Context(), site)
	}
	finish(http.StatusOK)
	writeJSONResp(w, isHTTPS, http.StatusOK, map[string]bool{"ok": true})
}

// HandleAdminEventsClear serves POST /admin/api/events/clear.
func (m *Manager) HandleAdminEventsClear(w http.ResponseWriter, r *http.Request, sess verifiedSession, isHTTPS bool) {
	span := m.startSpan(r, "edgefetch.admin.events.clear", nil)
	finish := func(status int) {
		span.SetAttribute("http.response.status_code", status)
		span.End(status >= 200 && status < 400, "")
	}
	if !sess.IsOwner {
		finish(http.StatusForbidden)
		writeJSONResp(w, isHTTPS, http.StatusForbidden, map[string]string{"error": "forbidden_role"})
		return
	}
	if _, tooBig, _ := readCappedBody(w, r, 65536); tooBig {
		finish(http.StatusRequestEntityTooLarge)
		writeJSONResp(w, isHTTPS, http.StatusRequestEntityTooLarge, map[string]string{"error": "payload_too_large"})
		return
	}
	if m.cfg.Callbacks.ClearEvents != nil {
		_ = m.cfg.Callbacks.ClearEvents(r.Context())
	}
	finish(http.StatusOK)
	writeJSONResp(w, isHTTPS, http.StatusOK, map[string]bool{"ok": true})
}

// HandleAdminGrantsRevoke serves POST /admin/api/grants/revoke.
func (m *Manager) HandleAdminGrantsRevoke(w http.ResponseWriter, r *http.Request, sess verifiedSession, isHTTPS bool) {
	span := m.startSpan(r, "edgefetch.admin.grants.revoke", nil)
	finish := func(status int) {
		span.SetAttribute("http.response.status_code", status)
		span.End(status >= 200 && status < 400, "")
	}
	fields, status, code := readJSONFields(w, r, 65536, true)
	gid := ""
	if code == "" {
		role := "member"
		if sess.IsOwner {
			role = "owner"
		}
		plan := hubrules.ReadGrantRevoke(fields, sess.EffectiveOwnerID(), role)
		if plan.Refusal != nil {
			status, code = plan.Refusal.Status, plan.Refusal.Error
		} else {
			gid = plan.GrantID
		}
	}
	if code != "" {
		finish(status)
		writeJSONResp(w, isHTTPS, status, map[string]string{"error": code})
		return
	}
	m.mu.Lock()
	revoked := false
	if g, ok := m.st.Grants[gid]; ok && (sess.IsOwner || g.UserID == sess.EffectiveOwnerID()) {
		snap := m.snapshotAuthStateLocked()
		revoked = m.revokeGrantLocked(gid)
		if err := m.saveLocked(); err != nil {
			m.restoreAuthStateLocked(snap)
			m.logSaveFailed("revoke_grant", err)
			m.mu.Unlock()
			finish(http.StatusInternalServerError)
			writeJSONResp(w, isHTTPS, http.StatusInternalServerError, map[string]string{"error": "state_persist_failed"})
			return
		}
	}
	m.mu.Unlock()
	if revoked {
		facts := map[string]any{"grantId": gid}
		if !sess.IsOwner {
			facts["userId"] = sess.UserID
		}
		m.audit("oauth_grant_revoked", facts)
	}
	span.SetAttribute("admin.grant_id", gid)
	finish(http.StatusOK)
	writeJSONResp(w, isHTTPS, http.StatusOK, map[string]any{"ok": true, "revoked": revoked})
}

func formatRobotsBypassJSON(view mcpfed.RobotsBypassView) map[string]any {
	out := map[string]any{
		"ok":             true,
		"hosts":          view.EffectiveHosts,
		"envHosts":       view.EnvHosts,
		"adminHosts":     view.AdminHosts,
		"effectiveHosts": view.EffectiveHosts,
		"maxHosts":       view.MaxHosts,
	}
	if view.UpdatedAt > 0 {
		out["updatedAt"] = view.UpdatedAt
	}
	if view.UpdatedBy != "" {
		out["updatedBy"] = view.UpdatedBy
	}
	return out
}

// HandleAdminRobotsBypass serves owner-only GET and PUT /admin/settings/robots-bypass.
func (m *Manager) HandleAdminRobotsBypass(w http.ResponseWriter, r *http.Request, sess verifiedSession, isHTTPS bool) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut && r.Method != http.MethodPost {
		writeJSONResp(w, isHTTPS, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}
	spanName := "edgefetch.admin.robots_bypass_get"
	if r.Method != http.MethodGet {
		spanName = "edgefetch.admin.robots_bypass_set"
	}
	span := m.startSpan(r, spanName, map[string]any{"admin.user_id": sess.UserID})
	finish := func(status int, outcome string) {
		span.SetAttribute("admin.outcome", outcome)
		span.SetAttribute("http.response.status_code", status)
		span.End(status >= 200 && status < 400, "")
	}
	if !sess.IsOwner {
		finish(http.StatusForbidden, "forbidden_role")
		writeJSONResp(w, isHTTPS, http.StatusForbidden, map[string]string{"error": "forbidden_role", "message": "Owner role required"})
		return
	}

	if r.Method == http.MethodGet {
		if m.cfg.Callbacks.GetRobotsBypass != nil {
			view, err := m.cfg.Callbacks.GetRobotsBypass(r.Context())
			if err != nil {
				finish(http.StatusInternalServerError, "error")
				writeJSONResp(w, isHTTPS, http.StatusInternalServerError, map[string]string{"error": "settings_read_failed"})
				return
			}
			finish(http.StatusOK, "ok")
			writeJSONResp(w, isHTTPS, http.StatusOK, formatRobotsBypassJSON(view))
			return
		}
		envRaw := strings.TrimSpace(m.getenv("EDGEFETCH_ROBOTS_BYPASS_HOSTS"))
		if envRaw == "" {
			envRaw = strings.TrimSpace(m.getenv("ROBOTS_BYPASS_HOSTS"))
		}
		m.mu.Lock()
		var rec mcpfed.StoredRobotsBypassRecord
		if m.st.RobotsBypass != nil {
			rec = *m.st.RobotsBypass
		}
		m.mu.Unlock()
		view := mcpfed.BuildRobotsBypassView([]string{envRaw}, rec)
		finish(http.StatusOK, "ok")
		writeJSONResp(w, isHTTPS, http.StatusOK, formatRobotsBypassJSON(view))
		return
	}

	fields, status, code := readJSONFields(w, r, 16384, true)
	if code != "" {
		finish(status, code)
		writeJSONResp(w, isHTTPS, status, map[string]string{"error": code})
		return
	}
	rawHosts, refusal := hubrules.ReadBypassHosts(fields)
	if refusal != nil {
		finish(refusal.Status, refusal.Error)
		writeJSONResp(w, isHTTPS, refusal.Status, map[string]any{"ok": false, "error": refusal.Error, "message": refusal.Message})
		return
	}

	actor := sess.UserID
	if actor == "" {
		actor = "owner"
	}
	if m.cfg.Callbacks.SetRobotsBypass != nil {
		view, rErr, sErr := m.cfg.Callbacks.SetRobotsBypass(r.Context(), rawHosts, actor)
		if rErr != nil {
			finish(rErr.Status, rErr.Error)
			writeJSONResp(w, isHTTPS, rErr.Status, map[string]any{"ok": false, "error": rErr.Error, "message": rErr.Message})
			return
		}
		if sErr != nil {
			finish(http.StatusInternalServerError, "error")
			writeJSONResp(w, isHTTPS, http.StatusInternalServerError, map[string]string{"error": "settings_save_failed"})
			return
		}
		span.SetAttribute("admin.host_count", len(view.AdminHosts))
		finish(http.StatusOK, "ok")
		writeJSONResp(w, isHTTPS, http.StatusOK, formatRobotsBypassJSON(view))
		return
	}

	rec, rErr := mcpfed.NewRobotsBypassRecord(rawHosts, actor, m.cfg.Now().UnixMilli())
	if rErr != nil {
		finish(rErr.Status, rErr.Error)
		writeJSONResp(w, isHTTPS, rErr.Status, map[string]any{"ok": false, "error": rErr.Error, "message": rErr.Message})
		return
	}
	m.mu.Lock()
	prev := m.st.RobotsBypass
	m.st.RobotsBypass = &rec
	if err := m.saveLocked(); err != nil {
		m.st.RobotsBypass = prev
		m.logSaveFailed("robots_bypass", err)
		m.mu.Unlock()
		finish(http.StatusInternalServerError, "state_persist_failed")
		writeJSONResp(w, isHTTPS, http.StatusInternalServerError, map[string]any{"ok": false, "error": "state_persist_failed"})
		return
	}
	m.mu.Unlock()
	envRaw := strings.TrimSpace(m.getenv("EDGEFETCH_ROBOTS_BYPASS_HOSTS"))
	if envRaw == "" {
		envRaw = strings.TrimSpace(m.getenv("ROBOTS_BYPASS_HOSTS"))
	}
	view := mcpfed.BuildRobotsBypassView([]string{envRaw}, rec)
	span.SetAttribute("admin.host_count", len(view.AdminHosts))
	finish(http.StatusOK, "ok")
	writeJSONResp(w, isHTTPS, http.StatusOK, formatRobotsBypassJSON(view))
}
