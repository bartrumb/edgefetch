package hub

import (
	"net/http"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestInteractActionScreenshotsForwardedOnlyBehindFlag(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	rte.mu.Lock()
	rte.hasBrowser = true
	var seenInclude []bool
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		inc := rq.Interact != nil && rq.Interact.IncludeScreenshots
		seenInclude = append(seenInclude, inc)
		return crawl.Result{
			URL:               rq.URL,
			FinalURL:          rq.URL,
			Status:            http.StatusOK,
			Outcome:           classify.OutcomeOK,
			Rendered:          true,
			Body:              `<html><body><button>Buy</button></body></html>`,
			ActionResults:     []browser.ActionResult{{Index: 0, Type: "observe", ElementCount: 1, Elements: `[1] button "Buy"`}},
			ActionScreenshots: []string{"/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAA=="},
		}
	}
	rte.mu.Unlock()

	recOff, bOff := doJSONReq(t, rte.handler, "POST", "/v1/interact", map[string]any{
		"url":     "https://example.com/",
		"actions": []any{map[string]any{"type": "observe"}},
	}, nil, nil)
	if recOff.Code != http.StatusOK || bOff["actionScreenshots"] != nil {
		t.Fatalf("expected actionScreenshots omitted when includeScreenshots=false, got code=%d body=%+v", recOff.Code, bOff)
	}
	if _, dup := bOff["actionResults"]; dup {
		t.Fatalf("expected /v1/interact to return actions only (no duplicate actionResults), got %+v", bOff)
	}
	if acts, _ := bOff["actions"].([]any); len(acts) != 1 {
		t.Fatalf("expected 1 action in /v1/interact actions, got %+v", bOff["actions"])
	}

	recOn, bOn := doJSONReq(t, rte.handler, "POST", "/v1/interact", map[string]any{
		"url":                "https://example.com/",
		"includeScreenshots": true,
		"actions":            []any{map[string]any{"type": "observe"}},
	}, nil, nil)
	shots, _ := bOn["actionScreenshots"].([]any)
	if recOn.Code != http.StatusOK || len(shots) != 1 {
		t.Fatalf("expected 1 actionScreenshot when includeScreenshots=true, got code=%d body=%+v", recOn.Code, bOn)
	}
	if len(seenInclude) != 2 || seenInclude[0] != false || seenInclude[1] != true {
		t.Fatalf("unexpected IncludeScreenshots propagation: %+v", seenInclude)
	}
}
