package browser

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestWriteChromiumProfilePreferencesDeniesDownloads(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := writeChromiumProfilePreferences(dir); err != nil {
		t.Fatalf("writeChromiumProfilePreferences: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "Default", "Preferences"))
	if err != nil {
		t.Fatalf("read Preferences: %v", err)
	}
	var prefs struct {
		Download struct {
			DownloadRestrictions int  `json:"download_restrictions"`
			PromptForDownload    bool `json:"prompt_for_download"`
		} `json:"download"`
		Net struct {
			NetworkPredictionOptions int `json:"network_prediction_options"`
		} `json:"net"`
	}
	if err := json.Unmarshal(raw, &prefs); err != nil {
		t.Fatalf("unmarshal Preferences: %v", err)
	}
	if prefs.Download.DownloadRestrictions != 3 {
		t.Fatalf("download_restrictions = %d, want 3", prefs.Download.DownloadRestrictions)
	}
	if !prefs.Download.PromptForDownload {
		t.Fatalf("prompt_for_download = false, want true")
	}
	if prefs.Net.NetworkPredictionOptions != 2 {
		t.Fatalf("network_prediction_options = %d, want 2", prefs.Net.NetworkPredictionOptions)
	}
}

func TestDownloadGuardMockCDP(t *testing.T) {
	t.Parallel()

	type callRecord struct {
		SessionID string
		Method    string
		Params    map[string]any
	}
	var (
		mu       sync.Mutex
		calls    []callRecord
		wsConnMu sync.Mutex
		activeWS *websocket.Conn
	)
	record := func(rec callRecord) {
		mu.Lock()
		calls = append(calls, rec)
		mu.Unlock()
	}
	waitForCall := func(pred func(callRecord) bool, label string) callRecord {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			for _, c := range calls {
				if pred(c) {
					mu.Unlock()
					return c
				}
			}
			mu.Unlock()
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for CDP call: %s", label)
		return callRecord{}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		wsConnMu.Lock()
		activeWS = conn
		wsConnMu.Unlock()

		send := func(v any) {
			b, _ := json.Marshal(v)
			wsConnMu.Lock()
			_ = conn.Write(r.Context(), websocket.MessageText, b)
			wsConnMu.Unlock()
		}

		for {
			_, raw, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID        int64          `json:"id"`
				SessionID string         `json:"sessionId"`
				Method    string         `json:"method"`
				Params    map[string]any `json:"params"`
			}
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			record(callRecord{SessionID: req.SessionID, Method: req.Method, Params: req.Params})
			res := map[string]any{}
			switch req.Method {
			case "Target.createBrowserContext":
				res["browserContextId"] = "ctx-dl-1"
			case "Target.createTarget":
				res["targetId"] = "tgt-dl-1"
			case "Target.attachToTarget":
				res["sessionId"] = "sess-dl-1"
			case "Page.getFrameTree":
				res["frameTree"] = map[string]any{"frame": map[string]any{"id": "main-dl-1"}}
			}
			send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": res})
		}
	}))
	defer srv.Close()

	wsURL := "ws://" + strings.TrimPrefix(srv.URL, "http://")
	r := NewRemoteRenderer(wsURL, func(*url.URL) error { return nil }, "EdgeFetch-Test/1.0")
	defer r.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cdp, err := r.ensureBrowser(ctx)
	if err != nil {
		t.Fatalf("ensureBrowser: %v", err)
	}

	rootDeny := waitForCall(func(c callRecord) bool {
		return c.SessionID == "" && c.Method == "Browser.setDownloadBehavior" &&
			c.Params["behavior"] == "deny" && c.Params["browserContextId"] == nil
	}, "root Browser.setDownloadBehavior deny")
	if evOn, _ := rootDeny.Params["eventsEnabled"].(bool); !evOn {
		t.Fatalf("expected eventsEnabled=true on root Browser.setDownloadBehavior, got %v", rootDeny.Params)
	}

	sess, err := r.openSession(ctx, cdp, Task{URL: "https://example.com/"})
	if err != nil {
		t.Fatalf("openSession: %v", err)
	}
	defer r.leaveSession(cdp, sess, true)

	waitForCall(func(c callRecord) bool {
		return c.SessionID == "" && c.Method == "Browser.setDownloadBehavior" &&
			c.Params["behavior"] == "deny" && c.Params["browserContextId"] == "ctx-dl-1"
	}, "context Browser.setDownloadBehavior deny")

	// Main-frame and child-frame attachment responses must be aborted with Fetch.failRequest.
	wsConnMu.Lock()
	ws := activeWS
	wsConnMu.Unlock()
	emit := func(v any) {
		b, _ := json.Marshal(v)
		wsConnMu.Lock()
		_ = ws.Write(ctx, websocket.MessageText, b)
		wsConnMu.Unlock()
	}

	emit(map[string]any{
		"sessionId": "sess-dl-1",
		"method":    "Fetch.requestPaused",
		"params": map[string]any{
			"requestId":          "req-attach-main",
			"frameId":            "main-dl-1",
			"resourceType":       "Document",
			"responseStatusCode": 200,
			"responseHeaders": []map[string]string{
				{"name": "Content-Disposition", "value": `ATTACHMENT; filename="report.pdf"`},
				{"name": "Content-Type", "value": "application/pdf"},
			},
			"request": map[string]any{"url": "https://example.com/report.pdf"},
		},
	})
	failMain := waitForCall(func(c callRecord) bool {
		return c.SessionID == "sess-dl-1" && c.Method == "Fetch.failRequest" &&
			c.Params["requestId"] == "req-attach-main"
	}, "Fetch.failRequest for attachment")
	if failMain.Params["errorReason"] != "Aborted" {
		t.Fatalf("errorReason = %v, want Aborted", failMain.Params["errorReason"])
	}
	sess.mu.Lock()
	mainTainted := sess.frameTainted["main-dl-1"]
	sess.mu.Unlock()
	if !mainTainted {
		t.Fatalf("expected main frame to be marked tainted after attachment response")
	}

	// OOPIF attachment responses must also be aborted.
	sess.mu.Lock()
	if sess.oopifSessions == nil {
		sess.oopifSessions = make(map[string]string)
	}
	sess.oopifSessions["oopif-tgt-1"] = "oopif-sid-1"
	sess.mu.Unlock()
	emit(map[string]any{
		"sessionId": "oopif-sid-1",
		"method":    "Fetch.requestPaused",
		"params": map[string]any{
			"requestId":          "req-attach-oopif",
			"frameId":            "oopif-frame-1",
			"resourceType":       "Document",
			"responseStatusCode": 200,
			"responseHeaders": []map[string]string{
				{"name": "content-disposition", "value": "attachment"},
			},
			"request": map[string]any{"url": "https://other.example.com/file.zip"},
		},
	})
	waitForCall(func(c callRecord) bool {
		return c.SessionID == "oopif-sid-1" && c.Method == "Fetch.failRequest" &&
			c.Params["requestId"] == "req-attach-oopif" && c.Params["errorReason"] == "Aborted"
	}, "OOPIF Fetch.failRequest for attachment")

	// Page.downloadWillBegin and Browser.downloadWillBegin must dispatch Browser.cancelDownload.
	emit(map[string]any{
		"sessionId": "sess-dl-1",
		"method":    "Page.downloadWillBegin",
		"params":    map[string]any{"frameId": "main-dl-1", "guid": "guid-page-1"},
	})
	waitForCall(func(c callRecord) bool {
		return c.SessionID == "" && c.Method == "Browser.cancelDownload" &&
			c.Params["guid"] == "guid-page-1" && c.Params["browserContextId"] == "ctx-dl-1"
	}, "Browser.cancelDownload for Page.downloadWillBegin")

	emit(map[string]any{
		"method": "Browser.downloadWillBegin",
		"params": map[string]any{
			"frameId":          "main-dl-1",
			"guid":             "guid-browser-1",
			"browserContextId": "ctx-dl-1",
		},
	})
	waitForCall(func(c callRecord) bool {
		return c.SessionID == "" && c.Method == "Browser.cancelDownload" &&
			c.Params["guid"] == "guid-browser-1" && c.Params["browserContextId"] == "ctx-dl-1"
	}, "Browser.cancelDownload for Browser.downloadWillBegin")

	// Normal HTML Document response must continue normally.
	emit(map[string]any{
		"sessionId": "sess-dl-1",
		"method":    "Fetch.requestPaused",
		"params": map[string]any{
			"requestId":          "req-html-ok",
			"frameId":            "main-dl-1",
			"resourceType":       "Document",
			"responseStatusCode": 200,
			"responseHeaders": []map[string]string{
				{"name": "Content-Type", "value": "text/html; charset=utf-8"},
			},
			"request": map[string]any{"url": "https://example.com/ok"},
		},
	})
	waitForCall(func(c callRecord) bool {
		return c.SessionID == "sess-dl-1" && c.Method == "Fetch.continueRequest" &&
			c.Params["requestId"] == "req-html-ok"
	}, "Fetch.continueRequest for normal HTML")
}

func TestLiveHeadlessRefusesDownloads(t *testing.T) {
	bin := FindChromeBinary()
	if bin == "" {
		t.Skip("no headless Chromium/Chrome/Edge binary installed; skipping live download check")
	}
	acquireLiveChromeSlot(t)

	var randBuf [4]byte
	_, _ = rand.Read(randBuf[:])
	tag := "ef-check-" + hex.EncodeToString(randBuf[:])
	frameName := tag + "-frame.txt"
	attachName := tag + "-attach.txt"
	blobName := tag + "-blob.txt"

	homeDir, _ := os.UserHomeDir()
	downloadsDir := ""
	if homeDir != "" {
		downloadsDir = filepath.Join(homeDir, "Downloads")
	}
	cleanupFiles := func() {
		if downloadsDir == "" {
			return
		}
		for _, name := range []string{frameName, attachName, blobName} {
			_ = os.Remove(filepath.Join(downloadsDir, name))
		}
	}
	cleanupFiles()
	defer cleanupFiles()

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/normal":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Normal Page</title></head><body><main><h1>Hello World</h1><p>Plain content rendered cleanly.</p></main></body></html>`))
		case "/dl-frame":
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, frameName))
			_, _ = w.Write([]byte("FRAME_PAYLOAD"))
		case "/dl-link":
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, attachName))
			_, _ = w.Write([]byte("ATTACH_PAYLOAD"))
		case "/downloads":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprintf(w, `<!doctype html><html><head><title>DL Page</title></head><body>
<main><h1>Downloads Check</h1></main>
<iframe src="/dl-frame"></iframe>
<a id="lk" href="/dl-link">link</a>
<script>
document.getElementById('lk').click();
const b = new Blob(['BLOB_PAYLOAD'], {type: 'text/plain'});
const a = document.createElement('a');
a.href = URL.createObjectURL(b);
a.download = %q;
document.body.appendChild(a);
a.click();
</script></body></html>`, blobName)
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

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// Normal page must still render identically.
	normRes, err := r.Execute(ctx, Task{URL: "https://example.com/normal", WaitForMs: 100})
	if err != nil {
		t.Fatalf("normal Execute failed: %v", err)
	}
	if !strings.Contains(normRes.HTML, "<h1>Hello World</h1>") || !strings.Contains(normRes.HTML, "Plain content rendered cleanly.") {
		t.Fatalf("unexpected normal HTML: %s", normRes.HTML)
	}

	// Render page triggering iframe attachment, clicked attachment, and clicked blob download.
	_, _ = r.Execute(ctx, Task{URL: "https://example.com/downloads", WaitForMs: 1200})

	// Capture temp profile dir before shutting down.
	r.mu.Lock()
	profileDir := r.userDataDir
	r.mu.Unlock()
	time.Sleep(500 * time.Millisecond)

	var found []string
	checkDir := func(dir string) {
		if dir == "" {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), tag) {
				found = append(found, filepath.Join(dir, e.Name()))
			}
		}
	}
	checkDir(downloadsDir)
	if profileDir != "" {
		checkDir(filepath.Join(profileDir, "Downloads"))
		checkDir(filepath.Join(profileDir, "Default", "Downloads"))
	}
	if len(found) > 0 {
		t.Fatalf("FOUND_DOWNLOAD_FILES=%d: %v", len(found), found)
	}
	t.Logf("FOUND_DOWNLOAD_FILES=0 normal_html_len=%d bin=%s", len(normRes.HTML), bin)
}
