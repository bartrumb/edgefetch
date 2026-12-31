package browser

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/botauth"
)

func TestFetchPatternsPauseDocumentRequestsOnlyWhenSigning(t *testing.T) {
	if got := fetchPatterns(false, false); len(got) != 1 || got[0]["requestStage"] != "Response" {
		t.Fatalf("guard only: %v", got)
	}
	got := fetchPatterns(false, true)
	if len(got) != 2 || got[0]["resourceType"] != "Document" || got[0]["requestStage"] != "Request" {
		t.Fatalf("signing: %v", got)
	}
	if got := fetchPatterns(true, true); len(got) != 2 || got[0]["resourceType"] != nil {
		t.Fatalf("all requests: %v", got)
	}
}

func TestBotSignatureHeadersOffWithoutSigner(t *testing.T) {
	r := NewRenderer("", nil, "test", 1, nil)
	if h := r.botSignatureHeaders("GET", "https://example.com/"); h != nil {
		t.Fatalf("no signer: %v", h)
	}
	kp, err := botauth.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	s, err := botauth.NewSigner(kp.PrivateKeySeedB64URL, "https://hub.example.com/.well-known/http-message-signatures-directory")
	if err != nil {
		t.Fatal(err)
	}
	r.SetBotSigner(s)
	h := r.botSignatureHeaders("", "https://example.com/a")
	if !strings.HasPrefix(h["Signature-Agent"], `"https://hub.example.com`) || !strings.HasPrefix(h["Signature-Input"], "sig1=") || h["Signature"] == "" {
		t.Fatalf("signed headers: %v", h)
	}
	if h := r.botSignatureHeaders("GET", "data:text/html,hi"); h != nil {
		t.Fatalf("non-http URL signed: %v", h)
	}
	r.SetBotSigner(nil)
	if h := r.botSignatureHeaders("GET", "https://example.com/"); h != nil {
		t.Fatalf("signer removed: %v", h)
	}
}

var signatureInputRx = regexp.MustCompile(`^sig1=(\(([^)]*)\);created=(\d+);expires=(\d+);.*)$`)

// verifyBotSignature rebuilds the RFC 9421 signature base that the request's headers describe and checks it.
func verifyBotSignature(req *http.Request, pub ed25519.PublicKey) error {
	in := signatureInputRx.FindStringSubmatch(req.Header.Get("Signature-Input"))
	if in == nil {
		return fmt.Errorf("Signature-Input = %q", req.Header.Get("Signature-Input"))
	}
	created, _ := strconv.ParseInt(in[3], 10, 64)
	expires, _ := strconv.ParseInt(in[4], 10, 64)
	if now := time.Now().Unix(); created > now+60 || expires < now {
		return fmt.Errorf("signature is valid from %d to %d, not at %d", created, expires, now)
	}
	var base strings.Builder
	for _, quoted := range strings.Fields(in[2]) {
		name := strings.Trim(quoted, `"`)
		value := req.Header.Get(name)
		switch name {
		case "@authority":
			value = req.URL.Host
		case "@method":
			value = req.Method
		case "@target-uri":
			value = req.URL.String()
		}
		if value == "" {
			return fmt.Errorf("covered component %s is missing", name)
		}
		fmt.Fprintf(&base, "%s: %s\n", quoted, value)
	}
	fmt.Fprintf(&base, `"@signature-params": %s`, in[1])
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(req.Header.Get("Signature"), "sig1=:"), ":"))
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, []byte(base.String()), sig) {
		return errors.New("signature does not match")
	}
	return nil
}

// Page loads in Chrome (navigations, redirect hops, frames) carry a verifiable Web Bot Auth signature; subresources do not.
func TestLiveChromiumSignsDocumentRequestsIfInstalled(t *testing.T) {
	t.Parallel()
	bin := FindChromeBinary()
	if bin == "" {
		t.Skip("no headless Chromium/Chrome binary installed; skipping live signing test")
	}
	acquireLiveChromeSlot(t)

	kp, err := botauth.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := botauth.NewSigner(kp.PrivateKeySeedB64URL, "https://hub.example.com/.well-known/http-message-signatures-directory")
	if err != nil {
		t.Fatal(err)
	}
	pub, err := base64.RawURLEncoding.DecodeString(kp.PublicKeyB64URL)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	seen := map[string]http.Header{}
	verified := map[string]error{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vr, _ := http.NewRequest(r.Method, "https://"+r.Host+r.URL.RequestURI(), nil)
		vr.Header = r.Header.Clone()
		mu.Lock()
		seen[r.URL.Path] = r.Header.Clone()
		verified[r.URL.Path] = verifyBotSignature(vr, pub)
		mu.Unlock()
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/page", http.StatusFound)
		case "/style.css":
			w.Header().Set("Content-Type", "text/css")
			_, _ = w.Write([]byte("body{color:#111}"))
		case "/frame":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body><p>frame</p></body></html>`))
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><head><title>Signed</title><link rel="stylesheet" href="/style.css"></head><body><h1>Signed page</h1><iframe src="/frame"></iframe></body></html>`))
		}
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()

	r := NewRenderer(bin, func(*url.URL) error { return nil }, "EdgeFetch-Sign-Live/1.0", 1, nil)
	enableNoSandboxOnRestrictedLinuxHost(r)
	r.SetBotSigner(signer)
	r.extraFlags = []string{"--ignore-certificate-errors"}
	r.proxyDial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	check := func(name string, task Task) {
		t.Helper()
		mu.Lock()
		clear(seen)
		clear(verified)
		mu.Unlock()
		out, err := r.Execute(ctx, task)
		if err != nil || !strings.Contains(out.HTML, "Signed page") {
			t.Fatalf("%s: err=%v html=%q", name, err, out.HTML)
		}
		time.Sleep(300 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		for _, p := range []string{"/start", "/page", "/frame"} {
			if _, ok := seen[p]; !ok {
				t.Fatalf("%s: %s was not requested (saw %v)", name, p, seen)
			}
			if verified[p] != nil {
				t.Errorf("%s: %s signature did not verify: %v (headers %v)", name, p, verified[p], seen[p])
			}
			if got := seen[p].Get("Signature-Agent"); !strings.HasPrefix(got, `"https://hub.example.com`) {
				t.Errorf("%s: %s Signature-Agent = %q", name, p, got)
			}
		}
		if h, ok := seen["/style.css"]; ok && h.Get("Signature") != "" {
			t.Errorf("%s: subresource was signed", name)
		}
	}

	const origin = "https://sign-live.example.com"
	check("guard-only session", Task{URL: origin + "/start", WaitForMs: 500})
	check("origin-scoped headers", Task{URL: origin + "/start", Headers: map[string]string{"X-Test": "1"}, WaitForMs: 500})
}

type autoAckCDPTransport struct {
	*filterTestCDPTransport
}

func (a *autoAckCDPTransport) writeFrame(ctx context.Context, payload []byte) error {
	if err := a.filterTestCDPTransport.writeFrame(ctx, payload); err != nil {
		return err
	}
	var req struct {
		ID int64 `json:"id"`
	}
	if json.Unmarshal(payload, &req) == nil && req.ID > 0 {
		resp, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{}})
		a.mu.Lock()
		if !a.closed {
			a.inCh <- resp
		}
		a.mu.Unlock()
	}
	return nil
}

func newTestBotSigner(t *testing.T) *botauth.Signer {
	t.Helper()
	kp, err := botauth.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	s, err := botauth.NewSigner(kp.PrivateKeySeedB64URL, "https://hub.example.com/.well-known/http-message-signatures-directory")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func waitForWrittenFrame(t *testing.T, tr *filterTestCDPTransport, match func(cdpRequest) bool) cdpRequest {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tr.mu.Lock()
		frames := append([]string(nil), tr.written...)
		tr.mu.Unlock()
		for _, raw := range frames {
			var req cdpRequest
			if json.Unmarshal([]byte(raw), &req) == nil && match(req) {
				return req
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	t.Fatalf("timed out waiting for matching CDP frame; saw %v", tr.written)
	return cdpRequest{}
}

func headerMapFromContinue(t *testing.T, req cdpRequest) map[string]string {
	t.Helper()
	b, _ := json.Marshal(req.Params)
	var params struct {
		Headers []fetchHeaderEntry `json:"headers"`
	}
	if err := json.Unmarshal(b, &params); err != nil {
		t.Fatalf("unmarshal continue params: %v", err)
	}
	out := make(map[string]string, len(params.Headers))
	for _, h := range params.Headers {
		out[h.Name] = h.Value
	}
	return out
}

func TestActionDocumentGuardEnablesFetchWhenSigningActiveWithoutDocGuard(t *testing.T) {
	base := newFilterTestCDPTransport()
	tr := &autoAckCDPTransport{filterTestCDPTransport: base}
	conn := newCDPConn(tr)
	defer func() { _ = conn.close() }()

	r := NewRenderer("", func(*url.URL) error { return nil }, "EdgeFetch/1.0", 1, nil)
	r.SetBotSigner(newTestBotSigner(t))
	r.CheckRobots = func(context.Context, string) error { return nil }

	sess := &retainedSession{
		renderer:     r,
		cdpSessionID: "main-sid",
		// Challenge guard previously enabled without docRequestGuardOn; signing alone must NOT skip Fetch.enable.
		challengeGuardOn:  true,
		docRequestGuardOn: false,
	}
	defer sess.stopFetch()

	if err := sess.ensureActionDocumentRobotsGuard(context.Background(), conn); err != nil {
		t.Fatalf("ensureActionDocumentRobotsGuard: %v", err)
	}
	req := waitForWrittenFrame(t, base, func(q cdpRequest) bool {
		return q.SessionID == "main-sid" && q.Method == "Fetch.enable"
	})
	rawParams, _ := json.Marshal(req.Params)
	if !strings.Contains(string(rawParams), `"urlPattern":"*"`) {
		t.Fatalf("expected all-request pattern in Fetch.enable when CheckRobots is set, got %s", rawParams)
	}
	sess.mu.Lock()
	guardOn := sess.docRequestGuardOn
	sess.mu.Unlock()
	if !guardOn {
		t.Fatal("expected docRequestGuardOn=true after ensureActionDocumentRobotsGuard")
	}
}

func TestOOPIFAndBrowserDocumentGuardSignAllowedDocuments(t *testing.T) {
	base := newFilterTestCDPTransport()
	tr := &autoAckCDPTransport{filterTestCDPTransport: base}
	conn := newCDPConn(tr)
	defer func() { _ = conn.close() }()

	r := NewRenderer("", func(*url.URL) error { return nil }, "EdgeFetch/1.0", 1, nil)
	r.SetBotSigner(newTestBotSigner(t))
	r.CheckRobots = func(_ context.Context, rawURL string) error {
		if strings.Contains(rawURL, "/blocked") {
			return errors.New("robots.txt disallowed /blocked")
		}
		return nil
	}

	sess := &retainedSession{
		renderer:     r,
		targetID:     "main-target",
		cdpSessionID: "main-sid",
	}
	defer sess.stopFetch()
	r.mu.Lock()
	r.activeByTarget["main-target"] = sess
	r.mu.Unlock()

	// 1. OOPIF attach with signsDocuments() active enables child Fetch even without tracker blocking or fetchEnabled.
	sess.startEventObserver(conn)
	attachEv, _ := json.Marshal(map[string]any{
		"sessionId": "main-sid",
		"method":    "Target.attachedToTarget",
		"params": map[string]any{
			"sessionId": "child-oopif-sid",
			"targetInfo": map[string]any{
				"targetId": "child-target",
				"type":     "iframe",
			},
		},
	})
	base.inCh <- attachEv
	waitForWrittenFrame(t, base, func(q cdpRequest) bool {
		return q.SessionID == "child-oopif-sid" && q.Method == "Fetch.enable"
	})

	// 2. handleOOPIFRequestPaused signs allowed Document requests, blocks disallowed ones, and does not sign subresources or responses.
	docPaused, _ := json.Marshal(map[string]any{
		"requestId":    "oopif-doc-ok",
		"resourceType": "Document",
		"request": map[string]any{
			"url":     "https://embed.example.com/frame",
			"method":  "GET",
			"headers": map[string]any{"Accept": "text/html"},
		},
	})
	sess.handleOOPIFRequestPaused(conn, "child-oopif-sid", docPaused)
	contDoc := waitForWrittenFrame(t, base, func(q cdpRequest) bool {
		if q.SessionID != "child-oopif-sid" || q.Method != "Fetch.continueRequest" {
			return false
		}
		b, _ := json.Marshal(q.Params)
		return strings.Contains(string(b), `"oopif-doc-ok"`)
	})
	hdrs := headerMapFromContinue(t, contDoc)
	if hdrs["Signature"] == "" || hdrs["Signature-Input"] == "" || hdrs["Signature-Agent"] == "" || hdrs["Accept"] != "text/html" {
		t.Fatalf("expected signed headers merged with Accept on OOPIF Document, got %v", hdrs)
	}

	docBlocked, _ := json.Marshal(map[string]any{
		"requestId":    "oopif-doc-blocked",
		"resourceType": "Document",
		"request":      map[string]any{"url": "https://embed.example.com/blocked", "method": "GET"},
	})
	sess.handleOOPIFRequestPaused(conn, "child-oopif-sid", docBlocked)
	waitForWrittenFrame(t, base, func(q cdpRequest) bool {
		if q.SessionID != "child-oopif-sid" || q.Method != "Fetch.failRequest" {
			return false
		}
		b, _ := json.Marshal(q.Params)
		return strings.Contains(string(b), `"oopif-doc-blocked"`)
	})

	subPaused, _ := json.Marshal(map[string]any{
		"requestId":    "oopif-script",
		"resourceType": "Script",
		"request":      map[string]any{"url": "https://embed.example.com/app.js", "method": "GET"},
	})
	sess.handleOOPIFRequestPaused(conn, "child-oopif-sid", subPaused)
	contSub := waitForWrittenFrame(t, base, func(q cdpRequest) bool {
		if q.SessionID != "child-oopif-sid" || q.Method != "Fetch.continueRequest" {
			return false
		}
		b, _ := json.Marshal(q.Params)
		return strings.Contains(string(b), `"oopif-script"`)
	})
	if len(headerMapFromContinue(t, contSub)) != 0 {
		t.Fatalf("subresource must not be signed: %+v", contSub.Params)
	}

	// 3. runBrowserDocumentGuard signs allowed Document requests on both main-frame and standalone OOPIF frames.
	guardCh := make(chan cdpEvent, 8)
	go r.runBrowserDocumentGuard(conn, guardCh, func() {})
	for _, tc := range []struct {
		reqID, frameID, rawURL string
	}{
		{"browser-main-doc", "main-target", "https://site.example.com/page"},
		{"browser-oopif-doc", "standalone-oopif", "https://embed.example.com/widget"},
	} {
		params, _ := json.Marshal(map[string]any{
			"requestId":    tc.reqID,
			"frameId":      tc.frameID,
			"resourceType": "Document",
			"request": map[string]any{
				"url":     tc.rawURL,
				"method":  "GET",
				"headers": map[string]any{"Accept": "text/html"},
			},
		})
		guardCh <- cdpEvent{Method: "Fetch.requestPaused", Params: params}
		cont := waitForWrittenFrame(t, base, func(q cdpRequest) bool {
			if q.SessionID != "" || q.Method != "Fetch.continueRequest" {
				return false
			}
			b, _ := json.Marshal(q.Params)
			return strings.Contains(string(b), `"`+tc.reqID+`"`)
		})
		h := headerMapFromContinue(t, cont)
		if h["Signature"] == "" || h["Signature-Input"] == "" || h["Signature-Agent"] == "" {
			t.Fatalf("%s: expected Web Bot Auth signature headers in browser guard continueRequest, got %v", tc.reqID, h)
		}
	}
}

func TestSubresourceRobotsGuardAndIsolatedWorldFailClosed(t *testing.T) {
	base := newFilterTestCDPTransport()
	tr := &autoAckCDPTransport{filterTestCDPTransport: base}
	conn := newCDPConn(tr)
	defer func() { _ = conn.close() }()

	r := NewRenderer("", func(*url.URL) error { return nil }, "EdgeFetch/1.0", 1, nil)
	r.CheckRobots = func(_ context.Context, rawURL string) error {
		if strings.Contains(rawURL, "/private-api") {
			return errors.New("robots.txt disallowed /private-api")
		}
		return nil
	}
	sess := &retainedSession{
		renderer:     r,
		targetID:     "main-target",
		cdpSessionID: "main-sid",
		mainFrameID:  "f-main",
	}
	defer sess.stopFetch()

	// 1. Disallowed Fetch subresource on main session fails with BlockedByClient; allowed passes.
	blockedEv, _ := json.Marshal(map[string]any{
		"requestId":    "sub-blocked",
		"frameId":      "f-main",
		"resourceType": "Fetch",
		"request":      map[string]any{"url": "https://shop.example/private-api", "method": "GET", "headers": map[string]any{}},
	})
	sess.handleRequestPaused(conn, blockedEv)
	waitForWrittenFrame(t, base, func(q cdpRequest) bool {
		b, _ := json.Marshal(q.Params)
		return q.SessionID == "main-sid" && q.Method == "Fetch.failRequest" && strings.Contains(string(b), `"sub-blocked"`) && strings.Contains(string(b), `"BlockedByClient"`)
	})

	allowedEv, _ := json.Marshal(map[string]any{
		"requestId":    "sub-ok",
		"frameId":      "f-main",
		"resourceType": "XHR",
		"request":      map[string]any{"url": "https://shop.example/public-api", "method": "GET", "headers": map[string]any{}},
	})
	sess.handleRequestPaused(conn, allowedEv)
	waitForWrittenFrame(t, base, func(q cdpRequest) bool {
		b, _ := json.Marshal(q.Params)
		return q.SessionID == "main-sid" && q.Method == "Fetch.continueRequest" && strings.Contains(string(b), `"sub-ok"`)
	})

	// 2. Disallowed subresource on cross-origin OOPIF session fails with BlockedByClient.
	oopifEv, _ := json.Marshal(map[string]any{
		"requestId":    "oopif-sub-blocked",
		"resourceType": "Script",
		"request":      map[string]any{"url": "https://cdn.example/private-api.js", "method": "GET", "headers": map[string]any{}},
	})
	sess.handleOOPIFRequestPaused(conn, "child-sid", oopifEv)
	waitForWrittenFrame(t, base, func(q cdpRequest) bool {
		b, _ := json.Marshal(q.Params)
		return q.SessionID == "child-sid" && q.Method == "Fetch.failRequest" && strings.Contains(string(b), `"oopif-sub-blocked"`)
	})

	// 3. evalHarnessString must fail closed when Page.createIsolatedWorld returns no executionContextId.
	if _, err := sess.evalHarnessString(context.Background(), conn, "main-sid", "1+1"); err == nil {
		t.Fatal("expected evalHarnessString to fail closed when Page.createIsolatedWorld returns no context id")
	}
}
