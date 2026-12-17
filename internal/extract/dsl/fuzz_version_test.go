package dsl

import (
	"strings"
	"testing"
)

func versionSign(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}

// FuzzDSLVersionOrder checks the PRIMITIVES-RFC P9 invariants on arbitrary strings: parsing stays within its
// bounds, the comparison is a total order on parseable values (antisymmetric, transitive, ties only on equal
// trimmed strings), the prerelease predicate implies a parse, and `sort.type: version` gives the same order of
// parseable values for every input permutation, with values that do not parse after them in input order.
func FuzzDSLVersionOrder(f *testing.F) {
	for _, seed := range [][3]string{
		{"1.0.0", "1.0.0-rc.1", "v1.0.0"},
		{"0.85.0", "0.86.0-preview", "0.9.0"},
		{"2.2.0rc1", "2.1.10", "2.1.3"},
		{"1.0", "1.0.0", "1.00"},
		{"2022-11-15", "2022-12-01", "latest"},
		{"1.0.0+build.1", "1.0.0+build.2", "1.0.0"},
		{"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta"},
		{"3.2.post1", "3.2", "3.2-1"},
		{"", " ", "v"},
		{strings.Repeat("9", 70), strings.Repeat("1.", 17), "1.0-" + strings.Repeat("x.", 20)},
		{"1.0.0-RC1", "1.0.0-rc1", "1.0.0-Rc1"},
		{"0001.2", "1.2", "1.02"},
	} {
		f.Add(seed[0], seed[1], seed[2])
	}
	f.Fuzz(func(t *testing.T, a, b, c string) {
		vals := []string{a, b, c}
		parsed := make([]ParsedVersion, len(vals))
		for i, s := range vals {
			p := ParseVersion(s)
			parsed[i] = p
			if p.OK {
				if len(p.raw) > MaxVersionBytes || len(p.core) == 0 || len(p.core) > MaxVersionSegments || len(p.tag) > MaxVersionTagParts {
					t.Fatalf("%q: parse exceeds bounds: %+v", s, p)
				}
				for _, seg := range p.core {
					if len(seg) > MaxVersionSegmentBytes {
						t.Fatalf("%q: core segment over %d bytes", s, MaxVersionSegmentBytes)
					}
				}
			}
			if IsPrereleaseVersion(s) && !p.OK {
				t.Fatalf("%q: prerelease without a parse", s)
			}
			if CompareVersions(s, s) != 0 {
				t.Fatalf("%q: compare with itself is not 0", s)
			}
		}
		for i := range vals {
			for j := range vals {
				cij, cji := CompareVersions(vals[i], vals[j]), CompareVersions(vals[j], vals[i])
				if versionSign(cij) != -versionSign(cji) {
					t.Fatalf("not antisymmetric: %q vs %q: %d / %d", vals[i], vals[j], cij, cji)
				}
				if parsed[i].OK && parsed[j].OK && cij == 0 && strings.TrimSpace(vals[i]) != strings.TrimSpace(vals[j]) {
					t.Fatalf("distinct versions tie: %q vs %q", vals[i], vals[j])
				}
				for k := range vals {
					if cij <= 0 && CompareVersions(vals[j], vals[k]) <= 0 && CompareVersions(vals[i], vals[k]) > 0 {
						t.Fatalf("not transitive: %q <= %q <= %q", vals[i], vals[j], vals[k])
					}
				}
			}
		}
		// Sorting: the same order of parseable values for every permutation; the rest after, in input order.
		perms := [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
		for _, dir := range []string{"asc", "desc"} {
			keys := []SortKeySpec{{Field: "v", Dir: dir, Type: "version"}}
			want := ""
			for pi, perm := range perms {
				rows := make([]map[string]any, len(perm))
				for ri, vi := range perm {
					rows[ri] = map[string]any{"v": vals[vi], "pos": ri}
				}
				out := ApplySort(rows, keys)
				var parsedOrder []string
				lastPos, seenUnparsed := -1, false
				for _, r := range out {
					s := r["v"].(string)
					if ParseVersion(s).OK {
						if seenUnparsed {
							t.Fatalf("%s: a parseable value sorted after one that does not parse: %v", dir, out)
						}
						parsedOrder = append(parsedOrder, strings.TrimSpace(s))
						continue
					}
					seenUnparsed = true
					if pos := r["pos"].(int); pos < lastPos {
						t.Fatalf("%s: values that do not parse lost input order: %v", dir, out)
					} else {
						lastPos = pos
					}
				}
				got := strings.Join(parsedOrder, "\x00")
				if pi == 0 {
					want = got
				} else if got != want {
					t.Fatalf("%s: order depends on input order: %q vs %q", dir, got, want)
				}
			}
		}
	})
}
