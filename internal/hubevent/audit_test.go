package hubevent

import (
	"encoding/json"
	"testing"
)

func TestAudit(t *testing.T) {
	for _, c := range []struct{ name, facts, level, category, want string }{
		{"api_key_configured", `{"provider":"github","keyHint":"...abcd"}`, Info, "oauth", `Configured API key for provider "github" (...abcd)`},
		{"caller_key_create", `{"name":"CI"}`, Info, "admin", `Caller key "CI" created`},
		{"caller_key_rename", `{"from":"a","to":"b"}`, Info, "admin", `Caller key "a" renamed to "b"`},
		{"caller_key_revoke", `{"id":"k1","name":"CI"}`, Info, "admin", `Caller key "CI" revoked`},
		{"caller_key_revoke", `{"id":"k1","name":""}`, Info, "admin", `Caller key "k1" revoked`},
		{"node_token_create", `{"siteId":"home","rotated":false}`, Info, "admin", `Node token for "home" created`},
		{"node_token_create", `{"siteId":"home","rotated":true}`, Info, "admin", `Node token for "home" rotated`},
		{"node_token_revoke", `{"siteId":"home"}`, Info, "admin", `Node token for "home" revoked`},
		{"hub_secret_set", `{"name":"SERPER_API_KEY"}`, Info, "admin", "Hub secret override SERPER_API_KEY set"},
		{"hub_secret_delete", `{"name":"SERPER_API_KEY"}`, Info, "admin", "Hub secret override SERPER_API_KEY deleted"},
		{"hub_secret_rejected", `{"name":"<b>A B</b>"}`, Warn, "admin", "Hub secret change for bABb rejected"},
		{"access_denied_route", `{"path":"/v1/agent","userId":"gh_1"}`, Warn, "admin", "Route /v1/agent denied by access policy for gh_1"},
		{"dev_telemetry_updated", `{"enabled":true}`, Info, "agent", "Opt-in dev error telemetry set to ON via /admin"},
		{"dev_telemetry_updated", `{"enabled":false}`, Info, "agent", "Opt-in dev error telemetry set to OFF via /admin"},
		{"tracker_list_refreshed", `{"version":"202612180800","hostCount":41234}`, Info, "agent", "Refreshed EasyPrivacy tracker list v202612180800 (41234 hosts) via /admin"},
		{"oauth_grant_revoked", `{"grantId":"grant_1"}`, Warn, "oauth", "Revoked OAuth 2.1 grant grant_1 from /admin"},
		{"oauth_refresh_replay_revoked", `{"grantId":"grant_1"}`, Warn, "oauth", "Detected replay of rotated refresh token; revoked entire grant grant_1"},
		{"oauth_token_issued", `{"clientName":"App","grantId":"grant_1"}`, Info, "oauth", `Issued OAuth 2.1 access + refresh tokens for "App" (grant_1)`},
		{"github_login_ok", `{"githubLogin":"ann","userId":"gh_1","role":"member"}`, Info, "oauth", "GitHub user @ann (gh_1, role=member) signed in"},
	} {
		var facts map[string]any
		if err := json.Unmarshal([]byte(c.facts), &facts); err != nil {
			t.Fatal(err)
		}
		got, known := Audit(c.name, facts)
		if !known || got.Name != c.name || got.Level != c.level || got.Category != c.category || got.Summary != c.want {
			t.Errorf("%s: got %+v", c.name, got)
		}
	}
	event, _ := Audit("oauth_token_issued", map[string]any{"scopes": []string{"crawl:read", "mcp:call"}})
	if event.Details["scopes"] != `["crawl:read","mcp:call"]` {
		t.Errorf("a list must become text: %v", event.Details)
	}
	if _, known := Audit("other", nil); known {
		t.Error("an unknown name must not become an entry")
	}
}
