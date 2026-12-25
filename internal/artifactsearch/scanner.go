package artifactsearch

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

const (
	// maxExcerptRunes caps the matched text itself; a longer match is returned cut, with textTruncated.
	maxExcerptRunes = 2000
	// maxInlineRecordChars is the largest record (as escaped JSON) returned whole; it always fits one reply.
	maxInlineRecordChars = 36_000
	// maxHeldChars is the match text kept between chunks: one reply holds no more, and the state stays small.
	maxHeldChars = 40_000
	// maxWork bounds one call, in units of roughly a nanosecond of WASM time on a desktop CPU (about 6 s). Costs are
	// computed from sizes, never measured: a Worker's clock stands still while it computes, and pages stay repeatable.
	maxWork = int64(6e9)
)

// found is one retained match. Start/End index Scanner.Buf until Text is filled in.
type found struct {
	Offset     int    `json:"o"`
	Line       int    `json:"l"`
	Length     int    `json:"n"`
	Next       int    `json:"x"`
	Start      int    `json:"s"`
	End        int    `json:"e"`
	Text       string `json:"t,omitempty"`
	TextOffset int    `json:"to"`
	TextLength int    `json:"tn"`
	Truncated  bool   `json:"tt,omitempty"`
	Tok        string `json:"k,omitempty"` // tokenizer position after a record, for a cursor that continues at Next
}

// Scanner searches a document fed to it in consecutive chunks. All exported fields are its serialized carry-over
// state; callers treat them as opaque.
type Scanner struct {
	Q     Query `json:"q"`
	UTF16 bool  `json:"u,omitempty"`

	// Buf holds the tail of the document still needed. Anchor is an index into Buf whose artifact offset and line
	// are known; it only moves forward.
	Buf        []byte `json:"b,omitempty"`
	Anchor     int    `json:"a,omitempty"`
	AnchorOff  int    `json:"ao,omitempty"`
	AnchorLine int    `json:"al"`
	// Pos indexes the first byte not searched yet.
	Pos     int  `json:"p,omitempty"`
	Resumed bool `json:"r,omitempty"`

	Work    int64  `json:"w,omitempty"`
	Stopped bool   `json:"st,omitempty"`
	StopOff int    `json:"so,omitempty"`
	StopTok string `json:"sk,omitempty"`
	// Partial marks a search over a block set. It may begin after the start of the document, and it stops as soon as
	// the reply is full or Left bytes have been searched, so one call reads a bounded number of blocks.
	Partial bool    `json:"pt,omitempty"`
	Left    int     `json:"lf,omitempty"`
	Total   int     `json:"t,omitempty"`
	Matches []found `json:"m,omitempty"`
	// Ready counts the leading Matches whose Text is filled in.
	Ready int `json:"rd,omitempty"`
	// Held is the escaped size of those texts; Full means it reached maxHeldChars and later matches are only counted.
	Held int       `json:"h,omitempty"`
	Full bool      `json:"f,omitempty"`
	JSON jsonState `json:"j"`

	compiled bool
	pattern  *compiledPattern
	filter   *jobs.RecordFilter
	literal  *literal
}

// NewScanner starts a search. utf16 selects UTF-16 code units (the Worker's read_artifact) over bytes (the Go hub's).
func NewScanner(q *Query, utf16 bool) *Scanner {
	return &Scanner{Q: *q, UTF16: utf16, AnchorLine: 1, Resumed: q.Resume == 0, JSON: jsonState{Rec: recNone}}
}

// NewPartialScanner starts a search whose first chunk begins at artifact offset off on line line (1-based), which must
// be a StartOffset the caller derived from the query. It stops after about maxBytes of text, or once the reply is full.
func NewPartialScanner(q *Query, utf16 bool, off, line, maxBytes int) *Scanner {
	s := NewScanner(q, utf16)
	s.AnchorOff, s.AnchorLine = off, line
	s.Resumed = off >= q.Resume
	s.Partial, s.Left = true, max(1, maxBytes)
	return s
}

// StartOffset is the first artifact offset a resumed search needs to see: the cursor position, less the context a match
// right after it may show. A filter cursor without a tokenizer position has to start over.
func (q *Query) StartOffset() int {
	if q.Filter != "" {
		if q.Tok == "" {
			return 0
		}
		return q.Resume
	}
	return max(0, q.Resume-max(1, q.Context)*utf8.UTFMax)
}

// LoadScanner restores a Scanner serialized with json.Marshal.
func LoadScanner(state []byte) (*Scanner, error) {
	s := &Scanner{}
	if err := json.Unmarshal(state, s); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Scanner) prepare() *Error {
	if s.compiled {
		return nil
	}
	var err *Error
	if s.pattern, s.filter, err = s.Q.compile(); err != nil {
		return err
	}
	if s.Q.Text != "" {
		s.literal = newLiteral(s.Q.Text, s.Q.CaseSensitive)
	}
	s.compiled = true
	return nil
}

// Feed searches the next chunk; final marks the end of the document. Once Stopped is set the work budget is spent
// and further chunks are ignored, so the caller may stop early.
func (s *Scanner) Feed(chunk string, final bool) *Error {
	if err := s.prepare(); err != nil {
		return err
	}
	if s.Done() {
		return nil
	}
	s.Buf = append(s.Buf, chunk...)
	if !s.Stopped {
		if s.filter != nil {
			if s.Partial && s.Q.Tok != "" && s.JSON.Mode == jsonStart {
				if !s.resume(final) {
					return nil
				}
				s.JSON, _ = parseToken(s.Q.Tok)
				s.JSON.Scan = s.Pos
			}
			s.scanJSON(final)
		} else if s.resume(final) {
			if s.literal != nil {
				s.scanLiteral(final)
			} else {
				s.scanPattern(final)
			}
		}
	}
	s.fillText(final)
	if s.Partial && !s.Stopped && !final {
		s.Left -= len(chunk)
		if (s.Left <= 0 && s.Total >= s.Q.Skip) || s.Full || len(s.Matches) >= s.Q.Limit {
			s.suspend()
		}
	}
	s.trim()
	return nil
}

// suspend ends the search at a position a cursor can continue from. It waits for more text while that position is
// where this call began, so every call makes progress.
func (s *Scanner) suspend() {
	at, tok := s.Pos, ""
	if s.filter != nil {
		var ok bool
		if at, tok, ok = s.suspendJSON(); !ok {
			return
		}
	}
	if !s.Resumed && s.filter == nil {
		return
	}
	if at <= s.Anchor && s.AnchorOff <= s.Q.Resume && s.Total == 0 {
		return
	}
	s.stop(at)
	s.StopTok = tok
}

// resume moves Pos to the cursor offset. It reports false while that offset is still ahead.
func (s *Scanner) resume(final bool) bool {
	if s.Resumed {
		return true
	}
	for s.Anchor < len(s.Buf) && s.AnchorOff < s.Q.Resume {
		rest := s.Buf[s.Anchor:]
		// Jump in blocks, then finish rune by rune.
		if n := min(len(rest), (s.Q.Resume-s.AnchorOff)/2); n > utf8.UTFMax {
			for n > 0 && !utf8.RuneStart(rest[n-1]) {
				n--
			}
			if n > 1 {
				s.advance(s.Anchor + n - 1)
				continue
			}
		}
		if !final && !utf8.FullRune(rest) {
			break
		}
		_, w := utf8.DecodeRune(rest)
		s.advance(s.Anchor + w)
	}
	s.Pos = s.Anchor
	s.Resumed = s.AnchorOff >= s.Q.Resume
	return s.Resumed
}

// units measures b in artifact offset units.
func (s *Scanner) units(b []byte) int {
	if !s.UTF16 {
		return len(b)
	}
	n := 0
	for _, c := range b {
		if c&0xC0 != 0x80 {
			n++
			if c >= 0xF0 {
				n++
			}
		}
	}
	return n
}

func (s *Scanner) advance(to int) {
	if to <= s.Anchor {
		return
	}
	b := s.Buf[s.Anchor:to]
	s.AnchorLine += bytes.Count(b, []byte{'\n'})
	s.AnchorOff += s.units(b)
	s.Anchor = to
}

// spend charges the budget for searching from index at, stopping the scan there when it is exhausted.
func (s *Scanner) spend(cost int64, at int) bool {
	if s.Work+cost > maxWork && s.Work > 0 {
		s.stop(at)
		return false
	}
	s.Work += cost
	return true
}

func (s *Scanner) stop(at int) {
	s.advance(at)
	s.Stopped, s.StopOff = true, s.AnchorOff
}

// emit records the match Buf[start:end]. Starts never go backwards.
func (s *Scanner) emit(start, end int) {
	s.Total++
	if s.Total <= s.Q.Skip {
		return
	}
	if s.Full || len(s.Matches) >= s.Q.Limit {
		return
	}
	s.advance(start)
	n := s.units(s.Buf[start:end])
	m := found{Offset: s.AnchorOff, Line: s.AnchorLine, Length: n, Next: s.AnchorOff + n, Start: start, End: end}
	if s.filter != nil {
		m.Tok = s.JSON.afterRecord()
	}
	s.Matches = append(s.Matches, m)
}

// fillText cuts the text window of each retained match once everything it needs has been fed.
func (s *Scanner) fillText(final bool) {
	for ; s.Ready < len(s.Matches); s.Ready++ {
		m := &s.Matches[s.Ready]
		from, to := m.Start, m.End
		if s.filter != nil {
			if to-from > maxInlineRecordChars || jsonChars(string(s.Buf[from:to])) > maxInlineRecordChars {
				to, m.Truncated = runesForward(s.Buf[:to], from, maxExcerptRunes), true
			}
		} else {
			if !final && len(s.Buf)-to < s.Q.Context*utf8.UTFMax {
				return
			}
			if cut := runesForward(s.Buf[:to], from, maxExcerptRunes); cut < to {
				to, m.Truncated = cut, true
			} else {
				to = runesForward(s.Buf, to, s.Q.Context)
			}
			from = runesBack(s.Buf, from, s.Q.Context)
		}
		m.Text = string(s.Buf[from:to])
		m.TextOffset = m.Offset - s.units(s.Buf[from:m.Start])
		m.TextLength = s.units(s.Buf[from:to])
		if s.Held += jsonChars(m.Text); s.Held >= maxHeldChars {
			s.Full = true
			s.Ready++
			s.Matches = s.Matches[:s.Ready]
			return
		}
	}
}

func runesForward(b []byte, i, n int) int {
	for ; n > 0 && i < len(b); n-- {
		_, w := utf8.DecodeRune(b[i:])
		i += w
	}
	return i
}

func runesBack(b []byte, i, n int) int {
	for ; n > 0 && i > 0; n-- {
		_, w := utf8.DecodeLastRune(b[:i])
		i -= w
	}
	return i
}

// trim drops the part of Buf no later step can need.
func (s *Scanner) trim() {
	// The regex restart looks one rune back, and a match found next may take Context runes before it.
	back := max(1, s.Q.Context) * utf8.UTFMax
	keep := s.Pos - back
	if s.filter != nil {
		keep = s.JSON.keepFrom()
	}
	if s.Stopped {
		keep = len(s.Buf)
	}
	if s.Ready < len(s.Matches) {
		keep = min(keep, s.Matches[s.Ready].Start-back)
	}
	if keep <= 0 {
		return
	}
	s.advance(keep)
	s.Buf = append(s.Buf[:0:0], s.Buf[keep:]...)
	s.Anchor -= keep
	s.Pos = max(0, s.Pos-keep)
	s.JSON.shift(keep)
	for i := s.Ready; i < len(s.Matches); i++ {
		s.Matches[i].Start -= keep
		s.Matches[i].End -= keep
	}
}
