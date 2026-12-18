package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/constant"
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
	JSONSource string      `json:"jsonSource"`
	XML        *rawXMLSpec `json:"xml"`
	Fallback   *rawExtract `json:"fallbackExtract"`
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

// ResolvedTarget is the Go function behind an entry point.
type ResolvedTarget struct {
	Func *FuncInfo
}

type entryUsage struct {
	kind     string
	mode     string
	adapters map[string]*EntryAdapterRef
	routes   int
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
	{Mode: "universal_pdf_text", FuncKey: "extract.ReadPDF"},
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

// ResolveAllEntryPoints parses compiled.json and resolves every Go entry point to its function.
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
			// A route that sets none of extract, dslV2 or uses runs the manifest's shared dslV2.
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
			if r.Uses != "" {
				res.TwinRoutes.GoBacked++
				adapterUsedGo = true
				uKind, uMode := extract.ResolveRouteUsesKindAndMode(r.Uses, false, r.Twin.Kind)
				recordUsage(uKind, uMode, m, routeID)
			} else {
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
			} else {
				res.HTMLRoutes.PureData++
				if hr.Mode == "markdown_clean" && hr.CleanPreset != "" {
					addPureMode("markdown_clean:" + hr.CleanPreset)
				} else {
					addPureMode(hr.Mode)
				}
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
		target, err := resolveGoFormatter(idx, u.kind, u.mode)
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
		ep := &EntryPoint{
			ID:            u.kind + ":" + u.mode,
			Mode:          u.mode,
			Function:      fn.DisplayName,
			Name:          fmt.Sprintf("%s (%s)", u.mode, fn.DisplayName),
			Kind:          u.kind,
			File:          fn.File,
			StartLine:     fn.StartLine,
			EndLine:       fn.EndLine,
			LOC:           fn.LOC,
			ReachableLOC:  fn.LOC,
			DocComment:    fn.DocComment,
			HasDocComment: fn.HasDocComment,
			AdapterCount:  len(adapters),
			RouteCount:    u.routes,
			Adapters:      adapters,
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

// storePageReaderFuncs names the two store page readers of internal/catalog. goPageReader returns wrappers around them,
// because internal/extract cannot import internal/catalog.
var storePageReaderFuncs = map[string]string{
	"bigcommerce_html":      "catalog.ExtractBigCommerceHTML",
	"shopware_magento_html": "catalog.ExtractShopwareOrMagentoHTML",
}

// resolveGoFormatter finds the function that a `uses: legacy/<name>` route runs, from the switch in
// internal/extract/go_formatters.go.
func resolveGoFormatter(idx *CodebaseIndex, kind, name string) (*ResolvedTarget, error) {
	tableKey := "extract.goTwinFormatter"
	if kind == "htmlMode" {
		if key, ok := storePageReaderFuncs[name]; ok {
			if fn := idx.Funcs[key]; fn != nil {
				return &ResolvedTarget{Func: fn}, nil
			}
			return nil, fmt.Errorf("missing %s", key)
		}
		tableKey = "extract.goPageReader"
	}
	table := idx.Funcs[tableKey]
	if table == nil {
		return nil, fmt.Errorf("missing %s", tableKey)
	}
	pp := idx.Packages[table.PkgRelDir]
	var found *FuncInfo
	ast.Inspect(table.Decl.Body, func(n ast.Node) bool {
		cc, ok := n.(*ast.CaseClause)
		if !ok {
			return true
		}
		for _, e := range cc.List {
			if v, isStr := evalStringConstOrLit(pp, e); !isStr || v != name || len(cc.Body) != 1 {
				continue
			}
			if ret, isRet := cc.Body[0].(*ast.ReturnStmt); isRet && len(ret.Results) == 1 {
				found = resolveFuncExprTarget(idx, pp, ret.Results[0])
			}
		}
		return false
	})
	if found == nil {
		return nil, fmt.Errorf("%s has no case for it", tableKey)
	}
	return &ResolvedTarget{Func: found}, nil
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
