package browser

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// CloseSession terminates a retained `interact` browser session immediately (`interact_stop`).
func (r *Renderer) CloseSession(ctx context.Context, sessionID string) bool {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false
	}
	r.mu.Lock()
	sess, ok := r.sessions[sessionID]
	if ok {
		sess.closed = true
		delete(r.sessions, sessionID)
		delete(r.activeByTarget, sess.targetID)
	}
	cdp := r.cdp
	r.mu.Unlock()
	if !ok {
		return false
	}
	sess.stopFetch()
	if cdp != nil && !cdp.isClosed() {
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		closeTab(cctx, cdp, sess.targetID, sess.browserContextID)
		cancel()
	}
	r.mu.Lock()
	if r.taintedByHeaders && r.activeRuns == 0 && len(r.sessions) == 0 {
		r.shutdownLocked()
	}
	r.mu.Unlock()
	return true
}

func (r *Renderer) reapExpiredSessions(ctx context.Context, cdp *cdpConn) {
	now := time.Now()
	var expired []*retainedSession
	r.mu.Lock()
	for id, s := range r.sessions {
		if s.inUse {
			continue
		}
		if now.Sub(s.lastUsed) > sessionIdleTTL {
			s.closed = true
			expired = append(expired, s)
			delete(r.sessions, id)
			delete(r.activeByTarget, s.targetID)
		}
	}
	r.mu.Unlock()
	for _, s := range expired {
		s.stopFetch()
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		closeTab(cctx, cdp, s.targetID, s.browserContextID)
		cancel()
	}
}

func (r *Renderer) countSessionsByOwnerLocked(quotaKey string) int {
	n := 0
	for _, s := range r.sessions {
		if s.quotaKey == quotaKey {
			n++
		}
	}
	return n
}

func (r *Renderer) evictOldestSessionForOwnerLocked(cdp *cdpConn, quotaKey string) bool {
	return r.evictOldestMatchingSessionLocked(cdp, func(s *retainedSession) bool { return s.quotaKey == quotaKey })
}

// makeRoomLocked frees a place for one more kept session of quotaKey and reports whether there is one. An owner at its
// own limit, or in a full pool, gives up its oldest idle session. Only an owner that keeps no session at all may take
// the place of the pool's oldest idle session, so that an owner cannot push the others out by keeping its own sessions
// busy. A session in use is never closed.
func (r *Renderer) makeRoomLocked(cdp *cdpConn, quotaKey string) bool {
	if quotaKey != "" {
		for r.countSessionsByOwnerLocked(quotaKey) >= maxPerOwnerSessions {
			if !r.evictOldestSessionForOwnerLocked(cdp, quotaKey) {
				return false
			}
		}
	}
	if len(r.sessions) < maxActiveSessions {
		return true
	}
	if r.evictOldestSessionForOwnerLocked(cdp, quotaKey) {
		return true
	}
	if r.countSessionsByOwnerLocked(quotaKey) > 0 {
		return false
	}
	return r.evictOldestMatchingSessionLocked(cdp, func(*retainedSession) bool { return true })
}

func (r *Renderer) evictOldestMatchingSessionLocked(cdp *cdpConn, match func(*retainedSession) bool) bool {
	var oldest *retainedSession
	for _, s := range r.sessions {
		if s.inUse || !match(s) {
			continue
		}
		if oldest == nil || s.lastUsed.Before(oldest.lastUsed) {
			oldest = s
		}
	}
	if oldest == nil {
		return false
	}
	oldest.closed = true
	oldest.stopFetch()
	delete(r.sessions, oldest.id)
	delete(r.activeByTarget, oldest.targetID)
	go func(s *retainedSession) {
		cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		closeTab(cctx, cdp, s.targetID, s.browserContextID)
		cancel()
	}(oldest)
	return true
}

func randomSessionID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "efsess_" + hex.EncodeToString(b[:])
}

// wantsTrackerBlocking reports whether third-party trackers are blocked for this task.
func (r *Renderer) wantsTrackerBlocking(task Task) bool {
	return r.hasTrackerList() && (task.BlockTrackers == nil || *task.BlockTrackers)
}

// firstNavigateURL returns the URL of the first navigate action.
func firstNavigateURL(actions []InteractAction) string {
	for _, a := range actions {
		if strings.EqualFold(strings.TrimSpace(a.Type), "navigate") {
			return strings.TrimSpace(a.URL)
		}
	}
	return ""
}

// resumeSession prepares the kept session that the task names for another turn.
func (r *Renderer) resumeSession(ctx context.Context, cdp *cdpConn, task Task) (*retainedSession, error) {
	reqOwner := strings.TrimSpace(task.OwnerKey)
	r.mu.Lock()
	sess, ok := r.sessions[task.SessionID]
	if ok && sess.ownerKey != "" && reqOwner != "" && sess.ownerKey != reqOwner {
		ok = false
	}
	if ok {
		if sess.inUse {
			r.mu.Unlock()
			return nil, fmt.Errorf("browser session %q is currently in use", task.SessionID)
		}
		sess.inUse = true
		sess.lastUsed = time.Now()
	}
	r.mu.Unlock()
	// Reject unknown caller-supplied session IDs rather than accepting attacker-chosen handles.
	if !ok {
		return nil, fmt.Errorf("unknown or expired browser session %q", task.SessionID)
	}
	leased := true
	defer func() {
		if leased {
			sess.clearStepContext()
			r.mu.Lock()
			sess.inUse = false
			sess.lastUsed = time.Now()
			r.mu.Unlock()
		}
	}()
	sess.setStepContext(ctx)
	// Always inspect live Page.getFrameTree on session resume so in-document pushState/replaceState or frame mutations
	// since the previous step are reconciled (failing closed if Page.getFrameTree errors or frame state drifted).
	sess.seedFrameTree(ctx, cdp, true)
	navTarget := strings.TrimSpace(task.URL)
	if navTarget == "" {
		navTarget = firstNavigateURL(task.Actions)
	}
	blockTrackers := r.wantsTrackerBlocking(task)

	sess.mu.Lock()
	if sess.lastCheckedURL != "" || sess.committedDocURL != "" {
		sess.hasCommittedDoc = true
	}
	sess.renderer = r
	sess.blockTrackersStep = blockTrackers
	if navTarget != "" {
		sess.stepTargetURL = navTarget
	} else {
		sess.stepTargetURL = sess.lastCheckedURL
	}
	sess.stepBlockedTrackers = 0
	sess.mu.Unlock()

	if headers := cloneTrimmedHeaders(task.Headers); len(headers) > 0 {
		if err := sess.scopeHeadersToStep(navTarget, headers); err != nil {
			return nil, err
		}
		if err := sess.enableOriginScopedHeaders(ctx, cdp, headers, navTarget != ""); err != nil {
			return nil, err
		}
	} else if navTarget != "" {
		sess.dropHeadersForNavigation(canonicalURLOrigin(navTarget))
	}
	ua, lang := r.resolvedUserAgent(task)
	sess.mu.Lock()
	uaChanged := ua != "" && (sess.activeUserAgent != ua || sess.activeAcceptLanguage != lang)
	if ua != "" {
		sess.activeUserAgent = ua
		sess.activeAcceptLanguage = lang
	}
	cdpSID := sess.cdpSessionID
	sess.mu.Unlock()
	if uaChanged {
		r.overrideUserAgent(ctx, cdp, cdpSID, task)
	}
	if blockTrackers && !sess.isFetchEnabled() {
		if err := sess.ensureFetchInterceptionEnabled(ctx, cdp); err != nil {
			return nil, err
		}
	}
	leased = false
	return sess, nil
}

// scopeHeadersToStep binds the session to the origin that a resumed step's caller headers may go to: that of its
// navigation target, or without one the origin that already has the same headers.
func (s *retainedSession) scopeHeadersToStep(navTarget string, headers map[string]string) error {
	if navTarget == "" {
		s.mu.Lock()
		hasInit := s.initialOrigin != ""
		s.mu.Unlock()
		if !hasInit {
			return errors.New("cannot scope request headers: session has no canonical http(s) origin")
		}
		if !s.canReuseActiveHeadersWithoutNavigation(headers) {
			return errors.New("cannot attach custom headers to resumed session without an explicit navigation target")
		}
		return nil
	}
	origin := canonicalURLOrigin(navTarget)
	if origin == "" {
		return errors.New("cannot scope request headers: navigation target has no canonical http(s) origin")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prevOrigin := s.initialOrigin
	s.initialOrigin = origin
	s.everHadExtraHeaders = true
	if prevOrigin == origin {
		return nil
	}
	s.injectedReqs = nil
	s.injectedOrder = nil
	s.navChainReqID = ""
	if prevOrigin != "" {
		// Mark the currently loaded previous-origin document tainted until the new navigation commits.
		s.redirectedCrossOrigin = true
		if s.mainFrameID != "" {
			s.setFrameTaintedLocked(s.mainFrameID, true)
		}
	}
	return nil
}

// dropHeadersForNavigation prepares a resumed step that navigates to navOrigin without caller headers.
func (s *retainedSession) dropHeadersForNavigation(navOrigin string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.everHadExtraHeaders && !s.hasExtraHeaders {
		if navOrigin != "" {
			s.initialOrigin = navOrigin
			s.redirectedCrossOrigin = false
		}
		return
	}
	s.extraHeaders = nil
	s.pendingStepHeaders = nil
	s.hasExtraHeaders = false
	s.headersBoundOnHarnessCommit = false
	if s.initialOrigin != "" && navOrigin != s.initialOrigin {
		s.redirectedCrossOrigin = true
	}
}

// viewport returns the window size and pixel ratio for a new tab.
func (t Task) viewport() (width, height int, pixelRatio float64) {
	defaultWidth, defaultHeight, pixelRatio := 1366, 900, 1.0
	if t.Mobile {
		defaultWidth, defaultHeight, pixelRatio = 390, 844, 2.0
	}
	width, height = t.ViewportWidth, t.ViewportHeight
	if width <= 0 {
		width = defaultWidth
	}
	if height <= 0 {
		height = defaultHeight
	}
	return min(width, maxScreenshotWidth), min(height, maxScreenshotHeight), pixelRatio
}

// closeTabCallTimeout bounds each of the two commands that close a tab.
const closeTabCallTimeout = 3 * time.Second

// closeTab closes a tab and its browser context. Each command has a deadline of its own and ignores the caller's
// cancellation: a caller that has given up, or a slow first command, must not leave the tab or its context open.
func closeTab(ctx context.Context, cdp *cdpConn, targetID, browserContextID string) {
	for _, cmd := range []struct {
		method string
		params map[string]any
	}{
		{"Target.closeTarget", map[string]any{"targetId": targetID}},
		{"Target.disposeBrowserContext", map[string]any{"browserContextId": browserContextID}},
	} {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTabCallTimeout)
		_ = cdp.call(cctx, "", cmd.method, cmd.params, nil)
		cancel()
	}
}

func disposeBrowserContext(ctx context.Context, cdp *cdpConn, browserContextID string) {
	_ = cdp.call(ctx, "", "Target.disposeBrowserContext", map[string]any{"browserContextId": browserContextID}, nil)
}

// openTab creates an empty tab in a browser context of its own and attaches to it.
func openTab(ctx context.Context, cdp *cdpConn, width, height int, keep, requireDownloadDeny bool) (contextID, targetID, cdpSessionID string, err error) {
	var bcOut struct {
		BrowserContextID string `json:"browserContextId"`
	}
	if err := cdp.call(ctx, "", "Target.createBrowserContext", map[string]any{"disposeOnDetach": !keep}, &bcOut); err != nil {
		return "", "", "", fmt.Errorf("create browser context: %w", err)
	}
	if err := cdp.call(ctx, "", "Browser.setDownloadBehavior", map[string]any{
		"behavior":         "deny",
		"browserContextId": bcOut.BrowserContextID,
	}, nil); err != nil && requireDownloadDeny {
		disposeBrowserContext(context.Background(), cdp, bcOut.BrowserContextID)
		return "", "", "", fmt.Errorf("configure context download policy: %w", err)
	}
	var tgtOut struct {
		TargetID string `json:"targetId"`
	}
	if err := cdp.call(ctx, "", "Target.createTarget", map[string]any{
		"url":              "about:blank",
		"browserContextId": bcOut.BrowserContextID,
		"width":            width,
		"height":           height,
	}, &tgtOut); err != nil {
		disposeBrowserContext(context.Background(), cdp, bcOut.BrowserContextID)
		return "", "", "", fmt.Errorf("create target: %w", err)
	}
	var attOut struct {
		SessionID string `json:"sessionId"`
	}
	if err := cdp.call(ctx, "", "Target.attachToTarget", map[string]any{
		"targetId": tgtOut.TargetID,
		"flatten":  true,
	}, &attOut); err != nil {
		closeTab(context.Background(), cdp, tgtOut.TargetID, bcOut.BrowserContextID)
		return "", "", "", fmt.Errorf("attach target: %w", err)
	}
	return bcOut.BrowserContextID, tgtOut.TargetID, attOut.SessionID, nil
}

// openSession opens a tab for a task that does not resume one, and sets up its viewport, user agent, caller headers
// and tracker blocking.
func (r *Renderer) openSession(ctx context.Context, cdp *cdpConn, task Task) (*retainedSession, error) {
	ownerKey := strings.TrimSpace(task.OwnerKey)
	quotaKey := strings.TrimSpace(task.QuotaKey)
	if quotaKey == "" {
		quotaKey = ownerKey
	}
	if task.KeepSession && !task.CloseSession {
		r.mu.Lock()
		hasRoom := r.makeRoomLocked(cdp, quotaKey)
		r.mu.Unlock()
		if !hasRoom {
			return nil, ErrSessionPoolFull
		}
	}

	width, height, pixelRatio := task.viewport()
	contextID, targetID, cdpSessionID, err := openTab(ctx, cdp, width, height, task.KeepSession, r.remoteWS == "")
	if err != nil {
		return nil, err
	}

	targetURL := task.URL
	if targetURL == "" {
		targetURL = firstNavigateURL(task.Actions)
	}
	origin := canonicalURLOrigin(targetURL)
	headers := cloneTrimmedHeaders(task.Headers)
	if len(headers) > 0 && origin == "" {
		closeTab(context.Background(), cdp, targetID, contextID)
		return nil, errors.New("cannot scope request headers: navigation target has no canonical http(s) origin")
	}
	blockTrackers := r.wantsTrackerBlocking(task)
	ua, lang := r.resolvedUserAgent(task)
	sess := &retainedSession{
		id:                   randomSessionID(),
		ownerKey:             ownerKey,
		quotaKey:             quotaKey,
		inUse:                true,
		browserContextID:     contextID,
		targetID:             targetID,
		cdpSessionID:         cdpSessionID,
		viewportWidth:        width,
		viewportHeight:       height,
		deviceScaleFactor:    pixelRatio,
		activeUserAgent:      ua,
		activeAcceptLanguage: lang,
		initialOrigin:        origin,
		hasExtraHeaders:      len(headers) > 0,
		everHadExtraHeaders:  len(headers) > 0,
		renderer:             r,
		blockTrackersStep:    blockTrackers,
		stepTargetURL:        targetURL,
		stepCtx:              context.WithoutCancel(ctx),
		lastUsed:             time.Now(),
		lastHeaders:          make(http.Header),
	}

	r.mu.Lock()
	if r.activeByTarget == nil {
		r.activeByTarget = make(map[string]*retainedSession)
	}
	r.activeByTarget[targetID] = sess
	r.mu.Unlock()

	_ = cdp.call(ctx, cdpSessionID, "Page.enable", nil, nil)
	_ = cdp.call(ctx, cdpSessionID, "Network.enable", nil, nil)
	_ = cdp.call(ctx, cdpSessionID, "Network.setBypassServiceWorker", map[string]any{"bypass": true}, nil)
	_ = cdp.call(ctx, cdpSessionID, "Runtime.enable", nil, nil)
	sess.startEventObserver(cdp)
	_ = cdp.call(ctx, cdpSessionID, "Target.setAutoAttach", map[string]any{
		"autoAttach":             true,
		"waitForDebuggerOnStart": true,
		"flatten":                true,
	}, nil)
	sess.seedFrameTree(ctx, cdp)

	if task.Mobile || task.ViewportWidth > 0 || task.ViewportHeight > 0 {
		_ = cdp.call(ctx, cdpSessionID, "Emulation.setDeviceMetricsOverride", map[string]any{
			"width":             width,
			"height":            height,
			"deviceScaleFactor": pixelRatio,
			"mobile":            task.Mobile,
		}, nil)
	}
	r.overrideUserAgent(ctx, cdp, cdpSessionID, task)

	if len(headers) > 0 {
		if err := sess.enableOriginScopedHeaders(ctx, cdp, headers); err != nil {
			sess.stopFetch()
			r.mu.Lock()
			delete(r.activeByTarget, targetID)
			r.mu.Unlock()
			closeTab(context.Background(), cdp, targetID, contextID)
			return nil, err
		}
	} else if blockTrackers {
		if err := sess.ensureFetchInterceptionEnabled(ctx, cdp); err != nil {
			sess.stopFetch()
			r.mu.Lock()
			delete(r.activeByTarget, targetID)
			r.mu.Unlock()
			closeTab(context.Background(), cdp, targetID, contextID)
			return nil, err
		}
	}
	return sess, nil
}

func (r *Renderer) resolvedUserAgent(task Task) (string, string) {
	ua := strings.TrimSpace(task.UserAgent)
	if ua == "" {
		ua = r.userAgent
	}
	acceptLang := strings.TrimSpace(task.AcceptLanguage)
	if acceptLang == "" {
		acceptLang = "en-US,en;q=0.9"
	}
	return ua, acceptLang
}

func (r *Renderer) overrideUserAgent(ctx context.Context, cdp *cdpConn, cdpSessionID string, task Task) {
	ua, acceptLang := r.resolvedUserAgent(task)
	if ua == "" {
		return
	}
	_ = cdp.call(ctx, cdpSessionID, "Network.setUserAgentOverride", map[string]any{
		"userAgent":      ua,
		"acceptLanguage": acceptLang,
	}, nil)
}

// leaveSession closes the session's tab at the end of a turn, or keeps it for the next one.
// It reports whether the session was retained in the pool.
func (r *Renderer) leaveSession(cdp *cdpConn, sess *retainedSession, closeIt bool) bool {
	sess.clearUncommittedStepHeaders()
	sess.clearStepContext()
	closeNow := func() {
		sess.stopFetch()
		r.mu.Lock()
		sess.inUse = false
		sess.closed = true
		delete(r.sessions, sess.id)
		delete(r.activeByTarget, sess.targetID)
		r.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		closeTab(ctx, cdp, sess.targetID, sess.browserContextID)
	}
	if closeIt {
		closeNow()
		return false
	}
	r.mu.Lock()
	sess.inUse = false
	if sess.closed {
		r.mu.Unlock()
		return false
	}
	if _, alreadyPresent := r.sessions[sess.id]; !alreadyPresent && !r.makeRoomLocked(cdp, sess.quotaKey) {
		r.mu.Unlock()
		closeNow()
		return false
	}
	sess.lastUsed = time.Now()
	r.sessions[sess.id] = sess
	r.mu.Unlock()
	return true
}
