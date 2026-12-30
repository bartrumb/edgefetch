package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
	"github.com/bartrumb/edgefetch/v2/internal/compat"
)

// HandleCompat serves Firecrawl v2 (`/v2/*`, `/compat/firecrawl/v2/*`) and Tavily (`/compat/tavily/*`) clients.
// Package compat decides what a call gets and how its answer reads.
func (h *RouteHandler) HandleCompat(w http.ResponseWriter, r *http.Request) bool {
	p := h.principalOf(r)
	request := compat.Request{
		Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Accept: r.Header.Get("Accept"),
		UserID: p.EffectiveOwnerID(), HasCookie: r.Header.Get("Cookie") != "" || r.Header.Get("Cookie2") != "",
	}
	if !strings.HasPrefix(request.Path, "/v2/") && !strings.HasPrefix(request.Path, "/compat/") {
		return false
	}
	if p.Authenticated {
		request.Scopes = []string{}
		for _, scope := range []string{"crawl:read", "crawl:fetch", "mcp:call"} {
			if p.HasScope(scope) {
				request.Scopes = append(request.Scopes, scope)
			}
		}
	}
	var body []byte
	if p.Authenticated && r.Method == http.MethodPost {
		var tooLarge bool
		var err error
		if body, tooLarge, err = ReadBoundedBody(w, r, maxScrapeBodyBytes); tooLarge {
			request.BodyProblem = "too_large"
		} else if err != nil {
			request.BodyProblem = "read_error"
		}
	}
	plan, ok := compat.Open(request, body)
	if !ok {
		return false
	}
	// A key in the body signed the caller in before this, so one that is still here is of no use.
	refusal := plan.Refusal
	if plan.Key != "" {
		refusal = plan.WrongKey
	}
	if refusal != nil {
		writeCompat(w, refusal.Status, refusal.Body, refusal.Private, refusal.Scope)
		return true
	}
	if plan.Action == "agent" && (plan.Payload["stream"] == true || strings.Contains(strings.ToLower(request.Accept), "text/event-stream")) {
		h.streamAgent(w, r, p, plan.Payload)
		return true
	}

	started := time.Now()
	answer, via, status, retryAfterSec := h.runCompat(r, p, plan)
	if via != "" {
		w.Header().Set("X-Crawler-Via", via)
	}
	passOnRetryAfter(w, status, answer, retryAfterSec)
	if status == http.StatusTooManyRequests && w.Header().Get("Retry-After") == "" {
		w.Header().Set("Retry-After", "2")
	}
	shape := plan.Good
	if status >= http.StatusBadRequest {
		shape = plan.Failed
	}
	reply := shape.Reply(structToMap(answer), time.Since(started).Seconds())
	isPrivate := plan.Private || answer["visibility"] == "private"
	if isPrivate {
		reply["visibility"] = "private"
	}
	writeCompat(w, status, reply, isPrivate, "")
	return true
}

func writeCompat(w http.ResponseWriter, status int, body map[string]any, isPrivate bool, scope string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if isPrivate {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	switch status {
	case http.StatusUnauthorized:
		w.Header().Set("WWW-Authenticate", "Bearer")
	case http.StatusForbidden:
		if scope != "" {
			w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="`+scope+`"`)
		}
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// runCompat performs the action of a call with this hub's own routes.
func (h *RouteHandler) runCompat(r *http.Request, p AuthPrincipal, plan compat.Plan) (answer map[string]any, via string, status int, retryAfterSec int) {
	ctx, payload, owner, origin := r.Context(), plan.Payload, p.EffectiveOwnerID(), h.publicOriginOf(r)
	switch plan.Action {
	case "scrape":
		var req ScrapeRequest
		b, _ := json.Marshal(payload)
		if err := json.Unmarshal(b, &req); err != nil {
			return map[string]any{"ok": false, "error": "bad_request", "message": "A scrape option has the wrong type."}, "", http.StatusBadRequest, 0
		}
		ans := h.executeScrapeAnswer(WithPrincipal(ctx, p), req, r.Header, owner)
		answer, via, status, retryAfterSec = ans.body, ans.via, ans.status, ans.retryAfterSec
		stripInternalFields(answer)
		if status >= http.StatusBadRequest && strField(answer["error"]) == "" {
			answer["error"] = firstNonEmpty(strField(answer["problem"]), "scrape_failed")
		}
		return answer, via, status, retryAfterSec
	case "map":
		answer, via, status = h.ExecuteMap(ctx, payload, r.Header)
		return answer, via, status, 0
	case "extract":
		answer, via, status = h.ExecuteExtract(ctx, payload, r.Header, owner)
		return answer, via, status, 0
	case "search":
		answer, status = h.searchForCompat(ctx, payload, r.Header, p)
	case "crawl_preview":
		answer, status = h.previewCrawlParams(payload)
	case "crawl":
		answer, status = h.ExecuteCrawl(ctx, payload, r.Header, owner, origin)
	case "batch":
		answer, status = h.ExecuteBatchScrape(ctx, payload, r.Header, owner, origin)
	case "crawl_status", "batch_status":
		kind := strings.TrimSuffix(plan.Action, "_status")
		rec, found := h.getJob(ctx, kind, plan.ID, owner)
		if !found {
			return notFound(kind)
		}
		return asyncJobReply(*rec, plan.Offset, plan.Limit), "", http.StatusOK, 0
	case "crawl_cancel", "batch_cancel", "agent_cancel":
		kind := strings.TrimSuffix(plan.Action, "_cancel")
		if !h.cancelJob(ctx, kind, plan.ID, owner) {
			return notFound(kind)
		}
		return map[string]any{}, "", http.StatusOK, 0
	case "agent":
		answer, status = h.ExecuteAgent(ctx, payload, r.Header, p, nil)
	case "agent_status", "agent_trace":
		rec, found := h.agentRun(ctx, plan.ID, owner)
		if !found {
			return notFound("agent")
		}
		if plan.Action == "agent_trace" {
			return agentloop.TraceReply(*rec), "", http.StatusOK, 0
		}
		return agentloop.FormatPublicAgentResponse(*rec, false), "", http.StatusOK, 0
	}
	if plan.Address != "" && status < http.StatusBadRequest {
		// Firecrawl's clients take any 200 for a started job.
		answer["url"], status = origin+plan.Address+strField(answer["id"]), http.StatusOK
	}
	return answer, "", status, 0
}

func notFound(kind string) (map[string]any, string, int, int) {
	return map[string]any{"error": kind + "_not_found"}, "", http.StatusNotFound, 0
}

func (h *RouteHandler) searchForCompat(ctx context.Context, payload map[string]any, hdr http.Header, p AuthPrincipal) (map[string]any, int) {
	wantsPages := boolField(payload["scrape"]) || boolField(payload["include_raw_content"]) || boolField(payload["includeRawContent"])
	payload["scrape"] = wantsPages && p.HasScope("crawl:fetch")
	answer, status := h.ExecuteSearch(ctx, payload, hdr, p.EffectiveOwnerID())
	hits, _ := answer["results"].([]WebSearchHit)
	for i := range hits {
		if hits[i].Score <= 0 {
			hits[i].Score = float64(len(hits)-i) / float64(len(hits))
		}
	}
	return answer, status
}
