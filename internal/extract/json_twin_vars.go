package extract

import (
	"cmp"
	"strings"
)

// jsonVarValues holds evaluated variables. composed marks values built from a Markdown template: their parts are escaped
// already. plainText marks values from a `plain_text` variable, which can hold characters that mean something in Markdown.
type jsonVarValues struct {
	text      map[string]string
	composed  map[string]bool
	plainText map[string]bool
}

func newJSONVarValues(n int) jsonVarValues {
	return jsonVarValues{
		text:      make(map[string]string, n),
		composed:  make(map[string]bool, n),
		plainText: make(map[string]bool, n),
	}
}

// jsonVar is one evaluated variable.
type jsonVar struct {
	text      string
	composed  bool
	plainText bool
}

func (v jsonVarValues) set(name string, val jsonVar) {
	v.text[name] = val.text
	if val.composed {
		v.composed[name] = true
	}
	if val.plainText {
		v.plainText[name] = true
	}
}

// jsonVarScope is where a variable finds the others it names: the page, or one row with the page behind it.
type jsonVarScope interface {
	lookup(name string) string
	isComposed(name string) bool
	isPlainText(name string) bool
}

// lookup returns the value of a page variable, or of a URL parameter when the adapter has no such variable.
func (p *jsonTwinPage) lookup(name string) string {
	if text, done := p.vars.text[name]; done {
		return text
	}
	spec, isVar := p.ext.Vars[name]
	if !isVar {
		return p.match.params[name]
	}
	if p.visiting[name] {
		return ""
	}
	p.visiting[name] = true
	val := p.evalVar(&spec, p.root, p)
	delete(p.visiting, name)
	p.vars.set(name, val)
	return val.text
}

func (p *jsonTwinPage) isComposed(name string) bool  { return p.vars.composed[name] }
func (p *jsonTwinPage) isPlainText(name string) bool { return p.vars.plainText[name] }

// jsonTwinRow is one item of a section's array, with the section's item variables.
type jsonTwinRow struct {
	page     *jsonTwinPage
	sec      *DeclarativeSectionSpec
	item     map[string]any
	vars     jsonVarValues
	visiting map[string]bool
}

func (r *jsonTwinRow) lookup(name string) string {
	if text, done := r.vars.text[name]; done {
		return text
	}
	spec, isVar := r.sec.ItemVars[name]
	if !isVar {
		return r.page.lookup(name)
	}
	if r.visiting[name] {
		return ""
	}
	r.visiting[name] = true
	val := r.page.evalVar(&spec, r.item, r)
	delete(r.visiting, name)
	r.vars.set(name, val)
	return val.text
}

func (r *jsonTwinRow) isComposed(name string) bool {
	if _, inRow := r.vars.text[name]; inRow {
		return r.vars.composed[name]
	}
	return r.page.isComposed(name)
}

// isPlainText is never true in a row: cells and list items are escaped whatever the variable's format.
func (r *jsonTwinRow) isPlainText(string) bool { return false }

// evalVar evaluates a variable on obj, which is the page's root or one row.
func (p *jsonTwinPage) evalVar(spec *DeclarativeVarSpec, obj map[string]any, scope jsonVarScope) jsonVar {
	val := jsonVar{}
	switch {
	case spec.Template != "":
		val = evalTemplateVar(spec, scope)
	case spec.Format == "bool_map":
		val.text = spec.FalseValue
		if anyPathTruthy(obj, spec.Paths) {
			val.text = spec.TrueValue
		}
	case spec.Format == "pubchem_toc" && spec.TocHeading != "":
		val.text = lookupPubchemTocFieldGo(obj, spec.TocHeading, 0)
	case spec.NestedSubValues != nil:
		val.text = joinNestedSubValues(obj, spec.NestedSubValues)
	case spec.FindInArrayLang != nil:
		val.text = valueInLanguage(obj, spec.FindInArrayLang)
	case spec.DynamicKeyPath != nil:
		val.text = p.dynamicKeyText(spec, obj, scope)
	default:
		val.text = p.firstPathText(spec, obj, scope)
	}
	if val.text == "" {
		if spec.FallbackTemplate != "" {
			val.text = expandTemplate(spec.FallbackTemplate, scope.lookup)
		} else {
			val.text = spec.Default
		}
	}
	val.text = applyVarTextRules(spec, val.text)
	if val.text != "" && (spec.ItemWrap == "`" || strings.Contains(spec.Join, "`")) {
		val.composed = true
	}
	if spec.Format == "plain_text" {
		val.plainText = true
	}
	return val
}

func evalTemplateVar(spec *DeclarativeVarSpec, scope jsonVarScope) jsonVar {
	// copyOf takes the marks of another variable along with its text.
	copyOf := func(name, text string) jsonVar {
		return jsonVar{text: text, composed: scope.isComposed(name), plainText: scope.isPlainText(name)}
	}
	tmpl := spec.Template
	if !templateVarsPresent(spec.WhenVars, spec.WhenAnyVars, scope.lookup) {
		if spec.FallbackVar == "" {
			return jsonVar{}
		}
		text := scope.lookup(spec.FallbackVar)
		return copyOf(spec.FallbackVar, text)
	}
	if strings.Contains(tmpl, "`") || strings.Contains(tmpl, "](") {
		return jsonVar{text: expandSafeMarkdownTemplate(tmpl, scope.lookup, scope.isComposed), composed: true}
	}
	text := expandTemplate(tmpl, scope.lookup)
	if strings.HasPrefix(tmpl, "{") && strings.HasSuffix(tmpl, "}") && strings.Count(tmpl, "{") == 1 {
		return copyOf(tmpl[1:len(tmpl)-1], text)
	}
	return jsonVar{text: text}
}

func anyPathTruthy(obj map[string]any, paths []string) bool {
	for _, path := range paths {
		v := getByDotPath(obj, path)
		if s, isString := v.(string); isString && strings.HasSuffix(path, "exports") {
			// package.json `exports` can be one file name; only a types file counts.
			if strings.Contains(s, "types") {
				return true
			}
		} else if isJSONTruthy(v) {
			return true
		}
	}
	return false
}

// joinNestedSubValues joins the distinct values of a field in an array inside each item of another array.
func joinNestedSubValues(obj map[string]any, rule *DeclarativeNestedSubValuesSpec) string {
	const maxOuter, maxInner = 100, 50
	limit := rule.Limit
	if limit <= 0 {
		limit = 30
	}
	skip := make(map[string]bool, len(rule.ExcludeValues))
	for _, v := range rule.ExcludeValues {
		skip[v] = true
	}
	var values []string
	outer, _ := getByDotPath(obj, rule.ArrayPath).([]any)
	for _, outerItem := range outer[:min(len(outer), maxOuter)] {
		outerObj, isObject := outerItem.(map[string]any)
		if !isObject {
			continue
		}
		inner, _ := getByDotPath(outerObj, rule.SubArrayField).([]any)
		for _, innerItem := range inner[:min(len(inner), maxInner)] {
			innerObj, isObject := innerItem.(map[string]any)
			if !isObject || len(values) >= limit {
				continue
			}
			v := strings.TrimSpace(jsonScalarToString(getByDotPath(innerObj, rule.ValueField)))
			if v != "" && !skip[v] {
				skip[v] = true
				values = append(values, v)
			}
		}
	}
	sep := rule.Join
	if sep == "" {
		sep = ", "
	}
	return strings.Join(values, sep)
}

// valueInLanguage returns the value of the entry in the wanted language, or else the first value there is.
func valueInLanguage(obj map[string]any, rule *DeclarativeFindLangSpec) string {
	entries, _ := getByDotPath(obj, rule.ArrayPath).([]any)
	first := ""
	for _, el := range entries {
		entry, isObject := el.(map[string]any)
		if !isObject {
			continue
		}
		v := jsonScalarToString(entry[rule.ValueField])
		if v == "" {
			continue
		}
		if jsonScalarToString(entry[rule.LangField]) == rule.LangValue {
			return v
		}
		if first == "" {
			first = v
		}
	}
	return first
}

// dynamicKeyText reads an entry whose key another variable holds, such as the latest version in a package's "versions".
func (p *jsonTwinPage) dynamicKeyText(spec *DeclarativeVarSpec, obj map[string]any, scope jsonVarScope) string {
	rule := spec.DynamicKeyPath
	key := scope.lookup(rule.KeyVar)
	if key == "" {
		return ""
	}
	var entry any
	found := false
	if scope == jsonVarScope(p) {
		entry, found = p.selective.lookupDynEntry(rule.Base, key)
	}
	if !found {
		base, _ := getByDotPath(obj, rule.Base).(map[string]any)
		entry = base[key]
	}
	if entry == nil {
		return ""
	}
	if rule.SubPath != "" {
		if entryObj, isObject := entry.(map[string]any); isObject {
			entry = getByDotPath(entryObj, rule.SubPath)
		} else {
			entry = nil
		}
	}
	return formatExtractedJSONValue(entry, *spec, p.match.origURL)
}

func (p *jsonTwinPage) firstPathText(spec *DeclarativeVarSpec, obj map[string]any, scope jsonVarScope) string {
	for _, path := range spec.Paths {
		v := getByDotPath(obj, path)
		if v == nil {
			continue
		}
		if spec.FirstNonMatchingKey != "" {
			if key := firstKeyWithout(p.objectKeys(path), spec.FirstNonMatchingKey); key != "" {
				return key
			}
			continue
		}
		text := formatExtractedJSONValue(v, *spec, p.match.origURL)
		if spec.ExcludeEquals != "" && text == spec.ExcludeEquals {
			continue
		}
		if spec.EqualsVar != "" && text != scope.lookup(spec.EqualsVar) {
			continue
		}
		if text != "" {
			return text
		}
	}
	return ""
}

// firstKeyWithout returns the first key that does not contain part, or the first key when all do.
func firstKeyWithout(keys []string, part string) string {
	for _, k := range keys {
		if !strings.Contains(k, part) {
			return cmp.Or(k, keys[0])
		}
	}
	if len(keys) > 0 {
		return keys[0]
	}
	return ""
}

// formatsOfJSONValues are the formats that formatExtractedJSONValue and evalVar apply to the JSON value itself. The other
// formats work on the text.
var formatsOfJSONValues = map[string]bool{
	"bool_map": true, "int_comma": true, "usd_compact": true, "usd_per_million_tokens": true,
	"date_parts": true, "array_len": true, "array_len_comma": true, "object_keys": true,
	"epoch_sec_date": true, "epoch_ms_date": true, "bytes_human": true, "inverted_abstract": true,
	"gitlab_blob_html": true, "html_to_md": true, "se_markdown": true, "plain_text": true,
	"fiscal_mmdd": true, "pubchem_toc": true,
}

// applyVarTextRules applies a variable's text options in their fixed order.
func applyVarTextRules(spec *DeclarativeVarSpec, text string) string {
	text = strings.TrimPrefix(text, spec.StripPrefix)
	text = strings.TrimSuffix(text, spec.StripSuffix)
	if spec.ReplaceAll != nil && text != "" {
		text = strings.ReplaceAll(text, spec.ReplaceAll.From, spec.ReplaceAll.To)
	}
	if spec.StripFrontmatter && text != "" {
		text = stripLeadingYAMLFrontmatter(text)
	}
	if spec.Format != "" && !formatsOfJSONValues[spec.Format] {
		text = applyStringFormat(text, spec.Format)
	}
	if spec.Trim {
		text = strings.TrimSpace(text)
	}
	if spec.Upper {
		text = strings.ToUpper(text)
	}
	if spec.Lower {
		text = strings.ToLower(text)
	}
	text = stripInvisibleAndNUL(text)
	isHTTPS := strings.HasPrefix(text, "https://")
	if (spec.RequireHTTPS && !isHTTPS) || (spec.RequireHTTPPrefix && !isHTTPS && !strings.HasPrefix(text, "http://")) {
		return ""
	}
	if spec.SliceMax > 0 && text != "" {
		text = sliceRunesMax(text, spec.SliceMax)
	}
	return text
}
