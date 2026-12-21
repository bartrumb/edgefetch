package agentloop

import (
	"context"
	"sync"
	"time"
)

// closeTimeout is how long closing a browser session may take after the caller is gone.
const closeTimeout = 10 * time.Second

// ResearchHost wires a Go host's I/O into RunResearch. Call performs one request with the caller's own rights.
type ResearchHost struct {
	LLMConfig    *ResolvedLLMConfig
	LLMTransport LLMTransportFunc
	Call         func(ctx context.Context, call ResearchCall) ResearchReply
	IsCancelled  func() bool
	// OnPersist stores the run; it is never called for zero-data-retention runs.
	OnPersist func(rec *AgentRunRecord)
	OnEvent   func(event string, data map[string]any)
}

// RunResearch drives Research to its end. The refusal comes before anything is requested, spent or stored.
func RunResearch(ctx context.Context, in ResearchInput, host ResearchHost) (*AgentRunRecord, *AgentRefusal) {
	in.NowMs = time.Now().UnixMilli()
	if c := host.LLMConfig; c != nil {
		in.LLM = &ResearchModel{Name: string(c.Provider) + ":" + c.Model, Info: RedactLLMConfigForLog(&LoggableLLMConfigInput{
			Provider: c.Provider, BaseURL: c.BaseURL, APIKey: c.APIKey, Model: c.Model, IsOfflineLocal: c.IsOfflineLocal,
		})}
	}
	run, act, refusal := StartResearch(in)
	if refusal != nil {
		return nil, refusal
	}
	publish := func(initial bool) {
		if host.OnEvent != nil {
			for _, n := range act.Notices {
				host.OnEvent(n.Event, n.Data)
			}
		}
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
		defer cancel()
		for _, c := range act.Close {
			host.Call(closeCtx, c)
		}
		if (initial || len(act.Calls) == 0) && host.OnPersist != nil && !run.Record.ZeroDataRetention {
			host.OnPersist(&run.Record)
		}
	}
	publish(true)
	for !act.Done {
		ev := host.perform(ctx, act)
		// A run that was cancelled meanwhile must not be stored as running again.
		ev.Cancelled = ctx.Err() != nil || (host.IsCancelled != nil && host.IsCancelled())
		act = run.Step(ev)
		publish(false)
	}
	return &run.Record, nil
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
		wg.Go(func() {
			started := time.Now()
			reply := h.Call(ctx, c)
			reply.StartedAt, reply.DurationMs = started.UnixMilli(), time.Since(started).Milliseconds()
			ev.Replies[i] = reply
		})
	}
	wg.Wait()
	ev.NowMs = time.Now().UnixMilli()
	return ev
}
