package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/nodecall"
	"github.com/bartrumb/edgefetch/v2/internal/ws"
)

const (
	// maxNodeRounds bounds how many nodes one call is sent to, one after the other.
	maxNodeRounds = 3
	// defaultCallSeconds is the time a call has when it does not say.
	defaultCallSeconds = 60
)

// nodeDispatch answers one fetch call with the connected nodes, peer hubs or the hub's own crawler. What a reply means
// for the next one is decided in internal/nodecall, as on the Cloudflare hub.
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

	tried      map[string]bool
	askedNodes bool
	// pending are the requests that somebody else may still answer.
	pending []int
	// notBefore is when the hosts of the pending requests may be asked again.
	notBefore time.Time
	// results and by are set by the first reply, which answers every request. Later ones replace some of them.
	results []crawl.Result
	by      []string
	whole   *crawl.FetchReply // the last reply, if it answers every request
}

func newNodeDispatch(ctx context.Context, s *Server, call crawl.FetchCall, site string, trace map[string]string, usePeers bool) *nodeDispatch {
	now := s.clock()
	seconds := call.MaxSeconds
	if seconds <= 0 {
		seconds = defaultCallSeconds
	}
	d := &nodeDispatch{
		s: s, ctx: ctx, call: call, site: site, trace: trace, usePeers: usePeers, started: now,
		deadline: now.Add(time.Duration(seconds) * time.Second), tried: map[string]bool{}, requests: agent.RequestsOf(call),
	}
	for i := range call.Requests {
		d.pending = append(d.pending, i)
	}
	return d
}

func (d *nodeDispatch) run(target string, hdr http.Header) (crawl.FetchReply, string, int, error) {
	if target == "auto" || target == "agent" {
		d.askNodes()
		if target == "agent" && d.results == nil {
			return d.noNode()
		}
	}
	local := d.s.cfg.FallbackCrawler
	if d.results != nil || local == nil {
		d.askPeers()
	}
	if d.results == nil && local == nil {
		if reply, via, status, err := d.noNode(); status == http.StatusTooManyRequests {
			return reply, via, status, err
		}
		return crawl.FetchReply{}, "hub", http.StatusServiceUnavailable, errors.New("no remote agents connected and local fallback crawler disabled")
	}
	if d.results == nil {
		ctx := d.ctx
		if owner := d.s.setOwnerFor(ctx, d.call); owner != "" {
			ctx = crawl.WithSetStore(ctx, localSetStore{store: d.s.store, ownerID: owner})
		}
		d.take(crawl.ExecuteCallWithTrace(ctx, local, d.call, hdr, crawl.CallLogger(d.s.log, hdr), nil), nil, "local-hub")
		d.askPeers()
	}
	return d.reply(), d.via(), http.StatusOK, nil
}

type coolingError struct {
	msg           string
	retryAfterSec int
}

func (e *coolingError) Error() string { return e.msg }

func retryAfterSeconds(err error) int {
	if ce := (*coolingError)(nil); errors.As(err, &ce) && ce.retryAfterSec > 0 {
		return ce.retryAfterSec
	}
	return 0
}

// noNode says why no node answered: a host asked all of them to wait, or there is none.
func (d *nodeDispatch) noNode() (crawl.FetchReply, string, int, error) {
	if d.askedNodes && d.site == "" && len(d.tried) == 0 {
		hosts := d.hosts()
		until := d.s.allCoolingUntilHosts(hosts, d.needsBrowser())
		if d.s.hasConnectedCandidateForHosts(hosts, "", d.needsBrowser()) {
			until = later(until, d.s.hostNotBefore(hosts...))
		}
		if wait := until.Sub(d.s.clock()); wait > 0 {
			sec := int(wait.Seconds()) + 1
			return crawl.FetchReply{}, "hub", http.StatusTooManyRequests, &coolingError{
				msg:           fmt.Sprintf("%s asked every connected node to slow down; try again in %d seconds", d.host(), sec),
				retryAfterSec: sec,
			}
		}
	}
	return crawl.FetchReply{}, "hub", http.StatusServiceUnavailable, errors.New("no matching healthy remote agents available")
}

func dispatchErrorCode(status int) string {
	if status == http.StatusTooManyRequests {
		return "all_agents_rate_limited"
	}
	return "hub_unavailable"
}

// askNodes sends the pending requests to one node after the other.
func (d *nodeDispatch) askNodes() {
	d.askedNodes = true
	for round := 0; round < maxNodeRounds && len(d.pending) > 0; round++ {
		sess, slot := d.pick()
		until := d.hostWaitUntil()
		if sess != nil && d.site == "" && d.s.clock().Before(until) {
			// The slot is not held while the host has to be left alone.
			sess.release(slot)
			if until.After(d.deadline) || !d.waitForHost(until) {
				return
			}
			sess, slot = d.pick()
		}
		if sess == nil {
			return
		}
		d.tried[sess.siteID] = true
		indices := slices.Clone(d.pending)
		reply, rawRetry, err := d.s.dispatchToSessionRaw(d.ctx, sess, slot, d.part(), d.trace)
		if err != nil {
			d.s.unpinHosts(sess.siteID, d.requests, indices)
			if d.site != "" {
				return
			}
			continue
		}
		if d.call.Options.IncludeBody {
			d.s.hydrateArtifacts(&reply)
		}
		judged := d.take(reply, rawRetry, "agent:"+sess.siteID)
		d.s.rememberVerdicts(sess, d.requests, indices, judged)
	}
}

func (d *nodeDispatch) pick() (*agentSession, *agent.JobShape) {
	job := agent.ShapeOf(d.part(), true)
	hosts := d.hosts()
	sess, slot := d.s.pickAgentForHosts(job, hosts, d.site, d.needsBrowser(), d.tried)
	if sess == nil && len(d.tried) == 0 && d.s.cfg.FallbackCrawler == nil && d.s.hasConnectedCandidateForHosts(hosts, d.site, d.needsBrowser()) {
		return d.s.waitForIdleAgentForHosts(d.ctx, job, hosts, d.site, d.needsBrowser(), d.tried)
	}
	return sess, slot
}

// host is the primary host for error messages.
func (d *nodeDispatch) host() string {
	for _, i := range d.pending {
		if host := d.requests[i].Host; host != "" {
			return host
		}
	}
	return ""
}

// hosts are all distinct non-empty hosts among pending requests.
func (d *nodeDispatch) hosts() []string {
	var out []string
	for _, i := range d.pending {
		if host := d.requests[i].Host; host != "" && !slices.Contains(out, host) {
			out = append(out, host)
		}
	}
	return out
}

func (d *nodeDispatch) needsBrowser() bool {
	return slices.ContainsFunc(d.pending, func(i int) bool { return d.requests[i].NeedsBrowser })
}

// part is the call with the pending requests and the time that is left.
func (d *nodeDispatch) part() crawl.FetchCall {
	call := d.call
	call.Requests = make([]crawl.Request, len(d.pending))
	for n, i := range d.pending {
		call.Requests[n] = d.call.Requests[i]
	}
	limit := call.MaxSeconds
	if limit <= 0 {
		limit = defaultCallSeconds
	}
	left := int((d.deadline.Sub(d.s.clock()) + time.Second - 1) / time.Second)
	call.MaxSeconds = max(1, min(limit, left))
	return call
}

// take keeps the results for the pending requests and works out which of them somebody else may still answer.
func (d *nodeDispatch) take(reply crawl.FetchReply, rawRetry []int64, from string) []nodecall.Judged {
	markChallengeResults(&reply)
	dropUnsafeAddresses(&reply, d.s.allow)
	if d.results == nil {
		d.results, d.by = make([]crawl.Result, len(d.call.Requests)), make([]string, len(d.call.Requests))
	}
	d.whole = nil
	if len(reply.Results) == len(d.results) {
		d.whole = &reply
	}
	now := d.s.clock()
	facts := nodecall.Reply{Limits: nodecall.Limits{
		Now: now.UnixMilli(), DeadlineAt: d.deadline.UnixMilli(), OnlyThisNode: d.site != "",
	}}
	results := make([]map[string]any, len(reply.Results))
	for n, i := range d.pending {
		d.results[i], d.by[i] = reply.Results[n], from
		facts.Requests = append(facts.Requests, d.requests[i])
		retryMs := reply.Results[n].RetryAfterMs
		if n < len(rawRetry) && rawRetry[n] > 0 {
			retryMs = rawRetry[n]
		}
		results[n] = judgedPart(reply.Results[n], retryMs)
	}
	judged := nodecall.Judge(facts, results).Results

	var pending []int
	for n, i := range d.pending {
		if !judged[n].TryAnother {
			continue
		}
		pending = append(pending, i)
		if judged[n].CoolNodeMs > 0 { // the site itself asked to wait
			d.notBefore = later(d.notBefore, now.Add(time.Duration(judged[n].HostWaitMs)*time.Millisecond))
		}
	}
	d.pending = pending
	return judged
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

func (d *nodeDispatch) hostWaitUntil() time.Time {
	return later(d.notBefore, d.s.hostNotBefore(d.hosts()...))
}

func (d *nodeDispatch) waitForHost(until time.Time) bool {
	wait := until.Sub(d.s.clock())
	return wait <= 0 || d.s.sleep(d.ctx, wait) == nil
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
		if slices.Contains(seen, name) {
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
	for _, raw := range d.s.cfg.PeerURLs {
		base, host := peerAddress(raw)
		name := "peer:" + base
		if base == "" || d.s.clock().Before(d.s.peerCoolingUntil(name, d.hosts()...)) {
			continue
		}
		if len(d.pending) == 0 {
			return
		}
		if until := d.hostWaitUntil(); d.s.clock().Before(until) {
			if until.After(d.deadline) || !d.waitForHost(until) {
				return
			}
		}
		reply, ok := d.askPeer(client, base)
		if !ok {
			continue
		}
		indices := slices.Clone(d.pending)
		judged := d.take(reply, nil, "peer:"+host)
		d.s.rememberVerdicts(&agentSession{siteID: name}, d.requests, indices, judged)
	}
}

func (d *nodeDispatch) askPeer(client *http.Client, base string) (crawl.FetchReply, bool) {
	call := d.part()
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

// coolingUntilLocked returns until when a node should leave any of hosts alone. Call with s.mu held.
func (s *Server) coolingUntilLocked(sess *agentSession, hosts ...string) time.Time {
	var until time.Time
	for _, host := range hosts {
		if host == "" {
			continue
		}
		until = later(until, s.cooldowns[coolingKey(sess.siteID, host)])
		if sess.publicIP != "" {
			until = later(until, s.cooldowns[coolingKey(nodecall.AddressKey(sess.publicIP), host)])
		}
	}
	return until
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

func (s *Server) hostNotBefore(hosts ...string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	var until time.Time
	for _, host := range hosts {
		if host != "" {
			until = later(until, s.hostWaits[host])
		}
	}
	return until
}

func (s *Server) unpinHosts(siteID string, requests []nodecall.Request, indices []int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, i := range indices {
		if host := requests[i].Host; host != "" && s.affinities[host].siteID == siteID {
			delete(s.affinities, host)
		}
	}
}

// allCoolingUntil returns when the first node may ask the host again, or the zero time when one may now or there is none.
func (s *Server) allCoolingUntil(host string, needsBrowser bool) time.Time {
	return s.allCoolingUntilHosts([]string{host}, needsBrowser)
}

func (s *Server) allCoolingUntilHosts(hosts []string, needsBrowser bool) time.Time {
	now := s.clock()
	s.mu.Lock()
	defer s.mu.Unlock()
	var first time.Time
	for _, sess := range s.agents {
		if needsBrowser && !sess.hasCapability("browser-v1") {
			continue
		}
		until := s.coolingUntilLocked(sess, hosts...)
		if !now.Before(until) {
			return time.Time{}
		}
		if first.IsZero() || until.Before(first) {
			first = until
		}
	}
	return first
}

// rememberVerdicts keeps what the results of a node or peer mean for its next jobs.
func (s *Server) rememberVerdicts(sess *agentSession, requests []nodecall.Request, indices []int, judged []nodecall.Judged) {
	now := s.clock()
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.cooldowns, func(_ string, until time.Time) bool { return !now.Before(until) })
	maps.DeleteFunc(s.hostWaits, func(_ string, until time.Time) bool { return !now.Before(until) })
	for n, i := range indices {
		host, verdict := requests[i].Host, judged[n]
		if host == "" {
			continue
		}
		if verdict.CoolNodeMs > 0 {
			until := now.Add(time.Duration(verdict.CoolNodeMs) * time.Millisecond)
			key := coolingKey(sess.siteID, host)
			s.cooldowns[key] = later(s.cooldowns[key], until)
			if sess.publicIP != "" {
				ipKey := coolingKey(nodecall.AddressKey(sess.publicIP), host)
				s.cooldowns[ipKey] = later(s.cooldowns[ipKey], until)
			}
			if verdict.HostWaitMs > 0 {
				if s.hostWaits == nil {
					s.hostWaits = make(map[string]time.Time)
				}
				s.hostWaits[host] = later(s.hostWaits[host], now.Add(time.Duration(verdict.HostWaitMs)*time.Millisecond))
			}
		}
		if verdict.Unpin && s.affinities[host].siteID == sess.siteID {
			delete(s.affinities, host)
		}
	}
}
