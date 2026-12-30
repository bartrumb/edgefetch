package adaptercompile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const repo = "../.."

// repositoryAdapters returns every adapter of the repository. Go cannot read YAML, so they come from compiled.json.
var repositoryAdapters = sync.OnceValues(func() ([]File, error) {
	raw, err := os.ReadFile(filepath.Join(repo, "internal/extract/manifests/compiled.json"))
	if err != nil {
		return nil, err
	}
	var compiled struct{ Manifests []rawJSON }
	if err := json.Unmarshal(raw, &compiled); err != nil {
		return nil, err
	}
	var files []File
	for _, m := range compiled.Manifests {
		var name struct{ ID, Category string }
		if err := json.Unmarshal(m, &name); err != nil {
			return nil, err
		}
		label := "adapters/" + name.Category + "/" + name.ID + "/adapter.yaml"
		files = append(files, File{Label: label, Path: "internal/extract/" + label, Category: name.Category, ID: name.ID, Manifest: m})
	}
	return files, nil
})

func adapters(t *testing.T) []File {
	t.Helper()
	files, err := repositoryAdapters()
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 442 {
		t.Fatalf("found %d adapters, want at least 442", len(files))
	}
	return files
}

func currentSchema(t *testing.T) schemaChecker {
	t.Helper()
	f, err := readFormatters(repo)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := buildSchema(f)
	if err != nil {
		t.Fatal(err)
	}
	return newSchemaChecker(t, raw)
}

var repositoryFormatters = sync.OnceValues(func() (formatters, error) {
	return readFormatters(repo)
})

// check returns what the compiler says about one manifest.
func check(f File) string {
	fmts, err := repositoryFormatters()
	if err != nil {
		panic(err)
	}
	p := &problems{file: f}
	p.checkManifest(repo, fmts, &extract.ManifestClaims{})
	return strings.Join(p.lines(), "\n")
}

func TestEveryAdapterCompiles(t *testing.T) {
	files := adapters(t)
	want, err := os.ReadFile(filepath.Join(repo, "internal/extract/manifests/compiled.json"))
	if err != nil {
		t.Fatal(err)
	}
	reversed := slices.Clone(files)
	slices.Reverse(reversed)
	outputs, err := Compile(repo, repo, Input{Adapters: reversed})
	if err != nil {
		t.Fatal(err)
	}
	readmes := 0
	for _, o := range outputs {
		if o.Path == "internal/extract/manifests/compiled.json" && string(o.Content) != strings.ReplaceAll(string(want), "\r\n", "\n") {
			t.Error("compiled.json does not keep the order and the bytes of the manifests")
		}
		if strings.HasSuffix(o.Path, "/README.md") {
			readmes++
		}
	}
	if readmes != len(files) {
		t.Errorf("generated %d READMEs for %d adapters", readmes, len(files))
	}
}

// An editor that reads the schema and the compiler must come to the same answer.
func TestSchemaAndCompilerAgree(t *testing.T) {
	schema := currentSchema(t)
	changes := map[string]func(map[string]any){
		"unknown key":          func(m map[string]any) { m["unknownExtraTopKey"] = true },
		"unknown nested key":   addUnknownMatchKey,
		"domains is a text":    func(m map[string]any) { m["domains"] = "example.com" },
		"interval is a text":   func(m map[string]any) { m["min_interval_ms"] = "1000" },
		"no id":                func(m map[string]any) { delete(m, "id") },
		"no domains":           func(m map[string]any) { delete(m, "domains") },
		"unknown category":     func(m map[string]any) { m["category"] = "invalid-category-name" },
		"uses has no kind":     useGo("bad_target_no_namespace"),
		"uses does not exist":  useGo("legacy/nonexistent_formatter_xyz"),
		"uses without a cause": useGo("engines/schema-org"),
	}
	files := adapters(t)
	for _, f := range files {
		t.Run(f.ID, func(t *testing.T) {
			t.Parallel()
			subSchema := schemaChecker{t: t, root: schema.root}
			var original any
			if err := json.Unmarshal(f.Manifest, &original); err != nil {
				t.Fatal(err)
			}
			if bad := subSchema.errors(subSchema.root, original, ""); len(bad) > 0 {
				t.Errorf("the schema refuses %s: %v", f.ID, bad[0])
			}
			if bad := check(f); bad != "" {
				t.Errorf("the compiler refuses %s", bad)
			}
			for name, change := range changes {
				var m map[string]any
				if err := json.Unmarshal(f.Manifest, &m); err != nil {
					t.Fatal(err)
				}
				change(m)
				changed := f
				changed.Manifest, _ = json.Marshal(m)
				if len(subSchema.errors(subSchema.root, any(m), "")) == 0 {
					t.Errorf("%s, %s: the schema accepts it", f.ID, name)
				}
				if check(changed) == "" {
					t.Errorf("%s, %s: the compiler accepts it", f.ID, name)
				}
			}
		})
	}
}

// useGo replaces what the manifest extracts by one route with `uses:` and no justification.
func useGo(uses string) func(map[string]any) {
	return func(m map[string]any) {
		for _, k := range words("match twin extract dslV2 uses justification") {
			delete(m, k)
		}
		m["routes"] = []any{map[string]any{
			"match": map[string]any{"pathPrefix": "/items/"},
			"twin":  map[string]any{"fetchUrl": "{requestUrl}", "kind": "json", "accept": "application/json"},
			"uses":  uses,
		}}
	}
}

func addUnknownMatchKey(m map[string]any) {
	parents := append(objectsOf(m["routes"]), objectsOf(m["htmlRoutes"])...)
	for _, parent := range append(parents, m) {
		if match, ok := parent["match"].(map[string]any); ok {
			match["unknownMatchField"] = "bad"
			return
		}
	}
	m["catalog"] = map[string]any{"unknownCatalogField": "bad"}
}

func objectsOf(v any) (out []map[string]any) {
	list, _ := v.([]any)
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func TestSchemaReferencesExist(t *testing.T) {
	schema := currentSchema(t)
	if schema.root["$schema"] != "https://json-schema.org/draft/2020-12/schema" || schema.root["additionalProperties"] != false {
		t.Errorf("$schema is %v and additionalProperties %v", schema.root["$schema"], schema.root["additionalProperties"])
	}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			if ref, ok := v["$ref"].(string); ok {
				schema.resolve(ref)
			}
			for _, item := range v {
				walk(item)
			}
		case []any:
			for _, item := range v {
				walk(item)
			}
		}
	}
	walk(schema.root)
}
