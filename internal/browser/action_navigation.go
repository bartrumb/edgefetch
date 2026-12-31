package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

type actionDOMSnapshot struct {
	url    string
	digest string
	ok     bool
}

func captureSessionActionDOMState(ctx context.Context, cdp *cdpConn, sess *retainedSession, sessionID string) actionDOMSnapshot {
	if cdp == nil || ctx.Err() != nil {
		return actionDOMSnapshot{}
	}
	const expr = `(() => {
		const u = String(location.href || "");
		const title = String(document.title || "");
		const bodyText = String((document.body && document.body.innerText) || "");
		let h = 2166136261;
		for (let i = 0; i < bodyText.length; i++) {
			h ^= bodyText.charCodeAt(i);
			h = Math.imul(h, 16777619);
		}
		const els = document.body ? document.body.getElementsByTagName("*").length : 0;
		const controls = document.querySelectorAll ? document.querySelectorAll("input,textarea,select,[open],[aria-expanded]") : [];
		for (let i = 0; i < controls.length && i < 64; i++) {
			const c = controls[i];
			const v = (c.type === "checkbox" || c.type === "radio")
				? String(Boolean(c.checked))
				: String((c.value !== undefined ? c.value : "") + "|" + (c.getAttribute ? (c.getAttribute("aria-expanded") || "") : "") + "|" + Boolean(c.open));
			for (let j = 0; j < v.length; j++) {
				h ^= v.charCodeAt(j);
				h = Math.imul(h, 16777619);
			}
		}
		return JSON.stringify({
			url: u,
			digest: bodyText.length + ":" + title + ":" + els + ":" + (h >>> 0)
		});
	})()`
	raw, err := sess.evalHarnessString(ctx, cdp, sessionID, expr)
	if err != nil || len(raw) == 0 || raw[0] != '{' {
		return actionDOMSnapshot{}
	}
	var payload struct {
		URL    string `json:"url"`
		Digest string `json:"digest"`
		HTML   string `json:"html"`
	}
	if json.Unmarshal([]byte(raw), &payload) != nil {
		return actionDOMSnapshot{}
	}
	dig := payload.Digest
	if dig == "" && payload.HTML != "" {
		dig = strconv.Itoa(len(payload.HTML)) + ":" + payload.HTML
	}
	resolvedURL := resolveAuthoritativeURL(sess.authoritativeMainFrameURL(ctx, cdp), payload.URL, sess.getCommittedDocURL())
	if dig == "" && resolvedURL == "" {
		return actionDOMSnapshot{}
	}
	return actionDOMSnapshot{url: resolvedURL, digest: dig, ok: true}
}

type actionNavTracker struct {
	sessionID        string
	sess             *retainedSession
	navStarted       bool
	sameDocNav       bool
	loadFired        bool
	docStatus        int
	docHeaders       http.Header
	inFlight         map[string]time.Time
	requestedDocURLs []string
}

func newActionNavTracker(sess *retainedSession) *actionNavTracker {
	sid := ""
	if sess != nil {
		sid = sess.cdpSessionID
	}
	return &actionNavTracker{
		sessionID:  sid,
		sess:       sess,
		docHeaders: make(http.Header),
		inFlight:   make(map[string]time.Time),
	}
}

func (t *actionNavTracker) isMainFrame(frameID string) bool {
	if frameID == "" || t.sess == nil {
		return true
	}
	mf := t.sess.getMainFrameID()
	return mf == "" || frameID == mf
}

func (t *actionNavTracker) handleEvent(ev cdpEvent) {
	if ev.SessionID != t.sessionID {
		return
	}
	switch ev.Method {
	case "Page.frameStartedLoading":
		var f struct {
			FrameID string `json:"frameId"`
		}
		if json.Unmarshal(ev.Params, &f) == nil && t.isMainFrame(f.FrameID) {
			t.navStarted = true
		}
	case "Page.navigatedWithinDocument":
		var f struct {
			FrameID string `json:"frameId"`
			URL     string `json:"url"`
		}
		if json.Unmarshal(ev.Params, &f) == nil && t.isMainFrame(f.FrameID) {
			t.sameDocNav = true
			if f.URL != "" {
				t.requestedDocURLs = append(t.requestedDocURLs, f.URL)
			}
		}
	case "Page.frameNavigated":
		var fn struct {
			Frame struct {
				ID       string `json:"id"`
				ParentID string `json:"parentId"`
				URL      string `json:"url"`
			} `json:"frame"`
		}
		if json.Unmarshal(ev.Params, &fn) == nil && (fn.Frame.ParentID == "" || (fn.Frame.ID != "" && t.isMainFrame(fn.Frame.ID))) {
			if t.sess != nil && fn.Frame.ParentID == "" && fn.Frame.ID != "" {
				t.sess.mu.Lock()
				t.sess.mainFrameID = fn.Frame.ID
				t.sess.mu.Unlock()
			}
			t.navStarted = true
			if fn.Frame.URL != "" {
				t.requestedDocURLs = append(t.requestedDocURLs, fn.Frame.URL)
			}
		}
	case "Page.loadEventFired":
		t.loadFired = true
	case "Network.requestWillBeSent":
		var rw struct {
			RequestID string `json:"requestId"`
			FrameID   string `json:"frameId"`
			Type      string `json:"type"`
			Request   struct {
				URL string `json:"url"`
			} `json:"request"`
		}
		if json.Unmarshal(ev.Params, &rw) == nil {
			if rw.RequestID != "" {
				switch rw.Type {
				case "Document", "XHR", "Fetch", "Script":
					t.inFlight[rw.RequestID] = time.Now()
				}
			}
			if rw.Type == "Document" && t.isMainFrame(rw.FrameID) && rw.Request.URL != "" {
				t.requestedDocURLs = append(t.requestedDocURLs, rw.Request.URL)
			}
		}
	case "Network.loadingFinished", "Network.loadingFailed":
		var lf struct {
			RequestID string `json:"requestId"`
		}
		if json.Unmarshal(ev.Params, &lf) == nil && lf.RequestID != "" {
			delete(t.inFlight, lf.RequestID)
		}
	case "Network.responseReceived":
		var rr struct {
			Type     string `json:"type"`
			FrameID  string `json:"frameId"`
			Response struct {
				Status  int               `json:"status"`
				Headers map[string]string `json:"headers"`
			} `json:"response"`
		}
		if json.Unmarshal(ev.Params, &rr) == nil {
			if rr.Type == "Document" && t.isMainFrame(rr.FrameID) && rr.Response.Status > 0 {
				t.docStatus = rr.Response.Status
				for k, v := range rr.Response.Headers {
					t.docHeaders.Set(k, v)
				}
			}
		}
	}
}

func (r *Renderer) checkPendingNavURLs(ctx context.Context, cdp *cdpConn, sess *retainedSession, tracker *actionNavTracker, checked *int) error {
	if rErr := sess.robotsBlockedError(); rErr != nil {
		_ = cdp.call(ctx, tracker.sessionID, "Page.stopLoading", nil, nil)
		return rErr
	}
	for *checked < len(tracker.requestedDocURLs) {
		cand := strings.TrimSpace(tracker.requestedDocURLs[*checked])
		*checked++
		if cand == "" || strings.EqualFold(cand, "about:blank") || strings.HasPrefix(strings.ToLower(cand), "chrome-error://") {
			continue
		}
		u, err := url.Parse(cand)
		if err != nil {
			continue
		}
		if r.allow != nil {
			if aErr := r.allow(u); aErr != nil {
				_ = cdp.call(ctx, tracker.sessionID, "Page.stopLoading", nil, nil)
				return fmt.Errorf("rendered final URL blocked by SSRF policy (%s): %w", politeness.SanitizeURL(u.String()), aErr)
			}
		}
		prevChecked := sess.getLastCheckedURL()
		if r.CheckRobots != nil && u.String() != prevChecked {
			if rErr := r.CheckRobots(ctx, u.String()); rErr != nil {
				_ = cdp.call(ctx, tracker.sessionID, "Page.stopLoading", nil, nil)
				return fmt.Errorf("rendered final URL disallowed by robots.txt: %w", rErr)
			}
			sess.setLastCheckedURL(u.String())
		}
	}
	return nil
}

func waitForActionDOMQuiescence(ctx context.Context, cdp *cdpConn, sess *retainedSession, sessionID string) {
	const js = `new Promise((resolve) => {
		try {
			let lastMut = Date.now();
			const start = lastMut;
			const obs = new MutationObserver(() => { lastMut = Date.now(); });
			if (document.documentElement) {
				obs.observe(document.documentElement, { childList: true, subtree: true, characterData: true });
			}
			const check = () => {
				const now = Date.now();
				if (now - start >= 600 || (now - lastMut >= 160 && now - start >= 120)) {
					obs.disconnect();
					resolve(true);
					return;
				}
				setTimeout(check, 50);
			};
			setTimeout(check, 80);
		} catch {
			resolve(true);
		}
	})`
	var out struct {
		Result struct {
			Value bool `json:"value"`
		} `json:"result"`
	}
	qctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	params := map[string]any{
		"expression":    js,
		"returnByValue": true,
		"awaitPromise":  true,
	}
	if sess != nil {
		ctxID, err := sess.ensureIsolatedWorld(qctx, cdp, sessionID, "", false)
		if err != nil {
			return
		}
		params["contextId"] = ctxID
	}
	_ = cdp.call(qctx, sessionID, "Runtime.evaluate", params, &out)
}

func (r *Renderer) watchActionEventsWindow(
	ctx context.Context,
	cdp *cdpConn,
	sess *retainedSession,
	events <-chan cdpEvent,
	tracker *actionNavTracker,
	checkedIdx *int,
	window time.Duration,
) error {
	if events == nil || window <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(window)
	defer timer.Stop()
	for !tracker.navStarted && !tracker.sameDocNav {
		select {
		case ev := <-events:
			tracker.handleEvent(ev)
			if err := r.checkPendingNavURLs(ctx, cdp, sess, tracker, checkedIdx); err != nil {
				return err
			}
		case <-timer.C:
			return nil
		case <-cdp.closeCh:
			return cdp.crashError("during interact navigation watch")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (r *Renderer) finishActionNavigationIfStarted(
	ctx context.Context,
	cdp *cdpConn,
	sess *retainedSession,
	events <-chan cdpEvent,
	tracker *actionNavTracker,
	checkedIdx *int,
) error {
	if events == nil {
		return nil
	}
	if err := r.checkPendingNavURLs(ctx, cdp, sess, tracker, checkedIdx); err != nil {
		return err
	}
	if tracker.navStarted {
		loadTimer := time.NewTimer(actionNavLoadTimeout)
		guardTick := time.NewTicker(50 * time.Millisecond)
		defer guardTick.Stop()
		for !tracker.loadFired {
			select {
			case ev := <-events:
				tracker.handleEvent(ev)
				if err := r.checkPendingNavURLs(ctx, cdp, sess, tracker, checkedIdx); err != nil {
					loadTimer.Stop()
					return err
				}
			case <-loadTimer.C:
				tracker.loadFired = true
			case <-guardTick.C:
				if rErr := sess.robotsBlockedError(); rErr != nil {
					loadTimer.Stop()
					return rErr
				}
				if sess.blockedByChallenge() != nil {
					loadTimer.Stop()
					return ErrChallengeDetected
				}
			case <-cdp.closeCh:
				loadTimer.Stop()
				return cdp.crashError("during interact Page.loadEventFired wait")
			case <-ctx.Done():
				loadTimer.Stop()
				return ctx.Err()
			}
		}
		loadTimer.Stop()

		// Brief post-load network quiescence (bounded to 1.2s, 200ms quiet window).
		idleDeadline := time.Now().Add(1200 * time.Millisecond)
		idleSince := time.Time{}
		if len(tracker.inFlight) == 0 {
			idleSince = time.Now()
		}
		tick := time.NewTicker(40 * time.Millisecond)
		for {
			now := time.Now()
			for id, started := range tracker.inFlight {
				if now.Sub(started) > staleInFlightTTL {
					delete(tracker.inFlight, id)
				}
			}
			if len(tracker.inFlight) == 0 {
				if idleSince.IsZero() {
					idleSince = now
				}
				if now.Sub(idleSince) >= 200*time.Millisecond {
					break
				}
			} else {
				idleSince = time.Time{}
			}
			if !now.Before(idleDeadline) {
				break
			}
			select {
			case ev := <-events:
				tracker.handleEvent(ev)
				if err := r.checkPendingNavURLs(ctx, cdp, sess, tracker, checkedIdx); err != nil {
					tick.Stop()
					return err
				}
				if len(tracker.inFlight) > 0 {
					idleSince = time.Time{}
				}
			case <-tick.C:
			case <-cdp.closeCh:
				tick.Stop()
				return cdp.crashError("during interact network quiescence")
			case <-ctx.Done():
				tick.Stop()
				return ctx.Err()
			}
		}
		tick.Stop()
		waitForActionDOMQuiescence(ctx, cdp, sess, tracker.sessionID)
		if tracker.docStatus > 0 {
			sess.setResponseMeta(tracker.docStatus, tracker.docHeaders)
		}
		return nil
	}
	if tracker.sameDocNav {
		waitForActionDOMQuiescence(ctx, cdp, sess, tracker.sessionID)
	}
	return nil
}
