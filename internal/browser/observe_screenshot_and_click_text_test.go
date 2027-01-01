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

func TestObserveDoesNotTakeUnrequestedScreenshot(t *testing.T) {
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
			case "Page.getFrameTree":
				res["frameTree"] = map[string]any{"frame": map[string]any{"id": "f-main", "url": "https://app.example.com/"}}
			case "Page.createIsolatedWorld":
				res["executionContextId"] = 42
			case "Page.navigate":
				res["frameId"] = "f-main"
				ev, _ := json.Marshal(map[string]any{"sessionId": "sess-1", "method": "Page.loadEventFired", "params": map[string]any{}})
				_ = conn.Write(r.Context(), websocket.MessageText, ev)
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

func TestClickByTextResolvesVisibleInteractiveElement(t *testing.T) {
	var textEvaluations, clickDispatches atomic.Int32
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
			case "Page.getFrameTree":
				res["frameTree"] = map[string]any{"frame": map[string]any{"id": "f-main", "url": "https://app.example.com/"}}
			case "Page.createIsolatedWorld":
				res["executionContextId"] = 42
			case "Page.navigate":
				res["frameId"] = "f-main"
				ev, _ := json.Marshal(map[string]any{"sessionId": "sess-1", "method": "Page.loadEventFired", "params": map[string]any{}})
				_ = conn.Write(r.Context(), websocket.MessageText, ev)
			case "Runtime.evaluate":
				expr, _ := req.Params["expression"].(string)
				switch {
				case strings.Contains(expr, "document.documentElement.outerHTML"):
					res["result"] = map[string]any{"value": `{"html":"<html><body><a href=\"/page/2/\">Next</a></body></html>","url":"https://app.example.com/page/2/"}`}
				case strings.Contains(expr, "bestPartialLen") && strings.Contains(expr, `"Next"`):
					textEvaluations.Add(1)
					res["result"] = map[string]any{"type": "object", "objectId": "obj-next-1"}
				case strings.Contains(expr, "bestPartialLen"):
					textEvaluations.Add(1)
					res["result"] = map[string]any{"type": "object", "subtype": "null"}
				case strings.Contains(expr, "bodyText"):
					res["result"] = map[string]any{"value": `{"url":"https://app.example.com/","digest":"10:t:1:1"}`}
				default:
					res["result"] = map[string]any{"value": "ok"}
				}
			case "Runtime.callFunctionOn":
				fn, _ := req.Params["functionDeclaration"].(string)
				if strings.Contains(fn, "this.click()") {
					clickDispatches.Add(1)
				}
				res["result"] = map[string]any{"value": "ok"}
			}
			resp, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
			_ = conn.Write(r.Context(), websocket.MessageText, resp)
		}
	}))
	defer cdpSrv.Close()

	r := NewRemoteRenderer("ws://"+strings.TrimPrefix(cdpSrv.URL, "http://"), func(*url.URL) error { return nil }, "EdgeFetch-Test/1.0")
	defer r.Close()

	// 1. Clicking by visible text resolves the target object and dispatches the click.
	out, err := r.Execute(context.Background(), Task{
		URL:       "https://app.example.com/",
		WaitForMs: 1,
		Actions:   []InteractAction{{Type: "click", Text: "Next"}},
	})
	if err != nil {
		t.Fatalf("Execute click by text: %v", err)
	}
	if textEvaluations.Load() != 1 || clickDispatches.Load() != 1 {
		t.Fatalf("expected 1 text lookup and 1 click dispatch, got text=%d click=%d", textEvaluations.Load(), clickDispatches.Load())
	}
	if len(out.ActionResults) != 1 || out.ActionResults[0].Dispatch == "" {
		t.Fatalf("expected click dispatch recorded, got %+v", out.ActionResults)
	}

	// 2. Missing text fails cleanly with text_not_found.
	if _, err := r.Execute(context.Background(), Task{
		URL:       "https://app.example.com/",
		WaitForMs: 1,
		Actions:   []InteractAction{{Type: "click", Text: "NonExistentButton"}},
	}); err == nil || !strings.Contains(err.Error(), "text_not_found") {
		t.Fatalf("expected text_not_found error, got %v", err)
	}

	// 3. Omitting selector, ref, and text names all three options in the error.
	if _, err := r.Execute(context.Background(), Task{
		URL:       "https://app.example.com/",
		WaitForMs: 1,
		Actions:   []InteractAction{{Type: "click"}},
	}); err == nil || !strings.Contains(err.Error(), "selector, ref, or text") {
		t.Fatalf("expected selector, ref, or text error, got %v", err)
	}

	// 4. Click with All:true and Text (no Selector) resolves by text instead of crashing querySelectorAll("").
	if _, err := r.Execute(context.Background(), Task{
		URL:       "https://app.example.com/",
		WaitForMs: 1,
		Actions:   []InteractAction{{Type: "click", Text: "Next", All: true}},
	}); err != nil {
		t.Fatalf("Execute click by text with All:true: %v", err)
	}
	if textEvaluations.Load() != 3 || clickDispatches.Load() != 2 {
		t.Fatalf("expected 3 text lookups and 2 click dispatches total, got text=%d click=%d", textEvaluations.Load(), clickDispatches.Load())
	}
}
