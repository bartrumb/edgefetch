package main

import (
	"encoding/json"
	"errors"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
	"github.com/bartrumb/edgefetch/v2/internal/compat"
)

// handleCompatRawRPC answers for the Firecrawl and Tavily routes; the text is the body of the call.
func handleCompatRawRPC(op string, meta json.RawMessage, text string) (any, bool, error) {
	switch op {
	case "compat_open":
		var request compat.Request
		if err := json.Unmarshal(meta, &request); err != nil {
			return nil, true, err
		}
		if plan, ok := compat.Open(request, []byte(text)); ok {
			return map[string]any{"plan": plan}, true, nil
		}
		return map[string]any{"plan": nil}, true, nil
	}
	return nil, false, nil
}

func handleAgentRequestRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "agent_plan": // what a call of /v1/agent asks for, or why it may not
		var request agentloop.AgentRequest
		if err := json.Unmarshal(payload, &request); err != nil {
			return nil, true, err
		}
		plan, refusal := agentloop.PlanAgentRun(request)
		if refusal != nil {
			return map[string]any{"refusal": map[string]any{"status": refusal.Status, "body": agentloop.RefusalReply(*refusal)}}, true, nil
		}
		return map[string]any{"plan": plan}, true, nil

	case "agent_reply": // a stored run as its caller sees it
		var p struct {
			Record agentloop.AgentRunRecord `json:"record"`
			View   string                   `json:"view"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		views := map[string]func(agentloop.AgentRunRecord) map[string]any{
			"started": agentloop.StartedReply, "trace": agentloop.TraceReply, "steps": agentloop.StepsReply,
		}
		fn, ok := views[p.View]
		if !ok {
			return nil, true, errors.New("unknown agent reply view: " + p.View)
		}
		return map[string]any{"reply": fn(p.Record)}, true, nil
	}
	return nil, false, nil
}
