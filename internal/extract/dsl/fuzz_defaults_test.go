package dsl

import (
	"bytes"
	"encoding/json"
	"testing"
)

// FuzzDSLDefaults drives `defaults` resolution (PRIMITIVES-RFC P10) with arbitrary spec JSON and payloads.
// Invariants: decoding never panics; a decoded spec has no unresolved Defaults; resolution is idempotent
// (re-encoding a resolved spec and decoding it again yields the same JSON); the expanded spec stays within
// MaxDefaultsExpandedBytes; and executing the resolved spec never panics.
func FuzzDSLDefaults(f *testing.F) {
	seeds := []struct{ spec, body string }{
		{`{"defaults":{"source":{"kind":"json"},"emit":{"titleTemplate":"{t}"},"vars":{"t":{"paths":["name"]}}},"variants":[{"when":{"isArray":"a"},"extract":{}},{"when":{"checkRootArray":true},"extract":{"source":{"json":{"wrapRootArrayAs":"a"}}}}]}`, `[{"name":"x"}]`},
		{`{"defaults":{"section":{"limit":2,"itemVars":{"n":{"paths":["n"]}},"columns":[{"header":"N","template":"{n}"}]},"emit":{"sections":[{"arrayPath":"a"}]}},"source":{"kind":"json"},"emit":{"titleTemplate":"T"}}`, `{"a":[{"n":1},{"n":2},{"n":3}]}`},
		{`{"defaults":{"guard":{"requireFields":["a"]}},"source":{"kind":"json"},"emit":{"titleTemplate":"T"},"fallback":{"source":{"kind":"json"},"emit":{"titleTemplate":"F"}}}`, `{"b":1}`},
		{`{"defaults":{"vars":{"x":{"literal":"1"}}},"variants":[{"when":{"hasPath":"a"},"extract":{"defaults":{"vars":{"x":{"literal":"2"}}},"source":{"kind":"json"},"emit":{"titleTemplate":"{x}"}}}]}`, `{"a":1}`},
		{`{"defaults":{"emit":{"recordFields":{"a":"{a}"},"recordTypes":{"a":"int"}}},"source":{"kind":"json"},"vars":{"a":{"paths":["a"]}},"emit":{"titleTemplate":"T"}}`, `{"a":"7"}`},
		{`{"defaults":[],"source":{"kind":"json"}}`, `{}`},
		{`{"defaults":{"collections":{"c":{"arrayPath":"a","limit":1}}},"source":{"kind":"json"},"emit":{"titleTemplate":"T"}}`, `{"a":[1,2]}`},
	}
	for _, s := range seeds {
		f.Add(s.spec, s.body)
	}
	f.Fuzz(func(t *testing.T, specJSON, body string) {
		if len(specJSON) > 1<<14 || len(body) > 1<<16 {
			return
		}
		var s Spec
		if err := json.Unmarshal([]byte(specJSON), &s); err != nil {
			return
		}
		if s.Defaults != nil {
			t.Fatal("decoded spec kept an unresolved defaults block")
		}
		once, err := json.Marshal(s)
		if err != nil {
			t.Fatalf("resolved spec not encodable: %v", err)
		}
		if len(once) > MaxDefaultsExpandedBytes*2 {
			t.Fatalf("resolved spec is %d bytes, over the expansion cap", len(once))
		}
		var again Spec
		if err := json.Unmarshal(once, &again); err != nil {
			t.Fatalf("re-decoding a resolved spec failed: %v", err)
		}
		twice, err := json.Marshal(again)
		if err != nil {
			t.Fatalf("re-encode failed: %v", err)
		}
		if !bytes.Equal(once, twice) {
			t.Fatalf("defaults resolution is not idempotent:\n%s\n%s", once, twice)
		}
		_, _ = Execute(s, Input{Body: body, URL: "https://example.com/"}, ExecuteOptions{})
	})
}
