package extract

import (
	"encoding/json"
	"math/rand"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// DSL v2 batch 23 parity: the libraries-io route picks its version with the P9 `max` aggregation
// (`type: semverCore`). These tests pin that pick to frozen copies of the deleted legacy selector.

// frozenLibrariesIOPickNewestStable is the deleted wave2dDevPickNewestStableVersion, frozen for parity.
func frozenLibrariesIOPickNewestStable(versions []string) string {
	bestStable := ""
	bestAny := ""
	for _, raw := range versions {
		v := SanitizeSchemaPlainField(raw, 64)
		if !wave2dDevLooksLikeVersion(v) {
			continue
		}
		if bestAny == "" || legacyWave2dCompareVersions(v, bestAny) > 0 {
			bestAny = v
		}
		if !legacyWave2dIsPrerelease(v) {
			if bestStable == "" || legacyWave2dCompareVersions(v, bestStable) > 0 {
				bestStable = v
			}
		}
	}
	if bestStable != "" {
		return bestStable
	}
	return bestAny
}

// frozenLibrariesIOSelectVersion is the deleted wave2dDevSelectLibrariesIOVersion, frozen for parity.
func frozenLibrariesIOSelectVersion(obj map[string]any) string {
	stable := wave2dPlainVersion(obj["latest_stable_release_number"])
	if stable != "" && !legacyWave2dIsPrerelease(stable) {
		return stable
	}
	var cands []string
	if stable != "" {
		cands = append(cands, stable)
	}
	if vers, okV := obj["versions"].([]any); okV {
		for _, el := range vers {
			if vm, okVM := el.(map[string]any); okVM {
				if num := wave2dPlainVersion(vm["number"]); num != "" {
					cands = append(cands, num)
				}
			}
		}
	}
	if latest := wave2dPlainVersion(obj["latest_release_number"]); latest != "" {
		cands = append(cands, latest)
	}
	return frozenLibrariesIOPickNewestStable(cands)
}

// batch23VersionGen builds version strings: v/V prefixes, 1..8 numeric segments (leading zeros, large values),
// pre-release and build tags (alpha, rc.10, -dev, .beta2, -Final, -post1, 4.0rc1), and non-versions.
func batch23VersionGen(r *rand.Rand) string {
	if r.Intn(12) == 0 {
		return []string{"not-a-version", "latest", "0x10", "", " ", "v", "1..2", "1.2.", ".1", "1.0 beta", "１.０", "1.0.0<b>",
			"99999999999999999999.1", "vV1.0", "1_beta", "1.0.0_rc1", "2.6.0rc1", "1.0-rcx", "1.0.0a1"}[r.Intn(19)]
	}
	var b strings.Builder
	switch r.Intn(6) {
	case 0:
		b.WriteString("v")
	case 1:
		b.WriteString("V")
	}
	n := 1 + r.Intn(8)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte('.')
		}
		switch r.Intn(8) {
		case 0:
			b.WriteString("0")
			b.WriteString([]string{"1", "01", "0"}[r.Intn(3)])
		case 1:
			b.WriteString("10")
		default:
			b.WriteString(string(rune('0' + r.Intn(4))))
		}
	}
	if r.Intn(3) == 0 {
		b.WriteString([]string{"-rc.1", "-rc.10", "-rc.2", "-alpha", "-alpha.1", "-beta.2", "-dev", "-SNAPSHOT", "-preview.3",
			"-nightly.20260101", "-canary.3", "+build.5", "-Final", "-post1", ".beta2", "_rc1", "-1", "-rc.1+meta", "rc1"}[r.Intn(19)])
	}
	return b.String()
}

// TestBatch23SemverCoreMatchesLegacyCompare checks CompareSemverCore against wave2dDevCompareVersions on every
// value the legacy selector could compare (plain, shape-valid versions), with a shared tie-break.
func TestBatch23SemverCoreMatchesLegacyCompare(t *testing.T) {
	r := rand.New(rand.NewSource(23))
	sign := func(n int) int {
		switch {
		case n < 0:
			return -1
		case n > 0:
			return 1
		}
		return 0
	}
	compared := 0
	for i := 0; i < 40000; i++ {
		a := SanitizeSchemaPlainField(batch23VersionGen(r), 64)
		b := SanitizeSchemaPlainField(batch23VersionGen(r), 64)
		if !wave2dDevLooksLikeVersion(a) || !wave2dDevLooksLikeVersion(b) {
			continue
		}
		compared++
		if got, want := sign(dsl.CompareSemverCore(a, b)), sign(legacyWave2dCompareVersions(a, b)); got != want {
			t.Fatalf("CompareSemverCore(%q, %q) = %d, legacy %d", a, b, got, want)
		}
		if got, want := dsl.IsSemverCorePrerelease(a), legacyWave2dIsPrerelease(a); got != want {
			t.Fatalf("IsSemverCorePrerelease(%q) = %v, legacy %v", a, got, want)
		}
	}
	if compared < 20000 {
		t.Fatalf("generator produced only %d comparable pairs", compared)
	}
}

// TestBatch23RouteVersionMatchesLegacySelect runs generated package pages and search rows through the migrated
// route and compares each record's `version` with the frozen legacy selector.
func TestBatch23RouteVersionMatchesLegacySelect(t *testing.T) {
	r := rand.New(rand.NewSource(230))
	val := func() any {
		switch r.Intn(14) {
		case 0:
			return nil
		case 1:
			return json.Number([]string{"5", "1.5", "2.0", "10"}[r.Intn(4)])
		case 2:
			return map[string]any{"number": "9.9.9"}
		}
		return batch23VersionGen(r)
	}
	pkg := func(i int) map[string]any {
		m := map[string]any{"name": "pkg-" + string(rune('a'+i%26)), "platform": "NPM"}
		if r.Intn(3) > 0 {
			m["latest_stable_release_number"] = val()
		}
		if r.Intn(3) > 0 {
			m["latest_release_number"] = val()
		}
		if r.Intn(4) > 0 {
			vs := make([]any, r.Intn(9))
			for j := range vs {
				if r.Intn(10) == 0 {
					vs[j] = val()
				} else {
					vs[j] = map[string]any{"number": val()}
				}
			}
			m["versions"] = vs
		}
		return m
	}
	for i := 0; i < 3000; i++ {
		var payload any
		var objs []map[string]any
		if i%2 == 0 {
			p := pkg(i)
			payload, objs = p, []map[string]any{p}
		} else {
			rows := make([]any, 1+r.Intn(6))
			for j := range rows {
				p := pkg(j)
				rows[j] = p
				objs = append(objs, p)
			}
			payload = rows
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		doc, ok := FormatWave2dDevJSONDoc("libraries_io_json", raw, nil, "https://libraries.io/api/npm/x")
		if !ok || doc == nil || len(doc.Records) != len(objs) {
			t.Fatalf("payload %s: ok=%v records=%v", raw, ok, doc)
		}
		// Re-decode as the legacy formatter did (json.Number scalars).
		parsed, _ := decodeJSONWithNumbers(raw)
		var legacyObjs []map[string]any
		if arr, isArr := parsed.([]any); isArr {
			for _, el := range arr {
				legacyObjs = append(legacyObjs, el.(map[string]any))
			}
		} else {
			legacyObjs = []map[string]any{parsed.(map[string]any)}
		}
		for j, rec := range doc.Records {
			got, _ := rec["version"].(string)
			if want := frozenLibrariesIOSelectVersion(legacyObjs[j]); got != want {
				t.Fatalf("payload %s row %d: route version %q, legacy %q", raw, j, got, want)
			}
		}
	}
}

// TestBatch23AggregateMatchesLegacyPick checks the `max` semverCore reduction against the frozen pick over
// shape-filtered candidate lists: the stable maximum when one exists, else the overall maximum.
func TestBatch23AggregateMatchesLegacyPick(t *testing.T) {
	r := rand.New(rand.NewSource(2323))
	maxStep := dsl.StepSpec{Op: "max", Type: "semverCore"}
	for i := 0; i < 20000; i++ {
		var all, stable []any
		var cands []string
		for j := r.Intn(9); j >= 0; j-- {
			v := batch23VersionGen(r)
			cands = append(cands, v)
			plain := SanitizeSchemaPlainField(v, 64)
			if !wave2dDevLooksLikeVersion(plain) {
				continue
			}
			all = append(all, plain)
			if !dsl.IsSemverCorePrerelease(plain) {
				stable = append(stable, plain)
			}
		}
		got := dsl.EvalAggregate(stable, maxStep)
		if got == "" {
			got = dsl.EvalAggregate(all, maxStep)
		}
		if want := frozenLibrariesIOPickNewestStable(cands); got != want {
			t.Fatalf("candidates %q: max semverCore %q, legacy %q", cands, got, want)
		}
	}
}
