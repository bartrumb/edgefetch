package agentloop

import (
	"context"
	"sync"
	"time"
)

// closeTimeout is how long closing a browser session may take after the caller is gone.
const closeTimeout = 10 * time.Second

// ResearchHost wires a Go host's I/O into RunResearch and RunQuestion. Call performs one request with the caller's own rights.
type ResearchHost struct {
	LLMConfig    *ResolvedLLMConfig
	LLMTransport LLMTransportFunc
	Call         func(ctx context.Context, call ResearchCall) ResearchReply
	IsCancelled  func() bool
	// OnPersist stores the run; it is never called for zero-data-retention runs.
	OnPersist func(rec *AgentRunRecord)
	OnEvent   func(event string, data map[string]any)
}

// stepper is a run without I/O: Research or Question.
type stepper interface {
	Step(ev ResearchEvent) ResearchAction
}

// RunResearch drives Research to its end. The refusal comes before anything is requested, spent or stored.
func RunResearch(ctx context.Context, in ResearchInput, host ResearchHost) (*AgentRunRecord, *AgentRefusal) {
	in.NowMs, in.LLM = time.Now().UnixMilli(), host.model()
	run, act, refusal := StartResearch(in)
	if refusal != nil {
		return nil, refusal
	}
	return host.drive(ctx, run, act, &run.Record)
}

// RunQuestion drives Question to its end. The refusal comes before anything is spent or stored.
func RunQuestion(ctx context.Context, in QuestionInput, host ResearchHost) (*AgentRunRecord, *AgentRefusal) {
	in.NowMs, in.LLM = time.Now().UnixMilli(), host.model()
	in.HasLLM = in.LLM != nil
	run, act, refusal := StartQuestion(in)
	if refusal != nil {
		return nil, refusal
	}
	return host.drive(ctx, run, act, &run.Record)
}

func (h ResearchHost) model() *ResearchModel {
	c := h.LLMConfig
	if c == nil {
		return nil
	}
	return &ResearchModel{Name: string(c.Provider) + ":" + c.Model, Info: RedactLLMConfigForLog(&LoggableLLMConfigInput{
		Provider: c.Provider, BaseURL: c.BaseURL, APIKey: c.APIKey, Model: c.Model, IsOfflineLocal: c.IsOfflineLocal,
	})}
}

func (h ResearchHost) drive(ctx context.Context, run stepper, act ResearchAction, rec *AgentRunRecord) (*AgentRunRecord, *AgentRefusal) {
	for act.Check {
		if act = run.Step(h.perform(ctx, act)); act.Refusal != nil {
			return nil, act.Refusal
		}
	}
	h.publish(ctx, act, rec, true)
	for !act.Done {
		ev := h.perform(ctx, act)
		// A run that was cancelled meanwhile must not be stored as running again.
		ev.Cancelled = ctx.Err() != nil || (h.IsCancelled != nil && h.IsCancelled())
		act = run.Step(ev)
		h.publish(ctx, act, rec, false)
	}
	return rec, nil
}

// publish tells who follows the run, closes what it is done with, and stores it.
func (h ResearchHost) publish(ctx context.Context, act ResearchAction, rec *AgentRunRecord, initial bool) {
	if h.OnEvent != nil {
		for _, n := range act.Notices {
			h.OnEvent(n.Event, n.Data)
		}
	}
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
	defer cancel()
	for _, c := range act.Close {
		h.Call(closeCtx, c)
	}
	if (initial || len(act.Calls) == 0) && h.OnPersist != nil && !rec.ZeroDataRetention {
		h.OnPersist(rec)
	}
}

func (h ResearchHost) perform(ctx context.Context, act ResearchAction) ResearchEvent {
	ev := ResearchEvent{StartedAt: time.Now().UnixMilli()}
	if t := act.LLM; t != nil {
		res := CompleteLLMTurn(ctx, LLMProviderTurnParams{
			Config: *h.LLMConfig, Messages: t.Messages, Tools: t.Tools, JSONMode: t.JSONMode, Temperature: &t.Temperature, MaxTokens: &t.MaxTokens,
		}, time.Duration(t.TimeoutMs)*time.Millisecond, h.LLMTransport)
		ev.LLM = &res
	}
	ev.Replies = make([]ResearchReply, len(act.Calls))
	var wg sync.WaitGroup
	for i, c := range act.Calls {
		call := func() {
			started := time.Now()
			reply := h.Call(ctx, c)
			reply.StartedAt, reply.DurationMs = started.UnixMilli(), time.Since(started).Milliseconds()
			ev.Replies[i] = reply
		}
		if act.InOrder {
			call()
		} else {
			wg.Go(call)
		}
	}
	wg.Wait()
	ev.NowMs = time.Now().UnixMilli()
	return ev
}
