package artifactsearch

import (
	"bytes"
	"unicode"
	"unicode/utf8"
)

const (
	// lineWindow is the most of one line a pattern sees at once. Longer lines (minified JSON) are searched in
	// windows that overlap by lineOverlap, so a match up to lineOverlap bytes long is never cut.
	lineWindow  = 256 << 10
	lineOverlap = 16 << 10
	findBatch   = 1024
)

// literal is a Knuth-Morris-Pratt matcher over (optionally case-folded) runes: linear on any input.
type literal struct {
	needle []rune
	fail   []int
	first  [256]bool
	fold   bool
}

func newLiteral(text string, caseSensitive bool) *literal {
	l := &literal{needle: []rune(text), fold: !caseSensitive}
	if l.fold {
		for i, r := range l.needle {
			l.needle[i] = foldRune(r)
		}
	}
	l.fail = make([]int, len(l.needle))
	for i, k := 1, 0; i < len(l.needle); i++ {
		for k > 0 && l.needle[k] != l.needle[i] {
			k = l.fail[k-1]
		}
		if l.needle[k] == l.needle[i] {
			k++
		}
		l.fail[i] = k
	}
	mark := func(r rune) {
		if r == utf8.RuneError {
			// Any invalid byte decodes to U+FFFD.
			for b := utf8.RuneSelf; b < 256; b++ {
				l.first[b] = true
			}
			return
		}
		l.first[utf8.AppendRune(nil, r)[0]] = true
	}
	head := l.needle[0]
	mark(head)
	if l.fold {
		for r := unicode.SimpleFold(head); r != head; r = unicode.SimpleFold(r) {
			mark(r)
		}
	}
	return l
}

// foldRune maps every rune of a simple case-folding orbit to its smallest member.
func foldRune(r rune) rune {
	if r < utf8.RuneSelf {
		if 'a' <= r && r <= 'z' {
			return r - 'a' + 'A'
		}
		return r
	}
	if 0x2E80 <= r && r <= 0xA63F || 0xAC00 <= r && r <= 0xFAFF {
		return r // CJK and Hangul have no case
	}
	low := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		low = min(low, f)
	}
	return low
}

// scanLiteral finds non-overlapping occurrences; they may span lines. An unfinished one stays in Buf.
func (s *Scanner) scanLiteral(final bool) {
	s.Pos = s.literal.scan(s.Buf, s.Pos, final, func(start, end int) bool {
		s.emit(start, end)
		return true
	})
}

// in reports whether b contains the literal.
func (l *literal) in(b []byte) bool {
	hit := false
	l.scan(b, 0, true, func(int, int) bool {
		hit = true
		return false
	})
	return hit
}

// scan calls found for each occurrence in b[i:] until it returns false. It returns where to continue once more text
// follows b: the start of an unfinished occurrence, or the end.
func (l *literal) scan(b []byte, i int, final bool, found func(start, end int) bool) int {
	m := len(l.needle)
	starts := make([]int, m) // ring of the last m rune positions
	k, seen := 0, 0
	for {
		if k == 0 {
			for i < len(b) && !l.first[b[i]] {
				i++
			}
		}
		if i >= len(b) {
			break
		}
		r, w := rune(b[i]), 1
		if r >= utf8.RuneSelf {
			if !final && !utf8.FullRune(b[i:]) {
				break
			}
			r, w = utf8.DecodeRune(b[i:])
		}
		if l.fold {
			r = foldRune(r)
		}
		for k > 0 && l.needle[k] != r {
			k = l.fail[k-1]
		}
		if l.needle[k] == r {
			k++
		}
		starts[seen%m] = i
		seen++
		i += w
		if k == m {
			if !found(starts[(seen-m)%m], i) {
				return i
			}
			k = 0
		}
	}
	if k > 0 {
		return starts[(seen-k)%m]
	}
	return i
}

// scanPattern applies the pattern line by line, so ^ and $ are line edges and a match never spans lines. A window is
// only searched once its extent is known, which makes the result independent of how the document was split.
func (s *Scanner) scanPattern(final bool) {
	window := s.pattern.window()
	for s.Pos < len(s.Buf) {
		p := s.Pos
		end := min(len(s.Buf), p+window)
		accept, next := 0, 0
		if nl := bytes.IndexByte(s.Buf[p:end], '\n'); nl >= 0 {
			end = p + nl
			next = end + 1
		} else if end-p == window {
			end = runeStart(s.Buf, end)
			accept = runeStart(s.Buf, end-lineOverlap)
		} else if final {
			next = end
		} else {
			return
		}
		if accept == 0 {
			if end > p && s.Buf[end-1] == '\r' {
				end--
			}
			accept = end
		}
		if end > p {
			last := s.findInLine(p, end, accept)
			if s.Stopped {
				return
			}
			if next == 0 {
				next = max(accept, last)
			}
		}
		s.Pos = next
	}
}

// runeStart moves i back to the start of a UTF-8 sequence that b[:i] cuts. It looks only at bytes before i, so the
// answer does not depend on how much of the document has arrived.
func runeStart(b []byte, i int) int {
	for j := i - 1; j >= 0 && j >= i-utf8.UTFMax; j-- {
		if utf8.RuneStart(b[j]) {
			if utf8.FullRune(b[j:i]) {
				return i
			}
			return j
		}
	}
	return i
}

// findInLine emits every non-empty match in Buf[p:end] that starts before accept and returns the end of the last. It
// sets Stopped when the work budget runs out.
//
// When the search starts inside a line the pattern must still see the character before it (\b, ^), but regexp has no
// "search from here" call. So the slice starts one rune early; if a match begins on that borrowed rune and runs past
// it, the `inner` form (which consumes the borrowed rune first) finds the true next match instead.
func (s *Scanner) findInLine(p, end, accept int) (last int) {
	pat, n := s.pattern, end-p
	if pat.required != nil {
		if !s.spend(int64(n)*literalCost, p) {
			return 0
		}
		if !pat.required.in(s.Buf[p:end]) {
			return 0
		}
	}
	if !s.spend(pat.searchCost(n), p) {
		return 0
	}
	inLine := p > 0 && s.Buf[p-1] != '\n'
	batch := findBatch
	if !pat.linear {
		batch = 1 // the rest of the line is searched by findMetered
	}
	for cur := p; cur < end; {
		lead := 0
		if cur > p || inLine {
			_, lead = utf8.DecodeLastRune(s.Buf[:cur])
			w := s.Buf[cur-lead : end]
			head := pat.re.FindIndex(w)
			if head == nil {
				return last
			}
			if head[0] == 0 && head[1] > lead {
				m := pat.inner.FindSubmatchIndex(w)
				if m == nil || cur-lead+m[2] >= accept {
					return last
				}
				from, to := cur-lead+m[2], cur-lead+m[3]
				if to > from {
					s.emit(from, to)
					last, cur = to, to
				} else {
					cur = runesForward(s.Buf[:end], to, 1)
				}
				if !pat.linear {
					return max(last, s.findMetered(cur, end, accept))
				}
				if !s.spend(pat.nextCost(n), cur) {
					return last
				}
				continue
			}
		}
		base := cur - lead
		locs := pat.re.FindAllIndex(s.Buf[base:end], batch)
		for _, loc := range locs {
			if loc[0] < lead {
				continue
			}
			if base+loc[0] >= accept {
				return last
			}
			if loc[1] > loc[0] { // zero-length matches carry no text; they are skipped
				last = base + loc[1]
				s.emit(base+loc[0], last)
			}
		}
		if len(locs) < batch {
			return last
		}
		tail := locs[len(locs)-1]
		cur = base + tail[1]
		if tail[0] == tail[1] {
			cur = runesForward(s.Buf[:end], cur, 1)
		}
		if !pat.linear {
			return max(last, s.findMetered(cur, end, accept))
		}
		if !s.spend(int64(len(locs))*pat.nextCost(n), cur) {
			return last
		}
	}
	return last
}

// findMetered finds the matches after cur > 0 one at a time and charges what each search really read.
func (s *Scanner) findMetered(cur, end, accept int) (last int) {
	for cur < end {
		_, lead := utf8.DecodeLastRune(s.Buf[:cur])
		base := cur - lead
		r := &meteredReader{b: s.Buf[base:end]}
		m := s.pattern.inner.FindReaderSubmatchIndex(r)
		if m != nil && base+m[2] < accept {
			if m[3] > m[2] {
				last, cur = base+m[3], base+m[3]
				s.emit(base+m[2], last)
			} else {
				cur = runesForward(s.Buf[:end], base+m[3], 1)
			}
		} else {
			cur = end
		}
		if s.Work += findCost + int64(r.i)*int64(nfaCost*s.pattern.insts); s.Work > maxWork && cur < end {
			s.stop(cur)
			return last
		}
	}
	return last
}
