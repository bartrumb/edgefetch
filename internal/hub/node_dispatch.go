package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/fleet"
	"github.com/bartrumb/edgefetch/v2/internal/nodecall"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/ws"
)

// nodeDispatch answers one fetch call with the connected nodes, peer hubs or the hub's own crawler. Assignment and reply
// verdicts come from internal/nodecall, as on the Cloudflare hub.
type nodeDispatch struct {
	s        *Server
	ctx      context.Context
	call     crawl.FetchCall
	requests []nodecall.Request
	site     string // the node the caller asked for
	trace    map[string]string
	usePeers bool
	started  time.Time
	deadline time.Time

	tried             [][]string // per request: node site IDs that must not get it again
	askedNodes        bool
	hasNodes          bool
	problem           string // why the last node gave no answer
	canceled          bool
	busyTimedOut      bool
	allCooling        bool
	coolingUntil      time.Time
	overBudgetWait    time.Duration
	overBudgetCooling bool
	// pending are the requests that somebody else may still answer.
	pending []int
	// notBefore is when each host of the pending requests may be asked again.
	notBefore map[string]time.Time
	// results, by and answered track every request in call order as batches finish.
	results  []crawl.Result
	by       []string
	answered []bool
	whole    *crawl.FetchReply // the last reply, if it answers every request in one shot
}

type claimedBatch struct {
	sess  *agentSession
	slot  *agent.JobShape
	batch nodecall.Batch
}

type roundPlan struct {
	claimed           []claimedBatch
	hasNodes          bool
	anyBusy           bool
	allCooling        bool
	coolingUntil      time.Time
	waitUntil         time.Time
	overBudgetWait    time.Duration
	overBudgetCooling bool
}

func newNodeDispatch(ctx context.Context, s *Server, call crawl.FetchCall, site string, trace map[string]string, usePeers bool) *nodeDispatch {
	call.Options.PauseMs = int(nodecall.EffectivePauseMs(call.Options.PauseMs))
	now := s.clock()
	seconds := call.MaxSeconds
	if seconds <= 0 {
		seconds = nodecall.DefaultMaxSeconds
	}
	d := &nodeDispatch{
		s: s, ctx: ctx, call: call, site: site, trace: trace, usePeers: usePeers, started: now,
		deadline:  now.Add(time.Duration(seconds) * time.Second),
		tried:     make([][]string, len(call.Requests)),
		notBefore: map[string]time.Time{},
		requests:  agent.RequestsOf(call),
	}
	for i := range call.Requests {
		d.pending = append(d.pending, i)
	}
	return d
}

func (d *nodeDispatch) run(target string, hdr http.Header) (crawl.FetchReply, string, int, error) {
	if target == "auto" || target == "agent" {
		d.askNodes(target == "agent" || d.s.cfg.FallbackCrawler == nil)
		if target == "agent" && !d.allAnswered() {
			return d.noNode()
		}
	}
	local := d.s.cfg.FallbackCrawler
	if d.allAnswered() || local == nil {
		d.askPeers()
	}
	if !d.allAnswered() && local == nil {
		return d.noNode()
	}
	if !d.allAnswered() {
		indices := d.unanswered()
		if until, _ := d.waitForLocalHosts(indices); !until.IsZero() {
			if d.canceled {
				refusal := (nodecall.Unanswered{Reason: nodecall.Busy, Site: d.site, NeedsBrowser: d.needsBrowser()}).Refusal()
				return crawl.FetchReply{}, "hub", refusal.Status, refusal
			}
			now := d.s.clock()
			rateLimited := false
			d.s.mu.Lock()
			for _, idx := range indices {
				if idx >= 0 && idx < len(d.requests) {
					if h := d.requests[idx].Host; h != "" && now.Before(d.s.hostWaits[h]) && !d.s.isPoliteOnlyWaitLocked(h) {
						rateLimited = true
						break
					}
				}
			}
			d.s.mu.Unlock()
			if !rateLimited {
				refusal := (nodecall.Unanswered{Reason: nodecall.TimedOut, Problem: "host politeness pause exceeds remaining request budget"}).Refusal()
				return crawl.FetchReply{}, "hub", refusal.Status, refusal
			}
			refusal := (nodecall.Unanswered{Reason: nodecall.Cooling, WaitMs: max(int64(1), until.Sub(now).Milliseconds())}).Refusal()
			return crawl.FetchReply{}, "hub", refusal.Status, refusal
		}
		ctx := d.ctx
		if owner := d.s.setOwnerFor(ctx, d.call); owner != "" {
			ctx = crawl.WithSetStore(ctx, localSetStore{store: d.s.store, ownerID: owner})
		}
		localCall := d.partFor(indices)
		localCall.Options.PauseMs = int(nodecall.EffectivePauseMs(localCall.Options.PauseMs))
		reply := crawl.ExecuteCallWithTrace(ctx, local, localCall, hdr, crawl.CallLogger(d.s.log, hdr), nil)
		judged, retry := d.takeBatch(indices, reply, nil, "local-hub")
		d.s.rememberVerdicts(nil, d.requests, indices, reply.Results, judged)
		ran := make(map[int]bool, len(indices))
		for _, idx := range indices {
			ran[idx] = true
		}
		merged := slices.Clone(retry)
		for _, idx := range d.pending {
			if !ran[idx] && !slices.Contains(merged, idx) {
				merged = append(merged, idx)
			}
		}
		slices.Sort(merged)
		d.pending = merged
		d.askPeers()
	}
	return d.reply(), d.via(), http.StatusOK, nil
}

func retryAfterSeconds(err error) int {
	if refused := (*nodecall.Refusal)(nil); errors.As(err, &refused) && refused.RetryAfterSec > 0 {
		return refused.RetryAfterSec
	}
	return 0
}

func wholeSeconds(wait time.Duration) int {
	if wait <= 0 {
		return 0
	}
	return max(1, int((wait+time.Second-1)/time.Second))
}

// noNode says why no node answered.
func (d *nodeDispatch) noNode() (crawl.FetchReply, string, int, error) {
	why := nodecall.Unanswered{Reason: nodecall.NoNodes, Site: d.site, NeedsBrowser: d.needsBrowser(), Problem: d.problem}
	if d.anyUnansweredTried() {
		why.Reason = nodecall.Failed
	} else if d.canceled {
		why.Reason = nodecall.Busy
	} else if d.askedNodes {
		var wait time.Duration
		if !d.busyTimedOut && d.site == "" {
			if d.allCooling {
				if w := d.coolingUntil.Sub(d.s.clock()); w > wait {
					wait = w
				}
			}
			if d.overBudgetWait > wait && d.overBudgetCooling {
				wait = d.overBudgetWait
			}
		}
		if wait > 0 && d.site == "" {
			why.Reason, why.WaitMs = nodecall.Cooling, max(int64(1), wait.Milliseconds())
		} else if d.overBudgetWait > 0 && !d.allCooling && !d.overBudgetCooling && d.site == "" {
			why.Reason = nodecall.TimedOut
			why.Problem = "host politeness pause exceeds remaining request budget"
		} else if d.busyTimedOut || d.hasNodes {
			why.Reason = nodecall.Busy
		}
	}
	refusal := why.Refusal()
	return crawl.FetchReply{}, "hub", refusal.Status, refusal
}

// dispatchErrorBody answers a call that DispatchOrFallback could not serve.
func dispatchErrorBody(err error) map[string]string {
	code := "hub_unavailable"
	if refusal := (*nodecall.Refusal)(nil); errors.As(err, &refusal) {
		code = refusal.Code
	}
	return map[string]string{"error": code, "message": err.Error()}
}

// askNodes assigns pending requests via nodecall.Assign and dispatches claimed batches concurrently.
func (d *nodeDispatch) askNodes(waitWhenBusy bool) {
	d.askedNodes = true
	var effectiveNow time.Time
	rounds := 0
	for rounds < nodecall.MaxRounds && len(d.pending) > 0 {
		plan := d.s.assignRound(d.requests, d.pending, d.tried, d.site, d.deadline, d.notBefore, effectiveNow, d.call.Options.PauseMs)
		d.hasNodes = d.hasNodes || plan.hasNodes
		if len(plan.claimed) == 0 {
			if !plan.waitUntil.IsZero() {
				if !d.sleepHostWait(plan.waitUntil, &effectiveNow) {
					return
				}
				continue
			}
			if plan.overBudgetWait > 0 {
				d.overBudgetWait = plan.overBudgetWait
				d.overBudgetCooling = d.overBudgetCooling || plan.overBudgetCooling
			}
			if plan.allCooling {
				d.allCooling = true
				d.coolingUntil = plan.coolingUntil
			}
			if plan.anyBusy && !d.anyUnansweredTried() && waitWhenBusy {
				plan = d.waitForIdleRound(effectiveNow)
				if len(plan.claimed) == 0 && !plan.waitUntil.IsZero() {
					if !d.sleepHostWait(plan.waitUntil, &effectiveNow) {
						return
					}
					continue
				}
			}
			if len(plan.claimed) == 0 {
				return
			}
		}

		rounds++
		type batchOutcome struct {
			cb       claimedBatch
			reply    crawl.FetchReply
			rawRetry []int64
			err      error
		}
		outcomes := make([]batchOutcome, len(plan.claimed))
		for _, cb := range plan.claimed {
			for _, idx := range cb.batch.Requests {
				d.markTried(idx, cb.sess.siteID)
			}
		}
		var wg sync.WaitGroup
		for k, cb := range plan.claimed {
			wg.Add(1)
			go func(k int, cb claimedBatch) {
				defer wg.Done()
				reply, rawRetry, err := d.s.dispatchToSessionRaw(d.ctx, cb.sess, cb.slot, d.partFor(cb.batch.Requests), d.trace)
				outcomes[k] = batchOutcome{cb: cb, reply: reply, rawRetry: rawRetry, err: err}
			}(k, cb)
		}
		wg.Wait()

		dispatched := make(map[int]bool, len(d.pending))
		var nextPending []int
		for _, out := range outcomes {
			for _, idx := range out.cb.batch.Requests {
				dispatched[idx] = true
			}
			if out.err != nil {
				d.problem = out.err.Error()
				d.s.unpinHosts(out.cb.sess.siteID, d.requests, out.cb.batch.Requests)
				// Enforce per-host politeness spacing before another node retries after a transport error.
				d.s.recordHostPacing(d.requests, out.cb.batch.Requests, time.Duration(nodecall.EffectivePauseMs(d.call.Options.PauseMs))*time.Millisecond)
				if d.site == "" && d.ctx.Err() == nil {
					nextPending = append(nextPending, out.cb.batch.Requests...)
				}
				continue
			}
			if d.call.Options.IncludeBody {
				d.s.hydrateArtifacts(&out.reply)
			}
			judged, retry := d.takeBatch(out.cb.batch.Requests, out.reply, out.rawRetry, "agent:"+out.cb.sess.siteID)
			d.s.rememberVerdicts(out.cb.sess, d.requests, out.cb.batch.Requests, out.reply.Results, judged)
			if out.cb.sess.publicIP != "" {
				ipKey := nodecall.AddressKey(out.cb.sess.publicIP)
				for n, idx := range out.cb.batch.Requests {
					if n < len(judged) && judged[n].CoolNodeMs > 0 {
						d.markTried(idx, ipKey)
					}
				}
			}
			nextPending = append(nextPending, retry...)
		}
		for _, idx := range d.pending {
			if !dispatched[idx] {
				nextPending = append(nextPending, idx)
			}
		}
		if d.ctx.Err() != nil {
			d.canceled = true
			return
		}
		if d.site != "" && len(outcomes) > 0 && outcomes[0].err != nil {
			return
		}
		slices.Sort(nextPending)
		d.pending = nextPending
	}
}

func (d *nodeDispatch) waitForIdleRound(effectiveNow time.Time) roundPlan {
	now := later(d.s.clock(), effectiveNow)
	remaining := d.deadline.Sub(now)
	if remaining <= 0 {
		d.busyTimedOut = true
		return roundPlan{}
	}
	wait := min(10*time.Second, remaining)
	waitCtx, cancel := context.WithTimeout(d.ctx, wait)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-waitCtx.Done():
			if d.ctx.Err() != nil {
				d.canceled = true
			} else {
				d.busyTimedOut = true
			}
			return roundPlan{}
		case <-ticker.C:
			plan := d.s.assignRound(d.requests, d.pending, d.tried, d.site, d.deadline, d.notBefore, effectiveNow, d.call.Options.PauseMs)
			d.hasNodes = d.hasNodes || plan.hasNodes
			if len(plan.claimed) > 0 || !plan.waitUntil.IsZero() {
				return plan
			}
			if plan.overBudgetWait > 0 {
				d.overBudgetWait = plan.overBudgetWait
				d.overBudgetCooling = d.overBudgetCooling || plan.overBudgetCooling
				return plan
			}
			if plan.allCooling {
				d.allCooling = true
				d.coolingUntil = plan.coolingUntil
				return plan
			}
			if !plan.anyBusy {
				return plan
			}
		}
	}
}

func (d *nodeDispatch) markTried(idx int, siteID string) {
	if idx < 0 || idx >= len(d.tried) {
		return
	}
	if !slices.Contains(d.tried[idx], siteID) {
		d.tried[idx] = append(d.tried[idx], siteID)
	}
}

func (d *nodeDispatch) anyUnansweredTried() bool {
	for i := range d.call.Requests {
		if d.answered != nil && i < len(d.answered) && d.answered[i] {
			continue
		}
		if i < len(d.tried) && len(d.tried[i]) > 0 {
			return true
		}
	}
	return false
}

func (d *nodeDispatch) allAnswered() bool {
	if d.results == nil || len(d.answered) != len(d.call.Requests) {
		return false
	}
	return !slices.Contains(d.answered, false)
}

func (d *nodeDispatch) unanswered() []int {
	out := make([]int, 0, len(d.call.Requests))
	for i := range d.call.Requests {
		if d.answered == nil || i >= len(d.answered) || !d.answered[i] {
			out = append(out, i)
		}
	}
	return out
}

func (d *nodeDispatch) needsBrowser() bool {
	return slices.ContainsFunc(d.unanswered(), func(i int) bool {
		return i >= 0 && i < len(d.requests) && d.requests[i].NeedsBrowser
	})
}

func (d *nodeDispatch) hostsFor(indices []int) []string {
	var out []string
	for _, i := range indices {
		if i >= 0 && i < len(d.requests) {
			if host := d.requests[i].Host; host != "" && !slices.Contains(out, host) {
				out = append(out, host)
			}
		}
	}
	return out
}

func (d *nodeDispatch) hostWaitFor(hosts []string, now time.Time) (time.Time, string) {
	d.s.mu.Lock()
	defer d.s.mu.Unlock()
	var until time.Time
	var waitHost string
	for _, host := range hosts {
		if host == "" {
			continue
		}
		u := later(d.notBefore[host], d.s.hostWaits[host])
		if now.Before(u) && u.After(until) {
			until, waitHost = u, host
		}
	}
	return until, waitHost
}

func (d *nodeDispatch) waitForLocalHosts(indices []int) (time.Time, string) {
	if d.site != "" {
		return time.Time{}, ""
	}
	hosts := d.hostsFor(indices)
	var effectiveNow time.Time
	for {
		now := later(d.s.clock(), effectiveNow)
		until, host := d.hostWaitFor(hosts, now)
		if until.IsZero() {
			return time.Time{}, ""
		}
		if until.After(d.deadline) {
			return until, host
		}
		if !d.sleepHostWait(until, &effectiveNow) {
			return until, host
		}
	}
}

// partFor is the call with the given request indices and the time that is left.
func (d *nodeDispatch) partFor(indices []int) crawl.FetchCall {
	call := d.call
	call.Options.PauseMs = int(nodecall.EffectivePauseMs(call.Options.PauseMs))
	call.Requests = make([]crawl.Request, len(indices))
	for n, i := range indices {
		call.Requests[n] = d.call.Requests[i]
	}
	limit := call.MaxSeconds
	if limit <= 0 {
		limit = nodecall.DefaultMaxSeconds
	}
	left := wholeSeconds(d.deadline.Sub(d.s.clock()))
	call.MaxSeconds = max(1, min(limit, left))
	return call
}

// takeBatch keeps the results for indices and returns verdicts plus which of them another node or peer may still try.
func (d *nodeDispatch) takeBatch(indices []int, reply crawl.FetchReply, rawRetry []int64, from string) ([]nodecall.Judged, []int) {
	markChallengeResults(&reply)
	dropUnsafeAddresses(&reply, d.s.allow)
	if d.results == nil {
		n := len(d.call.Requests)
		d.results, d.by, d.answered = make([]crawl.Result, n), make([]string, n), make([]bool, n)
	}
	d.whole = nil
	if len(indices) == len(d.results) && len(reply.Results) == len(d.results) {
		r := reply
		d.whole = &r
	}
	now := d.s.clock()
	facts := nodecall.Reply{Limits: nodecall.Limits{
		Now:          now.UnixMilli(),
		DeadlineAt:   d.deadline.UnixMilli(),
		PauseMs:      nodecall.EffectivePauseMs(d.call.Options.PauseMs),
		OnlyThisNode: d.site != "",
	}}
	results := make([]map[string]any, len(reply.Results))
	for n, i := range indices {
		if n >= len(reply.Results) {
			break
		}
		d.results[i], d.by[i], d.answered[i] = reply.Results[n], from, true
		facts.Requests = append(facts.Requests, d.requests[i])
		retryMs := reply.Results[n].RetryAfterMs
		if n < len(rawRetry) && rawRetry[n] > 0 {
			retryMs = rawRetry[n]
		}
		results[n] = judgedPart(reply.Results[n], retryMs)
	}
	judged := nodecall.Judge(facts, results).Results

	var retry []int
	for n, i := range indices {
		if n >= len(judged) || !judged[n].TryAnother {
			continue
		}
		retry = append(retry, i)
		if judged[n].CoolNodeMs > 0 {
			if host := d.requests[i].Host; host != "" {
				d.notBefore[host] = later(d.notBefore[host], now.Add(time.Duration(judged[n].HostWaitMs)*time.Millisecond))
			}
		}
	}
	return judged, retry
}

// judgedPart is what nodecall looks at in a result. markChallengeResults has read the body already.
func judgedPart(res crawl.Result, retryAfterMs int64) map[string]any {
	part := map[string]any{"status": float64(res.Status), "outcome": string(res.Outcome), "problem": res.Problem,
		"retryAfter": res.RetryAfter, "retryAfterMs": float64(retryAfterMs)}
	if res.WAF != nil {
		part["waf"] = map[string]any{"vendor": res.WAF.Vendor}
	}
	return part
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func (d *nodeDispatch) waitForHost(until time.Time) bool {
	wait := until.Sub(d.s.clock())
	return wait <= 0 || d.s.sleep(d.ctx, wait) == nil
}

func (d *nodeDispatch) sleepHostWait(until time.Time, effectiveNow *time.Time) bool {
	before := d.s.clock()
	if !d.waitForHost(until) {
		d.canceled = true
		return false
	}
	after := d.s.clock()
	if after.Before(until) && after.Sub(before) <= until.Sub(before)/2 {
		*effectiveNow = later(*effectiveNow, until)
	}
	return true
}

func (d *nodeDispatch) reply() crawl.FetchReply {
	if d.whole != nil {
		return *d.whole
	}
	return crawl.FetchReply{
		Results: d.results, Summary: crawl.Summarize(d.results), DurationMs: d.s.clock().Sub(d.started).Milliseconds(),
		Trace: crawl.CollectBatchTrace(d.results),
	}
}

// via names everybody whose results are in the reply, such as "agent:one+two".
func (d *nodeDispatch) via() string {
	var out strings.Builder
	var seen []string
	inAgents := false
	for _, name := range d.by {
		if name == "" || slices.Contains(seen, name) {
			continue
		}
		seen = append(seen, name)
		if out.Len() > 0 {
			out.WriteByte('+')
		}
		if site, ok := strings.CutPrefix(name, "agent:"); ok {
			if inAgents {
				out.WriteString(site)
			} else {
				out.WriteString(name)
				inAgents = true
			}
		} else {
			out.WriteString(name)
			inAgents = false
		}
	}
	return out.String()
}

// askPeers sends the pending requests to the other hubs, one after the other.
func (d *nodeDispatch) askPeers() {
	if !d.usePeers {
		return
	}
	client := d.s.cfg.PeerHTTPClient
	if client == nil {
		client = peerHTTPClient()
	}
	var effectiveNow time.Time
	for _, raw := range d.s.cfg.PeerURLs {
		if len(d.pending) == 0 {
			return
		}
		base, host := peerAddress(raw)
		name := "peer:" + base
		hosts := d.hostsFor(d.pending)
		if base == "" || d.s.clock().Before(d.s.peerCoolingUntil(name, hosts...)) {
			continue
		}
		for {
			now := later(d.s.clock(), effectiveNow)
			until, _ := d.hostWaitFor(hosts, now)
			if until.IsZero() {
				break
			}
			if until.After(d.deadline) {
				return
			}
			if !d.sleepHostWait(until, &effectiveNow) {
				return
			}
		}
		indices := slices.Clone(d.pending)
		reply, ok := d.askPeer(client, base, indices)
		if !ok {
			continue
		}
		judged, retry := d.takeBatch(indices, reply, nil, "peer:"+host)
		d.pending = retry
		d.s.rememberVerdicts(&agentSession{siteID: name}, d.requests, indices, reply.Results, judged)
	}
}

func (d *nodeDispatch) askPeer(client *http.Client, base string, indices []int) (crawl.FetchReply, bool) {
	call := d.partFor(indices)
	for i := range call.Requests {
		call.Requests[i].StoreLarge = false // a set stored by a peer could not be read here
	}
	body, err := json.Marshal(call)
	if err != nil {
		return crawl.FetchReply{}, false
	}
	req, err := http.NewRequestWithContext(d.ctx, http.MethodPost, base+"/fetch", bytes.NewReader(body))
	if err != nil {
		return crawl.FetchReply{}, false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-EdgeFetch-Peer-Hop", "1")
	if token := firstNonEmpty(d.s.cfg.PeerToken, d.s.cfg.CallerToken); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for name, value := range d.trace {
		if value != "" {
			req.Header.Set(name, value)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return crawl.FetchReply{}, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusTooManyRequests {
		wait := nodecall.DefaultRateLimitWait
		if parsed, ok := politeness.RetryAfter(resp.Header.Get("Retry-After"), d.s.clock()); ok && parsed > 0 {
			wait = parsed
		}
		d.s.coolPeer("peer:"+base, d.hostsFor(indices), min(wait+nodecall.NodeRateLimitCooldown, nodecall.MaxCooldown))
		return crawl.FetchReply{}, false
	}
	var reply crawl.FetchReply
	err = json.NewDecoder(io.LimitReader(resp.Body, maxDecodedReplyBytes)).Decode(&reply)
	if err != nil || resp.StatusCode != http.StatusOK || len(reply.Results) != len(call.Requests) {
		return crawl.FetchReply{}, false
	}
	trustedSets(reply.Results, nil)
	return reply, true
}

func peerHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 35 * time.Second,
		Transport: &http.Transport{
			Proxy:                 nil,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			ForceAttemptHTTP2:     true,
			TLSClientConfig:       ws.ClassicTLSConfig(),
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// peerAddress returns the base address of a peer hub and its host, or nothing for one that must not be used: a token
// goes there, so plain HTTP is only for this machine.
func peerAddress(raw string) (base, host string) {
	base = strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.Scheme != "https" && (u.Scheme != "http" || !isLoopbackHostnameOnly(u.Hostname())) {
		return "", ""
	}
	return base, u.Host
}

func sleepFor(ctx context.Context, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// coolingKey names a node, a public address (nodecall.AddressKey) or a peer that should leave a host alone.
func coolingKey(name, host string) string { return name + "|" + host }

// assignRound runs nodecall.Assign for pending requests, checks per-batch host waits before claiming slots or mutating
// host affinities, and claims slots on the chosen nodes.
func (s *Server) assignRound(
	requests []nodecall.Request,
	pending []int,
	tried [][]string,
	onlySite string,
	deadline time.Time,
	localNotBefore map[string]time.Time,
	effectiveNow time.Time,
	pauseMs int,
) roundPlan {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := later(s.clock(), effectiveNow)
	maps.DeleteFunc(s.cooldowns, func(_ string, until time.Time) bool { return !now.Before(until) })
	maps.DeleteFunc(s.hostWaits, func(_ string, until time.Time) bool { return !now.Before(until) })
	maps.DeleteFunc(s.hostPaceOnly, func(_ string, until time.Time) bool { return !now.Before(until) })
	maps.DeleteFunc(s.affinities, func(_ string, aff affinityEntry) bool { return !now.Before(aff.expiresAt) })

	needsBrowser := slices.ContainsFunc(pending, func(i int) bool {
		return i >= 0 && i < len(requests) && requests[i].NeedsBrowser
	})
	var nodes []fleet.Node
	sessions := make(map[string]*agentSession, len(s.agents))
	for _, sess := range s.agents {
		if onlySite != "" && sess.siteID != onlySite {
			continue
		}
		sess.mu.Lock()
		node := sess.node()
		node.LastJobAt = fleet.MergeStats(s.siteStats[sess.siteID], sessionFleetStats(sess)).LastJobAt
		sess.mu.Unlock()
		if needsBrowser && !node.Can(fleet.BrowserCapability) {
			continue
		}
		nodes = append(nodes, node)
		sessions[sess.siteID] = sess
	}
	if len(nodes) == 0 {
		return roundPlan{}
	}

	cooling := map[string][]string{}
	for key, until := range s.cooldowns {
		if !now.Before(until) {
			continue
		}
		if name, host, ok := strings.Cut(key, "|"); ok && host != "" {
			cooling[host] = append(cooling[host], name)
		}
	}
	pins := map[string]string{}
	if onlySite == "" {
		for _, r := range requests {
			if r.Host == "" {
				continue
			}
			key := nodecall.CanonicalStickyHost(r.Host)
			if aff, ok := s.affinities[key]; ok && now.Before(aff.expiresAt) {
				pins[r.Host] = aff.siteID
			}
		}
		for host, aff := range s.affinities {
			if now.Before(aff.expiresAt) {
				if _, exists := pins[host]; !exists {
					pins[host] = aff.siteID
				}
			}
		}
	}

	assigned := nodecall.Assign(nodecall.Round{
		Requests:  requests,
		Pending:   pending,
		Nodes:     nodes,
		Tried:     tried,
		Cooling:   cooling,
		Pins:      pins,
		OnlySite:  onlySite,
		Now:       now.UnixMilli(),
		LastStamp: s.lastJobStamp,
	})
	if len(assigned.Batches) == 0 {
		plan := roundPlan{hasNodes: true}
		if onlySite == "" {
			if _, until := s.earliestCoolingLocked(nodes, requests, pending, localNotBefore, now); !until.IsZero() {
				plan.allCooling = true
				plan.coolingUntil = until
			}
		}
		return plan
	}

	plan := roundPlan{hasNodes: true}
	pinTTL := time.Duration(assigned.PinMs) * time.Millisecond
	if pinTTL <= 0 {
		pinTTL = nodecall.PinTTL
	}
	for _, b := range assigned.Batches {
		sess := sessions[b.SiteID]
		if sess == nil {
			continue
		}
		var waitUntil time.Time
		if onlySite == "" {
			for _, host := range b.Hosts {
				if host == "" {
					continue
				}
				u := later(s.hostWaits[host], localNotBefore[host])
				if now.Before(u) && u.After(waitUntil) {
					waitUntil = u
				}
			}
		}
		if !waitUntil.IsZero() {
			if !deadline.IsZero() && waitUntil.After(deadline) {
				if rem := waitUntil.Sub(now); rem > plan.overBudgetWait {
					plan.overBudgetWait = rem
				}
				for _, host := range b.Hosts {
					if host == "" {
						continue
					}
					if now.Before(localNotBefore[host]) || (now.Before(s.hostWaits[host]) && !s.isPoliteOnlyWaitLocked(host)) {
						plan.overBudgetCooling = true
						break
					}
				}
			} else if plan.waitUntil.IsZero() || waitUntil.Before(plan.waitUntil) {
				plan.waitUntil = waitUntil
			}
			continue
		}

		sess.mu.Lock()
		node := sess.node()
		choice, ok := fleet.Choose(b.Job, []fleet.Node{node}, "")
		if !ok || !choice.Starts {
			sess.mu.Unlock()
			plan.anyBusy = true
			continue
		}
		slot := choice.Node.Shape(b.Job)
		sess.running = append(sess.running, &slot)
		sess.mu.Unlock()

		if onlySite == "" {
			for _, host := range b.Hosts {
				if host == "" {
					continue
				}
				key := nodecall.CanonicalStickyHost(host)
				pin := assigned.Pins[key]
				if pin == "" {
					pin = assigned.Pins[host]
				}
				if pin != "" {
					s.affinities[key] = affinityEntry{siteID: pin, expiresAt: now.Add(pinTTL)}
				}
			}
		}
		// Record dispatch-time pacing across all nodes so concurrent requests for the same host do not fire in
		// parallel at 0 ms spacing while the first node is still in flight (matching hub/src/fetch-dispatch.ts).
		if !deadline.IsZero() {
			dispatchPause := time.Duration(nodecall.EffectivePauseMs(pauseMs)) * time.Millisecond
			for _, host := range b.Hosts {
				if host == "" {
					continue
				}
				until := now.Add(dispatchPause)
				if s.hostWaits == nil {
					s.hostWaits = make(map[string]time.Time)
				}
				if s.hostPaceOnly == nil {
					s.hostPaceOnly = make(map[string]time.Time)
				}
				prev := s.hostWaits[host]
				if until.After(prev) {
					s.hostWaits[host] = until
					if prev.IsZero() || s.isPoliteOnlyWaitLocked(host) {
						s.hostPaceOnly[host] = until
					}
				}
			}
		}
		plan.claimed = append(plan.claimed, claimedBatch{sess: sess, slot: &slot, batch: b})
	}
	return plan
}

func (s *Server) coolingUntilNodeLocked(n fleet.Node, host string) time.Time {
	until := s.cooldowns[coolingKey(n.SiteID, host)]
	if n.PublicIP != "" {
		until = later(until, s.cooldowns[coolingKey(nodecall.AddressKey(n.PublicIP), host)])
	}
	return until
}

func (s *Server) earliestCoolingLocked(nodes []fleet.Node, requests []nodecall.Request, pending []int, localNotBefore map[string]time.Time, now time.Time) (string, time.Time) {
	var bestHost string
	var bestUntil time.Time
	seen := map[string]bool{}
	for _, i := range pending {
		if i < 0 || i >= len(requests) {
			continue
		}
		host := requests[i].Host
		if host == "" || seen[host] {
			continue
		}
		seen[host] = true
		var first time.Time
		allCooled := true
		for _, n := range nodes {
			u := s.coolingUntilNodeLocked(n, host)
			if !now.Before(u) {
				allCooled = false
				break
			}
			if first.IsZero() || u.Before(first) {
				first = u
			}
		}
		if !allCooled || first.IsZero() {
			continue
		}
		until := later(first, later(s.hostWaits[host], localNotBefore[host]))
		if until.After(bestUntil) {
			bestHost, bestUntil = host, until
		}
	}
	return bestHost, bestUntil
}

func (s *Server) peerCoolingUntil(name string, hosts ...string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	var until time.Time
	for _, host := range hosts {
		if host != "" {
			until = later(until, s.cooldowns[coolingKey(name, host)])
		}
	}
	return until
}

func (s *Server) coolPeer(name string, hosts []string, dur time.Duration) {
	if dur <= 0 {
		return
	}
	now := s.clock()
	until := now.Add(dur)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, host := range hosts {
		if host == "" {
			continue
		}
		key := coolingKey(name, host)
		s.cooldowns[key] = later(s.cooldowns[key], until)
	}
}

func (s *Server) unpinHosts(siteID string, requests []nodecall.Request, indices []int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, i := range indices {
		if i >= 0 && i < len(requests) {
			if key := nodecall.CanonicalStickyHost(requests[i].Host); key != "" && s.affinities[key].siteID == siteID {
				delete(s.affinities, key)
			}
		}
	}
}

// isPoliteOnlyWaitLocked reports whether host's current s.hostWaits entry comes strictly from local politeness
// spacing (no origin 429 Retry-After or direct test-injected rate-limit wait). Caller must hold s.mu.
func (s *Server) isPoliteOnlyWaitLocked(host string) bool {
	paceUntil := s.hostPaceOnly[host]
	waitUntil := s.hostWaits[host]
	return !paceUntil.IsZero() && !waitUntil.IsZero() && !waitUntil.After(paceUntil)
}

// recordHostPacing enforces cross-node politeness spacing after a transport error.
func (s *Server) recordHostPacing(requests []nodecall.Request, indices []int, pause time.Duration) {
	if pause <= 0 {
		return
	}
	now := s.clock()
	until := now.Add(pause)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hostWaits == nil {
		s.hostWaits = make(map[string]time.Time)
	}
	if s.hostPaceOnly == nil {
		s.hostPaceOnly = make(map[string]time.Time)
	}
	for _, i := range indices {
		if i < 0 || i >= len(requests) {
			continue
		}
		if host := requests[i].Host; host != "" {
			s.hostWaits[host] = later(s.hostWaits[host], until)
			if !s.hostWaits[host].After(until) {
				s.hostPaceOnly[host] = until
			}
		}
	}
}

// rememberVerdicts keeps what the results of a node or peer mean for its next jobs.
func (s *Server) rememberVerdicts(sess *agentSession, requests []nodecall.Request, indices []int, results []crawl.Result, judged []nodecall.Judged) {
	now := s.clock()
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.cooldowns, func(_ string, until time.Time) bool { return !now.Before(until) })
	maps.DeleteFunc(s.hostWaits, func(_ string, until time.Time) bool { return !now.Before(until) })
	maps.DeleteFunc(s.hostPaceOnly, func(_ string, until time.Time) bool { return !now.Before(until) })
	for n, i := range indices {
		if n >= len(judged) || i < 0 || i >= len(requests) {
			continue
		}
		host, verdict := requests[i].Host, judged[n]
		if host == "" {
			continue
		}
		if verdict.CoolNodeMs == 0 && n < len(results) && results[n].Status == 0 {
			if s.isPoliteOnlyWaitLocked(host) {
				delete(s.hostWaits, host)
				delete(s.hostPaceOnly, host)
			}
			if sess != nil && verdict.Unpin {
				if key := nodecall.CanonicalStickyHost(host); s.affinities[key].siteID == sess.siteID {
					delete(s.affinities, key)
				}
			}
			continue
		}
		if verdict.CoolNodeMs > 0 {
			until := now.Add(time.Duration(verdict.CoolNodeMs) * time.Millisecond)
			if sess != nil {
				key := coolingKey(sess.siteID, host)
				s.cooldowns[key] = later(s.cooldowns[key], until)
				if sess.publicIP != "" {
					ipKey := coolingKey(nodecall.AddressKey(sess.publicIP), host)
					s.cooldowns[ipKey] = later(s.cooldowns[ipKey], until)
				}
			}
			if verdict.HostWaitMs > 0 {
				if s.hostWaits == nil {
					s.hostWaits = make(map[string]time.Time)
				}
				s.hostWaits[host] = later(s.hostWaits[host], now.Add(time.Duration(verdict.HostWaitMs)*time.Millisecond))
				delete(s.hostPaceOnly, host)
			}
		} else if verdict.HostWaitMs > 0 {
			if n < len(results) && results[n].Status == 0 {
				// Nobody reached the origin host (e.g. dial failure / not_tried); do not impose a host pause.
			} else {
				waitMs := verdict.HostWaitMs
				if n < len(results) && results[n].Outcome == classify.OutcomeChallenge && waitMs > nodecall.DefaultPauseMs {
					waitMs = nodecall.DefaultPauseMs
				}
				until := now.Add(time.Duration(waitMs) * time.Millisecond)
				if s.hostWaits == nil {
					s.hostWaits = make(map[string]time.Time)
				}
				if s.hostPaceOnly == nil {
					s.hostPaceOnly = make(map[string]time.Time)
				}
				s.hostWaits[host] = later(s.hostWaits[host], until)
				if !s.hostWaits[host].After(until) {
					s.hostPaceOnly[host] = until
				}
			}
		}
		if sess != nil && verdict.Unpin {
			if key := nodecall.CanonicalStickyHost(host); s.affinities[key].siteID == sess.siteID {
				delete(s.affinities, key)
			}
		}
	}
}
