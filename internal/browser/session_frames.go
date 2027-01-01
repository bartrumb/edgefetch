package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

func (s *retainedSession) setFrameOriginLocked(frameID, origin string) {
	if frameID == "" {
		return
	}
	if s.frameOrigins == nil {
		s.frameOrigins = make(map[string]string)
	}
	if _, exists := s.frameOrigins[frameID]; !exists && len(s.frameOrigins) >= maxSessionFrameEntries {
		for k := range s.frameOrigins {
			if k != s.mainFrameID {
				delete(s.frameOrigins, k)
				break
			}
		}
	}
	s.frameOrigins[frameID] = origin
}

func (s *retainedSession) setChildFrameLocked(frameID, parentID string) {
	if frameID == "" || parentID == "" {
		return
	}
	if s.childFrames == nil {
		s.childFrames = make(map[string]string)
	}
	if _, exists := s.childFrames[frameID]; !exists && len(s.childFrames) >= maxSessionFrameEntries {
		for k := range s.childFrames {
			if k != s.mainFrameID {
				delete(s.childFrames, k)
				break
			}
		}
	}
	s.childFrames[frameID] = parentID
}

func (s *retainedSession) setFrameTaintedLocked(frameID string, tainted bool) {
	if frameID == "" {
		return
	}
	if s.frameTainted == nil {
		s.frameTainted = make(map[string]bool)
	}
	if _, exists := s.frameTainted[frameID]; !exists && len(s.frameTainted) >= maxSessionFrameEntries {
		for k := range s.frameTainted {
			if k != s.mainFrameID {
				delete(s.frameTainted, k)
				break
			}
		}
	}
	s.frameTainted[frameID] = tainted
}

func (s *retainedSession) lookupReqLoaderLocked(netID, reqID string) string {
	if len(s.reqLoaderIDs) == 0 {
		return ""
	}
	if netID != "" {
		if l := s.reqLoaderIDs[netID]; l != "" {
			return l
		}
	}
	if reqID != "" {
		return s.reqLoaderIDs[reqID]
	}
	return ""
}

// noteFrameAttached marks every child frame (srcdoc, blob:, data:, about:blank, same-origin or cross-origin iframe)
// tainted on attach and propagates parent frame taint to descendants.
func (s *retainedSession) noteFrameAttached(rawParams json.RawMessage) {
	var ev struct {
		FrameID       string `json:"frameId"`
		ParentFrameID string `json:"parentFrameId"`
	}
	if json.Unmarshal(rawParams, &ev) != nil || ev.FrameID == "" {
		return
	}
	s.mu.Lock()
	if ev.ParentFrameID != "" {
		s.setChildFrameLocked(ev.FrameID, ev.ParentFrameID)
		// Inherit parent taint and unconditionally taint all child frames (including non-network srcdoc/about:blank/blob:/data:).
		s.setFrameTaintedLocked(ev.FrameID, true)
		s.sawUninjectedSubdoc = true
	} else if s.frameTainted[ev.ParentFrameID] {
		s.setFrameTaintedLocked(ev.FrameID, true)
	}
	s.mu.Unlock()
}

// noteFrameNavigated updates per-frame origins and resets/sets taint ONLY when a frame actually commits a document (Page.frameNavigated).
func (s *retainedSession) noteFrameNavigated(rawParams json.RawMessage) {
	var ev struct {
		Frame struct {
			ID             string `json:"id"`
			ParentID       string `json:"parentId"`
			LoaderID       string `json:"loaderId"`
			URL            string `json:"url"`
			SecurityOrigin string `json:"securityOrigin"`
		} `json:"frame"`
	}
	if json.Unmarshal(rawParams, &ev) != nil || ev.Frame.ID == "" {
		return
	}
	urlOrigin := canonicalURLOrigin(ev.Frame.URL)
	secOrigin := canonicalURLOrigin(ev.Frame.SecurityOrigin)
	s.mu.Lock()
	if ev.Frame.ParentID != "" {
		s.setChildFrameLocked(ev.Frame.ID, ev.Frame.ParentID)
		s.setFrameOriginLocked(ev.Frame.ID, urlOrigin)
		s.setFrameTaintedLocked(ev.Frame.ID, true)
		s.sawUninjectedSubdoc = true
		s.clearIsolatedWorldLocked("", ev.Frame.ID)
		s.dropElementRefsForFrameLocked(ev.Frame.ID)
		s.mu.Unlock()
		return
	}
	s.mainFrameID = ev.Frame.ID
	s.clearIsolatedWorldLocked(s.cdpSessionID, "")
	s.elementRefs = nil
	if s.hasCommittedDoc || s.committedDocURL != "" {
		s.stepRotated = true
	}
	if s.committedDocURL != "" {
		newClean := stripURLFragment(ev.Frame.URL)
		if newClean != "" && !sameNavigationURL(s.committedDocURL, newClean) {
			if s.staleStepDocURLs == nil || len(s.staleStepDocURLs) >= 64 {
				s.staleStepDocURLs = make(map[string]bool)
			}
			s.staleStepDocURLs[s.committedDocURL] = true
		}
	}
	s.hasCommittedDoc = true
	s.committedLoaderID = ev.Frame.LoaderID
	s.committedDocURL = stripURLFragment(ev.Frame.URL)
	if s.committedDocURL != "" && s.staleStepDocURLs != nil {
		delete(s.staleStepDocURLs, s.committedDocURL)
	}
	// Clear old child frames and reset frameOrigins to the newly committed top-level frame so frame maps stay O(active frames).
	s.childFrames = make(map[string]string)
	s.frameOrigins = map[string]string{ev.Frame.ID: urlOrigin}

	wasAwaitingHarness := s.awaitingHarnessCommit
	loaderOK := s.pendingNavLoaderID == "" || ev.Frame.LoaderID == "" || ev.Frame.LoaderID == s.pendingNavLoaderID
	// Top-level main frame commit: untainted ONLY when committing the single expected harness Page.navigate to initialOrigin
	// with zero cross-origin redirect hops (taints immediately on cross-origin redirect, blob:, data:, about:blank, BFCache, reload, or meta refresh).
	if wasAwaitingHarness && !s.pendingNavCrossOrigin && loaderOK && s.initialOrigin != "" &&
		urlOrigin == s.initialOrigin && (secOrigin == "" || secOrigin == s.initialOrigin) {
		if s.pendingStepHeaders != nil {
			s.extraHeaders = s.pendingStepHeaders
			s.pendingStepHeaders = nil
		}
		s.hasHarnessCommittedDoc = true
		s.harnessCommittedURL = s.committedDocURL
		s.harnessCommittedLoaderID = ev.Frame.LoaderID
		s.headersBoundOnHarnessCommit = s.hasExtraHeaders && len(s.extraHeaders) > 0
		s.awaitingHarnessCommit = false
		s.awaitingHarnessDocNav = false
		s.pendingNavLoaderID = ""
		s.redirectedCrossOrigin = false
		s.sawUninjectedSubdoc = false
		s.frameTainted = map[string]bool{ev.Frame.ID: false}
		if ev.Frame.LoaderID != "" {
			for reqID := range s.taintedNetReqs {
				if ldr := s.reqLoaderIDs[reqID]; ldr != "" && ldr != ev.Frame.LoaderID {
					delete(s.taintedNetReqs, reqID)
				}
			}
			for reqID := range s.crossOriginNetReqs {
				if ldr := s.reqLoaderIDs[reqID]; ldr != "" && ldr != ev.Frame.LoaderID {
					delete(s.crossOriginNetReqs, reqID)
				}
			}
		} else {
			s.taintedNetReqs = nil
			s.crossOriginNetReqs = nil
		}
		s.taintedNetSaturated = len(s.taintedNetReqs) >= maxSessionNetEntries
		s.crossOriginNetSaturated = len(s.crossOriginNetReqs) >= maxSessionNetEntries
	} else {
		if wasAwaitingHarness {
			s.pendingStepHeaders = nil
		}
		s.hasHarnessCommittedDoc = false
		s.harnessCommittedURL = ""
		s.harnessCommittedLoaderID = ""
		s.headersBoundOnHarnessCommit = false
		s.awaitingHarnessCommit = false
		s.awaitingHarnessDocNav = false
		s.pendingNavLoaderID = ""
		s.redirectedCrossOrigin = true
		s.sawUninjectedSubdoc = true
		s.frameTainted = map[string]bool{ev.Frame.ID: true}
	}
	if s.netNotifyCh != nil {
		close(s.netNotifyCh)
		s.netNotifyCh = nil
	}
	s.mu.Unlock()
}

func (s *retainedSession) noteNavigatedWithinDocument(rawParams json.RawMessage) {
	var ev struct {
		FrameID string `json:"frameId"`
		URL     string `json:"url"`
	}
	if json.Unmarshal(rawParams, &ev) != nil || ev.FrameID == "" {
		return
	}
	urlOrigin := canonicalURLOrigin(ev.URL)
	cleanURL := stripURLFragment(ev.URL)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mainFrameID != "" && ev.FrameID != s.mainFrameID {
		s.setFrameOriginLocked(ev.FrameID, urlOrigin)
		s.setFrameTaintedLocked(ev.FrameID, true)
		s.sawUninjectedSubdoc = true
		return
	}
	if s.mainFrameID == "" {
		s.mainFrameID = ev.FrameID
	}
	s.hasCommittedDoc = true
	if cleanURL != "" {
		s.committedDocURL = cleanURL
		s.setFrameOriginLocked(ev.FrameID, urlOrigin)
	}
	if s.initialOrigin != "" && urlOrigin != s.initialOrigin {
		s.redirectedCrossOrigin = true
		s.hasHarnessCommittedDoc = false
		s.headersBoundOnHarnessCommit = false
		s.setFrameTaintedLocked(ev.FrameID, true)
		return
	}
	if !s.hasHarnessCommittedDoc || s.harnessCommittedURL == "" || !sameNavigationURL(cleanURL, s.harnessCommittedURL) {
		s.hasHarnessCommittedDoc = false
		s.headersBoundOnHarnessCommit = false
	}
}

func (s *retainedSession) noteFrameDetached(rawParams json.RawMessage) {
	var ev struct {
		FrameID string `json:"frameId"`
	}
	if json.Unmarshal(rawParams, &ev) != nil || ev.FrameID == "" {
		return
	}
	s.mu.Lock()
	delete(s.frameOrigins, ev.FrameID)
	delete(s.childFrames, ev.FrameID)
	if ev.FrameID == s.mainFrameID {
		s.elementRefs = nil
	} else {
		s.dropElementRefsForFrameLocked(ev.FrameID)
	}
	if ev.FrameID == s.mainFrameID {
		// Keep detached mainFrameID marked tainted so late unload/keepalive requests on mainFrameID are blocked.
		s.hasHarnessCommittedDoc = false
		s.headersBoundOnHarnessCommit = false
		s.setFrameTaintedLocked(ev.FrameID, true)
	} else {
		// Non-mainFrameID frames are already rejected by `paused.FrameID != s.mainFrameID`, so evict cleanly to bound memory.
		delete(s.frameTainted, ev.FrameID)
		s.clearIsolatedWorldLocked("", ev.FrameID)
	}
	s.mu.Unlock()
}

func (s *retainedSession) taintFrameForNonCommittedNavigation(frameID string) {
	s.mu.Lock()
	s.sawUninjectedSubdoc = true
	if frameID != "" {
		s.setFrameTaintedLocked(frameID, true)
	}
	if frameID == "" || frameID == s.mainFrameID {
		s.clearIsolatedWorldLocked(s.cdpSessionID, "")
		s.awaitingHarnessCommit = false
		s.pendingNavCrossOrigin = true
		s.redirectedCrossOrigin = true
		s.hasHarnessCommittedDoc = false
		s.headersBoundOnHarnessCommit = false
		if s.mainFrameID != "" {
			s.setFrameTaintedLocked(s.mainFrameID, true)
		}
	}
	s.mu.Unlock()
}

func (s *retainedSession) noteDownloadWillBegin(cdp *cdpConn, rawParams json.RawMessage) {
	var ev struct {
		FrameID string `json:"frameId"`
		GUID    string `json:"guid"`
	}
	if json.Unmarshal(rawParams, &ev) != nil {
		return
	}
	s.taintFrameForNonCommittedNavigation(ev.FrameID)
	s.mu.Lock()
	browserContextID := s.browserContextID
	s.mu.Unlock()
	if cdp != nil && ev.GUID != "" {
		go cancelCDPDownload(cdp, ev.GUID, browserContextID)
	}
}

func (s *retainedSession) trackReqMetaIDLocked(reqID string) {
	if reqID == "" {
		return
	}
	_, hasLoader := s.reqLoaderIDs[reqID]
	_, hasDoc := s.reqDocURLs[reqID]
	_, hasScript := s.scriptInitiatedReqs[reqID]
	_, hasNoRef := s.noReferrerReqs[reqID]
	if hasLoader || hasDoc || hasScript || hasNoRef {
		return
	}
	for len(s.reqMetaOrder) >= maxSessionNetEntries {
		oldest := s.reqMetaOrder[0]
		s.reqMetaOrder[0] = ""
		s.reqMetaOrder = s.reqMetaOrder[1:]
		delete(s.reqLoaderIDs, oldest)
		delete(s.reqDocURLs, oldest)
		delete(s.scriptInitiatedReqs, oldest)
		delete(s.noReferrerReqs, oldest)
	}
	if cap(s.reqMetaOrder) > maxSessionNetEntries*4 {
		compact := make([]string, len(s.reqMetaOrder), maxSessionNetEntries)
		copy(compact, s.reqMetaOrder)
		s.reqMetaOrder = compact
	}
	s.reqMetaOrder = append(s.reqMetaOrder, reqID)
}

func (s *retainedSession) noteNetworkRequestWillBeSent(rawParams json.RawMessage) {
	var ev struct {
		RequestID   string `json:"requestId"`
		LoaderID    string `json:"loaderId"`
		Type        string `json:"type"`
		DocumentURL string `json:"documentURL"`
		Request     struct {
			ReferrerPolicy string         `json:"referrerPolicy"`
			Headers        map[string]any `json:"headers"`
		} `json:"request"`
		Initiator struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"initiator"`
	}
	if json.Unmarshal(rawParams, &ev) != nil || ev.RequestID == "" {
		return
	}
	docClean := stripURLFragment(ev.DocumentURL)
	docOrigin := canonicalURLOrigin(ev.DocumentURL)
	rawInitURL := strings.TrimSpace(ev.Initiator.URL)
	initURLOrigin := canonicalURLOrigin(rawInitURL)
	isNoReferrer := isNoReferrerPolicy(ev.Request.ReferrerPolicy) ||
		(len(ev.Request.Headers) > 0 && !hasNonEmptyRefererHeader(ev.Request.Headers))

	s.mu.Lock()
	if ev.LoaderID != "" || docClean != "" || strings.EqualFold(ev.Initiator.Type, "script") || rawInitURL != "" || isNoReferrer {
		s.trackReqMetaIDLocked(ev.RequestID)
	}
	if ev.LoaderID != "" {
		if s.reqLoaderIDs == nil {
			s.reqLoaderIDs = make(map[string]string)
		}
		s.reqLoaderIDs[ev.RequestID] = ev.LoaderID
	}
	if docClean != "" {
		if s.reqDocURLs == nil {
			s.reqDocURLs = make(map[string]string)
		}
		s.reqDocURLs[ev.RequestID] = docClean
	}
	if strings.EqualFold(ev.Initiator.Type, "script") || rawInitURL != "" {
		if s.scriptInitiatedReqs == nil {
			s.scriptInitiatedReqs = make(map[string]bool)
		}
		s.scriptInitiatedReqs[ev.RequestID] = true
	}
	if isNoReferrer {
		if s.noReferrerReqs == nil {
			s.noReferrerReqs = make(map[string]bool)
		}
		s.noReferrerReqs[ev.RequestID] = true
	}
	// Cross-origin initiator or non-http(s) document/initiator taints JSON harvesting even on headerless sessions.
	badCrossOriginReq := (ev.DocumentURL != "" && docOrigin == "") ||
		(rawInitURL != "" && (initURLOrigin == "" || (docOrigin != "" && initURLOrigin != docOrigin)))
	if badCrossOriginReq {
		if s.crossOriginNetReqs == nil {
			s.crossOriginNetReqs = make(map[string]bool)
		}
		if _, exists := s.crossOriginNetReqs[ev.RequestID]; !exists {
			if len(s.crossOriginNetReqs) >= maxSessionNetEntries {
				s.crossOriginNetSaturated = true
			} else {
				s.crossOriginNetReqs[ev.RequestID] = true
			}
		}
	}
	initOrigin := s.initialOrigin
	if initOrigin != "" {
		badDoc := ev.DocumentURL != "" && docOrigin != initOrigin
		badInit := rawInitURL != "" && initURLOrigin != initOrigin
		if badDoc || badInit {
			if s.taintedNetReqs == nil {
				s.taintedNetReqs = make(map[string]bool)
			}
			if _, exists := s.taintedNetReqs[ev.RequestID]; !exists {
				if len(s.taintedNetReqs) >= maxSessionNetEntries {
					// Never wipe taintedNetReqs on overflow; fail closed for the remainder of this navigation.
					s.taintedNetSaturated = true
				} else {
					s.taintedNetReqs[ev.RequestID] = true
				}
			}
		}
	}
	if s.netNotifyCh != nil {
		close(s.netNotifyCh)
		s.netNotifyCh = nil
	}
	s.mu.Unlock()
}

func (s *retainedSession) noteNetworkResponseReceived(rawParams json.RawMessage) {
	var ev struct {
		RequestID string `json:"requestId"`
		Type      string `json:"type"`
		FrameID   string `json:"frameId"`
		Response  struct {
			Status  int               `json:"status"`
			Headers map[string]string `json:"headers"`
		} `json:"response"`
	}
	if json.Unmarshal(rawParams, &ev) != nil || !strings.EqualFold(ev.Type, "Document") {
		return
	}
	isAttachment := false
	for k, v := range ev.Response.Headers {
		if strings.EqualFold(strings.TrimSpace(k), "content-disposition") &&
			strings.HasPrefix(strings.ToLower(strings.TrimSpace(v)), "attachment") {
			isAttachment = true
			break
		}
	}
	if ev.Response.Status != http.StatusNoContent && ev.Response.Status != http.StatusResetContent && !isAttachment {
		return
	}
	s.taintFrameForNonCommittedNavigation(ev.FrameID)
}

func (s *retainedSession) noteNetworkLoadingFailed(rawParams json.RawMessage) {
	var ev struct {
		RequestID string `json:"requestId"`
	}
	if json.Unmarshal(rawParams, &ev) != nil || ev.RequestID == "" {
		return
	}
	s.mu.Lock()
	if s.navChainReqID != "" && ev.RequestID == s.navChainReqID {
		s.awaitingHarnessCommit = false
		s.pendingNavCrossOrigin = true
		s.redirectedCrossOrigin = true
		s.hasHarnessCommittedDoc = false
		s.headersBoundOnHarnessCommit = false
		if s.mainFrameID != "" {
			s.setFrameTaintedLocked(s.mainFrameID, true)
		}
	}
	s.mu.Unlock()
}

func (s *retainedSession) failClosedSeedLocked(frameID string) {
	s.redirectedCrossOrigin = true
	s.hasHarnessCommittedDoc = false
	s.headersBoundOnHarnessCommit = false
	if frameID != "" {
		s.setFrameTaintedLocked(frameID, true)
	} else if s.mainFrameID != "" {
		s.setFrameTaintedLocked(s.mainFrameID, true)
	}
}

func (s *retainedSession) seedFrameTree(ctx context.Context, cdp *cdpConn, failClosedOnBlankOrErr ...bool) {
	mustValidate := len(failClosedOnBlankOrErr) > 0 && failClosedOnBlankOrErr[0]
	type node struct {
		Frame struct {
			ID       string `json:"id"`
			ParentID string `json:"parentId"`
			LoaderID string `json:"loaderId"`
			URL      string `json:"url"`
		} `json:"frame"`
		ChildFrames []json.RawMessage `json:"childFrames"`
	}
	var out struct {
		FrameTree json.RawMessage `json:"frameTree"`
	}
	if cdp.call(ctx, s.cdpSessionID, "Page.getFrameTree", nil, &out) != nil || len(out.FrameTree) == 0 {
		if mustValidate {
			s.mu.Lock()
			s.failClosedSeedLocked("")
			s.mu.Unlock()
		}
		return
	}
	s.mu.Lock()
	if !s.fetchEnabled {
		s.childFrames = make(map[string]string)
	}
	s.mu.Unlock()
	sawRoot := false
	var walk func(raw json.RawMessage, parentID string, isRoot bool)
	walk = func(raw json.RawMessage, parentID string, isRoot bool) {
		var n node
		if json.Unmarshal(raw, &n) != nil || n.Frame.ID == "" {
			if isRoot && mustValidate {
				s.mu.Lock()
				s.failClosedSeedLocked("")
				s.mu.Unlock()
			}
			return
		}
		fOrigin := canonicalURLOrigin(n.Frame.URL)
		s.mu.Lock()
		if isRoot {
			sawRoot = true
			s.mainFrameID = n.Frame.ID
			if n.Frame.URL != "" && !strings.EqualFold(n.Frame.URL, "about:blank") {
				cleanURL := stripURLFragment(n.Frame.URL)
				s.hasCommittedDoc = true
				s.committedDocURL = cleanURL
				if s.committedLoaderID == "" && n.Frame.LoaderID != "" {
					s.committedLoaderID = n.Frame.LoaderID
				}
				s.setFrameOriginLocked(n.Frame.ID, fOrigin)
				harnessTrusted := s.hasHarnessCommittedDoc &&
					s.headersBoundOnHarnessCommit &&
					!s.redirectedCrossOrigin &&
					!s.frameTainted[n.Frame.ID] &&
					s.initialOrigin != "" &&
					fOrigin == s.initialOrigin &&
					s.harnessCommittedURL != "" &&
					sameNavigationURL(cleanURL, s.harnessCommittedURL) &&
					(s.harnessCommittedLoaderID == "" || n.Frame.LoaderID == "" || n.Frame.LoaderID == s.harnessCommittedLoaderID)
				if !harnessTrusted {
					s.failClosedSeedLocked(n.Frame.ID)
				}
			} else if mustValidate || s.hasCommittedDoc {
				s.failClosedSeedLocked(n.Frame.ID)
			}
		} else {
			effParent := n.Frame.ParentID
			if effParent == "" {
				effParent = parentID
			}
			s.setChildFrameLocked(n.Frame.ID, effParent)
			s.setFrameOriginLocked(n.Frame.ID, fOrigin)
			s.setFrameTaintedLocked(n.Frame.ID, true)
		}
		s.mu.Unlock()
		for _, c := range n.ChildFrames {
			walk(c, n.Frame.ID, false)
		}
	}
	walk(out.FrameTree, "", true)
	if !sawRoot && mustValidate {
		s.mu.Lock()
		s.failClosedSeedLocked("")
		s.mu.Unlock()
	}
}

func (s *retainedSession) expectHarnessNavigation(targetURL string) {
	if s == nil {
		return
	}
	targetOrigin := canonicalURLOrigin(targetURL)
	s.mu.Lock()
	// IMPORTANT: Never clear s.frameTainted or s.redirectedCrossOrigin here when a step begins;
	// taint is cleared only in noteFrameNavigated once the new top-level document actually commits.
	if s.hasCommittedDoc || s.committedDocURL != "" {
		s.stepRotated = true
	}
	if s.committedDocURL != "" && targetURL != "" && !sameNavigationURL(s.committedDocURL, targetURL) {
		if s.staleStepDocURLs == nil || len(s.staleStepDocURLs) >= 64 {
			s.staleStepDocURLs = make(map[string]bool)
		}
		s.staleStepDocURLs[s.committedDocURL] = true
	}
	s.pendingNavLoaderID = ""
	s.navChainReqID = ""
	if s.initialOrigin != "" && targetOrigin == s.initialOrigin {
		s.harnessNavURL = targetURL
		s.awaitingHarnessDocNav = true
		s.awaitingHarnessCommit = true
		s.pendingNavCrossOrigin = false
	} else {
		s.harnessNavURL = ""
		s.awaitingHarnessDocNav = false
		s.awaitingHarnessCommit = false
		s.pendingNavCrossOrigin = true
		s.redirectedCrossOrigin = true
	}
	s.mu.Unlock()
}

func (s *retainedSession) clearExpectedHarnessNavigation() {
	if s == nil {
		return
	}
	s.mu.Lock()
	uncommittedOnExisting := s.awaitingHarnessCommit && s.hasCommittedDoc
	s.harnessNavURL = ""
	s.awaitingHarnessDocNav = false
	s.awaitingHarnessCommit = false
	s.pendingNavLoaderID = ""
	if uncommittedOnExisting {
		s.redirectedCrossOrigin = true
		if s.mainFrameID != "" {
			s.setFrameTaintedLocked(s.mainFrameID, true)
		}
	}
	s.mu.Unlock()
}
