package fleet

import "slices"

// MaxJobsCeiling is the hard cap on jobs one node runs at once. Hubs clamp the announced value to it.
const MaxJobsCeiling = 4

// ClampMaxJobs bounds a job capacity to [1, MaxJobsCeiling]. A node that announces none gets 1.
func ClampMaxJobs(n int) int { return min(max(n, 1), MaxJobsCeiling) }

// Job is what decides whether a job may run next to others on the same node.
type Job struct {
	// Keys are the things only one job at a time may use: each site, each browser session, and the job's own ID.
	Keys []string `json:"keys"`
	// MayRender is set when the job renders in the browser or may turn into a render (renderMode "auto").
	MayRender bool `json:"mayRender"`
}

// CanJoin reports whether the job may start next to running on a node with maxJobs slots: a slot is free, no running
// job uses the same key, and at least one slot stays free of renders when there is more than one.
func (j Job) CanJoin(running []Job, maxJobs int) bool {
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

func (j Job) sharesKey(other Job) bool {
	return slices.ContainsFunc(j.Keys, func(k string) bool { return slices.Contains(other.Keys, k) })
}

// Admit returns the places in waiting of the jobs that may start now, in order. A job never overtakes one that uses the
// same site or session.
func Admit(running, waiting []Job, maxJobs int) []int {
	running = slices.Clone(running)
	start := []int{}
	var left []Job
	for i, job := range waiting {
		if job.CanJoin(running, maxJobs) && !slices.ContainsFunc(left, job.sharesKey) {
			running = append(running, job)
			start = append(start, i)
		} else {
			left = append(left, job)
		}
	}
	return start
}
