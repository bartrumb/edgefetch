package dsl

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

func TestBatch26SortExtensions(t *testing.T) {
	items := []map[string]any{
		{"id": "a", "risk": "edge", "ver": "2.0.0-alpha.1", "latest": "false"},
		{"id": "b", "risk": "CANDIDATE", "verObj": map[string]any{"#text": "1.9.1"}, "latest": "false"},
		{"id": "c", "risk": "stable", "ver": "1.8.0", "latest": "false"},
		{"id": "d", "risk": "stable", "ver": "1.10.0", "latest": "false"},
		{"id": "e", "risk": "mystery", "ver": "not-a-semver", "latest": "true"},
		{"id": "f", "risk": "mystery", "ver": "also-bad", "latest": "false"},
	}
	keys := []SortKeySpec{
		{
			When: &ConditionSpec{Field: "latest", Op: "equals", Value: "true"},
			Dir:  "desc",
		},
		{
			Field: "risk",
			Order: []string{"stable", "candidate", "beta", "edge"},
			Dir:   "asc",
		},
		{
			Paths:   []string{"verObj.#text", "ver"},
			Type:    "semverCore",
			Dir:     "desc",
			Pattern: `^v?\d+(?:\.\d+)*(?:[-+._][0-9A-Za-z._-]+)?$`,
		},
	}
	if msg := ValidateSortKeys(keys); msg != "" {
		t.Fatalf("ValidateSortKeys: %s", msg)
	}
	got := ApplySort(items, keys)
	var ids []string
	for _, it := range got {
		ids = append(ids, ScalarToString(it["id"]))
	}
	// e (latest=true) -> d (stable 1.10.0) -> c (stable 1.8.0) -> b (candidate 1.9.1) -> a (edge) -> f (unmatched risk, invalid ver)
	want := []string{"e", "d", "c", "b", "a", "f"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("got order %v, want %v", ids, want)
	}

	// Verify pattern normalizes both non-matching strings to "" so ties preserve input order.
	badTie := ApplySort([]map[string]any{
		{"id": "first", "ver": "zzz-bad"},
		{"id": "second", "ver": "aaa-bad"},
	}, []SortKeySpec{{Field: "ver", Type: "semverCore", Dir: "desc", Pattern: `^\d+\.\d+$`}})
	if ScalarToString(badTie[0]["id"]) != "first" || ScalarToString(badTie[1]["id"]) != "second" {
		t.Fatalf("expected non-matching pattern ties to keep input order, got %+v", badTie)
	}
}

func TestBatch26ReverseAndPinFirst(t *testing.T) {
	rows := []map[string]any{
		{"v": "1.0.0", "def": false},
		{"v": "1.1.0", "def": true},
		{"v": "1.2.0", "def": false},
		{"v": "1.1.0", "def": false},
	}
	rev := ApplyReverse(rows)
	var revVers []string
	for _, r := range rev {
		revVers = append(revVers, ScalarToString(r["v"]))
	}
	if !reflect.DeepEqual(revVers, []string{"1.1.0", "1.2.0", "1.1.0", "1.0.0"}) {
		t.Fatalf("ApplyReverse = %v", revVers)
	}

	// Mode 1: pinFirst.when moves first matching row in-place to index 0.
	pinnedWhen := ApplyPinFirst(rev, nil, &PinFirstSpec{
		When: &ConditionSpec{Field: "def", Op: "equals", Value: "true", FieldTypes: []string{"bool"}},
	}, nil)
	if ScalarToString(pinnedWhen[0]["v"]) != "1.1.0" || pinnedWhen[0]["def"] != true || len(pinnedWhen) != 4 {
		t.Fatalf("ApplyPinFirst(when) = %+v", pinnedWhen)
	}

	// Mode 2: pinFirst.fromCollection places target at index 0 and drops matching keyField rows.
	root := map[string]any{
		"chosen": []any{map[string]any{"v": "1.1.0", "def": true}},
	}
	pinnedFrom := ApplyPinFirst(rev, root, &PinFirstSpec{
		FromCollection: "chosen",
		KeyField:       "v",
	}, nil)
	var fromVers []string
	for _, r := range pinnedFrom {
		fromVers = append(fromVers, ScalarToString(r["v"]))
	}
	if !reflect.DeepEqual(fromVers, []string{"1.1.0", "1.2.0", "1.0.0"}) || pinnedFrom[0]["def"] != true {
		t.Fatalf("ApplyPinFirst(fromCollection) = %+v", pinnedFrom)
	}
}

func TestBatch26SortAndCollectionProperties(t *testing.T) {
	rng := rand.New(rand.NewSource(26))
	ranks := []string{"stable", "candidate", "beta", "edge"}
	vers := []string{"1.0.0", "1.0.0-rc.1", "1.2.0", "v2.0.0", "2.0.0-alpha.2", "10.0.1", "unparsed"}
	for trial := 0; trial < 200; trial++ {
		n := rng.Intn(30)
		rows := make([]map[string]any, n)
		for i := 0; i < n; i++ {
			r := ranks[rng.Intn(len(ranks))]
			if rng.Intn(4) == 0 {
				r = "other"
			}
			rows[i] = map[string]any{
				"risk": r,
				"ver":  vers[rng.Intn(len(vers))],
				"flag": rng.Intn(3) == 0,
			}
		}
		// Double-reverse is identity.
		if got := ApplyReverse(ApplyReverse(rows)); !reflect.DeepEqual(got, rows) {
			t.Fatalf("trial %d: double reverse changed rows", trial)
		}
		// Sorting is idempotent and monotonic.
		keys := []SortKeySpec{
			{When: &ConditionSpec{Field: "flag", Op: "equals", Value: "true", FieldTypes: []string{"bool"}}, Dir: "desc"},
			{Field: "risk", Order: ranks},
			{Field: "ver", Type: "semverCore", Dir: "desc"},
		}
		s1 := ApplySort(rows, keys)
		s2 := ApplySort(s1, keys)
		if !reflect.DeepEqual(s1, s2) {
			t.Fatalf("trial %d: ApplySort not idempotent", trial)
		}
	}
}

func FuzzDSLSortBatch26(f *testing.F) {
	f.Add("stable|1.2.0\nedge|2.0.0-rc.1\ncandidate|1.2.0\nmystery|bad", "stable,candidate,beta,edge", true)
	f.Add("true|v1.0\nfalse|1.0.0\ntrue|0.9.0-alpha", "true", false)
	f.Fuzz(func(t *testing.T, rawRows, rawOrder string, desc bool) {
		var order []string
		for _, part := range strings.Split(rawOrder, ",") {
			p := strings.TrimSpace(part)
			if p != "" && len(p) <= MaxSortOrderValueLen && len(order) < MaxSortOrderValues {
				order = append(order, p)
			}
		}
		lines := strings.Split(rawRows, "\n")
		if len(lines) > 64 {
			lines = lines[:64]
		}
		rows := make([]map[string]any, 0, len(lines))
		for i, ln := range lines {
			k, v, _ := strings.Cut(ln, "|")
			rows = append(rows, map[string]any{
				"k":   k,
				"v":   v,
				"idx": i,
			})
		}
		dir := "asc"
		if desc {
			dir = "desc"
		}
		var keys []SortKeySpec
		if len(order) > 0 {
			keys = append(keys, SortKeySpec{Field: "k", Order: order, Dir: dir})
		}
		keys = append(keys, SortKeySpec{Paths: []string{"missing", "v"}, Type: "semverCore", Dir: dir})
		if msg := ValidateSortKeys(keys); msg != "" {
			t.Fatalf("unexpected ValidateSortKeys error: %s", msg)
		}
		s1 := ApplySort(rows, keys)
		s2 := ApplySort(s1, keys)
		if !reflect.DeepEqual(s1, s2) {
			t.Fatalf("sort not idempotent")
		}
		rev := ApplyReverse(s1)
		if len(s1) > 0 && !reflect.DeepEqual(ApplyReverse(rev), s1) {
			t.Fatalf("double reverse mismatch")
		}
	})
}
