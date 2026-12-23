package hub

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

// coverage-none jobs call: every board URL answers 404 (synthetic company, no real application data).
func jobsFallbackHandler(t *testing.T, search func(context.Context, WebSearchRequest) (*WebSearchResponse, error)) *RouteHandler {
	t.Helper()
	var calls [][]crawl.Request
	h := mapTestSite{}.handler(t, &calls)
	h.deps.ExecuteWebSearch = search
	return h
}

func TestExecuteJobsFallbackSearchOffByDefault(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	h := jobsFallbackHandler(t, func(_ context.Context, req WebSearchRequest) (*WebSearchResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		queries = append(queries, req.Query)
		return &WebSearchResponse{Provider: "test"}, nil
	})
	out, st := h.ExecuteJobs(context.Background(), map[string]any{"company": "Examplecorp", "query": "Engineer"}, http.Header{}, "owner")
	if st != http.StatusOK || out["coverage"] != "none" {
		t.Fatalf("status=%d coverage=%v", st, out["coverage"])
	}
	// A company without a readable board is looked up on the job-board hosts. The open-web search stays off.
	for _, q := range queries {
		if !strings.Contains(q, "site:") {
			t.Fatalf("fallback search must not run unless fallbackSearch:true, searched %q", q)
		}
	}
	if _, has := out["unverifiedLeads"]; has {
		t.Fatalf("no unverifiedLeads key when the fallback is off, got %v", out["unverifiedLeads"])
	}
}

func TestExecuteJobsFallbackSearchReturnsUnverifiedLeads(t *testing.T) {
	var mu sync.Mutex
	var got WebSearchRequest
	h := jobsFallbackHandler(t, func(_ context.Context, req WebSearchRequest) (*WebSearchResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		got = req
		return &WebSearchResponse{Provider: "test", Results: []WebSearchHit{
			{Result: websearch.Result{Title: "Examplecorp careers", URL: "https://careers.example.com/jobs"}, Snippet: "Open roles at Examplecorp"},
			{Result: websearch.Result{Title: "Insecure", URL: "http://careers.example.com/x"}},
		}}, nil
	})
	out, st := h.ExecuteJobs(context.Background(), map[string]any{"company": "Examplecorp", "query": "Engineer", "fallbackSearch": true}, http.Header{}, "owner")
	if st != http.StatusOK || out["coverage"] != "none" {
		t.Fatalf("status=%d coverage=%v", st, out["coverage"])
	}
	if got.Query != `"Examplecorp" Engineer careers` {
		t.Fatalf("search query = %q", got.Query)
	}
	leads, _ := out["unverifiedLeads"].([]jobs.UnverifiedLead)
	if len(leads) != 1 || leads[0].Verified || leads[0].URL != "https://careers.example.com/jobs" {
		t.Fatalf("want one unverified https lead, got %+v", out["unverifiedLeads"])
	}
	if out["count"] != 0 {
		t.Fatalf("leads must never be counted as verified jobs, count=%v", out["count"])
	}
	if _, has := out["warnings"]; has {
		t.Fatalf("no warning when the backend answered, got %v", out["warnings"])
	}
}

func TestExecuteJobsFallbackSearchBackendUnavailableIsWarning(t *testing.T) {
	for name, search := range map[string]func(context.Context, WebSearchRequest) (*WebSearchResponse, error){
		"nil-backend": nil,
		"error": func(context.Context, WebSearchRequest) (*WebSearchResponse, error) {
			return nil, errors.New("provider down")
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := jobsFallbackHandler(t, search)
			out, st := h.ExecuteJobs(context.Background(), map[string]any{"company": "Examplecorp", "query": "Engineer", "fallbackSearch": true}, http.Header{}, "owner")
			if st != http.StatusOK || out["ok"] != true {
				t.Fatalf("backend unavailable must not fail the call: status=%d ok=%v", st, out["ok"])
			}
			w, _ := out["warnings"].([]string)
			if len(w) != 1 || w[0] != "search_backend_unavailable" {
				t.Fatalf("want search_backend_unavailable warning, got %v", out["warnings"])
			}
			if leads, _ := out["unverifiedLeads"].([]jobs.UnverifiedLead); len(leads) != 0 {
				t.Fatalf("no leads without a backend, got %+v", leads)
			}
		})
	}
}
