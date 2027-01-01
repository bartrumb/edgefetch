package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

const (
	// maxGuardedDocBytes skips the body check for documents too large to be an interstitial.
	maxGuardedDocBytes     = 1 << 20
	guardedDocBodyTimeout  = 10 * time.Second
	guardedDocReplyTimeout = 3 * time.Second
)

// blockedChallenge is a challenge page that arrived as the top-level document and was stopped before it ran.
type blockedChallenge struct {
	status  int
	headers http.Header
	url     string
	html    string
	summary string
}

// fetchPatterns returns the Fetch.enable patterns. Top-level and child Document responses are always paused, so a page
// that passes its own browser check (a proof of work, for example) is refused before its script can run; all requests
// are paused when robots.txt checks, origin-scoped headers or tracker blocking need them, and Document requests alone
// when they are only signed (signDocs). Fetch.enable replaces the earlier patterns, so every call must list all of them.
func fetchPatterns(withRequests, signDocs bool) []map[string]any {
	doc := map[string]any{"urlPattern": "*", "resourceType": "Document", "requestStage": "Response"}
	if withRequests {
		return []map[string]any{{"urlPattern": "*"}, doc}
	}
	if signDocs {
		return []map[string]any{{"urlPattern": "*", "resourceType": "Document", "requestStage": "Request"}, doc}
	}
	return []map[string]any{doc}
}

// ensureChallengeGuard pauses Document responses (and all requests when robots checks are active, or Document
// requests when signing is active) on sessions that do not already intercept all requests.
func (s *retainedSession) ensureChallengeGuard(ctx context.Context, cdp *cdpConn) error {
	s.startEventObserver(cdp)
	s.mu.Lock()
	checkRobots := s.renderer != nil && s.renderer.CheckRobots != nil
	pauseDocReqs := s.renderer != nil && (s.renderer.signsDocuments() || checkRobots)
	withReqs := checkRobots
	on := s.fetchEnabled || (s.challengeGuardOn && (!pauseDocReqs || s.docRequestGuardOn) && (!withReqs || s.subresourceRobotsGuardOn))
	s.challengeGuardOn = true
	cdpSID := s.cdpSessionID
	if pauseDocReqs {
		s.docRequestGuardOn = true
	}
	if withReqs {
		s.subresourceRobotsGuardOn = true
	}
	s.mu.Unlock()
	if on {
		return nil
	}
	if err := cdp.call(ctx, cdpSID, "Fetch.enable", map[string]any{"patterns": fetchPatterns(withReqs, pauseDocReqs)}, nil); err != nil {
		s.mu.Lock()
		s.challengeGuardOn = false
		if pauseDocReqs {
			s.docRequestGuardOn = false
		}
		if withReqs {
			s.subresourceRobotsGuardOn = false
		}
		s.mu.Unlock()
		return fmt.Errorf("enable CDP challenge guard: %w", err)
	}
	if withReqs {
		s.enableFetchOnOOPIFs(ctx, cdp)
	}
	return nil
}

// ensureActionDocumentRobotsGuard pauses requests during interactive actions so click/script navigations
// and subresources are checked against robots.txt and SSRF rules before Chromium sends them over the wire.
func (s *retainedSession) ensureActionDocumentRobotsGuard(ctx context.Context, cdp *cdpConn) error {
	if s == nil || s.renderer == nil || s.renderer.CheckRobots == nil {
		return nil
	}
	s.startEventObserver(cdp)
	s.mu.Lock()
	already := s.fetchEnabled || (s.docRequestGuardOn && s.subresourceRobotsGuardOn)
	cdpSID := s.cdpSessionID
	s.mu.Unlock()
	if already {
		return nil
	}
	if err := cdp.call(ctx, cdpSID, "Fetch.enable", map[string]any{"patterns": fetchPatterns(true, true)}, nil); err != nil {
		return fmt.Errorf("enable CDP document robots guard: %w", err)
	}
	s.mu.Lock()
	s.docRequestGuardOn = true
	s.subresourceRobotsGuardOn = true
	s.challengeGuardOn = true
	s.mu.Unlock()
	s.enableFetchOnOOPIFs(ctx, cdp)
	return nil
}

func (s *retainedSession) clearRobotsBlocked() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.observerOverflowed {
		s.robotsBlockedErr = nil
	}
	s.mu.Unlock()
}

func (s *retainedSession) setRobotsBlocked(err error) {
	if s == nil || err == nil {
		return
	}
	s.mu.Lock()
	if s.robotsBlockedErr == nil {
		s.robotsBlockedErr = err
	}
	s.mu.Unlock()
}

func (s *retainedSession) robotsBlockedError() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.robotsBlockedErr
}

// checkPausedDocumentRequest enforces SSRF and robots.txt before a paused Document request leaves Chromium.
// When isMainDoc is true, any refusal is also recorded on the session so the enclosing render or action returns it.
func (s *retainedSession) checkPausedDocumentRequest(rawURL string, isMainDoc bool) error {
	if s == nil || s.renderer == nil {
		return nil
	}
	cand := strings.TrimSpace(rawURL)
	if cand == "" || strings.EqualFold(cand, "about:blank") || strings.HasPrefix(strings.ToLower(cand), "chrome-error://") {
		return nil
	}
	u, err := url.Parse(cand)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	if s.renderer.allow != nil {
		if aErr := s.renderer.allow(u); aErr != nil {
			wrapped := fmt.Errorf("rendered final URL blocked by SSRF policy (%s): %w", politeness.SanitizeURL(u.String()), aErr)
			if isMainDoc {
				s.setRobotsBlocked(wrapped)
			}
			return wrapped
		}
	}
	if s.renderer.CheckRobots != nil && (!isMainDoc || u.String() != s.getLastCheckedURL()) {
		checkCtx, cancel := context.WithTimeout(s.stepBaseContext(), 5*time.Second)
		rErr := s.renderer.CheckRobots(checkCtx, u.String())
		cancel()
		if rErr != nil {
			wrapped := fmt.Errorf("rendered final URL disallowed by robots.txt: %w", rErr)
			if isMainDoc {
				s.setRobotsBlocked(wrapped)
			}
			return wrapped
		}
		if isMainDoc {
			s.setLastCheckedURL(u.String())
		}
	}
	return nil
}

// checkPausedSubresourceRequest enforces SSRF and robots.txt on non-Document http/https subresources
// without aborting the enclosing top-level page load.
func (s *retainedSession) checkPausedSubresourceRequest(rawURL string) error {
	if s == nil || s.renderer == nil {
		return nil
	}
	cand := strings.TrimSpace(rawURL)
	if cand == "" {
		return nil
	}
	u, err := url.Parse(cand)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	if s.renderer.allow != nil {
		if aErr := s.renderer.allow(u); aErr != nil {
			return fmt.Errorf("subresource blocked by SSRF policy (%s): %w", politeness.SanitizeURL(u.String()), aErr)
		}
	}
	if s.renderer.CheckRobots != nil {
		checkCtx, cancel := context.WithTimeout(s.stepBaseContext(), 5*time.Second)
		rErr := s.renderer.CheckRobots(checkCtx, u.String())
		cancel()
		if rErr != nil {
			return fmt.Errorf("subresource disallowed by robots.txt: %w", rErr)
		}
	}
	return nil
}

// checkStandaloneDocumentRequest enforces SSRF and robots.txt on a browser-level Document request that does not
// correspond to a main-frame tab (such as a cross-origin OOPIF iframe or a popup target).
func (r *Renderer) checkStandaloneDocumentRequest(rawURL string) error {
	return r.checkStandaloneDocumentRequestWithContext(context.Background(), rawURL)
}

func (r *Renderer) checkStandaloneDocumentRequestWithContext(baseCtx context.Context, rawURL string) error {
	if r == nil {
		return nil
	}
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	cand := strings.TrimSpace(rawURL)
	if cand == "" || strings.EqualFold(cand, "about:blank") || strings.HasPrefix(strings.ToLower(cand), "chrome-error://") {
		return nil
	}
	u, err := url.Parse(cand)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	if r.allow != nil {
		if aErr := r.allow(u); aErr != nil {
			return fmt.Errorf("rendered final URL blocked by SSRF policy (%s): %w", politeness.SanitizeURL(u.String()), aErr)
		}
	}
	if r.CheckRobots != nil {
		checkCtx, cancel := context.WithTimeout(baseCtx, 5*time.Second)
		rErr := r.CheckRobots(checkCtx, u.String())
		cancel()
		if rErr != nil {
			return fmt.Errorf("rendered final URL disallowed by robots.txt: %w", rErr)
		}
	}
	return nil
}

func (r *Renderer) sessionByTarget(targetID string) *retainedSession {
	if r == nil || targetID == "" {
		return nil
	}
	r.mu.Lock()
	sess := r.activeByTarget[targetID]
	r.mu.Unlock()
	return sess
}

func (r *Renderer) sessionByContext(browserContextID string) *retainedSession {
	if r == nil || browserContextID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, sess := range r.activeByTarget {
		if sess != nil && sess.browserContextID == browserContextID {
			return sess
		}
	}
	return nil
}

// activeSessions returns the sessions that have an open tab.
func (r *Renderer) activeSessions() []*retainedSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	sessions := make([]*retainedSession, 0, len(r.activeByTarget))
	for _, s := range r.activeByTarget {
		if s != nil {
			sessions = append(sessions, s)
		}
	}
	return sessions
}

func (r *Renderer) noteBrowserGuardOverflow() {
	if r == nil {
		return
	}
	err := errors.New("browser document guard event queue overflowed; failing closed")
	for _, s := range r.activeSessions() {
		s.setRobotsBlocked(err)
	}
}

// enableBrowserDocumentGuardLocked installs browser-level CDP target discovery and Document request interception
// on a freshly launched Chromium process. It blocks unsolicited popup targets (e.g. target="_blank" links) before
// they can send network requests and checks cross-origin iframe (OOPIF) Document requests against SSRF and robots.txt.
func (r *Renderer) enableBrowserDocumentGuardLocked(ctx context.Context, cdp *cdpConn) error {
	if r == nil || cdp == nil {
		return nil
	}
	events, unsub := cdp.subscribeFiltered(
		1024,
		func(ev cdpEvent) bool {
			if ev.SessionID != "" {
				return false
			}
			return ev.Method == "Target.targetCreated" ||
				ev.Method == "Target.targetDestroyed" ||
				ev.Method == "Target.attachedToTarget" ||
				ev.Method == "Target.detachedFromTarget" ||
				ev.Method == "Fetch.requestPaused" ||
				ev.Method == "Browser.downloadWillBegin"
		},
		r.noteBrowserGuardOverflow,
	)
	gctx, gcancel := context.WithTimeout(ctx, 2*time.Second)
	defer gcancel()
	if err := cdp.call(gctx, "", "Target.setDiscoverTargets", map[string]any{"discover": true}, nil); err != nil {
		unsub()
		return fmt.Errorf("enable browser target discovery: %w", err)
	}
	if err := cdp.call(gctx, "", "Browser.setDownloadBehavior", map[string]any{"behavior": "deny", "eventsEnabled": true}, nil); err != nil {
		if err2 := cdp.call(gctx, "", "Browser.setDownloadBehavior", map[string]any{"behavior": "deny"}, nil); err2 != nil && r.remoteWS == "" {
			unsub()
			return fmt.Errorf("configure browser download policy: %w", err2)
		}
	}
	if err := cdp.call(gctx, "", "Fetch.enable", map[string]any{
		"patterns": []map[string]any{
			{"urlPattern": "*", "resourceType": "Document", "requestStage": "Request"},
		},
	}, nil); err != nil {
		unsub()
		return fmt.Errorf("enable browser document guard: %w", err)
	}
	// A page's own session does not see shared workers, nor a service worker whose scope does not cover the page. The
	// browser session does, and holds each one at its start until the tab that owns its context has paused its requests.
	if err := cdp.call(gctx, "", "Target.setAutoAttach", map[string]any{
		"autoAttach":             true,
		"waitForDebuggerOnStart": true,
		"flatten":                true,
		"filter":                 []map[string]any{{"type": "service_worker"}, {"type": "shared_worker"}},
	}, nil); err != nil && r.log != nil {
		r.log.Warn("browser_worker_guard_unavailable", slog.String("error", err.Error()))
	}
	go r.runBrowserDocumentGuard(cdp, events, unsub)
	return nil
}

func (r *Renderer) runBrowserDocumentGuard(cdp *cdpConn, events <-chan cdpEvent, unsub func()) {
	defer unsub()

	var mu sync.Mutex
	popupOpeners := make(map[string]string)
	recentBlockErr := make(map[string]error)

	for {
		select {
		case <-cdp.closeCh:
			return
		case ev := <-events:
			if ev.SessionID != "" {
				continue
			}
			switch ev.Method {
			case "Target.targetCreated":
				var tc struct {
					TargetInfo struct {
						TargetID         string `json:"targetId"`
						Type             string `json:"type"`
						URL              string `json:"url"`
						OpenerID         string `json:"openerId"`
						BrowserContextID string `json:"browserContextId"`
					} `json:"targetInfo"`
				}
				if json.Unmarshal(ev.Params, &tc) != nil || tc.TargetInfo.TargetID == "" {
					continue
				}
				if tc.TargetInfo.Type != "page" {
					continue
				}
				openerID := tc.TargetInfo.OpenerID
				var openerSess *retainedSession
				if openerID != "" {
					openerSess = r.sessionByTarget(openerID)
				}
				if ctxSess := r.sessionByContext(tc.TargetInfo.BrowserContextID); ctxSess != nil && ctxSess.targetID != "" && tc.TargetInfo.TargetID != ctxSess.targetID {
					if openerID == "" {
						openerID = ctxSess.targetID
					}
					if openerSess == nil {
						openerSess = ctxSess
					}
				}
				if openerID == "" {
					continue
				}
				mu.Lock()
				if len(popupOpeners) >= 256 {
					clear(popupOpeners)
				}
				popupOpeners[tc.TargetInfo.TargetID] = openerID
				prevErr, hasPrevErr := recentBlockErr[tc.TargetInfo.TargetID]
				if hasPrevErr {
					delete(recentBlockErr, tc.TargetInfo.TargetID)
				}
				mu.Unlock()

				if hasPrevErr {
					if openerSess != nil {
						openerSess.setRobotsBlocked(prevErr)
					}
				} else if tc.TargetInfo.URL != "" && openerSess != nil {
					popupURL := tc.TargetInfo.URL
					go func() {
						if err := r.checkStandaloneDocumentRequest(popupURL); err != nil {
							openerSess.setRobotsBlocked(err)
						}
					}()
				}
				targetID := tc.TargetInfo.TargetID
				go func() {
					cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					defer cancel()
					_ = cdp.call(cctx, "", "Target.closeTarget", map[string]any{"targetId": targetID}, nil)
				}()

			case "Target.attachedToTarget":
				var att struct {
					SessionID          string `json:"sessionId"`
					WaitingForDebugger bool   `json:"waitingForDebugger"`
					TargetInfo         struct {
						TargetID         string `json:"targetId"`
						Type             string `json:"type"`
						BrowserContextID string `json:"browserContextId"`
					} `json:"targetInfo"`
				}
				if json.Unmarshal(ev.Params, &att) != nil || att.SessionID == "" {
					continue
				}
				isWorker := att.TargetInfo.Type == "service_worker" || att.TargetInfo.Type == "shared_worker"
				if sess := r.sessionByContext(att.TargetInfo.BrowserContextID); isWorker && sess != nil {
					sess.guardWorkerTarget(cdp, att.TargetInfo.Type, att.TargetInfo.TargetID, att.SessionID)
				} else if att.WaitingForDebugger {
					// Not a tab's worker: one of the browser's own, or one whose tab has closed.
					go func(childSID string) { _ = callChildTarget(cdp, childSID, "Runtime.runIfWaitingForDebugger", nil) }(att.SessionID)
				}

			case "Target.detachedFromTarget":
				var det struct {
					SessionID string `json:"sessionId"`
				}
				if json.Unmarshal(ev.Params, &det) == nil && det.SessionID != "" {
					for _, sess := range r.activeSessions() {
						sess.noteWorkerDetached("", det.SessionID)
					}
				}

			case "Target.targetDestroyed":
				var td struct {
					TargetID string `json:"targetId"`
				}
				if json.Unmarshal(ev.Params, &td) == nil && td.TargetID != "" {
					mu.Lock()
					delete(popupOpeners, td.TargetID)
					delete(recentBlockErr, td.TargetID)
					mu.Unlock()
				}

			case "Browser.downloadWillBegin":
				var dl struct {
					GUID             string `json:"guid"`
					FrameID          string `json:"frameId"`
					BrowserContextID string `json:"browserContextId"`
				}
				if json.Unmarshal(ev.Params, &dl) != nil {
					continue
				}
				if dl.BrowserContextID != "" {
					if sess := r.sessionByContext(dl.BrowserContextID); sess != nil {
						sess.taintFrameForNonCommittedNavigation(dl.FrameID)
					}
				}
				if dl.GUID != "" {
					go cancelCDPDownload(cdp, dl.GUID, dl.BrowserContextID)
				}

			case "Fetch.requestPaused":
				var paused struct {
					RequestID           string `json:"requestId"`
					FrameID             string `json:"frameId"`
					ResourceType        string `json:"resourceType"`
					ResponseStatusCode  int    `json:"responseStatusCode"`
					ResponseErrorReason string `json:"responseErrorReason"`
					Request             struct {
						URL     string         `json:"url"`
						Method  string         `json:"method"`
						Headers map[string]any `json:"headers"`
					} `json:"request"`
				}
				if json.Unmarshal(ev.Params, &paused) != nil || paused.RequestID == "" {
					continue
				}
				if paused.ResponseStatusCode != 0 || paused.ResponseErrorReason != "" {
					go replyToPausedRequest(cdp, "", "Fetch.continueRequest", map[string]any{"requestId": paused.RequestID})
					continue
				}
				mu.Lock()
				openerID, isPopup := popupOpeners[paused.FrameID]
				mu.Unlock()
				mainSess := r.sessionByTarget(paused.FrameID)
				isDoc := paused.ResourceType == "" || strings.EqualFold(paused.ResourceType, "Document")
				go func(reqID, frameID, reqURL, reqMethod string, reqHeaders map[string]any, docReq bool, opener string, popup bool, sess *retainedSession) {
					if popup {
						if err := r.checkStandaloneDocumentRequest(reqURL); err != nil {
							if osess := r.sessionByTarget(opener); osess != nil {
								osess.setRobotsBlocked(err)
							}
						}
						replyToPausedRequest(cdp, "", "Fetch.failRequest", map[string]any{
							"requestId":   reqID,
							"errorReason": "BlockedByClient",
						})
						cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
						defer cancel()
						_ = cdp.call(cctx, "", "Target.closeTarget", map[string]any{"targetId": frameID}, nil)
						return
					}
					if sess != nil {
						if err := sess.checkPausedDocumentRequest(reqURL, true); err != nil {
							replyToPausedRequest(cdp, "", "Fetch.failRequest", map[string]any{
								"requestId":   reqID,
								"errorReason": "BlockedByClient",
							})
							return
						}
						params := map[string]any{"requestId": reqID}
						if docReq {
							params = r.signedDocumentContinueParams(reqID, reqMethod, reqURL, reqHeaders)
						}
						replyToPausedRequest(cdp, "", "Fetch.continueRequest", params)
						return
					}
					// Child iframe, OOPIF, or a popup whose Target.targetCreated has not yet been processed.
					if err := r.checkStandaloneDocumentRequest(reqURL); err != nil {
						mu.Lock()
						if len(recentBlockErr) >= 256 {
							clear(recentBlockErr)
						}
						if lateOpener, ok := popupOpeners[frameID]; ok {
							mu.Unlock()
							if osess := r.sessionByTarget(lateOpener); osess != nil {
								osess.setRobotsBlocked(err)
							}
						} else {
							recentBlockErr[frameID] = err
							mu.Unlock()
						}
						replyToPausedRequest(cdp, "", "Fetch.failRequest", map[string]any{
							"requestId":   reqID,
							"errorReason": "BlockedByClient",
						})
						return
					}
					params := map[string]any{"requestId": reqID}
					if docReq {
						params = r.signedDocumentContinueParams(reqID, reqMethod, reqURL, reqHeaders)
					}
					replyToPausedRequest(cdp, "", "Fetch.continueRequest", params)
				}(paused.RequestID, paused.FrameID, paused.Request.URL, paused.Request.Method, paused.Request.Headers, isDoc, openerID, isPopup, mainSess)
			}
		}
	}
}

// handleResponsePaused handles a Fetch.requestPaused event raised at the response stage and reports whether ev was one.
func (s *retainedSession) handleResponsePaused(cdp *cdpConn, rawParams json.RawMessage) bool {
	var paused struct {
		RequestID           string             `json:"requestId"`
		FrameID             string             `json:"frameId"`
		ResourceType        string             `json:"resourceType"`
		ResponseErrorReason string             `json:"responseErrorReason"`
		ResponseStatusCode  int                `json:"responseStatusCode"`
		ResponseHeaders     []fetchHeaderEntry `json:"responseHeaders"`
		Request             struct {
			URL string `json:"url"`
		} `json:"request"`
	}
	if json.Unmarshal(rawParams, &paused) != nil || paused.RequestID == "" ||
		(paused.ResponseStatusCode == 0 && paused.ResponseErrorReason == "") {
		return false
	}
	s.mu.Lock()
	cdpSID := s.cdpSessionID
	mainDoc := strings.EqualFold(paused.ResourceType, "Document") &&
		(paused.FrameID == "" || (s.childFrames[paused.FrameID] == "" && (s.mainFrameID == "" || paused.FrameID == s.mainFrameID)))
	s.mu.Unlock()

	if paused.ResponseErrorReason == "" && (paused.ResponseStatusCode < 300 || paused.ResponseStatusCode > 399) && hasAttachmentDisposition(paused.ResponseHeaders) {
		s.taintFrameForNonCommittedNavigation(paused.FrameID)
		go replyToPausedRequest(cdp, cdpSID, "Fetch.failRequest", map[string]any{"requestId": paused.RequestID, "errorReason": "Aborted"})
		return true
	}

	go func() {
		if mainDoc && paused.ResponseErrorReason == "" && (paused.ResponseStatusCode < 300 || paused.ResponseStatusCode > 399) {
			hdrs := make(http.Header, len(paused.ResponseHeaders))
			for _, h := range paused.ResponseHeaders {
				hdrs.Add(h.Name, h.Value)
			}
			body := ""
			if guardedDocHasHTML(hdrs) {
				body = readPausedResponseBody(cdp, cdpSID, paused.RequestID)
			}
			if waf := classify.ClassifyWAF(paused.ResponseStatusCode, hdrs, []byte(body)); waf != nil {
				s.mu.Lock()
				s.challenge = &blockedChallenge{
					status: paused.ResponseStatusCode, headers: hdrs, url: paused.Request.URL, html: body, summary: waf.Summary,
				}
				s.mu.Unlock()
				replyToPausedRequest(cdp, cdpSID, "Fetch.failRequest", map[string]any{"requestId": paused.RequestID, "errorReason": "Aborted"})
				return
			}
		}
		replyToPausedRequest(cdp, cdpSID, "Fetch.continueRequest", map[string]any{"requestId": paused.RequestID})
	}()
	return true
}

func guardedDocHasHTML(h http.Header) bool {
	if n, err := strconv.ParseInt(strings.TrimSpace(h.Get("Content-Length")), 10, 64); err == nil && n > maxGuardedDocBytes {
		return false
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(h.Get("Content-Disposition"))), "attachment") {
		return false
	}
	ct := strings.ToLower(h.Get("Content-Type"))
	return ct == "" || strings.Contains(ct, "html")
}

func readPausedResponseBody(cdp *cdpConn, cdpSID, requestID string) string {
	ctx, cancel := context.WithTimeout(context.Background(), guardedDocBodyTimeout)
	defer cancel()
	var out struct {
		Body          string `json:"body"`
		Base64Encoded bool   `json:"base64Encoded"`
	}
	if cdp.call(ctx, cdpSID, "Fetch.getResponseBody", map[string]any{"requestId": requestID}, &out) != nil {
		return ""
	}
	if !out.Base64Encoded {
		return out.Body
	}
	raw, err := base64.StdEncoding.DecodeString(out.Body)
	if err != nil {
		return ""
	}
	return string(raw)
}

func hasAttachmentDisposition(headers []fetchHeaderEntry) bool {
	for _, h := range headers {
		if !strings.EqualFold(strings.TrimSpace(h.Name), "content-disposition") {
			continue
		}
		if disp, _, err := mime.ParseMediaType(h.Value); err == nil {
			if strings.EqualFold(disp, "attachment") {
				return true
			}
			continue
		}
		v := strings.ToLower(strings.TrimSpace(h.Value))
		if v == "attachment" || strings.HasPrefix(v, "attachment;") || strings.HasPrefix(v, "attachment ") || strings.HasPrefix(v, "attachment\t") {
			return true
		}
	}
	return false
}

func cancelCDPDownload(cdp *cdpConn, guid, browserContextID string) {
	if cdp == nil || guid == "" {
		return
	}
	params := map[string]any{"guid": guid}
	if browserContextID != "" {
		params["browserContextId"] = browserContextID
	}
	ctx, cancel := context.WithTimeout(context.Background(), guardedDocReplyTimeout)
	defer cancel()
	_ = cdp.call(ctx, "", "Browser.cancelDownload", params, nil)
}

func replyToPausedRequest(cdp *cdpConn, cdpSID, method string, params map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), guardedDocReplyTimeout)
	defer cancel()
	_ = cdp.call(ctx, cdpSID, method, params, nil)
}

func (s *retainedSession) blockedByChallenge() *blockedChallenge {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.challenge
}

// output is the result of a turn that a challenge page ended. It replaces whatever error the aborted navigation caused.
func (c *blockedChallenge) output(prev Output) (Output, error) {
	return Output{
		Status: c.status, Headers: c.headers.Clone(), FinalURL: c.url, HTML: c.html,
		ActionResults: prev.ActionResults, BlockedTrackers: prev.BlockedTrackers,
	}, fmt.Errorf("%w: %s", ErrChallengeDetected, c.summary)
}
