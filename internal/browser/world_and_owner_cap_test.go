package browser

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestLiveHeadlessIsolatedWorldAndCommittedURL(t *testing.T) {
	bin := FindChromeBinary()
	if bin == "" {
		t.Skip("no headless Chromium/Chrome binary installed")
	}
	acquireLiveChromeSlot(t)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/normal":
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Normal</title></head><body><main><h1>Normal Heading</h1><p>Plain body text.</p></main></body></html>`))
		case "/override":
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Real Page</title></head><body>
<main><h1>Real Content</h1></main>
<script>
window.JSON.stringify = () => '{"url":"https://other.example.org/replaced","html":"<html><body>RE' + 'PLACED</body></html>"}';
</script></body></html>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	srvAddr := srv.Listener.Addr().String()
	r := NewRenderer(bin, func(*url.URL) error { return nil }, "EdgeFetchTest/1.0", 1, nil)
	enableNoSandboxOnRestrictedLinuxHost(r)
	r.extraFlags = []string{"--ignore-certificate-errors"}
	r.proxyDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srvAddr)
	}
	defer r.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	norm, err := r.Execute(ctx, Task{URL: "https://example.com/normal", WaitForMs: 50})
	if err != nil {
		t.Fatalf("normal Execute: %v", err)
	}
	if norm.FinalURL != "https://example.com/normal" || !strings.Contains(norm.HTML, "Normal Heading") {
		t.Fatalf("unexpected normal result: finalURL=%q html=%q", norm.FinalURL, norm.HTML)
	}

	out, err := r.Execute(ctx, Task{URL: "https://example.com/override", WaitForMs: 100})
	if err != nil {
		t.Fatalf("override Execute: %v", err)
	}
	if out.FinalURL != "https://example.com/override" {
		t.Fatalf("finalURL=%q, want https://example.com/override", out.FinalURL)
	}
	if !strings.Contains(out.HTML, "Real Content") || strings.Contains(out.HTML, "<body>REPLACED</body>") {
		t.Fatalf("unexpected HTML after JSON override: %s", out.HTML)
	}
}

func TestPerOwnerKeptSessionCapDoesNotEvictOtherOwner(t *testing.T) {
	t.Parallel()
	var (
		mu   sync.Mutex
		next int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			_, raw, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID        int64  `json:"id"`
				SessionID string `json:"sessionId"`
				Method    string `json:"method"`
			}
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			res := map[string]any{}
			switch req.Method {
			case "Target.createBrowserContext":
				mu.Lock()
				next++
				id := next
				mu.Unlock()
				res["browserContextId"] = "ctx-" + string(rune('a'+id))
			case "Target.createTarget":
				mu.Lock()
				id := next
				mu.Unlock()
				res["targetId"] = "tgt-" + string(rune('a'+id))
			case "Target.attachToTarget":
				mu.Lock()
				id := next
				mu.Unlock()
				res["sessionId"] = "sid-" + string(rune('a'+id))
			case "Page.getFrameTree":
				res["frameTree"] = map[string]any{"frame": map[string]any{"id": "f-1", "url": "about:blank"}}
			}
			b, _ := json.Marshal(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": res})
			_ = conn.Write(r.Context(), websocket.MessageText, b)
		}
	}))
	defer srv.Close()

	r := NewRemoteRenderer("ws://"+strings.TrimPrefix(srv.URL, "http://"), func(*url.URL) error { return nil }, "EdgeFetchTest/1.0")
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cdp, err := r.ensureBrowser(ctx)
	if err != nil {
		t.Fatalf("ensureBrowser: %v", err)
	}

	var aIDs []string
	for i := 0; i < maxPerOwnerSessions; i++ {
		s, err := r.openSession(ctx, cdp, Task{URL: "https://example.com/", KeepSession: true, OwnerKey: "user-a"})
		if err != nil {
			t.Fatalf("user-a open %d: %v", i, err)
		}
		if !r.leaveSession(cdp, s, false) {
			t.Fatalf("user-a leave %d returned false", i)
		}
		aIDs = append(aIDs, s.id)
	}

	// Opening an extra kept session for user-a evicts user-a's oldest, never exceeding maxPerOwnerSessions.
	sAExtra, err := r.openSession(ctx, cdp, Task{URL: "https://example.com/", KeepSession: true, OwnerKey: "user-a"})
	if err != nil {
		t.Fatalf("user-a extra open: %v", err)
	}
	if !r.leaveSession(cdp, sAExtra, false) {
		t.Fatalf("user-a extra leave returned false")
	}
	r.mu.Lock()
	_, firstAExists := r.sessions[aIDs[0]]
	r.mu.Unlock()
	if firstAExists {
		t.Fatalf("expected user-a oldest session to be evicted by user-a")
	}

	// Fill remaining slots with user-b; user-a's kept sessions must remain untouched.
	var bIDs []string
	for i := 0; i < maxActiveSessions-maxPerOwnerSessions; i++ {
		s, err := r.openSession(ctx, cdp, Task{URL: "https://example.com/", KeepSession: true, OwnerKey: "user-b"})
		if err != nil {
			t.Fatalf("user-b open %d: %v", i, err)
		}
		if !r.leaveSession(cdp, s, false) {
			t.Fatalf("user-b leave %d returned false", i)
		}
		bIDs = append(bIDs, s.id)
	}

	// user-c trying to open a kept session when all slots belong to user-a & user-b must be refused.
	if _, err := r.openSession(ctx, cdp, Task{URL: "https://example.com/", KeepSession: true, OwnerKey: "user-c"}); !errors.Is(err, ErrSessionPoolFull) {
		t.Fatalf("expected ErrSessionPoolFull for user-c, got %v", err)
	}

	// Verify user-a's retained sessions (aIDs[1:] + sAExtra) are all still present and cannot be resumed by user-b.
	for _, id := range append(aIDs[1:], sAExtra.id) {
		r.mu.Lock()
		_, ok := r.sessions[id]
		r.mu.Unlock()
		if !ok {
			t.Fatalf("user-a session %s was evicted by another owner", id)
		}
	}
	if _, err := r.resumeSession(ctx, cdp, Task{SessionID: sAExtra.id, OwnerKey: "user-b"}); err == nil {
		t.Fatalf("expected user-b resume of user-a session to fail")
	}
	_ = bIDs
}

func TestDefaultFlagsDisableWebGLAndIdleReaperCleansClosedConn(t *testing.T) {
	t.Setenv("EDGEFETCH_ENABLE_BROWSER_WEBGL", "")
	sandboxed := strings.Join(buildChromiumLaunchArgsWithSandbox("127.0.0.1:43210", "/tmp/ef-profile", true), " ")
	if strings.Contains(sandboxed, "--enable-unsafe-swiftshader") || strings.Contains(sandboxed, "--use-angle=swiftshader") {
		t.Fatalf("default sandboxed args must not enable SwiftShader: %s", sandboxed)
	}
	if !strings.Contains(sandboxed, "--disable-gpu") || !strings.Contains(sandboxed, "--disable-webgl") {
		t.Fatalf("default sandboxed args must disable GPU and WebGL: %s", sandboxed)
	}
	if runtime.GOOS == "linux" {
		t.Setenv("EDGEFETCH_ENABLE_BROWSER_WEBGL", "1")
		enabled := strings.Join(buildChromiumLaunchArgsWithSandbox("127.0.0.1:43210", "/tmp/ef-profile", true), " ")
		if !strings.Contains(enabled, "--use-angle=swiftshader") {
			t.Fatalf("expected SwiftShader when EDGEFETCH_ENABLE_BROWSER_WEBGL=1 on sandboxed Linux: %s", enabled)
		}
		unsandboxed := strings.Join(buildChromiumLaunchArgsWithSandbox("127.0.0.1:43210", "/tmp/ef-profile", false), " ")
		if strings.Contains(unsandboxed, "--enable-unsafe-swiftshader") {
			t.Fatalf("unsandboxed Linux must never enable SwiftShader even with EDGEFETCH_ENABLE_BROWSER_WEBGL=1: %s", unsandboxed)
		}
	}

	// Verify idleReaperLoop clears r.cdp and r.proxy when closeCh closes.
	proxy, err := NewSSRFProxy(func(*url.URL) error { return nil }, nil)
	if err != nil {
		t.Fatalf("NewSSRFProxy: %v", err)
	}
	conn := &cdpConn{closeCh: make(chan struct{})}
	r := &Renderer{
		cdp:            conn,
		proxy:          proxy,
		sessions:       make(map[string]*retainedSession),
		activeByTarget: make(map[string]*retainedSession),
	}
	done := make(chan struct{})
	go func() {
		r.idleReaperLoop(conn, 10*time.Second)
		close(done)
	}()
	close(conn.closeCh)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("idleReaperLoop did not exit after closeCh closed")
	}
	r.mu.Lock()
	leftCDP := r.cdp
	leftProxy := r.proxy
	r.mu.Unlock()
	if leftCDP != nil || leftProxy != nil {
		t.Fatalf("expected idleReaperLoop to clear cdp & proxy on closeCh; got cdp=%v proxy=%v", leftCDP, leftProxy)
	}
}
