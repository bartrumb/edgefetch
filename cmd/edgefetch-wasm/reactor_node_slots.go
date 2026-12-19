package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/nodeslots"
)

// handleNodeSlotsRPC serves the rules for jobs that run at the same time on one node.
func handleNodeSlotsRPC(op string, payload json.RawMessage) (any, bool, error) {
	var p struct {
		Announced string              `json:"announced"`
		Requests  []nodeslots.Request `json:"requests"`
		CanRender bool                `json:"canRender"`
		Running   []nodeslots.Job     `json:"running"`
		Waiting   []nodeslots.Job     `json:"waiting"`
		Slots     int                 `json:"slots"`
	}
	switch op {
	case "node_job_capacity", "node_job", "node_jobs_startable":
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
	}
	switch op {
	case "node_job_capacity": // 0 when the node announced none
		return map[string]any{"slots": nodeslots.Announced(p.Announced)}, true, nil
	case "node_job":
		return map[string]any{"job": nodeslots.JobOf(p.Requests, p.CanRender)}, true, nil
	case "node_jobs_startable": // the places in `waiting` of the jobs that may start now
		return map[string]any{"start": nodeslots.Startable(p.Running, p.Waiting, p.Slots)}, true, nil
	}
	return nil, false, nil
}
