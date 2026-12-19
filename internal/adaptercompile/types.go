package adaptercompile

import (
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

var (
	manifestType      = reflect.TypeFor[extract.DeclarativeAdapterManifest]()
	providerType      = reflect.TypeFor[websearch.Spec]()
	exactSegmentsType = reflect.TypeFor[extract.DeclarativeExactSegments]()
	recordTypeType    = reflect.TypeFor[dsl.RecordTypeSpec]()
)

// shorthand returns the words that stand for a whole object of type t, as in `recordTypes: {stars: int}`. Its second
// result is false when t has no such short form, and its first is empty when any text will do.
func shorthand(t reflect.Type) ([]string, bool) {
	switch t {
	case reflect.TypeFor[extract.DeclarativeSegmentSpec]():
		return nil, true
	case recordTypeType:
		return words("string int number bool array"), true
	case reflect.TypeFor[websearch.ListSpec]().Field(0).Type:
		return nil, true
	}
	return nil, false
}

// pointed returns the type that a pointer type points to, and any other type as it is.
func pointed(t reflect.Type) reflect.Type {
	if t.Kind() == reflect.Pointer {
		return t.Elem()
	}
	return t
}

// written returns the type whose shape t has in a manifest.
func written(t reflect.Type) reflect.Type {
	switch t {
	case reflect.TypeFor[dsl.LazySpec]():
		return reflect.TypeFor[dsl.Spec]()
	case reflect.TypeFor[extract.DeclarativeSegmentSpec]():
		return reflect.TypeFor[extract.DeclarativeParamSegment]()
	}
	return t
}

// field is one key that an object may have.
type field struct {
	name string
	typ  reflect.Type
	// optional keys have "omitempty" in their tag.
	optional bool
}

var fieldCache sync.Map

// fieldsOf returns the keys of struct type t in alphabetical order.
func fieldsOf(t reflect.Type) []field {
	if f, ok := fieldCache.Load(t); ok {
		return f.([]field)
	}
	var out []field
	for i := range t.NumField() {
		f := t.Field(i)
		name, options, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "-" || name == "" {
			continue
		}
		out = append(out, field{name: name, typ: f.Type, optional: strings.Contains(options, "omitempty")})
	}
	slices.SortFunc(out, func(a, b field) int { return compareNames(a.name, b.name) })
	fieldCache.Store(t, out)
	return out
}

// describe returns the rules and keys for an object of type t, or of the variant that r names.
func describe(t reflect.Type, r rule) (typeRule, map[string]rule, []field) {
	name := t.String()
	if r.variant != "" {
		name = r.variant
	}
	tr, fields := typeRules[name], fieldsOf(t)
	if len(tr.only) > 0 {
		fields = slices.DeleteFunc(slices.Clone(fields), func(f field) bool { return !slices.Contains(tr.only, f.name) })
	}
	if t.Name() == "" {
		// The tables cannot name a type that has no name, so its tags say which keys are required.
		for _, f := range fields {
			if !f.optional {
				tr.required = append(tr.required, f.name)
			}
		}
	}
	return tr, fieldRules[name], fields
}
