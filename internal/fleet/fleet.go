// Package fleet implements pure, deterministic worker-node selection, per-site
// telemetry folding, monotonic job timestamps, and multi-shard rotation shared
// between the self-hosted Go Hub (internal/hub) and the Cloudflare Worker
// Durable Object coordinator (via cmd/edgefetch-wasm).
package fleet

import (
	"net/netip"
	"sort"
	"strings"
)

// Candidate describes one connected remote worker node eligible for dispatch.
type Candidate struct {
	SiteID      string `json:"siteId"`
	PublicIP    string `json:"publicIp,omitempty"`
	LastJobAt   int64  `json:"lastJobAt"`
	ConnectedAt int64  `json:"connectedAt"`
}

// Stats holds cumulative per-site job counters and the last-job timestamp (epoch ms).
type Stats struct {
	SiteID    string `json:"siteId,omitempty"`
	LastJobAt int64  `json:"lastJobAt"`
	JobsOK    int64  `json:"jobsOk"`
	JobsErr   int64  `json:"jobsErr"`
}

// PlanRequest bundles all inputs for the single `fleet_plan` WASM op.
type PlanRequest struct {
	Candidates []Candidate        `json:"candidates,omitempty"`
	Busy       []string           `json:"busy,omitempty"`
	Stats      map[string][]Stats `json:"stats,omitempty"`
	StatsList  []Stats            `json:"statsList,omitempty"`
	Now        int64              `json:"now,omitempty"`
	LastStamp  int64              `json:"lastStamp,omitempty"`
	Floor      int64              `json:"floor,omitempty"`
	ShardHint  string             `json:"shardHint,omitempty"`
	ShardSeq   uint64             `json:"shardSeq,omitempty"`
	Shards     []string           `json:"shards,omitempty"`
}

// PlanResponse returns the full fleet decision in one call.
type PlanResponse struct {
	Order       []string         `json:"order,omitempty"`
	MergedStats map[string]Stats `json:"mergedStats,omitempty"`
	FoldedStats *Stats           `json:"foldedStats,omitempty"`
	NextStamp   int64            `json:"nextStamp,omitempty"`
	ShardOrder  []string         `json:"shardOrder,omitempty"`
}

func isLoopbackOrUnspecifiedIP(rawIP string) bool {
	addr, err := netip.ParseAddr(rawIP)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return addr.IsLoopback() || addr.IsUnspecified()
}

// IsRoutablePublicIP reports whether rawIP is a valid non-loopback, non-private,
// non-link-local IP address suitable for WAN egress grouping.
func IsRoutablePublicIP(rawIP string) bool {
	trimmed := strings.TrimSpace(rawIP)
	if trimmed == "" {
		return false
	}
	addr, err := netip.ParseAddr(trimmed)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return !addr.IsLoopback() && !addr.IsPrivate() && !addr.IsUnspecified() && !addr.IsLinkLocalUnicast() && !addr.IsLinkLocalMulticast() && !addr.IsMulticast()
}

// MergeStats returns the component-wise maximum of two Stats records (clamped >= 0).
func MergeStats(a, b Stats) Stats {
	site := strings.ToLower(strings.TrimSpace(a.SiteID))
	if site == "" {
		site = strings.ToLower(strings.TrimSpace(b.SiteID))
	}
	return Stats{
		SiteID:    site,
		LastJobAt: max(int64(0), a.LastJobAt, b.LastJobAt),
		JobsOK:    max(int64(0), a.JobsOK, b.JobsOK),
		JobsErr:   max(int64(0), a.JobsErr, b.JobsErr),
	}
}

// FoldStats folds zero or more Stats records using MergeStats.
func FoldStats(list ...Stats) Stats {
	var acc Stats
	for _, s := range list {
		acc = MergeStats(acc, s)
	}
	return acc
}

// NextJobStamp returns a strictly increasing job timestamp >= now, >= last+1, and >= floor.
func NextJobStamp(now, last, floor int64) int64 {
	return max(now, last+1, floor)
}

func fnv1a32(s string) uint32 {
	var h uint32 = 0x811c9dc5
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 0x01000193
	}
	return h
}

// ShardOrder deterministically rotates shards using FNV-1a(lower(trim(hint))).
// When hint is empty or len(shards) <= 1, a copy of shards in original order is returned.
func ShardOrder(hint string, shards []string) []string {
	return shardOrderWithSeq(hint, 0, false, shards)
}

func shardOrderWithSeq(hint string, seq uint64, useSeq bool, shards []string) []string {
	if len(shards) == 0 {
		return nil
	}
	out := make([]string, len(shards))
	if len(shards) == 1 {
		out[0] = shards[0]
		return out
	}
	cleanHint := strings.ToLower(strings.TrimSpace(hint))
	offset := 0
	if cleanHint != "" {
		offset = int(fnv1a32(cleanHint) % uint32(len(shards)))
	} else if useSeq {
		offset = int(seq % uint64(len(shards)))
	}
	if offset == 0 {
		copy(out, shards)
		return out
	}
	n := copy(out, shards[offset:])
	copy(out[n:], shards[:offset])
	return out
}

type ipGroup struct {
	key         string
	lastUsed    int64
	connectedAt int64
	members     []Candidate
}

func orderPartition(subset []Candidate) []string {
	if len(subset) == 0 {
		return nil
	}
	if len(subset) == 1 {
		return []string{subset[0].SiteID}
	}
	groups := make(map[string]*ipGroup, len(subset))
	for _, c := range subset {
		ip := strings.ToLower(strings.TrimSpace(c.PublicIP))
		key := "site:" + c.SiteID
		if ip != "" && !isLoopbackOrUnspecifiedIP(ip) {
			key = "ip:" + ip
		}
		g := groups[key]
		if g == nil {
			g = &ipGroup{
				key:         key,
				lastUsed:    c.LastJobAt,
				connectedAt: c.ConnectedAt,
			}
			groups[key] = g
		} else {
			if c.LastJobAt > g.lastUsed {
				g.lastUsed = c.LastJobAt
			}
			if c.ConnectedAt < g.connectedAt {
				g.connectedAt = c.ConnectedAt
			}
		}
		g.members = append(g.members, c)
	}

	ordered := make([]*ipGroup, 0, len(groups))
	for _, g := range groups {
		sort.Slice(g.members, func(i, j int) bool {
			if g.members[i].LastJobAt != g.members[j].LastJobAt {
				return g.members[i].LastJobAt < g.members[j].LastJobAt
			}
			if g.members[i].ConnectedAt != g.members[j].ConnectedAt {
				return g.members[i].ConnectedAt < g.members[j].ConnectedAt
			}
			return g.members[i].SiteID < g.members[j].SiteID
		})
		ordered = append(ordered, g)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].lastUsed != ordered[j].lastUsed {
			return ordered[i].lastUsed < ordered[j].lastUsed
		}
		if ordered[i].connectedAt != ordered[j].connectedAt {
			return ordered[i].connectedAt < ordered[j].connectedAt
		}
		return ordered[i].key < ordered[j].key
	})

	maxLen := 0
	for _, g := range ordered {
		if len(g.members) > maxLen {
			maxLen = len(g.members)
		}
	}
	res := make([]string, 0, len(subset))
	for depth := 0; depth < maxLen; depth++ {
		for _, g := range ordered {
			if depth < len(g.members) {
				res = append(res, g.members[depth].SiteID)
			}
		}
	}
	return res
}

// OrderCandidates splits cands into idle vs busy (using case-insensitive site IDs),
// groups each partition by publicIp (falling back to siteId), orders groups by
// Least-Recently-Used (then earliest connectedAt, then group key), orders members
// within each group by LRU (then earliest connectedAt, then siteId), and interleaves
// members across distinct IP groups.
func OrderCandidates(cands []Candidate, busy map[string]bool) []string {
	if len(cands) == 0 {
		return nil
	}
	var idle, busyList []Candidate
	seen := make(map[string]bool, len(cands))
	for _, raw := range cands {
		id := strings.ToLower(strings.TrimSpace(raw.SiteID))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		norm := Candidate{
			SiteID:      id,
			PublicIP:    strings.ToLower(strings.TrimSpace(raw.PublicIP)),
			LastJobAt:   max(int64(0), raw.LastJobAt),
			ConnectedAt: raw.ConnectedAt,
		}
		if busy[id] || busy[raw.SiteID] {
			busyList = append(busyList, norm)
		} else {
			idle = append(idle, norm)
		}
	}
	out := make([]string, 0, len(idle)+len(busyList))
	out = append(out, orderPartition(idle)...)
	out = append(out, orderPartition(busyList)...)
	return out
}

// Plan evaluates candidate dispatch order, per-site stats folding, monotonic stamp
// advancement, and shard rotation in one call.
func Plan(req PlanRequest) PlanResponse {
	var resp PlanResponse
	maxSeenStamp := req.LastStamp

	if len(req.Stats) > 0 {
		resp.MergedStats = make(map[string]Stats, len(req.Stats))
		for rawSite, list := range req.Stats {
			site := strings.ToLower(strings.TrimSpace(rawSite))
			if site == "" {
				continue
			}
			folded := FoldStats(list...)
			folded.SiteID = site
			if folded.LastJobAt > maxSeenStamp {
				maxSeenStamp = folded.LastJobAt
			}
			resp.MergedStats[site] = folded
		}
	}

	if len(req.StatsList) > 0 {
		f := FoldStats(req.StatsList...)
		if f.LastJobAt > maxSeenStamp {
			maxSeenStamp = f.LastJobAt
		}
		resp.FoldedStats = &f
	}

	if len(req.Candidates) > 0 {
		busyMap := make(map[string]bool, len(req.Busy))
		for _, b := range req.Busy {
			id := strings.ToLower(strings.TrimSpace(b))
			if id != "" {
				busyMap[id] = true
			}
		}
		adjusted := make([]Candidate, len(req.Candidates))
		for i, c := range req.Candidates {
			id := strings.ToLower(strings.TrimSpace(c.SiteID))
			lj := c.LastJobAt
			if merged, ok := resp.MergedStats[id]; ok && merged.LastJobAt > lj {
				lj = merged.LastJobAt
			}
			if lj > maxSeenStamp {
				maxSeenStamp = lj
			}
			adjusted[i] = Candidate{
				SiteID:      id,
				PublicIP:    c.PublicIP,
				LastJobAt:   lj,
				ConnectedAt: c.ConnectedAt,
			}
		}
		resp.Order = OrderCandidates(adjusted, busyMap)
	}

	if req.Now > 0 || req.LastStamp > 0 || req.Floor > 0 {
		resp.NextStamp = NextJobStamp(req.Now, maxSeenStamp, req.Floor)
	}

	if len(req.Shards) > 0 {
		resp.ShardOrder = shardOrderWithSeq(req.ShardHint, req.ShardSeq, req.ShardHint == "", req.Shards)
	}

	return resp
}
