package hub

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
)

// executeArtifactQuestion runs /v1/agent with artifactId: a question about one stored artifact. The rules are
// agentloop.ArtifactQA's; this only supplies access to that artifact, with the caller's own read_artifact rights.
func (h *RouteHandler) executeArtifactQuestion(
	ctx context.Context, agentID string, payload map[string]any, p AuthPrincipal, cfg *agentloop.ResolvedLLMConfig, onSSE func(string, map[string]any),
) (map[string]any, int) {
	ownerID := p.EffectiveOwnerID()
	req := ArtifactSliceRequest{
		ArtifactID: strField(payload["artifactId"]), OwnerID: ownerID, Visibility: strField(payload["visibility"]), CallerIsOwner: p.IsTrueOwner(),
	}
	if !p.IsTrueOwner() && ownerID != "owner" {
		req.Visibility = "private"
	}
	num := func(k string) *float64 {
		if f, ok := payload[k].(float64); ok {
			return &f
		}
		return nil
	}
	schema, _ := payload["schema"].(map[string]any)
	in := agentloop.RunArtifactQAInput{
		ArtifactQAInput: agentloop.ArtifactQAInput{
			ArtifactID: req.ArtifactID, Question: strField(payload["prompt"]), Schema: schema, Effort: strField(payload["effort"]),
			MaxSteps: num("maxSteps"), MaxPages: num("maxPages"), MaxCredits: num("maxCredits"),
			ZeroDataRetention: boolField(payload["zeroDataRetention"]), Request: payload,
		},
		AgentID: agentID, UserID: ownerID, Visibility: req.Visibility, LLMConfig: cfg,
	}
	cb := agentloop.ArtifactQACallbacks{
		Access: func(ctx context.Context, call agentloop.ArtifactQACall) agentloop.ArtifactQAReply {
			return h.accessQuestionedArtifact(ctx, req, call)
		},
		IsCancelled: func() bool {
			j, ok := h.getJob(ctx, "agent", agentID, ownerID)
			return ok && j.Status == string(agentloop.StatusCancelled)
		},
		OnPersist: func(rec *agentloop.AgentRunRecord) error {
			h.putJob(ctx, AsyncJobRecord{
				Kind: "agent", ID: rec.ID, OwnerID: ownerID, Status: string(rec.Status),
				Total: rec.MaxSteps, Completed: rec.StepsUsed, Payload: structToMap(rec),
				CreatedAtMs: rec.CreatedAt, UpdatedAtMs: rec.UpdatedAt,
			})
			return nil
		},
		OnEvent: func(ev string, data map[string]any) {
			if onSSE == nil {
				return
			}
			if ev != "agent.started" {
				ev = "agent.step"
			}
			onSSE(ev, data)
		},
	}
	if cfg != nil {
		cb.LLMTransport = h.llmTransportFor(ctx, *cfg)
	}
	rec, refusal := agentloop.RunArtifactQA(ctx, in, cb)
	if refusal != nil {
		return map[string]any{"ok": false, "error": refusal.Code, "message": refusal.Message}, refusal.Status
	}
	return agentloop.FormatPublicAgentResponse(*rec, boolField(payload["includeTrace"])), http.StatusOK
}

func (h *RouteHandler) accessQuestionedArtifact(ctx context.Context, req ArtifactSliceRequest, call agentloop.ArtifactQACall) agentloop.ArtifactQAReply {
	if call.Search != nil {
		res, sErr := h.searchArtifact(ctx, req, call.Search, agentloop.SearchResultMaxChars)
		if sErr != nil {
			return agentloop.ArtifactQAReply{Status: sErr.Status, Error: sErr.Code, Message: sErr.Message}
		}
		var reply agentloop.ArtifactQAReply
		b, err := json.Marshal(res)
		if err == nil {
			err = json.Unmarshal(b, &reply.Result)
		}
		reply.OK = err == nil
		return reply
	}
	req.Offset, req.Limit = call.Offset, call.Limit
	pg, st, code := h.readArtifact(ctx, req)
	if st != http.StatusOK || pg == nil {
		return agentloop.ArtifactQAReply{Status: st, Error: code}
	}
	return agentloop.ArtifactQAReply{OK: true, Page: &agentloop.ArtifactQAPage{
		Offset: pg.Offset, Content: pg.Content, TotalChars: pg.TotalChars, NextOffset: pg.NextOffset,
	}}
}
