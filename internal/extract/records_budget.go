package extract

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

// recordsBudgetMinStringRunes is the floor a string value is cut to when the first record alone exceeds the
// records budget. If the record does not fit even at this floor, the budget is too small for any record.
const recordsBudgetMinStringRunes = 16

// recordsBudgetEllipsis marks a string value cut by BudgetRecordsForMaxChars.
const recordsBudgetEllipsis = "…"

// RecordsBudgetResult is the outcome of BudgetRecordsForMaxChars.
type RecordsBudgetResult struct {
	// Records holds the kept records as raw JSON, in input order and byte-identical to the input, except the
	// first record when FirstRecordTrimmed is set.
	Records []json.RawMessage `json:"records"`
	// Truncated reports that records were dropped or the first record was trimmed.
	Truncated bool `json:"truncated"`
	// FirstRecordTrimmed reports that the first record's long string values were cut to fit the budget.
	FirstRecordTrimmed bool `json:"firstRecordTrimmed,omitempty"`
}

// BudgetRecordsForMaxChars fits structured records into the maxChars budget that remains after markdownLen
// characters of Markdown. Lengths are measured like JavaScript `JSON.stringify(x).length` (UTF-16 code units of
// the serialized array), which is what the Cloudflare hub reports to clients.
//
// Records are kept whole, in order, while they fit. When even the first record does not fit, it is kept with its
// long string values cut (with an ellipsis) to the largest per-value length that fits, rather than returning an
// empty array: Markdown can be paged with read_artifact, records cannot, so `records: []` with `total: 1` would
// hide the only structured result. maxChars stays a hard cap: if the first record does not fit even with every
// value cut to recordsBudgetMinStringRunes runes (its keys and structure alone exceed the budget), no record is
// returned.
//
// Object key order and number text are preserved, so callers can splice the raw JSON back unchanged.
func BudgetRecordsForMaxChars(records []json.RawMessage, maxChars, markdownLen int) RecordsBudgetResult {
	if len(records) == 0 {
		return RecordsBudgetResult{Records: records}
	}
	budget := maxChars - markdownLen
	if budget < 0 {
		budget = 0
	}
	used := 2 // "[]"
	kept := make([]json.RawMessage, 0, len(records))
	for i, rec := range records {
		extra := jsonUTF16Len(rec)
		if i > 0 {
			extra++ // ","
		}
		if used+extra > budget {
			break
		}
		kept = append(kept, rec)
		used += extra
	}
	if len(kept) == len(records) {
		return RecordsBudgetResult{Records: records}
	}
	if len(kept) > 0 {
		return RecordsBudgetResult{Records: kept, Truncated: true}
	}
	trimmed, ok := trimRecordToBudget(records[0], budget-2)
	if !ok {
		if budget < 2 {
			// Not even "[]" fits: report records as absent (null) so the caller can omit the field.
			return RecordsBudgetResult{Records: nil, Truncated: true}
		}
		return RecordsBudgetResult{Records: []json.RawMessage{}, Truncated: true}
	}
	return RecordsBudgetResult{
		Records:            []json.RawMessage{trimmed},
		Truncated:          true,
		FirstRecordTrimmed: true,
	}
}

// trimRecordToBudget cuts the string values of one JSON record so that its serialized length is at most target
// UTF-16 units, using the largest per-value rune cap that fits (binary search). It reports false when the record
// does not fit even at the recordsBudgetMinStringRunes floor.
func trimRecordToBudget(rec json.RawMessage, target int) (json.RawMessage, bool) {
	longest, err := longestJSONStringRunes(rec)
	if err != nil || longest <= recordsBudgetMinStringRunes {
		return nil, false // nothing long enough to cut, and the record as-is already failed to fit
	}
	lo, hi := recordsBudgetMinStringRunes, longest-1
	best, err := capJSONStrings(rec, lo)
	if err != nil || jsonUTF16Len(best) > target {
		return nil, false
	}
	for lo < hi {
		mid := lo + (hi-lo+1)/2
		cand, err := capJSONStrings(rec, mid)
		if err != nil {
			return best, true
		}
		if jsonUTF16Len(cand) <= target {
			best, lo = cand, mid
		} else {
			hi = mid - 1
		}
	}
	return best, true
}

// isProtectedURLField reports whether key+value is an HTTP(S) URL field that must never be ellipsis-chopped
// into a broken link when trimming a record to fit maxChars.
func isProtectedURLField(key, val string) bool {
	if key != "url" && !strings.HasSuffix(key, "Url") && !strings.HasSuffix(key, "URL") {
		return false
	}
	if !strings.HasPrefix(val, "https://") && !strings.HasPrefix(val, "http://") {
		return false
	}
	return utf8.RuneCountInString(val) <= 2048
}

// longestJSONStringRunes returns the rune length of the longest trimmable string value (object keys and
// protected URL fields excluded) in raw.
func longestJSONStringRunes(raw json.RawMessage) (int, error) {
	longest := 0
	err := walkJSONTokens(raw, func(tok json.Token, isKey bool, currentKey string) (json.Token, error) {
		if s, ok := tok.(string); ok && !isKey && !isProtectedURLField(currentKey, s) {
			if n := utf8.RuneCountInString(s); n > longest {
				longest = n
			}
		}
		return tok, nil
	}, nil)
	return longest, err
}

// capJSONStrings re-serializes raw with every trimmable string value longer than maxRunes cut to maxRunes runes
// plus an ellipsis. Object keys, key order, protected URL fields and number text are unchanged.
func capJSONStrings(raw json.RawMessage, maxRunes int) (json.RawMessage, error) {
	var out bytes.Buffer
	err := walkJSONTokens(raw, func(tok json.Token, isKey bool, currentKey string) (json.Token, error) {
		if s, ok := tok.(string); ok && !isKey && !isProtectedURLField(currentKey, s) && utf8.RuneCountInString(s) > maxRunes {
			r := []rune(s)
			return string(r[:maxRunes]) + recordsBudgetEllipsis, nil
		}
		return tok, nil
	}, &out)
	if err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// walkJSONTokens streams the tokens of raw through fn and, when out is non-nil, writes the (possibly replaced)
// tokens back as compact JSON. fn learns whether a string token is an object key and its enclosing object key.
func walkJSONTokens(raw json.RawMessage, fn func(tok json.Token, isKey bool, currentKey string) (json.Token, error), out *bytes.Buffer) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	// Per open container: is it an object, is the next token in it a key, and what was the last key read?
	type frame struct {
		object, expectKey, first bool
		lastKey                  string
	}
	var stack []frame
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		isKey := false
		currentKey := ""
		if n := len(stack); n > 0 {
			top := &stack[n-1]
			if d, ok := tok.(json.Delim); !ok || (d != '}' && d != ']') {
				if !top.first && (!top.object || top.expectKey) && out != nil {
					out.WriteByte(',')
				}
				top.first = false
				if top.object {
					isKey = top.expectKey
					if isKey {
						top.lastKey, _ = tok.(string)
					} else {
						currentKey = top.lastKey
					}
					top.expectKey = !top.expectKey
				}
			}
		}
		if tok, err = fn(tok, isKey, currentKey); err != nil {
			return err
		}
		switch t := tok.(type) {
		case json.Delim:
			if out != nil {
				out.WriteRune(rune(t))
			}
			switch t {
			case '{':
				stack = append(stack, frame{object: true, expectKey: true, first: true})
			case '[':
				stack = append(stack, frame{first: true})
			default:
				stack = stack[:len(stack)-1]
			}
		default:
			if out != nil {
				if err := writeJSONScalar(out, t); err != nil {
					return err
				}
				if isKey {
					out.WriteByte(':')
				}
			}
		}
	}
	return nil
}

// writeJSONScalar writes one non-container token without HTML escaping, matching JavaScript JSON.stringify.
func writeJSONScalar(out *bytes.Buffer, v any) error {
	if n, ok := v.(json.Number); ok {
		out.WriteString(n.String())
		return nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	out.Write(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
	return nil
}

// jsonUTF16Len returns the length of UTF-8 JSON text in UTF-16 code units (JavaScript string length).
func jsonUTF16Len(raw []byte) int {
	n := 0
	for len(raw) > 0 {
		r, size := utf8.DecodeRune(raw)
		raw = raw[size:]
		if r > 0xFFFF { // encoded as a UTF-16 surrogate pair
			n += 2
		} else {
			n++
		}
	}
	return n
}
