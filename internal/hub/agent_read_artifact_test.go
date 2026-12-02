package hub

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestAgentReadArtifactEndToEnd(t *testing.T) {
	// Build a ~24k-char HTML article (< 180 lines) whose target fact sits past offset 15,000.
	var htmlBuf strings.Builder
	htmlBuf.WriteString("<!doctype html><html><head><title>Long Spec</title></head><body><main><h1>Specification</h1>")
	for i := 1; i <= 110; i++ {
		fmt.Fprintf(&htmlBuf, "<p>Section %03d: %s</p>", i, strings.Repeat("alpha beta gamma delta ", 8))
	}
	htmlBuf.WriteString("<p>DEEP_SLICE_FACT: AURORA-7749-VERIFIED</p>")
	for i := 111; i <= 125; i++ {
		fmt.Fprintf(&htmlBuf, "<p>Appendix %03d: %s</p>", i, strings.Repeat("omega sigma tau ", 6))
	}
	htmlBuf.WriteString("</main></body></html>")
	longHTML := htmlBuf.String()

	reHint := regexp.MustCompile(`use read_artifact with artifactId=([a-z0-9:]+) offset=(\d+) to read more`)

	var turn int
	var sawReadArtifactTool bool
	var capturedArtifactID string
	var secondSliceMsg string

	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
			Messages []struct {
				Role    string `json:"role"`
				Name    string `json:"name"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(raw, &req)
		for _, tl := range req.Tools {
			if tl.Function.Name == "read_artifact" {
				sawReadArtifactTool = true
			}
		}

		turn++
		w.Header().Set("Content-Type", "application/json")
		switch turn {
		case 1:
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[
				{"id":"call_scrape_1","type":"function","function":{"name":"scrape_url","arguments":"{\"url\":\"https://docs.example.com/spec\"}"}}
			]}}]}`))
		case 2:
			var scrapeToolContent string
			for _, m := range req.Messages {
				if m.Role == "tool" {
					scrapeToolContent = m.Content
				}
			}
			if strings.Contains(scrapeToolContent, "AURORA-7749-VERIFIED") {
				t.Errorf("turn 2: expected long page to be truncated before deep fact")
			}
			match := reHint.FindStringSubmatch(scrapeToolContent)
			if len(match) != 3 {
				t.Errorf("turn 2: missing read_artifact truncation marker in tool output; tail=%q", scrapeToolContent[max(0, len(scrapeToolContent)-200):])
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"missing marker"}}]}`))
				return
			}
			capturedArtifactID = match[1]
			argsJSON, _ := json.Marshal(map[string]any{
				"artifactId": capturedArtifactID,
				"offset":     15000,
				"limit":      12000,
			})
			respJSON, _ := json.Marshal(map[string]any{
				"choices": []any{
					map[string]any{
						"message": map[string]any{
							"role":    "assistant",
							"content": "",
							"tool_calls": []any{
								map[string]any{
									"id":   "call_art_2",
									"type": "function",
									"function": map[string]any{
										"name":      "read_artifact",
										"arguments": string(argsJSON),
									},
								},
							},
						},
					},
				},
			})
			_, _ = w.Write(respJSON)
		default:
			for _, m := range req.Messages {
				if m.Role == "tool" {
					secondSliceMsg = m.Content
				}
			}
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"Verified code: AURORA-7749-VERIFIED (https://docs.example.com/spec)"}}]}`))
		}
	}))
	defer llmSrv.Close()

	rte := newRouteTestEnv(t, llmSrv.Client())
	rte.env["EDGEFETCH_LLM_PROVIDER"] = "ollama"
	rte.env["EDGEFETCH_LLM_BASE_URL"] = llmSrv.URL
	rte.env["EDGEFETCH_LLM_MODEL"] = "llama3"
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		return crawl.Result{
			ID: rq.ID, URL: rq.URL, FinalURL: rq.URL, Status: 200,
			Outcome: classify.OutcomeOK, ContentType: "text/html; charset=utf-8",
			Body: longHTML,
		}
	}

	rec, body := doJSONReq(t, rte.handler, "POST", "/v1/agent", map[string]any{
		"prompt":   "Find the DEEP_SLICE_FACT value in https://docs.example.com/spec",
		"urls":     []string{"https://docs.example.com/spec"},
		"maxSteps": 5,
		"maxPages": 4,
		"llm": map[string]any{
			"provider": "ollama",
			"baseUrl":  llmSrv.URL,
			"model":    "llama3",
		},
	}, nil, nil)

	if rec.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !sawReadArtifactTool {
		t.Fatalf("expected read_artifact in BuildAgentTools tool definitions")
	}
	if capturedArtifactID == "" {
		t.Fatalf("expected non-empty artifactId in scrape_url truncation marker")
	}
	if !strings.Contains(secondSliceMsg, "AURORA-7749-VERIFIED") {
		t.Fatalf("expected read_artifact(offset=15000) slice to contain deep fact, got len=%d preview=%q", len(secondSliceMsg), secondSliceMsg[:min(200, len(secondSliceMsg))])
	}
	if !strings.Contains(strField(body["markdown"]), "AURORA-7749-VERIFIED") {
		t.Fatalf("expected final agent markdown to include AURORA-7749-VERIFIED, got %v", body["markdown"])
	}
	if gotPages, _ := body["pagesRead"].(float64); gotPages != 1 {
		t.Fatalf("read_artifact should not consume extra page budget; got pagesRead=%v", body["pagesRead"])
	}
}
