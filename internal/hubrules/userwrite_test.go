package hubrules

import (
	"reflect"
	"testing"
)

func TestUserWrite(t *testing.T) {
	org := User{
		UserID: "gh_5", GitHubID: "5", GitHubLogin: "bob", Role: "member", SessionEpoch: 2, AdmittedVia: "org", AdmittedOrg: "acme",
		SealedToken: "sealed", OrgVerifiedAt: 10, CreatedAt: 1, LastLoginAt: 1,
	}
	with := func(u User, change func(*User)) *User { change(&u); return &u }
	owner := with(org, func(u *User) { u.Role, u.PromotedBy = "owner", "1" })
	off := with(org, func(u *User) { u.Disabled = true })
	without := with(org, func(u *User) {
		u.Disabled, u.SessionEpoch, u.AdmittedVia, u.AdmittedOrg, u.SealedToken, u.OrgVerifiedAt = true, 3, "", "", "", 0
	})
	login := User{UserID: "gh_5", GitHubID: "5", GitHubLogin: "Bob2", Role: "owner", AdmittedVia: "open", CreatedAt: 99, LastLoginAt: 99}

	for _, tc := range []struct {
		name   string
		write  UserWrite
		stored *User
		want   WrittenUser
	}{
		{"a confirmed organization", UserWrite{Kind: "org_reverify", User: User{AdmittedOrg: "Acme", OrgVerifiedAt: 20}, ExpectedEpoch: 2, ExpectedRole: "member"}, &org,
			WrittenUser{User: with(org, func(u *User) { u.OrgVerifiedAt = 20 })}},
		{"confirmed, but the role changed", UserWrite{Kind: "org_reverify", ExpectedEpoch: 2, ExpectedRole: "member"}, owner, WrittenUser{}},
		{"confirmed, but the sessions ended", UserWrite{Kind: "org_reverify", ExpectedEpoch: 1, ExpectedRole: "member"}, &org, WrittenUser{}},
		{"confirmed, but disabled", UserWrite{Kind: "org_reverify", ExpectedEpoch: 2, ExpectedRole: "member"}, off, WrittenUser{}},
		{"left the organization", UserWrite{Kind: "org_revoke", ExpectedEpoch: 2}, &org, WrittenUser{User: with(*without, func(u *User) { u.Disabled = false })}},
		{"left, but signed in again", UserWrite{Kind: "org_revoke", ExpectedEpoch: 1}, &org, WrittenUser{}},
		{"left, but deleted", UserWrite{Kind: "org_revoke", ExpectedEpoch: 2}, nil, WrittenUser{}},

		{"a sign-in keeps role and sessions", UserWrite{Kind: "oauth_login_existing", User: login}, &org, WrittenUser{User: &User{
			UserID: "gh_5", GitHubID: "5", GitHubLogin: "Bob2", Role: "member", SessionEpoch: 2, AdmittedVia: "open", CreatedAt: 1, LastLoginAt: 99}}},
		{"a sign-in of somebody deleted", UserWrite{Kind: "oauth_login_existing", User: login}, nil, WrittenUser{}},
		{"a first sign-in is a member", UserWrite{Kind: "oauth_login_new", User: login}, nil, WrittenUser{User: &User{
			UserID: "gh_5", GitHubID: "5", GitHubLogin: "Bob2", Role: "member", SessionEpoch: 1, AdmittedVia: "open", CreatedAt: 99, LastLoginAt: 99}}},
		{"a first sign-in of somebody disabled meanwhile", UserWrite{Kind: "oauth_login_new", User: login}, off, WrittenUser{}},

		{"disabled", UserWrite{Kind: "admin_disable", User: org}, &org, WrittenUser{User: without, EndAccess: true}},
		{"disabled twice", UserWrite{Kind: "admin_disable", User: org}, off, WrittenUser{Reason: "already_disabled"}},
		{"deleted after being disabled", UserWrite{Kind: "admin_disable", User: org, Again: true}, off, WrittenUser{User: off, EndAccess: true}},
		{"nobody to disable", UserWrite{Kind: "admin_disable", User: org}, nil, WrittenUser{Reason: "not_found"}},
		{"another owner", UserWrite{Kind: "admin_disable", User: org}, owner, WrittenUser{Reason: "owner_protected"}},
		{"another owner, by the founder", UserWrite{Kind: "admin_disable", User: org, ByFounder: true}, owner, WrittenUser{User: without, EndAccess: true}},
		{"the founder", UserWrite{Kind: "admin_disable", User: org, FounderUserID: "gh_5", ByFounder: true}, owner, WrittenUser{Reason: "founder_protected"}},
		{"the operator's token", UserWrite{Kind: "admin_disable", User: User{UserID: "owner"}, ByFounder: true}, nil, WrittenUser{Reason: "founder_protected"}},

		{"promoted", UserWrite{Kind: "admin_role", User: User{Role: "owner", PromotedBy: "1"}}, &org, WrittenUser{User: with(*owner, func(u *User) { u.SessionEpoch = 3 })}},
		{"demoted", UserWrite{Kind: "demote_unapproved_owner", User: *owner}, owner, WrittenUser{User: with(org, func(u *User) { u.SessionEpoch = 3 })}},
		{"promoted, but disabled", UserWrite{Kind: "admin_role", User: User{Role: "owner"}}, off, WrittenUser{}},

		{"saved as it is", UserWrite{User: User{UserID: "gh_5", Role: "owner"}}, owner, WrittenUser{User: &User{
			UserID: "gh_5", GitHubID: "5", Role: "owner", PromotedBy: "1", SessionEpoch: 2, CreatedAt: 1}}},
		{"saving brings nobody back", UserWrite{User: org}, off, WrittenUser{}},
		{"unknown", UserWrite{Kind: "promote_all", User: login}, &org, WrittenUser{}},
	} {
		if got := tc.write.Apply(tc.stored, nil); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s:\n got %+v %+v\nwant %+v %+v", tc.name, got, got.User, tc.want, tc.want.User)
		}
	}
}

func TestRestoreFounder(t *testing.T) {
	write := UserWrite{Kind: "founder_heal", User: User{UserID: "gh_1", GitHubID: "1", GitHubLogin: "Ann", Role: "member", CreatedAt: 50, LastLoginAt: 50}}
	stored := User{UserID: "gh_1", GitHubID: "1", Role: "member", Disabled: true, SessionEpoch: 4, CreatedAt: 1}
	holders := []User{{UserID: "gh_8", GitHubID: "8", GitHubLogin: "ann", Role: "owner", PromotedBy: "owner"}, {UserID: "old", GitHubID: "1", GitHubLogin: "x", SealedToken: "s"}}
	got := write.Apply(&stored, holders)
	want := WrittenUser{
		User: &User{UserID: "gh_1", GitHubID: "1", GitHubLogin: "Ann", Role: "owner", PromotedBy: "1", SessionEpoch: 5, AdmittedVia: "owner", CreatedAt: 1, LastLoginAt: 50},
		Evicted: []User{
			{UserID: "gh_8", GitHubID: "8", GitHubLogin: "__evicted_gh_8", Role: "member", SessionEpoch: 2, Disabled: true},
			{UserID: "old", GitHubLogin: "__evicted_old", Role: "member", SessionEpoch: 2, Disabled: true},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v %+v\nwant %+v %+v", got, got.User, want, want.User)
	}
	stored.Disabled = false
	if again := write.Apply(&stored, nil); again.User.SessionEpoch != 4 {
		t.Errorf("the sessions of a founder who was not disabled stay open: %+v", again.User)
	}
}
