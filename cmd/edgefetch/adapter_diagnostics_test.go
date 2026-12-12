package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

func TestAdapterDiagnosticsStartupSwitch(t *testing.T) {
	dir := t.TempDir()
	optOn, optOff := filepath.Join(dir, "on.json"), filepath.Join(dir, "off.json")
	for path, body := range map[string]string{optOn: `{"mode":"worker","adapter_diagnostics":true}`, optOff: `{"mode":"worker"}`} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, env, options string
		args               []string
		want               bool
	}{
		{"default", "", optOff, []string{"version"}, false},
		{"env off", "0", optOff, []string{"version"}, false},
		{"flag last", "", optOff, []string{"version", adapterDiagnosticsFlag}, true},
		{"flag first", "", optOff, []string{adapterDiagnosticsFlag, "version"}, true},
		{"env", "1", optOff, []string{"version"}, true},
		{"add-on option", "", optOn, []string{"version"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extract.SetAdapterDiagnosticsObserver(nil)
			t.Cleanup(func() { extract.SetAdapterDiagnosticsObserver(nil) })
			var out, errBuf bytes.Buffer
			rc := runMain(context.Background(), append([]string{"edgefetch"}, tc.args...), &out, &errBuf, mainDeps{
				getenv: func(k string) string {
					if k == "EDGEFETCH_ADAPTER_DIAGNOSTICS" {
						return tc.env
					}
					return ""
				},
				haPath: tc.options,
			})
			if rc != 0 || !strings.Contains(out.String(), "edgefetch ") {
				t.Fatalf("version must still work, rc=%d stdout=%q stderr=%q", rc, out.String(), errBuf.String())
			}
			extract.ApplyDeclarativeHTMLExtractor("<h1>T</h1><p>redesigned page</p>", "https://pubmed.ncbi.nlm.nih.gov/123/?token=SECRET", "", nil)
			log := errBuf.String()
			if got := strings.Contains(log, `"msg":"adapter_diagnostic"`) && strings.Contains(log, "generic_fallback"); got != tc.want {
				t.Fatalf("logged=%v, want %v: %q", got, tc.want, log)
			}
			if strings.Contains(log, "SECRET") || strings.Contains(log, "/123") {
				t.Fatalf("the log must hold the host only: %q", log)
			}
		})
	}
}
