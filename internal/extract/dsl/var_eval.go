package dsl

import (
	"cmp"
	"net/url"
	"strconv"
	"strings"
)

// evalStage2Var evaluates one variable on activeObj, which is the page's data or one row of it. composed reports that the
// value is Markdown already, and plainText that its characters may mean something in Markdown and must be escaped.
func evalStage2Var(
	varName string,
	spec VarSpec,
	activeObj map[string]any,
	isRootObj bool,
	s1 *stage1Result,
	orderedKeysFor func(string) []string,
	varLookup func(string) string,
	isComposedParent func(string) bool,
	isPlainTextParent func(string) bool,
	origURL string,
	opts ExecuteOptions,
) (val string, composed bool, plainText bool) {
	e := varEval{
		name:        varName,
		spec:        spec,
		obj:         activeObj,
		isRoot:      isRootObj,
		source:      s1,
		orderedKeys: orderedKeysFor,
		lookup:      varLookup,
		isComposed:  isComposedParent,
		isPlainText: isPlainTextParent,
		origURL:     origURL,
		opts:        opts,
		composed:    spec.MarkdownFormatted,
		plainText:   spec.Format == "plain_text",
	}
	if spec.CollectLinks && isRootObj && s1 != nil && opts.HTMLToMarkdown != nil {
		// e.opts is a copy, so only this variable's conversions report their links.
		convert := opts.HTMLToMarkdown
		e.opts.HTMLToMarkdown = func(fragment, base string) (string, []string) {
			md, links := convert(fragment, base)
			if strings.TrimSpace(md) != "" {
				s1.varLinks = append(s1.varLinks, links...)
			}
			return md, links
		}
	}

	val, stepsPending := e.read()
	if val == "" {
		val = e.fallback()
	}
	val = e.formatText(e.cutText(val))
	if stepsPending && (val != "" || !e.blocked) {
		val = e.runSteps(val)
	}
	if spec.Trim {
		val = strings.TrimSpace(val)
	}
	if spec.Upper {
		val = strings.ToUpper(val)
	}
	if spec.Lower {
		val = strings.ToLower(val)
	}
	val = stripInvisibleSmugglingChars(val)
	if spec.MinLen > 0 && len(val) < spec.MinLen {
		return "", false, false
	}
	isHTTPS := strings.HasPrefix(val, "https://")
	if (spec.RequireHTTPS && !isHTTPS) || (spec.RequireHTTPPrefix && !isHTTPS && !strings.HasPrefix(val, "http://")) {
		val = ""
	}
	if spec.SliceMax > 0 && val != "" {
		val = sliceUTF16UnitsMax(val, spec.SliceMax)
	}
	val = capScalarOutput(val)
	if val != "" && (spec.ItemWrap == "`" || strings.Contains(spec.Join, "`")) {
		e.composed = true
	}
	return val, e.composed, e.plainText
}

// varEval is the evaluation of one variable.
type varEval struct {
	name    string
	spec    VarSpec // a copy: a pointer here would move the caller's to the heap for every variable
	obj     map[string]any
	isRoot  bool
	source  *stage1Result
	origURL string
	opts    ExecuteOptions

	// How the variable reads the others. All but lookup may be nil.
	orderedKeys func(string) []string
	lookup      func(string) string
	isComposed  func(string) bool
	isPlainText func(string) bool

	composed  bool
	plainText bool
	blocked   bool // the variable's conditions did not hold

	// raw is the JSON value for steps that work on the value itself rather than on its text.
	raw    any
	hasRaw bool
}

// takeMarks marks the value as the variable it was copied from is marked.
func (e *varEval) takeMarks(from string) {
	if e.isComposed != nil && e.isComposed(from) {
		e.composed = true
	}
	if e.isPlainText != nil && e.isPlainText(from) {
		e.plainText = true
	}
}

// read returns the value from the one source that the spec names. stepsPending reports that the spec's steps must still
// run, after the text options.
func (e *varEval) read() (val string, stepsPending bool) {
	spec := &e.spec
	hasSteps := len(spec.Steps) > 0
	switch {
	case !e.conditionsHold():
		if spec.FallbackVar != "" {
			val = e.lookup(spec.FallbackVar)
			e.takeMarks(spec.FallbackVar)
		}
		e.blocked = true
		return val, hasSteps
	case spec.RegexSplit != nil:
		if spec.Each != nil {
			val = e.mapEach(evalRegexSplit(*spec.RegexSplit, e.lookup))
		}
		return val, hasSteps
	case spec.LenOf != "":
		return e.length(), hasSteps
	case spec.Literal != "":
		return spec.Literal, hasSteps
	case spec.Template != "":
		return e.expandTemplate(), hasSteps
	case len(spec.CoalesceVars) > 0:
		return e.coalesce(), hasSteps
	case spec.Format == "bool_map":
		if anyPathTruthy(e.obj, spec.Paths) {
			return spec.TrueValue, false
		}
		return spec.FalseValue, false
	case spec.Format == "pubchem_toc" && spec.TocHeading != "":
		return lookupPubchemTocField(e.obj, spec.TocHeading, 0), false
	case spec.NestedSubValues != nil:
		return joinNestedSubValues(e.obj, spec.NestedSubValues), false
	case spec.FindInArrayLang != nil:
		return valueInLanguage(e.obj, spec.FindInArrayLang), false
	case spec.DynamicKeyPath != nil:
		return e.dynamicKeyValue(), false
	}
	return e.readSources(), false
}

// conditionsHold reports whether every variable in whenVars has a value and, if whenAnyVars is set, one in it too.
func (e *varEval) conditionsHold() bool {
	allSet := true
	for _, name := range e.spec.WhenVars {
		if e.lookup(name) == "" {
			allSet = false
			break
		}
	}
	for _, name := range e.spec.WhenAnyVars {
		if e.lookup(name) != "" {
			return allSet
		}
	}
	return allSet && len(e.spec.WhenAnyVars) == 0
}

func (e *varEval) mapEach(raw any) string {
	val, composed := evalEachValue(raw, e.spec, e.lookup, e.origURL, e.opts)
	if composed && val != "" {
		e.composed = true
	}
	return val
}

func (e *varEval) length() string {
	list := GetByDotPath(e.obj, e.spec.LenOf)
	if list == nil && e.spec.CaseInsensitive {
		list = GetByDotPathFold(e.obj, e.spec.LenOf)
	}
	if len(e.spec.PathTypes) > 0 && !jsonTypeListed(list, e.spec.PathTypes) {
		return ""
	}
	return lenOfValue(list)
}

func (e *varEval) expandTemplate() string {
	tmpl := e.spec.Template
	if e.spec.SafeMarkdownTpl && (strings.Contains(tmpl, "`") || strings.Contains(tmpl, "](")) {
		e.composed = true
		return expandSafeMarkdownTemplate(tmpl, e.lookup, e.isComposed)
	}
	val := expandPlainTemplate(tmpl, e.lookup) // first, because a variable has its marks once it is evaluated
	if name, ok := soleTemplateVar(tmpl); ok {
		e.takeMarks(name)
	}
	return val
}

// soleTemplateVar returns the name in a template that is nothing but one `{name}`.
func soleTemplateVar(tmpl string) (string, bool) {
	if strings.HasPrefix(tmpl, "{") && strings.HasSuffix(tmpl, "}") && strings.Count(tmpl, "{") == 1 {
		return tmpl[1 : len(tmpl)-1], true
	}
	return "", false
}

func (e *varEval) coalesce() string {
	for _, name := range e.spec.CoalesceVars {
		val := e.lookup(name)
		if val == "" {
			continue
		}
		if e.isComposed != nil && e.isComposed(name) {
			e.composed = true
		}
		if e.source != nil && e.source.htmlCtx != nil {
			if links := e.source.htmlCtx.bodyLinksByVar[name]; links != nil {
				e.keepLinks(links)
			}
		}
		return val
	}
	return ""
}

// keepLinks remembers the links of the HTML that a page variable was converted from.
func (e *varEval) keepLinks(links []string) {
	if e.isRoot && e.name != "" {
		e.source.htmlCtx.bodyLinksByVar[e.name] = links
	}
}

func anyPathTruthy(obj map[string]any, paths []string) bool {
	for _, path := range paths {
		raw := GetByDotPath(obj, path)
		if s, isString := raw.(string); isString && strings.HasSuffix(path, "exports") {
			// package.json `exports` can be one file name; only a types file counts.
			if strings.Contains(s, "types") {
				return true
			}
		} else if IsTruthy(raw) {
			return true
		}
	}
	return false
}

// joinNestedSubValues joins the distinct values of a field in an array inside each item of another array.
func joinNestedSubValues(obj map[string]any, rule *NestedSubValuesSpec) string {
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
	outer, _ := GetByDotPath(obj, rule.ArrayPath).([]any)
	for _, outerItem := range outer[:min(len(outer), maxOuter)] {
		outerObj, isObject := outerItem.(map[string]any)
		if !isObject {
			continue
		}
		inner, _ := GetByDotPath(outerObj, rule.SubArrayField).([]any)
		for _, innerItem := range inner[:min(len(inner), maxInner)] {
			innerObj, isObject := innerItem.(map[string]any)
			if !isObject || len(values) >= limit {
				continue
			}
			v := strings.TrimSpace(ScalarToString(GetByDotPath(innerObj, rule.ValueField)))
			if v != "" && !skip[v] {
				skip[v] = true
				values = append(values, v)
			}
		}
	}
	return joinFirst(values, len(values), rule.Join)
}

// joinFirst joins at most limit values with sep, or with ", " when sep is empty.
func joinFirst(values []string, limit int, sep string) string {
	if sep == "" {
		sep = ", "
	}
	return strings.Join(values[:min(len(values), limit)], sep)
}

// valueInLanguage returns the value of the entry in the wanted language, or else the first value there is.
func valueInLanguage(obj map[string]any, rule *FindLangSpec) string {
	entries, _ := GetByDotPath(obj, rule.ArrayPath).([]any)
	first := ""
	for _, el := range entries[:min(len(entries), MaxCollectionItems)] {
		entry, isObject := el.(map[string]any)
		if !isObject {
			continue
		}
		v := ScalarToString(entry[rule.ValueField])
		if v == "" {
			continue
		}
		if ScalarToString(entry[rule.LangField]) == rule.LangValue {
			return v
		}
		if first == "" {
			first = v
		}
	}
	return first
}

// dynamicKeyValue reads an entry whose key another variable holds, such as the latest version in a package's "versions".
func (e *varEval) dynamicKeyValue() string {
	rule := e.spec.DynamicKeyPath
	key := e.lookup(rule.KeyVar)
	if key == "" {
		return ""
	}
	base, _ := GetByDotPath(e.obj, rule.Base).(map[string]any)
	entry := base[key]
	if entry == nil {
		return ""
	}
	if rule.SubPath != "" {
		if entryObj, isObject := entry.(map[string]any); isObject {
			entry = GetByDotPath(entryObj, rule.SubPath)
		} else {
			entry = nil
		}
	}
	return formatExtractedValue(entry, e.spec, e.lookup, e.origURL, e.opts)
}

// readSources tries the sources of an ordinary variable in order: the data, the page URL, then the HTML. The steps then
// work on what was found.
func (e *varEval) readSources() string {
	spec := &e.spec
	val := e.firstObjectKey()
	if val == "" && len(spec.Paths) > 0 {
		val = e.readPaths(GetByDotPath)
		if val == "" && !e.hasRaw && spec.CaseInsensitive {
			val = e.readPaths(GetByDotPathFold)
		}
	}
	if val == "" && !e.hasRaw {
		val = e.readURL()
	}
	if val == "" && !e.hasRaw && e.source != nil && e.source.htmlCtx != nil {
		val = e.readHTML(e.source.htmlCtx)
	}
	if len(spec.Steps) == 0 {
		return val
	}
	var input any = val
	if e.hasRaw {
		input = e.raw
	} else if val == "" && len(spec.Paths) == 0 && spec.CSSText == nil && spec.CSSAttr == nil && spec.MetaKeys == nil {
		input = e.obj
	}
	return e.runSteps(input)
}

func (e *varEval) runSteps(input any) string {
	val := ScalarToString(runStepPipeline(input, e.spec.Steps, e.obj, e.lookup, e.origURL, e.opts))
	if stepsMakeMarkdown(e.spec.Steps) {
		e.composed = true
	}
	return val
}

func stepsMakeMarkdown(steps []StepSpec) bool {
	for i := range steps {
		step := &steps[i]
		if step.Op == "htmlToMd" || (step.Op == "treeText" && step.Mode == "editorjs") || (step.Op == "plainField" && step.Mode != "") {
			return true
		}
	}
	return false
}

func (e *varEval) firstObjectKey() string {
	for _, key := range e.spec.FirstMatchingObjectKey {
		if obj, isObject := GetByDotPath(e.obj, key).(map[string]any); isObject && len(obj) > 0 {
			return key
		}
	}
	return ""
}

// readPaths returns the text of the first path with a usable value. When the steps want the value itself, it goes to
// e.raw instead.
func (e *varEval) readPaths(get func(root any, path string) any) string {
	spec := &e.spec
	for _, path := range spec.Paths {
		raw := get(e.obj, path)
		if raw != nil && PathHasFanOut(path) && !varKeepsFanOutList(*spec) {
			raw = FirstNonEmptyPathValue(raw)
		}
		if raw == nil || (len(spec.PathTypes) > 0 && !jsonTypeListed(raw, spec.PathTypes)) {
			continue
		}
		if varStepsTakeRawValue(*spec) {
			if spec.Steps[0].Op == "treeText" && evalTreeText(raw, spec.Steps[0], e.origURL, e.opts) == "" {
				continue
			}
			e.raw, e.hasRaw = raw, true
			return ""
		}
		if spec.FirstNonMatchingKey != "" && e.orderedKeys != nil {
			if key := firstKeyWithout(e.orderedKeys(path), spec.FirstNonMatchingKey); key != "" {
				return key
			}
			continue
		}
		if text := e.selectValue(raw, *spec); e.accepts(text) {
			return text
		}
	}
	return ""
}

// firstKeyWithout returns the first key that does not contain part, or the first key when all do.
func firstKeyWithout(keys []string, part string) string {
	for _, key := range keys {
		if !strings.Contains(key, part) {
			return cmp.Or(key, keys[0])
		}
	}
	if len(keys) > 0 {
		return keys[0]
	}
	return ""
}

// accepts reports whether the text of a path meets the variable's conditions on it.
func (e *varEval) accepts(text string) bool {
	spec := &e.spec
	if (spec.Trim || spec.Format == "trim") && strings.TrimSpace(text) == "" {
		return false
	}
	if spec.ExcludeEquals != "" && text == spec.ExcludeEquals {
		return false
	}
	return text != "" && (spec.EqualsVar == "" || text == e.lookup(spec.EqualsVar))
}

// selectValue renders a value: through `each` when the variable has one, and otherwise in the format of spec.
func (e *varEval) selectValue(raw any, spec VarSpec) string {
	if spec.Each != nil {
		return e.mapEach(raw)
	}
	return formatExtractedValue(raw, spec, e.lookup, e.origURL, e.opts)
}

func (e *varEval) readURL() string {
	if e.origURL == "" || (len(e.spec.QueryParams) == 0 && e.spec.URLPathSegment == nil) {
		return ""
	}
	u, err := url.Parse(strings.TrimSpace(e.origURL))
	if err != nil {
		return ""
	}
	if len(e.spec.QueryParams) > 0 {
		query := u.Query()
		for _, name := range e.spec.QueryParams {
			if v := strings.TrimSpace(query.Get(name)); v != "" {
				return v
			}
		}
	}
	path := strings.Trim(u.Path, "/")
	if e.spec.URLPathSegment == nil || path == "" {
		return ""
	}
	segments := strings.Split(path, "/")
	i := *e.spec.URLPathSegment
	if i < 0 {
		i += len(segments)
	}
	if i < 0 || i >= len(segments) {
		return ""
	}
	return strings.TrimSpace(segments[i])
}

// readHTML tries the sources of an HTML page in a fixed order, from structured data to a regex on the page.
func (e *varEval) readHTML(page *htmlReadContext) string {
	spec := &e.spec
	if v := e.firstPageValue(page.embeddedObj, spec.EmbeddedPaths); v != "" {
		return v
	}
	if len(spec.CSSHTMLToMd) == 0 { // otherwise the JSON-LD value is HTML, for htmlToMarkdown
		if v := e.firstPageValue(page.ldObj, spec.JSONLdPaths); v != "" {
			return v
		}
	}
	if v := e.metaText(page); v != "" {
		return v
	}
	if v := e.elementText(page); v != "" {
		return v
	}
	if v := e.pageMarkdown(page); v != "" {
		return v
	}
	return e.regexMatch(page)
}

// firstPageValue returns the first value in an object found in the page, such as its JSON-LD.
func (e *varEval) firstPageValue(obj map[string]any, paths []string) string {
	if obj == nil || len(paths) == 0 {
		return ""
	}
	spec := e.spec
	spec.DomObjectScalar = true
	if spec.DefaultArrayJoin == "" {
		spec.DefaultArrayJoin = ", "
	}
	for _, path := range paths {
		if v := strings.TrimSpace(e.selectValue(GetByDotPath(obj, path), spec)); v != "" {
			return v
		}
	}
	return ""
}

func (e *varEval) metaText(page *htmlReadContext) string {
	spec := &e.spec
	if spec.AllMetaKey != "" {
		limit := spec.Limit
		if limit <= 0 {
			limit = 20
		}
		if v := joinFirst(extractAllMetaContentsLinear(page.rawHTML, spec.AllMetaKey), limit, spec.Join); v != "" {
			return v
		}
	}
	for _, key := range spec.MetaKeys {
		v := page.metaContent(key)
		if v != "" && spec.StripRegexSuffix != "" {
			if re := getCachedLinearRegex(spec.StripRegexSuffix); re != nil {
				if loc := re.FindStringIndex(v); loc != nil {
					v = strings.TrimSpace(v[:loc[0]])
				}
			}
		}
		if v != "" {
			return v
		}
	}
	return ""
}

// elementText returns the text or an attribute of the elements that the variable's selectors match.
func (e *varEval) elementText(page *htmlReadContext) string {
	spec := &e.spec
	for _, selector := range spec.CSSText {
		text := ""
		if selector == ":scope" {
			text = page.getDoc().text()
		} else {
			text = page.getDoc().text(selector)
		}
		if text != "" {
			return text
		}
	}
	if spec.CSSAttr != nil {
		if v := strings.TrimSpace(page.getDoc().attrOf(spec.CSSAttr.Selector, spec.CSSAttr.Attr)); v != "" {
			return v
		}
	}
	all := spec.CSSAllText
	if all == nil {
		return ""
	}
	maxNodes := all.Limit
	if maxNodes <= 0 {
		maxNodes = 50
	}
	dedupe := all.Dedupe == nil || *all.Dedupe
	seen := make(map[string]bool)
	var texts []string
	for _, node := range page.getDoc().selectNodes(all.Selector, maxNodes) {
		text := node.text()
		if text == "" || (dedupe && seen[text]) {
			continue
		}
		seen[text] = true
		texts = append(texts, text)
	}
	limit := len(texts)
	if spec.Limit > 0 {
		limit = spec.Limit
	}
	return joinFirst(texts, limit, all.Join)
}

// pageMarkdown converts the page's main content, or the first element with content that a selector matches, to Markdown.
func (e *varEval) pageMarkdown(page *htmlReadContext) string {
	spec := &e.spec
	selectors := spec.CSSHTMLToMd
	if spec.MainContentMd {
		if e.opts.ExtractMainMarkdownNoImages == nil {
			selectors = []string{"main", "article", "body"}
		} else if md, links := e.opts.ExtractMainMarkdownNoImages(page.rawHTML, page.baseURL); strings.TrimSpace(md) != "" {
			e.composed = true
			e.keepLinks(links)
			return strings.TrimSpace(md)
		}
	}
	if len(selectors) == 0 {
		return ""
	}
	convert := page.htmlToMD
	if spec.CSSHTMLToMdNoImages && e.opts.HTMLToMarkdownNoImages != nil {
		convert = e.opts.HTMLToMarkdownNoImages
	}
	for _, selector := range selectors {
		fragment := page.getDoc().innerHTMLExcluding(selector, spec.CSSHTMLToMdExclude)
		if md := e.fragmentMarkdown(fragment, page.baseURL, convert); md != "" {
			return md
		}
	}
	if page.ldObj == nil {
		return ""
	}
	// Pages that load the body later often carry its HTML in JSON-LD.
	for _, path := range spec.JSONLdPaths {
		fragment, _ := GetByDotPath(page.ldObj, path).(string)
		if md := e.fragmentMarkdown(fragment, page.baseURL, page.htmlToMD); md != "" {
			return md
		}
	}
	return ""
}

// fragmentMarkdown converts HTML to Markdown and keeps its links, or to plain text when there is no converter.
func (e *varEval) fragmentMarkdown(fragment, baseURL string, convert func(fragment, baseURL string) (string, []string)) string {
	if strings.TrimSpace(fragment) == "" {
		return ""
	}
	if convert == nil {
		return stripTagsInlineLinear(fragment)
	}
	md, links := convert(fragment, baseURL)
	md = strings.TrimSpace(md)
	if md != "" {
		e.composed = true
		e.keepLinks(links)
	}
	return md
}

func (e *varEval) regexMatch(page *htmlReadContext) string {
	rule := e.spec.RegexExtract
	if rule == nil || getCachedLinearRegex(rule.Pattern) == nil {
		return ""
	}
	var match string
	var ok bool
	if rule.Source == "raw" || rule.Source == "markup" {
		match, ok = evalRegexExtractOnPage(rule, page.rawHTML, page.baseURL)
	} else {
		match, ok = evalCachedLinearRegexSubmatch(rule.Pattern, page.regexCorpus(rule.Source), rule.Group)
	}
	if !ok {
		return ""
	}
	switch rule.Transform {
	case "upper":
		return strings.ToUpper(match)
	case "lower":
		return strings.ToLower(match)
	}
	return match
}

// fallback returns the value for a variable whose own source has none.
func (e *varEval) fallback() string {
	spec := &e.spec
	if spec.FallbackVar != "" && spec.Template == "" {
		val := e.lookup(spec.FallbackVar)
		if e.isComposed != nil && e.isComposed(spec.FallbackVar) {
			e.composed = true
		}
		if val != "" {
			return val
		}
	}
	if spec.FallbackTemplate != "" {
		if val := expandPlainTemplate(spec.FallbackTemplate, e.lookup); val != "" {
			return val
		}
	}
	return spec.Default
}

// cutText removes the parts of the text that the spec names.
func (e *varEval) cutText(val string) string {
	spec := &e.spec
	if spec.StripPrefix != "" {
		if !spec.StripIgnoreCase {
			val = strings.TrimPrefix(val, spec.StripPrefix)
		} else if n := len(spec.StripPrefix); len(val) >= n && strings.EqualFold(val[:n], spec.StripPrefix) {
			val = strings.TrimSpace(val[n:])
		}
	}
	if spec.StripSuffix != "" {
		if !spec.StripIgnoreCase {
			val = strings.TrimSuffix(val, spec.StripSuffix)
		} else if n := len(val) - len(spec.StripSuffix); n >= 0 && strings.EqualFold(val[n:], spec.StripSuffix) {
			val = strings.TrimSpace(val[:n])
		}
	}
	if spec.HasReplace && val != "" {
		val = ReplaceLiteralBounded(val, spec.ReplaceFrom, spec.ReplaceTo)
	}
	if spec.StripFrontmatter && val != "" {
		val = stripLeadingYAMLFrontmatter(val)
	}
	return val
}

// formatText applies the formats that work on text. formatExtractedValue has applied those that need the JSON value.
func (e *varEval) formatText(val string) string {
	switch e.spec.Format {
	case "trim":
		return strings.TrimSpace(val)
	case "strip_tags":
		return stripTagsInlineLinear(val)
	case "strip_leading_h1":
		return stripLeadingMarkdownH1(val)
	case "demote_h1":
		return demoteLeadingMarkdownH1(val)
	case "jats_abstract":
		const label = "abstract"
		text := stripTagsInlineLinear(val)
		if n := len(label); len(text) > n && strings.EqualFold(text[:n], label) && (text[n] == ' ' || text[n] == '\t') {
			text = strings.TrimSpace(text[n+1:])
		}
		return text
	case "free_or_currency":
		return e.formatPrice(val)
	case "html_to_md", "se_markdown":
		e.composed = true
	}
	return val
}

func (e *varEval) formatPrice(amount string) string {
	if amount == "" {
		return ""
	}
	currency := ""
	if e.spec.CurrencyVar != "" {
		currency = e.lookup(e.spec.CurrencyVar)
	}
	if currency == "" {
		currency = "USD"
	}
	if f, err := strconv.ParseFloat(strings.TrimSpace(amount), 64); err == nil && f == 0 {
		return "Free"
	}
	return currency + " " + amount
}
