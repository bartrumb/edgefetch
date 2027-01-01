package browser

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"sort"
	"strings"
	"time"
)

type fetchHeaderEntry struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

func mergeCDPRequestHeaders(existing map[string]any, extra map[string]string) []fetchHeaderEntry {
	overrideLower := make(map[string]bool, len(extra))
	extraKeys := make([]string, 0, len(extra))
	for k := range extra {
		tk := strings.TrimSpace(k)
		if tk == "" {
			continue
		}
		overrideLower[strings.ToLower(tk)] = true
		extraKeys = append(extraKeys, k)
	}
	sort.Strings(extraKeys)

	existingKeys := make([]string, 0, len(existing))
	for k := range existing {
		if overrideLower[strings.ToLower(strings.TrimSpace(k))] {
			continue
		}
		existingKeys = append(existingKeys, k)
	}
	sort.Strings(existingKeys)

	out := make([]fetchHeaderEntry, 0, len(existingKeys)+len(extraKeys))
	for _, k := range existingKeys {
		v, ok := existing[k]
		if !ok || v == nil {
			continue
		}
		if sv, isStr := v.(string); isStr {
			out = append(out, fetchHeaderEntry{Name: k, Value: sv})
		} else {
			out = append(out, fetchHeaderEntry{Name: k, Value: fmt.Sprint(v)})
		}
	}
	for _, k := range extraKeys {
		out = append(out, fetchHeaderEntry{Name: strings.TrimSpace(k), Value: extra[k]})
	}
	return out
}

// hasPositiveSameOriginProofWithPolicy requires at least one of Origin or Referer to be explicitly present and match
// initOrigin, and rejects immediately if either Origin or Referer is "null" or belongs to any other origin. When
// ignoreReferer is true (e.g. a CDP request with referrerPolicy "no-referrer" paused before Chromium's network stack
// strips Referer), Referer still rejects "null" or cross-origin values, but cannot satisfy positive proof on its own.
// Note: Sec-Fetch-* headers are intentionally NOT consulted because CDP Fetch.requestPaused fires before
// Chromium's network service populates Fetch Metadata headers.
func hasPositiveSameOriginProofWithPolicy(hdrs map[string]any, ignoreReferer bool, initOrigin string) bool {
	if initOrigin == "" || len(hdrs) == 0 {
		return false
	}
	proven := false
	for k, rawV := range hdrs {
		if rawV == nil {
			continue
		}
		val := strings.TrimSpace(fmt.Sprint(rawV))
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "origin":
			if val == "" {
				continue
			}
			if strings.EqualFold(val, "null") || canonicalURLOrigin(val) != initOrigin {
				return false
			}
			proven = true
		case "referer":
			if val == "" {
				continue
			}
			if strings.EqualFold(val, "null") || canonicalURLOrigin(val) != initOrigin {
				return false
			}
			if !ignoreReferer {
				proven = true
			}
		}
	}
	return proven
}

func sameNavigationURL(a, b string) bool {
	strip := func(s string) string {
		if i := strings.IndexByte(s, '#'); i >= 0 {
			s = s[:i]
		}
		return s
	}
	a, b = strip(a), strip(b)
	if a == b {
		return true
	}
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil || canonicalURLOrigin(a) == "" || canonicalURLOrigin(a) != canonicalURLOrigin(b) {
		return false
	}
	pa, pb := ua.Path, ub.Path
	if pa == "" {
		pa = "/"
	}
	if pb == "" {
		pb = "/"
	}
	return pa == pb && ua.Query().Encode() == ub.Query().Encode()
}

func hasNonEmptyRefererHeader(hdrs map[string]any) bool {
	for k, rawV := range hdrs {
		if rawV == nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(k), "referer") && strings.TrimSpace(fmt.Sprint(rawV)) != "" {
			return true
		}
	}
	return false
}

// loaderProofWait is how long a subresource waits for the event that names the document it belongs to.
const loaderProofWait = 100 * time.Millisecond

// pausedRequest is a Fetch.requestPaused event raised at the request stage.
type pausedRequest struct {
	RequestID           string             `json:"requestId"`
	NetworkID           string             `json:"networkId"`
	FrameID             string             `json:"frameId"`
	ResourceType        string             `json:"resourceType"`
	RedirectedRequestID string             `json:"redirectedRequestId"`
	ResponseStatusCode  int                `json:"responseStatusCode"`
	ResponseErrorReason string             `json:"responseErrorReason"`
	ResponseHeaders     []fetchHeaderEntry `json:"responseHeaders"`
	Initiator           *struct {
		Type string `json:"type,omitempty"`
		URL  string `json:"url,omitempty"`
	} `json:"initiator,omitempty"`
	Request struct {
		URL            string         `json:"url"`
		Method         string         `json:"method"`
		Headers        map[string]any `json:"headers"`
		ReferrerPolicy string         `json:"referrerPolicy"`
	} `json:"request"`

	// What the session adds before it judges the request.
	isDoc        bool   // a Document load, in any frame
	isChildFrame bool   // from a frame below the top-level one
	isMainDoc    bool   // a top-level Document load
	sameOrigin   bool   // goes to the origin the caller headers are bound to
	chainOK      bool   // not a redirect, or every hop before it got the caller headers
	noReferrer   bool   // CDP request has referrerPolicy "no-referrer"
	loaderID     string // the document it belongs to, when already known
}

// signedDocumentContinueParams builds Fetch.continueRequest parameters for a Document request,
// attaching RFC 9421 Web Bot Auth signature headers when document signing is active.
func (r *Renderer) signedDocumentContinueParams(requestID, method, rawURL string, existingHeaders map[string]any) map[string]any {
	params := map[string]any{"requestId": requestID}
	if r != nil && r.signsDocuments() {
		if sig := r.botSignatureHeaders(method, rawURL); len(sig) > 0 {
			params["headers"] = mergeCDPRequestHeaders(existingHeaders, sig)
		}
	}
	return params
}

// handleRequestPaused decides what happens to a paused request: blocked as a tracker, continued as it is, or continued
// with the caller's headers. Caller headers may hold credentials, so every doubt about where a request comes from or
// handleOOPIFRequestPaused enforces tracker blocking, SSRF/robots checks, and Web Bot Auth signing on cross-origin
// iframe (OOPIF) sessions without ever injecting main-origin custom headers into child iframe sessions.
func (s *retainedSession) handleOOPIFRequestPaused(cdp *cdpConn, childSID string, rawParams json.RawMessage) {
	var req pausedRequest
	if json.Unmarshal(rawParams, &req) != nil || req.RequestID == "" {
		return
	}
	if req.ResponseStatusCode != 0 || req.ResponseErrorReason != "" {
		if req.ResponseErrorReason == "" && (req.ResponseStatusCode < 300 || req.ResponseStatusCode > 399) && hasAttachmentDisposition(req.ResponseHeaders) {
			go replyToPausedRequest(cdp, childSID, "Fetch.failRequest", map[string]any{
				"requestId":   req.RequestID,
				"errorReason": "Aborted",
			})
			return
		}
		go replyToPausedRequest(cdp, childSID, "Fetch.continueRequest", map[string]any{
			"requestId": req.RequestID,
		})
		return
	}
	isDoc := strings.EqualFold(req.ResourceType, "Document")
	// Anything that is not a Document is checked, also a request that names no type.
	isSubresource := !isDoc
	s.mu.Lock()
	blocked := isSubresource && s.isBlockedTrackerLocked(req.Request.URL)
	if blocked {
		s.stepBlockedTrackers++
	}
	s.mu.Unlock()
	if blocked {
		go replyToPausedRequest(cdp, childSID, "Fetch.failRequest", map[string]any{
			"requestId":   req.RequestID,
			"errorReason": "BlockedByClient",
		})
		return
	}
	go func() {
		if isDoc && s.renderer != nil {
			if err := s.renderer.checkStandaloneDocumentRequestWithContext(s.stepBaseContext(), req.Request.URL); err != nil {
				replyToPausedRequest(cdp, childSID, "Fetch.failRequest", map[string]any{
					"requestId":   req.RequestID,
					"errorReason": "BlockedByClient",
				})
				return
			}
			replyToPausedRequest(cdp, childSID, "Fetch.continueRequest", s.renderer.signedDocumentContinueParams(req.RequestID, req.Request.Method, req.Request.URL, req.Request.Headers))
			return
		}
		if isSubresource && s.renderer != nil && s.renderer.CheckRobots != nil {
			if err := s.checkPausedSubresourceRequest(req.Request.URL); err != nil {
				replyToPausedRequest(cdp, childSID, "Fetch.failRequest", map[string]any{
					"requestId":   req.RequestID,
					"errorReason": "BlockedByClient",
				})
				return
			}
		}
		replyToPausedRequest(cdp, childSID, "Fetch.continueRequest", map[string]any{
			"requestId": req.RequestID,
		})
	}()
}

// goes to means it gets none.
func (s *retainedSession) handleRequestPaused(cdp *cdpConn, rawParams json.RawMessage) {
	var req pausedRequest
	if json.Unmarshal(rawParams, &req) != nil || req.RequestID == "" {
		return
	}
	reqOrigin := ""
	if req.Request.URL != "" {
		reqOrigin = canonicalURLOrigin(req.Request.URL)
	}
	req.isDoc = strings.EqualFold(req.ResourceType, "Document")

	s.mu.Lock()
	cdpSID := s.cdpSessionID
	headers := s.extraHeaders
	pending := s.pendingStepHeaders

	req.isChildFrame = req.FrameID != "" && (s.childFrames[req.FrameID] != "" || (s.mainFrameID != "" && req.FrameID != s.mainFrameID))
	if req.isChildFrame {
		s.setFrameTaintedLocked(req.FrameID, true)
	}

	// Only subresources have a known type other than Document; navigations are never blocked as trackers.
	isSubresource := !req.isDoc && req.ResourceType != ""
	if isSubresource && s.isBlockedTrackerLocked(req.Request.URL) {
		s.stepBlockedTrackers++
		s.mu.Unlock()
		go replyToPausedRequest(cdp, cdpSID, "Fetch.failRequest", map[string]any{"requestId": req.RequestID, "errorReason": "BlockedByClient"})
		return
	}
	// When requests are paused without custom headers to inject, enforce robots.txt on subresources before passing.
	if isSubresource && !s.hasExtraHeaders && len(headers) == 0 && len(pending) == 0 {
		checkRobots := s.renderer != nil && s.renderer.CheckRobots != nil
		s.mu.Unlock()
		if checkRobots {
			go func() {
				if err := s.checkPausedSubresourceRequest(req.Request.URL); err != nil {
					replyToPausedRequest(cdp, cdpSID, "Fetch.failRequest", map[string]any{
						"requestId":   req.RequestID,
						"errorReason": "BlockedByClient",
					})
					return
				}
				replyToPausedRequest(cdp, cdpSID, "Fetch.continueRequest", map[string]any{"requestId": req.RequestID})
			}()
			return
		}
		go replyToPausedRequest(cdp, cdpSID, "Fetch.continueRequest", map[string]any{"requestId": req.RequestID})
		return
	}

	req.isMainDoc = (req.isDoc || req.ResourceType == "") && !req.isChildFrame &&
		(s.mainFrameID == "" || req.FrameID == "" || req.FrameID == s.mainFrameID)
	req.sameOrigin = s.initialOrigin != "" && reqOrigin != "" && reqOrigin == s.initialOrigin
	// A redirect hop is only as trustworthy as the hop before it: bound -> third party -> bound never gets headers.
	req.chainOK = req.RedirectedRequestID == "" || s.injectedReqs[req.RedirectedRequestID]
	req.noReferrer = s.isNoReferrerRequestLocked(&req)
	req.loaderID = s.lookupReqLoaderLocked(req.NetworkID, req.RequestID)

	harnessHop := req.isMainDoc && s.followHarnessNavigationLocked(&req)
	if req.isDoc && !harnessHop && s.initialOrigin != "" {
		s.taintByForeignDocumentLocked(&req)
	}

	inject, needsLoaderProof := false, false
	switch {
	case !req.sameOrigin:
	case harnessHop:
		inject = !s.pendingNavCrossOrigin && !s.isTaintedRequestLocked(&req)
		if pending != nil {
			headers = pending
		}
	case req.isDoc:
	case s.isTrustedSubresourceLocked(&req):
		// Neither `Origin` nor `Referer` (which page scripts can set, and which CDP Fetch.requestPaused can include
		// before Chromium's network stack strips it for `no-referrer`) reliably proves provenance on its own: after a
		// step rotation a `keepalive` fetch from the old document shares them, and on Step 1 Fetch.requestPaused can
		// arrive before Network.requestWillBeSent carries loaderId, referrerPolicy, stripped headers, or taint metadata.
		needsLoaderProof = (s.stepRotated || len(s.staleStepDocURLs) > 0 || req.NetworkID != "") && req.loaderID == ""
		inject = !needsLoaderProof
	}
	if inject && (len(headers) > 0 || req.isMainDoc) {
		s.rememberInjectedLocked(req.RequestID)
	}
	s.mu.Unlock()

	go func() {
		if req.isDoc {
			if err := s.checkPausedDocumentRequest(req.Request.URL, req.isMainDoc); err != nil {
				replyToPausedRequest(cdp, cdpSID, "Fetch.failRequest", map[string]any{
					"requestId":   req.RequestID,
					"errorReason": "BlockedByClient",
				})
				return
			}
		} else if isSubresource && s.renderer != nil && s.renderer.CheckRobots != nil {
			if err := s.checkPausedSubresourceRequest(req.Request.URL); err != nil {
				replyToPausedRequest(cdp, cdpSID, "Fetch.failRequest", map[string]any{
					"requestId":   req.RequestID,
					"errorReason": "BlockedByClient",
				})
				return
			}
		}
		if needsLoaderProof {
			proven, stopped := s.awaitLoaderProof(&req)
			if stopped {
				return
			}
			inject, headers = len(proven) > 0, proven
		}
		if !inject {
			headers = nil
		}
		s.continuePausedRequest(cdp, cdpSID, &req, headers)
	}()
}

// continuePausedRequest lets a request go with the given caller headers, and signs it when it loads a document.
func (s *retainedSession) continuePausedRequest(cdp *cdpConn, cdpSID string, req *pausedRequest, headers map[string]string) {
	added := make(map[string]string, len(headers)+3)
	maps.Copy(added, headers)
	if req.isDoc {
		maps.Copy(added, s.renderer.botSignatureHeaders(req.Request.Method, req.Request.URL))
	}
	params := map[string]any{"requestId": req.RequestID}
	if len(added) > 0 {
		baseHeaders := req.Request.Headers
		if req.noReferrer && hasNonEmptyRefererHeader(baseHeaders) {
			filtered := make(map[string]any, len(baseHeaders))
			for k, v := range baseHeaders {
				if strings.EqualFold(strings.TrimSpace(k), "referer") {
					continue
				}
				filtered[k] = v
			}
			baseHeaders = filtered
		}
		params["headers"] = mergeCDPRequestHeaders(baseHeaders, added)
	}
	replyToPausedRequest(cdp, cdpSID, "Fetch.continueRequest", params)
}

// isBlockedTrackerLocked reports whether a subresource belongs to a third-party tracker that this step blocks.
func (s *retainedSession) isBlockedTrackerLocked(reqURL string) bool {
	if !s.blockTrackersStep || s.renderer == nil {
		return false
	}
	pageDocURL := s.committedDocURL
	targetURL := ""
	if pageDocURL == "" || s.awaitingHarnessCommit {
		targetURL = s.stepTargetURL
		if targetURL == "" {
			targetURL = s.lastCheckedURL
		}
	}
	return s.renderer.shouldBlockTrackerSubresource(reqURL, pageDocURL, targetURL)
}

// followHarnessNavigationLocked reports whether a top-level Document request is the navigation that this package
// started with Page.navigate, or a same-origin redirect of it. It does not reset taint from an earlier page: only the
// commit of the new document (Page.frameNavigated) does.
func (s *retainedSession) followHarnessNavigationLocked(req *pausedRequest) bool {
	switch {
	case s.awaitingHarnessDocNav && req.RedirectedRequestID == "" && s.harnessNavURL != "" &&
		sameNavigationURL(req.Request.URL, s.harnessNavURL) && !s.isScriptInitiatedLocked(req) &&
		!(s.hasCommittedDoc && hasNonEmptyRefererHeader(req.Request.Headers)):
		s.awaitingHarnessDocNav = false
		s.harnessNavURL = ""
		if s.mainFrameID == "" && req.FrameID != "" {
			s.mainFrameID = req.FrameID
		}
		if req.loaderID != "" {
			s.pendingNavLoaderID = req.loaderID
		}
	case req.RedirectedRequestID != "" && req.RedirectedRequestID == s.navChainReqID:
		if !req.chainOK || !req.sameOrigin || s.pendingNavCrossOrigin {
			s.pendingNavCrossOrigin = true
			s.redirectedCrossOrigin = true
			return false
		}
	default:
		return false
	}
	s.navChainReqID = req.RequestID
	return true
}

func (s *retainedSession) isScriptInitiatedLocked(req *pausedRequest) bool {
	return (req.Initiator != nil && (strings.EqualFold(req.Initiator.Type, "script") || strings.TrimSpace(req.Initiator.URL) != "")) ||
		(req.NetworkID != "" && s.scriptInitiatedReqs[req.NetworkID]) ||
		s.scriptInitiatedReqs[req.RequestID]
}

// taintByForeignDocumentLocked marks the frame of a Document load that this package did not start: a form submit,
// reload, history navigation, meta refresh, script navigation, subframe, or cross-origin redirect. On the main frame it
// taints the whole tab.
func (s *retainedSession) taintByForeignDocumentLocked(req *pausedRequest) {
	s.sawUninjectedSubdoc = true
	if req.FrameID != "" {
		s.setFrameTaintedLocked(req.FrameID, true)
	}
	if req.isChildFrame {
		return
	}
	if req.RedirectedRequestID != "" && req.RedirectedRequestID == s.navChainReqID {
		s.pendingNavCrossOrigin = true
	}
	s.hasHarnessCommittedDoc = false
	s.headersBoundOnHarnessCommit = false
	s.redirectedCrossOrigin = true
	if s.mainFrameID != "" {
		s.setFrameTaintedLocked(s.mainFrameID, true)
	}
}

// isTaintedRequestLocked reports whether the request was started by, or belongs to, a document of another origin.
func (s *retainedSession) isTaintedRequestLocked(req *pausedRequest) bool {
	if s.taintedNetSaturated || s.isTaintedNetRequestLocked(req) {
		return true
	}
	return req.Initiator != nil && strings.TrimSpace(req.Initiator.URL) != "" &&
		canonicalURLOrigin(req.Initiator.URL) != s.initialOrigin
}

func (s *retainedSession) isTaintedNetRequestLocked(req *pausedRequest) bool {
	return (req.NetworkID != "" && s.taintedNetReqs[req.NetworkID]) || s.taintedNetReqs[req.RequestID]
}

func isNoReferrerPolicy(policy string) bool {
	p := strings.TrimSpace(policy)
	return strings.EqualFold(p, "no-referrer") || strings.EqualFold(p, "noreferrer")
}

func (s *retainedSession) isNoReferrerRequestLocked(req *pausedRequest) bool {
	return isNoReferrerPolicy(req.Request.ReferrerPolicy) ||
		(req.NetworkID != "" && s.noReferrerReqs[req.NetworkID]) ||
		s.noReferrerReqs[req.RequestID]
}

// isTrustedSubresourceLocked reports whether a same-origin subresource request comes from the committed target document
// itself: not from the document before it, not from a tainted tab or frame, not a beacon, not through a foreign
// redirect, and with an `Origin` or `Referer` that says so.
func (s *retainedSession) isTrustedSubresourceLocked(req *pausedRequest) bool {
	if s.hasCommittedDoc && s.awaitingHarnessCommit {
		return false // the document still alive is the one the navigation is replacing
	}
	if s.committedLoaderID != "" && req.loaderID != "" && req.loaderID != s.committedLoaderID {
		return false
	}
	if s.isFromRetiredDocumentLocked(req) {
		return false
	}
	if s.hasCommittedDoc && !s.awaitingHarnessCommit && req.FrameID != "" &&
		s.frameOrigins[req.FrameID] != "" && s.frameOrigins[req.FrameID] != s.initialOrigin {
		return false
	}
	if s.redirectedCrossOrigin || req.isChildFrame || s.isUntrustedFrameLocked(req.FrameID) || s.isTaintedRequestLocked(req) {
		return false
	}
	if strings.EqualFold(req.ResourceType, "Ping") || strings.EqualFold(req.ResourceType, "CSPViolationReport") {
		return false
	}
	return req.chainOK && hasPositiveSameOriginProofWithPolicy(req.Request.Headers, s.isNoReferrerRequestLocked(req), s.initialOrigin)
}

// isUntrustedFrameLocked reports whether frameID is unknown, tainted or not the main frame.
func (s *retainedSession) isUntrustedFrameLocked(frameID string) bool {
	return frameID == "" || s.childFrames[frameID] != "" || s.frameTainted[frameID] ||
		(s.mainFrameID != "" && frameID != s.mainFrameID)
}

// isFromRetiredDocumentLocked reports whether the request names a document of an earlier step as its referrer,
// initiator or document.
func (s *retainedSession) isFromRetiredDocumentLocked(req *pausedRequest) bool {
	if len(s.staleStepDocURLs) == 0 {
		return false
	}
	for name, value := range req.Request.Headers {
		if value != nil && strings.EqualFold(strings.TrimSpace(name), "referer") {
			if s.isRetiredDocURLLocked(strings.TrimSpace(fmt.Sprint(value))) {
				return true
			}
			break
		}
	}
	if req.Initiator != nil && req.Initiator.URL != "" && s.isRetiredDocURLLocked(req.Initiator.URL) {
		return true
	}
	if req.NetworkID != "" && s.isRetiredDocURLLocked(s.reqDocURLs[req.NetworkID]) {
		return true
	}
	return s.isRetiredDocURLLocked(s.reqDocURLs[req.RequestID])
}

func (s *retainedSession) isRetiredDocURLLocked(docURL string) bool {
	clean := stripURLFragment(docURL)
	if clean == "" {
		return false
	}
	if s.committedDocURL != "" && sameNavigationURL(clean, s.committedDocURL) {
		return false
	}
	if s.staleStepDocURLs[clean] {
		return true
	}
	for retired := range s.staleStepDocURLs {
		if sameNavigationURL(clean, retired) {
			return true
		}
	}
	return false
}

// rememberInjectedLocked records that a request got the caller headers, so that a redirect of it may get them too.
func (s *retainedSession) rememberInjectedLocked(requestID string) {
	if s.injectedReqs == nil {
		s.injectedReqs = make(map[string]bool)
	}
	if s.injectedReqs[requestID] {
		return
	}
	for len(s.injectedOrder) >= maxSessionNetEntries {
		oldest := s.injectedOrder[0]
		s.injectedOrder[0] = ""
		s.injectedOrder = s.injectedOrder[1:]
		delete(s.injectedReqs, oldest)
	}
	if cap(s.injectedOrder) > maxSessionNetEntries*4 {
		compact := make([]string, len(s.injectedOrder), maxSessionNetEntries)
		copy(compact, s.injectedOrder)
		s.injectedOrder = compact
	}
	s.injectedOrder = append(s.injectedOrder, requestID)
	s.injectedReqs[requestID] = true
}

// awaitLoaderProof waits for the event that names a request's document. It returns the caller headers when that is the
// committed document and nothing else speaks against it, and stopped when the session ended meanwhile.
func (s *retainedSession) awaitLoaderProof(req *pausedRequest) (headers map[string]string, stopped bool) {
	deadline := time.Now().Add(loaderProofWait)
	for {
		s.mu.Lock()
		loaderID := s.lookupReqLoaderLocked(req.NetworkID, req.RequestID)
		if (loaderID != "" && s.committedLoaderID != "") || s.isNoReferrerRequestLocked(req) || s.isTaintedNetRequestLocked(req) || time.Now().After(deadline) {
			headers = s.headersForProvenLoaderLocked(req, loaderID)
			s.mu.Unlock()
			return headers, false
		}
		if s.netNotifyCh == nil {
			s.netNotifyCh = make(chan struct{})
		}
		waitCh := s.netNotifyCh
		s.mu.Unlock()
		rem := time.Until(deadline)
		if rem <= 0 {
			continue
		}
		timer := time.NewTimer(rem)
		select {
		case <-waitCh:
			timer.Stop()
		case <-timer.C:
		case <-s.stopFetchCh:
			timer.Stop()
			return nil, true
		}
	}
}

// headersForProvenLoaderLocked repeats, with the state after the wait, the checks that can have changed meanwhile.
func (s *retainedSession) headersForProvenLoaderLocked(req *pausedRequest, loaderID string) map[string]string {
	docURL := ""
	if req.NetworkID != "" {
		docURL = s.reqDocURLs[req.NetworkID]
	}
	if docURL == "" {
		docURL = s.reqDocURLs[req.RequestID]
	}
	req.noReferrer = s.isNoReferrerRequestLocked(req)
	docOK := docURL == "" || (s.committedDocURL != "" && sameNavigationURL(docURL, s.committedDocURL))
	if loaderID == "" || s.committedLoaderID == "" || loaderID != s.committedLoaderID ||
		!docOK || s.isTaintedNetRequestLocked(req) || s.isUntrustedFrameLocked(req.FrameID) ||
		s.redirectedCrossOrigin || s.awaitingHarnessCommit || len(s.extraHeaders) == 0 ||
		!hasPositiveSameOriginProofWithPolicy(req.Request.Headers, req.noReferrer, s.initialOrigin) {
		return nil
	}
	s.rememberInjectedLocked(req.RequestID)
	return s.extraHeaders
}
