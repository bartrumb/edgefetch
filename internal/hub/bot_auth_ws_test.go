package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/coder/websocket"
)

func TestGoHubServesBotPageAndPushesBotAuth(t *testing.T) {
	kp, err := botauth.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	signer, err := botauth.NewSigner(kp.PrivateKeySeedB64URL, "")
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}

	s := NewServer(Config{
		CallerToken:   "ef_caller_secret_token_for_tests_12345",
		AgentToken:    "ef_agent_secret_token_for_tests_123456",
		BotSigner:     signer,
		BotContactURL: "mailto:ops@example.com",
	})
	srv := httptest.NewServer(s)
	defer srv.Close()

	// 1. Public GET /bot and HEAD /bot return readable HTML with no auth.
	res, err := http.Get(srv.URL + "/bot")
	if err != nil {
		t.Fatalf("GET /bot: %v", err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("unexpected /bot response: status=%d ct=%q", res.StatusCode, res.Header.Get("Content-Type"))
	}
	for _, want := range []string{"EdgeFetch Bot Documentation", kp.KeyID, "mailto:ops@example.com"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("missing %q in /bot HTML", want)
		}
	}
	headRes, err := http.Head(srv.URL + "/bot")
	if err != nil {
		t.Fatalf("HEAD /bot: %v", err)
	}
	headBody, _ := io.ReadAll(headRes.Body)
	_ = headRes.Body.Close()
	if headRes.StatusCode != http.StatusOK || len(headBody) != 0 {
		t.Fatalf("unexpected HEAD /bot: status=%d len=%d", headRes.StatusCode, len(headBody))
	}

	// 2. Hub pushes bot_auth over loopback /agent/ws and records bot_auth_ack capabilities.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/agent/ws"
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Authorization":        {"Bearer ef_agent_secret_token_for_tests_123456"},
			"X-Agent-Site":         {"site-ws-botauth"},
			"X-Agent-Capabilities": {"artifacts-v1"},
		},
	})
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer conn.CloseNow()

	var gotBotAuth struct {
		Type         string `json:"type"`
		SigningKey   string `json:"signingKey"`
		DirectoryURL string `json:"directoryUrl"`
	}
	for i := 0; i < 3; i++ {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("ws read %d: %v", i, err)
		}
		var frame map[string]string
		if json.Unmarshal(raw, &frame) == nil && frame["type"] == "bot_auth" {
			_ = json.Unmarshal(raw, &gotBotAuth)
			break
		}
	}
	if gotBotAuth.SigningKey != kp.PrivateKeySeedB64URL {
		t.Fatalf("bot_auth signingKey mismatch: got %q", gotBotAuth.SigningKey)
	}
	if wantDir := srv.URL + "/.well-known/http-message-signatures-directory"; gotBotAuth.DirectoryURL != wantDir {
		t.Fatalf("bot_auth directoryUrl = %q, want %q", gotBotAuth.DirectoryURL, wantDir)
	}

	ack, _ := json.Marshal(map[string]any{
		"type":         "bot_auth_ack",
		"capabilities": []string{"artifacts-v1", "bot-auth-v1"},
	})
	if err := conn.Write(ctx, websocket.MessageText, ack); err != nil {
		t.Fatalf("write bot_auth_ack: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		raw, _ := json.Marshal(s.ListAgents())
		var view struct {
			Agents []AgentInfo `json:"agents"`
		}
		if json.Unmarshal(raw, &view) == nil && len(view.Agents) == 1 && slices.Contains(view.Agents[0].Capabilities, "bot-auth-v1") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	rawAfterSet, _ := json.Marshal(s.ListAgents())
	if !strings.Contains(string(rawAfterSet), `"bot-auth-v1"`) {
		t.Fatalf("expected bot-auth-v1 in ListAgents() after bot_auth_ack, got %s", rawAfterSet)
	}

	// Empty capabilities ack must clear stale bot-auth-v1.
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"bot_auth_ack","capabilities":[]}`)); err != nil {
		t.Fatalf("write empty bot_auth_ack: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		raw, _ := json.Marshal(s.ListAgents())
		var view struct {
			Agents []AgentInfo `json:"agents"`
		}
		if json.Unmarshal(raw, &view) == nil && len(view.Agents) == 1 && !slices.Contains(view.Agents[0].Capabilities, "bot-auth-v1") {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("expected bot-auth-v1 cleared on empty capabilities ack, got %+v", s.ListAgents())
}

func TestIsPeerTransportSecureForBotAuth(t *testing.T) {
	s := NewServer(Config{TrustProxy: true})
	// Spoofed Host: 127.0.0.1 from a non-loopback peer without TLS must be refused.
	spoofReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/agent/ws", nil)
	spoofReq.RemoteAddr = "203.0.113.10:54321"
	if s.isPeerTransportSecureForBotAuth(spoofReq, "http://127.0.0.1:8787") {
		t.Fatal("must refuse plain HTTP from non-loopback RemoteAddr even with Host: 127.0.0.1")
	}
	// Non-TLS reverse proxy forwarding to loopback with X-Forwarded-Proto: http must be refused.
	proxiedHTTP := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/agent/ws", nil)
	proxiedHTTP.RemoteAddr = "127.0.0.1:54321"
	proxiedHTTP.Header.Set("X-Forwarded-Proto", "http")
	if s.isPeerTransportSecureForBotAuth(proxiedHTTP, "http://127.0.0.1:8787") {
		t.Fatal("must refuse X-Forwarded-Proto: http even when RemoteAddr is loopback")
	}
	// TLS reverse proxy with TrustProxy=true and X-Forwarded-Proto: https is allowed.
	proxiedHTTPS := httptest.NewRequest(http.MethodGet, "https://hub.example.com/agent/ws", nil)
	proxiedHTTPS.RemoteAddr = "127.0.0.1:54321"
	proxiedHTTPS.Header.Set("X-Forwarded-Proto", "https")
	if !s.isPeerTransportSecureForBotAuth(proxiedHTTPS, "https://hub.example.com") {
		t.Fatal("expected trusted X-Forwarded-Proto: https to be allowed")
	}
	// Direct loopback without X-Forwarded-Proto is allowed.
	loopReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/agent/ws", nil)
	loopReq.RemoteAddr = "127.0.0.1:54321"
	if !s.isPeerTransportSecureForBotAuth(loopReq, "http://127.0.0.1:8787") {
		t.Fatal("expected direct loopback peer to be allowed")
	}
}

func TestIsSecureOrLoopbackOrigin(t *testing.T) {
	for _, okOrigin := range []string{"https://hub.example.com", "http://127.0.0.1:8787", "http://localhost:8080", "http://[::1]:8080"} {
		if !isSecureOrLoopbackOrigin(okOrigin) {
			t.Errorf("expected %q to be allowed", okOrigin)
		}
	}
	for _, badOrigin := range []string{"http://hub.example.com", "http://10.0.0.5:8787", "ftp://hub.example.com", ""} {
		if isSecureOrLoopbackOrigin(badOrigin) {
			t.Errorf("expected %q to be refused", badOrigin)
		}
	}
}
