package dsl

import (
	"strconv"
	"strings"
)

// P4 per-element mapping (`VarSpec.Each`) bounds.
const (
	// MaxEachDepth is the deepest `each` nesting allowed (an `each` inside an `each`).
	MaxEachDepth = 2
	// MaxEachEvaluations caps element evaluations per top-level var, across all nesting levels.
	MaxEachEvaluations = 4000
	// MaxEachItems caps the joined results of one `each` (the existing array join cap).
	MaxEachItems = 500
	// EachScalarKey is the element-scope name a scalar (non-object) element is exposed under.
	EachScalarKey = "_value"
	// EachEntryKey is the element-scope name an `eachEntries: true` object key is exposed under.
	EachEntryKey = "_key"
	// MaxEachVars caps the P28 element-local vars of one `each`.
	MaxEachVars = 16
)

// eachElements normalizes the selected value into the element list `each` maps over:
// an array is used as-is (capped at MaxCollectionItems), nil yields nothing and any other
// value (object, string, number, bool) is a one-element list.
func eachElements(raw any) []any {
	switch t := raw.(type) {
	case nil:
		return nil
	case []any:
		if len(t) > MaxCollectionItems {
			return t[:MaxCollectionItems]
		}
		return t
	default:
		return []any{raw}
	}
}

// eachEntryElements turns a selected map[string]any into sorted `{"_key": k, "_value": v}` elements (capped at MaxCollectionItems).
func eachEntryElements(raw any) []any {
	m, ok := raw.(map[string]any)
	if !ok || len(m) == 0 {
		return nil
	}
	keys := sortedMapKeys(m)
	if len(keys) > MaxCollectionItems {
		keys = keys[:MaxCollectionItems]
	}
	out := make([]any, len(keys))
	for i, k := range keys {
		out[i] = map[string]any{
			EachEntryKey:  k,
			EachScalarKey: m[k],
		}
	}
	return out
}

// eachElementScope returns the active object for one element. Objects are used directly; any
// other element is exposed as {"_value": el}.
func eachElementScope(el any) map[string]any {
	if obj, ok := el.(map[string]any); ok {
		return obj
	}
	return map[string]any{EachScalarKey: el}
}

// eachElementLookup resolves template / whenVars / coalesceVars / fallbackVar names inside an
// element scope. A key present on the element shadows the outer var of the same name; any
// other name falls through to the outer, read-only var lookup. The element scope never
// writes vars back.
func eachElementLookup(scope map[string]any, outer func(string) string) func(string) string {
	return func(name string) string {
		if v, ok := scope[name]; ok {
			return ScalarToString(v)
		}
		if outer != nil {
			return outer(name)
		}
		return ""
	}
}

// eachVarsLookup resolves P28 element-local vars: a name declared in vars is evaluated against the element scope
// (once per element, memoized), any other name falls through to base. A name met again while it is still being
// evaluated (a reference cycle) resolves to "".
func eachVarsLookup(scope map[string]any, vars map[string]VarSpec, base func(string) string, origURL string, opts ExecuteOptions) func(string) string {
	memo := make(map[string]string, len(vars))
	visiting := make(map[string]bool, len(vars))
	var self func(string) string
	self = func(name string) string {
		ev, ok := vars[name]
		if !ok {
			return base(name)
		}
		if v, done := memo[name]; done {
			return v
		}
		if visiting[name] {
			return ""
		}
		visiting[name] = true
		v, _, _ := evalStage2Var(name, ev, scope, false, nil, nil, self, nil, nil, origURL, opts)
		delete(visiting, name)
		memo[name] = v
		return v
	}
	return self
}

// evalEachValue maps spec.Each over the elements of raw and joins the non-empty results.
// Results are dropped when blank, then deduped (when spec.Dedupe is set), then counted
// against spec.Limit, so the limit counts kept items. composed reports whether any kept
// element result was pre-composed Markdown.
func evalEachValue(raw any, spec VarSpec, outer func(string) string, origURL string, opts ExecuteOptions) (string, bool) {
	if spec.Each == nil || opts.eachDepth >= MaxEachDepth {
		return "", false
	}
	if opts.eachLeft == nil {
		left := MaxEachEvaluations
		opts.eachLeft = &left
	}
	opts.eachDepth++

	// PRIMITIVES-RFC P9 list aggregation: a first `max` / `min` step reduces the kept results to one, so the
	// list is bounded by MaxAggregateItems rather than the join cap MaxEachItems.
	agg := eachAggregateStep(spec)
	maxItems := MaxEachItems
	if agg != nil {
		maxItems = MaxAggregateItems
	}
	lim := spec.Limit
	if lim <= 0 || lim > maxItems {
		lim = maxItems
	}
	var seen map[string]bool
	if spec.Dedupe != nil {
		seen = make(map[string]bool)
	}
	composed := false
	items := make([]string, 0, 8)
	elems := eachElements(raw)
	if spec.EachEntries {
		elems = eachEntryElements(raw)
	}
	for _, el := range elems {
		if len(items) >= lim || *opts.eachLeft <= 0 {
			break
		}
		*opts.eachLeft--
		scope := eachElementScope(el)
		lk := eachElementLookup(scope, outer)
		if len(spec.EachVars) > 0 {
			lk = eachVarsLookup(scope, spec.EachVars, lk, origURL, opts)
		}
		v, comp, _ := evalStage2Var("", *spec.Each, scope, false, nil, nil, lk, nil, nil, origURL, opts)
		if strings.TrimSpace(v) == "" {
			continue
		}
		if seen != nil {
			key := v
			if spec.Dedupe.IgnoreCase {
				key = strings.ToLower(v)
			}
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		if comp {
			composed = true
		}
		if spec.ItemWrap != "" {
			inner := v
			if spec.ItemWrap == "`" {
				inner = sanitizeInlineCodeVal(inner)
			}
			v = spec.ItemWrap + inner + spec.ItemWrap
		} else if strings.Contains(spec.Join, "`") {
			v = sanitizeInlineCodeVal(v)
		}
		items = append(items, v)
	}
	if len(items) == 0 {
		return "", false
	}
	if agg != nil {
		// The var's steps run next and apply the same step to this one value. A chosen element always
		// qualifies under its own type, so that second pass returns it unchanged.
		return EvalAggregate(items, *agg), false
	}
	sep := spec.Join
	if sep == "" {
		sep = spec.DefaultArrayJoin
	}
	if sep == "" {
		return items[0], composed
	}
	return strings.Join(items, sep), composed
}

// eachConflictingKeys lists the VarSpec selectors that already project arrays and so cannot be
// combined with `each` on the same var.
func eachConflictingKeys(v VarSpec) []string {
	var out []string
	if v.SubField != "" {
		out = append(out, "subField")
	}
	if v.SubFieldsJoin != nil {
		out = append(out, "subFieldsJoin")
	}
	if v.DomObjectScalar {
		out = append(out, "domObjectScalar")
	}
	if v.PreferWhere != nil {
		out = append(out, "preferWhere")
	}
	if v.FirstNonMatchingKey != "" {
		out = append(out, "firstNonMatchingKey")
	}
	if v.NestedSubValues != nil {
		out = append(out, "nestedSubValues")
	}
	if v.Format != "" && eachFormatSelectsValue(v.Format) {
		out = append(out, "format:"+v.Format)
	}
	if len(v.Steps) > 0 && eachRawStepOp(v.Steps[0].Op) {
		out = append(out, "steps[0].op:"+v.Steps[0].Op)
	}
	return out
}

// eachValueFormats are formats applied while the raw value is selected (formatExtractedValue,
// or a whole-var branch such as bool_map), so they never run when `each` maps the value.
var eachValueFormats = []string{
	"raw_scalar", "int_comma", "usd_compact", "usd_per_million_tokens", "date_parts",
	"array_len", "array_len_comma", "object_keys", "epoch_sec_date", "epoch_ms_date",
	"bytes_human", "inverted_abstract", "gitlab_blob_html", "html_to_md", "se_markdown",
	"fiscal_mmdd", "bool_map", "pubchem_toc",
}

// eachConflictKeyNames are the array-projection selectors eachConflictingKeys rejects.
var eachConflictKeyNames = []string{
	"subField", "subFieldsJoin", "domObjectScalar", "preferWhere", "firstNonMatchingKey", "nestedSubValues",
}

// EachConflictKeys exposes eachConflictKeyNames for the compiler-agreement test.
func EachConflictKeys() []string { return append([]string(nil), eachConflictKeyNames...) }

// eachRawStepOps are first steps that consume the raw selected value instead of the var string.
var eachRawStepOps = []string{"parseJson", "count", "sum", "path"}

// eachPageScopedKeyNames are the selectors eachPageScopedKeys detects (kept in step with it).
var eachPageScopedKeyNames = []string{
	"embeddedPaths", "jsonLdPaths", "allMetaKey", "metaKeys", "cssText", "cssAttr", "cssAllText",
	"cssHtmlToMd", "mainContentMd", "regexExtract", "queryParams", "urlPathSegment", "tocHeading",
}

// EachValueFormats, EachRawStepOps and EachPageScopedKeys expose the rule lists so the
// compiler-agreement test can compare them with the hub schema generator.
func EachValueFormats() []string   { return append([]string(nil), eachValueFormats...) }
func EachRawStepOps() []string     { return append([]string(nil), eachRawStepOps...) }
func EachPageScopedKeys() []string { return append([]string(nil), eachPageScopedKeyNames...) }

func eachFormatSelectsValue(format string) bool { return containsString(eachValueFormats, format) }

func eachRawStepOp(op string) bool { return containsString(eachRawStepOps, op) }

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// eachPageScopedKeys lists selectors that read the whole page (HTML DOM, meta tags, JSON-LD,
// the request URL). They are meaningless per element, so they are rejected inside `each`.
func eachPageScopedKeys(v VarSpec) []string {
	var out []string
	add := func(on bool, k string) {
		if on {
			out = append(out, k)
		}
	}
	add(len(v.EmbeddedPaths) > 0, "embeddedPaths")
	add(len(v.JSONLdPaths) > 0, "jsonLdPaths")
	add(v.AllMetaKey != "", "allMetaKey")
	add(len(v.MetaKeys) > 0, "metaKeys")
	add(len(v.CSSText) > 0, "cssText")
	add(v.CSSAttr != nil, "cssAttr")
	add(v.CSSAllText != nil, "cssAllText")
	add(len(v.CSSHTMLToMd) > 0, "cssHtmlToMd")
	add(v.MainContentMd, "mainContentMd")
	add(v.RegexExtract != nil, "regexExtract")
	add(len(v.QueryParams) > 0, "queryParams")
	add(v.URLPathSegment != nil, "urlPathSegment")
	add(v.TocHeading != "", "tocHeading")
	return out
}

// ValidateEachSpec checks the compile-time rules for a var that uses `each` (or `dedupe`).
// depth is the number of enclosing `each` scopes (0 for a top-level var). It returns a short
// reason, or "" when the var is valid. Shared by the Go compiler check and the tests; the
// hub compiler (adapter-schema-and-docs.mjs) mirrors the same rules.
func ValidateEachSpec(v VarSpec, depth int) string {
	if depth > 0 {
		if keys := eachPageScopedKeys(v); len(keys) > 0 {
			return "each: page-scoped selector " + keys[0] + " is not allowed inside an element scope"
		}
	}
	if v.Each == nil {
		if v.Dedupe != nil {
			return "dedupe requires each"
		}
		if len(v.EachVars) > 0 {
			return "eachVars requires each"
		}
		if v.EachEntries {
			return "eachEntries requires each"
		}
		return ""
	}
	if len(v.EachVars) > MaxEachVars {
		return "eachVars allows at most 16 entries"
	}
	for _, name := range sortedMapKeys(v.EachVars) {
		ev := v.EachVars[name]
		if name == "" || len(name) > 64 || strings.ContainsAny(name, "{}.[]* \t") || name == EachScalarKey {
			return "eachVars: invalid name " + strconv.Quote(name)
		}
		if ev.Each != nil || len(ev.EachVars) > 0 || ev.Dedupe != nil || ev.EachEntries {
			return "eachVars." + name + ": an element var cannot use each, eachVars or dedupe"
		}
		if ev.CollectLinks {
			return "eachVars." + name + ": collectLinks is top-level only"
		}
		if keys := eachPageScopedKeys(ev); len(keys) > 0 {
			return "eachVars." + name + ": page-scoped selector " + keys[0] + " is not allowed inside an element scope"
		}
	}
	if depth+1 > MaxEachDepth {
		return "each: nesting exceeds MaxEachDepth (2)"
	}
	if len(v.Paths) == 0 && len(v.EmbeddedPaths) == 0 && len(v.JSONLdPaths) == 0 && v.RegexSplit == nil {
		return "each requires paths, embeddedPaths, jsonLdPaths or regexSplit"
	}
	if keys := eachConflictingKeys(v); len(keys) > 0 {
		return "each cannot be combined with " + keys[0]
	}
	return ValidateEachSpec(*v.Each, depth+1)
}
