package main

import (
	"encoding/json"
	"errors"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
)

func handleAgentRawRPC(op string, meta json.RawMessage, rawStr string) (any, bool, error) {
	switch op {
	case "llm_parse_loose_json":
		return map[string]any{
			"object": agentloop.ParseLooseJSONObject(rawStr),
		}, true, nil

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

	case "llm_deterministic_summary":
		var m struct {
			Title string `json:"title"`
		}
		if len(meta) > 0 {
			_ = json.Unmarshal(meta, &m)
		}
		return map[string]any{
			"summary": agentloop.BuildDeterministicSummary(rawStr, m.Title),
		}, true, nil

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

	case "llm_redact_config":
		var p struct {
			Config *agentloop.LoggableLLMConfigInput `json:"config"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"out": agentloop.RedactLLMConfigForLog(p.Config)}, true, nil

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

	case "llm_build_prompts":
		var p struct {
			Mode     string         `json:"mode"` // "summarize" or "extract_json"
			Markdown string         `json:"markdown"`
			Title    string         `json:"title"`
			URL      string         `json:"url"`
			Prompt   string         `json:"prompt"`
			Schema   map[string]any `json:"schema"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		if p.Mode == "extract_json" {
			return map[string]any{
				"messages": agentloop.BuildExtractJSONMessages(p.URL, p.Title, p.Prompt, p.Schema, p.Markdown),
			}, true, nil
		}
		return map[string]any{
			"messages": agentloop.BuildSummarizeMessages(p.Markdown, p.Title),
		}, true, nil

	case "agent_find_adapters":
		var p agentloop.FindRelevantAdaptersInput
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{
			"matches":              agentloop.FindRelevantAdapters(p),
			"totalIndexedAdapters": agentloop.DefaultTotalIndexedAdapters(),
		}, true, nil

	case "agent_mcp_selector_match":
		var p struct {
			Selector string `json:"selector"`
			RowID    string `json:"rowId"`
			RowSlug  string `json:"rowSlug"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{
			"matched": agentloop.DoesMCPServerSelectorMatchRow(p.Selector, p.RowID, p.RowSlug),
		}, true, nil

	case "agent_research_step":
		// One step of a research run: start, or the previous state with the outcome of its action.
		var p struct {
			Start *agentloop.ResearchInput `json:"start"`
			State *agentloop.Research      `json:"state"`
			Event agentloop.ResearchEvent  `json:"event"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		if p.Start != nil {
			state, action, refusal := agentloop.StartResearch(*p.Start)
			return map[string]any{"state": state, "action": action, "refusal": refusal}, true, nil
		}
		if p.State == nil {
			return nil, true, errors.New("state or start is required")
		}
		action := p.State.Step(p.Event)
		return map[string]any{"state": p.State, "action": action}, true, nil

	case "agent_artifact_step":
		// One step of an artifact question: start, or the previous state with the outcome of its action.
		var p struct {
			Start *agentloop.ArtifactQAInput `json:"start"`
			State *agentloop.ArtifactQA      `json:"state"`
			Event agentloop.ArtifactQAEvent  `json:"event"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		if p.Start != nil {
			state, action := agentloop.StartArtifactQA(*p.Start)
			return map[string]any{"state": state, "action": action}, true, nil
		}
		if p.State == nil {
			return nil, true, errors.New("state or start is required")
		}
		action := p.State.Step(p.Event)
		return map[string]any{"state": p.State, "action": action}, true, nil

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
			"out": agentloop.FormatPublicAgentResponse(p.Record, p.IncludeTrace),
		}, true, nil

	default:
		return nil, false, nil
	}
}
