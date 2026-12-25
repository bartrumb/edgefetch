package artifactsearch

import (
	"encoding/json"
	"unicode/utf8"
)

// replyReserveChars is room for the fields a hub adds around the result (visibility, notes).
const replyReserveChars = 400

// Match is one hit. Text is the artifact text at TextOffset: the match with its context, or the whole JSON record
// for a filter. It is untrusted page data.
type Match struct {
	Offset        int    `json:"offset"`
	Line          int    `json:"line"`
	Length        int    `json:"length"`
	Text          string `json:"text"`
	TextOffset    int    `json:"textOffset"`
	TextTruncated bool   `json:"textTruncated,omitempty"`
}

// Result is the search_artifact reply.
type Result struct {
	OK         bool    `json:"ok"`
	ArtifactID string  `json:"artifactId"`
	Format     string  `json:"format"`
	Matches    []Match `json:"matches"`
	// TotalMatches counts every match from the start of the artifact. When TotalMatchesComplete is false the work
	// budget ended the scan early (or records were too large to test) and the true count may be higher.
	TotalMatches         int     `json:"totalMatches"`
	TotalMatchesComplete bool    `json:"totalMatchesComplete"`
	NextCursor           *string `json:"nextCursor"`
	TotalChars           int     `json:"totalChars"`
	TotalRecords         *int    `json:"totalRecords,omitempty"`
	SkippedRecords       int     `json:"skippedRecords,omitempty"`
}

// Window is the artifact range a match's text came from.
type Window struct {
	Offset int `json:"offset"`
	Length int `json:"length"`
}

// Done reports that feeding more of the document cannot change the result.
func (s *Scanner) Done() bool {
	ended := s.Stopped || s.JSON.Mode == jsonDone || s.JSON.Mode == jsonBad
	return ended && s.Ready == len(s.Matches)
}

// Windows lists the text ranges of the retained matches, for callers that must pass each one through the slice
// sanitizer read_artifact uses.
func (s *Scanner) Windows() []Window {
	out := make([]Window, len(s.Matches))
	for i, m := range s.Matches {
		out[i] = Window{Offset: m.TextOffset, Length: m.TextLength}
	}
	return out
}

// Finish builds the reply, keeping it within maxChars of indented JSON. texts, when not nil, replaces the text of
// each window (same order as Windows). Matches that do not fit are left for nextCursor; the first always fits.
func (s *Scanner) Finish(artifactID, format string, totalChars, maxChars int, texts []string) (*Result, *Error) {
	if err := s.prepare(); err != nil {
		return nil, err
	}
	if s.filter != nil && !s.Stopped && (s.JSON.Mode == jsonBad || s.JSON.Mode == jsonStart) {
		return nil, &Error{
			Status:  statusUnprocessable,
			Code:    "artifact_not_json",
			Message: "filter needs a JSON array, NDJSON or a JSON object holding a record array; use text or pattern, or format \"raw\" for the stored bytes.",
		}
	}
	res := &Result{
		OK: true, ArtifactID: artifactID, Format: format, Matches: []Match{},
		TotalMatches:         s.Q.Before + s.Total,
		TotalMatchesComplete: !s.Stopped && s.JSON.Skipped == 0,
		TotalChars:           totalChars,
		SkippedRecords:       s.JSON.Skipped,
	}
	if s.filter != nil && !s.Stopped {
		n := s.JSON.Records
		res.TotalRecords = &n
	}
	room := maxChars - replyReserveChars - jsonChars(res)
	for i, m := range s.Matches {
		out := Match{Offset: m.Offset, Line: m.Line, Length: m.Length, Text: m.Text, TextOffset: m.TextOffset, TextTruncated: m.Truncated}
		if i < len(texts) {
			out.Text = texts[i]
		}
		size := matchChars(out)
		for i == 0 && size > room && out.Text != "" {
			cut := len(out.Text) / 2
			for cut > 0 && !utf8.RuneStart(out.Text[cut]) {
				cut--
			}
			out.Text, out.TextTruncated = out.Text[:cut], true
			size = matchChars(out)
		}
		if i > 0 && size > room {
			break
		}
		room -= size
		res.Matches = append(res.Matches, out)
	}
	if n := len(res.Matches); n > 0 && s.Q.Skip+n < s.Total {
		c := s.Q.cursorAt(s.Matches[n-1].Next, s.Q.Before+s.Q.Skip+n, 0, s.Matches[n-1].Tok)
		res.NextCursor = &c
	} else if s.Stopped {
		remSkip := max(0, s.Q.Skip-s.Total)
		c := s.Q.cursorAt(s.StopOff, res.TotalMatches, remSkip, s.StopTok)
		res.NextCursor = &c
	}
	return res, nil
}

// jsonChars is the UTF-16 length of v as indented JSON with HTML escaping: at least what either hub sends.
func jsonChars(v any) int {
	b, _ := json.MarshalIndent(v, "", "  ")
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

func matchChars(m Match) int {
	b, _ := json.MarshalIndent(m, "    ", "  ")
	return jsonChars(json.RawMessage(b)) + 64 // deeper indent of each field, separator
}

// Run searches a whole document already in memory. sanitize, when not nil, is applied to each text window.
func Run(q *Query, utf16 bool, doc, artifactID, format string, maxChars int, sanitize func(w Window) string) (*Result, *Error) {
	s := NewScanner(q, utf16)
	const step = 1 << 20
	for off := 0; ; off += step {
		final := off+step >= len(doc)
		end := min(len(doc), off+step)
		if err := s.Feed(doc[off:end], final); err != nil {
			return nil, err
		}
		if final || s.Done() {
			break
		}
	}
	var texts []string
	if sanitize != nil {
		for _, w := range s.Windows() {
			texts = append(texts, sanitize(w))
		}
	}
	total := len(doc)
	if utf16 {
		total = s.units([]byte(doc))
	}
	return s.Finish(artifactID, format, total, maxChars, texts)
}
