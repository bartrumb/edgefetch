package hubrules

import (
	"fmt"
	"strings"
	"testing"
)

func TestCheckNodeToken(t *testing.T) {
	var full []string
	for i := range maxNodeTokens {
		full = append(full, fmt.Sprintf("site-%d", i))
	}
	for _, c := range []struct {
		typed  string
		sites  []string
		revoke bool
		want   string
	}{
		{" Home ", nil, false, "home false "},
		{"home", []string{"home"}, false, "home true "},
		{"home", []string{"home"}, true, "home true "},
		{"home", nil, true, "home false node_token_not_found"},
		{"", nil, false, " false invalid_site_id"},
		{"-home", nil, false, " false invalid_site_id"},
		{strings.Repeat("a", 33), nil, false, " false invalid_site_id"},
		{"home", full, false, "home false node_token_limit"},
		{"site-7", full, false, "site-7 true "},
	} {
		site, has, refusal := CheckNodeToken(c.typed, c.sites, c.revoke)
		code := ""
		if refusal != nil {
			code = refusal.Error
		}
		if got := fmt.Sprintf("%s %v %s", site, has, code); got != c.want {
			t.Errorf("%q, revoke %v: got %q, want %q", c.typed, c.revoke, got, c.want)
		}
	}
}

func TestReadBypassHosts(t *testing.T) {
	for body, want := range map[string]string{
		`{"hosts":["a.com","b.com"],"adminHosts":["c.com"]}`: "a.com,b.com",
		`{"adminHosts":["c.com"]}`:                           "c.com",
		`{"robots_bypass_hosts":[]}`:                         "",
		`{"hosts":null,"adminHosts":["c.com"]}`:              "refused",
		`{"hosts":"a.com"}`:                                  "refused",
		`{"hosts":["a.com",null]}`:                           "refused",
		`{"hosts":["a.com",5]}`:                              "refused",
		`{}`:                                                 "refused",
	} {
		hosts, refusal := ReadBypassHosts(fieldsOf(t, body))
		got := strings.Join(hosts, ",")
		if refusal != nil {
			got = "refused"
		}
		if got != want {
			t.Errorf("%s: got %q, want %q", body, got, want)
		}
	}
}

func TestShareOwner(t *testing.T) {
	for _, c := range []struct{ caller, role, named, want string }{
		{"gh_1", "member", "", "gh_1"},
		{"gh_1", "member", "gh_1", "gh_1"},
		{"gh_1", "member", "gh_2", "forbidden_role"},
		{"owner", "owner", "gh_2", "gh_2"},
		{"owner", "owner", "", "owner"},
	} {
		got, refusal := ShareOwner(c.caller, c.role, c.named)
		if refusal != nil {
			got = refusal.Error
		}
		if got != c.want {
			t.Errorf("%+v: got %s", c, got)
		}
	}
}

func TestTexts(t *testing.T) {
	got := Texts(fieldsOf(t, `{"a":" x ","b":5,"c":null}`), []string{"a", "b", "c", "d"})
	if fmt.Sprint(got) != "map[a:x b: c: d:]" {
		t.Errorf("got %v", got)
	}
}
