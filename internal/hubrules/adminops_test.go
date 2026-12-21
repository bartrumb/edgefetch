package hubrules

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func fieldsOf(t *testing.T, body string) map[string]json.RawMessage {
	t.Helper()
	fields, err := ReadJSONObject(body, true)
	if err != nil {
		t.Fatal(err)
	}
	return fields
}

func TestReadAdminOp(t *testing.T) {
	for _, c := range []struct{ request, name, id string }{
		{"POST /admin/api/events/clear", "events_clear", ""},
		{"GET /admin/api/events/clear", "", ""},
		{"POST /admin/api/users/role", "user_role", ""},
		{"PATCH /admin/api/users/gh_7", "user_role", "gh_7"},
		{"PATCH /admin/api/users/gh%5f7", "user_role", "gh_7"},
		{"DELETE /admin/api/users/gh_7", "user_delete", "gh_7"},
		{"DELETE /admin/api/users", "user_delete", ""},
		{"DELETE /admin/api/users/role", "", ""},
		{"DELETE /admin/api/users/delete", "", ""},
		{"DELETE /admin/api/users/%zz", "", ""},
		{"DELETE /admin/api/users/a/b", "", ""},
		{"DELETE /admin/api/users/", "", ""},
		{"POST /admin/api/users/gh_7", "", ""},
		{"DELETE /admin/api/api-keys", "api_keys_delete", ""},
		{"POST /admin/api/api-keys", "api_keys_set", ""},
		{"POST /admin/api/caller-keys", "caller_key_create", ""},
		{"PATCH /admin/api/caller-keys/k1", "caller_key_rename", "k1"},
		{"DELETE /admin/api/caller-keys/k1", "caller_key_revoke", "k1"},
		{"DELETE /admin/api/caller-keys", "", ""},
		{"POST /admin/api/node-tokens", "node_token_create", ""},
		{"DELETE /admin/api/node-tokens/home", "node_token_revoke", "home"},
		{"POST /admin/api/secrets/X", "secret_set", "X"},
		{"PUT /admin/api/secrets/X", "", ""},
		{"PATCH /admin/api/settings/robots-bypass", "", ""},
		{"DELETE /admin/api/secrets/X", "secret_delete", "X"},
		{"POST /admin/api/secrets-x", "", ""},
		{"DELETE /admin/api/policies", "policy_delete", ""},
		{"POST /admin/api/mcp/shares", "share_set", ""},
		{"POST /admin/settings/robots-bypass", "robots_bypass_set", ""},
	} {
		method, path, _ := strings.Cut(c.request, " ")
		if got := ReadAdminOp(method, path); got != (AdminOp{c.name, c.id}) {
			t.Errorf("%s: got %+v", c.request, got)
		}
	}
}

func TestUserChange(t *testing.T) {
	s := Settings{GitHubOwnerID: "100"}
	member, owner := &User{UserID: "gh_7", Role: "member"}, &User{UserID: "gh_7", Role: "owner"}
	disabled := &User{UserID: "gh_7", Role: "member", Disabled: true}
	role := AdminOp{Name: "user_role"}
	remove := AdminOp{Name: "user_delete"}
	for _, c := range []struct {
		name        string
		op          AdminOp
		body, query string
		caller      string
		user        *User
		want        string
	}{
		{"founder promotes", role, `{"userId":"gh_7","role":"owner"}`, "", "gh_100", member, ""},
		{"owner token promotes", role, `{"userId":"gh_7","role":"owner"}`, "", "owner", member, ""},
		{"a second owner may not promote", role, `{"userId":"gh_7","role":"owner"}`, "", "gh_8", member, "owner_protected"},
		{"a second owner may not demote an owner", role, `{"userId":"gh_7","role":"member"}`, "", "gh_8", owner, "owner_protected"},
		{"a second owner may not disable an owner", role, `{"userId":"gh_7","disabled":true}`, "", "gh_8", owner, "owner_protected"},
		{"a second owner may not delete an owner", remove, `{"userId":"gh_7"}`, "", "gh_8", owner, "owner_protected"},
		{"a second owner disables a member", role, `{"userId":"gh_7","disabled":true}`, "", "gh_8", member, ""},
		{"disabled as text does not count", role, `{"userId":"gh_7","disabled":"true"}`, "", "gh_100", member, "invalid_params"},
		{"unknown role", role, `{"userId":"gh_7","role":"admin"}`, "", "gh_100", member, "invalid_params"},
		{"nobody named", role, `{"role":"member"}`, "gh_7", "gh_100", member, "invalid_params"},
		{"user ID is not text", role, `{"userId":["gh_7"],"role":"member"}`, "", "gh_100", member, "invalid_params"},
		{"own role", role, `{"userId":" gh_8 ","role":"owner"}`, "", "gh_8", member, "self_modification_forbidden"},
		{"own account", remove, `{"userId":"gh_8"}`, "", "gh_8", member, "self_modification_forbidden"},
		{"the founder", role, `{"userId":"gh_100","role":"member"}`, "", "owner", owner, "founder_protected"},
		{"the owner token user", remove, `{"userId":"owner"}`, "", "gh_100", owner, "founder_protected"},
		{"the path wins over the body", AdminOp{"user_delete", "gh_100"}, `{"userId":"gh_7"}`, "", "owner", member, "founder_protected"},
		{"delete by query", remove, ``, "gh_7", "gh_100", member, ""},
		{"delete a disabled user", remove, `{"userId":"gh_7"}`, "", "gh_100", disabled, ""},
		{"change a disabled user", role, `{"userId":"gh_7","role":"member"}`, "", "gh_100", disabled, "user_not_found"},
		{"nobody there", remove, `{"userId":"gh_7"}`, "", "gh_100", nil, "user_not_found"},
	} {
		change, refusal := s.ReadUserChange(c.op, fieldsOf(t, c.body), c.query, c.caller)
		if refusal == nil {
			refusal = change.Check(c.user, "")
		}
		got := ""
		if refusal != nil {
			got = refusal.Error
		}
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}

	change, _ := s.ReadUserChange(role, fieldsOf(t, `{"userId":"gh_7","role":"owner"}`), "", "gh_100")
	if change.PromotedBy != "100" || !change.ByFounder || change.FounderUserID != "gh_100" {
		t.Errorf("founder: %+v", change)
	}
	if r := change.Check(member, "owner_protected"); r == nil || r.Status != 403 {
		t.Errorf("a refusal of the store must end the request: %+v", r)
	}
	if r := change.Check(member, "already_disabled"); r == nil || r.Status != 404 {
		t.Errorf("already disabled: %+v", r)
	}
	// Without an owner ID nobody but the owner token is the founder.
	if change, _ := (Settings{}).ReadUserChange(role, fieldsOf(t, `{"userId":"gh_7","role":"owner"}`), "", "gh_"); change.ByFounder {
		t.Error("an empty owner ID must not make a founder")
	}
}

func TestCallerKeys(t *testing.T) {
	secret := strings.Repeat("s", 43)
	for token, want := range map[string]string{
		"ef_ABCdef123456_" + secret:                   "ABCdef123456",
		"ef_ABCdef123456_" + secret + "\n":            "",
		"ef_ABCdef123456_" + secret[1:]:               "",
		"ef_ABCdef12345_" + secret:                    "",
		"ef_ABCdef12345-_" + secret:                   "",
		"efn_" + secret:                               "",
		" ef_ABCdef123456_" + secret:                  "",
		"ef_ABCdef123456_" + strings.Repeat("s", 129): "",
	} {
		if got := CallerKeyPrefix(token); got != want {
			t.Errorf("%q: got %q, want %q", token, got, want)
		}
	}
	for path, want := range map[string]string{
		"/mcp": "mcp", "/mcp/": "mcp", "/mcpx": "fetch", "/agents": "admin-read", "/agents/x": "fetch",
		"/fetch": "fetch", "/fetch/batch": "fetch", "/v1/scrape": "fetch", "/compat/firecrawl/v2/scrape": "fetch", "": "fetch",
	} {
		if got := CallerKeyScope(path); got != want {
			t.Errorf("%s: got %s, want %s", path, got, want)
		}
	}
	if got := RouteLabel("post", "/fetch?url=https://secret.example/&token=x"); got != "POST /fetch" {
		t.Errorf("the query must not be recorded: %s", got)
	}
	if got := RouteLabel("GET", "/"+strings.Repeat("a", 500)); len(got) != maxRouteLabel {
		t.Errorf("label of %d characters", len(got))
	}

	for _, c := range []struct {
		body   string
		rename bool
		live   int
		want   CallerKeyRequest
		err    string
	}{
		{`{"name":" CI\u0000 job\n"}`, false, 0, CallerKeyRequest{"CI job", []string{"fetch"}}, ""},
		{`{"name":"a","scopes":null}`, false, 199, CallerKeyRequest{"a", []string{"fetch"}}, ""},
		{`{"name":"a","scopes":["mcp","fetch","mcp"]}`, false, 0, CallerKeyRequest{"a", []string{"fetch", "mcp"}}, ""},
		{`{"name":"a","scopes":[]}`, false, 0, CallerKeyRequest{}, "invalid_scopes"},
		{`{"name":"a","scopes":["admin"]}`, false, 0, CallerKeyRequest{}, "invalid_scopes"},
		{`{"name":"a","scopes":[null]}`, false, 0, CallerKeyRequest{}, "invalid_scopes"},
		{`{"name":"a","scopes":"fetch"}`, false, 0, CallerKeyRequest{}, "invalid_scopes"},
		{`{"name":"a","scopes":["fetch","fetch","fetch","mcp"]}`, false, 0, CallerKeyRequest{}, "invalid_scopes"},
		{`{"name":"a"}`, false, 200, CallerKeyRequest{}, "too_many_keys"},
		{`{"name":"a"}`, true, 200, CallerKeyRequest{Name: "a"}, ""},
		{`{"name":"\u0001 "}`, true, 0, CallerKeyRequest{}, "invalid_name"},
		{`{"name":5}`, false, 0, CallerKeyRequest{}, "invalid_name"},
		{`{"name":"` + strings.Repeat("n", 70) + `"}`, true, 0, CallerKeyRequest{Name: strings.Repeat("n", 64)}, ""},
	} {
		got, refusal := ReadCallerKey(fieldsOf(t, c.body), c.rename, c.live)
		if refusal != nil {
			if refusal.Error != c.err {
				t.Errorf("%s: got %q, want %q", c.body, refusal.Error, c.err)
			}
		} else if c.err != "" || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v", c.body, got)
		}
	}
}

func TestReadAPIKeyChange(t *testing.T) {
	for _, c := range []struct {
		body, query string
		remove      bool
		want        string
	}{
		{`{"provider":" GitHub ","apiKey":"k"}`, "", false, "github k "},
		{`{"provider":"github","apiKey":" "}`, "", false, "github  invalid_api_key"},
		{`{"provider":"github","apiKey":5}`, "", false, "github  invalid_api_key"},
		{`{"provider":"../x","apiKey":"k"}`, "", false, "  invalid_provider"},
		{`{"apiKey":"k"}`, "github", false, "  invalid_provider"},
		{`{}`, "GitHub", true, "github  "},
		{`{"provider":"b"}`, "", true, "b  "},
		{``, "", true, "  invalid_provider"},
	} {
		provider, key, refusal := ReadAPIKeyChange(fieldsOf(t, c.body), c.query, c.remove)
		code := ""
		if refusal != nil {
			code = refusal.Error
		}
		if got := provider + " " + key + " " + code; got != c.want {
			t.Errorf("%s %s: got %q, want %q", c.body, c.query, got, c.want)
		}
	}
}
