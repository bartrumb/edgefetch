package fleet

import (
	"cmp"
	"slices"
	"strings"
)

// BrowserCapability is announced by nodes that can render a page.
const BrowserCapability = "browser-v1"

// NoBrowserProblem is what a node without a browser reports for a page it had to render. Hubs compare it with what
// nodes of other versions send, so it must not change.
const NoBrowserProblem = "headless Chromium is not available on this node (connect a browser-capable worker node)"

// Node is a connected node with the jobs it holds, running or waiting.
type Node struct {
	Candidate
	Capabilities []string `json:"capabilities,omitempty"`
	MaxJobs      int      `json:"maxJobs,omitempty"`
	Jobs         []Job    `json:"jobs,omitempty"`
}

// Can reports whether the node announced a capability.
func (n Node) Can(capability string) bool { return slices.Contains(n.Capabilities, capability) }

// Shape is job as this node would run it: without a browser no job can turn into a render.
func (n Node) Shape(job Job) Job {
	job.MayRender = job.MayRender && n.Can(BrowserCapability)
	return job
}

// starts reports whether job would start right away, next to the jobs already there.
func (n Node) starts(job Job) bool {
	all := append(slices.Clone(n.Jobs), n.Shape(job))
	return slices.Contains(Admit(nil, all, ClampMaxJobs(n.MaxJobs)), len(all)-1)
}

func (n Node) load() float64 { return float64(len(n.Jobs)) / float64(ClampMaxJobs(n.MaxJobs)) }

// Choice is the node for a job.
type Choice struct {
	Node Node
	// Starts is false when the job has to wait there.
	Starts bool
	// Pin is the site ID that the job's host stays with from now on.
	Pin string
}

// Choose picks one of nodes for job. A host stays with its pinned node, so that a site sees one address, unless the job
// has to wait there and another node is freer; the pin does not move then. Otherwise nodes that can start the job go
// first, then the least loaded for their size, then the address that was used longest ago. It returns false without nodes.
func Choose(job Job, nodes []Node, pinned string) (Choice, bool) {
	if len(nodes) == 0 {
		return Choice{}, false
	}
	open := slices.DeleteFunc(slices.Clone(nodes), func(n Node) bool { return !n.starts(job) })
	starts := len(open) > 0
	if !starts {
		open = nodes
	}
	least := slices.MinFunc(open, func(a, b Node) int { return cmp.Compare(a.load(), b.load()) }).load()

	pin := ""
	if i := slices.IndexFunc(nodes, func(n Node) bool { return strings.TrimSpace(pinned) != "" && n.SiteID == pinned }); i >= 0 {
		if node := nodes[i]; node.starts(job) || !starts && node.load() <= least {
			return Choice{Node: node, Starts: starts, Pin: pinned}, true
		}
		pin = pinned
	}

	var candidates []Candidate
	for _, n := range open {
		if n.load() == least {
			candidates = append(candidates, n.Candidate)
		}
	}
	ordered := OrderCandidates(candidates, nil)
	if len(ordered) == 0 {
		return Choice{}, false
	}
	first := ordered[0]
	i := slices.IndexFunc(open, func(n Node) bool { return strings.EqualFold(strings.TrimSpace(n.SiteID), first) })
	if i < 0 {
		return Choice{}, false
	}
	if pin == "" {
		pin = open[i].SiteID
	}
	return Choice{Node: open[i], Starts: starts, Pin: pin}, true
}
