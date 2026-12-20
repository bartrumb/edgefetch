package main

import (
	"encoding/json"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

func handleJobsRPC(op string, payload json.RawMessage) (any, bool, error) {
	if !strings.HasPrefix(op, "jobs_") {
		return nil, false, nil
	}
	switch op {
	case "jobs_workday_miss": // does this reply mean that the Workday board does not exist?
		var p struct {
			Status      int    `json:"status"`
			SpecID      string `json:"specId"`
			ContentType string `json:"contentType"`
			Body        string `json:"body"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": jobs.IsWorkdayDefinitiveMiss(p.SpecID, p.Status, p.ContentType, p.Body)}, true, nil

	default:
		return nil, false, nil
	}
}
