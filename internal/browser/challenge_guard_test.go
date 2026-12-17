package browser

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// pausesRequests lets a mock browser honour the Fetch.enable patterns: it pauses requests only when a pattern asks for the
// request stage, since the challenge guard alone pauses Document responses.
func pausesRequests(params json.RawMessage) bool {
	var p struct {
		Patterns []struct {
			RequestStage string `json:"requestStage"`
		} `json:"patterns"`
	}
	_ = json.Unmarshal(params, &p)
	for _, pat := range p.Patterns {
		if pat.RequestStage != "Response" {
			return true
		}
	}
	return false
}

// A page that passes its own browser check must be refused before its script runs: the proof of work would otherwise
// finish during the render wait and the origin would hand the browser the real page.
func TestLiveChromiumNeverSolvesABrowserCheckPageIfInstalled(t *testing.T) {
	t.Parallel()
	bin := FindChromeBinary()
	if bin == "" {
		t.Skip("no headless Chromium/Chrome binary installed; skipping live challenge guard test")
	}
	acquireLiveChromeSlot(t)

	page, err := os.ReadFile("../classify/testdata/browser_check_meb_verify.html")
	if err != nil {
		t.Fatal(err)
	}
	var verifyPosts, thinHits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/__meb_verify":
			verifyPosts.Add(1)
			http.SetCookie(w, &http.Cookie{Name: "meb", Value: "1", Path: "/"})
			_, _ = w.Write([]byte(`<html><head><title>Real page</title></head><body><h1>Solved page</h1></body></html>`))
		case "/guarded":
			_, _ = w.Write(page)
		case "/start":
			_, _ = w.Write([]byte(`<html><head><title>Start</title></head><body><h1>Start</h1><a id="go" href="/guarded">Go</a></body></html>`))
		default:
			thinHits.Add(1)
			_, _ = w.Write([]byte(`<html><head><title>App</title></head><body><div id="root"></div><script>setTimeout(function () { document.getElementById("root").innerHTML = "<h1>Client rendered</h1>"; }, 150);</script></body></html>`))
		}
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()

	r := NewRenderer(bin, func(*url.URL) error { return nil }, "EdgeFetch-Guard-Live/1.0", 1, nil)
	enableNoSandboxOnRestrictedLinuxHost(r)
	r.extraFlags = []string{"--ignore-certificate-errors"}
	r.proxyDial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	wantChallenge := func(name string, out Output, err error) {
		t.Helper()
		if !errors.Is(err, ErrChallengeDetected) {
			t.Fatalf("%s: err=%v html=%q, want ErrChallengeDetected", name, err, out.HTML)
		}
		if out.Status != http.StatusOK || !strings.Contains(out.HTML, "/__meb_verify") || !strings.HasSuffix(out.FinalURL, "/guarded") {
			t.Fatalf("%s: unexpected challenge output status=%d finalURL=%q", name, out.Status, out.FinalURL)
		}
		if n := verifyPosts.Load(); n != 0 {
			t.Fatalf("%s: the browser solved the challenge (%d posts)", name, n)
		}
	}

	const origin = "https://guard-live.example.com"
	out, err := r.Execute(ctx, Task{URL: origin + "/guarded", WaitForMs: 1500})
	wantChallenge("navigate", out, err)
	out, err = r.Execute(ctx, Task{URL: origin + "/guarded", Headers: map[string]string{"X-Test": "1"}, WaitForMs: 1500})
	wantChallenge("navigate with headers", out, err)
	out, err = r.Execute(ctx, Task{URL: origin + "/start", Actions: []InteractAction{{Type: "click", Selector: "#go"}, {Type: "wait", WaitMs: 1500}}})
	wantChallenge("click", out, err)

	// A kept session ends with the challenge, so its tab cannot solve it between turns.
	first, err := r.Execute(ctx, Task{URL: origin + "/start", KeepSession: true})
	if err != nil || first.SessionID == "" {
		t.Fatalf("start session: %v", err)
	}
	out, err = r.Execute(ctx, Task{SessionID: first.SessionID, KeepSession: true, Actions: []InteractAction{{Type: "navigate", URL: origin + "/guarded"}}})
	wantChallenge("resumed navigate", out, err)
	r.mu.Lock()
	_, alive := r.sessions[first.SessionID]
	r.mu.Unlock()
	if alive {
		t.Fatal("the session stayed open after a challenge")
	}

	// A slow client-rendered page that is not a challenge still renders.
	out, err = r.Execute(ctx, Task{URL: origin + "/app", WaitForMs: 600})
	if err != nil || !strings.Contains(out.HTML, "Client rendered") || thinHits.Load() == 0 {
		t.Fatalf("thin page: err=%v html=%q", err, out.HTML)
	}
}
