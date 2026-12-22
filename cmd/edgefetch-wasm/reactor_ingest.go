package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/ingest"
)

// handleIngestRPC serves what the hub records about the fetches of a job.
func handleIngestRPC(op string, payload json.RawMessage) (any, bool, error) {
	var p struct {
		Results  []ingest.Result  `json:"results"`
		Items    []ingest.Item    `json:"items"`
		Via      string           `json:"via"`
		Claimed  ingest.Content   `json:"claimed"`
		Recorded *ingest.Recorded `json:"recorded"`
		Read     *ingest.Content  `json:"read"`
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
		bodies, pages := ingest.BodiesToCheck(p.Items)
		return map[string]any{"bodies": bodies, "pages": pages}, true, nil
	case "ingest_judge":
		return ingest.Judge(p.Claimed, p.Recorded, p.Read), true, nil
	}
	return nil, false, nil
}
