package crawl

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

// A node can run several jobs in one Crawler. Their requests to one host must keep the pacing a single job has:
// never two at once, and never sooner than Crawl-delay, the pause, or Retry-After allows.
func TestConcurrentJobsShareHostPacing(t *testing.T) {
	const jobs = 4
	for _, tc := range []struct {
		name, robots string
		first429     bool
		pauseMs      int
		minGap       time.Duration
	}{
		{"pause", "User-agent: *\nAllow: /\n", false, 2000, 2 * time.Second},
		{"crawl-delay", "User-agent: *\nCrawl-delay: 5\n", false, 1000, 5 * time.Second},
		{"retry-after", "User-agent: *\nAllow: /\n", true, 1000, 20 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			clock := time.Unix(1_700_000_000, 0)
			var starts []time.Time
			inFlight, peak := 0, 0
			c, _ := newTestCrawler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/robots.txt" {
					_, _ = w.Write([]byte(tc.robots))
					return
				}
				mu.Lock()
				starts = append(starts, clock)
				inFlight++
				peak = max(peak, inFlight)
				first := len(starts) == 1
				mu.Unlock()
				time.Sleep(2 * time.Millisecond) // gives an overlapping request the chance to show up
				mu.Lock()
				inFlight--
				mu.Unlock()
				if first && tc.first429 {
					w.Header().Set("Retry-After", strconv.Itoa(int(tc.minGap/time.Second)))
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("ok"))
			}))
			c.Now = func() time.Time {
				mu.Lock()
				defer mu.Unlock()
				return clock
			}
			c.Sleep = func(_ context.Context, d time.Duration) error {
				mu.Lock()
				defer mu.Unlock()
				clock = clock.Add(d)
				return nil
			}

			var wg sync.WaitGroup
			for i := range jobs {
				wg.Add(1)
				go func() {
					defer wg.Done()
					c.Run(context.Background(), []Request{
						{ID: "1", URL: "http://shared.test/" + strconv.Itoa(i), Kind: classify.KindPage},
					}, Options{PauseMs: tc.pauseMs})
				}()
			}
			wg.Wait()

			if peak != 1 {
				t.Fatalf("%d requests to one host overlapped", peak)
			}
			if !tc.first429 && len(starts) != jobs {
				t.Fatalf("origin saw %d requests, want %d", len(starts), jobs)
			}
			for i := 1; i < len(starts); i++ {
				if gap := starts[i].Sub(starts[i-1]); gap < tc.minGap && (i == 1 || !tc.first429) {
					t.Fatalf("request %d started %v after the one before it, want at least %v", i+1, gap, tc.minGap)
				}
			}
		})
	}
}
