package websearch

import (
	"reflect"
	"slices"
	"testing"
)

func answer(id string, urls ...string) Answer {
	a := Answer{Provider: id}
	for _, u := range urls {
		a.Items = append(a.Items, Item{URL: u})
	}
	return a
}

func TestNext(t *testing.T) {
	failed := Answer{Provider: "ceramic", Failed: true}
	one := []string{"https://a.test/"}
	waterfall := Plan{Mode: "waterfall", Phases: [][]string{{"serper"}, {"brave"}}, Fallback: []string{"tavily"}, MinSatisfiedHits: 2}
	rrf := Plan{Mode: "rrf", Phases: [][]string{{"serper", "brave"}, {"ceramic"}, {"cloudflare"}}, MinSatisfiedHits: 1, SkipCloudflareUnlessCeramicFailed: true}
	for _, tc := range []struct {
		name    string
		plan    Plan
		step    int
		answers []Answer
		want    []string
	}{
		{"first phase", waterfall, 0, nil, []string{"serper"}},
		{"too few hits", waterfall, 1, []Answer{answer("serper", one...)}, []string{"brave"}},
		{"enough hits", waterfall, 1, []Answer{answer("serper", "https://a.test/", "https://b.test/")}, nil},
		{"the same hit twice counts once", waterfall, 2, []Answer{answer("serper", one...), answer("brave", one...)}, []string{"tavily"}},
		{"nothing after the fallback", waterfall, 3, nil, nil},
		{"all phases run together with enough hits", rrf, 1, []Answer{answer("serper", one...)}, []string{"ceramic"}},
		{"Cloudflare is left out", rrf, 2, []Answer{answer("ceramic")}, nil},
		{"unless Ceramic failed", rrf, 2, []Answer{failed}, []string{"cloudflare"}},
	} {
		if got, _ := tc.plan.Next(tc.step, tc.answers, Filters{}); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSourcesOf(t *testing.T) {
	keys := Plan{CacheKeys: map[string]string{"serper": "k1", "brave": "k2"}}
	hit, other := answer("serper", "https://a.test/"), answer("brave", "https://b.test/")
	stored := hit
	stored.Cached = true
	for _, tc := range []struct {
		name string
		in   SourcesInput
		want Sources
	}{
		{"nothing", SourcesInput{}, Sources{[]string{}, "bypass", false}},
		{"no cache", SourcesInput{Plan: keys, Answers: []Answer{hit}}, Sources{[]string{"serper"}, "bypass", false}},
		{"miss", SourcesInput{Plan: keys, Caching: true, Answers: []Answer{hit}, Collections: []string{"collection:docs"}},
			Sources{[]string{"serper", "collection:docs"}, "miss", false}},
		{"hit", SourcesInput{Plan: keys, Caching: true, CacheName: "cache:d1", Answers: []Answer{stored}}, Sources{[]string{"cache:d1(serper)"}, "hit", true}},
		{"partial", SourcesInput{Plan: keys, Caching: true, CacheName: "cache:d1", Answers: []Answer{stored, other}, Maps: []string{"edge-map:n1"}},
			Sources{[]string{"edge-map:n1", "cache:d1(serper)", "brave"}, "partial", true}},
		{"without hits the map says it all", SourcesInput{Answers: []Answer{answer("serper")}, Maps: []string{"edge-map:n1"}},
			Sources{[]string{"edge-map:n1"}, "bypass", false}},
		{"no source had hits", SourcesInput{Plan: Plan{CanEdgeMap: true}, Answers: []Answer{answer("serper"), {Provider: "brave", Failed: true}}},
			Sources{[]string{"serper"}, "bypass", false}},
	} {
		if got := SourcesOf(tc.in); !reflect.DeepEqual(append([]string{}, got.Via...), tc.want.Via) || got.Cache != tc.want.Cache || got.Cached != tc.want.Cached {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestMonthCap(t *testing.T) {
	for raw, want := range map[string]float64{"": 0, " 5 ": 5, "0.5": 0.5, "-1": 0, "x": 0, "Inf": 0, "NaN": 0} {
		if got := monthCap(raw); got != want {
			t.Errorf("monthCap(%q) = %v, want %v", raw, got, want)
		}
	}
}
