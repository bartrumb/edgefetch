package dsl

// This file runs Stage 3 of `dsl: 2` (`Execute`), turning the values and row lists produced by
// Stage 1 (`readers_*.go`) and Stage 2 (`ops_*.go`, `collections.go`) into a sanitized `*Document`
// with Markdown sections, `Records`, links, and pagination metadata. It is the single output exit
// of the package and caps variant and fallback recursion (`maxDepth = 4`) along with link and
// section counts. Every title, table cell, link destination (`javascript:`, `vbscript:`, `data:`,
// `file:`, `blob:`), and raw HTML fragment outside code fences is sanitized before returning.

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/htmlquote"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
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

// executeWithDepth runs spec on a page. depth counts the variants and fallbacks taken to reach spec, and shared holds the
// parsed page for them.
func executeWithDepth(spec Spec, input Input, opts ExecuteOptions, depth int, shared *variantEvalCache) (*Document, bool) {
	const maxDepth = 4
	if depth > maxDepth || IsNeverGuard(spec.Guard) {
		return nil, false
	}
	if depth == 0 {
		input.Params = paramsWithPageAddress(input)
	} else if input.Params == nil {
		input.Params = map[string]string{}
	}
	if depth == 0 || shared == nil {
		shared = &variantEvalCache{input: input}
	}
	fallback := func() (*Document, bool) {
		if spec.Fallback == nil {
			return nil, false
		}
		return executeWithDepth(*spec.Fallback, input, opts, depth+1, shared)
	}

	for i := range spec.Variants[:min(len(spec.Variants), MaxVariants)] {
		if variant := &spec.Variants[i]; matchesShapePredicate(variant.When, shared) {
			return executeWithDepth(variant.Spec, input, opts, depth+1, shared)
		}
	}
	if len(spec.Variants) > 0 && spec.Source.Kind == "" {
		return fallback()
	}

	// A route that is offered another site's page should stop here, before the page is parsed. The caller may have made
	// these checks already.
	if screened := opts.PageScreened && depth == 0; !screened {
		if rawRequiredVarBlank(&spec, input.Body, input.Params) || !evalPreParseGuard(input, spec.Guard, spec.Source.Kind, shared) {
			return nil, false
		}
	}

	source, tryFallback, ok := readSource(&spec, input, opts, shared)
	if !ok || source == nil {
		if tryFallback {
			return fallback()
		}
		return nil, false
	}
	if source.directDoc != nil {
		return sanitizeEmittedDocument(source.directDoc, opts.Sanitizer)
	}
	if !evalPostParseGuard(source.rootObj, spec.Guard) {
		return fallback()
	}

	p := newPage(&spec, input, opts, source)
	p.evalCollections()
	for _, name := range sortedMapKeys(spec.Vars) {
		p.lookup(name)
	}
	if spec.Guard != nil {
		if !p.allSet(spec.Guard.RequireVars) {
			return nil, false
		}
		if !p.allSet(spec.Guard.FallbackUnlessVars) {
			return fallback()
		}
	}
	doc, ok := p.render()
	if !ok {
		return nil, false
	}
	return sanitizeEmittedDocument(doc, opts.Sanitizer)
}

// readSource parses the page body as the spec's source kind. tryFallback reports that a failure is one that the spec's
// fallback may handle.
func readSource(spec *Spec, input Input, opts ExecuteOptions, shared *variantEvalCache) (source *stage1Result, tryFallback, ok bool) {
	src := &spec.Source
	switch src.Kind {
	case "json", "":
		return readJSONSource(input, src.JSON, opts, shared)
	case "html":
		source, ok = readHTMLSourceWithEmit(input, src.HTML, spec.Emit, opts, shared)
		rewritten := src.HTML != nil && src.HTML.ReactSuspense // then the document is not the one in the page body
		if ok && source != nil && source.htmlCtx != nil && source.htmlCtx.doc != nil && !shared.hasDoc && !rewritten {
			shared.doc, shared.hasDoc = source.htmlCtx.doc, true
		}
	case "hydration":
		source, ok = readHydrationSource(input, src.Hydration)
	case "xml":
		source, ok = readXMLSource(input, src.XML, opts)
	case "delimited", "csv", "tsv":
		source, ok = readDelimitedSource(input, src.Delimited)
	case "text":
		source, ok = readTextSource(input, src.Text, spec.Emit, opts.Sanitizer)
	}
	return source, false, ok
}

// ── KV Object Table, Table Cell Renderer & Pagination ───────────────────────────────────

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
		// a computed returned count (e.g. one dataset record whose page also renders a distributions table).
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
			// A computed total (e.g. `math max` over a meta total and `lenOf`).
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
			// Truncated means the total exceeds what one page can hold (or truncatedVar is set).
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
		// A page that knows its total but reports no returned count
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
			raw = FirstNonEmptyPathValue(raw) // a fan-out in a column path yields its first non-empty value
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
	if stepsMakeMarkdown(spec.Steps) || checkVarMarkdownFormatted(topVars, itemVars, spec.FallbackVar, depth+1) {
		return true
	}
	name, ok := soleTemplateVar(spec.Template)
	return ok && checkVarMarkdownFormatted(topVars, itemVars, name, depth+1)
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

// maxMarkdownTitleLeadBlocks is how many blocks (paragraphs, lists, code fences) may come before the H1 that names a
// Markdown document: enough for a logo, badges and a short introduction.
const maxMarkdownTitleLeadBlocks = 8

// firstMarkdownH1 returns the text of the level-1 ATX heading that titles a Markdown document, or "". The heading
// counts only near the top: a line inside a code fence is not a heading, and an H1 that comes after another heading
// (ATX or setext) or after more than maxMarkdownTitleLeadBlocks blocks is a section, not the title.
func firstMarkdownH1(s string) string {
	var fenceChar byte
	fenceLen := 0
	blocks := 0
	inBlock := false
	pos := 0
	for pos < len(s) {
		nl := strings.IndexByte(s[pos:], '\n')
		line := s[pos:]
		nextPos := len(s)
		if nl >= 0 {
			line = s[pos : pos+nl]
			nextPos = pos + nl + 1
		}
		pos = nextPos
		if fenceLen > 0 {
			if isFenceCloseLine(line, fenceChar, fenceLen) {
				fenceChar, fenceLen = 0, 0
				inBlock = false
			}
			continue
		}
		text := strings.TrimRight(line, " \t\r")
		if text == "" {
			inBlock = false
			continue
		}
		if ch, n := parseFenceMarker(line); n > 0 {
			fenceChar, fenceLen = ch, n
			blocks++
			inBlock = true
		} else if level, heading := atxHeadingLine(text); level > 0 {
			if level == 1 && heading != "" {
				return heading
			}
			if level > 1 {
				return ""
			}
			inBlock = false
		} else if inBlock && isSetextUnderline(text) {
			return ""
		} else if !inBlock {
			blocks++
			inBlock = true
		}
		if blocks > maxMarkdownTitleLeadBlocks {
			return ""
		}
	}
	return ""
}

// atxHeadingLine reports the level (1..6) and text of an ATX heading line, or 0 when line is not one.
func atxHeadingLine(line string) (int, string) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	level := 0
	for i < len(line) && line[i] == '#' {
		level++
		i++
	}
	if level == 0 || level > 6 || (i < len(line) && line[i] != ' ' && line[i] != '\t') {
		return 0, ""
	}
	return level, strings.TrimSpace(line[i:])
}

// isSetextUnderline reports whether line is a run of '=' or '-' that turns the paragraph line above it into a heading.
func isSetextUnderline(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" || (line[0] != '=' && line[0] != '-') {
		return false
	}
	return strings.Trim(line, line[:1]) == ""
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
		return &Document{Title: TruncateProseUTF16WordEllipsis(sanitizeMetaField(title, hooks), 512), Markdown: md}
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
		return &Document{Title: TruncateProseUTF16WordEllipsis(sanitizeMetaField(title, hooks), 512), Markdown: md}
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
		Title:       TruncateProseUTF16WordEllipsis(sanitizeMetaField(title, hooks), 512),
		Description: TruncateProseUTF16WordEllipsis(sanitizeMetaField(desc, hooks), 512),
		Markdown:    strings.TrimSpace(strings.Join(parts, "\n\n")),
	}
}

// ── MANDATORY STAGE 3 SANITIZER GATE (Fail-Closed Standalone + Hook Parity) ─────────────────────

// MaxRecordKeyBytes caps sanitized record field keys, and MaxEmittedRecordBytes caps cumulative emitted record bytes.
const (
	MaxRecordKeyBytes     = 128
	MaxEmittedRecordBytes = 2 << 20
)

// SanitizeRecordKey removes ASCII control and Unicode tag runes, rejects prototype keys, and truncates to MaxRecordKeyBytes on a UTF-8 boundary.
func SanitizeRecordKey(k string) string {
	var sb strings.Builder
	sb.Grow(min(len(k), MaxRecordKeyBytes))
	for _, r := range k {
		if r < 0x20 || r == 0x7f || (r >= 0xE0000 && r <= 0xE007F) {
			continue
		}
		if sb.Len()+utf8.RuneLen(r) > MaxRecordKeyBytes {
			break
		}
		sb.WriteRune(r)
	}
	clean := strings.TrimSpace(sb.String())
	if clean == "" || clean == "__proto__" || clean == "constructor" || clean == "prototype" {
		return ""
	}
	return clean
}

// recordKey is a key of a record as the route wrote it, and as SanitizeRecordKey leaves it.
type recordKey struct{ raw, clean string }

// recordKeysForCleaning lists the keys of rec in the order their values are cleaned. Two keys can get the same name
// only when cleaning changes both of them (a changed key always gives way to a key that already has its name). So
// the unchanged keys come first, in any order, and the changed ones follow in sorted order: the same key is then kept
// on every run, and the keys of an ordinary record, where cleaning changes nothing, are not sorted.
func recordKeysForCleaning(rec map[string]any) []recordKey {
	keys := make([]recordKey, 0, len(rec))
	changed := 0
	for k := range rec {
		ck := SanitizeRecordKey(k)
		if ck != k {
			changed++
		}
		keys = append(keys, recordKey{raw: k, clean: ck})
	}
	if changed > 1 {
		sort.Slice(keys, func(i, j int) bool {
			ci, cj := keys[i].raw != keys[i].clean, keys[j].raw != keys[j].clean
			if ci != cj {
				return cj
			}
			return ci && keys[i].raw < keys[j].raw
		})
	}
	return keys
}

func estimateRecordBytes(v any) int {
	switch tv := v.(type) {
	case string:
		return len(tv)
	case defaultEmptyString:
		return len(tv)
	case multilineRecordString:
		return len(tv)
	case []any:
		n := 16
		for _, el := range tv {
			n += estimateRecordBytes(el)
		}
		return n
	case defaultEmptyArray:
		n := 16
		for _, el := range tv {
			n += estimateRecordBytes(el)
		}
		return n
	case map[string]any:
		n := 16
		for k, el := range tv {
			n += len(k) + estimateRecordBytes(el) + 8
		}
		return n
	case defaultEmptyMap:
		n := 16
		for k, el := range tv {
			n += len(k) + estimateRecordBytes(el) + 8
		}
		return n
	default:
		return 16
	}
}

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
	totalRecBytes := 0
	keepRecords := len(doc.Records)
	for ri, rec := range doc.Records {
		for _, key := range recordKeysForCleaning(rec) {
			k, ck := key.raw, key.clean
			v := rec[k]
			if ck == "" {
				delete(rec, k)
				continue
			}
			if ck != k {
				delete(rec, k)
				if _, exists := rec[ck]; exists {
					continue
				}
				k = ck
				rec[k] = v
			}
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
		recBytes := estimateRecordBytes(rec)
		if totalRecBytes+recBytes > MaxEmittedRecordBytes {
			keepRecords = ri
			break
		}
		totalRecBytes += recBytes
	}
	if keepRecords < len(doc.Records) {
		// The answer must say that it holds fewer records than the route produced.
		doc.Records = doc.Records[:keepRecords]
		cut := true
		doc.Truncated = &cut
		if doc.Returned == nil || *doc.Returned > keepRecords {
			doc.Returned = &keepRecords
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
		// while guaranteeing no custom hook can ever leak `<script>` or `javascript:` links.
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
			// when a subsequent non-blank line dedents below the list item's required content indent.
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
		// Blocks `javascript`, `vbscript`, `data`, `file`, `blob`, `ws`, `wss`, `ftp`, etc. fail-closed.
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
	publicAddr, _ := publichost.Address(u.Hostname())
	return publicAddr || publichost.Name(u.Hostname())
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
