// Declarative twin URL resolution, host and universal route matching, redirect trust and error-page
// checks, companion JSON merging, and ASCII case-folding helpers.
package extract

import (
	"bytes"
	"encoding/json"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

// ResolveDeclarativeTwin checks if `rawURL` matches any embedded declarative adapter and returns its 1-hop twin descriptor
// (with `page-key` twins enabled by default unless explicitly disabled via DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(false)}).
func ResolveDeclarativeTwin(rawURL string) (*DeclarativeTwinMatch, bool) {
	return ResolveDeclarativeTwinWithOptions(rawURL, DeclarativeResolveOptions{})
}

// ResolveDeclarativeTwinWithOptions checks if `rawURL` matches any embedded declarative adapter under the given options.
func ResolveDeclarativeTwinWithOptions(rawURL string, opts DeclarativeResolveOptions) (*DeclarativeTwinMatch, bool) {
	return resolveDeclarativeTwinWithRegistry(loadRegistry(), rawURL, opts)
}

func resolveDeclarativeTwinWithRegistry(reg *declarativeRegistry, rawURL string, opts DeclarativeResolveOptions) (*DeclarativeTwinMatch, bool) {
	trimmed := strings.TrimSpace(rawURL)
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return nil, false
	}
	if port := u.Port(); port != "" && port != "443" {
		return nil, false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if !IsSafePublicHostname(host) {
		return nil, false
	}
	var hostCandidates []*DeclarativeAdapterManifest
	seen := make(map[*DeclarativeAdapterManifest]bool)
	reg.forEachHostAdapter(host, func(a *DeclarativeAdapterManifest, _ *declarativeWildcard) {
		if a.hasTwinRoutes() && !seen[a] {
			seen[a] = true
			hostCandidates = append(hostCandidates, a)
		}
	})

	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	hashURL, hashParts, hasHashRoute := hashRouteAsPath(u)
	for _, adapter := range hostCandidates {
		adapter.ensureRoutes()
		if match, ok := resolveManifestTwinOnParsedURL(adapter, u, host, rawParts, opts); ok {
			return match, true
		}
		if hasHashRoute && adapter.HashRoutes {
			if match, ok := resolveManifestTwinOnParsedURL(adapter, hashURL, host, hashParts, opts); ok {
				return match, true
			}
		}
	}

	// Universal (any-domain) routes build twins from `{host}` plus path segments. On the Wayback replay host the path
	// belongs to the archived site, so `/web/<ts>/https://<store>/products/<h>.json` would yield
	// `https://web.archive.org/products/<h>.json` (always 404). Only adapters that list the replay host itself apply.
	if len(reg.universal) == 0 || IsWaybackReplayHost(host) {
		return nil, false
	}

	for _, entry := range reg.universalRoutesFor(u, host, rawParts, seen) {
		if match, ok := resolveSingleTwinRouteOnParsedURL(entry.adapter, entry.route, u, host, rawParts, opts); ok {
			return match, true
		}
	}
	return nil, false
}

// forEachHostAdapter calls visit for each adapter whose domains claim host, exact names first. claim is the wildcard that
// matched, or nil for an exact name. An adapter comes up once for each domain that matches.
func (reg *declarativeRegistry) forEachHostAdapter(host string, visit func(a *DeclarativeAdapterManifest, claim *declarativeWildcard)) {
	for _, a := range reg.byHost[host] {
		visit(a, nil)
	}
	visitMatches := func(wildcards []declarativeWildcard) {
		for i := range wildcards {
			if w := &wildcards[i]; w.matchesHost(host) {
				visit(w.adapter, w)
			}
		}
	}
	if tail := lastTwoLabelsHost(host); tail != "" {
		visitMatches(reg.wildcardBySuffix[tail])
	}
	visitMatches(reg.wildcardsOther)
}

func (w *declarativeWildcard) matchesHost(host string) bool {
	switch w.kind {
	case "suffix":
		return strings.HasSuffix(host, w.pattern) && len(host) > len(w.pattern)
	case "prefix":
		return strings.HasPrefix(host, w.pattern) && len(host) > len(w.pattern)
	case "infix":
		return matchesHostPatternLinear(host, w.pattern)
	}
	return false
}

// universalRoutesFor returns the any-host twin routes that could match u, in the order the adapters declare them. It
// reads them from the indexes, so a URL is not tried against every route. Adapters in skip are left out.
func (reg *declarativeRegistry) universalRoutesFor(u *url.URL, host string, rawParts []string, skip map[*DeclarativeAdapterManifest]bool) []*universalRouteEntry {
	var routes []*universalRouteEntry
	add := func(list []*universalRouteEntry) {
		for _, e := range list {
			if !skip[e.adapter] {
				routes = append(routes, e)
			}
		}
	}
	add(reg.univByExactHost[host])
	if tail := lastTwoLabelsHost(host); tail != "" {
		add(reg.univByHostSubdomain[tail])
	}
	if len(reg.univSocrata) > 0 && isLikelySocrataHost(host) {
		add(reg.univSocrata)
	}
	if len(reg.univArcgis) > 0 && isArcgisRestLayerPath(u.Path) {
		add(reg.univArcgis)
	}
	if len(reg.univByFirstSeg) > 0 {
		firstSeg := ""
		if len(rawParts) > 0 {
			firstSeg = rawParts[0]
			if decoded, err := url.PathUnescape(firstSeg); err == nil {
				firstSeg = decoded
			}
		}
		add(reg.univByFirstSeg[strings.ToLower(firstSeg)])
	}
	if u.RawQuery != "" && len(reg.univByQueryKey) > 0 {
		for name := range u.Query() {
			add(reg.univByQueryKey[name])
		}
	}
	add(reg.univFallback)

	// One route can come from several indexes, such as two query keys.
	byOrder := func(a, b *universalRouteEntry) int { return a.order - b.order }
	slices.SortStableFunc(routes, byOrder)
	return slices.CompactFunc(routes, func(a, b *universalRouteEntry) bool { return a.order == b.order })
}

// twinAuthMode returns how a twin request signs in: the route's own mode, or else the adapter's.
func twinAuthMode(adapter *DeclarativeAdapterManifest, route DeclarativeRouteSpec) string {
	if mode := strings.TrimSpace(route.Twin.AuthMode); mode != "" {
		return mode
	}
	return strings.TrimSpace(adapter.AuthMode)
}

// twinNeedsPageKeyOptIn reports whether a twin uses a key found in the page, which callers can turn off.
func twinNeedsPageKeyOptIn(adapter *DeclarativeAdapterManifest, route DeclarativeRouteSpec) bool {
	return route.Twin.RequiresPageKeyOptIn ||
		twinAuthMode(adapter, route) == "page-key" ||
		(strings.TrimSpace(route.Twin.AuthMode) == "" && adapter.RequiresPageKeyOptIn)
}

func resolveManifestTwinOnParsedURL(adapter *DeclarativeAdapterManifest, u *url.URL, host string, rawParts []string, opts DeclarativeResolveOptions) (*DeclarativeTwinMatch, bool) {
	for _, route := range adapter.Routes {
		if match, ok := resolveSingleTwinRouteOnParsedURL(adapter, route, u, host, rawParts, opts); ok {
			return match, true
		}
	}
	return nil, false
}

func resolveSingleTwinRouteOnParsedURL(adapter *DeclarativeAdapterManifest, route DeclarativeRouteSpec, u *url.URL, host string, rawParts []string, opts DeclarativeResolveOptions) (*DeclarativeTwinMatch, bool) {
	if twinNeedsPageKeyOptIn(adapter, route) && !allowPageKeyTwinsEnabled(opts.AllowPageKeyTwins) {
		return nil, false
	}
	params, matched := matchDeclarativeRoute(route.Match, u, host, rawParts)
	if !matched {
		return nil, false
	}
	fetchURL, okURL := buildResolvedTwinURL(route, u, host, params)
	if !okURL {
		return nil, false
	}
	twinID := route.Twin.ID
	if twinID == "" {
		twinID = adapter.ID
	}
	kind := classify.KindJSON
	if route.Twin.Kind == "text" {
		kind = classify.KindText
	}
	cleanOrig := *u
	cleanOrig.Fragment = ""
	cleanOrig.User = nil
	fallbackFetchURL := ""
	if adapter.ID == "aem" && strings.HasSuffix(fetchURL, ".model.json") {
		candInf := fetchURL[:len(fetchURL)-len(".model.json")] + ".infinity.json"
		if isSafePublicTwinURL(candInf) {
			fallbackFetchURL = candInf
		}
	}
	if fallbackFetchURL == "" && route.Twin.FallbackFetchURL != "" {
		fbRoute := route
		fbRoute.Twin.FetchURL = route.Twin.FallbackFetchURL
		fbRoute.Twin.OverridePathIf = nil
		if fb, okFb := buildResolvedTwinURL(fbRoute, u, host, params); okFb && isSafePublicTwinURL(fb) && sameURLHost(fb, fetchURL) {
			fallbackFetchURL = fb
		}
	}
	var companionURL, companionField, companionAccept string
	var companionParamsFromJSON map[string][]string
	companionMax := 0
	if c := route.Twin.Companion; c != nil {
		cRoute := route
		cRoute.Twin.FetchURL = c.FetchURL
		cRoute.Twin.OverridePathIf = nil
		cRoute.Twin.SetQueryParams = nil
		cRoute.Twin.DefaultQueryParams = nil
		cRoute.Twin.ForwardQueryParams = nil
		if len(c.ParamsFromJSON) == 0 {
			if cu, okC := buildResolvedTwinURL(cRoute, u, host, params); okC && isSafePublicTwinURL(cu) {
				companionURL = cu
				companionField = c.IntoField
				companionAccept = "text/markdown"
				if strings.TrimSpace(c.Accept) != "" {
					companionAccept = normalizeDeclarativeAccept("text", c.Accept)
				}
				companionMax = c.MaxBytes
				if companionMax == 0 {
					companionMax = defaultTwinCompanionMaxBytes
				}
			}
		} else {
			sampleParams := make(map[string]string, len(params)+len(c.ParamsFromJSON))
			for k, v := range params {
				sampleParams[k] = v
			}
			for k := range c.ParamsFromJSON {
				if _, exists := sampleParams[k]; !exists {
					sampleParams[k] = "sample"
				}
			}
			if sampleCU, okC := buildResolvedTwinURL(cRoute, u, host, sampleParams); okC && isSafePublicTwinURL(sampleCU) {
				// Expand URL-matched params now while preserving {jsonParam} placeholders for post-fetch JSON lookup.
				tpl := expandTemplate(c.FetchURL, func(key string) string {
					if _, fromJSON := c.ParamsFromJSON[key]; fromJSON {
						return "{" + key + "}"
					}
					if v, okV := params[key]; okV {
						return url.PathEscape(v)
					}
					return ""
				})
				companionURL = tpl
				companionField = c.IntoField
				companionAccept = "text/markdown"
				if strings.TrimSpace(c.Accept) != "" {
					companionAccept = normalizeDeclarativeAccept("text", c.Accept)
				}
				companionMax = c.MaxBytes
				if companionMax == 0 {
					companionMax = defaultTwinCompanionMaxBytes
				}
				companionParamsFromJSON = make(map[string][]string, len(c.ParamsFromJSON))
				for k, paths := range c.ParamsFromJSON {
					companionParamsFromJSON[k] = append([]string(nil), paths...)
				}
			}
		}
	}
	var hdrsCopy map[string]string
	if len(route.Twin.Headers) > 0 {
		hdrsCopy = make(map[string]string, len(route.Twin.Headers))
		for hk, hv := range route.Twin.Headers {
			hdrsCopy[hk] = hv
		}
	}
	reqBody := route.Twin.RequestBody
	if reqBody != "" {
		reqBody = expandTemplate(reqBody, func(key string) string {
			var val string
			switch key {
			case "host":
				val = host
			case "origin":
				val = "https://" + host
			default:
				val = params[key]
			}
			encoded, mErr := json.Marshal(val)
			if mErr != nil || len(encoded) < 2 {
				return ""
			}
			return string(encoded[1 : len(encoded)-1])
		})
	}
	return &DeclarativeTwinMatch{
		ID:                      twinID,
		AdapterID:               adapter.ID,
		FetchURL:                fetchURL,
		FallbackFetchURL:        fallbackFetchURL,
		CompanionURL:            companionURL,
		CompanionField:          companionField,
		CompanionAccept:         companionAccept,
		CompanionMaxBytes:       companionMax,
		CompanionParamsFromJSON: companionParamsFromJSON,
		Kind:                    kind,
		Accept:                  normalizeDeclarativeAccept(route.Twin.Kind, route.Twin.Accept),
		Method:                  strings.ToUpper(strings.TrimSpace(route.Twin.Method)),
		RequestBody:             reqBody,
		ContentType:             strings.TrimSpace(route.Twin.ContentType),
		Headers:                 hdrsCopy,
		RequiresPageKeyOptIn:    twinNeedsPageKeyOptIn(adapter, route),
		AuthMode:                twinAuthMode(adapter, route),
		UserAgentProfile:        adapter.UserAgentProfile,
		MinIntervalMs:           adapter.MinIntervalMs,
		MaxCacheTtlMs:           adapter.MaxCacheTtlMs,
		MaxConcurrent:           adapter.MaxConcurrent,
		StrictRobots:            adapter.StrictRobots,
		route:                   route,
		params:                  params,
		origURL:                 cleanOrig.String(),
		domains:                 append([]string(nil), adapter.Domains...),
		universalEngine:         adapter.UniversalEngine,
	}, true
}

// ValidateRedirectTarget reports whether the adapter's data may be read from finalURL, the address a request for FetchURL
// ended at. See ValidateTwinRedirectFull for the rules.
func (m *DeclarativeTwinMatch) ValidateRedirectTarget(finalURL string) bool {
	if m == nil {
		return false
	}
	if finalURL == "" {
		return true
	}
	clean, _, _ := strings.Cut(finalURL, "#")
	if !isSafePublicTwinURL(clean) {
		return false
	}
	id := m.AdapterID
	if id == "" {
		id = m.ID
	}
	trusted, errorPage := validateTwinRedirect(id, m.FetchURL, clean, "", m.domains, m.universalEngine)
	return trusted && !errorPage
}

var (
	reWorkdayHostTenant     = newLazyRegexp(`^([a-z0-9-]+)\.(?:wd\d+\.)?(myworkday(?:jobs|site)\.com)$`)
	reTwinRedirectErrorPath = newLazyRegexp(`(?i)(?:^|/)(?:errors?|40[34](?:-page)?|not-?found|page-?not-?found(?:-sub)?|notfound|sorrypages?)(?:\.[a-z0-9]{1,8})?(?:/|$)`)
	reOfacSdnS3Path         = newLazyRegexp(`(?i)^/(?:Published/(?:Current|(?:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/)?\d{4}-\d{2}-\d{2}(?:/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})?)|exports)/(?:SDN|CONS_PRIM|SDN_ENHANCED)\.XML$`)

	nonDeclarativeATSTrustedHosts = map[string][]string{
		"greenhouse-board":    {"boards-api.greenhouse.io", "boards-api.eu.greenhouse.io", "boards.greenhouse.io", "job-boards.greenhouse.io"},
		"greenhouse-eu-board": {"boards-api.eu.greenhouse.io", "boards-api.greenhouse.io", "eu-boards.greenhouse.io", "job-boards.eu.greenhouse.io"},
		"greenhouse-job":      {"boards-api.greenhouse.io", "boards-api.eu.greenhouse.io", "boards.greenhouse.io", "job-boards.greenhouse.io", "eu-boards.greenhouse.io", "job-boards.eu.greenhouse.io"},
		"ashby-board":         {"api.ashbyhq.com", "jobs.ashbyhq.com"},
		"ashby-job":           {"api.ashbyhq.com", "jobs.ashbyhq.com"},
		"lever-board":         {"api.lever.co", "api.eu.lever.co", "jobs.lever.co", "jobs.eu.lever.co"},
		"lever-eu-board":      {"api.eu.lever.co", "api.lever.co", "jobs.eu.lever.co", "jobs.lever.co"},
		"lever-job":           {"api.lever.co", "api.eu.lever.co", "jobs.lever.co", "jobs.eu.lever.co"},
		"workable-board":      {"apply.workable.com"},
		"workable-job":        {"apply.workable.com"},
		"gem-board":           {"api.gem.com", "jobs.gem.com"},
		"rippling-board":      {"api.rippling.com", "ats.rippling.com"},
		"rippling-job":        {"api.rippling.com", "ats.rippling.com"},
		"weworkremotely-feed": {"weworkremotely.com", "www.weworkremotely.com"},
		"himalayas-feed":      {"himalayas.app", "www.himalayas.app"},
		"workingnomads-feed":  {"workingnomads.com", "www.workingnomads.com"},
	}
)

func isOfacSdnTrustedSourceURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || strings.ToLower(u.Scheme) != "https" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "sanctionslistservice.ofac.treas.gov" {
		return true
	}
	return host == "www.treasury.gov" && strings.EqualFold(u.Path, "/ofac/downloads/sdn.xml")
}

func isCoverArtArchiveSourceURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || strings.ToLower(u.Scheme) != "https" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	return host == "coverartarchive.org" || host == "www.coverartarchive.org"
}

// IsTwinRedirectErrorPage reports whether finalURL redirected away from fetchURL onto a generic error, 404, or registration landing path.
func IsTwinRedirectErrorPage(fetchURL, finalURL string) bool {
	if finalURL == "" || finalURL == fetchURL {
		return false
	}
	finParsed, err1 := url.Parse(finalURL)
	initParsed, err2 := url.Parse(fetchURL)
	if err1 != nil || err2 != nil {
		return false
	}
	finalPath := finParsed.Path
	if finalPath == "" {
		finalPath = "/"
	}
	initPath := initParsed.Path
	if initPath == "" {
		initPath = "/"
	}
	if finalPath == initPath {
		return false
	}
	finHost := strings.TrimSuffix(strings.ToLower(finParsed.Hostname()), ".")
	initHost := strings.TrimSuffix(strings.ToLower(initParsed.Hostname()), ".")
	if (finHost == "transtats.bts.gov" || finHost == "www.transtats.bts.gov" || initHost == "transtats.bts.gov" || initHost == "www.transtats.bts.gov") &&
		(strings.EqualFold(finalPath, "/homepage.asp") || strings.EqualFold(finalPath, "/homepage.asp/")) &&
		!strings.EqualFold(initPath, "/homepage.asp") && !strings.EqualFold(initPath, "/homepage.asp/") {
		return true
	}
	if (finHost == "strava.com" || finHost == "www.strava.com") &&
		(strings.EqualFold(finalPath, "/register/free") || strings.EqualFold(finalPath, "/register/free/")) {
		return true
	}
	if (finHost == "typeform.com" || finHost == "www.typeform.com") &&
		(strings.EqualFold(finalPath, "/explore") || strings.EqualFold(finalPath, "/explore/")) &&
		strings.Contains(strings.ToLower(finParsed.RawQuery), "typeform-incorrecturl") {
		return true
	}
	return reTwinRedirectErrorPath.MatchString(finalPath)
}

// ValidateTwinRedirectFull validates whether finalURL is a trusted redirect destination for twinID starting from initialFetchURL,
// and also reports whether finalURL landed on an error page. Another host is trusted only when the adapter names it, and
// never for an adapter that serves many sites.
func ValidateTwinRedirectFull(twinID, initialFetchURL, finalURL, selfHost string) (trusted bool, errorPage bool) {
	var domains []string
	universal := false
	if bm := LookupBuiltInManifest(strings.TrimSpace(twinID)); bm != nil {
		domains, universal = bm.Domains, bm.UniversalEngine
	}
	return validateTwinRedirect(twinID, initialFetchURL, finalURL, selfHost, domains, universal)
}

func validateTwinRedirect(twinID, initialFetchURL, finalURL, selfHost string, domains []string, universal bool) (trusted bool, errorPage bool) {
	trimmedFinal := strings.TrimSpace(finalURL)
	if trimmedFinal == "" {
		return true, false
	}
	errorPage = IsTwinRedirectErrorPage(initialFetchURL, trimmedFinal)
	finalParsed, errF := url.Parse(trimmedFinal)
	initParsed, errI := url.Parse(strings.TrimSpace(initialFetchURL))
	if errF != nil || errI != nil || strings.ToLower(finalParsed.Scheme) != "https" || finalParsed.User != nil {
		return false, errorPage
	}
	if port := finalParsed.Port(); port != "" && port != "443" {
		return false, errorPage
	}
	finalHost := strings.TrimSuffix(strings.ToLower(finalParsed.Hostname()), ".")
	initHost := strings.TrimSuffix(strings.ToLower(initParsed.Hostname()), ".")
	if !isOtherPublicHost(finalHost, selfHost) {
		return false, errorPage
	}
	finalPath := finalParsed.Path
	if finalPath == "" {
		finalPath = "/"
	}
	initPath := initParsed.Path
	if initPath == "" {
		initPath = "/"
	}
	if trimmedFinal != initialFetchURL {
		if reTwinRedirectErrorPath.MatchString(finalPath) && !reTwinRedirectErrorPath.MatchString(initPath) {
			return false, true
		}
		if (finalHost == "transtats.bts.gov" || finalHost == "www.transtats.bts.gov" || initHost == "transtats.bts.gov" || initHost == "www.transtats.bts.gov") &&
			(strings.EqualFold(finalPath, "/homepage.asp") || strings.EqualFold(finalPath, "/homepage.asp/")) &&
			!strings.EqualFold(initPath, "/homepage.asp") && !strings.EqualFold(initPath, "/homepage.asp/") {
			return false, true
		}
		if (finalHost == "strava.com" || finalHost == "www.strava.com") &&
			(strings.EqualFold(finalPath, "/register/free") || strings.EqualFold(finalPath, "/register/free/")) &&
			!strings.EqualFold(initPath, "/register/free") && !strings.EqualFold(initPath, "/register/free/") {
			return false, true
		}
		if (finalHost == "typeform.com" || finalHost == "www.typeform.com") &&
			(strings.EqualFold(finalPath, "/explore") || strings.EqualFold(finalPath, "/explore/")) &&
			strings.Contains(strings.ToLower(finalParsed.RawQuery), "typeform-incorrecturl") &&
			!strings.Contains(strings.ToLower(initParsed.RawQuery), "typeform-incorrecturl") {
			return false, true
		}
		finErr := strings.ToLower(finalParsed.Query().Get("error"))
		initErr := strings.ToLower(initParsed.Query().Get("error"))
		if (finErr == "true" || finErr == "1") && initErr != "true" && initErr != "1" {
			return false, errorPage
		}
	}
	if finalHost == initHost {
		return true, errorPage
	}
	id := strings.TrimSpace(twinID)
	if id == "" {
		return false, errorPage
	}
	if (id == "shopify" || id == "shopify-catalog-page") && sameCustomShopHost(initHost, finalHost) {
		return true, errorPage
	}
	if id == "workday-job" || id == "workday-board" {
		initM := reWorkdayHostTenant.FindStringSubmatch(initHost)
		finalM := reWorkdayHostTenant.FindStringSubmatch(finalHost)
		return len(initM) == 3 && len(finalM) == 3 && initM[1] == finalM[1] && initM[2] == finalM[2], errorPage
	}
	if id == "ofac-sdn" && isOfacSdnTrustedSourceURL(initialFetchURL) && finalHost == "wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com" {
		return reOfacSdnS3Path.MatchString(finalPath), errorPage
	}
	if id == "musicbrainz-coverart" && isCoverArtArchiveSourceURL(initialFetchURL) && (finalHost == "archive.org" || strings.HasSuffix(finalHost, ".archive.org")) {
		return true, errorPage
	}
	if atsHosts, ok := nonDeclarativeATSTrustedHosts[id]; ok {
		for _, h := range atsHosts {
			if finalHost == h {
				return true, errorPage
			}
		}
		return false, errorPage
	}
	if IsPublicOrPrivateSuffix(finalHost) || HasPrivateSharedHostingSuffix(finalHost) {
		return false, errorPage
	}
	for _, d := range domains {
		if strings.Contains(d, "*") {
			return false, errorPage
		}
	}
	if universal {
		// Universal adapters may cross hosts only when both origin and destination are explicitly
		// declared non-wildcard hosts within the same subdomain hierarchy (for example,
		// jira.mariadb.org migrating to home.jira.mariadb.org), never across unrelated tenants.
		if IsPublicOrPrivateSuffix(initHost) || HasPrivateSharedHostingSuffix(initHost) {
			return false, errorPage
		}
		if !strings.HasSuffix(finalHost, "."+initHost) && !strings.HasSuffix(initHost, "."+finalHost) {
			return false, errorPage
		}
		initDeclared, finalDeclared := false, false
		for _, d := range domains {
			if matchesHostPatternLinear(initHost, d) {
				initDeclared = true
			}
			if matchesHostPatternLinear(finalHost, d) {
				finalDeclared = true
			}
		}
		return initDeclared && finalDeclared, errorPage
	}
	for _, d := range domains {
		if matchesHostPatternLinear(finalHost, d) {
			return true, errorPage
		}
	}
	return false, errorPage
}

func buildResolvedTwinURL(route DeclarativeRouteSpec, u *url.URL, host string, params map[string]string) (string, bool) {
	twin := route.Twin
	var candidate string
	if twin.FetchURL == "{requestUrl}" {
		cloned := *u
		cloned.Fragment = ""
		cloned.User = nil
		cloned.Host = host
		if twin.OverridePathIf != nil {
			cleanCur := strings.TrimRight(cloned.Path, "/")
			if cleanCur == "" {
				cleanCur = "/"
			}
			for _, mp := range twin.OverridePathIf.MatchPaths {
				want := strings.TrimRight(mp, "/")
				if want == "" {
					want = "/"
				}
				if strings.EqualFold(cleanCur, want) {
					cloned.Path = twin.OverridePathIf.NewPath
					cloned.RawPath = ""
					break
				}
			}
		}
		if len(twin.DefaultQueryParams) > 0 || len(twin.SetQueryParams) > 0 {
			q := cloned.Query()
			queryModified := false
			for k, v := range twin.DefaultQueryParams {
				if q.Get(k) == "" {
					q.Set(k, v)
					queryModified = true
				}
			}
			for k, v := range twin.SetQueryParams {
				var toDelete []string
				for existingKey := range q {
					if existingKey != k && strings.EqualFold(existingKey, k) {
						toDelete = append(toDelete, existingKey)
					}
				}
				for _, dk := range toDelete {
					q.Del(dk)
					queryModified = true
				}
				if q.Get(k) != v || len(q[k]) != 1 {
					q.Set(k, v)
					queryModified = true
				}
			}
			if queryModified {
				keys := make([]string, 0, len(q))
				for k := range q {
					keys = append(keys, k)
				}
				sort.Slice(keys, func(i, j int) bool {
					if keys[i] == "ss" && keys[j] == "in_iframe" {
						return true
					}
					if keys[i] == "in_iframe" && keys[j] == "ss" {
						return false
					}
					return keys[i] < keys[j]
				})
				var qParts []string
				for _, k := range keys {
					ek := url.QueryEscape(k)
					for _, v := range q[k] {
						qParts = append(qParts, ek+"="+url.QueryEscape(v))
					}
				}
				cloned.RawQuery = strings.Join(qParts, "&")
			}
		}
		candidate = cloned.String()
	} else {
		rawSet := make(map[string]bool, len(twin.RawPathParams))
		for _, rp := range twin.RawPathParams {
			rawSet[rp] = true
		}
		candidate = expandTemplate(twin.FetchURL, func(key string) string {
			switch key {
			case "host":
				return host
			case "origin":
				return "https://" + host
			case "baseCleanUrl":
				return "https://" + host + strings.TrimRight(u.Path, "/")
			}
			val := params[key]
			if rawSet[key] {
				return encodeSafeSubpath(val)
			}
			return encodeURIComponent(val)
		})
		if hostTemplate, ok := templatedFetchHost(twin.FetchURL); ok && !resolvedHostKeepsFixedDomain(candidate, hostTemplate) {
			return "", false
		}
		candidate = forwardTwinQueryParams(candidate, twin.ForwardQueryParams, u)
	}
	if !isSafePublicTwinURL(candidate) {
		return "", false
	}
	return candidate, true
}

// templatedFetchHost returns the host part of an absolute fetchUrl template when placeholders other than {host} fill
// it, as in https://{tenant}.api.example.com/v1.
func templatedFetchHost(template string) (string, bool) {
	rest, absolute := strings.CutPrefix(template, "https://")
	if !absolute {
		return "", false
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	if rest == "{host}" || !strings.Contains(rest, "{") {
		return "", false
	}
	return rest, true
}

// fixedDomainOfHostTemplate returns the text after the last placeholder of a host template when it is a domain the
// placeholders can only prefix (".api.example.com"). A value decides the host only below that domain.
func fixedDomainOfHostTemplate(hostTemplate string) (string, bool) {
	tail := strings.ToLower(hostTemplate[strings.LastIndexByte(hostTemplate, '}')+1:])
	if len(tail) < 2 || tail[0] != '.' || strings.ContainsAny(tail, ":@{") {
		return "", false
	}
	return tail, true
}

// resolvedHostKeepsFixedDomain reports whether a URL built from a template with placeholders in its host still
// names a host under the template's fixed domain. Without this a value holding "/" would end the host early.
func resolvedHostKeepsFixedDomain(resolved, hostTemplate string) bool {
	tail, ok := fixedDomainOfHostTemplate(hostTemplate)
	if !ok {
		return false
	}
	u, err := url.Parse(resolved)
	return err == nil && strings.HasSuffix(strings.ToLower(u.Hostname()), tail)
}

// forwardTwinQueryParamsGo sets each forwarded query parameter that the page URL carries exactly once with a valid
// value on the fetch URL, replacing a value the template gave it.
func forwardTwinQueryParams(fetchURL string, specs []DeclarativeQueryParamSpec, page *url.URL) string {
	if len(specs) == 0 || page == nil || page.RawQuery == "" {
		return fetchURL
	}
	fu, err := url.Parse(fetchURL)
	if err != nil {
		return fetchURL
	}
	pageQuery := page.Query()
	changed := false
	q := fu.Query()
	for _, spec := range specs {
		name := strings.TrimSpace(spec.Name)
		if name == "" {
			continue
		}
		var vals []string
		for k, vs := range pageQuery {
			if strings.EqualFold(k, name) {
				vals = append(vals, vs...)
			}
		}
		if len(vals) != 1 || !validateDeclarativeParam(vals[0], spec.Charset, spec.AllowValues, nil, spec.MinLen, spec.MaxLen) {
			continue
		}
		q.Set(name, applyParamTransform(vals[0], spec.Transform))
		changed = true
	}
	if !changed {
		return fetchURL
	}
	fu.RawQuery = q.Encode()
	return fu.String()
}

func normalizeDeclarativeAccept(kind, rawAccept string) string {
	if kind != "text" {
		if strings.TrimSpace(rawAccept) == "" {
			return "application/json"
		}
		return strings.TrimSpace(rawAccept)
	}
	trimmed := strings.ToLower(strings.TrimSpace(rawAccept))
	if isAllowedGoKindTextAccept(trimmed) {
		return trimmed
	}
	for _, rawPart := range strings.Split(trimmed, ",") {
		primary := strings.TrimSpace(strings.SplitN(rawPart, ";", 2)[0])
		if isAllowedGoKindTextAccept(primary) {
			return primary
		}
	}
	return "text/plain"
}

func isAllowedGoKindTextAccept(mime string) bool {
	switch mime {
	case "text/html", "text/markdown", "text/x-markdown", "application/xml", "text/xml", "application/rss+xml", "application/atom+xml", "application/json", "application/vnd.github.raw+json", "text/calendar", "text/plain":
		return true
	default:
		return false
	}
}

// IsSafeDeclarativeTwinURL reports whether raw is a safe public HTTPS declarative twin URL.
func IsSafeDeclarativeTwinURL(raw string) bool {
	return isSafePublicTwinURL(raw)
}

// validTwinFallbackFetchURLGo accepts an empty value or an absolute https:// template without {host}/{origin}
// placeholders or backslashes. Resolution additionally requires the expanded URL to share the primary's host.
func validTwinFallbackFetchURL(fb string) bool {
	if fb == "" {
		return true
	}
	return strings.HasPrefix(fb, "https://") && !strings.Contains(fb, `\`) &&
		!strings.Contains(fb, "{host}") && !strings.Contains(fb, "{origin}")
}

// isValidCompanionFieldGo accepts a top-level JSON field name of ASCII letters, digits, '_' or '-' (1-64 chars).
func isValidCompanionField(f string) bool {
	if f == "" || len(f) > 64 {
		return false
	}
	for i := 0; i < len(f); i++ {
		c := f[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// TwinNeedsCompanion reports whether a twin's JSON object lacks a non-empty string or object at field, so the
// companion document is worth fetching. A body that is not a JSON object never needs one.
func TwinNeedsCompanion(rawJSON, field string) bool {
	if !isValidCompanionField(field) {
		return false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawJSON), &obj); err != nil || obj == nil {
		return false
	}
	cur, ok := obj[field]
	if !ok {
		return true
	}
	trimmed := bytes.TrimSpace(cur)
	if len(trimmed) > 2 && trimmed[0] == '{' {
		return false
	}
	var str string
	return json.Unmarshal(cur, &str) != nil || strings.TrimSpace(str) == ""
}

// ResolveTwinCompanionURL resolves a companion URL template, expanding any paramsFromJson placeholders from the
// primary twin's JSON body with strict single-segment path validation and same-host verification.
func ResolveTwinCompanionURL(rawTemplate string, paramsFromJSON map[string][]string, rawJSON string) (string, bool) {
	if rawTemplate == "" {
		return "", false
	}
	if len(paramsFromJSON) == 0 {
		return rawTemplate, isSafePublicTwinURL(rawTemplate)
	}
	sampleURL := expandTemplate(rawTemplate, func(string) string { return "sample" })
	if !isSafePublicTwinURL(sampleURL) {
		return "", false
	}
	var root any
	if err := json.Unmarshal([]byte(rawJSON), &root); err != nil || root == nil {
		return "", false
	}
	resolvedVals := make(map[string]string, len(paramsFromJSON))
	for k, paths := range paramsFromJSON {
		val := lookupCompanionJSONScalar(root, paths)
		if !isSafeCompanionPathSegment(val) {
			return "", false
		}
		resolvedVals[k] = url.PathEscape(val)
	}
	resolved := expandTemplate(rawTemplate, func(key string) string {
		return resolvedVals[key]
	})
	if strings.ContainsAny(resolved, "{}") || !isSafePublicTwinURL(resolved) || !sameURLHost(resolved, sampleURL) {
		return "", false
	}
	return resolved, true
}

func lookupCompanionJSONScalar(root any, paths []string) string {
	for _, path := range paths {
		cur := root
		ok := true
		for _, seg := range strings.Split(path, ".") {
			if seg == "" {
				ok = false
				break
			}
			switch node := cur.(type) {
			case map[string]any:
				val, exists := node[seg]
				if !exists {
					ok = false
					break
				}
				cur = val
			case []any:
				idx, err := strconv.Atoi(seg)
				if err != nil || idx < 0 || idx >= len(node) {
					ok = false
					break
				}
				cur = node[idx]
			default:
				ok = false
			}
			if !ok {
				break
			}
		}
		if !ok || cur == nil {
			continue
		}
		switch v := cur.(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
	}
	return ""
}

func isSafeCompanionPathSegment(val string) bool {
	if val == "" || len(val) > 128 || val == "." || val == ".." || strings.Contains(val, "..") {
		return false
	}
	for i := 0; i < len(val); i++ {
		c := val[i]
		if c <= 0x20 || c >= 0x7f || c == '/' || c == '\\' || c == '?' || c == '#' {
			return false
		}
	}
	return true
}

// MergeTwinCompanionTyped splices a companion document into the twin's JSON object as field. When accept is
// application/json and companion is a valid JSON object, it splices the object directly; otherwise it splices text via
// MergeTwinCompanion.
func MergeTwinCompanionTyped(rawJSON, field, companion, accept string) (string, bool) {
	if !strings.EqualFold(strings.TrimSpace(accept), "application/json") {
		return MergeTwinCompanion(rawJSON, field, companion)
	}
	trimmed := strings.TrimSpace(companion)
	if !isValidCompanionField(field) || len(trimmed) < 2 || trimmed[0] != '{' || !json.Valid([]byte(trimmed)) {
		return rawJSON, false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawJSON), &obj); err != nil || obj == nil {
		return rawJSON, false
	}
	if cur, ok := obj[field]; ok {
		curTrim := bytes.TrimSpace(cur)
		if len(curTrim) > 2 && curTrim[0] == '{' {
			return rawJSON, false
		}
		var str string
		if json.Unmarshal(cur, &str) == nil && strings.TrimSpace(str) != "" {
			return rawJSON, false
		}
	}
	obj[field] = json.RawMessage(trimmed)
	out, err := json.Marshal(obj)
	if err != nil {
		return rawJSON, false
	}
	return string(out), true
}

// MergeTwinCompanion splices a companion document's text into the twin's JSON object as field, unless the
// object already carries a non-empty string there. It returns the merged JSON and true, or the input and false
// when the body is not a JSON object, the field name is invalid, or the companion text is empty.
func MergeTwinCompanion(rawJSON, field, companion string) (string, bool) {
	if !isValidCompanionField(field) || strings.TrimSpace(companion) == "" {
		return rawJSON, false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawJSON), &obj); err != nil || obj == nil {
		return rawJSON, false
	}
	if cur, ok := obj[field]; ok {
		var str string
		if json.Unmarshal(cur, &str) == nil && strings.TrimSpace(str) != "" {
			return rawJSON, false
		}
	}
	enc, err := json.Marshal(companion)
	if err != nil {
		return rawJSON, false
	}
	obj[field] = enc
	out, err := json.Marshal(obj)
	if err != nil {
		return rawJSON, false
	}
	return string(out), true
}

// hashRouteAsPathGo rewrites a hash-routed SPA URL (path "/" or empty, fragment "/a/b?x=1") into the equivalent
// path URL (https://host/a/b?x=1) for adapters that declare hashRoutes. It returns false for any other URL.
func hashRouteAsPath(u *url.URL) (*url.URL, []string, bool) {
	if u == nil || (u.Path != "" && u.Path != "/") || !strings.HasPrefix(u.Fragment, "/") || len(u.Fragment) > 2048 {
		return nil, nil, false
	}
	routed, err := url.Parse("https://" + u.Host + u.Fragment)
	if err != nil || routed.Host != u.Host || routed.Path == "" || routed.Path == "/" {
		return nil, nil, false
	}
	routed.Fragment = ""
	return routed, splitNonEmptyEscapedSegments(routed.EscapedPath()), true
}

// sameURLHostGo reports whether two absolute URLs share a hostname (case-insensitive), so a declared twin
// fallback can never reach a host the primary twin did not.
func sameURLHost(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil || ua.Hostname() == "" {
		return false
	}
	return strings.EqualFold(ua.Hostname(), ub.Hostname())
}

func isSafePublicTwinURL(raw string) bool {
	if !strings.HasPrefix(raw, "https://") || strings.ContainsAny(raw, " \t\r\n\\") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" {
		return false
	}
	if port := u.Port(); port != "" && port != "443" {
		return false
	}
	h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if !IsSafePublicHostname(h) {
		return false
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func splitNonEmptyEscapedSegments(escapedPath string) []string {
	raw := strings.Split(escapedPath, "/")
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func isLikelySocrataHost(host string) bool {
	if knownSocrataHosts[host] {
		return true
	}
	if strings.HasSuffix(host, ".socrata.com") && len(host) > len(".socrata.com") {
		return true
	}
	if !strings.HasPrefix(host, "data.") {
		return false
	}
	parts := strings.Split(host, ".")
	if len(parts) != 3 || parts[1] == "" {
		return false
	}
	for i := 0; i < len(parts[1]); i++ {
		c := parts[1][i]
		if !isASCIIAlnum(c) && c != '-' {
			return false
		}
	}
	return parts[2] == "gov" || parts[2] == "org" || parts[2] == "us"
}

func asciiLowerExtractByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// LowerASCII lowers A-Z only, so a position in the result is the same position in s. Use it, not strings.ToLower, when a
// position found in the lowered copy is applied to the original: strings.ToLower changes the length of some letters, such
// as "İ" and the Kelvin sign, and of bytes that are not valid UTF-8.
func LowerASCII(s string) string { return asciiLowerExtractString(s) }

func asciiLowerExtractString(s string) string {
	hasUpper := false
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			hasUpper = true
			break
		}
	}
	if !hasUpper {
		return s
	}
	b := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		b[i] = asciiLowerExtractByte(s[i])
	}
	return string(b)
}

func indexFoldASCIIExtract(s, lowerNeedle string) int {
	nLen := len(lowerNeedle)
	if nLen == 0 {
		return 0
	}
	if len(s) < nLen {
		return -1
	}
	anchorIdx := -1
	bestAnchorRank := 999
	for j := 0; j < nLen; j++ {
		c := lowerNeedle[j]
		if c < 'a' || c > 'z' {
			rank := 10
			switch c {
			case '_', '=', '?', '&', ';', '[', '{', '#':
				rank = 1
			case '<', '>', '/', ':':
				rank = 2
			case '-':
				rank = 5
			case '.':
				rank = 6
			case ' ':
				rank = 8
			}
			if rank < bestAnchorRank {
				bestAnchorRank = rank
				anchorIdx = j
				if rank == 1 {
					break
				}
			}
		}
	}
	if anchorIdx >= 0 {
		if nLen >= 2 && lowerNeedle[0] == '<' && lowerNeedle[1] == '/' {
			limit := len(s) - nLen
			pos := 0
			for pos <= limit {
				rel := strings.Index(s[pos:], "</")
				if rel < 0 {
					return -1
				}
				cand := pos + rel
				if cand > limit {
					return -1
				}
				match := true
				for j := 2; j < nLen; j++ {
					if asciiLowerExtractByte(s[cand+j]) != lowerNeedle[j] {
						match = false
						break
					}
				}
				if match {
					return cand
				}
				pos = cand + 2
			}
			return -1
		}
		anchorByte := lowerNeedle[anchorIdx]
		limit := len(s) - nLen
		pos := 0
		for pos <= limit {
			rel := strings.IndexByte(s[pos+anchorIdx:limit+anchorIdx+1], anchorByte)
			if rel < 0 {
				return -1
			}
			cand := pos + rel
			match := true
			for j := 0; j < nLen; j++ {
				if asciiLowerExtractByte(s[cand+j]) != lowerNeedle[j] {
					match = false
					break
				}
			}
			if match {
				return cand
			}
			pos = cand + 1
		}
		return -1
	}
	bestIdx := 0
	bestRank := 999
	for j := 0; j < nLen; j++ {
		r := 20
		switch lowerNeedle[j] {
		case 'q', 'z', 'x', 'j':
			r = 1
		case 'k', 'v', 'w', 'y':
			r = 3
		case 'b', 'g', 'p', 'f', 'm':
			r = 6
		case 'h', 'u', 'c', 'd':
			r = 10
		}
		if r < bestRank {
			bestRank = r
			bestIdx = j
		}
	}
	cBest := lowerNeedle[bestIdx]
	CBest := cBest - ('a' - 'A')
	limit := len(s) - nLen
	i := bestIdx
	end := limit + bestIdx
	for ; i+3 <= end; i += 4 {
		b0, b1, b2, b3 := s[i], s[i+1], s[i+2], s[i+3]
		if b0 != cBest && b0 != CBest &&
			b1 != cBest && b1 != CBest &&
			b2 != cBest && b2 != CBest &&
			b3 != cBest && b3 != CBest {
			continue
		}
		for k := 0; k < 4; k++ {
			b := s[i+k]
			if b != cBest && b != CBest {
				continue
			}
			cand := i + k - bestIdx
			match := true
			for j := 0; j < nLen; j++ {
				if asciiLowerExtractByte(s[cand+j]) != lowerNeedle[j] {
					match = false
					break
				}
			}
			if match {
				return cand
			}
		}
	}
	for ; i <= end; i++ {
		b := s[i]
		if b != cBest && b != CBest {
			continue
		}
		cand := i - bestIdx
		match := true
		for j := 0; j < nLen; j++ {
			if asciiLowerExtractByte(s[cand+j]) != lowerNeedle[j] {
				match = false
				break
			}
		}
		if match {
			return cand
		}
	}
	return -1
}

// containsAnyFoldASCIIExtract checks whether s contains any of the given
// already-lowercased ASCII needles in a single scan for all-letter needles.
func containsAnyFoldASCIIExtract(s string, needles ...string) bool {
	if len(needles) == 0 || s == "" {
		return false
	}
	var letterNeedles []string
	for _, needle := range needles {
		if needle == "" {
			return true
		}
		hasAnchor := false
		for i := 0; i < len(needle); i++ {
			c := needle[i]
			if c < 'a' || c > 'z' {
				hasAnchor = true
				break
			}
		}
		if hasAnchor {
			if indexFoldASCIIExtract(s, needle) >= 0 {
				return true
			}
		} else {
			letterNeedles = append(letterNeedles, needle)
		}
	}
	if len(letterNeedles) == 0 {
		return false
	}
	if len(letterNeedles) == 1 {
		return indexFoldASCIIExtract(s, letterNeedles[0]) >= 0
	}
	var startMask [256]bool
	minLen := len(letterNeedles[0])
	for _, n := range letterNeedles {
		c := n[0]
		startMask[c] = true
		if c >= 'a' && c <= 'z' {
			startMask[c-('a'-'A')] = true
		}
		if len(n) < minLen {
			minLen = len(n)
		}
	}
	limit := len(s) - minLen
	for i := 0; i <= limit; i++ {
		if !startMask[s[i]] {
			continue
		}
		for _, n := range letterNeedles {
			if i+len(n) > len(s) {
				continue
			}
			match := true
			for j := 0; j < len(n); j++ {
				if asciiLowerExtractByte(s[i+j]) != n[j] {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
	}
	return false
}

func isArcgisRestLayerPath(p string) bool {
	clean := strings.TrimRight(p, "/")
	const marker = "/rest/services/"
	idx := indexFoldASCIIExtract(clean, marker)
	if idx < 0 {
		return false
	}
	tail := clean[idx+len(marker):]
	segs := splitNonEmptyEscapedSegments(tail)
	if len(segs) < 2 {
		return false
	}
	last := asciiLowerExtractString(segs[len(segs)-1])
	prev := asciiLowerExtractString(segs[len(segs)-2])
	if last == "featureserver" || last == "mapserver" {
		return true
	}
	if validateDeclarativeParam(last, "digits", nil, nil, 1, 10) && (prev == "featureserver" || prev == "mapserver") {
		return len(segs) >= 3
	}
	return false
}

func isLocaleSegment(seg string) bool {
	if len(seg) == 2 {
		return seg[0] >= 'a' && seg[0] <= 'z' && seg[1] >= 'a' && seg[1] <= 'z'
	}
	if len(seg) >= 5 && len(seg) <= 7 && seg[2] == '-' {
		if !(seg[0] >= 'a' && seg[0] <= 'z' && seg[1] >= 'a' && seg[1] <= 'z') {
			return false
		}
		for i := 3; i < len(seg); i++ {
			c := seg[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
				return false
			}
		}
		return true
	}
	return false
}
