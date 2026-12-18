package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// CapturedJSONResponse holds a bounded, same-origin HTTP 200 application/json XHR/Fetch payload
// observed on the untainted top-level frame during headless browser rendering.
type CapturedJSONResponse struct {
	URL    string `json:"url"`
	Method string `json:"method,omitempty"`
	Status int    `json:"status"`
	Body   string `json:"body"`
}

const maxRejectedJSONRequests = 1024

type jsonNetCandidate struct {
	requestID    string
	method       string
	reqURL       string
	respURL      string
	frameID      string
	documentURL  string
	initiatorURL string
	jsonOK       bool
	finished     bool
}

type jsonResponseHarvester struct {
	sessionID   string
	mainFrameID string
	childFrames map[string]bool
	candidates  map[string]*jsonNetCandidate
	rejected    map[string]bool
	saturated   bool
	order       []string
}

func (s *retainedSession) snapshotChildFrames() map[string]bool {
	out := make(map[string]bool)
	if s == nil {
		return out
	}
	s.mu.Lock()
	for id := range s.childFrames {
		out[id] = true
	}
	s.mu.Unlock()
	return out
}

func newJSONResponseHarvester(sessionID, mainFrameID string, initialChildren ...map[string]bool) *jsonResponseHarvester {
	cf := make(map[string]bool)
	for _, m := range initialChildren {
		for k, v := range m {
			if v && len(cf) < maxSessionFrameEntries {
				cf[k] = true
			}
		}
	}
	return &jsonResponseHarvester{
		sessionID:   sessionID,
		mainFrameID: mainFrameID,
		childFrames: cf,
		candidates:  make(map[string]*jsonNetCandidate),
		rejected:    make(map[string]bool),
	}
}

func (h *jsonResponseHarvester) rejectRequest(reqID string) {
	if h == nil || reqID == "" {
		return
	}
	delete(h.candidates, reqID)
	if len(h.rejected) >= maxRejectedJSONRequests {
		h.saturated = true
		return
	}
	h.rejected[reqID] = true
}

func isJSONMimeType(mimeType string, headers map[string]string) bool {
	check := func(raw string) bool {
		semi := strings.IndexByte(raw, ';')
		if semi >= 0 {
			raw = raw[:semi]
		}
		m := strings.ToLower(strings.TrimSpace(raw))
		if m == "" || strings.HasSuffix(m, "/problem+json") {
			return false
		}
		return m == "application/json" || m == "text/json" || strings.HasSuffix(m, "+json")
	}
	if check(mimeType) {
		return true
	}
	for k, v := range headers {
		if strings.EqualFold(strings.TrimSpace(k), "content-type") && check(v) {
			return true
		}
	}
	return false
}

func parsePositiveContentLength(headers map[string]string) int64 {
	for k, v := range headers {
		if strings.EqualFold(strings.TrimSpace(k), "content-length") {
			if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n >= 0 {
				return n
			}
		}
	}
	return -1
}

func (h *jsonResponseHarvester) handleEvent(ev cdpEvent) {
	if h == nil || ev.SessionID != h.sessionID {
		return
	}
	switch ev.Method {
	case "Page.frameAttached":
		var fa struct {
			FrameID       string `json:"frameId"`
			ParentFrameID string `json:"parentFrameId"`
		}
		if json.Unmarshal(ev.Params, &fa) == nil && fa.FrameID != "" && fa.ParentFrameID != "" {
			if len(h.childFrames) < maxSessionFrameEntries {
				h.childFrames[fa.FrameID] = true
			}
		}
	case "Page.frameNavigated":
		var fn struct {
			Frame struct {
				ID       string `json:"id"`
				ParentID string `json:"parentId"`
			} `json:"frame"`
		}
		if json.Unmarshal(ev.Params, &fn) == nil && fn.Frame.ID != "" {
			if fn.Frame.ParentID != "" {
				if len(h.childFrames) < maxSessionFrameEntries {
					h.childFrames[fn.Frame.ID] = true
				}
				return
			}
			h.mainFrameID = fn.Frame.ID
			h.childFrames = make(map[string]bool)
			h.candidates = make(map[string]*jsonNetCandidate)
			h.rejected = make(map[string]bool)
			h.saturated = false
			h.order = h.order[:0]
		}
	case "Network.requestWillBeSent":
		var rw struct {
			RequestID        string `json:"requestId"`
			FrameID          string `json:"frameId"`
			Type             string `json:"type"`
			DocumentURL      string `json:"documentURL"`
			RedirectResponse *struct {
				Status int    `json:"status"`
				URL    string `json:"url"`
			} `json:"redirectResponse,omitempty"`
			Initiator struct {
				URL string `json:"url"`
			} `json:"initiator"`
			Request struct {
				URL    string `json:"url"`
				Method string `json:"method"`
			} `json:"request"`
		}
		if json.Unmarshal(ev.Params, &rw) != nil || rw.RequestID == "" {
			return
		}
		if h.saturated || h.rejected[rw.RequestID] {
			delete(h.candidates, rw.RequestID)
			return
		}
		if rw.Type != "XHR" && rw.Type != "Fetch" {
			h.rejectRequest(rw.RequestID)
			return
		}
		if rw.FrameID == "" || h.childFrames[rw.FrameID] || (h.mainFrameID != "" && rw.FrameID != h.mainFrameID) {
			h.rejectRequest(rw.RequestID)
			return
		}
		// Reject any redirect hop with missing initial candidate or any cross-origin redirect hop permanently.
		if rw.RedirectResponse != nil {
			prev, exists := h.candidates[rw.RequestID]
			if !exists {
				h.rejectRequest(rw.RequestID)
				return
			}
			prevOrigin := canonicalURLOrigin(prev.reqURL)
			redirFromOrigin := canonicalURLOrigin(rw.RedirectResponse.URL)
			nextOrigin := canonicalURLOrigin(rw.Request.URL)
			if !strings.HasPrefix(prevOrigin, "https://") || nextOrigin != prevOrigin || (redirFromOrigin != "" && redirFromOrigin != prevOrigin) {
				h.rejectRequest(rw.RequestID)
				return
			}
			prev.respURL = rw.Request.URL
			return
		}
		cand, exists := h.candidates[rw.RequestID]
		if !exists {
			if strings.TrimSpace(rw.DocumentURL) == "" || len(h.candidates) >= maxTrackedJSONCandidates || len(h.order) >= maxTrackedJSONCandidates*2 {
				h.rejectRequest(rw.RequestID)
				return
			}
			cand = &jsonNetCandidate{
				requestID:    rw.RequestID,
				method:       strings.ToUpper(strings.TrimSpace(rw.Request.Method)),
				reqURL:       rw.Request.URL,
				frameID:      rw.FrameID,
				documentURL:  rw.DocumentURL,
				initiatorURL: rw.Initiator.URL,
			}
			h.candidates[rw.RequestID] = cand
			h.order = append(h.order, rw.RequestID)
		} else {
			cand.respURL = rw.Request.URL
		}
	case "Network.responseReceived":
		var rr struct {
			RequestID string `json:"requestId"`
			Type      string `json:"type"`
			FrameID   string `json:"frameId"`
			Response  struct {
				URL      string            `json:"url"`
				Status   int               `json:"status"`
				MimeType string            `json:"mimeType"`
				Headers  map[string]string `json:"headers"`
			} `json:"response"`
		}
		if json.Unmarshal(ev.Params, &rr) != nil || rr.RequestID == "" {
			return
		}
		if h.saturated || h.rejected[rr.RequestID] {
			delete(h.candidates, rr.RequestID)
			return
		}
		// Never resurrect or synthesize a candidate on `responseReceived` without a vetted `requestWillBeSent`.
		cand, exists := h.candidates[rr.RequestID]
		if !exists {
			h.rejectRequest(rr.RequestID)
			return
		}
		if rr.Type != "XHR" && rr.Type != "Fetch" {
			h.rejectRequest(rr.RequestID)
			return
		}
		if rr.FrameID == "" || h.childFrames[rr.FrameID] || (h.mainFrameID != "" && rr.FrameID != h.mainFrameID) {
			h.rejectRequest(rr.RequestID)
			return
		}
		if rr.Response.Status != http.StatusOK || !isJSONMimeType(rr.Response.MimeType, rr.Response.Headers) {
			h.rejectRequest(rr.RequestID)
			return
		}
		if cl := parsePositiveContentLength(rr.Response.Headers); cl > maxSingleCapturedJSONBytes {
			h.rejectRequest(rr.RequestID)
			return
		}
		if canonicalURLOrigin(rr.Response.URL) == "" || canonicalURLOrigin(rr.Response.URL) != canonicalURLOrigin(cand.reqURL) {
			h.rejectRequest(rr.RequestID)
			return
		}
		cand.respURL = rr.Response.URL
		cand.jsonOK = true
	case "Network.loadingFinished":
		var lf struct {
			RequestID         string  `json:"requestId"`
			EncodedDataLength float64 `json:"encodedDataLength"`
		}
		if json.Unmarshal(ev.Params, &lf) != nil || lf.RequestID == "" {
			return
		}
		if h.saturated || h.rejected[lf.RequestID] {
			delete(h.candidates, lf.RequestID)
			return
		}
		cand, exists := h.candidates[lf.RequestID]
		if !exists {
			return
		}
		if lf.EncodedDataLength > maxSingleCapturedJSONBytes {
			h.rejectRequest(lf.RequestID)
			return
		}
		cand.finished = true
	case "Network.loadingFailed":
		var lf struct {
			RequestID string `json:"requestId"`
		}
		if json.Unmarshal(ev.Params, &lf) == nil && lf.RequestID != "" {
			h.rejectRequest(lf.RequestID)
		}
	}
}

func (s *retainedSession) isNetRequestTaintedForHarvest(reqID, committedOrigin string) bool {
	if s == nil || reqID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.crossOriginNetSaturated || (s.crossOriginNetReqs != nil && s.crossOriginNetReqs[reqID]) {
		return true
	}
	if docU := s.reqDocURLs[reqID]; docU != "" && committedOrigin != "" && canonicalURLOrigin(docU) != committedOrigin {
		return true
	}
	if s.everHadExtraHeaders || s.hasExtraHeaders || s.pendingStepHeaders != nil {
		if s.taintedNetSaturated || (s.taintedNetReqs != nil && s.taintedNetReqs[reqID]) {
			return true
		}
		if s.redirectedCrossOrigin || s.pendingStepHeaders != nil {
			return true
		}
		if s.mainFrameID != "" && s.frameTainted != nil && s.frameTainted[s.mainFrameID] {
			return true
		}
		if s.hasCommittedDoc && (!s.hasHarnessCommittedDoc || !s.headersBoundOnHarnessCommit) {
			return true
		}
	}
	return false
}

func (r *Renderer) harvestSameOriginJSONBodies(
	ctx context.Context,
	cdp *cdpConn,
	sess *retainedSession,
	harvester *jsonResponseHarvester,
	finalURL string,
) []CapturedJSONResponse {
	if cdp == nil || harvester == nil || harvester.saturated || len(harvester.order) == 0 {
		return nil
	}
	committedOrigin := canonicalURLOrigin(finalURL)
	if !strings.HasPrefix(committedOrigin, "https://") {
		return nil
	}
	mainFrame := harvester.mainFrameID
	if mainFrame == "" {
		mainFrame = sess.getMainFrameID()
	}
	if mainFrame == "" {
		return nil
	}
	sessChildren := sess.snapshotChildFrames()

	bctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()

	eligible := make([]*jsonNetCandidate, 0, maxCapturedJSONResponses)
	for _, reqID := range harvester.order {
		if harvester.rejected[reqID] {
			continue
		}
		cand, ok := harvester.candidates[reqID]
		if !ok || !cand.jsonOK || !cand.finished {
			continue
		}
		if cand.frameID == "" || cand.frameID != mainFrame || harvester.childFrames[cand.frameID] || sessChildren[cand.frameID] {
			continue
		}
		if sess.isNetRequestTaintedForHarvest(reqID, committedOrigin) {
			continue
		}
		effURL := strings.TrimSpace(cand.respURL)
		if effURL == "" {
			effURL = strings.TrimSpace(cand.reqURL)
		}
		if effURL == "" || canonicalURLOrigin(effURL) != committedOrigin {
			continue
		}
		if strings.TrimSpace(cand.reqURL) == "" || canonicalURLOrigin(cand.reqURL) != committedOrigin {
			continue
		}
		// Require non-empty main-frame documentURL matching committedOrigin.
		if strings.TrimSpace(cand.documentURL) == "" || canonicalURLOrigin(cand.documentURL) != committedOrigin {
			continue
		}
		if cand.initiatorURL != "" && canonicalURLOrigin(cand.initiatorURL) != committedOrigin {
			continue
		}
		parsedU, pErr := url.Parse(effURL)
		if pErr != nil || !strings.EqualFold(parsedU.Scheme, "https") {
			continue
		}
		parsedU.User = nil
		parsedU.Fragment = ""
		if r.allow != nil && r.allow(parsedU) != nil {
			continue
		}
		// Enforce `robots.txt` politeness on every harvested XHR/Fetch JSON endpoint.
		if r.CheckRobots != nil && r.CheckRobots(bctx, parsedU.String()) != nil {
			continue
		}
		eligible = append(eligible, cand)
		if len(eligible) >= maxCapturedJSONResponses*2 {
			break
		}
	}
	if len(eligible) == 0 {
		return nil
	}

	var captured []CapturedJSONResponse
	totalBytes := 0
	sessionID := harvester.sessionID

	for _, cand := range eligible {
		if len(captured) >= maxCapturedJSONResponses || totalBytes >= maxTotalCapturedJSONBytes {
			break
		}
		var bodyOut struct {
			Body          string `json:"body"`
			Base64Encoded bool   `json:"base64Encoded"`
		}
		if err := cdp.call(bctx, sessionID, "Network.getResponseBody", map[string]any{"requestId": cand.requestID}, &bodyOut); err != nil {
			continue
		}
		if bodyOut.Body == "" {
			continue
		}
		var rawBytes []byte
		if bodyOut.Base64Encoded {
			if len(bodyOut.Body) > (maxSingleCapturedJSONBytes*4)/3+8 {
				continue
			}
			decoded, dErr := base64.StdEncoding.DecodeString(bodyOut.Body)
			if dErr != nil {
				continue
			}
			rawBytes = decoded
		} else {
			if len(bodyOut.Body) > maxSingleCapturedJSONBytes {
				continue
			}
			rawBytes = []byte(bodyOut.Body)
		}
		if len(rawBytes) == 0 || len(rawBytes) > maxSingleCapturedJSONBytes || totalBytes+len(rawBytes) > maxTotalCapturedJSONBytes {
			continue
		}
		if !utf8.Valid(rawBytes) || !json.Valid(rawBytes) {
			continue
		}
		trimmed := bytes.TrimSpace(rawBytes)
		if len(trimmed) < 2 || (trimmed[0] != '{' && trimmed[0] != '[') {
			continue
		}
		effURL := strings.TrimSpace(cand.respURL)
		if effURL == "" {
			effURL = strings.TrimSpace(cand.reqURL)
		}
		u, uErr := url.Parse(effURL)
		if uErr != nil {
			continue
		}
		u.User = nil
		u.Fragment = ""
		totalBytes += len(rawBytes)
		captured = append(captured, CapturedJSONResponse{
			URL:    u.String(),
			Method: cand.method,
			Status: http.StatusOK,
			Body:   string(rawBytes),
		})
	}
	return captured
}

// startJSONHarvester collects the session's JSON responses in the background. stop drains the events that have already
// arrived and waits for the collector to end; it may be called more than once.
func startJSONHarvester(cdp *cdpConn, sess *retainedSession) (h *jsonResponseHarvester, stop func()) {
	h = newJSONResponseHarvester(sess.cdpSessionID, sess.getMainFrameID(), sess.snapshotChildFrames())
	events, unsub := cdp.subscribe()
	quit := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case ev := <-events:
				h.handleEvent(ev)
			case <-quit:
				for {
					select {
					case ev := <-events:
						h.handleEvent(ev)
					default:
						return
					}
				}
			case <-cdp.closeCh:
				return
			}
		}
	}()
	return h, sync.OnceFunc(func() {
		close(quit)
		wg.Wait()
		unsub()
	})
}
