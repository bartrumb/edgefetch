// Package fetchtool holds what the fetch_url and fetch_batch tools decide: what a node is asked for, and how its raw
// results read for a client. Both hubs use it. They send the requests and keep the bodies themselves.
package fetchtool

import (
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

const (
	maxURLs    = 25
	maxSeconds = 60

	batchConcurrency  = 4
	minPauseMs        = 2000
	defaultNodeBytes  = 8 << 20
	maxNodeBytes      = 16 << 20
	minInlineChars    = 256
	batchInlineChars  = 3 << 10
	maxBatchInline    = 64 << 10
	defaultInlineSize = 64 << 10

	// How much of a page that failed a hub shows to Finish. The pages of a whole batch go into one call of the engine,
	// which takes 4 MiB.
	errorPageChars      = 64 << 10
	batchErrorPageChars = 16 << 10
)

// targets say where a call may run: on any crawler node, or on the one that site names.
var targets = []string{"auto", "agent"}

var reSite = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`) })

// place reads where to run a call.
func place(args map[string]any) (target, site, problem string) {
	given, ok := args["target"].(string)
	target = strings.ToLower(strings.TrimSpace(given))
	if !ok || target == "container" { // the name of a target that is gone
		target = targets[0]
	}
	if !slices.Contains(targets, target) {
		return "", "", fmt.Sprintf("Unsupported target '%s' (allowed: %s)", target, strings.Join(targets, ", "))
	}
	site = strings.ToLower(strings.TrimSpace(textOf(args["site"])))
	if site != "" && !reSite().MatchString(site) {
		return "", "", fmt.Sprintf("Invalid site ID '%s'", site)
	}
	return target, site, ""
}

// Call is one call of fetch_url, or of fetch_batch.
type Call struct {
	Batch    bool           `json:"batch"`
	Args     map[string]any `json:"args"`
	Caller   string         `json:"caller"`   // whose Wikipedia limit counts
	SelfHost string         `json:"selfHost"` // the hub's own host
	Private  bool           `json:"private"`  // the caller is not the owner

	// Allow replaces the rule that an address must be a public one, for a hub whose operator set another rule.
	Allow func(*url.URL) error `json:"-"`
}

// Request and Options are the parts of crawl.Request and crawl.Options that the tools set.
type Request struct {
	ID              string `json:"id"`
	URL             string `json:"url"`
	Kind            string `json:"kind"`
	KindAuto        bool   `json:"kindAuto,omitempty"`
	Accept          string `json:"accept,omitempty"`
	IfNoneMatch     string `json:"ifNoneMatch,omitempty"`
	IfModifiedSince string `json:"ifModifiedSince,omitempty"`
}

type Options struct {
	// IncludeBody is always true: a node stores only what it returns, and callers page through what is stored.
	IncludeBody   bool `json:"includeBody"`
	RespectRobots bool `json:"respectRobots"`
	Concurrency   int  `json:"concurrency,omitempty"`
	MaxBytes      int  `json:"maxBytes,omitempty"`
	PauseMs       *int `json:"pauseMs,omitempty"`
	PauseJitterMs *int `json:"pauseJitterMs,omitempty"`
}

// Plan is what to do for a call. With a Problem, the call is wrong and that text is the reply. With an Answer, nothing
// is left to fetch and that is the reply.
type Plan struct {
	Problem string         `json:"problem,omitempty"`
	Answer  map[string]any `json:"answer,omitempty"`
	IsError bool           `json:"isError,omitempty"` // of the Answer

	Target         string `json:"target"`
	Site           string `json:"site,omitempty"`
	ErrorPageChars int    `json:"errorPageChars"`

	Batch       bool           `json:"batch"`
	MaxSeconds  int            `json:"maxSeconds"`
	Requests    []Request      `json:"requests"`
	Options     Options        `json:"options"`
	IncludeBody bool           `json:"includeBody"` // show bodies in the reply
	InlineChars int            `json:"inlineChars"` // at most this much of each
	Notes       map[string]any `json:"notes"`       // for the reply
	Refused     []Refusal      `json:"refused"`     // results for the addresses that are not fetched
}

// Refusal is the result for an address that the hub refuses itself, and its place among the results.
type Refusal struct {
	Index  int            `json:"index"`
	Result map[string]any `json:"result"`
}

// NewPlan checks a call and decides what to ask a node for.
func NewPlan(c Call, now time.Time) Plan {
	target, site, problem := place(c.Args)
	if problem != "" {
		return Plan{Problem: problem}
	}
	entries := []any{c.Args["url"]}
	if c.Batch {
		entries, _ = c.Args["urls"].([]any)
		if len(entries) == 0 || len(entries) > maxURLs {
			return Plan{Problem: fmt.Sprintf("urls must contain 1 to %d HTTPS URLs", maxURLs)}
		}
	}
	etag, _ := c.Args["ifNoneMatch"].(string)
	since, _ := c.Args["ifModifiedSince"].(string)
	if strings.ContainsAny(etag+since, "\r\n\x00") {
		return Plan{Problem: "Invalid control characters in conditional header."}
	}
	pauseMs, notes := pacing(c.Args)
	p := Plan{
		Target: target, Site: site, ErrorPageChars: errorPageChars,
		Batch: c.Batch, MaxSeconds: maxSeconds, Requests: []Request{}, Refused: []Refusal{}, Notes: notes,
		Options: c.options(pauseMs), IncludeBody: !c.Batch, InlineChars: c.inlineChars(),
	}
	if c.Batch {
		p.ErrorPageChars = batchErrorPageChars
	}
	if include, ok := c.Args["includeBody"].(bool); ok {
		p.IncludeBody = include
	}
	for i, entry := range entries {
		request, refusal, problem := c.page(entry, now)
		if problem != "" {
			return Plan{Problem: problem}
		}
		id := "mcp-" + strconv.Itoa(i+1)
		if refusal == nil {
			request.ID = id
			p.Requests = append(p.Requests, request)
			continue
		}
		if !c.Batch {
			return Plan{Answer: refusal, IsError: true}
		}
		refusal["id"], refusal["url"] = id, textOf(address(entry))
		p.Refused = append(p.Refused, Refusal{i, refusal})
	}
	if len(p.Requests) == 0 {
		results := make([]map[string]any, len(p.Refused))
		for i, r := range p.Refused {
			results[i] = r.Result
		}
		p.Answer = map[string]any{
			"ok": true, "via": "policy", "httpStatus": 200, "results": results,
			"summary": map[string]any{"total": len(results), "byOutcome": refusedOutcomes(p.Refused)},
		}
		for k, v := range notes {
			p.Answer[k] = v
		}
		return p
	}
	if !c.Batch {
		p.Requests[0].IfNoneMatch, p.Requests[0].IfModifiedSince = etag, since
	}
	return p
}

// address is the URL of an entry, which is a string or an object with its own url, kind and accept.
func address(entry any) any {
	if options, ok := entry.(map[string]any); ok {
		return options["url"]
	}
	return entry
}

func textOf(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// page returns the request for one address, or the result that says why it is refused, or what is wrong with the call.
func (c Call) page(entry any, now time.Time) (request Request, refusal map[string]any, problem string) {
	kind, accept := c.Args["kind"], c.Args["accept"]
	if options, ok := entry.(map[string]any); ok {
		if callerinput.HasCookies(options) {
			return request, withStatus(callerinput.CookiesRefused(c.Private), 400), ""
		}
		if known(options["kind"]) {
			kind = options["kind"]
		}
		if options["accept"] != nil {
			accept = options["accept"]
		}
	}
	raw, _ := address(entry).(string)
	raw = strings.TrimSpace(raw)
	if reason, message := c.checkAddress(raw); reason != "" {
		httpStatus := 400
		if reason == publichost.NotPublic {
			httpStatus = 403
		}
		blocked := map[string]any{"phase": "target", "reason": reason, "retryable": false, "message": message}
		if reason == publichost.NotPublic {
			addrClass := ""
			if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
				addrClass = publichost.AddressClass(u.Hostname(), c.SelfHost)
			}
			if addrClass == "" {
				addrClass = classify.SSRFAddressClass(raw + " " + message)
			}
			if addrClass != "" {
				blocked["addressClass"] = addrClass
			}
		}
		return request, map[string]any{
			"ok": false, "status": 0, "httpStatus": httpStatus, "outcome": "blocked", "blockedReason": reason, "error": reason, "retryable": false,
			"message": message, "problem": message,
			"blocked": blocked,
		}, ""
	}
	request.URL = raw
	if known(kind) {
		request.Kind = kind.(string)
	} else {
		request.Kind, request.KindAuto = kindFor(raw), true
	}
	if request.Kind == "feed" {
		askedAccept, _ := accept.(string)
		if isXMLAccept(askedAccept) || (strings.TrimSpace(askedAccept) == "" && isXMLFeedURL(raw)) {
			request.Kind = "text"
		}
	}
	var ok bool
	if request.Accept, ok = acceptFor(request.Kind, raw, accept); !ok {
		return request, nil, "accept must be one of " + strings.Join(accepts, ", ")
	}
	if refusal = TakeArticle(raw, c.Caller, now); refusal != nil {
		return request, withStatus(refusal, 429), ""
	}
	return request, nil, ""
}

func withStatus(result map[string]any, status int) map[string]any {
	result["status"] = status
	return result
}

func known(kind any) bool {
	k, ok := kind.(string)
	return ok && slices.Contains(kinds, k)
}

func (c Call) checkAddress(raw string) (reason, message string) {
	if raw == "" {
		return publichost.Invalid, "url must be a non-empty https:// string"
	}
	u, err := url.Parse(raw)
	if err != nil {
		return publichost.Invalid, "invalid URL: " + raw
	}
	var refused error
	if c.Allow != nil && u.Host != "" && publichost.Canonical(u.Hostname()) != publichost.Canonical(c.SelfHost) {
		if refused = c.Allow(u); refused == nil {
			return "", ""
		}
	}
	if reason, message = publichost.CheckURL(u, c.SelfHost); reason == "" && refused != nil {
		return publichost.Invalid, refused.Error()
	}
	return reason, message
}

// pacing returns how long to wait between pages of one site, if the caller says, and notes about it for the reply.
func pacing(args map[string]any) (pauseMs *int, notes map[string]any) {
	asked, ok := number(args["pauseMs"])
	if !ok {
		return nil, map[string]any{}
	}
	asked = min(30_000, max(0, asked))
	used := max(minPauseMs, asked)
	notes = map[string]any{"effectivePauseMs": used}
	if used != asked {
		notes["politenessFloorNote"] = fmt.Sprintf("Requested pauseMs (%dms) was clamped to the per-host politeness floor "+
			"(%dms; edge nodes may also apply their configured site floor).", asked, used)
	}
	return &used, notes
}

func (c Call) options(pauseMs *int) Options {
	o := Options{IncludeBody: true, RespectRobots: c.Args["respectRobots"] != false && c.Args["robots"] != false, PauseMs: pauseMs}
	if c.Batch {
		o.Concurrency = batchConcurrency
	}
	// Only to raise the node's own limit: a small preview must not cut what is stored.
	maxN, hasMax := number(c.Args["maxBytes"])
	if !hasMax {
		maxN, hasMax = number(c.Args["maxChars"])
	}
	if hasMax && maxN > defaultNodeBytes {
		o.MaxBytes = min(maxNodeBytes, maxN)
	}
	if n, ok := number(c.Args["pauseJitterMs"]); ok {
		n = min(15_000, max(0, n))
		o.PauseJitterMs = &n
	}
	return o
}

func (c Call) inlineChars() int {
	allowLarge := c.Args["allowLarge"] == true
	name, fallback, most := "maxBytes", defaultInlineSize, maxNodeBytes
	if c.Batch {
		name, fallback, most = "previewBytes", batchInlineChars, maxBatchInline
	} else if allowLarge {
		fallback = maxNodeBytes
	}
	asked, ok := number(c.Args[name])
	if ok {
		asked = max(minInlineChars, asked)
	}
	if !c.Batch {
		if mc, okMC := number(c.Args["maxChars"]); okMC {
			mc = max(minInlineChars, mc)
			if !ok || mc < asked {
				asked, ok = mc, true
			}
		}
	}
	chars, _ := extract.ClampMCPInlineChars(asked, fallback, most, allowLarge)
	return chars
}

func number(v any) (int, bool) {
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return int(math.Floor(min(math.MaxInt32, max(math.MinInt32, f)))), true
}
