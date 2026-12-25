package crawl

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

func TestHostThrottleDoesNotFreezeUnrelatedHosts(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/robots.txt", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/429", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "45")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	mux.HandleFunc("/challenge", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cf-Mitigated", "challenge")
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<html><title>Just a moment...</title></html>"))
	})
	mux.HandleFunc("/ok", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<html><body>healthy</body></html>"))
	})

	sumSleeps := func(s *recordedSleeps) time.Duration {
		s.mu.Lock()
		defer s.mu.Unlock()
		var total time.Duration
		for _, d := range s.all {
			total += d
		}
		return total
	}
	resetSleeps := func(s *recordedSleeps) {
		s.mu.Lock()
		s.all = nil
		s.mu.Unlock()
	}

	t.Run("429_retry_after_stays_per_host", func(t *testing.T) {
		c, sleeps := newTestCrawler(t, mux)
		fixedNow := time.Unix(1_798_200_000, 0)
		c.Now = func() time.Time { return fixedNow }

		res := c.Run(context.Background(), []Request{
			{ID: "a", URL: "http://throttled.test/429", Kind: classify.KindPage},
		}, Options{PauseMs: 10, GapMs: 25, Retries: 0})
		if len(res) != 1 || res[0].Status != http.StatusTooManyRequests {
			t.Fatalf("expected 429 on throttled.test, got %+v", res)
		}
		if wait := c.hostStateFor("throttled.test").WaitDelay(fixedNow); wait < 45*time.Second {
			t.Fatalf("expected throttled.test per-host WaitDelay >= 45s, got %v", wait)
		}
		if cd := c.hostStateFor("throttled.test").CoolingDownRetryAfterMs(fixedNow); cd < 44_000 {
			t.Fatalf("expected throttled.test per-host CoolingDownRetryAfterMs >= 44000, got %d", cd)
		}

		resetSleeps(sleeps)
		unrelated := c.Run(context.Background(), []Request{
			{ID: "b", URL: "http://unrelated-b.test/ok", Kind: classify.KindPage},
			{ID: "c", URL: "http://unrelated-c.test/ok", Kind: classify.KindPage},
		}, Options{PauseMs: 10, GapMs: 25, Retries: 0})
		for i, r := range unrelated {
			if r.Outcome != classify.OutcomeOK {
				t.Fatalf("unrelated[%d] expected ok, got %+v", i, r)
			}
		}
		if total := sumSleeps(sleeps); total >= 500*time.Millisecond {
			t.Fatalf("429 on throttled.test froze unrelated hosts: total sleep = %v (want < 500ms)", total)
		}
	})

	t.Run("challenge_throttle_stays_per_host", func(t *testing.T) {
		c, sleeps := newTestCrawler(t, mux)
		fixedNow := time.Unix(1_798_200_000, 0)
		c.Now = func() time.Time { return fixedNow }

		res := c.Run(context.Background(), []Request{
			{ID: "ch", URL: "http://challenged.test/challenge", Kind: classify.KindPage},
		}, Options{PauseMs: 10, GapMs: 25, Retries: 0})
		if len(res) != 1 || res[0].Outcome != classify.OutcomeChallenge {
			t.Fatalf("expected challenge on challenged.test, got %+v", res)
		}
		if wait := c.hostStateFor("challenged.test").WaitDelay(fixedNow); wait < politeness.DefaultThrottlePause {
			t.Fatalf("expected challenged.test per-host WaitDelay >= %v, got %v", politeness.DefaultThrottlePause, wait)
		}

		resetSleeps(sleeps)
		unrelated := c.Run(context.Background(), []Request{
			{ID: "b", URL: "http://unrelated-b.test/ok", Kind: classify.KindPage},
			{ID: "c", URL: "http://unrelated-c.test/ok", Kind: classify.KindPage},
		}, Options{PauseMs: 10, GapMs: 25, Retries: 0})
		for i, r := range unrelated {
			if r.Outcome != classify.OutcomeOK {
				t.Fatalf("unrelated[%d] expected ok, got %+v", i, r)
			}
		}
		if total := sumSleeps(sleeps); total >= 500*time.Millisecond {
			t.Fatalf("challenge on challenged.test froze unrelated hosts: total sleep = %v (want < 500ms)", total)
		}
	})
}
