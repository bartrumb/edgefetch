package hub

import (
	"context"
	"strings"
	"unicode/utf8"
)

// RelayCaller is the person whose request another hub handed to this one. The other hub has checked who they are and
// what they may do. It can only be set in this process (WithRelayCaller), never by a request.
type RelayCaller struct {
	// UserID is the caller's ID on that hub. Empty or "owner" is its owner.
	UserID string
	// StoreArtifact keeps a page for a later read_artifact, which that hub answers, and returns its ID. It returns ""
	// when it cannot take the page.
	StoreArtifact func(markdown, visibility string) string
}

type relayCallerKey struct{}

func WithRelayCaller(ctx context.Context, c RelayCaller) context.Context {
	return context.WithValue(ctx, relayCallerKey{}, c)
}

func relayCallerOf(ctx context.Context) (RelayCaller, bool) {
	c, ok := ctx.Value(relayCallerKey{}).(RelayCaller)
	return c, ok
}

// relayPrincipal is the principal a relayed request runs as: the owner stays the owner, anyone else is a member who can
// read and fetch.
func relayPrincipal(authenticated AuthPrincipal, c RelayCaller) AuthPrincipal {
	if c.UserID == "" || c.UserID == "owner" {
		return authenticated
	}
	return AuthPrincipal{Authenticated: true, Kind: "relay", UserID: c.UserID, Role: "member", Scopes: []string{"crawl:read", "crawl:fetch"}}
}

func (c RelayCaller) store(markdown, visibility string) string {
	if c.StoreArtifact == nil || !utf8.ValidString(markdown) {
		return ""
	}
	return c.StoreArtifact(markdown, visibility)
}

// isPrivateResult reports whether only the caller may see or reuse an answer: everything a member reads, and what a
// page shows to the caller's own headers.
func isPrivateResult(ownerID, visibility string, headers any) bool {
	return (ownerID != "" && ownerID != "owner") || strings.TrimSpace(visibility) == "private" || len(callerHeaders(headers)) > 0
}
