package dsl

import (
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// PRIMITIVES-RFC P7 `autoColumns` bounds. The hub compiler mirrors them in DSL_V2_AUTO_COLUMNS_LIMITS
// (hub/scripts/adapter-schema-and-docs.mjs); hub/test/adapter-dsl-auto-columns.test.ts keeps the two in sync.
const (
	// MaxAutoColumns caps `maxCols` (and the column count of any autoColumns table).
	MaxAutoColumns = 32
	// DefaultAutoColumns is the column cap when `maxCols` is unset.
	DefaultAutoColumns = 8
	// MaxAutoColumnsFirstN caps the rows scanned by `from: unionKeysFirstN`.
	MaxAutoColumnsFirstN = 50
	// DefaultAutoColumnsFirstN is the scan depth of `unionKeysFirstN` when `firstN` is unset.
	DefaultAutoColumnsFirstN = 5
	// MaxAutoColumnsListEntries caps `pinFirst`, `exclude.prefixes` and `exclude.keys`.
	MaxAutoColumnsListEntries = 16
	// MaxAutoColumnsChars caps `headerMaxChars`, `cellMaxChars` and `records.maxChars`.
	MaxAutoColumnsChars = 1000
	// MaxAutoColumnsRecordFields caps `records.maxFields`.
	MaxAutoColumnsRecordFields = 32
	// MaxAutoColumnsRowKeys caps the keys read from one row (key collection stays bounded on wide rows).
	MaxAutoColumnsRowKeys = 512
	// MaxAutoColumnsHeaderFallback caps `headerFallback` (PRIMITIVES-RFC P23).
	MaxAutoColumnsHeaderFallback = 64

	defaultAutoColumnsHeaderChars = 64
	defaultAutoColumnsCellChars   = 160
)

// Key sources of `autoColumns.from`.
const (
	AutoColumnsFromFirstRowKeys    = "firstRowKeys"
	AutoColumnsFromUnionKeysFirstN = "unionKeysFirstN"
	AutoColumnsFromLabels          = "labels"
	// AutoColumnsFromHeaderRow (PRIMITIVES-RFC P23) takes the column labels from the first row of a positional
	// table (`col0`, `col1`, ... keys, as the HTML `tables` reader with `hasHeader: false` and the delimited
	// reader with `header: false` produce) and renders the remaining rows under them.
	AutoColumnsFromHeaderRow = "headerRow"
)

// AutoColumnsOrderDocument (`autoColumns.order: document`, DSL v2 batch 18) keeps `from: firstRowKeys` keys in the
// order the first row's object spells them in the source JSON instead of sorting them. The order is read from the
// raw body with the same bounded token walk as `kvTable` key order (at most 500 keys, duplicates dropped). Rows that
// cannot be traced to the raw body (a reordered or rebuilt row, a non-JSON source) keep the sorted order.
const AutoColumnsOrderDocument = "document"

// AutoColumnsExclude drops candidate keys before they become columns or row-mode record fields.
type AutoColumnsExclude struct {
	Prefixes []string `json:"prefixes,omitempty"`
	Keys     []string `json:"keys,omitempty"`
}

// AutoColumnsKeySource is the `autoColumns.fallback` key source, tried when the primary source yields no keys.
type AutoColumnsKeySource struct {
	From     string              `json:"from"`
	FirstN   int                 `json:"firstN,omitempty"`
	Exclude  *AutoColumnsExclude `json:"exclude,omitempty"`
	PinFirst []string            `json:"pinFirst,omitempty"`
	// Order is "" (sorted keys) or AutoColumnsOrderDocument (`from: firstRowKeys` only).
	Order string `json:"order,omitempty"`
}

// AutoColumnsRecordsSpec emits each rendered row as a record keyed by data keys (PRIMITIVES-RFC P7).
type AutoColumnsRecordsSpec struct {
	// Keys is "columns" (default: the column keys), "row" (every row key, sorted, after `exclude`),
	// "headers" (the resolved plain column headers), or "headersSnake" (resolved column headers normalized
	// to lowercase underscore identifiers with 1-based `col1..colN` fallback).
	Keys string `json:"keys,omitempty"`
	// Col0Key overrides column 0's record key in `keys: headers` or `keys: headersSnake` mode (1..64-char ASCII identifier).
	Col0Key string `json:"col0Key,omitempty"`
	// MaxFields caps the non-empty fields one record takes in `keys: row` mode (default and max MaxAutoColumnsRecordFields).
	MaxFields int `json:"maxFields,omitempty"`
	// MaxChars truncates each value (default 160).
	MaxChars int `json:"maxChars,omitempty"`
	// KeepEmpty (DSL v2 batch 18) emits a record for every rendered row, `{}` when no field has a value, so
	// records[i] stays the i-th table row. Without it a row with no values emits no record.
	KeepEmpty bool `json:"keepEmpty,omitempty"`
	// KeepEmptyValues emits `rec[k] = ""` whenever key `k` exists on the row object even when its value is blank,
	// while still omitting keys that are absent from the row (ragged 2D matrix parity).
	KeepEmptyValues bool `json:"keepEmptyValues,omitempty"`
}

// AutoColumnsSpec derives a section's table columns from the data instead of a fixed `columns` list
// (PRIMITIVES-RFC P7). Candidate keys come from `from`; `exclude` drops keys; keys are ordered (see
// resolveAutoColumnKeys), `pinFirst` keys move to the front, and the list is cut to `maxCols`. When the
// primary source yields no keys, `fallback` (one level, no nesting) is tried. Headers come from the
// `labelsPath` map when it labels the key, else the key itself. Cells are plain text. `records` emits
// each rendered row as a record keyed by the same data keys.
type AutoColumnsSpec struct {
	From     string              `json:"from"`
	FirstN   int                 `json:"firstN,omitempty"`
	Exclude  *AutoColumnsExclude `json:"exclude,omitempty"`
	PinFirst []string            `json:"pinFirst,omitempty"`
	// Order (DSL v2 batch 18): see AutoColumnsKeySource.Order.
	Order string `json:"order,omitempty"`

	Fallback *AutoColumnsKeySource `json:"fallback,omitempty"`

	// LabelsPath is a root-relative path to a `{ key: label }` map. It feeds `from: labels` and header labels.
	LabelsPath string `json:"labelsPath,omitempty"`
	// LabelField reads a sub-field from object entries of the `labelsPath` map (e.g. `description` on DKAN `schema.*.fields`).
	LabelField     string  `json:"labelField,omitempty"`
	MaxCols        int     `json:"maxCols,omitempty"`
	HeaderMaxChars int     `json:"headerMaxChars,omitempty"`
	CellMaxChars   int     `json:"cellMaxChars,omitempty"`
	EmptyValue     *string `json:"emptyValue,omitempty"`
	// DefaultFirstHeader (`from: headerRow` only) labels column 0 when its header cell is blank (e.g. `<th>&nbsp;</th>`).
	DefaultFirstHeader string `json:"defaultFirstHeader,omitempty"`
	// HeaderFallback (P23, `from: headerRow` only) labels a column whose header cell is blank. `{n}` expands to
	// the 1-based column number ("Col {n}" -> "Col 2"). Unset, the positional key (`col1`) is the label.
	HeaderFallback string `json:"headerFallback,omitempty"`
	// SkipEmptyRows (P23) drops a row whose rendered cells are all blank. A dropped row neither renders, nor
	// emits a record, nor uses a `limit` slot.
	SkipEmptyRows bool `json:"skipEmptyRows,omitempty"`

	Records *AutoColumnsRecordsSpec `json:"records,omitempty"`
}

func (ac *AutoColumnsSpec) primarySource() AutoColumnsKeySource {
	return AutoColumnsKeySource{From: ac.From, FirstN: ac.FirstN, Exclude: ac.Exclude, PinFirst: ac.PinFirst, Order: ac.Order}
}

// usesDocumentOrder reports whether the primary source or the fallback asks for `order: document`.
func (ac *AutoColumnsSpec) usesDocumentOrder() bool {
	return ac.Order == AutoColumnsOrderDocument || (ac.Fallback != nil && ac.Fallback.Order == AutoColumnsOrderDocument)
}

func validAutoColumnsFrom(from string) bool {
	switch from {
	case AutoColumnsFromFirstRowKeys, AutoColumnsFromUnionKeysFirstN, AutoColumnsFromLabels, AutoColumnsFromHeaderRow:
		return true
	}
	return false
}

func validateAutoColumnsKeySource(scope string, src AutoColumnsKeySource, labelsPath string) string {
	if !validAutoColumnsFrom(src.From) {
		return fmt.Sprintf("%s.from %q must be one of firstRowKeys, unionKeysFirstN, labels, headerRow", scope, src.From)
	}
	if src.From == AutoColumnsFromLabels && strings.TrimSpace(labelsPath) == "" {
		return fmt.Sprintf("%s.from labels requires autoColumns.labelsPath", scope)
	}
	if src.FirstN < 0 || src.FirstN > MaxAutoColumnsFirstN {
		return fmt.Sprintf("%s.firstN (%d) out of range 0..%d", scope, src.FirstN, MaxAutoColumnsFirstN)
	}
	if src.FirstN > 0 && src.From != AutoColumnsFromUnionKeysFirstN {
		return fmt.Sprintf("%s.firstN only applies to from unionKeysFirstN", scope)
	}
	if src.Order != "" && src.Order != AutoColumnsOrderDocument {
		return fmt.Sprintf("%s.order %q must be document", scope, src.Order)
	}
	if src.Order != "" && src.From != AutoColumnsFromFirstRowKeys {
		return fmt.Sprintf("%s.order only applies to from firstRowKeys", scope)
	}
	if len(src.PinFirst) > MaxAutoColumnsListEntries {
		return fmt.Sprintf("%s.pinFirst has %d keys (max %d)", scope, len(src.PinFirst), MaxAutoColumnsListEntries)
	}
	for _, k := range src.PinFirst {
		if strings.TrimSpace(k) == "" {
			return fmt.Sprintf("%s.pinFirst keys must be non-empty", scope)
		}
	}
	if ex := src.Exclude; ex != nil {
		if len(ex.Prefixes) > MaxAutoColumnsListEntries {
			return fmt.Sprintf("%s.exclude.prefixes has %d entries (max %d)", scope, len(ex.Prefixes), MaxAutoColumnsListEntries)
		}
		if len(ex.Keys) > MaxAutoColumnsListEntries {
			return fmt.Sprintf("%s.exclude.keys has %d entries (max %d)", scope, len(ex.Keys), MaxAutoColumnsListEntries)
		}
		for _, p := range ex.Prefixes {
			if p == "" {
				return fmt.Sprintf("%s.exclude.prefixes entries must be non-empty", scope)
			}
		}
		for _, k := range ex.Keys {
			if k == "" {
				return fmt.Sprintf("%s.exclude.keys entries must be non-empty", scope)
			}
		}
	}
	return ""
}

// ValidateSectionAutoColumns checks a section's `autoColumns` (PRIMITIVES-RFC P7). It returns "" when the
// section has no autoColumns or they are valid, else a message relative to the section. The hub compiler
// (validateSectionAutoColumnsV2) returns the same messages from the shared case table
// testdata/auto_columns_validation_cases.json.
func ValidateSectionAutoColumns(sec SectionSpec) string {
	ac := sec.AutoColumns
	if ac == nil {
		return ""
	}
	if len(sec.Columns) > 0 {
		return "autoColumns and columns are mutually exclusive"
	}
	if sec.ItemTemplate != "" || sec.ItemBlockTemplate != "" || sec.GroupBy != nil || sec.SubsectionsArrayPath != "" ||
		sec.ListArrayPath != "" || sec.TextVar != "" || sec.TreeComments != nil || sec.KVTable != nil {
		return "autoColumns renders a table: it cannot be combined with itemTemplate, itemBlockTemplate, groupBy, subsectionsArrayPath, listArrayPath, textVar, treeComments or kvTable"
	}
	if sec.ArrayPath == "" && sec.SingleObjectPath == "" && sec.ObjectEntries == nil && sec.ParallelArrays == nil {
		return "autoColumns requires a collection-backed section (arrayPath, singleObjectPath, objectEntries or parallelArrays)"
	}
	if msg := validateAutoColumnsKeySource("autoColumns", ac.primarySource(), ac.LabelsPath); msg != "" {
		return msg
	}
	if ac.From == AutoColumnsFromHeaderRow {
		if ac.Fallback != nil || ac.LabelsPath != "" || len(ac.PinFirst) > 0 || ac.Exclude != nil {
			return "autoColumns.from headerRow cannot be combined with fallback, labelsPath, pinFirst or exclude"
		}
	} else {
		if ac.HeaderFallback != "" {
			return "autoColumns.headerFallback only applies to from headerRow"
		}
		if ac.DefaultFirstHeader != "" {
			return "autoColumns.defaultFirstHeader only applies to from headerRow"
		}
	}
	if len(ac.HeaderFallback) > MaxAutoColumnsHeaderFallback {
		return fmt.Sprintf("autoColumns.headerFallback must be <= %d chars", MaxAutoColumnsHeaderFallback)
	}
	if len(ac.DefaultFirstHeader) > MaxAutoColumnsHeaderFallback {
		return fmt.Sprintf("autoColumns.defaultFirstHeader must be <= %d chars", MaxAutoColumnsHeaderFallback)
	}
	if ac.Fallback != nil && ac.Fallback.From == AutoColumnsFromHeaderRow {
		return "autoColumns.fallback.from headerRow is not supported (headerRow is a primary source only)"
	}
	if ac.Fallback != nil {
		if msg := validateAutoColumnsKeySource("autoColumns.fallback", *ac.Fallback, ac.LabelsPath); msg != "" {
			return msg
		}
	}
	if ac.usesDocumentOrder() && ((sec.ArrayPath == "" && sec.SingleObjectPath == "") || PathHasFanOut(sec.ArrayPath) ||
		strings.Contains(sec.ArrayPath, "[") || strings.Contains(sec.SingleObjectPath, "[")) {
		return "autoColumns.order document requires a plain arrayPath or singleObjectPath (no [*] fan-out or [n] index)"
	}
	if len(ac.LabelsPath) > 256 {
		return "autoColumns.labelsPath must be <= 256 chars"
	}
	if err := ValidatePathExpr(ac.LabelsPath); err != nil || PathHasFanOut(ac.LabelsPath) {
		return "autoColumns.labelsPath must be a plain path (no [*] fan-out)"
	}
	if ac.LabelField != "" {
		if strings.TrimSpace(ac.LabelsPath) == "" {
			return "autoColumns.labelField requires autoColumns.labelsPath"
		}
		if len(ac.LabelField) > 64 || strings.ContainsAny(ac.LabelField, "[*") {
			return "autoColumns.labelField must be a plain path <= 64 chars"
		}
	}
	if ac.MaxCols < 0 || ac.MaxCols > MaxAutoColumns {
		return fmt.Sprintf("autoColumns.maxCols (%d) out of range 0..%d", ac.MaxCols, MaxAutoColumns)
	}
	if ac.HeaderMaxChars < 0 || ac.HeaderMaxChars > MaxAutoColumnsChars {
		return fmt.Sprintf("autoColumns.headerMaxChars (%d) out of range 0..%d", ac.HeaderMaxChars, MaxAutoColumnsChars)
	}
	if ac.CellMaxChars < 0 || ac.CellMaxChars > MaxAutoColumnsChars {
		return fmt.Sprintf("autoColumns.cellMaxChars (%d) out of range 0..%d", ac.CellMaxChars, MaxAutoColumnsChars)
	}
	if ac.EmptyValue != nil && len(*ac.EmptyValue) > 64 {
		return "autoColumns.emptyValue must be <= 64 chars"
	}
	if r := ac.Records; r != nil {
		if r.Keys != "" && r.Keys != "columns" && r.Keys != "row" && r.Keys != "headers" && r.Keys != "headersSnake" {
			return fmt.Sprintf("autoColumns.records.keys %q must be columns, row, headers or headersSnake", r.Keys)
		}
		if r.Col0Key != "" {
			if r.Keys != "headers" && r.Keys != "headersSnake" {
				return "autoColumns.records.col0Key only applies to keys headers or headersSnake"
			}
			if !isValidDSLFieldIdent64(r.Col0Key) {
				return "autoColumns.records.col0Key must be a 1..64-char ASCII identifier"
			}
		}
		if r.MaxFields < 0 || r.MaxFields > MaxAutoColumnsRecordFields {
			return fmt.Sprintf("autoColumns.records.maxFields (%d) out of range 0..%d", r.MaxFields, MaxAutoColumnsRecordFields)
		}
		if r.MaxFields > 0 && r.Keys != "row" {
			return "autoColumns.records.maxFields only applies to keys row"
		}
		if r.MaxChars < 0 || r.MaxChars > MaxAutoColumnsChars {
			return fmt.Sprintf("autoColumns.records.maxChars (%d) out of range 0..%d", r.MaxChars, MaxAutoColumnsChars)
		}
	}
	return ""
}

func isValidDSLFieldIdent64(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	if s == "__proto__" || s == "constructor" || s == "prototype" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlpha := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isAlpha {
			return false
		}
		if i > 0 && !isAlpha && !isDigit {
			return false
		}
	}
	return true
}

func autoColumnsExcluded(k string, ex *AutoColumnsExclude) bool {
	if ex == nil {
		return false
	}
	for _, p := range ex.Prefixes {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	for _, x := range ex.Keys {
		if k == x {
			return true
		}
	}
	return false
}

// autoColumnsRowKeys returns the row's keys, sorted, after `exclude`, at most MaxAutoColumnsRowKeys of them.
func autoColumnsRowKeys(row map[string]any, ex *AutoColumnsExclude) []string {
	keys := make([]string, 0, minInt(len(row), MaxAutoColumnsRowKeys))
	for k := range row {
		if !autoColumnsExcluded(k, ex) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) > MaxAutoColumnsRowKeys {
		keys = keys[:MaxAutoColumnsRowKeys]
	}
	return keys
}

// autoColumnsDocumentKeys keeps the document-order keys `ordered` that the row has, first occurrence only, after
// `exclude`, at most MaxAutoColumnsRowKeys of them. It returns nil when ordered is empty, so the caller sorts.
func autoColumnsDocumentKeys(row map[string]any, ordered []string, ex *AutoColumnsExclude) []string {
	if len(ordered) == 0 {
		return nil
	}
	keys := make([]string, 0, minInt(len(ordered), MaxAutoColumnsRowKeys))
	seen := make(map[string]bool, len(ordered))
	for _, k := range ordered {
		if len(keys) >= MaxAutoColumnsRowKeys {
			break
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		if _, has := row[k]; has && !autoColumnsExcluded(k, ex) {
			keys = append(keys, k)
		}
	}
	return keys
}

// resolveAutoColumnKeys returns the ordered candidate keys of one key source, before `maxCols`:
//   - firstRowKeys: the first row's keys, sorted (`order: document`: in source order when docKeys traces the row);
//   - unionKeysFirstN: the keys of the first `firstN` rows in first-seen order, each row's keys visited sorted;
//   - labels: the keys of the labels map that the first row has, sorted.
//
// `pinFirst` keys that are candidates then move to the front, in pinFirst order. docKeys may be nil.
func resolveAutoColumnKeys(src AutoColumnsKeySource, rows []map[string]any, labels map[string]any, docKeys func(map[string]any) []string) []string {
	return resolveAutoColumnKeysWithTuple(src, rows, labels, docKeys, nil)
}

func resolveAutoColumnKeysWithTuple(src AutoColumnsKeySource, rows []map[string]any, labels map[string]any, docKeys func(map[string]any) []string, tupleCols []string) []string {
	if len(rows) == 0 && len(tupleCols) == 0 {
		return nil
	}
	var keys []string
	switch src.From {
	case AutoColumnsFromFirstRowKeys:
		traced := false
		if src.Order == AutoColumnsOrderDocument && len(tupleCols) > 0 {
			seen := make(map[string]bool, len(tupleCols))
			for _, k := range tupleCols {
				if k != "" && !seen[k] && !autoColumnsExcluded(k, src.Exclude) && len(keys) < MaxAutoColumnsRowKeys {
					seen[k] = true
					keys = append(keys, k)
				}
			}
			traced = len(keys) > 0
		}
		if !traced && len(rows) > 0 && src.Order == AutoColumnsOrderDocument && docKeys != nil {
			if ordered := docKeys(rows[0]); len(ordered) > 0 {
				keys, traced = autoColumnsDocumentKeys(rows[0], ordered, src.Exclude), true
			}
		}
		if !traced && len(rows) > 0 {
			keys = autoColumnsRowKeys(rows[0], src.Exclude)
		}
	case AutoColumnsFromUnionKeysFirstN:
		n := src.FirstN
		if n <= 0 {
			n = DefaultAutoColumnsFirstN
		}
		seen := make(map[string]bool)
		for i := 0; i < len(rows) && i < n; i++ {
			for _, k := range autoColumnsRowKeys(rows[i], src.Exclude) {
				if !seen[k] && len(keys) < MaxAutoColumnsRowKeys {
					seen[k] = true
					keys = append(keys, k)
				}
			}
		}
	case AutoColumnsFromLabels:
		if len(rows) == 0 {
			return nil
		}
		for k := range labels {
			if _, has := rows[0][k]; has && !autoColumnsExcluded(k, src.Exclude) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		if len(keys) > MaxAutoColumnsRowKeys {
			keys = keys[:MaxAutoColumnsRowKeys]
		}
	}
	if len(src.PinFirst) == 0 || len(keys) == 0 {
		return keys
	}
	present := make(map[string]bool, len(keys))
	for _, k := range keys {
		present[k] = true
	}
	ordered := make([]string, 0, len(keys))
	pinned := make(map[string]bool, len(src.PinFirst))
	for _, p := range src.PinFirst {
		if present[p] && !pinned[p] {
			pinned[p] = true
			ordered = append(ordered, p)
		}
	}
	for _, k := range keys {
		if !pinned[k] {
			ordered = append(ordered, k)
		}
	}
	return ordered
}

// autoColumnsPlain renders one data value as single-line plain text: objects and arrays are empty, HTML tags
// are stripped, entities decoded, invisible characters dropped and whitespace collapsed. Longer values are cut
// to maxChars UTF-16 units.
func autoColumnsPlain(v any, maxChars int) string {
	s := ScalarToString(v)
	if s == "" {
		return ""
	}
	s = stripTagsInlineLinear(s)
	if maxChars > 0 && len(s) > maxChars {
		s = strings.TrimSpace(sliceUTF16UnitsMax(s, maxChars))
	}
	return s
}

// autoColumnsSourceKeyOrder returns row's keys in source order for `order: document`: the `singleObjectPath` object,
// or the `arrayPath` element that is row itself (map identity, so a filtered or sorted row still traces; a rebuilt
// row does not). orderedKeys reads the raw body (kvTable key order) and falls back to sorted keys. nil when the
// row is not an element of the section's source array.
func autoColumnsSourceKeyOrder(sec SectionSpec, rootObj, row map[string]any, orderedKeys func(string) []string) []string {
	if orderedKeys == nil || row == nil {
		return nil
	}
	if sec.SingleObjectPath != "" {
		return orderedKeys(sec.SingleObjectPath)
	}
	if sec.ArrayPath == "" || strings.Contains(sec.ArrayPath, "[") {
		return nil
	}
	arr, _ := GetByDotPath(rootObj, sec.ArrayPath).([]any)
	want := reflect.ValueOf(row).UnsafePointer()
	for i := 0; i < len(arr) && i < MaxCollectionItems; i++ {
		if m, ok := arr[i].(map[string]any); ok && reflect.ValueOf(m).UnsafePointer() == want {
			return orderedKeys(sec.ArrayPath + "." + strconv.Itoa(i))
		}
	}
	return nil
}

// autoColumnsTable is the resolved column set of one section.
type autoColumnsTable struct {
	keys       []string
	headers    []string
	rawHeaders []string
}

// resolveAutoColumns picks the columns of an autoColumns section from its rows (after filter, dedupe and sort)
// and the root object (labels map). docKeys (nil unless `order: document` is used) returns a row's keys in source
// order, or nil when the row cannot be traced to the raw body.
func resolveAutoColumnsLabelsMap(root any, dotPath string) map[string]any {
	if dotPath == "" || root == nil {
		return nil
	}
	if !strings.Contains(dotPath, "*") {
		m, _ := GetByDotPath(root, dotPath).(map[string]any)
		return m
	}
	segs := strings.Split(dotPath, ".")
	cands := []any{root}
	for _, seg := range segs {
		if seg == "" {
			continue
		}
		var next []any
		for _, c := range cands {
			cm, ok := c.(map[string]any)
			if !ok {
				continue
			}
			if seg == "*" {
				for _, k := range sortedMapKeys(cm) {
					if len(next) >= MaxAutoColumnsRowKeys {
						break
					}
					next = append(next, cm[k])
				}
			} else if v, has := cm[seg]; has {
				next = append(next, v)
			}
		}
		cands = next
		if len(cands) == 0 {
			return nil
		}
	}
	if len(cands) == 1 {
		m, _ := cands[0].(map[string]any)
		return m
	}
	merged := make(map[string]any)
	for _, c := range cands {
		cm, ok := c.(map[string]any)
		if !ok {
			continue
		}
		for _, k := range sortedMapKeys(cm) {
			if len(merged) >= MaxAutoColumnsRowKeys && merged[k] == nil {
				continue
			}
			if _, exists := merged[k]; !exists {
				merged[k] = cm[k]
			}
		}
	}
	if len(merged) == 0 {
		return nil
	}
	return merged
}

func resolveAutoColumnsWithTuple(ac *AutoColumnsSpec, rows []map[string]any, rootObj map[string]any, docKeys func(map[string]any) []string, tupleCols []string) autoColumnsTable {
	var labels map[string]any
	if ac.LabelsPath != "" {
		labels = resolveAutoColumnsLabelsMap(rootObj, ac.LabelsPath)
	}
	keys := resolveAutoColumnKeysWithTuple(ac.primarySource(), rows, labels, docKeys, tupleCols)
	if len(keys) == 0 && ac.Fallback != nil {
		keys = resolveAutoColumnKeysWithTuple(*ac.Fallback, rows, labels, docKeys, tupleCols)
	}
	maxCols := ac.MaxCols
	if maxCols <= 0 {
		maxCols = DefaultAutoColumns
	}
	if maxCols > MaxAutoColumns {
		maxCols = MaxAutoColumns
	}
	if len(keys) > maxCols {
		keys = keys[:maxCols]
	}
	headerMax := ac.HeaderMaxChars
	if headerMax <= 0 {
		headerMax = defaultAutoColumnsHeaderChars
	}
	headers := make([]string, len(keys))
	rawHeaders := make([]string, len(keys))
	for i, k := range keys {
		h := ""
		if labels != nil {
			lv := labels[k]
			if ac.LabelField != "" {
				if lm, ok := lv.(map[string]any); ok {
					lv = GetByDotPath(lm, ac.LabelField)
				}
			}
			h = autoColumnsPlain(lv, headerMax)
		}
		if h == "" {
			h = strings.TrimSpace(stripInvisibleSmugglingChars(k))
		}
		rawHeaders[i] = h
		headers[i] = escapeMarkdownBrackets(h)
	}
	return autoColumnsTable{keys: keys, headers: headers, rawHeaders: rawHeaders}
}

// headerRowKeys returns the positional keys `col0`, `col1`, ... that the header row carries, in column order,
// stopping at the first missing index and at maxCols (P23).
func headerRowKeys(header map[string]any, maxCols int) []string {
	keys := make([]string, 0, minInt(len(header), maxCols))
	for i := 0; i < maxCols; i++ {
		k := "col" + strconv.Itoa(i)
		if _, has := header[k]; !has {
			break
		}
		keys = append(keys, k)
	}
	return keys
}

// resolveAutoColumnsHeaderRow picks the columns of a `from: headerRow` section (P23): the header row's positional
// keys, labelled by its cells. A blank header cell takes `headerFallback` ({n} = 1-based column) or the key.
func resolveAutoColumnsHeaderRow(ac *AutoColumnsSpec, header map[string]any) autoColumnsTable {
	if header == nil {
		return autoColumnsTable{}
	}
	maxCols := ac.MaxCols
	if maxCols <= 0 {
		maxCols = DefaultAutoColumns
	}
	if maxCols > MaxAutoColumns {
		maxCols = MaxAutoColumns
	}
	headerMax := ac.HeaderMaxChars
	if headerMax <= 0 {
		headerMax = defaultAutoColumnsHeaderChars
	}
	keys := headerRowKeys(header, maxCols)
	headers := make([]string, len(keys))
	rawHeaders := make([]string, len(keys))
	for i, k := range keys {
		h := autoColumnsPlain(header[k], headerMax)
		if h == "" {
			if i == 0 && ac.DefaultFirstHeader != "" {
				h = strings.TrimSpace(stripInvisibleSmugglingChars(ac.DefaultFirstHeader))
			} else if ac.HeaderFallback != "" {
				h = strings.TrimSpace(stripInvisibleSmugglingChars(strings.ReplaceAll(ac.HeaderFallback, "{n}", strconv.Itoa(i+1))))
			} else {
				h = k
			}
		}
		rawHeaders[i] = h
		headers[i] = escapeMarkdownBrackets(h)
	}
	return autoColumnsTable{keys: keys, headers: headers, rawHeaders: rawHeaders}
}

// cells renders one row's cells (plain text, Markdown brackets escaped, emptyValue for blanks). nonEmpty reports
// whether any cell had a value before emptyValue was substituted (P23 `skipEmptyRows`).
func (t autoColumnsTable) cells(ac *AutoColumnsSpec, row map[string]any) (out []string, nonEmpty bool) {
	cellMax := ac.CellMaxChars
	if cellMax <= 0 {
		cellMax = defaultAutoColumnsCellChars
	}
	emptyStr := "-"
	if ac.EmptyValue != nil {
		emptyStr = *ac.EmptyValue
	}
	out = make([]string, len(t.keys))
	for i, k := range t.keys {
		if v := autoColumnsPlain(row[k], cellMax); v != "" {
			out[i] = escapeMarkdownBrackets(v)
			nonEmpty = true
		} else {
			out[i] = emptyStr
		}
	}
	return out, nonEmpty
}

// addRecordFields writes the row's auto record fields into rec. They are written after `recordFields` /
// `recordTypes`, so a data key of the same name wins.
func (t autoColumnsTable) addRecordFields(ac *AutoColumnsSpec, row map[string]any, rec map[string]any) {
	r := ac.Records
	maxChars := r.MaxChars
	if maxChars <= 0 {
		maxChars = defaultAutoColumnsCellChars
	}
	if r.Keys == "headers" || r.Keys == "headersSnake" {
		for i, k := range t.keys {
			recKey := ""
			if i == 0 && r.Col0Key != "" {
				recKey = r.Col0Key
			} else if r.Keys == "headers" {
				if i < len(t.rawHeaders) && t.rawHeaders[i] != "" {
					recKey = t.rawHeaders[i]
				} else {
					recKey = k
				}
			} else {
				rh := ""
				if i < len(t.rawHeaders) {
					rh = t.rawHeaders[i]
				}
				recKey = normalizeHeaderIdentifier(rh)
				if recKey == "" {
					recKey = "col" + strconv.Itoa(i+1)
				}
			}
			if recKey == "" || recKey == "__proto__" || recKey == "constructor" || recKey == "prototype" {
				continue
			}
			rawVal, hasKey := row[k]
			v := autoColumnsPlain(rawVal, maxChars)
			if v != "" || (r.KeepEmptyValues && hasKey) {
				rec[recKey] = v
			}
		}
		return
	}
	if r.Keys != "row" {
		for _, k := range t.keys {
			rawVal, hasKey := row[k]
			v := autoColumnsPlain(rawVal, maxChars)
			if v != "" || (r.KeepEmptyValues && hasKey) {
				rec[k] = v
			}
		}
		return
	}
	maxFields := r.MaxFields
	if maxFields <= 0 {
		maxFields = MaxAutoColumnsRecordFields
	}
	added := 0
	for _, k := range autoColumnsRowKeys(row, ac.Exclude) {
		if added >= maxFields {
			break
		}
		rawVal, hasKey := row[k]
		v := autoColumnsPlain(rawVal, maxChars)
		if v != "" || (r.KeepEmptyValues && hasKey) {
			rec[k] = v
			added++
		}
	}
}
