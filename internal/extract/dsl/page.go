package dsl

import (
	"fmt"
	"strconv"
	"strings"
)

// page is one page being rendered: its data, its variables, and the parts of the document made so far.
type page struct {
	spec   *Spec
	input  Input
	opts   ExecuteOptions
	source *stage1Result
	root   map[string]any

	vars     varValues
	visiting map[string]bool // variables being evaluated, so that a cycle ends

	// tupleColumns holds the column order of collections that were made from arrays of arrays.
	tupleColumns map[string][]string

	title    string
	sections []string
	records  []map[string]any
	links    []string
	linkSeen map[string]bool

	// Row counts for the pagination: the rows shown, the rows there were before any limit, and the last row shown.
	shownRows  int
	sourceRows int
	lastRow    map[string]any
}

// varValues holds evaluated variables. composed marks values that are Markdown already, and plainText those with
// characters that may mean something in Markdown.
type varValues struct {
	text      map[string]string
	composed  map[string]bool
	plainText map[string]bool
}

func newPage(spec *Spec, input Input, opts ExecuteOptions, source *stage1Result) *page {
	return &page{
		spec:   spec,
		input:  input,
		opts:   opts,
		source: source,
		root:   source.rootObj,
		vars: varValues{
			text:      make(map[string]string, len(spec.Vars)),
			composed:  make(map[string]bool, len(spec.Vars)),
			plainText: make(map[string]bool, len(spec.Vars)),
		},
		visiting: make(map[string]bool),
		linkSeen: make(map[string]bool),
	}
}

// lookup returns the value of a variable, or else of a top-level field of the data or a URL parameter.
func (p *page) lookup(name string) string {
	if text, done := p.vars.text[name]; done {
		return text
	}
	if spec, isVar := p.spec.Vars[name]; isVar {
		if p.visiting[name] {
			return ""
		}
		p.visiting[name] = true
		text, composed, plainText := evalStage2Var(
			name, spec, p.root, true, p.source, p.objectKeys,
			p.lookup, p.isComposed, p.isPlainText, p.input.URL, p.opts,
		)
		delete(p.visiting, name)
		p.vars.text[name] = text
		if composed {
			p.vars.composed[name] = true
		}
		if plainText {
			p.vars.plainText[name] = true
		}
		return text
	}
	if text := ScalarToString(p.root[name]); text != "" {
		return text
	}
	return p.input.Params[name]
}

func (p *page) isComposed(name string) bool  { return p.vars.composed[name] }
func (p *page) isPlainText(name string) bool { return p.vars.plainText[name] }

func (p *page) allSet(names []string) bool {
	for _, name := range names {
		if strings.TrimSpace(p.lookup(name)) == "" {
			return false
		}
	}
	return true
}

func (p *page) anySet(names []string) bool {
	for _, name := range names {
		if strings.TrimSpace(p.lookup(name)) != "" {
			return true
		}
	}
	return false
}

// holds reports whether whenVar has a value and unlessVar has none. An empty name sets no condition.
func (p *page) holds(whenVar, unlessVar string) bool {
	return (whenVar == "" || p.lookup(whenVar) != "") && (unlessVar == "" || p.lookup(unlessVar) == "")
}

func (p *page) isMarkdown(itemVars map[string]VarSpec, name string) bool {
	return checkVarMarkdownFormatted(p.spec.Vars, itemVars, name, 0)
}

// cleanHeading makes text from the page safe in a Markdown heading or label.
func (p *page) cleanHeading(text string) string {
	return escapeMarkdownBrackets(sanitizeMetaField(text, p.opts.Sanitizer))
}

// evalCollections adds the rows of each named collection to the data, where sections and variables find them.
func (p *page) evalCollections() {
	if len(p.spec.Collections) == 0 {
		return
	}
	for _, name := range collectionEvalOrder(p.spec.Collections) {
		rows, columns := runCollectionPipelineWithTuple(p.root, p.spec.Collections[name], p.input.Params, p.lookup, p.opts.Sanitizer)
		if len(columns) > 0 {
			if p.tupleColumns == nil {
				p.tupleColumns = make(map[string][]string)
			}
			p.tupleColumns[name] = columns
		}
		items := make([]any, len(rows))
		for i, row := range rows {
			items[i] = row
		}
		p.root[name] = items
	}
}

// objectKeys returns the keys of the object at path, in document order when that is still known.
func (p *page) objectKeys(path string) []string {
	src := p.source
	if src.htmlCtx != nil {
		if keys, ok := src.htmlCtx.orderedObjKeys[path]; ok {
			return keys
		}
	}
	if keys, ok := src.fragOrderedKeys[path]; ok {
		return keys
	}
	obj, isObject := GetByDotPath(p.root, path).(map[string]any)
	if keys := presentKeys(src.delimitedColOrder, obj); len(keys) > 0 && len(keys) == len(obj) {
		return keys
	}
	if keys := p.rawObjectKeys(path); len(keys) > 0 {
		return keys
	}
	if !isObject {
		return nil
	}
	return sortedMapKeys(obj)
}

func presentKeys(order []string, obj map[string]any) []string {
	if len(order) == 0 || len(obj) == 0 {
		return nil
	}
	keys := make([]string, 0, len(obj))
	for _, key := range order {
		if _, ok := obj[key]; ok {
			keys = append(keys, key)
		}
	}
	return keys
}

// rawObjectKeys reads the key order from the JSON text. That needs the object's path from the start of the text, which is
// not known when the data was found by a search or wrapped.
func (p *page) rawObjectKeys(path string) []string {
	src, json, hydration := p.source, p.spec.Source.JSON, p.spec.Source.Hydration
	if len(src.rawJSONBytes) == 0 || src.usedFindIn || (json != nil && json.WrapRootArrayAs != "") {
		return nil
	}
	var segments []string
	if src.unwrappedArr {
		segments = append(segments, "0")
	}
	if json != nil && json.RootPath != "" {
		segments = append(segments, strings.Split(json.RootPath, ".")...)
	}
	if hydration != nil && hydration.RootPath != "" {
		segments = append(segments, strings.Split(hydration.RootPath, ".")...)
	}
	if path != "" {
		segments = append(segments, strings.Split(path, ".")...)
	}
	return extractOrderedObjectKeysFromRaw(src.rawJSONBytes, segments)
}

// addLink adds a link to the document, if it is a plain https URL that is not there yet.
func (p *page) addLink(link string) {
	link = strings.TrimSpace(link)
	if strings.HasPrefix(link, "https://") && !strings.ContainsAny(link, " \t\r\n<>") && !p.linkSeen[link] && len(p.links) < MaxEmittedLinks {
		p.linkSeen[link] = true
		p.links = append(p.links, link)
	}
}

// addVarLinks adds the link in a variable, or each of them when the variable joins a list.
func (p *page) addVarLinks(specs map[string]VarSpec, name, value string) {
	if spec, isVar := specs[name]; isVar && spec.Join != "" && (spec.Each != nil || varHasFanOutPath(spec)) {
		for _, link := range strings.Split(value, spec.Join) {
			p.addLink(link)
		}
		return
	}
	p.addLink(value)
}

// render builds the document. It returns false when the page lacks what the spec requires, or has nothing to show.
func (p *page) render() (*Document, bool) {
	emit := &p.spec.Emit
	p.title = sanitizeMetaField(p.expandTitle(), p.opts.Sanitizer)
	if p.title == "" && !emit.AllowEmptyTitle {
		return nil, false
	}
	if emit.CodeByPath != nil {
		return p.codeDocument(emit.CodeByPath)
	}
	if !p.renderSections() {
		return nil, false
	}
	if len(p.records) == 0 && (len(emit.RecordFields) > 0 || len(emit.RecordTypes) > 0) {
		if rec := buildRecordWithOpts(emit.RecordFields, emit.RecordTypes, emit.KeepEmptyRecordFields, p.lookup, p.root, p.input.URL, p.opts); rec != nil {
			p.records = append(p.records, rec)
		}
	}
	doc := &Document{Records: p.records, ReplaceLinks: emit.ReplaceLinks}
	p.setCounts(doc)
	heading := p.finishTitle()

	parts, ok := p.renderParts(heading)
	if !ok {
		return nil, false
	}
	var blocks []string
	if emit.BlockOrder == "dom" {
		blocks = parts.inDOMOrder(p.sections, p.unreadMarkdown())
		if len(blocks) == 0 || (len(blocks) == 1 && blocks[0] != "" && blocks[0] == parts.heading) {
			return nil, false
		}
	} else {
		blocks = parts.inDefaultOrder(p.sections)
	}
	p.collectLinks()

	doc.Title = p.title
	doc.Markdown = strings.Join(blocks, "\n\n")
	doc.Links = p.links
	doc.Description = p.varOrTemplate(emit.DescriptionVar, emit.DescriptionTemplate)
	doc.Author = p.varOrTemplate(emit.AuthorVar, emit.AuthorTemplate)
	doc.PublishedTime = p.varOrTemplate(emit.PublishedTimeVar, "")
	return doc, true
}

func (p *page) varOrTemplate(name, tmpl string) string {
	if tmpl != "" {
		return expandPlainTemplate(tmpl, p.lookup)
	}
	if name != "" {
		return p.lookup(name)
	}
	return ""
}

func (p *page) expandTitle() string {
	emit := &p.spec.Emit
	if emit.TitleWhenVar != "" {
		if p.lookup(emit.TitleWhenVar) == "" {
			return expandPlainTemplate(emit.TitleFallbackTemplate, p.lookupKeepingCounts)
		}
		return expandPlainTemplate(emit.TitleTemplate, p.lookupKeepingCounts)
	}
	title := expandPlainTemplate(emit.TitleTemplate, p.lookupKeepingCounts)
	if strings.TrimSpace(title) == "" && emit.TitleFallbackTemplate != "" {
		title = expandPlainTemplate(emit.TitleFallbackTemplate, p.lookupKeepingCounts)
	}
	return title
}

// lookupKeepingCounts leaves {_returned} and {_total} in a title as they are: they are known once the sections are
// rendered, and fillCounts puts them in.
func (p *page) lookupKeepingCounts(name string) string {
	if name == "_returned" || name == "_total" {
		if _, isVar := p.spec.Vars[name]; !isVar {
			return "{" + name + "}"
		}
	}
	return p.lookup(name)
}

func (p *page) fillCounts(text string) string {
	text = strings.ReplaceAll(text, "{_returned}", p.vars.text["_returned"])
	return strings.ReplaceAll(text, "{_total}", p.vars.text["_total"])
}

// finishTitle puts the row counts in the title and returns the text for the page's H1.
func (p *page) finishTitle() string {
	if strings.Contains(p.title, "{_returned}") || strings.Contains(p.title, "{_total}") {
		p.title = sanitizeMetaField(p.fillCounts(p.title), p.opts.Sanitizer)
	}
	if tmpl := p.spec.Emit.HeadingTemplate; tmpl != "" {
		heading := p.fillCounts(expandPlainTemplate(tmpl, p.lookupKeepingCounts))
		if heading = sanitizeMetaField(heading, p.opts.Sanitizer); heading != "" {
			return heading
		}
	}
	return p.title
}

// codeDocument renders a page that is one source file, fenced in the language of its file name.
func (p *page) codeDocument(rule *CodeByPathSpec) (*Document, bool) {
	source := p.lookup(rule.SourceVar)
	if strings.TrimSpace(source) == "" {
		return nil, false
	}
	lang, isMarkdown := detectFenceLang(p.input.Params[rule.PathParam])
	md := strings.TrimSpace(source)
	if !isMarkdown || !rule.RawIfMarkdown {
		md = "# " + escapeMarkdownBrackets(p.title) + "\n\n" + safeCodeFence(source, lang)
	}
	return &Document{Title: p.title, Markdown: md}, true
}

// setCounts sets the document's pagination, and the variables _returned, _total and _nextCursor for the templates.
func (p *page) setCounts(doc *Document) {
	vars := p.vars.text
	if p.spec.Emit.Pagination == nil {
		returned := p.shownRows
		if returned == 0 {
			returned = len(p.records)
		}
		vars["_returned"] = strconv.Itoa(returned)
		if p.sourceRows > 0 {
			vars["_total"] = strconv.Itoa(p.sourceRows)
		}
		return
	}
	applyPaginationMeta(doc, p.spec.Emit.Pagination, p.root, p.shownRows, p.sourceRows, p.lastRow, p.lookup)
	if doc.Returned != nil {
		vars["_returned"] = strconv.Itoa(*doc.Returned)
	} else if doc.Pagination != nil {
		vars["_returned"] = strconv.Itoa(doc.Pagination.Returned)
	}
	if doc.Total != nil {
		vars["_total"] = strconv.Itoa(*doc.Total)
	}
	if doc.NextCursor != "" {
		vars["_nextCursor"] = doc.NextCursor
	}
}

// pageParts are the blocks above and around the sections. Blocks that the page does not have are empty.
type pageParts struct {
	heading, meta, metaItalic, blockquote, intro, bullets, body, footer string

	tables []string
}

// renderParts returns false when the spec requires bullets or certain variables and the page has neither.
func (p *page) renderParts(heading string) (*pageParts, bool) {
	emit := &p.spec.Emit
	bullets := append(p.labelled(emit.Bullets, "- "), p.objectLinkBullets()...)
	if guard := p.spec.Guard; guard != nil && len(guard.RequireBulletsOrVars) > 0 && len(bullets) == 0 && !p.anySet(guard.RequireBulletsOrVars) {
		return nil, false
	}
	bulletSep := "\n"
	if emit.BulletsAsBlocks {
		bulletSep = "\n\n"
	}
	parts := &pageParts{
		meta:    strings.Join(p.labelled(emit.MetaLine, ""), " · "),
		bullets: strings.Join(bullets, bulletSep),
		intro:   p.introText(),
		body:    p.bodyText(),
	}
	if heading != "" {
		parts.heading = "# " + escapeUnescapedMarkdownBrackets(heading)
	}
	if parts.meta != "" && emit.MetaLineItalic {
		parts.meta = "*" + parts.meta + "*"
	}
	if emit.BlockquoteTemplate != "" && p.holds(emit.BlockquoteWhenVar, "") {
		parts.blockquote = p.expandInline(emit.BlockquoteTemplate)
	}
	if emit.MetaItalicTemplate != "" && p.holds(emit.MetaItalicWhenVar, "") {
		if meta := p.expandInline(emit.MetaItalicTemplate); meta != "" {
			parts.metaItalic = "*" + strings.ReplaceAll(meta, "*", `\*`) + "*"
		}
	}
	if emit.FooterItalicTemplate != "" && p.holds(emit.FooterItalicWhenVar, "") {
		if footer := p.expandInline(emit.FooterItalicTemplate); footer != "" {
			parts.footer = "*" + footerItalicReplacer.Replace(footer) + "*"
		}
	}
	for _, table := range emit.KVTables {
		if block := renderKVTableBlock(table, p.root, p.objectKeys, p.lookup, p.opts.Sanitizer); block != "" {
			parts.tables = append(parts.tables, block)
		}
	}
	return parts, true
}

func (p *page) expandInline(tmpl string) string {
	if p.spec.Emit.TemplateMode == "dom_bullet" {
		return expandDomBulletTemplate(tmpl, p.lookup)
	}
	return strings.TrimSpace(expandSafeMarkdownTemplate(tmpl, p.lookup, p.isComposed))
}

// labelled renders `**Label**: value` lines that start with prefix, without those that have no value.
func (p *page) labelled(specs []BulletSpec, prefix string) []string {
	var lines []string
	for _, spec := range specs {
		if !p.holds(spec.WhenVar, spec.UnlessVar) {
			continue
		}
		value := p.expandInline(spec.Template)
		if value == "" {
			continue
		}
		switch {
		case spec.Label == "":
		case spec.ColonInsideBold:
			value = "**" + spec.Label + ":** " + value
		default:
			value = "**" + spec.Label + "**: " + value
		}
		lines = append(lines, prefix+value)
	}
	return lines
}

// objectLinkBullets lists an object of label/URL pairs, such as a package's project links.
func (p *page) objectLinkBullets() []string {
	const maxObjectLinks = 50
	path := p.spec.Emit.ObjectLinksPath
	if path == "" {
		return nil
	}
	links, isObject := GetByDotPath(p.root, path).(map[string]any)
	if !isObject {
		return nil
	}
	labels := p.objectKeys(path)
	var bullets []string
	for _, label := range labels[:min(len(labels), maxObjectLinks)] {
		href, isString := links[label].(string)
		if href = strings.TrimSpace(href); isString && isSafePublicHTTPSURL(href, p.opts.Sanitizer) {
			bullets = append(bullets, fmt.Sprintf("- **%s**: %s", p.cleanHeading(label), sanitizeLinkURLVal(href)))
		}
	}
	return bullets
}

func (p *page) introText() string {
	name := p.spec.Emit.IntroVar
	if name == "" {
		return ""
	}
	text := strings.TrimSpace(p.lookup(name))
	if text != "" && !p.isComposed(name) && !p.isMarkdown(nil, name) {
		text = escapeMarkdownBlock(text)
	}
	return text
}

func (p *page) bodyText() string {
	name := p.spec.Emit.BodyVar
	if name == "" {
		return ""
	}
	text := strings.TrimSpace(p.lookup(name))
	if text != "" && !p.isComposed(name) && p.isPlainText(name) {
		text = escapePlainTextPreservingNewlines(text)
	} else if text != "" {
		text = convertMarkdownBodyHTML(normalizeBlankLineBeforeFences(text), p.opts.Sanitizer)
	}
	if text != "" && !strings.HasPrefix(text, "#") {
		text = underHeading(p.spec.Emit.BodyFallbackHeading, text)
	}
	return text
}

// underHeading puts an H2 above body, or returns body alone when there is no heading.
func underHeading(heading, body string) string {
	if heading == "" {
		return body
	}
	return "## " + heading + "\n\n" + body
}

func (parts *pageParts) inDefaultOrder(sections []string) []string {
	heading := parts.heading
	onlyBody := parts.meta == "" && parts.blockquote == "" && parts.intro == "" && parts.bullets == "" && len(parts.tables) == 0 && len(sections) == 0
	if onlyBody && strings.HasPrefix(parts.body, "# ") {
		heading = "" // a body alone keeps its own H1
	}
	blocks := appendSet(nil, heading, parts.meta, parts.metaItalic, parts.blockquote, parts.intro, parts.bullets)
	blocks = append(blocks, parts.tables...)
	blocks = appendSet(blocks, parts.body, parts.footer)
	return append(blocks, sections...)
}

// inDOMOrder is the order for pages read from HTML. rest is page text that the spec did not read.
func (parts *pageParts) inDOMOrder(sections []string, rest string) []string {
	heading := parts.heading
	if parts.blockquote != "" && strings.HasPrefix(parts.body, "# ") {
		heading = "" // under a blockquote, a body with its own H1 keeps that one
	}
	blocks := appendSet(nil, heading, parts.blockquote, parts.meta, parts.metaItalic, parts.intro, parts.bullets)
	blocks = append(blocks, parts.tables...)
	blocks = appendSet(blocks, parts.body)
	blocks = append(blocks, sections...)
	return appendSet(blocks, parts.footer, rest)
}

// appendSet appends the blocks that are not empty.
func appendSet(blocks []string, more ...string) []string {
	for _, block := range more {
		if block != "" {
			blocks = append(blocks, block)
		}
	}
	return blocks
}

// unreadMarkdown returns the page's general Markdown when it is so much longer than the spec's own text that the spec
// must have missed part of the page.
func (p *page) unreadMarkdown() string {
	rule := p.spec.Emit.AppendCurrentMdDelta
	if rule == nil || p.source.htmlCtx == nil {
		return ""
	}
	md := p.source.htmlCtx.getMD()
	if md == "" {
		return ""
	}
	known := 0
	if rule.BaseVar != "" {
		known = len(p.lookup(rule.BaseVar))
	}
	if len(md) <= known+rule.MinExtraChars {
		return ""
	}
	return strings.TrimSpace(stripLeadingMarkdownH1(md))
}

// collectLinks adds the links of the page's own variables, after those that the sections added.
func (p *page) collectLinks() {
	emit := &p.spec.Emit
	if emit.PreserveBodyLinksFromVar != "" && p.source.htmlCtx != nil {
		for _, link := range p.source.htmlCtx.bodyLinksByVar[emit.PreserveBodyLinksFromVar] {
			p.addLink(link)
		}
	}
	for _, link := range p.source.varLinks {
		p.addLink(link)
	}
	for _, name := range emit.LinksVars {
		p.addVarLinks(p.spec.Vars, name, p.lookup(name))
	}
	for _, tmpl := range emit.LinkTemplates {
		p.addLink(expandPlainTemplate(tmpl, p.lookup))
	}
}
