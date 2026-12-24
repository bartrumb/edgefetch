package fetchtool

import (
	"testing"
	"time"
)

func TestV2914FetchURLMaxCharsAndDNSTopLevelOutcome(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	plan := NewPlan(Call{
		Args: map[string]any{
			"url":      "https://example.com/doc.txt",
			"maxChars": float64(600),
		},
	}, now)
	if plan.Problem != "" {
		t.Fatalf("unexpected plan problem: %s", plan.Problem)
	}
	if plan.InlineChars != 600 {
		t.Fatalf("InlineChars = %d, want 600", plan.InlineChars)
	}

	got := plan.Finish(200, []Result{{
		URL:     "https://nonexistent.invalid/",
		Outcome: "dns_not_found",
		Problem: "lookup nonexistent.invalid: no such host",
	}}, nil, now)
	if !got.IsError || got.Fields["outcome"] != "dns_not_found" || got.Fields["error"] != "dns_not_found" || got.Fields["retryable"] != false {
		t.Fatalf("expected top-level outcome=dns_not_found + error=dns_not_found + retryable=false, got %+v", got.Fields)
	}
}
