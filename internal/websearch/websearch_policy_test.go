package websearch

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSurfacePolicyAndOperatorHint(t *testing.T) {
	// EnvDisableBrave disables Brave; DirectSurface selects rrf when serper + brave are both on.
	p1 := MakePlan(PlanInput{
		Payload:       json.RawMessage(`{"query":"golang testing"}`),
		Configured:    map[string]bool{"serper": true, "brave": true},
		DirectSurface: true,
	})
	if !p1.OK || p1.Mode != "rrf" {
		t.Fatalf("expected rrf on direct surface, got ok=%v mode=%q", p1.OK, p1.Mode)
	}
	p2 := MakePlan(PlanInput{
		Payload:         json.RawMessage(`{"query":"golang testing"}`),
		Configured:      map[string]bool{"serper": true, "brave": true},
		DirectSurface:   true,
		EnvDisableBrave: " 1 ",
	})
	if !p2.OK || p2.Mode != "waterfall" {
		t.Fatalf("expected waterfall when EnvDisableBrave=1, got ok=%v mode=%q", p2.OK, p2.Mode)
	}

	// CallerScopes without crawl:fetch blocks live fetch (site_crawl unhonored).
	readOnly := []string{"crawl:read"}
	p3 := MakePlan(PlanInput{
		Payload:        json.RawMessage(`{"query":"site:example.com docs"}`),
		Configured:     map[string]bool{"serper": true},
		AllowLiveFetch: true,
		CallerScopes:   &readOnly,
	})
	if !p3.OK || p3.CanEdgeMap {
		t.Fatalf("expected CanEdgeMap=false without crawl:fetch scope, got %+v", p3)
	}

	// StartSearch populates OperatorHint on SearchReply when search_backend_unavailable without leaking into Body.
	var h Health
	_, act := StartSearch(&h, SearchInput{
		PlanInput: PlanInput{Payload: json.RawMessage(`{"query":"open web query"}`), AllowLiveFetch: true},
	})
	if act.Reply == nil || act.Reply.Status != 503 || act.Reply.OperatorHint != NotConfiguredOperatorHint {
		t.Fatalf("expected 503 with OperatorHint, got %+v", act.Reply)
	}
	bodyBytes, _ := json.Marshal(act.Reply.Body)
	if strings.Contains(string(bodyBytes), "SERPER_API_KEY") {
		t.Fatalf("operator hint leaked into client body: %s", bodyBytes)
	}
}
