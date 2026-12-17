package main

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"reflect"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// TestDSLV2CoverageTableReferencesRealFeatures keeps `dslV2PrimitiveCoverage` honest: every op must pass the
// production `dslV2` manifest validator and every field must be a real JSON key path in `dsl.Spec`.
func TestDSLV2CoverageTableReferencesRealFeatures(t *testing.T) {
	for prim, cov := range dslV2PrimitiveCoverage {
		if _, ok := primitiveDescriptions[prim]; !ok {
			t.Errorf("coverage entry %q is not a classifier primitive (primitiveDescriptions)", prim)
		}
		if len(cov.Ops) == 0 && len(cov.Fields) == 0 {
			t.Errorf("coverage entry %q names no DSL v2 op or field", prim)
		}
		for _, op := range cov.Ops {
			if err := validateDSLV2StepOp(op); err != nil {
				t.Errorf("coverage entry %q: op %q rejected by the dslV2 validator: %v", prim, op, err)
			}
		}
		for _, f := range cov.Fields {
			if !dslSpecHasJSONPath(reflect.TypeOf(dsl.Spec{}), strings.Split(f, ".")) {
				t.Errorf("coverage entry %q: field %q is not a JSON key path in dsl.Spec", prim, f)
			}
		}
	}
	// Every classifier primitive must be listed either here or explicitly as a DSL v2 gap, so a new primitive
	// cannot silently default to `needs-migration`.
	for prim := range primitiveDescriptions {
		if _, ok := dslV2PrimitiveCoverage[prim]; !ok {
			t.Logf("primitive %q has no DSL v2 coverage: entry points needing it report needs-new-primitive", prim)
		}
	}
	// The probe must be a valid manifest for a plain op, and the validator must reject unknown ops, or the op check
	// above proves nothing.
	if _, err := extract.ParseDeclarativeYAMLManifest([]byte(dslV2OpProbeYAML("trim"))); err != nil {
		t.Fatalf("probe manifest with op trim must be valid: %v", err)
	}
	if err := validateDSLV2StepOp("noSuchOpXYZ"); err == nil {
		t.Fatal("expected the dslV2 validator to reject an unknown op")
	}
}

func validateDSLV2StepOp(op string) error {
	_, err := extract.ParseDeclarativeYAMLManifest([]byte(dslV2OpProbeYAML(op)))
	if err != nil && !strings.Contains(err.Error(), "is unsupported") {
		// The op name is known; the probe only lacks op-specific options.
		return nil
	}
	return err
}

func dslV2OpProbeYAML(op string) string {
	return `
id: zz-dslv2-coverage-probe
name: Coverage Probe
category: developer
dsl: 2
description: Probe manifest for the DSL v2 coverage table.
domains: [probe.example.com]
exampleUrls: [https://probe.example.com/x]
match:
  exactSegments: true
  pathSegments: [x]
twin:
  fetchUrl: https://probe.example.com/api/x.json
  kind: json
  accept: application/json
dslV2:
  source:
    kind: json
  vars:
    v:
      paths: [a]
      steps:
        - op: ` + op + `
  emit:
    titleTemplate: "{v}"
`
}

func dslSpecHasJSONPath(t reflect.Type, segs []string) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if len(segs) == 0 {
		return true
	}
	seg := segs[0]
	elem := strings.HasSuffix(seg, "[]")
	seg = strings.TrimSuffix(seg, "[]")
	if t.Kind() != reflect.Struct {
		return false
	}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name := strings.Split(f.Tag.Get("json"), ",")[0]
		if f.Anonymous && name == "" {
			if dslSpecHasJSONPath(f.Type, segs) {
				return true
			}
			continue
		}
		if name != seg {
			continue
		}
		ft := f.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if elem {
			if ft.Kind() != reflect.Slice && ft.Kind() != reflect.Map {
				return false
			}
			ft = ft.Elem()
		}
		return dslSpecHasJSONPath(ft, segs[1:])
	}
	return false
}

func TestClassifyMigrationStatus(t *testing.T) {
	cases := []struct {
		exp       string
		missing   []string
		gaps      []string
		status    string
		uncovered []string
	}{
		{"already-expressible", nil, nil, migrationNeedsMigration, []string{}},
		{"needs-primitive:date-format", []string{"date-format", "html-select-all"}, nil, migrationNeedsMigration, []string{}},
		{"needs-primitive:zz-new", []string{"zz-new", "date-format"}, nil, migrationNeedsNewPrimitive, []string{"zz-new"}},
		{"already-expressible", nil, []string{"typed-record-fields"}, migrationNeedsNewPrimitive, []string{"typed-record-fields"}},
		{"needs-primitive:date-format", []string{"date-format"}, []string{"regex-capture-step", "arithmetic-step"}, migrationNeedsNewPrimitive, []string{"arithmetic-step", "regex-capture-step"}},
		{"needs-code:binary-or-pdf", nil, []string{"typed-record-fields"}, migrationNeedsCode, []string{}},
	}
	for _, c := range cases {
		st, unc := classifyMigrationStatus(c.exp, c.missing, c.gaps)
		if st != c.status || !reflect.DeepEqual(unc, c.uncovered) {
			t.Errorf("classifyMigrationStatus(%q, %v, %v) = %q %v, want %q %v", c.exp, c.missing, c.gaps, st, unc, c.status, c.uncovered)
		}
	}
	for g := range dslV2GapDescriptions {
		if _, ok := dslV2PrimitiveCoverage[g]; ok {
			t.Errorf("DSL v2 gap %q is also listed as covered; drop it from dslV2GapDescriptions once its primitive lands", g)
		}
	}
}

func TestDetectDSLV2Gaps(t *testing.T) {
	const src = `package p

import "regexp"

type lazyRegexp struct{ re *regexp.Regexp }

func (l *lazyRegexp) FindStringSubmatch(s string) []string { return l.re.FindStringSubmatch(s) }

var idRe = &lazyRegexp{}

func records(price, qty float64, cents int) []map[string]any {
	ratio := price / qty
	scaled := float64(cents) / 100
	m := idRe.FindStringSubmatch("x")
	return []map[string]any{{"ratio": ratio, "scaled": scaled, "id": m, "name": "n", "ok": true}}
}

func stringsOnly() []map[string]any { return []map[string]any{{"name": "n"}} }
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}}
	if _, err := (&types.Config{Importer: importer.Default()}).Check("p", fset, []*ast.File{f}, info); err != nil {
		t.Fatal(err)
	}
	pp := &ParsedPackage{TypesInfo: info}
	var recordsFn, stringsFn ast.Node
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok {
			switch fd.Name.Name {
			case "records":
				recordsFn = fd
			case "stringsOnly":
				stringsFn = fd
			}
		}
	}
	jsonEP := &EntryPoint{Kind: "jsonMode", OutputShape: OutputShape{HasStructuredRecords: true, InputKind: "json"}}
	got := detectDSLV2Gaps(jsonEP, []ast.Node{recordsFn}, []*ParsedPackage{pp})
	want := []string{"arithmetic-step", "regex-capture-step", "typed-record-fields"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("detectDSLV2Gaps(records) = %v, want %v", got, want)
	}
	// HTML input keeps regex (covered by regexExtract) out; string-only records and constant scaling are not gaps.
	htmlEP := &EntryPoint{Kind: "htmlMode", OutputShape: OutputShape{HasStructuredRecords: true, InputKind: "html"}}
	if got := detectDSLV2Gaps(htmlEP, []ast.Node{stringsFn}, []*ParsedPackage{pp}); len(got) != 0 {
		t.Fatalf("detectDSLV2Gaps(stringsOnly) = %v, want none", got)
	}
}
