package dsl

import "encoding/json"

// AuthoredJSON returns the spec's JSON exactly as the manifest carried it: before its `defaults` block
// (PRIMITIVES-RFC P10) was merged into its branches. A spec built by NewLazySpec has no such bytes and
// returns its decoded form, which is the most it can say. The result must be treated as read-only.
func (l *LazySpec) AuthoredJSON() ([]byte, error) {
	if l == nil {
		return nil, nil
	}
	if l.raw != nil {
		return l.raw, nil
	}
	return json.Marshal(l.pinned)
}

// DecodeAuthoredSpec decodes a spec without merging its top-level `defaults` block into its branches:
// the returned Spec keeps Defaults set, and each branch holds only what the author wrote in it.
//
// It exists for byte accounting (the signed-pack template-literal cap counts what a manifest carries,
// once). It never runs: Execute and the validators take the merged spec from Spec.UnmarshalJSON.
// A branch that declares its own `defaults` is decoded the normal way, so that nested block is still
// merged into the nested branches; callers that count bytes therefore over-count it, never under-count.
func DecodeAuthoredSpec(b []byte) (*Spec, error) {
	type plain Spec
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	s := Spec(p)
	return &s, nil
}
