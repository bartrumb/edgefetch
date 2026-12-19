package websearch

import (
	"slices"
	"strconv"
	"strings"
)

// Answer is how one provider answered during a search.
type Answer struct {
	Provider string `json:"provider"`
	Items    []Item `json:"items"`
	Failed   bool   `json:"failed"`
	Cached   bool   `json:"cached"`
}

func goodLists(answers []Answer) []List {
	lists := []List{}
	for _, a := range answers {
		if !a.Failed {
			lists = append(lists, List{Provider: a.Provider, Items: a.Items})
		}
	}
	return lists
}

// Next returns the providers to ask together now, and the step to pass when they have answered. Start at step 0. No
// providers means that the search is done with them: a waterfall stops as soon as enough hits match, and the fallback
// only runs when too few do.
func (p Plan) Next(step int, answers []Answer, filters Filters) (ids []string, next int) {
	isThin := func() bool { return CountMatching(goodLists(answers), filters) < p.MinSatisfiedHits }
	for ; step < len(p.Phases); step++ {
		if p.Mode == "waterfall" && len(answers) > 0 && !isThin() {
			return nil, step
		}
		ids := slices.Clone(p.Phases[step])
		ceramicFailed := slices.ContainsFunc(answers, func(a Answer) bool { return a.Provider == "ceramic" && a.Failed })
		if p.SkipCloudflareUnlessCeramicFailed && !ceramicFailed {
			ids = slices.DeleteFunc(ids, func(id string) bool { return id == "cloudflare" })
		}
		if len(ids) > 0 {
			return ids, step + 1
		}
	}
	if step == len(p.Phases) && len(p.Fallback) > 0 && isThin() {
		return p.Fallback, step + 1
	}
	return nil, step
}

// HasEnough reports whether a search with this many matching hits need not wait long for a slow site map.
func HasEnough(matching, maxResults int) bool { return matching >= min(3, maxResults) }

// SourcesInput is what the sources of one search gave.
type SourcesInput struct {
	Plan        Plan     `json:"plan"`
	Filters     Filters  `json:"filters"`
	Answers     []Answer `json:"answers"`
	Maps        []string `json:"maps"`        // the site maps that had hits
	Collections []string `json:"collections"` // and the collections
	Caching     bool     `json:"caching"`     // provider lists may come from, and go to, the cache
	CacheName   string   `json:"cacheName"`   // of the hub's cache, as replies show it
}

// Sources names where the hits of a search came from.
type Sources struct {
	Via []string `json:"via"`
	// Cache is bypass, miss, partial or hit.
	Cache string `json:"cache"`
	// Cached is set when hits from the cache are among the results.
	Cached bool `json:"cached"`
}

// SourcesOf names the sources that helped, or those that were asked when none did.
func SourcesOf(in SourcesInput) Sources {
	var cached, external, asked []string
	missed := false
	for _, a := range in.Answers {
		missed = missed || (!a.Cached && in.Plan.CacheKeys[a.Provider] != "")
		if a.Failed {
			continue
		}
		asked = append(asked, a.Provider)
		if a.Cached {
			cached = append(cached, a.Provider)
		} else if !in.Plan.CanEdgeMap || CountMatching(goodLists([]Answer{a}), in.Filters) > 0 {
			external = append(external, a.Provider)
		}
	}
	cacheLabel := ""
	if len(cached) > 0 {
		cacheLabel = in.CacheName + "(" + strings.Join(cached, "+") + ")"
		external = slices.Insert(external, 0, cacheLabel)
	}

	via := slices.Clone(in.Maps)
	if CountMatching(goodLists(in.Answers), in.Filters) > 0 {
		via = append(via, external...)
	}
	via = append(via, in.Collections...)
	if len(via) == 0 {
		via = append(via, external...)
	}
	if len(via) == 0 {
		via = append([]string{}, asked...)
	}

	out := Sources{Via: via, Cache: "bypass", Cached: cacheLabel != "" && slices.Contains(via, cacheLabel)}
	if in.Caching {
		switch {
		case len(cached) == 0:
			out.Cache = "miss"
		case missed:
			out.Cache = "partial"
		default:
			out.Cache = "hit"
		}
	}
	return out
}

// monthCap reads an operator's monthly budget for a provider. 0 means that there is none.
func monthCap(raw string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || !(v > 0 && v < 1e12) {
		return 0
	}
	return v
}
