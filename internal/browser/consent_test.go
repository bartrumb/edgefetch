package browser

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestConsentModeFromEnv(t *testing.T) {
	for val, want := range map[string]bool{"": true, "reject": true, "on": true, "off": false, "OFF": false, "0": false, "false": false, "keep": false} {
		t.Setenv("EDGEFETCH_CONSENT_BANNERS", val)
		if got := consentModeFromEnv(); got != want {
			t.Errorf("EDGEFETCH_CONSENT_BANNERS=%q: got %v, want %v", val, got, want)
		}
	}
}

func TestConsentDismissScriptNeverPressesAccept(t *testing.T) {
	low := strings.ToLower(consentDismissScript)
	for _, accept := range []string{"accept-all", "acceptall", "accept_all", "btn-accept", "allowall", "allow-all", "notice-agree-button", "optinallowall"} {
		if strings.Contains(low, accept) {
			t.Errorf("consent script references an accept control %q", accept)
		}
	}
}

// Consent banners are closed with their reject control, or removed when they have none; accept is never pressed.
func TestLiveChromiumRejectsConsentBannersIfInstalled(t *testing.T) {
	t.Parallel()
	bin := FindChromeBinary()
	if bin == "" {
		t.Skip("no headless Chromium/Chrome binary installed; skipping live consent banner test")
	}
	acquireLiveChromeSlot(t)

	var accepted atomic.Int32
	const article = `<main><h1>Article title</h1><p>The real article text.</p></main>`
	pages := map[string]string{
		// A OneTrust-style banner: the reject control hides the banner, as the real one does.
		"/onetrust": `<div id="onetrust-consent-sdk"><div id="onetrust-banner-sdk"><p>We use cookies to improve your experience.</p>
<button id="onetrust-accept-btn-handler" onclick="fetch('/accepted')">Accept All Cookies</button>
<button id="onetrust-reject-all-handler" onclick="document.getElementById('onetrust-consent-sdk').remove();document.body.dataset.consent='rejected'">Reject All</button></div></div>` + article,
		// A site's own banner with only generic markup and wording.
		"/generic": `<div class="site-cookie-banner"><p>This site uses cookies for analytics.</p>
<button onclick="fetch('/accepted')">Accept</button>
<button onclick="this.parentNode.remove();document.body.dataset.consent='rejected'">Only necessary cookies</button></div>` + article,
		// No reject control at all: the banner is removed and nothing is pressed.
		"/accept-only": `<div class="cc-window"><p>By using this site you agree to cookies.</p>
<button class="cc-allow" onclick="fetch('/accepted')">Got it</button></div>` + article,
		// No banner: the page is left alone.
		"/plain": article,
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/accepted" {
			accepted.Add(1)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>Article</title></head><body>` + pages[r.URL.Path] + `</body></html>`))
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()

	r := NewRenderer(bin, func(*url.URL) error { return nil }, "EdgeFetch-Consent-Live/1.0", 1, nil)
	enableNoSandboxOnRestrictedLinuxHost(r)
	r.consentDismiss = true
	r.extraFlags = []string{"--ignore-certificate-errors"}
	r.proxyDial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	const origin = "https://consent-live.example.com"
	cases := []struct {
		path, gone, consent string
	}{
		{"/onetrust", "We use cookies", `data-consent="rejected"`},
		{"/generic", "uses cookies for analytics", `data-consent="rejected"`},
		{"/accept-only", "you agree to cookies", ""},
		{"/plain", "", ""},
	}
	for _, tc := range cases {
		out, err := r.Execute(ctx, Task{URL: origin + tc.path, WaitForMs: 300})
		if err != nil {
			t.Fatalf("%s: %v", tc.path, err)
		}
		if !strings.Contains(out.HTML, "The real article text.") {
			t.Fatalf("%s: article missing from %q", tc.path, out.HTML)
		}
		if tc.gone != "" && strings.Contains(out.HTML, tc.gone) {
			t.Errorf("%s: banner still in the page: %q", tc.path, out.HTML)
		}
		if tc.consent != "" && !strings.Contains(out.HTML, tc.consent) {
			t.Errorf("%s: reject control was not pressed: %q", tc.path, out.HTML)
		}
	}

	r.consentDismiss = false
	out, err := r.Execute(ctx, Task{URL: origin + "/onetrust", WaitForMs: 300})
	if err != nil || !strings.Contains(out.HTML, "We use cookies") {
		t.Fatalf("with dismissal off the banner must stay: err=%v html=%q", err, out.HTML)
	}

	time.Sleep(300 * time.Millisecond)
	if n := accepted.Load(); n != 0 {
		t.Fatalf("an accept control was pressed %d time(s)", n)
	}
}
