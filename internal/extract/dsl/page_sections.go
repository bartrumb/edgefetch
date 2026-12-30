package dsl

import (
	"cmp"
	"strconv"
	"strings"
)

// renderSections renders the spec's sections. It returns false when a section that must have rows has none.
func (p *page) renderSections() bool {
	for i := range p.spec.Emit.Sections {
		sec := &p.spec.Emit.Sections[i]
		if !p.holds(sec.WhenVar, sec.UnlessVar) {
			continue
		}
		switch {
		case sec.TextVar != "":
			if text := p.sectionText(sec.TextVar); text != "" {
				p.addSection(p.sectionHeading(sec, nil), text)
			}
		case sec.KVTable != nil:
			table := *sec.KVTable
			if table.Heading == "" {
				table.Heading = p.sectionHeading(sec, nil)
			}
			if block := renderKVTableBlock(table, p.root, p.objectKeys, p.lookup, p.opts.Sanitizer); block != "" {
				p.addSection("", block)
			}
		case sec.TreeComments != nil:
			p.renderComments(sec)
		default:
			shownBefore := p.shownRows
			if !p.renderRows(sec) {
				return false
			}
			if len(sec.EmptyRecordFields) > 0 && p.shownRows == shownBefore {
				if rec := expandEmptyRecordFields(sec.EmptyRecordFields, sec.KeepEmptyRecordFields, p.lookup); rec != nil {
					p.records = append(p.records, rec)
				}
			}
		}
	}
	return true
}

func (p *page) addSection(heading, body string) {
	p.sections = append(p.sections, underHeading(heading, body))
}

// sectionHeading renders the heading of a section. counts holds placeholders that only this section has, such as {count}.
func (p *page) sectionHeading(sec *SectionSpec, counts map[string]string) string {
	tmpl := sec.HeadingTemplate
	if tmpl == "" {
		tmpl = sec.Heading
	}
	if tmpl == "" {
		return ""
	}
	return p.cleanHeading(expandPlainTemplate(tmpl, func(name string) string {
		if v, ok := counts[name]; ok {
			return v
		}
		return p.lookup(name)
	}))
}

func (p *page) sectionText(name string) string {
	text := strings.TrimSpace(p.lookup(name))
	switch {
	case text == "":
		return ""
	case p.isComposed(name) || p.isMarkdown(nil, name):
		return normalizeBlankLineBeforeFences(text)
	case p.isPlainText(name):
		return escapePlainTextPreservingNewlines(text)
	}
	return escapeMarkdownBlock(text)
}

func (p *page) renderComments(sec *SectionSpec) {
	tree := sec.TreeComments
	threads, _ := GetByDotPath(p.root, tree.ChildrenPath).([]any)
	maxDepth := tree.MaxDepth
	if maxDepth <= 0 {
		maxDepth = 2
	}
	maxItems := tree.MaxItems
	if maxItems <= 0 || maxItems > 200 {
		maxItems = 60
	}
	lines := p.appendComments(nil, tree, threads, 0, maxDepth, maxItems)
	if len(lines) > 0 {
		heading := p.sectionHeading(sec, map[string]string{"topCount": strconv.Itoa(len(threads))})
		p.addSection(heading, strings.Join(lines, "\n"))
	}
}

// appendComments appends the comments and, indented below each, the replies to it.
func (p *page) appendComments(lines []string, tree *TreeCommentsSpec, comments []any, depth, maxDepth, maxItems int) []string {
	const maxIndent = 4
	for _, node := range comments {
		if len(lines) >= maxItems {
			break
		}
		comment, isObject := node.(map[string]any)
		if !isObject {
			continue
		}
		html := ScalarToString(GetByDotPath(comment, tree.HTMLTextPath))
		if strings.TrimSpace(html) == "" {
			continue
		}
		if text := escapeMarkdownBlock(sanitizeMetaField(stripTagsInlineLinear(html), p.opts.Sanitizer)); text != "" {
			author := p.cleanHeading(ScalarToString(GetByDotPath(comment, tree.AuthorPath)))
			if author == "" {
				author = "user"
			}
			lines = append(lines, strings.Repeat("  ", min(depth, maxIndent))+"- **"+author+"**: "+text)
		}
		if depth < maxDepth {
			replies, _ := GetByDotPath(comment, tree.ChildrenPath).([]any)
			lines = p.appendComments(lines, tree, replies, depth+1, maxDepth, maxItems)
		}
	}
	return lines
}

// rowSection is a section that renders rows of data, in one of several layouts.
type rowSection struct {
	page *page
	spec *SectionSpec

	all        []map[string]any // the rows after filters and sorting
	rows       []map[string]any // those to evaluate
	header     map[string]any   // the row with the column labels, for a table that takes them from its data
	sourceRows int              // how many rows the data has, more than all when some were dropped as unusable
	limit      int              // how many rows to show
	varNames   []string         // the item variables, sorted

	kept     int // rows that passed requireItemVar, when the limit counts only those
	numbered int // the last value of rowNumberVar
	recorded int // records made
}

// renderRows renders the rows of a section. It returns false when the section must have rows and has none.
func (p *page) renderRows(sec *SectionSpec) bool {
	s := &rowSection{page: p, spec: sec, varNames: sortedMapKeys(sec.ItemVars)}
	if !s.load() {
		return !sec.FailIfEmptyRows
	}
	s.arrange()
	if !s.onlyRecords() {
		p.sourceRows += s.sourceRows
	}
	if len(s.all) < sec.MinItems {
		return true
	}
	if strings.Contains(p.title, "{dedupCount}") {
		p.title = sanitizeMetaField(strings.ReplaceAll(p.title, "{dedupCount}", strconv.Itoa(len(s.all))), p.opts.Sanitizer)
	}
	if len(s.all) == 0 {
		if sec.EmptyText != "" {
			p.addSection(s.heading(), sec.EmptyText)
			return true
		}
		return !sec.FailIfEmptyRows
	}
	if !s.applyLimit() {
		return true
	}
	switch {
	case sec.AutoColumns != nil:
		return s.renderAutoTable()
	case sec.GroupBy != nil:
		s.renderGroups()
	case len(sec.Columns) > 0:
		return s.renderTable()
	case sec.SubsectionsArrayPath != "":
		s.renderSubsections()
	case sec.ItemBlockTemplate != "":
		return s.renderBlocks()
	case sec.ItemTemplate != "":
		return s.renderList()
	case s.onlyRecords():
		s.collectRecords()
	}
	return true
}

// onlyRecords reports whether the section adds records to the document without showing its rows.
func (s *rowSection) onlyRecords() bool {
	sec := s.spec
	return len(sec.Columns) == 0 && sec.AutoColumns == nil && sec.SubsectionsArrayPath == "" &&
		sec.ItemBlockTemplate == "" && sec.ItemTemplate == "" && s.makesRecords()
}

func (s *rowSection) makesRecords() bool {
	return len(s.spec.RecordFields) > 0 || len(s.spec.RecordTypes) > 0
}

// load reads the section's rows from the data. It returns false when the data has no such list.
func (s *rowSection) load() bool {
	p, sec := s.page, s.spec
	switch {
	case sec.ParallelArrays != nil:
		s.all = zipParallelArrays(p.root, sec.ParallelArrays, p.input.Params, MaxCollectionItems)
		s.sourceRows = len(s.all)
		return true
	case sec.ObjectEntries != nil:
		s.all, s.sourceRows = extractObjectEntries(p.root, sec.ObjectEntries)
		return s.sourceRows > 0
	case sec.SingleObjectPath != "":
		obj, _ := GetByDotPath(p.root, sec.SingleObjectPath).(map[string]any)
		s.all, s.sourceRows = []map[string]any{obj}, 1
		return len(obj) > 0
	}
	path := cmp.Or(sec.ArrayPath, sec.ListArrayPath, sec.SubsectionsArrayPath)
	if path == "" {
		return false
	}
	items, isArray := GetByDotPath(p.root, path).([]any)
	s.sourceRows = len(items)
	items = items[:min(len(items), MaxCollectionItems)]
	s.all = make([]map[string]any, 0, len(items))
	for _, item := range items {
		if obj, isObject := item.(map[string]any); isObject {
			s.all = append(s.all, obj)
		}
	}
	return isArray
}

// arrange filters and sorts the rows.
func (s *rowSection) arrange() {
	p, sec := s.page, s.spec
	if sec.Filter != nil {
		s.all = ApplyFilter(s.all, sec.Filter, p.input.Params, p.lookup)
		s.sourceRows = len(s.all)
	}
	if sec.DedupeBy != nil {
		s.all = ApplyDedupeBy(s.all, sec.DedupeBy)
		s.sourceRows = len(s.all)
	}
	if len(sec.Sort) > 0 {
		s.all = ApplySortWithOptions(s.all, sec.Sort, p.lookup, p.opts.Sanitizer)
	}
	if sec.Reverse {
		s.all = ApplyReverse(s.all)
	}
	if sec.AutoColumns != nil && sec.AutoColumns.From == AutoColumnsFromHeaderRow && len(s.all) > 0 {
		s.header, s.all = s.all[0], s.all[1:]
		s.sourceRows--
	}
	s.sourceRows = max(s.sourceRows, len(s.all))
}

// applyLimit sets how many rows to show and which rows to evaluate for that. It returns false when limitVar asks for none.
func (s *rowSection) applyLimit() bool {
	const maxRows = 500
	sec := s.spec
	s.limit = sec.Limit
	if sec.LimitVar != "" {
		s.limit = parseSectionLimitVar(s.page.lookup(sec.LimitVar))
		if s.limit <= 0 && !sec.LimitAfterRequire {
			return false
		}
	} else if s.limit <= 0 || s.limit > maxRows {
		s.limit = maxRows
	}
	evaluate := s.limit
	if sec.LimitAfterRequire {
		evaluate = len(s.all)
	} else if len(sec.Columns) > 0 && sec.GroupBy == nil {
		evaluate = max(evaluate, sec.RecordLimit) // a table can have more records than rows
	}
	s.rows = s.all[:min(evaluate, len(s.all))]
	return true
}

// emptyAllowed reports whether the section may have no rows to show.
func (s *rowSection) emptyAllowed() bool {
	return !s.spec.FailIfEmptyRows || s.limit == 0
}

// heading renders the section's heading with the number of its rows.
func (s *rowSection) heading() string {
	return s.page.sectionHeading(s.spec, map[string]string{"count": strconv.Itoa(len(s.all))})
}

// tableHeading is heading for a table, which can also say how many rows it shows.
func (s *rowSection) tableHeading(shown int) string {
	return s.page.sectionHeading(s.spec, map[string]string{
		"count":      strconv.Itoa(len(s.all)),
		"shownCount": strconv.Itoa(shown),
	})
}

// row is one row of a section, with the section's item variables.
type row struct {
	section  *rowSection
	item     map[string]any
	text     map[string]string
	composed map[string]bool
	visiting map[string]bool // variables being evaluated, so that a cycle ends
	ready    bool            // every item variable is evaluated

	// The methods of the same names as values, made once because every variable is given them.
	lookupFunc     func(string) string
	isComposedFunc func(string) bool
}

// evalRow evaluates the item variables of the row at position i. It returns nil when the row lacks the required one.
func (s *rowSection) evalRow(item map[string]any, i int) *row {
	r := &row{section: s, item: item, text: make(map[string]string, len(s.varNames)+1)}
	r.text["index1"] = strconv.Itoa(i + 1)
	if len(s.varNames) > 0 {
		r.visiting = make(map[string]bool, len(s.varNames))
		r.lookupFunc, r.isComposedFunc = r.lookup, r.isComposed
		for _, name := range s.varNames {
			r.lookup(name)
		}
	}
	r.ready = true
	if required := s.spec.RequireItemVar; required != "" && strings.TrimSpace(r.lookup(required)) == "" {
		return nil
	}
	return r
}

// lookup returns the value of an item variable, or else of a field of the row or a page variable. Item variables do not
// see the fields: they read those by path.
func (r *row) lookup(name string) string {
	if text, done := r.text[name]; done {
		return text
	}
	p := r.section.page
	if r.ready {
		if field, ok := r.item[name]; ok {
			return ScalarToString(field)
		}
		return p.lookup(name)
	}
	spec, isItemVar := r.section.spec.ItemVars[name]
	if !isItemVar {
		return p.lookup(name)
	}
	if r.visiting[name] {
		return ""
	}
	r.visiting[name] = true
	text, composed, _ := evalStage2Var(name, spec, r.item, false, p.source, nil, r.lookupFunc, r.isComposedFunc, nil, p.input.URL, p.opts)
	delete(r.visiting, name)
	r.text[name] = text
	if composed {
		if r.composed == nil {
			r.composed = make(map[string]bool, len(r.section.varNames))
		}
		r.composed[name] = true
	}
	return text
}

func (r *row) isComposed(name string) bool {
	if _, inRow := r.text[name]; inRow {
		return r.composed[name]
	}
	return r.section.page.isComposed(name)
}

// withinLimit counts a row when the limit counts only the rows that passed requireItemVar.
func (s *rowSection) withinLimit() bool {
	if !s.spec.LimitAfterRequire {
		return true
	}
	s.kept++
	return s.kept <= s.limit
}

// number sets the row's rowNumberVar.
func (s *rowSection) number(r *row) {
	if name := s.spec.RowNumberVar; name != "" {
		s.numbered++
		r.text[name] = strconv.Itoa(s.numbered)
	}
}

func (s *rowSection) addLinks(r *row) {
	for _, name := range s.spec.CollectLinkVars {
		s.page.addVarLinks(s.spec.ItemVars, name, r.lookup(name))
	}
}

func (s *rowSection) addRecord(r *row) {
	if !s.makesRecords() {
		return
	}
	if rec := s.buildRecord(r); rec != nil {
		s.page.records = append(s.page.records, rec)
		s.recorded++
	}
}

func (s *rowSection) buildRecord(r *row) map[string]any {
	sec, p := s.spec, s.page
	return buildRecordWithOpts(sec.RecordFields, sec.RecordTypes, sec.KeepEmptyRecordFields, r.lookup, r.item, p.input.URL, p.opts)
}

// recordsLeft reports whether recordLimit, which only tables have, allows another record.
func (s *rowSection) recordsLeft() bool {
	return s.spec.RecordLimit <= 0 || s.recorded < s.spec.RecordLimit
}

func (s *rowSection) countShown(item map[string]any) {
	s.page.shownRows++
	s.page.lastRow = item
}

// countKeptAsSource makes the section's share of the total the rows that passed requireItemVar, when the limit counts
// only those.
func (s *rowSection) countKeptAsSource() {
	if s.spec.LimitAfterRequire {
		s.page.sourceRows += s.kept - s.sourceRows
	}
}
