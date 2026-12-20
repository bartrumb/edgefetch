package fleet

import (
	"reflect"
	"slices"
	"testing"
)

func site(name string) Job   { return Job{Keys: []string{"site:" + name}} }
func render(name string) Job { return Job{Keys: []string{"site:" + name}, MayRender: true} }

func TestAdmit(t *testing.T) {
	for _, tc := range []struct {
		name             string
		running, waiting []Job
		maxJobs          int
		want             []int
	}{
		{"nothing waits", nil, nil, 4, []int{}},
		{"one slot", nil, []Job{site("a"), site("b")}, 1, []int{0}},
		{"one slot may render", nil, []Job{render("a")}, 1, []int{0}},
		{"full", []Job{site("a")}, []Job{site("b")}, 1, []int{}},
		{"different sites", nil, []Job{site("a"), site("b"), site("c")}, 2, []int{0, 1}},
		{"same site runs", []Job{site("a")}, []Job{site("a"), site("b")}, 4, []int{1}},
		{"same site waits", nil, []Job{site("a"), site("a"), site("b")}, 4, []int{0, 2}},
		{"a slot stays free of renders", nil, []Job{render("a"), render("b"), site("c")}, 2, []int{0, 2}},
		{
			"nobody overtakes a job with the same key", []Job{site("a")},
			[]Job{{Keys: []string{"site:a", "site:b"}}, site("b"), site("c")}, 4,
			[]int{2},
		},
	} {
		if got := Admit(tc.running, tc.waiting, tc.maxJobs); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: Admit = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestChoose(t *testing.T) {
	node := func(id string, lastJobAt int64, maxJobs int, jobs ...Job) Node {
		return Node{Candidate: Candidate{SiteID: id, LastJobAt: lastJobAt}, MaxJobs: maxJobs, Jobs: jobs}
	}
	withBrowser := func(n Node) Node { n.Capabilities = []string{BrowserCapability}; return n }
	for _, tc := range []struct {
		name   string
		job    Job
		nodes  []Node
		pinned string
		want   string
		starts bool
		pin    string
	}{
		{"used longest ago", site("x"), []Node{node("a", 20, 1), node("b", 10, 1)}, "", "b", true, "b"},
		{"pinned", site("x"), []Node{node("a", 20, 1), node("b", 10, 1)}, "a", "a", true, "a"},
		{"pinned node is gone", site("x"), []Node{node("a", 20, 1), node("b", 10, 1)}, "c", "b", true, "b"},
		{"pinned node is full: go elsewhere, stay pinned", site("x"), []Node{node("a", 0, 1, site("y")), node("b", 10, 1)}, "a", "b", true, "a"},
		{"all full: wait at the pinned node", site("x"), []Node{node("a", 20, 1, site("y")), node("b", 10, 1, site("z"))}, "a", "a", false, "a"},
		{"all full, pinned node has a longer line", site("x"), []Node{node("a", 0, 1, site("y"), site("z")), node("b", 10, 1, site("z"))}, "a", "b", false, "a"},
		{"least loaded for its size", site("x"), []Node{node("a", 0, 2, site("y")), node("b", 10, 4, site("z"))}, "", "b", true, "b"},
		{"same site runs there", site("x"), []Node{node("a", 0, 4, site("x")), node("b", 10, 1)}, "a", "b", true, "a"},
		{"last free slot is not for a render", render("x"), []Node{withBrowser(node("a", 0, 2, render("y"))), node("b", 10, 1, site("z"))}, "", "a", false, "a"},
		{"without a browser it is no render", render("x"), []Node{node("a", 0, 2, render("y"))}, "", "a", true, "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Choose(tc.job, tc.nodes, tc.pinned)
			if !ok || got.Node.SiteID != tc.want || got.Starts != tc.starts || got.Pin != tc.pin {
				t.Errorf("got %s starts=%v pin=%s (%v), want %s starts=%v pin=%s", got.Node.SiteID, got.Starts, got.Pin, ok, tc.want, tc.starts, tc.pin)
			}
		})
	}
	if _, ok := Choose(site("x"), nil, "a"); ok {
		t.Error("Choose found a node where there is none")
	}
}

func TestHelloIsCleaned(t *testing.T) {
	got, err := ParseHello([]byte(`{"arch":" AMD64 ","version":"v2.9.4","goVersion":"go1.27.5","browserVersion":"Chromium 140 (x)",
		"browserSandbox":true,"trackerListVersion":"V20261201","publicIp":"8.8.8.8, 10.0.0.1",
		"capabilities":["Browser-v1","browser-v1","no spaces","pdf-v1"],"maxJobs":"3"}`))
	want := Hello{Arch: "amd64", Version: "2.9.4", GoVersion: "go1.27.5", BrowserVersion: "Chromium 140 (x)",
		BrowserSandbox: "on", TrackerListVersion: "20261201", PublicIP: "8.8.8.8",
		Capabilities: []string{"browser-v1", "pdf-v1"}, MaxJobs: 3, Relay: true}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v (%v)\nwant %+v", got, err, want)
	}

	got, err = ParseHello([]byte(`{"arch":"<b>","version":"1 2","goVersion":"rust","browserVersion":"<script>","browserSandbox":"bogus",
		"publicIp":"bad host!","capabilities":["<x>"],"maxJobs":1.5}`))
	if err != nil || !reflect.DeepEqual(got, Hello{}) {
		t.Errorf("nonsense was kept: %+v (%v)", got, err)
	}
	if _, err := ParseHello([]byte("{")); err == nil {
		t.Error("broken JSON was accepted")
	}
}

func TestAnnouncedMaxJobsIsClamped(t *testing.T) {
	for raw, want := range map[string]Count{
		"": 0, "0": 0, "-3": 0, "abc": 0, "1.5": 0, "1": 1, " 3 ": 3, "4": 4, "5": 4, "999999999999999999999999": 4,
	} {
		if got := (Hello{MaxJobs: ReadCount(raw)}).Clean().MaxJobs; got != want {
			t.Errorf("maxJobs %q = %d, want %d", raw, got, want)
		}
	}
	if got := ClampMaxJobs(0); got != 1 {
		t.Errorf("a node that announces nothing gets %d jobs, want 1", got)
	}
}

func TestNodesThatCanAnswerWholeRequests(t *testing.T) {
	var relays []string
	for _, version := range []string{"2.9.3", "2.9.4-rc.1", "v2.9.4", "2.10.0", "3.0.0-beta.1", "2.9", "dev", ""} {
		if (Hello{Version: version}).Clean().Relay {
			relays = append(relays, version)
		}
	}
	if want := []string{"v2.9.4", "2.10.0", "3.0.0-beta.1"}; !slices.Equal(relays, want) {
		t.Errorf("relays = %v, want %v", relays, want)
	}
}
