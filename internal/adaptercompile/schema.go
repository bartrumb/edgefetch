package adaptercompile

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
)

const schemaAbout = "Schema for EdgeFetch declarative site adapter manifests " +
	"(`internal/extract/adapters/<category>/<id>/adapter.yaml` and `internal/extract/manifests/*.yaml`). " +
	"Supports DSL v1, bounded 3-stage DSL v2 (`dsl: 2`), and explicit route-level Go formatter `uses:` references."

const usesAbout = "Single-source-of-truth Go formatter reference (`shared/<pkg>`, `engines/<pkg>`, `self/<fn>`, " +
	"or `legacy/<name>`). Mutually exclusive with `extract`, `dslV2`, and HTML `mode`."

func newObject() *object { return &object{vals: map[string]any{}} }

func (o *object) set(key string, v any) *object {
	if !o.has(key) {
		o.keys = append(o.keys, key)
	}
	o.vals[key] = v
	return o
}

// MarshalJSON writes the keys in order and leaves <, > and & alone.
func (o *object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	b.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		if err := enc.Encode(k); err != nil {
			return nil, err
		}
		b.WriteByte(':')
		if err := enc.Encode(o.vals[k]); err != nil {
			return nil, err
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// schemaBuilder turns Go types and the rule tables into a JSON Schema.
type schemaBuilder struct{ defs *object }

// buildSchema returns docs/adapters/adapter.schema.json. The formatters are the names that `uses:` accepts.
func buildSchema(f formatters) ([]byte, error) {
	b := schemaBuilder{defs: newObject()}
	b.addUses(f)
	root := newObject().
		set("$schema", "https://json-schema.org/draft/2020-12/schema").
		set("$id", "https://edgefetch.dev/schemas/adapter.schema.json").
		set("title", "EdgeFetch Declarative Site Adapter Manifest").
		set("description", schemaAbout)
	manifest := b.object(manifestType, rule{})
	for _, k := range manifest.keys {
		root.set(k, manifest.vals[k])
	}
	root.set("allOf", mustTree(manifestKeysTogether)).set("$defs", b.defs)

	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(root)
	return out.Bytes(), err
}

// mustTree decodes one of the schema constants of this package.
func mustTree(src string) any {
	v, err := decodeTree([]byte(src))
	if err != nil {
		panic("adaptercompile: bad schema constant: " + err.Error())
	}
	return v
}

func ref(name string) *object { return newObject().set("$ref", "#/$defs/"+name) }

// addUses defines the values that `uses:` accepts on routes for API answers and on routes for pages.
func (b schemaBuilder) addUses(f formatters) {
	var engines []string
	for _, e := range universalEngines {
		engines = append(engines, "engines/"+e)
	}
	named := func(lists ...[]string) []any {
		names := slices.Clone(engines)
		for _, l := range lists {
			for _, n := range l {
				names = append(names, "legacy/"+n)
			}
		}
		self := newObject().set("type", "string").set("pattern", "^self/[a-z0-9][a-z0-9_.-]{0,95}$")
		shared := newObject().set("type", "string").set("pattern", "^shared/[a-z0-9][a-z0-9_.-]{0,95}$")
		return []any{newObject().set("enum", sortedNames(names)), self, shared}
	}
	b.defs.set("RouteUsesRef", newObject().set("type", "string").set("pattern", usesPattern).
		set("oneOf", named(f.twins, f.pages)).set("description", usesAbout))
	b.defs.set(twinUsesRule.def, ref("RouteUsesRef").set("oneOf", named(f.twins)))
	b.defs.set(pageUsesRule.def, ref("RouteUsesRef").set("oneOf", named(f.pages)))
}

// value returns the schema for a value of Go type t under rule r.
func (b schemaBuilder) value(t reflect.Type, r rule) *object {
	t = pointed(t)
	if r.link != "" {
		return ref(r.link)
	}
	if r.def != "" {
		return b.define(r.def, func() *object {
			r.def = ""
			return b.value(t, r)
		})
	}
	if t == exactSegmentsType {
		return newObject().set("oneOf", []any{
			newObject().set("type", "boolean"),
			newObject().set("type", "integer").set("minimum", 0),
		})
	}
	short, hasShort := shorthand(t)
	t = written(t)
	build := func() *object {
		s := b.plain(t, r)
		if !hasShort {
			return s
		}
		text := newObject().set("type", "string")
		if len(short) > 0 {
			text.set("enum", short)
		}
		return newObject().set("oneOf", []any{text, s})
	}
	if name := typeRules[t.String()].def; name != "" && r.variant == "" {
		return b.define(name, build)
	}
	return build()
}

// define puts a schema under $defs once and returns a reference to it.
func (b schemaBuilder) define(name string, build func() *object) *object {
	if !b.defs.has(name) {
		// The placeholder keeps a type that contains itself from being built without end.
		b.defs.set(name, newObject())
		b.defs.set(name, build())
	}
	return ref(name)
}

func (b schemaBuilder) plain(t reflect.Type, r rule) *object {
	s := newObject()
	switch t.Kind() {
	case reflect.Struct:
		return b.object(t, r)
	case reflect.Map:
		s.set("type", "object")
		addCounts(s, r, "minProperties", "maxProperties")
		if r.keys != nil {
			s.set("propertyNames", addText(newObject(), *r.keys))
		}
		s.set("additionalProperties", b.value(t.Elem(), itemRule(r)))
	case reflect.Slice:
		s.set("type", "array")
		addCounts(s, r, "minItems", "maxItems")
		if r.unique {
			s.set("uniqueItems", true)
		}
		s.set("items", b.value(t.Elem(), itemRule(r)))
	case reflect.String:
		addText(s.set("type", "string"), r)
	case reflect.Bool:
		s.set("type", "boolean")
	case reflect.Float64:
		s.set("type", "number")
	case reflect.Int:
		s.set("type", "integer")
		switch {
		case len(r.enumNums) == 1:
			s.set("const", r.enumNums[0])
		case len(r.enumNums) > 1:
			s.set("enum", r.enumNums)
		case r.ranged:
			s.set("minimum", r.least)
			if r.most > 0 {
				s.set("maximum", r.most)
			}
		}
	}
	if r.about != "" {
		s.set("description", r.about)
	}
	return s
}

func (b schemaBuilder) object(t reflect.Type, r rule) *object {
	tr, rules, fields := describe(t, r)
	s := newObject().set("type", "object")
	if tr.about != "" {
		s.set("description", tr.about)
	}
	s.set("additionalProperties", false)
	if len(tr.required) > 0 {
		s.set("required", tr.required)
	}
	props := newObject()
	for _, f := range fields {
		props.set(f.name, b.value(f.typ, rules[f.name]))
	}
	s.set("properties", props)
	if tr.extra != "" {
		extra := mustTree(tr.extra).(*object)
		for _, k := range extra.keys {
			s.set(k, extra.vals[k])
		}
	}
	return s
}

func addText(s *object, r rule) *object {
	if len(r.enum) > 0 {
		s.set("enum", r.enum)
	}
	if r.minLen > 0 {
		s.set("minLength", r.minLen)
	}
	if r.maxLen > 0 {
		s.set("maxLength", r.maxLen)
	}
	if r.pattern != "" {
		s.set("pattern", r.pattern)
	}
	return s
}

func addCounts(s *object, r rule, least, most string) {
	if r.minCount > 0 {
		s.set(least, r.minCount)
	}
	if r.maxCount > 0 {
		s.set(most, r.maxCount)
	}
}
