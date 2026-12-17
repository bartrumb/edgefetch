package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"

	_ "github.com/bartrumb/edgefetch/v2/internal/catalog"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

var primitiveDescriptions = map[string]string{
	"negative-shell-guard":    "Declarative soft-404, maintenance, auth-wall, generic-title, and error-redirect shell rejection rules",
	"html-select-all":         "Repeating CSS/tag element iteration in htmlRoutes emitting GFM table rows, lists, and structured Records",
	"html-table-kv":           "HTML <table> (<tr>/<th>/<td>) and <dl> (<dt>/<dd>) key-value specification and data-grid extraction",
	"hydration-balanced-json": "Inline <script> hydration state (__NEXT_DATA__, __NUXT__, window.*={...}) & balanced JSON extraction with DOM/JSON-LD fallback",
	"multi-shape-dispatch":    "Conditional branching across multiple payload schemas on one route (e.g. detail object vs search-results array or multi-vendor pack)",
	"string-split-join":       "Delimited string splitting, regex capture extraction, and non-empty tuple joining (e.g. city/state/zip, breadcrumbs)",
	"lookup-switch":           "Multi-way enum/status-code lookup map and conditional value formatting beyond binary bool_map",
	"currency-format":         "Multi-currency symbol/ISO-4217 parsing, minor-unit/cents scaling, and price-range formatting",
	"date-format":             "Multi-layout date/timestamp parsing and ISO-8601 normalization (RFC1123, M/D/YYYY, compact YYYYMMDD, epoch)",
	"number-format":           "Numeric rounding, comma grouping, percentages, ratios, and decimal precision formatting",
	"array-filter":            "Predicate filtering on array items (numeric bounds, multi-field boolean conditions, substring/prefix match)",
	"array-dedupe-merge":      "Deduplicating and merging items across multiple candidate arrays or normalized ID/URL keys",
	"array-sort":              "Multi-key numeric, date, boolean, or priority-rank sorting of array rows prior to truncation",
	"array-group-by":          "Grouping flat array records by category/section/status key into bucketed headings or summary counts",
	"kv-object-table":         "Iterating dynamic keys of a JSON map/object into sorted key-value GFM rows or sections",
	"nested-sections":         "Multi-level nested array-of-arrays section and subsection rendering (## / ### with per-group tables or bullets)",
	"slug-case-format":        "URL path slug humanization, title-casing, and fallback title derivation from request URL/host",
	"parse-json-in-string":    "Secondary JSON decoding of stringified JSON fields, anti-XSSI prefixed responses, JSONP, or HTML data-* attributes",
	"unit-bytes-duration":     "Physical and computing unit formatting (durations, distances, weights, ETRTO/ISO dimensions, byte sizes)",
	"csv-tsv-table":           "Bounded streaming CSV/TSV/pipe/RDB delimited text parsing with header projection into GFM tables and Records",
	"xml-feed-namespaces":     "Namespace-aware XML/Atom/RSS/SPL/KML nested element and attribute extraction beyond flat items_table",
}

// Primary primitive specificity priority: picks the most informative structural gap as `needs-primitive:<primary>`
// while keeping ALL required primitives in `missingPrimitives`.
var primaryPrimitivePriority = []string{
	"parse-json-in-string",
	"csv-tsv-table",
	"xml-feed-namespaces",
	"hydration-balanced-json",
	"html-table-kv",
	"html-select-all",
	"multi-shape-dispatch",
	"kv-object-table",
	"nested-sections",
	"array-group-by",
	"array-dedupe-merge",
	"array-sort",
	"array-filter",
	"currency-format",
	"unit-bytes-duration",
	"date-format",
	"number-format",
	"lookup-switch",
	"string-split-join",
	"slug-case-format",
	"negative-shell-guard",
}

var sharedInfraFiles = map[string]bool{
	"internal/extract/sanitize.go":           true,
	"internal/extract/sanitize_slice.go":     true,
	"internal/extract/prompt_injection.go":   true,
	"internal/extract/html_doc_extract.go":   true,
	"internal/extract/html_dom.go":           true,
	"internal/extract/schema_org.go":         true,
	"internal/extract/hydration.go":          true,
	"internal/extract/json_fast_scan.go":     true,
	"internal/extract/lazy_regexp.go":        true,
	"internal/extract/psl.go":                true,
	"internal/extract/policy.go":             true,
	"internal/extract/extract.go":            true,
	"internal/extract/list_records.go":       true,
	"internal/extract/list_records_build.go": true,
	"internal/extract/yaml_subset.go":        true,
	"internal/catalog/lazy_regexp.go":        true,
	"internal/catalog/types.go":              true,
}

var knownSchemaOrgTypes = []string{
	"Product", "AggregateOffer", "Offer", "ProductGroup",
	"Article", "NewsArticle", "BlogPosting", "TechArticle", "ScholarlyArticle", "Report",
	"JobPosting", "Event", "Course", "CourseInstance", "Dataset", "DataCatalog",
	"Recipe", "FAQPage", "QAPage", "HowTo", "DiscussionForumPosting",
	"LocalBusiness", "Restaurant", "FoodEstablishment", "AutoDealer", "Store", "Place",
	"Vehicle", "Car", "SoftwareApplication", "MobileApplication", "WebApplication",
	"VideoObject", "AudioObject", "PodcastEpisode", "PodcastSeries",
	"MusicAlbum", "MusicRecording", "MusicGroup", "MusicRelease",
	"Book", "Movie", "TVSeries", "VisualArtwork",
	"Organization", "Corporation", "EducationalOrganization", "GovernmentOrganization", "Person",
	"GovernmentService", "Legislation", "MedicalCondition", "Drug", "MedicalWebPage",
	"RealEstateListing", "ApartmentComplex", "SingleFamilyResidence", "Accommodation",
	"ItemList", "BreadcrumbList", "Review", "AggregateRating", "WebPage", "SearchResultsPage",
}

var knownHydrationMarkers = []string{
	"__NEXT_DATA__", "__next_f", "__NUXT__", "__INITIAL_STATE__", "__PRELOADED_STATE__",
	"__APOLLO_STATE__", "__BOOTSTRAP_STATE__", "__REMIX_CONTEXT", "data-page",
	"Fusion.globalContent", "window._preloads", "Shopify.shop", "BCData", "data-tralbum",
	"ytInitialPlayerResponse", "ytInitialData", "application/ld+json", "window.__",
}

// AnalyzeAllEntryPoints enriches every resolved EntryPoint with call-graph, reachable LOC,
// AST inputs/outputs, live fixture verification, AST hash, and expressibility classification.
func AnalyzeAllEntryPoints(idx *CodebaseIndex, res *ManifestResolutionResult) (fixtureFileCount, verifiedCases int, err error) {
	entryFuncKeys := make(map[string]bool, len(res.EntryPoints))
	for _, ep := range res.EntryPoints {
		if t := res.Targets[ep.ID]; t != nil && t.Func != nil && !t.InlineInSwitch {
			entryFuncKeys[t.Func.Key] = true
		}
	}

	// Count how many entry points reach each helper in the same file within depth 4.
	helperEntryReachCount := make(map[string]int)
	perEntryReachable := make(map[string][]string)

	for _, ep := range res.EntryPoints {
		t := res.Targets[ep.ID]
		if t == nil || t.Func == nil {
			continue
		}
		direct := collectDirectCallsFromTarget(idx, t)
		callsDepth3 := expandCallsUpToDepth(idx, direct, 3, t.Func.Key)
		dispCalls := make([]string, 0, len(callsDepth3))
		for _, ck := range callsDepth3 {
			if fn := idx.Funcs[ck]; fn != nil {
				dispCalls = append(dispCalls, fn.DisplayName)
			}
		}
		sort.Strings(dispCalls)
		ep.Calls = dedupeSortedStrings(dispCalls)

		sameFileReach := expandSameFileHelpers(idx, direct, t.Func.File, t.Func.Key, entryFuncKeys, 4)
		perEntryReachable[ep.ID] = sameFileReach
		for _, hk := range sameFileReach {
			helperEntryReachCount[hk]++
		}
	}

	// Assign exclusive/mode-specific helpers (used by <= 2 entry points and not a wave guard/clean helper).
	for _, ep := range res.EntryPoints {
		t := res.Targets[ep.ID]
		if t == nil || t.Func == nil {
			continue
		}
		reach := perEntryReachable[ep.ID]
		reachLOC := ep.LOC
		var modeHelpers []string
		for _, hk := range reach {
			hfn := idx.Funcs[hk]
			if hfn == nil || sharedInfraFiles[hfn.File] {
				continue
			}
			if classifyWaveGuardFuncRole(hfn) != "" {
				continue
			}
			if helperEntryReachCount[hk] <= 2 {
				reachLOC += hfn.LOC
				modeHelpers = append(modeHelpers, hfn.DisplayName)
			}
		}
		sort.Strings(modeHelpers)
		ep.ModeHelpers = modeHelpers
		ep.ReachableLOC = reachLOC
	}

	// Run static AST inspection for inputsRead, outputShape, and AST hash.
	for _, ep := range res.EntryPoints {
		t := res.Targets[ep.ID]
		if t == nil || t.Func == nil {
			continue
		}
		nodes, pkgs, varRefs := gatherEntryASTScope(idx, ep, t, perEntryReachable[ep.ID], helperEntryReachCount)
		ep.InputsRead = extractInputsReadFromAST(idx, nodes, pkgs, varRefs)
		ep.OutputShape = extractStaticOutputShape(ep, nodes, pkgs)

		hashNode := ast.Node(t.Func.Decl.Body)
		if t.InlineInSwitch && t.InlineNode != nil {
			hashNode = t.InlineNode
		}
		ep.ASTNormalizedHash = normalizeFuncASTHash(idx, hashNode, false)
	}

	// Load and execute all recorded adapter fixtures in hub/test/fixtures/adapters/*.json!
	fixtureFileCount, verifiedCases, err = verifyAndAttachFixtures(idx.RepoRoot, res)
	if err != nil {
		return 0, 0, err
	}

	// Classify expressibility + missingPrimitives + behavioralSignature for every entry point.
	for _, ep := range res.EntryPoints {
		t := res.Targets[ep.ID]
		nodes, pkgs, varRefs := gatherEntryASTScope(idx, ep, t, perEntryReachable[ep.ID], helperEntryReachCount)
		ep.Expressibility, ep.MissingPrimitives = classifyEntryExpressibility(idx, ep, t, nodes, pkgs, varRefs)
		ep.MigrationStatus, ep.UncoveredPrimitives = classifyMigrationStatus(ep.Expressibility, ep.MissingPrimitives, detectDSLV2Gaps(ep, nodes, pkgs))
		ep.BehavioralSig = computeBehavioralSignature(ep)
	}

	return fixtureFileCount, verifiedCases, nil
}

func collectDirectCallsFromTarget(idx *CodebaseIndex, t *ResolvedTarget) []string {
	if t == nil || t.Func == nil {
		return nil
	}
	if !t.InlineInSwitch || t.InlineNode == nil {
		return t.Func.DirectCalls
	}
	pp := idx.Packages[t.Func.PkgRelDir]
	calls := make(map[string]bool)
	ast.Inspect(t.InlineNode, func(n ast.Node) bool {
		if ident, ok := n.(*ast.Ident); ok {
			if fnObj, okF := pp.TypesInfo.Uses[ident].(*types.Func); okF {
				if target, exists := idx.ByTypesFunc[fnObj]; exists && target.Key != t.Func.Key {
					calls[target.Key] = true
				}
			}
		}
		return true
	})
	return sortedBoolMapKeys(calls)
}

func expandCallsUpToDepth(idx *CodebaseIndex, seeds []string, maxDepth int, selfKey string) []string {
	visited := make(map[string]int)
	type qItem struct {
		key   string
		depth int
	}
	var queue []qItem
	for _, s := range seeds {
		if s != selfKey {
			visited[s] = 1
			queue = append(queue, qItem{key: s, depth: 1})
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.depth >= maxDepth {
			continue
		}
		fn := idx.Funcs[cur.key]
		if fn == nil {
			continue
		}
		for _, nxt := range fn.DirectCalls {
			if nxt == selfKey {
				continue
			}
			if prevD, seen := visited[nxt]; !seen || cur.depth+1 < prevD {
				visited[nxt] = cur.depth + 1
				queue = append(queue, qItem{key: nxt, depth: cur.depth + 1})
			}
		}
	}
	out := make([]string, 0, len(visited))
	for k := range visited {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func expandSameFileHelpers(
	idx *CodebaseIndex,
	seeds []string,
	file string,
	selfKey string,
	entryFuncKeys map[string]bool,
	maxDepth int,
) []string {
	visited := make(map[string]bool)
	type qItem struct {
		key   string
		depth int
	}
	var queue []qItem
	for _, s := range seeds {
		fn := idx.Funcs[s]
		if fn != nil && fn.File == file && s != selfKey && !entryFuncKeys[s] {
			visited[s] = true
			queue = append(queue, qItem{key: s, depth: 1})
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.depth >= maxDepth {
			continue
		}
		fn := idx.Funcs[cur.key]
		if fn == nil {
			continue
		}
		for _, nxt := range fn.DirectCalls {
			nfn := idx.Funcs[nxt]
			if nfn != nil && nfn.File == file && nxt != selfKey && !entryFuncKeys[nxt] && !visited[nxt] {
				visited[nxt] = true
				queue = append(queue, qItem{key: nxt, depth: cur.depth + 1})
			}
		}
	}
	return sortedBoolMapKeys(visited)
}

func gatherEntryASTScope(
	idx *CodebaseIndex,
	ep *EntryPoint,
	t *ResolvedTarget,
	sameFileReach []string,
	helperEntryReachCount map[string]int,
) ([]ast.Node, []*ParsedPackage, []string) {
	if t == nil || t.Func == nil {
		return nil, nil, nil
	}
	var nodes []ast.Node
	var pkgs []*ParsedPackage
	varSet := make(map[string]bool)

	mainPP := idx.Packages[t.Func.PkgRelDir]
	if t.InlineInSwitch && t.InlineNode != nil {
		nodes = append(nodes, t.InlineNode)
		pkgs = append(pkgs, mainPP)
	} else if t.Func.Decl != nil && t.Func.Decl.Body != nil {
		nodes = append(nodes, t.Func.Decl.Body)
		pkgs = append(pkgs, mainPP)
		for _, vr := range t.Func.VarRefs {
			varSet[vr] = true
		}
	}

	// Include mode-specific helpers (<= 4 callers) in AST inspection scope.
	for _, hk := range sameFileReach {
		if helperEntryReachCount[hk] > 4 {
			continue
		}
		hfn := idx.Funcs[hk]
		if hfn == nil || hfn.Decl == nil || hfn.Decl.Body == nil || classifyWaveGuardFuncRole(hfn) != "" {
			continue
		}
		nodes = append(nodes, hfn.Decl.Body)
		pkgs = append(pkgs, idx.Packages[hfn.PkgRelDir])
		for _, vr := range hfn.VarRefs {
			varSet[vr] = true
		}
	}
	_ = ep
	return nodes, pkgs, sortedBoolMapKeys(varSet)
}

func extractInputsReadFromAST(idx *CodebaseIndex, nodes []ast.Node, pkgs []*ParsedPackage, varRefs []string) InputsRead {
	jsonKeys := make(map[string]bool)
	cssTags := make(map[string]bool)
	ldTypes := make(map[string]bool)
	hydMarkers := make(map[string]bool)

	checkSchemaAndHydration := func(s string) {
		low := strings.ToLower(s)
		for _, hm := range knownHydrationMarkers {
			if strings.Contains(low, strings.ToLower(hm)) {
				hydMarkers[hm] = true
			}
		}
		for _, st := range knownSchemaOrgTypes {
			if s == st || strings.EqualFold(s, st) || strings.Contains(s, `"`+st+`"`) || strings.HasSuffix(s, "/"+st) {
				ldTypes[st] = true
			}
		}
	}

	for _, vr := range varRefs {
		if vi := idx.Vars[vr]; vi != nil && vi.RegexPat != "" {
			checkSchemaAndHydration(vi.RegexPat)
		}
	}

	for nIdx, root := range nodes {
		pp := pkgs[nIdx]
		ast.Inspect(root, func(n ast.Node) bool {
			if n == nil {
				return false
			}
			switch x := n.(type) {
			case *ast.IndexExpr:
				if lit, ok := evalStringConstOrLit(pp, x.Index); ok {
					recordPlausibleJSONorAttrKey(lit, jsonKeys, cssTags, ldTypes)
				}
			case *ast.CallExpr:
				fnName := callExprFuncIdentName(x.Fun)
				lowFn := strings.ToLower(fnName)
				for _, arg := range x.Args {
					lit, ok := evalStringConstOrLit(pp, arg)
					if !ok || lit == "" {
						continue
					}
					checkSchemaAndHydration(lit)
					switch {
					case strings.Contains(lowFn, "dotpath") || strings.Contains(lowFn, "json") ||
						strings.HasSuffix(lowFn, "str") || strings.HasSuffix(lowFn, "arr") ||
						strings.HasSuffix(lowFn, "map") || strings.HasSuffix(lowFn, "num") ||
						strings.HasSuffix(lowFn, "float") || strings.HasSuffix(lowFn, "int") ||
						strings.HasSuffix(lowFn, "bool") || strings.HasSuffix(lowFn, "obj") ||
						strings.HasSuffix(lowFn, "scalar") || strings.HasSuffix(lowFn, "prop") ||
						strings.Contains(lowFn, "firststr") || strings.Contains(lowFn, "pick"):
						if isPlausibleJSONKeyOrPath(lit) {
							jsonKeys[lit] = true
						}
					case fnName == "First" || fnName == "All" || fnName == "Text" || fnName == "Attr" ||
						fnName == "AttrOrEmpty" || strings.Contains(lowFn, "opentag") ||
						strings.Contains(lowFn, "closetag") || strings.Contains(lowFn, "element") ||
						strings.Contains(lowFn, "hasclass") || strings.Contains(lowFn, "attr") ||
						strings.Contains(lowFn, "meta") || strings.Contains(lowFn, "selector"):
						if isPlausibleSelectorOrTag(lit) {
							cssTags[lit] = true
						}
					case strings.Contains(lowFn, "index") || strings.Contains(lowFn, "contains") || strings.Contains(lowFn, "hasprefix"):
						if strings.HasPrefix(lit, "<") && len(lit) <= 32 && !strings.Contains(lit, "\n") {
							cssTags[lit] = true
						}
					}
				}
			default:
				if expr, isE := n.(ast.Expr); isE {
					if lit, ok := evalStringConstOrLit(pp, expr); ok && len(lit) > 0 && len(lit) <= 160 {
						checkSchemaAndHydration(lit)
					}
				}
			}
			return true
		})
	}

	return InputsRead{
		JSONPathsOrKeys:    capSlice(sortedBoolMapKeys(jsonKeys), 40),
		CSSSelectorsOrTags: capSlice(sortedBoolMapKeys(cssTags), 40),
		JSONLdTypes:        sortedBoolMapKeys(ldTypes),
		HydrationMarkers:   sortedBoolMapKeys(hydMarkers),
	}
}

func recordPlausibleJSONorAttrKey(lit string, jsonKeys, cssTags, ldTypes map[string]bool) {
	if lit == "@type" || lit == "@graph" {
		jsonKeys[lit] = true
		return
	}
	for _, st := range knownSchemaOrgTypes {
		if lit == st {
			ldTypes[st] = true
		}
	}
	if isPlausibleJSONKeyOrPath(lit) {
		jsonKeys[lit] = true
	} else if isPlausibleSelectorOrTag(lit) {
		cssTags[lit] = true
	}
}

func isPlausibleJSONKeyOrPath(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "<") || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "| ") || strings.HasPrefix(s, "- ") {
		return false
	}
	if strings.ContainsAny(s, " \t\r\n|<>(){}[]!=") {
		return false
	}
	// Require at least one ASCII letter.
	hasAlpha := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			hasAlpha = true
			break
		}
	}
	return hasAlpha
}

func isPlausibleSelectorOrTag(s string) bool {
	if len(s) == 0 || len(s) > 80 || strings.ContainsAny(s, "\r\n|") {
		return false
	}
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		return false
	}
	return true
}

func capSlice(in []string, maxLen int) []string {
	if len(in) == 0 {
		return []string{}
	}
	if len(in) > maxLen {
		return in[:maxLen]
	}
	return in
}

func extractStaticOutputShape(ep *EntryPoint, nodes []ast.Node, pkgs []*ParsedPackage) OutputShape {
	var out OutputShape
	switch ep.Kind {
	case "htmlMode":
		out.InputKind = "html"
	case "jsonMode":
		out.InputKind = "json"
	case "commerceMode":
		if strings.Contains(ep.Mode, "sitemap") {
			out.InputKind = "xml"
		} else {
			out.InputKind = "json"
		}
	case "textMode":
		switch {
		case strings.Contains(ep.Mode, "csv") || strings.Contains(ep.Mode, "tsv") || strings.Contains(ep.Mode, "rdb"):
			out.InputKind = "csv"
		case strings.Contains(ep.Mode, "xml") || strings.Contains(ep.Mode, "rss") || strings.Contains(ep.Mode, "kml"):
			out.InputKind = "xml"
		case strings.Contains(ep.Mode, "json") || strings.Contains(ep.Mode, "stix"):
			out.InputKind = "json"
		case ep.Mode == "icimsPortal" || ep.Mode == "html_document":
			out.InputKind = "html"
		default:
			out.InputKind = "text"
		}
	case "universalEngine":
		switch {
		case strings.Contains(ep.Mode, "xml"):
			out.InputKind = "xml"
		case strings.Contains(ep.Mode, "csv"):
			out.InputKind = "csv"
		case strings.Contains(ep.Mode, "pdf"):
			out.InputKind = "pdf"
		case strings.Contains(ep.Mode, "json") || strings.Contains(ep.Mode, "twin") || strings.Contains(ep.Mode, "props") || strings.Contains(ep.Mode, "openapi") || strings.Contains(ep.Mode, "jupyter"):
			out.InputKind = "json"
		case strings.Contains(ep.Mode, "html") || strings.Contains(ep.Mode, "hydration") || strings.Contains(ep.Mode, "flight") || strings.Contains(ep.Mode, "microdata") || strings.Contains(ep.Mode, "companion"):
			out.InputKind = "html"
		default:
			out.InputKind = "text"
		}
	}

	if ep.NoOpCompanionStub {
		return out
	}

	for nIdx, root := range nodes {
		pp := pkgs[nIdx]
		ast.Inspect(root, func(n ast.Node) bool {
			if n == nil {
				return false
			}
			switch x := n.(type) {
			case *ast.KeyValueExpr:
				if id, ok := x.Key.(*ast.Ident); ok {
					switch id.Name {
					case "Title":
						out.HasTitle = true
					case "Description", "Author", "PublishedTime", "ModifiedTime":
						if !isEmptyExpr(x.Value) {
							out.HasMetadataFields = true
						}
					case "Links":
						if !isEmptyExpr(x.Value) {
							out.HasLinks = true
						}
					case "Records":
						if !isEmptyExpr(x.Value) {
							out.HasStructuredRecords = true
						}
					}
				}
			case *ast.SelectorExpr:
				switch x.Sel.Name {
				case "Title":
					out.HasTitle = true
				case "Description", "Author", "PublishedTime":
					out.HasMetadataFields = true
				case "Links":
					out.HasLinks = true
				case "Records":
					out.HasStructuredRecords = true
				}
			case *ast.CallExpr:
				fnName := callExprFuncIdentName(x.Fun)
				low := strings.ToLower(fnName)
				if strings.Contains(low, "gfmtable") || strings.Contains(low, "buildtable") || strings.Contains(low, "rendertable") || strings.Contains(low, "mdtable") {
					out.HasTable = true
				}
			default:
				if expr, isE := n.(ast.Expr); isE {
					if lit, ok := evalStringConstOrLit(pp, expr); ok {
						if strings.HasPrefix(lit, "# ") || strings.Contains(lit, "\n# ") {
							out.HasTitle = true
						}
						if strings.Contains(lit, "- **") || strings.HasPrefix(lit, "- ") || strings.Contains(lit, "\n- ") {
							out.HasBullets = true
						}
						if strings.Contains(lit, "| --- |") || strings.Contains(lit, "|---|") || (strings.HasPrefix(lit, "| ") && strings.HasSuffix(lit, " |")) {
							out.HasTable = true
						}
						if strings.HasPrefix(lit, "## ") || strings.Contains(lit, "\n## ") || strings.HasPrefix(lit, "### ") || strings.Contains(lit, "\n### ") {
							out.HasSections = true
						}
					}
				}
			}
			return true
		})
	}
	return out
}

func isEmptyExpr(e ast.Expr) bool {
	if id, ok := e.(*ast.Ident); ok && id.Name == "nil" {
		return true
	}
	if bl, ok := e.(*ast.BasicLit); ok && (bl.Value == `""` || bl.Value == "``") {
		return true
	}
	return false
}

// rawFixtureFile models hub/test/fixtures/adapters/<id>.json.
type rawFixtureFile struct {
	AdapterID          string `json:"adapterId"`
	Mode               string `json:"mode"`
	InputURL           string `json:"inputUrl"`
	MockPayload        string `json:"mockPayload"`
	AllowPageKeyTwins  *bool  `json:"allowPageKeyTwins"`
	APIURL             string `json:"apiUrl"`
	MockAPIPayload     string `json:"mockApiPayload"`
	SamsURL            string `json:"samsUrl"`
	MockSamsHTML       string `json:"mockSamsHtml"`
	JotformURL         string `json:"jotformUrl"`
	MockJotformHTML    string `json:"mockJotformHtml"`
	SlideshareURL      string `json:"slideshareUrl"`
	MockSlideshareHTML string `json:"mockSlideshareHtml"`
	MockJSONLdHTML     string `json:"mockJsonLdHtml"`
}

type fixtureExecCase struct {
	caseIndex int
	caseName  string
	mode      string // "twin" | "html"
	url       string
	payload   string
}

type discoveredFixture struct {
	relFile         string
	absFile         string
	folderAdapterID string
}

func discoverAdapterFixtures(repoRoot string) ([]discoveredFixture, error) {
	var out []discoveredFixture

	// 1. Co-located layout: internal/extract/adapters/<category>/<id>/fixtures/*.json
	adaptersRoot := filepath.Join(repoRoot, "internal", "extract", "adapters")
	if catEntries, err := os.ReadDir(adaptersRoot); err == nil {
		var cats []string
		for _, ce := range catEntries {
			if ce.IsDir() && ce.Name() != "all" {
				cats = append(cats, ce.Name())
			}
		}
		sort.Strings(cats)
		for _, cat := range cats {
			idEntries, err := os.ReadDir(filepath.Join(adaptersRoot, cat))
			if err != nil {
				continue
			}
			var ids []string
			for _, ie := range idEntries {
				if ie.IsDir() {
					ids = append(ids, ie.Name())
				}
			}
			sort.Strings(ids)
			for _, id := range ids {
				fxDir := filepath.Join(adaptersRoot, cat, id, "fixtures")
				fxEntries, err := os.ReadDir(fxDir)
				if err != nil {
					continue
				}
				var fxNames []string
				for _, fe := range fxEntries {
					if !fe.IsDir() && strings.HasSuffix(fe.Name(), ".json") {
						fxNames = append(fxNames, fe.Name())
					}
				}
				sort.Strings(fxNames)
				for _, fn := range fxNames {
					out = append(out, discoveredFixture{
						relFile:         fmt.Sprintf("internal/extract/adapters/%s/%s/fixtures/%s", cat, id, fn),
						absFile:         filepath.Join(fxDir, fn),
						folderAdapterID: id,
					})
				}
			}
		}
	}

	// 2. Legacy layout: hub/test/fixtures/adapters/*.json
	fixDir := filepath.Join(repoRoot, "hub", "test", "fixtures", "adapters")
	if entries, err := os.ReadDir(fixDir); err == nil {
		var names []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		for _, nm := range names {
			out = append(out, discoveredFixture{
				relFile: "hub/test/fixtures/adapters/" + nm,
				absFile: filepath.Join(fixDir, nm),
			})
		}
	} else if len(out) == 0 {
		return nil, fmt.Errorf("read fixtures dir: %w", err)
	}

	return out, nil
}

func verifyAndAttachFixtures(repoRoot string, res *ManifestResolutionResult) (int, int, error) {
	discovered, err := discoverAdapterFixtures(repoRoot)
	if err != nil {
		return 0, 0, err
	}

	epByID := make(map[string]*EntryPoint, len(res.EntryPoints))
	for _, ep := range res.EntryPoints {
		epByID[ep.ID] = ep
	}
	rawManifestByID := make(map[string]rawManifest, len(res.Manifests))
	for _, m := range res.Manifests {
		rawManifestByID[m.ID] = m
	}

	verifiedCases := 0
	for _, df := range discovered {
		relFile := df.relFile
		rawBytes, err := os.ReadFile(df.absFile)
		if err != nil {
			return 0, 0, err
		}
		var ff rawFixtureFile
		if err := json.Unmarshal(rawBytes, &ff); err != nil {
			return 0, 0, fmt.Errorf("parse fixture %s: %w", relFile, err)
		}

		var cases []fixtureExecCase
		if ff.InputURL != "" && ff.MockPayload != "" {
			cases = append(cases, fixtureExecCase{
				caseIndex: 0,
				caseName:  "primary",
				mode:      ff.Mode,
				url:       ff.InputURL,
				payload:   ff.MockPayload,
			})
		}
		if ff.APIURL != "" && ff.MockAPIPayload != "" {
			cases = append(cases, fixtureExecCase{
				caseIndex: len(cases),
				caseName:  "apiUrl",
				mode:      "twin",
				url:       ff.APIURL,
				payload:   ff.MockAPIPayload,
			})
		}
		if ff.SamsURL != "" && ff.MockSamsHTML != "" {
			cases = append(cases, fixtureExecCase{
				caseIndex: len(cases),
				caseName:  "samsUrl",
				mode:      "html",
				url:       ff.SamsURL,
				payload:   ff.MockSamsHTML,
			})
		}
		if ff.JotformURL != "" && ff.MockJotformHTML != "" {
			cases = append(cases, fixtureExecCase{
				caseIndex: len(cases),
				caseName:  "jotformUrl",
				mode:      "html",
				url:       ff.JotformURL,
				payload:   ff.MockJotformHTML,
			})
		}
		if ff.SlideshareURL != "" && ff.MockSlideshareHTML != "" {
			cases = append(cases, fixtureExecCase{
				caseIndex: len(cases),
				caseName:  "slideshareUrl",
				mode:      "html",
				url:       ff.SlideshareURL,
				payload:   ff.MockSlideshareHTML,
			})
		}
		if ff.InputURL != "" && ff.MockJSONLdHTML != "" {
			cases = append(cases, fixtureExecCase{
				caseIndex: len(cases),
				caseName:  "jsonLdHtml",
				mode:      "html",
				url:       ff.InputURL,
				payload:   ff.MockJSONLdHTML,
			})
		}

		bm := extract.LookupBuiltInManifest(ff.AdapterID)
		rm, hasRM := rawManifestByID[ff.AdapterID]
		if (bm == nil || !hasRM) && df.folderAdapterID != "" {
			bm = extract.LookupBuiltInManifest(df.folderAdapterID)
			rm, hasRM = rawManifestByID[df.folderAdapterID]
		}
		if bm == nil || !hasRM {
			continue
		}

		for _, c := range cases {
			if c.mode == "twin" {
				opts := extract.DeclarativeResolveOptions{AllowPageKeyTwins: ff.AllowPageKeyTwins}
				doc, ok := extract.FormatTwinOnValidatedManifestWithOptions(bm, c.url, c.payload, c.url, opts)
				epID := findMatchingTwinEntryPointID(bm, rm, c.url)
				if ep := epByID[epID]; ep != nil {
					ep.Fixtures = append(ep.Fixtures, FixtureRef{
						File:      relFile,
						AdapterID: ff.AdapterID,
						CaseIndex: c.caseIndex,
						CaseName:  c.caseName,
						Mode:      "twin",
						URL:       c.url,
					})
					if ok && doc != nil {
						verifiedCases++
						mergeFormattedDocShape(&ep.OutputShape, doc)
					}
				} else if ok && doc != nil {
					verifiedCases++
				}
			} else if c.mode == "html" {
				out, ok := extract.ExtractHTMLOnValidatedManifest(bm, c.payload, c.url, "", nil)
				epID := findMatchingHTMLEntryPointID(bm, rm, c.url)
				if ep := epByID[epID]; ep != nil {
					ep.Fixtures = append(ep.Fixtures, FixtureRef{
						File:      relFile,
						AdapterID: ff.AdapterID,
						CaseIndex: c.caseIndex,
						CaseName:  c.caseName,
						Mode:      "html",
						URL:       c.url,
					})
					if ok && out != nil {
						verifiedCases++
						mergePostFetchShape(&ep.OutputShape, out)
					}
				} else if ok && out != nil {
					verifiedCases++
				}
			}
		}
	}

	for _, ep := range res.EntryPoints {
		if ep.Fixtures == nil {
			ep.Fixtures = []FixtureRef{}
		}
		sort.Slice(ep.Fixtures, func(i, j int) bool {
			if ep.Fixtures[i].File != ep.Fixtures[j].File {
				return ep.Fixtures[i].File < ep.Fixtures[j].File
			}
			return ep.Fixtures[i].CaseIndex < ep.Fixtures[j].CaseIndex
		})
	}

	return len(discovered), verifiedCases, nil
}

func findMatchingTwinEntryPointID(bm *extract.DeclarativeAdapterManifest, rm rawManifest, rawURL string) string {
	for idx, r := range bm.Routes {
		if _, ok := extract.MatchDeclarativeRouteURL(r.Match, rawURL); ok {
			if r.Uses != "" {
				uKind, uMode := extract.ResolveRouteUsesKindAndMode(r.Uses, false, r.Twin.Kind)
				return uKind + ":" + uMode
			}
			var re rawExtract
			if len(rm.Routes) == 0 && rm.Extract != nil {
				re = *rm.Extract
			} else if idx < len(rm.Routes) {
				re = rm.Routes[idx].Extract
			}
			switch {
			case re.CommerceMode != "":
				return "commerceMode:" + re.CommerceMode
			case re.JSONMode != "":
				return "jsonMode:" + re.JSONMode
			case re.TextMode != "":
				return "textMode:" + re.TextMode
			case re.IcimsPortal:
				return "textMode:icimsPortal"
			default:
				return ""
			}
		}
	}
	return ""
}

func findMatchingHTMLEntryPointID(bm *extract.DeclarativeAdapterManifest, rm rawManifest, rawURL string) string {
	for idx, hr := range bm.HTMLRoutes {
		if _, ok := extract.MatchDeclarativeRouteURL(hr.Match, rawURL); ok {
			if hr.Uses != "" {
				uKind, uMode := extract.ResolveRouteUsesKindAndMode(hr.Uses, true, "")
				return uKind + ":" + uMode
			}
			if idx < len(rm.HTMLRoutes) {
				m := rm.HTMLRoutes[idx].Mode
				if !pureHTMLModes[m] {
					return "htmlMode:" + m
				}
			}
		}
	}
	return ""
}

func mergeFormattedDocShape(shape *OutputShape, doc *extract.DeclarativeFormattedDoc) {
	shape.FixtureVerified = true
	if strings.TrimSpace(doc.Title) != "" {
		shape.HasTitle = true
	}
	if doc.Description != "" || doc.Author != "" || doc.PublishedTime != "" {
		shape.HasMetadataFields = true
	}
	if len(doc.Links) > 0 {
		shape.HasLinks = true
	}
	if len(doc.Records) > 0 {
		shape.HasStructuredRecords = true
	}
	mergeMarkdownStructuralSignals(shape, doc.Markdown)
}

func mergePostFetchShape(shape *OutputShape, res *extract.DeclarativePostFetchResult) {
	shape.FixtureVerified = true
	if strings.TrimSpace(res.Title) != "" {
		shape.HasTitle = true
	}
	if res.Description != "" || res.Author != "" || res.PublishedTime != "" {
		shape.HasMetadataFields = true
	}
	if len(res.Links) > 0 {
		shape.HasLinks = true
	}
	if len(res.Records) > 0 {
		shape.HasStructuredRecords = true
	}
	mergeMarkdownStructuralSignals(shape, res.Markdown)
}

func mergeMarkdownStructuralSignals(shape *OutputShape, md string) {
	if strings.HasPrefix(md, "# ") || strings.Contains(md, "\n# ") {
		shape.HasTitle = true
	}
	if strings.HasPrefix(md, "- ") || strings.Contains(md, "\n- ") {
		shape.HasBullets = true
	}
	if strings.Contains(md, "| --- |") || strings.Contains(md, "|---|") {
		shape.HasTable = true
	}
	if strings.HasPrefix(md, "## ") || strings.Contains(md, "\n## ") || strings.HasPrefix(md, "### ") || strings.Contains(md, "\n### ") {
		shape.HasSections = true
	}
}

func dedupeSortedStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if len(out) == 0 || out[len(out)-1] != s {
			out = append(out, s)
		}
	}
	return out
}
