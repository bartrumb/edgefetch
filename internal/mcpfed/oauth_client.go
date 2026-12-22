package mcpfed

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

const (
	// OAuthRefreshSkewMs triggers proactive token renewal 60 seconds before expiry.
	OAuthRefreshSkewMs int64 = 60_000
	// MinOAuthRefreshBudgetMs is the minimum remaining exchange budget needed to attempt OAuth token renewal.
	MinOAuthRefreshBudgetMs int64 = 50
	// MinOAuthRefreshTimeoutMs is the lower bound for an OAuth token refresh HTTP request timeout.
	MinOAuthRefreshTimeoutMs int64 = 250
	// MaxOAuthRefreshTimeoutMs is the upper bound for an OAuth token refresh HTTP request timeout.
	MaxOAuthRefreshTimeoutMs int64 = 15_000
)

// The hub as an OAuth client of the servers that members connect. Each step takes what the hub has fetched or opened and
// says what to do next; the hub makes the requests and does the cryptography.

var resourceMetadataRe = newLazyRegexp(`(?i)\bresource_metadata\s*=\s*(?:"([^"]+)"|([^\s,;]+))`)

// SignInRefusal ends a sign-in.
type SignInRefusal struct {
	Status  int    `json:"status"`
	Error   string `json:"error"`
	Message string `json:"message"`
	// AuthOrigin signs the users of ConnectorOrigin in, and the member has not confirmed it.
	AuthOrigin      string `json:"authOrigin,omitempty"`
	ConnectorOrigin string `json:"connectorOrigin,omitempty"`
}

func refuseSignIn(status int, code, message string) *SignInRefusal {
	return &SignInRefusal{Status: status, Error: code, Message: message}
}

func refuseServer(refusal *ServerRefusal) *SignInRefusal {
	if refusal == nil {
		return nil
	}
	return refuseSignIn(403, refusal.Error, refusal.Message)
}

// isCommunityAddress reports whether any address belongs to a community directory. A sign-in must not pass through one.
func isCommunityAddress(addresses ...string) bool {
	for _, address := range addresses {
		if address != "" && IsCommunityDirectoryMcpBlocked("", "", address, address, "", false, "") {
			return true
		}
	}
	return false
}

// SignInRequest is the server that a member wants to sign in to.
type SignInRequest struct {
	ServerIdentity
	ConfirmedAuthOrigin string
	Domains             json.RawMessage
	AutoRouteScrape     bool
	Transport           string
	SelfHost            string
}

// SignInConnector is the checked form of a SignInRequest.
type SignInConnector struct {
	Slug            string   `json:"slug"`
	Name            string   `json:"name"`
	RemoteURL       string   `json:"remoteUrl"`
	RemoteOrigin    string   `json:"remoteOrigin"`
	Transport       string   `json:"transport"`
	Domains         []string `json:"domains"`
	AutoRouteScrape bool     `json:"autoRouteScrape"`
	// ConfirmedAuthOrigin is set when the member confirmed that another origin signs the server's users in.
	ConfirmedAuthOrigin string `json:"confirmedAuthOrigin,omitempty"`
}

// CheckSignIn checks a server before anything is sent to it.
func CheckSignIn(r SignInRequest) (SignInConnector, *SignInRefusal) {
	if refusal := refuseServer(r.Refusal()); refusal != nil {
		return SignInConnector{}, refusal
	}
	remote := IsSafePublicHTTPSURL(r.RemoteURL, r.SelfHost)
	if !remote.OK {
		return SignInConnector{}, refuseSignIn(400, "invalid_remote_url", remote.Reason)
	}
	r.RemoteURL, r.RemoteOrigin = remote.Normalized, remote.Origin
	if refusal := refuseServer(r.Refusal()); refusal != nil {
		return SignInConnector{}, refusal
	}
	confirmed, ok, reason := NormalizeConfirmedAuthOrigin(r.ConfirmedAuthOrigin, r.SelfHost)
	if !ok {
		return SignInConnector{}, refuseSignIn(400, "invalid_confirmed_auth_origin", reason)
	}
	if isCommunityAddress(confirmed) {
		return SignInConnector{}, refuseServer(&CommunityServerRefusal)
	}
	if confirmed == remote.Origin {
		confirmed = ""
	}

	name, slug, ok := cleanConnectorName(r.Name, r.Slug, remote.Hostname)
	if !ok {
		return SignInConnector{}, refuseSignIn(400, "invalid_slug", invalidSlugMessage)
	}
	domains, ok, problem := ValidateConnectorDomains(r.Domains, remote.Origin, r.AutoRouteScrape)
	if !ok {
		return SignInConnector{}, refuseSignIn(400, "invalid_domains", problem)
	}
	return SignInConnector{
		Slug: slug, Name: name, RemoteURL: remote.Normalized, RemoteOrigin: remote.Origin, Transport: cleanTransport(r.Transport),
		Domains: domains, AutoRouteScrape: r.AutoRouteScrape, ConfirmedAuthOrigin: confirmed,
	}, nil
}

// ResourceMetadataHint is the metadata address in a server's own 401 answer (RFC 9728 section 5.1), or "".
func ResourceMetadataHint(challenge, selfHost string) (address string, refusal *SignInRefusal) {
	found := resourceMetadataRe.FindStringSubmatch(challenge)
	if found == nil {
		return "", nil
	}
	check := IsSafePublicHTTPSURL(strings.TrimSpace(found[1]+found[2]), selfHost)
	if !check.OK {
		return "", nil
	}
	if isCommunityAddress(check.Normalized) {
		return "", refuseServer(&CommunityServerRefusal)
	}
	return check.Normalized, nil
}

// OAuthClient is who the hub signs in as.
type OAuthClient struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

// SignInHost is a sign-in whose server has been probed.
type SignInHost struct {
	Host         DiscoveredRemoteOAuthMetadata `json:"host"`
	RemoteOrigin string                        `json:"remoteOrigin"`
	HubOrigin    string                        `json:"hubOrigin"`
	// ClientID and ClientSecret are the member's own, if any.
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
	// Registered is the answer to the registration, once it was sent.
	Registered *TokenAnswer `json:"registered"`
}

// ClientChoice is the client to sign in as, or the registration to send first.
type ClientChoice struct {
	Refusal      *SignInRefusal `json:"refusal,omitempty"`
	RedirectURI  string         `json:"redirectUri,omitempty"`
	Client       *OAuthClient   `json:"client,omitempty"`
	Registration OrderedObject  `json:"registration,omitempty"`
}

// ChooseClient picks the client: the member's own, else one that the host registers for the hub, else the hub's public
// document.
func (s SignInHost) ChooseClient() ClientChoice {
	host := s.Host
	switch {
	case host.Error == CommunityServerRefusal.Error:
		return ClientChoice{Refusal: refuseServer(&CommunityServerRefusal)}
	case host.Error != "" && host.AuthOrigin != "":
		refusal := refuseSignIn(409, host.Error, fmt.Sprintf(
			`Remote MCP server (%s) delegated OAuth to cross-origin authorization server %s. Pass confirmedAuthOrigin="%s" after verifying this host.`,
			s.RemoteOrigin, host.AuthOrigin, host.AuthOrigin))
		refusal.AuthOrigin, refusal.ConnectorOrigin = host.AuthOrigin, host.ConnectorOrigin
		return ClientChoice{Refusal: refusal}
	case !host.Supported || host.AuthorizationEndpoint == "" || host.TokenEndpoint == "":
		return ClientChoice{Refusal: refuseSignIn(400, "oauth_metadata_not_found",
			"Remote MCP server did not advertise valid HTTPS OAuth 2.1 authorization_endpoint and token_endpoint.")}
	}
	hub := strings.TrimRight(s.HubOrigin, "/")
	choice := ClientChoice{RedirectURI: hub + "/admin/mcp/oauth/callback"}
	secret := strings.TrimSpace(s.ClientSecret)
	if id := strings.TrimSpace(s.ClientID); id != "" {
		choice.Client = &OAuthClient{id, secret}
		return choice
	}
	if host.RegistrationEndpoint != "" && s.Registered == nil {
		choice.Registration = OrderedObject{
			{Key: "client_name", Value: "EdgeFetch Federated MCP Hub"},
			{Key: "redirect_uris", Value: []string{choice.RedirectURI}},
			{Key: "grant_types", Value: []string{"authorization_code", "refresh_token"}},
			{Key: "response_types", Value: []string{"code"}},
			{Key: "token_endpoint_auth_method", Value: "none"},
		}
		return choice
	}
	if s.Registered != nil && (s.Registered.Status == 200 || s.Registered.Status == 201) {
		answer := s.Registered.object()
		id, _ := answer.GetString("client_id")
		if id = strings.TrimSpace(id); id != "" {
			if issued, _ := answer.GetString("client_secret"); strings.TrimSpace(issued) != "" {
				secret = strings.TrimSpace(issued)
			}
			choice.Client = &OAuthClient{id, secret}
			return choice
		}
	}
	choice.Client = &OAuthClient{hub + "/.well-known/edgefetch-bot.json", secret}
	return choice
}

// PendingSignIn is the stored first half of a sign-in.
type PendingSignIn struct {
	ServerIdentity
	ConfirmedAuthOrigin string
}

// UnmarshalJSON reads a stored row.
func (p *PendingSignIn) UnmarshalJSON(data []byte) error {
	var row struct {
		ConfirmedAuthOrigin string `json:"confirmedAuthOrigin"`
	}
	if err := json.Unmarshal(data, &row); err != nil {
		return err
	}
	p.ConfirmedAuthOrigin = row.ConfirmedAuthOrigin
	return p.ServerIdentity.UnmarshalJSON(data)
}

// SignInCallback is the answer of a sign-in host, with what the hub found for it.
type SignInCallback struct {
	Code   string `json:"code"`
	State  string `json:"state"`
	Issuer string `json:"iss"`
	// IsBound says that the answer came to the session that began the sign-in.
	IsBound bool `json:"isBound"`
	// Pending is nil when no unexpired sign-in of the member has that state.
	Pending *PendingSignIn `json:"pending"`
	// Started is the opened secret of the first half, empty when it could not be opened.
	Started  string `json:"started"`
	SelfHost string `json:"selfHost"`
}

// TokenRequest asks for tokens.
type TokenRequest struct {
	URL string `json:"url"`
	// Form is the body, as application/x-www-form-urlencoded.
	Form string `json:"form"`
	// OAuth holds what is known of the tokens' use: everything but the tokens.
	OAuth VaultSecretOAuth `json:"oauth"`
}

// Exchange checks the answer and builds the request that trades its code for tokens.
func (c SignInCallback) Exchange() (TokenRequest, *SignInRefusal) {
	refuse := func(status int, code, message string) (TokenRequest, *SignInRefusal) {
		return TokenRequest{}, refuseSignIn(status, code, message)
	}
	switch {
	case c.Code == "" || c.State == "":
		return refuse(400, "missing_code_or_state", "Missing OAuth authorization code or state.")
	case !c.IsBound:
		return refuse(403, "invalid_oauth_state_binding", "OAuth state cookie binding mismatch.")
	case c.Pending == nil:
		return refuse(400, "expired_or_unknown_state", "OAuth state expired, replayed, or belongs to another user.")
	}
	if refusal := refuseServer(c.Pending.Refusal()); refusal != nil {
		return TokenRequest{}, refusal
	}
	started, _ := VerifyPKCEStatePlaintext([]byte(c.Started))
	field := func(name string) string { value, _ := started.GetString(name); return value }
	if field("codeVerifier") == "" || field("tokenEndpoint") == "" || field("clientId") == "" {
		return refuse(400, "corrupt_pkce_state", "Unable to unseal PKCE verifier.")
	}
	issuer := strings.TrimRight(strings.TrimSpace(field("issuer")), "/")
	if answeredBy := strings.TrimSpace(c.Issuer); answeredBy != "" && (issuer == "" || strings.TrimRight(answeredBy, "/") != issuer) {
		return refuse(400, "oauth_issuer_mismatch", "Authorization callback iss parameter did not match expected issuer.")
	}
	confirmed := strings.ToLower(strings.TrimSpace(field("confirmedAuthOrigin")))
	if confirmed != strings.ToLower(strings.TrimSpace(c.Pending.ConfirmedAuthOrigin)) {
		return refuse(400, "corrupt_pkce_state", "Confirmed authorization origin mismatch in pending OAuth state.")
	}
	endpoint := ValidateOAuthTokenEndpoint(field("tokenEndpoint"), issuer, confirmed, c.Pending.RemoteOrigin, c.SelfHost)
	if !endpoint.OK {
		return refuse(endpoint.Status, endpoint.Error, endpoint.Message)
	}
	if isCommunityAddress(confirmed, issuer, field("authorizationEndpoint"), endpoint.NormalizedURL) {
		return TokenRequest{}, refuseServer(&CommunityServerRefusal)
	}
	resource := field("resource")
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {c.Code}, "redirect_uri": {field("redirectUri")},
		"client_id": {field("clientId")}, "code_verifier": {field("codeVerifier")},
	}
	setIfAny(form, "client_secret", field("clientSecret"))
	setIfAny(form, "resource", resource)
	if resource == "" {
		resource = c.Pending.RemoteURL
	}
	return TokenRequest{URL: endpoint.NormalizedURL, Form: form.Encode(), OAuth: VaultSecretOAuth{
		TokenType: "Bearer", Issuer: issuer, Resource: resource, TokenEndpoint: endpoint.NormalizedURL,
		ConfirmedAuthOrigin: confirmed, ClientID: field("clientId"), ClientSecret: field("clientSecret"),
	}}, nil
}

func setIfAny(form url.Values, name, value string) {
	if value != "" {
		form.Set(name, value)
	}
}

// TokenAnswer is a JSON answer of a sign-in host.
type TokenAnswer struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
}

// object is nil when the answer is not a JSON object.
func (a TokenAnswer) object() OrderedObject {
	value, err := ParseOrderedJSON([]byte(a.Body), 32)
	if err != nil {
		return nil
	}
	object, _ := value.(OrderedObject)
	return object
}

// usableToken is "" when the token holds a character that may not be in the request header it goes into.
func usableToken(answer OrderedObject, name string) string {
	token, _ := answer.GetString(name)
	if token = strings.TrimSpace(token); hasHeaderControlByte(token) {
		return ""
	}
	return token
}

// applyTo adds the tokens to what is known of their use. ok is false when there is no usable access token.
func (a TokenAnswer) applyTo(known VaultSecretOAuth, nowMs int64) (oauth VaultSecretOAuth, ok bool) {
	answer := a.object()
	oauth = known
	if oauth.AccessToken = usableToken(answer, "access_token"); oauth.AccessToken == "" {
		return known, false
	}
	if token := usableToken(answer, "refresh_token"); token != "" {
		oauth.RefreshToken = token
	}
	lifetime, _ := answer.Get("expires_in")
	seconds, err := strconv.ParseFloat(strings.TrimSpace(stringifyAnySimple(lifetime)), 64)
	if err == nil && seconds > 0 && seconds < math.MaxInt32 {
		expiresAt := nowMs + int64(seconds*1000)
		oauth.ExpiresAt = &expiresAt
	}
	return oauth, true
}

// ReadCodeExchange reads the answer to a TokenRequest of a sign-in.
func ReadCodeExchange(answer TokenAnswer, known VaultSecretOAuth, nowMs int64) (VaultSecretOAuth, *SignInRefusal) {
	if answer.Status <= 0 {
		msg := strings.TrimSpace(StripMCPSmugglingChars(answer.Body))
		if msg == "" {
			msg = "Downstream OAuth token exchange failed"
		}
		msg, _ = sliceUTF16(msg, 160)
		return known, refuseSignIn(502, "token_exchange_failed", msg)
	}
	oauth, ok := answer.applyTo(known, nowMs)
	said := answer.object()
	if answer.Status != 200 || !ok {
		reason, hasReason := said.GetString("error_description")
		if !hasReason {
			reason, hasReason = said.GetString("error")
		}
		if !hasReason {
			reason = fmt.Sprintf("HTTP %d", answer.Status)
		}
		reason, _ = sliceUTF16(StripMCPSmugglingChars(reason), 160)
		return known, refuseSignIn(502, "token_exchange_rejected", "Downstream OAuth server rejected code exchange: "+reason)
	}
	scope, _ := said.GetString("scope")
	oauth.Scope, _ = sliceUTF16(scope, 400)
	return oauth, nil
}

// RenewalRequest builds the request that renews the tokens of a connected server. problem says why it may not be sent.
func RenewalRequest(oauth VaultSecretOAuth, remoteOrigin, selfHost string) (request TokenRequest, problem string) {
	endpoint := ValidateOAuthTokenEndpoint(oauth.TokenEndpoint, oauth.Issuer, oauth.ConfirmedAuthOrigin, remoteOrigin, selfHost)
	if !endpoint.OK {
		return TokenRequest{}, "Unsafe OAuth token_endpoint: " + endpoint.Message
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {oauth.RefreshToken}, "client_id": {oauth.ClientID}}
	setIfAny(form, "client_secret", oauth.ClientSecret)
	setIfAny(form, "resource", oauth.Resource)
	return TokenRequest{URL: endpoint.NormalizedURL, Form: form.Encode(), OAuth: oauth}, ""
}

// OAuthRenewalPlan decides whether a downstream OAuth token should be renewed now and with what request/timeout.
type OAuthRenewalPlan struct {
	Due         bool             `json:"due"`
	Request     *TokenRequest    `json:"request,omitempty"`
	TimeoutMs   int64            `json:"timeoutMs,omitempty"`
	Problem     string           `json:"problem,omitempty"`
	HardFailure *ExchangeFailure `json:"hardFailure,omitempty"`
}

// PlanOAuthRenewal applies proactive-skew, budget, and endpoint safety checks for downstream OAuth token renewal.
func PlanOAuthRenewal(oauth VaultSecretOAuth, remoteOrigin, selfHost string, nowMs, deadlineAt, wallNowMs int64, forced bool) OAuthRenewalPlan {
	due := forced || (oauth.ExpiresAt != nil && *oauth.ExpiresAt <= nowMs+OAuthRefreshSkewMs)
	if !due {
		return OAuthRenewalPlan{Due: false}
	}
	if oauth.RefreshToken == "" {
		return OAuthRenewalPlan{Due: false}
	}
	req, problem := RenewalRequest(oauth, remoteOrigin, selfHost)
	if problem != "" {
		return OAuthRenewalPlan{
			Due:         true,
			Problem:     problem,
			HardFailure: RenewalFailure(oauth, nowMs, forced, problem),
		}
	}
	remaining := deadlineAt - wallNowMs
	if remaining <= MinOAuthRefreshBudgetMs {
		const msg = "Request time budget exhausted before OAuth token refresh"
		return OAuthRenewalPlan{
			Due:         true,
			Problem:     msg,
			HardFailure: RenewalFailure(oauth, nowMs, forced, msg),
		}
	}
	timeoutMs := remaining
	if timeoutMs > MaxOAuthRefreshTimeoutMs {
		timeoutMs = MaxOAuthRefreshTimeoutMs
	}
	if timeoutMs < MinOAuthRefreshTimeoutMs {
		timeoutMs = MinOAuthRefreshTimeoutMs
	}
	return OAuthRenewalPlan{Due: true, Request: &req, TimeoutMs: timeoutMs}
}

// RenewalFailure returns a hard 502 oauth_refresh_failed ExchangeFailure when a proactive renewal failed on an already-expired token.
func RenewalFailure(oauth VaultSecretOAuth, nowMs int64, forced bool, problem string) *ExchangeFailure {
	if !forced && problem != "" && oauth.ExpiresAt != nil && *oauth.ExpiresAt <= nowMs {
		return &ExchangeFailure{Status: 502, Error: "oauth_refresh_failed", Message: problem}
	}
	return nil
}

// ReadRenewal reads the answer to a RenewalRequest. A host that sends no new refresh token lets the old one stay in use.
func ReadRenewal(answer TokenAnswer, known VaultSecretOAuth, nowMs int64) (oauth VaultSecretOAuth, problem string) {
	if answer.Status <= 0 {
		msg := strings.TrimSpace(StripMCPSmugglingChars(answer.Body))
		if msg == "" {
			msg = "OAuth token refresh network error"
		}
		msg, _ = sliceUTF16(msg, 160)
		return known, msg
	}
	if answer.Status != 200 {
		return known, fmt.Sprintf("Downstream OAuth refresh failed (HTTP %d)", answer.Status)
	}
	if answer.object() == nil {
		return known, "Malformed JSON from downstream OAuth token refresh"
	}
	oauth, ok := answer.applyTo(known, nowMs)
	if !ok {
		return known, "Downstream OAuth refresh response missing valid access_token"
	}
	return oauth, ""
}

// OAuthStartFormInput is the normalized admin form/query payload passed into downstream MCP OAuth start.
type OAuthStartFormInput struct {
	RemoteURL           string   `json:"remoteUrl"`
	Slug                *string  `json:"slug,omitempty"`
	Name                string   `json:"name,omitempty"`
	Transport           string   `json:"transport"`
	Domains             []string `json:"domains"`
	AutoRouteScrape     bool     `json:"autoRouteScrape"`
	ClientID            string   `json:"clientId,omitempty"`
	ClientSecret        string   `json:"clientSecret,omitempty"`
	Scope               string   `json:"scope,omitempty"`
	ConfirmedAuthOrigin string   `json:"confirmedAuthOrigin,omitempty"`
	TrustTier           string   `json:"trustTier,omitempty"`
	Untrusted           bool     `json:"untrusted,omitempty"`
	Source              string   `json:"source,omitempty"`
}

// ReadOAuthStartForm validates and coerces the JSON body or GET query parameters for starting downstream MCP OAuth.
func ReadOAuthStartForm(raw json.RawMessage, fromQuery bool) (OAuthStartFormInput, *FormRefusal) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return OAuthStartFormInput{}, refuseForm(400, "invalid_json", "The request is not valid JSON.")
	}
	var slugPtr *string
	if rawSlug, hasSlug := fields["slug"]; hasSlug {
		if !fromQuery {
			var s string
			if string(rawSlug) == "null" || json.Unmarshal(rawSlug, &s) != nil {
				return OAuthStartFormInput{}, refuseForm(400, "invalid_slug", "Connector slug must be a string.")
			}
			slugPtr = &s
		} else {
			var s string
			if json.Unmarshal(rawSlug, &s) == nil && s != "" {
				slugPtr = &s
			}
		}
	}
	var about ServerIdentity
	_ = json.Unmarshal(raw, &about)
	if refusal := about.Refusal(); refusal != nil {
		return OAuthStartFormInput{}, FormRefusalForServer(refusal)
	}
	strField := func(key string) string {
		var s string
		if rawVal, ok := fields[key]; ok {
			_ = json.Unmarshal(rawVal, &s)
		}
		return s
	}
	boolField := func(key string) bool {
		var b bool
		if rawVal, ok := fields[key]; ok {
			_ = json.Unmarshal(rawVal, &b)
		}
		return b
	}
	out := OAuthStartFormInput{
		RemoteURL:           strField("remoteUrl"),
		Slug:                slugPtr,
		Name:                strField("name"),
		Transport:           cleanTransport(strField("transport")),
		Domains:             []string{},
		ClientID:            strField("clientId"),
		Scope:               strField("scope"),
		ConfirmedAuthOrigin: strings.TrimSpace(strField("confirmedAuthOrigin")),
		TrustTier:           about.TrustTier,
		Untrusted:           about.Untrusted,
		Source:              about.Source,
	}
	if fromQuery {
		rawDomains := strField("domains")
		if rawDomains != "" {
			for _, part := range strings.FieldsFunc(rawDomains, func(r rune) bool {
				return unicode.IsSpace(r) || r == ','
			}) {
				if part != "" {
					out.Domains = append(out.Domains, part)
				}
			}
		}
		out.AutoRouteScrape = strField("autoRouteScrape") == "true"
		// Never accept clientSecret in a GET query string.
		out.ClientSecret = ""
	} else {
		var domEntries []any
		if rawDom, ok := fields["domains"]; ok {
			if json.Unmarshal(rawDom, &domEntries) == nil {
				for _, item := range domEntries {
					if s, isStr := item.(string); isStr {
						out.Domains = append(out.Domains, s)
					}
				}
			}
		}
		out.AutoRouteScrape = boolField("autoRouteScrape") || boolField("routeScrapeDomains")
		out.ClientSecret = strField("clientSecret")
	}
	return out, nil
}

// OAuthSecret is what the vault keeps of a sign-in to a server.
func OAuthSecret(oauth VaultSecretOAuth, remoteURL, remoteOrigin string) VaultSecretPayload {
	return VaultSecretPayload{Kind: "oauth2", PinnedOrigin: remoteOrigin, PinnedURL: remoteURL, OAuth: &oauth}
}
