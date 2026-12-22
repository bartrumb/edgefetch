package fleet

import "testing"

func TestFilterMCPFleetView(t *testing.T) {
	ver := "20261222"
	member := FilterMCPFleetView("member", 3, &ver, []string{"n1"}, []string{"a1"})
	if member["connected"] != 3 {
		t.Fatalf("member connected = %v", member["connected"])
	}
	if _, hasVer := member["trackerListVersion"]; hasVer {
		t.Fatalf("member must not see trackerListVersion")
	}
	if agents, ok := member["agents"].([]any); !ok || len(agents) != 0 {
		t.Fatalf("member agents must be empty slice, got %#v", member["agents"])
	}

	owner := FilterMCPFleetView("owner", 3, &ver, []string{"n1"}, []string{"a1"})
	if owner["trackerListVersion"] != &ver {
		t.Fatalf("owner should see trackerListVersion")
	}
}
