package artifactsearch

import (
	"encoding/base64"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

// tokenModes are the modes a search can be resumed in. The others only last for the first record of a document.
var tokenModes = map[string]string{jsonArray: "a", jsonLines: "l", jsonObject: "o"}

const (
	tokInStr = 1 << iota
	tokEsc
	tokActive
	tokOversize
	tokFlagsEnd
)

// afterRecord is the position right before or after a record.
func (j *jsonState) afterRecord() string {
	at := jsonState{Mode: j.Mode, Rec: recNone, Keys: j.Keys, Records: j.Records, Skipped: j.Skipped}
	switch j.Mode {
	case jsonArray:
		at.Depth = 1
	case jsonObject:
		at.Depth, at.Active = 2, true
	case jsonPeek: // the first of several objects
		at.Mode = jsonLines
	}
	return at.token()
}

// token packs the tokenizer position into the last part of a cursor: mode, flags, depth, records, skipped, chosen key
// and the strings being read. It carries no document position; the cursor's offset does.
func (j *jsonState) token() string {
	mode, ok := tokenModes[j.Mode]
	if !ok {
		return ""
	}
	flags := 0
	for bit, on := range map[int]bool{tokInStr: j.InStr, tokEsc: j.Esc, tokActive: j.Active, tokOversize: j.Rec == recOversize} {
		if on {
			flags |= bit
		}
	}
	key := 0
	if len(j.Keys) == 1 {
		key = 1 + slices.Index(jobs.RecordContainerKeys(), j.Keys[0])
	}
	enc := base64.RawURLEncoding.EncodeToString
	return fmt.Sprintf("%s~%d~%d~%d~%d~%d~%s~%s", mode, flags, j.Depth, j.Records, j.Skipped, key, enc([]byte(j.Key)), enc([]byte(j.Str)))
}

// parseToken reads a token back. A forged one can only misread the caller's own document.
func parseToken(tok string) (jsonState, bool) {
	j := jsonState{Rec: recNone}
	p := strings.Split(tok, "~")
	if len(p) != 8 {
		return j, false
	}
	for mode, short := range tokenModes {
		if short == p[0] {
			j.Mode = mode
		}
	}
	var n [5]int
	for i := range n {
		v, err := strconv.ParseInt(p[i+1], 10, 32)
		if err != nil || v < 0 {
			return j, false
		}
		n[i] = int(v)
	}
	key, err1 := base64.RawURLEncoding.DecodeString(p[6])
	str, err2 := base64.RawURLEncoding.DecodeString(p[7])
	keys := jobs.RecordContainerKeys()
	if j.Mode == "" || n[0] >= tokFlagsEnd || n[4] > len(keys) || err1 != nil || err2 != nil {
		return j, false
	}
	j.InStr, j.Esc, j.Active = n[0]&tokInStr != 0, n[0]&tokEsc != 0, n[0]&tokActive != 0
	if n[0]&tokOversize != 0 {
		j.Rec = recOversize
	}
	j.Depth, j.Records, j.Skipped = n[1], n[2], n[3]
	j.Key, j.Str = string(key), string(str)
	if j.Mode == jsonObject {
		j.Keys = keys
		if n[4] > 0 {
			j.Keys = keys[n[4]-1 : n[4]]
		}
	}
	return j, true
}

// maxLeadBytes bounds how far past its budget a search reads while the document is still white space, or white space
// after its first object.
const maxLeadBytes = 32 << 20

// suspendJSON picks where a filter search stops between two blocks: at the start of the open record, or at the exact
// tokenizer position when none is open. It reports false while the document has no position to resume at.
func (s *Scanner) suspendJSON() (at int, tok string, ok bool) {
	j := &s.JSON
	switch j.Mode {
	case jsonArray, jsonLines, jsonObject:
		if j.Rec >= 0 {
			return j.Rec, j.afterRecord(), true
		}
		return j.Scan, j.token(), true
	case jsonStart:
		if s.Left < -maxLeadBytes {
			j.Mode = jsonBad
		}
	case jsonPeek:
		if s.Left < -maxLeadBytes {
			s.scanJSON(true)
		}
	}
	return 0, "", false
}
