package dsl

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// ── P6 Collection Sources: `arrayPaths`, `asArray`, `unnest`, `concat` ──────────────────────────
//
// A named collection is built in a fixed order (PRIMITIVES-RFC P6):
//
//	source -> unnest -> concat -> filter -> dedupeBy -> sort -> limit
//
// Every stage is capped at MaxCollectionItems rows, `unnest` is one level per stage (at most
// MaxUnnestStages), and `concat` / `arrayPaths` references to other collections form an acyclic graph
// that is evaluated dependencies-first (ties broken by name), so results never depend on map order.

// collectionSourcePaths returns the candidate source paths in priority order.
func collectionSourcePaths(cp CollectionPipelineSpec) []string {
	if cp.ArrayPath == "" {
		return cp.ArrayPaths
	}
	if len(cp.ArrayPaths) == 0 {
		return []string{cp.ArrayPath}
	}
	out := make([]string, 0, len(cp.ArrayPaths)+1)
	out = append(out, cp.ArrayPath)
	return append(out, cp.ArrayPaths...)
}

// objectRowsFromArray keeps the object elements of arr (in order) up to MaxCollectionItems.
func objectRowsFromArray(arr []any) []map[string]any {
	capLen := minInt(len(arr), MaxCollectionItems)
	rows := make([]map[string]any, 0, capLen)
	for _, el := range arr[:capLen] {
		if obj, ok := el.(map[string]any); ok {
			rows = append(rows, obj)
		}
	}
	return rows
}

// scalarRowValue reports whether el is a scalar that `scalarRows` wraps (string, number or bool).
func scalarRowValue(el any) bool {
	switch el.(type) {
	case string, bool, float64, json.Number, int, int64:
		return true
	}
	return false
}

// rowsFromArrayWithScalars is objectRowsFromArray plus P9 `scalarRows`: scalar elements become
// {"_value": el}; null and nested arrays are skipped.
func rowsFromArrayWithScalars(arr []any) []map[string]any {
	capLen := minInt(len(arr), MaxCollectionItems)
	rows := make([]map[string]any, 0, capLen)
	for _, el := range arr[:capLen] {
		if obj, ok := el.(map[string]any); ok {
			rows = append(rows, obj)
		} else if scalarRowValue(el) {
			rows = append(rows, map[string]any{EachScalarKey: el})
		}
	}
	return rows
}

// collectionSourceRows resolves the `arrayPath` / `arrayPaths` (+ `asArray`, `scalarRows`) source: the first
// candidate that yields at least one row wins. With a single legacy `arrayPath` and neither option this is
// exactly the pre-P6 behaviour.
func collectionSourceRows(rootObj map[string]any, cp CollectionPipelineSpec) []map[string]any {
	if rows := collectionSourceRowsWith(rootObj, cp, GetByDotPath); rows != nil || !cp.CaseInsensitive {
		return rows
	}
	// P15: every candidate missed with exact keys; retry them with case-insensitive keys.
	return collectionSourceRowsWith(rootObj, cp, GetByDotPathFold)
}

func collectionSourceRowsWith(rootObj map[string]any, cp CollectionPipelineSpec, getPath func(any, string) any) []map[string]any {
	paths := collectionSourcePaths(cp)
	for i, p := range paths {
		if i >= MaxCollectionArrayPaths+1 {
			break
		}
		switch v := getPath(rootObj, p).(type) {
		case []any:
			if cp.ScalarRows {
				if rows := rowsFromArrayWithScalars(v); len(rows) > 0 {
					return rows
				}
			} else if rows := objectRowsFromArray(v); len(rows) > 0 {
				return rows
			}
		case map[string]any:
			if cp.AsArray && len(v) > 0 {
				return []map[string]any{v}
			}
		default:
			if cp.ScalarRows && scalarRowValue(v) {
				return []map[string]any{{EachScalarKey: v}}
			}
		}
	}
	return nil
}

// applyUnnestStage expands every parent row into its child rows (one level deep).
func applyUnnestStage(parents []map[string]any, st UnnestSpec) []map[string]any {
	if st.ChildPath == "" {
		return parents
	}
	parentKeys := sortedMapKeys(st.ParentFields)
	out := make([]map[string]any, 0, minInt(len(parents), MaxCollectionItems))
	emit := func(parent, child map[string]any, keyField, key string) bool {
		if len(out) >= MaxCollectionItems {
			return false
		}
		row := make(map[string]any, len(child)+len(parentKeys)+1)
		for k, v := range child {
			row[k] = v
		}
		if keyField != "" {
			row[keyField] = key
		}
		for _, outKey := range parentKeys {
			if pv := GetByDotPath(parent, st.ParentFields[outKey]); pv != nil {
				row[outKey] = pv
			}
		}
		out = append(out, row)
		return true
	}
	emitArray := func(parent map[string]any, arr []any, key string) bool {
		capLen := minInt(len(arr), MaxCollectionItems)
		for _, el := range arr[:capLen] {
			if child, ok := el.(map[string]any); ok {
				if !emit(parent, child, st.KeyField, key) {
					return false
				}
			}
		}
		return true
	}
	for _, parent := range parents {
		before := len(out)
		switch child := GetByDotPath(parent, st.ChildPath).(type) {
		case []any:
			if !emitArray(parent, child, "") {
				return out
			}
		case map[string]any:
			if st.KeyField == "" {
				if len(child) > 0 && !emit(parent, child, "", "") {
					return out
				}
			} else {
				keys := sortedMapKeys(child)
				if len(keys) > MaxCollectionItems {
					keys = keys[:MaxCollectionItems]
				}
				for _, k := range keys {
					if arr, ok := child[k].([]any); ok {
						if !emitArray(parent, arr, k) {
							return out
						}
					}
				}
			}
		}
		if st.KeepParent && len(out) == before && len(parent) > 0 {
			if !emit(parent, parent, "", "") {
				return out
			}
		}
	}
	return out
}

// applyUnnest runs at most MaxUnnestStages stages in order.
func applyUnnest(rows []map[string]any, stages []UnnestSpec) []map[string]any {
	for i, st := range stages {
		if i >= MaxUnnestStages {
			break
		}
		rows = applyUnnestStage(rows, st)
	}
	return rows
}

// appendConcatRows appends the object rows already stored in rootObj under each `concat` collection name.
func appendConcatRows(rows []map[string]any, rootObj map[string]any, names []string) []map[string]any {
	for i, name := range names {
		if i >= MaxConcatSources {
			break
		}
		arr, ok := rootObj[name].([]any)
		if !ok {
			continue
		}
		for _, el := range arr {
			if len(rows) >= MaxCollectionItems {
				return rows
			}
			if obj, okObj := el.(map[string]any); okObj {
				rows = append(rows, obj)
			}
		}
	}
	return rows
}

// expandEmptyRecordFields builds a section's P6 fallback record from top-level vars (nil when every field is
// empty and keepEmpty is false). Keys are expanded in sorted order; values pass the same Stage 3 record
// sanitizer as every other record.
func expandEmptyRecordFields(fields map[string]string, keepEmpty bool, lookup func(string) string) map[string]any {
	rec := make(map[string]any, len(fields))
	for i, k := range sortedMapKeys(fields) {
		if i >= MaxEmptyRecordFields {
			break
		}
		val := strings.TrimSpace(expandPlainTemplate(fields[k], lookup))
		if val != "" || keepEmpty {
			rec[k] = val
		}
	}
	if len(rec) == 0 {
		return nil
	}
	return rec
}

// firstPathSegment returns the leading key of a dot/bracket path ("a.b[0]" -> "a").
func firstPathSegment(p string) string {
	p = strings.TrimSpace(p)
	if i := strings.IndexAny(p, ".["); i >= 0 {
		return p[:i]
	}
	return p
}

// CollectionDependencies lists the other collections that `name` reads: its `concat` entries plus any
// `arrayPath` / `arrayPaths` whose first segment names another collection. Sorted and de-duplicated.
func CollectionDependencies(name string, cols map[string]CollectionPipelineSpec) []string {
	cp, ok := cols[name]
	if !ok {
		return nil
	}
	seen := make(map[string]bool)
	add := func(dep string) {
		if dep == "" || dep == name || seen[dep] {
			return
		}
		if _, isCol := cols[dep]; isCol {
			seen[dep] = true
		}
	}
	for _, c := range cp.Concat {
		add(c)
	}
	for _, p := range collectionSourcePaths(cp) {
		add(firstPathSegment(p))
	}
	if cp.PinFirst != nil && cp.PinFirst.FromCollection != "" {
		add(cp.PinFirst.FromCollection)
	}
	return sortedMapKeys(seen)
}

// collectionEvalOrder returns collection names dependencies-first; independent names keep sorted order.
// Members of a cycle (rejected at compile time) are appended last in sorted order so evaluation stays total.
func collectionEvalOrder(cols map[string]CollectionPipelineSpec) []string {
	names := sortedMapKeys(cols)
	if len(names) < 2 {
		return names
	}
	const (
		unvisited = iota
		visiting
		done
	)
	state := make(map[string]int, len(names))
	order := make([]string, 0, len(names))
	var visit func(n string)
	visit = func(n string) {
		switch state[n] {
		case done, visiting:
			return
		}
		state[n] = visiting
		for _, d := range CollectionDependencies(n, cols) {
			visit(d)
		}
		state[n] = done
		order = append(order, n)
	}
	for _, n := range names {
		visit(n)
	}
	return order
}

// ValidateCollections checks the P6 bounds shared with the hub compiler (`validateCollectionsV2`) and
// returns "" when valid, else a message for the first problem found (collections in sorted order).
func ValidateCollections(cols map[string]CollectionPipelineSpec) string {
	for _, name := range sortedMapKeys(cols) {
		cp := cols[name]
		if msg := validateCollectionSpec(name, cp, cols); msg != "" {
			return msg
		}
	}
	if cyc := findCollectionCycle(cols); cyc != "" {
		return cyc
	}
	return ""
}

func validateCollectionSpec(name string, cp CollectionPipelineSpec, cols map[string]CollectionPipelineSpec) string {
	sources := 0
	if cp.ArrayPath != "" || len(cp.ArrayPaths) > 0 {
		sources++
	}
	if cp.ObjectEntries != nil {
		sources++
		if msg := ValidateObjectEntries(cp.ObjectEntries); msg != "" {
			return fmt.Sprintf("collections.%s.%s", name, msg)
		}
	}
	if cp.ParallelArrays != nil {
		sources++
	}
	if msg := ValidateFindArray(name, cp); msg != "" {
		return msg
	}
	if cp.FindArray != nil {
		sources++
	}
	if sources > 1 {
		return fmt.Sprintf("collections.%s: use only one of arrayPath/arrayPaths, objectEntries or parallelArrays", name)
	}
	if cp.ArrayPath != "" && len(cp.ArrayPaths) > 0 {
		return fmt.Sprintf("collections.%s: arrayPath and arrayPaths are mutually exclusive", name)
	}
	if len(cp.ArrayPaths) > MaxCollectionArrayPaths {
		return fmt.Sprintf("collections.%s.arrayPaths has %d paths (max %d)", name, len(cp.ArrayPaths), MaxCollectionArrayPaths)
	}
	for i, p := range cp.ArrayPaths {
		if strings.TrimSpace(p) == "" {
			return fmt.Sprintf("collections.%s.arrayPaths[%d] must be a non-empty path", name, i)
		}
	}
	if cp.AsArray && cp.ArrayPath == "" && len(cp.ArrayPaths) == 0 {
		return fmt.Sprintf("collections.%s.asArray requires arrayPath or arrayPaths", name)
	}
	if cp.ScalarRows && cp.ArrayPath == "" && len(cp.ArrayPaths) == 0 {
		return fmt.Sprintf("collections.%s.scalarRows requires arrayPath or arrayPaths", name)
	}
	if cp.CaseInsensitive && cp.ArrayPath == "" && len(cp.ArrayPaths) == 0 && cp.FindArray == nil {
		return fmt.Sprintf("collections.%s.caseInsensitive %s", name, CaseInsensitiveErrCollection)
	}
	if msg := ValidateSortKeys(cp.Sort); msg != "" {
		return fmt.Sprintf("collections.%s.%s", name, msg)
	}
	if sources == 0 && len(cp.Concat) == 0 {
		return fmt.Sprintf("collections.%s needs a source (arrayPath, arrayPaths, findArray, objectEntries, parallelArrays) or concat", name)
	}
	if len(cp.Unnest) > MaxUnnestStages {
		return fmt.Sprintf("collections.%s.unnest has %d stages (max %d)", name, len(cp.Unnest), MaxUnnestStages)
	}
	if len(cp.Unnest) > 0 && sources == 0 {
		return fmt.Sprintf("collections.%s.unnest requires a source", name)
	}
	for i, st := range cp.Unnest {
		if strings.TrimSpace(st.ChildPath) == "" {
			return fmt.Sprintf("collections.%s.unnest[%d].childPath is required", name, i)
		}
		if len(st.ParentFields) > MaxUnnestParentFields {
			return fmt.Sprintf("collections.%s.unnest[%d].parentFields has %d keys (max %d)", name, i, len(st.ParentFields), MaxUnnestParentFields)
		}
		for _, k := range sortedMapKeys(st.ParentFields) {
			if strings.TrimSpace(k) == "" || strings.TrimSpace(st.ParentFields[k]) == "" {
				return fmt.Sprintf("collections.%s.unnest[%d].parentFields needs non-empty keys and paths", name, i)
			}
			if k == st.KeyField {
				return fmt.Sprintf("collections.%s.unnest[%d].parentFields.%s collides with keyField", name, i, k)
			}
		}
	}
	if len(cp.Concat) > MaxConcatSources {
		return fmt.Sprintf("collections.%s.concat has %d entries (max %d)", name, len(cp.Concat), MaxConcatSources)
	}
	for i, c := range cp.Concat {
		if c == name {
			return fmt.Sprintf("collections.%s.concat[%d] cannot reference itself", name, i)
		}
		if _, ok := cols[c]; !ok {
			return fmt.Sprintf("collections.%s.concat[%d] %q is not a declared collection", name, i, c)
		}
	}
	if cp.PinFirst != nil {
		hasWhen := cp.PinFirst.When != nil
		hasFrom := cp.PinFirst.FromCollection != "" || cp.PinFirst.KeyField != ""
		if hasWhen == hasFrom {
			return fmt.Sprintf("collections.%s.pinFirst requires either when or fromCollection+keyField", name)
		}
		if hasFrom {
			if strings.TrimSpace(cp.PinFirst.FromCollection) == "" || strings.TrimSpace(cp.PinFirst.KeyField) == "" {
				return fmt.Sprintf("collections.%s.pinFirst requires both fromCollection and keyField", name)
			}
			if cp.PinFirst.FromCollection == name {
				return fmt.Sprintf("collections.%s.pinFirst.fromCollection cannot reference itself", name)
			}
			if _, ok := cols[cp.PinFirst.FromCollection]; !ok {
				return fmt.Sprintf("collections.%s.pinFirst.fromCollection %q is not a declared collection", name, cp.PinFirst.FromCollection)
			}
		}
	}
	return ""
}

// ValidateSectionEmptyRecord checks a section's P6 `emptyRecordFields` ("" when valid or unused).
func ValidateSectionEmptyRecord(sec SectionSpec) string {
	if len(sec.EmptyRecordFields) == 0 {
		return ""
	}
	if len(sec.EmptyRecordFields) > MaxEmptyRecordFields {
		return fmt.Sprintf("emptyRecordFields has %d keys (max %d)", len(sec.EmptyRecordFields), MaxEmptyRecordFields)
	}
	if sec.FailIfEmptyRows {
		return "emptyRecordFields and failIfEmptyRows are mutually exclusive"
	}
	if sec.SubsectionsArrayPath != "" {
		return "emptyRecordFields is not supported on subsectionsArrayPath sections"
	}
	if sec.ArrayPath == "" && sec.ListArrayPath == "" && sec.SingleObjectPath == "" && sec.ObjectEntries == nil && sec.ParallelArrays == nil {
		return "emptyRecordFields requires a collection-backed section (arrayPath, listArrayPath, singleObjectPath, objectEntries or parallelArrays)"
	}
	for _, k := range sortedMapKeys(sec.EmptyRecordFields) {
		if strings.TrimSpace(k) == "" {
			return "emptyRecordFields keys must be non-empty"
		}
	}
	return ""
}

// findCollectionCycle reports the first dependency cycle (sorted start, deterministic) or "".
func findCollectionCycle(cols map[string]CollectionPipelineSpec) string {
	state := make(map[string]int, len(cols))
	var stack []string
	var cycle []string
	var visit func(n string) bool
	visit = func(n string) bool {
		state[n] = 1
		stack = append(stack, n)
		for _, d := range CollectionDependencies(n, cols) {
			switch state[d] {
			case 1:
				for i, s := range stack {
					if s == d {
						cycle = append(append([]string{}, stack[i:]...), d)
						return true
					}
				}
			case 0:
				if visit(d) {
					return true
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[n] = 2
		return false
	}
	names := sortedMapKeys(cols)
	sort.Strings(names)
	for _, n := range names {
		if state[n] == 0 && visit(n) {
			return "collections form a cycle: " + strings.Join(cycle, " -> ")
		}
	}
	return ""
}
