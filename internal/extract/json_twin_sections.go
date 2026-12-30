package extract

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

func (p *jsonTwinPage) addSection(block string) {
	if block != "" {
		p.sections = append(p.sections, block)
	}
}

// sectionHeading renders the heading of a section. counts holds placeholders that only this section has, such as {count}.
func (p *jsonTwinPage) sectionHeading(sec *DeclarativeSectionSpec, counts map[string]string) string {
	tmpl := sec.HeadingTemplate
	if tmpl == "" {
		tmpl = sec.Heading
	}
	if tmpl == "" {
		return ""
	}
	return escapeDeclMarkdownBrackets(SanitizeScrapedMeta(expandTemplate(tmpl, func(name string) string {
		if v, ok := counts[name]; ok {
			return v
		}
		return p.lookup(name)
	})))
}

func (p *jsonTwinPage) renderSection(sec *DeclarativeSectionSpec) {
	switch {
	case sec.TextVar != "":
		if text := p.blockText(sec.TextVar); text != "" {
			p.addSection(underHeading(p.sectionHeading(sec, nil), text))
		}
	case sec.TreeComments != nil:
		p.renderComments(sec)
	default:
		p.renderArray(sec)
	}
}

func (p *jsonTwinPage) renderComments(sec *DeclarativeSectionSpec) {
	tree := sec.TreeComments
	threads, _ := getByDotPath(p.root, tree.ChildrenPath).([]any)
	maxDepth := tree.MaxDepth
	if maxDepth <= 0 {
		maxDepth = 2
	}
	maxItems := tree.MaxItems
	if maxItems <= 0 {
		maxItems = 60
	} else if maxItems > 500 {
		maxItems = 500
	}
	lines := appendComments(nil, tree, threads, 0, maxDepth, maxItems)
	if len(lines) > 0 {
		total := countComments(tree, threads, 0, max(maxDepth, 64))
		body := strings.Join(lines, "\n")
		if len(lines) < total {
			body += "\n\n_Showing " + strconv.Itoa(len(lines)) + " of " + strconv.Itoa(total) + " comments (truncated by adapter limit)._"
		}
		heading := p.sectionHeading(sec, map[string]string{"topCount": strconv.Itoa(len(threads))})
		p.addSection(underHeading(heading, body))
	}
}

// countComments counts non-empty comments within maxDepth so truncation can be reported explicitly.
func countComments(tree *DeclarativeTreeCommentsSpec, comments []any, depth, maxDepth int) int {
	total := 0
	for _, node := range comments {
		comment, isObject := node.(map[string]any)
		if !isObject {
			continue
		}
		html := jsonScalarToString(getByDotPath(comment, tree.HTMLTextPath))
		if strings.TrimSpace(html) == "" {
			continue
		}
		if escapeDeclMarkdownBlock(SanitizeScrapedMeta(stripTagsInlineLinear(preserveCommentBreaks(html)))) != "" {
			total++
		}
		if depth < maxDepth {
			replies, _ := getByDotPath(comment, tree.ChildrenPath).([]any)
			total += countComments(tree, replies, depth+1, maxDepth)
		}
	}
	return total
}

// preserveCommentBreaks inserts spaces for HTML paragraph/line-break tags before inline tag stripping
// so adjacent sentences in HN/Algolia comments never jam together.
func preserveCommentBreaks(html string) string {
	if !strings.Contains(html, "<") {
		return html
	}
	var b strings.Builder
	b.Grow(len(html) + 8)
	for i := 0; i < len(html); {
		if html[i] == '<' {
			end := strings.IndexByte(html[i:], '>')
			if end > 0 && end <= 8 {
				tag := strings.ToLower(strings.TrimSpace(html[i+1 : i+end]))
				tag = strings.TrimSuffix(tag, "/")
				tag = strings.TrimSpace(tag)
				if tag == "p" || tag == "/p" || tag == "br" {
					b.WriteByte(' ')
					i += end + 1
					continue
				}
			}
		}
		b.WriteByte(html[i])
		i++
	}
	return b.String()
}

// appendComments appends the comments and, indented below each, the replies to it.
func appendComments(lines []string, tree *DeclarativeTreeCommentsSpec, comments []any, depth, maxDepth, maxItems int) []string {
	const maxIndent = 4
	for _, node := range comments {
		if len(lines) >= maxItems {
			break
		}
		comment, isObject := node.(map[string]any)
		if !isObject {
			continue
		}
		html := jsonScalarToString(getByDotPath(comment, tree.HTMLTextPath))
		if strings.TrimSpace(html) == "" {
			continue
		}
		if text := escapeDeclMarkdownBlock(SanitizeScrapedMeta(stripTagsInlineLinear(preserveCommentBreaks(html)))); text != "" {
			author := escapeDeclMarkdownBrackets(SanitizeScrapedMeta(jsonScalarToString(getByDotPath(comment, tree.AuthorPath))))
			if author == "" {
				author = "user"
			}
			lines = append(lines, strings.Repeat("  ", min(depth, maxIndent))+"- **"+author+"**: "+text)
		}
		if depth < maxDepth {
			replies, _ := getByDotPath(comment, tree.ChildrenPath).([]any)
			lines = appendComments(lines, tree, replies, depth+1, maxDepth, maxItems)
		}
	}
	return lines
}

// renderArray renders the objects of an array as a table, as one subsection each, or as a list.
func (p *jsonTwinPage) renderArray(sec *DeclarativeSectionSpec) {
	items, ok := p.sectionItems(sec)
	if !ok {
		return
	}
	if sec.Filter != nil {
		items = filterJSONItems(items, sec.Filter, p.match.params)
	}
	if sec.DedupeBy != nil {
		items = mergeDuplicateJSONItems(items, sec.DedupeBy)
	}
	if sec.SortBy != nil {
		sortJSONItems(items, sec.SortBy)
	}
	if len(items) < sec.MinItems {
		return
	}
	count := strconv.Itoa(len(items))
	if strings.Contains(p.title, "{dedupCount}") {
		p.title = SanitizeScrapedMeta(strings.ReplaceAll(p.title, "{dedupCount}", count))
	}
	if len(items) == 0 {
		if sec.EmptyText != "" {
			p.addSection(underHeading(p.sectionHeading(sec, map[string]string{"count": "0"}), sec.EmptyText))
		}
		return
	}

	const maxItems = 500
	limit := sec.Limit
	if limit <= 0 || limit > maxItems {
		limit = maxItems
	}
	rows := p.evalRows(sec, items[:min(limit, len(items))])
	switch {
	case len(sec.Columns) > 0:
		p.renderTable(sec, rows, count)
	case sec.SubsectionsArrayPath != "":
		for _, row := range rows {
			p.addSection(row.subsection())
		}
	case sec.ItemTemplate != "":
		p.renderList(sec, rows, count)
	}
}

// sectionItems returns the objects that a section lists. ok is false when the answer has no such array.
func (p *jsonTwinPage) sectionItems(sec *DeclarativeSectionSpec) (items []map[string]any, ok bool) {
	if sec.ParallelArrays != nil {
		return p.zipParallelArrays(sec)
	}
	for _, path := range []string{sec.ArrayPath, sec.ListArrayPath, sec.SubsectionsArrayPath} {
		if path == "" {
			continue
		}
		array, isArray := getByDotPath(p.root, path).([]any)
		for _, el := range array {
			if obj, isObject := el.(map[string]any); isObject {
				items = append(items, obj)
			}
		}
		return items, isArray
	}
	return nil, false
}

// zipParallelArrays turns arrays that hold one column each, as in SEC EDGAR filings, into one object per row.
func (p *jsonTwinPage) zipParallelArrays(sec *DeclarativeSectionSpec) (rows []map[string]any, ok bool) {
	rule := sec.ParallelArrays
	base := p.root
	if rule.BasePath != "" {
		if base, ok = getByDotPath(p.root, rule.BasePath).(map[string]any); !ok {
			return nil, false
		}
	}
	columns := make(map[string][]any, len(rule.Fields))
	height := 0
	for name, path := range rule.Fields {
		column, _ := getByDotPath(base, path).([]any)
		columns[name] = column
		height = max(height, len(column))
	}
	prefix := ""
	if rule.PrefixFilter != nil {
		prefix = strings.ToLower(strings.TrimSpace(p.match.params[rule.PrefixFilter.Param]))
	}
	maxScanned := 500
	if prefix != "" {
		maxScanned = 2000 // the rows the URL asks for can be far down
	}
	allowed := make(map[string]bool)
	if rule.PriorityFilterAfter != nil {
		for _, v := range rule.PriorityFilterAfter.AllowValues {
			allowed[v] = true
		}
	}

	for i := 0; i < min(height, maxScanned); i++ {
		row := make(map[string]any, len(columns))
		for name, column := range columns {
			if i < len(column) {
				row[name] = column[i]
			}
		}
		if prefix != "" {
			if !strings.HasPrefix(strings.ToLower(jsonScalarToString(row[rule.PrefixFilter.Field])), prefix) {
				continue
			}
		} else if after := rule.PriorityFilterAfter; after != nil && len(rows) >= after.Index && !allowed[jsonScalarToString(row[after.Field])] {
			continue
		}
		rows = append(rows, row)
		if sec.Limit > 0 && len(rows) >= sec.Limit {
			break
		}
	}
	return rows, true
}

func filterJSONItems(items []map[string]any, rule *DeclarativeSectionFilterSpec, params map[string]string) []map[string]any {
	kept := items[:0]
	for _, item := range items {
		if keepJSONItem(item, rule) {
			kept = append(kept, item)
		}
	}
	tagRule := rule.TagFilterParam
	if tagRule == nil {
		return kept
	}
	tag := strings.ToLower(params[tagRule.Param])
	if tag == "" || strings.EqualFold(tag, tagRule.SkipIfEquals) {
		return kept
	}
	var tagged []map[string]any
	for _, item := range kept {
		tags, _ := getByDotPath(item, tagRule.TagsField).([]any)
		for _, t := range tags {
			if strings.Contains(strings.ToLower(jsonScalarToString(t)), tag) {
				tagged = append(tagged, item)
				break
			}
		}
	}
	if len(tagged) == 0 {
		return kept // the URL's tag may be spelled in another way: show all
	}
	return tagged
}

func keepJSONItem(item map[string]any, rule *DeclarativeSectionFilterSpec) bool {
	if rule.RequireField != "" {
		v := getByDotPath(item, rule.RequireField)
		if s, isString := v.(string); isString {
			if strings.TrimSpace(s) == "" {
				return false
			}
		} else if !isJSONTruthy(v) {
			return false
		}
	}
	if skip := rule.ExcludeFieldPrefix; skip != nil && strings.HasPrefix(jsonScalarToString(getByDotPath(item, skip.Field)), skip.Prefix) {
		return false
	}
	if skip := rule.ExcludeFieldSuffixes; skip != nil {
		v := jsonScalarToString(getByDotPath(item, skip.Field))
		if v == "" {
			return false
		}
		for _, suffix := range skip.Suffixes {
			if strings.HasSuffix(v, suffix) {
				return false
			}
		}
	}
	return true
}

// mergeDuplicateJSONItems joins items with the same key. Job boards list a job once per location: the result has the job
// once, with its locations in one field. Items without a key are dropped.
func mergeDuplicateJSONItems(items []map[string]any, rule *DeclarativeDedupeSpec) []map[string]any {
	type merged struct {
		item  map[string]any
		texts []string
		flag  bool
	}
	var order []*merged
	byKey := make(map[string]*merged)
	for _, item := range items {
		key := ""
		for _, path := range rule.KeyPaths {
			if key = strings.TrimSpace(jsonScalarToString(getByDotPath(item, path))); key != "" {
				break
			}
		}
		if key == "" {
			continue
		}
		m := byKey[key]
		if m == nil {
			copied := make(map[string]any, len(item)+2)
			for k, v := range item {
				copied[k] = v
			}
			m = &merged{item: copied}
			byKey[key] = m
			order = append(order, m)
		}
		if text := mergeText(item, rule.MergeTextPaths); text != "" && !slices.Contains(m.texts, text) {
			m.texts = append(m.texts, text)
		}
		m.flag = m.flag || anyPathRemoteOrTruthy(item, rule.OrBoolPaths)
	}

	sep := rule.MergeSep
	if sep == "" {
		sep = "; "
	}
	limit := rule.MergeLimit
	if limit <= 0 {
		limit = 4
	}
	result := make([]map[string]any, len(order))
	for i, m := range order {
		if rule.MergeTargetVar != "" {
			m.item[rule.MergeTargetVar] = strings.Join(m.texts[:min(len(m.texts), limit)], sep)
		}
		if rule.OrBoolTargetField != "" {
			m.item[rule.OrBoolTargetField] = m.flag
		}
		result[i] = m.item
	}
	return result
}

// mergeText returns the text of the first path that has one. A path such as "city+state" joins several fields.
func mergeText(item map[string]any, paths []string) string {
	for _, path := range paths {
		var parts []string
		for _, field := range strings.Split(path, "+") {
			if v := strings.TrimSpace(jsonScalarToString(getByDotPath(item, strings.TrimSpace(field)))); v != "" {
				parts = append(parts, v)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, ", ")
		}
	}
	return ""
}

// anyPathRemoteOrTruthy reports whether a field says "remote", or holds a true value that is not text.
func anyPathRemoteOrTruthy(item map[string]any, paths []string) bool {
	for _, path := range paths {
		v := getByDotPath(item, path)
		if s, isString := v.(string); isString {
			if strings.Contains(strings.ToLower(s), "remote") {
				return true
			}
		} else if isJSONTruthy(v) {
			return true
		}
	}
	return false
}

func sortJSONItems(items []map[string]any, rule *DeclarativeSortSpec) {
	sort.SliceStable(items, func(i, j int) bool {
		if rule.BoolDescField != "" {
			a := isJSONTruthy(getByDotPath(items[i], rule.BoolDescField))
			b := isJSONTruthy(getByDotPath(items[j], rule.BoolDescField))
			if a != b {
				return a
			}
		}
		if rule.NumDescField == "" {
			return false
		}
		a, _ := jsonValueToFloat(getByDotPath(items[i], rule.NumDescField))
		b, _ := jsonValueToFloat(getByDotPath(items[j], rule.NumDescField))
		return a > b
	})
}

// evalRows evaluates the item variables of each item, and drops the rows without the required one.
func (p *jsonTwinPage) evalRows(sec *DeclarativeSectionSpec, items []map[string]any) []*jsonTwinRow {
	names := sortedMapKeys(sec.ItemVars)
	rows := make([]*jsonTwinRow, 0, len(items))
	for i, item := range items {
		row := &jsonTwinRow{
			page:     p,
			sec:      sec,
			item:     item,
			vars:     newJSONVarValues(len(names) + 1),
			visiting: make(map[string]bool),
		}
		row.vars.text["index1"] = strconv.Itoa(i + 1)
		for _, name := range names {
			row.lookup(name)
		}
		if sec.RequireItemVar == "" || strings.TrimSpace(row.vars.text[sec.RequireItemVar]) != "" {
			rows = append(rows, row)
		}
	}
	return rows
}

// collect adds the links and the record of a row to the page.
func (p *jsonTwinPage) collect(row *jsonTwinRow) {
	for _, name := range row.sec.CollectLinkVars {
		p.addLink(row.vars.text[name])
	}
	p.addRecord(row.sec.RecordFields, row.lookup)
}

func (p *jsonTwinPage) renderTable(sec *DeclarativeSectionSpec, rows []*jsonTwinRow, count string) {
	if len(rows) == 0 {
		return
	}
	headers := make([]string, len(sec.Columns))
	for i, col := range sec.Columns {
		headers[i] = col.Header
	}
	cells := make([][]string, len(rows))
	for i, row := range rows {
		p.collect(row)
		cells[i] = make([]string, len(sec.Columns))
		for j, col := range sec.Columns {
			cells[i][j] = renderTableColumnCell(row.item, col, row.lookup, row.isComposed)
		}
	}
	heading := p.sectionHeading(sec, map[string]string{"count": count, "shownCount": strconv.Itoa(len(rows))})
	p.addSection(underHeading(heading, formatDeclarativeGFMTable(headers, cells)))
}

// subsection renders a row as a heading with the row's body under it, or "" when it has none.
func (r *jsonTwinRow) subsection() string {
	sec := r.sec
	tmpl := sec.SubsectionHeadingTemplate
	if sec.SubsectionAltWhenVar != "" && sec.SubsectionAltHeadingTemplate != "" && r.lookup(sec.SubsectionAltWhenVar) != "" {
		tmpl = sec.SubsectionAltHeadingTemplate
	}
	heading := escapeDeclMarkdownBrackets(SanitizeScrapedMeta(expandTemplate(tmpl, r.lookup)))
	if len(sec.SubsectionSubkeys) > 0 {
		return r.subkeyBlocks(heading)
	}
	if sec.SubsectionBodyVar == "" {
		return ""
	}
	body := strings.TrimSpace(r.lookup(sec.SubsectionBodyVar))
	if body == "" {
		return ""
	}
	if !isDeclarativeVarMarkdownFormatted(r.page.ext.Vars, sec.ItemVars, sec.SubsectionBodyVar, 0) {
		body = escapeDeclMarkdownBrackets(body)
	} else {
		body = ConvertEmbeddedHTMLInMarkdownDoc(dsl.NormalizeBlankLineBeforeFences(body))
	}
	return underHeading(heading, body)
}

// subkeyBlocks puts the text of each listed field under an H3 with the field's name.
func (r *jsonTwinRow) subkeyBlocks(heading string) string {
	var blocks []string
	if heading != "" {
		blocks = append(blocks, "## "+heading)
	}
	for _, key := range r.sec.SubsectionSubkeys {
		text := ""
		switch v := r.item[key].(type) {
		case []any:
			if len(v) > 0 {
				text = jsonScalarToString(v[0])
			}
		case string:
			text = v
		}
		if text = strings.TrimSpace(text); text != "" {
			blocks = append(blocks, "### "+strings.ReplaceAll(key, "_", " ")+"\n\n"+escapeDeclMarkdownBrackets(truncateProseUTF16WordEllipsis(text, 1200)))
		}
	}
	if len(blocks) < 2 {
		return ""
	}
	return strings.Join(blocks, "\n\n")
}

func (p *jsonTwinPage) renderList(sec *DeclarativeSectionSpec, rows []*jsonTwinRow, count string) {
	if len(rows) == 0 {
		return
	}
	var lines []string
	if heading := p.sectionHeading(sec, map[string]string{"count": count}); heading != "" {
		lines = append(lines, "## "+heading)
	}
	for _, row := range rows {
		p.collect(row)
		indent := strings.Repeat("  ", row.listDepth())
		if name := sec.RequireItemVar; name != "" {
			row.vars.text[name] = collapseNewlinesWithIndent(row.vars.text[name], indent+"  ")
		}
		lines = append(lines, indent+"- "+expandSafeMarkdownTemplate(sec.ItemTemplate, row.lookup, row.isComposed))
	}
	p.addSection(strings.Join(lines, "\n"))
}

// listDepth returns how deep a list item is nested, from a field such as a table of contents level.
func (r *jsonTwinRow) listDepth() int {
	if r.sec.IndentField == "" {
		return 0
	}
	level, isNumber := jsonValueToFloat(getByDotPath(r.item, r.sec.IndentField))
	if !isNumber {
		return 0
	}
	deepest := r.sec.MaxIndent
	if deepest <= 0 {
		deepest = 6
	}
	return min(max(int(level)+r.sec.IndentOffset, 0), deepest)
}
