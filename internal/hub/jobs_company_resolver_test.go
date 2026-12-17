package hub

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

// J3: careers page links to a Greenhouse board while a same-slug Ashby guess also answers (synthetic fixture).
func TestExecuteJobsCompanyResolvesThroughCareersPage(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{
		"https://examplecorp.com/careers": {
			Body: `<html><body><a href="https://boards.greenhouse.io/examplecorpinc">Open roles</a></body></html>`,
		},
		"https://boards-api.greenhouse.io/v1/boards/examplecorpinc/jobs?content=true": {
			Body: `{"jobs":[{"id":7,"title":"Staff Software Engineer, Build Systems","absolute_url":"https://boards.greenhouse.io/examplecorpinc/jobs/7","location":{"name":"Remote"},"updated_at":"2026-01-10T00:00:00Z","content":""}]}`,
		},
		"https://api.ashbyhq.com/posting-api/job-board/examplecorp?includeCompensation=true": {
			Body: `{"jobs":[{"id":"a1","title":"Staff Software Engineer, Other Tenant","jobUrl":"https://jobs.ashbyhq.com/examplecorp/a1","location":"Remote","isListed":true}]}`,
		},
	}.handler(t, &calls)
	out, _ := h.ExecuteJobs(context.Background(), map[string]any{"company": "Examplecorp", "query": "Staff Software Engineer"}, http.Header{}, "owner")
	if out["boardSource"] != "discovered" {
		t.Fatalf("boardSource = %v, want discovered", out["boardSource"])
	}
	jobsOut, _ := out["jobs"].([]jobs.StructuredJobRecord)
	if len(jobsOut) != 1 || !strings.Contains(jobsOut[0].URL, "greenhouse.io/examplecorpinc") {
		t.Fatalf("company: must use the careers-page board, got %+v", jobsOut)
	}

	viaDomain, _ := h.ExecuteJobs(context.Background(), map[string]any{"domains": []any{"examplecorp.com/careers"}, "query": "Staff Software Engineer"}, http.Header{}, "owner")
	domJobs, _ := viaDomain["jobs"].([]jobs.StructuredJobRecord)
	if len(domJobs) != 1 || domJobs[0].URL != jobsOut[0].URL {
		t.Fatalf("company: and domains: must resolve to the same board: company=%+v domains=%+v", jobsOut, domJobs)
	}
}

func TestExecuteJobsCompanyWithoutCareersBoardIsGuess(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{
		"https://api.ashbyhq.com/posting-api/job-board/examplecorp?includeCompensation=true": {
			Body: `{"jobs":[{"id":"a1","title":"Staff Software Engineer","jobUrl":"https://jobs.ashbyhq.com/examplecorp/a1","location":"Remote","isListed":true}]}`,
		},
	}.handler(t, &calls)
	out, _ := h.ExecuteJobs(context.Background(), map[string]any{"company": "Examplecorp", "query": "Staff Software Engineer"}, http.Header{}, "owner")
	if out["boardSource"] != "guess" {
		t.Fatalf("boardSource = %v, want guess", out["boardSource"])
	}
}
