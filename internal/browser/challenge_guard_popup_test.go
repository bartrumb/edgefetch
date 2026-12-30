package browser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestEnableBrowserDocumentGuardFailsClosedOnCDPError(t *testing.T) {
	t.Parallel()
	for _, failMethod := range []string{"Target.setDiscoverTargets", "Fetch.enable"} {
		t.Run(failMethod, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer conn.CloseNow()
				for {
					_, msg, err := conn.Read(r.Context())
					if err != nil {
						return
					}
					var req struct {
						ID     int64  `json:"id"`
						Method string `json:"method"`
					}
					if json.Unmarshal(msg, &req) != nil {
						continue
					}
					var reply map[string]any
					if req.Method == failMethod {
						reply = map[string]any{
							"id":    req.ID,
							"error": map[string]any{"code": -32000, "message": "denied"},
						}
					} else {
						reply = map[string]any{"id": req.ID, "result": map[string]any{}}
					}
					b, _ := json.Marshal(reply)
					if err := conn.Write(r.Context(), websocket.MessageText, b); err != nil {
						return
					}
				}
			}))
			defer srv.Close()

			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
			r := NewRemoteRenderer(wsURL, func(*url.URL) error { return nil }, "EdgeFetch-Test/1.0")
			defer r.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			conn, err := r.ensureBrowser(ctx)
			if err == nil || conn != nil {
				t.Fatalf("expected ensureBrowser to fail closed when %s returns CDP error, got conn=%v err=%v", failMethod, conn, err)
			}
			r.mu.Lock()
			storedCDP := r.cdp
			r.mu.Unlock()
			if storedCDP != nil {
				t.Fatalf("expected r.cdp to remain nil after failed guard setup, got %v", storedCDP)
			}
		})
	}
}

func TestBrowserDocumentGuardBlocksNoopenerPopupInSessionContext(t *testing.T) {
	t.Parallel()
	var (
		mu      sync.Mutex
		closed  []string
		failed  []string
		allowed []string
		wsConn  *websocket.Conn
		wsCtx   context.Context
	)
	closedCh := make(chan string, 4)
	failedCh := make(chan string, 4)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		mu.Lock()
		wsConn = conn
		wsCtx = r.Context()
		mu.Unlock()
		defer conn.CloseNow()
		for {
			_, msg, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID     int64          `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if json.Unmarshal(msg, &req) != nil {
				continue
			}
			switch req.Method {
			case "Target.closeTarget":
				tid, _ := req.Params["targetId"].(string)
				mu.Lock()
				closed = append(closed, tid)
				mu.Unlock()
				closedCh <- tid
			case "Fetch.failRequest":
				rid, _ := req.Params["requestId"].(string)
				mu.Lock()
				failed = append(failed, rid)
				mu.Unlock()
				failedCh <- rid
			case "Fetch.continueRequest":
				rid, _ := req.Params["requestId"].(string)
				mu.Lock()
				allowed = append(allowed, rid)
				mu.Unlock()
			}
			b, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{}})
			mu.Lock()
			_ = conn.Write(r.Context(), websocket.MessageText, b)
			mu.Unlock()
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	r := NewRemoteRenderer(wsURL, func(*url.URL) error { return nil }, "EdgeFetch-Test/1.0")
	r.CheckRobots = func(_ context.Context, rawURL string) error {
		if strings.Contains(rawURL, "/blocked") {
			return errors.New("robots disallowed")
		}
		return nil
	}
	defer r.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := r.ensureBrowser(ctx); err != nil {
		t.Fatalf("ensureBrowser: %v", err)
	}

	sess := &retainedSession{
		id:               "s1",
		browserContextID: "bc-incog-1",
		targetID:         "tgt-main-1",
		renderer:         r,
	}
	r.mu.Lock()
	r.sessions[sess.id] = sess
	r.activeByTarget[sess.targetID] = sess
	r.mu.Unlock()

	sendEvent := func(method string, params map[string]any) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"method": method, "params": params})
		mu.Lock()
		defer mu.Unlock()
		if err := wsConn.Write(wsCtx, websocket.MessageText, b); err != nil {
			t.Fatalf("send %s: %v", method, err)
		}
	}

	// 1. Session's own target and unrelated context target with openerId="" must NOT be closed.
	sendEvent("Target.targetCreated", map[string]any{
		"targetInfo": map[string]any{
			"targetId":         "tgt-main-1",
			"type":             "page",
			"url":              "https://example.com/",
			"openerId":         "",
			"browserContextId": "bc-incog-1",
		},
	})
	sendEvent("Target.targetCreated", map[string]any{
		"targetInfo": map[string]any{
			"targetId":         "tgt-other-browser-tab",
			"type":             "page",
			"url":              "https://other.example.com/",
			"openerId":         "",
			"browserContextId": "bc-unrelated",
		},
	})

	// 2. rel="noopener" popup in the session's incognito browserContextId with openerId="" MUST be closed and blocked.
	sendEvent("Target.targetCreated", map[string]any{
		"targetInfo": map[string]any{
			"targetId":         "tgt-popup-noopener",
			"type":             "page",
			"url":              "about:blank",
			"openerId":         "",
			"browserContextId": "bc-incog-1",
		},
	})
	select {
	case tid := <-closedCh:
		if tid != "tgt-popup-noopener" {
			t.Fatalf("closed unexpected target %q, want tgt-popup-noopener", tid)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Target.closeTarget on rel=noopener popup")
	}

	// Subsequent paused request from that popup frame must fail and record robots error on opener session.
	sendEvent("Fetch.requestPaused", map[string]any{
		"requestId":    "req-popup-1",
		"frameId":      "tgt-popup-noopener",
		"resourceType": "Document",
		"request":      map[string]any{"url": "https://example.com/blocked"},
	})
	select {
	case rid := <-failedCh:
		if rid != "req-popup-1" {
			t.Fatalf("failed unexpected request %q, want req-popup-1", rid)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Fetch.failRequest on rel=noopener popup")
	}

	deadline := time.Now().Add(2 * time.Second)
	for sess.robotsBlockedError() == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := sess.robotsBlockedError(); err == nil || !strings.Contains(err.Error(), "robots disallowed") {
		t.Fatalf("expected robotsBlockedError to be propagated to session, got %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, tid := range closed {
		if tid == "tgt-main-1" || tid == "tgt-other-browser-tab" {
			t.Fatalf("guard must not close %q (closed=%v)", tid, closed)
		}
	}
	if len(allowed) != 0 {
		t.Fatalf("expected no continued requests, got %v", allowed)
	}
	_ = failed
}
