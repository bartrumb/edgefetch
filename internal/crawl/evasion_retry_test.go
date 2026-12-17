package crawl

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/identity"
)

// TestRunBrowserStepRetriesChallengeWithRotation exercises the full opt-in retry loop: the first
// render returns a Cloudflare challenge (ErrChallengeDetected), the retry rotates to the next
// identity and succeeds, and the renderer observed two distinct User-Agents.
func TestRunBrowserStepRetriesChallengeWithRotation(t *testing.T) {
	var (
		mu          sync.Mutex
		navCount    int
		capturedUAs []string
	)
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
				send(map[string]any{"id": req.ID, "result": map[string]any{"browserContextId": "bc-retry"}})
			case "Target.createTarget":
				send(map[string]any{"id": req.ID, "result": map[string]any{"targetId": "tgt-retry"}})
			case "Target.attachToTarget":
				send(map[string]any{"id": req.ID, "result": map[string]any{"sessionId": "s-retry"}})
			case "Network.setUserAgentOverride":
				var p struct {
					UserAgent string `json:"userAgent"`
				}
				_ = json.Unmarshal(req.Params, &p)
				mu.Lock()
				capturedUAs = append(capturedUAs, p.UserAgent)
				mu.Unlock()
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{}})
			case "Page.navigate":
				mu.Lock()
				navCount++
				mu.Unlock()
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"frameId": "f-retry"}})
				send(map[string]any{"sessionId": req.SessionID, "method": "Page.loadEventFired", "params": map[string]any{}})
			case "Runtime.evaluate":
				mu.Lock()
				n := navCount
				mu.Unlock()
				html := "<html><body><main>ok after retry</main></body></html>"
				if n == 1 {
					html = `<html><head><title>Just a moment...</title></head><body><div class="cf-turnstile"></div></body></html>`
				}
				docJSON, _ := json.Marshal(map[string]string{"url": "https://b.test/", "html": html})
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"result": map[string]any{"type": "string", "value": string(docJSON)}}})
			default:
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{}})
			}
		}
	}))
	defer cdpSrv.Close()

	c := newEvasionTestCrawler(t)
	c.SetRenderer(browser.NewMockRenderer("ws://"+strings.TrimPrefix(cdpSrv.URL, "http://"), func(*url.URL) error { return nil }, DefaultUserAgent))
	c.SetEvasion(identity.EvasionConfig{
		Enabled: true,
		Pool: identity.NewPool(
			identity.Identity{Name: "a", UserAgent: "UA-A", ViewportWidth: 1920, ViewportHeight: 1080, Platform: "Win32", CanvasSeed: "a"},
			identity.Identity{Name: "b", UserAgent: "UA-B", ViewportWidth: 1440, ViewportHeight: 900, Platform: "MacIntel", CanvasSeed: "b"},
		),
		MaxAttempts: 2,
	})
	c.Sleep = func(context.Context, time.Duration) error { return nil } // no real backoff in tests

	got := c.runBrowserStep(context.Background(), Request{ID: "r", URL: "https://b.test/", Kind: classify.KindRender}, Options{TimeoutMs: 5000, MaxBytes: 4096}, time.Now())
	if got.Outcome != classify.OutcomeOK {
		t.Fatalf("expected OutcomeOK after challenge retry, got %+v", got)
	}
	if got.Attempts != 2 {
		t.Fatalf("expected 2 attempts, got %d", got.Attempts)
	}
	mu.Lock()
	uas := append([]string(nil), capturedUAs...)
	mu.Unlock()
	if len(uas) != 2 {
		t.Fatalf("expected 2 setUserAgentOverride calls (one per attempt), got %d: %v", len(uas), uas)
	}
	if uas[0] == uas[1] {
		t.Fatalf("expected rotated distinct UAs, got %v", uas)
	}
}
