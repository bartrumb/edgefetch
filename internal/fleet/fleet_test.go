package fleet

import (
	"reflect"
	"testing"
)

func TestOrderCandidatesTable(t *testing.T) {
	cases := []struct {
		name  string
		cands []Candidate
		busy  map[string]bool
		want  []string
	}{
		{
			name:  "empty",
			cands: nil,
			want:  nil,
		},
		{
			name: "single candidate normalized lowercase",
			cands: []Candidate{
				{SiteID: "Site-ARM64", PublicIP: "70.131.10.132", LastJobAt: 0, ConnectedAt: 100},
			},
			want: []string{"site-arm64"},
		},
		{
			name: "three distinct public IPs ordered by LRU lastJobAt",
			cands: []Candidate{
				{SiteID: "site-arm64", PublicIP: "70.131.10.132", LastJobAt: 200, ConnectedAt: 10},
				{SiteID: "site-win-vm", PublicIP: "174.86.20.64", LastJobAt: 300, ConnectedAt: 20},
				{SiteID: "site-x86", PublicIP: "70.131.10.25", LastJobAt: 100, ConnectedAt: 30},
			},
			want: []string{"site-x86", "site-arm64", "site-win-vm"},
		},
		{
			name: "shared WAN IP gets 1 group share and interleaves across IP groups",
			cands: []Candidate{
				{SiteID: "site-x86", PublicIP: "73.14.10.20", LastJobAt: 500, ConnectedAt: 10},
				{SiteID: "site-win-vm", PublicIP: "73.14.10.20", LastJobAt: 0, ConnectedAt: 20},
				{SiteID: "site-arm64", PublicIP: "98.42.55.10", LastJobAt: 0, ConnectedAt: 30},
			},
			// Group 98.42.55.10 has max(lastJobAt)=0 < Group 73.14.10.20 max(lastJobAt)=500;
			// depth 0 interleaves site-arm64 then site-win-vm (LRU in 73.14.10.20), then depth 1 site-x86.
			want: []string{"site-arm64", "site-win-vm", "site-x86"},
		},
		{
			name: "idle nodes always precede busy nodes",
			cands: []Candidate{
				{SiteID: "site-arm64", PublicIP: "70.131.10.132", LastJobAt: 10, ConnectedAt: 10},
				{SiteID: "site-win-vm", PublicIP: "174.86.20.64", LastJobAt: 500, ConnectedAt: 20},
				{SiteID: "site-x86", PublicIP: "70.131.10.25", LastJobAt: 20, ConnectedAt: 30},
			},
			busy: map[string]bool{"site-arm64": true, "site-x86": true},
			want: []string{"site-win-vm", "site-arm64", "site-x86"},
		},
		{
			name: "all nodes busy still orders by publicIp LRU",
			cands: []Candidate{
				{SiteID: "n1", PublicIP: "198.51.100.1", LastJobAt: 90, ConnectedAt: 10},
				{SiteID: "n2", PublicIP: "198.51.100.2", LastJobAt: 40, ConnectedAt: 20},
				{SiteID: "n3", PublicIP: "198.51.100.3", LastJobAt: 60, ConnectedAt: 30},
			},
			busy: map[string]bool{"n1": true, "n2": true, "n3": true},
			want: []string{"n2", "n3", "n1"},
		},
		{
			name: "ties on lastJobAt break by connectedAt then siteId",
			cands: []Candidate{
				{SiteID: "site-c", LastJobAt: 0, ConnectedAt: 50},
				{SiteID: "site-b", LastJobAt: 0, ConnectedAt: 20},
				{SiteID: "site-a", LastJobAt: 0, ConnectedAt: 20},
			},
			want: []string{"site-a", "site-b", "site-c"},
		},
		{
			name: "loopback IPs do not merge distinct local workers into one WAN group",
			cands: []Candidate{
				{SiteID: "local-1", PublicIP: "127.0.0.1", LastJobAt: 500, ConnectedAt: 10},
				{SiteID: "local-2", PublicIP: "127.0.0.1", LastJobAt: 0, ConnectedAt: 20},
				{SiteID: "local-3", PublicIP: "::1", LastJobAt: 100, ConnectedAt: 30},
			},
			want: []string{"local-2", "local-3", "local-1"},
		},
		{
			name: "duplicate site IDs keep first occurrence",
			cands: []Candidate{
				{SiteID: "site-1", PublicIP: "198.51.100.1", LastJobAt: 10, ConnectedAt: 1},
				{SiteID: "SITE-1", PublicIP: "198.51.100.1", LastJobAt: 0, ConnectedAt: 2},
				{SiteID: "", PublicIP: "198.51.100.2"},
			},
			want: []string{"site-1"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := OrderCandidates(tc.cands, tc.busy)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("OrderCandidates() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMergeAndFoldStatsTable(t *testing.T) {
	cases := []struct {
		name string
		list []Stats
		want Stats
	}{
		{
			name: "empty fold",
			list: nil,
			want: Stats{},
		},
		{
			name: "clamps negative values and picks max per counter",
			list: []Stats{
				{SiteID: "Site-A", LastJobAt: -5, JobsOK: 3, JobsErr: 1},
				{SiteID: "", LastJobAt: 1700, JobsOK: 1, JobsErr: 4},
				{SiteID: "site-a", LastJobAt: 1200, JobsOK: 9, JobsErr: 2},
			},
			want: Stats{SiteID: "site-a", LastJobAt: 1700, JobsOK: 9, JobsErr: 4},
		},
		{
			name: "reconnect zeroed attachment merges cleanly with durable row",
			list: []Stats{
				{SiteID: "site-win-vm", LastJobAt: 0, JobsOK: 0, JobsErr: 0},
				{SiteID: "site-win-vm", LastJobAt: 1796159608287, JobsOK: 7, JobsErr: 1},
			},
			want: Stats{SiteID: "site-win-vm", LastJobAt: 1796159608287, JobsOK: 7, JobsErr: 1},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FoldStats(tc.list...)
			if got != tc.want {
				t.Fatalf("FoldStats() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestNextJobStampTable(t *testing.T) {
	cases := []struct {
		now, last, floor, want int64
	}{
		{1000, 0, 0, 1000},
		{1000, 1000, 0, 1001},
		{1000, 1005, 0, 1006},
		{1000, 1002, 1010, 1010},
	}
	for _, tc := range cases {
		if got := NextJobStamp(tc.now, tc.last, tc.floor); got != tc.want {
			t.Fatalf("NextJobStamp(%d,%d,%d) = %d, want %d", tc.now, tc.last, tc.floor, got, tc.want)
		}
	}
}

func TestShardOrderTable(t *testing.T) {
	shards := []string{"s1", "s2", "s3", "s4"}
	if got := ShardOrder("", nil); got != nil {
		t.Fatalf("expected nil for empty shards, got %v", got)
	}
	if got := ShardOrder("crates.io", []string{"global"}); !reflect.DeepEqual(got, []string{"global"}) {
		t.Fatalf("unexpected single shard order: %v", got)
	}
	if got := ShardOrder("", shards); !reflect.DeepEqual(got, shards) {
		t.Fatalf("empty hint must preserve shard order, got %v", got)
	}
	// Deterministic & case-insensitive rotation containing all shards exactly once.
	gotLower := ShardOrder("crates.io", shards)
	gotUpper := ShardOrder("  CRATES.IO ", shards)
	if !reflect.DeepEqual(gotLower, gotUpper) || len(gotLower) != len(shards) {
		t.Fatalf("ShardOrder case mismatch: %v vs %v", gotLower, gotUpper)
	}
	// Across distinct hosts we hit multiple starting shards.
	starts := make(map[string]bool)
	for _, h := range []string{"alpha.org", "bravo.org", "charlie.org", "delta.org", "echo.org", "foxtrot.org", "golf.org", "hotel.org"} {
		starts[ShardOrder(h, shards)[0]] = true
	}
	if len(starts) < 2 {
		t.Fatalf("expected ShardOrder to distribute across shards, got starts=%v", starts)
	}
}

func TestPlanEndToEnd(t *testing.T) {
	out := Plan(PlanRequest{
		Candidates: []Candidate{
			{SiteID: "site-arm64", PublicIP: "70.131.10.132", LastJobAt: 0, ConnectedAt: 10},
			{SiteID: "site-win-vm", PublicIP: "174.86.20.64", LastJobAt: 0, ConnectedAt: 20},
			{SiteID: "site-x86", PublicIP: "70.131.10.25", LastJobAt: 0, ConnectedAt: 30},
		},
		Busy: []string{"site-arm64"},
		Stats: map[string][]Stats{
			"site-arm64":  {{LastJobAt: 500, JobsOK: 4}},
			"site-win-vm": {{LastJobAt: 900, JobsOK: 5}, {LastJobAt: 0, JobsOK: 1}},
			"site-x86":    {{LastJobAt: 300, JobsOK: 2}},
		},
		Now:       900,
		LastStamp: 900,
		Shards:    []string{"s1", "s2", "s3"},
		ShardSeq:  2,
	})
	// Idle: site-x86 (300) before site-win-vm (900); busy: site-arm64 last.
	wantOrder := []string{"site-x86", "site-win-vm", "site-arm64"}
	if !reflect.DeepEqual(out.Order, wantOrder) {
		t.Fatalf("Plan().Order = %v, want %v", out.Order, wantOrder)
	}
	if out.MergedStats["site-win-vm"].JobsOK != 5 || out.NextStamp != 901 {
		t.Fatalf("unexpected MergedStats / NextStamp: %+v", out)
	}
	if !reflect.DeepEqual(out.ShardOrder, []string{"s3", "s1", "s2"}) {
		t.Fatalf("unexpected ShardOrder with ShardSeq=2: %v", out.ShardOrder)
	}
}

func TestChooseEmptySiteIDAndHelloVersionEdgeCases(t *testing.T) {
	if _, ok := Choose(Job{}, []Node{{Candidate: Candidate{SiteID: "   "}, MaxJobs: 1}}, ""); ok {
		t.Fatalf("expected ok=false when all candidate SiteIDs are blank")
	}
	if _, ok := Choose(Job{}, []Node{{Candidate: Candidate{SiteID: "   "}, MaxJobs: 1}}, "   "); ok {
		t.Fatalf("expected ok=false when pinned and candidate SiteID are both whitespace")
	}
	for _, bad := range []string{"2.9.4-", "+2.9.4", "v+2.9.4"} {
		if h := (Hello{Version: bad}).Clean(); h.Relay {
			t.Errorf("version %q should not satisfy MinRelayVersion (Relay=true)", bad)
		}
	}
	if got := ReadCount("+3"); got != 0 {
		t.Errorf("ReadCount(\"+3\") = %d, want 0", got)
	}
	// ParseHello must sanitize each field independently and accept comma-separated or mixed-type capabilities.
	h, err := ParseHello([]byte(`{"arch":"amd64","version":2,"maxJobs":"3","capabilities":"browser-v1,artifacts-v1"}`))
	if err != nil {
		t.Fatalf("ParseHello failed on single mistyped field: %v", err)
	}
	if h.Arch != "amd64" || h.MaxJobs != 3 || !reflect.DeepEqual(h.Capabilities, []string{"browser-v1", "artifacts-v1"}) {
		t.Fatalf("unexpected ParseHello result with string capabilities + mistyped version: %+v", h)
	}
	h2, err := ParseHello([]byte(`{"version":"2.9.4","capabilities":["browser-v1",123,"artifacts-v1"],"browserSandbox":1,"browserConfinement":"AppArmor:edgefetch+seccomp+loopback-proxy"}`))
	if err != nil {
		t.Fatalf("ParseHello failed on mixed-type capabilities array: %v", err)
	}
	if !h2.Relay || !reflect.DeepEqual(h2.Capabilities, []string{"browser-v1", "artifacts-v1"}) || h2.BrowserSandbox != "" || h2.BrowserConfinement != "apparmor:edgefetch+seccomp+loopback-proxy" {
		t.Fatalf("unexpected ParseHello result with mixed-type capabilities + numeric sandbox: %+v", h2)
	}
	hBadConf, err := ParseHello([]byte(`{"version":"2.9.4","browserConfinement":"<script>alert(1)</script>"}`))
	if err != nil || hBadConf.BrowserConfinement != "" {
		t.Fatalf("invalid browserConfinement must be dropped, got %+v err=%v", hBadConf, err)
	}
}

func TestExtractPrimaryHostAndDistinctHostsFromBody(t *testing.T) {
	if got := ExtractPrimaryHost("https://HUB.Example.COM./fetch"); got != "hub.example.com" {
		t.Fatalf("ExtractPrimaryHost FQDN = %q, want hub.example.com", got)
	}
	if got := ExtractPrimaryHost("bad-url"); got != "" {
		t.Fatalf("ExtractPrimaryHost bad-url = %q, want empty", got)
	}
	if got := ExtractPrimaryHost(""); got != "" {
		t.Fatalf("ExtractPrimaryHost empty = %q, want empty", got)
	}
	if got := ExtractDistinctHostsFromBody("{bad"); len(got) != 0 {
		t.Fatalf("ExtractDistinctHostsFromBody bad JSON = %v, want []", got)
	}
	if got := ExtractDistinctHostsFromBody("{}"); len(got) != 0 {
		t.Fatalf("ExtractDistinctHostsFromBody empty = %v, want []", got)
	}
	body := `{"requests":[{"url":"https://Z.example./a"},{"url":"https://a.example/1"},{"url":"https://a.example/2"},{"url":123},{"url":"not-a-url"}]}`
	want := []string{"a.example", "z.example"}
	if got := ExtractDistinctHostsFromBody(body); !reflect.DeepEqual(got, want) {
		t.Fatalf("ExtractDistinctHostsFromBody = %v, want %v", got, want)
	}
	// Plan resolves ShardHintURL and ShardHintBody deterministically to the same shard order as ShardHint.
	shards := []string{"s0", "s1", "s2", "s3"}
	direct := Plan(PlanRequest{ShardHint: "a.example", Shards: shards}).ShardOrder
	fromURL := Plan(PlanRequest{ShardHintURL: "https://A.Example./path", Shards: shards}).ShardOrder
	fromBody := Plan(PlanRequest{ShardHintBody: body, Shards: shards}).ShardOrder
	if !reflect.DeepEqual(direct, fromURL) || !reflect.DeepEqual(direct, fromBody) {
		t.Fatalf("ShardOrder mismatch: direct=%v fromURL=%v fromBody=%v", direct, fromURL, fromBody)
	}
}

func TestViewOrderAndDistinctPublicIPs(t *testing.T) {
	nodes := []ViewNode{
		{SiteID: "site-z", PublicIP: "73.14.10.20"},
		{SiteID: "site-a", PublicIP: "73.14.10.20"},
		{SiteID: "site-m", PublicIP: "98.42.55.10"},
	}
	order, distinct := ViewOrder(nodes)
	if !reflect.DeepEqual(order, []int{1, 2, 0}) || distinct != 2 {
		t.Fatalf("ViewOrder = (%v, %d), want ([1 2 0], 2)", order, distinct)
	}
	// Loopback, unspecified, and empty publicIp must fall back to site:<id>, never collapsing distinct local sites.
	local := []ViewNode{
		{SiteID: "local-b", PublicIP: "127.0.0.1"},
		{SiteID: "local-a", PublicIP: "127.0.0.1"},
		{SiteID: "local-v6", PublicIP: "::1"},
		{SiteID: "local-unspec", PublicIP: "0.0.0.0"},
		{SiteID: "local-empty", PublicIP: ""},
		{SiteID: "local-empty-2", PublicIP: "   "},
	}
	if got := DistinctPublicIPs(local); got != 6 {
		t.Fatalf("DistinctPublicIPs(loopback/unspecified/empty) = %d, want 6", got)
	}
}

func TestRelayFilterAndJudgeAndMergeShards(t *testing.T) {
	cands := []Candidate{
		{SiteID: "old", Version: "2.9.3", Capabilities: []string{"browser-v1"}},
		{SiteID: "replaced", Version: "2.9.4", Capabilities: []string{"browser-v1"}, Replaced: true},
		{SiteID: "plain", Version: "2.9.4"},
		{SiteID: "browser", Version: "2.9.4", Capabilities: []string{"browser-v1"}, PublicIP: "1.2.3.4"},
	}
	gotAll := Plan(PlanRequest{Candidates: cands, RelayFilter: &RelayFilter{}}).Order
	if len(gotAll) != 2 {
		t.Fatalf("RelayFilter{} order = %v, want 2 candidates (plain, browser)", gotAll)
	}
	gotBrowser := Plan(PlanRequest{Candidates: cands, RelayFilter: &RelayFilter{NeedsBrowser: true}}).Order
	if !reflect.DeepEqual(gotBrowser, []string{"browser"}) {
		t.Fatalf("RelayFilter{NeedsBrowser:true} = %v, want [browser]", gotBrowser)
	}
	gotSite := Plan(PlanRequest{Candidates: cands, RelayFilter: &RelayFilter{Site: "PLAIN"}}).Order
	if !reflect.DeepEqual(gotSite, []string{"plain"}) {
		t.Fatalf("RelayFilter{Site:PLAIN} = %v, want [plain]", gotSite)
	}

	busyEnv := RelayErrorReply(503, "relay_node_busy")
	if busyEnv.Status != 503 || busyEnv.Headers["content-type"] != "application/json" || busyEnv.BodyB64 == "" {
		t.Fatalf("unexpected RelayErrorReply: %+v", busyEnv)
	}
	if d := JudgeRelayAttempt(503, busyEnv.BodyB64, true); d != (RelayDisposition{Action: "retry", Record: ""}) {
		t.Fatalf("busy with more = %+v", d)
	}
	if d := JudgeRelayAttempt(503, busyEnv.BodyB64, false); d != (RelayDisposition{Action: "return", Record: "ok"}) {
		t.Fatalf("busy last = %+v", d)
	}
	unreachEnv := RelayErrorReply(502, "relay_node_unreachable")
	if d := JudgeRelayAttempt(502, unreachEnv.BodyB64, true); d != (RelayDisposition{Action: "retry", Record: "err"}) {
		t.Fatalf("unreachable with more = %+v", d)
	}
	timeoutEnv := RelayErrorReply(504, "relay_timeout")
	if d := JudgeRelayAttempt(504, timeoutEnv.BodyB64, true); d != (RelayDisposition{Action: "return", Record: "err"}) {
		t.Fatalf("timeout = %+v", d)
	}

	v1 := "2026.1"
	merged := MergeShards(MergedShardRequest{
		Parts: []ShardFleetPart{
			{TrackerListVersion: nil, Agents: []ShardAgentSummary{{SiteID: "b", PublicIP: "127.0.0.1", ConnectedAt: 10, LastJobAt: 50, JobsOK: 4, JobsErr: 1}}},
			{TrackerListVersion: &v1, Agents: []ShardAgentSummary{
				{SiteID: "b", PublicIP: "127.0.0.1", ConnectedAt: 20, LastJobAt: 40, JobsOK: 2, JobsErr: 3},
				{SiteID: "a", PublicIP: "127.0.0.1", ConnectedAt: 15, LastJobAt: 10, JobsOK: 1, JobsErr: 0},
			}},
		},
		Affinities: [][]AffinityPin{
			{{Host: "z.example", SiteID: "b", ExpiresAt: 100}, {Host: "a.example", SiteID: "a", ExpiresAt: 50}},
			{{Host: "a.example", SiteID: "a", ExpiresAt: 200}},
		},
	})
	if merged.Connected != 2 || merged.DistinctPublicIPs != 2 || merged.TrackerListVersion == nil || *merged.TrackerListVersion != v1 {
		t.Fatalf("unexpected MergeShards header: %+v", merged)
	}
	if len(merged.Picks) != 2 || merged.Picks[0].PartIndex != 1 || merged.Picks[0].AgentIndex != 1 ||
		merged.Picks[1].PartIndex != 1 || merged.Picks[1].AgentIndex != 0 ||
		merged.Picks[1].LastJobAt != 50 || merged.Picks[1].JobsOK != 4 || merged.Picks[1].JobsErr != 3 {
		t.Fatalf("unexpected MergeShards picks: %+v", merged.Picks)
	}
	if len(merged.Affinities) != 2 || merged.Affinities[0].Host != "a.example" || merged.Affinities[0].ExpiresAt != 200 || merged.Affinities[1].Host != "z.example" {
		t.Fatalf("unexpected MergeShards affinities: %+v", merged.Affinities)
	}
}
