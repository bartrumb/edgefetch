package hub

import (
	"context"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/pathpattern"
)

var (
	reMapSubpathDocsHint = regexp.MustCompile(`(?i)\b(docs?|api|reference|guides?|manual|sdk|dev|developers)\b`)
	reMapSameBrandLabel  = regexp.MustCompile(`^[a-z0-9-]+$`)
	reMapExplicitMd      = regexp.MustCompile(`(?i)\.md\b`)
	reMapIndexMd         = regexp.MustCompile(`(?i)/index\.md$`)
)

// mapValidateRootURL validates the map's `url`.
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

// ExecuteMap serves `POST /v1/map` and the map tools: it discovers a site's URLs from `/robots.txt` `Sitemap:` lines,
// `/sitemap.xml` (including `<sitemapindex>` children and `.xml.gz`), `/llms.txt`, a subpath `llms.txt`, and the
// homepage's links.
func (h *RouteHandler) ExecuteMap(ctx context.Context, payload map[string]any, hdr http.Header) (map[string]any, string, int) {
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.map", 1, map[string]any{"url.full": strings.TrimSpace(strField(payload["url"]))})
	statusOut := http.StatusOK
	defer func() { span.End(statusOut < 400, "") }()
	body, via, st := h.executeMap(ctx, payload, hdr)
	if mapTrace, ok := body["trace"].([]crawl.TraceStep); ok && len(mapTrace) > 0 {
		if bypassHost := crawl.RobotsBypassHostFromTrace(mapTrace); bypassHost != "" {
			span.SetAttribute("edgefetch.robots.bypassed", true)
			span.SetAttribute("edgefetch.robots.bypass_host", bypassHost)
		}
	}
	statusOut = st
	return body, via, st
}

// mapOptions is what the caller of a map asks for.
type mapOptions struct {
	respectRobots          bool
	includePaths           pathpattern.Set
	excludePaths           pathpattern.Set
	regexOnFullURL         bool
	includeSubdomains      bool
	includeOutsidePath     bool
	fast                   bool
	sitemapOnly            bool
	ignoreSitemap          bool
	ignoreQueryParameters  bool
	deduplicateSimilarURLs bool
	search                 string
	limit                  int
	target, site           string
	ephemeral              bool
}

// siteMap is the state of one map request.
type siteMap struct {
	h     *RouteHandler
	hdr   http.Header
	opts  mapOptions
	check mapTargetCheck

	root                  *url.URL
	rootURL, origin, host string
	// subpath is the path of the root URL without a final slash, "" for a whole site.
	subpath string
	// repoPrefix is "/owner/repo" when the root URL is in a GitHub repository: the map then stays inside it.
	repoPrefix string
	subLlmsURL string
	wikipedia  bool
	// cachedWikiURLs is nil when the Wikipedia sitemap has to be fetched.
	cachedWikiURLs []string
	// brandComHost is the `<brand>.com` host of a site on another suffix.
	brandComHost string
	// movedTo is the address on another host that the root URL redirects to.
	movedTo         *url.URL
	movedHost       string
	movedHostShared bool

	via         string
	seedResults []crawl.Result
	seeds       map[string]*mapItem
	sources     []mapSourceReport
	found       *orderedMapEntries
	// canonical maps a URL without the differences that deduplicateSimilarURLs ignores to its key in found.
	canonical map[string]string
	// childSitemaps lists the sitemaps that robots.txt and the sitemap indexes name.
	childSitemaps []string
	childSeen     map[string]bool
	childFetched  int
}

func (h *RouteHandler) executeMap(ctx context.Context, payload map[string]any, hdr http.Header) (map[string]any, string, int) {
	if callerinput.HasCookies(payload) {
		return callerinput.CookiesRefused(true), "hub", http.StatusBadRequest
	}
	root, badURL := h.mapValidateRootURL(payload["url"])
	if root == nil {
		return map[string]any{"ok": false, "error": "invalid_url", "message": badURL}, "hub", http.StatusBadRequest
	}
	opts, refused := h.readMapOptions(ctx, root, payload)
	if refused != nil {
		return refused, "hub", http.StatusBadRequest
	}
	if opts.ephemeral {
		ctx = withSuppressHistory(ctx)
	}
	if h.deps.DispatchFetch == nil {
		return map[string]any{"ok": false, "error": "hub_unavailable"}, "hub", http.StatusServiceUnavailable
	}
	m := h.newSiteMap(root, opts, hdr)
	if via, status, ok := m.fetchSeeds(ctx); !ok {
		return map[string]any{"ok": false, "error": "map_fetch_failed"}, via, status
	}
	m.followMovedRoot()
	m.brandComHost = brandComHostOf(m.host)

	if !opts.sitemapOnly {
		m.addRoot()
	}
	m.readHomepage()
	m.readLlmsTxt()
	if !opts.ignoreSitemap {
		m.readRobots()
		if m.wikipedia {
			m.readWikipediaSitemap()
		}
		m.readSitemaps()
		m.readChildSitemaps(ctx)
	}
	m.mergeMarkdownTwins()
	return m.answer(m.rankedEntries())
}

// readMapOptions returns the answer to send in refused when the payload asks for something that is not allowed.
func (h *RouteHandler) readMapOptions(ctx context.Context, root *url.URL, payload map[string]any) (opts mapOptions, refused map[string]any) {
	opts.respectRobots = !(payload["respectRobots"] == false || payload["robots"] == false)
	if !opts.respectRobots && !IsRobotBypassedHost(root.String(), h.effectiveRobotsBypassHosts(ctx)) {
		host := hostOfURL(root.String())
		msg := "request 0: disabling robots.txt is not permitted for host \"" + host + "\""
		if host != "" && extract.ResolveAdapterPolicyForURL("https://"+host+"/").StrictRobots {
			msg = "request 0: disabling robots.txt is not permitted for strict-robots host \"" + host + "\""
		}
		return opts, map[string]any{"ok": false, "error": "robots_required", "message": msg, "via": "hub"}
	}
	var msg string
	var ok bool
	if opts.includePaths, msg, ok = readPathPatterns(payload, "includePaths"); ok {
		opts.excludePaths, msg, ok = readPathPatterns(payload, "excludePaths")
	}
	if !ok {
		return opts, map[string]any{"ok": false, "status": http.StatusBadRequest, "error": "invalid_pattern", "message": msg}
	}
	opts.regexOnFullURL = truthy(payload["regexOnFullURL"])
	opts.includeSubdomains = truthy(payload["includeSubdomains"])
	opts.includeOutsidePath = truthy(payload["includeOutsidePath"])
	opts.fast = truthy(payload["fastEdgeMap"])
	sitemapMode := lowerTrimmedString(payload["sitemap"])
	opts.sitemapOnly = sitemapMode == "only"
	opts.ignoreSitemap = !opts.sitemapOnly && (sitemapMode == "skip" || truthy(payload["ignoreSitemap"]) || opts.fast)
	opts.ignoreQueryParameters = truthy(payload["ignoreQueryParameters"])
	opts.deduplicateSimilarURLs = payload["deduplicateSimilarURLs"] != false
	opts.search = lowerTrimmedString(payload["search"])
	opts.limit = mapLimit(payload["limit"])
	opts.target = "auto"
	if t := strField(payload["target"]); t == "agent" || t == "container" {
		opts.target = t
	}
	opts.site = strings.TrimSpace(strField(payload["site"]))
	opts.ephemeral = boolField(payload["ephemeral"])
	return opts, nil
}

func lowerTrimmedString(v any) string {
	s, _ := v.(string)
	return strings.ToLower(strings.TrimSpace(s))
}

func mapLimit(v any) int {
	switch n := v.(type) {
	case float64:
		if !math.IsNaN(n) && !math.IsInf(n, 0) {
			return int(max(1, min(5000, math.Floor(n))))
		}
	case int:
		return max(1, min(5000, n))
	}
	return 500
}

func (h *RouteHandler) newSiteMap(root *url.URL, opts mapOptions, hdr http.Header) *siteMap {
	m := &siteMap{
		h: h, hdr: hdr, opts: opts, check: newMapTargetCheck(h.allowURL),
		root: root, rootURL: root.String(), origin: jsOrigin(root), host: jsHostname(root),
		subpath:   strings.TrimRight(jsPathname(root), "/"),
		via:       "hub",
		seeds:     map[string]*mapItem{},
		sources:   []mapSourceReport{},
		found:     &orderedMapEntries{m: map[string]*mapEntry{}},
		canonical: map[string]string{},
		childSeen: map[string]bool{},
	}
	parts := strings.FieldsFunc(m.subpath, func(r rune) bool { return r == '/' })
	if m.host == "github.com" && len(parts) >= 2 {
		m.repoPrefix = "/" + strings.ToLower(parts[0]) + "/" + strings.ToLower(parts[1])
	}
	if !opts.sitemapOnly && m.subpath != "" && m.repoPrefix == "" &&
		!strings.HasSuffix(strings.ToLower(m.subpath), "/llms.txt") &&
		(len(parts) == 1 || reMapSubpathDocsHint.MatchString(m.subpath)) {
		m.subLlmsURL = m.origin + m.subpath + "/llms.txt"
	}
	m.wikipedia = extract.IsWikipediaHost(m.host)
	if !opts.ignoreSitemap && m.wikipedia {
		m.cachedWikiURLs = getCachedWikipediaSitemapURLs(m.host, time.Now())
	}
	return m
}

// answer builds the reply from the entries in their final order.
func (m *siteMap) answer(items []*mapEntry) (map[string]any, string, int) {
	if m.nothingTried() {
		return map[string]any{
			"ok": false, "error": "map_sources_not_tried", "retryable": true,
			"message": "No discovery sources could be attempted within the request window; retry shortly.",
			"url":     m.rootURL, "sources": m.sources,
		}, m.via, http.StatusServiceUnavailable
	}
	if failCode, failStatus, failed := m.allLiveSourcesFailed(); failed {
		return map[string]any{
			"ok": false, "error": failCode, "retryable": failStatus == http.StatusServiceUnavailable,
			"message": "All live map discovery sources failed.",
			"url":     m.rootURL, "links": []string{}, "entries": []mapEntry{}, "total": 0, "sources": m.sources,
		}, m.via, failStatus
	}
	discovered := len(items)
	if len(items) > m.opts.limit {
		items = items[:m.opts.limit]
	}
	unexpanded := max(0, len(m.childSitemaps)-m.childFetched)
	links := make([]string, 0, len(items))
	entries := make([]mapEntry, 0, len(items))
	for _, e := range items {
		links = append(links, e.URL)
		entries = append(entries, *e)
	}
	out := map[string]any{
		"ok": true, "url": m.rootURL, "total": len(items), "links": links, "entries": entries, "sources": m.sources,
	}
	if discovered > len(items) || unexpanded > 0 {
		out["truncated"] = true
		out["hasMore"] = true
		out["discoveredTotal"] = discovered
		if unexpanded > 0 {
			out["unexpandedSitemaps"] = unexpanded
		}
	}
	if trace := m.trace(); len(trace) > 0 {
		out["trace"] = trace
	}
	return out, m.via, http.StatusOK
}

// nothingTried looks only at the sources requested in this run: a cached miss must not hide that no source was tried.
func (m *siteMap) nothingTried() bool {
	live := 0
	for _, s := range m.sources {
		if s.Cached {
			continue
		}
		live++
		if s.Outcome != "not_tried" {
			return false
		}
	}
	return live > 0
}

// allLiveSourcesFailed returns true when every live source failed with a hard origin/network outcome (never
// fabricating the root URL as a discovered link for NXDOMAIN or total WAF/error failures).
func (m *siteMap) allLiveSourcesFailed() (string, int, bool) {
	live, okCount, dnsCount := 0, 0, 0
	for _, s := range m.sources {
		if s.Cached {
			continue
		}
		live++
		switch s.Outcome {
		case string(classify.OutcomeOK), string(classify.OutcomeNotFound), string(classify.OutcomeGone):
			if s.Outcome == string(classify.OutcomeOK) {
				okCount++
			}
		case string(classify.OutcomeDNSNotFound):
			dnsCount++
		case string(classify.OutcomeChallenge), string(classify.OutcomeStop), string(classify.OutcomeRateLimited),
			string(classify.OutcomePaymentRequired), string(classify.OutcomeError), string(classify.OutcomeBlockedSSRF):
		default:
			okCount++
		}
	}
	if live == 0 || okCount > 0 {
		return "", 0, false
	}
	if dnsCount == live {
		return "dns_not_found", http.StatusUnprocessableEntity, true
	}
	allNotFound := true
	for _, s := range m.sources {
		if !s.Cached && s.Outcome != string(classify.OutcomeNotFound) && s.Outcome != string(classify.OutcomeGone) {
			allNotFound = false
			break
		}
	}
	if allNotFound {
		return "", 0, false
	}
	return "map_sources_failed", http.StatusBadGateway, true
}

func (m *siteMap) trace() []crawl.TraceStep {
	var steps []crawl.TraceStep
	for _, r := range m.seedResults {
		for _, step := range r.Trace {
			if !slices.Contains(steps, step) {
				steps = append(steps, step)
			}
		}
	}
	return steps
}

func truthy(v any) bool { return callerinput.Truthy(v) }
