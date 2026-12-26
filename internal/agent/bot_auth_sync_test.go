package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/coder/websocket"
)

func TestValidateHubBotAuthConfigGuards(t *testing.T) {
	kp, err := botauth.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}

	// Empty key clears signing even without URL checks.
	if s, err := validateHubBotAuthConfig("http://hub.example.com", "", ""); err != nil || s != nil {
		t.Fatalf("empty key should return nil, nil; got %v, %v", s, err)
	}

	// Refuse signing key over non-loopback HTTP/WS hub URL.
	for _, rawHub := range []string{"http://hub.example.com", "ws://hub.example.com"} {
		if _, err := validateHubBotAuthConfig(rawHub, kp.PrivateKeySeedB64URL, "https://hub.example.com/.well-known/http-message-signatures-directory"); err == nil {
			t.Errorf("expected refusal for non-TLS hub URL %q", rawHub)
		}
	}

	// Refuse cross-origin directoryUrl from a remote hub.
	if _, err := validateHubBotAuthConfig("https://hub.example.com", kp.PrivateKeySeedB64URL, "https://evil.example.com/.well-known/http-message-signatures-directory"); err == nil {
		t.Fatal("expected refusal for cross-origin directoryUrl")
	}

	// Refuse query/fragment, userinfo, and non-directory path on directoryUrl.
	for _, badDir := range []string{
		"https://hub.example.com/.well-known/http-message-signatures-directory?x=1",
		"https://user:pass@hub.example.com/.well-known/http-message-signatures-directory",
		"https://hub.example.com/other-path",
	} {
		if _, err := validateHubBotAuthConfig("https://hub.example.com", kp.PrivateKeySeedB64URL, badDir); err == nil {
			t.Errorf("expected refusal for invalid directoryUrl %q", badDir)
		}
	}

	// Accept matching HTTPS origin including explicit default port 443.
	s, err := validateHubBotAuthConfig("wss://hub.example.com", kp.PrivateKeySeedB64URL, "https://hub.example.com:443/.well-known/http-message-signatures-directory")
	if err != nil || s == nil || s.KeyID() != kp.KeyID {
		t.Fatalf("expected valid signer for matching origin, got %v, %v", s, err)
	}

	// Accept loopback HTTP with derived directory URL.
	s2, err := validateHubBotAuthConfig("http://127.0.0.1:8787", kp.PrivateKeySeedB64URL, "")
	if err != nil || s2 == nil || s2.DirectoryURL() != "http://127.0.0.1:8787/.well-known/http-message-signatures-directory" {
		t.Fatalf("unexpected loopback signer: %v, %v", s2, err)
	}
}

func TestAgentReceivesBotAuthFromHubAndClears(t *testing.T) {
	kp, err := botauth.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}

	var mu sync.Mutex
	var gotRobotsSig, gotPageSig, gotClearedSig string
	var gotRobotsAgent, gotPageAgent string
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/robots.txt":
			gotRobotsSig = r.Header.Get("Signature")
			gotRobotsAgent = r.Header.Get("Signature-Agent")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "User-agent: *\nAllow: /\n")
		case "/page":
			gotPageSig = r.Header.Get("Signature")
			gotPageAgent = r.Header.Get("Signature-Agent")
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<html><body>ok</body></html>")
		case "/page-cleared":
			gotClearedSig = r.Header.Get("Signature")
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<html><body>cleared</body></html>")
		default:
			http.NotFound(w, r)
		}
	}))
	defer origin.Close()

	var ackCaps1, ackCaps2 []string
	ack1Ch := make(chan struct{}, 1)
	ack2Ch := make(chan struct{}, 1)
	sendClearCh := make(chan struct{}, 1)
	replyDone := make(chan string, 4)

	var hub *httptest.Server
	hub = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/reply" {
			replyDone <- r.Header.Get("X-Job-Id")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"ok":true}`)
			return
		}
		if r.URL.Path != "/agent/ws" {
			http.NotFound(w, r)
			return
		}
		sc, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer sc.CloseNow()
		_, _, _ = sc.Read(r.Context()) // agent_hello

		push, _ := json.Marshal(map[string]string{
			"type":         "bot_auth",
			"signingKey":   kp.PrivateKeySeedB64URL,
			"directoryUrl": hub.URL + "/.well-known/http-message-signatures-directory",
		})
		_ = sc.Write(r.Context(), websocket.MessageText, push)

		go func() {
			select {
			case <-sendClearCh:
				clearFrame := `{"type":"bot_auth","signingKey":"","directoryUrl":""}`
				_ = sc.Write(r.Context(), websocket.MessageText, []byte(clearFrame))
			case <-r.Context().Done():
			}
		}()

		for {
			_, raw, err := sc.Read(r.Context())
			if err != nil {
				return
			}
			var msg struct {
				Type         string   `json:"type"`
				Capabilities []string `json:"capabilities"`
			}
			if json.Unmarshal(raw, &msg) != nil || msg.Type != "bot_auth_ack" {
				continue
			}
			if len(ackCaps1) == 0 {
				ackCaps1 = msg.Capabilities
				select {
				case ack1Ch <- struct{}{}:
				default:
				}
				disp, _ := json.Marshal(map[string]any{
					"type":     "dispatch",
					"jobId":    "j-signed",
					"jobNonce": "n-signed",
					"call": map[string]any{
						"requests": []map[string]any{{"id": "1", "url": origin.URL + "/page", "kind": "page"}},
					},
				})
				_ = sc.Write(r.Context(), websocket.MessageText, disp)
			} else {
				ackCaps2 = msg.Capabilities
				select {
				case ack2Ch <- struct{}{}:
				default:
				}
				disp2, _ := json.Marshal(map[string]any{
					"type":     "dispatch",
					"jobId":    "j-cleared",
					"jobNonce": "n-cleared",
					"call": map[string]any{
						"requests": []map[string]any{{"id": "2", "url": origin.URL + "/page-cleared", "kind": "page"}},
					},
				})
				_ = sc.Write(r.Context(), websocket.MessageText, disp2)
			}
		}
	}))
	defer hub.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	allowAll := func(*url.URL) error { return nil }
	cr := crawl.NewCrawler(origin.Client().Transport, allowAll, crawl.DefaultUserAgent, log)
	defer func() { _ = cr.Close() }()

	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{
			HubURL:     hub.URL,
			HubURLs:    []string{hub.URL},
			AgentToken: "agent-secret-token-0123456789-abcdef",
			SiteID:     "site-botauth",
			UserAgent:  crawl.DefaultUserAgent,
			MaxJobs:    1,
		}, cr, allowAll, hub.Client().Transport, log, RuntimeOpts{
			PingInterval: time.Second,
			ReadWatchdog: 5 * time.Second,
		})
	}()

	select {
	case <-ack1Ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for first bot_auth_ack")
	}
	select {
	case <-replyDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for signed dispatch reply")
	}

	mu.Lock()
	rSig, pSig, rAg, pAg := gotRobotsSig, gotPageSig, gotRobotsAgent, gotPageAgent
	mu.Unlock()
	if rSig == "" || pSig == "" {
		t.Fatalf("expected RFC 9421 signatures on robots.txt (%q) and page (%q)", rSig, pSig)
	}
	wantAgent := `"` + hub.URL + `"`
	if rAg != wantAgent || pAg != wantAgent {
		t.Fatalf("Signature-Agent mismatch: robots=%q page=%q want=%q", rAg, pAg, wantAgent)
	}
	if !slices.Contains(ackCaps1, "bot-auth-v1") {
		t.Fatalf("expected bot-auth-v1 in ack caps, got %v", ackCaps1)
	}

	// Push a clear frame over WebSocket and confirm signing stops and bot-auth-v1 drops.
	sendClearCh <- struct{}{}
	select {
	case <-ack2Ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for second bot_auth_ack after clear frame")
	}
	if slices.Contains(ackCaps2, "bot-auth-v1") {
		t.Fatalf("expected bot-auth-v1 removed in second ack caps, got %v", ackCaps2)
	}
	select {
	case <-replyDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for cleared dispatch reply")
	}
	mu.Lock()
	cSig := gotClearedSig
	mu.Unlock()
	if cSig != "" {
		t.Fatalf("expected empty Signature after hub clear frame, got %q", cSig)
	}
	cancel()
	<-done
}

func TestWithJobBotSignerIsolationRace(t *testing.T) {
	kp, err := botauth.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	signer, err := botauth.NewSigner(kp.PrivateKeySeedB64URL, "https://hub.example.com/.well-known/http-message-signatures-directory")
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}

	var signedHits, unsignedHits atomic.Int64
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sig := r.Header.Get("Signature")
		if r.URL.Path == "/signed" {
			if sig == "" {
				t.Errorf("expected signature on /signed")
			} else {
				signedHits.Add(1)
			}
		} else if r.URL.Path == "/unsigned" {
			if sig != "" {
				t.Errorf("unexpected signature leak on /unsigned: %q", sig)
			} else {
				unsignedHits.Add(1)
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	}))
	defer origin.Close()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	allowAll := func(*url.URL) error { return nil }
	cr := crawl.NewCrawler(origin.Client().Transport, allowAll, crawl.DefaultUserAgent, log)
	defer func() { _ = cr.Close() }()

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			ctx := crawl.WithJobBotSigner(context.Background(), signer)
			_ = cr.Run(ctx, []crawl.Request{{ID: "s", URL: origin.URL + "/signed", Kind: "page"}}, crawl.Options{RespectRobots: crawl.Bool(false)})
		}()
		go func() {
			defer wg.Done()
			ctx := crawl.WithJobBotSigner(context.Background(), nil)
			_ = cr.Run(ctx, []crawl.Request{{ID: "u", URL: origin.URL + "/unsigned", Kind: "page"}}, crawl.Options{RespectRobots: crawl.Bool(false)})
		}()
	}
	wg.Wait()
	if signedHits.Load() != 4 || unsignedHits.Load() != 4 {
		t.Fatalf("expected 4 signed and 4 unsigned hits, got signed=%d unsigned=%d", signedHits.Load(), unsignedHits.Load())
	}
}
