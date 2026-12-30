package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/ingest"
)

// handleIngestRPC serves what the hub records about the fetches of a job.
func handleIngestRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "ingest_tracked_fetches":
		var p struct {
			Rendered []bool `json:"rendered"`
			UUID     string `json:"uuid"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		jobID, ids := ingest.PrepareTrackedFetchIDs(p.Rendered, p.UUID)
		return map[string]any{"jobId": jobID, "ids": ids}, true, nil
	case "ingest_tab_plan":
		var p ingest.TabIngestInput
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return ingest.PlanTabIngest(p), true, nil
	case "ingest_tab_finish":
		var p ingest.TabIngestFinishInput
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		out, err := ingest.FinishTabIngest(p)
		return out, true, err
	}
	var p struct {
		Results   []ingest.Result  `json:"results"`
		Items     []ingest.Item    `json:"items"`
		Via       string           `json:"via"`
		FetchedAt int64            `json:"fetchedAt"`
		Claimed   ingest.Content   `json:"claimed"`
		Recorded  *ingest.Recorded `json:"recorded"`
		Read      *ingest.Content  `json:"read"`
		Reason    string           `json:"reason"`
	}
	switch op {
	case "ingest_items", "ingest_rows", "ingest_bodies", "ingest_judge":
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
	}
	switch op {
	case "ingest_items":
		return map[string]any{"kept": ingest.Items(p.Results), "siteId": ingest.SiteIDFromVia(p.Via)}, true, nil
	case "ingest_rows":
		rows, err := ingest.Rows(p.Items, p.Via)
		return map[string]any{"rows": rows}, true, err
	case "ingest_bodies":
		bodies, pages, pagesByContentSha := ingest.PlanBodies(p.Items, p.FetchedAt)
		return map[string]any{"bodies": bodies, "pages": pages, "pagesByContentSha": pagesByContentSha}, true, nil
	case "ingest_judge":
		if p.Reason != "" {
			return ingest.Verdict{
				Status:  "rejected",
				Reason:  p.Reason,
				Problem: ingest.RejectionProblem(p.Reason),
				Delete:  p.Recorded == nil || !p.Recorded.Verified,
			}, true, nil
		}
		return ingest.Judge(p.Claimed, p.Recorded, p.Read), true, nil
	}
	return nil, false, nil
}
