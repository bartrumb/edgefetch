package agentloop

import (
	"context"
	"strconv"
	"time"
)

// RunArtifactQAInput configures one artifact question on the Go hub.
type RunArtifactQAInput struct {
	ArtifactQAInput
	AgentID    string
	UserID     string
	Visibility string
	LLMConfig  *ResolvedLLMConfig
}

// ArtifactQACallbacks wires host I/O into RunArtifactQA. Access performs one call on the run's artifact with the
// caller's own rights; it is the only access to data a run has.
type ArtifactQACallbacks struct {
	LLMTransport LLMTransportFunc
	Access       func(ctx context.Context, call ArtifactQACall) ArtifactQAReply
	IsCancelled  func() bool
	OnPersist    func(rec *AgentRunRecord) error
	// OnEvent receives agent.started once the artifact is known to be readable, then agent.trace per step.
	OnEvent func(event string, data map[string]any)
}

// RunArtifactQA drives ArtifactQA. The error is a refusal before the first LLM call: nothing was spent or persisted.
func RunArtifactQA(ctx context.Context, in RunArtifactQAInput, cb ArtifactQACallbacks) (*AgentRunRecord, *AgentRefusal) {
	in.HasLLM = in.LLMConfig != nil
	access := func(calls []ArtifactQACall, done func(ArtifactQACall, ArtifactQAReply, int64)) ArtifactQAEvent {
		var ev ArtifactQAEvent
		for _, c := range calls {
			t0 := time.Now().UnixMilli()
			r := cb.Access(ctx, c)
			done(c, r, t0)
			ev.Replies = append(ev.Replies, r)
		}
		return ev
	}

	q, act := StartArtifactQA(in.ArtifactQAInput)
	if act.Error == nil {
		act = q.Step(access(act.Calls, func(ArtifactQACall, ArtifactQAReply, int64) {}))
	}
	if act.Error != nil {
		return nil, act.Error
	}

	now := time.Now().UnixMilli()
	rec := &AgentRunRecord{
		ID: in.AgentID, UserID: in.UserID, ThreadID: in.AgentID, Status: StatusProcessing, Prompt: q.Question,
		ArtifactID: q.ArtifactID, Effort: q.Effort, MaxSteps: q.MaxSteps, MaxPages: q.MaxPages,
		ZeroDataRetention: in.ZeroDataRetention, Visibility: in.Visibility,
		URLs: []string{}, RoutedAdapters: []string{}, Sources: []AgentSourceRef{{URL: "artifact://" + q.ArtifactID}},
		LLMUsed: true, LLMInfo: RedactLLMConfigForLog(&LoggableLLMConfigInput{
			Provider: in.LLMConfig.Provider, BaseURL: in.LLMConfig.BaseURL, APIKey: in.LLMConfig.APIKey,
			Model: in.LLMConfig.Model, IsOfflineLocal: in.LLMConfig.IsOfflineLocal,
		}),
		CreatedAt: now, UpdatedAt: now, ExpiresAt: now + agentRunTTLMs,
	}
	persist := func() {
		rec.StepsUsed, rec.PagesRead, rec.ArtifactChars, rec.OutputTokens = q.Steps, q.Pages, q.Chars, q.OutputTokens
		rec.UpdatedAt = time.Now().UnixMilli()
		if cb.OnPersist != nil && !rec.ZeroDataRetention {
			_ = cb.OnPersist(rec)
		}
	}
	emit := func(event string, data map[string]any) {
		if cb.OnEvent != nil {
			cb.OnEvent(event, data)
		}
	}
	span := func(kind, name string, ok bool, t0 int64, input map[string]any, out any) {
		sp := AgentTraceSpan{
			Sequence: len(rec.Trace) + 1, Kind: kind, Name: name, Status: "ok", StartedAt: t0,
			DurationMs: max(0, time.Now().UnixMilli()-t0), Input: input, OutputPreview: out,
		}
		sp.SpanID = "sp_" + strconv.Itoa(sp.Sequence)
		if !ok {
			sp.Status = "error"
		}
		rec.Trace = append(rec.Trace, sp)
		emit("agent.trace", spanToMap(sp))
	}
	persist()
	emit("agent.started", map[string]any{"id": rec.ID, "threadId": rec.ThreadID, "status": rec.Status, "artifactId": rec.ArtifactID})

	for act.Result == nil {
		if ctx.Err() != nil || (cb.IsCancelled != nil && cb.IsCancelled()) {
			act.Result = &ArtifactQAResult{Status: StatusCancelled, StopReason: StopCancelled}
			break
		}
		for _, r := range act.Refused {
			span("tool_call", r.Tool, false, time.Now().UnixMilli(), nil, map[string]any{"error": r.Error})
		}
		if act.LLM != nil {
			t0, temp := time.Now().UnixMilli(), 0.1
			res := CompleteLLMTurn(ctx, LLMProviderTurnParams{
				Config: *in.LLMConfig, Messages: act.LLM.Messages, Tools: act.LLM.Tools, Temperature: &temp, MaxTokens: &act.LLM.MaxTokens,
			}, 45*time.Second, cb.LLMTransport)
			out := map[string]any{"toolCalls": len(res.ToolCalls), "hasText": res.Content != ""}
			if res.Usage != nil {
				out["usage"] = res.Usage
			}
			if res.Error != "" {
				out["error"] = res.Error
			}
			span("llm_turn", string(in.LLMConfig.Provider)+":"+in.LLMConfig.Model, res.OK, t0, map[string]any{"step": q.Steps}, out)
			act = q.Step(ArtifactQAEvent{LLM: &res})
		} else {
			act = q.Step(access(act.Calls, func(c ArtifactQACall, r ArtifactQAReply, t0 int64) {
				span("tool_call", c.Tool(), r.OK, t0, map[string]any{"offset": c.Offset, "limit": c.Limit, "search": c.Search}, r.preview())
			}))
		}
		persist()
	}

	res := act.Result
	rec.Status, rec.StopReason, rec.Error = res.Status, res.StopReason, res.Error
	rec.Markdown, rec.Data, rec.HasData = res.Markdown, res.Data, res.Data != nil
	rec.SchemaValid, rec.PartialSchemaValid, rec.Partial = res.SchemaValid, res.PartialSchemaValid, res.Partial
	rec.Citations, rec.CitationsDropped = res.Citations, res.CitationsDropped
	finished := time.Now().UnixMilli()
	rec.FinishedAt = &finished
	persist()
	return rec, nil
}

// preview describes a reply in a trace: sizes only, never artifact text.
func (r ArtifactQAReply) preview() map[string]any {
	switch {
	case r.OK && r.Page != nil:
		return map[string]any{"offset": r.Page.Offset, "chars": len(r.Page.Content)}
	case r.OK && r.Result != nil:
		return map[string]any{"matches": len(r.Result.Matches), "totalMatches": r.Result.TotalMatches}
	default:
		return map[string]any{"status": r.Status, "error": r.Error}
	}
}
