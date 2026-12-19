package politeness

import (
	"strings"
	"testing"
)

func TestRobotsStep(t *testing.T) {
	const site = "https://shop.example.com/robots.txt"
	for name, tc := range map[string]struct {
		answer RobotsAnswer
		want   RobotsStep
	}{
		"the first request":              {RobotsAnswer{Next: site}, RobotsStep{Ask: true}},
		"a file":                         {RobotsAnswer{Status: 200}, RobotsStep{Read: true}},
		"no file":                        {RobotsAnswer{Status: 404}, RobotsStep{Allowed: true}},
		"a file that is not public":      {RobotsAnswer{Status: 403}, RobotsStep{Allowed: true}},
		"a busy server":                  {RobotsAnswer{Status: 503}, RobotsStep{Again: true}},
		"a redirect":                     {RobotsAnswer{Status: 302, Next: site}, RobotsStep{Ask: true}},
		"a redirect to a bad escape":     {RobotsAnswer{Status: 302, Next: site + "?a=%zz"}, RobotsStep{Ask: true}},
		"a redirect to nowhere":          {RobotsAnswer{Status: 302}, RobotsStep{Allowed: true}},
		"a sixth redirect":               {RobotsAnswer{Status: 302, Next: site, Redirects: 5}, RobotsStep{Allowed: true}},
		"a sixth redirect, not followed": {RobotsAnswer{Status: 302, Next: "https://127.0.0.1/", Redirects: 5}, RobotsStep{Refusal: "redirect target"}},
	} {
		got := tc.answer.Step()
		if tc.want.Refusal != "" && strings.Contains(got.Refusal, tc.want.Refusal) {
			got.Refusal = tc.want.Refusal
		}
		if got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
	for _, status := range []int{304, 429, 500, 503} {
		if got := (RobotsAnswer{Status: status, Retried: true}).Step(); !strings.HasPrefix(got.Refusal, "robots_unreachable: ") {
			t.Errorf("%d: %+v", status, got)
		}
	}
	for _, target := range []string{"http://shop.example.com/", "https://127.0.0.1/", "https://shop.example.com:8443/", "https://u:p@shop.example.com/", "https://hub.example.net/", "https://[bad"} {
		if got := (RobotsAnswer{Status: 301, Next: target, SelfHost: "hub.example.net"}).Step(); got.Refusal == "" {
			t.Errorf("%s: %+v", target, got)
		}
	}
}
