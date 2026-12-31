package hub

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
)

func TestTokenlessLoopbackGuardsOAuthAndAdminRoutes(t *testing.T) {
	srv := NewServer(Config{AllowedLoopbackPort: "8787"})
	for _, path := range []string{"/oauth/register", "/admin/login"} {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte(`{}`)))
		req.Host = "evil.example"
		req.Header.Set("Origin", "http://127.0.0.1:3000")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if !strings.Contains(rec.Body.String(), "loopback_origin_rejected") {
			t.Fatalf("%s: expected loopback_origin_rejected, got status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestLoopbackMCPPolicyAndPublicOfflineProviderAllowCheck(t *testing.T) {
	srv := NewServer(Config{AllowedLoopbackPort: "8787"})
	loopURL, _ := url.Parse("http://127.0.0.1:9999/mcp")
	if srv.routes.mayUseLoopbackMCP("owner", loopURL.Hostname()) {
		t.Fatal("default hub config must disallow loopback MCP targets")
	}
	if srv.routes.safeOutboundClientFor(loopURL, false) != srv.routes.pubCli {
		t.Fatal("safeOutboundClientFor must return pubCli when allowLoopback is false")
	}

	srvOptIn := NewServer(Config{AllowedLoopbackPort: "8787", AllowLoopbackMCP: true})
	if !srvOptIn.routes.mayUseLoopbackMCP("owner", loopURL.Hostname()) {
		t.Fatal("expected owner loopback MCP to be allowed with AllowLoopbackMCP=true")
	}
	if srvOptIn.routes.mayUseLoopbackMCP("gh_member_1", loopURL.Hostname()) {
		t.Fatal("expected non-owner loopback MCP to be denied even with AllowLoopbackMCP=true")
	}

	allowCalled := false
	rte := NewRouteHandler(RouteDeps{
		AllowURL:       func(*url.URL) error { allowCalled = true; return http.ErrAbortHandler },
		OperatorClient: &http.Client{},
	})
	tr := rte.llmTransportFor(t.Context(), agentloop.ResolvedLLMConfig{
		Provider: "ollama", BaseURL: "https://public.example.org/api", IsOfflineLocal: true, UseSafePublicFetch: true,
	})
	_, _ = tr(t.Context(), agentloop.LLMTransportRequest{
		Provider: "ollama",
		HTTP:     &agentloop.ProviderHTTPRequest{Kind: "http", Endpoint: "https://public.example.org/api/chat", Method: "POST", Body: "{}"},
	})
	if !allowCalled {
		t.Fatal("expected AllowURL check for caller-supplied public URL even with provider=ollama")
	}
}

func TestHubRequestBodyReadDeadlineAppliesToNonWSRoutes(t *testing.T) {
	origBody := requestBodyReadTimeout
	origDrain := requestDrainReadTimeout
	requestBodyReadTimeout = 150 * time.Millisecond
	requestDrainReadTimeout = 150 * time.Millisecond
	t.Cleanup(func() {
		requestBodyReadTimeout = origBody
		requestDrainReadTimeout = origDrain
	})

	srv := NewServer(Config{CallerToken: strings.Repeat("t", 32)})
	ts := httptest.NewUnstartedServer(srv)
	ts.Config.ReadTimeout = 0
	ts.Start()
	defer ts.Close()

	conn, err := net.DialTimeout("tcp", ts.Listener.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	// Send headers promising 1000 bytes, then stall after 2 bytes on an unauthenticated path.
	reqText := "POST /v1/search HTTP/1.1\r\nHost: " + ts.Listener.Addr().String() + "\r\nContent-Type: application/json\r\nContent-Length: 1000\r\n\r\n{}"
	if _, err := conn.Write([]byte(reqText)); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("expected server to reply and close stalled connection within deadline, got err=%v", err)
	}
	if !strings.Contains(string(buf), "401") {
		t.Fatalf("expected 401 response before closing stalled body, got: %q", string(buf))
	}
}
