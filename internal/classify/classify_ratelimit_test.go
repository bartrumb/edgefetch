package classify

import "testing"

// TestClassify429IsRateLimitedOnEveryKind pins that a plain HTTP 429 (no WAF / edge challenge markers) classifies as
// `rate_limited` for every fetch kind. Production traces showed worker nodes reporting `feed` and `json` 429s
// (Shopify `/products.json` catalog pulls) as `error`, while the in-Worker container path reported the same
// responses as `rate_limited`, so per-host cooldowns keyed on the outcome never fired for node results.
func TestClassify429IsRateLimitedOnEveryKind(t *testing.T) {
	kinds := []Kind{KindFeed, KindJSON, KindPage, KindText, KindCatalog, KindScrape, KindRender, KindPDF, KindBinary}
	hdr := map[string][]string{"Content-Type": {"application/json"}, "Retry-After": {"120"}}
	for _, k := range kinds {
		t.Run(string(k), func(t *testing.T) {
			out, prob := Classify(k, 429, hdr, []byte(`{"errors":"Too Many Requests"}`))
			if out != OutcomeRateLimited {
				t.Fatalf("Classify(%s, 429) outcome = %q, want %q (problem %q)", k, out, OutcomeRateLimited, prob)
			}
			if prob != "HTTP 429" {
				t.Fatalf("Classify(%s, 429) problem = %q, want %q", k, prob, "HTTP 429")
			}
			if !StopsHost(k, out) {
				t.Fatalf("StopsHost(%s, rate_limited) = false, want true", k)
			}
			if aout, _ := ClassifyAuto(k, true, 429, hdr, nil); aout != OutcomeRateLimited {
				t.Fatalf("ClassifyAuto(%s, 429) outcome = %q, want %q", k, aout, OutcomeRateLimited)
			}
			// A 429 depends on the egress IP, so another worker node or the container may succeed.
			if !RetryOnAnotherExecutor(429, string(out)) {
				t.Fatalf("RetryOnAnotherExecutor(429, %q) = false for %s, want true", out, k)
			}
		})
	}
}

// TestClassify429WithChallengeStaysChallenge pins the other direction: a 429 carrying an edge challenge marker is a
// WAF challenge (never retried, never failed over), not a plain rate limit.
func TestClassify429WithChallengeStaysChallenge(t *testing.T) {
	hdr := map[string][]string{"Content-Type": {"text/html"}, "Cf-Mitigated": {"challenge"}}
	for _, k := range []Kind{KindFeed, KindJSON, KindPage} {
		if out, _ := Classify(k, 429, hdr, []byte("<html></html>")); out != OutcomeChallenge {
			t.Fatalf("Classify(%s, 429 + cf-mitigated challenge) = %q, want %q", k, out, OutcomeChallenge)
		}
	}
}
