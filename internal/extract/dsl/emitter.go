package dsl

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/htmlquote"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

// Execute runs the complete 3-stage bounded `dsl: 2` pipeline (`Stage 1 Readers -> Stage 2 Ops -> Stage 3 Sanitized Emitter`)
// and returns the unconditionally sanitized `*Document` and `true` when extraction succeeds, or `(nil, false)` otherwise.
func Execute(spec Spec, input Input, opts ExecuteOptions) (*Document, bool) {
	return executeWithDepth(spec, input, opts, 0, nil)
}

// paramsWithPageAddress returns a copy of input.Params with requestUrl, twinFetchUrl, host and origin filled in.
func paramsWithPageAddress(input Input) map[string]string {
	cloned := make(map[string]string, len(input.Params)+2)
	for k, v := range input.Params {
		cloned[k] = v
	}
	if cloned["requestUrl"] == "" && input.URL != "" {
		cloned["requestUrl"] = input.URL
	}
	if cloned["twinFetchUrl"] == "" && input.FetchURL != "" {
		cloned["twinFetchUrl"] = input.FetchURL
	}
	if input.URL != "" && (cloned["host"] == "" || cloned["origin"] == "") {
		if u, err := url.Parse(strings.TrimSpace(input.URL)); err == nil {
			if cloned["host"] == "" && u.Hostname() != "" {
				cloned["host"] = strings.TrimSuffix(asciiLowerString(u.Hostname()), ".")
			}
			if cloned["origin"] == "" && u.Scheme != "" && u.Host != "" {
				cloned["origin"] = asciiLowerString(u.Scheme) + "://" + asciiLowerString(u.Host)
			}
		}
	}
	return cloned
}

func executeWithDepth(spec Spec, input Input, opts ExecuteOptions, depth int, vc *variantEvalCache) (*Document, bool) {
	if depth > 4 || IsNeverGuard(spec.Guard) {
		// `guard: { never: true }` (never_guard.go): the route never emits, whatever the body.
		return nil, false
	}
	if depth == 0 {
		input.Params = paramsWithPageAddress(input)
		vc = &variantEvalCache{input: input}
	} else {
		if input.Params == nil {
			input.Params = map[string]string{}
		}
		if vc == nil {
			vc = &variantEvalCache{input: input}
		}
	}

	// 1. Multi-shape dispatch (`variants`, max 8 branches).
	if len(spec.Variants) > 0 {
		capVars := minInt(len(spec.Variants), MaxVariants)
		for i := 0; i < capVars; i++ {
			v := spec.Variants[i]
			if matchesShapePredicate(v.When, vc) {
				return executeWithDepth(v.Spec, input, opts, depth+1, vc)
			}
		}
		if spec.Source.Kind == "" {
			if spec.Fallback != nil {
				return executeWithDepth(*spec.Fallback, input, opts, depth+1, vc)
			}
			return nil, false
		}
	}

	// A route offered someone else's page stops here, before guards, parsing and its other vars.
	screened := opts.PageScreened && depth == 0
	if !screened && rawRequiredVarBlank(&spec, input.Body, input.Params) {
		return nil, false
	}

	// 2. Pre-parse guards (64 KiB probe + negative HTML shell guard).
	if !screened && !evalPreParseGuard(input, spec.Guard, spec.Source.Kind, vc) {
		return nil, false
	}

	// 3. Stage 1: Bounded Source Readers.
	var s1 *stage1Result
	var tryFallback, ok bool
	switch spec.Source.Kind {
	case "json", "":
		s1, tryFallback, ok = readJSONSource(input, spec.Source.JSON, opts, vc)
	case "html":
		s1, ok = readHTMLSourceWithEmit(input, spec.Source.HTML, spec.Emit, opts, vc)
		if ok && s1 != nil && s1.htmlCtx != nil && s1.htmlCtx.doc != nil && !vc.hasDoc && (spec.Source.HTML == nil || !spec.Source.HTML.ReactSuspense) {
			vc.hasDoc = true
			vc.doc = s1.htmlCtx.doc
		}
	case "hydration":
		s1, ok = readHydrationSource(input, spec.Source.Hydration)
	case "xml":
		s1, ok = readXMLSource(input, spec.Source.XML, opts)
	case "delimited", "csv", "tsv":
		s1, ok = readDelimitedSource(input, spec.Source.Delimited)
	case "text":
		s1, ok = readTextSource(input, spec.Source.Text, spec.Emit, opts.Sanitizer)
	default:
		return nil, false
	}

	if !ok || s1 == nil {
		if tryFallback && spec.Fallback != nil {
			return executeWithDepth(*spec.Fallback, input, opts, depth+1, vc)
		}
		return nil, false
	}

	// Direct-doc readers (`jats_article`, `yaml_frontmatter_card`, `code_or_markdown_by_path`, `cleanPreset`)
	// STILL pass unconditionally through the Stage 3 sanitizer gate!
	if s1.directDoc != nil {
		return sanitizeEmittedDocument(s1.directDoc, opts.Sanitizer)
	}

	// 4. Post-parse guards (JSON error envelope, required fields, field equals, array item gate).
	if !evalPostParseGuard(s1.rootObj, spec.Guard) {
		if spec.Fallback != nil {
			return executeWithDepth(*spec.Fallback, input, opts, depth+1, vc)
		}
		return nil, false
	}

	rootObj := s1.rootObj
	resolved := make(map[string]string, len(spec.Vars))
	resolvedComposed := make(map[string]bool, len(spec.Vars))
	resolvedPlainText := make(map[string]bool, len(spec.Vars))
	visiting := make(map[string]bool)

	orderedKeysFor := func(relPath string) []string {
		if s1.htmlCtx != nil {
			if ord, has := s1.htmlCtx.orderedObjKeys[relPath]; has {
				return ord
			}
		}
		if ord, has := s1.fragOrderedKeys[relPath]; has {
			return ord
		}
		if len(s1.delimitedColOrder) > 0 {
			if obj, okObj := GetByDotPath(rootObj, relPath).(map[string]any); okObj && len(obj) > 0 {
				ord := make([]string, 0, len(obj))
				for _, k := range s1.delimitedColOrder {
					if _, has := obj[k]; has {
						ord = append(ord, k)
					}
				}
				if len(ord) == len(obj) {
					return ord
				}
			}
		}
		if len(s1.rawJSONBytes) > 0 && !s1.usedFindIn && (spec.Source.JSON == nil || spec.Source.JSON.WrapRootArrayAs == "") {
			var fullSegs []string
			if s1.unwrappedArr {
				fullSegs = append(fullSegs, "0")
			}
			if spec.Source.JSON != nil && spec.Source.JSON.RootPath != "" {
				fullSegs = append(fullSegs, strings.Split(spec.Source.JSON.RootPath, ".")...)
			}
			if spec.Source.Hydration != nil && spec.Source.Hydration.RootPath != "" {
				fullSegs = append(fullSegs, strings.Split(spec.Source.Hydration.RootPath, ".")...)
			}
			if relPath != "" {
				fullSegs = append(fullSegs, strings.Split(relPath, ".")...)
			}
			if keys := extractOrderedObjectKeysFromRaw(s1.rawJSONBytes, fullSegs); len(keys) > 0 {
				return keys
			}
		}
		obj, okObj := GetByDotPath(rootObj, relPath).(map[string]any)
		if !okObj {
			return nil
		}
		return sortedMapKeys(obj)
	}

	var lookup func(string) string
	isTopComposed := func(name string) bool {
		return resolvedComposed[name]
	}
	isTopPlainText := func(name string) bool {
		return resolvedPlainText[name]
	}

	lookup = func(name string) string {
		if val, done := resolved[name]; done {
			return val
		}
		if varSpec, exists := spec.Vars[name]; exists {
			if visiting[name] {
				return ""
			}
			visiting[name] = true
			v, comp, isPlain := evalStage2Var(
				name, varSpec, rootObj, true, s1, orderedKeysFor,
				lookup, isTopComposed, isTopPlainText, input.URL, opts,
			)
			delete(visiting, name)
			resolved[name] = v
			if comp {
				resolvedComposed[name] = true
			}
			if isPlain {
				resolvedPlainText[name] = true
			}
			return v
		}
		if v, exists := rootObj[name]; exists {
			if s := ScalarToString(v); s != "" {
				return s
			}
		}
		return input.Params[name]
	}

	// 5. Evaluate named Stage 2 collection pipelines into `rootObj` (dependencies first, then by name).
	var tupleColOrder map[string][]string
	if len(spec.Collections) > 0 {
		for _, colName := range collectionEvalOrder(spec.Collections) {
			cp := spec.Collections[colName]
			rows, tCols := runCollectionPipelineWithTuple(rootObj, cp, input.Params, lookup, opts.Sanitizer)
			if len(tCols) > 0 {
				if tupleColOrder == nil {
					tupleColOrder = make(map[string][]string)
				}
				tupleColOrder[colName] = tCols
			}
			anyRows := make([]any, len(rows))
			for i, r := range rows {
				anyRows[i] = r
			}
			rootObj[colName] = anyRows
		}
	}

	// Evaluate all declared top-level vars in deterministic sorted order and check `RequireVars`.
	for _, name := range sortedMapKeys(spec.Vars) {
		_ = lookup(name)
	}
	if spec.Guard != nil {
		for _, reqVar := range spec.Guard.RequireVars {
			if strings.TrimSpace(lookup(reqVar)) == "" {
				return nil, false
			}
		}
		// PRIMITIVES-RFC P27: once requireVars hold, a blank `fallbackUnlessVars` var hands the page to the fallback.
		// requireVars is therefore a precondition of the whole chain below this spec.
		for _, fbVar := range spec.Guard.FallbackUnlessVars {
			if strings.TrimSpace(lookup(fbVar)) == "" {
				if spec.Fallback != nil {
					return executeWithDepth(*spec.Fallback, input, opts, depth+1, vc)
				}
				return nil, false
			}
		}
	}

	// 6. Stage 3: Shared Document & Record Emitter.
	emit := spec.Emit
	// `{_returned}` / `{_total}` are only known after the sections render, so the title keeps them
	// as literal placeholders here and fills them in once pagination is resolved (see below).
	titleLookup := func(name string) string {
		if name == "_returned" || name == "_total" {
			if _, isVar := spec.Vars[name]; !isVar {
				return "{" + name + "}"
			}
		}
		return lookup(name)
	}
	title := ""
	if emit.TitleWhenVar != "" {
		if lookup(emit.TitleWhenVar) != "" {
			title = expandPlainTemplate(emit.TitleTemplate, titleLookup)
		} else {
			title = expandPlainTemplate(emit.TitleFallbackTemplate, titleLookup)
		}
	} else {
		title = expandPlainTemplate(emit.TitleTemplate, titleLookup)
		if strings.TrimSpace(title) == "" && emit.TitleFallbackTemplate != "" {
			title = expandPlainTemplate(emit.TitleFallbackTemplate, titleLookup)
		}
	}
	title = sanitizeMetaField(title, opts.Sanitizer)
	if title == "" && !emit.AllowEmptyTitle {
		return nil, false
	}

	if emit.CodeByPath != nil {
		plain := lookup(emit.CodeByPath.SourceVar)
		if strings.TrimSpace(plain) == "" {
			return nil, false
		}
		fp := input.Params[emit.CodeByPath.PathParam]
		lang, isMd := detectFenceLang(fp)
		if isMd && emit.CodeByPath.RawIfMarkdown {
			return sanitizeEmittedDocument(&Document{
				Title:    title,
				Markdown: strings.TrimSpace(plain),
			}, opts.Sanitizer)
		}
		return sanitizeEmittedDocument(&Document{
			Title:    title,
			Markdown: fmt.Sprintf("# %s\n\n%s", escapeMarkdownBrackets(title), safeCodeFence(plain, lang)),
		}, opts.Sanitizer)
	}

	var links []string
	seenLinks := make(map[string]bool)
	pushLink := func(uStr string) {
		clean := strings.TrimSpace(uStr)
		if strings.HasPrefix(clean, "https://") && !strings.ContainsAny(clean, " \t\r\n<>") && !seenLinks[clean] && len(links) < MaxEmittedLinks {
			seenLinks[clean] = true
			links = append(links, clean)
		}
	}

	// P5 (sections): a `collectLinkVars` item var that `join`s an `each` or a `[*]` fan-out contributes each
	// joined item as its own link, the same rule `linksVars` applies to top-level vars.
	pushSectionLinkVar := func(itemVars map[string]VarSpec, lv string, rowLookupFn func(string) string) {
		got := rowLookupFn(lv)
		if vs, has := itemVars[lv]; has && vs.Join != "" && (vs.Each != nil || varHasFanOutPath(vs)) {
			for _, item := range strings.Split(got, vs.Join) {
				pushLink(item)
			}
			return
		}
		pushLink(got)
	}

	expandInline := func(tmpl string) string {
		if emit.TemplateMode == "dom_bullet" {
			return expandDomBulletTemplate(tmpl, lookup)
		}
		return strings.TrimSpace(expandSafeMarkdownTemplate(tmpl, lookup, isTopComposed))
	}

	isMarkdownFormattedVar := func(topVars, itemVars map[string]VarSpec, varName string) bool {
		return checkVarMarkdownFormatted(topVars, itemVars, varName, 0)
	}

	var renderedSections []string
	var collectedRecords []map[string]any
	totalEmittedRows := 0
	totalPreLimitRows := 0
	var lastEmittedRow map[string]any

	// P6 `emptyRecordFields`: a collection-backed section that emits no rows contributes one fallback record.
	// The check runs when the next section starts (or after the last one), so every `continue` path is covered.
	var pendingEmptyRecord map[string]string
	pendingKeepEmpty := false
	pendingRowsBefore := 0
	flushEmptyRecord := func() {
		if pendingEmptyRecord != nil && totalEmittedRows == pendingRowsBefore {
			if rec := expandEmptyRecordFields(pendingEmptyRecord, pendingKeepEmpty, lookup); rec != nil {
				collectedRecords = append(collectedRecords, rec)
			}
		}
		pendingEmptyRecord = nil
	}

	for _, sec := range emit.Sections {
		flushEmptyRecord()
		if sec.WhenVar != "" && lookup(sec.WhenVar) == "" {
			continue
		}
		if sec.UnlessVar != "" && lookup(sec.UnlessVar) != "" {
			continue
		}
		resolveHeading := func(extra map[string]string) string {
			tpl := sec.HeadingTemplate
			if tpl == "" {
				tpl = sec.Heading
			}
			if tpl == "" {
				return ""
			}
			return escapeMarkdownBrackets(sanitizeMetaField(expandPlainTemplate(tpl, func(k string) string {
				if v, okE := extra[k]; okE {
					return v
				}
				return lookup(k)
			}), opts.Sanitizer))
		}

		if sec.TextVar != "" {
			txt := strings.TrimSpace(lookup(sec.TextVar))
			if txt != "" {
				if !isTopComposed(sec.TextVar) && !isMarkdownFormattedVar(spec.Vars, nil, sec.TextVar) {
					if isTopPlainText(sec.TextVar) {
						txt = escapePlainTextPreservingNewlines(txt)
					} else {
						txt = escapeMarkdownBlock(txt)
					}
				}
				h := resolveHeading(nil)
				if h != "" {
					renderedSections = append(renderedSections, fmt.Sprintf("## %s\n\n%s", h, txt))
				} else {
					renderedSections = append(renderedSections, txt)
				}
			}
			continue
		}

		if sec.KVTable != nil {
			kvt := *sec.KVTable
			if kvt.Heading == "" {
				kvt.Heading = resolveHeading(nil)
			}
			if renderedKV := renderKVTableBlock(kvt, rootObj, orderedKeysFor, lookup, opts.Sanitizer); renderedKV != "" {
				renderedSections = append(renderedSections, renderedKV)
			}
			continue
		}

		if sec.TreeComments != nil {
			tc := sec.TreeComments
			topChildren, isA := GetByDotPath(rootObj, tc.ChildrenPath).([]any)
			if !isA || len(topChildren) == 0 {
				continue
			}
			maxDepthTC := tc.MaxDepth
			if maxDepthTC <= 0 {
				maxDepthTC = 2
			}
			maxItemsTC := tc.MaxItems
			if maxItemsTC <= 0 || maxItemsTC > 200 {
				maxItemsTC = 60
			}
			var commentLines []string
			var walkComments func([]any, int)
			walkComments = func(nodes []any, cDepth int) {
				for _, rn := range nodes {
					if len(commentLines) >= maxItemsTC {
						return
					}
					co, okC := rn.(map[string]any)
					if !okC {
						continue
					}
					cHTML := ScalarToString(GetByDotPath(co, tc.HTMLTextPath))
					if strings.TrimSpace(cHTML) == "" {
						continue
					}
					cAuth := escapeMarkdownBrackets(sanitizeMetaField(ScalarToString(GetByDotPath(co, tc.AuthorPath)), opts.Sanitizer))
					if cAuth == "" {
						cAuth = "user"
					}
					cTxt := escapeMarkdownBlock(sanitizeMetaField(stripTagsInlineLinear(cHTML), opts.Sanitizer))
					if cTxt != "" {
						indDepth := cDepth
						if indDepth > 4 {
							indDepth = 4
						}
						indent := strings.Repeat("  ", indDepth)
						commentLines = append(commentLines, fmt.Sprintf("%s- **%s**: %s", indent, cAuth, cTxt))
					}
					if cDepth < maxDepthTC {
						if sub, isSub := GetByDotPath(co, tc.ChildrenPath).([]any); isSub {
							walkComments(sub, cDepth+1)
						}
					}
				}
			}
			walkComments(topChildren, 0)
			if len(commentLines) > 0 {
				h := resolveHeading(map[string]string{"topCount": strconv.Itoa(len(topChildren))})
				if h != "" {
					renderedSections = append(renderedSections, fmt.Sprintf("## %s\n\n%s", h, strings.Join(commentLines, "\n")))
				} else {
					renderedSections = append(renderedSections, strings.Join(commentLines, "\n"))
				}
			}
			continue
		}

		if len(sec.EmptyRecordFields) > 0 {
			pendingEmptyRecord = sec.EmptyRecordFields
			pendingKeepEmpty = sec.KeepEmptyRecordFields
			pendingRowsBefore = totalEmittedRows
		}

		// Gather array items for collection-backed section.
		var rawArr []map[string]any
		rawSourceLen := 0
		hasArray := false
		if sec.ParallelArrays != nil {
			hasArray = true
			rawArr = zipParallelArrays(rootObj, sec.ParallelArrays, input.Params, MaxCollectionItems)
			rawSourceLen = len(rawArr)
		} else if sec.ObjectEntries != nil {
			rawArr, rawSourceLen = extractObjectEntries(rootObj, sec.ObjectEntries)
			hasArray = rawSourceLen > 0
		} else if sec.SingleObjectPath != "" {
			if singleObj, isObj := GetByDotPath(rootObj, sec.SingleObjectPath).(map[string]any); isObj && len(singleObj) > 0 {
				hasArray = true
				rawArr = []map[string]any{singleObj}
				rawSourceLen = 1
			}
		} else {
			arrSource := sec.ArrayPath
			if arrSource == "" {
				arrSource = sec.ListArrayPath
			}
			if arrSource == "" {
				arrSource = sec.SubsectionsArrayPath
			}
			if arrSource != "" {
				if got, isA := GetByDotPath(rootObj, arrSource).([]any); isA {
					hasArray = true
					rawSourceLen = len(got)
					capLen := minInt(len(got), MaxCollectionItems)
					rawArr = make([]map[string]any, 0, capLen)
					for _, el := range got[:capLen] {
						if obj, okO := el.(map[string]any); okO {
							rawArr = append(rawArr, obj)
						}
					}
				}
			}
		}
		if !hasArray {
			if sec.FailIfEmptyRows {
				return nil, false
			}
			continue
		}

		if sec.Filter != nil {
			rawArr = ApplyFilter(rawArr, sec.Filter, input.Params, lookup)
			rawSourceLen = len(rawArr)
		}
		if sec.DedupeBy != nil {
			rawArr = ApplyDedupeBy(rawArr, sec.DedupeBy)
			rawSourceLen = len(rawArr)
		}
		if len(sec.Sort) > 0 {
			rawArr = ApplySortWithOptions(rawArr, sec.Sort, lookup, opts.Sanitizer)
		}
		if sec.Reverse {
			rawArr = ApplyReverse(rawArr)
		}
		// P23 `autoColumns.from: headerRow`: the first row labels the columns and is not a data row.
		var headerRowObj map[string]any
		if sec.AutoColumns != nil && sec.AutoColumns.From == AutoColumnsFromHeaderRow && len(rawArr) > 0 {
			headerRowObj = rawArr[0]
			rawArr = rawArr[1:]
			if rawSourceLen > 0 {
				rawSourceLen--
			}
		}
		if rawSourceLen < len(rawArr) {
			rawSourceLen = len(rawArr)
		}
		isRecordOnlySection := len(sec.Columns) == 0 && sec.AutoColumns == nil && sec.SubsectionsArrayPath == "" &&
			sec.ItemBlockTemplate == "" && sec.ItemTemplate == "" && sec.TreeComments == nil && sec.KVTable == nil &&
			sec.TextVar == "" && (len(sec.RecordFields) > 0 || len(sec.RecordTypes) > 0)
		if !isRecordOnlySection {
			totalPreLimitRows += rawSourceLen
		}
		if sec.MinItems > 0 && len(rawArr) < sec.MinItems {
			continue
		}
		if strings.Contains(title, "{dedupCount}") {
			title = sanitizeMetaField(strings.ReplaceAll(title, "{dedupCount}", strconv.Itoa(len(rawArr))), opts.Sanitizer)
		}

		if len(rawArr) == 0 {
			if sec.EmptyText != "" {
				h := resolveHeading(map[string]string{"count": "0"})
				if h != "" {
					renderedSections = append(renderedSections, fmt.Sprintf("## %s\n\n%s", h, sec.EmptyText))
				} else {
					renderedSections = append(renderedSections, sec.EmptyText)
				}
				continue
			}
			if sec.FailIfEmptyRows {
				return nil, false
			}
			continue
		}

		lim := sec.Limit
		limitFromVarZero := false
		if sec.LimitVar != "" {
			lim = parseSectionLimitVar(lookup(sec.LimitVar))
			if lim <= 0 {
				limitFromVarZero = true
				if !sec.LimitAfterRequire {
					continue
				}
				lim = 0
			}
		} else if lim <= 0 || lim > 500 {
			lim = 500
		}
		// P20 `limitAfterRequire`: every row is evaluated and `limit` / `limitVar` caps the rows that pass requireItemVar.
		keepLimit := 0
		keptRows := 0
		if sec.LimitAfterRequire {
			keepLimit = lim
			lim = len(rawArr)
		}
		tableRowCap := lim
		if sec.LimitAfterRequire {
			tableRowCap = keepLimit
		}
		origLim := lim
		if lim > len(rawArr) {
			lim = len(rawArr)
		}
		sliced := rawArr[:lim]
		if len(sec.Columns) > 0 && sec.GroupBy == nil && !sec.LimitAfterRequire && sec.RecordLimit > origLim {
			scanLim := sec.RecordLimit
			if scanLim > len(rawArr) {
				scanLim = len(rawArr)
			}
			sliced = rawArr[:scanLim]
		}
		// `rowNumberVar` (P20 extension, batch 22): the 1-based ordinal of the rows this section keeps, i.e. the rows
		// that passed requireItemVar and the P20 limit, counted across groups. Set before cells, templates and
		// records read the row, after itemVars were evaluated (so itemVars never see it).
		rowOrdinal := 0
		numberRow := func(itemMap map[string]string) {
			if sec.RowNumberVar != "" {
				rowOrdinal++
				itemMap[sec.RowNumberVar] = strconv.Itoa(rowOrdinal)
			}
		}

		secItemVarKeys := sortedMapKeys(sec.ItemVars)
		evalRowMap := func(itemObj map[string]any, idx int) (map[string]string, map[string]bool) {
			if len(secItemVarKeys) == 0 {
				return map[string]string{"index1": strconv.Itoa(idx + 1)}, nil
			}
			itemMap := make(map[string]string, len(sec.ItemVars)+1)
			var itemComposed map[string]bool
			itemMap["index1"] = strconv.Itoa(idx + 1)
			rowVisiting := make(map[string]bool, len(sec.ItemVars))
			var rowLookup func(string) string
			isRowComposed := func(k string) bool {
				if _, isRowVar := itemMap[k]; isRowVar {
					return itemComposed[k]
				}
				return isTopComposed(k)
			}
			rowLookup = func(k string) string {
				if v, has := itemMap[k]; has {
					return v
				}
				if ivSpec, isRowVar := sec.ItemVars[k]; isRowVar {
					if rowVisiting[k] {
						return ""
					}
					rowVisiting[k] = true
					v, comp, _ := evalStage2Var(
						k, ivSpec, itemObj, false, s1, nil,
						rowLookup, isRowComposed, nil, input.URL, opts,
					)
					delete(rowVisiting, k)
					itemMap[k] = v
					if comp {
						if itemComposed == nil {
							itemComposed = make(map[string]bool, len(sec.ItemVars))
						}
						itemComposed[k] = true
					}
					return v
				}
				return lookup(k)
			}
			for _, ivName := range secItemVarKeys {
				_ = rowLookup(ivName)
			}
			return itemMap, itemComposed
		}

		// Helper to render a slice of rows as a GFM `Columns` table or bullet list (reused by `GroupBy`!).
		secRecords := 0
		renderTableRows := func(subset []map[string]any) ([][]string, int) {
			rows := make([][]string, 0, len(subset))
			for i, itemObj := range subset {
				itemMap, itemComposed := evalRowMap(itemObj, i)
				rowLookup := func(k string) string {
					if v, has := itemMap[k]; has {
						return v
					}
					if _, isRowSpec := sec.ItemVars[k]; !isRowSpec {
						if fv, hasF := itemObj[k]; hasF {
							return ScalarToString(fv)
						}
					}
					return lookup(k)
				}
				if sec.RequireItemVar != "" && strings.TrimSpace(rowLookup(sec.RequireItemVar)) == "" {
					continue
				}
				if sec.LimitAfterRequire {
					keptRows++
					if keptRows > keepLimit {
						continue
					}
				}
				numberRow(itemMap)
				isRowComposed := func(k string) bool {
					if _, has := itemMap[k]; has {
						return itemComposed != nil && itemComposed[k]
					}
					return isTopComposed(k)
				}
				if (len(sec.RecordFields) > 0 || len(sec.RecordTypes) > 0) && (sec.RecordLimit <= 0 || secRecords < sec.RecordLimit) {
					if rec := buildRecordWithOpts(sec.RecordFields, sec.RecordTypes, sec.KeepEmptyRecordFields, rowLookup, itemObj, input.URL, opts); rec != nil {
						collectedRecords = append(collectedRecords, rec)
						secRecords++
					}
				}
				if sec.GroupBy == nil && tableRowCap > 0 && len(rows) >= tableRowCap {
					continue
				}
				for _, lv := range sec.CollectLinkVars {
					pushSectionLinkVar(sec.ItemVars, lv, rowLookup)
				}
				row := make([]string, len(sec.Columns))
				for cIdx, col := range sec.Columns {
					row[cIdx] = renderTableColumnCell(itemObj, col, rowLookup, isRowComposed, opts.Sanitizer)
				}
				rows = append(rows, row)
				totalEmittedRows++
				lastEmittedRow = itemObj
			}
			return rows, len(rows)
		}

		// P7 `autoColumns`: the column keys and headers come from the rows (and an optional labels map).
		if sec.AutoColumns != nil {
			ac := sec.AutoColumns
			var tbl autoColumnsTable
			if ac.From == AutoColumnsFromHeaderRow {
				tbl = resolveAutoColumnsHeaderRow(ac, headerRowObj)
			} else {
				var docKeys func(map[string]any) []string
				if ac.usesDocumentOrder() {
					docKeys = func(row map[string]any) []string {
						return autoColumnsSourceKeyOrder(sec, rootObj, row, orderedKeysFor)
					}
				}
				tbl = resolveAutoColumnsWithTuple(ac, rawArr, rootObj, docKeys, tupleColOrder[sec.ArrayPath])
			}
			// P23 `skipEmptyRows`: blank rows do not use a `limit` slot, so walk every row and stop at the limit.
			rowSrc := sliced
			if ac.SkipEmptyRows {
				rowSrc = rawArr
			}
			var rows [][]string
			acRecords := 0 // P11 `recordLimit` (DSL v2 batch 18: also on autoColumns tables)
			if len(tbl.keys) > 0 {
				for i, itemObj := range rowSrc {
					if ac.SkipEmptyRows && len(rows) >= lim {
						break
					}
					cells, nonEmpty := tbl.cells(ac, itemObj)
					if ac.SkipEmptyRows && !nonEmpty {
						continue
					}
					itemMap, _ := evalRowMap(itemObj, i)
					rowLookup := func(k string) string {
						if v, has := itemMap[k]; has {
							return v
						}
						if _, isRowSpec := sec.ItemVars[k]; !isRowSpec {
							if fv, hasF := itemObj[k]; hasF {
								return ScalarToString(fv)
							}
						}
						return lookup(k)
					}
					if sec.RequireItemVar != "" && strings.TrimSpace(rowLookup(sec.RequireItemVar)) == "" {
						continue
					}
					for _, lv := range sec.CollectLinkVars {
						pushSectionLinkVar(sec.ItemVars, lv, rowLookup)
					}
					if (ac.Records != nil || len(sec.RecordFields) > 0 || len(sec.RecordTypes) > 0) && (sec.RecordLimit <= 0 || acRecords < sec.RecordLimit) {
						rec := buildRecordWithOpts(sec.RecordFields, sec.RecordTypes, sec.KeepEmptyRecordFields, rowLookup, itemObj, input.URL, opts)
						if ac.Records != nil {
							if rec == nil {
								rec = make(map[string]any, len(tbl.keys))
							}
							tbl.addRecordFields(ac, itemObj, rec)
						}
						if len(rec) > 0 || (ac.Records != nil && ac.Records.KeepEmpty) {
							if rec == nil {
								rec = map[string]any{}
							}
							collectedRecords = append(collectedRecords, rec)
							acRecords++
						}
					}
					rows = append(rows, cells)
					totalEmittedRows++
					lastEmittedRow = itemObj
				}
			}
			if len(rows) == 0 {
				if sec.FailIfEmptyRows {
					return nil, false
				}
				continue
			}
			emptyStr := "-"
			if ac.EmptyValue != nil {
				emptyStr = *ac.EmptyValue
			}
			colEmpty := make([]*string, len(tbl.headers))
			for i := range colEmpty {
				colEmpty[i] = &emptyStr
			}
			h := resolveHeading(map[string]string{"count": strconv.Itoa(len(rawArr)), "shownCount": strconv.Itoa(len(rows))})
			md := formatGFMTableSep(tbl.headers, rows, colEmpty, sec.TableSeparator)
			if h != "" {
				renderedSections = append(renderedSections, fmt.Sprintf("## %s\n\n%s", h, md))
			} else {
				renderedSections = append(renderedSections, md)
			}
			continue
		}

		// `GroupBy` (`#20`): partitions `sliced` into ordered `### <Group>` sub-tables or sub-lists!
		if sec.GroupBy != nil {
			groups := ApplyGroupBy(sliced, sec.GroupBy)
			if len(groups) == 0 {
				continue
			}
			var groupBlocks []string
			h := resolveHeading(map[string]string{"count": strconv.Itoa(len(rawArr))})
			if h != "" {
				groupBlocks = append(groupBlocks, "## "+h)
			}
			grpHeadTpl := sec.GroupBy.HeadingTemplate
			if grpHeadTpl == "" {
				grpHeadTpl = "{group} ({count})"
			}
			for _, grp := range groups {
				grpH := escapeMarkdownBrackets(sanitizeMetaField(expandPlainTemplate(grpHeadTpl, func(k string) string {
					switch k {
					case "group":
						return grp.Group
					case "count":
						return strconv.Itoa(len(grp.Items))
					default:
						return lookup(k)
					}
				}), opts.Sanitizer))

				if len(sec.Columns) > 0 {
					headers := make([]string, len(sec.Columns))
					colEmpty := make([]*string, len(sec.Columns))
					for i, col := range sec.Columns {
						headers[i] = col.Header
						colEmpty[i] = col.EmptyValue
					}
					rows, _ := renderTableRows(grp.Items)
					if len(rows) > 0 {
						tbl := formatGFMTableSep(headers, rows, colEmpty, sec.TableSeparator)
						if grpH == "" {
							groupBlocks = append(groupBlocks, tbl)
						} else if sec.GroupBy.CompactHeading {
							groupBlocks = append(groupBlocks, "### "+grpH+"\n"+tbl)
						} else {
							groupBlocks = append(groupBlocks, "### "+grpH+"\n\n"+tbl)
						}
					}
				} else if sec.ItemTemplate != "" {
					var gLines []string
					for i, itemObj := range grp.Items {
						itemMap, itemComposed := evalRowMap(itemObj, i)
						rowLookup := func(k string) string {
							if v, has := itemMap[k]; has {
								return v
							}
							if _, isRowSpec := sec.ItemVars[k]; !isRowSpec {
								if fv, hasF := itemObj[k]; hasF {
									return ScalarToString(fv)
								}
							}
							return lookup(k)
						}
						if sec.RequireItemVar != "" && strings.TrimSpace(rowLookup(sec.RequireItemVar)) == "" {
							continue
						}
						numberRow(itemMap)
						for _, lv := range sec.CollectLinkVars {
							pushSectionLinkVar(sec.ItemVars, lv, rowLookup)
						}
						if len(sec.RecordFields) > 0 || len(sec.RecordTypes) > 0 {
							if rec := buildRecordWithOpts(sec.RecordFields, sec.RecordTypes, sec.KeepEmptyRecordFields, rowLookup, itemObj, input.URL, opts); rec != nil {
								collectedRecords = append(collectedRecords, rec)
							}
						}
						blockText := isMarkdownFormattedVar(nil, sec.ItemVars, sec.RequireItemVar)
						if blockText {
							indent := strings.Repeat(" ", len(formatItemTemplateLine(sec.ListStyle, "", len(gLines)+1, "")))
							itemMap[sec.RequireItemVar] = indentMarkdownInListItem(rowLookup(sec.RequireItemVar), indent)
						}
						rendered := expandSafeMarkdownTemplate(sec.ItemTemplate, rowLookup, func(k string) bool {
							if blockText && k == sec.RequireItemVar {
								return true
							}
							if _, has := itemMap[k]; has {
								return itemComposed[k]
							}
							return isTopComposed(k)
						})
						gLines = append(gLines, formatItemTemplateLine(sec.ListStyle, "", len(gLines)+1, rendered))
						totalEmittedRows++
						lastEmittedRow = itemObj
					}
					if len(gLines) > 0 {
						if grpH == "" {
							groupBlocks = append(groupBlocks, strings.Join(gLines, "\n"))
						} else if sec.GroupBy.CompactHeading {
							groupBlocks = append(groupBlocks, "### "+grpH+"\n"+strings.Join(gLines, "\n"))
						} else {
							groupBlocks = append(groupBlocks, "### "+grpH+"\n\n"+strings.Join(gLines, "\n"))
						}
					}
				}
			}
			if (h != "" && len(groupBlocks) > 1) || (h == "" && len(groupBlocks) > 0) {
				renderedSections = append(renderedSections, strings.Join(groupBlocks, "\n\n"))
			}
			continue
		}

		if len(sec.Columns) > 0 {
			headers := make([]string, len(sec.Columns))
			colEmpty := make([]*string, len(sec.Columns))
			for i, col := range sec.Columns {
				headers[i] = col.Header
				colEmpty[i] = col.EmptyValue
			}
			rows, _ := renderTableRows(sliced)
			if sec.LimitAfterRequire {
				// P20: the section's pre-limit count is the rows that passed requireItemVar.
				totalPreLimitRows += keptRows - rawSourceLen
			}
			if len(rows) == 0 {
				if sec.FailIfEmptyRows && !limitFromVarZero {
					return nil, false
				}
				continue
			}
			h := resolveHeading(map[string]string{"count": strconv.Itoa(len(rawArr)), "shownCount": strconv.Itoa(len(rows))})
			tbl := formatGFMTableSep(headers, rows, colEmpty, sec.TableSeparator)
			if h != "" {
				renderedSections = append(renderedSections, fmt.Sprintf("## %s\n\n%s", h, tbl))
			} else {
				renderedSections = append(renderedSections, tbl)
			}
			continue
		}

		if sec.SubsectionsArrayPath != "" {
			for i, itemObj := range sliced {
				itemMap, _ := evalRowMap(itemObj, i)
				rowLookup := func(k string) string {
					if v, has := itemMap[k]; has {
						return v
					}
					if _, isRowSpec := sec.ItemVars[k]; !isRowSpec {
						if fv, hasF := itemObj[k]; hasF {
							return ScalarToString(fv)
						}
					}
					return lookup(k)
				}
				if sec.RequireItemVar != "" && strings.TrimSpace(rowLookup(sec.RequireItemVar)) == "" {
					continue
				}
				headTpl := sec.SubsectionHeadingTemplate
				if sec.SubsectionAltWhenVar != "" && rowLookup(sec.SubsectionAltWhenVar) != "" && sec.SubsectionAltHeadingTemplate != "" {
					headTpl = sec.SubsectionAltHeadingTemplate
				}
				subH := escapeMarkdownBrackets(sanitizeMetaField(expandPlainTemplate(headTpl, rowLookup), opts.Sanitizer))
				if len(sec.SubsectionSubkeys) > 0 {
					var subLines []string
					if subH != "" {
						subLines = append(subLines, "## "+subH)
					}
					for _, sk := range sec.SubsectionSubkeys {
						rawV := itemObj[sk]
						txt := ""
						if a, isA := rawV.([]any); isA && len(a) > 0 {
							txt = strings.TrimSpace(ScalarToString(a[0]))
						} else if s, isS := rawV.(string); isS {
							txt = strings.TrimSpace(s)
						}
						if txt != "" {
							subLines = append(subLines, "### "+strings.ReplaceAll(sk, "_", " ")+"\n\n"+escapeMarkdownBrackets(sliceUTF16UnitsMax(txt, 1200)))
						}
					}
					if len(subLines) > 1 {
						renderedSections = append(renderedSections, strings.Join(subLines, "\n\n"))
					}
				} else if sec.SubsectionBodyVar != "" {
					bodyVal := strings.TrimSpace(rowLookup(sec.SubsectionBodyVar))
					if bodyVal != "" {
						if !isMarkdownFormattedVar(spec.Vars, sec.ItemVars, sec.SubsectionBodyVar) {
							bodyVal = escapeMarkdownBrackets(bodyVal)
						}
						if subH != "" {
							renderedSections = append(renderedSections, fmt.Sprintf("## %s\n\n%s", subH, bodyVal))
						} else {
							renderedSections = append(renderedSections, bodyVal)
						}
					}
				}
			}
			continue
		}

		if sec.ItemBlockTemplate != "" {
			h := resolveHeading(map[string]string{"count": strconv.Itoa(len(rawArr))})
			partSep := "\n"
			if strings.Contains(sec.ItemBlockTemplate, "\n\n") {
				partSep = "\n\n"
			}
			rawParts := strings.Split(sec.ItemBlockTemplate, partSep)
			var itemBlocks []string
			for i, itemObj := range sliced {
				itemMap, itemComposed := evalRowMap(itemObj, i)
				baseRowLookup := func(k string) string {
					if v, has := itemMap[k]; has {
						return v
					}
					if _, isRowSpec := sec.ItemVars[k]; !isRowSpec {
						if fv, hasF := itemObj[k]; hasF {
							return ScalarToString(fv)
						}
					}
					return lookup(k)
				}
				if sec.RequireItemVar != "" && strings.TrimSpace(baseRowLookup(sec.RequireItemVar)) == "" {
					continue
				}
				if sec.LimitAfterRequire {
					// P20: `limit` / `limitVar` caps the blocks that passed requireItemVar.
					keptRows++
					if keptRows > keepLimit {
						continue
					}
				}
				numberRow(itemMap)
				isRowComp := func(k string) bool {
					if _, has := itemMap[k]; has {
						return itemComposed[k]
					}
					return isTopComposed(k)
				}
				for _, lv := range sec.CollectLinkVars {
					pushSectionLinkVar(sec.ItemVars, lv, baseRowLookup)
				}
				if len(sec.RecordFields) > 0 || len(sec.RecordTypes) > 0 {
					if rec := buildRecordWithOpts(sec.RecordFields, sec.RecordTypes, sec.KeepEmptyRecordFields, baseRowLookup, itemObj, input.URL, opts); rec != nil {
						collectedRecords = append(collectedRecords, rec)
					}
				}
				var renderedParts []string
				for _, seg := range rawParts {
					trimSeg := strings.TrimSpace(seg)
					if trimSeg == "" {
						continue
					}
					var expanded string
					if strings.HasPrefix(trimSeg, "{") && strings.HasSuffix(trimSeg, "}") && strings.Count(trimSeg, "{") == 1 {
						vn := trimSeg[1 : len(trimSeg)-1]
						rawVal := strings.TrimSpace(baseRowLookup(vn))
						if rawVal != "" {
							if isRowComp(vn) || isMarkdownFormattedVar(spec.Vars, sec.ItemVars, vn) {
								expanded = rawVal
							} else {
								expanded = escapeMarkdownBlock(rawVal)
							}
						}
					} else {
						expanded = strings.TrimSpace(expandSafeMarkdownTemplate(seg, baseRowLookup, isRowComp))
					}
					if expanded != "" {
						renderedParts = append(renderedParts, expanded)
					}
				}
				if len(renderedParts) > 0 {
					itemBlocks = append(itemBlocks, strings.Join(renderedParts, partSep))
					totalEmittedRows++
					lastEmittedRow = itemObj
				}
			}
			if sec.LimitAfterRequire {
				// P20: the section's pre-limit count is the blocks that passed requireItemVar.
				totalPreLimitRows += keptRows - rawSourceLen
			}
			if len(itemBlocks) == 0 {
				if sec.FailIfEmptyRows && !limitFromVarZero {
					return nil, false
				}
				continue
			}
			joinedItems := strings.Join(itemBlocks, "\n\n")
			if h != "" {
				renderedSections = append(renderedSections, "## "+h+"\n\n"+joinedItems)
			} else {
				renderedSections = append(renderedSections, joinedItems)
			}
			continue
		}

		if sec.ItemTemplate != "" {
			maxInd := sec.MaxIndent
			if maxInd <= 0 {
				maxInd = 6
			}
			h := resolveHeading(map[string]string{"count": strconv.Itoa(len(rawArr))})
			var itemLines []string
			for i, itemObj := range sliced {
				itemMap, itemComposed := evalRowMap(itemObj, i)
				baseRowLookup := func(k string) string {
					if v, has := itemMap[k]; has {
						return v
					}
					if _, isRowSpec := sec.ItemVars[k]; !isRowSpec {
						if fv, hasF := itemObj[k]; hasF {
							return ScalarToString(fv)
						}
					}
					return lookup(k)
				}
				if sec.RequireItemVar != "" && strings.TrimSpace(baseRowLookup(sec.RequireItemVar)) == "" {
					continue
				}
				numberRow(itemMap)
				for _, lv := range sec.CollectLinkVars {
					pushSectionLinkVar(sec.ItemVars, lv, baseRowLookup)
				}
				if len(sec.RecordFields) > 0 || len(sec.RecordTypes) > 0 {
					if rec := buildRecordWithOpts(sec.RecordFields, sec.RecordTypes, sec.KeepEmptyRecordFields, baseRowLookup, itemObj, input.URL, opts); rec != nil {
						collectedRecords = append(collectedRecords, rec)
					}
				}
				indDepth := 0
				if sec.IndentField != "" {
					if n, okNum := ValueToFloat(GetByDotPath(itemObj, sec.IndentField)); okNum {
						indDepth = int(n) + sec.IndentOffset
						if indDepth < 0 {
							indDepth = 0
						}
						if indDepth > maxInd {
							indDepth = maxInd
						}
					}
				}
				indent := strings.Repeat("  ", indDepth)
				blockText := sec.IndentField != "" && isMarkdownFormattedVar(nil, sec.ItemVars, sec.RequireItemVar)
				if blockText {
					itemMap[sec.RequireItemVar] = indentMarkdownInListItem(baseRowLookup(sec.RequireItemVar), indent+"  ")
				} else if sec.RequireItemVar != "" {
					itemMap[sec.RequireItemVar] = collapseNewlinesWithIndent(baseRowLookup(sec.RequireItemVar), indent+"  ")
				}
				rendered := expandSafeMarkdownTemplate(sec.ItemTemplate, baseRowLookup, func(k string) bool {
					if blockText && k == sec.RequireItemVar {
						return true
					}
					if _, has := itemMap[k]; has {
						return itemComposed[k]
					}
					return isTopComposed(k)
				})
				itemLines = append(itemLines, formatItemTemplateLine(sec.ListStyle, indent, len(itemLines)+1, rendered))
				totalEmittedRows++
				lastEmittedRow = itemObj
			}
			if len(itemLines) > 0 {
				body := strings.Join(itemLines, "\n")
				if h != "" {
					sep := "\n"
					if sec.ListStyle != "" {
						sep = "\n\n"
					}
					renderedSections = append(renderedSections, "## "+h+sep+body)
				} else {
					renderedSections = append(renderedSections, body)
				}
			} else if sec.FailIfEmptyRows {
				return nil, false
			}
			continue
		}

		if isRecordOnlySection {
			keptRecs := 0
			for i, itemObj := range rawArr {
				if origLim > 0 && keptRecs >= origLim {
					break
				}
				itemMap, _ := evalRowMap(itemObj, i)
				rowLookup := func(k string) string {
					if v, has := itemMap[k]; has {
						return v
					}
					if _, isRowSpec := sec.ItemVars[k]; !isRowSpec {
						if fv, hasF := itemObj[k]; hasF {
							return ScalarToString(fv)
						}
					}
					return lookup(k)
				}
				if sec.RequireItemVar != "" && strings.TrimSpace(rowLookup(sec.RequireItemVar)) == "" {
					continue
				}
				for _, lv := range sec.CollectLinkVars {
					pushSectionLinkVar(sec.ItemVars, lv, rowLookup)
				}
				if rec := buildRecordWithOpts(sec.RecordFields, sec.RecordTypes, sec.KeepEmptyRecordFields, rowLookup, itemObj, input.URL, opts); rec != nil {
					collectedRecords = append(collectedRecords, rec)
					keptRecs++
				}
			}
		}
	}
	flushEmptyRecord()

	if (len(emit.RecordFields) > 0 || len(emit.RecordTypes) > 0) && len(collectedRecords) == 0 {
		if rec := buildRecordWithOpts(emit.RecordFields, emit.RecordTypes, emit.KeepEmptyRecordFields, lookup, rootObj, input.URL, opts); rec != nil {
			collectedRecords = append(collectedRecords, rec)
		}
	}

	var pagDoc Document
	pagDoc.Records = collectedRecords
	if emit.Pagination != nil {
		applyPaginationMeta(&pagDoc, emit.Pagination, rootObj, totalEmittedRows, totalPreLimitRows, lastEmittedRow, lookup)
		if pagDoc.Returned != nil {
			resolved["_returned"] = strconv.Itoa(*pagDoc.Returned)
		} else if pagDoc.Pagination != nil {
			resolved["_returned"] = strconv.Itoa(pagDoc.Pagination.Returned)
		}
		if pagDoc.Total != nil {
			resolved["_total"] = strconv.Itoa(*pagDoc.Total)
		}
		if pagDoc.NextCursor != "" {
			resolved["_nextCursor"] = pagDoc.NextCursor
		}
	} else {
		retCount := totalEmittedRows
		if retCount == 0 && len(collectedRecords) > 0 {
			retCount = len(collectedRecords)
		}
		resolved["_returned"] = strconv.Itoa(retCount)
		if totalPreLimitRows > 0 {
			resolved["_total"] = strconv.Itoa(totalPreLimitRows)
		}
	}
	if strings.Contains(title, "{_returned}") || strings.Contains(title, "{_total}") {
		title = strings.ReplaceAll(title, "{_returned}", resolved["_returned"])
		title = strings.ReplaceAll(title, "{_total}", resolved["_total"])
		title = sanitizeMetaField(title, opts.Sanitizer)
	}
	// P16: the H1 text, when emit.headingTemplate expands to something other than empty.
	heading := title
	if emit.HeadingTemplate != "" {
		h := expandPlainTemplate(emit.HeadingTemplate, titleLookup)
		h = strings.ReplaceAll(h, "{_returned}", resolved["_returned"])
		h = strings.ReplaceAll(h, "{_total}", resolved["_total"])
		if h = sanitizeMetaField(h, opts.Sanitizer); h != "" {
			heading = h
		}
	}

	var metaParts []string
	for _, ml := range emit.MetaLine {
		if ml.WhenVar != "" && lookup(ml.WhenVar) == "" {
			continue
		}
		if ml.UnlessVar != "" && lookup(ml.UnlessVar) != "" {
			continue
		}
		rendered := expandInline(ml.Template)
		if rendered != "" {
			if ml.Label != "" {
				if ml.ColonInsideBold {
					metaParts = append(metaParts, fmt.Sprintf("**%s:** %s", ml.Label, rendered))
				} else {
					metaParts = append(metaParts, fmt.Sprintf("**%s**: %s", ml.Label, rendered))
				}
			} else {
				metaParts = append(metaParts, rendered)
			}
		}
	}

	var bulletLines []string
	for _, b := range emit.Bullets {
		if b.WhenVar != "" && lookup(b.WhenVar) == "" {
			continue
		}
		if b.UnlessVar != "" && lookup(b.UnlessVar) != "" {
			continue
		}
		rendered := expandInline(b.Template)
		if rendered != "" {
			if b.Label != "" {
				if b.ColonInsideBold {
					bulletLines = append(bulletLines, fmt.Sprintf("- **%s:** %s", b.Label, rendered))
				} else {
					bulletLines = append(bulletLines, fmt.Sprintf("- **%s**: %s", b.Label, rendered))
				}
			} else {
				bulletLines = append(bulletLines, "- "+rendered)
			}
		}
	}
	if emit.ObjectLinksPath != "" {
		if linksObj, okObj := GetByDotPath(rootObj, emit.ObjectLinksPath).(map[string]any); okObj {
			ordered := orderedKeysFor(emit.ObjectLinksPath)
			if len(ordered) > 50 {
				ordered = ordered[:50]
			}
			for _, label := range ordered {
				rawHref, isStr := linksObj[label].(string)
				href := strings.TrimSpace(rawHref)
				if isStr && isSafePublicHTTPSURL(href, opts.Sanitizer) {
					bulletLines = append(bulletLines, fmt.Sprintf("- **%s**: %s", escapeMarkdownBrackets(sanitizeMetaField(label, opts.Sanitizer)), sanitizeLinkURLVal(href)))
				}
			}
		}
	}
	bulletSep := "\n"
	if emit.BulletsAsBlocks {
		bulletSep = "\n\n"
	}

	if spec.Guard != nil && len(spec.Guard.RequireBulletsOrVars) > 0 && len(bulletLines) == 0 {
		hasAnyVar := false
		for _, v := range spec.Guard.RequireBulletsOrVars {
			if strings.TrimSpace(lookup(v)) != "" {
				hasAnyVar = true
				break
			}
		}
		if !hasAnyVar {
			return nil, false
		}
	}

	blockquote := ""
	if emit.BlockquoteTemplate != "" && (emit.BlockquoteWhenVar == "" || lookup(emit.BlockquoteWhenVar) != "") {
		blockquote = expandInline(emit.BlockquoteTemplate)
	}
	metaItalic := ""
	if emit.MetaItalicTemplate != "" && (emit.MetaItalicWhenVar == "" || lookup(emit.MetaItalicWhenVar) != "") {
		if mi := strings.ReplaceAll(expandInline(emit.MetaItalicTemplate), "*", `\*`); mi != "" {
			metaItalic = "*" + mi + "*"
		}
	}
	footerItalic := ""
	if emit.FooterItalicTemplate != "" && (emit.FooterItalicWhenVar == "" || lookup(emit.FooterItalicWhenVar) != "") {
		rawFooter := expandInline(emit.FooterItalicTemplate)
		footerItalic = footerItalicReplacer.Replace(rawFooter)
	}

	intro := ""
	if emit.IntroVar != "" {
		intro = strings.TrimSpace(lookup(emit.IntroVar))
		if intro != "" && !isTopComposed(emit.IntroVar) && !isMarkdownFormattedVar(spec.Vars, nil, emit.IntroVar) {
			intro = escapeMarkdownBlock(intro)
		}
	}

	bodyText := ""
	if emit.BodyVar != "" {
		bodyText = strings.TrimSpace(lookup(emit.BodyVar))
		if bodyText != "" && !isTopComposed(emit.BodyVar) {
			if isTopPlainText(emit.BodyVar) {
				bodyText = escapePlainTextPreservingNewlines(bodyText)
			}
		}
	}

	var kvBlocks []string
	for _, kvt := range emit.KVTables {
		if renderedKV := renderKVTableBlock(kvt, rootObj, orderedKeysFor, lookup, opts.Sanitizer); renderedKV != "" {
			kvBlocks = append(kvBlocks, renderedKV)
		}
	}

	// Assemble top-level Markdown blocks according to `BlockOrder`.
	var blocks []string
	if emit.BlockOrder == "dom" {
		bodyStartsH1 := strings.HasPrefix(bodyText, "# ")
		h1Line := ""
		if heading != "" {
			h1Line = "# " + escapeUnescapedMarkdownBrackets(heading)
		}
		if blockquote != "" {
			if bodyStartsH1 {
				blocks = append(blocks, blockquote)
			} else {
				if h1Line != "" {
					blocks = append(blocks, h1Line)
				}
				blocks = append(blocks, blockquote)
			}
		} else if h1Line != "" {
			blocks = append(blocks, h1Line)
		}
		if len(metaParts) > 0 {
			joinedMeta := strings.Join(metaParts, " · ")
			if emit.MetaLineItalic {
				blocks = append(blocks, "*"+joinedMeta+"*")
			} else {
				blocks = append(blocks, joinedMeta)
			}
		}
		if metaItalic != "" {
			blocks = append(blocks, metaItalic)
		}
		if intro != "" {
			blocks = append(blocks, intro)
		}
		if len(bulletLines) > 0 {
			blocks = append(blocks, strings.Join(bulletLines, bulletSep))
		}
		blocks = append(blocks, kvBlocks...)
		if bodyText != "" {
			if emit.BodyFallbackHeading != "" && !strings.HasPrefix(bodyText, "#") {
				blocks = append(blocks, "## "+emit.BodyFallbackHeading+"\n\n"+bodyText)
			} else {
				blocks = append(blocks, bodyText)
			}
		}
		blocks = append(blocks, renderedSections...)
		if footerItalic != "" {
			blocks = append(blocks, "*"+footerItalic+"*")
		}
		if emit.AppendCurrentMdDelta != nil && s1.htmlCtx != nil {
			if curMD := s1.htmlCtx.getMD(); curMD != "" {
				baseLen := 0
				if emit.AppendCurrentMdDelta.BaseVar != "" {
					baseLen = len(lookup(emit.AppendCurrentMdDelta.BaseVar))
				}
				if len(curMD) > baseLen+emit.AppendCurrentMdDelta.MinExtraChars {
					if delta := strings.TrimSpace(stripLeadingMarkdownH1(curMD)); delta != "" {
						blocks = append(blocks, delta)
					}
				}
			}
		}
		if len(blocks) == 0 || (len(blocks) == 1 && h1Line != "" && blocks[0] == h1Line) {
			return nil, false
		}
	} else {
		onlyBodyAlreadyTitled := bodyText != "" && strings.HasPrefix(bodyText, "# ") &&
			len(metaParts) == 0 && blockquote == "" && intro == "" && len(bulletLines) == 0 && len(kvBlocks) == 0 && len(renderedSections) == 0
		if !onlyBodyAlreadyTitled && heading != "" {
			blocks = append(blocks, "# "+escapeUnescapedMarkdownBrackets(heading))
		}
		if len(metaParts) > 0 {
			joinedMeta := strings.Join(metaParts, " · ")
			if emit.MetaLineItalic {
				blocks = append(blocks, "*"+joinedMeta+"*")
			} else {
				blocks = append(blocks, joinedMeta)
			}
		}
		if metaItalic != "" {
			blocks = append(blocks, metaItalic)
		}
		if blockquote != "" {
			blocks = append(blocks, blockquote)
		}
		if intro != "" {
			blocks = append(blocks, intro)
		}
		if len(bulletLines) > 0 {
			blocks = append(blocks, strings.Join(bulletLines, bulletSep))
		}
		blocks = append(blocks, kvBlocks...)
		if bodyText != "" {
			if emit.BodyFallbackHeading != "" && !strings.HasPrefix(bodyText, "#") {
				blocks = append(blocks, "## "+emit.BodyFallbackHeading+"\n\n"+bodyText)
			} else {
				blocks = append(blocks, bodyText)
			}
		}
		if footerItalic != "" {
			blocks = append(blocks, "*"+footerItalic+"*")
		}
		blocks = append(blocks, renderedSections...)
	}

	if emit.PreserveBodyLinksFromVar != "" && s1.htmlCtx != nil {
		for _, l := range s1.htmlCtx.bodyLinksByVar[emit.PreserveBodyLinksFromVar] {
			pushLink(l)
		}
	}
	for _, l := range s1.varLinks {
		pushLink(l)
	}
	for _, lv := range emit.LinksVars {
		got := lookup(lv)
		// P5: a var that joins an `each` or a `[*]` fan-out contributes each joined item as its own link.
		if vs, has := spec.Vars[lv]; has && vs.Join != "" && (vs.Each != nil || varHasFanOutPath(vs)) {
			for _, item := range strings.Split(got, vs.Join) {
				pushLink(item)
			}
			continue
		}
		pushLink(got)
	}
	for _, lt := range emit.LinkTemplates {
		pushLink(expandPlainTemplate(lt, lookup))
	}

	doc := &Document{
		Title:    title,
		Markdown: strings.Join(blocks, "\n\n"),
		Links:    links,
		Records:  collectedRecords,

		ReplaceLinks: emit.ReplaceLinks,

		Total:      pagDoc.Total,
		Returned:   pagDoc.Returned,
		Truncated:  pagDoc.Truncated,
		NextCursor: pagDoc.NextCursor,
		Pagination: pagDoc.Pagination,
	}
	if emit.DescriptionTemplate != "" {
		doc.Description = expandPlainTemplate(emit.DescriptionTemplate, lookup)
	} else if emit.DescriptionVar != "" {
		doc.Description = lookup(emit.DescriptionVar)
	}
	if emit.AuthorTemplate != "" {
		doc.Author = expandPlainTemplate(emit.AuthorTemplate, lookup)
	} else if emit.AuthorVar != "" {
		doc.Author = lookup(emit.AuthorVar)
	}
	if emit.PublishedTimeVar != "" {
		doc.PublishedTime = lookup(emit.PublishedTimeVar)
	}

	// 7. Mandatory Stage 3 Sanitizer Gate — sole output exit of Execute!
	return sanitizeEmittedDocument(doc, opts.Sanitizer)
}

// ── KV Object Table (`#14`), Table Cell Renderer & Pagination ───────────────────────────────────

func renderKVTableBlock(
	kvt KVTableSpec,
	rootObj map[string]any,
	orderedKeysFor func(string) []string,
	lookup func(string) string,
	hooks *SanitizerHooks,
) string {
	if kvt.WhenVar != "" && lookup(kvt.WhenVar) == "" {
		return ""
	}
	target := any(rootObj)
	if kvt.Path != "" {
		target = GetByDotPath(rootObj, kvt.Path)
	}
	obj, isObj := target.(map[string]any)
	if !isObj || len(obj) == 0 {
		return ""
	}

	var keys []string
	seen := make(map[string]bool)
	for _, ak := range kvt.AllowKeys {
		if _, exists := obj[ak]; exists && !seen[ak] {
			seen[ak] = true
			keys = append(keys, ak)
		}
	}
	if len(kvt.AllowKeys) == 0 || kvt.IncludeRest {
		var rest []string
		if orderedKeysFor != nil {
			rest = orderedKeysFor(kvt.Path)
		}
		if len(rest) == 0 {
			rest = sortedMapKeys(obj)
		}
		for _, rk := range rest {
			if !seen[rk] {
				seen[rk] = true
				keys = append(keys, rk)
			}
		}
	}
	if len(keys) > MaxTableRows {
		keys = keys[:MaxTableRows]
	}

	var rows [][]string
	for _, k := range keys {
		rawV := obj[k]
		if rawV == nil {
			continue
		}
		var valStr string
		if arr, isA := rawV.([]any); isA {
			var parts []string
			for _, el := range arr[:minInt(len(arr), 50)] {
				if s := strings.TrimSpace(ScalarToString(el)); s != "" {
					parts = append(parts, s)
				}
			}
			valStr = strings.Join(parts, ", ")
		} else {
			valStr = strings.TrimSpace(ScalarToString(rawV))
		}
		if valStr == "" {
			continue
		}
		label := kvt.Labels[k]
		if label == "" {
			label = k
		}
		safeKey := escapeMarkdownBrackets(sanitizeMetaField(label, hooks))
		if kvt.BoldKeys {
			safeKey = "**" + safeKey + "**"
		}
		safeVal := escapeMarkdownBrackets(sanitizeMetaField(valStr, hooks))
		rows = append(rows, []string{safeKey, safeVal})
	}
	if len(rows) == 0 {
		return ""
	}
	keyHdr := kvt.KeyHeader
	if keyHdr == "" {
		keyHdr = "Field"
	}
	valHdr := kvt.ValueHeader
	if valHdr == "" {
		valHdr = "Value"
	}
	tbl := formatGFMTable([]string{keyHdr, valHdr}, rows)
	if kvt.Heading != "" {
		h := escapeMarkdownBrackets(sanitizeMetaField(expandPlainTemplate(kvt.Heading, lookup), hooks))
		if h != "" {
			return "## " + h + "\n\n" + tbl
		}
	}
	return tbl
}

func applyPaginationMeta(doc *Document, pag *PaginationSpec, rootObj map[string]any, returnedCount int, preLimitCount int, lastRow map[string]any, lookup func(string) string) {
	ret := returnedCount
	if ret == 0 && len(doc.Records) > 0 {
		ret = len(doc.Records)
	}
	if pag.ReturnedVar != "" && lookup != nil {
		// P7: a computed returned count (e.g. one dataset record whose page also renders a distributions table).
		if rf, ok := ValueToFloat(strings.TrimSpace(lookup(pag.ReturnedVar))); ok && rf >= 0 && rf < 2147483647 {
			ret = int(math.Round(rf))
		}
	}
	doc.Returned = &ret

	hasTotal := false
	tot := 0
	if pag.TotalFromCollection {
		tot = preLimitCount
		if tot < ret {
			tot = ret
		}
		hasTotal = true
	}
	if pag.TotalPath != "" || (pag.TotalVar != "" && lookup != nil) {
		var totalVal any
		if pag.TotalPath != "" {
			totalVal = GetByDotPath(rootObj, pag.TotalPath)
			if arr, isArr := totalVal.([]any); isArr {
				// An array at totalPath contributes its length (e.g. `results` when no count field exists).
				totalVal = len(arr)
			}
		} else if s := strings.TrimSpace(lookup(pag.TotalVar)); s != "" {
			// PRIMITIVES-RFC P2: a computed total (e.g. `math max` over a meta total and `lenOf`).
			totalVal = s
		}
		if tf, ok := ValueToFloat(totalVal); ok && tf >= 0 && !math.IsInf(tf, 0) {
			const maxSafePaginationInt = 2147483647 // cross-arch deterministic ceiling (`amd64` + 32-bit `wasm`)
			var cand int
			if tf >= maxSafePaginationInt {
				cand = maxSafePaginationInt
			} else {
				cand = int(math.Round(tf))
			}
			if !hasTotal || cand > tot {
				tot = cand
				hasTotal = true
			}
		}
	}
	if !hasTotal && pag.DefaultTotal != nil {
		tot = *pag.DefaultTotal
		hasTotal = true
	}
	forceTrunc := pag.TruncatedVar != "" && lookup != nil && strings.TrimSpace(lookup(pag.TruncatedVar)) != ""
	if hasTotal {
		doc.Total = &tot
		trunc := tot > ret || forceTrunc
		if pag.PageSize > 0 {
			// PRIMITIVES-RFC P21: truncated means the total exceeds what one page can hold (or truncatedVar is set).
			trunc = tot > pag.PageSize || ret > pag.PageSize || forceTrunc
		}
		if trunc || !pag.OmitFalseTruncated {
			doc.Truncated = &trunc
		}
	} else if forceTrunc {
		trunc := true
		doc.Truncated = &trunc
	}
	if pag.OmitTruncated {
		doc.Truncated = nil
	}
	if pag.TotalOnly {
		// PRIMITIVES-RFC P9 enabling option: a page that knows its total but reports no returned count
		// (and so no truncation). ValidatePagination rejects the returned/truncation options alongside it.
		doc.Returned = nil
		doc.Truncated = nil
	}
	if pag.OnlyWhenTruncated && (doc.Truncated == nil || !*doc.Truncated) {
		doc.Total = nil
		doc.Returned = nil
		doc.Truncated = nil
		return
	}
	if pag.NextCursorPath != "" {
		doc.NextCursor = sanitizeMetaField(ScalarToString(GetByDotPath(rootObj, pag.NextCursorPath)), nil)
	} else if pag.NextCursorVar != "" && lookup != nil {
		doc.NextCursor = sanitizeMetaField(strings.TrimSpace(lookup(pag.NextCursorVar)), nil)
	} else if doc.Truncated != nil && *doc.Truncated {
		switch pag.CursorMode {
		case "id":
			if lastRow != nil && pag.IDField != "" {
				doc.NextCursor = sanitizeMetaField(ScalarToString(GetByDotPath(lastRow, pag.IDField)), nil)
			}
		case "offset":
			doc.NextCursor = strconv.Itoa(ret)
		}
	}
	if pi := pag.PageInfo; pi != nil {
		isTrunc := doc.Truncated != nil && *doc.Truncated
		if !pi.OnlyWhenTruncated || isTrunc {
			page := 1
			if pi.PageVar != "" && lookup != nil {
				if pf, ok := ValueToFloat(strings.TrimSpace(lookup(pi.PageVar))); ok && pf >= 1 && pf <= 1_000_000 {
					page = int(math.Round(pf))
				}
			}
			limit := pi.Limit
			if pi.LimitVar != "" && lookup != nil {
				if lf, ok := ValueToFloat(strings.TrimSpace(lookup(pi.LimitVar))); ok && lf >= 1 && lf <= MaxCollectionItems {
					limit = int(math.Round(lf))
				}
			}
			nextURL := ""
			if pi.NextURLVar != "" && lookup != nil {
				nextURL = strings.TrimSpace(lookup(pi.NextURLVar))
			}
			doc.Pagination = &PagePagination{
				Page:     page,
				Returned: ret,
				Limit:    limit,
				HasMore:  isTrunc || nextURL != "",
				NextURL:  nextURL,
			}
		}
		if !hasTotal && !forceTrunc && pag.NextCursorPath == "" && pag.NextCursorVar == "" && pag.CursorMode == "" {
			doc.Returned = nil
		}
	}
}

func cellEmptyDefault(col TableColumnSpec) string {
	if col.EmptyValue != nil {
		return *col.EmptyValue
	}
	return "-"
}

func renderTableColumnCell(itemObj map[string]any, col TableColumnSpec, lookup func(string) string, isComposedVar func(string) bool, hooks *SanitizerHooks) string {
	emptyStr := cellEmptyDefault(col)
	if col.Template != "" {
		if col.Code {
			rendered := stripInvisibleSmugglingChars(strings.TrimSpace(expandPlainTemplate(col.Template, func(k string) string {
				if isComposedVar != nil && isComposedVar(k) {
					return unescapeMarkdownInCode(lookup(k))
				}
				return lookup(k)
			})))
			if rendered == "" {
				return emptyStr
			}
			return "`" + sanitizeInlineCodeVal(rendered) + "`"
		}
		if col.StrictHTTPSLink && strings.HasPrefix(col.Template, "[{") && strings.HasSuffix(col.Template, "})") {
			mid := strings.Index(col.Template, "}]({")
			if mid > 2 && strings.Index(col.Template[mid+4:], "}") == len(col.Template)-(mid+4)-2 {
				labelVar := col.Template[2:mid]
				urlVar := col.Template[mid+4 : len(col.Template)-2]
				lTxt := escapeUnescapedMarkdownBrackets(strings.TrimSpace(lookup(labelVar)))
				uTxt := strings.TrimSpace(lookup(urlVar))
				if isSafePublicHTTPSURL(uTxt, hooks) {
					cell := "[" + lTxt + "](" + sanitizeLinkURLVal(uTxt) + ")"
					if cell == "" {
						return emptyStr
					}
					return cell
				}
				if lTxt == "" {
					return emptyStr
				}
				return lTxt
			}
		}
		rendered := stripInvisibleSmugglingChars(strings.TrimSpace(expandSafeMarkdownTemplate(col.Template, lookup, isComposedVar)))
		if rendered == "" {
			return emptyStr
		}
		return rendered
	}
	if col.Format == "paired_percent" {
		outcomes := parseJSONStringArrayField(itemObj[col.OutcomesField], col.DefaultOutcomes)
		prices := parseJSONFloatArrayField(itemObj[col.PricesField])
		parts := make([]string, 0, len(outcomes))
		for idx, o := range outcomes {
			safeOutcome := escapeMarkdownBrackets(sanitizeMetaField(o, hooks))
			if safeOutcome == "" {
				safeOutcome = "-"
			}
			if idx < len(prices) && !math.IsNaN(prices[idx]) && !math.IsInf(prices[idx], 0) {
				parts = append(parts, fmt.Sprintf("%s: %.1f%%", safeOutcome, prices[idx]*100.0))
			} else {
				parts = append(parts, safeOutcome)
			}
		}
		if len(parts) == 0 {
			return emptyStr
		}
		return strings.Join(parts, " · ")
	}

	val := ""
	for _, p := range col.Paths {
		raw := GetByDotPath(itemObj, p)
		if raw != nil && PathHasFanOut(p) {
			raw = FirstNonEmptyPathValue(raw) // P5: a fan-out in a column path yields its first non-empty value
		}
		if raw == nil {
			continue
		}
		switch col.Format {
		case "raw_scalar":
			if jn, isJN := raw.(json.Number); isJN {
				val = strings.TrimSpace(jn.String())
			} else {
				val = strings.TrimSpace(ScalarToString(raw))
			}
		case "usd_compact":
			val = formatUSDCompact(raw)
		case "int_comma":
			if f, ok := ValueToFloat(raw); ok {
				if n, okI := safeRoundInt64(f); okI {
					val = formatIntComma(n)
				} else {
					zeroDec := 0
					val = FormatNumberValue(f, &NumberFormatSpec{Decimals: &zeroDec, ThousandsSep: ","})
				}
			}
		case "bytes_human":
			val = formatBytesLegacyHuman(raw)
		case "epoch_ms_date":
			if f, ok := ValueToFloat(raw); ok && f > 0 {
				val = FormatDateValue(f, &DateFormatSpec{EpochUnit: "ms", Output: "isoDate"})
			}
		case "strip_tags":
			val = stripTagsInlineLinear(ScalarToString(raw))
		default:
			val = strings.TrimSpace(ScalarToString(raw))
		}
		if val != "" {
			break
		}
	}
	if col.StripPrefix != "" && len(val) >= len(col.StripPrefix) && strings.EqualFold(val[:len(col.StripPrefix)], col.StripPrefix) {
		val = val[len(col.StripPrefix):]
	}
	if val == "" && col.FallbackVar != "" {
		val = strings.TrimSpace(lookup(col.FallbackVar))
	}
	val = stripInvisibleSmugglingChars(val)
	if col.SliceMax > 0 && val != "" {
		val = sliceUTF16UnitsMax(val, col.SliceMax)
	}
	if val == "" {
		return emptyStr
	}
	if col.Code {
		return "`" + sanitizeInlineCodeVal(val) + "`"
	}
	return escapeMarkdownBrackets(val)
}

func parseJSONStringArrayField(raw any, fallback []string) []string {
	v := raw
	if s, isStr := raw.(string); isStr {
		if dec, ok := decodeBoundedJSON([]byte(s), MaxParseJSONBytes, MaxParseJSONDepth, MaxParseJSONKeys); ok {
			v = dec
		}
	}
	if arr, isArr := v.([]any); isArr {
		capLen := minInt(len(arr), 50)
		out := make([]string, 0, capLen)
		for _, el := range arr[:capLen] {
			out = append(out, ScalarToString(el))
		}
		return out
	}
	return append([]string(nil), fallback...)
}

func parseJSONFloatArrayField(raw any) []float64 {
	v := raw
	if s, isStr := raw.(string); isStr {
		if dec, ok := decodeBoundedJSON([]byte(s), MaxParseJSONBytes, MaxParseJSONDepth, MaxParseJSONKeys); ok {
			v = dec
		}
	}
	if arr, isArr := v.([]any); isArr {
		capLen := minInt(len(arr), 50)
		out := make([]float64, capLen)
		for i, el := range arr[:capLen] {
			if f, ok := ValueToFloat(el); ok {
				out[i] = f
			} else {
				out[i] = math.NaN()
			}
		}
		return out
	}
	return nil
}

func checkVarMarkdownFormatted(topVars, itemVars map[string]VarSpec, varName string, depth int) bool {
	if varName == "" || depth > 4 {
		return false
	}
	spec, ok := itemVars[varName]
	if !ok {
		spec, ok = topVars[varName]
	}
	if !ok {
		return false
	}
	if spec.MarkdownFormatted || spec.Format == "html_to_md" || spec.Format == "se_markdown" || len(spec.CSSHTMLToMd) > 0 || spec.MainContentMd {
		return true
	}
	for _, st := range spec.Steps {
		if st.Op == "htmlToMd" || (st.Op == "treeText" && st.Mode == "editorjs") || (st.Op == "plainField" && st.Mode != "") {
			return true
		}
	}
	if spec.FallbackVar != "" && checkVarMarkdownFormatted(topVars, itemVars, spec.FallbackVar, depth+1) {
		return true
	}
	if strings.HasPrefix(spec.Template, "{") && strings.HasSuffix(spec.Template, "}") && strings.Count(spec.Template, "{") == 1 {
		inner := spec.Template[1 : len(spec.Template)-1]
		if checkVarMarkdownFormatted(topVars, itemVars, inner, depth+1) {
			return true
		}
	}
	return false
}

// ── Template Expansion & GFM Table / Fence Formatting ───────────────────────────────────────────

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func expandPlainTemplate(tmpl string, lookup func(string) string) string {
	if lookup == nil || strings.IndexByte(tmpl, '{') < 0 {
		return tmpl
	}
	var sb strings.Builder
	sb.Grow(len(tmpl) + 16)
	n := len(tmpl)
	i := 0
	for i < n {
		if tmpl[i] != '{' {
			sb.WriteByte(tmpl[i])
			i++
			continue
		}
		j := i + 1
		for j < n && isIdentChar(tmpl[j]) {
			j++
		}
		if j > i+1 && j < n && tmpl[j] == '}' {
			sb.WriteString(lookup(tmpl[i+1 : j]))
			i = j + 1
		} else {
			sb.WriteByte('{')
			i++
		}
	}
	return sb.String()
}

// inlineCodeValReplacer and markdownBracketReplacer are built once: strings.Replacer is safe for concurrent
// use, and building one per call was the largest single allocation source on table-heavy routes.
var inlineCodeValReplacer = strings.NewReplacer(
	"`", "'",
	"\r", " ",
	"\n", " ",
	"|", "&#124;",
)

func sanitizeInlineCodeVal(val string) string {
	return inlineCodeValReplacer.Replace(val)
}

// unescapeMarkdownInCode undoes the escapes of plainField mode escapeMarkdown for a value that goes into a code span,
// where Markdown shows a backslash or an entity as it is written. An escaped backtick becomes an apostrophe, so page
// text cannot close the span. A bare backtick is one the spec wrote, as in a list joined with "`, `", and stays.
func unescapeMarkdownInCode(val string) string {
	if !strings.ContainsAny(val, "\\&") {
		return val
	}
	return codeSpanUnescaper.Replace(val)
}

var codeSpanUnescaper = strings.NewReplacer(
	"\\`", "'", `\[`, "[", `\]`, "]", `\(`, "(", `\*`, "*", `\_`, "_", `\~`, "~", `\#`, "#",
	"&lt;", "<", "&gt;", ">", "&amp;", "&",
)

func percentEncodeUnsafeURLChars(urlStr string) string {
	needsEncode := false
	for i := 0; i < len(urlStr); i++ {
		switch urlStr[i] {
		case '(', ')', '[', ']', '<', '>', '\\', ' ', '\t', '\r', '\n':
			needsEncode = true
		}
		if needsEncode {
			break
		}
	}
	if !needsEncode {
		return urlStr
	}
	var sb strings.Builder
	sb.Grow(len(urlStr) + 16)
	for i := 0; i < len(urlStr); i++ {
		switch urlStr[i] {
		case '(':
			sb.WriteString("%28")
		case ')':
			sb.WriteString("%29")
		case '[':
			sb.WriteString("%5B")
		case ']':
			sb.WriteString("%5D")
		case '<':
			sb.WriteString("%3C")
		case '>':
			sb.WriteString("%3E")
		case '\\':
			sb.WriteString("%5C")
		case ' ':
			sb.WriteString("%20")
		case '\t':
			sb.WriteString("%09")
		case '\r':
			sb.WriteString("%0D")
		case '\n':
			sb.WriteString("%0A")
		default:
			sb.WriteByte(urlStr[i])
		}
	}
	return sb.String()
}

func sanitizeLinkURLVal(val string) string {
	cleaned := urlWhitespaceReplacer.Replace(strings.TrimSpace(val))
	return percentEncodeUnsafeURLChars(cleaned)
}

func expandSafeMarkdownTemplate(tmpl string, lookup func(string) string, isComposedVar func(string) bool) string {
	var sb strings.Builder
	sb.Grow(len(tmpl) + 16)
	n := len(tmpl)
	i := 0
	for i < n {
		if tmpl[i] == '`' {
			end := strings.IndexByte(tmpl[i+1:], '`')
			if end >= 0 {
				inner := tmpl[i+1 : i+1+end]
				expanded := expandPlainTemplate(inner, func(k string) string {
					v := lookup(k)
					if isComposedVar != nil && isComposedVar(k) {
						return unescapeMarkdownInCode(v)
					}
					return sanitizeInlineCodeVal(v)
				})
				sb.WriteByte('`')
				sb.WriteString(expanded)
				sb.WriteByte('`')
				i += end + 2
				continue
			}
		}
		if tmpl[i] == '[' {
			mid := -1
			for j := i + 1; j < n; j++ {
				if tmpl[j] == '\n' || tmpl[j] == '[' {
					break
				}
				if tmpl[j] == ']' {
					if j+1 < n && tmpl[j+1] == '(' {
						mid = j
					}
					break
				}
			}
			if mid > i {
				closeIdx := -1
				for j := mid + 2; j < n; j++ {
					if tmpl[j] == '\n' || tmpl[j] == '(' || tmpl[j] == '`' {
						break
					}
					if tmpl[j] == ')' {
						closeIdx = j
						break
					}
				}
				if closeIdx > mid+2 {
					labelTpl := tmpl[i+1 : mid]
					urlTpl := tmpl[mid+2 : closeIdx]
					labelVal := strings.TrimSpace(expandSafeMarkdownTemplate(labelTpl, lookup, isComposedVar))
					urlVal := strings.TrimSpace(expandPlainTemplate(urlTpl, func(k string) string {
						return sanitizeLinkURLVal(lookup(k))
					}))
					if (strings.HasPrefix(urlVal, "https://") || strings.HasPrefix(urlVal, "http://")) &&
						!strings.ContainsAny(urlVal, "<>\"' \t\r\n") {
						sb.WriteByte('[')
						sb.WriteString(labelVal)
						sb.WriteString("](")
						sb.WriteString(urlVal)
						sb.WriteByte(')')
					} else {
						sb.WriteString(labelVal)
					}
					i = closeIdx + 1
					continue
				}
			}
		}
		if tmpl[i] == '{' {
			j := i + 1
			for j < n && isIdentChar(tmpl[j]) {
				j++
			}
			if j > i+1 && j < n && tmpl[j] == '}' {
				k := tmpl[i+1 : j]
				val := lookup(k)
				if isComposedVar != nil && isComposedVar(k) {
					sb.WriteString(val)
				} else {
					sb.WriteString(escapeMarkdownBrackets(val))
				}
				i = j + 1
				continue
			}
		}
		sb.WriteByte(tmpl[i])
		i++
	}
	return sb.String()
}

func expandDomPlainSegment(seg string, lookup func(string) string) string {
	var sb strings.Builder
	pos := 0
	for pos < len(seg) {
		openIdx := strings.IndexByte(seg[pos:], '{')
		if openIdx < 0 {
			sb.WriteString(seg[pos:])
			break
		}
		absOpen := pos + openIdx
		closeIdx := strings.IndexByte(seg[absOpen+1:], '}')
		if closeIdx < 0 {
			sb.WriteString(seg[pos:])
			break
		}
		absClose := absOpen + 1 + closeIdx
		sb.WriteString(seg[pos:absOpen])
		name := seg[absOpen+1 : absClose]
		val := lookup(name)
		if absOpen >= 2 && seg[absOpen-2:absOpen] == "](" && absClose+1 < len(seg) && seg[absClose+1] == ')' {
			sb.WriteString(sanitizeLinkURLVal(val))
		} else {
			sb.WriteString(escapeMarkdownBrackets(val))
		}
		pos = absClose + 1
	}
	return lineBreakToSpaceReplacer.Replace(sb.String())
}

func expandDomBulletTemplate(tmpl string, lookup func(string) string) string {
	if !strings.Contains(tmpl, "`") {
		return strings.TrimSpace(expandDomPlainSegment(tmpl, lookup))
	}
	var sb strings.Builder
	n := len(tmpl)
	i := 0
	for i < n {
		if tmpl[i] == '`' {
			end := strings.IndexByte(tmpl[i+1:], '`')
			if end >= 0 {
				inner := tmpl[i+1 : i+1+end]
				expanded := expandPlainTemplate(inner, func(name string) string {
					return sanitizeInlineCodeVal(lookup(name))
				})
				sb.WriteByte('`')
				sb.WriteString(sanitizeInlineCodeVal(expanded))
				sb.WriteByte('`')
				i += end + 2
				continue
			}
		}
		nextTick := strings.IndexByte(tmpl[i:], '`')
		segEnd := n
		if nextTick >= 0 {
			segEnd = i + nextTick
		}
		if segEnd > i {
			sb.WriteString(expandDomPlainSegment(tmpl[i:segEnd], lookup))
			i = segEnd
		} else {
			sb.WriteByte(tmpl[i])
			i++
		}
	}
	return strings.TrimSpace(sb.String())
}

func isBackslashEscapedAt(s string, idx int) bool {
	slashes := 0
	for k := idx - 1; k >= 0 && s[k] == '\\'; k-- {
		slashes++
	}
	return slashes%2 == 1
}

func escapeMarkdownBrackets(val string) string {
	return markdownBracketReplacer.Replace(neutralizeUnsafeMarkdownLinksLinear(val))
}

var markdownBracketReplacer = strings.NewReplacer(
	"\r", " ",
	"\n", " ",
	"](", `\]\(`,
	"[", `\[`,
	"]", `\]`,
)

func escapeUnescapedMarkdownBrackets(val string) string {
	clean := val
	if strings.Contains(clean, "](") || strings.Contains(clean, "]:") || strings.Contains(clean, "//") {
		clean = neutralizeUnsafeMarkdownLinksLinear(clean)
	}
	if !strings.ContainsAny(clean, "\r\n[]") {
		return clean
	}
	var sb strings.Builder
	sb.Grow(len(clean) + 8)
	n := len(clean)
	for i := 0; i < n; i++ {
		c := clean[i]
		if c == '\r' || c == '\n' {
			sb.WriteByte(' ')
			continue
		}
		if c == '[' || c == ']' {
			if !isBackslashEscapedAt(clean, i) {
				sb.WriteByte('\\')
			}
			sb.WriteByte(c)
			if c == ']' && i+1 < n && clean[i+1] == '(' {
				sb.WriteString(`\(`)
				i++
			}
			continue
		}
		sb.WriteByte(c)
	}
	return sb.String()
}

func escapeMarkdownBlock(val string) string {
	out := strings.TrimSpace(escapeMarkdownBrackets(val))
	if strings.HasPrefix(out, "#") {
		out = `\` + out
	}
	return out
}

func escapePlainTextPreservingNewlines(val string) string {
	norm := strings.ReplaceAll(strings.ReplaceAll(val, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(norm, "\n")
	for i, line := range lines {
		escaped := neutralizeUnsafeMarkdownLinksLinear(line)
		escaped = bracketOnlyReplacer.Replace(escaped)
		escaped = strings.ReplaceAll(escaped, "<", "&lt;")
		trimmedLeft := strings.TrimLeft(escaped, " \t")
		if strings.HasPrefix(trimmedLeft, "#") {
			leadingLen := len(escaped) - len(trimmedLeft)
			escaped = escaped[:leadingLen] + `\` + trimmedLeft
		}
		lines[i] = escaped
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// indentMarkdownInListItem places Markdown of several blocks inside a list item: blank lines stay, every other line gets
// indent. A block that cannot start in the middle of a line (a list, a quote, a table) starts after a blank one. Fenced code
// becomes code spans, because the page sanitizer trusts a fence only outside lists.
func indentMarkdownInListItem(md, indent string) string {
	md = strings.TrimSpace(fencesToCodeSpans(strings.ReplaceAll(md, "\r", "")))
	if md == "" {
		return ""
	}
	var out strings.Builder
	out.Grow(len(md) + 64)
	if startsMarkdownBlock(md) {
		out.WriteString("\n\n" + indent)
	}
	for rest, first := md, true; ; first = false {
		line, after, more := strings.Cut(rest, "\n")
		if !first && strings.TrimSpace(line) != "" {
			out.WriteString(indent)
		}
		out.WriteString(line)
		if !more {
			return out.String()
		}
		out.WriteByte('\n')
		rest = after
	}
}

// startsMarkdownBlock reports whether md opens with a list, a quote, a heading or a table.
func startsMarkdownBlock(md string) bool {
	switch md[0] {
	case '>', '#', '|':
		return true
	case '-', '*', '+':
		return len(md) > 1 && md[1] == ' '
	}
	digits := 0
	for digits < len(md) && digits < 10 && md[digits] >= '0' && md[digits] <= '9' {
		digits++
	}
	return digits > 0 && strings.HasPrefix(md[digits:], ". ")
}

func collapseNewlinesWithIndent(s, indent string) string {
	var out strings.Builder
	out.Grow(len(s) + 8)
	prevNL := false
	for i := 0; i < len(s); i++ {
		if s[i] == '\r' {
			continue
		}
		if s[i] == '\n' {
			if !prevNL {
				out.WriteByte('\n')
				out.WriteString(indent)
				prevNL = true
			}
			continue
		}
		prevNL = false
		out.WriteByte(s[i])
	}
	return out.String()
}

func normalizeGFMCell(val string) string {
	clean := stripInvisibleSmugglingChars(val)
	clean = strings.ReplaceAll(clean, "\r", " ")
	clean = strings.ReplaceAll(clean, "\n", " ")
	clean = strings.ReplaceAll(clean, "|", "\\|")
	return strings.Join(strings.Fields(clean), " ")
}

func escapeGFMCellWithEmpty(val string, maxLen int, emptyFallback string) string {
	if maxLen <= 0 {
		maxLen = 180
	}
	clean := normalizeGFMCell(val)
	if clean == "" {
		return emptyFallback
	}
	return CutTableCell(clean, maxLen)
}

func escapeGFMCell(val string, maxLen int) string {
	return escapeGFMCellWithEmpty(val, maxLen, "-")
}

func formatGFMTable(headers []string, rows [][]string) string {
	return formatGFMTableWithEmpty(headers, rows, nil)
}

func formatGFMTableWithEmpty(headers []string, rows [][]string, colEmpty []*string) string {
	return formatGFMTableSep(headers, rows, colEmpty, "")
}

// TableSeparatorCompact renders the header separator row as `|---|---|` instead of the default `| --- | --- |`.
// TableSeparatorCompactTrailingSpace renders `|---|---|` with ` | ` row line endings (`| A | B | `) for legacy GFM byte parity.
const (
	TableSeparatorCompact              = "compact"
	TableSeparatorCompactTrailingSpace = "compactTrailingSpace"
)

// formatGFMTableSep renders a GFM table; `separator` is "", TableSeparatorCompact, or TableSeparatorCompactTrailingSpace.
// A cell longer than 180 characters is cut without breaking its links (CutTableCell).
func formatGFMTableSep(headers []string, rows [][]string, colEmpty []*string, separator string) string {
	if len(headers) == 0 || len(rows) == 0 {
		return ""
	}
	headCells := make([]string, len(headers))
	sepCells := make([]string, len(headers))
	for i, h := range headers {
		headCells[i] = escapeGFMCell(h, 80)
		sepCells[i] = "---"
	}
	rowTail := " |"
	if separator == TableSeparatorCompactTrailingSpace {
		rowTail = " | "
	}
	lines := make([]string, 0, len(rows)+2)
	lines = append(lines, "| "+strings.Join(headCells, " | ")+rowTail)
	if separator == TableSeparatorCompact || separator == TableSeparatorCompactTrailingSpace {
		lines = append(lines, "|"+strings.Join(sepCells, "|")+"|")
	} else {
		lines = append(lines, "| "+strings.Join(sepCells, " | ")+" |")
	}
	for _, r := range rows {
		cells := make([]string, len(headers))
		for i := range headers {
			v := ""
			if i < len(r) {
				v = r[i]
			}
			emptyDef := "-"
			if colEmpty != nil && i < len(colEmpty) && colEmpty[i] != nil {
				emptyDef = escapeGFMCellWithEmpty(*colEmpty[i], 180, "")
			}
			cells[i] = escapeGFMCellWithEmpty(v, 180, emptyDef)
		}
		lines = append(lines, "| "+strings.Join(cells, " | ")+rowTail)
	}
	return strings.Join(lines, "\n")
}

func safeCodeFence(code, lang string) string {
	maxTicks := 2
	run := 0
	for i := 0; i < len(code); i++ {
		if code[i] == '`' {
			run++
			if run > maxTicks {
				maxTicks = run
			}
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", maxTicks+1)
	norm := strings.TrimRight(strings.ReplaceAll(code, "\r\n", "\n"), " \t\n")
	return fence + lang + "\n" + norm + "\n" + fence
}

var codeFenceLangMap = map[string]string{
	"ts": "ts", "tsx": "tsx", "js": "js", "jsx": "jsx", "mjs": "js", "cjs": "js",
	"py": "python", "go": "go", "rs": "rust", "rb": "ruby", "java": "java", "kt": "kotlin",
	"swift": "swift", "c": "c", "h": "c", "cpp": "cpp", "hpp": "cpp", "cs": "csharp",
	"php": "php", "sh": "bash", "bash": "bash", "zsh": "zsh", "ps1": "powershell",
	"yaml": "yaml", "yml": "yaml", "toml": "toml", "json": "json", "sql": "sql",
	"graphql": "graphql", "proto": "protobuf", "tf": "hcl", "hcl": "hcl", "nix": "nix",
	"zig": "zig", "lua": "lua", "ex": "elixir", "exs": "elixir", "erl": "erlang",
	"css": "css", "scss": "scss", "html": "html", "xml": "xml",
}

func detectFenceLang(filePath string) (string, bool) {
	base := filePath
	if idx := strings.LastIndexByte(filePath, '/'); idx >= 0 {
		base = filePath[idx+1:]
	}
	lower := asciiLowerString(base)
	if lower == "dockerfile" || strings.HasPrefix(lower, "dockerfile.") {
		return "dockerfile", false
	}
	if lower == "makefile" || lower == "gnumakefile" {
		return "makefile", false
	}
	dot := strings.LastIndexByte(lower, '.')
	if dot < 0 || dot == len(lower)-1 {
		return "", false
	}
	ext := lower[dot+1:]
	if ext == "md" || ext == "mdx" || ext == "markdown" {
		return "markdown", true
	}
	if mapped, ok := codeFenceLangMap[ext]; ok {
		return mapped, false
	}
	if len(ext) > 32 {
		return "", false
	}
	for i := 0; i < len(ext); i++ {
		c := ext[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '+') {
			return "", false
		}
	}
	return ext, false
}

func firstMarkdownH1(s string) string {
	pos := 0
	for pos < len(s) {
		if pos == 0 && strings.HasPrefix(s, "# ") {
			nl := strings.IndexByte(s[2:], '\n')
			lineRest := s[2:]
			if nl >= 0 {
				lineRest = lineRest[:nl]
			}
			if h := strings.TrimSpace(lineRest); h != "" {
				return h
			}
		}
		rel := strings.Index(s[pos:], "\n# ")
		if rel < 0 {
			return ""
		}
		start := pos + rel + 3
		nl := strings.IndexByte(s[start:], '\n')
		lineRest := s[start:]
		if nl >= 0 {
			lineRest = lineRest[:nl]
		}
		if h := strings.TrimSpace(lineRest); h != "" {
			return h
		}
		pos = start
	}
	return ""
}

// convertMarkdownBodyHTML runs the host's ConvertMarkdownHTML hook over a Markdown document body (README / model
// card), turning embedded raw HTML into Markdown before the route's Markdown sanitizer escapes what is left.
func convertMarkdownBodyHTML(md string, hooks *SanitizerHooks) string {
	if hooks == nil || hooks.ConvertMarkdownHTML == nil {
		return md
	}
	return hooks.ConvertMarkdownHTML(md)
}

func formatYAMLFrontmatterCard(rawMd, fallbackTitle string, hooks *SanitizerHooks) *Document {
	norm := strings.ReplaceAll(rawMd, "\r\n", "\n")
	if !strings.HasPrefix(norm, "---\n") {
		norm = convertMarkdownBodyHTML(norm, hooks)
		title := firstMarkdownH1(norm)
		if title == "" {
			title = fallbackTitle
		}
		trimmed := strings.TrimSpace(norm)
		md := trimmed
		if !strings.HasPrefix(trimmed, "# ") {
			md = "# " + escapeMarkdownBrackets(sanitizeMetaField(title, hooks)) + "\n\n" + trimmed
		}
		return &Document{Title: truncateRunesMax(sanitizeMetaField(title, hooks), 512), Markdown: md}
	}

	windowEnd := minInt(len(norm), 8012)
	closeRel := strings.Index(norm[4:windowEnd], "\n---\n")
	if closeRel < 0 {
		norm = convertMarkdownBodyHTML(norm, hooks)
		title := firstMarkdownH1(norm)
		if title == "" {
			title = fallbackTitle
		}
		trimmed := strings.TrimSpace(norm)
		md := trimmed
		if !strings.HasPrefix(trimmed, "# ") {
			md = "# " + escapeMarkdownBrackets(sanitizeMetaField(title, hooks)) + "\n\n" + trimmed
		}
		return &Document{Title: truncateRunesMax(sanitizeMetaField(title, hooks), 512), Markdown: md}
	}

	yamlBlock := norm[4 : 4+closeRel]
	afterFM := 4 + closeRel + 5
	for afterFM < len(norm) && norm[afterFM] == '\n' {
		afterFM++
	}
	body := strings.TrimSpace(convertMarkdownBodyHTML(norm[afterFM:], hooks))

	type kvPair struct{ k, v string }
	var kvPairs []kvPair
	currentKey := ""
	var listItems []string
	flushList := func() {
		if currentKey != "" && len(listItems) > 0 {
			capLen := minInt(len(listItems), 12)
			kvPairs = append(kvPairs, kvPair{k: currentKey, v: strings.Join(listItems[:capLen], ", ")})
		}
		currentKey = ""
		listItems = nil
	}

	for _, line := range strings.Split(yamlBlock, "\n") {
		trimLeft := strings.TrimLeft(line, " \t")
		if currentKey != "" && strings.HasPrefix(trimLeft, "- ") {
			item := strings.TrimSpace(strings.Trim(strings.TrimSpace(trimLeft[2:]), `"'`))
			if item != "" && !strings.Contains(item, ":") && len(listItems) < 16 {
				listItems = append(listItems, item)
			}
			continue
		}
		colonIdx := strings.IndexByte(line, ':')
		if colonIdx > 0 {
			keyCand := line[:colonIdx]
			validKey := true
			for i := 0; i < len(keyCand); i++ {
				b := keyCand[i]
				if !isIdentChar(b) && b != '-' {
					validKey = false
					break
				}
			}
			if validKey {
				flushList()
				val := strings.TrimSpace(strings.Trim(strings.TrimSpace(line[colonIdx+1:]), `"'`))
				if val == "" {
					currentKey = keyCand
				} else if len(val) <= 140 && !strings.HasPrefix(val, "{") {
					kvPairs = append(kvPairs, kvPair{k: keyCand, v: val})
				}
			}
		}
	}
	flushList()

	title := firstMarkdownH1(body)
	if title == "" {
		for _, kv := range kvPairs {
			if kv.k == "pretty_name" || kv.k == "title" {
				title = kv.v
				break
			}
		}
	}
	if title == "" {
		title = fallbackTitle
	}

	keepKeys := map[string]bool{
		"license": true, "pipeline_tag": true, "library_name": true, "base_model": true,
		"language": true, "tags": true, "datasets": true, "sdk": true,
		"task_categories": true, "size_categories": true,
	}
	var rows [][]string
	for _, kv := range kvPairs {
		if keepKeys[kv.k] {
			rows = append(rows, []string{"**" + escapeMarkdownBrackets(kv.k) + "**", escapeMarkdownBrackets(sanitizeMetaField(kv.v, hooks))})
			if len(rows) >= 10 {
				break
			}
		}
	}
	tableLines := ""
	if len(rows) > 0 {
		tableLines = formatGFMTable([]string{"Property", "Value"}, rows)
	}

	var parts []string
	if !strings.HasPrefix(body, "# ") {
		parts = append(parts, "# "+escapeMarkdownBrackets(sanitizeMetaField(title, hooks)))
	}
	if tableLines != "" {
		parts = append(parts, tableLines)
	}
	if body != "" {
		parts = append(parts, body)
	}
	var desc string
	for _, kv := range kvPairs {
		if kv.k == "description" || kv.k == "summary" {
			desc = kv.v
			break
		}
	}
	return &Document{
		Title:       truncateRunesMax(sanitizeMetaField(title, hooks), 512),
		Description: truncateRunesMax(sanitizeMetaField(desc, hooks), 512),
		Markdown:    strings.TrimSpace(strings.Join(parts, "\n\n")),
	}
}

// ── MANDATORY STAGE 3 SANITIZER GATE (Fail-Closed Standalone + Hook Parity) ─────────────────────

func sanitizeEmittedDocument(doc *Document, hooks *SanitizerHooks) (*Document, bool) {
	if doc == nil {
		return nil, false
	}
	doc.Title = sanitizeMetaField(doc.Title, hooks)
	doc.Description = sanitizeMetaField(doc.Description, hooks)
	doc.Author = sanitizeMetaField(doc.Author, hooks)
	doc.PublishedTime = sanitizeMetaField(doc.PublishedTime, hooks)
	doc.NextCursor = sanitizeMetaField(doc.NextCursor, hooks)
	doc.Markdown = sanitizeMarkdownBody(doc.Markdown, hooks)
	for _, rec := range doc.Records {
		for k, v := range rec {
			switch tv := v.(type) {
			case string:
				if tv != "" {
					cleaned := enforceStandaloneRecordStringInvariants(tv)
					if cleaned == "" {
						delete(rec, k)
					} else {
						rec[k] = cleaned
					}
				}
			case defaultEmptyString:
				rec[k] = enforceStandaloneRecordStringInvariants(string(tv))
			case multilineRecordString:
				cleaned := enforceMultilineRecordStringInvariants(string(tv))
				if cleaned == "" {
					delete(rec, k)
				} else {
					rec[k] = cleaned
				}
			case defaultEmptyArray:
				cleaned := sanitizeRecordArray([]any(tv))
				if cleaned == nil {
					cleaned = []any{}
				}
				rec[k] = cleaned
			case []any:
				if cleaned := sanitizeRecordArray(tv); len(cleaned) > 0 {
					rec[k] = cleaned
				} else {
					delete(rec, k)
				}
			case defaultEmptyMap:
				m := map[string]any(tv)
				sanitizeRecordObject(m)
				if m == nil {
					m = map[string]any{}
				}
				rec[k] = m
			case map[string]any:
				if !sanitizeRecordObject(tv) {
					delete(rec, k)
				}
			}
		}
	}
	if doc.Pagination != nil && doc.Pagination.NextURL != "" {
		cleanNext := strings.TrimSpace(doc.Pagination.NextURL)
		if isSafePublicHTTPSURL(cleanNext, hooks) {
			doc.Pagination.NextURL = cleanNext
		} else {
			doc.Pagination.NextURL = ""
		}
	}

	if len(doc.Links) > 0 {
		filtered := make([]string, 0, len(doc.Links))
		seen := make(map[string]bool, len(doc.Links))
		for _, l := range doc.Links {
			clean := strings.TrimSpace(l)
			if isSafePublicHTTPSURL(clean, hooks) && !seen[clean] {
				seen[clean] = true
				filtered = append(filtered, clean)
				if len(filtered) >= MaxEmittedLinks {
					break
				}
			}
		}
		if len(filtered) > 0 {
			doc.Links = filtered
		} else {
			doc.Links = nil
		}
	}
	return doc, strings.TrimSpace(doc.Markdown) != ""
}

func sanitizeMetaField(s string, hooks *SanitizerHooks) string {
	if s == "" {
		return ""
	}
	if hooks != nil && hooks.SanitizeMeta != nil {
		out := hooks.SanitizeMeta(s)
		// Fail-closed backstop: guarantee zero raw `<`, newlines, or control/ANSI escapes survive even if a custom hook was buggy.
		return enforceStandaloneMetaInvariants(out)
	}
	return sanitizeMetaStandalone(s)
}

func sanitizeMarkdownBody(md string, hooks *SanitizerHooks) string {
	if md == "" {
		return ""
	}
	if hooks != nil && hooks.SanitizeMarkdown != nil {
		out := hooks.SanitizeMarkdown(md)
		// Fail-closed backstop: escapeDangerousRawHTMLOutsideFences is idempotent on already-clean Markdown
		// while guaranteeing no custom hook can ever leak `<script>` or `javascript:` links!
		return escapeDangerousRawHTMLOutsideFences(out)
	}
	return escapeDangerousRawHTMLOutsideFences(md)
}

func sanitizeMetaStandalone(s string) string {
	if s == "" {
		return ""
	}
	if len(s) > 4096 {
		cut := 4096
		for cut > 0 && (s[cut]&0xC0) == 0x80 {
			cut--
		}
		s = s[:cut]
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	clean := stripInvisibleSmugglingChars(s)
	var sb strings.Builder
	sb.Grow(len(clean))
	for i := 0; i < len(clean); i++ {
		c := clean[i]
		if c == '\r' || c == '\n' || c == '\t' {
			sb.WriteByte(' ')
			continue
		}
		if c == '<' {
			sb.WriteString("&lt;")
			continue
		}
		sb.WriteByte(c)
	}
	res := sb.String()
	if strings.IndexByte(res, '&') >= 0 {
		res = decodeSafeProseEntitiesPreservingLt(res)
	}
	res = stripInvisibleSmugglingChars(res)
	if hasExecutableURISchemePrefix(res) {
		return ""
	}
	res = neutralizeUnsafeMarkdownLinksLinear(res)
	res = strings.ReplaceAll(res, "<", "&lt;")
	return strings.Join(strings.Fields(res), " ")
}

func truncateUTF8BytesSafe(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}

func hasExecutableURISchemePrefix(s string) bool {
	probe := strings.TrimSpace(s)
	if probe == "" {
		return false
	}
	if len(probe) > 4096 {
		probe = probe[:4096]
	}
	if strings.IndexByte(probe, '&') >= 0 {
		probe = stdhtml.UnescapeString(probe)
	}
	if strings.IndexByte(probe, '%') >= 0 {
		if unesc, err := url.PathUnescape(probe); err == nil {
			probe = unesc
		}
	}
	if strings.IndexByte(probe, '&') >= 0 {
		probe = stdhtml.UnescapeString(probe)
	}
	var compact [64]byte
	cLen := 0
	for i := 0; i < len(probe) && cLen < len(compact); i++ {
		b := probe[i]
		if b <= 0x20 || b == 0x7f || b == '\\' {
			continue
		}
		if b >= 0x80 {
			r, w := utf8.DecodeRuneInString(probe[i:])
			if isSmugglingOrInvisibleRune(r) {
				i += w - 1
				continue
			}
		}
		if b >= 'A' && b <= 'Z' {
			b += 32
		}
		compact[cLen] = b
		cLen++
	}
	norm := string(compact[:cLen])
	return strings.HasPrefix(norm, "javascript:") ||
		strings.HasPrefix(norm, "vbscript:") ||
		strings.HasPrefix(norm, "data:text/html") ||
		strings.HasPrefix(norm, "data:application/xhtml") ||
		strings.HasPrefix(norm, "data:image/svg+xml") ||
		strings.HasPrefix(norm, "file:") ||
		strings.HasPrefix(norm, "blob:")
}

func enforceStandaloneMetaInvariants(s string) string {
	if s == "" {
		return ""
	}
	s = truncateUTF8BytesSafe(s, 4096)
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	clean := stripInvisibleSmugglingChars(s)
	if hasExecutableURISchemePrefix(clean) {
		return ""
	}
	if strings.IndexByte(clean, '<') < 0 &&
		strings.IndexByte(clean, '\r') < 0 && strings.IndexByte(clean, '\n') < 0 &&
		strings.IndexByte(clean, '\t') < 0 && !strings.Contains(clean, "](") && !strings.Contains(clean, "]:") {
		return clean
	}
	clean = recordStringReplacer.Replace(clean)
	clean = neutralizeUnsafeMarkdownLinksLinear(clean)
	return strings.Join(strings.Fields(clean), " ")
}

func enforceStandaloneRecordStringInvariants(s string) string {
	if s == "" {
		return ""
	}
	s = truncateUTF8BytesSafe(s, MaxScalarOutputBytes)
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	clean := DecodeRecordAmpersand(stripInvisibleSmugglingChars(s))
	if hasExecutableURISchemePrefix(clean) {
		return ""
	}
	if strings.IndexByte(clean, '<') < 0 &&
		strings.IndexByte(clean, '\r') < 0 && strings.IndexByte(clean, '\n') < 0 &&
		strings.IndexByte(clean, '\t') < 0 && !strings.Contains(clean, "](") && !strings.Contains(clean, "]:") {
		return clean
	}
	clean = recordStringReplacer.Replace(clean)
	clean = neutralizeUnsafeMarkdownLinksLinear(clean)
	return strings.Join(strings.Fields(clean), " ")
}

func enforceMultilineRecordStringInvariants(s string) string {
	if s == "" {
		return ""
	}
	s = truncateUTF8BytesSafe(s, MaxScalarOutputBytes)
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	clean := DecodeRecordAmpersand(stripInvisibleSmugglingChars(s))
	if hasExecutableURISchemePrefix(clean) {
		return ""
	}
	if strings.IndexByte(clean, '<') < 0 &&
		strings.IndexByte(clean, '\r') < 0 &&
		strings.IndexByte(clean, '\t') < 0 && !strings.Contains(clean, "](") && !strings.Contains(clean, "]:") {
		return strings.TrimSpace(clean)
	}
	clean = multilineRecordStringReplacer.Replace(clean)
	clean = neutralizeUnsafeMarkdownLinksLinear(clean)
	return strings.TrimSpace(clean)
}

func formatItemTemplateLine(listStyle, indent string, ordinal int, rendered string) string {
	switch listStyle {
	case ListStyleOrdered:
		return indent + strconv.Itoa(ordinal) + ". " + rendered
	case ListStyleNone:
		return indent + rendered
	default: // "" or ListStyleBullet
		return indent + "- " + rendered
	}
}

func decodeSafeProseEntitiesPreservingLt(s string) string {
	if strings.IndexByte(s, '&') < 0 {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	n := len(s)
	i := 0
	for i < n {
		ampRel := strings.IndexByte(s[i:], '&')
		if ampRel < 0 {
			sb.WriteString(s[i:])
			break
		}
		amp := i + ampRel
		sb.WriteString(s[i:amp])
		semiRel := strings.IndexByte(s[amp+1:], ';')
		if semiRel < 0 || semiRel > 32 {
			sb.WriteByte('&')
			i = amp + 1
			continue
		}
		ent := s[amp : amp+1+semiRel+1]
		lowEnt := asciiLowerString(ent)
		if lowEnt == "&lt;" || lowEnt == "&#60;" || lowEnt == "&#060;" || lowEnt == "&#x3c;" || lowEnt == "&#x03c;" {
			sb.WriteString("&lt;")
			i = amp + len(ent)
			continue
		}
		dec := stdhtml.UnescapeString(ent)
		if dec != ent && !strings.ContainsAny(dec, "<>[]()\\`") {
			sb.WriteString(dec)
		} else {
			sb.WriteString(ent)
		}
		i = amp + len(ent)
	}
	return sb.String()
}

// stripInvisibleSmugglingChars removes NUL bytes, ASCII control chars (except \t/\r/\n), ANSI CSI escape
// sequences (`\x1b[...]`), Unicode BiDi overrides, zero-width / supplementary Variation Selector / Tag smuggling runes
// in O(n).
func stripInvisibleSmugglingChars(s string) string {
	if s == "" {
		return ""
	}
	needsClean := false
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x20 && b != '\t' && b != '\n' && b != '\r' {
			needsClean = true
			break
		}
		if b == 0x7f || b >= 0x80 {
			needsClean = true
			break
		}
	}
	if !needsClean {
		return s
	}

	var sb strings.Builder
	sb.Grow(len(s))
	i := 0
	n := len(s)
	for i < n {
		b := s[i]
		if b == 0x1b {
			// Strip ANSI CSI `\x1b[[0-9;?]*[ -/]*[@-~]` or single ESC sequence linearly.
			if i+1 < n && s[i+1] == '[' {
				j := i + 2
				for j < n && j-i < 64 && s[j] >= 0x30 && s[j] <= 0x3f {
					j++
				}
				for j < n && j-i < 64 && s[j] >= 0x20 && s[j] <= 0x2f {
					j++
				}
				if j < n && s[j] >= 0x40 && s[j] <= 0x7e {
					i = j + 1
					continue
				}
			}
			i++
			continue
		}
		if b < 0x80 {
			if (b < 0x20 && b != '\t' && b != '\n' && b != '\r') || b == 0x7f {
				i++
				continue
			}
			sb.WriteByte(b)
			i++
			continue
		}
		r, width := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && width == 1 {
			sb.WriteRune('\uFFFD')
			i++
			continue
		}
		if isSmugglingOrInvisibleRune(r) {
			i += width
			continue
		}
		sb.WriteString(s[i : i+width])
		i += width
	}
	return sb.String()
}

// isSmugglingOrInvisibleRune reports runes the v2 emitter drops. BMP variation selectors U+FE00..U+FE0F are kept, as
// in the v1 sanitizer (`stripInvisibleSmugglingCharsGo`): they select emoji vs text presentation (`⚠️` is
// U+26A0 U+FE0F), and dropping them made `dsl: 2` output differ from `dsl: 1` on live pages. The supplementary
// selectors U+E0100..U+E01EF are still dropped below.
func isSmugglingOrInvisibleRune(r rune) bool {
	if r == 0x00AD || r == 0x034F || r == 0x061C ||
		r == 0x115F || r == 0x1160 || r == 0x3164 || r == 0xFFA0 ||
		(r >= 0x180B && r <= 0x180F) ||
		(r >= 0x200B && r <= 0x200F) ||
		(r >= 0x202A && r <= 0x202E) ||
		(r >= 0x2060 && r <= 0x206F) ||
		r == 0xFEFF ||
		(r >= 0xFFF9 && r <= 0xFFFB) ||
		(r >= 0xE0000 && r <= 0xE01EF) {
		return true
	}
	return unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r'
}

func isHTMLTagStartByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '/' || b == '!' || b == '?'
}

// stripTagsInlineLinear strips HTML/XML tags in guaranteed O(n) time (<= 3n byte visits even on unclosed quotes).
func stripTagsInlineLinear(input string) string {
	if input == "" {
		return ""
	}
	decodeAndJoin := func(raw string) string {
		unescaped := stripInvisibleSmugglingChars(stdhtml.UnescapeString(raw))
		return strings.Join(strings.Fields(unescaped), " ")
	}
	if strings.IndexByte(input, '<') < 0 || strings.IndexByte(input, '>') < 0 {
		return decodeAndJoin(input)
	}
	var sb strings.Builder
	sb.Grow(len(input))
	n := len(input)
	noCloseDouble := false
	noCloseSingle := false
	cachedPlainGt := -1
	i := 0
	for i < n {
		if input[i] != '<' {
			sb.WriteByte(input[i])
			i++
			continue
		}
		if i+1 >= n || !isHTMLTagStartByte(input[i+1]) {
			sb.WriteByte('<')
			i++
			continue
		}
		if noCloseDouble && noCloseSingle {
			if cachedPlainGt < i+1 {
				rel := strings.IndexByte(input[i+1:], '>')
				if rel < 0 {
					sb.WriteString(input[i:])
					break
				}
				cachedPlainGt = i + 1 + rel
			}
			sb.WriteByte(' ')
			i = cachedPlainGt + 1
			continue
		}
		j := i + 1
		var quote byte
		for j < n {
			c := input[j]
			if quote != 0 {
				if c == quote {
					quote = 0
				}
			} else {
				if c == '"' && !noCloseDouble && htmlquote.OpensValue(input, j) {
					quote = '"'
				} else if c == '\'' && !noCloseSingle && htmlquote.OpensValue(input, j) {
					quote = '\''
				} else if c == '>' {
					break
				}
			}
			j++
		}
		if j < n && input[j] == '>' {
			sb.WriteByte(' ')
			i = j + 1
			continue
		}
		if quote == 0 {
			sb.WriteString(input[i:])
			break
		}
		if quote == '"' {
			noCloseDouble = true
		} else {
			noCloseSingle = true
		}
	}
	return decodeAndJoin(sb.String())
}

func isBlankASCIILine(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != ' ' && s[i] != '\t' && s[i] != '\r' {
			return false
		}
	}
	return true
}

func detectListMarkerContentIndent(ln string) int {
	lead := 0
	for lead < len(ln) && lead < 4 && ln[lead] == ' ' {
		lead++
	}
	if lead >= len(ln) {
		return 0
	}
	rest := ln[lead:]
	if len(rest) >= 2 && (rest[0] == '-' || rest[0] == '*' || rest[0] == '+') && (rest[1] == ' ' || rest[1] == '\t') {
		spaces := 1
		for 1+spaces < len(rest) && spaces < 4 && rest[1+spaces] == ' ' {
			spaces++
		}
		return lead + 1 + spaces
	}
	d := 0
	for d < len(rest) && d < 9 && rest[d] >= '0' && rest[d] <= '9' {
		d++
	}
	if d > 0 && d+1 < len(rest) && (rest[d] == '.' || rest[d] == ')') && (rest[d+1] == ' ' || rest[d+1] == '\t') {
		spaces := 1
		for d+1+spaces < len(rest) && spaces < 4 && rest[d+1+spaces] == ' ' {
			spaces++
		}
		return lead + d + 1 + spaces
	}
	return 0
}

func escapeDangerousRawHTMLInLineWithState(line string, disallowCodeSpans bool) (string, bool) {
	firstLt := strings.IndexByte(line, '<')
	hasInline := strings.Contains(line, "](")
	hasRef := strings.Contains(line, "]:")
	hasTick := strings.IndexByte(line, '`') >= 0
	if firstLt < 0 && !hasInline && !hasRef && !strings.Contains(line, "//") && !hasTick {
		return line, false
	}
	sawUnclosedBacktick := false
	out := line
	if firstLt >= 0 || hasTick {
		var sb strings.Builder
		if firstLt >= 0 {
			sb.Grow(len(line) + 8)
		}
		i := 0
		n := len(line)
		var scannedByLen [32]int
		for i < n {
			ch := line[i]
			if ch == '`' {
				if isBackslashEscapedAt(line, i) {
					if firstLt >= 0 {
						sb.WriteByte('`')
					}
					i++
					continue
				}
				tEnd := i + 1
				for tEnd < n && line[tEnd] == '`' {
					tEnd++
				}
				tickLen := tEnd - i
				if !disallowCodeSpans && tickLen < 32 {
					search := tEnd
					if scannedByLen[tickLen] > search {
						search = scannedByLen[tickLen]
					}
					closeStart := -1
					for search < n {
						rel := strings.IndexByte(line[search:], '`')
						if rel < 0 {
							scannedByLen[tickLen] = n
							break
						}
						hit := search + rel
						if isBackslashEscapedAt(line, hit) {
							search = hit + 1
							continue
						}
						cEnd := hit + 1
						for cEnd < n && line[cEnd] == '`' {
							cEnd++
						}
						if cEnd-hit == tickLen {
							closeStart = hit
							scannedByLen[tickLen] = cEnd
							break
						}
						search = cEnd
						scannedByLen[tickLen] = cEnd
					}
					if closeStart >= 0 {
						if firstLt >= 0 {
							sb.WriteString(line[i : closeStart+tickLen])
						}
						i = closeStart + tickLen
						continue
					}
				}
				sawUnclosedBacktick = true
				if firstLt >= 0 {
					sb.WriteString(line[i:tEnd])
				}
				i = tEnd
				continue
			}
			if ch == '<' {
				sb.WriteString("&lt;")
				i++
				continue
			}
			if firstLt >= 0 {
				sb.WriteByte(ch)
			}
			i++
		}
		if firstLt >= 0 {
			out = sb.String()
		}
	}
	if hasInline || hasRef || strings.Contains(out, "//") {
		out = neutralizeUnsafeMarkdownLinksLinear(out)
	}
	return out, sawUnclosedBacktick
}

func escapeDangerousRawHTMLInLine(line string) string {
	out, _ := escapeDangerousRawHTMLInLineWithState(line, false)
	return out
}

func escapeDangerousRawHTMLOutsideFences(s string) string {
	if s == "" {
		return ""
	}
	noNul := stripInvisibleSmugglingChars(s)
	noNul = strings.ReplaceAll(strings.ReplaceAll(noNul, "\r\n", "\n"), "\r", "\n")
	if strings.IndexByte(noNul, '<') < 0 && !strings.Contains(noNul, "](") && !strings.Contains(noNul, "]:") && !strings.Contains(noNul, "//") {
		return strings.TrimSpace(noNul)
	}
	lines := strings.Split(noNul, "\n")
	inFence := false
	var fenceCh byte
	fenceLen := 0
	fenceMinIndent := 0
	activeListIndent := 0
	inMultilineTickHazard := false
	nonFenceStart := 0

	flushNonFenceLinks := func(endIdx int) {
		if endIdx <= nonFenceStart {
			return
		}
		block := strings.Join(lines[nonFenceStart:endIdx], "\n")
		if strings.Contains(block, "](") || strings.Contains(block, "]:") {
			cleaned := neutralizeUnsafeMarkdownLinksLinear(block)
			if cleaned != block {
				newLines := strings.Split(cleaned, "\n")
				if len(newLines) == endIdx-nonFenceStart {
					copy(lines[nonFenceStart:endIdx], newLines)
				} else {
					lines[nonFenceStart] = cleaned
					for j := nonFenceStart + 1; j < endIdx; j++ {
						lines[j] = ""
					}
				}
			}
		}
	}

	for i, ln := range lines {
		blank := isBlankASCIILine(ln)
		allLeadSpaces := 0
		for allLeadSpaces < len(ln) && ln[allLeadSpaces] == ' ' {
			allLeadSpaces++
		}

		if inFence && !blank && fenceMinIndent > 0 && allLeadSpaces < fenceMinIndent {
			// CommonMark §5.2: a fenced code block opened inside a list item closes immediately
			// when a subsequent non-blank line dedents below the list item's required content indent!
			inFence = false
			fenceCh = 0
			fenceLen = 0
			fenceMinIndent = 0
			activeListIndent = 0
			nonFenceStart = i
		}

		if !inFence {
			if blank {
				inMultilineTickHazard = false
			} else {
				if activeListIndent > 0 && allLeadSpaces < activeListIndent {
					activeListIndent = 0
				}
				if li := detectListMarkerContentIndent(ln); li > 0 {
					activeListIndent = li
					inMultilineTickHazard = false
				}
			}
		}

		fenceEffLead := allLeadSpaces
		if !inFence && activeListIndent > 0 && allLeadSpaces >= activeListIndent {
			fenceEffLead = allLeadSpaces - activeListIndent
		} else if inFence && fenceMinIndent > 0 && allLeadSpaces >= fenceMinIndent {
			fenceEffLead = allLeadSpaces - fenceMinIndent
		}

		if fenceEffLead <= 3 && allLeadSpaces+3 <= len(ln) {
			c0 := ln[allLeadSpaces]
			if c0 == '`' || c0 == '~' {
				p := allLeadSpaces
				for p < len(ln) && ln[p] == c0 {
					p++
				}
				rLen := p - allLeadSpaces
				if !inFence && rLen >= 3 && !(c0 == '`' && strings.IndexByte(ln[p:], '`') >= 0) {
					flushNonFenceLinks(i)
					inFence = true
					fenceCh = c0
					fenceLen = rLen
					fenceMinIndent = activeListIndent
					inMultilineTickHazard = false
					continue
				}
				if inFence && c0 == fenceCh && rLen >= fenceLen && isBlankASCIILine(ln[p:]) {
					inFence = false
					fenceCh = 0
					fenceLen = 0
					fenceMinIndent = 0
					nonFenceStart = i + 1
					continue
				}
			}
		}
		if inFence {
			continue
		}
		escaped, sawUnclosedTick := escapeDangerousRawHTMLInLineWithState(ln, inMultilineTickHazard)
		lines[i] = escaped
		if sawUnclosedTick {
			inMultilineTickHazard = true
		}
	}
	if !inFence {
		flushNonFenceLinks(len(lines))
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// isDangerousLinkDestination checks decoded/unescaped link destinations for `javascript:`, `vbscript:`,
// `data:`, `file:`, `blob:`, unknown non-http/mailto schemes, scheme-without-authority (`https:javascript:...`),
// entity/percent-padded schemes (>96 or >4096 bytes), or protocol-relative `//` URLs.
func isDangerousLinkDestination(rawDest string) bool {
	s := strings.TrimSpace(rawDest)
	if len(s) >= 2 && ((s[0] == '<' && s[len(s)-1] == '>') || strings.HasPrefix(s, "&lt;")) {
		s = strings.TrimPrefix(strings.TrimSuffix(s, ">"), "<")
		s = strings.TrimPrefix(strings.TrimSuffix(s, "&gt;"), "&lt;")
		s = strings.TrimSpace(s)
	}
	if s == "" || s[0] == '#' {
		return false
	}
	// If the destination exceeds the 4096-byte inline scan window, fail closed whenever any scheme/entity/escape marker is present.
	if len(s) > 4096 {
		if strings.IndexByte(s, ':') >= 0 || strings.IndexByte(s, '&') >= 0 || strings.IndexByte(s, '%') >= 0 || strings.Contains(s, "//") {
			return true
		}
		s = s[:4096]
	}
	// Unescape HTML entities & percent-encoding across the full bounded destination BEFORE compacting whitespace/controls,
	// so `&#x09;` padding or `&#x000...006a;avascript:` (>96 bytes) cannot push the scheme past a fixed prefix slice.
	probe := s
	if strings.IndexByte(probe, '&') >= 0 {
		probe = stdhtml.UnescapeString(probe)
	}
	if strings.IndexByte(probe, '%') >= 0 {
		if unesc, err := url.PathUnescape(probe); err == nil {
			probe = unesc
		}
	}
	// Second-pass unescape catches `&#x25;09` or `%26colon;` double-encoding tricks.
	if strings.IndexByte(probe, '&') >= 0 {
		probe = stdhtml.UnescapeString(probe)
	}
	var compact [96]byte
	cLen := 0
	for i := 0; i < len(probe) && cLen < len(compact); i++ {
		b := probe[i]
		if b <= 0x20 || b == 0x7f || b == '\\' {
			continue
		}
		// Strip UTF-8 invisible/smuggling runes inside the scheme prefix if any survived.
		if b >= 0x80 {
			r, w := utf8.DecodeRuneInString(probe[i:])
			if isSmugglingOrInvisibleRune(r) {
				i += w - 1
				continue
			}
		}
		if b >= 'A' && b <= 'Z' {
			b += 32
		}
		compact[cLen] = b
		cLen++
	}
	norm := string(compact[:cLen])
	if strings.HasPrefix(norm, "//") {
		return true
	}
	colon := strings.IndexByte(norm, ':')
	if colon < 0 {
		// Reject unescaped or malformed entity references before the first path delimiter (`/`, `?`, `#`) fail-closed.
		firstDelim := len(s)
		for i := 0; i < len(s); i++ {
			if s[i] == '/' || s[i] == '?' || s[i] == '#' {
				firstDelim = i
				break
			}
		}
		if amp := strings.IndexByte(s[:firstDelim], '&'); amp >= 0 {
			return true
		}
		return false
	}
	// If `/` or `?` or `#` appears before `:`, it is a relative path (`./foo:bar` or `/path/a:b`), not a URI scheme.
	for i := 0; i < colon; i++ {
		ch := norm[i]
		if ch == '/' || ch == '?' || ch == '#' {
			return false
		}
		if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '+' || ch == '-' || ch == '.') {
			return false
		}
	}
	scheme := norm[:colon]
	switch scheme {
	case "https", "http":
		rest := norm[colon:]
		return !(strings.HasPrefix(rest, "://") && len(rest) > 3 && rest[3] != '/')
	case "mailto":
		rest := norm[colon+1:]
		return rest == "" || strings.HasPrefix(rest, "//")
	default:
		// Blocks `javascript`, `vbscript`, `data`, `file`, `blob`, `ws`, `wss`, `ftp`, etc. fail-closed!
		return true
	}
}

func scanLinkDestinationBounds(prose string, start int, inlineParen bool) (dest string, tokEnd int, closeParen int) {
	n := len(prose)
	if start >= n {
		return "", n, -1
	}
	if inlineParen {
		depth := 1
		p := start
		endDest := -1
		for p < n && p-start < 4096 {
			ch := prose[p]
			if ch == '\\' && p+1 < n {
				p += 2
				continue
			}
			if ch == '\n' {
				return prose[start:p], p, -1
			}
			if (ch == ' ' || ch == '\t') && depth == 1 && endDest < 0 {
				endDest = p
			}
			if ch == '(' {
				depth++
			} else if ch == ')' {
				depth--
				if depth == 0 {
					if endDest < 0 {
						endDest = p
					}
					return prose[start:endDest], p, p
				}
			}
			p++
		}
		if endDest < 0 {
			endDest = p
		}
		return prose[start:endDest], p, -1
	}
	p := start
	for p < n && prose[p] > ' ' {
		p++
	}
	return prose[start:p], p, -1
}

func neutralizeUnsafeMarkdownLinksLinear(prose string) string {
	if prose == "" {
		return prose
	}
	hasInline := strings.Contains(prose, "](")
	hasRef := strings.Contains(prose, "]:")
	if !hasInline && !hasRef {
		return prose
	}

	var out strings.Builder
	last := 0
	i := 0
	n := len(prose)
	for i < n-1 {
		rel := strings.IndexByte(prose[i:], ']')
		if rel < 0 {
			break
		}
		i += rel
		if i >= n-1 {
			break
		}
		if !isBackslashEscapedAt(prose, i) {
			nx := prose[i+1]
			if nx == '(' {
				k := i + 2
				for k < n && (prose[k] == ' ' || prose[k] == '\t' || prose[k] == '\r') {
					k++
				}
				if k < n && prose[k] == '\n' {
					k++
					for k < n && (prose[k] == ' ' || prose[k] == '\t' || prose[k] == '\r') {
						k++
					}
				}
				dest, tokEnd, closeParen := scanLinkDestinationBounds(prose, k, true)
				if isDangerousLinkDestination(dest) {
					if last == 0 {
						out.Grow(len(prose) + 8)
					}
					bangPos := -1
					searchFloor := last
					if i-1005 > searchFloor {
						searchFloor = i - 1005
					}
					for b := i - 1; b >= searchFloor; b-- {
						if prose[b] == '[' && !isBackslashEscapedAt(prose, b) {
							if b > last && prose[b-1] == '!' && !isBackslashEscapedAt(prose, b-1) {
								bangPos = b - 1
							}
							break
						}
					}
					if bangPos >= last {
						out.WriteString(prose[last:bangPos])
						out.WriteString(prose[bangPos+1 : i+2])
						out.WriteString("#)")
					} else {
						out.WriteString(prose[last : i+2])
						out.WriteString("#)")
					}
					if closeParen >= 0 {
						i = closeParen + 1
					} else {
						// Advance past the rest of an over-4096-byte dangerous inline link on this line in O(1) amortized time.
						p := tokEnd
						depth := 1
						for p < n && prose[p] != '\n' {
							if prose[p] == '\\' && p+1 < n {
								p += 2
								continue
							}
							if prose[p] == '(' {
								depth++
							} else if prose[p] == ')' {
								depth--
								if depth == 0 {
									p++
									break
								}
							}
							p++
						}
						i = p
					}
					last = i
					continue
				}
			} else if nx == ':' {
				k := i + 2
				for k < n && (prose[k] == ' ' || prose[k] == '\t' || prose[k] == '\r') {
					k++
				}
				if k < n && prose[k] == '\n' {
					k++
					for k < n && (prose[k] == ' ' || prose[k] == '\t' || prose[k] == '\r') {
						k++
					}
				}
				dest, tokEnd, _ := scanLinkDestinationBounds(prose, k, false)
				if isDangerousLinkDestination(dest) {
					if last == 0 {
						out.Grow(len(prose) + 8)
					}
					out.WriteString(prose[last : i+1])
					out.WriteString(": #")
					// Find the line end only here: doing it for every `]:` made one long line of them quadratic.
					i = n
					if nlPos := strings.IndexByte(prose[min(tokEnd, n):], '\n'); nlPos >= 0 {
						i = tokEnd + nlPos
					}
					last = i
					continue
				}
			}
		}
		i++
	}
	if last == 0 {
		return prose
	}
	out.WriteString(prose[last:])
	return out.String()
}

var disallowedHostSuffixes = []string{
	".local", ".localhost", ".localdomain", ".internal", ".intranet", ".corp", ".home", ".lan",
	".arpa", ".onion", ".invalid", ".nip.io", ".sslip.io", ".xip.io",
}

func isSafePublicHTTPSURL(raw string, hooks *SanitizerHooks) bool {
	if hooks != nil && hooks.IsSafePublicHTTPSURL != nil {
		return hooks.IsSafePublicHTTPSURL(raw) && isSafePublicHTTPSStandalone(raw)
	}
	return isSafePublicHTTPSStandalone(raw)
}

func isSafePublicHTTPSStandalone(raw string) bool {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "https://") || len(s) > 2048 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c == 0x7f || c == '(' || c == ')' || c == '[' || c == ']' || c == '<' || c == '>' || c == '"' || c == '\'' || c == '`' || c == '\\' {
			return false
		}
		if c >= 0x80 {
			for _, r := range s[i:] {
				if isSmugglingOrInvisibleRune(r) {
					return false
				}
			}
			break
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	if port := u.Port(); port != "" && port != "443" {
		return false
	}
	host := strings.TrimSuffix(asciiLowerString(u.Hostname()), ".")
	if host == "" || host == "localhost" {
		return false
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		return politeness.IsPublicIP(ip)
	}
	if !strings.Contains(host, ".") {
		return false
	}
	for _, sfx := range disallowedHostSuffixes {
		if strings.HasSuffix(host, sfx) {
			return false
		}
	}
	labels := strings.Split(host, ".")
	for _, lbl := range labels {
		if lbl == "" || lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			return false
		}
	}
	tld := labels[len(labels)-1]
	return !isAllASCIIDigits(tld)
}

// parseSectionLimitVar parses a Stage 3 section `limitVar` string into 0..500 without 32-bit overflow.
// Positive numbers > 500 clamp to 500; <= 0, NaN, Inf or non-numeric strings return 0 (skip rendering rows).
func parseSectionLimitVar(raw string) int {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	if n, err := strconv.Atoi(s); err == nil {
		if n <= 0 {
			return 0
		}
		if n > 500 {
			return 500
		}
		return n
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return 0
	}
	if f >= 500 {
		return 500
	}
	return int(f)
}

// Constant replacers used on per-call emit paths; strings.Replacer is safe for concurrent use.
var (
	footerItalicReplacer          = strings.NewReplacer("\r", " ", "\n", " ", "*", `\*`)
	urlWhitespaceReplacer         = strings.NewReplacer("\r", "", "\n", "", "\t", "", " ", "%20")
	lineBreakToSpaceReplacer      = strings.NewReplacer("\r", " ", "\n", " ")
	bracketOnlyReplacer           = strings.NewReplacer("](", `\]\(`, "[", `\[`, "]", `\]`)
	recordStringReplacer          = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ", "<", "&lt;")
	multilineRecordStringReplacer = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\t", " ", "<", "&lt;")
)
