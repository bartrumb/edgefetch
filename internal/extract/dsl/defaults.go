package dsl

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// MaxDefaultsExpandedBytes caps the JSON size of one spec after its `defaults` block has been merged
// into its branches. Merging copies the shared block into up to MaxVariants branches, so the cap keeps a
// small spec from expanding into a very large one.
const MaxDefaultsExpandedBytes = 1 << 20

// DefaultsSpec is a spec-level block of shared definitions (`defaults`, PRIMITIVES-RFC P10).
//
// It is resolved when the spec is decoded, so the runtime never sees it. Every branch the spec can run
// inherits it: each `variants[].extract`, the `fallback`, and the spec's own body. `Section` is merged
// into every `emit.sections[]` entry of those branches.
//
// Precedence (the branch always wins; the merge is one level deep):
//   - `guard`, `source`, `emit` and `section` merge key by key. A key the branch sets replaces the
//     inherited key, including false, 0 and "". Anything below that key is replaced whole
//     (for example `source.json` or `emit.pagination`).
//   - Named-entry maps merge by entry name: `collections`, `vars`, `emit.recordFields`,
//     `emit.recordTypes`, and a section's `itemVars`, `recordFields` and `recordTypes`.
//     A branch entry replaces the inherited entry with the same name; it is never merged field by field.
//   - Lists (`bullets`, `sections`, `columns`, `linksVars`, ...) are never concatenated: a branch list
//     replaces the inherited list.
//   - A nested spec's own `defaults` beats its parent's.
//   - A branch cannot delete an inherited key; it overrides it with its own value instead.
type DefaultsSpec struct {
	Guard       *GuardSpec                        `json:"guard,omitempty"`
	Source      *SourceSpec                       `json:"source,omitempty"`
	Collections map[string]CollectionPipelineSpec `json:"collections,omitempty"`
	Vars        map[string]VarSpec                `json:"vars,omitempty"`
	Emit        *EmitSpec                         `json:"emit,omitempty"`
	Section     *SectionSpec                      `json:"section,omitempty"`
}

// Spec keys a `defaults` block may set, and the spec keys it never touches.
var (
	defaultsAllowedKeys = map[string]bool{
		"guard": true, "source": true, "collections": true, "vars": true, "emit": true, "section": true,
	}
	defaultsEntryMapKeys        = map[string]bool{"collections": true, "vars": true}
	defaultsEmitEntryMapKeys    = map[string]bool{"recordFields": true, "recordTypes": true}
	defaultsSectionEntryMapKeys = map[string]bool{"itemVars": true, "recordFields": true, "recordTypes": true}
)

// UnmarshalJSON decodes a Spec and resolves its `defaults` block (PRIMITIVES-RFC P10) into its branches.
func (s *Spec) UnmarshalJSON(b []byte) error {
	type plain Spec
	if !bytes.Contains(b, []byte(`"defaults"`)) {
		var p plain
		if err := json.Unmarshal(b, &p); err != nil {
			return err
		}
		*s = Spec(p)
		return nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return err
	}
	if _, has := top["defaults"]; !has {
		var p plain
		if err := json.Unmarshal(b, &p); err != nil {
			return err
		}
		*s = Spec(p)
		return nil
	}
	expanded, err := ResolveSpecDefaultsJSON(b)
	if err != nil {
		return err
	}
	var p plain
	if err := json.Unmarshal(expanded, &p); err != nil {
		return err
	}
	*s = Spec(p)
	return nil
}

// ResolveSpecDefaultsJSON merges the top-level `defaults` block of a JSON spec into the spec's own body,
// each `variants[].extract` and the `fallback`, and returns the spec without `defaults`.
// A nested spec that declares its own `defaults` receives the parent's block merged under its own and
// resolves it when it is decoded.
func ResolveSpecDefaultsJSON(b []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		return nil, err
	}
	rawDefaults, has := root["defaults"]
	delete(root, "defaults")
	if has && rawDefaults != nil {
		d, ok := rawDefaults.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("dsl: defaults must be an object")
		}
		for _, k := range sortedMapKeys(d) {
			if !defaultsAllowedKeys[k] {
				return nil, fmt.Errorf("dsl: defaults.%s is not allowed (allowed: guard, source, collections, vars, emit, section)", k)
			}
			if _, isObj := d[k].(map[string]any); !isObj && d[k] != nil {
				return nil, fmt.Errorf("dsl: defaults.%s must be an object", k)
			}
			if g, isObj := d[k].(map[string]any); isObj && k == "guard" {
				if _, has := g["never"]; has {
					return nil, fmt.Errorf("dsl: defaults.%s", NeverGuardErrDefaults)
				}
			}
		}
		// The spec's own body inherits only when it can run: it has no variants, or it sets its own source.
		// A dispatch-only spec (variants, no source) must not gain a runnable body from defaults.source.
		if _, ownSource := root["source"]; ownSource || !hasNonEmptyVariants(root) {
			if err := applyDefaultsToBranch(d, root, false); err != nil {
				return nil, err
			}
		}
		if vs, ok := root["variants"].([]any); ok {
			for i, v := range vs {
				vm, ok := v.(map[string]any)
				if !ok {
					continue
				}
				child, ok := vm["extract"].(map[string]any)
				if !ok {
					if vm["extract"] != nil {
						return nil, fmt.Errorf("dsl: variants[%d].extract must be an object", i)
					}
					child = map[string]any{}
					vm["extract"] = child
				}
				if err := applyDefaultsToBranch(d, child, true); err != nil {
					return nil, err
				}
			}
		}
		if fb, ok := root["fallback"].(map[string]any); ok {
			if err := applyDefaultsToBranch(d, fb, true); err != nil {
				return nil, err
			}
		}
	}
	out, err := json.Marshal(root)
	if err != nil {
		return nil, err
	}
	if len(out) > MaxDefaultsExpandedBytes {
		return nil, fmt.Errorf("dsl: spec is %d bytes after merging defaults (max %d)", len(out), MaxDefaultsExpandedBytes)
	}
	return out, nil
}

func hasNonEmptyVariants(spec map[string]any) bool {
	vs, ok := spec["variants"].([]any)
	return ok && len(vs) > 0
}

// applyDefaultsToBranch merges defaults `d` into one branch object in place. When `nested` is set and the
// branch declares its own `defaults` or its own `variants`, `d` is merged under the branch's `defaults`
// block instead: the nearer block wins, and the branch resolves it for its own branches when decoded.
func applyDefaultsToBranch(d, branch map[string]any, nested bool) error {
	if nested {
		own, has := branch["defaults"]
		if has || hasNonEmptyVariants(branch) {
			ownMap, ok := own.(map[string]any)
			if !ok && own != nil {
				return fmt.Errorf("dsl: nested defaults must be an object")
			}
			branch["defaults"] = mergeDefaultsBlocks(d, ownMap)
			return nil
		}
	}
	for _, k := range sortedMapKeys(d) {
		switch k {
		case "section":
			// Applied to the merged emit.sections below.
		case "emit":
			branch[k] = mergeEmitDefaults(d[k], branch[k])
		case "guard", "source":
			branch[k] = mergeObjectKeys(d[k], branch[k], nil)
		default:
			branch[k] = mergeShallow(d[k], branch[k], defaultsEntryMapKeys[k])
		}
	}
	if ds, ok := d["section"].(map[string]any); ok {
		if em, ok := branch["emit"].(map[string]any); ok {
			if secs, ok := em["sections"].([]any); ok {
				merged := make([]any, len(secs))
				for i, sec := range secs {
					merged[i] = mergeSectionDefaults(ds, sec)
				}
				em["sections"] = merged
			}
		}
	}
	return nil
}

// mergeDefaultsBlocks merges an outer `defaults` block under an inner one with the same precedence rules.
func mergeDefaultsBlocks(outer, inner map[string]any) map[string]any {
	out := make(map[string]any, len(outer)+len(inner))
	for k, v := range inner {
		out[k] = v
	}
	for _, k := range sortedMapKeys(outer) {
		switch k {
		case "emit":
			out[k] = mergeEmitDefaults(outer[k], inner[k])
		case "section":
			out[k] = mergeSectionDefaults(outer[k], inner[k])
		case "guard", "source":
			out[k] = mergeObjectKeys(outer[k], inner[k], nil)
		default:
			out[k] = mergeShallow(outer[k], inner[k], defaultsEntryMapKeys[k])
		}
	}
	return out
}

func mergeEmitDefaults(def, branch any) any {
	return mergeObjectKeys(def, branch, defaultsEmitEntryMapKeys)
}

func mergeSectionDefaults(def, branch any) any {
	return mergeObjectKeys(def, branch, defaultsSectionEntryMapKeys)
}

// mergeObjectKeys merges two objects key by key; the branch wins per key, and keys in entryMaps merge by entry.
func mergeObjectKeys(def, branch any, entryMaps map[string]bool) any {
	dm, okD := def.(map[string]any)
	if !okD {
		return branch
	}
	if branch == nil {
		return cloneJSONValue(dm)
	}
	bm, okB := branch.(map[string]any)
	if !okB {
		return branch
	}
	out := make(map[string]any, len(dm)+len(bm))
	for k, v := range bm {
		out[k] = v
	}
	for _, k := range sortedMapKeys(dm) {
		out[k] = mergeShallow(dm[k], bm[k], entryMaps[k])
	}
	return out
}

// mergeShallow merges one key: a missing branch value inherits a copy of the default; for named-entry
// maps the two maps are merged by entry name (branch entries win); otherwise the branch value wins.
func mergeShallow(def, branch any, byEntry bool) any {
	if branch == nil {
		return cloneJSONValue(def)
	}
	if !byEntry {
		return branch
	}
	dm, okD := def.(map[string]any)
	bm, okB := branch.(map[string]any)
	if !okD || !okB {
		return branch
	}
	out := make(map[string]any, len(dm)+len(bm))
	for k, v := range dm {
		out[k] = cloneJSONValue(v)
	}
	for k, v := range bm {
		out[k] = v
	}
	return out
}

// cloneJSONValue deep-copies a decoded JSON value so no two branches share a map or slice.
func cloneJSONValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, child := range t {
			out[k] = cloneJSONValue(child)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, child := range t {
			out[i] = cloneJSONValue(child)
		}
		return out
	default:
		return v
	}
}
