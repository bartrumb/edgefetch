package extract

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// maxGoFormatters may only go down: a new adapter describes its site with rules.
const maxGoFormatters = 14

// The adapter compiler (hub/scripts) accepts exactly the names that the two switches know, and every name is in use.
func TestGoFormatterNamesMatchTheCompiler(t *testing.T) {
	compiler, err := os.ReadFile(filepath.Join("..", "..", "hub", "scripts", "adapter-schema-and-docs.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	table, err := os.ReadFile("go_formatters.go")
	if err != nil {
		t.Fatal(err)
	}
	names := func(src []byte, block, item string) []string {
		body := regexp.MustCompile(block).FindSubmatch(src)
		if body == nil {
			t.Fatalf("%q not found", block)
		}
		var out []string
		for _, m := range regexp.MustCompile(item).FindAllSubmatch(body[1], -1) {
			out = append(out, string(m[1]))
		}
		slices.Sort(out)
		return out
	}

	used := map[bool][]string{}
	for _, m := range loadRegistry().manifests {
		for _, r := range m.Routes {
			if name, ok := strings.CutPrefix(r.Uses, goFormatterPrefix); ok {
				used[false] = append(used[false], name)
			}
		}
		for _, r := range m.HTMLRoutes {
			if name, ok := strings.CutPrefix(r.Uses, goFormatterPrefix); ok {
				used[true] = append(used[true], name)
			}
		}
	}

	total := 0
	for _, c := range []struct{ goFunc, jsSet string }{
		{"goTwinFormatter", "GO_TWIN_FORMATTERS"},
		{"goPageReader", "GO_PAGE_READERS"},
	} {
		goNames := names(table, `(?s)func `+c.goFunc+`\(.*?\{(.*?)\n\}`, `case "([a-z0-9_]+)":`)
		jsNames := names(compiler, `(?s)export const `+c.jsSet+` = new Set\(\[(.*?)\]\)`, `'([a-z0-9_]+)'`)
		total += len(goNames)
		if len(goNames) == 0 || !slices.Equal(goNames, jsNames) {
			t.Errorf("%s knows %v, %s lists %v", c.goFunc, goNames, c.jsSet, jsNames)
		}
		inUse := used[c.goFunc == "goPageReader"]
		slices.Sort(inUse)
		if inUse = slices.Compact(inUse); !slices.Equal(goNames, inUse) {
			t.Errorf("%s knows %v, the adapters use %v", c.goFunc, goNames, inUse)
		}
	}
	if total > maxGoFormatters {
		t.Errorf("%d Go formatters, at most %d", total, maxGoFormatters)
	}
}
