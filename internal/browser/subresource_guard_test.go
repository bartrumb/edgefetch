package browser

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
)

// scriptedCDPTransport answers each command as answer says: a result, an error, or nothing at all (a target that is not
// running yet answers some commands only later).
type scriptedCDPTransport struct {
	*filterTestCDPTransport
	answer func(q cdpRequest) (errMsg string, silent bool)
}

func (s *scriptedCDPTransport) writeFrame(ctx context.Context, payload []byte) error {
	if err := s.filterTestCDPTransport.writeFrame(ctx, payload); err != nil {
		return err
	}
	var q cdpRequest
	if json.Unmarshal(payload, &q) != nil || q.ID == 0 {
		return nil
	}
	reply := map[string]any{"id": q.ID, "result": map[string]any{}}
	if s.answer != nil {
		errMsg, silent := s.answer(q)
		if silent {
			return nil
		}
		if errMsg != "" {
			reply = map[string]any{"id": q.ID, "error": map[string]any{"code": -32601, "message": errMsg}}
		}
	}
	b, _ := json.Marshal(reply)
	s.mu.Lock()
	if !s.closed {
		s.inCh <- b
	}
	s.mu.Unlock()
	return nil
}

// robotsGuardedSession is a session as a plain render has it: robots.txt is checked, no tracker list is loaded and the
// caller sent no headers. blockTrackers is what the task asked for; without a list it changes nothing.
func robotsGuardedSession(t *testing.T, blockTrackers bool, answer func(cdpRequest) (string, bool)) (*retainedSession, *cdpConn, *filterTestCDPTransport) {
	t.Helper()
	base := newFilterTestCDPTransport()
	conn := newCDPConn(&scriptedCDPTransport{filterTestCDPTransport: base, answer: answer})
	t.Cleanup(func() { _ = conn.close() })
	r := NewRenderer("", func(*url.URL) error { return nil }, "EdgeFetch/1.0", 1, nil)
	r.CheckRobots = func(_ context.Context, rawURL string) error {
		if strings.Contains(rawURL, "/private") {
			return errors.New("robots.txt disallowed " + rawURL)
		}
		return nil
	}
	task := Task{BlockTrackers: &blockTrackers}
	sess := &retainedSession{
		renderer:          r,
		targetID:          "main-target",
		cdpSessionID:      "main-sid",
		mainFrameID:       "f-main",
		browserContextID:  "ctx-1",
		activeUserAgent:   "EdgeFetch/1.0",
		blockTrackersStep: r.wantsTrackerBlocking(task),
	}
	t.Cleanup(sess.stopFetch)
	r.mu.Lock()
	if r.activeByTarget == nil {
		r.activeByTarget = make(map[string]*retainedSession)
	}
	r.activeByTarget[sess.targetID] = sess
	r.mu.Unlock()
	if err := sess.ensureChallengeGuard(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	return sess, conn, base
}

func pausedRequestEvent(sessionID, requestID, resourceType, rawURL string) []byte {
	b, _ := json.Marshal(map[string]any{
		"sessionId": sessionID,
		"method":    "Fetch.requestPaused",
		"params": map[string]any{
			"requestId":    requestID,
			"frameId":      "f-main",
			"resourceType": resourceType,
			"request":      map[string]any{"url": rawURL, "method": "GET", "headers": map[string]any{}},
		},
	})
	return b
}

func attachedTarget(parentSID, childSID, targetID, targetType, browserContextID string) []byte {
	b, _ := json.Marshal(map[string]any{
		"sessionId": parentSID,
		"method":    "Target.attachedToTarget",
		"params": map[string]any{
			"sessionId":          childSID,
			"waitingForDebugger": true,
			"targetInfo":         map[string]any{"targetId": targetID, "type": targetType, "browserContextId": browserContextID},
		},
	})
	return b
}

// replyTo waits for the answer the guard gave to one paused request.
func replyTo(t *testing.T, tr *filterTestCDPTransport, sessionID, requestID string) string {
	t.Helper()
	return waitForWrittenFrame(t, tr, func(q cdpRequest) bool {
		b, _ := json.Marshal(q.Params)
		return q.SessionID == sessionID && (q.Method == "Fetch.failRequest" || q.Method == "Fetch.continueRequest") &&
			strings.Contains(string(b), `"`+requestID+`"`)
	}).Method
}

func methodsSentTo(tr *filterTestCDPTransport, sessionID string) []string {
	tr.mu.Lock()
	frames := append([]string(nil), tr.written...)
	tr.mu.Unlock()
	var methods []string
	for _, raw := range frames {
		var q cdpRequest
		if json.Unmarshal([]byte(raw), &q) == nil && q.SessionID == sessionID {
			methods = append(methods, q.Method)
		}
	}
	return methods
}

func indexOf(list []string, want string) int {
	for i, v := range list {
		if v == want {
			return i
		}
	}
	return -1
}

func TestRobotsGuardChecksSubresourcesWithoutTrackerBlocking(t *testing.T) {
	for _, blockTrackers := range []bool{true, false} {
		sess, _, tr := robotsGuardedSession(t, blockTrackers, nil)
		if sess.isFetchEnabled() || sess.blockTrackersStep {
			t.Fatalf("blockTrackers=%v: the session must have neither caller headers nor tracker blocking", blockTrackers)
		}
		for _, tc := range []struct{ id, kind, url, want string }{
			{"fetch-private", "Fetch", "https://shop.example/private-api", "Fetch.failRequest"},
			{"xhr-private", "XHR", "https://shop.example/private-xhr", "Fetch.failRequest"},
			{"img-private", "Image", "https://cdn.example/private-img.png", "Fetch.failRequest"},
			{"script-public", "Script", "https://shop.example/app.js", "Fetch.continueRequest"},
			{"data-url", "Image", "data:image/png;base64,AAAA", "Fetch.continueRequest"},
		} {
			tr.inCh <- pausedRequestEvent("main-sid", tc.id, tc.kind, tc.url)
			if got := replyTo(t, tr, "main-sid", tc.id); got != tc.want {
				t.Errorf("blockTrackers=%v %s %s: %s, want %s", blockTrackers, tc.kind, tc.url, got, tc.want)
			}
		}
	}
}

func TestRobotsGuardChecksSubresourcesAfterAnActionNavigates(t *testing.T) {
	base := newFilterTestCDPTransport()
	conn := newCDPConn(&scriptedCDPTransport{filterTestCDPTransport: base})
	defer func() { _ = conn.close() }()
	r := NewRenderer("", func(*url.URL) error { return nil }, "EdgeFetch/1.0", 1, nil)
	r.CheckRobots = func(_ context.Context, rawURL string) error {
		if strings.Contains(rawURL, "/private") {
			return errors.New("robots.txt disallowed")
		}
		return nil
	}
	sess := &retainedSession{renderer: r, targetID: "main-target", cdpSessionID: "main-sid", mainFrameID: "f-main"}
	defer sess.stopFetch()
	if err := sess.ensureActionDocumentRobotsGuard(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	sess.startEventObserver(conn)
	base.inCh <- pausedRequestEvent("main-sid", "after-click", "Fetch", "https://shop.example/private-api")
	if got := replyTo(t, base, "main-sid", "after-click"); got != "Fetch.failRequest" {
		t.Errorf("disallowed request after an action: %s", got)
	}
}

func TestRobotsGuardPausesFrameRequestsBeforeTheFrameRuns(t *testing.T) {
	for _, blockTrackers := range []bool{true, false} {
		_, _, tr := robotsGuardedSession(t, blockTrackers, nil)
		tr.inCh <- attachedTarget("main-sid", "frame-sid", "frame-1", "iframe", "ctx-1")
		waitForWrittenFrame(t, tr, func(q cdpRequest) bool {
			return q.SessionID == "frame-sid" && q.Method == "Runtime.runIfWaitingForDebugger"
		})
		sent := methodsSentTo(tr, "frame-sid")
		enable, resume := indexOf(sent, "Fetch.enable"), indexOf(sent, "Runtime.runIfWaitingForDebugger")
		if enable < 0 || enable > resume {
			t.Fatalf("blockTrackers=%v: frame got %v, want Fetch.enable before it runs", blockTrackers, sent)
		}
		tr.inCh <- pausedRequestEvent("frame-sid", "frame-img", "Image", "https://shop.example/private-img.png")
		if got := replyTo(t, tr, "frame-sid", "frame-img"); got != "Fetch.failRequest" {
			t.Errorf("blockTrackers=%v: disallowed request of a frame: %s", blockTrackers, got)
		}
	}
}

func TestRobotsGuardLeavesFrameStoppedWhenItsRequestsCannotBePaused(t *testing.T) {
	refused := make(chan struct{}, 1)
	_, _, tr := robotsGuardedSession(t, false, func(q cdpRequest) (string, bool) {
		if q.SessionID == "frame-sid" && q.Method == "Fetch.enable" {
			refused <- struct{}{}
			return "Fetch.enable failed", false
		}
		return "", false
	})
	tr.inCh <- attachedTarget("main-sid", "frame-sid", "frame-1", "iframe", "ctx-1")
	<-refused
	// A second frame is set up after the first: by the time it runs, the first has had its turn.
	tr.inCh <- attachedTarget("main-sid", "frame-2-sid", "frame-2", "iframe", "ctx-1")
	waitForWrittenFrame(t, tr, func(q cdpRequest) bool {
		return q.SessionID == "frame-2-sid" && q.Method == "Runtime.runIfWaitingForDebugger"
	})
	if sent := methodsSentTo(tr, "frame-sid"); indexOf(sent, "Runtime.runIfWaitingForDebugger") >= 0 {
		t.Errorf("frame ran with its requests unchecked: %v", sent)
	}
}

// A service worker that is held at its first statement answers Fetch and Target commands, but Network commands only
// once it runs.
func serviceWorkerHeldAtStart(q cdpRequest) (string, bool) {
	return "", strings.HasPrefix(q.SessionID, "sw-") && strings.HasPrefix(q.Method, "Network.")
}

func TestRobotsGuardPausesServiceAndSharedWorkerRequests(t *testing.T) {
	for _, blockTrackers := range []bool{true, false} {
		for _, kind := range []string{"service_worker", "shared_worker"} {
			_, _, tr := robotsGuardedSession(t, blockTrackers, serviceWorkerHeldAtStart)
			tr.inCh <- attachedTarget("main-sid", "sw-sid", "sw-1", kind, "ctx-1")
			waitForWrittenFrame(t, tr, func(q cdpRequest) bool {
				return q.SessionID == "sw-sid" && q.Method == "Runtime.runIfWaitingForDebugger"
			})
			sent := methodsSentTo(tr, "sw-sid")
			enable, resume := indexOf(sent, "Fetch.enable"), indexOf(sent, "Runtime.runIfWaitingForDebugger")
			if enable < 0 || enable > resume {
				t.Fatalf("blockTrackers=%v %s got %v, want Fetch.enable before it runs", blockTrackers, kind, sent)
			}
			if indexOf(sent, "Network.setUserAgentOverride") < 0 {
				t.Errorf("%s got no user agent: %v", kind, sent)
			}
			tr.inCh <- pausedRequestEvent("sw-sid", "sw-fetch", "Fetch", "https://shop.example/private-sw-fetch")
			if got := replyTo(t, tr, "sw-sid", "sw-fetch"); got != "Fetch.failRequest" {
				t.Errorf("blockTrackers=%v: disallowed request of a %s: %s", blockTrackers, kind, got)
			}
			tr.inCh <- pausedRequestEvent("sw-sid", "sw-ok", "Fetch", "https://shop.example/public.json")
			if got := replyTo(t, tr, "sw-sid", "sw-ok"); got != "Fetch.continueRequest" {
				t.Errorf("blockTrackers=%v: allowed request of a %s: %s", blockTrackers, kind, got)
			}
		}
	}
}

func TestRobotsGuardLeavesServiceWorkerStoppedWhenItsRequestsCannotBePaused(t *testing.T) {
	_, _, tr := robotsGuardedSession(t, false, func(q cdpRequest) (string, bool) {
		if q.SessionID == "sw-sid" && q.Method == "Fetch.enable" {
			return "'Fetch.enable' wasn't found", false
		}
		return "", false
	})
	tr.inCh <- attachedTarget("main-sid", "sw-sid", "sw-1", "service_worker", "ctx-1")
	// A dedicated worker has no Fetch domain either, but its requests are paused on its frame, so it runs.
	tr.inCh <- attachedTarget("main-sid", "worker-sid", "worker-1", "worker", "ctx-1")
	waitForWrittenFrame(t, tr, func(q cdpRequest) bool {
		return q.SessionID == "worker-sid" && q.Method == "Runtime.runIfWaitingForDebugger"
	})
	waitForWrittenFrame(t, tr, func(q cdpRequest) bool { return q.SessionID == "sw-sid" && q.Method == "Fetch.enable" })
	tr.inCh <- attachedTarget("main-sid", "last-sid", "worker-2", "worker", "ctx-1")
	waitForWrittenFrame(t, tr, func(q cdpRequest) bool {
		return q.SessionID == "last-sid" && q.Method == "Runtime.runIfWaitingForDebugger"
	})
	if sent := methodsSentTo(tr, "sw-sid"); indexOf(sent, "Runtime.runIfWaitingForDebugger") >= 0 {
		t.Errorf("service worker ran with its requests unchecked: %v", sent)
	}
}

func TestRobotsGuardStopsWorkersBeyondTheSessionTable(t *testing.T) {
	sess, _, tr := robotsGuardedSession(t, false, nil)
	for i := 0; i < 64; i++ {
		if !sess.noteWorkerAttached("t", "filler-"+string(rune('A'+i%26))+string(rune('a'+i/26))) {
			t.Fatalf("worker %d not tracked", i)
		}
	}
	tr.inCh <- attachedTarget("main-sid", "sw-over", "sw-65", "service_worker", "ctx-1")
	tr.inCh <- attachedTarget("main-sid", "frame-sid", "frame-1", "iframe", "ctx-1")
	waitForWrittenFrame(t, tr, func(q cdpRequest) bool {
		return q.SessionID == "frame-sid" && q.Method == "Runtime.runIfWaitingForDebugger"
	})
	if sent := methodsSentTo(tr, "sw-over"); indexOf(sent, "Runtime.runIfWaitingForDebugger") >= 0 {
		t.Errorf("untracked service worker ran: %v", sent)
	}
}

// Shared workers, and service workers whose scope does not cover the page, attach to the browser session only.
func TestBrowserGuardPausesWorkersThatAttachToTheBrowser(t *testing.T) {
	sess, conn, tr := robotsGuardedSession(t, false, serviceWorkerHeldAtStart)
	r := sess.renderer
	if err := r.enableBrowserDocumentGuardLocked(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	auto := waitForWrittenFrame(t, tr, func(q cdpRequest) bool { return q.SessionID == "" && q.Method == "Target.setAutoAttach" })
	if b, _ := json.Marshal(auto.Params); !strings.Contains(string(b), `"service_worker"`) || !strings.Contains(string(b), `"shared_worker"`) || !strings.Contains(string(b), `"waitForDebuggerOnStart":true`) {
		t.Fatalf("browser auto-attach: %s", b)
	}

	tr.inCh <- attachedTarget("", "sw-browser", "shared-1", "shared_worker", "ctx-1")
	waitForWrittenFrame(t, tr, func(q cdpRequest) bool {
		return q.SessionID == "sw-browser" && q.Method == "Runtime.runIfWaitingForDebugger"
	})
	sent := methodsSentTo(tr, "sw-browser")
	if enable := indexOf(sent, "Fetch.enable"); enable < 0 || enable > indexOf(sent, "Runtime.runIfWaitingForDebugger") {
		t.Fatalf("shared worker got %v, want Fetch.enable before it runs", sent)
	}
	tr.inCh <- pausedRequestEvent("sw-browser", "shared-fetch", "Fetch", "https://shop.example/private-shared")
	if got := replyTo(t, tr, "sw-browser", "shared-fetch"); got != "Fetch.failRequest" {
		t.Errorf("disallowed request of a shared worker: %s", got)
	}

	// A worker of a context that has no tab (the browser's own, for example) is not the guard's to check, but it must
	// not be left stopped.
	tr.inCh <- attachedTarget("", "sw-foreign", "ext-1", "service_worker", "ctx-other")
	waitForWrittenFrame(t, tr, func(q cdpRequest) bool {
		return q.SessionID == "sw-foreign" && q.Method == "Runtime.runIfWaitingForDebugger"
	})
	if sent := methodsSentTo(tr, "sw-foreign"); indexOf(sent, "Fetch.enable") >= 0 {
		t.Errorf("worker of another context got %v", sent)
	}

	tr.inCh <- []byte(`{"method":"Target.detachedFromTarget","params":{"sessionId":"sw-browser"}}`)
	tr.inCh <- attachedTarget("", "sw-sync", "ext-2", "service_worker", "ctx-other")
	waitForWrittenFrame(t, tr, func(q cdpRequest) bool {
		return q.SessionID == "sw-sync" && q.Method == "Runtime.runIfWaitingForDebugger"
	})
	if sess.isChildSession("sw-browser") {
		t.Error("detached worker session is still tracked")
	}
}

func TestCDPCallWithExpiredContextLeavesTheConnectionOpen(t *testing.T) {
	base := newFilterTestCDPTransport()
	conn := newCDPConn(&scriptedCDPTransport{filterTestCDPTransport: base})
	defer func() { _ = conn.close() }()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := conn.call(ctx, "sid", "Page.enable", nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("call with a cancelled context: %v", err)
	}
	if sent := methodsSentTo(base, "sid"); len(sent) != 0 {
		t.Errorf("command was written after its context ended: %v", sent)
	}
	if err := conn.call(context.Background(), "sid", "Page.enable", nil, nil); err != nil {
		t.Errorf("connection unusable afterwards: %v", err)
	}
}

// A caller that has already given up still has its tab and browser context closed.
func TestCloseTabRunsAfterTheCallerHasGivenUp(t *testing.T) {
	base := newFilterTestCDPTransport()
	conn := newCDPConn(&scriptedCDPTransport{filterTestCDPTransport: base})
	defer func() { _ = conn.close() }()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	closeTab(ctx, conn, "tab-1", "ctx-1")
	sent := methodsSentTo(base, "")
	if indexOf(sent, "Target.closeTarget") < 0 || indexOf(sent, "Target.disposeBrowserContext") < 0 {
		t.Errorf("commands sent for a cancelled caller: %v", sent)
	}
}

// A frame's request is checked whatever type Chromium gives it, also none.
func TestRobotsGuardChecksFrameRequestsThatNameNoType(t *testing.T) {
	_, _, tr := robotsGuardedSession(t, true, nil)
	tr.inCh <- attachedTarget("main-sid", "frame-sid", "frame-target", "iframe", "ctx-1")
	waitForWrittenFrame(t, tr, func(q cdpRequest) bool {
		return q.SessionID == "frame-sid" && q.Method == "Runtime.runIfWaitingForDebugger"
	})
	tr.inCh <- pausedRequestEvent("frame-sid", "untyped", "", "https://shop.example/private-api")
	if got := replyTo(t, tr, "frame-sid", "untyped"); got != "Fetch.failRequest" {
		t.Errorf("disallowed request with no type: %s", got)
	}
	tr.inCh <- pausedRequestEvent("frame-sid", "untyped-ok", "", "https://shop.example/assets/app.js")
	if got := replyTo(t, tr, "frame-sid", "untyped-ok"); got != "Fetch.continueRequest" {
		t.Errorf("allowed request with no type: %s", got)
	}
}
