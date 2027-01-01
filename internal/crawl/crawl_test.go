package crawl

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/coder/websocket"
)

type recordedSleeps struct {
	mu  sync.Mutex
	all []time.Duration
}

func (s *recordedSleeps) record(_ context.Context, d time.Duration) error {
	s.mu.Lock()
	s.all = append(s.all, d)
	s.mu.Unlock()
	return nil
}

func newTestCrawler(t *testing.T, h http.Handler) (*Crawler, *recordedSleeps) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
	c := NewCrawler(tr, func(*url.URL) error { return nil }, DefaultUserAgent, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	s := &recordedSleeps{}
	c.Sleep = s.record
	c.Jitter = func(d time.Duration) time.Duration { return d / 2 }
	return c, s
}

func TestCrawlerPacingJitterConditionalGETAndTruncation(t *testing.T) {
	c, sleeps := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/etag":
			if r.Header.Get("If-None-Match") == `"v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("content-type", "text/html")
			w.Header().Set("etag", `"v1"`)
			_, _ = w.Write([]byte("<html>fresh</html>"))
		case "/huge":
			w.Header().Set("content-type", "text/html")
			_, _ = w.Write([]byte(strings.Repeat("x", 2048)))
		}
	}))

	res := c.Run(context.Background(), []Request{
		{ID: "demo", URL: "http://store.test/etag", Kind: classify.KindPage},
		{ID: "demo", URL: "http://store.test/etag", Kind: classify.KindPage, IfNoneMatch: `"v1"`},
		{ID: "demo", URL: "http://store.test/huge", Kind: classify.KindPage},
	}, Options{PauseMs: 2000, PauseJitterMs: 1000, MaxBytes: 512, IncludeBody: true})

	if res[0].Outcome != classify.OutcomeOK || res[0].ETag != `"v1"` {
		t.Fatalf("res[0] = %+v", res[0])
	}
	if res[1].Outcome != classify.OutcomeOK || res[1].Status != http.StatusNotModified {
		t.Fatalf("res[1] expected 304 ok, got %+v", res[1])
	}
	if !res[2].Truncated || res[2].Outcome != classify.OutcomeTooLarge {
		t.Fatalf("res[2] expected truncated error, got %+v", res[2])
	}
	// PauseMs=2000 + Jitter(1000)=500 -> 2500ms between sequential requests on the same host.
	if len(sleeps.all) != 2 || sleeps.all[0] != 2500*time.Millisecond {
		t.Fatalf("unexpected sleeps: %v", sleeps.all)
	}
}

func TestURLGuardsAndUserAgentValidation(t *testing.T) {
	rule := WithBlockedHost(WithAllowedHosts(PublicHTTPS, []string{"catalog.example.com", "hub.example.com"}), "hub.example.com")

	okURL, _ := url.Parse("https://sub.catalog.example.com/products.json")
	if err := rule(okURL); err != nil {
		t.Fatalf("expected catalog URL allowed: %v", err)
	}

	hubURL, _ := url.Parse("https://hub.example.com/fetch")
	if err := rule(hubURL); err == nil {
		t.Fatal("expected recursive hub URL rejected")
	}

	trailingDotHub, _ := url.Parse("https://hub.example.com./fetch")
	if err := rule(trailingDotHub); err == nil {
		t.Fatal("SECURITY: expected trailing-dot hub.example.com. URL rejected")
	}

	trailingDotCatalog, _ := url.Parse("https://sub.catalog.example.com./products.json")
	if err := rule(trailingDotCatalog); err != nil {
		t.Fatalf("expected trailing-dot allowed subdomain accepted: %v", err)
	}

	if err := ValidateUserAgent("EdgeFetch/1.0\r\nX-Injected: bad"); err == nil {
		t.Fatal("SECURITY: expected CRLF in User-Agent to be rejected")
	}
	if err := ValidateUserAgent(DefaultUserAgent); err != nil {
		t.Fatalf("DefaultUserAgent rejected: %v", err)
	}
}

func TestHTTPHandlerValidation(t *testing.T) {
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"products":[]}`))
	}))
	h := NewHandler(c, PublicHTTPS)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/fetch", bytes.NewBufferString(`{"requests":[{"id":"a","url":"http://127.0.0.1/x","kind":"feed"}]}`))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on loopback URL, got %d", rec.Code)
	}
	var errBody map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &errBody)
	if errBody["error"] != "bad_url" {
		t.Fatalf("unexpected error body: %v", errBody)
	}
}

func TestTokenlessHandlerRejectsNonLoopbackHostAndBrowserHeaders(t *testing.T) {
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	h := NewAuthenticatedHandler(c, PublicHTTPS, "", ServerOptions{AllowedLoopbackPort: "8080"})

	// /healthz remains reachable for local probes.
	healthRec := httptest.NewRecorder()
	h.ServeHTTP(healthRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/healthz", nil))
	if healthRec.Code != http.StatusOK {
		t.Fatalf("/healthz status = %d, want 200", healthRec.Code)
	}

	cases := []struct {
		name        string
		host        string
		origin      string
		secFetch    string
		contentType string
		wantStatus  int
	}{
		{"non_loopback_host", "rebind.site.example:8080", "", "", "application/json", http.StatusForbidden},
		{"wrong_port", "127.0.0.1:9999", "", "", "application/json", http.StatusForbidden},
		{"cross_origin", "127.0.0.1:8080", "https://site.example", "", "application/json", http.StatusForbidden},
		{"cross_site", "127.0.0.1:8080", "", "cross-site", "application/json", http.StatusForbidden},
		{"non_json_content_type", "127.0.0.1:8080", "", "", "text/plain", http.StatusUnsupportedMediaType},
		{"valid_loopback_json", "127.0.0.1:8080", "", "", "application/json", http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://"+tc.host+"/fetch", bytes.NewBufferString(`{"requests":[{"id":"1","url":"http://127.0.0.1/x","kind":"feed"}]}`))
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.secFetch != "" {
				req.Header.Set("Sec-Fetch-Site", tc.secFetch)
			}
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("%s: status = %d, want %d (body=%s)", tc.name, rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestContainerUnauthenticatedHandlerAllowsServiceHostAndBlocksBrowserHeaders(t *testing.T) {
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	h := NewAuthenticatedHandler(c, PublicHTTPS, "", ServerOptions{AllowContainerHost: true})

	// Container service Host with JSON reaches call validation (400 bad_url on loopback target).
	okReq := httptest.NewRequest(http.MethodPost, "http://edgefetch:8080/fetch", bytes.NewBufferString(`{"requests":[{"id":"1","url":"http://127.0.0.1/x","kind":"feed"}]}`))
	okReq.Host = "edgefetch:8080"
	okReq.Header.Set("Content-Type", "application/json")
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusBadRequest {
		t.Fatalf("container service Host status = %d, want 400 bad_url (body=%s)", okRec.Code, okRec.Body.String())
	}

	// Browser Origin and Sec-Fetch-Site are refused on unauthenticated container mode.
	for _, hdr := range [][2]string{
		{"Origin", "https://site.example"},
		{"Origin", "http://localhost:3000"},
		{"Sec-Fetch-Site", "cross-site"},
		{"Sec-Fetch-Site", "same-origin"},
	} {
		req := httptest.NewRequest(http.MethodPost, "http://edgefetch:8080/fetch", bytes.NewBufferString(`{"requests":[]}`))
		req.Host = "edgefetch:8080"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(hdr[0], hdr[1])
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("header %s=%s status = %d, want 403", hdr[0], hdr[1], rec.Code)
		}
	}

	// Non-JSON POST is refused with 415.
	txtReq := httptest.NewRequest(http.MethodPost, "http://edgefetch:8080/fetch", bytes.NewBufferString(`{"requests":[]}`))
	txtReq.Host = "edgefetch:8080"
	txtReq.Header.Set("Content-Type", "text/plain")
	txtRec := httptest.NewRecorder()
	h.ServeHTTP(txtRec, txtReq)
	if txtRec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("non-JSON container POST status = %d, want 415", txtRec.Code)
	}
}

func TestAuthenticatedHandlerBearerProtection(t *testing.T) {
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"products":[]}`))
	}))
	const secret = "server-secret-token-0123456789abcdef"
	h := NewAuthenticatedHandler(c, func(*url.URL) error { return nil }, secret)

	// /healthz remains unauthenticated for container probes.
	healthRec := httptest.NewRecorder()
	h.ServeHTTP(healthRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if healthRec.Code != http.StatusOK {
		t.Fatalf("/healthz status = %d, want 200", healthRec.Code)
	}

	// Missing Bearer -> 401.
	unauthRec := httptest.NewRecorder()
	h.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodPost, "/fetch", bytes.NewBufferString(`{"requests":[{"id":"1","url":"http://store.test/products.json","kind":"feed"}]}`)))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /fetch = %d, want 401", unauthRec.Code)
	}

	// Wrong Bearer -> 401.
	badRec := httptest.NewRecorder()
	badReq := httptest.NewRequest(http.MethodPost, "/fetch", bytes.NewBufferString(`{"requests":[{"id":"1","url":"http://store.test/products.json","kind":"feed"}]}`))
	badReq.Header.Set("Authorization", "Bearer wrong-token-0123456789abcdef")
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong bearer /fetch = %d, want 401", badRec.Code)
	}

	// Valid Bearer -> 200.
	okRec := httptest.NewRecorder()
	okReq := httptest.NewRequest(http.MethodPost, "/fetch", bytes.NewBufferString(`{"requests":[{"id":"1","url":"http://store.test/products.json","kind":"feed"}]}`))
	okReq.Header.Set("Authorization", "Bearer "+secret)
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("authorized /fetch = %d, want 200 (%s)", okRec.Code, okRec.Body.String())
	}
}

func TestRobotsRFC9309Unreachable4295xxAnd404(t *testing.T) {
	// 1. robots.txt returning 429 must assume disallow (OutcomeStop), never fetch target page.
	hitPage := false
	c429, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		hitPage = true
		w.Header().Set("content-type", "text/html")
		_, _ = w.Write([]byte("<html>should not be fetched</html>"))
	}))
	res429 := c429.Run(context.Background(), []Request{
		{ID: "r1", URL: "http://rate-limited.test/secret", Kind: classify.KindPage},
	}, Options{}) // Default Options{} now enables RespectRobots automatically!
	if hitPage || res429[0].Outcome != classify.OutcomeStop {
		t.Fatalf("RFC 9309: 429 on /robots.txt must disallow crawl by default (hitPage=%v, res=%+v)", hitPage, res429[0])
	}

	// 2. A connection that fails does not count as a refusal by robots.txt: the page is asked for and reports the failure.
	deadTr := &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, io.ErrUnexpectedEOF
		},
	}
	cDead := NewCrawler(deadTr, func(*url.URL) error { return nil }, DefaultUserAgent, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	cDead.Sleep = func(context.Context, time.Duration) error { return nil }
	resDead := cDead.Run(context.Background(), []Request{
		{ID: "r2", URL: "https://unreachable.test/page", Kind: classify.KindPage},
	}, Options{RespectRobots: Bool(true)})
	if resDead[0].Outcome != classify.OutcomeError || strings.Contains(resDead[0].Problem, "robots") {
		t.Fatalf("a dead host must report its own failure, got %+v", resDead[0])
	}

	// 3. robots.txt returning 404 means unavailable -> allow crawl (OutcomeOK).
	c404, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("content-type", "text/html")
		_, _ = w.Write([]byte("<html>ok</html>"))
	}))
	res404 := c404.Run(context.Background(), []Request{
		{ID: "r3", URL: "http://no-robots.test/public", Kind: classify.KindPage},
	}, Options{Robots: Bool(true)}) // Also exercises legacy `Robots` alias -> RespectRobots!
	if res404[0].Outcome != classify.OutcomeOK {
		t.Fatalf("404 /robots.txt should allow crawl, got %+v", res404[0])
	}

	// 4. Redirect to a robots-disallowed path (/public -> /private) MUST be blocked on the redirect hop!
	hitPrivate := false
	cRedir, redirSleeps := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /private\nCrawl-delay: 3\n"))
		case "/public":
			http.Redirect(w, r, "/private", http.StatusFound)
		case "/private":
			hitPrivate = true
			w.Header().Set("content-type", "text/html")
			_, _ = w.Write([]byte("<html>secret</html>"))
		}
	}))
	resRedir := cRedir.Run(context.Background(), []Request{
		{ID: "redir", URL: "http://redir.test/public", Kind: classify.KindPage},
	}, Options{PauseMs: 1000})
	if hitPrivate || resRedir[0].Outcome == classify.OutcomeOK {
		t.Fatalf("A3 BUG: redirect from /public to /private bypassed robots.txt (hitPrivate=%v, res=%+v)", hitPrivate, resRedir[0])
	}
	if len(redirSleeps.all) == 0 || redirSleeps.all[0] < 3*time.Second {
		t.Fatalf("A3 BUG: redirect hop skipped per-host Crawl-delay pacing (sleeps=%v)", redirSleeps.all)
	}

	// 5. Caller-supplied RespectRobots=false MUST be rejected unless host is in owner RobotsBypassHosts allowlist!
	cNoBypass, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/html")
		_, _ = w.Write([]byte("<html>ok</html>"))
	}))
	if code, _, ok := ValidateCallWithCrawler(cNoBypass, FetchCall{
		Requests: []Request{{ID: "r4", URL: "https://example.com/public", Kind: classify.KindPage}},
		Options:  Options{RespectRobots: Bool(false)},
	}, PublicHTTPS); ok || code != "robots_required" {
		t.Fatalf("A5 BUG: expected RespectRobots=false rejected for unallowlisted host, got ok=%v code=%q", ok, code)
	}
	cNoBypass.SetRobotsBypassHosts([]string{"example.com"})
	if _, _, ok := ValidateCallWithCrawler(cNoBypass, FetchCall{
		Requests: []Request{{ID: "r4", URL: "https://sub.example.com/public", Kind: classify.KindPage}},
		Options:  Options{RespectRobots: Bool(false)},
	}, PublicHTTPS); !ok {
		t.Fatal("expected owner-allowlisted host to pass ValidateCallWithCrawler")
	}

	// 6. 78 KiB /robots.txt with Disallow rule at the end MUST still be parsed and enforced per RFC 9309 §2.5!
	hitSecret78K := false
	c78k, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			_, _ = w.Write([]byte("User-agent: *\n" + strings.Repeat("# pad pad pad pad pad pad\n", 3200) + "Disallow: /secret\n"))
			return
		}
		hitSecret78K = true
		w.Header().Set("content-type", "text/html")
		_, _ = w.Write([]byte("<html>secret</html>"))
	}))
	res78k := c78k.Run(context.Background(), []Request{
		{ID: "r78k", URL: "http://large-robots.test/secret", Kind: classify.KindPage},
	}, Options{})
	if hitSecret78K || res78k[0].Outcome != classify.OutcomeSkip {
		t.Fatalf("expected 78 KiB /robots.txt trailing rule enforced (hit=%v, res=%+v)", hitSecret78K, res78k[0])
	}
}

func TestSharedWireContractFixture(t *testing.T) {
	raw, err := os.ReadFile("testdata/wire-contract.json")
	if err != nil {
		t.Fatalf("read wire-contract.json: %v", err)
	}
	var fixtures map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatalf("parse fixture map: %v", err)
	}
	for name, payload := range fixtures {
		dec := json.NewDecoder(bytes.NewReader(payload))
		dec.DisallowUnknownFields()
		if strings.HasSuffix(name, "Reply") {
			var reply FetchReply
			if err := dec.Decode(&reply); err != nil {
				t.Fatalf("reply fixture %s rejected by strict Go decoder: %v", name, err)
			}
			if len(reply.Results) < 2 {
				t.Fatalf("reply fixture %s expected >= 2 results", name)
			}
			rawLatin1, err := reply.Results[1].DecodeBody()
			if err != nil || !bytes.Equal(rawLatin1, []byte("caf\xe9")) {
				t.Fatalf("reply fixture %s base64 DecodeBody mismatch: got %x err=%v", name, rawLatin1, err)
			}
			continue
		}
		var call FetchCall
		if err := dec.Decode(&call); err != nil {
			t.Fatalf("fixture %s rejected by strict Go decoder: %v", name, err)
		}
		norm := call.Options.Normalize()
		if !norm.RobotsEnabled() {
			t.Fatalf("fixture %s expected Normalize().RobotsEnabled() == true, got %+v", name, norm)
		}
	}
}

func TestNonUTF8BodyPreservesExactBytesAcrossJSONWire(t *testing.T) {
	rawLatin1 := []byte("<html>caf\xe9</html>")
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("content-type", "text/html; charset=iso-8859-1")
		_, _ = w.Write(rawLatin1)
	}))

	res := c.Run(context.Background(), []Request{
		{ID: "latin1", URL: "http://latin1.test/menu", Kind: classify.KindPage},
	}, Options{IncludeBody: true})
	if len(res) != 1 || res[0].Outcome != classify.OutcomeOK {
		t.Fatalf("expected ok result, got %+v", res)
	}

	wireJSON, err := json.Marshal(res[0])
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var wireMap map[string]any
	if err := json.Unmarshal(wireJSON, &wireMap); err != nil {
		t.Fatalf("unmarshal map: %v", err)
	}
	enc, _ := wireMap["bodyEncoding"].(string)
	bodyStr, _ := wireMap["body"].(string)
	var gotBytes []byte
	if enc == "base64" {
		gotBytes, err = base64.StdEncoding.DecodeString(bodyStr)
		if err != nil {
			t.Fatalf("decode base64 body: %v", err)
		}
	} else {
		gotBytes = []byte(bodyStr)
	}
	if !bytes.Equal(gotBytes, rawLatin1) {
		t.Fatalf("A6 BUG: non-UTF-8 body corrupted across JSON wire: want %x, got %x (bodyEncoding=%q)", rawLatin1, gotBytes, enc)
	}
}

func TestBatchTotalBodyBudgetAndServerConcurrencyLimit(t *testing.T) {
	// Three 7 MiB pages = 21 MiB total > 20 MiB Hub reply cap unless bounded by total batch body budget!
	sevenMiB := "<html>" + strings.Repeat("A", (7<<20)-13) + "</html>"
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("content-type", "text/html")
		_, _ = w.Write([]byte(sevenMiB))
	}))

	res := c.Run(context.Background(), []Request{
		{ID: "p1", URL: "http://a.budget.test/1", Kind: classify.KindPage},
		{ID: "p2", URL: "http://b.budget.test/2", Kind: classify.KindPage},
		{ID: "p3", URL: "http://c.budget.test/3", Kind: classify.KindPage},
	}, Options{IncludeBody: true, MaxBytes: 8 << 20, Concurrency: 1})

	totalRetained := len(res[0].Body) + len(res[1].Body) + len(res[2].Body)
	if totalRetained > 18<<20 {
		t.Fatalf("A9 BUG: batch retained %d bytes in memory (> 18 MiB budget), risking OOM and Hub 413", totalRetained)
	}
	if !res[2].Truncated || !res[2].BodyOmitted || res[2].Body != "" {
		t.Fatalf("expected 3rd 7 MiB page marked Truncated+BodyOmitted with empty Body, got truncated=%v omitted=%v len=%d",
			res[2].Truncated, res[2].BodyOmitted, len(res[2].Body))
	}

	// Verify HTTP server caps concurrent /fetch calls at MaxConcurrentServerCalls (503 server_busy on overflow).
	gate := make(chan struct{})
	var entered atomic.Int32
	allEntered := make(chan struct{})
	originSlow := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if entered.Add(1) == MaxConcurrentServerCalls {
			close(allEntered)
		}
		<-gate
		w.Header().Set("content-type", "text/html")
		_, _ = w.Write([]byte("<html>ok</html>"))
	}))
	defer originSlow.Close()
	slowAddr := originSlow.Listener.Addr().String()
	slowTLS := originSlow.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	slowTLS.InsecureSkipVerify = true
	slowTr := &http.Transport{
		TLSClientConfig: slowTLS,
		DialContext: func(ctx context.Context, n, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, n, slowAddr)
		},
	}
	slowCrawler := NewCrawler(slowTr, PublicHTTPS, DefaultUserAgent, slog.New(slog.NewTextHandler(io.Discard, nil)))
	slowCrawler.Sleep = func(context.Context, time.Duration) error { return nil }
	apiSrv := httptest.NewServer(NewAuthenticatedHandler(slowCrawler, PublicHTTPS, ""))
	defer apiSrv.Close()

	var wg sync.WaitGroup
	for i := 0; i < MaxConcurrentServerCalls; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			payload := fmt.Sprintf(`{"requests":[{"id":"%d","url":"https://s%d.example.com/","kind":"page"}]}`, n, n)
			resp, err := http.Post(apiSrv.URL+"/fetch", "application/json", strings.NewReader(payload))
			if err == nil {
				_ = resp.Body.Close()
			}
		}(i)
	}
	<-allEntered

	overflowResp, err := http.Post(apiSrv.URL+"/fetch", "application/json", strings.NewReader(`{"requests":[{"id":"over","url":"https://over.example.com/","kind":"page"}]}`))
	if err != nil {
		t.Fatalf("overflow POST /fetch: %v", err)
	}
	_ = overflowResp.Body.Close()
	close(gate)
	wg.Wait()

	if overflowResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected HTTP 503 server_busy when >%d concurrent /fetch calls arrive, got %d", MaxConcurrentServerCalls, overflowResp.StatusCode)
	}
}

func TestPermanentSSRFErrorNotRetriedAndBackoffHasQuarterFloor(t *testing.T) {
	var dials atomic.Int32
	tr := &http.Transport{
		DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			dials.Add(1)
			return nil, politeness.CheckPublicPeerAddress("127.0.0.1:443")
		},
	}
	c := NewCrawler(tr, PublicHTTPS, DefaultUserAgent, slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.Sleep = func(context.Context, time.Duration) error { return nil }
	c.SetRobotsBypassHosts([]string{"rebind.example.com"})
	res := c.Run(context.Background(), []Request{
		{ID: "ssrf", URL: "https://rebind.example.com/", Kind: classify.KindPage},
	}, Options{Retries: 3, RespectRobots: Bool(false)})
	if dials.Load() != 1 || res[0].Attempts != 1 {
		t.Fatalf("A11 BUG: permanent SSRF refusal was retried %d times (attempts=%d), want 1", dials.Load(), res[0].Attempts)
	}

	// Verify backoff has a >= 25% floor even when Jitter returns 0.
	c502, sleeps := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	c502.Jitter = func(time.Duration) time.Duration { return 0 }
	_ = c502.Run(context.Background(), []Request{
		{ID: "b1", URL: "http://backoff.test/", Kind: classify.KindPage},
	}, Options{Retries: 1})
	if len(sleeps.all) == 0 || sleeps.all[0] < 250*time.Millisecond {
		t.Fatalf("A11 BUG: zero-jitter retry backoff slept %v, want >= 250ms floor", sleeps.all)
	}
}

func TestAuthenticatedHandlerFloorsPauseMs(t *testing.T) {
	c, sleeps := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body><main>ok</main></body></html>"))
	}))
	c.Jitter = func(time.Duration) time.Duration { return 0 }
	h := NewAuthenticatedHandler(c, func(*url.URL) error { return nil }, "")
	body := `{"options":{"pauseMs":1},"requests":[{"id":"1","url":"http://pace.test/a","kind":"page"},{"id":"2","url":"http://pace.test/b","kind":"page"}]}`
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/fetch", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /fetch status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var maxSleep time.Duration
	for _, d := range sleeps.all {
		if d > maxSleep {
			maxSleep = d
		}
	}
	if maxSleep < 900*time.Millisecond {
		t.Fatalf("POST /fetch with pauseMs:1 must enforce >= 1000ms pacing floor, got sleeps=%v", sleeps.all)
	}
}

func TestScrapeLlmsTxtCompanionMarkdownAndRobotsGuard(t *testing.T) {
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain")
			if r.Host == "blocked-llms.test" {
				_, _ = w.Write([]byte("User-agent: *\nDisallow: /llms.txt\nDisallow: /.well-known/llms.txt\n"))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case "/llms.txt":
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			_, _ = w.Write([]byte("# Docs Portal\n> Fast technical reference.\n\n## Guides\n- [Install Guide](/guide/install.md): CLI setup\n- [Full Reference](/llms-full.txt): Everything\n"))
		case "/guide/install.md":
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			_, _ = w.Write([]byte("# Install Guide\n\nRun `edgefetch --version` to verify the static Go binary.\n"))
		case "/guide/install":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html><head><title>Install</title></head><body><nav>noisy chrome</nav><main><h1>HTML Fallback</h1><p>Browser copy.</p></main></body></html>"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	results := c.Run(context.Background(), []Request{
		{
			ID:      "s1",
			URL:     "http://docs.test/guide/install",
			Kind:    classify.KindScrape,
			Formats: []string{"markdown", "links"},
		},
		{
			ID:      "s2",
			URL:     "http://blocked-llms.test/guide/install",
			Kind:    classify.KindScrape,
			Formats: []string{"markdown"},
		},
		{
			ID:      "bad-hdr",
			URL:     "http://docs.test/guide/install",
			Kind:    classify.KindScrape,
			Headers: map[string]string{"Cookie": "session=secret"},
		},
	}, Options{PauseMs: 5})

	if results[0].Outcome != classify.OutcomeOK || results[0].Llms == nil || !results[0].Llms.Found || !results[0].Llms.UsedCompanionMd {
		t.Fatalf("expected llms.txt discovery + companion .md upgrade, got: %+v (llms=%+v)", results[0], results[0].Llms)
	}
	if !strings.Contains(results[0].Markdown, "edgefetch --version") {
		t.Fatalf("expected companion markdown content, got: %q", results[0].Markdown)
	}
	if results[1].Outcome != classify.OutcomeOK || results[1].Llms == nil || results[1].Llms.Found {
		t.Fatalf("robots.txt Disallow:/llms.txt must block llms.txt fetch cleanly while still scraping allowed HTML page: %+v", results[1].Llms)
	}
	if !strings.Contains(results[1].Markdown, "HTML Fallback") || strings.Contains(results[1].Markdown, "noisy chrome") {
		t.Fatalf("expected clean main-content HTML->Markdown fallback when llms.txt is disallowed, got: %q", results[1].Markdown)
	}
	if results[2].Outcome != classify.OutcomeError || !strings.Contains(results[2].Problem, "not permitted") {
		t.Fatalf("expected forbidden Cookie header to be rejected, got: %+v", results[2])
	}
}

func TestRenderModeAutoPreChecksRobotsAndPDFExtraction(t *testing.T) {
	var cdpNavigations atomic.Int32
	cdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
				ID        int64           `json:"id"`
				SessionID string          `json:"sessionId"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
			}
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			send := func(v any) {
				b, _ := json.Marshal(v)
				_ = conn.Write(r.Context(), websocket.MessageText, b)
			}
			switch req.Method {
			case "Target.createBrowserContext":
				send(map[string]any{"id": req.ID, "result": map[string]any{"browserContextId": "bc-1"}})
			case "Target.createTarget":
				send(map[string]any{"id": req.ID, "result": map[string]any{"targetId": "tgt-1"}})
			case "Target.attachToTarget":
				send(map[string]any{"id": req.ID, "result": map[string]any{"sessionId": "s-1"}})
			case "Page.createIsolatedWorld":
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"executionContextId": 42}})
			case "Page.navigate":
				cdpNavigations.Add(1)
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"frameId": "f-1"}})
				send(map[string]any{"sessionId": req.SessionID, "method": "Network.responseReceived", "params": map[string]any{"type": "Document", "frameId": "f-1", "response": map[string]any{"status": 200}}})
				send(map[string]any{"sessionId": req.SessionID, "method": "Page.loadEventFired", "params": map[string]any{}})
			case "Runtime.evaluate":
				docJSON, _ := json.Marshal(map[string]string{
					"url":  "http://spa.test/app",
					"html": "<html><head><title>Hydrated SPA</title></head><body><main><h1>Client Rendered Inventory</h1></main></body></html>",
				})
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"result": map[string]any{"type": "string", "value": string(docJSON)}}})
			default:
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{}})
			}
		}
	}))
	defer cdpSrv.Close()

	browserCheckPage, err := os.ReadFile("../classify/testdata/browser_check_meb_verify.html")
	if err != nil {
		t.Fatal(err)
	}
	var checkHits atomic.Int32
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /blocked-render\n"))
		case "/check", "/check-503":
			checkHits.Add(1)
			w.Header().Set("Content-Type", "text/html")
			if r.URL.Path == "/check-503" {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
			_, _ = w.Write([]byte(strings.Replace(string(browserCheckPage), "<body>", `<body><div id="root"></div>`, 1)))
		case "/app":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<!doctype html><html><head><script type="module" src="/main.js"></script></head><body><div id="root"></div></body></html>`))
		case "/manual.pdf":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("%PDF-1.7\n1 0 obj << /Length 48 >>\nstream\nBT /F1 12 Tf 72 712 Td (Battery Spec 720Wh) Tj ET\nendstream\nendobj\n" + pdfPageObjects + "%%EOF"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	mockR := browser.NewRemoteRenderer("ws://"+strings.TrimPrefix(cdpSrv.URL, "http://"), nil, DefaultUserAgent)
	c.SetRenderer(mockR)
	defer c.Close()

	out := c.Run(context.Background(), []Request{
		{ID: "blocked", URL: "http://spa.test/blocked-render", Kind: classify.KindRender, WaitForMs: 10},
		{ID: "spa", URL: "http://spa.test/app", Kind: classify.KindScrape, RenderMode: "auto", WaitForMs: 10, DiscoverLlms: Bool(false)},
		{ID: "pdf", URL: "http://spa.test/manual.pdf", Kind: classify.KindPDF},
		// A browser-check page looks like an empty app shell, but it is a challenge: no render and no retry.
		{ID: "check", URL: "http://check.test/check", Kind: classify.KindScrape, RenderMode: "auto", WaitForMs: 10, DiscoverLlms: Bool(false)},
		{ID: "check-503", URL: "http://check503.test/check-503", Kind: classify.KindScrape, RenderMode: "auto", WaitForMs: 10, DiscoverLlms: Bool(false)},
	}, Options{PauseMs: 5, Retries: 2})

	for _, res := range out[3:] {
		if res.Outcome != classify.OutcomeChallenge || res.WAF == nil || res.Rendered {
			t.Fatalf("expected a final challenge for %s, got: %+v", res.ID, res)
		}
	}
	if checkHits.Load() != 2 {
		t.Fatalf("expected one request per challenged URL, got %d for 2 URLs", checkHits.Load())
	}

	if out[0].Outcome != classify.OutcomeError || !strings.Contains(out[0].Problem, "robots.txt disallowed") {
		t.Fatalf("expected robots.txt to block KindRender before launching browser, got: %+v", out[0])
	}
	if !out[1].Rendered || !strings.Contains(out[1].Markdown, "Client Rendered Inventory") {
		t.Fatalf("expected RenderMode=auto to upgrade SPA shell to hydrated Markdown, got: %+v", out[1])
	}
	if cdpNavigations.Load() != 1 {
		t.Fatalf("expected exactly 1 CDP navigation (blocked-render must never reach CDP), got %d", cdpNavigations.Load())
	}
	if out[2].Outcome != classify.OutcomeOK || !strings.Contains(out[2].Markdown, "Battery Spec 720Wh") {
		t.Fatalf("expected PDF extraction in KindPDF, got: %+v", out[2])
	}
}

func TestRobotsFollowsMultiHopRedirectsAndBlocksSSRFRedirect(t *testing.T) {
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Host {
		case "aventon.test":
			if r.URL.Path == "/robots.txt" {
				w.Header().Set("Location", "http://www.aventon.test/robots.txt")
				w.WriteHeader(http.StatusMovedPermanently)
				return
			}
			if r.URL.Path == "/products.json" {
				w.Header().Set("Location", "http://www.aventon.test/products.json")
				w.WriteHeader(http.StatusMovedPermanently)
				return
			}
		case "www.aventon.test":
			if r.URL.Path == "/robots.txt" {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("User-agent: *\nDisallow: /checkout\n"))
				return
			}
			if r.URL.Path == "/products.json" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"products":[{"id":1,"title":"Aventure.2"}]}`))
				return
			}
		case "ssrf-robots.test":
			if r.URL.Path == "/robots.txt" {
				w.Header().Set("Location", "http://127.0.0.1/robots.txt")
				w.WriteHeader(http.StatusFound)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	c.allow = func(u *url.URL) error {
		if u.Hostname() == "127.0.0.1" {
			return fmt.Errorf("refusing connection to non-public IP 127.0.0.1")
		}
		return nil
	}

	out := c.Run(context.Background(), []Request{
		{ID: "aventon", URL: "http://aventon.test/products.json", Kind: classify.KindFeed},
		{ID: "blocked-path", URL: "http://aventon.test/checkout", Kind: classify.KindPage},
		{ID: "ssrf", URL: "http://ssrf-robots.test/products.json", Kind: classify.KindFeed},
	}, Options{PauseMs: 1, IncludeBody: true})

	if out[0].Outcome != classify.OutcomeOK || !strings.Contains(out[0].Body, "Aventure.2") {
		t.Fatalf("expected apex -> www robots.txt 301 redirect to succeed and fetch products.json, got: %+v", out[0])
	}
	if out[1].Outcome != classify.OutcomeSkip || !strings.Contains(out[1].Problem, "robots.txt disallowed /checkout") {
		t.Fatalf("expected redirected robots.txt rules to block /checkout, got: %+v", out[1])
	}
	if out[2].Outcome != classify.OutcomeStop || !strings.Contains(out[2].Problem, "robots.txt disallowed redirect target") {
		t.Fatalf("expected SSRF robots.txt redirect to fail closed, got: %+v", out[2])
	}
}

// pdfPageObjects makes object 1 of a PDF the content of its only page.
const pdfPageObjects = "2 0 obj << /Type /Catalog /Pages 3 0 R >> endobj\n3 0 obj << /Type /Pages /Kids [4 0 R] >> endobj\n4 0 obj << /Type /Page /Contents 1 0 R /Resources << /Font << /F1 << /Subtype /Type1 /BaseFont /Helvetica >> >> >> >> endobj\ntrailer << /Root 2 0 R >>\n"

func TestStreamingLargePDFExceedingMaxBytesExtractsMarkdownWithoutTruncation(t *testing.T) {
	// Build a valid ~1.5 MiB PDF while setting Options.MaxBytes = 64 KiB + EDGEFETCH_MAX_PDF_BYTES = 4 MiB so
	// in-memory HTML buffering would fail at 64 KiB while PDF streaming honors EDGEFETCH_MAX_PDF_BYTES.
	t.Setenv("EDGEFETCH_MAX_PDF_BYTES", "4194304")
	var pdfBuf strings.Builder
	pdfBuf.WriteString("%PDF-1.7\n1 0 obj << /Length 64 >>\nstream\nBT /F1 12 Tf 72 712 Td (GOTRAX Porter Torque Spec 45 Nm) Tj ET\nendstream\nendobj\n" + pdfPageObjects)
	pdfBuf.WriteString("%DiagramPadding ")
	pdfBuf.WriteString(strings.Repeat("0123456789ABCDEF", 96*1024)) // +1.5 MiB binary diagram padding
	pdfBuf.WriteString("\n%%EOF\n")
	largePDF := []byte(pdfBuf.String())

	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.WriteHeader(http.StatusNotFound)
		case "/GOTRAX_Porter_User_Manual.pdf":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write(largePDF)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	out := c.Run(context.Background(), []Request{
		{ID: "manual", URL: "http://manuals.test/GOTRAX_Porter_User_Manual.pdf", Kind: classify.KindScrape, Formats: []string{"markdown"}},
	}, Options{PauseMs: 1, MaxBytes: 64 * 1024, IncludeBody: true})

	if out[0].Outcome != classify.OutcomeOK {
		t.Fatalf("expected 1.5 MiB PDF with EDGEFETCH_MAX_PDF_BYTES=4MiB to stream to /tmp without truncation, got: %+v", out[0])
	}
	if out[0].Bytes != len(largePDF) {
		t.Fatalf("expected raw PDF byte count %d, got %d", len(largePDF), out[0].Bytes)
	}
	if out[0].SHA256 == "" {
		t.Fatalf("expected raw PDF SHA256 to be populated")
	}
	if !strings.Contains(out[0].Markdown, "GOTRAX Porter Torque Spec 45 Nm") {
		t.Fatalf("expected extracted PDF markdown, got %q", out[0].Markdown)
	}
	if len(out[0].Body) >= 4096 || !strings.HasPrefix(out[0].ContentType, "text/markdown") {
		t.Fatalf("expected compact text/markdown Body for R2 upload (len=%d, ct=%q)", len(out[0].Body), out[0].ContentType)
	}

	// When EDGEFETCH_MAX_PDF_BYTES is unset, an explicit caller Options.MaxBytes != DefaultMaxBytes caps PDF
	// streaming, whereas default Options{} uses the 64 MiB streaming ceiling!
	t.Setenv("EDGEFETCH_MAX_PDF_BYTES", "")
	cappedOut := c.Run(context.Background(), []Request{
		{ID: "manual-capped", URL: "http://manuals.test/GOTRAX_Porter_User_Manual.pdf", Kind: classify.KindScrape},
	}, Options{PauseMs: 1, MaxBytes: 64 * 1024})
	if !cappedOut[0].Truncated || cappedOut[0].Outcome != classify.OutcomeTooLarge {
		t.Fatalf("M2: expected explicit Options.MaxBytes=64KiB to cap streaming PDF when env is unset, got: %+v", cappedOut[0])
	}
	defaultOut := c.Run(context.Background(), []Request{
		{ID: "manual-default", URL: "http://manuals.test/GOTRAX_Porter_User_Manual.pdf", Kind: classify.KindScrape},
	}, Options{PauseMs: 1})
	if defaultOut[0].Outcome != classify.OutcomeOK {
		t.Fatalf("expected default Options{} to stream 1.5 MiB PDF under 64 MiB cap, got: %+v", defaultOut[0])
	}
}

func TestPostJsonAndTransientRobotsRetry(t *testing.T) {
	var robotsCalls atomic.Int32
	var receivedMethod string
	var receivedCT string
	var receivedBody string

	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			attempt := robotsCalls.Add(1)
			if attempt == 1 {
				// Simulate a transient TCP reset / EOF on the first /robots.txt probe.
				if hj, ok := w.(http.Hijacker); ok {
					conn, _, err := hj.Hijack()
					if err == nil {
						_ = conn.Close()
						return
					}
				}
			}
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
		case "/wday/cxs/acme/Careers/jobs":
			receivedMethod = r.Method
			receivedCT = r.Header.Get("Content-Type")
			b, _ := io.ReadAll(r.Body)
			receivedBody = string(b)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"total":1,"jobPostings":[{"title":"Solutions Architect"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	out := c.Run(context.Background(), []Request{
		{
			ID:          "wday-post",
			URL:         "http://workday.test/wday/cxs/acme/Careers/jobs",
			Method:      "POST",
			RequestBody: `{"appliedFacets":{},"limit":20,"offset":0,"searchText":"Architect"}`,
			ContentType: "application/json",
			Kind:        classify.KindJSON,
		},
	}, Options{PauseMs: 1, IncludeBody: true})

	if robotsCalls.Load() != 2 {
		t.Fatalf("expected transient /robots.txt failure to retry once (2 calls), got %d", robotsCalls.Load())
	}
	if out[0].Outcome != classify.OutcomeOK {
		t.Fatalf("expected POST CXS request to succeed after /robots.txt retry, got: %+v", out[0])
	}
	if receivedMethod != "POST" || receivedCT != "application/json" || !strings.Contains(receivedBody, `"searchText":"Architect"`) {
		t.Fatalf("unexpected POST payload: method=%q ct=%q body=%q", receivedMethod, receivedCT, receivedBody)
	}
	if out[0].Timing.RobotsMs < 0 {
		t.Fatalf("expected Timing.RobotsMs to be recorded, got: %+v", out[0].Timing)
	}
}

func TestAgenticWebMarkdownForAgentsContentSignalsHTTP402AndLogRedaction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Host {
		case "md-origin.test":
			if r.URL.Path == "/robots.txt" {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("User-agent: *\nContent-Signal: search=yes, ai-input=yes, ai-train=no\nAllow: /\n"))
				return
			}
			if r.URL.Path == "/llms.txt" || r.URL.Path == "/.well-known/llms.txt" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if strings.Contains(r.Header.Get("Accept"), "text/markdown") {
				w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
				_, _ = w.Write([]byte("# Markdown for Agents\n\nPreserves `<T>` generic and email ops@example.com without HTML stripping.\n"))
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html><body><main><h1>HTML Fallback</h1></main></body></html>"))

		case "signal-blocked.test":
			if r.URL.Path == "/robots.txt" {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("User-agent: *\nContent-Signal: search=yes, ai-input=no, ai-train=no\nAllow: /\n"))
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>should never be fetched</html>"))

		case "signal-specific-allow.test":
			if r.URL.Path == "/robots.txt" {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("User-agent: *\nContent-Signal: ai-input=no\nDisallow: /\n\nUser-agent: edgefetch\nContent-Signal: ai-input=yes\nAllow: /\n"))
				return
			}
			w.Header().Set("Content-Type", "text/markdown")
			_, _ = w.Write([]byte("# Allowed Specific Agent\n"))

		case "x402.test":
			if r.URL.Path == "/robots.txt" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = w.Write([]byte(`{"x402Version":1,"accepts":[{"scheme":"exact","maxAmountRequired":"2000"}]}`))

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	addr := srv.Listener.Addr().String()
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}
	c := NewCrawler(tr, func(*url.URL) error { return nil }, DefaultUserAgent, slog.New(slog.NewJSONHandler(&logBuf, nil)))
	c.Sleep = func(context.Context, time.Duration) error { return nil }
	defer c.Close()

	res := c.Run(context.Background(), []Request{
		{ID: "g1-scrape", URL: "http://md-origin.test/post?api_key=LOG_SECRET_123#frag", Kind: classify.KindScrape, RedactPII: true, DiscoverLlms: Bool(false)},
		{ID: "g1-page", URL: "http://md-origin.test/page", Kind: classify.KindPage, Formats: []string{"markdown"}},
		{ID: "g2-blocked", URL: "http://signal-blocked.test/article", Kind: classify.KindScrape},
		{ID: "g2-allowed", URL: "http://signal-specific-allow.test/article", Kind: classify.KindPage, Formats: []string{"markdown"}},
		{ID: "g3-pay-1", URL: "http://x402.test/paid-1?token=PAY_SECRET_456#frag2", Kind: classify.KindScrape},
		{ID: "g3-pay-2", URL: "http://x402.test/paid-2", Kind: classify.KindScrape},
	}, Options{PauseMs: 1, Retries: 2})

	if res[0].Outcome != classify.OutcomeOK || res[0].ContentSource != "origin-markdown" {
		t.Fatalf("G1: expected KindScrape origin-markdown ok, got: %+v", res[0])
	}
	if !strings.Contains(res[0].Markdown, "`<T>`") || strings.Contains(res[0].Markdown, "ops@example.com") {
		t.Fatalf("G1: expected raw Markdown preserved + PII redacted, got: %q", res[0].Markdown)
	}
	if res[1].Outcome != classify.OutcomeOK || res[1].ContentSource != "origin-markdown" {
		t.Fatalf("G1: expected KindPage 200 text/markdown accepted as OutcomeOK + origin-markdown, got: %+v", res[1])
	}
	if res[2].Outcome != classify.OutcomeError || res[2].Problem != "disallowed by /robots.txt Content-Signal: ai-input=no" {
		t.Fatalf("G2: expected Content-Signal: ai-input=no block problem, got: %+v", res[2])
	}
	if res[3].Outcome != classify.OutcomeOK || !strings.Contains(res[3].Markdown, "Allowed Specific Agent") {
		t.Fatalf("G2: expected specific edgefetch User-agent group to override wildcard Content-Signal, got: %+v", res[3])
	}
	if res[4].Outcome != classify.OutcomePaymentRequired || res[4].Attempts != 1 || res[4].Problem != "http 402 payment required" {
		t.Fatalf("G3: expected HTTP 402 to return payment_required without retry, got: %+v", res[4])
	}
	if res[5].Outcome != classify.OutcomeNotTried {
		t.Fatalf("G3: expected HTTP 402 to stop remaining host batch requests, got: %+v", res[5])
	}

	// Verify RedactEmbeddedURLs and structured crawl logs strip query strings, fragments, and user:pass@ (including
	// malformed URLs with < > brackets).
	scrubbed := RedactEmbeddedURLs(`Get "https://alice:s3cr3t@host.example.com/p?api_key=TOP_SECRET_999#frag": timeout`)
	if scrubbed != `Get "https://host.example.com/p": timeout` {
		t.Fatalf("M11: RedactEmbeddedURLs = %q", scrubbed)
	}
	malformedScrubbed := RedactEmbeddedURLs(`parse "https://al<ic>e:s3[cr]3t@host.example.com/p?tok=SECRET": invalid character`)
	if strings.Contains(malformedScrubbed, "s3[cr]3t") || strings.Contains(malformedScrubbed, "SECRET") || !strings.Contains(malformedScrubbed, "https://host.example.com/p") {
		t.Fatalf("expected malformed URL credentials scrubbed, got %q", malformedScrubbed)
	}
	for _, quotedErr := range []string{
		fmt.Sprintf("Get %q: dial tcp: connection refused", `https://host.example/p?a="x"&api_key=QSECRET_1`),
		fmt.Sprintf("Get %q: dial tcp: connection refused", `https://host.example/p?q=a b&api_key=QSECRET_2`),
		fmt.Sprintf("Get %q: dial tcp: connection refused", `https://host.example/p?q=a\b&api_key=QSECRET_3`),
		fmt.Sprintf("Get %q: dial tcp: connection refused", `https://user:pa"ss-QSECRET_4@host.example/p`),
		`parse "https://host.example/p?api_key=QSECRET_5\x00": net/url: invalid control character in URL`,
	} {
		red := RedactEmbeddedURLs(quotedErr)
		if strings.Contains(red, "QSECRET_") || !strings.Contains(red, `"https://host.example/p"`) {
			t.Fatalf("expected strconv.Quote URL secret scrubbed from %q, got %q", quotedErr, red)
		}
	}
	if strings.Contains(logBuf.String(), "LOG_SECRET_123") || strings.Contains(logBuf.String(), "PAY_SECRET_456") || strings.Contains(res[5].Problem, "PAY_SECRET_456") {
		t.Fatalf("M11: query secret leaked into logs or host-stop problem: logs=%s problem=%q", logBuf.String(), res[5].Problem)
	}
}

func TestRobotsRFC9309RedirectLimitCacheControlAnd1MiBCap(t *testing.T) {
	var sixRedirHops atomic.Int32
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Host {
		case "six-redir.test":
			if strings.HasPrefix(r.URL.Path, "/robots") {
				hop := sixRedirHops.Add(1)
				w.Header().Set("Location", fmt.Sprintf("http://six-redir.test/robots-%d", hop))
				w.WriteHeader(http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>allowed after >5 valid redirects</html>"))

		case "five-redir.test":
			switch r.URL.Path {
			case "/robots.txt":
				http.Redirect(w, r, "/r1", http.StatusFound)
			case "/r1":
				http.Redirect(w, r, "/r2", http.StatusFound)
			case "/r2":
				http.Redirect(w, r, "/r3", http.StatusFound)
			case "/r3":
				http.Redirect(w, r, "/r4", http.StatusFound)
			case "/r4":
				http.Redirect(w, r, "/r5", http.StatusFound)
			case "/r5":
				w.Header().Set("Cache-Control", "public, max-age=120")
				_, _ = w.Write([]byte("User-agent: *\nDisallow: /locked\n"))
			default:
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte("<html>page</html>"))
			}

		case "six-redir-ssrf.test":
			switch r.URL.Path {
			case "/robots.txt":
				http.Redirect(w, r, "/s1", http.StatusFound)
			case "/s1":
				http.Redirect(w, r, "/s2", http.StatusFound)
			case "/s2":
				http.Redirect(w, r, "/s3", http.StatusFound)
			case "/s3":
				http.Redirect(w, r, "/s4", http.StatusFound)
			case "/s4":
				http.Redirect(w, r, "/s5", http.StatusFound)
			case "/s5":
				w.Header().Set("Location", "http://127.0.0.1/robots.txt")
				w.WriteHeader(http.StatusFound)
			}

		case "pad-540k.test":
			if r.URL.Path == "/robots.txt" {
				w.Header().Set("Cache-Control", "max-age=5")
				_, _ = w.Write([]byte("User-agent: *\n" + strings.Repeat("# 0123456789abcdef0123456789abcdef\n", 16000) + "Disallow: /after-540k\n"))
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>should be blocked</html>"))

		case "cut-1mib.test":
			if r.URL.Path == "/robots.txt" {
				// Construct a >1 MiB robots.txt where byte 1,048,576 cuts "Disallow: /public-internal-only" mid-token as "Disallow: /pub".
				header := "User-agent: *\nDisallow: /admin\n"
				partialPrefix := "Disallow: /pub"
				padNeeded := politeness.RobotsMaxBytes - len(header) - len(partialPrefix)
				padLine := "# " + strings.Repeat("x", 61) + "\n" // 64 bytes per comment line
				var sb strings.Builder
				sb.Grow(politeness.RobotsMaxBytes + 64)
				sb.WriteString(header)
				for sb.Len()+len(padLine) <= len(header)+padNeeded {
					sb.WriteString(padLine)
				}
				if rem := (politeness.RobotsMaxBytes - len(partialPrefix)) - sb.Len(); rem > 0 {
					if rem == 1 {
						sb.WriteByte('\n')
					} else {
						sb.WriteByte('#')
						sb.WriteString(strings.Repeat("y", rem-2))
						sb.WriteByte('\n')
					}
				}
				sb.WriteString("Disallow: /public-internal-only\n")
				_, _ = w.Write([]byte(sb.String()))
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>public ok</html>"))

		case "exact-1mib.test":
			if r.URL.Path == "/robots.txt" {
				// File is EXACTLY politeness.RobotsMaxBytes (1 MiB) with no trailing newline — nothing was truncated,
				// so the final Disallow: /exact-private rule MUST be preserved!
				head, last := "User-agent: *\nAllow: /\n", "Disallow: /exact-private"
				exactBody := head + strings.Repeat("#", politeness.RobotsMaxBytes-len(head)-len(last)-1) + "\n" + last
				_, _ = w.Write([]byte(exactBody))
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>exact</html>"))
		}
	}))
	c.allow = func(u *url.URL) error {
		if u.Hostname() == "127.0.0.1" {
			return fmt.Errorf("refusing connection to non-public IP 127.0.0.1")
		}
		return nil
	}
	fixedNow := time.Unix(1_750_000_000, 0)
	c.Now = func() time.Time { return fixedNow }

	out := c.Run(context.Background(), []Request{
		{ID: "six", URL: "http://six-redir.test/page", Kind: classify.KindPage},
		{ID: "five", URL: "http://five-redir.test/locked", Kind: classify.KindPage},
		{ID: "ssrf6", URL: "http://six-redir-ssrf.test/page", Kind: classify.KindPage},
		{ID: "pad", URL: "http://pad-540k.test/after-540k", Kind: classify.KindPage},
		{ID: "cut-pub", URL: "http://cut-1mib.test/public/docs", Kind: classify.KindPage},
		{ID: "cut-adm", URL: "http://cut-1mib.test/admin/panel", Kind: classify.KindPage},
		{ID: "exact-priv", URL: "http://exact-1mib.test/exact-private/doc", Kind: classify.KindPage},
	}, Options{PauseMs: 1})

	if out[0].Outcome != classify.OutcomeOK || sixRedirHops.Load() != 6 {
		t.Fatalf("RFC 9309 §2.3.1.2: >5 valid public redirects on /robots.txt must be unavailable (allow all after 6 hops), got hops=%d res=%+v", sixRedirHops.Load(), out[0])
	}
	if out[1].Outcome != classify.OutcomeSkip {
		t.Fatalf("expected 5th redirect /robots.txt Disallow: /locked enforced, got %+v", out[1])
	}
	if exp := c.hostStateFor("five-redir.test").CachedRobots(fixedNow).ExpiresAt; !exp.Equal(fixedNow.Add(120 * time.Second)) {
		t.Fatalf("expected Cache-Control max-age=120s honored, got %v", exp.Sub(fixedNow))
	}
	if out[2].Outcome != classify.OutcomeStop || !strings.HasPrefix(out[2].Problem, "robots_unreachable: ") {
		t.Fatalf("expected SSRF redirect on hop 5 to fail closed with robots_unreachable prefix, got %+v", out[2])
	}
	if out[3].Outcome != classify.OutcomeSkip {
		t.Fatalf("expected 540 KiB /robots.txt rule enforced under 1 MiB cap, got %+v", out[3])
	}
	if exp := c.hostStateFor("pad-540k.test").CachedRobots(fixedNow).ExpiresAt; !exp.Equal(fixedNow.Add(60 * time.Second)) {
		t.Fatalf("expected Cache-Control max-age=5 clamped to 60s floor, got %v", exp.Sub(fixedNow))
	}
	if out[4].Outcome != classify.OutcomeOK {
		t.Fatalf("truncated partial line at 1 MiB boundary became bogus Disallow:/pub prefix rule: %+v", out[4])
	}
	if out[5].Outcome != classify.OutcomeSkip {
		t.Fatalf("expected intact earlier Disallow: /admin rule to remain enforced, got %+v", out[5])
	}
	if out[6].Outcome != classify.OutcomeSkip {
		t.Fatalf("expected exact 1 MiB /robots.txt final Disallow: /exact-private rule preserved, got %+v", out[6])
	}
}

func TestHimiwayCallerDeadlineDoesNotPoisonRobotsCache(t *testing.T) {
	var robotsHits atomic.Int32
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			robotsHits.Add(1)
			time.Sleep(60 * time.Millisecond)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>himiway ok</html>"))
	}))

	// 1. Pre-cancelled context must abort immediately WITHOUT touching network or poisoning HostState.
	cancelledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	_ = c.Run(cancelledCtx, []Request{{ID: "pre", URL: "http://himiway.test/bikes", Kind: classify.KindPage}}, Options{})
	if c.hostStateFor("himiway.test").CachedRobots(c.Now()) != nil || robotsHits.Load() != 0 {
		t.Fatalf("pre-cancelled context must not fetch or cache robots.txt (hits=%d)", robotsHits.Load())
	}

	// 2. Caller context expiring mid-flight (25ms < 60ms robots latency) must NOT abort /robots.txt or poison cache!
	shortCtx, cancelShort := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancelShort()
	_ = c.Run(shortCtx, []Request{{ID: "c1", URL: "http://himiway.test/bikes", Kind: classify.KindPage}}, Options{})

	cached := c.hostStateFor("himiway.test").CachedRobots(c.Now())
	if cached == nil || cached.Distressed {
		t.Fatalf("Himiway bug: expiring caller deadline poisoned HostState robots cache: %+v", cached)
	}

	// Next caller immediately succeeds using the clean cached /robots.txt without another /robots.txt round-trip!
	res2 := c.Run(context.Background(), []Request{{ID: "c2", URL: "http://himiway.test/bikes", Kind: classify.KindPage}}, Options{PauseMs: 1})
	if res2[0].Outcome != classify.OutcomeOK || robotsHits.Load() != 1 {
		t.Fatalf("expected second caller to succeed with cached robots (hits=%d, res=%+v)", robotsHits.Load(), res2[0])
	}
}

func TestThreeStrikesAdaptive429BackoffCooldownAndKindAuto(t *testing.T) {
	var recoverCalls, threeStrikeCalls, deadlineCalls atomic.Int32
	c, sleeps := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch r.Host {
		case "recover429.test":
			n := recoverCalls.Add(1)
			if n == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			if n == 2 {
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>recovered on strike 3</html>"))

		case "out429.test":
			threeStrikeCalls.Add(1)
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)

		case "deadline429.test":
			deadlineCalls.Add(1)
			w.Header().Set("Retry-After", "20")
			w.WriteHeader(http.StatusTooManyRequests)

		case "auto-kind.test":
			switch r.URL.Path {
			case "/api.json":
				w.Header().Set("Content-Type", "application/problem+json")
				_, _ = w.Write([]byte(`{"status":200}`))
			case "/feed.xml":
				w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
				_, _ = w.Write([]byte(`<rss version="2.0"></rss>`))
			case "/readme.txt":
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("plain text"))
			}
		}
	}))

	// 1. Strike 1 (429 no Retry-After -> 4s+0.5s=4.5s) + Strike 2 (429 Retry-After:2 -> 2s+250ms+250ms=2.5s) -> Strike 3 200 OK!
	recRes := c.Run(context.Background(), []Request{
		{ID: "rec", URL: "http://recover429.test/items", Kind: classify.KindPage},
	}, Options{PauseMs: 1})
	if recRes[0].Outcome != classify.OutcomeOK || recRes[0].Attempts != 3 || recoverCalls.Load() != 3 {
		t.Fatalf("expected 429 recovery on Strike 3, got %+v (calls=%d)", recRes[0], recoverCalls.Load())
	}
	if len(sleeps.all) != 2 || sleeps.all[0] != 4500*time.Millisecond || sleeps.all[1] != 2500*time.Millisecond {
		t.Fatalf("unexpected adaptive 429 sleeps: %v", sleeps.all)
	}

	// 2. 3 strikes and you're out: stops at exactly 3 attempts with Status 429 and RetryAfterMs=3000.
	outRes := c.Run(context.Background(), []Request{
		{ID: "out", URL: "http://out429.test/items", Kind: classify.KindPage},
	}, Options{PauseMs: 1})
	if outRes[0].Status != http.StatusTooManyRequests || outRes[0].Outcome != classify.OutcomeRateLimited || outRes[0].Attempts != 3 || outRes[0].RetryAfterMs != 3000 || threeStrikeCalls.Load() != 3 {
		t.Fatalf("expected 3 strikes and out (429 rate_limited, RetryAfterMs=3000), got %+v", outRes[0])
	}

	// 3. Deadline guard: Retry-After: 20 exceeds 5s caller deadline -> breaks on Strike 1 without sleeping!
	sleeps.all = nil
	dlCtx, dlCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dlCancel()
	dlRes := c.Run(dlCtx, []Request{
		{ID: "dl", URL: "http://deadline429.test/items", Kind: classify.KindPage},
	}, Options{PauseMs: 1})
	if dlRes[0].Status != http.StatusTooManyRequests || dlRes[0].Attempts != 1 || dlRes[0].RetryAfterMs != 20000 || len(sleeps.all) != 0 || deadlineCalls.Load() != 1 {
		t.Fatalf("expected deadline guard to break on Strike 1 with 0 sleeps, got %+v (sleeps=%v)", dlRes[0], sleeps.all)
	}

	// 4. Concurrent caller whose Acquire expires while host is cooling down from 429 gets Status 429 + RetryAfterMs!
	hs := c.hostStateFor("deadline429.test")
	_ = hs.Acquire(context.Background())
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer waitCancel()
	cdRes := c.Run(waitCtx, []Request{
		{ID: "cd", URL: "http://deadline429.test/other", Kind: classify.KindPage},
	}, Options{PauseMs: 1})
	hs.Release()
	if cdRes[0].Status != http.StatusTooManyRequests || cdRes[0].Outcome != classify.OutcomeRateLimited || cdRes[0].RetryAfterMs <= 0 || !strings.Contains(cdRes[0].Problem, "HTTP 429 host cooling down") {
		t.Fatalf("expected cooling-down host Acquire timeout to report 429 + RetryAfterMs, got %+v", cdRes[0])
	}

	// 5. KindAuto == true (and empty Kind == "") accepts JSON, RSS/XML, and text/plain as OutcomeOK.
	autoRes := c.Run(context.Background(), []Request{
		{ID: "a1", URL: "http://auto-kind.test/api.json", Kind: classify.KindPage, KindAuto: true},
		{ID: "a2", URL: "http://auto-kind.test/feed.xml", Kind: ""},
		{ID: "a3", URL: "http://auto-kind.test/readme.txt", Kind: classify.KindPage, KindAuto: true},
	}, Options{PauseMs: 1, IncludeBody: true})
	for idx, r := range autoRes {
		if r.Outcome != classify.OutcomeOK {
			t.Fatalf("KindAuto request %d failed: %+v", idx, r)
		}
	}
}

func TestCuratedSafeResponseHeadersAndWarmUp(t *testing.T) {
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Server", "  cloudflare  ")
		w.Header().Set("X-Powered-By", "Next.js")
		w.Header().Set("X-Shopify-Stage", "production")
		w.Header().Set("Link", strings.Repeat("L", 700))
		w.Header().Set("Set-Cookie", "sid=TOP_SECRET_SESSION_COOKIE; HttpOnly")
		w.Header().Set("X-Internal-Secret", "do-not-expose")
		_, _ = w.Write([]byte("<html><body>ok</body></html>"))
	}))
	c.SetRenderer(browser.NewRemoteRenderer("ws://127.0.0.1:1", nil, DefaultUserAgent))
	defer c.Close()

	if err := c.WarmUp(context.Background()); err != nil {
		t.Fatalf("WarmUp failed: %v", err)
	}
	var uninit Crawler
	if err := uninit.WarmUp(context.Background()); err == nil {
		t.Fatal("expected uninitialized Crawler.WarmUp to fail")
	}

	res := c.Run(context.Background(), []Request{
		{ID: "hdrs", URL: "http://shop.test/products", Kind: classify.KindPage},
	}, Options{PauseMs: 1})
	if len(res) != 1 || res[0].Outcome != classify.OutcomeOK {
		t.Fatalf("expected OutcomeOK, got %+v", res)
	}
	hdrs := res[0].ResponseHeaders
	if hdrs["server"] != "cloudflare" || hdrs["x-powered-by"] != "Next.js" || hdrs["x-shopify-stage"] != "production" {
		t.Fatalf("expected curated response headers, got %+v", hdrs)
	}
	if len(hdrs["link"]) != 512 {
		t.Fatalf("expected Link header capped at 512 bytes, got %d", len(hdrs["link"]))
	}
	if _, leaked := hdrs["set-cookie"]; leaked {
		t.Fatalf("SECURITY: Set-Cookie must never appear in ResponseHeaders: %+v", hdrs)
	}
	if _, leaked := hdrs["x-internal-secret"]; leaked {
		t.Fatalf("unexpected non-allowlisted header in ResponseHeaders: %+v", hdrs)
	}
}

// A robots.txt that never ends costs its five seconds once, and the page is read. Rules that arrived count.
func TestRobotsThatNeverEndsDoesNotBlockThePage(t *testing.T) {
	var robotsHits atomic.Int32
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			robotsHits.Add(1)
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /private\nDisallow: /pa"))
			flusher, _ := w.(http.Flusher)
			if flusher != nil {
				flusher.Flush()
			}
			ticker := time.NewTicker(200 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-r.Context().Done():
					return
				case <-ticker.C:
					_, _ = w.Write([]byte("#"))
					if flusher != nil {
						flusher.Flush()
					}
				}
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<html>ok</html>"))
	}))

	start := time.Now()
	res := c.Run(context.Background(), []Request{
		{ID: "tarpit-1", URL: "http://tarpit-robots.test/page", Kind: classify.KindPage},
	}, Options{PauseMs: 1})
	elapsed := time.Since(start)

	if len(res) != 1 || res[0].Outcome != classify.OutcomeOK {
		t.Fatalf("the page must be read when /robots.txt never ends, got %+v", res)
	}
	if robotsHits.Load() != 1 {
		t.Fatalf("expected zero retries on /robots.txt tarpit timeout, got %d hits", robotsHits.Load())
	}
	if elapsed < 4500*time.Millisecond || elapsed > 6500*time.Millisecond {
		t.Fatalf("expected /robots.txt tarpit bounded to ~5s RobotsTimeout, took %v", elapsed)
	}

	// The next pages do not wait for the file again.
	start2 := time.Now()
	res2 := c.Run(context.Background(), []Request{
		{ID: "tarpit-2", URL: "http://tarpit-robots.test/page2", Kind: classify.KindPage},
		{ID: "tarpit-3", URL: "http://tarpit-robots.test/private/a", Kind: classify.KindPage},
	}, Options{PauseMs: 1})
	elapsed2 := time.Since(start2)
	if len(res2) != 2 || res2[0].Outcome != classify.OutcomeOK || res2[1].Outcome != classify.OutcomeSkip || robotsHits.Load() != 1 || elapsed2 > 3*time.Second {
		t.Fatalf("hits=%d, elapsed=%v, res=%+v", robotsHits.Load(), elapsed2, res2)
	}
}

func TestExecuteCallWithTraceBrowserRenderAndBotAuthSpans(t *testing.T) {
	cdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		var writeMu sync.Mutex
		send := func(v any) {
			b, _ := json.Marshal(v)
			writeMu.Lock()
			_ = conn.Write(r.Context(), websocket.MessageText, b)
			writeMu.Unlock()
		}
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
			switch req.Method {
			case "Target.createBrowserContext":
				send(map[string]any{"id": req.ID, "result": map[string]any{"browserContextId": "bc-crawl"}})
			case "Target.createTarget":
				send(map[string]any{"id": req.ID, "result": map[string]any{"targetId": "tgt-crawl"}})
			case "Target.attachToTarget":
				send(map[string]any{"id": req.ID, "result": map[string]any{"sessionId": "s-crawl"}})
			case "Page.createIsolatedWorld":
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"executionContextId": 42}})
			case "Page.navigate":
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"frameId": "f-crawl"}})
				send(map[string]any{"sessionId": req.SessionID, "method": "Network.responseReceived", "params": map[string]any{"type": "Document", "frameId": "f-crawl", "response": map[string]any{"status": 200}}})
				send(map[string]any{"sessionId": req.SessionID, "method": "Page.loadEventFired", "params": map[string]any{}})
			case "Runtime.evaluate":
				docJSON, _ := json.Marshal(map[string]string{
					"url":  "http://spa.test/app?token=SECRET_CRAWL_TOKEN#frag",
					"html": "<html><head><title>Hydrated SPA</title></head><body><main><h1>Hydrated SPA</h1><p>Browser render span verified.</p></main></body></html>",
				})
				send(map[string]any{
					"id":        req.ID,
					"sessionId": req.SessionID,
					"result":    map[string]any{"result": map[string]any{"type": "string", "value": string(docJSON)}},
				})
			default:
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{}})
			}
		}
	}))
	defer cdpSrv.Close()

	var (
		mu        sync.Mutex
		rawBodies []string
	)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		rawBodies = append(rawBodies, string(b))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	newCollectorExp := func(svc string) *otel.Exporter {
		return otel.NewExporterFromEnv(func(k string) string {
			if k == "OTEL_EXPORTER_OTLP_ENDPOINT" {
				return collector.URL
			}
			return ""
		}, svc, "2.7.0", collector.Client().Transport)
	}

	var sawSigned atomic.Bool
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" || r.URL.Path == "/llms.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Signature") != "" && r.Header.Get("Signature-Input") != "" {
			sawSigned.Store(true)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body><div id="root"></div><script type="module" src="/app.js"></script></body></html>`))
	}))

	// Verify order-independent wiring: SetRenderer BEFORE SetOtelExporter, and vice-versa.
	c.SetRenderer(browser.NewRemoteRenderer("ws://"+strings.TrimPrefix(cdpSrv.URL, "http://"), func(*url.URL) error { return nil }, DefaultUserAgent))
	exp := newCollectorExp("edgefetch-crawl-test")
	c.SetOtelExporter(exp)

	kp, err := botauth.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	signer, err := botauth.NewSigner(kp.PrivateKeySeedB64URL, "https://bot.example.com/.well-known/http-message-signatures-directory")
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	c.SetBotSigner(signer)

	silentLog := slog.New(slog.NewJSONHandler(io.Discard, nil))
	const callerTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	const callerSpanID = "00f067aa0ba902b7"
	hdr := http.Header{}
	hdr.Set("Traceparent", "00-"+callerTraceID+"-"+callerSpanID+"-01")

	// 1. KindScrape (RenderMode: "auto") + botSigner -> batch -> fetch.scrape (bot_auth.signed=true) -> browser.render
	rep1 := ExecuteCallWithTrace(context.Background(), c, FetchCall{
		MaxSeconds: 20,
		Options:    Options{PauseMs: 1, RespectRobots: Bool(true)},
		Requests: []Request{{
			ID:         "spa-auto",
			URL:        "http://spa.test/app?token=SECRET_CRAWL_TOKEN#frag",
			Kind:       classify.KindScrape,
			RenderMode: "auto",
		}},
	}, hdr, silentLog, nil)
	if len(rep1.Results) != 1 || rep1.Results[0].Outcome != classify.OutcomeOK || !rep1.Results[0].Rendered {
		t.Fatalf("expected auto-rendered SPA result, got %+v", rep1.Results)
	}
	if !sawSigned.Load() {
		t.Fatal("expected HTTP request signed with RFC 9421 Signature headers")
	}

	// 2. KindRender -> batch -> fetch.render -> browser.render (no bot_auth.signed because no HTTP hop)
	rep2 := ExecuteCallWithTrace(context.Background(), c, FetchCall{
		MaxSeconds: 20,
		Options:    Options{PauseMs: 1, RespectRobots: Bool(true)},
		Requests: []Request{{
			ID:         "explicit-render",
			URL:        "http://spa.test/app?token=SECRET_RENDER#frag",
			Kind:       classify.KindRender,
			RenderMode: "always",
		}},
	}, hdr, silentLog, nil)
	if len(rep2.Results) != 1 || rep2.Results[0].Outcome != classify.OutcomeOK {
		t.Fatalf("expected KindRender result ok, got %+v", rep2.Results)
	}

	// 3. KindScrape without botSigner -> no bot_auth.signed
	c.SetBotSigner(nil)
	rep3 := ExecuteCallWithTrace(context.Background(), c, FetchCall{
		MaxSeconds: 20,
		Options:    Options{PauseMs: 1, RespectRobots: Bool(true)},
		Requests: []Request{{
			ID:         "unsigned-scrape",
			URL:        "http://spa.test/app",
			Kind:       classify.KindScrape,
			RenderMode: "off",
		}},
	}, hdr, silentLog, nil)
	if len(rep3.Results) != 1 || rep3.Results[0].Outcome != classify.OutcomeOK {
		t.Fatalf("expected unsigned scrape ok, got %+v", rep3.Results)
	}

	// 4. Unsampled traceparent (-00) emits 0 spans
	unsampledHdr := http.Header{}
	unsampledHdr.Set("Traceparent", "00-dddddddddddddddddddddddddddddddd-4444444444444444-00")
	_ = ExecuteCallWithTrace(context.Background(), c, FetchCall{
		MaxSeconds: 20,
		Options:    Options{PauseMs: 1, RespectRobots: Bool(true)},
		Requests: []Request{{
			ID:         "unsampled",
			URL:        "http://spa.test/app",
			Kind:       classify.KindRender,
			RenderMode: "always",
		}},
	}, unsampledHdr, silentLog, nil)

	_ = c.Close()

	mu.Lock()
	combined := strings.Join(rawBodies, "\n")
	mu.Unlock()

	if strings.Contains(combined, "SECRET_CRAWL_TOKEN") || strings.Contains(combined, "SECRET_RENDER") || strings.Contains(combined, "dddddddddddddddddddddddddddddddd") {
		t.Fatalf("SECURITY/SAMPLING: secret or unsampled trace leaked into OTLP output:\n%s", combined)
	}

	type parsedSpan struct {
		TraceID      string `json:"traceId"`
		SpanID       string `json:"spanId"`
		ParentSpanID string `json:"parentSpanId"`
		Name         string `json:"name"`
		StartUnix    string `json:"startTimeUnixNano"`
		EndUnix      string `json:"endTimeUnixNano"`
		Attributes   []struct {
			Key   string         `json:"key"`
			Value map[string]any `json:"value"`
		} `json:"attributes"`
	}
	var allSpans []parsedSpan
	for _, body := range rawBodies {
		var p struct {
			ResourceSpans []struct {
				ScopeSpans []struct {
					Spans []parsedSpan `json:"spans"`
				} `json:"scopeSpans"`
			} `json:"resourceSpans"`
		}
		_ = json.Unmarshal([]byte(body), &p)
		for _, rs := range p.ResourceSpans {
			for _, ss := range rs.ScopeSpans {
				allSpans = append(allSpans, ss.Spans...)
			}
		}
	}

	var batches, fetchScrapes, fetchRenders, browserRenders []parsedSpan
	hasAttr := func(sp parsedSpan, k string) (any, bool) {
		for _, a := range sp.Attributes {
			if a.Key == k {
				if v, ok := a.Value["boolValue"]; ok {
					return v, true
				}
				if v, ok := a.Value["stringValue"]; ok {
					return v, true
				}
			}
		}
		return nil, false
	}
	for _, sp := range allSpans {
		if sp.TraceID != callerTraceID {
			t.Fatalf("unexpected traceId %q (want %q) on %q", sp.TraceID, callerTraceID, sp.Name)
		}
		switch sp.Name {
		case "edgefetch.go.batch":
			batches = append(batches, sp)
		case "edgefetch.go.fetch.scrape":
			fetchScrapes = append(fetchScrapes, sp)
		case "edgefetch.go.fetch.render":
			fetchRenders = append(fetchRenders, sp)
		case "edgefetch.browser.render":
			browserRenders = append(browserRenders, sp)
		}
	}
	if len(batches) != 3 || len(fetchScrapes) != 2 || len(fetchRenders) != 1 || len(browserRenders) != 2 {
		t.Fatalf("unexpected span counts: batches=%d fetchScrapes=%d fetchRenders=%d browserRenders=%d",
			len(batches), len(fetchScrapes), len(fetchRenders), len(browserRenders))
	}

	// Check bot_auth.signed present on signed scrape, absent on unsigned scrape & explicit KindRender
	signedCount := 0
	fetchByID := make(map[string]parsedSpan)
	for _, fs := range fetchScrapes {
		fetchByID[fs.SpanID] = fs
		if v, ok := hasAttr(fs, "bot_auth.signed"); ok && v == true {
			signedCount++
		}
	}
	if signedCount != 1 {
		t.Fatalf("expected exactly 1 edgefetch.go.fetch.scrape with bot_auth.signed=true, got %d", signedCount)
	}
	if _, ok := hasAttr(fetchRenders[0], "bot_auth.signed"); ok {
		t.Fatal("expected KindRender without HTTP hop not to carry bot_auth.signed")
	}
	fetchByID[fetchRenders[0].SpanID] = fetchRenders[0]

	// Check each edgefetch.browser.render is parented under its fetch span and bounded within [fetchStart, fetchEnd]
	for _, br := range browserRenders {
		parent, ok := fetchByID[br.ParentSpanID]
		if !ok {
			t.Fatalf("expected edgefetch.browser.render parentSpanId=%q to match an edgefetch.go.fetch.* span", br.ParentSpanID)
		}
		if br.StartUnix < parent.StartUnix || br.EndUnix > parent.EndUnix {
			t.Fatalf("expected render [%s..%s] inside fetch [%s..%s]", br.StartUnix, br.EndUnix, parent.StartUnix, parent.EndUnix)
		}
		if uVal, ok := hasAttr(br, "url.full"); !ok || uVal != "http://spa.test/app" {
			t.Fatalf("expected sanitized url.full on browser.render, got %v (ok=%v)", uVal, ok)
		}
	}

	// Verify reverse setter order: SetOtelExporter BEFORE SetRenderer also propagates exporter to renderer.
	t.Run("SetOtelExporterBeforeSetRenderer", func(t *testing.T) {
		mu.Lock()
		beforeCount := len(rawBodies)
		mu.Unlock()

		c2, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		exp2 := newCollectorExp("edgefetch-crawl-test-order")
		c2.SetOtelExporter(exp2)
		c2.SetRenderer(browser.NewRemoteRenderer("ws://"+strings.TrimPrefix(cdpSrv.URL, "http://"), func(*url.URL) error { return nil }, DefaultUserAgent))

		rep := ExecuteCallWithTrace(context.Background(), c2, FetchCall{
			MaxSeconds: 20,
			Options:    Options{PauseMs: 1, RespectRobots: Bool(true)},
			Requests: []Request{{
				ID:         "reverse-order-render",
				URL:        "http://spa.test/app?token=SECRET_ORDER#frag",
				Kind:       classify.KindRender,
				RenderMode: "always",
			}},
		}, hdr, silentLog, nil)
		if len(rep.Results) != 1 || rep.Results[0].Outcome != classify.OutcomeOK {
			t.Fatalf("expected KindRender ok, got %+v", rep.Results)
		}
		_ = c2.Close()

		mu.Lock()
		newBodies := append([]string(nil), rawBodies[beforeCount:]...)
		mu.Unlock()
		if strings.Contains(strings.Join(newBodies, "\n"), "SECRET_ORDER") {
			t.Fatal("SECURITY: query secret leaked in SetOtelExporterBeforeSetRenderer OTLP output")
		}

		var fetchID, renderParent string
		for _, body := range newBodies {
			var p struct {
				ResourceSpans []struct {
					ScopeSpans []struct {
						Spans []parsedSpan `json:"spans"`
					} `json:"scopeSpans"`
				} `json:"resourceSpans"`
			}
			_ = json.Unmarshal([]byte(body), &p)
			for _, rs := range p.ResourceSpans {
				for _, ss := range rs.ScopeSpans {
					for _, sp := range ss.Spans {
						if sp.Name == "edgefetch.go.fetch.render" {
							fetchID = sp.SpanID
						}
						if sp.Name == "edgefetch.browser.render" {
							renderParent = sp.ParentSpanID
						}
					}
				}
			}
		}
		if fetchID == "" || renderParent != fetchID {
			t.Fatalf("expected edgefetch.browser.render parented under edgefetch.go.fetch.render when SetOtelExporter precedes SetRenderer; fetchID=%q renderParent=%q",
				fetchID, renderParent)
		}
	})
}

func TestRedactAll30VectorsLinearSpeed429HoldCapAndRobotsPathNorm(t *testing.T) {
	uerr := func(raw string) string { return (&url.Error{Op: "Get", URL: raw, Err: io.EOF}).Error() }
	jsonWrap := func(s string) string {
		b, _ := json.Marshal(map[string]string{"problem": s})
		return string(b)
	}

	// 1. All 30 redaction vectors (ws/wss, unquoted spaces/quotes/backslashes/tabs, slash-in-userinfo,
	//    matrix params, JSON-escaped \/, percent-encoded %3A%2F%2F, nested %q, unterminated quotes, inline token).
	cases := []string{
		uerr("wss://host.example/agent/ws?token=SECRET-01"),
		uerr("ws://user:SECRET-02@host.example/ws"),
		"redirect to https://host.example/cb?next=1 2&code=SECRET-03 failed",
		"redirect to https://host.example/cb?a=\"q\"&code=SECRET-04 failed",
		"Location: https://host.example/cb?a=1\\&code=SECRET-05",
		uerr("https://host.example/reset/SECRET-06/confirm?x=1"),
		uerr("https://host.example/p#access_token=SECRET-07"),
		uerr("https://host.example/p?a=#b&api_key=SECRET-08"),
		uerr("https://user:pa@ss-SECRET-09@host.example/p"),
		uerr("https://user:pa/ss-SECRET-10@host.example/p"),
		uerr("https://user:pa?ss-SECRET-11@host.example/p"),
		uerr("https://user:pa#ss-SECRET-12@host.example/p"),
		jsonWrap(uerr("https://host.example/p?q=a b&api_key=SECRET-13")),
		fmt.Sprintf("%q", uerr("https://host.example/p?q=a\"b&api_key=SECRET-14")),
		fmt.Sprintf("outer: %q", fmt.Sprintf("%q", uerr("https://host.example/p?q=a b&api_key=SECRET-15"))),
		"Get \"https://host.example/p?api_key=SECRET-16",
		"Get \"https://host.example/p?q=a b&api_key=SECRET-17",
		"Get \"https://host.example/p?q=a\\\" then space &api_key=SECRET-18",
		"lookup https://host.example/p?x=1\tapi_key=SECRET-19",
		"Get \"HTTPS://host.example/p?api_key=SECRET-20\": EOF; retry of \"hTTp://h2.example/q?t=SECRET-21 x\"",
		"see http://[::1]:8080/p?k=SECRET-22, http://host.example/p;jsessionid=SECRET-23?x=1",
		"blob:https://host.example/uuid?tok=SECRET-24 data:text/html,https://host.example/?k=SECRET-25",
		`https:\/\/host.example\/p?api_key=SECRET-26`,
		"url=https%3A%2F%2Fhost.example%2Fp%3Fapi_key%3DSECRET-27",
		"Get \"https://host.example/p?q=\u2028api_key=SECRET-28\": EOF",
		"<a href='https://host.example/p?api_key=SECRET-29'>",
		"Get \"https://host.example/p\": remote said: token SECRET-30 invalid",
		"//host.example/p?token=SECRET-31",
		"ftp://user:SECRET-32@host.example/pub",
	}
	for idx, in := range cases {
		out := RedactEmbeddedURLs(in)
		if strings.Contains(out, "SECRET-") {
			t.Fatalf("SECURITY (REDACT6 #%d): secret leaked!\n  in = %s\n  out= %s", idx+1, in, out)
		}
	}

	// 2. Linear O(N) anti-O(N^2) guard on 4 MiB inputs (quoted URL, 174k unterminated quotes, 4 MiB backslashes).
	_ = testRaceSlowdown
	const n = 4 << 20
	long := "Get \"https://host.example/p?" + strings.Repeat("a=b&", n/4) + "api_key=SECRET\": EOF"
	t0 := time.Now()
	o1 := RedactEmbeddedURLs(long)
	if d := time.Since(t0); strings.Contains(o1, "SECRET") || d > 5*time.Second {
		t.Fatalf("4 MiB quoted URL redaction: leak=%v elapsed=%v", strings.Contains(o1, "SECRET"), d)
	}
	many := strings.Repeat("\"https://h.example/p?k=S ", n/24)
	t0 = time.Now()
	o2 := RedactEmbeddedURLs(many)
	if d := time.Since(t0); strings.Contains(o2, "k=S") || d > 5*time.Second {
		t.Fatalf("4 MiB unterminated URLs redaction: leak=%v elapsed=%v", strings.Contains(o2, "k=S"), d)
	}
	esc := "\"https://h.example/p?" + strings.Repeat(`\\`, n/2)
	t0 = time.Now()
	o3 := RedactEmbeddedURLs(esc)
	if d := time.Since(t0); len(o3) > 64 || d > 5*time.Second {
		t.Fatalf("4 MiB backslash URL redaction: len=%d elapsed=%v", len(o3), d)
	}

	// 3. 429 hold cap: Retry-After > 30s (e.g. 99999s) returns immediately on Strike 1 with 0 inline sleeps,
	//    while recording full 300000ms host cooldown; and dot-segment URLs cannot bypass Disallow: /private.
	var pageHits, holdHits atomic.Int32
	c, sleeps := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Host {
		case "hold429.test":
			if r.URL.Path == "/robots.txt" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			holdHits.Add(1)
			w.Header().Set("Retry-After", "99999")
			w.WriteHeader(http.StatusTooManyRequests)
		case "norm.test":
			if r.URL.Path == "/robots.txt" {
				_, _ = w.Write([]byte("User-agent: *\nDisallow: /private\n"))
				return
			}
			pageHits.Add(1)
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>should not be fetched</html>"))
		}
	}))

	holdRes := c.Run(context.Background(), []Request{
		{ID: "h1", URL: "http://hold429.test/items", Kind: classify.KindPage},
	}, Options{PauseMs: 1})
	if holdRes[0].Status != http.StatusTooManyRequests || holdRes[0].Attempts != 1 || holdHits.Load() != 1 || holdRes[0].RetryAfterMs != 300000 || len(sleeps.all) != 0 {
		t.Fatalf("expected Retry-After: 99999 to stop on Strike 1 with 0 inline sleeps and 300000ms cooldown, got %+v (sleeps=%v)", holdRes[0], sleeps.all)
	}

	for _, rawPath := range []string{"/./private/x", "//private/x", "/%2e/private/x", "/public/../private/x"} {
		nr := c.Run(context.Background(), []Request{
			{ID: "n", URL: "http://norm.test" + rawPath, Kind: classify.KindPage},
		}, Options{PauseMs: 1})
		if nr[0].Outcome != classify.OutcomeSkip || pageHits.Load() != 0 {
			t.Fatalf("SECURITY: path %q bypassed Disallow: /private: %+v (pageHits=%d)", rawPath, nr[0], pageHits.Load())
		}
	}
}

func TestHTTP402And429OverMaxBytesCapAndRobotsTimeoutClamp(t *testing.T) {
	var payHits, rateHits atomic.Int32
	oversized := strings.Repeat("P", 16384)
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch r.Host {
		case "pay402.test":
			payHits.Add(1)
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Payment-Required", "x402")
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = w.Write([]byte(oversized))
		case "over429.test":
			rateHits.Add(1)
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(oversized))
		}
	}))
	if politeness.RobotsTimeout <= 0 || politeness.RobotsTimeout > politeness.MaxRobotsFetchTimeout {
		t.Fatalf("expected RobotsTimeout (%s) <= MaxRobotsFetchTimeout (%s)", politeness.RobotsTimeout, politeness.MaxRobotsFetchTimeout)
	}

	// 1. HTTP 402 with body > MaxBytes MUST preserve OutcomePaymentRequired (402) and halt subsequent same-host items!
	payRes := c.Run(context.Background(), []Request{
		{ID: "p1", URL: "http://pay402.test/article-1", Kind: classify.KindPage},
		{ID: "p2", URL: "http://pay402.test/article-2", Kind: classify.KindPage},
	}, Options{PauseMs: 1, MaxBytes: 1024})
	if len(payRes) != 2 {
		t.Fatalf("expected 2 results, got %d", len(payRes))
	}
	if payRes[0].Status != http.StatusPaymentRequired || payRes[0].Outcome != classify.OutcomePaymentRequired {
		t.Fatalf("expected HTTP 402 over MaxBytes to preserve OutcomePaymentRequired, got %+v", payRes[0])
	}
	if payHits.Load() != 1 || payRes[1].Outcome != classify.OutcomeNotTried || !strings.Contains(payRes[1].Problem, "payment_required") {
		t.Fatalf("expected 402 StopsHost to halt second same-host request without hitting origin (hits=%d, p2=%+v)", payHits.Load(), payRes[1])
	}

	// 2. HTTP 429 with body > MaxBytes MUST preserve 429 Retry-After handling rather than body-cap skip!
	r429 := c.Run(context.Background(), []Request{
		{ID: "r1", URL: "http://over429.test/items", Kind: classify.KindPage},
	}, Options{PauseMs: 1, MaxBytes: 1024})
	if r429[0].Status != http.StatusTooManyRequests || r429[0].Outcome != classify.OutcomeRateLimited || r429[0].RetryAfterMs != 60000 {
		t.Fatalf("expected HTTP 429 over MaxBytes to preserve 429 cooldown rate_limited, got %+v", r429[0])
	}
}

func TestPaymentRequiredPopulatesPaymentHeadersOnlyOn402(t *testing.T) {
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Payment-Required", "eyJ4NDAyVmVyc2lvbiI6MSwiYXNzZXQiOiJVU0RDIn0=")
		w.Header().Set("X-Payment-Required", "alt-terms")
		w.Header().Set("WWW-Authenticate", `x402 currency="USD" price="1.00 USD"`)
		w.Header().Set("Set-Cookie", "session=secret")
		switch r.URL.Path {
		case "/402":
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = w.Write([]byte(`{"error":"payment_required"}`))
		case "/200":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/403":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"forbidden"}`))
		}
	}))

	res402 := c.Run(context.Background(), []Request{
		{ID: "p402", URL: "http://x402-hdrs.test/402", Kind: classify.KindScrape},
	}, Options{PauseMs: 1})
	if len(res402) != 1 || res402[0].Status != http.StatusPaymentRequired || res402[0].Outcome != classify.OutcomePaymentRequired {
		t.Fatalf("expected 402 payment_required result, got %+v", res402)
	}
	if res402[0].PaymentHeaders["payment-required"] == "" ||
		res402[0].PaymentHeaders["x-payment-required"] != "alt-terms" ||
		res402[0].PaymentHeaders["www-authenticate"] != `x402 currency="USD" price="1.00 USD"` {
		t.Fatalf("expected all three payment headers on HTTP 402, got %+v", res402[0].PaymentHeaders)
	}
	if _, leaked := res402[0].PaymentHeaders["set-cookie"]; leaked {
		t.Fatalf("SECURITY: Set-Cookie must never appear in PaymentHeaders: %+v", res402[0].PaymentHeaders)
	}
	if _, leaked := res402[0].ResponseHeaders["set-cookie"]; leaked {
		t.Fatalf("SECURITY: Set-Cookie must never appear in ResponseHeaders: %+v", res402[0].ResponseHeaders)
	}

	resOther := c.Run(context.Background(), []Request{
		{ID: "p200", URL: "http://x402-ok.test/200", Kind: classify.KindScrape},
		{ID: "p403", URL: "http://x402-forbid.test/403", Kind: classify.KindScrape},
	}, Options{PauseMs: 1})
	for _, r := range resOther {
		if r.PaymentHeaders != nil {
			t.Fatalf("expected nil PaymentHeaders on HTTP %d, got %+v", r.Status, r.PaymentHeaders)
		}
	}
}

func TestNXDOMAINNotFound404AndSSRFBlockedMetadata(t *testing.T) {
	// 1. NXDOMAIN on /robots.txt AND direct page fetch -> OutcomeDNSNotFound ("dns_not_found"),
	//    Status 0, Problem "domain does not exist (DNS NXDOMAIN)", zero 127.0.0.11:53 leak, zero retries!
	var nxDials, timeoutDials atomic.Int32
	dnsTr := &http.Transport{
		DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
			host, _, _ := net.SplitHostPort(addr)
			switch host {
			case "nx-robots.invalid":
				nxDials.Add(1)
				return nil, &net.DNSError{
					Err:        "no such host",
					Name:       host,
					Server:     "127.0.0.11:53",
					IsNotFound: true,
				}
			case "nx-direct.invalid":
				nxDials.Add(1)
				return nil, fmt.Errorf("lookup %s on 127.0.0.11:53: no such host", host)
			case "dns-timeout.invalid":
				timeoutDials.Add(1)
				return nil, &net.DNSError{
					Err:       "read udp 172.17.0.2:49152->127.0.0.11:53: i/o timeout",
					Name:      host,
					Server:    "127.0.0.11:53",
					IsTimeout: true,
				}
			case "rebind-ssrf.invalid":
				return nil, politeness.CheckPublicPeerAddress("169.254.169.254:443")
			default:
				return nil, io.EOF
			}
		},
	}
	cDNS := NewCrawler(dnsTr, PublicHTTPS, DefaultUserAgent, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	cDNS.Sleep = func(context.Context, time.Duration) error { return nil }
	cDNS.SetRobotsBypassHosts([]string{"nx-direct.invalid"})
	defer cDNS.Close()

	nxRobotsRes := cDNS.Run(context.Background(), []Request{
		{ID: "nx-1", URL: "https://nx-robots.invalid/page1", Kind: classify.KindScrape},
		{ID: "nx-2", URL: "https://nx-robots.invalid/page2", Kind: classify.KindPage},
	}, Options{PauseMs: 1, Retries: 2})
	for idx, r := range nxRobotsRes {
		if r.Outcome != classify.OutcomeDNSNotFound || r.Status != 0 || r.Problem != "domain does not exist (DNS NXDOMAIN)" {
			t.Fatalf("nxRobotsRes[%d] = %+v, want dns_not_found", idx, r)
		}
		if strings.Contains(r.Problem, "robots_unreachable") || strings.Contains(r.Problem, "127.0.0.11") {
			t.Fatalf("SECURITY/UX: NXDOMAIN leaked robots_unreachable or resolver IP: %+v", r)
		}
	}
	if nxDials.Load() != 1 {
		t.Fatalf("expected NXDOMAIN on /robots.txt to dial once and cache without retry, got %d dials", nxDials.Load())
	}

	nxDirectRes := cDNS.Run(context.Background(), []Request{
		{ID: "nx-dir", URL: "https://nx-direct.invalid/doc", Kind: classify.KindPage},
	}, Options{PauseMs: 1, Retries: 2, RespectRobots: Bool(false)})
	if nxDirectRes[0].Outcome != classify.OutcomeDNSNotFound || nxDirectRes[0].Status != 0 || nxDirectRes[0].Problem != "domain does not exist (DNS NXDOMAIN)" {
		t.Fatalf("expected direct NXDOMAIN -> dns_not_found, got %+v", nxDirectRes[0])
	}

	// A DNS timeout is the page's own failure, with the resolver address taken out: 127.0.0.11:53 and 172.17.0.2!
	toRes := cDNS.Run(context.Background(), []Request{
		{ID: "dns-to", URL: "https://dns-timeout.invalid/doc", Kind: classify.KindPage},
	}, Options{PauseMs: 1})
	if toRes[0].Outcome != classify.OutcomeError || strings.Contains(toRes[0].Problem, "robots") {
		t.Fatalf("DNS timeout: got %+v", toRes[0])
	}
	if strings.Contains(toRes[0].Problem, "127.0.0.11") || strings.Contains(toRes[0].Problem, "172.17.0.2") || !strings.Contains(toRes[0].Problem, "[redacted-resolver]:53") {
		t.Fatalf("SECURITY: DNS timeout leaked internal resolver IP: %q", toRes[0].Problem)
	}

	// DNS-rebinding to 169.254.169.254 -> OutcomeBlockedSSRF + BlockedReason: "ssrf"
	rebindRes := cDNS.Run(context.Background(), []Request{
		{ID: "rebind", URL: "https://rebind-ssrf.invalid/latest/meta-data/", Kind: classify.KindScrape},
	}, Options{PauseMs: 1, Retries: 2})
	if rebindRes[0].Outcome != classify.OutcomeBlockedSSRF || rebindRes[0].BlockedReason != "ssrf" || rebindRes[0].Status != 0 || rebindRes[0].Problem != "blocked by SSRF policy: non-public target address" {
		t.Fatalf("expected DNS rebinding SSRF block metadata, got %+v", rebindRes[0])
	}

	// 2. HTTP 404 -> OutcomeNotFound ("not_found"), HTTP 410 -> OutcomeGone ("gone"), and 302 -> 169.254.169.254 SSRF redirect block with ZERO body leak!
	cHTTP, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.WriteHeader(http.StatusNotFound)
		case "/missing-404":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("<html>404 missing</html>"))
		case "/removed-410":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte("<html>410 gone</html>"))
		case "/redir-imds":
			w.Header().Set("Location", "http://169.254.169.254/latest/meta-data/iam/security-credentials/")
			w.WriteHeader(http.StatusFound)
			_, _ = w.Write([]byte("SECRET_REDIRECT_BODY_DO_NOT_LEAK"))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>ok</html>"))
		}
	}))
	cHTTP.allow = func(u *url.URL) error {
		if u.Hostname() == "public.example.com" {
			return nil
		}
		return PublicHTTPS(u)
	}

	batchRes := cHTTP.Run(context.Background(), []Request{
		{ID: "p404", URL: "http://public.example.com/missing-404", Kind: classify.KindPage},
		{ID: "p410", URL: "http://public.example.com/removed-410", Kind: classify.KindPage},
		{ID: "s404", URL: "http://public.example.com/missing-404", Kind: classify.KindScrape},
		{ID: "imds", URL: "http://public.example.com/redir-imds", Kind: classify.KindScrape},
		{ID: "direct-imds", URL: "http://169.254.169.254/latest/meta-data/", Kind: classify.KindScrape},
	}, Options{PauseMs: 1, IncludeBody: true})

	if batchRes[0].Outcome != classify.OutcomeNotFound || batchRes[0].Status != 404 {
		t.Fatalf("expected 404 page -> not_found, got %+v", batchRes[0])
	}
	if batchRes[1].Outcome != classify.OutcomeGone || batchRes[1].Status != 410 {
		t.Fatalf("expected 410 page -> gone, got %+v", batchRes[1])
	}
	if batchRes[2].Outcome != classify.OutcomeNotFound || batchRes[2].Status != 404 {
		t.Fatalf("expected 404 scrape -> not_found, got %+v", batchRes[2])
	}
	for _, idx := range []int{3, 4} {
		r := batchRes[idx]
		if r.Outcome != classify.OutcomeBlockedSSRF || r.BlockedReason != "ssrf" || r.Status != 0 {
			t.Fatalf("batchRes[%d] expected blocked_ssrf + blockedReason=ssrf + status=0, got %+v", idx, r)
		}
		if r.Body != "" || strings.Contains(r.Problem, "SECRET_REDIRECT_BODY") {
			t.Fatalf("SECURITY: SSRF redirect leaked raw body or internal details: %+v", r)
		}
		if r.Problem != "blocked by SSRF policy: non-public target address" {
			t.Fatalf("batchRes[%d] unexpected Problem: %q", idx, r.Problem)
		}
	}
}

func TestCrawlerUserAgentProfileAndMinIntervalPacing(t *testing.T) {
	var seenUAs []string
	var sleepLog []time.Duration
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUAs = append(seenUAs, r.URL.Host+"|"+r.URL.Path+"|"+r.Header.Get("User-Agent"))
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	c.allow = func(*url.URL) error { return nil }
	c.Jitter = func(time.Duration) time.Duration { return 0 }
	c.Sleep = func(_ context.Context, d time.Duration) error {
		sleepLog = append(sleepLog, d)
		return nil
	}

	// 1. Weather.gov host default + explicit UserAgentProfile override (robots.txt and page request both receive it)
	res := c.Run(context.Background(), []Request{
		{ID: "wx", URL: "http://api.weather.gov/points/39.7456,-97.0892", Kind: classify.KindJSON},
		{ID: "osm1", URL: "http://nominatim.openstreetmap.org/search?q=boulder", Kind: classify.KindJSON},
		{ID: "osm2", URL: "http://nominatim.openstreetmap.org/reverse?lat=40&lon=-105", Kind: classify.KindJSON},
	}, Options{PauseMs: 50, Concurrency: 1})
	for i, r := range res {
		if r.Outcome != classify.OutcomeOK {
			t.Fatalf("req %d expected OutcomeOK, got %+v", i, r)
		}
	}
	wantWxUA := allowlistedUserAgentProfiles["weather-gov"]
	wantOsmUA := allowlistedUserAgentProfiles["openstreetmap"]
	if len(seenUAs) < 4 {
		t.Fatalf("expected robots+page UAs recorded, got %v", seenUAs)
	}
	if !strings.Contains(seenUAs[0], wantWxUA) || !strings.Contains(seenUAs[1], wantWxUA) {
		t.Fatalf("expected weather.gov robots & page fetch to send %q, got %v", wantWxUA, seenUAs[:2])
	}
	if !strings.Contains(seenUAs[2], wantOsmUA) || !strings.Contains(seenUAs[3], wantOsmUA) {
		t.Fatalf("expected openstreetmap robots & page fetch to send %q, got %v", wantOsmUA, seenUAs[2:4])
	}
	hasOneSecFloor := false
	for _, d := range sleepLog {
		if d >= 1000*time.Millisecond {
			hasOneSecFloor = true
			break
		}
	}
	if !hasOneSecFloor {
		t.Fatalf("expected openstreetmap 1000ms minIntervalMs floor enforced even with PauseMs=50; sleepLog=%v", sleepLog)
	}
	// Arbitrary unallowlisted profile falls back cleanly to DefaultUserAgent
	if got := ResolveEffectiveUserAgent("EvilBot/9.0\r\nX-Injected: 1", "example.com", DefaultUserAgent); got != DefaultUserAgent {
		t.Fatalf("expected unallowlisted profile fallback to DefaultUserAgent, got %q", got)
	}
}

func TestScrapeSkipsLlmsProbesOnLongCrawlDelay(t *testing.T) {
	var llmsHits int
	c, sleeps := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain")
			if r.Host == "slow.test" {
				_, _ = w.Write([]byte("User-agent: *\nCrawl-delay: 10\n"))
				return
			}
			_, _ = w.Write([]byte("User-agent: *\nCrawl-delay: 1\n"))
		case "/llms.txt", "/.well-known/llms.txt":
			llmsHits++
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			_, _ = w.Write([]byte("# Site\n> Summary.\n\n## Docs\n- [Page](/page): page\n"))
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html><body><main><h1>Page</h1><p>Body copy.</p></main></body></html>"))
		}
	}))
	res := c.Run(context.Background(), []Request{{ID: "slow", URL: "http://slow.test/page", Kind: classify.KindScrape}}, Options{PauseMs: 5})
	if res[0].Outcome != classify.OutcomeOK || res[0].Llms == nil || res[0].Llms.Found {
		t.Fatalf("long Crawl-delay host should scrape without llms discovery: %+v (llms=%+v)", res[0], res[0].Llms)
	}
	if llmsHits != 0 {
		t.Fatalf("expected no /llms.txt probes on a Crawl-delay 10 host, got %d", llmsHits)
	}
	for _, d := range sleeps.all {
		if d >= 10*time.Second {
			t.Fatalf("scrape waited out the 10s Crawl-delay for an llms probe (sleeps=%v)", sleeps.all)
		}
	}

	res = c.Run(context.Background(), []Request{{ID: "fast", URL: "http://fast.test/page", Kind: classify.KindScrape}}, Options{PauseMs: 5})
	if res[0].Llms == nil || !res[0].Llms.Found || llmsHits == 0 {
		t.Fatalf("short Crawl-delay host should still discover llms.txt: %+v (hits=%d)", res[0].Llms, llmsHits)
	}
}

// A first-visit scrape probes /llms.txt and /.well-known/llms.txt after the page. Those small discovery GETs skip
// the between-requests pause (like the robots.txt check), so they no longer add ~1 s each; real page fetches to the
// same host are still paced.
func TestScrapeLlmsProbesSkipBetweenRequestPause(t *testing.T) {
	var probes int
	c, sleeps := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
		case "/llms.txt", "/.well-known/llms.txt":
			probes++
			http.NotFound(w, r)
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html><body><main><h1>Page</h1><p>Body copy for the page.</p></main></body></html>"))
		}
	}))
	opts := Options{PauseMs: 1000, PauseJitterMs: 0}
	res := c.Run(context.Background(), []Request{{ID: "p", URL: "http://docs.test/page", Kind: classify.KindScrape}}, opts)
	if res[0].Outcome != classify.OutcomeOK {
		t.Fatalf("scrape failed: %+v", res[0])
	}
	if probes != 2 {
		t.Fatalf("expected both llms probes, got %d", probes)
	}
	for _, d := range sleeps.all {
		if d >= 900*time.Millisecond {
			t.Fatalf("an llms probe waited a full between-requests pause (sleeps=%v)", sleeps.all)
		}
	}

	// Two real pages on one host are still at least the pause apart.
	sleeps.all = nil
	res = c.Run(context.Background(), []Request{
		{ID: "a", URL: "http://pages.test/a", Kind: classify.KindPage},
		{ID: "b", URL: "http://pages.test/b", Kind: classify.KindPage},
	}, opts)
	if res[0].Outcome != classify.OutcomeOK || res[1].Outcome != classify.OutcomeOK {
		t.Fatalf("pages failed: %+v", res)
	}
	paced := false
	for _, d := range sleeps.all {
		if d >= 900*time.Millisecond {
			paced = true
		}
	}
	if !paced {
		t.Fatalf("two pages on one host were not paced (sleeps=%v)", sleeps.all)
	}
}

// A host that redirects /llms.txt into a locale folder and rate-limits probes must cost one probe per path and no
// inline 429 waits: auxiliary fetches neither re-run llms discovery nor retry a 429.
func TestScrapeLlmsAuxiliaryFetchesNeitherRecurseNorRetry429(t *testing.T) {
	hits := map[string]int{}
	c, sleeps := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits[r.URL.Path]++
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
		case "/llms.txt":
			if r.Host == "rl.test" {
				http.NotFound(w, r)
				return
			}
			http.Redirect(w, r, "/de_de/llms.txt", http.StatusMovedPermanently)
		case "/de_de/llms.txt":
			w.Header().Set("Content-Type", "text/markdown")
			_, _ = w.Write([]byte("# Shop\n\n> Official store\n\n## Pages\n\n- [Home](http://shop.test/de_de/): start\n"))
		case "/.well-known/llms.txt":
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			if strings.HasSuffix(r.URL.Path, ".md") {
				hits["companion.md"]++
				w.Header().Set("Retry-After", "5")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html><body><main><h1>Home</h1><p>Body copy for the page.</p></main></body></html>"))
		}
	}))
	// The hub sends discoverLlms: true in the call options, which auxiliary fetches used to inherit.
	res := c.Run(context.Background(), []Request{{ID: "p", URL: "http://shop.test/de_de/", Kind: classify.KindScrape}}, Options{PauseMs: 1, PauseJitterMs: 0, DiscoverLlms: Bool(true)})
	if res[0].Outcome != classify.OutcomeOK || res[0].Llms == nil || !res[0].Llms.Found {
		t.Fatalf("expected the page plus the redirected llms.txt: %+v", res[0])
	}
	if hits["/llms.txt"] != 1 || hits["/de_de/llms.txt"] != 1 {
		t.Fatalf("llms discovery recursed: hits=%v", hits)
	}

	// A rate-limited probe is asked once and not retried inline (the host still records the Retry-After).
	sleeps.all = nil
	before := hits["/.well-known/llms.txt"]
	res = c.Run(context.Background(), []Request{{ID: "q", URL: "http://rl.test/page", Kind: classify.KindScrape}}, Options{PauseMs: 1, PauseJitterMs: 0, DiscoverLlms: Bool(true)})
	if res[0].Outcome != classify.OutcomeOK {
		t.Fatalf("page failed: %+v", res[0])
	}
	if got := hits["/.well-known/llms.txt"] - before; got != 1 {
		t.Fatalf("a 429 on an llms probe was retried: %d requests, hits=%v", got, hits)
	}
	for _, d := range sleeps.all {
		if d >= 4*time.Second {
			t.Fatalf("an auxiliary 429 was retried inline (sleeps=%v, hits=%v)", sleeps.all, hits)
		}
	}
	// While that Retry-After penalty is active, the next page on the host skips the optional probes entirely
	// instead of waiting the penalty out (the page fetch itself still honours it).
	llmsBefore, wkBefore := hits["/llms.txt"], hits["/.well-known/llms.txt"]
	c.llms = nil // forget the cached "no llms.txt" so discovery would probe again
	res = c.Run(context.Background(), []Request{{ID: "r", URL: "http://rl.test/other", Kind: classify.KindScrape}}, Options{PauseMs: 1, PauseJitterMs: 0, DiscoverLlms: Bool(true)})
	if res[0].Outcome != classify.OutcomeOK {
		t.Fatalf("page failed: %+v", res[0])
	}
	if hits["/llms.txt"] != llmsBefore || hits["/.well-known/llms.txt"] != wkBefore {
		t.Fatalf("optional llms probes ran during an active Retry-After penalty: hits=%v", hits)
	}
}

func TestRobotsBypassTraceAndOtelSpansAcrossRedirects(t *testing.T) {
	var otlpMu sync.Mutex
	var otlpBatches []string
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		otlpMu.Lock()
		otlpBatches = append(otlpBatches, string(b))
		otlpMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	exp := otel.NewExporterFromEnv(func(k string) string {
		switch k {
		case "OTEL_EXPORTER_OTLP_ENDPOINT":
			return collector.URL
		case "OTEL_SERVICE_NAME":
			return "edgefetch-crawl-bypass-test"
		default:
			return ""
		}
	}, "edgefetch-go", "2.8.43", collector.Client().Transport)
	if exp == nil {
		t.Fatal("expected non-nil OTel exporter")
	}

	var robotsHits atomic.Int32
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			robotsHits.Add(1)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n"))
		case "/redir-sub":
			http.Redirect(w, r, "http://docs.owned.example.com/guide", http.StatusFound)
		case "/guide":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<html><body><main><h1>Internal Guide</h1></main></body></html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	bypassHosts := []string{"owned.example.com"}
	c.SetRobotsBypassHosts(bypassHosts)
	c.otelExp = exp

	// 1. respectRobots: false across allowlisted redirect hops records hop-by-hop robots_bypass trace + OTel attributes without fetching /robots.txt.
	bypassHdr := http.Header{}
	bypassHdr.Set("traceparent", "00-11111111111111111111111111111111-2222222222222222-01")
	rep := ExecuteCallWithTrace(context.Background(), c, FetchCall{
		Options:  Options{RespectRobots: Bool(false), IncludeBody: true, PauseMs: 1},
		Requests: []Request{{ID: "b1", URL: "http://owned.example.com/redir-sub", Kind: classify.KindPage}},
	}, bypassHdr, c.Logger(), nil)
	if len(rep.Results) != 1 || rep.Results[0].Outcome != classify.OutcomeOK {
		t.Fatalf("expected OutcomeOK on allowlisted redirect, got %+v", rep.Results)
	}
	if got := robotsHits.Load(); got != 0 {
		t.Fatalf("expected 0 /robots.txt fetches when bypassed, got %d", got)
	}
	wantTrace := []TraceStep{
		{Step: "robots_bypass", Outcome: "robots_bypassed", Host: "owned.example.com", Source: "robots_bypass_hosts", Hop: 0},
		{Step: "robots_bypass", Outcome: "robots_bypassed", Host: "docs.owned.example.com", Source: "robots_bypass_hosts", Hop: 1},
	}
	if fmt.Sprintf("%+v", rep.Results[0].Trace) != fmt.Sprintf("%+v", wantTrace) {
		t.Fatalf("unexpected item trace:\ngot:  %+v\nwant: %+v", rep.Results[0].Trace, wantTrace)
	}
	if fmt.Sprintf("%+v", rep.Trace) != fmt.Sprintf("%+v", wantTrace) {
		t.Fatalf("unexpected reply trace:\ngot:  %+v\nwant: %+v", rep.Trace, wantTrace)
	}

	// 2. respectRobots: true on the exact same allowlisted domain checks /robots.txt and emits ZERO robots_bypass trace steps.
	normalHdr := http.Header{}
	normalHdr.Set("traceparent", "00-33333333333333333333333333333333-4444444444444444-01")
	repNormal := ExecuteCallWithTrace(context.Background(), c, FetchCall{
		Options:  Options{RespectRobots: Bool(true), IncludeBody: true, PauseMs: 1},
		Requests: []Request{{ID: "n1", URL: "http://owned.example.com/guide", Kind: classify.KindPage}},
	}, normalHdr, c.Logger(), nil)
	if len(repNormal.Results) != 1 || repNormal.Results[0].Outcome != classify.OutcomeSkip {
		t.Fatalf("expected OutcomeSkip from Disallow: /, got %+v", repNormal.Results)
	}
	if len(repNormal.Results[0].Trace) != 0 || len(repNormal.Trace) != 0 {
		t.Fatalf("expected empty trace when respectRobots=true, got item=%+v reply=%+v", repNormal.Results[0].Trace, repNormal.Trace)
	}
	if got := robotsHits.Load(); got == 0 {
		t.Fatal("expected /robots.txt to be fetched when respectRobots=true")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	exp.Shutdown(shutdownCtx)

	otlpMu.Lock()
	joinedOTLP := strings.Join(otlpBatches, "\n")
	otlpMu.Unlock()
	if !strings.Contains(joinedOTLP, `"edgefetch.robots.bypassed"`) || !strings.Contains(joinedOTLP, `"owned.example.com,docs.owned.example.com"`) {
		t.Fatalf("expected OTLP spans to contain edgefetch.robots.bypassed and bypassed hosts, got: %s", joinedOTLP)
	}
}

// TestKindJSONSendsRequestedVendorAccept guards the NIP-11 regression: a relay root answers JSON only for
// `application/nostr+json` and serves an HTML landing page otherwise, so KindJSON must send the route's vendor Accept.
func TestKindJSONSendsRequestedVendorAccept(t *testing.T) {
	var gotAccept atomic.Value
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
			return
		}
		gotAccept.Store(r.Header.Get("Accept"))
		if r.Header.Get("Accept") == "application/nostr+json" {
			w.Header().Set("Content-Type", "application/nostr+json")
			_, _ = w.Write([]byte(`{"name":"relay.test","supported_nips":[1,11]}`))
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>Please use a Nostr client to connect.</body></html>"))
	}))

	out := c.Run(context.Background(), []Request{
		{ID: "nip11", URL: "http://relay.test/", Kind: classify.KindJSON, Accept: "application/nostr+json"},
		{ID: "bad-accept", URL: "http://relay.test/", Kind: classify.KindJSON, Accept: "text/html"},
	}, Options{PauseMs: 1, IncludeBody: true})

	if out[0].Outcome != classify.OutcomeOK {
		t.Fatalf("expected NIP-11 JSON with vendor Accept, got: %+v", out[0])
	}
	if out[1].Outcome == classify.OutcomeOK {
		t.Fatalf("expected non-JSON Accept to fall back to application/json (HTML here, so not OK), got: %+v", out[1])
	}
	if a, _ := gotAccept.Load().(string); a != "application/json" {
		t.Fatalf("expected fallback Accept application/json on the second request, got %q", a)
	}
}

func TestCrawlerRobotsBypassWildcardAllAndStrictRobots(t *testing.T) {
	var robotsHits atomic.Int32
	c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			robotsHits.Add(1)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n"))
			return
		}
		if r.Host == "start.example.com" && r.URL.Path == "/go" {
			http.Redirect(w, r, "http://www.rei.com/product/1", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body><h1>Wildcard OK</h1></body></html>"))
	}))

	// 1. ValidateCallWithBypassHosts rejects bare "*" and accepts explicit domains (including strict_robots).
	if code, _, ok := ValidateCallWithBypassHosts(c, FetchCall{
		Requests: []Request{{ID: "s1", URL: "https://www.rei.com/product/1", Kind: classify.KindPage}},
		Options:  Options{RespectRobots: Bool(false)},
	}, PublicHTTPS, []string{"*"}); ok || code != "robots_required" {
		t.Fatalf("expected [*] extraBypassHosts to be rejected for strict_robots host, got ok=%v code=%q", ok, code)
	}
	if code, _, ok := ValidateCallWithBypassHosts(c, FetchCall{
		Requests: []Request{{ID: "s2", URL: "https://www.rei.com/product/1", Kind: classify.KindPage}},
		Options:  Options{RespectRobots: Bool(false)},
	}, PublicHTTPS, []string{"rei.com"}); !ok {
		t.Fatalf("expected explicit [rei.com] to allow strict_robots host, got code=%q", code)
	}
	if code, msg, ok := ValidateCallWithBypassHosts(c, FetchCall{
		Requests: []Request{{ID: "s3", URL: "https://www.rei.com/product/1", Kind: classify.KindPage}},
		Options:  Options{RespectRobots: Bool(false)},
	}, PublicHTTPS, []string{"other.example.com"}); ok || code != "robots_required" || !strings.Contains(msg, "strict-robots host") {
		t.Fatalf("expected unallowlisted strict_robots rejection, got ok=%v code=%q msg=%q", ok, code, msg)
	}

	// 2. Bare "*" matches nothing — explicit hostnames or *.domain entries are required.
	for _, host := range []string{"example.com", "www.rei.com", "localhost", "127.0.0.1", "nas.local", "printer.home.arpa", "svc.internal", "com", "co.uk"} {
		if c.AllowsRobotsBypassWithHosts(host, []string{"*"}) {
			t.Errorf("expected AllowsRobotsBypassWithHosts(%q, [*]) = false", host)
		}
	}

	// 2b. Bare "*" and malformed wildcards must never escalate via SetRobotsBypassHosts, WithJobRobotsBypassHosts, or AllowsRobotsBypassWithHosts.
	for _, badWild := range []string{"*", "*.*", ".*", ".*.", "*..*", ".*..", "https://*/path", "https://*.*/path"} {
		if c.AllowsRobotsBypassWithHosts("example.com", []string{badWild}) {
			t.Errorf("expected AllowsRobotsBypassWithHosts(example.com, [%q]) = false", badWild)
		}
		c.SetRobotsBypassHosts([]string{badWild})
		if c.AllowsRobotsBypass("example.com") {
			t.Errorf("expected SetRobotsBypassHosts([%q]) not to allow bypass", badWild)
		}
		badCtx := WithJobRobotsBypassHosts(context.Background(), []string{badWild})
		if len(jobRobotsBypassHostsFromContext(badCtx)) != 0 {
			t.Errorf("expected WithJobRobotsBypassHosts([%q]) empty, got %v", badWild, jobRobotsBypassHostsFromContext(badCtx))
		}
	}
	c.SetRobotsBypassHosts(nil)

	// 3. Per-job explicit WithJobRobotsBypassHosts bypasses /robots.txt across allowlisted domains including strict_robots host.
	ctx := WithJobRobotsBypassHosts(context.Background(), []string{"start.example.com", "www.rei.com"})
	rep := ExecuteCallWithTrace(ctx, c, FetchCall{
		Options:  Options{RespectRobots: Bool(false), IncludeBody: true, PauseMs: 1},
		Requests: []Request{{ID: "w1", URL: "http://start.example.com/go", Kind: classify.KindPage}},
	}, nil, c.Logger(), nil)
	if len(rep.Results) != 1 || rep.Results[0].Outcome != classify.OutcomeOK {
		t.Fatalf("expected OutcomeOK under explicit job hosts, got %+v", rep.Results)
	}
	if got := robotsHits.Load(); got != 0 {
		t.Fatalf("expected 0 /robots.txt fetches under explicit job hosts, got %d", got)
	}
	if len(rep.Results[0].Trace) != 2 || rep.Results[0].Trace[0].Host != "start.example.com" || rep.Results[0].Trace[1].Host != "www.rei.com" {
		t.Fatalf("unexpected explicit redirect trace: %+v", rep.Results[0].Trace)
	}

	// 4. respectRobots: true still enforces /robots.txt even when SetRobotsBypassHosts(["www.rei.com"]) is configured.
	c.SetRobotsBypassHosts([]string{"www.rei.com"})
	repTrue := ExecuteCallWithTrace(context.Background(), c, FetchCall{
		Options:  Options{RespectRobots: Bool(true), IncludeBody: true, PauseMs: 1},
		Requests: []Request{{ID: "w2", URL: "http://www.rei.com/product/1", Kind: classify.KindPage}},
	}, nil, c.Logger(), nil)
	if len(repTrue.Results) != 1 || repTrue.Results[0].Outcome != classify.OutcomeSkip {
		t.Fatalf("expected OutcomeSkip when respectRobots=true, got %+v", repTrue.Results)
	}
	if robotsHits.Load() == 0 {
		t.Fatal("expected /robots.txt to be fetched when respectRobots=true")
	}
}

type failingRobotsBody struct {
	prefix []byte
	sent   bool
	err    error
}

func (b *failingRobotsBody) Read(p []byte) (int, error) {
	if !b.sent {
		b.sent = true
		n := copy(p, b.prefix)
		return n, nil
	}
	return 0, b.err
}

func (b *failingRobotsBody) Close() error { return nil }

func TestRobotsMidStreamReadErrorFailsClosed(t *testing.T) {
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/robots.txt" {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/plain"}},
				Body:       &failingRobotsBody{prefix: []byte("User-agent: *\n"), err: io.ErrUnexpectedEOF},
				Request:    req,
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/html"}},
			Body:       io.NopCloser(strings.NewReader("<html><body>should not be fetched</body></html>")),
			Request:    req,
		}, nil
	})
	c := NewCrawler(rt, func(*url.URL) error { return nil }, DefaultUserAgent, slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.Sleep = func(context.Context, time.Duration) error { return nil }
	res := c.Run(context.Background(), []Request{
		{ID: "mid-err", URL: "https://midstream-rst.test/page", Kind: classify.KindPage},
	}, Options{PauseMs: 1, RespectRobots: Bool(true)})
	if len(res) != 1 || res[0].Outcome != classify.OutcomeStop || !strings.HasPrefix(res[0].Problem, "robots_unreachable: mid-stream read error") {
		t.Fatalf("expected mid-stream /robots.txt I/O error to fail closed with robots_unreachable, got %+v", res)
	}
}
