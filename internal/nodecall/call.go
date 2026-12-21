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

	maxCallSeconds = 365 * 24 * 3600
)

// EffectivePauseMs returns pauseMs clamped to [1, MaxPauseMs], or DefaultPauseMs when unset.
func EffectivePauseMs(pauseMs int) int64 {
	if pauseMs >= 1 {
		return int64(min(pauseMs, MaxPauseMs))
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
	if pause, _ := options["pauseMs"].(float64); pause >= 1 {
		call.PauseMs = int64(min(pause, MaxPauseMs))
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
