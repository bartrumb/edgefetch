package artifactsearch

import (
	"bytes"
	"slices"

	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

const (
	// maxRecordBytes is the largest single record a filter decodes. Bigger ones are counted as skipped.
	maxRecordBytes = 1 << 20
	// recordCostPerByte is the work charged for decoding and testing a record.
	recordCostPerByte = 150

	recNone     = -1
	recOversize = -2
)

// Where the record scanner is in the document.
const (
	jsonStart  = ""       // before the first value
	jsonArray  = "array"  // top-level array: its objects are the records
	jsonRoot   = "root"   // inside the first top-level object, which may be a record or hold a record array
	jsonPeek   = "peek"   // after that object: another object means NDJSON
	jsonLines  = "lines"  // NDJSON / concatenated objects
	jsonObject = "object" // reading the record array under one of Keys in a top-level object
	jsonDone   = "done"
	jsonBad    = "bad" // not JSON
)

// jsonState is a byte-level JSON tokenizer position. Indexes point into Scanner.Buf.
type jsonState struct {
	Mode  string `json:"m,omitempty"`
	Scan  int    `json:"s,omitempty"`
	Depth int    `json:"d,omitempty"`
	InStr bool   `json:"i,omitempty"`
	Esc   bool   `json:"e,omitempty"`
	// Rec is the start of the open record, recNone, or recOversize while skipping one that is too large.
	Rec int `json:"r"`
	// End is the end of the first top-level object while Mode is jsonPeek.
	End  int      `json:"n,omitempty"`
	Keys []string `json:"k,omitempty"`
	// Str holds the start of the string being read at depth 1; Key is the object key in effect there.
	Str     string `json:"t,omitempty"`
	Key     string `json:"y,omitempty"`
	Active  bool   `json:"a,omitempty"` // inside the chosen record array
	Records int    `json:"c,omitempty"`
	Skipped int    `json:"x,omitempty"`
}

func (j *jsonState) keepFrom() int {
	if j.Rec >= 0 {
		return j.Rec
	}
	return j.Scan
}

func (j *jsonState) shift(n int) {
	j.Scan = max(0, j.Scan-n)
	j.End = max(0, j.End-n)
	if j.Rec >= 0 {
		j.Rec -= n
	}
}

func (j *jsonState) restart(mode string, at int) {
	*j = jsonState{Mode: mode, Scan: at, Rec: recNone, Keys: j.Keys, Records: j.Records, Skipped: j.Skipped}
}

func (s *Scanner) scanJSON(final bool) {
	j := &s.JSON
	for !s.Stopped {
		switch j.Mode {
		case jsonStart:
			if !s.findJSONStart(final) {
				return
			}
		case jsonPeek:
			for j.Scan < len(s.Buf) && isJSONSpace(s.Buf[j.Scan]) {
				j.Scan++
			}
			if j.Scan >= len(s.Buf) && !final {
				return
			}
			rec, end := j.Rec, j.End
			if j.Scan < len(s.Buf) && s.Buf[j.Scan] == '{' {
				if s.testRecord(rec, end) {
					j.restart(jsonLines, j.Scan)
				}
				continue
			}
			if key := jobs.RecordContainerKey(string(s.Buf[rec:end])); key != "" {
				j.Keys = []string{key}
				j.restart(jsonObject, rec)
				continue
			}
			if s.testRecord(rec, end) {
				j.restart(jsonDone, len(s.Buf))
			}
		case jsonDone, jsonBad:
			j.Scan = len(s.Buf)
			return
		default:
			if !s.stepJSON() {
				if final && j.Mode == jsonRoot && j.Rec >= 0 {
					// The object never closes (a truncated body): read the records that did arrive.
					j.Keys = jobs.RecordContainerKeys()
					j.restart(jsonObject, j.Rec)
					continue
				}
				return
			}
		}
	}
}

// findJSONStart skips a BOM, white space and a Markdown code fence line, then picks the document shape.
func (s *Scanner) findJSONStart(final bool) bool {
	j := &s.JSON
	for j.Scan < len(s.Buf) {
		switch c := s.Buf[j.Scan]; {
		case isJSONSpace(c), c == 0xEF, c == 0xBB, c == 0xBF:
			j.Scan++
		case c == '`':
			nl := bytes.IndexByte(s.Buf[j.Scan:], '\n')
			if nl < 0 {
				if final || len(s.Buf)-j.Scan > 256 {
					j.Mode = jsonBad
					return true
				}
				return false
			}
			j.Scan += nl + 1
		case c == '[':
			j.restart(jsonArray, j.Scan)
			return true
		case c == '{':
			j.restart(jsonRoot, j.Scan)
			return true
		default:
			j.Mode = jsonBad
			return true
		}
	}
	return false
}

func isJSONSpace(c byte) bool { return c == ' ' || c == '\n' || c == '\r' || c == '\t' }

// stepJSON tokenizes from Scan until the mode changes (true) or the buffer ends (false).
func (s *Scanner) stepJSON() bool {
	j := &s.JSON
	recDepth := 0
	switch j.Mode {
	case jsonArray:
		recDepth = 1
	case jsonObject:
		recDepth = 2
	}
	buf := s.Buf
	for i := j.Scan; i < len(buf); i++ {
		c := buf[i]
		if j.Rec >= 0 && i-j.Rec >= maxRecordBytes {
			if j.Mode == jsonRoot {
				// Too big to hold: it can only be a container, so stream the first record array in it.
				j.Keys = jobs.RecordContainerKeys()
				j.restart(jsonObject, j.Rec)
				return true
			}
			j.Rec = recOversize
		}
		if j.InStr {
			switch {
			case j.Esc:
				j.Esc = false
			case c == '\\':
				j.Esc = true
			case c == '"':
				j.InStr = false
				continue
			case c == '\n' && j.Mode == jsonLines:
				// A raw newline cannot be inside a string: drop the broken line and go on with the next.
				j.restart(jsonLines, i)
			}
			if j.Depth == 1 && len(j.Str) <= 16 && j.Mode == jsonObject {
				j.Str += string(rune(c))
			}
			continue
		}
		switch c {
		case '"':
			j.InStr, j.Str = true, ""
		case ':':
			if j.Depth == 1 {
				j.Key = j.Str
			}
		case ',':
			if j.Depth == 1 {
				j.Key = ""
			}
		case '{':
			if j.Depth == recDepth && (j.Active || j.Mode != jsonObject) && j.Rec == recNone {
				j.Rec = i
			}
			j.Depth++
		case '[':
			if j.Mode == jsonObject && j.Depth == 1 && slices.Contains(j.Keys, j.Key) {
				j.Active = true
			}
			j.Depth++
		case '}', ']':
			j.Depth--
			if j.Depth < 0 {
				if j.Mode != jsonLines {
					j.restart(jsonDone, i)
					return true
				}
				j.restart(jsonLines, i+1)
				continue
			}
			if j.Depth == recDepth && j.Rec != recNone {
				switch {
				case j.Mode == jsonRoot:
					j.Mode, j.End, j.Scan = jsonPeek, i+1, i+1
					return true
				case j.Rec == recOversize:
					j.Records++
					j.Skipped++
				case !s.testRecord(j.Rec, i+1):
					return true
				}
				j.Rec = recNone
				continue
			}
			if j.Mode == jsonArray && j.Depth == 0 {
				j.restart(jsonDone, i)
				return true
			}
			if j.Active && j.Depth == 1 {
				if j.Records > 0 {
					j.restart(jsonDone, i)
					return true
				}
				j.Active = false
			}
		}
	}
	j.Scan = len(buf)
	return false
}

// testRecord checks one record against the filter. It returns false when the work budget stopped the search.
func (s *Scanner) testRecord(start, end int) bool {
	s.JSON.Records++
	if !s.Resumed {
		s.advance(start)
		if s.AnchorOff < s.Q.Resume {
			return true // reported by an earlier page
		}
		s.Resumed = true
	}
	if !s.spend(int64(end-start)*recordCostPerByte, start) {
		s.JSON.Records-- // the next call tests it again
		s.StopTok = s.JSON.afterRecord()
		return false
	}
	if s.filter.MatchesJSON(string(s.Buf[start:end])) {
		s.emit(start, end)
	}
	return true
}
