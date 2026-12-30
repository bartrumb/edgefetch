package crawl

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

func isRedirectStatus(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

// runRequest runs one request of a batch. A page that makes a parser panic fails only its own request: without the
// recover it would end the whole process and every other job on the node.
func (c *Crawler) runRequest(
	ctx context.Context,
	r Request,
	opts Options,
	paceInitialHop bool,
	minPause, maxJitter, gap time.Duration,
	log *slog.Logger,
) (res Result, cancelled bool) {
	defer func() {
		if p := recover(); p != nil {
			log.Error("crawl_request_panic",
				slog.String("request_id", r.ID),
				slog.String("url", redactURLForLog(r.URL)),
				slog.String("panic", RedactEmbeddedURLs(fmt.Sprint(p))),
				slog.String("stack", string(debug.Stack())))
			res = Result{ID: r.ID, URL: r.URL, Kind: r.Kind, Outcome: classify.OutcomeError, Problem: "internal_error: the response could not be processed"}
			cancelled = false
		}
	}()
	res, cancelled = c.runRequestWithRedirects(ctx, r, opts, paceInitialHop, minPause, maxJitter, gap, log)
	keepUnextractedText(ctx, r, opts, &res)
	return res, cancelled
}

// holdingHost runs work on remote content for a caller that holds hs. If it panics, hs is freed first; the host would
// otherwise stay locked for every later request to that site.
func holdingHost(hs *politeness.HostState, work func()) {
	done := false
	defer func() {
		if !done {
			hs.Release()
		}
	}()
	work()
	done = true
}

// requestRun is one request on its way through pacing, the robots check and its redirects.
type requestRun struct {
	c                        *Crawler
	req                      Request
	opts                     Options
	minPause, maxJitter, gap time.Duration
	log                      *slog.Logger
	started                  time.Time
	trace                    []TraceStep
	attempts                 int
	botSigned                bool
	// leftOrigin stays true once a redirect leaves the requested origin: the caller's headers may hold credentials, and a
	// chain that comes back was steered by the other origin.
	leftOrigin bool
}

// earlyEnd is the result of a request that ends before it is sent. cancelled means the whole batch is being cancelled.
type earlyEnd struct {
	res       Result
	cancelled bool
}

func (c *Crawler) runRequestWithRedirects(
	ctx context.Context,
	origReq Request,
	opts Options,
	paceInitialHop bool,
	minPause, maxJitter, gap time.Duration,
	log *slog.Logger,
) (Result, bool) {
	if origReq.Kind == "" {
		origReq.Kind = classify.KindPage
		origReq.KindAuto = true
	}
	run := &requestRun{c: c, req: origReq, opts: opts, minPause: minPause, maxJitter: maxJitter, gap: gap, log: log}
	if err := ValidateCustomHeaders(origReq.Headers); err != nil {
		return run.failed(err.Error()), false
	}
	run.started = c.Now()

	// An interact turn without a URL goes on with, or closes, the page that its session has open.
	if origReq.Interact != nil && strings.TrimSpace(origReq.URL) == "" {
		return run.logged(ctx, c.runBrowserStep(ctx, origReq, opts, run.started)), false
	}
	if origReq.Kind == classify.KindRender || strings.EqualFold(origReq.RenderMode, "always") || origReq.Interact != nil {
		return run.render(ctx, paceInitialHop)
	}
	return run.fetch(ctx, paceInitialHop)
}

// render opens the page in the browser. The SSRF policy, the pacing of the host and robots.txt all come first.
func (r *requestRun) render(ctx context.Context, paced bool) (Result, bool) {
	c := r.c
	target, err := url.Parse(r.req.URL)
	if err != nil {
		return r.logged(ctx, r.failed(RedactEmbeddedURLs(err.Error()))), false
	}
	if end := r.checkTarget(ctx, target, 0); end != nil {
		return end.res, end.cancelled
	}
	host := hostOf(r.req.URL)
	hs, end := r.enterHost(ctx, host)
	if end != nil {
		return end.res, end.cancelled
	}
	if end := r.waitTurn(ctx, hs, r.renderWait(hs, host, paced)); end != nil {
		return end.res, end.cancelled
	}
	if c.shouldCheckRobots(ctx, host, r.opts) {
		robots := r.askRobots(ctx, hs, host, r.req.URL)
		if !robots.allowed {
			hs.Release()
			res := r.failed(robots.reason)
			res.Outcome, res.BlockedReason = robots.refusal(classify.OutcomeError)
			return r.finish(ctx, res), false
		}
		if robots.fetched && r.gap > 0 {
			if err := c.waitGlobalGap(ctx, r.gap); err != nil {
				hs.Release()
				return notTried(r.req, "crawl cancelled"), true
			}
		}
	} else {
		r.noteRobotsBypass(host, 0)
	}
	nextFloor := r.withJitter(r.pauseFor(host))
	hs.Release()
	res := c.runBrowserStep(ctx, r.req, r.opts, r.started)
	if err := hs.Acquire(context.Background()); err == nil {
		throttled := res.Outcome == classify.OutcomeRateLimited || res.Outcome == classify.OutcomeChallenge || res.Status == http.StatusTooManyRequests
		transient := res.Status >= 500 && res.Status <= 599
		var ra time.Duration
		if res.RetryAfterMs > 0 {
			ra = time.Duration(res.RetryAfterMs) * time.Millisecond
		}
		hs.RecordOutcome(c.Now(), nextFloor, ra, res.Status, throttled, transient)
		hs.Release()
	}
	return r.logged(ctx, res), false
}

// fetch requests the page over HTTP and follows its redirects. Each hop passes the same checks as the first.
func (r *requestRun) fetch(ctx context.Context, paceInitialHop bool) (Result, bool) {
	c := r.c
	pageURL, prevHost := r.req.URL, ""
	// visited holds every URL requested in this redirect chain. The crawler sends no cookies between hops, so a Location
	// that points back at one of them repeats forever: stop at once instead of spending the full hop budget.
	visited := map[string]bool{pageURL: true}
	var origRobotsMs int64
	if origPageURL := strings.TrimSpace(r.req.RobotsPageURL); origPageURL != "" && origPageURL != pageURL {
		origTarget, pErr := url.Parse(origPageURL)
		if pErr != nil {
			return r.withTrace(r.failed(RedactEmbeddedURLs(pErr.Error()))), false
		}
		if end := r.checkTarget(ctx, origTarget, 0); end != nil {
			return end.res, end.cancelled
		}
		origHost := hostOf(origPageURL)
		origHS, origEnd := r.enterHost(ctx, origHost)
		if origEnd != nil {
			return origEnd.res, origEnd.cancelled
		}
		origRobotsMs, origEnd = r.obeyRobots(ctx, origHS, origHost, origPageURL, 0)
		if origEnd != nil {
			if origEnd.res.BlockedPhase == "" {
				origEnd.res.BlockedPhase = "robots_page"
			}
			return origEnd.res, origEnd.cancelled
		}
		origHS.Release()
	}

	for hop := 0; hop <= MaxRedirects; hop++ {
		target, err := url.Parse(pageURL)
		if err != nil {
			return r.withTrace(r.failed(RedactEmbeddedURLs(err.Error()))), false
		}
		if end := r.checkTarget(ctx, target, hop); end != nil {
			return end.res, end.cancelled
		}
		host := hostOf(pageURL)
		hs, end := r.enterHost(ctx, host)
		if end != nil {
			return end.res, end.cancelled
		}
		// A plain GET for /robots.txt that this crawler already fetched for its own robots check is answered from that
		// cached response: no request goes to the origin, so no pacing slot is spent on it.
		if hop == 0 && r.opts.RobotsEnabled() {
			cachedRobots := hs.CachedRobotsFor(c.Now(), robotsOriginURL(target), politeness.CanonicalProductToken(c.userAgent))
			if cachedRobots == nil {
				cachedRobots = hs.CachedRobots(c.Now())
			}
			if res, ok := robotsCacheHit(r.req, target, cachedRobots, r.opts, c.Now().Sub(r.started)); ok {
				hs.Release()
				return r.logged(ctx, res), false
			}
		}
		pause := r.pauseFor(host)
		paced := (hop == 0 && paceInitialHop) || (hop > 0 && host == prevHost)
		if end := r.waitTurn(ctx, hs, r.fetchWait(hs, pause, paced)); end != nil {
			return end.res, end.cancelled
		}
		prevHost = host
		robotsMs, end := r.obeyRobots(ctx, hs, host, pageURL, hop)
		if end != nil {
			return end.res, end.cancelled
		}

		res, location, body := r.fetchHop(ctx, hs, pageURL, hop)
		res.Timing.RobotsMs += origRobotsMs + robotsMs
		origRobotsMs = 0
		r.recordOutcome(hs, pause, res)
		if !isRedirectStatus(res.Status) || location == "" || res.CfMitigated != "" {
			return r.finishPage(ctx, res, body), false
		}
		next, ok := r.nextHop(target, location, hop, visited, &res)
		if !ok {
			return r.finish(ctx, res), false
		}
		visited[next] = true
		pageURL = next
	}
	return r.withTrace(r.failed("redirect loop")), false
}

// failed returns an error result for the request.
func (r *requestRun) failed(problem string) Result {
	return Result{ID: r.req.ID, URL: r.req.URL, Kind: r.req.Kind, Outcome: classify.OutcomeError, Problem: problem}
}

func (r *requestRun) withTrace(res Result) Result {
	if len(r.trace) > 0 {
		res.Trace = r.trace
	}
	return res
}

func (r *requestRun) logged(ctx context.Context, res Result) Result {
	res = r.withTrace(res)
	r.c.logResult(ctx, r.log, r.req, res)
	return res
}

// finish sets how long the request took, and logs the result.
func (r *requestRun) finish(ctx context.Context, res Result) Result {
	res.DurationMs = r.c.Now().Sub(r.started).Milliseconds()
	return r.logged(ctx, res)
}

// cancelled is the result of a wait that the context ended. While the host is cooling down after an HTTP 429, the
// result says so.
func (r *requestRun) cancelled(hs *politeness.HostState) *earlyEnd {
	if remMs := hs.CoolingDownRetryAfterMs(r.c.Now()); remMs > 0 {
		return &earlyEnd{r.withTrace(rateLimitedCooldownResult(r.req, remMs)), true}
	}
	return &earlyEnd{r.withTrace(notTried(r.req, "crawl cancelled")), true}
}

// checkTarget refuses a URL that the SSRF policy does not allow.
func (r *requestRun) checkTarget(ctx context.Context, target *url.URL, hop int) *earlyEnd {
	if r.c.allow == nil {
		return nil
	}
	err := r.c.allow(target)
	if err == nil {
		return nil
	}
	res := r.failed(ssrfProblemFromAllowErr(err))
	res.Outcome, res.BlockedReason, res.Attempts = classify.OutcomeBlockedSSRF, "ssrf", r.attempts
	res.BlockedPhase = classify.SSRFPhase(err.Error(), hop, false)
	res.BlockedAddressClass = classify.SSRFAddressClass(err.Error())
	if isSchemeDowngradeRedirect(r.req.URL, hop, target, r.c.allow) {
		res.Outcome, res.BlockedReason = classify.Outcome("blocked"), "scheme_downgrade"
		res.BlockedPhase = "redirect"
		res.BlockedAddressClass = ""
		res.Problem = "HTTPS-to-HTTP redirect downgrade is not permitted"
	}
	return &earlyEnd{res: r.finish(ctx, res)}
}

// enterHost waits until no other request uses the host. The caller releases the returned state.
func (r *requestRun) enterHost(ctx context.Context, host string) (*politeness.HostState, *earlyEnd) {
	hs := r.c.hostStateFor(host)
	if err := hs.Acquire(ctx); err != nil {
		return nil, r.cancelled(hs)
	}
	if why := hs.CheckCircuit(r.c.Now(), host); why != "" {
		hs.Release()
		return nil, &earlyEnd{res: r.withTrace(r.failed(why))}
	}
	return hs, nil
}

// pauseFor is the shortest pause between two requests to the host.
func (r *requestRun) pauseFor(host string) time.Duration {
	perHost := time.Duration(resolveEffectiveMinIntervalMs(r.req.MinIntervalMs, host)) * time.Millisecond
	return max(r.minPause, perHost)
}

func (r *requestRun) withJitter(d time.Duration) time.Duration {
	if r.maxJitter > 0 {
		d += r.c.Jitter(r.maxJitter)
	}
	return d
}

// pacedWait is the full wait before another request to the same host.
func (r *requestRun) pacedWait(hs *politeness.HostState, pause time.Duration) time.Duration {
	wait := r.withJitter(max(pause, hs.CrawlDelay(r.c.Now())))
	return max(wait, hs.WaitDelay(r.c.Now()))
}

func (r *requestRun) renderWait(hs *politeness.HostState, host string, paced bool) time.Duration {
	pause := r.pauseFor(host)
	if paced {
		return r.pacedWait(hs, pause)
	}
	wait := hs.WaitDelay(r.c.Now())
	if pause > r.minPause {
		wait = max(wait, pause)
	}
	return wait
}

func (r *requestRun) fetchWait(hs *politeness.HostState, pause time.Duration, paced bool) time.Duration {
	switch {
	case r.req.metadataProbe && hs.CrawlDelay(r.c.Now()) == 0:
		return hs.PenaltyDelay(r.c.Now())
	case paced:
		return r.pacedWait(hs, pause)
	default:
		return hs.WaitDelay(r.c.Now())
	}
}

// waitTurn waits for the host and then for the gap between any two requests of the crawler. It releases the host if the
// context ends first.
func (r *requestRun) waitTurn(ctx context.Context, hs *politeness.HostState, wait time.Duration) *earlyEnd {
	if wait > 0 {
		if err := r.c.Sleep(ctx, wait); err != nil {
			hs.Release()
			return r.cancelled(hs)
		}
	}
	if err := r.c.waitGlobalGap(ctx, r.gap); err != nil {
		hs.Release()
		return r.cancelled(hs)
	}
	return nil
}

func (r *requestRun) askRobots(ctx context.Context, hs *politeness.HostState, host, pageURL string) (robots robotsCheckResult) {
	userAgent := ResolveEffectiveUserAgent(r.req.UserAgentProfile, host, r.c.userAgent)
	holdingHost(hs, func() { robots = r.c.checkRobotsDetailed(ctx, hs, pageURL, userAgent) })
	return robots
}

// refusal says how a page that may not be fetched is reported; otherwise is the outcome when robots.txt was read and
// disallows the page.
func (robots robotsCheckResult) refusal(otherwise classify.Outcome) (outcome classify.Outcome, blockedReason string) {
	switch {
	case robots.dnsNotFound:
		return classify.OutcomeDNSNotFound, ""
	case robots.ssrfBlocked:
		return classify.OutcomeBlockedSSRF, "ssrf"
	case robots.distressed:
		return classify.OutcomeStop, ""
	}
	return otherwise, ""
}

func (r *requestRun) noteRobotsBypass(host string, hop int) {
	canon := canonicalBypassHost(host)
	if n := len(r.trace); n > 0 {
		prev := r.trace[n-1]
		if prev.Step == "robots_bypass" && prev.Host == canon && prev.Hop == hop {
			return
		}
	}
	r.trace = append(r.trace, TraceStep{
		Step:    "robots_bypass",
		Outcome: "robots_bypassed",
		Host:    canon,
		Source:  "robots_bypass_hosts",
		Hop:     hop,
	})
}

// obeyRobots checks robots.txt for one hop and returns how long that took. It releases the host if the request ends here.
func (r *requestRun) obeyRobots(ctx context.Context, hs *politeness.HostState, host, pageURL string, hop int) (tookMs int64, end *earlyEnd) {
	c := r.c
	if !c.shouldCheckRobots(ctx, host, r.opts) {
		r.noteRobotsBypass(host, hop)
		return 0, nil
	}
	asked := c.Now()
	robots := r.askRobots(ctx, hs, host, pageURL)
	tookMs = c.Now().Sub(asked).Milliseconds()
	if !robots.allowed {
		hs.Release()
		disallowed := classify.OutcomeError
		if r.req.Kind == classify.KindPage || r.req.Kind == classify.KindText {
			disallowed = classify.OutcomeSkip
		}
		res := r.failed(robots.reason)
		res.Outcome, res.BlockedReason = robots.refusal(disallowed)
		if robots.ssrfBlocked {
			res.BlockedPhase = "robots"
			res.BlockedAddressClass = robots.ssrfAddressClass
		}
		res.Attempts, res.Timing = r.attempts, Timing{RobotsMs: tookMs}
		return tookMs, &earlyEnd{res: r.finish(ctx, res)}
	}
	if robots.fetched && r.gap > 0 {
		if err := c.waitGlobalGap(ctx, r.gap); err != nil {
			hs.Release()
			return tookMs, r.cancelled(hs)
		}
	}
	return tookMs, nil
}

// fetchHop requests one URL of the redirect chain. The result carries the ID and URL that the caller asked for.
func (r *requestRun) fetchHop(ctx context.Context, hs *politeness.HostState, pageURL string, hop int) (res Result, location string, body []byte) {
	req := r.req
	req.URL = pageURL
	if hop > 0 {
		req.Method = http.MethodGet
		req.RequestBody = ""
		req.ContentType = ""
		req.IfNoneMatch = ""
		req.IfModifiedSince = ""
		req.CompanionURL = ""
		req.CompanionIfNoneMatch = ""
		r.leftOrigin = r.leftOrigin || !sameOriginURL(r.req.URL, pageURL)
		if r.leftOrigin {
			req.Headers = nil
		}
	}
	holdingHost(hs, func() { res, location, body = r.c.fetchSingleHop(ctx, req, r.opts) })
	r.botSigned = r.botSigned || res.botAuthSigned
	res.botAuthSigned = r.botSigned
	r.attempts += res.Attempts
	res.Attempts = r.attempts
	res.ID, res.URL = r.req.ID, r.req.URL
	if hop > 0 && !isRedirectStatus(res.Status) {
		res.FinalURL = pageURL
	}
	if hop > 0 && res.BlockedReason == "ssrf" && (res.BlockedPhase == "" || res.BlockedPhase == "target") {
		res.BlockedPhase = "redirect"
	}
	return res, location, body
}

// recordOutcome sets when the host may be asked again and releases it.
func (r *requestRun) recordOutcome(hs *politeness.HostState, pause time.Duration, res Result) {
	retryAfter := time.Duration(res.RetryAfterMs) * time.Millisecond
	nextFloor := r.withJitter(pause)
	refused := res.Status == http.StatusTooManyRequests || res.Outcome == classify.OutcomeChallenge || res.Outcome == classify.OutcomeRateLimited
	throttled := refused || res.Status == http.StatusServiceUnavailable
	transientDead := (res.Status == 0 && res.Outcome == classify.OutcomeError) || retriableStatus(res.Status)
	hs.RecordOutcome(r.c.Now(), nextFloor, retryAfter, res.Status, throttled, transientDead)
	hs.Release()
}

// nextHop returns the URL that a redirect leads to. If it may not be followed, ok is false and res says why.
func (r *requestRun) nextHop(from *url.URL, location string, hop int, visited map[string]bool, res *Result) (next string, ok bool) {
	refuse := func(problem string) (string, bool) {
		res.Outcome, res.Problem, res.Body = classify.OutcomeError, problem, ""
		return "", false
	}
	if hop == MaxRedirects {
		return refuse(fmt.Sprintf("more than %d redirects", MaxRedirects))
	}
	locURL, err := url.Parse(location)
	if err != nil {
		return refuse("invalid redirect Location: " + err.Error())
	}
	nextURL := from.ResolveReference(locURL)
	next = nextURL.String()
	if !r.req.mayRedirectTo(nextURL) {
		res.FinalURL = next
		return refuse("redirect to another host refused")
	}
	if visited[next] {
		return refuse("redirect loop: " + RedactEmbeddedURLs(next) + " was already requested in this chain")
	}
	return next, true
}

// finishPage extracts what the caller asked for, from the page as a browser shows it if it needs one.
func (r *requestRun) finishPage(ctx context.Context, res Result, body []byte) Result {
	if rendered, ok := r.renderFetched(ctx, res, body); ok {
		return r.logged(ctx, rendered)
	}
	r.c.enrichResult(ctx, r.req, r.opts, body, &res)
	return r.finish(ctx, res)
}

// renderFetched opens a fetched page in the browser if its HTML is only a shell that scripts fill in.
func (r *requestRun) renderFetched(ctx context.Context, res Result, body []byte) (Result, bool) {
	c := r.c
	if !strings.EqualFold(r.req.RenderMode, "auto") || res.Outcome != classify.OutcomeOK ||
		c.renderer == nil || !c.renderer.Available() || !extract.NeedsBrowserRender(string(body)) {
		return Result{}, false
	}
	req := r.req
	if res.FinalURL != "" {
		req.URL = res.FinalURL
	}
	if r.leftOrigin || !sameOriginURL(r.req.URL, req.URL) {
		req.Headers = nil
	}
	rendered := c.runBrowserStep(ctx, req, r.opts, r.started)
	if rendered.Outcome != classify.OutcomeOK && rendered.Outcome != classify.OutcomeChallenge {
		return Result{}, false
	}
	rendered.ID, rendered.URL = r.req.ID, r.req.URL
	if len(rendered.ResponseHeaders) == 0 && len(res.ResponseHeaders) > 0 {
		rendered.ResponseHeaders = res.ResponseHeaders
	}
	if len(rendered.PaymentHeaders) == 0 && len(res.PaymentHeaders) > 0 {
		rendered.PaymentHeaders = res.PaymentHeaders
	}
	if res.botAuthSigned {
		rendered.botAuthSigned = true
	}
	return rendered, true
}

func notTried(r Request, why string) Result {
	k := r.Kind
	if k == "" {
		k = classify.KindPage
	}
	return Result{ID: r.ID, URL: r.URL, Kind: k, Outcome: classify.OutcomeNotTried, Problem: why}
}

func rateLimitedCooldownResult(r Request, remMs int64) Result {
	k := r.Kind
	if k == "" {
		k = classify.KindPage
	}
	return Result{
		ID:           r.ID,
		URL:          r.URL,
		Kind:         k,
		Status:       http.StatusTooManyRequests,
		RetryAfterMs: remMs,
		Outcome:      classify.OutcomeRateLimited,
		Problem:      fmt.Sprintf("HTTP 429 host cooling down (%dms remaining)", remMs),
	}
}
