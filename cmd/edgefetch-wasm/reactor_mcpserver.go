package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/mcpserver"
)

func handleMcpServerRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "mcp_finish": // the answer to a tool call, from how the tool went
		var p struct {
			State   mcpserver.State   `json:"state"`
			Outcome mcpserver.Outcome `json:"outcome"`
			Body    json.RawMessage   `json:"body"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return mcpserver.Finish(p.State, p.Outcome, p.Body), true, nil

	case "mcp_refuse_sites": // may this call read pages that robots.txt closes?
		var p struct {
			Call      mcpserver.Call `json:"call"`
			Allowlist []string       `json:"allowlist"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"answer": p.Call.RefuseSites(p.Allowlist)}, true, nil

	case "mcp_body_problem": // the answer to a request whose body could not be read
		var p struct {
			TooLarge bool   `json:"tooLarge"`
			UserID   string `json:"userId"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		status, reply := mcpserver.BodyProblem(p.TooLarge)
		return map[string]any{"status": status, "reply": reply, "private": callerinput.IsPrivate(nil, p.UserID)}, true, nil

	case "mcp_is_root_request": // is this request to the root of the site meant for the MCP server?
		var p struct {
			Method      string `json:"method"`
			ContentType string `json:"contentType"`
			Accept      string `json:"accept"`
			HasSession  bool   `json:"hasSession"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"is": mcpserver.IsRootRequest(p.Method, p.ContentType, p.Accept, p.HasSession)}, true, nil

	case "mcp_event_stream":
		var p struct {
			Messages []map[string]any `json:"messages"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"text": mcpserver.EventStream(p.Messages)}, true, nil

	case "access_policy_choices":
		return mcpfed.PolicyChoices(mcpserver.ToolNames()), true, nil
	}
	return nil, false, nil
}

func handleMcpServerRawRPC(op string, meta json.RawMessage, text string) (any, bool, error) {
	switch op {
	case "mcp_open": // what an MCP request gets, and which tools to run for it
		var request mcpserver.Request
		if err := json.Unmarshal(meta, &request); err != nil {
			return nil, true, err
		}
		return mcpserver.Open(request, []byte(text)), true, nil
	}
	return nil, false, nil
}
