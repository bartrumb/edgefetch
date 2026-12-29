// Package nodecall holds the rules for sending a fetch call to the nodes: what a call needs, which node gets which
// request, and what a node's reply means for the caller, the site and the next node. It keeps no state and does no I/O, so
// the Cloudflare hub uses it through WASM. The self-hosted hub shares its rules about jobs and nodes.
package nodecall

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/fleet"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

const (
	// MaxFrameBytes is the largest message a node accepts.
	MaxFrameBytes = 1 << 20
	// MaxCallBytes leaves room in that message for what goes with the call.
	MaxCallBytes = MaxFrameBytes - 8<<10

	// DefaultMaxSeconds is the time budget of a call when it does not specify one.
	DefaultMaxSeconds = 60
	// DefaultPauseMs is the minimum spacing between requests to one host when a call does not specify one.
	DefaultPauseMs = 1_000
	// MaxPauseMs caps the per-host pause duration.
	MaxPauseMs = 30_000
	// MaxRounds bounds how many node assignment rounds one call may run.
	MaxRounds = 4
	// MaxTurnsGivenBack bounds how many times a batch yields its host turn when its node became busy.
	MaxTurnsGivenBack = 3
	// MinJobTimeoutMs is the lower bound on per-attempt job timeouts.
	MinJobTimeoutMs = 5_000
	// MaxJobTimeoutMs is the upper bound on per-attempt job timeouts.
	MaxJobTimeoutMs = 300_000

	maxCallSeconds = 365 * 24 * 3600
)

// AttemptBudget computes the per-attempt maxSeconds and timeoutMs from the call's budget and remaining deadline.
func AttemptBudget(maxCallSeconds float64, remainingMs int64, overrideTimeoutMs *int64) (maxSeconds float64, timeoutMs int64) {
	remSec := max(1.0, math.Ceil(float64(remainingMs)/1000.0))
	maxSeconds = min(maxCallSeconds, remSec)
	if overrideTimeoutMs != nil {
		return maxSeconds, *overrideTimeoutMs
	}
	computed := int64(math.Round(maxSeconds*1000.0)) + 10_000
	timeoutMs = max(int64(MinJobTimeoutMs), min(int64(MaxJobTimeoutMs), computed))
	return maxSeconds, timeoutMs
}

// JobFailure maps a node reply failure reason to its HTTP status and error message.
func JobFailure(siteID, reason string, permanent bool) (status int, message string) {
	status = 502
	if reason == "too_large" {
		status = 413
	}
	if permanent {
		return status, fmt.Sprintf("agent %s reply failed permanently: %s", siteID, reason)
	}
	return status, fmt.Sprintf("agent %s reply failed: %s", siteID, reason)
}

// RoutedReplyInput describes the dispatch outcome to format into a RoutedFetch reply.
type RoutedReplyInput struct {
	OK            bool   `json:"ok"`
	SiteID        string `json:"siteId,omitempty"`
	Status        int    `json:"status,omitempty"`
	Error         string `json:"error,omitempty"`
	Message       string `json:"message,omitempty"`
	RetryAfterSec int    `json:"retryAfterSec,omitempty"`
}

// RoutedReplyOutput holds the HTTP status, JSON error body (on failure), via label, and Retry-After header.
type RoutedReplyOutput struct {
	Status     int    `json:"status"`
	Via        string `json:"via,omitempty"`
	BodyText   string `json:"bodyText,omitempty"`
	RetryAfter string `json:"retryAfter,omitempty"`
}

// FormatRoutedReply formats either the agent:<siteId> via label on success or the JSON error body and Retry-After on failure.
func FormatRoutedReply(in RoutedReplyInput) RoutedReplyOutput {
	if in.OK {
		return RoutedReplyOutput{Status: 200, Via: "agent:" + in.SiteID}
	}
	body, _ := json.Marshal(struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}{Error: in.Error, Message: in.Message})
	out := RoutedReplyOutput{Status: in.Status, BodyText: string(body)}
	if in.Status == 429 && in.RetryAfterSec > 0 {
		out.RetryAfter = strconv.Itoa(in.RetryAfterSec)
	}
	return out
}

// HasEligibleNode reports whether any connected node satisfies onlySite and needsBrowser.
func HasEligibleNode(nodes []fleet.Node, onlySite string, needsBrowser bool) bool {
	want := strings.ToLower(strings.TrimSpace(onlySite))
	for _, n := range nodes {
		if want != "" && strings.ToLower(strings.TrimSpace(n.SiteID)) != want {
			continue
		}
		if needsBrowser && !n.Can(fleet.BrowserCapability) {
			continue
		}
		return true
	}
	return false
}

// DistinctSites deduplicates site IDs preserving first-seen order and joins them with "+".
func DistinctSites(sites []string) string {
	seen := make(map[string]struct{}, len(sites))
	out := make([]string, 0, len(sites))
	for _, s := range sites {
		if s == "" {
			continue
		}
		if _, dup := seen[s]; !dup {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return strings.Join(out, "+")
}

// ValidRelayReplyStatus reports whether a decoded relay reply is a JSON object with a finite numeric status.
func ValidRelayReplyStatus(isObject bool, status any) bool {
	if !isObject {
		return false
	}
	n, ok := status.(float64)
	return ok && !math.IsNaN(n) && !math.IsInf(n, 0)
}

// EffectivePauseMs returns pauseMs clamped to [DefaultPauseMs, MaxPauseMs], or DefaultPauseMs when unset.
func EffectivePauseMs(pauseMs int) int64 {
	if pauseMs >= 1 {
		return int64(min(max(pauseMs, DefaultPauseMs), MaxPauseMs))
	}
	return DefaultPauseMs
}

// Request is what the rules need to know about one request of a call.
type Request struct {
	ID      string `json:"id,omitempty"`
	EmptyID bool   `json:"emptyId,omitempty"`
	URL     string `json:"url"`
	Host    string `json:"host,omitempty"`
	// NeedsBrowser is set when only a browser can do it, and MayRender also when a browser may turn out to be needed.
	NeedsBrowser bool `json:"needsBrowser,omitempty"`
	MayRender    bool `json:"mayRender,omitempty"`
	PDF          bool `json:"pdf,omitempty"`
	SiteDoc      bool `json:"siteDoc,omitempty"`
	// Session is the browser session it continues. A session lives on one node.
	Session string `json:"session,omitempty"`
}

// NewRequest describes a request. interacts is set when it has browser actions.
func NewRequest(id, rawURL, kind, renderMode string, interacts bool, session string) Request {
	r := Request{ID: id, URL: rawURL, Session: session, PDF: kind == string(classify.KindPDF)}
	if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
		r.Host = politeness.CanonicalHost(u.Hostname())
	}
	r.NeedsBrowser = kind == string(classify.KindRender) || interacts || strings.EqualFold(renderMode, "always")
	r.MayRender = r.NeedsBrowser || strings.EqualFold(renderMode, "auto")
	return r
}

// Shape describes the job that requests make together.
//
// Jobs for one site never overlap on a node. The crawler paces plain fetches per host however many jobs run, but a
// render gives its host token back before the page loads, so a second job could request the site during the render.
// "www." is ignored because the bare domain and www usually redirect to each other.
func Shape(requests []Request) fleet.Job {
	job := fleet.Job{Keys: []string{}}
	add := func(key string) {
		if !slices.Contains(job.Keys, key) {
			job.Keys = append(job.Keys, key)
		}
	}
	for _, r := range requests {
		if r.Host != "" {
			add("site:" + strings.TrimPrefix(r.Host, "www."))
		}
		if r.Session != "" {
			add("session:" + r.Session)
		}
		job.MayRender = job.MayRender || r.MayRender
	}
	return job
}

// Call is a fetch call as the rules see it.
type Call struct {
	Requests []Request `json:"requests"`
	// Hosts are the sites it asks for, each once.
	Hosts        []string `json:"hosts"`
	NeedsBrowser bool     `json:"needsBrowser"`
	MaxSeconds   float64  `json:"maxSeconds"`
	// PauseMs is the least time between two requests to one host.
	PauseMs int64 `json:"pauseMs"`
}

// Refusal says why a call cannot be sent.
type Refusal struct {
	Status  int    `json:"status"`
	Code    string `json:"code"`
	Message string `json:"message"`
	// RetryAfterSec is when asking again makes sense, or 0.
	RetryAfterSec int `json:"retryAfterSec,omitempty"`
}

func (r *Refusal) Error() string { return r.Message }

// Read reads the JSON body of a fetch call. Values of a wrong type count as absent; the node reports them.
func Read(body string) (Call, *Refusal) {
	if len(body) > MaxCallBytes {
		return Call{}, &Refusal{Status: 413, Code: "call_too_large", Message: fmt.Sprintf("call body exceeds %d UTF-8 bytes", MaxCallBytes)}
	}
	var raw map[string]any
	if json.Unmarshal([]byte(body), &raw) != nil {
		return Call{}, &Refusal{Status: 400, Code: "bad_json", Message: "invalid JSON body"}
	}
	requests, _ := raw["requests"].([]any)
	if len(requests) == 0 {
		return Call{}, &Refusal{Status: 400, Code: "bad_requests", Message: "requests must be a non-empty array"}
	}

	call := Call{Hosts: []string{}, MaxSeconds: DefaultMaxSeconds, PauseMs: DefaultPauseMs}
	if seconds, _ := raw["maxSeconds"].(float64); !math.IsNaN(seconds) && seconds > 0 {
		call.MaxSeconds = min(seconds, maxCallSeconds)
	}
	options, _ := raw["options"].(map[string]any)
	if pause, _ := options["pauseMs"].(float64); !math.IsNaN(pause) && pause >= 1 {
		call.PauseMs = EffectivePauseMs(int(min(pause, MaxPauseMs)))
	}
	for _, item := range requests {
		fields, _ := item.(map[string]any)
		text := func(key string) string { s, _ := fields[key].(string); return s }
		interact, _ := fields["interact"].(map[string]any)
		session, _ := interact["sessionId"].(string)
		r := NewRequest(text("id"), text("url"), text("kind"), text("renderMode"), fields["interact"] != nil, session)
		if s, ok := fields["id"].(string); ok && s == "" {
			r.EmptyID = true
		}
		r.SiteDoc = fields["siteDoc"] != nil && fields["siteDoc"] != false
		call.Requests = append(call.Requests, r)
		call.NeedsBrowser = call.NeedsBrowser || r.NeedsBrowser
		if r.Host != "" && !slices.Contains(call.Hosts, r.Host) {
			call.Hosts = append(call.Hosts, r.Host)
		}
	}
	return call, nil
}
