package dsl

import (
	"strconv"
	"strings"
)

func (s *rowSection) renderTable() bool {
	cells := s.tableCells(s.rows)
	s.countKeptAsSource()
	if len(cells) == 0 {
		return s.emptyAllowed()
	}
	s.page.addSection(s.tableHeading(len(cells)), s.formatTable(cells))
	return true
}

// tableCells evaluates rows and returns the cells of those to show.
func (s *rowSection) tableCells(items []map[string]any) [][]string {
	cells := make([][]string, 0, len(items))
	for i, item := range items {
		r := s.evalRow(item, i)
		if r == nil || !s.withinLimit() {
			continue
		}
		s.number(r)
		if s.recordsLeft() {
			s.addRecord(r)
		}
		if s.spec.GroupBy == nil && len(cells) >= s.limit {
			continue // this row is here for its record only
		}
		s.addLinks(r)
		line := make([]string, len(s.spec.Columns))
		for j, col := range s.spec.Columns {
			line[j] = renderTableColumnCell(item, col, r.lookup, r.isComposed, s.page.opts.Sanitizer)
		}
		cells = append(cells, line)
		s.countShown(item)
	}
	return cells
}

func (s *rowSection) formatTable(cells [][]string) string {
	headers := make([]string, len(s.spec.Columns))
	emptyValues := make([]*string, len(s.spec.Columns))
	for i, col := range s.spec.Columns {
		headers[i], emptyValues[i] = col.Header, col.EmptyValue
	}
	return formatGFMTableSep(headers, cells, emptyValues, s.spec.TableSeparator)
}

// renderAutoTable renders a table whose columns come from the data.
func (s *rowSection) renderAutoTable() bool {
	auto := s.spec.AutoColumns
	columns := s.autoColumns()
	items, maxRows := s.rows, len(s.rows)
	if auto.SkipEmptyRows {
		items = s.all // an empty row does not count towards the limit
		if !s.spec.LimitAfterRequire {
			maxRows = min(s.limit, len(s.all))
		}
	}
	var cells [][]string
	if len(columns.keys) > 0 {
		for i, item := range items {
			if len(cells) >= maxRows {
				break
			}
			line, hasText := columns.cells(auto, item)
			if auto.SkipEmptyRows && !hasText {
				continue
			}
			r := s.evalRow(item, i)
			if r == nil {
				continue
			}
			s.addLinks(r)
			if s.recordsLeft() {
				s.addAutoRecord(r, columns)
			}
			cells = append(cells, line)
			s.countShown(item)
		}
	}
	if len(cells) == 0 {
		return !s.spec.FailIfEmptyRows
	}
	emptyValue := "-"
	if auto.EmptyValue != nil {
		emptyValue = *auto.EmptyValue
	}
	emptyValues := make([]*string, len(columns.headers))
	for i := range emptyValues {
		emptyValues[i] = &emptyValue
	}
	s.page.addSection(s.tableHeading(len(cells)), formatGFMTableSep(columns.headers, cells, emptyValues, s.spec.TableSeparator))
	return true
}

func (s *rowSection) autoColumns() autoColumnsTable {
	p, auto := s.page, s.spec.AutoColumns
	if auto.From == AutoColumnsFromHeaderRow {
		return resolveAutoColumnsHeaderRow(auto, s.header)
	}
	var documentKeys func(map[string]any) []string
	if auto.usesDocumentOrder() {
		documentKeys = func(item map[string]any) []string {
			return autoColumnsSourceKeyOrder(*s.spec, p.root, item, p.objectKeys)
		}
	}
	return resolveAutoColumnsWithTuple(auto, s.all, p.root, documentKeys, p.tupleColumns[s.spec.ArrayPath])
}

// addAutoRecord adds a record with the section's own fields and, if the spec asks for it, one for each column.
func (s *rowSection) addAutoRecord(r *row, columns autoColumnsTable) {
	auto := s.spec.AutoColumns
	if auto.Records == nil && !s.makesRecords() {
		return
	}
	rec := s.buildRecord(r)
	if auto.Records != nil {
		if rec == nil {
			rec = make(map[string]any, len(columns.keys))
		}
		columns.addRecordFields(auto, r.item, rec)
	}
	if len(rec) > 0 || (auto.Records != nil && auto.Records.KeepEmpty) {
		s.page.records = append(s.page.records, rec)
		s.recorded++
	}
}

// renderGroups renders a table or a list for each group of rows, under an H3.
func (s *rowSection) renderGroups() {
	if len(s.spec.Columns) == 0 && s.spec.ItemTemplate == "" {
		return
	}
	var blocks []string
	for _, group := range ApplyGroupBy(s.rows, s.spec.GroupBy) {
		body := ""
		if len(s.spec.Columns) > 0 {
			cells := s.tableCells(group.Items)
			if len(cells) == 0 {
				continue
			}
			body = s.formatTable(cells)
		} else {
			lines := s.groupLines(group.Items)
			if len(lines) == 0 {
				continue
			}
			body = strings.Join(lines, "\n")
		}
		heading := s.groupHeading(group)
		switch {
		case heading == "":
			blocks = append(blocks, body)
		case s.spec.GroupBy.CompactHeading:
			blocks = append(blocks, "### "+heading+"\n"+body)
		default:
			blocks = append(blocks, "### "+heading+"\n\n"+body)
		}
	}
	if len(blocks) > 0 {
		s.page.addSection(s.heading(), strings.Join(blocks, "\n\n"))
	}
}

func (s *rowSection) groupHeading(group GroupedItems) string {
	tmpl := s.spec.GroupBy.HeadingTemplate
	if tmpl == "" {
		tmpl = "{group} ({count})"
	}
	return s.page.cleanHeading(expandPlainTemplate(tmpl, func(name string) string {
		switch name {
		case "group":
			return group.Group
		case "count":
			return strconv.Itoa(len(group.Items))
		}
		return s.page.lookup(name)
	}))
}

// groupLines renders rows as list items. Markdown of several lines is indented to stay inside its item.
func (s *rowSection) groupLines(items []map[string]any) []string {
	required := s.spec.RequireItemVar
	isBlock := checkVarMarkdownFormatted(nil, s.spec.ItemVars, required, 0)
	var lines []string
	for i, item := range items {
		r := s.listRow(item, i)
		if r == nil {
			continue
		}
		if isBlock {
			marker := formatItemTemplateLine(s.spec.ListStyle, "", len(lines)+1, "")
			r.text[required] = indentMarkdownInListItem(r.lookup(required), strings.Repeat(" ", len(marker)))
		}
		lines = append(lines, formatItemTemplateLine(s.spec.ListStyle, "", len(lines)+1, s.expandItem(r, isBlock)))
		s.countShown(item)
	}
	return lines
}

func (s *rowSection) renderList() bool {
	required := s.spec.RequireItemVar
	isBlock := s.spec.IndentField != "" && checkVarMarkdownFormatted(nil, s.spec.ItemVars, required, 0)
	var lines []string
	for i, item := range s.rows {
		r := s.listRow(item, i)
		if r == nil {
			continue
		}
		indent := strings.Repeat("  ", s.listDepth(item))
		if isBlock {
			r.text[required] = indentMarkdownInListItem(r.lookup(required), indent+"  ")
		} else if required != "" {
			r.text[required] = collapseNewlinesWithIndent(r.lookup(required), indent+"  ")
		}
		lines = append(lines, formatItemTemplateLine(s.spec.ListStyle, indent, len(lines)+1, s.expandItem(r, isBlock)))
		s.countShown(item)
	}
	if len(lines) == 0 {
		return !s.spec.FailIfEmptyRows
	}
	heading, list := s.heading(), strings.Join(lines, "\n")
	if heading != "" && s.spec.ListStyle == "" {
		s.page.addSection("", "## "+heading+"\n"+list)
	} else {
		s.page.addSection(heading, list)
	}
	return true
}

// listRow evaluates a row of a list and collects its links and record.
func (s *rowSection) listRow(item map[string]any, i int) *row {
	r := s.evalRow(item, i)
	if r != nil {
		s.number(r)
		s.addLinks(r)
		s.addRecord(r)
	}
	return r
}

// expandItem fills the item template. keepRequired says that the required variable is Markdown, to be left as it is.
func (s *rowSection) expandItem(r *row, keepRequired bool) string {
	return expandSafeMarkdownTemplate(s.spec.ItemTemplate, r.lookup, func(name string) bool {
		return (keepRequired && name == s.spec.RequireItemVar) || r.isComposed(name)
	})
}

// listDepth returns how deep a list item is nested, from a field such as a table of contents level.
func (s *rowSection) listDepth(item map[string]any) int {
	if s.spec.IndentField == "" {
		return 0
	}
	level, isNumber := ValueToFloat(GetByDotPath(item, s.spec.IndentField))
	if !isNumber {
		return 0
	}
	deepest := s.spec.MaxIndent
	if deepest <= 0 {
		deepest = 6
	}
	return min(max(int(level)+s.spec.IndentOffset, 0), deepest)
}

// renderSubsections renders each row as a section of its own.
func (s *rowSection) renderSubsections() {
	sec := s.spec
	for i, item := range s.rows {
		r := s.evalRow(item, i)
		if r == nil {
			continue
		}
		tmpl := sec.SubsectionHeadingTemplate
		if sec.SubsectionAltWhenVar != "" && sec.SubsectionAltHeadingTemplate != "" && r.lookup(sec.SubsectionAltWhenVar) != "" {
			tmpl = sec.SubsectionAltHeadingTemplate
		}
		heading := s.page.cleanHeading(expandPlainTemplate(tmpl, r.lookup))
		if len(sec.SubsectionSubkeys) > 0 {
			if blocks := subkeyBlocks(item, heading, sec.SubsectionSubkeys); len(blocks) > 1 {
				s.page.addSection("", strings.Join(blocks, "\n\n"))
			}
		} else if sec.SubsectionBodyVar != "" {
			body := strings.TrimSpace(r.lookup(sec.SubsectionBodyVar))
			if body == "" {
				continue
			}
			if !s.page.isMarkdown(sec.ItemVars, sec.SubsectionBodyVar) {
				body = escapeMarkdownBrackets(body)
			} else {
				body = normalizeBlankLineBeforeFences(body)
			}
			s.page.addSection(heading, body)
		}
	}
}

// subkeyBlocks puts the text of each listed field under an H3 with the field's name.
func subkeyBlocks(item map[string]any, heading string, keys []string) []string {
	const maxText = 1200
	var blocks []string
	if heading != "" {
		blocks = append(blocks, "## "+heading)
	}
	for _, key := range keys {
		text := ""
		switch v := item[key].(type) {
		case []any:
			if len(v) > 0 {
				text = ScalarToString(v[0])
			}
		case string:
			text = v
		}
		if text = strings.TrimSpace(text); text != "" {
			blocks = append(blocks, "### "+strings.ReplaceAll(key, "_", " ")+"\n\n"+escapeMarkdownBrackets(TruncateProseUTF16WordEllipsis(text, maxText)))
		}
	}
	return blocks
}

// renderBlocks renders each row as the lines or paragraphs of itemBlockTemplate, without those that come out empty.
func (s *rowSection) renderBlocks() bool {
	sep := "\n"
	if strings.Contains(s.spec.ItemBlockTemplate, "\n\n") {
		sep = "\n\n"
	}
	templates := strings.Split(s.spec.ItemBlockTemplate, sep)
	var blocks []string
	for i, item := range s.rows {
		r := s.evalRow(item, i)
		if r == nil || !s.withinLimit() {
			continue
		}
		s.number(r)
		s.addLinks(r)
		s.addRecord(r)
		var parts []string
		for _, tmpl := range templates {
			parts = appendSet(parts, s.expandBlockPart(r, tmpl))
		}
		if len(parts) > 0 {
			blocks = append(blocks, strings.Join(parts, sep))
			s.countShown(item)
		}
	}
	s.countKeptAsSource()
	if len(blocks) == 0 {
		return s.emptyAllowed()
	}
	s.page.addSection(s.heading(), strings.Join(blocks, "\n\n"))
	return true
}

func (s *rowSection) expandBlockPart(r *row, tmpl string) string {
	name, isVar := soleTemplateVar(strings.TrimSpace(tmpl))
	if !isVar {
		return strings.TrimSpace(expandSafeMarkdownTemplate(tmpl, r.lookup, r.isComposed))
	}
	text := strings.TrimSpace(r.lookup(name))
	if text == "" || r.isComposed(name) || s.page.isMarkdown(s.spec.ItemVars, name) {
		return text
	}
	return escapeMarkdownBlock(text)
}

// collectRecords adds a record for each row, up to the limit, and shows none of them.
func (s *rowSection) collectRecords() {
	for i, item := range s.all {
		if !s.spec.LimitAfterRequire && s.recorded >= s.limit {
			break
		}
		if r := s.evalRow(item, i); r != nil {
			s.addLinks(r)
			s.addRecord(r)
		}
	}
}
