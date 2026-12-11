package dsl

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// MaxRecordArrayItems caps the elements of a single `type: array` or `type: objects` record value.
const MaxRecordArrayItems = 256

// `type: objects` bounds (PRIMITIVES-RFC P1 extension, batch 14).
const (
	// MaxRecordObjectFields caps the sub-fields of one `type: objects` spec.
	MaxRecordObjectFields = 32
	// MaxRecordObjectDepth caps `type: objects` nesting: an objects field may hold objects sub-fields one level down.
	MaxRecordObjectDepth = 2
	// MaxRecordObjectCells caps the sub-field values (scalars, array elements and nested values) one record's
	// `type: objects` fields may emit in total, whatever the input size.
	MaxRecordObjectCells = 8192
	// MaxRecordObjectKeyBytes caps a `type: objects` sub-field name.
	MaxRecordObjectKeyBytes = 64
	// MaxRecordTypePaths caps `recordTypes[*].paths` and `recordTypes[*].valuePaths`.
	MaxRecordTypePaths = 8
	// MaxRecordTypeSteps caps `recordTypes[*].steps`.
	MaxRecordTypeSteps = 8
	// MaxRecordMapKeys caps `maxItems` on `type: map` record fields.
	MaxRecordMapKeys = 64
	// MaxRecordMapExcludeKeys caps `excludeKeys` on `type: map` record fields.
	MaxRecordMapExcludeKeys = 8
)

// RecordTypeSpec types one Stage 3 record field (`recordTypes`, PRIMITIVES-RFC P1).
//
// By default the field's value is its `recordFields` template result (a string), coerced to Type.
// When Path is set, the raw value at Path on the current row (sections) or active root object (emit)
// is coerced instead, so JSON arrays, numbers, and bools survive without a string round trip.
//
// YAML shorthand: `recordTypes: { price: number }` is `{ price: { type: number } }`.
type RecordTypeSpec struct {
	// Type is one of "string" (default), "int", "number", "bool", "array", "objects", "object", "map".
	Type string `json:"type,omitempty"`
	// Path reads the raw value at a dot-path on the row / active object instead of the template.
	Path string `json:"path,omitempty"`
	// Paths tries candidate dot-paths in order (`<= MaxRecordTypePaths`) and coerces the first one yielding a valid value.
	Paths []string `json:"paths,omitempty"`
	// Template expands a plain `{var}` template (as the sole source, or as fallback after `path` / `paths` miss).
	Template string `json:"template,omitempty"`
	// Steps applies bounded Stage 2 scalar steps (`<= MaxRecordTypeSteps`) to each candidate value before scalar coercion.
	Steps []StepSpec `json:"steps,omitempty"`
	// Sep splits a string source into array elements (array type only); "" keeps one element.
	Sep string `json:"sep,omitempty"`
	// KeepEmpty emits JSON null for this field when it has no valid value (instead of omitting it).
	KeepEmpty bool `json:"keepEmpty,omitempty"`
	// DefaultEmpty emits the type's empty JSON value (`""` for string, `[]` for array/objects, `{}` for map) when empty.
	DefaultEmpty bool `json:"defaultEmpty,omitempty"`
	// OmitEmpty drops this field when it has no valid value even under scope-wide `keepEmptyRecordFields`
	// (PRIMITIVES-RFC P6: legacy records that keep some empty strings but omit other empty fields).
	// It cannot be combined with KeepEmpty.
	OmitEmpty bool `json:"omitEmpty,omitempty"`
	// PreserveNewlines keeps `\n` line breaks on a string record field while still running Stage 3's UTF-8,
	// invisible-smuggling, `<` escaping, executable-URI drop, and unsafe-Markdown-link neutralization invariants.
	PreserveNewlines bool `json:"preserveNewlines,omitempty"`
	// UnlessField (on `type: objects` sub-fields) skips this sub-field when the named sibling sub-field already has a value.
	UnlessField string `json:"unlessField,omitempty"`
	// FirstOnly (on `type: objects` sub-fields) evaluates this sub-field only on the first kept object element (`idx == 0`).
	FirstOnly bool `json:"firstOnly,omitempty"`
	// UnwrapField (on `type: objects`) unwraps `el[unwrapField]` when it is a JSON object before reading sub-fields.
	UnwrapField string `json:"unwrapField,omitempty"`
	// WhenVar (on `type: objects`) keeps only object elements where the named element/item var resolves non-empty.
	WhenVar string `json:"whenVar,omitempty"`
	// ItemVars (on `type: objects`) declares element-local Stage 2 vars (`<= MaxEachVars`) evaluated lazily per object element.
	ItemVars map[string]VarSpec `json:"itemVars,omitempty"`
	// Fields types each element of a `type: objects` value: every object element of the array at Path becomes an
	// object of these sub-fields, each read at its own Path relative to the element and coerced like a top-level
	// field (so every scalar type, `array`, and one more level of `objects` work inside it).
	Fields map[string]RecordTypeSpec `json:"fields,omitempty"`
	// MaxItems caps the objects a `type: objects` value keeps (1..MaxRecordArrayItems; 0 means MaxRecordArrayItems)
	// or the keys a `type: map` value keeps (1..MaxRecordMapKeys; 0 means MaxRecordObjectFields).
	MaxItems int `json:"maxItems,omitempty"`
	// KeyField (`type: map` only) extracts each entry's map key from an array of `{keyField, ...}` objects.
	KeyField string `json:"keyField,omitempty"`
	// ValuePaths (`type: map` only) tries candidate dot-paths on each map entry ("" or "." reads scalar self).
	ValuePaths []string `json:"valuePaths,omitempty"`
	// ExcludeKeys (`type: map` only) skips matching entry keys (ASCII case-insensitive).
	ExcludeKeys []string `json:"excludeKeys,omitempty"`
	// MergePaths (`type: map` only) merges entries across all matching `paths` in order up to `maxItems`.
	MergePaths bool `json:"mergePaths,omitempty"`
	// Inline (`type: map`, top-level only) merges coerced map entries directly into the emitted record instead of nesting under the field key.
	Inline bool `json:"inline,omitempty"`
}

// UnmarshalJSON accepts either a bare type string or a full object.
func (r *RecordTypeSpec) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*r = RecordTypeSpec{Type: s}
		return nil
	}
	type plain RecordTypeSpec
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return fmt.Errorf("recordTypes entry must be a type string or {type, path, sep, keepEmpty, omitEmpty, preserveNewlines, fields, maxItems}: %w", err)
	}
	*r = RecordTypeSpec(p)
	return nil
}

// multilineRecordString tags a coerced `preserveNewlines: true` string value so Stage 3 sanitizes it with
// enforceMultilineRecordStringInvariants and unwraps it back to a plain Go `string` before returning Document.
type multilineRecordString string

// Tagged values for `defaultEmpty: true` so Stage 3 runs full sanitization on surviving elements/text while keeping
// the empty zero JSON value (`""`, `[]`, `{}`) when Stage 2 or Stage 3 leaves nothing.
type (
	defaultEmptyString string
	defaultEmptyArray  []any
	defaultEmptyMap    map[string]any
)

func wrapDefaultEmptyRecordValue(v any, vok bool, typ string) (any, bool) {
	switch typ {
	case "array", "objects":
		if vok {
			if arr, ok := v.([]any); ok {
				return defaultEmptyArray(arr), true
			}
		}
		return defaultEmptyArray{}, true
	case "map", "object":
		if vok {
			if m, ok := v.(map[string]any); ok {
				return defaultEmptyMap(m), true
			}
		}
		return defaultEmptyMap{}, true
	default: // "" | "string"
		if vok {
			if s, ok := v.(string); ok {
				return defaultEmptyString(s), true
			}
		}
		return defaultEmptyString(""), true
	}
}

// RecordTypes lists the supported `recordTypes[*].type` values in documentation order. Each is one case in
// coerceRecordValue (scalars and `array`) or coerceRecordObjects (`objects`); a new type is a new entry here plus
// one case there, and is then usable inside `objects` sub-fields too.
var RecordTypes = []string{"string", "int", "number", "bool", "array", "objects", "object", "map"}

// ValidRecordType reports whether t is a supported `recordTypes[*].type`.
func ValidRecordType(t string) bool {
	if t == "" {
		return true
	}
	for _, rt := range RecordTypes {
		if rt == t {
			return true
		}
	}
	return false
}

// ValidateRecordTypeSpec checks one `recordTypes` entry (depth 0) or one `type: objects` sub-field (depth >= 1) and
// returns "" or an error message relative to the entry. Mirrored by validateDslV2RecordTypes in
// hub/scripts/adapter-schema-and-docs.mjs; the shared case table pins that both accept and reject the same specs.
func ValidateRecordTypeSpec(ts RecordTypeSpec, depth int) string {
	if !ValidRecordType(ts.Type) {
		return fmt.Sprintf("type %q must be one of %s", ts.Type, strings.Join(RecordTypes, ", "))
	}
	if len(ts.Path) > 256 {
		return "path must be <= 256 chars"
	}
	if ts.Path != "" && len(ts.Paths) > 0 {
		return "path and paths are mutually exclusive"
	}
	if len(ts.Paths) > MaxRecordTypePaths {
		return fmt.Sprintf("paths has %d entries (max %d)", len(ts.Paths), MaxRecordTypePaths)
	}
	for i, p := range ts.Paths {
		if strings.TrimSpace(p) == "" || len(p) > 256 {
			return fmt.Sprintf("paths[%d] must be a non-empty string <= 256 chars", i)
		}
	}
	hasAnyPath := ts.Path != "" || len(ts.Paths) > 0
	if len(ts.Template) > 256 {
		return "template must be <= 256 chars"
	}
	if ts.Template != "" && (ts.Type == "objects" || ts.Type == "object" || ts.Type == "map") {
		return "template is not allowed with type objects or map (or object)"
	}
	if len(ts.Steps) > MaxRecordTypeSteps {
		return fmt.Sprintf("steps has %d entries (max %d)", len(ts.Steps), MaxRecordTypeSteps)
	}
	if len(ts.Steps) > 0 && (ts.Type == "array" || ts.Type == "objects" || ts.Type == "object") {
		return "steps is only allowed on scalar record fields"
	}
	if len(ts.Sep) > 16 {
		return "sep must be <= 16 chars"
	}
	if ts.KeepEmpty && ts.OmitEmpty {
		return "keepEmpty and omitEmpty are mutually exclusive"
	}
	if ts.DefaultEmpty {
		if ts.KeepEmpty || ts.OmitEmpty {
			return "defaultEmpty cannot be combined with keepEmpty or omitEmpty"
		}
		switch ts.Type {
		case "", "string", "array", "objects", "object", "map":
		default:
			return "defaultEmpty is only allowed on string, array, objects or map record fields (or object)"
		}
	}
	if ts.PreserveNewlines && ts.Type != "" && ts.Type != "string" {
		return "preserveNewlines is only allowed on string record fields"
	}
	if ts.PreserveNewlines && ts.DefaultEmpty {
		return "preserveNewlines cannot be combined with defaultEmpty"
	}
	if ts.FirstOnly && depth == 0 {
		return "firstOnly is only allowed on objects sub-fields"
	}
	if ts.UnlessField != "" && depth == 0 {
		return "unlessField is only allowed on objects sub-fields"
	}
	if len(ts.UnlessField) > MaxRecordObjectKeyBytes {
		return fmt.Sprintf("unlessField must be <= %d bytes", MaxRecordObjectKeyBytes)
	}
	if depth > 0 {
		if !hasAnyPath && ts.Template == "" && !ts.KeepEmpty && !ts.DefaultEmpty {
			return "objects sub-fields need a path or template"
		}
		if ts.OmitEmpty {
			return "omitEmpty is not allowed on objects sub-fields (empty sub-fields are omitted unless keepEmpty)"
		}
	}
	if ts.Type != "objects" && ts.Type != "object" && (ts.WhenVar != "" || len(ts.ItemVars) > 0) {
		return "whenVar and itemVars are only allowed with type objects or object"
	}
	if ts.Type != "map" {
		if ts.KeyField != "" || len(ts.ValuePaths) > 0 || len(ts.ExcludeKeys) > 0 || ts.MergePaths || ts.Inline {
			return "keyField, valuePaths, excludeKeys, mergePaths and inline are only allowed with type map"
		}
	}
	if ts.Type == "map" {
		if ts.Inline && depth > 0 {
			return "inline is not allowed on objects sub-fields"
		}
		if ts.Inline && (ts.KeepEmpty || ts.OmitEmpty || ts.DefaultEmpty) {
			return "inline cannot be combined with keepEmpty or omitEmpty (or defaultEmpty)"
		}
		if !hasAnyPath {
			return "type map needs a path"
		}
		if ts.Sep != "" {
			return "sep is not allowed with type map"
		}
		if len(ts.Fields) > 0 {
			return "fields is only allowed with type objects or object"
		}
		if ts.UnwrapField != "" {
			return "unwrapField is only allowed with type objects or object"
		}
		if ts.MaxItems < 0 || ts.MaxItems > MaxRecordMapKeys {
			return fmt.Sprintf("maxItems must be 0..%d", MaxRecordMapKeys)
		}
		if len(ts.KeyField) > 64 || (ts.KeyField != "" && strings.TrimSpace(ts.KeyField) == "") {
			return "keyField must be a non-empty string <= 64 chars when set"
		}
		if len(ts.ValuePaths) > MaxRecordTypePaths {
			return fmt.Sprintf("valuePaths has %d entries (max %d)", len(ts.ValuePaths), MaxRecordTypePaths)
		}
		for i, vp := range ts.ValuePaths {
			if len(vp) > 256 {
				return fmt.Sprintf("valuePaths[%d] must be <= 256 chars", i)
			}
		}
		if len(ts.ExcludeKeys) > MaxRecordMapExcludeKeys {
			return fmt.Sprintf("excludeKeys has %d entries (max %d)", len(ts.ExcludeKeys), MaxRecordMapExcludeKeys)
		}
		for _, ek := range ts.ExcludeKeys {
			if strings.TrimSpace(ek) == "" || len(ek) > MaxRecordObjectKeyBytes {
				return fmt.Sprintf("excludeKeys entries must be 1..%d bytes", MaxRecordObjectKeyBytes)
			}
		}
		if ts.MergePaths && len(ts.Paths) == 0 {
			return "mergePaths requires paths"
		}
		return ""
	}
	if ts.Type != "objects" && ts.Type != "object" {
		if len(ts.Fields) > 0 {
			return "fields is only allowed with type objects or object"
		}
		if ts.MaxItems != 0 {
			return "maxItems is only allowed with type objects or map"
		}
		if ts.UnwrapField != "" {
			return "unwrapField is only allowed with type objects or object"
		}
		return ""
	}
	if ts.Type == "object" && ts.MaxItems != 0 {
		return "maxItems is only allowed with type objects or map"
	}
	if depth >= MaxRecordObjectDepth {
		return fmt.Sprintf("type %s nests at most %d levels", ts.Type, MaxRecordObjectDepth)
	}
	if !hasAnyPath {
		return fmt.Sprintf("type %s needs a path", ts.Type)
	}
	if ts.Sep != "" {
		return fmt.Sprintf("sep is not allowed with type %s", ts.Type)
	}
	if ts.UnwrapField != "" && !validHTMLFragmentName(ts.UnwrapField) {
		return fmt.Sprintf("unwrapField must be an identifier of at most %d chars", MaxHTMLFragmentNameLen)
	}
	if ts.WhenVar != "" && !validHTMLFragmentName(ts.WhenVar) {
		return fmt.Sprintf("whenVar must be an identifier of at most %d chars", MaxHTMLFragmentNameLen)
	}
	if len(ts.ItemVars) > MaxEachVars {
		return fmt.Sprintf("itemVars allows at most %d entries", MaxEachVars)
	}
	for _, ivName := range sortedMapKeys(ts.ItemVars) {
		if !validHTMLFragmentName(ivName) || ivName == EachScalarKey {
			return fmt.Sprintf("itemVars: invalid name %q", ivName)
		}
		iv := ts.ItemVars[ivName]
		if iv.CollectLinks {
			return "itemVars." + ivName + ": collectLinks is top-level only"
		}
		if keys := eachPageScopedKeys(iv); len(keys) > 0 {
			return "itemVars." + ivName + ": page-scoped selector " + keys[0] + " is not allowed inside an element scope"
		}
		if msg := ValidateEachSpec(iv, 1); msg != "" {
			return "itemVars." + ivName + ": " + msg
		}
	}
	if len(ts.Fields) == 0 || len(ts.Fields) > MaxRecordObjectFields {
		return fmt.Sprintf("type %s needs 1..%d fields", ts.Type, MaxRecordObjectFields)
	}
	if ts.MaxItems < 0 || ts.MaxItems > MaxRecordArrayItems {
		return fmt.Sprintf("maxItems must be 0..%d", MaxRecordArrayItems)
	}
	for _, k := range sortedMapKeys(ts.Fields) {
		if k == "" || len(k) > MaxRecordObjectKeyBytes {
			return fmt.Sprintf("fields keys must be 1..%d bytes", MaxRecordObjectKeyBytes)
		}
		sub := ts.Fields[k]
		if sub.UnlessField != "" {
			if sub.UnlessField == k {
				return "fields." + k + ": unlessField cannot reference itself"
			}
			target, ok := ts.Fields[sub.UnlessField]
			if !ok {
				return fmt.Sprintf("fields.%s: unlessField %q is not a sibling field", k, sub.UnlessField)
			}
			if target.UnlessField != "" {
				return fmt.Sprintf("fields.%s: unlessField target %q cannot also declare unlessField", k, sub.UnlessField)
			}
		}
		if msg := ValidateRecordTypeSpec(sub, depth+1); msg != "" {
			return "fields." + k + ": " + msg
		}
	}
	return ""
}

// buildRecord expands one record from string templates (`fields`) and typed overrides (`types`).
// Keys are the union of both maps. `obj` is the row (sections) or active root (emit) used by `path`.
func buildRecord(fields map[string]string, types map[string]RecordTypeSpec, keepEmpty bool, lookup func(string) string, obj any) map[string]any {
	return buildRecordWithOpts(fields, types, keepEmpty, lookup, obj, "", ExecuteOptions{})
}

func buildRecordWithOpts(fields map[string]string, types map[string]RecordTypeSpec, keepEmpty bool, lookup func(string) string, obj any, origURL string, opts ExecuteOptions) map[string]any {
	n := len(fields) + len(types)
	if n == 0 {
		return nil
	}
	rec := make(map[string]any, n)
	cells := MaxRecordObjectCells // shared `type: objects` budget for this record
	for _, rk := range sortedMapKeys(fields) {
		if _, typed := types[rk]; typed {
			continue
		}
		val := strings.TrimSpace(expandPlainTemplate(fields[rk], lookup))
		if val != "" || keepEmpty {
			rec[rk] = val
		}
	}
	for _, rk := range sortedMapKeys(types) {
		ts := types[rk]
		v, ok := evalRecordTypeEntry(obj, ts, fields[rk], fields != nil && func() bool { _, h := fields[rk]; return h }(), lookup, 1, &cells, origURL, opts)
		if ts.DefaultEmpty {
			rec[rk], _ = wrapDefaultEmptyRecordValue(v, ok, ts.Type)
			continue
		}
		if ok {
			if ts.Type == "map" && ts.Inline {
				if mv, isMap := v.(map[string]any); isMap {
					for mk, mval := range mv {
						if _, exists := rec[mk]; !exists {
							rec[mk] = mval
						}
					}
					continue
				}
			}
			rec[rk] = v
		} else if !ts.Inline && ((keepEmpty && !ts.OmitEmpty) || ts.KeepEmpty) {
			rec[rk] = nil
		}
	}
	if len(rec) == 0 {
		return nil
	}
	return rec
}

func recordCandidatePaths(ts RecordTypeSpec) []string {
	if ts.Path != "" {
		return []string{ts.Path}
	}
	return ts.Paths
}

// readSingleRecordPath reads one dot-path for a typed field. Only list types (`array`, `objects`) keep a whole P5 fan-out list.
func readSingleRecordPath(obj any, p string, typ string) any {
	if p == "." {
		return obj
	}
	src := GetByDotPath(obj, p)
	if typ != "array" && typ != "objects" && !(typ == "map" && PathHasFanOut(p)) && PathHasFanOut(p) {
		src = FirstNonEmptyPathValue(src)
	}
	return src
}

func evalRecordTypeEntry(obj any, ts RecordTypeSpec, tmpl string, hasTmpl bool, lookup func(string) string, depth int, cells *int, origURL string, opts ExecuteOptions) (any, bool) {
	activeMap, _ := obj.(map[string]any)
	applySteps := func(raw any) any {
		if len(ts.Steps) == 0 || raw == nil {
			return raw
		}
		return runStepPipeline(raw, ts.Steps, activeMap, lookup, origURL, opts)
	}
	cands := recordCandidatePaths(ts)
	if ts.Type == "map" {
		if len(cands) == 0 {
			return nil, false
		}
		if ts.MergePaths && len(cands) > 1 {
			sources := make([]any, 0, len(cands))
			for _, p := range cands {
				if src := readSingleRecordPath(obj, p, ts.Type); src != nil {
					sources = append(sources, src)
				}
			}
			return coerceRecordMapSources(sources, ts, activeMap, lookup, cells, origURL, opts)
		}
		for _, p := range cands {
			src := readSingleRecordPath(obj, p, ts.Type)
			if v, ok := coerceRecordMapSources([]any{src}, ts, activeMap, lookup, cells, origURL, opts); ok {
				return v, true
			}
		}
		return nil, false
	}
	if len(cands) > 0 {
		for _, p := range cands {
			rawPathVal := readSingleRecordPath(obj, p, ts.Type)
			if ts.Type == "object" && p == "." && rawPathVal == nil {
				rawPathVal = map[string]any{}
			}
			src := applySteps(rawPathVal)
			if ts.Type == "object" {
				if v, ok := coerceRecordSingleObjectWithOpts(src, p == ".", ts, lookup, depth, cells, origURL, opts); ok {
					return v, true
				}
				continue
			}
			if v, ok := coerceTypedRecordValueWithOpts(src, ts, lookup, depth, cells, origURL, opts); ok {
				return v, true
			}
		}
		if ts.Template == "" && !hasTmpl {
			return nil, false
		}
	}
	if ts.Type == "objects" || ts.Type == "object" {
		return nil, false
	}
	effTmpl := ts.Template
	if effTmpl == "" {
		if !hasTmpl {
			return nil, false
		}
		effTmpl = tmpl
	}
	src := applySteps(expandPlainTemplate(effTmpl, lookup))
	return coerceTypedRecordValueWithOpts(src, ts, lookup, depth, cells, origURL, opts)
}

func coerceRecordMapSources(sources []any, ts RecordTypeSpec, activeMap map[string]any, lookup func(string) string, cells *int, origURL string, opts ExecuteOptions) (any, bool) {
	limit := ts.MaxItems
	if limit <= 0 {
		limit = MaxRecordObjectFields
	} else if limit > MaxRecordMapKeys {
		limit = MaxRecordMapKeys
	}
	var excl map[string]bool
	if len(ts.ExcludeKeys) > 0 {
		excl = make(map[string]bool, len(ts.ExcludeKeys))
		for _, ek := range ts.ExcludeKeys {
			excl[asciiLowerString(strings.TrimSpace(ek))] = true
		}
	}
	extractVal := func(rawVal any) string {
		var picked any
		if len(ts.ValuePaths) == 0 {
			picked = rawVal
		} else {
			for _, vp := range ts.ValuePaths {
				var cand any
				if vp == "" || vp == "." {
					if _, isMap := rawVal.(map[string]any); !isMap {
						cand = rawVal
					}
				} else {
					cand = GetByDotPath(rawVal, vp)
				}
				if s := strings.TrimSpace(ScalarToString(cand)); s != "" {
					picked = cand
					break
				}
			}
		}
		if picked == nil {
			return ""
		}
		if len(ts.Steps) > 0 {
			picked = runStepPipeline(picked, ts.Steps, activeMap, lookup, origURL, opts)
		}
		return strings.TrimSpace(ScalarToString(picked))
	}

	out := make(map[string]any)
	addEntry := func(rawKey string, rawVal any) {
		if len(out) >= limit || *cells <= 0 {
			return
		}
		k := enforceStandaloneRecordStringInvariants(strings.TrimSpace(rawKey))
		if k == "" {
			return
		}
		if len(k) > MaxRecordObjectKeyBytes {
			k = truncateUTF8BytesSafe(k, MaxRecordObjectKeyBytes)
			k = strings.TrimSpace(k)
			if k == "" {
				return
			}
		}
		if excl != nil && excl[asciiLowerString(k)] {
			return
		}
		if _, dup := out[k]; dup {
			return
		}
		*cells--
		s := extractVal(rawVal)
		if s == "" {
			if ts.KeepEmpty {
				out[k] = nil
			}
			return
		}
		if sv := enforceStandaloneRecordStringInvariants(s); sv != "" {
			out[k] = sv
		} else if ts.KeepEmpty {
			out[k] = nil
		}
	}

	for _, src := range sources {
		if len(out) >= limit || *cells <= 0 {
			break
		}
		switch tv := src.(type) {
		case map[string]any:
			for _, k := range sortedMapKeys(tv) {
				if len(out) >= limit || *cells <= 0 {
					break
				}
				addEntry(k, tv[k])
			}
		case []any:
			if ts.KeyField == "" {
				continue
			}
			for _, el := range tv {
				if len(out) >= limit || *cells <= 0 {
					break
				}
				em, ok := el.(map[string]any)
				if !ok {
					continue
				}
				k := ScalarToString(GetByDotPath(em, ts.KeyField))
				addEntry(k, em)
			}
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func coerceTypedRecordValueWithOpts(v any, ts RecordTypeSpec, lookup func(string) string, depth int, cells *int, origURL string, opts ExecuteOptions) (any, bool) {
	if ts.Type == "objects" {
		return coerceRecordObjectsWithOpts(v, ts, lookup, depth, cells, origURL, opts)
	}
	if ts.Type == "object" {
		return coerceRecordSingleObjectWithOpts(v, false, ts, lookup, depth, cells, origURL, opts)
	}
	return coerceRecordValue(v, ts)
}

func coerceRecordSingleObjectWithOpts(v any, allowEmptyMap bool, ts RecordTypeSpec, lookup func(string) string, depth int, cells *int, origURL string, opts ExecuteOptions) (any, bool) {
	src := v
	if allowEmptyMap {
		if m, ok := src.(map[string]any); ok && len(m) == 0 {
			src = []any{m}
		}
	}
	asObjs := ts
	asObjs.Type = "objects"
	asObjs.MaxItems = 1
	res, ok := coerceRecordObjectsWithOpts(src, asObjs, lookup, depth, cells, origURL, opts)
	if !ok {
		return nil, false
	}
	arr, okA := res.([]any)
	if !okA || len(arr) == 0 {
		return nil, false
	}
	m, okM := arr[0].(map[string]any)
	if !okM || len(m) == 0 {
		return nil, false
	}
	return m, true
}

func recordObjectsUsesEachScalarKey(ts RecordTypeSpec) bool {
	for _, iv := range ts.ItemVars {
		for _, p := range iv.Paths {
			if p == EachScalarKey || strings.HasPrefix(p, EachScalarKey+".") {
				return true
			}
		}
	}
	for _, f := range ts.Fields {
		if f.Path == EachScalarKey || strings.HasPrefix(f.Path, EachScalarKey+".") {
			return true
		}
		for _, p := range f.Paths {
			if p == EachScalarKey || strings.HasPrefix(p, EachScalarKey+".") {
				return true
			}
		}
	}
	return false
}

func coerceRecordObjectsWithOpts(v any, ts RecordTypeSpec, lookup func(string) string, depth int, cells *int, origURL string, opts ExecuteOptions) (any, bool) {
	if depth > MaxRecordObjectDepth || len(ts.Fields) == 0 {
		return nil, false
	}
	var elems []any
	switch t := v.(type) {
	case []any:
		elems = t
	case map[string]any:
		if len(t) == 0 {
			return nil, false
		}
		elems = []any{t}
	default:
		return nil, false
	}
	limit := ts.MaxItems
	if limit <= 0 || limit > MaxRecordArrayItems {
		limit = MaxRecordArrayItems
	}
	keys := sortedMapKeys(ts.Fields)
	wrapScalars := ts.WhenVar != "" && recordObjectsUsesEachScalarKey(ts)
	var out []any
	for _, el := range elems {
		if len(out) >= limit || *cells <= 0 {
			break
		}
		m, ok := el.(map[string]any)
		if !ok {
			if wrapScalars && scalarRowValue(el) {
				m = map[string]any{EachScalarKey: el}
			} else {
				continue
			}
		}
		if ts.UnwrapField != "" {
			if inner, okIn := m[ts.UnwrapField].(map[string]any); okIn {
				m = inner
			}
		}
		elLk := lookup
		if len(ts.ItemVars) > 0 {
			elLk = eachVarsLookup(m, ts.ItemVars, lookup, origURL, opts)
		}
		if ts.WhenVar != "" && strings.TrimSpace(elLk(ts.WhenVar)) == "" {
			continue
		}
		isFirstKept := len(out) == 0
		o := make(map[string]any, len(keys))
		hasValue := false
		evalSub := func(k string, sub RecordTypeSpec) {
			if *cells <= 0 {
				return
			}
			*cells--
			var val any
			var vok bool
			if !sub.FirstOnly || isFirstKept {
				val, vok = evalRecordTypeEntry(m, sub, "", false, elLk, depth+1, cells, origURL, opts)
				if arr, isArr := val.([]any); vok && isArr && sub.Type == "array" {
					if len(arr) > *cells {
						arr = arr[:*cells]
					}
					*cells -= len(arr)
					val, vok = arr, len(arr) > 0
				}
			}
			if sub.DefaultEmpty {
				o[k], _ = wrapDefaultEmptyRecordValue(val, vok, sub.Type)
				hasValue = true
			} else if vok {
				o[k] = val
				hasValue = true
			} else if sub.KeepEmpty {
				o[k] = nil
			}
		}
		for _, k := range keys {
			sub := ts.Fields[k]
			if sub.UnlessField == "" {
				evalSub(k, sub)
			}
		}
		for _, k := range keys {
			sub := ts.Fields[k]
			if sub.UnlessField != "" {
				if existing, has := o[sub.UnlessField]; has && existing != nil {
					continue
				}
				evalSub(k, sub)
			}
		}
		if hasValue {
			out = append(out, o)
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

// coerceRecordValue converts a normalized DSL value to the requested record type.
// It never allocates more than MaxRecordArrayItems elements and rejects NaN/Inf.
func coerceRecordValue(v any, ts RecordTypeSpec) (any, bool) {
	switch ts.Type {
	case "int":
		f, ok := ValueToFloat(v)
		if !ok || f > math.MaxInt64 || f < math.MinInt64 {
			return nil, false
		}
		return int64(f), true
	case "number":
		f, ok := ValueToFloat(v)
		if !ok {
			return nil, false
		}
		return f, true
	case "bool":
		switch t := v.(type) {
		case bool:
			return t, true
		case string:
			switch strings.ToLower(strings.TrimSpace(t)) {
			case "true":
				return true, true
			case "false":
				return false, true
			}
		}
		return nil, false
	case "array":
		var out []any
		switch t := v.(type) {
		case []any:
			for _, el := range t {
				if len(out) >= MaxRecordArrayItems {
					break
				}
				if sv, ok := recordArrayScalar(el); ok {
					out = append(out, sv)
				}
			}
		case string:
			parts := []string{t}
			if ts.Sep != "" {
				parts = strings.Split(t, ts.Sep)
			}
			for _, p := range parts {
				if len(out) >= MaxRecordArrayItems {
					break
				}
				if p = strings.TrimSpace(p); p != "" {
					out = append(out, p)
				}
			}
		default:
			if sv, ok := recordArrayScalar(v); ok {
				out = append(out, sv)
			}
		}
		if len(out) == 0 {
			return nil, false
		}
		return out, true
	default: // "string" / ""
		s := strings.TrimSpace(ScalarToString(v))
		if s == "" {
			return nil, false
		}
		if ts.PreserveNewlines {
			return multilineRecordString(s), true
		}
		return s, true
	}
}

// recordArrayScalar keeps scalar array elements (non-empty strings, finite numbers, bools); objects/arrays/nil are dropped.
func recordArrayScalar(el any) (any, bool) {
	switch t := el.(type) {
	case string:
		s := strings.TrimSpace(t)
		return s, s != ""
	case bool:
		return t, true
	case json.Number, float64, int, int64:
		f, ok := ValueToFloat(t)
		return f, ok
	}
	return nil, false
}

// sanitizeRecordArray applies the Stage 3 record string backstop to every string element, dropping emptied ones.
// `type: objects` elements are sanitized field by field (sanitizeRecordObject) and dropped when nothing survives.
func sanitizeRecordArray(arr []any) []any {
	out := arr[:0]
	for _, el := range arr {
		switch t := el.(type) {
		case string:
			sv := enforceStandaloneRecordStringInvariants(t)
			if sv == "" {
				continue
			}
			out = append(out, sv)
		case multilineRecordString:
			sv := enforceMultilineRecordStringInvariants(string(t))
			if sv == "" {
				continue
			}
			out = append(out, sv)
		case map[string]any:
			if sanitizeRecordObject(t) {
				out = append(out, t)
			}
		default:
			out = append(out, el)
		}
	}
	return out
}

// sanitizeRecordObject applies the Stage 3 backstop to one `type: objects` element in place: strings are cleaned
// (emptied ones dropped), arrays recurse through sanitizeRecordArray (emptied ones dropped), and explicit keepEmpty
// nulls stay. It reports whether any non-null value survives. Recursion depth is bounded by MaxRecordObjectDepth.
func sanitizeRecordObject(o map[string]any) bool {
	hasValue := false
	for k, v := range o {
		switch t := v.(type) {
		case string:
			if sv := enforceStandaloneRecordStringInvariants(t); sv != "" {
				o[k] = sv
				hasValue = true
			} else {
				delete(o, k)
			}
		case defaultEmptyString:
			o[k] = enforceStandaloneRecordStringInvariants(string(t))
			hasValue = true
		case multilineRecordString:
			if sv := enforceMultilineRecordStringInvariants(string(t)); sv != "" {
				o[k] = sv
				hasValue = true
			} else {
				delete(o, k)
			}
		case defaultEmptyArray:
			cleaned := sanitizeRecordArray([]any(t))
			if cleaned == nil {
				cleaned = []any{}
			}
			o[k] = cleaned
			hasValue = true
		case []any:
			if cleaned := sanitizeRecordArray(t); len(cleaned) > 0 {
				o[k] = cleaned
				hasValue = true
			} else {
				delete(o, k)
			}
		case defaultEmptyMap:
			m := map[string]any(t)
			sanitizeRecordObject(m)
			if m == nil {
				m = map[string]any{}
			}
			o[k] = m
			hasValue = true
		case map[string]any:
			if sanitizeRecordObject(t) {
				hasValue = true
			} else {
				delete(o, k)
			}
		case nil:
		default:
			hasValue = true
		}
	}
	return hasValue
}
