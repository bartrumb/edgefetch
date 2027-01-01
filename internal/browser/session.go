package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

type retainedSession struct {
	mu                          sync.Mutex
	closed                      bool // guarded by Renderer.mu
	inUse                       bool // guarded by Renderer.mu
	id                          string
	ownerKey                    string
	quotaKey                    string           // whose limit on kept sessions this one counts against
	isolatedWorlds              map[string]int64 // "<cdpSessionID>|<frameID>" -> isolated world executionContextId
	browserContextID            string
	targetID                    string
	cdpSessionID                string
	mainFrameID                 string
	challengeGuardOn            bool              // Document responses are paused even though requests are not
	docRequestGuardOn           bool              // Document requests are paused for pre-flight robots.txt checks
	subresourceRobotsGuardOn    bool              // All requests are paused so subresources are checked against robots.txt
	challenge                   *blockedChallenge // set once a top-level document was refused as a bot challenge
	robotsBlockedErr            error             // set when a paused top-level Document request was refused by robots.txt/SSRF
	viewportWidth               int
	viewportHeight              int
	deviceScaleFactor           float64
	activeUserAgent             string
	activeAcceptLanguage        string
	frameOrigins                map[string]string // frameId -> canonical committed origin (bounded <= 256; evicted on detach & cleared on main commit)
	childFrames                 map[string]string // frameId -> parentFrameId (non-empty for every child/grandchild frame; bounded <= 256)
	frameTainted                map[string]bool   // frameId -> true once tainted (reset ONLY when new top-level document commits on mainFrameID)
	taintedNetReqs              map[string]bool   // Network.RequestId -> true when documentURL/initiator is non-bound (blob:, data:, about:, cross-origin)
	taintedNetSaturated         bool              // sticky fail-closed flag when taintedNetReqs reaches maxSessionNetEntries within a navigation
	crossOriginNetReqs          map[string]bool   // Network.RequestId -> true when initiator/documentURL is cross-origin or non-http(s)
	crossOriginNetSaturated     bool              // sticky fail-closed flag when crossOriginNetReqs reaches maxSessionNetEntries within a navigation
	reqLoaderIDs                map[string]string // Network.RequestId -> loaderId from Network.requestWillBeSent
	scriptInitiatedReqs         map[string]bool   // Network.RequestId -> true when initiated by script/non-harness context
	noReferrerReqs              map[string]bool   // Network.RequestId -> true when request referrerPolicy is "no-referrer"
	reqMetaOrder                []string          // bounded FIFO ring of requestIds across reqLoaderIDs/reqDocURLs/scriptInitiatedReqs/noReferrerReqs
	injectedOrder               []string          // bounded FIFO ring of requestIds in injectedReqs
	sawUninjectedSubdoc         bool              // true once any non-harness Document load or child frame occurred
	hasCommittedDoc             bool              // true once a document committed on mainFrameID (or session was resumed from an earlier step)
	committedLoaderID           string            // loaderId of the currently committed top-level document on mainFrameID
	committedDocURL             string            // canonical fragment-stripped URL of the currently committed top-level document
	hasHarnessCommittedDoc      bool              // true ONLY while the committed top-level document came from a harness Page.navigate
	harnessCommittedURL         string            // fragment-stripped URL committed by harness Page.navigate
	harnessCommittedLoaderID    string            // loaderId committed by harness Page.navigate
	headersBoundOnHarnessCommit bool              // true ONLY if extraHeaders were active when the current harness Page.navigate committed
	stepRotated                 bool              // true once a second or later top-level navigation begins/commits on this session
	staleStepDocURLs            map[string]bool   // retired committedDocURLs from prior session steps (blocks late pagehide/unload beacons)
	reqDocURLs                  map[string]string // Network.RequestId -> fragment-stripped documentURL from Network.requestWillBeSent
	netNotifyCh                 chan struct{}     // closed & nilled on Network.requestWillBeSent to wake paused subresources awaiting loaderId proof
	pendingNavLoaderID          string            // loaderId of the in-flight harness Page.navigate before commit
	pendingStepHeaders          map[string]string // staged next-step headers promoted to extraHeaders ONLY when Page.frameNavigated commits
	pendingNavCrossOrigin       bool              // true if the in-flight harness navigation took a cross-origin redirect before commit
	awaitingHarnessDocNav       bool              // true ONLY between expectHarnessNavigation and that single top-level Document requestPaused
	awaitingHarnessCommit       bool              // true ONLY between expectHarnessNavigation and that single top-level Page.frameNavigated commit
	harnessNavURL               string            // URL the harness passed to Page.navigate and has not yet seen paused
	navChainReqID               string            // Fetch requestId of the harness navigation (follows same-origin HTTP 3xx redirects)
	injectedReqs                map[string]bool   // Fetch requestIds that received the task headers (redirect-chain provenance)
	initialOrigin               string
	redirectedCrossOrigin       bool
	lastCheckedURL              string
	hasExtraHeaders             bool
	everHadExtraHeaders         bool
	extraHeaders                map[string]string
	renderer                    *Renderer
	blockTrackersStep           bool
	stepTargetURL               string
	stepBlockedTrackers         int
	observerStarted             bool
	observerOverflowed          bool
	fetchEnabled                bool
	stopFetchOnce               sync.Once
	stopFetchCh                 chan struct{}
	stepCtx                     context.Context
	lastUsed                    time.Time
	lastStatus                  int
	lastHeaders                 http.Header
	elementRefs                 map[int]elementRef // `observe` ref -> backendNodeId (cleared on top-level commit, frame commit/detach, or next observe)
	elementRefsEpoch            int                // incremented by every `observe`; > 0 means refs were issued at least once
	oopifSessions               map[string]string  // cross-origin iframe targetId/frameId -> flattened child CDP sessionId (bounded <= 64)
	workerSessions              map[string]string  // flattened child CDP sessionId of a worker, shared worker or service worker -> its targetId (bounded <= 64)
}

func (s *retainedSession) noteOOPIFAttached(targetID, childSID string) {
	if s == nil || targetID == "" || childSID == "" {
		return
	}
	s.mu.Lock()
	if s.oopifSessions == nil {
		s.oopifSessions = make(map[string]string)
	}
	if len(s.oopifSessions) < 64 {
		s.oopifSessions[targetID] = childSID
	}
	s.mu.Unlock()
}

func (s *retainedSession) noteOOPIFDetached(targetID, childSID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if targetID != "" && s.oopifSessions != nil {
		if sid := s.oopifSessions[targetID]; sid != "" {
			s.dropElementRefsForCDPSessionLocked(sid)
		}
		delete(s.oopifSessions, targetID)
		s.dropElementRefsForFrameLocked(targetID)
	}
	if childSID != "" {
		for k, v := range s.oopifSessions {
			if v == childSID {
				delete(s.oopifSessions, k)
				s.dropElementRefsForFrameLocked(k)
			}
		}
		s.dropElementRefsForCDPSessionLocked(childSID)
	}
	s.mu.Unlock()
}

// noteWorkerAttached records a worker's CDP session and reports whether there was room for it. The key is the CDP
// session, not the target: a service worker can be attached both under its page and under the browser, and each of those
// sessions pauses requests that need an answer.
func (s *retainedSession) noteWorkerAttached(targetID, childSID string) bool {
	if s == nil || childSID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workerSessions == nil {
		s.workerSessions = make(map[string]string)
	}
	if _, known := s.workerSessions[childSID]; !known && len(s.workerSessions) >= 64 {
		return false
	}
	s.workerSessions[childSID] = targetID
	return true
}

// noteWorkerDetached forgets one worker session. A detach event that names only the target ends all its sessions.
func (s *retainedSession) noteWorkerDetached(targetID, childSID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if childSID != "" {
		delete(s.workerSessions, childSID)
	} else if targetID != "" {
		for sid, tid := range s.workerSessions {
			if tid == targetID {
				delete(s.workerSessions, sid)
			}
		}
	}
	s.mu.Unlock()
}

// guardWorkerTarget prepares a worker that Chromium holds at its first statement, then lets it run. A dedicated worker
// has no Fetch domain: its requests are paused on the session of the frame that owns it. Service and shared workers send
// requests of their own, so they run only once their requests are paused, whenever robots.txt is checked or trackers are
// blocked. One that cannot be paused stays stopped.
func (s *retainedSession) guardWorkerTarget(cdp *cdpConn, targetType, targetID, childSID string) {
	if s == nil || cdp == nil || childSID == "" {
		return
	}
	tracked := s.noteWorkerAttached(targetID, childSID)
	s.mu.Lock()
	pauseRequests := s.blockTrackersStep || (s.renderer != nil && s.renderer.CheckRobots != nil)
	ua := s.activeUserAgent
	lang := s.activeAcceptLanguage
	s.mu.Unlock()
	ownRequests := targetType != "worker"
	go func() {
		if pauseRequests {
			err := errors.New("worker session table is full")
			if tracked {
				err = callChildTarget(cdp, childSID, "Fetch.enable", map[string]any{
					"patterns": []map[string]any{{"urlPattern": "*"}},
				})
			}
			if err != nil && ownRequests {
				return
			}
		}
		_ = callChildTarget(cdp, childSID, "Target.setAutoAttach", map[string]any{
			"autoAttach":             true,
			"waitForDebuggerOnStart": true,
			"flatten":                true,
		})
		if ua != "" {
			// A service worker answers Network commands only once it runs, so this one is sent without waiting.
			pctx, pcancel := context.WithTimeout(context.Background(), childTargetCallTimeout)
			_ = cdp.post(pctx, childSID, "Network.setUserAgentOverride", map[string]any{
				"userAgent":      ua,
				"acceptLanguage": lang,
			})
			pcancel()
		}
		_ = callChildTarget(cdp, childSID, "Runtime.runIfWaitingForDebugger", nil)
	}()
}

// childTargetCallTimeout bounds one setup command to a frame or worker that has just been attached.
const childTargetCallTimeout = 2 * time.Second

// callChildTarget sends one setup command with a deadline of its own, so a slow command cannot use up the time of the
// commands after it.
func callChildTarget(cdp *cdpConn, childSID, method string, params map[string]any) error {
	ctx, cancel := context.WithTimeout(context.Background(), childTargetCallTimeout)
	defer cancel()
	var p any
	if params != nil {
		p = params
	}
	return cdp.call(ctx, childSID, method, p, nil)
}

func (s *retainedSession) isChildSession(cdpSID string) bool {
	if s == nil || cdpSID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.oopifSessions {
		if v == cdpSID {
			return true
		}
	}
	_, isWorker := s.workerSessions[cdpSID]
	return isWorker
}

func (s *retainedSession) setStepContext(ctx context.Context) {
	if s == nil {
		return
	}
	var base context.Context
	if ctx != nil {
		base = context.WithoutCancel(ctx)
	}
	s.mu.Lock()
	s.stepCtx = base
	s.mu.Unlock()
}

func (s *retainedSession) clearStepContext() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.stepCtx = nil
	s.mu.Unlock()
}

func (s *retainedSession) stepBaseContext() context.Context {
	if s == nil {
		return context.Background()
	}
	s.mu.Lock()
	base := s.stepCtx
	s.mu.Unlock()
	if base == nil {
		return context.Background()
	}
	return base
}

func (s *retainedSession) noteEventObserverOverflow() {
	if s == nil {
		return
	}
	overflowErr := errors.New("browser session event queue overflowed; failing closed")
	s.mu.Lock()
	s.observerOverflowed = true
	s.redirectedCrossOrigin = true
	s.taintedNetSaturated = true
	s.crossOriginNetSaturated = true
	s.hasHarnessCommittedDoc = false
	s.headersBoundOnHarnessCommit = false
	if s.mainFrameID != "" {
		s.setFrameTaintedLocked(s.mainFrameID, true)
	}
	if s.robotsBlockedErr == nil {
		s.robotsBlockedErr = overflowErr
	}
	s.mu.Unlock()
}

func (s *retainedSession) isObserverOverflowed() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.observerOverflowed
}

func isSessionObserverMethod(method string) bool {
	switch method {
	case "Target.attachedToTarget",
		"Target.detachedFromTarget",
		"Page.frameAttached",
		"Page.frameNavigated",
		"Page.navigatedWithinDocument",
		"Page.frameDetached",
		"Page.downloadWillBegin",
		"Network.requestWillBeSent",
		"Network.responseReceived",
		"Network.loadingFailed",
		"Fetch.requestPaused":
		return true
	}
	return false
}

func (s *retainedSession) snapshotOOPIFSessions() map[string]string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.oopifSessions) == 0 {
		return nil
	}
	cp := make(map[string]string, len(s.oopifSessions))
	for k, v := range s.oopifSessions {
		cp[k] = v
	}
	return cp
}

func canonicalURLOrigin(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "https" && scheme != "http" {
		return ""
	}
	host := politeness.CanonicalHost(u.Hostname())
	if host == "" {
		return ""
	}
	port := strings.TrimSpace(u.Port())
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	} else {
		pNum, pErr := strconv.Atoi(port)
		if pErr != nil || pNum < 1 || pNum > 65535 {
			return ""
		}
		port = strconv.Itoa(pNum)
	}
	return scheme + "://" + host + ":" + port
}

func (s *retainedSession) stopFetch() {
	if s == nil {
		return
	}
	s.mu.Lock()
	ch := s.stopFetchCh
	s.mu.Unlock()
	if ch != nil {
		s.stopFetchOnce.Do(func() {
			close(ch)
		})
	}
}

func stripURLFragment(raw string) string {
	s := strings.TrimSpace(raw)
	if i := strings.IndexByte(s, '#'); i >= 0 {
		s = s[:i]
	}
	return s
}

func cloneTrimmedHeaders(hdrs map[string]string) map[string]string {
	if len(hdrs) == 0 {
		return nil
	}
	cloned := make(map[string]string, len(hdrs))
	for k, v := range hdrs {
		if tk := strings.TrimSpace(k); tk != "" {
			cloned[tk] = v
		}
	}
	if len(cloned) == 0 {
		return nil
	}
	return cloned
}

func sameHeaderMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		bv, ok := b[k]
		if !ok || bv != v {
			return false
		}
	}
	return true
}

func (s *retainedSession) ensureFetchInterceptionEnabled(ctx context.Context, cdp *cdpConn) error {
	if s == nil || cdp == nil {
		return nil
	}
	s.startEventObserver(cdp)
	s.mu.Lock()
	needEnable := !s.fetchEnabled
	if needEnable {
		s.fetchEnabled = true
	}
	cdpSID := s.cdpSessionID
	s.mu.Unlock()
	if !needEnable {
		return nil
	}
	if err := cdp.call(ctx, cdpSID, "Fetch.enable", map[string]any{
		"patterns": fetchPatterns(true, false),
	}, nil); err != nil {
		s.mu.Lock()
		s.fetchEnabled = false
		s.mu.Unlock()
		return fmt.Errorf("enable CDP Fetch domain: %w", err)
	}
	s.enableFetchOnOOPIFs(ctx, cdp)
	s.seedFrameTree(ctx, cdp)
	return nil
}

// enableFetchOnOOPIFs pauses the requests of the frames and workers that are already attached. A dedicated worker
// refuses the command; its requests are paused with those of its frame.
func (s *retainedSession) enableFetchOnOOPIFs(ctx context.Context, cdp *cdpConn) {
	s.mu.Lock()
	signDocs := s.docRequestGuardOn || (s.renderer != nil && s.renderer.signsDocuments())
	pauseWorkers := s.blockTrackersStep || (s.renderer != nil && s.renderer.CheckRobots != nil)
	oopifs := make([]string, 0, len(s.oopifSessions))
	for _, sid := range s.oopifSessions {
		if sid != "" {
			oopifs = append(oopifs, sid)
		}
	}
	workers := make([]string, 0, len(s.workerSessions))
	if pauseWorkers {
		for sid := range s.workerSessions {
			workers = append(workers, sid)
		}
	}
	s.mu.Unlock()
	for _, childSID := range oopifs {
		_ = cdp.call(ctx, childSID, "Fetch.enable", map[string]any{
			"patterns": fetchPatterns(true, signDocs),
		}, nil)
	}
	for _, workerSID := range workers {
		_ = cdp.call(ctx, workerSID, "Fetch.enable", map[string]any{
			"patterns": []map[string]any{{"urlPattern": "*"}},
		}, nil)
	}
}

func (s *retainedSession) startEventObserver(cdp *cdpConn) {
	if s == nil || cdp == nil {
		return
	}
	s.mu.Lock()
	if s.observerStarted {
		s.mu.Unlock()
		return
	}
	s.observerStarted = true
	if s.stopFetchCh == nil {
		s.stopFetchCh = make(chan struct{})
	}
	stopCh := s.stopFetchCh
	cdpSID := s.cdpSessionID
	s.mu.Unlock()

	obsEvents, obsUnsub := cdp.subscribeFiltered(512, func(ev cdpEvent) bool {
		if ev.SessionID == cdpSID {
			return isSessionObserverMethod(ev.Method)
		}
		if s.isChildSession(ev.SessionID) {
			return ev.Method == "Target.attachedToTarget" ||
				ev.Method == "Target.detachedFromTarget" ||
				ev.Method == "Fetch.requestPaused"
		}
		return false
	}, s.noteEventObserverOverflow)
	go func() {
		defer obsUnsub()
		for {
			select {
			case <-stopCh:
				return
			case <-cdp.closeCh:
				return
			case ev := <-obsEvents:
				if ev.Method == "Target.attachedToTarget" && (ev.SessionID == cdpSID || s.isChildSession(ev.SessionID)) {
					var att struct {
						SessionID  string `json:"sessionId"`
						TargetInfo struct {
							TargetID string `json:"targetId"`
							Type     string `json:"type"`
						} `json:"targetInfo"`
					}
					if json.Unmarshal(ev.Params, &att) == nil && att.SessionID != "" {
						switch att.TargetInfo.Type {
						case "iframe":
							if att.TargetInfo.TargetID != "" {
								s.noteOOPIFAttached(att.TargetInfo.TargetID, att.SessionID)
							}
							s.mu.Lock()
							checkRobots := s.renderer != nil && s.renderer.CheckRobots != nil
							signChildDocs := s.docRequestGuardOn || (s.renderer != nil && s.renderer.signsDocuments())
							enableChildFetch := checkRobots || s.blockTrackersStep || s.fetchEnabled || (s.renderer != nil && s.renderer.signsDocuments())
							childUA := s.activeUserAgent
							childLang := s.activeAcceptLanguage
							s.mu.Unlock()
							go func(childSID string, childFetch, mustPause, signDocs bool, ua, lang string) {
								// Fetch comes first and has a deadline of its own: the frame must not run with its requests
								// unchecked because an earlier command was slow.
								if childFetch {
									err := callChildTarget(cdp, childSID, "Fetch.enable", map[string]any{
										"patterns": fetchPatterns(true, signDocs),
									})
									if err != nil && mustPause {
										return
									}
								}
								ectx, ecancel := context.WithTimeout(context.Background(), 2*time.Second)
								defer ecancel()
								defer func() {
									rctx, rcancel := context.WithTimeout(context.Background(), 2*time.Second)
									_ = cdp.call(rctx, childSID, "Runtime.runIfWaitingForDebugger", nil, nil)
									rcancel()
								}()
								_ = cdp.call(ectx, childSID, "Page.enable", nil, nil)
								_ = cdp.call(ectx, childSID, "DOM.enable", nil, nil)
								_ = cdp.call(ectx, childSID, "Runtime.enable", nil, nil)
								_ = cdp.call(ectx, childSID, "Network.enable", nil, nil)
								_ = cdp.call(ectx, childSID, "Network.setBypassServiceWorker", map[string]any{"bypass": true}, nil)
								if ua != "" {
									_ = cdp.call(ectx, childSID, "Network.setUserAgentOverride", map[string]any{
										"userAgent":      ua,
										"acceptLanguage": lang,
									}, nil)
								}
								_ = cdp.call(ectx, childSID, "Target.setAutoAttach", map[string]any{
									"autoAttach":             true,
									"waitForDebuggerOnStart": true,
									"flatten":                true,
								}, nil)
							}(att.SessionID, enableChildFetch, checkRobots, signChildDocs, childUA, childLang)
						case "worker", "shared_worker", "service_worker":
							s.guardWorkerTarget(cdp, att.TargetInfo.Type, att.TargetInfo.TargetID, att.SessionID)
						default:
							go func(childSID string) {
								rctx, rcancel := context.WithTimeout(context.Background(), 2*time.Second)
								_ = cdp.call(rctx, childSID, "Runtime.runIfWaitingForDebugger", nil, nil)
								rcancel()
							}(att.SessionID)
						}
					}
					continue
				}
				if ev.Method == "Target.detachedFromTarget" && (ev.SessionID == cdpSID || s.isChildSession(ev.SessionID)) {
					var det struct {
						SessionID string `json:"sessionId"`
						TargetID  string `json:"targetId"`
					}
					if json.Unmarshal(ev.Params, &det) == nil {
						s.noteOOPIFDetached(det.TargetID, det.SessionID)
						s.noteWorkerDetached(det.TargetID, det.SessionID)
					}
					continue
				}
				if ev.SessionID != cdpSID {
					if ev.Method == "Fetch.requestPaused" && s.isChildSession(ev.SessionID) {
						s.handleOOPIFRequestPaused(cdp, ev.SessionID, ev.Params)
					}
					continue
				}
				switch ev.Method {
				case "Page.frameAttached":
					s.noteFrameAttached(ev.Params)
				case "Page.frameNavigated":
					s.noteFrameNavigated(ev.Params)
				case "Page.navigatedWithinDocument":
					s.noteNavigatedWithinDocument(ev.Params)
				case "Page.frameDetached":
					s.noteFrameDetached(ev.Params)
				case "Page.downloadWillBegin":
					s.noteDownloadWillBegin(cdp, ev.Params)
				case "Network.requestWillBeSent":
					s.noteNetworkRequestWillBeSent(ev.Params)
				case "Network.responseReceived":
					s.noteNetworkResponseReceived(ev.Params)
				case "Network.loadingFailed":
					s.noteNetworkLoadingFailed(ev.Params)
				case "Fetch.requestPaused":
					if !s.handleResponsePaused(cdp, ev.Params) {
						if s.isFetchEnabled() {
							s.handleRequestPaused(cdp, ev.Params)
						} else {
							s.continueGuardedRequest(cdp, ev.Params)
						}
					}
				}
			}
		}
	}()
}

func (s *retainedSession) canReuseActiveHeadersWithoutNavigation(hdrs map[string]string) bool {
	if s == nil || len(hdrs) == 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasExtraHeaders || s.pendingStepHeaders != nil || !sameHeaderMap(s.extraHeaders, hdrs) {
		return false
	}
	if s.initialOrigin == "" || s.redirectedCrossOrigin {
		return false
	}
	if s.mainFrameID != "" && s.frameTainted != nil && s.frameTainted[s.mainFrameID] {
		return false
	}
	if s.hasCommittedDoc && (!s.hasHarnessCommittedDoc || !s.headersBoundOnHarnessCommit) {
		return false
	}
	return true
}

func (s *retainedSession) clearUncommittedStepHeaders() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.pendingStepHeaders = nil
	s.mu.Unlock()
}

func (s *retainedSession) enableOriginScopedHeaders(ctx context.Context, cdp *cdpConn, hdrs map[string]string, stageUntilNavCommit ...bool) error {
	if s == nil || len(hdrs) == 0 {
		return nil
	}
	cloned := cloneTrimmedHeaders(hdrs)
	if len(cloned) == 0 {
		return nil
	}

	s.startEventObserver(cdp)

	stageReq := len(stageUntilNavCommit) > 0 && stageUntilNavCommit[0]
	s.mu.Lock()
	if s.hasCommittedDoc {
		reuseActive := !stageReq && s.hasExtraHeaders && s.pendingStepHeaders == nil &&
			sameHeaderMap(s.extraHeaders, cloned) && !s.redirectedCrossOrigin &&
			(s.mainFrameID == "" || !s.frameTainted[s.mainFrameID]) &&
			s.hasHarnessCommittedDoc && s.headersBoundOnHarnessCommit
		if reuseActive {
			s.extraHeaders = cloned
		} else {
			// Stage newly-attached or changed headers until a harness-initiated Page.navigate commits on initialOrigin,
			// and taint the pre-existing document so neither headers nor capturedJson can leak from an unchosen page.
			s.pendingStepHeaders = cloned
			s.extraHeaders = nil
			s.headersBoundOnHarnessCommit = false
			s.redirectedCrossOrigin = true
			if s.mainFrameID != "" {
				s.setFrameTaintedLocked(s.mainFrameID, true)
			}
		}
	} else {
		s.extraHeaders = cloned
		s.pendingStepHeaders = nil
	}
	s.hasExtraHeaders = true
	s.everHadExtraHeaders = true
	needEnable := !s.fetchEnabled
	if needEnable {
		s.fetchEnabled = true
	}
	cdpSID := s.cdpSessionID
	s.mu.Unlock()

	if !needEnable {
		return nil
	}

	if err := cdp.call(ctx, cdpSID, "Fetch.enable", map[string]any{
		"patterns": fetchPatterns(true, false),
	}, nil); err != nil {
		s.mu.Lock()
		s.fetchEnabled = false
		s.pendingStepHeaders = nil
		s.mu.Unlock()
		return fmt.Errorf("enable origin-scoped Fetch interception: %w", err)
	}
	s.enableFetchOnOOPIFs(ctx, cdp)
	s.seedFrameTree(ctx, cdp)
	return nil
}

func (s *retainedSession) isFetchEnabled() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fetchEnabled
}

func (s *retainedSession) getLastCheckedURL() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastCheckedURL
}

func (s *retainedSession) getMainFrameID() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mainFrameID
}

func (s *retainedSession) setLastCheckedURL(u string) {
	if s == nil || u == "" {
		return
	}
	s.mu.Lock()
	s.lastCheckedURL = u
	s.mu.Unlock()
}

func (s *retainedSession) setResponseMeta(status int, hdrs http.Header) {
	s.mu.Lock()
	if status > 0 {
		s.lastStatus = status
		s.lastHeaders = hdrs
	}
	s.mu.Unlock()
}

func (s *retainedSession) snapshotResponseMeta() (int, http.Header) {
	s.mu.Lock()
	st := s.lastStatus
	hdrs := s.lastHeaders.Clone()
	s.mu.Unlock()
	return st, hdrs
}
