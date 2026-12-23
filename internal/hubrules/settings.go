package hubrules

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
	"sync"
)

// MinSessionSecretLength is the shortest SESSION_SECRET.
const MinSessionSecretLength = MinTokenLength

const (
	minGitHubSecretLength       = 16
	GitHubStateCookie           = "ef_gh_oauth"
	GitHubStateTTLMs            = 10 * 60_000
	GitHubStateReplayTTLMs      = GitHubStateTTLMs + 60_000
	GitHubAuthorizationEndpoint = "https://github.com/login/oauth/authorize"
)

var (
	gitHubLogin = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?i)^[a-z0-9][a-z0-9-]{0,38}$`) })
	gitHubID    = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[1-9][0-9]{0,19}$`) })
)

// Settings are what the operator configured about sign-in.
type Settings struct {
	SessionSecret      string `json:"SESSION_SECRET"`
	CallerToken        string `json:"CALLER_TOKEN"`
	GitHubClientID     string `json:"GITHUB_CLIENT_ID"`
	GitHubClientSecret string `json:"GITHUB_CLIENT_SECRET"`
	GitHubAllowedUsers string `json:"GITHUB_ALLOWED_USERS"`
	GitHubOwnerLogin   string `json:"GITHUB_OWNER_LOGIN"`
	GitHubOwnerID      string `json:"GITHUB_OWNER_ID"`
	SignupMode         string `json:"SIGNUP_MODE"`
}

// GitHubConfigured reports whether people can sign in with GitHub.
func (s Settings) GitHubConfigured() bool {
	return strings.TrimSpace(s.GitHubClientID) != "" && len(strings.TrimSpace(s.GitHubClientSecret)) >= minGitHubSecretLength
}

// ErrShortSessionSecret is the answer to a SESSION_SECRET that is set but too short.
var ErrShortSessionSecret = errors.New("SESSION_SECRET must be at least 24 characters")

// SigningSecret is what sessions and OAuth tokens are signed with, or "" if nothing configured is good enough. A
// SESSION_SECRET that is too short is an error: another secret in its place would hide the mistake. The owner token is
// mixed with the GitHub secret, so that knowing one of them is not enough to forge the session of a GitHub user.
func (s Settings) SigningSecret() (string, error) {
	if secret := strings.TrimSpace(s.SessionSecret); secret != "" {
		if len(secret) < MinSessionSecretLength {
			return "", ErrShortSessionSecret
		}
		return secret, nil
	}
	owner := strings.TrimSpace(s.CallerToken)
	if len(owner) < MinTokenLength {
		owner = ""
	}
	if !s.GitHubConfigured() {
		return owner, nil
	}
	gitHub := strings.TrimSpace(s.GitHubClientSecret)
	if owner == "" {
		return gitHub, nil
	}
	return "gh-sess:" + owner + ":" + gitHub, nil
}

// SealingSecrets are the secrets that may have sealed a stored GitHub token, the likeliest first. The operator may have
// set or changed one of them since.
func (s Settings) SealingSecrets(signing string) []string {
	current, _ := s.SigningSecret()
	var out []string
	for _, secret := range []string{current, s.SessionSecret, s.CallerToken, s.GitHubClientSecret, signing} {
		secret = strings.TrimSpace(secret)
		known := len(secret) < minGitHubSecretLength
		for _, earlier := range out {
			known = known || earlier == secret
		}
		if !known {
			out = append(out, secret)
		}
	}
	return out
}

// Mode is who may sign up: "open" (any GitHub account), "closed" (only the owner, whatever else is configured),
// "bootstrap_first", "allowlist" or "invite_only". The last three let in the people in GITHUB_ALLOWED_USERS.
func (s Settings) Mode() string {
	switch mode := strings.ToLower(strings.TrimSpace(s.SignupMode)); mode {
	case "open", "closed", "allowlist", "bootstrap_first":
		return mode
	}
	return "invite_only"
}

// Allowlist is the content of GITHUB_ALLOWED_USERS, in lower case.
type Allowlist struct {
	Users, UserIDs, Orgs map[string]bool
}

// Allowlist reads GITHUB_ALLOWED_USERS: logins, `id:<number>` and `@organization`, separated by commas or spaces. A bare
// number is skipped, because it could be a login or an ID; `login:<digits>` says which. A closed hub has no allowlist.
func (s Settings) Allowlist() Allowlist {
	out := Allowlist{Users: map[string]bool{}, UserIDs: map[string]bool{}, Orgs: map[string]bool{}}
	if s.Mode() == "closed" {
		return out
	}
	for _, entry := range strings.Fields(strings.ReplaceAll(strings.ToLower(s.GitHubAllowedUsers), ",", " ")) {
		kind, value, hasKind := strings.Cut(entry, ":")
		switch {
		case strings.HasPrefix(entry, "@"):
			if org := entry[1:]; gitHubLogin().MatchString(org) {
				out.Orgs[org] = true
			}
		case hasKind && kind == "id":
			if gitHubID().MatchString(value) {
				out.UserIDs[value] = true
			}
		case hasKind && kind == "login":
			if gitHubLogin().MatchString(value) {
				out.Users[value] = true
			}
		case strings.Trim(entry, "0123456789") != "" && gitHubLogin().MatchString(entry):
			out.Users[entry] = true
		}
	}
	return out
}

// OwnerID is the number of the GitHub account that owns the hub, or "".
func (s Settings) OwnerID() string {
	if id := strings.TrimSpace(s.GitHubOwnerID); gitHubID().MatchString(id) {
		return id
	}
	return ""
}

// OwnerIDMessage tells the operator what is missing if OwnerIDMissing.
const OwnerIDMessage = "Set GITHUB_OWNER_ID to your immutable numeric GitHub user ID to enable GitHub owner sign-in"

// OwnerIDMissing reports settings that name an owner without a usable ID. Nobody can sign in with GitHub then, because a
// login alone proves nothing: GitHub gives it to somebody else once it is free.
func (s Settings) OwnerIDMissing() bool {
	if strings.TrimSpace(s.GitHubOwnerID) != "" {
		return s.OwnerID() == ""
	}
	return strings.TrimSpace(s.GitHubOwnerLogin) != "" || s.Mode() == "bootstrap_first"
}

// SafeReturnTo is where the browser goes after a sign-in. Only pages of this hub are allowed, so that a link to the
// sign-in page cannot lead somewhere else.
func SafeReturnTo(raw string) string {
	path := strings.TrimSpace(raw)
	if name, _, _ := strings.Cut(path, "?"); name != "/oauth/authorize" || strings.ContainsAny(path, "\r\n\x00") {
		return "/admin"
	}
	return cutText(path, 1024)
}

// GitHubScope returns the OAuth scope requested from GitHub based on whether org allowlist entries exist.
func (s Settings) GitHubScope() string {
	if len(s.Allowlist().Orgs) > 0 {
		return "read:user read:org"
	}
	return "read:user"
}

// GitHubStartRefusal is a pre-flight 503 refusal when GitHub OAuth sign-in is not ready.
type GitHubStartRefusal struct {
	Status  int               `json:"status"`
	Outcome string            `json:"outcome"`
	Body    map[string]string `json:"body"`
}

// CheckGitHubStart checks whether the GitHub sign-in start or callback route may proceed.
func (s Settings) CheckGitHubStart(callback bool) *GitHubStartRefusal {
	secret, err := s.SigningSecret()
	if !s.GitHubConfigured() || secret == "" {
		body := map[string]string{"error": "github_oauth_not_configured"}
		if err != nil {
			body["message"] = err.Error()
		}
		return &GitHubStartRefusal{Status: 503, Outcome: "github_unconfigured", Body: body}
	}
	if !callback && s.OwnerIDMissing() {
		return &GitHubStartRefusal{
			Status:  503,
			Outcome: "owner_id_required",
			Body:    map[string]string{"error": "owner_id_required", "message": OwnerIDMessage},
		}
	}
	return nil
}

// GitHubStartInput holds request and cryptographic randomness parameters for starting a GitHub OAuth flow.
type GitHubStartInput struct {
	SelfOrigin    string `json:"selfOrigin"`
	PublicOrigin  string `json:"publicOrigin"`
	ReturnTo      string `json:"returnTo"`
	State         string `json:"state"`
	Nonce         string `json:"nonce"`
	CodeVerifier  string `json:"codeVerifier"`
	CodeChallenge string `json:"codeChallenge"`
	NowMs         int64  `json:"now"`
}

// SealedGitHubStatePayload is the state object sealed into the one-time GitHub OAuth cookie.
type SealedGitHubStatePayload struct {
	State        string `json:"state"`
	Nonce        string `json:"nonce"`
	CodeVerifier string `json:"codeVerifier"`
	ReturnTo     string `json:"returnTo"`
	Exp          int64  `json:"exp"`
}

// GitHubStartPlan is the authorize URL, state cookie attributes, and sealed state payload for starting GitHub sign-in.
type GitHubStartPlan struct {
	AuthorizeURL string                   `json:"authorizeUrl"`
	CookieName   string                   `json:"cookieName"`
	Secure       bool                     `json:"secure"`
	MaxAgeSec    int                      `json:"maxAgeSec"`
	SealedState  SealedGitHubStatePayload `json:"sealedState"`
}

// PlanGitHubStart computes the GitHub OAuth authorize URL and one-time state cookie details.
func (s Settings) PlanGitHubStart(in GitHubStartInput) GitHubStartPlan {
	secure := SecureCookies(in.SelfOrigin, in.PublicOrigin)
	callbackURL := EffectiveOrigin(in.SelfOrigin, in.PublicOrigin) + "/admin/auth/github/callback"
	q := url.Values{}
	q.Set("client_id", strings.TrimSpace(s.GitHubClientID))
	q.Set("redirect_uri", callbackURL)
	q.Set("response_type", "code")
	q.Set("scope", s.GitHubScope())
	q.Set("state", in.State)
	q.Set("code_challenge", in.CodeChallenge)
	q.Set("code_challenge_method", "S256")
	return GitHubStartPlan{
		AuthorizeURL: GitHubAuthorizationEndpoint + "?" + q.Encode(),
		CookieName:   CookieName(GitHubStateCookie, secure),
		Secure:       secure,
		MaxAgeSec:    GitHubStateTTLMs / 1000,
		SealedState: SealedGitHubStatePayload{
			State:        in.State,
			Nonce:        in.Nonce,
			CodeVerifier: in.CodeVerifier,
			ReturnTo:     SafeReturnTo(in.ReturnTo),
			Exp:          in.NowMs + GitHubStateTTLMs,
		},
	}
}

// cutText shortens s to at most n bytes without splitting a character.
func cutText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}
