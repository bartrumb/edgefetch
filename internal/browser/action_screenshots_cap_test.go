package browser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"
)

func TestRendererActionScreenshotsCountAndByteCaps(t *testing.T) {
	var (
		mu       sync.Mutex
		nextShot string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
				ID        int64           `json:"id"`
				SessionID string          `json:"sessionId"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
			}
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			switch req.Method {
			case "Target.createBrowserContext":
				send(map[string]any{"id": req.ID, "result": map[string]any{"browserContextId": "bc-cap"}})
			case "Target.createTarget":
				send(map[string]any{"id": req.ID, "result": map[string]any{"targetId": "tgt-cap"}})
			case "Target.attachToTarget":
				send(map[string]any{"id": req.ID, "result": map[string]any{"sessionId": "s-cap"}})
			case "Page.navigate":
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"frameId": "f1"}})
			case "Page.createIsolatedWorld":
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"executionContextId": 42}})
				send(map[string]any{"sessionId": req.SessionID, "method": "Page.loadEventFired", "params": map[string]any{}})
			case "Page.captureScreenshot":
				mu.Lock()
				shot := nextShot
				mu.Unlock()
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"data": shot}})
			case "Runtime.evaluate":
				var p struct {
					Expression string `json:"expression"`
				}
				_ = json.Unmarshal(req.Params, &p)
				if strings.Contains(p.Expression, "outerHTML") {
					docJSON, _ := json.Marshal(map[string]string{
						"url":  "https://app.example.com/page",
						"html": "<html><body><main>OK</main></body></html>",
					})
					send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"result": map[string]any{"type": "string", "value": string(docJSON)}}})
				} else {
					send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{"result": map[string]any{"type": "string", "value": "ok"}}})
				}
			default:
				send(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": map[string]any{}})
			}
		}
	}))
	defer srv.Close()

	wsURL := "ws://" + strings.TrimPrefix(srv.URL, "http://")
	allowHTTPS := func(u *url.URL) error {
		if u.Scheme != "https" {
			return errors.New("https required")
		}
		return nil
	}
	r := NewRemoteRenderer(wsURL, allowHTTPS, "UA")
	defer r.Close()

	// 1. Count cap: 20 screenshot actions -> capped at 16.
	mu.Lock()
	nextShot = strings.Repeat("A", 64)
	mu.Unlock()
	twentyShots := make([]InteractAction, 20)
	for i := range twentyShots {
		twentyShots[i] = InteractAction{Type: "screenshot"}
	}
	outCount, err := r.Execute(context.Background(), Task{
		URL:                      "https://app.example.com/page",
		WaitForMs:                1,
		IncludeActionScreenshots: true,
		Actions:                  twentyShots,
	})
	if err != nil {
		t.Fatalf("Execute 20 screenshots: %v", err)
	}
	if len(outCount.ActionScreenshots) != 16 {
		t.Fatalf("expected ActionScreenshots capped at 16, got %d", len(outCount.ActionScreenshots))
	}

	// 2. Single-item 4 MiB cap: 5 MiB base64 payload dropped cleanly without crashing.
	mu.Lock()
	nextShot = strings.Repeat("B", 5<<20)
	mu.Unlock()
	outOversized, err := r.Execute(context.Background(), Task{
		URL:                      "https://app.example.com/page",
		WaitForMs:                1,
		IncludeActionScreenshots: true,
		Actions:                  []InteractAction{{Type: "screenshot"}},
	})
	if err != nil {
		t.Fatalf("Execute oversized 5 MiB screenshot: %v", err)
	}
	if len(outOversized.ActionScreenshots) != 0 {
		t.Fatalf("expected >4 MiB single ActionScreenshot dropped, got %d items", len(outOversized.ActionScreenshots))
	}

	// 3. Cumulative 8 MiB cap: 4 x 3 MiB screenshots -> keeps first 2 (6 MiB <= 8 MiB), drops remaining 2.
	mu.Lock()
	nextShot = strings.Repeat("C", 3<<20)
	mu.Unlock()
	outTotal, err := r.Execute(context.Background(), Task{
		URL:                      "https://app.example.com/page",
		WaitForMs:                1,
		IncludeActionScreenshots: true,
		Actions: []InteractAction{
			{Type: "screenshot"},
			{Type: "screenshot"},
			{Type: "screenshot"},
			{Type: "screenshot"},
		},
	})
	if err != nil {
		t.Fatalf("Execute 4x3MiB screenshots: %v", err)
	}
	if len(outTotal.ActionScreenshots) != 2 {
		t.Fatalf("expected cumulative 8 MiB cap to keep 2 of 4 x 3 MiB screenshots, got %d", len(outTotal.ActionScreenshots))
	}
}
