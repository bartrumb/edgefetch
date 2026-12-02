package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/token"
	"regexp"
	"sort"
	"strings"
)

var reWaveIdentPrefix = regexp.MustCompile(`^(?:wave[23][a-dA-Z0-9]*|Wave[23][a-dA-Z0-9]*|reWave[23][a-dA-Z0-9]*|round2|Round2)([A-Z].*)$`)

func stripWavePrefixIdent(name string) (string, bool) {
	if m := reWaveIdentPrefix.FindStringSubmatch(name); len(m) == 2 && len(m[1]) >= 3 {
		return m[1], true
	}
	return name, false
}

// normalizeASTTokens converts an AST subtree into a deterministic structural token slice,
// canonicalizing local identifiers and replacing string/number literals with typed placeholders.
func normalizeASTTokens(idx *CodebaseIndex, root ast.Node, stripWavePrefixes bool) []string {
	if root == nil {
		return nil
	}
	_ = idx
	localMap := make(map[string]string)
	nextLocal := 0

	// Pre-register any declared local variables / parameters inside root.
	ast.Inspect(root, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			if x.Tok == token.DEFINE {
				for _, lhs := range x.Lhs {
					if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
						if _, exists := localMap[id.Name]; !exists {
							localMap[id.Name] = fmt.Sprintf("$L%d", nextLocal)
							nextLocal++
						}
					}
				}
			}
		case *ast.RangeStmt:
			if x.Tok == token.DEFINE {
				for _, e := range []ast.Expr{x.Key, x.Value} {
					if id, ok := e.(*ast.Ident); ok && id.Name != "_" {
						if _, exists := localMap[id.Name]; !exists {
							localMap[id.Name] = fmt.Sprintf("$L%d", nextLocal)
							nextLocal++
						}
					}
				}
			}
		case *ast.ValueSpec:
			for _, id := range x.Names {
				if id.Name != "_" {
					if _, exists := localMap[id.Name]; !exists {
						localMap[id.Name] = fmt.Sprintf("$L%d", nextLocal)
						nextLocal++
					}
				}
			}
		}
		return true
	})

	var tokens []string
	var walk func(ast.Node)
	walk = func(n ast.Node) {
		if n == nil {
			return
		}
		switch x := n.(type) {
		case *ast.BlockStmt:
			tokens = append(tokens, "{")
			for _, s := range x.List {
				walk(s)
			}
			tokens = append(tokens, "}")
		case *ast.IfStmt:
			tokens = append(tokens, "IF")
			if x.Init != nil {
				walk(x.Init)
			}
			walk(x.Cond)
			walk(x.Body)
			if x.Else != nil {
				tokens = append(tokens, "ELSE")
				walk(x.Else)
			}
		case *ast.ForStmt:
			tokens = append(tokens, "FOR")
			if x.Init != nil {
				walk(x.Init)
			}
			if x.Cond != nil {
				walk(x.Cond)
			}
			if x.Post != nil {
				walk(x.Post)
			}
			walk(x.Body)
		case *ast.RangeStmt:
			tokens = append(tokens, "RANGE:"+x.Tok.String())
			if x.Key != nil {
				walk(x.Key)
			}
			if x.Value != nil {
				walk(x.Value)
			}
			walk(x.X)
			walk(x.Body)
		case *ast.SwitchStmt:
			tokens = append(tokens, "SWITCH")
			if x.Init != nil {
				walk(x.Init)
			}
			if x.Tag != nil {
				walk(x.Tag)
			}
			walk(x.Body)
		case *ast.TypeSwitchStmt:
			tokens = append(tokens, "TYPESWITCH")
			walk(x.Assign)
			walk(x.Body)
		case *ast.CaseClause:
			if len(x.List) == 0 {
				tokens = append(tokens, "DEFAULT")
			} else {
				tokens = append(tokens, fmt.Sprintf("CASE:%d", len(x.List)))
				for _, e := range x.List {
					walk(e)
				}
			}
			for _, s := range x.Body {
				walk(s)
			}
		case *ast.ReturnStmt:
			tokens = append(tokens, fmt.Sprintf("RET:%d", len(x.Results)))
			for _, r := range x.Results {
				walk(r)
			}
		case *ast.AssignStmt:
			tokens = append(tokens, "ASSIGN:"+x.Tok.String())
			for _, l := range x.Lhs {
				walk(l)
			}
			for _, r := range x.Rhs {
				walk(r)
			}
		case *ast.BranchStmt:
			tokens = append(tokens, "BRANCH:"+x.Tok.String())
		case *ast.IncDecStmt:
			tokens = append(tokens, "INCDEC:"+x.Tok.String())
			walk(x.X)
		case *ast.BinaryExpr:
			tokens = append(tokens, "BIN:"+x.Op.String())
			walk(x.X)
			walk(x.Y)
		case *ast.UnaryExpr:
			tokens = append(tokens, "UN:"+x.Op.String())
			walk(x.X)
		case *ast.CallExpr:
			tokens = append(tokens, fmt.Sprintf("CALL:%d", len(x.Args)))
			walk(x.Fun)
			for _, a := range x.Args {
				walk(a)
			}
		case *ast.IndexExpr:
			tokens = append(tokens, "INDEX")
			walk(x.X)
			walk(x.Index)
		case *ast.SliceExpr:
			tokens = append(tokens, "SLICE")
			walk(x.X)
			if x.Low != nil {
				walk(x.Low)
			}
			if x.High != nil {
				walk(x.High)
			}
		case *ast.SelectorExpr:
			walk(x.X)
			tokens = append(tokens, "SEL:"+x.Sel.Name)
		case *ast.TypeAssertExpr:
			tokens = append(tokens, "ASSERT")
			walk(x.X)
			if x.Type != nil {
				walk(x.Type)
			}
		case *ast.CompositeLit:
			tokens = append(tokens, fmt.Sprintf("COMPLIT:%d", len(x.Elts)))
			if x.Type != nil {
				walk(x.Type)
			}
			for _, e := range x.Elts {
				walk(e)
			}
		case *ast.KeyValueExpr:
			tokens = append(tokens, "KV")
			walk(x.Key)
			walk(x.Value)
		case *ast.BasicLit:
			switch x.Kind {
			case token.STRING:
				tokens = append(tokens, "<STR>")
			case token.INT:
				tokens = append(tokens, "<INT>")
			case token.FLOAT:
				tokens = append(tokens, "<FLOAT>")
			case token.CHAR:
				tokens = append(tokens, "<CHAR>")
			default:
				tokens = append(tokens, "<LIT>")
			}
		case *ast.Ident:
			if mapped, ok := localMap[x.Name]; ok {
				tokens = append(tokens, mapped)
			} else if isGoBuiltinOrParamCandidate(x.Name) {
				tokens = append(tokens, "ID:"+x.Name)
			} else if stripWavePrefixes {
				if stripped, changed := stripWavePrefixIdent(x.Name); changed {
					tokens = append(tokens, "WAVEFN:"+stripped)
				} else {
					tokens = append(tokens, "ID:"+x.Name)
				}
			} else {
				tokens = append(tokens, "ID:"+x.Name)
			}
		default:
			ast.Inspect(x, func(ch ast.Node) bool {
				if ch == nil || ch == x {
					return true
				}
				walk(ch)
				return false
			})
		}
	}

	// Also pre-bind function parameter names if root is inside a FuncDecl, handled by caller when needed.
	walk(root)
	return tokens
}

func normalizeFuncDeclTokens(idx *CodebaseIndex, fn *FuncInfo, inlineNode ast.Node, stripWavePrefixes bool) []string {
	target := ast.Node(nil)
	paramMap := make(map[string]string)
	if fn != nil && fn.Decl != nil {
		if fn.Decl.Type != nil && fn.Decl.Type.Params != nil {
			pIdx := 0
			for _, f := range fn.Decl.Type.Params.List {
				for _, id := range f.Names {
					if id.Name != "_" {
						paramMap[id.Name] = fmt.Sprintf("$P%d", pIdx)
						pIdx++
					}
				}
			}
		}
		target = fn.Decl.Body
	}
	if inlineNode != nil {
		target = inlineNode
	}
	rawToks := normalizeASTTokens(idx, target, stripWavePrefixes)
	for i, tok := range rawToks {
		if strings.HasPrefix(tok, "ID:") {
			nm := tok[3:]
			if pm, ok := paramMap[nm]; ok {
				rawToks[i] = pm
			}
		}
	}
	return rawToks
}

func isGoBuiltinOrParamCandidate(name string) bool {
	switch name {
	case "true", "false", "nil", "len", "cap", "append", "make", "copy", "delete",
		"string", "int", "int64", "float64", "bool", "byte", "any", "error":
		return true
	}
	return false
}

func normalizeFuncASTHash(idx *CodebaseIndex, root ast.Node, stripWavePrefixes bool) string {
	toks := normalizeASTTokens(idx, root, stripWavePrefixes)
	sum := sha256.Sum256([]byte(strings.Join(toks, " ")))
	return hex.EncodeToString(sum[:])
}

// ComputeDuplicateClusters detects shared multi-adapter entrypoints, exact AST clones,
// near AST clones (similarity >= 0.78), wave* duplicate helper islands, and behavioral families.
func ComputeDuplicateClusters(
	idx *CodebaseIndex,
	res *ManifestResolutionResult,
	guardDiffs []WaveGuardRoleDiff,
) (
	clusters []DuplicateCluster,
	fmtRemovableFuncs int,
	fmtRemovableLOC int,
	helperRemovableFuncs int,
	helperRemovableLOC int,
) {
	// 1. Shared multi-adapter entrypoints (adapterCount >= 2).
	var sharedEps []*EntryPoint
	for _, ep := range res.EntryPoints {
		if ep.AdapterCount >= 2 {
			sharedEps = append(sharedEps, ep)
		}
	}
	sort.Slice(sharedEps, func(i, j int) bool {
		if sharedEps[i].AdapterCount != sharedEps[j].AdapterCount {
			return sharedEps[i].AdapterCount > sharedEps[j].AdapterCount
		}
		if sharedEps[i].RouteCount != sharedEps[j].RouteCount {
			return sharedEps[i].RouteCount > sharedEps[j].RouteCount
		}
		return sharedEps[i].ID < sharedEps[j].ID
	})
	for idxS, ep := range sharedEps {
		members := make([]string, 0, len(ep.Adapters))
		for _, a := range ep.Adapters {
			members = append(members, a.AdapterID)
		}
		clusters = append(clusters, DuplicateCluster{
			ClusterID:          fmt.Sprintf("shared-entrypoint-%02d", idxS+1),
			ClusterKind:        "shared-entrypoint",
			Similarity:         1.0,
			Members:            members,
			AdapterCount:       ep.AdapterCount,
			RouteCount:         ep.RouteCount,
			RemovableFunctions: 0,
			RemovableLOC:       0,
			DifferencesSummary: fmt.Sprintf("Entry point %s (%s, %d LOC) already serves %d adapters across %d routes", ep.ID, ep.Function, ep.LOC, ep.AdapterCount, ep.RouteCount),
			ProposedSharedFormatter: ProposedSharedFormatter{
				Name:   "dsl_preset_" + ep.Mode,
				Params: []string{"domains", "match", "extractorId"},
			},
		})
	}

	// Prepare normalized AST token sequences (with param + wave-helper canonicalization) per unique Go function/case.
	type epTokInfo struct {
		ep     *EntryPoint
		fnKey  string
		tokens []string
		shing  map[uint64]int
		hash   string
	}
	var tokItems []epTokInfo
	seenFuncSpan := make(map[string]bool)

	for _, ep := range res.EntryPoints {
		if ep.NoOpCompanionStub {
			continue
		}
		t := res.Targets[ep.ID]
		if t == nil || t.Func == nil {
			continue
		}
		spanKey := fmt.Sprintf("%s:%d-%d", ep.File, ep.StartLine, ep.EndLine)
		if seenFuncSpan[spanKey] {
			continue
		}
		seenFuncSpan[spanKey] = true

		toks := normalizeFuncDeclTokens(idx, t.Func, t.InlineNode, true)
		if len(toks) < 20 {
			continue
		}
		sum := sha256.Sum256([]byte(strings.Join(toks, " ")))
		h := hex.EncodeToString(sum[:])
		// Re-update ep.ASTNormalizedHash with parameter-canonicalized strict hash too.
		strictToks := normalizeFuncDeclTokens(idx, t.Func, t.InlineNode, false)
		strictSum := sha256.Sum256([]byte(strings.Join(strictToks, " ")))
		ep.ASTNormalizedHash = hex.EncodeToString(strictSum[:])

		tokItems = append(tokItems, epTokInfo{
			ep:     ep,
			fnKey:  spanKey,
			tokens: toks,
			shing:  build3GramMultiset(toks),
			hash:   h,
		})
	}

	// 2. AST Exact Clones (identical canonicalized AST hash).
	byHash := make(map[string][]epTokInfo)
	for _, it := range tokItems {
		byHash[it.hash] = append(byHash[it.hash], it)
	}
	inExactCluster := make(map[string]bool)
	var exactGroups [][]epTokInfo
	for _, grp := range byHash {
		if len(grp) >= 2 {
			sort.Slice(grp, func(i, j int) bool { return grp[i].ep.ID < grp[j].ep.ID })
			exactGroups = append(exactGroups, grp)
			for _, it := range grp {
				inExactCluster[it.fnKey] = true
			}
		}
	}
	// Also group the 9 no-op companion stubs into an exact AST cluster!
	var noopStubs []*EntryPoint
	for _, ep := range res.EntryPoints {
		if ep.NoOpCompanionStub {
			noopStubs = append(noopStubs, ep)
		}
	}
	exactIdx := 0
	if len(noopStubs) >= 2 {
		exactIdx++
		var members []string
		remLOC := 0
		routes := 0
		for k, ep := range noopStubs {
			members = append(members, ep.ID)
			routes += ep.RouteCount
			if k > 0 {
				remLOC += ep.LOC
			}
		}
		clusters = append(clusters, DuplicateCluster{
			ClusterID:          fmt.Sprintf("ast-exact-%02d", exactIdx),
			ClusterKind:        "ast-exact",
			Similarity:         1.0,
			Members:            members,
			AdapterCount:       len(members),
			RouteCount:         routes,
			RemovableFunctions: 0,
			RemovableLOC:       remLOC,
			DifferencesSummary: "Identical nil-returning HTML companion stub cases in runWave2bHTMLMode; replaceable by omitting htmlRoutes on companion-only manifests",
			ProposedSharedFormatter: ProposedSharedFormatter{
				Name:   "companion_twin_only_manifest",
				Params: []string{"adapterId"},
			},
		})
	}

	sort.Slice(exactGroups, func(i, j int) bool {
		if len(exactGroups[i]) != len(exactGroups[j]) {
			return len(exactGroups[i]) > len(exactGroups[j])
		}
		return exactGroups[i][0].ep.ID < exactGroups[j][0].ep.ID
	})
	for _, grp := range exactGroups {
		exactIdx++
		var members []string
		totalLOC := 0
		routes := 0
		adapters := 0
		for _, it := range grp {
			members = append(members, fmt.Sprintf("%s (%s)", it.ep.ID, it.ep.Function))
			totalLOC += it.ep.LOC
			routes += it.ep.RouteCount
			adapters += it.ep.AdapterCount
		}
		remFuncs := len(grp) - 1
		remLOC := totalLOC - grp[0].ep.LOC
		fmtRemovableFuncs += remFuncs
		fmtRemovableLOC += remLOC
		clusters = append(clusters, DuplicateCluster{
			ClusterID:          fmt.Sprintf("ast-exact-%02d", exactIdx),
			ClusterKind:        "ast-exact",
			Similarity:         1.0,
			Members:            members,
			AdapterCount:       adapters,
			RouteCount:         routes,
			RemovableFunctions: remFuncs,
			RemovableLOC:       remLOC,
			DifferencesSummary: "100% identical normalized AST structure; differs only in JSON field / HTML selector string literals and adapter title labels",
			ProposedSharedFormatter: ProposedSharedFormatter{
				Name:   proposeSharedName(grp[0].ep),
				Params: proposeParamsFromInputs(grp[0].ep),
			},
		})
	}

	// 3. AST Near-Clones (similarity >= 0.78 across entry points not already in ast-exact).
	var nearCands []epTokInfo
	for _, it := range tokItems {
		if !inExactCluster[it.fnKey] {
			nearCands = append(nearCands, it)
		}
	}
	parent := make([]int, len(nearCands))
	for i := range parent {
		parent[i] = i
	}
	find := func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra != rb {
			if ra < rb {
				parent[rb] = ra
			} else {
				parent[ra] = rb
			}
		}
	}

	pairSimSum := make(map[int]float64)
	pairSimCnt := make(map[int]int)
	type simEdge struct {
		i, j int
		sim  float64
	}
	var edges []simEdge

	for i := 0; i < len(nearCands); i++ {
		ti := nearCands[i]
		li := len(ti.tokens)
		for j := i + 1; j < len(nearCands); j++ {
			tj := nearCands[j]
			if ti.ep.Kind != tj.ep.Kind {
				continue
			}
			lj := len(tj.tokens)
			minL, maxL := li, lj
			if minL > maxL {
				minL, maxL = maxL, minL
			}
			if float64(minL)/float64(maxL) < 0.78 {
				continue
			}
			jac := multisetJaccard(ti.shing, tj.shing)
			if jac < 0.64 {
				continue
			}
			// Compute exact normalized token LCS / edit similarity (`2*LCS / (li+lj)`, tight upper/equivalent to Levenshtein similarity >= 0.78).
			sim := tokenSequenceSimilarity(ti.tokens, tj.tokens)
			if sim >= 0.78 {
				edges = append(edges, simEdge{i: i, j: j, sim: sim})
				union(i, j)
			}
		}
	}

	compMembers := make(map[int][]int)
	for i := range nearCands {
		r := find(i)
		compMembers[r] = append(compMembers[r], i)
	}
	for _, ed := range edges {
		r := find(ed.i)
		pairSimSum[r] += ed.sim
		pairSimCnt[r]++
	}

	var nearComps [][]int
	for _, idxs := range compMembers {
		if len(idxs) >= 2 {
			sort.Slice(idxs, func(a, b int) bool {
				return nearCands[idxs[a]].ep.ID < nearCands[idxs[b]].ep.ID
			})
			nearComps = append(nearComps, idxs)
		}
	}
	sort.Slice(nearComps, func(a, b int) bool {
		if len(nearComps[a]) != len(nearComps[b]) {
			return len(nearComps[a]) > len(nearComps[b])
		}
		return nearCands[nearComps[a][0]].ep.ID < nearCands[nearComps[b][0]].ep.ID
	})

	for nIdx, idxs := range nearComps {
		r := find(idxs[0])
		avgSim := 0.80
		if pairSimCnt[r] > 0 {
			avgSim = float64(int((pairSimSum[r]/float64(pairSimCnt[r]))*1000+0.5)) / 1000.0
		}
		var members []string
		totalLOC := 0
		maxLOC := 0
		routes := 0
		adapters := 0
		for _, k := range idxs {
			ep := nearCands[k].ep
			members = append(members, fmt.Sprintf("%s (%s, %d LOC)", ep.ID, ep.Function, ep.LOC))
			totalLOC += ep.LOC
			if ep.LOC > maxLOC {
				maxLOC = ep.LOC
			}
			routes += ep.RouteCount
			adapters += ep.AdapterCount
		}
		remFuncs := len(idxs) - 1
		remLOC := totalLOC - maxLOC
		fmtRemovableFuncs += remFuncs
		fmtRemovableLOC += remLOC
		rep := nearCands[idxs[0]].ep
		clusters = append(clusters, DuplicateCluster{
			ClusterID:          fmt.Sprintf("ast-near-%02d", nIdx+1),
			ClusterKind:        "ast-near",
			Similarity:         avgSim,
			Members:            members,
			AdapterCount:       adapters,
			RouteCount:         routes,
			RemovableFunctions: remFuncs,
			RemovableLOC:       remLOC,
			DifferencesSummary: fmt.Sprintf("Near-identical AST control flow (avg token similarity %.1f%%); differs in field names, optional bullet count, or fallback key list", avgSim*100),
			ProposedSharedFormatter: ProposedSharedFormatter{
				Name:   proposeSharedName(rep),
				Params: proposeParamsFromInputs(rep),
			},
		})
	}

	// 4. Duplicate Helper Islands across wave*.go / round2_*.go!
	helperClusters, hRemFuncs, hRemLOC := buildWaveHelperIslandClusters(idx, res, guardDiffs)
	helperRemovableFuncs = hRemFuncs
	helperRemovableLOC = hRemLOC
	clusters = append(clusters, helperClusters...)

	// 5. Behavioral Families (grouping formatters with >= 3 members sharing identical (kind, inputKind, outputShape) signature).
	byBehav := make(map[string][]*EntryPoint)
	for _, ep := range res.EntryPoints {
		if ep.NoOpCompanionStub || ep.Kind == "universalEngine" {
			continue
		}
		byBehav[ep.BehavioralSig] = append(byBehav[ep.BehavioralSig], ep)
	}
	var behavKeys []string
	for k, list := range byBehav {
		if len(list) >= 3 {
			behavKeys = append(behavKeys, k)
		}
	}
	sort.Slice(behavKeys, func(i, j int) bool {
		if len(byBehav[behavKeys[i]]) != len(byBehav[behavKeys[j]]) {
			return len(byBehav[behavKeys[i]]) > len(byBehav[behavKeys[j]])
		}
		return behavKeys[i] < behavKeys[j]
	})
	for bIdx, sig := range behavKeys {
		list := byBehav[sig]
		sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
		var members []string
		totalLOC := 0
		routes := 0
		adapters := 0
		for _, ep := range list {
			members = append(members, ep.ID)
			totalLOC += ep.LOC
			routes += ep.RouteCount
			adapters += ep.AdapterCount
		}
		clusters = append(clusters, DuplicateCluster{
			ClusterID:          fmt.Sprintf("behavioral-family-%02d", bIdx+1),
			ClusterKind:        "behavioral-family",
			Members:            members,
			AdapterCount:       adapters,
			RouteCount:         routes,
			RemovableFunctions: len(list),
			RemovableLOC:       totalLOC,
			DifferencesSummary: fmt.Sprintf("%d entry points (%d routes, %d LOC) share behavioral signature %q; expressible via declarative DSL v2 template + per-adapter field/selector mappings", len(list), routes, totalLOC, sig),
			ProposedSharedFormatter: ProposedSharedFormatter{
				Name:   proposeBehavioralTemplateName(sig),
				Params: proposeBehavioralTemplateParams(list[0]),
			},
		})
	}

	return clusters, fmtRemovableFuncs, fmtRemovableLOC, helperRemovableFuncs, helperRemovableLOC
}

func buildWaveHelperIslandClusters(
	idx *CodebaseIndex,
	res *ManifestResolutionResult,
	guardDiffs []WaveGuardRoleDiff,
) ([]DuplicateCluster, int, int) {
	var out []DuplicateCluster
	remFuncs := 0
	remLOC := 0
	islandIdx := 0

	countedFuncs := make(map[string]bool)
	for _, ep := range res.EntryPoints {
		if t := res.Targets[ep.ID]; t != nil && t.Func != nil {
			countedFuncs[t.Func.Key] = true
		}
	}

	// 4a. Guard function roles from AnalyzeWaveGuardAndRegexDiffs.
	for _, gd := range guardDiffs {
		if gd.Kind != "guard-func" || gd.CopyCount < 2 {
			continue
		}
		islandIdx++
		var members []string
		for _, v := range gd.DeltaTokensByVariant {
			members = append(members, v.Occurrences...)
		}
		sort.Strings(members)
		rf := gd.CopyCount - 1
		remFuncs += rf
		remLOC += gd.RemovableLOC
		out = append(out, DuplicateCluster{
			ClusterID:          fmt.Sprintf("duplicate-helper-island-%02d", islandIdx),
			ClusterKind:        "duplicate-helper-island",
			Members:            members,
			RemovableFunctions: rf,
			RemovableLOC:       gd.RemovableLOC,
			DifferencesSummary: fmt.Sprintf("%d wave* copies (%d distinct variants, %d total LOC) of %s. %s", gd.CopyCount, gd.DistinctVariants, gd.TotalLOC, gd.Role, gd.ConsolidationNotes),
			ProposedSharedFormatter: ProposedSharedFormatter{
				Name:   "shared_" + gd.Role,
				Params: []string{"rawInput", "baseURL", "extraPatterns"},
			},
		})
	}

	// Mark guard functions as counted.
	for _, fn := range idx.SortedFuncs {
		if classifyWaveGuardFuncRole(fn) != "" {
			countedFuncs[fn.Key] = true
		}
	}

	// 4b. Other wave* utility helper islands (JSON getters, URL resolvers, GFM table builders, doc finalizers, JSON-LD extractors).
	type utilRole struct {
		id     string
		desc   string
		params []string
	}
	classifyWaveUtil := func(fn *FuncInfo) *utilRole {
		base := filepathBase(fn.File)
		if !strings.HasPrefix(base, "wave") && !strings.HasPrefix(base, "round2_") {
			return nil
		}
		if countedFuncs[fn.Key] || strings.HasPrefix(fn.Name, "Is") || strings.HasPrefix(fn.Name, "isWave") && strings.Contains(fn.Name, "Mode") {
			return nil
		}
		if strings.Contains(fn.Name, "RunHTML") || strings.Contains(fn.Name, "FormatWave") || strings.Contains(fn.Name, "FormatRound2") || strings.HasPrefix(fn.Name, "register") || strings.HasPrefix(fn.Name, "Register") || strings.Contains(fn.Name, "DefaultExtractorID") {
			return nil
		}
		stripped, ok := stripWavePrefixIdent(fn.Name)
		if !ok {
			return nil
		}
		low := strings.ToLower(stripped)
		switch {
		case low == "str" || low == "jsonstr" || low == "firststr" || low == "pickstr" || low == "strslice" || low == "dot" || low == "dotstr" || low == "getpath":
			return &utilRole{id: "wave_json_string_and_path_getters", desc: "Duplicated JSON map string/dot-path/first-non-empty lookup helpers across wave*.go", params: []string{"obj", "paths..."}}
		case low == "arr" || low == "jsonarr" || low == "map" || low == "jsonmap" || low == "asmap" || low == "asslice" || low == "obj":
			return &utilRole{id: "wave_json_container_casts", desc: "Duplicated JSON map[string]any and []any type-assertion/dot-path helpers across wave*.go", params: []string{"val", "keys..."}}
		case low == "num" || low == "jsonnum" || low == "float" || low == "int" || low == "bool" || low == "fmtnum" || low == "formatint":
			return &utilRole{id: "wave_json_numeric_coercions", desc: "Duplicated json.Number / float64 / string numeric coercion helpers across wave*.go", params: []string{"val"}}
		case strings.Contains(low, "resolveurl") || strings.Contains(low, "safeurl") || strings.Contains(low, "absurl") || low == "hostof":
			return &utilRole{id: "wave_safe_url_resolvers", desc: "Duplicated relative-to-HTTPS URL resolution and hostname extraction helpers across wave*.go", params: []string{"href", "baseURL"}}
		case strings.Contains(low, "finalizedoc") || strings.Contains(low, "buildtable") || strings.Contains(low, "mdtable") || strings.Contains(low, "escapecell"):
			return &utilRole{id: "wave_markdown_table_and_finalize", desc: "Duplicated GFM table cell escaping and DeclarativeFormattedDoc sanitization wrappers across wave*.go", params: []string{"headers", "rows"}}
		case strings.Contains(low, "jsonld") || strings.Contains(low, "extractmeta") || strings.Contains(low, "extracttitle") || strings.Contains(low, "extracth1") || strings.Contains(low, "nextdata"):
			return &utilRole{id: "wave_html_meta_jsonld_nextdata_scanners", desc: "Duplicated <title>, <meta>, JSON-LD, and __NEXT_DATA__ extraction helpers across wave*.go", params: []string{"rawHTML", "keyOrType"}}
		}
		return nil
	}

	utilOrder := []string{
		"wave_json_string_and_path_getters",
		"wave_json_container_casts",
		"wave_json_numeric_coercions",
		"wave_safe_url_resolvers",
		"wave_markdown_table_and_finalize",
		"wave_html_meta_jsonld_nextdata_scanners",
	}
	utilGroups := make(map[string][]*FuncInfo)
	utilMeta := make(map[string]utilRole)
	for _, fn := range idx.SortedFuncs {
		if ur := classifyWaveUtil(fn); ur != nil {
			utilGroups[ur.id] = append(utilGroups[ur.id], fn)
			utilMeta[ur.id] = *ur
		}
	}

	for _, uid := range utilOrder {
		fns := utilGroups[uid]
		if len(fns) < 3 {
			continue
		}
		islandIdx++
		ur := utilMeta[uid]
		var members []string
		totLOC := 0
		for _, fn := range fns {
			members = append(members, fmt.Sprintf("%s:%d-%d (%s, %d LOC)", fn.File, fn.StartLine, fn.EndLine, fn.DisplayName, fn.LOC))
			totLOC += fn.LOC
		}
		rf := len(fns) - 1
		rl := totLOC - 25
		if rl < 0 {
			rl = 0
		}
		remFuncs += rf
		remLOC += rl
		out = append(out, DuplicateCluster{
			ClusterID:          fmt.Sprintf("duplicate-helper-island-%02d", islandIdx),
			ClusterKind:        "duplicate-helper-island",
			Members:            members,
			RemovableFunctions: rf,
			RemovableLOC:       rl,
			DifferencesSummary: fmt.Sprintf("%d helper functions (%d LOC): %s", len(fns), totLOC, ur.desc),
			ProposedSharedFormatter: ProposedSharedFormatter{
				Name:   ur.id,
				Params: ur.params,
			},
		})
	}

	// 4c. Duplicated wave* regex var island summary.
	rxCopies := 0
	rxLOC := 0
	var rxMembers []string
	for _, gd := range guardDiffs {
		if gd.Kind == "regex" {
			rxCopies += gd.CopyCount
			rxLOC += gd.RemovableLOC
			rxMembers = append(rxMembers, fmt.Sprintf("%s (%d copies, %d variants, -%d LOC)", gd.Role, gd.CopyCount, gd.DistinctVariants, gd.RemovableLOC))
		}
	}
	if rxCopies > 0 {
		islandIdx++
		remLOC += rxLOC
		out = append(out, DuplicateCluster{
			ClusterID:          fmt.Sprintf("duplicate-helper-island-%02d", islandIdx),
			ClusterKind:        "duplicate-helper-island",
			Members:            rxMembers,
			RemovableFunctions: 0,
			RemovableLOC:       rxLOC,
			DifferencesSummary: fmt.Sprintf("%d duplicated wave* newLazyRegexp package vars across 10 guard/utility regex roles; consolidating to shared compiled regexes + linear scanners removes %d LOC and ~%d redundant regexp automata", rxCopies, rxLOC, rxCopies-8),
			ProposedSharedFormatter: ProposedSharedFormatter{
				Name:   "shared_wave_guard_regex_bank",
				Params: []string{"extraNotFoundPatterns", "extraGenericTitles"},
			},
		})
	}

	return out, remFuncs, remLOC
}

func build3GramMultiset(tokens []string) map[uint64]int {
	m := make(map[uint64]int, len(tokens))
	if len(tokens) < 3 {
		return m
	}
	for i := 0; i+2 < len(tokens); i++ {
		h := fnv64a3(tokens[i], tokens[i+1], tokens[i+2])
		m[h]++
	}
	return m
}

func fnv64a3(a, b, c string) uint64 {
	const offset64 = 14695981039346656037
	const prime64 = 1099511628211
	var h uint64 = offset64
	for _, s := range []string{a, "\x00", b, "\x00", c} {
		for i := 0; i < len(s); i++ {
			h ^= uint64(s[i])
			h *= prime64
		}
	}
	return h
}

func multisetJaccard(a, b map[uint64]int) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 1.0
	}
	inter := 0
	union := 0
	for k, ca := range a {
		cb := b[k]
		if ca < cb {
			inter += ca
		} else {
			inter += cb
		}
		if ca > cb {
			union += ca
		} else {
			union += cb
		}
	}
	for k, cb := range b {
		if _, exists := a[k]; !exists {
			union += cb
		}
	}
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

// tokenSequenceSimilarity computes 1 - LevenshteinDistance(a, b) / max(len(a), len(b))
// in O(N * band) time using banded Myers/DP since we only accept similarity >= 0.78 (edit distance <= 0.22 * maxLen).
func tokenSequenceSimilarity(a, b []string) float64 {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return 1.0
	}
	maxLen := n
	if m > maxLen {
		maxLen = m
	}
	maxDist := int(float64(maxLen)*0.24) + 2
	diff := n - m
	if diff < 0 {
		diff = -diff
	}
	if diff > maxDist {
		return 0
	}

	prev := make([]int, m+1)
	curr := make([]int, m+1)
	const inf = 1 << 29
	for j := 0; j <= m; j++ {
		if j <= maxDist {
			prev[j] = j
		} else {
			prev[j] = inf
		}
	}

	for i := 1; i <= n; i++ {
		lo := i - maxDist
		if lo < 1 {
			lo = 1
		}
		hi := i + maxDist
		if hi > m {
			hi = m
		}
		for j := 0; j < lo; j++ {
			curr[j] = inf
		}
		if lo == 1 {
			if i <= maxDist {
				curr[0] = i
			} else {
				curr[0] = inf
			}
		} else {
			curr[lo-1] = inf
		}
		rowMin := curr[0]
		for j := lo; j <= hi; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			best := del
			if ins < best {
				best = ins
			}
			if sub < best {
				best = sub
			}
			curr[j] = best
			if best < rowMin {
				rowMin = best
			}
		}
		for j := hi + 1; j <= m; j++ {
			curr[j] = inf
		}
		if rowMin > maxDist {
			return 0
		}
		prev, curr = curr, prev
	}

	dist := prev[m]
	if dist > maxDist {
		return 0
	}
	return 1.0 - float64(dist)/float64(maxLen)
}

func proposeSharedName(ep *EntryPoint) string {
	switch {
	case ep.Kind == "jsonMode" && ep.OutputShape.HasTable && ep.OutputShape.HasStructuredRecords:
		return "dsl_json_records_table"
	case ep.Kind == "jsonMode" && ep.OutputShape.HasBullets:
		return "dsl_json_entity_card"
	case ep.Kind == "htmlMode" && len(ep.InputsRead.JSONLdTypes) > 0:
		return "dsl_html_jsonld_with_dom_fallback"
	case ep.Kind == "htmlMode" && ep.OutputShape.HasTable:
		return "dsl_html_repeating_rows_table"
	case ep.Kind == "textMode":
		return "dsl_structured_text_feed"
	default:
		return "dsl_shared_" + ep.Kind
	}
}

func proposeParamsFromInputs(ep *EntryPoint) []string {
	params := []string{"titleTemplate"}
	if ep.Kind == "jsonMode" || ep.Kind == "commerceMode" {
		params = append(params, "rootPath", "fieldPaths")
	}
	if ep.Kind == "htmlMode" {
		if len(ep.InputsRead.JSONLdTypes) > 0 {
			params = append(params, "jsonLdTypes")
		}
		if len(ep.InputsRead.HydrationMarkers) > 0 {
			params = append(params, "hydrationKey")
		}
		params = append(params, "selectors", "negativeShellGuard")
	}
	if ep.OutputShape.HasBullets {
		params = append(params, "bullets")
	}
	if ep.OutputShape.HasTable {
		params = append(params, "arrayOrRowSelector", "columns")
	}
	if ep.OutputShape.HasStructuredRecords {
		params = append(params, "recordFields")
	}
	return params
}

func proposeBehavioralTemplateName(sig string) string {
	clean := strings.NewReplacer(":", "_", "->", "_to_", "[", "_", "]", "", "+", "_").Replace(sig)
	return "dsl_v2_" + clean
}

func proposeBehavioralTemplateParams(rep *EntryPoint) []string {
	return proposeParamsFromInputs(rep)
}
