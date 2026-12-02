package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"sort"
	"strings"
)

var explicitNeedsCodeOverrides = map[string]string{
	"universalEngine:universal_pdf_text":                "needs-code:binary-or-pdf",
	"universalEngine:universal_schema_org_jsonld":       "needs-code:complex-graph-or-state-machine",
	"universalEngine:universal_ssr_hydration":           "needs-code:complex-graph-or-state-machine",
	"universalEngine:universal_nextjs_rsc_flight":       "needs-code:complex-graph-or-state-machine",
	"universalEngine:universal_platform_companion_twin": "needs-code:complex-graph-or-state-machine",
	"universalEngine:universal_inertia_page_props":      "needs-code:complex-graph-or-state-machine",
	"universalEngine:universal_openapi_spec":            "needs-code:complex-graph-or-state-machine",
	"universalEngine:universal_icalendar":               "needs-code:custom-markup-parser",
	"universalEngine:universal_vcard":                   "needs-code:custom-markup-parser",
	"universalEngine:universal_git_patch":               "needs-code:custom-markup-parser",
	"universalEngine:universal_jupyter_notebook":        "needs-code:custom-markup-parser",
	"universalEngine:universal_source_code":             "needs-code:custom-markup-parser",
	"universalEngine:universal_llms_txt":                "needs-code:custom-markup-parser",
	"universalEngine:universal_delimited_csv_tsv":       "needs-code:custom-markup-parser",
	"universalEngine:universal_rss_atom_feed_xml":       "needs-code:custom-markup-parser",
	"textMode:apis_guru_list_bounded":                   "needs-code:streaming-partial-json",
	"textMode:web_compat_json":                          "needs-code:streaming-partial-json",
	"textMode:mitre_attack_stix_bundle":                 "needs-code:complex-graph-or-state-machine",
	"textMode:boarddocs_text":                           "needs-code:custom-markup-parser",
	"textMode:opengtindb_text":                          "needs-code:custom-markup-parser",
	"textMode:security_txt_text":                        "needs-code:custom-markup-parser",
	"textMode:cms_hpt_txt":                              "needs-code:custom-markup-parser",
	"textMode:html_document":                            "needs-code:complex-graph-or-state-machine",
	"jsonMode:aem_model":                                "needs-code:complex-graph-or-state-machine",
	"jsonMode:openapi_postman_json":                     "needs-code:complex-graph-or-state-machine",
}

func classifyEntryExpressibility(
	idx *CodebaseIndex,
	ep *EntryPoint,
	t *ResolvedTarget,
	nodes []ast.Node,
	pkgs []*ParsedPackage,
	varRefs []string,
) (string, []string) {
	if ep.NoOpCompanionStub {
		return "already-expressible", []string{}
	}
	if override, ok := explicitNeedsCodeOverrides[ep.ID]; ok {
		return override, []string{}
	}

	prims := make(map[string]bool)

	hasStreamingDecoder := false
	hasRecursiveTreeWalk := false
	hasGTINCheckDigit := false
	hasCustomLineStateMachine := false

	// Check dispatcher chain for negative-shell-guard on HTML/text extractors.
	if ep.Kind == "htmlMode" && ep.Mode != "laserfiche_missing_repo_html" {
		for _, dc := range ep.DispatcherChain {
			// Look up function in extract or catalog matching dc.
			for _, fn := range idx.Funcs {
				if fn.DisplayName == dc {
					for _, ck := range fn.DirectCalls {
						if cfn := idx.Funcs[ck]; cfn != nil && classifyWaveGuardFuncRole(cfn) == "negative_shell_guard_func" {
							prims["negative-shell-guard"] = true
						}
					}
				}
			}
		}
	}

	// Check referenced regex vars for structural patterns.
	for _, vr := range varRefs {
		vi := idx.Vars[vr]
		if vi == nil {
			continue
		}
		role := classifyWaveRegexRole(vi.Name, vi.RegexPat)
		switch role {
		case "not_found_title_regex", "maintenance_title_regex", "error_title_regex", "generic_title_regex", "login_title_regex":
			if ep.Kind == "htmlMode" || ep.Kind == "textMode" {
				prims["negative-shell-guard"] = true
			}
		case "iso_and_slash_date_regex":
			prims["date-format"] = true
		case "price_and_currency_regex":
			prims["currency-format"] = true
		case "html_table_and_link_regex":
			lowN := strings.ToLower(vi.Name)
			if strings.Contains(lowN, "trow") || strings.Contains(lowN, "tcell") {
				prims["html-table-kv"] = true
			} else if strings.Contains(lowN, "nextdata") {
				prims["hydration-balanced-json"] = true
			} else if strings.Contains(lowN, "href") && ep.Kind == "htmlMode" {
				prims["html-select-all"] = true
			}
		}
	}

	docReturnBranches := 0
	hasEnvelopeKeyLoop := false
	hasTypeSwitchArrayAndMap := false
	jsonDecodeCalls := 0

	for nIdx, root := range nodes {
		pp := pkgs[nIdx]

		// Track nested range depth.
		walkASTWithRangeDepth(root, 0, func(n ast.Node, rangeDepth int) {
			switch x := n.(type) {
			case *ast.FuncLit:
				// Check if local func var is called recursively (e.g. `var walk func(...)`).
			case *ast.TypeSwitchStmt:
				hasArrCase := false
				hasMapCase := false
				for _, b := range x.Body.List {
					cc, ok := b.(*ast.CaseClause)
					if !ok {
						continue
					}
					for _, te := range cc.List {
						ts := types.ExprString(te)
						if strings.Contains(ts, "[]") {
							hasArrCase = true
						}
						if strings.Contains(ts, "map[") {
							hasMapCase = true
						}
					}
				}
				if hasArrCase && hasMapCase {
					hasTypeSwitchArrayAndMap = true
				}

			case *ast.RangeStmt:
				if cl, okCL := x.X.(*ast.CompositeLit); okCL && len(cl.Elts) >= 2 && (ep.Kind == "jsonMode" || ep.Kind == "commerceMode") {
					// Looping over >= 2 candidate JSON envelope keys or schema specs (e.g. OpenGov, Transitland, BEA).
					if subtreeBuildsRowsOrRecords(x.Body) || subtreeLooksUpMapByIdent(x.Body) {
						hasEnvelopeKeyLoop = true
					}
				}
				if pp != nil && pp.TypesInfo != nil {
					if tv, ok := pp.TypesInfo.Types[x.X]; ok && tv.Type != nil {
						if _, isMap := tv.Type.Underlying().(*types.Map); isMap {
							// Iterating dynamic keys of a JSON map (`for k, v := range m` where both key and value are used)!
							keyIdent := ""
							if idK, okK := x.Key.(*ast.Ident); okK {
								keyIdent = idK.Name
							}
							valIdent := ""
							if idV, okV := x.Value.(*ast.Ident); okV {
								valIdent = idV.Name
							}
							if keyIdent != "" && keyIdent != "_" && valIdent != "" && valIdent != "_" {
								prims["kv-object-table"] = true
							}
						}
					}
				}
				if rangeDepth >= 1 {
					// Nested range loop: check if inner loop appends headings or table rows.
					if subtreeHasHeadingOrTable(pp, x.Body) {
						prims["nested-sections"] = true
					}
				}
				if rangeDepth == 0 && subtreeHasNumericOrMultiFilterContinue(x.Body) {
					prims["array-filter"] = true
				}

			case *ast.SwitchStmt:
				if x.Tag != nil {
					nonDefault := 0
					for _, b := range x.Body.List {
						if cc, ok := b.(*ast.CaseClause); ok && len(cc.List) > 0 {
							nonDefault += len(cc.List)
						}
					}
					if nonDefault >= 3 {
						prims["lookup-switch"] = true
					}
				}

			case *ast.ReturnStmt:
				if len(x.Results) > 0 && !isNilReturnResult(x.Results[0]) {
					docReturnBranches++
				}

			case *ast.CallExpr:
				fnName := callExprFuncIdentName(x.Fun)
				lowFn := strings.ToLower(fnName)
				callee := resolveCallTarget(idx, pp, x)

				// Streaming JSON decoder check.
				if fnName == "NewDecoder" || fnName == "Token" && isJSONDecoderMethod(pp, x) {
					if fnName == "Token" {
						hasStreamingDecoder = true
					}
				}

				// GTIN check-digit math check.
				if strings.Contains(lowFn, "validgtin") || strings.Contains(lowFn, "checkdigit") || strings.Contains(lowFn, "gs1checksum") {
					hasGTINCheckDigit = true
				}

				// Recursive helper check.
				if callee != nil && t != nil && t.Func != nil && callee.Key == t.Func.Key {
					hasRecursiveTreeWalk = true
				}

				if callee != nil {
					gRole := classifyWaveGuardFuncRole(callee)
					if gRole == "negative_shell_guard_func" || gRole == "negative_url_guard_func" || gRole == "negative_title_guard_func" {
						if ep.Kind == "htmlMode" || ep.Kind == "textMode" {
							prims["negative-shell-guard"] = true
						}
					}
				}

				// Secondary JSON decode (parse-json-in-string).
				if fnName == "Unmarshal" || strings.HasPrefix(lowFn, "decodejson") || strings.HasPrefix(lowFn, "parsejson") {
					jsonDecodeCalls++
					if ep.Kind == "htmlMode" {
						// HTML mode parsing embedded/hydration JSON beyond pure JSON-LD.
						if !strings.Contains(lowFn, "jsonld") {
							prims["hydration-balanced-json"] = true
						}
					} else if ep.Kind == "textMode" {
						prims["parse-json-in-string"] = true
					} else if jsonDecodeCalls >= 2 || argLooksLikeExtractedFieldOrSlice(x.Args) {
						if t != nil && t.Func != nil && len(t.Func.Decl.Type.Params.List) > 0 {
							// If function already took parsed `any` / `map[string]any` and decodes JSON again -> parse-json-in-string!
							firstParamType := types.ExprString(t.Func.Decl.Type.Params.List[0].Type)
							if firstParamType == "any" || strings.Contains(firstParamType, "map[") || jsonDecodeCalls >= 2 {
								prims["parse-json-in-string"] = true
							}
						}
					}
				}

				// HTML DOM / tag / table / hydration primitives.
				if ep.Kind == "htmlMode" || ep.OutputShape.InputKind == "html" {
					if fnName == "All" || fnName == "Select" || strings.Contains(lowFn, "findallopentags") || strings.Contains(lowFn, "findallstringsubmatch") || strings.Contains(lowFn, "extractlinks") {
						prims["html-select-all"] = true
					}
					if fnName == "TableRows" || fnName == "DLMap" ||
						strings.Contains(lowFn, "table") && !strings.Contains(lowFn, "gfmtable") ||
						strings.Contains(lowFn, "spec") && strings.Contains(lowFn, "kv") ||
						strings.Contains(lowFn, "dl") && strings.Contains(lowFn, "dt") {
						prims["html-table-kv"] = true
					}
					if strings.Contains(lowFn, "balancedjson") || strings.Contains(lowFn, "balancedjsobj") || strings.Contains(lowFn, "nextdata") ||
						strings.Contains(lowFn, "nuxt") || strings.Contains(lowFn, "hydration") ||
						strings.Contains(lowFn, "initialstate") {
						prims["hydration-balanced-json"] = true
					}
				}

				// Sorting, string split/join, slug, date, currency, number, units, CSV, XML.
				if fnName == "Slice" || fnName == "SliceStable" {
					prims["array-sort"] = true
				}
				if fnName == "Split" || fnName == "SplitN" || fnName == "FindStringSubmatch" {
					if len(x.Args) >= 2 {
						if sep, okS := evalStringConstOrLit(pp, x.Args[1]); okS && (sep == "\n" && (ep.OutputShape.InputKind == "csv" || strings.Contains(ep.Mode, "csv") || strings.Contains(ep.Mode, "tsv") || strings.Contains(ep.Mode, "rdb"))) {
							prims["csv-tsv-table"] = true
						} else if sep != "." && sep != "\n" {
							prims["string-split-join"] = true
						}
					} else if fnName == "FindStringSubmatch" {
						prims["string-split-join"] = true
					}
				}
				if strings.Contains(lowFn, "slugtitle") || strings.Contains(lowFn, "humanize") || strings.Contains(lowFn, "titlecase") {
					prims["slug-case-format"] = true
				}
				if strings.Contains(lowFn, "price") || strings.Contains(lowFn, "money") || strings.Contains(lowFn, "currency") || strings.Contains(lowFn, "cents") {
					if !strings.Contains(lowFn, "usdcompact") {
						prims["currency-format"] = true
					}
				}
				if fnName == "Parse" && isTimePkgCall(x) ||
					(strings.Contains(lowFn, "date") || strings.Contains(lowFn, "time")) &&
						!strings.Contains(lowFn, "publishedtime") && !strings.Contains(lowFn, "modifiedtime") &&
						!strings.Contains(lowFn, "updated") && !strings.Contains(lowFn, "epoch") {
					prims["date-format"] = true
				}
				if fnName == "FormatFloat" || fnName == "Round" {
					prims["number-format"] = true
				}
				if strings.Contains(lowFn, "duration") || strings.Contains(lowFn, "etrto") ||
					(strings.Contains(lowFn, "bytes") && !strings.Contains(lowFn, "jsonbytes") && !strings.Contains(lowFn, "rawbytes") && !strings.Contains(lowFn, "maxbytes") && !strings.Contains(lowFn, "human")) {
					prims["unit-bytes-duration"] = true
				}
				if hasCamelWord(fnName, "csv", "tsv", "delimited") || (fnName == "NewReader" && isCSVPkgCall(x)) {
					prims["csv-tsv-table"] = true
				}
				if (ep.OutputShape.InputKind == "xml" || strings.Contains(ep.Mode, "xml") || strings.Contains(ep.Mode, "rss") || strings.Contains(ep.Mode, "kml") || strings.Contains(ep.Mode, "sitemap")) &&
					(strings.Contains(lowFn, "xml") || strings.Contains(lowFn, "tag") || strings.Contains(lowFn, "rss") || strings.Contains(lowFn, "atom") || strings.Contains(lowFn, "kml")) {
					prims["xml-feed-namespaces"] = true
				}

			default:
				if expr, isE := n.(ast.Expr); isE {
					if lit, ok := evalStringConstOrLit(pp, expr); ok {
						lowL := strings.ToLower(lit)
						if (ep.Kind == "htmlMode" || ep.OutputShape.InputKind == "html") &&
							(lowL == "tr" || lowL == "<tr" || lowL == "td" || lowL == "<td" || lowL == "dt" || lowL == "<dt" || lowL == "dl" || lowL == "<dl") {
							prims["html-table-kv"] = true
						}
						if strings.Contains(lit, "%.1f%%") || strings.Contains(lit, "%.2f%%") {
							prims["number-format"] = true
						}
						if strings.Contains(lit, "$%.2f") {
							prims["currency-format"] = true
						}
					}
				}
			}
		})

		if detectLocalRecursiveClosure(root) {
			hasRecursiveTreeWalk = true
		}
		if detectGroupByOrDedupeMap(pp, root, prims) {
			// Populates array-group-by / array-dedupe-merge in prims.
		}
		if ep.OutputShape.InputKind == "text" && detectCustomLineParser(root) {
			hasCustomLineStateMachine = true
		}
	}

	if len(ep.InputsRead.HydrationMarkers) > 0 && ep.Kind == "htmlMode" {
		for _, hm := range ep.InputsRead.HydrationMarkers {
			if hm != "application/ld+json" {
				prims["hydration-balanced-json"] = true
			}
		}
	}
	if ep.Kind == "htmlMode" && ep.OutputShape.HasTable && !prims["html-table-kv"] {
		prims["html-select-all"] = true
	}
	// Note: count top-level doc return branches only on root node (nodes[0]) so helper returns don't inflate docReturnBranches!
	rootDocReturns := 0
	if len(nodes) > 0 {
		rootDocReturns = countNonNilDocReturns(nodes[0])
	}
	_ = docReturnBranches
	if hasTypeSwitchArrayAndMap || rootDocReturns >= 2 || hasEnvelopeKeyLoop {
		prims["multi-shape-dispatch"] = true
	}
	if ep.OutputShape.InputKind == "csv" {
		prims["csv-tsv-table"] = true
	}
	if ep.OutputShape.InputKind == "xml" && ep.Kind != "universalEngine" {
		prims["xml-feed-namespaces"] = true
	}

	// Evaluate needs-code conditions.
	if hasStreamingDecoder {
		return "needs-code:streaming-partial-json", []string{}
	}
	if hasGTINCheckDigit {
		return "needs-code:cryptographic-or-checksum", []string{}
	}
	if hasRecursiveTreeWalk {
		return "needs-code:complex-graph-or-state-machine", []string{}
	}
	if hasCustomLineStateMachine {
		return "needs-code:custom-markup-parser", []string{}
	}

	missing := sortedBoolMapKeys(prims)
	if len(missing) == 0 {
		return "already-expressible", []string{}
	}

	primary := missing[0]
	for _, cand := range primaryPrimitivePriority {
		if prims[cand] {
			primary = cand
			break
		}
	}
	return "needs-primitive:" + primary, missing
}

func walkASTWithRangeDepth(node ast.Node, depth int, visit func(ast.Node, int)) {
	if node == nil {
		return
	}
	visit(node, depth)
	nextDepth := depth
	if _, isRange := node.(*ast.RangeStmt); isRange {
		nextDepth = depth + 1
	}
	ast.Inspect(node, func(child ast.Node) bool {
		if child == nil || child == node {
			return true
		}
		if rs, isR := child.(*ast.RangeStmt); isR {
			visit(rs, nextDepth)
			walkASTWithRangeDepth(rs.Key, nextDepth, visit)
			walkASTWithRangeDepth(rs.Value, nextDepth, visit)
			walkASTWithRangeDepth(rs.X, nextDepth, visit)
			walkASTWithRangeDepth(rs.Body, nextDepth+1, visit)
			return false
		}
		visit(child, nextDepth)
		return true
	})
}

func subtreeHasHeadingOrTable(pp *ParsedPackage, body *ast.BlockStmt) bool {
	if body == nil {
		return false
	}
	hit := false
	ast.Inspect(body, func(n ast.Node) bool {
		if hit || n == nil {
			return false
		}
		if ce, ok := n.(*ast.CallExpr); ok {
			low := strings.ToLower(callExprFuncIdentName(ce.Fun))
			if strings.Contains(low, "gfmtable") || strings.Contains(low, "buildtable") {
				hit = true
				return false
			}
		}
		if expr, ok := n.(ast.Expr); ok {
			if lit, okL := evalStringConstOrLit(pp, expr); okL {
				if strings.HasPrefix(lit, "## ") || strings.HasPrefix(lit, "### ") || strings.Contains(lit, "\n## ") || strings.Contains(lit, "\n### ") {
					hit = true
					return false
				}
			}
		}
		return true
	})
	return hit
}

func subtreeHasNumericOrMultiFilterContinue(body *ast.BlockStmt) bool {
	if body == nil {
		return false
	}
	hit := false
	ast.Inspect(body, func(n ast.Node) bool {
		if hit || n == nil {
			return false
		}
		ifs, ok := n.(*ast.IfStmt)
		if !ok {
			return true
		}
		hasContinue := false
		for _, st := range ifs.Body.List {
			if br, okB := st.(*ast.BranchStmt); okB && br.Tok == token.CONTINUE {
				hasContinue = true
			}
		}
		if !hasContinue {
			return true
		}
		// Check if condition uses numeric relational ops (<, <=, >, >=) on non-len/index expressions.
		if bin, okBin := ifs.Cond.(*ast.BinaryExpr); okBin {
			switch bin.Op {
			case token.LSS, token.LEQ, token.GTR, token.GEQ:
				if callExprFuncIdentName(bin.X) != "len" && callExprFuncIdentName(bin.Y) != "len" {
					hit = true
					return false
				}
			}
		}
		return true
	})
	return hit
}

func isJSONDecoderMethod(pp *ParsedPackage, ce *ast.CallExpr) bool {
	sel, ok := ce.Fun.(*ast.SelectorExpr)
	if !ok || pp == nil || pp.TypesInfo == nil {
		return false
	}
	if tv, okT := pp.TypesInfo.Types[sel.X]; okT && tv.Type != nil {
		return strings.Contains(tv.Type.String(), "json.Decoder")
	}
	return false
}

func isTimePkgCall(ce *ast.CallExpr) bool {
	sel, ok := ce.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, okID := sel.X.(*ast.Ident)
	return okID && id.Name == "time"
}

func isNilReturnResult(e ast.Expr) bool {
	if id, ok := e.(*ast.Ident); ok && (id.Name == "nil" || id.Name == "false") {
		return true
	}
	if bl, ok := e.(*ast.BasicLit); ok && (bl.Value == `""` || bl.Value == "``") {
		return true
	}
	return false
}

func countNonNilDocReturns(root ast.Node) int {
	cnt := 0
	ast.Inspect(root, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		if _, isFL := n.(*ast.FuncLit); isFL {
			return false
		}
		if ret, ok := n.(*ast.ReturnStmt); ok && len(ret.Results) > 0 && !isNilReturnResult(ret.Results[0]) {
			cnt++
		}
		return true
	})
	return cnt
}

func subtreeBuildsRowsOrRecords(body *ast.BlockStmt) bool {
	if body == nil {
		return false
	}
	hit := false
	ast.Inspect(body, func(n ast.Node) bool {
		if hit || n == nil {
			return false
		}
		if _, ok := n.(*ast.RangeStmt); ok {
			hit = true
			return false
		}
		return true
	})
	return hit
}

func subtreeLooksUpMapByIdent(body *ast.BlockStmt) bool {
	if body == nil {
		return false
	}
	hit := false
	ast.Inspect(body, func(n ast.Node) bool {
		if hit || n == nil {
			return false
		}
		if idxE, ok := n.(*ast.IndexExpr); ok {
			if _, isID := idxE.Index.(*ast.Ident); isID {
				hit = true
				return false
			}
		}
		return true
	})
	return hit
}

func hasCamelWord(ident string, targets ...string) bool {
	// Split camelCase / snake_case into lowercase words (`wave2dSportsValidHTTPS` -> ["wave2d", "sports", "valid", "https"]).
	var words []string
	start := 0
	for i := 1; i < len(ident); i++ {
		c := ident[i]
		prev := ident[i-1]
		if c == '_' {
			if i > start {
				words = append(words, strings.ToLower(ident[start:i]))
			}
			start = i + 1
			continue
		}
		isUpper := c >= 'A' && c <= 'Z'
		prevLowerOrDigit := (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9')
		nextLower := i+1 < len(ident) && ident[i+1] >= 'a' && ident[i+1] <= 'z'
		prevUpper := prev >= 'A' && prev <= 'Z'
		if (isUpper && prevLowerOrDigit) || (isUpper && prevUpper && nextLower) {
			words = append(words, strings.ToLower(ident[start:i]))
			start = i
		}
	}
	if start < len(ident) {
		words = append(words, strings.ToLower(ident[start:]))
	}
	for _, w := range words {
		for _, t := range targets {
			if w == t {
				return true
			}
		}
	}
	return false
}

func isCSVPkgCall(ce *ast.CallExpr) bool {
	sel, ok := ce.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, okID := sel.X.(*ast.Ident)
	return okID && id.Name == "csv"
}

func argLooksLikeExtractedFieldOrSlice(args []ast.Expr) bool {
	if len(args) == 0 {
		return false
	}
	// e.g. []byte(strField) where strField != raw / rawBody / trimmed
	ce, ok := args[0].(*ast.CallExpr)
	if !ok || len(ce.Args) != 1 {
		return false
	}
	if id, okID := ce.Args[0].(*ast.Ident); okID {
		low := strings.ToLower(id.Name)
		if strings.Contains(low, "raw") || strings.Contains(low, "trim") || strings.Contains(low, "body") || strings.Contains(low, "payload") {
			return false
		}
		return true
	}
	return false
}

func detectLocalRecursiveClosure(root ast.Node) bool {
	// Detects `var walk func(...)` followed by `walk = func(...) { ... walk(...) ... }`.
	funcVarNames := make(map[string]bool)
	ast.Inspect(root, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		if _, isFT := vs.Type.(*ast.FuncType); isFT {
			for _, id := range vs.Names {
				funcVarNames[id.Name] = true
			}
		}
		return true
	})
	if len(funcVarNames) == 0 {
		return false
	}
	recursive := false
	ast.Inspect(root, func(n ast.Node) bool {
		if recursive || n == nil {
			return false
		}
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
			return true
		}
		lhsID, okID := as.Lhs[0].(*ast.Ident)
		fl, okFL := as.Rhs[0].(*ast.FuncLit)
		if !okID || !okFL || !funcVarNames[lhsID.Name] {
			return true
		}
		// Ignore simple JSON-LD @graph flatteners (`pushItem` / `collectLD`) which are standard JSON-LD unwrapping.
		lowName := strings.ToLower(lhsID.Name)
		if strings.Contains(lowName, "ld") || strings.Contains(lowName, "pushitem") {
			return true
		}
		ast.Inspect(fl.Body, func(inner ast.Node) bool {
			if ce, okC := inner.(*ast.CallExpr); okC {
				if cid, okCID := ce.Fun.(*ast.Ident); okCID && cid.Name == lhsID.Name {
					recursive = true
					return false
				}
			}
			return true
		})
		return true
	})
	return recursive
}

func detectGroupByOrDedupeMap(pp *ParsedPackage, root ast.Node, prims map[string]bool) bool {
	found := false
	ast.Inspect(root, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.IncDecStmt:
			// `counts[key]++` -> array-group-by!
			if idxE, ok := x.X.(*ast.IndexExpr); ok && pp != nil && pp.TypesInfo != nil {
				if tv, okT := pp.TypesInfo.Types[idxE.X]; okT && tv.Type != nil {
					if _, isM := tv.Type.Underlying().(*types.Map); isM {
						prims["array-group-by"] = true
						found = true
					}
				}
			}
		case *ast.AssignStmt:
			if len(x.Lhs) == 1 && len(x.Rhs) == 1 {
				if idxE, ok := x.Lhs[0].(*ast.IndexExpr); ok && pp != nil && pp.TypesInfo != nil {
					if tv, okT := pp.TypesInfo.Types[idxE.X]; okT && tv.Type != nil {
						if mt, isM := tv.Type.Underlying().(*types.Map); isM {
							elemStr := mt.Elem().String()
							if strings.HasPrefix(elemStr, "[]") {
								prims["array-group-by"] = true
								found = true
							} else if elemStr == "bool" {
								if id, okID := idxE.X.(*ast.Ident); okID {
									low := strings.ToLower(id.Name)
									if !strings.Contains(low, "link") && !strings.Contains(low, "url") && !strings.Contains(low, "img") {
										prims["array-dedupe-merge"] = true
										found = true
									}
								}
							}
						}
					}
				}
			}
		}
		return true
	})
	return found
}

func detectCustomLineParser(root ast.Node) bool {
	// Checks if a text formatter splits lines and tracks multi-line state flags.
	splitsLines := false
	boolAssignsInLoop := 0
	ast.Inspect(root, func(n ast.Node) bool {
		if ce, ok := n.(*ast.CallExpr); ok && callExprFuncIdentName(ce.Fun) == "Split" {
			splitsLines = true
		}
		if rs, ok := n.(*ast.RangeStmt); ok {
			ast.Inspect(rs.Body, func(in ast.Node) bool {
				if as, okA := in.(*ast.AssignStmt); okA && as.Tok == token.ASSIGN {
					for _, rhs := range as.Rhs {
						if id, okID := rhs.(*ast.Ident); okID && (id.Name == "true" || id.Name == "false") {
							boolAssignsInLoop++
						}
					}
				}
				return true
			})
		}
		return true
	})
	return splitsLines && boolAssignsInLoop >= 2
}

func computeBehavioralSignature(ep *EntryPoint) string {
	if ep.NoOpCompanionStub {
		return fmt.Sprintf("%s:%s->noop-companion-stub", ep.Kind, ep.OutputShape.InputKind)
	}
	var parts []string
	if ep.OutputShape.HasTitle {
		parts = append(parts, "title")
	}
	if ep.OutputShape.HasMetadataFields {
		parts = append(parts, "meta")
	}
	if ep.OutputShape.HasBullets {
		parts = append(parts, "bullets")
	}
	if ep.OutputShape.HasTable {
		parts = append(parts, "table")
	}
	if ep.OutputShape.HasSections {
		parts = append(parts, "sections")
	}
	if ep.OutputShape.HasLinks {
		parts = append(parts, "links")
	}
	if ep.OutputShape.HasStructuredRecords {
		parts = append(parts, "records")
	}
	if len(parts) == 0 {
		parts = append(parts, "prose")
	}
	srcFlavor := ep.OutputShape.InputKind
	if ep.Kind == "htmlMode" {
		hasLD := len(ep.InputsRead.JSONLdTypes) > 0
		hasHyd := false
		for _, hm := range ep.InputsRead.HydrationMarkers {
			if hm != "application/ld+json" {
				hasHyd = true
			}
		}
		switch {
		case hasLD && hasHyd:
			srcFlavor = "html[jsonld+hydration+dom]"
		case hasLD:
			srcFlavor = "html[jsonld+dom]"
		case hasHyd:
			srcFlavor = "html[hydration+dom]"
		default:
			srcFlavor = "html[dom]"
		}
	}
	return fmt.Sprintf("%s:%s->%s", ep.Kind, srcFlavor, strings.Join(parts, "+"))
}

// ComputeTopMissingPrimitives ranks the Top 20 missing cross-compatible DSL primitives
// and computes both individual unlock counts and a greedy set-cover cumulative unlock curve.
func ComputeTopMissingPrimitives(entryPoints []*EntryPoint, combinedRoutes RouteBreakdown) []PrimitiveUnlockRank {
	type primStat struct {
		name           string
		fmtRequiring   int
		routeRequiring int
		soloFmt        int
		soloRoutes     int
		examples       []string
	}
	stats := make(map[string]*primStat)
	getStat := func(p string) *primStat {
		st, ok := stats[p]
		if !ok {
			st = &primStat{name: p}
			stats[p] = st
		}
		return st
	}

	var candidates []*EntryPoint
	totalUnlockableFmt := 0
	totalUnlockableRoutes := 0
	baseAlreadyFmt := 0
	baseAlreadyRoutes := combinedRoutes.PureData

	for _, ep := range entryPoints {
		if strings.HasPrefix(ep.Expressibility, "needs-code:") {
			continue
		}
		totalUnlockableFmt++
		totalUnlockableRoutes += ep.RouteCount
		if ep.Expressibility == "already-expressible" {
			baseAlreadyFmt++
			baseAlreadyRoutes += ep.RouteCount
			continue
		}
		candidates = append(candidates, ep)
		for _, p := range ep.MissingPrimitives {
			st := getStat(p)
			st.fmtRequiring++
			st.routeRequiring += ep.RouteCount
			if len(st.examples) < 4 {
				st.examples = append(st.examples, ep.ID)
			}
		}
		if len(ep.MissingPrimitives) == 1 {
			st := getStat(ep.MissingPrimitives[0])
			st.soloFmt++
			st.soloRoutes += ep.RouteCount
		}
	}

	allPrims := make([]*primStat, 0, len(stats))
	for _, st := range stats {
		sort.Strings(st.examples)
		allPrims = append(allPrims, st)
	}
	// Sort by routesRequiring desc, then formattersRequiring desc, then name asc.
	sort.Slice(allPrims, func(i, j int) bool {
		if allPrims[i].routeRequiring != allPrims[j].routeRequiring {
			return allPrims[i].routeRequiring > allPrims[j].routeRequiring
		}
		if allPrims[i].fmtRequiring != allPrims[j].fmtRequiring {
			return allPrims[i].fmtRequiring > allPrims[j].fmtRequiring
		}
		return allPrims[i].name < allPrims[j].name
	})

	limit := 20
	if len(allPrims) < limit {
		limit = len(allPrims)
	}

	// Compute cumulative unlock curve as primitives 1..k are added in rank order.
	enabled := make(map[string]bool)
	totalRouteDenom := combinedRoutes.Total
	totalFmtDenom := len(entryPoints)

	out := make([]PrimitiveUnlockRank, 0, limit)
	for i := 0; i < limit; i++ {
		st := allPrims[i]
		enabled[st.name] = true

		unlockedFmt := baseAlreadyFmt
		unlockedRoutes := baseAlreadyRoutes
		for _, ep := range candidates {
			allMet := true
			for _, req := range ep.MissingPrimitives {
				if !enabled[req] {
					allMet = false
					break
				}
			}
			if allMet {
				unlockedFmt++
				unlockedRoutes += ep.RouteCount
			}
		}

		out = append(out, PrimitiveUnlockRank{
			Rank:                           i + 1,
			Primitive:                      st.name,
			Description:                    primitiveDescriptions[st.name],
			FormattersRequiring:            st.fmtRequiring,
			RoutesRequiring:                st.routeRequiring,
			SoloUnlockFormatters:           st.soloFmt,
			SoloUnlockRoutes:               st.soloRoutes,
			CumulativeStep:                 i + 1,
			CumulativeUnlockedFormatters:   unlockedFmt,
			CumulativeUnlockedFormatterPct: roundPct(unlockedFmt, totalFmtDenom),
			CumulativeUnlockedRoutes:       unlockedRoutes,
			CumulativeUnlockedRoutePct:     roundPct(unlockedRoutes, totalRouteDenom),
			ExampleEntryPoints:             st.examples,
		})
	}
	return out
}
