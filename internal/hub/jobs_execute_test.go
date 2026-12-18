package hub

import (
	"context"
	"net/http"
	"reflect"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

func TestJobsPayloadTranslatesThisHubsOptionNames(t *testing.T) {
	const posting = "https://jobs.lever.co/examplecorp/1"
	for _, tc := range []struct {
		name    string
		payload map[string]any
		want    map[string]any
		pages   []string
	}{
		{"domain", map[string]any{"domain": " example.com "}, map[string]any{"domain": " example.com ", "domains": []any{"example.com"}}, nil},
		{"filters", map[string]any{"remoteOnly": true, "minSalary": 100.0}, map[string]any{"remoteOnly": true, "minSalary": 100.0, "remote": true, "minBase": 100.0}, nil},
		{
			"shared names win", map[string]any{"remoteOnly": true, "remote": false, "minSalary": 1.0, "minBase": 2.0},
			map[string]any{"remoteOnly": true, "remote": false, "minSalary": 1.0, "minBase": 2.0}, nil,
		},
		{"url", map[string]any{"url": "jobs.lever.co/examplecorp"}, map[string]any{"url": "jobs.lever.co/examplecorp"}, []string{"https://jobs.lever.co/examplecorp"}},
		{
			"verify true", map[string]any{"verify": true, "url": posting},
			map[string]any{"verify": true, "url": posting, "mode": "verify", "urls": []string{posting}}, nil,
		},
		{"verify list", map[string]any{"verify": []any{posting}}, map[string]any{"verify": []any{posting}}, nil},
		{"nothing", nil, map[string]any{}, nil},
	} {
		got, pages := jobsPayload(tc.payload)
		if !reflect.DeepEqual(got, tc.want) || !reflect.DeepEqual(pages, tc.pages) {
			t.Errorf("%s: got %v, pages %v", tc.name, got, pages)
		}
	}
}

func TestExecuteJobsRefusesCookies(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{}.handler(t, &calls)
	out, status := h.ExecuteJobs(context.Background(), map[string]any{"company": "Examplecorp", "headers": map[string]any{"Cookie": "a=b"}}, http.Header{}, "owner")
	if status != http.StatusBadRequest || out["ok"] != false || len(calls) != 0 {
		t.Fatalf("status %d, %d fetches: %v", status, len(calls), out)
	}
}

func TestExecuteJobsSaysWhenNoSearchIsSetUp(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{}.handler(t, &calls)
	out, status := h.ExecuteJobs(context.Background(), map[string]any{"query": "Engineer"}, http.Header{}, "owner")
	if status != http.StatusServiceUnavailable || out["error"] != "search_backend_unavailable" {
		t.Fatalf("status %d: %v", status, out)
	}
}

func TestVerifyTrustsTheJobBoardAPI(t *testing.T) {
	const (
		board = "https://boards-api.greenhouse.io/v1/boards/examplecorp/jobs"
		page  = "https://boards.greenhouse.io/examplecorp"
	)
	for name, tc := range map[string]struct {
		api  crawl.Result
		want jobs.VerifiedPostingStatus
	}{
		"listed":    {crawl.Result{Body: `{"jobs":[{"id":7,"title":"Engineer","absolute_url":"` + page + `/jobs/7","location":{"name":"Remote"}}]}`}, jobs.PostingStatusLive},
		"gone":      {crawl.Result{Status: 404, Outcome: classify.OutcomeSkip, Body: `{"status":404}`}, jobs.PostingStatusBoardGone},
		"challenge": {crawl.Result{Status: 403, Outcome: classify.OutcomeChallenge}, jobs.PostingStatusUnknown},
		"robots":    {crawl.Result{Status: 403, Outcome: "robots_disallowed", Problem: "robots.txt disallows this URL"}, jobs.PostingStatusUnknown},
	} {
		var calls [][]crawl.Request
		site := mapTestSite{board: tc.api, "https://job-boards.greenhouse.io/examplecorp": {Status: 403, Outcome: classify.OutcomeStop}}
		out, _ := site.handler(t, &calls).ExecuteJobs(context.Background(), map[string]any{"verify": []any{page + "/jobs/7"}}, http.Header{}, "owner")
		results, _ := out["results"].([]jobs.VerifiedPosting)
		if len(results) != 1 || results[0].Status != tc.want {
			t.Errorf("%s: %+v", name, out["results"])
		}
		seen := map[string]int{}
		for _, reqs := range calls {
			for _, r := range reqs {
				if seen[r.URL]++; seen[r.URL] > 1 {
					t.Errorf("%s: %s was asked for again", name, r.URL)
				}
			}
		}
	}
}

func TestPrivateJobsAnswersSaySo(t *testing.T) {
	rte := newRouteTestEnv(t, http.DefaultClient)
	for private, payload := range map[bool]map[string]any{
		true:  {"verify": []any{"https://careers.example.com/job/1"}, "visibility": "private"},
		false: {"verify": []any{"https://careers.example.com/job/1"}},
	} {
		rec, body := doJSONReq(t, rte.handler, "POST", "/v1/jobs", payload, nil, nil)
		if rec.Code != http.StatusOK || (body["visibility"] == "private") != private || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("private %v: %d %v %v", private, rec.Code, rec.Header(), body)
		}
	}
}
