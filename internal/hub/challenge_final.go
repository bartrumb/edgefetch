package hub

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

// A bot challenge is final: it is reported to the caller and never retried on another node, peer hub, local crawler,
// browser or rendering service. These helpers apply that rule to fetch replies.

// markChallengeResults gives results the outcome `challenge` when their body is a challenge page. Nodes do this
// themselves; a node older than the hub may not know the page yet and report it as ok, stop or rate_limited.
func markChallengeResults(rep *crawl.FetchReply) {
	for i := range rep.Results {
		res := &rep.Results[i]
		switch res.Outcome {
		case classify.OutcomeOK, classify.OutcomeStop, classify.OutcomeRateLimited, classify.OutcomeError, classify.OutcomeSkip:
		default:
			continue
		}
		if res.Status == 0 {
			continue
		}
		waf := res.WAF
		if waf == nil {
			hdrs := make(http.Header, len(res.ResponseHeaders))
			for k, v := range res.ResponseHeaders {
				hdrs.Set(k, v)
			}
			body := decodeReplyBodyString(*res)
			if waf = classify.ClassifyWAF(res.Status, hdrs, []byte(body)); waf == nil {
				waf = classify.ClassifyWAFAndChallengeFull(classify.WAFChallengeInput{Status: res.Status, Headers: res.ResponseHeaders, RawHTML: truncateUTF8(body, maxWAFScanBytes)})
			}
		}
		if waf != nil {
			res.Outcome, res.Problem, res.WAF = classify.OutcomeChallenge, waf.Summary, waf
		}
	}
}

// replyMayMoveOn reports whether another executor may answer this reply's fetch: a result was stopped, rate limited
// or not tried, and none is a challenge.
func replyMayMoveOn(rep crawl.FetchReply) bool {
	move := false
	for _, r := range rep.Results {
		switch r.Outcome {
		case classify.OutcomeChallenge:
			return false
		case classify.OutcomeStop, classify.OutcomeRateLimited, classify.OutcomeNotTried:
			move = true
		}
	}
	return move
}

// sameSiteHost reports whether two URLs are on one host, ignoring a leading "www.". A challenge on a page's adapter
// endpoint also covers the page when both are on the same host, as a challenge stops the host within one node batch.
func sameSiteHost(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil {
		return false
	}
	ha := strings.TrimPrefix(strings.ToLower(ua.Hostname()), "www.")
	return ha != "" && ha == strings.TrimPrefix(strings.ToLower(ub.Hostname()), "www.")
}
