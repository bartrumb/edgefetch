package dsl

import "strings"

// ── PRIMITIVES-RFC P22: `findArray` collection source ───────────────────────────────────────────
//
// Job-board and listing APIs nest the same row array under different envelopes: `{"jobs": [...]}`,
// `{"data": {"jobs": [...]}}`, `{"props": {"pageProps": {"jobBoard": {"positions": [...]}}}}`. `findArray`
// walks the parsed JSON and returns the first array whose objects look like rows:
//
//   - At an object, each `keys` entry is tried in order. An array value is a candidate; an object value is
//     searched in turn. Then each `descend` entry whose value is an object is searched.
//   - An array qualifies when at least one of its objects has a non-empty value for one of `itemKeys`
//     (case-insensitive when the collection sets `caseInsensitive`). A candidate that does not qualify is
//     skipped and the walk goes on.
//   - The walk stops at `maxDepth` (default and max MaxFindArrayDepth). Keys are exact.
//
// The walk is a pure function of the tree, so a `descend` key that repeats a `keys` entry is not searched
// twice (the second visit could only fail again). Each JSON node is visited at most once, so the cost is
// linear in the document.

// FindArraySpec configures the P22 `findArray` source.
type FindArraySpec struct {
	Keys     []string `json:"keys"`
	Descend  []string `json:"descend,omitempty"`
	ItemKeys []string `json:"itemKeys"`
	MaxDepth int      `json:"maxDepth,omitempty"`
}

// P22 bounds.
const (
	// MaxFindArrayDepth caps how deep `findArray` searches (and is the default depth).
	MaxFindArrayDepth = 8
	// MaxFindArrayKeys caps each of `keys`, `descend` and `itemKeys`.
	MaxFindArrayKeys = 16
)

// findArrayRows returns the object rows of the first qualifying array, or nil.
func findArrayRows(root any, fa *FindArraySpec, fold bool) []map[string]any {
	if fa == nil || len(fa.Keys) == 0 || len(fa.ItemKeys) == 0 {
		return nil
	}
	maxDepth := fa.MaxDepth
	if maxDepth <= 0 || maxDepth > MaxFindArrayDepth {
		maxDepth = MaxFindArrayDepth
	}
	keys := capStrings(fa.Keys, MaxFindArrayKeys)
	inKeys := make(map[string]bool, len(keys))
	for _, k := range keys {
		inKeys[k] = true
	}
	var descend []string
	for _, k := range capStrings(fa.Descend, MaxFindArrayKeys) {
		if !inKeys[k] {
			descend = append(descend, k)
		}
	}
	itemKeys := capStrings(fa.ItemKeys, MaxFindArrayKeys)

	var walk func(v any, depth int) []map[string]any
	walk = func(v any, depth int) []map[string]any {
		if v == nil || depth > maxDepth {
			return nil
		}
		switch tv := v.(type) {
		case []any:
			if findArrayQualifies(tv, itemKeys, fold) {
				return objectRowsFromArray(tv)
			}
		case map[string]any:
			for _, k := range keys {
				if sub, ok := tv[k]; ok {
					if rows := walk(sub, depth+1); len(rows) > 0 {
						return rows
					}
				}
			}
			for _, k := range descend {
				if sub, ok := tv[k].(map[string]any); ok {
					if rows := walk(sub, depth+1); len(rows) > 0 {
						return rows
					}
				}
			}
		}
		return nil
	}
	return walk(root, 0)
}

// findArrayQualifies reports whether one of arr's objects (within MaxCollectionItems) has a non-empty itemKey.
func findArrayQualifies(arr []any, itemKeys []string, fold bool) bool {
	capLen := minInt(len(arr), MaxCollectionItems)
	for _, el := range arr[:capLen] {
		obj, ok := el.(map[string]any)
		if !ok {
			continue
		}
		for _, k := range itemKeys {
			v, found := obj[k]
			if (!found || v == nil) && fold {
				v, found = foldKeyLookup(obj, k)
			}
			if found && v != nil && strings.TrimSpace(ScalarToString(v)) != "" {
				return true
			}
		}
	}
	return false
}

func capStrings(in []string, n int) []string {
	if len(in) > n {
		return in[:n]
	}
	return in
}

// ValidateFindArray reports the compile-time rules of a collection's `findArray` ("" when valid or unused).
func ValidateFindArray(name string, cp CollectionPipelineSpec) string {
	fa := cp.FindArray
	if fa == nil {
		return ""
	}
	pfx := "collections." + name + ".findArray"
	if len(fa.Keys) == 0 {
		return pfx + ".keys " + FindArrayErrKeys
	}
	if len(fa.ItemKeys) == 0 {
		return pfx + ".itemKeys " + FindArrayErrKeys
	}
	for _, f := range []struct {
		name string
		list []string
	}{{"keys", fa.Keys}, {"descend", fa.Descend}, {"itemKeys", fa.ItemKeys}} {
		if len(f.list) > MaxFindArrayKeys {
			return pfx + "." + f.name + " " + FindArrayErrTooMany
		}
		for _, k := range f.list {
			if strings.TrimSpace(k) == "" || strings.Contains(k, ".") {
				return pfx + "." + f.name + " " + FindArrayErrKey
			}
		}
	}
	if fa.MaxDepth < 0 || fa.MaxDepth > MaxFindArrayDepth {
		return pfx + ".maxDepth " + FindArrayErrDepth
	}
	if cp.ArrayPath != "" || len(cp.ArrayPaths) > 0 || cp.ObjectEntries != nil || cp.ParallelArrays != nil || cp.AsArray || cp.ScalarRows {
		return pfx + " " + FindArrayErrSource
	}
	return ""
}
