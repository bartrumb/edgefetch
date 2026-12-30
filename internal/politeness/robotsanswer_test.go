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

func TestRobotsRemainingMsAndCheckRobotsTxt(t *testing.T) {
	low := int64(400)
	if got := (RobotsAnswer{Status: 503, RemainingMs: &low}).Step(); !strings.HasPrefix(got.Refusal, "robots_unreachable: ") {
		t.Fatalf("low remainingMs must not retry: %+v", got)
	}
	high := int64(401)
	if got := (RobotsAnswer{Status: 503, RemainingMs: &high}).Step(); !got.Again {
		t.Fatalf("high remainingMs should retry: %+v", got)
	}
	v := CheckRobotsTxt("User-agent: *\nDisallow: /secret\nDisallow: /cut", "Bot", "/cut", "/cut", true)
	if !v.Allowed {
		t.Fatalf("truncated trailing partial line should be dropped: %+v", v)
	}
	v2 := CheckRobotsTxt("User-agent: *\nDisallow: /secret\n", "Bot", "/secret?a=1", "/secret", false)
	if v2.Allowed || v2.Reason != "robots.txt disallowed /secret" {
		t.Fatalf("disallowed=%+v", v2)
	}
	v3 := CheckRobotsTxt("User-agent: *\nContent-Signal: ai-input=no\n", "Bot", "/ok", "/ok", false)
	if v3.Allowed || !v3.AIInputBlocked || v3.Reason != "content-signal: ai-input=no in robots.txt" {
		t.Fatalf("ai-input=%+v", v3)
	}
}

func TestTrimToCompleteRobotsLines(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"User-agent: *\nDisallow: /cut", "User-agent: *\n"},
		{"User-agent: *\r\nDisallow: /a\r\nDisallow: /cut", "User-agent: *\r\nDisallow: /a\r\n"},
		{"User-agent: *\rDisallow: /cut", "User-agent: *\r"},
		{"User-agent: *\u0085Disallow: /cut", "User-agent: *\u0085"},
		{"User-agent: *\u2028Disallow: /cut", "User-agent: *\u2028"},
		{"User-agent: *\u2029Disallow: /cut", "User-agent: *\u2029"},
		{"Disallow: /no-newline", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := TrimToCompleteRobotsLines(tc.in); got != tc.want {
			t.Errorf("TrimToCompleteRobotsLines(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	// Truncated CRLF / Unicode separator line must drop the partial trailing directive.
	v := CheckRobotsTxt("User-agent: *\rDisallow: /secret\rDisallow: /cut", "Bot", "/cut", "/cut", true)
	if !v.Allowed {
		t.Fatalf("CR-delimited truncated partial line should be dropped: %+v", v)
	}
}

func TestRobotsStepUpgradeDowngradeAndLoop(t *testing.T) {
	const cur = "https://shop.example.com/robots.txt"
	// Same-host https -> http on default port upgrades to https.
	up := (RobotsAnswer{
		Status:  301,
		Current: cur,
		Next:    "http://shop.example.com:80/rules/robots.txt",
		Visited: []string{cur},
	}).Step()
	if !up.Ask || up.UpgradedNext != "https://shop.example.com/rules/robots.txt" {
		t.Fatalf("expected same-host upgrade to https, got %+v", up)
	}

	// Same-host https -> http looping back to an already-visited upgraded URL fails closed as downgrade.
	downgradeLoop := (RobotsAnswer{
		Status:  301,
		Current: cur,
		Next:    "http://shop.example.com/robots.txt",
		Visited: []string{cur},
	}).Step()
	if downgradeLoop.Refusal != "robots_unreachable: robots.txt redirect downgraded HTTPS to HTTP" {
		t.Fatalf("expected downgrade refusal, got %+v", downgradeLoop)
	}

	// Cross-host https -> http downgrade fails closed.
	crossDowngrade := (RobotsAnswer{
		Status:  302,
		Current: cur,
		Next:    "http://cdn.example.net/robots.txt",
		Visited: []string{cur},
	}).Step()
	if crossDowngrade.Refusal != "robots_unreachable: robots.txt redirect downgraded HTTPS to HTTP" {
		t.Fatalf("expected cross-host downgrade refusal, got %+v", crossDowngrade)
	}

	// Any redirect to an already-visited URL fails closed as a redirect loop.
	loop := (RobotsAnswer{
		Status:  302,
		Current: "https://shop.example.com/step2",
		Next:    cur,
		Visited: []string{cur, "https://shop.example.com/step2"},
	}).Step()
	if loop.Refusal != "robots_unreachable: robots.txt redirect loop" {
		t.Fatalf("expected redirect loop refusal, got %+v", loop)
	}
}
