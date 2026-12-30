package classify

import (
	"fmt"
	"strings"
	"testing"
)

func TestFetchErrors(t *testing.T) {
	for _, tc := range []struct {
		outcome, problem              string
		missing, downgrade, notPublic bool
	}{
		{"stop", "lookup dead.example on 127.0.0.11:53: no such host", true, false, false},
		{"dns_not_found", "", true, false, false},
		{"stop", "dial tcp: lookup dead.example: Name or service not known", true, false, false},
		{"blocked_ssrf", "", false, false, true},
		{"error", "dial tcp 169.254.169.254:80: non-public peer blocked", false, false, true},
		{"blocked_ssrf", "HTTPS-to-HTTP redirect downgrade is not permitted", false, true, false},
		{"stop", "HTTP 403", false, false, false},
		{"error", "i/o timeout", false, false, false},
	} {
		if got := IsDNSNotFound(tc.outcome, tc.problem); got != tc.missing {
			t.Errorf("IsDNSNotFound(%q, %q) = %v", tc.outcome, tc.problem, got)
		}
		if got := IsSchemeDowngrade(tc.outcome, tc.problem); got != tc.downgrade {
			t.Errorf("IsSchemeDowngrade(%q, %q) = %v", tc.outcome, tc.problem, got)
		}
		if got := IsNotPublicTarget(tc.outcome, tc.problem); got != tc.notPublic {
			t.Errorf("IsNotPublicTarget(%q, %q) = %v", tc.outcome, tc.problem, got)
		}
	}
}

func TestScrubResolverIP(t *testing.T) {
	for in, want := range map[string]string{
		`Get "https://dead.example/": dial tcp: lookup dead.example on 127.0.0.11:53: no such host`: `Get "https://dead.example/": dial tcp: lookup dead.example: no such host`,
		"lookup dead.example on [::1]:53: no such host":                                             "lookup dead.example: no such host",
		"HTTP 503": "HTTP 503",
		"":         "",
	} {
		if got := ScrubResolverIP(in); got != want {
			t.Errorf("ScrubResolverIP(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRefineBlockedInfoMap(t *testing.T) {
	refine := func(in RefineBlockedMapInput) map[string]any {
		in.NowMs = 1
		return RefineBlockedInfoMap(in)
	}
	for name, in := range map[string]RefineBlockedMapInput{
		"known host":   {URL: "https://x.icims.com/jobs", Outcome: "stop", Problem: "robots_unreachable: timeout", BaseBlocked: map[string]any{}},
		"not a URL":    {URL: "not-a-url", Outcome: "error", Problem: "robots.txt timed out"},
		"by outcome":   {URL: "https://r.example", Outcome: "robots_unreachable", Problem: "robots.txt timed out"},
		"by the error": {URL: "https://r.example", Outcome: "stop", Problem: "robots_unreachable: robots.txt returned HTTP 503"},
	} {
		if got := refine(in); got["reason"] != "robots_unreachable" {
			t.Errorf("%s: %v", name, got)
		}
	}
	if got := refine(RefineBlockedMapInput{URL: "https://x.example.com"}); got != nil {
		t.Errorf("nothing known: %v", got)
	}
	got := refine(RefineBlockedMapInput{URL: "https://careers.icims.com/jobs", BaseBlocked: map[string]any{"category": "aggregator", "suggestion": "go directly to the employer"}})
	if got["category"] != nil {
		t.Errorf("an employer's own job board is no aggregator: %v", got)
	}
	got = refine(RefineBlockedMapInput{URL: "https://sub.icims.com/j", BaseBlocked: map[string]any{"suggestion": "Clean suggestion"}})
	if got["suggestion"] != "Clean suggestion" {
		t.Errorf("suggestion lost: %v", got)
	}
	got = refine(RefineBlockedMapInput{URL: "https://r.example", Status: 429, Outcome: "challenge", BaseBlocked: map[string]any{"reason": "challenge"}})
	if got["reason"] != "challenge" {
		t.Errorf("a challenge is not a rate limit: %v", got)
	}
}

func TestRefineBlockedInfoMapKeepsWhatIsKnown(t *testing.T) {
	limited := func(retryAfter, suggestion string) map[string]any {
		return RefineBlockedInfoMap(RefineBlockedMapInput{
			URL: "https://r.example", Status: 429, RetryAfter: retryAfter, NowMs: 1, BaseBlocked: map[string]any{"suggestion": suggestion},
		})
	}
	if got := limited("12", "Wait a little"); fmt.Sprint(got["retryAfterMs"]) != "12000" || got["suggestion"] != "Wait a little" {
		t.Errorf("wait time: %v", got)
	}
	if got := limited("", "Site disallows this path in robots.txt"); !strings.Contains(fmt.Sprint(got["suggestion"]), "HTTP 429") {
		t.Errorf("robots.txt is not why: %v", got)
	}
	got := RefineBlockedInfoMap(RefineBlockedMapInput{
		URL: "https://careers.icims.com/jobs", NowMs: 1, BaseBlocked: map[string]any{"category": "aggregator", "suggestion": "Normal"},
	})
	if !strings.Contains(fmt.Sprint(got["suggestion"]), "iCIMS") {
		t.Errorf("job board: %v", got)
	}
	got = RefineBlockedInfoMap(RefineBlockedMapInput{URL: "https://r.example", Outcome: "error", Problem: "generic", NowMs: 1, BaseBlocked: map[string]any{"x": 1}})
	if fmt.Sprint(got["x"]) != "1" {
		t.Errorf("other fields: %v", got)
	}
}

func TestSSRFAddressClassCoversMetadataLocalhostAndHostnames(t *testing.T) {
	cases := []struct {
		msg, want string
	}{
		{"dial tcp 168.63.129.16:80: non-public peer blocked", "link_local"},
		{"dial tcp [fd00:ec2::254]:80: non-public peer blocked", "link_local"},
		{"dial tcp [64:ff9b::169.254.169.254]:80: non-public peer blocked", "link_local"},
		{"disallowed hostname: localhost", "loopback"},
		{"disallowed hostname: printer.local", "non_public"},
		{"multicast address blocked", "multicast"},
	}
	for _, tc := range cases {
		got := SSRFAddressClass(tc.msg)
		if got != tc.want {
			t.Errorf("SSRFAddressClass(%q) = %q, want %q", tc.msg, got, tc.want)
		}
		if strings.ContainsAny(got, "0123456789") {
			t.Errorf("SSRFAddressClass(%q) leaked digits: %q", tc.msg, got)
		}
	}
}
