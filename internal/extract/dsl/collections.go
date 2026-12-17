package dsl

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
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

// collectionSourceRows resolves the `arrayPath` / `arrayPaths` (+ `asArray`, `scalarRows`, `tupleRows`) source: the first
// candidate that yields at least one row wins. With a single legacy `arrayPath` and neither option this is
// exactly the pre-P6 behaviour.
func collectionSourceRows(rootObj map[string]any, cp CollectionPipelineSpec) []map[string]any {
	rows, _ := collectionSourceRowsWithTuple(rootObj, cp, nil)
	return rows
}

func collectionSourceRowsWithTuple(rootObj map[string]any, cp CollectionPipelineSpec, hooks *SanitizerHooks) ([]map[string]any, []string) {
	if rows, cols := collectionSourceRowsWith(rootObj, cp, GetByDotPath, hooks); rows != nil || !cp.CaseInsensitive {
		return rows, cols
	}
	// P15: every candidate missed with exact keys; retry them with case-insensitive keys.
	return collectionSourceRowsWith(rootObj, cp, GetByDotPathFold, hooks)
}

func collectionSourceRowsWith(rootObj map[string]any, cp CollectionPipelineSpec, getPath func(any, string) any, hooks *SanitizerHooks) ([]map[string]any, []string) {
	paths := collectionSourcePaths(cp)
	for i, p := range paths {
		if i >= MaxCollectionArrayPaths+1 {
			break
		}
		switch v := getPath(rootObj, p).(type) {
		case []any:
			if cp.TupleRows != nil {
				if rows, cols := rowsFromTupleArray(rootObj, v, *cp.TupleRows, getPath, hooks); len(rows) > 0 || len(cols) > 0 {
					return rows, cols
				}
			} else if cp.ScalarRows {
				if rows := rowsFromArrayWithScalars(v); len(rows) > 0 {
					return rows, nil
				}
			} else if rows := objectRowsFromArray(v); len(rows) > 0 {
				return rows, nil
			}
		case map[string]any:
			if cp.AsArray && len(v) > 0 {
				return []map[string]any{v}, nil
			}
		default:
			if cp.ScalarRows && scalarRowValue(v) {
				if s, isStr := v.(string); isStr && cp.SplitSep != "" {
					parts := strings.Split(s, cp.SplitSep)
					rows := make([]map[string]any, 0, minInt(len(parts), MaxCollectionItems))
					for _, part := range parts {
						if len(rows) >= MaxCollectionItems {
							break
						}
						if strings.TrimSpace(part) != "" {
							rows = append(rows, map[string]any{EachScalarKey: part})
						}
					}
					if len(rows) > 0 {
						return rows, nil
					}
					continue
				}
				return []map[string]any{{EachScalarKey: v}}, nil
			}
		}
	}
	return nil, nil
}

func expandTupleHeaderFallback(tmpl string, idx int, def string) string {
	if tmpl == "" {
		return def
	}
	s := strings.ReplaceAll(tmpl, "{i}", strconv.Itoa(idx))
	s = strings.ReplaceAll(s, "{n}", strconv.Itoa(idx+1))
	return strings.TrimSpace(stripInvisibleSmugglingChars(s))
}

func rowsFromTupleArray(rootObj map[string]any, arr []any, tr TupleRowsSpec, getPath func(any, string) any, hooks *SanitizerHooks) ([]map[string]any, []string) {
	maxCols := tr.MaxCols
	if maxCols <= 0 || maxCols > MaxAutoColumns {
		maxCols = MaxAutoColumns
	}
	headerMax := tr.HeaderMaxChars
	if headerMax <= 0 {
		headerMax = defaultAutoColumnsHeaderChars
	}

	resolveColsFromSlice := func(rawCols []any, allowBlank bool) []string {
		capC := minInt(len(rawCols), maxCols)
		cols := make([]string, 0, capC)
		for i := 0; i < capC; i++ {
			name := evalPlainFieldStep(ScalarToString(rawCols[i]), headerMax, hooks)
			if name == "" {
				if allowBlank && tr.EmptyHeaderFallback == "" {
					cols = append(cols, "")
					continue
				}
				name = expandTupleHeaderFallback(tr.EmptyHeaderFallback, i, "col"+strconv.Itoa(i))
			}
			cols = append(cols, name)
		}
		return cols
	}

	resolveTupleColumns := func(keepNonObjects bool) []any {
		if basePath, subPath, ok := strings.Cut(tr.ColumnsPath, "[*]."); ok && !strings.Contains(basePath, "[*]") && !strings.Contains(subPath, "[*]") {
			if baseArr, isArr := getPath(rootObj, basePath).([]any); isArr {
				capC := minInt(len(baseArr), MaxCollectionItems)
				out := make([]any, 0, capC)
				for _, el := range baseArr[:capC] {
					m, isObj := el.(map[string]any)
					if !isObj {
						if keepNonObjects {
							out = append(out, "")
						}
						continue
					}
					v := GetByDotPath(m, subPath)
					if v == nil {
						out = append(out, "")
					} else {
						out = append(out, v)
					}
				}
				return out
			}
		}
		if cv, ok := getPath(rootObj, tr.ColumnsPath).([]any); ok {
			return cv
		}
		return nil
	}

	// Mode A: object rows carrying a positional array at `tupleField`, zipped against `columnsPath` into `intoField`.
	if tr.TupleField != "" {
		rawCols := resolveTupleColumns(true)
		cols := resolveColsFromSlice(rawCols, true)
		into := tr.IntoField
		if into == "" {
			into = "_tuple"
		}
		objRows := objectRowsFromArray(arr)
		if len(objRows) == 0 {
			return nil, nil
		}
		out := make([]map[string]any, 0, len(objRows))
		for _, row := range objRows {
			tup, isArr := GetByDotPath(row, tr.TupleField).([]any)
			if tr.MinLength > 0 && (!isArr || len(tup) < tr.MinLength) {
				continue
			}
			zipped := make(map[string]any, minInt(len(cols), len(tup)))
			for c := 0; c < len(cols); c++ {
				if cols[c] != "" {
					if c < len(tup) {
						zipped[cols[c]] = tup[c]
					} else {
						delete(zipped, cols[c])
					}
				}
			}
			cp := make(map[string]any, len(row)+1)
			for k, v := range row {
				cp[k] = v
			}
			cp[into] = zipped
			out = append(out, cp)
		}
		return out, nil
	}

	// Mode B: 2D array of positional tuples `[[v0, v1, ...], ...]`.
	dataSlice := arr
	var cols []string
	hasNamedSchema := false
	if tr.HeaderFromFirstRow {
		if len(arr) < 2 {
			return nil, nil
		}
		hdrArr, ok := arr[0].([]any)
		if !ok || len(hdrArr) == 0 {
			return nil, nil
		}
		cols = resolveColsFromSlice(hdrArr, false)
		dataSlice = arr[1:]
		hasNamedSchema = true
	} else if tr.ColumnsPath != "" {
		hasNamedSchema = true
		rawCols := resolveTupleColumns(false)
		if len(rawCols) > 0 {
			cols = resolveColsFromSlice(rawCols, false)
		} else if tr.DefaultHeaderFallback != "" && len(dataSlice) > 0 {
			if firstArr, ok := dataSlice[0].([]any); ok && len(firstArr) > 0 {
				capC := minInt(len(firstArr), maxCols)
				cols = make([]string, 0, capC)
				for i := 0; i < capC; i++ {
					if i == 0 && tr.DefaultFirstHeader != "" {
						cols = append(cols, tr.DefaultFirstHeader)
					} else {
						cols = append(cols, expandTupleHeaderFallback(tr.DefaultHeaderFallback, i, "col"+strconv.Itoa(i)))
					}
				}
			}
		}
		if len(cols) == 0 {
			return nil, nil
		}
	}

	capRows := minInt(len(dataSlice), MaxCollectionItems)
	rows := make([]map[string]any, 0, capRows)
	for _, el := range dataSlice[:capRows] {
		tup, ok := el.([]any)
		if !ok || len(tup) < tr.MinLength {
			continue
		}
		if hasNamedSchema {
			lim := minInt(len(cols), len(tup))
			row := make(map[string]any, lim)
			for c := 0; c < lim; c++ {
				row[cols[c]] = tup[c]
			}
			rows = append(rows, row)
		} else {
			lim := minInt(maxCols, len(tup))
			row := make(map[string]any, lim)
			for c := 0; c < lim; c++ {
				row["col"+strconv.Itoa(c)] = tup[c]
			}
			rows = append(rows, row)
		}
	}
	return rows, cols
}

// cloneWithoutChildPath returns a shallow copy of parent with childPath removed so chained `includeParent`
// unnest stages do not re-expand an already-emitted ancestor node.
func cloneWithoutChildPath(parent map[string]any, childPath string) map[string]any {
	cp := make(map[string]any, len(parent))
	dot := strings.IndexByte(childPath, '.')
	if dot < 0 {
		for k, v := range parent {
			if k != childPath {
				cp[k] = v
			}
		}
		return cp
	}
	head, rest := childPath[:dot], childPath[dot+1:]
	for k, v := range parent {
		if k == head {
			if sub, ok := v.(map[string]any); ok {
				cp[k] = cloneWithoutChildPath(sub, rest)
				continue
			}
		}
		cp[k] = v
	}
	return cp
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
			child, ok := el.(map[string]any)
			if !ok && st.ScalarRows && scalarRowValue(el) {
				child, ok = map[string]any{EachScalarKey: el}, true
			}
			if ok && !emit(parent, child, st.KeyField, key) {
				return false
			}
		}
		return true
	}
	for _, parent := range parents {
		if st.IncludeParent && len(parent) > 0 {
			stripped := cloneWithoutChildPath(parent, st.ChildPath)
			if !emit(parent, stripped, "", "") {
				return out
			}
		}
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
				arrays := slices.ContainsFunc(keys, func(k string) bool { _, ok := child[k].([]any); return ok })
				for _, k := range keys {
					switch val := child[k].(type) {
					case []any:
						if !emitArray(parent, val, k) {
							return out
						}
					case map[string]any: // beside arrays an object is something else, such as an error or a summary
						if !arrays && len(val) > 0 && !emit(parent, val, st.KeyField, k) {
							return out
						}
					}
				}
			}
		default:
			if st.ScalarRows && scalarRowValue(child) && !emit(parent, map[string]any{EachScalarKey: child}, "", "") {
				return out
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
	if cp.Join != nil && cp.Join.FromCollection != "" {
		add(cp.Join.FromCollection)
	}
	if cp.TupleRows != nil && cp.TupleRows.ColumnsPath != "" {
		add(firstPathSegment(cp.TupleRows.ColumnsPath))
	}
	if cp.TreeWalk != nil {
		for _, rp := range cp.TreeWalk.RootPaths {
			add(firstPathSegment(rp))
		}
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
	if msg := ValidateTreeWalk(name, cp); msg != "" {
		return msg
	}
	if cp.TreeWalk != nil {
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
	if cp.SplitSep != "" {
		if !cp.ScalarRows {
			return fmt.Sprintf("collections.%s.splitSep requires scalarRows", name)
		}
		if len(cp.SplitSep) > 16 {
			return fmt.Sprintf("collections.%s.splitSep must be <= 16 bytes", name)
		}
	}
	if cp.TupleRows != nil {
		if msg := validateTupleRows(name, cp); msg != "" {
			return msg
		}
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
		if st.KeepParent && st.IncludeParent {
			return fmt.Sprintf("collections.%s.unnest[%d]: keepParent and includeParent are mutually exclusive", name, i)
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
	if cp.KeepLast && cp.Limit <= 0 {
		return fmt.Sprintf("collections.%s.keepLast requires limit > 0", name)
	}
	if msg := ValidateCollectionJoin(name, cp.Join, cols); msg != "" {
		return msg
	}
	return ""
}

func validateTupleRows(name string, cp CollectionPipelineSpec) string {
	tr := cp.TupleRows
	base := "collections." + name + ".tupleRows"
	if cp.ArrayPath == "" && len(cp.ArrayPaths) == 0 {
		return base + " requires arrayPath or arrayPaths"
	}
	if cp.AsArray || cp.ScalarRows {
		return base + " cannot be combined with asArray or scalarRows"
	}
	if tr.HeaderFromFirstRow && (tr.ColumnsPath != "" || tr.TupleField != "") {
		return base + ".headerFromFirstRow cannot be combined with columnsPath or tupleField"
	}
	if tr.TupleField != "" && strings.TrimSpace(tr.ColumnsPath) == "" {
		return base + ".tupleField requires columnsPath"
	}
	if len(tr.ColumnsPath) > 256 {
		return base + ".columnsPath must be <= 256 chars"
	}
	if len(tr.TupleField) > 256 || PathHasFanOut(tr.TupleField) {
		return base + ".tupleField must be a plain path <= 256 chars"
	}
	if tr.IntoField != "" {
		if tr.TupleField == "" {
			return base + ".intoField requires tupleField"
		}
		if !validHTMLFragmentName(tr.IntoField) {
			return fmt.Sprintf("%s.intoField must be an identifier of at most %d chars", base, MaxHTMLFragmentNameLen)
		}
	}
	if (tr.DefaultFirstHeader != "" || tr.DefaultHeaderFallback != "") && (tr.ColumnsPath == "" || tr.TupleField != "") {
		return base + ".defaultFirstHeader and defaultHeaderFallback require columnsPath without tupleField"
	}
	if len(tr.EmptyHeaderFallback) > 64 || len(tr.DefaultFirstHeader) > 64 || len(tr.DefaultHeaderFallback) > 64 {
		return base + " header fallback strings must be <= 64 chars"
	}
	if tr.MaxCols < 0 || tr.MaxCols > MaxAutoColumns {
		return fmt.Sprintf("%s.maxCols (%d) out of range 0..%d", base, tr.MaxCols, MaxAutoColumns)
	}
	if tr.HeaderMaxChars < 0 || tr.HeaderMaxChars > MaxAutoColumnsChars {
		return fmt.Sprintf("%s.headerMaxChars (%d) out of range 0..%d", base, tr.HeaderMaxChars, MaxAutoColumnsChars)
	}
	if tr.MinLength < 0 || tr.MinLength > MaxAutoColumns {
		return fmt.Sprintf("%s.minLength (%d) out of range 0..%d", base, tr.MinLength, MaxAutoColumns)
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
