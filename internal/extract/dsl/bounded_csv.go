package dsl

import (
	"encoding/csv"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// BoundedCSVQuoteMode selects how BoundedCSVReader handles quotation marks and line endings.
type BoundedCSVQuoteMode int

const (
	// CSVQuotesLazy follows encoding/csv with LazyQuotes enabled.
	CSVQuotesLazy BoundedCSVQuoteMode = iota
	// CSVQuotesStrict follows encoding/csv with LazyQuotes disabled.
	CSVQuotesStrict
	// CSVQuotesNone splits physical lines on the delimiter without treating quotes specially.
	CSVQuotesNone
	// CSVQuotesPermissive enters quotes only at the start of a field, unescapes doubled quotes,
	// ends the quoted state on a single quote while keeping trailing bytes, and reports blank rows.
	CSVQuotesPermissive
)

// BoundedCSVOptions configures BoundedCSVReader.
type BoundedCSVOptions struct {
	Comma        rune
	Comment      rune
	QuoteMode    BoundedCSVQuoteMode
	FixedFields  bool
	MaxKeepCols  int // maximum cells retained per record (0 = unlimited)
	MaxCellBytes int // maximum bytes retained per kept cell (0 = unlimited)
}

// BoundedCSVReader scans delimited text row by row while capping retained cells and cell bytes.
// Cells beyond MaxKeepCols are still scanned for quote boundaries, total column count, FixedFields
// checks, and non-blank detection without allocating strings or growing the returned slice.
type BoundedCSVReader struct {
	src          string
	pos          int
	opts         BoundedCSVOptions
	commaStr     string
	commaLen     int
	expectedCols int
	fieldBuf     strings.Builder
}

// NewBoundedCSVReader returns a reader over src using opts.
func NewBoundedCSVReader(src string, opts BoundedCSVOptions) *BoundedCSVReader {
	if opts.Comma == 0 {
		opts.Comma = ','
	}
	commaStr := string(opts.Comma)
	return &BoundedCSVReader{
		src:          src,
		opts:         opts,
		commaStr:     commaStr,
		commaLen:     len(commaStr),
		expectedCols: -1,
	}
}

// Read returns the next record's kept cells.
func (r *BoundedCSVReader) Read() ([]string, error) {
	cells, _, _, err := r.NextRow(true)
	return cells, err
}

// NextRow reads the next record. When keepCells is false, cells are not allocated or returned,
// while totalCols, hasContent, and FixedFields checks remain accurate.
func (r *BoundedCSVReader) NextRow(keepCells bool) (cells []string, totalCols int, hasContent bool, err error) {
	switch r.opts.QuoteMode {
	case CSVQuotesNone:
		return r.nextUnquoted(keepCells)
	case CSVQuotesPermissive:
		return r.nextPermissive(keepCells)
	default:
		return r.nextRFC4180(keepCells)
	}
}

type contentTracker struct {
	nonBlank bool
	pending  [utf8.UTFMax]byte
	pendLen  int
}

func (ct *contentTracker) addByte(b byte) {
	if ct.nonBlank {
		return
	}
	if b < utf8.RuneSelf {
		if b != ' ' && b != '\t' && b != '\n' && b != '\v' && b != '\f' && b != '\r' {
			ct.nonBlank = true
			ct.pendLen = 0
		}
		return
	}
	ct.pending[ct.pendLen] = b
	ct.pendLen++
	if utf8.FullRune(ct.pending[:ct.pendLen]) || ct.pendLen == utf8.UTFMax {
		rn, _ := utf8.DecodeRune(ct.pending[:ct.pendLen])
		ct.pendLen = 0
		if !unicode.IsSpace(rn) {
			ct.nonBlank = true
		}
	}
}

func (ct *contentTracker) flush() {
	if !ct.nonBlank && ct.pendLen > 0 {
		// Incomplete trailing UTF-8 sequence decodes as RuneError, which is non-space.
		ct.nonBlank = true
		ct.pendLen = 0
	}
}

func (ct *contentTracker) addString(s string) {
	if ct.nonBlank {
		return
	}
	if strings.TrimSpace(s) != "" {
		ct.nonBlank = true
	}
}

func (r *BoundedCSVReader) writeFieldByte(keep bool, b byte) {
	if !keep {
		return
	}
	if r.opts.MaxCellBytes > 0 && r.fieldBuf.Len() >= r.opts.MaxCellBytes+utf8.UTFMax {
		return
	}
	r.fieldBuf.WriteByte(b)
}

func (r *BoundedCSVReader) writeFieldString(keep bool, s string) {
	if !keep || s == "" {
		return
	}
	if r.opts.MaxCellBytes > 0 {
		lim := r.opts.MaxCellBytes + utf8.UTFMax
		rem := lim - r.fieldBuf.Len()
		if rem <= 0 {
			return
		}
		if len(s) > rem {
			s = s[:rem]
		}
	}
	r.fieldBuf.WriteString(s)
}

func (r *BoundedCSVReader) takeField(keep bool) string {
	if !keep {
		r.fieldBuf.Reset()
		return ""
	}
	s := r.fieldBuf.String()
	r.fieldBuf.Reset()
	if r.opts.MaxCellBytes > 0 && len(s) > r.opts.MaxCellBytes {
		cut := r.opts.MaxCellBytes
		for cut > 0 && (s[cut]&0xC0) == 0x80 {
			cut--
		}
		s = s[:cut]
	}
	return s
}

func (r *BoundedCSVReader) keepCol(keepCells bool, colIdx int) bool {
	return keepCells && (r.opts.MaxKeepCols <= 0 || colIdx < r.opts.MaxKeepCols)
}

func (r *BoundedCSVReader) checkFixedFields(totalCols int) error {
	if !r.opts.FixedFields {
		return nil
	}
	if r.expectedCols < 0 {
		r.expectedCols = totalCols
		return nil
	}
	if totalCols != r.expectedCols {
		return csv.ErrFieldCount
	}
	return nil
}

func (r *BoundedCSVReader) matchCommaAt(i int) bool {
	if r.commaLen == 1 {
		return i < len(r.src) && r.src[i] == r.commaStr[0]
	}
	return strings.HasPrefix(r.src[i:], r.commaStr)
}

func (r *BoundedCSVReader) nextUnquoted(keepCells bool) ([]string, int, bool, error) {
	for r.pos < len(r.src) {
		var line string
		rest := r.src[r.pos:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			line = rest[:nl]
			r.pos += nl + 1
		} else {
			line = rest
			r.pos = len(r.src)
		}
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		if r.opts.Comment != 0 {
			if rn, _ := utf8.DecodeRuneInString(line); rn == r.opts.Comment {
				continue
			}
		}
		var cells []string
		var ct contentTracker
		colIdx := 0
		start := 0
		for {
			idx := strings.Index(line[start:], r.commaStr)
			var part string
			if idx < 0 {
				part = line[start:]
			} else {
				part = line[start : start+idx]
			}
			ct.addString(part)
			if r.keepCol(keepCells, colIdx) {
				if r.opts.MaxCellBytes > 0 && len(part) > r.opts.MaxCellBytes {
					cut := r.opts.MaxCellBytes
					for cut > 0 && (part[cut]&0xC0) == 0x80 {
						cut--
					}
					part = part[:cut]
				}
				cells = append(cells, part)
			}
			colIdx++
			if idx < 0 {
				break
			}
			start += idx + r.commaLen
		}
		if err := r.checkFixedFields(colIdx); err != nil {
			return nil, colIdx, ct.nonBlank, err
		}
		return cells, colIdx, ct.nonBlank, nil
	}
	return nil, 0, false, io.EOF
}

func (r *BoundedCSVReader) nextPermissive(keepCells bool) ([]string, int, bool, error) {
	n := len(r.src)
	if r.pos >= n {
		return nil, 0, false, io.EOF
	}
	var cells []string
	var ct contentTracker
	r.fieldBuf.Reset()
	colIdx := 0
	fieldEmpty := true
	inQuotes := false

	// Avoid allocating a slice when every cell on the line turns out to be blank.
	var pending []string
	flushCell := func() {
		ct.flush()
		if r.keepCol(keepCells, colIdx) {
			s := r.takeField(true)
			if ct.nonBlank {
				if pending != nil {
					cells = pending
					pending = nil
				}
				cells = append(cells, s)
			} else {
				pending = append(pending, s)
			}
		} else {
			r.fieldBuf.Reset()
		}
		colIdx++
		fieldEmpty = true
	}

	for r.pos < n {
		ch := r.src[r.pos]
		r.pos++
		if inQuotes {
			if ch == '"' {
				if r.pos < n && r.src[r.pos] == '"' {
					r.pos++
					ct.addByte('"')
					r.writeFieldByte(r.keepCol(keepCells, colIdx), '"')
					fieldEmpty = false
				} else {
					inQuotes = false
				}
			} else {
				ct.addByte(ch)
				r.writeFieldByte(r.keepCol(keepCells, colIdx), ch)
				fieldEmpty = false
			}
			continue
		}
		if ch == '"' && fieldEmpty {
			inQuotes = true
			continue
		}
		if r.commaLen == 1 && ch == r.commaStr[0] {
			flushCell()
			continue
		}
		if r.commaLen > 1 && r.src[r.pos-1] == r.commaStr[0] && strings.HasPrefix(r.src[r.pos-1:], r.commaStr) {
			r.pos += r.commaLen - 1
			flushCell()
			continue
		}
		if ch == '\r' {
			if r.pos < n && r.src[r.pos] == '\n' {
				r.pos++
			}
			flushCell()
			if !ct.nonBlank {
				return nil, colIdx, false, nil
			}
			if pending != nil {
				cells = pending
			}
			if err := r.checkFixedFields(colIdx); err != nil {
				return nil, colIdx, true, err
			}
			return cells, colIdx, true, nil
		}
		if ch == '\n' {
			flushCell()
			if !ct.nonBlank {
				return nil, colIdx, false, nil
			}
			if pending != nil {
				cells = pending
			}
			if err := r.checkFixedFields(colIdx); err != nil {
				return nil, colIdx, true, err
			}
			return cells, colIdx, true, nil
		}
		ct.addByte(ch)
		r.writeFieldByte(r.keepCol(keepCells, colIdx), ch)
		fieldEmpty = false
	}
	if !fieldEmpty || colIdx > 0 {
		flushCell()
		if !ct.nonBlank {
			return nil, colIdx, false, nil
		}
		if pending != nil {
			cells = pending
		}
		if err := r.checkFixedFields(colIdx); err != nil {
			return nil, colIdx, true, err
		}
		return cells, colIdx, true, nil
	}
	return nil, 0, false, io.EOF
}

func (r *BoundedCSVReader) nextRFC4180(keepCells bool) ([]string, int, bool, error) {
	n := len(r.src)
	lazy := r.opts.QuoteMode == CSVQuotesLazy
	for r.pos < n {
		// Skip empty physical lines and comment lines outside quotes.
		ch := r.src[r.pos]
		if ch == '\n' {
			r.pos++
			continue
		}
		if ch == '\r' {
			r.pos++
			if r.pos < n && r.src[r.pos] == '\n' {
				r.pos++
			}
			continue
		}
		if r.opts.Comment != 0 {
			if rn, _ := utf8.DecodeRuneInString(r.src[r.pos:]); rn == r.opts.Comment {
				if nl := strings.IndexByte(r.src[r.pos:], '\n'); nl >= 0 {
					r.pos += nl + 1
				} else {
					r.pos = n
				}
				continue
			}
		}

		var cells []string
		var ct contentTracker
		colIdx := 0

		for {
			keep := r.keepCol(keepCells, colIdx)
			r.fieldBuf.Reset()
			if r.pos < n && r.src[r.pos] == '"' {
				// Quoted field.
				r.pos++
				closed := false
				for r.pos < n {
					c := r.src[r.pos]
					if c == '"' {
						if r.pos+1 < n && r.src[r.pos+1] == '"' {
							r.pos += 2
							ct.addByte('"')
							r.writeFieldByte(keep, '"')
							continue
						}
						r.pos++
						// After closing quote, expect delimiter, line end, or EOF.
						if r.pos >= n || r.src[r.pos] == '\n' || r.src[r.pos] == '\r' || r.matchCommaAt(r.pos) {
							closed = true
							break
						}
						if !lazy {
							return nil, colIdx, ct.nonBlank, csv.ErrQuote
						}
						// LazyQuotes: treat stray quote as literal character inside quoted field.
						ct.addByte('"')
						r.writeFieldByte(keep, '"')
						continue
					}
					if c == '\r' {
						r.pos++
						if r.pos < n && r.src[r.pos] == '\n' {
							ct.addByte('\n')
							r.writeFieldByte(keep, '\n')
							r.pos++
						} else if r.pos < n {
							ct.addByte('\r')
							r.writeFieldByte(keep, '\r')
						}
						continue
					}
					r.pos++
					ct.addByte(c)
					r.writeFieldByte(keep, c)
				}
				if !closed && !lazy {
					return nil, colIdx, ct.nonBlank, csv.ErrQuote
				}
			} else {
				// Unquoted field: read up to delimiter or line end.
				start := r.pos
				for r.pos < n {
					c := r.src[r.pos]
					if c == '\n' || c == '\r' || r.matchCommaAt(r.pos) {
						break
					}
					if c == '"' && !lazy {
						return nil, colIdx, ct.nonBlank, csv.ErrBareQuote
					}
					r.pos++
				}
				seg := r.src[start:r.pos]
				ct.addString(seg)
				r.writeFieldString(keep, seg)
			}

			ct.flush()
			if keep {
				cells = append(cells, r.takeField(true))
			} else {
				r.fieldBuf.Reset()
			}
			colIdx++

			if r.pos >= n {
				break
			}
			if r.matchCommaAt(r.pos) {
				r.pos += r.commaLen
				continue
			}
			if r.src[r.pos] == '\r' {
				r.pos++
				if r.pos < n && r.src[r.pos] == '\n' {
					r.pos++
				}
				break
			}
			if r.src[r.pos] == '\n' {
				r.pos++
				break
			}
			break
		}

		if err := r.checkFixedFields(colIdx); err != nil {
			return nil, colIdx, ct.nonBlank, err
		}
		return cells, colIdx, ct.nonBlank, nil
	}
	return nil, 0, false, io.EOF
}
