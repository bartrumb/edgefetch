package dsl

import (
	"encoding/xml"
	"fmt"
	"strings"
)

// XML tree source (`source.xml.mode: tree`, PRIMITIVES-RFC P12).
//
// The tree reader turns an XML document (RSS, Atom, OAI-PMH, sitemaps, SPL, DBLP, SOAP-style replies) into the
// same normalized values the JSON source produces (`map[string]any`, `[]any`, `string`), so every existing path,
// `each`, collection, condition and emitter feature applies unchanged. Mapping:
//
//   - The document element is written into the root object under its own key: `<rss>` -> `rss`.
//   - An element's key is its local name. When `namespaces` binds a prefix to the element's namespace URI the key
//     is `prefix:local` (so `atom:link` and `link` stay apart); unbound namespaces use the local name.
//     `foldCase` lower-cases every element and attribute key.
//   - A leaf element without attributes is a string: its character data, entity-decoded, untrimmed ("" if empty).
//   - An element with attributes or child elements is an object. Attributes are `@name` keys; xmlns declarations
//     are dropped. Direct character data, when not whitespace-only, is `#text`. Child elements are keys.
//   - Repeated sibling keys become an array in document order; a single child stays a single value unless its key
//     is listed in `alwaysArray`.
//   - Elements named in `mixedText` are flattened: all descendant character data, in document order, joined with
//     the configured separator. Their child elements are not represented. With attributes they are an object
//     whose `#text` holds the flattened text.
//   - `keyAttr` keys an element by one of its attributes instead of its name, for name/value vocabularies such as
//     `<content name="title">` or Solr `<str name="id">`: with `keyAttr: {content: name}` that element is written
//     as `title` and the `name` attribute is dropped. The value is trimmed (and folded under `foldCase`); a value
//     that is not a valid element key (empty, with a dot, ...) keeps the element name and the attribute.
//     `mixedText` and `select.tags` match the element name; `alwaysArray` matches the resulting key.
//   - `select` collects the outermost descendants whose key is in `tags`, in document order, as objects carrying
//     `#tag` (a string leaf becomes `{"#tag": k, "#text": s}`). It flattens polymorphic records (DBLP
//     `article` / `inproceedings`, SPL `section`) into one list that sections read with `arrayPath`.
//
// Safety and bounds:
//
//   - encoding/xml with a nil Entity map: only the five predefined entities and character references decode.
//     Undeclared references stay literal text (`&foo;`). DTDs are never read: a DOCTYPE, or any other `<!...>`
//     declaration, rejects the whole document, so there is no external entity resolution (XXE) and no entity
//     expansion (billion laughs).
//   - A non-UTF-8 encoding declaration stops the parse (no CharsetReader), like the legacy decoders.
//   - The body is rejected above `maxBytes`. Elements deeper than `maxDepth`, or whose name is longer than
//     MaxXMLTreeNameLen, are skipped with their subtree; attributes past `maxAttrs` or with over-long names are
//     dropped. Parsing stops after `maxNodes` elements. A syntax error also stops the parse: what was read
//     before it is kept, with open elements closed, as the legacy token loops did.
//   - Conversion is iterative over a depth-bounded tree; select results are capped at `maxItems`.
const (
	// DefaultXMLTreeBytes is the body size accepted when `maxBytes` is unset.
	DefaultXMLTreeBytes = 2 << 20
	// MaxXMLTreeBytes caps `maxBytes`.
	MaxXMLTreeBytes = MaxJSONBytes
	// DefaultXMLTreeDepth / MaxXMLTreeDepth bound element nesting (the document element is depth 1).
	DefaultXMLTreeDepth = 24
	MaxXMLTreeDepth     = 32
	// DefaultXMLTreeNodes / MaxXMLTreeNodes bound the elements read.
	DefaultXMLTreeNodes = 20000
	MaxXMLTreeNodes     = 50000
	// DefaultXMLTreeAttrs / MaxXMLTreeAttrs bound the attributes kept per element.
	DefaultXMLTreeAttrs = 32
	MaxXMLTreeAttrs     = 64
	// MaxXMLTreeNameLen caps element and attribute local names (bytes).
	MaxXMLTreeNameLen = 128
	// MaxXMLTreeNames caps the entries of `alwaysArray`, `mixedText` and each `select.tags`.
	MaxXMLTreeNames = 64
	// MaxXMLTreeNamespaces caps `namespaces`.
	MaxXMLTreeNamespaces = 16
	// MaxXMLTreeSelects caps the `select` outputs.
	MaxXMLTreeSelects = 8
	// MaxXMLTreeAncestorFields caps `select.<name>.ancestorFields`.
	MaxXMLTreeAncestorFields = 4
	// DefaultXMLTreeSelectItems is a select's item cap when `maxItems` is unset; MaxXMLItems caps it.
	DefaultXMLTreeSelectItems = 500
	// MaxXMLTreeSepLen caps a `mixedText` separator.
	MaxXMLTreeSepLen = 8
)

// XMLTreeSpec configures `source.xml.mode: tree`. ValidateXMLTree holds the bounds.
type XMLTreeSpec struct {
	MaxBytes    int                          `json:"maxBytes,omitempty"`
	MaxDepth    int                          `json:"maxDepth,omitempty"`
	MaxNodes    int                          `json:"maxNodes,omitempty"`
	MaxAttrs    int                          `json:"maxAttrs,omitempty"`
	FoldCase    bool                         `json:"foldCase,omitempty"`
	Namespaces  map[string]string            `json:"namespaces,omitempty"`  // prefix -> namespace URI
	AlwaysArray []string                     `json:"alwaysArray,omitempty"` // element keys that are always arrays
	MixedText   map[string]string            `json:"mixedText,omitempty"`   // element key -> separator between text runs
	KeyAttr     map[string]string            `json:"keyAttr,omitempty"`     // element key -> attribute whose value becomes the key
	Select      map[string]XMLTreeSelectSpec `json:"select,omitempty"`      // output name -> outermost descendants
}

// XMLTreeAncestorFieldSpec copies the text of child element Field from the nearest enclosing Tag ancestor onto each selected node.
type XMLTreeAncestorFieldSpec struct {
	Tag   string `json:"tag"`
	Field string `json:"field"`
}

// XMLTreeSelectSpec collects the outermost descendants whose key is in Tags, in document order.
type XMLTreeSelectSpec struct {
	Tags           []string                            `json:"tags"`
	MaxItems       int                                 `json:"maxItems,omitempty"`
	AncestorFields map[string]XMLTreeAncestorFieldSpec `json:"ancestorFields,omitempty"`
}

// validXMLTreeKey reports whether s is a usable element key in config: an XML name, optionally `prefix:local`,
// without dots (a dot would split the path) and at most MaxXMLTreeNameLen bytes per part.
func validXMLTreeKey(s string) bool {
	if s == "" || len(s) > 2*MaxXMLTreeNameLen+1 {
		return false
	}
	parts := strings.Split(s, ":")
	if len(parts) > 2 {
		return false
	}
	for _, p := range parts {
		if p == "" || len(p) > MaxXMLTreeNameLen {
			return false
		}
		for i := 0; i < len(p); i++ {
			c := p[i]
			ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c >= 0x80 ||
				(i > 0 && ((c >= '0' && c <= '9') || c == '-'))
			if !ok {
				return false
			}
		}
	}
	return true
}

// ValidateXMLTree checks `source.xml` when `mode` is `tree` (and that `tree` is not set for other modes). It
// returns "" or the first problem relative to the spec. The hub compiler (validateXmlTreeV2) returns the same
// messages; both run testdata/xml_tree_validation_cases.json.
func ValidateXMLTree(xs *XMLFeedSpec) string {
	if xs == nil {
		return ""
	}
	const base = "source.xml"
	if xs.Mode != "tree" {
		if xs.Tree != nil {
			return base + ".tree requires mode tree"
		}
		return ""
	}
	if len(xs.ItemTags) > 0 || len(xs.Fields) > 0 || len(xs.FirstItemVars) > 0 || xs.MaxItems != 0 ||
		xs.ChannelTitleFallbackParam != "" || xs.IntoField != "" || len(xs.Namespaces) > 0 {
		return base + ": mode tree takes only requireAnyTags and tree"
	}
	t := xs.Tree
	if t == nil {
		return ""
	}
	ctx := base + ".tree"
	if t.MaxBytes < 0 || t.MaxBytes > MaxXMLTreeBytes {
		return fmt.Sprintf("%s.maxBytes must be 0..%d", ctx, MaxXMLTreeBytes)
	}
	if t.MaxDepth < 0 || t.MaxDepth > MaxXMLTreeDepth {
		return fmt.Sprintf("%s.maxDepth must be 0..%d", ctx, MaxXMLTreeDepth)
	}
	if t.MaxNodes < 0 || t.MaxNodes > MaxXMLTreeNodes {
		return fmt.Sprintf("%s.maxNodes must be 0..%d", ctx, MaxXMLTreeNodes)
	}
	if t.MaxAttrs < 0 || t.MaxAttrs > MaxXMLTreeAttrs {
		return fmt.Sprintf("%s.maxAttrs must be 0..%d", ctx, MaxXMLTreeAttrs)
	}
	if len(t.Namespaces) > MaxXMLTreeNamespaces {
		return fmt.Sprintf("%s.namespaces: at most %d prefixes", ctx, MaxXMLTreeNamespaces)
	}
	for _, p := range sortedMapKeys(t.Namespaces) {
		if !validXMLTreeKey(p) || strings.Contains(p, ":") {
			return fmt.Sprintf("%s.namespaces.%s: prefix must be an XML name without ':'", ctx, p)
		}
		uri := strings.TrimSpace(t.Namespaces[p])
		if uri == "" || len(uri) > 512 {
			return fmt.Sprintf("%s.namespaces.%s: URI must be 1..512 chars", ctx, p)
		}
	}
	checkNames := func(field string, names []string) string {
		if len(names) > MaxXMLTreeNames {
			return fmt.Sprintf("%s.%s: at most %d names", ctx, field, MaxXMLTreeNames)
		}
		for i, n := range names {
			if !validXMLTreeKey(n) {
				return fmt.Sprintf("%s.%s[%d]: %q is not an element key", ctx, field, i, n)
			}
		}
		return ""
	}
	if msg := checkNames("alwaysArray", t.AlwaysArray); msg != "" {
		return msg
	}
	if len(t.MixedText) > MaxXMLTreeNames {
		return fmt.Sprintf("%s.mixedText: at most %d names", ctx, MaxXMLTreeNames)
	}
	for _, k := range sortedMapKeys(t.MixedText) {
		if !validXMLTreeKey(k) {
			return fmt.Sprintf("%s.mixedText: %q is not an element key", ctx, k)
		}
		if len(t.MixedText[k]) > MaxXMLTreeSepLen {
			return fmt.Sprintf("%s.mixedText.%s: separator must be <= %d bytes", ctx, k, MaxXMLTreeSepLen)
		}
	}
	if len(t.KeyAttr) > MaxXMLTreeNames {
		return fmt.Sprintf("%s.keyAttr: at most %d names", ctx, MaxXMLTreeNames)
	}
	for _, k := range sortedMapKeys(t.KeyAttr) {
		if !validXMLTreeKey(k) {
			return fmt.Sprintf("%s.keyAttr: %q is not an element key", ctx, k)
		}
		if !validXMLTreeKey(t.KeyAttr[k]) {
			return fmt.Sprintf("%s.keyAttr.%s: %q is not an attribute name", ctx, k, t.KeyAttr[k])
		}
	}
	if len(t.Select) > MaxXMLTreeSelects {
		return fmt.Sprintf("%s.select: at most %d outputs", ctx, MaxXMLTreeSelects)
	}
	for _, name := range sortedMapKeys(t.Select) {
		sel := t.Select[name]
		if !validHTMLFragmentName(name) {
			return fmt.Sprintf("%s.select.%s: output name must be an identifier of at most %d chars", ctx, name, MaxHTMLFragmentNameLen)
		}
		if len(sel.Tags) == 0 {
			return fmt.Sprintf("%s.select.%s.tags is required", ctx, name)
		}
		if msg := checkNames("select."+name+".tags", sel.Tags); msg != "" {
			return msg
		}
		if sel.MaxItems < 0 || sel.MaxItems > MaxXMLItems {
			return fmt.Sprintf("%s.select.%s.maxItems must be 0..%d", ctx, name, MaxXMLItems)
		}
		if len(sel.AncestorFields) > MaxXMLTreeAncestorFields {
			return fmt.Sprintf("%s.select.%s.ancestorFields: at most %d fields", ctx, name, MaxXMLTreeAncestorFields)
		}
		for _, afName := range sortedMapKeys(sel.AncestorFields) {
			if !validHTMLFragmentName(afName) {
				return fmt.Sprintf("%s.select.%s.ancestorFields.%s: field name must be an identifier of at most %d chars", ctx, name, afName, MaxHTMLFragmentNameLen)
			}
			af := sel.AncestorFields[afName]
			if !validXMLTreeKey(af.Tag) {
				return fmt.Sprintf("%s.select.%s.ancestorFields.%s.tag: %q is not an element key", ctx, name, afName, af.Tag)
			}
			if !validXMLTreeKey(af.Field) {
				return fmt.Sprintf("%s.select.%s.ancestorFields.%s.field: %q is not an element key", ctx, name, afName, af.Field)
			}
		}
	}
	return ""
}

// xmlTreeNode is one element under construction.
type xmlTreeNode struct {
	key      string
	parent   *xmlTreeNode
	childIdx int
	attrs    [][2]string
	children []*xmlTreeNode
	text     strings.Builder
	mixed    bool
	sep      string
	runs     int
	value    any // memoized conversion
	done     bool
}

type xmlTreeSelectState struct {
	name      string
	tags      map[string]bool
	ancestors map[string]XMLTreeAncestorFieldSpec
	max       int
	inside    int // depth of the open matched ancestor; 0 when none
	nodes     []*xmlTreeNode
}

// readXMLTree parses body into the root object. ok is false when no document element was read.
func readXMLTree(body string, spec *XMLTreeSpec) (map[string]any, bool) {
	var ts XMLTreeSpec
	if spec != nil {
		ts = *spec
	}
	maxBytes := ts.MaxBytes
	if maxBytes <= 0 || maxBytes > MaxXMLTreeBytes {
		maxBytes = DefaultXMLTreeBytes
	}
	if len(body) > maxBytes {
		return nil, false
	}
	maxDepth := ts.MaxDepth
	if maxDepth <= 0 || maxDepth > MaxXMLTreeDepth {
		maxDepth = DefaultXMLTreeDepth
	}
	maxNodes := ts.MaxNodes
	if maxNodes <= 0 || maxNodes > MaxXMLTreeNodes {
		maxNodes = DefaultXMLTreeNodes
	}
	maxAttrs := ts.MaxAttrs
	if maxAttrs <= 0 || maxAttrs > MaxXMLTreeAttrs {
		maxAttrs = DefaultXMLTreeAttrs
	}
	norm := func(s string) string {
		if ts.FoldCase {
			return asciiLowerString(s)
		}
		return s
	}
	prefixByURI := make(map[string]string, len(ts.Namespaces))
	for _, p := range sortedMapKeys(ts.Namespaces) {
		uri := strings.TrimSpace(ts.Namespaces[p])
		if _, dup := prefixByURI[uri]; !dup {
			prefixByURI[uri] = norm(p)
		}
	}
	alwaysArray := make(map[string]bool, len(ts.AlwaysArray))
	for _, n := range ts.AlwaysArray {
		alwaysArray[norm(n)] = true
	}
	mixedSep := make(map[string]string, len(ts.MixedText))
	for _, k := range sortedMapKeys(ts.MixedText) {
		mixedSep[norm(k)] = ts.MixedText[k]
	}
	keyAttr := make(map[string]string, len(ts.KeyAttr))
	for _, k := range sortedMapKeys(ts.KeyAttr) {
		keyAttr[norm(k)] = norm(ts.KeyAttr[k])
	}
	var selects []*xmlTreeSelectState
	for _, name := range sortedMapKeys(ts.Select) {
		sel := ts.Select[name]
		st := &xmlTreeSelectState{name: name, tags: make(map[string]bool, len(sel.Tags)), max: sel.MaxItems}
		if st.max <= 0 || st.max > MaxXMLItems {
			st.max = DefaultXMLTreeSelectItems
		}
		for _, tg := range sel.Tags {
			st.tags[norm(tg)] = true
		}
		if len(sel.AncestorFields) > 0 {
			st.ancestors = make(map[string]XMLTreeAncestorFieldSpec, len(sel.AncestorFields))
			for afName, af := range sel.AncestorFields {
				st.ancestors[afName] = XMLTreeAncestorFieldSpec{
					Tag:   norm(af.Tag),
					Field: norm(af.Field),
				}
			}
		}
		selects = append(selects, st)
	}
	keyOf := func(n xml.Name) (string, bool) {
		if len(n.Local) > MaxXMLTreeNameLen || n.Local == "" {
			return "", false
		}
		local := norm(n.Local)
		if n.Space != "" {
			if p, has := prefixByURI[n.Space]; has {
				return p + ":" + local, true
			}
		}
		return local, true
	}

	dec := xml.NewDecoder(strings.NewReader(strings.TrimPrefix(body, "\ufeff")))
	dec.Strict = false
	var (
		root      *xmlTreeNode
		stack     []*xmlTreeNode
		skipDepth int // > 0 while inside a skipped subtree
		mixedOpen int // stack index (1-based) of the outermost open mixed-text element; 0 when none
		nodes     int
	)
	depth := func() int { return len(stack) }
loop:
	for {
		tok, err := dec.Token()
		if err != nil {
			break // io.EOF, or a syntax error: keep what was read
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if skipDepth > 0 {
				skipDepth++
				continue
			}
			if root != nil && len(stack) == 0 {
				break loop // content after the document element
			}
			nodes++
			if nodes > maxNodes {
				break loop
			}
			key, okKey := keyOf(t.Name)
			if !okKey || depth()+1 > maxDepth {
				skipDepth = 1
				continue
			}
			if mixedOpen > 0 {
				// Inside a flattened element: track nesting only; text goes to the mixed ancestor.
				stack = append(stack, nil)
				continue
			}
			n := &xmlTreeNode{key: key}
			keyFrom := keyAttr[key]
			renamed := false
			for _, a := range t.Attr {
				if a.Name.Space == "xmlns" || (a.Name.Space == "" && a.Name.Local == "xmlns") {
					continue
				}
				ak, okA := keyOf(a.Name)
				if !okA {
					continue
				}
				if keyFrom != "" && !renamed && ak == keyFrom {
					// keyAttr: the attribute value becomes the element's key and the attribute is not kept.
					if v := norm(strings.TrimSpace(a.Value)); validXMLTreeKey(v) {
						n.key = v
						renamed = true
						continue
					}
				}
				if len(n.attrs) >= maxAttrs {
					continue
				}
				n.attrs = append(n.attrs, [2]string{"@" + ak, a.Value})
			}
			if sep, isMixed := mixedSep[key]; isMixed {
				n.mixed = true
				n.sep = sep
			}
			if root == nil {
				root = n
			} else {
				parent := stack[len(stack)-1]
				n.parent = parent
				n.childIdx = len(parent.children)
				parent.children = append(parent.children, n)
			}
			stack = append(stack, n)
			if n.mixed {
				mixedOpen = len(stack)
			}
			for _, st := range selects {
				if st.inside == 0 && st.tags[key] {
					st.inside = len(stack)
					if len(st.nodes) < st.max {
						st.nodes = append(st.nodes, n)
					}
				}
			}
		case xml.EndElement:
			if skipDepth > 0 {
				skipDepth--
				continue
			}
			if len(stack) == 0 {
				continue
			}
			for _, st := range selects {
				if st.inside == len(stack) {
					st.inside = 0
				}
			}
			if mixedOpen == len(stack) {
				mixedOpen = 0
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 && root != nil {
				break loop
			}
		case xml.CharData:
			if skipDepth > 0 || len(stack) == 0 {
				continue
			}
			if mixedOpen > 0 {
				m := stack[mixedOpen-1]
				if m.runs > 0 {
					m.text.WriteString(m.sep)
				}
				m.text.Write(t)
				m.runs++
				continue
			}
			stack[len(stack)-1].text.Write(t)
		case xml.Directive:
			// A DOCTYPE (or any other `<!...>` declaration outside CDATA and comments) rejects the document:
			// no DTD is ever read, so no external entity (XXE) or entity expansion (billion laughs) can apply.
			return nil, false
		}
		// Comments and processing instructions are ignored.
	}
	if root == nil {
		return nil, false
	}
	out := map[string]any{root.key: convertXMLTreeNode(root, alwaysArray)}
	for _, st := range selects {
		ancNames := sortedMapKeys(st.ancestors)
		resolveAncestor := func(n *xmlTreeNode, af XMLTreeAncestorFieldSpec) string {
			for idx, p := n.childIdx, n.parent; p != nil; idx, p = p.childIdx, p.parent {
				if p.key != af.Tag {
					continue
				}
				for _, c := range p.children[:idx] {
					if c.key == af.Field {
						if s := strings.TrimSpace(ScalarToString(c.value)); s != "" {
							return s
						}
					}
				}
			}
			return ""
		}
		items := make([]any, 0, len(st.nodes))
		for _, n := range st.nodes {
			switch v := convertXMLTreeNode(n, alwaysArray).(type) {
			case map[string]any:
				cp := make(map[string]any, len(v)+1+len(ancNames))
				for k, x := range v {
					cp[k] = x
				}
				cp["#tag"] = n.key
				for _, afName := range ancNames {
					if _, exists := cp[afName]; !exists {
						if av := resolveAncestor(n, st.ancestors[afName]); av != "" {
							cp[afName] = av
						}
					}
				}
				items = append(items, cp)
			case string:
				cp := make(map[string]any, 2+len(ancNames))
				cp["#tag"] = n.key
				cp["#text"] = v
				for _, afName := range ancNames {
					if av := resolveAncestor(n, st.ancestors[afName]); av != "" {
						cp[afName] = av
					}
				}
				items = append(items, cp)
			}
		}
		out[st.name] = items
	}
	return out, true
}

// convertXMLTreeNode converts n (and its subtree) once, bottom-up without recursion, memoizing each node's value.
func convertXMLTreeNode(n *xmlTreeNode, alwaysArray map[string]bool) any {
	if n.done {
		return n.value
	}
	type frame struct {
		node *xmlTreeNode
		next int
	}
	work := []frame{{node: n}}
	for len(work) > 0 {
		top := &work[len(work)-1]
		cur := top.node
		if !cur.mixed && top.next < len(cur.children) {
			child := cur.children[top.next]
			top.next++
			if !child.done {
				work = append(work, frame{node: child})
			}
			continue
		}
		work = work[:len(work)-1]
		cur.value = buildXMLTreeValue(cur, alwaysArray)
		cur.done = true
		cur.text.Reset()
	}
	return n.value
}

func buildXMLTreeValue(n *xmlTreeNode, alwaysArray map[string]bool) any {
	text := n.text.String()
	if len(n.attrs) == 0 && (n.mixed || len(n.children) == 0) {
		return text
	}
	obj := make(map[string]any, len(n.attrs)+len(n.children)+1)
	for _, a := range n.attrs {
		if _, dup := obj[a[0]]; !dup {
			obj[a[0]] = a[1]
		}
	}
	if strings.TrimSpace(text) != "" {
		obj["#text"] = text
	}
	if !n.mixed && len(n.children) > 0 {
		// Element keys never start with '@' or '#', so they cannot collide with attributes or #text.
		counts := make(map[string]int, len(n.children))
		for _, c := range n.children {
			counts[c.key]++
		}
		for _, c := range n.children {
			if counts[c.key] > 1 || alwaysArray[c.key] {
				arr, _ := obj[c.key].([]any)
				obj[c.key] = append(arr, c.value)
			} else {
				obj[c.key] = c.value
			}
		}
	}
	return obj
}
