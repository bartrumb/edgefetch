package browser

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// TestLiveChromeObserveRefsAndTrustedClicks drives a real headless Chromium through observe / ref actions / trusted
// clicks. It is skipped unless EDGEFETCH_TEST_CHROME names a Chromium binary, so CI is unaffected. The page is served
// over TLS and reached through the renderer's own SSRF CONNECT proxy via the proxyDial test hook (production SSRF
// policy is untouched).
func TestLiveChromeObserveRefsAndTrustedClicks(t *testing.T) {
	bin := strings.TrimSpace(os.Getenv("EDGEFETCH_TEST_CHROME"))
	if bin == "" {
		t.Skip("EDGEFETCH_TEST_CHROME not set; skipping live observe/ref/trusted-click test")
	}
	acquireLiveChromeSlot(t)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/start":
			_, _ = w.Write([]byte(`<!doctype html><html><head><style>
body { margin: 0; font: 16px sans-serif; }
#banner { position: fixed; left: 0; right: 0; bottom: 0; height: 120px; background: #fff; border-top: 1px solid #000; }
</style></head><body>
<button id="trusted" onclick="document.getElementById('out').textContent = 'trusted=' + event.isTrusted">Check trust</button>
<a id="next" href="/next">Pricing</a>
<input id="q" type="text" placeholder="Search">
<input id="pw" type="password" aria-label="Password" value="hunter2">
<button id="hidden" style="display:none">Hidden one</button>
<button id="hidden2" style="visibility:hidden">Hidden two</button>
<iframe id="fr" src="/frame" style="width:300px;height:80px;border:0;display:block;margin-top:20px"></iframe>
<div id="out"></div>
<button id="covered" style="position:absolute;top:720px;left:10px">Covered</button>
<div style="height:1500px"></div>
<div id="banner">We use cookies <button id="accept">Accept</button></div>
</body></html>`))
		case "/frame":
			_, _ = w.Write([]byte(`<!doctype html><html><body style="margin:0">
<button id="fbtn" style="margin:30px 0 0 120px" onclick="parent.document.getElementById('out').textContent = 'frame=' + event.isTrusted">Frame btn</button>
</body></html>`))
		case "/next":
			_, _ = w.Write([]byte(`<!doctype html><html><body>
<button id="sel" onclick="document.getElementById('res').textContent = 'sel=' + event.isTrusted">Go</button>
<div id="res"></div>
</body></html>`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()

	r := NewRenderer(bin, func(*url.URL) error { return nil }, "EdgeFetchTest/2.8", 1, nil)
	enableNoSandboxOnRestrictedLinuxHost(r)
	r.extraFlags = []string{"--ignore-certificate-errors"}
	r.proxyDial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	defer r.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	run := func(task Task) (Output, error) {
		task.KeepSession = true
		task.ViewportWidth, task.ViewportHeight = 1280, 800
		return r.Execute(ctx, task)
	}
	evalJS := func(out Output, i int) string {
		if i >= len(out.JavascriptReturns) {
			return ""
		}
		return fmt.Sprint(out.JavascriptReturns[i].Value)
	}

	// 1. observe: numbering, filtering, occlusion.
	out, err := run(Task{URL: "https://example.com/start", Actions: []InteractAction{{Type: "observe"}}})
	if err != nil {
		t.Fatalf("observe run: %v", err)
	}
	sid := out.SessionID
	defer func() { _, _ = r.Execute(context.Background(), Task{SessionID: sid, CloseSession: true}) }()
	elements := out.ActionResults[0].Elements
	t.Logf("observe output:\n%s", elements)
	want := []string{
		`[1] button "Check trust"`,
		`[2] link "Pricing" -> /next`,
		`[3] textbox "Search" value=""`,
		`[4] textbox "Password" value=<hidden>`,
		`[5] button "Frame btn"`,
		`[6] button "Accept"`,
	}
	if elements != strings.Join(want, "\n") {
		t.Errorf("CHECK 1 observe mismatch:\n got:\n%s\nwant:\n%s", elements, strings.Join(want, "\n"))
	}
	for _, bad := range []string{"Hidden one", "Hidden two", "Covered", "hunter2"} {
		if strings.Contains(elements, bad) {
			t.Errorf("CHECK 1 observe must not list %q", bad)
		}
	}

	// 2. Click by ref is trusted (main frame), and a click by ref inside the same-origin iframe is trusted too.
	out, err = run(Task{SessionID: sid, Actions: []InteractAction{
		{Type: "click", Ref: 1, WaitMs: 50},
		{Type: "executeJavascript", Script: `document.getElementById('out').textContent`},
		{Type: "click", Ref: 5, WaitMs: 50},
		{Type: "executeJavascript", Script: `document.getElementById('out').textContent`},
		// 3. Fill by ref.
		{Type: "fill", Ref: 3, Value: "running shoes", WaitMs: 10},
		{Type: "executeJavascript", Script: `document.getElementById('q').value`},
	}})
	if err != nil {
		t.Fatalf("ref actions run: %v", err)
	}
	if got := evalJS(out, 0); got != "trusted=true" || out.ActionResults[0].Dispatch != "trusted" {
		t.Errorf("CHECK 2 click by ref: out=%q dispatch=%q", got, out.ActionResults[0].Dispatch)
	}
	if got := evalJS(out, 1); got != "frame=true" || out.ActionResults[2].Dispatch != "trusted" {
		t.Errorf("CHECK 2b iframe click by ref: out=%q dispatch=%q", got, out.ActionResults[2].Dispatch)
	}
	if got := evalJS(out, 2); got != "running shoes" {
		t.Errorf("CHECK 3 fill by ref: value=%q", got)
	}

	// 4. Navigate by clicking the link ref; the old refs are then stale.
	out, err = run(Task{SessionID: sid, Actions: []InteractAction{{Type: "click", Ref: 2, WaitMs: 100}}})
	if err != nil {
		t.Fatalf("CHECK 4 link click by ref: %v", err)
	}
	if !strings.HasSuffix(out.FinalURL, "/next") {
		t.Errorf("CHECK 4 expected navigation to /next, got %q", out.FinalURL)
	}
	_, err = run(Task{SessionID: sid, Actions: []InteractAction{{Type: "click", Ref: 1}}})
	if !errors.Is(err, ErrStaleRef) || !strings.Contains(fmt.Sprint(err), "stale_ref: call observe again") {
		t.Errorf("CHECK 4 old ref after navigation: want stale_ref, got %v", err)
	}

	// 5. Click by selector is trusted.
	out, err = run(Task{SessionID: sid, Actions: []InteractAction{
		{Type: "click", Selector: "#sel", WaitMs: 50},
		{Type: "executeJavascript", Script: `document.getElementById('res').textContent`},
	}})
	if err != nil {
		t.Fatalf("CHECK 5 selector click: %v", err)
	}
	if got := evalJS(out, 0); got != "sel=true" || out.ActionResults[0].Dispatch != "trusted" {
		t.Errorf("CHECK 5 click by selector: res=%q dispatch=%q", got, out.ActionResults[0].Dispatch)
	}
}
