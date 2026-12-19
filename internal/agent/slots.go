package agent

import (
	"runtime/debug"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/nodeslots"
)

// Parallel jobs on one node. The node announces how many dispatched jobs it runs at once (X-Agent-Max-Jobs and
// agent_hello maxJobs). Package nodeslots decides which jobs may overlap, here and at both hubs.

const (
	// MaxJobsCeiling is the hard cap on jobs one node runs at once. Hubs clamp the announced value to it.
	MaxJobsCeiling = nodeslots.MaxJobs
	// defaultMaxJobs applies when the Go heap limit leaves room for that many jobs.
	defaultMaxJobs = 3
	// jobMemoryBudget is the Go heap one job is designed to fit in (see crawl.DefaultMaxTotalBytes).
	jobMemoryBudget = 128 << 20
)

// ClampMaxJobs bounds a job capacity to [1, MaxJobsCeiling]. A node that announces none gets 1.
func ClampMaxJobs(n int) int { return nodeslots.Clamp(n) }

// maxJobs is the configured capacity, or one job per 128 MiB of GOMEMLIMIT (at most 3) when none is configured.
func (c Config) maxJobs() int {
	if c.MaxJobs > 0 {
		return ClampMaxJobs(c.MaxJobs)
	}
	return defaultMaxJobsFor(debug.SetMemoryLimit(-1))
}

func defaultMaxJobsFor(memoryLimit int64) int {
	return int(min(max(memoryLimit/jobMemoryBudget, 1), defaultMaxJobs))
}

// JobShape is what decides whether a job may run next to others on the same node.
type JobShape = nodeslots.Job

// ShapeOf describes call. canRender is false for a node without a browser, where no job can become a render.
func ShapeOf(call crawl.FetchCall, canRender bool) JobShape {
	requests := make([]nodeslots.Request, len(call.Requests))
	for i, r := range call.Requests {
		requests[i] = nodeslots.Request{URL: r.URL, Kind: string(r.Kind), RenderMode: r.RenderMode, Interacts: r.Interact != nil}
		if r.Interact != nil {
			requests[i].SessionID = r.Interact.SessionID
		}
	}
	return nodeslots.JobOf(requests, canRender)
}
