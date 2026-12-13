package dsl

import (
	"strings"
)

// PRIMITIVES-RFC P25 `microdata` (batch 48): Schema.org Microdata read into the same node shape as JSON-LD.
const (
	// MaxMicrodataItems caps the matching items one entry returns.
	MaxMicrodataItems = 20
	// MaxMicrodataValues caps the property values one entry reads, over all its items and nested items.
	MaxMicrodataValues = 400
	// MaxMicrodataDepth caps how deep an item may nest other items (Product > Offer > PriceSpecification).
	MaxMicrodataDepth = 4
)

// microdataURLProps are the properties whose value is the element's link or source, not its visible text.
var microdataURLProps = map[string]bool{
	"url": true, "image": true, "logo": true, "availability": true, "itemcondition": true, "sameas": true,
	"contenturl": true, "thumbnailurl": true,
}

// microdataReader turns items into JSON-LD-shaped nodes: `@type`, then one key per itemprop as the page spells it. A
// repeated property becomes a list; a nested item becomes an object.
type microdataReader struct {
	budget *visitBudgetDOM
	values int
}

// readMicrodataNamed evaluates `microdata: true` for one P25 entry: the page's Microdata items with a wanted type, in
// document order. Items inside a returned item are part of it and not returned again.
func readMicrodataNamed(c *htmlReadContext, spec HTMLJSONLdSpec) []any {
	out := make([]any, 0, 1)
	body := c.rawHTML
	if len(body) > MaxHTMLBytes {
		body = body[:MaxHTMLBytes]
	}
	// Most pages have no Microdata: find that out before building the DOM.
	if indexFoldASCII(body, "itemscope") < 0 || indexFoldASCII(body, "itemtype") < 0 {
		return out
	}
	doc := c.getDoc()
	if doc == nil || doc.node == nil || doc.budget == nil {
		return out
	}
	capItems := MaxMicrodataItems
	if spec.MaxNodes > 0 && spec.MaxNodes < capItems {
		capItems = spec.MaxNodes
	}
	want := make([]string, 0, len(spec.Types))
	for _, t := range spec.Types {
		want = append(want, strings.ToLower(strings.TrimSpace(t)))
	}
	rd := &microdataReader{budget: doc.budget, values: MaxMicrodataValues}
	walkSubtreeElementsDOM(doc.node, doc.budget, func(el *domNodeDOM) walkDirectiveDOM {
		if _, isItem := el.attribs["itemscope"]; !isItem {
			return walkContinueDOM
		}
		head := map[string]any{}
		setMicrodataType(head, el)
		typ, ok := "", false
		if spec.ExactTypes {
			typ, ok = jsonLDMatchExactType(head, want)
		} else {
			have := strings.ToLower(jsonLDTypeString(head))
			for _, w := range want {
				if w == "*" || strings.Contains(have, w) {
					ok = true
					break
				}
			}
		}
		if !ok {
			return walkContinueDOM
		}
		node := rd.item(el, 1)
		if spec.ExactTypes {
			node[JSONLdTypeKey] = typ
		}
		out = append(out, node)
		if len(out) >= capItems {
			return walkStopDOM
		}
		return walkSkipDOM
	})
	return out
}

func setMicrodataType(node map[string]any, el *domNodeDOM) {
	types := make([]any, 0, 1)
	for _, tok := range strings.Fields(el.attribs["itemtype"]) {
		if len(types) >= MaxJSONLdNodeTypes {
			break
		}
		tok = strings.TrimPrefix(tok, "schema:")
		if names := jsonLDNodeTypes(map[string]any{"@type": tok}); len(names) == 1 {
			types = append(types, names[0])
		}
	}
	switch len(types) {
	case 0:
	case 1:
		node["@type"] = types[0]
	default:
		node["@type"] = types
	}
}

// item reads one itemscope element. The walk never enters a nested item, so a brand's name cannot become the
// product's name.
func (r *microdataReader) item(root *domNodeDOM, depth int) map[string]any {
	node := make(map[string]any, 8)
	setMicrodataType(node, root)
	walkSubtreeElementsDOM(root, r.budget, func(el *domNodeDOM) walkDirectiveDOM {
		if r.values <= 0 {
			return walkStopDOM
		}
		_, isItem := el.attribs["itemscope"]
		if props := strings.Fields(el.attribs["itemprop"]); len(props) > 0 && (!isItem || depth < MaxMicrodataDepth) {
			var nested map[string]any
			if isItem {
				nested = r.item(el, depth+1)
				if _, typed := nested["@type"]; len(nested) == 0 || (typed && len(nested) == 1) {
					nested = nil // an item without properties is only its text
				}
			}
			for _, p := range props {
				if r.values <= 0 {
					break
				}
				r.values--
				if nested != nil {
					addMicrodataValue(node, p, nested)
				} else if v := microdataValue(el, p, r.budget); v != "" {
					addMicrodataValue(node, p, v)
				}
			}
		}
		if isItem {
			return walkSkipDOM
		}
		return walkContinueDOM
	})
	return node
}

// addMicrodataValue keeps one value as it is and turns a repeated property into a list. Pages often print the same
// text twice (a meta tag and the heading), so a repeat of the latest text is dropped.
func addMicrodataValue(node map[string]any, prop string, v any) {
	if strings.HasPrefix(prop, "@") || strings.HasPrefix(prop, "_") {
		return
	}
	old, seen := node[prop]
	if !seen {
		node[prop] = v
		return
	}
	list, isList := old.([]any)
	if !isList {
		list = []any{old}
	}
	if s, ok := v.(string); ok {
		if last, okLast := list[len(list)-1].(string); okLast && last == s {
			return
		}
	}
	node[prop] = append(list, v)
}

func microdataValue(el *domNodeDOM, prop string, budget *visitBudgetDOM) string {
	attr := func(name string) string { return capScalarOutput(strings.TrimSpace(el.attribs[name])) }
	isURL := microdataURLProps[asciiLowerString(prop)]
	if isURL || el.name == "link" {
		switch el.name {
		case "a", "area", "link":
			if v := attr("href"); v != "" {
				return v
			}
		case "img", "source":
			if v := attr("src"); v != "" {
				return v
			}
			if v := attr("data-src"); v != "" {
				return v
			}
		}
	}
	if v := attr("content"); v != "" {
		return v
	}
	if !isURL {
		switch el.name {
		case "data", "meter", "input":
			if v := attr("value"); v != "" {
				return v
			}
		case "time":
			if v := attr("datetime"); v != "" {
				return v
			}
		}
	}
	return capScalarOutput(extractCleanNodeTextDOM(el, budget))
}
