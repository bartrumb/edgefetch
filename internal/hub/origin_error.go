package hub

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

// The answers for a scrape whose origin fetch failed follow the Cloudflare hub's (hub/src/scrape.ts), which the hub
// parity test (cmd/edgefetch/hub_parity_test.go) holds the node to:
//   - DNS failure: 422 dns_not_found (the caller's URL is unresolvable: a client-side problem, not a hub fault);
//   - SSRF block: 403 blocked;
//   - rate limit: 429;
//   - WAF challenge: 403, outcome challenge;
//   - body over the size cap (outcome too_large): 413, not retryable;
//   - anything else (404, 5xx, robots disallow, timeouts...): 422.
// Payment-required and Content-Signal refusals are answered earlier in ExecuteScrape.

const (
	originErrorDefaultProblem = "Origin scrape did not return HTTP 2xx"
	dnsNotFoundMessage        = "Domain does not exist (DNS NXDOMAIN). Do not retry."
	ssrfBlockedMessage        = "Target or redirect resolved to a non-public/metadata IP address and was blocked."
	maxWAFScanBytes           = 2 << 20
)

var (
	reResolverOnIP     = regexp.MustCompile(`(?i)\s+on\s+(?:\[[0-9a-fA-F:.]+\]|(?:\d{1,3}\.){3}\d{1,3})(?::\d+)?\b`)
	reResolverIPPort   = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}:53:?\s*`)
	reMultiSpace       = regexp.MustCompile(`\s{2,}`)
	reDNSNotFound      = regexp.MustCompile(`(?i)\b(?:enotfound|nxdomain|dns_not_found|eai_noname)\b|no such host|name or service not known|nodename nor servname provided|domain does not exist`)
	reSSRFBlocked      = regexp.MustCompile(`(?i)\b(?:blocked_ssrf|ssrf)\b|non-public(?:\s+ip|\s+peer|\s+address)?|metadata\s+(?:ip|endpoint|address|service)|private\s+(?:ip|network|address)|loopback\s+(?:ip|address)|link-local\s+(?:ip|address)|disallowed_url|disallowed\s+redirect\s+target|forbidden\s+redirect\s+target|resolved\s+to\s+(?:a\s+)?(?:private|loopback|link-local|reserved|non-public|internal)`)
	reSchemeDowngrade  = regexp.MustCompile(`(?i)https-to-http\s+redirect\s+downgrade|scheme_downgrade|redirect\s+downgrade\s+to\s+cleartext\s+http`)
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
	scrubbed := scrubResolverIP(problem)

	if waf == nil && (strings.EqualFold(outcome, "dns_not_found") || reDNSNotFound.MatchString(scrubbed)) {
		return map[string]any{
			"ok": false, "url": u, "outcome": "dns_not_found", "error": "dns_not_found", "retryable": false,
			"status": http.StatusUnprocessableEntity, "message": dnsNotFoundMessage, "problem": firstNonEmpty(scrubbed, dnsNotFoundMessage),
		}, http.StatusUnprocessableEntity
	}
	if waf == nil && !isSchemeDowngrade(outcome, scrubbed) && (strings.EqualFold(outcome, "blocked_ssrf") || reSSRFBlocked.MatchString(scrubbed)) {
		status := res.Status
		if status == 0 {
			status = http.StatusForbidden
		}
		return map[string]any{
			"ok": false, "url": u, "outcome": "blocked", "error": "blocked", "retryable": false, "status": status,
			"message": ssrfBlockedMessage,
			"blocked": map[string]any{"reason": "ssrf", "retryable": false, "message": ssrfBlockedMessage},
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
	case effOutcome == string(classify.OutcomeTooLarge):
		status = http.StatusRequestEntityTooLarge
		body["retryable"] = false
	}
	return body, status
}

// refinedBlockedInfo is the `blocked` detail: what blocked the fetch and what to try instead.
func refinedBlockedInfo(u, outcome, problem string, res crawl.Result, rawBody string, now time.Time) map[string]any {
	var base map[string]any
	if b := jobs.BuildBlockedInfo(u, outcome, problem, res.Status, res.PaymentHeaders, rawBody); b != nil {
		if raw, err := json.Marshal(b); err == nil {
			_ = json.Unmarshal(raw, &base)
		}
	}
	retryAfter := strings.TrimSpace(res.RetryAfter)
	if retryAfter == "" {
		retryAfter = strings.TrimSpace(lowerHeadersMap(res.ResponseHeaders)["retry-after"])
	}
	return classify.RefineBlockedInfoMap(classify.RefineBlockedMapInput{
		URL: u, Outcome: outcome, Problem: problem, Status: res.Status, RetryAfter: retryAfterSeconds(retryAfter, now),
		BaseBlocked: base, NowMs: now.UnixMilli(),
	})
}

// retryAfterSeconds turns a Retry-After value (seconds or an HTTP date) into whole seconds from now.
func retryAfterSeconds(v string, now time.Time) string {
	if v == "" {
		return ""
	}
	if _, err := strconv.Atoi(v); err == nil {
		return v
	}
	if t, err := http.ParseTime(v); err == nil {
		secs := int64(t.Sub(now) / time.Second)
		if secs < 0 {
			secs = 0
		}
		return strconv.FormatInt(secs, 10)
	}
	return ""
}

func isSchemeDowngrade(outcome, problem string) bool {
	return strings.EqualFold(outcome, "scheme_downgrade") || reSchemeDowngrade.MatchString(problem)
}

// scrubResolverIP removes a DNS resolver's address (`on 127.0.0.11:53`) from an error message.
func scrubResolverIP(s string) string {
	if s == "" {
		return s
	}
	s = reResolverOnIP.ReplaceAllString(s, "")
	s = reResolverIPPort.ReplaceAllString(s, "")
	return strings.TrimSpace(reMultiSpace.ReplaceAllString(s, " "))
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
