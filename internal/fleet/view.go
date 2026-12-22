package fleet

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"slices"
	"sort"
	"strings"
)

func ipGroupKey(siteID, rawIP string) string {
	ip := strings.ToLower(strings.TrimSpace(rawIP))
	if ip != "" && !isLoopbackOrUnspecifiedIP(ip) {
		return "ip:" + ip
	}
	return "site:" + strings.ToLower(strings.TrimSpace(siteID))
}

// ViewNode identifies one connected node for fleet view sorting and public IP counting.
type ViewNode struct {
	SiteID   string `json:"siteId"`
	PublicIP string `json:"publicIp,omitempty"`
}

// DistinctPublicIPs counts distinct egress IP groups across nodes.
// Nodes without a public IP, or with loopback/unspecified addresses, fall back to their own site key.
func DistinctPublicIPs(nodes []ViewNode) int {
	seen := make(map[string]struct{}, len(nodes))
	for _, n := range nodes {
		seen[ipGroupKey(n.SiteID, n.PublicIP)] = struct{}{}
	}
	return len(seen)
}

// ViewOrder returns the indices of nodes sorted by SiteID (ASCII lexicographic)
// alongside the distinct public IP group count.
func ViewOrder(nodes []ViewNode) ([]int, int) {
	order := make([]int, len(nodes))
	for i := range nodes {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		return nodes[order[i]].SiteID < nodes[order[j]].SiteID
	})
	return order, DistinctPublicIPs(nodes)
}

// ExtractPrimaryHost returns the lower-case host of rawURL without trailing FQDN dots, or "".
func ExtractPrimaryHost(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" {
		return ""
	}
	host := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	return host
}

// ExtractDistinctHostsFromBody parses a JSON fetch body (`{"requests":[{"url":...}]}`)
// and returns the distinct primary hosts in sorted order.
func ExtractDistinctHostsFromBody(rawBody string) []string {
	var parsed struct {
		Requests []struct {
			URL any `json:"url"`
		} `json:"requests"`
	}
	if json.Unmarshal([]byte(rawBody), &parsed) != nil || len(parsed.Requests) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(parsed.Requests))
	hosts := make([]string, 0, len(parsed.Requests))
	for _, r := range parsed.Requests {
		raw, ok := r.URL.(string)
		if !ok {
			continue
		}
		h := ExtractPrimaryHost(raw)
		if h == "" {
			continue
		}
		if _, dup := seen[h]; !dup {
			seen[h] = struct{}{}
			hosts = append(hosts, h)
		}
	}
	sort.Strings(hosts)
	return hosts
}

// RelayFilter selects connected nodes eligible to answer a relayed API request.
type RelayFilter struct {
	NeedsBrowser bool   `json:"needsBrowser,omitempty"`
	Site         string `json:"site,omitempty"`
}

func filterRelayCandidates(cands []Candidate, f *RelayFilter) []Candidate {
	if f == nil {
		return cands
	}
	wantSite := strings.ToLower(strings.TrimSpace(f.Site))
	out := make([]Candidate, 0, len(cands))
	for _, c := range cands {
		if c.Replaced {
			continue
		}
		if !(Hello{Version: c.Version}).Clean().Relay {
			continue
		}
		if f.NeedsBrowser && !slices.Contains(c.Capabilities, BrowserCapability) {
			continue
		}
		if wantSite != "" && strings.ToLower(strings.TrimSpace(c.SiteID)) != wantSite {
			continue
		}
		out = append(out, c)
	}
	return out
}

// RelayReplyEnvelope is the JSON error envelope returned when a relay fails before reaching a node.
type RelayReplyEnvelope struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	BodyB64 string            `json:"bodyB64"`
}

// RelayErrorReply builds a base64-encoded JSON error reply envelope for relay timeouts and transport failures.
func RelayErrorReply(status int, code string) RelayReplyEnvelope {
	body, _ := json.Marshal(struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}{OK: false, Error: code})
	return RelayReplyEnvelope{
		Status:  status,
		Headers: map[string]string{"content-type": "application/json"},
		BodyB64: base64.StdEncoding.EncodeToString(body),
	}
}

// RelayDisposition decides whether relayToNode should retry another node or return, and what job counter to record.
type RelayDisposition struct {
	Action string `json:"action"` // "retry" or "return"
	Record string `json:"record"` // "", "ok", or "err"
}

func relayReplyErrorCode(bodyB64 string) string {
	if bodyB64 == "" || len(bodyB64) > 4096 {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(bodyB64)
	if err != nil {
		return ""
	}
	var parsed struct {
		Error any `json:"error"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return ""
	}
	code, _ := parsed.Error.(string)
	return code
}

// JudgeRelayAttempt evaluates one relay attempt's reply against remaining candidates.
func JudgeRelayAttempt(status int, bodyB64 string, hasMore bool) RelayDisposition {
	errCode := relayReplyErrorCode(bodyB64)
	if status == 503 && errCode == "relay_node_busy" && hasMore {
		return RelayDisposition{Action: "retry", Record: ""}
	}
	if errCode == "relay_node_unreachable" || errCode == "relay_timeout" {
		if errCode == "relay_node_unreachable" && hasMore {
			return RelayDisposition{Action: "retry", Record: "err"}
		}
		return RelayDisposition{Action: "return", Record: "err"}
	}
	return RelayDisposition{Action: "return", Record: "ok"}
}

// ShardAgentSummary is the slice of agent metadata needed to merge multi-shard fleet lists.
type ShardAgentSummary struct {
	SiteID      string `json:"siteId"`
	PublicIP    string `json:"publicIp,omitempty"`
	ConnectedAt int64  `json:"connectedAt"`
	LastJobAt   int64  `json:"lastJobAt"`
	JobsOK      int64  `json:"jobsOk"`
	JobsErr     int64  `json:"jobsErr"`
}

// ShardFleetPart is one shard's fleet snapshot.
type ShardFleetPart struct {
	TrackerListVersion *string             `json:"trackerListVersion"`
	Agents             []ShardAgentSummary `json:"agents"`
}

// AffinityPin represents a temporary per-host cooldown or sticky assignment.
type AffinityPin struct {
	Host      string `json:"host"`
	SiteID    string `json:"siteId"`
	ExpiresAt int64  `json:"expiresAt"`
}

// MergedShardPick identifies which shard/agent entry won for a site along with folded stats.
type MergedShardPick struct {
	PartIndex  int   `json:"partIndex"`
	AgentIndex int   `json:"agentIndex"`
	LastJobAt  int64 `json:"lastJobAt"`
	JobsOK     int64 `json:"jobsOk"`
	JobsErr    int64 `json:"jobsErr"`
}

// MergedShardRequest bundles multi-shard fleet lists and optional affinity pin lists.
type MergedShardRequest struct {
	Parts      []ShardFleetPart `json:"parts"`
	Affinities [][]AffinityPin  `json:"affinities,omitempty"`
}

// MergedShardResult returns the deduplicated, sorted shard picks, IP count, tracker version, and merged affinities.
type MergedShardResult struct {
	Connected          int               `json:"connected"`
	DistinctPublicIPs  int               `json:"distinctPublicIps"`
	TrackerListVersion *string           `json:"trackerListVersion"`
	Picks              []MergedShardPick `json:"picks"`
	Affinities         []AffinityPin     `json:"affinities,omitempty"`
}

// MergeShards deduplicates connected agents across hub shards (keeping the newest connectedAt per site
// and component-wise max stats), sorts sites, counts distinct public IP groups, and merges affinity pins.
func MergeShards(req MergedShardRequest) MergedShardResult {
	type winner struct {
		siteID      string
		publicIP    string
		connectedAt int64
		partIdx     int
		agentIdx    int
		stats       Stats
	}
	bySite := make(map[string]*winner)
	var trackerVer *string
	for pIdx, part := range req.Parts {
		if trackerVer == nil && part.TrackerListVersion != nil && *part.TrackerListVersion != "" {
			v := *part.TrackerListVersion
			trackerVer = &v
		}
		for aIdx, a := range part.Agents {
			st := Stats{SiteID: a.SiteID, LastJobAt: a.LastJobAt, JobsOK: a.JobsOK, JobsErr: a.JobsErr}
			prev, ok := bySite[a.SiteID]
			if !ok {
				bySite[a.SiteID] = &winner{
					siteID:      a.SiteID,
					publicIP:    a.PublicIP,
					connectedAt: a.ConnectedAt,
					partIdx:     pIdx,
					agentIdx:    aIdx,
					stats:       FoldStats(st),
				}
				continue
			}
			prev.stats = MergeStats(prev.stats, st)
			if a.ConnectedAt >= prev.connectedAt {
				prev.publicIP = a.PublicIP
				prev.connectedAt = a.ConnectedAt
				prev.partIdx = pIdx
				prev.agentIdx = aIdx
			}
		}
	}

	winners := make([]*winner, 0, len(bySite))
	for _, w := range bySite {
		winners = append(winners, w)
	}
	sort.Slice(winners, func(i, j int) bool {
		return winners[i].siteID < winners[j].siteID
	})

	picks := make([]MergedShardPick, len(winners))
	viewNodes := make([]ViewNode, len(winners))
	for i, w := range winners {
		picks[i] = MergedShardPick{
			PartIndex:  w.partIdx,
			AgentIndex: w.agentIdx,
			LastJobAt:  w.stats.LastJobAt,
			JobsOK:     w.stats.JobsOK,
			JobsErr:    w.stats.JobsErr,
		}
		viewNodes[i] = ViewNode{SiteID: w.siteID, PublicIP: w.publicIP}
	}

	out := MergedShardResult{
		Connected:          len(picks),
		DistinctPublicIPs:  DistinctPublicIPs(viewNodes),
		TrackerListVersion: trackerVer,
		Picks:              picks,
	}

	if len(req.Affinities) > 0 {
		byKey := make(map[string]AffinityPin)
		for _, list := range req.Affinities {
			for _, pin := range list {
				key := pin.Host + "|" + pin.SiteID
				if prev, ok := byKey[key]; !ok || prev.ExpiresAt < pin.ExpiresAt {
					byKey[key] = pin
				}
			}
		}
		merged := make([]AffinityPin, 0, len(byKey))
		for _, pin := range byKey {
			merged = append(merged, pin)
		}
		sort.Slice(merged, func(i, j int) bool {
			if merged[i].Host != merged[j].Host {
				return merged[i].Host < merged[j].Host
			}
			return merged[i].SiteID < merged[j].SiteID
		})
		out.Affinities = merged
	}
	return out
}

// FilterMCPFleetView enforces role-based redaction on the MCP `list_agents` fleet view.
func FilterMCPFleetView(role string, connected int, trackerListVersion *string, agents, affinities any) map[string]any {
	if role == "member" {
		return map[string]any{
			"connected":  connected,
			"agents":     []any{},
			"affinities": []any{},
		}
	}
	return map[string]any{
		"connected":          connected,
		"trackerListVersion": trackerListVersion,
		"agents":             agents,
		"affinities":         affinities,
	}
}
