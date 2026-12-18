package dsl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"sync"
	"testing"
)

func lazySpecJSON(i int) []byte {
	return fmt.Appendf(nil, `{"dsl":2,"source":{"kind":"json","json":{"rootPath":"r%d"}},"vars":{"v":{"path":"a.b"}},"emit":{"titleTemplate":"T%d"}}`, i, i)
}

func decodeLazy(t *testing.T, raw []byte) *LazySpec {
	t.Helper()
	var holder struct {
		Spec *LazySpec `json:"dslV2"`
	}
	if err := json.Unmarshal(append(append([]byte(`{"dslV2":`), raw...), '}'), &holder); err != nil {
		t.Fatalf("unmarshal holder: %v", err)
	}
	if holder.Spec == nil {
		t.Fatal("dslV2 decoded to nil")
	}
	return holder.Spec
}

func TestLazySpecUnmarshalDefersDecodeAndMatchesEagerSpec(t *testing.T) {
	raw := lazySpecJSON(1)
	_, before := LazySpecCacheStats()
	l := decodeLazy(t, raw)
	if _, after := LazySpecCacheStats(); after != before {
		t.Fatalf("UnmarshalJSON decoded the spec (decodes %d -> %d); it must only record bytes", before, after)
	}

	var eager Spec
	if err := json.Unmarshal(raw, &eager); err != nil {
		t.Fatalf("eager decode: %v", err)
	}
	got, err := l.Get()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !reflect.DeepEqual(*got, eager) {
		t.Fatalf("lazy spec differs from eager decode:\n got %+v\nwant %+v", *got, eager)
	}
	if again, _ := l.Get(); again != got {
		t.Fatal("second Get must return the cached decode")
	}

	wantJSON, _ := json.Marshal(&eager)
	gotJSON, err := json.Marshal(l)
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("MarshalJSON must equal marshalling the decoded spec:\n got %s\nwant %s", gotJSON, wantJSON)
	}
}

func TestLazySpecErrorsMatchSpecUnmarshal(t *testing.T) {
	for _, raw := range []string{`{"source":{"kind":5}}`, `{"defaults":{"bogus":{}}}`, `{"defaults":5}`, `[1]`} {
		var eager Spec
		wantErr := eager.UnmarshalJSON([]byte(raw))
		if wantErr == nil {
			t.Fatalf("%s: expected Spec.UnmarshalJSON to fail", raw)
		}
		l := &LazySpec{}
		if err := l.UnmarshalJSON([]byte(raw)); err != nil {
			t.Fatalf("%s: LazySpec.UnmarshalJSON must not fail: %v", raw, err)
		}
		if err := l.Validate(); err == nil || err.Error() != wantErr.Error() {
			t.Fatalf("%s: Validate() = %v, want %v", raw, err, wantErr)
		}
		if l.Spec() != nil {
			t.Fatalf("%s: Spec() must be nil for an undecodable spec", raw)
		}
	}
}

func TestLazySpecNilAndPinned(t *testing.T) {
	var l *LazySpec
	if s, err := l.Get(); s != nil || err != nil {
		t.Fatalf("nil LazySpec Get() = %v, %v", s, err)
	}
	if l.Validate() != nil || l.Spec() != nil {
		t.Fatal("nil LazySpec must validate and return a nil spec")
	}

	p := NewLazySpec(Spec{DSL: 2, Source: SourceSpec{Kind: "text"}})
	old := SetLazySpecCacheCapacity(1)
	defer SetLazySpecCacheCapacity(old)
	first := p.Spec()
	for i := 0; i < 4; i++ { // churn the LRU; a pinned spec is never evicted
		_ = decodeLazy(t, lazySpecJSON(100+i)).Spec()
	}
	if p.Spec() != first || first.Source.Kind != "text" {
		t.Fatal("pinned spec must stay resident and unchanged")
	}
}

func TestLazySpecLRUBoundsResidentSpecs(t *testing.T) {
	old := SetLazySpecCacheCapacity(4)
	defer SetLazySpecCacheCapacity(old)

	specs := make([]*LazySpec, 10)
	for i := range specs {
		specs[i] = decodeLazy(t, lazySpecJSON(i))
	}
	first := make([]*Spec, len(specs))
	for i, l := range specs {
		first[i] = l.Spec()
		if resident, _ := LazySpecCacheStats(); resident > 4 {
			t.Fatalf("resident decoded specs %d exceed capacity 4", resident)
		}
	}
	// specs[0] was evicted: Get re-decodes it into an equal (but new) value.
	_, before := LazySpecCacheStats()
	again := specs[0].Spec()
	if _, after := LazySpecCacheStats(); after != before+1 {
		t.Fatalf("evicted spec should re-decode once (decodes %d -> %d)", before, after)
	}
	if again == first[0] || !reflect.DeepEqual(*again, *first[0]) {
		t.Fatal("re-decoded spec must be a fresh, equal value")
	}
	// specs[9] is resident: Get is a cache hit.
	_, before = LazySpecCacheStats()
	if specs[9].Spec() != first[9] {
		t.Fatal("resident spec must be returned from the cache")
	}
	if _, after := LazySpecCacheStats(); after != before {
		t.Fatal("cache hit must not decode")
	}
}

func TestLazySpecConcurrentGet(t *testing.T) {
	old := SetLazySpecCacheCapacity(3)
	defer SetLazySpecCacheCapacity(old)
	specs := make([]*LazySpec, 8)
	for i := range specs {
		specs[i] = decodeLazy(t, lazySpecJSON(200+i))
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				l := specs[(g+i)%len(specs)]
				s := l.Spec()
				if s == nil || s.Source.JSON == nil || s.Source.JSON.RootPath != fmt.Sprintf("r%d", 200+(g+i)%len(specs)) {
					t.Errorf("goroutine %d: wrong spec %+v", g, s)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}
