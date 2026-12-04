package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// AdapterWhereOptions configures filesystem/inventory enrichment for WhereAdapter.
type AdapterWhereOptions struct {
	// RepoRoot is an optional path to the EdgeFetch repository root used to resolve
	// exact manifest paths on disk and Go `file:startLine-endLine` spans from the locally generated (git-ignored)
	// `docs/adapters/INVENTORY{.full,}.json`, when present.
	RepoRoot string
	// InventoryJSON optionally supplies adapter inventory bytes, e.g. `go run ./cmd/adapterinv --print-json` output
	// (used by WASM/CLI callers and tests; the inventory is not committed).
	InventoryJSON []byte
	// ManifestPaths optionally supplies pre-discovered `adapterId -> relative manifest YAML path` mappings.
	ManifestPaths map[string]string
	// AllowPageKeyTwins controls whether `page-key` twin routes are eligible during URL resolution (defaults to true when nil).
	AllowPageKeyTwins *bool
}

// WhereGoSymbol holds resolved Go function and source span metadata for a Go-backed route or engine.
type WhereGoSymbol struct {
	EntryID        string `json:"entryId,omitempty"`
	Kind           string `json:"kind,omitempty"`
	Mode           string `json:"mode,omitempty"`
	Function       string `json:"function"`
	File           string `json:"file"`
	StartLine      int    `json:"startLine"`
	EndLine        int    `json:"endLine"`
	Location       string `json:"location"`
	Expressibility string `json:"expressibility,omitempty"`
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
	InventorySymbolsLoaded  bool                 `json:"inventorySymbolsLoaded"`
}

type inventoryLiteBundle struct {
	EntryPoints []struct {
		ID             string `json:"id"`
		Mode           string `json:"mode"`
		Function       string `json:"function"`
		Kind           string `json:"kind"`
		File           string `json:"file"`
		StartLine      int    `json:"startLine"`
		EndLine        int    `json:"endLine"`
		Expressibility string `json:"expressibility"`
		Adapters       []struct {
			AdapterID string   `json:"adapterId"`
			Category  string   `json:"category"`
			RouteIDs  []string `json:"routeIds"`
		} `json:"adapters"`
	} `json:"entryPoints"`
}

type whereMetadataIndex struct {
	manifestPaths map[string]string
	byEntryID     map[string]WhereGoSymbol
	byMode        map[string][]WhereGoSymbol
	byFunc        map[string][]WhereGoSymbol
	adaptersByEP  map[string][]string
	hasInventory  bool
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

func extractYAMLTopLevelIDQuick(raw []byte) string {
	s := strings.ReplaceAll(string(raw), "\r\n", "\n")
	for _, ln := range strings.Split(s, "\n") {
		if strings.HasPrefix(ln, "id:") {
			val := strings.TrimSpace(ln[3:])
			if hash := strings.Index(val, " #"); hash >= 0 {
				val = strings.TrimSpace(val[:hash])
			}
			val = strings.Trim(val, `"'`)
			if val != "" {
				return val
			}
		}
	}
	return ""
}

func buildWhereMetadataIndex(opts AdapterWhereOptions) *whereMetadataIndex {
	idx := &whereMetadataIndex{
		manifestPaths: make(map[string]string),
		byEntryID:     make(map[string]WhereGoSymbol),
		byMode:        make(map[string][]WhereGoSymbol),
		byFunc:        make(map[string][]WhereGoSymbol),
		adaptersByEP:  make(map[string][]string),
	}
	for k, v := range opts.ManifestPaths {
		idx.manifestPaths[k] = v
	}

	repoRoot := detectWhereRepoRoot(opts.RepoRoot)
	if repoRoot != "" && len(idx.manifestPaths) == 0 {
		adaptersDir := filepath.Join(repoRoot, "internal", "extract", "adapters")
		if cats, err := os.ReadDir(adaptersDir); err == nil {
			for _, ce := range cats {
				if !ce.IsDir() || ce.Name() == "all" {
					continue
				}
				ids, err2 := os.ReadDir(filepath.Join(adaptersDir, ce.Name()))
				if err2 != nil {
					continue
				}
				for _, ie := range ids {
					if !ie.IsDir() {
						continue
					}
					yamlAbs := filepath.Join(adaptersDir, ce.Name(), ie.Name(), "adapter.yaml")
					if st, err3 := os.Stat(yamlAbs); err3 == nil && !st.IsDir() {
						idx.manifestPaths[ie.Name()] = fmt.Sprintf("internal/extract/adapters/%s/%s/adapter.yaml", ce.Name(), ie.Name())
					}
				}
			}
		}
		legacyDir := filepath.Join(repoRoot, "internal", "extract", "manifests")
		if files, err := os.ReadDir(legacyDir); err == nil {
			for _, fe := range files {
				if fe.IsDir() || (!strings.HasSuffix(fe.Name(), ".yaml") && !strings.HasSuffix(fe.Name(), ".yml")) {
					continue
				}
				rel := "internal/extract/manifests/" + fe.Name()
				stem := strings.TrimSuffix(strings.TrimSuffix(fe.Name(), ".yaml"), ".yml")
				if _, exists := idx.manifestPaths[stem]; !exists {
					idx.manifestPaths[stem] = rel
				}
				if raw, rErr := os.ReadFile(filepath.Join(legacyDir, fe.Name())); rErr == nil {
					if yamlID := extractYAMLTopLevelIDQuick(raw); yamlID != "" {
						if _, exists := idx.manifestPaths[yamlID]; !exists {
							idx.manifestPaths[yamlID] = rel
						}
					}
				}
			}
		}
	}

	invBytes := opts.InventoryJSON
	if len(invBytes) == 0 && repoRoot != "" {
		for _, name := range []string{"INVENTORY.full.json", "INVENTORY.json"} {
			if b, err := os.ReadFile(filepath.Join(repoRoot, "docs", "adapters", name)); err == nil {
				invBytes = b
				break
			}
		}
	}
	if len(invBytes) > 0 {
		var bundle inventoryLiteBundle
		if json.Unmarshal(invBytes, &bundle) == nil && len(bundle.EntryPoints) > 0 {
			idx.hasInventory = true
			spans := NewGoEntrySpanResolver(repoRoot)
			for _, ep := range bundle.EntryPoints {
				// The stable INVENTORY.json view carries no line spans; derive them from the Go source when available.
				if ep.StartLine <= 0 {
					ep.StartLine, ep.EndLine = spans.Resolve(ep.File, ep.Function)
				}
				location := ep.File
				if ep.StartLine > 0 {
					location = fmt.Sprintf("%s:%d-%d", ep.File, ep.StartLine, ep.EndLine)
				}
				sym := WhereGoSymbol{
					EntryID:        ep.ID,
					Kind:           ep.Kind,
					Mode:           ep.Mode,
					Function:       ep.Function,
					File:           ep.File,
					StartLine:      ep.StartLine,
					EndLine:        ep.EndLine,
					Location:       location,
					Expressibility: ep.Expressibility,
				}
				idx.byEntryID[ep.ID] = sym
				idx.byMode[ep.Mode] = append(idx.byMode[ep.Mode], sym)
				fnLow := strings.ToLower(ep.Function)
				idx.byFunc[fnLow] = append(idx.byFunc[fnLow], sym)
				if dot := strings.LastIndexByte(fnLow, '.'); dot >= 0 {
					shortFn := fnLow[dot+1:]
					if bracket := strings.IndexByte(shortFn, '['); bracket > 0 {
						shortFn = shortFn[:bracket]
					}
					idx.byFunc[shortFn] = append(idx.byFunc[shortFn], sym)
				}
				for _, ar := range ep.Adapters {
					idx.adaptersByEP[ep.ID] = append(idx.adaptersByEP[ep.ID], ar.AdapterID)
				}
			}
		}
	}
	return idx
}

func (idx *whereMetadataIndex) manifestPathFor(m *DeclarativeAdapterManifest) string {
	if p, ok := idx.manifestPaths[m.ID]; ok && p != "" {
		return p
	}
	return "internal/extract/manifests/" + m.ID + ".yaml"
}

func classifyTwinRouteMeta(m *DeclarativeAdapterManifest, r DeclarativeRouteSpec, rIdx int, idx *whereMetadataIndex) (routeID, tier, mode, uses string, dslVer int, sym *WhereGoSymbol) {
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
		kind, mName := ResolveRouteUsesKindAndMode(uses, false, string(r.Twin.Kind))
		mode = mName
		if s, ok := idx.byEntryID[kind+":"+mName]; ok {
			sc := s
			sym = &sc
		}
		return
	}
	ext := r.Extract
	switch {
	case ext.CommerceMode != "":
		tier = "go-backed"
		mode = ext.CommerceMode
		uses = "legacy/" + ext.CommerceMode
		if s, ok := idx.byEntryID["commerceMode:"+ext.CommerceMode]; ok {
			sc := s
			sym = &sc
		}
	case ext.JSONMode != "":
		tier = "go-backed"
		mode = ext.JSONMode
		uses = "legacy/" + ext.JSONMode
		if s, ok := idx.byEntryID["jsonMode:"+ext.JSONMode]; ok {
			sc := s
			sym = &sc
		}
	case ext.TextMode != "":
		tier = "go-backed"
		mode = ext.TextMode
		uses = "legacy/" + ext.TextMode
		if s, ok := idx.byEntryID["textMode:"+ext.TextMode]; ok {
			sc := s
			sym = &sc
		}
	case ext.IcimsPortal:
		tier = "go-backed"
		mode = "icimsPortal"
		uses = "legacy/icimsPortal"
		if s, ok := idx.byEntryID["textMode:icimsPortal"]; ok {
			sc := s
			sym = &sc
		}
	default:
		tier = "pure-data"
		if r.DSLV2 != nil || m.DSL == 2 {
			dslVer = 2
			mode = "dsl_v2"
		} else {
			dslVer = 1
			if ext.XML != nil {
				mode = "xml:" + ext.XML.Mode
			} else {
				mode = "json_dsl"
			}
		}
	}
	return
}

func isPureHTMLRouteForWhere(hr DeclarativeHTMLRouteSpec) bool {
	if strings.TrimSpace(hr.Uses) != "" {
		return false
	}
	switch hr.Mode {
	case "dom", "xml_items_table", "markdown_clean", "dsl_v2":
		return true
	case "embedded_json":
		if hr.Extract != nil && (hr.Extract.CommerceMode != "" || hr.Extract.JSONMode != "" || hr.Extract.TextMode != "" || hr.Extract.IcimsPortal) {
			return false
		}
		return true
	default:
		return false
	}
}

func classifyHTMLRouteMeta(m *DeclarativeAdapterManifest, hr DeclarativeHTMLRouteSpec, hIdx int, idx *whereMetadataIndex) (routeID, tier, mode, uses string, dslVer int, sym *WhereGoSymbol) {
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
		kind, mName := ResolveRouteUsesKindAndMode(uses, true, "")
		mode = mName
		if s, ok := idx.byEntryID[kind+":"+mName]; ok {
			sc := s
			sym = &sc
		}
		return
	}
	mode = hr.Mode
	if isPureHTMLRouteForWhere(hr) {
		tier = "pure-data"
		if hr.Mode == "dsl_v2" || hr.DSLV2 != nil {
			dslVer = 2
		} else {
			dslVer = 1
		}
		return
	}
	tier = "go-backed"
	uses = "legacy/" + hr.Mode
	if s, ok := idx.byEntryID["htmlMode:"+hr.Mode]; ok {
		sc := s
		sym = &sc
	} else if hr.Mode == "embedded_json" && hr.Extract != nil && hr.Extract.JSONMode != "" {
		if s2, ok2 := idx.byEntryID["jsonMode:"+hr.Extract.JSONMode]; ok2 {
			sc := s2
			sym = &sc
		}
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

func buildAdapterDetailWhere(m *DeclarativeAdapterManifest, idx *whereMetadataIndex) WhereAdapterDetail {
	var routes []WhereAdapterRouteDetail
	hasGo := false
	for rIdx, r := range m.Routes {
		rID, tier, mode, uses, dslVer, sym := classifyTwinRouteMeta(m, r, rIdx, idx)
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
		rID, tier, mode, uses, dslVer, sym := classifyHTMLRouteMeta(m, hr, hIdx, idx)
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
		ManifestPath:    idx.manifestPathFor(m),
		Domains:         append([]string(nil), m.Domains...),
		ExampleURLs:     append([]string(nil), m.ExampleURLs...),
		Routes:          routes,
	}
}

// WhereAdapter inspects either an `https://...` URL (tracing exact runtime host/wildcard/universal candidate
// evaluation, winning pre-fetch twin, post-fetch HTML chain, manifest path, and Go `file:startLine-endLine`)
// or an adapter ID / formatter mode / Go function name.
func WhereAdapter(target string, opts AdapterWhereOptions) (*AdapterWhereReport, error) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return nil, fmt.Errorf("adapter-where requires a <https://url>, <adapter-id>, or <formatter-name> argument")
	}
	reg := loadRegistry()
	idx := buildWhereMetadataIndex(opts)

	if strings.HasPrefix(trimmed, "https://") || strings.HasPrefix(trimmed, "http://") {
		return whereAdapterByURL(trimmed, reg, idx, opts)
	}
	return whereAdapterByIdentifier(trimmed, reg, idx)
}

func whereAdapterByURL(rawURL string, reg *declarativeRegistry, idx *whereMetadataIndex, opts AdapterWhereOptions) (*AdapterWhereReport, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return nil, fmt.Errorf("invalid URL %q: expected https://<public-host>/<path>", rawURL)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	regDom := GetRegistrableDomain(host)

	rep := &AdapterWhereReport{
		Query:                  rawURL,
		QueryKind:              "url",
		Host:                   host,
		RegistrableDomain:      regDom,
		InventorySymbolsLoaded: idx.hasInventory,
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
			ManifestPath:    idx.manifestPathFor(a),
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
					ManifestPath:    idx.manifestPathFor(a),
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
		rID, tier, mode, uses, dslVer, sym := classifyTwinRouteMeta(adapter, route, rIdx, idx)
		ev := WhereRouteEval{
			Stage:           "twin",
			CandidateSource: candSrc,
			AdapterID:       adapter.ID,
			Category:        adapter.Category,
			ManifestPath:    idx.manifestPathFor(adapter),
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

	// 3. Evaluate post-fetch HTML candidate chain in exact runtime order (`applyDeclarativeHTMLExtractorLazy`).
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
			rID, tier, mode, uses, dslVer, sym := classifyHTMLRouteMeta(adapter, hr, hIdx, idx)
			params, matched, reason := diagnoseDeclarativeRouteMatch(hr.Match, u, host, rawParts)
			ev := WhereRouteEval{
				Stage:           "html",
				CandidateSource: candSrc,
				AdapterID:       adapter.ID,
				Category:        adapter.Category,
				ManifestPath:    idx.manifestPathFor(adapter),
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
					rID, tier, mode, uses, dslVer, sym := classifyHTMLRouteMeta(uEng, hr, hIdx, idx)
					ev := WhereRouteEval{
						Stage:           "html",
						CandidateSource: "universal-html-fallback",
						AdapterID:       uEng.ID,
						Category:        uEng.Category,
						ManifestPath:    idx.manifestPathFor(uEng),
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

func whereAdapterByIdentifier(query string, reg *declarativeRegistry, idx *whereMetadataIndex) (*AdapterWhereReport, error) {
	qNorm := strings.TrimSpace(query)
	qLow := strings.ToLower(qNorm)
	qStrippedLegacy := strings.TrimPrefix(qLow, "legacy/")

	rep := &AdapterWhereReport{
		Query:                  qNorm,
		QueryKind:              "adapter",
		InventorySymbolsLoaded: idx.hasInventory,
	}

	seenAdapter := make(map[string]bool)
	addAdapter := func(m *DeclarativeAdapterManifest) {
		if m == nil || seenAdapter[m.ID] {
			return
		}
		seenAdapter[m.ID] = true
		rep.Adapters = append(rep.Adapters, buildAdapterDetailWhere(m, idx))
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
			if r.Uses != "" {
				_, uMode := ResolveRouteUsesKindAndMode(r.Uses, false, string(r.Twin.Kind))
				if strings.EqualFold(r.Uses, qNorm) || (uMode != "" && strings.EqualFold(uMode, qStrippedLegacy)) {
					addAdapter(m)
					matchedFormatterMode = true
				}
			}
			if (r.Extract.CommerceMode != "" && strings.EqualFold(r.Extract.CommerceMode, qStrippedLegacy)) ||
				(r.Extract.JSONMode != "" && strings.EqualFold(r.Extract.JSONMode, qStrippedLegacy)) ||
				(r.Extract.TextMode != "" && strings.EqualFold(r.Extract.TextMode, qStrippedLegacy)) ||
				(r.Extract.IcimsPortal && strings.EqualFold("icimsPortal", qStrippedLegacy)) {
				addAdapter(m)
				matchedFormatterMode = true
			}
		}
		for _, hr := range m.HTMLRoutes {
			if strings.EqualFold(hr.ID, qNorm) {
				addAdapter(m)
			}
			if hr.Uses != "" {
				_, uMode := ResolveRouteUsesKindAndMode(hr.Uses, true, "")
				if strings.EqualFold(hr.Uses, qNorm) || (uMode != "" && strings.EqualFold(uMode, qStrippedLegacy)) {
					addAdapter(m)
					matchedFormatterMode = true
				}
			}
			if hr.Mode != "" && strings.EqualFold(hr.Mode, qStrippedLegacy) {
				addAdapter(m)
				matchedFormatterMode = true
			}
		}
	}

	// 3. Match Go entry points in INVENTORY.json by EntryID, Mode, or Go Function name
	seenSym := make(map[string]bool)
	addSym := func(s WhereGoSymbol) {
		if !seenSym[s.EntryID] {
			seenSym[s.EntryID] = true
			rep.FormatterSymbols = append(rep.FormatterSymbols, s)
			for _, aid := range idx.adaptersByEP[s.EntryID] {
				addAdapter(reg.byID[aid])
			}
		}
	}
	if s, ok := idx.byEntryID[qNorm]; ok {
		matchedFormatterMode = true
		addSym(s)
	}
	for _, s := range idx.byMode[qStrippedLegacy] {
		matchedFormatterMode = true
		addSym(s)
	}
	for _, s := range idx.byFunc[qLow] {
		matchedFormatterMode = true
		addSym(s)
	}

	if matchedFormatterMode && reg.byID[qLow] == nil {
		rep.QueryKind = "formatter"
	}

	if len(rep.Adapters) == 0 && len(rep.FormatterSymbols) == 0 {
		return nil, fmt.Errorf("no adapter, route, mode, or Go formatter found matching %q", query)
	}

	sort.Slice(rep.FormatterSymbols, func(i, j int) bool {
		return rep.FormatterSymbols[i].EntryID < rep.FormatterSymbols[j].EntryID
	})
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
					sb.WriteString(fmt.Sprintf("  Go Formatter:     %s (%s) [%s]\n", w.GoSymbol.Function, w.GoSymbol.Location, w.GoSymbol.Expressibility))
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
		sb.WriteString("Go Formatter / Engine Entry Points:\n")
		for _, s := range rep.FormatterSymbols {
			sb.WriteString(fmt.Sprintf("  - %s -> %s (%s) [expressibility: %s]\n",
				s.EntryID, s.Function, s.Location, valueOrDashWhere(s.Expressibility)))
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
					loc = fmt.Sprintf(" -> %s (%s) [%s]", r.GoSymbol.Function, r.GoSymbol.Location, r.GoSymbol.Expressibility)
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
