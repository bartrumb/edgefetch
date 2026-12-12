package dsl

// literalSet finds the leftmost occurrence of any of up to 32 ASCII literals in one pass. masks[k][b] has bit i set
// when byte b can be byte k of literal i, so almost every position is ruled out by the first two or three bytes.
type literalSet struct {
	lits  []string // lowercase where fold is set
	fold  []bool
	depth int // leading bytes covered by masks (1..3)
	masks [3][256]uint32
}

func newLiteralSet(lits []string, fold []bool) *literalSet {
	if len(lits) == 0 || len(lits) > 32 {
		return nil
	}
	ls := &literalSet{lits: lits, fold: fold, depth: 3}
	for _, l := range lits {
		if l == "" {
			return nil
		}
		ls.depth = min(ls.depth, len(l))
	}
	for i, l := range lits {
		for k := 0; k < ls.depth; k++ {
			b := l[k]
			ls.masks[k][b] |= 1 << i
			if fold[i] && b >= 'a' && b <= 'z' {
				ls.masks[k][b-32] |= 1 << i
			}
		}
	}
	return ls
}

// next returns the first position >= from where some literal occurs, and the lowest-indexed literal there; pos < 0
// when there is none.
func (ls *literalSet) next(s string, from int) (pos, lit int) {
	m0, m1, m2 := &ls.masks[0], &ls.masks[1], &ls.masks[2]
	for i := from; i < len(s); i++ {
		m := m0[s[i]]
		if m == 0 {
			continue
		}
		if ls.depth > 1 {
			if i+1 >= len(s) {
				return -1, 0
			}
			if m &= m1[s[i+1]]; m == 0 {
				continue
			}
		}
		if ls.depth > 2 {
			if i+2 >= len(s) {
				return -1, 0
			}
			if m &= m2[s[i+2]]; m == 0 {
				continue
			}
		}
		for j, l := range ls.lits {
			if m&(1<<j) != 0 && len(s)-i >= len(l) && literalAt(s[i:i+len(l)], l, ls.fold[j]) {
				return i, j
			}
		}
	}
	return -1, 0
}

func literalAt(s, lit string, fold bool) bool {
	if !fold {
		return s == lit
	}
	for k := 0; k < len(lit); k++ {
		c := s[k]
		if c >= 'A' && c <= 'Z' {
			c += 32
		}
		if c != lit[k] {
			return false
		}
	}
	return true
}
