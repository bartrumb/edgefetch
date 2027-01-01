package crawl

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

// A rendered page has the status the browser saw. A status nobody reported is a failure, never a 200.
func TestRenderedPageStatus(t *testing.T) {
	for name, tc := range map[string]struct {
		event, timing int // the status in Chrome's response event and in the page's navigation timing; 0 is none
		want          int
		outcome       classify.Outcome
	}{
		"event":          {200, 0, 200, classify.OutcomeOK},
		"missed event":   {0, 200, 200, classify.OutcomeOK},
		"missed failure": {0, 404, 404, classify.OutcomeNotFound},
		"no status":      {0, 0, 0, classify.OutcomeError},
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := newTestCrawler(t, http.NotFoundHandler())
			c.SetRenderer(browser.NewRemoteRenderer(chromeReporting(t, tc.event, tc.timing), nil, DefaultUserAgent))
			defer c.Close()
			res := c.Run(t.Context(), []Request{{ID: "a", URL: "http://docs.example.com/a", Kind: classify.KindRender, WaitForMs: 10}}, Options{})[0]
			if res.Status != tc.want || res.Outcome != tc.outcome {
				t.Errorf("status %d, outcome %s (%s)", res.Status, res.Outcome, res.Problem)
			}
		})
	}
}

// chromeReporting is a DevTools endpoint with one page, and returns its address. Its page world reports no navigation
// timing; its isolated world (execution context 42) does.
func chromeReporting(t *testing.T, event, timing int) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
				ID        int64  `json:"id"`
				SessionID string `json:"sessionId"`
				Method    string `json:"method"`
			}
			_ = json.Unmarshal(raw, &req)
			send := func(v map[string]any) {
				v["sessionId"] = req.SessionID
				b, _ := json.Marshal(v)
				_ = conn.Write(r.Context(), websocket.MessageText, b)
			}
			result := map[string]any{}
			switch req.Method {
			case "Target.createBrowserContext":
				result["browserContextId"] = "context"
			case "Target.createTarget":
				result["targetId"] = "target"
			case "Target.attachToTarget":
				result["sessionId"] = "session"
			case "Page.createIsolatedWorld":
				result["executionContextId"] = 42
			case "Page.navigate":
				result["frameId"], result["loaderId"] = "frame", "loader"
			case "Runtime.evaluate":
				result["result"] = map[string]any{"value": `{"url":"http://docs.example.com/a","html":"<html><body><main><h1>Guide</h1><p>How to look after a widget.</p></main></body></html>"}`}
				if strings.Contains(string(raw), "responseStatus") {
					// The page's own scripts can replace `performance`, so only the isolated world is asked.
					result["result"] = map[string]any{"value": 0}
					if strings.Contains(string(raw), `"contextId":42`) {
						result["result"] = map[string]any{"value": timing}
					}
				}
			}
			send(map[string]any{"id": req.ID, "result": result})
			if req.Method != "Page.navigate" {
				continue
			}
			if event != 0 {
				send(map[string]any{"method": "Network.responseReceived", "params": map[string]any{"type": "Document", "frameId": "frame", "response": map[string]any{"status": event}}})
			}
			send(map[string]any{"method": "Page.loadEventFired", "params": map[string]any{}})
		}
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}
