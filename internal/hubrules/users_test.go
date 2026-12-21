package hubrules

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func gitHub(s Settings) Settings {
	s.GitHubClientID, s.GitHubClientSecret = "client", "client-secret-1234567890"
	return s
}

func TestSigningSecret(t *testing.T) {
	owner := strings.Repeat("o", 24)
	for _, tc := range []struct {
		why  string
		s    Settings
		want string
		err  error
	}{
		{"its own secret", Settings{SessionSecret: " " + strings.Repeat("s", 24) + " ", CallerToken: owner}, strings.Repeat("s", 24), nil},
		{"too short never falls back", Settings{SessionSecret: strings.Repeat("s", 23), CallerToken: owner}, "", ErrShortSessionSecret},
		{"blank is not set", Settings{SessionSecret: "  ", CallerToken: owner}, owner, nil},
		{"short owner token", Settings{CallerToken: owner[1:]}, "", nil},
		{"owner token and GitHub", gitHub(Settings{CallerToken: owner}), "gh-sess:" + owner + ":client-secret-1234567890", nil},
		{"GitHub alone", gitHub(Settings{CallerToken: "short"}), "client-secret-1234567890", nil},
		{"nothing", Settings{}, "", nil},
	} {
		if got, err := tc.s.SigningSecret(); got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%s: %q %v", tc.why, got, err)
		}
	}
	if _, err := (Settings{}).SignInSecret(); err == nil {
		t.Error("an endpoint that signs needs a secret")
	}
	if got := gitHub(Settings{SessionSecret: strings.Repeat("s", 24)}).SealingSecrets("x"); !reflect.DeepEqual(got, []string{strings.Repeat("s", 24), "client-secret-1234567890"}) {
		t.Errorf("%v", got)
	}
}

func TestAllowlist(t *testing.T) {
	got := Settings{GitHubAllowedUsers: "Alice, id:42 login:777 @Acme 12345,id:0 @-bad bad_name id:x @"}.Allowlist()
	want := Allowlist{map[string]bool{"alice": true, "777": true}, map[string]bool{"42": true}, map[string]bool{"acme": true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	if got := (Settings{GitHubAllowedUsers: "alice @acme id:42", SignupMode: " CLOSED "}).Allowlist(); len(got.Users)+len(got.UserIDs)+len(got.Orgs) != 0 {
		t.Errorf("a closed hub lets nobody in: %+v", got)
	}
}

func TestOwnerIDMissing(t *testing.T) {
	for _, tc := range []struct {
		s    Settings
		want bool
	}{
		{Settings{}, false},
		{Settings{GitHubOwnerID: "42", GitHubOwnerLogin: "alice"}, false},
		{Settings{GitHubOwnerLogin: "alice"}, true},
		{Settings{GitHubOwnerID: "alice"}, true},
		{Settings{GitHubOwnerID: "042"}, true},
		{Settings{SignupMode: "bootstrap_first"}, true},
	} {
		if got := tc.s.OwnerIDMissing(); got != tc.want {
			t.Errorf("%+v: %v", tc.s, got)
		}
	}
}

func TestSafeReturnTo(t *testing.T) {
	for raw, want := range map[string]string{
		"/oauth/authorize?client_id=x":        "/oauth/authorize?client_id=x",
		"":                                    "/admin",
		"/admin?next=//evil.com":              "/admin",
		"//evil.com":                          "/admin",
		"/\\evil.com":                         "/admin",
		"https://evil.com":                    "/admin",
		"/oauth/authorize/../x":               "/admin",
		"/oauth/authorize?a\r\nSet-Cookie: x": "/admin",
	} {
		if got := SafeReturnTo(raw); got != want {
			t.Errorf("%q: %q", raw, got)
		}
	}
	if got := SafeReturnTo("/oauth/authorize?" + strings.Repeat("é", 1000)); len(got) > 1024 || strings.ContainsRune(got, '�') {
		t.Errorf("%d bytes", len(got))
	}
}

func TestCheckUser(t *testing.T) {
	const now = 10 * OrgCheckTTLMs
	member := User{UserID: "gh_5", GitHubID: "5", GitHubLogin: "Bob", Role: "member", SessionEpoch: 2}
	org := member
	org.AdmittedVia, org.AdmittedOrg, org.SealedToken, org.OrgVerifiedAt = "org", "Acme", "sealed", now-1
	change := func(u User, f func(*User)) *User { f(&u); return &u }
	allow := func(users, mode string) Settings {
		return gitHub(Settings{GitHubAllowedUsers: users, SignupMode: mode, GitHubOwnerID: "1"})
	}
	for _, tc := range []struct {
		why    string
		s      Settings
		u      *User
		epoch  int
		always bool
		status string
		role   string
		ended  bool
	}{
		{"allowed by login", allow("BOB", ""), &member, 2, false, "ok", "member", false},
		{"allowed by ID", allow("id:5", ""), &member, 0, false, "ok", "member", false},
		{"gone", allow("bob", ""), nil, 0, false, "refused", "", false},
		{"disabled", allow("bob", ""), change(member, func(u *User) { u.Disabled = true }), 0, false, "refused", "", false},
		{"old session", allow("bob", ""), &member, 1, false, "refused", "", false},
		{"closed hub", allow("bob @acme", "closed"), &member, 0, false, "refused", "", false},
		{"closed hub, organization", allow("bob @acme", "closed"), &org, 0, false, "refused", "", true},
		{"removed from the list", allow("alice", ""), &member, 0, false, "refused", "", false},
		{"removed from the list even with org allowed", allow("alice @acme", ""), &member, 0, false, "refused", "", false},
		{"open hub closed later", allow("", ""), change(member, func(u *User) { u.AdmittedVia = "open" }), 0, false, "refused", "", false},
		{"GitHub switched off", Settings{GitHubAllowedUsers: "bob"}, &member, 0, false, "refused", "", false},
		{"founder on a closed hub", allow("", "closed"), &User{UserID: "gh_1", GitHubID: "1", Role: "member"}, 0, false, "ok", "owner", false},
		{"founder's number under another ID", allow("", ""), &User{UserID: "gh_2", GitHubID: "1", Role: "owner"}, 0, false, "refused", "", false},
		{"former owner", allow("bob", ""), change(member, func(u *User) { u.Role = "owner" }), 0, false, "ok", "member", false},
		{"promoted by the founder", allow("bob", ""), change(member, func(u *User) { u.Role, u.PromotedBy = "owner", "1" }), 0, false, "ok", "owner", false},
		{"promoted by an earlier founder", allow("bob", ""), change(member, func(u *User) { u.Role, u.PromotedBy = "owner", "9" }), 0, false, "ok", "member", false},
		{"promoted but not allowed", allow("", ""), change(member, func(u *User) { u.Role, u.PromotedBy = "owner", "1" }), 0, false, "refused", "", false},
		{"organization checked just now", allow("@acme", ""), &org, 0, false, "ok", "member", false},
		{"organization on refresh", allow("@acme", ""), &org, 0, true, "ask_github", "member", false},
		{"organization checked long ago", allow("@acme", ""), change(org, func(u *User) { u.OrgVerifiedAt = 1 }), 0, false, "ask_github", "member", false},
		{"organization removed from the list", allow("@other", ""), &org, 0, false, "refused", "", true},
		{"no GitHub token kept", allow("@acme", ""), change(org, func(u *User) { u.SealedToken, u.OrgVerifiedAt = "", 0 }), 0, false, "refused", "", true},
	} {
		got := tc.s.CheckUser(tc.u, tc.epoch, now, tc.always)
		if got.Status != tc.status || got.Role != tc.role || got.EndAdmission != tc.ended {
			t.Errorf("%s: %+v", tc.why, got)
		}
	}
}

func TestReadOrgs(t *testing.T) {
	s := Settings{GitHubAllowedUsers: "@acme @beta"}
	for _, tc := range []struct {
		status       int
		body, before string
		want, org    string
	}{
		{200, `[{"login":"Acme"},{"login":"beta"}]`, "Beta", "member", "beta"},
		{200, `[{"login":"x"},{"login":"ACME"}]`, "beta", "member", "acme"},
		{200, `[{"login":"other"},{"login":5},{}]`, "acme", "not_member", ""},
		{200, `[]`, "acme", "not_member", ""},
		{401, ``, "acme", "not_member", ""},
		{0, ``, "acme", "unavailable", ""},
		{403, ``, "acme", "unavailable", ""},
		{503, `[{"login":"acme"}]`, "acme", "unavailable", ""},
		{200, `{"message":"moved"}`, "acme", "unavailable", ""},
		{200, `null`, "acme", "unavailable", ""},
		{200, `[{"login":"acme"}`, "acme", "unavailable", ""},
		{200, `[{"login":"acme"}]` + strings.Repeat(" ", 300<<10), "acme", "unavailable", ""},
	} {
		got := s.ReadOrgs(tc.status, tc.body, tc.before)
		if got.Status != tc.want || got.Org != tc.org {
			t.Errorf("%d %.40s: %+v", tc.status, tc.body, got)
		}
		check := UserCheck{Status: "ask_github", Role: "member"}.WithOrgs(got)
		if check.EndAdmission != (tc.want == "not_member") || (check.Status == "ok") != (tc.want == "member") {
			t.Errorf("%d %.40s: only a definite answer ends the admission: %+v", tc.status, tc.body, check)
		}
	}
}

func TestReadProfile(t *testing.T) {
	p, refused := ReadProfile(200, `{"id":42,"login":"Alice","avatar_url":"https://a/x"}`)
	if refused != nil || !reflect.DeepEqual(p, GitHubProfile{"42", "Alice", "https://a/x", "gh_42"}) {
		t.Fatalf("%+v %+v", p, refused)
	}
	for _, body := range []string{`{}`, `{"id":"42","login":"a"}`, `{"id":4.5,"login":"a"}`, `{"id":-1,"login":"a"}`, `{"id":42,"login":"a b"}`, `{"id":42}`, `nope`} {
		if _, refused := ReadProfile(200, body); refused == nil {
			t.Errorf("%s was accepted", body)
		}
	}
	if p, _ := ReadProfile(200, `{"id":42,"login":"a","avatar_url":"javascript:x"}`); p.AvatarURL != "" {
		t.Error("only https pictures")
	}
	for _, status := range []int{0, 401, 500} {
		if _, refused := ReadProfile(status, `{"id":42,"login":"a"}`); refused == nil {
			t.Errorf("HTTP %d was accepted", status)
		}
	}
}

func TestCheckSignIn(t *testing.T) {
	person := GitHubProfile{ID: "5", Login: "Bob", UserID: "gh_5"}
	for _, tc := range []struct {
		why   string
		s     Settings
		p     GitHubProfile
		users []User
		asked bool
		want  string
	}{
		{"allowed", Settings{GitHubAllowedUsers: "bob"}, person, nil, false, "allowlist_login"},
		{"allowed on a closed hub", Settings{GitHubAllowedUsers: "bob id:5 @acme", SignupMode: "closed"}, person, nil, false, "signup_denied"},
		{"open", Settings{SignupMode: "open"}, person, nil, false, "open"},
		{"open with organizations asks first", Settings{SignupMode: "open", GitHubAllowedUsers: "@acme"}, person, nil, false, "ask"},
		{"not a member", Settings{GitHubAllowedUsers: "@acme"}, person, nil, true, "signup_denied"},
		{"stranger", Settings{}, person, nil, false, "signup_denied"},
		{"founder", Settings{GitHubOwnerID: "5", SignupMode: "closed"}, person, []User{{UserID: "gh_5", Disabled: true}}, false, "owner"},
		{"owner's login with another ID", Settings{GitHubOwnerID: "1", GitHubOwnerLogin: "bob", GitHubAllowedUsers: "bob"}, person, nil, false, "owner_id_mismatch"},
		{"disabled", Settings{GitHubAllowedUsers: "bob"}, person, []User{{UserID: "gh_5", Disabled: true}}, false, "account_disabled"},
		{"recycled login", Settings{GitHubAllowedUsers: "bob"}, person, []User{{UserID: "gh_4", GitHubLogin: "BOB"}}, false, "login_collision"},
		{"login of a disabled user", Settings{GitHubAllowedUsers: "bob"}, person, []User{{UserID: "gh_4", GitHubLogin: "BOB", Disabled: true}}, false, "allowlist_login"},
		{"stored owner who is no longer allowed", Settings{}, person, []User{{UserID: "gh_5", Role: "owner"}}, false, "signup_denied"},
	} {
		check := tc.s.CheckSignIn(tc.p, tc.users, tc.asked)
		got := check.AdmittedVia
		if check.Refusal != nil {
			got = check.Refusal.Outcome
		} else if check.AskOrgs {
			got = "ask"
		}
		if got != tc.want {
			t.Errorf("%s: %q, want %q", tc.why, got, tc.want)
		}
	}
	owners := []User{{UserID: "gh_5", Role: "owner"}, {UserID: "gh_6", GitHubLogin: "kept", Role: "owner"}, {UserID: "gh_7", AdmittedVia: "org", AdmittedOrg: "Acme", Role: "owner"}}
	if got := (Settings{GitHubAllowedUsers: "kept @acme"}).CheckSignIn(person, owners, true).Demote; !reflect.DeepEqual(got, []string{"gh_5"}) {
		t.Errorf("owners who become members: %v", got)
	}
	check := Settings{GitHubOwnerID: "5"}.CheckSignIn(person, []User{{UserID: "gh_4", GitHubLogin: "bob"}, {UserID: "gh_5", GitHubLogin: "bob"}}, false)
	if !reflect.DeepEqual(check.Evict, []string{"gh_4"}) {
		t.Errorf("the founder takes their login back: %v", check.Evict)
	}
}

func TestCompleteSignIn(t *testing.T) {
	s, p := gitHub(Settings{GitHubOwnerID: "1", GitHubAllowedUsers: "bob"}), GitHubProfile{ID: "5", Login: "Bob", UserID: "gh_5"}
	if got := s.CompleteSignIn(p, nil, false); got.Role != "member" || got.Epoch != 1 || got.Refusal != nil {
		t.Errorf("new: %+v", got)
	}
	if got := s.CompleteSignIn(p, &User{UserID: "gh_5", GitHubID: "5", Role: "owner", PromotedBy: "1", SessionEpoch: 3}, true); got.Role != "owner" || got.PromotedBy != "1" || got.Epoch != 3 {
		t.Errorf("promoted: %+v", got)
	}
	if s.CompleteSignIn(p, nil, true).Refusal == nil || s.CompleteSignIn(p, &User{UserID: "gh_5", Disabled: true}, true).Refusal == nil {
		t.Error("someone deleted or disabled during the sign-in got in")
	}
	founder := GitHubProfile{ID: "1", Login: "a", UserID: "gh_1"}
	if got := s.CompleteSignIn(founder, &User{UserID: "gh_1", GitHubID: "1", Disabled: true, SessionEpoch: 3}, true); got.Role != "owner" || got.Epoch != 4 {
		t.Errorf("a founder who was disabled gets in with new sessions: %+v", got)
	}
}

func TestQuotaFor(t *testing.T) {
	open := Settings{SignupMode: "open", GitHubOwnerID: "1", GitHubAllowedUsers: "id:7"}
	for _, tc := range []struct {
		s    Settings
		id   string
		u    *User
		want string
	}{
		{Settings{}, "owner", nil, "owner"},
		{open, "gh_1", nil, "owner"},
		{open, "gh_2", nil, "open"},
		{open, "gh_2", &User{Role: "owner"}, "owner"},
		{open, "gh_2", &User{Role: "member", AdmittedVia: "org"}, "allowlist"},
		{open, "gh_7", &User{Role: "member", GitHubID: "7", AdmittedVia: "open"}, "allowlist"},
		{open, "gh_2", &User{Role: "member"}, "open"},
		{Settings{}, "gh_2", &User{Role: "member", AdmittedVia: "open"}, "open"},
		{Settings{}, "gh_2", &User{Role: "member"}, "allowlist"},
	} {
		if got := tc.s.QuotaFor(tc.id, tc.u); got.Tier != tc.want {
			t.Errorf("%s %+v: %s, want %s", tc.id, tc.u, got.Tier, tc.want)
		}
	}
	stranger, member, owner := open.QuotaFor("gh_2", nil), Settings{}.QuotaFor("gh_2", nil), open.QuotaFor("owner", nil)
	if stranger != (Quota{"open", 4, 12, 4, 52429, 13107}) || member.GlobalTokens != 64768 || owner.GlobalTokens != 65536 {
		t.Errorf("%+v %+v %+v", stranger, member, owner)
	}
}
