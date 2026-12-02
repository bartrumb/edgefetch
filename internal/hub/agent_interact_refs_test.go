package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestAgentInteractBrowserObserveAndClickByRefAcrossSteps(t *testing.T) {
	var (
		mu             sync.Mutex
		llmTurn        int
		step2Messages  []map[string]any
		sawObserveEnum bool
		sawRefProperty bool
		dispatchedReqs []crawl.Request
	)

	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reqBody struct {
			Messages []map[string]any `json:"messages"`
			Tools    []map[string]any `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&reqBody); err != nil {
			t.Errorf("decode LLM request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		mu.Lock()
		llmTurn++
		turn := llmTurn
		if turn == 1 {
			for _, tl := range reqBody.Tools {
				fn, _ := tl["function"].(map[string]any)
				if fn == nil || fn["name"] != "interact_browser" {
					continue
				}
				params, _ := fn["parameters"].(map[string]any)
				props, _ := params["properties"].(map[string]any)
				acts, _ := props["actions"].(map[string]any)
				items, _ := acts["items"].(map[string]any)
				itemProps, _ := items["properties"].(map[string]any)
				if _, ok := itemProps["ref"].(map[string]any); ok {
					sawRefProperty = true
				}
				if typeProp, ok := itemProps["type"].(map[string]any); ok {
					if enums, ok := typeProp["enum"].([]any); ok {
						for _, e := range enums {
							if e == "observe" {
								sawObserveEnum = true
							}
						}
					}
				}
			}
		}
		if turn == 2 {
			step2Messages = reqBody.Messages
		}
		mu.Unlock()

		switch turn {
		case 1:
			writeJSON(w, http.StatusOK, map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{
					"role": "assistant",
					"tool_calls": []any{map[string]any{
						"id":   "call_obs_1",
						"type": "function",
						"function": map[string]any{
							"name":      "interact_browser",
							"arguments": `{"url":"https://app.example.com/pricing","actions":[{"type":"observe"}]}`,
						},
					}},
				}}},
			})
		case 2:
			writeJSON(w, http.StatusOK, map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{
					"role": "assistant",
					"tool_calls": []any{map[string]any{
						"id":   "call_click_2",
						"type": "function",
						"function": map[string]any{
							"name":      "interact_browser",
							"arguments": `{"actions":[{"type":"click","ref":2}]}`,
						},
					}},
				}}},
			})
		default:
			writeJSON(w, http.StatusOK, map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{
					"role":    "assistant",
					"content": "Annual billing costs $240/yr.",
				}}},
			})
		}
	}))
	defer llmSrv.Close()

	rte := newRouteTestEnv(t, llmSrv.Client())
	rte.mu.Lock()
	rte.hasBrowser = true
	rte.env["EDGEFETCH_LLM_PROVIDER"] = "ollama"
	rte.env["EDGEFETCH_LLM_BASE_URL"] = llmSrv.URL + "/v1"
	rte.env["EDGEFETCH_LLM_MODEL"] = "qwen2.5:7b"
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		mu.Lock()
		dispatchedReqs = append(dispatchedReqs, rq)
		idx := len(dispatchedReqs)
		mu.Unlock()

		if rq.Interact != nil && rq.Interact.CloseSession {
			return crawl.Result{
				Status:    http.StatusOK,
				Outcome:   classify.OutcomeOK,
				SessionID: rq.Interact.SessionID,
			}
		}
		if idx == 1 {
			// Build a 240-line body so tool_result_budget.go exercises line capping while keeping the observe list at the head.
			var extra strings.Builder
			for i := 1; i <= 240; i++ {
				extra.WriteString("<p>Feature row number ")
				extra.WriteString(strings.Repeat("x", 8))
				extra.WriteString("</p>\n")
			}
			return crawl.Result{
				URL:       rq.URL,
				FinalURL:  "https://app.example.com/pricing",
				Status:    http.StatusOK,
				Outcome:   classify.OutcomeOK,
				Rendered:  true,
				SessionID: "efsess_test_b2_session",
				Body:      `<html><head><title>Pricing</title></head><body><main><h1>Pricing</h1><p>Monthly: $29/mo</p>` + extra.String() + `</main></body></html>`,
				ActionResults: []browser.ActionResult{{
					Index:        0,
					Type:         "observe",
					ElementCount: 2,
					Elements:     "[1] link \"Home\" -> /\n[2] button \"Show annual billing\"",
				}},
			}
		}
		return crawl.Result{
			URL:       "https://app.example.com/pricing",
			FinalURL:  "https://app.example.com/pricing",
			Status:    http.StatusOK,
			Outcome:   classify.OutcomeOK,
			Rendered:  true,
			SessionID: "efsess_test_b2_session",
			Body:      `<html><head><title>Pricing</title></head><body><main><h1>Pricing</h1><p>Annual: $240/yr</p></main></body></html>`,
			ActionResults: []browser.ActionResult{{
				Index:      0,
				Type:       "click",
				Dispatch:   "trusted",
				DOMChanged: true,
			}},
		}
	}
	rte.mu.Unlock()

	rec, body := doJSONReq(t, rte.handler, "POST", "/v1/agent", map[string]any{
		"prompt":   "Open https://app.example.com/pricing, switch to annual billing, and report the annual price.",
		"urls":     []string{"https://app.example.com/pricing"},
		"maxSteps": 5,
	}, nil, nil)
	if rec.Code != http.StatusOK || body["ok"] != true {
		t.Fatalf("POST /v1/agent failed: code=%d body=%+v", rec.Code, body)
	}
	if !strings.Contains(strField(body["markdown"]), "$240/yr") {
		t.Fatalf("expected final markdown to mention $240/yr, got %q", strField(body["markdown"]))
	}

	mu.Lock()
	defer mu.Unlock()
	if !sawObserveEnum || !sawRefProperty {
		t.Fatalf("interact_browser schema missing observe (%v) or ref (%v)", sawObserveEnum, sawRefProperty)
	}
	if len(dispatchedReqs) != 3 {
		t.Fatalf("expected 3 browser dispatches (observe, click-by-ref, close), got %d: %+v", len(dispatchedReqs), dispatchedReqs)
	}
	// Step 1: new session, keepSession=true, observe action.
	if dispatchedReqs[0].URL != "https://app.example.com/pricing" || dispatchedReqs[0].Interact == nil || dispatchedReqs[0].Interact.SessionID != "" || !dispatchedReqs[0].Interact.KeepSession {
		t.Fatalf("unexpected step 1 interact request: %+v (interact=%+v)", dispatchedReqs[0], dispatchedReqs[0].Interact)
	}
	// Step 2: reused efsess_test_b2_session with empty URL (preserving refs) and ref=2 click.
	if dispatchedReqs[1].URL != "" || dispatchedReqs[1].Interact == nil || dispatchedReqs[1].Interact.SessionID != "efsess_test_b2_session" || !dispatchedReqs[1].Interact.KeepSession {
		t.Fatalf("unexpected step 2 interact request: %+v (interact=%+v)", dispatchedReqs[1], dispatchedReqs[1].Interact)
	}
	if len(dispatchedReqs[1].Interact.Actions) != 1 || dispatchedReqs[1].Interact.Actions[0].Type != "click" || dispatchedReqs[1].Interact.Actions[0].Ref != 2 {
		t.Fatalf("expected step 2 action click ref=2, got %+v", dispatchedReqs[1].Interact.Actions)
	}
	// Cleanup at run end: closeSession=true on the same backend session.
	if dispatchedReqs[2].Interact == nil || dispatchedReqs[2].Interact.SessionID != "efsess_test_b2_session" || !dispatchedReqs[2].Interact.CloseSession {
		t.Fatalf("expected end-of-run closeSession on efsess_test_b2_session, got %+v", dispatchedReqs[2].Interact)
	}

	// Step 2 LLM prompt must contain the observe list budgeted by tool_result_budget.go.
	foundObserveToolMsg := false
	for _, m := range step2Messages {
		if m["role"] == "tool" {
			content := strField(m["content"])
			if strings.Contains(content, `Interactive elements (observe):`) &&
				strings.Contains(content, `[2] button "Show annual billing"`) &&
				strings.Contains(content, "[truncated:") {
				foundObserveToolMsg = true
			}
		}
	}
	if !foundObserveToolMsg {
		t.Fatalf("expected step 2 tool message to include observe list and budget truncation marker; got %+v", step2Messages)
	}
}
