// Package nodeslots decides which jobs may run at the same time on one node. The node keeps to these rules itself. The
// hubs use them too, so that a job which cannot start yet waits at the hub, where it can still go to another node.
package nodeslots

import (
	"slices"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/weburl"
)

// MaxJobs is the hard cap on jobs one node runs at once, whatever it announces.
const MaxJobs = 4

// Clamp bounds a job capacity to [1, MaxJobs]. A node that announces none gets 1.
func Clamp(n int) int { return min(max(n, 1), MaxJobs) }

// Announced reads the job capacity a node sent, which can be anything. It returns 0 when that is not a positive whole number.
func Announced(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.Trim(raw, "0123456789") != "" || strings.Trim(raw, "0") == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return MaxJobs // more digits than fit
	}
	return Clamp(n)
}

// Request is what counts of one request in a job.
type Request struct {
	URL        string `json:"url"`
	Kind       string `json:"kind"`
	RenderMode string `json:"renderMode"`
	Interacts  bool   `json:"interacts"` // it acts in a browser
	SessionID  string `json:"sessionId"` // of the browser session it continues
}

// Job is what decides whether a job may run next to others on the same node.
type Job struct {
	// Keys are the things only one job at a time may use: each site, each browser session, and on a node the job's own ID.
	Keys []string `json:"keys"`
	// MayRender is set when the job renders in the browser or may turn into a render (renderMode "auto").
	MayRender bool `json:"mayRender"`
}

// JobOf describes a job. canRender is false for a node without a browser, where no job can become a render.
//
// Jobs for one site never overlap on a node. The crawler paces plain fetches per host however many jobs run, but a
// render gives its host token back before the page loads, so a second job could request the site during the render.
// "www." is ignored because the bare domain and www usually redirect to each other.
func JobOf(requests []Request, canRender bool) Job {
	job := Job{Keys: []string{}}
	add := func(key string) {
		if !slices.Contains(job.Keys, key) {
			job.Keys = append(job.Keys, key)
		}
	}
	for _, r := range requests {
		if u, ok := weburl.Parse(r.URL, ""); ok {
			if host := strings.TrimRight(strings.ToLower(u.Hostname()), "."); host != "" {
				add("site:" + strings.TrimPrefix(host, "www."))
			}
		}
		if r.SessionID != "" {
			add("session:" + r.SessionID)
		}
		if canRender && (r.Interacts || r.Kind == "render" || strings.EqualFold(r.RenderMode, "always") || strings.EqualFold(r.RenderMode, "auto")) {
			job.MayRender = true
		}
	}
	return job
}

// CanJoin reports whether the job may start next to running on a node with that many slots: a slot is free, no running
// job uses the same key, and at least one slot stays free of renders when there is more than one.
func (j Job) CanJoin(running []Job, slots int) bool {
	if len(running) >= slots {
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
	return !j.MayRender || slots == 1 || renders < slots-1
}

func (j Job) sharesKey(other Job) bool {
	return slices.ContainsFunc(j.Keys, func(k string) bool { return slices.Contains(other.Keys, k) })
}

// Startable returns the places in waiting of the jobs that may start now, in order. A job never overtakes one that came
// earlier and uses the same site.
func Startable(running, waiting []Job, slots int) []int {
	running = slices.Clone(running)
	start := []int{}
	var left []Job
	for i, job := range waiting {
		if job.CanJoin(running, slots) && !slices.ContainsFunc(left, job.sharesKey) {
			running, start = append(running, job), append(start, i)
		} else {
			left = append(left, job)
		}
	}
	return start
}
