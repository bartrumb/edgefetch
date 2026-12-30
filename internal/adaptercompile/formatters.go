package adaptercompile

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// formatters lists the Go formatters that `uses: legacy/<name>` can name.
type formatters struct {
	// twins format API answers and pages format HTML pages.
	twins, pages []string
	// functions maps a name to its Go function, and files a function to its file in internal/extract.
	functions, files map[string]string
}

// readFormatters reads the two lists from the switches in internal/extract/go_formatters.go.
func readFormatters(root string) (formatters, error) {
	f := formatters{functions: map[string]string{}, files: map[string]string{}}
	dir := filepath.Join(root, "internal", "extract")
	table, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, "go_formatters.go"), nil, 0)
	if err != nil {
		return f, err
	}
	f.twins = f.readSwitch(table, "goTwinFormatter")
	f.pages = f.readSwitch(table, "goPageReader")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return f, err
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return f, err
		}
		for _, name := range slices.Sorted(maps.Keys(f.functions)) {
			function := f.functions[name]
			if bytes.Contains(src, []byte("\nfunc "+function+"(")) {
				f.files[function] = e.Name()
			}
		}
	}
	return f, nil
}

// readSwitch records each `case "name": return function` of one function and returns the names.
func (f formatters) readSwitch(file *ast.File, function string) []string {
	var names []string
	ast.Inspect(file, func(n ast.Node) bool {
		if fn, ok := n.(*ast.FuncDecl); ok {
			return fn.Name.Name == function
		}
		c, ok := n.(*ast.CaseClause)
		if !ok || len(c.List) != 1 || len(c.Body) != 1 {
			return true
		}
		label, isLiteral := c.List[0].(*ast.BasicLit)
		ret, isReturn := c.Body[0].(*ast.ReturnStmt)
		if !isLiteral || !isReturn || len(ret.Results) != 1 {
			return true
		}
		target, isName := ret.Results[0].(*ast.Ident)
		if name, err := strconv.Unquote(label.Value); isName && err == nil {
			names = append(names, name)
			f.functions[name] = target.Name
		}
		return true
	})
	return names
}
