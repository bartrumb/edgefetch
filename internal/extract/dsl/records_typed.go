package dsl

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// MaxRecordArrayItems caps the elements of a single `type: array` record value.
const MaxRecordArrayItems = 256

// RecordTypeSpec types one Stage 3 record field (`recordTypes`, PRIMITIVES-RFC P1).
//
// By default the field's value is its `recordFields` template result (a string), coerced to Type.
// When Path is set, the raw value at Path on the current row (sections) or active root object (emit)
// is coerced instead, so JSON arrays, numbers, and bools survive without a string round trip.
//
// YAML shorthand: `recordTypes: { price: number }` is `{ price: { type: number } }`.
type RecordTypeSpec struct {
	// Type is one of "string" (default), "int", "number", "bool", "array".
	Type string `json:"type,omitempty"`
	// Path reads the raw value at a dot-path on the row / active object instead of the template.
	Path string `json:"path,omitempty"`
	// Sep splits a string source into array elements (array type only); "" keeps one element.
	Sep string `json:"sep,omitempty"`
	// KeepEmpty emits JSON null for this field when it has no valid value (instead of omitting it).
	KeepEmpty bool `json:"keepEmpty,omitempty"`
	// OmitEmpty drops this field when it has no valid value even under scope-wide `keepEmptyRecordFields`
	// (PRIMITIVES-RFC P6: legacy records that keep some empty strings but omit other empty fields).
	// It cannot be combined with KeepEmpty.
	OmitEmpty bool `json:"omitEmpty,omitempty"`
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
		return fmt.Errorf("recordTypes entry must be a type string or {type, path, sep, keepEmpty, omitEmpty}: %w", err)
	}
	*r = RecordTypeSpec(p)
	return nil
}

// ValidRecordType reports whether t is a supported `recordTypes[*].type`.
func ValidRecordType(t string) bool {
	switch t {
	case "", "string", "int", "number", "bool", "array":
		return true
	}
	return false
}

// buildRecord expands one record from string templates (`fields`) and typed overrides (`types`).
// Keys are the union of both maps. `obj` is the row (sections) or active root (emit) used by `path`.
func buildRecord(fields map[string]string, types map[string]RecordTypeSpec, keepEmpty bool, lookup func(string) string, obj any) map[string]any {
	n := len(fields) + len(types)
	if n == 0 {
		return nil
	}
	rec := make(map[string]any, n)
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
		var src any
		if ts.Path != "" {
			src = GetByDotPath(obj, ts.Path)
			if ts.Type != "array" && PathHasFanOut(ts.Path) {
				src = FirstNonEmptyPathValue(src) // P5: only `type: array` keeps the whole fan-out list
			}
		} else if tmpl, has := fields[rk]; has {
			src = expandPlainTemplate(tmpl, lookup)
		} else {
			continue
		}
		if v, ok := coerceRecordValue(src, ts); ok {
			rec[rk] = v
		} else if (keepEmpty && !ts.OmitEmpty) || ts.KeepEmpty {
			rec[rk] = nil
		}
	}
	if len(rec) == 0 {
		return nil
	}
	return rec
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
func sanitizeRecordArray(arr []any) []any {
	out := arr[:0]
	for _, el := range arr {
		if sv, ok := el.(string); ok {
			sv = enforceStandaloneRecordStringInvariants(sv)
			if sv == "" {
				continue
			}
			out = append(out, sv)
			continue
		}
		out = append(out, el)
	}
	return out
}
