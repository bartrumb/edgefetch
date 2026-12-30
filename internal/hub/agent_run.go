package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
	"github.com/bartrumb/edgefetch/v2/internal/crawljob"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// agentRuns counts the runs that are going on, by the ID of the run.
type agentRuns struct {
	mu    sync.Mutex
	users map[string]string
}

// begin adds a run and returns how many others its user has.
func (a *agentRuns) begin(id, user string) (others int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, u := range a.users {
		if u == user {
			others++
		}
	}
	if a.users == nil {
		a.users = map[string]string{}
	}
	a.users[id] = user
	return others
}

func (a *agentRuns) end(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.users, id)
}

func (a *agentRuns) has(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.users[id]
	return ok
}

// ExecuteAgent runs /v1/agent. Which requests it takes and the rules of a run are agentloop's; this performs what the run
// asks for, with the caller's own rights.
func (h *RouteHandler) ExecuteAgent(
	ctx context.Context, payload map[string]any, hdr http.Header, p AuthPrincipal, onEvent func(string, map[string]any),
) (body map[string]any, status int) {
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.agent", 1, nil)
	defer func() { span.End(status < 400, "") }()

	payload = structToMap(payload) // the checks read JSON values, and a list they cannot read would drop a limit of the run
	id, owner := "agt_"+randomHex(10), p.EffectiveOwnerID()
	others := h.agents.begin(id, owner)
	plan, refusal := agentloop.PlanAgentRun(agentloop.AgentRequest{
		Payload: payload, UserID: owner, MayCallMCP: p.HasScope("mcp:call"), ActiveRuns: others, WantsStream: onEvent != nil,
		Env: h.llmEnvConfig(), SelfHost: hostOfURL(h.publicOriginOf(nil)), CheckURL: h.checkAgentURL,
	})
	if refusal != nil {
		h.agents.end(id)
		return agentloop.RefusalReply(*refusal), refusal.Status
	}
	run := agentRun{id: id, plan: plan, hdr: hdr, p: p, onEvent: onEvent}
	if plan.Answer == "later" {
		return h.runAgentLater(ctx, run)
	}
	defer h.agents.end(id)
	rec, refusal := h.runAgent(ctx, run)
	if refusal != nil {
		return agentloop.RefusalReply(*refusal), refusal.Status
	}
	return agentloop.FormatPublicAgentResponse(*rec, plan.IncludeTrace), agentloop.ReplyStatus(*rec)
}

func (h *RouteHandler) checkAgentURL(raw string) agentloop.PublicURLCheckResult {
	u, problem := h.mapValidateRootURL(raw)
	if u == nil {
		return agentloop.PublicURLCheckResult{Message: problem}
	}
	return agentloop.PublicURLCheckResult{OK: true, Normalized: u.String()}
}

// agentRun is one run of a checked request.
type agentRun struct {
	id      string
	plan    agentloop.AgentPlan
	hdr     http.Header
	p       AuthPrincipal
	onEvent func(string, map[string]any)
	// onStart is called once, with the record of a run that has begun.
	onStart func(agentloop.AgentRunRecord)
}

// runAgentLater answers with the ID of the run as soon as it has begun. The run outlives its request and ends when it is
// cancelled or the hub shuts down.
func (h *RouteHandler) runAgentLater(ctx context.Context, run agentRun) (map[string]any, int) {
	type answer struct {
		body   map[string]any
		status int
	}
	begun := make(chan answer, 1)
	var once sync.Once
	reply := func(body map[string]any, status int) { once.Do(func() { begun <- answer{body, status} }) }
	run.hdr = run.hdr.Clone()
	run.onStart = func(rec agentloop.AgentRunRecord) { reply(agentloop.StartedReply(rec), http.StatusAccepted) }
	runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), maxJobRuntime)
	key := "agent:" + run.id
	job := &liveJob{
		rec:    AsyncJobRecord{Kind: "agent", ID: run.id, OwnerID: run.p.EffectiveOwnerID(), Status: jobProcessing},
		cancel: cancel,
		done:   make(chan struct{}),
	}
	h.jobs.mu.Lock()
	if h.jobs.ctx.Err() != nil {
		h.jobs.mu.Unlock()
		cancel()
		h.agents.end(run.id)
		return map[string]any{"ok": false, "error": "hub_unavailable"}, http.StatusServiceUnavailable
	}
	h.jobs.live[key] = job
	h.jobs.wg.Add(1)
	h.jobs.mu.Unlock()
	stopWatch := context.AfterFunc(h.jobs.ctx, cancel)
	go func() {
		defer h.jobs.wg.Done()
		defer func() {
			h.jobs.mu.Lock()
			delete(h.jobs.live, key)
			h.jobs.mu.Unlock()
			close(job.done)
		}()
		defer cancel()
		defer stopWatch()
		defer h.agents.end(run.id)
		defer func() {
			if r := recover(); r != nil {
				reply(map[string]any{"ok": false, "success": false, "error": "agent_failed", "message": "Agent run failed to start."}, http.StatusInternalServerError)
				return
			}
			reply(map[string]any{"ok": false, "success": false, "error": "agent_failed", "message": "Agent run ended before starting."}, http.StatusInternalServerError)
		}()
		if _, refusal := h.runAgent(runCtx, run); refusal != nil {
			reply(agentloop.RefusalReply(*refusal), refusal.Status)
		}
	}()
	select {
	case out := <-begun:
		return out.body, out.status
	case <-ctx.Done():
		return map[string]any{"ok": false, "success": false, "error": "request_cancelled", "message": "Caller disconnected before the agent run started."}, 499
	}
}

// runAgent runs to the end and tells the webhook.
func (h *RouteHandler) runAgent(ctx context.Context, run agentRun) (*agentloop.AgentRunRecord, *agentloop.AgentRefusal) {
	owner := run.p.EffectiveOwnerID()
	if run.plan.Private {
		ctx = withSuppressHistory(ctx)
	}
	var hook *crawljob.Webhook
	if w := run.plan.Webhook; w != nil {
		hook = &crawljob.Webhook{URL: w.URL, Secret: w.Secret}
		if w.Metadata != nil {
			hook.Metadata, _ = json.Marshal(w.Metadata)
		}
	}
	hasBegun := false
	store := func(rec *agentloop.AgentRunRecord) {
		if j := h.jobs.find("agent", rec.ID, owner); j != nil {
			if !j.update(func(r *AsyncJobRecord) {
				r.Status = string(rec.Status)
				r.Total = rec.MaxSteps
				r.Completed = rec.StepsUsed
				r.Payload = structToMap(rec)
				r.CreatedAtMs = rec.CreatedAt
				r.UpdatedAtMs = rec.UpdatedAt
			}) {
				rec.Status = agentloop.StatusCancelled
			}
		}
		if !rec.ZeroDataRetention {
			h.storeAgentRun(ctx, rec, owner)
		}
		if hasBegun {
			return
		}
		hasBegun = true
		if run.onStart != nil {
			run.onStart(*rec)
		}
		h.sendCrawlWebhook(ctx, hook, "agent.started", rec.ID, map[string]any{
			"agentId": rec.ID, "status": agentloop.StatusProcessing, "prompt": firstRunes(rec.Prompt, 200),
		})
	}
	var transport agentloop.LLMTransportFunc
	if run.plan.LLM != nil {
		transport = h.llmTransportFor(ctx, *run.plan.LLM)
	}
	var rec *agentloop.AgentRunRecord
	var refusal *agentloop.AgentRefusal
	host := agentloop.ResearchHost{
		LLMConfig: run.plan.LLM, LLMTransport: transport, OnPersist: store, OnEvent: run.onEvent,
		Call: func(ctx context.Context, c agentloop.ResearchCall) agentloop.ResearchReply {
			return h.agentCall(ctx, c, run.hdr, run.p)
		},
		IsCancelled: h.agentCancelled(ctx, run.id, owner),
	}
	if run.plan.Question != nil {
		rec, refusal = agentloop.RunQuestion(ctx, agentloop.QuestionInput{
			ArtifactQAInput: *run.plan.Question, AgentID: run.id, UserID: owner, Private: run.plan.Private, HasArtifacts: true,
		}, host)
	} else {
		in := *run.plan.Research
		in.AgentID, in.HasSearchCollection, in.HasArtifacts = run.id, true, true
		if run.plan.ThreadID != "" {
			in.PriorThread, _ = h.agentRun(ctx, run.plan.ThreadID, owner)
		}
		rec, refusal = agentloop.RunResearch(ctx, in, host)
	}
	if refusal != nil {
		return nil, refusal
	}
	ended := rec.Status
	if ended != agentloop.StatusCompleted && ended != agentloop.StatusCancelled {
		ended = agentloop.StatusFailed
	}
	h.sendCrawlWebhook(context.WithoutCancel(ctx), hook, "agent."+string(ended), rec.ID, agentloop.FormatPublicAgentResponse(*rec, false))
	return rec, nil
}

// agentCall performs one request of a run. Bodies pass through JSON, so the run sees what a caller of /v1 would.
func (h *RouteHandler) agentCall(ctx context.Context, c agentloop.ResearchCall, hdr http.Header, p AuthPrincipal) agentloop.ResearchReply {
	ownerID := p.EffectiveOwnerID()
	reply := func(body any, via string, status int) agentloop.ResearchReply {
		return agentloop.ResearchReply{Status: status, Via: via, Body: structToMap(body)}
	}
	artifact := ArtifactSliceRequest{
		ArtifactID: strField(c.Payload["artifactId"]), OwnerID: ownerID, CallerIsOwner: p.IsTrueOwner(), Format: strField(c.Payload["format"]),
		Visibility: strField(c.Payload["visibility"]),
	}
	if !p.IsTrueOwner() && ownerID != "owner" {
		artifact.Visibility = "private"
	}

	switch c.Op {
	case "scrape":
		var req ScrapeRequest
		b, _ := json.Marshal(c.Payload)
		if err := json.Unmarshal(b, &req); err != nil {
			return reply(map[string]any{"ok": false, "error": "invalid_request", "message": err.Error()}, "", http.StatusBadRequest)
		}
		body, via, status := h.ExecuteScrape(ctx, req, hdr, ownerID)
		// The model reads a long page on from its stored copy.
		md := strField(body["markdown"])
		if status == http.StatusOK && !req.Ephemeral && md != "" && strField(body["markdownArtifactId"]) == "" && strField(body["artifactId"]) == "" {
			vis := "public"
			if strField(body["visibility"]) == "private" || req.Visibility == "private" || ownerID != "owner" {
				vis = "private"
			}
			body["markdownArtifactId"] = h.persistArtifact(ctx, md, ownerID, vis)
		}
		return reply(body, via, status)
	case "interact":
		body, via, status := h.ExecuteInteract(ctx, c.Payload, hdr, ownerID)
		return reply(body, via, status)
	case "map":
		body, via, status := h.ExecuteMap(ctx, c.Payload, hdr)
		return reply(body, via, status)
	case "search":
		body, status := h.ExecuteSearch(ctx, c.Payload, hdr, ownerID)
		return reply(body, "", status)
	case "jobs":
		body, status := h.ExecuteJobs(ctx, c.Payload, hdr, ownerID)
		return reply(body, "", status)
	case "search_collection":
		collection := firstNonEmpty(strings.TrimSpace(strField(c.Payload["collectionId"])), "default")
		if refusal := checkCollectionName(collection, ownerID); refusal != nil {
			return reply(refusal.Body(), "", refusal.Status)
		}
		hits := h.searchCollectionDocs(ctx, collection, strField(c.Payload["query"]), ownerID, intField(c.Payload["limit"], 8, 1, 50))
		return reply(map[string]any{"hits": hits}, "", http.StatusOK)
	case "search_artifact":
		res, err := h.searchArtifact(ctx, artifact, c.Payload, agentloop.SearchResultMaxChars)
		if err != nil {
			return reply(artifactSearchErrorBody(err), "", err.Status)
		}
		return reply(res, "", http.StatusOK)
	case "read_artifact":
		artifact.Offset, artifact.Limit = intField(c.Payload["offset"], 0, 0, 1<<30), intField(c.Payload["limit"], 65_536, 1, 262_144)
		page, status, code := h.readArtifact(ctx, artifact)
		if status != http.StatusOK || page == nil {
			if status < http.StatusBadRequest {
				status = http.StatusNotFound
			}
			return reply(map[string]any{"ok": false, "error": firstNonEmpty(code, "artifact_not_found")}, "", status)
		}
		return reply(page, "", http.StatusOK)
	default:
		return reply(map[string]any{"ok": false, "error": "unknown_tool"}, "", http.StatusBadRequest)
	}
}

// agentRun loads a stored run of the caller.
func (h *RouteHandler) agentRun(ctx context.Context, id, ownerID string) (*agentloop.AgentRunRecord, bool) {
	job, ok := h.getJob(ctx, "agent", id, ownerID)
	if !ok || job.Payload == nil {
		return nil, false
	}
	var rec agentloop.AgentRunRecord
	b, err := json.Marshal(job.Payload)
	if err != nil || json.Unmarshal(b, &rec) != nil {
		return nil, false
	}
	if job.Status == string(agentloop.StatusCancelled) {
		rec.Status = agentloop.StatusCancelled
	}
	if (rec.Status == agentloop.StatusProcessing || rec.Status == agentloop.StatusQueued) && !h.agents.has(id) {
		rec.Status, rec.StopReason, rec.Error = agentloop.StatusFailed, agentloop.StopFailed, interruptedJobErrorText
	}
	return &rec, true
}

// storeAgentRun stores a run even when its caller is gone.
func (h *RouteHandler) storeAgentRun(ctx context.Context, rec *agentloop.AgentRunRecord, ownerID string) {
	h.putJob(context.WithoutCancel(ctx), AsyncJobRecord{
		Kind: "agent", ID: rec.ID, OwnerID: ownerID, Status: string(rec.Status),
		Total: rec.MaxSteps, Completed: rec.StepsUsed, Payload: structToMap(rec),
		CreatedAtMs: rec.CreatedAt, UpdatedAtMs: rec.UpdatedAt,
	})
}

func (h *RouteHandler) agentCancelled(ctx context.Context, id, ownerID string) func() bool {
	return func() bool {
		j, ok := h.getJob(ctx, "agent", id, ownerID)
		return ok && j.Status == string(agentloop.StatusCancelled)
	}
}
