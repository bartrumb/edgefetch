package hubrules

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// ParseRedirectAllowlist splits a comma/whitespace OAUTH_REDIRECT_ALLOWLIST env value without
// applying robots_bypass_hosts PSL/shared-hosting restrictions (so hosts like *.pages.dev and *.workers.dev stay allowed).
func ParseRedirectAllowlist(raw string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	}) {
		if s := strings.TrimSpace(f); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Scopes that an OAuth client can ask for. DefaultScopes are what it gets without asking.
var (
	SupportedScopes = []string{"crawl:read", "crawl:fetch", "mcp:call"}
	DefaultScopes   = []string{"crawl:read", "crawl:fetch"}
)

// Lifetimes in milliseconds, and how often something may be tried.
const (
	SessionTTLMs               = 8 * 60 * 60_000 // a browser signed in to /admin
	ConsentTTLMs               = 10 * 60_000
	CodeTTLMs                  = 90_000
	AccessTokenTTLMs           = 60 * 60_000
	AccessOverlapGraceMs       = 60_000
	ConfidentialRefreshGraceMs = 30_000
	RefreshTokenTTLMs          = 90 * 24 * 60 * 60_000

	AttemptWindowMs                 = 10 * 60_000
	MaxFailedLogins                 = 5
	MaxFailedCallbacks              = 10
	MaxRegistrations                = 5
	PendingClientProtectMs          = 15 * 60_000
	ProtectedRecentOAuthClients     = 500
	MaxStoredOAuthClients           = 4096
	GlobalRegistrationWindowMs      = 60_000
	MaxGlobalRegistrationsPerMinute = 1000
	MaxRegistrationBodyBytes        = 16_384
	RotationWindowMs                = 60_000
	MaxRotations                    = 6
	defaultClientName               = "MCP Client"
	maxClientNameLength             = 80
	maxClientRedirects              = 10
	maxClientIDURLLength            = 512
	maxClientDocBytes               = 32 << 10
)

var (
	codeChallenge = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9_-]{43,128}$`) })
	codeVerifier  = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`) })
)

// OAuthError is an error reply of an OAuth endpoint. Outcome is the label in the trace.
type OAuthError struct {
	Status      int    `json:"status"`
	Outcome     string `json:"outcome"`
	Code        string `json:"code"`
	Description string `json:"description,omitempty"`
}

// ParseScopes reads the scope parameter. offline_access and standard OIDC discovery scopes (openid, profile, email)
// are accepted and ignored so OIDC-aware MCP clients that read /.well-known/openid-configuration do not fail with invalid_scope.
func ParseScopes(raw string) (scopes []string, ok bool) {
	for _, scope := range strings.Fields(raw) {
		switch {
		case scope == "offline_access" || scope == "openid" || scope == "profile" || scope == "email" || slices.Contains(scopes, scope):
		case !slices.Contains(SupportedScopes, scope):
			return nil, false
		default:
			scopes = append(scopes, scope)
		}
	}
	if len(scopes) == 0 {
		return slices.Clone(DefaultScopes), true
	}
	return scopes, true
}

// Resource is what access tokens of the hub at this origin are for.
func Resource(origin string) string { return strings.TrimRight(origin, "/") + "/mcp" }

// ParseResource reads the resource parameter (RFC 8707). Only this hub can be asked for.
func ParseResource(raw, origin string) (resource string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Resource(origin), true
	}
	u, ok := webURL(raw)
	trimmedPath := ""
	if u != nil {
		trimmedPath = strings.TrimRight(u.Path, "/")
	}
	if !ok || originOf(u) != originOfAddress(origin) || rootPath(u) != "/" && trimmedPath != "/mcp" {
		return "", false
	}
	return Resource(origin), true
}

// TokenIsFor reports whether an access token was issued for the hub at this origin, and not for another one that shares
// its storage or secret.
func TokenIsFor(resource, origin string) bool { return strings.EqualFold(resource, Resource(origin)) }

// Client is a registered OAuth client.
type Client struct {
	ClientID                string   `json:"clientId"`
	ClientName              string   `json:"clientName"`
	RedirectURIs            []string `json:"redirectUris"`
	ApplicationType         string   `json:"applicationType,omitempty"`
	TokenEndpointAuthMethod string   `json:"tokenEndpointAuthMethod,omitempty"`
	ClientSecret            string   `json:"clientSecret,omitempty"`     // plaintext ONLY in registration reply, never persisted
	ClientSecretHash        string   `json:"clientSecretHash,omitempty"` // SHA-256 base64url hash persisted in store
}

// EffectiveAuthMethod returns the normalized token endpoint auth method for this client.
func (c Client) EffectiveAuthMethod() string {
	switch c.TokenEndpointAuthMethod {
	case "client_secret_post", "client_secret_basic":
		return c.TokenEndpointAuthMethod
	}
	return "none"
}

// NeedsSecret reports whether this client authenticates with a client_secret.
func (c Client) NeedsSecret() bool {
	return c.EffectiveAuthMethod() != "none"
}

// VerifyClientSecret verifies that a confidential client presented its registered secret hash.
// Public clients (nil or empty ClientSecretHash) always pass.
func VerifyClientSecret(client *Client, clientID, presentedSecretHash string) *OAuthError {
	if client == nil || client.ClientSecretHash == "" {
		return nil
	}
	id := strings.TrimSpace(clientID)
	if id == "" || client.ClientID != id || presentedSecretHash == "" || !SameText(presentedSecretHash, client.ClientSecretHash) {
		return &OAuthError{Status: 401, Outcome: "invalid_client", Code: "invalid_client", Description: "Client authentication failed"}
	}
	return nil
}

// ReadRegistration checks the body of a client registration (RFC 7591). The caller adds the client ID.
func ReadRegistration(body, origin string, allowed []string) (Client, *OAuthError) {
	fields, err := ReadJSONObject(body, false)
	if err != nil {
		return Client{}, &OAuthError{400, "invalid_client_metadata", "invalid_client_metadata", err.Error()}
	}
	redirects, problem := clientRedirects(fields["redirect_uris"], origin, allowed)
	if problem != "" {
		return Client{}, &OAuthError{400, "invalid_redirect_uri", "invalid_redirect_uri", problem}
	}
	c := Client{ClientName: clientName(fields["client_name"], defaultClientName), RedirectURIs: redirects}
	if kind, _ := jsonText(fields["application_type"]); kind == "native" || kind == "web" {
		c.ApplicationType = kind
	}
	if method, _ := jsonText(fields["token_endpoint_auth_method"]); method == "client_secret_post" || method == "client_secret_basic" {
		c.TokenEndpointAuthMethod = method
	}
	return c, nil
}

func clientRedirects(raw json.RawMessage, origin string, allowed []string) (uris []string, problem string) {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil || len(items) == 0 || len(items) > maxClientRedirects {
		return nil, "redirect_uris must be a 1-10 item array"
	}
	for _, item := range items {
		uri, ok := jsonText(item)
		if !ok || !ValidRedirectURI(uri, origin, allowed) {
			return nil, "Only loopback http:// or owner-allowlisted external https:// redirect URIs are allowed"
		}
		uris = append(uris, uri)
	}
	return uris, ""
}

func clientName(raw json.RawMessage, fallback string) string {
	name, _ := jsonText(raw)
	if name = strings.TrimSpace(name); name == "" {
		return fallback
	}
	if runes := []rune(name); len(runes) > maxClientNameLength {
		name = string(runes[:maxClientNameLength])
	}
	return name
}

// IsClientDocument reports whether a client ID is the address of a Client ID Metadata Document that the hub may fetch.
func IsClientDocument(clientID, origin string, allowed []string) bool {
	u, ok := webURL(clientID)
	return ok && u.Scheme == "https" && len(clientID) <= maxClientIDURLLength && rootPath(u) != "/" &&
		!strings.Contains(clientID, "#") && !hasDotSegment(u.Path) &&
		originOf(u) != originOfAddress(origin) && redirectEntryAllowed(u, allowed)
}

func hasDotSegment(path string) bool {
	return slices.ContainsFunc(strings.Split(path, "/"), func(s string) bool { return s == "." || s == ".." })
}

// IsTruthySwitch reports whether an off-by-default environment toggle is enabled (`1`, `true`, `yes`, or `on`).
func IsTruthySwitch(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// RegistrationRejectionDiag holds secret-free diagnostic fields logged for a refused /oauth/register request when
// EDGEFETCH_OAUTH_REGISTER_LOG is enabled.
type RegistrationRejectionDiag struct {
	Reason                  string   `json:"reason"`
	Problem                 string   `json:"problem,omitempty"`
	RedirectURIs            []string `json:"redirectUris"`
	GrantTypes              []string `json:"grantTypes"`
	ResponseTypes           []string `json:"responseTypes"`
	TokenEndpointAuthMethod string   `json:"tokenEndpointAuthMethod,omitempty"`
	UserAgent               string   `json:"userAgent,omitempty"`
}

func cleanDiagString(raw string, maxRunes int) string {
	var b strings.Builder
	count := 0
	for _, r := range strings.TrimSpace(raw) {
		if r < 0x20 || r == 0x7F {
			continue
		}
		if count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}

func sanitizeDiagRedirectURI(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "(invalid)"
	}
	if i := strings.IndexAny(trimmed, "?#"); i >= 0 {
		trimmed = trimmed[:i]
	}
	u, err := url.Parse(trimmed)
	if err != nil || u == nil || u.Scheme == "" || u.Host == "" {
		return "(invalid)"
	}
	path := u.EscapedPath()
	return cleanDiagString(strings.ToLower(u.Scheme)+"://"+strings.ToLower(u.Host)+path, 256)
}

func readDiagStringList(raw json.RawMessage, maxItems, maxRunes int) []string {
	out := []string{}
	if len(raw) == 0 {
		return out
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return out
	}
	for _, item := range items {
		if len(out) >= maxItems {
			break
		}
		if s, ok := jsonText(item); ok {
			if cleaned := cleanDiagString(s, maxRunes); cleaned != "" {
				out = append(out, cleaned)
			}
		}
	}
	return out
}

// SummarizeRejectedRegistration extracts safe, secret-free diagnostic fields from a rejected RFC 7591 registration
// request: reason, each redirect URI's scheme/host/path (query, fragment, and userinfo removed), grant_types,
// response_types, token_endpoint_auth_method, and User-Agent. Never includes secrets or the raw body.
func SummarizeRejectedRegistration(body, userAgent string, refused *OAuthError) RegistrationRejectionDiag {
	diag := RegistrationRejectionDiag{
		RedirectURIs:  []string{},
		GrantTypes:    []string{},
		ResponseTypes: []string{},
		UserAgent:     cleanDiagString(userAgent, 256),
	}
	if refused != nil {
		diag.Reason = cleanDiagString(refused.Outcome, 64)
		if diag.Reason == "" {
			diag.Reason = cleanDiagString(refused.Code, 64)
		}
		diag.Problem = cleanDiagString(refused.Description, 256)
	}
	if strings.TrimSpace(body) == "" {
		return diag
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(body), &fields) != nil || len(fields) == 0 {
		return diag
	}
	if rawRedirects := fields["redirect_uris"]; len(rawRedirects) > 0 {
		var items []json.RawMessage
		if json.Unmarshal(rawRedirects, &items) == nil {
			for _, item := range items {
				if len(diag.RedirectURIs) >= 16 {
					break
				}
				if s, ok := jsonText(item); ok {
					diag.RedirectURIs = append(diag.RedirectURIs, sanitizeDiagRedirectURI(s))
				} else {
					diag.RedirectURIs = append(diag.RedirectURIs, "(invalid)")
				}
			}
		}
	}
	diag.GrantTypes = readDiagStringList(fields["grant_types"], 10, 64)
	diag.ResponseTypes = readDiagStringList(fields["response_types"], 10, 64)
	if authMethod, ok := jsonText(fields["token_endpoint_auth_method"]); ok {
		diag.TokenEndpointAuthMethod = cleanDiagString(authMethod, 64)
	}
	return diag
}

// ReadClientDocument reads a Client ID Metadata Document, or returns nil if it is not one for this client ID.
func ReadClientDocument(clientID string, httpStatus int, body, origin string, allowed []string) *Client {
	if httpStatus != 200 || len(body) > maxClientDocBytes || !IsClientDocument(clientID, origin, allowed) {
		return nil
	}
	fields, err := ReadJSONObject(body, false)
	if err != nil {
		return nil
	}
	id, _ := jsonText(fields["client_id"])
	redirects, problem := clientRedirects(fields["redirect_uris"], origin, allowed)
	if id != clientID || problem != "" {
		return nil
	}
	u, _ := url.Parse(clientID)
	return &Client{ClientID: clientID, ClientName: clientName(fields["client_name"], u.Hostname()), RedirectURIs: redirects}
}

// Refusal ends a request in the browser: with a page that shows Message, or by sending the browser to Location.
type Refusal struct {
	Status   int    `json:"status"`
	Outcome  string `json:"outcome"`
	Message  string `json:"message,omitempty"`
	Location string `json:"location,omitempty"`
}

// Consent is what a person is asked to allow. It travels through the browser, signed.
type Consent struct {
	ClientID      string   `json:"clientId"`
	ClientName    string   `json:"clientName"`
	RedirectURI   string   `json:"redirectUri"`
	State         string   `json:"state"`
	CodeChallenge string   `json:"codeChallenge"`
	Scopes        []string `json:"scopes"`
	Resource      string   `json:"resource"`
	CSRF          string   `json:"csrf"`
	Exp           int64    `json:"exp"`
}

// CheckAuthorize checks a request for the consent page. client is nil if the client ID is unknown. Errors go back to the
// client only once its address is known to be its own.
func CheckAuthorize(query string, client *Client, origin string, allowed []string) (Consent, *Refusal) {
	page := func(outcome, message string) (Consent, *Refusal) {
		return Consent{}, &Refusal{Status: 400, Outcome: outcome, Message: message}
	}
	params, err := ReadForm("", query)
	if err != nil {
		return page("invalid_request", "Invalid authorization request: "+err.Error()+".")
	}
	if client == nil || client.ClientID != strings.TrimSpace(params["client_id"]) {
		return page("unknown_client", "Unknown client_id. Register via POST /oauth/register or use an allowlisted Client ID Metadata Document URL.")
	}
	redirectURI := strings.TrimSpace(params["redirect_uri"])
	if !ValidRedirectURI(redirectURI, origin, allowed) || !MatchesRedirect(redirectURI, client.RedirectURIs) {
		return page("invalid_redirect_uri", "Unregistered or disallowed redirect_uri for this client_id.")
	}
	back := func(code, description string) (Consent, *Refusal) {
		return Consent{}, &Refusal{Status: 302, Outcome: code, Location: RedirectWith(redirectURI, Param{"error", code},
			Param{"error_description", description}, Param{"state", params["state"]}, Param{"iss", origin})}
	}
	if strings.TrimSpace(params["response_type"]) != "code" {
		return back("unsupported_response_type", "")
	}
	scopes, ok := ParseScopes(params["scope"])
	if !ok {
		return back("invalid_scope", "")
	}
	challenge := strings.TrimSpace(params["code_challenge"])
	if strings.TrimSpace(params["code_challenge_method"]) != "S256" || !codeChallenge().MatchString(challenge) {
		return back("invalid_request", "PKCE code_challenge with S256 is required")
	}
	resource, ok := ParseResource(params["resource"], origin)
	if !ok {
		return back("invalid_target", "")
	}
	return Consent{
		ClientID: client.ClientID, ClientName: client.ClientName, RedirectURI: redirectURI, State: params["state"],
		CodeChallenge: challenge, Scopes: scopes, Resource: resource,
	}, nil
}

// CheckConsent checks the answer to the consent page. consent is nil if its signature is wrong. Anything but a clear yes
// is a no.
func CheckConsent(form map[string]string, consent *Consent, cookieCSRF, origin string, allowed []string, nowMs int64) *Refusal {
	if consent == nil || consent.CSRF == "" || consent.Exp <= nowMs || !SameText(cookieCSRF, consent.CSRF) || !SameText(form["csrf"], consent.CSRF) {
		return &Refusal{Status: 400, Outcome: "invalid_csrf",
			Message: "Authorization session expired or invalid CSRF token. Please retry from your MCP client."}
	}
	if !ValidRedirectURI(consent.RedirectURI, origin, allowed) {
		return &Refusal{Status: 400, Outcome: "invalid_redirect_uri", Message: "Disallowed redirect_uri."}
	}
	if form["decision"] != "approve" {
		return &Refusal{Status: 302, Outcome: "access_denied", Location: RedirectWith(consent.RedirectURI,
			Param{"error", "access_denied"}, Param{"state", consent.State}, Param{"iss", origin})}
	}
	return nil
}

// SessionMayConsent reports whether a signed-in browser can approve without the owner token. The owner's token session
// may do so only for programs on the same computer, because it does not say which person is there.
func SessionMayConsent(signedIn, withGitHub bool, redirectURI string) bool {
	return signedIn && (withGitHub || IsLoopbackRedirect(redirectURI))
}

// SummarizeRejectedTokenRequest extracts strictly secret-free diagnostic fields for a refused /oauth/token request.
// Never includes authorization codes, refresh tokens, client secrets, or PKCE verifiers.
func SummarizeRejectedTokenRequest(grantType, clientID, authMethod, userAgent string, refused *OAuthError) map[string]string {
	out := map[string]string{
		"msg":        "edgefetch.oauth_token_rejected",
		"grantType":  cleanDiagString(grantType, 64),
		"clientId":   cleanDiagString(clientID, 128),
		"authMethod": cleanDiagString(authMethod, 64),
		"userAgent":  cleanDiagString(userAgent, 256),
	}
	if refused != nil {
		reason := cleanDiagString(refused.Outcome, 64)
		if reason == "" {
			reason = cleanDiagString(refused.Code, 64)
		}
		out["reason"] = reason
		out["code"] = cleanDiagString(refused.Code, 64)
		out["problem"] = cleanDiagString(refused.Description, 256)
	}
	return out
}

// BearerChallenge formats the RFC 9728 WWW-Authenticate discovery header for origin.
func BearerChallenge(origin string) string {
	return fmt.Sprintf("Bearer resource_metadata=%q, scope=%q", strings.TrimRight(origin, "/")+"/.well-known/oauth-protected-resource", strings.Join(DefaultScopes, " "))
}

// InvalidTokenChallenge formats the RFC 6750 §3.1 + RFC 9728 challenge when a presented Bearer token is expired, revoked, or invalid.
func InvalidTokenChallenge(origin string) string {
	return fmt.Sprintf("Bearer error=\"invalid_token\", error_description=\"The access token is expired, revoked, or invalid\", resource_metadata=%q, scope=%q",
		strings.TrimRight(origin, "/")+"/.well-known/oauth-protected-resource", strings.Join(DefaultScopes, " "))
}

// encodeURIComponent matches JavaScript encodeURIComponent byte-for-byte.
func encodeURIComponent(s string) string {
	escaped := url.QueryEscape(s)
	replacer := strings.NewReplacer(
		"+", "%20",
		"%21", "!",
		"%27", "'",
		"%28", "(",
		"%29", ")",
		"%2A", "*",
	)
	return replacer.Replace(escaped)
}

// AuthorizeViewInput holds request and session view attributes for rendering the OAuth consent page.
type AuthorizeViewInput struct {
	SignedIn          bool   `json:"signedIn"`
	WithGitHub        bool   `json:"withGitHub"`
	GitHubLogin       string `json:"githubLogin"`
	Role              string `json:"role"`
	Path              string `json:"path"`
	GitHubAuthEnabled bool   `json:"githubAuthEnabled"`
	CSRF              string `json:"csrf"`
	NowMs             *int64 `json:"now,omitempty"`
}

// AuthorizeViewResult combines CheckAuthorize with consent cookie expiry, label, and GitHub login return URL.
type AuthorizeViewResult struct {
	Consent           Consent  `json:"consent"`
	Refusal           *Refusal `json:"refusal,omitempty"`
	TTLMs             int64    `json:"ttlMs"`
	MaxAgeSec         int      `json:"maxAgeSec"`
	External          bool     `json:"external"`
	SessionMayConsent bool     `json:"sessionMayConsent"`
	SignedInLabel     string   `json:"signedInLabel,omitempty"`
	GitHubLoginURL    string   `json:"githubLoginUrl,omitempty"`
}

// AuthorizeView checks an authorization request and prepares all consent-page fields in Go.
func AuthorizeView(query string, client *Client, origin string, allowed []string, in AuthorizeViewInput) AuthorizeViewResult {
	consent, refusal := CheckAuthorize(query, client, origin, allowed)
	if refusal == nil {
		if in.CSRF != "" {
			consent.CSRF = in.CSRF
		}
		if in.NowMs != nil {
			consent.Exp = *in.NowMs + ConsentTTLMs
		}
	}
	res := AuthorizeViewResult{
		Consent:           consent,
		Refusal:           refusal,
		TTLMs:             ConsentTTLMs,
		MaxAgeSec:         ConsentTTLMs / 1000,
		External:          !IsLoopbackRedirect(consent.RedirectURI),
		SessionMayConsent: SessionMayConsent(in.SignedIn, in.WithGitHub, consent.RedirectURI),
	}
	if in.SignedIn {
		if in.GitHubLogin != "" {
			res.SignedInLabel = fmt.Sprintf("GitHub @%s (%s)", in.GitHubLogin, in.Role)
		} else {
			res.SignedInLabel = "active Admin Portal session"
		}
	}
	if in.GitHubAuthEnabled {
		if in.Path != "" {
			res.GitHubLoginURL = "/admin/auth/github?return_to=" + encodeURIComponent(in.Path)
		} else {
			res.GitHubLoginURL = "/admin/auth/github"
		}
	}
	return res
}

// ConsentDecisionInput holds the form, sealed consent, session, and owner-secret candidates for POST /oauth/authorize.
type ConsentDecisionInput struct {
	Form              map[string]string `json:"form"`
	Consent           *Consent          `json:"consent"`
	CookieCSRF        string            `json:"cookieCsrf"`
	NowMs             int64             `json:"now"`
	Code              string            `json:"code"`
	SignedIn          bool              `json:"signedIn"`
	WithGitHub        bool              `json:"withGitHub"`
	SessionUserID     string            `json:"sessionUserId"`
	SessionRole       string            `json:"sessionRole"`
	OwnerSecrets      []string          `json:"ownerSecrets"`
	HasOwnerTokenAuth bool              `json:"hasOwnerTokenAuth"`
	GitHubAuthEnabled bool              `json:"githubAuthEnabled"`
}

// ConsentDecision is the complete authorization outcome for POST /oauth/authorize.
type ConsentDecision struct {
	Refusal             *Refusal `json:"refusal,omitempty"`
	Authorized          bool     `json:"authorized,omitempty"`
	BySession           bool     `json:"bySession,omitempty"`
	ClearFailures       bool     `json:"clearFailures,omitempty"`
	RecordFailure       bool     `json:"recordFailure,omitempty"`
	UnauthorizedRefusal *Refusal `json:"unauthorizedRefusal,omitempty"`
	UserID              string   `json:"userId,omitempty"`
	UserRole            string   `json:"userRole,omitempty"`
	Location            string   `json:"location,omitempty"`
	ExpiresAt           int64    `json:"expiresAt,omitempty"`
	External            bool     `json:"external,omitempty"`
	SessionMayConsent   bool     `json:"sessionMayConsent,omitempty"`
	GitHubLoginURL      string   `json:"githubLoginUrl,omitempty"`
}

// DecideConsent validates CSRF/consent and evaluates whether the caller approves via admin session or owner token.
func DecideConsent(origin string, allowed []string, in ConsentDecisionInput) ConsentDecision {
	if refusal := CheckConsent(in.Form, in.Consent, in.CookieCSRF, origin, allowed, in.NowMs); refusal != nil {
		return ConsentDecision{Refusal: refusal}
	}
	external := !IsLoopbackRedirect(in.Consent.RedirectURI)
	sessionMay := SessionMayConsent(in.SignedIn, in.WithGitHub, in.Consent.RedirectURI)
	location := CodeLocation(*in.Consent, in.Code, origin)
	expiresAt := in.NowMs + CodeTTLMs
	ghURL := ""
	if in.GitHubAuthEnabled {
		ghURL = "/admin/auth/github"
	}
	if in.SignedIn && sessionMay {
		uid := cmp.Or(in.SessionUserID, TokenOwner)
		return ConsentDecision{
			Authorized:        true,
			BySession:         true,
			UserID:            uid,
			UserRole:          NormalizeUserRole(uid, in.SessionRole),
			Location:          location,
			ExpiresAt:         expiresAt,
			External:          external,
			SessionMayConsent: true,
			GitHubLoginURL:    ghURL,
		}
	}
	presented := strings.TrimSpace(in.Form["owner_token"])
	if presented != "" && slices.ContainsFunc(in.OwnerSecrets, func(secret string) bool { return MatchesSecret(presented, secret) }) {
		return ConsentDecision{
			Authorized:        true,
			ClearFailures:     true,
			UserID:            TokenOwner,
			UserRole:          "owner",
			Location:          location,
			ExpiresAt:         expiresAt,
			External:          external,
			SessionMayConsent: sessionMay,
			GitHubLoginURL:    ghURL,
		}
	}
	outcome := "github_only"
	if in.HasOwnerTokenAuth {
		outcome = "unauthorized"
	}
	return ConsentDecision{
		Authorized:          false,
		RecordFailure:       true,
		UnauthorizedRefusal: ConsentRefused(outcome, 0),
		Location:            location,
		ExpiresAt:           expiresAt,
		External:            external,
		SessionMayConsent:   sessionMay,
		GitHubLoginURL:      ghURL,
	}
}

// CodeLocation is where the browser takes the authorization code.
func CodeLocation(c Consent, code, origin string) string {
	return RedirectWith(c.RedirectURI, Param{"code", code}, Param{"state", c.State}, Param{"iss", origin})
}

// CodeRequest is the request that turns an authorization code into tokens.
type CodeRequest struct {
	Code        string `json:"code"`
	Verifier    string `json:"verifier"`
	ClientID    string `json:"clientId"`
	RedirectURI string `json:"redirectUri"`
}

// ReadCodeRequest reads an authorization_code request. An error here does not use up the code.
func ReadCodeRequest(params map[string]string) (CodeRequest, *OAuthError) {
	r := CodeRequest{params["code"], params["code_verifier"], strings.TrimSpace(params["client_id"]), strings.TrimSpace(params["redirect_uri"])}
	if r.Code == "" || r.ClientID == "" || r.RedirectURI == "" || !codeVerifier().MatchString(r.Verifier) {
		return r, &OAuthError{400, "invalid_request", "invalid_request", "code, client_id, redirect_uri, and PKCE code_verifier are required"}
	}
	return r, nil
}

// CheckCode checks the request against the code, which is used up by now. issued is nil if there is no such code;
// challenge is the hash of the verifier.
func CheckCode(params map[string]string, issued *Consent, challenge, origin string) *OAuthError {
	refuse := func(outcome, code, description string) *OAuthError {
		return &OAuthError{400, outcome, code, description}
	}
	r, missing := ReadCodeRequest(params)
	switch {
	case missing != nil:
		return missing
	case issued == nil:
		return refuse("invalid_grant", "invalid_grant", "Authorization code is invalid, expired, or already used")
	case r.ClientID != issued.ClientID || r.RedirectURI != issued.RedirectURI:
		return refuse("client_mismatch", "invalid_grant", "client_id or redirect_uri mismatch")
	case !SameText(challenge, issued.CodeChallenge):
		return refuse("pkce_failed", "invalid_grant", "PKCE S256 verification failed")
	}
	if params["resource"] != "" {
		if resource, ok := ParseResource(params["resource"], origin); !ok || resource != issued.Resource {
			return refuse("invalid_target", "invalid_target", "Resource mismatch")
		}
	}
	return nil
}

// UserRefused is the reply of the token endpoint if the user may not use the hub now.
func UserRefused(check UserCheck) *OAuthError {
	switch {
	case check.Status == "unavailable":
		return &OAuthError{503, "github_unavailable", "temporarily_unavailable", "GitHub could not confirm the organization membership; retry shortly"}
	case check.EndAdmission:
		return &OAuthError{400, "org_membership_revoked", "invalid_grant", "GitHub organization membership is no longer active"}
	}
	return &OAuthError{400, "user_revoked", "invalid_grant", "Authorized user account is disabled or no longer permitted"}
}

// RotationRequest is a request for a new pair of tokens, with what the hub stored about the refresh token.
type RotationRequest struct {
	ClientID string `json:"clientId"`
	NowMs    int64  `json:"now"`
	// Token is nil unless the secret in the refresh token is right, for the current or an earlier generation of a grant.
	Token *StoredRefresh `json:"token"`
	// WindowCount and WindowEndMs say how often the grant was refreshed lately.
	WindowCount int   `json:"windowCount"`
	WindowEndMs int64 `json:"windowEnd"`
}

// StoredRefresh is the stored grant behind a refresh token.
type StoredRefresh struct {
	ClientID  string `json:"clientId"`
	ExpiresAt int64  `json:"expiresAt"`
	// Used is set if the token was exchanged for a newer one before.
	Used bool `json:"used"`
}

// Rotation says what to do with a refresh token.
type Rotation struct {
	// Action is "rotate", "refuse", "revoke" (end the grant, because a used token came back: somebody else has a copy),
	// "expire" (the grant is over) or "slow_down".
	Action        string `json:"action"`
	RetryAfterSec int64  `json:"retryAfterSec,omitempty"`
}

// CheckRotation decides about a refresh token whose secret was checked already. The client comes before the replay
// check, so that a token sent by the wrong client cannot end a grant.
func CheckRotation(r RotationRequest) Rotation {
	switch {
	case r.Token == nil || r.ClientID == "" || r.Token.ClientID != r.ClientID:
		return Rotation{Action: "refuse"}
	case r.Token.ExpiresAt <= r.NowMs:
		return Rotation{Action: "expire"}
	case r.Token.Used:
		return Rotation{Action: "revoke"}
	case r.WindowEndMs > r.NowMs && r.WindowCount >= MaxRotations:
		return Rotation{Action: "slow_down", RetryAfterSec: max(1, (r.WindowEndMs-r.NowMs+999)/1000)}
	}
	return Rotation{Action: "rotate"}
}

// SignInSecret is SigningSecret for an endpoint that cannot work without one.
func (s Settings) SignInSecret() (string, error) {
	secret, err := s.SigningSecret()
	if secret == "" && err == nil {
		err = errNoSecret
	}
	return secret, err
}

// ResourceMetadata is the document that tells clients where to sign in for this hub (RFC 9728).
func ResourceMetadata(origin, name string) map[string]any {
	return map[string]any{
		"resource": Resource(origin), "authorization_servers": []string{origin}, "bearer_methods_supported": []string{"header"},
		"scopes_supported": SupportedScopes, "resource_name": name,
	}
}

// ServerMetadata describes the OAuth server of the hub (RFC 8414).
func ServerMetadata(origin string) map[string]any {
	return map[string]any{
		"issuer":                                         origin,
		"authorization_endpoint":                         origin + "/oauth/authorize",
		"token_endpoint":                                 origin + "/oauth/token",
		"registration_endpoint":                          origin + "/oauth/register",
		"revocation_endpoint":                            origin + "/oauth/revoke",
		"response_types_supported":                       []string{"code"},
		"response_modes_supported":                       []string{"query"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"token_endpoint_auth_methods_supported":          []string{"none", "client_secret_post", "client_secret_basic"},
		"revocation_endpoint_auth_methods_supported":     []string{"none", "client_secret_post", "client_secret_basic"},
		"code_challenge_methods_supported":               []string{"S256"},
		"authorization_response_iss_parameter_supported": true,
		"client_id_metadata_document_supported":          true,
		"scopes_supported":                               SupportedScopes,
	}
}
