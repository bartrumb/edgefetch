package artifactsearch

import (
	"io"
	"regexp"
	"regexp/syntax"
	"unicode/utf8"
)

const (
	// Cost per program instruction per byte, measured through WASM: regexp backtracks small inputs (its own limits
	// are repeated here) and simulates an NFA for the rest.
	backtrackCost     = 14
	nfaCost           = 35
	maxBacktrackInsts = 500
	maxBacktrackBits  = 256 * 1000
	findCost          = 500 // starting one more search
	literalCost       = 10  // per byte
	maxOverrun        = 64
)

// compiledPattern is a user pattern with what the scanner knows about its cost.
type compiledPattern struct {
	re *regexp.Regexp
	// inner consumes one rune and then finds the leftmost match in group 1: a search that starts inside a line and
	// still sees the character before it (see findInLine).
	inner *regexp.Regexp
	insts int
	// required is text every match contains, so a window without it is skipped. It may be nil.
	required *literal
	// linear means finding every match reads each byte a bounded number of times. Other patterns (`a(.*z)?`, `a.*z|a`)
	// can run to the end of the line again for each match, so their searches are metered.
	linear bool
	// overrun is how many characters past a match a linear pattern may read outside its loops.
	overrun int
}

func analyzePattern(src string) (*compiledPattern, error) {
	parsed, err := syntax.Parse(src, syntax.Perl)
	if err != nil {
		return nil, err
	}
	tree := parsed.Simplify()
	prog, err := syntax.Compile(tree)
	if err != nil {
		return nil, err
	}
	p := &compiledPattern{insts: len(prog.Inst)}
	p.overrun, p.linear = linearTail(tree)
	if p.insts > maxPatternInsts {
		return p, nil
	}
	if p.inner, err = regexp.Compile(`\A(?s:.)(?s:.*?)(` + src + `)`); err != nil {
		return nil, err
	}
	if lit, fold := requiredLiteral(tree); len(lit) > 1 {
		p.required = newLiteral(string(lit), !fold)
	}
	return p, nil
}

// requiredLiteral returns the longest literal that every match of re must contain.
func requiredLiteral(re *syntax.Regexp) (lit []rune, fold bool) {
	switch re.Op {
	case syntax.OpLiteral:
		return re.Rune, re.Flags&syntax.FoldCase != 0
	case syntax.OpCapture, syntax.OpPlus:
		return requiredLiteral(re.Sub[0])
	case syntax.OpConcat:
		for _, sub := range re.Sub {
			if l, f := requiredLiteral(sub); len(l) > len(lit) {
				lit, fold = l, f
			}
		}
	}
	return lit, fold
}

// linearTail reports whether re is a sequence whose only unbounded parts are single-character loops. A search can then
// read on after a match inside such a loop, where any later match in that stretch would have extended this one, or
// inside the remaining parts, which are at most overrun characters long.
func linearTail(re *syntax.Regexp) (overrun int, ok bool) {
	switch re.Op {
	case syntax.OpLiteral:
		return 0, true
	case syntax.OpCapture:
		return linearTail(re.Sub[0])
	case syntax.OpConcat:
		for _, sub := range re.Sub {
			n, ok := linearTail(sub)
			if overrun += n; !ok || overrun > maxOverrun {
				return 0, false
			}
		}
		return overrun, true
	case syntax.OpStar, syntax.OpPlus:
		return 0, oneChar(re.Sub[0])
	}
	overrun = maxLen(re)
	return overrun, overrun <= maxOverrun
}

func oneChar(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpCapture:
		return oneChar(re.Sub[0])
	case syntax.OpLiteral:
		return len(re.Rune) == 1
	case syntax.OpCharClass, syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return true
	}
	return false
}

// maxLen is the longest text re can match, or something over maxOverrun.
func maxLen(re *syntax.Regexp) int {
	n := 0
	switch re.Op {
	case syntax.OpLiteral:
		n = len(re.Rune)
	case syntax.OpCharClass, syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		n = 1
	case syntax.OpStar, syntax.OpPlus:
		n = maxOverrun + 1
	case syntax.OpAlternate:
		for _, sub := range re.Sub {
			n = max(n, maxLen(sub))
		}
	default:
		for _, sub := range re.Sub {
			n += maxLen(sub)
		}
	}
	return min(n, maxOverrun+1)
}

// backtracks reports whether regexp uses its backtracker, which clears a bitmap of insts bits per byte each search.
func (p *compiledPattern) backtracks(n int) bool {
	return p.insts <= maxBacktrackInsts && n*p.insts <= maxBacktrackBits
}

// searchCost is the cost of one pass over n bytes.
func (p *compiledPattern) searchCost(n int) int64 {
	rate := nfaCost
	if p.backtracks(n) {
		rate = backtrackCost
	}
	return int64(n) * int64(rate*p.insts)
}

// nextCost is the cost of starting one more search in the same n bytes.
func (p *compiledPattern) nextCost(n int) int64 {
	cost := findCost + int64(p.overrun*nfaCost*p.insts)
	if p.backtracks(n) {
		cost += int64(n * p.insts / 64)
	}
	return cost
}

// window is how much of one line is searched at once.
func (p *compiledPattern) window() int {
	if p.insts > 250 {
		return lineWindow / 4
	}
	return lineWindow
}

// meteredReader counts what a search reads, which regexp does not report otherwise.
type meteredReader struct {
	b []byte
	i int
}

func (r *meteredReader) ReadRune() (rune, int, error) {
	if r.i >= len(r.b) {
		return 0, 0, io.EOF
	}
	c, w := utf8.DecodeRune(r.b[r.i:])
	r.i += w
	return c, w, nil
}
