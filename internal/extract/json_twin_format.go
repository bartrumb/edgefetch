package extract

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// formatJSONBytesTwin renders a JSON answer with an adapter's `extract` rules. It returns false when the answer does not
// have the shape the rules expect, and the caller then reads the page itself.
func (m *DeclarativeTwinMatch) formatJSONBytesTwin(rawBytes []byte, ext DeclarativeExtractSpec) (*DeclarativeFormattedDoc, bool) {
	p, ok := m.decodeJSONTwinPage(rawBytes, ext)
	if !ok || !jsonTwinGuardsHold(p.root, ext) {
		return nil, false
	}
	if find := ext.FindInArray; find != nil {
		items, isArray := getByDotPath(p.root, find.ArrayPath).([]any)
		if !isArray {
			return nil, false
		}
		item := findJSONArrayItem(items, find, m.params)
		if item == nil {
			if ext.FallbackExtract != nil {
				return m.formatJSONBytesTwin(rawBytes, *ext.FallbackExtract)
			}
			return nil, false
		}
		p.root, p.foundInArray = item, true
	}
	if !hasRequiredJSONFields(p.root, ext) {
		return nil, false
	}

	for _, name := range sortedMapKeys(ext.Vars) {
		p.lookup(name)
	}
	for _, name := range ext.RequireVars {
		if strings.TrimSpace(p.lookup(name)) == "" {
			return nil, false
		}
	}
	p.title = titleFromTemplates(ext.TitleTemplate, ext.TitleWhenVar, ext.TitleFallbackTemplate, p.lookup)
	if p.title == "" {
		return nil, false
	}
	if ext.CodeByPath != nil {
		return p.codeDoc(ext.CodeByPath)
	}
	return p.doc(), true
}

// jsonTwinPage is one JSON answer being rendered with an adapter's `extract` rules.
type jsonTwinPage struct {
	match *DeclarativeTwinMatch
	ext   *DeclarativeExtractSpec
	raw   []byte

	// root is the object that paths start from. unwrapped and foundInArray say how it was reached, which tells whether
	// the key order of an object can still be read from raw.
	root         map[string]any
	selective    *selectiveJSONCache
	unwrapped    bool
	foundInArray bool

	vars     jsonVarValues
	visiting map[string]bool // variables being evaluated, so that a cycle ends

	title    string
	sections []string
	records  []map[string]any
	links    []string
	linkSeen map[string]bool
}

func (m *DeclarativeTwinMatch) decodeJSONTwinPage(raw []byte, ext DeclarativeExtractSpec) (*jsonTwinPage, bool) {
	p := &jsonTwinPage{
		match:    m,
		ext:      &ext,
		raw:      raw,
		vars:     newJSONVarValues(len(ext.Vars)),
		visiting: make(map[string]bool),
		linkSeen: make(map[string]bool),
	}
	if root, cache, ok := decodeJSONSelectiveForSpec(raw, ext); ok {
		p.root, p.selective = root, cache
		return p, true
	}
	value, ok := decodeJSONWithNumbers(raw)
	if !ok {
		return nil, false
	}
	if items, isArray := value.([]any); isArray {
		switch {
		case ext.WrapRootArrayAs != "":
			value = map[string]any{ext.WrapRootArrayAs: items}
		case ext.UnwrapFirstArrayElement && len(items) > 0:
			value = items[0]
			p.unwrapped = true
		}
	}
	root, isObject := value.(map[string]any)
	if isObject && ext.RootPath != "" {
		root, isObject = getByDotPath(root, ext.RootPath).(map[string]any)
	}
	if !isObject {
		return nil, false
	}
	p.root = root
	return p, true
}

func jsonTwinGuardsHold(root map[string]any, ext DeclarativeExtractSpec) bool {
	if dsl.CheckNegativeJSONError(root) {
		return false
	}
	if ext.RejectIfFieldTruthy != "" && isJSONTruthy(getByDotPath(root, ext.RejectIfFieldTruthy)) {
		return false
	}
	if want := ext.RequireFieldEquals; want != nil && jsonScalarToString(getByDotPath(root, want.Path)) != want.Value {
		return false
	}
	if want := ext.RequireArrayItemField; want != nil {
		items, isArray := getByDotPath(root, want.ArrayPath).([]any)
		if !isArray {
			return false
		}
		if len(items) > 0 {
			first, isObject := items[0].(map[string]any)
			if !isObject || !isJSONTruthy(getByDotPath(first, want.Field)) {
				return false
			}
		}
	}
	return true
}

// hasTruthyJSONErrorValue reports whether a decoded JSON error field holds a non-empty error value
// (truthy scalar, non-whitespace string, non-empty array, or non-empty object).
func hasTruthyJSONErrorValue(v any) bool {
	switch tv := v.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(tv) != ""
	case []any:
		return len(tv) > 0
	case map[string]any:
		return len(tv) > 0
	default:
		return dsl.IsTruthy(tv)
	}
}

// findJSONArrayItem returns the first object that the page URL names, or nil.
func findJSONArrayItem(items []any, find *DeclarativeFindInArray, params map[string]string) map[string]any {
	param := func(name string) string { return params[name] }
	want := expandTemplate(find.MatchTemplate, param)
	if want == "" {
		return nil
	}
	wantEnd := ""
	if find.EndsWithField != "" {
		wantEnd = expandTemplate(find.EndsWithTemplate, param)
	}
	fields := find.MatchFields
	if len(fields) == 0 && find.MatchField != "" {
		fields = []string{find.MatchField}
	}
	for _, item := range items {
		obj, isObject := item.(map[string]any)
		if !isObject {
			continue
		}
		for _, field := range fields {
			got := jsonScalarToString(getByDotPath(obj, field))
			if got == want || (find.IgnoreCase && strings.EqualFold(got, want)) {
				return obj
			}
		}
		if wantEnd != "" && strings.HasSuffix(jsonScalarToString(getByDotPath(obj, find.EndsWithField)), wantEnd) {
			return obj
		}
	}
	return nil
}

func hasRequiredJSONFields(root map[string]any, ext DeclarativeExtractSpec) bool {
	for _, field := range ext.RequireFields {
		switch v := getByDotPath(root, field).(type) {
		case string:
			if v == "" {
				return false
			}
		case json.Number, float64:
		default:
			return false
		}
	}
	if len(ext.RequireAnyFields) == 0 {
		return true
	}
	for _, field := range ext.RequireAnyFields {
		v := getByDotPath(root, field)
		if items, isArray := v.([]any); isArray {
			if len(items) > 0 {
				return true
			}
		} else if isJSONTruthy(v) {
			return true
		}
	}
	return false
}

// objectKeys returns the keys of the object at path, in document order when that is still known.
func (p *jsonTwinPage) objectKeys(path string) []string {
	if p.selective != nil {
		if keys, ok := p.selective.orderedKeys[path]; ok {
			return keys
		}
	}
	if !p.foundInArray && p.ext.WrapRootArrayAs == "" {
		var segs []string
		if p.unwrapped {
			segs = append(segs, "0")
		}
		for _, part := range []string{p.ext.RootPath, path} {
			if part != "" {
				segs = append(segs, strings.Split(part, ".")...)
			}
		}
		if keys := extractOrderedObjectKeys(p.raw, segs); len(keys) > 0 {
			return keys
		}
	}
	obj, _ := getByDotPath(p.root, path).(map[string]any)
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// codeDoc renders an answer that is one source file, fenced in the language of its file name.
func (p *jsonTwinPage) codeDoc(rule *DeclarativeCodeByPathSpec) (*DeclarativeFormattedDoc, bool) {
	source := p.lookup(rule.SourceVar)
	if strings.TrimSpace(source) == "" {
		return nil, false
	}
	lang, isMarkdown := detectDeclarativeFenceLang(p.match.params[rule.PathParam])
	md := strings.TrimSpace(source)
	if !isMarkdown || !rule.RawIfMarkdown {
		md = "# " + escapeDeclMarkdownBrackets(p.title) + "\n\n" + safeDeclarativeFence(source, lang)
	}
	return &DeclarativeFormattedDoc{Title: p.title, Markdown: md}, true
}

func (p *jsonTwinPage) doc() *DeclarativeFormattedDoc {
	ext := p.ext
	for i := range ext.Sections {
		sec := &ext.Sections[i]
		if varHolds(sec.WhenVar, sec.UnlessVar, p.lookup) {
			p.renderSection(sec)
		}
	}
	md := strings.Join(p.blocks(), "\n\n")

	for _, name := range ext.LinksVars {
		p.addLink(p.lookup(name))
	}
	for _, tmpl := range ext.LinkTemplates {
		p.addLink(expandTemplate(tmpl, p.lookup))
	}
	if len(p.records) == 0 {
		p.addRecord(ext.RecordFields, p.lookup)
	}
	doc := &DeclarativeFormattedDoc{
		Title:       p.title,
		Description: p.varOrTemplate(ext.DescriptionVar, ext.DescriptionTemplate),
		Author:      p.varOrTemplate(ext.AuthorVar, ext.AuthorTemplate),
		Markdown:    md,
		Links:       p.links,
		Records:     p.records,
	}
	if ext.PublishedTimeVar != "" {
		doc.PublishedTime = p.lookup(ext.PublishedTimeVar)
	}
	return doc
}

func (p *jsonTwinPage) varOrTemplate(name, tmpl string) string {
	if tmpl != "" {
		return expandTemplate(tmpl, p.lookup)
	}
	if name != "" {
		return p.lookup(name)
	}
	return ""
}

// blocks returns the page from the title down to the sections, which must have been rendered before.
func (p *jsonTwinPage) blocks() []string {
	ext := p.ext
	expand := func(tmpl string) string {
		return strings.TrimSpace(expandSafeMarkdownTemplate(tmpl, p.lookup, p.isComposed))
	}
	var intro []string
	add := func(block string) {
		if block != "" {
			intro = append(intro, block)
		}
	}

	if meta := strings.Join(renderLabelled(ext.MetaLine, "", p.lookup, expand), " · "); meta != "" {
		if ext.MetaLineItalic {
			meta = "*" + meta + "*"
		}
		add(meta)
	}
	if ext.BlockquoteTemplate != "" && varHolds(ext.BlockquoteWhenVar, "", p.lookup) {
		add(expand(ext.BlockquoteTemplate))
	}
	if ext.IntroVar != "" {
		add(p.blockText(ext.IntroVar))
	}
	bullets := renderLabelled(ext.Bullets, "- ", p.lookup, expand)
	add(strings.Join(append(bullets, p.objectLinkBullets()...), "\n"))

	body := ""
	if ext.BodyVar != "" {
		body = strings.TrimSpace(p.lookup(ext.BodyVar))
		if p.isPlainText(ext.BodyVar) && !p.isComposed(ext.BodyVar) {
			body = escapeDeclPlainTextPreservingNewlines(body)
		} else if body != "" {
			body = ConvertEmbeddedHTMLInMarkdownDoc(dsl.NormalizeBlankLineBeforeFences(body))
		}
	}
	var blocks []string
	onlyBody := len(intro) == 0 && len(p.sections) == 0
	if !onlyBody || !strings.HasPrefix(body, "# ") { // a body alone keeps its own H1
		blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(p.title))
	}
	blocks = append(blocks, intro...)
	if body != "" {
		blocks = append(blocks, body)
	}
	if ext.FooterItalicTemplate != "" && varHolds(ext.FooterItalicWhenVar, "", p.lookup) {
		if footer := expand(ext.FooterItalicTemplate); footer != "" {
			blocks = append(blocks, "*"+strings.NewReplacer("\r", " ", "\n", " ", "*", `\*`).Replace(footer)+"*")
		}
	}
	return append(blocks, p.sections...)
}

// blockText returns a variable as a block of text, escaped unless it is Markdown already.
func (p *jsonTwinPage) blockText(name string) string {
	text := strings.TrimSpace(p.lookup(name))
	if text != "" && !p.isComposed(name) && !isDeclarativeVarMarkdownFormatted(p.ext.Vars, nil, name, 0) {
		text = escapeDeclMarkdownBlock(text)
	}
	return text
}

// objectLinkBullets lists an object of label/URL pairs, such as a package's project links.
func (p *jsonTwinPage) objectLinkBullets() []string {
	const maxObjectLinks = 50
	if p.ext.ObjectLinksPath == "" {
		return nil
	}
	links, isObject := getByDotPath(p.root, p.ext.ObjectLinksPath).(map[string]any)
	if !isObject {
		return nil
	}
	labels := p.objectKeys(p.ext.ObjectLinksPath)
	var bullets []string
	for _, label := range labels[:min(len(labels), maxObjectLinks)] {
		href, _ := links[label].(string)
		if href = strings.TrimSpace(href); isSafePublicHTTPSFeedURL(href) {
			bullets = append(bullets, fmt.Sprintf("- **%s**: %s", escapeDeclMarkdownBrackets(SanitizeScrapedMeta(label)), sanitizeDeclLinkURLVal(href)))
		}
	}
	return bullets
}

func (p *jsonTwinPage) addLink(link string) {
	const maxLinks = 2000
	link = strings.TrimSpace(link)
	if strings.HasPrefix(link, "https://") && !strings.ContainsAny(link, " \t\r\n<>") && !p.linkSeen[link] && len(p.links) < maxLinks {
		p.linkSeen[link] = true
		p.links = append(p.links, link)
	}
}

// addRecord adds a record with the fields that are not empty, if there are any.
func (p *jsonTwinPage) addRecord(fields map[string]string, lookup func(string) string) {
	if len(fields) == 0 {
		return
	}
	record := make(map[string]any, len(fields))
	for _, name := range sortedMapKeys(fields) {
		if val := strings.TrimSpace(expandTemplate(fields[name], lookup)); val != "" {
			record[name] = val
		}
	}
	if len(record) > 0 {
		p.records = append(p.records, record)
	}
}

// ── Template helpers shared by the JSON and the DOM formatter ───────────────────────────────────

// titleFromTemplates renders a page title. The fallback template is used when whenVar is empty, or without a whenVar
// when the main template gives nothing.
func titleFromTemplates(tmpl, whenVar, fallback string, lookup func(string) string) string {
	if whenVar != "" {
		if lookup(whenVar) == "" {
			tmpl = fallback
		}
		return SanitizeScrapedMeta(expandTemplate(tmpl, lookup))
	}
	title := expandTemplate(tmpl, lookup)
	if strings.TrimSpace(title) == "" && fallback != "" {
		title = expandTemplate(fallback, lookup)
	}
	return SanitizeScrapedMeta(title)
}

// varHolds reports whether whenVar has a value and unlessVar has none. An empty name sets no condition.
func varHolds(whenVar, unlessVar string, lookup func(string) string) bool {
	return (whenVar == "" || lookup(whenVar) != "") && (unlessVar == "" || lookup(unlessVar) == "")
}

// templateVarsPresent reports whether every variable in all has a value and, unless anyOf is empty, one in anyOf too.
func templateVarsPresent(all, anyOf []string, lookup func(string) string) bool {
	present := true
	for _, name := range all {
		if lookup(name) == "" {
			present = false
			break
		}
	}
	for _, name := range anyOf {
		if lookup(name) != "" {
			return present
		}
	}
	return present && len(anyOf) == 0
}

// renderLabelled renders `**Label**: value` lines that start with prefix, without those that have no value.
func renderLabelled(specs []DeclarativeBulletSpec, prefix string, lookup, expand func(string) string) []string {
	var lines []string
	for _, spec := range specs {
		if !varHolds(spec.WhenVar, spec.UnlessVar, lookup) {
			continue
		}
		value := expand(spec.Template)
		if value == "" {
			continue
		}
		if spec.Label != "" {
			value = "**" + spec.Label + "**: " + value
		}
		lines = append(lines, prefix+value)
	}
	return lines
}

// underHeading puts an H2 above body, or returns body alone when there is no heading.
func underHeading(heading, body string) string {
	if heading == "" {
		return body
	}
	return "## " + heading + "\n\n" + body
}
