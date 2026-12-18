package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const modulePrefix = "github.com/bartrumb/edgefetch/v2/"

// FuncInfo holds parsed AST, type info, source span, and call-graph edges for a Go function or method.
type FuncInfo struct {
	Key           string
	DisplayName   string
	PkgName       string
	PkgRelDir     string
	Name          string
	RecvType      string
	File          string
	StartLine     int
	EndLine       int
	LOC           int
	DocComment    string
	HasDocComment bool
	Decl          *ast.FuncDecl
	BodyNode      ast.Node // Decl.Body, or CaseClause / FuncLit for synthetic inline entries
	TypeObj       *types.Func
	DirectCalls   []string
	CalledBy      []string
	VarRefs       []string
}

// PkgVarInfo records package-level var/const declarations (e.g. wave3* lazy regex vars).
type PkgVarInfo struct {
	Key       string
	PkgName   string
	Name      string
	File      string
	StartLine int
	EndLine   int
	LOC       int
	ValueSpec *ast.ValueSpec
	IsRegex   bool
	RegexPat  string
}

// ParsedPackage holds AST and go/types metadata for one internal package.
type ParsedPackage struct {
	ImportPath string
	RelDir     string
	Name       string
	Files      []*ParsedFile
	TypesPkg   *types.Package
	TypesInfo  *types.Info
}

// ParsedFile holds one parsed Go source file and its raw bytes/line metrics.
type ParsedFile struct {
	RelPath   string
	BaseName  string
	AST       *ast.File
	RawBytes  []byte
	LineCount int
	FuncCount int
}

// CodebaseIndex holds the parsed ASTs, type info, call graph, and package stats for extract + catalog.
type CodebaseIndex struct {
	RepoRoot     string
	Fset         *token.FileSet
	Packages     map[string]*ParsedPackage
	Funcs        map[string]*FuncInfo
	ByTypesFunc  map[*types.Func]*FuncInfo
	SortedFuncs  []*FuncInfo
	Vars         map[string]*PkgVarInfo
	ByTypesVar   map[*types.Var]*PkgVarInfo
	SortedVars   []*PkgVarInfo
	ExtractStats PackageCodeStats
	CatalogStats PackageCodeStats
	WaveStats    WaveCodeStats
}

type repoImporter struct {
	fset   *token.FileSet
	built  map[string]*types.Package
	stdImp types.Importer
	srcImp types.Importer
}

func (ri *repoImporter) Import(path string) (*types.Package, error) {
	if pkg, ok := ri.built[path]; ok {
		return pkg, nil
	}
	pkg, err := ri.stdImp.Import(path)
	if err == nil {
		return pkg, nil
	}
	if ri.srcImp != nil {
		return ri.srcImp.Import(path)
	}
	return nil, err
}

func hasWasip1OnlyBuildTag(raw []byte) bool {
	lines := bytes.SplitN(raw, []byte("\n"), 12)
	for _, ln := range lines {
		s := strings.TrimSpace(string(ln))
		if s == "//go:build wasip1" || s == "// +build wasip1" {
			return true
		}
	}
	return false
}

func countLinesNormalized(raw []byte) int {
	if len(raw) == 0 {
		return 0
	}
	n := bytes.Count(raw, []byte("\n"))
	if raw[len(raw)-1] != '\n' {
		n++
	}
	return n
}

func receiverTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return receiverTypeName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return receiverTypeName(t.X)
	case *ast.IndexListExpr:
		return receiverTypeName(t.X)
	default:
		return ""
	}
}

func formatFuncKey(pkgName, recvType, name string) (key, display string) {
	short := name
	if recvType != "" {
		short = "(" + recvType + ")." + name
	}
	key = pkgName + "." + short
	if pkgName == "extract" {
		display = short
	} else {
		display = pkgName + "." + short
	}
	return key, display
}

// LoadCodebaseIndex parses and typechecks internal/{classify,politeness,extract,catalog} and builds the full call graph.
func LoadCodebaseIndex(repoRoot string) (*CodebaseIndex, error) {
	fset := token.NewFileSet()
	idx := &CodebaseIndex{
		RepoRoot:    repoRoot,
		Fset:        fset,
		Packages:    make(map[string]*ParsedPackage),
		Funcs:       make(map[string]*FuncInfo),
		ByTypesFunc: make(map[*types.Func]*FuncInfo),
		Vars:        make(map[string]*PkgVarInfo),
		ByTypesVar:  make(map[*types.Var]*PkgVarInfo),
	}

	imp := &repoImporter{
		fset:   fset,
		built:  make(map[string]*types.Package),
		stdImp: importer.Default(),
		srcImp: importer.ForCompiler(fset, "source", nil),
	}

	pkgOrder := []string{
		"internal/classify",
		"internal/politeness",
		"internal/pdftext",
		"internal/extract/dsl",
		"internal/extract/adapters/all",
		"internal/extract",
		"internal/catalog",
	}

	for _, relDir := range pkgOrder {
		absDir := filepath.Join(repoRoot, filepath.FromSlash(relDir))
		entries, err := os.ReadDir(absDir)
		if err != nil {
			return nil, fmt.Errorf("read dir %s: %w", relDir, err)
		}
		var names []string
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			nm := e.Name()
			if !strings.HasSuffix(nm, ".go") || strings.HasSuffix(nm, "_test.go") {
				continue
			}
			names = append(names, nm)
		}
		sort.Strings(names)

		pp := &ParsedPackage{
			ImportPath: modulePrefix + relDir,
			RelDir:     relDir,
			TypesInfo: &types.Info{
				Types:      make(map[ast.Expr]types.TypeAndValue),
				Defs:       make(map[*ast.Ident]types.Object),
				Uses:       make(map[*ast.Ident]types.Object),
				Selections: make(map[*ast.SelectorExpr]*types.Selection),
			},
		}

		var astFiles []*ast.File
		for _, nm := range names {
			absFile := filepath.Join(absDir, nm)
			raw, err := os.ReadFile(absFile)
			if err != nil {
				return nil, fmt.Errorf("read %s/%s: %w", relDir, nm, err)
			}
			if hasWasip1OnlyBuildTag(raw) {
				continue
			}
			relPath := relDir + "/" + nm
			af, err := parser.ParseFile(fset, relPath, raw, parser.ParseComments)
			if err != nil {
				return nil, fmt.Errorf("parse %s: %w", relPath, err)
			}
			if pp.Name == "" {
				pp.Name = af.Name.Name
			}
			pf := &ParsedFile{
				RelPath:   relPath,
				BaseName:  nm,
				AST:       af,
				RawBytes:  raw,
				LineCount: countLinesNormalized(raw),
			}
			pp.Files = append(pp.Files, pf)
			astFiles = append(astFiles, af)
		}

		conf := types.Config{
			Importer:                 imp,
			DisableUnusedImportCheck: true,
		}
		tpkg, err := conf.Check(pp.ImportPath, fset, astFiles, pp.TypesInfo)
		if err != nil {
			return nil, fmt.Errorf("typecheck %s: %w", relDir, err)
		}
		pp.TypesPkg = tpkg
		imp.built[pp.ImportPath] = tpkg
		idx.Packages[relDir] = pp
	}

	// Index functions, methods, and package-level vars in internal/extract and internal/catalog.
	targetDirs := []string{"internal/extract", "internal/catalog"}
	for _, relDir := range targetDirs {
		pp := idx.Packages[relDir]
		var pkgStats PackageCodeStats
		pkgStats.Files = len(pp.Files)

		for _, pf := range pp.Files {
			pkgStats.LOC += pf.LineCount
			pkgStats.Bytes += len(pf.RawBytes)
			funcCountInFile := 0

			for _, decl := range pf.AST.Decls {
				switch d := decl.(type) {
				case *ast.FuncDecl:
					funcCountInFile++
					recv := ""
					if d.Recv != nil && len(d.Recv.List) > 0 {
						recv = receiverTypeName(d.Recv.List[0].Type)
					}
					name := d.Name.Name
					// Handle multiple init() functions deterministically using start line suffix when needed.
					startPos := fset.Position(d.Pos())
					endPos := fset.Position(d.End())
					key, disp := formatFuncKey(pp.Name, recv, name)
					if name == "init" && recv == "" {
						key = fmt.Sprintf("%s.init#%s:%d", pp.Name, pf.BaseName, startPos.Line)
						disp = key
					}
					doc := ""
					if d.Doc != nil {
						doc = strings.TrimSpace(strings.ReplaceAll(d.Doc.Text(), "\r\n", "\n"))
					}
					var tobj *types.Func
					if obj, ok := pp.TypesInfo.Defs[d.Name].(*types.Func); ok {
						tobj = obj
					}
					fi := &FuncInfo{
						Key:           key,
						DisplayName:   disp,
						PkgName:       pp.Name,
						PkgRelDir:     relDir,
						Name:          name,
						RecvType:      recv,
						File:          pf.RelPath,
						StartLine:     startPos.Line,
						EndLine:       endPos.Line,
						LOC:           endPos.Line - startPos.Line + 1,
						DocComment:    doc,
						HasDocComment: doc != "",
						Decl:          d,
						BodyNode:      d.Body,
						TypeObj:       tobj,
					}
					idx.Funcs[key] = fi
					if tobj != nil {
						idx.ByTypesFunc[tobj] = fi
					}

				case *ast.GenDecl:
					if d.Tok != token.VAR {
						continue
					}
					for _, spec := range d.Specs {
						vs, ok := spec.(*ast.ValueSpec)
						if !ok {
							continue
						}
						sp := fset.Position(vs.Pos())
						ep := fset.Position(vs.End())
						isRx, rxPat := inspectLazyRegexpSpec(vs)
						for _, ident := range vs.Names {
							if ident.Name == "_" {
								continue
							}
							vKey := pp.Name + "." + ident.Name
							vi := &PkgVarInfo{
								Key:       vKey,
								PkgName:   pp.Name,
								Name:      ident.Name,
								File:      pf.RelPath,
								StartLine: sp.Line,
								EndLine:   ep.Line,
								LOC:       ep.Line - sp.Line + 1,
								ValueSpec: vs,
								IsRegex:   isRx,
								RegexPat:  rxPat,
							}
							idx.Vars[vKey] = vi
							if vobj, okV := pp.TypesInfo.Defs[ident].(*types.Var); okV {
								idx.ByTypesVar[vobj] = vi
							}
						}
					}
				}
			}

			pf.FuncCount = funcCountInFile
			pkgStats.Functions += funcCountInFile

			isExtract := relDir == "internal/extract"
			isCatalog := relDir == "internal/catalog"
			if isExtract && strings.HasPrefix(pf.BaseName, "wave") {
				idx.WaveStats.ExtractWaveFiles++
				idx.WaveStats.ExtractWaveFunctions += pf.FuncCount
				idx.WaveStats.ExtractWaveLOC += pf.LineCount
				idx.WaveStats.ExtractWaveBytes += len(pf.RawBytes)
				idx.WaveStats.PerFile = append(idx.WaveStats.PerFile, WaveFileStat{
					File:      pf.RelPath,
					Functions: pf.FuncCount,
					LOC:       pf.LineCount,
					Bytes:     len(pf.RawBytes),
				})
			} else if isExtract && strings.HasPrefix(pf.BaseName, "round2_") {
				idx.WaveStats.ExtractRound2Files++
				idx.WaveStats.ExtractRound2Funcs += pf.FuncCount
				idx.WaveStats.ExtractRound2LOC += pf.LineCount
				idx.WaveStats.ExtractRound2Bytes += len(pf.RawBytes)
				idx.WaveStats.PerFile = append(idx.WaveStats.PerFile, WaveFileStat{
					File:      pf.RelPath,
					Functions: pf.FuncCount,
					LOC:       pf.LineCount,
					Bytes:     len(pf.RawBytes),
				})
			} else if isCatalog && strings.HasPrefix(pf.BaseName, "wave") {
				idx.WaveStats.CatalogWaveFiles++
				idx.WaveStats.CatalogWaveFunctions += pf.FuncCount
				idx.WaveStats.CatalogWaveLOC += pf.LineCount
				idx.WaveStats.CatalogWaveBytes += len(pf.RawBytes)
				idx.WaveStats.PerFile = append(idx.WaveStats.PerFile, WaveFileStat{
					File:      pf.RelPath,
					Functions: pf.FuncCount,
					LOC:       pf.LineCount,
					Bytes:     len(pf.RawBytes),
				})
			}
		}

		if relDir == "internal/extract" {
			idx.ExtractStats = pkgStats
		} else {
			idx.CatalogStats = pkgStats
		}
	}

	sort.Slice(idx.WaveStats.PerFile, func(i, j int) bool {
		return idx.WaveStats.PerFile[i].File < idx.WaveStats.PerFile[j].File
	})

	// Build call graph edges and package-var reference edges for every function.
	calledBySet := make(map[string]map[string]bool)
	for _, fi := range idx.Funcs {
		if fi.Decl == nil || fi.Decl.Body == nil {
			continue
		}
		pp := idx.Packages[fi.PkgRelDir]
		calls := make(map[string]bool)
		varRefs := make(map[string]bool)

		ast.Inspect(fi.Decl.Body, func(n ast.Node) bool {
			ident, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			obj := pp.TypesInfo.Uses[ident]
			if obj == nil {
				return true
			}
			switch tobj := obj.(type) {
			case *types.Func:
				if target, exists := idx.ByTypesFunc[tobj]; exists && target.Key != fi.Key {
					calls[target.Key] = true
					if calledBySet[target.Key] == nil {
						calledBySet[target.Key] = make(map[string]bool)
					}
					calledBySet[target.Key][fi.Key] = true
				}
			case *types.Var:
				if targetVar, exists := idx.ByTypesVar[tobj]; exists {
					varRefs[targetVar.Key] = true
				}
			}
			return true
		})

		fi.DirectCalls = sortedBoolMapKeys(calls)
		fi.VarRefs = sortedBoolMapKeys(varRefs)
		idx.SortedFuncs = append(idx.SortedFuncs, fi)
	}

	for key, callers := range calledBySet {
		if fi, ok := idx.Funcs[key]; ok {
			fi.CalledBy = sortedBoolMapKeys(callers)
		}
	}

	sort.Slice(idx.SortedFuncs, func(i, j int) bool {
		return idx.SortedFuncs[i].Key < idx.SortedFuncs[j].Key
	})

	for _, vi := range idx.Vars {
		idx.SortedVars = append(idx.SortedVars, vi)
	}
	sort.Slice(idx.SortedVars, func(i, j int) bool {
		return idx.SortedVars[i].Key < idx.SortedVars[j].Key
	})

	return idx, nil
}

func inspectLazyRegexpSpec(vs *ast.ValueSpec) (bool, string) {
	if len(vs.Values) == 0 {
		return false, ""
	}
	ce, ok := vs.Values[0].(*ast.CallExpr)
	if !ok || len(ce.Args) == 0 {
		return false, ""
	}
	fnName := callExprFuncIdentName(ce.Fun)
	if fnName != "newLazyRegexp" && fnName != "MustCompile" {
		return false, ""
	}
	if lit, ok := stringLiteralValue(ce.Args[0]); ok {
		return true, lit
	}
	return true, ""
}

func callExprFuncIdentName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return e.Sel.Name
	default:
		return ""
	}
}

func stringLiteralValue(expr ast.Expr) (string, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			unq, err := unquoteGoString(e.Value)
			if err == nil {
				return unq, true
			}
		}
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			l, okL := stringLiteralValue(e.X)
			r, okR := stringLiteralValue(e.Y)
			if okL && okR {
				return l + r, true
			}
		}
	}
	return "", false
}

func unquoteGoString(raw string) (string, error) {
	if len(raw) >= 2 && raw[0] == '`' && raw[len(raw)-1] == '`' {
		return strings.ReplaceAll(raw[1:len(raw)-1], "\r", ""), nil
	}
	return strconvUnquote(raw)
}

func strconvUnquote(raw string) (string, error) {
	return strconv.Unquote(raw)
}

func sortedBoolMapKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
