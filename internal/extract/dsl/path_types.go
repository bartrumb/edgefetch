package dsl

import (
	"encoding/json"
	"strconv"
)

// MaxPathTypes caps the P30 `pathTypes` list (one entry per JSON type).
const MaxPathTypes = 5

// jsonTypeName names the JSON type of a decoded value: string, number, bool, array or object ("" for null and
// anything else).
func jsonTypeName(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case float64, float32, int, int64, int32, uint, uint64, uint32, json.Number:
		return "number"
	case bool:
		return "bool"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return ""
}

// jsonTypeListed reports whether v's JSON type is one of types (P30 `pathTypes`).
func jsonTypeListed(v any, types []string) bool {
	name := jsonTypeName(v)
	if name == "" {
		return false
	}
	for _, t := range types {
		if t == name {
			return true
		}
	}
	return false
}

// ValidatePathTypes checks the P30 `pathTypes` list and returns "" or a short reason.
func ValidatePathTypes(v VarSpec) string {
	if len(v.PathTypes) == 0 {
		return ""
	}
	if len(v.Paths) == 0 && v.LenOf == "" {
		return "pathTypes requires paths or lenOf"
	}
	if len(v.PathTypes) > MaxPathTypes {
		return "pathTypes allows at most " + strconv.Itoa(MaxPathTypes) + " entries"
	}
	seen := make(map[string]bool, len(v.PathTypes))
	for _, t := range v.PathTypes {
		switch t {
		case "string", "number", "bool", "array", "object":
		default:
			return "pathTypes entry " + strconv.Quote(t) + " must be string, number, bool, array or object"
		}
		if seen[t] {
			return "pathTypes repeats " + strconv.Quote(t)
		}
		seen[t] = true
	}
	return ""
}
