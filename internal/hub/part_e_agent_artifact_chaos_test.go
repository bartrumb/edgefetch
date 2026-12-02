package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestPartEReadArtifactPagingConcatMatchesOriginalByteForByte(t *testing.T) {
	var htmlBuilder strings.Builder
	htmlBuilder.WriteString("<!doctype html><html><head><title>Large Paged Spec</title></head><body><main><h1>Distributed Architecture Spec</h1>")
	for i := 1; i <= 260; i++ {
		fmt.Fprintf(&htmlBuilder, "<h2>Chapter %03d</h2><p>Paragraph %03d: deterministic payload block %s with unicode Ω≈ç√∫˜µ≤≥÷ verification token-%04d.</p>",
			i, i, strings.Repeat("alpha-bravo-charlie-", 9), i)
	}
	htmlBuilder.WriteString("</main></body></html>")
	fullHTML := htmlBuilder.String()

	var (
		mu             sync.Mutex
		turn           int
		artifactID     string
		nextOff        int
		collectedParts []string
	)

	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reqBody map[string]any
		_ = json.NewDecoder(r.Body).Decode(&reqBody)
		msgs, _ := reqBody["messages"].([]any)

		mu.Lock()
		turn++
		curTurn := turn
		if curTurn == 2 {
			// Extract artifactId from turn-1 scrape truncation notice, then read from offset 0 in 20,000-byte slices!
			for _, rawM := range msgs {
				m, _ := rawM.(map[string]any)
				if strField(m["role"]) == "tool" {
					content := strField(m["content"])
					const marker = "artifactId="
					if idx := strings.Index(content, marker); idx >= 0 {
						rest := content[idx+len(marker):]
						if sp := strings.IndexByte(rest, ' '); sp > 0 {
							artifactID = rest[:sp]
						}
					}
				}
			}
			nextOff = 0
		} else if curTurn > 2 {
			// Last tool message holds the exact slice returned by read_artifact!
			for i := len(msgs) - 1; i >= 0; i-- {
				m, _ := msgs[i].(map[string]any)
				if strField(m["role"]) == "tool" {
					slice := strField(m["content"])
					collectedParts = append(collectedParts, slice)
					nextOff += len(slice)
					break
				}
			}
		}
		aid := artifactID
		off := nextOff
		lastSliceLen := -1
		if len(collectedParts) > 0 {
			lastSliceLen = len(collectedParts[len(collectedParts)-1])
		}
		mu.Unlock()

		if curTurn == 1 {
			writeJSON(w, http.StatusOK, map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{
					"role": "assistant",
					"tool_calls": []any{map[string]any{
						"id": "call_s1", "type": "function",
						"function": map[string]any{"name": "scrape_url", "arguments": `{"url":"https://spec.example.com/manual"}`},
					}},
				}}},
			})
			return
		}

		const pageLimit = 12000
		if aid != "" && (lastSliceLen == -1 || lastSliceLen == pageLimit) {
			argsJSON, _ := json.Marshal(map[string]any{
				"artifactId": aid,
				"offset":     off,
				"limit":      pageLimit,
			})
			writeJSON(w, http.StatusOK, map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{
					"role": "assistant",
					"tool_calls": []any{map[string]any{
						"id": "call_ra_" + strconv.Itoa(curTurn), "type": "function",
						"function": map[string]any{"name": "read_artifact", "arguments": string(argsJSON)},
					}},
				}}},
			})
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{
				"role":    "assistant",
				"content": "Finished reading all slices.",
			}}},
		})
	}))
	defer llmSrv.Close()

	rte := newRouteTestEnv(t, llmSrv.Client())
	rte.mu.Lock()
	rte.env["EDGEFETCH_LLM_PROVIDER"] = "ollama"
	rte.env["EDGEFETCH_LLM_BASE_URL"] = llmSrv.URL + "/v1"
	rte.env["EDGEFETCH_LLM_MODEL"] = "qwen2.5:7b"
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		return crawl.Result{
			URL:         rq.URL,
			FinalURL:    rq.URL,
			Status:      http.StatusOK,
			Outcome:     classify.OutcomeOK,
			ContentType: "text/html; charset=utf-8",
			Body:        fullHTML,
		}
	}
	rte.mu.Unlock()

	// Scrape directly once to capture the exact full ground-truth Markdown stored in the artifact cache.
	scRec, scBody := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{
		"url":     "https://spec.example.com/manual",
		"formats": []string{"markdown"},
	}, nil, nil)
	if scRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/scrape failed: %d %+v", scRec.Code, scBody)
	}
	wantFullMarkdown := strField(scBody["markdown"])
	if len(wantFullMarkdown) < 60_000 {
		t.Fatalf("expected >= 60 KiB markdown document, got %d bytes", len(wantFullMarkdown))
	}

	agRec, agBody := doJSONReq(t, rte.handler, "POST", "/v1/agent", map[string]any{
		"prompt":   "Read the entire manual at https://spec.example.com/manual via read_artifact slices.",
		"urls":     []string{"https://spec.example.com/manual"},
		"maxSteps": 12,
	}, nil, nil)
	if agRec.Code != http.StatusOK || agBody["ok"] != true {
		t.Fatalf("POST /v1/agent failed: code=%d body=%+v", agRec.Code, agBody)
	}

	mu.Lock()
	slices := append([]string(nil), collectedParts...)
	mu.Unlock()

	if len(slices) < 4 {
		t.Fatalf("expected >= 4 read_artifact slices, got %d", len(slices))
	}
	reconstructed := strings.Join(slices, "")
	if reconstructed != wantFullMarkdown {
		t.Fatalf("reconstructed slices (%d bytes across %d slices) != original markdown (%d bytes)",
			len(reconstructed), len(slices), len(wantFullMarkdown))
	}
}

func TestPartE50AgentRunsInjectedErrorsAndTimeoutsZeroSessionLeaks(t *testing.T) {
	var (
		mu            sync.Mutex
		openBackend   = map[string]bool{}
		totalMinted   int
		totalClosed   int
		serverClosing = make(chan struct{})
	)
	defer close(serverClosing)

	rte := newRouteTestEnv(t, http.DefaultClient)
	origDispatch := rte.handler.deps.DispatchFetch
	rte.handler.deps.DispatchFetch = func(dCtx context.Context, call crawl.FetchCall, target, site string, hdr http.Header) (crawl.FetchReply, string, int, error) {
		if err := dCtx.Err(); err != nil {
			return crawl.FetchReply{}, "", http.StatusGatewayTimeout, err
		}
		return origDispatch(dCtx, call, target, site, hdr)
	}

	for runIdx := 0; runIdx < 50; runIdx++ {
		mode := runIdx % 5
		var turnMu sync.Mutex
		turn := 0

		llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			turnMu.Lock()
			turn++
			cur := turn
			turnMu.Unlock()

			if cur == 1 {
				writeJSON(w, http.StatusOK, map[string]any{
					"choices": []any{map[string]any{"message": map[string]any{
						"role": "assistant",
						"tool_calls": []any{map[string]any{
							"id": "call_1", "type": "function",
							"function": map[string]any{
								"name":      "interact_browser",
								"arguments": fmt.Sprintf(`{"url":"https://app.example.com/run-%d","actions":[{"type":"observe"}]}`, runIdx),
							},
						}},
					}}},
				})
				return
			}

			switch mode {
			case 0: // Normal completion after step 1
				writeJSON(w, http.StatusOK, map[string]any{
					"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "Done."}}},
				})
			case 1: // Caller context timeout while LLM turn 2 is in flight
				select {
				case <-r.Context().Done():
				case <-serverClosing:
				case <-time.After(150 * time.Millisecond):
				}
			case 2: // LLM HTTP 500 failure after session was minted
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "upstream_llm_crash"})
			case 3: // Malformed JSON tool arguments on turn 2, then completion
				if cur == 2 {
					writeJSON(w, http.StatusOK, map[string]any{
						"choices": []any{map[string]any{"message": map[string]any{
							"role": "assistant",
							"tool_calls": []any{map[string]any{
								"id": "call_bad", "type": "function",
								"function": map[string]any{"name": "interact_browser", "arguments": `{not-valid-json`},
							}},
						}}},
					})
					return
				}
				writeJSON(w, http.StatusOK, map[string]any{
					"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "Recovered."}}},
				})
			case 4: // Step 1 returned 422 action error AFTER worker minted session; turn 2 finishes
				writeJSON(w, http.StatusOK, map[string]any{
					"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "Handled 422."}}},
				})
			}
		}))

		rte.mu.Lock()
		rte.hasBrowser = true
		rte.handler.deps.OperatorClient = llmSrv.Client()
		rte.env["EDGEFETCH_LLM_PROVIDER"] = "ollama"
		rte.env["EDGEFETCH_LLM_BASE_URL"] = llmSrv.URL + "/v1"
		rte.env["EDGEFETCH_LLM_MODEL"] = "qwen2.5:7b"
		sidForRun := fmt.Sprintf("efsess_chaos_%02d", runIdx)
		rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
			if rq.Interact != nil && rq.Interact.CloseSession {
				mu.Lock()
				if openBackend[rq.Interact.SessionID] {
					delete(openBackend, rq.Interact.SessionID)
					totalClosed++
				}
				mu.Unlock()
				return crawl.Result{Status: http.StatusOK, Outcome: classify.OutcomeOK, SessionID: rq.Interact.SessionID}
			}
			mu.Lock()
			if !openBackend[sidForRun] {
				openBackend[sidForRun] = true
				totalMinted++
			}
			mu.Unlock()
			if mode == 4 {
				return crawl.Result{
					URL: rq.URL, FinalURL: rq.URL,
					Status: http.StatusUnprocessableEntity, Outcome: classify.OutcomeError,
					Problem:  "interact action 0 (click): selector #missing not found",
					Rendered: true, SessionID: sidForRun,
				}
			}
			return crawl.Result{
				URL: rq.URL, FinalURL: rq.URL,
				Status: http.StatusOK, Outcome: classify.OutcomeOK,
				Rendered: true, SessionID: sidForRun,
				Body: `<html><body><button>Next</button></body></html>`,
			}
		}
		rte.mu.Unlock()

		ctx := context.Background()
		var cancel context.CancelFunc
		if mode == 1 {
			ctx, cancel = context.WithTimeout(ctx, 45*time.Millisecond)
		} else {
			ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		}
		rawBody, _ := json.Marshal(map[string]any{
			"prompt":   fmt.Sprintf("Inspect https://app.example.com/run-%d", runIdx),
			"urls":     []string{fmt.Sprintf("https://app.example.com/run-%d", runIdx)},
			"maxSteps": 4,
		})
		req := httptest.NewRequest("POST", "/v1/agent", bytes.NewReader(rawBody)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		rte.handler.ServeHTTP(rec, req)
		cancel()
		llmSrv.CloseClientConnections()
		llmSrv.Close()
	}

	mu.Lock()
	leakedBackend := len(openBackend)
	minted := totalMinted
	closed := totalClosed
	mu.Unlock()

	rte.handler.mem.mu.Lock()
	leakedHubEntries := len(rte.handler.mem.interactSessions)
	rte.handler.mem.mu.Unlock()

	t.Logf("[Part E 50-run chaos] totalMinted=%d totalClosed=%d leakedBackend=%d leakedHubEntries=%d",
		minted, closed, leakedBackend, leakedHubEntries)
	if minted != 50 || closed != 50 || leakedBackend != 0 || leakedHubEntries != 0 {
		t.Fatalf("expected 50/50 sessions minted & closed with 0 leaks; got minted=%d closed=%d leakedBackend=%d leakedHubEntries=%d",
			minted, closed, leakedBackend, leakedHubEntries)
	}
}
