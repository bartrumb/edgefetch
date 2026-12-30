package browser

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"
	"time"
)

type filterTestCDPTransport struct {
	mu      sync.Mutex
	inCh    chan []byte
	written []string
	closed  bool
}

func newFilterTestCDPTransport() *filterTestCDPTransport {
	return &filterTestCDPTransport{inCh: make(chan []byte, 4096)}
}

func (f *filterTestCDPTransport) readFrame() ([]byte, error) {
	b, ok := <-f.inCh
	if !ok {
		return nil, io.EOF
	}
	return b, nil
}

func (f *filterTestCDPTransport) writeFrame(_ context.Context, payload []byte) error {
	f.mu.Lock()
	f.written = append(f.written, string(payload))
	f.mu.Unlock()
	return nil
}

func (f *filterTestCDPTransport) close() error {
	f.mu.Lock()
	if !f.closed {
		f.closed = true
		close(f.inCh)
	}
	f.mu.Unlock()
	return nil
}

func TestCDPFilteredGuardNotStarvedByTabEvents(t *testing.T) {
	tr := newFilterTestCDPTransport()
	conn := newCDPConn(tr)
	defer func() { _ = conn.close() }()

	var overflowed bool
	guardCh, unsub := conn.subscribeFiltered(8, func(ev cdpEvent) bool {
		return ev.SessionID == "" && ev.Method == "Fetch.requestPaused"
	}, func() {
		overflowed = true
	})
	defer unsub()

	// Flood 500 tab-session Network events before sending one browser-level Fetch.requestPaused.
	for i := 0; i < 500; i++ {
		tr.inCh <- []byte(`{"sessionId":"tab-1","method":"Network.requestWillBeSent","params":{}}`)
	}
	tr.inCh <- []byte(`{"method":"Fetch.requestPaused","params":{"requestId":"r1"}}`)

	select {
	case ev := <-guardCh:
		if ev.Method != "Fetch.requestPaused" || ev.SessionID != "" {
			t.Fatalf("unexpected guard event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for browser-level Fetch.requestPaused")
	}
	if overflowed {
		t.Fatal("tab-session events must not overflow filtered browser guard channel")
	}
}

func TestOOPIFRequestPausedBlocksTrackersOnChildSession(t *testing.T) {
	tr := newFilterTestCDPTransport()
	conn := newCDPConn(tr)
	defer func() { _ = conn.close() }()

	r := NewRenderer("", nil, "EdgeFetch (bot@edgefetch.dev)", 1, nil)
	r.SetTrackerList("test-v1", []string{"tracker.example.com"})
	sess := &retainedSession{
		renderer:          r,
		cdpSessionID:      "main-sid",
		blockTrackersStep: true,
		stepTargetURL:     "https://publisher.example.org/article",
	}

	raw, _ := json.Marshal(map[string]any{
		"requestId":    "oopif-req-1",
		"resourceType": "Script",
		"request":      map[string]any{"url": "https://tracker.example.com/pixel.js"},
	})
	sess.handleOOPIFRequestPaused(conn, "child-oopif-sid", raw)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tr.mu.Lock()
		n := len(tr.written)
		var last string
		if n > 0 {
			last = tr.written[n-1]
		}
		tr.mu.Unlock()
		if n > 0 {
			var req cdpRequest
			if err := json.Unmarshal([]byte(last), &req); err != nil {
				t.Fatalf("unmarshal written frame: %v", err)
			}
			if req.SessionID != "child-oopif-sid" || req.Method != "Fetch.failRequest" {
				t.Fatalf("expected Fetch.failRequest on child-oopif-sid, got %+v", req)
			}
			sess.mu.Lock()
			blocked := sess.stepBlockedTrackers
			sess.mu.Unlock()
			if blocked != 1 {
				t.Fatalf("expected stepBlockedTrackers=1, got %d", blocked)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for OOPIF Fetch.failRequest")
}
