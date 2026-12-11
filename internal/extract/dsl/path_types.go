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
	return validateJSONTypeList("pathTypes", v.PathTypes)
}

// validateJSONTypeList checks a P30 type-name list (`pathTypes`, P3 `fieldTypes`): at most MaxPathTypes
// entries, each one of string, number, bool, array or object, without repeats.
func validateJSONTypeList(name string, types []string) string {
	if len(types) > MaxPathTypes {
		return name + " allows at most " + strconv.Itoa(MaxPathTypes) + " entries"
	}
	seen := make(map[string]bool, len(types))
	for _, t := range types {
		switch t {
		case "string", "number", "bool", "array", "object":
		default:
			return name + " entry " + strconv.Quote(t) + " must be string, number, bool, array or object"
		}
		if seen[t] {
			return name + " repeats " + strconv.Quote(t)
		}
		seen[t] = true
	}
	return ""
}

// ValidateConditionFieldTypes checks the P3 `fieldTypes` option on a condition leaf ("" when valid or unused).
func ValidateConditionFieldTypes(c ConditionSpec) string {
	if len(c.FieldTypes) == 0 {
		return ""
	}
	if (c.Field == "" && len(c.Fields) == 0) || c.Var != "" {
		return "fieldTypes requires field (and no var)"
	}
	return validateJSONTypeList("fieldTypes", c.FieldTypes)
}
