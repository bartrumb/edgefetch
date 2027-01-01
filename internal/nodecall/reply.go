package nodecall

import (
	"encoding/json"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

const (
	// DefaultRateLimitWait is how long a host is left alone after a 429 without Retry-After.
	DefaultRateLimitWait = 15 * time.Second
	// NodeRateLimitCooldown is how much longer than that the node that got the 429 is kept away from the host.
	NodeRateLimitCooldown = 5 * time.Minute
	// MaxCooldown bounds both.
	MaxCooldown = time.Hour
	// maxRetryAfterMs caps parsed Retry-After durations so huge values never overflow int64 while still tripping OverBudget.
	maxRetryAfterMs = 24 * 60 * 60 * 1000
	// PinTTL is how long a host stays with one node after its last request.
	PinTTL = 30 * time.Minute

	// MaxReplyBodyBytes matches internal/classify/waf_page.go's HTML scan window.
	MaxReplyBodyBytes = 98_304
	// MaxReplyTextBytes caps individual strings projected into Judge.
	MaxReplyTextBytes = 16_384
	// MaxReplyHeaderBytes caps serialized headers per judged result.
	MaxReplyHeaderBytes = 32_768
	// MaxActions bounds browser action arrays in a node reply (browser.MaxInteractActions is 50).
	MaxActions = 256
)

var (
	addressFields = []string{"finalUrl", "beforeUrl", "afterUrl"}
	actionFields  = []string{"actionResults", "actions"}
	bodyStatuses  = []int{429}
)

// ReplyShape tells a caller outside Go which parts of a node's reply Judge reads, so huge page bodies stay out of WASM.
type ReplyShape struct {
	AddressFields     []string `json:"addressFields"`
	ActionFields      []string `json:"actionFields"`
	BodyStatuses      []int    `json:"bodyStatuses"`
	BodyBytes         int      `json:"bodyBytes"`
	TextBytes         int      `json:"textBytes"`
	HeaderBytes       int      `json:"headerBytes"`
	MaxActions        int      `json:"maxActions"`
	MaxFrameBytes     int      `json:"maxFrameBytes"`
	MaxCallBytes      int      `json:"maxCallBytes"`
	MaxRounds         int      `json:"maxRounds"`
	MaxTurnsGivenBack int      `json:"maxTurnsGivenBack"`
}

// ShapeOfReply returns the exact field names and byte bounds Judge inspects.
func ShapeOfReply() ReplyShape {
	return ReplyShape{
		AddressFields:     slices.Clone(addressFields),
		ActionFields:      slices.Clone(actionFields),
		BodyStatuses:      slices.Clone(bodyStatuses),
		BodyBytes:         MaxReplyBodyBytes,
		TextBytes:         MaxReplyTextBytes,
		HeaderBytes:       MaxReplyHeaderBytes,
		MaxActions:        MaxActions,
		MaxFrameBytes:     MaxFrameBytes,
		MaxCallBytes:      MaxCallBytes,
		MaxRounds:         MaxRounds,
		MaxTurnsGivenBack: MaxTurnsGivenBack,
	}
}

// Reply is a node's reply, with what the hub knows about the job.
type Reply struct {
	// Requests are the job's requests, in the order of the results.
	Requests []Request `json:"requests"`
	// Blobs and Sets are what the node uploaded during the job. Nothing else may be named in a result.
	Blobs []string                   `json:"blobs"`
	Sets  map[string]json.RawMessage `json:"sets"`
	// Private marks stored sets as the caller's own.
	Private bool `json:"private"`
	// SelfHost is the hub's own host name.
	SelfHost string `json:"selfHost"`
	// Health is what is known about the hosts, by host.
	Health map[string]HostHealth `json:"health"`
	Limits
}

// Limits is what a call has left.
type Limits struct {
	Now        int64 `json:"now"`
	DeadlineAt int64 `json:"deadlineAt"`
	PauseMs    int64 `json:"pauseMs"`
	// OnlyThisNode is set when the caller asked for this node.
	OnlyThisNode bool `json:"onlyThisNode"`
}

// Change is a value to replace in a result. Without a value, the field goes.
type Change struct {
	Path  []any           `json:"path"`
	Value json.RawMessage `json:"value,omitempty"`
}

// Verdict is what a result means for what happens next.
type Verdict struct {
	// TryAnother is set when another node should try the request.
	TryAnother bool `json:"tryAnother,omitempty"`
	// OverBudget is set when the site asks for more patience than the call has left.
	OverBudget bool `json:"overBudget,omitempty"`
	// HostWaitMs is how long nobody should ask the host again.
	HostWaitMs int64 `json:"hostWaitMs,omitempty"`
	// CoolNodeMs is how long this node, and others with its address, should leave the host alone.
	CoolNodeMs int64 `json:"coolNodeMs,omitempty"`
	// Unpin is set when the host should no longer stay with this node.
	Unpin bool `json:"unpin,omitempty"`
}

// Judged is a checked result.
type Judged struct {
	Changes []Change `json:"changes"`
	Verdict
}

// Judgement is a checked reply.
type Judgement struct {
	Results []Judged              `json:"results"`
	Health  map[string]HostHealth `json:"health"`
}

func siteKey(host string) string { return strings.TrimPrefix(host, "www.") }

// Judge checks the results of a reply. The pages themselves are not needed; a 429 has the start of its body in bodyStart.
func Judge(reply Reply, results []map[string]any) Judgement {
	out := Judgement{Results: make([]Judged, len(results)), Health: map[string]HostHealth{}}
	challenged := map[string]bool{}
	for i, result := range results {
		var request Request
		if i < len(reply.Requests) {
			request = reply.Requests[i]
		}
		judged := Judged{Changes: reply.corrections(request, result)}
		answer := readAnswer(result, reply.Now)
		if answer.challenge && request.Host != "" {
			challenged[siteKey(request.Host)] = true
		}
		pause := reply.PauseMs
		if host := request.Host; host != "" {
			health, seen := out.Health[host]
			if !seen {
				health = reply.Health[host]
				health.Host = host
			}
			health = health.After(answer.Outcome)
			out.Health[host] = health
			pause = max(pause, health.PauseMs)
		}
		judged.Verdict = answer.verdict(request, reply.Limits)
		judged.HostWaitMs = max(judged.HostWaitMs, pause)
		out.Results[i] = judged
	}
	for i, result := range results {
		var host string
		if i < len(reply.Requests) {
			host = reply.Requests[i].Host
		}
		if host != "" && challenged[siteKey(host)] {
			out.Results[i].TryAnother = false
			continue
		}
		if result["outcome"] != string(classify.OutcomeNotTried) || host == "" {
			continue
		}
		// Inherit only when the most recent earlier request that actually ran on this host triggered a node cooldown.
		for j := min(i, len(reply.Requests)) - 1; j >= 0; j-- {
			if reply.Requests[j].Host != host || results[j]["outcome"] == string(classify.OutcomeNotTried) {
				continue
			}
			if out.Results[j].CoolNodeMs > 0 {
				out.Results[i].Verdict = out.Results[j].Verdict
			}
			break
		}
	}
	return out
}

// answer is what a site, or the node on the way to it, said.
type answer struct {
	Outcome
	problem   string
	retry     bool // it said how long to wait
	challenge bool
}

func readAnswer(result map[string]any, now int64) answer {
	text := func(from map[string]any, key string) string { s, _ := from[key].(string); return s }
	object := func(key string) map[string]any { m, _ := result[key].(map[string]any); return m }
	status, _ := result["status"].(float64)
	a := answer{problem: text(result, "problem")}
	a.Status, a.Outcome.Outcome, a.Now = int(status), text(result, "outcome"), now
	if a.Outcome.Outcome == "" {
		a.Outcome.Outcome = string(classify.OutcomeError)
	}
	a.WAFVendor = text(object("waf"), "vendor")
	if ms, ok := object("timing")["ttfbMs"].(float64); ok {
		a.TTFBMs = &ms
	}
	if wait, ok := politeness.RetryAfter(text(result, "retryAfter"), time.UnixMilli(now)); ok {
		a.RetryAfterMs, a.retry = min(max(0, wait.Milliseconds()), maxRetryAfterMs), true
	} else if ms, ok := result["retryAfterMs"].(float64); ok && !math.IsNaN(ms) && ms >= 1 { // what is left of an earlier one
		if ms >= float64(maxRetryAfterMs) {
			a.RetryAfterMs = maxRetryAfterMs
		} else {
			a.RetryAfterMs = int64(math.Ceil(ms))
		}
		a.retry = true
	}
	a.challenge = a.Outcome.Outcome == string(classify.OutcomeChallenge) || object("waf") != nil
	if slices.Contains(bodyStatuses, a.Status) && !a.challenge {
		// A node older than the hub may not know the challenge page.
		page := classify.WAFChallengeInput{Status: a.Status, Headers: map[string]string{}}
		for name, value := range object("headers") {
			if s, ok := value.(string); ok {
				page.Headers[name] = s
			}
		}
		if text(result, "bodyEncoding") != "base64" {
			page.RawHTML = text(result, "bodyStart")
		}
		a.challenge = classify.ClassifyWAFAndChallengeFull(page) != nil
	}
	return a
}

func (a answer) verdict(request Request, limits Limits) Verdict {
	left := limits.DeadlineAt - limits.Now
	if slices.Contains(bodyStatuses, a.Status) && !a.challenge {
		wait := DefaultRateLimitWait.Milliseconds()
		if a.retry {
			wait = a.RetryAfterMs
		}
		v := Verdict{
			Unpin:      true,
			HostWaitMs: min(wait, MaxCooldown.Milliseconds()),
			CoolNodeMs: min(wait+NodeRateLimitCooldown.Milliseconds(), MaxCooldown.Milliseconds()),
		}
		if !limits.OnlyThisNode {
			// Another node only tries when the call can wait as long as the site asked.
			v.TryAnother, v.OverBudget = wait <= left, wait > left
		}
		return v
	}
	if !a.isNodeFailure(request) {
		return Verdict{}
	}
	return Verdict{Unpin: true, TryAnother: !limits.OnlyThisNode && limits.PauseMs <= left}
}

// sameOnEveryNode finds errors that any node would give: a rule of the site, an invalid request (also one that the
// node refused to run: crawl.ValidateCallWithBypassHosts), or an action that does not fit the page. An address that a
// node refuses (bad_url) is not among them: each node has its own allowed_hosts.
var sameOnEveryNode = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(?i)^(?:bad_requests|bad_kind|robots_required):|robots\.txt|interact action \d+|selector_not_found|\bselector\b[\s\S]{0,120}\bnot found\b|invalid_|validation|unsupported protocol|refusing connection to non-public ip`)
})

// isNodeFailure reports that the node got no answer from the site and another node might. A browser session lives on one
// node only.
func (a answer) isNodeFailure(request Request) bool {
	return a.Status == 0 && a.Outcome.Outcome == string(classify.OutcomeError) && request.Session == "" &&
		!sameOnEveryNode().MatchString(a.problem) && !IsSourceTimeout(request.ID, a.problem)
}

var timeoutWords = []string{"context deadline exceeded", "client.timeout", "timeout awaiting response headers",
	"context canceled"} // Nodes up to 2.8.63 report their own timer on a site feed like this.

// IsSourceTimeout reports that an adapter's source (a request with the ID "twin-…", "ats-…", "source-…", or "github-…")
// timed out at the site. Another node would wait for the same slow site, and the scrape reads the page itself instead.
func IsSourceTimeout(id, problem string) bool {
	if !strings.HasPrefix(id, "twin-") && !strings.HasPrefix(id, "ats-") &&
		!strings.HasPrefix(id, "source-") && !strings.HasPrefix(id, "github-") {
		return false
	}
	problem = strings.ToLower(problem)
	for _, words := range timeoutWords {
		if strings.Contains(problem, words) {
			return true
		}
	}
	return false
}

// corrections returns what to change in a result before anyone sees it. ID and URL are those of the request, every
// address must be public, and only what the node uploaded during this job may be named.
func (reply Reply) corrections(request Request, result map[string]any) []Change {
	changes := []Change{{Path: []any{"url"}, Value: quote(request.URL)}}
	if request.ID != "" || request.EmptyID {
		changes = append(changes, Change{Path: []any{"id"}, Value: quote(request.ID)})
	}
	addresses := func(from map[string]any, path ...any) {
		for _, field := range addressFields {
			raw, present := from[field]
			if !present {
				continue
			}
			address, ok := raw.(string)
			clean, valid := "", false
			if ok {
				clean, valid = reply.cleanPublic(address)
			}
			if !valid {
				changes = append(changes, Change{Path: append(append([]any{}, path...), field)})
			} else if clean != address {
				changes = append(changes, Change{Path: append(append([]any{}, path...), field), Value: quote(clean)})
			}
		}
	}
	actions := func(from map[string]any, field string, path ...any) {
		list, _ := from[field].([]any)
		if len(list) > MaxActions {
			changes = append(changes, Change{Path: append(append([]any{}, path...), field)})
			return
		}
		for i, item := range list {
			if action, ok := item.(map[string]any); ok {
				addresses(action, append(append([]any{}, path...), field, i)...)
			}
		}
	}
	addresses(result)
	for _, field := range actionFields {
		actions(result, field)
	}
	if interact, ok := result["interact"].(map[string]any); ok {
		actions(interact, "actionResults", "interact")
	}

	if ref, present := result["artifact"]; present {
		artifact, _ := ref.(map[string]any)
		blob, _ := artifact["blobSha256"].(string)
		trimmed := strings.TrimSpace(blob)
		if !containsFold(reply.Blobs, trimmed) {
			changes = append(changes, Change{Path: []any{"artifact"}})
		} else if trimmed != blob {
			changes = append(changes, Change{Path: []any{"artifact", "blobSha256"}, Value: quote(trimmed)})
		}
	}
	if ref, present := result["artifactSet"]; present {
		set, _ := ref.(map[string]any)
		id, _ := set["id"].(string)
		// Described by what the hub itself read from the index; without that, the field goes.
		changes = append(changes, Change{Path: []any{"artifactSet"}, Value: reply.Sets[id]})
		if reply.Private && reply.Sets[id] != nil {
			changes = append(changes, Change{Path: []any{"artifactSet", "visibility"}, Value: quote("private")})
		}
	}
	return changes
}

func (reply Reply) cleanPublic(address string) (string, bool) {
	trimmed := strings.TrimSpace(address)
	u, err := url.Parse(trimmed)
	if err != nil || trimmed == "" {
		return "", false
	}
	if reason, _ := publichost.CheckURL(u, reply.SelfHost); reason != "" {
		return "", false
	}
	u.Scheme = strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		u.Host = host + ":" + port
	} else {
		u.Host = host
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String(), true
}

func containsFold(list []string, value string) bool {
	for _, item := range list {
		if value != "" && strings.EqualFold(item, value) {
			return true
		}
	}
	return false
}

func quote(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}
