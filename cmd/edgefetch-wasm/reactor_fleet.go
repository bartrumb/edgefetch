package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/fleet"
	"github.com/bartrumb/edgefetch/v2/internal/nodecall"
)

func handleFleetRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "fleet_plan":
		return answerWith(payload, fleet.Plan)
	case "fleet_admit":
		return answerWith(payload, func(line struct {
			Running []fleet.Job `json:"running"`
			Waiting []fleet.Job `json:"waiting"`
			MaxJobs int         `json:"maxJobs"`
		}) map[string]any {
			return map[string]any{"start": fleet.Admit(line.Running, line.Waiting, fleet.ClampMaxJobs(line.MaxJobs))}
		})
	case "node_hello":
		if len(payload) == 0 {
			return fleet.Hello{}.Clean(), true, nil
		}
		h, err := fleet.ParseHello(payload)
		return h, true, err
	case "node_call_assign":
		return answerWith(payload, nodecall.Assign)
	case "node_reply_shape":
		return nodecall.ShapeOfReply(), true, nil
	}
	return nil, false, nil
}

func answerWith[In, Out any](payload json.RawMessage, rule func(In) Out) (any, bool, error) {
	var in In
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
	}
	return rule(in), true, nil
}

// handleNodeCallRawRPC answers the operations on a whole call or reply.
func handleNodeCallRawRPC(op string, meta json.RawMessage, text string) (any, bool, error) {
	switch op {
	case "node_call_read":
		call, refusal := nodecall.Read(text)
		return map[string]any{"call": call, "refusal": refusal}, true, nil
	case "node_call_storage":
		return answerWith(meta, func(ask nodecall.StorageAsk) map[string]any {
			plan, refusal := nodecall.PlanStorage(text, ask)
			return map[string]any{"plan": plan, "refusal": refusal}
		})
	case "node_reply_judge":
		var results []map[string]any
		if err := json.Unmarshal([]byte(text), &results); err != nil {
			return nil, true, err
		}
		return answerWith(meta, func(reply nodecall.Reply) nodecall.Judgement { return nodecall.Judge(reply, results) })
	}
	return nil, false, nil
}
