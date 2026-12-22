package main

import (
	"encoding/json"
	"errors"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
)

func handleAgentRawRPC(op string, meta json.RawMessage, rawStr string) (any, bool, error) {
	switch op {
	case "llm_parse_response":
		var m struct {
			Provider         agentloop.LLMProvider `json:"provider"`
			Status           int                   `json:"status"`
			AllowedToolNames []string              `json:"allowedToolNames"`
		}
		if len(meta) > 0 {
			if err := json.Unmarshal(meta, &m); err != nil {
				return nil, true, err
			}
		}
		res := agentloop.ParseProviderHTTPResponse(m.Provider, m.Status, []byte(rawStr), m.AllowedToolNames)
		return res, true, nil

	case "llm_page_answer": // what the answer of a model says about a page; the text is that answer
		var m struct {
			Mode  string         `json:"mode"`
			Found map[string]any `json:"found"`
		}
		if err := json.Unmarshal(meta, &m); err != nil {
			return nil, true, err
		}
		if m.Mode == "extract_json" {
			return map[string]any{"fields": agentloop.FieldsOf(rawStr, m.Found)}, true, nil
		}
		return map[string]any{"summary": agentloop.SummaryOf(rawStr)}, true, nil

	default:
		return nil, false, nil
	}
}

func handleAgentRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "llm_resolve_config":
		var p agentloop.ResolveLLMConfigInput
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return agentloop.ResolveLLMConfig(p), true, nil

	case "llm_build_request":
		var p agentloop.LLMProviderTurnParams
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		req, err := agentloop.BuildProviderHTTPRequest(p)
		if err != nil {
			return nil, true, err
		}
		return req, true, nil

	case "llm_parse_workers_ai":
		var p struct {
			RawOut           map[string]any `json:"rawOut"`
			AllowedToolNames []string       `json:"allowedToolNames"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		if p.RawOut == nil {
			p.RawOut = map[string]any{}
		}
		return agentloop.ParseWorkersAIResponse(p.RawOut, p.AllowedToolNames), true, nil

	case "llm_page_turn":
		var p agentloop.PageTurnRequest
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"turn": agentloop.PlanPageTurn(p)}, true, nil

	case "agent_find_adapters":
		var p agentloop.FindRelevantAdaptersInput
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{
			"matches":              agentloop.FindRelevantAdapters(p),
			"totalIndexedAdapters": agentloop.DefaultTotalIndexedAdapters(),
		}, true, nil

	case "agent_step":
		// One step of a run: start, or the previous state with the outcome of its action. A run is a question about an
		// artifact or research.
		type run struct {
			Question *agentloop.Question `json:"question,omitempty"`
			Research *agentloop.Research `json:"research,omitempty"`
		}
		var p struct {
			Start *struct {
				Question *agentloop.QuestionInput `json:"question"`
				Research *agentloop.ResearchInput `json:"research"`
			} `json:"start"`
			State run                     `json:"state"`
			Event agentloop.ResearchEvent `json:"event"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		var action agentloop.ResearchAction
		state := p.State
		switch {
		case p.Start != nil && p.Start.Question != nil:
			state.Question, action, action.Refusal = agentloop.StartQuestion(*p.Start.Question)
		case p.Start != nil && p.Start.Research != nil:
			state.Research, action, action.Refusal = agentloop.StartResearch(*p.Start.Research)
		case state.Question != nil:
			action = state.Question.Step(p.Event)
		case state.Research != nil:
			action = state.Research.Step(p.Event)
		default:
			return nil, true, errors.New("state or start is required")
		}
		out := map[string]any{"state": state, "action": action}
		if action.Refusal != nil {
			out["refusalReply"] = map[string]any{
				"status": action.Refusal.Status,
				"body":   agentloop.RefusalReply(*action.Refusal),
			}
		} else if p.Start != nil {
			if state.Question != nil {
				out["startedWebhook"] = agentloop.StartedWebhookData(state.Question.Record)
			} else if state.Research != nil {
				out["startedWebhook"] = agentloop.StartedWebhookData(state.Research.Record)
			}
		}
		return out, true, nil

	case "agent_format_response":
		var p struct {
			Record       agentloop.AgentRunRecord `json:"record"`
			HasData      bool                     `json:"hasData"`
			IncludeTrace bool                     `json:"includeTrace"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		if p.HasData {
			p.Record.HasData = true
		}
		return map[string]any{
			"out":          agentloop.FormatPublicAgentResponse(p.Record, p.IncludeTrace),
			"httpStatus":   agentloop.ReplyStatus(p.Record),
			"webhookEvent": agentloop.EndedWebhookEvent(p.Record),
		}, true, nil

	case "agent_status":
		var p struct {
			Status agentloop.AgentStatus `json:"status"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"active": agentloop.IsActiveStatus(p.Status)}, true, nil

	case "agent_cancel":
		var p struct {
			Found      *bool                     `json:"found"`
			Status     agentloop.AgentStatus     `json:"status"`
			Visibility string                    `json:"visibility"`
			Record     *agentloop.AgentRunRecord `json:"record"`
			NowMs      int64                     `json:"nowMs"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		rec := p.Record
		if p.Found != nil {
			if *p.Found {
				rec = &agentloop.AgentRunRecord{Status: p.Status, Visibility: p.Visibility}
			} else {
				rec = nil
			}
		}
		mutated, reply := agentloop.CancelRunRecord(rec, p.NowMs)
		out := map[string]any{"mutated": mutated, "reply": reply}
		if mutated && rec != nil {
			patch := map[string]any{
				"status":     rec.Status,
				"stopReason": rec.StopReason,
				"updatedAt":  rec.UpdatedAt,
			}
			if rec.FinishedAt != nil {
				patch["finishedAt"] = *rec.FinishedAt
			}
			out["patch"] = patch
		}
		return out, true, nil

	case "agent_reply_adapter":
		var p struct {
			ExtractorID string   `json:"extractorId"`
			JobSources  []string `json:"jobSources"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"adapter": agentloop.ReplyAdapterID(p.ExtractorID, p.JobSources)}, true, nil

	default:
		return nil, false, nil
	}
}
