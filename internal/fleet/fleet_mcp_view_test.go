package fleet

import "testing"

func TestFilterMCPFleetView(t *testing.T) {
	ver := "20261222"
	for _, role := range []string{"member", "", "viewer"} {
		redacted := FilterMCPFleetView(role, 3, &ver, []string{"n1"}, []string{"a1"})
		if redacted["connected"] != 3 {
			t.Fatalf("role %q connected = %v", role, redacted["connected"])
		}
		if _, hasVer := redacted["trackerListVersion"]; hasVer {
			t.Fatalf("role %q must not see trackerListVersion", role)
		}
		if agents, ok := redacted["agents"].([]any); !ok || len(agents) != 0 {
			t.Fatalf("role %q agents must be empty slice, got %#v", role, redacted["agents"])
		}
	}

	owner := FilterMCPFleetView("owner", 3, &ver, []string{"n1"}, []string{"a1"})
	if owner["trackerListVersion"] != &ver {
		t.Fatalf("owner should see trackerListVersion")
	}
}
