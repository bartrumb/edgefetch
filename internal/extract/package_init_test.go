package extract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The linker keeps every function that a package's init() mentions, in every binary that imports the package. An init()
// naming the formatters would add megabytes to a WASM build that only sanitizes Markdown, and the hub has to fit
// Cloudflare's size limit. goTwinFormatter and goPageReader name them inside a switch instead.
func TestExtractPackageHasNoInitFunctions(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), "\nfunc init() {") {
			t.Errorf("%s declares func init(); look functions up in a switch instead", f)
		}
	}
}
