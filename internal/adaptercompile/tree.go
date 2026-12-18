package adaptercompile

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// object is a JSON object that remembers the order of its keys.
type object struct {
	keys []string
	vals map[string]any
}

func (o *object) has(key string) bool {
	if o == nil {
		return false
	}
	_, ok := o.vals[key]
	return ok
}

// child returns the object at key, or nil.
func (o *object) child(key string) *object {
	if o == nil {
		return nil
	}
	c, _ := o.vals[key].(*object)
	return c
}

// list returns the array at key, or nil.
func (o *object) list(key string) []any {
	if o == nil {
		return nil
	}
	l, _ := o.vals[key].([]any)
	return l
}

// objects returns the objects in the array at key.
func (o *object) objects(key string) []*object {
	var out []*object
	for _, v := range o.list(key) {
		if c, ok := v.(*object); ok {
			out = append(out, c)
		}
	}
	return out
}

// texts returns the strings in the array at key.
func (o *object) texts(key string) []string {
	var out []string
	for _, v := range o.list(key) {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// text returns the string at key, or "".
func (o *object) text(key string) string {
	if o == nil {
		return ""
	}
	s, _ := o.vals[key].(string)
	return s
}

// decodeTree reads JSON into *object, []any, string, json.Number, bool and nil.
func decodeTree(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := decodeValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("trailing data after the JSON value")
	}
	return v, nil
}

func decodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch tok {
	case json.Delim('{'):
		o := &object{vals: map[string]any{}}
		for dec.More() {
			k, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key := k.(string)
			v, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			if !o.has(key) {
				o.keys = append(o.keys, key)
			}
			o.vals[key] = v
		}
		_, err := dec.Token()
		return o, err
	case json.Delim('['):
		list := []any{}
		for dec.More() {
			v, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		_, err := dec.Token()
		return list, err
	}
	return tok, nil
}
