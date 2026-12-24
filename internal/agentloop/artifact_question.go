package agentloop

import (
	"encoding/json"
	"fmt"
)

// QuestionInput is one /v1/agent run over one stored artifact. The host has already checked the caller.
type QuestionInput struct {
	ArtifactQAInput
	AgentID      string         `json:"agentId"`
	UserID       string         `json:"userId,omitempty"`
	Private      bool           `json:"private,omitempty"`
	HasArtifacts bool           `json:"hasArtifacts,omitempty"`
	LLM          *ResearchModel `json:"llm,omitempty"`
	NowMs        int64          `json:"nowMs"`
}

// Question is a question about an artifact as a run: ArtifactQA decides what to do, and this keeps the record, the trace
// and the events. It speaks the actions and events of Research, so a host drives both alike.
type Question struct {
	Record AgentRunRecord `json:"record"`
	QA     *ArtifactQA    `json:"qa"`
	Model  string         `json:"model"`
	// Visibility is which copy of the artifact the caller asked for, if any.
	Visibility string           `json:"visibility,omitempty"`
	Calls      []ArtifactQACall `json:"calls,omitempty"`

	notices []ResearchNotice
}

// StartQuestion checks the request. The first action is a check too: its call finds out whether the caller may read the
// artifact, before anything is spent.
func StartQuestion(in QuestionInput) (*Question, ResearchAction, *AgentRefusal) {
	in.HasLLM = in.HasLLM && in.LLM != nil
	qa, act := StartArtifactQA(in.ArtifactQAInput)
	if act.Error != nil {
		return nil, ResearchAction{}, act.Error
	}
	if !in.HasArtifacts {
		return nil, ResearchAction{}, &AgentRefusal{Status: 503, Code: "artifacts_not_configured", Message: "Artifact storage is not configured on this hub."}
	}
	q := &Question{QA: qa, Model: in.LLM.Name}
	if v, _ := in.Request["visibility"].(string); v == "private" || v == "public" {
		q.Visibility = v
	}
	q.Record = AgentRunRecord{
		ID: in.AgentID, UserID: in.UserID, ThreadID: in.AgentID, Status: StatusProcessing, Prompt: qa.Question,
		ArtifactID: qa.ArtifactID, Effort: qa.Effort, MaxSteps: qa.MaxSteps, MaxPages: qa.MaxPages,
		ZeroDataRetention: in.ZeroDataRetention,
		URLs:              []string{}, RoutedAdapters: []string{}, CandidateAdapters: []string{}, Sources: []AgentSourceRef{{URL: "artifact://" + qa.ArtifactID}},
		LLMUsed: true, LLMInfo: in.LLM.Info, Trace: []AgentTraceSpan{},
		CreatedAt: in.NowMs, UpdatedAt: in.NowMs, ExpiresAt: in.NowMs + agentRunTTLMs,
	}
	if in.Private {
		q.Record.Visibility = "private"
	}
	first := q.next(act)
	first.Check = true
	return q, first, nil
}

// Step takes the outcome of the last action and returns the next one.
func (q *Question) Step(ev ResearchEvent) ResearchAction {
	q.notices = nil
	q.Record.UpdatedAt = ev.NowMs
	switch {
	case q.Record.FinishedAt != nil:
		return ResearchAction{Done: true}
	case ev.Error != "":
		return q.finish(ArtifactQAResult{Status: StatusFailed, StopReason: StopFailed, Error: ev.Error})
	case ev.Cancelled:
		return q.finish(ArtifactQAResult{Status: StatusCancelled, StopReason: StopCancelled})
	}
	isCheck := q.QA.Phase == qaProbe
	step := ArtifactQAEvent{LLM: ev.LLM}
	for i, r := range ev.Replies[:min(len(ev.Replies), len(q.Calls))] {
		reply := answerOf(q.Calls[i], r)
		step.Replies = append(step.Replies, reply)
		if !isCheck {
			q.traceCall(q.Calls[i], r, reply)
		}
	}
	if ev.LLM != nil {
		q.traceTurn(*ev.LLM, ev)
	}
	act := q.QA.Step(step)
	if act.Error != nil {
		return ResearchAction{Refusal: act.Error}
	}
	if isCheck {
		q.notify("agent.started", map[string]any{
			"id": q.Record.ID, "threadId": q.Record.ThreadID, "status": q.Record.Status, "artifactId": q.Record.ArtifactID,
			"effort": q.Record.Effort, "maxSteps": q.Record.MaxSteps, "maxPages": q.Record.MaxPages, "routedAdapters": []string{}, "llmUsed": true,
		})
	}
	for _, r := range act.Refused {
		q.trace(AgentTraceSpan{
			Kind: "tool_call", Name: r.Tool, Status: "error", StartedAt: ev.NowMs, OutputPreview: map[string]any{"error": r.Error},
		})
	}
	q.Record.StepsUsed, q.Record.PagesRead = q.QA.Steps, q.QA.Pages
	q.Record.ArtifactChars, q.Record.OutputTokens = q.QA.Chars, q.QA.OutputTokens
	if act.Result != nil {
		return q.finish(*act.Result)
	}
	return q.next(act)
}

// next passes on what ArtifactQA wants. One access at a time: each may hold a few blocks of a set in memory.
func (q *Question) next(act ArtifactQAAction) ResearchAction {
	q.Calls = act.Calls
	out := ResearchAction{Notices: q.notices, InOrder: true}
	if t := act.LLM; t != nil {
		out.LLM = &ResearchTurn{Messages: t.Messages, Tools: t.Tools, Temperature: 0.1, MaxTokens: t.MaxTokens, TimeoutMs: 45_000}
	}
	for _, c := range act.Calls {
		payload := map[string]any{"offset": c.Offset, "limit": c.Limit}
		if c.Search != nil {
			payload = make(map[string]any, len(c.Search)+2)
			for k, v := range c.Search {
				payload[k] = v
			}
		}
		payload["artifactId"] = q.QA.ArtifactID
		if q.Visibility != "" {
			payload["visibility"] = q.Visibility
		}
		out.Calls = append(out.Calls, ResearchCall{Op: c.Tool(), Tool: c.Tool(), Payload: payload})
	}
	return out
}

func (q *Question) finish(res ArtifactQAResult) ResearchAction {
	rec := &q.Record
	rec.Status, rec.StopReason, rec.Error = res.Status, res.StopReason, res.Error
	rec.Markdown, rec.Data, rec.HasData = res.Markdown, res.Data, res.Data != nil
	rec.SchemaValid, rec.PartialSchemaValid, rec.Partial = res.SchemaValid, res.PartialSchemaValid, res.Partial
	rec.Citations, rec.CitationsDropped = res.Citations, res.CitationsDropped
	finished := rec.UpdatedAt
	rec.FinishedAt = &finished
	// Only the record is still needed.
	q.QA.Messages, q.QA.Shown, q.Calls = nil, nil, nil
	return ResearchAction{Done: true, Notices: q.notices}
}

// answerOf reads the host's reply to a call.
func answerOf(call ArtifactQACall, r ResearchReply) ArtifactQAReply {
	out := ArtifactQAReply{Status: r.Status}
	body, err := json.Marshal(r.Body)
	switch {
	case r.Status != 200 || err != nil:
		out.Error, _ = r.Body["error"].(string)
		out.Message, _ = r.Body["message"].(string)
		return out
	case call.Search != nil:
		err = json.Unmarshal(body, &out.Result)
	default:
		err = json.Unmarshal(body, &out.Page)
	}
	out.OK = err == nil
	return out
}

func (q *Question) traceCall(call ArtifactQACall, r ResearchReply, reply ArtifactQAReply) {
	input := map[string]any{"offset": call.Offset, "limit": call.Limit}
	if call.Search != nil {
		input = map[string]any{"search": call.Search}
	}
	q.trace(AgentTraceSpan{
		Kind: "tool_call", Name: call.Tool(), Status: okStatus(reply.OK), StartedAt: r.StartedAt, DurationMs: r.DurationMs,
		Input: input, OutputPreview: q.preview(reply),
	})
}

// preview describes a reply in a trace: sizes only, never artifact text.
func (q *Question) preview(r ArtifactQAReply) map[string]any {
	switch {
	case r.OK && r.Page != nil:
		return map[string]any{"offset": r.Page.Offset, "chars": textUnits(r.Page.Content, q.QA.UTF16)}
	case r.OK && r.Result != nil:
		return map[string]any{"matches": len(r.Result.Matches), "totalMatches": r.Result.TotalMatches}
	default:
		return map[string]any{"status": r.Status, "error": r.Error}
	}
}

func (q *Question) traceTurn(res LLMChatCompletionResult, ev ResearchEvent) {
	out := map[string]any{"toolCalls": len(res.ToolCalls), "hasText": res.Content != ""}
	if res.Usage != nil {
		out["usage"] = res.Usage
	}
	if res.Error != "" {
		out["error"] = res.Error
	}
	q.trace(AgentTraceSpan{
		Kind: "llm_turn", Name: q.Model, Status: okStatus(res.OK), StartedAt: ev.StartedAt, DurationMs: max(0, ev.NowMs-ev.StartedAt),
		Input: map[string]any{"step": q.QA.Steps}, OutputPreview: out,
	})
}

func (q *Question) trace(sp AgentTraceSpan) {
	sp.Sequence = len(q.Record.Trace) + 1
	sp.SpanID = fmt.Sprintf("sp_%d", sp.Sequence)
	q.Record.Trace = append(q.Record.Trace, sp)
	q.notify("agent.trace", spanToMap(sp))
}

func (q *Question) notify(event string, data map[string]any) {
	q.notices = append(q.notices, ResearchNotice{Event: event, Data: data})
}
