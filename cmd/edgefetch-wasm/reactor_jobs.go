package main

import (
	"encoding/json"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

func init() {
	jobsRPC = handleJobsRPC
	jobsRawRPC = handleJobsRawRPC
}

func handleJobsRawRPC(op string, meta json.RawMessage, rawStr string) (any, bool, error) {
	switch op {
	default:
		return nil, false, nil
	}
}

func handleJobsRPC(op string, payload json.RawMessage) (any, bool, error) {
	if !strings.HasPrefix(op, "jobs_") {
		return nil, false, nil
	}
	switch op {
	case "jobs_is_legal_boilerplate":
		var p struct {
			Text    string `json:"text"`
			Heading string `json:"heading"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"boilerplate": jobs.IsJobLegalBoilerplateChunk(p.Text, p.Heading)}, true, nil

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

	case "jobs_probe_policy":
		// Failover / probe-miss policy for the Worker's jobs and scrape glue (single Go source of truth).
		var p struct {
			Kind        string `json:"kind"`
			Status      int    `json:"status"`
			Outcome     string `json:"outcome"`
			SpecID      string `json:"specId"`
			ContentType string `json:"contentType"`
			Body        string `json:"body"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		switch p.Kind {
		case "retry_other_executor":
			return map[string]any{"retry": classify.RetryOnAnotherExecutor(p.Status, p.Outcome)}, true, nil
		case "workday_definitive_miss":
			return map[string]any{"ok": jobs.IsWorkdayDefinitiveMiss(p.SpecID, p.Status, p.ContentType, p.Body)}, true, nil
		}
		return map[string]any{"error": "unknown jobs_probe_policy kind"}, true, nil

	default:
		return nil, false, nil
	}
}
