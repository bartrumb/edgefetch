package fleet

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type fleetGoldenVector struct {
	Name     string       `json:"name"`
	Request  PlanRequest  `json:"request"`
	Expected PlanResponse `json:"expected"`
}

func TestPartEFleet3NodeReconnectHibernationBusySimulation300Dispatches(t *testing.T) {
	// 3 primary worker nodes: two sharing one NAT public IP (198.51.100.10) during re-NAT windows and one on an
	// independent WAN IP (203.0.113.20) + a third WAN IP (192.0.2.30). Over 300 dispatches we inject:
	//   - periodic busy states on the last-dispatched node,
	//   - node-b disconnect between dispatches [80..109] followed by reconnect with zeroed local counters,
	//   - coordinator hibernation at dispatch 150 & 225 where live candidates report stale/zero LastJobAt while
	//     persisted stats hold the real monotonic counters,
	//   - temporary shared-NAT window [180..219] where node-a and node-b share 198.51.100.10 while node-c is on 192.0.2.30.
	persisted := map[string]Stats{
		"node-a": {SiteID: "node-a"},
		"node-b": {SiteID: "node-b"},
		"node-c": {SiteID: "node-c"},
	}
	connectedAt := map[string]int64{
		"node-a": 1_000,
		"node-b": 1_010,
		"node-c": 1_020,
	}
	nodeDispatches := map[string]int{}
	ipDispatches := map[string]int{}

	var lastStamp int64 = 1_700_000_000_000
	var prevMonotonic map[string]Stats

	for step := 0; step < 300; step++ {
		now := int64(1_700_000_000_000) + int64(step*250)
		hibernatedWake := step == 150 || step == 225

		ipOf := func(id string) string {
			if step >= 180 && step < 220 {
				if id == "node-a" || id == "node-b" {
					return "198.51.100.10"
				}
				return "192.0.2.30"
			}
			switch id {
			case "node-a":
				return "198.51.100.10"
			case "node-b":
				return "203.0.113.20"
			default:
				return "192.0.2.30"
			}
		}

		var cands []Candidate
		statsMap := make(map[string][]Stats, 3)
		for _, id := range []string{"node-a", "node-b", "node-c"} {
			// node-b disconnects during [80..109]; on reconnect at 110 its connectedAt advances and local LastJobAt is 0.
			if id == "node-b" && step >= 80 && step < 110 {
				continue
			}
			if id == "node-b" && step == 110 {
				connectedAt["node-b"] = now
			}
			localLast := persisted[id].LastJobAt
			if hibernatedWake || (id == "node-b" && step == 110) {
				localLast = 0 // Simulate socket wake/reconnect before persisted stats fold!
			}
			cands = append(cands, Candidate{
				SiteID:      id,
				PublicIP:    ipOf(id),
				LastJobAt:   localLast,
				ConnectedAt: connectedAt[id],
			})
			// Feed both persisted and an out-of-order stale snapshot to prove monotonic folding.
			stale := Stats{
				SiteID:    id,
				LastJobAt: max(int64(0), persisted[id].LastJobAt-5_000),
				JobsOK:    max(int64(0), persisted[id].JobsOK-2),
				JobsErr:   max(int64(0), persisted[id].JobsErr-1),
			}
			statsMap[id] = []Stats{stale, persisted[id]}
		}

		var busy []string
		if step%7 == 3 {
			busy = []string{"node-a"}
		} else if step%11 == 5 && !(step >= 80 && step < 110) {
			busy = []string{"node-b"}
		}

		plan := Plan(PlanRequest{
			Candidates: cands,
			Busy:       busy,
			Stats:      statsMap,
			Now:        now,
			LastStamp:  lastStamp,
		})
		if len(plan.Order) == 0 {
			t.Fatalf("step %d: empty dispatch order", step)
		}
		if plan.NextStamp <= lastStamp {
			t.Fatalf("step %d: NextStamp %d did not strictly advance past %d", step, plan.NextStamp, lastStamp)
		}
		lastStamp = plan.NextStamp

		// Verify folded stats never regressed vs previous step.
		for id, cur := range plan.MergedStats {
			if prev, ok := prevMonotonic[id]; ok {
				if cur.LastJobAt < prev.LastJobAt || cur.JobsOK < prev.JobsOK || cur.JobsErr < prev.JobsErr {
					t.Fatalf("step %d: monotonic regression on %s: prev=%+v cur=%+v", step, id, prev, cur)
				}
			}
		}
		if prevMonotonic == nil {
			prevMonotonic = make(map[string]Stats, 3)
		}
		for id, cur := range plan.MergedStats {
			prevMonotonic[id] = cur
		}

		// When an idle candidate exists, a busy candidate must never be placed first.
		busySet := map[string]bool{}
		for _, b := range busy {
			busySet[b] = true
		}
		if len(busySet) < len(cands) && busySet[plan.Order[0]] {
			t.Fatalf("step %d: busy node %q scheduled ahead of idle candidates (order=%v)", step, plan.Order[0], plan.Order)
		}

		chosen := plan.Order[0]
		chosenIP := ipOf(chosen)
		nodeDispatches[chosen]++
		ipDispatches[chosenIP]++

		st := persisted[chosen]
		st.SiteID = chosen
		st.LastJobAt = lastStamp
		if step%19 == 0 {
			st.JobsErr++
		} else {
			st.JobsOK++
		}
		persisted[chosen] = st
	}

	t.Logf("[Part E Fleet 300-dispatch simulation] nodeDispatches=%v ipDispatches=%v finalStamp=%d",
		nodeDispatches, ipDispatches, lastStamp)

	// Every node and every public IP must receive substantial, unstarved share across 300 dispatches:
	//   - During normal 3-IP operation (230 steps): ~1/3 each.
	//   - During node-b disconnect (30 steps): node-a & node-c split 50/50 (~15 each).
	//   - During shared-NAT [180..219] (40 steps): 192.0.2.30 (node-c) gets ~20 and 198.51.100.10 (node-a + node-b) gets ~20 (~10 each),
	//     proving IP-level fairness rather than 2:1 node bias!
	for _, id := range []string{"node-a", "node-b", "node-c"} {
		if nodeDispatches[id] < 60 || nodeDispatches[id] > 140 {
			t.Fatalf("unfair node dispatch count for %s: got %d (all=%v)", id, nodeDispatches[id], nodeDispatches)
		}
	}
	for _, ip := range []string{"198.51.100.10", "203.0.113.20", "192.0.2.30"} {
		if ipDispatches[ip] < 50 || ipDispatches[ip] > 150 {
			t.Fatalf("unfair public-IP dispatch count for %s: got %d (all=%v)", ip, ipDispatches[ip], ipDispatches)
		}
	}
}

func TestPartEFleetGoldenVectorsAndEdgeBranches(t *testing.T) {
	// Exercise remaining IP & ShardOrder edge cases for full branch coverage.
	ipCases := []struct {
		raw      string
		routable bool
	}{
		{"", false},
		{"   ", false},
		{"not-an-ip", false},
		{"127.0.0.1", false},
		{"::1", false},
		{"::ffff:127.0.0.1", false},
		{"0.0.0.0", false},
		{"::", false},
		{"10.0.0.5", false},
		{"192.168.1.20", false},
		{"169.254.10.20", false},
		{"fe80::1", false},
		{"ff02::1", false},
		{"224.0.0.1", false},
		{"198.51.100.42", true},
		{"2606:4700:4700::1111", true},
		{"::ffff:198.51.100.42", true},
	}
	for _, tc := range ipCases {
		if got := IsRoutablePublicIP(tc.raw); got != tc.routable {
			t.Fatalf("IsRoutablePublicIP(%q) = %v, want %v", tc.raw, got, tc.routable)
		}
	}
	if isLoopbackOrUnspecifiedIP("not-an-ip") {
		t.Fatal("invalid IP must not report loopback/unspecified")
	}
	if ShardOrder("hint", nil) != nil {
		t.Fatal("ShardOrder on empty slice must return nil")
	}
	singleShard := ShardOrder("hint", []string{"only-0"})
	if len(singleShard) != 1 || singleShard[0] != "only-0" {
		t.Fatalf("ShardOrder single = %v", singleShard)
	}
	if OrderCandidates(nil, nil) != nil {
		t.Fatal("OrderCandidates(nil) must return nil")
	}
	// Duplicate/blank candidate IDs, loopback IP fallback to site:<id>, ConnectedAt & SiteID tie-breakers.
	tied := OrderCandidates([]Candidate{
		{SiteID: "", PublicIP: "198.51.100.1"},
		{SiteID: "Beta", PublicIP: "127.0.0.1", LastJobAt: 100, ConnectedAt: 50},
		{SiteID: "beta", PublicIP: "127.0.0.1", LastJobAt: 999, ConnectedAt: 99}, // duplicate ignored
		{SiteID: "Alpha", PublicIP: "0.0.0.0", LastJobAt: 100, ConnectedAt: 50},
		{SiteID: "Gamma", PublicIP: "198.51.100.9", LastJobAt: 100, ConnectedAt: 40},
		{SiteID: "Delta", PublicIP: "198.51.100.9", LastJobAt: 100, ConnectedAt: 60},
		{SiteID: "Epsilon", PublicIP: "198.51.100.9", LastJobAt: 100, ConnectedAt: 60},
	}, map[string]bool{"   ": true})
	wantTied := []string{"gamma", "alpha", "beta", "delta", "epsilon"}
	if !reflect.DeepEqual(tied, wantTied) {
		t.Fatalf("tied OrderCandidates = %v, want %v", tied, wantTied)
	}

	rawGolden, err := os.ReadFile(filepath.Join("testdata", "fleet_plan_golden.json"))
	if err != nil {
		t.Fatalf("read testdata/fleet_plan_golden.json: %v", err)
	}
	var vectors []fleetGoldenVector
	if err := json.Unmarshal(rawGolden, &vectors); err != nil {
		t.Fatalf("unmarshal fleet_plan_golden.json: %v", err)
	}
	if len(vectors) < 5 {
		t.Fatalf("expected >= 5 golden fleet vectors, got %d", len(vectors))
	}
	for _, vec := range vectors {
		t.Run(vec.Name, func(t *testing.T) {
			got := Plan(vec.Request)
			if !reflect.DeepEqual(got, vec.Expected) {
				gotJSON, _ := json.Marshal(got)
				wantJSON, _ := json.Marshal(vec.Expected)
				t.Fatalf("Plan(%s) mismatch:\n got: %s\nwant: %s", vec.Name, gotJSON, wantJSON)
			}
		})
	}
}
