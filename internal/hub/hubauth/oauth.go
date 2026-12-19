package hubauth

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

func (m *Manager) startOAuthSpan(r *http.Request, op string) (*otel.ActiveSpan, func(int, string)) {
	span := m.startSpan(r, "edgefetch.oauth."+op, map[string]any{"oauth.op": op})
	return span, func(status int, outcome string) {
		span.SetAttribute("http.response.status_code", status)
		span.SetAttribute("oauth.outcome", outcome)
		span.End(status >= 200 && status < 400, "")
	}
}

func oauthJSONErr(w http.ResponseWriter, isHTTPS bool, finish func(int, string), status int, outcome, errCode string) {
	finish(status, outcome)
	writeJSONResp(w, isHTTPS, status, map[string]string{"error": errCode})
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
	if strings.HasPrefix(r.URL.Path, "/.well-known/") || strings.HasPrefix(r.URL.Path, "/oauth/") {
		if from := strings.TrimSpace(r.Header.Get("Origin")); from != "" && hubrules.TrustedBrowserOrigin(from, origin, m.cfg.RedirectAllowlist) {
			w.Header().Set("Access-Control-Allow-Origin", from)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "authorization, x-api-key, content-type, accept, mcp-protocol-version")
			w.Header().Set("Vary", "Origin")
		}
		if r.Method == http.MethodOptions && strings.HasPrefix(r.URL.Path, "/oauth/") {
			ApplySecurityHeaders(w, isHTTPSOrigin(origin))
			w.WriteHeader(http.StatusNoContent)
			return true
		}
	}
	switch r.URL.Path {
	case "/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp":
		m.HandleProtectedResourceMetadata(w, r, origin)
		return true
	case "/.well-known/oauth-authorization-server", "/.well-known/openid-configuration":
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
	serveDiscoveryJSON(w, r, origin, func(orig string) map[string]any {
		return map[string]any{
			"resource":                 orig + "/mcp",
			"authorization_servers":    []string{orig},
			"bearer_methods_supported": []string{"header"},
			"scopes_supported":         SupportedScopes,
			"resource_name":            m.cfg.ServiceName,
		}
	})
}

// HandleAuthServerMetadata serves RFC 8414 Authorization Server Metadata.
func (m *Manager) HandleAuthServerMetadata(w http.ResponseWriter, r *http.Request, origin string) {
	serveDiscoveryJSON(w, r, origin, func(orig string) map[string]any {
		return map[string]any{
			"issuer":                                         orig,
			"authorization_endpoint":                         orig + "/oauth/authorize",
			"token_endpoint":                                 orig + "/oauth/token",
			"registration_endpoint":                          orig + "/oauth/register",
			"revocation_endpoint":                            orig + "/oauth/revoke",
			"response_types_supported":                       []string{"code"},
			"response_modes_supported":                       []string{"query"},
			"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
			"token_endpoint_auth_methods_supported":          []string{"none"},
			"code_challenge_methods_supported":               []string{"S256"},
			"authorization_response_iss_parameter_supported": true,
			"client_id_metadata_document_supported":          true,
			"scopes_supported":                               SupportedScopes,
		}
	})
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

// HandleRegister implements POST /oauth/register (RFC 7591 Dynamic Client Registration).
func (m *Manager) HandleRegister(w http.ResponseWriter, r *http.Request, origin string) {
	isHTTPS := r.TLS != nil || isHTTPSOrigin(m.cfg.PublicOrigin)
	span, finish := m.startOAuthSpan(r, "register")
	if r.Method != http.MethodPost {
		oauthJSONErr(w, isHTTPS, finish, http.StatusMethodNotAllowed, "method_not_allowed", "method_not_allowed")
		return
	}
	now := m.cfg.Now()
	if retry := m.takeAttempt("reg:"+ResolveClientIP(r, m.cfg.TrustProxy, m.cfg.TrustFly), now, attemptWindow, hubrules.MaxRegistrations); retry > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(retry, 10))
		oauthRefuse(w, isHTTPS, finish, &hubrules.OAuthError{Status: http.StatusTooManyRequests, Outcome: "rate_limited", Code: "too_many_requests", Description: "Too many client registrations from this IP"})
		return
	}
	buf, tooBig, err := readCappedBody(w, r, 16384)
	if tooBig || err != nil {
		oauthJSONErr(w, isHTTPS, finish, http.StatusRequestEntityTooLarge, "payload_too_large", "invalid_client_metadata")
		return
	}
	client, refused := hubrules.ReadRegistration(string(buf), origin, m.cfg.RedirectAllowlist)
	if refused != nil {
		oauthRefuse(w, isHTTPS, finish, refused)
		return
	}
	client.ClientID = "mcp_" + randomHex(12)
	m.storeClient(client, now)

	span.SetAttribute("oauth.client_id", client.ClientID)
	finish(http.StatusCreated, "registered")
	reply := map[string]any{
		"client_id":                  client.ClientID,
		"client_id_issued_at":        now.Unix(),
		"client_name":                client.ClientName,
		"redirect_uris":              client.RedirectURIs,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	}
	if client.ApplicationType != "" {
		reply["application_type"] = client.ApplicationType
	}
	writeJSONResp(w, isHTTPS, http.StatusCreated, reply)
}

// storeClient saves a client. If there are too many, the oldest one without a grant goes.
func (m *Manager) storeClient(c hubrules.Client, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, known := m.st.Clients[c.ClientID]; !known && len(m.st.Clients) >= 512 {
		active := map[string]bool{}
		for _, g := range m.st.Grants {
			if !g.Revoked {
				active[g.ClientID] = true
			}
		}
		oldest := ""
		for id, client := range m.st.Clients {
			if !active[id] && (oldest == "" || client.CreatedAt < m.st.Clients[oldest].CreatedAt) {
				oldest = id
			}
		}
		delete(m.st.Clients, oldest)
	}
	m.st.Clients[c.ClientID] = OAuthClient{ClientID: c.ClientID, ClientName: c.ClientName, RedirectURIs: c.RedirectURIs, CreatedAt: now.UnixMilli()}
	_ = m.saveLocked()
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
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, clientID, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "EdgeFetch-OAuth-CIMD")
	client := *m.httpClient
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
		oauthJSONErr(w, isHTTPS, finish, http.StatusMethodNotAllowed, "method_not_allowed", "method_not_allowed")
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
	client := m.findClient(r.Context(), strings.TrimSpace(r.URL.Query().Get("client_id")), origin)
	consent, refused := hubrules.CheckAuthorize(r.URL.RawQuery, client, origin, m.cfg.RedirectAllowlist)
	if refused != nil {
		refuse(refused)
		return
	}
	consent.CSRF, consent.Exp = randomB64URL(24), now.UnixMilli()+hubrules.ConsentTTLMs
	raw, _ := json.Marshal(consent)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	sess, signedIn := m.verifySessionFromRequest(r, isHTTPS, now)
	v := oauthConsentView{
		ServiceName: m.cfg.ServiceName, ClientName: consent.ClientName, RedirectURI: consent.RedirectURI, Scopes: consent.Scopes,
		Sealed: payload + "." + hmacB64URL("oauth-consent:"+m.signingSecret, payload), CSRF: consent.CSRF,
		SignedInUser: sess.GitHubLogin, HasSession: hubrules.SessionMayConsent(signedIn, sess.Kind == "github", consent.RedirectURI),
	}
	if v.SignedInUser == "" {
		v.SignedInUser = sess.UserID
	}
	if m.isGitHubConfigured() {
		v.GitHubURL = "/admin/auth/github?return_to=" + url.QueryEscape(r.URL.RequestURI())
	}
	http.SetCookie(w, consentCookie(consent.CSRF, hubrules.ConsentTTLMs/1000, isHTTPS))
	span.SetAttribute("oauth.client_id", consent.ClientID)
	finish(http.StatusOK, "consent_rendered")
	writeHTML(w, isHTTPS, http.StatusOK, renderOAuthConsentHTML(v))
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
	case m.isOwnerToken(supplied):
		m.clearFailedLogin(bucket)
	default:
		if retry := m.takeAttempt(bucket, now, attemptWindow, hubrules.MaxFailedLogins); retry > 0 {
			w.Header().Set("Retry-After", strconv.FormatInt(retry, 10))
			refuse(&hubrules.Refusal{Status: http.StatusTooManyRequests, Outcome: "rate_limited", Message: "Too many failed authorization attempts. Please wait 5 minutes."})
			return
		}
		refuse(&hubrules.Refusal{Status: http.StatusUnauthorized, Outcome: "unauthorized", Message: "Invalid token. Paste your MCP_TOKEN or CALLER_TOKEN."})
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
		oauthRefuse(w, isHTTPS, finish, quotaError("Global OAuth authorization code capacity reached; retry shortly"))
		return
	}
	http.SetCookie(w, consentCookie("", -1, isHTTPS))
	span.SetAttribute("oauth.client_id", consent.ClientID)
	refuse(&hubrules.Refusal{Status: http.StatusFound, Outcome: "approved", Location: hubrules.CodeLocation(*consent, rawCode, origin)})
}

func quotaError(description string) *hubrules.OAuthError {
	return &hubrules.OAuthError{Status: http.StatusTooManyRequests, Outcome: "quota_exceeded", Code: "user_quota_exceeded", Description: description}
}

func (m *Manager) quotaLocked(userID string) hubrules.Quota {
	var user *hubrules.User
	if u, ok := m.st.Users[userID]; ok && !u.Disabled {
		rules := u.rules()
		user = &rules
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
	_ = m.saveLocked()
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

func (m *Manager) issueAccessTokenLocked(g *OAuthGrant, nowMs int64) string {
	for hash, at := range m.st.AccessTokens {
		if at.GrantID == g.GrantID || at.ExpiresAt <= nowMs {
			delete(m.st.AccessTokens, hash)
		}
	}
	tok := "efa_" + randomB64URL(32)
	at := oauthAccessToken{TokenHash: sha256B64URL(tok), GrantID: g.GrantID, ClientID: g.ClientID, UserID: g.UserID, Role: g.Role}
	at.Scopes, at.Resource, at.CreatedAt, at.ExpiresAt = slices.Clone(g.Scopes), g.Resource, nowMs, nowMs+hubrules.AccessTokenTTLMs
	m.st.AccessTokens[at.TokenHash] = at
	return tok
}

// issueRefreshTokenLocked moves the grant to its next generation. The secret ends in a signature over the grant and the
// generation, so that an old token is recognised later without a list of all old tokens.
func (m *Manager) issueRefreshTokenLocked(g *OAuthGrant, nowMs int64) string {
	g.CurrentGen++
	secret := randomB64URL(24)
	secret += m.signRefreshSecret(g, g.CurrentGen, secret)
	g.UsedSecretHash, g.RefreshSecretHash = g.RefreshSecretHash, sha256B64URL(secret)
	g.ExpiresAt = nowMs + hubrules.RefreshTokenTTLMs
	return fmt.Sprintf("efr_%s.%d.%s", g.GrantID, g.CurrentGen, secret)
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

func (m *Manager) writeTokens(w http.ResponseWriter, isHTTPS bool, accessTok, refreshTok string, g OAuthGrant) {
	writeJSONResp(w, isHTTPS, http.StatusOK, map[string]any{
		"access_token":  accessTok,
		"token_type":    "Bearer",
		"expires_in":    hubrules.AccessTokenTTLMs / 1000,
		"refresh_token": refreshTok,
		"scope":         strings.Join(g.Scopes, " "),
		"resource":      g.Resource,
	})
}

// HandleToken implements POST /oauth/token (authorization_code + rotating refresh_token).
func (m *Manager) HandleToken(w http.ResponseWriter, r *http.Request, origin string) {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	isHTTPS := isHTTPSOrigin(origin)
	span, finish := m.startOAuthSpan(r, "token")
	if r.Method != http.MethodPost {
		oauthJSONErr(w, isHTTPS, finish, http.StatusMethodNotAllowed, "method_not_allowed", "method_not_allowed")
		return
	}
	params, tooBig, err := readParams(w, r, 32768)
	if tooBig {
		oauthRefuse(w, isHTTPS, finish, &hubrules.OAuthError{Status: http.StatusRequestEntityTooLarge, Outcome: "payload_too_large", Code: "invalid_request", Description: "Request payload too large"})
		return
	}
	if err != nil {
		oauthRefuse(w, isHTTPS, finish, &hubrules.OAuthError{Status: http.StatusBadRequest, Outcome: "invalid_request", Code: "invalid_request", Description: err.Error()})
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
		refused = &hubrules.OAuthError{Status: http.StatusBadRequest, Outcome: "unsupported_grant_type", Code: "unsupported_grant_type"}
	}
	if tokens.grant.GrantID != "" {
		span.SetAttribute("oauth.client_id", tokens.grant.ClientID)
		span.SetAttribute("oauth.grant_id", tokens.grant.GrantID)
	}
	if refused != nil {
		if refused.Outcome == "replay_detected" {
			span.SetAttribute("oauth.replay_detected", true)
		}
		if refused.Status == http.StatusTooManyRequests || refused.Status == http.StatusServiceUnavailable {
			w.Header().Set("Retry-After", strconv.FormatInt(max(2, tokens.retryAfterSec), 10))
		}
		oauthRefuse(w, isHTTPS, finish, refused)
		return
	}
	finish(http.StatusOK, tokens.outcome)
	m.writeTokens(w, isHTTPS, tokens.access, tokens.refresh, tokens.grant)
}

type issuedTokens struct {
	outcome, access, refresh string
	grant                    OAuthGrant
	retryAfterSec            int64
}

// exchangeCode uses up an authorization code. Even a wrong request does: whoever sent it has the code, so it leaked.
func (m *Manager) exchangeCode(params map[string]string, origin string) (issuedTokens, *hubrules.OAuthError) {
	request, refused := hubrules.ReadCodeRequest(params)
	if refused != nil {
		return issuedTokens{}, refused
	}
	nowMs, hash := m.cfg.Now().UnixMilli(), sha256B64URL(request.Code)
	m.mu.Lock()
	rec, exists := m.st.Codes[hash]
	if exists {
		delete(m.st.Codes, hash)
		_ = m.saveLocked()
	}
	m.mu.Unlock()
	var issued *hubrules.Consent
	if exists && !rec.Consumed && rec.ExpiresAt > nowMs {
		issued = &hubrules.Consent{ClientID: rec.ClientID, RedirectURI: rec.RedirectURI, CodeChallenge: rec.CodeChallenge, Resource: rec.Resource}
	}
	if refused = hubrules.CheckCode(params, issued, sha256B64URL(request.Verifier), origin); refused != nil {
		return issuedTokens{}, refused
	}
	check := m.liveRole(rec.UserID, rec.Role, false)
	if check.Status != "ok" {
		return issuedTokens{}, hubrules.UserRefused(check)
	}
	g := &OAuthGrant{
		GrantID: "efg_" + randomHex(12), ClientID: rec.ClientID, ClientName: rec.ClientName, UserID: rec.UserID, Role: check.Role,
		Scopes: slices.Clone(rec.Scopes), Resource: rec.Resource, CreatedAt: nowMs,
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.grantRoomLocked(rec.UserID, nowMs) {
		return issuedTokens{}, quotaError("Per-user OAuth grant quota exceeded; revoke unused grants in /admin")
	}
	tokens := issuedTokens{outcome: "issued", refresh: m.issueRefreshTokenLocked(g, nowMs), access: m.issueAccessTokenLocked(g, nowMs)}
	m.st.Grants[g.GrantID] = g
	_ = m.saveLocked()
	tokens.grant = *g
	return tokens, nil
}

// rotateTokens swaps a refresh token for a new pair. The user is checked before anything changes, so that an outage of
// GitHub costs nobody their token.
func (m *Manager) rotateTokens(params map[string]string) (issuedTokens, *hubrules.OAuthError) {
	token, clientID := strings.TrimSpace(params["refresh_token"]), strings.TrimSpace(params["client_id"])
	if token == "" || clientID == "" {
		return issuedTokens{}, &hubrules.OAuthError{Status: http.StatusBadRequest, Outcome: "invalid_request", Code: "invalid_request", Description: "refresh_token and client_id are required"}
	}
	g, refused, retry := m.checkRotation(token, clientID)
	if refused != nil {
		return issuedTokens{grant: g, retryAfterSec: retry}, refused
	}
	// GitHub may be asked here, so the lock is not held. The token is checked again after it.
	check := m.liveRole(g.UserID, g.Role, true)
	if check.Status != "ok" {
		if check.Status == "refused" {
			m.mu.Lock()
			m.revokeGrantLocked(g.GrantID)
			_ = m.saveLocked()
			m.mu.Unlock()
		}
		return issuedTokens{grant: g}, hubrules.UserRefused(check)
	}
	if g, refused, retry = m.checkRotation(token, clientID); refused != nil {
		return issuedTokens{grant: g, retryAfterSec: retry}, refused
	}
	now := m.cfg.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	live, stored := m.storedRefreshLocked(token)
	if stored == nil || stored.Used {
		return issuedTokens{grant: g}, errBadRefreshToken("invalid_grant")
	}
	m.countAttemptLocked(rotationBucket+live.GrantID, now, hubrules.RotationWindowMs*time.Millisecond)
	live.Role = check.Role
	tokens := issuedTokens{outcome: "rotated", refresh: m.issueRefreshTokenLocked(live, now.UnixMilli()), access: m.issueAccessTokenLocked(live, now.UnixMilli())}
	_ = m.saveLocked()
	tokens.grant = *live
	return tokens, nil
}

func errBadRefreshToken(outcome string) *hubrules.OAuthError {
	return &hubrules.OAuthError{Status: http.StatusBadRequest, Outcome: outcome, Code: "invalid_grant", Description: "Refresh token is invalid, expired, or revoked"}
}

// checkRotation applies the rules for refresh tokens, and ends the grant if a used token came back.
func (m *Manager) checkRotation(token, clientID string) (OAuthGrant, *hubrules.OAuthError, int64) {
	nowMs := m.cfg.Now().UnixMilli()
	m.mu.Lock()
	defer m.mu.Unlock()
	g, stored := m.storedRefreshLocked(token)
	request := hubrules.RotationRequest{ClientID: clientID, NowMs: nowMs, Token: stored}
	var copied OAuthGrant
	if g != nil {
		copied = *g
		window := m.loginFails[rotationBucket+g.GrantID]
		request.WindowCount, request.WindowEndMs = window.Count, window.ResetAt
	}
	decision := hubrules.CheckRotation(request)
	switch decision.Action {
	case "rotate":
		return copied, nil, 0
	case "slow_down":
		return copied, &hubrules.OAuthError{Status: http.StatusTooManyRequests, Outcome: "rate_limited", Code: "slow_down", Description: "Refresh rate limit exceeded for grant"}, decision.RetryAfterSec
	case "revoke", "expire":
		m.revokeGrantLocked(g.GrantID)
		_ = m.saveLocked()
	}
	if decision.Action == "revoke" {
		return copied, errBadRefreshToken("replay_detected"), 0
	}
	return copied, errBadRefreshToken("invalid_grant"), 0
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
	for h, at := range m.st.AccessTokens {
		if at.GrantID == grantID {
			delete(m.st.AccessTokens, h)
		}
	}
	return wasActive
}

// HandleRevoke implements POST /oauth/revoke (RFC 7009).
func (m *Manager) HandleRevoke(w http.ResponseWriter, r *http.Request) {
	isHTTPS := r.TLS != nil || isHTTPSOrigin(m.cfg.PublicOrigin)
	_, finish := m.startOAuthSpan(r, "revoke")
	if r.Method != http.MethodPost {
		oauthJSONErr(w, isHTTPS, finish, http.StatusMethodNotAllowed, "method_not_allowed", "method_not_allowed")
		return
	}
	params, tooBig, err := readParams(w, r, 32768)
	if tooBig {
		oauthJSONErr(w, isHTTPS, finish, http.StatusRequestEntityTooLarge, "payload_too_large", "invalid_request")
		return
	}
	if err != nil {
		oauthRefuse(w, isHTTPS, finish, &hubrules.OAuthError{Status: http.StatusBadRequest, Outcome: "invalid_request", Code: "invalid_request", Description: err.Error()})
		return
	}
	if tok := strings.TrimSpace(params["token"]); tok != "" {
		m.mu.Lock()
		if strings.HasPrefix(tok, "efa_") {
			if at, ok := m.st.AccessTokens[sha256B64URL(tok)]; ok {
				m.revokeGrantLocked(at.GrantID)
				_ = m.saveLocked()
			}
		} else if g, stored := m.storedRefreshLocked(tok); stored != nil {
			m.revokeGrantLocked(g.GrantID)
			_ = m.saveLocked()
		}
		m.mu.Unlock()
	}
	finish(http.StatusOK, "revoked")
	writeJSONResp(w, isHTTPS, http.StatusOK, map[string]bool{"ok": true})
}
