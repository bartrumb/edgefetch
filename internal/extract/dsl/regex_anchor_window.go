package dsl

import (
	"regexp/syntax"
	"strings"
	"sync"
	"unicode/utf8"
)

// anchorWindowPlan narrows a regex search on a large corpus using literals of which every match must contain at least
// one, e.g. `(?i)[{,\s]["']?reach["']?\s*:\s*([0-9]+)` (one anchor) or `(?i)(instructure|class=["']ic-app)` (one or more
// per branch). With no anchor present the pattern cannot match at all.
//
// When each anchor sits a bounded distance after the match start and the pattern has no empty-width assertions,
// leftmost-first matching on corpus[start:] equals matching on the whole corpus: no match can begin before the first
// anchor minus maxPrefixBytes, and nothing in the pattern looks behind the slice point. Otherwise (wholeCorpus) the
// anchors only tell whether the pattern can match, and the regex runs on the whole corpus.
type anchorWindowPlan struct {
	anchors     []regexAnchor
	set         *literalSet // the anchors' literals, when there are several
	hasKOrS     bool        // Unicode SimpleFold maps U+212A/U+017F onto k/s: fall back when the corpus contains them
	wholeCorpus bool

	maxPrefixBytes int
}

type regexAnchor struct {
	lit         string // ASCII literal (lowercased when foldCase)
	foldCase    bool
	hasKOrS     bool
	prefixRunes int // max runes a match can span before the literal; above anchorWindowMaxPrefixRn it is unbounded
}

const (
	anchorWindowMinLit      = 3
	anchorWindowMaxPrefixRn = 64
	anchorWindowMinCorpus   = 4096
	anchorWindowMaxAnchors  = 16
	anchorWindowGoodLit     = 5 // a shorter literal is common on any page
	anchorPrefixUnbounded   = anchorWindowMaxPrefixRn + 1
)

var (
	anchorWindowMu    sync.RWMutex
	anchorWindowCache = make(map[string]*anchorWindowPlan)
)

func getAnchorWindowPlan(pattern string) *anchorWindowPlan {
	if pattern == "" || len(pattern) > 512 {
		return nil
	}
	anchorWindowMu.RLock()
	plan, ok := anchorWindowCache[pattern]
	anchorWindowMu.RUnlock()
	if ok {
		return plan
	}
	plan = buildAnchorWindowPlan(pattern)
	anchorWindowMu.Lock()
	if len(anchorWindowCache) < 512 {
		anchorWindowCache[pattern] = plan
	}
	anchorWindowMu.Unlock()
	return plan
}

func buildAnchorWindowPlan(pattern string) *anchorWindowPlan {
	re, err := syntax.Parse("(?i)"+pattern, syntax.Perl) // as getCachedLinearRegex compiles it
	if err != nil {
		return nil
	}
	anchors := requiredAnchors(re)
	if len(anchors) == 0 {
		return nil
	}
	plan := &anchorWindowPlan{anchors: anchors, wholeCorpus: hasEmptyWidthOp(re)}
	for _, a := range anchors {
		plan.wholeCorpus = plan.wholeCorpus || a.prefixRunes > anchorWindowMaxPrefixRn
		plan.hasKOrS = plan.hasKOrS || a.hasKOrS
		plan.maxPrefixBytes = max(plan.maxPrefixBytes, a.prefixRunes*utf8.UTFMax)
	}
	if len(anchors) > 1 {
		lits, fold := make([]string, len(anchors)), make([]bool, len(anchors))
		for i, a := range anchors {
			lits[i], fold[i] = a.lit, a.foldCase
		}
		plan.set = newLiteralSet(lits, fold)
	}
	return plan
}

// requiredAnchors returns literals of which every match of re must contain at least one, or nil when there is no such
// set within the size limits.
func requiredAnchors(re *syntax.Regexp) []regexAnchor {
	switch re.Op {
	case syntax.OpCapture, syntax.OpPlus:
		return requiredAnchors(re.Sub[0])
	case syntax.OpRepeat:
		if re.Min < 1 {
			return nil
		}
		return requiredAnchors(re.Sub[0])
	case syntax.OpLiteral:
		if lits := exactLiterals(re); minAnchorLen(lits) >= anchorWindowMinLit {
			return lits
		}
	case syntax.OpAlternate:
		var all []regexAnchor
		for _, sub := range re.Sub {
			anchors := requiredAnchors(sub)
			if len(anchors) == 0 || len(all)+len(anchors) > anchorWindowMaxAnchors {
				return nil
			}
			all = append(all, anchors...)
		}
		return all
	case syntax.OpConcat:
		return requiredConcatAnchors(re.Sub)
	}
	return nil
}

// requiredConcatAnchors chooses the most telling anchors of a concatenation. Neighbours that match only a few fixed texts
// are joined first, so `class=["']ic-app` asks for `class="ic-app` or `class='ic-app`, not for `class=`.
func requiredConcatAnchors(subs []*syntax.Regexp) []regexAnchor {
	var best, run []regexAnchor
	prefix, runPrefix := 0, 0
	consider := func(set []regexAnchor, before int) {
		if minAnchorLen(set) < anchorWindowMinLit {
			return
		}
		set = append([]regexAnchor(nil), set...)
		for i := range set {
			set[i].prefixRunes = min(set[i].prefixRunes+before, anchorPrefixUnbounded)
		}
		if betterAnchors(set, best) {
			best = set
		}
	}
	for _, sub := range subs {
		if lits := exactLiterals(sub); lits != nil {
			if joined := joinAnchors(run, lits); joined != nil {
				run = joined
			} else {
				consider(run, runPrefix)
				run, runPrefix = lits, prefix
			}
		} else {
			consider(run, runPrefix)
			run = nil
			consider(requiredAnchors(sub), prefix)
		}
		if w, ok := maxRuneWidth(sub); ok {
			prefix = min(prefix+w, anchorPrefixUnbounded)
		} else {
			prefix = anchorPrefixUnbounded
		}
		if run == nil {
			runPrefix = prefix
		}
	}
	consider(run, runPrefix)
	return best
}

// betterAnchors reports whether set is the better choice than best. A set that also bounds where a match starts wins
// unless one of its literals is on most pages: then a telling literal after an unbounded prefix rules out more pages.
func betterAnchors(set, best []regexAnchor) bool {
	if best == nil {
		return true
	}
	bounded := func(as []regexAnchor) bool {
		for _, a := range as {
			if a.prefixRunes > anchorWindowMaxPrefixRn || isCommonLiteral(a.lit) {
				return false
			}
		}
		return true
	}
	if b := bounded(set); b != bounded(best) {
		return b
	}
	return minAnchorLen(set) > minAnchorLen(best)
}

// isCommonLiteral reports whether a literal is too short to tell pages apart, or is only the start of a tag.
func isCommonLiteral(lit string) bool {
	if len(lit) < anchorWindowGoodLit {
		return true
	}
	if lit[0] != '<' {
		return false
	}
	for i := 1; i < len(lit); i++ {
		if c := lit[i] | 0x20; c != ' ' && (c < 'a' || c > 'z') {
			return false
		}
	}
	return true
}

func minAnchorLen(as []regexAnchor) int {
	if len(as) == 0 {
		return 0
	}
	n := len(as[0].lit)
	for _, a := range as[1:] {
		n = min(n, len(a.lit))
	}
	return n
}

// exactLiterals returns every text re can match when those are a few ASCII texts, or nil.
func exactLiterals(re *syntax.Regexp) []regexAnchor {
	switch re.Op {
	case syntax.OpCapture:
		return exactLiterals(re.Sub[0])
	case syntax.OpLiteral:
		fold := re.Flags&syntax.FoldCase != 0
		if lit, kOrS, ok := asciiLiteral(re.Rune, fold); ok {
			return []regexAnchor{{lit: lit, foldCase: fold, hasKOrS: kOrS}}
		}
	case syntax.OpCharClass:
		var out []regexAnchor
		for i := 0; i+1 < len(re.Rune); i += 2 {
			lo, hi := re.Rune[i], re.Rune[i+1]
			if hi >= utf8.RuneSelf || len(out)+int(hi-lo)+1 > anchorWindowMaxAnchors/2 {
				return nil
			}
			for r := lo; r <= hi; r++ {
				out = append(out, regexAnchor{lit: string(r)})
			}
		}
		return out
	case syntax.OpAlternate:
		var out []regexAnchor
		for _, sub := range re.Sub {
			lits := exactLiterals(sub)
			if lits == nil || len(out)+len(lits) > anchorWindowMaxAnchors {
				return nil
			}
			out = append(out, lits...)
		}
		return out
	case syntax.OpConcat:
		var out []regexAnchor
		for _, sub := range re.Sub {
			lits := exactLiterals(sub)
			if lits == nil {
				return nil
			}
			if out = joinAnchors(out, lits); out == nil {
				return nil
			}
		}
		return out
	}
	return nil
}

// joinAnchors returns every text of a followed by every text of b, or nil when those are too many. Joining a
// case-insensitive text makes the whole text case-insensitive, which only finds more places to look at.
func joinAnchors(a, b []regexAnchor) []regexAnchor {
	if a == nil {
		return b
	}
	if len(a)*len(b) > anchorWindowMaxAnchors {
		return nil
	}
	out := make([]regexAnchor, 0, len(a)*len(b))
	for _, x := range a {
		for _, y := range b {
			lit, fold := x.lit+y.lit, x.foldCase || y.foldCase
			if fold {
				lit = asciiLowerString(lit)
			}
			out = append(out, regexAnchor{lit: lit, foldCase: fold, hasKOrS: x.hasKOrS || y.hasKOrS})
		}
	}
	return out
}

func asciiLiteral(runes []rune, fold bool) (string, bool, bool) {
	var sb strings.Builder
	sb.Grow(len(runes))
	kOrS := false
	for _, r := range runes {
		if r >= utf8.RuneSelf {
			return "", false, false
		}
		b := byte(r)
		if fold && b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if fold && (b == 'k' || b == 's') {
			kOrS = true
		}
		sb.WriteByte(b)
	}
	return sb.String(), kOrS, true
}

// maxRuneWidth returns the maximum number of runes re can match, or ok=false when unbounded.
func maxRuneWidth(re *syntax.Regexp) (int, bool) {
	switch re.Op {
	case syntax.OpEmptyMatch, syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText, syntax.OpEndText,
		syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return 0, true
	case syntax.OpLiteral:
		return len(re.Rune), true
	case syntax.OpCharClass, syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return 1, true
	case syntax.OpCapture, syntax.OpQuest:
		return maxRuneWidth(re.Sub[0])
	case syntax.OpRepeat:
		if re.Max < 0 {
			return 0, false
		}
		w, ok := maxRuneWidth(re.Sub[0])
		return w * re.Max, ok && re.Max <= anchorWindowMaxPrefixRn
	case syntax.OpConcat:
		total := 0
		for _, s := range re.Sub {
			w, ok := maxRuneWidth(s)
			if !ok {
				return 0, false
			}
			total += w
		}
		return total, true
	case syntax.OpAlternate:
		best := 0
		for _, s := range re.Sub {
			w, ok := maxRuneWidth(s)
			if !ok {
				return 0, false
			}
			best = max(best, w)
		}
		return best, true
	}
	return 0, false
}

func hasEmptyWidthOp(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText, syntax.OpEndText,
		syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return true
	}
	for _, s := range re.Sub {
		if hasEmptyWidthOp(s) {
			return true
		}
	}
	return false
}

// window returns the corpus suffix the regex must be run on. found=false means no required literal is present, so the
// pattern cannot match.
func (p *anchorWindowPlan) window(corpus string) (sub string, found bool) {
	if len(corpus) < anchorWindowMinCorpus {
		return corpus, true
	}
	if p.hasKOrS && (strings.Contains(corpus, "\xc5\xbf") || strings.Contains(corpus, "\xe2\x84\xaa")) {
		return corpus, true
	}
	pos := -1
	switch {
	case p.set != nil:
		pos, _ = p.set.next(corpus, 0)
	case p.anchors[0].foldCase:
		pos = indexFoldASCII(corpus, p.anchors[0].lit)
	default:
		pos = strings.Index(corpus, p.anchors[0].lit)
	}
	if pos < 0 {
		return "", false
	}
	if p.wholeCorpus {
		return corpus, true
	}
	// No anchor occurs before pos, so no match begins before pos-maxPrefixBytes.
	start := max(0, pos-p.maxPrefixBytes)
	for start > 0 && !utf8.RuneStart(corpus[start]) {
		start--
	}
	return corpus[start:], true
}
