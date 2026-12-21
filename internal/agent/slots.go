package agent

import (
	"runtime/debug"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/fleet"
	"github.com/bartrumb/edgefetch/v2/internal/nodecall"
)

// Parallel jobs on one node. The node announces how many dispatched jobs it runs at once (X-Agent-Max-Jobs and
// agent_hello maxJobs). fleet.Job.CanJoin decides which jobs may overlap, for the node and for both hubs: a hub keeps a
// job that cannot start yet in its own queue, where the job can still go to another node.

const (
	// defaultMaxJobs applies when the Go heap limit leaves room for that many jobs.
	defaultMaxJobs = 3
	// jobMemoryBudget is the Go heap one job is designed to fit in (see crawl.DefaultMaxTotalBytes).
	jobMemoryBudget = 128 << 20
)

// maxJobs is the configured capacity, or one job per 128 MiB of GOMEMLIMIT (at most 3) when none is configured.
func (c Config) maxJobs() int {
	if c.MaxJobs > 0 {
		return fleet.ClampMaxJobs(c.MaxJobs)
	}
	return defaultMaxJobsFor(debug.SetMemoryLimit(-1))
}

func defaultMaxJobsFor(memoryLimit int64) int {
	return int(min(max(memoryLimit/jobMemoryBudget, 1), defaultMaxJobs))
}

// JobShape is what decides whether a job may run next to others on the same node.
type JobShape = fleet.Job

// ShapeOf describes call. canRender is false for a node without a browser, where no job can become a render.
func ShapeOf(call crawl.FetchCall, canRender bool) JobShape {
	shape := nodecall.Shape(RequestsOf(call))
	shape.MayRender = shape.MayRender && canRender
	return shape
}

// RequestsOf describes the requests of call for the rules in nodecall.
func RequestsOf(call crawl.FetchCall) []nodecall.Request {
	requests := make([]nodecall.Request, len(call.Requests))
	for i, r := range call.Requests {
		session := ""
		if r.Interact != nil {
			session = r.Interact.SessionID
		}
		requests[i] = nodecall.NewRequest(r.ID, r.URL, string(r.Kind), r.RenderMode, r.Interact != nil, session)
		requests[i].SiteDoc = r.SiteDoc != nil
	}
	return requests
}
