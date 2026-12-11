package dsl

import (
	"fmt"
	"strings"
)

// HTML selection over a JSON string field (`source.json.htmlFragments`).
//
// Some JSON APIs return their real content as an HTML fragment inside a string field (review widgets such as
// `{"html": "<div class='jdgm-rev'>..."}`). A fragment entry parses that string with the same bounded DOM the
// HTML source uses (parseHTMLDoc: NUL/zero-entity strip, node, depth and visit budgets) and runs the same
// `selectAll`, `tables` and `dlKv` readers on it. Each result is written into the root object under its own name,
// so the rest of the spec treats it like any JSON field. Every value still leaves only through the Stage 3
// emitter and its sanitizer.
const (
	// MaxHTMLFragments caps the entries in `source.json.htmlFragments`.
	MaxHTMLFragments = 4
	// DefaultHTMLFragmentBytes is the fragment prefix parsed when `maxBytes` is unset (512 KiB).
	DefaultHTMLFragmentBytes = 512 << 10
	// MaxHTMLFragmentBytes caps `maxBytes`, and also the bytes parsed across all fragments of one spec.
	MaxHTMLFragmentBytes = MaxHTMLBytes
	// MaxHTMLFragmentOutputs caps the named outputs (`selectAll` + `tables` + `dlKv`) of one fragment.
	MaxHTMLFragmentOutputs = 16
	// MaxHTMLFragmentNameLen caps an output name.
	MaxHTMLFragmentNameLen = 64
	// MaxHTMLFragmentPathLen caps `path`.
	MaxHTMLFragmentPathLen = 256
)

// validHTMLFragmentName reports whether name is a plain identifier ([A-Za-z_][A-Za-z0-9_]*, at most 64 bytes),
// so the output is addressable as a single dot-path segment.
func validHTMLFragmentName(name string) bool {
	if name == "" || len(name) > MaxHTMLFragmentNameLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		if !isAlpha && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// ValidateHTMLFragments checks `source.json.htmlFragments` and returns "" or the first problem, as a message
// relative to the spec (e.g. `source.json.htmlFragments[0].path is required`). The hub compiler
// (validateJsonHtmlFragmentsV2) returns the same messages; both run testdata/html_fragments_validation_cases.json.
func ValidateHTMLFragments(frags []HTMLFragmentSpec) string {
	const base = "source.json.htmlFragments"
	if len(frags) > MaxHTMLFragments {
		return fmt.Sprintf("%s: at most %d fragments", base, MaxHTMLFragments)
	}
	seen := make(map[string]bool)
	for i, fr := range frags {
		ctx := fmt.Sprintf("%s[%d]", base, i)
		if strings.TrimSpace(fr.Path) == "" {
			return ctx + ".path is required"
		}
		if len(fr.Path) > MaxHTMLFragmentPathLen {
			return fmt.Sprintf("%s.path must be <= %d chars", ctx, MaxHTMLFragmentPathLen)
		}
		if PathHasFanOut(fr.Path) {
			return ctx + ".path must not fan out ([*])"
		}
		if fr.MaxBytes < 0 || fr.MaxBytes > MaxHTMLFragmentBytes {
			return fmt.Sprintf("%s.maxBytes must be 0..%d", ctx, MaxHTMLFragmentBytes)
		}
		outputs := len(fr.SelectAll) + len(fr.Tables) + len(fr.DLKv)
		if outputs == 0 {
			return ctx + " must define selectAll, tables or dlKv"
		}
		if outputs > MaxHTMLFragmentOutputs {
			return fmt.Sprintf("%s: at most %d outputs", ctx, MaxHTMLFragmentOutputs)
		}
		checkName := func(kind, name string) string {
			if !validHTMLFragmentName(name) {
				return fmt.Sprintf("%s.%s.%s: output name must be an identifier of at most %d chars", ctx, kind, name, MaxHTMLFragmentNameLen)
			}
			if seen[name] {
				return fmt.Sprintf("%s.%s.%s: duplicate output name", ctx, kind, name)
			}
			seen[name] = true
			return ""
		}
		for _, name := range sortedMapKeys(fr.SelectAll) {
			if msg := checkName("selectAll", name); msg != "" {
				return msg
			}
			sa := fr.SelectAll[name]
			if strings.TrimSpace(sa.CSS) == "" {
				return fmt.Sprintf("%s.selectAll.%s.css is required", ctx, name)
			}
			if sa.MaxItems < 0 || sa.MaxItems > MaxSelectAllItems {
				return fmt.Sprintf("%s.selectAll.%s.maxItems must be 0..%d", ctx, name, MaxSelectAllItems)
			}
			if msg := ValidateSelectAllStructuredFields(sa); msg != "" {
				return fmt.Sprintf("%s.selectAll.%s.%s", ctx, name, msg)
			}
			if msg := ValidateSelectAllExcludeCSS(sa); msg != "" {
				return fmt.Sprintf("%s.selectAll.%s.%s", ctx, name, msg)
			}
		}
		for _, name := range sortedMapKeys(fr.Tables) {
			if msg := checkName("tables", name); msg != "" {
				return msg
			}
			tb := fr.Tables[name]
			if tb.Mode != "" && tb.Mode != "rows" && tb.Mode != "kv" {
				return fmt.Sprintf("%s.tables.%s.mode must be rows or kv", ctx, name)
			}
			if tb.MaxRows < 0 || tb.MaxRows > MaxTableRows {
				return fmt.Sprintf("%s.tables.%s.maxRows must be 0..%d", ctx, name, MaxTableRows)
			}
			if tb.MaxCols < 0 || tb.MaxCols > MaxTableCols {
				return fmt.Sprintf("%s.tables.%s.maxCols must be 0..%d", ctx, name, MaxTableCols)
			}
			if msg := ValidateHTMLTableExt(tb); msg != "" {
				return fmt.Sprintf("%s.tables.%s.%s", ctx, name, msg)
			}
		}
		for _, name := range sortedMapKeys(fr.DLKv) {
			if msg := checkName("dlKv", name); msg != "" {
				return msg
			}
		}
	}
	return ""
}

// applyHTMLFragments evaluates every fragment against rootObj and returns a shallow copy of rootObj carrying the
// outputs (rootObj itself may be shared with the variant cache, so it is never written). A path that does not
// hold a non-blank string writes nothing. Fragments are parsed in order until MaxHTMLFragmentBytes have been
// spent; later fragments then write nothing. Ordered keys of `kv` tables and `dlKv` maps go to orderedKeys.
func applyHTMLFragments(rootObj map[string]any, frags []HTMLFragmentSpec, input Input, opts ExecuteOptions, orderedKeys map[string][]string) map[string]any {
	if len(frags) == 0 {
		return rootObj
	}
	out := make(map[string]any, len(rootObj)+4)
	for k, v := range rootObj {
		out[k] = v
	}
	budget := MaxHTMLFragmentBytes
	for i, fr := range frags {
		if i >= MaxHTMLFragments || budget <= 0 {
			break
		}
		raw, isStr := GetByDotPath(rootObj, fr.Path).(string)
		if !isStr || strings.TrimSpace(raw) == "" {
			continue
		}
		limit := fr.MaxBytes
		if limit <= 0 {
			limit = DefaultHTMLFragmentBytes
		}
		if limit > MaxHTMLFragmentBytes {
			limit = MaxHTMLFragmentBytes
		}
		if limit > budget {
			limit = budget
		}
		spent := len(raw)
		if spent > limit {
			spent = limit
		}
		budget -= spent
		// parseHTMLDoc cuts the fragment to `limit` bytes on a UTF-8 boundary, as the HTML source does.
		doc := parseHTMLDoc(raw, limit)
		hctx := &htmlReadContext{
			rawHTML:        raw,
			baseURL:        input.URL,
			doc:            doc,
			htmlToMD:       opts.HTMLToMarkdown,
			currentMDReady: true,
			bodyLinksByVar: map[string][]string{},
			orderedObjKeys: map[string][]string{},
		}
		for _, name := range sortedMapKeys(fr.SelectAll) {
			out[name] = evalHTMLSelectAll(doc, fr.SelectAll[name], hctx)
		}
		for _, name := range sortedMapKeys(fr.Tables) {
			val, ordKeys := evalHTMLTable(doc, fr.Tables[name])
			out[name] = val
			if len(ordKeys) > 0 && orderedKeys != nil {
				orderedKeys[name] = ordKeys
			}
		}
		for _, name := range sortedMapKeys(fr.DLKv) {
			val, ordKeys := evalHTMLDLKv(doc, fr.DLKv[name])
			out[name] = val
			if len(ordKeys) > 0 && orderedKeys != nil {
				orderedKeys[name] = ordKeys
			}
		}
	}
	return out
}
