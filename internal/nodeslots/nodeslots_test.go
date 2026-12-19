package nodeslots

import (
	"slices"
	"testing"
)

func job(mode string, urls ...string) Job {
	var requests []Request
	for _, u := range urls {
		requests = append(requests, Request{URL: u, RenderMode: mode})
	}
	return JobOf(requests, true)
}

func TestCanJoin(t *testing.T) {
	plainA, plainB, plainC := job("off", "https://a.test/1"), job("", "https://b.test/1"), job("off", "https://c.test/1")
	renderA, renderB, autoC := job("always", "https://a.test/r"), job("always", "https://b.test/r"), job("auto", "https://c.test/r")
	for _, tc := range []struct {
		name    string
		job     Job
		running []Job
		slots   int
		want    bool
	}{
		{"idle serial node", renderA, nil, 1, true},
		{"busy serial node", plainB, []Job{plainA}, 1, false},
		{"free slot", plainB, []Job{renderA}, 2, true},
		{"full node", plainC, []Job{plainA, plainB}, 2, false},
		{"same site", plainA, []Job{renderA}, 4, false},
		{"same site, other spelling", job("", "https://WWW.A.test./2"), []Job{plainA}, 4, false},
		{"batch that touches a running site", job("", "https://z.test/", "https://a.test/2"), []Job{plainA}, 4, false},
		{"second render would take the last slot", renderB, []Job{renderA}, 2, false},
		{"second render with a slot to spare", renderB, []Job{renderA}, 3, true},
		{"auto counts as a render", autoC, []Job{renderA, renderB}, 3, false},
		{"plain job next to renders", plainC, []Job{renderA, renderB}, 3, true},
	} {
		if got := tc.job.CanJoin(tc.running, tc.slots); got != tc.want {
			t.Errorf("%s: CanJoin = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestJobOf(t *testing.T) {
	if JobOf([]Request{{URL: "https://a.test/", RenderMode: "always"}}, false).MayRender {
		t.Error("a node without a browser never renders")
	}
	if !JobOf([]Request{{URL: "https://a.test/", Kind: "render"}}, true).MayRender {
		t.Error("kind render must count as a render")
	}
	first, second := Request{URL: "https://a.test/", Interacts: true, SessionID: "s1"}, Request{URL: "https://b.test/", Interacts: true, SessionID: "s1"}
	if JobOf([]Request{second}, true).CanJoin([]Job{JobOf([]Request{first}, true)}, 4) {
		t.Error("two turns of one browser session must not overlap")
	}
	if got := JobOf([]Request{{URL: "not an address"}, {URL: "https://a.test/1"}, {URL: "https://www.a.test/2"}}, true).Keys; !slices.Equal(got, []string{"site:a.test"}) {
		t.Errorf("keys = %v", got)
	}
}

func TestStartable(t *testing.T) {
	a, a2, b, c := job("", "https://a.test/1"), job("", "https://a.test/2"), job("", "https://b.test/"), job("", "https://c.test/")
	ab := job("", "https://a.test/3", "https://b.test/3")
	for _, tc := range []struct {
		name             string
		running, waiting []Job
		slots            int
		want             []int
	}{
		{"in order up to the slots", nil, []Job{a, b, c}, 2, []int{0, 1}},
		{"same site waits, others pass", nil, []Job{a, a2, b}, 3, []int{0, 2}},
		{"nothing overtakes a waiting job for its site", []Job{a}, []Job{ab, b, c}, 4, []int{2}},
		{"full", []Job{a}, []Job{b}, 1, []int{}},
	} {
		if got := Startable(tc.running, tc.waiting, tc.slots); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestAnnounced(t *testing.T) {
	for raw, want := range map[string]int{"": 0, "0": 0, "-1": 0, "2.5": 0, "abc": 0, " 3 ": 3, "4": 4, "99": 4, "99999999999999999999": 4} {
		if got := Announced(raw); got != want {
			t.Errorf("Announced(%q) = %d, want %d", raw, got, want)
		}
	}
	if Clamp(0) != 1 || Clamp(99) != MaxJobs {
		t.Error("Clamp does not bound")
	}
}
