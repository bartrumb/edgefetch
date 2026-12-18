package hub

import (
	"context"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// mapEntry is one discovered URL in a map answer.
type mapEntry struct {
	URL         string `json:"url"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source"`
}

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

// orderedMapEntries keeps discovered entries in insertion order, like a JavaScript Map.
type orderedMapEntries struct {
	keys []string
	m    map[string]*mapEntry
}

func (o *orderedMapEntries) get(k string) *mapEntry { return o.m[k] }

func (o *orderedMapEntries) set(k string, e *mapEntry) {
	if _, ok := o.m[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.m[k] = e
}

func (o *orderedMapEntries) del(k string) { delete(o.m, k) }

func (o *orderedMapEntries) size() int { return len(o.m) }

func (o *orderedMapEntries) liveKeys() []string {
	out := make([]string, 0, len(o.m))
	for _, k := range o.keys {
		if _, ok := o.m[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

var (
	reMapSubpathDocsHint = regexp.MustCompile(`(?i)\b(docs?|api|reference|guides?|manual|sdk|dev|developers)\b`)
	reMapSameBrandLabel  = regexp.MustCompile(`^[a-z0-9-]+$`)
	reMapExplicitMd      = regexp.MustCompile(`(?i)\.md\b`)
	reMapIndexMd         = regexp.MustCompile(`(?i)/index\.md$`)
)

// mapValidateRootURL validates the map's `url` like validatePublicHttpsUrl in hub/src/map-crawl.ts.
func (h *RouteHandler) mapValidateRootURL(raw any) (*url.URL, string) {
	s, isStr := raw.(string)
	if !isStr || strings.TrimSpace(s) == "" {
		return nil, "url must be a non-empty https:// string"
	}
	u, ok := jsParseURL(strings.TrimSpace(s), "")
	if !ok {
		return nil, "invalid URL: " + s
	}
	if u.Scheme != "https" || u.Port() != "" || u.User != nil {
		return nil, "only public https:// URLs on port 443 without credentials are permitted"
	}
	if reason, _ := validateTargetURL(u.String(), h.allowURL); reason != "" {
		return nil, "disallowed hostname: " + jsHostname(u)
	}
	jsClearHash(u)
	return u, ""
}

func mapSeedRequest(id, rawURL, kind, accept string) crawl.Request {
	k := classify.KindText
	if kind == "page" {
		k = classify.KindPage
	}
	return crawl.Request{ID: id, URL: rawURL, Kind: k, Accept: accept}
}

// ExecuteMap serves `POST /v1/map` and the map tools: it discovers a site's URLs from `/robots.txt` `Sitemap:` lines,
// `/sitemap.xml` (including `<sitemapindex>` children and `.xml.gz`), `/llms.txt`, a subpath `llms.txt`, and the
// homepage's links, like executeMapCall in hub/src/map-crawl.ts.
func (h *RouteHandler) ExecuteMap(ctx context.Context, payload map[string]any, hdr http.Header) (map[string]any, string, int) {
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.map", 1, map[string]any{"url.full": otel.SanitizeURL(strings.TrimSpace(strField(payload["url"])))})
	statusOut := http.StatusOK
	defer func() { span.End(statusOut < 400, "") }()
	body, via, st := h.executeMap(ctx, payload, hdr)
	activePackSeq := extract.ActiveAdapterPackSeq()
	span.SetAttribute("edgefetch.pack_seq", int64(activePackSeq))
	if st == http.StatusOK && body != nil {
		body["packSeq"] = activePackSeq
		if activePackSeq > 0 {
			curTrace, _ := body["trace"].([]crawl.TraceStep)
			body["trace"] = crawl.AppendAdapterPackTraceStep(curTrace, activePackSeq)
		}
	}
	if mapTrace, ok := body["trace"].([]crawl.TraceStep); ok && len(mapTrace) > 0 {
		if bypassHost := crawl.RobotsBypassHostFromTrace(mapTrace); bypassHost != "" {
			span.SetAttribute("edgefetch.robots.bypassed", true)
			span.SetAttribute("edgefetch.robots.bypass_host", bypassHost)
		}
	}
	statusOut = st
	return body, via, st
}

func (h *RouteHandler) executeMap(ctx context.Context, payload map[string]any, hdr http.Header) (map[string]any, string, int) {
	if payloadHasCallerCookies(payload) {
		return map[string]any{
			"ok": false, "success": false, "error": "session_cookies_not_supported",
			"message":    "Caller session cookies (payload.cookies / Cookie header) are never accepted or replayed by EdgeFetch.",
			"visibility": "private",
		}, "hub", http.StatusBadRequest
	}
	rootURL, badURL := h.mapValidateRootURL(payload["url"])
	if rootURL == nil {
		return map[string]any{"ok": false, "error": "invalid_url", "message": badURL}, "hub", http.StatusBadRequest
	}
	respectRobots := !(payload["respectRobots"] == false || payload["robots"] == false)
	if !respectRobots && !IsRobotBypassedHost(rootURL.String(), h.effectiveRobotsBypassHosts(ctx)) {
		host := hostOfURL(rootURL.String())
		msg := "request 0: disabling robots.txt is not permitted for host \"" + host + "\""
		if host != "" && extract.ResolveAdapterPolicyForURL("https://"+host+"/").StrictRobots {
			msg = "request 0: disabling robots.txt is not permitted for strict-robots host \"" + host + "\""
		}
		return map[string]any{"ok": false, "error": "robots_required", "message": msg, "via": "hub"}, "hub", http.StatusBadRequest
	}
	includePaths, msg, ok := validateCrawlPathPatterns(payload["includePaths"], "includePaths")
	if !ok {
		return map[string]any{"ok": false, "status": http.StatusBadRequest, "error": "invalid_pattern", "message": msg}, "hub", http.StatusBadRequest
	}
	excludePaths, msg, ok := validateCrawlPathPatterns(payload["excludePaths"], "excludePaths")
	if !ok {
		return map[string]any{"ok": false, "status": http.StatusBadRequest, "error": "invalid_pattern", "message": msg}, "hub", http.StatusBadRequest
	}
	if h.deps.DispatchFetch == nil {
		return map[string]any{"ok": false, "error": "hub_unavailable"}, "hub", http.StatusServiceUnavailable
	}
	check := newMapTargetCheck(h.allowURL)
	regexOnFullURL := truthy(payload["regexOnFullURL"])
	origin := jsOrigin(rootURL)
	rootHost := jsHostname(rootURL)
	rootURLStr := rootURL.String()
	includeSubdomains := truthy(payload["includeSubdomains"])
	fastEdgeMap := truthy(payload["fastEdgeMap"])
	rawSitemapMode := ""
	if s, isStr := payload["sitemap"].(string); isStr {
		rawSitemapMode = strings.ToLower(strings.TrimSpace(s))
	}
	sitemapOnly := rawSitemapMode == "only"
	ignoreSitemap := !sitemapOnly && (rawSitemapMode == "skip" || truthy(payload["ignoreSitemap"]) || fastEdgeMap)
	ignoreQueryParameters := truthy(payload["ignoreQueryParameters"])
	deduplicateSimilarURLs := true
	if b, isBool := payload["deduplicateSimilarURLs"].(bool); isBool && !b {
		deduplicateSimilarURLs = false
	}
	searchFilter := ""
	if s, isStr := payload["search"].(string); isStr {
		searchFilter = strings.ToLower(strings.TrimSpace(s))
	}
	limit := 500
	switch f := payload["limit"].(type) {
	case float64:
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			limit = int(max(1, min(5000, math.Floor(f))))
		}
	case int:
		limit = max(1, min(5000, f))
	}
	target := "auto"
	if t := strField(payload["target"]); t == "agent" || t == "container" {
		target = t
	}
	site := strings.TrimSpace(strField(payload["site"]))

	trimmedSubpath := strings.TrimRight(jsPathname(rootURL), "/")
	var subpathSegments []string
	for _, s := range strings.Split(trimmedSubpath, "/") {
		if s != "" {
			subpathSegments = append(subpathSegments, s)
		}
	}
	isGitHubRepoSubpath := rootHost == "github.com" && len(subpathSegments) >= 2
	shouldProbeSubpathLlms := !sitemapOnly && trimmedSubpath != "" && !isGitHubRepoSubpath &&
		!strings.HasSuffix(strings.ToLower(trimmedSubpath), "/llms.txt") &&
		(len(subpathSegments) == 1 || reMapSubpathDocsHint.MatchString(trimmedSubpath))
	subLlmsURL := ""
	if shouldProbeSubpathLlms {
		subLlmsURL = origin + trimmedSubpath + "/llms.txt"
	}

	isWikiRootHost := extract.IsWikipediaHost(rootHost)
	var cachedWikiSitemapURLs []string
	if !ignoreSitemap && isWikiRootHost {
		cachedWikiSitemapURLs = getCachedWikipediaSitemapURLs(rootHost, time.Now())
	}
	wikiAllowedSitemapURL := origin + "/w/rest.php/site/v1/sitemap/0"

	var seedRequests []crawl.Request
	if !sitemapOnly {
		seedRequests = append(seedRequests, mapSeedRequest("home", rootURLStr, "page", ""))
		if !isGitHubRepoSubpath && !isWikiRootHost {
			seedRequests = append(seedRequests, mapSeedRequest("llms", origin+"/llms.txt", "text", "text/plain"))
			if subLlmsURL != "" {
				seedRequests = append(seedRequests, mapSeedRequest("llms-sub", subLlmsURL, "text", "text/plain"))
			}
		}
	}
	if !ignoreSitemap && !isGitHubRepoSubpath {
		if isWikiRootHost {
			if cachedWikiSitemapURLs == nil {
				seedRequests = append(seedRequests, mapSeedRequest("wiki-sitemap", wikiAllowedSitemapURL, "text", "application/xml"))
			}
		} else {
			seedRequests = append(seedRequests,
				mapSeedRequest("robots", origin+"/robots.txt", "text", "text/plain"),
				mapSeedRequest("sitemap", origin+"/sitemap.xml", "text", "application/xml"),
				mapSeedRequest("sitemap-index", origin+"/sitemap-index.xml", "text", "application/xml"),
			)
		}
	}

	// Skip discovery probes this origin recently answered with a definitive 404/410 (reported as cached misses).
	type cachedMiss struct {
		id, url string
		status  int
	}
	var cachedProbeMisses []cachedMiss
	probeNow := time.Now()
	for i := len(seedRequests) - 1; i >= 0; i-- {
		rq := seedRequests[i]
		if !mapProbeIDs[rq.ID] {
			continue
		}
		if missStatus, hit := mapProbeMisses.get(rq.URL, probeNow); hit {
			cachedProbeMisses = append(cachedProbeMisses, cachedMiss{rq.ID, rq.URL, missStatus})
			seedRequests = append(seedRequests[:i], seedRequests[i+1:]...)
		}
	}

	maxSeconds := 30
	if fastEdgeMap {
		maxSeconds = 10
	}
	seedCall := crawl.FetchCall{
		MaxSeconds: maxSeconds,
		Options:    crawl.Options{IncludeBody: true, RespectRobots: crawl.Bool(respectRobots), PauseMs: 250},
		Requests:   seedRequests,
	}
	via := "hub"
	var seedResults []crawl.Result
	if len(seedRequests) > 0 {
		rep, v, dSt, dErr := h.deps.DispatchFetch(ctx, seedCall, target, site, hdr)
		if dErr != nil || (dSt != 0 && dSt != http.StatusOK) {
			return map[string]any{"ok": false, "error": "map_fetch_failed"}, v, firstPositiveStatus(dSt, http.StatusServiceUnavailable)
		}
		via, seedResults = v, rep.Results
		allNotTried := true
		for _, r := range seedResults {
			if !(r.Outcome == "not_tried" || (r.Status == 0 && r.Outcome == "")) {
				allNotTried = false
				break
			}
		}
		if target == "auto" && allNotTried {
			if rep2, v2, st2, err2 := h.deps.DispatchFetch(ctx, seedCall, "container", site, hdr); err2 == nil && (st2 == 0 || st2 == http.StatusOK) {
				via, seedResults = v2, rep2.Results
			}
		}
	}
	byID := map[string]*mapItem{}
	for _, r := range seedResults {
		if r.ID != "" {
			byID[r.ID] = mapItemFromResult(r)
		}
	}
	// Remember definitive probe misses, and report cached ones exactly as a live 404 would be (plus `cached: true`).
	for _, rq := range seedRequests {
		if !mapProbeIDs[rq.ID] {
			continue
		}
		if it := byID[rq.ID]; it != nil && (it.Status == 404 || it.Status == 410) {
			mapProbeMisses.set(rq.URL, it.Status, time.Now())
		}
	}
	for _, miss := range cachedProbeMisses {
		byID[miss.id] = &mapItem{URL: miss.url, Status: miss.status, Outcome: "skip", Cached: true}
	}

	// A seed that redirected to another (non-shared, non-suffix) host widens scope to that host too.
	homeItem := byID["home"]
	var redirectedRootURL *url.URL
	if homeItem != nil && homeItem.Outcome == "ok" && strings.TrimSpace(homeItem.FinalURL) != "" {
		if ru, _ := h.mapValidateRootURL(homeItem.FinalURL); ru != nil {
			destHost := trimHostDots(jsHostname(ru))
			if destHost != "" && destHost != rootHost && !extract.IsPublicOrPrivateSuffix(destHost) && !isSharedMultiTenantHost(destHost) {
				redirectedRootURL = ru
			}
		}
	}
	// `.sh`/`.io`/`.dev` sites often list their `<brand>.com` twin in their own sitemap and llms.txt.
	rootRegistrable := ""
	if !extract.HasPrivateSharedHostingSuffix(rootHost) && !extract.IsPublicOrPrivateSuffix(rootHost) && !isSharedMultiTenantHost(rootHost) {
		rootRegistrable = extract.GetRegistrableDomain(rootHost)
	}
	rootSldCandidate := ""
	if rootRegistrable != "" && !strings.HasSuffix(rootRegistrable, ".com") {
		rootSldCandidate, _, _ = strings.Cut(rootRegistrable, ".")
	}
	sameBrandComHost := ""
	if jsLen(rootSldCandidate) >= 3 && reMapSameBrandLabel.MatchString(rootSldCandidate) &&
		!extract.IsPublicOrPrivateSuffix(rootSldCandidate+".com") && !isSharedMultiTenantHost(rootSldCandidate+".com") {
		sameBrandComHost = rootSldCandidate + ".com"
	}
	matchesSameBrandComFromRoot := func(candidateHost, sourceItemHost string, allowSubdomains bool) bool {
		return sameBrandComHost != "" && sourceItemHost != "" && trimHostDots(sourceItemHost) == trimHostDots(rootHost) &&
			matchesHostScope(candidateHost, sameBrandComHost, allowSubdomains)
	}
	redirectedHost := ""
	redirectedHostIsPrivateShared := false
	if redirectedRootURL != nil {
		redirectedHost = jsHostname(redirectedRootURL)
		redirectedHostIsPrivateShared = extract.HasPrivateSharedHostingSuffix(redirectedHost)
	}
	effectiveHomeBaseURL := rootURLStr
	if redirectedRootURL != nil {
		effectiveHomeBaseURL = redirectedRootURL.String()
	}
	matchesEffectiveHostScope := func(candidateHost string, allowSubdomains bool) bool {
		return matchesHostScope(candidateHost, rootHost, allowSubdomains) ||
			(redirectedRootURL != nil && matchesSingleScopedHost(candidateHost, redirectedHost, allowSubdomains, redirectedHostIsPrivateShared))
	}
	resolveVerifiedSeedURL := func(item *mapItem, fallback string) *url.URL {
		if item != nil && item.Outcome == "ok" && strings.TrimSpace(item.FinalURL) != "" {
			chk, _ := h.mapValidateRootURL(item.FinalURL)
			if chk == nil || !matchesEffectiveHostScope(jsHostname(chk), true) {
				return nil
			}
			return chk
		}
		u, ok := jsParseURL(fallback, "")
		if !ok {
			return nil
		}
		return u
	}

	sourcesReport := []mapSourceReport{}
	discovered := &orderedMapEntries{m: map[string]*mapEntry{}}
	dedupeKeyToCanonical := map[string]string{}
	ghRepoPrefix := ""
	if isGitHubRepoSubpath {
		ghRepoPrefix = "/" + strings.ToLower(subpathSegments[0]) + "/" + strings.ToLower(subpathSegments[1])
	}
	addURL := func(rawCandidate, src, title, description, baseOverride, sourceItemHost string) string {
		base := origin
		if baseOverride != "" {
			base = baseOverride
		}
		u, ok := jsParseURL(rawCandidate, base)
		if !ok || u.Scheme != "https" || u.Port() != "" || u.User != nil {
			return ""
		}
		host := jsHostname(u)
		isSameBrandComTwin := matchesSameBrandComFromRoot(host, sourceItemHost, includeSubdomains)
		if !isSameBrandComTwin && !matchesEffectiveHostScope(host, includeSubdomains) {
			return ""
		}
		if !isSameBrandComTwin && sourceItemHost != "" &&
			!matchesSingleScopedHost(host, sourceItemHost, includeSubdomains, extract.HasPrivateSharedHostingSuffix(sourceItemHost)) {
			return ""
		}
		if ghRepoPrefix != "" && host == "github.com" {
			lp := strings.ToLower(jsPathname(u))
			if lp != ghRepoPrefix && !strings.HasPrefix(lp, ghRepoPrefix+"/") {
				return ""
			}
		}
		jsClearHash(u)
		if ignoreQueryParameters {
			u.RawQuery, u.ForceQuery = "", false
		} else {
			stripTrackingParams(u)
		}
		clean := u.String()
		simKey := clean
		if deduplicateSimilarURLs {
			p := jsPathname(u)
			if len(p) > 1 {
				p = strings.TrimRight(p, "/")
			}
			simKey = jsOrigin(u) + p + jsSearch(u)
		}
		canonicalKey := clean
		if c, hit := dedupeKeyToCanonical[simKey]; hit {
			canonicalKey = c
		}
		existing := discovered.get(canonicalKey)
		cleanDesc := ""
		if description != "" {
			cleanDesc = strings.TrimSpace(extract.DecodeHTMLEntities(description))
		}
		if existing == nil {
			dedupeKeyToCanonical[simKey] = clean
			e := &mapEntry{URL: clean, Source: src, Description: cleanDesc}
			if title != "" {
				e.Title = extract.DecodeHTMLEntities(title)
			}
			discovered.set(clean, e)
			return clean
		}
		isCuratedLlms := src == "llms.txt" || src == "subpath-llms.txt"
		if (existing.Title == "" || isCuratedLlms) && title != "" {
			existing.Title = extract.DecodeHTMLEntities(title)
		}
		if existing.Description == "" && cleanDesc != "" {
			existing.Description = cleanDesc
		}
		if isCuratedLlms && existing.Source != "llms.txt" && existing.Source != "subpath-llms.txt" {
			existing.Source = src
		}
		return canonicalKey
	}
	if !sitemapOnly {
		seedHost := rootHost
		if redirectedRootURL != nil {
			seedHost = redirectedHost
		}
		addURL(effectiveHomeBaseURL, "seed", "", "", effectiveHomeBaseURL, seedHost)
	}

	if homeItem != nil {
		homeSeen := map[string]bool{}
		if homeItem.Outcome == "ok" && homeItem.Body != "" {
			if verifiedHomeURL := resolveVerifiedSeedURL(homeItem, rootURLStr); verifiedHomeURL != nil {
				homeBase := verifiedHomeURL.String()
				anchorTitles := extract.ExtractAnchorTitlesFromHTML(homeItem.Body, homeBase)
				doc := extract.ExtractHTMLDocumentFull(homeItem.Body, extract.FullExtractOptions{BaseURL: homeBase, IncludeImages: true})
				homeLinks := doc.Links
				if len(homeLinks) == 0 {
					homeLinks, _, _, _ = extract.ExtractMarkdownLinksImagesAndMeta(homeItem.Body, homeBase, false)
				}
				for _, l := range homeLinks {
					if key := addURL(l, "homepage", anchorTitles[l], "", homeBase, jsHostname(verifiedHomeURL)); key != "" {
						homeSeen[key] = true
					}
				}
			}
		}
		sourcesReport = append(sourcesReport, mapSourceReport{Source: "homepage", URL: rootURLStr, Status: homeItem.Status, Outcome: homeItem.Outcome, URLsFound: len(homeSeen)})
	}

	llmsSources := [][3]string{{"llms", "llms.txt", origin + "/llms.txt"}}
	if subLlmsURL != "" {
		llmsSources = append(llmsSources, [3]string{"llms-sub", "subpath-llms.txt", subLlmsURL})
	}
	for _, ls := range llmsSources {
		id, srcLabel, llmsTargetURL := ls[0], ls[1], ls[2]
		llmsItem := byID[id]
		if llmsItem == nil {
			continue
		}
		llmsSeen := map[string]bool{}
		if llmsItem.Outcome == "ok" && llmsItem.Body != "" {
			if verified := resolveVerifiedSeedURL(llmsItem, llmsTargetURL); verified != nil {
				effective := verified.String()
				if doc, ok := extract.ParseLlmsTxt(llmsItem.Body, effective); ok && doc != nil {
					for _, l := range doc.Links {
						var parts []string
						for _, p := range []string{l.Section, l.Notes} {
							if p != "" {
								parts = append(parts, p)
							}
						}
						if key := addURL(l.URL, srcLabel, l.Title, strings.Join(parts, " — "), effective, jsHostname(verified)); key != "" {
							llmsSeen[key] = true
						}
					}
				}
			}
		}
		sourcesReport = append(sourcesReport, mapSourceReport{Source: srcLabel, URL: llmsTargetURL, Status: llmsItem.Status, Outcome: llmsItem.Outcome, URLsFound: len(llmsSeen), Cached: llmsItem.Cached})
	}

	if !ignoreSitemap {
		var childSitemaps []string
		childSeen := map[string]bool{}
		addChild := func(u string) {
			if !childSeen[u] {
				childSeen[u] = true
				childSitemaps = append(childSitemaps, u)
			}
		}
		// collectIndexChildren queues the in-scope children of a `<sitemapindex>` and returns how many it saw.
		collectIndexChildren := func(locs []string, verified *url.URL) int {
			found := 0
			vHost := jsHostname(verified)
			for _, loc := range locs {
				resolved, ok := jsParseURL(loc, jsOrigin(verified))
				if !ok {
					continue
				}
				cu, norm, ok := check(resolved.String())
				if !ok || !matchesSingleScopedHost(jsHostname(cu), vHost, true, extract.HasPrivateSharedHostingSuffix(vHost)) {
					continue
				}
				addChild(norm)
				found++
			}
			return found
		}

		if robotsItem := byID["robots"]; robotsItem != nil {
			sitemapsFound := 0
			if robotsItem.Outcome == "ok" && robotsItem.Body != "" {
				if verified := resolveVerifiedSeedURL(robotsItem, origin+"/robots.txt"); verified != nil {
					vHost, vOrigin := jsHostname(verified), jsOrigin(verified)
					for _, sm := range extractRobotsSitemaps(robotsItem.Body, vOrigin, check) {
						smURL, norm, ok := check(sm)
						if !ok {
							continue
						}
						smHost := jsHostname(smURL)
						isSameBrand := matchesSameBrandComFromRoot(smHost, vHost, true)
						if !isSameBrand && !matchesSingleScopedHost(smHost, vHost, true, extract.HasPrivateSharedHostingSuffix(vHost)) {
							continue
						}
						sitemapsFound++
						if !isSameBrand && norm != origin+"/sitemap.xml" && norm != origin+"/sitemap-index.xml" &&
							norm != vOrigin+"/sitemap.xml" && norm != vOrigin+"/sitemap-index.xml" {
							addChild(norm)
						}
					}
				}
			}
			sourcesReport = append(sourcesReport, mapSourceReport{Source: "robots.txt", URL: origin + "/robots.txt", Status: robotsItem.Status, Outcome: robotsItem.Outcome, URLsFound: sitemapsFound})
		}

		if isWikiRootHost {
			if cachedWikiSitemapURLs != nil {
				wikiCacheSeen := map[string]bool{}
				for _, loc := range cachedWikiSitemapURLs {
					if key := addURL(loc, "sitemap", "", "", origin, rootHost); key != "" {
						wikiCacheSeen[key] = true
					}
				}
				sourcesReport = append(sourcesReport, mapSourceReport{Source: "wikipedia-sitemap-cache", URL: wikiAllowedSitemapURL, Status: 200, Outcome: "ok", URLsFound: len(wikiCacheSeen)})
			} else if wikiSmItem := byID["wiki-sitemap"]; wikiSmItem != nil {
				found := 0
				if wikiSmItem.Outcome == "ok" && wikiSmItem.Body != "" {
					if verified := resolveVerifiedSeedURL(wikiSmItem, wikiAllowedSitemapURL); verified != nil {
						xml := decodeXMLOrGzipBody(wikiSmItem.Body, wikiSmItem.BodyEncoding, verified.String())
						isIndex, locs := parseSitemapXML(xml, check)
						if isIndex {
							found = collectIndexChildren(locs, verified)
						} else {
							var wikiSeen []string
							wikiSeenSet := map[string]bool{}
							for _, loc := range locs {
								if key := addURL(loc, "sitemap", "", "", jsOrigin(verified), jsHostname(verified)); key != "" && !wikiSeenSet[key] {
									wikiSeenSet[key] = true
									wikiSeen = append(wikiSeen, key)
								}
							}
							found = len(wikiSeen)
							if len(wikiSeen) > 0 {
								setCachedWikipediaSitemapURLs(rootHost, wikiSeen, time.Now())
							}
						}
					}
				}
				sourcesReport = append(sourcesReport, mapSourceReport{Source: "wikipedia-sitemap", URL: wikiAllowedSitemapURL, Status: wikiSmItem.Status, Outcome: wikiSmItem.Outcome, URLsFound: found})
			}
		}

		for _, sm := range [][2]string{{"sitemap", origin + "/sitemap.xml"}, {"sitemap-index", origin + "/sitemap-index.xml"}} {
			smID, smURL := sm[0], sm[1]
			smItem := byID[smID]
			if smItem == nil {
				continue
			}
			found := 0
			if smItem.Outcome == "ok" && smItem.Body != "" {
				if verified := resolveVerifiedSeedURL(smItem, smURL); verified != nil {
					xml := decodeXMLOrGzipBody(smItem.Body, smItem.BodyEncoding, verified.String())
					isIndex, locs := parseSitemapXML(xml, check)
					if isIndex {
						found = collectIndexChildren(locs, verified)
					} else {
						smSeen := map[string]bool{}
						for _, loc := range locs {
							if key := addURL(loc, "sitemap", "", "", jsOrigin(verified), jsHostname(verified)); key != "" {
								smSeen[key] = true
							}
						}
						found = len(smSeen)
					}
				}
			}
			sourcesReport = append(sourcesReport, mapSourceReport{Source: smID, URL: smURL, Status: smItem.Status, Outcome: smItem.Outcome, URLsFound: found, Cached: smItem.Cached})
		}

		var pathHintTokens, searchHintTokens []string
		for _, s := range strings.Split(strings.ToLower(trimmedSubpath), "/") {
			if s = strings.TrimSpace(s); jsLen(s) >= 2 {
				pathHintTokens = append(pathHintTokens, s)
			}
		}
		for _, s := range strings.Fields(searchFilter) {
			if jsLen(s) >= 2 {
				searchHintTokens = append(searchHintTokens, s)
			}
		}
		type childCand struct {
			url             string
			score, seq, idx int
		}
		var cands []childCand
		idx := 0
		for _, u := range childSitemaps {
			cu, _, ok := check(u)
			if !ok || !matchesEffectiveHostScope(jsHostname(cu), true) {
				continue
			}
			c := childCand{url: u, score: scoreChildSitemap(u, pathHintTokens, searchHintTokens), seq: extractSitemapSeq(u), idx: idx}
			idx++
			if searchFilter != "" || discovered.size() < limit || c.score > 0 {
				cands = append(cands, c)
			}
		}
		sort.SliceStable(cands, func(i, j int) bool {
			a, b := cands[i], cands[j]
			if a.score != b.score {
				return a.score > b.score
			}
			aUn, bUn := a.seq < 0, b.seq < 0
			if aUn != bUn {
				return !aUn
			}
			if a.seq >= 0 && b.seq >= 0 && a.seq != b.seq {
				return a.seq > b.seq
			}
			return a.idx < b.idx
		})
		if len(cands) > 5 {
			cands = cands[:5]
		}
		if len(cands) > 0 && (searchFilter != "" || len(pathHintTokens) > 0 || discovered.size() < limit) {
			reqs := make([]crawl.Request, 0, len(cands))
			for i, c := range cands {
				reqs = append(reqs, mapSeedRequest("csm-"+strconv.Itoa(i), c.url, "text", "application/xml"))
			}
			subRep, _, subSt, subErr := h.deps.DispatchFetch(ctx, crawl.FetchCall{
				MaxSeconds: 25,
				Options:    crawl.Options{IncludeBody: true, RespectRobots: crawl.Bool(true), PauseMs: 200},
				Requests:   reqs,
			}, target, site, hdr)
			if subErr == nil && (subSt == 0 || subSt == http.StatusOK) {
				var wikiCollected []string
				for _, sr := range subRep.Results {
					item := mapItemFromResult(sr)
					found := 0
					if item.Outcome == "ok" && item.Body != "" && item.URL != "" {
						if verified := resolveVerifiedSeedURL(item, item.URL); verified != nil {
							xml := decodeXMLOrGzipBody(item.Body, item.BodyEncoding, verified.String())
							if isIndex, locs := parseSitemapXML(xml, check); !isIndex {
								csmSeen := map[string]bool{}
								for _, loc := range locs {
									if key := addURL(loc, "sitemap", "", "", jsOrigin(verified), jsHostname(verified)); key != "" {
										csmSeen[key] = true
										if isWikiRootHost && len(wikiCollected) < 5000 {
											wikiCollected = append(wikiCollected, key)
										}
									}
								}
								found = len(csmSeen)
							}
						}
					}
					if item.URL != "" {
						sourcesReport = append(sourcesReport, mapSourceReport{Source: "child-sitemap", URL: item.URL, Status: item.Status, Outcome: item.Outcome, URLsFound: found})
					}
				}
				if isWikiRootHost && cachedWikiSitemapURLs == nil && len(wikiCollected) > 0 {
					setCachedWikipediaSitemapURLs(rootHost, wikiCollected, time.Now())
				}
			}
		}
	}

	// Merge companion `.md` and `/index.md` entries (e.g. from llms.txt) onto their HTML twins, keeping curated titles.
	wantsExplicitMd := reMapExplicitMd.MatchString(searchFilter)
	for _, key := range discovered.liveKeys() {
		entry := discovered.get(key)
		if entry == nil || !strings.HasSuffix(strings.ToLower(key), ".md") {
			continue
		}
		var candidateTwins []string
		if reMapIndexMd.MatchString(key) {
			dirWithSlash := key[:len(key)-len("index.md")]
			dirNoSlash := dirWithSlash
			if strings.HasSuffix(dirWithSlash, "/") && len(dirWithSlash) > len(origin)+1 {
				dirNoSlash = dirWithSlash[:len(dirWithSlash)-1]
			}
			candidateTwins = append(candidateTwins, dirWithSlash, dirNoSlash)
		}
		baseTwin := key[:len(key)-3]
		candidateTwins = append(candidateTwins, baseTwin, baseTwin+"/")
		var twin *mapEntry
		for _, c := range candidateTwins {
			if t := discovered.get(c); t != nil && t.URL != key {
				twin = t
				break
			}
		}
		if twin != nil {
			if twin.Title == "" && entry.Title != "" {
				twin.Title = entry.Title
			}
			if twin.Description == "" && entry.Description != "" {
				twin.Description = entry.Description
			}
			if !wantsExplicitMd {
				discovered.del(key)
			}
		}
	}

	includeOutsidePath := truthy(payload["includeOutsidePath"])
	subpathPrefix := ""
	if trimmedSubpath != "" {
		subpathPrefix = strings.ToLower(origin + trimmedSubpath)
	}
	redirectedSubpathPrefix := ""
	if redirectedRootURL != nil {
		redirectedTrimmedSubpath := trimmedSubpath
		if p := jsPathname(redirectedRootURL); p != "/" {
			redirectedTrimmedSubpath = strings.TrimRight(p, "/")
		}
		if redirectedTrimmedSubpath != "" {
			redirectedSubpathPrefix = strings.ToLower(jsOrigin(redirectedRootURL) + redirectedTrimmedSubpath)
		}
	}
	sameBrandComSubpathPrefix := ""
	if sameBrandComHost != "" && trimmedSubpath != "" {
		sameBrandComSubpathPrefix = strings.ToLower("https://" + sameBrandComHost + trimmedSubpath)
	}
	isUnderSubpath := func(urlStr string) bool {
		if subpathPrefix == "" {
			return true
		}
		lower := strings.ToLower(urlStr)
		for _, p := range []string{subpathPrefix, redirectedSubpathPrefix, sameBrandComSubpathPrefix} {
			if p != "" && (lower == p || strings.HasPrefix(lower, p+"/")) {
				return true
			}
		}
		return false
	}
	rootLocale := extractURLLocalePrefix(jsPathname(rootURL))
	quality := func(u string) int { return scoreMapURLQuality(u, rootLocale, searchFilter) }

	items := make([]*mapEntry, 0, discovered.size())
	for _, k := range discovered.liveKeys() {
		items = append(items, discovered.get(k))
	}
	filterItems := func(keep func(*mapEntry) bool) {
		out := items[:0]
		for _, e := range items {
			if keep(e) {
				out = append(out, e)
			}
		}
		items = out
	}
	if subpathPrefix != "" && !includeOutsidePath {
		filterItems(func(e *mapEntry) bool { return isUnderSubpath(e.URL) })
	}
	if len(includePaths) > 0 || len(excludePaths) > 0 {
		filterItems(func(e *mapEntry) bool {
			u, ok := jsParseURL(e.URL, "")
			return ok && pathAllowed(u, includePaths, excludePaths, regexOnFullURL)
		})
	}
	// URLs sort by plain byte order where the Cloudflare hub uses localeCompare; they agree on ASCII URLs.
	if searchFilter != "" {
		terms := reMapTokenRun.FindAllString(strings.ToLower(searchFilter), -1)
		type scoredEntry struct {
			entry       *mapEntry
			hits, score int
		}
		var scored []scoredEntry
		for _, e := range items {
			urlLower := strings.ToLower(e.URL)
			pathAndQuery := e.URL
			if pu, ok := jsParseURL(e.URL, ""); ok {
				pathAndQuery = jsPathname(pu) + " " + jsSearch(pu)
			}
			urlTokens, titleTokens, descTokens := tokenizeMapSegment(pathAndQuery), tokenizeMapSegment(e.Title), tokenizeMapSegment(e.Description)
			hits, exactBonus := 0, 0
			for _, t := range terms {
				uM, uE := matchesWholeMapToken(urlTokens, t)
				tM, tE := matchesWholeMapToken(titleTokens, t)
				dM, dE := matchesWholeMapToken(descTokens, t)
				if uM || tM || dM {
					hits++
					switch {
					case uE:
						exactBonus += 6
					case tE:
						exactBonus += 3
					case dE:
						exactBonus += 2
					}
				}
			}
			score := hits*20 + exactBonus + quality(e.URL)
			if subpathPrefix != "" && isUnderSubpath(e.URL) {
				score += 100
			}
			if len(terms) == 1 && (strings.HasSuffix(urlLower, "/"+terms[0]+"/") || strings.HasSuffix(urlLower, "/"+terms[0])) {
				score += 5
			}
			if e.Title != "" {
				score += 2
			}
			if hits > 0 {
				scored = append(scored, scoredEntry{e, hits, score})
			}
		}
		var strong []scoredEntry
		for _, x := range scored {
			if len(terms) <= 1 || x.hits == len(terms) || x.hits >= 2 {
				strong = append(strong, x)
			}
		}
		pick := scored
		if len(strong) > 0 {
			pick = strong
		}
		sort.SliceStable(pick, func(i, j int) bool {
			a, b := pick[i], pick[j]
			if a.score != b.score {
				return a.score > b.score
			}
			if la, lb := jsLen(a.entry.URL), jsLen(b.entry.URL); la != lb {
				return la < lb
			}
			return a.entry.URL < b.entry.URL
		})
		items = items[:0]
		for _, x := range pick {
			items = append(items, x.entry)
		}
	} else if subpathPrefix != "" {
		sort.SliceStable(items, func(i, j int) bool {
			a, b := items[i], items[j]
			if au, bu := isUnderSubpath(a.URL), isUnderSubpath(b.URL); au != bu {
				return au
			}
			if as, bs := a.Source == "seed", b.Source == "seed"; as != bs {
				return as
			}
			if qa, qb := quality(a.URL), quality(b.URL); qa != qb {
				return qa > qb
			}
			return a.URL < b.URL
		})
	} else {
		sort.SliceStable(items, func(i, j int) bool {
			if qa, qb := quality(items[i].URL), quality(items[j].URL); qa != qb {
				return qa > qb
			}
			return items[i].URL < items[j].URL
		})
	}

	// Judge only sources actually requested this run: a cached probe miss must not mask an all-not_tried outage.
	liveSources, allNotTried := 0, true
	for _, s := range sourcesReport {
		if s.Cached {
			continue
		}
		liveSources++
		if s.Outcome != "not_tried" {
			allNotTried = false
		}
	}
	if liveSources > 0 && allNotTried {
		return map[string]any{
			"ok": false, "error": "map_sources_not_tried", "retryable": true,
			"message": "No discovery sources could be attempted within the request window; retry shortly.",
			"url":     rootURLStr, "sources": sourcesReport,
		}, via, http.StatusServiceUnavailable
	}

	if len(items) > limit {
		items = items[:limit]
	}
	links := make([]string, 0, len(items))
	entries := make([]mapEntry, 0, len(items))
	for _, e := range items {
		links = append(links, e.URL)
		entries = append(entries, *e)
	}
	out := map[string]any{
		"ok": true, "url": rootURLStr, "total": len(items), "links": links, "entries": entries, "sources": sourcesReport,
	}
	var mapTrace []crawl.TraceStep
	seenMapTrace := map[crawl.TraceStep]bool{}
	for _, r := range seedResults {
		for _, st := range r.Trace {
			if !seenMapTrace[st] {
				seenMapTrace[st] = true
				mapTrace = append(mapTrace, st)
			}
		}
	}
	if len(mapTrace) > 0 {
		out["trace"] = mapTrace
	}
	return out, via, http.StatusOK
}

// truthy is JavaScript's Boolean(v) for decoded JSON values.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0 && !math.IsNaN(x)
	case int:
		return x != 0
	}
	return true
}
