package dsl

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// PRIMITIVES-RFC P11 line readers: one bounded text source for non-JSON, non-HTML bodies.
//
//   - `source.kind: delimited` reads CSV / TSV through encoding/csv with header projection (key case, required
//     headers, minimum width), comment lines, skipped descriptor rows, strict quote / field-count modes, a per-row
//     `where` filter whose matches are counted over the whole bounded input, and Range-cut partial last lines.
//   - `source.kind: text` with `text.mode: lines` turns each kept line into a row, with prefix-classified lines
//     that set a root field (`set`) or a field copied onto later rows (`sticky`).
//   - `text.mode: keyValue` splits `key<sep>value` lines into ordered entries, per-key value lists, the key order,
//     and optional blocks ended by a blank line (or by a key that repeats inside the open block).
//
// Both text modes share line handling: lines are trimmed, blank lines skipped, `skipBlocks` regions (for example
// OpenPGP cleartext armor) dropped whole, one `stripPrefixes` prefix removed, and `commentPrefixes` lines dropped.
// Every loop is bounded by the input byte cap and the line, row, block and value caps below; work is linear.

// utf8BOM is the byte order mark the readers strip from the start of a body.
const utf8BOM = "\xef\xbb\xbf"

// P11 bounds.
const (
	// MaxTextLines caps the physical lines a `lines` / `keyValue` reader visits.
	MaxTextLines = 5000
	// MaxTextLineRows caps the rows (lines or entries) kept for Stage 2 (= MaxCollectionItems).
	MaxTextLineRows = MaxCollectionItems
	// MaxTextLineBlocks caps the `keyValue` blocks kept.
	MaxTextLineBlocks = 1000
	// MaxTextLineValuesPerKey caps the values kept per key in `fields` (the typed-array element cap).
	MaxTextLineValuesPerKey = 256
	// MaxLineReaderListEntries caps prefix lists, header lists and `newBlockOnRepeat`.
	MaxLineReaderListEntries = 16
	// MaxLineReaderPrefixBytes caps every prefix, block marker and separator.
	MaxLineReaderPrefixBytes = 64
	// MaxLineReaderSkipBlocks caps `skipBlocks`.
	MaxLineReaderSkipBlocks = 8
	// MaxLineReaderFields caps `set` and `sticky`.
	MaxLineReaderFields = 8
	// MaxLineReaderAllowKeys caps `allowKeys`.
	MaxLineReaderAllowKeys = 64
	// MaxLineReaderLineBytes caps `maxLineBytes`.
	MaxLineReaderLineBytes = 64 << 10
	// MaxLineReaderRejectChars caps `rejectChars`.
	MaxLineReaderRejectChars = 32
	// MaxDelimitedSkipRows caps `delimited.skipRows`.
	MaxDelimitedSkipRows = 16
	// MaxDelimitedNullValues caps `delimited.nullValues`.
	MaxDelimitedNullValues = 8
	// MaxDelimitedNullValueBytes caps one entry in `delimited.nullValues`.
	MaxDelimitedNullValueBytes = 16
	// MaxDelimitedHeaderFirstCells caps `delimited.headerFirstCell`.
	MaxDelimitedHeaderFirstCells = 8
	// MaxDelimitedHeaderFallbackKeys caps `delimited.headerFallbackKeys`.
	MaxDelimitedHeaderFallbackKeys = 4
	// MaxDelimitedScanRows caps the records a delimited reader visits, kept or only counted.
	MaxDelimitedScanRows = 100000
)

// LineReaderSpec configures `text.mode: lines` and `text.mode: keyValue` (PRIMITIVES-RFC P11).
type LineReaderSpec struct {
	MaxLines        int             `json:"maxLines,omitempty"`        // physical lines read (<= MaxTextLines; default MaxTextLines)
	CommentPrefixes []string        `json:"commentPrefixes,omitempty"` // lines starting with any of these are skipped
	StripPrefixes   []string        `json:"stripPrefixes,omitempty"`   // the first matching prefix is removed once, then the line is re-trimmed
	SkipBlocks      []LineBlockSpec `json:"skipBlocks,omitempty"`      // regions dropped whole (start line through end line)
	RejectChars     string          `json:"rejectChars,omitempty"`     // lines containing any of these bytes are dropped
	MaxLineBytes    int             `json:"maxLineBytes,omitempty"`    // longer lines are dropped (0 = no limit beyond the input cap)

	// `lines` mode:
	Set    []LinePrefixField `json:"set,omitempty"`    // a line starting with prefix sets a root field to the rest of the line (last wins)
	Sticky []LinePrefixField `json:"sticky,omitempty"` // a line starting with prefix sets a field copied onto every later row

	// `keyValue` mode:
	Sep              string   `json:"sep,omitempty"`              // separator, split at its first occurrence (default ":")
	KeyCase          string   `json:"keyCase,omitempty"`          // "" (as written) | "lower"
	AllowKeys        []string `json:"allowKeys,omitempty"`        // keep only these keys (compared after keyCase)
	Blocks           string   `json:"blocks,omitempty"`           // "" | "blank": a blank line ends the open block
	NewBlockOnRepeat []string `json:"newBlockOnRepeat,omitempty"` // a listed key already in the open block starts a new block

	IntoField string `json:"intoField,omitempty"` // rows field: "lines" (lines mode) or "entries" (keyValue mode)
}

// LineBlockSpec is a skipped region: it opens on a line starting with Start and closes on a line starting with
// End, or on the next blank line when End is empty. Both marker lines are skipped.
type LineBlockSpec struct {
	Start string `json:"start"`
	End   string `json:"end,omitempty"`
}

// LinePrefixField maps a literal line prefix to a field name.
type LinePrefixField struct {
	Prefix string `json:"prefix"`
	Field  string `json:"field"`
}

// ── CSV / TSV (`source.kind: delimited`) ────────────────────────────────────────────────────────

func readDelimitedSource(input Input, spec *DelimitedSpec) (*stage1Result, bool) {
	var ds DelimitedSpec
	if spec != nil {
		ds = *spec
	}
	maxBytes := ds.MaxBytes
	if maxBytes <= 0 || maxBytes > MaxDelimitedBytes {
		maxBytes = MaxDelimitedBytes
	}
	maxRows := ds.MaxRows
	if maxRows <= 0 || maxRows > MaxDelimitedRows {
		maxRows = MaxDelimitedRows
	}

	raw := strings.TrimPrefix(input.Body, utf8BOM)
	if len(raw) > maxBytes {
		raw = truncateUTF8BytesSafe(raw, maxBytes)
	}
	if strings.TrimSpace(raw) == "" || isLikelyHTMLSoft404(raw) {
		return nil, false
	}
	partialLastLine := !strings.HasSuffix(raw, "\n")
	if ds.DropPartialLastLine && partialLastLine {
		// Keep the header line even when it is the only terminated line.
		if last := strings.LastIndexByte(raw, '\n'); last > strings.IndexByte(raw, '\n') {
			raw = raw[:last+1]
		}
	}

	sepRune := ','
	for _, r := range ds.Sep {
		sepRune = r
		break
	}
	var readNext func() ([]string, error)
	if ds.DisableQuotes {
		sepStr := string(sepRune)
		rem := raw
		firstFields := -1
		readNext = func() ([]string, error) {
			for {
				if rem == "" {
					return nil, io.EOF
				}
				var line string
				if nl := strings.IndexByte(rem, '\n'); nl >= 0 {
					line = rem[:nl]
					rem = rem[nl+1:]
				} else {
					line = rem
					rem = ""
				}
				line = strings.TrimSuffix(line, "\r")
				if line == "" {
					continue
				}
				if ds.Comment != "" && strings.HasPrefix(line, ds.Comment[:1]) {
					continue
				}
				fields := strings.Split(line, sepStr)
				if ds.FixedFields {
					if firstFields < 0 {
						firstFields = len(fields)
					} else if len(fields) != firstFields {
						return nil, csv.ErrFieldCount
					}
				}
				return fields, nil
			}
		}
	} else {
		cr := csv.NewReader(strings.NewReader(raw))
		cr.Comma = sepRune
		cr.FieldsPerRecord = -1
		if ds.FixedFields {
			cr.FieldsPerRecord = 0
		}
		cr.LazyQuotes = !ds.StrictQuotes
		if ds.Comment != "" {
			cr.Comment = rune(ds.Comment[0])
		}
		readNext = cr.Read
	}
	lowerKeys := ds.HeaderCase == "lower"
	var nullSet map[string]bool
	if len(ds.NullValues) > 0 {
		nullSet = make(map[string]bool, len(ds.NullValues))
		for _, nv := range ds.NullValues {
			nullSet[nv] = true
		}
	}

	hasHeader := ds.Header == nil || *ds.Header
	var headers []string
	var preambleMap map[string]any
	if len(ds.Columns) > 0 {
		headers = append([]string(nil), ds.Columns...)
		if len(headers) > MaxDelimitedCols {
			headers = headers[:MaxDelimitedCols]
		}
		if hasHeader {
			_, _ = readNext()
		}
	} else if len(ds.HeaderFirstCell) > 0 {
		wantFirst := make(map[string]bool, len(ds.HeaderFirstCell))
		for _, wf := range ds.HeaderFirstCell {
			wantFirst[asciiLowerString(strings.TrimSpace(strings.TrimSuffix(wf, ":")))] = true
		}
		if ds.PreambleField != "" {
			preambleMap = make(map[string]any)
		}
		var hdrRec []string
		preambleRows := 0
		nonEmptySeen := 0
		for scannedHdr := 0; scannedHdr < MaxDelimitedScanRows && nonEmptySeen <= MaxDelimitedSkipRows; scannedHdr++ {
			cand, err := readNext()
			if err != nil {
				return nil, false
			}
			nonEmpty := false
			for _, cell := range cand {
				if strings.TrimSpace(cell) != "" {
					nonEmpty = true
					break
				}
			}
			if !nonEmpty {
				continue
			}
			nonEmptySeen++
			c0 := asciiLowerString(strings.TrimSpace(strings.TrimSuffix(cand[0], ":")))
			if wantFirst[c0] {
				hdrRec = cand
				if preambleMap != nil {
					preambleMap["_matchedKey"] = c0
					preambleMap["_count"] = preambleRows
				}
				break
			}
			if preambleMap != nil && c0 != "" {
				vCap := minInt(len(cand)-1, MaxDelimitedCols)
				vals := make([]any, vCap)
				for j := 0; j < vCap; j++ {
					vals[j] = strings.TrimSpace(cand[j+1])
				}
				preambleMap[c0] = vals
				preambleRows++
			}
		}
		if hdrRec == nil {
			return nil, false
		}
		if preambleMap != nil && len(ds.HeaderFallbackKeys) > 0 {
			restBlank := true
			for _, cell := range hdrRec[1:] {
				if strings.TrimSpace(cell) != "" {
					restBlank = false
					break
				}
			}
			if restBlank {
				for _, fk := range ds.HeaderFallbackKeys {
					fkl := asciiLowerString(strings.TrimSpace(strings.TrimSuffix(fk, ":")))
					if fbArr, ok := preambleMap[fkl].([]any); ok && len(fbArr) > 0 {
						hasAny := false
						rebuilt := make([]string, 1, 1+len(fbArr))
						rebuilt[0] = hdrRec[0]
						for _, el := range fbArr {
							s := strings.TrimSpace(ScalarToString(el))
							if s != "" {
								hasAny = true
							}
							rebuilt = append(rebuilt, s)
						}
						if hasAny {
							hdrRec = rebuilt
							break
						}
					}
				}
			}
		}
		if len(hdrRec) < ds.MinColumns {
			return nil, false
		}
		colCap := minInt(len(hdrRec), MaxDelimitedCols)
		headers = make([]string, colCap)
		for i := 0; i < colCap; i++ {
			h := strings.TrimSpace(hdrRec[i])
			if lowerKeys {
				h = strings.ToLower(h)
			}
			if h == "" {
				h = "col" + strconv.Itoa(i)
			}
			headers[i] = h
		}
	} else if hasHeader {
		var hdrRec []string
		for scannedHdr := 0; scannedHdr < MaxDelimitedScanRows; scannedHdr++ {
			cand, err := readNext()
			if err != nil {
				return nil, false
			}
			nonEmpty := false
			for _, cell := range cand {
				if strings.TrimSpace(cell) != "" {
					nonEmpty = true
					break
				}
			}
			if nonEmpty {
				hdrRec = cand
				break
			}
		}
		if hdrRec == nil || len(hdrRec) < ds.MinColumns {
			return nil, false
		}
		colCap := minInt(len(hdrRec), MaxDelimitedCols)
		headers = make([]string, colCap)
		for i := 0; i < colCap; i++ {
			h := strings.TrimSpace(hdrRec[i])
			if lowerKeys {
				h = strings.ToLower(h)
			}
			if h == "" {
				h = "col" + strconv.Itoa(i)
			}
			headers[i] = h
		}
	}
	if !delimitedHeadersSatisfy(headers, ds.RequireHeaders, ds.RequireAnyHeaders) {
		return nil, false
	}
	var skippedRows []any
	for len(skippedRows) < ds.SkipRows && len(skippedRows) < MaxDelimitedSkipRows {
		skRec, err := readNext()
		if err != nil {
			break
		}
		skCap := minInt(len(skRec), MaxDelimitedCols)
		nonEmpty := false
		parts := make([]string, skCap)
		for j := 0; j < skCap; j++ {
			parts[j] = strings.TrimSpace(skRec[j])
			if parts[j] != "" {
				nonEmpty = true
			}
		}
		if !nonEmpty {
			continue
		}
		skippedRows = append(skippedRows, strings.Join(parts, string(sepRune)))
	}

	rows := make([]any, 0, 32)
	matched := 0
	scanTruncated := false
	maxColCap := len(headers)
	for scanned := 0; ; scanned++ {
		if scanned >= MaxDelimitedScanRows {
			scanTruncated = true
			break
		}
		rec, err := readNext()
		if err == io.EOF {
			break
		}
		if err != nil {
			// A malformed or Range-cut record ends the read; fail closed only when nothing was kept.
			if len(rows) > 0 {
				break
			}
			return nil, false
		}
		if ds.SkipShortRows && len(headers) > 0 && len(rec) < len(headers) {
			continue
		}
		colCap := minInt(len(rec), MaxDelimitedCols)
		if colCap > maxColCap {
			maxColCap = colCap
		}
		nonEmptyCells := 0
		rowMap := make(map[string]any, colCap)
		for i := 0; i < colCap; i++ {
			v := strings.TrimSpace(rec[i])
			if v != "" {
				nonEmptyCells++
			}
			if nullSet[v] {
				v = ""
			}
			key := ""
			if i < len(headers) && headers[i] != "" {
				key = headers[i]
			} else {
				key = "col" + strconv.Itoa(i)
			}
			rowMap[key] = v
		}
		if nonEmptyCells == 0 || (ds.MinNonEmptyCells > 0 && nonEmptyCells < ds.MinNonEmptyCells) {
			continue
		}
		if ds.Where != nil && !EvalCondition(*ds.Where, rowMap, rowMap, nil) {
			continue
		}
		matched++
		if len(rows) < maxRows {
			rows = append(rows, rowMap)
		}
	}
	if len(rows) == 0 && len(headers) == 0 {
		return nil, false
	}

	into := ds.IntoField
	if into == "" {
		into = "rows"
	}
	hdrAny := make([]any, len(headers))
	for i, h := range headers {
		hdrAny[i] = h
	}
	colOrder := make([]string, 0, maxColCap)
	seenCol := make(map[string]bool, maxColCap)
	for i := 0; i < maxColCap; i++ {
		key := ""
		if i < len(headers) && headers[i] != "" {
			key = headers[i]
		} else {
			key = "col" + strconv.Itoa(i)
		}
		if !seenCol[key] {
			seenCol[key] = true
			colOrder = append(colOrder, key)
		}
	}
	rootObj := map[string]any{
		into:              rows,
		"headers":         hdrAny,
		"skippedRows":     skippedRows,
		"rowCount":        len(rows),
		"matchedRows":     matched,
		"partialLastLine": partialLastLine,
		"scanTruncated":   scanTruncated,
		"bodyBytes":       len(input.Body),
	}
	if ds.PreambleField != "" && preambleMap != nil {
		rootObj[ds.PreambleField] = preambleMap
	}
	return &stage1Result{
		rootObj:           rootObj,
		delimitedInto:     into,
		delimitedColOrder: colOrder,
	}, true
}

func delimitedHeadersSatisfy(headers, all, anyOf []string) bool {
	if len(all) == 0 && len(anyOf) == 0 {
		return true
	}
	has := make(map[string]bool, len(headers))
	for _, h := range headers {
		has[h] = true
	}
	for _, h := range all {
		if !has[h] {
			return false
		}
	}
	if len(anyOf) == 0 {
		return true
	}
	for _, h := range anyOf {
		if has[h] {
			return true
		}
	}
	return false
}

// ── Lines and key/value lines (`text.mode: lines | keyValue`) ───────────────────────────────────

// lineScanner applies the line handling both text modes share.
type lineScanner struct {
	spec    LineReaderSpec
	inBlock int // index into SkipBlocks + 1; 0 when outside a skipped region
}

// next classifies one physical line. It returns the cleaned line and false when the line is consumed (blank,
// skipped region, comment, rejected). blank reports a blank line outside a skipped region.
func (ls *lineScanner) next(rawLine string) (line string, keep bool, blank bool) {
	line = strings.TrimSpace(rawLine)
	if ls.inBlock > 0 {
		end := ls.spec.SkipBlocks[ls.inBlock-1].End
		if (end == "" && line == "") || (end != "" && strings.HasPrefix(line, end)) {
			ls.inBlock = 0
		}
		return "", false, false
	}
	if line == "" {
		return "", false, true
	}
	for i, b := range ls.spec.SkipBlocks {
		if strings.HasPrefix(line, b.Start) {
			ls.inBlock = i + 1
			return "", false, false
		}
	}
	for _, p := range ls.spec.StripPrefixes {
		if strings.HasPrefix(line, p) {
			line = strings.TrimSpace(line[len(p):])
			break
		}
	}
	if line == "" {
		return "", false, false
	}
	return line, true, false
}

func (ls *lineScanner) isComment(line string) bool {
	for _, p := range ls.spec.CommentPrefixes {
		if strings.HasPrefix(line, p) {
			return true
		}
	}
	return false
}

func (ls *lineScanner) rejected(line string) bool {
	if ls.spec.MaxLineBytes > 0 && len(line) > ls.spec.MaxLineBytes {
		return true
	}
	return ls.spec.RejectChars != "" && strings.ContainsAny(line, ls.spec.RejectChars)
}

// readLineSource runs `lines` / `keyValue` over an already BOM-stripped, byte-capped and invisible-stripped body.
func readLineSource(body, mode string, spec *LineReaderSpec) (*stage1Result, bool) {
	var ls lineScanner
	if spec != nil {
		ls.spec = *spec
	}
	maxLines := ls.spec.MaxLines
	if maxLines <= 0 || maxLines > MaxTextLines {
		maxLines = MaxTextLines
	}
	if mode == "keyValue" {
		return readKeyValueLines(body, &ls, maxLines)
	}

	sticky := make(map[string]string, len(ls.spec.Sticky))
	rootObj := map[string]any{}
	rows := make([]any, 0, 32)
	count := 0
	truncated := false
	lineNo := 0
	for rest := body; rest != ""; {
		var raw string
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			raw, rest = rest[:nl], rest[nl+1:]
		} else {
			raw, rest = rest, ""
		}
		lineNo++
		if lineNo > maxLines {
			truncated = true
			break
		}
		line, keep, _ := ls.next(raw)
		if !keep {
			continue
		}
		if f, val, ok := matchLinePrefixField(line, ls.spec.Set); ok {
			rootObj[f] = val
			continue
		}
		if f, val, ok := matchLinePrefixField(line, ls.spec.Sticky); ok {
			sticky[f] = val
			continue
		}
		if ls.isComment(line) || ls.rejected(line) {
			continue
		}
		count++
		if len(rows) >= MaxTextLineRows {
			continue
		}
		row := make(map[string]any, 2+len(sticky))
		for k, v := range sticky {
			if v != "" {
				row[k] = v
			}
		}
		row["text"] = line
		row["line"] = lineNo
		rows = append(rows, row)
	}
	if count == 0 {
		return nil, false
	}
	into := ls.spec.IntoField
	if into == "" {
		into = "lines"
	}
	rootObj[into] = rows
	rootObj["rowCount"] = count
	rootObj["linesTruncated"] = truncated
	return &stage1Result{rootObj: rootObj}, true
}

func matchLinePrefixField(line string, fields []LinePrefixField) (string, string, bool) {
	for _, pf := range fields {
		if strings.HasPrefix(line, pf.Prefix) {
			return pf.Field, strings.TrimSpace(line[len(pf.Prefix):]), true
		}
	}
	return "", "", false
}

func readKeyValueLines(body string, ls *lineScanner, maxLines int) (*stage1Result, bool) {
	sep := ls.spec.Sep
	if sep == "" {
		sep = ":"
	}
	lowerKeys := ls.spec.KeyCase == "lower"
	var allow map[string]bool
	if len(ls.spec.AllowKeys) > 0 {
		allow = make(map[string]bool, len(ls.spec.AllowKeys))
		for _, k := range ls.spec.AllowKeys {
			allow[k] = true
		}
	}
	repeatSplits := make(map[string]bool, len(ls.spec.NewBlockOnRepeat))
	for _, k := range ls.spec.NewBlockOnRepeat {
		repeatSplits[k] = true
	}
	useBlocks := ls.spec.Blocks == "blank"

	entries := make([]any, 0, 32)
	fields := map[string]any{}
	keyIndex := map[string]int{}
	keys := make([]any, 0, 8)
	blocks := make([]any, 0, 4)
	blockCount := 0
	var open map[string]any
	flush := func() {
		if len(open) == 0 {
			return
		}
		blockCount++
		if len(blocks) < MaxTextLineBlocks {
			blocks = append(blocks, open)
		}
		open = nil
	}

	entryCount := 0
	truncated := false
	lineNo := 0
	for rest := body; rest != ""; {
		var raw string
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			raw, rest = rest[:nl], rest[nl+1:]
		} else {
			raw, rest = rest, ""
		}
		lineNo++
		if lineNo > maxLines {
			truncated = true
			break
		}
		line, keep, blank := ls.next(raw)
		if blank && useBlocks {
			flush()
		}
		if !keep || ls.isComment(line) || ls.rejected(line) {
			continue
		}
		at := strings.Index(line, sep)
		if at <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:at])
		val := strings.TrimSpace(line[at+len(sep):])
		if lowerKeys {
			key = strings.ToLower(key)
		}
		if key == "" || val == "" || (allow != nil && !allow[key]) {
			continue
		}
		idx, seen := keyIndex[key]
		if !seen {
			idx = len(keys)
			keyIndex[key] = idx
			keys = append(keys, key)
		}
		if vals, _ := fields[key].([]any); len(vals) < MaxTextLineValuesPerKey {
			fields[key] = append(vals, val)
		}
		if useBlocks {
			if _, dup := open[key]; dup && repeatSplits[key] {
				flush()
			}
			if open == nil {
				open = map[string]any{}
			}
			open[key] = val
		}
		entryCount++
		if len(entries) < MaxTextLineRows {
			entries = append(entries, map[string]any{"key": key, "value": val, "line": lineNo, "keyIndex": idx})
		}
	}
	flush()
	if entryCount == 0 {
		return nil, false
	}
	into := ls.spec.IntoField
	if into == "" {
		into = "entries"
	}
	rootObj := map[string]any{
		into:             entries,
		"fields":         fields,
		"keys":           keys,
		"entryCount":     entryCount,
		"linesTruncated": truncated,
	}
	if useBlocks {
		rootObj["blocks"] = blocks
		rootObj["blockCount"] = blockCount
	}
	return &stage1Result{rootObj: rootObj}, true
}

// ── Validation (shared case table: testdata/line_readers_validation_cases.json) ─────────────────

// lineReaderReservedFields are root/row keys the readers write themselves; `set` / `sticky` cannot reuse them.
var lineReaderReservedFields = map[string]bool{
	"text": true, "line": true, "rowCount": true, "linesTruncated": true, "lines": true,
}

var delimitedReservedFields = map[string]bool{
	"headers": true, "skippedRows": true, "rowCount": true, "matchedRows": true,
	"partialLastLine": true, "scanTruncated": true, "bodyBytes": true,
}

func isLineFieldIdent(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (i > 0 && c >= '0' && c <= '9') {
			continue
		}
		return false
	}
	return true
}

func validateLineReaderList(scope string, list []string, max int) string {
	if len(list) > max {
		return fmt.Sprintf("%s has %d entries (max %d)", scope, len(list), max)
	}
	for _, p := range list {
		if p == "" || len(p) > MaxLineReaderPrefixBytes {
			return fmt.Sprintf("%s entries must be 1..%d bytes", scope, MaxLineReaderPrefixBytes)
		}
	}
	return ""
}

// ValidateLineReaderSource checks the P11 options of `source.delimited` and `source.text`. It returns "" when they
// are valid or unused, else a message relative to the spec. The hub compiler (validateLineReaderSourceV2) returns
// the same messages from the shared case table testdata/line_readers_validation_cases.json.
func ValidateLineReaderSource(src SourceSpec) string {
	if dl := src.Delimited; dl != nil {
		switch dl.Sep {
		case "", ",", "\t", ";", "|":
		default:
			return fmt.Sprintf("source.delimited.sep %q must be one of , \\t ; |", dl.Sep)
		}
		if dl.MaxRows < 0 || dl.MaxRows > MaxDelimitedRows {
			return fmt.Sprintf("source.delimited.maxRows (%d) out of range 0..%d", dl.MaxRows, MaxDelimitedRows)
		}
		if dl.MaxBytes < 0 || dl.MaxBytes > MaxDelimitedBytes {
			return fmt.Sprintf("source.delimited.maxBytes (%d) out of range 0..%d", dl.MaxBytes, MaxDelimitedBytes)
		}
		if len(dl.Columns) > MaxDelimitedCols {
			return fmt.Sprintf("source.delimited.columns has %d entries (max %d)", len(dl.Columns), MaxDelimitedCols)
		}
		if dl.HeaderCase != "" && dl.HeaderCase != "lower" {
			return fmt.Sprintf("source.delimited.headerCase %q must be empty or lower", dl.HeaderCase)
		}
		if msg := validateLineReaderList("source.delimited.requireHeaders", dl.RequireHeaders, MaxLineReaderListEntries); msg != "" {
			return msg
		}
		if msg := validateLineReaderList("source.delimited.requireAnyHeaders", dl.RequireAnyHeaders, MaxLineReaderListEntries); msg != "" {
			return msg
		}
		if dl.MinColumns < 0 || dl.MinColumns > MaxDelimitedCols {
			return fmt.Sprintf("source.delimited.minColumns (%d) out of range 0..%d", dl.MinColumns, MaxDelimitedCols)
		}
		if dl.MinNonEmptyCells < 0 || dl.MinNonEmptyCells > MaxDelimitedCols {
			return fmt.Sprintf("source.delimited.minNonEmptyCells (%d) out of range 0..%d", dl.MinNonEmptyCells, MaxDelimitedCols)
		}
		if dl.Comment != "" {
			c := dl.Comment[0]
			sep := dl.Sep
			if sep == "" {
				sep = ","
			}
			if len(dl.Comment) != 1 || c <= ' ' || c > '~' || c == '"' || dl.Comment == sep {
				return "source.delimited.comment must be one printable ASCII character other than the quote and the separator"
			}
		}
		if dl.SkipRows < 0 || dl.SkipRows > MaxDelimitedSkipRows {
			return fmt.Sprintf("source.delimited.skipRows (%d) out of range 0..%d", dl.SkipRows, MaxDelimitedSkipRows)
		}
		if len(dl.IntoField) > 64 {
			return "source.delimited.intoField must be <= 64 chars"
		}
		if dl.DisableQuotes && dl.StrictQuotes {
			return "source.delimited.disableQuotes and strictQuotes are mutually exclusive"
		}
		if len(dl.NullValues) > MaxDelimitedNullValues {
			return fmt.Sprintf("source.delimited.nullValues has %d entries (max %d)", len(dl.NullValues), MaxDelimitedNullValues)
		}
		for _, nv := range dl.NullValues {
			if nv == "" || len(nv) > MaxDelimitedNullValueBytes {
				return fmt.Sprintf("source.delimited.nullValues entries must be 1..%d bytes", MaxDelimitedNullValueBytes)
			}
		}
		if len(dl.HeaderFirstCell) > 0 {
			if len(dl.Columns) > 0 || (dl.Header != nil && !*dl.Header) {
				return "source.delimited.headerFirstCell cannot be combined with columns or header: false"
			}
			if msg := validateLineReaderList("source.delimited.headerFirstCell", dl.HeaderFirstCell, MaxDelimitedHeaderFirstCells); msg != "" {
				return msg
			}
		}
		if dl.PreambleField != "" {
			if len(dl.HeaderFirstCell) == 0 {
				return "source.delimited.preambleField requires headerFirstCell"
			}
			into := dl.IntoField
			if into == "" {
				into = "rows"
			}
			if !isLineFieldIdent(dl.PreambleField) || dl.PreambleField == into || delimitedReservedFields[dl.PreambleField] {
				return fmt.Sprintf("source.delimited.preambleField %q must be a non-reserved identifier", dl.PreambleField)
			}
		}
		if len(dl.HeaderFallbackKeys) > 0 {
			if dl.PreambleField == "" {
				return "source.delimited.headerFallbackKeys requires preambleField"
			}
			if msg := validateLineReaderList("source.delimited.headerFallbackKeys", dl.HeaderFallbackKeys, MaxDelimitedHeaderFallbackKeys); msg != "" {
				return msg
			}
		}
	}
	tx := src.Text
	if tx == nil {
		return ""
	}
	switch tx.Mode {
	case "", "plain", "yaml_frontmatter_card", "code_or_markdown_by_path", "lines", "keyValue":
	default:
		return fmt.Sprintf("source.text.mode %q must be one of plain, yaml_frontmatter_card, code_or_markdown_by_path, lines, keyValue", tx.Mode)
	}
	lr := tx.Lines
	if lr == nil {
		return ""
	}
	if tx.Mode != "lines" && tx.Mode != "keyValue" {
		return "source.text.lines requires mode lines or keyValue"
	}
	if lr.MaxLines < 0 || lr.MaxLines > MaxTextLines {
		return fmt.Sprintf("source.text.lines.maxLines (%d) out of range 0..%d", lr.MaxLines, MaxTextLines)
	}
	if msg := validateLineReaderList("source.text.lines.commentPrefixes", lr.CommentPrefixes, MaxLineReaderListEntries); msg != "" {
		return msg
	}
	if msg := validateLineReaderList("source.text.lines.stripPrefixes", lr.StripPrefixes, MaxLineReaderListEntries); msg != "" {
		return msg
	}
	if len(lr.SkipBlocks) > MaxLineReaderSkipBlocks {
		return fmt.Sprintf("source.text.lines.skipBlocks has %d entries (max %d)", len(lr.SkipBlocks), MaxLineReaderSkipBlocks)
	}
	for i, b := range lr.SkipBlocks {
		if b.Start == "" || len(b.Start) > MaxLineReaderPrefixBytes || len(b.End) > MaxLineReaderPrefixBytes {
			return fmt.Sprintf("source.text.lines.skipBlocks[%d] start must be 1..%d bytes and end at most %d bytes", i, MaxLineReaderPrefixBytes, MaxLineReaderPrefixBytes)
		}
	}
	if len(lr.RejectChars) > MaxLineReaderRejectChars {
		return fmt.Sprintf("source.text.lines.rejectChars must be <= %d bytes", MaxLineReaderRejectChars)
	}
	if lr.MaxLineBytes < 0 || lr.MaxLineBytes > MaxLineReaderLineBytes {
		return fmt.Sprintf("source.text.lines.maxLineBytes (%d) out of range 0..%d", lr.MaxLineBytes, MaxLineReaderLineBytes)
	}
	if len(lr.IntoField) > 64 {
		return "source.text.lines.intoField must be <= 64 chars"
	}
	if tx.Mode == "lines" {
		if lr.Sep != "" || lr.KeyCase != "" || len(lr.AllowKeys) > 0 || lr.Blocks != "" || len(lr.NewBlockOnRepeat) > 0 {
			return "source.text.lines: sep, keyCase, allowKeys, blocks and newBlockOnRepeat only apply to mode keyValue"
		}
		for _, grp := range []struct {
			name string
			list []LinePrefixField
		}{{"set", lr.Set}, {"sticky", lr.Sticky}} {
			if len(grp.list) > MaxLineReaderFields {
				return fmt.Sprintf("source.text.lines.%s has %d entries (max %d)", grp.name, len(grp.list), MaxLineReaderFields)
			}
			for i, pf := range grp.list {
				if pf.Prefix == "" || len(pf.Prefix) > MaxLineReaderPrefixBytes {
					return fmt.Sprintf("source.text.lines.%s[%d].prefix must be 1..%d bytes", grp.name, i, MaxLineReaderPrefixBytes)
				}
				if !isLineFieldIdent(pf.Field) || lineReaderReservedFields[pf.Field] || pf.Field == lr.IntoField {
					return fmt.Sprintf("source.text.lines.%s[%d].field %q must be an identifier other than text, line, rowCount, linesTruncated, lines and intoField", grp.name, i, pf.Field)
				}
			}
		}
		return ""
	}
	if len(lr.Set) > 0 || len(lr.Sticky) > 0 {
		return "source.text.lines: set and sticky only apply to mode lines"
	}
	if len(lr.Sep) > MaxLineReaderPrefixBytes || strings.TrimSpace(lr.Sep) != lr.Sep {
		return fmt.Sprintf("source.text.lines.sep must be at most %d bytes with no surrounding whitespace", MaxLineReaderPrefixBytes)
	}
	if lr.KeyCase != "" && lr.KeyCase != "lower" {
		return fmt.Sprintf("source.text.lines.keyCase %q must be empty or lower", lr.KeyCase)
	}
	if msg := validateLineReaderList("source.text.lines.allowKeys", lr.AllowKeys, MaxLineReaderAllowKeys); msg != "" {
		return msg
	}
	if lr.Blocks != "" && lr.Blocks != "blank" {
		return fmt.Sprintf("source.text.lines.blocks %q must be empty or blank", lr.Blocks)
	}
	if msg := validateLineReaderList("source.text.lines.newBlockOnRepeat", lr.NewBlockOnRepeat, MaxLineReaderListEntries); msg != "" {
		return msg
	}
	if len(lr.NewBlockOnRepeat) > 0 && lr.Blocks == "" {
		return "source.text.lines.newBlockOnRepeat requires blocks blank"
	}
	return ""
}

// MaxSectionRecordLimit bounds SectionSpec.RecordLimit (the emitter's section row cap).
const MaxSectionRecordLimit = 500

// ValidateSectionRecordLimit checks the P11 section `recordLimit` and returns an empty message when it is valid
// or unset. The hub mirror is validateSectionRecordLimitV2 in hub/scripts/adapter-schema-and-docs.mjs.
func ValidateSectionRecordLimit(sec SectionSpec) string {
	if sec.RecordLimit == 0 {
		return ""
	}
	if sec.RecordLimit < 0 || sec.RecordLimit > MaxSectionRecordLimit {
		return fmt.Sprintf("recordLimit (%d) out of range 0..%d", sec.RecordLimit, MaxSectionRecordLimit)
	}
	columnsRecords := len(sec.Columns) > 0 && (len(sec.RecordFields) > 0 || len(sec.RecordTypes) > 0)
	// DSL v2 batch 18: a P7 autoColumns table that emits `records` takes the same cap.
	autoColumnsRecords := sec.AutoColumns != nil && sec.AutoColumns.Records != nil
	if !columnsRecords && !autoColumnsRecords {
		return "recordLimit requires columns with recordFields or recordTypes, or autoColumns with records"
	}
	return ""
}
