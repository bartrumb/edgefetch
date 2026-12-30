package extract

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type adapterLiveStatusFile struct {
	CheckedAt string                            `json:"checkedAt"`
	Total     int                               `json:"total"`
	Summary   map[string]int                    `json:"summary"`
	Adapters  map[string]adapterLiveStatusEntry `json:"adapters"`
}

type adapterLiveStatusEntry struct {
	Status    string `json:"status"`
	CheckedAt string `json:"checkedAt"`
}

func TestAdapterLiveStatus(t *testing.T) {
	statusPath := filepath.Join("..", "..", "docs", "adapters", "live-status.json")
	rawStatus, err := os.ReadFile(statusPath)
	if err != nil {
		t.Fatalf("read %s: %v", statusPath, err)
	}
	var live adapterLiveStatusFile
	if err := json.Unmarshal(rawStatus, &live); err != nil {
		t.Fatalf("unmarshal %s: %v", statusPath, err)
	}

	dateRe := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	if !dateRe.MatchString(live.CheckedAt) {
		t.Fatalf("live-status.json checkedAt=%q must match YYYY-MM-DD", live.CheckedAt)
	}

	compiledPath := filepath.Join("manifests", "compiled.json")
	rawCompiled, err := os.ReadFile(compiledPath)
	if err != nil {
		t.Fatalf("read %s: %v", compiledPath, err)
	}
	var compiled struct {
		Manifests []struct {
			ID string `json:"id"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(rawCompiled, &compiled); err != nil {
		t.Fatalf("unmarshal %s: %v", compiledPath, err)
	}

	compiledIDs := make(map[string]bool, len(compiled.Manifests))
	for _, m := range compiled.Manifests {
		compiledIDs[m.ID] = true
	}

	if live.Total != len(compiledIDs) {
		t.Fatalf("live-status.json total=%d, compiled manifests=%d", live.Total, len(compiledIDs))
	}
	if len(live.Adapters) != len(compiledIDs) {
		t.Fatalf("live-status.json adapters=%d, compiled manifests=%d", len(live.Adapters), len(compiledIDs))
	}

	validStatuses := map[string]bool{
		"works":           true,
		"needs_key":       true,
		"blocked_by_site": true,
		"robots":          true,
		"broken":          true,
	}
	counted := map[string]int{
		"works":           0,
		"needs_key":       0,
		"blocked_by_site": 0,
		"robots":          0,
		"broken":          0,
	}

	for id := range compiledIDs {
		entry, ok := live.Adapters[id]
		if !ok {
			t.Errorf("compiled adapter %q missing from docs/adapters/live-status.json", id)
			continue
		}
		if !validStatuses[entry.Status] {
			t.Errorf("adapter %q has invalid status %q", id, entry.Status)
			continue
		}
		if !dateRe.MatchString(entry.CheckedAt) {
			t.Errorf("adapter %q has invalid checkedAt %q", id, entry.CheckedAt)
		}
		counted[entry.Status]++
	}
	for id := range live.Adapters {
		if !compiledIDs[id] {
			t.Errorf("stale adapter %q in docs/adapters/live-status.json not in compiled manifests", id)
		}
	}

	sum := 0
	for k, want := range counted {
		if got := live.Summary[k]; got != want {
			t.Errorf("live-status.json summary[%q]=%d, counted=%d", k, got, want)
		}
		sum += want
	}
	if len(live.Summary) != len(counted) {
		t.Errorf("live-status.json summary has %d keys, want %d", len(live.Summary), len(counted))
	}
	if sum != live.Total {
		t.Errorf("live-status.json summary sum=%d, total=%d", sum, live.Total)
	}
	for _, disallowed := range []string{"broken", "robots"} {
		if got := counted[disallowed]; got != 0 {
			t.Errorf("live-status.json must not ship %q adapters (got %d); remove or fix them and record removals in docs/adapters/removed-adapters.json", disallowed, got)
		}
	}
	if got := counted["blocked_by_site"]; got < 0 || got > 40 {
		t.Errorf("live-status.json blocked_by_site=%d exceeds bound [0,40]; quarantine persistently blocked adapters into docs/adapters/removed-adapters.json", got)
	}

	// Verify README.md matches the dated live-status counts and does not advertise robots-disallowed sites in its example table.
	readmePath := filepath.Join("..", "..", "README.md")
	readmeBytes, err := os.ReadFile(readmePath)
	if err != nil {
		t.Fatalf("read %s: %v", readmePath, err)
	}
	readme := string(readmeBytes)
	wantLine9 := fmt.Sprintf("%d/%d site adapters verified keyless", counted["works"], live.Total)
	wantWorked := fmt.Sprintf("**%d of %d**", counted["works"], live.Total)
	wantKeys := fmt.Sprintf("**%d** required a user-supplied API key", counted["needs_key"])
	for _, needle := range []string{live.CheckedAt, "docs/adapters/live-status.json", wantLine9, wantWorked, wantKeys} {
		if !strings.Contains(readme, needle) {
			t.Errorf("README.md missing expected live-status reference %q", needle)
		}
	}
	for _, tableLine := range strings.Split(readme, "\n") {
		if !strings.HasPrefix(tableLine, "| `") {
			continue
		}
		lower := strings.ToLower(tableLine)
		for _, disallowed := range []string{"reddit.com", "trustpilot.com", "lobste.rs"} {
			if strings.Contains(lower, disallowed) {
				t.Errorf("README.md example table must not advertise robots-disallowed host %q: %s", disallowed, tableLine)
			}
		}
	}
}

func TestAdaptersDeclareAuthMode(t *testing.T) {
	validModes := map[string]bool{
		"pub":      true,
		"html":     true,
		"key":      true,
		"page-key": true,
	}
	authModeRe := regexp.MustCompile(`(?m)^auth_mode:\s*(\S+)\s*$`)
	var missing, invalid []string
	err := filepath.WalkDir("adapters", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || d.Name() != "adapter.yaml" {
			return nil
		}
		raw, rErr := os.ReadFile(path)
		if rErr != nil {
			return rErr
		}
		m := authModeRe.FindStringSubmatch(string(raw))
		if m == nil {
			missing = append(missing, path)
			return nil
		}
		if !validModes[m[1]] {
			invalid = append(invalid, fmt.Sprintf("%s=%s", path, m[1]))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk adapters: %v", err)
	}
	if len(missing) > 0 {
		t.Fatalf("%d adapter.yaml files missing top-level auth_mode (first 10: %v)", len(missing), missing[:min(10, len(missing))])
	}
	if len(invalid) > 0 {
		t.Fatalf("invalid auth_mode values: %v", invalid)
	}
}

func TestNoRemovedAdaptersOrDomainsReintroduced(t *testing.T) {
	regPath := filepath.Join("..", "..", "docs", "adapters", "removed-adapters.json")
	rawReg, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatalf("read %s: %v", regPath, err)
	}
	var reg struct {
		SharedDomainsExempt []string `json:"sharedDomainsExempt"`
		Removed             []struct {
			ID      string   `json:"id"`
			Reason  string   `json:"reason"`
			Domains []string `json:"domains"`
		} `json:"removed"`
	}
	if err := json.Unmarshal(rawReg, &reg); err != nil {
		t.Fatalf("unmarshal %s: %v", regPath, err)
	}

	normDom := func(d string) string {
		s := strings.ToLower(strings.TrimSpace(d))
		s = strings.TrimPrefix(s, "*.")
		s = strings.TrimPrefix(s, "www.")
		return strings.TrimSuffix(s, ".")
	}
	exempt := make(map[string]bool, len(reg.SharedDomainsExempt))
	for _, d := range reg.SharedDomainsExempt {
		exempt[normDom(d)] = true
	}
	blockedIDs := make(map[string]string, len(reg.Removed))
	blockedDomains := make(map[string]string)
	for _, entry := range reg.Removed {
		blockedIDs[entry.ID] = entry.Reason
		for _, d := range entry.Domains {
			nd := normDom(d)
			if nd != "" && !exempt[nd] {
				blockedDomains[nd] = entry.ID + " (" + entry.Reason + ")"
			}
		}
	}

	compiledPath := filepath.Join("manifests", "compiled.json")
	rawCompiled, err := os.ReadFile(compiledPath)
	if err != nil {
		t.Fatalf("read %s: %v", compiledPath, err)
	}
	var compiled struct {
		Manifests []struct {
			ID       string   `json:"id"`
			AuthMode string   `json:"auth_mode"`
			Domains  []string `json:"domains"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(rawCompiled, &compiled); err != nil {
		t.Fatalf("unmarshal %s: %v", compiledPath, err)
	}

	for _, m := range compiled.Manifests {
		if m.AuthMode == "key" {
			continue
		}
		if reason, hit := blockedIDs[m.ID]; hit {
			t.Errorf("removed adapter %q (%s) was reintroduced as keyless; see docs/adapters/removed-adapters.json", m.ID, reason)
		}
		for _, d := range m.Domains {
			nd := normDom(d)
			if src, hit := blockedDomains[nd]; hit {
				t.Errorf("adapter %q declares removed domain %q (blocked by %s); see docs/adapters/removed-adapters.json", m.ID, d, src)
			}
		}
	}
}
