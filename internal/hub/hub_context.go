package hub

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

// AuthPrincipal identifies the authenticated caller across `/v1/*`, `/mcp`, `/oauth/*`, and `/admin/*`.
type AuthPrincipal struct {
	Authenticated bool
	Kind          string // "owner", "mcp_token", "oauth", "github", "admin_cookie", "loopback"
	UserID        string
	GitHubLogin   string
	Role          string // "owner", "member", ""
	Scopes        []string
	GrantID       string
	ClientID      string
	IsOwner       bool
}

// HasScope reports whether the principal holds `want` (owners hold all scopes).
func (p AuthPrincipal) HasScope(want string) bool {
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
		if s == want || s == "*" {
			return true
		}
		// crawl:fetch implies crawl:read, as in hub/src/oauth.ts
		if want == "crawl:read" && s == "crawl:fetch" {
			return true
		}
	}
	return false
}

// IsTrueOwner reports whether the caller is the Hub operator (excluding shared MCP_TOKEN and delegated OAuth grants).
func (p AuthPrincipal) IsTrueOwner() bool {
	if !p.Authenticated {
		return p.IsOwner
	}
	return p.IsOwner && (p.Kind == "owner" || p.Kind == "admin_cookie" || p.Kind == "loopback" || p.Kind == "")
}

// EffectiveOwnerID returns the tenant namespace key (`"owner"` for single-tenant owner/loopback callers, or `UserID`).
func (p AuthPrincipal) EffectiveOwnerID() string {
	if p.IsOwner || p.Role == "owner" || strings.TrimSpace(p.UserID) == "" {
		return "owner"
	}
	return p.UserID
}

// MaySeeFleet reports whether the caller runs this hub. Host statistics and the node list cover every tenant, so a
// signed-in member (and a member's OAuth client) must not see them.
func (p AuthPrincipal) MaySeeFleet() bool {
	return p.Authenticated && (p.Role == "owner" || p.IsOwner)
}

type principalCtxKey struct{}

// WithPrincipal attaches `p` onto `ctx`.
func WithPrincipal(ctx context.Context, p AuthPrincipal) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, principalCtxKey{}, p)
}

// PrincipalFromContext returns the `AuthPrincipal` stored on `ctx` (zero value when unauthenticated).
func PrincipalFromContext(ctx context.Context) AuthPrincipal {
	if ctx == nil {
		return AuthPrincipal{}
	}
	if p, ok := ctx.Value(principalCtxKey{}).(AuthPrincipal); ok {
		return p
	}
	return AuthPrincipal{}
}

// IsRobotBypassedHost reports whether `rawURL`'s host matches `bypassHosts` ("*" for any external public non-suffix
// domain, or an exact/subdomain entry).
func IsRobotBypassedHost(rawURL string, bypassHosts []string) bool {
	return mcpfed.IsRobotsBypassHostAllowed(rawURL, bypassHosts)
}

// ReadBoundedBody reads at most `maxBytes` from `r.Body`, returning `(nil, true, nil)` when the payload exceeds `maxBytes`.
func ReadBoundedBody(w http.ResponseWriter, r *http.Request, maxBytes int64) ([]byte, bool, error) {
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
