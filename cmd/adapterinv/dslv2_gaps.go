package main

import (
	"go/ast"
	"go/token"
	"go/types"
	"sort"
	"strings"
)

// dslV2GapDescriptions names capabilities that DSL v2 (`dsl: 2`) lacks today and that the classifier's DSL v1
// primitive vocabulary (`primitiveDescriptions`) does not name, keyed after the `docs/dsl/PRIMITIVES-RFC.md` proposal
// that would add them. They are never in `dslV2PrimitiveCoverage` until that proposal lands, so an entry point that
// needs one reports `needs-new-primitive`.
var dslV2GapDescriptions = map[string]string{
	"typed-record-fields": "Structured Records with number, bool, array, or object values; DSL v2 `recordFields` are string templates only (RFC P1)",
	"regex-capture-step":  "Regex capture or replace on a JSON/text/XML value; DSL v2 `regexExtract` reads the raw HTML body only (RFC P2 `regex`)",
	"arithmetic-step":     "Arithmetic between two computed numbers (ratios, differences, sums); DSL v2 formatters only scale by a constant (RFC P2 `math`)",
}

// detectDSLV2Gaps reports the `dslV2GapDescriptions` capabilities that an entry point's reachable Go code uses.
func detectDSLV2Gaps(ep *EntryPoint, nodes []ast.Node, pkgs []*ParsedPackage) []string {
	gaps := map[string]bool{}
	htmlInput := ep.Kind == "htmlMode" || ep.OutputShape.InputKind == "html"
	for i, root := range nodes {
		if i >= len(pkgs) {
			break
		}
		pp := pkgs[i]
		if root == nil || pp == nil || pp.TypesInfo == nil {
			continue
		}
		info := pp.TypesInfo
		ast.Inspect(root, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CompositeLit:
				if ep.OutputShape.HasStructuredRecords && isStringKeyedAnyMap(info.TypeOf(x)) {
					for _, el := range x.Elts {
						if kv, ok := el.(*ast.KeyValueExpr); ok && isTypedRecordValue(info, kv.Value) {
							gaps["typed-record-fields"] = true
						}
					}
				}
			case *ast.AssignStmt:
				if ep.OutputShape.HasStructuredRecords && len(x.Lhs) == len(x.Rhs) {
					for j, lhs := range x.Lhs {
						if ix, ok := lhs.(*ast.IndexExpr); ok && isStringKeyedAnyMap(info.TypeOf(ix.X)) && isTypedRecordValue(info, x.Rhs[j]) {
							gaps["typed-record-fields"] = true
						}
					}
				}
			case *ast.CallExpr:
				if !htmlInput && isRegexpValueCall(info, x) {
					gaps["regex-capture-step"] = true
				}
			case *ast.BinaryExpr:
				if isComputedFloatArithmetic(info, x) {
					gaps["arithmetic-step"] = true
				}
			}
			return true
		})
	}
	out := make([]string, 0, len(gaps))
	for g := range gaps {
		out = append(out, g)
	}
	sort.Strings(out)
	return out
}

// isStringKeyedAnyMap reports `map[string]any` (the Records element type).
func isStringKeyedAnyMap(t types.Type) bool {
	if t == nil {
		return false
	}
	m, ok := t.Underlying().(*types.Map)
	if !ok {
		return false
	}
	k, okK := m.Key().Underlying().(*types.Basic)
	iface, okV := m.Elem().Underlying().(*types.Interface)
	return okK && k.Kind() == types.String && okV && iface.Empty()
}

// isTypedRecordValue reports a record value that a string template cannot produce: a number, a bool, a slice, an
// array, or a map. `nil`, strings, and interface-typed values are not counted.
func isTypedRecordValue(info *types.Info, e ast.Expr) bool {
	t := info.TypeOf(e)
	if t == nil {
		return false
	}
	switch u := t.Underlying().(type) {
	case *types.Basic:
		return u.Info()&(types.IsNumeric|types.IsBoolean) != 0
	case *types.Slice, *types.Map, *types.Array:
		return true
	}
	return false
}

var regexpValueMethods = map[string]bool{
	"FindStringSubmatch": true, "FindAllStringSubmatch": true, "FindString": true, "FindAllString": true,
	"ReplaceAllString": true, "ReplaceAllStringFunc": true, "ReplaceAllLiteralString": true,
}

// isRegexpValueCall reports a capture/replace method call on a regular expression value.
func isRegexpValueCall(info *types.Info, call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !regexpValueMethods[sel.Sel.Name] {
		return false
	}
	t := info.TypeOf(sel.X)
	if t == nil {
		return false
	}
	if p, okP := t.(*types.Pointer); okP {
		t = p.Elem()
	}
	named, okN := t.(*types.Named)
	if !okN || named.Obj().Pkg() == nil {
		return false
	}
	// `regexp.Regexp`, or the repo's compile-on-first-use wrappers (`extract.lazyRegexp`, `catalog.lazyRegexp`).
	return strings.HasSuffix(strings.ToLower(named.Obj().Name()), "regexp")
}

// isComputedFloatArithmetic reports `a op b` on floats where neither side is a constant. Scaling by a constant
// (`cents / 100`) is covered by `formatCurrency.scale` / `formatNumber`, so it is not a gap.
func isComputedFloatArithmetic(info *types.Info, b *ast.BinaryExpr) bool {
	switch b.Op {
	case token.ADD, token.SUB, token.MUL, token.QUO:
	default:
		return false
	}
	tv, ok := info.Types[b]
	if !ok || tv.Value != nil || tv.Type == nil {
		return false
	}
	basic, okB := tv.Type.Underlying().(*types.Basic)
	if !okB || basic.Info()&types.IsFloat == 0 {
		return false
	}
	for _, side := range []ast.Expr{b.X, b.Y} {
		if stv, okS := info.Types[side]; okS && stv.Value != nil {
			return false
		}
	}
	return true
}
