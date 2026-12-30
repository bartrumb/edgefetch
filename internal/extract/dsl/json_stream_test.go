package dsl

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestCapJSONArraysStreamMatchesInMemoryCrop(t *testing.T) {
	long := func(n int) string {
		var sb strings.Builder
		for i := range n {
			if i > 0 {
				sb.WriteString(" , ")
			}
			fmt.Fprintf(&sb, `{"i": %d, "s": "a, ] } \" b", "n": [1, [2, 3]]}`, i)
		}
		return "[" + sb.String() + "]"
	}
	for name, raw := range map[string]string{
		"short":         `{"a": [1, 2], "b": "x  y"}`,
		"at cap":        `{"items": ` + long(MaxCollectionItems) + `, "after": true}`,
		"over cap":      `{"items": ` + long(MaxCollectionItems+50) + `, "after": {"k": [1]}}`,
		"root array":    long(MaxCollectionItems + 1),
		"bom":           "\ufeff{\"a\": 1}",
		"nested arrays": `{"o": [` + strings.Repeat("["+strings.Repeat("1,", MaxCollectionItems+5)+"1],", 3) + `[]]}`,
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			if err := CapJSONArraysStream(&out, strings.NewReader(raw), 64<<20); err != nil {
				t.Fatal(err)
			}
			want, okW := decodeBoundedJSON([]byte(raw), 64<<20, 0, 0)
			got, okG := decodeBoundedJSON(out.Bytes(), 64<<20, 0, 0)
			if !okW || !okG || !reflect.DeepEqual(want, got) {
				t.Fatalf("cropped copy decodes differently (ok %v/%v)", okW, okG)
			}
		})
	}
}

func TestCapJSONArraysStreamRejects(t *testing.T) {
	for name, raw := range map[string]string{
		"empty":           "",
		"spaces only":     "   ",
		"whitespace only": " \n\t\r  ",
		"bom whitespace":  "\ufeff  \n\t ",
		"truncated":       `{"a": [1, 2`,
		"open string":     `{"a": "b`,
		"mismatch":        `{"a": 1]`,
		"extra close":     `{}}`,
		"too deep":        strings.Repeat("[", MaxJSONDepth+1) + strings.Repeat("]", MaxJSONDepth+1),
	} {
		if err := CapJSONArraysStream(&bytes.Buffer{}, strings.NewReader(raw), 1<<20); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := CapJSONArraysStream(&bytes.Buffer{}, strings.NewReader(`{"a":"`+strings.Repeat("x", 100)+`"}`), 50); !errors.Is(err, ErrJSONStreamTooLarge) {
		t.Errorf("over maxOut: got %v", err)
	}
	// Leading whitespace must not be emitted or counted against maxOut.
	var leadingOut bytes.Buffer
	if err := CapJSONArraysStream(&leadingOut, strings.NewReader(strings.Repeat(" \n\t\r", 40)+`{"a":1}`), 7); err != nil {
		t.Fatalf("leading whitespace should not count against maxOut: %v", err)
	}
	if leadingOut.String() != `{"a":1}` {
		t.Fatalf("leading whitespace output = %q, want %q", leadingOut.String(), `{"a":1}`)
	}
	for _, raw := range []string{"1 2", "   \n\t 1 2"} {
		var out bytes.Buffer
		if err := CapJSONArraysStream(&out, strings.NewReader(raw), 50); err == nil && json.Valid(out.Bytes()) {
			t.Errorf("fused two values for %q into %q", raw, out.String())
		}
	}
}
