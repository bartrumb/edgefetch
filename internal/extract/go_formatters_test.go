package extract

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// maxGoFormatters may only go down: a new adapter describes its site with rules.
const maxGoFormatters = 14

// The adapter compiler reads the names from the two switches; every name must be in use.
func TestEveryGoFormatterIsUsed(t *testing.T) {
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
		m.ensureRoutes()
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
	for _, goFunc := range []string{"goTwinFormatter", "goPageReader"} {
		goNames := names(table, `(?s)func `+goFunc+`\(.*?\{(.*?)\n\}`, `case "([a-z0-9_]+)":`)
		total += len(goNames)
		if len(goNames) == 0 {
			t.Errorf("%s knows no names", goFunc)
		}
		inUse := used[goFunc == "goPageReader"]
		slices.Sort(inUse)
		if inUse = slices.Compact(inUse); !slices.Equal(goNames, inUse) {
			t.Errorf("%s knows %v, the adapters use %v", goFunc, goNames, inUse)
		}
	}
	if total > maxGoFormatters {
		t.Errorf("%d Go formatters, at most %d", total, maxGoFormatters)
	}
}
