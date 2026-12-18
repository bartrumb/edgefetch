package saferegex

import "math"

// unbounded is the upper limit of `*`, `+` and `{n,}`.
const unbounded = math.MaxInt32

// charset is the set of ASCII characters an item can match, plus one flag for everything else.
type charset struct {
	lo, hi   uint64
	nonASCII bool
}

var (
	allChars     = charset{math.MaxUint64, math.MaxUint64, true}
	digitChars   = charRange('0', '9', flags{})
	wordChars    = charRange('a', 'z', flags{}).or(charRange('A', 'Z', flags{})).or(digitChars).or(oneChar('_'))
	spaceChars   = charRange('\t', '\r', flags{}).or(oneChar(' ')).or(charset{nonASCII: true})
	notSpaceChar = spaceChars.not()
)

func (a charset) or(b charset) charset {
	return charset{a.lo | b.lo, a.hi | b.hi, a.nonASCII || b.nonASCII}
}

// not is the complement. It always holds the characters outside ASCII, since the set does not say which it lacks.
func (a charset) not() charset { return charset{^a.lo, ^a.hi, true} }

func (a charset) disjoint(b charset) bool {
	return a.lo&b.lo == 0 && a.hi&b.hi == 0 && !(a.nonASCII && b.nonASCII)
}

func oneChar(c int) charset {
	switch {
	case c >= 128:
		return charset{nonASCII: true}
	case c < 64:
		return charset{lo: 1 << c}
	}
	return charset{hi: 1 << (c - 64)}
}

func char(c int, f flags) charset {
	if f.ignoreCase && f.unicode && (c == 0x017F || c == 0x212A) {
		return allChars // the long s and the Kelvin sign fold to "s" and "k"
	}
	set := oneChar(c)
	if f.ignoreCase && c < 128 && isAlpha(uint16(c)) {
		set = set.or(oneChar(c ^ 32))
	}
	return set
}

func charRange(from, to int, f flags) charset {
	var set charset
	for c := from; c <= min(to, 127); c++ {
		set = set.or(char(c, f))
	}
	if to >= 128 {
		set = set.or(char(to, f))
		set.nonASCII = true
	}
	return set
}

type nodeKind uint8

const (
	anchor nodeKind = iota // `^`, `$`, `\b`, `\B`
	atom                   // one character
	group                  // `(...)`, `(?:...)`, `(?<name>...)`
)

// summary describes what a sequence can match.
type summary struct {
	minLen, maxLen            int
	first, all                charset // of the first character, and of any character
	hasQuantifier, hasForever bool
}

type node struct {
	kind     nodeKind
	caret    bool
	literal  bool
	branches [][]item
	summary
}

// item is a node with its repeat count, which minLen and maxLen include.
type item struct {
	node
	quantified bool
	min, max   int
}

type parser struct {
	s                         source
	f                         flags
	pos                       int
	quantifiers, alternations int
}

func times(a, b int) int {
	if a == 0 || b == 0 {
		return 0
	}
	if a >= unbounded || b >= unbounded {
		return unbounded
	}
	return min(a*b, unbounded-1)
}

func plus(a, b int) int {
	if a >= unbounded || b >= unbounded {
		return unbounded
	}
	return min(a+b, unbounded-1)
}

func summarize(items []item) summary {
	var sum summary
	canBeFirst := true
	for _, it := range items {
		sum.hasForever = sum.hasForever || it.max == unbounded || it.hasForever
		sum.hasQuantifier = sum.hasQuantifier || it.quantified || it.hasQuantifier
		if it.kind == anchor {
			continue
		}
		if canBeFirst {
			sum.first = sum.first.or(it.first)
			canBeFirst = it.minLen == 0
		}
		sum.all = sum.all.or(it.all)
		sum.minLen = plus(sum.minLen, it.minLen)
		sum.maxLen = plus(sum.maxLen, it.maxLen)
	}
	return sum
}

// parseBranches reads alternatives up to the end, or up to the ")" that closes a group.
func (p *parser) parseBranches(depth int) ([][]item, bool) {
	if depth > maxDepth {
		return nil, false
	}
	branches, current := [][]item{}, []item{}
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		if c == ')' {
			if depth == 0 {
				return nil, false
			}
			break
		}
		if c == '|' {
			if p.alternations++; p.alternations > maxAlternations {
				return nil, false
			}
			branches, current = append(branches, current), nil
			p.pos++
			continue
		}
		n, ok := p.parseNode(depth)
		if !ok {
			return nil, false
		}
		it, ok := p.parseQuantifier(n)
		if !ok {
			return nil, false
		}
		current = append(current, it)
	}
	return append(branches, current), true
}

func atomOf(set charset, literal bool) node {
	return node{kind: atom, literal: literal, summary: summary{minLen: 1, maxLen: 1, first: set, all: set}}
}

func (p *parser) parseNode(depth int) (node, bool) {
	c := p.s[p.pos]
	switch c {
	case '^', '$':
		p.pos++
		return node{kind: anchor, caret: c == '^'}, true
	case '\\':
		if p.s.is(p.pos+1, "bB") {
			p.pos += 2
			return node{kind: anchor}, true
		}
		set, literal, ok := p.parseEscape()
		return atomOf(set, literal), ok
	case '[':
		set, ok := p.parseClass()
		return atomOf(set, false), ok
	case '.':
		p.pos++
		if p.f.dotAll {
			return atomOf(allChars, false), true
		}
		return atomOf(oneChar('\n').or(oneChar('\r')).not(), false), true
	case '(':
		return p.parseGroup(depth)
	case '+', '*', '?':
		return node{}, false
	case '{':
		if _, _, end := p.s.repeatAt(p.pos); end > 0 {
			return node{}, false
		}
	}
	return atomOf(char(p.char(), p.f), true), true
}

// char reads one whole character.
func (p *parser) char() int {
	i := p.pos
	p.pos += p.s.width(i)
	if p.pos == i+2 {
		return 0x10000 + (int(p.s[i])-0xD800)<<10 + int(p.s[i+1]) - 0xDC00
	}
	return int(p.s[i])
}

func (p *parser) parseGroup(depth int) (node, bool) {
	p.pos++
	n := node{kind: group}
	if p.s.at(p.pos) == '?' {
		switch p.s.at(p.pos + 1) {
		case ':':
		case '<':
			end := p.s.index('>', p.pos+2)
			if end < 0 || !isName(p.s[p.pos+2:end]) {
				return n, false
			}
			p.pos = end - 1
		default: // RE2 has no lookahead
			return n, false
		}
		p.pos += 2
	}
	var ok bool
	if n.branches, ok = p.parseBranches(depth + 1); !ok || p.s.at(p.pos) != ')' {
		return n, false
	}
	p.pos++
	n.minLen = unbounded
	for _, br := range n.branches {
		sum := summarize(br)
		n.minLen, n.maxLen = min(n.minLen, sum.minLen), max(n.maxLen, sum.maxLen)
		n.first, n.all = n.first.or(sum.first), n.all.or(sum.all)
		n.hasQuantifier = n.hasQuantifier || sum.hasQuantifier
		n.hasForever = n.hasForever || sum.hasForever
	}
	return n, true
}

func isName(s source) bool {
	for i, c := range s {
		if !isAlpha(c) && c != '_' && c != '$' && (i == 0 || !isDigit(c)) {
			return false
		}
	}
	return len(s) > 0
}

// parseEscape reads the escape at pos. literal is false for classes such as `\d`.
func (p *parser) parseEscape() (set charset, literal, ok bool) {
	p.pos++
	if p.pos >= len(p.s) {
		return set, false, false
	}
	esc := p.s[p.pos]
	p.pos++
	folds := p.f.ignoreCase && p.f.unicode
	switch esc {
	case 'd':
		return digitChars, false, true
	case 'D':
		return digitChars.not(), false, true
	case 'w':
		return charset{wordChars.lo, wordChars.hi, folds}, false, true
	case 'W':
		if folds {
			return allChars, false, true
		}
		return wordChars.not(), false, true
	case 's':
		return spaceChars, false, true
	case 'S':
		return notSpaceChar, false, true
	case 'x':
		if p.s.hexRun(p.pos) >= p.pos+2 {
			p.pos += 2
			return char(p.hex(p.pos-2, p.pos), p.f), true, true
		}
	case 'u':
		if p.s.at(p.pos) == '{' {
			end := p.s.hexRun(p.pos + 1)
			if digits := end - p.pos - 1; digits >= 1 && digits <= 6 && p.s.at(end) == '}' {
				if c := p.hex(p.pos+1, end); c <= 0x10FFFF {
					p.pos = end + 1
					return char(c, p.f), true, true
				}
			}
		} else if p.s.hexRun(p.pos) >= p.pos+4 {
			p.pos += 4
			return char(p.hex(p.pos-4, p.pos), p.f), true, true
		}
	case 'p', 'P':
		if p.s.at(p.pos) == '{' {
			end := p.s.index('}', p.pos+1)
			if end < 0 {
				return set, false, false
			}
			if p.f.unicode {
				p.pos = end + 1
				return allChars, false, true
			}
		}
	case 'c':
		c := p.s.at(p.pos)
		if !isAlpha(c) {
			return allChars, false, true
		}
		p.pos++
		return oneChar(int(c & 31)), true, true
	default:
		if c, isControl := controlEscapes[esc]; isControl {
			return oneChar(c), true, true
		}
	}
	return char(int(esc), p.f), true, true
}

var controlEscapes = map[uint16]int{'0': 0, 't': 9, 'n': 10, 'v': 11, 'f': 12, 'r': 13}

func (p *parser) hex(from, to int) int {
	n := 0
	for _, c := range p.s[from:to] {
		if isDigit(c) {
			n = n<<4 | int(c-'0')
		} else {
			n = n<<4 | int(c|32-'a'+10)
		}
	}
	return n
}

// parseClass reads a `[...]` class. A negated class whose content the set cannot describe counts as any character.
func (p *parser) parseClass() (charset, bool) {
	p.pos++
	negated := p.s.at(p.pos) == '^'
	if negated {
		p.pos++
	}
	var set charset
	vague := false
	// element returns the code of a single character, or -1 for a set.
	element := func() (code int, set charset, ok bool) {
		if p.pos >= len(p.s) {
			return 0, set, false
		}
		if p.s[p.pos] != '\\' {
			code = p.char()
			return code, char(code, p.f), true
		}
		at := p.pos + 1
		if set, _, ok = p.parseEscape(); !ok {
			return 0, set, false
		}
		switch {
		case p.s.is(at, "dws"):
			return -1, set, true
		case p.s.is(at, "DWSpPxuc"):
			vague = true
			return -1, set, true
		}
		if c, isControl := controlEscapes[p.s[at]]; isControl {
			return c, set, true
		}
		return int(p.s[at]), set, true
	}
	for p.pos < len(p.s) && p.s[p.pos] != ']' {
		first, firstSet, ok := element()
		if !ok {
			return set, false
		}
		if p.s.at(p.pos) != '-' || p.pos+1 >= len(p.s) || p.s[p.pos+1] == ']' {
			vague = vague || first >= 128
			set = set.or(firstSet)
			continue
		}
		p.pos++
		second, _, ok := element()
		switch {
		case !ok || first >= 0 && second >= 0 && first > second:
			return set, false
		case first >= 0 && second >= 0:
			vague = vague || second >= 128
			set = set.or(charRange(first, second, p.f))
		default:
			vague = true
			set = allChars
		}
	}
	if p.pos >= len(p.s) {
		return set, false
	}
	p.pos++
	switch {
	case !negated:
		return set, true
	case vague:
		return allChars, true
	}
	return set.not(), true
}

// parseQuantifier reads the quantifier after n, if there is one.
func (p *parser) parseQuantifier(n node) (item, bool) {
	it := item{node: n, min: 1, max: 1}
	switch c := p.s.at(p.pos); c {
	case '+', '*', '?':
		it.quantified = true
		if c != '+' {
			it.min = 0
		}
		if c != '?' {
			it.max = unbounded
		}
		p.pos++
	case '{':
		if from, to, end := p.s.repeatAt(p.pos); end > 0 {
			if from > maxRepeat || to < from || to > maxRepeat && to != unbounded {
				return it, false
			}
			it.quantified, it.min, it.max = true, from, to
			p.pos = end
		}
	}
	if it.quantified {
		p.quantifiers++
		switch {
		case p.quantifiers > maxQuantifiers, it.max == 0, n.kind == anchor && it.min == 0:
			return it, false
		case n.kind == group && it.max >= 2 && (n.hasQuantifier || len(n.branches) > 1 || n.minLen == 0):
			return it, false // a repeat inside a repeat
		}
		if p.s.at(p.pos) == '?' { // lazy
			p.pos++
		}
		if p.s.quantifierAt(p.pos) {
			return it, false
		}
	}
	it.minLen, it.maxLen = times(n.minLen, it.min), times(n.maxLen, it.max)
	return it, true
}
