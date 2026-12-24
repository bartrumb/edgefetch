package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
)

func TestV2914ObserveDoesNotTakeUnrequestedScreenshot(t *testing.T) {
	var shotCalls atomic.Int32
	cdpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID     int            `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if err := json.Unmarshal(data, &req); err != nil {
				continue
			}
			res := map[string]any{}
			switch req.Method {
			case "Target.createBrowserContext":
				res["browserContextId"] = "ctx-1"
			case "Target.createTarget":
				res["targetId"] = "tgt-1"
			case "Target.attachToTarget":
				res["sessionId"] = "sess-1"
			case "Page.captureScreenshot":
				shotCalls.Add(1)
				res["data"] = "/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0aHBwgJC4nICIsIxwcKDcpLDAxNDQ0Hyc5PTgyPC4zNDL/wAALCAABAAEBAREA/8QAFAABAAAAAAAAAAAAAAAAAAAACf/EABQQAQAAAAAAAAAAAAAAAAAAAAD/2gAIAQEAAD8AVN//2Q=="
			case "Runtime.evaluate":
				expr, _ := req.Params["expression"].(string)
				if strings.Contains(expr, "document.documentElement.outerHTML") {
					res["result"] = map[string]any{"value": `{"html":"<html><body><button>Next</button></body></html>","url":"https://app.example.com/"}`}
				} else {
					res["result"] = map[string]any{"value": `[]`}
				}
			}
			resp, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
			_ = conn.Write(r.Context(), websocket.MessageText, resp)
		}
	}))
	defer cdpSrv.Close()

	r := NewRemoteRenderer("ws://"+strings.TrimPrefix(cdpSrv.URL, "http://"), func(*url.URL) error { return nil }, "EdgeFetch-Test/1.0")
	defer r.Close()

	// Plain observe with IncludeActionScreenshots:true MUST NOT capture a screenshot unless act.Screenshot:true.
	out, err := r.Execute(context.Background(), Task{
		URL:                      "https://app.example.com/",
		WaitForMs:                1,
		IncludeActionScreenshots: true,
		Actions:                  []InteractAction{{Type: "observe"}},
	})
	if err != nil {
		t.Fatalf("Execute plain observe: %v", err)
	}
	if len(out.ActionScreenshots) != 0 || shotCalls.Load() != 0 {
		t.Fatalf("plain observe must take 0 screenshots, got len=%d cdpCalls=%d", len(out.ActionScreenshots), shotCalls.Load())
	}
}
