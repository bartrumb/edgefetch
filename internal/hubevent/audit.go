package hubevent

import (
	"encoding/json"
	"fmt"
	"strings"
)

// details are the facts of an entry.
type details map[string]any

func (d details) text(name string) string {
	if d[name] == nil {
		return ""
	}
	return fmt.Sprint(d[name])
}

type auditKind struct {
	level, category string
	summary         func(details) string
}

// auditKinds are the entries for what a person or an app changed, or was refused.
var auditKinds = map[string]auditKind{
	"api_key_configured": {Info, "oauth", func(d details) string {
		return fmt.Sprintf("Configured API key for provider %q (%s)", d.text("provider"), d.text("keyHint"))
	}},
	"caller_key_create": {Info, "admin", func(d details) string { return fmt.Sprintf("Caller key %q created", d.text("name")) }},
	"caller_key_rename": {Info, "admin", func(d details) string {
		return fmt.Sprintf("Caller key %q renamed to %q", d.text("from"), d.text("to"))
	}},
	"caller_key_revoke": {Info, "admin", func(d details) string {
		name := d.text("name")
		if name == "" {
			name = d.text("id")
		}
		return fmt.Sprintf("Caller key %q revoked", name)
	}},
	"node_token_create": {Info, "admin", func(d details) string {
		done := "created"
		if d["rotated"] == true {
			done = "rotated"
		}
		return fmt.Sprintf("Node token for %q %s", d.text("siteId"), done)
	}},
	"node_token_revoke": {Info, "admin", func(d details) string { return fmt.Sprintf("Node token for %q revoked", d.text("siteId")) }},
	"hub_secret_set":    {Info, "admin", func(d details) string { return "Hub secret override " + d.text("name") + " set" }},
	"hub_secret_delete": {Info, "admin", func(d details) string { return "Hub secret override " + d.text("name") + " deleted" }},
	"hub_secret_rejected": {Warn, "admin", func(d details) string {
		return "Hub secret change for " + d.text("name") + " rejected"
	}},
	"access_denied_route": {Warn, "admin", func(d details) string {
		return fmt.Sprintf("Route %s denied by access policy for %s", d.text("path"), d.text("userId"))
	}},
	"dev_telemetry_updated": {Info, "agent", func(d details) string {
		state := "OFF"
		if d["enabled"] == true {
			state = "ON"
		}
		return "Opt-in dev error telemetry set to " + state + " via /admin"
	}},
	"tracker_list_refreshed": {Info, "agent", func(d details) string {
		return fmt.Sprintf("Refreshed EasyPrivacy tracker list v%s (%s hosts) via /admin", d.text("version"), d.text("hostCount"))
	}},
	"oauth_grant_revoked": {Warn, "oauth", func(d details) string {
		return "Revoked OAuth 2.1 grant " + d.text("grantId") + " from /admin"
	}},
	"oauth_refresh_replay_revoked": {Warn, "oauth", func(d details) string {
		return "Detected replay of rotated refresh token; revoked entire grant " + d.text("grantId")
	}},
	"oauth_token_issued": {Info, "oauth", func(d details) string {
		return fmt.Sprintf("Issued OAuth 2.1 access + refresh tokens for %q (%s)", d.text("clientName"), d.text("grantId"))
	}},
	"github_login_ok": {Info, "oauth", func(d details) string {
		return fmt.Sprintf("GitHub user @%s (%s, role=%s) signed in", d.text("githubLogin"), d.text("userId"), d.text("role"))
	}},
}

// Audit is the entry for a change. What the owner typed as the name of a secret could be the secret itself, so only what
// can be a name is kept of it.
func Audit(name string, facts map[string]any) (Event, bool) {
	kind, known := auditKinds[name]
	if !known {
		return Event{}, false
	}
	kept := details{}
	for key, value := range facts {
		// The log keeps plain values, so a list becomes text.
		switch value.(type) {
		case nil, string, bool, int, int64, float64:
		default:
			text, _ := json.Marshal(value)
			value = string(text)
		}
		kept[key] = value
	}
	if strings.HasPrefix(name, "hub_secret_") {
		kept["name"] = secretName(kept.text("name"))
	}
	return Event{Level: kind.level, Category: kind.category, Name: name, Summary: kind.summary(kept), Details: kept}, true
}

func secretName(typed string) string {
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' {
			return r
		}
		return -1
	}, typed)
	return name[:min(len(name), 64)]
}
