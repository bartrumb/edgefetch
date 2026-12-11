package dsl

import (
	"regexp/syntax"
	"strings"
	"sync"
	"unicode/utf8"
)

// anchorWindowPlan narrows a regex search on a large corpus to start just before the first occurrence of a literal
// every match must contain. It applies to patterns shaped `<bounded-width prefix><ASCII literal>...` with no
// empty-width assertions, e.g. `(?i)[{,\s]["']?reach["']?\s*:\s*([0-9]+)`: leftmost-first matching on
// corpus[start:] then equals matching on the whole corpus, because no match can begin before
// firstLiteral-maxPrefixBytes and nothing in the pattern looks behind the slice point.
type anchorWindowPlan struct {
	lowerLit    string // ASCII literal (lowercased when foldCase)
	foldCase    bool
	hasKOrS     bool // Unicode SimpleFold maps U+212A/U+017F onto k/s: fall back when the corpus contains them
	prefixBytes int  // max UTF-8 bytes a match can span before the literal
}

const (
	anchorWindowMinLit      = 3
	anchorWindowMaxPrefixRn = 64
	anchorWindowMinCorpus   = 4096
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
	re, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil || hasEmptyWidthOp(re) {
		return nil
	}
	for re.Op == syntax.OpCapture && len(re.Sub) == 1 {
		re = re.Sub[0]
	}
	if re.Op != syntax.OpConcat {
		return nil
	}
	prefixRunes := 0
	for _, sub := range re.Sub {
		if sub.Op == syntax.OpLiteral && len(sub.Rune) >= anchorWindowMinLit {
			lit, kOrS, ok := asciiLiteral(sub.Rune, sub.Flags&syntax.FoldCase != 0)
			if !ok {
				return nil
			}
			return &anchorWindowPlan{
				lowerLit:    lit,
				foldCase:    sub.Flags&syntax.FoldCase != 0,
				hasKOrS:     kOrS,
				prefixBytes: prefixRunes * utf8.UTFMax,
			}
		}
		w, ok := maxRuneWidth(sub)
		if !ok {
			return nil
		}
		prefixRunes += w
		if prefixRunes > anchorWindowMaxPrefixRn {
			return nil
		}
	}
	return nil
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
	case syntax.OpEmptyMatch:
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

// window returns the corpus suffix the regex must be run on. found=false means the required literal is absent, so
// the pattern cannot match.
func (p *anchorWindowPlan) window(corpus string) (sub string, found bool) {
	if len(corpus) < anchorWindowMinCorpus {
		return corpus, true
	}
	var pos int
	if p.foldCase {
		if p.hasKOrS && (strings.Contains(corpus, "\xc5\xbf") || strings.Contains(corpus, "\xe2\x84\xaa")) {
			return corpus, true
		}
		pos = indexFoldASCII(corpus, p.lowerLit)
	} else {
		pos = strings.Index(corpus, p.lowerLit)
	}
	if pos < 0 {
		return "", false
	}
	start := pos - p.prefixBytes
	if start <= 0 {
		return corpus, true
	}
	for start > 0 && !utf8.RuneStart(corpus[start]) {
		start--
	}
	return corpus[start:], true
}
