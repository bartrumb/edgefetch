package dsl

import (
	"encoding/json"
	"testing"
)

// FuzzDSLNeverGuard decodes arbitrary specs, forces `guard: { never: true }` onto every spec that passes
// ValidateNeverGuard, and runs it over arbitrary bodies and URLs.
// Invariants: no panic; a spec whose own guard has `never: true` never emits, whatever its source, emit block or body;
// ValidateNeverGuard accepts a guard holding only `never` and rejects any other set guard key.
func FuzzDSLNeverGuard(f *testing.F) {
	seeds := []struct{ spec, body, url string }{
		{`{"source":{"kind":"html"},"emit":{"titleTemplate":""}}`, `<html><body><h1>T</h1></body></html>`, "https://example.com/a"},
		{`{"source":{"kind":"json"},"vars":{"t":{"paths":["title"]}},"emit":{"titleTemplate":"{t}","bullets":[{"label":"A","template":"{t}"}]}}`, `{"title":"x"}`, "https://example.com/api?q=1"},
		{`{"source":{"kind":"text","text":{"mode":"plain"}},"emit":{"titleTemplate":"T"}}`, "plain text body", "https://example.com/t.txt"},
		{`{"source":{"kind":"xml","xml":{"mode":"tree"}},"emit":{"titleTemplate":"T"}}`, `<a><b>1</b></a>`, ""},
		{`{"source":{"kind":"delimited","delimited":{"header":true}},"emit":{"titleTemplate":"T"}}`, "a,b\n1,2\n", "https://example.com/x.csv"},
	}
	for _, s := range seeds {
		f.Add(s.spec, s.body, s.url)
	}
	f.Fuzz(func(t *testing.T, specJSON, body, rawURL string) {
		if len(specJSON) > 4096 || len(body) > 1<<16 || len(rawURL) > 2048 {
			return
		}
		var spec Spec
		if err := json.Unmarshal([]byte(specJSON), &spec); err != nil {
			return
		}
		spec.Variants, spec.Fallback = nil, nil
		spec.Guard = &GuardSpec{Never: true}
		if msg := ValidateNeverGuard(spec); msg != "" {
			t.Fatalf("a guard holding only never must validate, got %q", msg)
		}
		if doc, ok := Execute(spec, Input{Body: body, URL: rawURL}, ExecuteOptions{}); ok || doc != nil {
			t.Fatalf("never spec emitted: %+v", doc)
		}
		spec.Guard.RequireAnyProbe = []string{"<"}
		if ValidateNeverGuard(spec) != NeverGuardErrOtherKeys {
			t.Fatal("never with another guard key must be rejected")
		}
	})
}
