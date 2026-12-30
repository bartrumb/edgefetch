package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func (h *RouteHandler) agentCall(ctx context.Context, c agentloop.ResearchCall, hdr http.Header, p AuthPrincipal) agentloop.ResearchReply {
	return h.agentCallWithRun(ctx, c, hdr, p, nil, false)
}

const scrapeTwoPages = `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[
	{"id":"a","type":"function","function":{"name":"scrape_url","arguments":"{\"url\":\"https://example.com/a\"}"}},
	{"id":"b","type":"function","function":{"name":"scrape_url","arguments":"{\"url\":\"https://example.com/b\"}"}}]}}]}`

func says(text string) string {
	b, _ := json.Marshal(text)
	return `{"choices":[{"message":{"role":"assistant","content":` + string(b) + `}}]}`
}

// agentEnv is a hub whose model gives the replies in order, and repeats the last one. asked holds what it was sent.
func agentEnv(t *testing.T, replies ...string) (rte *routeTestEnv, asked *[]string) {
	t.Helper()
	asked = &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*asked = append(*asked, string(b))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, replies[min(len(*asked), len(replies))-1])
	}))
	t.Cleanup(srv.Close)
	rte = newRouteTestEnv(t, srv.Client())
	rte.env["EDGEFETCH_LLM_PROVIDER"] = "ollama"
	rte.env["EDGEFETCH_LLM_BASE_URL"] = srv.URL + "/v1"
	rte.env["EDGEFETCH_LLM_MODEL"] = "m"
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		return crawl.Result{
			ID: rq.ID, URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, ContentType: "text/html",
			Body: "<html><head><title>Plans</title></head><body><main><h1>Plans</h1><p>The team plan costs $12 per seat.</p></main></body></html>",
		}
	}
	return rte, asked
}

func TestAgentFollowUpKnowsTheEarlierRun(t *testing.T) {
	rte, asked := agentEnv(t, scrapeTwoPages, says("The team plan costs $12 per seat."), says("It is $144 per year for one seat."))
	_, first := doJSONReq(t, rte.handler, "POST", "/v1/agent", map[string]any{"prompt": "What does the team plan cost?"}, nil, nil)
	if first["pagesRead"] != 2.0 || first["stopReason"] != "completed" {
		t.Fatalf("first run: %v", first)
	}
	_, next := doJSONReq(t, rte.handler, "POST", "/v1/agent", map[string]any{"prompt": "And per year?", "threadId": first["id"]}, nil, nil)
	if next["threadId"] != first["threadId"] || next["id"] == first["id"] || !strings.Contains(strField(next["markdown"]), "$144") {
		t.Fatalf("follow-up: %v", next)
	}
	if last := (*asked)[len(*asked)-1]; !strings.Contains(last, "The team plan costs $12 per seat.") {
		t.Fatalf("the model does not see the earlier findings: %s", last)
	}
}

func TestAgentEventsNameEveryStep(t *testing.T) {
	rte, _ := agentEnv(t, scrapeTwoPages, says("The team plan costs $12 per seat."))
	rec, _ := doJSONReq(t, rte.handler, "POST", "/v1/agent", map[string]any{"prompt": "What does the team plan cost?", "stream": true}, nil, nil)
	var events []string
	for _, m := range regexp.MustCompile(`(?m)^event: (\S+)$`).FindAllStringSubmatch(rec.Body.String(), -1) {
		events = append(events, strings.TrimPrefix(m[1], "agent."))
	}
	// A model turn, its two calls and their two results, the turn with the answer, the closing span.
	if got := strings.Join(events, " "); got != "started trace action action trace trace trace trace completed" {
		t.Fatalf("events: %s", got)
	}
}

func TestCancelledAgentStaysCancelled(t *testing.T) {
	rte, asked := agentEnv(t, scrapeTwoPages, says("The team plan costs $12 per seat."))
	read := rte.mockHandler
	var cancelled atomic.Value
	rte.mockHandler = func(rq crawl.Request, o crawl.Options) crawl.Result {
		rte.handler.mem.mu.RLock()
		for key := range rte.handler.mem.jobs {
			cancelled.Store(strings.TrimPrefix(key, "agent:"))
		}
		rte.handler.mem.mu.RUnlock()
		if id, _ := cancelled.Load().(string); id != "" {
			doJSONReq(t, rte.handler, "DELETE", "/v1/agent/"+id, nil, nil, nil)
		}
		return read(rq, o)
	}
	_, out := doJSONReq(t, rte.handler, "POST", "/v1/agent", map[string]any{"prompt": "What does the team plan cost?"}, nil, nil)
	id, _ := cancelled.Load().(string)
	if id == "" || out["status"] != "cancelled" || len(*asked) != 1 {
		t.Fatalf("cancelled %q, %d model calls, answer %v", id, len(*asked), out)
	}
	if _, stored := doJSONReq(t, rte.handler, "GET", "/v1/agent/"+id, nil, nil, nil); stored["status"] != "cancelled" {
		t.Fatalf("stored: %v", stored)
	}
}

func TestAgentWithoutRetentionStoresNothing(t *testing.T) {
	rte, _ := agentEnv(t, scrapeTwoPages, says("The team plan costs $12 per seat."))
	_, out := doJSONReq(t, rte.handler, "POST", "/v1/agent", map[string]any{"prompt": "What does the team plan cost?", "zeroDataRetention": true}, nil, nil)
	if out["status"] != "completed" {
		t.Fatalf("%v", out)
	}
	if rec, _ := doJSONReq(t, rte.handler, "GET", "/v1/agent/"+strField(out["id"]), nil, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("the run was stored: %d", rec.Code)
	}
	if n := len(rte.handler.mem.artifacts); n != 0 {
		t.Fatalf("%d pages were stored", n)
	}
}

func TestAgentMemberArtifactsStayPrivate(t *testing.T) {
	rte, _ := agentEnv(t, scrapeTwoPages, says("The team plan costs $12 per seat."))
	member := &AuthPrincipal{Authenticated: true, Role: "member", UserID: "gh_99", Scopes: []string{"crawl:fetch", "crawl:read"}}
	_, out := doJSONReq(t, rte.handler, "POST", "/v1/agent", map[string]any{"prompt": "What does the team plan cost?"}, nil, member)
	if out["status"] != "completed" {
		t.Fatalf("member agent run: %v", out)
	}
	rte.handler.mem.mu.RLock()
	for id, art := range rte.handler.mem.artifacts {
		if art.visibility != "private" || art.ownerID != "gh_99" {
			rte.handler.mem.mu.RUnlock()
			t.Fatalf("artifact %s leaked with visibility=%q ownerID=%q, want private/gh_99", id, art.visibility, art.ownerID)
		}
	}
	rte.handler.mem.mu.RUnlock()

	// Even if agentCall receives a non-ephemeral scrape for a member or private request, the stored artifact must stay private.
	rep := rte.handler.agentCall(t.Context(), agentloop.ResearchCall{
		Op:      "scrape",
		Payload: map[string]any{"url": "https://example.com/private-doc", "formats": []any{"markdown"}},
	}, nil, *member)
	if rep.Status != http.StatusOK || strField(rep.Body["markdownArtifactId"]) == "" {
		t.Fatalf("direct member agentCall scrape failed: status=%d body=%v", rep.Status, rep.Body)
	}
	rte.handler.mem.mu.RLock()
	defer rte.handler.mem.mu.RUnlock()
	art, ok := rte.handler.mem.artifacts[strField(rep.Body["markdownArtifactId"])]
	if !ok || art.visibility != "private" || art.ownerID != "gh_99" {
		t.Fatalf("direct member agentCall artifact leaked: ok=%v vis=%q owner=%q", ok, art.visibility, art.ownerID)
	}
}
