package nodecall

import (
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/fleet"
)

// Round is the state before the unanswered requests of a call are sent.
type Round struct {
	Requests []Request `json:"requests"`
	// Pending are the places in Requests that still need an answer.
	Pending []int `json:"pending"`
	// Nodes are the connected nodes that can take the call.
	Nodes []fleet.Node `json:"nodes"`
	// Tried holds, for each request, the nodes and addresses (AddressKey) that must not get it again.
	Tried [][]string `json:"tried"`
	// Cooling holds, for each host, the nodes and addresses it wants to hear less from.
	Cooling map[string][]string `json:"cooling"`
	// Pins holds the node each host stays with.
	Pins map[string]string `json:"pins"`
	// OnlySite is the node the caller asked for. It is used even when the host wants to hear less from it.
	OnlySite string `json:"onlySite"`
	// NeedsBrowser filters candidate nodes to those advertising fleet.BrowserCapability.
	NeedsBrowser bool `json:"needsBrowser,omitempty"`
	// Policy says what the nodes may upload.
	Policy    *UploadPolicy `json:"policy"`
	Now       int64         `json:"now"`
	LastStamp int64         `json:"lastStamp"`
}

// Batch is what one node gets in one round.
type Batch struct {
	SiteID   string    `json:"siteId"`
	Requests []int     `json:"requests"`
	Hosts    []string  `json:"hosts"`
	Job      fleet.Job `json:"job"`
	// Policy is what this node may upload.
	Policy *UploadPolicy `json:"policy,omitempty"`
}

// Assignment says which node gets which request. A request that no node may take is in no batch.
type Assignment struct {
	Batches []Batch `json:"batches"`
	// Pins are the hosts' nodes for the next PinMs.
	Pins  map[string]string `json:"pins"`
	PinMs int64             `json:"pinMs"`
	// EligibleNodes is how many connected nodes satisfied OnlySite and NeedsBrowser.
	EligibleNodes int `json:"eligibleNodes"`
}

// AddressKey is how a node's public address is named next to site IDs.
func AddressKey(ip string) string { return "ip:" + ip }

// CanonicalStickyHost normalizes a host for sticky node pinning so apex and www. share one node
// while preserving two-label hosts such as www.com.
func CanonicalStickyHost(host string) string {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if bare, ok := strings.CutPrefix(h, "www."); ok && strings.Contains(bare, ".") {
		return bare
	}
	return h
}

// Assign splits the pending requests over the nodes. Requests for one host go to one node while that may take them.
func Assign(round Round) Assignment {
	out := Assignment{Batches: []Batch{}, Pins: map[string]string{}, PinMs: PinTTL.Milliseconds()}
	nodeOf := map[string]string{} // per canonical host
	wantSite := strings.ToLower(strings.TrimSpace(round.OnlySite))
	nodes := make([]fleet.Node, 0, len(round.Nodes))
	for _, n := range round.Nodes {
		if wantSite != "" && strings.ToLower(strings.TrimSpace(n.SiteID)) != wantSite {
			continue
		}
		if round.NeedsBrowser && !n.Can(fleet.BrowserCapability) {
			continue
		}
		nodes = append(nodes, n)
	}
	out.EligibleNodes = len(nodes)
	stamp := round.LastStamp
	for _, n := range nodes {
		stamp = max(stamp, n.LastJobAt)
	}
	stamp = fleet.NextJobStamp(round.Now, stamp, 0)

	pending := slices.Clone(round.Pending)
	slices.Sort(pending)
	for _, place := range pending {
		if place < 0 || place >= len(round.Requests) {
			continue
		}
		request := round.Requests[place]
		able := round.able(place, nodes)
		if len(able) == 0 {
			continue
		}
		stickyHost := CanonicalStickyHost(request.Host)
		chosen := nodeOf[stickyHost]
		if stickyHost == "" || chosen == "" || !slices.ContainsFunc(able, func(n fleet.Node) bool { return n.SiteID == chosen }) {
			pinned := round.Pins[stickyHost]
			if pinned == "" && stickyHost != request.Host {
				pinned = round.Pins[request.Host]
			}
			if round.OnlySite != "" {
				pinned = ""
			}
			choice, ok := fleet.Choose(Shape([]Request{request}), able, pinned)
			if !ok {
				continue
			}
			chosen = choice.Node.SiteID
			// A node chosen in this round counts as just used.
			stamp++
			for i := range nodes {
				if nodes[i].SiteID == chosen {
					nodes[i].LastJobAt = stamp
				}
			}
			if stickyHost != "" {
				nodeOf[stickyHost] = chosen
				if round.OnlySite == "" {
					out.Pins[stickyHost] = choice.Pin
				}
			}
		}
		i := slices.IndexFunc(out.Batches, func(b Batch) bool { return b.SiteID == chosen })
		if i < 0 {
			i = len(out.Batches)
			out.Batches = append(out.Batches, Batch{SiteID: chosen, Hosts: []string{}})
		}
		batch := &out.Batches[i]
		batch.Requests = append(batch.Requests, place)
		if request.Host != "" && !slices.Contains(batch.Hosts, request.Host) {
			batch.Hosts = append(batch.Hosts, request.Host)
		}
	}

	for i := range out.Batches {
		batch := &out.Batches[i]
		requests := make([]Request, len(batch.Requests))
		for j, place := range batch.Requests {
			requests[j] = round.Requests[place]
		}
		idx := slices.IndexFunc(nodes, func(n fleet.Node) bool { return n.SiteID == batch.SiteID })
		if idx < 0 {
			continue
		}
		node := nodes[idx]
		batch.Job, batch.Policy = node.Shape(Shape(requests)), round.Policy.For(node)
	}
	return out
}

// able returns the nodes that may take a request. Of those, nodes with a tool the request may need go first.
func (round Round) able(place int, nodes []fleet.Node) []fleet.Node {
	request := round.Requests[place]
	in := func(list []string, n fleet.Node) bool {
		return slices.Contains(list, n.SiteID) || n.PublicIP != "" && slices.Contains(list, AddressKey(n.PublicIP))
	}
	var tried []string
	if place >= 0 && place < len(round.Tried) {
		tried = round.Tried[place]
	}
	var able []fleet.Node
	for _, n := range nodes {
		if !in(tried, n) && (round.OnlySite != "" || !in(round.Cooling[request.Host], n)) {
			able = append(able, n)
		}
	}
	if request.MayRender {
		able = preferring(able, fleet.BrowserCapability)
	}
	if request.PDF {
		able = preferring(able, "pdf-v1")
	}
	if request.SiteDoc {
		// A node without it cannot finish a feed over the byte cap.
		able = preferring(able, "site-doc-v1")
	}
	return able
}

// preferring returns the nodes with one of the capabilities, or all of them when none has any.
func preferring(nodes []fleet.Node, capabilities ...string) []fleet.Node {
	var with []fleet.Node
	for _, n := range nodes {
		if slices.ContainsFunc(capabilities, n.Can) {
			with = append(with, n)
		}
	}
	if len(with) == 0 {
		return nodes
	}
	return with
}
