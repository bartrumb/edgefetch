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
	case "jobs_analyze_redirect":
		var p struct {
			RequestedURL string `json:"requestedUrl"`
			FinalURL     string `json:"finalUrl"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"analysis": jobs.AnalyzeURLRedirect(p.RequestedURL, p.FinalURL)}, true, nil

	case "jobs_build_blocked":
		var p struct {
			URL     string            `json:"url"`
			Outcome string            `json:"outcome"`
			Problem string            `json:"problem"`
			Status  int               `json:"status"`
			Headers map[string]string `json:"headers"`
			RawBody string            `json:"rawBody"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"blocked": jobs.BuildBlockedInfo(p.URL, p.Outcome, p.Problem, p.Status, p.Headers, p.RawBody)}, true, nil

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
