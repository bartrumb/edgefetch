package extract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Built-in HTML modes register on first registry use, not in init(): a lookup must find them with no prior setup.
func TestBuiltinHTMLModesResolveOnFirstLookup(t *testing.T) {
	for _, mode := range []string{"wild_apricot_html", "costco_sams_club_html", "lemmy_html"} {
		if getExternalHTMLModeLazy(mode) == nil {
			t.Errorf("built-in HTML mode %q not registered on first lookup", mode)
		}
	}
}

// A later registration still overrides a built-in (built-ins are registered first, as with init()).
func TestExternalRegistrationOverridesBuiltinHTMLMode(t *testing.T) {
	const mode = "wild_apricot_html"
	orig := getExternalHTMLModeLazy(mode)
	defer registerExternalHTMLModeLazyBuiltin(mode, orig)
	called := false
	RegisterExternalHTMLModeLazy(mode, func(string, string, func() string, string) *DeclarativePostFetchResult {
		called = true
		return nil
	})
	if fn := getExternalHTMLModeLazy(mode); fn == nil {
		t.Fatal("override lost")
	} else {
		fn("", "", func() string { return "" }, "")
	}
	if !called {
		t.Fatal("later RegisterExternalHTMLModeLazy did not override the built-in mode")
	}
}

// Package init() in internal/extract keeps every function it references alive in every binary that imports the
// package. Registering HTML modes there made a WASM build that only sanitizes Markdown carry ~6 MB (gzip) of
// extractors, which is what keeps the hub over Cloudflare's free-plan size limit. Register lazily instead
// (ensureBuiltinHTMLModesRegistered).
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
			t.Errorf("%s declares func init(); register lazily via ensureBuiltinHTMLModesRegistered instead", f)
		}
	}
}
