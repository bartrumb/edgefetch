package adaptercompile

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// checkShape reports every key and value of v that Go type t and rule r do not allow.
func (p *problems) checkShape(path string, v any, t reflect.Type, r rule) {
	if v == nil {
		p.add(path, "must not be null")
		return
	}
	t = pointed(t)
	if t == exactSegmentsType {
		if _, isBool := v.(bool); !isBool {
			p.checkInt(path, v, rule{ranged: true})
		}
		return
	}
	if short, ok := shorthand(t); ok {
		if s, isText := v.(string); isText {
			if len(short) > 0 && !slices.Contains(short, s) {
				p.addEnum(path, s, short)
			}
			p.checkText(path, s, rule{pattern: r.pattern})
			return
		}
	}
	t = written(t)
	switch t.Kind() {
	case reflect.Struct:
		p.checkObject(path, v, t, r)
	case reflect.Map:
		o, ok := v.(*object)
		if !ok {
			p.add(path, "expected object mapping, got %s", kindOf(v))
			return
		}
		p.checkCount(path, len(o.keys), r, "entries")
		for _, k := range o.keys {
			if r.keys != nil {
				p.checkText(joinPath(path, k), k, *r.keys)
			}
			p.checkShape(joinPath(path, k), o.vals[k], t.Elem(), itemRule(r))
		}
	case reflect.Slice:
		l, ok := v.([]any)
		if !ok {
			p.add(path, "must be a list, got %s", kindOf(v))
			return
		}
		p.checkCount(path, len(l), r, "items")
		seen := map[any]bool{}
		for i, item := range l {
			at := indexed(path, i)
			if s, isText := item.(string); r.unique && isText {
				if seen[s] {
					p.add(at, "repeats %q", s)
				}
				seen[s] = true
			}
			p.checkShape(at, item, t.Elem(), itemRule(r))
		}
	case reflect.String:
		s, ok := v.(string)
		if !ok {
			p.add(path, "must be a string, got %s", kindOf(v))
			return
		}
		p.checkText(path, s, r)
	case reflect.Bool:
		if _, ok := v.(bool); !ok {
			p.add(path, "must be boolean, got %s", kindOf(v))
		}
	case reflect.Int:
		p.checkInt(path, v, r)
	case reflect.Float64:
		if _, ok := v.(json.Number); !ok {
			p.add(path, "must be a number, got %s", kindOf(v))
		}
	}
}

func itemRule(r rule) rule {
	if r.items == nil {
		return rule{}
	}
	return *r.items
}

func (p *problems) checkObject(path string, v any, t reflect.Type, r rule) {
	o, ok := v.(*object)
	if !ok {
		p.add(path, "expected object mapping, got %s", kindOf(v))
		return
	}
	tr, rules, fields := describe(t, r)
	for _, k := range o.keys {
		i := slices.IndexFunc(fields, func(f field) bool { return f.name == k })
		if i < 0 {
			names := make([]string, len(fields))
			for j, f := range fields {
				names[j] = f.name
			}
			scope := path
			if scope == "" {
				scope = "manifest root"
			}
			p.addKey(path, k, "unknown or case-mismatched schema key %q in %s%s", k, scope, didYouMean(k, names))
			continue
		}
		p.checkShape(joinPath(path, k), o.vals[k], fields[i].typ, rules[k])
	}
	for _, k := range tr.required {
		if !o.has(k) {
			p.add(path, "missing required key %q", k)
		}
	}
	if tr.check != nil {
		tr.check(p, path, o)
	}
}

func (p *problems) checkText(path, s string, r rule) {
	n := utf8.RuneCountInString(s)
	switch {
	case len(r.enum) > 0 && !slices.Contains(r.enum, s):
		p.addEnum(path, s, r.enum)
	case n < r.minLen && r.minLen == 1:
		p.add(path, "must not be empty")
	case n < r.minLen:
		p.add(path, "must have at least %d characters, has %d", r.minLen, n)
	case r.maxLen > 0 && n > r.maxLen:
		p.add(path, "must have at most %d characters, has %d", r.maxLen, n)
	case r.pattern != "" && !compiledPattern(r.pattern).MatchString(s):
		p.add(path, "invalid %s %q: must match %s", lastKey(path), s, r.pattern)
	}
}

func (p *problems) addEnum(path, got string, allowed []string) {
	p.add(path, "invalid %s %q: must be one of %s%s", lastKey(path), got, quotedList(allowed), didYouMean(got, allowed))
}

func (p *problems) checkInt(path string, v any, r rule) {
	num, _ := v.(json.Number)
	n, err := strconv.Atoi(num.String())
	switch {
	case err != nil:
		p.add(path, "must be an integer, got %s", describeValue(v))
	case len(r.enumNums) > 0 && !slices.Contains(r.enumNums, n):
		p.add(path, "%s must be %s (got %d)", lastKey(path), strings.Trim(strings.Join(strings.Fields(fmt.Sprint(r.enumNums)), " or "), "[]"), n)
	case r.ranged && r.most > 0 && (n < r.least || n > r.most):
		p.add(path, "must be an integer between %d and %d, got %d", r.least, r.most, n)
	case r.ranged && n < r.least:
		p.add(path, "must be an integer of at least %d, got %d", r.least, n)
	}
}

func (p *problems) checkCount(path string, n int, r rule, what string) {
	switch {
	case n < r.minCount && r.minCount == 1:
		p.add(path, "must not be empty")
	case n < r.minCount:
		p.add(path, "must have at least %d %s, has %d", r.minCount, what, n)
	case r.maxCount > 0 && n > r.maxCount:
		p.add(path, "must have at most %d %s, has %d", r.maxCount, what, n)
	}
}

// lastKey returns the last key of a path: "twin.kind" gives "kind".
func lastKey(path string) string {
	path, _, _ = strings.Cut(path[strings.LastIndexByte(path, '.')+1:], "[")
	return path
}

func quotedList(list []string) string {
	q := make([]string, len(list))
	for i, s := range list {
		q[i] = strconv.Quote(s)
	}
	return strings.Join(q, ", ")
}

func kindOf(v any) string {
	switch v.(type) {
	case *object:
		return "a map"
	case []any:
		return "a list"
	case string:
		return "a string"
	case bool:
		return "a boolean"
	case json.Number:
		return "a number"
	}
	return "null"
}

func describeValue(v any) string {
	if n, ok := v.(json.Number); ok {
		return n.String()
	}
	return kindOf(v)
}
