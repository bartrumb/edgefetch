package hub

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func interactTestEnv(t *testing.T, body string) (*routeTestEnv, *[]crawl.Request) {
	t.Helper()
	rte := newRouteTestEnv(t, nil)
	seen := &[]crawl.Request{}
	rte.mu.Lock()
	defer rte.mu.Unlock()
	rte.hasBrowser = true
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		*seen = append(*seen, rq)
		results := make([]browser.ActionResult, 0)
		if rq.Interact != nil {
			for i, a := range rq.Interact.Actions {
				results = append(results, browser.ActionResult{Index: i, Type: a.Type})
			}
		}
		return crawl.Result{URL: rq.URL, FinalURL: rq.URL, Status: http.StatusOK, Outcome: classify.OutcomeOK, Rendered: true, ContentType: "text/html", Body: body, ActionResults: results}
	}
	return rte, seen
}

func TestInteractFollowsItsOptions(t *testing.T) {
	rte, seen := interactTestEnv(t, "<html><body><main><h1>Guide</h1><p>"+strings.Repeat("Useful text about the product. ", 40)+"</p></main></body></html>")
	base := map[string]any{
		"url": "https://example.com/", "formats": []any{"markdown", "links"}, "maxChars": 120, "waitForMs": 700, "waitSelector": "#done",
		"blockTrackers": true, "visibility": "private", "actions": []any{map[string]any{"type": "click", "selector": "#buy"}},
	}
	rec, out := doJSONReq(t, rte.handler, "POST", "/v1/interact", base, nil, nil)
	if rec.Code != http.StatusOK || out["visibility"] != "private" || out["truncated"] != true || len(strField(out["markdown"])) > 120 {
		t.Fatalf("code=%d out=%+v", rec.Code, out)
	}
	rq := (*seen)[0]
	if acts := rq.Interact.Actions; len(acts) != 2 || acts[1].Type != "wait" || acts[1].Selector != "#done" || acts[1].WaitMs != 700 {
		t.Fatalf("the waits must also run after the actions: %+v", rq.Interact.Actions)
	}
	if rq.BlockTrackers == nil || !*rq.BlockTrackers || strings.Join(rq.Formats, ",") != "markdown,links" {
		t.Fatalf("options did not reach the node: %+v", rq)
	}
	if acts, _ := out["actions"].([]any); len(acts) != 1 {
		t.Fatalf("the added wait must not be reported as the caller's action: %+v", out["actions"])
	}

	base["offset"] = out["nextOffset"]
	_, second := doJSONReq(t, rte.handler, "POST", "/v1/interact", base, nil, nil)
	if second["offset"] != out["nextOffset"] || second["markdown"] == out["markdown"] {
		t.Fatalf("offset was ignored: %+v", second)
	}
}

func TestInteractRefusesWhatItCannotDo(t *testing.T) {
	rte, seen := interactTestEnv(t, "<p>x</p>")
	for want, payload := range map[string]map[string]any{
		"missing_url_or_session":        {"actions": []any{}},
		"session_cookies_not_supported": {"url": "https://example.com/", "cookies": "sid=1"},
	} {
		if rec, out := doJSONReq(t, rte.handler, "POST", "/v1/interact", payload, nil, nil); rec.Code != http.StatusBadRequest || out["error"] != want {
			t.Fatalf("%s: code=%d out=%+v", want, rec.Code, out)
		}
	}
	if len(*seen) != 0 {
		t.Fatalf("a refused request reached the browser: %+v", *seen)
	}
}

func TestInteractTranscript(t *testing.T) {
	rte, _ := interactTestEnv(t, `<html><body><main><h1>Talk</h1><p>A talk about building things.</p></main>
<transcript-segment-view-model><div>0:01</div><span role="text">Welcome to the talk</span></transcript-segment-view-model></body></html>`)
	_, out := doJSONReq(t, rte.handler, "POST", "/v1/interact", map[string]any{"url": "https://www.youtube.com/watch?v=abc", "formats": []any{"markdown", "transcript"}}, nil, nil)
	if !strings.Contains(strField(out["transcript"]), "Welcome to the talk") || !strings.Contains(strField(out["markdown"]), "## Transcript") {
		t.Fatalf("no transcript: %+v", out)
	}
	rte, _ = interactTestEnv(t, "<html><body><main><h1>Page</h1><p>No captions here.</p></main></body></html>")
	_, out = doJSONReq(t, rte.handler, "POST", "/v1/interact", map[string]any{"url": "https://example.com/", "formats": []any{"transcript"}}, nil, nil)
	if warn, _ := out["formatWarnings"].(map[string]any); out["transcript"] != nil || warn["transcript"] == nil {
		t.Fatalf("want a warning: %+v", out)
	}
}

// The hub that forwards a request reads the stored page with UTF-16 offsets, a node's own hub with byte offsets.
func TestPageOffsetsMatchTheHubThatServesThePage(t *testing.T) {
	md := strings.Repeat("Größe und Höhe 🚲 überprüfen. ", 30)
	h := NewRouteHandler(RouteDeps{})
	t.Cleanup(h.Close)
	var stored string
	relayed := WithRelayCaller(context.Background(), RelayCaller{StoreArtifact: func(s, _ string) string { stored = s; return "md:x" }})
	out := map[string]any{"markdown": md}
	h.cutToMaxChars(relayed, out, ScrapeRequest{MaxChars: 200}, "owner")
	next, _ := out["nextOffset"].(int)
	first := strField(out["markdown"])
	if stored != md || out["totalChars"] != utf16Len(md) || next != utf16Len(first) || next == len(first) {
		t.Fatalf("UTF-16 offsets wanted: total=%v next=%d units=%d bytes=%d", out["totalChars"], next, utf16Len(first), len(first))
	}
	rest := map[string]any{"markdown": md}
	h.cutToMaxChars(relayed, rest, ScrapeRequest{offset: next}, "owner")
	if got := first + " " + strings.TrimSpace(strField(rest["markdown"])); got != strings.TrimSpace(md) {
		t.Fatalf("the pages do not join up:\n%q\n%q", got, md)
	}

	local := map[string]any{"markdown": md}
	h.cutToMaxChars(context.Background(), local, ScrapeRequest{MaxChars: 200}, "owner")
	if local["nextOffset"] != len(strField(local["markdown"])) || local["totalChars"] != len(md) {
		t.Fatalf("byte offsets wanted: %+v", local)
	}
}
