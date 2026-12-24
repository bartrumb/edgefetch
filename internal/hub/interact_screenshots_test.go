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

func TestInteractResumedSessionBackfillsURLAndSuppressesUnrequestedRecords(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	rte.mu.Lock()
	rte.hasBrowser = true
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		pageHTML := `<!doctype html><html><head><title>App</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"SoftwareApplication","name":"EdgeFetch","description":"Web scraping engine"}</script></head><body><main><h1>EdgeFetch</h1><p>` +
			`Self-hosted web scraping engine with 491 adapters and clean Markdown output. ` +
			`</p><button>Go</button></main></body></html>`
		return crawl.Result{
			URL:           rq.URL,
			FinalURL:      "https://example.com/app",
			Status:        http.StatusOK,
			Outcome:       classify.OutcomeOK,
			Rendered:      true,
			Body:          pageHTML,
			SessionID:     "bsess_1",
			ActionResults: []browser.ActionResult{{Index: 0, Type: "observe", ElementCount: 1, Elements: `[1] button "Go"`}},
		}
	}
	rte.mu.Unlock()

	rec1, b1 := doJSONReq(t, rte.handler, "POST", "/v1/interact", map[string]any{
		"url":         "https://example.com/app",
		"keepSession": true,
		"maxChars":    500,
		"actions":     []any{map[string]any{"type": "observe"}},
	}, nil, nil)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first interact failed: code=%d body=%+v", rec1.Code, b1)
	}
	if _, hasRecords := b1["records"]; hasRecords {
		t.Fatalf("unrequested records leaked on /v1/interact: %+v", b1)
	}
	if _, hasReturned := b1["returned"]; hasReturned {
		t.Fatalf("unrequested records returned/total leaked on /v1/interact: %+v", b1)
	}
	sid, _ := b1["sessionId"].(string)
	if sid == "" {
		t.Fatalf("expected sessionId on keepSession=true, got %+v", b1)
	}

	// Resume session without url: top-level "url" must be backfilled from finalUrl/session URL.
	rec2, b2 := doJSONReq(t, rte.handler, "POST", "/v1/interact", map[string]any{
		"sessionId":    sid,
		"closeSession": true,
		"maxChars":     120,
		"actions":      []any{map[string]any{"type": "observe"}},
	}, nil, nil)
	if rec2.Code != http.StatusOK {
		t.Fatalf("resumed interact failed: code=%d body=%+v", rec2.Code, b2)
	}
	if b2["url"] != "https://example.com/app" {
		t.Fatalf("resumed interact must backfill top-level url, got %#v", b2["url"])
	}
	if _, hasRecords := b2["records"]; hasRecords {
		t.Fatalf("resumed interact must not leak unrequested records: %+v", b2)
	}
}
