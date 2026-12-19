package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// maxAgentURLs is how many of the given URLs a run starts from.
const maxAgentURLs = 25

// ExecuteAgent runs /v1/agent. The rules of a run are agentloop's; this checks the request and performs what the run
// asks for, with the caller's own rights.
func (h *RouteHandler) ExecuteAgent(
	ctx context.Context, payload map[string]any, hdr http.Header, p AuthPrincipal, onEvent func(string, map[string]any),
) (body map[string]any, status int) {
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.agent", 1, nil)
	defer func() { span.End(status < 400, "") }()
	refuse := func(status int, code, message string) (map[string]any, int) {
		return map[string]any{"ok": false, "error": code, "message": message}, status
	}

	llm := agentloop.ResolveLLMConfig(agentloop.ResolveLLMConfigInput{
		Env: h.llmEnvConfig(), RequestLLM: rawJSONField(payload["llm"]), SelfHost: hostOfURL(h.publicOriginOf(nil)),
	})
	if !llm.OK {
		return refuse(http.StatusBadRequest, llm.Error, llm.Message)
	}
	agentID, ownerID := "agt_"+randomHex(10), p.EffectiveOwnerID()
	if payload["artifactId"] != nil {
		return h.executeArtifactQuestion(ctx, agentID, payload, p, llm.Config, onEvent)
	}

	var seeds []string
	for _, s := range stringSliceField(payload["urls"]) {
		if u, err := url.Parse(s); err != nil || h.allowURL(u) != nil {
			return refuse(http.StatusBadRequest, "bad_url", "invalid seed url")
		}
		if len(seeds) < maxAgentURLs && !slices.Contains(seeds, s) {
			seeds = append(seeds, s)
		}
	}
	location, _ := payload["location"].(map[string]any)
	schema, _ := payload["schema"].(map[string]any)
	in := agentloop.ResearchInput{
		AgentID: agentID, UserID: ownerID, Prompt: strField(payload["prompt"]), SeedURLs: seeds,
		StrictConstrainToURLs: boolField(payload["strictConstrainToURLs"]) || boolField(payload["strictConstrainToUrls"]),
		Effort:                strField(payload["effort"]), MaxSteps: optionalNumber(payload["maxSteps"]), MaxPages: optionalNumber(payload["maxPages"]),
		MaxCredits: optionalNumber(payload["maxCredits"]), ZeroDataRetention: boolField(payload["zeroDataRetention"]),
		Private: callerinput.IsPrivate(payload, ownerID), SafeSearch: boolField(payload["safe"]),
		Country: strField(location["country"]), Languages: stringSliceField(location["languages"]), Schema: schema,
		HasSearchCollection: true, HasArtifacts: true,
	}
	if id := strings.TrimSpace(strField(payload["threadId"])); id != "" && !in.ZeroDataRetention {
		in.PriorThread, _ = h.agentRun(ctx, id, ownerID)
	}
	host := agentloop.ResearchHost{
		LLMConfig: llm.Config,
		Call: func(ctx context.Context, c agentloop.ResearchCall) agentloop.ResearchReply {
			return h.agentCall(ctx, c, hdr, p)
		},
		IsCancelled: h.agentCancelled(ctx, agentID, ownerID),
		OnPersist:   func(rec *agentloop.AgentRunRecord) { h.storeAgentRun(ctx, rec, ownerID) },
		OnEvent:     onEvent,
	}
	if llm.Config != nil {
		host.LLMTransport = h.llmTransportFor(ctx, *llm.Config)
	}
	rec, refusal := agentloop.RunResearch(ctx, in, host)
	if refusal != nil {
		return refuse(refusal.Status, refusal.Code, refusal.Message)
	}
	return agentloop.FormatPublicAgentResponse(*rec, boolField(payload["includeTrace"])), http.StatusOK
}

// agentCall performs one request of a run. Bodies pass through JSON, so the run sees what a caller of /v1 would.
func (h *RouteHandler) agentCall(ctx context.Context, c agentloop.ResearchCall, hdr http.Header, p AuthPrincipal) agentloop.ResearchReply {
	ownerID := p.EffectiveOwnerID()
	reply := func(body any, via string, status int) agentloop.ResearchReply {
		return agentloop.ResearchReply{Status: status, Via: via, Body: structToMap(body)}
	}
	artifact := ArtifactSliceRequest{
		ArtifactID: strField(c.Payload["artifactId"]), OwnerID: ownerID, CallerIsOwner: p.IsTrueOwner(), Format: strField(c.Payload["format"]),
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
			body["markdownArtifactId"] = h.persistArtifact(ctx, md, ownerID, "public")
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
			return reply(map[string]any{"ok": false, "error": firstNonEmpty(code, "artifact_not_found")}, "", max(status, http.StatusBadRequest))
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

// optionalNumber returns a number of a JSON body, or nil when there is none.
func optionalNumber(v any) *float64 {
	if f, ok := floatField(v); ok {
		return &f
	}
	return nil
}
