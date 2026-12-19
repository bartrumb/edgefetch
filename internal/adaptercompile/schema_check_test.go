package adaptercompile

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// schemaKeywords are the JSON Schema keywords that schemaChecker applies, and those that only inform people.
var schemaKeywords = words(`$ref type enum const pattern minLength maxLength minimum maximum items minItems maxItems
	contains maxContains minContains uniqueItems properties additionalProperties propertyNames required minProperties
	maxProperties dependentRequired allOf anyOf oneOf not if then else
	$schema $id $defs $comment title description default examples`)

type schemaChecker struct {
	t    *testing.T
	root map[string]any
}

func newSchemaChecker(t *testing.T, raw []byte) schemaChecker {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	return schemaChecker{t, root}
}

func (c schemaChecker) resolve(ref string) any {
	var at any = c.root
	for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		m, _ := at.(map[string]any)
		if at = m[part]; at == nil {
			c.t.Fatalf("the schema refers to %q, which does not exist", ref)
		}
	}
	return at
}

// errors returns what is wrong with v according to schema s. Values are as encoding/json decodes them.
func (c schemaChecker) errors(s, v any, path string) (bad []string) {
	fail := func(format string, args ...any) { bad = append(bad, path+": "+fmt.Sprintf(format, args...)) }
	if allowed, isBool := s.(bool); isBool {
		if !allowed {
			fail("not allowed")
		}
		return bad
	}
	m := s.(map[string]any)
	for k := range m {
		if !slices.Contains(schemaKeywords, k) {
			c.t.Fatalf("schemaChecker does not know the keyword %q", k)
		}
	}
	passes := func(sub, v any) bool { return len(c.errors(sub, v, path)) == 0 }
	list := func(key string) []any { l, _ := m[key].([]any); return l }
	within := func(n float64, least, most, what string) {
		if limit, ok := m[least].(float64); ok && n < limit {
			fail("%v %s, fewer than %v", n, what, limit)
		}
		if limit, ok := m[most].(float64); ok && n > limit {
			fail("%v %s, more than %v", n, what, limit)
		}
	}

	if ref, ok := m["$ref"].(string); ok {
		bad = append(bad, c.errors(c.resolve(ref), v, path)...)
	}
	if want, ok := m["type"]; ok && !hasSchemaType(want, v) {
		fail("is no %v", want)
		return bad
	}
	if want, ok := m["const"]; ok && !reflect.DeepEqual(want, v) {
		fail("is not %v", want)
	}
	if enum := list("enum"); enum != nil && !slices.ContainsFunc(enum, func(e any) bool { return reflect.DeepEqual(e, v) }) {
		fail("%v is not in %v", v, enum)
	}
	switch v := v.(type) {
	case string:
		within(float64(utf8.RuneCountInString(v)), "minLength", "maxLength", "characters")
		if p, ok := m["pattern"].(string); ok && !compiledPattern(p).MatchString(v) {
			fail("%q does not match %s", v, p)
		}
	case float64:
		within(v, "minimum", "maximum", "as a number")
	case []any:
		bad = append(bad, c.listErrors(m, v, path)...)
		within(float64(len(v)), "minItems", "maxItems", "items")
	case map[string]any:
		bad = append(bad, c.objectErrors(m, v, path)...)
		within(float64(len(v)), "minProperties", "maxProperties", "keys")
	}

	count := func(branches []any) (n int) {
		for _, b := range branches {
			if passes(b, v) {
				n++
			}
		}
		return n
	}
	for _, b := range list("allOf") {
		bad = append(bad, c.errors(b, v, path)...)
	}
	if b := list("anyOf"); b != nil && count(b) == 0 {
		fail("matches nothing in anyOf")
	}
	if b := list("oneOf"); b != nil && count(b) != 1 {
		fail("matches %d of oneOf", count(b))
	}
	if b, ok := m["not"]; ok && passes(b, v) {
		fail("matches a forbidden combination")
	}
	if condition, ok := m["if"]; ok {
		branch := "else"
		if passes(condition, v) {
			branch = "then"
		}
		if b, ok := m[branch]; ok {
			bad = append(bad, c.errors(b, v, path)...)
		}
	}
	return bad
}

func (c schemaChecker) listErrors(m map[string]any, v []any, path string) (bad []string) {
	matching := 0
	for i, item := range v {
		if items, ok := m["items"]; ok {
			bad = append(bad, c.errors(items, item, indexed(path, i))...)
		}
		if sub, ok := m["contains"]; ok && len(c.errors(sub, item, path)) == 0 {
			matching++
		}
		if m["uniqueItems"] == true && slices.ContainsFunc(v[:i], func(e any) bool { return reflect.DeepEqual(e, item) }) {
			bad = append(bad, indexed(path, i)+": is a repetition")
		}
	}
	if _, ok := m["contains"]; ok {
		least, ok := m["minContains"].(float64)
		if !ok {
			least = 1
		}
		most, limited := m["maxContains"].(float64)
		if float64(matching) < least || (limited && float64(matching) > most) {
			bad = append(bad, fmt.Sprintf("%s: %d items match contains", path, matching))
		}
	}
	return bad
}

func (c schemaChecker) objectErrors(m, v map[string]any, path string) (bad []string) {
	required, _ := m["required"].([]any)
	for _, k := range required {
		if _, ok := v[k.(string)]; !ok {
			bad = append(bad, fmt.Sprintf("%s: has no %v", path, k))
		}
	}
	needs, _ := m["dependentRequired"].(map[string]any)
	for k, others := range needs {
		for _, o := range others.([]any) {
			if v[k] != nil && v[o.(string)] == nil {
				bad = append(bad, fmt.Sprintf("%s: %s needs %v", path, k, o))
			}
		}
	}
	known, _ := m["properties"].(map[string]any)
	for k, item := range v {
		if names, ok := m["propertyNames"]; ok {
			bad = append(bad, c.errors(names, k, path+" key "+k)...)
		}
		if sub, ok := known[k]; ok {
			bad = append(bad, c.errors(sub, item, joinPath(path, k))...)
		} else if rest, ok := m["additionalProperties"]; ok {
			bad = append(bad, c.errors(rest, item, joinPath(path, k))...)
		}
	}
	return bad
}

func hasSchemaType(want, v any) bool {
	if l, ok := want.([]any); ok {
		return slices.ContainsFunc(l, func(w any) bool { return hasSchemaType(w, v) })
	}
	switch v := v.(type) {
	case string:
		return want == "string"
	case bool:
		return want == "boolean"
	case float64:
		return want == "number" || (want == "integer" && v == float64(int64(v)))
	case []any:
		return want == "array"
	case map[string]any:
		return want == "object"
	}
	return want == "null"
}
