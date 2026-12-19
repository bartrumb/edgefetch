package catalog

import (
	"fmt"
	"slices"
	"testing"
)

func TestHasRoom(t *testing.T) {
	runs := func(members, owners int) (out []ActiveRun) {
		for i := range members {
			out = append(out, ActiveRun{Bucket: fmt.Sprint("m", i)})
		}
		for i := range owners {
			out = append(out, ActiveRun{Bucket: fmt.Sprint("o", i), IsOwner: true})
		}
		return out
	}
	for _, tc := range []struct {
		name   string
		active []ActiveRun
		next   ActiveRun
		want   bool
	}{
		{"idle", nil, ActiveRun{Bucket: "a"}, true},
		{"third of one caller", []ActiveRun{{Bucket: "a"}, {Bucket: "a"}}, ActiveRun{Bucket: "a"}, false},
		{"member when members have their share", runs(6, 0), ActiveRun{Bucket: "a"}, false},
		{"owner when members have their share", runs(6, 0), ActiveRun{Bucket: "owner", IsOwner: true}, true},
		{"owner when all is taken", runs(6, 2), ActiveRun{Bucket: "owner", IsOwner: true}, false},
	} {
		if got := HasRoom(tc.active, tc.next); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

func TestRunsToForget(t *testing.T) {
	many := func(n int, user func(i int) string, size int) (out []HeldRun) {
		for i := range n {
			out = append(out, HeldRun{user(i), size})
		}
		return out
	}
	one := func(int) string { return "u" }
	for _, tc := range []struct {
		name string
		held []HeldRun
		want []int
	}{
		{"nothing held", nil, []int{}},
		{"room for all", many(32, one, 1), []int{}},
		{"too many of one user", many(34, one, 1), []int{0, 1}},
		{"too large for a member", []HeldRun{{"u", 5 << 20}, {"u", 5 << 20}}, []int{0}},
		{"not too large for the owner", []HeldRun{{"owner", 5 << 20}, {"owner", 5 << 20}}, []int{}},
		{"the run just stored stays", []HeldRun{{"u", 40 << 20}}, []int{}},
		{"the heaviest user gives way", []HeldRun{{"a", 1 << 20}, {"owner", 20 << 20}, {"owner", 6 << 20}, {"b", 7 << 20}}, []int{1}},
		{"too many of all users", many(257, func(i int) string { return fmt.Sprint(i) }, 1), []int{0}},
	} {
		if got := RunsToForget(tc.held); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestIsBaselineFor(t *testing.T) {
	run := CatalogStatusSummary{CatalogID: "cat_1", Origin: "https://a.test", Status: StatusComplete}
	later := CatalogStatusSummary{CatalogID: "cat_2", Origin: "https://a.test", Status: StatusRunning}
	if !run.IsBaselineFor(later) {
		t.Error("a complete run of the same shop is the baseline")
	}
	for name, change := range map[string]func(r *CatalogStatusSummary){
		"itself":      func(r *CatalogStatusSummary) { r.CatalogID = "cat_2" },
		"other shop":  func(r *CatalogStatusSummary) { r.Origin = "https://b.test" },
		"collection":  func(r *CatalogStatusSummary) { r.Collection = "sale" },
		"private":     func(r *CatalogStatusSummary) { r.Visibility = "private" },
		"partial":     func(r *CatalogStatusSummary) { r.Status = StatusPartial },
		"shrank once": func(r *CatalogStatusSummary) { r.Warning = "shrink" },
	} {
		other := run
		if change(&other); other.IsBaselineFor(later) {
			t.Errorf("%s: must not be a baseline", name)
		}
	}
}
