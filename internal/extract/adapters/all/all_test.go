package all

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStaticRegistryZeroInitFunctions(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir(.): %v", err)
	}
	fset := token.NewFileSet()
	parsedFiles := 0
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") || strings.HasSuffix(ent.Name(), "_test.go") {
			continue
		}
		parsedFiles++
		af, pErr := parser.ParseFile(fset, filepath.Clean(ent.Name()), nil, 0)
		if pErr != nil {
			t.Fatalf("ParseFile(%s): %v", ent.Name(), pErr)
		}
		for _, decl := range af.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "init" {
				t.Fatalf("%s defines forbidden func init() — adapters/all must remain 100%% static (LAYOUT-RFC §3.1)", ent.Name())
			}
		}
	}
	if parsedFiles == 0 {
		t.Fatal("expected at least one non-test .go file in internal/extract/adapters/all")
	}
	if _, ok := Lookup("shared/nonexistent"); ok {
		t.Fatal("expected Lookup on unknown formatter to return false")
	}
	if Len() < 0 {
		t.Fatal("unexpected negative registry length")
	}
}
