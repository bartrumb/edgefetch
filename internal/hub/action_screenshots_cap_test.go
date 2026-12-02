package hub

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestExecuteInteractCapsOversizedWorkerActionScreenshots(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	rte.mu.Lock()
	rte.hasBrowser = true
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		shots := []string{
			strings.Repeat("X", 5<<20), // > 4 MiB single cap -> dropped
			strings.Repeat("A", 3<<20), // 3 MiB -> kept (total 3 MiB)
			strings.Repeat("B", 3<<20), // 3 MiB -> kept (total 6 MiB)
			strings.Repeat("C", 3<<20), // 3 MiB -> exceeds 8 MiB total cap -> dropped
		}
		return crawl.Result{
			URL:               rq.URL,
			FinalURL:          rq.URL,
			Status:            http.StatusOK,
			Outcome:           classify.OutcomeOK,
			Rendered:          true,
			Body:              `<html><body><button>Buy</button></body></html>`,
			ActionScreenshots: shots,
		}
	}
	rte.mu.Unlock()

	rec, body := doJSONReq(t, rte.handler, "POST", "/v1/interact", map[string]any{
		"url":                "https://app.example.com/",
		"includeScreenshots": true,
		"actions":            []any{map[string]any{"type": "screenshot"}},
	}, nil, nil)
	if rec.Code != http.StatusOK || body["ok"] != true {
		t.Fatalf("POST /v1/interact failed: code=%d body=%+v", rec.Code, body)
	}
	gotAny, _ := body["actionScreenshots"].([]any)
	if len(gotAny) != 2 {
		t.Fatalf("expected 2 bounded actionScreenshots (6 MiB <= 8 MiB cap, >4 MiB single dropped), got %d", len(gotAny))
	}
}
