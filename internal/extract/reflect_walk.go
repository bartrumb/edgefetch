package extract

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
)

// Helpers that keep the reflect-driven manifest validators (validateDSLV2ConditionsGo,
// validateDSLV2PathsGo, validateValueAgainstReflectTypeGo) cheap: they run over every
// manifest of a signed adapter pack on each load, so per-node allocations add up.

// walkPath is the error label (`scope.field[3].key`) of the value a reflect walk is visiting, kept
// as a reusable stack of steps and rendered only when an error is reported. String matches the old
// eager fmt.Sprintf("%s[%d]") / path+"."+name / fmt.Sprintf("%s.%v") concatenation exactly.
type walkPath struct {
	root string
	segs []walkSeg
}

type walkSeg struct {
	kind  uint8 // walkSegField, walkSegIndex or walkSegKey
	name  string
	index int
	key   reflect.Value
}

const (
	walkSegField uint8 = iota
	walkSegIndex
	walkSegKey
)

func newWalkPath(root string) *walkPath { return &walkPath{root: root, segs: make([]walkSeg, 0, 32)} }

func (p *walkPath) field(name string) {
	p.segs = append(p.segs, walkSeg{kind: walkSegField, name: name})
}
func (p *walkPath) index(i int) { p.segs = append(p.segs, walkSeg{kind: walkSegIndex, index: i}) }
func (p *walkPath) mapKey(k reflect.Value) {
	p.segs = append(p.segs, walkSeg{kind: walkSegKey, key: k})
}
func (p *walkPath) pop() { p.segs[len(p.segs)-1] = walkSeg{}; p.segs = p.segs[:len(p.segs)-1] }

func (p *walkPath) String() string {
	var b strings.Builder
	b.WriteString(p.root)
	for _, s := range p.segs {
		switch s.kind {
		case walkSegField:
			b.WriteByte('.')
			b.WriteString(s.name)
		case walkSegIndex:
			fmt.Fprintf(&b, "[%d]", s.index)
		case walkSegKey:
			fmt.Fprintf(&b, ".%v", s.key)
		}
	}
	return b.String()
}

// reflectFieldMeta is the per-struct-type field data the walkers need, parsed once.
type reflectFieldMeta struct {
	index  int
	name   string // JSON name, falling back to the Go field name for "" and "-"
	goName string
	typ    reflect.Type
}

var reflectFieldMetaCache sync.Map // reflect.Type -> []reflectFieldMeta

// exportedFieldMeta returns the exported fields of struct type t in declaration order.
func exportedFieldMeta(t reflect.Type) []reflectFieldMeta {
	if v, ok := reflectFieldMetaCache.Load(t); ok {
		return v.([]reflectFieldMeta)
	}
	out := make([]reflectFieldMeta, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			name = f.Name
		}
		out = append(out, reflectFieldMeta{index: i, name: name, goName: f.Name, typ: f.Type})
	}
	v, _ := reflectFieldMetaCache.LoadOrStore(t, out)
	return v.([]reflectFieldMeta)
}

// typeReach answers "can a value of this type reach a type matching pred?" through the edges the
// walkers follow (pointer/slice/array/map element, exported struct field). Interfaces count as a
// match because their dynamic type is unknown. Results are exact and cached: each query solves a
// fixpoint over the closed set of types reachable from it, so recursive types (Spec.Fallback) are fine.
type typeReach struct {
	pred  func(reflect.Type) bool
	cache sync.Map // reflect.Type -> bool
}

func reflectTypeChildren(t reflect.Type) []reflect.Type {
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		return []reflect.Type{t.Elem()}
	case reflect.Struct:
		meta := exportedFieldMeta(t)
		out := make([]reflect.Type, len(meta))
		for i, m := range meta {
			out[i] = m.typ
		}
		return out
	}
	return nil
}

func (r *typeReach) may(t reflect.Type) bool {
	if v, ok := r.cache.Load(t); ok {
		return v.(bool)
	}
	seen := map[reflect.Type]bool{}
	var order []reflect.Type
	stack := []reflect.Type{t}
	for len(stack) > 0 {
		x := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[x] {
			continue
		}
		seen[x] = true
		order = append(order, x)
		for _, c := range reflectTypeChildren(x) {
			if _, cached := r.cache.Load(c); !cached && !seen[c] {
				stack = append(stack, c)
			}
		}
	}
	res := make(map[reflect.Type]bool, len(order))
	for _, x := range order {
		res[x] = x.Kind() == reflect.Interface || r.pred(x)
	}
	for changed := true; changed; {
		changed = false
		for _, x := range order {
			if res[x] {
				continue
			}
			for _, c := range reflectTypeChildren(x) {
				val, local := res[c]
				if !local {
					cv, _ := r.cache.Load(c)
					val, _ = cv.(bool)
				}
				if val {
					res[x] = true
					changed = true
					break
				}
			}
		}
	}
	for x, v := range res {
		r.cache.LoadOrStore(x, v)
	}
	return res[t]
}

// mayHoldConditionSpec: can the value hold a dsl.ConditionSpec somewhere below it?
var mayHoldConditionSpec = &typeReach{pred: func(t reflect.Type) bool { return t == dslConditionSpecType }}

// mayHoldPathField: can the value hold a struct with a path-ish JSON field (isDSLV2PathField)?
// Below a non-path field, validateDSLV2PathsGo only does work once it meets such a field.
var mayHoldPathField = &typeReach{pred: func(t reflect.Type) bool {
	if t.Kind() != reflect.Struct {
		return false
	}
	for _, m := range exportedFieldMeta(t) {
		if isDSLV2PathField(m.name) {
			return true
		}
	}
	return false
}}
