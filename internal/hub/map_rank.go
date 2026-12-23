package hub

import (
	"cmp"
	"slices"
	"sort"
	"strings"
)

// mapRanking orders the entries of a map.
type mapRanking struct {
	search     string
	rootLocale string
	// subpaths holds the mapped subpath in lower case, on the mapped host and on the hosts that stand for it. It is empty
	// when the whole site is mapped.
	subpaths []string
}

func (m *siteMap) ranking() mapRanking {
	r := mapRanking{search: m.opts.search, rootLocale: extractURLLocalePrefix(jsPathname(m.root))}
	if m.subpath == "" {
		return r
	}
	r.subpaths = append(r.subpaths, strings.ToLower(m.origin+m.subpath))
	if m.movedTo != nil {
		moved := m.subpath
		if p := jsPathname(m.movedTo); p != "/" {
			moved = strings.TrimRight(p, "/")
		}
		if moved != "" {
			r.subpaths = append(r.subpaths, strings.ToLower(jsOrigin(m.movedTo)+moved))
		}
	}
	if m.brandComHost != "" {
		r.subpaths = append(r.subpaths, strings.ToLower("https://"+m.brandComHost+m.subpath))
	}
	return r
}

func (r mapRanking) underSubpath(pageURL string) bool {
	lower := strings.ToLower(pageURL)
	return slices.ContainsFunc(r.subpaths, func(p string) bool { return lower == p || strings.HasPrefix(lower, p+"/") })
}

func (r mapRanking) quality(pageURL string) int {
	return scoreMapURLQuality(pageURL, r.rootLocale, r.search)
}

// rankedEntries returns the entries that the caller's filters keep, best first.
func (m *siteMap) rankedEntries() []*mapEntry {
	rank := m.ranking()
	filterPaths := !m.opts.includePaths.Empty() || !m.opts.excludePaths.Empty()
	items := make([]*mapEntry, 0, m.found.size())
	for _, key := range m.found.liveKeys() {
		e := m.found.get(key)
		if len(rank.subpaths) > 0 && !m.opts.includeOutsidePath && !rank.underSubpath(e.URL) {
			continue
		}
		if filterPaths {
			u, ok := jsParseURL(e.URL, "")
			if !ok || !pathAllowed(u, m.opts.includePaths, m.opts.excludePaths, m.opts.regexOnFullURL) {
				continue
			}
		}
		items = append(items, e)
	}
	if m.opts.search != "" {
		return rank.searchEntries(items)
	}
	rank.sortByQuality(items)
	return items
}

// sortByQuality puts the pages under the mapped subpath first, then the root page, then the better-looking URLs. URLs sort
// by plain byte order where the Cloudflare hub uses localeCompare; they agree on ASCII URLs.
func (r mapRanking) sortByQuality(items []*mapEntry) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if len(r.subpaths) > 0 {
			if au, bu := r.underSubpath(a.URL), r.underSubpath(b.URL); au != bu {
				return au
			}
			if as, bs := a.Source == "seed", b.Source == "seed"; as != bs {
				return as
			}
		}
		if qa, qb := r.quality(a.URL), r.quality(b.URL); qa != qb {
			return qa > qb
		}
		return a.URL < b.URL
	})
}

// searchEntries returns the entries that match the search, best first. If any entry matches all the terms or at least two
// of them, entries that match only one are left out.
func (r mapRanking) searchEntries(items []*mapEntry) []*mapEntry {
	terms := reMapTokenRun.FindAllString(strings.ToLower(r.search), -1)
	type match struct {
		entry       *mapEntry
		hits, score int
	}
	var all, strong []match
	for _, e := range items {
		hits, score := r.matchEntry(e, terms)
		if hits == 0 {
			continue
		}
		all = append(all, match{e, hits, score})
		if len(terms) <= 1 || hits >= 2 {
			strong = append(strong, match{e, hits, score})
		}
	}
	if len(strong) > 0 {
		all = strong
	}
	slices.SortStableFunc(all, func(a, b match) int {
		return cmp.Or(
			cmp.Compare(b.score, a.score),
			cmp.Compare(jsLen(a.entry.URL), jsLen(b.entry.URL)),
			cmp.Compare(a.entry.URL, b.entry.URL),
		)
	})
	out := make([]*mapEntry, 0, len(all))
	for _, x := range all {
		cp := *x.entry
		cp.Score = x.score
		out = append(out, &cp)
	}
	return out
}

// matchEntry counts the terms that an entry contains, and scores it by where they are and how good the page looks.
func (r mapRanking) matchEntry(e *mapEntry, terms []string) (hits, score int) {
	pathAndQuery := e.URL
	if u, ok := jsParseURL(e.URL, ""); ok {
		pathAndQuery = jsPathname(u) + " " + jsSearch(u)
	}
	urlTokens, titleTokens, descTokens := tokenizeMapSegment(pathAndQuery), tokenizeMapSegment(e.Title), tokenizeMapSegment(e.Description)
	for _, t := range terms {
		inURL, exactURL := matchesWholeMapToken(urlTokens, t)
		inTitle, exactTitle := matchesWholeMapToken(titleTokens, t)
		inDesc, exactDesc := matchesWholeMapToken(descTokens, t)
		if !inURL && !inTitle && !inDesc {
			continue
		}
		hits++
		switch {
		case exactURL:
			score += 6
		case exactTitle:
			score += 3
		case exactDesc:
			score += 2
		}
	}
	score += hits*20 + r.quality(e.URL)
	if r.underSubpath(e.URL) {
		score += 100
	}
	if len(terms) == 1 {
		lower := strings.ToLower(e.URL)
		if strings.HasSuffix(lower, "/"+terms[0]+"/") || strings.HasSuffix(lower, "/"+terms[0]) {
			score += 5
		}
	}
	if e.Title != "" {
		score += 2
	}
	return hits, score
}
