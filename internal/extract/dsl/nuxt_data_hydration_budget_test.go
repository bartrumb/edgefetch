package dsl

import (
	"fmt"
	"strings"
	"testing"
)

// nuxtPayloadPage wraps a flat devalue array in the script tag readNuxtDataObjects looks for.
func nuxtPayloadPage(entries ...string) string {
	return `<script id="__NUXT_DATA__" type="application/json">[` + strings.Join(entries, ",") + `]</script>`
}

// nuxtObjectOfRefs is an object whose every key refers to the entry at index target.
func nuxtObjectOfRefs(keys, target int) string {
	var sb strings.Builder
	sb.WriteByte('{')
	for i := 0; i < keys; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb, `"k%03d":%d`, i, target)
	}
	sb.WriteByte('}')
	return sb.String()
}

func countHydratedNodes(v any) int {
	n := 1
	switch tv := v.(type) {
	case map[string]any:
		for _, c := range tv {
			n += countHydratedNodes(c)
		}
	case []any:
		for _, c := range tv {
			n += countHydratedNodes(c)
		}
	}
	return n
}

func TestNuxtDataEntryReferringToItselfReadsAsNil(t *testing.T) {
	objs := readNuxtDataObjects(nuxtPayloadPage(nuxtObjectOfRefs(80, 0)), HTMLNuxtDataSpec{MaxBytes: 900000, MaxObjects: 120})
	if len(objs) != 1 {
		t.Fatalf("want the one object, got %d", len(objs))
	}
	for k, v := range objs[0].(map[string]any) {
		if v != nil {
			t.Fatalf("%s refers back to the object that holds it and must read as nil, got %#v", k, v)
		}
	}
	// Two entries that refer to each other stop the same way.
	objs = readNuxtDataObjects(nuxtPayloadPage(`{"name":2,"peer":1}`, `{"name":3,"peer":0}`, `"a"`, `"b"`), HTMLNuxtDataSpec{})
	if len(objs) != 2 {
		t.Fatalf("want both objects, got %d: %+v", len(objs), objs)
	}
	first := objs[0].(map[string]any)
	peer, _ := first["peer"].(map[string]any)
	if first["name"] != "a" || peer["name"] != "b" || len(peer) != 2 || peer["peer"] != nil {
		t.Fatalf("mutual reference hydrated wrongly: %+v", first)
	}
}

func TestNuxtDataPayloadOverNodeBudgetYieldsNothing(t *testing.T) {
	// No cycle: each of four objects refers 40 times to the next, so the tree has 40^4 leaves from 1 KB of input.
	entries := make([]string, 0, 5)
	for i := 0; i < 4; i++ {
		entries = append(entries, nuxtObjectOfRefs(40, i+1))
	}
	entries = append(entries, `"leaf"`)
	page := nuxtPayloadPage(entries...)
	if objs := readNuxtDataObjects(page, HTMLNuxtDataSpec{MaxBytes: 900000, MaxObjects: 120}); len(objs) != 0 {
		t.Fatalf("a payload over the node budget must yield nothing, got %d objects", len(objs))
	}
	byPath := []string{`{"root":1}`}
	for i := 1; i <= 4; i++ {
		byPath = append(byPath, nuxtObjectOfRefs(40, i+1))
	}
	if objs := readNuxtDataObjects(nuxtPayloadPage(append(byPath, `"leaf"`)...), HTMLNuxtDataSpec{Path: "root", MaxBytes: 900000}); len(objs) != 0 {
		t.Fatalf("a payload over the node budget must yield nothing by path either, got %d objects", len(objs))
	}
	// The same shape inside the budget is read whole.
	small := nuxtPayloadPage(nuxtObjectOfRefs(8, 1), nuxtObjectOfRefs(8, 2), nuxtObjectOfRefs(8, 3), `"leaf"`)
	objs := readNuxtDataObjects(small, HTMLNuxtDataSpec{})
	if len(objs) != 3 {
		t.Fatalf("want 3 objects, got %d", len(objs))
	}
	total := 0
	for _, o := range objs {
		total += countHydratedNodes(o)
	}
	if total != (1+8+64+512)+(1+8+64)+(1+8) {
		t.Fatalf("hydrated %d values", total)
	}
}

func TestNuxtDataCapsKeysOfOneObject(t *testing.T) {
	keys := MaxNuxtDataMapKeys + 50
	objs := readNuxtDataObjects(nuxtPayloadPage(nuxtObjectOfRefs(keys, 1), `"v"`), HTMLNuxtDataSpec{MaxBytes: 900000})
	if len(objs) != 1 {
		t.Fatalf("want 1 object, got %d", len(objs))
	}
	m := objs[0].(map[string]any)
	if len(m) != MaxNuxtDataMapKeys {
		t.Fatalf("want %d keys kept, got %d", MaxNuxtDataMapKeys, len(m))
	}
	if m["k000"] != "v" || m[fmt.Sprintf("k%03d", keys-1)] != nil {
		t.Fatalf("the first keys in sorted order are the ones kept")
	}
}

func BenchmarkNuxtDataSelfReferringObject(b *testing.B) {
	page := nuxtPayloadPage(nuxtObjectOfRefs(80, 0))
	b.ReportAllocs()
	for b.Loop() {
		_ = readNuxtDataObjects(page, HTMLNuxtDataSpec{MaxBytes: 900000, MaxObjects: 120})
	}
}

func BenchmarkNuxtDataPayloadOverNodeBudget(b *testing.B) {
	entries := make([]string, 0, 5)
	for i := 0; i < 4; i++ {
		entries = append(entries, nuxtObjectOfRefs(40, i+1))
	}
	page := nuxtPayloadPage(append(entries, `"leaf"`)...)
	b.ReportAllocs()
	for b.Loop() {
		_ = readNuxtDataObjects(page, HTMLNuxtDataSpec{MaxBytes: 900000, MaxObjects: 120})
	}
}
