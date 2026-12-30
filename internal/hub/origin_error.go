package hub

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/fetchtool"
)

// The answers for a scrape whose origin fetch failed:
//   - DNS failure: 422 dns_not_found (the caller's URL is unresolvable: a client-side problem, not a hub fault);
//   - SSRF block: 403 blocked;
//   - rate limit: 429;
//   - WAF challenge: 403, outcome challenge;
//   - body over the size cap (outcome too_large): 413, not retryable;
//   - anything else (404, 5xx, robots disallow, timeouts...): 422.
// Payment-required and Content-Signal refusals are answered earlier in ExecuteScrape.

const (
	originErrorDefaultProblem = "Origin scrape did not return HTTP 2xx"
	maxWAFScanBytes           = 2 << 20
)

var (
	reRobotsDisallowed = regexp.MustCompile(`(?i)robots\.txt disallowed`)
	reRobotsUnreach    = regexp.MustCompile(`(?i)^robots_unreachable\b`)
	rePyPIJSONPath     = regexp.MustCompile(`(?i)^/pypi/([^/]+)(?:/[^/]+)?/json/?$`)
	reGitHubTreePath   = regexp.MustCompile(`(?i)^/([^/]+)/([^/]+)/tree/([^/]+)(?:/(.+))?$`)
)

// originErrorResponse builds the answer for a fetch whose outcome is not ok. It returns the body and HTTP status.
func originErrorResponse(u string, res crawl.Result, rawBody string, now time.Time) (map[string]any, int) {
	outcome := string(res.Outcome)
	problem := res.Problem
	if problem == "" {
		problem = originErrorDefaultProblem
	}
	waf := res.WAF
	if waf == nil {
		waf = classify.ClassifyWAFAndChallengeFull(classify.WAFChallengeInput{
			Status: res.Status, Headers: res.ResponseHeaders, RawHTML: truncateUTF8(rawBody, maxWAFScanBytes),
		})
	}
	scrubbed := classify.ScrubResolverIP(problem)

	if waf == nil && classify.IsDNSNotFound(outcome, scrubbed) {
		return map[string]any{
			"ok": false, "url": u, "outcome": "dns_not_found", "error": "dns_not_found", "retryable": false,
			"status": http.StatusUnprocessableEntity, "message": classify.DNSNotFoundMessage, "problem": firstNonEmpty(scrubbed, classify.DNSNotFoundMessage),
		}, http.StatusUnprocessableEntity
	}
	if waf == nil && classify.IsNotPublicTarget(outcome, scrubbed) {
		status := res.Status
		if status == 0 {
			status = http.StatusForbidden
		}
		blocked := map[string]any{"reason": "ssrf", "retryable": false, "message": classify.SSRFBlockedMessage}
		if phase := firstNonEmpty(res.BlockedPhase, classify.SSRFPhase(problem, 0, false)); phase != "" {
			blocked["phase"] = phase
		}
		if cls := firstNonEmpty(res.BlockedAddressClass, classify.SSRFAddressClass(problem)); cls != "" {
			blocked["addressClass"] = cls
		}
		return map[string]any{
			"ok": false, "url": u, "outcome": "blocked", "error": "blocked", "retryable": false, "status": status,
			"message": classify.SSRFBlockedMessage,
			"blocked": blocked,
		}, http.StatusForbidden
	}

	effOutcome := outcome
	switch {
	case waf != nil:
		effOutcome = "challenge"
	case res.Status == http.StatusNotFound && (outcome == "gone" || outcome == "error"):
		effOutcome = "not_found"
	case effOutcome == "":
		effOutcome = "error"
	}
	effProblem := scrubbed
	if waf != nil {
		effProblem = waf.Summary
	}

	body := map[string]any{"ok": false, "url": u, "outcome": effOutcome, "status": res.Status, "problem": effProblem}
	if waf != nil {
		body["waf"] = waf
	}
	if reRobotsDisallowed.MatchString(effProblem) && !reRobotsUnreach.MatchString(effProblem) {
		if hint := robotsAlternativeHint(u); hint != "" {
			body["hint"] = hint
		}
	}
	if blocked := refinedBlockedInfo(u, effOutcome, effProblem, res, rawBody, now); blocked != nil {
		body["blocked"] = blocked
	}

	status := http.StatusUnprocessableEntity
	switch {
	case res.Status == http.StatusTooManyRequests:
		status = http.StatusTooManyRequests
	case effOutcome == "challenge":
		status = http.StatusForbidden
		body["retryable"] = false
	case effOutcome == string(classify.OutcomeTooLarge):
		status = http.StatusRequestEntityTooLarge
		body["retryable"] = false
	case waf == nil && effOutcome != "blocked" && (res.Status == http.StatusBadGateway || res.Status == http.StatusServiceUnavailable || res.Status == http.StatusGatewayTimeout):
		body["retryable"] = true
	}
	return body, status
}

// refinedBlockedInfo is the `blocked` detail: what blocked the fetch and what to try instead.
func refinedBlockedInfo(u, outcome, problem string, res crawl.Result, rawBody string, now time.Time) map[string]any {
	retryAfter := strings.TrimSpace(res.RetryAfter)
	if retryAfter == "" {
		retryAfter = strings.TrimSpace(lowerHeadersMap(res.ResponseHeaders)["retry-after"])
	}
	return fetchtool.BlockedInfo(u, outcome, problem, res.Status, retryAfter, res.PaymentHeaders, rawBody, now)
}

// robotsAlternativeHint suggests a robots-allowed page for hosts whose robots.txt blocks a commonly requested path.
func robotsAlternativeHint(u string) string {
	parsed, err := url.Parse(u)
	if err != nil {
		return ""
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "pypi.org":
		if m := rePyPIJSONPath.FindStringSubmatch(parsed.Path); m != nil && m[1] != "" {
			return "pypi.org disallows /pypi/*/json in robots.txt; scrape https://pypi.org/project/" + m[1] + "/ instead."
		}
	case "github.com":
		if m := reGitHubTreePath.FindStringSubmatch(parsed.Path); m != nil && m[1] != "" && m[2] != "" && m[3] != "" {
			sub := "README.md"
			if m[4] != "" {
				sub = strings.TrimRight(m[4], "/") + "/README.md"
			}
			return "github.com disallows /*/tree/ in robots.txt; use map on https://github.com/" + m[1] + "/" + m[2] +
				" or scrape https://github.com/" + m[1] + "/" + m[2] + "/blob/" + m[3] + "/" + sub + "."
		}
	}
	return ""
}

func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}
