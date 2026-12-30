// Package hubauth handles caller authentication, OAuth 2.1 with PKCE (S256), GitHub sign-in,
// scoped named keys, admin sessions, CSRF checks, and login rate limits for the self-hosted Go
// hub.
//
// Named keys and refresh tokens are stored as hashes only. Out-of-scope keys get `403` and never
// fall back to owner access, and reusing an old refresh token revokes the grant. Even an
// unauthenticated loopback hub checks `Host`, `Origin`, and `Sec-Fetch-Site` so web pages cannot
// send requests to `localhost`, while per-address login tracking is capped at `maxAttemptBuckets`.
package hubauth

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/errorreport"
	"github.com/bartrumb/edgefetch/v2/internal/hubevent"
	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/release"
)

const (
	CookieOAuthCSRFDev    = "ef_oauth_csrf"
	CookieOAuthCSRFSecure = "__Host-ef_oauth_csrf"
	CookieAdminDev        = "ef_admin_session"
	CookieAdminSecure     = "__Host-ef_admin_session"
	CookieUserDev         = "ef_user_session"
	CookieUserSecure      = "__Host-ef_user_session"
	CookieGHStateDev      = "ef_gh_oauth"
	CookieGHStateSecure   = "__Host-ef_gh_oauth"

	adminSessionTTL = hubrules.SessionTTLMs * time.Millisecond
	attemptWindow   = hubrules.AttemptWindowMs * time.Millisecond
	// maxAttemptBuckets bounds the memory that many addresses can take.
	maxAttemptBuckets = 512
)

var (
	SupportedScopes = hubrules.SupportedScopes
	DefaultScopes   = hubrules.DefaultScopes
)

// Principal describes an authenticated caller or browser session.
type Principal struct {
	Authenticated bool     `json:"authenticated"`
	Kind          string   `json:"kind"` // "owner", "mcp_token", "oauth", "github", "admin_cookie", "loopback"
	UserID        string   `json:"userId,omitempty"`
	GitHubLogin   string   `json:"githubLogin,omitempty"`
	AvatarURL     string   `json:"avatarUrl,omitempty"`
	Role          string   `json:"role,omitempty"` // "owner", "member"
	Scopes        []string `json:"scopes,omitempty"`
	GrantID       string   `json:"grantId,omitempty"`
	ClientID      string   `json:"clientId,omitempty"`
	IsOwner       bool     `json:"isOwner"`
}

// HasScope reports whether Principal holds want (crawl:fetch implies crawl:read; owners hold all scopes).
func (p Principal) HasScope(want string) bool {
	if !p.Authenticated {
		return false
	}
	if p.IsOwner || p.Kind == "owner" || p.Kind == "loopback" {
		return true
	}
	want = strings.TrimSpace(want)
	if want == "" {
		return true
	}
	for _, s := range p.Scopes {
		if s == want || s == "*" || (want == "crawl:read" && s == "crawl:fetch") {
			return true
		}
	}
	return false
}

// EffectiveOwnerID returns the isolated tenant key ("owner" for single-tenant owner/loopback, else UserID).
func (p Principal) EffectiveOwnerID() string {
	if p.IsOwner || p.Role == "owner" || strings.TrimSpace(p.UserID) == "" {
		return "owner"
	}
	return p.UserID
}

// Decision is the result of AuthorizeCaller.
type Decision struct {
	Allowed         bool
	Status          int
	WWWAuthenticate string
	Principal       Principal
}

// GitHubConfig configures optional multi-user GitHub OAuth sign-in.
type GitHubConfig struct {
	ClientID, ClientSecret   string
	OwnerID, OwnerLogin      string
	SignupMode, AllowedUsers string // see hubrules.Settings.Mode
	AuthorizeURL, TokenURL   string
	APIBaseURL               string
}

// AdminHubState carries live fleet/affinity/event state into GET /admin/api/state.
type AdminHubState struct {
	Connected         int            `json:"connected"`
	DistinctPublicIPs int            `json:"distinctPublicIps"`
	Agents            []release.Node `json:"-"`
	AgentsRaw         any            `json:"agents"`
	Affinities        any            `json:"affinities"`
	TrackerList       any            `json:"trackerList,omitempty"`
	Events            any            `json:"events"`
}

// AdminFetchRequest represents an interactive fetch triggered from /admin.
type AdminFetchRequest = hubrules.TestFetch

// Callbacks connects /admin endpoints to live Hub operations.
type Callbacks struct {
	GetAdminState      func(ctx context.Context) (AdminHubState, error)
	ExecuteAdminFetch  func(ctx context.Context, req AdminFetchRequest) (status int, via string, body []byte, err error)
	ClearAffinities    func(ctx context.Context, siteID string) error
	ClearEvents        func(ctx context.Context) error
	RefreshTrackerList func(ctx context.Context) (updated bool, status any, err error)
	OnTelemetryToggle  func(enabled bool)
	// RecordEvent writes an entry to the activity log.
	RecordEvent     func(hubevent.Event)
	GetRobotsBypass func(ctx context.Context) (mcpfed.RobotsBypassView, error)
	// SearchMcpRegistry looks for servers in the public MCP directories.
	SearchMcpRegistry func(ctx context.Context, query string, remoteOnly bool, limit int) (out map[string]any, status int)
	// TestConnector lists the tools of the caller's connector with this ID, or those of unsaved when it is set.
	TestConnector   func(ctx context.Context, caller Principal, id string, unsaved *ConnectedMcpServer) (out map[string]any, status int)
	SetRobotsBypass func(ctx context.Context, hosts []string, actorUserID string) (mcpfed.RobotsBypassView, *mcpfed.RobotsBypassError, error)
}

// Config configures a hubauth Manager.
type Config struct {
	DataDir, ServiceName, McpSlug, HubVersion   string
	CallerToken, McpToken                       string
	SessionSecret, VaultMasterKey, PublicOrigin string
	AllowedLoopbackPort, ReleaseAPIURL          string
	TrustProxy, TrustFly, DisableUpdateCheck    bool
	RedirectAllowlist                           []string
	GitHub                                      GitHubConfig
	Getenv                                      func(string) string
	Logger                                      *slog.Logger
	HTTPClient                                  *http.Client
	CIMDHTTPClient                              *http.Client
	OtelExporter                                *otel.Exporter
	Now                                         func() time.Time
	Callbacks                                   Callbacks
}

type loginBucket struct {
	Count   int   `json:"count"`
	ResetAt int64 `json:"resetAt"`
}

// OAuthClient represents a dynamically registered RFC 7591 OAuth client.
type OAuthClient struct {
	ClientID                string   `json:"clientId"`
	ClientName              string   `json:"clientName"`
	RedirectURIs            []string `json:"redirectUris"`
	TokenEndpointAuthMethod string   `json:"tokenEndpointAuthMethod,omitempty"`
	ClientSecretHash        string   `json:"clientSecretHash,omitempty"`
	CreatedAt               int64    `json:"createdAt"`
}

type oauthCodeRecord struct {
	CodeHash      string   `json:"codeHash"`
	ClientID      string   `json:"clientId"`
	ClientName    string   `json:"clientName"`
	RedirectURI   string   `json:"redirectUri"`
	CodeChallenge string   `json:"codeChallenge"`
	Scopes        []string `json:"scopes"`
	Resource      string   `json:"resource"`
	UserID        string   `json:"userId"`
	Role          string   `json:"role"`
	Consumed      bool     `json:"consumed"`
	ExpiresAt     int64    `json:"expiresAt"`
}

// OAuthGrant represents a persistent OAuth 2.1 refresh lineage.
type OAuthGrant struct {
	GrantID           string   `json:"grantId"`
	ClientID          string   `json:"clientId"`
	ClientName        string   `json:"clientName"`
	UserID            string   `json:"userId"`
	Role              string   `json:"role"`
	Scopes            []string `json:"scopes"`
	Resource          string   `json:"resource"`
	CurrentGen        int      `json:"currentGen"`
	RefreshSecretHash string   `json:"refreshSecretHash"`
	UsedSecretHash    string   `json:"usedSecretHash,omitempty"`
	LastUsedAt        int64    `json:"lastUsedAt,omitempty"`
	Revoked           bool     `json:"revoked"`
	RevokedAt         int64    `json:"revokedAt,omitempty"`
	CreatedAt         int64    `json:"createdAt"`
	ExpiresAt         int64    `json:"expiresAt"`
}

type oauthAccessToken struct {
	TokenHash string   `json:"tokenHash"`
	GrantID   string   `json:"grantId"`
	ClientID  string   `json:"clientId"`
	UserID    string   `json:"userId"`
	Role      string   `json:"role"`
	Scopes    []string `json:"scopes"`
	Resource  string   `json:"resource"`
	CreatedAt int64    `json:"createdAt"`
	ExpiresAt int64    `json:"expiresAt"`
}

type persistedState struct {
	Clients         map[string]OAuthClient               `json:"clients"`
	Codes           map[string]oauthCodeRecord           `json:"codes"`
	Grants          map[string]*OAuthGrant               `json:"grants"`
	AccessTokens    map[string]oauthAccessToken          `json:"accessTokens"`
	Users           map[string]GitHubUser                `json:"users"`
	RevokedSessions map[string]int64                     `json:"revokedSessions"`
	McpServers      map[string]mcpfed.StoredMCPServerRow `json:"mcpServers"`
	TelemetryOptIn  *bool                                `json:"telemetryOptIn,omitempty"`
	RobotsBypass    *mcpfed.StoredRobotsBypassRecord     `json:"robotsBypass,omitempty"`
}

// Manager coordinates OAuth 2.1, GitHub OAuth, /admin sessions, and the MCP credential vault.
type Manager struct {
	cfg                                    Config
	stateFilePath, signingSecret, vaultKey string
	httpClient                             *http.Client
	cimdClient                             *http.Client

	mu            sync.Mutex
	st            persistedState
	loginFails    map[string]loginBucket
	latestRelease *release.Latest
}

func ensureStateMaps(st *persistedState) {
	if st.Clients == nil {
		st.Clients = make(map[string]OAuthClient)
	}
	if st.Codes == nil {
		st.Codes = make(map[string]oauthCodeRecord)
	}
	if st.Grants == nil {
		st.Grants = make(map[string]*OAuthGrant)
	}
	if st.AccessTokens == nil {
		st.AccessTokens = make(map[string]oauthAccessToken)
	}
	if st.Users == nil {
		st.Users = make(map[string]GitHubUser)
	}
	if st.RevokedSessions == nil {
		st.RevokedSessions = make(map[string]int64)
	}
	if st.McpServers == nil {
		st.McpServers = make(map[string]mcpfed.StoredMCPServerRow)
	}
}

// NewManager initializes a Manager and loads persisted state from DataDir/state/oauth_state.json when DataDir != "".
func NewManager(cfg Config) (*Manager, error) {
	if strings.TrimSpace(cfg.ServiceName) == "" {
		cfg.ServiceName = "EdgeFetch Hub"
	}
	if strings.TrimSpace(cfg.McpSlug) == "" {
		cfg.McpSlug = "edgefetch"
	}
	if strings.TrimSpace(cfg.HubVersion) == "" {
		cfg.HubVersion = agent.Version
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{
			Timeout:       10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	cimdClient := cfg.CIMDHTTPClient
	if cimdClient == nil {
		dialer := &net.Dialer{
			Timeout: 5 * time.Second,
			Control: politeness.RejectNonPublicPeer,
		}
		cimdClient = &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				Proxy:                 nil,
				DialContext:           dialer.DialContext,
				TLSHandshakeTimeout:   5 * time.Second,
				ResponseHeaderTimeout: 5 * time.Second,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	vaultKey, err := resolveVaultKey(cfg)
	if err != nil {
		return nil, err
	}
	signingSecret, err := resolveSigningSecret(cfg)
	if err != nil {
		return nil, err
	}
	m := &Manager{cfg: cfg, signingSecret: signingSecret, vaultKey: vaultKey, httpClient: hc, cimdClient: cimdClient, loginFails: make(map[string]loginBucket)}
	ensureStateMaps(&m.st)
	if d := strings.TrimSpace(cfg.DataDir); d != "" {
		m.stateFilePath = filepath.Join(d, "state", "oauth_state.json")
		if err := m.loadFromDisk(); err != nil {
			return nil, err
		}
	}
	if m.st.TelemetryOptIn != nil && !errorreport.DoNotTrack(m.getenv("DO_NOT_TRACK")) && cfg.Callbacks.OnTelemetryToggle != nil {
		cfg.Callbacks.OnTelemetryToggle(*m.st.TelemetryOptIn)
	}
	return m, nil
}

// resolveSigningSecret falls back to a secret that lasts until the next start if the operator configured none.
func resolveSigningSecret(cfg Config) (string, error) {
	secret, err := cfg.signInSettings().SigningSecret()
	if secret == "" && err == nil {
		secret = randomHex(32)
	}
	return secret, err
}

func resolveVaultKey(cfg Config) (string, error) {
	if raw := strings.TrimSpace(cfg.VaultMasterKey); raw != "" {
		clean, ok, msg := mcpfed.ValidateVaultMasterKey(raw)
		if !ok {
			return "", errors.New(msg)
		}
		return clean, nil
	}
	seed := strings.TrimSpace(cfg.SessionSecret)
	if seed == "" {
		seed = strings.TrimSpace(cfg.CallerToken)
	}
	if seed == "" {
		return "", nil
	}
	derived, err := hkdf.Key(sha256.New, []byte(seed), []byte("edgefetch-hubauth-vault-salt-v1"), "edgefetch-vault-master-key-v1", 32)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(derived), nil
}

func (m *Manager) loadFromDisk() error {
	raw, err := os.ReadFile(m.stateFilePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var loaded persistedState
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return fmt.Errorf("corrupt oauth_state.json: %w", err)
	}
	ensureStateMaps(&loaded)
	m.st = loaded
	return nil
}

func (m *Manager) logSaveFailed(op string, err error) {
	log := m.cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	log.Error("hubauth_save_failed", slog.String("op", op), slog.String("error", err.Error()))
}

type authStateSnapshot struct {
	users           map[string]GitHubUser
	grants          map[string]*OAuthGrant
	accessTokens    map[string]oauthAccessToken
	revokedSessions map[string]int64
}

func (m *Manager) snapshotAuthStateLocked() authStateSnapshot {
	grants := make(map[string]*OAuthGrant, len(m.st.Grants))
	for id, g := range m.st.Grants {
		if g != nil {
			cp := *g
			cp.Scopes = slices.Clone(g.Scopes)
			grants[id] = &cp
		}
	}
	return authStateSnapshot{
		users:           maps.Clone(m.st.Users),
		grants:          grants,
		accessTokens:    maps.Clone(m.st.AccessTokens),
		revokedSessions: maps.Clone(m.st.RevokedSessions),
	}
}

func (m *Manager) restoreAuthStateLocked(snap authStateSnapshot) {
	m.st.Users = snap.users
	m.st.Grants = snap.grants
	m.st.AccessTokens = snap.accessTokens
	m.st.RevokedSessions = snap.revokedSessions
}

func (m *Manager) pruneExpiredStateLocked(nowMs int64) {
	for k, exp := range m.st.RevokedSessions {
		if exp <= nowMs {
			delete(m.st.RevokedSessions, k)
		}
	}
	for hash, code := range m.st.Codes {
		if code.Consumed || code.ExpiresAt <= nowMs {
			delete(m.st.Codes, hash)
		}
	}
	for id, g := range m.st.Grants {
		if g == nil || g.ExpiresAt <= nowMs || (g.Revoked && (g.RevokedAt == 0 || nowMs-g.RevokedAt > hubrules.ConfidentialRefreshGraceMs)) {
			delete(m.st.Grants, id)
		}
	}
	for hash, at := range m.st.AccessTokens {
		if at.ExpiresAt <= nowMs || m.st.Grants[at.GrantID] == nil || m.st.Grants[at.GrantID].Revoked {
			delete(m.st.AccessTokens, hash)
		}
	}
}

func (m *Manager) saveLocked() error {
	m.pruneExpiredStateLocked(m.cfg.Now().UnixMilli())
	if m.stateFilePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(m.stateFilePath), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m.st, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.stateFilePath + ".tmp." + randomHex(6)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, wErr := f.Write(data); wErr != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return wErr
	}
	_ = f.Sync()
	if cErr := f.Close(); cErr != nil {
		_ = os.Remove(tmp)
		return cErr
	}
	if rErr := os.Rename(tmp, m.stateFilePath); rErr != nil {
		_ = os.Remove(tmp)
		return rErr
	}
	_ = os.Chmod(m.stateFilePath, 0o600)
	return nil
}

func (m *Manager) startSpan(r *http.Request, name string, attrs map[string]any) *otel.ActiveSpan {
	var ctx context.Context
	if r != nil {
		ctx = r.Context()
	}
	_, span, _ := otel.StartChildSpan(ctx, m.cfg.OtelExporter, name, 1, attrs)
	return span
}

func randomHex(byteLen int) string {
	buf := make([]byte, byteLen)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func randomB64URL(byteLen int) string {
	buf := make([]byte, byteLen)
	_, _ = rand.Read(buf)
	return base64.RawURLEncoding.EncodeToString(buf)
}

func sha256B64URL(s string) string {
	sum := sha256.Sum256([]byte(s))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func hmacB64URL(key, msg string) string {
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte(msg))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func constantTimeEqual(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

func isHTTPSOrigin(origin string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(origin)), "https://")
}

func writeJSONResp(w http.ResponseWriter, isHTTPS bool, status int, v any) {
	ApplySecurityHeaders(w, isHTTPS)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func readCappedBody(w http.ResponseWriter, r *http.Request, maxBytes int64) ([]byte, bool, error) {
	if r.ContentLength > maxBytes {
		return nil, true, nil
	}
	mr := http.MaxBytesReader(w, r.Body, maxBytes)
	defer func() { _ = mr.Close() }()
	buf, err := io.ReadAll(mr)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, true, nil
		}
		return nil, false, err
	}
	return buf, false, nil
}

func (m *Manager) recordEvent(event hubevent.Event) {
	if m.cfg.Callbacks.RecordEvent != nil {
		m.cfg.Callbacks.RecordEvent(event)
	}
}

// audit notes a change in the activity log. Do not call it with the lock held.
func (m *Manager) audit(name string, facts map[string]any) {
	if event, known := hubevent.Audit(name, facts); known {
		m.recordEvent(event)
	}
}

// readJSONFields reads a JSON object from an admin request. A code that is not empty is the error to answer with.
func readJSONFields(w http.ResponseWriter, r *http.Request, maxBytes int64, emptyOK bool) (fields map[string]json.RawMessage, status int, code string) {
	buf, tooBig, err := readCappedBody(w, r, maxBytes)
	if tooBig {
		return nil, http.StatusRequestEntityTooLarge, "payload_too_large"
	}
	if err == nil {
		fields, err = hubrules.ReadJSONObject(string(buf), emptyOK)
	}
	if err != nil {
		return nil, http.StatusBadRequest, hubrules.JSONProblem(err)
	}
	return fields, http.StatusOK, ""
}

// hostCookie reads a cookie that the hub set. Over HTTPS only the one with the __Host- prefix counts.
func hostCookie(r *http.Request, name string, isHTTPS bool) string {
	if r == nil {
		return ""
	}
	return hubrules.HostCookie(strings.Join(r.Header.Values("Cookie"), "; "), name, isHTTPS)
}

// readParams reads a form or JSON body.
func readParams(w http.ResponseWriter, r *http.Request, maxBytes int64) (params map[string]string, tooBig bool, err error) {
	body, tooBig, err := readCappedBody(w, r, maxBytes)
	if tooBig || err != nil {
		return nil, tooBig, err
	}
	params, err = hubrules.ReadForm(r.Header.Get("Content-Type"), string(body))
	return params, false, err
}

func presentedToken(r *http.Request) string {
	if r == nil {
		return ""
	}
	return hubrules.PresentedToken(r.Header.Get("Authorization"), r.Header.Get("X-Api-Key"))
}

type originKey struct{}

// WithOrigin notes the address under which the request reached the hub. OAuth access tokens work only there.
func WithOrigin(ctx context.Context, origin string) context.Context {
	return context.WithValue(ctx, originKey{}, origin)
}

// OriginFromContext returns the validated public origin attached via WithOrigin, or "".
func OriginFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	origin, _ := ctx.Value(originKey{}).(string)
	return strings.TrimRight(strings.TrimSpace(origin), "/")
}

func (m *Manager) originOf(r *http.Request) string {
	if r != nil {
		if origin, ok := r.Context().Value(originKey{}).(string); ok {
			return origin
		}
	}
	return m.cfg.PublicOrigin
}

// IsTokenless reports whether the hub has no caller token, MCP token, or GitHub sign-in configured.
func (m *Manager) IsTokenless() bool {
	if m == nil {
		return true
	}
	return strings.TrimSpace(m.cfg.CallerToken) == "" && strings.TrimSpace(m.cfg.McpToken) == "" && !m.isGitHubConfigured()
}

// AuthorizeCaller evaluates Bearer, X-Api-Key, OAuth efa_*, GitHub session cookies, and tokenless loopback mode.
func (m *Manager) AuthorizeCaller(r *http.Request, requiredScope string, allowMcpToken bool, ownerOnly bool) Decision {
	unauthorized := Decision{Allowed: false, Status: http.StatusUnauthorized, WWWAuthenticate: "Bearer"}
	allow := func(p Principal) Decision {
		if ownerOnly && !p.IsOwner {
			return Decision{Allowed: false, Status: http.StatusForbidden, Principal: p}
		}
		if requiredScope != "" && !p.HasScope(requiredScope) {
			return Decision{Allowed: false, Status: http.StatusForbidden, WWWAuthenticate: fmt.Sprintf("Bearer error=\"insufficient_scope\", scope=%q", requiredScope), Principal: p}
		}
		return Decision{Allowed: true, Status: http.StatusOK, Principal: p}
	}
	owner := func(kind string, isOwner bool) Principal {
		return Principal{Authenticated: true, Kind: kind, UserID: "owner", Role: "owner", Scopes: append([]string(nil), SupportedScopes...), IsOwner: isOwner}
	}
	if tok := presentedToken(r); tok != "" {
		switch {
		case hubrules.MatchesSecret(tok, m.cfg.CallerToken):
			return Decision{Allowed: true, Status: http.StatusOK, Principal: owner("owner", true)}
		case hubrules.MatchesSecret(tok, m.cfg.McpToken):
			if ownerOnly || !allowMcpToken {
				return Decision{Allowed: false, Status: http.StatusForbidden}
			}
			return Decision{Allowed: true, Status: http.StatusOK, Principal: owner("mcp_token", false)}
		}
		if p, ok := m.oauthPrincipal(tok, m.originOf(r)); ok {
			return allow(p)
		}
		return unauthorized
	}
	if r != nil && strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		return unauthorized
	}
	reqOrigin := m.originOf(r)
	isHTTPS := (r != nil && r.TLS != nil) || isHTTPSOrigin(reqOrigin)
	if sess, ok := m.verifySessionFromRequest(r, isHTTPS, m.cfg.Now()); ok && sess.Kind == "github" {
		if r != nil && isMutatingMethod(r.Method) && !m.isSameOriginRequest(r, reqOrigin) {
			return Decision{Allowed: false, Status: http.StatusForbidden}
		}
		return allow(sess.Principal)
	}
	if m.IsTokenless() {
		return Decision{Allowed: true, Status: http.StatusOK, Principal: owner("loopback", true)}
	}
	return unauthorized
}

// oauthPrincipal returns who an OAuth access token belongs to, if it works here and the user may still use the hub.
func (m *Manager) oauthPrincipal(tok, origin string) (Principal, bool) {
	nowMs := m.cfg.Now().UnixMilli()
	m.mu.Lock()
	at, ok := m.st.AccessTokens[sha256B64URL(tok)]
	grant := m.st.Grants[at.GrantID]
	ok = ok && at.ExpiresAt > nowMs && grant != nil && !grant.Revoked && grant.ExpiresAt > nowMs && hubrules.TokenIsFor(at.Resource, origin)
	m.mu.Unlock()
	if !ok {
		return Principal{}, false
	}
	check := m.liveRole(at.UserID, at.Role, false)
	return Principal{
		Authenticated: true, Kind: "oauth", UserID: at.UserID, Role: check.Role,
		Scopes: append([]string(nil), at.Scopes...), GrantID: at.GrantID, ClientID: at.ClientID,
	}, check.Status == "ok"
}
