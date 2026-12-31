package politeness

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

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
	return fmt.Sprintf("robots_unreachable: /robots.txt returned HTTP %d", status)
}

// RobotsAnswer is a response to a request for robots.txt, or with status 0 the address before the first request.
type RobotsAnswer struct {
	Status int `json:"status"`
	// Current is the URL that produced this response, used to detect same-host HTTPS->HTTP upgrades.
	Current string `json:"current,omitempty"`
	// Next is the address to ask, or where a redirect leads: "" when it leads nowhere.
	Next string `json:"next"`
	// Visited lists URLs already requested in this redirect chain, used to detect loops.
	Visited []string `json:"visited,omitempty"`
	// Redirects and Retried say what was done so far.
	Redirects   int    `json:"redirects"`
	Retried     bool   `json:"retried"`
	RemainingMs *int64 `json:"remainingMs,omitempty"`
	SelfHost    string `json:"selfHost"`
}

// RobotsStep is what to do after it. One field is set (Ask may also carry UpgradedNext).
type RobotsStep struct {
	// Ask is set to request the next address, and Again to request the same one once more.
	Ask   bool `json:"ask,omitempty"`
	Again bool `json:"again,omitempty"`
	// UpgradedNext is set alongside Ask when a same-host HTTPS->HTTP redirect was upgraded back to HTTPS.
	UpgradedNext string `json:"upgradedNext,omitempty"`
	// Read is set when the response has the rules, and Allowed when the site has none.
	Read    bool `json:"read,omitempty"`
	Allowed bool `json:"allowed,omitempty"`
	// Refusal says why nothing may be requested.
	Refusal string `json:"refusal,omitempty"`
}

func parseURLAuthority(raw string) (*url.URL, string, bool) {
	scheme, rest, hasScheme := strings.Cut(raw, "://")
	if !hasScheme {
		return nil, "", false
	}
	sep := strings.IndexAny(rest, "/?#")
	authority, tail := rest, ""
	if sep >= 0 {
		authority, tail = rest[:sep], rest[sep:]
	}
	u, err := url.Parse(scheme + "://" + authority)
	if err != nil {
		return nil, "", false
	}
	return u, tail, true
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
	u, tail, ok := parseURLAuthority(a.Next)
	if !ok {
		return RobotsStep{Refusal: "robots_unreachable: robots.txt disallowed redirect target"}
	}
	effectiveNext := a.Next
	upgradedNext := ""
	if isRedirect && a.Current != "" {
		if curU, _, curOK := parseURLAuthority(a.Current); curOK && strings.EqualFold(curU.Scheme, "https") && strings.EqualFold(u.Scheme, "http") {
			sameHostDefaultPort := strings.EqualFold(curU.Hostname(), u.Hostname()) && u.User == nil &&
				(u.Port() == "" || u.Port() == "80") && (curU.Port() == "" || curU.Port() == "443")
			if sameHostDefaultPort {
				upgraded := "https://" + curU.Host + tail
				u.Scheme = "https"
				u.Host = curU.Host
				if reason, _ := publichost.CheckURL(u, a.SelfHost); reason != "" {
					return RobotsStep{Refusal: "robots_unreachable: robots.txt disallowed redirect target"}
				}
				if slices.Contains(a.Visited, upgraded) || upgraded == a.Current {
					return RobotsStep{Refusal: "robots_unreachable: robots.txt redirect downgraded HTTPS to HTTP"}
				}
				upgradedNext = upgraded
				effectiveNext = upgraded
			} else if u.User == nil && (u.Port() == "" || u.Port() == "80") {
				if reason, _ := publichost.Check(u.Hostname(), a.SelfHost); reason == "" {
					return RobotsStep{Refusal: "robots_unreachable: robots.txt redirect downgraded HTTPS to HTTP"}
				}
			}
		}
	}
	if reason, _ := publichost.CheckURL(u, a.SelfHost); reason != "" {
		return RobotsStep{Refusal: "robots_unreachable: robots.txt disallowed redirect target"}
	}
	if isRedirect && slices.Contains(a.Visited, effectiveNext) {
		return RobotsStep{Refusal: "robots_unreachable: robots.txt redirect loop"}
	}
	if isRedirect && a.Redirects >= maxRobotsRedirects {
		return RobotsStep{Allowed: true}
	}
	return RobotsStep{Ask: true, UpgradedNext: upgradedNext}
}

// TrimToCompleteRobotsLines keeps everything through the last ASCII or Unicode line terminator,
// dropping any trailing partial line and returning "" when no terminator is present.
func TrimToCompleteRobotsLines(s string) string {
	if idx := strings.LastIndexAny(s, "\r\n\u0085\u2028\u2029"); idx >= 0 {
		_, size := utf8.DecodeRuneInString(s[idx:])
		return s[:idx+size]
	}
	return ""
}

// RobotsCheckVerdict is the result of evaluating a robots.txt document for a user agent and path.
type RobotsCheckVerdict struct {
	Allowed        bool   `json:"allowed"`
	AIInputBlocked bool   `json:"aiInputBlocked"`
	Reason         string `json:"reason,omitempty"`
	CrawlDelayMs   int64  `json:"crawlDelayMs,omitempty"`
}

// CheckRobotsTxt evaluates robots.txt text (dropping any trailing partial line when truncated is true) and builds the
// caller-facing refusal reason when disallowed.
func CheckRobotsTxt(text, userAgent, path, pathname string, truncated bool) RobotsCheckVerdict {
	if truncated {
		text = TrimToCompleteRobotsLines(text)
	}
	rules := ParseRobotsTxt(text, userAgent, time.Time{})
	allowed := rules.Allowed(path)
	aiBlocked := rules.ContentSignalBlocked()
	delayMs := rules.CrawlDelay.Milliseconds()
	if allowed {
		return RobotsCheckVerdict{Allowed: true, AIInputBlocked: aiBlocked, CrawlDelayMs: delayMs}
	}
	reason := "robots.txt disallowed " + pathname
	if aiBlocked {
		reason = "content-signal: ai-input=no in robots.txt"
	}
	return RobotsCheckVerdict{Allowed: false, AIInputBlocked: aiBlocked, Reason: reason, CrawlDelayMs: delayMs}
}
