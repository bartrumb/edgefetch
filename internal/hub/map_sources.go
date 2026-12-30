package hub

import (
	"cmp"
	"context"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// mapSourceReport is one discovery source in a map answer.
type mapSourceReport struct {
	Source    string `json:"source"`
	URL       string `json:"url"`
	Status    int    `json:"status"`
	Outcome   string `json:"outcome"`
	URLsFound int    `json:"urlsFound"`
	Cached    bool   `json:"cached,omitempty"`
}

// mapItem is a fetched discovery document (a crawl.Result) or a cached probe miss.
type mapItem struct {
	URL          string
	Status       int
	Outcome      string
	Body         string
	BodyEncoding string
	FinalURL     string
	Cached       bool
}

func mapItemFromResult(r crawl.Result) *mapItem {
	return &mapItem{URL: r.URL, Status: r.Status, Outcome: string(r.Outcome), Body: r.Body, BodyEncoding: r.BodyEncoding, FinalURL: r.FinalURL}
}

func mapSeedRequest(id, rawURL, kind, accept string) crawl.Request {
	k := classify.KindText
	if kind == "page" {
		k = classify.KindPage
	}
	return crawl.Request{ID: id, URL: rawURL, Kind: k, Accept: accept}
}

// seedRequests lists the documents that a map starts from.
func (m *siteMap) seedRequests() []crawl.Request {
	var reqs []crawl.Request
	if !m.opts.sitemapOnly {
		reqs = append(reqs, mapSeedRequest("home", m.rootURL, "page", ""))
		if m.repoPrefix == "" && !m.wikipedia {
			reqs = append(reqs, mapSeedRequest("llms", m.origin+"/llms.txt", "text", "text/plain"))
			if m.subLlmsURL != "" {
				reqs = append(reqs, mapSeedRequest("llms-sub", m.subLlmsURL, "text", "text/plain"))
			}
		}
	}
	switch {
	case m.opts.ignoreSitemap || m.repoPrefix != "":
	case !m.wikipedia:
		reqs = append(reqs,
			mapSeedRequest("robots", m.origin+"/robots.txt", "text", "text/plain"),
			mapSeedRequest("sitemap", m.origin+"/sitemap.xml", "text", "application/xml"),
			mapSeedRequest("sitemap-index", m.origin+"/sitemap-index.xml", "text", "application/xml"),
		)
	case m.cachedWikiURLs == nil:
		reqs = append(reqs, mapSeedRequest("wiki-sitemap", m.wikiSitemapURL(), "text", "application/xml"))
	}
	return reqs
}

func (m *siteMap) wikiSitemapURL() string { return m.origin + "/w/rest.php/site/v1/sitemap/0" }

// fetchSeeds requests the seed documents, except those that were missing a short time ago. Those are reported as a live
// 404 would be, plus `cached: true`.
func (m *siteMap) fetchSeeds(ctx context.Context) (via string, status int, ok bool) {
	var reqs []crawl.Request
	missing := map[string]*mapItem{}
	now := time.Now()
	for _, rq := range m.seedRequests() {
		if mapProbeIDs[rq.ID] {
			if missStatus, hit := mapProbeMisses.get(rq.URL, now); hit {
				missing[rq.ID] = &mapItem{URL: rq.URL, Status: missStatus, Outcome: "skip", Cached: true}
				continue
			}
		}
		reqs = append(reqs, rq)
	}
	if len(reqs) > 0 {
		if via, status, ok := m.dispatchSeeds(ctx, reqs); !ok {
			return via, status, false
		}
	}
	for _, r := range m.seedResults {
		if r.ID != "" {
			m.seeds[r.ID] = mapItemFromResult(r)
		}
	}
	if !m.opts.ephemeral {
		for _, rq := range reqs {
			if it := m.seeds[rq.ID]; mapProbeIDs[rq.ID] && it != nil && (it.Status == 404 || it.Status == 410) {
				mapProbeMisses.set(rq.URL, it.Status, time.Now())
			}
		}
	}
	maps.Copy(m.seeds, missing)
	return "", 0, true
}

// dispatchSeeds sends the requests to a node, and to the container if no node of an "auto" target tried any of them.
func (m *siteMap) dispatchSeeds(ctx context.Context, reqs []crawl.Request) (via string, status int, ok bool) {
	call := crawl.FetchCall{
		MaxSeconds: 30,
		Options:    crawl.Options{IncludeBody: true, RespectRobots: crawl.Bool(m.opts.respectRobots), PauseMs: 1000, PauseJitterMs: 200},
		Requests:   reqs,
	}
	if m.opts.fast {
		call.MaxSeconds = 10
	}
	rep, via, st, err := m.h.deps.DispatchFetch(ctx, call, m.opts.target, m.opts.site, m.hdr)
	if err != nil || (st != 0 && st != http.StatusOK) {
		return via, firstPositiveStatus(st, http.StatusServiceUnavailable), false
	}
	m.via, m.seedResults = via, rep.Results
	tried := slices.ContainsFunc(rep.Results, func(r crawl.Result) bool {
		return r.Outcome != "not_tried" && (r.Status != 0 || r.Outcome != "")
	})
	if m.opts.target == "auto" && !tried {
		if rep, via, st, err := m.h.deps.DispatchFetch(ctx, call, "container", m.opts.site, m.hdr); err == nil && (st == 0 || st == http.StatusOK) {
			m.via, m.seedResults = via, rep.Results
		}
	}
	return m.via, http.StatusOK, true
}

// followMovedRoot widens the scope to the host that the root URL redirects to, unless other sites share that host.
func (m *siteMap) followMovedRoot() {
	home := m.seeds["home"]
	if home == nil || home.Outcome != "ok" || strings.TrimSpace(home.FinalURL) == "" {
		return
	}
	u, _ := m.h.mapValidateRootURL(home.FinalURL)
	if u == nil {
		return
	}
	host := trimHostDots(jsHostname(u))
	if host == "" || host == m.host || extract.IsPublicOrPrivateSuffix(host) || isSharedMultiTenantHost(host) {
		return
	}
	m.movedTo, m.movedHost = u, jsHostname(u)
	m.movedHostShared = extract.HasPrivateSharedHostingSuffix(m.movedHost)
}

// brandComHostOf returns `<brand>.com` for a site on another suffix: `.sh`, `.io` and `.dev` sites often list that twin
// in their own sitemap and llms.txt.
func brandComHostOf(host string) string {
	if extract.HasPrivateSharedHostingSuffix(host) || extract.IsPublicOrPrivateSuffix(host) || isSharedMultiTenantHost(host) {
		return ""
	}
	registrable := extract.GetRegistrableDomain(host)
	if registrable == "" || strings.HasSuffix(registrable, ".com") {
		return ""
	}
	brand, _, _ := strings.Cut(registrable, ".")
	twin := brand + ".com"
	if jsLen(brand) < 3 || !reMapSameBrandLabel.MatchString(brand) || extract.IsPublicOrPrivateSuffix(twin) || isSharedMultiTenantHost(twin) {
		return ""
	}
	return twin
}

// servedFrom returns the address that a document came from: its final URL, or requested if it has none. It returns nil
// if the document has no usable body or came from a host outside the map.
func (m *siteMap) servedFrom(item *mapItem, requested string) *url.URL {
	if item.Outcome != "ok" || item.Body == "" {
		return nil
	}
	if strings.TrimSpace(item.FinalURL) == "" {
		u, _ := jsParseURL(requested, "")
		return u
	}
	u, _ := m.h.mapValidateRootURL(item.FinalURL)
	if u == nil || !m.inScope(jsHostname(u), true) {
		return nil
	}
	return u
}

// report notes in the answer what one source returned.
func (m *siteMap) report(source, requested string, item *mapItem, urlsFound int) {
	m.sources = append(m.sources, mapSourceReport{Source: source, URL: requested, Status: item.Status, Outcome: item.Outcome, URLsFound: urlsFound, Cached: item.Cached})
}

func (m *siteMap) addRoot() {
	root, host := m.rootURL, m.host
	if m.movedTo != nil {
		root, host = m.movedTo.String(), m.movedHost
	}
	m.add(mapCandidate{url: root, source: "seed", base: root, sourceHost: host})
}

func (m *siteMap) readHomepage() {
	item := m.seeds["home"]
	if item == nil {
		return
	}
	seen := map[string]bool{}
	if from := m.servedFrom(item, m.rootURL); from != nil {
		base := from.String()
		titles := extract.ExtractAnchorTitlesFromHTML(item.Body, base)
		links := extract.ExtractHTMLDocumentFull(item.Body, extract.FullExtractOptions{BaseURL: base, IncludeImages: true}).Links
		if len(links) == 0 {
			links, _, _, _ = extract.ExtractMarkdownLinksImagesAndMeta(item.Body, base, false)
		}
		for _, l := range links {
			if key := m.add(mapCandidate{url: l, title: titles[l], source: "homepage", base: base, sourceHost: jsHostname(from)}); key != "" {
				seen[key] = true
			}
		}
	}
	m.report("homepage", m.rootURL, item, len(seen))
}

func (m *siteMap) readLlmsTxt() {
	m.readLlmsFile("llms", "llms.txt", m.origin+"/llms.txt")
	if m.subLlmsURL != "" {
		m.readLlmsFile("llms-sub", "subpath-llms.txt", m.subLlmsURL)
	}
}

func (m *siteMap) readLlmsFile(id, source, requested string) {
	item := m.seeds[id]
	if item == nil {
		return
	}
	seen := map[string]bool{}
	if from := m.servedFrom(item, requested); from != nil {
		base := from.String()
		if doc, ok := extract.ParseLlmsTxt(item.Body, base); ok && doc != nil {
			for _, l := range doc.Links {
				description := l.Section + l.Notes
				if l.Section != "" && l.Notes != "" {
					description = l.Section + " — " + l.Notes
				}
				if key := m.add(mapCandidate{url: l.URL, title: l.Title, description: description, source: source, base: base, sourceHost: jsHostname(from)}); key != "" {
					seen[key] = true
				}
			}
		}
	}
	m.report(source, requested, item, len(seen))
}

// readRobots queues the sitemaps that robots.txt names. The two standard addresses are requested anyway.
func (m *siteMap) readRobots() {
	item := m.seeds["robots"]
	if item == nil {
		return
	}
	count := 0
	if from := m.servedFrom(item, m.origin+"/robots.txt"); from != nil {
		host, origin := jsHostname(from), jsOrigin(from)
		standard := []string{m.origin + "/sitemap.xml", m.origin + "/sitemap-index.xml", origin + "/sitemap.xml", origin + "/sitemap-index.xml"}
		for _, named := range extractRobotsSitemaps(item.Body, origin, m.check) {
			u, sitemap, ok := m.check(named)
			if !ok {
				continue
			}
			brandTwin := m.isBrandTwin(jsHostname(u), host, true)
			if !brandTwin && !inSourceScope(jsHostname(u), host, true) {
				continue
			}
			count++
			if !brandTwin && !slices.Contains(standard, sitemap) {
				m.queueSitemap(sitemap)
			}
		}
	}
	m.report("robots.txt", m.origin+"/robots.txt", item, count)
}

func (m *siteMap) queueSitemap(u string) {
	if !m.childSeen[u] {
		m.childSeen[u] = true
		m.childSitemaps = append(m.childSitemaps, u)
	}
}

// queueIndexed queues the sitemaps that a `<sitemapindex>` names and returns how many are in scope.
func (m *siteMap) queueIndexed(locs []string, from *url.URL) int {
	count := 0
	for _, loc := range locs {
		resolved, ok := jsParseURL(loc, jsOrigin(from))
		if !ok {
			continue
		}
		u, sitemap, ok := m.check(resolved.String())
		if !ok || !inSourceScope(jsHostname(u), jsHostname(from), true) {
			continue
		}
		m.queueSitemap(sitemap)
		count++
	}
	return count
}

// addLocs adds the pages of a sitemap. It returns their keys, with repeats, and how many different ones there are.
func (m *siteMap) addLocs(locs []string, base, sourceHost string) (keys []string, distinct int) {
	seen := map[string]bool{}
	for _, loc := range locs {
		if key := m.add(mapCandidate{url: loc, source: "sitemap", base: base, sourceHost: sourceHost}); key != "" {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	return keys, len(seen)
}

func (m *siteMap) parseSitemap(item *mapItem, from *url.URL) (isIndex bool, locs []string) {
	return parseSitemapXML(decodeXMLOrGzipBody(item.Body, item.BodyEncoding, from.String()), m.check)
}

// readSitemap adds the pages of a sitemap, or queues the sitemaps of an index. keys is nil for an index.
func (m *siteMap) readSitemap(item *mapItem, requested string) (keys []string, count int) {
	from := m.servedFrom(item, requested)
	if from == nil {
		return nil, 0
	}
	isIndex, locs := m.parseSitemap(item, from)
	if isIndex {
		return nil, m.queueIndexed(locs, from)
	}
	return m.addLocs(locs, jsOrigin(from), jsHostname(from))
}

func (m *siteMap) readWikipediaSitemap() {
	if m.cachedWikiURLs != nil {
		_, count := m.addLocs(m.cachedWikiURLs, m.origin, m.host)
		m.report("wikipedia-sitemap-cache", m.wikiSitemapURL(), &mapItem{Status: 200, Outcome: "ok", Cached: true}, count)
		return
	}
	item := m.seeds["wiki-sitemap"]
	if item == nil {
		return
	}
	keys, count := m.readSitemap(item, m.wikiSitemapURL())
	if len(keys) > 0 && !m.opts.ephemeral {
		setCachedWikipediaSitemapURLs(m.host, distinctStrings(keys), time.Now())
	}
	m.report("wikipedia-sitemap", m.wikiSitemapURL(), item, count)
}

func distinctStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (m *siteMap) readSitemaps() {
	for _, id := range []string{"sitemap", "sitemap-index"} {
		if item := m.seeds[id]; item != nil {
			requested := m.origin + "/" + id + ".xml"
			_, count := m.readSitemap(item, requested)
			m.report(id, requested, item, count)
		}
	}
}

// maxChildSitemaps is how many of the queued sitemaps a map requests.
const maxChildSitemaps = 5

// readChildSitemaps requests the queued sitemaps that look most useful. Sitemaps that those name in turn are not read.
func (m *siteMap) readChildSitemaps(ctx context.Context) {
	sitemaps := m.bestChildSitemaps()
	if len(sitemaps) == 0 {
		return
	}
	reqs := make([]crawl.Request, 0, len(sitemaps))
	for i, u := range sitemaps {
		reqs = append(reqs, mapSeedRequest("csm-"+strconv.Itoa(i), u, "text", "application/xml"))
	}
	rep, _, status, err := m.h.deps.DispatchFetch(ctx, crawl.FetchCall{
		MaxSeconds: 25,
		Options:    crawl.Options{IncludeBody: true, RespectRobots: crawl.Bool(true), PauseMs: 1000, PauseJitterMs: 200},
		Requests:   reqs,
	}, m.opts.target, m.opts.site, m.hdr)
	if err != nil || (status != 0 && status != http.StatusOK) {
		return
	}
	var pages []string
	for _, res := range rep.Results {
		item := mapItemFromResult(res)
		if item.URL == "" {
			continue
		}
		m.childFetched++
		count := 0
		if from := m.servedFrom(item, item.URL); from != nil {
			if isIndex, locs := m.parseSitemap(item, from); !isIndex {
				var keys []string
				keys, count = m.addLocs(locs, jsOrigin(from), jsHostname(from))
				pages = append(pages, keys...)
			}
		}
		m.report("child-sitemap", item.URL, item, count)
	}
	if m.wikipedia && m.cachedWikiURLs == nil && len(pages) > 0 && !m.opts.ephemeral {
		setCachedWikipediaSitemapURLs(m.host, pages, time.Now())
	}
}

// bestChildSitemaps picks the queued sitemaps that match the subpath and the search best. Among equals the highest number
// in the name comes first, as it usually holds the newest pages.
func (m *siteMap) bestChildSitemaps() []string {
	pathHints, searchHints := hintTokens(strings.Split(strings.ToLower(m.subpath), "/")), hintTokens(strings.Fields(m.opts.search))
	wantMore := m.opts.search != "" || m.found.size() < m.opts.limit
	type candidate struct {
		url        string
		score, seq int
	}
	var cands []candidate
	for _, sitemap := range m.childSitemaps {
		u, _, ok := m.check(sitemap)
		if !ok || !m.inScope(jsHostname(u), true) {
			continue
		}
		c := candidate{sitemap, scoreChildSitemap(sitemap, pathHints, searchHints), extractSitemapSeq(sitemap)}
		if wantMore || c.score > 0 {
			cands = append(cands, c)
		}
	}
	slices.SortStableFunc(cands, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(b.seq, a.seq))
	})
	var best []string
	for _, c := range cands[:min(len(cands), maxChildSitemaps)] {
		best = append(best, c.url)
	}
	return best
}

func hintTokens(words []string) []string {
	var out []string
	for _, w := range words {
		if w = strings.TrimSpace(w); jsLen(w) >= 2 {
			out = append(out, w)
		}
	}
	return out
}
