package hub

import (
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func jobFor(url, renderMode string) agent.JobShape {
	return agent.ShapeOf(crawl.FetchCall{Requests: []crawl.Request{{URL: url, RenderMode: renderMode}}}, true)
}

func TestPickAgentFillsNodeSlots(t *testing.T) {
	s := NewServer(Config{})
	defer s.Close()
	pick := func(url, mode string) (string, func()) {
		t.Helper()
		job := jobFor(url, mode)
		sess, slot := s.pickAgent(job, hostOfURL(url), "", mode == "always", map[string]bool{})
		if sess == nil {
			return "", func() {}
		}
		return sess.siteID, func() { sess.release(slot) }
	}
	set := func(nodes ...*agentSession) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.agents, s.affinities = map[string]*agentSession{}, map[string]affinityEntry{}
		for i, n := range nodes {
			n.connectedAt = time.UnixMilli(int64(1000 + i))
			n.publicIP = "198.51.100." + string(rune('1'+i))
			s.agents[n.siteID] = n
		}
	}

	// A node that announces nothing runs one job at a time.
	set(&agentSession{siteID: "old"})
	first, release := pick("https://a.test/", "")
	if second, _ := pick("https://b.test/", ""); first != "old" || second != "" {
		t.Fatalf("an old node must get exactly one job, got %q then %q", first, second)
	}
	release()
	release() // a second release must not free a slot twice
	if again, _ := pick("https://b.test/", ""); again != "old" {
		t.Fatal("the released slot was not reused")
	}

	// Three slots: one job per site, two renders, and a free slot for a plain job.
	set(&agentSession{siteID: "fat", maxJobs: 3, capabilities: []string{"browser-v1"}})
	for _, step := range []struct {
		url, mode string
		want      string
	}{
		{"https://a.test/", "always", "fat"},
		{"https://www.a.test/2", "", ""},
		{"https://b.test/", "auto", "fat"},
		{"https://c.test/", "always", ""},
		{"https://d.test/", "", "fat"},
		{"https://e.test/", "", ""},
	} {
		if got, _ := pick(step.url, step.mode); got != step.want {
			t.Fatalf("%s (%q) went to %q, want %q", step.url, step.mode, got, step.want)
		}
	}

	// Jobs go to the node with the most free capacity. One job fills half of "two" and a quarter of "four".
	set(&agentSession{siteID: "two", maxJobs: 2}, &agentSession{siteID: "four", maxJobs: 4})
	counts := map[string]int{}
	for _, u := range []string{"https://a.test/", "https://b.test/", "https://c.test/"} {
		got, _ := pick(u, "")
		counts[got]++
	}
	if counts["two"] != 1 || counts["four"] != 2 {
		t.Fatalf("jobs per node = %v, want two:1 four:2", counts)
	}
}

func TestAnnouncedMaxJobsIsClamped(t *testing.T) {
	for raw, want := range map[string]int{
		"": 1, "0": 1, "-3": 1, "abc": 1, "1.5": 1, "1": 1, " 3 ": 3, "4": 4, "5": 4, "999999999999999999999999": 4,
	} {
		if got := parseMaxJobs(raw); got != want {
			t.Errorf("parseMaxJobs(%q) = %d, want %d", raw, got, want)
		}
	}
}
