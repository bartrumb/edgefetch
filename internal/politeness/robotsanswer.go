package politeness

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

// maxRobotsRedirects is how many redirects of /robots.txt count (RFC 9309, 2.3.1.2).
const (
	maxRobotsRedirects  = 5
	minRetryRemainingMs = 400
)

var redirectStatuses = []int{301, 302, 303, 307, 308}

// RobotsUnreachable says why a status leaves the rules of a site unknown, so that nothing may be requested. It returns ""
// for an answer: the file, a redirect to it, or that there is none.
func RobotsUnreachable(status int) string {
	isAnswer := status >= 200 && status < 300 || status >= 400 && status < 500 && status != 429 || slices.Contains(redirectStatuses, status)
	if isAnswer {
		return ""
	}
	return fmt.Sprintf("robots_unreachable: /robots.txt returned HTTP %d (disallow assumed per RFC 9309)", status)
}

// RobotsAnswer is a response to a request for robots.txt, or with status 0 the address before the first request.
type RobotsAnswer struct {
	Status int `json:"status"`
	// Next is the address to ask, or where a redirect leads: "" when it leads nowhere.
	Next string `json:"next"`
	// Redirects and Retried say what was done so far.
	Redirects   int    `json:"redirects"`
	Retried     bool   `json:"retried"`
	RemainingMs *int64 `json:"remainingMs,omitempty"`
	SelfHost    string `json:"selfHost"`
}

// RobotsStep is what to do after it. One field is set.
type RobotsStep struct {
	// Ask is set to request the next address, and Again to request the same one once more.
	Ask   bool `json:"ask,omitempty"`
	Again bool `json:"again,omitempty"`
	// Read is set when the response has the rules, and Allowed when the site has none.
	Read    bool `json:"read,omitempty"`
	Allowed bool `json:"allowed,omitempty"`
	// Refusal says why nothing may be requested.
	Refusal string `json:"refusal,omitempty"`
}

// Step decides what to do after an answer. Only public https addresses are asked.
func (a RobotsAnswer) Step() RobotsStep {
	isRedirect := slices.Contains(redirectStatuses, a.Status)
	noRetry := a.Retried || (a.RemainingMs != nil && *a.RemainingMs <= minRetryRemainingMs)
	switch {
	case a.Status >= 502 && a.Status <= 504 && !noRetry:
		return RobotsStep{Again: true}
	case a.Status != 0 && RobotsUnreachable(a.Status) != "":
		return RobotsStep{Refusal: RobotsUnreachable(a.Status)}
	case a.Status >= 200 && a.Status < 300:
		return RobotsStep{Read: true}
	case a.Status != 0 && !isRedirect, isRedirect && a.Next == "":
		return RobotsStep{Allowed: true}
	}
	// Only where it leads matters, and a path may have escapes that Go does not take.
	scheme, rest, _ := strings.Cut(a.Next, "://")
	authority, _, _ := strings.Cut(strings.ReplaceAll(strings.ReplaceAll(rest, "?", "/"), "#", "/"), "/")
	u, err := url.Parse(scheme + "://" + authority)
	if err != nil {
		return RobotsStep{Refusal: "robots_unreachable: robots.txt disallowed redirect target"}
	}
	if reason, _ := publichost.CheckURL(u, a.SelfHost); reason != "" {
		return RobotsStep{Refusal: "robots_unreachable: robots.txt disallowed redirect target"}
	}
	if isRedirect && a.Redirects >= maxRobotsRedirects {
		return RobotsStep{Allowed: true}
	}
	return RobotsStep{Ask: true}
}

// RobotsCheckVerdict is the result of evaluating a robots.txt document for a user agent and path.
type RobotsCheckVerdict struct {
	Allowed        bool   `json:"allowed"`
	AIInputBlocked bool   `json:"aiInputBlocked"`
	Reason         string `json:"reason,omitempty"`
}

// CheckRobotsTxt evaluates robots.txt text (dropping any trailing partial line when truncated is true) and builds the
// caller-facing refusal reason when disallowed.
func CheckRobotsTxt(text, userAgent, path, pathname string, truncated bool) RobotsCheckVerdict {
	if truncated {
		if idx := strings.LastIndexByte(text, '\n'); idx >= 0 {
			text = text[:idx+1]
		} else {
			text = ""
		}
	}
	rules := ParseRobotsTxt(text, userAgent, time.Time{})
	allowed := rules.Allowed(path)
	aiBlocked := rules.ContentSignalBlocked()
	if allowed {
		return RobotsCheckVerdict{Allowed: true, AIInputBlocked: aiBlocked}
	}
	reason := "robots.txt disallowed " + pathname
	if aiBlocked {
		reason = "content-signal: ai-input=no in robots.txt"
	}
	return RobotsCheckVerdict{Allowed: false, AIInputBlocked: aiBlocked, Reason: reason}
}
