package dsl

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestDecodeAuthoredSpecKeepsDefaultsUnmerged(t *testing.T) {
	raw := []byte(`{"defaults":{"source":{"kind":"json"},"emit":{"bullets":[{"label":"Id","template":"{id}"}]}},` +
		`"variants":[{"when":{"hasPath":"a"},"extract":{"emit":{"titleTemplate":"A"}}},` +
		`{"when":{"hasPath":"b"},"extract":{"emit":{"titleTemplate":"B"}}}]}`)
	authored, err := DecodeAuthoredSpec(raw)
	if err != nil {
		t.Fatal(err)
	}
	if authored.Defaults == nil || authored.Defaults.Emit == nil || len(authored.Defaults.Emit.Bullets) != 1 {
		t.Fatalf("defaults must stay on the authored spec: %+v", authored.Defaults)
	}
	for i, v := range authored.Variants {
		if len(v.Spec.Emit.Bullets) != 0 || v.Spec.Source.Kind != "" {
			t.Fatalf("variant %d must hold only what was written in it: %+v", i, v.Spec)
		}
	}
	var resolved Spec
	if err := json.Unmarshal(raw, &resolved); err != nil {
		t.Fatal(err)
	}
	if resolved.Defaults != nil || len(resolved.Variants[1].Spec.Emit.Bullets) != 1 {
		t.Fatalf("the runtime spec still merges defaults: %+v", resolved)
	}

	l := &LazySpec{}
	if err := l.UnmarshalJSON(raw); err != nil {
		t.Fatal(err)
	}
	if got, _ := l.AuthoredJSON(); !bytes.Equal(got, raw) {
		t.Fatalf("AuthoredJSON must return the manifest bytes, got %s", got)
	}
	pinned := NewLazySpec(resolved)
	if got, err := pinned.AuthoredJSON(); err != nil || !bytes.Contains(got, []byte(`"Id"`)) {
		t.Fatalf("a pinned spec reports its decoded form: %s %v", got, err)
	}
}

// FuzzDecodeAuthoredSpec checks that the authored decode never panics, never expands its input (it only reads
// what is written), and is the runtime decode whenever the spec has no top-level `defaults`.
func FuzzDecodeAuthoredSpec(f *testing.F) {
	f.Add([]byte(`{"source":{"kind":"json"},"emit":{"titleTemplate":"T"}}`))
	f.Add([]byte(`{"defaults":{"vars":{"a":{"literal":"x"}}},"variants":[{"when":{"hasPath":"a"},"extract":{"emit":{"titleTemplate":"{a}"}}}]}`))
	f.Add([]byte(`{"variants":[{"when":{},"extract":{"defaults":{"emit":{"titleTemplate":"N"}},"source":{"kind":"json"}}}]}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 64<<10 {
			return
		}
		authored, aErr := DecodeAuthoredSpec(b)
		var resolved Spec
		rErr := resolved.UnmarshalJSON(b)
		if aErr != nil || rErr != nil {
			return
		}
		out, err := json.Marshal(authored)
		if err != nil {
			t.Fatal(err)
		}
		if len(out) > MaxDefaultsExpandedBytes {
			t.Fatalf("authored decode grew to %d bytes", len(out))
		}
		if authored.Defaults == nil && !reflect.DeepEqual(*authored, resolved) {
			t.Fatalf("without defaults the authored and runtime decodes must match")
		}
	})
}
