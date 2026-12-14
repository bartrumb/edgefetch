package agent

import (
	"net/url"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

// Parallel jobs on one node. The node announces how many dispatched jobs it runs at once (X-Agent-Max-Jobs and
// agent_hello maxJobs). JobShape.CanJoin decides which jobs may overlap. The node's dispatchQueue and the Go hub
// (internal/hub) call it directly, and the Cloudflare hub mirrors it (hub/src/agent-hub.ts, canJoinNode), so a hub
// keeps a job that cannot start yet in its own queue, where the job can still go to another node.

const (
	// MaxJobsCeiling is the hard cap on jobs one node runs at once. Hubs clamp the announced value to it.
	MaxJobsCeiling = 4
	// defaultMaxJobs applies when the Go heap limit leaves room for that many jobs.
	defaultMaxJobs = 3
	// jobMemoryBudget is the Go heap one job is designed to fit in (see crawl.DefaultMaxTotalBytes).
	jobMemoryBudget = 128 << 20
)

// ClampMaxJobs bounds a job capacity to [1, MaxJobsCeiling]. A node that announces none gets 1.
func ClampMaxJobs(n int) int {
	return min(max(n, 1), MaxJobsCeiling)
}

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
type JobShape struct {
	// Keys are the things only one job at a time may use: each site, each browser session, and the job's own ID.
	Keys []string
	// MayRender is set when the job renders in the browser or may turn into a render (renderMode "auto").
	MayRender bool
}

// ShapeOf describes call. canRender is false for a node without a browser, where no job can become a render.
//
// Jobs for one site never overlap on a node. The crawler paces plain fetches per host however many jobs run, but a
// render gives its host token back before the page loads, so a second job could request the site during the render.
// "www." is ignored because the bare domain and www usually redirect to each other.
func ShapeOf(call crawl.FetchCall, canRender bool) JobShape {
	var shape JobShape
	add := func(key string) {
		if !slices.Contains(shape.Keys, key) {
			shape.Keys = append(shape.Keys, key)
		}
	}
	for _, r := range call.Requests {
		if u, err := url.Parse(r.URL); err == nil && u.Hostname() != "" {
			add("site:" + strings.TrimPrefix(politeness.CanonicalHost(u.Hostname()), "www."))
		}
		if r.Interact != nil && r.Interact.SessionID != "" {
			add("session:" + r.Interact.SessionID)
		}
		if canRender && (r.Kind == classify.KindRender || r.Interact != nil ||
			strings.EqualFold(r.RenderMode, "always") || strings.EqualFold(r.RenderMode, "auto")) {
			shape.MayRender = true
		}
	}
	return shape
}

// CanJoin reports whether the job may start next to running on a node with maxJobs slots: a slot is free, no running
// job uses the same key, and at least one slot stays free of renders when there is more than one.
func (j JobShape) CanJoin(running []JobShape, maxJobs int) bool {
	if len(running) >= maxJobs {
		return false
	}
	renders := 0
	for _, r := range running {
		if r.sharesKey(j) {
			return false
		}
		if r.MayRender {
			renders++
		}
	}
	return !j.MayRender || maxJobs == 1 || renders < maxJobs-1
}

func (j JobShape) sharesKey(other JobShape) bool {
	return slices.ContainsFunc(j.Keys, func(k string) bool { return slices.Contains(other.Keys, k) })
}
