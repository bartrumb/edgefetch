package extract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
)

// Hub registry view of the embedded adapter bundle (`BuiltinManifestRegistryViewJSON`).
//
// The Cloudflare hub needs a few manifest-derived facts at request time: the per-adapter metadata it lists and routes
// on (`hub/src/extractors/declarative.ts`), the keyless adapter count in `GET /openapi.json`, and the adapter ids its
// opt-in error telemetry may emit. It used to bundle the whole 2.2 MB `compiled.json` into the Worker script for
// that, a second copy of the bundle this package already embeds. The view is built from those same embedded bytes on
// demand (the hub asks once per isolate through the WASM `manifest_registry_view` op) and keeps only what the hub
// reads, so the heavy route/extract/DSL bodies stay in Go, where twin resolution and HTML extraction run anyway.
//
// Every kept value is copied verbatim (raw JSON bytes), and key order is preserved, so a hub adapter built from the
// view is identical to one built from the full manifest. Bodies the hub only tests for presence (`match`, `extract`,
// `dslV2`) become `{}`.
//
// The projection is a single linear byte scan over the trusted embedded bundle (no reflection, no per-token
// allocation): in WASM a json.Decoder-based version took ~250 ms and grew linear memory by ~10 MiB.

// registryViewVerbatimKeys are copied unchanged from each manifest.
var registryViewVerbatimKeys = map[string]bool{
	"id":                       true,
	"name":                     true,
	"category":                 true,
	"description":              true,
	"domains":                  true,
	"universalEngine":          true,
	"exampleUrls":              true,
	"auth_mode":                true,
	"requires_page_key_opt_in": true,
	"user_agent_profile":       true,
	"min_interval_ms":          true,
	"max_cache_ttl_ms":         true,
	"max_concurrent":           true,
	"strict_robots":            true,
	"detect_only":              true,
	"uses":                     true,
	"catalog":                  true,
}

// registryViewPresenceKeys are kept only as a present marker (`{}`): the hub tests them for truthiness.
var registryViewPresenceKeys = map[string]bool{
	"match":   true,
	"extract": true,
	"dslV2":   true,
}

// registryViewTwinKeys are the twin fields the hub reads (page-key gating and telemetry ids).
var registryViewTwinKeys = map[string]bool{
	"id":                       true,
	"auth_mode":                true,
	"requires_page_key_opt_in": true,
}

// registryViewHTMLRouteKeys are the htmlRoutes fields the hub reads (`hasHtmlRouteForUrl` and telemetry ids).
var registryViewHTMLRouteKeys = map[string]bool{
	"id":    true,
	"match": true,
}

var (
	registryViewMu     sync.Mutex
	registryViewCache  []byte
	retainRegistryView atomic.Bool
)

// RetainBuiltinManifestRegistryView makes the registry view a computed-once value (~0.3 MB), filled either by the
// first BuiltinManifestRegistryViewJSON call or, from the bytes it already decompressed, by the baseline registry
// load. The WASM reactor turns this on: there the hub asks for the view once per isolate, and computing it a second
// time (another 2.2 MB gunzip) after the registry has loaded would grow linear memory, which never shrinks. Native
// binaries never ask for the view and leave it off, so their registry load does no extra work.
func RetainBuiltinManifestRegistryView() { retainRegistryView.Store(true) }

// BuiltinManifestRegistryViewJSON returns the hub registry view of the embedded baseline bundle
// (`manifests/compiled.json.gz`, never an active remote pack): `{"version":N,"manifests":[...]}` with each manifest
// projected as described above. Nothing is computed before the first call (or, when retained, the first registry
// load). The returned bytes are shared and must not be modified.
func BuiltinManifestRegistryViewJSON() ([]byte, error) {
	registryViewMu.Lock()
	defer registryViewMu.Unlock()
	if registryViewCache != nil {
		return registryViewCache, nil
	}
	raw, err := gunzipEmbeddedCompiledManifests()
	if err != nil {
		return nil, fmt.Errorf("read embedded manifests/compiled.json.gz: %w", err)
	}
	view, err := manifestRegistryViewFromBundle(raw)
	if err != nil {
		return nil, err
	}
	if retainRegistryView.Load() {
		registryViewCache = view
	}
	return view, nil
}

// noteBaselineBundleForRegistryView fills the retained view from the baseline bytes the registry load decompressed.
func noteBaselineBundleForRegistryView(raw []byte) {
	if !retainRegistryView.Load() {
		return
	}
	registryViewMu.Lock()
	defer registryViewMu.Unlock()
	if registryViewCache == nil {
		if view, err := manifestRegistryViewFromBundle(raw); err == nil {
			registryViewCache = view
		}
	}
}

var errRegistryViewSyntax = errors.New("malformed compiled manifest bundle")

func manifestRegistryViewFromBundle(raw []byte) ([]byte, error) {
	var version []byte
	var manifests bytes.Buffer
	manifests.Grow(len(raw)/6 + 64)
	start := skipJSONSpace(raw, 0)
	end, err := walkJSONObject(raw, start, func(key, _ []byte, v int) (int, error) {
		switch string(key) {
		case "version":
			e, err := scanJSONValue(raw, v)
			if err == nil {
				version = raw[v:e]
			}
			return e, err
		case "manifests":
			manifests.Reset()
			if e, ok := jsonNullAt(raw, v); ok {
				return e, nil
			}
			return projectJSONArrayAt(&manifests, raw, v, writeManifestRegistryView)
		}
		return scanJSONValue(raw, v)
	})
	if err == nil && skipJSONSpace(raw, end) != len(raw) {
		err = errRegistryViewSyntax
	}
	if err != nil {
		return nil, fmt.Errorf("decode compiled manifest bundle: %w", err)
	}
	var out bytes.Buffer
	out.Grow(manifests.Len() + 64)
	out.WriteString(`{"version":`)
	if len(version) == 0 {
		out.WriteString("0")
	} else {
		out.Write(version)
	}
	out.WriteString(`,"manifests":`)
	if manifests.Len() == 0 {
		out.WriteString("[]")
	} else {
		out.Write(manifests.Bytes())
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// jsonObjectWriter writes the members of one projected object, inserting the separating commas. Keys are written
// exactly as they appear in the source.
type jsonObjectWriter struct {
	out *bytes.Buffer
	n   int
}

func (w *jsonObjectWriter) key(keyRaw []byte) {
	if w.n > 0 {
		w.out.WriteByte(',')
	}
	w.n++
	w.out.Write(keyRaw)
	w.out.WriteByte(':')
}

// copy writes the member verbatim and returns the offset after its value.
func (w *jsonObjectWriter) copy(b, keyRaw []byte, v int) (int, error) {
	e, err := scanJSONValue(b, v)
	if err != nil {
		return 0, err
	}
	w.key(keyRaw)
	w.out.Write(b[v:e])
	return e, nil
}

// jsonMemberProjector consumes the member value starting at b[v] (writing whatever it keeps through w) and returns
// the offset after the value.
type jsonMemberProjector func(w *jsonObjectWriter, b, key, keyRaw []byte, v int) (int, error)

func keepJSONMembers(keep map[string]bool) jsonMemberProjector {
	return func(w *jsonObjectWriter, b, key, keyRaw []byte, v int) (int, error) {
		if keep[string(key)] {
			return w.copy(b, keyRaw, v)
		}
		return scanJSONValue(b, v)
	}
}

func projectTwinMember(w *jsonObjectWriter, b, keyRaw []byte, v int) (int, error) {
	if e, ok := jsonNullAt(b, v); ok {
		return e, nil
	}
	w.key(keyRaw)
	return projectJSONObjectAt(w.out, b, v, keepJSONMembers(registryViewTwinKeys))
}

// writeManifestRegistryView projects one manifest object starting at b[i], returning the offset after it.
func writeManifestRegistryView(out *bytes.Buffer, b []byte, i int) (int, error) {
	return projectJSONObjectAt(out, b, i, func(w *jsonObjectWriter, b, key, keyRaw []byte, v int) (int, error) {
		k := string(key)
		switch {
		case registryViewVerbatimKeys[k]:
			return w.copy(b, keyRaw, v)
		case registryViewPresenceKeys[k]:
			if e, ok := jsonNullAt(b, v); ok {
				return e, nil
			}
			e, err := scanJSONValue(b, v)
			if err == nil {
				w.key(keyRaw)
				w.out.WriteString("{}")
			}
			return e, err
		case k == "twin":
			return projectTwinMember(w, b, keyRaw, v)
		case k == "routes", k == "htmlRoutes":
			w.key(keyRaw)
			if e, ok := jsonNullAt(b, v); ok {
				w.out.WriteString("null")
				return e, nil
			}
			var el jsonMemberProjector
			if k == "routes" {
				el = func(w *jsonObjectWriter, b, key, keyRaw []byte, v int) (int, error) {
					if string(key) == "twin" {
						return projectTwinMember(w, b, keyRaw, v)
					}
					return scanJSONValue(b, v)
				}
			} else {
				el = keepJSONMembers(registryViewHTMLRouteKeys)
			}
			return projectJSONArrayAt(w.out, b, v, func(out *bytes.Buffer, b []byte, i int) (int, error) {
				return projectJSONObjectAt(out, b, i, el)
			})
		}
		return scanJSONValue(b, v)
	})
}

// projectJSONObjectAt writes the object starting at b[i] with the members p keeps, returning the offset after it.
func projectJSONObjectAt(out *bytes.Buffer, b []byte, i int, p jsonMemberProjector) (int, error) {
	out.WriteByte('{')
	w := &jsonObjectWriter{out: out}
	end, err := walkJSONObject(b, i, func(key, keyRaw []byte, v int) (int, error) {
		return p(w, b, key, keyRaw, v)
	})
	if err != nil {
		return 0, err
	}
	out.WriteByte('}')
	return end, nil
}

// projectJSONArrayAt writes the array starting at b[i] with each element rewritten by el.
func projectJSONArrayAt(out *bytes.Buffer, b []byte, i int, el func(*bytes.Buffer, []byte, int) (int, error)) (int, error) {
	out.WriteByte('[')
	n := 0
	end, err := walkJSONArray(b, i, func(v int) (int, error) {
		if n > 0 {
			out.WriteByte(',')
		}
		n++
		return el(out, b, v)
	})
	if err != nil {
		return 0, err
	}
	out.WriteByte(']')
	return end, nil
}

// walkJSONObject walks the object starting at b[i] == '{' in one pass. member gets the unquoted key, the key as
// written, and the offset of its value, and must return the offset just after that value. Returns the offset just
// after the closing '}'.
func walkJSONObject(b []byte, i int, member func(key, keyRaw []byte, v int) (int, error)) (int, error) {
	if i >= len(b) || b[i] != '{' {
		return 0, errRegistryViewSyntax
	}
	i = skipJSONSpace(b, i+1)
	if i < len(b) && b[i] == '}' {
		return i + 1, nil
	}
	for {
		if i >= len(b) || b[i] != '"' {
			return 0, errRegistryViewSyntax
		}
		kEnd, err := scanJSONString(b, i)
		if err != nil {
			return 0, err
		}
		key, err := unquoteJSONKey(b[i:kEnd])
		if err != nil {
			return 0, err
		}
		keyRaw := b[i:kEnd]
		i = skipJSONSpace(b, kEnd)
		if i >= len(b) || b[i] != ':' {
			return 0, errRegistryViewSyntax
		}
		v := skipJSONSpace(b, i+1)
		if v >= len(b) {
			return 0, errRegistryViewSyntax
		}
		e, err := member(key, keyRaw, v)
		if err != nil {
			return 0, err
		}
		i = skipJSONSpace(b, e)
		if i >= len(b) {
			return 0, errRegistryViewSyntax
		}
		if b[i] == '}' {
			return i + 1, nil
		}
		if b[i] != ',' {
			return 0, errRegistryViewSyntax
		}
		i = skipJSONSpace(b, i+1)
	}
}

// walkJSONArray walks the array starting at b[i] == '['; el gets each element's offset and returns its end.
func walkJSONArray(b []byte, i int, el func(v int) (int, error)) (int, error) {
	if i >= len(b) || b[i] != '[' {
		return 0, errRegistryViewSyntax
	}
	i = skipJSONSpace(b, i+1)
	if i < len(b) && b[i] == ']' {
		return i + 1, nil
	}
	for {
		if i >= len(b) {
			return 0, errRegistryViewSyntax
		}
		e, err := el(i)
		if err != nil {
			return 0, err
		}
		i = skipJSONSpace(b, e)
		if i >= len(b) {
			return 0, errRegistryViewSyntax
		}
		if b[i] == ']' {
			return i + 1, nil
		}
		if b[i] != ',' {
			return 0, errRegistryViewSyntax
		}
		i = skipJSONSpace(b, i+1)
	}
}

// scanJSONValue returns the end offset of the JSON value starting at b[i] (skipped or copied, never descended into).
// Containers are matched by depth with string-aware scanning; scalars run to the next delimiter. The embedded bundle
// is also fully validated by `compile-manifests.mjs` and decoded strictly by `loadBaselineRegistry`.
func scanJSONValue(b []byte, i int) (int, error) {
	if i >= len(b) {
		return 0, errRegistryViewSyntax
	}
	switch b[i] {
	case '"':
		return scanJSONString(b, i)
	case '{', '[':
		depth := 0
		for j := i; j < len(b); j++ {
			switch b[j] {
			case '"':
				end, err := scanJSONString(b, j)
				if err != nil {
					return 0, err
				}
				j = end - 1
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return j + 1, nil
				}
			}
		}
		return 0, errRegistryViewSyntax
	case '}', ']', ',', ':':
		return 0, errRegistryViewSyntax
	default:
		j := i
		for j < len(b) {
			c := b[j]
			if c == ',' || c == '}' || c == ']' || c == ' ' || c == '\t' || c == '\n' || c == '\r' {
				break
			}
			j++
		}
		return j, nil
	}
}

// scanJSONString returns the offset just past the closing quote of the JSON string starting at b[i] == '"'.
func scanJSONString(b []byte, i int) (int, error) {
	for j := i + 1; j < len(b); j++ {
		switch b[j] {
		case '\\':
			j++
		case '"':
			return j + 1, nil
		}
	}
	return 0, errRegistryViewSyntax
}

// unquoteJSONKey returns the key's text without allocating in the common unescaped case.
func unquoteJSONKey(q []byte) ([]byte, error) {
	inner := q[1 : len(q)-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		return inner, nil
	}
	var s string
	if err := json.Unmarshal(q, &s); err != nil {
		return nil, err
	}
	return []byte(s), nil
}

func skipJSONSpace(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	return i
}

// jsonNullAt reports whether the value at b[i] is the literal null, and its end offset.
func jsonNullAt(b []byte, i int) (int, bool) {
	if i < len(b) && b[i] == 'n' {
		if e, err := scanJSONValue(b, i); err == nil && string(b[i:e]) == "null" {
			return e, true
		}
	}
	return 0, false
}
