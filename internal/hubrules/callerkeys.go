package hubrules

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const (
	maxCallerKeys       = 200
	maxCallerKeyName    = 64
	maxRouteLabel       = 120
	callerKeyAlnum      = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	callerKeyIDLen      = 10
	callerKeyPrefixLen  = 12
	callerKeySecretSize = 32
)

// CallerKeysPolicyConfig exposes canonical caller-key policy constants to the Worker.
type CallerKeysPolicyConfig struct {
	LastUsedWriteMs    int      `json:"lastUsedWriteMs"`
	EventsMaxRead      int      `json:"eventsMaxRead"`
	EventsDefaultLimit int      `json:"eventsDefaultLimit"`
	LegacyKinds        []string `json:"legacyKinds"`
}

// CallerKeysPolicy returns the canonical caller-key throttle, read bounds, and legacy token kind order.
func CallerKeysPolicy() CallerKeysPolicyConfig {
	return CallerKeysPolicyConfig{
		LastUsedWriteMs:    60_000,
		EventsMaxRead:      500,
		EventsDefaultLimit: 100,
		LegacyKinds:        []string{"caller_token", "caller_token_previous", "mcp_token"},
	}
}

// FormatCallerKey formats a new ef_<prefix>_<secret> key and 10-char ID using rejection sampling over randomPool.
func FormatCallerKey(randomPool, secretBytes []byte) (id, prefix, key string, ok bool) {
	if len(secretBytes) != callerKeySecretSize {
		return "", "", "", false
	}
	need := callerKeyPrefixLen + callerKeyIDLen
	var chars [callerKeyPrefixLen + callerKeyIDLen]byte
	n := 0
	for _, b := range randomPool {
		if b < 248 {
			chars[n] = callerKeyAlnum[int(b)%62]
			n++
			if n == need {
				break
			}
		}
	}
	if n < need {
		return "", "", "", false
	}
	prefix = string(chars[:callerKeyPrefixLen])
	id = string(chars[callerKeyPrefixLen:need])
	key = "ef_" + prefix + "_" + base64.RawURLEncoding.EncodeToString(secretBytes)
	return id, prefix, key, true
}

// CallerKeyScopeChallenge formats the 403 WWW-Authenticate header when a caller key lacks scope.
func CallerKeyScopeChallenge(scope string) string {
	return fmt.Sprintf(`Bearer error="insufficient_scope", error_description="caller key lacks the %s scope"`, scope)
}

// CallerTokenInspection bundles presented-token matching, principal mapping, and WWW-Authenticate challenges.
type CallerTokenInspection struct {
	Token                   string `json:"token"`
	Match                   int    `json:"match"`
	Route                   string `json:"route"`
	KeyPrefix               string `json:"keyPrefix"`
	KeyScope                string `json:"keyScope"`
	LegacyKind              string `json:"legacyKind,omitempty"`
	Principal               string `json:"principal,omitempty"`
	PreviousUsed            bool   `json:"previousUsed,omitempty"`
	WWWAuthenticate         string `json:"wwwAuthenticate,omitempty"`
	ScopeDeniedAuthenticate string `json:"scopeDeniedAuthenticate,omitempty"`
}

var sharedCallerTokens = []struct{ kind, principal string }{
	{"caller_token", "owner_token"},
	{"caller_token_previous", "owner_token_previous"},
	{"mcp_token", "mcp_token"},
}

// InspectCallerToken extracts the presented token, matches configured secrets, resolves scope, and formats challenges.
func InspectCallerToken(method, path, authorization, apiKey, origin, scopeOverride string, secrets []string) CallerTokenInspection {
	token := PresentedToken(authorization, apiKey)
	match := -1
	for i, secret := range secrets {
		if MatchesSecret(token, secret) && match < 0 {
			match = i
		}
	}
	scope := CallerKeyScope(path)
	if scopeOverride != "" {
		scope = scopeOverride
	}
	keyPrefix := CallerKeyPrefix(token)
	out := CallerTokenInspection{
		Token:     token,
		Match:     match,
		Route:     RouteLabel(method, path),
		KeyPrefix: keyPrefix,
		KeyScope:  scope,
	}
	if match >= 0 && match < len(sharedCallerTokens) {
		out.LegacyKind = sharedCallerTokens[match].kind
		out.Principal = sharedCallerTokens[match].principal
		out.PreviousUsed = match == 1
	}
	if origin != "" {
		if match < 0 && (token != "" || strings.TrimSpace(authorization) != "" || strings.TrimSpace(apiKey) != "") {
			out.WWWAuthenticate = InvalidTokenChallenge(origin)
		} else {
			out.WWWAuthenticate = BearerChallenge(origin)
		}
	}
	if keyPrefix != "" {
		out.ScopeDeniedAuthenticate = CallerKeyScopeChallenge(scope)
	}
	return out
}

// CallerKeySummaryInfo is the minimal summary of an existing caller key needed to plan an admin mutation.
type CallerKeySummaryInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Prefix    string `json:"prefix"`
	RevokedAt *int64 `json:"revokedAt"`
}

// CallerKeyChangePlan is Go's complete validation and audit-detail plan for create/rename/revoke caller keys.
type CallerKeyChangePlan struct {
	Action    string           `json:"action,omitempty"` // "create", "rename", "revoke"
	Key       CallerKeyRequest `json:"key"`
	Refusal   *AdminRefusal    `json:"refusal,omitempty"`
	NotFound  *AdminRefusal    `json:"notFound,omitempty"`
	ScopesCSV string           `json:"scopesCsv,omitempty"`
	Audit     map[string]any   `json:"audit,omitempty"`
}

// PlanCallerKeyChange validates a caller-key create, rename, or revoke request and builds its audit details.
func PlanCallerKeyChange(opName, id, actor string, keys []CallerKeySummaryInfo, fields map[string]json.RawMessage) CallerKeyChangePlan {
	notFound := &AdminRefusal{Status: 404, Error: "caller_key_not_found"}
	live := 0
	var existing *CallerKeySummaryInfo
	for i := range keys {
		if keys[i].RevokedAt == nil {
			live++
		}
		if keys[i].ID == id && existing == nil {
			existing = &keys[i]
		}
	}
	switch opName {
	case "caller_key_revoke":
		if existing == nil || existing.RevokedAt != nil {
			return CallerKeyChangePlan{Action: "revoke", Refusal: notFound, NotFound: notFound}
		}
		return CallerKeyChangePlan{
			Action:   "revoke",
			NotFound: notFound,
			Audit:    map[string]any{"id": id, "name": existing.Name, "prefix": existing.Prefix, "actor": actor},
		}
	case "caller_key_rename":
		req, refusal := ReadCallerKey(fields, true, live)
		if refusal != nil {
			return CallerKeyChangePlan{Action: "rename", Key: req, Refusal: refusal, NotFound: notFound}
		}
		if existing == nil {
			return CallerKeyChangePlan{Action: "rename", Key: req, Refusal: notFound, NotFound: notFound}
		}
		return CallerKeyChangePlan{
			Action:   "rename",
			Key:      req,
			NotFound: notFound,
			Audit:    map[string]any{"id": id, "prefix": existing.Prefix, "from": existing.Name, "to": req.Name, "actor": actor},
		}
	default:
		req, refusal := ReadCallerKey(fields, false, live)
		if refusal != nil {
			return CallerKeyChangePlan{Action: "create", Key: req, Refusal: refusal, NotFound: notFound}
		}
		scopesCSV := strings.Join(req.Scopes, ",")
		return CallerKeyChangePlan{
			Action:    "create",
			Key:       req,
			NotFound:  notFound,
			ScopesCSV: scopesCSV,
		}
	}
}

// callerKeyScopes is what a caller key may be allowed to do, in the order in which the scopes are stored.
var callerKeyScopes = []string{"fetch", "mcp", "admin-read"}

// A key is ef_<public prefix>_<secret>.
var callerKeyShape = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^ef_([A-Za-z0-9]{12})_[A-Za-z0-9_-]{43,128}$`)
})

// CallerKeyPrefix is the public part of a caller key, "" for any other token. What has the shape of a caller key is
// never tried as another kind of token.
func CallerKeyPrefix(token string) string {
	if m := callerKeyShape().FindStringSubmatch(token); m != nil {
		return m[1]
	}
	return ""
}

// CallerKeyScope is the scope that a caller key needs for a path.
func CallerKeyScope(path string) string {
	trimmed := strings.TrimRight(path, "/")
	switch {
	case trimmed == "/mcp" || strings.HasPrefix(path, "/mcp/") || trimmed == "/v1/mcp" || strings.HasPrefix(path, "/v1/mcp/"):
		return "mcp"
	case path == "/agents":
		return "admin-read"
	}
	return "fetch"
}

// CallerKeyOAuthScopes maps a named caller key's granted scopes onto OAuth scopes in SupportedScopes order.
// A fetch-only key receives crawl:read and crawl:fetch, never mcp:call.
func CallerKeyOAuthScopes(keyScopes []string) []string {
	has := map[string]bool{}
	for _, ks := range keyScopes {
		switch ks {
		case "fetch":
			has["crawl:read"] = true
			has["crawl:fetch"] = true
		case "mcp":
			has["crawl:read"] = true
			has["mcp:call"] = true
		case "admin-read":
			has["crawl:read"] = true
		}
	}
	out := make([]string, 0, len(SupportedScopes))
	for _, s := range SupportedScopes {
		if has[s] {
			out = append(out, s)
		}
	}
	return out
}

// RouteLabel names a request in the record of uses. The query stays out of it: it can hold addresses and tokens.
func RouteLabel(method, path string) string {
	path, _, _ = strings.Cut(path, "?")
	return firstRunes(strings.ToUpper(method)+" "+path, maxRouteLabel)
}

// CallerKeyRequest is what the owner wants a caller key to be.
type CallerKeyRequest struct {
	Name   string   `json:"name"`
	Scopes []string `json:"scopes,omitempty"`
}

// ReadCallerKey reads a request for a new name of a key, or for a new key while live keys exist.
func ReadCallerKey(fields map[string]json.RawMessage, rename bool, live int) (CallerKeyRequest, *AdminRefusal) {
	raw, _ := OptionalText(fields, "name")
	visible := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, raw)
	req := CallerKeyRequest{Name: strings.TrimSpace(firstRunes(strings.TrimSpace(visible), maxCallerKeyName))}
	if req.Name == "" {
		return req, &AdminRefusal{400, "invalid_name", "Give the key a name (who or what will use it)."}
	}
	if rename {
		return req, nil
	}
	var ok bool
	if req.Scopes, ok = readCallerKeyScopes(fields["scopes"]); !ok {
		return req, &AdminRefusal{400, "invalid_scopes", "Pick at least one scope: fetch, mcp or admin-read."}
	}
	if live >= maxCallerKeys {
		return req, &AdminRefusal{409, "too_many_keys", fmt.Sprintf("Revoke an unused key first (limit %d).", maxCallerKeys)}
	}
	return req, nil
}

// readCallerKeyScopes reads a list of scopes. Without a list, a key may only fetch.
func readCallerKeyScopes(raw json.RawMessage) ([]string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return []string{"fetch"}, true
	}
	var asked []*string
	if json.Unmarshal(raw, &asked) != nil || len(asked) == 0 || len(asked) > len(callerKeyScopes) {
		return nil, false
	}
	wanted := map[string]bool{}
	for _, scope := range asked {
		if scope == nil || !slices.Contains(callerKeyScopes, *scope) {
			return nil, false
		}
		wanted[*scope] = true
	}
	return slices.DeleteFunc(slices.Clone(callerKeyScopes), func(s string) bool { return !wanted[s] }), true
}

func firstRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
