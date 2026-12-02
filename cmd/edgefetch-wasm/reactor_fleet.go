package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/fleet"
)

func handleFleetRPC(op string, payload json.RawMessage) (any, bool, error) {
	if op != "fleet_plan" {
		return nil, false, nil
	}
	var req fleet.PlanRequest
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, true, err
		}
	}
	return fleet.Plan(req), true, nil
}
