package hub

import (
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

// TestNodeRateLimitedRecordsCooldownAndFailsOver pins that a node `rate_limited` result (plain HTTP 429 on any kind,
// including `feed`/`json` catalog pulls) records the per-site host cooldown, drops the host affinity pin, and counts as
// a stop for local-hub peer failover, exactly like `stop` and `challenge`.
func TestNodeRateLimitedRecordsCooldownAndFailsOver(t *testing.T) {
	s := NewServer(Config{AgentToken: "agent-rl-secret-token-0123456789"})
	defer s.Close()

	j := &pendingJob{jobID: "job_rl", jobNonce: "nrl", siteID: "site-1", doneCh: make(chan jobOutcome, 1)}
	s.mu.Lock()
	s.pending[j.jobID] = j
	s.affinities["store.example"] = affinityEntry{siteID: "site-1", expiresAt: time.Now().Add(time.Minute)}
	s.mu.Unlock()
	s.completePending(j.jobID, j.jobNonce, "site-1", jobOutcome{
		reply: crawl.FetchReply{Results: []crawl.Result{{
			URL:          "https://store.example/products.json?page=2",
			Kind:         classify.KindFeed,
			Status:       429,
			Outcome:      classify.OutcomeRateLimited,
			RetryAfterMs: 90_000,
		}}},
	})
	s.mu.Lock()
	_, affStill := s.affinities["store.example"]
	cdUntil, cdSet := s.cooldowns["site-1|store.example"]
	s.mu.Unlock()
	if affStill || !cdSet {
		t.Fatalf("expected affinity cleared and cooldown set on rate_limited (affStill=%v cdSet=%v)", affStill, cdSet)
	}
	if time.Until(cdUntil) < 60*time.Second {
		t.Fatalf("expected cooldown to honor RetryAfterMs=90000, got %s remaining", time.Until(cdUntil))
	}

	if !replyHitStopOrChallenge(crawl.FetchReply{Results: []crawl.Result{{Outcome: classify.OutcomeRateLimited}}}) {
		t.Fatal("expected rate_limited to trigger local-hub peer failover")
	}
	if replyHitStopOrChallenge(crawl.FetchReply{Results: []crawl.Result{{Outcome: classify.OutcomeOK}}}) {
		t.Fatal("ok result must not trigger peer failover")
	}
}
