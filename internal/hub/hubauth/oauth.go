package hubauth

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/hubpages"
	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

func (m *Manager) startOAuthSpan(r *http.Request, op string) (*otel.ActiveSpan, func(int, string)) {
	span := m.startSpan(r, "edgefetch.oauth."+op, map[string]any{"oauth.op": op})
	return span, func(status int, outcome string) {
		span.SetAttribute("http.response.status_code", status)
		span.SetAttribute("oauth.outcome", outcome)
		span.End(status >= 200 && status < 400, "")
	}
}

func oauthHTMLErr(w http.ResponseWriter, isHTTPS bool, finish func(int, string), status int, outcome, msg string) {
	finish(status, outcome)
	writeHTML(w, isHTTPS, status, msg)
}

func serveDiscoveryJSON(w http.ResponseWriter, r *http.Request, origin string, build func(string) map[string]any) {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	isHTTPS := isHTTPSOrigin(origin)
	if r.Method == http.MethodOptions {
		ApplySecurityHeaders(w, isHTTPS)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		writeJSONResp(w, isHTTPS, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}
	writeJSONResp(w, isHTTPS, http.StatusOK, build(origin))
}

// HandleOAuthOrWellKnown dispatches OAuth 2.1 and RFC 9728/8414 discovery routes, returning true if handled.
func (m *Manager) HandleOAuthOrWellKnown(w http.ResponseWriter, r *http.Request, origin string) bool {
	trimmedPath := r.URL.Path
	if len(trimmedPath) > 1 {
		trimmedPath = strings.TrimRight(trimmedPath, "/")
	}
	if strings.HasPrefix(r.URL.Path, "/.well-known/") || strings.HasPrefix(r.URL.Path, "/oauth/") || trimmedPath == "/mcp/.well-known/openid-configuration" {
		if from := strings.TrimSpace(r.Header.Get("Origin")); from != "" {
			if trusted, cors := hubrules.OAuthBrowserOrigin(from, origin, m.cfg.RedirectAllowlist); trusted {
				for k, v := range cors {
					w.Header().Set(k, v)
				}
			}
		}
		if r.Method == http.MethodOptions && strings.HasPrefix(r.URL.Path, "/oauth/") {
			ApplySecurityHeaders(w, isHTTPSOrigin(origin))
			w.WriteHeader(http.StatusNoContent)
			return true
		}
	}
	switch trimmedPath {
	case "/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp":
		m.HandleProtectedResourceMetadata(w, r, origin)
		return true
	case "/.well-known/oauth-authorization-server",
		"/.well-known/oauth-authorization-server/mcp",
		"/.well-known/openid-configuration",
		"/.well-known/openid-configuration/mcp",
		"/mcp/.well-known/openid-configuration":
		m.HandleAuthServerMetadata(w, r, origin)
		return true
	case "/oauth/register":
		m.HandleRegister(w, r, strings.TrimRight(strings.TrimSpace(origin), "/"))
		return true
	case "/oauth/authorize":
		m.HandleAuthorize(w, r, origin)
		return true
	case "/oauth/token":
		m.HandleToken(w, r, origin)
		return true
	case "/oauth/revoke":
		m.HandleRevoke(w, r)
		return true
	default:
		return false
	}
}

// HandleProtectedResourceMetadata serves RFC 9728 Protected Resource Metadata.
func (m *Manager) HandleProtectedResourceMetadata(w http.ResponseWriter, r *http.Request, origin string) {
	serveDiscoveryJSON(w, r, origin, func(orig string) map[string]any { return hubrules.ResourceMetadata(orig, m.cfg.ServiceName) })
}

// HandleAuthServerMetadata serves RFC 8414 Authorization Server Metadata.
func (m *Manager) HandleAuthServerMetadata(w http.ResponseWriter, r *http.Request, origin string) {
	serveDiscoveryJSON(w, r, origin, hubrules.ServerMetadata)
}

// takeAttempt counts one use of a limited endpoint, or returns after how many seconds it may be used again.
func (m *Manager) takeAttempt(bucket string, now time.Time, window time.Duration, limit int) int64 {
	if retry := m.attemptsLocked(bucket, now, limit); retry > 0 {
		return retry
	}
	m.countAttempt(bucket, now, window)
	return 0
}

func oauthRefuse(w http.ResponseWriter, isHTTPS bool, finish func(int, string), e *hubrules.OAuthError) {
	finish(e.Status, e.Outcome)
	body := map[string]string{"error": e.Code}
	if e.Description != "" {
		body["error_description"] = e.Description
	}
	writeJSONResp(w, isHTTPS, e.Status, body)
}

func (m *Manager) logRejectedRegistration(r *http.Request, body string, refused *hubrules.OAuthError) {
	if !hubrules.IsTruthySwitch(m.getenv("EDGEFETCH_OAUTH_REGISTER_LOG")) {
		return
	}
	log := m.cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	diag := hubrules.SummarizeRejectedRegistration(body, r.Header.Get("User-Agent"), refused)
	log.Warn("edgefetch.oauth_register_rejected",
		"reason", diag.Reason,
		"problem", diag.Problem,
		"redirect_uris", diag.RedirectURIs,
		"grant_types", diag.GrantTypes,
		"response_types", diag.ResponseTypes,
		"token_endpoint_auth_method", diag.TokenEndpointAuthMethod,
		"user_agent", diag.UserAgent,
	)
}

// HandleRegister implements POST /oauth/register (RFC 7591 Dynamic Client Registration).
func (m *Manager) HandleRegister(w http.ResponseWriter, r *http.Request, origin string) {
	isHTTPS := (r != nil && r.TLS != nil) || isHTTPSOrigin(origin) || isHTTPSOrigin(m.originOf(r))
	span, finish := m.startOAuthSpan(r, "register")
	if r.Method != http.MethodPost {
		refused := hubrules.OAuthRefused("method_not_allowed")
		m.logRejectedRegistration(r, "", refused)
		oauthRefuse(w, isHTTPS, finish, refused)
		return
	}
	now := m.cfg.Now()
	if retry := m.takeAttempt("reg:"+ResolveClientIP(r, m.cfg.TrustProxy, m.cfg.TrustFly), now, attemptWindow, hubrules.MaxRegistrations); retry > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(retry, 10))
		refused := hubrules.OAuthRefused("registration_limit")
		m.logRejectedRegistration(r, "", refused)
		oauthRefuse(w, isHTTPS, finish, refused)
		return
	}
	buf, tooBig, err := readCappedBody(w, r, 16384)
	if tooBig || err != nil {
		refused := hubrules.OAuthRefused("registration_too_large")
		m.logRejectedRegistration(r, "", refused)
		oauthRefuse(w, isHTTPS, finish, refused)
		return
	}
	client, refused := hubrules.ReadRegistration(string(buf), origin, m.cfg.RedirectAllowlist)
	if refused != nil {
		m.logRejectedRegistration(r, string(buf), refused)
		oauthRefuse(w, isHTTPS, finish, refused)
		return
	}
	globalWindow := time.Duration(hubrules.GlobalRegistrationWindowMs) * time.Millisecond
	if retry := m.takeAttempt("reg:__global__", now, globalWindow, hubrules.MaxGlobalRegistrationsPerMinute); retry > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(retry, 10))
		limitRefusal := hubrules.OAuthRefused("registration_limit")
		m.logRejectedRegistration(r, string(buf), limitRefusal)
		oauthRefuse(w, isHTTPS, finish, limitRefusal)
		return
	}
	client.ClientID = "mcp_" + randomHex(12)
	replyClient := client
	if client.NeedsSecret() {
		secret := "efs_" + randomB64URL(32)
		client.ClientSecretHash = sha256B64URL(secret)
		replyClient.ClientSecretHash = client.ClientSecretHash
		replyClient.ClientSecret = secret
	}
	client.ClientSecret = ""
	m.storeClient(client, now)

	span.SetAttribute("oauth.client_id", client.ClientID)
	finish(http.StatusCreated, "registered")
	writeJSONResp(w, isHTTPS, http.StatusCreated, replyClient.RegistrationReply(now.UnixMilli()))
}

func (m *Manager) logRejectedToken(r *http.Request, grantType, clientID, authMethod string, refused *hubrules.OAuthError) {
	if !hubrules.IsTruthySwitch(m.getenv("EDGEFETCH_OAUTH_REGISTER_LOG")) {
		return
	}
	log := m.cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	diag := hubrules.SummarizeRejectedTokenRequest(grantType, clientID, authMethod, r.Header.Get("User-Agent"), refused)
	log.Warn(diag["msg"],
		"grant_type", diag["grantType"],
		"reason", diag["reason"],
		"code", diag["code"],
		"problem", diag["problem"],
		"client_id", diag["clientId"],
		"auth_method", diag["authMethod"],
		"user_agent", diag["userAgent"],
	)
}

// storeClient saves a client. Ungranted clients with no pending authorization code are evicted only outside the
// ProtectedRecentOAuthClients newest entries once older than PendingClientProtectMs, with a hard ceiling of MaxStoredOAuthClients.
func (m *Manager) storeClient(c hubrules.Client, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	nowMs := now.UnixMilli()
	if _, known := m.st.Clients[c.ClientID]; !known && len(m.st.Clients) >= hubrules.ProtectedRecentOAuthClients {
		active := map[string]bool{}
		for _, g := range m.st.Grants {
			if !g.Revoked {
				active[g.ClientID] = true
			}
		}
		for _, cd := range m.st.Codes {
			if cd.ExpiresAt > nowMs {
				active[cd.ClientID] = true
			}
		}
		type candidate struct {
			id        string
			createdAt int64
		}
		var ungranted []candidate
		for id, client := range m.st.Clients {
			if !active[id] {
				ungranted = append(ungranted, candidate{id: id, createdAt: client.CreatedAt})
			}
		}
		slices.SortFunc(ungranted, func(a, b candidate) int {
			if a.createdAt != b.createdAt {
				return int(b.createdAt - a.createdAt)
			}
			return strings.Compare(a.id, b.id)
		})
		protectBefore := nowMs - hubrules.PendingClientProtectMs
		for i := hubrules.ProtectedRecentOAuthClients - 1; i < len(ungranted); i++ {
			if ungranted[i].createdAt <= protectBefore || i >= hubrules.MaxStoredOAuthClients-1 {
				delete(m.st.Clients, ungranted[i].id)
			}
		}
	}
	stored := OAuthClient{ClientID: c.ClientID, ClientName: c.ClientName, RedirectURIs: c.RedirectURIs, CreatedAt: nowMs}
	if c.NeedsSecret() && c.ClientSecretHash != "" {
		stored.TokenEndpointAuthMethod = c.EffectiveAuthMethod()
		stored.ClientSecretHash = c.ClientSecretHash
	}
	m.st.Clients[c.ClientID] = stored
	if err := m.saveLocked(); err != nil {
		m.logSaveFailed("register_client", err)
	}
}

func (m *Manager) clientRulesRecordLocked(clientID string) *hubrules.Client {
	c, known := m.st.Clients[strings.TrimSpace(clientID)]
	if !known {
		return nil
	}
	return &hubrules.Client{
		ClientID:                c.ClientID,
		ClientName:              c.ClientName,
		RedirectURIs:            c.RedirectURIs,
		TokenEndpointAuthMethod: c.TokenEndpointAuthMethod,
		ClientSecretHash:        c.ClientSecretHash,
	}
}

// findClient returns a registered client, or the one that a Client ID Metadata Document describes, or nil.
func (m *Manager) findClient(ctx context.Context, clientID, origin string) *hubrules.Client {
	m.mu.Lock()
	c, known := m.st.Clients[clientID]
	m.mu.Unlock()
	if known {
		return &hubrules.Client{ClientID: c.ClientID, ClientName: c.ClientName, RedirectURIs: c.RedirectURIs}
	}
	if !hubrules.IsClientDocument(clientID, origin, m.cfg.RedirectAllowlist) {
		return nil
	}
	parsedID, err := url.Parse(clientID)
	if err != nil || parsedID.Hostname() == "" {
		return nil
	}
	selfHost := ""
	if originURL, oErr := url.Parse(strings.TrimSpace(origin)); oErr == nil && originURL.Hostname() != "" {
		selfHost = originURL.Hostname()
	} else if pubURL, pErr := url.Parse(strings.TrimSpace(m.cfg.PublicOrigin)); pErr == nil && pubURL.Hostname() != "" {
		selfHost = pubURL.Hostname()
	}
	if reason, _ := publichost.CheckURL(parsedID, selfHost); reason != "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, clientID, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "EdgeFetch (bot@edgefetch.dev)")
	client := *m.cimdClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<10+1))
	if err != nil {
		return nil
	}
	found := hubrules.ReadClientDocument(clientID, resp.StatusCode, string(body), origin, m.cfg.RedirectAllowlist)
	if found != nil {
		m.storeClient(*found, m.cfg.Now())
	}
	return found
}

// HandleAuthorize serves GET and POST /oauth/authorize (OAuth 2.1 + PKCE S256 consent).
func (m *Manager) HandleAuthorize(w http.ResponseWriter, r *http.Request, origin string) {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	isHTTPS := isHTTPSOrigin(origin)
	span, finish := m.startOAuthSpan(r, "authorize")
	refuse := func(refused *hubrules.Refusal) {
		if refused.Location != "" {
			finish(refused.Status, refused.Outcome)
			ApplySecurityHeaders(w, isHTTPS)
			http.Redirect(w, r, refused.Location, refused.Status)
			return
		}
		oauthHTMLErr(w, isHTTPS, finish, refused.Status, refused.Outcome, refused.Message)
	}
	switch r.Method {
	case http.MethodGet:
		m.showConsent(w, r, origin, span, finish, refuse)
	case http.MethodPost:
		m.answerConsent(w, r, origin, span, finish, refuse)
	default:
		oauthRefuse(w, isHTTPS, finish, hubrules.OAuthRefused("method_not_allowed"))
	}
}

func consentCookie(value string, maxAge int, isHTTPS bool) *http.Cookie {
	return &http.Cookie{
		Name: hubrules.CookieName(CookieOAuthCSRFDev, isHTTPS), Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: isHTTPS, SameSite: http.SameSiteLaxMode,
	}
}

func (m *Manager) showConsent(w http.ResponseWriter, r *http.Request, origin string, span *otel.ActiveSpan, finish func(int, string), refuse func(*hubrules.Refusal)) {
	isHTTPS, now := isHTTPSOrigin(origin), m.cfg.Now()
	clientID := strings.TrimSpace(r.URL.Query().Get("client_id"))
	m.mu.Lock()
	_, knownClient := m.st.Clients[clientID]
	m.mu.Unlock()
	if !knownClient && hubrules.IsClientDocument(clientID, origin, m.cfg.RedirectAllowlist) {
		if retry := m.takeAttempt("cimd:"+ResolveClientIP(r, m.cfg.TrustProxy, m.cfg.TrustFly), now, attemptWindow, hubrules.MaxRegistrations); retry > 0 {
			w.Header().Set("Retry-After", strconv.FormatInt(retry, 10))
			oauthHTMLErr(w, isHTTPS, finish, http.StatusTooManyRequests, "rate_limited", "Too many client metadata lookups; please retry shortly.")
			return
		}
	}
	client := m.findClient(r.Context(), clientID, origin)
	consent, refused := hubrules.CheckAuthorize(r.URL.RawQuery, client, origin, m.cfg.RedirectAllowlist)
	if refused != nil {
		refuse(refused)
		return
	}
	consent.CSRF, consent.Exp = randomB64URL(24), now.UnixMilli()+hubrules.ConsentTTLMs
	raw, _ := json.Marshal(consent)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	sess, signedIn := m.verifySessionFromRequest(r, isHTTPS, now)
	page := hubpages.ConsentParams{
		ServiceName: m.cfg.ServiceName, ClientName: consent.ClientName, RedirectURI: consent.RedirectURI, Scopes: consent.Scopes,
		Sealed: payload + "." + hmacB64URL("oauth-consent:"+m.signingSecret, payload), CSRF: consent.CSRF,
		SignedIn:   hubrules.SessionMayConsent(signedIn, sess.Kind == "github", consent.RedirectURI),
		OwnerToken: m.ownerTokenEnabled() || len(strings.TrimSpace(m.cfg.McpToken)) >= hubrules.MinTokenLength,
	}
	if sess.GitHubLogin != "" {
		page.SignedInLabel = "GitHub @" + sess.GitHubLogin
	}
	if m.isGitHubConfigured() {
		page.GitHubLoginURL = "/admin/auth/github?return_to=" + url.QueryEscape(r.URL.RequestURI())
	}
	http.SetCookie(w, consentCookie(consent.CSRF, hubrules.ConsentTTLMs/1000, isHTTPS))
	span.SetAttribute("oauth.client_id", consent.ClientID)
	finish(http.StatusOK, "consent_rendered")
	writeHTML(w, isHTTPS, http.StatusOK, hubpages.Consent(page))
}

// openConsent returns what the consent page showed, or nil if the hub did not sign it.
func (m *Manager) openConsent(sealed string) *hubrules.Consent {
	payload, signature, _ := strings.Cut(sealed, ".")
	if !constantTimeEqual(signature, hmacB64URL("oauth-consent:"+m.signingSecret, payload)) {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	var consent hubrules.Consent
	if err != nil || json.Unmarshal(raw, &consent) != nil {
		return nil
	}
	return &consent
}

func (m *Manager) answerConsent(w http.ResponseWriter, r *http.Request, origin string, span *otel.ActiveSpan, finish func(int, string), refuse func(*hubrules.Refusal)) {
	isHTTPS, now := isHTTPSOrigin(origin), m.cfg.Now()
	if !m.isSameOriginRequest(r, origin) {
		refuse(&hubrules.Refusal{Status: http.StatusForbidden, Outcome: "invalid_origin", Message: "Cross-origin authorization submission rejected."})
		return
	}
	form, tooBig, err := readParams(w, r, 32768)
	if tooBig {
		refuse(&hubrules.Refusal{Status: http.StatusRequestEntityTooLarge, Outcome: "payload_too_large", Message: "Request payload too large."})
		return
	}
	if err != nil {
		refuse(&hubrules.Refusal{Status: http.StatusBadRequest, Outcome: "invalid_request", Message: "Invalid authorization form."})
		return
	}
	consent := m.openConsent(form["sealed"])
	if refused := hubrules.CheckConsent(form, consent, hostCookie(r, CookieOAuthCSRFDev, isHTTPS), origin, m.cfg.RedirectAllowlist, now.UnixMilli()); refused != nil {
		if refused.Outcome == "access_denied" {
			http.SetCookie(w, consentCookie("", -1, isHTTPS))
		}
		refuse(refused)
		return
	}
	userID, role := hubrules.TokenOwner, "owner"
	supplied := strings.TrimSpace(form["owner_token"])
	if supplied == "" {
		supplied = strings.TrimSpace(form["token"])
	}
	bucket := "oauth:" + ResolveClientIP(r, m.cfg.TrustProxy, m.cfg.TrustFly)
	sess, signedIn := m.verifySessionFromRequest(r, isHTTPS, now)
	switch {
	case hubrules.SessionMayConsent(signedIn, sess.Kind == "github", consent.RedirectURI):
		userID, role = sess.UserID, sess.Role
	case m.attemptsLocked(bucket, now, hubrules.MaxFailedLogins) > 0:
		retry := m.attemptsLocked(bucket, now, hubrules.MaxFailedLogins)
		w.Header().Set("Retry-After", strconv.FormatInt(retry, 10))
		refuse(hubrules.ConsentRefused("rate_limited", retry))
		return
	case m.isOwnerToken(supplied):
		m.clearFailedLogin(bucket)
	default:
		if retry := m.takeAttempt(bucket, now, attemptWindow, hubrules.MaxFailedLogins); retry > 0 {
			w.Header().Set("Retry-After", strconv.FormatInt(retry, 10))
			refuse(hubrules.ConsentRefused("rate_limited", retry))
			return
		}
		outcome := "unauthorized"
		if !m.ownerTokenEnabled() && len(strings.TrimSpace(m.cfg.McpToken)) < hubrules.MinTokenLength {
			outcome = "github_only"
		}
		refuse(hubrules.ConsentRefused(outcome, 0))
		return
	}
	rawCode := "efc_" + randomB64URL(32)
	stored := m.storeCode(oauthCodeRecord{
		CodeHash: sha256B64URL(rawCode), ClientID: consent.ClientID, ClientName: consent.ClientName, RedirectURI: consent.RedirectURI,
		CodeChallenge: consent.CodeChallenge, Scopes: consent.Scopes, Resource: consent.Resource,
		UserID: userID, Role: role, ExpiresAt: now.UnixMilli() + hubrules.CodeTTLMs,
	}, now.UnixMilli())
	if !stored {
		w.Header().Set("Retry-After", "2")
		oauthRefuse(w, isHTTPS, finish, hubrules.OverQuota("Global OAuth authorization code capacity reached; retry shortly"))
		return
	}
	http.SetCookie(w, consentCookie("", -1, isHTTPS))
	span.SetAttribute("oauth.client_id", consent.ClientID)
	refuse(&hubrules.Refusal{Status: http.StatusFound, Outcome: "approved", Location: hubrules.CodeLocation(*consent, rawCode, origin)})
}

func (m *Manager) quotaLocked(userID string) hubrules.Quota {
	user := m.userLocked(userID)
	if user != nil && user.Disabled {
		user = nil
	}
	return m.cfg.signInSettings().QuotaFor(userID, user)
}

// storeCode saves a code. The oldest codes of a user who has too many go; it returns false if the hub has too many.
func (m *Manager) storeCode(rec oauthCodeRecord, nowMs int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	quota := m.quotaLocked(rec.UserID)
	var own []oauthCodeRecord
	for hash, code := range m.st.Codes {
		if code.Consumed || code.ExpiresAt <= nowMs {
			delete(m.st.Codes, hash)
		} else if code.UserID == rec.UserID {
			own = append(own, code)
		}
	}
	slices.SortFunc(own, func(a, b oauthCodeRecord) int { return cmp.Compare(a.ExpiresAt, b.ExpiresAt) })
	for len(own) >= quota.Codes {
		delete(m.st.Codes, own[0].CodeHash)
		own = own[1:]
	}
	if len(m.st.Codes) >= quota.GlobalCodes {
		return false
	}
	m.st.Codes[rec.CodeHash] = rec
	if err := m.saveLocked(); err != nil {
		delete(m.st.Codes, rec.CodeHash)
		m.logSaveFailed("issue_auth_code", err)
		return false
	}
	return true
}

// grantRoomLocked reports whether the user may have one more grant.
func (m *Manager) grantRoomLocked(userID string, nowMs int64) bool {
	quota, own, all := m.quotaLocked(userID), 0, 0
	for _, g := range m.st.Grants {
		if !g.Revoked && g.ExpiresAt > nowMs {
			all++
			if g.UserID == userID {
				own++
			}
		}
	}
	return own < quota.Grants && all < quota.GlobalTokens/3
}

func (m *Manager) issueAccessTokenLocked(g *OAuthGrant, nowMs int64, fixedToken string) string {
	overlapEnd := nowMs + hubrules.AccessOverlapGraceMs
	// Keep strictly at most 1 prior unexpired access token (the most recent one) during the 60s rotation overlap window,
	// evicting any older overlapped tokens to match Worker SQLite's single prev_access_hash column.
	bestHash := ""
	var bestCreatedAt, bestExpiresAt int64
	for hash, at := range m.st.AccessTokens {
		if at.ExpiresAt <= nowMs {
			delete(m.st.AccessTokens, hash)
			continue
		}
		if at.GrantID != g.GrantID {
			continue
		}
		if bestHash == "" || at.CreatedAt > bestCreatedAt || (at.CreatedAt == bestCreatedAt && at.ExpiresAt > bestExpiresAt) {
			bestHash, bestCreatedAt, bestExpiresAt = hash, at.CreatedAt, at.ExpiresAt
		}
	}
	for hash, at := range m.st.AccessTokens {
		if at.GrantID != g.GrantID {
			continue
		}
		if hash != bestHash {
			delete(m.st.AccessTokens, hash)
			continue
		}
		if at.ExpiresAt > overlapEnd {
			at.ExpiresAt = overlapEnd
			m.st.AccessTokens[hash] = at
		}
	}
	tok := fixedToken
	if tok == "" {
		tok = "efa_" + randomB64URL(32)
	}
	at := oauthAccessToken{TokenHash: sha256B64URL(tok), GrantID: g.GrantID, ClientID: g.ClientID, UserID: g.UserID, Role: g.Role}
	at.Scopes, at.Resource, at.CreatedAt, at.ExpiresAt = slices.Clone(g.Scopes), g.Resource, nowMs, nowMs+hubrules.AccessTokenTTLMs
	m.st.AccessTokens[at.TokenHash] = at
	return tok
}

// issueRefreshTokenLocked moves the grant to its next generation. The secret ends in a signature over the grant and the
// generation, so that an old token is recognised later without a list of all old tokens.
func (m *Manager) issueRefreshTokenLocked(g *OAuthGrant, nowMs int64, fixedRandom string) string {
	g.CurrentGen++
	secret := fixedRandom
	if secret == "" {
		secret = randomB64URL(24)
	}
	secret += m.signRefreshSecret(g, g.CurrentGen, secret)
	g.UsedSecretHash, g.RefreshSecretHash = g.RefreshSecretHash, sha256B64URL(secret)
	g.LastUsedAt = nowMs
	g.ExpiresAt = nowMs + hubrules.RefreshTokenTTLMs
	return fmt.Sprintf("efr_%s.%d.%s", g.GrantID, g.CurrentGen, secret)
}

func (m *Manager) deterministicTokenRandom(label, presentedRefresh, clientID string, length int) string {
	mac := hmacB64URL(label+":"+m.signingSecret, sha256B64URL(presentedRefresh)+"."+strings.TrimSpace(clientID))
	if len(mac) > length {
		return mac[:length]
	}
	return mac
}

const (
	refreshSignatureLength = 22
	rotationBucket         = "rotate:"
)

func (m *Manager) signRefreshSecret(g *OAuthGrant, gen int, random string) string {
	return hmacB64URL("efr-go:"+m.signingSecret, fmt.Sprintf("%s.%d.%s.%s", g.GrantID, gen, g.ClientID, random))[:refreshSignatureLength]
}

// storedRefreshLocked returns the grant of a refresh token, or nil unless the hub issued this very token.
func (m *Manager) storedRefreshLocked(token string) (*OAuthGrant, *hubrules.StoredRefresh) {
	grantID, gen, secret, ok := parseRefreshToken(token)
	g := m.st.Grants[grantID]
	if !ok || g == nil || g.Revoked {
		return nil, nil
	}
	hash, used := sha256B64URL(secret), gen < g.CurrentGen
	genuine := gen == g.CurrentGen && constantTimeEqual(hash, g.RefreshSecretHash) ||
		gen == g.CurrentGen-1 && constantTimeEqual(hash, g.UsedSecretHash)
	if split := len(secret) - refreshSignatureLength; !genuine && used && split > 0 {
		genuine = constantTimeEqual(secret[split:], m.signRefreshSecret(g, gen, secret[:split]))
	}
	if !genuine {
		return nil, nil
	}
	return g, &hubrules.StoredRefresh{ClientID: g.ClientID, ExpiresAt: g.ExpiresAt, Used: used}
}

// HandleToken implements POST /oauth/token (authorization_code + rotating refresh_token).
func (m *Manager) HandleToken(w http.ResponseWriter, r *http.Request, origin string) {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	isHTTPS := isHTTPSOrigin(origin)
	span, finish := m.startOAuthSpan(r, "token")
	if r.Method != http.MethodPost {
		oauthRefuse(w, isHTTPS, finish, hubrules.OAuthRefused("method_not_allowed"))
		return
	}
	params, tooBig, err := readParams(w, r, 32768)
	if tooBig {
		oauthRefuse(w, isHTTPS, finish, hubrules.OAuthRefused("payload_too_large"))
		return
	}
	hasBasic := false
	if err == nil {
		if authValues := r.Header.Values("Authorization"); len(authValues) > 1 {
			err = fmt.Errorf("multiple Authorization headers are not allowed")
		} else if len(authValues) == 1 {
			hasBasic = hubrules.HasBasicAuthScheme(authValues[0])
			err = hubrules.ApplyBasicClientAuth(params, authValues[0])
		}
	}
	if err != nil {
		refused := &hubrules.OAuthError{Status: http.StatusBadRequest, Outcome: "invalid_request", Code: "invalid_request", Description: err.Error()}
		m.logRejectedToken(r, params["grant_type"], params["client_id"], boolAuthMethod(hasBasic), refused)
		oauthRefuse(w, isHTTPS, finish, refused)
		return
	}
	span.SetAttribute("oauth.grant_type", params["grant_type"])
	var tokens issuedTokens
	var refused *hubrules.OAuthError
	switch params["grant_type"] {
	case "authorization_code":
		tokens, refused = m.exchangeCode(params, origin)
	case "refresh_token":
		tokens, refused = m.rotateTokens(params)
	default:
		refused = hubrules.OAuthRefused("unsupported_grant_type")
	}
	if tokens.grant.GrantID != "" {
		span.SetAttribute("oauth.client_id", tokens.grant.ClientID)
		span.SetAttribute("oauth.grant_id", tokens.grant.GrantID)
	}
	if refused != nil {
		if refused.Outcome == "replay_detected" {
			span.SetAttribute("oauth.replay_detected", true)
			m.audit("oauth_refresh_replay_revoked", map[string]any{"grantId": tokens.grant.GrantID, "clientId": tokens.grant.ClientID})
		}
		if refused.Status == http.StatusUnauthorized && refused.Code == "invalid_client" && hasBasic {
			w.Header().Set("WWW-Authenticate", `Basic realm="oauth"`)
		}
		if refused.Status == http.StatusTooManyRequests || refused.Status == http.StatusServiceUnavailable {
			w.Header().Set("Retry-After", strconv.FormatInt(max(2, tokens.retryAfterSec), 10))
		}
		m.logRejectedToken(r, params["grant_type"], params["client_id"], cmp.Or(tokens.authMethod, boolAuthMethod(hasBasic)), refused)
		oauthRefuse(w, isHTTPS, finish, refused)
		return
	}
	g := tokens.grant
	if tokens.outcome == "issued" {
		m.audit("oauth_token_issued", map[string]any{
			"grantId": g.GrantID, "clientId": g.ClientID, "clientName": g.ClientName, "userId": g.UserID, "scopes": g.Scopes,
		})
	}
	finish(http.StatusOK, tokens.outcome)
	writeJSONResp(w, isHTTPS, http.StatusOK, hubrules.TokenReply(tokens.access, tokens.refresh, g.Scopes, g.Resource))
}

type issuedTokens struct {
	outcome, access, refresh, authMethod string
	grant                                OAuthGrant
	retryAfterSec                        int64
}

func boolAuthMethod(hasBasic bool) string {
	if hasBasic {
		return "client_secret_basic"
	}
	return "none"
}

func (m *Manager) verifyConfidentialClient(clientID, secret string) (confidential bool, authMethod string, refused *hubrules.OAuthError) {
	m.mu.Lock()
	c := m.clientRulesRecordLocked(clientID)
	m.mu.Unlock()
	if c == nil || c.ClientSecretHash == "" {
		return false, "none", nil
	}
	presentedHash := ""
	if secret != "" {
		presentedHash = sha256B64URL(secret)
	}
	return true, c.EffectiveAuthMethod(), hubrules.VerifyClientSecret(c, clientID, presentedHash)
}

// exchangeCode authenticates confidential clients BEFORE using up an authorization code.
// Even a wrong request after client auth consumes the code: whoever sent it has the code, so it leaked.
func (m *Manager) exchangeCode(params map[string]string, origin string) (issuedTokens, *hubrules.OAuthError) {
	request, refused := hubrules.ReadCodeRequest(params)
	if refused != nil {
		return issuedTokens{}, refused
	}
	_, authMethod, clientErr := m.verifyConfidentialClient(request.ClientID, params["client_secret"])
	if clientErr != nil {
		return issuedTokens{authMethod: authMethod}, clientErr
	}
	nowMs, hash := m.cfg.Now().UnixMilli(), sha256B64URL(request.Code)
	m.mu.Lock()
	rec, exists := m.st.Codes[hash]
	if exists {
		delete(m.st.Codes, hash)
		if err := m.saveLocked(); err != nil {
			m.logSaveFailed("consume_auth_code", err)
		}
	}
	m.mu.Unlock()
	var issued *hubrules.Consent
	if exists && !rec.Consumed && rec.ExpiresAt > nowMs {
		issued = &hubrules.Consent{ClientID: rec.ClientID, RedirectURI: rec.RedirectURI, CodeChallenge: rec.CodeChallenge, Resource: rec.Resource}
	}
	if refused = hubrules.CheckCode(params, issued, sha256B64URL(request.Verifier), origin); refused != nil {
		return issuedTokens{authMethod: authMethod}, refused
	}
	check := m.liveRole(rec.UserID, rec.Role, false)
	if check.Status != "ok" {
		return issuedTokens{authMethod: authMethod}, hubrules.UserRefused(check)
	}
	g := &OAuthGrant{
		GrantID: "efg_" + randomHex(12), ClientID: rec.ClientID, ClientName: rec.ClientName, UserID: rec.UserID, Role: check.Role,
		Scopes: slices.Clone(rec.Scopes), Resource: rec.Resource, CreatedAt: nowMs,
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.grantRoomLocked(rec.UserID, nowMs) {
		return issuedTokens{authMethod: authMethod}, hubrules.OverQuota("Per-user OAuth grant quota exceeded; revoke unused grants in /admin")
	}
	snap := m.snapshotAuthStateLocked()
	tokens := issuedTokens{
		outcome:    "issued",
		authMethod: authMethod,
		refresh:    m.issueRefreshTokenLocked(g, nowMs, ""),
		access:     m.issueAccessTokenLocked(g, nowMs, ""),
	}
	m.st.Grants[g.GrantID] = g
	if err := m.saveLocked(); err != nil {
		m.restoreAuthStateLocked(snap)
		m.logSaveFailed("issue_grant", err)
		return issuedTokens{authMethod: authMethod}, &hubrules.OAuthError{Status: http.StatusInternalServerError, Outcome: "state_persist_failed", Code: "server_error", Description: "failed to persist OAuth grant"}
	}
	tokens.grant = *g
	return tokens, nil
}

// rotateTokens swaps a refresh token for a new pair (idempotent inside the 30s grace window for confidential clients).
// The user is checked before anything changes, so that an outage of GitHub costs nobody their token.
func (m *Manager) rotateTokens(params map[string]string) (issuedTokens, *hubrules.OAuthError) {
	token, clientID := strings.TrimSpace(params["refresh_token"]), strings.TrimSpace(params["client_id"])
	if token == "" || clientID == "" {
		return issuedTokens{}, hubrules.OAuthRefused("missing_refresh_token")
	}
	confidential, authMethod, clientErr := m.verifyConfidentialClient(clientID, params["client_secret"])
	if clientErr != nil {
		return issuedTokens{authMethod: authMethod}, clientErr
	}
	g, _, refused, retry := m.checkRotation(token, clientID, confidential)
	if refused != nil {
		return issuedTokens{grant: g, authMethod: authMethod, retryAfterSec: retry}, refused
	}
	// GitHub may be asked here, so the lock is not held. The token is checked again after it.
	check := m.liveRole(g.UserID, g.Role, true)
	if check.Status != "ok" {
		if check.Status == "refused" {
			m.mu.Lock()
			m.revokeGrantLocked(g.GrantID)
			if err := m.saveLocked(); err != nil {
				m.logSaveFailed("revoke_refused_user_grant", err)
			}
			m.mu.Unlock()
		}
		return issuedTokens{grant: g, authMethod: authMethod}, hubrules.UserRefused(check)
	}
	if g, _, refused, retry = m.checkRotation(token, clientID, confidential); refused != nil {
		return issuedTokens{grant: g, authMethod: authMethod, retryAfterSec: retry}, refused
	}
	detRefreshRand := m.deterministicTokenRandom("efr-go-r", token, clientID, 24)
	detAccessTok := "efa_" + m.deterministicTokenRandom("efr-go-a", token, clientID, 32)
	now := m.cfg.Now()
	nowMs := now.UnixMilli()
	m.mu.Lock()
	defer m.mu.Unlock()
	live, stored := m.storedRefreshLocked(token)
	if stored == nil || live == nil || live.ClientID != clientID || live.ExpiresAt <= nowMs {
		return issuedTokens{grant: g, authMethod: authMethod}, hubrules.OAuthRefused("invalid_grant")
	}
	if stored.Used {
		_, gen, secret, ok := parseRefreshToken(token)
		withinGrace := confidential && ok &&
			live.ClientID == clientID && live.ExpiresAt > nowMs &&
			gen == live.CurrentGen-1 &&
			constantTimeEqual(sha256B64URL(secret), live.UsedSecretHash) &&
			live.LastUsedAt > 0 && nowMs >= live.LastUsedAt &&
			nowMs-live.LastUsedAt <= hubrules.ConfidentialRefreshGraceMs
		if !withinGrace {
			return issuedTokens{grant: g, authMethod: authMethod}, hubrules.OAuthRefused("invalid_grant")
		}
		replaySecret := detRefreshRand + m.signRefreshSecret(live, live.CurrentGen, detRefreshRand)
		if !constantTimeEqual(sha256B64URL(replaySecret), live.RefreshSecretHash) {
			return issuedTokens{grant: g, authMethod: authMethod}, hubrules.OAuthRefused("invalid_grant")
		}
		return issuedTokens{
			outcome:    "rotated_grace",
			authMethod: authMethod,
			refresh:    fmt.Sprintf("efr_%s.%d.%s", live.GrantID, live.CurrentGen, replaySecret),
			access:     detAccessTok,
			grant:      *live,
		}, nil
	}
	snap := m.snapshotAuthStateLocked()
	prevBucket, hadBucket := m.loginFails[rotationBucket+live.GrantID]
	m.countAttemptLocked(rotationBucket+live.GrantID, now, hubrules.RotationWindowMs*time.Millisecond)
	live.Role = check.Role
	tokens := issuedTokens{
		outcome:    "rotated",
		authMethod: authMethod,
		refresh:    m.issueRefreshTokenLocked(live, nowMs, detRefreshRand),
		access:     m.issueAccessTokenLocked(live, nowMs, detAccessTok),
	}
	if err := m.saveLocked(); err != nil {
		m.restoreAuthStateLocked(snap)
		if hadBucket {
			m.loginFails[rotationBucket+live.GrantID] = prevBucket
		} else {
			delete(m.loginFails, rotationBucket+live.GrantID)
		}
		m.logSaveFailed("rotate_tokens", err)
		return issuedTokens{authMethod: authMethod}, &hubrules.OAuthError{Status: http.StatusInternalServerError, Outcome: "state_persist_failed", Code: "server_error", Description: "failed to persist rotated tokens"}
	}
	tokens.grant = *live
	return tokens, nil
}

// checkRotation applies the rules for refresh tokens, and ends the grant if a used token came back outside the grace window.
func (m *Manager) checkRotation(token, clientID string, confidential bool) (OAuthGrant, bool, *hubrules.OAuthError, int64) {
	nowMs := m.cfg.Now().UnixMilli()
	m.mu.Lock()
	defer m.mu.Unlock()
	g, stored := m.storedRefreshLocked(token)
	var copied OAuthGrant
	graceHit := false
	if g != nil {
		copied = *g
		if confidential && stored != nil && stored.Used && stored.ClientID == clientID && g.ExpiresAt > nowMs &&
			g.LastUsedAt > 0 && nowMs >= g.LastUsedAt && nowMs-g.LastUsedAt <= hubrules.ConfidentialRefreshGraceMs {
			if _, gen, secret, ok := parseRefreshToken(token); ok && gen == g.CurrentGen-1 && constantTimeEqual(sha256B64URL(secret), g.UsedSecretHash) {
				stored.Used = false
				graceHit = true
			}
		}
	}
	request := hubrules.RotationRequest{ClientID: clientID, NowMs: nowMs, Token: stored}
	if g != nil && !graceHit {
		window := m.loginFails[rotationBucket+g.GrantID]
		request.WindowCount, request.WindowEndMs = window.Count, window.ResetAt
	}
	decision := hubrules.CheckRotation(request)
	switch decision.Action {
	case "rotate":
		return copied, graceHit, nil, 0
	case "slow_down":
		return copied, false, hubrules.OAuthRefused("slow_down"), decision.RetryAfterSec
	case "revoke", "expire":
		m.revokeGrantLocked(g.GrantID)
		if err := m.saveLocked(); err != nil {
			m.logSaveFailed("rotation_revoke_grant", err)
		}
	}
	if decision.Action == "revoke" {
		return copied, false, hubrules.OAuthRefused("replay_detected"), 0
	}
	return copied, false, hubrules.OAuthRefused("invalid_grant"), 0
}

func parseRefreshToken(raw string) (grantID string, gen int, secret string, ok bool) {
	if !strings.HasPrefix(raw, "efr_") {
		return "", 0, "", false
	}
	parts := strings.Split(strings.TrimPrefix(raw, "efr_"), ".")
	if len(parts) != 3 || parts[0] == "" || parts[2] == "" {
		return "", 0, "", false
	}
	g, err := strconv.Atoi(parts[1])
	if err != nil || g < 1 {
		return "", 0, "", false
	}
	return parts[0], g, parts[2], true
}

func (m *Manager) revokeGrantLocked(grantID string) bool {
	g, exists := m.st.Grants[grantID]
	if !exists {
		return false
	}
	wasActive := !g.Revoked
	g.Revoked = true
	if g.RevokedAt == 0 {
		g.RevokedAt = m.cfg.Now().UnixMilli()
	}
	for h, at := range m.st.AccessTokens {
		if at.GrantID == grantID {
			delete(m.st.AccessTokens, h)
		}
	}
	return wasActive
}

// HandleRevoke implements POST /oauth/revoke (RFC 7009).
func (m *Manager) HandleRevoke(w http.ResponseWriter, r *http.Request) {
	isHTTPS := (r != nil && r.TLS != nil) || isHTTPSOrigin(m.originOf(r))
	_, finish := m.startOAuthSpan(r, "revoke")
	if r.Method != http.MethodPost {
		oauthRefuse(w, isHTTPS, finish, hubrules.OAuthRefused("method_not_allowed"))
		return
	}
	params, tooBig, err := readParams(w, r, 32768)
	if tooBig {
		oauthRefuse(w, isHTTPS, finish, hubrules.OAuthRefused("payload_too_large"))
		return
	}
	hasBasic := false
	if err == nil {
		if authValues := r.Header.Values("Authorization"); len(authValues) > 1 {
			err = fmt.Errorf("multiple Authorization headers are not allowed")
		} else if len(authValues) == 1 {
			hasBasic = hubrules.HasBasicAuthScheme(authValues[0])
			err = hubrules.ApplyBasicClientAuth(params, authValues[0])
		}
	}
	if err != nil {
		oauthRefuse(w, isHTTPS, finish, &hubrules.OAuthError{Status: http.StatusBadRequest, Outcome: "invalid_request", Code: "invalid_request", Description: err.Error()})
		return
	}
	clientID := strings.TrimSpace(params["client_id"])
	if clientID != "" {
		if _, _, clientErr := m.verifyConfidentialClient(clientID, params["client_secret"]); clientErr != nil {
			if hasBasic {
				w.Header().Set("WWW-Authenticate", `Basic realm="oauth"`)
			}
			oauthRefuse(w, isHTTPS, finish, clientErr)
			return
		}
	}
	if tok := strings.TrimSpace(params["token"]); tok != "" {
		m.mu.Lock()
		var targetGrantID, targetClientID string
		if strings.HasPrefix(tok, "efa_") {
			if at, ok := m.st.AccessTokens[sha256B64URL(tok)]; ok {
				targetGrantID, targetClientID = at.GrantID, at.ClientID
			}
		} else if g, stored := m.storedRefreshLocked(tok); stored != nil {
			targetGrantID, targetClientID = g.GrantID, g.ClientID
		}
		if targetGrantID != "" {
			if clientID == "" && targetClientID != "" {
				if ownerClient, ok := m.st.Clients[targetClientID]; ok && ownerClient.ClientSecretHash != "" {
					m.mu.Unlock()
					if hasBasic {
						w.Header().Set("WWW-Authenticate", `Basic realm="oauth"`)
					}
					oauthRefuse(w, isHTTPS, finish, hubrules.VerifyClientSecret(&hubrules.Client{
						ClientID:                ownerClient.ClientID,
						TokenEndpointAuthMethod: ownerClient.TokenEndpointAuthMethod,
						ClientSecretHash:        ownerClient.ClientSecretHash,
					}, targetClientID, ""))
					return
				}
			}
			if clientID == "" || targetClientID == "" || clientID == targetClientID {
				snap := m.snapshotAuthStateLocked()
				m.revokeGrantLocked(targetGrantID)
				if err := m.saveLocked(); err != nil {
					m.restoreAuthStateLocked(snap)
					m.logSaveFailed("oauth_revoke", err)
					m.mu.Unlock()
					finish(http.StatusInternalServerError, "state_persist_failed")
					writeJSONResp(w, isHTTPS, http.StatusInternalServerError, map[string]any{"ok": false, "error": "state_persist_failed"})
					return
				}
			}
		}
		m.mu.Unlock()
	}
	finish(http.StatusOK, "revoked")
	writeJSONResp(w, isHTTPS, http.StatusOK, map[string]bool{"ok": true})
}
