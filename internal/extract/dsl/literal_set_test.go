package dsl

import (
	"math/rand"
	"testing"
)

func TestLiteralSetMatchesNaive(t *testing.T) {
	const alphabet = "aAbB<m"
	rng := rand.New(rand.NewSource(45))
	pick := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = alphabet[rng.Intn(len(alphabet))]
		}
		return string(b)
	}
	for trial := 0; trial < 50000; trial++ {
		s := pick(rng.Intn(40))
		lits, fold := make([]string, 1+rng.Intn(4)), make([]bool, 4)
		for i := range lits {
			lits[i], fold[i] = pick(1+rng.Intn(4)), rng.Intn(2) == 0
			if fold[i] {
				lits[i] = asciiLowerString(lits[i])
			}
		}
		from := rng.Intn(3)
		wantPos, wantLit := -1, 0
	search:
		for i := from; i < len(s); i++ {
			for j, l := range lits {
				if len(s)-i >= len(l) && (s[i:i+len(l)] == l || fold[j] && asciiLowerString(s[i:i+len(l)]) == l) {
					wantPos, wantLit = i, j
					break search
				}
			}
		}
		if pos, lit := newLiteralSet(lits, fold[:len(lits)]).next(s, from); pos != wantPos || lit != wantLit {
			t.Fatalf("next(%q, %d) over %q fold=%v = (%d,%d), want (%d,%d)", s, from, lits, fold, pos, lit, wantPos, wantLit)
		}
	}
}
