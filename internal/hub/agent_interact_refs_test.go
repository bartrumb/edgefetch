package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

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

func TestAgentInteractBrowserClosesRetainedSessionOnTimeoutAndFailedFirstStep(t *testing.T) {
	t.Run("context_timeout_still_sends_close_session", func(t *testing.T) {
		var (
			mu          sync.Mutex
			turn        int
			dispatched  []crawl.Request
			sawCloseSID string
		)
		serverDone := make(chan struct{})
		llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			turn++
			cur := turn
			mu.Unlock()
			if cur == 1 {
				writeJSON(w, http.StatusOK, map[string]any{
					"choices": []any{map[string]any{"message": map[string]any{
						"role": "assistant",
						"tool_calls": []any{map[string]any{
							"id":   "call_t1",
							"type": "function",
							"function": map[string]any{
								"name":      "interact_browser",
								"arguments": `{"url":"https://app.example.com/slow","actions":[{"type":"observe"}]}`,
							},
						}},
					}}},
				})
				return
			}
			// Block until caller request context cancels/times out!
			select {
			case <-r.Context().Done():
			case <-serverDone:
			}
		}))
		defer func() {
			close(serverDone)
			llmSrv.Close()
		}()

		rte := newRouteTestEnv(t, llmSrv.Client())
		origDispatch := rte.handler.deps.DispatchFetch
		rte.handler.deps.DispatchFetch = func(dCtx context.Context, call crawl.FetchCall, target, site string, hdr http.Header) (crawl.FetchReply, string, int, error) {
			if err := dCtx.Err(); err != nil {
				return crawl.FetchReply{}, "", http.StatusGatewayTimeout, err
			}
			return origDispatch(dCtx, call, target, site, hdr)
		}
		rte.mu.Lock()
		rte.hasBrowser = true
		rte.env["EDGEFETCH_LLM_PROVIDER"] = "ollama"
		rte.env["EDGEFETCH_LLM_BASE_URL"] = llmSrv.URL + "/v1"
		rte.env["EDGEFETCH_LLM_MODEL"] = "qwen2.5:7b"
		rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
			mu.Lock()
			dispatched = append(dispatched, rq)
			if rq.Interact != nil && rq.Interact.CloseSession {
				sawCloseSID = rq.Interact.SessionID
			}
			mu.Unlock()
			return crawl.Result{
				URL:       rq.URL,
				FinalURL:  "https://app.example.com/slow",
				Status:    http.StatusOK,
				Outcome:   classify.OutcomeOK,
				Rendered:  true,
				SessionID: "efsess_timeout_must_close",
				Body:      `<html><body><button>Continue</button></body></html>`,
			}
		}
		rte.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer cancel()
		rawBody, _ := json.Marshal(map[string]any{
			"prompt":   "Inspect slow page",
			"urls":     []string{"https://app.example.com/slow"},
			"maxSteps": 4,
		})
		req := httptest.NewRequest("POST", "/v1/agent", bytes.NewReader(rawBody)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		rte.handler.ServeHTTP(rec, req)

		mu.Lock()
		gotClose := sawCloseSID
		mu.Unlock()
		if gotClose != "efsess_timeout_must_close" {
			t.Fatalf("expected backend CloseSession for efsess_timeout_must_close after agent context timeout, got %q (dispatches=%d)", gotClose, len(dispatched))
		}
	})

	t.Run("non_200_first_interact_step_still_closes_minted_session", func(t *testing.T) {
		var (
			mu          sync.Mutex
			turn        int
			sawCloseSID string
		)
		llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			turn++
			cur := turn
			mu.Unlock()
			if cur == 1 {
				writeJSON(w, http.StatusOK, map[string]any{
					"choices": []any{map[string]any{"message": map[string]any{
						"role": "assistant",
						"tool_calls": []any{map[string]any{
							"id":   "call_err1",
							"type": "function",
							"function": map[string]any{
								"name":      "interact_browser",
								"arguments": `{"url":"https://app.example.com/flaky","actions":[{"type":"click","selector":"#missing"}]}`,
							},
						}},
					}}},
				})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{
					"role":    "assistant",
					"content": "Interaction failed cleanly.",
				}}},
			})
		}))
		defer llmSrv.Close()

		rte := newRouteTestEnv(t, llmSrv.Client())
		origDispatch := rte.handler.deps.DispatchFetch
		rte.handler.deps.DispatchFetch = func(dCtx context.Context, call crawl.FetchCall, target, site string, hdr http.Header) (crawl.FetchReply, string, int, error) {
			if err := dCtx.Err(); err != nil {
				return crawl.FetchReply{}, "", http.StatusGatewayTimeout, err
			}
			return origDispatch(dCtx, call, target, site, hdr)
		}
		rte.mu.Lock()
		rte.hasBrowser = true
		rte.env["EDGEFETCH_LLM_PROVIDER"] = "ollama"
		rte.env["EDGEFETCH_LLM_BASE_URL"] = llmSrv.URL + "/v1"
		rte.env["EDGEFETCH_LLM_MODEL"] = "qwen2.5:7b"
		rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
			mu.Lock()
			if rq.Interact != nil && rq.Interact.CloseSession {
				sawCloseSID = rq.Interact.SessionID
			}
			mu.Unlock()
			if rq.Interact != nil && rq.Interact.CloseSession {
				return crawl.Result{Status: http.StatusOK, Outcome: classify.OutcomeOK, SessionID: rq.Interact.SessionID}
			}
			// Simulate action failure (HTTP 422 from ExecuteInteract) after worker already retained a browser session!
			return crawl.Result{
				URL:       rq.URL,
				FinalURL:  rq.URL,
				Status:    http.StatusUnprocessableEntity,
				Outcome:   classify.OutcomeError,
				Problem:   "interact action 0 (click): selector #missing not found",
				Rendered:  true,
				SessionID: "efsess_failed_step1_must_close",
			}
		}
		rte.mu.Unlock()

		rec, _ := doJSONReq(t, rte.handler, "POST", "/v1/agent", map[string]any{
			"prompt":   "Try clicking #missing on https://app.example.com/flaky",
			"urls":     []string{"https://app.example.com/flaky"},
			"maxSteps": 3,
		}, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		mu.Lock()
		gotClose := sawCloseSID
		mu.Unlock()
		if gotClose != "efsess_failed_step1_must_close" {
			t.Fatalf("expected backend CloseSession for efsess_failed_step1_must_close after non-200 interact step, got %q", gotClose)
		}
	})
}
