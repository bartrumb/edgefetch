package dsl

import (
	"fmt"
	"regexp"
	"strings"
)

// PRIMITIVES-RFC P25 graph options (batch 46): `exactTypes`, `nested` and `resolveRefs`.
const (
	// DefaultJSONLdExactNodes is the visit limit of an `exactTypes` entry without maxNodes: the reader's own ceiling,
	// because such an entry returns only the nodes of the named types.
	DefaultJSONLdExactNodes = 250
	// MaxJSONLdGraphNodes caps the objects one nested walk (and the `@id` index) visits; MaxJSONLdNestedDepth caps its
	// depth, where every object field and every array counts as one level.
	MaxJSONLdGraphNodes  = 500
	MaxJSONLdNestedDepth = 6
	// MaxJSONLdNodeTypes caps the `@type` values read from one node.
	MaxJSONLdNodeTypes = 8
	// MaxJSONLdRefPaths / MaxJSONLdRefPathSegments / MaxJSONLdRefPathChars bound `resolveRefs`.
	MaxJSONLdRefPaths        = 12
	MaxJSONLdRefPathSegments = 4
	MaxJSONLdRefPathChars    = 128
	// MaxJSONLdRefWork caps the object keys and array elements one entry copies while it replaces references, so a page
	// where many nodes share one huge referenced node costs a fixed amount. References past it stay unresolved.
	MaxJSONLdRefWork = 100_000
	// JSONLdTypeKey is the field an `exactTypes` node carries its matched type name under.
	JSONLdTypeKey = "_type"
)

var (
	reJSONLdTypeIdent = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{1,63}$`)
	reJSONLdRefPath   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*(?:\.[A-Za-z][A-Za-z0-9_-]*)*$`)
)

// jsonLDNodeTypes lists a node's type names without their schema.org URL prefix.
func jsonLDNodeTypes(node map[string]any) []string {
	var out []string
	push := func(v any) {
		s, ok := v.(string)
		if !ok {
			return
		}
		s = strings.TrimSpace(s)
		for _, prefix := range []string{"https://schema.org/", "http://schema.org/"} {
			if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
				s = strings.TrimSpace(s[len(prefix):])
				break
			}
		}
		if reJSONLdTypeIdent.MatchString(s) {
			out = append(out, s)
		}
	}
	if arr, ok := node["@type"].([]any); ok {
		for _, el := range arr[:minInt(len(arr), MaxJSONLdNodeTypes)] {
			push(el)
		}
	} else {
		push(node["@type"])
	}
	return out
}

// jsonLDMatchExactType returns the first entry of want (lowercase) that the node has, as the page spells it: `types` is
// a priority list for a node with several types. A "*" entry matches every node, typed or not.
func jsonLDMatchExactType(node map[string]any, want []string) (string, bool) {
	types := jsonLDNodeTypes(node)
	for _, w := range want {
		if w == "*" {
			if len(types) > 0 {
				return types[0], true
			}
			return "", true
		}
		for _, t := range types {
			if strings.EqualFold(t, w) {
				return t, true
			}
		}
	}
	return "", false
}

// jsonLDGraph is the page's visited nodes plus every object nested inside them, in document order with object keys
// sorted.
type jsonLDGraph struct {
	all  []map[string]any
	byID map[string]map[string]any
}

// buildJSONLDGraph walks tops. `@graph` values are skipped, because the reader already returns their entries as nodes.
func buildJSONLDGraph(tops []map[string]any) *jsonLDGraph {
	g := &jsonLDGraph{byID: make(map[string]map[string]any, len(tops))}
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if depth > MaxJSONLdNestedDepth || len(g.all) >= MaxJSONLdGraphNodes {
			return
		}
		switch t := v.(type) {
		case []any:
			for _, el := range t {
				if len(g.all) >= MaxJSONLdGraphNodes {
					return
				}
				walk(el, depth+1)
			}
		case map[string]any:
			g.all = append(g.all, t)
			if id, ok := t["@id"].(string); ok {
				if id = strings.TrimSpace(id); id != "" {
					if prev, seen := g.byID[id]; !seen || (!jsonLDNodeHasContent(prev) && jsonLDNodeHasContent(t)) {
						g.byID[id] = t
					}
				}
			}
			for _, k := range sortedMapKeys(t) {
				if k == "@id" || k == "@type" || k == "@context" || k == "@graph" {
					continue
				}
				walk(t[k], depth+1)
			}
		}
	}
	for _, top := range tops {
		walk(top, 0)
	}
	return g
}

// jsonLDNodeHasContent tells a described node from a bare `{"@id": ...}` reference.
func jsonLDNodeHasContent(n map[string]any) bool {
	if len(n) < 2 {
		return false
	}
	for _, k := range []string{"@type", "name", "text", "streetAddress", "latitude"} {
		if n[k] != nil {
			return true
		}
	}
	return false
}

// jsonLDRefResolver replaces references with the node they name, on copies, so shared nodes are never changed.
type jsonLDRefResolver struct {
	byID map[string]map[string]any
	left int
}

// target returns the node m refers to when m is only a reference: an `@id`, at most one other key and no content.
func (r *jsonLDRefResolver) target(m map[string]any) (map[string]any, bool) {
	if len(m) > 2 || jsonLDNodeHasContent(m) {
		return nil, false
	}
	id, ok := m["@id"].(string)
	if !ok {
		return nil, false
	}
	node, found := r.byID[strings.TrimSpace(id)]
	return node, found
}

func (r *jsonLDRefResolver) resolvePath(node map[string]any, segs []string) (map[string]any, bool) {
	child, ok := node[segs[0]]
	if !ok {
		return node, false
	}
	next, changed := r.resolveValue(child, segs[1:])
	if !changed || r.left < len(node) {
		return node, false
	}
	r.left -= len(node)
	out := make(map[string]any, len(node))
	for k, v := range node {
		out[k] = v
	}
	out[segs[0]] = next
	return out, true
}

func (r *jsonLDRefResolver) resolveValue(v any, rest []string) (any, bool) {
	switch t := v.(type) {
	case map[string]any:
		node, changed := t, false
		if to, isRef := r.target(t); isRef {
			node, changed = to, true
		}
		if len(rest) > 0 {
			deeper, ch := r.resolvePath(node, rest)
			node, changed = deeper, changed || ch
		}
		return node, changed
	case []any:
		if r.left < len(t) {
			return v, false
		}
		r.left -= len(t)
		var out []any
		for i, el := range t {
			if _, isObj := el.(map[string]any); !isObj {
				continue
			}
			next, changed := r.resolveValue(el, rest)
			if !changed {
				continue
			}
			if out == nil {
				out = append([]any(nil), t...)
			}
			out[i] = next
		}
		if out != nil {
			return out, true
		}
	}
	return v, false
}

// jsonLDPageCache decodes the page's JSON-LD once for all named entries that read the same scripts.
type jsonLDPageCache struct {
	body   string
	nodes  map[string][]map[string]any
	graphs map[string]*jsonLDGraph
}

func newJSONLDPageCache(body string) *jsonLDPageCache {
	return &jsonLDPageCache{body: body, nodes: map[string][]map[string]any{}, graphs: map[string]*jsonLDGraph{}}
}

// expandObjectGraphs adds the entries of every `@graph` that is one object instead of a list, after the node that holds
// it. The reader itself returns only the entries of `@graph` lists.
func expandObjectGraphs(nodes []map[string]any) []map[string]any {
	found := false
	for _, n := range nodes {
		if _, found = n["@graph"].(map[string]any); found {
			break
		}
	}
	if !found {
		return nodes
	}
	out := make([]map[string]any, 0, len(nodes)+1)
	var push func(v any, depth int)
	push = func(v any, depth int) {
		if depth > MaxJSONLdNestedDepth {
			return
		}
		switch t := v.(type) {
		case []any:
			for _, el := range t {
				push(el, depth+1)
			}
		case map[string]any:
			if len(out) < DefaultJSONLdExactNodes {
				out = append(out, t)
				push(t["@graph"], depth+1)
			}
		}
	}
	for _, n := range nodes {
		if len(out) >= DefaultJSONLdExactNodes {
			break
		}
		out = append(out, n)
		if g, ok := n["@graph"].(map[string]any); ok {
			push(g, 0)
		}
	}
	return out
}

func (c *jsonLDPageCache) allNodes(spec HTMLJSONLdSpec) []map[string]any {
	contains := strings.ToLower(spec.ScriptContains)
	nodes, ok := c.nodes[contains]
	if !ok {
		nodes = expandObjectGraphs(extractJSONLDObjectsOpts(c.body, DefaultJSONLdExactNodes, false, contains))
		c.nodes[contains] = nodes
	}
	return nodes
}

func (c *jsonLDPageCache) graph(spec HTMLJSONLdSpec) *jsonLDGraph {
	contains := strings.ToLower(spec.ScriptContains)
	g, ok := c.graphs[contains]
	if !ok {
		g = buildJSONLDGraph(c.allNodes(spec))
		c.graphs[contains] = g
	}
	return g
}

// readExact evaluates one `exactTypes` entry. Each matched node is a copy that carries its type under JSONLdTypeKey.
func (c *jsonLDPageCache) readExact(spec HTMLJSONLdSpec) []any {
	nodes := c.allNodes(spec)
	if spec.Nested {
		nodes = c.graph(spec).all
	}
	if spec.MaxNodes > 0 && len(nodes) > spec.MaxNodes {
		nodes = nodes[:spec.MaxNodes]
	}
	want := make([]string, 0, len(spec.Types))
	for _, t := range spec.Types {
		want = append(want, strings.ToLower(strings.TrimSpace(t)))
	}
	var refs *jsonLDRefResolver
	if len(spec.ResolveRefs) > 0 && len(nodes) > 0 {
		refs = &jsonLDRefResolver{byID: c.graph(spec).byID, left: MaxJSONLdRefWork}
	}
	out := make([]any, 0, 2)
	for _, n := range nodes {
		typ, ok := jsonLDMatchExactType(n, want)
		if !ok {
			continue
		}
		if refs != nil {
			for _, p := range spec.ResolveRefs[:minInt(len(spec.ResolveRefs), MaxJSONLdRefPaths)] {
				n, _ = refs.resolvePath(n, strings.Split(p, "."))
			}
		}
		cp := make(map[string]any, len(n)+1)
		for k, v := range n {
			cp[k] = v
		}
		cp[JSONLdTypeKey] = typ
		out = append(out, cp)
	}
	return out
}

// validateJSONLdGraphOptions holds the compile-time rules of the graph options (mirrored by jsonLdGraphReason in
// hub/scripts/adapter-schema-and-docs.mjs).
func validateJSONLdGraphOptions(js HTMLJSONLdSpec, at string) string {
	if js.Microdata && (js.ExpandItemLists || js.Nested || len(js.ResolveRefs) > 0) {
		return at + ".microdata cannot be combined with expandItemLists, nested or resolveRefs"
	}
	if !js.ExactTypes {
		if js.Nested {
			return at + ".nested requires exactTypes"
		}
		if len(js.ResolveRefs) > 0 {
			return at + ".resolveRefs requires exactTypes"
		}
		return ""
	}
	if js.ExpandItemLists {
		return at + ".exactTypes cannot be combined with expandItemLists"
	}
	if len(js.ResolveRefs) > MaxJSONLdRefPaths {
		return fmt.Sprintf("%s.resolveRefs allows at most %d paths", at, MaxJSONLdRefPaths)
	}
	for _, p := range js.ResolveRefs {
		if len(p) > MaxJSONLdRefPathChars || !reJSONLdRefPath.MatchString(p) || strings.Count(p, ".") >= MaxJSONLdRefPathSegments {
			return fmt.Sprintf("%s.resolveRefs entries must be plain dotted field paths of 1..%d segments and at most %d chars", at, MaxJSONLdRefPathSegments, MaxJSONLdRefPathChars)
		}
	}
	return ""
}
