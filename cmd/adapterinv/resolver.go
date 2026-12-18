package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// Manifest structures matching internal/extract/manifests/compiled.json.
type rawCompiledBundle struct {
	Version   int           `json:"version"`
	Manifests []rawManifest `json:"manifests"`
}

type rawManifest struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Category        string         `json:"category"`
	DSL             int            `json:"dsl"`
	UniversalEngine bool           `json:"universalEngine"`
	AuthMode        string         `json:"auth_mode"`
	Domains         []string       `json:"domains"`
	ExampleURLs     []string       `json:"exampleUrls"`
	Match           map[string]any `json:"match"`
	Twin            *rawTwinSpec   `json:"twin"`
	Extract         *rawExtract    `json:"extract"`
	DSLV2           map[string]any `json:"dslV2"`
	Uses            string         `json:"uses"`
	Routes          []rawRoute     `json:"routes"`
	HTMLRoutes      []rawHTMLRoute `json:"htmlRoutes"`
	Catalog         map[string]any `json:"catalog"`
}

type rawRoute struct {
	Match   map[string]any `json:"match"`
	Twin    rawTwinSpec    `json:"twin"`
	Extract rawExtract     `json:"extract"`
	DSLV2   map[string]any `json:"dslV2"`
	Uses    string         `json:"uses"`
}

type rawTwinSpec struct {
	ID       string `json:"id"`
	FetchURL string `json:"fetchUrl"`
	Kind     string `json:"kind"`
}

type rawExtract struct {
	CommerceMode string      `json:"commerceMode"`
	JSONMode     string      `json:"jsonMode"`
	TextMode     string      `json:"textMode"`
	IcimsPortal  bool        `json:"icimsPortal"`
	JSONSource   string      `json:"jsonSource"`
	XML          *rawXMLSpec `json:"xml"`
	Fallback     *rawExtract `json:"fallbackExtract"`
}

type rawXMLSpec struct {
	Mode string `json:"mode"`
}

type rawHTMLRoute struct {
	ID          string         `json:"id"`
	Mode        string         `json:"mode"`
	Uses        string         `json:"uses"`
	CleanPreset string         `json:"cleanPreset"`
	Extract     *rawExtract    `json:"extract"`
	XML         *rawXMLSpec    `json:"xml"`
	DSLV2       map[string]any `json:"dslV2"`
}

// ResolvedTarget represents the concrete Go function (or inline switch case) handling an entry point.
type ResolvedTarget struct {
	Func              *FuncInfo
	InlineNode        ast.Node
	InlineStartLine   int
	InlineEndLine     int
	InlineInSwitch    bool
	NoOpCompanionStub bool
	Chain             []string
}

type externalRegTarget struct {
	fn      *FuncInfo
	passLit string
}

type entryUsage struct {
	kind     string
	mode     string
	adapters map[string]*EntryAdapterRef
	routes   int
}

var pureHTMLModes = map[string]bool{
	"dom":             true,
	"embedded_json":   true,
	"xml_items_table": true,
	"markdown_clean":  true,
	"dsl_v2":          true,
}

// UniversalEngineSpec defines a Go-dispatched universal extractor in internal/extract outside compiled.json.
type UniversalEngineSpec struct {
	Mode    string
	FuncKey string
}

var builtinGoUniversalEngines = []UniversalEngineSpec{
	{Mode: "universal_schema_org_jsonld", FuncKey: "extract.ExtractUniversalSchemaOrg"},
	{Mode: "universal_ssr_hydration", FuncKey: "extract.RecoverSSRHydrationContent"},
	{Mode: "universal_nextjs_rsc_flight", FuncKey: "extract.ExtractNextRSCFlight"},
	{Mode: "universal_platform_companion_twin", FuncKey: "extract.DiscoverPlatformCompanionTwin"},
	{Mode: "universal_wordpress_rest_twin", FuncKey: "extract.FormatWordPressRestPostJSON"},
	{Mode: "universal_gatsby_pagedata_twin", FuncKey: "extract.FormatGatsbyPageDataJSON"},
	{Mode: "universal_inertia_page_props", FuncKey: "extract.FormatInertiaPagePropsToMarkdown"},
	{Mode: "universal_microdata_product", FuncKey: "extract.ExtractMicrodataProduct"},
	{Mode: "universal_rss_atom_feed_xml", FuncKey: "extract.FormatFeedXMLToMarkdown"},
	{Mode: "universal_openapi_spec", FuncKey: "extract.FormatOpenAPISpecToMarkdown"},
	{Mode: "universal_jupyter_notebook", FuncKey: "extract.FormatJupyterNotebookToMarkdown"},
	{Mode: "universal_delimited_csv_tsv", FuncKey: "extract.FormatDelimitedTableToMarkdown"},
	{Mode: "universal_icalendar", FuncKey: "extract.FormatICalendarToMarkdown"},
	{Mode: "universal_vcard", FuncKey: "extract.FormatVCardToMarkdown"},
	{Mode: "universal_git_patch", FuncKey: "extract.FormatGitPatchToMarkdown"},
	{Mode: "universal_source_code", FuncKey: "extract.FormatSourceCodeURLToMarkdown"},
	{Mode: "universal_pdf_text", FuncKey: "extract.ExtractPDFText"},
	{Mode: "universal_llms_txt", FuncKey: "extract.ParseLlmsTxt"},
	{Mode: "universal_youtube_watch_html", FuncKey: "extract.ExtractYouTubeWatchMetadataFromHTML"},
	{Mode: "universal_substack_preload_html", FuncKey: "extract.extractSubstackPreloadDataFullDocGo"},
	{Mode: "universal_hackernews_html", FuncKey: "extract.extractHackerNewsMarkdownFullDocGo"},
}

// ManifestResolutionResult holds all route statistics and resolved Go entry points.
type ManifestResolutionResult struct {
	Manifests               []rawManifest
	TotalAdapters           int
	UniversalEngineAdapters int
	TwinRoutes              RouteBreakdown
	HTMLRoutes              RouteBreakdown
	CombinedRoutes          RouteBreakdown
	PureDataAdapters        []PureDataAdapterRef
	AdaptersWithGoCode      int
	EntryPoints             []*EntryPoint
	Targets                 map[string]*ResolvedTarget
}

func roundPct(part, total int) float64 {
	if total == 0 {
		return 0
	}
	v := (float64(part) * 100.0) / float64(total)
	return float64(int(v*100+0.5)) / 100.0
}

// ResolveAllEntryPoints parses compiled.json and resolves every Go entry point through AST dispatch chains.
func ResolveAllEntryPoints(idx *CodebaseIndex) (*ManifestResolutionResult, error) {
	compiledPath := filepath.Join(idx.RepoRoot, "internal", "extract", "manifests", "compiled.json")
	rawBytes, err := os.ReadFile(compiledPath)
	if err != nil {
		return nil, fmt.Errorf("read compiled.json: %w", err)
	}
	var bundle rawCompiledBundle
	if err := json.Unmarshal(rawBytes, &bundle); err != nil {
		return nil, fmt.Errorf("decode compiled.json: %w", err)
	}

	extHTMLMap, extCommerceMap := collectExternalModeRegistrations(idx)

	usages := make(map[string]*entryUsage)
	recordUsage := func(kind, mode string, m rawManifest, routeID string) {
		key := kind + ":" + mode
		u, exists := usages[key]
		if !exists {
			u = &entryUsage{
				kind:     kind,
				mode:     mode,
				adapters: make(map[string]*EntryAdapterRef),
			}
			usages[key] = u
		}
		u.routes++
		aref, ok := u.adapters[m.ID]
		if !ok {
			aref = &EntryAdapterRef{
				AdapterID:       m.ID,
				Category:        m.Category,
				UniversalEngine: m.UniversalEngine,
			}
			u.adapters[m.ID] = aref
		}
		aref.RouteIDs = append(aref.RouteIDs, routeID)
	}

	res := &ManifestResolutionResult{
		Manifests:     bundle.Manifests,
		TotalAdapters: len(bundle.Manifests),
		Targets:       make(map[string]*ResolvedTarget),
	}

	for _, m := range bundle.Manifests {
		if m.UniversalEngine {
			res.UniversalEngineAdapters++
		}
		var routes []rawRoute
		if m.Match != nil && m.Twin != nil && (m.Extract != nil || m.DSLV2 != nil || m.Uses != "") {
			var extVal rawExtract
			if m.Extract != nil {
				extVal = *m.Extract
			}
			routes = append(routes, rawRoute{
				Match:   m.Match,
				Twin:    *m.Twin,
				Extract: extVal,
				DSLV2:   m.DSLV2,
				Uses:    m.Uses,
			})
		}
		for _, r := range m.Routes {
			// PRIMITIVES-RFC P35: a route that sets none of extract, dslV2 or uses runs the manifest's shared dslV2.
			if m.DSLV2 != nil && m.Match == nil && r.DSLV2 == nil && r.Uses == "" && r.Extract == (rawExtract{}) {
				r.DSLV2 = m.DSLV2
			}
			routes = append(routes, r)
		}

		adapterUsedGo := false
		var pureModes []string
		pureModeSeen := make(map[string]bool)
		addPureMode := func(pm string) {
			if !pureModeSeen[pm] {
				pureModeSeen[pm] = true
				pureModes = append(pureModes, pm)
			}
		}

		for rIdx, r := range routes {
			res.TwinRoutes.Total++
			routeID := r.Twin.ID
			if routeID == "" {
				routeID = fmt.Sprintf("%s#twin-%d", m.ID, rIdx)
			}
			e := r.Extract
			switch {
			case r.Uses != "":
				res.TwinRoutes.GoBacked++
				adapterUsedGo = true
				uKind, uMode := extract.ResolveRouteUsesKindAndMode(r.Uses, false, r.Twin.Kind)
				recordUsage(uKind, uMode, m, routeID)
			case e.CommerceMode != "":
				res.TwinRoutes.GoBacked++
				adapterUsedGo = true
				recordUsage("commerceMode", e.CommerceMode, m, routeID)
			case e.JSONMode != "":
				res.TwinRoutes.GoBacked++
				adapterUsedGo = true
				recordUsage("jsonMode", e.JSONMode, m, routeID)
			case e.TextMode != "":
				res.TwinRoutes.GoBacked++
				adapterUsedGo = true
				recordUsage("textMode", e.TextMode, m, routeID)
			case e.IcimsPortal:
				res.TwinRoutes.GoBacked++
				adapterUsedGo = true
				recordUsage("textMode", "icimsPortal", m, routeID)
			default:
				res.TwinRoutes.PureData++
				if r.DSLV2 != nil {
					addPureMode("dsl_v2")
				} else if e.XML != nil {
					addPureMode("xml:" + e.XML.Mode)
				} else {
					addPureMode("json_dsl")
				}
			}
		}

		for hIdx, hr := range m.HTMLRoutes {
			res.HTMLRoutes.Total++
			routeID := hr.ID
			if routeID == "" {
				routeID = fmt.Sprintf("%s#html-%d", m.ID, hIdx)
			} else if len(m.HTMLRoutes) > 1 {
				routeID = fmt.Sprintf("%s#%d", hr.ID, hIdx)
			}
			if hr.Uses != "" {
				res.HTMLRoutes.GoBacked++
				adapterUsedGo = true
				uKind, uMode := extract.ResolveRouteUsesKindAndMode(hr.Uses, true, "")
				recordUsage(uKind, uMode, m, routeID)
			} else if pureHTMLModes[hr.Mode] && (hr.Extract == nil || (hr.Extract.JSONMode == "" && hr.Extract.TextMode == "" && hr.Extract.CommerceMode == "" && !hr.Extract.IcimsPortal)) {
				res.HTMLRoutes.PureData++
				if hr.Mode == "markdown_clean" && hr.CleanPreset != "" {
					addPureMode("markdown_clean:" + hr.CleanPreset)
				} else {
					addPureMode(hr.Mode)
				}
			} else {
				res.HTMLRoutes.GoBacked++
				adapterUsedGo = true
				recordUsage("htmlMode", hr.Mode, m, routeID)
			}
		}

		// `catalog.platform` selects a Go catalog reader, so the adapter keeps Go code even when all its routes are data.
		if adapterUsedGo || m.Catalog != nil {
			res.AdaptersWithGoCode++
		} else {
			sort.Strings(pureModes)
			res.PureDataAdapters = append(res.PureDataAdapters, PureDataAdapterRef{
				AdapterID:       m.ID,
				Category:        m.Category,
				TwinRoutes:      len(routes),
				HTMLRoutes:      len(m.HTMLRoutes),
				Modes:           pureModes,
				UniversalEngine: m.UniversalEngine,
			})
		}
	}

	sort.Slice(res.PureDataAdapters, func(i, j int) bool {
		return res.PureDataAdapters[i].AdapterID < res.PureDataAdapters[j].AdapterID
	})

	res.TwinRoutes.PureDataPct = roundPct(res.TwinRoutes.PureData, res.TwinRoutes.Total)
	res.TwinRoutes.GoBackedPct = roundPct(res.TwinRoutes.GoBacked, res.TwinRoutes.Total)
	res.HTMLRoutes.PureDataPct = roundPct(res.HTMLRoutes.PureData, res.HTMLRoutes.Total)
	res.HTMLRoutes.GoBackedPct = roundPct(res.HTMLRoutes.GoBacked, res.HTMLRoutes.Total)
	res.CombinedRoutes = RouteBreakdown{
		Total:    res.TwinRoutes.Total + res.HTMLRoutes.Total,
		PureData: res.TwinRoutes.PureData + res.HTMLRoutes.PureData,
		GoBacked: res.TwinRoutes.GoBacked + res.HTMLRoutes.GoBacked,
	}
	res.CombinedRoutes.PureDataPct = roundPct(res.CombinedRoutes.PureData, res.CombinedRoutes.Total)
	res.CombinedRoutes.GoBackedPct = roundPct(res.CombinedRoutes.GoBacked, res.CombinedRoutes.Total)

	// Sort usage keys deterministically and resolve every Go entry point.
	usageKeys := make([]string, 0, len(usages))
	for k := range usages {
		usageKeys = append(usageKeys, k)
	}
	sort.Strings(usageKeys)

	var unresolved []string
	for _, uk := range usageKeys {
		u := usages[uk]
		target, err := resolveSingleMode(idx, u.kind, u.mode, extHTMLMap, extCommerceMap)
		if err != nil || target == nil || target.Func == nil {
			unresolved = append(unresolved, fmt.Sprintf("%s (%v)", uk, err))
			continue
		}
		adapters := make([]EntryAdapterRef, 0, len(u.adapters))
		for _, ar := range u.adapters {
			sort.Strings(ar.RouteIDs)
			adapters = append(adapters, *ar)
		}
		sort.Slice(adapters, func(i, j int) bool {
			return adapters[i].AdapterID < adapters[j].AdapterID
		})

		fn := target.Func
		startLine := fn.StartLine
		endLine := fn.EndLine
		loc := fn.LOC
		funcLabel := fn.DisplayName
		if target.InlineInSwitch && target.InlineStartLine > 0 {
			startLine = target.InlineStartLine
			endLine = target.InlineEndLine
			loc = endLine - startLine + 1
			funcLabel = fmt.Sprintf("%s[case:%s]", fn.DisplayName, u.mode)
		}

		ep := &EntryPoint{
			ID:                u.kind + ":" + u.mode,
			Mode:              u.mode,
			Function:          funcLabel,
			Name:              fmt.Sprintf("%s (%s)", u.mode, funcLabel),
			Kind:              u.kind,
			DispatcherChain:   target.Chain,
			InlineInSwitch:    target.InlineInSwitch,
			NoOpCompanionStub: target.NoOpCompanionStub,
			File:              fn.File,
			StartLine:         startLine,
			EndLine:           endLine,
			LOC:               loc,
			ReachableLOC:      loc,
			DocComment:        fn.DocComment,
			HasDocComment:     fn.HasDocComment,
			AdapterCount:      len(adapters),
			RouteCount:        u.routes,
			Adapters:          adapters,
		}
		res.Targets[ep.ID] = target
		res.EntryPoints = append(res.EntryPoints, ep)
	}

	// Add Go-dispatched universal extractors in internal/extract.
	for _, ue := range builtinGoUniversalEngines {
		fn := idx.Funcs[ue.FuncKey]
		if fn == nil {
			unresolved = append(unresolved, fmt.Sprintf("universalEngine:%s (missing %s)", ue.Mode, ue.FuncKey))
			continue
		}
		ep := &EntryPoint{
			ID:            "universalEngine:" + ue.Mode,
			Mode:          ue.Mode,
			Function:      fn.DisplayName,
			Name:          fmt.Sprintf("%s (%s)", ue.Mode, fn.DisplayName),
			Kind:          "universalEngine",
			File:          fn.File,
			StartLine:     fn.StartLine,
			EndLine:       fn.EndLine,
			LOC:           fn.LOC,
			ReachableLOC:  fn.LOC,
			DocComment:    fn.DocComment,
			HasDocComment: fn.HasDocComment,
			AdapterCount:  0,
			RouteCount:    0,
			Adapters:      []EntryAdapterRef{},
		}
		res.Targets[ep.ID] = &ResolvedTarget{Func: fn}
		res.EntryPoints = append(res.EntryPoints, ep)
	}

	if len(unresolved) > 0 {
		return nil, fmt.Errorf("failed to resolve %d Go entry points:\n  %s", len(unresolved), strings.Join(unresolved, "\n  "))
	}

	sort.Slice(res.EntryPoints, func(i, j int) bool {
		return res.EntryPoints[i].ID < res.EntryPoints[j].ID
	})

	return res, nil
}

func resolveSingleMode(
	idx *CodebaseIndex,
	kind, mode string,
	extHTML map[string]externalRegTarget,
	extComm map[string]externalRegTarget,
) (*ResolvedTarget, error) {
	switch kind {
	case "htmlMode":
		if reg, ok := extHTML[mode]; ok {
			searchMode := mode
			if reg.passLit != "" {
				searchMode = reg.passLit
			}
			return traceDispatcherToLeaf(idx, reg.fn, searchMode, []string{"externalHTMLModesLazy[" + mode + "]"}, 0)
		}
		root := idx.Funcs["extract.executeDeclarativeHTMLRouteDeclHTMLWithOpts"]
		if root == nil {
			return nil, fmt.Errorf("missing executeDeclarativeHTMLRouteDeclHTMLWithOpts")
		}
		return traceDispatcherToLeaf(idx, root, mode, nil, 0)

	case "jsonMode":
		root := idx.Funcs["extract.(DeclarativeTwinMatch).formatJSONBytesTwin"]
		if root == nil {
			return nil, fmt.Errorf("missing formatJSONBytesTwin")
		}
		return traceDispatcherToLeaf(idx, root, mode, nil, 0)

	case "textMode":
		root := idx.Funcs["extract.(DeclarativeTwinMatch).formatTextTwinWithExt"]
		if root == nil {
			return nil, fmt.Errorf("missing formatTextTwinWithExt")
		}
		return traceDispatcherToLeaf(idx, root, mode, nil, 0)

	case "commerceMode":
		if reg, ok := extComm[mode]; ok {
			searchMode := mode
			if reg.passLit != "" {
				searchMode = reg.passLit
			}
			return traceDispatcherToLeaf(idx, reg.fn, searchMode, []string{"externalCommerceModes[" + mode + "]"}, 0)
		}
		root := idx.Funcs["extract.formatCommerceTwinGo"]
		if root == nil {
			return nil, fmt.Errorf("missing formatCommerceTwinGo")
		}
		return traceDispatcherToLeaf(idx, root, mode, nil, 0)
	}
	return nil, fmt.Errorf("unknown kind %q", kind)
}

func traceDispatcherToLeaf(idx *CodebaseIndex, fn *FuncInfo, modeVal string, chain []string, depth int) (*ResolvedTarget, error) {
	if fn == nil || fn.Decl == nil || fn.Decl.Body == nil || depth > 8 {
		return nil, fmt.Errorf("max depth or nil body at %v", chain)
	}
	pp := idx.Packages[fn.PkgRelDir]

	// 1. Check SwitchStmt / IfStmt inside fn.Decl.Body for modeVal.
	var matchedCase *ast.CaseClause
	var defaultCase *ast.CaseClause
	var matchedIf *ast.IfStmt

	for _, stmt := range fn.Decl.Body.List {
		findModeBranchInStmt(idx, pp, stmt, modeVal, &matchedCase, &defaultCase, &matchedIf)
		if matchedCase != nil || matchedIf != nil {
			break
		}
	}

	nextChain := append(append([]string(nil), chain...), fn.DisplayName)

	if matchedCase != nil {
		// Only treat matchedCase as a dispatch/impl branch if it returns or assigns a doc/result (not a boolean marker check like ExtractWave2bCommerceHTML).
		if caseReturnsOrAssignsResult(idx, pp, matchedCase.Body) {
			if isNoOpNilReturn(matchedCase.Body) {
				sp := idx.Fset.Position(matchedCase.Pos())
				ep := idx.Fset.Position(matchedCase.End())
				return &ResolvedTarget{
					Func:              fn,
					InlineNode:        matchedCase,
					InlineStartLine:   sp.Line,
					InlineEndLine:     ep.Line,
					InlineInSwitch:    true,
					NoOpCompanionStub: true,
					Chain:             chain,
				}, nil
			}
			cands := narrowCandidatesToMode(idx, findExtractorCalleeInNodes(idx, pp, matchedCase.Body, fn.Key), modeVal)
			if len(cands) == 1 && !nodesConstructResultStruct(matchedCase.Body) {
				return traceDispatcherToLeaf(idx, cands[0], modeVal, nextChain, depth+1)
			}
			sp := idx.Fset.Position(matchedCase.Pos())
			ep := idx.Fset.Position(matchedCase.End())
			return &ResolvedTarget{
				Func:            fn,
				InlineNode:      matchedCase,
				InlineStartLine: sp.Line,
				InlineEndLine:   ep.Line,
				InlineInSwitch:  true,
				Chain:           chain,
			}, nil
		}
	}

	if matchedIf != nil {
		cands := narrowCandidatesToMode(idx, findExtractorCalleeInNodes(idx, pp, matchedIf.Body.List, fn.Key), modeVal)
		if len(cands) == 1 && !nodesConstructResultStruct(matchedIf.Body.List) {
			return traceDispatcherToLeaf(idx, cands[0], modeVal, nextChain, depth+1)
		}
		if nodesConstructResultStruct(matchedIf.Body.List) {
			if modeVal == "icimsPortal" {
				for _, c := range cands {
					if c.Name == "parseIcimsPortalHTMLDeclHTML" {
						return traceDispatcherToLeaf(idx, c, modeVal, nextChain, depth+1)
					}
				}
			}
			sp := idx.Fset.Position(matchedIf.Pos())
			ep := idx.Fset.Position(matchedIf.End())
			return &ResolvedTarget{
				Func:            fn,
				InlineNode:      matchedIf,
				InlineStartLine: sp.Line,
				InlineEndLine:   ep.Line,
				InlineInSwitch:  true,
				Chain:           nextChain,
			}, nil
		}
	}

	if defaultCase != nil {
		var defIf *ast.IfStmt
		var dummyCase, dummyDef *ast.CaseClause
		for _, s := range defaultCase.Body {
			findModeBranchInStmt(idx, pp, s, modeVal, &dummyCase, &dummyDef, &defIf)
			if defIf != nil {
				break
			}
		}
		if defIf != nil {
			cands := findExtractorCalleeInNodes(idx, pp, defIf.Body.List, fn.Key)
			if len(cands) == 1 {
				return traceDispatcherToLeaf(idx, cands[0], modeVal, nextChain, depth+1)
			}
		}
		cands := findExtractorCalleeInNodes(idx, pp, defaultCase.Body, fn.Key)
		if len(cands) == 1 && !nodesConstructResultStruct(defaultCase.Body) {
			return traceDispatcherToLeaf(idx, cands[0], modeVal, nextChain, depth+1)
		}
	}

	// If fn forwards its first string parameter (mode) to a single inner extractor/dispatcher function
	// (e.g. formatWave3SecurityIntelText -> FormatWave3SecurityIntelTextDoc or RunWave3* -> Wave3*RunHTML), trace through it!
	var modeForwardCallees []*FuncInfo
	seenFwd := make(map[string]bool)
	for _, stmt := range fn.Decl.Body.List {
		ast.Inspect(stmt, func(n ast.Node) bool {
			ce, okC := n.(*ast.CallExpr)
			if !okC || !callForwardsFirstParam(fn, ce) {
				return true
			}
			if sub := resolveCallTarget(idx, pp, ce); sub != nil && sub.Key != fn.Key && !wrapperAdapterFuncs[sub.Key] && isExtractorOrFormatterSig(sub) {
				if !seenFwd[sub.Key] {
					seenFwd[sub.Key] = true
					modeForwardCallees = append(modeForwardCallees, sub)
				}
			}
			return true
		})
	}
	if len(modeForwardCallees) == 1 {
		return traceDispatcherToLeaf(idx, modeForwardCallees[0], modeVal, nextChain, depth+1)
	}

	// No sub-dispatch inside fn -> fn itself is the leaf extractor/formatter function!
	return &ResolvedTarget{
		Func:  fn,
		Chain: chain,
	}, nil
}

// narrowCandidatesToMode picks the callee that handles modeVal when a matched mode branch calls several extractors.
// A family branch such as `if IsWave2cLawJSONMode(ext.JSONMode) { ... }` can hold a nested special case for one
// sibling mode (a migrated mode dispatched to its dslV2 spec) next to the family dispatcher. Only the callees whose
// body names the mode literal, directly or through a string-keyed helper they call, handle it. When exactly one
// does, it is the candidate; otherwise the list is returned unchanged (the caller then keeps the branch inline).
func narrowCandidatesToMode(idx *CodebaseIndex, cands []*FuncInfo, modeVal string) []*FuncInfo {
	if len(cands) < 2 || modeVal == "" {
		return cands
	}
	var keep []*FuncInfo
	for _, c := range cands {
		if funcMentionsModeLiteral(idx, c, modeVal, 0) {
			keep = append(keep, c)
		}
	}
	if len(keep) == 1 {
		return keep
	}
	return cands
}

// funcMentionsModeLiteral reports whether fn's body contains the string constant modeVal, or calls a function whose
// first parameter is a string (a mode-keyed helper) that does, up to three calls deep.
func funcMentionsModeLiteral(idx *CodebaseIndex, fn *FuncInfo, modeVal string, depth int) bool {
	if fn == nil || fn.Decl == nil || fn.Decl.Body == nil || depth > 3 {
		return false
	}
	pp := idx.Packages[fn.PkgRelDir]
	found := false
	ast.Inspect(fn.Decl.Body, func(n ast.Node) bool {
		if found || n == nil {
			return false
		}
		if expr, ok := n.(ast.Expr); ok {
			if lit, okL := evalStringConstOrLit(pp, expr); okL && lit == modeVal {
				found = true
				return false
			}
		}
		if ce, ok := n.(*ast.CallExpr); ok {
			sub := resolveCallTarget(idx, pp, ce)
			if sub != nil && sub.Key != fn.Key && firstParamIsString(sub) && funcMentionsModeLiteral(idx, sub, modeVal, depth+1) {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func firstParamIsString(fn *FuncInfo) bool {
	if fn == nil || fn.TypeObj == nil {
		return false
	}
	sig, ok := fn.TypeObj.Type().(*types.Signature)
	return ok && sig.Params().Len() > 0 && sig.Params().At(0).Type().String() == "string"
}

func callForwardsFirstParam(fn *FuncInfo, ce *ast.CallExpr) bool {
	if fn == nil || fn.Decl == nil || fn.Decl.Type == nil || fn.Decl.Type.Params == nil || len(fn.Decl.Type.Params.List) == 0 || len(ce.Args) == 0 {
		return false
	}
	firstParamList := fn.Decl.Type.Params.List[0]
	if len(firstParamList.Names) == 0 || types.ExprString(firstParamList.Type) != "string" {
		return false
	}
	p0Name := firstParamList.Names[0].Name
	if argID, ok := ce.Args[0].(*ast.Ident); ok && argID.Name == p0Name {
		return true
	}
	return false
}

func findModeBranchInStmt(
	idx *CodebaseIndex,
	pp *ParsedPackage,
	stmt ast.Stmt,
	modeVal string,
	matchedCase **ast.CaseClause,
	defaultCase **ast.CaseClause,
	matchedIf **ast.IfStmt,
) {
	if *matchedCase != nil || *matchedIf != nil {
		return
	}
	switch s := stmt.(type) {
	case *ast.SwitchStmt:
		if s.Tag == nil {
			// Tagless switch `switch { case mode == "...": ... }`
			for _, b := range s.Body.List {
				cc, ok := b.(*ast.CaseClause)
				if !ok {
					continue
				}
				for _, cond := range cc.List {
					if exprMatchesMode(idx, pp, cond, modeVal) && caseReturnsOrAssignsResult(idx, pp, cc.Body) {
						*matchedCase = cc
						return
					}
				}
			}
			return
		}
		var def *ast.CaseClause
		for _, b := range s.Body.List {
			cc, ok := b.(*ast.CaseClause)
			if !ok {
				continue
			}
			if len(cc.List) == 0 {
				def = cc
				continue
			}
			for _, expr := range cc.List {
				if lit, okL := evalStringConstOrLit(pp, expr); okL && lit == modeVal && caseReturnsOrAssignsResult(idx, pp, cc.Body) {
					*matchedCase = cc
					return
				}
			}
		}
		if def != nil && *defaultCase == nil && caseReturnsOrAssignsResult(idx, pp, def.Body) {
			*defaultCase = def
		}

	case *ast.IfStmt:
		if exprMatchesMode(idx, pp, s.Cond, modeVal) {
			if len(findExtractorCalleeInNodes(idx, pp, s.Body.List, "")) > 0 || nodesConstructResultStruct(s.Body.List) || isNoOpNilReturn(s.Body.List) {
				*matchedIf = s
				return
			}
		}
		if s.Else != nil {
			findModeBranchInStmt(idx, pp, s.Else, modeVal, matchedCase, defaultCase, matchedIf)
		}
	case *ast.BlockStmt:
		for _, sub := range s.List {
			findModeBranchInStmt(idx, pp, sub, modeVal, matchedCase, defaultCase, matchedIf)
			if *matchedCase != nil || *matchedIf != nil {
				return
			}
		}
	}
}

func exprMatchesMode(idx *CodebaseIndex, pp *ParsedPackage, expr ast.Expr, modeVal string) bool {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return exprMatchesMode(idx, pp, e.X, modeVal)
	case *ast.BinaryExpr:
		switch e.Op {
		case token.EQL:
			if lit, ok := evalStringConstOrLit(pp, e.Y); ok && lit == modeVal {
				return true
			}
			if lit, ok := evalStringConstOrLit(pp, e.X); ok && lit == modeVal {
				return true
			}
		case token.LAND:
			// e.g. `ext.JSONMode != "" && isWave2aOr2bJSONMode(ext.JSONMode)`
			return exprMatchesMode(idx, pp, e.X, modeVal) || exprMatchesMode(idx, pp, e.Y, modeVal)
		case token.LOR:
			return exprMatchesMode(idx, pp, e.X, modeVal) || exprMatchesMode(idx, pp, e.Y, modeVal)
		}
	case *ast.SelectorExpr:
		if modeVal == "icimsPortal" && e.Sel.Name == "IcimsPortal" {
			return true
		}
	case *ast.CallExpr:
		callee := resolveCallTarget(idx, pp, e)
		if callee != nil && isModePredicateFunc(callee) {
			return predicateAcceptsMode(idx, callee, modeVal, 0)
		}
	}
	return false
}

func isModePredicateFunc(fn *FuncInfo) bool {
	if fn == nil || fn.TypeObj == nil {
		return false
	}
	sig, ok := fn.TypeObj.Type().(*types.Signature)
	if !ok || sig.Params().Len() != 1 || sig.Results().Len() != 1 {
		return false
	}
	p0 := sig.Params().At(0).Type().String()
	r0 := sig.Results().At(0).Type().String()
	if p0 != "string" || r0 != "bool" {
		return false
	}
	low := strings.ToLower(fn.Name)
	return strings.Contains(low, "mode")
}

func predicateAcceptsMode(idx *CodebaseIndex, fn *FuncInfo, modeVal string, depth int) bool {
	if fn == nil || fn.Decl == nil || fn.Decl.Body == nil || depth > 4 {
		return false
	}
	pp := idx.Packages[fn.PkgRelDir]
	found := false
	ast.Inspect(fn.Decl.Body, func(n ast.Node) bool {
		if found || n == nil {
			return false
		}
		if expr, ok := n.(ast.Expr); ok {
			if lit, okL := evalStringConstOrLit(pp, expr); okL && lit == modeVal {
				found = true
				return false
			}
		}
		if ce, ok := n.(*ast.CallExpr); ok {
			sub := resolveCallTarget(idx, pp, ce)
			if sub != nil && sub.Key != fn.Key && isModePredicateFunc(sub) {
				if predicateAcceptsMode(idx, sub, modeVal, depth+1) {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

func isNoOpNilReturn(stmts []ast.Stmt) bool {
	if len(stmts) != 1 {
		return false
	}
	ret, ok := stmts[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) == 0 {
		return false
	}
	id, ok := ret.Results[0].(*ast.Ident)
	return ok && id.Name == "nil"
}

func caseReturnsOrAssignsResult(idx *CodebaseIndex, pp *ParsedPackage, stmts []ast.Stmt) bool {
	hit := false
	for _, st := range stmts {
		ast.Inspect(st, func(n ast.Node) bool {
			if hit || n == nil {
				return false
			}
			if _, isFuncLit := n.(*ast.FuncLit); isFuncLit {
				return false
			}
			switch x := n.(type) {
			case *ast.ReturnStmt:
				hit = true
				return false
			case *ast.AssignStmt:
				for _, rhs := range x.Rhs {
					if ce, ok := rhs.(*ast.CallExpr); ok {
						if callee := resolveCallTarget(idx, pp, ce); callee != nil && isExtractorOrFormatterSig(callee) {
							hit = true
							return false
						}
					}
				}
			}
			return true
		})
	}
	return hit
}

func nodesConstructResultStruct(stmts []ast.Stmt) bool {
	constructed := false
	for _, st := range stmts {
		ast.Inspect(st, func(n ast.Node) bool {
			if constructed || n == nil {
				return false
			}
			if _, isFuncLit := n.(*ast.FuncLit); isFuncLit {
				return false
			}
			cl, ok := n.(*ast.CompositeLit)
			if !ok || cl.Type == nil {
				return true
			}
			tName := exprTypeIdentName(cl.Type)
			if tName == "DeclarativeFormattedDoc" || tName == "DeclarativePostFetchResult" ||
				tName == "PostFetchSiteResult" || tName == "TwinFormattedDoc" {
				constructed = true
				return false
			}
			return true
		})
	}
	return constructed
}

func exprTypeIdentName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.SelectorExpr:
		return t.Sel.Name
	case *ast.StarExpr:
		return exprTypeIdentName(t.X)
	default:
		return ""
	}
}

var wrapperAdapterFuncs = map[string]bool{
	"extract.sanitizePostFetchResultDeclHTML":         true,
	"extract.sanitizePostFetchResultDeclHTMLWithOpts": true,
	"extract.waveCommonFinalizeDoc":                   true,
	"extract.waveCommonFormatJSONBytesMode":           true,
	"extract.waveCommonFormatTextMode":                true,
	"extract.FormatYAMLFrontmatterCard":               true,
	"catalog.postFetchResultToExtract":                true,
	"catalog.twinDocToExtract":                        true,
}

func resolveFuncExprTarget(idx *CodebaseIndex, pp *ParsedPackage, expr ast.Expr) *FuncInfo {
	var ident *ast.Ident
	switch f := expr.(type) {
	case *ast.Ident:
		ident = f
	case *ast.SelectorExpr:
		ident = f.Sel
	}
	if ident == nil || pp == nil || pp.TypesInfo == nil {
		return nil
	}
	if obj, ok := pp.TypesInfo.Uses[ident].(*types.Func); ok {
		return idx.ByTypesFunc[obj]
	}
	return nil
}

func findExtractorCalleeInNodes(idx *CodebaseIndex, pp *ParsedPackage, stmts []ast.Stmt, selfKey string) []*FuncInfo {
	var out []*FuncInfo
	seen := make(map[string]bool)
	for _, st := range stmts {
		ast.Inspect(st, func(n ast.Node) bool {
			if n == nil {
				return false
			}
			if _, isFuncLit := n.(*ast.FuncLit); isFuncLit {
				return false
			}
			ce, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			callee := resolveCallTarget(idx, pp, ce)
			if callee == nil || callee.Key == selfKey {
				return true
			}
			if wrapperAdapterFuncs[callee.Key] {
				for _, arg := range ce.Args {
					if argFn := resolveFuncExprTarget(idx, pp, arg); argFn != nil && argFn.Key != selfKey && isExtractorOrFormatterSig(argFn) && !seen[argFn.Key] {
						seen[argFn.Key] = true
						out = append(out, argFn)
					}
				}
				return true
			}
			if callee.Name == "ExtractHTMLDocumentFull" {
				return true
			}
			if isExtractorOrFormatterSig(callee) && !seen[callee.Key] {
				seen[callee.Key] = true
				out = append(out, callee)
			}
			return true
		})
	}
	return out
}

func isExtractorOrFormatterSig(fn *FuncInfo) bool {
	if fn == nil || fn.TypeObj == nil {
		return false
	}
	if strings.HasPrefix(fn.Name, "Is") || strings.HasPrefix(fn.Name, "is") {
		return false
	}
	if strings.Contains(fn.Name, "Finalize") || strings.Contains(fn.Name, "Sanitize") || strings.Contains(fn.Name, "sanitize") {
		return false
	}
	sig, ok := fn.TypeObj.Type().(*types.Signature)
	if !ok || sig.Results().Len() == 0 {
		return false
	}
	r0 := sig.Results().At(0).Type().String()
	if strings.Contains(r0, "DeclarativePostFetchResult") ||
		strings.Contains(r0, "DeclarativeFormattedDoc") ||
		strings.Contains(r0, "PostFetchSiteResult") ||
		strings.Contains(r0, "TwinFormattedDoc") ||
		strings.Contains(r0, "UniversalSchemaOrgResult") ||
		strings.Contains(r0, "HydratedFrameworkStateResult") ||
		strings.Contains(r0, "CMSAutoTwinFormatted") ||
		strings.Contains(r0, "FormattedPayloadDoc") {
		return true
	}
	// Some Wave2c Run*HTMLMode / Format*JSONMode return (string, bool)
	if sig.Results().Len() == 2 && r0 == "string" && sig.Results().At(1).Type().String() == "bool" {
		if strings.Contains(fn.Name, "Format") || strings.Contains(fn.Name, "Run") || strings.Contains(fn.Name, "Extract") {
			return true
		}
	}
	return false
}

func resolveCallTarget(idx *CodebaseIndex, pp *ParsedPackage, ce *ast.CallExpr) *FuncInfo {
	var ident *ast.Ident
	switch f := ce.Fun.(type) {
	case *ast.Ident:
		ident = f
	case *ast.SelectorExpr:
		ident = f.Sel
	}
	if ident == nil {
		return nil
	}
	if obj, ok := pp.TypesInfo.Uses[ident].(*types.Func); ok {
		return idx.ByTypesFunc[obj]
	}
	return nil
}

func evalStringConstOrLit(pp *ParsedPackage, expr ast.Expr) (string, bool) {
	if pp != nil && pp.TypesInfo != nil {
		if tv, ok := pp.TypesInfo.Types[expr]; ok && tv.Value != nil && tv.Value.Kind() == constant.String {
			return constant.StringVal(tv.Value), true
		}
	}
	return stringLiteralValue(expr)
}

// collectExternalModeRegistrations scans all functions in extract and catalog
// to map externally/lazily registered HTML modes and commerce modes to their target functions.
func collectExternalModeRegistrations(idx *CodebaseIndex) (htmlMap, commMap map[string]externalRegTarget) {
	htmlMap = make(map[string]externalRegTarget)
	commMap = make(map[string]externalRegTarget)

	for _, fn := range idx.SortedFuncs {
		if fn.Decl == nil || fn.Decl.Body == nil || strings.HasPrefix(fn.Name, "RegisterExternal") || strings.HasPrefix(fn.Name, "registerExternal") {
			continue
		}
		pp := idx.Packages[fn.PkgRelDir]

		for _, stmt := range fn.Decl.Body.List {
			switch st := stmt.(type) {
			case *ast.ExprStmt:
				if ce, ok := st.X.(*ast.CallExpr); ok {
					extractDirectRegistrationCall(idx, pp, ce, htmlMap, commMap)
				}
			case *ast.RangeStmt:
				extractLoopRegistration(idx, pp, st, htmlMap, commMap)
			}
		}
	}
	return htmlMap, commMap
}

func extractDirectRegistrationCall(
	idx *CodebaseIndex,
	pp *ParsedPackage,
	ce *ast.CallExpr,
	htmlMap, commMap map[string]externalRegTarget,
) {
	callName := callExprFuncIdentName(ce.Fun)
	isHTML := callName == "registerExternalHTMLModeLazyBuiltin" || callName == "RegisterExternalHTMLModeLazy" || callName == "RegisterExternalHTMLMode"
	isComm := callName == "RegisterExternalCommerceMode"
	if (!isHTML && !isComm) || len(ce.Args) < 2 {
		return
	}
	modeLit, okL := stringLiteralValue(ce.Args[0])
	if !okL || modeLit == "" {
		return
	}
	fl, okF := ce.Args[1].(*ast.FuncLit)
	if !okF || fl.Body == nil {
		return
	}
	callee, passLit := findRegisteredClosureTarget(idx, pp, fl)
	if callee == nil {
		return
	}
	if isHTML {
		htmlMap[modeLit] = externalRegTarget{fn: callee, passLit: passLit}
	} else {
		commMap[modeLit] = externalRegTarget{fn: callee, passLit: passLit}
	}
}

func extractLoopRegistration(
	idx *CodebaseIndex,
	pp *ParsedPackage,
	rs *ast.RangeStmt,
	htmlMap, commMap map[string]externalRegTarget,
) {
	cl, ok := rs.X.(*ast.CompositeLit)
	if !ok {
		return
	}
	type pairItem struct{ mode, id string }
	var items []pairItem
	for _, elt := range cl.Elts {
		if sLit, okS := stringLiteralValue(elt); okS {
			items = append(items, pairItem{mode: sLit})
		} else if subCL, okSub := elt.(*ast.CompositeLit); okSub && len(subCL.Elts) >= 2 {
			mStr, ok1 := stringLiteralValue(subCL.Elts[0])
			idStr, ok2 := stringLiteralValue(subCL.Elts[1])
			if ok1 && ok2 {
				items = append(items, pairItem{mode: mStr, id: idStr})
			}
		}
	}
	if len(items) == 0 {
		return
	}
	ast.Inspect(rs.Body, func(n ast.Node) bool {
		ce, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		callName := callExprFuncIdentName(ce.Fun)
		isHTML := callName == "registerExternalHTMLModeLazyBuiltin" || callName == "RegisterExternalHTMLModeLazy" || callName == "RegisterExternalHTMLMode"
		isComm := callName == "RegisterExternalCommerceMode"
		if (!isHTML && !isComm) || len(ce.Args) < 2 {
			return true
		}
		fl, okF := ce.Args[1].(*ast.FuncLit)
		if !okF || fl.Body == nil {
			return true
		}
		callee, _ := findRegisteredClosureTarget(idx, pp, fl)
		if callee == nil {
			return true
		}
		for _, it := range items {
			if isHTML {
				htmlMap[it.mode] = externalRegTarget{fn: callee, passLit: it.id}
			} else {
				commMap[it.mode] = externalRegTarget{fn: callee, passLit: it.id}
			}
		}
		return false
	})
}

func findRegisteredClosureTarget(idx *CodebaseIndex, pp *ParsedPackage, fl *ast.FuncLit) (*FuncInfo, string) {
	var found *FuncInfo
	var passLit string
	ast.Inspect(fl.Body, func(n ast.Node) bool {
		if found != nil || n == nil {
			return false
		}
		ce, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		callee := resolveCallTarget(idx, pp, ce)
		if callee == nil || wrapperAdapterFuncs[callee.Key] {
			return true
		}
		if isExtractorOrFormatterSig(callee) {
			found = callee
			// Check if last argument is a non-empty string literal (e.g. ExtractWave2bCommerceHTML(..., "vtex")).
			if len(ce.Args) > 0 {
				if lit, okL := stringLiteralValue(ce.Args[len(ce.Args)-1]); okL && lit != "" {
					passLit = lit
				}
			}
			return false
		}
		return true
	})
	return found, passLit
}
