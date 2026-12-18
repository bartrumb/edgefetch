package extract

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// AdapterWhereOptions configures WhereAdapter.
type AdapterWhereOptions struct {
	// RepoRoot is the EdgeFetch source tree, where Go formatters are looked up. Empty means: search upward from the
	// working directory.
	RepoRoot string
	// AllowPageKeyTwins controls whether `page-key` twin routes are eligible during URL resolution (defaults to true when nil).
	AllowPageKeyTwins *bool
}

// WhereGoSymbol is the Go function behind a route's `uses: legacy/<name>`.
type WhereGoSymbol struct {
	Name     string `json:"name"`
	Function string `json:"function"`
	Location string `json:"location"` // file:line in the source tree
}

// WhereHostCandidate describes an adapter whose domain rules matched the target URL's host.
type WhereHostCandidate struct {
	AdapterID       string   `json:"adapterId"`
	Category        string   `json:"category"`
	MatchKind       string   `json:"matchKind"` // "exact-host" | "wildcard-suffix" | "wildcard-prefix" | "wildcard-infix" | "registrable-domain"
	MatchedPattern  string   `json:"matchedPattern"`
	ManifestPath    string   `json:"manifestPath"`
	UniversalEngine bool     `json:"universalEngine,omitempty"`
	TwinRouteCount  int      `json:"twinRouteCount"`
	HTMLRouteCount  int      `json:"htmlRouteCount"`
	Domains         []string `json:"domains,omitempty"`
}

// WhereRouteEval records the evaluation trace of a single candidate twin or HTML route against a URL.
type WhereRouteEval struct {
	Stage           string            `json:"stage"` // "twin" | "html"
	CandidateSource string            `json:"candidateSource"`
	AdapterID       string            `json:"adapterId"`
	Category        string            `json:"category"`
	ManifestPath    string            `json:"manifestPath"`
	RouteID         string            `json:"routeId"`
	RouteIndex      int               `json:"routeIndex"`
	Matched         bool              `json:"matched"`
	Winner          bool              `json:"winner,omitempty"`
	Reason          string            `json:"reason"`
	Params          map[string]string `json:"params,omitempty"`
	FetchURL        string            `json:"fetchUrl,omitempty"`
	FallbackURL     string            `json:"fallbackFetchUrl,omitempty"`
	Kind            string            `json:"kind,omitempty"`
	AuthMode        string            `json:"authMode,omitempty"`
	Tier            string            `json:"tier"` // "pure-data" | "go-backed"
	DSLVersion      int               `json:"dslVersion,omitempty"`
	Mode            string            `json:"mode,omitempty"`
	Uses            string            `json:"uses,omitempty"`
	GoSymbol        *WhereGoSymbol    `json:"goSymbol,omitempty"`
}

// WhereAdapterRouteDetail describes a route on an inspected adapter or formatter match.
type WhereAdapterRouteDetail struct {
	Stage        string         `json:"stage"` // "twin" | "html"
	RouteID      string         `json:"routeId"`
	RouteIndex   int            `json:"routeIndex"`
	MatchSummary string         `json:"matchSummary"`
	FetchURL     string         `json:"fetchUrl,omitempty"`
	Kind         string         `json:"kind,omitempty"`
	Tier         string         `json:"tier"` // "pure-data" | "go-backed"
	DSLVersion   int            `json:"dslVersion,omitempty"`
	Mode         string         `json:"mode,omitempty"`
	Uses         string         `json:"uses,omitempty"`
	GoSymbol     *WhereGoSymbol `json:"goSymbol,omitempty"`
}

// WhereAdapterDetail summarizes a matched adapter manifest and all of its routes.
type WhereAdapterDetail struct {
	AdapterID       string                    `json:"adapterId"`
	Name            string                    `json:"name"`
	Category        string                    `json:"category"`
	Tier            string                    `json:"tier"` // "pure-data" | "go-backed"
	AuthMode        string                    `json:"authMode,omitempty"`
	UniversalEngine bool                      `json:"universalEngine,omitempty"`
	ManifestPath    string                    `json:"manifestPath"`
	Domains         []string                  `json:"domains"`
	ExampleURLs     []string                  `json:"exampleUrls"`
	Routes          []WhereAdapterRouteDetail `json:"routes"`
}

// AdapterWhereReport is the structured result of `edgefetch adapter-where <url|formatter>`.
type AdapterWhereReport struct {
	Query                   string               `json:"query"`
	QueryKind               string               `json:"queryKind"` // "url" | "adapter" | "formatter"
	Host                    string               `json:"host,omitempty"`
	RegistrableDomain       string               `json:"registrableDomain,omitempty"`
	HostCandidates          []WhereHostCandidate `json:"hostCandidates,omitempty"`
	RouteTrace              []WhereRouteEval     `json:"routeTrace,omitempty"`
	WinningTwin             *WhereRouteEval      `json:"winningTwin,omitempty"`
	HTMLCandidateChain      []WhereRouteEval     `json:"htmlCandidateChain,omitempty"`
	UniversalHTMLSkipped    bool                 `json:"universalHtmlSkipped,omitempty"`
	UniversalHTMLSkipReason string               `json:"universalHtmlSkipReason,omitempty"`
	UniversalHTMLMatchCount int                  `json:"universalHtmlMatchCount,omitempty"`
	Adapters                []WhereAdapterDetail `json:"adapters,omitempty"`
	FormatterSymbols        []WhereGoSymbol      `json:"formatterSymbols,omitempty"`
}

func detectWhereRepoRoot(explicit string) string {
	if strings.TrimSpace(explicit) != "" {
		return strings.TrimSpace(explicit)
	}
	abs, err := filepath.Abs(".")
	if err != nil {
		return ""
	}
	cur := abs
	for i := 0; i < 6; i++ {
		cand := filepath.Join(cur, "internal", "extract", "manifests", "compiled.json")
		if st, sErr := os.Stat(cand); sErr == nil && !st.IsDir() {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return ""
}

// goFormatterSymbols finds the Go function behind each formatter name in the source tree. Outside a source tree it
// returns nothing.
func goFormatterSymbols(repoRoot string) map[string]WhereGoSymbol {
	root := detectWhereRepoRoot(repoRoot)
	if root == "" {
		return nil
	}
	dir := filepath.Join(root, "internal", "extract")
	table, err := os.ReadFile(filepath.Join(dir, "go_formatters.go"))
	if err != nil {
		return nil
	}
	formatterCase := regexp.MustCompile(`case "([a-z0-9_]+)":\s+return (\w+)`)
	funcLine := regexp.MustCompile(`(?m)^func (\w+)[\[(]`)
	nameOf := map[string]string{}
	for _, m := range formatterCase.FindAllSubmatch(table, -1) {
		nameOf[string(m[2])] = string(m[1])
	}
	symbols := map[string]WhereGoSymbol{}
	files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	for _, file := range files {
		src, err := os.ReadFile(file)
		if err != nil || strings.HasSuffix(file, "_test.go") {
			continue
		}
		for _, m := range funcLine.FindAllSubmatchIndex(src, -1) {
			fn := string(src[m[2]:m[3]])
			if name := nameOf[fn]; name != "" {
				line := 1 + bytes.Count(src[:m[0]], []byte("\n"))
				symbols[name] = WhereGoSymbol{Name: name, Function: fn,
					Location: fmt.Sprintf("internal/extract/%s:%d", filepath.Base(file), line)}
			}
		}
	}
	return symbols
}

// symbolOf returns the Go function behind a route's `uses:`, or nil when the source tree is not there.
func symbolOf(symbols map[string]WhereGoSymbol, uses string) *WhereGoSymbol {
	if s, ok := symbols[strings.TrimPrefix(uses, goFormatterPrefix)]; ok {
		return &s
	}
	return nil
}

func adapterFile(m *DeclarativeAdapterManifest) string {
	return fmt.Sprintf("internal/extract/adapters/%s/%s/adapter.yaml", m.Category, m.ID)
}

func classifyTwinRouteMeta(m *DeclarativeAdapterManifest, r DeclarativeRouteSpec, rIdx int, symbols map[string]WhereGoSymbol) (routeID, tier, mode, uses string, dslVer int, sym *WhereGoSymbol) {
	routeID = r.Twin.ID
	if routeID == "" {
		if len(m.Routes) <= 1 {
			routeID = m.ID
		} else {
			routeID = fmt.Sprintf("%s#twin-%d", m.ID, rIdx)
		}
	}
	uses = strings.TrimSpace(r.Uses)
	if uses != "" {
		tier = "go-backed"
		mode = strings.TrimPrefix(uses, goFormatterPrefix)
		sym = symbolOf(symbols, uses)
		return
	}
	tier = "pure-data"
	switch {
	case r.DSLV2 != nil || m.DSL == 2:
		dslVer = 2
		mode = "dsl_v2"
	case r.Extract.XML != nil:
		dslVer = 1
		mode = "xml:" + r.Extract.XML.Mode
	default:
		dslVer = 1
		mode = "json_dsl"
	}
	return
}

func classifyHTMLRouteMeta(m *DeclarativeAdapterManifest, hr DeclarativeHTMLRouteSpec, hIdx int, symbols map[string]WhereGoSymbol) (routeID, tier, mode, uses string, dslVer int, sym *WhereGoSymbol) {
	routeID = hr.ID
	if routeID == "" {
		if len(m.HTMLRoutes) <= 1 {
			routeID = m.ID
		} else {
			routeID = fmt.Sprintf("%s#html-%d", m.ID, hIdx)
		}
	}
	uses = strings.TrimSpace(hr.Uses)
	if uses != "" {
		tier = "go-backed"
		mode = strings.TrimPrefix(uses, goFormatterPrefix)
		sym = symbolOf(symbols, uses)
		return
	}
	tier = "pure-data"
	mode = hr.Mode
	dslVer = 1
	if hr.Mode == "dsl_v2" || hr.DSLV2 != nil {
		dslVer = 2
	}
	return
}

func summarizeMatchPatternWhere(spec DeclarativeMatchSpec) string {
	var parts []string
	if len(spec.Hosts) > 0 {
		parts = append(parts, "hosts="+strings.Join(spec.Hosts, "|"))
	}
	if spec.HostSubdomain != nil {
		parts = append(parts, fmt.Sprintf("hostSubdomain=*%s->{%s}", spec.HostSubdomain.Suffix, spec.HostSubdomain.Param))
	}
	if spec.PathPrefix != "" {
		parts = append(parts, "pathPrefix="+spec.PathPrefix)
	}
	if len(spec.PathEquals) > 0 {
		parts = append(parts, "pathEquals="+strings.Join(spec.PathEquals, "|"))
	}
	if len(spec.PathSegments) > 0 {
		segs := make([]string, len(spec.PathSegments))
		for i, s := range spec.PathSegments {
			if s.IsLiteral {
				segs[i] = s.Literal
			} else if s.ParamSpec.Greedy {
				segs[i] = "{" + s.ParamSpec.Param + "...}"
			} else if s.ParamSpec.Optional {
				segs[i] = "{" + s.ParamSpec.Param + "?}"
			} else {
				segs[i] = "{" + s.ParamSpec.Param + "}"
			}
		}
		parts = append(parts, "/"+strings.Join(segs, "/"))
	}
	if spec.SplitOnSegment != nil {
		parts = append(parts, fmt.Sprintf("splitOn=%s", spec.SplitOnSegment.Delimiter))
	}
	if spec.ScanSegment != nil {
		parts = append(parts, fmt.Sprintf("scan={%s}", spec.ScanSegment.Param))
	}
	if len(spec.QueryParams) > 0 {
		qNames := make([]string, 0, len(spec.QueryParams))
		for _, qp := range spec.QueryParams {
			nm := qp.Name
			if nm == "" && len(qp.Names) > 0 {
				nm = strings.Join(qp.Names, "|")
			}
			if qp.Optional {
				qNames = append(qNames, nm+"?")
			} else {
				qNames = append(qNames, nm)
			}
		}
		parts = append(parts, "query["+strings.Join(qNames, ",")+"]")
	}
	if len(spec.AnyOf) > 0 {
		parts = append(parts, fmt.Sprintf("anyOf(%d)", len(spec.AnyOf)))
	}
	if len(parts) == 0 {
		if spec.MinSegments != nil {
			return fmt.Sprintf("minSegments=%d", *spec.MinSegments)
		}
		return "/*"
	}
	return strings.Join(parts, " ")
}

func diagnoseDeclarativeRouteMatch(spec DeclarativeMatchSpec, u *url.URL, host string, rawParts []string) (map[string]string, bool, string) {
	if params, ok := matchDeclarativeRoute(spec, u, host, rawParts); ok {
		var captured []string
		for _, k := range sortedMapKeys(params) {
			if k == "host" || k == "origin" {
				continue
			}
			captured = append(captured, fmt.Sprintf("%s=%q", k, params[k]))
		}
		if len(captured) > 0 {
			return params, true, fmt.Sprintf("matched (%s) -> %s", summarizeMatchPatternWhere(spec), strings.Join(captured, ", "))
		}
		return params, true, fmt.Sprintf("matched (%s)", summarizeMatchPatternWhere(spec))
	}

	// Explain exact first failing predicate in runtime check order.
	if len(spec.Hosts) > 0 {
		matchedHost := false
		for _, hp := range spec.Hosts {
			if matchesHostPatternLinearGo(host, hp) {
				matchedHost = true
				break
			}
		}
		if !matchedHost {
			return nil, false, fmt.Sprintf("skipped: host %q not in route hosts [%s]", host, strings.Join(spec.Hosts, ", "))
		}
	}
	for _, ep := range spec.ExcludeHosts {
		if matchesHostPatternLinearGo(host, ep) {
			return nil, false, fmt.Sprintf("skipped: host %q matched excludeHosts %q", host, ep)
		}
	}
	if spec.SocrataHost && !isLikelySocrataHostGo(host) {
		return nil, false, fmt.Sprintf("skipped: host %q is not a recognized Socrata host", host)
	}
	pathLower := strings.ToLower(u.Path)
	if spec.PathPrefix != "" && !strings.HasPrefix(pathLower, strings.ToLower(spec.PathPrefix)) {
		return nil, false, fmt.Sprintf("skipped: path %q lacks pathPrefix %q", u.Path, spec.PathPrefix)
	}
	if spec.PathSuffix != "" && !strings.HasSuffix(pathLower, strings.ToLower(spec.PathSuffix)) {
		return nil, false, fmt.Sprintf("skipped: path %q lacks pathSuffix %q", u.Path, spec.PathSuffix)
	}
	if len(spec.PathEquals) > 0 {
		return nil, false, fmt.Sprintf("skipped: path %q not in pathEquals [%s]", u.Path, strings.Join(spec.PathEquals, ", "))
	}
	if spec.ArcgisRestLayer && !isArcgisRestLayerPathGo(u.Path) {
		return nil, false, fmt.Sprintf("skipped: path %q is not an ArcGIS FeatureServer/MapServer layer path", u.Path)
	}

	activeParts := rawParts
	if spec.OptionalLeadingLocale && len(activeParts) >= 2 && isLocaleSegmentGo(activeParts[0]) {
		activeParts = activeParts[1:]
	}
	if spec.MinSegments != nil && len(activeParts) < *spec.MinSegments {
		return nil, false, fmt.Sprintf("skipped: segment count %d < minSegments %d", len(activeParts), *spec.MinSegments)
	}
	if spec.MaxSegments != nil && len(activeParts) > *spec.MaxSegments {
		return nil, false, fmt.Sprintf("skipped: segment count %d > maxSegments %d", len(activeParts), *spec.MaxSegments)
	}
	if len(spec.ReservedFirstSegment) > 0 && len(activeParts) > 0 {
		dec0, _ := url.PathUnescape(activeParts[0])
		for _, r := range spec.ReservedFirstSegment {
			if strings.EqualFold(dec0, r) {
				return nil, false, fmt.Sprintf("skipped: first segment %q is reserved", dec0)
			}
		}
	}
	if len(spec.ExcludeSegmentSuffixes) > 0 {
		for _, rp := range activeParts {
			dec, _ := url.PathUnescape(rp)
			for _, suf := range spec.ExcludeSegmentSuffixes {
				if strings.HasSuffix(strings.ToLower(dec), strings.ToLower(suf)) {
					return nil, false, fmt.Sprintf("skipped: segment %q has excluded suffix %q", dec, suf)
				}
			}
		}
	}
	if len(spec.AnyOf) > 0 {
		var subReasons []string
		for i, sub := range spec.AnyOf {
			_, _, r := diagnoseDeclarativeRouteMatch(sub, u, host, activeParts)
			subReasons = append(subReasons, fmt.Sprintf("branch[%d] %s", i, strings.TrimPrefix(r, "skipped: ")))
		}
		return nil, false, "skipped: no anyOf branch matched (" + strings.Join(subReasons, "; ") + ")"
	}
	if spec.HostSubdomain != nil {
		suf := strings.ToLower(spec.HostSubdomain.Suffix)
		if !strings.HasSuffix(host, suf) || len(host) <= len(suf) {
			return nil, false, fmt.Sprintf("skipped: host %q does not match hostSubdomain suffix %q", host, suf)
		}
		return nil, false, fmt.Sprintf("skipped: hostSubdomain capture on %q rejected by reserved/charset rule", host)
	}
	if spec.HostMap != nil {
		return nil, false, fmt.Sprintf("skipped: host %q not in hostMap", host)
	}
	if spec.PathContainsSegment != "" {
		found := false
		for _, rp := range activeParts {
			dec, _ := url.PathUnescape(rp)
			if strings.EqualFold(dec, spec.PathContainsSegment) {
				found = true
				break
			}
		}
		if !found {
			return nil, false, fmt.Sprintf("skipped: path missing required segment %q", spec.PathContainsSegment)
		}
	}
	if spec.ExactSegments != nil && spec.ExactSegments.Count != nil && spec.PathSegments == nil && len(activeParts) != *spec.ExactSegments.Count {
		return nil, false, fmt.Sprintf("skipped: segment count %d != exactSegments %d", len(activeParts), *spec.ExactSegments.Count)
	}
	if spec.PathSegments != nil {
		minReq := 0
		for _, s := range spec.PathSegments {
			if s.IsLiteral || !s.ParamSpec.Optional {
				minReq++
			}
		}
		exact := true
		if spec.ExactSegments != nil {
			exact = spec.ExactSegments.Bool
		}
		hasGreedy := len(spec.PathSegments) > 0 && !spec.PathSegments[len(spec.PathSegments)-1].IsLiteral && spec.PathSegments[len(spec.PathSegments)-1].ParamSpec.Greedy
		if len(activeParts) < minReq {
			return nil, false, fmt.Sprintf("skipped: path has %d segment(s), route requires at least %d (%s)", len(activeParts), minReq, summarizeMatchPatternWhere(spec))
		}
		if !hasGreedy && exact && len(activeParts) > len(spec.PathSegments) {
			return nil, false, fmt.Sprintf("skipped: path has %d segment(s), exactSegments allows at most %d (%s)", len(activeParts), len(spec.PathSegments), summarizeMatchPatternWhere(spec))
		}
		for idx, seg := range spec.PathSegments {
			if idx >= len(activeParts) {
				break
			}
			decPart, _ := url.PathUnescape(activeParts[idx])
			if seg.IsLiteral {
				if decPart != seg.Literal {
					return nil, false, fmt.Sprintf("skipped: pathSegments[%d] expected literal %q, got %q", idx, seg.Literal, decPart)
				}
			} else {
				ps := seg.ParamSpec
				cand := decPart
				if ps.Greedy && idx == len(spec.PathSegments)-1 {
					cand, _ = url.PathUnescape(strings.Join(activeParts[idx:], "/"))
				}
				if ps.StripPrefix != "" && len(cand) >= len(ps.StripPrefix) && strings.EqualFold(cand[:len(ps.StripPrefix)], ps.StripPrefix) {
					cand = cand[len(ps.StripPrefix):]
				}
				if ps.StripSuffix != "" && len(cand) >= len(ps.StripSuffix) && strings.EqualFold(cand[len(cand)-len(ps.StripSuffix):], ps.StripSuffix) {
					cand = cand[:len(cand)-len(ps.StripSuffix)]
				}
				if !validateDeclarativeParam(cand, ps.Charset, ps.AllowValues, ps.Reserved, ps.MinLen, ps.MaxLen) {
					return nil, false, fmt.Sprintf("skipped: pathSegments[%d] param %q=%q failed charset=%q/reserved/bounds check", idx, ps.Param, cand, ps.Charset)
				}
			}
		}
	}
	if len(spec.QueryParams) > 0 {
		q := u.Query()
		for _, qp := range spec.QueryParams {
			keys := qp.Names
			if len(keys) == 0 && qp.Name != "" {
				keys = []string{qp.Name}
			}
			var vals []string
			for qk, qv := range q {
				for _, k := range keys {
					if strings.EqualFold(qk, k) {
						vals = append(vals, qv...)
					}
				}
			}
			if len(vals) == 0 && !qp.Optional {
				return nil, false, fmt.Sprintf("skipped: missing required queryParam %q", strings.Join(keys, "|"))
			}
			if len(vals) > 1 {
				return nil, false, fmt.Sprintf("skipped: duplicate queryParam %q", strings.Join(keys, "|"))
			}
			if len(vals) == 1 {
				return nil, false, fmt.Sprintf("skipped: queryParam %q=%q failed charset=%q/allowValues validation", strings.Join(keys, "|"), vals[0], qp.Charset)
			}
		}
	}
	return nil, false, fmt.Sprintf("skipped: did not match (%s)", summarizeMatchPatternWhere(spec))
}

func buildAdapterDetailWhere(m *DeclarativeAdapterManifest, symbols map[string]WhereGoSymbol) WhereAdapterDetail {
	var routes []WhereAdapterRouteDetail
	hasGo := false
	for rIdx, r := range m.Routes {
		rID, tier, mode, uses, dslVer, sym := classifyTwinRouteMeta(m, r, rIdx, symbols)
		if tier == "go-backed" {
			hasGo = true
		}
		routes = append(routes, WhereAdapterRouteDetail{
			Stage:        "twin",
			RouteID:      rID,
			RouteIndex:   rIdx,
			MatchSummary: summarizeMatchPatternWhere(r.Match),
			FetchURL:     r.Twin.FetchURL,
			Kind:         r.Twin.Kind,
			Tier:         tier,
			DSLVersion:   dslVer,
			Mode:         mode,
			Uses:         uses,
			GoSymbol:     sym,
		})
	}
	for hIdx, hr := range m.HTMLRoutes {
		rID, tier, mode, uses, dslVer, sym := classifyHTMLRouteMeta(m, hr, hIdx, symbols)
		if tier == "go-backed" {
			hasGo = true
		}
		routes = append(routes, WhereAdapterRouteDetail{
			Stage:        "html",
			RouteID:      rID,
			RouteIndex:   hIdx,
			MatchSummary: summarizeMatchPatternWhere(hr.Match),
			Tier:         tier,
			DSLVersion:   dslVer,
			Mode:         mode,
			Uses:         uses,
			GoSymbol:     sym,
		})
	}
	overallTier := "pure-data"
	if hasGo {
		overallTier = "go-backed"
	}
	return WhereAdapterDetail{
		AdapterID:       m.ID,
		Name:            m.Name,
		Category:        m.Category,
		Tier:            overallTier,
		AuthMode:        m.AuthMode,
		UniversalEngine: m.UniversalEngine,
		ManifestPath:    adapterFile(m),
		Domains:         append([]string(nil), m.Domains...),
		ExampleURLs:     append([]string(nil), m.ExampleURLs...),
		Routes:          routes,
	}
}

// WhereAdapter inspects either an `https://...` URL (tracing exact runtime host/wildcard/universal candidate
// evaluation, winning pre-fetch twin, post-fetch HTML chain, manifest path, and Go `file:line`)
// or an adapter ID / formatter mode / Go function name.
func WhereAdapter(target string, opts AdapterWhereOptions) (*AdapterWhereReport, error) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return nil, fmt.Errorf("adapter-where requires a <https://url>, <adapter-id>, or <formatter-name> argument")
	}
	reg := loadRegistry()
	symbols := goFormatterSymbols(opts.RepoRoot)

	if strings.HasPrefix(trimmed, "https://") || strings.HasPrefix(trimmed, "http://") {
		return whereAdapterByURL(trimmed, reg, symbols, opts)
	}
	return whereAdapterByIdentifier(trimmed, reg, symbols)
}

func whereAdapterByURL(rawURL string, reg *declarativeRegistry, symbols map[string]WhereGoSymbol, opts AdapterWhereOptions) (*AdapterWhereReport, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return nil, fmt.Errorf("invalid URL %q: expected https://<public-host>/<path>", rawURL)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	regDom := GetRegistrableDomain(host)

	rep := &AdapterWhereReport{
		Query:             rawURL,
		QueryKind:         "url",
		Host:              host,
		RegistrableDomain: regDom,
	}

	seenHostCand := make(map[*DeclarativeAdapterManifest]string)
	var orderedHostAdapters []*DeclarativeAdapterManifest
	pushHostCand := func(a *DeclarativeAdapterManifest, matchKind, pattern string) {
		if _, seen := seenHostCand[a]; seen {
			return
		}
		seenHostCand[a] = matchKind
		orderedHostAdapters = append(orderedHostAdapters, a)
		rep.HostCandidates = append(rep.HostCandidates, WhereHostCandidate{
			AdapterID:       a.ID,
			Category:        a.Category,
			MatchKind:       matchKind,
			MatchedPattern:  pattern,
			ManifestPath:    adapterFile(a),
			UniversalEngine: a.UniversalEngine,
			TwinRouteCount:  len(a.Routes),
			HTMLRouteCount:  len(a.HTMLRoutes),
			Domains:         append([]string(nil), a.Domains...),
		})
	}

	for _, a := range reg.byHost[host] {
		pushHostCand(a, "exact-host", host)
	}
	hostTail2 := lastTwoLabelsHostGo(host)
	if hostTail2 != "" {
		for _, w := range reg.wildcardBySuffix[hostTail2] {
			if strings.HasSuffix(host, w.pattern) && len(host) > len(w.pattern) {
				pushHostCand(w.adapter, "wildcard-suffix", "*"+w.pattern)
			}
		}
	}
	for _, w := range reg.wildcardsOther {
		switch w.kind {
		case "suffix":
			if strings.HasSuffix(host, w.pattern) && len(host) > len(w.pattern) {
				pushHostCand(w.adapter, "wildcard-suffix", "*"+w.pattern)
			}
		case "prefix":
			if strings.HasPrefix(host, w.pattern) && len(host) > len(w.pattern) {
				pushHostCand(w.adapter, "wildcard-prefix", w.pattern+"*")
			}
		case "infix":
			if matchesHostPatternLinearGo(host, w.pattern) {
				pushHostCand(w.adapter, "wildcard-infix", w.pattern)
			}
		}
	}

	// Also note registrable-domain peers (e.g. api.<domain> vs www.<domain>) when not matched directly on host.
	if regDom != "" {
		for _, a := range reg.manifests {
			if _, already := seenHostCand[a]; already {
				continue
			}
			if claimedRegistrableDomainsGo(a.Domains)[regDom] {
				rep.HostCandidates = append(rep.HostCandidates, WhereHostCandidate{
					AdapterID:       a.ID,
					Category:        a.Category,
					MatchKind:       "registrable-domain-peer",
					MatchedPattern:  regDom,
					ManifestPath:    adapterFile(a),
					UniversalEngine: a.UniversalEngine,
					TwinRouteCount:  len(a.Routes),
					HTMLRouteCount:  len(a.HTMLRoutes),
					Domains:         append([]string(nil), a.Domains...),
				})
			}
		}
	}

	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	hashURL, hashParts, hasHashRoute := hashRouteAsPathGo(u)
	resOpts := DeclarativeResolveOptions{AllowPageKeyTwins: opts.AllowPageKeyTwins}

	evalTwinRoute := func(adapter *DeclarativeAdapterManifest, route DeclarativeRouteSpec, rIdx int, candSrc string, evalU *url.URL, evalParts []string) WhereRouteEval {
		rID, tier, mode, uses, dslVer, sym := classifyTwinRouteMeta(adapter, route, rIdx, symbols)
		ev := WhereRouteEval{
			Stage:           "twin",
			CandidateSource: candSrc,
			AdapterID:       adapter.ID,
			Category:        adapter.Category,
			ManifestPath:    adapterFile(adapter),
			RouteID:         rID,
			RouteIndex:      rIdx,
			Tier:            tier,
			DSLVersion:      dslVer,
			Mode:            mode,
			Uses:            uses,
			GoSymbol:        sym,
		}
		if u.Scheme != "https" {
			ev.Reason = "skipped: pre-fetch twin upgrades require https://"
			return ev
		}
		twinAuthMode := strings.TrimSpace(route.Twin.AuthMode)
		if twinAuthMode == "" {
			twinAuthMode = strings.TrimSpace(adapter.AuthMode)
		}
		requiresOptIn := route.Twin.RequiresPageKeyOptIn ||
			twinAuthMode == "page-key" ||
			(strings.TrimSpace(route.Twin.AuthMode) == "" && adapter.RequiresPageKeyOptIn)
		if requiresOptIn && !allowPageKeyTwinsEnabled(resOpts.AllowPageKeyTwins) {
			ev.Reason = "skipped: requires page-key opt-in (allowPageKeyTwins=false)"
			return ev
		}
		params, matched, reason := diagnoseDeclarativeRouteMatch(route.Match, evalU, host, evalParts)
		ev.Reason = reason
		if !matched {
			return ev
		}
		if resolvedMatch, okM := resolveSingleTwinRouteOnParsedURL(adapter, route, evalU, host, evalParts, resOpts); okM && resolvedMatch != nil {
			ev.Matched = true
			ev.Params = params
			ev.FetchURL = resolvedMatch.FetchURL
			ev.FallbackURL = resolvedMatch.FallbackFetchURL
			ev.Kind = string(resolvedMatch.Kind)
			ev.AuthMode = resolvedMatch.AuthMode
			return ev
		}
		ev.Reason = "skipped: resolved fetchUrl failed public HTTPS safety check"
		return ev
	}

	// 1. Evaluate host-matched twin routes in exact runtime order.
	seenTwinAdapters := make(map[*DeclarativeAdapterManifest]bool)
	for _, adapter := range orderedHostAdapters {
		if len(adapter.Routes) == 0 {
			continue
		}
		seenTwinAdapters[adapter] = true
		candSrc := seenHostCand[adapter]
		for rIdx, route := range adapter.Routes {
			ev := evalTwinRoute(adapter, route, rIdx, candSrc, u, rawParts)
			if !ev.Matched && hasHashRoute && adapter.HashRoutes {
				evHash := evalTwinRoute(adapter, route, rIdx, candSrc+"#hashRoute", hashURL, hashParts)
				if evHash.Matched {
					ev = evHash
				}
			}
			if ev.Matched && rep.WinningTwin == nil {
				ev.Winner = true
				winCopy := ev
				rep.WinningTwin = &winCopy
			}
			rep.RouteTrace = append(rep.RouteTrace, ev)
		}
	}

	// 2. Evaluate indexed universal twin candidates in exact runtime order if no host twin won yet (or trace them).
	if rep.WinningTwin == nil && len(reg.universal) > 0 {
		var univCands []*universalRouteEntry
		appendUniv := func(list []*universalRouteEntry) {
			for _, e := range list {
				if !seenTwinAdapters[e.adapter] {
					univCands = append(univCands, e)
				}
			}
		}
		appendUniv(reg.univByExactHost[host])
		if hostTail2 != "" {
			appendUniv(reg.univByHostSubdomain[hostTail2])
		}
		if len(reg.univSocrata) > 0 && isLikelySocrataHostGo(host) {
			appendUniv(reg.univSocrata)
		}
		if len(reg.univArcgis) > 0 && isArcgisRestLayerPathGo(u.Path) {
			appendUniv(reg.univArcgis)
		}
		if len(reg.univByFirstSeg) > 0 && len(rawParts) > 0 {
			dec0, err0 := url.PathUnescape(rawParts[0])
			if err0 != nil {
				dec0 = rawParts[0]
			}
			appendUniv(reg.univByFirstSeg[strings.ToLower(dec0)])
		}
		if u.RawQuery != "" && len(reg.univByQueryKey) > 0 {
			qKeys := make([]string, 0, len(u.Query()))
			for qk := range u.Query() {
				qKeys = append(qKeys, qk)
			}
			sort.Strings(qKeys)
			for _, qk := range qKeys {
				appendUniv(reg.univByQueryKey[qk])
			}
		}
		appendUniv(reg.univFallback)

		for i := 1; i < len(univCands); i++ {
			cur := univCands[i]
			j := i - 1
			for j >= 0 && univCands[j].order > cur.order {
				univCands[j+1] = univCands[j]
				j--
			}
			univCands[j+1] = cur
		}
		prevOrder := -1
		for _, entry := range univCands {
			if entry.order == prevOrder {
				continue
			}
			prevOrder = entry.order
			rIdx := 0
			for idxR, candR := range entry.adapter.Routes {
				if candR.Twin.ID == entry.route.Twin.ID && candR.Twin.FetchURL == entry.route.Twin.FetchURL {
					rIdx = idxR
					break
				}
			}
			ev := evalTwinRoute(entry.adapter, entry.route, rIdx, "universal-twin-index", u, rawParts)
			if ev.Matched && rep.WinningTwin == nil {
				ev.Winner = true
				winCopy := ev
				rep.WinningTwin = &winCopy
				rep.RouteTrace = append(rep.RouteTrace, ev)
				break
			}
			if ev.Matched {
				rep.RouteTrace = append(rep.RouteTrace, ev)
			}
		}
	}

	// 3. Evaluate post-fetch HTML candidate chain in exact runtime order (`ApplyDeclarativeHTMLExtractorLazy`).
	explicitOwnerHost := false
	seenHTMLAdapters := make(map[*DeclarativeAdapterManifest]bool)
	for _, adapter := range orderedHostAdapters {
		if !adapter.UniversalEngine || adapter.AuthMode == "detect-only" {
			explicitOwnerHost = true
		}
		if len(adapter.HTMLRoutes) == 0 || seenHTMLAdapters[adapter] {
			continue
		}
		seenHTMLAdapters[adapter] = true
		candSrc := seenHostCand[adapter]
		for hIdx, hr := range adapter.HTMLRoutes {
			rID, tier, mode, uses, dslVer, sym := classifyHTMLRouteMeta(adapter, hr, hIdx, symbols)
			params, matched, reason := diagnoseDeclarativeRouteMatch(hr.Match, u, host, rawParts)
			ev := WhereRouteEval{
				Stage:           "html",
				CandidateSource: candSrc,
				AdapterID:       adapter.ID,
				Category:        adapter.Category,
				ManifestPath:    adapterFile(adapter),
				RouteID:         rID,
				RouteIndex:      hIdx,
				Matched:         matched,
				Reason:          reason,
				Params:          params,
				Tier:            tier,
				DSLVersion:      dslVer,
				Mode:            mode,
				Uses:            uses,
				GoSymbol:        sym,
			}
			rep.RouteTrace = append(rep.RouteTrace, ev)
			if matched {
				if len(rep.HTMLCandidateChain) == 0 {
					ev.Winner = true
				}
				rep.HTMLCandidateChain = append(rep.HTMLCandidateChain, ev)
			}
		}
	}

	if explicitOwnerHost {
		rep.UniversalHTMLSkipped = true
		rep.UniversalHTMLSkipReason = "host explicitly claimed by non-universal adapter (unmatched-host universal HTML sweep skipped)"
	} else {
		for _, uEng := range reg.universal {
			if len(uEng.HTMLRoutes) == 0 || seenHTMLAdapters[uEng] {
				continue
			}
			for hIdx, hr := range uEng.HTMLRoutes {
				params, matched, reason := diagnoseDeclarativeRouteMatch(hr.Match, u, host, rawParts)
				if !matched {
					continue
				}
				rep.UniversalHTMLMatchCount++
				// Include the first 12 URL-eligible universal HTML fallback candidates in HTMLCandidateChain so output stays crisp.
				if len(rep.HTMLCandidateChain) < 12 {
					rID, tier, mode, uses, dslVer, sym := classifyHTMLRouteMeta(uEng, hr, hIdx, symbols)
					ev := WhereRouteEval{
						Stage:           "html",
						CandidateSource: "universal-html-fallback",
						AdapterID:       uEng.ID,
						Category:        uEng.Category,
						ManifestPath:    adapterFile(uEng),
						RouteID:         rID,
						RouteIndex:      hIdx,
						Matched:         true,
						Winner:          len(rep.HTMLCandidateChain) == 0,
						Reason:          reason,
						Params:          params,
						Tier:            tier,
						DSLVersion:      dslVer,
						Mode:            mode,
						Uses:            uses,
						GoSymbol:        sym,
					}
					rep.HTMLCandidateChain = append(rep.HTMLCandidateChain, ev)
				}
			}
		}
	}

	return rep, nil
}

func whereAdapterByIdentifier(query string, reg *declarativeRegistry, symbols map[string]WhereGoSymbol) (*AdapterWhereReport, error) {
	qNorm := strings.TrimSpace(query)
	qLow := strings.ToLower(qNorm)
	formatterName := strings.TrimPrefix(qLow, goFormatterPrefix)
	for _, s := range symbols {
		if strings.EqualFold(s.Function, qNorm) {
			formatterName = s.Name
		}
	}

	rep := &AdapterWhereReport{
		Query:     qNorm,
		QueryKind: "adapter",
	}

	seenAdapter := make(map[string]bool)
	addAdapter := func(m *DeclarativeAdapterManifest) {
		if m == nil || seenAdapter[m.ID] {
			return
		}
		seenAdapter[m.ID] = true
		rep.Adapters = append(rep.Adapters, buildAdapterDetailWhere(m, symbols))
	}

	// 1. Direct adapter ID match
	if m := reg.byID[qLow]; m != nil {
		addAdapter(m)
	}

	// 2. Match route twin.id, htmlRoutes[].id, route uses, or mode name across manifests
	matchedFormatterMode := false
	for _, m := range reg.manifests {
		for _, r := range m.Routes {
			if strings.EqualFold(r.Twin.ID, qNorm) {
				addAdapter(m)
			}
			if r.Uses == goFormatterPrefix+formatterName {
				addAdapter(m)
				matchedFormatterMode = true
			}
		}
		for _, hr := range m.HTMLRoutes {
			if strings.EqualFold(hr.ID, qNorm) {
				addAdapter(m)
			}
			if hr.Uses == goFormatterPrefix+formatterName {
				addAdapter(m)
				matchedFormatterMode = true
			}
			if hr.Mode != "" && strings.EqualFold(hr.Mode, formatterName) {
				addAdapter(m)
				matchedFormatterMode = true
			}
		}
	}

	if matchedFormatterMode && reg.byID[qLow] == nil {
		rep.QueryKind = "formatter"
	}
	if s, ok := symbols[formatterName]; ok {
		rep.FormatterSymbols = append(rep.FormatterSymbols, s)
	}

	if len(rep.Adapters) == 0 && len(rep.FormatterSymbols) == 0 {
		return nil, fmt.Errorf("no adapter, route, mode, or Go formatter found matching %q", query)
	}

	return rep, nil
}

// FormatAdapterWhereText formats an AdapterWhereReport as clean, scannable CLI output.
func FormatAdapterWhereText(rep *AdapterWhereReport) string {
	if rep == nil {
		return ""
	}
	var sb strings.Builder
	if rep.QueryKind == "url" {
		sb.WriteString(fmt.Sprintf("URL:                %s\n", rep.Query))
		sb.WriteString(fmt.Sprintf("Host:               %s (registrable: %s)\n", rep.Host, valueOrDashWhere(rep.RegistrableDomain)))
		sb.WriteString("\nHost / Domain Candidates:\n")
		if len(rep.HostCandidates) == 0 {
			sb.WriteString("  (none — universal engines only)\n")
		} else {
			for _, hc := range rep.HostCandidates {
				sb.WriteString(fmt.Sprintf("  - %-26s [%s: %s] -> %s (twin=%d, html=%d)\n",
					hc.AdapterID, hc.MatchKind, hc.MatchedPattern, hc.ManifestPath, hc.TwinRouteCount, hc.HTMLRouteCount))
			}
		}

		sb.WriteString("\nCandidate Route Evaluation Trace:\n")
		if len(rep.RouteTrace) == 0 {
			sb.WriteString("  (no host or indexed universal twin routes evaluated)\n")
		} else {
			for _, rt := range rep.RouteTrace {
				status := "SKIP"
				if rt.Winner {
					status = "WIN "
				} else if rt.Matched {
					status = "HIT "
				}
				sb.WriteString(fmt.Sprintf("  [%s] %-4s %-28s (%s) %s\n",
					status, strings.ToUpper(rt.Stage), rt.AdapterID+"/"+rt.RouteID, rt.CandidateSource, rt.Reason))
			}
		}

		sb.WriteString("\nWinning Pre-Fetch Twin:\n")
		if rep.WinningTwin == nil {
			sb.WriteString("  (none — proceeds to standard HTTP/HTML fetch)\n")
		} else {
			w := rep.WinningTwin
			sb.WriteString(fmt.Sprintf("  Adapter:          %s (route: %s)\n", w.AdapterID, w.RouteID))
			sb.WriteString(fmt.Sprintf("  Manifest:         %s\n", w.ManifestPath))
			sb.WriteString(fmt.Sprintf("  Resolved Twin:    %s (kind=%s, auth_mode=%s)\n", w.FetchURL, w.Kind, valueOrDashWhere(w.AuthMode)))
			if w.FallbackURL != "" {
				sb.WriteString(fmt.Sprintf("  Fallback Twin:    %s\n", w.FallbackURL))
			}
			if w.Tier == "pure-data" {
				sb.WriteString(fmt.Sprintf("  Tier:             Pure Data (YAML DSL v%d — %s)\n", max(w.DSLVersion, 1), w.Mode))
			} else {
				sb.WriteString(fmt.Sprintf("  Tier:             Go-Backed (%s, mode=%s)\n", w.Uses, w.Mode))
				if w.GoSymbol != nil {
					sb.WriteString(fmt.Sprintf("  Go Formatter:     %s (%s)\n", w.GoSymbol.Function, w.GoSymbol.Location))
				}
			}
		}

		sb.WriteString("\nPost-Fetch HTML Candidate Chain:\n")
		if len(rep.HTMLCandidateChain) == 0 {
			sb.WriteString("  (none)\n")
		} else {
			for i, hc := range rep.HTMLCandidateChain {
				tierDesc := fmt.Sprintf("Pure Data (DSL v%d %s)", max(hc.DSLVersion, 1), hc.Mode)
				if hc.Tier == "go-backed" {
					tierDesc = fmt.Sprintf("Go-Backed (%s)", hc.Uses)
					if hc.GoSymbol != nil {
						tierDesc += fmt.Sprintf(" -> %s (%s)", hc.GoSymbol.Function, hc.GoSymbol.Location)
					}
				}
				sb.WriteString(fmt.Sprintf("  %d. %s/%s [%s] — %s (%s)\n",
					i+1, hc.AdapterID, hc.RouteID, hc.CandidateSource, tierDesc, hc.ManifestPath))
			}
			if rep.UniversalHTMLMatchCount > len(rep.HTMLCandidateChain) {
				sb.WriteString(fmt.Sprintf("  ... +%d additional universal HTML fallback route(s)\n", rep.UniversalHTMLMatchCount-len(rep.HTMLCandidateChain)))
			}
		}
		if rep.UniversalHTMLSkipped {
			sb.WriteString(fmt.Sprintf("  Note: %s\n", rep.UniversalHTMLSkipReason))
		}
		return sb.String()
	}

	if len(rep.FormatterSymbols) > 0 {
		sb.WriteString("Go Formatters:\n")
		for _, s := range rep.FormatterSymbols {
			sb.WriteString(fmt.Sprintf("  - %s -> %s (%s)\n", s.Name, s.Function, s.Location))
		}
		if len(rep.Adapters) > 0 {
			sb.WriteString("\n")
		}
	}
	for idxA, a := range rep.Adapters {
		if idxA > 0 {
			sb.WriteString("\n")
		}
		tierLabel := "Pure Data (YAML DSL)"
		if a.Tier == "go-backed" {
			tierLabel = "Go-Backed"
		}
		sb.WriteString(fmt.Sprintf("Adapter:      %s (%s)\n", a.AdapterID, a.Name))
		sb.WriteString(fmt.Sprintf("Category:     %s\n", a.Category))
		sb.WriteString(fmt.Sprintf("Tier:         %s\n", tierLabel))
		sb.WriteString(fmt.Sprintf("Manifest:     %s\n", a.ManifestPath))
		sb.WriteString(fmt.Sprintf("Domains:      %s\n", strings.Join(a.Domains, ", ")))
		sb.WriteString("Routes:\n")
		for _, r := range a.Routes {
			if r.Tier == "pure-data" {
				sb.WriteString(fmt.Sprintf("  - [%-4s] %-24s Pure Data (DSL v%d %s) match=%s\n",
					strings.ToUpper(r.Stage), r.RouteID, max(r.DSLVersion, 1), r.Mode, r.MatchSummary))
			} else {
				loc := ""
				if r.GoSymbol != nil {
					loc = fmt.Sprintf(" -> %s (%s)", r.GoSymbol.Function, r.GoSymbol.Location)
				}
				sb.WriteString(fmt.Sprintf("  - [%-4s] %-24s Go-Backed (%s)%s match=%s\n",
					strings.ToUpper(r.Stage), r.RouteID, r.Uses, loc, r.MatchSummary))
			}
		}
	}
	return sb.String()
}

func valueOrDashWhere(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}
