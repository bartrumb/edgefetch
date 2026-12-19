package hubauth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/bartrumb/edgefetch/v2/internal/hubpages"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
)

const (
	ghJWTIssuer   = "urn:edgefetch:hub"
	ghJWTAudience = "urn:edgefetch:admin"
	ghStateTTL    = 10 * time.Minute
)

// GitHubUser stores a multi-user GitHub identity and role in oauth_state.json.
type GitHubUser struct {
	UserID           string `json:"userId"`
	GitHubID         string `json:"githubId"`
	GitHubLogin      string `json:"githubLogin"`
	AvatarURL        string `json:"avatarUrl,omitempty"`
	Role             string `json:"role"` // "owner" or "member"
	SessionEpoch     int    `json:"sessionEpoch"`
	Disabled         bool   `json:"disabled,omitempty"`
	AdmittedVia      string `json:"admittedVia,omitempty"`
	AdmittedOrg      string `json:"admittedOrg,omitempty"`
	EncryptedGHToken string `json:"encryptedGhToken,omitempty"`
	OrgVerifiedAt    int64  `json:"orgVerifiedAt,omitempty"`
	CreatedAt        int64  `json:"createdAt"`
	LastLoginAt      int64  `json:"lastLoginAt"`
	PromotedBy       string `json:"promotedByOwnerId,omitempty"`
}

func (u GitHubUser) rules() hubrules.User {
	return hubrules.User{
		UserID: u.UserID, GitHubID: u.GitHubID, GitHubLogin: u.GitHubLogin, Role: u.Role, PromotedBy: u.PromotedBy,
		SessionEpoch: u.SessionEpoch, Disabled: u.Disabled, AdmittedVia: u.AdmittedVia, AdmittedOrg: u.AdmittedOrg,
		SealedToken: u.EncryptedGHToken, OrgVerifiedAt: u.OrgVerifiedAt,
	}
}

func (c Config) signInSettings() hubrules.Settings {
	return hubrules.Settings{
		SessionSecret: c.SessionSecret, CallerToken: c.CallerToken,
		GitHubClientID: c.GitHub.ClientID, GitHubClientSecret: c.GitHub.ClientSecret, GitHubAllowedUsers: c.GitHub.AllowedUsers,
		GitHubOwnerID: c.GitHub.OwnerID, GitHubOwnerLogin: c.GitHub.OwnerLogin, SignupMode: c.GitHub.SignupMode,
	}
}

func (m *Manager) isGitHubConfigured() bool {
	return m.cfg.signInSettings().GitHubConfigured()
}

func deriveGitHubTokenAESKey(secret string, salt []byte, userID string) ([]byte, error) {
	if len(strings.TrimSpace(secret)) < 16 {
		return nil, errors.New("session secret must be at least 16 characters")
	}
	return hkdf.Key(sha256.New, []byte(secret), salt, fmt.Sprintf("edgefetch-gh-org-token-v1:%d:%s", len(userID), userID), 32)
}

// SealGitHubToken encrypts a GitHub user token using HKDF-SHA256 + AES-256-GCM ("ght1.<salt>.<iv>.<ct>").
func SealGitHubToken(secret, userID, plainToken string) (string, error) {
	tok := strings.TrimSpace(plainToken)
	if tok == "" || strings.ContainsAny(tok, "\r\n\x00") {
		return "", errors.New("invalid GitHub token")
	}
	salt, iv := make([]byte, 16), make([]byte, 12)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	key, err := deriveGitHubTokenAESKey(secret, salt, userID)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	aad := fmt.Appendf(nil, "gh-org-token:%d:%s", len(userID), userID)
	ct := gcm.Seal(nil, iv, []byte(tok), aad)
	return fmt.Sprintf("ght1.%s.%s.%s",
		base64.RawURLEncoding.EncodeToString(salt),
		base64.RawURLEncoding.EncodeToString(iv),
		base64.RawURLEncoding.EncodeToString(ct),
	), nil
}

// OpenGitHubToken decrypts and authenticates a "ght1." AES-256-GCM GitHub token ciphertext.
func OpenGitHubToken(secret, userID, ciphertext string) (string, error) {
	parts := strings.Split(ciphertext, ".")
	if len(parts) != 4 || parts[0] != "ght1" {
		return "", errors.New("malformed ght1 envelope")
	}
	salt, e1 := base64.RawURLEncoding.DecodeString(parts[1])
	iv, e2 := base64.RawURLEncoding.DecodeString(parts[2])
	ct, e3 := base64.RawURLEncoding.DecodeString(parts[3])
	if e1 != nil || e2 != nil || e3 != nil || len(salt) != 16 || len(iv) != 12 || len(ct) < 17 {
		return "", errors.New("invalid ght1 envelope parameters")
	}
	key, err := deriveGitHubTokenAESKey(secret, salt, userID)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	plain, err := gcm.Open(nil, iv, ct, fmt.Appendf(nil, "gh-org-token:%d:%s", len(userID), userID))
	if err != nil || !utf8.Valid(plain) {
		return "", errors.New("ght1 decryption failed")
	}
	tok := strings.TrimSpace(string(plain))
	if tok == "" || strings.ContainsAny(tok, "\r\n\x00") {
		return "", errors.New("invalid decrypted token")
	}
	return tok, nil
}

func deriveSessionJWTKey(secret string) ([]byte, error) {
	return hkdf.Key(sha256.New, []byte(secret), []byte("edgefetch-v2.7-session-salt"), "edgefetch-admin-jwt-hs256-v1", 32)
}

type sessionJWTClaims struct {
	Sub    string `json:"sub"`
	Role   string `json:"role"`
	Auth   string `json:"auth"`
	Login  string `json:"login,omitempty"`
	Avatar string `json:"avatar,omitempty"`
	CSRF   string `json:"csrf"`
	JTI    string `json:"jti"`
	Epoch  int    `json:"ep"`
	Iss    string `json:"iss"`
	Aud    string `json:"aud"`
	Iat    int64  `json:"iat"`
	Exp    int64  `json:"exp"`
}

// MintGitHubSessionJWT mints an HS256 JWT derived via HKDF-SHA256 from secret.
func MintGitHubSessionJWT(secret string, u GitHubUser, now time.Time, ttl time.Duration) (token, jti, csrf string, err error) {
	key, err := deriveSessionJWTKey(secret)
	if err != nil {
		return "", "", "", err
	}
	jti, csrf = "jti_"+randomB64URL(18), randomHex(20)
	hdrB64 := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	claimsBytes, err := json.Marshal(sessionJWTClaims{
		Sub: u.UserID, Role: u.Role, Auth: "github", Login: u.GitHubLogin, Avatar: u.AvatarURL,
		CSRF: csrf, JTI: jti, Epoch: max(u.SessionEpoch, 1), Iss: ghJWTIssuer, Aud: ghJWTAudience,
		Iat: now.Unix(), Exp: now.Add(ttl).Unix(),
	})
	if err != nil {
		return "", "", "", err
	}
	signingInput := hdrB64 + "." + base64.RawURLEncoding.EncodeToString(claimsBytes)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(signingInput))
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), jti, csrf, nil
}

// VerifyGitHubSessionJWT verifies an HS256 session JWT against secret and now.
func VerifyGitHubSessionJWT(token, secret string, now time.Time) (sessionJWTClaims, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || secret == "" {
		return sessionJWTClaims{}, false
	}
	hdrRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	var hdr struct {
		Alg string `json:"alg"`
	}
	if err != nil || json.Unmarshal(hdrRaw, &hdr) != nil || hdr.Alg != "HS256" {
		return sessionJWTClaims{}, false
	}
	key, err := deriveSessionJWTKey(secret)
	if err != nil {
		return sessionJWTClaims{}, false
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(parts[0] + "." + parts[1]))
	if subtle.ConstantTimeCompare([]byte(parts[2]), []byte(base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))) != 1 {
		return sessionJWTClaims{}, false
	}
	payloadRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	var c sessionJWTClaims
	if err != nil || json.Unmarshal(payloadRaw, &c) != nil {
		return sessionJWTClaims{}, false
	}
	if c.Iss != ghJWTIssuer || c.Aud != ghJWTAudience || c.Sub == "" || c.JTI == "" || len(c.CSRF) < 16 || c.Exp <= now.Unix() {
		return sessionJWTClaims{}, false
	}
	if c.Role != "owner" && c.Role != "member" {
		return sessionJWTClaims{}, false
	}
	return c, true
}

type sealedGHState struct {
	State        string `json:"state"`
	Nonce        string `json:"nonce"`
	CodeVerifier string `json:"codeVerifier"`
	ReturnTo     string `json:"returnTo"`
	Exp          int64  `json:"exp"`
}

// HandleGitHubStart initiates GET /admin/auth/github PKCE + state redirect.
func (m *Manager) HandleGitHubStart(w http.ResponseWriter, r *http.Request, origin string) {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	isHTTPS := isHTTPSOrigin(origin)
	if !m.isGitHubConfigured() {
		writeJSONResp(w, isHTTPS, http.StatusServiceUnavailable, map[string]string{"error": "github_oauth_not_configured"})
		return
	}
	if m.cfg.signInSettings().OwnerIDMissing() {
		writeJSONResp(w, isHTTPS, http.StatusServiceUnavailable, map[string]string{"error": "owner_id_required", "message": hubrules.OwnerIDMessage})
		return
	}
	now := m.cfg.Now()
	verifier, state := randomB64URL(32), randomB64URL(24)
	rawState, _ := json.Marshal(sealedGHState{
		State: state, Nonce: randomB64URL(18), CodeVerifier: verifier,
		ReturnTo: hubrules.SafeReturnTo(r.URL.Query().Get("return_to")), Exp: now.Add(ghStateTTL).UnixMilli(),
	})
	payloadB64 := base64.RawURLEncoding.EncodeToString(rawState)
	cookieName := CookieGHStateDev
	if isHTTPS {
		cookieName = CookieGHStateSecure
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: payloadB64 + "." + hmacB64URL("gh-oauth-state:"+m.signingSecret, payloadB64),
		Path: "/", MaxAge: int(ghStateTTL.Seconds()), HttpOnly: true, Secure: isHTTPS, SameSite: http.SameSiteLaxMode,
	})
	ghScope := "read:user"
	if len(m.cfg.signInSettings().Allowlist().Orgs) > 0 {
		ghScope = "read:user read:org"
	}
	authEndpoint := strings.TrimSpace(m.cfg.GitHub.AuthorizeURL)
	if authEndpoint == "" {
		authEndpoint = "https://github.com/login/oauth/authorize"
	}
	u, _ := url.Parse(authEndpoint)
	q := u.Query()
	q.Set("client_id", strings.TrimSpace(m.cfg.GitHub.ClientID))
	q.Set("redirect_uri", origin+"/admin/auth/github/callback")
	q.Set("response_type", "code")
	q.Set("scope", ghScope)
	q.Set("state", state)
	q.Set("code_challenge", sha256B64URL(verifier))
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	ApplySecurityHeaders(w, isHTTPS)
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// failedSignIn is a refusal that counts towards the limit of failed attempts from one address.
func failedSignIn(status int, outcome, title, message string) *hubrules.SignInRefusal {
	return &hubrules.SignInRefusal{Status: status, Outcome: outcome, Title: title, Message: message}
}

// HandleGitHubCallback completes GET /admin/auth/github/callback.
func (m *Manager) HandleGitHubCallback(w http.ResponseWriter, r *http.Request, origin string) {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	isHTTPS := isHTTPSOrigin(origin)
	if !m.isGitHubConfigured() {
		writeJSONResp(w, isHTTPS, http.StatusServiceUnavailable, map[string]string{"error": "github_oauth_not_configured"})
		return
	}
	stateCookieName := CookieGHStateDev
	userCookie, adminCookie := CookieUserDev, CookieAdminDev
	if isHTTPS {
		stateCookieName, userCookie, adminCookie = CookieGHStateSecure, CookieUserSecure, CookieAdminSecure
	}
	now := m.cfg.Now()
	attempts := "gh_cb:" + ResolveClientIP(r, m.cfg.TrustProxy, m.cfg.TrustFly)
	refuse := func(refusal *hubrules.SignInRefusal) {
		http.SetCookie(w, &http.Cookie{Name: stateCookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: isHTTPS, SameSite: http.SameSiteLaxMode})
		writeHTML(w, isHTTPS, refusal.Status, hubpages.SignInError(hubpages.SignInErrorParams{ServiceName: m.cfg.ServiceName, Title: refusal.Title, Message: refusal.Message}))
	}
	if m.cfg.signInSettings().OwnerIDMissing() {
		refuse(failedSignIn(http.StatusServiceUnavailable, "owner_id_required", "Owner ID Configuration Required", hubrules.OwnerIDMessage+" (owner_id_required)."))
		return
	}
	if retry := m.attemptsLocked(attempts, now, hubrules.MaxFailedCallbacks); retry > 0 {
		w.Header().Set("Retry-After", fmt.Sprint(retry))
		refuse(failedSignIn(http.StatusTooManyRequests, "rate_limited", "Too Many Sign-In Attempts",
			"Too many failed GitHub callback attempts from this IP. Please wait a few minutes and try again."))
		return
	}
	st, refusal := m.checkGitHubState(r, hostCookie(r, CookieGHStateDev, isHTTPS), now)
	var accessToken string
	if refusal == nil {
		var err error
		accessToken, err = m.exchangeGitHubCode(r, strings.TrimSpace(r.URL.Query().Get("code")), st.CodeVerifier, origin+"/admin/auth/github/callback")
		if err != nil {
			refusal = failedSignIn(http.StatusUnauthorized, "token_exchange_failed", "GitHub Token Exchange Failed",
				"Could not exchange GitHub authorization code for an access token.")
		}
	}
	if refusal != nil {
		m.countAttempt(attempts, now, attemptWindow)
		refuse(refusal)
		return
	}
	user, refusal := m.signInWithGitHub(r.Context(), accessToken, now)
	if refusal != nil {
		refuse(refusal)
		return
	}
	m.clearFailedLogin(attempts)
	jwtTok, _, _, err := MintGitHubSessionJWT(m.signingSecret, user, now, adminSessionTTL)
	if err != nil {
		refuse(failedSignIn(http.StatusInternalServerError, "session_error", "Session Error", "Could not mint session token."))
		return
	}
	http.SetCookie(w, &http.Cookie{Name: stateCookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: isHTTPS, SameSite: http.SameSiteLaxMode})
	for _, name := range []string{userCookie, adminCookie} {
		http.SetCookie(w, &http.Cookie{
			Name: name, Value: jwtTok, Path: "/", MaxAge: int(adminSessionTTL.Seconds()),
			HttpOnly: true, Secure: isHTTPS, SameSite: http.SameSiteLaxMode,
		})
	}
	ApplySecurityHeaders(w, isHTTPS)
	http.Redirect(w, r, hubrules.SafeReturnTo(st.ReturnTo), http.StatusFound)
}

// checkGitHubState checks that this browser started the sign-in, not long ago, and that its state was not used before.
func (m *Manager) checkGitHubState(r *http.Request, cookie string, now time.Time) (sealedGHState, *hubrules.SignInRefusal) {
	var st sealedGHState
	if cookie == "" {
		return st, failedSignIn(http.StatusBadRequest, "missing_state_cookie", "Sign-In Session Expired",
			"Missing or expired OAuth state cookie. Please start sign-in again.")
	}
	payload, signature, _ := strings.Cut(cookie, ".")
	decoded, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || !constantTimeEqual(signature, hmacB64URL("gh-oauth-state:"+m.signingSecret, payload)) ||
		json.Unmarshal(decoded, &st) != nil || st.Exp <= now.UnixMilli() {
		return st, failedSignIn(http.StatusBadRequest, "invalid_state_cookie", "Invalid Sign-In State",
			"OAuth state verification failed or expired. Please try again.")
	}
	query := r.URL.Query()
	if !constantTimeEqual(query.Get("state"), st.State) || strings.TrimSpace(query.Get("code")) == "" {
		return st, failedSignIn(http.StatusBadRequest, "state_mismatch", "Invalid OAuth Callback",
			"State parameter mismatch or malformed callback parameters.")
	}
	used := "gh_state:" + sha256B64URL(st.State+":"+st.Nonce)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st.RevokedSessions[used] > now.UnixMilli() {
		return st, failedSignIn(http.StatusBadRequest, "replayed_state_cookie", "Sign-In State Already Used",
			"This OAuth sign-in state has already been consumed. Please start sign-in again.")
	}
	m.st.RevokedSessions[used] = now.Add(ghStateTTL + time.Minute).UnixMilli()
	return st, nil
}

func (m *Manager) storedUsers() []hubrules.User {
	m.mu.Lock()
	defer m.mu.Unlock()
	users := make([]hubrules.User, 0, len(m.st.Users))
	for _, u := range m.st.Users {
		users = append(users, u.rules())
	}
	return users
}

// signInWithGitHub decides whether the owner of the GitHub token may sign in, and stores the user.
func (m *Manager) signInWithGitHub(ctx context.Context, accessToken string, now time.Time) (GitHubUser, *hubrules.SignInRefusal) {
	settings := m.cfg.signInSettings()
	status, body := m.askGitHub(ctx, accessToken, "/user")
	profile, refusal := hubrules.ReadProfile(status, body)
	if refusal != nil {
		return GitHubUser{}, refusal
	}
	m.mu.Lock()
	_, existed := m.st.Users[profile.UserID]
	m.mu.Unlock()
	check := settings.CheckSignIn(profile, m.storedUsers(), false)
	m.demote(check.Demote)
	var org, sealed string
	if check.AskOrgs {
		status, body = m.askGitHub(ctx, accessToken, "/user/orgs?per_page=100")
		if org = settings.ReadOrgs(status, body, "").Org; org != "" {
			// The token is kept, sealed, to check the membership again later. Without it the organization cannot count.
			sealed, _ = SealGitHubToken(m.signingSecret, profile.UserID, accessToken)
		}
		if sealed != "" {
			check.AdmittedVia = "org"
		} else {
			org = ""
			check = settings.CheckSignIn(profile, m.storedUsers(), true)
		}
	}
	if check.Refusal != nil {
		return GitHubUser{}, check.Refusal
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	var latest *hubrules.User
	stored, exists := m.st.Users[profile.UserID]
	if exists {
		u := stored.rules()
		latest = &u
	}
	signedIn := settings.CompleteSignIn(profile, latest, existed)
	if signedIn.Refusal != nil {
		return GitHubUser{}, signedIn.Refusal
	}
	for _, id := range check.Evict {
		evicted := m.st.Users[id]
		m.st.Users[id] = GitHubUser{
			UserID: id, GitHubID: evicted.GitHubID, GitHubLogin: "__evicted_" + id, Role: "member", Disabled: true,
			SessionEpoch: evicted.SessionEpoch + 1, CreatedAt: evicted.CreatedAt, LastLoginAt: evicted.LastLoginAt,
		}
		for grantID, grant := range m.st.Grants {
			if grant.UserID == id {
				m.revokeGrantLocked(grantID)
			}
		}
	}
	user := GitHubUser{
		UserID: profile.UserID, GitHubID: profile.ID, GitHubLogin: profile.Login, AvatarURL: profile.AvatarURL,
		Role: signedIn.Role, PromotedBy: signedIn.PromotedBy, SessionEpoch: signedIn.Epoch,
		AdmittedVia: check.AdmittedVia, AdmittedOrg: org, EncryptedGHToken: sealed,
		CreatedAt: now.UnixMilli(), LastLoginAt: now.UnixMilli(),
	}
	if org != "" {
		user.OrgVerifiedAt = now.UnixMilli()
	}
	if exists {
		user.CreatedAt = stored.CreatedAt
	}
	m.st.Users[user.UserID] = user
	_ = m.saveLocked()
	return user, nil
}

// demote makes stored owners whom the settings do not allow any more members, and ends their sessions.
func (m *Manager) demote(userIDs []string) {
	if len(userIDs) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range userIDs {
		if u, ok := m.st.Users[id]; ok {
			u.Role, u.PromotedBy, u.SessionEpoch = "member", "", max(u.SessionEpoch, 1)+1
			m.st.Users[id] = u
		}
	}
	_ = m.saveLocked()
}

func (m *Manager) exchangeGitHubCode(r *http.Request, code, verifier, redirectURI string) (string, error) {
	tokenURL := strings.TrimSpace(m.cfg.GitHub.TokenURL)
	if tokenURL == "" {
		tokenURL = "https://github.com/login/oauth/access_token"
	}
	form := url.Values{
		"client_id": {strings.TrimSpace(m.cfg.GitHub.ClientID)}, "client_secret": {strings.TrimSpace(m.cfg.GitHub.ClientSecret)},
		"code": {code}, "redirect_uri": {redirectURI}, "code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 65536))
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err != nil || resp.StatusCode != http.StatusOK || json.Unmarshal(body, &out) != nil || strings.TrimSpace(out.AccessToken) == "" {
		return "", errors.New("token exchange failed")
	}
	return strings.TrimSpace(out.AccessToken), nil
}

// askGitHub returns the reply of the GitHub API, or status 0 if none came.
func (m *Manager) askGitHub(ctx context.Context, accessToken, path string) (status int, body string) {
	apiBase := strings.TrimRight(strings.TrimSpace(m.cfg.GitHub.APIBaseURL), "/")
	if apiBase == "" {
		apiBase = "https://api.github.com"
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+path, nil)
	if err != nil {
		return 0, ""
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return 0, ""
	}
	defer func() { _ = resp.Body.Close() }()
	// One byte more than the rules accept, so that they see when a reply is too long.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10+1))
	if err != nil {
		return 0, ""
	}
	return resp.StatusCode, string(raw)
}

// liveUser returns the stored GitHub user and whether the present settings still let them in, with the role those
// settings give. Every session, access token and refresh goes through it, so removing someone from
// GITHUB_ALLOWED_USERS, closing sign-up or changing GITHUB_OWNER_ID also ends access that was granted earlier. The
// status is "ok", "refused", or "unavailable" if GitHub could not be asked: that refuses the request, but takes nothing
// away. With always set, GitHub is asked about the organization even if it was asked just now. It must be called
// without m.mu held.
func (m *Manager) liveUser(userID string, sessionEpoch int, always bool) (GitHubUser, hubrules.UserCheck) {
	settings, now := m.cfg.signInSettings(), m.cfg.Now()
	m.mu.Lock()
	u, exists := m.st.Users[userID]
	m.mu.Unlock()
	var stored *hubrules.User
	if exists {
		rules := u.rules()
		stored = &rules
	}
	check := settings.CheckUser(stored, sessionEpoch, now.UnixMilli(), always)
	var answer hubrules.OrgAnswer
	asked := check.Status == "ask_github"
	if asked {
		answer = m.askOrgs(settings, u)
		check = check.WithOrgs(answer)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if check.EndAdmission {
		m.endAdmissionLocked(userID, u.SessionEpoch)
	}
	if check.Status != "ok" {
		return u, check
	}
	if asked {
		cur, ok := m.st.Users[userID]
		if !ok || cur.Disabled || cur.SessionEpoch != u.SessionEpoch || cur.Role != u.Role {
			return u, hubrules.UserCheck{Status: "refused", Reason: "user_state_changed"}
		}
		cur.AdmittedOrg, cur.OrgVerifiedAt = answer.Org, now.UnixMilli()
		m.st.Users[userID] = cur
		_ = m.saveLocked()
		u = cur
	}
	u.Role = check.Role
	return u, check
}

// askOrgs asks GitHub about the organizations of a user, with the token that was sealed at sign-in.
func (m *Manager) askOrgs(settings hubrules.Settings, u GitHubUser) hubrules.OrgAnswer {
	for _, secret := range settings.SealingSecrets(m.signingSecret) {
		if token, err := OpenGitHubToken(secret, u.UserID, u.EncryptedGHToken); err == nil && token != "" {
			status, body := m.askGitHub(context.Background(), token, "/user/orgs?per_page=100")
			return settings.ReadOrgs(status, body, u.AdmittedOrg)
		}
	}
	return hubrules.OrgAnswer{Status: "not_member", Reason: "unreadable_sealed_gh_token"}
}

// endAdmissionLocked ends the sessions of a user whose organization no longer lets them in. They can sign in again.
func (m *Manager) endAdmissionLocked(userID string, epoch int) {
	u, ok := m.st.Users[userID]
	if !ok || u.Disabled || u.SessionEpoch != epoch {
		return
	}
	u.SessionEpoch = max(u.SessionEpoch, 1) + 1
	u.AdmittedVia, u.AdmittedOrg, u.EncryptedGHToken, u.OrgVerifiedAt = "", "", "", 0
	m.st.Users[userID] = u
	_ = m.saveLocked()
}

// liveRole is liveUser for an OAuth token. "owner" (and the empty ID of old grants) is the operator's own token login,
// which has no GitHub account.
func (m *Manager) liveRole(userID, storedRole string, always bool) hubrules.UserCheck {
	if userID == "" || userID == hubrules.TokenOwner {
		return hubrules.UserCheck{Status: "ok", Role: storedRole}
	}
	_, check := m.liveUser(userID, 0, always)
	return check
}
