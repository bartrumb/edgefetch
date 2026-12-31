package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

// handleSalaryRPC serves the salary aggregation ops. All normalization and statistics live in
// internal/jobs/salary.go; the Worker only persists observations (one per posting URL) and calls these.
func handleSalaryRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "salary_request": // checks a call of `salaries`
		var p struct {
			Payload map[string]any `json:"payload"`
			NowMs   int64          `json:"nowMs"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		req, refusal := jobs.ReadSalaryRequest(p.Payload, p.NowMs)
		return map[string]any{"request": req, "refusal": refusal, "maxStored": jobs.MaxSalaryObservationsRead}, true, nil
	case "salary_answer": // makes its reply from the stored pay ranges
		var p struct {
			Request   jobs.SalaryRequest       `json:"request"`
			Stored    []jobs.SalaryObservation `json:"stored"`
			Refreshed bool                     `json:"refreshed"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		answer, needsSearch := p.Request.Answer(p.Stored, p.Refreshed)
		out := map[string]any{"answer": answer, "needsSearch": needsSearch}
		if needsSearch {
			out["refreshJobsPayload"] = p.Request.RefreshJobsPayload()
		}
		return out, true, nil
	case "salary_validate": // validates node-reported salary observations before storage
		var p struct {
			Observations []jobs.SalaryObservation `json:"observations"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"observations": jobs.ValidateSalaryObservations(p.Observations)}, true, nil
	}
	return nil, false, nil
}
