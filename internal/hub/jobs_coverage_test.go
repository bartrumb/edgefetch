package hub

import (
	"context"
	"net/http"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestExecuteJobsUnreadableBoardReportsCoverageNone(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{}.handler(t, &calls) // every URL answers 404
	out, st := h.ExecuteJobs(context.Background(), map[string]any{"company": "Examplecorp", "query": "Engineer"}, http.Header{}, "owner")
	if st != http.StatusOK {
		t.Fatalf("status = %d", st)
	}
	if out["coverage"] != "none" || out["complete"] != false {
		t.Fatalf("unreadable boards must give coverage none / complete false, got coverage=%v complete=%v", out["coverage"], out["complete"])
	}
	if notes, _ := out["notes"].([]string); len(notes) == 0 {
		t.Fatalf("coverage none must explain itself in notes, got %v", out["notes"])
	}
}

func TestExecuteJobsReadBoardReportsCoverageFull(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{
		"https://boards-api.greenhouse.io/v1/boards/examplecorp/jobs": {
			Body: `{"jobs":[{"id":1,"title":"Platform Engineer, Kubernetes","absolute_url":"https://boards.greenhouse.io/examplecorp/jobs/1","location":{"name":"Remote"},"updated_at":"2026-01-10T00:00:00Z"}]}`,
		},
		"https://boards-api.greenhouse.io/v1/boards/examplecorp/jobs/1?content=true": {
			Body: `{"id":1,"title":"Platform Engineer, Kubernetes","absolute_url":"https://boards.greenhouse.io/examplecorp/jobs/1","location":{"name":"Remote"},"content":"Run clusters."}`,
		},
	}.handler(t, &calls)
	out, _ := h.ExecuteJobs(context.Background(), map[string]any{"url": "https://boards.greenhouse.io/examplecorp", "query": "Kubernetes"}, http.Header{}, "owner")
	if out["coverage"] != "full" || out["complete"] != true || out["count"] != 1 {
		t.Fatalf("read board: got coverage=%v complete=%v count=%v", out["coverage"], out["complete"], out["count"])
	}
}
