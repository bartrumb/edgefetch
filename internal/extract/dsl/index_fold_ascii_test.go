package dsl

import (
	"math/rand"
	"testing"
)

// naiveIndexFoldASCII is the original byte-by-byte search, kept as the reference.
func naiveIndexFoldASCII(s, lowerNeedle string) int {
	for i := 0; i+len(lowerNeedle) <= len(s); i++ {
		k := 0
		for k < len(lowerNeedle) {
			c := s[i+k]
			if c >= 'A' && c <= 'Z' {
				c += 32
			}
			if c != lowerNeedle[k] {
				break
			}
			k++
		}
		if k == len(lowerNeedle) {
			return i
		}
	}
	return -1
}

func TestIndexFoldASCIIMatchesNaive(t *testing.T) {
	const alphabet = "aAbB<mM\xc5\xbf_" // tiny alphabet: many partial matches and case mixes
	rng := rand.New(rand.NewSource(45))
	pick := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = alphabet[rng.Intn(len(alphabet))]
		}
		return string(b)
	}
	for trial := 0; trial < 50000; trial++ {
		s, needle := pick(rng.Intn(40)), asciiLowerString(pick(rng.Intn(5)))
		if got, want := indexFoldASCII(s, needle), naiveIndexFoldASCII(s, needle); got != want {
			t.Fatalf("indexFoldASCII(%q, %q) = %d, want %d", s, needle, got, want)
		}
	}
}
