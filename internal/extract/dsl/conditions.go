package dsl

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"
)

// PRIMITIVES-RFC P3 bounds for structured conditions.
const (
	MaxConditionDepth      = 3        // nesting levels of all/any groups below the root condition
	MaxConditionLeaves     = 16       // comparison leaves per condition tree
	MaxConditionFields     = 16       // multi-field OR shorthand paths per leaf
	MaxConditionFieldBytes = 256      // max byte length per `fields` entry
	MaxConditionRegexBytes = 512      // `matches` pattern length
	MaxConditionMatchInput = 64 << 10 // `matches` subject bytes considered
	maxConditionRegexCache = 256
)

// ValidConditionOp reports whether op is a supported leaf comparison.
func ValidConditionOp(op string) bool {
	switch op {
	case "equals", "notEquals", "in", "notIn", "contains",
		"prefix", "notPrefix", "suffix", "notSuffix",
		"gt", "gte", "lt", "lte", "exists", "truthy",
		"matches", "lenEq", "lenGte", "lenLte",
		"prerelease":
		return true
	}
	return false
}

func isConditionGroup(c ConditionSpec) bool { return len(c.All) > 0 || len(c.Any) > 0 }

// evalConditionAny evaluates a leaf or an all/any group; trees deeper than MaxConditionDepth fail closed.
func evalConditionAny(cond ConditionSpec, currentVal any, obj any, varLookup func(string) string, depth int) bool {
	if depth > MaxConditionDepth {
		return false
	}
	var res bool
	if isConditionGroup(cond) {
		res = true
		for _, c := range cond.All {
			if !evalConditionAny(c, currentVal, obj, varLookup, depth+1) {
				res = false
				break
			}
		}
		if res && len(cond.Any) > 0 {
			res = false
			for _, c := range cond.Any {
				if evalConditionAny(c, currentVal, obj, varLookup, depth+1) {
					res = true
					break
				}
			}
		}
	} else if len(cond.Fields) > 0 {
		leaf := cond
		leaf.Fields = nil
		leaf.Not = false
		for _, f := range cond.Fields {
			leaf.Field = f
			if evalConditionLeaf(leaf, currentVal, obj, varLookup) {
				res = true
				break
			}
		}
	} else {
		res = evalConditionLeaf(cond, currentVal, obj, varLookup)
	}
	if cond.Not {
		return !res
	}
	return res
}

// conditionLen is the element count of an array, key count of an object, or rune count of a scalar (nil is 0).
func conditionLen(v any) int {
	switch t := v.(type) {
	case nil:
		return 0
	case []any:
		return len(t)
	case map[string]any:
		return len(t)
	case string:
		return utf8.RuneCountInString(t)
	}
	return utf8.RuneCountInString(ScalarToString(v))
}

func conditionNumRHS(cond ConditionSpec, s string) (float64, bool) {
	if cond.Num != nil {
		return *cond.Num, true
	}
	return ValueToFloat(s)
}

var conditionRegexCache sync.Map // key: "i:"/"c:" + pattern -> *regexp.Regexp
var conditionRegexCount int64
var conditionRegexMu sync.Mutex

func compileConditionRegex(pattern string, ignoreCase bool) (*regexp.Regexp, error) {
	if len(pattern) > MaxConditionRegexBytes {
		return nil, fmt.Errorf("pattern exceeds %d bytes", MaxConditionRegexBytes)
	}
	key := "c:" + pattern
	if ignoreCase {
		key = "i:" + pattern
	}
	if re, ok := conditionRegexCache.Load(key); ok {
		return re.(*regexp.Regexp), nil
	}
	src := pattern
	if ignoreCase {
		src = "(?i)" + pattern
	}
	re, err := regexp.Compile(src) // RE2: linear time, no backreferences
	if err != nil {
		return nil, err
	}
	conditionRegexMu.Lock()
	if conditionRegexCount < maxConditionRegexCache {
		conditionRegexCache.Store(key, re)
		conditionRegexCount++
	}
	conditionRegexMu.Unlock()
	return re, nil
}

func conditionRegexMatch(pattern string, ignoreCase bool, subject string) bool {
	re, err := compileConditionRegex(pattern, ignoreCase)
	if err != nil {
		return false
	}
	if len(subject) > MaxConditionMatchInput {
		subject = subject[:MaxConditionMatchInput]
	}
	return re.MatchString(subject)
}

// ValidateConditionTree enforces the P3 compile-time bounds. allowVars=false (guards, variants) rejects
// `var` / `valueVar`, which cannot resolve before Stage 2.
func ValidateConditionTree(c ConditionSpec, allowVars bool) error {
	leaves := 0
	return validateConditionNode(c, allowVars, 0, &leaves)
}

func validateConditionNode(c ConditionSpec, allowVars bool, depth int, leaves *int) error {
	if depth > MaxConditionDepth {
		return fmt.Errorf("condition nesting exceeds depth %d", MaxConditionDepth)
	}
	if isConditionGroup(c) {
		if c.Op != "" || c.Field != "" || len(c.Fields) > 0 || c.Var != "" || c.Value != "" || c.ValueVar != "" || len(c.Values) > 0 || c.Num != nil || c.CaseInsensitive || len(c.FieldTypes) > 0 {
			return fmt.Errorf("an all/any group cannot also set op/field/fields/var/value/valueVar/values/num/caseInsensitive/fieldTypes")
		}
		for _, ch := range append(append([]ConditionSpec{}, c.All...), c.Any...) {
			if err := validateConditionNode(ch, allowVars, depth+1, leaves); err != nil {
				return err
			}
		}
		return nil
	}
	*leaves++
	if *leaves > MaxConditionLeaves {
		return fmt.Errorf("condition has more than %d leaves", MaxConditionLeaves)
	}
	if c.Fields != nil {
		if c.Field != "" || c.Var != "" {
			return fmt.Errorf("fields cannot be combined with field or var")
		}
		if len(c.Fields) == 0 || len(c.Fields) > MaxConditionFields {
			return fmt.Errorf("fields must contain 1..16 non-empty field paths")
		}
		for _, f := range c.Fields {
			if strings.TrimSpace(f) == "" || len(f) > MaxConditionFieldBytes {
				return fmt.Errorf("fields entries must be non-empty strings of <= 256 bytes")
			}
		}
	}
	if !ValidConditionOp(c.Op) {
		return fmt.Errorf("condition op %q is invalid", c.Op)
	}
	if !allowVars && (c.Var != "" || c.ValueVar != "") {
		return fmt.Errorf("var/valueVar are not available in guard or variant conditions")
	}
	if msg := ValidateConditionCaseInsensitive(c); msg != "" {
		return fmt.Errorf("%s", msg)
	}
	if msg := ValidateConditionFieldTypes(c); msg != "" {
		return fmt.Errorf("%s", msg)
	}
	if c.ValueVar != "" && (c.Value != "" || c.Num != nil) {
		return fmt.Errorf("valueVar cannot be combined with value or num")
	}
	switch c.Op {
	case "matches":
		if c.ValueVar != "" {
			return fmt.Errorf("matches takes a literal value pattern, not valueVar")
		}
		if strings.TrimSpace(c.Value) == "" {
			return fmt.Errorf("matches requires a value pattern")
		}
		if _, err := compileConditionRegex(c.Value, c.IgnoreCase); err != nil {
			return fmt.Errorf("matches pattern: %w", err)
		}
	case "prerelease":
		if c.Value != "" || c.ValueVar != "" || len(c.Values) > 0 || c.Num != nil {
			return fmt.Errorf("prerelease takes no value, valueVar, values or num")
		}
	case "lenEq", "lenGte", "lenLte":
		if c.Num == nil && c.ValueVar == "" {
			if _, ok := ValueToFloat(c.Value); !ok {
				return fmt.Errorf("%s requires num, a numeric value, or valueVar", c.Op)
			}
		}
	}
	return nil
}
