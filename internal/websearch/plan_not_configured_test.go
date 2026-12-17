package websearch

import (
	"encoding/json"
	"regexp"
	"testing"
)

var envNameRe = regexp.MustCompile(`(?i)SERPER|SEARXNG|BRAVE_API|TAVILY_API|_API_KEY|_URL\b|\bD1\b`)

// A search nothing can serve answers with a stable, retryable code. The client-facing text must not
// name server env vars; the operator hint lives in server logs and docs.
func TestMakePlan_NotConfiguredHasNoEnvNames(t *testing.T) {
	p := MakePlan(PlanInput{Payload: json.RawMessage(`{"query":"synthetic open web query"}`), AllowLiveFetch: true})
	if p.OK || p.Status != 503 {
		t.Fatalf("plan = %+v, want a 503 failure", p)
	}
	if p.Error != "search_backend_unavailable" || !p.Retryable {
		t.Fatalf("error = %q retryable = %v, want search_backend_unavailable / true", p.Error, p.Retryable)
	}
	if p.Message == "" || envNameRe.MatchString(p.Message) {
		t.Fatalf("client message %q must be set and must not name env vars", p.Message)
	}
	body, _ := json.Marshal(p)
	if envNameRe.MatchString(string(body)) {
		t.Fatalf("plan JSON names env vars: %s", body)
	}
	if !envNameRe.MatchString(NotConfiguredOperatorHint) {
		t.Fatalf("operator hint %q should still tell operators what to set", NotConfiguredOperatorHint)
	}
}
