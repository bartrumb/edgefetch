package catalog

import "slices"

// What both hubs do with the runs they keep. Where a run is kept is each hub's own matter.

const (
	maxHeldBytes        = 32 << 20
	maxHeldBytesPerUser = 8 << 20 // the owner may use all of it
	maxHeldRuns         = 256
	maxHeldRunsPerUser  = 32

	maxActiveRuns       = 8
	maxActiveForMembers = 6
	maxActivePerCaller  = 2
)

// ActiveRun is a shop that is being read now.
type ActiveRun struct {
	Bucket  string `json:"bucket"` // whose run it is
	IsOwner bool   `json:"isOwner"`
}

// HasRoom reports whether next may start beside the active runs. Two of the places are only for the owner.
func HasRoom(active []ActiveRun, next ActiveRun) bool {
	ofMembers, ofCaller := 0, 0
	for _, run := range active {
		if !run.IsOwner {
			ofMembers++
		}
		if run.Bucket == next.Bucket {
			ofCaller++
		}
	}
	return len(active) < maxActiveRuns && ofCaller < maxActivePerCaller && (next.IsOwner || ofMembers < maxActiveForMembers)
}

// HeldRun is a run kept in memory.
type HeldRun struct {
	UserID string `json:"userId"`
	Size   int    `json:"size"`
}

// RunsToForget returns the places of the runs to drop from memory, given oldest first. The last one was just stored and
// stays. A run is forgotten as a whole: one without its products would look like an empty shop.
func RunsToForget(held []HeldRun) []int {
	forget := []int{}
	if len(held) == 0 {
		return forget
	}
	type total struct{ runs, size int }
	var all total
	byUser := map[string]*total{}
	for _, run := range held {
		if byUser[run.UserID] == nil {
			byUser[run.UserID] = &total{}
		}
		for _, t := range []*total{&all, byUser[run.UserID]} {
			t.runs++
			t.size += run.Size
		}
	}
	gone := make([]bool, len(held))
	// forgetOldest drops a user's oldest run, or anyone's when userID is empty.
	forgetOldest := func(userID string) bool {
		for i, run := range held[:len(held)-1] {
			if gone[i] || (userID != "" && run.UserID != userID) {
				continue
			}
			gone[i], forget = true, append(forget, i)
			for _, t := range []*total{&all, byUser[run.UserID]} {
				t.runs--
				t.size -= run.Size
			}
			return true
		}
		return false
	}

	user, maxSize := held[len(held)-1].UserID, maxHeldBytesPerUser
	if user == "owner" {
		maxSize = maxHeldBytes
	}
	for mine := byUser[user]; (mine.runs > maxHeldRunsPerUser || mine.size > maxSize) && forgetOldest(user); {
	}
	for all.runs > maxHeldRuns || all.size > maxHeldBytes {
		heaviest, most := "", -1
		for i, run := range held {
			if t := byUser[run.UserID]; !gone[i] && t.size > most {
				heaviest, most = run.UserID, t.size
			}
		}
		if !forgetOldest(heaviest) && !forgetOldest("") {
			break
		}
	}
	return forget
}

// NewRun is the summary of a run that starts now.
func NewRun(plan *CatalogPullPlan, catalogID string, private bool, now string) CatalogStatusSummary {
	sum := CatalogStatusSummary{
		OK: true, CatalogID: catalogID, Status: StatusRunning, Platform: plan.InitialPlatform, Origin: plan.Origin,
		Collection: plan.Collection, Country: plan.Country, PauseMs: plan.EffectivePauseMs, CreatedAt: now, UpdatedAt: now,
	}
	if plan.Fields == "lean" {
		sum.Fields = plan.Fields
	}
	if private {
		sum.Visibility = "private"
	}
	return sum
}

// IsBaselineFor reports whether a later run of the same user is compared with this one. Private and public runs are
// never compared with each other, and a run that shrank suspiciously is no baseline.
func (s CatalogStatusSummary) IsBaselineFor(later CatalogStatusSummary) bool {
	return s.CatalogID != later.CatalogID && s.Visibility == later.Visibility && s.Origin == later.Origin &&
		s.Collection == later.Collection && s.Status == StatusComplete && s.Warning != "shrink"
}

// SyncHTTPStatus returns the HTTP status code for a synchronous catalog pull result.
// Any run that succeeded or read at least one page returns 200; a 0-page failure returns 503 for
// transient availability errors and 502 for upstream/origin rejections.
func SyncHTTPStatus(ok bool, pagesRead int, reason string) int {
	if ok || pagesRead > 0 {
		return 200
	}
	if slices.Contains([]string{"no_agents", "no_agent_connected", "time_budget_exceeded", "sleep_budget_exceeded", "rate_limited", "robots_unreachable"}, reason) {
		return 503
	}
	return 502
}
