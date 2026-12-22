package main

import (
	"encoding/json"
	"errors"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
	"github.com/bartrumb/edgefetch/v2/internal/compat"
	"github.com/bartrumb/edgefetch/v2/internal/nodecall"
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
	case "compat_shape":
		var m struct {
			Shape      compat.Shape `json:"shape"`
			Seconds    float64      `json:"seconds"`
			Status     int          `json:"status"`
			IsPrivate  bool         `json:"isPrivate"`
			RetryAfter string       `json:"retryAfter"`
		}
		if err := json.Unmarshal(meta, &m); err != nil {
			return nil, true, err
		}
		var answer map[string]any
		if text != "" {
			if err := json.Unmarshal([]byte(text), &answer); err != nil {
				return nil, true, err
			}
		}
		if answer == nil {
			answer = map[string]any{}
		}
		body, headers := compat.FormatResponse(m.Shape, answer, m.Seconds, m.Status, m.IsPrivate, m.RetryAfter)
		return map[string]any{"ok": true, "body": body, "headers": headers}, true, nil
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

	case "agent_mcp_plan":
		var p struct {
			Args   map[string]any `json:"args"`
			UserID string         `json:"userId"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return agentloop.PlanMCPAgentCall(p.Args, p.UserID), true, nil

	case "compat_route_meta":
		var p struct {
			Method  string   `json:"method"`
			Path    string   `json:"path"`
			AuthOK  bool     `json:"authOk"`
			AuthErr string   `json:"authErr"`
			Scopes  []string `json:"scopes"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return compat.RouteMeta(p.Method, p.Path, p.AuthOK, p.AuthErr, p.Scopes, nodecall.MaxCallBytes), true, nil

	case "compat_job_reply":
		var p struct {
			Kind        string                     `json:"kind"`
			Resource    string                     `json:"resource"`
			Origin      string                     `json:"origin"`
			Address     string                     `json:"address"`
			CrawlID     string                     `json:"crawlId"`
			Finished    *compat.CrawlFinishSummary `json:"finished"`
			Status      string                     `json:"status"`
			Total       int                        `json:"total"`
			Completed   int                        `json:"completed"`
			ExpiresAtMs int64                      `json:"expiresAtMs"`
			Data        []any                      `json:"data"`
			Errors      []any                      `json:"errors"`
			Visibility  string                     `json:"visibility"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		switch p.Kind {
		case "not_found":
			return map[string]any{"ok": true, "status": 404, "body": compat.NotFoundReply(p.Resource)}, true, nil
		case "crawl_start":
			st, body := compat.CrawlStartReply(p.Origin, p.Address, p.CrawlID, p.Finished)
			return map[string]any{"ok": true, "status": st, "body": body}, true, nil
		case "batch_status":
			body := compat.BatchStatusReply(p.Status, p.Total, p.Completed, p.ExpiresAtMs, p.Data, p.Errors, p.Visibility)
			return map[string]any{"ok": true, "status": 200, "body": body}, true, nil
		default:
			return nil, true, errors.New("unknown compat_job_reply kind: " + p.Kind)
		}
	}
	return nil, false, nil
}
