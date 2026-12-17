package browser

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	pub, err := botauth.ParsePublicKey(kp.PublicKeyB64URL)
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
		verified[r.URL.Path] = botauth.VerifyRequest(vr, pub, time.Now())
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
