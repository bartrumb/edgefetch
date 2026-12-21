package hub

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
)

// answerArtifactQuestion runs a question about one stored artifact, with the caller's own right to read it.
func (h *RouteHandler) answerArtifactQuestion(
	ctx context.Context, run agentRun, transport agentloop.LLMTransportFunc, store func(*agentloop.AgentRunRecord),
) (*agentloop.AgentRunRecord, *agentloop.AgentRefusal) {
	ownerID := run.p.EffectiveOwnerID()
	question := *run.plan.Question
	req := ArtifactSliceRequest{
		ArtifactID: question.ArtifactID, OwnerID: ownerID, Visibility: strField(question.Request["visibility"]), CallerIsOwner: run.p.IsTrueOwner(),
	}
	if !run.p.IsTrueOwner() && ownerID != "owner" {
		req.Visibility = "private"
	}
	return agentloop.RunArtifactQA(ctx, agentloop.RunArtifactQAInput{
		ArtifactQAInput: question, AgentID: run.id, UserID: ownerID, Visibility: req.Visibility, LLMConfig: run.plan.LLM,
	}, agentloop.ArtifactQACallbacks{
		Access: func(ctx context.Context, call agentloop.ArtifactQACall) agentloop.ArtifactQAReply {
			return h.accessQuestionedArtifact(ctx, req, call)
		},
		IsCancelled:  h.agentCancelled(ctx, run.id, ownerID),
		OnPersist:    func(rec *agentloop.AgentRunRecord) error { store(rec); return nil },
		OnEvent:      run.onEvent,
		LLMTransport: transport,
	})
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
