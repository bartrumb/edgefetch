package hubrules

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

// NodeTokenPrefix starts every node token that the dashboard issues.
const NodeTokenPrefix = "efn_"

const nodeTokenHintLength = len(NodeTokenPrefix) + 6

// SiteIDPattern describes the names that ValidSiteID accepts.
const SiteIDPattern = `^[a-z0-9][a-z0-9_-]{0,31}$`

// ValidSiteID reports whether s can name a node.
func ValidSiteID(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || i > 0 && (c == '_' || c == '-')) {
			return false
		}
	}
	return true
}

// SiteID is the name that a node or the owner wrote, in the form the hub stores.
func SiteID(raw string) string { return strings.ToLower(strings.TrimSpace(raw)) }

// NodeSecrets are the node tokens from the configuration of a hub.
type NodeSecrets struct {
	// Sites maps a site to its token. The token is "" if the entry had no usable one: nobody can use it then, but the
	// shared token still may not claim that site.
	Sites map[string]string
	// Shared lets a node name its own site, unless that site has a token of its own.
	Shared string
	// Malformed is set if the site tokens could not be read. Nobody is let in then.
	Malformed bool
}

// ParseNodeTokens reads the site tokens, a JSON object such as {"site-1":"<token>"}. err is set if it is not an object;
// problems name the entries that nobody can use. Neither contains a token.
func ParseNodeTokens(raw string) (sites map[string]string, problems []string, err error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil, nil
	}
	var parsed map[string]any
	if json.Unmarshal([]byte(raw), &parsed) != nil || parsed == nil {
		return nil, nil, errors.New("invalid EDGEFETCH_AGENT_TOKENS JSON: want an object such as {\"site-1\":\"<token>\"}")
	}
	sites = make(map[string]string, len(parsed))
	for _, key := range slices.Sorted(maps.Keys(parsed)) {
		site := SiteID(key)
		if !ValidSiteID(site) {
			problems = append(problems, fmt.Sprintf("invalid site_id %q in EDGEFETCH_AGENT_TOKENS", key))
			continue
		}
		if sites[site] != "" {
			problems = append(problems, fmt.Sprintf("site %q has more than one token", site))
			continue
		}
		token, _ := parsed[key].(string)
		token = strings.TrimSpace(token)
		if len(token) < MinTokenLength {
			problems = append(problems, fmt.Sprintf("token for site %q must be at least %d characters", site, MinTokenLength))
			token = ""
		}
		sites[site] = token
	}
	return sites, problems, nil
}

// NodeRequest is what a node sends to prove who it is.
type NodeRequest struct {
	Method         string   `json:"method"`
	Path           string   `json:"path"`
	SiteParam      string   `json:"siteParam"`
	Authorization  string   `json:"authorization"`
	AgentToken     string   `json:"agentToken"`
	AgentSite      string   `json:"agentSite"`
	Upgrade        string   `json:"upgrade"`
	Protocols      string   `json:"protocols"`
	JobID          string   `json:"jobId,omitempty"`
	JobNonce       string   `json:"jobNonce,omitempty"`
	CFConnectingIP string   `json:"cfConnectingIp,omitempty"`
	XForwardedFor  string   `json:"xForwardedFor,omitempty"`
	ShardParam     string   `json:"shardParam,omitempty"`
	Shards         []string `json:"shards,omitempty"`
}

// ValidJobHeader reports whether s matches ^[A-Za-z0-9_-]{1,64}$.
func ValidJobHeader(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// AuthLogEnabled reports whether EDGEFETCH_AGENT_AUTH_LOG enables rejected node-auth diagnostics.
func AuthLogEnabled(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// VerifiedNodeIP picks cf-connecting-ip when present, else the rightmost non-empty entry of x-forwarded-for.
func VerifiedNodeIP(cfConnectingIP, xForwardedFor string) string {
	if ip := strings.TrimSpace(cfConnectingIP); ip != "" {
		return ip
	}
	if xForwardedFor == "" {
		return ""
	}
	parts := strings.Split(xForwardedFor, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		if entry := strings.TrimSpace(parts[i]); entry != "" {
			return entry
		}
	}
	return ""
}

// SelectNodeShard chooses the requested shard when it is configured, otherwise the first configured shard.
func SelectNodeShard(requested string, shards []string) string {
	req := strings.TrimSpace(requested)
	if req != "" && slices.Contains(shards, req) {
		return req
	}
	if len(shards) > 0 {
		return shards[0]
	}
	return ""
}

// Credentials are the token and the site that a node gives. Only the request that opens the WebSocket may give them
// outside the usual headers, because a browser-like client cannot set headers there. A token in the URL is never read:
// it would end up in logs.
func (r NodeRequest) Credentials() (token, site string) {
	opensSocket := strings.EqualFold(r.Method, "GET") && r.Path == "/agent/ws" && strings.EqualFold(r.Upgrade, "websocket")
	if token = Bearer(r.Authorization); token == "" {
		token = strings.TrimSpace(r.AgentToken)
	}
	site = SiteID(r.AgentSite)
	if opensSocket {
		if token == "" {
			token = protocolToken(r.Protocols)
		}
		if site == "" {
			site = SiteID(r.SiteParam)
		}
	}
	return token, site
}

func protocolToken(protocols string) string {
	for _, item := range strings.Split(protocols, ",") {
		name, value, _ := strings.Cut(strings.TrimSpace(item), ".")
		switch name {
		case "edgefetch-v1", "edgefetch-auth":
			if b, err := base64.RawURLEncoding.DecodeString(value); err == nil && len(b) > 0 && utf8.Valid(b) {
				return string(b)
			}
		case "bearer":
			if value = strings.TrimSpace(value); value != "" {
				return value
			}
		}
	}
	return ""
}

// IssuedNodeToken is what the store of dashboard tokens knows about a request.
type IssuedNodeToken struct {
	// MatchedSite is the site whose token was presented, or "".
	MatchedSite string `json:"matchedSite"`
	// SiteHasToken is set if the site that the node names has a dashboard token.
	SiteHasToken bool `json:"hintHasToken"`
}

// NodeDecision says whether a node may connect. Reason is for the log of the hub: telling the node would show which
// sites have tokens.
type NodeDecision struct {
	OK     bool   `json:"ok"`
	Site   string `json:"siteId,omitempty"`
	Reason string `json:"reason,omitempty"`
	// NeedsLookup asks for a second call with what the store knows about the token.
	NeedsLookup bool `json:"needsLookup,omitempty"`
}

// AuthorizeNode decides whether the token belongs to the site. issued is nil if the store was not asked yet.
func AuthorizeNode(token, site string, secrets NodeSecrets, issued *IssuedNodeToken) NodeDecision {
	if token == "" {
		return NodeDecision{Reason: "no_token"}
	}
	if secrets.Malformed {
		return NodeDecision{Reason: "secrets_malformed"}
	}
	owner := ""
	for name, secret := range secrets.Sites {
		if MatchesSecret(token, secret) {
			owner = name
		}
	}
	if owner != "" && (site == "" || site == owner) {
		return NodeDecision{OK: true, Site: owner}
	}
	if issued == nil {
		return NodeDecision{NeedsLookup: true}
	}
	if dash := issued.MatchedSite; ValidSiteID(dash) && (site == "" || site == dash) {
		return NodeDecision{OK: true, Site: dash}
	}
	if MatchesSecret(token, secrets.Shared) {
		if _, reserved := secrets.Sites[site]; reserved || issued.SiteHasToken || !ValidSiteID(site) {
			return NodeDecision{Reason: "shared_token_site_reserved"}
		}
		return NodeDecision{OK: true, Site: site}
	}
	if owner != "" || issued.MatchedSite != "" {
		return NodeDecision{Reason: "site_mismatch"}
	}
	return NodeDecision{Reason: "unknown_token"}
}
