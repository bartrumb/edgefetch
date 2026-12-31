package browser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// Execute runs a stateless page render or stateful multi-step `interact` turn inside an isolated incognito context.
func (r *Renderer) Execute(ctx context.Context, task Task) (out Output, retErr error) {
	if task.CloseSession && task.URL == "" && len(task.Actions) == 0 {
		_ = r.CloseSession(ctx, task.SessionID)
		return Output{SessionID: task.SessionID}, nil
	}
	if len(task.Actions) > MaxInteractActions {
		return Output{}, fmt.Errorf("interact actions count %d exceeds maximum of %d", len(task.Actions), MaxInteractActions)
	}
	if !r.Available() {
		return Output{}, ErrBrowserUnavailable
	}

	exp := r.otelExporter()
	if tc, hasTrace := otel.TraceContextFromContext(ctx); exp != nil && hasTrace && tc.Sampled {
		start := time.Now()
		defer func() { exp.Record(renderSpan(tc, start, task, out, retErr)) }()
	}

	select {
	case r.sem <- struct{}{}:
		defer func() { <-r.sem }()
	case <-ctx.Done():
		return Output{}, ctx.Err()
	}

	r.beginRun()
	defer r.endRun(len(task.Headers) > 0)

	cdp, err := r.ensureBrowser(ctx)
	if err != nil {
		return Output{}, err
	}
	if len(task.Headers) > 0 {
		r.mu.Lock()
		r.taintedByHeaders = true
		r.mu.Unlock()
	}
	r.reapExpiredSessions(ctx, cdp)

	var sess *retainedSession
	resumed := task.SessionID != ""
	if resumed {
		sess, err = r.resumeSession(ctx, cdp, task)
	} else {
		sess, err = r.openSession(ctx, cdp, task)
	}
	if err != nil {
		return Output{}, err
	}

	defer func() {
		failed := retErr != nil && out.SessionID == "" && !resumed
		// A challenge always ends the session: an open tab would keep running the challenge script until the next turn.
		challenged := errors.Is(retErr, ErrChallengeDetected)
		if !r.leaveSession(cdp, sess, !task.KeepSession || task.CloseSession || failed || challenged || sess.isObserverOverflowed()) {
			out.SessionID = ""
		}
	}()
	// Deferred later, so it runs first: the error it sets decides whether the session is closed above.
	defer func() {
		if ch := sess.blockedByChallenge(); ch != nil {
			out, retErr = ch.output(out)
		}
	}()
	return r.runTask(ctx, cdp, sess, task)
}

// runTask loads the task's page in an open session, runs its actions and reads the result.
func (r *Renderer) runTask(ctx context.Context, cdp *cdpConn, sess *retainedSession, task Task) (Output, error) {
	if err := sess.ensureChallengeGuard(ctx, cdp); err != nil {
		return Output{}, err
	}

	events, unsub := cdp.subscribe()
	defer unsub()

	harvester, stopHarvester := startJSONHarvester(cdp, sess)
	defer stopHarvester()

	if task.URL != "" {
		if out, err := r.loadTaskURL(ctx, cdp, sess, events, task); err != nil {
			return out, err
		}
	}

	var out Output
	if len(task.Actions) > 0 {
		sess.clearRobotsBlocked()
		if err := sess.ensureActionDocumentRobotsGuard(ctx, cdp); err != nil {
			return Output{}, err
		}
		out.ActionResults = make([]ActionResult, 0, len(task.Actions))
	}
	failed := func() Output {
		return Output{ActionResults: out.ActionResults, BlockedTrackers: sess.snapshotBlockedTrackers()}
	}
	for i, act := range task.Actions {
		if sess.blockedByChallenge() != nil {
			return failed(), ErrChallengeDetected
		}
		if rErr := sess.robotsBlockedError(); rErr != nil {
			return failed(), rErr
		}
		ar, err := r.runActionStep(ctx, cdp, sess, events, i, act, &out.ActionScreenshots, &out.ActionScrapes, &out.JavascriptReturns, &out.PDFBase64)
		if err != nil {
			out.ActionResults = append(out.ActionResults, ActionResult{
				Index:   i,
				Type:    strings.TrimSpace(act.Type),
				Status:  "error",
				Warning: err.Error(),
			})
			res := failed()
			res.Status, res.Headers = sess.snapshotResponseMeta()
			if task.KeepSession && !task.CloseSession && !errors.Is(err, ErrChallengeDetected) && sess.blockedByChallenge() == nil {
				res.SessionID = sess.id
			}
			return res, fmt.Errorf("interact action %d (%s): %w", i, act.Type, err)
		}
		out.ActionResults = append(out.ActionResults, ar)
	}
	if rErr := sess.robotsBlockedError(); rErr != nil {
		return failed(), rErr
	}

	htmlStr, finalURL, err := readSessionDocumentHTML(ctx, cdp, sess, sess.cdpSessionID)
	if err != nil {
		return failed(), err
	}
	if err := r.validateFinalURL(ctx, sess, finalURL, task.URL); err != nil {
		return failed(), err
	}
	for i := range out.ActionScrapes {
		if err := r.validateFinalURL(ctx, sess, out.ActionScrapes[i].URL, task.URL); err != nil {
			return failed(), err
		}
	}
	out.FinalURL, out.HTML = finalURL, htmlStr
	out.Status, out.Headers = sess.snapshotResponseMeta()
	if why := extract.DetectRenderedChallenge(htmlStr); why != "" {
		res := failed()
		res.Status, res.Headers, res.FinalURL, res.HTML = out.Status, out.Headers, finalURL, htmlStr
		return res, fmt.Errorf("%w: %s", ErrChallengeDetected, why)
	}

	stopHarvester()
	out.CapturedJSON = r.harvestSameOriginJSONBodies(ctx, cdp, sess, harvester, finalURL)

	if task.Screenshot {
		out.ScreenshotBase64, err = captureBoundedScreenshot(ctx, cdp, sess, task.ScreenshotFullPage, task.ScreenshotQuality)
		if err != nil {
			out.ScreenshotBase64 = ""
			return out, fmt.Errorf("capture screenshot: %w", err)
		}
	}
	out.BlockedTrackers = sess.snapshotBlockedTrackers()
	if task.KeepSession && !task.CloseSession {
		out.SessionID = sess.id
	}
	return out, nil
}

// loadTaskURL checks the task's URL against the address policy and robots.txt, then navigates to it. The Output is
// non-empty only when the page turned out to be a challenge.
func (r *Renderer) loadTaskURL(ctx context.Context, cdp *cdpConn, sess *retainedSession, events <-chan cdpEvent, task Task) (Output, error) {
	u, err := url.Parse(task.URL)
	if err != nil {
		return Output{}, err
	}
	if err := r.checkNavigationTarget(ctx, u); err != nil {
		return Output{}, err
	}
	sess.clearRobotsBlocked()
	sess.setLastCheckedURL(u.String())
	status, hdrs, err := navigateAndWait(ctx, cdp, sess, events, task.URL, task.WaitForMs, task.WaitSelector)
	if err != nil {
		return Output{}, err
	}
	if rErr := sess.robotsBlockedError(); rErr != nil {
		return Output{}, rErr
	}
	sess.setResponseMeta(status, hdrs)
	if preHTML, preURL, rErr := readSessionDocumentHTML(ctx, cdp, sess, sess.cdpSessionID); rErr == nil {
		if vErr := r.validateFinalURL(ctx, sess, preURL, task.URL); vErr != nil {
			return Output{}, vErr
		}
		if why := extract.DetectRenderedChallenge(preHTML); why != "" {
			st, hClone := sess.snapshotResponseMeta()
			return Output{Status: st, Headers: hClone, FinalURL: preURL, HTML: preHTML, BlockedTrackers: sess.snapshotBlockedTrackers()}, fmt.Errorf("%w: %s", ErrChallengeDetected, why)
		}
	}
	r.dismissConsentBanner(ctx, cdp, sess.cdpSessionID)
	return Output{}, nil
}

// checkNavigationTarget applies the address policy, then robots.txt, to a URL the browser is about to open.
func (r *Renderer) checkNavigationTarget(ctx context.Context, u *url.URL) error {
	if r.allow != nil {
		if err := r.allow(u); err != nil {
			return err
		}
	}
	if r.CheckRobots != nil {
		return r.CheckRobots(ctx, u.String())
	}
	return nil
}

func renderSpan(tc otel.TraceContext, start time.Time, task Task, out Output, err error) otel.Span {
	errMsg := ""
	if err != nil {
		errMsg = err.Error()
	}
	return otel.Span{
		TraceID:      tc.TraceID,
		SpanID:       otel.RandomHex(8),
		ParentSpanID: tc.SpanID,
		Name:         "edgefetch.browser.render",
		Kind:         1, // INTERNAL
		Start:        start,
		End:          time.Now(),
		StatusOK:     err == nil,
		ErrorMessage: errMsg,
		Attributes: map[string]any{
			"url.full":                 task.URL,
			"browser.status":           out.Status,
			"browser.rendered_bytes":   len(out.HTML),
			"browser.actions_count":    len(task.Actions),
			"browser.session_resumed":  task.SessionID != "",
			"browser.screenshot":       task.Screenshot,
			"browser.blocked_trackers": out.BlockedTrackers,
		},
	}
}

func (r *Renderer) beginRun() {
	r.mu.Lock()
	r.activeRuns++
	r.lastUsedAt = time.Now()
	r.mu.Unlock()
}

// endRun marks a run as finished. A browser that has seen caller headers is shut down once nothing uses it.
func (r *Renderer) endRun(usedHeaders bool) {
	r.mu.Lock()
	if usedHeaders {
		r.taintedByHeaders = true
	}
	if r.activeRuns > 0 {
		r.activeRuns--
	}
	r.lastUsedAt = time.Now()
	if r.taintedByHeaders && r.activeRuns == 0 && len(r.sessions) == 0 {
		r.shutdownLocked()
	}
	r.mu.Unlock()
}
