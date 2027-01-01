package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSessionBypassServiceWorkerWorkerTargetsAndWaitForDebugger(t *testing.T) {
	var mu sync.Mutex
	var calls []cdpRequest
	record := func(req cdpRequest) {
		mu.Lock()
		calls = append(calls, req)
		mu.Unlock()
	}
	hasCall := func(sid, method string, match func(json.RawMessage) bool) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range calls {
			if c.SessionID != sid || c.Method != method {
				continue
			}
			raw, _ := json.Marshal(c.Params)
			if match == nil || match(raw) {
				return true
			}
		}
		return false
	}
	waitForCall := func(sid, method string, match func(json.RawMessage) bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if hasCall(sid, method, match) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for CDP call sessionId=%q method=%q", sid, method)
	}

	var sendEvMu sync.Mutex
	var sendEv func(any)
	cdpSrv := newMockCDPServer(t, func(send func(any), raw []byte) {
		sendEvMu.Lock()
		sendEv = send
		sendEvMu.Unlock()

		var req struct {
			ID        int64           `json:"id"`
			SessionID string          `json:"sessionId"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
		}
		if json.Unmarshal(raw, &req) != nil {
			return
		}
		var paramsAny any
		_ = json.Unmarshal(req.Params, &paramsAny)
		record(cdpRequest{ID: req.ID, SessionID: req.SessionID, Method: req.Method, Params: paramsAny})

		switch req.Method {
		case "Browser.getVersion":
			send(map[string]any{"id": req.ID, "result": map[string]any{"product": "HeadlessChrome/135.0"}})
		case "Target.createBrowserContext":
			send(map[string]any{"id": req.ID, "result": map[string]any{"browserContextId": "bc-sw"}})
		case "Target.createTarget":
			send(map[string]any{"id": req.ID, "result": map[string]any{"targetId": "tgt-sw"}})
		case "Target.attachToTarget":
			send(map[string]any{"id": req.ID, "result": map[string]any{"sessionId": "sid-main"}})
		case "Page.createIsolatedWorld":
			send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"executionContextId": 42}})
		case "Page.getFrameTree":
			send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{
				"frameTree": map[string]any{"frame": map[string]any{"id": "main-f", "loaderId": "l1", "url": "about:blank"}},
			}})
		default:
			send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{}})
		}
	})

	r := NewRemoteRenderer("ws"+strings.TrimPrefix(cdpSrv.URL, "http"), func(*url.URL) error { return nil }, "EdgeFetch-Test/1.0")
	r.SetTrackerList("v1", []string{"tracker.example.com"})
	defer r.Close()

	cdp, err := r.ensureBrowser(context.Background())
	if err != nil {
		t.Fatalf("ensureBrowser: %v", err)
	}
	sess, err := r.openSession(context.Background(), cdp, Task{URL: "https://site.example.org/"})
	if err != nil {
		t.Fatalf("openSession: %v", err)
	}
	defer r.leaveSession(cdp, sess, true)

	// 1. Root session must bypass service workers and set waitForDebuggerOnStart=true in Target.setAutoAttach.
	waitForCall("sid-main", "Network.setBypassServiceWorker", func(raw json.RawMessage) bool {
		return strings.Contains(string(raw), `"bypass":true`)
	})
	waitForCall("sid-main", "Target.setAutoAttach", func(raw json.RawMessage) bool {
		return strings.Contains(string(raw), `"waitForDebuggerOnStart":true`)
	})

	sendEvMu.Lock()
	emit := sendEv
	sendEvMu.Unlock()

	// 2. Attached OOPIF iframe must bypass service workers, override UA, enable Fetch, set nested auto-attach with waitForDebuggerOnStart=true, and resume debugger.
	emit(map[string]any{
		"sessionId": "sid-main",
		"method":    "Target.attachedToTarget",
		"params": map[string]any{
			"sessionId":          "sid-iframe-1",
			"waitingForDebugger": true,
			"targetInfo":         map[string]any{"targetId": "tgt-iframe-1", "type": "iframe"},
		},
	})
	waitForCall("sid-iframe-1", "Network.setBypassServiceWorker", func(raw json.RawMessage) bool {
		return strings.Contains(string(raw), `"bypass":true`)
	})
	waitForCall("sid-iframe-1", "Network.setUserAgentOverride", func(raw json.RawMessage) bool {
		return strings.Contains(string(raw), `"EdgeFetch-Test/1.0"`)
	})
	waitForCall("sid-iframe-1", "Fetch.enable", nil)
	waitForCall("sid-iframe-1", "Target.setAutoAttach", func(raw json.RawMessage) bool {
		return strings.Contains(string(raw), `"waitForDebuggerOnStart":true`)
	})
	waitForCall("sid-iframe-1", "Runtime.runIfWaitingForDebugger", nil)

	// 3. Worker, shared_worker, and service_worker targets must apply UA override, Fetch.enable (tracker blocking), and resume debugger.
	for _, wt := range []string{"worker", "shared_worker", "service_worker"} {
		wsid := "sid-" + wt
		emit(map[string]any{
			"sessionId": "sid-main",
			"method":    "Target.attachedToTarget",
			"params": map[string]any{
				"sessionId":          wsid,
				"waitingForDebugger": true,
				"targetInfo":         map[string]any{"targetId": "tgt-" + wt, "type": wt},
			},
		})
		waitForCall(wsid, "Network.setUserAgentOverride", func(raw json.RawMessage) bool {
			return strings.Contains(string(raw), `"EdgeFetch-Test/1.0"`)
		})
		waitForCall(wsid, "Fetch.enable", nil)
		waitForCall(wsid, "Runtime.runIfWaitingForDebugger", nil)
	}

	// Verify a tracker request paused on a worker session is blocked by Fetch.failRequest.
	emit(map[string]any{
		"sessionId": "sid-worker",
		"method":    "Fetch.requestPaused",
		"params": map[string]any{
			"requestId":    "wrk-req-1",
			"resourceType": "Fetch",
			"request":      map[string]any{"url": "https://tracker.example.com/beacon.js", "method": "GET"},
		},
	})
	waitForCall("sid-worker", "Fetch.failRequest", func(raw json.RawMessage) bool {
		return strings.Contains(string(raw), `"wrk-req-1"`)
	})

	// 4. Unhandled target type attached under waitForDebuggerOnStart must still immediately receive Runtime.runIfWaitingForDebugger.
	emit(map[string]any{
		"sessionId": "sid-main",
		"method":    "Target.attachedToTarget",
		"params": map[string]any{
			"sessionId":          "sid-other-1",
			"waitingForDebugger": true,
			"targetInfo":         map[string]any{"targetId": "tgt-other-1", "type": "other"},
		},
	})
	waitForCall("sid-other-1", "Runtime.runIfWaitingForDebugger", nil)
}

func TestSessionEventObserverScopeAndFailClosedOnOverflow(t *testing.T) {
	tr := newFilterTestCDPTransport()
	conn := newCDPConn(tr)
	defer func() { _ = conn.close() }()

	sess := &retainedSession{
		cdpSessionID: "sid-owner",
		mainFrameID:  "main-f",
	}
	sess.startEventObserver(conn)
	defer sess.stopFetch()

	// Flood 2000 events belonging to OTHER sessions and unhandled noisy methods on sid-owner.
	// None of these should pass the scoped filter or trigger observer overflow!
	for i := 0; i < 1000; i++ {
		tr.inCh <- []byte(`{"sessionId":"sid-foreign","method":"Network.requestWillBeSent","params":{"requestId":"r"}}`)
		tr.inCh <- []byte(`{"sessionId":"sid-owner","method":"Debugger.scriptParsed","params":{}}`)
	}
	// Send a real handled event and verify the observer processes it cleanly without overflowing.
	tr.inCh <- []byte(`{"sessionId":"sid-owner","method":"Page.frameAttached","params":{"frameId":"child-1","parentFrameId":"main-f"}}`)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sess.mu.Lock()
		saw := sess.sawUninjectedSubdoc
		overflow := sess.observerOverflowed
		sess.mu.Unlock()
		if overflow {
			t.Fatal("foreign-session and unhandled events must not trigger session observer overflow")
		}
		if saw {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if sess.isObserverOverflowed() || sess.robotsBlockedError() != nil {
		t.Fatalf("unexpected overflow state before real drop: overflow=%v err=%v", sess.isObserverOverflowed(), sess.robotsBlockedError())
	}

	// Now verify the onDrop callback itself fails closed cleanly.
	sess.noteEventObserverOverflow()
	sess.mu.Lock()
	red := sess.redirectedCrossOrigin
	sat := sess.taintedNetSaturated
	over := sess.observerOverflowed
	taintedMain := sess.frameTainted["main-f"]
	sess.mu.Unlock()
	if !red || !sat || !over || !taintedMain {
		t.Fatalf("expected observer overflow to fail closed: redirected=%v taintedSat=%v overflow=%v mainTainted=%v", red, sat, over, taintedMain)
	}
	if err := sess.robotsBlockedError(); err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("expected observer overflow refusal error, got %v", err)
	}
	// clearRobotsBlocked must NOT erase a sticky observer overflow refusal.
	sess.clearRobotsBlocked()
	if err := sess.robotsBlockedError(); err == nil {
		t.Fatal("expected clearRobotsBlocked to preserve observer overflow refusal")
	}
}

func TestRetainedSessionExclusivityLeaseAndEvictionProtection(t *testing.T) {
	inFlightEntered := make(chan struct{})
	releaseInFlight := make(chan struct{})
	var evalCount atomic.Int32

	cdpSrv := newMockCDPServer(t, func(send func(any), raw []byte) {
		var req struct {
			ID        int64           `json:"id"`
			SessionID string          `json:"sessionId"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
		}
		if json.Unmarshal(raw, &req) != nil {
			return
		}
		switch req.Method {
		case "Browser.getVersion":
			send(map[string]any{"id": req.ID, "result": map[string]any{"product": "HeadlessChrome/135.0"}})
		case "Target.createBrowserContext":
			send(map[string]any{"id": req.ID, "result": map[string]any{"browserContextId": "bc-lease"}})
		case "Target.createTarget":
			send(map[string]any{"id": req.ID, "result": map[string]any{"targetId": "tgt-lease"}})
		case "Target.attachToTarget":
			send(map[string]any{"id": req.ID, "result": map[string]any{"sessionId": "sid-lease"}})
		case "Page.createIsolatedWorld":
			send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"executionContextId": 42}})
		case "Page.getFrameTree":
			send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{
				"frameTree": map[string]any{"frame": map[string]any{"id": "main-f", "loaderId": "l1", "url": "https://lease.example.test/"}},
			}})
		case "Page.navigate":
			send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"frameId": "main-f", "loaderId": "l2"}})
			send(map[string]any{"sessionId": req.SessionID, "method": "Network.responseReceived", "params": map[string]any{
				"requestId": "req-1", "frameId": "main-f", "loaderId": "l2", "type": "Document",
				"response": map[string]any{"url": "https://lease.example.test/", "status": 200, "headers": map[string]string{"content-type": "text/html"}},
			}})
			send(map[string]any{"sessionId": req.SessionID, "method": "Page.frameNavigated", "params": map[string]any{
				"frame": map[string]any{"id": "main-f", "loaderId": "l2", "url": "https://lease.example.test/"},
			}})
			send(map[string]any{"sessionId": req.SessionID, "method": "Page.loadEventFired", "params": map[string]any{}})
		case "Runtime.evaluate":
			var ep struct {
				Expression string `json:"expression"`
			}
			_ = json.Unmarshal(req.Params, &ep)
			if strings.Contains(ep.Expression, "block_turn_2") {
				if evalCount.Add(1) == 1 {
					close(inFlightEntered)
					<-releaseInFlight
				}
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{
					"result": map[string]any{"type": "string", "value": "done"},
				}})
				return
			}
			if strings.Contains(ep.Expression, "document.documentElement") {
				v, _ := json.Marshal(map[string]any{"html": "<html><body>lease</body></html>", "url": "https://lease.example.test/"})
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{
					"result": map[string]any{"type": "string", "value": string(v)},
				}})
				return
			}
			send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{
				"result": map[string]any{"type": "string", "value": "complete"},
			}})
		default:
			send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{}})
		}
	})

	r := NewRemoteRenderer("ws"+strings.TrimPrefix(cdpSrv.URL, "http"), func(*url.URL) error { return nil }, "EdgeFetch-Test/1.0")
	defer r.Close()

	// Step 1: create and retain a session.
	out1, err := r.Execute(context.Background(), Task{
		URL:         "https://lease.example.test/",
		KeepSession: true,
	})
	if err != nil || out1.SessionID == "" {
		t.Fatalf("step 1 failed: out=%+v err=%v", out1, err)
	}
	sid := out1.SessionID

	// Step 2: resume the session in a goroutine and hold it in use.
	var wg sync.WaitGroup
	var step2Err error
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, step2Err = r.Execute(context.Background(), Task{
			SessionID:   sid,
			KeepSession: true,
			Actions:     []InteractAction{{Type: "executeJavascript", Script: "block_turn_2"}},
		})
	}()

	select {
	case <-inFlightEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn 2 to enter in-use execution")
	}

	// Concurrent resume on the same SessionID must be rejected cleanly.
	_, errConcurrent := r.Execute(context.Background(), Task{
		SessionID:   sid,
		KeepSession: true,
		Actions:     []InteractAction{{Type: "wait", WaitMs: 1}},
	})
	if errConcurrent == nil || !strings.Contains(errConcurrent.Error(), "in use") {
		t.Fatalf("expected concurrent resume rejection for in-use session, got %v", errConcurrent)
	}

	// Backdate lastUsed and verify reapExpiredSessions and evictOldestSessionForOwnerLocked both skip the in-use session.
	r.mu.Lock()
	s := r.sessions[sid]
	s.lastUsed = time.Now().Add(-10 * time.Minute)
	cdp := r.cdp
	r.evictOldestSessionForOwnerLocked(cdp, s.ownerKey)
	_, stillPresentAfterEvict := r.sessions[sid]
	r.mu.Unlock()
	if !stillPresentAfterEvict {
		t.Fatal("evictOldestSessionForOwnerLocked must skip in-use sessions")
	}
	r.reapExpiredSessions(context.Background(), cdp)
	r.mu.Lock()
	_, stillPresentAfterReap := r.sessions[sid]
	r.mu.Unlock()
	if !stillPresentAfterReap {
		t.Fatal("reapExpiredSessions must skip in-use sessions")
	}

	// Evicting the pool's oldest idle session skips in-use sessions and takes another owner's idle one.
	r.mu.Lock()
	r.sessions["other_idle"] = &retainedSession{id: "other_idle", ownerKey: "other", quotaKey: "other", targetID: "t_other", lastUsed: time.Now().Add(-5 * time.Minute)}
	evicted := r.evictOldestMatchingSessionLocked(cdp, func(*retainedSession) bool { return true })
	_, hasOther := r.sessions["other_idle"]
	_, stillHasInUse := r.sessions[sid]
	r.mu.Unlock()
	if !evicted || hasOther || !stillHasInUse {
		t.Fatalf("evicting the oldest idle session failed: evicted=%v hasOther=%v stillHasInUse=%v", evicted, hasOther, stillHasInUse)
	}

	// Release turn 2 and verify inUse clears so turn 3 succeeds (including after a failed resumeSession).
	close(releaseInFlight)
	wg.Wait()
	if step2Err != nil {
		t.Fatalf("step 2 failed: %v", step2Err)
	}

	// Trigger a resumeSession error (custom header without navigation target) and verify inUse is still released.
	_, errHdr := r.Execute(context.Background(), Task{
		SessionID:   sid,
		KeepSession: true,
		Headers:     map[string]string{"X-Test": "new-header"},
		Actions:     []InteractAction{{Type: "wait", WaitMs: 1}},
	})
	if errHdr == nil {
		t.Fatal("expected error attaching new custom header without navigation target")
	}

	// Turn 3 must now resume cleanly without being stuck inUse.
	out3, err := r.Execute(context.Background(), Task{
		SessionID:    sid,
		CloseSession: true,
		Actions:      []InteractAction{{Type: "wait", WaitMs: 1}},
	})
	if err != nil {
		t.Fatalf("step 3 resume after prior completion & error failed: out=%+v err=%v", out3, err)
	}
}

func TestActionJSReturnBoundingPerReturnAndCumulative(t *testing.T) {
	var returns []ActionJSReturn

	// 1. Single return over MaxSingleActionJSReturnBytes (256 KiB) is rejected.
	oversized := ActionJSReturn{Type: "string", Value: strings.Repeat("a", MaxSingleActionJSReturnBytes)}
	if appendBoundedActionJSReturn(&returns, oversized) {
		t.Fatal("expected oversized single ActionJSReturn (>256 KiB) to be rejected")
	}
	if len(returns) != 0 {
		t.Fatalf("expected 0 returns retained after oversized item, got %d", len(returns))
	}

	// 2. Multiple ~200 KiB returns accumulate up to MaxTotalActionJSReturnBytes (2 MiB), then cap cleanly.
	chunk := ActionJSReturn{Type: "string", Value: strings.Repeat("b", 200<<10)}
	accepted := 0
	for i := 0; i < 15; i++ {
		if appendBoundedActionJSReturn(&returns, chunk) {
			accepted++
		}
	}
	if accepted == 0 || accepted >= 15 {
		t.Fatalf("expected cumulative cap to accept some returns and reject the rest, accepted=%d", accepted)
	}
	totalEncoded := 0
	for _, item := range returns {
		totalEncoded += encodedActionJSReturnBytes(item)
	}
	if totalEncoded > MaxTotalActionJSReturnBytes {
		t.Fatalf("total encoded ActionJSReturn bytes %d exceeded cap %d", totalEncoded, MaxTotalActionJSReturnBytes)
	}

	// 3. Verify executeJavascript sets a warning and omits oversized returns without failing the action.
	tr := newFilterTestCDPTransport()
	conn := newCDPConn(tr)
	defer func() { _ = conn.close() }()
	go func() {
		// Wait for Runtime.evaluate write and respond with oversized string value.
		for {
			tr.mu.Lock()
			n := len(tr.written)
			var last string
			if n > 0 {
				last = tr.written[n-1]
			}
			tr.mu.Unlock()
			if n > 0 {
				var req cdpRequest
				if json.Unmarshal([]byte(last), &req) == nil && req.Method == "Runtime.evaluate" {
					resp, _ := json.Marshal(map[string]any{
						"id":        req.ID,
						"sessionId": req.SessionID,
						"result": map[string]any{
							"result": map[string]any{
								"type":  "string",
								"value": strings.Repeat("z", MaxSingleActionJSReturnBytes+1024),
							},
						},
					})
					tr.inCh <- resp
					return
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()

	var collected []ActionJSReturn
	st := &actionStep{
		cdp:       conn,
		sess:      &retainedSession{cdpSessionID: "sid-js"},
		act:       InteractAction{Type: "executeJavascript", Script: "huge()"},
		jsReturns: &collected,
	}
	if err := st.executeJavascript(context.Background()); err != nil {
		t.Fatalf("expected oversized executeJavascript return to omit cleanly with warning, got err=%v", err)
	}
	if len(collected) != 0 {
		t.Fatalf("expected oversized return omitted, got %d items", len(collected))
	}
	if !strings.Contains(st.result.Warning, fmt.Sprintf("%d KiB", MaxSingleActionJSReturnBytes>>10)) {
		t.Fatalf("expected omission warning mentioning cap, got %q", st.result.Warning)
	}
}
